package browser

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func sourceReader(lines ...string) *strings.Reader {
	return strings.NewReader(strings.Join(lines, "\n"))
}

func TestCheckSourceLine(t *testing.T) {
	t.Parallel()
	file := sourceReader(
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

	line, approximate := checkSourceLine(file, 4, button)
	assert.Equal(t, 4, line, "a line that opens the tag is kept")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(file, 2, button)
	assert.Equal(t, 2, line, "the tag opens within the next three lines")
	assert.False(t, approximate)

	line, approximate = checkSourceLine(file, 10, button)
	assert.Equal(t, 4, line, "a stale line moves to the tag near the element's text")
	assert.False(t, approximate)

	line, approximate = checkSourceLine(file, 9, sourceCheck{tag: "button", text: "Delete"})
	assert.Equal(t, 9, line, "a file that no longer holds the element keeps the line")
	assert.True(t, approximate)

	line, approximate = checkSourceLine(file, 1, sourceCheck{tag: "span", component: "SaveBar"})
	assert.Equal(t, 1, line)
	assert.True(t, approximate, "a line that opens no tag of that name is approximate")

	assert.False(t, opensTag("    <buttonish>", button), "a longer name is another tag")
	assert.True(t, opensTag("<Button onClick={x}>", sourceCheck{component: "Button"}))
}

func TestCheckSourceLineOfALargeFileIsApproximate(t *testing.T) {
	t.Parallel()
	file := sourceReader("<button>", strings.Repeat("x", maxSourceCheckBytes))
	line, approximate := checkSourceLine(file, 1, sourceCheck{tag: "button"})
	assert.Equal(t, 1, line)
	assert.True(t, approximate)
}

// The search for a stale line takes the tag nearest to the reported line,
// and counts the element's text only within five lines of the tag.
func TestCheckSourceLineSearchesNearestAndWithinTheTextWindow(t *testing.T) {
	t.Parallel()
	file := sourceReader(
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
	line, approximate := checkSourceLine(file, 10, save)
	assert.Equal(t, 17, line, "the match nearer to line 10 wins: 17 is 7 away, 1 is 9 away")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(file, 1000, save)
	assert.Equal(t, 17, line, "a line past the end of the file searches too")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(file, 0, save)
	assert.Equal(t, 1, line, "a missing line searches from the start")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(file, 13, sourceCheck{tag: "button", text: "Delete"})
	assert.Equal(t, 13, line, "the text on the sixth line from a tag is too far from it")
	assert.True(t, approximate)

	// A tie keeps the first match.
	tie := sourceReader("<b>", "x", "", "", "", "", "", "", "<b>", "x")
	line, approximate = checkSourceLine(tie, 5, sourceCheck{tag: "b", text: "x"})
	assert.Equal(t, 1, line)
	assert.False(t, approximate)
}

func TestCheckSourceLineSearchesForTheFirstFortyCharactersOfTheText(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", maxSourceText)
	file := sourceReader("<p>", long, "</p>", "", "", "", "", "")
	// The element's text runs past the cap, and the file holds only the
	// first forty characters of it.
	line, approximate := checkSourceLine(file, 7, sourceCheck{tag: "p", text: "  " + long + " and more  "})
	assert.Equal(t, 1, line, "the search looks for the first forty characters of the trimmed text")
	assert.False(t, approximate)
	line, approximate = checkSourceLine(file, 7, sourceCheck{tag: "p", text: "   "})
	assert.Equal(t, 7, line, "a text of spaces is no text to search for")
	assert.True(t, approximate)
}

func TestCheckSourceLineOfAnUnreadableFileIsApproximate(t *testing.T) {
	t.Parallel()
	line, approximate := checkSourceLine((*os.File)(nil), 4, sourceCheck{tag: "button", text: "Save"})
	assert.Equal(t, 4, line)
	assert.True(t, approximate)
	line, approximate = checkSourceLine((*os.File)(nil), 0, sourceCheck{tag: "button"})
	assert.Zero(t, line, "a missing line stays missing")
	assert.True(t, approximate)
}

// confirmsSourceLine accepts the reported line and the next three, and never
// searches past them.
func TestConfirmsSourceLine(t *testing.T) {
	t.Parallel()
	file := sourceReader("a", "b", "c", "d", "<button>", "Save")
	button := sourceCheck{tag: "button", text: "Save"}
	for line, want := range map[int]bool{-1: false, 0: false, 1: false, 2: true, 5: true, 6: false, 7: false} {
		assert.Equal(t, want, confirmsSourceLine(file, line, button), "line %d", line)
	}
	assert.True(t, confirmsSourceLine(file, 3, sourceCheck{component: "Button"}), "the component's name counts as a tag")
	assert.False(t, confirmsSourceLine((*os.File)(nil), 1, button), "an unreadable file confirms nothing")

	big := sourceReader("<button>", strings.Repeat("x", maxSourceCheckBytes))
	assert.False(t, confirmsSourceLine(big, 1, button), "a file over 2 MiB confirms nothing")
	atCap := sourceReader("<button>", strings.Repeat("x", maxSourceCheckBytes-len("<button>\n")))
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
