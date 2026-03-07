package cmd

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var generateCmd = &cobra.Command{
	Use:   "generate <output> [appendable...]",
	Short: "Generate a polyglot file",
Long: `Generate a single file simultaneously valid as ICO, MP4, and optionally PNG.
Embed HTML, PDF, ZIP, TAR, BIN, DEB, and/or EXE with the corresponding flags.
Any positional arguments after <output> are appended as raw binary data.

Both --image and --media are optional:
  - If --media is omitted, a 1-second silent MP4 is generated as the container.
  - If --image is omitted, no PNG/ICO image is embedded.

Supported image formats: PNG, JPEG, GIF, BMP, TIFF, ICO (converted to RGBA PNG internally).
Images larger than 256×256 are automatically downscaled to fit ICO limits.

Examples:
  maskbyte generate out.mp4
  maskbyte generate out.mp4 --image icon.png
  maskbyte generate out.mp4 --media video.mp4
  maskbyte generate out.mp4 --image icon.png --media video.mp4
  maskbyte generate out.mp4 --image icon.png --media audio.mp3
  maskbyte generate out.mp4 --image icon.png --media video.mp4 --pdf doc.pdf
  maskbyte generate out.mp4 --media video.mp4 --html page.html --pdf doc.pdf
  maskbyte generate out.mp4 --media video.mp4 --zip a.zip --zip b.zip
  maskbyte generate out.mp4 --media video.mp4 --tar archive.tar
  maskbyte generate out.mp4 --media video.mp4 --bin payload.bin
  maskbyte generate out.mp4 --media video.mp4 --deb package.deb
  maskbyte generate out.mp4 --media video.mp4 --exe installer.exe`,

	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) < 1 {
			return fmt.Errorf("requires: <output>")
		}
		return nil
	},

	RunE: func(cmd *cobra.Command, args []string) error {
		output := args[0]
		appendables := args[1:]

		imagePath, _ := cmd.Flags().GetString("image")
		mediaPath, _ := cmd.Flags().GetString("media")
		htmlPath, _ := cmd.Flags().GetString("html")
		pdfPath, _ := cmd.Flags().GetString("pdf")
		zipPaths, _ := cmd.Flags().GetStringArray("zip")
		tarPaths, _ := cmd.Flags().GetStringArray("tar")
		binPaths, _ := cmd.Flags().GetStringArray("bin")
		debPaths, _ := cmd.Flags().GetStringArray("deb")
		exePaths, _ := cmd.Flags().GetStringArray("exe")
		extraPath, _ := cmd.Flags().GetString("extra")
		verbose, _ := cmd.Flags().GetBool("verbose")
		keepTmp, _ := cmd.Flags().GetBool("keep-tmp")

		// Validate inputs exist.
		for _, opt := range []struct{ flag, path string }{
			{"--image", imagePath}, {"--media", mediaPath},
			{"--html", htmlPath}, {"--pdf", pdfPath}, {"--extra", extraPath},
		} {
			if opt.path != "" {
				if _, err := os.Stat(opt.path); err != nil {
					return fmt.Errorf("%s file not found: %s", opt.flag, opt.path)
				}
			}
		}
		for _, z := range zipPaths {
			if _, err := os.Stat(z); err != nil {
				return fmt.Errorf("--zip file not found: %s", z)
			}
		}
		for _, t := range tarPaths {
			if _, err := os.Stat(t); err != nil {
				return fmt.Errorf("--tar file not found: %s", t)
			}
		}
		for _, b := range binPaths {
			if _, err := os.Stat(b); err != nil {
				return fmt.Errorf("--bin file not found: %s", b)
			}
		}
		for _, d := range debPaths {
			if _, err := os.Stat(d); err != nil {
				return fmt.Errorf("--deb file not found: %s", d)
			}
		}
		for _, e := range exePaths {
			if _, err := os.Stat(e); err != nil {
				return fmt.Errorf("--exe file not found: %s", e)
			}
		}

		// Build format list for display.
		formats := []string{"ICO", "MP4"}
		if imagePath != "" {
			formats = append(formats, "PNG")
		}
		if htmlPath != "" {
			formats = append(formats, "HTML")
		}
		if pdfPath != "" {
			formats = append(formats, "PDF")
		}
		if len(zipPaths) > 0 {
			formats = append(formats, "ZIP")
		}
		if len(tarPaths) > 0 {
			formats = append(formats, "TAR")
		}
		if len(binPaths) > 0 {
			formats = append(formats, "BIN")
		}
		if len(debPaths) > 0 {
			formats = append(formats, "DEB")
		}
		if len(exePaths) > 0 {
			formats = append(formats, "EXE")
		}

		mediaLabel := mediaPath
		if mediaLabel == "" {
			mediaLabel = "(silent placeholder)"
		}

		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "  MaskByte — polyglot generator")
		fmt.Fprintln(os.Stderr, "  ─────────────────────────────")
		fmt.Fprintf(os.Stderr, "  Formats : %s\n", strings.Join(formats, " · "))
		fmt.Fprintf(os.Stderr, "  Output  : %s\n", filepath.Clean(output))
		fmt.Fprintf(os.Stderr, "  Media   : %s\n", mediaLabel)
		fmt.Fprintln(os.Stderr)

		start := time.Now()
		tmp := fmt.Sprintf("/tmp/bh_%016x", rand.Uint64())

		err := GeneratePolyglot(GenerateConfig{
			Output:      output,
			Image:       imagePath,
			Media:       mediaPath,
			HTMLPath:    htmlPath,
			PDFPath:     pdfPath,
			ZipPaths:    zipPaths,
			TarPaths:    tarPaths,
			BinPaths:    binPaths,
			DebPaths:    debPaths,
			ExePaths:    exePaths,
			ExtraPath:   extraPath,
			Appendables: appendables,
			Verbose:     verbose,
			KeepTmp:     keepTmp,
			TmpPrefix:   tmp,
		})

		fmt.Fprintln(os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  ✗ Failed: %v\n\n", err)
			return err
		}

		fi, _ := os.Stat(output)
		fmt.Fprintf(os.Stderr, "  ✓ Done in %s", time.Since(start).Round(time.Millisecond))
		if fi != nil {
			fmt.Fprintf(os.Stderr, " — %s", formatBytes(fi.Size()))
		}
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr)
		return nil
	},
}

func init() {
	RootCmd.AddCommand(generateCmd)

	f := generateCmd.Flags()
	f.StringP("image", "i", "", "Path to image to embed as PNG/ICO (optional; PNG, JPEG, GIF, BMP, TIFF, ICO; max 256×256)")
	f.StringP("media", "m", "", "Path to video or audio file (optional; silent 1s placeholder generated if omitted)")
	f.StringP("html", "H", "", "Path to HTML file to embed")
	f.StringP("pdf", "p", "", "Path to PDF file to embed")
	f.StringArrayP("zip", "z", nil, "Path to ZIP archive to append (repeatable; also accepts JAR, APK, DOCX, XLSX, EPUB, ODF)")
	f.StringArrayP("tar", "t", nil, "Path to TAR archive to append (repeatable)")
	f.StringArrayP("bin", "b", nil, "Path to BIN file to append (repeatable)")
	f.StringArrayP("deb", "d", nil, "Path to DEB package to append (repeatable)")
	f.StringArrayP("exe", "x", nil, "Path to EXE file to append (repeatable)")
	f.StringP("extra", "e", "", "Path to short (<190 byte) binary to embed in header dead space")
	f.BoolP("verbose", "v", false, "Show ffmpeg/mp4edit output")
	f.Bool("keep-tmp", false, "Keep intermediate temp files (for debugging)")
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
