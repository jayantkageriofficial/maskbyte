package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const maxUploadSize = 500 << 20 // 500 MB

func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": "1.0.0"})
}

// saveFormFile saves a single uploaded form field to a temp file.
// Returns empty string (no error) if the field is absent.
func saveFormFile(r *http.Request, field, tmpPrefix string) (string, error) {
	f, fh, err := r.FormFile(field)
	if err != nil {
		return "", nil // field not present — that's fine
	}
	defer f.Close()

	ext := strings.ToLower(filepath.Ext(fh.Filename))
	dest := tmpPrefix + "_" + field + ext
	out, err := os.Create(dest)
	if err != nil {
		return "", fmt.Errorf("create temp file for %s: %w", field, err)
	}
	defer out.Close()

	if _, err := io.Copy(out, f); err != nil {
		return "", fmt.Errorf("write temp file for %s: %w", field, err)
	}
	return dest, nil
}

func handleGenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := r.ParseMultipartForm(maxUploadSize); err != nil {
		jsonError(w, "parse form: "+err.Error(), http.StatusBadRequest)
		return
	}

	tmp := fmt.Sprintf("%s/mb_%016x", os.TempDir(), rand.Uint64())
	outputPath := tmp + "_output.mp4"

	var tempFiles []string
	cleanup := func() {
		for _, f := range tempFiles {
			os.Remove(f)
		}
		// Clean up engine temp files
		for _, suffix := range []string{".png", ".atom", "0.mp4", "1.mp4", "2.mp4", "_pdf_norm.pdf"} {
			os.Remove(tmp + suffix)
		}
		os.Remove(outputPath)
	}
	defer cleanup()

	track := func(path string) string {
		if path != "" {
			tempFiles = append(tempFiles, path)
		}
		return path
	}

	// Save each uploaded file to a temp path
	fields := []string{"image", "media", "html", "pdf", "zip", "tar", "bin", "deb", "exe", "iso"}
	saved := make(map[string]string)
	for _, field := range fields {
		path, err := saveFormFile(r, field, tmp)
		if err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		saved[field] = track(path)
	}

	outputName := r.FormValue("output_name")
	if outputName == "" {
		outputName = "output.mp4"
	}

	cfg := GenerateConfig{
		Output:    outputPath,
		Image:     saved["image"],
		Media:     saved["media"],
		HTMLPath:  saved["html"],
		PDFPath:   saved["pdf"],
		TmpPrefix: tmp,
	}

	if saved["zip"] != "" {
		cfg.ZipPaths = []string{saved["zip"]}
	}
	if saved["tar"] != "" {
		cfg.TarPaths = []string{saved["tar"]}
	}
	if saved["bin"] != "" {
		cfg.BinPaths = []string{saved["bin"]}
	}
	if saved["deb"] != "" {
		cfg.DebPaths = []string{saved["deb"]}
	}
	if saved["exe"] != "" {
		cfg.ExePaths = []string{saved["exe"]}
	}
	if saved["iso"] != "" {
		cfg.Appendables = []string{saved["iso"]}
	}

	if err := GeneratePolyglot(cfg); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	data, err := os.ReadFile(outputPath)
	if err != nil {
		jsonError(w, "read output: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Detect embedded formats for the response header
	formats := detectFormats(data)
	var detected []string
	for _, f := range formats {
		if f.valid {
			detected = append(detected, f.name)
		}
	}

	ct := contentTypeForExt(strings.ToLower(filepath.Ext(outputName)))
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, outputName))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.Header().Set("X-Detected-Formats", strings.Join(detected, ","))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

func handleInspect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := r.ParseMultipartForm(maxUploadSize); err != nil {
		jsonError(w, "parse form: "+err.Error(), http.StatusBadRequest)
		return
	}

	f, fh, err := r.FormFile("file")
	if err != nil {
		jsonError(w, "file field required", http.StatusBadRequest)
		return
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		jsonError(w, "read file: "+err.Error(), http.StatusInternalServerError)
		return
	}

	type formatResult struct {
		Name   string `json:"name"`
		Valid  bool   `json:"valid"`
		Detail string `json:"detail"`
	}

	raw := detectFormats(data)
	results := make([]formatResult, len(raw))
	for i, r := range raw {
		results[i] = formatResult{r.name, r.valid, r.detail}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"filename": fh.Filename,
		"size":     len(data),
		"formats":  results,
	})
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func contentTypeForExt(ext string) string {
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".pdf":
		return "application/pdf"
	case ".ico":
		return "image/x-icon"
	case ".zip":
		return "application/zip"
	case ".tar":
		return "application/x-tar"
	case ".png":
		return "image/png"
	default:
		return "application/octet-stream"
	}
}
