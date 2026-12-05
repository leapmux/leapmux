package browser

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// vlq encodes the base64 VLQ of a source map segment.
func vlq(values ...int) string {
	const digits = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var b strings.Builder
	for _, v := range values {
		u := v << 1
		if v < 0 {
			u = (-v << 1) | 1
		}
		for {
			digit := u & 31
			u >>= 5
			if u > 0 {
				digit |= 32
			}
			b.WriteByte(digits[digit])
			if u == 0 {
				break
			}
		}
	}
	return b.String()
}

// testSourceMap maps generated line 3, column 4 (0-based) to line 12,
// column 6 (0-based) of /src/SaveBar.tsx.
func testSourceMap() string {
	return `{"version":3,"sources":["/src/SaveBar.tsx"],"names":[],"mappings":";;` + vlq(4, 0, 11, 6) + `"}`
}

func TestLoadSourceMapFromADataURL(t *testing.T) {
	t.Parallel()
	mapURL := "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(testSourceMap()))
	consumer, err := loadSourceMap(t.Context(), "http://localhost:5173/src/SaveBar.tsx?t=1", mapURL, nil)
	require.NoError(t, err)
	source, line, column, ok := mapStackFrame(consumer, 3, 5)
	require.True(t, ok)
	assert.Equal(t, "/src/SaveBar.tsx", sourcePathOf(source))
	assert.Equal(t, 12, line)
	assert.Equal(t, 7, column, "the map's 0-based column comes back 1-based")
	_, _, _, ok = mapStackFrame(consumer, 0, 1)
	assert.False(t, ok)

	plain := "data:application/json," + strings.ReplaceAll(testSourceMap(), `"`, "%22")
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", plain, nil)
	require.NoError(t, err, "a percent-encoded data URL")
}

func TestLoadSourceMapFetchesARelativeURL(t *testing.T) {
	t.Parallel()
	var fetched string
	fetch := func(_ context.Context, url string) ([]byte, error) {
		fetched = url
		return []byte(testSourceMap()), nil
	}
	_, err := loadSourceMap(t.Context(), "http://localhost:5173/src/SaveBar.tsx?t=2", "SaveBar.tsx.map", fetch)
	require.NoError(t, err)
	assert.Equal(t, "http://localhost:5173/src/SaveBar.tsx.map", fetched)

	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", "file:///etc/passwd", fetch)
	require.Error(t, err, "a map URL that is not http is refused")
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", "", fetch)
	require.Error(t, err)
	big := "data:application/json;base64," + strings.Repeat("A", 4*(maxSourceMapBytes/3+4))
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", big, fetch)
	require.ErrorIs(t, err, errSourceMapTooLarge)
}

func TestSourceMapsCacheAndForget(t *testing.T) {
	t.Parallel()
	maps := newSourceMaps()
	loads := 0
	load := func(context.Context) (*sourcemapConsumer, error) {
		loads++
		return loadSourceMap(t.Context(), "http://x/a.js", "data:application/json;base64,"+base64.StdEncoding.EncodeToString([]byte(testSourceMap())), nil)
	}
	_, ok := maps.mapperFor(t.Context(), "http://x/a.js", load)
	require.True(t, ok)
	_, ok = maps.mapperFor(t.Context(), "http://x/a.js", load)
	require.True(t, ok)
	assert.Equal(t, 1, loads, "a decoded map is cached")
	failing := func(context.Context) (*sourcemapConsumer, error) { loads++; return nil, errors.New("gone") }
	_, ok = maps.mapperFor(t.Context(), "http://x/b.js", failing)
	assert.False(t, ok)
	_, ok = maps.mapperFor(t.Context(), "http://x/b.js", failing)
	assert.False(t, ok)
	assert.Equal(t, 2, loads, "a failed map is not tried again before a navigation")
	maps.reset()
	_, _ = maps.mapperFor(t.Context(), "http://x/a.js", load)
	assert.Equal(t, 3, loads, "a navigation drops the cache")
}

func TestSourceMapsDiscardsLoadsThatCrossNavigation(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed load=%t", fail), func(t *testing.T) {
			maps := newSourceMaps()
			ctx := testutil.DeadlineContext(t)
			const script = "http://localhost:5173/a.js"
			mapURL := "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(testSourceMap()))
			started, release := make(chan struct{}), make(chan struct{})
			finished := make(chan bool, 1)
			go func() {
				_, ok := maps.mapperFor(ctx, script, func(ctx context.Context) (*sourcemapConsumer, error) {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					if fail {
						return nil, errors.New("map not available in the previous document")
					}
					return loadSourceMap(ctx, script, mapURL, nil)
				})
				finished <- ok
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("source map load did not start")
			}
			maps.reset()
			close(release)
			select {
			case ok := <-finished:
				assert.False(t, ok, "navigation discards the previous document's result")
			case <-ctx.Done():
				t.Fatal("source map load did not end")
			}
			loads := 0
			_, ok := maps.mapperFor(ctx, script, func(ctx context.Context) (*sourcemapConsumer, error) {
				loads++
				return loadSourceMap(ctx, script, mapURL, nil)
			})
			assert.True(t, ok)
			assert.Equal(t, 1, loads, "the new document loads its own source map")
		})
	}
}

func TestDecodeDataURLRefusesAMalformedURL(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"no payload":                   "data:application/json;base64",
		"base64 that does not decode":  "data:application/json;base64,!!!!",
		"a percent escape that is bad": "data:application/json,%zz",
	} {
		_, err := decodeDataURL(raw)
		assert.Error(t, err, name)
	}
	empty, err := decodeDataURL("data:,")
	require.NoError(t, err)
	assert.Empty(t, empty, "an empty payload decodes to nothing")
	plain, err := decodeDataURL("data:application/json,%7B%7D")
	require.NoError(t, err)
	assert.Equal(t, "{}", string(plain))
}

func TestLoadSourceMapRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	fetchErr := errors.New("connection refused")
	failing := func(context.Context, string) ([]byte, error) { return nil, fetchErr }
	_, err := loadSourceMap(t.Context(), "http://localhost:5173/a.js", "a.js.map", failing)
	require.ErrorIs(t, err, fetchErr, "a failed fetch fails the load")

	tooLarge := func(context.Context, string) ([]byte, error) { return make([]byte, maxSourceMapBytes+1), nil }
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", "a.js.map", tooLarge)
	require.ErrorIs(t, err, errSourceMapTooLarge, "a fetched map over 5 MB")

	garbage := func(context.Context, string) ([]byte, error) { return []byte("not json"), nil }
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", "a.js.map", garbage)
	require.Error(t, err, "a map that does not parse")

	never := func(context.Context, string) ([]byte, error) {
		t.Error("the map URL must not be fetched")
		return nil, errors.New("unexpected")
	}
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", "http://exa mple.com/%zz", never)
	require.Error(t, err, "a map URL that does not parse")
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/%zz", "a.js.map", never)
	require.Error(t, err, "a script URL that does not parse")
	_, err = loadSourceMap(t.Context(), "http://localhost:5173/a.js", "data:application/json;base64", never)
	require.Error(t, err, "a data URL with no payload")
}

// A map URL resolves against the script's URL as a browser resolves it, and
// keeps an absolute http or https URL as it is.
func TestLoadSourceMapResolvesTheMapURLAgainstTheScript(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ script, mapURL, want string }{
		{"http://localhost:5173/src/a.js?t=1", "/maps/a.js.map", "http://localhost:5173/maps/a.js.map"},
		{"https://app.localhost/src/a.js", "//cdn.localhost/a.js.map", "https://cdn.localhost/a.js.map"},
		{"http://localhost:5173/src/a.js", "https://maps.localhost/a.js.map", "https://maps.localhost/a.js.map"},
		{"http://localhost:5173/src/deep/a.js", "../a.js.map", "http://localhost:5173/src/a.js.map"},
	} {
		var fetched string
		fetch := func(_ context.Context, url string) ([]byte, error) {
			fetched = url
			return []byte(testSourceMap()), nil
		}
		_, err := loadSourceMap(t.Context(), tc.script, tc.mapURL, fetch)
		require.NoError(t, err, tc.mapURL)
		assert.Equal(t, tc.want, fetched, tc.mapURL)
	}
	for _, mapURL := range []string{"ftp://localhost/a.js.map", "javascript:alert(1)", "chrome://map"} {
		_, err := loadSourceMap(t.Context(), "http://localhost:5173/a.js", mapURL, func(context.Context, string) ([]byte, error) {
			t.Errorf("the map URL %s must not be fetched", mapURL)
			return nil, errors.New("unexpected")
		})
		require.Error(t, err, mapURL)
	}
}

func TestMapStackFrameOfAPositionTheMapDoesNotCover(t *testing.T) {
	t.Parallel()
	consumer, err := loadSourceMap(t.Context(), "http://x/a.js", "data:application/json;base64,"+base64.StdEncoding.EncodeToString([]byte(testSourceMap())), nil)
	require.NoError(t, err)
	for _, pos := range [][2]int{{0, 5}, {3, 0}, {-1, -1}, {1, 1}} {
		_, _, _, ok := mapStackFrame(consumer, pos[0], pos[1])
		assert.False(t, ok, "line %d column %d", pos[0], pos[1])
	}
}

func TestSourcePathOf(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		"http://localhost:5173/src/App.tsx?t=1": "/src/App.tsx",
		"HTTPS://app.localhost/src/App.tsx":     "/src/App.tsx",
		"webpack:///src/App.tsx":                "webpack:///src/App.tsx",
		"/src/App.tsx":                          "/src/App.tsx",
		"src/App.tsx":                           "src/App.tsx",
		"":                                      "",
	} {
		assert.Equal(t, want, sourcePathOf(source), "source %q", source)
	}
}

func TestReadCapped(t *testing.T) {
	t.Parallel()
	data, err := readCapped(strings.NewReader(strings.Repeat("m", maxSourceMapBytes)))
	require.NoError(t, err)
	assert.Len(t, data, maxSourceMapBytes, "a map of exactly 5 MB is read")
	_, err = readCapped(strings.NewReader(strings.Repeat("m", maxSourceMapBytes+1)))
	require.ErrorIs(t, err, errSourceMapTooLarge)
	readErr := errors.New("connection reset")
	_, err = readCapped(io.MultiReader(strings.NewReader("{"), iotest.ErrReader(readErr)))
	require.ErrorIs(t, err, readErr)
}
