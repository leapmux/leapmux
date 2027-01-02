package computer

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

// textField is one string of an action, with the fields that lead to it.
type textField struct {
	path []protoreflect.FieldDescriptor
	// index is the position in a list, or -1.
	index int
}

func (f textField) String() string {
	var names []string
	for _, field := range f.path {
		names = append(names, string(field.Name()))
	}
	if f.index >= 0 {
		names = append(names, fmt.Sprint(f.index))
	}
	return strings.Join(names, ".")
}

// textFieldsOf finds each string of a message, also of a message that a later version adds.
func textFieldsOf(message protoreflect.MessageDescriptor, above []protoreflect.FieldDescriptor) []textField {
	var found []textField
	for i := range message.Fields().Len() {
		field := message.Fields().Get(i)
		path := slices.Concat(above, []protoreflect.FieldDescriptor{field})
		switch {
		case field.Kind() == protoreflect.MessageKind:
			found = append(found, textFieldsOf(field.Message(), path)...)
		case field.Kind() == protoreflect.StringKind && field.IsList():
			found = append(found, textField{path, 0}, textField{path, 1})
		case field.Kind() == protoreflect.StringKind:
			found = append(found, textField{path, -1})
		}
	}
	return found
}

// actionWith is an action whose only text is in this field.
func (f textField) actionWith(text string) *leapmuxv1.ComputerAction {
	action := &leapmuxv1.ComputerAction{}
	message := action.ProtoReflect()
	last := len(f.path) - 1
	for _, field := range f.path[:last] {
		message = message.Mutable(field).Message()
	}
	if f.index < 0 {
		message.Set(f.path[last], protoreflect.ValueOfString(text))
		return action
	}
	list := message.Mutable(f.path[last]).List()
	for range f.index {
		list.Append(protoreflect.ValueOfString("first"))
	}
	list.Append(protoreflect.ValueOfString(text))
	return action
}

// The compiler does not report a field that the summary of an action forgets, so this test
// walks each one.
func TestNoActionShowsItsText(t *testing.T) {
	t.Parallel()
	// Each of these texts selects something and is no content of the user.
	shown := map[string]bool{
		"input.mouse_down.target.ref_id": true, "input.mouse_up.target.ref_id": true, "input.move.ref_id": true, "input.scroll.target.ref_id": true,
		"click.target.ref_id": true, "drag.from.ref_id": true,
		"input.mouse_down.target.line_part.ref_id": true, "input.mouse_up.target.line_part.ref_id": true, "input.move.line_part.ref_id": true,
		"input.scroll.target.line_part.ref_id": true, "click.target.line_part.ref_id": true, "drag.from.line_part.ref_id": true,
		"app_open": true, "app_focus": true, "app_quit": true, "app_run.args.0": true,
		"window_focus": true, "window_move.window_id": true, "window_resize.window_id": true, "window_close": true,
	}
	m, _, generation := setUpRecording(t, ManagerConfig{Queries: openTestQueries(t)})
	_, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err)
	// The first part is the directory when the text is the path of a program.
	const directory, last = "DIRECTORY-%02d/", "TEXT-%02d;"
	fields := textFieldsOf((&leapmuxv1.ComputerAction{}).ProtoReflect().Descriptor(), nil)
	require.Greater(t, len(fields), 30)
	for i, field := range fields {
		_, err := act(t, m, actorAgent, "agent", generation, field.actionWith(fmt.Sprintf(directory+last, i, i)))
		require.NoError(t, err)
	}

	entries, err := m.ListAuditLog(t.Context(), 500, 0, nil)
	require.NoError(t, err)
	var log, timeline strings.Builder
	actions := 0
	for _, entry := range entries {
		fmt.Fprintln(&log, entry.GetSurfaceApp(), entry.GetDetail())
		if entry.GetEventKind() == leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION {
			actions++
		}
	}
	assert.Equal(t, len(fields), actions)
	events := timelineOf(t, m)
	require.Len(t, events, len(fields))
	for _, event := range events {
		fmt.Fprintln(&timeline, event.GetLabel(), event.GetDetail())
	}
	for i, field := range fields {
		text := fmt.Sprintf(last, i)
		for name, where := range map[string]string{"the audit log": log.String(), "the timeline": timeline.String()} {
			assert.Equal(t, shown[field.String()], strings.Contains(where, text), "%s in %s", field, name)
			if field.String() == "app_run.args.0" {
				assert.NotContains(t, where, fmt.Sprintf(directory, i), "only the name of the program")
			}
		}
		delete(shown, field.String())
	}
	assert.Empty(t, shown, "each field of the list exists")
}

func TestEachActionThatEntersTextIsMarkedAsRedacted(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		action *leapmuxv1.ComputerAction
		want   string
	}{
		"a text":                   {testType("secret"), "type [redacted]"},
		"an empty text":            {testType(""), "type [redacted]"},
		"a fill":                   {computeraction.Fill(computeraction.Ref("e2"), "secret"), "fill [redacted]"},
		"the clipboard":            {computeraction.ClipboardWrite("secret"), "clipboard_write [redacted]"},
		"a key that enters text":   {testPress("s"), "press [redacted]"},
		"an action without a kind": {&leapmuxv1.ComputerAction{}, "[redacted]"},
		"an input without a kind":  {computeraction.Input(nil), "[redacted]"},
	} {
		summary := summarizeAction(tc.action)
		assert.Equal(t, tc.want, summary.String(), name)
		assert.True(t, summary.redacted, name)
	}
	for want, action := range map[string]*leapmuxv1.ComputerAction{
		"menu":              computeraction.Menu("File", "Recent", "diary.txt"),
		"program=xterm":     computeraction.AppRun("/home/me/bin/xterm", "-e", "secret"),
		`program=tool.exe`:  computeraction.AppRun(`C:\Users\me\tool.exe`),
		"scroll":            computeraction.Input(computeraction.Scroll(nil, 0, 40)),
		"scroll (0,0)":      computeraction.Input(computeraction.Scroll(computeraction.At(0, 0), 0, 40)),
		"click (3,4)":       computeraction.Click(computeraction.InShot("shot", 3, 4), leftButton, 1),
		"dblclick (5,6)":    computeraction.Click(computeraction.Normalized(5, 6), leftButton, 2),
		"drag ref=e1":       computeraction.Drag(computeraction.Ref("e1"), computeraction.At(3, 4), leftButton),
		"click ref=e12":     computeraction.Click(computeraction.LinePart("e12", "Save As"), leftButton, 1),
		"app_open app=Mail": computeraction.AppOpen("Mail"),
		"press key=Ctrl+S":  testPress("s", ctrl),
	} {
		summary := summarizeAction(action)
		assert.Equal(t, want, strings.TrimPrefix(summary.String(), "app_run "))
		assert.False(t, summary.redacted, want)
	}
}
