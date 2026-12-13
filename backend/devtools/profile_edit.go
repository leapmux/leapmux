package devtools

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

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const (
	managedLineComment = "# Added by LeapMux. Remove this line to opt out."
	maxProfileBytes    = 4 << 20
)

var errProfileSymlink = errors.New("is a symbolic link")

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

type profileIncludeState struct {
	hasManaged bool
	needsSync  bool
}

func splitIdenticalPair(s, prefix, sep, suffix string) (string, bool) {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(rest, suffix)
	if !ok {
		return "", false
	}
	if len(rest) < len(sep)+2 || (len(rest)-len(sep))%2 != 0 {
		return "", false
	}
	half := (len(rest) - len(sep)) / 2
	if rest[half:half+len(sep)] != sep {
		return "", false
	}
	left, right := rest[:half], rest[half+len(sep):]
	if left != right {
		return "", false
	}
	return left, true
}

func unquotePOSIXManagedPath(expr string) (string, bool, bool) {
	if len(expr) >= 2 && expr[0] == '\'' && expr[len(expr)-1] == '\'' {
		inner := expr[1 : len(expr)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); {
			if inner[i] == '\'' {
				if !strings.HasPrefix(inner[i:], `'\''`) {
					return "", false, false
				}
				b.WriteByte('\'')
				i += 4
				continue
			}
			b.WriteByte(inner[i])
			i++
		}
		return b.String(), false, true
	}
	if inner, ok := strings.CutPrefix(expr, `"$HOME/`); ok && strings.HasSuffix(inner, `"`) {
		inner = inner[:len(inner)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); {
			switch inner[i] {
			case '\\':
				if i+1 >= len(inner) {
					return "", false, false
				}
				switch inner[i+1] {
				case '\\', '"', '$', '`':
					b.WriteByte(inner[i+1])
					i += 2
				default:
					return "", false, false
				}
			case '"', '$', '`':
				return "", false, false
			default:
				b.WriteByte(inner[i])
				i++
			}
		}
		return b.String(), true, true
	}
	return "", false, false
}

func unquotePowerShellSingleQuoted(expr string) (string, bool) {
	if len(expr) < 2 || expr[0] != '\'' || expr[len(expr)-1] != '\'' {
		return "", false
	}
	runes := []rune(expr[1 : len(expr)-1])
	var b strings.Builder
	b.Grow(len(expr) - 2)
	for i := 0; i < len(runes); {
		r := runes[i]
		switch r {
		case '\'', '‘', '’', '‚', '‛':
			if i+1 >= len(runes) || runes[i+1] != r {
				return "", false
			}
			b.WriteRune(r)
			i += 2
		default:
			b.WriteRune(r)
			i++
		}
	}
	return b.String(), true
}

func unquotePowerShellManagedPath(expr string) (string, bool, bool) {
	if inner, ok := strings.CutPrefix(expr, "(Join-Path $HOME "); ok && strings.HasSuffix(inner, ")") {
		decoded, ok := unquotePowerShellSingleQuoted(inner[:len(inner)-1])
		if !ok {
			return "", false, false
		}
		return decoded, true, true
	}
	decoded, ok := unquotePowerShellSingleQuoted(expr)
	return decoded, false, ok
}

func unquoteNuManagedPath(expr string) (string, bool) {
	if len(expr) < 2 || expr[0] != '"' || expr[len(expr)-1] != '"' {
		return "", false
	}
	inner := expr[1 : len(expr)-1]
	var b strings.Builder
	b.Grow(len(inner))
	for i := 0; i < len(inner); {
		switch inner[i] {
		case '\\':
			if i+1 >= len(inner) {
				return "", false
			}
			switch inner[i+1] {
			case '\\', '"':
				b.WriteByte(inner[i+1])
				i += 2
			default:
				return "", false
			}
		case '"':
			return "", false
		default:
			b.WriteByte(inner[i])
			i++
		}
	}
	return b.String(), true
}

func isLeapMuxInitPath(rawPath, initFileName string, normalizeBackslashes, caseInsensitive bool) bool {
	p := rawPath
	if normalizeBackslashes {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if caseInsensitive {
		p = strings.ToLower(p)
		initFileName = strings.ToLower(initFileName)
	}
	return strings.HasSuffix(p, "/leapmux/shell/"+initFileName) ||
		strings.HasSuffix(p, "/leapmux/data/shell/"+initFileName)
}

func parseManagedIncludeLine(shell pb.SetupShell, trimmed string) (path string, homeRel bool, ok bool) {
	switch shell {
	case pb.SetupShell_SETUP_SHELL_BASH, pb.SetupShell_SETUP_SHELL_ZSH:
		expr, ok := splitIdenticalPair(trimmed, "if [ -f ", " ]; then . ", "; fi")
		if !ok {
			return "", false, false
		}
		initFile := "init.bash"
		if shell == pb.SetupShell_SETUP_SHELL_ZSH {
			initFile = "init.zsh"
		}
		p, rel, ok := unquotePOSIXManagedPath(expr)
		check := p
		if rel {
			check = "/" + p
		}
		if !ok || !isLeapMuxInitPath(check, initFile, false, false) {
			return "", false, false
		}
		return p, rel, true
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		expr, ok := splitIdenticalPair(trimmed, "if (Test-Path -LiteralPath ", ") { . ", " }")
		if !ok {
			return "", false, false
		}
		p, rel, ok := unquotePowerShellManagedPath(expr)
		check := p
		if rel {
			check = "/" + p
		}
		if !ok || !isLeapMuxInitPath(check, "init.ps1", true, true) {
			return "", false, false
		}
		return p, rel, true
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		expr, ok := strings.CutPrefix(trimmed, "source ")
		if !ok {
			return "", false, false
		}
		p, ok := unquoteNuManagedPath(expr)
		if !ok || !isLeapMuxInitPath(p, "init.nu", true, false) {
			return "", false, false
		}
		return p, false, true
	default:
		return "", false, false
	}
}

// matchesManagedIncludeLine reports whether line is an unmodified LeapMux
// include line for shell — either matching currentIncludeLine verbatim or
// using another LeapMux-generated spelling (such as a literal home path or a
// previous XDG_DATA_HOME location) for the same shell init file. User-edited
// lines (for example, lines with trailing comments) return false.
func matchesManagedIncludeLine(shell pb.SetupShell, line, currentIncludeLine string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	want := strings.TrimSpace(currentIncludeLine)
	if want != "" && trimmed == want {
		return true
	}
	_, _, ok := parseManagedIncludeLine(shell, trimmed)
	return ok
}

func currentProfileLine(shell pb.SetupShell, line, want, home, initPath string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	if want != "" && trimmed == want {
		return true
	}
	if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
		return false
	}
	parsed, homeRel, ok := parseManagedIncludeLine(shell, trimmed)
	if !ok {
		return false
	}
	if homeRel {
		if home == "" {
			return false
		}
		parsed = filepath.Join(home, parsed)
	}
	return samePath(parsed, initPath)
}

func inspectProfileInclude(raw []byte, shell pb.SetupShell, includeLine, home, initPath string) (profileIncludeState, error) {
	if len(raw) == 0 {
		return profileIncludeState{needsSync: true}, nil
	}
	text, _, err := decodeProfile(raw)
	if err != nil {
		return profileIncludeState{}, err
	}
	want := strings.TrimSpace(includeLine)
	return inspectProfileLines(splitProfileLines(text), shell, want, home, initPath), nil
}

// Elvish imports do not contain a path. Only paired imports can be
// deduplicated. An existing user import already loads the module.
func inspectProfileLines(lines []profileLine, shell pb.SetupShell, want, home, initPath string) profileIncludeState {
	matches := 0
	exact := true
	userImport := false
	for i, line := range lines {
		if !currentProfileLine(shell, line.body, want, home, initPath) {
			continue
		}
		if shell == pb.SetupShell_SETUP_SHELL_ELVISH && !pairedImport(lines, i) {
			userImport = true
			continue
		}
		matches++
		if strings.TrimSpace(line.body) != want {
			exact = false
		}
	}
	return profileIncludeState{hasManaged: matches > 0 || userImport, needsSync: matches > 1 || !exact || matches == 0 && !userImport}
}

func pairedImport(lines []profileLine, i int) bool {
	return i > 0 && strings.TrimSpace(lines[i-1].body) == managedLineComment
}

type profileLine struct {
	body string
	eol  string
}

func splitProfileLines(text string) []profileLine {
	if text == "" {
		return nil
	}
	var lines []profileLine
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			if i > start && text[i-1] == '\r' {
				lines = append(lines, profileLine{body: text[start : i-1], eol: "\r\n"})
			} else {
				lines = append(lines, profileLine{body: text[start:i], eol: "\n"})
			}
			start = i + 1
		}
	}
	if start < len(text) {
		lines = append(lines, profileLine{body: text[start:], eol: ""})
	}
	return lines
}

func encodeProfileLines(enc profileEncoding, lines []profileLine) []byte {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line.body)
		b.WriteString(line.eol)
	}
	return enc.encode(b.String())
}

// syncProfileInclude ensures the profile contains one canonical LeapMux include
// line for this installation's initPath. If none exist, it appends the opt-out
// comment and include line at EOF. If an unmodified line for the current
// initPath already exists with an alternate spelling (or duplicates exist), it
// updates the first match in place and removes the extra matches (and their
// preceding opt-out comments), preserving BOM and existing line endings. For
// Elvish, unpaired user imports are left untouched and satisfy the include.
func syncProfileInclude(raw []byte, shell pb.SetupShell, includeLine, home, initPath string) ([]byte, bool, error) {
	text, enc, err := decodeProfile(raw)
	if err != nil {
		return nil, false, err
	}
	eol := detectProfileEOL(text)
	want := strings.TrimSpace(includeLine)
	lines := splitProfileLines(text)

	inspection := inspectProfileLines(lines, shell, want, home, initPath)
	if !inspection.needsSync {
		return slices.Clone(raw), false, nil
	}
	if !inspection.hasManaged {
		var b strings.Builder
		b.WriteString(text)
		if len(text) > 0 && !strings.HasSuffix(text, "\n") {
			b.WriteString(eol)
		}
		b.WriteString(managedLineComment)
		b.WriteString(eol)
		b.WriteString(want)
		b.WriteString(eol)
		return enc.encode(b.String()), true, nil
	}

	out := make([]profileLine, 0, len(lines))
	kept := false
	for i, line := range lines {
		if currentProfileLine(shell, line.body, want, home, initPath) && (shell != pb.SetupShell_SETUP_SHELL_ELVISH || pairedImport(lines, i)) {
			if !kept {
				out = append(out, profileLine{body: want, eol: line.eol})
				kept = true
				continue
			}
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1].body) == managedLineComment {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, line)
	}
	return encodeProfileLines(enc, out), true, nil
}

// removeProfileInclude removes every unmodified LeapMux include line matching
// this installation's initPath (and each line's immediately preceding LeapMux
// opt-out comment, if present), leaving lines for other installations,
// user-edited lines, and existing line endings untouched. For Elvish, paired
// imports are always removed; an unpaired bare import is removed at most once
// when recorded is true and no paired import exists.
func removeProfileInclude(raw []byte, shell pb.SetupShell, includeLine, home, initPath string, recorded bool) ([]byte, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	text, enc, err := decodeProfile(raw)
	if err != nil {
		return nil, false, err
	}
	lines := splitProfileLines(text)
	want := strings.TrimSpace(includeLine)
	out := make([]profileLine, 0, len(lines))
	changed := false
	if shell == pb.SetupShell_SETUP_SHELL_ELVISH && recorded {
		for i, line := range lines {
			if pairedImport(lines, i) && currentProfileLine(shell, line.body, want, home, initPath) {
				recorded = false
				break
			}
		}
	}
	for i, line := range lines {
		paired := pairedImport(lines, i)
		if currentProfileLine(shell, line.body, want, home, initPath) && (shell != pb.SetupShell_SETUP_SHELL_ELVISH || paired || recorded) {
			recorded = false
			changed = true
			if paired {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, line)
	}
	if !changed {
		return slices.Clone(raw), false, nil
	}
	return encodeProfileLines(enc, out), true, nil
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
		return nil, true, fmt.Errorf("%s %w", path, errProfileSymlink)
	}
	if !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := setupfs.OpenRegularFile(path)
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
