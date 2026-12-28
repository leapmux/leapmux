// Package redact removes credentials, personal identifiers, and local home
// directory paths from diagnostic text before it leaves a Worker.
package redact

import (
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/util/termsanitize"
)

const (
	placeholder      = "[redacted]"
	minSecretRunes   = 8
	maxTextBytes     = 4 << 10
	truncationMarker = "\n...\n"
)

var (
	quotedPlaceholder        = regexp.QuoteMeta(placeholder)
	urlPattern               = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://(?:` + quotedPlaceholder + `|[^\s"'<>)\]}])+`)
	authHeaderPattern        = regexp.MustCompile(`(?i)((?:Proxy-)?Authorization[ \t]*:[ \t]*(?:Bearer|Basic|Token|Digest|ApiKey|Api-Key|OAuth)[ \t]+)(?:` + quotedPlaceholder + `|[^\s"',;)}\]])+`)
	cookieHeaderPattern      = regexp.MustCompile(`(?m)(?i)^([ \t]*(?:Set-)?Cookie[ \t]*:[ \t]*).+$`)
	bearerPattern            = regexp.MustCompile(`(?i)\b(Bearer[ \t]+)(?:` + quotedPlaceholder + `|[^\s"',;)}\]])+`)
	knownTokenPattern        = regexp.MustCompile(`(^|[^A-Za-z0-9_-])(?:sk-[A-Za-z0-9_-]{8,}|(?:gh[pousr]_|github_pat_)[A-Za-z0-9_]{8,}|xox[A-Za-z]-[A-Za-z0-9-]{8,}|(?:AKIA|ASIA)[0-9A-Z]{12,}|AIza[0-9A-Za-z_-]{12,}|eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,})`)
	equalsAssignPattern      = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_.-])([A-Za-z0-9_.-]*(?:key|token|secret|password)[A-Za-z0-9_.-]*[ \t]*=[ \t]*)(?:"(?:\\.|[^"\\\n])+"|'(?:\\.|[^'\\\n])+'|` + `(?:` + quotedPlaceholder + `|[^\s,;&)}\]])+)`)
	jsonAssignPattern        = regexp.MustCompile(`(?i)("[A-Za-z0-9_.-]*(?:key|token|secret|password|authorization|cookie)[A-Za-z0-9_.-]*"[ \t]*:[ \t]*)"(?:\\.|[^"\\\n])+"`)
	escapedJSONAssignPattern = regexp.MustCompile(`(?i)(\\"[A-Za-z0-9_.-]*(?:key|token|secret|password|authorization|cookie)[A-Za-z0-9_.-]*\\"[ \t]*:[ \t]*)\\"(?:\\\\\\"|\\\\|\\[^"\\\n]|[^"\\\n])+\\"`)
	lineColonAssignPattern   = regexp.MustCompile(`(?m)(?i)^([ \t]*[A-Za-z0-9._-]*(?:key|token|secret|password)[A-Za-z0-9._-]*[ \t]*:[ \t]*)(?:"(?:\\.|[^"\\\n])+"|'(?:\\.|[^'\\\n])+'|` + `(?:` + quotedPlaceholder + `|[^\s,;)}\]])+)`)
	compoundColonPattern     = regexp.MustCompile(`(?i)(^|[ \t])((?:[A-Za-z0-9._-]*[_-][A-Za-z0-9._-]*(?:key|token|secret|password)[A-Za-z0-9._-]*|[A-Za-z0-9._-]*(?:key|token|secret|password)[A-Za-z0-9._-]*[_-][A-Za-z0-9._-]*)[ \t]*:[ \t]*)(?:"(?:\\.|[^"\\\n])+"|'(?:\\.|[^'\\\n])+'|` + `(?:` + quotedPlaceholder + `|[^\s,;)}\]])+)`)
	emailPattern             = regexp.MustCompile(`(^|[^A-Za-z0-9._%+-])[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}\b`)
)

// Redactor scrubs secrets, tokens, URLs, emails, and a local home directory
// from diagnostic text and paths.
type Redactor struct {
	homeDir     string
	windowsHome bool
	secrets     []string
}

// New constructs a Redactor for the given home directory and secret values.
// Empty secrets and secrets shorter than 8 characters are ignored.
func New(homeDir string, secrets []string) *Redactor {
	trimmedHome := strings.TrimRight(strings.TrimSpace(homeDir), `/\`)
	// Do not replace bare filesystem roots such as "/" or "C:".
	if trimmedHome == "" || (len(trimmedHome) == 2 && trimmedHome[1] == ':') {
		trimmedHome = ""
	}
	windowsHome := runtime.GOOS == "windows" || isWindowsPath(trimmedHome)

	seen := make(map[string]struct{}, len(secrets))
	filtered := make([]string, 0, len(secrets))
	for _, raw := range secrets {
		if raw == "" {
			continue
		}
		clean := termsanitize.Text(raw)
		if utf8.RuneCountInString(clean) < minSecretRunes {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		filtered = append(filtered, clean)
	}
	// Replace longer secrets before shorter substrings.
	slices.SortFunc(filtered, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})

	return &Redactor{
		homeDir:     trimmedHome,
		windowsHome: windowsHome,
		secrets:     filtered,
	}
}

// Path removes escape sequences and replaces a leading home directory with "~"
// only at a path boundary.
func (r *Redactor) Path(p string) string {
	if p == "" {
		return ""
	}
	p = termsanitize.Text(p)
	if r == nil || r.homeDir == "" {
		return p
	}
	if !r.matchesHomeAt(p, 0) {
		return p
	}
	end := len(r.homeDir)
	if end == len(p) || p[end] == '/' || (r.windowsHome && p[end] == '\\') {
		return "~" + p[end:]
	}
	return p
}

// Text removes escape sequences, replaces secrets, tokens, URL credentials and
// queries, emails, and home directory paths, and caps the result at 4 KiB.
func (r *Redactor) Text(s string) string {
	if s == "" {
		return ""
	}
	s = termsanitize.Text(s)
	if r != nil {
		for _, secret := range r.secrets {
			s = strings.ReplaceAll(s, secret, placeholder)
		}
	}
	s = redactURLs(s)
	s = authHeaderPattern.ReplaceAllString(s, "${1}"+placeholder)
	s = cookieHeaderPattern.ReplaceAllString(s, "${1}"+placeholder)
	s = bearerPattern.ReplaceAllString(s, "${1}"+placeholder)
	s = knownTokenPattern.ReplaceAllString(s, "${1}"+placeholder)
	s = equalsAssignPattern.ReplaceAllString(s, "${1}${2}"+placeholder)
	s = jsonAssignPattern.ReplaceAllString(s, `${1}"`+placeholder+`"`)
	s = escapedJSONAssignPattern.ReplaceAllString(s, `${1}\"`+placeholder+`\"`)
	s = lineColonAssignPattern.ReplaceAllString(s, "${1}"+placeholder)
	s = compoundColonPattern.ReplaceAllString(s, "${1}${2}"+placeholder)
	s = emailPattern.ReplaceAllString(s, "${1}"+placeholder)
	if r != nil && r.homeDir != "" {
		s = r.replaceHomeInText(s)
	}
	return truncateHeadTail(s)
}

func redactURLs(s string) string {
	return urlPattern.ReplaceAllStringFunc(s, func(raw string) string {
		trimmed := strings.TrimRight(raw, ".,;:")
		suffix := raw[len(trimmed):]
		return redactSingleURL(trimmed) + suffix
	})
}

func redactSingleURL(raw string) string {
	schemeIdx := strings.Index(raw, "://")
	if schemeIdx < 0 {
		return raw
	}
	schemePrefix := raw[:schemeIdx+3]
	rest := raw[schemeIdx+3:]

	var fragment string
	if hashIdx := strings.IndexByte(rest, '#'); hashIdx >= 0 {
		fragment = rest[hashIdx:]
		rest = rest[:hashIdx]
	}

	var query string
	if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
		if qIdx+1 < len(rest) {
			query = "?" + placeholder
		} else {
			query = "?"
		}
		rest = rest[:qIdx]
	}

	authorityEnd := strings.IndexByte(rest, '/')
	var authority, pathPart string
	if authorityEnd < 0 {
		authority = rest
	} else {
		authority = rest[:authorityEnd]
		pathPart = rest[authorityEnd:]
	}

	if atIdx := strings.LastIndexByte(authority, '@'); atIdx > 0 {
		authority = placeholder + authority[atIdx:]
	}

	return schemePrefix + authority + pathPart + query + fragment
}

func (r *Redactor) replaceHomeInText(s string) string {
	n := len(r.homeDir)
	if n == 0 || len(s) < n {
		return s
	}
	var out strings.Builder
	last := 0
	for i := 0; i <= len(s)-n; {
		if r.matchesHomeAt(s, i) && isHomeStartBoundary(s, i) && r.isHomeEndBoundaryInText(s, i+n) {
			out.WriteString(s[last:i])
			out.WriteByte('~')
			i += n
			last = i
			continue
		}
		i++
	}
	if last == 0 {
		return s
	}
	out.WriteString(s[last:])
	return out.String()
}

func (r *Redactor) matchesHomeAt(s string, start int) bool {
	n := len(r.homeDir)
	if start+n > len(s) {
		return false
	}
	if !r.windowsHome {
		return s[start:start+n] == r.homeDir
	}
	for i := range n {
		a := s[start+i]
		b := r.homeDir[i]
		if (a == '/' || a == '\\') && (b == '/' || b == '\\') {
			continue
		}
		if asciiLower(a) != asciiLower(b) {
			return false
		}
	}
	return true
}

func isHomeStartBoundary(s string, start int) bool {
	if start == 0 {
		return true
	}
	// Allow file:///home/ada where "://" precedes the leading slash.
	if start >= 3 && s[start-3:start] == "://" {
		return true
	}
	prev := s[start-1]
	return !isPathIdentByte(prev) && prev != '/' && prev != '\\' && prev != '.'
}

func (r *Redactor) isHomeEndBoundaryInText(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	next := s[end]
	if next == '/' || (r.windowsHome && next == '\\') {
		return true
	}
	if isPathIdentByte(next) {
		return false
	}
	if next == '.' && end+1 < len(s) && isPathIdentByte(s[end+1]) {
		return false
	}
	return true
}

func isPathIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func isWindowsPath(p string) bool {
	if len(p) >= 2 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' {
		return true
	}
	return strings.ContainsRune(p, '\\')
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func truncateHeadTail(s string) string {
	if len(s) <= maxTextBytes {
		return s
	}
	headLimit := (maxTextBytes - len(truncationMarker)) / 2
	tailLimit := maxTextBytes - len(truncationMarker) - headLimit

	headEnd := headLimit
	for headEnd > 0 && !utf8.RuneStart(s[headEnd]) {
		headEnd--
	}
	tailStart := len(s) - tailLimit
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	return s[:headEnd] + truncationMarker + s[tailStart:]
}
