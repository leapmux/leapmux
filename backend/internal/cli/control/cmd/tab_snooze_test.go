package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// attentionWorker adds the changes of the attention to tabAttentionTestWorker.
type attentionWorker struct {
	tabAttentionTestWorker
	layout *stateBuilder
	// newerEvent arrives between the read of the state and its change.
	newerEvent bool
	snoozes    []*leapmuxv1.SnoozeTabAttentionRequest
	acks       []*leapmuxv1.AckTabAttentionRequest
}

func (w *attentionWorker) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	stateOf := func(tabID string) *leapmuxv1.TabAttentionState {
		for _, item := range w.attentionItems {
			if item.GetTab().GetTabId() == tabID {
				return item
			}
		}
		return &leapmuxv1.TabAttentionState{}
	}
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure:
		in := &leapmuxv1.SnoozeTabAttentionRequest{}
		_ = proto.Unmarshal(req.GetPayload(), in)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.snoozes = append(w.snoozes, in)
		state := stateOf(in.GetTab().GetTabId())
		if w.newerEvent {
			state.AttentionSeq++
		} else {
			state.SnoozedUntilMs = new(in.GetSnoozedUntilMs())
		}
		writeProtoResponse(rw, &leapmuxv1.SnoozeTabAttentionResponse{State: state})
	case leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure:
		in := &leapmuxv1.AckTabAttentionRequest{}
		_ = proto.Unmarshal(req.GetPayload(), in)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.acks = append(w.acks, in)
		state := stateOf(in.GetTab().GetTabId())
		state.AckSeq, state.SnoozedUntilMs = in.GetThroughSeq(), nil
		writeProtoResponse(rw, &leapmuxv1.AckTabAttentionResponse{State: state})
	default:
		w.tabAttentionTestWorker.DispatchWith(ctx, caller, req, rw)
	}
}

// startAttentionWorker serves one agent that finished, one terminal that exited, one agent that
// waits for an answer, one agent that needs nothing, and one file.
func startAttentionWorker(t *testing.T) (w *attentionWorker, done, exited, waiting, quiet, file string) {
	t.Helper()
	done, exited, waiting, quiet, file = fullTestID("ag-done"), fullTestID("tm-exit"), fullTestID("ag-wait"), fullTestID("ag-quiet"), fullTestID("fl")
	ident := func(id string, kind leapmuxv1.TabType) *leapmuxv1.TabIdent {
		return &leapmuxv1.TabIdent{TabId: id, TabType: kind}
	}
	agent, terminal := leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "a")
	for _, tab := range []*leapmuxv1.TabIdent{ident(done, agent), ident(exited, terminal), ident(waiting, agent), ident(quiet, agent), ident(file, leapmuxv1.TabType_TAB_TYPE_FILE)} {
		b.tabOnWorker(tab.GetTabId(), "root-1", "worker-A", tab.GetTabType())
	}
	w = &attentionWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: done, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: waiting, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, PendingControlRequests: 1},
			{Id: quiet, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
		terminals:       []*leapmuxv1.TerminalInfo{{TerminalId: exited, Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED}},
		controlRequests: map[string][]*leapmuxv1.AgentControlRequest{waiting: {pendingRequest("claim-1", permissionPrompt())}},
		attentionItems: []*leapmuxv1.TabAttentionState{
			{Tab: ident(done, agent), AttentionSeq: 4, AckSeq: 3, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
			{Tab: ident(exited, terminal), AttentionSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT},
			{Tab: ident(waiting, agent), AttentionSeq: 9, AckSeq: 8, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT},
			{Tab: ident(quiet, agent), AttentionSeq: 2, AckSeq: 2, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
		},
	}
	w.layout = b
	startSpawnIPC(t, &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A")}, w)
	return w, done, exited, waiting, quiet, file
}

func tabsNeedingAttention(t *testing.T) []string {
	t.Helper()
	ids := []string{}
	for _, row := range runControl(t, "tab", "list", "--attention").Data(t)["tabs"].([]any) {
		ids = append(ids, row.(map[string]any)["id"].(string))
	}
	return ids
}

func TestTabSnooze_HidesATabForTheTime(t *testing.T) {
	w, done, exited, waiting, _, _ := startAttentionWorker(t)
	require.ElementsMatch(t, []string{waiting, exited, done}, tabsNeedingAttention(t))

	before := time.Now()
	data := runControl(t, "tab", "snooze", "id:"+done).Data(t)
	runControl(t, "tab", "snooze", "id:"+waiting, "--duration", "2h").Data(t)
	require.Len(t, w.snoozes, 2)
	assert.EqualValues(t, 4, w.snoozes[0].GetThroughSeq(), "the newest event that the command saw")
	assert.WithinDuration(t, before.Add(30*time.Minute), time.UnixMilli(w.snoozes[0].GetSnoozedUntilMs()), time.Minute)
	assert.WithinDuration(t, before.Add(2*time.Hour), time.UnixMilli(w.snoozes[1].GetSnoozedUntilMs()), time.Minute)
	assert.Equal(t, formatUnixMillis(w.snoozes[0].GetSnoozedUntilMs()), data["snoozed_until"])

	assert.Equal(t, []string{exited}, tabsNeedingAttention(t), "a snoozed tab does not wait, also when it has a request")
	until := map[string]any{}
	for _, row := range runControl(t, "tab", "list").Data(t)["tabs"].([]any) {
		if at, ok := row.(map[string]any)["snoozed_until"]; ok {
			until[row.(map[string]any)["id"].(string)] = at
		}
	}
	assert.Equal(t, map[string]any{done: data["snoozed_until"], waiting: formatUnixMillis(w.snoozes[1].GetSnoozedUntilMs())}, until)
	assert.Equal(t, data["snoozed_until"], runControl(t, "tab", "get", "id:"+done).Data(t)["snoozed_until"])
}

// The app acknowledges each event of the tab that the user looks at. A request still waits then, and
// the tab stays in the list, so the user must be able to hide it.
func TestTabSnooze_HidesAPromptThatTheUserAlreadySaw(t *testing.T) {
	w, _, _, waiting, _, _ := startAttentionWorker(t)
	for _, item := range w.attentionItems {
		if item.GetTab().GetTabId() == waiting {
			item.AckSeq = item.GetAttentionSeq()
		}
	}
	require.Contains(t, tabsNeedingAttention(t), waiting)
	data := runControl(t, "tab", "snooze", "id:"+waiting).Data(t)
	assert.NotEmpty(t, data["snoozed_until"])
	require.Len(t, w.snoozes, 1)
	assert.EqualValues(t, 9, w.snoozes[0].GetThroughSeq())
	assert.NotContains(t, tabsNeedingAttention(t), waiting)
}

func TestTabSnooze_ChangesNothingForAQuietTab(t *testing.T) {
	w, _, _, _, quiet, file := startAttentionWorker(t)
	for _, id := range []string{quiet, file} {
		out := runControl(t, "tab", "snooze", "id:"+id)
		assert.Equal(t, map[string]any{"id": id}, out.Data(t))
		assert.Contains(t, out.Stderr, "needs no attention")
	}
	assert.Empty(t, w.snoozes)
}

// The mode of a tab changes nothing about its snooze, also when an agent runs the command.
func TestTabSnooze_ADelegatedTabFromAnAgent(t *testing.T) {
	w, done, _, waiting, _, _ := startAttentionWorker(t)
	child := w.layout.tabRecord(waiting)
	child.ParentTabId, child.AttentionMode = done, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED
	t.Setenv(controlenv.TabTypeVariable, "agent")
	assert.NotEmpty(t, runControl(t, "tab", "snooze", "id:"+waiting).Data(t)["snoozed_until"])
	require.Len(t, w.snoozes, 1)
}

// A muted and a delegated tab stay in the list of the command line, because the parent of a tab reads it.
func TestTabList_AttentionKeepsMutedAndDelegatedTabs(t *testing.T) {
	w, done, exited, waiting, _, _ := startAttentionWorker(t)
	w.layout.tabRecord(waiting).ParentTabId = done
	w.layout.tabRecord(waiting).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED
	w.layout.tabRecord(exited).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED
	modes := map[string]any{}
	for _, row := range runControl(t, "tab", "list", "--attention").Data(t)["tabs"].([]any) {
		modes[row.(map[string]any)["id"].(string)] = row.(map[string]any)["attention_mode"]
	}
	assert.Equal(t, map[string]any{waiting: "delegated", exited: "muted", done: "normal"}, modes)
}

func TestTabSnooze_Refusals(t *testing.T) {
	w, done, _, _, _, _ := startAttentionWorker(t)
	for _, duration := range []string{"0s", "-5m"} {
		f := runControl(t, "tab", "snooze", "id:"+done, "--duration="+duration).requireFailure(t, cli.CodeUsage)
		assert.Equal(t, "--duration must be more than 0", f.Message)
	}
	assert.Empty(t, w.snoozes)

	w.newerEvent = true
	f := runControl(t, "tab", "snooze", "id:"+done).requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "something new happened")

	w.listAttentionErr = codes.Unavailable
	runControl(t, "tab", "snooze", "id:"+done).requireFailure(t, cli.CodeUnavailable)
}

func TestTabDismiss_AcknowledgesTheNewestEvent(t *testing.T) {
	w, done, exited, waiting, quiet, file := startAttentionWorker(t)
	data := runControl(t, "tab", "dismiss", "id:"+done, "id:"+exited, "id:"+quiet, "id:"+file).Data(t)
	assert.Equal(t, []any{
		map[string]any{"id": done, "dismissed": true},
		map[string]any{"id": exited, "dismissed": true},
		map[string]any{"id": quiet, "dismissed": false},
		map[string]any{"id": file, "dismissed": false},
	}, data["tabs"], "a tab without an entry changes nothing and succeeds")
	require.Len(t, w.acks, 2)
	assert.EqualValues(t, 4, w.acks[0].GetThroughSeq())
	assert.EqualValues(t, 1, w.acks[1].GetThroughSeq())
	assert.Equal(t, []string{waiting}, tabsNeedingAttention(t))
}

func TestTabDismiss_LeavesATabThatWaitsForAnAnswer(t *testing.T) {
	w, done, _, waiting, _, _ := startAttentionWorker(t)
	f := runControl(t, "tab", "dismiss", "id:"+waiting).requireFailure(t, cli.CodeConflict)
	assert.Equal(t, "This tab waits for an answer. Answer it, or use leapmux tab snooze.", f.Message)
	assert.Empty(t, w.acks)

	out := runControl(t, "tab", "dismiss", "id:"+waiting, "id:"+done)
	assert.Equal(t, cli.ExitCode(cli.CodeConflict), out.Code)
	assert.Contains(t, out.Stderr, "This tab waits for an answer.")
	assert.Contains(t, out.Stdout, done)
	assert.Len(t, w.acks, 1, "the command goes on after a failure")

	// Without the list of the requests, nothing says whether the tab waits.
	w.listAttentionErr = codes.Unavailable
	runControl(t, "tab", "dismiss", "id:"+done).requireFailure(t, cli.CodeUnavailable)
}

func TestTabAttention_QuietOutputGivesTheTabs(t *testing.T) {
	_, done, exited, _, _, _ := startAttentionWorker(t)
	out := runControlText(t, "tab", "dismiss", "id:"+done, "id:"+exited, "-q")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Equal(t, done+"\n"+exited+"\n", out.Stdout)
}
