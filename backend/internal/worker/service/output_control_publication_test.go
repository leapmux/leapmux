package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/eventjournal"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type controlFailureLogObserver struct {
	slog.Handler
	observe func(slog.Record)
}

func (observer controlFailureLogObserver) Handle(_ context.Context, record slog.Record) error {
	observer.observe(record)
	return nil
}

type failedControlMutationStore struct {
	db.DBTX
	queryRow func(context.Context, string, ...any) *sql.Row
	query    func(context.Context, string, ...any) (*sql.Rows, error)
}

func (store failedControlMutationStore) QueryRowContext(ctx context.Context, query string, arguments ...any) *sql.Row {
	return store.queryRow(ctx, query, arguments...)
}

func (store failedControlMutationStore) QueryContext(ctx context.Context, query string, arguments ...any) (*sql.Rows, error) {
	return store.query(ctx, query, arguments...)
}

func TestControlPublicationFailureLogsReleaseTheMutationBeforeCallbacks(t *testing.T) {
	for _, boundary := range []string{"publication state read", "cancellation state read", "cancellation delete", "full clear delete"} {
		t.Run(boundary, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			const agentID = "control-failure-log-reentry"
			createClaimTestAgent(t, svc, agentID)
			sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
			sink.SetTurnState(agent.TurnState{Active: true}, 1)
			nonBlocking := boundary == "cancellation delete" || boundary == "full clear delete"
			require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
				RequestID: "original", Payload: []byte(`{"native":"original request"}`), NonBlocking: nonBlocking,
			}))
			original := requireLookupControlRequest(t, t.Context(), svc.Output, agentID, "original")
			svc.Output.WaitActivityRefreshes()
			svc.Output.queries = db.New(failedControlMutationStore{DBTX: svc.DB,
				queryRow: func(ctx context.Context, query string, arguments ...any) *sql.Row {
					fail := len(arguments) > 1 && arguments[1] == "original" && ((boundary == "publication state read" || boundary == "cancellation state read") && strings.Contains(query, "-- name: GetControlResponseAnswer :one") ||
						boundary == "cancellation delete" && strings.Contains(query, "-- name: CancelControlRequest :one"))
					if fail {
						return svc.DB.QueryRowContext(ctx, "SELECT missing_control_failure_column")
					}
					return svc.DB.QueryRowContext(ctx, query, arguments...)
				},
				query: func(ctx context.Context, query string, arguments ...any) (*sql.Rows, error) {
					if boundary == "full clear delete" && strings.Contains(query, "-- name: DeleteControlRequestsByAgentID :many") {
						return svc.DB.QueryContext(ctx, "SELECT missing_control_failure_column")
					}
					return svc.DB.QueryContext(ctx, query, arguments...)
				},
			})
			activity := svc.Output.activityFor(agentID, agentID)
			var logs int
			var mutexFree bool
			var callbackErr error
			previousLogger := slog.Default()
			slog.SetDefault(slog.New(controlFailureLogObserver{Handler: slog.NewTextHandler(io.Discard, nil), observe: func(record slog.Record) {
				if record.Level != slog.LevelError {
					return
				}
				belongs := false
				record.Attrs(func(attribute slog.Attr) bool {
					belongs = belongs || attribute.Key == "agent_id" && attribute.Value.String() == agentID
					return true
				})
				if !belongs {
					return
				}
				logs++
				mutexFree = activity.controlMu.TryLock()
				if !mutexFree {
					return
				}
				activity.controlMu.Unlock()
				callbackErr = sink.PublishControlRequest(agent.ControlRequest{RequestID: "from-log", Payload: []byte(`{"native":"logger request"}`)})
			}}))
			defer slog.SetDefault(previousLogger)
			switch boundary {
			case "publication state read":
				require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "original", Payload: original.Payload}))
			case "cancellation state read", "cancellation delete":
				sink.CancelControlRequest("original")
			case "full clear delete":
				svc.Output.ClearAgentRuntimeState(agentID)
			}
			assert.Equal(t, 1, logs, "retain the original failure report")
			assert.True(t, mutexFree, "the configured logger must run after control mutation release")
			if mutexFree {
				require.NoError(t, callbackErr)
				stored := requireLookupControlRequest(t, t.Context(), svc.Output, agentID, "from-log")
				assert.NotEmpty(t, stored.ClaimToken)
			}
			after, found, err := svc.Output.LookupControlRequest(t.Context(), agentID, "original")
			require.NoError(t, err)
			if boundary == "cancellation state read" {
				assert.False(t, found)
			} else {
				require.True(t, found)
				assert.Equal(t, original, after)
			}
		})
	}
}

func TestControlPublicationWatcherCanPublishAnotherRequestSynchronously(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"publish", "cancel", "clear all", "stop", "finalize"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			svc, _, _ := setupTestService(t)
			const agentID = "control-publication-reentry"
			createClaimTestAgent(t, svc, agentID)
			sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
			if operation == "stop" {
				_, err := svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: agentID, WorkingDir: t.TempDir()}, sink, claudetest.StartSilent)
				require.NoError(t, err)
			}
			sink.UpdateSessionID("native-session")
			sink.SetTurnState(agent.TurnState{Active: true}, 1)
			payload := []byte(`{"type":"control_request","request_id":"original","request":{"tool_name":"ExitPlanMode"}}`)
			request := agent.ControlRequest{RequestID: "original", Payload: payload}
			require.NoError(t, sink.PublishControlRequest(request))
			original := requireLookupControlRequest(t, ctx, svc.Output, agentID, request.RequestID)
			var answer db.ControlResponseAnswer
			if operation == "finalize" {
				response := []byte(`{"response":{"request_id":"original","response":{"behavior":"deny","message":"Please revise the plan."}}}`)
				deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
					AgentID: agentID, RequestID: original.RequestID, ClaimToken: original.ClaimToken,
					AgentSessionID: original.AgentSessionID,
					RequestPayload: original.Payload, ResponseContent: response, ResolvedContent: response,
				}, true, "")
				require.NoError(t, err)
				require.NotEmpty(t, deliveryID)
				recorded, lookupErr := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{AgentID: agentID, RequestID: original.RequestID, ClaimToken: original.ClaimToken})
				require.NoError(t, lookupErr)
				rows, err := svc.Queries.SetControlDeliveryState(ctx, db.SetControlDeliveryStateParams{
					ID:    recorded.DeliveryID,
					State: storedStateDelivered, RequiredState: storedStatePending,
				})
				require.NoError(t, err)
				require.Equal(t, int64(1), rows)
				answer, err = svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{AgentID: agentID, RequestID: original.RequestID, ClaimToken: original.ClaimToken})
				require.NoError(t, err)
			}
			var once sync.Once
			nestedDone := make(chan struct{})
			observerResult := make(chan error, 1)
			var nestedErr error
			var kindsMu sync.Mutex
			var kinds []string
			rec := newControlPublicationRecorder(t, svc, agentID)
			writer := &turnAdmissionWatchingWriter{testResponseWriter: &testResponseWriter{channelID: "control-publication-reentry-wire"}}
			writer.onEvent = func(event *leapmuxv1.AgentEvent) {
				if event.GetAgentMessage() != nil {
					kindsMu.Lock()
					kinds = append(kinds, "message")
					kindsMu.Unlock()
				}
			}
			prevFact := svc.Watchers.recordAgentFact
			svc.Watchers.recordAgentFact = func(id string, fact semanticevents.AgentFactInput) {
				if prevFact != nil {
					prevFact(id, fact)
				}
				if id == agentID && fact.ControlCancel != nil && fact.ControlCancel.RequestID == request.RequestID {
					kindsMu.Lock()
					kinds = append(kinds, "cancel")
					kindsMu.Unlock()
				}
			}
			prevControlsChanged := svc.Output.onControlsChanged
			svc.Output.onControlsChanged = func(id string, requested bool) {
				if prevControlsChanged != nil {
					prevControlsChanged(id, requested)
				}
				if id != agentID {
					return
				}
				invoke := false
				once.Do(func() { invoke = true })
				if !invoke {
					return
				}
				go func() {
					defer close(nestedDone)
					if operation == "stop" {
						sink.SetTurnState(agent.TurnState{}, 2)
						sink.SetTurnState(agent.TurnState{Active: true}, 3)
					}
					nestedErr = sink.PublishControlRequest(agent.ControlRequest{RequestID: "reentrant", Payload: []byte(`{"native":"replacement request"}`)})
				}()
				select {
				case <-nestedDone:
					observerResult <- nil
				case <-time.After(30 * time.Second):
					observerResult <- errors.New("the control watcher retained the mutation mutex during request reentry")
				}
			}
			registerAgentWatch(svc, writer.channelID, agentID, writer)
			completed := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "publish":
					err = sink.PublishControlRequest(request)
				case "cancel":
					sink.CancelControlRequest(request.RequestID)
				case "clear all":
					svc.Output.ClearPendingControlRequests(agentID)
				case "stop":
					var target agent.StopTarget
					target, err = svc.Agents.CaptureStopTarget(agentID)
					if err == nil {
						svc.Output.NoteAgentStopRequested(agentID, agentID).Delivered(target)
					}
				case "finalize":
					err = svc.finalizeControlResponse(t.Context(), answer)
				}
				completed <- err
			}()
			select {
			case err := <-completed:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("the control operation did not finish")
			}
			select {
			case <-nestedDone:
			case <-ctx.Done():
				t.Fatal("the watcher did not finish its new request")
			}
			assert.NoError(t, nestedErr)
			assert.NoError(t, <-observerResult)
			stored := requireLookupControlRequest(t, ctx, svc.Output, agentID, "reentrant")
			assert.NotEmpty(t, stored.ClaimToken)
			assert.NotEqual(t, original.ClaimToken, stored.ClaimToken)
			activity := svc.Output.activityFor(agentID, agentID)
			activity.mu.Lock()
			retained := activity.pendingControl["reentrant"]
			activity.mu.Unlock()
			assert.Equal(t, stored.ClaimToken, retained.claimToken)
			var replacementDelivered bool
			for _, req := range rec.latestControls() {
				if req.GetRequestId() == "reentrant" {
					replacementDelivered = true
					assert.Equal(t, stored.ClaimToken, req.GetClaimToken())
				}
			}
			assert.True(t, replacementDelivered)
			if operation != "publish" {
				var canceledOriginal bool
				for _, cancelFact := range rec.cancellationSnapshot() {
					if cancelFact.RequestID == request.RequestID {
						canceledOriginal = true
						assert.Equal(t, original.ClaimToken, cancelFact.ClaimToken)
					}
				}
				assert.True(t, canceledOriginal, "expected ControlCancel fact for %q", request.RequestID)
			}
			if operation == "finalize" {
				kindsMu.Lock()
				gotKinds := append([]string(nil), kinds...)
				kindsMu.Unlock()
				require.GreaterOrEqual(t, len(gotKinds), 2)
				assert.Equal(t, []string{"cancel", "message"}, gotKinds[:2])
			}
		})
	}
}

type observedControlRead struct {
	db.DBTX
	read func(context.Context, string, ...any) *sql.Row
}

type observedControlStore struct {
	db.DBTX
	store func(context.Context, string, ...any) *sql.Row
	get   func(context.Context, string, ...any) *sql.Row
}

func (q observedControlStore) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if q.store != nil && strings.Contains(query, "-- name: StoreControlRequest :one") {
		return q.store(ctx, query, args...)
	}
	if q.get != nil && strings.Contains(query, "-- name: GetControlRequest :one") {
		return q.get(ctx, query, args...)
	}
	return q.DBTX.QueryRowContext(ctx, query, args...)
}

func (q observedControlRead) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: GetControlRequest :one") || strings.Contains(query, "-- name: CancelControlRequest :one") {
		return q.read(ctx, query, args...)
	}
	return q.DBTX.QueryRowContext(ctx, query, args...)
}

// controlPublicationRecorder captures Option 1b AgentControlsState publications
// from PrivateEvents in exact publication order alongside ControlCancel facts
// emitted through WatcherManager.
type controlPublicationRecorder struct {
	mu            sync.Mutex
	states        [][]*leapmuxv1.AgentControlRequest
	cancellations []semanticevents.AgentControlCancelFact
}

func newControlPublicationRecorder(t *testing.T, svc *Service, agentID string) *controlPublicationRecorder {
	t.Helper()
	svc.Output.WaitActivityRefreshes()
	rec := &controlPublicationRecorder{}
	var live atomic.Bool
	subCtx, subCancel := context.WithCancel(context.Background())
	subDone := make(chan error, 1)
	bootstrapped := make(chan struct{})
	var bootOnce sync.Once
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	opts := PrivateSubscribeOptions{
		Domains: map[leapmuxv1.WorkerStateDomain]bool{
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS: true,
		},
		Visible: func(evt *leapmuxv1.WorkerPrivateEvent) bool {
			if !privateEventVisible(caller, evt) {
				return false
			}
			if live.Load() {
				if ctrl := evt.GetStateUpdate().GetAgentControls(); ctrl != nil && ctrl.GetAgentId() == agentID {
					cloned := make([]*leapmuxv1.AgentControlRequest, len(ctrl.GetRequests()))
					for i, req := range ctrl.GetRequests() {
						cloned[i] = proto.CloneOf(req)
					}
					rec.mu.Lock()
					rec.states = append(rec.states, cloned)
					rec.mu.Unlock()
				}
			}
			return true
		},
	}
	go func() {
		subDone <- svc.PrivateEvents.SnapshotAndSubscribe(
			subCtx,
			svc.RegisteredBy(),
			opts,
			func(ctx context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
				return svc.buildPrivateEventsSnapshot(ctx, caller, opts)
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					bootOnce.Do(func() { close(bootstrapped) })
				}
				return nil
			},
		)
	}()
	t.Cleanup(func() {
		subCancel()
		err := <-subDone
		_ = err
	})
	<-bootstrapped
	live.Store(true)

	prevFact := svc.Watchers.recordAgentFact
	svc.Watchers.recordAgentFact = func(id string, fact semanticevents.AgentFactInput) {
		if prevFact != nil {
			prevFact(id, fact)
		}
		if id == agentID && fact.ControlCancel != nil {
			rec.mu.Lock()
			rec.cancellations = append(rec.cancellations, *fact.ControlCancel)
			rec.mu.Unlock()
		}
	}
	return rec
}

func (r *controlPublicationRecorder) publishedStates() [][]*leapmuxv1.AgentControlRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]*leapmuxv1.AgentControlRequest(nil), r.states...)
}

func (r *controlPublicationRecorder) latestControls() []*leapmuxv1.AgentControlRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.states) == 0 {
		return nil
	}
	return append([]*leapmuxv1.AgentControlRequest(nil), r.states[len(r.states)-1]...)
}

func (r *controlPublicationRecorder) cancellationSnapshot() []semanticevents.AgentControlCancelFact {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]semanticevents.AgentControlCancelFact(nil), r.cancellations...)
}

func TestControlCancellationBroadcastsTheRemovedInstanceToken(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	payload := []byte(`{"id":7,"method":"item/commandExecution/requestApproval"}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "request", Payload: payload}))
	require.Len(t, rec.latestControls(), 1)
	first := rec.latestControls()[0]
	sink.CancelControlRequest("request")
	assert.Empty(t, rec.latestControls())
	require.Len(t, rec.cancellationSnapshot(), 1)
	require.Equal(t, first.ClaimToken, rec.cancellationSnapshot()[0].ClaimToken)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "request", Payload: payload}))
	require.Len(t, rec.latestControls(), 1)
	second := rec.latestControls()[0]
	require.NotEqual(t, first.ClaimToken, second.ClaimToken)
	svc.Output.ClearPendingControlRequests("agent-1")
	assert.Empty(t, rec.latestControls())
	require.Len(t, rec.cancellationSnapshot(), 2)
	require.Equal(t, second.ClaimToken, rec.cancellationSnapshot()[1].ClaimToken)
}

func TestControlPublicationStoresTheBroadcastPayloadAndClaim(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	payload := []byte(` {"jsonrpc":"2.0", "id":7,"wide":9007199254740993} `)
	var previousToken string
	for i := range 2 {
		if i > 0 {
			sink.CancelControlRequest("7")
		}
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "7", Payload: payload}))
		stored := requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "7")
		requests := rec.latestControls()
		require.Len(t, requests, 1)
		request := requests[0]
		assert.Equal(t, payload, stored.Payload)
		assert.Equal(t, stored.Payload, request.Payload)
		assert.NotEmpty(t, stored.ClaimToken)
		assert.Equal(t, stored.ClaimToken, request.ClaimToken)
		assert.NotEqual(t, previousToken, request.ClaimToken)
		assert.Equal(t, "7", request.RequestId)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, request.AgentProvider)
		previousToken = request.ClaimToken
	}
}

func TestControlPublicationPersistsAndBroadcastsSourceSequence(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	request := agent.ControlRequest{RequestID: "dialog", Payload: []byte(` {"id":"dialog","method":"select"} `), SourceSeq: 23}
	require.NoError(t, sink.PublishControlRequest(request))
	stored := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "dialog")
	assert.Equal(t, request.SourceSeq, stored.SourceSeq)
	assert.Equal(t, request.Payload, stored.Payload)
	require.Len(t, rec.latestControls(), 1)
	assert.Equal(t, request.SourceSeq, rec.latestControls()[0].SourceSeq)
	request.SourceSeq = 0
	require.NoError(t, sink.PublishControlRequest(request))
	require.Len(t, rec.publishedStates(), 2)
	require.Len(t, rec.latestControls(), 1)
	assert.Equal(t, int64(23), rec.latestControls()[0].SourceSeq)
}

func TestControlPublicationDoesNotPublishAfterStorageFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	writer := newTestWatcher("control-test")
	registerAgentWatch(svc, "control-test", "agent-1", writer)
	_, err := svc.DB.ExecContext(context.Background(), `CREATE TRIGGER reject_control_request
		BEFORE INSERT ON control_requests BEGIN SELECT RAISE(ABORT, 'control storage unavailable'); END`)
	require.NoError(t, err)
	payload := []byte(`{"jsonrpc":"2.0","id":7,"method":"item/tool/requestUserInput","params":{}}`)
	require.ErrorContains(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "7", NonBlocking: true, Payload: payload}), "control storage unavailable")
	assert.Zero(t, writer.streamCount.Load(), "a failed insert must not publish a WatchEvents frame")
	for _, state := range rec.publishedStates() {
		assert.Empty(t, state, "a failed insert must not publish a control request")
	}
	state := svc.Output.activityFor("agent-1", "agent-1")
	state.mu.Lock()
	defer state.mu.Unlock()
	assert.Empty(t, state.pendingControl)
}

func TestControlPublicationKeepsClaimOnRepeatedAnnouncement(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	svc.EnableSemanticEvents()
	t.Cleanup(func() {
		svc.Shutdown()
		svc.FinalizeSemanticEvents(true)
	})
	journal := svc.semanticEvents.journal.Load()
	require.NotNil(t, journal)
	tab := eventjournal.Tab{Type: leapmuxv1.TabType_TAB_TYPE_AGENT, ID: "agent-1"}
	createClaimTestAgent(t, svc, "agent-1")
	_, start, err := journal.Open(t.Context(), tab, nil)
	require.NoError(t, err)
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
	payload := []byte(`{"id":7,"request_id":"permission-1","method":"interaction/requestPermission"}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "permission-1", Payload: payload}))
	first := requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "permission-1")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "permission-1", Payload: payload}))
	repeated := requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "permission-1")
	assert.Equal(t, first.ClaimToken, repeated.ClaimToken, "a repeated announcement belongs to the same request instance")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "permission-1", Payload: []byte(`{"id":7,"request_id":"permission-1","changed":true}`)}))
	changed := requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "permission-1")
	assert.NotEqual(t, first.ClaimToken, changed.ClaimToken, "a revised request starts a new instance")
	reader, _, err := journal.Open(t.Context(), tab, start.GetCursor())
	require.NoError(t, err)
	records, _, err := reader.Read(t.Context(), start.GetAfterSequence())
	require.NoError(t, err)
	var lifecycle []*leapmuxv1.SemanticTabFact
	for _, record := range records {
		fact := record.GetRecord().GetFact()
		if fact.GetAgentRequest() != nil || fact.GetAgentRequestEnded() != nil {
			lifecycle = append(lifecycle, fact)
		}
	}
	require.Len(t, lifecycle, 3)
	opened, ended, replacement := lifecycle[0].GetAgentRequest(), lifecycle[1].GetAgentRequestEnded(), lifecycle[2].GetAgentRequest()
	require.NotNil(t, opened)
	require.NotNil(t, ended, "replacement must end the earlier request before the new opening")
	require.NotNil(t, replacement)
	assert.Equal(t, journal.RequestInstance(tab.ID, first.ClaimToken), opened.GetRequestInstance())
	assert.Equal(t, opened.GetRequestInstance(), ended.GetRequestInstance())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, ended.GetState())
	assert.Equal(t, journal.RequestInstance(tab.ID, changed.ClaimToken), replacement.GetRequestInstance())
}

func TestControlPublicationReannouncementAfterRetentionPruneRecordsNoDuplicateOpening(t *testing.T) {
	t.Parallel()
	for _, nonBlocking := range []bool{false, true} {
		name := "blocking"
		if nonBlocking {
			name = "non-blocking"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			svc.EnableSemanticEvents()
			t.Cleanup(func() {
				svc.Shutdown()
				svc.FinalizeSemanticEvents(true)
			})
			journal := svc.semanticEvents.journal.Load()
			require.NotNil(t, journal)
			const agentID = "agent-1"
			tab := eventjournal.Tab{Type: leapmuxv1.TabType_TAB_TYPE_AGENT, ID: agentID}
			createClaimTestAgent(t, svc, agentID)
			_, start, err := journal.Open(t.Context(), tab, nil)
			require.NoError(t, err)
			sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
			payload := []byte(`{"id":7,"request_id":"permission-1","method":"interaction/requestPermission"}`)
			req := agent.ControlRequest{RequestID: "permission-1", NonBlocking: nonBlocking, Payload: payload}
			require.NoError(t, sink.PublishControlRequest(req))

			// Wait for the opening to commit and verify it landed.
			reader, _, err := journal.Open(t.Context(), tab, start.GetCursor())
			require.NoError(t, err)
			records, _, err := reader.Read(t.Context(), start.GetAfterSequence())
			require.NoError(t, err)
			var afterFirst int64
			openings := 0
			for _, frame := range records {
				if rec := frame.GetRecord(); rec != nil {
					afterFirst = rec.GetSequence()
					if rec.GetFact().GetAgentRequest() != nil {
						openings++
					}
				}
			}
			require.Equal(t, 1, openings)

			// Simulate retention pruning of the original opening entry from SQLite.
			_, err = svc.DB.ExecContext(t.Context(), `DELETE FROM semantic_event_entries WHERE tab_type = ? AND tab_id = ?`,
				leapmuxv1.TabType_TAB_TYPE_AGENT, agentID)
			require.NoError(t, err)

			// Subscribe on PrivateEvents controls to verify claim reuse still
			// publishes to live subscribers while skipping the semantic journal.
			rec := newControlPublicationRecorder(t, svc, agentID)

			// Re-announcing the same request reuses the claim and must not append
			// a duplicate AgentRequest fact even though the original row was pruned.
			require.NoError(t, sink.PublishControlRequest(req))
			firstStored := requireLookupControlRequest(t, t.Context(), svc.Output, agentID, "permission-1")
			// Re-announcing with the explicit matching InstanceID also reuses the
			// active claim without appending a duplicate opening.
			explicitReuse := req
			explicitReuse.InstanceID = firstStored.ClaimToken
			require.NoError(t, sink.PublishControlRequest(explicitReuse))

			var liveDelivered int
			for _, state := range rec.publishedStates() {
				for _, cr := range state {
					if cr.GetRequestId() == "permission-1" {
						liveDelivered++
					}
				}
			}
			assert.Equal(t, 2, liveDelivered, "live subscribers must still receive re-announced control requests")

			// Publish a distinct request to prove the journal is still recording
			// new openings and to flush the barrier.
			require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
				RequestID:   "permission-2",
				NonBlocking: nonBlocking,
				Payload:     []byte(`{"id":8,"request_id":"permission-2","method":"interaction/requestPermission"}`),
			}))
			readerAfter, _, err := journal.Open(t.Context(), tab, start.GetCursor())
			require.NoError(t, err)
			afterRecords, _, err := readerAfter.Read(t.Context(), afterFirst)
			require.NoError(t, err)
			var seen []string
			for _, frame := range afterRecords {
				if reqFact := frame.GetRecord().GetFact().GetAgentRequest(); reqFact != nil {
					seen = append(seen, reqFact.GetRequestId())
				}
			}
			assert.Equal(t, []string{"permission-2"}, seen, "claim reuse must not record a second AgentRequest after retention prune")
		})
	}
}

func TestControlPublicationCancellationKeepsAReplacementInstance(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	request := agent.ControlRequest{RequestID: "jsonrpc:7", InstanceID: "first-instance", Payload: []byte(`{"id":7,"method":"approve"}`)}
	require.NoError(t, sink.PublishControlRequest(request))
	request.InstanceID = "second-instance"
	require.NoError(t, sink.PublishControlRequest(request))
	sink.CancelControlRequestInstance(request.RequestID, "first-instance")
	row := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", request.RequestID)
	assert.Equal(t, "second-instance", row.ClaimToken)
	sink.CancelControlRequestInstance(request.RequestID, "second-instance")
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", request.RequestID)
}

func TestControlPublicationStartsANewClaimForAnotherProviderSession(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
	request := agent.ControlRequest{RequestID: "same-request", Payload: []byte(`{"question":"Choose one"}`), SourceSeq: 10}
	sink.UpdateSessionID("old-session")
	require.NoError(t, sink.PublishControlRequest(request))
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", request.RequestID)
	sink.UpdateSessionID("new-session")
	request.SourceSeq = 20
	require.NoError(t, sink.PublishControlRequest(request))
	after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", request.RequestID)
	require.NotEqual(t, before.ClaimToken, after.ClaimToken)
	require.Equal(t, "new-session", after.AgentSessionID)
	require.Equal(t, int64(20), after.SourceSeq)
	require.Equal(t, before.Payload, after.Payload)
}

func TestControlPublicationConcurrentAnnouncementsShareOneClaim(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	const count = 8
	errors := make(chan error, count)
	for range count {
		go func() {
			errors <- sink.PublishControlRequest(agent.ControlRequest{RequestID: "same", Payload: []byte(`{"id":1,"request_id":"same"}`)})
		}()
	}
	for range count {
		require.NoError(t, <-errors)
	}
	stored := requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "same")
	states := rec.publishedStates()
	require.Len(t, states, count)
	for _, state := range states {
		require.Len(t, state, 1)
		assert.Equal(t, stored.ClaimToken, state[0].ClaimToken)
	}
}

type testControlRequestParams struct {
	AgentID        string
	AgentSessionID string
	NativeTurnID   string
	NativeInputIDs []string
	RequestID      string
	Payload        []byte
	ClaimToken     string
	SourceSeq      int64
	NonBlocking    bool
	Plan           string // the plan that a blocking request asks to approve
}

func createTestControlRequest(t *testing.T, ctx context.Context, output *OutputHandler, params testControlRequestParams) {
	t.Helper()
	if params.NonBlocking {
		_, err := output.queries.StoreControlRequest(ctx, db.StoreControlRequestParams{
			AgentID:        params.AgentID,
			AgentSessionID: params.AgentSessionID,
			RequestID:      params.RequestID,
			Payload:        params.Payload,
			ClaimToken:     params.ClaimToken,
			SourceSeq:      params.SourceSeq,
		})
		require.NoError(t, err)
		return
	}
	output.controls.upsertBlocking(blockingControlRecord{
		AgentID:        params.AgentID,
		AgentSessionID: params.AgentSessionID,
		NativeTurnID:   params.NativeTurnID,
		NativeInputIDs: params.NativeInputIDs,
		RequestID:      params.RequestID,
		Payload:        params.Payload,
		ClaimToken:     params.ClaimToken,
		SourceSeq:      params.SourceSeq,
		Plan:           params.Plan,
		CreatedAt:      nowMillis(),
	})
}

func requireLookupControlRequest(t *testing.T, ctx context.Context, output *OutputHandler, agentID, requestID string) storedControlRequest {
	t.Helper()
	req, found, err := output.LookupControlRequest(ctx, agentID, requestID)
	require.NoError(t, err)
	require.True(t, found, "expected control request %q for agent %q", requestID, agentID)
	return req
}

func requireNoControlRequest(t *testing.T, ctx context.Context, output *OutputHandler, agentID, requestID string) {
	t.Helper()
	_, found, err := output.LookupControlRequest(ctx, agentID, requestID)
	require.NoError(t, err)
	require.False(t, found, "expected no control request %q for agent %q", requestID, agentID)
}

func TestControlPublicationReadFailureKeepsTheCurrentInstance(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "request", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	svc.Output.queries = db.New(observedControlRead{DBTX: svc.DB, read: func(ctx context.Context, _ string, _ ...any) *sql.Row {
		return svc.DB.QueryRowContext(ctx, "SELECT missing_control_column")
	}})
	require.ErrorContains(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "request", NonBlocking: true, Payload: []byte(`{"changed":true}`)}), "read the pending control request")
	after, err := svc.Queries.GetControlRequest(t.Context(), db.GetControlRequestParams{AgentID: "agent-1", RequestID: "request"})
	require.NoError(t, err)
	assert.Equal(t, before.ClaimToken, after.ClaimToken)
	assert.Equal(t, before.Payload, after.Payload)
	for _, state := range rec.publishedStates() {
		for _, req := range state {
			assert.Equal(t, before.ClaimToken, req.GetClaimToken())
			assert.Equal(t, before.Payload, req.GetPayload())
		}
	}
}

func TestControlPublicationStoreFailureKeepsTheCurrentInstance(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "request", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_control_replacement
		BEFORE INSERT ON control_requests BEGIN SELECT RAISE(ABORT, 'control replacement unavailable'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "request", NonBlocking: true, Payload: []byte(`{"changed":true}`)}), "control replacement unavailable")
	after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	assert.Equal(t, before, after)
	for _, state := range rec.publishedStates() {
		for _, req := range state {
			assert.Equal(t, before.ClaimToken, req.GetClaimToken())
			assert.Equal(t, before.Payload, req.GetPayload())
		}
	}
}

func TestControlPublicationRenewsAnUnknownLiveAssociation(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	publishStopControl(t, sink, "request")
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	st := svc.Output.activityFor("agent-1", "agent-1")
	st.mu.Lock()
	st.pendingControl = nil
	st.mu.Unlock()
	publishStopControl(t, sink, "request")
	after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	assert.Equal(t, before.Payload, after.Payload)
	assert.NotEqual(t, before.ClaimToken, after.ClaimToken)
}

func TestControlPublicationAddsASequenceAfterAnUnsequencedAnnouncement(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	request := agent.ControlRequest{RequestID: "request", Payload: []byte(`{"question":"Choose one"}`)}
	require.NoError(t, sink.PublishControlRequest(request))
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	request.SourceSeq = 37
	require.NoError(t, sink.PublishControlRequest(request))
	after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	assert.Equal(t, before.ClaimToken, after.ClaimToken)
	assert.Equal(t, int64(37), after.SourceSeq)
}

func TestControlPublicationKeepsOwnershipDuringATurnOrProcessChange(t *testing.T) {
	for _, boundary := range []string{"turn", "process"} {
		t.Run(boundary, func(t *testing.T) {
			t.Parallel()
			svc, _, oldSink, _ := stopOwnershipFixture(t)
			request := agent.ControlRequest{RequestID: "request", Payload: []byte(`{"question":"Choose one"}`), SourceSeq: 11}
			require.NoError(t, oldSink.PublishControlRequest(request))
			before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
			entered, release := make(chan struct{}), make(chan struct{})
			var reads atomic.Int32
			svc.Output.WaitActivityRefreshes()
			svc.Output.queries = db.New(observedControlRead{DBTX: svc.DB, read: func(ctx context.Context, query string, args ...any) *sql.Row {
				if reads.Add(1) == 1 {
					close(entered)
					<-release
				}
				return svc.DB.QueryRowContext(ctx, query, args...)
			}})
			oldDone := make(chan error, 1)
			go func() { oldDone <- oldSink.PublishControlRequest(request) }()
			<-entered
			newSink := oldSink
			if boundary == "turn" {
				oldSink.SetTurnState(agent.TurnState{}, 2)
				oldSink.SetTurnState(agent.TurnState{Active: true}, 3)
			} else {
				newSink = newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
				svc.Output.NoteAgentProcessStarted("agent-1")
				newSink.SetTurnState(agent.TurnState{Active: true}, 1)
			}
			close(release)
			require.NoError(t, <-oldDone)
			request.SourceSeq = 22
			require.NoError(t, newSink.PublishControlRequest(request))
			after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
			assert.NotEqual(t, before.ClaimToken, after.ClaimToken)
			assert.Equal(t, int64(22), after.SourceSeq)
		})
	}
}

func TestControlPublicationKeepsItsActivityEntryUntilTheStoreCompletes(t *testing.T) {
	t.Parallel()
	svc, _, childID, rootID := setupChildAgentTest(t)
	svc.Agents.PutAgentForTest(rootID, &heldStopAgent{calls: make(chan heldStopCall, 1)})
	root := svc.Output.sinkForAgent(rootID)
	require.NotNil(t, root)
	svc.Output.NoteAgentProcessStarted(rootID)
	sink := root.ChildSink(childID)
	st := svc.Output.activityFor(childID, rootID)
	entered, release := make(chan struct{}), make(chan struct{})
	svc.Output.WaitActivityRefreshes()
	svc.Output.queries = db.New(observedControlStore{DBTX: svc.DB, get: func(ctx context.Context, query string, args ...any) *sql.Row {
		close(entered)
		<-release
		return svc.DB.QueryRowContext(ctx, query, args...)
	}})
	done := make(chan error, 1)
	go func() {
		done <- sink.PublishControlRequest(agent.ControlRequest{RequestID: "child-control", Payload: []byte(`{"question":"Choose one"}`)})
	}()
	<-entered
	require.NoError(t, root.CloseBackgroundTask("row-key-1", bgtask.StatusSucceeded))
	holdSettles(t, svc.Output).close()
	svc.Output.refreshActivityFrom(childID, rootID, nil, svc.Output.activitySeq.Add(1), settleImmediate)
	current, retained := svc.Output.activity.Load(childID)
	assert.True(t, retained, "activity retirement must retain a control mutation that still owns the entry")
	assert.Same(t, st, current)
	close(release)
	require.NoError(t, <-done)
}

func TestControlFinalizationWaitsForAnInFlightRepeatedPublication(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	publishStopControl(t, sink, "request")
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	row := requireAgentRow(t, svc, "agent-1")
	entered, release := make(chan struct{}), make(chan struct{})
	var stores atomic.Int32
	svc.Output.WaitActivityRefreshes()
	svc.Output.queries = db.New(observedControlStore{DBTX: svc.DB, get: func(ctx context.Context, query string, args ...any) *sql.Row {
		if stores.Add(1) == 1 {
			close(entered)
			<-release
		}
		return svc.DB.QueryRowContext(ctx, query, args...)
	}})
	publicationDone := make(chan error, 1)
	go func() {
		publicationDone <- sink.PublishControlRequest(agent.ControlRequest{RequestID: "request", Payload: before.Payload})
	}()
	<-entered
	svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
	responseDone := make(chan error, 1)
	go func() {
		responseDone <- svc.processControlAnswer(row, workerAnswer{
			claimToken: before.ClaimToken,
			content:    []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"request","response":{"behavior":"allow"}}}`),
		})
	}()
	st := svc.Output.activityFor("agent-1", "agent-1")
	admitted := assert.Eventually(t, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.controlMutations == 2
	}, 30*time.Second, 5*time.Millisecond, "the actual answer finalizer must wait behind the publication")
	close(release)
	require.NoError(t, <-publicationDone)
	require.NoError(t, <-responseDone)
	require.True(t, admitted)
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	publishStopControl(t, sink, "request")
	after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	assert.NotEqual(t, before.ClaimToken, after.ClaimToken, "a later announcement cannot reuse the retired claim")
}

func TestActivityRetirementKeepsATurnThatStartsDuringTheBroadcast(t *testing.T) {
	t.Parallel()
	svc, root, rootID, childID := setupActivityRegistryTest(t)
	svc.Output.refreshActivityTree(rootID, settleImmediate)
	st := svc.Output.activityFor(childID, rootID)
	entered, release := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	prevActivityPublished := svc.Output.onActivityPublished
	svc.Output.SetActivityPublishedFunc(func(agentID string, decision activityPublishDecision) {
		if prevActivityPublished != nil {
			prevActivityPublished(agentID, decision)
		}
		if agentID == childID && decision.state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE && held.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	})
	require.NoError(t, root.CloseBackgroundTask("row-key-1", bgtask.StatusSucceeded))
	done := make(chan struct{})
	go func() { defer close(done); holdSettles(t, svc.Output).close() }()
	<-entered
	root.ChildSink(childID).SetTurnState(agent.TurnState{Active: true}, 1)
	close(release)
	<-done
	current, retained := svc.Output.activity.Load(childID)
	assert.True(t, retained, "the old idle broadcast cannot retire the new native turn")
	if retained {
		assert.Same(t, st, current)
	}
}

func TestRetiredSinkCancellationKeepsTheReplacementInstance(t *testing.T) {
	t.Parallel()
	svc, _, oldSink, _ := stopOwnershipFixture(t)
	publishStopControl(t, oldSink, "request")
	newSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	svc.Output.NoteAgentProcessStarted("agent-1")
	newSink.SetTurnState(agent.TurnState{Active: true}, 1)
	publishStopControl(t, newSink, "request")
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	oldSink.CancelControlRequest("request")
	after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "request")
	assert.Equal(t, before.ClaimToken, after.ClaimToken)
}

func TestRetiredStoreCompletionPublishesNoControl(t *testing.T) {
	t.Parallel()
	svc, _, oldSink, _ := stopOwnershipFixture(t)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	entered, release := make(chan struct{}), make(chan struct{})
	svc.Output.queries = db.New(observedControlStore{DBTX: svc.DB, store: func(ctx context.Context, query string, args ...any) *sql.Row {
		close(entered)
		<-release
		return svc.DB.QueryRowContext(ctx, query, args...)
	}})
	done := make(chan error, 1)
	go func() {
		done <- oldSink.PublishControlRequest(agent.ControlRequest{RequestID: "request", NonBlocking: true, Payload: []byte(`{"question":"old question"}`)})
	}()
	<-entered
	newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	svc.Output.NoteAgentProcessStarted("agent-1")
	close(release)
	require.NoError(t, <-done)
	requests, err := svc.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Empty(t, requests, "the retired store must retire its exact token before any replacement publication")
	for _, state := range rec.publishedStates() {
		assert.Empty(t, state, "the retired question must never reach the replacement process's UI")
	}
}

type observedControlCancellation struct {
	db.DBTX
	cancels *atomic.Int32
}

func (q observedControlCancellation) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: CancelControlRequest :one") {
		q.cancels.Add(1)
	}
	return q.DBTX.QueryRowContext(ctx, query, args...)
}

func TestWaitingCancellationRechecksTheNativePublisherAfterAdmission(t *testing.T) {
	t.Parallel()
	svc, _, oldSink, _ := stopOwnershipFixture(t)
	publishStopControl(t, oldSink, "request")
	var cancellations atomic.Int32
	svc.Output.WaitActivityRefreshes()
	svc.Output.queries = db.New(observedControlCancellation{DBTX: svc.DB, cancels: &cancellations})
	st, _, release := svc.Output.lockControlMutation("agent-1", "agent-1")
	done := make(chan struct{})
	go func() { defer close(done); oldSink.CancelControlRequest("request") }()
	admitted := assert.Eventually(t, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.controlMutations == 2
	}, 30*time.Second, 5*time.Millisecond)
	newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	svc.Output.NoteAgentProcessStarted("agent-1")
	release()
	<-done
	require.True(t, admitted)
	assert.Zero(t, cancellations.Load(), "the retired cancellation must not reach SQL after its mutex wait")
}

func TestNonBlockingControlPublicationLeavesAWorkingTurnRunning(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)

	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State,
		"the agent does not wait for a question")

	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "approval", Payload: []byte(`{"id":7,"method":"approve"}`),
	}))
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State,
		"a blocking publish still holds the turn for its answer")
}

func TestDeliveredStopSuppressesOnlyBlockingPublications(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	target, err := svc.Agents.CaptureStopTarget("agent-1")
	require.NoError(t, err)
	svc.Output.NoteAgentStopRequested("agent-1", "agent-1").Delivered(target)
	svc.Output.WaitActivityRefreshes()

	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	_, err = svc.Queries.GetControlRequest(t.Context(), db.GetControlRequestParams{AgentID: "agent-1", RequestID: "question"})
	require.NoError(t, err, "a stop does not withdraw a question")
	requests := rec.latestControls()
	require.Len(t, requests, 1)
	assert.Equal(t, "question", requests[0].RequestId)

	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "approval", Payload: []byte(`{"id":7,"method":"approve"}`),
	}))
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	requests = rec.latestControls()
	require.Len(t, requests, 1, "the suppressed request is not broadcast")
	assert.Equal(t, "question", requests[0].RequestId)
}

func TestDeliveredStopWithdrawsOnlyTheBlockingControl(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	publishStopControl(t, sink, "approval")
	target, err := svc.Agents.CaptureStopTarget("agent-1")
	require.NoError(t, err)
	svc.Output.NoteAgentStopRequested("agent-1", "agent-1").Delivered(target)
	svc.Output.WaitActivityRefreshes()

	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "question")
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	latest := rec.latestControls()
	require.Len(t, latest, 1)
	assert.Equal(t, "question", latest[0].RequestId)
	cancellations := rec.cancellationSnapshot()
	require.Len(t, cancellations, 1)
	assert.Equal(t, "approval", cancellations[0].RequestID)
}

func TestNonBlockingControlPublicationKeepsOneClaimAcrossScopes(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	question := agent.ControlRequest{RequestID: "question", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`)}
	require.NoError(t, sink.PublishControlRequest(question))
	first := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "question")
	sink.SetTurnState(agent.TurnState{}, 2)
	sink.SetTurnState(agent.TurnState{Active: true}, 3)
	require.NoError(t, sink.PublishControlRequest(question))
	second := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "question")
	assert.Equal(t, first.ClaimToken, second.ClaimToken,
		"a question outlives its scope, so its claim reuse reads the stored row alone")

	// The same scope change gives a blocking request a new instance, which is
	// what proves the change above really happened.
	approval := agent.ControlRequest{RequestID: "approval", Payload: []byte(`{"id":7,"method":"approve"}`)}
	require.NoError(t, sink.PublishControlRequest(approval))
	blockingFirst := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	sink.SetTurnState(agent.TurnState{}, 4)
	sink.SetTurnState(agent.TurnState{Active: true}, 5)
	require.NoError(t, sink.PublishControlRequest(approval))
	blockingSecond := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	assert.NotEqual(t, blockingFirst.ClaimToken, blockingSecond.ClaimToken,
		"a blocking request starts a new instance in the new scope")
}

func TestProcessExitKeepsTheNonBlockingControl(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	publishStopControl(t, sink, "approval")

	svc.Output.ClearPendingControlRequests("agent-1")

	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "question")
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	latest := rec.latestControls()
	require.Len(t, latest, 1)
	assert.Equal(t, "question", latest[0].RequestId)
	cancellations := rec.cancellationSnapshot()
	require.Len(t, cancellations, 1)
	assert.Equal(t, "approval", cancellations[0].RequestID)
}

func TestAgentTeardownDeletesEveryControlRequest(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	publishStopControl(t, sink, "approval")

	svc.Output.ClearAgentRuntimeState("agent-1")

	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "question")
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	assert.Empty(t, rec.latestControls())
	var canceled []string
	for _, cancellation := range rec.cancellationSnapshot() {
		canceled = append(canceled, cancellation.RequestID)
	}
	assert.ElementsMatch(t, []string{"question", "approval"}, canceled,
		"every deleted row withdraws its card")
}

func TestSessionChangeRetiresOnlyTheOtherSessionsQuestions(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	sink.UpdateSessionID("session-a")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question-a", AgentSessionID: "session-a", NonBlocking: true, Payload: []byte(`{"question":"A"}`),
	}))
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "question-b", AgentSessionID: "session-b",
		ClaimToken: "question-b-claim", NonBlocking: true, Payload: []byte(`{"question":"B"}`),
	})
	publishStopControl(t, sink, "approval-a")
	stored := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "approval-a")
	require.Equal(t, "session-a", stored.AgentSessionID)

	sink.UpdateSessionID("session-b")

	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "question-a")
	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "question-b")
	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "approval-a")
	var remainingIDs []string
	for _, req := range rec.latestControls() {
		remainingIDs = append(remainingIDs, req.GetRequestId())
	}
	assert.ElementsMatch(t, []string{"question-b", "approval-a"}, remainingIDs)
	cancellations := rec.cancellationSnapshot()
	require.Len(t, cancellations, 1)
	assert.Equal(t, "question-a", cancellations[0].RequestID)
}

func TestSessionChangeKeepsTheBlockingPromptInMemory(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	sink.UpdateSessionID("session-a")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", AgentSessionID: "session-a", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))
	publishStopControl(t, sink, "approval")
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)

	sink.UpdateSessionID("session-b")

	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "question")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State,
		"the running agent still waits for the approval that the session change kept")

	target, err := svc.Agents.CaptureStopTarget("agent-1")
	require.NoError(t, err)
	svc.Output.NoteAgentStopRequested("agent-1", "agent-1").Delivered(target)
	svc.Output.WaitActivityRefreshes()

	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	assert.Empty(t, rec.latestControls())
	var canceled []string
	for _, cancellation := range rec.cancellationSnapshot() {
		canceled = append(canceled, cancellation.RequestID)
	}
	assert.Equal(t, []string{"question", "approval"}, canceled,
		"the session change withdraws the question, and the interrupt withdraws the approval once")
}

// A retirement whose delete fails cancels no row, so a session change leaves the
// agent running and still blocked on its approval.
func TestControlRequestRetirementWithAFailedDelete(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	publishStopControl(t, sink, "approval")
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)
	// Join the refreshes that the fixture started, because they read the
	// queries that the next line replaces.
	svc.Output.WaitActivityRefreshes()
	svc.Output.queries = db.New(failedControlMutationStore{DBTX: svc.DB,
		queryRow: svc.DB.QueryRowContext,
		query: func(ctx context.Context, query string, arguments ...any) (*sql.Rows, error) {
			if strings.Contains(query, "-- name: DeleteNonBlockingControlRequestsOutsideSession :many") {
				return svc.DB.QueryContext(ctx, "SELECT missing_control_failure_column")
			}
			return svc.DB.QueryContext(ctx, query, arguments...)
		},
	})

	svc.Output.RetireNonBlockingControlRequestsOutsideSession("agent-1", "session-b")

	requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "approval")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)
}

func TestClearAgentSessionIDRetiresTheClearedSessionsQuestions(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	sink.UpdateSessionID("session-a")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "question", AgentSessionID: "session-a", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))

	svc.clearAgentSessionID("agent-1")

	_, err := svc.Queries.GetControlRequest(t.Context(), db.GetControlRequestParams{AgentID: "agent-1", RequestID: "question"})
	assert.ErrorIs(t, err, sql.ErrNoRows, "the next start opens a new thread, so the old question dies with the session")
	assert.Empty(t, rec.latestControls())
	cancellations := rec.cancellationSnapshot()
	require.Len(t, cancellations, 1)
	assert.Equal(t, "question", cancellations[0].RequestID)
}

func TestNonBlockingPublicationRejectsAnObsoleteSession(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.UpdateSessionID("current-session")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "obsolete-question", AgentSessionID: "previous-session", NonBlocking: true,
		Payload: []byte(`{"question":"Which color?"}`),
	}))
	_, err := svc.Queries.GetControlRequest(t.Context(), db.GetControlRequestParams{AgentID: "agent-1", RequestID: "obsolete-question"})
	assert.ErrorIs(t, err, sql.ErrNoRows, "a delayed publication must not restore an obsolete question")
}

func TestCompletedAsyncQuestionIsNotRepublished(t *testing.T) {
	t.Parallel()
	for _, skip := range []bool{false, true} {
		for _, replaceSink := range []bool{false, true} {
			t.Run(fmt.Sprintf("skip=%t/replace=%t", skip, replaceSink), func(t *testing.T) {
				t.Parallel()
				svc, _, _ := setupTestService(t)
				row := createAsyncQuestionTestAgent(t, svc)
				sink := newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
				request := agent.ControlRequest{RequestID: "question-1", InstanceID: "claim-1",
					AgentSessionID: "session-1", NonBlocking: true, Payload: asyncQuestionPayload("question-1")}
				require.NoError(t, sink.PublishControlRequest(request))
				response := questionAnswerResponse(request.RequestID, "Red")
				if skip {
					response = questionSkipResponse(request.RequestID)
				}
				_, _, err := processControlAnswerForTest(svc, row, response, request.InstanceID)
				require.NoError(t, err)
				if replaceSink {
					sink = newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
				}

				require.NoError(t, sink.PublishControlRequest(request))

				_, err = svc.Queries.GetControlRequest(t.Context(), db.GetControlRequestParams{AgentID: row.ID, RequestID: request.RequestID})
				assert.ErrorIs(t, err, sql.ErrNoRows, "a completed question must not return to the pending table")
				snapshot, err := svc.InputQueue.Snapshot(t.Context(), row.ID)
				require.NoError(t, err)
				if skip {
					assert.Empty(t, snapshot.Items)
				} else {
					assert.Len(t, snapshot.Items, 1)
				}
			})
		}
	}
}

func TestBlockingControlRequestsStayInMemoryAndDoNotLeakAcrossRestart(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-block", Payload: []byte(`{"id":"req-block","method":"approve"}`),
	}))
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-q", NonBlocking: true, Payload: []byte(`{"question":"Choose one"}`),
	}))

	dbRows, err := svc.Queries.ListControlRequestsByAgentID(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, dbRows, 1)
	assert.Equal(t, "req-q", dbRows[0].RequestID)

	restarted := New(svc.Config)
	t.Cleanup(restarted.InputQueue.StopAndWait)
	listed, err := restarted.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "req-q", listed[0].RequestID)
	assert.True(t, listed[0].NonBlocking)
}

func TestPublishControlRequestCrossStoreUniquenessAndFailureSafety(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)

	// 1. Publish blocking "req-1".
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-1", Payload: []byte(`{"mode":"blocking-1"}`),
	}))
	listed, err := svc.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.False(t, listed[0].NonBlocking)

	// 2. Fail SQLite StoreControlRequest when switching to non-blocking; live blocking entry must survive.
	_, err = svc.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_cross_store_nb BEFORE INSERT ON control_requests BEGIN SELECT RAISE(ABORT, 'sqlite unavailable'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-1", NonBlocking: true, Payload: []byte(`{"mode":"non-blocking-failed"}`),
	}), "sqlite unavailable")
	listed, err = svc.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.False(t, listed[0].NonBlocking)
	assert.Equal(t, []byte(`{"mode":"blocking-1"}`), listed[0].Payload)

	// 3. Remove fault and publish non-blocking "req-1"; must move out of blockingControls into SQLite.
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER reject_cross_store_nb")
	require.NoError(t, err)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-1", NonBlocking: true, Payload: []byte(`{"mode":"non-blocking-ok"}`),
	}))
	_, inMem := svc.Output.controls.getBlocking("agent-1", "req-1")
	assert.False(t, inMem)
	listed, err = svc.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.True(t, listed[0].NonBlocking)
	assert.Equal(t, []byte(`{"mode":"non-blocking-ok"}`), listed[0].Payload)

	// 4. Switch back to blocking "req-1"; must delete from SQLite and live in blockingControls.
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-1", Payload: []byte(`{"mode":"blocking-2"}`),
	}))
	_, err = svc.Queries.GetControlRequest(t.Context(), db.GetControlRequestParams{AgentID: "agent-1", RequestID: "req-1"})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	listed, err = svc.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.False(t, listed[0].NonBlocking)
	assert.Equal(t, []byte(`{"mode":"blocking-2"}`), listed[0].Payload)
}

func TestResetAgentActivityPreservesBlockingControlPayload(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-live", Payload: []byte(`{"id":"req-live","method":"approve"}`),
	}))
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-live")

	svc.Output.resetAgentActivity("agent-1")
	svc.Output.WaitActivityRefreshes()

	after := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-live")
	assert.Equal(t, before.ClaimToken, after.ClaimToken)
	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "req-live", ClaimToken: after.ClaimToken,
		RequestPayload: after.Payload, ResponseContent: []byte(`{}`), ResolvedContent: []byte(`{}`),
	}, false, "")
	require.NoError(t, err)
	assert.NotEmpty(t, deliveryID)
}

type observedControlQuery struct {
	db.DBTX
	onQuery func(query string)
}

func (q observedControlQuery) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if q.onQuery != nil {
		q.onQuery(query)
	}
	return q.DBTX.QueryRowContext(ctx, query, args...)
}

func TestCleanupWaitsForInFlightBlockingControlPublishAndClearsIt(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	rec := newControlPublicationRecorder(t, svc, "agent-1")
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce sync.Once
	svc.Output.queries = db.New(observedControlQuery{
		DBTX: svc.DB,
		onQuery: func(query string) {
			if strings.Contains(query, "-- name: CancelControlRequest :one") || strings.Contains(query, "-- name: GetControlRequest :one") {
				enteredOnce.Do(func() {
					close(entered)
					<-release
				})
			}
		},
	})
	publishDone := make(chan error, 1)
	go func() {
		publishDone <- sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-race", Payload: []byte(`{"id":1,"method":"approve"}`),
		})
	}()
	<-entered
	cleanupDone := make(chan struct{})
	go func() {
		defer close(cleanupDone)
		svc.Output.CleanupAgent("agent-1")
	}()
	// Wait until CleanupAgent has retired the sink before releasing the in-flight publish.
	require.Eventually(t, func() bool {
		return svc.Output.sinkForAgent("agent-1") == nil
	}, 30*time.Second, 5*time.Millisecond)
	close(release)
	require.NoError(t, <-publishDone)
	<-cleanupDone
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "req-race")
	for _, state := range rec.publishedStates() {
		assert.Empty(t, state, "a retired sink's in-flight publish must not strand an approval prompt")
	}
	_, leakedActivity := svc.Output.activity.Load("agent-1")
	assert.False(t, leakedActivity, "cleanup must not leak an activity entry after waiting for control mutation")
}

func TestClearBlockingControlsForCleanup_ForgetsActivityAfterRetiredPublishExitsEarly(t *testing.T) {
	t.Parallel()
	svc, _, sink, _ := stopOwnershipFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce sync.Once
	svc.Output.WaitActivityRefreshes()
	svc.Output.queries = db.New(observedControlQuery{
		DBTX: svc.DB,
		onQuery: func(query string) {
			if strings.Contains(query, "-- name: GetControlRequest :one") {
				enteredOnce.Do(func() {
					close(entered)
					<-release
				})
			}
		},
	})
	publishDone := make(chan error, 1)
	go func() {
		publishDone <- sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-early-exit", Payload: []byte(`{"id":1,"method":"approve"}`),
		})
	}()
	<-entered

	// Retire the sink while PublishControlRequest holds controlMutations > 0, so
	// retireAgentState leaves the activity entry for clearBlockingControlsForCleanup.
	rootID, retiredIDs, retiredSink, retired := svc.Output.retireAgentState("agent-1")
	require.True(t, retired)
	_, retained := svc.Output.activity.Load("agent-1")
	require.True(t, retained, "retireAgentState must leave the activity entry while a control mutation is active")

	// Let PublishControlRequest observe retirement, skip inserting a blocking
	// control, and decrement controlMutations to 0 before clearBlockingControlsForCleanup runs.
	close(release)
	require.NoError(t, <-publishDone)

	svc.Output.clearBlockingControlsForCleanup("agent-1", rootID, retiredSink)
	svc.Output.finishAgentCleanup("agent-1", retiredIDs)

	_, leaked := svc.Output.activity.Load("agent-1")
	assert.False(t, leaked, "clearBlockingControlsForCleanup must forget a retained activity entry even after the retired publish exited without writing a control")
}

func TestFinishControlPublication_DoesNotRemintForgottenActivity(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := stopOwnershipFixture(t)
	st, _, release := svc.Output.lockControlMutation("agent-1", "agent-1")
	svc.Output.finishControlPublication(st, "agent-1", "agent-1", controlPublication{activityChanged: true}, func() {
		release()
		svc.Output.ForgetActivity("agent-1")
		_, present := svc.Output.activity.Load("agent-1")
		require.False(t, present, "ForgetActivity must remove the entry once release decrements controlMutations")
	})

	_, leaked := svc.Output.activity.Load("agent-1")
	assert.False(t, leaked, "finishControlPublication must not re-mint an activity entry removed after release")
}

func TestClearBlockingControlsForCleanup_FastPathPreservesReplacementSinkActivity(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := stopOwnershipFixture(t)
	oldSinkImpl := requireRootOutputSink(t, svc.Output, "agent-1")

	// Install a replacement sink with a live activity entry and no blocking controls
	// so clearBlockingControlsForCleanup takes its fast path (!hasBlockingControlsOrActiveMutation).
	newSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	svc.Output.NoteAgentProcessStarted("agent-1")
	svc.Output.WaitActivityRefreshes()
	newSink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.False(t, svc.Output.hasBlockingControlsOrActiveMutation("agent-1"))
	_, loadedBefore := svc.Output.activity.Load("agent-1")
	require.True(t, loadedBefore)

	svc.Output.clearBlockingControlsForCleanup("agent-1", "agent-1", oldSinkImpl)

	_, loadedAfter := svc.Output.activity.Load("agent-1")
	assert.True(t, loadedAfter, "fast-path cleanup for a retired sink must preserve the replacement sink's activity entry")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)
}

func TestLockControlMutation_DecrementsCountBeforeUnlockingControlMu(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := stopOwnershipFixture(t)

	st, _, releaseFirst := svc.Output.lockControlMutation("agent-1", "agent-1")
	acquiredSecond := make(chan int, 1)
	go func() {
		st2, _, releaseSecond := svc.Output.lockControlMutation("agent-1", "agent-1")
		defer releaseSecond()
		st2.mu.Lock()
		count := st2.controlMutations
		st2.mu.Unlock()
		acquiredSecond <- count
	}()

	require.Eventually(t, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.controlMutations == 2
	}, 5*time.Second, time.Millisecond)

	releaseFirst()

	assert.Equal(t, 1, <-acquiredSecond,
		"the previous holder must decrement controlMutations before unlocking controlMu so cleanup never skips ForgetActivity")
}

func TestRetiredSinkControlCancelAndFinish_ActivityCleanup(t *testing.T) {
	t.Parallel()

	t.Run("retired sink without replacement does not leak activity", func(t *testing.T) {
		t.Parallel()
		svc, _, _, _ := stopOwnershipFixture(t)
		sinkImpl := requireRootOutputSink(t, svc.Output, "agent-1")
		svc.Output.CleanupAgent("agent-1")
		_, present := svc.Output.activity.Load("agent-1")
		require.False(t, present)

		// Direct cancelControlRequest skips lockControlMutation when retired.
		sinkImpl.cancelControlRequest("req-retired", "")
		_, present = svc.Output.activity.Load("agent-1")
		assert.False(t, present, "retired cancelControlRequest must not mint an activity entry")

		// Even if a retired sink passed the initial ownsControlPublisher check
		// before CleanupAgent ran and then acquired lockControlMutation, its
		// finishControlPublication forgets the minted entry when no live sink exists.
		st, _, release := svc.Output.lockControlMutation("agent-1", "agent-1")
		sinkImpl.finishControlPublication(st, controlPublication{}, release)
		_, present = svc.Output.activity.Load("agent-1")
		assert.False(t, present, "retired sink finishControlPublication must forget an activity entry when no replacement sink exists")
	})

	t.Run("retired sink finishControlPublication preserves replacement sink activity", func(t *testing.T) {
		t.Parallel()
		svc, _, _, _ := stopOwnershipFixture(t)
		oldSinkImpl := requireRootOutputSink(t, svc.Output, "agent-1")
		oldSinkImpl.retireRegisteredTree()

		newSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		svc.Output.NoteAgentProcessStarted("agent-1")
		svc.Output.WaitActivityRefreshes()
		newSink.SetTurnState(agent.TurnState{Active: true}, 1)

		st, _, release := svc.Output.lockControlMutation("agent-1", "agent-1")
		oldSinkImpl.finishControlPublication(st, controlPublication{}, release)
		_, present := svc.Output.activity.Load("agent-1")
		assert.True(t, present, "retired sink finishControlPublication must not forget a replacement sink's activity entry")
	})
}

func TestRetiredSinkBlockingPublishPreservesLiveNonBlockingQuestion(t *testing.T) {
	t.Parallel()
	svc, _, oldSink, _ := stopOwnershipFixture(t)
	// Store an existing non-blocking question on the same requestID.
	require.NoError(t, oldSink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-shared", NonBlocking: true, SourceSeq: 17, Payload: []byte(`{"question":"keep me"}`),
	}))
	before := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-shared")
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce sync.Once
	svc.Output.WaitActivityRefreshes()
	svc.Output.queries = db.New(observedControlQuery{
		DBTX: svc.DB,
		onQuery: func(query string) {
			if strings.Contains(query, "-- name: DeleteControlRequestInstance :one") {
				enteredOnce.Do(func() {
					close(entered)
					<-release
				})
			}
		},
	})
	publishDone := make(chan error, 1)
	go func() {
		publishDone <- oldSink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-shared", Payload: []byte(`{"id":2,"method":"approve"}`),
		})
	}()
	<-entered
	// Supersede oldSink while its blocking publish is deleting the colliding SQLite row.
	newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	svc.Output.NoteAgentProcessStarted("agent-1")
	close(release)
	require.NoError(t, <-publishDone)
	got := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-shared")
	assert.True(t, got.NonBlocking, "a superseded blocking publish must not delete a live non-blocking question")
	assert.Equal(t, before.ClaimToken, got.ClaimToken)
	assert.Equal(t, before.SourceSeq, got.SourceSeq)
	assert.Equal(t, before.AgentSessionID, got.AgentSessionID)
	assert.Equal(t, before.Payload, got.Payload)
}

func TestCleanupDrainsAlreadyPendingBlockingControl(t *testing.T) {
	t.Parallel()

	t.Run("CleanupAgent", func(t *testing.T) {
		t.Parallel()
		svc, _, sink, _ := stopOwnershipFixture(t)
		rec := newControlPublicationRecorder(t, svc, "agent-1")
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-root", Payload: []byte(`{"id":"req-root","method":"approve"}`),
		}))
		pending := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-root")
		require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
			svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)

		svc.Output.CleanupAgent("agent-1")

		requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "req-root")
		assert.Empty(t, rec.latestControls())
		cancellations := rec.cancellationSnapshot()
		require.Len(t, cancellations, 1)
		assert.Equal(t, pending.RequestID, cancellations[0].RequestID)
		assert.Equal(t, pending.ClaimToken, cancellations[0].ClaimToken)
		_, loaded := svc.Output.activity.Load("agent-1")
		assert.False(t, loaded, "CleanupAgent must clear the activity entry")
	})

	t.Run("CleanupChildAgent", func(t *testing.T) {
		t.Parallel()
		svc, _, childID, rootID := setupChildAgentTest(t)
		svc.Agents.PutAgentForTest(rootID, &heldStopAgent{calls: make(chan heldStopCall, 1)})
		rootSink := svc.Output.sinkForAgent(rootID)
		require.NotNil(t, rootSink)
		svc.Output.NoteAgentProcessStarted(rootID)
		svc.Output.WaitActivityRefreshes()
		childSink := rootSink.ChildSink(childID)
		childSink.SetTurnState(agent.TurnState{Active: true}, 1)
		rec := newControlPublicationRecorder(t, svc, childID)
		require.NoError(t, childSink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-child", Payload: []byte(`{"id":"req-child","method":"approve"}`),
		}))
		pending := requireLookupControlRequest(t, t.Context(), svc.Output, childID, "req-child")
		_, activityLoaded := svc.Output.activity.Load(childID)
		require.True(t, activityLoaded, "child activity entry must be populated before cleanup")

		rootSink.CleanupChildAgent(childID)

		requireNoControlRequest(t, t.Context(), svc.Output, childID, "req-child")
		assert.Empty(t, rec.latestControls())
		cancellations := rec.cancellationSnapshot()
		require.Len(t, cancellations, 1)
		assert.Equal(t, pending.RequestID, cancellations[0].RequestID)
		assert.Equal(t, pending.ClaimToken, cancellations[0].ClaimToken)
		_, loaded := svc.Output.activity.Load(childID)
		assert.False(t, loaded, "CleanupChildAgent must clear the child activity entry")
	})
}

func TestClearBlockingControlsForCleanup_ReplacementSinkIsolation(t *testing.T) {
	t.Parallel()
	svc, _, oldSink, _ := stopOwnershipFixture(t)
	oldSinkImpl := requireRootOutputSink(t, svc.Output, "agent-1")
	require.NoError(t, oldSink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-old", Payload: []byte(`{"id":"req-old","method":"approve"}`),
	}))
	oldReq := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-old")

	newSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	svc.Output.NoteAgentProcessStarted("agent-1")
	svc.Output.WaitActivityRefreshes()
	newSink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.NoError(t, newSink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-new", Payload: []byte(`{"id":"req-new","method":"approve"}`),
	}))
	newReq := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-new")
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)

	rec := newControlPublicationRecorder(t, svc, "agent-1")

	// Cleanup for the retired sink drains only oldSink's control and keeps activity.
	svc.Output.clearBlockingControlsForCleanup("agent-1", "agent-1", oldSinkImpl)

	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "req-old")
	kept := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-new")
	assert.Equal(t, newReq.ClaimToken, kept.ClaimToken)
	latest := rec.latestControls()
	require.Len(t, latest, 1)
	assert.Equal(t, newReq.RequestID, latest[0].RequestId)
	assert.Equal(t, newReq.ClaimToken, latest[0].ClaimToken)
	cancellations := rec.cancellationSnapshot()
	require.Len(t, cancellations, 1)
	assert.Equal(t, oldReq.RequestID, cancellations[0].RequestID)
	assert.Equal(t, oldReq.ClaimToken, cancellations[0].ClaimToken)
	_, activityLoaded := svc.Output.activity.Load("agent-1")
	assert.True(t, activityLoaded, "replacement sink must retain its activity entry")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)

	// Cleanup with retiredSink == nil while a live sink is installed drains nothing.
	svc.Output.clearBlockingControlsForCleanup("agent-1", "agent-1", nil)

	stillKept := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-new")
	assert.Equal(t, newReq.ClaimToken, stillKept.ClaimToken)
	assert.Len(t, rec.cancellationSnapshot(), 1, "nil retiredSink must not cancel the live sink's control")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)
}

func TestPublishControlRequest_BlockingPathErrors(t *testing.T) {
	t.Parallel()

	t.Run("GetControlRequest error prevents blocking insert", func(t *testing.T) {
		t.Parallel()
		svc, _, sink, _ := stopOwnershipFixture(t)
		svc.Output.WaitActivityRefreshes()
		svc.Output.queries = db.New(failedControlMutationStore{
			DBTX: svc.DB,
			queryRow: func(ctx context.Context, query string, args ...any) *sql.Row {
				if strings.Contains(query, "-- name: GetControlRequest :one") {
					return svc.DB.QueryRowContext(ctx, "SELECT missing_blocking_read_column")
				}
				return svc.DB.QueryRowContext(ctx, query, args...)
			},
			query: svc.DB.QueryContext,
		})

		err := sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-get-err", Payload: []byte(`{"id":"req-get-err","method":"approve"}`),
		})
		require.ErrorContains(t, err, "read non-blocking control request before blocking publish")
		_, stored := svc.Output.controls.getBlocking("agent-1", "req-get-err")
		assert.False(t, stored)
	})

	t.Run("DeleteControlRequestInstance error prevents blocking insert", func(t *testing.T) {
		t.Parallel()
		svc, _, sink, _ := stopOwnershipFixture(t)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-del-err", NonBlocking: true, Payload: []byte(`{"question":"still here"}`),
		}))
		svc.Output.WaitActivityRefreshes()
		svc.Output.queries = db.New(failedControlMutationStore{
			DBTX: svc.DB,
			queryRow: func(ctx context.Context, query string, args ...any) *sql.Row {
				if strings.Contains(query, "-- name: DeleteControlRequestInstance :one") {
					return svc.DB.QueryRowContext(ctx, "SELECT missing_blocking_delete_column")
				}
				return svc.DB.QueryRowContext(ctx, query, args...)
			},
			query: svc.DB.QueryContext,
		})

		err := sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-del-err", Payload: []byte(`{"id":"req-del-err","method":"approve"}`),
		})
		require.ErrorContains(t, err, "clear non-blocking control request before blocking publish")
		_, stored := svc.Output.controls.getBlocking("agent-1", "req-del-err")
		assert.False(t, stored)
	})

	t.Run("restoreDeletedNonBlockingControl failure after ownership loss returns wrapped error", func(t *testing.T) {
		t.Parallel()
		svc, _, oldSink, _ := stopOwnershipFixture(t)
		require.NoError(t, oldSink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-restore-fail", NonBlocking: true, Payload: []byte(`{"question":"restore me"}`),
		}))
		entered, release := make(chan struct{}), make(chan struct{})
		var enteredOnce sync.Once
		svc.Output.WaitActivityRefreshes()
		svc.Output.queries = db.New(observedControlQuery{
			DBTX: svc.DB,
			onQuery: func(query string) {
				if strings.Contains(query, "-- name: DeleteControlRequestInstance :one") {
					enteredOnce.Do(func() {
						close(entered)
						<-release
					})
				}
			},
		})
		publishDone := make(chan error, 1)
		go func() {
			publishDone <- oldSink.PublishControlRequest(agent.ControlRequest{
				RequestID: "req-restore-fail", Payload: []byte(`{"id":"req-restore-fail","method":"approve"}`),
			})
		}()
		<-entered
		// Supersede oldSink and block the restore INSERT via a SQLite trigger.
		newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		svc.Output.NoteAgentProcessStarted("agent-1")
		_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_restore_nonblocking
			BEFORE INSERT ON control_requests BEGIN SELECT RAISE(ABORT, 'restore trigger abort'); END`)
		require.NoError(t, err)
		close(release)

		err = <-publishDone
		require.ErrorContains(t, err, "restore non-blocking control request after ownership loss")
		assert.ErrorContains(t, err, "restore trigger abort")
		_, stored := svc.Output.controls.getBlocking("agent-1", "req-restore-fail")
		assert.False(t, stored)
	})
}

func TestControlStorePreservesSpanIDAcrossUpsertAndRestore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	_ = newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := requireRootOutputSink(t, svc.Output, "agent-1")

	// Blocking upsert preserves non-empty SpanID when a same-instance update omits it.
	first := svc.Output.controls.upsertBlocking(blockingControlRecord{
		AgentID:        "agent-1",
		AgentSessionID: "sess-1",
		RequestID:      "req-block",
		Payload:        []byte(`{"id":"req-block"}`),
		ClaimToken:     "tok-block",
		SpanID:         "s0",
	})
	assert.Equal(t, "s0", first.SpanID)
	reannounced := svc.Output.controls.upsertBlocking(blockingControlRecord{
		AgentID:        "agent-1",
		AgentSessionID: "sess-1",
		RequestID:      "req-block",
		Payload:        []byte(`{"id":"req-block"}`),
		ClaimToken:     "tok-block",
		SpanID:         "",
	})
	assert.Equal(t, "s0", reannounced.SpanID)
	storedBlocking, ok := svc.Output.controls.getBlocking("agent-1", "req-block")
	require.True(t, ok)
	assert.Equal(t, "s0", storedBlocking.SpanID)

	// Non-blocking restoreDeletedNonBlockingControl preserves row.SpanID.
	storedRow, err := svc.Queries.StoreControlRequest(ctx, db.StoreControlRequestParams{
		AgentID:        "agent-1",
		AgentSessionID: "sess-1",
		RequestID:      "req-nb",
		Payload:        []byte(`{"question":"keep span"}`),
		ClaimToken:     "tok-nb",
		SourceSeq:      3,
		SpanID:         "s1",
	})
	require.NoError(t, err)
	assert.Equal(t, "s1", storedRow.SpanID)
	deleted, err := svc.Queries.DeleteControlRequestInstance(ctx, db.DeleteControlRequestInstanceParams{
		AgentID:    "agent-1",
		RequestID:  "req-nb",
		ClaimToken: "tok-nb",
	})
	require.NoError(t, err)
	require.NoError(t, sink.restoreDeletedNonBlockingControl(deleted))
	restored, found, err := svc.Output.LookupControlRequest(ctx, "agent-1", "req-nb")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "s1", restored.SpanID)
}

func TestControlPublicationRestartRejection(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t, retentionDatabase(t))
	const id = "duplicate"
	row := seedRecoveryAgent(t, svc, id, "thread")
	sink := newTestRootOutputSink(t, svc.Output, id, row.AgentProvider)
	svc.Output.NoteAgentProcessStarted(id)
	request := agent.ControlRequest{NonBlocking: true, RequestID: "question", Payload: []byte(`{"question":"pending"}`), SpanID: "original"}
	require.NoError(t, sink.PublishControlRequest(request))
	original := requireLookupControlRequest(t, t.Context(), svc.Output, id, "question")
	svc.Output.WaitActivityRefreshes()
	replace := func() { newTestRootOutputSink(t, svc.Output, id, row.AgentProvider) }
	svc.Output.beforeRepeatedControlCommit = replace
	request.SpanID = "stale"
	require.NoError(t, sink.PublishControlRequest(request))
	after := requireLookupControlRequest(t, t.Context(), svc.Output, id, "question")
	assert.Equal(t, original.ClaimToken, after.ClaimToken)
	assert.Equal(t, "original", after.SpanID)
}

func TestControlPublicationRestartRejectionBeforeRetirement(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"map swap", "same ID adoption", "unchanged lifetime"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t, retentionDatabase(t))
			row := seedRecoveryAgent(t, svc, "duplicate", "thread")
			root, err := svc.Output.newRootSink(row.ID, row.AgentProvider, false)
			require.NoError(t, err)
			svc.Output.NoteAgentProcessStarted(row.ID)
			request := agent.ControlRequest{NonBlocking: true, RequestID: "question", Payload: []byte(`{"question":"pending"}`), SpanID: "original"}
			require.NoError(t, root.PublishControlRequest(request))
			original := requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, request.RequestID)
			svc.Output.WaitActivityRefreshes()
			entered, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			var hooked sync.Once
			svc.Output.beforeRepeatedControlCommit = func() { hooked.Do(func() { close(entered); <-resume }) }
			done := make(chan error, 1)
			request.SpanID = "second"
			go func() { done <- root.PublishControlRequest(request) }()
			testutil.Receive(t, entered, "repeated control upsert")

			mutex := svc.Output.transcriptMutationMutex(row.ID)
			switch change {
			case "map swap":
				mutex.Lock()
				unlock := svc.Output.lockRootSinkMutation()
				// Stop after the production map writes and before retirement.
				replacement := &agentOutputSink{agentID: row.ID, rootAgentID: row.ID, h: svc.Output}
				svc.Output.rootSinks.Store(row.ID, replacement)
				svc.Output.sinksByAgent.Store(row.ID, replacement)
				unlock()
				mutex.Unlock()
				require.True(t, root.ownsControlPublisher())
				require.False(t, root.registeredCurrent())
			case "same ID adoption":
				before := root.currentMessageSessionFact()
				root.AdoptNativeSession("thread")
				require.False(t, before.sameLifetime(root.currentMessageSessionFact()))
			case "unchanged lifetime":
				mutex.Lock()
				release()
				// A separate SQLite writer proves the contended attempt released
				// its transaction before waiting for the transcript mutex.
				ctx := testutil.DeadlineContext(t)
				tx, txErr := svc.DB.BeginTx(ctx, nil)
				mutex.Unlock()
				require.NoError(t, txErr)
				require.NoError(t, tx.Rollback())
			}
			release()
			require.NoError(t, testutil.Receive(t, done, "repeated control publication"))
			after := requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, request.RequestID)
			assert.Equal(t, original.ClaimToken, after.ClaimToken)
			if change == "unchanged lifetime" {
				assert.Equal(t, "second", after.SpanID)
			} else {
				assert.Equal(t, "original", after.SpanID)
			}
			if change == "map swap" {
				mutex.Lock()
				root.retireRegisteredTree()
				mutex.Unlock()
			}
		})
	}
}

func TestControlPublicationRestartRejectionBothStores(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t, retentionDatabase(t))
	row := seedRecoveryAgent(t, svc, "controls", "thread")
	old := newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
	svc.Output.NoteAgentProcessStarted(row.ID)
	old.SetTurnState(agent.TurnState{Active: true}, 1)
	rec := newControlPublicationRecorder(t, svc, row.ID)
	var candidate agent.ProviderServices
	pending := agent.NewResumeOutput("thread", "thread", nil, nil)
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{AgentID: row.ID, WorkingDir: row.WorkingDir, ResumeOutput: pending},
		old, func(_ context.Context, _ agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			candidate = sink
			require.ErrorIs(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "blocking", Payload: []byte(`{"id":1}`)}), agent.ErrResumeUnverified)
			return nil, assert.AnError
		})
	require.ErrorIs(t, err, assert.AnError)
	require.ErrorIs(t, candidate.PublishControlRequest(agent.ControlRequest{
		RequestID: "durable", NonBlocking: true, Payload: []byte(`{"id":2}`),
	}), agent.ErrResumeUnverified)
	requireNoControlRequest(t, t.Context(), svc.Output, row.ID, "blocking")
	requireNoControlRequest(t, t.Context(), svc.Output, row.ID, "durable")
	assert.Empty(t, rec.publishedStates())
	assert.Empty(t, rec.cancellationSnapshot())

	request := agent.ControlRequest{RequestID: "durable", NonBlocking: true, Payload: []byte(`{"id":2}`)}
	require.NoError(t, old.PublishControlRequest(request))
	original := requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, request.RequestID)
	replacement := newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
	svc.Output.NoteAgentProcessStarted(row.ID)
	replacement.SetTurnState(agent.TurnState{Active: true}, 2)
	svc.Output.WaitActivityRefreshes()
	const blocking = "new-blocking"
	reentrant := make(chan error, 1)
	prior := svc.Output.onControlsChanged
	var once sync.Once
	svc.Output.onControlsChanged = func(agentID string, requested bool) {
		if prior != nil {
			prior(agentID, requested)
		}
		invoke := false
		once.Do(func() { invoke = true })
		if invoke {
			mutation := svc.Output.transcriptMutationMutex(agentID)
			mutation.Lock()
			svc.Output.rootSinkMu.Lock()
			holder := svc.Output.sinkForAgent(agentID)
			svc.Output.rootSinkMu.Unlock()
			mutation.Unlock()
			reentrant <- holder.PublishControlRequest(agent.ControlRequest{RequestID: blocking, Payload: []byte(`{"id":3}`)})
		}
	}
	// Publishing a new claim for the same durable request exercises the repeated write.
	observed := make(chan error, 1)
	go func() {
		request.InstanceID = "replacement-claim"
		request.SpanID = "replacement-span"
		observed <- replacement.PublishControlRequest(request)
	}()
	require.NoError(t, testutil.Receive(t, reentrant, "reentrant watcher publication"))
	require.NoError(t, testutil.Receive(t, observed, "durable watcher publication"))

	old.CancelControlRequestInstance(request.RequestID, original.ClaimToken)
	after := requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, request.RequestID)
	assert.Equal(t, "replacement-claim", after.ClaimToken)
	assert.Equal(t, "replacement-span", after.SpanID)
	requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, blocking)
	_, err = svc.Queries.GetControlRequest(t.Context(), db.GetControlRequestParams{AgentID: row.ID, RequestID: blocking})
	assert.ErrorIs(t, err, sql.ErrNoRows, "the reentrant blocking request belongs to the other store")
	canceled := rec.cancellationSnapshot()
	require.Len(t, canceled, 1)
	assert.Equal(t, original.ClaimToken, canceled[0].ClaimToken)
}
