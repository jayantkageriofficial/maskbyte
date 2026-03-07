package cmd

import (
	"os"

	"github.com/spf13/cobra"
)

var RootCmd = &cobra.Command{
	Use:   "maskbyte",
	Short: "Polyglot file generator — hide data in plain sight",
	Long: `MaskByte creates a single file simultaneously valid as multiple formats:

  Always embedded:
    ICO · MP4

  Optional (add the corresponding flag):
    PNG     --image   embed an image (PNG/JPEG/GIF/BMP/TIFF → RGBA PNG, max 256×256)
    HTML    --html    embed a web page
    PDF     --pdf     embed a PDF document
    ZIP     --zip     append a ZIP archive (also JAR, APK, DOCX, XLSX, EPUB, ODF)
    TAR     --tar     append a TAR archive

  Raw append:
    Any extra positional arguments are appended as raw binary data.

Each format parser only reads the bytes it cares about.
Everything else hides in plain sight.

Requires: ffmpeg, ffprobe, mp4edit (in the same directory as the binary)`,
}

func Execute() {
	if err := RootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func init() {
	RootCmd.CompletionOptions.DisableDefaultCmd = true
}
