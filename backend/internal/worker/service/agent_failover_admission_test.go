package service

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

func TestFailoverAliasRequiresOwnershipAtEveryHop(t *testing.T) {
	t.Parallel()

	for _, foreignHop := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("hop-%d", foreignHop), func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			svc, dispatcher, _ := setupTestService(t)
			for hop, agentID := range []string{"retired-origin", "retired-intermediate", "current-attempt"} {
				owner := svc.RegisteredBy().String()
				if hop == foreignHop {
					owner = "former-owner"
				}
				require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
					ID: agentID, WorkingDir: t.TempDir(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
				}))
				require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
					UserID: owner, WorkerID: svc.WorkerID, TabID: agentID, TabType: int64(v1.TabType_TAB_TYPE_AGENT),
					State: creationCommitted, RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
					PublicationResult: []byte{}, RuntimePayload: []byte{},
				}))
			}
			for source, successor := range map[string]string{"retired-origin": "retired-intermediate", "retired-intermediate": "current-attempt"} {
				require.NoError(t, expectFailoverWrite(svc.Queries.SetAgentAttemptSuccessor(ctx, db.SetAgentAttemptSuccessorParams{SourceID: source, SuccessorID: successor})))
				_, err := svc.Queries.CloseAgent(ctx, source)
				require.NoError(t, err)
			}
			seedLandmark(t, svc, "current-attempt", "current-transcript", v1.LandmarkKind_LANDMARK_KIND_TURN_END)
			for _, call := range []struct {
				method  string
				request proto.Message
			}{
				{rpc.WorkerAgentServiceListAgentMessagesProcedure, &v1.ListAgentMessagesRequest{AgentId: "retired-origin"}},
				{rpc.WorkerAgentInputServiceEnqueueAgentInputProcedure, &v1.EnqueueAgentInputRequest{
					AgentId: "retired-origin", InputId: "aliased-input", Text: "Should stay out of this queue.",
					Kind: v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
				}},
			} {
				writer := newTestWriter()
				dispatchRecoveryRequest(ctx, svc, dispatcher.Dispatcher, call.method, call.request, writer)
				assert.Empty(t, writer.responsesSnapshot(), call.method)
				requireRejection(t, writer, codes.NotFound)
			}
			writer := newTestWriter()
			dispatchRecoveryRequest(ctx, svc, dispatcher.Dispatcher, rpc.WorkerAgentServiceListAgentsProcedure,
				&v1.ListAgentsRequest{TabIds: []string{"retired-origin"}}, writer)
			response := decodeQueueResponse(t, writer, &v1.ListAgentsResponse{})
			assert.Empty(t, response.GetAgents())
		})
	}
}

func TestFailoverColdSuccessorStartupLeavesPublicationToFailover(t *testing.T) {
	t.Parallel()

	ctx := creationOutcomeContext(t)
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "worker.db")
	database := openRecoveryDatabase(t, path)
	cfg := useFailoverHub(hub.config(database, directory), hub)
	listOwned := cfg.ListOwnedTabs
	cfg.ListOwnedTabs = func(ctx context.Context) (*v1.ListOwnedTabsForWorkerResponse, error) {
		owned, err := listOwned(ctx)
		if err == nil && len(owned.GetTabStates()) == 1 && owned.GetTabStates()[0].GetTab().GetTabId() != failoverFixtureSource {
			return nil, connect.NewError(connect.CodeUnavailable, "fixture interrupted successor inventory")
		}
		return owned, err
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	seedFailoverSource(t, hub, svc, directory, nil)
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		svc.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
		return nil, nil
	}
	request := &v1.FailoverAgentRequest{AgentId: failoverFixtureSource, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX, RequestId: "cold-successor"}
	writer := newTestWriter()
	dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, writer)
	requireRejection(t, writer, codes.Unavailable)
	svc.Shutdown()
	require.NoError(t, database.Close())

	freshDB := openRecoveryDatabase(t, path)
	fresh, _ := newRecoveryService(t, useFailoverHub(hub.config(freshDB, directory), hub))
	starts := failCreationProcessStarts(fresh)
	fresh.RestoreState()
	row, err := fresh.Queries.GetAgentFailoverByRequestID(ctx, db.GetAgentFailoverByRequestIDParams{
		OwnerUserID: hub.owner.String(), WorkerID: hub.workerID, HubAuthorityID: cfg.HubAuthorityID, RequestID: request.GetRequestId(),
	})
	require.NoError(t, err)
	require.Equal(t, failoverReplaced, row.State)
	attempt, err := fresh.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: row.NewAgentID})
	require.NoError(t, err)
	require.Equal(t, creationPublished, attempt.State)
	assert.ErrorContains(t, fresh.awaitCreationStartup(ctx, v1.TabType_TAB_TYPE_AGENT, row.NewAgentID), "pending failover")
	assert.Zero(t, starts.Load())
	current, err := fresh.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: row.NewAgentID})
	require.NoError(t, err)
	assert.Equal(t, attempt, current)
	require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
	require.NoError(t, fresh.awaitCreationStartup(ctx, v1.TabType_TAB_TYPE_AGENT, row.NewAgentID))
}

type failoverAncestryRecorder struct {
	fakeRemoteIPC
	blockedTabID string
	mintStarted  chan struct{}
	releaseMint  <-chan struct{}
	ancestryMu   sync.Mutex
	ancestry     map[string][]channel.CallingAgent
}

func (f *failoverAncestryRecorder) AgentSpawning(info AgentSpawnInfo) ([]string, func(), error) {
	f.recordAncestry(info.TabID, info.Agents)
	return nil, func() {}, nil
}

func (f *failoverAncestryRecorder) TerminalSpawning(info TerminalSpawnInfo) ([]string, func(), error) {
	f.recordAncestry(info.TabID, info.Agents)
	return nil, func() {}, nil
}

func (f *failoverAncestryRecorder) recordAncestry(tabID string, agents []channel.CallingAgent) {
	if tabID == f.blockedTabID {
		close(f.mintStarted)
		<-f.releaseMint
	}
	f.ancestryMu.Lock()
	defer f.ancestryMu.Unlock()
	f.ancestry[tabID] = slices.Clone(agents)
}

func (f *failoverAncestryRecorder) RewriteCallingAgent(_ userid.UserID, _, sourceID string, replacement channel.CallingAgent) {
	f.ancestryMu.Lock()
	defer f.ancestryMu.Unlock()
	for _, agents := range f.ancestry {
		for i := range agents {
			if agents[i].ID == sourceID {
				agents[i] = replacement
			}
		}
	}
}

func TestFailoverSerializesControlAncestryWithRemint(t *testing.T) {
	t.Parallel()
	for _, tabID := range []string{"independent-child", "terminal-child"} {
		t.Run(tabID, func(t *testing.T) {
			t.Parallel()
			verifyFailoverSerializesControlRemint(t, tabID)
		})
	}
}

func verifyFailoverSerializesControlRemint(t *testing.T, tabID string) {
	t.Helper()
	ctx := creationOutcomeContext(t)
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(directory, "worker.db"))
	cfg := useFailoverHub(hub.config(database, directory), hub)
	beforePublication, allowPublication := make(chan struct{}), make(chan struct{})
	publish := sync.OnceFunc(func() { close(allowPublication) })
	defer publish()
	replace := cfg.ReplacePublishedTab
	cfg.ReplacePublishedTab = func(ctx context.Context, request *v1.ReplacePublishedTabRequest) (*v1.ReplacePublishedTabResponse, error) {
		close(beforePublication)
		select {
		case <-allowPublication:
			return replace(ctx, request)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	seedFailoverSource(t, hub, svc, directory, nil)
	seedFailoverChildren(t, hub, svc, directory)
	mintStarted, releaseMint := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseMint) })
	defer release()
	recorder := &failoverAncestryRecorder{
		blockedTabID: tabID, mintStarted: mintStarted, releaseMint: releaseMint, ancestry: make(map[string][]channel.CallingAgent),
	}
	svc.ControlIPC = recorder
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		svc.Agents.PutAgentForTest(opts.AgentID, agenttest.NewRunningAgent("replacement-session"))
		return nil, nil
	}
	terminalRow, err := svc.Queries.GetTerminal(ctx, "terminal-child")
	require.NoError(t, err)
	spawnInfo := TerminalSpawnInfo{
		UserID: hub.owner, WorkerID: hub.workerID, TabID: terminalRow.ID,
		WorkingDir: terminalRow.WorkingDir, Agents: terminalRow.OpenedByAgents,
	}

	request := &v1.FailoverAgentRequest{
		AgentId: failoverFixtureSource, TargetProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX, RequestId: "ancestry-request",
	}
	writer := newTestWriter()
	failoverDone := make(chan struct{})
	go func() {
		defer close(failoverDone)
		dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerAgentServiceFailoverAgentProcedure, request, writer)
	}()
	select {
	case <-beforePublication:
	case <-ctx.Done():
		t.Fatal("the failover did not reach the Hub")
	}
	mintDone := make(chan error, 1)
	go func() {
		if tabID == terminalRow.ID {
			_, _, err := svc.spawnTerminalControlSocket(spawnInfo)
			mintDone <- err
			return
		}
		_, err := svc.remintAgentControlIPC(agent.Options{AgentID: tabID, WorkingDir: directory}, "fixture")
		mintDone <- err
	}()
	select {
	case <-mintStarted:
	case <-ctx.Done():
		t.Fatal("the child did not reach the factory after reading the old ancestry")
	}
	publish()
	ancestryKey := creationKey{hub.owner.String(), failoverControlAncestryKey}
	require.Eventually(t, func() bool {
		select {
		case <-failoverDone:
			return true
		default:
		}
		svc.creations.mu.Lock()
		defer svc.creations.mu.Unlock()
		lock := svc.creations.locks[ancestryKey]
		return lock != nil && lock.users == 2
	}, 30*time.Second, 5*time.Millisecond, "the failover must reach the ancestry transition while the child is minting")
	release()
	select {
	case err := <-mintDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the child mint did not complete")
	}
	select {
	case <-failoverDone:
	case <-ctx.Done():
		t.Fatal("the failover did not complete")
	}
	require.Empty(t, writer.rejections())
	response := decodeQueueResponse(t, writer, &v1.FailoverAgentResponse{})
	replacement := channel.CallingAgent{ID: response.GetAgent().GetId(), Provider: v1.AgentProvider_AGENT_PROVIDER_CODEX}
	recorder.ancestryMu.Lock()
	childAncestry := slices.Clone(recorder.ancestry[tabID])
	recorder.ancestryMu.Unlock()
	assert.Contains(t, childAncestry, replacement)
	assert.NotContains(t, childAncestry, channel.CallingAgent{ID: failoverFixtureSource, Provider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE})
	if tabID == terminalRow.ID {
		return
	}

	// The terminal restart carries options captured before the transition.
	// Its token must still read the new durable ancestry.
	restartCtx, handle := svc.beginTerminalStartup(terminalRow.ID, testutil.TestShell())
	require.NotNil(t, handle)
	svc.runTerminalRestart(restartCtx, terminal.Options{
		ID: terminalRow.ID, Shell: testutil.TestShell(), WorkingDir: directory, Cols: 80, Rows: 25,
	}, spawnInfo, 0, func(terminal.Output) {}, func(string, int) {}, handle)
	recorder.ancestryMu.Lock()
	terminalAncestry := slices.Clone(recorder.ancestry[terminalRow.ID])
	recorder.ancestryMu.Unlock()
	assert.Equal(t, []channel.CallingAgent{replacement}, terminalAncestry)
}
