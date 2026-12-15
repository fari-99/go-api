package storages

import (
	"errors"
	"mime"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Upload errors returned to the client as they are (they hold no internal detail).
var (
	ErrFileNotAllowed = errors.New("this file type is not allowed")
	ErrFileTooLarge   = errors.New("file exceeds the maximum allowed size")
	ErrTooManyFiles   = errors.New("too many files in one upload")
	ErrNoFiles        = errors.New("no file was uploaded")
)

// allowedMimes are the sniffed types (without parameters) accepted on upload, besides any
// audio/* and video/*. Everything else is rejected: executables, scripts, HTML, SVG, archives,
// and legacy binary Office files (.doc/.xls/.ppt), which are the usual carriers of macro malware.
// The type is sniffed from the content (storages.DetectContentType), never taken from the client.
var allowedMimes = map[string]bool{
	"image/jpeg":      true,
	"image/png":       true,
	"image/gif":       true,
	"image/webp":      true,
	"application/pdf": true,
	"text/plain":      true,
	"text/csv":        true,
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   true, // docx
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         true, // xlsx
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": true, // pptx
	"application/vnd.oasis.opendocument.text":                                   true, // odt
	"application/vnd.oasis.opendocument.spreadsheet":                            true, // ods
	"application/vnd.oasis.opendocument.presentation":                           true, // odp
}

// AllowedMime reports whether a sniffed content type may be stored.
func AllowedMime(contentType string) bool {
	base, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}

	if allowedMimes[base] {
		return true
	}

	return strings.HasPrefix(base, "audio/") || strings.HasPrefix(base, "video/")
}

const maxFilenameBytes = 255

// SanitizeFilename makes a client-supplied filename safe to store and show to people: it keeps only
// the last path element and drops control and formatting characters, including bidi overrides such
// as U+202E that make "invoice‮fdp.exe" display as "invoiceexe.pdf". Capped at 255 bytes.
func SanitizeFilename(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))

	name = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)

	for len(name) > maxFilenameBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}

	if name == "" || name == "." || name == ".." || name == "/" {
		return "file"
	}
	return name
}

// multipartLimits are the limits of POST /storages/upload, read from env.
type multipartLimits struct {
	MaxFileBytes int64 // UPLOAD_MAX_FILE_MB, default 8
	MaxFiles     int   // UPLOAD_MAX_FILES, default 10
}

func multipartLimitsFromEnv() multipartLimits {
	return multipartLimits{
		MaxFileBytes: envInt64("UPLOAD_MAX_FILE_MB", 8) * 1024 * 1024,
		MaxFiles:     int(envInt64("UPLOAD_MAX_FILES", 10)),
	}
}

// MaxBodyBytes is the cap on the whole request body: every file at its maximum plus 1 MB for
// multipart headers and form fields.
func (l multipartLimits) MaxBodyBytes() int64 {
	return l.MaxFileBytes*int64(l.MaxFiles) + 1<<20
}
