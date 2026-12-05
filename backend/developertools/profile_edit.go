package developertools

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	profileBegin = "# >>> LeapMux completion >>>"
	profileEnd   = "# <<< LeapMux completion <<<"
)

type profileEncoding struct {
	bom   []byte
	order binary.ByteOrder
}

func decodeProfile(raw []byte) (string, profileEncoding, error) {
	var enc profileEncoding
	for _, e := range []profileEncoding{{[]byte{0xef, 0xbb, 0xbf}, nil}, {[]byte{0xff, 0xfe}, binary.LittleEndian}, {[]byte{0xfe, 0xff}, binary.BigEndian}} {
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

func blockDigest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

type profileEdit struct {
	line           int
	content        []byte
	added, removed string
	blockDigest    string
}

func completeDeclaration(line string) bool {
	var quote rune
	escaped := false
	for _, ch := range line {
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		switch ch {
		case '\'', '"':
			switch quote {
			case ch:
				quote = 0
			case 0:
				quote = ch
			}
		}
	}
	return quote == 0 && !escaped
}

// zshPlacement accepts a top-level initializer or a profile with only data
// declarations and comments. An unknown framework or conditional requires review.
func zshPlacement(text, loader string) (int, string, error) {
	pos := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimSpace(line)
		fields := strings.Fields(trimmed)
		switch {
		case len(fields) > 0 && fields[0] == "compinit" && (len(fields) == 1 || !strings.HasPrefix(fields[1], "(")):
			return pos, loader, nil
		case trimmed == `source $ZSH/oh-my-zsh.sh`, trimmed == `source "$ZSH/oh-my-zsh.sh"`, trimmed == `. "$ZSH/oh-my-zsh.sh"`:
			return pos, loader, nil
		}
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			first, _, _ := strings.Cut(trimmed, " ")
			// Oh My Zsh accepts a simple list of plugin names before its initializer.
			if list, ok := strings.CutPrefix(trimmed, "plugins=("); ok && strings.HasSuffix(list, ")") {
				list = strings.TrimSuffix(list, ")")
				const pluginCharacters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 _-./\t"
				if strings.Trim(list, pluginCharacters) == "" {
					pos += len(line)
					continue
				}
			}
			declaration := first == "export" || first == "typeset" || first == "alias" || first == "autoload" || strings.HasPrefix(trimmed, "ZSH=")
			if !declaration || !completeDeclaration(trimmed) || strings.ContainsAny(trimmed, "\x60;{}()|&<>") || strings.HasSuffix(trimmed, "\\") {
				return 0, "", errors.New("the zsh initialization order needs review")
			}
		}
		pos += len(line)
	}
	return pos, loader + "\nautoload -Uz compinit\ncompinit", nil
}

// bashLoaderPlacement accepts a reachable existing loader or an append after
// declarations that setup can inspect without executing the startup file.
func bashLoaderPlacement(prefix, loader string) (bool, error) {
	prefix = bashInteractiveBody(prefix)
	for prefix != "" {
		if rest, ok := strings.CutPrefix(prefix, loader); ok && loader != "" && (rest == "" || strings.HasPrefix(rest, "\n")) {
			return true, nil
		}
		line, rest, _ := strings.Cut(prefix, "\n")
		line = strings.TrimSpace(line)
		if loader != "" && line == loader {
			return true, nil
		}
		if _, safe := bashStartupAssignment(line); !safe {
			return false, errors.New("the Bash startup file needs review before adding or updating its completion loader")
		}
		prefix = rest
	}
	return false, nil
}

func profileMarkerOffsets(normalized string) (int, int, error) {
	begin, end := -1, -1
	pos := 0
	for _, line := range strings.SplitAfter(normalized, "\n") {
		switch strings.TrimSuffix(line, "\n") {
		case profileBegin:
			if begin >= 0 || end >= 0 {
				return -1, -1, errors.New("the startup file has ambiguous LeapMux markers")
			}
			begin = pos
		case profileEnd:
			if begin < 0 || end >= 0 {
				return -1, -1, errors.New("the startup file has ambiguous LeapMux markers")
			}
			end = pos + len(line)
		}
		pos += len(line)
	}
	if (begin >= 0) != (end >= 0) {
		return -1, -1, errors.New("the startup file has an incomplete LeapMux block")
	}
	return begin, end, nil
}

func editStartupProfile(raw []byte, p shellProfile, priorDigest string, remove, replace bool) (profileEdit, error) {
	if !p.installation.GetProfileResolved() || p.loader == "" {
		return profileEdit{}, errors.New("the startup file needs review")
	}
	text, enc, err := decodeProfile(raw)
	if err != nil {
		return profileEdit{}, err
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	if strings.ContainsRune(normalized, '\r') || (eol == "\r\n" && strings.Contains(strings.ReplaceAll(text, eol, ""), "\n")) {
		return profileEdit{}, errors.New("the startup file has inconsistent line endings")
	}
	begin, end, err := profileMarkerOffsets(normalized)
	if err != nil {
		return profileEdit{}, err
	}
	unchanged := profileEdit{content: slices.Clone(raw), blockDigest: priorDigest}
	if remove && begin < 0 {
		return unchanged, nil
	}
	var removed string
	joinLine := false
	if begin >= 0 {
		removed = normalized[begin:end]
		if begin > 0 && normalized[begin-1] == '\n' && blockDigest("\n"+removed) == priorDigest {
			begin--
			removed = "\n" + removed
			joinLine = true
		}
		if priorDigest == "" || blockDigest(removed) != priorDigest && (!replace || remove) {
			return profileEdit{}, errors.New("the LeapMux block differs from the approved installation")
		}
		if remove && joinLine && begin > 0 && end < len(normalized) && normalized[end] != '\n' {
			// Keep a line separator between user content on both sides.
			begin++
			removed = normalized[begin:end]
		}
	} else if !remove && p.installation.Shell != leapmuxv1.SetupShell_SETUP_SHELL_BASH {
		offset := 0
		for _, line := range strings.SplitAfter(normalized, "\n") {
			if strings.TrimSpace(line) == p.loader || slices.Contains(p.existingLoaders, strings.TrimSpace(line)) {
				if p.installation.Shell == leapmuxv1.SetupShell_SETUP_SHELL_ZSH {
					before, _, err := zshPlacement(normalized[:offset], p.loader)
					if err != nil || before != offset {
						return profileEdit{}, errors.New("check that the existing completion directory is added before compinit")
					}
					rest := normalized[offset+len(line):]
					init, _, err := zshPlacement(rest, p.loader)
					if err != nil || init == len(rest) {
						return profileEdit{}, errors.New("the existing completion directory has no confirmed initializer")
					}
				}
				return unchanged, nil
			}
			offset += len(line)
		}
	}
	if !remove && p.installation.Shell == leapmuxv1.SetupShell_SETUP_SHELL_BASH {
		if begin < 0 && p.usesBashAutoload {
			return unchanged, nil
		}
		prefix, existing := normalized, p.loader
		if begin >= 0 {
			prefix, existing = normalized[:begin], ""
		}
		found, err := bashLoaderPlacement(prefix, existing)
		if err != nil {
			return profileEdit{}, err
		}
		if found && begin < 0 {
			return unchanged, nil
		}
	}
	loader := p.loader
	if begin < 0 {
		begin = len(normalized)
		if p.installation.Shell == leapmuxv1.SetupShell_SETUP_SHELL_ZSH {
			begin, loader, err = zshPlacement(normalized, loader)
			if err != nil {
				return profileEdit{}, err
			}
		}
		end = begin
		joinLine = begin > 0 && normalized[begin-1] != '\n'
	} else if !remove && p.installation.Shell == leapmuxv1.SetupShell_SETUP_SHELL_ZSH {
		before, _, err := zshPlacement(normalized[:begin], loader)
		if err != nil || before != begin {
			return profileEdit{}, errors.New("review the position of the LeapMux block before zsh initializes completion")
		}
		// A profile LeapMux initialized needs to retain compinit on a second Apply.
		if strings.Contains(removed, "\nautoload -Uz compinit\ncompinit\n") {
			loader += "\nautoload -Uz compinit\ncompinit"
		}
	}
	var added, digest string
	if !remove {
		added = profileBegin + "\n" + loader + "\n" + profileEnd + "\n"
		if joinLine {
			added = "\n" + added
		}
		digest = blockDigest(added)
	}
	out := normalized[:begin] + added + normalized[end:]
	return profileEdit{line: 1 + strings.Count(normalized[:begin], "\n"), content: enc.encode(strings.ReplaceAll(out, "\n", eol)), added: added, removed: removed, blockDigest: digest}, nil
}
