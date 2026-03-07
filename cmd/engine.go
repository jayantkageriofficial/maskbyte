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
//  Shifts all byte offsets in the xref table by delta bytes.
// ─────────────────────────────────────────────────────────────

func patchPDF(pdfData []byte, delta int) ([]byte, error) {
	out := make([]byte, len(pdfData))
	copy(out, pdfData)

	// Find xref table
	xrefIdx := bytes.Index(out, []byte("\nxref"))
	if xrefIdx < 0 {
		xrefIdx = bytes.Index(out, []byte("xref"))
		if xrefIdx < 0 {
			return nil, fmt.Errorf("xref not found")
		}
	} else {
		xrefIdx++ // skip leading \n
	}

	// Find startxref keyword
	sxrefIdx := bytes.Index(out, []byte("startxref"))
	if sxrefIdx < 0 {
		return nil, fmt.Errorf("startxref not found")
	}

	// Walk xref table entries — each is exactly 20 bytes
	// Format per entry: "0000000000 00000 n \r\n" or "... n \n " (20 bytes)
	pos := xrefIdx + 4 // skip "xref"
	for pos < sxrefIdx {
		// Skip whitespace / blank lines
		for pos < sxrefIdx && (out[pos] == '\n' || out[pos] == '\r' || out[pos] == ' ') {
			pos++
		}
		if pos >= sxrefIdx {
			break
		}

		// Read a line
		lineEnd := bytes.IndexByte(out[pos:], '\n')
		if lineEnd < 0 {
			break
		}
		line := strings.TrimSpace(string(out[pos : pos+lineEnd]))
		parts := strings.Fields(line)

		if len(parts) == 2 {
			// Subsection header: "first_obj count"
			count, err := strconv.Atoi(parts[1])
			if err != nil {
				pos += lineEnd + 1
				continue
			}
			pos += lineEnd + 1

			// Patch `count` entries
			for i := 0; i < count; i++ {
				if pos+20 > len(out) {
					break
				}
				// Only patch in-use entries (contain " n")
				entryType := strings.TrimSpace(string(out[pos+12 : pos+14]))
				if entryType == "n" {
					offStr := strings.TrimSpace(string(out[pos : pos+10]))
					offVal, err := strconv.Atoi(offStr)
					if err == nil && offVal > 0 {
						copy(out[pos:pos+10], []byte(padLeft(strconv.Itoa(offVal+delta), 10)))
					}
				}
				pos += 20
			}
		} else {
			pos += lineEnd + 1
		}
	}

	// Patch startxref value
	// Format: "startxref\n<number>\n%%EOF"
	afterSx := sxrefIdx + len("startxref")
	// skip newline
	for afterSx < len(out) && (out[afterSx] == '\n' || out[afterSx] == '\r') {
		afterSx++
	}
	valEnd := bytes.IndexByte(out[afterSx:], '\n')
	if valEnd < 0 {
		return nil, fmt.Errorf("startxref value not terminated")
	}
	sxVal, err := strconv.Atoi(strings.TrimSpace(string(out[afterSx : afterSx+valEnd])))
	if err != nil {
		return nil, fmt.Errorf("parse startxref: %w", err)
	}

	newTail := fmt.Sprintf("startxref\n%d\n%%%%EOF\n", sxVal+delta)
	out = append(out[:sxrefIdx], []byte(newTail)...)

	return out, nil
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

		// Write PDF magic into header dead space
		hdr[free] = '\n'
		copy(hdr[free+1:free+10], pdfData[:9]) // "%PDF-x.x"
		free += 10

		// Calculate stream object header with self-consistent length.
		// The length value = (size of tmp2.mp4) - (position of stream header in file) - (length of stream header string itself)
		// We iterate until the value stabilises (converges in 2–3 steps).
		mp4Size := len(mp4Bytes)
		headerPos := free // position inside hdr where stream header will go

		streamHdr := ""
		for i := 0; i < 30; i++ {
			candidate := fmt.Sprintf("\n1 0 obj\n<</Length %d>>\nstream\n",
				mp4Size-headerPos-len(streamHdr))
			if candidate == streamHdr {
				break
			}
			streamHdr = candidate
		}

		if free+len(streamHdr) >= 240 {
			return fmt.Errorf(
				"PDF stream header won't fit in ftyp dead space (need %d bytes at offset %d, max 240)",
				len(streamHdr), free)
		}
		copy(hdr[free:], []byte(streamHdr))
		free += len(streamHdr)
	}
	_ = free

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
	fd.Close()
	if err != nil {
		return err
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
		// delta = bytes that come before the PDF in the final file
		delta := outputSize + len(objTerm)

		patched, patchErr := patchPDF(pdfData, delta)
		if patchErr != nil {
			fmt.Fprintf(os.Stderr, "  WARNING: xref patch failed (%v) — PDF may not open correctly\n", patchErr)
			patched = pdfData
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
