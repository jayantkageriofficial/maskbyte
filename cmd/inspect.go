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
Detects: ICO, MP4, PNG, HTML, PDF, ZIP, JPEG, GIF, WebM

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

	// ICO
	if data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0 {
		add("ICO", true, fmt.Sprintf("%d image(s)", binary.LittleEndian.Uint16(data[4:6])))
	} else {
		add("ICO", false, "no signature at offset 0")
	}

	// MP4
	ftypIdx := bytes.Index(data, []byte("ftyp"))
	if ftypIdx > 0 && ftypIdx <= 12 {
		brand := strings.TrimSpace(string(data[ftypIdx+4 : ftypIdx+8]))
		add("MP4", true, fmt.Sprintf("ftyp at +%d, brand=%q", ftypIdx, brand))
	} else {
		add("MP4", false, "no ftyp atom near start")
	}

	// PNG
	pngMagic := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	if idx := bytes.Index(data, pngMagic); idx >= 0 {
		add("PNG", true, fmt.Sprintf("PNG magic at +%d", idx))
	} else {
		add("PNG", false, "no PNG magic bytes")
	}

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
		add("PDF", true, fmt.Sprintf("%%PDF at +%d", idx))
	} else {
		add("PDF", false, "no %PDF in first 1KB")
	}

	// ZIP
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

	// JPEG
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		add("JPEG", true, "SOI at offset 0")
	}

	// GIF
	if len(data) >= 6 && (string(data[:6]) == "GIF89a" || string(data[:6]) == "GIF87a") {
		add("GIF", true, string(data[:6]))
	}

	// WebM
	if len(data) >= 4 && data[0] == 0x1A && data[1] == 0x45 && data[2] == 0xDF && data[3] == 0xA3 {
		add("WebM", true, "EBML at offset 0")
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
