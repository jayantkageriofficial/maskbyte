package cmd

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the MaskByte HTTP API server",
	Long: `Start the MaskByte web server.

Endpoints:
  POST /api/generate  — generate a polyglot file (multipart/form-data)
  POST /api/inspect   — detect formats in an uploaded file
  GET  /api/health    — health check

Requires ffmpeg, ffprobe, and mp4edit in the current working directory.

Examples:
  maskbyte serve
  maskbyte serve --port 9090
  maskbyte serve --static ./frontend/dist`,

	RunE: func(cmd *cobra.Command, args []string) error {
		port, _ := cmd.Flags().GetString("port")
		staticDir, _ := cmd.Flags().GetString("static")

		mux := http.NewServeMux()
		mux.HandleFunc("/api/generate", corsMiddleware(handleGenerate))
		mux.HandleFunc("/api/inspect", corsMiddleware(handleInspect))
		mux.HandleFunc("/api/health", corsMiddleware(handleHealth))

		if staticDir != "" {
			if _, err := os.Stat(staticDir); err == nil {
				mux.Handle("/", http.FileServer(http.Dir(staticDir)))
				fmt.Fprintf(os.Stderr, "  Serving static files from: %s\n", staticDir)
			}
		}

		addr := ":" + port
		fmt.Fprintf(os.Stderr, "\n  MaskByte API server\n")
		fmt.Fprintf(os.Stderr, "  Listening on http://localhost%s\n\n", addr)

		srv := &http.Server{
			Addr:         addr,
			Handler:      mux,
			ReadTimeout:  10 * time.Minute,
			WriteTimeout: 10 * time.Minute,
			IdleTimeout:  2 * time.Minute,
		}
		return srv.ListenAndServe()
	},
}

func corsMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "X-Detected-Formats, Content-Disposition, Content-Length")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

func init() {
	RootCmd.AddCommand(serveCmd)
	serveCmd.Flags().StringP("port", "p", "8080", "Port to listen on")
	serveCmd.Flags().String("static", "./frontend/dist", "Path to static frontend files to serve")
}
