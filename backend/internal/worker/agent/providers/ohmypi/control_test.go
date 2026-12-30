package ohmypi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBypassApprovesPendingAndLaterToolsButKeepsExtensionDialogs(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.emit(frameApprovedBashStart, frameApprovalDialog,
		`{"type":"extension_ui_request","id":"question","method":"select","title":"Which color?","options":["Blue","Red"]}`)
	result := r.agent.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeYolo})
	require.True(t, result.AppliedLive, "Bypass must not wait for a process restart")
	answers := r.waitForCommand(contracts.OhMyPiEventExtensionUIResponse, 1)
	require.Len(t, answers, 1)
	assert.Equal(t, "158b2ba5001bfb93", answers[0].Payload["id"])
	assert.Equal(t, contracts.OhMyPiApprovalDialogApprove, answers[0].Payload["value"])
	waitFor(t, func() bool { return len(r.sink.CanceledControls()) == 1 })
	assert.Equal(t, []string{"158b2ba5001bfb93"}, r.sink.CanceledControls())
	r.emit(`{"type":"extension_ui_request","id":"later","method":"select","title":"Allow tool: bash","options":["Approve","Deny"]}`)
	answers = r.waitForCommand(contracts.OhMyPiEventExtensionUIResponse, 2)
	assert.Equal(t, "later", answers[1].Payload["id"])
	assert.Equal(t, 2, r.sink.PublishedControlCount(), "the later tool needs no card")
	assert.False(t, r.agent.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeWrite}).AppliedLive,
		"a narrower mode still restarts with the native policy")
}

// Probe s2 (`tools.approvalMode: always-ask`): omp starts the call, then asks.
const (
	frameApprovedBashStart = `{"type":"tool_execution_start","toolCallId":"call_4","toolName":"bash","args":{"command":"echo approved-run"}}`
	frameApprovalDialog    = `{"type":"extension_ui_request","id":"158b2ba5001bfb93","method":"select","title":"Allow tool: bash\nCommand: echo approved-run","options":["Approve","Deny"]}`
)

func TestAToolApprovalIsPublishedWithItsCall(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameApprovedBashStart, frameApprovalDialog)

	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	assert.Equal(t, "158b2ba5001bfb93", controls[0].RequestID)
	assert.JSONEq(t, frameApprovalDialog, string(controls[0].Payload), "the whole dialog is the published request, which ReadControlRequest reads")
	assert.Equal(t, int64(1), controls[0].SourceSeq, "the request points at the row of the call it asks about")
	agenttest.AssertPublishedControlKeys(t, ompProvider{}, r.sink)
}

// A model can use the ID of an earlier call again. The approval then points at the row of the call that runs, and not at
// the first row of the ID, which states another command.
func TestAnApprovalOfARepeatedCallIDPointsAtTheRunningCall(t *testing.T) {
	t.Parallel()
	const approval = `{"type":"extension_ui_request","id":"a1","method":"select","title":"Allow tool: bash\nCommand: rm -rf build","options":["Approve","Deny"],"toolCallId":"call_4"}`
	r := newRig(t)
	r.emit(
		frameApprovedBashStart,
		`{"type":"tool_execution_end","toolCallId":"call_4","toolName":"bash","result":{"content":[{"type":"text","text":"approved-run"}]},"isError":false}`,
		`{"type":"tool_execution_start","toolCallId":"call_4","toolName":"bash","args":{"command":"rm -rf build"}}`,
		approval,
	)
	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	messages := r.sink.Messages()
	require.Len(t, messages, 3)
	require.Equal(t, int64(3), controls[0].SourceSeq)
	input := agent.NewControlRequestInput(controls[0].Payload)
	input.Source = func() (agent.MessageContent, bool) { return agent.MessageContent{Original: messages[2].Content}, true }
	assert.Equal(t, "rm -rf build", ompProvider{}.ReadControlRequest(input).GetPermission().GetCommand())
}

func TestAnApprovalStatesNoCallWhenTwoCallsOfTheToolRun(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(
		frameApprovedBashStart,
		`{"type":"tool_execution_start","toolCallId":"call_9","toolName":"bash","args":{"command":"echo other"}}`,
		frameApprovalDialog,
	)
	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	assert.Zero(t, controls[0].SourceSeq, "no row rather than a wrong one")
}

func TestAnApprovalStatesNoCallWhenNoneRuns(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameApprovalDialog)
	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	assert.Zero(t, controls[0].SourceSeq)
}

// Only a select whose title states a tool name is a tool approval. Anything
// else states no call, even while a call runs.
func TestADialogThatIsNoApprovalStatesNoCall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		frame string
	}{
		{name: "a confirm with the approval title", frame: `{"type":"extension_ui_request","id":"a1","method":"confirm","title":"Allow tool: bash"}`},
		{name: "a select of another title", frame: `{"type":"extension_ui_request","id":"a2","method":"select","title":"Run bash?","options":["Approve","Deny"]}`},
		{name: "an approval that states no tool", frame: `{"type":"extension_ui_request","id":"a3","method":"select","title":"Allow tool: \nCommand: echo approved-run","options":["Approve","Deny"]}`},
		{name: "an approval of a tool that does not run", frame: `{"type":"extension_ui_request","id":"a4","method":"select","title":"Allow tool: read","options":["Approve","Deny"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frameApprovedBashStart, tc.frame)
			controls := r.sink.PublishedControls()
			require.Len(t, controls, 1)
			assert.Zero(t, controls[0].SourceSeq)
		})
	}
}

// toolRequestSink is a sink whose store answers every read of the row of a tool with a
// fixed result.
type toolRequestSink struct {
	*agenttest.ControlSink
	stored *agent.StoredMessage
	err    error
}

func (s toolRequestSink) ReadToolResult(string) (*agent.StoredMessage, error) {
	return s.stored, s.err
}

// The approval still reaches the reader when the call's row cannot be read. It
// states no row rather than a wrong one.
func TestAnApprovalWhoseCallRowCannotBeReadStatesNoCall(t *testing.T) {
	t.Parallel()
	for name, sink := range map[string]toolRequestSink{
		"a store that fails":      {err: errors.New("the store is gone")},
		"a call with no row yet":  {},
		"the row of another call": {stored: &agent.StoredMessage{Seq: 7, Content: agent.MessageContent{Original: []byte(`{"type":"tool_execution_end","toolCallId":"call_4"}`)}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			sink.ControlSink = r.sink
			r.agent.sink = agent.NewProviderServices(sink)
			r.emit(frameApprovedBashStart, frameApprovalDialog)
			controls := r.sink.PublishedControls()
			require.Len(t, controls, 1)
			assert.Equal(t, "158b2ba5001bfb93", controls[0].RequestID)
			assert.Zero(t, controls[0].SourceSeq)
		})
	}
}

// The source row of a control request is a row of the session's own transcript.
// A subagent's call has its row in the child transcript, so the approval states
// no row for it rather than a row of another transcript.
func TestAnApprovalDoesNotPointAtASubagentsCall(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted, subagentEvent("Probe", frameApprovedBashStart), frameApprovalDialog)
	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	assert.Zero(t, controls[0].SourceSeq)
}

// noticeSink is a sink whose store answers each notice with err.
type noticeSink struct {
	*agenttest.ControlSink
	err error
}

func (s noticeSink) PersistNotification(leapmuxv1.MessageSource, agent.MessageContent) (bool, error) {
	return false, s.err
}

// errorMessages collects the message of each ERROR record that slog writes.
type errorMessages struct {
	mu       sync.Mutex
	messages []string
}

func (h *errorMessages) Enabled(context.Context, slog.Level) bool { return true }

func (h *errorMessages) Handle(_ context.Context, record slog.Record) error {
	if record.Level >= slog.LevelError {
		h.mu.Lock()
		h.messages = append(h.messages, record.Message)
		h.mu.Unlock()
	}
	return nil
}

func (h *errorMessages) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *errorMessages) WithGroup(string) slog.Handler      { return h }

func (h *errorMessages) contains(message string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.messages, message)
}

// A notice that the output queue retains is stored later, so it logs no
// ERROR. A notice that the store refuses logs one. The test replaces the
// default logger, so it does not run in parallel.
func TestARetainedNoticeLogsNoError(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	for name, tc := range map[string]struct {
		err    error
		logged bool
	}{
		"a notice that the queue retains": {&agent.PendingOutputError{Err: agent.ErrOutputInFlight}, false},
		"a notice that a flush owns":      {agent.ErrOutputInFlight, false},
		"a notice that the store refuses": {errors.New("the store is gone"), true},
	} {
		handler := &errorMessages{}
		slog.SetDefault(slog.New(handler))
		r := newRig(t)
		r.agent.sink = agent.NewProviderServices(noticeSink{ControlSink: r.sink, err: tc.err})
		r.emit(`{"type":"extension_ui_request","id":"n1","method":"notify","message":"Saved."}`)
		assert.Equal(t, tc.logged, handler.contains("omp persist extension notification"), name)
	}
}

func TestAnExtensionDialogIsPublishedAsItIs(t *testing.T) {
	t.Parallel()
	for _, frame := range []string{
		`{"type":"extension_ui_request","id":"c1","method":"confirm","title":"Proceed?","message":"This deletes the branch."}`,
		`{"type":"extension_ui_request","id":"i1","method":"input","title":"Branch name","placeholder":"main"}`,
		`{"type":"extension_ui_request","id":"e1","method":"editor","title":"Commit message","prefill":"fix: "}`,
		`{"type":"extension_ui_request","id":"s1","method":"select","title":"Pick one","options":["a","b"]}`,
	} {
		r := newRig(t)
		r.emit(frame)
		controls := r.sink.PublishedControls()
		require.Len(t, controls, 1, frame)
		assert.JSONEq(t, frame, string(controls[0].Payload))
	}
}

func TestADialogWithoutAnIDIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"extension_ui_request","method":"confirm","title":"Proceed?"}`)
	assert.Zero(t, r.sink.PublishedControlCount())
}

// A request whose routing fields cannot be read cannot be answered either, so it
// is neither published nor persisted.
func TestAnUnreadableExtensionRequestIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"extension_ui_request","id":7,"method":"confirm"}`, `{"type":"extension_ui_request","id":"x","method":"select","options":"a"}`)
	assert.Zero(t, r.sink.PublishedControlCount())
	assert.Zero(t, r.sink.NotificationCount())
	assert.Empty(t, r.sink.Messages())
}

func TestADialogThatCannotBePublishedIsCancelled(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.sink.PublicationError = errors.New("the store is gone")
	r.emit(frameApprovalDialog)

	answers := r.waitForCommand("extension_ui_response", 1)
	assert.Equal(t, "158b2ba5001bfb93", answers[0].Payload["id"])
	assert.Equal(t, true, answers[0].Payload["cancelled"], "omp stops waiting instead of blocking for good")
}

func TestOmpWithdrawsADialog(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameApprovalDialog, `{"type":"extension_ui_request","id":"x","method":"cancel","targetId":"158b2ba5001bfb93"}`)
	assert.Equal(t, []string{"158b2ba5001bfb93"}, r.sink.CanceledControls())

	r.emit(`{"type":"extension_ui_request","id":"y","method":"cancel"}`)
	assert.Len(t, r.sink.CanceledControls(), 1, "a cancel with no target withdraws nothing")
}

// frameTimedConfirm is an extension's confirm that omp answers itself, with its
// default, after 30 seconds.
const frameTimedConfirm = `{"type":"extension_ui_request","id":"c1","method":"confirm","title":"Proceed?","timeout":30000}`

// newDeadlineRig is a rig, with the context of its clock's waits and the clock.
func newDeadlineRig(t *testing.T) (*rig, context.Context, *quartz.Mock) {
	t.Helper()
	r := newRig(t)
	return r, testutil.DeadlineContext(t), r.clock
}

// omp answers a dialog that times out itself, with its default, and states nothing
// to the host. The worker withdraws the card when the deadline omp stated passes,
// and sends omp nothing, because omp no longer waits.
func TestADialogIsWithdrawnWhenTheDeadlineOmpStatedPasses(t *testing.T) {
	t.Parallel()
	r, ctx, clock := newDeadlineRig(t)
	r.emit(frameTimedConfirm)
	require.Equal(t, 1, r.sink.PublishedControlCount())

	clock.Advance(30*time.Second - time.Millisecond).MustWait(ctx)
	assert.Empty(t, r.sink.CanceledControls(), "the deadline has not passed")
	clock.Advance(time.Millisecond).MustWait(ctx)
	assert.Equal(t, []string{"c1"}, r.sink.CanceledControls())
	assert.Empty(t, r.commandsOfType("extension_ui_response"), "omp answered the dialog itself")
}

func TestAnAnsweredDialogIsNotWithdrawnAtItsDeadline(t *testing.T) {
	t.Parallel()
	r, ctx, clock := newDeadlineRig(t)
	r.emit(frameTimedConfirm)
	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"c1","confirmed":true}`)}))
	r.waitForCommand("extension_ui_response", 1)

	clock.Advance(time.Minute).MustWait(ctx)
	assert.Empty(t, r.sink.CanceledControls())
}

// A dialog that omp itself withdrew is withdrawn once, not again at its deadline.
func TestADialogThatOmpWithdrewIsNotWithdrawnAgainAtItsDeadline(t *testing.T) {
	t.Parallel()
	r, ctx, clock := newDeadlineRig(t)
	r.emit(frameTimedConfirm, `{"type":"extension_ui_request","id":"x","method":"cancel","targetId":"c1"}`)
	require.Equal(t, []string{"c1"}, r.sink.CanceledControls())

	clock.Advance(time.Minute).MustWait(ctx)
	assert.Equal(t, []string{"c1"}, r.sink.CanceledControls())
}

// A dialog that could not be published was answered with a cancellation already.
func TestADialogThatCouldNotBePublishedIsNotWithdrawnAtItsDeadline(t *testing.T) {
	t.Parallel()
	r, ctx, clock := newDeadlineRig(t)
	r.sink.PublicationError = errors.New("the store is gone")
	r.emit(frameTimedConfirm)
	r.waitForCommand("extension_ui_response", 1)

	clock.Advance(time.Minute).MustWait(ctx)
	assert.Empty(t, r.sink.CanceledControls())
}

// omp states no deadline for a dialog that waits with no limit: a missing timeout,
// and one of zero.
func TestADialogWithoutADeadlineIsNeverWithdrawnByTheClock(t *testing.T) {
	t.Parallel()
	for _, frame := range []string{
		`{"type":"extension_ui_request","id":"c1","method":"confirm","title":"Proceed?"}`,
		`{"type":"extension_ui_request","id":"c1","method":"confirm","title":"Proceed?","timeout":0}`,
	} {
		r, ctx, clock := newDeadlineRig(t)
		r.emit(frame)
		clock.Advance(time.Hour).MustWait(ctx)
		assert.Empty(t, r.sink.CanceledControls(), frame)
	}
}

// A stopped agent withdraws its cards by its own path, so no deadline fires after it.
func TestAStoppedAgentWithdrawsNoDialogAtItsDeadline(t *testing.T) {
	t.Parallel()
	r, ctx, clock := newDeadlineRig(t)
	r.emit(frameTimedConfirm)
	r.agent.Stop()

	clock.Advance(time.Minute).MustWait(ctx)
	assert.Empty(t, r.sink.CanceledControls())
}

// frameCommandEditor is the editor that an extension command opens. omp runs an
// extension command outside any run, so the dialog has no abort signal, and omp's
// abort leaves it waiting.
const frameCommandEditor = `{"type":"extension_ui_request","id":"e1","method":"editor","title":"Native E2E editor request","prefill":"Initial line\nSecond line"}`

// armCommandTurn sends an extension command as a prompt. omp admits the command
// before its handler runs and states no `agentInvoked:false`, so the prompt keeps
// the turn armed while the handler waits on its dialog.
func armCommandTurn(t *testing.T, r *rig) {
	t.Helper()
	require.NoError(t, agenttest.SendInput(r.agent, "/e2e-editor", nil))
	active, _ := r.sink.LastTurnActive()
	require.True(t, active, "the command's turn runs while its dialog waits")
}

// The service withdraws every card of an interrupted agent. A dialog that omp's
// abort cannot reach must then get an answer, or omp waits on it for good: the
// command never ends, and its armed turn keeps the agent busy.
func TestAnInterruptCancelsADialogThatTheAbortLeavesOpen(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	armCommandTurn(t, r)
	r.emit(frameCommandEditor)
	require.Equal(t, 1, r.sink.PublishedControlCount())

	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	r.waitForCommand(CommandAbort, 1)

	answers := r.waitForCommand("extension_ui_response", 1)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"e1","cancelled":true}`, string(answers[0].Raw))
	waitFor(t, func() bool { return len(r.sink.CanceledControls()) == 1 })
	assert.Equal(t, []string{"e1"}, r.sink.CanceledControls())
}

// omp's abort settles a dialog of the run that it stops, and states that with a
// `cancel` frame before its response. The worker leaves that dialog to omp and
// answers only the command's dialog, which the abort cannot reach.
func TestAnInterruptLeavesTheDialogsOfTheAbortedRunToOmp(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandAbort {
			return &rigReply{Before: []string{`{"type":"extension_ui_request","id":"x","method":"cancel","targetId":"158b2ba5001bfb93"}`}}
		}
		return nil
	})
	r.emit(`{"type":"agent_start"}`, frameApprovedBashStart, frameApprovalDialog, frameCommandEditor)
	require.Equal(t, 2, r.sink.PublishedControlCount())

	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))

	answers := r.waitForCommand("extension_ui_response", 1)
	assert.Equal(t, "e1", answers[0].Payload["id"])
	assert.Equal(t, true, answers[0].Payload["cancelled"])
	waitFor(t, func() bool { return len(r.sink.CanceledControls()) == 2 })
	assert.Equal(t, []string{"158b2ba5001bfb93", "e1"}, r.sink.CanceledControls(), "omp withdrew its own dialog first")
	assert.Len(t, r.commandsOfType("extension_ui_response"), 1, "the worker does not answer a dialog that omp settled")
}

// With no turn, no abort settles a dialog, so the interrupt answers each dialog
// that omp still waits on at once. It skips a dialog that the reader answered and
// a dialog that omp withdrew, and it answers in a stable order.
func TestAnInterruptWithNoTurnAnswersOnlyTheDialogsOmpWaitsOn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(
		`{"type":"extension_ui_request","id":"answered","method":"confirm","title":"Proceed?"}`,
		`{"type":"extension_ui_request","id":"withdrawn","method":"confirm","title":"Proceed?"}`,
		`{"type":"extension_ui_request","id":"x","method":"cancel","targetId":"withdrawn"}`,
		`{"type":"extension_ui_request","id":"open-b","method":"input","title":"Branch name"}`,
		`{"type":"extension_ui_request","id":"open-a","method":"editor","title":"Commit message"}`,
	)
	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"answered","confirmed":true}`)}))
	r.waitForCommand("extension_ui_response", 1)

	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))

	answers := r.waitForCommand("extension_ui_response", 3)
	require.Len(t, answers, 3)
	for i, id := range []string{"open-a", "open-b"} {
		assert.JSONEq(t, mustJSON(t, map[string]any{"type": "extension_ui_response", "id": id, "cancelled": true}), string(answers[i+1].Raw))
	}
	assert.Equal(t, []string{"withdrawn", "open-a", "open-b"}, r.sink.CanceledControls())
	assert.Empty(t, r.commandsOfType(CommandAbort), "no turn runs, so nothing is aborted")

	// A second interrupt finds nothing left to answer.
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	r.emit(frameCommandEditor)
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	answers = r.waitForCommand("extension_ui_response", 4)
	require.Len(t, answers, 4)
	assert.Equal(t, "e1", answers[3].Payload["id"])
}

// omp refuses an abort when it cannot stop the run. The refused abort settled no
// dialog, and the service still withdraws every card, so the worker answers each
// open dialog.
func TestAnInterruptAnswersTheOpenDialogsWhenOmpRefusesTheAbort(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandAbort {
			return &rigReply{Error: "abort failed"}
		}
		return nil
	})
	armCommandTurn(t, r)
	r.emit(frameCommandEditor)

	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))

	answers := r.waitForCommand("extension_ui_response", 1)
	assert.Equal(t, "e1", answers[0].Payload["id"])
	assert.Equal(t, true, answers[0].Payload["cancelled"])
}

// A dialog that an interrupt answered is withdrawn once, not again at its deadline.
func TestADialogThatAnInterruptAnsweredIsNotWithdrawnAgainAtItsDeadline(t *testing.T) {
	t.Parallel()
	r, ctx, clock := newDeadlineRig(t)
	r.emit(frameTimedConfirm)
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	require.Equal(t, []string{"c1"}, r.sink.CanceledControls())

	clock.Advance(time.Minute).MustWait(ctx)
	assert.Equal(t, []string{"c1"}, r.sink.CanceledControls())
}

// A dialog that could not be published was answered with a cancellation already,
// so an interrupt does not answer it again.
func TestAnInterruptDoesNotAnswerADialogThatCouldNotBePublished(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.sink.PublicationError = errors.New("the store is gone")
	r.emit(frameApprovalDialog)
	r.waitForCommand("extension_ui_response", 1)
	r.sink.PublicationError = nil
	r.emit(frameCommandEditor)

	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))

	answers := r.waitForCommand("extension_ui_response", 2)
	require.Len(t, answers, 2)
	assert.Equal(t, "158b2ba5001bfb93", answers[0].Payload["id"])
	assert.Equal(t, "e1", answers[1].Payload["id"])
}

func TestExtensionNoticesPersist(t *testing.T) {
	t.Parallel()
	frames := []string{
		`{"type":"extension_ui_request","id":"n1","method":"notify","message":"Indexing finished.","notifyType":"info"}`,
		`{"type":"extension_ui_request","id":"o1","method":"open_url","url":"https://example.com/login"}`,
		`{"type":"extension_ui_request","id":"z1","method":"hologram"}`,
	}
	r := newRig(t)
	r.emit(frames...)
	notifications := r.sink.PersistedNotifications()
	require.Len(t, notifications, len(frames))
	for i, notification := range notifications {
		assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, notification.Source)
		assert.JSONEq(t, frames[i], string(notification.Content))
	}
	assert.Zero(t, r.sink.PublishedControlCount())
}

func TestSendRawInputPassesADialogAnswerThrough(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameApprovalDialog)
	answer := `{"type":"extension_ui_response","id":"158b2ba5001bfb93","value":"Approve"}`
	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: []byte(answer)}))

	answers := r.waitForCommand("extension_ui_response", 1)
	assert.JSONEq(t, answer, string(answers[0].Raw), "omp reads the answer unchanged")
}

func TestFailedDialogAnswerKeepsTheRequest(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context(), Stdin: agenttest.FailingStdin{}, ProcessDone: done}),
		sink:    agent.NewProviderServices(&agenttest.ControlSink{}),
	}
	t.Cleanup(func() { close(done); a.Process.Stop() })
	a.publishDialog(dialogHeader{ID: "request", Method: "confirm"}, []byte(`{"type":"extension_ui_request","id":"request","method":"confirm"}`))
	require.Error(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"request","confirmed":true}`)}))
	a.Mu.Lock()
	_, pending := a.openDialogs["request"]
	a.Mu.Unlock()
	assert.True(t, pending, "a failed write must not discard the pending request")
}

type refusedDialogStdin struct{ writes agenttest.Stdin }

func (w *refusedDialogStdin) Write(data []byte) (int, error) {
	_, _ = w.writes.Write(data)
	return 0, errors.New("the pipe refused the write")
}

func (*refusedDialogStdin) Close() error { return nil }

func TestFailedAutomaticDialogAnswerFallsBackWithoutAnotherAttempt(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	writer := &refusedDialogStdin{}
	r.agent.SetStdinForTest(writer)
	r.emit(frameApprovalDialog)
	r.agent.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeYolo})
	r.emit(`{"type":"extension_ui_request","id":"later","method":"select","title":"Allow tool: bash","options":["Approve","Deny"]}`)
	waitFor(t, r.agent.approvalWork.Idle)
	assert.Equal(t, 1, strings.Count(writer.writes.String(), "158b2ba5001bfb93"))
	assert.Equal(t, 1, strings.Count(writer.writes.String(), `"id":"later"`))
	assert.Equal(t, 2, r.sink.PublishedControlCount(), "failed automatic answers remain available for manual decisions")
	assert.True(t, r.sink.LastPublishedControl().AutomaticAnswerFailed)
	assert.Empty(t, r.sink.CanceledControls())
}

type dialogPublicationHook struct {
	*agenttest.ControlSink
	before func()
}

func (s dialogPublicationHook) PublishControlRequest(request agent.ControlRequest) error {
	s.before()
	return s.ControlSink.PublishControlRequest(request)
}

func TestDialogPublicationDuringStopRetiresTheCard(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.sink = agent.NewProviderServices(dialogPublicationHook{ControlSink: r.sink, before: func() { r.agent.SetStoppedForTest(true) }})
	r.emit(frameApprovalDialog)
	assert.Equal(t, []string{"158b2ba5001bfb93"}, r.sink.CanceledControls())
}

func TestDialogAnswerRefusesUnknownAndRepeatedRequests(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	answer := []byte(`{"type":"extension_ui_response","id":"158b2ba5001bfb93","value":"Approve"}`)
	require.ErrorIs(t, r.agent.SendRawInput(agent.RawInput{Data: answer}), agent.ErrControlRequestNotPending)
	r.emit(frameApprovalDialog)
	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: answer}))
	require.ErrorIs(t, r.agent.SendRawInput(agent.RawInput{Data: answer}), agent.ErrControlRequestNotPending)
}

func TestSendRawInputFailsAfterExit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exit()
	select {
	case <-r.agent.ProcessDone():
	default:
		t.Fatal("process should be done after exit")
	}
	err := r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"x","value":"Approve"}`)})
	require.ErrorIs(t, err, agent.ErrControlRequestNotPending)
}

func TestControlRequestKeyBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		payload string
		wantID  string
		wantOK  bool
	}{
		{name: "valid string id", payload: `{"id":"req-1"}`, wantID: "req-1", wantOK: true},
		{name: "malformed JSON", payload: `{not-json`, wantID: "", wantOK: false},
		{name: "missing id", payload: `{"type":"extension_ui_request"}`, wantID: "", wantOK: false},
		{name: "empty string id", payload: `{"id":""}`, wantID: "", wantOK: false},
		{name: "numeric id", payload: `{"id":123}`, wantID: "", wantOK: false},
		{name: "boolean id", payload: `{"id":true}`, wantID: "", wantOK: false},
		{name: "null id", payload: `{"id":null}`, wantID: "", wantOK: false},
		{name: "object id", payload: `{"id":{"nested":"x"}}`, wantID: "", wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			id, ok := ompProvider{}.ControlRequestKey([]byte(tc.payload), "")
			assert.Equal(t, tc.wantID, id)
			assert.Equal(t, tc.wantOK, ok)
		})
	}
}

type blockingDialogStdin struct {
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
}

func (s *blockingDialogStdin) Write(p []byte) (int, error) {
	s.enterOnce.Do(func() { close(s.entered) })
	<-s.release
	return len(p), nil
}

func (*blockingDialogStdin) Close() error { return nil }

type gatingPublishSink struct {
	*agenttest.ControlSink
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
	err       error
}

func (s *gatingPublishSink) PublishControlRequest(req agent.ControlRequest) error {
	s.enterOnce.Do(func() { close(s.entered) })
	<-s.release
	if s.err != nil {
		return s.err
	}
	return s.ControlSink.PublishControlRequest(req)
}

func TestSendRawInputDialogBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("unpublished yolo-bypassed dialog returns ErrControlRequestNotPending", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		gate := &blockingDialogStdin{entered: make(chan struct{}), release: make(chan struct{})}
		t.Cleanup(func() {
			select {
			case <-gate.release:
			default:
				close(gate.release)
			}
		})
		r.agent.SetStdinForTest(gate)
		require.True(t, r.agent.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeYolo}).AppliedLive)

		r.emit(frameApprovalDialog)
		<-gate.entered

		err := r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"158b2ba5001bfb93","value":"Deny"}`)})
		require.ErrorIs(t, err, agent.ErrControlRequestNotPending)
		close(gate.release)
		waitFor(t, r.agent.approvalWork.Idle)
	})

	t.Run("withdrawn during publication returns ErrControlRequestNotPending after publicationDone", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		gate := &gatingPublishSink{ControlSink: r.sink, entered: make(chan struct{}), release: make(chan struct{})}
		r.agent.sink = agent.NewProviderServices(gate)

		publishDone := make(chan struct{})
		go func() {
			defer close(publishDone)
			r.agent.HandleOutput([]byte(frameApprovalDialog))
		}()
		<-gate.entered

		sendErr := make(chan error, 1)
		go func() {
			sendErr <- r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"158b2ba5001bfb93","value":"Approve"}`)})
		}()
		for range 64 {
			runtime.Gosched()
		}
		r.agent.withdrawDialog("158b2ba5001bfb93")
		close(gate.release)
		<-publishDone

		require.ErrorIs(t, <-sendErr, agent.ErrControlRequestNotPending)
	})

	t.Run("publish failure returns ErrControlRequestNotPending after publicationDone", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		gate := &gatingPublishSink{
			ControlSink: r.sink,
			entered:     make(chan struct{}),
			release:     make(chan struct{}),
			err:         errors.New("publish failed"),
		}
		r.agent.sink = agent.NewProviderServices(gate)

		publishDone := make(chan struct{})
		go func() {
			defer close(publishDone)
			r.agent.HandleOutput([]byte(frameApprovalDialog))
		}()
		<-gate.entered

		sendErr := make(chan error, 1)
		go func() {
			sendErr <- r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"158b2ba5001bfb93","value":"Approve"}`)})
		}()
		for range 64 {
			runtime.Gosched()
		}
		close(gate.release)
		<-publishDone

		require.ErrorIs(t, <-sendErr, agent.ErrControlRequestNotPending)
	})

	t.Run("concurrent answer while answering is true returns ErrControlRequestNotPending", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(frameApprovalDialog)
		gate := &blockingDialogStdin{entered: make(chan struct{}), release: make(chan struct{})}
		t.Cleanup(func() {
			select {
			case <-gate.release:
			default:
				close(gate.release)
			}
		})
		r.agent.SetStdinForTest(gate)

		answer := []byte(`{"type":"extension_ui_response","id":"158b2ba5001bfb93","value":"Approve"}`)
		firstErr := make(chan error, 1)
		go func() {
			firstErr <- r.agent.SendRawInput(agent.RawInput{Data: answer})
		}()
		<-gate.entered

		secondErr := r.agent.SendRawInput(agent.RawInput{Data: answer})
		require.ErrorIs(t, secondErr, agent.ErrControlRequestNotPending)

		close(gate.release)
		require.NoError(t, <-firstErr)
	})

	t.Run("context cancellation while waiting on publicationDone returns context error", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		gate := &gatingPublishSink{ControlSink: r.sink, entered: make(chan struct{}), release: make(chan struct{})}
		r.agent.sink = agent.NewProviderServices(gate)

		publishDone := make(chan struct{})
		go func() {
			defer close(publishDone)
			r.agent.HandleOutput([]byte(frameApprovalDialog))
		}()
		<-gate.entered

		sendErr := make(chan error, 1)
		go func() {
			sendErr <- r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"158b2ba5001bfb93","value":"Approve"}`)})
		}()
		for range 64 {
			runtime.Gosched()
		}
		r.cancel()
		require.ErrorIs(t, <-sendErr, context.Canceled)

		close(gate.release)
		<-publishDone
	})
}

func TestDialogHeaderDecodesTheRoutingFields(t *testing.T) {
	t.Parallel()
	var head dialogHeader
	require.NoError(t, json.Unmarshal([]byte(frameApprovalDialog), &head))
	assert.Equal(t, dialogHeader{
		ID: "158b2ba5001bfb93", Method: "select", Title: "Allow tool: bash\nCommand: echo approved-run", Options: []string{"Approve", "Deny"},
	}, head)
}

func TestDialogHeaderDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		timeout float64
		want    time.Duration
	}{
		{timeout: 0, want: 0},
		{timeout: -5, want: 0},
		{timeout: 30000, want: 30 * time.Second},
		{timeout: 1.5, want: 1500 * time.Microsecond},
		// Past what a time.Duration holds: no limit in practice.
		{timeout: 1e300, want: 0},
		{timeout: providerkit.MaxDialogTimeoutMillis, want: 0},
	} {
		assert.Equal(t, tc.want, dialogHeader{Timeout: tc.timeout}.deadline(), tc.timeout)
	}
}

func TestOhMyPiApprovalControlRequestPropagatesSpanID(t *testing.T) {
	t.Parallel()

	t.Run("unique approval match sets SpanID", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(
			`{"type":"tool_execution_start","toolCallId":"omp-1","toolName":"bash","args":{"command":"ls"}}`,
			frameApprovalDialog,
		)
		controls := r.sink.PublishedControls()
		require.Len(t, controls, 1)
		assert.Equal(t, "omp-1", controls[0].SpanID)
	})

	t.Run("ambiguous approval match leaves SpanID empty", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(
			`{"type":"tool_execution_start","toolCallId":"omp-1","toolName":"bash","args":{"command":"ls"}}`,
			`{"type":"tool_execution_start","toolCallId":"omp-2","toolName":"bash","args":{"command":"pwd"}}`,
			frameApprovalDialog,
		)
		controls := r.sink.PublishedControls()
		require.Len(t, controls, 1)
		assert.Empty(t, controls[0].SpanID)
	})
}

func TestOhMyPiPlanApprovalReadsPlanFileAndStaysManualInYolo(t *testing.T) {
	t.Parallel()

	t.Run("reads full plan file and never auto-approves in yolo", func(t *testing.T) {
		t.Parallel()
		planPath := filepath.Join(t.TempDir(), "demo-plan.md")
		fullPlan := "# Full Demo Plan\n\n- Step 1\n- Step 2\n- Step 3"
		require.NoError(t, os.WriteFile(planPath, []byte(fullPlan), 0o600))

		r := withCatalog(newRig(t))
		require.True(t, r.agent.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeYolo}).AppliedLive)
		frame := mustJSON(t, map[string]any{
			"type":         contracts.OhMyPiEventExtensionUIRequest,
			"id":           "plan-1",
			"method":       contracts.OhMyPiDialogMethodSelect,
			"approval":     true,
			"title":        "Approve plan \"demo\" and start implementation?\n\n# Truncated…",
			"options":      []string{planDialogApprove, planDialogRefine},
			"planFilePath": planPath,
		})
		r.emit(frame)

		controls := r.sink.PublishedControls()
		require.Len(t, controls, 1)
		assert.Equal(t, "plan-1", controls[0].RequestID)
		assert.Equal(t, fullPlan, controls[0].Plan)
		r.mu.Lock()
		var autoResponses int
		for _, cmd := range r.commands {
			if cmd.Type == contracts.OhMyPiEventExtensionUIResponse {
				autoResponses++
			}
		}
		r.mu.Unlock()
		assert.Zero(t, autoResponses, "yolo mode must not auto-approve a plan dialog")

		var foundPlan bool
		for _, msg := range r.sink.Messages() {
			var assembled struct {
				Type string `json:"type"`
				Kind string `json:"kind"`
				Text string `json:"text"`
			}
			if json.Unmarshal(msg.Content, &assembled) == nil && assembled.Kind == string(agent.AssembledMessageKindPlan) {
				assert.Equal(t, fullPlan, assembled.Text)
				foundPlan = true
			}
		}
		assert.True(t, foundPlan, "full plan must be persisted as an assembled plan message")
	})

	t.Run("falls back to dialog title body when planFilePath is unreadable", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		frame := mustJSON(t, map[string]any{
			"type":         contracts.OhMyPiEventExtensionUIRequest,
			"id":           "plan-2",
			"method":       contracts.OhMyPiDialogMethodSelect,
			"title":        "Approve plan \"fallback\" and start implementation?\n\n# Title Plan\n\n- Keep files safe.",
			"options":      []string{planDialogApprove, planDialogRefine},
			"planFilePath": filepath.Join(t.TempDir(), "missing.md"),
		})
		r.emit(frame)

		controls := r.sink.PublishedControls()
		require.Len(t, controls, 1)
		assert.Equal(t, "# Title Plan\n\n- Keep files safe.", controls[0].Plan)
	})

	t.Run("omits assembled plan row when both planFilePath and title body are empty", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		frame := mustJSON(t, map[string]any{
			"type":    contracts.OhMyPiEventExtensionUIRequest,
			"id":      "plan-3",
			"method":  contracts.OhMyPiDialogMethodSelect,
			"title":   "Approve plan \"empty\" and start implementation?",
			"options": []string{planDialogApprove, planDialogRefine},
		})
		r.emit(frame)

		controls := r.sink.PublishedControls()
		require.Len(t, controls, 1)
		assert.Empty(t, controls[0].Plan)
		assert.Empty(t, r.sink.Messages())
	})
}
