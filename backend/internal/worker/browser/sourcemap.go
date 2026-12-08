package browser

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/go-sourcemap/sourcemap"

	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

const (
	// maxSourceMapBytes caps a source map that the Worker fetches or decodes.
	maxSourceMapBytes = 5 << 20
	// maxCachedSourceMaps caps decoded source maps retained across SPA/HMR
	// reloads without a main-frame navigation.
	maxCachedSourceMaps = 32
	// maxSourceMapMisses caps cached permanent miss URLs.
	maxSourceMapMisses = 512
	// maxScriptMapURLs caps cached scriptURL -> sourceMapURL mappings.
	maxScriptMapURLs = 1024
)

// errSourceMapTooLarge is a source map past maxSourceMapBytes.
var errSourceMapTooLarge = errors.New("the source map is larger than 5 MB")

// transientSourceMapError marks a temporary failure (such as a dev-server
// rebuild or transport interruption) that must not be cached as a permanent
// source-map miss.
type transientSourceMapError struct{ err error }

func (e *transientSourceMapError) Error() string { return e.err.Error() }
func (e *transientSourceMapError) Unwrap() error { return e.err }

func isTransientSourceMapError(err error) bool {
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, errDialogOpen) ||
		errors.Is(err, errSessionClosed) ||
		errors.Is(err, cdpconn.ErrClosed) {
		return true
	}
	var transient *transientSourceMapError
	if errors.As(err, &transient) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// sourcemapConsumer is a decoded source map.
type sourcemapConsumer = sourcemap.Consumer

type scriptMapKey struct {
	sessionID string
	scriptURL string
}

type sourceMapGeneration struct {
	global  uint64
	session uint64
}

// sourceMaps caches the decoded source maps of one session by (sessionID,
// scriptURL), and the scriptURL -> sourceMapURL pairs learned during
// Debugger.enable passes. A frame navigation drops that session's entries: a
// new document may serve a new transform under the same URL.
type sourceMaps struct {
	mu          sync.Mutex
	generation  uint64
	sessionGen  map[string]uint64
	byURL       map[scriptMapKey]*sourcemap.Consumer
	byURLOrder  []scriptMapKey
	misses      map[scriptMapKey]bool
	missOrder   []scriptMapKey
	scriptURLs  map[scriptMapKey]string
	scriptOrder []scriptMapKey
}

func newSourceMaps() *sourceMaps {
	return &sourceMaps{
		sessionGen: map[string]uint64{},
		byURL:      map[scriptMapKey]*sourcemap.Consumer{},
		misses:     map[scriptMapKey]bool{},
		scriptURLs: map[scriptMapKey]string{},
	}
}

func (m *sourceMaps) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
	m.sessionGen = map[string]uint64{}
	m.byURL = map[scriptMapKey]*sourcemap.Consumer{}
	m.byURLOrder = nil
	m.misses = map[scriptMapKey]bool{}
	m.missOrder = nil
	m.scriptURLs = map[scriptMapKey]string{}
	m.scriptOrder = nil
}

// resetSession drops every cached source map, miss, and script-URL mapping
// belonging to sessionID without disturbing other pages or frames.
func (m *sourceMaps) resetSession(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionGen[sessionID]++
	for key := range m.byURL {
		if key.sessionID == sessionID {
			delete(m.byURL, key)
		}
	}
	m.byURLOrder = slices.DeleteFunc(m.byURLOrder, func(k scriptMapKey) bool { return k.sessionID == sessionID })
	for key := range m.misses {
		if key.sessionID == sessionID {
			delete(m.misses, key)
		}
	}
	m.missOrder = slices.DeleteFunc(m.missOrder, func(k scriptMapKey) bool { return k.sessionID == sessionID })
	for key := range m.scriptURLs {
		if key.sessionID == sessionID {
			delete(m.scriptURLs, key)
		}
	}
	m.scriptOrder = slices.DeleteFunc(m.scriptOrder, func(k scriptMapKey) bool { return k.sessionID == sessionID })
}

func (m *sourceMaps) currentGeneration(sessionID string) sourceMapGeneration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return sourceMapGeneration{global: m.generation, session: m.sessionGen[sessionID]}
}

func (m *sourceMaps) generationCurrentLocked(sessionID string, gen sourceMapGeneration) bool {
	return m.generation == gen.global && m.sessionGen[sessionID] == gen.session
}

func (m *sourceMaps) scriptMapURL(sessionID, scriptURL string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mapURL, ok := m.scriptURLs[scriptMapKey{sessionID: sessionID, scriptURL: scriptURL}]
	return mapURL, ok
}

func (m *sourceMaps) recordScriptMaps(generation sourceMapGeneration, sessionID string, urls map[string]string) {
	if len(urls) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.generationCurrentLocked(sessionID, generation) {
		return
	}
	for scriptURL, mapURL := range urls {
		key := scriptMapKey{sessionID: sessionID, scriptURL: scriptURL}
		_, exists := m.scriptURLs[key]
		if !exists {
			if len(m.scriptOrder) >= maxScriptMapURLs {
				oldest := m.scriptOrder[0]
				m.scriptOrder = m.scriptOrder[1:]
				delete(m.scriptURLs, oldest)
			}
			m.scriptOrder = append(m.scriptOrder, key)
			m.scriptURLs[key] = mapURL
		} else if mapURL != "" {
			m.scriptURLs[key] = mapURL
		}
	}
}

// mapperFor returns the decoded map of a script in sessionID, decoding it on
// first use with load. A script whose map failed permanently is not tried
// again before the next navigation of that session.
func (m *sourceMaps) mapperFor(ctx context.Context, sessionID, scriptURL string, load func(context.Context) (*sourcemap.Consumer, error)) (*sourcemap.Consumer, bool) {
	key := scriptMapKey{sessionID: sessionID, scriptURL: scriptURL}
	m.mu.Lock()
	if consumer, ok := m.byURL[key]; ok {
		m.mu.Unlock()
		return consumer, true
	}
	if m.misses[key] {
		m.mu.Unlock()
		return nil, false
	}
	generation := sourceMapGeneration{global: m.generation, session: m.sessionGen[sessionID]}
	m.mu.Unlock()
	consumer, err := load(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.generationCurrentLocked(sessionID, generation) {
		return nil, false
	}
	if err != nil {
		if !isTransientSourceMapError(err) && ctx.Err() == nil {
			if !m.misses[key] {
				if len(m.missOrder) >= maxSourceMapMisses {
					oldest := m.missOrder[0]
					m.missOrder = m.missOrder[1:]
					delete(m.misses, oldest)
				}
				m.missOrder = append(m.missOrder, key)
				m.misses[key] = true
			}
		}
		return nil, false
	}
	if _, exists := m.byURL[key]; !exists {
		if len(m.byURLOrder) >= maxCachedSourceMaps {
			oldest := m.byURLOrder[0]
			m.byURLOrder = m.byURLOrder[1:]
			delete(m.byURL, oldest)
		}
		m.byURLOrder = append(m.byURLOrder, key)
	}
	m.byURL[key] = consumer
	return consumer, true
}

// loadSourceMap decodes the map that a script specifies: an inline data: URL,
// or a URL relative to the script, which fetch reads.
func loadSourceMap(ctx context.Context, scriptURL, mapURL string, fetch func(context.Context, string) ([]byte, error)) (*sourcemap.Consumer, error) {
	if mapURL == "" {
		return nil, errors.New("the script specifies no source map")
	}
	var data []byte
	if hasCaseInsensitivePrefix(mapURL, "data:") {
		decoded, err := decodeDataURL(mapURL)
		if err != nil {
			return nil, err
		}
		data = decoded
	} else {
		base, err := url.Parse(scriptURL)
		if err != nil {
			return nil, err
		}
		ref, err := url.Parse(mapURL)
		if err != nil {
			return nil, err
		}
		resolved := base.ResolveReference(ref)
		if resolved.Scheme != "http" && resolved.Scheme != "https" {
			return nil, fmt.Errorf("the source map URL %s is not http or https", resolved)
		}
		if data, err = fetch(ctx, resolved.String()); err != nil {
			return nil, err
		}
	}
	if len(data) > maxSourceMapBytes {
		return nil, errSourceMapTooLarge
	}
	return sourcemap.Parse(scriptURL, data)
}

// decodeDataURL decodes a data: URL, base64 or percent-encoded, enforcing
// maxSourceMapBytes during decoding.
func decodeDataURL(raw string) ([]byte, error) {
	rest, ok := cutCaseInsensitivePrefix(raw, "data:")
	if !ok {
		return nil, errors.New("the URL is not a data URL")
	}
	header, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return nil, errors.New("the data URL has no payload")
	}
	if hasCaseInsensitiveSuffix(header, ";base64") {
		return readCapped(base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload)))
	}
	return unescapeDataPayload(payload, maxSourceMapBytes)
}

func hasCaseInsensitivePrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func cutCaseInsensitivePrefix(s, prefix string) (string, bool) {
	if !hasCaseInsensitivePrefix(s, prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

func hasCaseInsensitiveSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

// unescapeDataPayload percent-decodes a non-base64 data: URL payload, stopping
// with errSourceMapTooLarge before allocating past maxBytes.
func unescapeDataPayload(payload string, maxBytes int) ([]byte, error) {
	initialCap := min(len(payload), maxBytes)
	out := make([]byte, 0, initialCap)
	for i := 0; i < len(payload); {
		if len(out) >= maxBytes {
			return nil, errSourceMapTooLarge
		}
		if payload[i] == '%' {
			if i+2 >= len(payload) {
				return nil, url.EscapeError(payload[i:])
			}
			hi, ok1 := unhex(payload[i+1])
			lo, ok2 := unhex(payload[i+2])
			if !ok1 || !ok2 {
				return nil, url.EscapeError(payload[i : i+3])
			}
			out = append(out, (hi<<4)|lo)
			i += 3
			continue
		}
		out = append(out, payload[i])
		i++
	}
	return out, nil
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// readCapped reads at most maxSourceMapBytes.
func readCapped(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxSourceMapBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSourceMapBytes {
		return nil, errSourceMapTooLarge
	}
	return data, nil
}

// mapStackFrame maps a stack frame's 1-based line and column through a
// source map, and returns the original source and its 1-based line and
// column.
func mapStackFrame(consumer *sourcemap.Consumer, line, column int) (source string, origLine, origColumn int, ok bool) {
	if line < 1 || column < 1 {
		return "", 0, 0, false
	}
	// The map counts generated lines from 1 and columns from 0; a stack
	// frame counts both from 1.
	source, _, origLine, origColumn, ok = consumer.Source(line, column-1)
	if !ok || source == "" || origLine < 1 {
		return "", 0, 0, false
	}
	return source, origLine, origColumn + 1, true
}

// sourcePathOf is the normalized path of a mapped source specifier.
func sourcePathOf(source string) string {
	return normalizeSourceSpecifier(source)
}

// normalizeSourceSpecifier turns a framework or source-map specifier into a
// plain path before resolveSourcePath checks it against the working directory:
//   - strips ?query and #hash suffixes;
//   - extracts paths from http(s):// URLs;
//   - decodes file:// URLs, including Windows /C:/... drive paths;
//   - normalizes webpack://, webpack-internal://, turbopack://, and rsc://
//     bundler prefixes (unwrapping nested schemes such as rsc://.../file://...).
func normalizeSourceSpecifier(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for range 4 {
		s = stripQueryAndFragment(s)
		if s == "" {
			return ""
		}
		switch {
		case hasCaseInsensitivePrefix(s, "http://"), hasCaseInsensitivePrefix(s, "https://"):
			if u, err := url.Parse(s); err == nil {
				return u.Path
			}
			return s
		case hasCaseInsensitivePrefix(s, "file://"):
			if u, err := url.Parse(s); err == nil {
				return fileURLPath(u)
			}
			return s
		case hasCaseInsensitivePrefix(s, "rsc://"):
			rest, _ := cutCaseInsensitivePrefix(s, "rsc://")
			if nested, ok := cutNestedScheme(rest); ok {
				s = nested
				continue
			}
			return normalizeBundlerPath(rest, true)
		case hasCaseInsensitivePrefix(s, "webpack-internal://"):
			rest, _ := cutCaseInsensitivePrefix(s, "webpack-internal://")
			return normalizeBundlerPath(rest, false)
		case hasCaseInsensitivePrefix(s, "webpack://"):
			rest, _ := cutCaseInsensitivePrefix(s, "webpack://")
			return normalizeBundlerPath(rest, false)
		case hasCaseInsensitivePrefix(s, "turbopack://"):
			rest, _ := cutCaseInsensitivePrefix(s, "turbopack://")
			return normalizeBundlerPath(rest, false)
		default:
			return s
		}
	}
	return stripQueryAndFragment(s)
}

func stripQueryAndFragment(s string) string {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		return s[:i]
	}
	return s
}

func fileURLPath(u *url.URL) string {
	p := u.Path
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "//" + u.Host + p
	}
	return stripLeadingWindowsDriveSlash(p)
}

func stripLeadingWindowsDriveSlash(p string) string {
	if len(p) >= 3 && p[0] == '/' && isASCIILetter(p[1]) && p[2] == ':' {
		return p[1:]
	}
	return p
}

func isASCIILetter(b byte) bool {
	return ('A' <= b && b <= 'Z') || ('a' <= b && b <= 'z')
}

// cutNestedScheme finds an embedded scheme inside an rsc:// path such as
// "React/Server/file:///abs/App.tsx" or "React/Server/webpack-internal:///(rsc)/./src/App.tsx".
func cutNestedScheme(rest string) (string, bool) {
	lower := strings.ToLower(rest)
	earliest := -1
	for _, scheme := range []string{"file://", "webpack-internal://", "webpack://", "turbopack://", "http://", "https://"} {
		if idx := strings.Index(lower, scheme); idx >= 0 && (earliest < 0 || idx < earliest) {
			earliest = idx
		}
	}
	if earliest < 0 {
		return "", false
	}
	return rest[earliest:], true
}

// normalizeBundlerPath strips the authority/namespace prefix from webpack://,
// webpack-internal://, turbopack://, or rsc:// paths after the scheme.
func normalizeBundlerPath(rest string, isRSC bool) string {
	if unescaped, err := url.PathUnescape(rest); err == nil {
		rest = unescaped
	}
	if strings.HasPrefix(rest, "/") {
		// Empty authority (e.g. webpack:///./src/App.tsx, webpack:///Users/a/App.tsx,
		// turbopack:///[project]/src/App.tsx, webpack-internal:///(rsc)/./src/App.tsx).
		trimmed := rest[1:]
		if isBundlerBucketSegment(trimmed) {
			if _, after, ok := strings.Cut(trimmed, "/"); ok {
				trimmed = after
			}
		}
		if after, ok := strings.CutPrefix(trimmed, "./"); ok {
			return after
		}
		if trimmed != rest[1:] {
			return stripLeadingWindowsDriveSlash(trimmed)
		}
		return stripLeadingWindowsDriveSlash(rest)
	}
	// Non-empty authority (e.g. webpack://app/./src/App.tsx, turbopack://[project]/src/App.tsx,
	// rsc://React/Server/src/App.tsx).
	if isRSC {
		if afterReact, ok := cutCaseInsensitivePrefix(rest, "React/"); ok {
			rest = afterReact
		}
	}
	_, after, ok := strings.Cut(rest, "/")
	if !ok {
		return ""
	}
	if isBundlerBucketSegment(after) {
		if _, tail, ok := strings.Cut(after, "/"); ok {
			after = tail
		}
	}
	if trimmed, ok := strings.CutPrefix(after, "./"); ok {
		return trimmed
	}
	return stripLeadingWindowsDriveSlash(after)
}

// isBundlerBucketSegment matches virtual root buckets such as "[project]/..."
// (Turbopack) or "(rsc)/..." / "(app-pages-browser)/..." (Next.js webpack-internal).
func isBundlerBucketSegment(s string) bool {
	head, _, ok := strings.Cut(s, "/")
	if !ok || len(head) < 2 {
		return false
	}
	return (head[0] == '[' && head[len(head)-1] == ']') || (head[0] == '(' && head[len(head)-1] == ')')
}
