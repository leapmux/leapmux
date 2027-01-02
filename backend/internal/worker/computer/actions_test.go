package computer

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

// actionEntries returns the audit entries of actions, the oldest first. It writes the
// waiting entries before, as the next tick of the Manager does.
func actionEntries(t *testing.T, m *Manager) []string {
	t.Helper()
	m.storeAudit(t.Context())
	entries, err := m.ListAuditLog(t.Context(), 100, 0, nil)
	require.NoError(t, err)
	var lines []string
	for _, entry := range slices.Backward(entries) {
		if entry.GetEventKind() == leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION {
			lines = append(lines, entry.GetActorId()+": "+entry.GetDetail())
		}
	}
	return lines
}

func TestAuditLogHoldsEachActionThatRanOrCanHaveRun(t *testing.T) {
	t.Parallel()
	click := computeraction.Click(computeraction.Ref("e4"), leftButton, 1)
	noAnswer := func(*computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) { return nil, true }
	refusal := func(*computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		return companionRefusal(codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "no such element"), true
	}
	for _, tc := range []struct {
		name   string
		answer func(*computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool)
		// arrived runs when the companion gets the action.
		arrived func(m *Manager, cancel context.CancelFunc)
		want    []string
	}{
		{name: "done", want: []string{"agent: click ref=e4"}},
		{name: "refused", answer: refusal, want: []string{"agent: click ref=e4 (refused)"}},
		{name: "the request ends before the reply", answer: noAnswer, arrived: func(_ *Manager, cancel context.CancelFunc) { cancel() },
			want: []string{"agent: click ref=e4 (outcome unknown)"}},
		{name: "the connection ends before the reply", answer: noAnswer, arrived: func(m *Manager, _ context.CancelFunc) {
			m.mu.Lock()
			companion := m.companion
			m.mu.Unlock()
			companion.close()
		}, want: []string{"agent: click ref=e4 (outcome unknown)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			grantControl(t, m, "tab", controllerAgent, "")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if !isAction(request) || tc.answer == nil {
					return nil, false
				}
				if tc.arrived != nil {
					tc.arrived(m, cancel)
				}
				return tc.answer(request)
			})
			_, err := m.Act(ctx, actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
				TabId: "tab", SessionGeneration: generation, StopOnError: true, Actions: []*leapmuxv1.ComputerAction{click, click}[:1],
			})
			assert.Equal(t, tc.answer != nil, err != nil)
			assert.Equal(t, tc.want, actionEntries(t, m))
		})
	}

	t.Run("not sent", func(t *testing.T) {
		t.Parallel()
		m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
		connectTestCompanion(t, m)
		generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
		_, err := act(t, m, actorAgent, "agent", generation, click)
		requireReason(t, err, reasonLeaseHeld)
		assert.Empty(t, actionEntries(t, m))
	})
}

func TestActionThatPausesTheDesktopIsReportedAsDone(t *testing.T) {
	t.Parallel()
	const elevation = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH
	setUp := func(t *testing.T) (*Manager, *testCompanion, uint64) {
		m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
		c := connectTestCompanion(t, m)
		generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
		grantControl(t, m, "tab", controllerAgent, "")
		c.pauseBeforeReply(isAction, elevation)
		return m, c, generation
	}
	click := testClick()

	t.Run("one action", func(t *testing.T) {
		t.Parallel()
		m, _, generation := setUp(t)
		done, err := act(t, m, actorAgent, "agent", generation, click)
		require.NoError(t, err)
		require.Len(t, done.GetEffects(), 1)
		assert.Equal(t, leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED, done.GetEffects()[0].GetStatus())
		assert.Equal(t, []string{"agent: click (1,2)"}, actionEntries(t, m))
		assert.Equal(t, elevation, m.SessionState("tab").GetBlockedReason())
		assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())
	})

	t.Run("the rest of the batch does not run", func(t *testing.T) {
		t.Parallel()
		m, c, generation := setUp(t)
		_, err := act(t, m, actorAgent, "agent", generation, click, click)
		requireReason(t, err, reasonAwaitingHandback)
		assert.Len(t, c.requestsWhere(isAction), 1)
		assert.Equal(t, []string{"agent: click (1,2)"}, actionEntries(t, m))
	})

	t.Run("the rest of a long text does not arrive", func(t *testing.T) {
		t.Parallel()
		m, c, generation := setUp(t)
		_, err := act(t, m, actorAgent, "agent", generation, testType(strings.Repeat("a", 2*maxTypedCharacters)))
		requireReason(t, err, reasonAwaitingHandback)
		require.ErrorContains(t, err, "The text stopped after 500 of 1000 characters.")
		assert.Len(t, c.requestsWhere(isAction), 1)
		assert.Equal(t, []string{"agent: type [redacted] (interrupted)"}, actionEntries(t, m))
	})
}

func TestAuditLogCountsTheInputThatRanOrCanHaveRun(t *testing.T) {
	t.Parallel()
	batch := []*leapmuxv1.ComputerInput{computeraction.Press("h"), computeraction.Press("u"), computeraction.Press("n"), computeraction.Press("t")}
	for _, tc := range []struct {
		name string
		// failAt is the number of the event that fails, or 0.
		failAt int
		reply  *computeripcv1.IpcEnvelope
		// pauses is true when that event runs and pauses the desktop.
		pauses bool
		want   []string
	}{
		{name: "all", want: []string{"user-1: viewer input (4 events)"}},
		{name: "the third is refused", failAt: 3, reply: companionRefusal(codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "no"),
			want: []string{"user-1: viewer input (2 events)"}},
		{name: "the third gets no answer", failAt: 3,
			want: []string{"user-1: viewer input (3 events)"}},
		{name: "the first is refused", failAt: 1, reply: companionRefusal(codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "no")},
		{name: "the first pauses the desktop", failAt: 1, pauses: true,
			want: []string{"user-1: viewer input (1 event)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			openTestWatch(t, m, "tab", "viewer", nil)
			grantControl(t, m, "tab", controllerViewer, "viewer")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			count := 0
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if !isAction(request) {
					return nil, false
				}
				if count++; count != tc.failAt {
					return nil, false
				}
				switch {
				case tc.pauses:
					return c.pauseDuring(request, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH), true
				case tc.reply == nil:
					cancel()
				}
				return tc.reply, true
			})
			_, err := m.SendViewerInput(ctx, "user-1", &leapmuxv1.SendComputerInputRequest{
				TabId: "tab", ViewerId: "viewer", SessionGeneration: generation, Events: batch,
			})
			assert.Equal(t, tc.failAt != 0, err != nil)
			if !tc.pauses {
				assert.Empty(t, actionEntries(t, m), "the control continues")
				c.onRequest(nil)
				grantControl(t, m, "tab", controllerLocal, "")
			}
			assert.Equal(t, tc.want, actionEntries(t, m))
		})
	}
}

func TestAuditLogDoesNotTellHowMuchTheUserEntersInPrivateEntry(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "viewer", nil)
	enter := func(keys int) {
		generation := enterPrivateEntry(t, m, "tab", "viewer").GetSessionGeneration()
		for range keys {
			_, err := m.SendViewerInput(t.Context(), "user-1", &leapmuxv1.SendComputerInputRequest{
				TabId: "tab", ViewerId: "viewer", SessionGeneration: generation, Events: []*leapmuxv1.ComputerInput{computeraction.Press("h")},
			})
			require.NoError(t, err)
		}
	}
	enter(8)
	assert.Equal(t, []string{"user-1: viewer input in Private Entry"}, actionEntries(t, m))
	grantControl(t, m, "tab", controllerViewer, "viewer")
	enter(3)
	assert.Len(t, actionEntries(t, m), 2, "the next Private Entry has its own entry")
}

// An empty text clears a field, and an absent action is an error of the sender.
func TestAnEmptyTextIsAnAction(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{})
	done, err := act(t, m, actorAgent, "agent", generation, testType(""), computeraction.Fill(computeraction.Ref("e2"), ""), computeraction.ClipboardWrite(""))
	require.NoError(t, err)
	assert.Len(t, done.GetEffects(), 3)
	var sent []string
	for _, request := range c.requestsWhere(isAction) {
		sent = append(sent, verbOf(request))
	}
	assert.Equal(t, []string{"type", "fill", "clipboard_write"}, sent)
}

func TestEventsOfTwoInputBatchesDoNotMix(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	// Each sender has its own height.
	send := func(sender float64) <-chan error {
		batch := make([]*leapmuxv1.ComputerInput, 20)
		for i := range batch {
			batch[i] = computeraction.Move(computeraction.At(float64(i), sender))
		}
		return inBackground(func() error { return sendInput(t, m, generation, batch...) })
	}
	first, second := send(1), send(2)
	require.NoError(t, await(t, first))
	require.NoError(t, await(t, second))
	changes, previous := 0, 0.0
	for _, request := range c.requestsWhere(isAction) {
		if sender := request.GetExecuteAction().GetAction().GetInput().GetMove().GetDesktop().GetY(); sender != previous {
			changes++
			previous = sender
		}
	}
	assert.Equal(t, 2, changes, "a press of one batch must not get between the press and the release of the other one")
}

func TestAuditLogHoldsTheStartAndTheStopOfARecording(t *testing.T) {
	t.Parallel()
	m, c, generation := setUpRecording(t, ManagerConfig{Queries: openTestQueries(t)})
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, true))
	_, err := act(t, m, actorAgent, "agent", generation, testClick())
	require.NoError(t, err)
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false))
	require.NoError(t, setRecording(t, m, actorViewer, "user-1", generation, true))
	require.Error(t, setRecording(t, m, actorAgent, "agent", generation, false)) // The Worker refuses it, so nothing happened.
	require.NoError(t, setRecording(t, m, actorViewer, "user-1", generation, false))
	c.refuse(isRecordingStart)
	require.Error(t, setRecording(t, m, actorAgent, "agent", generation, true))
	assert.Equal(t, []string{
		"agent: record_start", "agent: click (1,2)", "agent: record_stop",
		"user-1: record_start", "user-1: record_stop",
		"agent: record_start (refused)",
	}, actionEntries(t, m))
}

const (
	ctrl  = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_CONTROL
	alt   = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_ALT
	shift = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_SHIFT
	meta  = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_META
)

func TestKeyLabelNamesNoKeyThatCanEnterText(t *testing.T) {
	t.Parallel()
	type modifiers = []leapmuxv1.ComputerModifier
	for _, tc := range []struct {
		key       string
		modifiers modifiers
		want      string
	}{
		{key: "7"}, {key: "a"}, {key: "A", modifiers: modifiers{shift}}, {key: " "}, {key: "Space"},
		{key: "é"}, {key: "+"}, {key: "hunter2"}, {key: "KeyA"}, {key: "Numpad7"}, {key: ""}, {key: "Tab extra"},
		{key: "hunter2", modifiers: modifiers{ctrl}}, {key: "\n", modifiers: modifiers{ctrl}}, {key: "F0"}, {key: "F25"}, {key: "F1a"},
		// A key holds no modifier, so each of these texts can be anything.
		{key: "Ctrl+s"}, {key: "Shift+a"}, {key: "Ctrl+"}, {key: "hunter2+s", modifiers: modifiers{ctrl}},
		// The companion refuses both, and only Ctrl, Alt and Meta make a chord.
		{key: "s", modifiers: modifiers{leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_UNSPECIFIED}}, {key: "s", modifiers: modifiers{99}},

		{key: "Enter", want: "Enter"}, {key: "return", want: "Enter"}, {key: "Tab", modifiers: modifiers{shift}, want: "Shift+Tab"},
		{key: "ArrowLeft", want: "ArrowLeft"}, {key: "esc", want: "Escape"}, {key: "F1", want: "F1"}, {key: "f24", want: "F24"},
		{key: "Shift", want: "Shift"}, {key: "Control_L", want: "Ctrl"},
		{key: "c", modifiers: modifiers{ctrl}, want: "Ctrl+C"}, {key: "s", modifiers: modifiers{shift, ctrl}, want: "Ctrl+Shift+S"},
		{key: "s", modifiers: modifiers{meta}, want: "Meta+S"}, {key: "Tab", modifiers: modifiers{alt}, want: "Alt+Tab"},
		{key: "+", modifiers: modifiers{meta}, want: "Meta++"}, {key: "Shift", modifiers: modifiers{shift}, want: "Shift"},
	} {
		t.Run(fmt.Sprint(tc.key, tc.modifiers), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, keyLabel(&leapmuxv1.ComputerKeyInput{Key: tc.key, Modifiers: tc.modifiers}))
		})
	}
}

func TestKeysThatCanEnterTextReachNoLogAndNoViewer(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	watch := openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerAgent, "")
	_, err := act(t, m, actorAgent, "agent", generation,
		testPress("4"),
		computeraction.Input(computeraction.KeyDown("S", shift)),
		testPress("Enter"),
	)
	require.NoError(t, err)
	assert.Equal(t, []string{"agent: press [redacted]", "agent: key_down [redacted]", "agent: press key=Enter"}, actionEntries(t, m))

	grantControl(t, m, "tab", controllerViewer, "viewer")
	discardEvents(watch)
	c.forgetRequests(t, m)
	require.NoError(t, sendInput(t, m, generation, computeraction.Press("4"), computeraction.Press("Enter"), computeraction.Press("s", meta)))
	var shown []string
	for len(watch.events) != 0 {
		if keycap := (<-watch.events).GetKeycap(); keycap != nil {
			assert.Equal(t, keycap.GetLabel() == "", keycap.GetRedacted())
			shown = append(shown, keycap.GetLabel())
		}
	}
	assert.Equal(t, []string{"", "Enter", "Meta+S"}, shown)
	for _, request := range c.requestsWhere(isAction) {
		assert.False(t, request.GetExecuteAction().GetVerifyEffect(), "two captures for each input of a viewer are too slow")
	}
}

func TestCompanionChecksTheExpectedWindow(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	c.forgetRequests(t, m)
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		action := request.GetExecuteAction().GetAction()
		if action.GetExpectApp() == "" || action.GetExpectApp() == "Settings" {
			return nil, false
		}
		return companionRefusal(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_EXPECTATION_MISMATCH, "the focused application does not match"), true
	})
	settings := testClick()
	settings.ExpectApp, settings.ExpectWindow = "Settings", "Main"
	_, err := act(t, m, actorAgent, "agent", generation, settings)
	require.NoError(t, err)
	assert.True(t, c.awaitRequest(t, isAction).GetExecuteAction().GetVerifyEffect(), "the agent gets the effect of its action")
	sent := c.awaitRequest(t, isAction).GetExecuteAction().GetAction()
	assert.Equal(t, "Settings", sent.GetExpectApp())
	assert.Equal(t, "Main", sent.GetExpectWindow())
	assert.Empty(t, c.requestsWhere(isInspect), "only the companion can check and act in one step")

	// A mismatch ends the batch, also when it continues after other errors.
	c.forgetRequests(t, m)
	other := testClick()
	other.ExpectApp = "Other"
	_, err = act(t, m, actorAgent, "agent", generation, other, testClick())
	requireReason(t, err, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_EXPECTATION_MISMATCH)
	assert.Len(t, c.requestsWhere(isAction), 1)
}

func TestViewersSeeWhereTheAgentActs(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	config := &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720, SeparateCursor: true}
	watch := openTestWatch(t, m, "tab", "viewer", config)
	hidden := openTestWatch(t, m, "tab", "hidden", nil)
	grantControl(t, m, "tab", controllerAgent, "")
	var beforeReply func()
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !isAction(request) {
			return nil, false
		}
		reply := c.defaultReply(request)
		if verbOf(request) != "press" {
			reply.GetExecuteActionResp().Pointer = &leapmuxv1.ComputerPosition{X: 30, Y: -40}
		}
		if beforeReply != nil {
			beforeReply()
		}
		return reply, true
	})
	pointers := func(w *Watcher) []*leapmuxv1.MediaCursorUpdate {
		var out []*leapmuxv1.MediaCursorUpdate
		for len(w.events) != 0 {
			if cursor := (<-w.events).GetMedia().GetCursor(); cursor != nil {
				out = append(out, cursor)
			}
		}
		return out
	}
	_, err := act(t, m, actorAgent, "agent", generation,
		computeraction.Input(testMove()), computeraction.Click(computeraction.At(1, 2), leftButton, 2), testPress("Enter"))
	require.NoError(t, err)
	shown := pointers(watch)
	require.Len(t, shown, 2, "a key has no pointer")
	for i, cursor := range shown {
		assert.True(t, cursor.GetAgentCursor())
		assert.True(t, cursor.GetVisible())
		assert.Equal(t, "Agent", cursor.GetAgentLabel())
		assert.Equal(t, generation, cursor.GetSessionGeneration())
		assert.Equal(t, []float64{30, -40}, []float64{cursor.GetX(), cursor.GetY()})
		assert.Equal(t, i == 1, cursor.GetAgentClick())
	}
	assert.Empty(t, pointers(hidden))

	// The local user presses the stop shortcut, or a viewer enters Private Entry, while the action runs.
	beforeReply = func() {
		c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
	}
	_, _ = act(t, m, actorAgent, "agent", generation, testClick())
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
	assert.Empty(t, pointers(watch))
}

func TestNoViewerSeesThePointerOfTheAgentDuringPrivateEntry(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	config := &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720, SeparateCursor: true}
	watches := []*Watcher{openTestWatch(t, m, "tab", "viewer", config), openTestWatch(t, m, "tab", "other", config)}
	private := enterPrivateEntry(t, m, "tab", "viewer")
	discardEvents(watches...)
	m.showAgentPointer(actionSender{tabID: "tab", generation: private.GetSessionGeneration()},
		&leapmuxv1.ComputerPosition{X: 1, Y: 2}, true)
	for _, w := range watches {
		assert.Empty(t, w.events)
	}
}

func TestViewersLearnOfEachNewAuditEntry(t *testing.T) {
	t.Parallel()
	queries := openTestQueries(t)
	m := newTestManager(t, ManagerConfig{Queries: queries})
	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	watch := openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	newest := func() int64 {
		entries, err := m.ListAuditLog(t.Context(), 1, 0, nil)
		require.NoError(t, err)
		return entries[0].GetSeq()
	}
	announced := func() int64 {
		var seq int64
		for len(watch.events) != 0 {
			if state := (<-watch.events).GetState(); state != nil {
				seq = state.GetAuditSeq()
			}
		}
		return seq
	}
	assert.Equal(t, newest(), announced())
	assert.Equal(t, newest(), m.SessionState("tab").GetAuditSeq())

	last := newest()
	shutDown(m)
	next := newTestManager(t, ManagerConfig{Queries: queries})
	assert.GreaterOrEqual(t, next.auditSeq, last, "a new process continues the sequence")
}
