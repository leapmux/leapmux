package opencode

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenCodeCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, opencodeProvider{})
}

func TestOpenCodeCommandRouteSyncCompletionSteerAndAttachmentGuards(t *testing.T) {
	t.Parallel()

	var (
		commandCalled  atomic.Int32
		lastCmd        openCodeCommandRequest
		activeResp     atomic.Bool
		activityFailed atomic.Bool
		recovery       atomic.Bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/command":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"name": "review", "description": "Review code", "source": "project"},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/skill":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/session/ses_1/command":
			commandCalled.Add(1)
			_ = json.NewDecoder(r.Body).Decode(&lastCmd)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/session/active":
			if activityFailed.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			activeMap := map[string]bool{}
			if activeResp.Load() {
				activeMap["ses_1"] = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": activeMap})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	sink := &agenttest.Sink{}
	var seq atomic.Uint64
	runtime, err := newOpenCodeSessionRuntime(
		context.Background(),
		openCodeRPC{endpoint: endpoint},
		openCodeSessionInfo{ID: "ses_1"},
		openCodeCatalog{},
		openCodeSessionServices{
			sink:              agent.NewProviderServices(sink),
			claimTurnSequence: func() uint64 { return seq.Add(1) },
			requestRecovery:   func() { recovery.Store(true) },
		},
	)
	require.NoError(t, err)

	// Synchronous command (activeSessions returns idle) completes without turn and checks /command before JoinMemory.
	delivery, err := runtime.SendInput(agent.Input{
		Text:   "/review main",
		Memory: "<leapmux-memory>fact</leapmux-memory>",
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputCompleted, delivery.Disposition)
	assert.Equal(t, int32(1), commandCalled.Load())
	assert.Equal(t, "review", lastCmd.Name)
	assert.Contains(t, lastCmd.Text, "main")
	assert.Contains(t, lastCmd.Text, "leapmux-memory")
	assert.Empty(t, runtime.admissions)
	assert.Empty(t, runtime.replyInputs)
	assert.Empty(t, runtime.steers)

	// Rejects attachments on /command explicitly.
	_, err = runtime.SendInput(agent.Input{
		Text:        "/review",
		Attachments: []*leapmuxv1.Attachment{{Filename: "a.txt", MimeType: "text/plain", Data: []byte("hi")}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "attachments")

	activityFailed.Store(true)
	_, err = runtime.SendInput(agent.Input{Text: "/review"})
	require.NoError(t, err)
	assert.True(t, recovery.Load(), "a failed activity lookup must request recovery")

	// Rejects steering on /command with ErrSteeringUnsupported.
	runtime.setNativeActivity(true, false)
	_, err = runtime.steerQueuedInput(nil, agent.SteerRequest{Content: "/review main", InputID: "in-1", AttemptID: "att-1"})
	assert.ErrorIs(t, err, agent.ErrSteeringUnsupported)
}

func TestOpenCodeCommandActivityVersionAdvanceKeepsTurn(t *testing.T) {
	t.Parallel()

	var runtime *openCodeSessionRuntime
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/command":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"name": "review", "description": "Review code", "source": "project"},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/skill":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/session/ses_1/command":
			// Simulate an SSE activity transition arriving while /command is in flight.
			runtime.setNativeActivity(true, false)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/session/active":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]bool{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	sink := &agenttest.Sink{}
	var seq atomic.Uint64
	runtime, err = newOpenCodeSessionRuntime(
		context.Background(),
		openCodeRPC{endpoint: endpoint},
		openCodeSessionInfo{ID: "ses_1"},
		openCodeCatalog{},
		openCodeSessionServices{
			sink:              agent.NewProviderServices(sink),
			claimTurnSequence: func() uint64 { return seq.Add(1) },
			requestRecovery:   func() {},
		},
	)
	require.NoError(t, err)

	delivery, err := runtime.SendInput(agent.Input{Text: "/review main"})
	require.NoError(t, err)
	assert.Equal(t, agent.InputStartedTurn, delivery.Disposition, "a concurrent activity update must keep the turn active")
	assert.Empty(t, delivery.Receipt.InputID, "a command with no native receipt must use transcript tracking")
	assert.Equal(t, []bool{true}, sink.TurnActiveCalls, "must not publish an extra idle transition when cleared is false")
}

func TestOpenCodeCommandErrorsDisappearedPassThroughAndUncertainReconcile(t *testing.T) {
	t.Parallel()

	var (
		commandStatus atomic.Int32
		activeSession atomic.Bool
		activeCalls   atomic.Int32
		promptCalled  atomic.Int32
		lastPrompt    openCodePrompt
		recoveryCalls atomic.Int32
	)
	commandStatus.Store(http.StatusBadRequest)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/command":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"name": "review", "description": "Review code", "source": "project"},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/skill":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/session/ses_1/command":
			w.WriteHeader(int(commandStatus.Load()))
		case r.Method == http.MethodGet && r.URL.Path == "/api/session/active":
			activeCalls.Add(1)
			m := map[string]bool{}
			if activeSession.Load() {
				m["ses_1"] = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": m})
		case r.Method == http.MethodPost && r.URL.Path == "/api/session/ses_1/prompt":
			promptCalled.Add(1)
			_ = json.NewDecoder(r.Body).Decode(&lastPrompt)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"id": lastPrompt.ID, "sessionID": "ses_1", "type": "user"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	sink := &agenttest.Sink{}
	var seq atomic.Uint64
	runtime, err := newOpenCodeSessionRuntime(
		context.Background(),
		openCodeRPC{endpoint: endpoint},
		openCodeSessionInfo{ID: "ses_1"},
		openCodeCatalogFixture(t),
		openCodeSessionServices{
			sink:              agent.NewProviderServices(sink),
			claimTurnSequence: func() uint64 { return seq.Add(1) },
			requestRecovery:   func() { recoveryCalls.Add(1) },
		},
	)
	require.NoError(t, err)

	// 400 refusal rolls back optimistic active state and fails cleanly without ErrDeliveryUncertain.
	_, err = runtime.SendInput(agent.Input{Text: "/review main"})
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
	assert.False(t, runtime.PublishTurnActive().Active)

	// 500 triggers HTTP delivery uncertainty, reconciles optimistic active state via activeSessions
	// (without using admissions), schedules recovery, and returns ErrDeliveryUncertain.
	commandStatus.Store(http.StatusInternalServerError)
	activeSession.Store(false)
	activeCallsBefore := activeCalls.Load()
	_, err = runtime.SendInput(agent.Input{Text: "/review main"})
	require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	assert.Equal(t, activeCallsBefore+1, activeCalls.Load(), "must reconcile via activeSessions on uncertain delivery")
	assert.Equal(t, int32(1), recoveryCalls.Load())
	assert.Empty(t, runtime.admissions)
	assert.False(t, runtime.PublishTurnActive().Active, "reconciled idle state must clear optimistic active")

	// Disappeared command fails cleanly under Option A instead of falling through.
	runtime.commands.mu.Lock()
	runtime.commands.entries = nil
	runtime.commands.mu.Unlock()
	_, err = runtime.SendInput(agent.Input{Text: "/review main"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer available")
	assert.Equal(t, int32(0), promptCalled.Load())

	// Unrecognized path passes through to /prompt as plain text.
	_, err = runtime.SendInput(agent.Input{Text: "/etc/hosts"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), promptCalled.Load())
	assert.Equal(t, "/etc/hosts", lastPrompt.Text)
}

type openCodeDispatchCheckSink struct {
	*agenttest.Sink
	agent          *Agent
	dispatchLocked bool
	mu             sync.Mutex
}

func (s *openCodeDispatchCheckSink) NotifyCommandsChanged(commands []agent.CommandEntry) {
	// Verify a.dispatch is NOT held when NotifyCommandsChanged is called.
	if s.agent != nil {
		if s.agent.dispatch.TryLock() {
			s.agent.dispatch.Unlock()
		} else {
			s.mu.Lock()
			s.dispatchLocked = true
			s.mu.Unlock()
		}
	}
	s.Sink.NotifyCommandsChanged(commands)
}

func TestOpenCodeAgentLiveCommandsRefreshNotifyUnlockAnd404Tolerance(t *testing.T) {
	t.Parallel()

	t.Run("refreshNativeCatalogLocked publishes NotifyCommandsChanged after dispatch.Unlock", func(t *testing.T) {
		t.Parallel()
		var commandsJSON atomic.Value
		var failSkills atomic.Bool
		commandsJSON.Store(`{"data":[{"name":"review","description":"Review code","source":"project"}]}`)

		rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/model/default":
				_, _ = w.Write([]byte(`{"data":{"providerID":"provider","id":"model"}}`))
			case "/api/model":
				_, _ = w.Write([]byte(`{"data":` + openCodeCatalogModelsFixture + `}`))
			case "/api/agent":
				_, _ = w.Write([]byte(`{"data":` + openCodeCatalogAgentsFixture + `}`))
			case "/api/command":
				_, _ = w.Write([]byte(commandsJSON.Load().(string)))
			case "/api/skill":
				if failSkills.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"name":"skill-a"}]}`))
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		})

		baseSink := &agenttest.Sink{}
		checkSink := &openCodeDispatchCheckSink{Sink: baseSink}
		a := &Agent{
			sink: agent.NewProviderServices(checkSink),
			rpc:  rpc,
			runs: make(map[string]*openCodeRun),
		}
		checkSink.agent = a

		_, readyBefore, _ := a.LiveCommands(context.Background())
		assert.False(t, readyBefore)

		err := a.acceptNativeEvent(context.Background(), json.RawMessage(`{"id":"evt-1","type":"config.updated","created":1000,"data":{}}`))
		require.NoError(t, err)

		require.Eventually(t, a.commandWork.Idle, time.Second, time.Millisecond)
		checkSink.mu.Lock()
		locked := checkSink.dispatchLocked
		checkSink.mu.Unlock()
		assert.False(t, locked, "NotifyCommandsChanged must be called after a.dispatch.Unlock()")

		live, ready, rev := a.LiveCommands(context.Background())
		require.True(t, ready)
		assert.Equal(t, uint64(1), rev)
		require.Len(t, live, 2)
		assert.Equal(t, "review", live[0].Name)
		require.Len(t, baseSink.CommandUpdates(), 1)
		failSkills.Store(true)
		commandsJSON.Store(`{"data":[]}`)
		require.NoError(t, a.acceptNativeEvent(t.Context(), json.RawMessage(`{"id":"evt-2","type":"command.updated","created":1001,"data":{}}`)))
		a.commandWork.CloseAndWait()
		live, _, _ = a.LiveCommands(t.Context())
		require.Len(t, live, 1)
		assert.Equal(t, "skill-a", live[0].Name)
	})

	t.Run("404 on both /api/command and /api/skill is tolerated cleanly", func(t *testing.T) {
		t.Parallel()
		rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/model/default":
				_, _ = w.Write([]byte(`{"data":{"providerID":"provider","id":"model"}}`))
			case "/api/model":
				_, _ = w.Write([]byte(`{"data":` + openCodeCatalogModelsFixture + `}`))
			case "/api/agent":
				_, _ = w.Write([]byte(`{"data":` + openCodeCatalogAgentsFixture + `}`))
			case "/api/command", "/api/skill":
				w.WriteHeader(http.StatusNotFound)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		})

		baseSink := &agenttest.Sink{}
		a := &Agent{
			sink: agent.NewProviderServices(baseSink),
			rpc:  rpc,
			runs: make(map[string]*openCodeRun),
		}
		err := a.acceptNativeEvent(context.Background(), json.RawMessage(`{"id":"evt-2","type":"config.updated","created":1000,"data":{}}`))
		require.NoError(t, err)
		a.commandWork.CloseAndWait()
		live, ready, _ := a.LiveCommands(context.Background())
		assert.False(t, ready)
		assert.Empty(t, live)
		assert.Empty(t, baseSink.CommandUpdates())
	})

	t.Run("lazy load in trySubmitCommand syncs Agent.LiveCommands and notifies sink", func(t *testing.T) {
		t.Parallel()
		rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/command":
				_, _ = w.Write([]byte(`{"data":[{"name":"lint","description":"Run linter","source":"project"}]}`))
			case r.Method == http.MethodGet && r.URL.Path == "/api/skill":
				w.WriteHeader(http.StatusNotFound)
			case r.Method == http.MethodPost && (r.URL.Path == "/api/session/ses_1/command" || r.URL.Path == "/api/session/child/command"):
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodGet && r.URL.Path == "/api/session/active":
				_, _ = w.Write([]byte(`{"data":{}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		baseSink := &agenttest.Sink{}
		a := &Agent{
			Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context()}),
			sink:    agent.NewProviderServices(baseSink),
			rpc:     rpc,
			runs:    make(map[string]*openCodeRun),
		}
		run, err := a.newRun(openCodeSessionInfo{ID: "ses_1"}, a.sink)
		require.NoError(t, err)
		a.Mu.Lock()
		a.root = run
		a.runs["ses_1"] = run
		a.Mu.Unlock()

		delivery, err := a.SendInput(agent.Input{Text: "/lint"})
		require.NoError(t, err)
		assert.Equal(t, agent.InputCompleted, delivery.Disposition)

		child, err := a.newRun(openCodeSessionInfo{ID: "child", ParentID: "ses_1"}, a.sink)
		require.NoError(t, err)
		a.Mu.Lock()
		a.runs["child"] = child
		a.Mu.Unlock()
		childResult, err := a.SendChildInput("child", agent.ChildInput{InputID: "cmd", Content: "/lint"})
		require.NoError(t, err)
		assert.Equal(t, agent.InputCompleted, childResult.Disposition)
		assert.Equal(t, "child", childResult.Receipt.SessionID)
		assert.NotEmpty(t, childResult.Receipt.InputID)

		live, ready, rev := a.LiveCommands(context.Background())
		require.True(t, ready)
		assert.Equal(t, uint64(1), rev)
		require.Len(t, live, 1)
		assert.Equal(t, "lint", live[0].Name)
		require.Len(t, baseSink.CommandUpdates(), 1)
	})
}

func TestOpenCodeCommandCatalogEnvelope(t *testing.T) {
	t.Parallel()
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"name":"lint","description":"Check code"}]}`))
	})
	for _, list := range []func(context.Context) ([]openCodeCommandDescriptor, bool, error){rpc.listCommands, rpc.listSkills} {
		items, ok, err := list(t.Context())
		assert.NoError(t, err)
		assert.True(t, ok)
		if assert.Len(t, items, 1) {
			assert.Equal(t, "lint", items[0].Name)
		}
	}
}

func TestOpenCodeCatalogDistinguishesUnavailableAndEmpty(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
	}{
		{"absent", "{}"},
		{"null", `{"data":null}`},
		{"malformed", `{"data":"invalid"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var available atomic.Bool
			rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) {
				if available.Load() {
					_, _ = w.Write([]byte(`{"data":[]}`))
					return
				}
				_, _ = w.Write([]byte(tc.body))
			})
			sink := &agenttest.Sink{}
			a := &Agent{rpc: rpc, sink: agent.NewProviderServices(sink)}
			a.commands.load(t.Context(), rpc, a.sink, false)
			_, ready, revision := a.LiveCommands(t.Context())
			assert.False(t, ready)
			assert.Zero(t, revision)
			assert.Empty(t, sink.CommandUpdates())

			available.Store(true)
			a.commands.load(t.Context(), rpc, a.sink, false)
			entries, ready, revision := a.LiveCommands(t.Context())
			assert.True(t, ready)
			assert.Empty(t, entries)
			assert.EqualValues(t, 1, revision)
			assert.Len(t, sink.CommandUpdates(), 1)
		})
	}
}
