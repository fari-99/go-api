package storages

import (
	"errors"
	"mime"
	"sort"
	"strings"

	"go-api/constant"
)

// FileTypeRule is what a file type (the file_types upload field) decides about a file: who can
// read it, whether the owner may share it by link, and which sniffed types it accepts.
type FileTypeRule struct {
	Visibility string
	Shareable  bool
	accepts    func(baseMime string) bool
}

// fileTypeRules are the only file types accepted on upload. The visibility is copied onto the
// record at upload, so changing a rule here does not change who can read existing files.
var fileTypeRules = map[string]FileTypeRule{
	"documents":   {Visibility: constant.VisibilityPrivate, Shareable: true, accepts: isDocumentMime},
	"attachments": {Visibility: constant.VisibilityPrivate, Shareable: true, accepts: func(string) bool { return true }},
	"media":       {Visibility: constant.VisibilityPrivate, Shareable: true, accepts: isMediaMime},
	"avatars":     {Visibility: constant.VisibilityInternal, accepts: isImageMime},
	"logos":       {Visibility: constant.VisibilityPublic, accepts: isImageMime},
	"products":    {Visibility: constant.VisibilityPublic, accepts: isImageMime},
}

// ErrInvalidFileType is returned when an upload's file type is not one of fileTypeRules.
var ErrInvalidFileType = errors.New("file_types must be one of: " + strings.Join(fileTypeNames(), ", "))

// ErrNotShareable is returned when the owner tries to share a file whose type can't be shared.
var ErrNotShareable = errors.New("this file can not be shared")

// LookupFileType returns the rule of an upload file type.
func LookupFileType(fileType string) (FileTypeRule, bool) {
	rule, ok := fileTypeRules[fileType]
	return rule, ok
}

func knownFileType(fileType string) bool {
	_, ok := fileTypeRules[fileType]
	return ok
}

// Accepts reports whether a sniffed content type is allowed globally (AllowedMime) and by this
// file type.
func (r FileTypeRule) Accepts(contentType string) bool {
	if !AllowedMime(contentType) {
		return false
	}

	base, _, _ := mime.ParseMediaType(contentType)
	return r.accepts(base)
}

// DerivedVisibility is the visibility of a file the server makes from another one (ex: a
// transcoded copy). A share link belongs to the original only, so a shared source gives a private copy.
func DerivedVisibility(source string) string {
	switch source {
	case constant.VisibilityInternal, constant.VisibilityPublic:
		return source
	default:
		return constant.VisibilityPrivate
	}
}

// ValidVisibility reports whether v is one of constant.Visibility*.
func ValidVisibility(v string) bool {
	switch v {
	case constant.VisibilityPrivate, constant.VisibilityShared, constant.VisibilityInternal, constant.VisibilityPublic:
		return true
	}
	return false
}

func fileTypeNames() []string {
	names := make([]string, 0, len(fileTypeRules))
	for name := range fileTypeRules {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func isImageMime(base string) bool { return strings.HasPrefix(base, "image/") }

func isMediaMime(base string) bool {
	return strings.HasPrefix(base, "audio/") || strings.HasPrefix(base, "video/")
}

func isDocumentMime(base string) bool {
	return base == "application/pdf" || strings.HasPrefix(base, "text/") ||
		strings.HasPrefix(base, "application/vnd.openxmlformats-officedocument.") ||
		strings.HasPrefix(base, "application/vnd.oasis.opendocument.")
}
