package droid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// bufferStdin captures what the agent writes to the process's stdin.
type bufferStdin struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	written chan struct{}
	respond func(droidEnvelope)
}

func (b *bufferStdin) Write(p []byte) (int, error) {
	b.mu.Lock()
	n, err := b.buf.Write(p)
	if b.written != nil {
		select {
		case b.written <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()
	if b.respond != nil {
		var request droidEnvelope
		if json.Unmarshal(p, &request) == nil {
			b.respond(request)
		}
	}
	return n, err
}

func (b *bufferStdin) Close() error { return nil }

// frames returns the captured lines, or no entries when nothing was written.
func (b *bufferStdin) frames() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() == 0 {
		return nil
	}
	return strings.Split(strings.TrimSpace(b.buf.String()), "\n")
}

func TestBufferStdinFramesDistinguishesNoWritesFromABlankLine(t *testing.T) {
	t.Parallel()
	stdin := &bufferStdin{}
	assert.Empty(t, stdin.frames(), "an untouched stream contains no native input frame")
	_, err := stdin.Write([]byte("\n"))
	require.NoError(t, err)
	assert.Equal(t, []string{""}, stdin.frames(), "a real blank-line write must remain observable")
}

// newSteerAgent builds an agent with a capturing stdin and a test sink.
func newSteerAgent(t *testing.T) (*Agent, *agenttest.Sink, *bufferStdin) {
	t.Helper()
	return newSteerAgentWithProcessDone(t, make(chan struct{}))
}

func newSteerAgentWithProcessDone(t *testing.T, processDone chan struct{}) (*Agent, *agenttest.Sink, *bufferStdin) {
	t.Helper()
	stdin := &bufferStdin{written: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		select {
		case <-processDone:
		default:
			close(processDone)
		}
		cancel()
	})
	sink := &agenttest.Sink{Plugin: Registration().Plugin}
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID:      "worker-agent-1",
			ProviderName: "droid",
			Ctx:          ctx,
			Cancel:       cancel,
			Stdin:        stdin,
			ProcessDone:  processDone,
		}),
		sink: agent.NewProviderServices(sink),
	}
	a.Mu.Lock()
	a.sessionID = "main-session"
	a.Mu.Unlock()
	stdin.respond = func(request droidEnvelope) {
		if request.Method == droidMethodAddUserMessage {
			answerDroidInput(t, a, request.ID, false)
		}
	}
	return a, sink, stdin
}

func TestSteerAgentCleanupReleasesStop(t *testing.T) {
	t.Parallel()
	stopped := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-stopped:
		case <-time.After(30 * time.Second):
			t.Error("the fake process did not report completion at test cleanup")
		}
	})
	a, _, _ := newSteerAgent(t)
	go func() {
		a.Stop()
		close(stopped)
	}()
}

const steerChildID = "52af9b7b-5e82-4932-83c0-a2bf1caa2fcd"

// newBoundChildAgent gives the root and child separate stream writers.
func newBoundChildAgent(t *testing.T) (*Agent, *Agent, *bufferStdin, *bufferStdin) {
	t.Helper()
	root, sink, rootStdin := newSteerAgent(t)
	child, _, childStdin := newSteerAgent(t)
	child.Mu.Lock()
	child.sessionID = steerChildID
	child.Mu.Unlock()
	childAgentID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "droid-tool-task-1", ProviderChildKey: steerChildID, Title: "Inspect the note"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: steerChildID, Kind: bgtask.KindSubagent, ChildAgentID: childAgentID,
		ParentAgentID: root.AgentID(), Title: "Inspect the note", Status: bgtask.StatusSucceeded,
	}))
	ready := make(chan struct{})
	close(ready)
	root.childConns = map[string]*droidChildConnection{steerChildID: {ready: ready, agent: child}}
	return root, child, rootStdin, childStdin
}

// lastRequest returns the params of the last request the agent wrote.
func lastRequest(t *testing.T, stdin *bufferStdin) map[string]any {
	t.Helper()
	frames := stdin.frames()
	require.NotEmpty(t, frames, "the agent wrote no frame")
	var env struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	require.NoError(t, json.Unmarshal([]byte(frames[len(frames)-1]), &env))
	var params map[string]any
	require.NoError(t, json.Unmarshal(env.Params, &params))
	return params
}

// A send writes droid.add_user_message with the child's session id and
// queuePlacement "end_of_turn".
func TestSendChildInputWritesEndOfTurn(t *testing.T) {
	t.Parallel()
	a, _, rootStdin, childStdin := newBoundChildAgent(t)

	require.NoError(t, agenttest.SendChildInput(a, steerChildID, agent.ChildInput{Content: "hello"}))
	params := lastRequest(t, childStdin)
	assert.Equal(t, steerChildID, params["sessionId"], "the message addresses the loaded child session")
	assert.Equal(t, "hello", params["text"])
	assert.Equal(t, "end_of_turn", params["queuePlacement"], "a send queues for the child's next turn")
	assert.True(t, a.ActiveChildTurnState(steerChildID).Active, "a send arms the child's turn")
	assert.Empty(t, rootStdin.frames(), "the root stream receives no child input")
}

// A send to a running child refuses with ErrAgentBusy so the LeapMux queue
// holds the message.
func TestSendChildInputRefusesABusyChild(t *testing.T) {
	t.Parallel()
	a, child, _, childStdin := newBoundChildAgent(t)
	child.startTurn()

	err := agenttest.SendChildInput(a, steerChildID, agent.ChildInput{Content: "hello"})
	require.ErrorIs(t, err, agent.ErrAgentBusy, "a running child refuses a new message")
	assert.Empty(t, childStdin.frames(), "a refused message writes no request")
	assert.True(t, a.ActiveChildTurnState(steerChildID).Steerable,
		"a busy child is steerable, so the queue offers the message as a steer")
}

func TestSendChildInputWaitsForAnUnboundBackgroundChild(t *testing.T) {
	t.Parallel()
	a, sink, rootStdin := newSteerAgent(t)
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "droid-tool-task-1", ProviderChildKey: steerChildID, Title: "Inspect the note"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: steerChildID, Kind: bgtask.KindSubagent, ChildAgentID: childID,
		ParentAgentID: a.AgentID(), Title: "Inspect the note", Status: bgtask.StatusRunning,
	}))
	a.armChildTurn(steerChildID)
	assert.ErrorIs(t, agenttest.SendChildInput(a, steerChildID, agent.ChildInput{Content: "hello"}), agent.ErrAgentBusy)
	state := a.ActiveChildTurnState(steerChildID)
	assert.True(t, state.Active)
	assert.False(t, state.Steerable, "the root stream cannot steer the running child")
	assert.Empty(t, rootStdin.frames())
}

// A steer writes Droid's active-turn placement and needs a running turn.
func TestSteerChildInputWritesEndOfTurn(t *testing.T) {
	t.Parallel()
	a, child, _, childStdin := newBoundChildAgent(t)
	child.startTurn()

	_, err := a.SteerChildInput(steerChildID, agent.SteerRequest{Content: "more"})
	require.NoError(t, err)
	params := lastRequest(t, childStdin)
	assert.Equal(t, steerChildID, params["sessionId"])
	assert.Equal(t, "end_of_turn", params["queuePlacement"], "Droid processes this placement during a running child turn")
	assert.True(t, a.ActiveChildTurnState(steerChildID).Active, "a steer does not disarm the turn")
}

// A steer to an idle child refuses with ErrNoActiveTurn.
func TestSteerChildInputRefusesAnIdleChild(t *testing.T) {
	t.Parallel()
	a, _, _, childStdin := newBoundChildAgent(t)

	_, err := a.SteerChildInput(steerChildID, agent.SteerRequest{Content: "more"})
	require.ErrorIs(t, err, agent.ErrNoActiveTurn, "a steer needs a running turn")
	assert.Empty(t, childStdin.frames(), "a refused steer writes no request")
	assert.False(t, a.ActiveChildTurnState(steerChildID).Active)
}

// A send with no child key is refused before any request.
func TestSendChildInputRefusesAnEmptyKey(t *testing.T) {
	t.Parallel()
	a, _, stdin := newSteerAgent(t)

	err := agenttest.SendChildInput(a, "", agent.ChildInput{Content: "hello"})
	require.Error(t, err, "an empty child key is refused")
	assert.Empty(t, stdin.frames(), "a refused message writes no request")
}

func TestChildInputRefusesAnUnregisteredSession(t *testing.T) {
	t.Parallel()
	a, _, stdin := newSteerAgent(t)
	const unknown = "52af9b7b-5e82-4932-83c0-a2bf1caa2fcd"
	assert.ErrorIs(t, agenttest.SendChildInput(a, unknown, agent.ChildInput{Content: "hello"}), agent.ErrChildRouteNotReady)
	a.armChildTurn(unknown)
	_, err := a.SteerChildInput(unknown, agent.SteerRequest{Content: "guide"})
	assert.ErrorIs(t, err, agent.ErrChildRouteNotReady)
	assert.Empty(t, stdin.frames(), "an unregistered child cannot use the root stream")
}

// The turn state of one child does not affect another.
func TestActiveChildTurnStateIsPerChild(t *testing.T) {
	t.Parallel()
	a, _, _ := newSteerAgent(t)
	a.armChildTurn("child-1")

	assert.True(t, a.ActiveChildTurnState("child-1").Active)
	assert.False(t, a.ActiveChildTurnState("child-1").Steerable, "the root cannot steer a background child")
	assert.False(t, a.ActiveChildTurnState("child-2").Active, "another child is idle")

	a.disarmChildTurn("child-1")
	assert.False(t, a.ActiveChildTurnState("child-1").Active, "a disarm clears the flag")
}

// child_session_available starts the child turn and updates its registry row.
func TestChildSessionAvailableArmsTheTurn(t *testing.T) {
	t.Parallel()
	a, sink, _ := newSteerAgent(t)

	a.HandleOutput([]byte(`{"type":"notification","method":"droid.session_notification","params":{"sessionId":"main-session","notification":{"type":"child_session_available","childSessionId":"child-1","toolUseId":"tu-1","subagentType":"explorer","description":"Inspect the parser"}}}`))
	assert.True(t, a.ActiveChildTurnState("child-1").Active,
		"a spawned child starts running")
	assert.Empty(t, sink.PersistedNotifications(), "the registry carries the child announcement")
	row, ok := sink.BackgroundTask("child-1")
	require.True(t, ok)
	assert.NotEmpty(t, row.ChildAgentID)
}

// A turn end for a child session disarms that child, not the main turn.
func TestAgentTurnCompletedForAChildDisarmsTheChild(t *testing.T) {
	t.Parallel()
	a, sink, _ := newSteerAgent(t)
	a.startTurn()
	a.HandleOutput([]byte(droidChildAvailable))
	row, ok := sink.BackgroundTask("child-1")
	require.True(t, ok)

	a.HandleOutput([]byte(`{"type":"notification","method":"droid.session_notification","params":{"sessionId":"child-1","notification":{"type":"agent_turn_completed","turnId":"t-1","reason":"completed"}}}`))
	assert.False(t, a.ActiveChildTurnState("child-1").Active, "the child's turn ends")
	assert.True(t, func() bool { a.Mu.Lock(); defer a.Mu.Unlock(); return a.turnActive }(),
		"the main turn is not touched by a child's turn end")
	childRows := sink.Child(row.ChildAgentID).Messages()
	require.NotEmpty(t, childRows)
	assert.True(t, childRows[len(childRows)-1].TurnEnd, "the turn end stays in the child transcript")
}

// A turn end for the main session disarms the main turn as before.
func TestAgentTurnCompletedForTheMainSessionDisarmsTheTurn(t *testing.T) {
	t.Parallel()
	a, _, _ := newSteerAgent(t)
	a.startTurn()

	a.HandleOutput([]byte(`{"type":"notification","method":"droid.session_notification","params":{"sessionId":"main-session","notification":{"type":"agent_turn_completed","turnId":"t-1","reason":"completed"}}}`))
	assert.False(t, func() bool { a.Mu.Lock(); defer a.Mu.Unlock(); return a.turnActive }(),
		"the main turn ends")
}

// The child sends text, image bytes, and PDF bytes through its own process.
func TestSendChildInputCarriesAttachments(t *testing.T) {
	t.Parallel()
	a, child, rootStdin, childStdin := newBoundChildAgent(t)
	installDroidPDFCatalog(t, child, "child-pdf-model", []map[string]any{{"id": "child-pdf-model", "supportsPDFs": true}})

	attachments := []*leapmuxv1.Attachment{
		{Data: []byte("notes")},
		{MimeType: "image/png", Filename: "shot.png", Data: []byte{0x89, 'P', 'N', 'G'}},
		{MimeType: "application/pdf", Filename: "sample.pdf", Data: []byte("%PDF")},
	}
	require.NoError(t, agenttest.SendChildInput(a, steerChildID, agent.ChildInput{Content: "hello", Attachments: attachments}))
	params := lastRequest(t, childStdin)
	text, _ := params["text"].(string)
	assert.Contains(t, text, "hello")
	assert.Contains(t, text, "notes")
	assert.NotContains(t, text, "[image: shot.png]", "the model receives image bytes separately")
	assert.Equal(t, []any{map[string]any{
		"type": "base64", "mediaType": "image/png", "data": "iVBORw==",
	}}, params["images"])
	assert.Equal(t, []any{map[string]any{
		"type": "base64", "mediaType": "application/pdf", "data": "JVBERg==", "name": "sample.pdf",
	}}, params["files"])
	assert.Empty(t, rootStdin.frames(), "the parent process must not receive the child's attachment")
}

func bindDroidStreamChild(t *testing.T, root *Agent, childAgentID string) *Agent {
	t.Helper()
	child := bindDroidArchiveChild(t, root)
	child.sink = root.sink.ChildSink(childAgentID)
	child.onTurnEnd = func(status bgtask.Status) {
		root.closeBoundChildTurn(archiveChildID, status)
	}
	return child
}

func TestSendChildInputAfterResumeStreamsJobTwoAndClosesOnTurnEnd(t *testing.T) {
	a, sink, clock, dir, work := droidArchiveHarness(t)
	// Seed Job 1 archive on disk and a finished registry row with no in-memory childAgents/childTails (simulating resume).
	path := filepath.Join(dir, archiveChildID+".jsonl")
	appendDroidArchive(t, path,
		droidArchiveStart(archiveChildID, work),
		`{"type":"message","id":"job1-msg","message":{"role":"assistant","content":[{"type":"text","text":"JOB1_ONLY_TEXT"}]}}`,
		`{"type":"agent_turn_outcome","turnId":"turn-1","reason":"completed","resultKind":"text"}`,
	)
	childAgentID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "droid-tool-task-1", ProviderChildKey: archiveChildID, Title: "Inspect the note"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask, RowKey: archiveChildID, Kind: bgtask.KindSubagent,
		ChildAgentID: childAgentID, ParentAgentID: a.AgentID(), Title: "Inspect the note", Status: bgtask.StatusSucceeded,
	}))
	require.NoError(t, sink.CloseBackgroundTask(archiveChildID, bgtask.StatusSucceeded))
	child := bindDroidStreamChild(t, a, childAgentID)

	result, err := a.SendChildInput(archiveChildID, agent.ChildInput{Content: "run job 2"})
	require.NoError(t, err)

	a.dispatchMu.Lock()
	mappedChildID := a.childAgents[archiveChildID]
	a.dispatchMu.Unlock()
	assert.Equal(t, childAgentID, mappedChildID, "SendChildInput after resume must populate childAgents")

	a.tailMu.Lock()
	tail := a.childTails[archiveChildID]
	a.tailMu.Unlock()
	assert.Nil(t, tail, "bound child follow-up turns are owned by the child stream, not an archive tail")

	row, ok := sink.BackgroundTask(archiveChildID)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status, "SendChildInput must revive the finished child row")

	// Writing Job 2 to the archive does not replay Job 1 or duplicate Job 2.
	appendDroidArchive(t, path,
		`{"type":"message","id":"job2-msg","message":{"role":"assistant","content":[{"type":"text","text":"JOB2_LIVE_TEXT"}]}}`,
		`{"type":"agent_turn_outcome","turnId":"turn-2","reason":"completed","resultKind":"text"}`,
	)
	advanceDroidArchive(t, clock)

	deliverDroidReplyMessage(t, child, "", result.NativeReceipt.InputID, "prev", "user",
		map[string]any{"type": "text", "text": "run job 2"})
	deliverDroidReplyMessage(t, child, "", "job2-msg", result.NativeReceipt.InputID, "assistant",
		map[string]any{"type": "text", "text": "JOB2_LIVE_TEXT"})
	deliverDroidReplyEnd(t, child, result.NativeReceipt.TurnID)

	row, ok = sink.BackgroundTask(archiveChildID)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status, "bound child onTurnEnd must close the child row on Job 2 completion")
	assert.True(t, archiveRowsContain(childArchiveRows(sink, archiveChildID), "JOB2_LIVE_TEXT"),
		"bound child stream must persist Job 2 output")
	assert.False(t, archiveRowsContain(childArchiveRows(sink, archiveChildID), "JOB1_ONLY_TEXT"),
		"bound child send after resume must never replay Job 1 archive messages")
}

func TestSendChildInputDoesNotReviveWhenBoundChildDeliveryFails(t *testing.T) {
	t.Run("bound child connection error", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newSteerAgent(t)
		childAgentID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,
			SpawnSpanID:  "droid-tool-task-1", ProviderChildKey: archiveChildID, Title: "Inspect the note"})
		require.NoError(t, err)
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			Role: bgtask.RoleChildTask, RowKey: archiveChildID, Kind: bgtask.KindSubagent,
			ChildAgentID: childAgentID, ParentAgentID: a.AgentID(), Title: "Inspect the note", Status: bgtask.StatusSucceeded,
		}))
		require.NoError(t, sink.CloseBackgroundTask(archiveChildID, bgtask.StatusSucceeded))
		ready := make(chan struct{})
		close(ready)
		a.childConnMu.Lock()
		a.childConns = map[string]*droidChildConnection{
			archiveChildID: {ready: ready, err: errors.New("bound child start failed")},
		}
		a.childConnMu.Unlock()

		err = agenttest.SendChildInput(a, archiveChildID, agent.ChildInput{Content: "run job 2"})
		require.ErrorContains(t, err, "bound child start failed")
		row, ok := sink.BackgroundTask(archiveChildID)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, row.Status, "failed child delivery must not revive the finished row")
		assert.Empty(t, sink.RevivedTasks())
	})

	t.Run("bound child turn error closes revived row even without working dir", func(t *testing.T) {
		t.Parallel()
		a, child, _, _ := newBoundChildAgent(t)
		childAgentID, _, exists, err := a.sink.LookupBackgroundTask(steerChildID)
		require.NoError(t, err)
		require.True(t, exists)
		child.sink = a.sink.ChildSink(childAgentID)
		child.onTurnEnd = func(status bgtask.Status) {
			a.closeBoundChildTurn(steerChildID, status)
		}

		// newBoundChildAgent leaves workingDir empty; bound child turns do not depend on archive tail setup.
		require.NoError(t, agenttest.SendChildInput(a, steerChildID, agent.ChildInput{Content: "run job 2"}))
		_, status, exists, err := a.sink.LookupBackgroundTask(steerChildID)
		require.NoError(t, err)
		require.True(t, exists)
		assert.Equal(t, bgtask.StatusRunning, status, "bound child send must revive the row without archive tailing")

		deliverDroidReplyNotification(t, child, map[string]any{
			"type":   contracts.DroidNotificationAgentTurnCompleted,
			"turnId": "turn-err",
			"reason": contracts.DroidTurnEndReasonError,
		})
		_, status, exists, err = a.sink.LookupBackgroundTask(steerChildID)
		require.NoError(t, err)
		require.True(t, exists)
		assert.Equal(t, bgtask.StatusFailed, status, "bound child turn error must close the revived row via onTurnEnd")
	})
}

func TestSendChildInputIgnoresCorruptArchiveAndClosesOnBoundTurnEnd(t *testing.T) {
	a, sink, _, dir, _ := droidArchiveHarness(t)
	path := filepath.Join(dir, archiveChildID+".jsonl")
	// Seed a corrupt archive on disk to verify bound child sends do not depend on archive probing or tailing.
	appendDroidArchive(t, path, `{corrupt pre-send header`)

	childAgentID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "droid-tool-task-1", ProviderChildKey: archiveChildID, Title: "Inspect the note"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask, RowKey: archiveChildID, Kind: bgtask.KindSubagent,
		ChildAgentID: childAgentID, ParentAgentID: a.AgentID(), Title: "Inspect the note", Status: bgtask.StatusSucceeded,
	}))
	require.NoError(t, sink.CloseBackgroundTask(archiveChildID, bgtask.StatusSucceeded))
	child := bindDroidStreamChild(t, a, childAgentID)

	result, err := a.SendChildInput(archiveChildID, agent.ChildInput{Content: "run job 2"})
	require.NoError(t, err)
	assert.Equal(t, []string{archiveChildID}, sink.RevivedTasks(), "SendChildInput must revive the child row despite a corrupt archive on disk")

	a.tailMu.Lock()
	tail := a.childTails[archiveChildID]
	a.tailMu.Unlock()
	assert.Nil(t, tail, "bound child send must not start an archive tail")

	deliverDroidReplyMessage(t, child, "", result.NativeReceipt.InputID, "prev", "user",
		map[string]any{"type": "text", "text": "run job 2"})
	deliverDroidReplyMessage(t, child, "", "job2-msg", result.NativeReceipt.InputID, "assistant",
		map[string]any{"type": "text", "text": "PROBE_RECOVERY_JOB2"})
	deliverDroidReplyEnd(t, child, result.NativeReceipt.TurnID)

	row, exists := sink.BackgroundTask(archiveChildID)
	require.True(t, exists)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status, "bound child onTurnEnd must close the row")
	assert.True(t, archiveRowsContain(childArchiveRows(sink, archiveChildID), "PROBE_RECOVERY_JOB2"),
		"bound child stream must persist Job 2 output")
}

func TestSendChildInputKeepsActiveTailWhenChildConnectionFails(t *testing.T) {
	a, sink, clock, dir, work := droidArchiveHarness(t)
	path := filepath.Join(dir, archiveChildID+".jsonl")
	appendDroidArchive(t, path,
		droidArchiveStart(archiveChildID, work),
		`{"type":"message","id":"assistant-1","message":{"role":"assistant","content":[{"type":"text","text":"TAIL_BEFORE_FAIL"}]}}`,
	)
	a.HandleOutput([]byte(droidTaskCall))
	a.HandleOutput([]byte(droidArchiveChildAvailable(archiveChildID, "task-1")))
	testutil.RequireEventually(t, func() bool {
		return archiveRowsContain(childArchiveRows(sink, archiveChildID), "TAIL_BEFORE_FAIL")
	}, "initial archive row appears")

	a.disarmChildTurn(archiveChildID)
	ready := make(chan struct{})
	close(ready)
	a.childConnMu.Lock()
	a.childConns = map[string]*droidChildConnection{
		archiveChildID: {ready: ready, err: errors.New("child connection failed")},
	}
	a.childConnMu.Unlock()

	err := agenttest.SendChildInput(a, archiveChildID, agent.ChildInput{Content: "follow up"})
	require.ErrorContains(t, err, "child connection failed")

	a.tailMu.Lock()
	tail := a.childTails[archiveChildID]
	a.tailMu.Unlock()
	require.NotNil(t, tail)
	tail.mu.Lock()
	assert.False(t, tail.finished, "active tail must stay running when childConnection fails")
	tail.mu.Unlock()
	select {
	case <-tail.stopped:
		t.Fatal("tail.stopped must stay open when childConnection fails")
	default:
	}

	appendDroidArchive(t, path,
		`{"type":"message","id":"assistant-2","message":{"role":"assistant","content":[{"type":"text","text":"TAIL_STILL_RUNNING"}]}}`,
	)
	advanceDroidArchive(t, clock)
	testutil.RequireEventually(t, func() bool {
		return archiveRowsContain(childArchiveRows(sink, archiveChildID), "TAIL_STILL_RUNNING")
	}, "tail must keep projecting archive records after a failed childConnection")
}

type onChildSinkHook struct {
	agent.ProviderServices
	once sync.Once
	fn   func()
}

func (s *onChildSinkHook) ChildSink(childID string) agent.ProviderServices {
	s.once.Do(s.fn)
	return s.ProviderServices.ChildSink(childID)
}

func TestSendChildInputFlushesPreBindArchiveRecordInStopChildTail(t *testing.T) {
	fixture := newDroidProcessFixture(t, "")
	t.Setenv(droidHomeEnv, fixture.home)
	a, sink := fixture.root, fixture.sink
	clock := testutil.NewQuartzMock(t)
	a.clock = clock

	work := a.workingDir
	dir := filepath.Join(fixture.home, ".factory", "sessions", droidSanitizeCwd(work))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, droidChildConnectionSessionID+".jsonl")
	appendDroidArchive(t, path,
		droidArchiveStart(droidChildConnectionSessionID, work),
		`{"type":"message","id":"assistant-1","message":{"role":"assistant","content":[{"type":"text","text":"PRE_BIND_INITIAL"}]}}`,
	)

	// Start an active archive tail for the registered child.
	a.dispatchMu.Lock()
	if a.childAgents == nil {
		a.childAgents = make(map[string]string)
	}
	row, ok := sink.BackgroundTask(droidChildConnectionSessionID)
	require.True(t, ok)
	a.childAgents[droidChildConnectionSessionID] = row.ChildAgentID
	a.dispatchMu.Unlock()
	a.startChildTail(droidChildConnectionSessionID)
	testutil.RequireEventually(t, func() bool {
		return archiveRowsContain(childArchiveRows(sink, droidChildConnectionSessionID), "PRE_BIND_INITIAL")
	}, "initial archive row appears")

	// Append an unread record inside ChildSink (strictly after pollChildTail and before stopChildTail).
	a.sink = agent.DecorateProviderServices(a.sink, func(direct agent.ProviderServices) agent.ProviderServices {
		return &onChildSinkHook{
			ProviderServices: direct,
			fn: func() {
				appendDroidArchive(t, path,
					`{"type":"message","id":"assistant-during-connect","message":{"role":"assistant","content":[{"type":"text","text":"FLUSHED_BY_STOP_CHILD_TAIL"}]}}`,
				)
			},
		}
	})

	require.NoError(t, agenttest.SendChildInput(a, droidChildConnectionSessionID, agent.ChildInput{Content: "follow up"}))
	assert.True(t, archiveRowsContain(childArchiveRows(sink, droidChildConnectionSessionID), "FLUSHED_BY_STOP_CHILD_TAIL"),
		"stopChildTail during SendChildInput must flush records appended while childConnection ran")
	a.tailMu.Lock()
	tail := a.childTails[droidChildConnectionSessionID]
	a.tailMu.Unlock()
	require.NotNil(t, tail)
	tail.mu.Lock()
	assert.True(t, tail.finished)
	tail.mu.Unlock()
	select {
	case <-tail.stopped:
	default:
		t.Fatal("tail.stopped must be closed after SendChildInput")
	}
}

func TestSendChildInputErrorDoesNotReviveBackgroundTask(t *testing.T) {
	t.Parallel()
	root, child, rootSink, _, _, childStdin := newBoundChildReplyHarness(t)
	require.NoError(t, rootSink.CloseBackgroundTask(steerChildID, bgtask.StatusSucceeded))
	childStdin.respond = func(request droidEnvelope) {
		if request.Method == droidMethodAddUserMessage {
			answerDroidInput(t, child, request.ID, true)
		}
	}

	_, err := root.SendChildInput(steerChildID, agent.ChildInput{Content: "refused by child"})
	require.ErrorContains(t, err, "input refused")
	assert.Empty(t, rootSink.RevivedTasks(), "a failed bound sendNativeInput must not call ReviveBackgroundTask")
	row, ok := rootSink.BackgroundTask(steerChildID)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

func TestSteerChildInputUnidentifiedAndPartialReturnsRPCError(t *testing.T) {
	t.Parallel()
	cases := map[string]agent.SteerRequest{
		"unidentified":   {Content: "no id"},
		"InputID only":   {InputID: "in-only", Content: "partial 1"},
		"AttemptID only": {AttemptID: "att-only", Content: "partial 2"},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, child, _, childSink, _, childStdin := newBoundChildReplyHarness(t)
			child.startTurn()
			childStdin.respond = func(request droidEnvelope) {
				if request.Method == droidMethodAddUserMessage {
					answerDroidInput(t, child, request.ID, true)
				}
			}

			_, err := root.SteerChildInput(steerChildID, req)
			require.ErrorContains(t, err, "input refused")
			child.dispatchMu.Lock()
			assert.Empty(t, child.pendingSteers)
			child.dispatchMu.Unlock()
			assert.Empty(t, childSink.SteerResolutions())
		})
	}
}
