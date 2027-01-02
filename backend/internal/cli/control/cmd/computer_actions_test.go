package cmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/computeraction"
)

const (
	leftButton   = leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_LEFT
	middleButton = leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_MIDDLE
)

func TestEachComputerCommandSendsItsActionAndPrintsItsWord(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, tc := range []struct {
		word string
		args []string
		want *leapmuxv1.ComputerAction
	}{
		{"click", []string{"click", "e1"}, computeraction.Click(computeraction.Ref("e1"), leftButton, 1)},
		{"click", []string{"click", "1,2", "--button", "middle", "--modifiers", "cmd+shift,meta"}, computeraction.Click(computeraction.At(1, 2), middleButton, 1, computerMeta, computerShift)},
		{"dblclick", []string{"dblclick", "@e1"}, computeraction.Click(computeraction.Ref("e1"), leftButton, 2)},
		// hover and move send the same event. The output keeps the word of the command.
		{"hover", []string{"hover", "e1"}, computeraction.Input(computeraction.Move(computeraction.Ref("e1")))},
		{"move", []string{"move", "3,4"}, computeraction.Input(computeraction.Move(computeraction.At(3, 4)))},
		{"drag", []string{"drag", "1,2", "3,4"}, computeraction.Drag(computeraction.At(1, 2), computeraction.At(3, 4), leftButton)},
		{"scroll", []string{"scroll", "0,120"}, computeraction.Input(computeraction.Scroll(nil, 0, 120))},
		{"scroll", []string{"scroll", "40,0", "--at", "e5"}, computeraction.Input(computeraction.Scroll(computeraction.Ref("e5"), 40, 0))},
		{"press", []string{"press", "s", "--modifiers", "meta"}, computeraction.Input(computeraction.Press("s", computerMeta))},
		{"type", []string{"type", "hello"}, computeraction.Input(computeraction.Type("hello"))},
		// An empty text is an action too: it empties a field.
		{"type", []string{"type", ""}, computeraction.Input(computeraction.Type(""))},
		{"fill", []string{"fill", "e2", "hello"}, computeraction.Fill(computeraction.Ref("e2"), "hello")},
		{"fill", []string{"fill", "e2", ""}, computeraction.Fill(computeraction.Ref("e2"), "")},
		{"clipboard_write", []string{"clipboard", "write", "copied"}, computeraction.ClipboardWrite("copied")},
		{"clipboard_write", []string{"clipboard", "write", ""}, computeraction.ClipboardWrite("")},
		{"menu", []string{"menu", "File > Save As"}, computeraction.Menu("File", "Save As")},
		{"app_open", []string{"app", "open", "TextEdit"}, computeraction.AppOpen("TextEdit")},
		{"app_focus", []string{"app", "focus", "TextEdit"}, computeraction.AppFocus("TextEdit")},
		{"app_quit", []string{"app", "quit", "TextEdit"}, computeraction.AppQuit("TextEdit")},
		{"window_focus", []string{"window", "focus", "w1"}, computeraction.WindowFocus("w1")},
		{"window_move", []string{"window", "move", "w1", "5,6"}, computeraction.WindowMove("w1", 5, 6)},
		{"window_resize", []string{"window", "resize", "w1", "640x480"}, computeraction.WindowResize("w1", 640, 480)},
		{"window_close", []string{"window", "close", "w1"}, computeraction.WindowClose("w1")},
	} {
		args := append([]string{"computer"}, tc.args...)
		result := runControl(t, append(args, "--expect-app", "Example", "--expect-window", "Main")...).Data(t)
		assert.Equal(t, tc.word, result["action"], "%v", tc.args)
		tc.want.ExpectApp, tc.want.ExpectWindow = "Example", "Main"
		actions := w.actions(t)
		requireProtoEqual(t, tc.want, actions[len(actions)-1])
	}
}

func TestComputerAppRunSendsTheProgramWithItsArguments(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	// A flag after the two dashes belongs to the program.
	command := []string{"env", "GNOME_ACCESSIBILITY=1", "--", "firefox", "--tab", "a b"}
	args := append([]string{"computer", "app", "run", "--json", "--expect-app", "Example", "--"}, command...)
	assert.Equal(t, "app_run", runControlIn(t, "", args...).Data(t)["action"])
	want := computeraction.AppRun(command...)
	want.ExpectApp = "Example"
	requireProtoEqual(t, want, w.actions(t)[0])

	script := "app run -- xterm -e 'echo one two'\n"
	require.Equal(t, cli.ExitOK, runControlIn(t, script, "computer", "run").Code)
	requireProtoEqual(t, computeraction.AppRun("xterm", "-e", "echo one two"), w.actions(t)[1])

	for _, invalid := range [][]string{{}, {"--"}, {"xterm"}, {"--", ""}} {
		runControlIn(t, "", append([]string{"computer", "app", "run", "--json"}, invalid...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, w.actions(t), 2)
}

// An action holds one key, so the command splits a chord.
func TestComputerPressSplitsAChord(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	control := []leapmuxv1.ComputerModifier{computerControl}
	for _, tc := range []struct {
		args      []string
		key       string
		modifiers []leapmuxv1.ComputerModifier
	}{
		{[]string{"Enter"}, "Enter", nil},
		{[]string{"  s "}, "s", nil},
		{[]string{"Ctrl+S"}, "S", control},
		{[]string{"ctrl++"}, "+", control},
		{[]string{"Ctrl+ "}, " ", control},
		{[]string{"Ctrl+ p "}, "p", control},
		{[]string{"+"}, "+", nil},
		{[]string{" "}, " ", nil},
		{[]string{"Ctrl+Shift+p", "--modifiers", "control,alt"}, "p", []leapmuxv1.ComputerModifier{computerControl, computerShift, computerAlt}},
		{[]string{"Super_L+Option+F5"}, "F5", []leapmuxv1.ComputerModifier{computerMeta, computerAlt}},
	} {
		runControl(t, append([]string{"computer", "press"}, tc.args...)...).Data(t)
		actions := w.actions(t)
		requireProtoEqual(t, computeraction.Input(computeraction.Press(tc.key, tc.modifiers...)), actions[len(actions)-1])
	}
	count := len(w.actions(t))
	for _, invalid := range []string{"ctrl+", "ctrl+  ", "++", "", "  ", "Hyper+c", "a\x07"} {
		runControl(t, "computer", "press", invalid).requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, w.actions(t), count)
}

func TestComputerRecordTurnsTheRecordingOnAndOff(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	requests := func() []*leapmuxv1.SetComputerRecordingRequest {
		var out []*leapmuxv1.SetComputerRecordingRequest
		for _, call := range w.recorded(leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure) {
			out = append(out, decodeCall(t, call, &leapmuxv1.SetComputerRecordingRequest{}).(*leapmuxv1.SetComputerRecordingRequest))
		}
		return out
	}
	for i, verb := range []string{"start", "stop"} {
		out := runControl(t, "computer", "record", verb)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.Equal(t, `{"data":{"tab_id":"`+testComputerTabID+`","action":"record_`+verb+`","session_generation":7,"effects":[{"status":"confirmed"}]}}`+"\n", out.Stdout)
		requireProtoEqual(t, &leapmuxv1.SetComputerRecordingRequest{TabId: testComputerTabID, SessionGeneration: 7, Active: verb == "start"}, requests()[i])

		// A recording acts on no window, so it has no expected one.
		runControl(t, "computer", "record", verb, "--expect-app", "Example").requireFailure(t, cli.CodeUsage)
		runControl(t, "computer", "record", verb, "--expect-window", "Main").requireFailure(t, cli.CodeUsage)
	}
	runControl(t, "computer", "record", "start", "--generation", "9").Data(t)
	assert.EqualValues(t, 9, requests()[2].GetSessionGeneration())

	// A script can still state an expectation for its other lines.
	out := runControlIn(t, "record start\nclick e1\n", "computer", "run", "--expect-app", "Example")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Len(t, requests(), 4)
	assert.Equal(t, "Example", w.actions(t)[0].GetExpectApp())
}

func TestComputerHandoffSendsTheRequestToTheUser(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	result := runControl(t, "computer", "handoff", " Enter the code from your phone ").Data(t)
	assert.Equal(t, map[string]any{"tab_id": testComputerTabID, "session_generation": 7.0, "reason": "Enter the code from your phone"}, result)
	calls := w.recorded(leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure)
	require.Len(t, calls, 1)
	requireProtoEqual(t, &leapmuxv1.HandOffComputerRequest{TabId: testComputerTabID, SessionGeneration: 7, Reason: "Enter the code from your phone"},
		decodeCall(t, calls[0], &leapmuxv1.HandOffComputerRequest{}))
	assert.Empty(t, w.actions(t))
}

func TestComputerAuditShowsOneTabOrEveryTab(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.ListComputerAuditLogResponse{Entries: []*leapmuxv1.ComputerAuditEntry{
			{Seq: 9, TabId: testComputerTabID, ActorKind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT, EventKind: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION, Detail: "click e1", SessionGeneration: 7},
			{Seq: 8, ActorKind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_LOCAL, EventKind: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_PAUSE, Detail: "paused"},
		}}, nil
	})
	tab := testComputerTabID
	for _, tc := range []struct {
		args []string
		want *leapmuxv1.ListComputerAuditLogRequest
	}{
		// No tab is the default, also in a tab that has a Computer tab.
		{nil, &leapmuxv1.ListComputerAuditLogRequest{Limit: 50}},
		{[]string{"--tab", "id:" + tab, "--limit", "5", "--before-seq", "10"}, &leapmuxv1.ListComputerAuditLogRequest{Limit: 5, BeforeSeq: 10, TabId: &tab}},
	} {
		entries := runControl(t, append([]string{"computer", "audit"}, tc.args...)...).Data(t)["entries"].([]any)
		require.Len(t, entries, 2)
		assert.Equal(t, tab, entries[0].(map[string]any)["tab_id"])
		assert.NotContains(t, entries[1].(map[string]any), "tab_id", "a change of the policy concerns no tab")
		assert.Equal(t, "pause", entries[1].(map[string]any)["event_kind"])
		calls := w.recorded(leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure)
		requireProtoEqual(t, tc.want, decodeCall(t, calls[len(calls)-1], &leapmuxv1.ListComputerAuditLogRequest{}))
	}
	runControl(t, "computer", "audit", "--tab", " ").requireFailure(t, cli.CodeUsage)
	runControl(t, "computer", "audit", "--tab", "agent-1").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "#9  action  actor=agent  gen=7  tab="+cli.ShortID(tab)+"  click e1\n#8  pause  actor=local  gen=0  paused\n", runControlText(t, "computer", "audit").Stdout)
}

func TestComputerPicksAndLogAreNoCommands(t *testing.T) {
	startComputerIPC(t, newFakeComputerWorker())
	for _, name := range []string{"picks", "log"} {
		runControl(t, "computer", name).requireFailure(t, cli.CodeUsage)
	}
}

// Chromium shows its elements only after another start. The agent must learn that, and not
// only that nothing matches.
func TestComputerElementsComeWithTheNoticeOfTheCompanion(t *testing.T) {
	const notice = "Google Chrome shows no elements. Start it with `leapmux computer app open`."
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, elements := range [][]*leapmuxv1.ComputerElement{nil, {testRunButton()}} {
		list := &leapmuxv1.ComputerSnapshot{Elements: elements, Notice: notice}
		for _, tc := range []struct {
			args  []string
			reply *leapmuxv1.InspectComputerResponse
		}{
			{[]string{"snapshot"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Snapshot{Snapshot: list}}},
			{[]string{"find", "Run"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Find{Find: list}}},
		} {
			w.answerInspect(tc.reply)
			args := append([]string{"computer"}, tc.args...)
			assert.Equal(t, notice, runControl(t, args...).Data(t)["notice"])
			lines := runControlText(t, args...).lines()
			assert.Equal(t, "note: "+notice, lines[len(lines)-1])
			assert.Equal(t, len(elements) > 0, slices.ContainsFunc(lines, func(line string) bool {
				return line != notice && line != lines[0] && !strings.HasPrefix(line, "No matching elements.") && line != lines[len(lines)-1]
			}))
		}
	}
	list := &leapmuxv1.ComputerSnapshot{Text: "- [e1] AXButton \"Run Tests\"", Notice: notice}
	w.answerInspect(&leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Snapshot{Snapshot: list}})
	assert.Equal(t, []string{list.GetText(), "note: " + notice}, runControlText(t, "computer", "snapshot").lines()[1:])
}

func TestComputerOCRPrintsTheConfidenceOfTheEngine(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.answerInspect(&leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Ocr{Ocr: &leapmuxv1.ComputerRecognizedText{Blocks: []*leapmuxv1.ComputerTextBlock{
		{RefId: "e1", Text: "Save", Confidence: new(float32(0.95)), Bounds: &leapmuxv1.ComputerRect{X: 1.5, Y: 2, Width: 3, Height: 4}},
		{RefId: "e2", Text: "Open"},
	}, Truncated: true}}})
	assert.Contains(t, runControl(t, "computer", "ocr").Stdout,
		`"blocks":[{"ref_id":"e1","text":"Save","confidence":0.95,"x":1.5,"y":2,"width":3,"height":4},{"ref_id":"e2","text":"Open","confidence":0,"x":0,"y":0,"width":0,"height":0}],"truncated":true`)
}

// An action can succeed while the companion cannot prove its result.
func TestAComputerActionShowsWhatTheCompanionCouldNotConfirm(t *testing.T) {
	const message = "The application uses an input method. Read the field to see whether the text is complete."
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, func(payload []byte) (proto.Message, error) {
		var req leapmuxv1.ActOnComputerRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		effect := &leapmuxv1.ComputerActionEffect{Status: leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED}
		if computeraction.Verb(req.GetActions()[0]) == "type" {
			effect = &leapmuxv1.ComputerActionEffect{Status: leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_UNVERIFIED, ErrorMessage: message}
		}
		return &leapmuxv1.ActOnComputerResponse{SessionGeneration: 7, Effects: []*leapmuxv1.ComputerActionEffect{effect}}, nil
	})
	header := "[computer " + cli.ShortID(testComputerTabID) + " gen=7] "

	out := runControl(t, "computer", "type", "hello")
	assert.Equal(t, cli.ExitOK, out.Code, "the action did not fail")
	assert.Contains(t, out.Stdout, `"effects":[{"status":"unverified","error_message":"`+message+`"}]`)
	assert.Equal(t, header+"type (unverified)\nnote: "+message+"\n", runControlText(t, "computer", "type", "hello").Stdout)
	assert.NotContains(t, runControl(t, "computer", "click", "e1").Stdout, "error_message")

	// Each line of a script prints its own result, and the script continues.
	script := "click e1\ntype hello\npress Enter\n"
	batch := runControlIn(t, script, "computer", "run")
	assert.Equal(t, cli.ExitOK, batch.Code, batch.Stderr)
	assert.Equal(t, header+"click (confirmed)\n"+header+"type (unverified)\nnote: "+message+"\n"+header+"press (confirmed)\n", batch.Stdout)
	lines := runControlIn(t, script, "computer", "run", "--json").lines()
	require.Len(t, lines, 3)
	assert.Contains(t, lines[1], message)
	assert.NotContains(t, lines[0]+lines[2], "error_message")
}

func TestComputerFastTimeoutAndBatch(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.WaitForComputerResponse{SessionGeneration: 7, FocusedWindow: &leapmuxv1.ComputerWindow{AppName: "Notepad", Title: "Confirm Save As"}}, nil
	})
	failure := runControl(t, "computer", "wait", "--window", "Receipt").requireFailure(t, cli.CodeTimeout)
	assert.Contains(t, strings.Join(failure.Hints, " "), "Confirm Save As")
	script := `fill e2 "C:\\Work\\Receipt.txt"
click e3
wait --window Receipt`
	result := runControlIn(t, script, "computer", "run", "--expect-app", "Notepad")
	require.Equal(t, 6, result.Code)
	actions := w.actions(t)
	require.Len(t, actions, 2)
	assert.Equal(t, `C:\Work\Receipt.txt`, actions[0].GetFill().GetText())
	assert.Equal(t, "Notepad", actions[1].GetExpectApp())
}

func TestComputerFastSelectAtExecution(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	script := "click --name Run --role button\nhover --name Run\nfill --name Run value\ndblclick --name Run\nscroll 0,120 --name Run\ndrag --from-name Run --to-name Run\ndrag e2 --to-name Run\ndrag --from-name Run -20,36\nread --name Run\n"
	result := runControlIn(t, script, "computer", "run")
	require.Equal(t, cli.ExitOK, result.Code, result.Stderr)
	actions := w.actions(t)
	require.Len(t, actions, 8)
	assert.Equal(t, "e1", actions[0].GetClick().GetTarget().GetRefId())
	assert.Equal(t, "value", actions[2].GetFill().GetText())
	assert.Equal(t, "e1", actions[4].GetInput().GetScroll().GetTarget().GetRefId())
	assert.Equal(t, "e2", actions[6].GetDrag().GetFrom().GetRefId())
	assert.Equal(t, -20., actions[7].GetDrag().GetTo().GetDesktop().GetX())
	for _, bad := range []string{"click --name Run e2", "fill --role button text", "drag e1", "hover --name ''", "scroll 1,2 --at e5 --name Run"} {
		result := runControlIn(t, "click e1\n"+bad+"\n", "computer", "run")
		assert.Equal(t, 2, result.Code, bad)
	}
	assert.Len(t, w.actions(t), 8)
}

func TestComputerFastUniqueLabel(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	one, two := testRunButton(), testRunButton()
	two.RefId = "e4"
	two.Name = "Run Tests Again"
	reply := &leapmuxv1.ComputerSnapshot{Elements: []*leapmuxv1.ComputerElement{two, one}}
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, func(payload []byte) (proto.Message, error) {
		var req leapmuxv1.InspectComputerRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		if req.GetFind() == nil {
			return w.defaultAnswer(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, payload, 7)
		}
		return &leapmuxv1.InspectComputerResponse{SessionGeneration: 7, Result: &leapmuxv1.InspectComputerResponse_Find{Find: reply}}, nil
	})
	runControl(t, "computer", "click", "--name", "run tests").Data(t)
	assert.Equal(t, "e1", w.actions(t)[0].GetClick().GetTarget().GetRefId())
	failure := runControl(t, "computer", "click", "--name", "run").requireFailure(t, cli.CodeAmbiguousTarget)
	require.Len(t, failure.Candidates, 2)
	assert.Contains(t, failure.Candidates[0].Title, "Main Window")
	assert.Contains(t, failure.Candidates[0].Title, "100,80")
	reply.Truncated = true
	runControl(t, "computer", "click", "--name", "Run Tests").requireFailure(t, cli.CodeNotFound)
	assert.Len(t, w.actions(t), 1)
}

func TestComputerFastFindWait(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.WaitForComputerResponse{Matched: true, SessionGeneration: 7, Find: &leapmuxv1.ComputerSnapshot{Elements: []*leapmuxv1.ComputerElement{testRunButton()}, Truncated: true}}, nil
	})
	output := runControlText(t, "computer", "find", "Run", "--role", "button", "--wait", "5s")
	assert.Contains(t, output.Stdout, "incomplete")
	assert.Contains(t, output.Stdout, "e1")
	for _, d := range []string{"-1s", "0", "3m"} {
		runControl(t, "computer", "find", "Run", "--wait", d).requireFailure(t, cli.CodeUsage)
	}
}

func TestComputerFastRegionAndPlainText(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	result := runControlText(t, "computer", "ocr", "--plain", "--region=-20,0,10,12")
	assert.Equal(t, "Run Tests\n", result.Stdout)
	for _, bad := range []string{"", "1,2,3", "1,2,3,4,5", "1,2,0,3", "0,0,4,-1", "NaN,0,5,5", "0,0,1e9999,4"} {
		runControl(t, "computer", "ocr", "--region="+bad).requireFailure(t, cli.CodeUsage)
	}
}

func TestComputerFastReadableValue(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, tc := range []struct {
		value             string
		available, secret bool
		want              string
	}{
		{"", false, false, "value unavailable\n"}, {"", true, false, "\n"}, {"Pear", true, false, "Pear\n"}, {"private", true, true, "value unavailable\n"},
	} {
		el := testRunButton()
		el.Value, el.ValueAvailable, el.Redacted = tc.value, tc.available, tc.secret
		w.answerInspect(&leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Element{Element: el}})
		result := runControlText(t, "computer", "read", "e1", "--value")
		assert.Equal(t, tc.want, result.Stdout)
		assert.NotContains(t, runControl(t, "computer", "read", "e1", "--value").Stdout, "private")
	}
}
func TestComputerFastFocusedLaunch(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.WaitForComputerResponse{Matched: true, FocusedWindow: &leapmuxv1.ComputerWindow{AppName: "Kate", Title: "Invoice", Focused: true}}, nil
	})
	result := runControlIn(t, "app run --wait-focused -- /bin/kate file.txt\nwait --window Invoice --focused\n", "computer", "run")
	assert.Equal(t, cli.ExitOK, result.Code, result.Stderr)
	assert.Contains(t, result.Stdout, "Invoice")
	runControl(t, "computer", "wait", "--text", "Invoice", "--focused").requireFailure(t, cli.CodeUsage)
}

func TestComputerFastDiff(t *testing.T) {
	t.Parallel()
	old, changed, added := testRunButton(), testRunButton(), testRunButton()
	changed.RefId = "e8"
	added.RefId = "e9"
	added.Name = "More"
	before := &leapmuxv1.ComputerSnapshot{Elements: []*leapmuxv1.ComputerElement{old}}
	after := &leapmuxv1.ComputerSnapshot{Elements: []*leapmuxv1.ComputerElement{changed, added}}
	diff := compareComputerSnapshots(before, after)
	assert.Empty(t, diff.Changed)
	require.Len(t, diff.Appeared, 1)
	assert.Equal(t, "e9", diff.Appeared[0].RefID)
	changed.Value = "changed"
	diff = compareComputerSnapshots(after, before)
	assert.Len(t, diff.Disappeared, 1)
	assert.Len(t, diff.Changed, 1)
	changed.Redacted = true
	changed.Value = "secret"
	diff = compareComputerSnapshots(before, after)
	require.Len(t, diff.Changed, 1)
	assert.Empty(t, diff.Changed[0].Value)
}
func TestComputerFastSnapshotFlags(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	result := runControlIn(t, "snapshot -i --within e2\nfind Run --offscreen --context\nclick e1 --diff\n", "computer", "run")
	require.Equal(t, cli.ExitOK, result.Code, result.Stderr)
	calls := w.recorded(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure)
	require.Len(t, calls, 4)
	read := func(i int) *leapmuxv1.InspectComputerRequest {
		return decodeCall(t, calls[i], &leapmuxv1.InspectComputerRequest{}).(*leapmuxv1.InspectComputerRequest)
	}
	assert.Equal(t, "e2", read(0).GetSnapshot().GetWithin())
	assert.True(t, read(0).GetSnapshot().GetInteractive())
	assert.True(t, read(1).GetFind().GetOffscreen())
	assert.True(t, read(2).GetSnapshot().GetPreserveRefs())
	assert.False(t, read(3).GetSnapshot().GetPreserveRefs())
}
