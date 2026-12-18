package storages

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"go-api/modules/models"
)

func TestAllowedMime(t *testing.T) {
	cases := map[string]bool{
		"image/jpeg":                true,
		"image/png":                 true,
		"application/pdf":           true,
		"text/plain; charset=utf-8": true,
		"audio/mpeg":                true,
		"video/mp4":                 true,
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document": true,
		"text/html; charset=utf-8":                      false,
		"image/svg+xml":                                 false,
		"application/x-elf":                             false,
		"application/vnd.microsoft.portable-executable": false,
		"application/x-msdownload":                      false,
		"application/zip":                               false,
		"application/msword":                            false, // legacy binary Office: macro carrier
		"application/x-sh":                              false,
		"application/octet-stream":                      false,
		"":                                              false,
	}

	for contentType, want := range cases {
		if got := AllowedMime(contentType); got != want {
			t.Errorf("AllowedMime(%q) = %v, want %v", contentType, got, want)
		}
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		"invoice.pdf":            "invoice.pdf",
		"invoice\u202Efdp.exe":   "invoicefdp.exe", // right-to-left override removed
		"../../etc/passwd":       "passwd",
		`C:\Users\me\cv.docx`:    "cv.docx",
		"a\r\nb\x00.txt":         "ab.txt",
		"  spaced  ":             "spaced",
		"":                       "file",
		"..":                     "file",
		"\u200B":                 "file", // zero-width space only
		"résumé.pdf":             "résumé.pdf",
		strings.Repeat("é", 200): strings.Repeat("é", 127), // 255 bytes, cut on a rune boundary
	}

	for input, want := range cases {
		if got := SanitizeFilename(input); got != want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", input, got, want)
		}
	}
}

type uploadPart struct {
	name    string
	content []byte
}

// postUpload sends a multipart upload to a controller backed by a service without repo or user:
// every case here must be rejected before either is touched.
func postUpload(t *testing.T, limits multipartLimits, parts ...uploadPart) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("file_types", "documents")
	for _, part := range parts {
		w, _ := writer.CreateFormFile("file", part.name)
		_, _ = w.Write(part.content)
	}
	_ = writer.Close()

	router := gin.New()
	router.POST("/upload", controller{service: NewService(nil), limits: limits}.UploadAction)

	req := httptest.NewRequest(http.MethodPost, "/upload", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestUploadActionRejectsBeforeWriting(t *testing.T) {
	storagePath := t.TempDir()
	t.Setenv("STORAGE_DRIVER", "local")
	t.Setenv("LOCAL_STORAGE_PATH", storagePath)

	limits := multipartLimits{MaxFileBytes: 1024, MaxFiles: 2}
	pdf := uploadPart{"a.pdf", []byte("%PDF-1.4 fine")}
	html := uploadPart{"photo.jpg", []byte("<!DOCTYPE html><html><script>steal()</script></html>")}
	elf := uploadPart{"report.pdf", append([]byte("\x7fELF\x02\x01\x01"), make([]byte, 64)...)}
	big := uploadPart{"big.txt", bytes.Repeat([]byte("a"), 2048)}

	cases := []struct {
		name     string
		parts    []uploadPart
		wantCode int
		wantErr  string
	}{
		{"html disguised as jpg", []uploadPart{html}, http.StatusBadRequest, "file_not_allowed"},
		{"executable disguised as pdf", []uploadPart{elf}, http.StatusBadRequest, "file_not_allowed"},
		{"one bad file rejects the batch", []uploadPart{pdf, html}, http.StatusBadRequest, "file_not_allowed"},
		{"file over the per-file limit", []uploadPart{big}, http.StatusRequestEntityTooLarge, "file_too_large"},
		{"too many files", []uploadPart{pdf, pdf, pdf}, http.StatusBadRequest, "too_many_files"},
		{"no files", nil, http.StatusBadRequest, "no_files"},
	}

	for _, c := range cases {
		rec := postUpload(t, limits, c.parts...)
		if rec.Code != c.wantCode || !strings.Contains(rec.Body.String(), c.wantErr) {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body.String(), c.wantCode, c.wantErr)
		}
	}

	assertNoStoredFiles(t, storagePath)
}

func TestUploadActionBodyLimit(t *testing.T) {
	storagePath := t.TempDir()
	t.Setenv("LOCAL_STORAGE_PATH", storagePath)

	// MaxBodyBytes = 1 KB * 1 + 1 MB, so a 2 MB body is cut off while parsing
	limits := multipartLimits{MaxFileBytes: 1024, MaxFiles: 1}
	rec := postUpload(t, limits, uploadPart{"big.txt", bytes.Repeat([]byte("a"), 2<<20)})

	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "request_too_large") {
		t.Errorf("got %d %s, want 413 request_too_large", rec.Code, rec.Body.String())
	}

	entries, _ := os.ReadDir(storagePath)
	if len(entries) != 0 {
		t.Errorf("files were written: %v", entries)
	}
}

func TestRemoveStoredFilesDeletesLocalOrphans(t *testing.T) {
	storagePath := t.TempDir()
	t.Setenv("STORAGE_DRIVER", "local")
	t.Setenv("LOCAL_STORAGE_PATH", storagePath)

	datePath, filename, err := SaveLocalFile(writeTemp(t, "orphan"), "docs", ".txt")
	if err != nil {
		t.Fatal(err)
	}

	removeStoredFiles([]models.Storages{{Type: "docs", Path: datePath, Filename: filename}})

	if _, err := os.Stat(filepath.Join(storagePath, "docs", datePath, filename)); !os.IsNotExist(err) {
		t.Errorf("orphan file still exists, err = %v", err)
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
