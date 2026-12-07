package developertools

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const (
	managedLineComment = "# Added by LeapMux. Remove this line to opt out."
	maxProfileBytes    = 4 << 20
)

type profileEncoding struct {
	bom   []byte
	order binary.ByteOrder
}

func decodeProfile(raw []byte) (string, profileEncoding, error) {
	var enc profileEncoding
	for _, e := range []profileEncoding{
		{[]byte{0xef, 0xbb, 0xbf}, nil},
		{[]byte{0xff, 0xfe}, binary.LittleEndian},
		{[]byte{0xfe, 0xff}, binary.BigEndian},
	} {
		if bytes.HasPrefix(raw, e.bom) {
			enc = e
			raw = raw[len(e.bom):]
			break
		}
	}
	if enc.order == nil {
		if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
			return "", enc, errors.New("the startup file has an unrecognized text encoding")
		}
		return string(raw), enc, nil
	}
	if len(raw)%2 != 0 {
		return "", enc, errors.New("the startup file contains an incomplete UTF-16 character")
	}
	words := make([]uint16, len(raw)/2)
	for i := range words {
		words[i] = enc.order.Uint16(raw[2*i:])
	}
	chars := utf16.Decode(words)
	if !slices.Equal(utf16.Encode(chars), words) || slices.Contains(chars, 0) {
		return "", enc, errors.New("the startup file contains invalid UTF-16")
	}
	return string(chars), enc, nil
}

func (e profileEncoding) encode(s string) []byte {
	out := slices.Clone(e.bom)
	if e.order == nil {
		return append(out, s...)
	}
	words := utf16.Encode([]rune(s))
	start := len(out)
	out = append(out, make([]byte, 2*len(words))...)
	for i, word := range words {
		e.order.PutUint16(out[start+2*i:], word)
	}
	return out
}

func detectProfileEOL(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func profileHasIncludeLine(raw []byte, includeLine string) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	text, _, err := decodeProfile(raw)
	if err != nil {
		return false, err
	}
	want := strings.TrimSpace(includeLine)
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == want {
			return true, nil
		}
	}
	return false, nil
}

// appendProfileInclude appends the one-line comment + include line at EOF if
// the include line is not already present, preserving BOM and line endings.
func appendProfileInclude(raw []byte, includeLine string) ([]byte, bool, error) {
	text, enc, err := decodeProfile(raw)
	if err != nil {
		return nil, false, err
	}
	eol := detectProfileEOL(text)
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	want := strings.TrimSpace(includeLine)
	for _, line := range strings.Split(normalized, "\n") {
		if strings.TrimSpace(line) == want {
			return slices.Clone(raw), false, nil
		}
	}
	var b strings.Builder
	b.WriteString(normalized)
	if len(normalized) > 0 && !strings.HasSuffix(normalized, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString(managedLineComment)
	b.WriteByte('\n')
	b.WriteString(want)
	b.WriteByte('\n')
	out := strings.ReplaceAll(b.String(), "\n", eol)
	return enc.encode(out), true, nil
}

// removeProfileInclude removes the exact unmodified include line (and its
// immediately preceding LeapMux opt-out comment, if present), leaving any
// user-edited lines untouched.
func removeProfileInclude(raw []byte, includeLine string) ([]byte, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	text, enc, err := decodeProfile(raw)
	if err != nil {
		return nil, false, err
	}
	eol := detectProfileEOL(text)
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	trailingNewline := strings.HasSuffix(normalized, "\n")
	lines := strings.Split(strings.TrimSuffix(normalized, "\n"), "\n")

	want := strings.TrimSpace(includeLine)
	out := make([]string, 0, len(lines))
	changed := false
	for _, line := range lines {
		if strings.TrimSpace(line) == want {
			changed = true
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == managedLineComment {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, line)
	}
	if !changed {
		return slices.Clone(raw), false, nil
	}
	joined := strings.Join(out, "\n")
	if len(out) > 0 && trailingNewline {
		joined += "\n"
	}
	return enc.encode(strings.ReplaceAll(joined, "\n", eol)), true, nil
}

// readProfileNoFollow reads an existing regular profile file without following
// symlinks. When the file or parent directory does not exist, exists is false
// and err is nil. Symlinks return an error so callers never follow them.
func readProfileNoFollow(path string) (raw []byte, exists bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, true, fmt.Errorf("%s is a symbolic link", path)
	}
	if !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", path)
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = parent.Close() }()
	f, err := setupfs.OpenEntry(parent, filepath.Base(path), false)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxProfileBytes+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxProfileBytes {
		return nil, true, fmt.Errorf("%s exceeds %d bytes", path, maxProfileBytes)
	}
	return data, true, nil
}

// writeProfileSafe checks writability without following symlinks and writes
// data via atomicfile.WriteFile, preserving the existing file mode.
func writeProfileSafe(path string, data []byte) (bool, error) {
	mode, writable, err := checkProfileWritable(path)
	if err != nil {
		return false, err
	}
	if !writable {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("prepare startup file directory %s: %w", filepath.Dir(path), err)
	}
	if err := atomicfile.WriteFile(path, data, mode); err != nil {
		return false, err
	}
	return true, nil
}
