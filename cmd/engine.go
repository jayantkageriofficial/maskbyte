package cmd

// engine.go — polyglot file generator core
// Produces a single file valid as: ICO + MP4 + PNG [+ HTML] [+ PDF] [+ ZIP] [+ TAR]

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	imagedraw "image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	iconico "github.com/mat/besticon/ico"
	xdraw "golang.org/x/image/draw"
)

// pngMagic is the 8-byte PNG file signature.
var pngMagic = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

// ─────────────────────────────────────────────────────────────
//  Byte helpers
// ─────────────────────────────────────────────────────────────

func u32LE(n uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, n)
	return b
}

func u32BE(n uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, n)
	return b
}

func padLeft(s string, n int) string {
	for len(s) < n {
		s = "0" + s
	}
	return s
}

// ─────────────────────────────────────────────────────────────
//  Shell helpers
// ─────────────────────────────────────────────────────────────

func runCmd(verbose bool, args ...string) error {
	cmd := exec.Command(args[0], args[1:]...)
	if verbose {
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
	}
	return cmd.Run()
}

func runCapture(args ...string) ([]byte, error) {
	return exec.Command(args[0], args[1:]...).Output()
}

// ─────────────────────────────────────────────────────────────
//  Image conversion — pure Go, no ImageMagick required
// ─────────────────────────────────────────────────────────────

// convertToRGBAPNG converts any supported image format to an RGBA PNG.
// Returns the image width and height in pixels.
func convertToRGBAPNG(src, dst string) (width, height int, err error) {
	f, err := os.Open(src)
	if err != nil {
		return 0, 0, fmt.Errorf("open image: %w", err)
	}
	defer f.Close()

	var img image.Image

	// Special-case ICO so we can accept .ico files as input without
	// changing how other formats are handled.
	ext := strings.ToLower(filepath.Ext(src))
	if ext == ".ico" {
		img, err = iconico.Decode(f)
		if err != nil {
			return 0, 0, fmt.Errorf("decode ico image: %w", err)
		}
	} else {
		img, _, err = image.Decode(f)
		if err != nil {
			return 0, 0, fmt.Errorf("decode image: %w", err)
		}
	}

	bounds := img.Bounds()
	width, height = bounds.Dx(), bounds.Dy()

	// Automatically downscale oversized images to fit within ICO limits
	// (max 256×256), preserving aspect ratio.
	const maxICOSize = 256
	if width > maxICOSize || height > maxICOSize {
		scale := math.Min(float64(maxICOSize)/float64(width), float64(maxICOSize)/float64(height))
		newW := int(math.Round(float64(width) * scale))
		newH := int(math.Round(float64(height) * scale))
		if newW < 1 {
			newW = 1
		}
		if newH < 1 {
			newH = 1
		}

		dstImg := image.NewNRGBA(image.Rect(0, 0, newW, newH))
		xdraw.CatmullRom.Scale(dstImg, dstImg.Bounds(), img, bounds, xdraw.Over, nil)
		img = dstImg

		bounds = img.Bounds()
		width, height = bounds.Dx(), bounds.Dy()
	}

	rgba := image.NewNRGBA(bounds)
	imagedraw.Draw(rgba, bounds, image.NewUniform(color.Transparent), image.Point{}, imagedraw.Src)
	imagedraw.Draw(rgba, bounds, img, bounds.Min, imagedraw.Over)

	outFile, err := os.Create(dst)
	if err != nil {
		return 0, 0, fmt.Errorf("create png: %w", err)
	}
	defer outFile.Close()

	return width, height, png.Encode(outFile, rgba)
}

// ─────────────────────────────────────────────────────────────
//  ZIP helpers
// ─────────────────────────────────────────────────────────────

func mergeZips(paths []string) ([]byte, error) {
	files := map[string][]byte{}
	order := []string{}

	for _, p := range paths {
		r, err := zip.OpenReader(p)
		if err != nil {
			return nil, fmt.Errorf("open zip %q: %w", p, err)
		}
		for _, f := range r.File {
			rc, err := f.Open()
			if err != nil {
				r.Close()
				return nil, err
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				r.Close()
				return nil, err
			}
			if _, exists := files[f.Name]; !exists {
				order = append(order, f.Name)
			}
			files[f.Name] = data
		}
		r.Close()
	}

	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range order {
		fw, err := w.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err = fw.Write(files[name]); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), w.Close()
}

// fixZipOffsets patches all local-file-header offsets in the central directory
// to account for the prefix bytes that precede the ZIP data in the output file.
//
// Delta is derived entirely from EOCD metadata so we never search for PK\x03\x04
// in the prefix (which could contain those bytes coincidentally inside MP4 data).
func fixZipOffsets(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	// Locate End-of-Central-Directory record (search backwards).
	eocdIdx := -1
	for i := len(data) - 22; i >= 0; i-- {
		if bytes.Equal(data[i:i+4], []byte{0x50, 0x4b, 0x05, 0x06}) {
			eocdIdx = i
			break
		}
	}
	if eocdIdx < 0 {
		return fmt.Errorf("ZIP EOCD not found")
	}

	// EOCD layout (all LE):
	//   +12  cdSize   uint32 — size of central directory
	//   +16  cdOffset uint32 — offset of CD start (relative to start of file,
	//                          but stored as relative to start of the ZIP when
	//                          the archive was created, i.e. without prefix)
	cdSize := int(binary.LittleEndian.Uint32(data[eocdIdx+12 : eocdIdx+16]))
	cdOffset := int(binary.LittleEndian.Uint32(data[eocdIdx+16 : eocdIdx+20]))

	// The actual CD position in this file is immediately before the EOCD.
	actualCD := eocdIdx - cdSize
	if actualCD < 0 {
		return fmt.Errorf("ZIP central directory position out of range")
	}

	// delta is how many bytes of prefix precede the ZIP data.
	delta := actualCD - cdOffset
	if delta == 0 {
		return nil // offsets already correct
	}

	// Patch CD offset in EOCD.
	binary.LittleEndian.PutUint32(data[eocdIdx+16:eocdIdx+20], uint32(actualCD))

	// Patch each central-directory entry's local-header offset.
	pos := actualCD
	for pos+46 <= len(data) && bytes.Equal(data[pos:pos+4], []byte{0x50, 0x4b, 0x01, 0x02}) {
		lhOff := int(binary.LittleEndian.Uint32(data[pos+42 : pos+46]))
		binary.LittleEndian.PutUint32(data[pos+42:pos+46], uint32(lhOff+delta))
		fnLen := int(binary.LittleEndian.Uint16(data[pos+28 : pos+30]))
		exLen := int(binary.LittleEndian.Uint16(data[pos+30 : pos+32]))
		cmLen := int(binary.LittleEndian.Uint16(data[pos+32 : pos+34]))
		pos += 46 + fnLen + exLen + cmLen
	}

	return os.WriteFile(path, data, 0644)
}

// appendBytes opens path for appending and writes all data slices.
func appendBytes(path string, chunks ...[]byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	for _, chunk := range chunks {
		if _, err = f.Write(chunk); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}

// ─────────────────────────────────────────────────────────────
//  PDF xref patcher
//
//  Handles both PDF types:
//    Type A — traditional plain-text xref table  (PDF 1.4 and earlier)
//    Type B — cross-reference streams            (PDF 1.5+, most modern PDFs)
//
//  For Type B we use ghostscript to re-linearise the PDF with a plain
//  xref table before patching, which is far more reliable than trying
//  to decode compressed xref stream objects in Go.
// ─────────────────────────────────────────────────────────────

// detectPDFType returns "table" for plain xref, "stream" for xref streams.
func detectPDFType(data []byte) string {
	if bytes.Contains(data, []byte("\nxref\n")) {
		return "table"
	}
	if bytes.HasPrefix(data, []byte("xref")) {
		return "table"
	}
	if bytes.Contains(data, []byte("/XRef")) {
		return "stream"
	}
	return "table"
}

// normalizePDF converts a PDF to plain xref format using ghostscript.
func normalizePDF(srcPath, tmpPrefix string) ([]byte, error) {
	outPath := tmpPrefix + "_norm.pdf"
	err := runCmd(false,
		"gs", "-dBATCH", "-dNOPAUSE", "-dQUIET",
		"-dCompatibilityLevel=1.4",
		"-sDEVICE=pdfwrite",
		"-sOutputFile="+outPath,
		srcPath,
	)
	if err != nil {
		return nil, fmt.Errorf("ghostscript normalise: %w", err)
	}
	defer os.Remove(outPath)
	return os.ReadFile(outPath)
}

func patchPDF(pdfData []byte, delta int) ([]byte, error) {
	out := make([]byte, len(pdfData))
	copy(out, pdfData)

	lastSxref := bytes.LastIndex(out, []byte("startxref"))
	if lastSxref < 0 {
		return nil, fmt.Errorf("startxref not found in PDF")
	}

	// Patch all xref tables found in the file.
	searchFrom := 0
	for {
		idx := bytes.Index(out[searchFrom:], []byte("\nxref"))
		if idx < 0 {
			break
		}
		xrefStart := searchFrom + idx + 1

		trailerIdx := bytes.Index(out[xrefStart:], []byte("trailer"))
		if trailerIdx < 0 {
			break
		}
		trailerAbs := xrefStart + trailerIdx

		patchXrefSection(out, xrefStart+4, trailerAbs, delta)

		trailerEnd := bytes.Index(out[trailerAbs:], []byte("startxref"))
		if trailerEnd >= 0 {
			patchTrailerPrev(out, trailerAbs, trailerAbs+trailerEnd, delta)
		}
		searchFrom = trailerAbs + 7
	}

	// Patch the final startxref value.
	afterSx := lastSxref + len("startxref")
	for afterSx < len(out) && (out[afterSx] == '\n' || out[afterSx] == '\r' || out[afterSx] == ' ') {
		afterSx++
	}
	valEnd := bytes.IndexAny(out[afterSx:], "\n\r")
	if valEnd < 0 {
		return nil, fmt.Errorf("startxref value not terminated")
	}
	sxVal, err := strconv.Atoi(strings.TrimSpace(string(out[afterSx : afterSx+valEnd])))
	if err != nil {
		return nil, fmt.Errorf("parse startxref value %q: %w",
			string(out[afterSx:afterSx+valEnd]), err)
	}

	newTail := fmt.Sprintf("startxref\n%d\n%%%%EOF\n", sxVal+delta)
	out = append(out[:lastSxref], []byte(newTail)...)
	return out, nil
}

// patchXrefSection patches all in-use xref entries in the byte range [start, end).
func patchXrefSection(data []byte, start, end, delta int) {
	pos := start
	for pos < end {
		for pos < end && (data[pos] == '\n' || data[pos] == '\r' || data[pos] == ' ' || data[pos] == '\t') {
			pos++
		}
		if pos >= end {
			break
		}
		lineEnd := bytes.IndexByte(data[pos:end], '\n')
		if lineEnd < 0 {
			lineEnd = end - pos
		}
		line := strings.TrimSpace(string(data[pos : pos+lineEnd]))
		parts := strings.Fields(line)
		pos += lineEnd + 1

		if len(parts) == 2 {
			count, err := strconv.Atoi(parts[1])
			if err != nil {
				continue
			}
			for i := 0; i < count; i++ {
				if pos+20 > len(data) {
					break
				}
				// Entry format: "nnnnnnnnnn ggggg n EOL" (20 bytes)
				if data[pos+17] == 'n' {
					offStr := strings.TrimSpace(string(data[pos : pos+10]))
					offVal, err := strconv.Atoi(offStr)
					if err == nil && offVal > 0 {
						copy(data[pos:pos+10], []byte(padLeft(strconv.Itoa(offVal+delta), 10)))
					}
				}
				pos += 20
			}
		}
	}
}

// patchTrailerPrev patches the /Prev offset in a trailer dictionary.
func patchTrailerPrev(data []byte, start, end, delta int) {
	section := data[start:end]
	prevIdx := bytes.Index(section, []byte("/Prev"))
	if prevIdx < 0 {
		return
	}
	afterPrev := prevIdx + 5
	for afterPrev < len(section) && (section[afterPrev] == ' ' || section[afterPrev] == '\t') {
		afterPrev++
	}
	numEnd := afterPrev
	for numEnd < len(section) && section[numEnd] >= '0' && section[numEnd] <= '9' {
		numEnd++
	}
	if numEnd == afterPrev {
		return
	}
	val, err := strconv.Atoi(string(section[afterPrev:numEnd]))
	if err != nil || val == 0 {
		return
	}
	newVal := strconv.Itoa(val + delta)
	for len(newVal) < numEnd-afterPrev {
		newVal = newVal + " "
	}
	copy(data[start+afterPrev:start+numEnd], []byte(newVal[:numEnd-afterPrev]))
}

// ─────────────────────────────────────────────────────────────
//  GenerateConfig
// ─────────────────────────────────────────────────────────────

type GenerateConfig struct {
	Output      string
	Image       string
	Media       string
	HTMLPath    string
	PDFPath     string
	ZipPaths    []string
	TarPaths    []string
	BinPaths    []string
	DebPaths    []string
	ExePaths    []string
	ExtraPath   string
	Appendables []string
	Verbose     bool
	KeepTmp     bool
	TmpPrefix   string
}

// ─────────────────────────────────────────────────────────────
//  GeneratePolyglot
// ─────────────────────────────────────────────────────────────

func GeneratePolyglot(cfg GenerateConfig) error {
	tmp := cfg.TmpPrefix

	defer func() {
		if cfg.KeepTmp {
			fmt.Fprintf(os.Stderr, "  [debug] temp files at prefix: %s\n", tmp)
			return
		}
		for _, f := range []string{
			tmp + ".png", tmp + ".atom",
			tmp + "0.mp4", tmp + "1.mp4", tmp + "2.mp4",
		} {
			os.Remove(f)
		}
	}()

	total := 2 // always: re-encode media, build+assemble
	if cfg.Image != "" {
		total++ // convert image
	}
	if cfg.PDFPath != "" {
		total++
	}
	if len(cfg.Appendables) > 0 {
		total++
	}
	if len(cfg.ZipPaths) > 0 {
		total++
	}
	if len(cfg.TarPaths) > 0 {
		total++
	}
	if len(cfg.BinPaths) > 0 {
		total++
	}
	if len(cfg.DebPaths) > 0 {
		total++
	}
	if len(cfg.ExePaths) > 0 {
		total++
	}
	s := 1
	step := func(msg string) {
		fmt.Fprintf(os.Stderr, "  [%d/%d] %s\n", s, total, msg)
		s++
	}

	// ── Extra data ────────────────────────────────────────────────────────────
	extra := ""
	if cfg.ExtraPath != "" {
		b, err := os.ReadFile(cfg.ExtraPath)
		if err != nil {
			return fmt.Errorf("read --extra: %w", err)
		}
		if len(b) > 190 {
			return fmt.Errorf("--extra too large (%d bytes, max ~190)", len(b))
		}
		extra = string(b)
	}

	// ── 1. Image → RGBA PNG (optional) ───────────────────────────────────────
	var pngData []byte
	imgW, imgH := 0, 0
	if cfg.Image != "" {
		step("Converting image to RGBA PNG…")
		var err error
		imgW, imgH, err = convertToRGBAPNG(cfg.Image, tmp+".png")
		if err != nil {
			return err
		}
		pngData, err = os.ReadFile(tmp + ".png")
		if err != nil {
			return fmt.Errorf("read png: %w", err)
		}
	}

	// ── 2. Media → normalised MP4 ────────────────────────────────────────────
	step("Re-encoding media…")
	var encErr error
	if cfg.Media == "" {
		// No media provided — generate a 1-second silent MP4 as the container.
		encErr = runCmd(cfg.Verbose, "ffmpeg", "-y",
			"-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono",
			"-t", "1", "-c:a", "aac", "-b:a", "128k",
			tmp+"0.mp4",
		)
	} else {
		probeOut, err := runCapture("ffprobe",
			"-v", "error", "-select_streams", "v",
			"-show_entries", "stream=codec_type",
			"-of", "json", cfg.Media,
		)
		if err != nil {
			return fmt.Errorf("ffprobe: %w", err)
		}
		var probe struct {
			Streams []struct {
				CodecType string `json:"codec_type"`
			} `json:"streams"`
		}
		if err := json.Unmarshal(probeOut, &probe); err != nil {
			return fmt.Errorf("ffprobe parse: %w", err)
		}
		if len(probe.Streams) > 0 {
			encErr = runCmd(cfg.Verbose, "ffmpeg", "-y", "-i", cfg.Media,
				"-c:v", "libx264", "-strict", "-2", "-preset", "slow",
				"-pix_fmt", "yuv420p",
				"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
				"-f", "mp4", tmp+"0.mp4",
			)
		} else {
			encErr = runCmd(cfg.Verbose, "ffmpeg", "-y", "-i", cfg.Media,
				"-c:a", "aac", "-b:a", "192k", tmp+"0.mp4",
			)
		}
	}
	if encErr != nil {
		return fmt.Errorf("ffmpeg: %w", encErr)
	}

	// ── 3. Build polyglot header + assemble file ───────────────────────────────
	step("Building polyglot header and assembling file…")

	// The header is 288 bytes used as the replacement ftyp atom.
	//
	// Layout:
	//   [0-1]    ICO reserved = 0x0000
	//   [2]      ICO type low byte = 1 (icon)
	//   [3]      bithack = 32: atom size reads 0x120 = 288 during mp4edit passes;
	//              zeroed in final file so ICO type = LE(1,0) = 1 and the second
	//              ftyp at byte 256 becomes visible to the MP4 parser.
	//   [4-7]    "ftyp" (pass 1); overwritten in phase 2 with ICO image count.
	//              NOTE: this copy also zeroes [6] and [7], so width/height
	//              MUST be written AFTER it (see phase 2).
	//   [6]      ICO image width  (0 ≡ 256) — only when image is present
	//   [7]      ICO image height (0 ≡ 256) — only when image is present
	//   [10]     ICO planes low byte = 1    — only when image is present
	//   [12]     ICO bit depth low byte = 32 — only when image is present
	//   [14-17]  ICO image data size (LE u32) — only when image is present
	//   [18-21]  ICO image data offset (LE u32) — patched after final write
	//   [22-239] dead space: extra | "<!--" | optional PDF stream header
	//   [240-255] MP4 brand list ("isomiso2avc1mp41")
	//   [256-287] second ftyp atom (isom/iso2/avc1/mp41)

	hdr := make([]byte, 288)

	// Phase 1: minimal setup for mp4edit pass 1.
	hdr[2] = 1  // ICO type byte
	hdr[3] = 32 // bithack: makes MP4 atom size = 288
	copy(hdr[4:8], "ftyp")
	copy(hdr[256:], []byte{
		0x00, 0x00, 0x00, 0x20, 0x66, 0x74, 0x79, 0x70,
		0x69, 0x73, 0x6f, 0x6d, 0x00, 0x00, 0x02, 0x00,
		0x69, 0x73, 0x6f, 0x6d, 0x69, 0x73, 0x6f, 0x32,
		0x61, 0x76, 0x63, 0x31, 0x6d, 0x70, 0x34, 0x31,
	})

	// mp4edit pass 1: replace ftyp to normalise layout.
	if err := os.WriteFile(tmp+".atom", hdr, 0644); err != nil {
		return err
	}
	if err := runCmd(cfg.Verbose, "./mp4edit",
		"--replace", "ftyp:"+tmp+".atom",
		tmp+"0.mp4", tmp+"1.mp4",
	); err != nil {
		return fmt.Errorf("mp4edit pass 1: %w", err)
	}

	// mp4edit pass 2 (optional): insert skip atom when there is HTML or PNG.
	// The skip atom carries: [optional HTML comment wrapper] + [PNG bytes].
	prevMP4 := tmp + "1.mp4" // input for the final ftyp-replace pass
	htmlWrap := ""
	if cfg.HTMLPath != "" {
		hb, err := os.ReadFile(cfg.HTMLPath)
		if err != nil {
			return fmt.Errorf("read html: %w", err)
		}
		htmlWrap = "--><style>body{font-size:0}</style>" +
			"<div style=\"font-size:initial\">" + string(hb) + "</div><!--"
	}
	if cfg.HTMLPath != "" || cfg.Image != "" {
		skipPayload := append([]byte(htmlWrap), pngData...)
		skipAtom := make([]byte, 8+len(skipPayload))
		copy(skipAtom[0:4], u32BE(uint32(8+len(skipPayload))))
		copy(skipAtom[4:8], "skip")
		copy(skipAtom[8:], skipPayload)

		if err := os.WriteFile(tmp+".atom", skipAtom, 0644); err != nil {
			return err
		}
		if err := runCmd(cfg.Verbose, "./mp4edit",
			"--insert", "skip:"+tmp+".atom",
			tmp+"1.mp4", tmp+"2.mp4",
		); err != nil {
			return fmt.Errorf("mp4edit pass 2: %w", err)
		}
		prevMP4 = tmp + "2.mp4"
	}

	// Phase 2: finalise header before final ftyp-replace pass.
	//
	// copy(hdr[4:8], ...) zeros bytes [6] and [7], so ICO directory fields
	// that live there MUST be written after this line.
	if cfg.Image != "" {
		// ICO image count = 1
		copy(hdr[4:8], []byte{1, 0, 0, 0})
		hdr[6] = byte(imgW % 256) // width  (0 ≡ 256)
		hdr[7] = byte(imgH % 256) // height (0 ≡ 256)
		// [8]  color count = 0 (no palette)
		// [9]  reserved   = 0
		hdr[10] = 1  // planes = 1
		hdr[12] = 32 // bit depth = 32 bpp
		copy(hdr[14:18], u32LE(uint32(len(pngData)))) // image data size
		// [18-21] image data offset — patched in-place after final write
	} else {
		// No image: ICO count = 0 (valid empty ICO), directory entry zeroed.
		copy(hdr[4:8], []byte{0, 0, 0, 0})
	}

	copy(hdr[240:256], "isomiso2avc1mp41") // MP4 brand list in dead space

	free := 22 // next free byte in header dead space
	if extra != "" {
		copy(hdr[free:], []byte(extra))
		free += len(extra)
	}
	copy(hdr[free:], "<!--") // open HTML comment
	free += 4

	// PDF: inject stream object header into dead space.
	var pdfData []byte
	var streamLengthOffset, streamLengthWidth int

	if cfg.PDFPath != "" {
		var err error
		pdfData, err = os.ReadFile(cfg.PDFPath)
		if err != nil {
			return fmt.Errorf("read pdf: %w", err)
		}
		if !bytes.HasPrefix(pdfData, []byte("%PDF")) {
			return fmt.Errorf("not a valid PDF (missing %%PDF header)")
		}
		if len(pdfData) < 9 {
			return fmt.Errorf("PDF file too small")
		}

		hdr[free] = '\n'
		copy(hdr[free+1:free+10], pdfData[:9]) // "%PDF-x.x\n"
		free += 10

		const lenWidth = 20
		streamHdr := fmt.Sprintf("\n1 0 obj\n<</Length %*d>>\nstream\n", lenWidth, 0)
		if free+len(streamHdr) >= 240 {
			return fmt.Errorf("PDF stream header won't fit in ftyp dead space (%d bytes needed, max %d)",
				len(streamHdr), 240-free)
		}
		streamLengthOffset = free + 19
		streamLengthWidth = lenWidth
		copy(hdr[free:], []byte(streamHdr))
		free += len(streamHdr)
	}
	_ = free

	// Final mp4edit pass: replace ftyp with the completed header.
	if err := os.WriteFile(tmp+".atom", hdr, 0644); err != nil {
		return err
	}
	if err := runCmd(cfg.Verbose, "./mp4edit",
		"--replace", "ftyp:"+tmp+".atom",
		prevMP4, cfg.Output,
	); err != nil {
		return fmt.Errorf("mp4edit final: %w", err)
	}

	// Bithack: zero byte 3 → splits the second ftyp atom off from the first.
	fd, err := os.OpenFile(cfg.Output, os.O_RDWR, 0644)
	if err != nil {
		return err
	}
	if _, err = fd.WriteAt([]byte{0x00}, 3); err != nil {
		fd.Close()
		return err
	}

	// Patch PDF stream Length now that we know the exact output size.
	if cfg.PDFPath != "" {
		outStat, err := fd.Stat()
		if err != nil {
			fd.Close()
			return err
		}
		// "stream\n" ends 10 bytes after the Length placeholder.
		streamBodyStart := int64(streamLengthOffset + streamLengthWidth + 10)
		streamLength := outStat.Size() - streamBodyStart
		lengthStr := fmt.Sprintf("%*d", streamLengthWidth, streamLength)
		if _, err := fd.WriteAt([]byte(lengthStr), int64(streamLengthOffset)); err != nil {
			fd.Close()
			return fmt.Errorf("patch stream Length: %w", err)
		}
		fmt.Fprintf(os.Stderr, "  Stream Length = %d bytes (patched at offset %d)\n",
			streamLength, streamLengthOffset)
	}
	fd.Close()

	// ── Patch ICO PNG offset ───────────────────────────────────────────────────
	// Scan the final output for the actual PNG magic position and write it into
	// the ICO directory entry. Robust against any mp4edit layout changes.
	if cfg.Image != "" {
		outputData, err := os.ReadFile(cfg.Output)
		if err != nil {
			return fmt.Errorf("read output for PNG offset patch: %w", err)
		}
		pngOff := bytes.Index(outputData, pngMagic)
		if pngOff < 0 {
			return fmt.Errorf("PNG magic not found in output — embedding failed")
		}
		binary.LittleEndian.PutUint32(outputData[18:22], uint32(pngOff))
		if err := os.WriteFile(cfg.Output, outputData, 0644); err != nil {
			return fmt.Errorf("patch ICO PNG offset: %w", err)
		}
		fmt.Fprintf(os.Stderr, "  PNG at byte offset %d (patched into ICO header)\n", pngOff)
	}

	// ── PDF pass 2: append stream terminator + patched PDF ───────────────────
	if cfg.PDFPath != "" {
		step("Patching and appending PDF…")

		outStat, err := os.Stat(cfg.Output)
		if err != nil {
			return err
		}
		outputSize := int(outStat.Size())
		objTerm := []byte("\nendstream\nendobj\n")
		delta := outputSize + len(objTerm)

		workingPDF := pdfData
		pdfType := detectPDFType(pdfData)
		fmt.Fprintf(os.Stderr, "  PDF xref type: %s\n", pdfType)

		if pdfType == "stream" {
			fmt.Fprintln(os.Stderr, "  Converting xref streams → plain table via ghostscript…")
			normalised, gsErr := normalizePDF(cfg.PDFPath, tmp+"_pdf")
			if gsErr != nil {
				return fmt.Errorf(
					"PDF uses compressed xref streams (PDF 1.5+) and ghostscript is not available.\n"+
						"  Fix: install ghostscript:  sudo apt install ghostscript\n"+
						"  Or pre-convert:  gs -dBATCH -dNOPAUSE -dQUIET -dCompatibilityLevel=1.4 -sDEVICE=pdfwrite -sOutputFile=fixed.pdf %s\n"+
						"  (original error: %w)", cfg.PDFPath, gsErr)
			}
			workingPDF = normalised
			fmt.Fprintln(os.Stderr, "  Normalised successfully.")
		}

		patched, patchErr := patchPDF(workingPDF, delta)
		if patchErr != nil {
			return fmt.Errorf("PDF xref patch: %w\n"+
				"  Try pre-converting:  gs -dBATCH -dNOPAUSE -dQUIET -dCompatibilityLevel=1.4 -sDEVICE=pdfwrite -sOutputFile=fixed.pdf %s",
				patchErr, cfg.PDFPath)
		}

		if err := appendBytes(cfg.Output, objTerm, patched); err != nil {
			return fmt.Errorf("append PDF: %w", err)
		}
	}

	// ── Append raw files ──────────────────────────────────────────────────────
	if len(cfg.Appendables) > 0 {
		step(fmt.Sprintf("Appending %d raw file(s)…", len(cfg.Appendables)))
		for _, p := range cfg.Appendables {
			if p == "" {
				continue
			}
			d, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("read %q: %w", p, err)
			}
			if err := appendBytes(cfg.Output, d); err != nil {
				return fmt.Errorf("append %q: %w", p, err)
			}
		}
	}

	// ── Merge + append ZIPs ───────────────────────────────────────────────────
	if len(cfg.ZipPaths) > 0 {
		step(fmt.Sprintf("Merging %d ZIP(s)…", len(cfg.ZipPaths)))
		zipData, err := mergeZips(cfg.ZipPaths)
		if err != nil {
			return fmt.Errorf("merge zips: %w", err)
		}
		if err := appendBytes(cfg.Output, zipData); err != nil {
			return fmt.Errorf("append zip: %w", err)
		}
		if err := fixZipOffsets(cfg.Output); err != nil {
			fmt.Fprintf(os.Stderr, "  WARNING: ZIP offset fix: %v\n", err)
		}
	}

	// ── Append TAR archives ───────────────────────────────────────────────────
	// TAR archives have no end-of-file anchor, so they can be safely appended.
	// Most TAR readers parse from the beginning and stop at the end-of-archive
	// marker (two 512-byte zero blocks), ignoring anything before the first
	// header if seeked past. Use `tar -i` (ignore zero blocks) when extracting
	// to skip the MP4/ICO prefix.
	if len(cfg.TarPaths) > 0 {
		step(fmt.Sprintf("Appending %d TAR archive(s)…", len(cfg.TarPaths)))
		for _, p := range cfg.TarPaths {
			d, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("read tar %q: %w", p, err)
			}
			if err := appendBytes(cfg.Output, d); err != nil {
				return fmt.Errorf("append tar %q: %w", p, err)
			}
		}
	}

	// ── Append BIN files ──────────────────────────────────────────────────────
	if len(cfg.BinPaths) > 0 {
		step(fmt.Sprintf("Appending %d BIN file(s)…", len(cfg.BinPaths)))
		for _, p := range cfg.BinPaths {
			d, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("read bin %q: %w", p, err)
			}
			if err := appendBytes(cfg.Output, d); err != nil {
				return fmt.Errorf("append bin %q: %w", p, err)
			}
		}
	}

	// ── Append DEB packages ───────────────────────────────────────────────────
	if len(cfg.DebPaths) > 0 {
		step(fmt.Sprintf("Appending %d DEB package(s)…", len(cfg.DebPaths)))
		for _, p := range cfg.DebPaths {
			d, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("read deb %q: %w", p, err)
			}
			if err := appendBytes(cfg.Output, d); err != nil {
				return fmt.Errorf("append deb %q: %w", p, err)
			}
		}
	}

	// ── Append EXE files ──────────────────────────────────────────────────────
	if len(cfg.ExePaths) > 0 {
		step(fmt.Sprintf("Appending %d EXE file(s)…", len(cfg.ExePaths)))
		for _, p := range cfg.ExePaths {
			d, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("read exe %q: %w", p, err)
			}
			if err := appendBytes(cfg.Output, d); err != nil {
				return fmt.Errorf("append exe %q: %w", p, err)
			}
		}
	}

	return nil
}
