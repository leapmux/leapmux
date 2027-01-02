package service

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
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
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				vers := bus.SnapshotDomainVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
				close(snapshotStarted)
				<-releaseSnapshot
				return PrivateSnapshotResult{Versions: vers}, nil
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
	bus.PublishAgentRemoved(owner, &leapmuxv1.AgentStateRemoved{AgentId: "agent-2"})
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
	bus.PublishWorkerIdentity(owner, "Initial", "os:linux", leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, clientID, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	snapshotStarted := make(chan struct{})
	releaseSnapshot := make(chan struct{})
	var mu sync.Mutex
	var received []*leapmuxv1.WorkerPrivateEvent
	done := make(chan error, 1)

	go func() {
		done <- bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{ClientID: clientID},
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				vers := bus.SnapshotDomainVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO)
				close(snapshotStarted)
				<-releaseSnapshot
				return PrivateSnapshotResult{
					Updates:  []*leapmuxv1.WorkerStateUpdate{workerIdentityStateUpdate("Initial", "os:linux", leapmuxv1.WorkerColor_WORKER_COLOR_BLUE)},
					Versions: vers,
				}, nil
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
	bus.PublishWorkerIdentity(owner, "Renamed", "os:linux", leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, clientID, 3)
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

func TestPrivateEventsBus_AckedClientSeqNeverLeadsStateUpdate(t *testing.T) {
	t.Parallel()

	t.Run("multi-entity batch stamps per-entry acked_client_seq", func(t *testing.T) {
		t.Parallel()

		bus := NewPrivateEventsBus()
		defer bus.Stop()
		owner := userid.MustNew("user-1")
		const clientID = "tab-1:worker-meta"

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		snapshotStarted := make(chan struct{})
		releaseSnapshot := make(chan struct{})
		var mu sync.Mutex
		var received []*leapmuxv1.WorkerPrivateEvent
		done := make(chan error, 1)

		go func() {
			done <- bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{ClientID: clientID},
				func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
					close(snapshotStarted)
					<-releaseSnapshot
					return PrivateSnapshotResult{}, nil
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					mu.Lock()
					received = append(received, evt)
					mu.Unlock()
					return nil
				})
		}()
		<-snapshotStarted

		bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "A1"}, clientID, 1)
		bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "agent-2", Title: "A2"}, clientID, 2)
		close(releaseSnapshot)

		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(received) >= 3
		}, 2*time.Second, 5*time.Millisecond)
		cancel()
		require.NoError(t, <-done)

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, received, 3)
		require.NotNil(t, received[0].GetStateUpdate().GetBootstrapComplete())
		assert.Equal(t, uint64(0), received[0].GetAckedClientSeq())
		assert.Equal(t, "agent-1", received[1].GetStateUpdate().GetAgentState().GetAgentId())
		assert.Equal(t, uint64(1), received[1].GetAckedClientSeq(), "agent-1 frame must not ack agent-2's seq=2 before agent-2 arrives")
		assert.Equal(t, "agent-2", received[2].GetStateUpdate().GetAgentState().GetAgentId())
		assert.Equal(t, uint64(2), received[2].GetAckedClientSeq())
	})

	t.Run("coalesced update moving earlier seq behind later entity holds ack", func(t *testing.T) {
		t.Parallel()

		bus := NewPrivateEventsBus()
		defer bus.Stop()
		owner := userid.MustNew("user-1")
		const clientID = "tab-1:worker-meta"

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		snapshotStarted := make(chan struct{})
		releaseSnapshot := make(chan struct{})
		var mu sync.Mutex
		var received []*leapmuxv1.WorkerPrivateEvent
		done := make(chan error, 1)

		go func() {
			done <- bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{ClientID: clientID},
				func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
					close(snapshotStarted)
					<-releaseSnapshot
					return PrivateSnapshotResult{}, nil
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					mu.Lock()
					received = append(received, evt)
					mu.Unlock()
					return nil
				})
		}()
		<-snapshotStarted

		// seq=1 updates agent-1, seq=2 updates agent-2, then an unrelated update
		// on agent-1 moves agent-1's rev past agent-2 before drain.
		bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "A1"}, clientID, 1)
		bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "agent-2", Title: "A2"}, clientID, 2)
		bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "A1", ReadSeq: 1}, "", 0)
		close(releaseSnapshot)

		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(received) >= 3
		}, 2*time.Second, 5*time.Millisecond)
		cancel()
		require.NoError(t, <-done)

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, received, 3)
		assert.Equal(t, "agent-2", received[1].GetStateUpdate().GetAgentState().GetAgentId())
		assert.Equal(t, uint64(0), received[1].GetAckedClientSeq(), "agent-2 frame must not ack seq=1 before agent-1 is delivered")
		assert.Equal(t, "agent-1", received[2].GetStateUpdate().GetAgentState().GetAgentId())
		assert.Equal(t, uint64(2), received[2].GetAckedClientSeq())
	})

	t.Run("concurrent live commands never stamp ack ahead of state update", func(t *testing.T) {
		t.Parallel()

		bus := NewPrivateEventsBus()
		defer bus.Stop()
		owner := userid.MustNew("user-1")
		const clientID = "tab-1:worker-meta"

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		const totalSeqs = 200
		var mu sync.Mutex
		deliveredSeqs := make(map[uint64]bool, totalSeqs)
		var violation string
		lastDelivered := make(chan struct{})
		var closedLast sync.Once

		done := subscribeReady(t, ctx, bus, owner.String(), PrivateSubscribeOptions{ClientID: clientID}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
			mu.Lock()
			defer mu.Unlock()
			if st := evt.GetStateUpdate().GetAgentState(); st != nil {
				var seq uint64
				if _, err := fmt.Sscanf(st.GetTitle(), "seq-%d", &seq); err == nil && seq > 0 {
					deliveredSeqs[seq] = true
				}
			}
			ack := evt.GetAckedClientSeq()
			if ack > 0 && !deliveredSeqs[ack] && violation == "" {
				violation = fmt.Sprintf("received acked_client_seq=%d on %T before its state update arrived", ack, evt.GetPayload())
			}
			if ack == totalSeqs && deliveredSeqs[totalSeqs] {
				closedLast.Do(func() { close(lastDelivered) })
			}
			return nil
		})

		var cmdWG sync.WaitGroup
		cmdWG.Go(func() {
			// Cap concurrent non-sheddable commands strictly below the 256-slot
			// command ring so CPU contention cannot trigger errPrivateEventOverflow.
			for range totalSeqs {
				bus.PublishAgentTurnEnd(owner, "agent-bg")
				runtime.Gosched()
			}
		})

		for seq := uint64(1); seq <= totalSeqs; seq++ {
			bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{
				AgentId: fmt.Sprintf("agent-%d", seq),
				Title:   fmt.Sprintf("seq-%d", seq),
			}, clientID, seq)
		}
		cmdWG.Wait()

		select {
		case <-lastDelivered:
		case err := <-done:
			t.Fatalf("subscriber exited before final acked state update: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for final acked state update")
		}
		cancel()
		<-done

		mu.Lock()
		defer mu.Unlock()
		assert.Empty(t, violation)
	})
}

func TestPrivateEventsBus_ClientAckLRUCap256(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("user-1")

	for i := 1; i <= 260; i++ {
		bus.PublishWorkerIdentity(owner, "W", "os:linux", leapmuxv1.WorkerColor_WORKER_COLOR_RED, fmt.Sprintf("client-%d", i), uint64(i))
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
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				close(registered)
				return PrivateSnapshotResult{}, nil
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
				func(ctx context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
					close(started)
					<-ctx.Done()
					return PrivateSnapshotResult{}, nil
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
			bus.PublishArtifactRevisionsChanged(owner, "", fmt.Sprintf("art-%d", i))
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

func TestPrivateEventsBus_ArtifactChangeWithoutATargetPublishesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		bus := NewPrivateEventsBus()
		owner := userid.MustNew("user-1")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var received []*leapmuxv1.ArtifactRevisionsChanged
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			_ = bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{},
				func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
					return PrivateSnapshotResult{}, nil
				},
				func(_ context.Context, event *leapmuxv1.WorkerPrivateEvent) error {
					if changed := event.GetCommand().GetArtifactRevisionsChanged(); changed != nil {
						received = append(received, changed)
					}
					return nil
				},
			)
		}()
		synctest.Wait()

		bus.PublishArtifactRevisionsChanged(owner, "")
		bus.PublishArtifactRevisionsChanged(owner, "", "", "")
		bus.PublishArtifactRevisionsChanged(owner, "group-1")
		bus.PublishArtifactRevisionsChanged(owner, "group-1", "a1", "", "a2", "a1")
		synctest.Wait()
		cancel()
		<-ended

		require.Len(t, received, 2)
		assert.Equal(t, "group-1", received[0].GetGroupId())
		assert.Empty(t, received[0].GetArtifactIds())
		assert.Equal(t, "group-1", received[1].GetGroupId())
		assert.Equal(t, []string{"a1", "a2"}, received[1].GetArtifactIds())
	})
}

func TestPrivateEventsBus_StopRacesSubscribeAndPublish(t *testing.T) {
	t.Parallel()

	const goroutines = 24
	bus := NewPrivateEventsBus()
	owner := userid.MustNew("user-1")
	ctx := t.Context()

	var wg sync.WaitGroup
	start := make(chan struct{})

	for range goroutines {
		wg.Go(func() {
			<-start
			_ = bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{}, nil, func(context.Context, *leapmuxv1.WorkerPrivateEvent) error { return nil })
		})
		wg.Go(func() {
			<-start
			bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "a1", Title: "T"}, "c1", 1)
		})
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
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				close(ready)
				return PrivateSnapshotResult{}, nil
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

	ctx2 := t.Context()
	ready2 := make(chan struct{})
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		_ = bus.SnapshotAndSubscribe(ctx2, alice, PrivateSubscribeOptions{},
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				close(ready2)
				return PrivateSnapshotResult{}, nil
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
		"side_chat_changed": {Update: &leapmuxv1.WorkerStateUpdate_SideChatChanged{
			SideChatChanged: &leapmuxv1.SideChatChanged{ChatId: "chat-1", WorkspaceId: "ws-1"},
		}},
		"review_changed": {Update: &leapmuxv1.WorkerStateUpdate_ReviewChanged{
			ReviewChanged: &leapmuxv1.ReviewChanged{RepoRoot: "/repo", Branch: "feat"},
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
		"usage_quota": {Update: &leapmuxv1.WorkerStateUpdate_UsageQuota{
			UsageQuota: &leapmuxv1.UsageQuotaStateLevel{},
		}},
		"usage_live_activity": {Update: &leapmuxv1.WorkerStateUpdate_UsageLiveActivity{
			UsageLiveActivity: &leapmuxv1.UsageLiveActivityLevel{},
		}},
		"account_store": {Update: &leapmuxv1.WorkerStateUpdate_AccountStore{
			AccountStore: &leapmuxv1.AccountStoreLevel{Position: 1},
		}},
		"automation": {Update: &leapmuxv1.WorkerStateUpdate_Automation{
			Automation: &leapmuxv1.Automation{AutomationId: "automation"},
		}},
		"automation_removed": {Update: &leapmuxv1.WorkerStateUpdate_AutomationRemoved{
			AutomationRemoved: &leapmuxv1.AutomationRemoved{AutomationId: "automation"},
		}},
		"automation_runs_changed": {Update: &leapmuxv1.WorkerStateUpdate_AutomationRunsChanged{
			AutomationRunsChanged: &leapmuxv1.AutomationRunsChanged{AutomationId: "automation"},
		}},
		"browser_profiles_changed": {Update: &leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged{
			BrowserProfilesChanged: &leapmuxv1.BrowserProfilesChanged{},
		}},
		"notification_channels_changed": {Update: &leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged{
			NotificationChannelsChanged: &leapmuxv1.NotificationChannelsChanged{},
		}},
		"agent_commands_revision": {Update: &leapmuxv1.WorkerStateUpdate_AgentCommandsRevision{
			AgentCommandsRevision: &leapmuxv1.AgentCommandsRevisionLevel{AgentId: "a1", Revision: 1},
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

	// Usage quota and live-activity updates share WORKER_STATE_DOMAIN_USAGE but
	// MUST use distinct entity keys so burn ticks never clobber quota snapshots.
	kUsageQuota, okQ := classifyWorkerStateUpdate(stateFixtures["usage_quota"])
	kUsageLive, okL := classifyWorkerStateUpdate(stateFixtures["usage_live_activity"])
	require.True(t, okQ)
	require.True(t, okL)
	assert.Equal(t, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE, kUsageQuota.domain)
	assert.Equal(t, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE, kUsageLive.domain)
	assert.NotEqual(t, kUsageQuota.entityKey, kUsageLive.entityKey)

	// The end of an Automation takes the place of its level, and the signal about its runs takes the place of neither.
	kAutomation, _ := classifyWorkerStateUpdate(stateFixtures["automation"])
	kAutomationRemoved, _ := classifyWorkerStateUpdate(stateFixtures["automation_removed"])
	kAutomationRuns, _ := classifyWorkerStateUpdate(stateFixtures["automation_runs_changed"])
	assert.Equal(t, kAutomation, kAutomationRemoved)
	assert.NotEqual(t, kAutomation, kAutomationRuns)
	assert.False(t, isRemovalOrOneShotStateUpdate(stateFixtures["automation"]))
	assert.True(t, isRemovalOrOneShotStateUpdate(stateFixtures["automation_removed"]))
	assert.True(t, isRemovalOrOneShotStateUpdate(stateFixtures["automation_runs_changed"]))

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
			ArtifactRevisionsChanged: &leapmuxv1.ArtifactRevisionsChanged{ArtifactIds: []string{"art-1"}},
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
		"automation_notice": {Command: &leapmuxv1.WorkerLiveCommand_AutomationNotice{
			AutomationNotice: &leapmuxv1.AutomationNotice{AutomationId: "automation"},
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

func TestPrivateEventsBus_DropsOutOfOrderOlderEntityVersion(t *testing.T) {
	t.Parallel()

	t.Run("live publish drops older explicit entityVer without bumping ack", func(t *testing.T) {
		t.Parallel()

		bus := NewPrivateEventsBus()
		defer bus.Stop()
		owner := userid.MustNew("user-1")
		const clientID = "tab-1:worker-meta"

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		got := make(chan *leapmuxv1.WorkerPrivateEvent, 8)
		done := subscribeReady(t, ctx, bus, owner.String(), PrivateSubscribeOptions{ClientID: clientID}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
			got <- evt
			return nil
		})

		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v10"},
			},
		}, 10, clientID, 1)
		// Stale out-of-order publishes with entityVer < 10 must be dropped immediately.
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v9-stale"},
			},
		}, 9, clientID, 2)
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v1-stale"},
			},
		}, 1, clientID, 3)

		assert.Equal(t, uint64(1), bus.ClientAck(owner, clientID), "dropped older entityVer must not advance clientAcks")

		first := <-got
		assert.Equal(t, "v10", first.GetStateUpdate().GetAgentState().GetTitle())
		assert.Equal(t, uint64(1), first.GetAckedClientSeq())

		// A newer explicit version advances cleanly.
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v11"},
			},
		}, 11, clientID, 4)

		second := <-got
		assert.Equal(t, "v11", second.GetStateUpdate().GetAgentState().GetTitle())
		assert.Equal(t, uint64(4), second.GetAckedClientSeq())

		cancel()
		<-done
	})

	t.Run("post-snapshot flush never regresses newer snapshot with older or equal entityVer", func(t *testing.T) {
		t.Parallel()

		bus := NewPrivateEventsBus()
		defer bus.Stop()
		owner := userid.MustNew("user-1")

		// Seed agent-1 and agent-2 at entityVer=10 before snapshot.
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v10"},
			},
		}, 10, "", 0)
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-2", Title: "a2-v10"},
			},
		}, 10, "", 0)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		snapshotStarted := make(chan struct{})
		releaseSnapshot := make(chan struct{})
		var mu sync.Mutex
		var received []*leapmuxv1.WorkerPrivateEvent
		done := make(chan error, 1)

		go func() {
			done <- bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{},
				func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
					vers := bus.SnapshotDomainVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
					close(snapshotStarted)
					<-releaseSnapshot
					return PrivateSnapshotResult{
						Updates: []*leapmuxv1.WorkerStateUpdate{
							{Update: &leapmuxv1.WorkerStateUpdate_AgentState{
								AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v10"},
							}},
							{Update: &leapmuxv1.WorkerStateUpdate_AgentState{
								AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-2", Title: "a2-v10"},
							}},
						},
						Versions: vers,
					}, nil
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					mu.Lock()
					received = append(received, evt)
					mu.Unlock()
					return nil
				})
		}()
		<-snapshotStarted

		// Stale (<10) and equal (==10) versions for agent-1 must not replay after snapshot.
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v5-stale"},
			},
		}, 5, "", 0)
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-1", Title: "v10-dup"},
			},
		}, 10, "", 0)
		// Newer (>10) version for agent-2 MUST flush after BootstrapComplete.
		bus.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{
				AgentState: &leapmuxv1.AgentStateLevel{AgentId: "agent-2", Title: "a2-v11"},
			},
		}, 11, "", 0)
		close(releaseSnapshot)

		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(received) >= 4
		}, 2*time.Second, 5*time.Millisecond)
		cancel()
		require.NoError(t, <-done)

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, received, 4)
		assert.Equal(t, "v10", received[0].GetStateUpdate().GetAgentState().GetTitle())
		assert.Equal(t, "a2-v10", received[1].GetStateUpdate().GetAgentState().GetTitle())
		require.NotNil(t, received[2].GetStateUpdate().GetBootstrapComplete())
		assert.Equal(t, "agent-2", received[3].GetStateUpdate().GetAgentState().GetAgentId())
		assert.Equal(t, "a2-v11", received[3].GetStateUpdate().GetAgentState().GetTitle())
	})
}

func TestWatchWorkerPrivateEvents_RejectsInvalidClientIDAndUnauthorizedDomains(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)

	for _, tc := range []struct {
		name     string
		clientID string
	}{
		{"exceeds 255 bytes", strings.Repeat("a", 256)},
		{"contains NUL byte", "tab-1\x00worker-meta"},
	} {
		t.Run("invalid client_id "+tc.name, func(t *testing.T) {
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, &leapmuxv1.WatchWorkerPrivateEventsRequest{
				ClientId: tc.clientID,
			}, w)
			assert.Empty(t, w.errors)
			frames := w.streamsSnapshot()
			require.Len(t, frames, 1)
			assert.True(t, frames[0].GetEnd())
			require.NotNil(t, frames[0].GetError())
			assert.Equal(t, codeInvalidArgument, frames[0].GetError().GetCode())
		})
	}

	for _, tc := range []struct {
		name   string
		scopes authscope.ScopeSet
		domain leapmuxv1.WorkerStateDomain
	}{
		{
			name:   "agents domain without agent:read",
			scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ),
			domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
		},
		{
			name:   "terminals domain without terminal:read",
			scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_READ),
			domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS,
		},
		{
			name:   "controls domain without agent:read",
			scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_TERMINAL_READ),
			domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS,
		},
	} {
		t.Run("upfront PermissionDenied "+tc.name, func(t *testing.T) {
			w := newTestWriter()
			dispatchScoped(d, tc.scopes, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, &leapmuxv1.WatchWorkerPrivateEventsRequest{
				Domains: []leapmuxv1.WorkerStateDomain{tc.domain},
			}, w)
			assert.Empty(t, w.errors)
			frames := w.streamsSnapshot()
			require.Len(t, frames, 1)
			assert.True(t, frames[0].GetEnd())
			require.NotNil(t, frames[0].GetError())
			assert.Equal(t, codePermissionDenied, frames[0].GetError().GetCode())
			assert.False(t, svc.PrivateEvents.HasSubscribers(svc.RegisteredBy()))
		})
	}
}

func TestCloseTab_RegularTerminalEmitsNonQuakeTerminalStateRemoved(t *testing.T) {
	t.Parallel()

	t.Run("stopTerminalTabForClose does not emit premature quake TerminalStateRemoved", func(t *testing.T) {
		t.Parallel()
		svc, d, w := setupTestService(t)
		dir := t.TempDir()
		terminalID := openTerminalViaRPC(t, svc, d, w, dir)

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var mu sync.Mutex
		var removals []*leapmuxv1.TerminalStateRemoved
		barrierSeen := make(chan struct{})
		subscribeReady(t, ctx, svc.PrivateEvents, svc.RegisteredBy().String(), PrivateSubscribeOptions{
			Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS: true,
			},
		}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
			if rem := evt.GetStateUpdate().GetTerminalRemoved(); rem != nil {
				mu.Lock()
				removals = append(removals, proto.CloneOf(rem))
				mu.Unlock()
			}
			if st := evt.GetStateUpdate().GetTerminalState(); st != nil && st.GetTerminalId() == "barrier-term" {
				select {
				case <-barrierSeen:
				default:
					close(barrierSeen)
				}
			}
			return nil
		})

		svc.stopTerminalTabForClose(svc.RegisteredBy().String(), terminalID, dir, true, worktreeCloseChoice{})

		// Publish a barrier on the same subscriber so we wait deterministically
		// for any event published by stopTerminalTabForClose to be delivered.
		svc.PrivateEvents.PublishTerminalState(svc.RegisteredBy(), &leapmuxv1.TerminalStateLevel{TerminalId: "barrier-term"}, "", 0)
		select {
		case <-barrierSeen:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for barrier event")
		}
		cancel()

		mu.Lock()
		defer mu.Unlock()
		for _, rem := range removals {
			assert.NotEqual(t, terminalID, rem.GetTerminalId(), "stopTerminalTabForClose must not emit TerminalStateRemoved (is_quake=%v) before SQLite retirement commits", rem.GetIsQuake())
		}
	})

	t.Run("CloseTab delivers non-quake TerminalStateRemoved to terminal:read-only subscriber", func(t *testing.T) {
		t.Parallel()
		svc, d, w := setupTestService(t)
		terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())

		watchWriter := newTestWriter()
		watchCtx, watchCancel := context.WithCancel(context.Background())
		defer watchCancel()
		reqPayload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
			Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS},
		})
		require.NoError(t, err)
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			dispatchTestRequest(d, watchCtx, channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
				leapmuxv1.Scope_SCOPE_WORKER_READ,
				leapmuxv1.Scope_SCOPE_TERMINAL_READ,
			)), &leapmuxv1.InnerRpcRequest{
				Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
				Payload: reqPayload,
			}, watchWriter)
		}()

		require.Eventually(t, func() bool {
			for _, f := range watchWriter.streamsSnapshot() {
				var evt leapmuxv1.WorkerPrivateEvent
				if err := proto.Unmarshal(f.GetPayload(), &evt); err == nil && evt.GetStateUpdate().GetBootstrapComplete() != nil {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "expected BootstrapComplete")

		closeWriter := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
			Tab: terminalTabIdent(terminalID),
		}, closeWriter)
		require.Empty(t, closeWriter.errors)

		var gotRemovals []*leapmuxv1.TerminalStateRemoved
		require.Eventually(t, func() bool {
			gotRemovals = nil
			for _, f := range watchWriter.streamsSnapshot() {
				var evt leapmuxv1.WorkerPrivateEvent
				if err := proto.Unmarshal(f.GetPayload(), &evt); err != nil {
					continue
				}
				if rem := evt.GetStateUpdate().GetTerminalRemoved(); rem != nil && rem.GetTerminalId() == terminalID {
					gotRemovals = append(gotRemovals, rem)
				}
			}
			return len(gotRemovals) > 0
		}, 2*time.Second, 5*time.Millisecond, "terminal:read-only subscriber must receive TerminalStateRemoved")

		watchCancel()
		<-watchDone

		for _, rem := range gotRemovals {
			assert.False(t, rem.GetIsQuake(), "regular terminal close must emit TerminalStateRemoved with is_quake=false")
		}
	})
}

func TestCloseEffects_SerializeWithEntityPublishLock(t *testing.T) {
	t.Parallel()

	t.Run("agent applyTabCloseEffects waits for AGENTS and CONTROLS entity publish locks", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		owner := svc.RegisteredBy()
		const agentID = "agent-close-lock-1"

		// Hold the AGENTS entity publish lock as an in-flight pre-close publish would.
		unlockAgent := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, agentID)
		closeDone := make(chan error, 1)
		go func() {
			closeDone <- svc.applyTabCloseEffects(
				context.Background(),
				newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, owner.String()),
				tabCloseRetirement{ClosedAgentIDs: []string{agentID}},
			)
		}()

		select {
		case err := <-closeDone:
			unlockAgent()
			t.Fatalf("applyTabCloseEffects finished without waiting for AGENTS LockEntityPublish (err=%v)", err)
		case <-time.After(30 * time.Millisecond):
		}

		// Subscribe and record order of delivery when the stale pre-close publish completes.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var mu sync.Mutex
		var agentEvents []string
		subscribeReady(t, ctx, svc.PrivateEvents, owner.String(), PrivateSubscribeOptions{
			Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS: true,
			},
		}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
			mu.Lock()
			defer mu.Unlock()
			if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID {
				agentEvents = append(agentEvents, "state")
			}
			if rem := evt.GetStateUpdate().GetAgentRemoved(); rem != nil && rem.GetAgentId() == agentID {
				agentEvents = append(agentEvents, "removed")
			}
			return nil
		})

		// Finish stale pre-close agent state publish, then release AGENTS lock.
		svc.PrivateEvents.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: agentID, Title: "stale"}, "", 0)
		unlockAgent()

		require.NoError(t, <-closeDone)

		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(agentEvents) > 0 && agentEvents[len(agentEvents)-1] == "removed"
		}, 2*time.Second, 5*time.Millisecond, "final state must be AgentStateRemoved")

		// Verify CONTROLS entity publish lock independently so two stripes are never held simultaneously.
		const agentCtrlID = "agent-close-ctrl-lock-1"
		unlockControls := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS, agentCtrlID)
		ctrlCloseDone := make(chan error, 1)
		go func() {
			ctrlCloseDone <- svc.applyTabCloseEffects(
				context.Background(),
				newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentCtrlID, owner.String()),
				tabCloseRetirement{ClosedAgentIDs: []string{agentCtrlID}},
			)
		}()

		select {
		case err := <-ctrlCloseDone:
			unlockControls()
			t.Fatalf("applyTabCloseEffects finished without waiting for CONTROLS LockEntityPublish (err=%v)", err)
		case <-time.After(30 * time.Millisecond):
		}

		var ctrlMu sync.Mutex
		var ctrlCounts []int
		subscribeReady(t, ctx, svc.PrivateEvents, owner.String(), PrivateSubscribeOptions{
			Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS: true,
			},
		}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
			if ctrl := evt.GetStateUpdate().GetAgentControls(); ctrl != nil && ctrl.GetAgentId() == agentCtrlID {
				ctrlMu.Lock()
				ctrlCounts = append(ctrlCounts, len(ctrl.GetRequests()))
				ctrlMu.Unlock()
			}
			return nil
		})

		svc.PrivateEvents.PublishAgentControls(owner, agentCtrlID, []*leapmuxv1.AgentControlRequest{{RequestId: "stale-req"}})
		unlockControls()

		require.NoError(t, <-ctrlCloseDone)

		require.Eventually(t, func() bool {
			ctrlMu.Lock()
			defer ctrlMu.Unlock()
			return len(ctrlCounts) > 0 && ctrlCounts[len(ctrlCounts)-1] == 0
		}, 2*time.Second, 5*time.Millisecond, "final state must be empty AgentControlsState")
	})

	t.Run("terminal applyTabCloseEffects waits for TERMINALS entity publish lock", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		owner := svc.RegisteredBy()
		const terminalID = "term-close-lock-1"

		unlockTerm := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, terminalID)
		closeDone := make(chan error, 1)
		go func() {
			closeDone <- svc.applyTabCloseEffects(
				context.Background(),
				newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_TERMINAL, terminalID, owner.String()),
				tabCloseRetirement{RetiredLiveRow: true},
			)
		}()

		select {
		case err := <-closeDone:
			unlockTerm()
			t.Fatalf("terminal applyTabCloseEffects finished without waiting for TERMINALS LockEntityPublish (err=%v)", err)
		case <-time.After(30 * time.Millisecond):
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var mu sync.Mutex
		var termEvents []string
		subscribeReady(t, ctx, svc.PrivateEvents, owner.String(), PrivateSubscribeOptions{
			Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS: true,
			},
		}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
			mu.Lock()
			defer mu.Unlock()
			if st := evt.GetStateUpdate().GetTerminalState(); st != nil && st.GetTerminalId() == terminalID {
				termEvents = append(termEvents, "state")
			}
			if rem := evt.GetStateUpdate().GetTerminalRemoved(); rem != nil && rem.GetTerminalId() == terminalID {
				termEvents = append(termEvents, fmt.Sprintf("removed:%v", rem.GetIsQuake()))
			}
			return nil
		})

		svc.PrivateEvents.PublishTerminalState(owner, &leapmuxv1.TerminalStateLevel{TerminalId: terminalID, Title: "stale"}, "", 0)
		unlockTerm()
		require.NoError(t, <-closeDone)

		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(termEvents) > 0 && termEvents[len(termEvents)-1] == "removed:false"
		}, 2*time.Second, 5*time.Millisecond, "final state must be non-quake TerminalStateRemoved")
	})

	t.Run("closeQuakeTerminal waits for TERMINALS entity publish lock", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		owner := svc.RegisteredBy()
		const quakeID = "quake-close-lock-1"

		unlockTerm := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, quakeID)
		closeDone := make(chan struct{})
		go func() {
			svc.closeQuakeTerminal(quakeID)
			close(closeDone)
		}()

		select {
		case <-closeDone:
			unlockTerm()
			t.Fatal("closeQuakeTerminal finished without waiting for TERMINALS LockEntityPublish")
		case <-time.After(30 * time.Millisecond):
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var mu sync.Mutex
		var termEvents []string
		subscribeReady(t, ctx, svc.PrivateEvents, owner.String(), PrivateSubscribeOptions{
			Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS: true,
			},
		}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
			mu.Lock()
			defer mu.Unlock()
			if st := evt.GetStateUpdate().GetTerminalState(); st != nil && st.GetTerminalId() == quakeID {
				termEvents = append(termEvents, "state")
			}
			if rem := evt.GetStateUpdate().GetTerminalRemoved(); rem != nil && rem.GetTerminalId() == quakeID {
				termEvents = append(termEvents, fmt.Sprintf("removed:%v", rem.GetIsQuake()))
			}
			return nil
		})

		svc.PrivateEvents.PublishTerminalState(owner, &leapmuxv1.TerminalStateLevel{TerminalId: quakeID, IsQuake: true, Title: "stale"}, "", 0)
		unlockTerm()
		<-closeDone

		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(termEvents) > 0 && termEvents[len(termEvents)-1] == "removed:true"
		}, 2*time.Second, 5*time.Millisecond, "final state must be quake TerminalStateRemoved")
	})
}

func TestPrivateEventsBus_SnapshotPreservesConcurrentClientAck(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("owner-ack-race")
	const clientID = "client-1"

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Publish happens AFTER SnapshotAndSubscribe captured snapshotAckedSeq=0
	// and BEFORE snapshotFn calls SnapshotDomainVersions, so snapVer == entry.entityVer.
	// Pruning that pending entry would drop acked_client_seq=7 permanently!
	beforeDomainSnap := make(chan struct{})
	releaseDomainSnap := make(chan struct{})
	var mu sync.Mutex
	var received []*leapmuxv1.WorkerPrivateEvent
	done := make(chan error, 1)

	go func() {
		done <- bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{ClientID: clientID},
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				close(beforeDomainSnap)
				<-releaseDomainSnap
				vers := bus.SnapshotDomainVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
				return PrivateSnapshotResult{
					Updates: []*leapmuxv1.WorkerStateUpdate{
						{Update: &leapmuxv1.WorkerStateUpdate_AgentState{
							AgentState: &leapmuxv1.AgentStateLevel{AgentId: "a-1", Title: "renamed"},
						}},
					},
					Versions: vers,
				}, nil
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				mu.Lock()
				received = append(received, evt)
				mu.Unlock()
				return nil
			})
	}()

	<-beforeDomainSnap
	bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "a-1", Title: "renamed"}, clientID, 7)
	close(releaseDomainSnap)

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, evt := range received {
			if evt.GetAckedClientSeq() >= 7 {
				return true
			}
		}
		return false
	}, 500*time.Millisecond, 10*time.Millisecond, "concurrent acked_client_seq advance must not be pruned by snapshot")
	cancel()
	require.NoError(t, <-done)
}

func TestPrivateEventsBus_EntityFilterAppliesToTabStatusAndReveal(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("owner-entity-filter")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var mu sync.Mutex
	var statusIDs []string
	var revealIDs []string
	subscribeReady(t, ctx, bus, owner.String(), PrivateSubscribeOptions{
		AgentIDs: map[string]bool{"agent-allowed": true},
	}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		mu.Lock()
		defer mu.Unlock()
		if st := evt.GetStateUpdate().GetTabStatusChanged(); st != nil {
			statusIDs = append(statusIDs, st.GetTabId())
		}
		if rev := evt.GetCommand().GetTabRevealCommand(); rev != nil {
			revealIDs = append(revealIDs, rev.GetTabId())
		}
		return nil
	})

	bus.PublishTabStatusChanged(owner, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-other", &leapmuxv1.TabStatus{Text: "hidden"})
	bus.PublishTabStatusChanged(owner, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-allowed", &leapmuxv1.TabStatus{Text: "visible"})
	bus.PublishTabRevealCommand(owner, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-other")
	bus.PublishTabRevealCommand(owner, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-allowed")

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(statusIDs) >= 1 && len(revealIDs) >= 1
	}, 2*time.Second, 5*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"agent-allowed"}, statusIDs, "TabStatusChanged must respect AgentIDs filter")
	assert.Equal(t, []string{"agent-allowed"}, revealIDs, "TabRevealCommand must respect AgentIDs filter")
}

func TestPrivateEventsBus_InputQueueRevisionRejectsStale(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("owner-iq-rev")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var mu sync.Mutex
	var revs []uint64
	subscribeReady(t, ctx, bus, owner.String(), PrivateSubscribeOptions{
		Domains: map[leapmuxv1.WorkerStateDomain]bool{
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS: true,
		},
	}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		if iq := evt.GetStateUpdate().GetAgentInputQueueRevision(); iq != nil {
			mu.Lock()
			revs = append(revs, iq.GetRevision())
			mu.Unlock()
		}
		return nil
	})

	bus.PublishAgentInputQueueRevision(owner, "agent-1", 5)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(revs) == 1
	}, 2*time.Second, 5*time.Millisecond)

	// Out-of-order stale revision 3 must be dropped; publish an agent-2 fence
	// so we confirm the pump drained before sending revision 6.
	bus.PublishAgentInputQueueRevision(owner, "agent-1", 3)
	bus.PublishAgentInputQueueRevision(owner, "agent-2", 1)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(revs) >= 2 && revs[len(revs)-1] == 1
	}, 2*time.Second, 5*time.Millisecond)

	bus.PublishAgentInputQueueRevision(owner, "agent-1", 6)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(revs) >= 3 && revs[len(revs)-1] == 6
	}, 2*time.Second, 5*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []uint64{5, 1, 6}, revs, "stale input queue revision must be ignored")
}

type failingFirstPayloadWriter struct {
	*testResponseWriter
	failOnce sync.Once
	failErr  error
}

func (w *failingFirstPayloadWriter) SendStream(ctx context.Context, msg *leapmuxv1.InnerStreamMessage) error {
	if len(msg.GetPayload()) > 0 {
		var triggered bool
		w.failOnce.Do(func() { triggered = true })
		if triggered {
			return w.failErr
		}
	}
	return w.testResponseWriter.SendStream(ctx, msg)
}

func TestWatchWorkerPrivateEvents_SnapshotErrorSkipsBootstrapComplete(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	// Force SQLite read errors during buildPrivateEventsSnapshot.
	require.NoError(t, svc.DB.Close())

	w := newTestWriter()
	payload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
		Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS},
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchTestRequest(d, ctx, channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
			Payload: payload,
		}, w)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		// Cancel if handler stayed open waiting for live events after swallowing DB error.
		cancel()
		<-done
		t.Fatal("WatchWorkerPrivateEvents stayed open after SQLite snapshot failure instead of failing the stream")
	}

	frames := w.streamsSnapshot()
	var sawError bool
	for _, f := range frames {
		if f.GetError() != nil {
			sawError = true
		}
		if len(f.GetPayload()) > 0 {
			var evt leapmuxv1.WorkerPrivateEvent
			require.NoError(t, proto.Unmarshal(f.GetPayload(), &evt))
			assert.Nil(t, evt.GetStateUpdate().GetBootstrapComplete(), "must not emit BootstrapComplete after snapshot failure")
		}
	}
	assert.True(t, sawError, "must emit a stream error when snapshot fails")
}

func TestWatchWorkerPrivateEvents_NonOverflowSendErrorEmitsStreamError(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	base := newTestWriter()
	w := &failingFirstPayloadWriter{
		testResponseWriter: base,
		failErr:            fmt.Errorf("frame rejected: oversized payload"),
	}
	payload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
		Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO},
	})
	require.NoError(t, err)
	dispatchTestRequest(d, t.Context(), channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
		Payload: payload,
	}, w)

	frames := base.streamsSnapshot()
	var sawError bool
	for _, f := range frames {
		if f.GetError() != nil {
			sawError = true
		}
	}
	assert.True(t, sawError, "non-overflow send error must emit a stream error frame instead of exiting silently")
}

type cancelOnBindWriter struct {
	*testResponseWriter
}

func (w *cancelOnBindWriter) BindStream(ctrl channel.StreamController) (func(), bool) {
	release, ok := w.testResponseWriter.BindStream(ctrl)
	if ok && ctrl != nil {
		// Cancel the stream-local context immediately while the parent context
		// stays active, simulating a client-initiated cancellation mid-snapshot.
		ctrl.OnCancel()
	}
	return release, ok
}

func TestWatchWorkerPrivateEvents_ClientCancelDoesNotEmitStreamError(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	base := newTestWriter()
	w := &cancelOnBindWriter{testResponseWriter: base}
	payload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
		Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS},
	})
	require.NoError(t, err)

	dispatchTestRequest(d, t.Context(), channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
		Payload: payload,
	}, w)

	for _, f := range base.streamsSnapshot() {
		assert.Nil(t, f.GetError(), "client-cancelled stream must not receive a spurious Unavailable error frame")
	}
}

func TestWatchWorkerPrivateEvents_AttentionSnapshotErrorSkipsBootstrapComplete(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	// Seed one open agent so SnapshotTabAttention queries tab_attention instead
	// of returning early on an empty ID list, then drop tab_attention.
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID:            "agent-att-err",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, err := svc.DB.ExecContext(t.Context(), `DROP TABLE tab_attention`)
	require.NoError(t, err)

	w := newTestWriter()
	payload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
		Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchTestRequest(d, ctx, channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
			Payload: payload,
		}, w)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		cancel()
		<-done
		t.Fatal("WatchWorkerPrivateEvents stayed open after tab_attention SQLite error instead of failing bootstrap")
	}

	var sawError bool
	for _, f := range w.streamsSnapshot() {
		if f.GetError() != nil {
			sawError = true
		}
		if len(f.GetPayload()) > 0 {
			var evt leapmuxv1.WorkerPrivateEvent
			require.NoError(t, proto.Unmarshal(f.GetPayload(), &evt))
			assert.Nil(t, evt.GetStateUpdate().GetBootstrapComplete(), "must not emit BootstrapComplete after attention read error")
		}
	}
	assert.True(t, sawError, "must emit a stream error when tab_attention snapshot fails")
}

func TestPrivateBatchSizeAndCompletion(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 128, 129, 2000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			bus := NewPrivateEventsBus()
			defer bus.Stop()
			owner := userid.MustNew("reader")
			ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
			defer cancel()
			batches, levels, barriers := 0, 0, 0
			err := bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{BatchSnapshot: true}, func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				var result PrivateSnapshotResult
				for i := range n {
					result.Updates = append(result.Updates, tabPayloadRegisteredUpdate(fmt.Sprint(i), filePayloadFor("/repo/x"), tabViewerDetails{}))
				}
				return result, nil
			}, func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if b := evt.GetStateBatch(); b != nil {
					assert.Equal(t, batches == 0, b.BaseCheckpointId != nil)
					assert.LessOrEqual(t, len(b.Updates), 128)
					assert.LessOrEqual(t, proto.Size(evt), 48<<10)
					batches++
					levels += len(b.Updates)
				} else {
					require.NotNil(t, evt.GetStateUpdate().GetBootstrapComplete())
					barriers++
					cancel()
				}
				return nil
			})
			require.NoError(t, err)
			assert.Equal(t, n, levels)
			assert.Equal(t, 1, barriers)
			assert.Equal(t, max(1, (n+127)/128), batches)
		})
	}
}

func TestPrivateBatchPriority(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"equal", "changed", "removed"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			bus := NewPrivateEventsBus()
			defer bus.Stop()
			owner := userid.MustNew("reader")
			ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
			defer cancel()
			agent := func(id, title string, provider leapmuxv1.AgentProvider) *leapmuxv1.WorkerStateUpdate {
				level := &leapmuxv1.AgentStateLevel{AgentId: id, Title: title, Provider: provider}
				if id != "other" {
					level.PermissionPresets = []*leapmuxv1.PermissionPreset{{Kind: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART}}
				}
				return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level}}
			}
			const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
			early := agent("active", "first", provider)
			opts := PrivateSubscribeOptions{BatchSnapshot: true, PriorityTabID: "active", ClientID: "c", ReadPriority: func(context.Context) *leapmuxv1.WorkerStateUpdate { return early }}
			var events []*leapmuxv1.WorkerPrivateEvent
			err := bus.SnapshotAndSubscribe(ctx, owner, opts, func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				require.Len(t, events, 1, "the bulk reader can only proceed after priority delivery")
				require.Equal(t, "first", events[0].GetStateBatch().Updates[0].GetAgentState().Title)
				rows := []*leapmuxv1.WorkerStateUpdate{agent("other", "other", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)}
				switch change {
				case "changed":
					rows = append(rows, agent("active", "next", provider))
				case "equal":
					rows = append(rows, early)
				}
				bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "active", Title: "live"}, "c", 5)
				bus.PublishAgentTurnEnd(owner, "active")
				return PrivateSnapshotResult{Updates: rows}, nil
			}, func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				events = append(events, evt)
				if evt.GetCommand() != nil {
					cancel()
				}
				return nil
			})
			require.NoError(t, err)
			require.Len(t, events, 5)
			assert.Len(t, early.GetAgentState().PermissionPresets, 1)
			for i := range 2 {
				b := events[i].GetStateBatch()
				require.Len(t, b.Catalogs, 1)
				assert.Len(t, b.Catalogs[0].Presets, 1-i)
				for _, u := range b.Updates {
					assert.Empty(t, u.GetAgentState().GetPermissionPresets())
				}
			}
			bulk := events[1].GetStateBatch().Updates
			switch change {
			case "equal":
				assert.Len(t, bulk, 1)
			case "changed":
				assert.Equal(t, "next", bulk[0].GetAgentState().GetTitle())
			case "removed":
				assert.Equal(t, "active", bulk[0].GetAgentRemoved().GetAgentId())
			}
			assert.NotNil(t, events[2].GetStateUpdate().GetBootstrapComplete())
			assert.Zero(t, events[2].AckedClientSeq)
			assert.Equal(t, "live", events[3].GetStateUpdate().GetAgentState().GetTitle())
			assert.Equal(t, uint64(5), events[3].AckedClientSeq)
			assert.NotNil(t, events[4].GetCommand().GetAgentTurnEnd())
		})
	}
}

func TestPrivateBatchBudget(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"large", "reject", "failed", "canceled", "split"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			bus := NewPrivateEventsBus()
			defer bus.Stop()
			ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
			defer cancel()
			budget := 65000
			var rows []*leapmuxv1.WorkerStateUpdate
			if mode == "split" {
				budget = 100
				rows = append(rows, &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: &leapmuxv1.AgentStateLevel{AgentId: "a", Title: strings.Repeat("t", 60), PermissionPresets: []*leapmuxv1.PermissionPreset{{Options: map[string]string{"x": strings.Repeat("y", 50)}}}}}})
			} else {
				if mode == "reject" {
					budget = 50000
				}
				for range 2 {
					rows = append(rows, workerIdentityStateUpdate(strings.Repeat("x", 60000), "", 0))
				}
			}
			batches, barriers := 0, 0
			err := bus.SnapshotAndSubscribe(ctx, userid.MustNew("reader"), PrivateSubscribeOptions{BatchSnapshot: true, MaxPayloadBudget: budget}, func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				return PrivateSnapshotResult{Updates: rows}, nil
			}, func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				assert.LessOrEqual(t, proto.Size(evt), budget)
				if b := evt.GetStateBatch(); b != nil {
					batches++
					assert.LessOrEqual(t, len(b.Updates), 1)
					if mode == "failed" && batches == 2 {
						return channel.ErrMessageRejected
					}
					if mode == "canceled" {
						cancel()
					}
				} else {
					barriers++
					cancel()
				}
				return nil
			})
			if mode == "reject" || mode == "failed" {
				require.ErrorIs(t, err, channel.ErrMessageRejected)
			} else {
				require.NoError(t, err)
			}
			if mode == "large" || mode == "split" {
				assert.Equal(t, 1, barriers)
				assert.GreaterOrEqual(t, batches, 2)
			} else {
				assert.Zero(t, barriers)
			}
		})
	}
}

func TestPrivateEventsBus_FlushReusedPayloadVersion(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("user-1")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bus.PublishTabPayloadRegistered(owner, "A", filePayloadFor("/repo/old"), tabViewerDetails{})
	var events []*leapmuxv1.WorkerPrivateEvent
	err := bus.SnapshotAndSubscribe(ctx, owner, PrivateSubscribeOptions{ClientID: "c"}, func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
		versions, rev := bus.captureDomainVersions(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
		bus.PublishTabPayloadRevoked(owner, "A", leapmuxv1.TabType_TAB_TYPE_FILE)
		// The read sees no A. The registration that follows reuses version one.
		bus.PublishTabPayloadRegistered(owner, "A", filePayloadFor("/repo/new"), tabViewerDetails{})
		bus.PublishWorkerIdentity(owner, "after", "", 0, "c", 1)
		return PrivateSnapshotResult{Versions: versions, payloadCaptureRev: rev}, nil
	}, func(_ context.Context, e *leapmuxv1.WorkerPrivateEvent) error {
		events = append(events, e)
		if e.GetStateUpdate().GetWorkerIdentity() != nil {
			cancel()
		}
		return nil
	})
	require.NoError(t, err)
	require.Len(t, events, 3)
	require.NotNil(t, events[0].GetStateUpdate().GetBootstrapComplete())
	assert.True(t, proto.Equal(filePayloadFor("/repo/new"), events[1].GetStateUpdate().GetTabPayloadRegistered().GetPayload()))
	assert.Zero(t, events[1].AckedClientSeq)
	assert.Equal(t, uint64(1), events[2].AckedClientSeq)
}

func TestPrivateBatchSplitsControls(t *testing.T) {
	t.Parallel()
	const budget = 65511
	var requests []*leapmuxv1.AgentControlRequest
	for i := range 4 {
		requests = append(requests, &leapmuxv1.AgentControlRequest{RequestId: fmt.Sprint(i), Payload: make([]byte, 32000)})
	}
	controls := &leapmuxv1.AgentControlsState{AgentId: "a", Requests: requests}
	var parts []*leapmuxv1.AgentControlsState
	sender := privateBatchSender{ctx: t.Context(), budget: budget, send: func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
		require.LessOrEqual(t, proto.Size(evt), budget)
		for _, u := range evt.GetStateBatch().GetUpdates() {
			parts = append(parts, u.GetAgentControls())
		}
		return nil
	}}
	sender.begin("")
	require.NoError(t, sender.add(&leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentControls{AgentControls: controls}}))
	require.NoError(t, sender.flush())
	require.Len(t, parts, 2)
	assert.Len(t, controls.Requests, 4)
	for i, p := range parts {
		assert.Equal(t, "a", p.AgentId)
		assert.Equal(t, requests[2*i:2*i+2], p.Requests)
		assert.Equal(t, i == 0, p.MoreRequests)
	}
}

func TestPrivateStateKey_ReviewChangedSeparatesWorkspaces(t *testing.T) {
	t.Parallel()
	k1, ok1 := classifyWorkerStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_ReviewChanged{
			ReviewChanged: &leapmuxv1.ReviewChanged{WorkspaceId: "ws-1"},
		},
	})
	k2, ok2 := classifyWorkerStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_ReviewChanged{
			ReviewChanged: &leapmuxv1.ReviewChanged{WorkspaceId: "ws-2"},
		},
	})
	require.True(t, ok1)
	require.True(t, ok2)
	assert.Equal(t, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS, k1.domain)
	assert.NotEqual(t, k1, k2, "distinct workspace-scoped ReviewChanged events must not coalesce")
}

func TestPublishAgentCommandsRevision(t *testing.T) {
	t.Parallel()

	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("user-1")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	gotAll := make(chan *leapmuxv1.AgentCommandsRevisionLevel, 8)
	gotFiltered := make(chan *leapmuxv1.AgentCommandsRevisionLevel, 8)

	subscribeReady(t, ctx, bus, owner.String(), PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		if rev := evt.GetStateUpdate().GetAgentCommandsRevision(); rev != nil {
			gotAll <- rev
		}
		return nil
	})
	subscribeReady(t, ctx, bus, owner.String(), PrivateSubscribeOptions{
		AgentIDs: map[string]bool{"agent-1": true},
	}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		if rev := evt.GetStateUpdate().GetAgentCommandsRevision(); rev != nil {
			gotFiltered <- rev
		}
		return nil
	})

	// Agent-scoped pulse reaches matching subscriber and unfiltered subscriber.
	bus.PublishAgentCommandsRevision(owner, "agent-1", 3)
	// Stale revision for agent-1 is ignored.
	bus.PublishAgentCommandsRevision(owner, "agent-1", 2)
	// Other agent pulse reaches unfiltered subscriber only.
	bus.PublishAgentCommandsRevision(owner, "agent-2", 1)
	// Worker-wide pulse (empty agentID) reaches every subscriber including filtered ones.
	bus.PublishAgentCommandsRevision(owner, "", 5)

	receive := func(ch <-chan *leapmuxv1.AgentCommandsRevisionLevel) *leapmuxv1.AgentCommandsRevisionLevel {
		t.Helper()
		select {
		case item := <-ch:
			return item
		case <-ctx.Done():
			t.Fatal("timed out waiting for AgentCommandsRevisionLevel")
			return nil
		}
	}

	first := receive(gotFiltered)
	assert.Equal(t, "agent-1", first.GetAgentId())
	assert.Equal(t, uint64(3), first.GetRevision())

	second := receive(gotFiltered)
	assert.Equal(t, "", second.GetAgentId())
	assert.Equal(t, uint64(5), second.GetRevision())

	var seenAll []string
	for range 3 {
		item := receive(gotAll)
		seenAll = append(seenAll, fmt.Sprintf("%s:%d", item.GetAgentId(), item.GetRevision()))
	}
	assert.Equal(t, []string{"agent-1:3", "agent-2:1", ":5"}, seenAll)
}
