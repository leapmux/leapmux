package uploads

import (
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
)

// imageExtensions holds the accepted file extensions for each supported image
// MIME type, with the preferred extension first.
var imageExtensions = map[string][]string{
	contracts.AttachmentMediaImageMIMEPng:  {".png"},
	contracts.AttachmentMediaImageMIMEJpeg: {".jpg", ".jpeg"},
	contracts.AttachmentMediaImageMIMEGif:  {".gif"},
	contracts.AttachmentMediaImageMIMEWebp: {".webp"},
}

// ImageExtensions returns a copy of the accepted file extensions map for each
// supported image MIME type, with the preferred extension first.
func ImageExtensions() map[string][]string {
	out := make(map[string][]string, len(imageExtensions))
	for mimeType, extensions := range imageExtensions {
		out[mimeType] = slices.Clone(extensions)
	}
	return out
}

// SanitizeBaseName returns the base name of filename that a file may take,
// or fallback when filename has none.
//
// It reads filename with slash semantics on every platform, so a Windows
// backslash separator cannot survive into the name. It replaces Windows-illegal
// characters (`:<>\"|?*`) and control characters with `_`, trims trailing dots
// and spaces, and prefixes Windows reserved device names so the result stays
// valid on every OS and on one line where a message states it.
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
	if isWindowsReservedDeviceName(base) {
		base = "_" + base
	}
	return base
}

func isWindowsReservedDeviceName(base string) bool {
	stem := base
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// UniqueFileName sanitizes filename (falling back to fallback when filename has
// no valid base name), makes it case-insensitively unique within taken, and
// records the chosen name in taken.
func UniqueFileName(filename, fallback string, taken map[string]bool) string {
	return uniqueName(SanitizeBaseName(filename, fallback), taken)
}

// FileNameForAttachment sanitizes filename with a kind-appropriate fallback,
// appends a matching image extension or .pdf when missing, and deduplicates
// case-insensitively within taken.
func FileNameForAttachment(filename, mimeType string, kind contracts.AttachmentMediaKind, taken map[string]bool) string {
	switch kind {
	case contracts.AttachmentMediaKindImage:
		base := SanitizeBaseName(filename, "image")
		if strings.TrimSuffix(base, filepath.Ext(base)) == "" {
			base = "image"
		}
		if extensions := imageExtensions[mimeType]; len(extensions) > 0 &&
			!slices.Contains(extensions, strings.ToLower(filepath.Ext(base))) {
			base += extensions[0]
		}
		return uniqueName(base, taken)
	case contracts.AttachmentMediaKindPdf:
		base := SanitizeBaseName(filename, "attachment.pdf")
		if strings.TrimSuffix(base, filepath.Ext(base)) == "" {
			base = "attachment.pdf"
		}
		if !strings.EqualFold(filepath.Ext(base), ".pdf") {
			base += ".pdf"
		}
		return uniqueName(base, taken)
	case contracts.AttachmentMediaKindText:
		return UniqueFileName(filename, "attachment.txt", taken)
	default:
		return UniqueFileName(filename, "attachment", taken)
	}
}

// uniqueName returns base, or base with a number before its extension when
// taken holds base (matched case-insensitively so files never collide on macOS
// or Windows), and adds the lowercase result to taken.
func uniqueName(base string, taken map[string]bool) string {
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	name := base
	for n := 2; isNameTaken(taken, name); n++ {
		name = stem + "-" + strconv.Itoa(n) + ext
	}
	if taken != nil {
		taken[strings.ToLower(name)] = true
	}
	return name
}

func isNameTaken(taken map[string]bool, name string) bool {
	if len(taken) == 0 {
		return false
	}
	if taken[strings.ToLower(name)] || taken[name] {
		return true
	}
	for existing, used := range taken {
		if used && strings.EqualFold(existing, name) {
			return true
		}
	}
	return false
}
