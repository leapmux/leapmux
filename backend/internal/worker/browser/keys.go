package browser

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/chromedp/cdproto/input"
)

// The modifier bits of CDP's Input domain.
const (
	modifierAlt   = 1
	modifierCtrl  = 2
	modifierMeta  = 4
	modifierShift = 8
)

// keyDef is one key of the US keyboard layout, as Puppeteer's
// USKeyboardLayout describes it.
type keyDef struct {
	key     string
	code    string
	keyCode int64
	// text is what the key types; empty for a key that types nothing.
	text string
	// location is 1 for a left key and 2 for a right one, such as Shift.
	location int64
	// shifted is the key that this key becomes with Shift, for a printable
	// key: "a" → "A", "1" → "!".
	shifted string
}

// usKeys maps a key name (the DOM key value) to its definition.
var usKeys = buildUSKeys()

// charKeys maps a printable character to the key that types it and whether
// that key needs Shift.
var charKeys = buildCharKeys()

func buildUSKeys() map[string]keyDef {
	keys := map[string]keyDef{
		"Enter":      {key: "Enter", code: "Enter", keyCode: 13, text: "\r"},
		"Tab":        {key: "Tab", code: "Tab", keyCode: 9},
		"Backspace":  {key: "Backspace", code: "Backspace", keyCode: 8},
		"Delete":     {key: "Delete", code: "Delete", keyCode: 46},
		"Escape":     {key: "Escape", code: "Escape", keyCode: 27},
		"Insert":     {key: "Insert", code: "Insert", keyCode: 45},
		"Home":       {key: "Home", code: "Home", keyCode: 36},
		"End":        {key: "End", code: "End", keyCode: 35},
		"PageUp":     {key: "PageUp", code: "PageUp", keyCode: 33},
		"PageDown":   {key: "PageDown", code: "PageDown", keyCode: 34},
		"ArrowLeft":  {key: "ArrowLeft", code: "ArrowLeft", keyCode: 37},
		"ArrowUp":    {key: "ArrowUp", code: "ArrowUp", keyCode: 38},
		"ArrowRight": {key: "ArrowRight", code: "ArrowRight", keyCode: 39},
		"ArrowDown":  {key: "ArrowDown", code: "ArrowDown", keyCode: 40},
		"CapsLock":   {key: "CapsLock", code: "CapsLock", keyCode: 20},
		"Shift":      {key: "Shift", code: "ShiftLeft", keyCode: 16, location: 1},
		"Control":    {key: "Control", code: "ControlLeft", keyCode: 17, location: 1},
		"Alt":        {key: "Alt", code: "AltLeft", keyCode: 18, location: 1},
		"Meta":       {key: "Meta", code: "MetaLeft", keyCode: 91, location: 1},
		" ":          {key: " ", code: "Space", keyCode: 32, text: " "},
	}
	keys["Space"] = keys[" "]
	keys["Esc"] = keys["Escape"]
	for i := 1; i <= 12; i++ {
		name := fmt.Sprintf("F%d", i)
		keys[name] = keyDef{key: name, code: name, keyCode: int64(111 + i)}
	}
	for c := 'a'; c <= 'z'; c++ {
		lower, upper := string(c), strings.ToUpper(string(c))
		code := "Key" + upper
		keys[lower] = keyDef{key: lower, code: code, keyCode: int64(c - 'a' + 'A'), text: lower, shifted: upper}
		keys[upper] = keyDef{key: upper, code: code, keyCode: int64(c - 'a' + 'A'), text: upper}
	}
	digitsShifted := ")!@#$%^&*("
	for d := '0'; d <= '9'; d++ {
		digit := string(d)
		shifted := string(digitsShifted[d-'0'])
		code := "Digit" + digit
		keys[digit] = keyDef{key: digit, code: code, keyCode: int64(d), text: digit, shifted: shifted}
		keys[shifted] = keyDef{key: shifted, code: code, keyCode: int64(d), text: shifted}
	}
	for _, p := range []struct {
		plain, shifted, code string
		keyCode              int64
	}{
		{";", ":", "Semicolon", 186},
		{"=", "+", "Equal", 187},
		{",", "<", "Comma", 188},
		{"-", "_", "Minus", 189},
		{".", ">", "Period", 190},
		{"/", "?", "Slash", 191},
		{"`", "~", "Backquote", 192},
		{"[", "{", "BracketLeft", 219},
		{`\`, "|", "Backslash", 220},
		{"]", "}", "BracketRight", 221},
		{"'", `"`, "Quote", 222},
	} {
		keys[p.plain] = keyDef{key: p.plain, code: p.code, keyCode: p.keyCode, text: p.plain, shifted: p.shifted}
		keys[p.shifted] = keyDef{key: p.shifted, code: p.code, keyCode: p.keyCode, text: p.shifted}
	}
	return keys
}

// charKey is how a printable character is typed.
type charKey struct {
	def   keyDef
	shift bool
}

func buildCharKeys() map[rune]charKey {
	chars := map[rune]charKey{}
	for name, def := range usKeys {
		if def.text == "" || utf8.RuneCountInString(name) != 1 {
			continue
		}
		r, _ := utf8.DecodeRuneInString(name)
		chars[r] = charKey{def: def}
	}
	// A character that is the shifted form of another key needs Shift.
	for _, def := range usKeys {
		if def.shifted == "" {
			continue
		}
		r, _ := utf8.DecodeRuneInString(def.shifted)
		chars[r] = charKey{def: usKeys[def.shifted], shift: true}
	}
	chars['\n'] = charKey{def: usKeys["Enter"]}
	chars['\r'] = charKey{def: usKeys["Enter"]}
	chars['\t'] = charKey{def: usKeys["Tab"]}
	return chars
}

// chord is a parsed key chord such as Control+Shift+K.
type chord struct {
	modifiers int64
	// held are the modifier keys, in the order they go down.
	held []keyDef
	key  keyDef
	// commands are macOS editing commands that Chromium needs with the key:
	// on macOS, it maps a shortcut such as Meta+A to an editing command only
	// for a real keyboard, not for a dispatched key event.
	commands []string
}

// parseChord reads "Enter", "Control+Shift+K", or "Mod+A". Mod means Meta on
// macOS (goos "darwin") and Control elsewhere. Modifier names are
// case-insensitive; Ctrl, Cmd, Command, and Option are aliases.
func parseChord(text, goos string) (chord, error) {
	if strings.TrimSpace(text) == "" {
		return chord{}, &ArgumentError{Message: "the keys to press are empty"}
	}
	parts := strings.Split(text, "+")
	switch {
	case text == "+":
		parts = []string{"+"}
	case strings.HasSuffix(text, "++"):
		// "Control++" presses Control and "+".
		parts = append(parts[:len(parts)-2], "+")
	}
	var c chord
	for i, part := range parts {
		last := i == len(parts)-1
		if part == "" {
			return chord{}, &ArgumentError{Message: fmt.Sprintf("%q has an empty key", text)}
		}
		if mod, def, ok := modifierOf(part, goos); ok {
			if c.modifiers&mod != 0 {
				return chord{}, &ArgumentError{Message: fmt.Sprintf("%q repeats the modifier %s", text, part)}
			}
			c.modifiers |= mod
			if !last {
				c.held = append(c.held, def)
				continue
			}
			// A modifier alone, such as "Shift".
			c.modifiers &^= mod
			c.key = def
			break
		}
		if !last {
			return chord{}, &ArgumentError{Message: fmt.Sprintf("%q is not a modifier in %q; use Control, Shift, Alt, Meta, or Mod before the key", part, text)}
		}
		def, ok := usKeys[part]
		if !ok {
			return chord{}, &ArgumentError{Message: fmt.Sprintf("%q is not a key name; use a character or a name such as Enter, Tab, Escape, ArrowDown, or F5", part)}
		}
		if c.modifiers&modifierShift != 0 && def.shifted != "" {
			def = usKeys[def.shifted]
		}
		c.key = def
	}
	if goos == "darwin" {
		c.commands = macEditingCommands[commandKey(c.modifiers, c.key.code)]
	}
	return c, nil
}

func modifierOf(name, goos string) (int64, keyDef, bool) {
	switch strings.ToLower(name) {
	case "control", "ctrl":
		return modifierCtrl, usKeys["Control"], true
	case "shift":
		return modifierShift, usKeys["Shift"], true
	case "alt", "option":
		return modifierAlt, usKeys["Alt"], true
	case "meta", "cmd", "command":
		return modifierMeta, usKeys["Meta"], true
	case "mod":
		if goos == "darwin" {
			return modifierMeta, usKeys["Meta"], true
		}
		return modifierCtrl, usKeys["Control"], true
	}
	return 0, keyDef{}, false
}

func commandKey(modifiers int64, code string) string {
	var b strings.Builder
	for _, m := range []struct {
		bit  int64
		name string
	}{{modifierShift, "Shift+"}, {modifierCtrl, "Control+"}, {modifierAlt, "Alt+"}, {modifierMeta, "Meta+"}} {
		if modifiers&m.bit != 0 {
			b.WriteString(m.name)
		}
	}
	b.WriteString(code)
	return b.String()
}

// macEditingCommands are the editing commands of common macOS shortcuts,
// keyed by the modifiers and the physical key, after Playwright's table.
var macEditingCommands = map[string][]string{
	"Backspace":            {"deleteBackward"},
	"Delete":               {"deleteForward"},
	"Enter":                {"insertNewline"},
	"Tab":                  {"insertTab"},
	"Shift+Tab":            {"insertBacktab"},
	"ArrowLeft":            {"moveLeft"},
	"ArrowRight":           {"moveRight"},
	"ArrowUp":              {"moveUp"},
	"ArrowDown":            {"moveDown"},
	"Shift+ArrowLeft":      {"moveLeftAndModifySelection"},
	"Shift+ArrowRight":     {"moveRightAndModifySelection"},
	"Shift+ArrowUp":        {"moveUpAndModifySelection"},
	"Shift+ArrowDown":      {"moveDownAndModifySelection"},
	"Meta+ArrowLeft":       {"moveToBeginningOfLine"},
	"Meta+ArrowRight":      {"moveToEndOfLine"},
	"Meta+ArrowUp":         {"moveToBeginningOfDocument"},
	"Meta+ArrowDown":       {"moveToEndOfDocument"},
	"Alt+ArrowLeft":        {"moveWordLeft"},
	"Alt+ArrowRight":       {"moveWordRight"},
	"Alt+Backspace":        {"deleteWordBackward"},
	"Meta+Backspace":       {"deleteToBeginningOfLine"},
	"Home":                 {"scrollToBeginningOfDocument"},
	"End":                  {"scrollToEndOfDocument"},
	"PageUp":               {"scrollPageUp"},
	"PageDown":             {"scrollPageDown"},
	"Meta+KeyA":            {"selectAll"},
	"Meta+KeyC":            {"copy"},
	"Meta+KeyX":            {"cut"},
	"Meta+KeyV":            {"paste"},
	"Meta+KeyZ":            {"undo"},
	"Shift+Meta+KeyZ":      {"redo"},
	"Control+KeyA":         {"moveToBeginningOfParagraph"},
	"Control+KeyE":         {"moveToEndOfParagraph"},
	"Control+KeyK":         {"deleteToEndOfParagraph"},
	"Shift+Meta+ArrowUp":   {"moveToBeginningOfDocumentAndModifySelection"},
	"Shift+Meta+ArrowDown": {"moveToEndOfDocumentAndModifySelection"},
}

// keyEvents are the events of one press of a chord: the modifiers go down,
// the key goes down and up, and the modifiers go up in reverse order.
func (c chord) keyEvents() []*input.DispatchKeyEventParams {
	var events []*input.DispatchKeyEventParams
	var modifiers int64
	for _, held := range c.held {
		modifiers |= modifierBit(held.key)
		events = append(events, keyEvent(input.DispatchKeyEventTypeRawKeyDown, held, modifiers, false, nil))
	}
	// A shortcut types nothing: Chromium ignores the text of a key with
	// Control, Alt, or Meta held.
	typing := c.modifiers&(modifierCtrl|modifierAlt|modifierMeta) == 0
	events = append(events, keyEvent(input.DispatchKeyEventTypeKeyDown, c.key, c.modifiers|modifierBit(c.key.key), typing, c.commands))
	events = append(events, keyEvent(input.DispatchKeyEventTypeKeyUp, c.key, c.modifiers, false, nil))
	for i := len(c.held) - 1; i >= 0; i-- {
		modifiers &^= modifierBit(c.held[i].key)
		events = append(events, keyEvent(input.DispatchKeyEventTypeKeyUp, c.held[i], modifiers, false, nil))
	}
	return events
}

func modifierBit(key string) int64 {
	switch key {
	case "Alt":
		return modifierAlt
	case "Control":
		return modifierCtrl
	case "Meta":
		return modifierMeta
	case "Shift":
		return modifierShift
	}
	return 0
}

// keyEvent builds one key event. A key down that types text is a keyDown
// with its text; one that types nothing is a rawKeyDown, as Puppeteer sends.
func keyEvent(kind input.DispatchKeyEventType, def keyDef, modifiers int64, typing bool, commands []string) *input.DispatchKeyEventParams {
	event := &input.DispatchKeyEventParams{
		Type:                  kind,
		Modifiers:             modifiers,
		Key:                   def.key,
		Code:                  def.code,
		WindowsVirtualKeyCode: def.keyCode,
		Location:              def.location,
		Commands:              commands,
	}
	if kind == input.DispatchKeyEventTypeKeyDown {
		if typing && def.text != "" {
			event.Text = def.text
			event.UnmodifiedText = def.text
		} else {
			event.Type = input.DispatchKeyEventTypeRawKeyDown
		}
	}
	return event
}

// typeEvents are the events that type one character: its key with Shift as
// needed, or nil for a character outside the layout, which the caller
// inserts with Input.insertText.
func typeEvents(r rune) []*input.DispatchKeyEventParams {
	ck, ok := charKeys[r]
	if !ok {
		return nil
	}
	c := chord{key: ck.def}
	if ck.shift {
		c.modifiers = modifierShift
		c.held = []keyDef{usKeys["Shift"]}
	}
	return c.keyEvents()
}
