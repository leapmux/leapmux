package service

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func subscribeReady(
	t *testing.T,
	ctx context.Context,
	bus *PrivateEventsBus,
	owner string,
	opts PrivateSubscribeOptions,
	send func(*leapmuxv1.WorkerPrivateEvent) error,
) <-chan struct{} {
	t.Helper()
	bootstrapped := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = bus.SnapshotAndSubscribe(ctx, userid.MustNew(owner), opts, nil, func(_ context.Context, event *leapmuxv1.WorkerPrivateEvent) error {
			if event.GetStateUpdate().GetBootstrapComplete() != nil {
				close(bootstrapped)
				return nil
			}
			return send(event)
		})
	}()
	select {
	case <-bootstrapped:
	case <-time.After(30 * time.Second):
		t.Fatalf("subscriber for %s never completed bootstrap", owner)
	}
	return done
}

func TestPrivateEventsBus_PublishesToSubscribersOfSameOwner(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()

	got := make(chan *leapmuxv1.WorkerPrivateEvent, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	subscribeReady(t, ctx, bus, "user-1", PrivateSubscribeOptions{ClientID: "tab-1:worker-meta"}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		got <- evt
		return nil
	})
	bus.PublishAgentState(userid.MustNew("user-1"), &leapmuxv1.AgentStateLevel{
		AgentId: "agent-1",
		Title:   "new title",
	}, "tab-1:worker-meta", 7)

	select {
	case evt := <-got:
		assert.Equal(t, "new title", evt.GetStateUpdate().GetAgentState().GetTitle())
		assert.Equal(t, uint64(7), evt.GetAckedClientSeq())
		assert.Positive(t, evt.GetRev())
	case <-time.After(10 * time.Second):
		t.Fatal("subscriber did not receive the published event")
	}
}

func TestPrivateEventsBus_PublishesTheQuakePanelCommand(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()

	got := make(chan *leapmuxv1.WorkerPrivateEvent, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	subscribeReady(t, ctx, bus, "user-1", PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		got <- evt
		return nil
	})
	bus.PublishQuakePanelCommand(userid.MustNew("user-1"), "/repo", leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_TOGGLE)

	select {
	case evt := <-got:
		cmd := evt.GetCommand().GetQuakePanelCommand()
		require.NotNil(t, cmd)
		assert.Equal(t, "/repo", cmd.GetWorkingDir())
		assert.Equal(t, leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_TOGGLE, cmd.GetAction())
	case <-time.After(10 * time.Second):
		t.Fatal("subscriber did not receive the published command")
	}
}

func TestTabPayloadStore_SnapshotReplaysFactsAndNoCommands(t *testing.T) {
	t.Parallel()

	store, bus, _ := newTabPayloadTestStore(t)
	ctx := context.Background()
	owner := userid.MustNew("user-1")

	require.NoError(t, store.Register(ctx, RegisterTabPayloadParams{
		UserID:  owner.String(),
		TabID:   "file-1",
		Payload: filePayload(testutil.NativeAbsPath("/repo/README.md")),
	}))
	bus.PublishQuakePanelCommand(owner, "/repo", leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_OPEN)

	snapshot, err := store.SnapshotForOwner(ctx, owner)
	require.NoError(t, err)
	require.NotEmpty(t, snapshot, "the snapshot must carry the facts the worker holds")
	for _, update := range snapshot {
		assert.NotNil(t, update.GetTabPayloadRegistered(),
			"every snapshot update is a stored tab payload")
	}
}

func TestPrivateEventsBus_DoesNotReplayTheQuakePanelCommand(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	bus.PublishQuakePanelCommand(userid.MustNew("user-1"), "/repo", leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_OPEN)

	got := make(chan *leapmuxv1.WorkerPrivateEvent, 4)
	subscribeReady(t, ctx, bus, "user-1", PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		got <- evt
		return nil
	})

	select {
	case evt := <-got:
		t.Fatalf("a transient command must not be replayed, got %v", evt.GetPayload())
	case <-time.After(150 * time.Millisecond):
	}
}

func TestPrivateEventsBus_DoesNotLeakAcrossOwners(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()

	got := make(chan *leapmuxv1.WorkerPrivateEvent, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	subscribeReady(t, ctx, bus, "user-1", PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		got <- evt
		return nil
	})

	bus.PublishAgentState(userid.MustNew("user-2"), &leapmuxv1.AgentStateLevel{AgentId: "a1", Title: "leaked"}, "", 0)
	bus.PublishAgentState(userid.MustNew("user-1"), &leapmuxv1.AgentStateLevel{AgentId: "a2", Title: "mine"}, "", 0)

	select {
	case evt := <-got:
		assert.Equal(t, "mine", evt.GetStateUpdate().GetAgentState().GetTitle())
	case <-time.After(10 * time.Second):
		t.Fatal("subscriber did not receive its own owner's event")
	}
	assert.Empty(t, got, "no further event may arrive")
}

func TestPrivateEventsBus_CoalescesStateAndRemovalOverwritesLevel(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("user-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	snapshotStarted := make(chan struct{})
	releaseSnapshot := make(chan struct{})
	var mu sync.Mutex
	var received []*leapmuxv1.WorkerPrivateEvent
	done := make(chan error, 1)

	go func() {
		done <- bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{},
			func(context.Context, userid.UserID) PrivateSnapshotResult {
				vers := bus.SnapshotDomainVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
				close(snapshotStarted)
				<-releaseSnapshot
				return PrivateSnapshotResult{Versions: vers}
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				mu.Lock()
				received = append(received, evt)
				mu.Unlock()
				return nil
			})
	}()
	<-snapshotStarted

	// Flood 500 state updates for agent-1 (never overflows), plus level->removed for agent-2.
	for i := 1; i <= 500; i++ {
		bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{
			AgentId: "agent-1",
			Title:   fmt.Sprintf("v-%d", i),
		}, "", 0)
	}
	bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "agent-2", Title: "live"}, "", 0)
	bus.PublishAgentRemoved(owner, "agent-2")
	close(releaseSnapshot)

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) >= 3
	}, 2*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, received, 3, "expected bootstrap_complete + coalesced agent-1 + coalesced agent-2 removed")
	require.NotNil(t, received[0].GetStateUpdate().GetBootstrapComplete())
	assert.Equal(t, bus.BootID(), received[0].GetStateUpdate().GetBootstrapComplete().GetWorkerBootId())
	assert.Equal(t, "v-500", received[1].GetStateUpdate().GetAgentState().GetTitle())
	assert.Equal(t, "agent-2", received[2].GetStateUpdate().GetAgentRemoved().GetAgentId())
}

func TestPrivateEventsBus_SnapshotVersionsFlushOnlyNewerEntitiesAndFreezeAck(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("user-1")
	const clientID = "tab-1:worker-meta"

	// Pre-snapshot mutation records ack=2.
	bus.PublishWorkerIdentity(owner, "Initial", clientID, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	snapshotStarted := make(chan struct{})
	releaseSnapshot := make(chan struct{})
	var mu sync.Mutex
	var received []*leapmuxv1.WorkerPrivateEvent
	done := make(chan error, 1)

	go func() {
		done <- bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{ClientID: clientID},
			func(context.Context, userid.UserID) PrivateSnapshotResult {
				vers := bus.SnapshotDomainVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO)
				close(snapshotStarted)
				<-releaseSnapshot
				return PrivateSnapshotResult{
					Updates:  []*leapmuxv1.WorkerStateUpdate{workerIdentityStateUpdate("Initial")},
					Versions: vers,
				}
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				mu.Lock()
				received = append(received, evt)
				mu.Unlock()
				return nil
			})
	}()
	<-snapshotStarted

	// Concurrent rename during snapshot bumps ack to 3.
	bus.PublishWorkerIdentity(owner, "Renamed", clientID, 3)
	close(releaseSnapshot)

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) >= 3
	}, 2*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, received, 3)
	// Snapshot frame + BootstrapComplete carry snapshotAckedSeq=2 (never prematurely 3!).
	assert.Equal(t, "Initial", received[0].GetStateUpdate().GetWorkerIdentity().GetName())
	assert.Equal(t, uint64(2), received[0].GetAckedClientSeq())
	require.NotNil(t, received[1].GetStateUpdate().GetBootstrapComplete())
	assert.Equal(t, uint64(2), received[1].GetAckedClientSeq())
	// Post-bootstrap flush carries the concurrent rename and ack=3.
	assert.Equal(t, "Renamed", received[2].GetStateUpdate().GetWorkerIdentity().GetName())
	assert.Equal(t, uint64(3), received[2].GetAckedClientSeq())
}

func TestPrivateEventsBus_ClientAckLRUCap256(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("user-1")

	for i := 1; i <= 260; i++ {
		bus.PublishWorkerIdentity(owner, "W", fmt.Sprintf("client-%d", i), uint64(i))
	}
	assert.Equal(t, uint64(0), bus.ClientAck(owner, "client-1"), "oldest clients past 256 must be evicted")
	assert.Equal(t, uint64(0), bus.ClientAck(owner, "client-4"))
	assert.Equal(t, uint64(5), bus.ClientAck(owner, "client-5"))
	assert.Equal(t, uint64(260), bus.ClientAck(owner, "client-260"))
}

func TestPrivateEventsBus_StopClosesSubscribers(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()

	registered := make(chan struct{})
	done := make(chan struct{})
	go func() {
		_ = bus.SnapshotAndSubscribe(context.Background(), userid.MustNew("user-1"), PrivateSubscribeOptions{},
			func(context.Context, userid.UserID) PrivateSnapshotResult {
				close(registered)
				return PrivateSnapshotResult{}
			}, func(_ context.Context, _ *leapmuxv1.WorkerPrivateEvent) error {
				return nil
			})
		close(done)
	}()
	<-registered

	bus.Stop()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Subscribe did not return after Stop")
	}
}

func TestPrivateEventsBus_MultipleSubscribersOnSameOwnerAllReceive(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()

	got1 := make(chan *leapmuxv1.WorkerPrivateEvent, 2)
	got2 := make(chan *leapmuxv1.WorkerPrivateEvent, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	subscribeReady(t, ctx, bus, "user-1", PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		got1 <- evt
		return nil
	})
	subscribeReady(t, ctx, bus, "user-1", PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		got2 <- evt
		return nil
	})

	bus.PublishAgentState(userid.MustNew("user-1"), &leapmuxv1.AgentStateLevel{AgentId: "a1", Title: "T"}, "", 0)

	select {
	case <-got1:
	case <-time.After(time.Second):
		t.Fatal("first subscriber did not receive event")
	}
	select {
	case <-got2:
	case <-time.After(time.Second):
		t.Fatal("second subscriber did not receive event")
	}
}

func TestPrivateEventsBus_CommandFloodCancelsSnapshotOnlyForCriticalCommands(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		bus := NewPrivateEventsBus()
		bus.cmdBufSize = 2
		defer bus.Stop()
		owner := userid.MustNew("user-1")
		started := make(chan struct{})
		ended := make(chan error, 1)
		go func() {
			ended <- bus.SnapshotAndSubscribe(t.Context(), owner, PrivateSubscribeOptions{},
				func(ctx context.Context, _ userid.UserID) PrivateSnapshotResult {
					close(started)
					<-ctx.Done()
					return PrivateSnapshotResult{}
				},
				func(context.Context, *leapmuxv1.WorkerPrivateEvent) error {
					return nil
				},
			)
		}()
		<-started

		// Sheddable notifications never overflow the ring.
		for i := range 10 {
			bus.PublishUserNotification(owner, &leapmuxv1.UserNotification{Id: fmt.Sprintf("n-%d", i)})
		}
		synctest.Wait()
		select {
		case err := <-ended:
			t.Fatalf("sheddable notifications must not cancel subscriber, got %v", err)
		default:
		}

		// Critical command flood past cmdBufSize cancels with errPrivateEventOverflow.
		for i := range 4 {
			bus.PublishArtifactRevisionsChanged(owner, fmt.Sprintf("art-%d", i))
		}
		synctest.Wait()
		select {
		case err := <-ended:
			require.ErrorIs(t, err, errPrivateEventOverflow)
		default:
			t.Fatal("critical command overflow did not cancel the blocked snapshot")
		}
		assert.False(t, bus.HasSubscribers(owner))
	})
}

func TestPrivateEventsBus_StopRacesSubscribeAndPublish(t *testing.T) {
	t.Parallel()

	const goroutines = 24
	bus := NewPrivateEventsBus()
	owner := userid.MustNew("user-1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	start := make(chan struct{})

	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{}, nil, func(context.Context, *leapmuxv1.WorkerPrivateEvent) error { return nil })
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "a1", Title: "T"}, "c1", 1)
		}()
	}
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			<-start
			bus.Stop()
		}()
	}

	close(start)
	wg.Wait()

	require.NoError(t, bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{}, nil, func(context.Context, *leapmuxv1.WorkerPrivateEvent) error {
		t.Error("a subscriber registered after Stop must never receive an event")
		return nil
	}))
}

func TestPrivateEventsBus_HasSubscribers(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	alice := userid.MustNew("alice")
	bob := userid.MustNew("bob")

	assert.False(t, bus.HasSubscribers(userid.UserID{}), "zero owner never has subscribers")
	assert.False(t, bus.HasSubscribers(alice), "unsubscribed owner reports false")

	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = bus.SnapshotAndSubscribe(ctx, alice, PrivateSubscribeOptions{},
			func(context.Context, userid.UserID) PrivateSnapshotResult {
				close(ready)
				return PrivateSnapshotResult{}
			},
			func(context.Context, *leapmuxv1.WorkerPrivateEvent) error { return nil },
		)
	}()
	<-ready

	assert.True(t, bus.HasSubscribers(alice), "active subscriber reports true for its owner")
	assert.False(t, bus.HasSubscribers(bob), "active subscriber does not report true for another owner")

	cancel()
	<-done
	assert.False(t, bus.HasSubscribers(alice), "canceled subscriber removes owner entry")

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	ready2 := make(chan struct{})
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		_ = bus.SnapshotAndSubscribe(ctx2, alice, PrivateSubscribeOptions{},
			func(context.Context, userid.UserID) PrivateSnapshotResult {
				close(ready2)
				return PrivateSnapshotResult{}
			},
			func(context.Context, *leapmuxv1.WorkerPrivateEvent) error { return nil },
		)
	}()
	<-ready2
	assert.True(t, bus.HasSubscribers(alice))
	bus.Stop()
	assert.False(t, bus.HasSubscribers(alice), "stopped bus reports false")
	<-done2
}

// TestWorkerPrivateEventClassification ensures every WorkerStateUpdate and
// WorkerLiveCommand oneof variant has an explicit classification in
// classifyWorkerStateUpdate / classifyWorkerLiveCommand.
func TestWorkerPrivateEventClassification(t *testing.T) {
	t.Parallel()

	agentTab := &leapmuxv1.TabIdent{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	stateFixtures := map[protoreflect.Name]*leapmuxv1.WorkerStateUpdate{
		"bootstrap_complete": {Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{
			BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{WorkerBootId: "boot-1"},
		}},
		"worker_identity": {Update: &leapmuxv1.WorkerStateUpdate_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentityState{Name: "Box"},
		}},
		"agent_state": {Update: &leapmuxv1.WorkerStateUpdate_AgentState{
			AgentState: &leapmuxv1.AgentStateLevel{AgentId: "a1"},
		}},
		"agent_removed": {Update: &leapmuxv1.WorkerStateUpdate_AgentRemoved{
			AgentRemoved: &leapmuxv1.AgentStateRemoved{AgentId: "a1"},
		}},
		"terminal_state": {Update: &leapmuxv1.WorkerStateUpdate_TerminalState{
			TerminalState: &leapmuxv1.TerminalStateLevel{TerminalId: "t1"},
		}},
		"terminal_removed": {Update: &leapmuxv1.WorkerStateUpdate_TerminalRemoved{
			TerminalRemoved: &leapmuxv1.TerminalStateRemoved{TerminalId: "t1"},
		}},
		"agent_controls": {Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
			AgentControls: &leapmuxv1.AgentControlsState{AgentId: "a1"},
		}},
		"tab_attention": {Update: &leapmuxv1.WorkerStateUpdate_TabAttention{
			TabAttention: &leapmuxv1.TabAttentionState{Tab: agentTab},
		}},
		"git_repo": {Update: &leapmuxv1.WorkerStateUpdate_GitRepo{
			GitRepo: &leapmuxv1.GitRepoStateLevel{Toplevel: "/repo"},
		}},
		"tab_payload_registered": {Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "f1"},
		}},
		"tab_payload_revoked": {Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "f1"},
		}},
		"tab_status_changed": {Update: &leapmuxv1.WorkerStateUpdate_TabStatusChanged{
			TabStatusChanged: &leapmuxv1.TabStatusChanged{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		}},
		"tab_tunnels_changed": {Update: &leapmuxv1.WorkerStateUpdate_TabTunnelsChanged{
			TabTunnelsChanged: &leapmuxv1.TabTunnelsChanged{},
		}},
		"ssh_hosts_changed": {Update: &leapmuxv1.WorkerStateUpdate_SshHostsChanged{
			SshHostsChanged: &leapmuxv1.SshHostsChanged{},
		}},
		"user_notification_cleared": {Update: &leapmuxv1.WorkerStateUpdate_UserNotificationCleared{
			UserNotificationCleared: &leapmuxv1.UserNotificationCleared{Id: "n1"},
		}},
		"tab_close_finished": {Update: &leapmuxv1.WorkerStateUpdate_TabCloseFinished{
			TabCloseFinished: &leapmuxv1.TabCloseFinished{Tab: agentTab, CloseId: "c1"},
		}},
		"artifact_revision_subscription_ready": {Update: &leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady{
			ArtifactRevisionSubscriptionReady: &leapmuxv1.ArtifactRevisionSubscriptionReady{},
		}},
		"agent_input_queue_revision": {Update: &leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision{
			AgentInputQueueRevision: &leapmuxv1.AgentInputQueueRevisionLevel{AgentId: "a1", Revision: 1},
		}},
	}

	updateOneof := (&leapmuxv1.WorkerStateUpdate{}).ProtoReflect().Descriptor().Oneofs().ByName("update")
	require.NotNil(t, updateOneof)
	for i := range updateOneof.Fields().Len() {
		field := updateOneof.Fields().Get(i)
		fixture, ok := stateFixtures[field.Name()]
		require.Truef(t, ok, "missing WorkerStateUpdate fixture for %s", field.Name())
		key, publishable := classifyWorkerStateUpdate(fixture)
		if field.Name() == "bootstrap_complete" {
			assert.False(t, publishable)
		} else {
			assert.Truef(t, publishable, "state update %s must be publishable", field.Name())
			assert.NotEqual(t, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_UNSPECIFIED, key.domain)
			assert.NotEmpty(t, key.entityKey)
		}
	}

	// Verify removal and level share the exact same coalescing key.
	kAgentState, _ := classifyWorkerStateUpdate(stateFixtures["agent_state"])
	kAgentRemoved, _ := classifyWorkerStateUpdate(stateFixtures["agent_removed"])
	assert.Equal(t, kAgentState, kAgentRemoved)
	kTermState, _ := classifyWorkerStateUpdate(stateFixtures["terminal_state"])
	kTermRemoved, _ := classifyWorkerStateUpdate(stateFixtures["terminal_removed"])
	assert.Equal(t, kTermState, kTermRemoved)
	kPayReg, _ := classifyWorkerStateUpdate(stateFixtures["tab_payload_registered"])
	kPayRev, _ := classifyWorkerStateUpdate(stateFixtures["tab_payload_revoked"])
	assert.Equal(t, kPayReg, kPayRev)

	cmdFixtures := map[protoreflect.Name]*leapmuxv1.WorkerLiveCommand{
		"quake_panel_command": {Command: &leapmuxv1.WorkerLiveCommand_QuakePanelCommand{
			QuakePanelCommand: &leapmuxv1.QuakePanelCommand{WorkingDir: "/repo"},
		}},
		"user_notification": {Command: &leapmuxv1.WorkerLiveCommand_UserNotification{
			UserNotification: &leapmuxv1.UserNotification{Id: "n1"},
		}},
		"tab_reveal_command": {Command: &leapmuxv1.WorkerLiveCommand_TabRevealCommand{
			TabRevealCommand: &leapmuxv1.TabRevealCommand{TabId: "t1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		}},
		"artifact_revisions_changed": {Command: &leapmuxv1.WorkerLiveCommand_ArtifactRevisionsChanged{
			ArtifactRevisionsChanged: &leapmuxv1.ArtifactRevisionsChanged{ArtifactId: "art-1"},
		}},
		"agent_turn_end": {Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{
			AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: "a1"},
		}},
		"agent_input_reply_changed": {Command: &leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged{
			AgentInputReplyChanged: &leapmuxv1.AgentInputReplyEvent{AgentId: "a1"},
		}},
		"terminal_signal": {Command: &leapmuxv1.WorkerLiveCommand_TerminalSignal{
			TerminalSignal: &leapmuxv1.TerminalSignalEvent{TerminalId: "t1"},
		}},
	}
	cmdOneof := (&leapmuxv1.WorkerLiveCommand{}).ProtoReflect().Descriptor().Oneofs().ByName("command")
	require.NotNil(t, cmdOneof)
	for i := range cmdOneof.Fields().Len() {
		field := cmdOneof.Fields().Get(i)
		fixture, ok := cmdFixtures[field.Name()]
		require.Truef(t, ok, "missing WorkerLiveCommand fixture for %s", field.Name())
		domain, valid := classifyWorkerLiveCommand(fixture)
		assert.Truef(t, valid, "command %s must be classified", field.Name())
		assert.NotEqual(t, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_UNSPECIFIED, domain)
	}
}
