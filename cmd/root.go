package cmd

import (
	"os"

	"github.com/spf13/cobra"
)

var RootCmd = &cobra.Command{
	Use:   "maskbyte",
	Short: "Polyglot file generator — hide data in plain sight",
	Long: `MaskByte creates a single file simultaneously valid as multiple formats:
  ICO · MP4 · PNG  (always)
  HTML             (add --html)
  PDF              (add --pdf)
  ZIP              (add --zip)

Each format only reads the bytes it cares about. Everything else hides in plain sight.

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
