package browser

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"

	"github.com/go-sourcemap/sourcemap"
)

// maxSourceMapBytes caps a source map that the Worker fetches or decodes.
const maxSourceMapBytes = 5 << 20

// errSourceMapTooLarge is a source map past maxSourceMapBytes.
var errSourceMapTooLarge = errors.New("the source map is larger than 5 MB")

// sourcemapConsumer is a decoded source map.
type sourcemapConsumer = sourcemap.Consumer

// sourceMaps caches the decoded source maps of one session by script URL. A
// navigation drops it: a new document may serve a new transform under the
// same URL.
type sourceMaps struct {
	mu         sync.Mutex
	generation uint64
	byURL      map[string]*sourcemap.Consumer
	misses     map[string]bool
}

func newSourceMaps() *sourceMaps {
	return &sourceMaps{byURL: map[string]*sourcemap.Consumer{}, misses: map[string]bool{}}
}

func (m *sourceMaps) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
	m.byURL = map[string]*sourcemap.Consumer{}
	m.misses = map[string]bool{}
}

// mapperFor returns the decoded map of a script, decoding it on first use
// with load. A script whose map failed to load is not tried again before the
// next navigation.
func (m *sourceMaps) mapperFor(ctx context.Context, scriptURL string, load func(context.Context) (*sourcemap.Consumer, error)) (*sourcemap.Consumer, bool) {
	m.mu.Lock()
	if consumer, ok := m.byURL[scriptURL]; ok {
		m.mu.Unlock()
		return consumer, true
	}
	if m.misses[scriptURL] {
		m.mu.Unlock()
		return nil, false
	}
	generation := m.generation
	m.mu.Unlock()
	consumer, err := load(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.generation != generation {
		return nil, false
	}
	if err != nil {
		m.misses[scriptURL] = true
		return nil, false
	}
	m.byURL[scriptURL] = consumer
	return consumer, true
}

// loadSourceMap decodes the map that a script names: an inline data: URL,
// or a URL relative to the script, which fetch reads.
func loadSourceMap(ctx context.Context, scriptURL, mapURL string, fetch func(context.Context, string) ([]byte, error)) (*sourcemap.Consumer, error) {
	if mapURL == "" {
		return nil, errors.New("the script names no source map")
	}
	var data []byte
	if strings.HasPrefix(mapURL, "data:") {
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

// decodeDataURL decodes a data: URL, base64 or percent-encoded.
func decodeDataURL(raw string) ([]byte, error) {
	header, payload, ok := strings.Cut(strings.TrimPrefix(raw, "data:"), ",")
	if !ok {
		return nil, errors.New("the data URL has no payload")
	}
	if strings.HasSuffix(header, ";base64") {
		if base64.StdEncoding.DecodedLen(len(payload)) > maxSourceMapBytes {
			return nil, errSourceMapTooLarge
		}
		return base64.StdEncoding.DecodeString(payload)
	}
	decoded, err := url.PathUnescape(payload)
	if err != nil {
		return nil, err
	}
	return []byte(decoded), nil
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

// sourcePathOf is the path of a mapped source: the path of an http(s) URL,
// or the source as it is.
func sourcePathOf(source string) string {
	if u, err := url.Parse(source); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return u.Path
	}
	return source
}
