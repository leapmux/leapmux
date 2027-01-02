package computeraction

import (
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestEachActionHasItsWord(t *testing.T) {
	t.Parallel()

	const left = leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_LEFT
	words := map[string]*leapmuxv1.ComputerAction{
		"move":            Input(Move(At(1, 2))),
		"mouse_down":      Input(MouseDown(At(1, 2), left)),
		"mouse_up":        Input(MouseUp(At(1, 2), left)),
		"scroll":          Input(Scroll(nil, 0, 40)),
		"press":           Input(Press("Enter")),
		"key_down":        Input(KeyDown("a")),
		"key_up":          Input(KeyUp("a")),
		"type":            Input(Type("")),
		"click":           Click(Ref("e1"), left, 1),
		"dblclick":        Click(InShot("s1", 1, 2), left, 2),
		"triple_click":    Click(Normalized(500, 500), left, 3),
		"drag":            Drag(At(1, 2), At(3, 4), left),
		"fill":            Fill(Ref("e1"), ""),
		"clipboard_write": ClipboardWrite(""),
		"menu":            Menu("File", "Save"),
		"app_open":        AppOpen("TextEdit"),
		"app_focus":       AppFocus("TextEdit"),
		"app_quit":        AppQuit("TextEdit"),
		"app_run":         AppRun("xterm"),
		"window_focus":    WindowFocus("7"),
		"window_move":     WindowMove("7", 0, 0),
		"window_resize":   WindowResize("7", 640, 480),
		"window_close":    WindowClose("7"),
	}
	for word, action := range words {
		assert.Equal(t, word, Verb(action))
	}

	// Each field of both messages is in the list, so a new action cannot miss its function.
	actions := (&leapmuxv1.ComputerAction{}).ProtoReflect().Descriptor().Oneofs().ByName("action").Fields()
	inputs := (&leapmuxv1.ComputerInput{}).ProtoReflect().Descriptor().Oneofs().ByName("event").Fields()
	for i := range actions.Len() {
		if name := string(actions.Get(i).Name()); name != "input" {
			assert.Contains(t, words, name)
		}
	}
	for i := range inputs.Len() {
		assert.Contains(t, words, string(inputs.Get(i).Name()))
	}
}

func TestAnUnknownActionHasNoWord(t *testing.T) {
	t.Parallel()

	assert.Empty(t, Verb(nil))
	assert.Empty(t, Verb(&leapmuxv1.ComputerAction{ExpectApp: "TextEdit"}))
	assert.Empty(t, Verb(Input(nil)))
	assert.Empty(t, Verb(Input(&leapmuxv1.ComputerInput{})))
	assert.Equal(t, "click", Verb(Click(nil, 0, 0)))
}
