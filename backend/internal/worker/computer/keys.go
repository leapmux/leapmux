package computer

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// keyNames holds the keys that enter no text, by each name that the companion accepts
// for them. "Space" is not here, because it enters a character.
var keyNames = map[string]string{
	"enter": "Enter", "return": "Enter",
	"tab":    "Tab",
	"escape": "Escape", "esc": "Escape",
	"backspace": "Backspace", "delete": "Delete", "del": "Delete", "insert": "Insert",
	"home": "Home", "end": "End",
	"pageup": "PageUp", "page_up": "PageUp", "pagedown": "PageDown", "page_down": "PageDown",
	"arrowup": "ArrowUp", "up": "ArrowUp",
	"arrowdown": "ArrowDown", "down": "ArrowDown",
	"arrowleft": "ArrowLeft", "left": "ArrowLeft",
	"arrowright": "ArrowRight", "right": "ArrowRight",
	"capslock": "CapsLock", "numlock": "NumLock", "scrolllock": "ScrollLock",
	"printscreen": "PrintScreen", "pause": "Pause", "contextmenu": "ContextMenu", "menu": "ContextMenu", "help": "Help",
}

// modifierKeys holds the modifiers in the order of a label, with each name that the
// companion accepts for the key itself.
var modifierKeys = []struct {
	label    string
	modifier leapmuxv1.ComputerModifier
	names    []string
}{
	{"Ctrl", leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_CONTROL, []string{"ctrl", "control", "control_l", "control_r"}},
	{"Alt", leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_ALT, []string{"alt", "option", "opt", "alt_l", "alt_r"}},
	{"Shift", leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_SHIFT, []string{"shift", "shift_l", "shift_r"}},
	{"Meta", leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_META, []string{"meta", "super", "command", "cmd", "win", "super_l", "super_r"}},
}

// modifierLabel is the label of a key that is a modifier itself, or "".
func modifierLabel(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, modifier := range modifierKeys {
		if slices.Contains(modifier.names, name) {
			return modifier.label
		}
	}
	return ""
}

const lastFunctionKey = 24

func keyName(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	if name := keyNames[key]; name != "" {
		return name
	}
	if digits, ok := strings.CutPrefix(key, "f"); ok {
		if number, err := strconv.Atoi(digits); err == nil && number >= 1 && number <= lastFunctionKey {
			return "F" + strconv.Itoa(number)
		}
	}
	return modifierLabel(key)
}

// keyLabel returns the name of a key that enters no text, or a chord with Ctrl, Alt or
// Meta. It returns "" for each other key. The Worker does not know which field has the
// focus, so a character can belong to a password, also with Shift.
func keyLabel(input *leapmuxv1.ComputerKeyInput) string {
	key := input.GetKey()
	if key == "" {
		return ""
	}
	held := map[leapmuxv1.ComputerModifier]bool{}
	for _, modifier := range input.GetModifiers() {
		held[modifier] = true
	}
	name := keyName(key)
	if name == "" {
		character, size := utf8.DecodeRuneInString(key)
		isChord := held[leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_CONTROL] ||
			held[leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_ALT] || held[leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_META]
		if !isChord || size != len(key) || !unicode.IsGraphic(character) {
			return ""
		}
		name = strings.ToUpper(key)
	}
	var label strings.Builder
	for _, modifier := range modifierKeys {
		if held[modifier.modifier] && modifier.label != name {
			label.WriteString(modifier.label + "+")
		}
	}
	return label.String() + name
}
