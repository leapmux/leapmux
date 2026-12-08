package browser

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eventSummary is "type key modifiers text" per event.
func eventSummary(events []*input.DispatchKeyEventParams) []string {
	var out []string
	for _, e := range events {
		out = append(out, string(e.Type)+" "+e.Key+" "+string(rune('0'+e.Modifiers))+" "+e.Text)
	}
	return out
}

func TestParseChord(t *testing.T) {
	t.Parallel()
	enter, err := parseChord("Enter", "linux")
	require.NoError(t, err)
	assert.Equal(t, []string{"keyDown Enter 0 \r", "keyUp Enter 0 "}, eventSummary(enter.keyEvents()))
	assert.Equal(t, int64(13), enter.key.keyCode)

	chord, err := parseChord("Control+Shift+K", "linux")
	require.NoError(t, err)
	assert.Equal(t, int64(modifierCtrl|modifierShift), chord.modifiers)
	assert.Equal(t, []string{
		"rawKeyDown Control 2 ",
		"rawKeyDown Shift : ",
		"rawKeyDown K : ",
		"keyUp K : ",
		"keyUp Shift 2 ",
		"keyUp Control 0 ",
	}, eventSummary(chord.keyEvents()), "a shortcut types nothing, and the modifiers go up in reverse")

	backtab, err := parseChord("Shift+Tab", "linux")
	require.NoError(t, err)
	assert.Equal(t, "Tab", backtab.key.key)
	assert.Equal(t, int64(modifierShift), backtab.modifiers)

	upper, err := parseChord("shift+a", "linux")
	require.NoError(t, err)
	assert.Equal(t, "A", upper.key.key, "Shift selects the key's shifted form; modifier names are case-insensitive")
	assert.Contains(t, eventSummary(upper.keyEvents()), "keyDown A 8 A")

	plus, err := parseChord("Control++", "linux")
	require.NoError(t, err)
	assert.Equal(t, "+", plus.key.key)
	alone, err := parseChord("+", "linux")
	require.NoError(t, err)
	assert.Equal(t, "+", alone.key.key)
	shift, err := parseChord("Shift", "linux")
	require.NoError(t, err)
	assert.Equal(t, "Shift", shift.key.key)
	assert.Zero(t, shift.modifiers)
	assert.Equal(t, []string{"rawKeyDown Shift 8 ", "keyUp Shift 0 "}, eventSummary(shift.keyEvents()))
}

func TestParseChordModMeansMetaOnMacOSOnly(t *testing.T) {
	t.Parallel()
	mac, err := parseChord("Mod+A", "darwin")
	require.NoError(t, err)
	assert.Equal(t, int64(modifierMeta), mac.modifiers)
	assert.Equal(t, []string{"selectAll"}, mac.commands, "macOS needs the editing command with a dispatched key")
	linux, err := parseChord("Mod+A", "linux")
	require.NoError(t, err)
	assert.Equal(t, int64(modifierCtrl), linux.modifiers)
	assert.Empty(t, linux.commands)
	windows, err := parseChord("Mod+A", "windows")
	require.NoError(t, err)
	assert.Equal(t, int64(modifierCtrl), windows.modifiers)
}

func TestParseChordRefusesABadChord(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "   ", "Hyper", "Control+", "Control+Shift+Nope", "K+Control", "Shift+Shift+A", "Control+Enter+A"} {
		_, err := parseChord(bad, "linux")
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "chord %q", bad)
	}
}

func TestTypeEvents(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"keyDown a 0 a", "keyUp a 0 "}, eventSummary(typeEvents('a')))
	assert.Equal(t, []string{"rawKeyDown Shift 8 ", "keyDown ! 8 !", "keyUp ! 8 ", "keyUp Shift 0 "}, eventSummary(typeEvents('!')))
	assert.Equal(t, "Digit1", typeEvents('!')[1].Code, "a shifted character uses its physical key")
	assert.Equal(t, []string{"keyDown Enter 0 \r", "keyUp Enter 0 "}, eventSummary(typeEvents('\n')))
	assert.Nil(t, typeEvents('한'), "a character outside the layout is inserted, not typed")
	assert.Nil(t, typeEvents('é'))
}

func TestParseChordReadsEachModifierAlias(t *testing.T) {
	t.Parallel()
	for alias, bit := range map[string]int64{
		"Control": modifierCtrl, "ctrl": modifierCtrl, "CTRL": modifierCtrl,
		"Shift": modifierShift,
		"Alt":   modifierAlt, "Option": modifierAlt,
		"Meta": modifierMeta, "Cmd": modifierMeta, "command": modifierMeta,
	} {
		c, err := parseChord(alias+"+F5", "linux")
		require.NoError(t, err, alias)
		assert.Equal(t, bit, c.modifiers, alias)
		assert.Equal(t, "F5", c.key.key, alias)
		require.Len(t, c.held, 1, alias)
		events := c.keyEvents()
		require.Len(t, events, 4, alias)
		assert.Equal(t, bit, events[0].Modifiers, "%s: the modifier's own key down carries its bit", alias)
		assert.Equal(t, int64(0), events[3].Modifiers, "%s: the modifier's key up releases its bit", alias)
	}
	_, err := parseChord("Ctrl+Control+A", "linux")
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr, "two aliases of one modifier repeat it")
	assert.Contains(t, argErr.Message, "repeats the modifier")
}

// The modifiers go down in the order of the chord and up in reverse, each
// event carrying the modifiers held at that moment; a chord with Control,
// Alt, or Meta types nothing.
func TestChordKeyEventsHoldTheModifiersInOrder(t *testing.T) {
	t.Parallel()
	c, err := parseChord("Meta+Alt+Control+Shift+Z", "linux")
	require.NoError(t, err)
	var got []string
	for _, e := range c.keyEvents() {
		got = append(got, fmt.Sprintf("%s %s %d %q", e.Type, e.Key, e.Modifiers, e.Text))
	}
	assert.Equal(t, []string{
		`rawKeyDown Meta 4 ""`,
		`rawKeyDown Alt 5 ""`,
		`rawKeyDown Control 7 ""`,
		`rawKeyDown Shift 15 ""`,
		`rawKeyDown Z 15 ""`,
		`keyUp Z 15 ""`,
		`keyUp Shift 7 ""`,
		`keyUp Control 5 ""`,
		`keyUp Alt 4 ""`,
		`keyUp Meta 0 ""`,
	}, got)

	shifted, err := parseChord("Shift+1", "linux")
	require.NoError(t, err)
	assert.Equal(t, "!", shifted.key.key, "Shift selects the shifted form of a digit")
	assert.Equal(t, "Digit1", shifted.key.code)
	assert.Equal(t, "!", shifted.keyEvents()[1].Text, "Shift alone still types")
	space, err := parseChord("Space", "linux")
	require.NoError(t, err)
	assert.Equal(t, " ", space.keyEvents()[0].Text)
	esc, err := parseChord("Esc", "linux")
	require.NoError(t, err)
	assert.Equal(t, "Escape", esc.key.key, "Esc is Escape")
	for i := 1; i <= 12; i++ {
		f, err := parseChord(fmt.Sprintf("F%d", i), "linux")
		require.NoError(t, err)
		assert.Equal(t, int64(111+i), f.key.keyCode, "F%d", i)
	}
	_, err = parseChord("F13", "linux")
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr, "the layout has no F13")
}

// On macOS the editing command of a chord depends on its modifiers and its
// physical key, whatever order the chord states the modifiers in.
func TestParseChordFindsTheMacEditingCommand(t *testing.T) {
	t.Parallel()
	for chord, commands := range map[string][]string{
		"Meta+Shift+Z":   {"redo"},
		"Shift+Meta+z":   {"redo"},
		"Meta+Z":         {"undo"},
		"Alt+ArrowLeft":  {"moveWordLeft"},
		"Shift+Tab":      {"insertBacktab"},
		"Control+K":      {"deleteToEndOfParagraph"},
		"Enter":          {"insertNewline"},
		"Meta+Control+A": nil,
		"Meta+Q":         nil,
	} {
		c, err := parseChord(chord, "darwin")
		require.NoError(t, err, chord)
		assert.Equal(t, commands, c.commands, chord)
		down := c.keyEvents()[len(c.held)]
		assert.Equal(t, commands, down.Commands, "%s: the key's down event carries the command", chord)
		for i, e := range c.keyEvents() {
			if i != len(c.held) {
				assert.Nil(t, e.Commands, "%s: only the key's down event carries the command", chord)
			}
		}
	}
	c, err := parseChord("Meta+Shift+Z", "linux")
	require.NoError(t, err)
	assert.Nil(t, c.commands, "another platform needs no command")
}

func TestTypeEventsOfEachKindOfCharacter(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"rawKeyDown Shift 8 ", "keyDown A 8 A", "keyUp A 8 ", "keyUp Shift 0 "}, eventSummary(typeEvents('A')), "an uppercase letter holds Shift")
	assert.Equal(t, "KeyA", typeEvents('A')[1].Code)
	assert.Equal(t, []string{"rawKeyDown Shift 8 ", "keyDown \" 8 \"", "keyUp \" 8 ", "keyUp Shift 0 "}, eventSummary(typeEvents('"')))
	assert.Equal(t, "Quote", typeEvents('"')[1].Code)
	assert.Equal(t, []string{"keyDown   0  ", "keyUp   0 "}, eventSummary(typeEvents(' ')))
	assert.Equal(t, []string{"rawKeyDown Tab 0 ", "keyUp Tab 0 "}, eventSummary(typeEvents('\t')), "a tab moves the focus and types nothing")
	assert.Equal(t, eventSummary(typeEvents('\n')), eventSummary(typeEvents('\r')), "a carriage return is Enter too")
	for r := rune(0x21); r < 0x7f; r++ {
		assert.NotNil(t, typeEvents(r), "the US layout types %q", r)
	}
	assert.Nil(t, typeEvents(0), "a NUL is not typed")
	assert.Nil(t, typeEvents(0x7f), "DEL is not typed")
}
