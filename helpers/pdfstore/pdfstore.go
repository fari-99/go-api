// Package pdfstore keeps PDF versions on the local volume (PRD §10.5).
//
// Keys are relative, `{hospital_id}/{invoice_id}/v{version}-{sha256}.pdf`, and
// never come from user input. Writes go to a temporary file in the target
// directory, are flushed to disk and renamed into place, so a reader never sees
// a partial file. A stored file is never overwritten or modified.
//
// go-helper's local storage driver picks its own paths and file names, so it
// cannot give these keys or the write-then-rename guarantee; this is the same
// idea with the layout the PRD fixes. The S3 driver remains the path for §17.
package pdfstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const Driver = "local"

var ErrExists = errors.New("pdfstore: key already exists")

type Store struct {
	Root string
}

// FromEnv uses PDF_STORAGE_ROOT (default ./storages/pdf).
func FromEnv() Store {
	root := os.Getenv("PDF_STORAGE_ROOT")
	if root == "" {
		root = "./storages/pdf"
	}
	return Store{Root: root}
}

// Sum returns the hex sha256 of data.
func Sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// Key builds the relative storage key of a PDF version.
func Key(hospitalID, invoiceID uint64, version int, sha string) string {
	return fmt.Sprintf("%d/%d/v%d-%s.pdf", hospitalID, invoiceID, version, sha)
}

func (s Store) path(key string) (string, error) {
	if key == "" || filepath.IsAbs(key) || strings.Contains(key, "..") {
		return "", fmt.Errorf("pdfstore: invalid key %q", key)
	}
	return filepath.Join(s.Root, filepath.FromSlash(key)), nil
}

// Put writes data under key: temp file in the same directory, fsync, rename.
func (s Store) Put(key string, data []byte) error {
	path, err := s.path(key)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return ErrExists
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpName, 0o640); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}

	// Flush the directory entry too, so the rename survives a crash.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Open returns the stored file for reading.
func (s Store) Open(key string) (*os.File, error) {
	path, err := s.path(key)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

// Verify checks that key exists and matches sha (used by the restore check).
func (s Store) Verify(key, sha string) error {
	f, err := s.Open(key)
	if err != nil {
		return err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sha {
		return fmt.Errorf("pdfstore: sha256 mismatch for %s: got %s", key, got)
	}
	return nil
}

// Remove deletes an orphaned file whose database row was never committed.
func (s Store) Remove(key string) error {
	path, err := s.path(key)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
