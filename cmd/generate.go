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
	Use:   "generate <output> <image> <video|audio> [appendable...]",
	Short: "Generate a polyglot file",
	Long: `Generate a single file that is simultaneously valid as ICO, MP4, and PNG.
Optionally embed HTML, PDF, and/or ZIP with the corresponding flags.

Examples:
  maskbyte generate out.mp4 icon.png video.mp4
  maskbyte generate out.mp4 icon.png video.mp4 --pdf doc.pdf
  maskbyte generate out.mp4 icon.png video.mp4 --html page.html --pdf doc.pdf
  maskbyte generate out.mp4 icon.png video.mp4 --zip a.zip --zip b.zip`,

	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) < 3 {
			return fmt.Errorf("requires: <output> <image> <video|audio>")
		}
		return nil
	},

	RunE: func(cmd *cobra.Command, args []string) error {
		output := args[0]
		image := args[1]
		media := args[2]
		appendables := args[3:]

		htmlPath, _ := cmd.Flags().GetString("html")
		pdfPath, _ := cmd.Flags().GetString("pdf")
		zipPaths, _ := cmd.Flags().GetStringArray("zip")
		extraPath, _ := cmd.Flags().GetString("extra")
		verbose, _ := cmd.Flags().GetBool("verbose")
		keepTmp, _ := cmd.Flags().GetBool("keep-tmp")

		// Validate required input files exist
		for _, check := range []struct{ label, path string }{
			{"image", image}, {"media", media},
		} {
			if _, err := os.Stat(check.path); err != nil {
				return fmt.Errorf("%s not found: %s", check.label, check.path)
			}
		}
		for _, opt := range []struct{ flag, path string }{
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

		// Print summary header
		formats := []string{"ICO", "MP4", "PNG"}
		if htmlPath != "" {
			formats = append(formats, "HTML")
		}
		if pdfPath != "" {
			formats = append(formats, "PDF")
		}
		if len(zipPaths) > 0 {
			formats = append(formats, "ZIP")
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
			Image:       image,
			Media:       media,
			HTMLPath:    htmlPath,
			PDFPath:     pdfPath,
			ZipPaths:    zipPaths,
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
	f.StringP("html", "H", "", "Path to HTML file to embed")
	f.StringP("pdf", "p", "", "Path to PDF file to embed")
	f.StringArrayP("zip", "z", nil, "Path to ZIP archive to append (repeatable)")
	f.StringP("extra", "e", "", "Path to short (<190 byte) binary to embed in header")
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
