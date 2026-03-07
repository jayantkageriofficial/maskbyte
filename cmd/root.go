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

  Optional flags:
    --image   embed an image as PNG/ICO (PNG, JPEG, GIF, BMP, TIFF; max 256×256)
    --media   video or audio source (silent 1s placeholder used if omitted)
    --html    embed a web page
    --pdf     embed a PDF document
    --zip     append a ZIP archive (also JAR, APK, DOCX, XLSX, EPUB, ODF)
    --tar     append a TAR archive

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
