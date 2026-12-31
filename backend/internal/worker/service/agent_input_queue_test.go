package service

import (
	"github.com/leapmux/leapmux/internal/worker/bgtask"

	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// inputQueueWait limits each wait for work that the input queue does on a
// goroutine of its own: a dispatch, a cold start, a broadcast. A wait that
// succeeds returns at once, so the limit is generous for a loaded machine: a
// short limit fails a correct test when the machine is busy.
const inputQueueWait = 30 * time.Second

// The three queue-head dispatch values, short enough to keep each assertion on
// one line.
const (
	queueHeadNone    = leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_NONE
	queueHeadSteer   = leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_STEER
	queueHeadPreempt = leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_PREEMPT
)

func TestQueueSnapshotFitsDefaultWireBudgetWithLargeTextItems(t *testing.T) {
	t.Parallel()

	largeText := strings.Repeat("x", inputqueue.MaxItemBytes)
	metadata := make([]inputqueue.AttachmentMetadata, inputqueue.MaxAttachmentsPerItem)
	for i := range metadata {
		metadata[i] = inputqueue.AttachmentMetadata{
			Filename: strings.Repeat("f", inputqueue.MaxAttachmentFilenameBytes),
			MimeType: strings.Repeat("m", inputqueue.MaxAttachmentMIMETypeBytes),
		}
	}
	items := make([]inputqueue.SnapshotItem, inputqueue.MaxItems)
	for i := range items {
		items[i] = inputqueue.SnapshotItem{
			ID: fmt.Sprintf("input-%d", i), AgentID: "agent-1",
			TextPreview: largeText,
			Metadata:    metadata,
		}
	}
	snapshot := queueSnapshotProto(inputqueue.Snapshot{AgentID: "agent-1", Items: items})
	encoded, err := proto.Marshal(snapshot)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(encoded), contracts.MaxMessageSize)
}

func decodeQueueResponse[T proto.Message](t *testing.T, writer *testResponseWriter, target T) T {
	t.Helper()
	require.NotEmpty(t, writer.responses)
	require.NoError(t, proto.Unmarshal(writer.responses[len(writer.responses)-1].GetPayload(), target))
	return target
}

// setupInputQueueRPCService creates the Codex agent used by queue RPC tests.
func setupInputQueueRPCService(t *testing.T) (*Service, testRPCDispatcher) {
	t.Helper()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	return svc, dispatcher
}

func TestAgentInputQueueRPCsReturnAuthoritativeSnapshots(t *testing.T) {
	t.Parallel()

	_, dispatcher := setupInputQueueRPCService(t)

	pauseWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: "agent-1", Paused: true}, pauseWriter)
	pause := decodeQueueResponse(t, pauseWriter, &leapmuxv1.SetAgentInputQueuePausedResponse{})
	require.NotNil(t, pause.GetSnapshot())
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, pause.GetSnapshot().GetPauseReason())

	enqueueWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "input-1", Text: "hello",
		Kind:        leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Attachments: []*leapmuxv1.Attachment{{Filename: "note.txt", MimeType: "text/plain", Data: []byte("body")}},
	}, enqueueWriter)
	enqueued := decodeQueueResponse(t, enqueueWriter, &leapmuxv1.EnqueueAgentInputResponse{})
	require.Len(t, enqueued.GetSnapshot().GetItems(), 1)
	assert.Equal(t, int64(4), enqueued.GetSnapshot().GetItems()[0].GetAttachments()[0].GetSize())

	listWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure, &leapmuxv1.ListAgentInputQueueRequest{AgentId: "agent-1"}, listWriter)
	listed := decodeQueueResponse(t, listWriter, &leapmuxv1.ListAgentInputQueueResponse{})
	assert.Equal(t, enqueued.GetSnapshot().GetRevision(), listed.GetSnapshot().GetRevision())
	assert.Equal(t, "input-1", listed.GetSnapshot().GetItems()[0].GetId())
}

// A caller that waits for a reply reads the activity here, because the published activity still says
// "working" during the settle window after a turn.
func TestAgentInputQueueResponseStatesTheExactActivity(t *testing.T) {
	t.Parallel()

	svc, dispatcher := setupInputQueueRPCService(t)
	svc.Output.processRunning = func(string) bool { return true }
	settles := holdSettles(t, svc.Output)
	activity := func() leapmuxv1.AgentActivityState {
		t.Helper()
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure, &leapmuxv1.ListAgentInputQueueRequest{AgentId: "agent-1"}, w)
		return decodeQueueResponse(t, w, &leapmuxv1.ListAgentInputQueueResponse{}).GetActivityState()
	}

	svc.Output.setTurnActive("agent-1", "agent-1", true)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, activity())
	svc.Output.setTurnActive("agent-1", "agent-1", false)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, svc.Output.AgentActivityPublished("agent-1", "agent-1"),
		"the published activity waits for the settle window")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, activity())
	settles.close()
}

// The snapshot carries the pause in its reason alone, so a queue that never
// paused, and one that resumed, both answer UNSPECIFIED rather than the reason
// of a pause they are not in.
func TestAgentInputQueueSnapshotStatesThePauseByItsReasonAlone(t *testing.T) {
	t.Parallel()

	_, dispatcher := setupInputQueueRPCService(t)
	setPaused := func(paused bool) leapmuxv1.AgentInputQueuePauseReason {
		t.Helper()
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: "agent-1", Paused: paused}, w)
		resp := decodeQueueResponse(t, w, &leapmuxv1.SetAgentInputQueuePausedResponse{})
		require.NotNil(t, resp.GetSnapshot())
		return resp.GetSnapshot().GetPauseReason()
	}

	listWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure, &leapmuxv1.ListAgentInputQueueRequest{AgentId: "agent-1"}, listWriter)
	listed := decodeQueueResponse(t, listWriter, &leapmuxv1.ListAgentInputQueueResponse{})
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED, listed.GetSnapshot().GetPauseReason(),
		"a queue that never paused states no reason")

	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, setPaused(true))
	// The queue is empty, so the resume dispatches nothing.
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED, setPaused(false),
		"a resumed queue drops the reason of the pause it left")
}

// Only the worker creates a question-answer input: it holds the provider's
// reply, not the user's own words. The RPC refuses it before it mutates the
// queue.
// Only the engine of the Automations sends this kind, so neither the user, nor an app, nor an agent can
// give a message this origin.
func TestEnqueueAgentInputRefusesAnAutomationInput(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	seedAgent(t, svc, "agent-1")
	for name, caller := range map[string]channel.Caller{"the user": direct(), "an agent": agentTabCaller("agent-1")} {
		before := len(w.errors)
		dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "forged", Text: "Find the cause.", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION,
		}, w)
		require.Len(t, w.errors, before+1, name)
		assert.Equal(t, codeInvalidArgument, w.errors[before].code, name)
		assert.Contains(t, w.errors[before].message, "only an Automation creates its inputs", name)
	}
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
}

func TestEnqueueAgentInputRefusesAQuestionAnswer(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	before, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "answer-1", Text: "Red",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER,
	}, writer)

	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), writer.errors[0].code)
	assert.Contains(t, writer.errors[0].message, "the worker creates question-answer inputs")
	require.Empty(t, writer.responses)
	after, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, before, after, "refusal must change no durable queue state")
}

func TestReadOnlyChildUserMessageIsRefusedBeforeQueueMutation(t *testing.T) {
	t.Parallel()
	for _, active := range []bool{false, true} {
		t.Run(fmt.Sprintf("active_%t", active), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			svc, dispatcher, _ := setupTestService(t)
			const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID: "readonly-parent", WorkingDir: t.TempDir(), AgentProvider: provider,
			}))
			childID, err := newTestRootOutputSink(t, svc.Output, "readonly-parent", provider).EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "readonly-spawn", ProviderChildKey: "native-child", Title: "native child"})
			require.NoError(t, err)
			if active {
				_, err = svc.InputQueue.TurnStarted(ctx, childID, false)
				require.NoError(t, err)
			}
			before, err := svc.InputQueue.Snapshot(ctx, childID)
			require.NoError(t, err)
			writer := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
				AgentId: childID, InputId: "refused-input", Text: "MUST_NOT_REACH_NATIVE_CHILD",
				Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
			}, writer)
			require.Len(t, writer.errors, 1)
			assert.Equal(t, int32(codes.InvalidArgument), writer.errors[0].code)
			assert.Equal(t, "invalid queued agent input: this agent does not accept that input", writer.errors[0].message)
			require.Empty(t, writer.responses)
			after, err := svc.InputQueue.Snapshot(ctx, childID)
			require.NoError(t, err)
			assert.Equal(t, before, after, "refusal must change no durable queue state")
			rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: childID, Seq: 0, Limit: 10})
			require.NoError(t, err)
			assert.Empty(t, rows, "the refused input must produce no native transcript")
		})
	}
}

func TestChildInputAdmissionKeepsSupportedMessagesAndControlFeedback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		provider leapmuxv1.AgentProvider
		kind     leapmuxv1.AgentInputKind
	}{
		{"supported_child_message", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE},
		{"readonly_child_control_feedback", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			svc, dispatcher, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID: "admission-parent", WorkingDir: t.TempDir(), AgentProvider: tc.provider,
			}))
			childID, err := newTestRootOutputSink(t, svc.Output, "admission-parent", tc.provider).EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "admission-spawn", ProviderChildKey: "native-child", Title: "native child"})
			require.NoError(t, err)
			_, err = svc.InputQueue.SetPaused(ctx, childID, true)
			require.NoError(t, err)
			writer := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
				AgentId: childID, InputId: "accepted-input", Text: "accepted native input", Kind: tc.kind,
			}, writer)
			require.Empty(t, writer.errors)
			response := decodeQueueResponse(t, writer, &leapmuxv1.EnqueueAgentInputResponse{})
			require.Len(t, response.GetSnapshot().GetItems(), 1)
			assert.Equal(t, "accepted-input", response.GetSnapshot().GetItems()[0].GetId())
			assert.Equal(t, tc.kind, response.GetSnapshot().GetItems()[0].GetKind())
		})
	}
}

func TestAgentInfoPublishesEffectiveSteeringCapability(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: workingDir,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	assert.Equal(t, queueHeadSteer, svc.agentToProto(&dbAgent, agentLiveness{running: true}, nil).GetQueuedInputDispatch())
	assert.Equal(t, queueHeadSteer, svc.buildAgentActiveStatus(&dbAgent, nil).GetQueuedInputDispatch())
	assert.Equal(t, queueHeadNone, svc.agentToProto(&dbAgent, agentLiveness{}, nil).GetQueuedInputDispatch(),
		"an agent that is not running has no turn for the head to join")
}

// TestAgentInfoPublishesEffectivePreemptionCapability mirrors the steering
// capability test for the interrupt-only providers: a running process that
// cannot steer gets Preempt, a steerable one keeps Steer, and an agent with no
// process gets neither.
func TestAgentInfoPublishesEffectivePreemptionCapability(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()
	for _, agentID := range []string{"steerable", "interrupt-only", "cold"} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: agentID, WorkingDir: workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
		}))
	}
	for _, agentID := range []string{"steerable", "interrupt-only"} {
		var err error
		if agentID == "steerable" {
			_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
				AgentID: agentID, WorkingDir: workingDir,
			}, newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD), claudetest.StartEcho)
		} else {
			_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
				AgentID: agentID, WorkingDir: workingDir,
			}, newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD), agenttest.NonSteerable(claudetest.StartSilent))
		}
		require.NoError(t, err)
		t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
	}

	steerable, err := svc.Queries.GetAgentByID(ctx, "steerable")
	require.NoError(t, err)
	assert.Equal(t, queueHeadSteer, svc.agentToProto(&steerable, agentLiveness{running: true}, nil).GetQueuedInputDispatch(),
		"a provider that steers keeps Steer and does not offer Preempt")

	interruptOnly, err := svc.Queries.GetAgentByID(ctx, "interrupt-only")
	require.NoError(t, err)
	assert.Equal(t, queueHeadPreempt, svc.agentToProto(&interruptOnly, agentLiveness{running: true}, nil).GetQueuedInputDispatch())
	assert.Equal(t, queueHeadPreempt, svc.buildAgentActiveStatus(&interruptOnly, nil).GetQueuedInputDispatch())

	cold, err := svc.Queries.GetAgentByID(ctx, "cold")
	require.NoError(t, err)
	assert.Equal(t, queueHeadNone, svc.agentToProto(&cold, agentLiveness{running: true}, nil).GetQueuedInputDispatch(),
		"an agent that owns no process has nothing to interrupt with")
	assert.Equal(t, queueHeadNone, svc.buildAgentActiveStatus(&cold, nil).GetQueuedInputDispatch())
}

// The output handler passes the row it holds and whether its status says the
// agent runs. A row with no running provider answers NONE, never UNSPECIFIED,
// whatever the status says: every full status change states one of the three
// values, and UNSPECIFIED is reserved for a partial change, where it means "no
// update".
func TestQueuedInputDispatchAnswersNoneForAnAgentWithNoProcess(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	for name, row := range map[string]*db.Agent{
		"an unknown agent": {ID: "no-such-agent"},
		"an empty id":      {},
		"an unknown child": {ID: "no-such-child", ParentAgentID: sql.NullString{String: "no-such-root", Valid: true}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, queueHeadNone, svc.queuedInputDispatch(row, true), "a status that says the agent runs")
			assert.Equal(t, queueHeadNone, svc.queuedInputDispatch(row, false), "a status that says the agent does not run")
		})
	}
}

// TestLiveStatusChangePublishesPreemptionCapability covers the LIVE pushes for
// the same reason the steering one does: the frontend applies
// queued_input_dispatch from every full status change, so a status built without
// the field turns the Preempt action off mid-session for an agent that has it.
func TestLiveStatusChangePublishesPreemptionCapability(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()
	const preemptAgentID = "preempt-agent"
	const coldAgentID = "cold-agent"
	for _, agentID := range []string{preemptAgentID, coldAgentID} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: agentID, WorkingDir: workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
		}))
	}
	preemptSink := newTestRootOutputSink(t, svc.Output, preemptAgentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD)
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: preemptAgentID, WorkingDir: workingDir,
	}, preemptSink, agenttest.NonSteerable(claudetest.StartSilent))
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(preemptAgentID) })
	coldSink := newTestRootOutputSink(t, svc.Output, coldAgentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD)

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	before := len(rec.snapshot())

	preemptSink.BroadcastStatusActive("session-preempt")
	coldSink.BroadcastStatusActive("session-cold")

	var preempt, cold *leapmuxv1.AgentStateLevel
	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot()[before:] {
			st := evt.GetStateUpdate().GetAgentState()
			if st == nil {
				continue
			}
			switch st.GetAgentId() {
			case preemptAgentID:
				preempt = st
			case coldAgentID:
				cold = st
			}
		}
		return preempt != nil && cold != nil
	}, inputQueueWait, 10*time.Millisecond)
	assert.Equal(t, queueHeadPreempt, preempt.GetQueuedInputDispatch(),
		"a live status turned the Preempt action off for an interrupt-only agent")
	assert.Equal(t, queueHeadNone, cold.GetQueuedInputDispatch(),
		"a live status offered Preempt for an agent that owns no process")
}

func TestPreemptQueuedAgentInputRPC(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
	}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: workingDir,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD), agenttest.NonSteerable(claudetest.StartSilent))
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

	// The mock provider reports no turn end of its own, so the head stays in place
	// after the interrupt and the RPC's answer is deterministic. The queue must NOT be
	// paused for that: a pause is precisely the state preemption has to refuse, and
	// using one here pinned the defect instead of the behaviour.
	_, err = svc.InputQueue.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "one", AgentID: "agent-1", Text: "one",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure, &leapmuxv1.PreemptQueuedAgentInputRequest{AgentId: "agent-1", InputId: "one"}, writer)
	response := decodeQueueResponse(t, writer, &leapmuxv1.PreemptQueuedAgentInputResponse{})
	require.NotNil(t, response.GetSnapshot())
	require.Len(t, response.GetSnapshot().GetItems(), 1)
	assert.Equal(t, "one", response.GetSnapshot().GetItems()[0].GetId())
	// The item stays queued: the cancelled turn's end is what dispatches it.
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, response.GetSnapshot().GetItems()[0].GetState())
}

// Preemption cancels the running turn and then waits for the ORDINARY turn-end drain
// to deliver. A paused queue refuses that drain, so the cancel destroys the turn and
// delivers nothing: the reader loses the turn AND the message, and sees no error.
func TestPreemptQueuedAgentInputRPCRefusesAPausedQueue(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
	}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: workingDir,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD), agenttest.NonSteerable(claudetest.StartSilent))
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

	_, err = svc.InputQueue.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "one", AgentID: "agent-1", Text: "one",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	// SetPaused leaves active_turn set, so this is a manual pause during a running
	// turn -- the state the offer used to answer true for.
	_, err = svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	snapshot, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.False(t, snapshot.Items[0].CanPreempt, "a paused queue offers no Preempt")

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure, &leapmuxv1.PreemptQueuedAgentInputRequest{AgentId: "agent-1", InputId: "one"}, writer)
	require.Len(t, writer.errors, 1, "the RPC refuses what the snapshot did not offer")
	assert.Equal(t, int32(codes.FailedPrecondition), writer.errors[0].code)
}

type countingNonSteerableAgent struct {
	agent.Agent
	interrupts *atomic.Int32
}

func (a countingNonSteerableAgent) Interrupt(agent.StopContext) error {
	a.interrupts.Add(1)
	return nil
}

func TestAdvanceAgentInputQueueRPCResumesAndPreemptsAtomically(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
	}))
	var interrupts atomic.Int32
	start := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		inner, err := claudetest.StartSilent(ctx, opts, sink)
		if err != nil {
			return nil, err
		}
		return countingNonSteerableAgent{Agent: inner, interrupts: &interrupts}, nil
	}
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: workingDir,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD), start)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

	_, err = svc.InputQueue.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "one", AgentID: "agent-1", Text: "one",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	_, err = svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure, &leapmuxv1.AdvanceAgentInputQueueRequest{AgentId: "agent-1"}, writer)
	response := decodeQueueResponse(t, writer, &leapmuxv1.AdvanceAgentInputQueueResponse{})
	require.NotNil(t, response.GetSnapshot())
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED, response.GetSnapshot().GetPauseReason())
	require.Len(t, response.GetSnapshot().GetItems(), 1)
	assert.Equal(t, "one", response.GetSnapshot().GetItems()[0].GetId())
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, response.GetSnapshot().GetItems()[0].GetState())
	assert.Equal(t, int32(1), interrupts.Load(), "atomic resume+preempt must interrupt the running turn")
}

func TestAdvanceAgentInputQueueRPCLeavesRecoveryPaused(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	starts := &recoveryStarts{prepareFor: func(int) func(int) error { return nil }}
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, starts.start)
	}
	const id = "advance-recovery-agent"
	seedRecoveryAgent(t, svc, id, "saved-thread")
	require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(id) })
	stale := starts.fake(0)
	stale.mu.Lock()
	stale.recoveryRequired = true
	stale.mu.Unlock()
	_, err := svc.InputQueue.SetPaused(ctx, id, true)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "one", AgentID: id, Text: "blocked",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure, &leapmuxv1.AdvanceAgentInputQueueRequest{AgentId: id}, writer)
	response := decodeQueueResponse(t, writer, &leapmuxv1.AdvanceAgentInputQueueResponse{})
	require.NotNil(t, response.GetSnapshot())
	require.NotNil(t, response.GetSnapshot().GetProcessRecovery())
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, response.GetSnapshot().GetPauseReason())
}

// TestLiveStatusChangePublishesSteeringCapability covers the LIVE pushes. The
// test above covers the initial read.
//
// The frontend applies queued_input_dispatch from EVERY full status change it
// receives. A status that the Worker builds without the field therefore reports
// UNSPECIFIED, which the frontend reads as NONE, and the Steer action disappears in the middle of a session for an agent that
// steers. buildStatusChange is the one builder every live ACTIVE push shares,
// so the capability hook that service.New wires must reach it.
func TestLiveStatusChangePublishesSteeringCapability(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const steeringAgentID = "steering-agent"
	const coldAgentID = "cold-agent"
	workingDir := t.TempDir()
	for _, agentID := range []string{steeringAgentID, coldAgentID} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: agentID, WorkingDir: workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
	}

	// A running Claude Code process steers, and an agent with no process cannot
	// -- the same split the test above uses.
	steeringSink := newTestRootOutputSink(t, svc.Output, steeringAgentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: steeringAgentID, WorkingDir: workingDir,
	}, steeringSink, claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(steeringAgentID) })
	coldSink := newTestRootOutputSink(t, svc.Output, coldAgentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	before := len(rec.snapshot())

	steeringSink.BroadcastStatusActive("session-steering")
	coldSink.BroadcastStatusActive("session-cold")

	var steering, cold *leapmuxv1.AgentStateLevel
	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot()[before:] {
			st := evt.GetStateUpdate().GetAgentState()
			if st == nil {
				continue
			}
			switch st.GetAgentId() {
			case steeringAgentID:
				steering = st
			case coldAgentID:
				cold = st
			}
		}
		return steering != nil && cold != nil
	}, inputQueueWait, 10*time.Millisecond)
	assert.Equal(t, queueHeadSteer, steering.GetQueuedInputDispatch(),
		"a live status for a steering agent turned the Steer action off")
	assert.Equal(t, queueHeadNone, cold.GetQueuedInputDispatch(),
		"a live status offered Steer for an agent that owns no process")
}

func TestCompactOperationFallsBackToProviderInputWhenNativeCompactionIsUnsupported(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: workingDir,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

	result, err := (&agentInputQueueAdapter{svc: svc}).Dispatch(inputqueue.DispatchItem{
		ID:      "compact",
		AgentID: "agent-1",
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT,
		Text:    "/compact",
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputStartedTurn, result.Disposition)
}

func TestAgentInputQueueEditReturnsDataAndReclassifiesHumanCommand(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher := setupInputQueueRPCService(t)
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	enqueueWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "input-1", Text: "hello",
		Kind:        leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Attachments: []*leapmuxv1.Attachment{{Filename: "note.txt", MimeType: "text/plain", Data: []byte("body")}},
	}, enqueueWriter)

	beginWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure, &leapmuxv1.BeginQueuedAgentInputEditRequest{
		AgentId: "agent-1", InputId: "input-1", ClientId: "browser-1",
	}, beginWriter)
	begin := decodeQueueResponse(t, beginWriter, &leapmuxv1.BeginQueuedAgentInputEditResponse{})
	require.Len(t, begin.GetAttachments(), 1)
	assert.Equal(t, []byte("body"), begin.GetAttachments()[0].GetData())
	assert.Equal(t, "hello", begin.GetText())

	updateWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, &leapmuxv1.UpdateQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "input-1", ClientId: "browser-1",
		ExpectedVersion: begin.GetSnapshot().GetItems()[0].GetVersion(), Text: " /summarize ",
	}, updateWriter)
	updated := decodeQueueResponse(t, updateWriter, &leapmuxv1.UpdateQueuedAgentInputResponse{})
	require.Len(t, updated.GetSnapshot().GetItems(), 1)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT, updated.GetSnapshot().GetItems()[0].GetKind())
	assert.Empty(t, updated.GetSnapshot().GetItems()[0].GetEditOwnerClientId())
}

func TestAgentInputQueueRejectsConflictingEnqueueRetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher := setupInputQueueRPCService(t)
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	for _, text := range []string{"first", "different"} {
		writer := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "stable-id", Text: text,
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		}, writer)
		if text == "different" {
			require.Len(t, writer.errors, 1)
			assert.Contains(t, writer.errors[0].message, "conflicts")
		} else {
			require.Empty(t, writer.errors)
		}
	}
}

// A retry of EnqueueAgentInput after DeleteQueuedAgentInput removed the input
// answers the queue without it, and queues nothing: `leapmux control agent
// send --request-id` reads that answer to tell a retry whose message someone
// removed. Another message under the same input id still conflicts.
func TestAgentInputQueueRetryOfARemovedInputQueuesNothing(t *testing.T) {
	t.Parallel()

	svc, dispatcher := setupInputQueueRPCService(t)
	_, err := svc.InputQueue.SetPaused(context.Background(), "agent-1", true)
	require.NoError(t, err)
	enqueue := func(text string) *testResponseWriter {
		writer := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "stable-id", Text: text,
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		}, writer)
		return writer
	}
	queued := decodeQueueResponse(t, enqueue("Run the release checklist"), &leapmuxv1.EnqueueAgentInputResponse{})
	require.Len(t, queued.GetSnapshot().GetItems(), 1)

	deleteWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure, &leapmuxv1.DeleteQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "stable-id",
	}, deleteWriter)
	removed := decodeQueueResponse(t, deleteWriter, &leapmuxv1.DeleteQueuedAgentInputResponse{})
	require.Empty(t, removed.GetSnapshot().GetItems())

	retried := decodeQueueResponse(t, enqueue("Run the release checklist"), &leapmuxv1.EnqueueAgentInputResponse{})
	assert.Empty(t, retried.GetSnapshot().GetItems(), "the retry leaves the removed input out of the queue")
	assert.Equal(t, removed.GetSnapshot().GetRevision(), retried.GetSnapshot().GetRevision(), "the retry changes nothing")

	conflicting := enqueue("Run the linter")
	require.Len(t, conflicting.errors, 1)
	assert.Contains(t, conflicting.errors[0].message, "conflicts")
}

// A retry of EnqueueAgentInput repeats the request that queued the input, so
// it matches the input after a browser edited it with
// UpdateQueuedAgentInput, and again after DeleteQueuedAgentInput removed the
// edited input. `leapmux control agent send --request-id` sends such a
// retry. A request that sends the edited text under the same input id is
// another request, and it conflicts.
func TestAgentInputQueueRetryAfterAnEditMatchesTheFirstRequest(t *testing.T) {
	t.Parallel()

	svc, dispatcher := setupInputQueueRPCService(t)
	_, err := svc.InputQueue.SetPaused(context.Background(), "agent-1", true)
	require.NoError(t, err)
	enqueue := func(text string) *testResponseWriter {
		writer := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "stable-id", Text: text,
			Kind:        leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
			Attachments: []*leapmuxv1.Attachment{{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("release notes")}},
		}, writer)
		return writer
	}
	const firstText, editedText = "Run the release checklist", "Run the release checklist, then tag the release"
	queued := decodeQueueResponse(t, enqueue(firstText), &leapmuxv1.EnqueueAgentInputResponse{})
	require.Len(t, queued.GetSnapshot().GetItems(), 1)

	beginWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure, &leapmuxv1.BeginQueuedAgentInputEditRequest{
		AgentId: "agent-1", InputId: "stable-id", ClientId: "browser-1",
	}, beginWriter)
	begin := decodeQueueResponse(t, beginWriter, &leapmuxv1.BeginQueuedAgentInputEditResponse{})
	updateWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, &leapmuxv1.UpdateQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "stable-id", ClientId: "browser-1",
		ExpectedVersion: begin.GetSnapshot().GetItems()[0].GetVersion(), Text: editedText,
	}, updateWriter)
	edited := decodeQueueResponse(t, updateWriter, &leapmuxv1.UpdateQueuedAgentInputResponse{})
	require.Len(t, edited.GetSnapshot().GetItems(), 1)

	retryWriter := enqueue(firstText)
	require.Empty(t, retryWriter.errors, "a retry of the first request matches the edited input")
	retried := decodeQueueResponse(t, retryWriter, &leapmuxv1.EnqueueAgentInputResponse{})
	assertQueueUnchanged(t, edited.GetSnapshot(), retried.GetSnapshot())
	require.Len(t, retried.GetSnapshot().GetItems(), 1)
	assert.Equal(t, editedText, retried.GetSnapshot().GetItems()[0].GetText(), "the queue keeps the edit")

	conflicting := enqueue(editedText)
	require.Len(t, conflicting.errors, 1, "the edited text under the same input id is another request")
	assert.Contains(t, conflicting.errors[0].message, "conflicts")

	deleteWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure, &leapmuxv1.DeleteQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "stable-id",
	}, deleteWriter)
	removed := decodeQueueResponse(t, deleteWriter, &leapmuxv1.DeleteQueuedAgentInputResponse{})
	require.Empty(t, removed.GetSnapshot().GetItems())
	retryWriter = enqueue(firstText)
	require.Empty(t, retryWriter.errors, "a retry of the first request matches the removed input")
	retried = decodeQueueResponse(t, retryWriter, &leapmuxv1.EnqueueAgentInputResponse{})
	assert.Empty(t, retried.GetSnapshot().GetItems(), "the retry leaves the removed input out of the queue")
	assert.Equal(t, removed.GetSnapshot().GetRevision(), retried.GetSnapshot().GetRevision(), "the retry changes nothing")
	conflicting = enqueue(editedText)
	require.Len(t, conflicting.errors, 1)
	assert.Contains(t, conflicting.errors[0].message, "conflicts")
}

func TestAgentProcessExitPausesRootAndChildQueues(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID: "child-1", ParentAgentID: sql.NullString{String: "root-1", Valid: true},
		SpawnSpanID: "spawn-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	for _, agentID := range []string{"root-1", "child-1"} {
		_, err := svc.InputQueue.SetPaused(ctx, agentID, false)
		require.NoError(t, err)
		_, err = svc.InputQueue.TurnStarted(ctx, agentID, true)
		require.NoError(t, err)
	}

	newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	svc.HandleAgentProcessExit(agent.ProcessExit{AgentID: "root-1", Err: assert.AnError, Stopped: false, Output: requireRootOutputSink(t, svc.Output, "root-1")})
	for _, agentID := range []string{"root-1", "child-1"} {
		snapshot, err := svc.InputQueue.Snapshot(ctx, agentID)
		require.NoError(t, err)
		assert.True(t, snapshot.Paused, agentID)
		assert.False(t, snapshot.ActiveTurn, agentID)
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, snapshot.PauseReason, agentID)
	}
}

func TestSendQueueErrorMapsSteeringStateToFailedPrecondition(t *testing.T) {
	t.Parallel()

	for _, queueErr := range []error{inputqueue.ErrTurnEnded, inputqueue.ErrSteeringState, inputqueue.ErrScheduled, inputqueue.ErrPlannedRestart} {
		writer := newTestWriter()
		assert.True(t, sendQueueError(writer, queueErr))
		require.Len(t, writer.rejections(), 1)
		assert.Equal(t, int32(codes.FailedPrecondition), writer.rejections()[0].code)
	}
}

func TestAgentInputQueueBroadcastsSnapshotToTwoClients(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	first := newTestWriter()
	second := newTestWriter()
	registerAgentWatch(svc, "browser-1", "agent-1", first)
	registerAgentWatch(svc, "browser-2", "agent-1", second)
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "input-1", AgentID: "agent-1", Text: "hello",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	for _, writer := range []*testResponseWriter{first, second} {
		require.Eventually(t, func() bool {
			for _, stream := range writer.streamsSnapshot() {
				event := decodeWatchAgentEvent(t, stream)
				snapshot := event.GetInputQueueChanged().GetSnapshot()
				if len(snapshot.GetItems()) == 1 && snapshot.GetItems()[0].GetId() == "input-1" {
					return true
				}
			}
			return false
		}, inputQueueWait, 10*time.Millisecond)
	}
}

func TestAgentInputQueuePublishesARevisionWithoutThePreviewToNotifyClients(t *testing.T) {
	t.Parallel()
	const agentID = "agent-1"
	svc, _, _ := setupTestService(t)
	full := newTestWriter()
	registerAgentWatch(svc, "browser", agentID, full)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	adapter := &agentInputQueueAdapter{svc: svc}
	adapter.QueueChanged(inputqueue.Snapshot{
		AgentID: agentID, Revision: 7,
		Items: []inputqueue.SnapshotItem{{TextPreview: "A queued message that requires a full subscription"}},
	})

	var revEvent *leapmuxv1.AgentInputQueueRevisionLevel
	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			if rev := evt.GetStateUpdate().GetAgentInputQueueRevision(); rev != nil && rev.GetAgentId() == agentID {
				revEvent = rev
				return true
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond)
	assert.Equal(t, agentID, revEvent.GetAgentId())
	assert.Equal(t, uint64(7), revEvent.GetRevision())

	var fullSnapshot *leapmuxv1.AgentInputQueueSnapshot
	for _, stream := range full.streamsSnapshot() {
		if changed := decodeWatchAgentEvent(t, stream).GetInputQueueChanged(); changed != nil {
			fullSnapshot = changed.GetSnapshot()
		}
	}
	require.Len(t, fullSnapshot.GetItems(), 1)
	assert.Equal(t, uint64(7), fullSnapshot.GetRevision())
	assert.Equal(t, "A queued message that requires a full subscription", fullSnapshot.GetItems()[0].GetText())
}

func TestQueuedClearStartsColdAgentOnlyOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	var starts atomic.Int32
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		starts.Add(1)
		return svc.Agents.StartAgentWith(ctx, opts, sink, claudetest.StartEcho)
	}
	t.Cleanup(func() { svc.Agents.StopAgent("agent-1") })

	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "clear-1", AgentID: "agent-1", Text: "/clear",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 0
	}, inputQueueWait, 10*time.Millisecond)
	assert.Equal(t, int32(1), starts.Load())
}

func TestQueuedClearCreatesBoundaryBeforeLaterInputRuns(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, writer := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	svc.startAgentFn = startWith(svc.Agents, claudetest.StartEcho)
	t.Cleanup(func() { svc.Agents.StopAgent("agent-1") })
	registerAgentWatch(svc, writer.channelID, "agent-1", writer)
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	for _, input := range []inputqueue.NewItem{
		{ID: "clear-1", AgentID: "agent-1", Text: "/clear", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT},
		{ID: "message-1", AgentID: "agent-1", Text: "after clear", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE},
	} {
		_, err := svc.InputQueue.Enqueue(ctx, input)
		require.NoError(t, err)
	}
	_, err = svc.InputQueue.SetPaused(ctx, "agent-1", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 0 && snapshot.ActiveTurn
	}, inputQueueWait, 10*time.Millisecond)

	messages, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, messages, 3)
	assert.Equal(t, "clear-1", messages[0].ID)
	boundary, err := messageToProto(&messages[1], leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, err)
	assert.Equal(t, []string{contracts.NotificationTypeContextCleared}, decodeMessageTypes(t, boundary))
	assert.Equal(t, "message-1", messages[2].ID)
	assert.Less(t, messages[0].Seq, messages[1].Seq)
	assert.Less(t, messages[1].Seq, messages[2].Seq)
	userIndex, boundaryIndex := -1, -1
	for index, stream := range writer.streamsSnapshot() {
		event := decodeWatchAgentEvent(t, stream)
		message := event.GetAgentMessage()
		if message == nil {
			continue
		}
		if message.GetId() == "clear-1" {
			userIndex = index
		}
		for _, messageType := range decodeMessageTypes(t, message) {
			if messageType == contracts.NotificationTypeContextCleared {
				boundaryIndex = index
			}
		}
	}
	require.NotEqual(t, -1, userIndex)
	require.NotEqual(t, -1, boundaryIndex)
	assert.Less(t, userIndex, boundaryIndex)
}

func TestQueuedClearFailureKeepsInputOutOfTranscript(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "clear-1", AgentID: "agent-1", Text: "/clear",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && snapshot.Paused && len(snapshot.Items) == 1 &&
			snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
	}, inputQueueWait, 10*time.Millisecond)
	messages, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	message, err := messageToProto(&messages[0], leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, err)
	assert.Equal(t, []string{contracts.NotificationTypeAgentError}, decodeMessageTypes(t, message))
}

// TestQueuedClearDropsTheClearedSession pins that a clear leaves no handle of
// the session that it cleared.
//
// A provider can state its new session only after the launch. Amp does: it
// states a new thread on the init line of the thread's first message. The
// stand-in launch here states no session, as Amp does until that message. The
// row must then hold no session at all. If the row kept the cleared session,
// the agent would report that session, and the next cold start would resume it
// and bring back the context that the reader cleared.
func TestQueuedClearDropsTheClearedSession(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "agent-1"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		AgentSessionID: "cleared-thread",
		ID:             agentID,
	}))
	_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
		ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:                 "message-1",
		AgentID:            agentID,
		Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:            []byte(`{"content":"keep this in the cleared thread"}`),
		CreatedAt:          sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	require.Equal(t, "cleared-thread", svc.resolveResumeSessionIDForAgent(agentID, requireAgentRow(t, svc, agentID)),
		"the setup must hold a session that a cold start resumes")

	var launches []string
	var launchesMu sync.Mutex
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		launchesMu.Lock()
		launches = append(launches, opts.Session.ResumeID())
		launchesMu.Unlock()
		return svc.Agents.StartAgentWith(ctx, opts, sink, claudetest.StartSilent)
	}
	t.Cleanup(func() { svc.Agents.StopAgent(agentID) })

	require.Empty(t, enqueueAndSettle(t, svc, agentID, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, "/clear"))

	launchesMu.Lock()
	assert.Equal(t, []string{""}, launches, "the clear must launch a fresh session")
	launchesMu.Unlock()
	row := requireAgentRow(t, svc, agentID)
	assert.Empty(t, row.AgentSessionID, "the row still holds the session that the clear ended")
	assert.Empty(t, row.PendingResumeSessionID)
	assert.Empty(t, svc.resolveResumeSessionIDForAgent(agentID, row),
		"a cold start after the clear resumes the session that the clear ended")
}

// TestQueuedClearKeepsTheSessionThatItsLaunchStates pins the order of the
// clear: it forgets the cleared session BEFORE the launch, so a launch that
// states its new session at once, as most providers do, keeps that session.
func TestQueuedClearKeepsTheSessionThatItsLaunchStates(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "agent-1"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		AgentSessionID: "cleared-thread",
		ID:             agentID,
	}))
	svc.startAgentFn = startWith(svc.Agents, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		started, err := claudetest.StartSilent(ctx, opts, sink)
		if err == nil {
			sink.UpdateSessionID("fresh-thread")
		}
		return started, err
	})
	t.Cleanup(func() { svc.Agents.StopAgent(agentID) })

	require.Empty(t, enqueueAndSettle(t, svc, agentID, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, "/clear"))

	assert.Equal(t, "fresh-thread", requireAgentRow(t, svc, agentID).AgentSessionID,
		"the clear must keep the session that its own launch stated")
}

// TestQueuedInputResumesTheSessionThatTheRowHoldsAfterTheJoin pins where queue
// dispatch resolves the session that its cold start resumes.
//
// The dispatch reads the agent row before it joins a startup that is in flight.
// That startup can change the stored session and still end with no process: a
// cold start whose provider reported a new session and then failed records no
// startup failure, so the dispatch makes its own cold start after the join.
// That start must resume the session that the row holds then. A session ID that
// the dispatch resolved before the join identifies the conversation as it was
// before the joined startup moved it.
func TestQueuedInputResumesTheSessionThatTheRowHoldsAfterTheJoin(t *testing.T) {
	t.Parallel()

	// Quartz controls the join timer. The trap proves that the dispatch read
	// the row and joined the cold start before that start moved the session.
	clock := testutil.NewQuartzMock(t)
	svc, _, _ := setupTestService(t, withClock(clock))
	t.Cleanup(func() { drainAllInFlight(svc) })
	ctx := testutil.DeadlineContext(t)
	joinTimer := clock.Trap().NewTimer(startupAwaitTimerTag)
	defer joinTimer.Close()
	seedOpenAgent(t, svc, "agent-1", true)

	const reported = "session-reported-by-the-joined-start"
	var launchMu sync.Mutex
	var resumeIDs []string
	firstLaunched := make(chan struct{})
	releaseFirst := make(chan struct{})
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		launchMu.Lock()
		resumeIDs = append(resumeIDs, opts.Session.ResumeID())
		first := len(resumeIDs) == 1
		launchMu.Unlock()
		if !first {
			return map[string]string{}, nil
		}
		close(firstLaunched)
		<-releaseFirst
		// The provider reports a new session in its handshake, and then the
		// start fails. A failed cold start records no startup failure.
		if err := svc.Queries.UpdateAgentSessionID(context.Background(), db.UpdateAgentSessionIDParams{
			ID: "agent-1", AgentSessionID: reported,
		}); err != nil {
			return nil, err
		}
		return nil, errors.New("the provider exited after its handshake")
	}
	launched := func() []string {
		launchMu.Lock()
		defer launchMu.Unlock()
		return append([]string(nil), resumeIDs...)
	}

	// A control request cold-starts the agent.
	coldStart := make(chan error, 1)
	go func() { coldStart <- svc.ensureAgentRunning("agent-1", resumeIfConversation, interactiveStart) }()
	select {
	case <-firstLaunched:
	case <-ctx.Done():
		require.FailNow(t, "the control request never launched the agent")
	}

	// A queued message reads the row and joins that cold start.
	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: newTestAgentInputID(), AgentID: "agent-1", Text: "hello",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	joinTimer.MustWait(ctx).MustRelease(ctx)

	close(releaseFirst)
	select {
	case err := <-coldStart:
		require.Error(t, err, "fixture check: the joined cold start must fail")
	case <-ctx.Done():
		require.FailNow(t, "the joined cold start never returned")
	}

	require.Eventually(t, func() bool { return len(launched()) == 2 }, inputQueueWait, 10*time.Millisecond,
		"the dispatch never made its own cold start after the joined one failed")
	assert.Equal(t, []string{"session-agent-1", reported}, launched(),
		"the dispatch resumed the session that it read before the join, not the one that the row holds now")
}

// TestQueuedFirstMessageToAnIdleAgentStartsAFreshSession pins the reason that
// queue dispatch needs no resume session resolved in advance.
//
// A session that holds no user message has no conversation to resume, and a
// provider refuses to resume it. The resolution asks HasUserMessages, so it
// must run before the user message lands. The queue writes the transcript row
// only after the dispatch returns, so a resolution inside ensureAgentRunning
// cannot count the message that it starts the agent for.
func TestQueuedFirstMessageToAnIdleAgentStartsAFreshSession(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	rec := newStartRecorder()
	rec.install(svc)
	// The row of a tab that was opened, started and never used: its provider
	// reported a session, and no message reached it.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-idle", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: "agent-idle", AgentSessionID: "session-idle",
	}))

	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: newTestAgentInputID(), AgentID: "agent-idle", Text: "hello",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(rec.ids()) == 1 }, inputQueueWait, 10*time.Millisecond,
		"the queued message never cold-started the agent")
	assert.Empty(t, rec.resumeFor("agent-idle"),
		"the cold start resumed a session that holds no conversation; the provider refuses that resume")
}

func TestChildSteerReturnsOwnerDeliveryError(t *testing.T) {
	t.Parallel()

	svc, _, childID, _ := setupChildAgentTest(t)
	_, err := (&agentInputQueueAdapter{svc: svc}).Steer(inputqueue.DispatchItem{
		ID: "input-1", AgentID: childID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "guide",
	})
	assert.ErrorIs(t, err, agent.ErrAgentNotFound)
}

func TestChildSteerPolicyReportsAnUnreadableRoute(t *testing.T) {
	t.Parallel()
	svc, _, childID, _ := setupChildAgentTest(t)
	require.NoError(t, svc.DB.Close())

	_, err := (&agentInputQueueAdapter{svc: svc}).SteerPolicy(childID)
	var delivery *inputqueue.DeliveryError
	require.ErrorAs(t, err, &delivery)
	assert.Equal(t, inputqueue.DispatchNotReady, delivery.Outcome)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT, delivery.PauseReason)
}

func TestChildQueuePublishesOnlyEffectiveSteeringCapability(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const rootID = "zcode-root"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: rootID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "zcode-span", ProviderChildKey: "zcode-child", Title: "read-only child"})
	require.NoError(t, err)
	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: rootID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
	}, sink, claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(rootID) })
	require.True(t, svc.Agents.SupportsSteering(rootID), "the mock root must expose regular steering")

	assert.False(t, (&agentInputQueueAdapter{svc: svc}).SupportsSteering(childID))
}

func TestClassifyQueueSteerErrorPreservesUncertainDelivery(t *testing.T) {
	t.Parallel()

	err := classifyQueueSteerError(fmt.Errorf("steer timed out: %w", agent.ErrDeliveryUncertain))
	assert.Equal(t, inputqueue.DispatchUncertain, dispatchOutcomeOf(t, err))
}

// A provider's refusal of one steer reaches the reader with its reason. A
// refused child operation states that the provider cannot do it.
func TestClassifyQueueSteerErrorKeepsTheReasonOfARefusal(t *testing.T) {
	t.Parallel()

	refusal := fmt.Errorf("%w: a steer to the probe needs text, so this input goes in the next turn", agent.ErrSteeringUnsupported)
	err := classifyQueueSteerError(refusal)
	require.ErrorIs(t, err, inputqueue.ErrSteeringUnsupported)
	assert.EqualError(t, err, refusal.Error())

	err = classifyQueueSteerError(agent.ErrSteeringUnsupported)
	require.ErrorIs(t, err, inputqueue.ErrSteeringUnsupported)
	assert.EqualError(t, err, "the agent cannot take this steer")

	err = classifyQueueSteerError(fmt.Errorf("steer the child: %w", agent.ErrChildOperationUnsupported))
	require.ErrorIs(t, err, inputqueue.ErrSteeringUnsupported)
	assert.EqualError(t, err, "the agent cannot take this steer: steer the child: agent provider does not support this subagent operation")
}

func TestClassifyQueueDeliveryErrorPreservesTheBusyTurnKind(t *testing.T) {
	t.Parallel()

	err := classifyQueueDeliveryError(&agent.AgentBusyError{
		Err:                 agent.ErrAgentBusy,
		ActiveTurnSteerable: true,
	})
	var deliveryErr *inputqueue.DeliveryError
	require.ErrorAs(t, err, &deliveryErr)
	assert.Equal(t, inputqueue.DispatchBusy, deliveryErr.Outcome)
	assert.True(t, deliveryErr.ActiveTurnSteerable)
}

// dispatchOutcomeOf reads the outcome a classified refusal carries. Every case
// goes through it rather than through errors.Is on a sentinel: the outcome is
// the queue's whole answer, so a test that matched only the CAUSE would pass
// while the queue did the wrong thing with it.
func dispatchOutcomeOf(t *testing.T, err error) inputqueue.DispatchOutcome {
	t.Helper()
	var deliveryErr *inputqueue.DeliveryError
	require.ErrorAs(t, err, &deliveryErr)
	return deliveryErr.Outcome
}

func TestAutoRetryProducersUseGeneratedQueueKinds(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	// Through the sink facet, exactly as a provider asks.
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.ScheduleUsageLimitRetry(time.Now().Add(time.Hour), []byte(`{"reset":"usage"}`))
	sink.ScheduleServerErrorRetry([]byte(`{"error":"overloaded"}`))

	snapshot, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 2)
	kinds := []leapmuxv1.AgentInputKind{snapshot.Items[0].Kind, snapshot.Items[1].Kind}
	assert.Contains(t, kinds, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT)
	assert.Contains(t, kinds, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR)
	expectedMessages := map[leapmuxv1.AgentInputKind]string{
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT:  "You were temporarily interrupted due to usage limit, but the usage limit has been cleared. Please continue working.",
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR: "You were temporarily interrupted due to an infra issue, but the infra issue is now gone. Please continue working.",
	}
	for _, item := range snapshot.Items {
		assert.NotEmpty(t, item.ScheduledAt, "a retry always carries its deadline")
		assert.Equal(t, expectedMessages[item.Kind], item.TextPreview)
	}

	// Each cancel removes its own kind only.
	sink.CancelServerErrorRetry()
	snapshot, err = svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, snapshot.Items[0].Kind)
	sink.CancelUsageLimitRetry(nil)
	snapshot, err = svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
}

// The goal command of the user reaches the agent as an ordinary user message, so
// it takes the user-message rail mark when the agent accepts it.
func TestAGoalCommandOfTheUserIsAUserMessage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	require.NoError(t, svc.enqueueGoalCommand(channel.Caller{}, "agent-1", "/goal finish the migration"))

	snapshot, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, snapshot.Items[0].Kind)
	assert.Equal(t, "/goal finish the migration", snapshot.Items[0].TextPreview)
}

func startGoalTextAgent(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{
		AgentID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}, newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
	require.NoError(t, svc.Agents.SendRawInput(agentID, agent.RawInput{Data: []byte(
		"{\"type\":\"system\",\"subtype\":\"init\",\"slash_commands\":[\"goal\"]}\n")}))
	require.Eventually(t, func() bool {
		return len(svc.Agents.SupportedGoalActions(agentID)) > 0
	}, inputQueueWait, 5*time.Millisecond)
}

// A text-route goal command enters the durable input queue. The local goal row
// changes only after the queue delivers the command.
func TestUpdateAgentGoalQueuesTextUntilDelivery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	startGoalTextAgent(t, svc, "agent-1")
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{
		AgentId:   "agent-1",
		Action:    leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_SET,
		Objective: "ship the release",
	}, writer)
	require.Empty(t, writer.rejections())
	snapshot, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, "/goal ship the release", snapshot.Items[0].TextPreview)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, snapshot.Items[0].Kind)
	before, err := svc.Output.LoadGoal(ctx, "agent-1")
	require.NoError(t, err)
	assert.Nil(t, before.Goal)

	_, err = svc.InputQueue.SetPaused(ctx, "agent-1", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		loaded, loadErr := svc.Output.LoadGoal(ctx, "agent-1")
		return loadErr == nil && loaded.Goal.GetObjective() == "ship the release"
	}, inputQueueWait, 5*time.Millisecond)
}

func TestUpdateAgentGoalReturnsTheQueueFullMessage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	startGoalTextAgent(t, svc, "agent-1")
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	for i := range inputqueue.MaxItems {
		_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
			ID: fmt.Sprintf("input-%d", i), AgentID: "agent-1", Text: "queued",
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		})
		require.NoError(t, err)
	}

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{
		AgentId: "agent-1", Action: leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_CLEAR,
	}, writer)
	rejections := writer.rejections()
	require.Len(t, rejections, 1)
	assert.Equal(t, int32(codes.InvalidArgument), rejections[0].code)
	assert.Equal(t, inputqueue.ErrQueueFull.Error(), rejections[0].message)
}

func TestUpdateAgentGoalRefusesASubagentWithoutEnqueueing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "root-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID: "child-1", ParentAgentID: sql.NullString{String: "root-1", Valid: true},
		SpawnSpanID: "spawn-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{
		AgentId: "child-1", Action: leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_SET,
		Objective: "child objective",
	}, writer)
	rejections := writer.rejections()
	require.Len(t, rejections, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), rejections[0].code)
	snapshot, err := svc.InputQueue.Snapshot(ctx, "child-1")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
}

func TestPlanExecutionProducerPreservesItsQueueSemantics(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	planPath := filepath.Join(t.TempDir(), "plan.md")
	require.NoError(t, os.WriteFile(planPath, []byte("# Safe plan\n"), 0o600))
	require.NoError(t, svc.Queries.UpdateAgentPlan(ctx, db.UpdateAgentPlanParams{
		ID: "agent-1", PlanFilePath: planPath, PlanTitle: "Safe plan",
	}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	message, err := svc.freshContextPlanMessage("agent-1", "# Safe plan\n")
	require.NoError(t, err)
	require.NoError(t, svc.enqueuePlanExecution("agent-1", message, "acceptEdits", "plan-execution"))

	snapshot, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	item := snapshot.Items[0]
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION, item.Kind)
	assert.Equal(t, "acceptEdits", item.TargetMode)
	assert.True(t, item.PrepareContext)
	assert.Contains(t, item.TextPreview, "# Safe plan")
}

// The accepted input's live row must carry the same passthrough span column
// that the persisted row holds. Without it the bubble renders with no bars
// now, and grows them after a tab switch or a reload, because those paths read
// the database row instead of this broadcast.
func TestAcceptedTranscriptProtoCarriesTheSpanColumn(t *testing.T) {
	t.Parallel()

	message := acceptedTranscriptProto(inputqueue.AcceptedTranscript{
		ID: "input-1", AgentID: "agent-1", Seq: 7, SpanLines: `[{"color":3}]`,
		LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
	})
	assert.Equal(t, `[{"color":3}]`, message.GetSpanLines())
	assert.Equal(t, int64(7), message.GetSeq())
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, message.GetSource())
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, message.GetLandmarkKind())
}

// A snapshot the store did not build still cannot exceed the channel budget.
// The store truncates in SQL, so this cap never fires in production; it is the
// guard at the wire boundary, where an oversize message disconnects every
// watcher instead of showing a long message.
func TestQueueSnapshotProtoCapsAnUntruncatedItem(t *testing.T) {
	t.Parallel()

	snapshot := queueSnapshotProto(inputqueue.Snapshot{
		AgentID: "agent-1",
		Items: []inputqueue.SnapshotItem{
			{ID: "one", AgentID: "agent-1", TextPreview: strings.Repeat("x", inputqueue.MaxItemBytes)},
		},
	})
	require.Len(t, snapshot.GetItems(), 1)
	assert.LessOrEqual(t, len(snapshot.GetItems()[0].GetText()), inputqueue.SnapshotTextPreviewBytes+len("…"))
}

// The Worker-computed head flags reach the wire unchanged, each on its own item.
func TestQueueSnapshotProtoCarriesTheHeadFlags(t *testing.T) {
	t.Parallel()

	item := func(id string) inputqueue.SnapshotItem {
		return inputqueue.SnapshotItem{ID: id, AgentID: "agent-1"}
	}
	head := item("head")
	head.DispatchesNow = true
	head.CanSteer = true
	snapshot := queueSnapshotProto(inputqueue.Snapshot{AgentID: "agent-1", Items: []inputqueue.SnapshotItem{head, item("behind")}})
	require.Len(t, snapshot.GetItems(), 2)
	assert.True(t, snapshot.GetItems()[0].GetDispatchesNow())
	assert.True(t, snapshot.GetItems()[0].GetCanSteer())
	assert.False(t, snapshot.GetItems()[1].GetDispatchesNow())
}

// A process that exits between the readiness test and the write never received
// the input. The manager resolves the provider before it writes, so
// ErrAgentNotFound always means "not delivered" -- the item returns to the
// queue instead of becoming a permanent failure the user must retry by hand.
func TestClassifyQueueDeliveryErrorRequeuesAVanishedProcess(t *testing.T) {
	t.Parallel()

	err := classifyQueueDeliveryError(fmt.Errorf("send: %w", agent.ErrAgentNotFound))
	assert.Equal(t, inputqueue.DispatchNotReady, dispatchOutcomeOf(t, err))
	assert.ErrorIs(t, err, agent.ErrAgentNotFound)
}

func TestClassifyQueueDeliveryErrorKeepsTheQueueOpenForABusyAgent(t *testing.T) {
	t.Parallel()

	// A busy agent works, and its turn end releases the item. Pausing there
	// stopped a healthy queue on the outcome its own contract calls transient,
	// and only the user could start it again.
	err := classifyQueueDeliveryError(fmt.Errorf("send: %w", agent.ErrAgentBusy))
	assert.Equal(t, inputqueue.DispatchBusy, dispatchOutcomeOf(t, err),
		"a busy agent needs no state change, so the queue must not pause for one")
	assert.ErrorIs(t, err, agent.ErrAgentBusy, "and the cause still reaches the user")
}

// startEchoAgent registers a mock Claude Code process for agentID. The mock is
// a `cat`, so every frame the Worker writes to its stdin comes back as agent
// output: a control_request the Worker sends therefore lands in the
// control_requests table. That is how a test observes that a frame REACHED the
// process.
//
// `cat` returns no control_response, so a caller that waits for one waits the
// full APITimeout. The short timeout below caps that wait. It does not change
// what the process received.
func startEchoAgent(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	startMockAgent(t, svc, agentID, startWith(svc.Agents, claudetest.StartEcho))
}

// startRecordingEchoAgent is startEchoAgent whose echo is observed through a
// recorder on the sink rather than through the control_requests table.
//
// The raw stop path withdraws the stopped turn's pending control requests the
// moment its interrupt is delivered, and the withdrawal is a DELETE by agent id.
// An echo landing in the window between that delivery and the withdrawal is
// deleted with the rest, so a test that reads the table races the very stop it
// sent and loses on the wrong scheduling. The recorder sees the request the
// reader goroutine published BEFORE any withdrawal can reach it, which is the
// same fact -- the process echoed the frame -- stated without the race.
func startRecordingEchoAgent(t *testing.T, svc *Service, agentID string) *controlRequestRecorder {
	t.Helper()
	recorder := &controlRequestRecorder{}
	startMockAgentWrappingSink(t, svc, agentID, startWith(svc.Agents, claudetest.StartEcho), func(sink agent.ProviderServices) agent.ProviderServices {
		recorder.ProviderServices = sink
		return recorder
	})
	return recorder
}

// controlRequestRecorder wraps an agent's sink and records every control request
// its process published. Embedding the interface keeps every other facet
// forwarding to the wrapped sink.
type controlRequestRecorder struct {
	agent.ProviderServices

	mu        sync.Mutex
	published []agent.ControlRequest
}

// PublishControlRequest records the request, then forwards it. Recording first
// is the point: the underlying store write is what a stop's withdrawal deletes,
// and the recorder must not depend on it having survived.
func (r *controlRequestRecorder) PublishControlRequest(request agent.ControlRequest) error {
	r.mu.Lock()
	r.published = append(r.published, request)
	r.mu.Unlock()
	return r.ProviderServices.PublishControlRequest(request)
}

// requests returns the control requests published so far.
func (r *controlRequestRecorder) requests() []agent.ControlRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.published)
}

// startSilentAgent is startEchoAgent with a mock that writes nothing back. A
// case that reads the derived activity state needs it; see claudetest.StartSilent
// for the artifact the echo leaves behind.
func startSilentAgent(t *testing.T, svc *Service, agentID string) agent.ProviderServices {
	t.Helper()
	return startMockAgent(t, svc, agentID, startWith(svc.Agents, claudetest.StartSilent))
}

func startMockAgent(
	t *testing.T,
	svc *Service,
	agentID string,
	start func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error),
) agent.ProviderServices {
	t.Helper()
	return startMockAgentWrappingSink(t, svc, agentID, start, nil)
}

// startMockAgentWrappingSink is startMockAgent with the sink passed through
// wrap first, so a test can interpose an observer on one facet.
func startMockAgentWrappingSink(
	t *testing.T,
	svc *Service,
	agentID string,
	start func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error),
	wrap func(agent.ProviderServices) agent.ProviderServices,
) agent.ProviderServices {
	t.Helper()
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID: agentID, WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	if wrap != nil {
		sink = wrap(sink)
	}
	_, err := start(context.Background(), agent.Options{
		AgentID: agentID, WorkingDir: workingDir, APITimeout: 200 * time.Millisecond,
	}, sink)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
	return sink
}

// requireInterruptReachedAgent waits until the agent process echoed an
// interrupt control_request back, which the sink stores.
func requireInterruptReachedAgent(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		rows, err := svc.Output.ListControlRequests(context.Background(), agentID)
		if err != nil {
			return false
		}
		for i := range rows {
			if strings.Contains(string(rows[i].Payload), `"subtype":"interrupt"`) {
				return true
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond, "the interrupt never reached the agent process")
}

// stopInputQueue stops the queue manager, so every later queue write returns
// ErrManagerStopped -- the same refusal a database error produces on the pause
// that a stop path runs first.
func stopInputQueue(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	<-svc.InputQueue.Stop()
	_, err := svc.InputQueue.Pause(context.Background(), agentID,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED)
	require.ErrorIs(t, err, inputqueue.ErrManagerStopped,
		"fixture check: the pause the handler runs must fail")
}

// TestInterruptAgentRunsWhenTheQueuePauseFails pins that a stop never depends
// on a bookkeeping write.
//
// InterruptAgent pauses the input queue before it interrupts, so the queue does
// not dispatch the next item into a turn the user just stopped. That pause is
// bookkeeping. A database error or a stopping queue refuses it, and the
// interrupt must still reach the agent: a queue that dispatches one more item
// is a condition the user can correct, and an agent that the user cannot stop
// is not.
//
// The RPC waits for an interrupt acknowledgment, and the cat fixture sends none.
// The caller must receive that control timeout after the signal reaches the process.
// The refused queue pause must not replace the provider's error. The raw-frame
// test below covers the stop path that waits for no answer.
func TestInterruptAgentRunsWhenTheQueuePauseFails(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	startEchoAgent(t, svc, "agent-1")
	stopInputQueue(t, svc, "agent-1")

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: "agent-1"}, writer)

	requireInterruptReachedAgent(t, svc, "agent-1")
	failures := writer.rejections()
	require.Len(t, failures, 1)
	assert.Equal(t, int32(codes.Internal), failures[0].code)
	assert.Contains(t, failures[0].message, "timeout waiting for agent to respond")
	assert.NotContains(t, failures[0].message, "pause agent input queue")
}

// TestInterruptAgentEscalatesWhenTheProviderProvesItsStopIgnored pins the
// second-press escalation.
//
// The branch is reached through the Manager's capability probe alone -- the
// running provider states that an earlier stop was accepted and changed
// nothing -- so the handler carries no provider enum. What the press then does
// is replace the process (the only stop a provider in that state answers to)
// while resuming the SAME session, and set no stop-pause of its own: the
// planned-restart guard owns the swap's window, and the queue must stand open
// behind it for the input that follows.
func TestInterruptAgentEscalatesWhenTheProviderProvesItsStopIgnored(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	const agentID = "agent-escalate"
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, Resumed: 1,
	}))
	// A stored session the row was RESUMED from is what the replacement must
	// resume in turn -- the fact that keeps the conversation across a forced
	// stop instead of resetting it.
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: agentID, AgentSessionID: "sess-stored",
	}))
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: agentID, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
		WorkingDir: workingDir, APITimeout: 200 * time.Millisecond,
	}, sink, agenttest.IgnoredStop(claudetest.StartSilent))
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })

	var restartOpts []agent.Options
	svc.startAgentFn = mockAgentStarter(t, svc, func(opts agent.Options) { restartOpts = append(restartOpts, opts) })

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: agentID}, writer)

	require.Empty(t, writer.rejections(), "the escalated press is a successful stop")
	require.Len(t, restartOpts, 1, "the press replaced the process once")
	assert.Equal(t, "sess-stored", restartOpts[0].Session.ResumeID(),
		"the replacement resumes the session the row holds")
	assert.True(t, svc.Agents.HasAgent(agentID), "a completed escalation leaves a running agent")

	snapshot, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.False(t, snapshot.Paused,
		"the escalation sets no stop-pause of its own; the queue stands open for the input that follows")
}

// TestRawInterruptFramePublishesTheStop pins the half of a stop the reader
// actually sees.
//
// Every provider answers a stop with a round trip, and its turn flag reads
// WORKING until that answer lands. So the press itself has to drop the
// indicator; waiting for the provider left the spinner and the Interrupt button
// on screen for the whole round trip, which invites a second press.
//
// The raw frame is the stop path that waits for no answer, so the delivery here
// SUCCEEDS and the published stop stands. The InterruptAgent RPC reaches the
// same two calls in the same order; what it adds is the wait, and the case below
// covers the refusal that wait can end in.
func TestRawInterruptFramePublishesTheStop(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	startSilentAgent(t, svc, "agent-1")
	svc.Output.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
		AgentId: "agent-1",
		Content: `{"type":"control_request","request_id":"raw-interrupt-1","request":{"subtype":"interrupt"}}`,
	}, writer)

	require.Empty(t, writer.rejections())
	// The provider reported no turn end -- the mock reports nothing at all -- so
	// the turn flag still says WORKING. The stop is what the tab reads.
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State,
		"the press, not the provider's answer, is what drops the indicator")
}

// The other half. A stop the worker could not deliver leaves the agent running
// whatever it was running, so the indicator and the Interrupt button belong back
// on screen -- hiding the button on a runaway agent is the one failure it exists
// to prevent.
//
// The mock answers no interrupt, so this call ends on the control timeout, which
// is the refusal the caller reads as "not running".
func TestInterruptAgentPutsTheIndicatorBackWhenTheStopIsRefused(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	startSilentAgent(t, svc, "agent-1")
	svc.Output.setTurnActive("agent-1", "agent-1", true)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: "agent-1"}, writer)

	require.NotEmpty(t, writer.rejections(), "the control timeout is a refused stop")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State,
		"the turn never stopped, so the tab must not read idle")
}

// TestInterruptAgentCancelsTheRequestsTheTurnWasBlockedOn pins what a stop does to a
// question nobody answered.
//
// A permission request is part of the turn that asked it. Four providers were measured
// blocked on one, and an interrupt there stopped the turn and left the card asking: the
// reader kept a live-looking question about a turn that had already ended, and the
// answer had nowhere to go.
func TestInterruptAgentCancelsTheRequestsTheTurnWasBlockedOn(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	startEchoAgent(t, svc, "agent-1")
	sink := svc.Output.sinkForAgent("agent-1")
	require.NotNil(t, sink)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "request-1",
		Payload:   []byte(`{"type":"control_request","request_id":"request-1","request":{"subtype":"can_use_tool"}}`),
	}))

	// The raw frame is the stop path that waits for no answer, so the stop it sends is
	// DELIVERED rather than merely attempted. That is the bar the cancel runs behind.
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
		AgentId: "agent-1",
		Content: `{"type":"control_request","request_id":"raw-interrupt-1","request":{"subtype":"interrupt"}}`,
	}, writer)
	assert.Empty(t, writer.rejections())

	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "request-1")
}

// TestRawInterruptFrameRunsWhenTheQueuePauseFails is the same rule on the
// second stop path. SendAgentRawMessage forwards a provider-shaped frame, and
// it runs the same pause when that frame is an interrupt, so it must survive
// the refused pause too. Here the caller reads a plain success, because the
// forward waits for no answer of its own.
//
// The echo is read through the recorder rather than the control_requests table
// (see startRecordingEchoAgent): this stop path delivers and then withdraws the
// turn's pending requests, and a table read races that withdrawal -- the same
// scheduling lottery on every run, lost often enough to fail CI.
func TestRawInterruptFrameRunsWhenTheQueuePauseFails(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	recorder := startRecordingEchoAgent(t, svc, "agent-1")
	stopInputQueue(t, svc, "agent-1")

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
		AgentId: "agent-1",
		Content: `{"type":"control_request","request_id":"raw-interrupt-1","request":{"subtype":"interrupt"}}`,
	}, writer)

	assert.Empty(t, writer.rejections(), "a refused pause must not refuse the stop")
	assert.Len(t, writer.responses, 1)
	var echoed []agent.ControlRequest
	require.Eventually(t, func() bool {
		echoed = recorder.requests()
		return len(echoed) > 0
	}, inputQueueWait, 10*time.Millisecond, "the interrupt never reached the agent process")
	require.Len(t, echoed, 1)
	assert.Equal(t, "raw-interrupt-1", echoed[0].RequestID,
		"the agent received a frame with a different request id")
	assert.Contains(t, string(echoed[0].Payload), `"subtype":"interrupt"`)
}

// TestDispatchRefusesAnAgentThatFailedToStartInMemory pins the FIRST of the two
// startup checks in the queue's dispatcher.
//
// persistAgentStartupError only logs when its write fails, so the registry can
// hold STARTUP_FAILED while the startup_error column stays empty. The persisted
// check alone would then dispatch into an agent that never came up: the
// dispatch starts a fresh process for a startup that already failed, and the
// user gets the same failure once per queued item.
func TestDispatchRefusesAnAgentThatFailedToStartInMemory(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const failedAgentID = "failed-agent"
	const healthyAgentID = "healthy-agent"
	startEchoAgent(t, svc, failedAgentID)
	startEchoAgent(t, svc, healthyAgentID)

	handle := beginForTest(t, &svc.AgentStartup.startupCore, failedAgentID)
	require.NotNil(t, handle)
	svc.AgentStartup.fail(handle, "claude: command not found")
	status, _, _, tracked := svc.AgentStartup.status(failedAgentID)
	require.True(t, tracked)
	require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, status)
	dbAgent, err := svc.Queries.GetAgentByID(ctx, failedAgentID)
	require.NoError(t, err)
	require.Empty(t, dbAgent.StartupError,
		"fixture check: only the in-memory check can refuse this dispatch")

	adapter := &agentInputQueueAdapter{svc: svc}
	result, err := adapter.Dispatch(inputqueue.DispatchItem{
		ID:      newTestAgentInputID(),
		AgentID: failedAgentID,
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text:    "hello",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "agent failed to start")
	assert.Zero(t, result.InputDelivery, "a refused dispatch must claim no turn")

	// The same fixture without the failed startup delivers, so the refusal
	// above comes from the registry and not from the process the test started.
	healthy, err := adapter.Dispatch(inputqueue.DispatchItem{
		ID:      newTestAgentInputID(),
		AgentID: healthyAgentID,
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text:    "hello",
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputStartedTurn, healthy.Disposition)
}

// A one-word objective that equals a clear word would reach the CLI as a clear.
// The RPC refuses it, and queues nothing: a success here would close the dialog
// and then show an empty card, with no error anywhere to explain it.
func TestUpdateAgentGoalRefusesAnObjectiveThatClears(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	startGoalTextAgent(t, svc, "agent-1")

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{
		AgentId:   "agent-1",
		Action:    leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_SET,
		Objective: "reset",
	}, writer)

	rejections := writer.rejections()
	require.Len(t, rejections, 1)
	assert.Equal(t, int32(codes.InvalidArgument), rejections[0].code)
	snapshot, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items, "a refused objective queues nothing")
}

// The message carries the exact plan. It points at the saved file only while that file holds the
// same plan.
func TestFreshContextPlanMessageCarriesThePlanAndItsFile(t *testing.T) {
	t.Parallel()
	const plan = "  # Approved plan\n\nKeep the exact content.\n"
	for name, tc := range map[string]struct {
		saved     string
		wantsPath bool
	}{
		"the saved plan": {saved: plan, wantsPath: true}, "another saved plan": {saved: "# Next plan"}, "no saved plan": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(),
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
			}))
			newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE).UpdatePlan([]byte(tc.saved), leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, "Plan")
			message, err := svc.freshContextPlanMessage("agent-1", plan)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(message, "Execute the following plan:\n\n---\n\n"+plan), message)
			assert.Equal(t, tc.wantsPath, strings.Contains(message, "The plan is stored at "+requireAgentRow(t, svc, "agent-1").PlanFilePath+"."), message)
		})
	}
}

// A fresh context holds nothing but the plan. Without the text of the plan, the agent would work
// on a guess, so the message must not exist.
func TestFreshContextPlanMessageRefusesABlankPlan(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	for _, plan := range []string{"", " \n\t"} {
		_, err := svc.freshContextPlanMessage("agent-1", plan)
		require.ErrorIs(t, err, errPlanNotSaved)
	}
}

// An approval's answer row reaches COMPLETED only after processControlAnswer
// records the delivery, and enqueuePlanExecution inserts the input BEFORE that.
// So the queue can drain the input while its answer is still PENDING. Marking it
// FAILED there makes the user retry by hand what the NotifyDependencyReady of
// finalizeControlResponse resumes on its own moments later.
func TestControlInputWaitsForAnApprovalThatIsStillPending(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	startEchoAgent(t, svc, "agent-1")
	err := dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "request", ClaimToken: "claim", State: storedStatePending,
		AgentSessionID: "session-1", InputID: "feedback-input", FollowUp: "feedback", FollowUpKind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK,
	})
	require.NoError(t, err)
	item := inputqueue.DispatchItem{
		ID:      "feedback-input",
		AgentID: "agent-1",
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK,
		Text:    "feedback",
	}
	adapter := &agentInputQueueAdapter{svc: svc}
	for _, tc := range []struct {
		name     string
		dispatch func(inputqueue.DispatchItem) (inputqueue.DispatchResult, error)
	}{
		{"Dispatch", adapter.Dispatch},
		{"Steer", adapter.Steer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.dispatch(item)
			var refusal *inputqueue.DeliveryError
			require.ErrorAs(t, err, &refusal)
			assert.Equal(t, inputqueue.DispatchNotReady, refusal.Outcome,
				"the queue must requeue and pause rather than fail the item")
			assert.ErrorContains(t, err, "approval is not recorded yet")
		})
	}
}

// classifyQueueDeliveryError must not re-wrap a refusal that already carries its
// outcome: queueDispatchOutcome reads the CAUSE, and answers DispatchFailed for
// every cause it does not recognize.
func TestClassifyQueueDeliveryErrorKeepsAStatedOutcome(t *testing.T) {
	t.Parallel()
	stated := &inputqueue.DeliveryError{Err: errors.New("still starting"), Outcome: inputqueue.DispatchNotReady}
	for _, err := range []error{stated, fmt.Errorf("dispatch: %w", stated)} {
		classified := classifyQueueDeliveryError(err)
		var refusal *inputqueue.DeliveryError
		require.ErrorAs(t, classified, &refusal)
		assert.Equal(t, inputqueue.DispatchNotReady, refusal.Outcome)
	}
	var fresh *inputqueue.DeliveryError
	require.ErrorAs(t, classifyQueueDeliveryError(agent.ErrAgentBusy), &fresh)
	assert.Equal(t, inputqueue.DispatchBusy, fresh.Outcome)
}

// A read of the worker's OWN store that fails never reached the provider, so the
// input is as undelivered as it was before. Failing it permanently makes the
// reader retype what a retry would have sent.
func TestQueueReadErrorClassifiesAStoreFaultAsNotReady(t *testing.T) {
	t.Parallel()

	err := queueReadError(errors.New("database is closed"))
	var delivery *inputqueue.DeliveryError
	require.ErrorAs(t, err, &delivery)
	assert.Equal(t, inputqueue.DispatchNotReady, delivery.Outcome)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT, delivery.PauseReason,
		"AGENT_STOPPED would tell the reader the agent stopped, which a database error did not")
}

// A MISSING row is permanent. The agents row cascades its queue items and its
// queue state, so this says the item's own agent is gone and no later read brings
// it back -- treating it as transient would pause the queue forever.
func TestQueueReadErrorLeavesAMissingRowPermanent(t *testing.T) {
	t.Parallel()

	err := queueReadError(sql.ErrNoRows)
	var delivery *inputqueue.DeliveryError
	assert.Error(t, err)
	assert.NotErrorAs(t, err, &delivery, "a missing row must not become a transient delivery error")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// The classification must reach every store read on the dispatch path, not just
// the one helper that carries it.
//
// queueReadError's own doc claims "ONE rule at the boundary, so a read added to
// either path inherits it". It was applied BY HAND at four sites and missed five
// more, and three of those failed the reader's typed message PERMANENTLY for a
// database error that never reached the provider. These pin the two reads the
// helper now owns: the agent row, and the control responses that claim an input.
func TestDispatchClassifiesAStoreFaultRatherThanFailingTheInput(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	// The store itself fails, which is what tells a transient fault apart from a
	// missing row: a missing row is permanent, a closed database is not.
	require.NoError(t, svc.DB.Close())

	_, err := (&agentInputQueueAdapter{svc: svc}).Dispatch(inputqueue.DispatchItem{
		ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "one",
	})
	var delivery *inputqueue.DeliveryError
	require.ErrorAs(t, err, &delivery)
	assert.Equal(t, inputqueue.DispatchNotReady, delivery.Outcome,
		"a read that never reached the provider leaves the input as undelivered as it was")
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT,
		delivery.PauseReason,
		"AGENT_STOPPED is the default an unset reason falls back to, and it is false for a database error")
}

// resolveControlInput reads the control responses that claim this input. Its own
// comment states that every error there is a store fault -- the query is `:many`,
// so a missing row gives an empty slice and cannot produce sql.ErrNoRows -- yet it
// wrapped them with notReadyInput, which leaves the pause reason unset and lands on
// the AGENT_STOPPED fallback.
func TestResolveControlInputStatesAStoreFaultAsItsPauseReason(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	require.NoError(t, svc.DB.Close())

	_, err = svc.resolveControlInput(inputqueue.DispatchItem{
		ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		Text: "one",
	}, dbAgent)
	var delivery *inputqueue.DeliveryError
	require.ErrorAs(t, err, &delivery)
	assert.Equal(t, inputqueue.DispatchNotReady, delivery.Outcome)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT,
		delivery.PauseReason)
}

// newRequeueFixture creates a ZCode agent and the output sink through which
// its provider hands an input back. The queue is not paused, because no steer
// goes through a pause: a test that steers starts an active turn, which holds
// each queued message until the test steers it.
func newRequeueFixture(t *testing.T) (*Service, agent.ProviderServices) {
	t.Helper()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
	}))
	return svc, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
}

type echoSinkAgent struct{ agenttest.IdleAgent }

func (*echoSinkAgent) SteerInput(agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputDelivery{Disposition: agent.InputPendingEcho}, nil
}
func (*echoSinkAgent) SupportsSteering() bool                   { return true }
func (*echoSinkAgent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }
func (*echoSinkAgent) SteerSurvivesTurnEnd() bool               { return true }

func newSteerEchoServiceFixture(t *testing.T) (*Service, agent.ProviderServices) {
	t.Helper()
	svc, sink := newRequeueFixture(t)
	svc.Agents.PutAgentForTest("agent-1", &echoSinkAgent{})
	_, err := svc.InputQueue.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{
		ID: "steer-1", AgentID: "agent-1", Text: "Read this once", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	snapshot, err := svc.InputQueue.Steer(t.Context(), "agent-1", "steer-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	require.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
	return svc, sink
}

func TestReportSteersEchoedWritesTheSteerRowThroughTheQueue(t *testing.T) {
	t.Parallel()
	svc, sink := newSteerEchoServiceFixture(t)
	sink.ReportSteersEchoed(1)
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "steer-1", rows[0].ID)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
}

func TestReportSteersDroppedRequeuesWithoutARow(t *testing.T) {
	t.Parallel()
	svc, sink := newSteerEchoServiceFixture(t)
	sink.ReportSteersDropped(1)
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestHandleAgentProcessExitResolvesUnechoedSteers(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		svc, _ := newSteerEchoServiceFixture(t)
		_, err := svc.InputQueue.SetPaused(t.Context(), "agent-1", false)
		require.NoError(t, err)
		svc.HandleAgentProcessExit(agent.ProcessExit{AgentID: "agent-1", Err: nil, Stopped: stopped, Output: requireRootOutputSink(t, svc.Output, "agent-1")})
		svc.Output.WaitActivityRefreshes()
		snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
		require.NoError(t, err)
		assert.True(t, snapshot.Paused)
		assert.False(t, snapshot.ActiveTurn)
		require.Len(t, snapshot.Items, 1)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[0].State)
	}
}

func TestChildSinkIgnoresSteerEchoes(t *testing.T) {
	t.Parallel()
	svc, sink := newSteerEchoServiceFixture(t)
	child := sink.ChildSink("child-1")
	child.ReportSteersEchoed(1)
	child.ReportSteersDropped(1)
	child.ReportSteersUncertain(1)
	var attemptID string
	require.NoError(t, svc.DB.QueryRowContext(t.Context(),
		"SELECT steer_attempt_id FROM agent_input_queue_items WHERE agent_id = ? AND id = ?", "agent-1", "steer-1").Scan(&attemptID))
	require.NotEmpty(t, attemptID)
	require.NoError(t, agent.RetainSteerResolution(child, agent.SteerResolution{
		InputID: "steer-1", AttemptID: attemptID, Outcome: agent.SteerOutcomeEchoed,
		Receipt: agent.NativeInputReceipt{SessionID: "child-session", InputID: "command", TurnID: "child-turn"},
	}))
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
}

func TestOrderedSteerEchoKeepsTheSpansAtTheEcho(t *testing.T) {
	t.Parallel()
	svc, sink := newSteerEchoServiceFixture(t)
	sink.ReserveSpanColor("before", "")
	sink.OpenSpan("before", "")
	expected := svc.Output.snapshotSpanLines("agent-1", "")
	var queue agent.OutputQueue
	unavailable := true
	queue.Append(agent.OutputWrite{Label: "store unavailable", Run: func() error {
		if unavailable {
			return assert.AnError
		}
		return nil
	}})
	ordered := agent.NewOrderedProviderServices(&queue, sink)
	ordered.ReportSteersEchoed(1)
	ordered.CloseSpan("before")
	ordered.ReserveSpanColor("after", "")
	ordered.OpenSpan("after", "")
	unavailable = false
	require.NoError(t, queue.Flush())
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, expected, rows[0].SpanLines)
}

func TestOrderedDroppedSteerReturnsToTheQueueAfterSessionReplacement(t *testing.T) {
	t.Parallel()
	svc, sink := newSteerEchoServiceFixture(t)
	sink.UpdateSessionID("old")
	var queue agent.OutputQueue
	unavailable := true
	queue.Append(agent.OutputWrite{Label: "store unavailable", Run: func() error {
		if unavailable {
			return assert.AnError
		}
		return nil
	}})
	agent.NewOrderedProviderServices(&queue, sink).ReportSteersDropped(1)
	sink.UpdateSessionID("new")
	unavailable = false
	require.NoError(t, queue.Flush())
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
}

func TestReportSteersUncertainPausesWithoutARow(t *testing.T) {
	t.Parallel()
	svc, sink := newSteerEchoServiceFixture(t)
	reporter, ok := any(sink).(interface{ ReportSteersUncertain(int) })
	require.True(t, ok, "provider services must retain uncertain steers without replay")
	reporter.ReportSteersUncertain(1)
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[0].State)
	assert.Equal(t, "Read this once", snapshot.Items[0].TextPreview)
	assert.True(t, snapshot.Paused)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestOrderedUncertainSteerKeepsItsOriginalPublisher(t *testing.T) {
	t.Parallel()
	for _, replaceProcess := range []bool{false, true} {
		t.Run(fmt.Sprint(replaceProcess), func(t *testing.T) {
			svc, sink := newSteerEchoServiceFixture(t)
			var queue agent.OutputQueue
			unavailable := true
			queue.Append(agent.OutputWrite{Label: "store unavailable", Run: func() error {
				if unavailable {
					return assert.AnError
				}
				return nil
			}})
			agent.NewOrderedProviderServices(&queue, sink).ReportSteersUncertain(1)
			if replaceProcess {
				newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
			} else {
				sink.UpdateSessionID("replacement-session")
			}
			unavailable = false
			require.NoError(t, queue.Flush())
			snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 1)
			expected := leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN
			if replaceProcess {
				expected = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO
			}
			assert.Equal(t, expected, snapshot.Items[0].State)
		})
	}
}

// Scheduled input on the wire: enqueue and update carry RFC3339 schedules, the
// snapshot answers with the canonical UTC timestamp and the derived reorder
// group, and the order a client reads is the effective position, not the raw
// storage slot.
func TestAgentInputQueueScheduleRoundTrip(t *testing.T) {
	t.Parallel()

	_, dispatcher := setupInputQueueRPCService(t)
	pauseWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: "agent-1", Paused: true}, pauseWriter)

	// Non-UTC input normalizes to UTC and floors to the millisecond.
	zoned := time.Now().In(time.FixedZone("UTC+9", 9*60*60)).Add(2 * time.Hour)
	floored := zoned.UTC().Truncate(time.Millisecond)
	enqueueWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "scheduled-1", Text: "later",
		Kind:        leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		ScheduledAt: zoned.Format(time.RFC3339Nano),
	}, enqueueWriter)
	enqueued := decodeQueueResponse(t, enqueueWriter, &leapmuxv1.EnqueueAgentInputResponse{})
	require.Len(t, enqueued.GetSnapshot().GetItems(), 1)
	assert.Equal(t, timefmt.Format(floored), enqueued.GetSnapshot().GetItems()[0].GetScheduledAt())
	assert.Equal(t, uint32(1), enqueued.GetSnapshot().GetItems()[0].GetReorderSegment())

	// An immediate item enqueued later takes the effective first position.
	enqueueWriter = newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "immediate-1", Text: "now",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	}, enqueueWriter)
	enqueued = decodeQueueResponse(t, enqueueWriter, &leapmuxv1.EnqueueAgentInputResponse{})
	items := enqueued.GetSnapshot().GetItems()
	require.Len(t, items, 2)
	assert.Equal(t, "immediate-1", items[0].GetId())
	assert.Equal(t, int64(1), items[0].GetOrder())
	assert.Empty(t, items[0].GetScheduledAt())
	assert.Equal(t, uint32(1), items[0].GetReorderSegment())
	assert.Equal(t, "scheduled-1", items[1].GetId())
	assert.Equal(t, int64(2), items[1].GetOrder())
	assert.Equal(t, uint32(2), items[1].GetReorderSegment(), "a future item never shares the immediate segment")

	// A list replays the same derived fields.
	listWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure, &leapmuxv1.ListAgentInputQueueRequest{AgentId: "agent-1"}, listWriter)
	listed := decodeQueueResponse(t, listWriter, &leapmuxv1.ListAgentInputQueueResponse{})
	assert.Equal(t, items, listed.GetSnapshot().GetItems())

	// A save that omits the schedule keeps it, and a save of an empty one
	// clears it.
	save := func(text string, scheduledAt *string) *leapmuxv1.QueuedAgentInput {
		t.Helper()
		beginWriter := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure, &leapmuxv1.BeginQueuedAgentInputEditRequest{
			AgentId: "agent-1", InputId: "scheduled-1", ClientId: "client-1",
		}, beginWriter)
		begun := decodeQueueResponse(t, beginWriter, &leapmuxv1.BeginQueuedAgentInputEditResponse{})
		var version uint64
		for _, item := range begun.GetSnapshot().GetItems() {
			if item.GetId() == "scheduled-1" {
				version = item.GetVersion()
			}
		}
		updateWriter := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, &leapmuxv1.UpdateQueuedAgentInputRequest{
			AgentId: "agent-1", InputId: "scheduled-1", ClientId: "client-1",
			ExpectedVersion: version, Text: text, ScheduledAt: scheduledAt,
		}, updateWriter)
		updated := decodeQueueResponse(t, updateWriter, &leapmuxv1.UpdateQueuedAgentInputResponse{})
		require.Len(t, updated.GetSnapshot().GetItems(), 2)
		for _, item := range updated.GetSnapshot().GetItems() {
			if item.GetId() == "scheduled-1" {
				return item
			}
		}
		require.FailNow(t, "the saved item is missing")
		return nil
	}
	kept := save("later, edited", nil)
	assert.Equal(t, items[1].GetScheduledAt(), kept.GetScheduledAt(), "a save that omits the schedule keeps it")
	assert.Equal(t, "later, edited", kept.GetText())
	cleared := save("later, edited again", new(""))
	assert.Empty(t, cleared.GetScheduledAt(), "an empty schedule clears it")
	assert.Equal(t, uint32(1), cleared.GetReorderSegment(), "a cleared item joins the immediate segment")
}

func TestEnqueueAgentInputRefusesAMalformedSchedule(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher := setupInputQueueRPCService(t)
	before, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "input-1", Text: "hello",
		Kind:        leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		ScheduledAt: "next tuesday",
	}, writer)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), writer.errors[0].code)
	after, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// A save whose schedule does not parse is refused before it reaches the
// queue, so the item keeps its text and its schedule.
func TestUpdateQueuedAgentInputRefusesAMalformedSchedule(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher := setupInputQueueRPCService(t)
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	at := time.Now().Add(time.Hour).UTC().Truncate(time.Millisecond)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "input-1", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "later", ScheduledAt: &at,
	})
	require.NoError(t, err)
	begun, _, _, err := svc.InputQueue.BeginEdit(ctx, "agent-1", "input-1", "client-1", false)
	require.NoError(t, err)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, &leapmuxv1.UpdateQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "input-1", ClientId: "client-1",
		ExpectedVersion: begun.Items[0].Version, Text: "edited", ScheduledAt: new("next tuesday"),
	}, writer)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), writer.errors[0].code)
	after, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, after.Items, 1)
	assert.Equal(t, "later", after.Items[0].TextPreview)
	require.NotNil(t, after.Items[0].ScheduledAt)
	assert.True(t, at.Equal(*after.Items[0].ScheduledAt))
}

func TestEnqueueAgentInputRefusesTheAutomaticRetryKinds(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher := setupInputQueueRPCService(t)
	for _, kind := range []leapmuxv1.AgentInputKind{
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR,
	} {
		before, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		writer := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "input-1", Text: "Continue.", Kind: kind,
		}, writer)
		require.Len(t, writer.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), writer.errors[0].code)
		assert.Contains(t, writer.errors[0].message, "automatic retries")
		after, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		assert.Equal(t, before, after, "refusal must change no durable queue state")
	}
}

func TestMoveQueuedAgentInputMapsAGroupViolationToFailedPrecondition(t *testing.T) {
	t.Parallel()

	_, dispatcher := setupInputQueueRPCService(t)
	pauseWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: "agent-1", Paused: true}, pauseWriter)
	enqueueWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "future-1", Text: "later",
		Kind:        leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		ScheduledAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
	}, enqueueWriter)
	enqueueWriter = newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "now-1", Text: "now",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	}, enqueueWriter)

	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceMoveQueuedAgentInputProcedure, &leapmuxv1.MoveQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "future-1", BeforeInputId: "now-1",
	}, writer)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), writer.errors[0].code)
	assert.Contains(t, writer.errors[0].message, "reorder groups")
}

func TestParseQueueScheduleRequiresARepresentableUTCYear(t *testing.T) {
	t.Parallel()
	for _, wire := range []string{"9999-12-31T23:59:59-23:59", "0000-01-01T00:00:00+23:59"} {
		t.Run(wire, func(t *testing.T) {
			t.Parallel()
			at, err := parseQueueSchedule(wire)
			require.ErrorIs(t, err, inputqueue.ErrInvalidInput)
			assert.Nil(t, at)
		})
	}
	for wire, canonical := range map[string]string{
		"9999-12-31T23:59:59.999Z":         "9999-12-31T23:59:59.999Z",
		"0000-01-01T00:00:00Z":             "0000-01-01T00:00:00.000Z",
		"2030-01-01T12:00:00.123456+09:00": "2030-01-01T03:00:00.123Z",
	} {
		t.Run(wire, func(t *testing.T) {
			t.Parallel()
			at, err := parseQueueSchedule(wire)
			require.NoError(t, err)
			require.NotNil(t, at)
			assert.Equal(t, canonical, timefmt.Format(*at))
		})
	}
}

type recordingChildSteererAgent struct {
	agent.Agent
	mu          sync.Mutex
	childInputs []string
}

var _ agent.ChildSteerer = (*recordingChildSteererAgent)(nil)

func (a *recordingChildSteererAgent) SendChildInput(childKey string, input agent.ChildInput) (agent.InputDelivery, error) {
	a.mu.Lock()
	a.childInputs = append(a.childInputs, childKey+":"+input.Content)
	a.mu.Unlock()
	return agent.InputDelivery{Disposition: agent.InputAdmitted}, nil
}

func (a *recordingChildSteererAgent) SteerChildInput(string, agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputDelivery{Disposition: agent.InputAdmitted}, nil
}

func (a *recordingChildSteererAgent) ChildSteerPolicy() agent.SteerPolicy {
	return agent.SteerPolicy{}
}

func (a *recordingChildSteererAgent) ActiveChildTurnState(string) agent.TurnState {
	return agent.TurnState{}
}

func (a *recordingChildSteererAgent) sentChildInputs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.childInputs)
}

func TestAgentInputQueueBackgroundWorkRootHoldDrainAndSteer(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, dispatcher, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	rootSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	var running agent.Agent
	start := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		// A raw echo can arrive after the result this test sends and start a
		// new inferred turn. The silent process still receives each input.
		started, err := claudetest.StartSilent(ctx, opts, sink)
		if err != nil {
			return nil, err
		}
		running = started
		return started, nil
	}
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: workingDir,
	}, rootSink, start)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

	require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "bg-1", Role: bgtask.RoleTaskOutcome, Kind: bgtask.KindShell,
		Title: "sleep 10", Status: bgtask.StatusRunning,
	}))

	// Enqueue while root turn is idle and bg-1 runs -> held with CanSteer == true.
	enqWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "msg-1", Text: "wait for task",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	}, enqWriter)
	enqResp := decodeQueueResponse(t, enqWriter, &leapmuxv1.EnqueueAgentInputResponse{})
	require.Len(t, enqResp.GetSnapshot().GetItems(), 1)
	held := enqResp.GetSnapshot().GetItems()[0]
	assert.Equal(t, "msg-1", held.GetId())
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, held.GetState())
	assert.True(t, held.GetCanSteer())

	// Closing bg-1 must notify InputQueue and auto-drain msg-1.
	require.NoError(t, rootSink.CloseBackgroundTask("bg-1", bgtask.StatusSucceeded))
	require.Eventually(t, func() bool {
		snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapErr == nil && len(snap.Items) == 0 && snap.ActiveTurn
	}, inputQueueWait, 10*time.Millisecond, "the first input must drain and open a turn")
	// End the provider's real turn via its native result envelope so SendInput accepts the next turn.
	running.HandleOutput([]byte(`{"type":"result","subtype":"success"}`))
	require.Eventually(t, func() bool {
		snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapErr == nil && !snap.ActiveTurn
	}, inputQueueWait, 10*time.Millisecond)

	// Repeat with bg-2 running and click Steer -> dispatches immediately.
	require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "bg-2", Role: bgtask.RoleTaskOutcome, Kind: bgtask.KindShell,
		Title: "sleep 20", Status: bgtask.StatusRunning,
	}))
	enqWriter2 := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "msg-2", Text: "steer now",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	}, enqWriter2)
	enqResp2 := decodeQueueResponse(t, enqWriter2, &leapmuxv1.EnqueueAgentInputResponse{})
	require.Len(t, enqResp2.GetSnapshot().GetItems(), 1)
	assert.True(t, enqResp2.GetSnapshot().GetItems()[0].GetCanSteer())

	steerWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure, &leapmuxv1.SteerQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "msg-2",
	}, steerWriter)
	steerResp := decodeQueueResponse(t, steerWriter, &leapmuxv1.SteerQueuedAgentInputResponse{})
	assert.Empty(t, steerResp.GetSnapshot().GetItems())
	var msgCount int
	require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE agent_id = 'agent-1' AND id IN ('msg-1', 'msg-2')`).Scan(&msgCount))
	assert.Equal(t, 2, msgCount)
}

func TestAgentInputQueueBackgroundWorkNonSteerablePreempt(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, dispatcher, _ := setupTestService(t)
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
	}))
	var interrupts atomic.Int32
	start := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		inner, err := agenttest.NonSteerable(claudetest.StartSilent)(ctx, opts, sink)
		if err != nil {
			return nil, err
		}
		return countingNonSteerableAgent{Agent: inner, interrupts: &interrupts}, nil
	}
	rootSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD)
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: workingDir,
	}, rootSink, start)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

	require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "bg-1", Role: bgtask.RoleTaskOutcome, Kind: bgtask.KindShell,
		Title: "sleep 10", Status: bgtask.StatusRunning,
	}))

	enqWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "msg-1", Text: "preempt idle bg",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	}, enqWriter)
	enqResp := decodeQueueResponse(t, enqWriter, &leapmuxv1.EnqueueAgentInputResponse{})
	require.Len(t, enqResp.GetSnapshot().GetItems(), 1)
	assert.True(t, enqResp.GetSnapshot().GetItems()[0].GetCanPreempt())

	preemptWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure, &leapmuxv1.PreemptQueuedAgentInputRequest{
		AgentId: "agent-1", InputId: "msg-1",
	}, preemptWriter)
	preemptResp := decodeQueueResponse(t, preemptWriter, &leapmuxv1.PreemptQueuedAgentInputResponse{})
	assert.Empty(t, preemptResp.GetSnapshot().GetItems())
	assert.Zero(t, interrupts.Load(), "Preempt while idle with background work must dispatch directly without Interrupt")
}

func TestAgentInputQueueBackgroundWorkRetiredChildAndProcessExitWakeUp(t *testing.T) {
	t.Parallel()

	t.Run("retired child wakes via BackgroundWorkChangedTree when grandchild finishes", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		workingDir := t.TempDir()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
		}))
		var steerer *recordingChildSteererAgent
		start := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			inner, err := claudetest.StartSilent(ctx, opts, sink)
			if err != nil {
				return nil, err
			}
			steerer = &recordingChildSteererAgent{Agent: inner}
			return steerer, nil
		}
		rootSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE)
		_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
			AgentID: "agent-1", WorkingDir: workingDir,
		}, rootSink, start)
		require.NoError(t, err)
		t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

		childID, err := rootSink.EnsureChildAgent(agent.ChildAgentSpec{
			ProviderChildKey: "child-key", Title: "Worker", RegistryRole: bgtask.RoleChildTask,
		})
		require.NoError(t, err)
		require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: "grand-1", Role: bgtask.RoleTaskOutcome, Kind: bgtask.KindShell,
			ParentAgentID: childID, Title: "grandchild", Status: bgtask.StatusRunning,
		}))
		// Finish child canonical row and remove it from treeChildren to simulate a retired/evicted child.
		require.NoError(t, rootSink.CloseBackgroundTask("child-key", bgtask.StatusSucceeded))
		svc.Output.ForgetActivity(childID)

		_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
			ID: "child-msg", AgentID: childID, Text: "follow up",
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		})
		require.NoError(t, err)
		snap, err := svc.InputQueue.Snapshot(ctx, childID)
		require.NoError(t, err)
		assert.True(t, snap.ActiveBackgroundWork)
		assert.Empty(t, steerer.sentChildInputs())

		// Closing the grandchild must wake the retired child via ListQueuedAgentIDsInTree.
		require.NoError(t, rootSink.CloseBackgroundTask("grand-1", bgtask.StatusSucceeded))
		require.Eventually(t, func() bool {
			return len(steerer.sentChildInputs()) == 1
		}, inputQueueWait, 10*time.Millisecond)
		assert.Equal(t, []string{"child-key:follow up"}, steerer.sentChildInputs())
	})

	t.Run("applyBackgroundTaskExit wakes and drains held root queue", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, dispatcher, _ := setupTestService(t)
		workingDir := t.TempDir()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rootSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
			AgentID: "agent-1", WorkingDir: workingDir,
		}, rootSink, claudetest.StartEcho)
		require.NoError(t, err)
		t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })

		require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: "bg-exit", Role: bgtask.RoleTaskOutcome, Kind: bgtask.KindShell,
			Title: "long job", Status: bgtask.StatusRunning,
		}))
		enqWriter := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "agent-1", InputId: "exit-msg", Text: "after exit",
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		}, enqWriter)
		enqResp := decodeQueueResponse(t, enqWriter, &leapmuxv1.EnqueueAgentInputResponse{})
		require.Len(t, enqResp.GetSnapshot().GetItems(), 1)
		assert.True(t, enqResp.GetSnapshot().GetItems()[0].GetCanSteer())

		// Confirm exit-msg remains held before applyBackgroundTaskExit runs.
		heldSnap, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		require.True(t, heldSnap.ActiveBackgroundWork)
		require.Len(t, heldSnap.Items, 1)
		var msgCount int
		require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE agent_id = 'agent-1' AND id = 'exit-msg'`).Scan(&msgCount))
		require.Zero(t, msgCount, "exit-msg must stay held before applyBackgroundTaskExit")

		// Wrap the background-work callback to prove applyBackgroundTaskExit itself triggers the wake-up.
		var bgNotifications atomic.Int32
		prev := svc.Output.backgroundWorkChanged
		svc.Output.SetBackgroundWorkFunc(func(rootAgentID string) {
			if rootAgentID == "agent-1" {
				bgNotifications.Add(1)
			}
			if prev != nil {
				prev(rootAgentID)
			}
		})

		gen := svc.Output.sinkForAgent("agent-1").outputGeneration
		require.NoError(t, svc.Output.applyBackgroundTaskExit("agent-1", 0, gen, bgtask.StatusStopped))
		assert.Equal(t, int32(1), bgNotifications.Load(), "applyBackgroundTaskExit must notify InputQueue")
		require.Eventually(t, func() bool {
			snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
			return snapErr == nil && len(snap.Items) == 0
		}, inputQueueWait, 10*time.Millisecond)
		require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE agent_id = 'agent-1' AND id = 'exit-msg'`).Scan(&msgCount))
		assert.Equal(t, 1, msgCount)
	})
}

type dispatchingHookWriter struct {
	*testResponseWriter
	onDispatching func() error
	triggered     atomic.Bool
	mu            sync.Mutex
	hookErr       error
}

func (w *dispatchingHookWriter) recordErr(err error) {
	if err == nil {
		return
	}
	w.mu.Lock()
	if w.hookErr == nil {
		w.hookErr = err
	}
	w.mu.Unlock()
}

func (w *dispatchingHookWriter) err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hookErr
}

func (w *dispatchingHookWriter) SendStream(ctx context.Context, m *leapmuxv1.InnerStreamMessage) error {
	err := w.testResponseWriter.SendStream(ctx, m)
	if err != nil {
		return err
	}
	var resp leapmuxv1.WatchEventsResponse
	if unmarshalErr := proto.Unmarshal(m.GetPayload(), &resp); unmarshalErr != nil {
		w.recordErr(unmarshalErr)
		return nil
	}
	if changed := resp.GetAgentEvent().GetInputQueueChanged(); changed != nil {
		for _, item := range changed.GetSnapshot().GetItems() {
			if item.GetState() == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING && w.triggered.CompareAndSwap(false, true) && w.onDispatching != nil {
				w.recordErr(w.onDispatching())
			}
		}
	}
	return nil
}

func TestAtomicCloseSpanPreventsOrphanedBarOnQueuedInput(t *testing.T) {
	t.Parallel()

	t.Run("queued input keeps spans active at PrepareDispatch when s0 closes before Dispatch", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		rawSink := startSilentAgent(t, svc, "agent-1")
		sink := agent.NewModelProgressResetSink(rawSink)

		c0 := sink.ReserveSpanColor("s0", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s0"}`)}, agent.SpanInfo{SpanID: "s0", SpanColor: c0}))
		sink.OpenSpan("s0", "")
		c1 := sink.ReserveSpanColor("s1", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s1"}`)}, agent.SpanInfo{SpanID: "s1", SpanColor: c1}))
		sink.OpenSpan("s1", "")

		// Hook the synchronous QueueChanged broadcast emitted immediately after PrepareDispatch reserves seq
		// and before agentInputQueueAdapter.Dispatch snapshots spans.
		hook := &dispatchingHookWriter{
			testResponseWriter: &testResponseWriter{channelID: "dispatch-hook"},
			onDispatching: func() error {
				if err := sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"user","id":"close-s0"}`)}, agent.SpanInfo{SpanID: "s0", Closing: true}); err != nil {
					return err
				}
				sink.CloseSpan("s0")
				return nil
			},
		}
		registerAgentWatch(svc, hook.channelID, "agent-1", hook)

		_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
			ID:      "queued-1",
			AgentID: "agent-1",
			Text:    "hello while s0 and s1 open",
			Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
			return snapErr == nil && len(snap.Items) == 0
		}, inputQueueWait, 10*time.Millisecond)
		require.NoError(t, hook.err())
		require.True(t, hook.triggered.Load(), "dispatch hook must have closed s0 between PrepareDispatch and Dispatch")

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		var inputRow, closeRow *db.Message
		for i := range rows {
			row := &rows[i]
			if row.ID == "queued-1" {
				inputRow = row
			} else if row.SpanID == "s0" && strings.Contains(row.SpanLines, string(SpanLineConnectorEnd)) {
				closeRow = row
			}
		}
		require.NotNil(t, inputRow)
		require.NotNil(t, closeRow)
		require.Less(t, inputRow.Seq, closeRow.Seq, "queued input's reserved seq precedes s0's closing row")

		parsed := parseSpanLinesJSON(t, inputRow.SpanLines)
		require.Len(t, parsed, 2)
		require.NotNil(t, parsed[0], "queued input must retain s0 matching its earlier reserved seq")
		assert.Equal(t, "s0", parsed[0].SpanID)
		assert.Equal(t, SpanLineActive, parsed[0].Type)
		require.NotNil(t, parsed[1])
		assert.Equal(t, "s1", parsed[1].SpanID)
		assert.Equal(t, SpanLineActive, parsed[1].Type)
	})

	t.Run("queued closing row before ReportSteersEchoed leaves no orphaned bar on echoed steer", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, sink := newSteerEchoServiceFixture(t)

		c0 := sink.ReserveSpanColor("s0", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s0"}`)}, agent.SpanInfo{SpanID: "s0", SpanColor: c0}))
		sink.OpenSpan("s0", "")
		c1 := sink.ReserveSpanColor("s1", "")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s1"}`)}, agent.SpanInfo{SpanID: "s1", SpanColor: c1}))
		sink.OpenSpan("s1", "")

		var queue agent.OutputQueue
		unavailable := true
		queue.Append(agent.OutputWrite{Label: "store unavailable", Run: func() error {
			if unavailable {
				return assert.AnError
			}
			return nil
		}})
		ordered := agent.NewOrderedProviderServices(&queue, sink)
		err := ordered.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"user","id":"close-s0"}`)}, agent.SpanInfo{SpanID: "s0", Closing: true})
		require.True(t, agent.OutputRetained(err))
		ordered.ReportSteersEchoed(1)

		unavailable = false
		require.NoError(t, queue.Flush())

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		var closeRow, steerRow *db.Message
		for i := range rows {
			row := &rows[i]
			if row.SpanID == "s0" && strings.Contains(row.SpanLines, string(SpanLineConnectorEnd)) {
				closeRow = row
			} else if row.ID == "steer-1" {
				steerRow = row
			}
		}
		require.NotNil(t, closeRow)
		require.NotNil(t, steerRow)
		assert.Equal(t, closeRow.Seq+1, steerRow.Seq)

		parsed := parseSpanLinesJSON(t, steerRow.SpanLines)
		require.Len(t, parsed, 2)
		assert.Nil(t, parsed[0], "echoed steer after s0 closing row must not retain orphaned s0 bar")
		require.NotNil(t, parsed[1])
		assert.Equal(t, "s1", parsed[1].SpanID)
		assert.Equal(t, SpanLineActive, parsed[1].Type)
	})
}

type planClearTestAgent struct {
	agenttest.IdleAgent
	newSessionID string
}

func (a *planClearTestAgent) ClearContext(string) (string, error) {
	return a.newSessionID, nil
}

func (*planClearTestAgent) SendInputForSession(string, agent.Input) (agent.InputDelivery, error) {
	return agent.InputDelivery{Disposition: agent.InputStartedTurn}, nil
}

func TestPlanExecutionPrepareContextKeepsEmptySpanLines(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, rawSink, _ := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-1",
	}))
	sink := agent.NewModelProgressResetSink(rawSink)
	svc.Agents.PutAgentForTest("agent-1", &planClearTestAgent{newSessionID: "session-2"})
	require.NoError(t, dbtest.StoreControlResponse(ctx, svc.DB, db.ControlResponseAnswer{
		AgentID:        "agent-1",
		RequestID:      "plan-req",
		ClaimToken:     "plan-claim",
		State:          storedStateCompleted,
		AgentSessionID: "session-1",
		InputID:        "plan-exec-1",
	}))

	// Open s0 so PrepareDispatch snapshots a non-empty span_lines slot.
	openTestToolSpan(t, sink, "s0", "", []byte(`{"type":"assistant","id":"open-s0"}`))

	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID:             "plan-exec-1",
		AgentID:        "agent-1",
		Text:           "Execute approved plan",
		Kind:           leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		PrepareContext: true,
	})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapErr == nil && len(snap.Items) == 0
	}, inputQueueWait, 10*time.Millisecond)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	var planRow, contextClearedRow, planExecRow *db.Message
	for i := range rows {
		if rows[i].ID == "plan-exec-1" {
			planRow = &rows[i]
		}
		if rows[i].Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX {
			raw, decErr := msgcodec.Decompress(rows[i].Content, rows[i].ContentCompression)
			require.NoError(t, decErr)
			if strings.Contains(string(raw), `"type":"context_cleared"`) {
				contextClearedRow = &rows[i]
			}
			if strings.Contains(string(raw), `"type":"plan_execution"`) {
				planExecRow = &rows[i]
			}
		}
	}
	require.NotNil(t, planRow)
	require.NotNil(t, contextClearedRow)
	require.NotNil(t, planExecRow)
	assert.Equal(t, "[]", planRow.SpanLines, "PLAN_EXECUTION with PrepareContext must clear spans to [] instead of reusing pre-clear reserved span_lines")
	assert.Greater(t, planRow.Seq, contextClearedRow.Seq, "PLAN_EXECUTION row must come after context_cleared")
	assert.Greater(t, planRow.Seq, planExecRow.Seq, "PLAN_EXECUTION row must come after plan_execution notification")
	assert.Equal(t, planExecRow.Seq+1, planRow.Seq, "two-phase reservation must leave no unused sequence gap")
}

func TestPlanExecutionPrepareContextRestartKeepsSeqOrderAndHasUserMessages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, rawSink, _ := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-1",
	}))
	sink := agent.NewModelProgressResetSink(rawSink)
	// No ClearContext support on the running process forces restartPlanContextLocked.
	svc.Agents.PutAgentForTest("agent-1", &planClearUnsupportedTestAgent{})
	svc.startAgentFn = func(startCtx context.Context, options agent.Options, newSink agent.ProviderServices) (map[string]string, error) {
		newSink.UpdateSessionID("session-2")
		svc.Agents.PutAgentForTest("agent-1", &planClearTestAgent{newSessionID: "session-3"})
		return map[string]string{}, nil
	}
	require.NoError(t, dbtest.StoreControlResponse(ctx, svc.DB, db.ControlResponseAnswer{
		AgentID:        "agent-1",
		RequestID:      "plan-req-restart",
		ClaimToken:     "plan-claim-restart",
		State:          storedStateCompleted,
		AgentSessionID: "session-1",
		InputID:        "plan-exec-restart",
	}))

	openTestToolSpan(t, sink, "s0", "", []byte(`{"type":"assistant","id":"open-s0"}`))

	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID:             "plan-exec-restart",
		AgentID:        "agent-1",
		Text:           "Execute approved plan after restart",
		Kind:           leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		PrepareContext: true,
	})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapErr == nil && len(snap.Items) == 0
	}, inputQueueWait, 10*time.Millisecond)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	var planRow, contextClearedRow, planExecRow *db.Message
	for i := range rows {
		if rows[i].ID == "plan-exec-restart" {
			planRow = &rows[i]
		}
		if rows[i].Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX {
			raw, decErr := msgcodec.Decompress(rows[i].Content, rows[i].ContentCompression)
			require.NoError(t, decErr)
			if strings.Contains(string(raw), `"type":"context_cleared"`) {
				contextClearedRow = &rows[i]
			}
			if strings.Contains(string(raw), `"type":"plan_execution"`) {
				planExecRow = &rows[i]
			}
		}
	}
	require.NotNil(t, planRow)
	require.NotNil(t, contextClearedRow)
	require.NotNil(t, planExecRow)
	assert.Equal(t, "[]", planRow.SpanLines)
	assert.Greater(t, planRow.Seq, contextClearedRow.Seq, "restarted PLAN_EXECUTION row must come after context_cleared")
	assert.Greater(t, planRow.Seq, planExecRow.Seq, "restarted PLAN_EXECUTION row must come after plan_execution notification")

	agentRow, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Greater(t, planRow.Seq, agentRow.SessionStartSeq, "PLAN_EXECUTION row must sit after session_start_seq")
	hasUser, err := svc.Queries.HasUserMessages(ctx, "agent-1")
	require.NoError(t, err)
	assert.True(t, hasUser, "HasUserMessages must be true after restarted PLAN_EXECUTION")
}

type planClearUnsupportedTestAgent struct {
	agenttest.IdleAgent
}

func (*planClearUnsupportedTestAgent) ClearContext(string) (string, error) {
	return "", agent.ErrContextClearUnsupported
}

func TestPlanExecutionPrepareContextRetryPreservesNewSessionSpans(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, rawSink, _ := newTestAgentSink(t, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-2",
	}))
	sink := agent.NewModelProgressResetSink(rawSink)
	sink.UpdateSessionID("session-2")
	svc.Agents.PutAgentForTest("agent-1", &planClearTestAgent{newSessionID: "session-3"})
	require.NoError(t, dbtest.StoreControlResponse(ctx, svc.DB, db.ControlResponseAnswer{
		AgentID:            "agent-1",
		RequestID:          "plan-req-retry",
		ClaimToken:         "plan-claim-retry",
		State:              storedStateCompleted,
		AgentSessionID:     "session-1",
		ExecutionSessionID: "session-2",
		InputID:            "plan-exec-retry",
	}))

	// Open a span on the already-prepared execution session; retrying PrepareContext must keep it.
	openTestToolSpan(t, sink, "s-exec", "", []byte(`{"type":"assistant","id":"open-exec"}`))

	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID:             "plan-exec-retry",
		AgentID:        "agent-1",
		Text:           "Retry execute approved plan",
		Kind:           leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		PrepareContext: true,
	})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
		return snapErr == nil && len(snap.Items) == 0
	}, inputQueueWait, 10*time.Millisecond)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	var planRow *db.Message
	for i := range rows {
		if rows[i].ID == "plan-exec-retry" {
			planRow = &rows[i]
			break
		}
	}
	require.NotNil(t, planRow)
	parsed := parseSpanLinesJSON(t, planRow.SpanLines)
	require.Len(t, parsed, 1)
	require.NotNil(t, parsed[0])
	assert.Equal(t, "s-exec", parsed[0].SpanID, "retry after ExecutionSessionID is already set must keep live span_lines instead of wiping to []")
}

func TestDirectReportSteersAndCaptureSteerResolutionSnapshotInTx(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, sink := newSteerEchoServiceFixture(t)

	// Capture resolution BEFORE s0 opens, then open s0 before invoking the captured callback.
	var attemptID string
	require.NoError(t, svc.DB.QueryRowContext(ctx,
		"SELECT steer_attempt_id FROM agent_input_queue_items WHERE agent_id = ? AND id = ?", "agent-1", "steer-1").Scan(&attemptID))
	require.NotEmpty(t, attemptID)
	resolveFn := sink.CaptureSteerResolution(agent.SteerResolution{
		InputID:   "steer-1",
		AttemptID: attemptID,
		Outcome:   agent.SteerOutcomeEchoed,
		Receipt:   agent.NativeInputReceipt{SessionID: "session-1", InputID: "in-1", TurnID: "turn-1"},
	})

	c0 := sink.ReserveSpanColor("s0", "")
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant","id":"open-s0"}`)}, agent.SpanInfo{SpanID: "s0", Opening: true, SpanColor: c0}))
	sink.OpenSpan("s0", "")

	require.NoError(t, resolveFn())

	// Enqueue and steer a second item, close s0, and invoke direct ReportSteersEchoed(1).
	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID:      "steer-2",
		AgentID: "agent-1",
		Text:    "Second steer",
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	_, err = svc.InputQueue.Steer(ctx, "agent-1", "steer-2")
	require.NoError(t, err)

	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"user","id":"close-s0"}`)}, agent.SpanInfo{SpanID: "s0", Closing: true}))
	sink.CloseSpan("s0")
	sink.ReportSteersEchoed(1)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	byID := make(map[string]db.Message, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	steer1, ok := byID["steer-1"]
	require.True(t, ok)
	parsed1 := parseSpanLinesJSON(t, steer1.SpanLines)
	require.Len(t, parsed1, 1)
	require.NotNil(t, parsed1[0])
	assert.Equal(t, "s0", parsed1[0].SpanID)
	assert.Equal(t, SpanLineActive, parsed1[0].Type)

	steer2, ok := byID["steer-2"]
	require.True(t, ok)
	assert.Equal(t, "[]", steer2.SpanLines)
}

func TestAllFourWritersAtomicSpanInvariant(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "sess-1",
	}))
	rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := agent.NewModelProgressResetSink(rawSink)
	ordered := agent.NewOrderedProviderServices(rawSink.OutputQueue(), sink)
	svc.Agents.PutAgentForTest("agent-1", &echoSinkAgent{})

	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	const iterations = 50
	type publishedControl struct {
		reqID      string
		claimToken string
	}
	controlsCh := make(chan publishedControl, iterations)

	var wg sync.WaitGroup

	// Writer 1: Provider messages opening and closing spans, publishing controls on open spans.
	wg.Go(func() {
		defer close(controlsCh)
		for i := range iterations {
			spanID := fmt.Sprintf("span-%d", i)
			reqID := fmt.Sprintf("req-%d", i)
			c := ordered.ReserveSpanColor(spanID, "")
			openPayload, marshalErr := json.Marshal(map[string]any{"type": "assistant", "id": "open-" + spanID})
			assert.NoError(t, marshalErr)
			if persistErr := ordered.PersistMessage(
				leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: openPayload},
				agent.SpanInfo{SpanID: spanID, Opening: true, SpanColor: c},
			); persistErr != nil && !agent.OutputRetained(persistErr) {
				assert.NoError(t, persistErr)
			}
			ordered.OpenSpan(spanID, "")

			ctrlPayload, marshalErr := json.Marshal(map[string]any{
				"type":       "control_request",
				"request_id": reqID,
				"request":    map[string]any{"tool_name": "Bash", "tool_use_id": spanID},
			})
			assert.NoError(t, marshalErr)
			assert.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
				RequestID: reqID,
				Payload:   ctrlPayload,
				SpanID:    spanID,
			}))
			if stored, found, lookupErr := svc.Output.LookupControlRequest(ctx, "agent-1", reqID); assert.NoError(t, lookupErr) && found {
				controlsCh <- publishedControl{reqID: reqID, claimToken: stored.ClaimToken}
			}

			closePayload, marshalErr := json.Marshal(map[string]any{"type": "user", "id": "close-" + spanID})
			assert.NoError(t, marshalErr)
			if persistErr := ordered.PersistMessage(
				leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: closePayload},
				agent.SpanInfo{SpanID: spanID, Closing: true},
			); persistErr != nil && !agent.OutputRetained(persistErr) {
				assert.NoError(t, persistErr)
			}
			ordered.CloseSpan(spanID)
		}
	})

	// Writer 2: Control responses answering blocking controls concurrently with span closes.
	wg.Go(func() {
		for ctrl := range controlsCh {
			respContent, marshalErr := json.Marshal(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": ctrl.reqID,
					"response":   map[string]any{"behavior": "allow"},
				},
			})
			assert.NoError(t, marshalErr)
			assert.NoError(t, svc.processControlAnswer(dbAgent, workerAnswer{
				claimToken: ctrl.claimToken,
				content:    respContent,
			}))
		}
	})

	// Writer 3: Standalone and threaded notifications through NewModelProgressResetSink.
	wg.Go(func() {
		for i := range iterations {
			notifType := "context_cleared"
			if i%2 == 0 {
				notifType = "subagent_report"
			}
			notifPayload, marshalErr := json.Marshal(map[string]any{"type": notifType, "seq_hint": i})
			assert.NoError(t, marshalErr)
			if _, notifErr := sink.PersistNotification(
				leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX,
				agent.MessageContent{Original: notifPayload},
			); notifErr != nil && !agent.OutputRetained(notifErr) {
				assert.NoError(t, notifErr)
			}
		}
	})

	// Writer 4: Queued inputs (PrepareDispatch + Accept) and echoed steers (AcceptEchoedSteers).
	wg.Go(func() {
		for i := range iterations {
			if i%2 == 0 {
				_, endErr := svc.InputQueue.TurnEnded(ctx, "agent-1")
				assert.NoError(t, endErr)
				itemID := fmt.Sprintf("queued-%d", i)
				_, enqErr := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
					ID:      itemID,
					AgentID: "agent-1",
					Text:    "queued " + itemID,
					Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
				})
				assert.NoError(t, enqErr)
				assert.Eventually(t, func() bool {
					snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-1")
					return snapErr == nil && len(snap.Items) == 0
				}, inputQueueWait, 2*time.Millisecond)
			} else {
				_, startErr := svc.InputQueue.TurnStarted(ctx, "agent-1", true)
				assert.NoError(t, startErr)
				itemID := fmt.Sprintf("steer-%d", i)
				_, enqErr := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
					ID:      itemID,
					AgentID: "agent-1",
					Text:    "steer " + itemID,
					Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
				})
				assert.NoError(t, enqErr)
				_, steerErr := svc.InputQueue.Steer(ctx, "agent-1", itemID)
				assert.NoError(t, steerErr)
				sink.ReportSteersEchoed(1)
				_, endErr := svc.InputQueue.TurnEnded(ctx, "agent-1")
				assert.NoError(t, endErr)
			}
		}
	})

	wg.Wait()
	require.NoError(t, rawSink.OutputQueue().Flush())

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)

	openSeq := make(map[string]int64, iterations)
	closeSeq := make(map[string]int64, iterations)
	var notifCount, standaloneNotifCount, threadedNotifCount, totalUserSource int
	for _, r := range rows {
		switch r.Source {
		case leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX:
			notifCount++
			raw, decompErr := msgcodec.Decompress(r.Content, r.ContentCompression)
			require.NoError(t, decompErr)
			wrapper, unwrapErr := unwrapNotifContent(raw)
			require.NoError(t, unwrapErr)
			for _, msg := range wrapper.Messages {
				switch notificationTypeOf(msg) {
				case contracts.NotificationTypeSubagentReport:
					standaloneNotifCount++
				case "context_cleared":
					threadedNotifCount++
				}
			}
		case leapmuxv1.MessageSource_MESSAGE_SOURCE_USER:
			totalUserSource++
		case leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, leapmuxv1.MessageSource_MESSAGE_SOURCE_UNSPECIFIED:
		}
		if r.SpanID == "" {
			continue
		}
		if strings.Contains(string(r.Content), `"open-`+r.SpanID+`"`) {
			openSeq[r.SpanID] = r.Seq
		} else if strings.Contains(string(r.Content), `"close-`+r.SpanID+`"`) {
			closeSeq[r.SpanID] = r.Seq
		}
	}

	controlRespCount := len(controlResponseRows(rows))
	userCount := totalUserSource - controlRespCount
	require.Len(t, openSeq, iterations)
	require.Len(t, closeSeq, iterations)
	assert.Equal(t, iterations, controlRespCount, "all control responses must persist")
	assert.GreaterOrEqual(t, notifCount, iterations/2, "standalone notification rows must persist")
	assert.Equal(t, iterations/2, standaloneNotifCount, "all standalone subagent_report notifications must persist")
	assert.Equal(t, iterations/2, threadedNotifCount, "all threaded context_cleared notifications must persist")
	assert.Equal(t, iterations, userCount, "all queued inputs and echoed steers must persist")

	for spanID, oSeq := range openSeq {
		cSeq, ok := closeSeq[spanID]
		require.True(t, ok, "span %s must have a closing row", spanID)
		require.Less(t, oSeq, cSeq, "span %s must open before closing", spanID)
	}

	// Core atomic invariant: for every persisted row M and every span S in M.SpanLines,
	// openSeq(S) < seq(M) <= closeSeq(S) (no orphaned bar after close and no premature bar before open).
	for _, r := range rows {
		entries := parseSpanLinesJSON(t, r.SpanLines)
		for _, entry := range entries {
			if entry == nil {
				continue
			}
			oSeq, hasOpen := openSeq[entry.SpanID]
			cSeq, hasClose := closeSeq[entry.SpanID]
			require.True(t, hasOpen && hasClose, "row seq=%d refers to unknown span %s", r.Seq, entry.SpanID)
			assert.Greater(t, r.Seq, oSeq, "row seq=%d (source=%v, id=%s) carries span %s before openSeq=%d", r.Seq, r.Source, r.ID, entry.SpanID, oSeq)
			assert.LessOrEqual(t, r.Seq, cSeq, "row seq=%d (source=%v, id=%s) carries orphaned span %s after closeSeq=%d", r.Seq, r.Source, r.ID, entry.SpanID, cSeq)
		}
	}
}

func TestQueuedClearRechecksHostingBeforeReplacingContext(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	const agentID = "retired-queued-clear"
	seedAgent(t, svc, agentID)
	const session = "original-session"
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: agentID, AgentSessionID: session}))
	hosted, err := svc.currentHostedAgent(ctx, agentID)
	require.NoError(t, err)
	require.True(t, hosted, "the recovered queue could admit this agent before retirement")

	svc.ResolveTabPublication = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
		receipt, err := fixturePublishTab(ctx, publication)
		return &leapmuxv1.ResolveTabPublicationResponse{
			Receipt: receipt, Presence: leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_ABSENT,
		}, err
	}
	var starts int
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		starts++
		return nil, errors.New("the retired agent reached provider startup")
	}
	adapter := &agentInputQueueAdapter{svc: svc}
	_, err = adapter.Dispatch(inputqueue.DispatchItem{
		AgentID: agentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT,
	})
	require.ErrorContains(t, err, "unavailable on the current Worker registration")
	assert.Zero(t, starts)
	assert.Equal(t, session, requireAgentRow(t, svc, agentID).AgentSessionID)
}

func TestAgentInputQueueRetryDuringRecovery(t *testing.T) {
	t.Parallel()
	for _, live := range []bool{true, false} {
		for _, uncertain := range []bool{true, false} {
			t.Run(fmt.Sprintf("proposal %v uncertain %v", live, uncertain), func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				svc, d, starts := newInputRecoveryFixture(t, nil)
				const id = "retry"
				seedRecoveryAgent(t, svc, id, "thread")
				require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
				_, err := svc.InputQueue.SetPaused(ctx, id, true)
				require.NoError(t, err)
				_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{AgentID: id, ID: "held", Text: "retry", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
				require.NoError(t, err)
				state := leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
				if uncertain {
					state = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN
				}
				_, err = svc.DB.ExecContext(ctx, "UPDATE agent_input_queue_items SET state=?,error='previous failure' WHERE agent_id=?", state, id)
				require.NoError(t, err)
				if live {
					a := starts.fake(0)
					a.mu.Lock()
					a.recoveryRequired = true
					a.mu.Unlock()
				} else {
					_, err = svc.InputQueue.Pause(ctx, id, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY)
					require.NoError(t, err)
				}
				before, err := svc.InputQueue.Snapshot(ctx, id)
				require.NoError(t, err)
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure, &leapmuxv1.RetryQueuedAgentInputRequest{AgentId: id, InputId: "held", ConfirmDeliveryUncertain: true}, w)
				require.Len(t, w.errors, 1)
				assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
				after, err := svc.InputQueue.Snapshot(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, before, after)
				sent, _ := starts.fake(0).sent()
				assert.Empty(t, sent)
			})
		}
	}
}

type sessionResetFault struct {
	db.DBTX
	writes atomic.Int32
}

func (f *sessionResetFault) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "-- name: UpdateAgentSessionID ") && f.writes.Add(1) == 1 {
		return nil, assert.AnError
	}
	return f.DBTX.ExecContext(ctx, query, args...)
}

func TestQueuedClearResetFailure(t *testing.T) {
	t.Parallel()
	svc, starts := newInputRecoveryService(t, nil)
	row := seedRecoveryAgent(t, svc, "clear", "thread")
	fault := &sessionResetFault{DBTX: svc.DB}
	svc.Queries = db.New(fault)
	publish, err := svc.prepareClearContext(row.ID)
	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, publish)
	assert.Zero(t, starts.count())
	assert.EqualValues(t, 1, fault.writes.Load())
	retained, err := svc.Queries.GetAgentByID(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Equal(t, "thread", retained.AgentSessionID)
	assert.NotEmpty(t, retained.StartupError)
	_, err = svc.prepareClearContext(row.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{""}, starts.launches())
}

func assertQueueUnchanged(t *testing.T, first, second *leapmuxv1.AgentInputQueueSnapshot) {
	t.Helper()
	require.NotNil(t, first)
	require.NotNil(t, second)
	assert.Greater(t, second.ObservationSequence, first.ObservationSequence)
	expected := proto.CloneOf(first)
	expected.ObservationSequence = second.ObservationSequence
	assert.True(t, proto.Equal(expected, second), "queue changed from %v to %v", first, second)
}

type syncCommandTestAgent struct {
	*agenttest.RunningAgent
	delivery agent.InputDelivery
	inputs   []agent.Input
}

func (a *syncCommandTestAgent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	a.inputs = append(a.inputs, input)
	return a.delivery, nil
}

func (a *syncCommandTestAgent) SteerInput(agent.SteerRequest) (agent.InputDelivery, error) {
	return a.delivery, nil
}

func (*syncCommandTestAgent) SupportsSteering() bool { return true }

func TestSteerQueuedCommandRefusedAndSyncCommandLeavesTurnIdle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("non-steerable command cannot steer via RPC or adapter defense in depth", func(t *testing.T) {
		t.Parallel()
		svc, d := setupInputQueueRPCService(t)
		_, err := svc.InputQueue.TurnStarted(ctx, "agent-1", true)
		require.NoError(t, err)
		_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
			ID: "cmd-1", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "/review",
		})
		require.NoError(t, err)

		snap, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		require.Len(t, snap.Items, 1)
		assert.False(t, snap.Items[0].CanSteer)

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure, &leapmuxv1.SteerQueuedAgentInputRequest{
			AgentId: "agent-1", InputId: "cmd-1",
		}, w)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)

		adapter := &agentInputQueueAdapter{svc: svc}
		var steerItem inputqueue.DispatchItem
		steerItem.ID = "cmd-1"
		steerItem.AgentID = "agent-1"
		steerItem.Kind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
		steerItem.Text = "/review"
		_, steerErr := adapter.Steer(steerItem)
		require.ErrorIs(t, steerErr, inputqueue.ErrSteeringUnsupported)
	})

	t.Run("a synchronous command leaves the queue idle", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID:            "agent-sync",
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		fake := &syncCommandTestAgent{
			RunningAgent: agenttest.NewRunningAgent("agent-sync"),
			delivery:     agent.InputDelivery{Disposition: agent.InputCompleted},
		}
		svc.Agents.PutAgentForTest("agent-sync", fake)

		_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
			ID: "sync-1", AgentID: "agent-sync", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "/status",
		})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			snap, snapErr := svc.InputQueue.Snapshot(ctx, "agent-sync")
			return snapErr == nil && len(snap.Items) == 0 && !snap.ActiveTurn
		}, inputQueueWait, 10*time.Millisecond)
		assert.Len(t, fake.inputs, 1)
	})
}
