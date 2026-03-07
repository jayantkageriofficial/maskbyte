package cmd

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

var inspectCmd = &cobra.Command{
	Use:   "inspect <file>",
	Short: "Detect which polyglot formats a file contains",
	Long: `Scan a file and report which format signatures are present.

Detects: ICO, MP4, PNG, HTML, PDF, ZIP, JPEG, GIF, WebM,
         MP3, WAV, FLAC, OGG, TAR, RAR, 7Z, GZIP,
         ELF, PE/EXE, BMP, TIFF, DEB

Example:
  maskbyte inspect output.mp4
  maskbyte inspect output.mp4 --atoms`,

	Args: cobra.ExactArgs(1),

	RunE: func(cmd *cobra.Command, args []string) error {
		path := args[0]
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read file: %w", err)
		}
		fi, _ := os.Stat(path)

		fmt.Fprintln(os.Stderr)
		fmt.Fprintf(os.Stderr, "  File : %s\n", path)
		fmt.Fprintf(os.Stderr, "  Size : %s\n", formatBytes(fi.Size()))
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "  Format signatures:")
		fmt.Fprintln(os.Stderr)

		for _, r := range detectFormats(data) {
			mark := "✓"
			if !r.valid {
				mark = "✗"
			}
			fmt.Fprintf(os.Stderr, "    %s  %-8s  %s\n", mark, r.name, r.detail)
		}
		fmt.Fprintln(os.Stderr)

		showAtoms, _ := cmd.Flags().GetBool("atoms")
		if showAtoms {
			fmt.Fprintln(os.Stderr, "  MP4 atom tree:")
			fmt.Fprintln(os.Stderr)
			walkAtoms(data, 0, 2)
			fmt.Fprintln(os.Stderr)
		}
		return nil
	},
}

func init() {
	RootCmd.AddCommand(inspectCmd)
	inspectCmd.Flags().Bool("atoms", false, "Print MP4 atom tree")
}

type fmtResult struct {
	name, detail string
	valid        bool
}

func detectFormats(data []byte) []fmtResult {
	if len(data) < 8 {
		return nil
	}
	var out []fmtResult
	add := func(name string, ok bool, detail string) {
		out = append(out, fmtResult{name, detail, ok})
	}

	// ── Container / image formats ─────────────────────────────────────────────

	// ICO
	if data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0 {
		add("ICO", true, fmt.Sprintf("%d image(s)", binary.LittleEndian.Uint16(data[4:6])))
	} else {
		add("ICO", false, "no signature at offset 0")
	}

	// MP4 / MOV — ftyp atom within first 12 bytes
	ftypIdx := bytes.Index(data, []byte("ftyp"))
	if ftypIdx > 0 && ftypIdx <= 12 {
		brand := strings.TrimSpace(string(data[ftypIdx+4 : ftypIdx+8]))
		add("MP4", true, fmt.Sprintf("ftyp at +%d, brand=%q", ftypIdx, brand))
	} else {
		add("MP4", false, "no ftyp atom near start")
	}

	// PNG
	if idx := bytes.Index(data, pngMagic); idx >= 0 {
		add("PNG", true, fmt.Sprintf("PNG magic at +%d", idx))
	} else {
		add("PNG", false, "no PNG magic bytes")
	}

	// JPEG
	if data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		add("JPEG", true, "SOI marker at offset 0")
	}

	// GIF
	if len(data) >= 6 && (string(data[:6]) == "GIF89a" || string(data[:6]) == "GIF87a") {
		add("GIF", true, string(data[:6]))
	}

	// BMP
	if data[0] == 0x42 && data[1] == 0x4D {
		size := binary.LittleEndian.Uint32(data[2:6])
		add("BMP", true, fmt.Sprintf("BM signature, declared size %d bytes", size))
	}

	// TIFF (little-endian: II 2A 00, big-endian: MM 00 2A)
	if len(data) >= 4 {
		if data[0] == 0x49 && data[1] == 0x49 && data[2] == 0x2A && data[3] == 0x00 {
			add("TIFF", true, "little-endian (II)")
		} else if data[0] == 0x4D && data[1] == 0x4D && data[2] == 0x00 && data[3] == 0x2A {
			add("TIFF", true, "big-endian (MM)")
		}
	}

	// WebM / MKV — EBML header
	if data[0] == 0x1A && data[1] == 0x45 && data[2] == 0xDF && data[3] == 0xA3 {
		add("WebM", true, "EBML header at offset 0")
	}

	// ── Document formats ──────────────────────────────────────────────────────

	// HTML
	for _, marker := range [][]byte{[]byte("<html"), []byte("<!DOCTYPE"), []byte("-->")} {
		if idx := bytes.Index(data, marker); idx >= 0 {
			add("HTML", true, fmt.Sprintf("%q at +%d", string(marker), idx))
			goto doneHTML
		}
	}
	add("HTML", false, "no HTML markers")
doneHTML:

	// PDF
	if idx := bytes.Index(data, []byte("%PDF")); idx >= 0 && idx < 1024 {
		version := ""
		if idx+8 < len(data) {
			version = strings.TrimSpace(string(data[idx : idx+8]))
		}
		add("PDF", true, fmt.Sprintf("%%PDF at +%d (%s)", idx, version))
	} else {
		add("PDF", false, "no %PDF in first 1 KB")
	}

	// ── Archive formats ───────────────────────────────────────────────────────

	// ZIP / JAR / APK / DOCX / XLSX / EPUB / ODF
	lfhIdx := bytes.Index(data, []byte{0x50, 0x4b, 0x03, 0x04})
	eocdIdx := -1
	for i := len(data) - 22; i >= 0; i-- {
		if bytes.Equal(data[i:i+4], []byte{0x50, 0x4b, 0x05, 0x06}) {
			eocdIdx = i
			break
		}
	}
	if lfhIdx >= 0 && eocdIdx >= 0 {
		add("ZIP", true, fmt.Sprintf("local header +%d, EOCD +%d", lfhIdx, eocdIdx))
	} else {
		add("ZIP", false, "no complete ZIP structure")
	}

	// TAR — ustar magic at byte 257
	if len(data) >= 265 {
		magic := string(data[257:262])
		if magic == "ustar" {
			variant := strings.TrimRight(string(data[257:265]), "\x00")
			add("TAR", true, fmt.Sprintf("ustar magic at offset 257, variant=%q", variant))
		}
	}

	// RAR — "Rar!\x1a\x07"
	if bytes.HasPrefix(data, []byte("Rar!\x1a\x07")) {
		version := "RAR 1.5–4.x"
		if len(data) > 6 && data[6] == 0x01 {
			version = "RAR 5.0+"
		}
		add("RAR", true, version)
	}

	// 7-Zip — "7z\xBC\xAF\x27\x1C"
	if bytes.HasPrefix(data, []byte("7z\xBC\xAF\x27\x1C")) {
		ver := ""
		if len(data) >= 8 {
			ver = fmt.Sprintf(" v%d.%d", data[6], data[7])
		}
		add("7Z", true, "7z signature"+ver)
	}

	// GZIP — 0x1F 0x8B
	if data[0] == 0x1F && data[1] == 0x8B {
		cm := "deflate"
		if data[2] != 8 {
			cm = fmt.Sprintf("method %d", data[2])
		}
		add("GZIP", true, fmt.Sprintf("gzip magic at offset 0, compression=%s", cm))
	}

	// ── Audio formats ─────────────────────────────────────────────────────────

	// MP3 — ID3v2 tag or MPEG frame sync
	if bytes.HasPrefix(data, []byte("ID3")) && len(data) >= 5 {
		add("MP3", true, fmt.Sprintf("ID3v2.%d.%d tag", data[3], data[4]))
	} else if data[0] == 0xFF && (data[1]&0xE0 == 0xE0) {
		add("MP3", true, "MPEG frame sync at offset 0")
	}

	// WAV — RIFF....WAVE
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		size := binary.LittleEndian.Uint32(data[4:8])
		add("WAV", true, fmt.Sprintf("RIFF/WAVE, chunk size %d", size))
	}

	// FLAC
	if bytes.HasPrefix(data, []byte("fLaC")) {
		add("FLAC", true, "fLaC stream marker at offset 0")
	}

	// OGG
	if bytes.HasPrefix(data, []byte("OggS")) {
		add("OGG", true, "OggS capture pattern at offset 0")
	}

	// ── Executable formats ────────────────────────────────────────────────────

	// ELF (Linux/Unix executable or shared library)
	if bytes.HasPrefix(data, []byte("\x7FELF")) && len(data) >= 6 {
		class := map[byte]string{1: "32-bit", 2: "64-bit"}[data[4]]
		endian := map[byte]string{1: "LE", 2: "BE"}[data[5]]
		add("ELF", true, fmt.Sprintf("%s %s", class, endian))
	}

	// PE / EXE / DLL (Windows executable)
	if bytes.HasPrefix(data, []byte("MZ")) {
		add("PE/EXE", true, "MZ signature (Windows executable or DLL)")
	}

	// DEB — Debian package (AR archive: "!<arch>\n")
	if bytes.HasPrefix(data, []byte("!<arch>\n")) {
		add("DEB", true, "AR archive signature (Debian package)")
	}

	return out
}

func walkAtoms(data []byte, offset, indent int) {
	prefix := strings.Repeat("  ", indent)
	containers := map[string]bool{
		"moov": true, "trak": true, "mdia": true,
		"minf": true, "stbl": true, "udta": true, "edts": true,
	}
	for offset+8 <= len(data) {
		size := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		name := strings.Map(func(r rune) rune {
			if r < 32 || r > 126 {
				return '?'
			}
			return r
		}, string(data[offset+4:offset+8]))

		if size == 0 {
			fmt.Fprintf(os.Stderr, "%s[%s] extends to EOF\n", prefix, name)
			break
		}
		if size < 8 || offset+size > len(data) {
			fmt.Fprintf(os.Stderr, "%s[%s] invalid size %d\n", prefix, name, size)
			break
		}
		if containers[string(data[offset+4:offset+8])] {
			fmt.Fprintf(os.Stderr, "%s[%s] %d bytes (container)\n", prefix, name, size)
			walkAtoms(data[offset+8:offset+size], 0, indent+1)
		} else {
			fmt.Fprintf(os.Stderr, "%s[%s] %d bytes\n", prefix, name, size)
		}
		offset += size
	}
}
