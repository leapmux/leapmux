package uploads

import (
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	// maxFileNameBytes is the longest file name that the common file systems
	// store. Linux counts bytes. macOS and Windows count larger units, so a name
	// within this limit fits there too.
	maxFileNameBytes = 255
	// maxExtensionBytes is the longest suffix that uniqueName keeps as an
	// extension. A longer one, as in "1. A long title", is part of the title.
	maxExtensionBytes = 16
)

// imageExtensions holds the accepted file extensions for each supported image
// MIME type, with the preferred extension first. A file whose name has none of
// them gets the first one, because an agent's file reader decides by the
// extension whether a file is an image.
var imageExtensions = map[string][]string{
	contracts.AttachmentMediaImageMIMEPng:  {".png"},
	contracts.AttachmentMediaImageMIMEJpeg: {".jpg", ".jpeg"},
	contracts.AttachmentMediaImageMIMEGif:  {".gif"},
	contracts.AttachmentMediaImageMIMEWebp: {".webp"},
}

// SanitizeBaseName returns the base name of filename that a file may take,
// or fallback when filename has none.
//
// It reads filename with slash semantics on every platform, so a Windows
// backslash separator cannot survive into the name. It replaces Windows-illegal
// characters (`:<>\"|?*`) and control characters with `_`, trims trailing dots
// and spaces, and prefixes Windows reserved device names so the result stays
// valid on every OS and on one line where a message states it. It does not limit
// the length; uniqueName does.
func SanitizeBaseName(filename, fallback string) string {
	base := path.Base(path.Clean("/" + strings.ReplaceAll(filename, `\`, "/")))
	if base == "" || base == "." || base == "/" || base == ".." {
		return fallback
	}
	base = strings.Map(func(r rune) rune {
		switch r {
		case ':', '<', '>', '"', '|', '?', '*':
			return '_'
		}
		if unicode.IsControl(r) {
			return '_'
		}
		return r
	}, base)
	base = strings.TrimRight(base, " .")
	if base == "" || base == "." || base == ".." {
		return fallback
	}
	if validate.IsReservedDeviceName(base) {
		base = "_" + base
	}
	return base
}

// UniqueFileName sanitizes filename (falling back to fallback when filename has
// no valid base name), makes it unique within taken, and adds it to taken.
func UniqueFileName(filename, fallback string, taken map[string]bool) string {
	return uniqueName(SanitizeBaseName(filename, fallback), taken)
}

// FileNameForAttachment sanitizes filename with a kind-appropriate fallback,
// appends a matching image extension or .pdf when missing, and returns a name
// that is unique within taken and fits maxFileNameBytes. An image or PDF name
// with no stem, such as ".png", takes the fallback. taken holds the names of one
// batch: start with an empty map, and let this function add each name.
func FileNameForAttachment(filename, mimeType string, kind contracts.AttachmentMediaKind, taken map[string]bool) string {
	var fallback string
	var extensions []string
	switch kind {
	case contracts.AttachmentMediaKindImage:
		fallback, extensions = "image", imageExtensions[mimeType]
	case contracts.AttachmentMediaKindPdf:
		fallback, extensions = "attachment", []string{".pdf"}
	case contracts.AttachmentMediaKindText:
		fallback = "attachment.txt"
	default:
		fallback = "attachment"
	}
	base := SanitizeBaseName(filename, fallback)
	if len(extensions) > 0 {
		if filepath.Ext(base) == base {
			base = fallback
		}
		if !slices.Contains(extensions, strings.ToLower(filepath.Ext(base))) {
			base += extensions[0]
		}
	}
	return uniqueName(base, taken)
}

// uniqueName returns base, or base with a number before its extension when
// taken holds base, and adds the result to taken. It cuts the stem so that the
// complete name fits maxFileNameBytes.
func uniqueName(base string, taken map[string]bool) string {
	ext := filepath.Ext(base)
	if len(ext) > maxExtensionBytes {
		ext = ""
	}
	stem := strings.TrimSuffix(base, ext)
	suffix := ext
	for n := 2; ; n++ {
		// The cut can leave a dot or a space at the end, which Windows drops.
		name := strings.TrimRight(validate.TruncateToBytes(stem, maxFileNameBytes-len(suffix))+suffix, " .")
		if key := foldName(name); !taken[key] {
			taken[key] = true
			return name
		}
		suffix = "-" + strconv.Itoa(n) + ext
	}
}

// foldName returns the key under which taken holds name. Two names with one key
// can be the same file: macOS and Windows ignore case, and macOS also ignores
// the Unicode normalization form.
func foldName(name string) string {
	return norm.NFD.String(cases.Fold().String(norm.NFD.String(name)))
}
