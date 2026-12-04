package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeSource(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "SaveBar.tsx")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600))
	return path
}

func TestCheckSourceLine(t *testing.T) {
	t.Parallel()
	path := writeSource(t,
		"export function SaveBar() {", // 1
		"  return (",                  // 2
		"    <div className=\"bar\">", // 3
		"      <button",               // 4
		"        type=\"submit\"",     // 5
		"      >",                     // 6
		"        Save changes",        // 7
		"      </button>",             // 8
		"    </div>",                  // 9
		"  )",                         // 10
		"}",                           // 11
	)
	button := sourceCheck{tag: "button", text: "Save changes"}

	line, approximate := checkSourceLine(path, 4, button)
	assert.Equal(t, 4, line, "a line that opens the tag is kept")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(path, 2, button)
	assert.Equal(t, 2, line, "the tag opens within the next three lines")
	assert.False(t, approximate)

	line, approximate = checkSourceLine(path, 10, button)
	assert.Equal(t, 4, line, "a stale line moves to the tag near the element's text")
	assert.False(t, approximate)

	line, approximate = checkSourceLine(path, 9, sourceCheck{tag: "button", text: "Delete"})
	assert.Equal(t, 9, line, "a file that no longer holds the element keeps the line")
	assert.True(t, approximate)

	line, approximate = checkSourceLine(path, 1, sourceCheck{tag: "span", component: "SaveBar"})
	assert.Equal(t, 1, line)
	assert.True(t, approximate, "a line that opens no tag of that name is approximate")

	assert.False(t, opensTag("    <buttonish>", button), "a longer name is another tag")
	assert.True(t, opensTag("<Button onClick={x}>", sourceCheck{component: "Button"}))
}

func TestCheckSourceLineOfALargeFileIsApproximate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "big.tsx")
	require.NoError(t, os.WriteFile(path, []byte("<button>\n"+strings.Repeat("x", maxSourceCheckBytes)), 0o600))
	line, approximate := checkSourceLine(path, 1, sourceCheck{tag: "button"})
	assert.Equal(t, 1, line)
	assert.True(t, approximate)
}

// The search for a stale line takes the tag nearest to the reported line,
// and counts the element's text only within five lines of the tag.
func TestCheckSourceLineSearchesNearestAndWithinTheTextWindow(t *testing.T) {
	t.Parallel()
	path := writeSource(t,
		"<button>", // 1: holds the text on its fifth line
		"a",        // 2
		"b",        // 3
		"c",        // 4
		"Save",     // 5
		"<button>", // 6: holds "Delete" on its sixth line only
		"d",        // 7
		"e",        // 8
		"f",        // 9
		"g",        // 10
		"Delete",   // 11
		"",         // 12
		"",         // 13
		"",         // 14
		"",         // 15
		"",         // 16
		"<button>", // 17
		"Save",     // 18
	)
	save := sourceCheck{tag: "button", text: "Save"}
	line, approximate := checkSourceLine(path, 10, save)
	assert.Equal(t, 17, line, "the match nearer to line 10 wins: 17 is 7 away, 1 is 9 away")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(path, 1000, save)
	assert.Equal(t, 17, line, "a line past the end of the file searches too")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(path, 0, save)
	assert.Equal(t, 1, line, "a missing line searches from the start")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(path, 13, sourceCheck{tag: "button", text: "Delete"})
	assert.Equal(t, 13, line, "the text on the sixth line from a tag is too far from it")
	assert.True(t, approximate)

	// A tie keeps the first match.
	tie := writeSource(t, "<b>", "x", "", "", "", "", "", "", "<b>", "x")
	line, approximate = checkSourceLine(tie, 5, sourceCheck{tag: "b", text: "x"})
	assert.Equal(t, 1, line)
	assert.False(t, approximate)
}

func TestCheckSourceLineSearchesForTheFirstFortyCharactersOfTheText(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", maxSourceText)
	path := writeSource(t, "<p>", long, "</p>", "", "", "", "", "")
	// The element's text runs past the cap, and the file holds only the
	// first forty characters of it.
	line, approximate := checkSourceLine(path, 7, sourceCheck{tag: "p", text: "  " + long + " and more  "})
	assert.Equal(t, 1, line, "the search looks for the first forty characters of the trimmed text")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(path, 7, sourceCheck{tag: "p", text: "   "})
	assert.Equal(t, 7, line, "a text of spaces is no text to search for")
	assert.True(t, approximate)
}

func TestCheckSourceLineOfAMissingFileIsApproximate(t *testing.T) {
	t.Parallel()
	line, approximate := checkSourceLine(filepath.Join(t.TempDir(), "gone.tsx"), 4, sourceCheck{tag: "button", text: "Save"})
	assert.Equal(t, 4, line)
	assert.True(t, approximate)
	line, approximate = checkSourceLine(filepath.Join(t.TempDir(), "gone.tsx"), 0, sourceCheck{tag: "button"})
	assert.Zero(t, line, "a missing line stays missing")
	assert.True(t, approximate)
}

// confirmsSourceLine accepts the reported line and the next three, and never
// searches past them.
func TestConfirmsSourceLine(t *testing.T) {
	t.Parallel()
	path := writeSource(t, "a", "b", "c", "d", "<button>", "Save")
	button := sourceCheck{tag: "button", text: "Save"}
	for line, want := range map[int]bool{-1: false, 0: false, 1: false, 2: true, 5: true, 6: false, 7: false} {
		assert.Equal(t, want, confirmsSourceLine(path, line, button), "line %d", line)
	}
	assert.True(t, confirmsSourceLine(path, 3, sourceCheck{component: "Button"}), "the component's name counts as a tag")
	assert.False(t, confirmsSourceLine(filepath.Join(t.TempDir(), "gone.tsx"), 1, button), "a missing file confirms nothing")

	big := filepath.Join(t.TempDir(), "big.tsx")
	require.NoError(t, os.WriteFile(big, []byte("<button>\n"+strings.Repeat("x", maxSourceCheckBytes)), 0o600))
	assert.False(t, confirmsSourceLine(big, 1, button), "a file over 2 MiB confirms nothing")
	atCap := filepath.Join(t.TempDir(), "cap.tsx")
	require.NoError(t, os.WriteFile(atCap, []byte("<button>\n"+strings.Repeat("x", maxSourceCheckBytes-len("<button>\n"))), 0o600))
	assert.True(t, confirmsSourceLine(atCap, 1, button), "a file of exactly 2 MiB is read")
}

func TestOpensTag(t *testing.T) {
	t.Parallel()
	button := sourceCheck{tag: "button"}
	for line, want := range map[string]bool{
		"<button":                true,
		"  <BUTTON type=x>":      true,
		"<button/>":              true,
		"<span><button>":         true,
		"<buttons><button>":      true,
		"<button-group>":         false,
		"<button_x>":             false,
		"<button.x>":             false,
		"<button:x>":             false,
		"<button2>":              false,
		"button":                 false,
		"</button>":              false,
		"<buttonish><buttonish>": false,
		"":                       false,
	} {
		assert.Equal(t, want, opensTag(line, button), "line %q", line)
	}
	assert.False(t, opensTag("<button>", sourceCheck{}), "no name opens nothing")
	assert.True(t, opensTag("<SaveBar busy>", sourceCheck{tag: "div", component: "SaveBar"}), "the component's name, whatever its case")
	assert.False(t, opensTag("<SaveBar.Item>", sourceCheck{component: "SaveBar"}), "a member of the component is another tag")
}
