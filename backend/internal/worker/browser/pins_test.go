package browser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedPinsParseIntoOnePinPerPlatform(t *testing.T) {
	t.Parallel()
	pins, err := ParsePins(pinFile)
	require.NoError(t, err)
	platforms := map[string]bool{}
	for _, pin := range pins {
		platforms[pin.Platform] = true
		assert.True(t, strings.HasPrefix(pin.URL, "https://"), pin.URL)
		assert.Positive(t, pin.Size)
		assert.NotEmpty(t, pin.Version)
	}
	for _, goPlatform := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "arm64"}, {"darwin", "amd64"}, {"windows", "amd64"}} {
		name, ok := cftPlatform(goPlatform[0], goPlatform[1])
		require.True(t, ok)
		assert.True(t, platforms[name], "the pin file lists no %s archive", name)
		pin, ok := PinFor(goPlatform[0], goPlatform[1])
		require.True(t, ok)
		assert.Equal(t, name, pin.Platform)
	}
}

func TestPinForAnUnpublishedPlatformIsAbsent(t *testing.T) {
	t.Parallel()
	_, ok := PinFor("linux", "riscv64")
	assert.False(t, ok)
	_, ok = PinFor("windows", "arm64")
	assert.False(t, ok)
}

func TestParsePinsRefusesAMalformedLine(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("a", 64)
	good := digest + "  123  linux64  158.0.8127.107  https://example.com/chrome-linux64.zip"
	pins, err := ParsePins("# a comment\n\n" + good + "\n")
	require.NoError(t, err)
	require.Len(t, pins, 1)
	assert.Equal(t, Pin{Platform: "linux64", Version: "158.0.8127.107", URL: "https://example.com/chrome-linux64.zip", Size: 123, SHA256: digest}, pins[0])

	// Each error states the line, counting the comments and the blank lines,
	// and the rule that the line breaks.
	for name, tc := range map[string]struct{ text, want string }{
		"four fields":         {digest + "  123  linux64  158.0.8127.107", "pin line 1 has 4 fields, want 5"},
		"six fields":          {good + "  extra", "pin line 1 has 6 fields, want 5"},
		"a size that is text": {digest + "  big  linux64  158.0.8127.107  https://example.com/a.zip", `pin line 1 has an invalid size "big"`},
		"a zero size":         {digest + "  0  linux64  158.0.8127.107  https://example.com/a.zip", `pin line 1 has an invalid size "0"`},
		"a negative size":     {digest + "  -5  linux64  158.0.8127.107  https://example.com/a.zip", `pin line 1 has an invalid size "-5"`},
		"a short digest":      {strings.Repeat("a", 63) + "  123  linux64  158.0.8127.107  https://example.com/a.zip", "pin line 1 has an invalid SHA-256"},
		"a long digest":       {strings.Repeat("a", 66) + "  123  linux64  158.0.8127.107  https://example.com/a.zip", "pin line 1 has an invalid SHA-256"},
		"a digest not in hex": {strings.Repeat("g", 64) + "  123  linux64  158.0.8127.107  https://example.com/a.zip", "pin line 1 has an invalid SHA-256"},
		"an uppercase digest": {strings.Repeat("A", 64) + "  123  linux64  158.0.8127.107  https://example.com/a.zip", "pin line 1 has an invalid SHA-256"},
		"a plain http URL":    {digest + "  123  linux64  158.0.8127.107  http://example.com/a.zip", `pin line 1 has a URL that is not https://: "http://example.com/a.zip"`},
		"a repeated platform": {good + "\n" + good, "pin line 2 repeats the platform linux64"},
		"a bad line after a comment and a blank line": {"# a comment\n\n" + digest + "  123  linux64", "pin line 3 has 3 fields, want 5"},
	} {
		_, err := ParsePins(tc.text)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
	}
}

func TestParsePinsOfAFileWithNoPin(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "\n\n", "# only a comment\n  # an indented comment\n", " \t \r\n"} {
		pins, err := ParsePins(text)
		require.NoError(t, err, "%q", text)
		assert.Empty(t, pins, "%q", text)
	}
}

// A line may carry spaces around it, tabs between its fields, and a CRLF
// line end; each pin keeps the order of its line.
func TestParsePinsReadsEachLineOfTheFile(t *testing.T) {
	t.Parallel()
	a, b := strings.Repeat("a", 64), strings.Repeat("0", 63)+"1"
	pins, err := ParsePins("  " + a + "\t123\tlinux64\t158.0.8127.107\thttps://example.com/a.zip  \r\n" +
		b + "  9223372036854775807  win64  158.0.8127.108  https://example.com/b.zip\r\n")
	require.NoError(t, err)
	assert.Equal(t, []Pin{
		{Platform: "linux64", Version: "158.0.8127.107", URL: "https://example.com/a.zip", Size: 123, SHA256: a},
		{Platform: "win64", Version: "158.0.8127.108", URL: "https://example.com/b.zip", Size: 9223372036854775807, SHA256: b},
	}, pins)

	_, err = ParsePins(a + "  9223372036854775808  linux64  158.0.8127.107  https://example.com/a.zip")
	assert.ErrorContains(t, err, "has an invalid size", "a size above the largest int64 does not parse")
}
