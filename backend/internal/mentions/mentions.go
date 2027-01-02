// Package mentions parses, validates, formats, and sanitizes LeapMux
// `leapmux:<kind>/<id>[,k=v...]` mention URIs according to contracts/mentions.json.
package mentions

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
)

// Mention is a parsed and validated `leapmux:` entity mention URI.
type Mention struct {
	Kind   string
	ID     string
	Params map[string]string
}

var (
	validKindSet = func() map[string]struct{} {
		m := make(map[string]struct{}, len(contracts.MentionKinds))
		for _, k := range contracts.MentionKinds {
			m[k] = struct{}{}
		}
		return m
	}()
	pathBearingKindSet = func() map[string]struct{} {
		m := make(map[string]struct{}, len(contracts.MentionPathBearingKinds))
		for _, k := range contracts.MentionPathBearingKinds {
			m[k] = struct{}{}
		}
		return m
	}()
	allowedParamSets = func() map[string]map[string]struct{} {
		out := make(map[string]map[string]struct{}, len(contracts.MentionAllowedParams))
		for kind, params := range contracts.MentionAllowedParams {
			set := make(map[string]struct{}, len(params))
			for _, p := range params {
				set[p] = struct{}{}
			}
			out[kind] = set
		}
		return out
	}()
)

// IsValidKind reports whether kind is declared in contracts/mentions.json.
func IsValidKind(kind string) bool {
	_, ok := validKindSet[kind]
	return ok
}

// IsTabKind reports whether a mention of kind points at a tab.
func IsTabKind(kind string) bool {
	switch kind {
	case "agent", "terminal", "browser", "computer", "tab":
		return true
	default:
		return false
	}
}

// IsPathBearingKind reports whether kind permits unencoded `/` in its ID.
func IsPathBearingKind(kind string) bool {
	_, ok := pathBearingKindSet[kind]
	return ok
}

// Parse strictly parses and validates a `leapmux:<kind>/<encoded-id>[,k=v...]` URI.
func Parse(raw string) (Mention, error) {
	if raw == "" {
		return Mention{}, errors.New("mention URI is empty")
	}
	if len(raw) > contracts.MentionMaxURILength {
		return Mention{}, fmt.Errorf("mention URI exceeds %d bytes", contracts.MentionMaxURILength)
	}
	if !strings.HasPrefix(raw, contracts.MentionScheme) {
		return Mention{}, fmt.Errorf("mention URI must start with %q", contracts.MentionScheme)
	}
	for i := 0; i < len(raw); i++ {
		if isForbiddenRawURIByte(raw[i]) {
			return Mention{}, fmt.Errorf("mention URI contains forbidden character %q", raw[i])
		}
	}

	rest := strings.TrimPrefix(raw, contracts.MentionScheme)
	segments := strings.Split(rest, contracts.MentionParamSeparator)
	head := segments[0]
	kind, encodedID, hasSlash := strings.Cut(head, "/")
	if !hasSlash || kind == "" || encodedID == "" {
		return Mention{}, errors.New("mention URI must have form leapmux:<kind>/<id>")
	}
	if !IsValidKind(kind) {
		return Mention{}, fmt.Errorf("unsupported mention kind %q", kind)
	}

	decodedID, err := percentDecodeStrict(encodedID)
	if err != nil {
		return Mention{}, fmt.Errorf("invalid mention id: %w", err)
	}
	if err := validateMentionID(kind, decodedID); err != nil {
		return Mention{}, err
	}

	var params map[string]string
	allowed := allowedParamSets[kind]
	if len(segments) > 1 {
		params = make(map[string]string, len(segments)-1)
		for _, seg := range segments[1:] {
			key, encodedVal, hasEq := strings.Cut(seg, "=")
			if !hasEq || key == "" || encodedVal == "" {
				return Mention{}, fmt.Errorf("invalid mention parameter %q", seg)
			}
			if _, ok := allowed[key]; !ok {
				return Mention{}, fmt.Errorf("parameter %q is not allowed for mention kind %q", key, kind)
			}
			if _, dup := params[key]; dup {
				return Mention{}, fmt.Errorf("duplicate mention parameter %q", key)
			}
			decodedVal, err := percentDecodeStrict(encodedVal)
			if err != nil {
				return Mention{}, fmt.Errorf("invalid parameter %q value: %w", key, err)
			}
			if err := validateMentionParam(key, decodedVal); err != nil {
				return Mention{}, err
			}
			params[key] = decodedVal
		}
	}

	mention := Mention{Kind: kind, ID: decodedID, Params: params}
	if _, err := Format(mention); err != nil {
		return Mention{}, err
	}
	return mention, nil
}

// Format encodes m into its canonical `leapmux:` URI using the canonical
// parameter order from contracts.MentionAllowedParams.
func Format(m Mention) (string, error) {
	if !IsValidKind(m.Kind) {
		return "", fmt.Errorf("unsupported mention kind %q", m.Kind)
	}
	if err := validateMentionID(m.Kind, m.ID); err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(contracts.MentionScheme)
	b.WriteString(m.Kind)
	b.WriteByte('/')
	b.WriteString(percentEncode(m.ID, IsPathBearingKind(m.Kind)))

	allowedOrder := contracts.MentionAllowedParams[m.Kind]
	allowedSet := allowedParamSets[m.Kind]
	for key := range m.Params {
		if _, ok := allowedSet[key]; !ok {
			return "", fmt.Errorf("parameter %q is not allowed for mention kind %q", key, m.Kind)
		}
	}
	for _, key := range allowedOrder {
		val, ok := m.Params[key]
		if !ok || val == "" {
			continue
		}
		if err := validateMentionParam(key, val); err != nil {
			return "", err
		}
		b.WriteString(contracts.MentionParamSeparator)
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(percentEncode(val, isPathBearingParam(key)))
	}

	out := b.String()
	switch out[len(out)-1] {
	case '.':
		out = out[:len(out)-1] + "%2E"
	case ':':
		out = out[:len(out)-1] + "%3A"
	}
	if len(out) > contracts.MentionMaxURILength {
		return "", fmt.Errorf("mention URI exceeds %d bytes", contracts.MentionMaxURILength)
	}
	return out, nil
}

// SanitizeLabel neutralizes trigger characters, strips ASCII control and Unicode
// bidi control characters, collapses whitespace, escapes Markdown link brackets,
// and truncates to contracts.MentionMaxLabelLength runes.
func SanitizeLabel(raw string) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || isBidiControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				if b.Len() > 0 && !prevSpace {
					b.WriteByte(' ')
					prevSpace = true
				}
			}
			continue
		}
		if unicode.IsSpace(r) {
			if b.Len() > 0 && !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if r == '/' {
			if prevSpace {
				if repl, ok := contracts.MentionNeutralizedLabelChars["/"]; ok {
					b.WriteString(repl)
				} else {
					b.WriteString("／")
				}
			} else {
				b.WriteByte('/')
			}
			prevSpace = false
			continue
		}
		prevSpace = false
		if repl, ok := contracts.MentionNeutralizedLabelChars[string(r)]; ok {
			b.WriteString(repl)
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(cleaned) > contracts.MentionMaxLabelLength {
		cleaned = string([]rune(cleaned)[:contracts.MentionMaxLabelLength-1]) + "…"
	}
	return labelEscapes.Replace(cleaned)
}

var labelEscapes = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]")

func validateMentionID(kind, id string) error {
	if id == "" {
		return errors.New("mention id must be non-empty")
	}
	if err := rejectDangerousRunes(id); err != nil {
		return fmt.Errorf("invalid mention id: %w", err)
	}
	if !IsPathBearingKind(kind) {
		if strings.ContainsAny(id, `/\`) {
			return fmt.Errorf("opaque mention kind %q must not contain path separators", kind)
		}
		return nil
	}
	if kind == "file" || kind == "dir" {
		return validateSafePathValue(id)
	}
	if strings.ContainsRune(id, '\\') {
		return fmt.Errorf("mention kind %q must not contain backslashes", kind)
	}
	return nil
}

func validateMentionParam(key, val string) error {
	if val == "" {
		return fmt.Errorf("parameter %q must be non-empty", key)
	}
	if err := rejectDangerousRunes(val); err != nil {
		return fmt.Errorf("invalid parameter %q: %w", key, err)
	}
	if key == "dir" || key == "path" {
		return validateSafePathValue(val)
	}
	if key == "branch" && strings.ContainsRune(val, '\\') {
		return fmt.Errorf("parameter %q must not contain backslashes", key)
	}
	return nil
}

func validateSafePathValue(val string) error {
	if strings.ContainsRune(val, '\\') {
		return errors.New("path must not contain backslashes")
	}
	if slices.Contains(strings.Split(val, "/"), "..") {
		return errors.New("path must not contain traversal segments")
	}
	return nil
}

func rejectDangerousRunes(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("invalid UTF-8")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return errors.New("contains ASCII control character")
		}
		if isBidiControl(r) {
			return errors.New("contains Unicode bidirectional control character")
		}
	}
	return nil
}

func isBidiControl(r rune) bool {
	switch {
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x200E || r == 0x200F || r == 0x061C:
		return true
	default:
		return false
	}
}

func isPathBearingParam(key string) bool {
	return key == "dir" || key == "path" || key == "branch"
}

func isForbiddenRawURIByte(b byte) bool {
	if b <= 0x20 || b == 0x7f {
		return true
	}
	switch b {
	case '?', '#', '<', '>', '(', ')', '[', ']', '"', '\'', '\\':
		return true
	default:
		return false
	}
}

func percentEncode(s string, preserveSlash bool) string {
	var b strings.Builder
	b.Grow(len(s))
	const hexDigits = "0123456789ABCDEF"
	for i := 0; i < len(s); i++ {
		c := s[i]
		if shouldKeepRaw(c, preserveSlash) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&0x0F])
	}
	return b.String()
}

func shouldKeepRaw(c byte, preserveSlash bool) bool {
	if c == '/' {
		return preserveSlash
	}
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '-', '_', '.', '~', ':', '@', '+':
		return true
	default:
		return false
	}
}

func percentDecodeStrict(s string) (string, error) {
	if !strings.ContainsRune(s, '%') {
		return s, nil
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			out = append(out, s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", errors.New("truncated percent-escape")
		}
		hi, ok1 := fromHex(s[i+1])
		lo, ok2 := fromHex(s[i+2])
		if !ok1 || !ok2 {
			return "", errors.New("invalid percent-escape")
		}
		out = append(out, (hi<<4)|lo)
		i += 2
	}
	if !utf8.Valid(out) {
		return "", errors.New("invalid UTF-8 sequence")
	}
	return string(out), nil
}

func fromHex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// AllowedParams returns a copy of the permitted parameter keys for kind.
func AllowedParams(kind string) []string {
	return slices.Clone(contracts.MentionAllowedParams[kind])
}
