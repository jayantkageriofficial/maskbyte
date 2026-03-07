package cmd

// engine.go — polyglot file generator core
// Produces a single file valid as: ICO + MP4 + PNG [+ HTML] [+ PDF] [+ ZIP]

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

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

func findBytes(haystack, needle []byte, start int) int {
	idx := bytes.Index(haystack[start:], needle)
	if idx < 0 {
		return -1
	}
	return start + idx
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

func convertToRGBAPNG(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open image: %w", err)
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return fmt.Errorf("decode image: %w", err)
	}

	bounds := img.Bounds()
	rgba := image.NewNRGBA(bounds)

	// Fill transparent first, then composite — preserves alpha for any input type
	draw.Draw(rgba, bounds, image.NewUniform(color.Transparent), image.Point{}, draw.Src)
	draw.Draw(rgba, bounds, img, bounds.Min, draw.Over)

	outFile, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("create png: %w", err)
	}
	defer outFile.Close()

	return png.Encode(outFile, rgba)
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

func fixZipOffsets(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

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

	lfhIdx := bytes.Index(data, []byte{0x50, 0x4b, 0x03, 0x04})
	if lfhIdx < 0 {
		return fmt.Errorf("ZIP local file header not found")
	}
	delta := lfhIdx

	cdOff := int(binary.LittleEndian.Uint32(data[eocdIdx+16 : eocdIdx+20]))
	binary.LittleEndian.PutUint32(data[eocdIdx+16:eocdIdx+20], uint32(cdOff+delta))

	pos := cdOff + delta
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
	// Plain xref: the keyword "xref" appears as a standalone line
	if idx := bytes.Index(data, []byte("\nxref\n")); idx >= 0 {
		return "table"
	}
	if bytes.HasPrefix(data, []byte("xref")) {
		return "table"
	}
	// xref stream: no plain "xref" but has "/XRef" inside an object
	if bytes.Contains(data, []byte("/XRef")) {
		return "stream"
	}
	// fallback: try plain table parse anyway
	return "table"
}

// normalizePDF converts a PDF to plain xref format using ghostscript.
// Returns the normalised bytes or an error if gs is not available.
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

	// ── Find the LAST startxref (PDFs can have multiple revisions) ────────────
	// We work from the end backwards to find the final startxref.
	lastSxref := bytes.LastIndex(out, []byte("startxref"))
	if lastSxref < 0 {
		return nil, fmt.Errorf("startxref not found in PDF")
	}

	// ── Find ALL xref tables and patch each one ───────────────────────────────
	searchFrom := 0
	for {
		// Find next plain "xref" keyword
		idx := bytes.Index(out[searchFrom:], []byte("\nxref"))
		if idx < 0 {
			break
		}
		xrefStart := searchFrom + idx + 1 // +1 to skip the \n

		// Find where this xref section ends (at "trailer" keyword)
		trailerIdx := bytes.Index(out[xrefStart:], []byte("trailer"))
		if trailerIdx < 0 {
			break
		}
		trailerAbs := xrefStart + trailerIdx

		// Parse and patch entries between xrefStart+4 and trailerAbs
		patchXrefSection(out, xrefStart+4, trailerAbs, delta)

		// Also patch /Prev offset in the trailer dict if present
		trailerEnd := bytes.Index(out[trailerAbs:], []byte("startxref"))
		if trailerEnd >= 0 {
			patchTrailerPrev(out, trailerAbs, trailerAbs+trailerEnd, delta)
		}

		searchFrom = trailerAbs + 7 // move past "trailer"
	}

	// ── Patch the final startxref value ──────────────────────────────────────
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

	// Replace tail: everything from lastSxref onwards
	newTail := fmt.Sprintf("startxref\n%d\n%%%%EOF\n", sxVal+delta)
	out = append(out[:lastSxref], []byte(newTail)...)

	return out, nil
}

// patchXrefSection patches all in-use xref entries in the range [start, end).
func patchXrefSection(data []byte, start, end, delta int) {
	pos := start
	for pos < end {
		// Skip blank lines and whitespace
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
			// Subsection header: "firstObj count"
			count, err := strconv.Atoi(parts[1])
			if err != nil {
				continue
			}
			// Each entry is exactly 20 bytes
			for i := 0; i < count; i++ {
				if pos+20 > end+20 { // allow slight overrun for last entry
					break
				}
				if pos+20 > len(data) {
					break
				}
				// Entry format: "nnnnnnnnnn ggggg n EOL" (20 bytes)
				// Check byte 17: 'n' = in-use, 'f' = free
				entryFlag := data[pos+17]
				if entryFlag == 'n' {
					offStr := strings.TrimSpace(string(data[pos : pos+10]))
					offVal, err := strconv.Atoi(offStr)
					if err == nil && offVal > 0 {
						copy(data[pos:pos+10], []byte(padLeft(strconv.Itoa(offVal+delta), 10)))
					}
				}
				pos += 20
			}
		}
		// lines with other counts (1 part, 3+ parts) are skipped
	}
}

// patchTrailerPrev patches the /Prev offset in a trailer dictionary.
func patchTrailerPrev(data []byte, start, end, delta int) {
	section := data[start:end]
	prevIdx := bytes.Index(section, []byte("/Prev"))
	if prevIdx < 0 {
		return
	}
	// /Prev <number>  or  /Prev<number>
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
	// Pad with spaces to maintain same length (avoid shifting bytes)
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
			tmp + "0.mp4", tmp + "1.mp4", tmp + "2.mp4", tmp + ".zip",
		} {
			os.Remove(f)
		}
	}()

	total := 4
	if cfg.PDFPath != "" {
		total++
	}
	if len(cfg.ZipPaths) > 0 {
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

	// ── 1. Image → RGBA PNG ───────────────────────────────────────────────────
	step("Converting image to RGBA PNG…")
	if err := convertToRGBAPNG(cfg.Image, tmp+".png"); err != nil {
		return err
	}
	pngData, err := os.ReadFile(tmp + ".png")
	if err != nil {
		return fmt.Errorf("read png: %w", err)
	}

	// ── 2. Media → normalised MP4 ────────────────────────────────────────────
	step("Re-encoding media…")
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
		err = runCmd(cfg.Verbose, "ffmpeg", "-y", "-i", cfg.Media,
			"-c:v", "libx264", "-strict", "-2", "-preset", "slow",
			"-pix_fmt", "yuv420p",
			"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
			"-f", "mp4", tmp+"0.mp4",
		)
	} else {
		err = runCmd(cfg.Verbose, "ffmpeg", "-y", "-i", cfg.Media,
			"-c:a", "aac", "-b:a", "192k", tmp+"0.mp4",
		)
	}
	if err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}

	// ── 3. Build ICO/MP4/PDF header (288 bytes) ───────────────────────────────
	step("Building polyglot header and assembling file…")

	hdr := make([]byte, 288)

	// ICO signature: bytes 0-3
	hdr[2] = 1 // type=1 (icon)
	// bytes 4-7 = "ftyp" (MP4 atom name) — cleared later to become ICO count=1
	copy(hdr[4:8], "ftyp")
	// byte 3 = 32 extends the atom so the second ftyp at byte 256 is inside it
	hdr[3] = 32

	// Second ftyp atom at byte 256 (split off by bithack later)
	copy(hdr[256:], []byte{
		0x00, 0x00, 0x00, 0x20, 0x66, 0x74, 0x79, 0x70,
		0x69, 0x73, 0x6f, 0x6d, 0x00, 0x00, 0x02, 0x00,
		0x69, 0x73, 0x6f, 0x6d, 0x69, 0x73, 0x6f, 0x32,
		0x61, 0x76, 0x63, 0x31, 0x6d, 0x70, 0x34, 0x31,
	})

	// ICO image entry: bit depth and data size
	hdr[12] = 32
	copy(hdr[14:18], u32LE(uint32(len(pngData))))

	// mp4edit pass 1: replace ftyp to normalise layout
	if err := os.WriteFile(tmp+".atom", hdr, 0644); err != nil {
		return err
	}
	if err := runCmd(cfg.Verbose, "./mp4edit",
		"--replace", "ftyp:"+tmp+".atom",
		tmp+"0.mp4", tmp+"1.mp4",
	); err != nil {
		return fmt.Errorf("mp4edit pass 1: %w", err)
	}

	// Build skip atom: optional HTML wrapper + PNG data
	htmlWrap := ""
	if cfg.HTMLPath != "" {
		hb, err := os.ReadFile(cfg.HTMLPath)
		if err != nil {
			return fmt.Errorf("read html: %w", err)
		}
		htmlWrap = "--><style>body{font-size:0}</style>" +
			"<div style=\"font-size:initial\">" + string(hb) + "</div><!--"
	}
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

	// Read assembled MP4 to find exact PNG byte offset
	mp4Bytes, err := os.ReadFile(tmp + "2.mp4")
	if err != nil {
		return fmt.Errorf("read mp4: %w", err)
	}
	skipIdx := findBytes(mp4Bytes, skipAtom[:8], 0)
	if skipIdx < 0 {
		return fmt.Errorf("skip atom not found in assembled MP4")
	}
	pngOffset := skipIdx + 8 + len(htmlWrap)

	// Finalise header fields
	copy(hdr[18:22], u32LE(uint32(pngOffset))) // ICO: image data offset
	copy(hdr[4:8], []byte{1, 0, 0, 0})         // clear "ftyp" → ICO count = 1
	copy(hdr[240:256], "isomiso2avc1mp41")     // MP4 brand list in dead space

	free := 22 // next free byte in hdr dead space

	if extra != "" {
		copy(hdr[free:], []byte(extra))
		free += len(extra)
	}
	copy(hdr[free:], "<!--") // open HTML comment
	free += 4

	// ── PDF pass 1: inject PDF stream object header into hdr dead space ───────
	var pdfData []byte
	var streamLengthOffset int // byte offset in final file where Length number sits
	var streamLengthWidth int  // how many chars are reserved for the number

	if cfg.PDFPath != "" {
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

		// Write PDF magic bytes into header dead space
		hdr[free] = '\n'
		copy(hdr[free+1:free+10], pdfData[:9]) // "%PDF-x.x\n"
		free += 10

		// Write the stream object header with a placeholder Length.
		// We use a fixed-width placeholder (20 digits) so we can patch it
		// in-place after we know the final file size.
		// Format: \n1 0 obj\n<</Length XXXXXXXXXXXXXXXXXX>>\nstream\n
		const lenWidth = 20
		streamHdr := fmt.Sprintf("\n1 0 obj\n<</Length %*d>>\nstream\n", lenWidth, 0)

		if free+len(streamHdr) >= 240 {
			return fmt.Errorf("PDF stream header won't fit in ftyp dead space (%d bytes needed, max %d)", len(streamHdr), 240-free)
		}

		// Record where the placeholder number sits so we can overwrite it later.
		// It starts after "\n1 0 obj\n<</Length " (19 chars)
		streamLengthOffset = free + 19 // position within hdr
		streamLengthWidth = lenWidth

		copy(hdr[free:], []byte(streamHdr))
		free += len(streamHdr)
	}

	// mp4edit pass 3: write final output
	if err := os.WriteFile(tmp+".atom", hdr, 0644); err != nil {
		return err
	}
	if err := runCmd(cfg.Verbose, "./mp4edit",
		"--replace", "ftyp:"+tmp+".atom",
		tmp+"2.mp4", cfg.Output,
	); err != nil {
		return fmt.Errorf("mp4edit final: %w", err)
	}

	// Bithack: zero byte 3 → splits second ftyp atom off
	fd, err := os.OpenFile(cfg.Output, os.O_RDWR, 0644)
	if err != nil {
		return err
	}
	_, err = fd.WriteAt([]byte{0x00}, 3)
	if err != nil {
		fd.Close()
		return err
	}

	// ── Patch PDF stream Length now that we know the exact output file size ───
	// The stream body runs from the end of "stream\n" to the start of
	// "\nendstream\nendobj\n" which we append in pass 2.
	// Length = (output file size) - (offset of byte after "stream\n")
	//
	// "stream\n" ends at: streamLengthOffset + streamLengthWidth + len(">>\nstream\n")
	//                                                               = 10 chars
	if cfg.PDFPath != "" {
		outStat, err := fd.Stat()
		if err != nil {
			fd.Close()
			return err
		}
		streamBodyStart := int64(streamLengthOffset + streamLengthWidth + 10) // ">>\nstream\n"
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

		// Detect whether PDF uses plain xref table or compressed xref streams
		pdfType := detectPDFType(pdfData)
		fmt.Fprintf(os.Stderr, "  PDF xref type: %s\n", pdfType)

		if pdfType == "stream" {
			// Modern PDF — try to convert to plain xref via ghostscript
			fmt.Fprintln(os.Stderr, "  Converting xref streams → plain table via ghostscript…")
			normalised, gsErr := normalizePDF(cfg.PDFPath, tmp+"_pdf")
			if gsErr != nil {
				return fmt.Errorf(
					"PDF uses compressed xref streams (PDF 1.5+) and ghostscript is not available to convert it.\n"+
						"  Fix: install ghostscript:  sudo apt install ghostscript\n"+
						"  Or pre-convert your PDF:   gs -dBATCH -dNOPAUSE -dQUIET -dCompatibilityLevel=1.4 -sDEVICE=pdfwrite -sOutputFile=fixed.pdf %s\n"+
						"  Then rerun with fixed.pdf\n"+
						"  (original error: %w)", cfg.PDFPath, gsErr)
			}
			workingPDF = normalised
			// Recalculate delta — normalised PDF may have different size, but delta
			// is based on output file size which hasn't changed, so it stays correct.
			fmt.Fprintln(os.Stderr, "  Normalised successfully.")
		}

		patched, patchErr := patchPDF(workingPDF, delta)
		if patchErr != nil {
			return fmt.Errorf("PDF xref patch failed: %w\n"+
				"  Try pre-converting:  gs -dBATCH -dNOPAUSE -dQUIET -dCompatibilityLevel=1.4 -sDEVICE=pdfwrite -sOutputFile=fixed.pdf %s",
				patchErr, cfg.PDFPath)
		}

		af, err := os.OpenFile(cfg.Output, os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		if _, err = af.Write(objTerm); err != nil {
			af.Close()
			return err
		}
		if _, err = af.Write(patched); err != nil {
			af.Close()
			return err
		}
		af.Close()
	}

	// ── Append raw files ──────────────────────────────────────────────────────
	if len(cfg.Appendables) > 0 {
		step(fmt.Sprintf("Appending %d file(s)…", len(cfg.Appendables)))
		af, err := os.OpenFile(cfg.Output, os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		for _, p := range cfg.Appendables {
			if p == "" {
				continue
			}
			d, err := os.ReadFile(p)
			if err != nil {
				af.Close()
				return fmt.Errorf("read %q: %w", p, err)
			}
			if _, err = af.Write(d); err != nil {
				af.Close()
				return err
			}
		}
		af.Close()
	}

	// ── Merge + append ZIPs ───────────────────────────────────────────────────
	if len(cfg.ZipPaths) > 0 {
		step(fmt.Sprintf("Merging %d ZIP(s)…", len(cfg.ZipPaths)))
		zipData, err := mergeZips(cfg.ZipPaths)
		if err != nil {
			return fmt.Errorf("merge zips: %w", err)
		}
		af, err := os.OpenFile(cfg.Output, os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		_, err = af.Write(zipData)
		af.Close()
		if err != nil {
			return err
		}
		if err := fixZipOffsets(cfg.Output); err != nil {
			fmt.Fprintf(os.Stderr, "  WARNING: ZIP offset fix: %v\n", err)
		}
	}

	return nil
}
