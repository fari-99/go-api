package storages

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go-api/modules/models"
)

// IsLocalDriver reports whether files are kept on local disk (STORAGE_DRIVER unset or "local").
func IsLocalDriver() bool {
	driver := strings.ToLower(strings.TrimSpace(os.Getenv("STORAGE_DRIVER")))
	return driver == "" || driver == "local"
}

var fileTypePattern = regexp.MustCompile(`^[A-Za-z_-]{1,50}$`)

// ErrInvalidFileType is returned when an upload's file type is not 1-50 letters, "_" or "-".
var ErrInvalidFileType = errors.New("file_types must be 1-50 characters of letters (a-z, A-Z), \"_\" or \"-\"")

// ValidFileType reports whether fileType is 1-50 ASCII letters, "_" or "-" (no digits). The file type
// is used as a folder name in the storage path, so anything else (dots, slashes, ...) could escape
// the storage folder.
func ValidFileType(fileType string) bool {
	return fileTypePattern.MatchString(fileType)
}

// SaveLocalFile moves a file the server produced (ex: a transcoded output) into local storage,
// using the same layout the uploader uses: LOCAL_STORAGE_PATH/<storageType>/<yyyy/mm/dd/><name>.
// It returns the path and filename to store on the storage record. ext includes the dot.
func SaveLocalFile(srcPath, storageType, ext string) (datePath, filename string, err error) {
	basePath := os.Getenv("LOCAL_STORAGE_PATH")
	if basePath == "" {
		return "", "", errors.New("LOCAL_STORAGE_PATH is not set")
	} else if !ValidFileType(storageType) {
		return "", "", fmt.Errorf("invalid storage type %q", storageType)
	}

	datePath = time.Now().Local().Format("2006/01/02/")
	dir := filepath.Join(basePath, storageType, datePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}

	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", "", err
	}
	filename = hex.EncodeToString(random) + ext

	if err := moveFile(srcPath, filepath.Join(dir, filename)); err != nil {
		return "", "", err
	}

	return datePath, filename, nil
}

// RemoveLocalFile deletes the bytes of a storage record kept on local disk.
func RemoveLocalFile(storageModel models.Storages) error {
	basePath := os.Getenv("LOCAL_STORAGE_PATH")
	if basePath == "" {
		return errors.New("LOCAL_STORAGE_PATH is not set")
	}

	err := os.Remove(filepath.Join(basePath, storageModel.Type, storageModel.Path, storageModel.Filename))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// moveFile renames src to dst, copying when they are on different filesystems (ex: /tmp is tmpfs).
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}

	_ = os.Remove(src)
	return nil
}
