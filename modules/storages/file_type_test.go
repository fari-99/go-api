package storages

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestValidFileType(t *testing.T) {
	cases := map[string]bool{
		"docs": true, "Avatars": true, "media": true, "user_docs": true, "user-docs": true, "_-": true,
		"":                       false,
		"user.docs":              false,
		"docs_2":                 false,
		"docs1":                  false,
		"../../etc":              false,
		"a/b":                    false,
		"a b":                    false,
		"dokumén":                false, // ASCII letters only
		"docs\n":                 false,
		string(make([]byte, 51)): false,
	}
	cases[string(bytes.Repeat([]byte("a"), 50))] = true
	cases[string(bytes.Repeat([]byte("a"), 51))] = false

	for fileType, want := range cases {
		if got := ValidFileType(fileType); got != want {
			t.Errorf("ValidFileType(%q) = %v, want %v", fileType, got, want)
		}
	}
}

func TestUploadRejectsInvalidFileType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	storagePath := t.TempDir()
	t.Setenv("STORAGE_DRIVER", "local")
	t.Setenv("LOCAL_STORAGE_PATH", storagePath)

	for _, fileTypes := range [][]string{nil, {"../../etc"}, {"docs2"}, {"user.docs"}, {""}} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, fileType := range fileTypes {
			_ = writer.WriteField("file_types", fileType)
		}
		part, _ := writer.CreateFormFile("file", "a.txt")
		_, _ = part.Write([]byte("hello"))
		_ = writer.Close()

		// no repo and no user: the type must be rejected before either is touched
		router := gin.New()
		router.POST("/upload", controller{service: NewService(nil)}.UploadAction)

		req := httptest.NewRequest(http.MethodPost, "/upload", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte("invalid_file_type")) {
			t.Errorf("file_types %q: %d %s", fileTypes, rec.Code, rec.Body.String())
		}
	}

	entries, _ := os.ReadDir(storagePath)
	if len(entries) != 0 {
		t.Errorf("files were written for a rejected upload: %v", entries)
	}
}

func TestSaveLocalFileRejectsInvalidType(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_PATH", t.TempDir())
	if _, _, err := SaveLocalFile("/nonexistent", "../x", ".m4a"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want invalid storage type", err)
	}
}
