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
	Use:   "generate <output> <video|audio> [appendable...]",
	Short: "Generate a polyglot file",
	Long: `Generate a single file simultaneously valid as ICO, MP4, and optionally PNG.
Embed HTML, PDF, ZIP, and/or TAR with the corresponding flags.
Any positional arguments after <video|audio> are appended as raw binary data.

Image (--image) is optional. If omitted, the ICO header is written with count=0
(no image entry) and PNG embedding is skipped.

Supported image formats: PNG, JPEG, GIF, BMP, TIFF (converted to RGBA PNG internally).
Image must be 256×256 pixels or smaller for ICO compatibility.

Examples:
  maskbyte generate out.mp4 video.mp4
  maskbyte generate out.mp4 video.mp4 --image icon.png
  maskbyte generate out.mp4 audio.mp3 --image icon.png
  maskbyte generate out.mp4 video.mp4 --image icon.png --pdf doc.pdf
  maskbyte generate out.mp4 video.mp4 --image icon.png --html page.html --pdf doc.pdf
  maskbyte generate out.mp4 video.mp4 --zip a.zip --zip b.zip
  maskbyte generate out.mp4 video.mp4 --tar archive.tar`,

	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) < 2 {
			return fmt.Errorf("requires: <output> <video|audio>")
		}
		return nil
	},

	RunE: func(cmd *cobra.Command, args []string) error {
		output := args[0]
		media := args[1]
		appendables := args[2:]

		imagePath, _ := cmd.Flags().GetString("image")
		htmlPath, _ := cmd.Flags().GetString("html")
		pdfPath, _ := cmd.Flags().GetString("pdf")
		zipPaths, _ := cmd.Flags().GetStringArray("zip")
		tarPaths, _ := cmd.Flags().GetStringArray("tar")
		extraPath, _ := cmd.Flags().GetString("extra")
		verbose, _ := cmd.Flags().GetBool("verbose")
		keepTmp, _ := cmd.Flags().GetBool("keep-tmp")

		// Validate inputs exist.
		if _, err := os.Stat(media); err != nil {
			return fmt.Errorf("media not found: %s", media)
		}
		for _, opt := range []struct{ flag, path string }{
			{"--image", imagePath}, {"--html", htmlPath},
			{"--pdf", pdfPath}, {"--extra", extraPath},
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

		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "  MaskByte — polyglot generator")
		fmt.Fprintln(os.Stderr, "  ─────────────────────────────")
		fmt.Fprintf(os.Stderr, "  Formats : %s\n", strings.Join(formats, " · "))
		fmt.Fprintf(os.Stderr, "  Output  : %s\n", filepath.Clean(output))
		fmt.Fprintln(os.Stderr)

		start := time.Now()
		tmp := fmt.Sprintf("/tmp/bh_%016x", rand.Uint64())

		err := GeneratePolyglot(GenerateConfig{
			Output:      output,
			Image:       imagePath,
			Media:       media,
			HTMLPath:    htmlPath,
			PDFPath:     pdfPath,
			ZipPaths:    zipPaths,
			TarPaths:    tarPaths,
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
	f.StringP("image", "i", "", "Path to image to embed as PNG/ICO (optional; PNG, JPEG, GIF, BMP, TIFF; max 256×256)")
	f.StringP("html", "H", "", "Path to HTML file to embed")
	f.StringP("pdf", "p", "", "Path to PDF file to embed")
	f.StringArrayP("zip", "z", nil, "Path to ZIP archive to append (repeatable; also accepts JAR, APK, DOCX, XLSX, EPUB, ODF)")
	f.StringArrayP("tar", "t", nil, "Path to TAR archive to append (repeatable)")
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
