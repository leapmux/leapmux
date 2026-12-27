package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

func TestGitRepoCache_DedupesDebouncesAndPublishesOnlyOnChange(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	var mu sync.Mutex
	var batchCalls [][]string
	var published []*leapmuxv1.GitRepoStateLevel
	branch := "main"
	dirty := false
	flushed := make(chan struct{}, 4)

	cache := newGitRepoCache(clk, 200*time.Millisecond,
		func(_ context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
			mu.Lock()
			copied := append([]string(nil), dirs...)
			batchCalls = append(batchCalls, copied)
			curBranch := branch
			curDirty := dirty
			mu.Unlock()

			out := make([]*leapmuxv1.GitRepoStatus, len(dirs))
			for i, d := range dirs {
				if d == "/not-a-repo" {
					out[i] = nil
					continue
				}
				out[i] = &leapmuxv1.GitRepoStatus{
					Toplevel: "/repo",
					Branch:   curBranch,
					Modified: curDirty,
				}
			}
			flushed <- struct{}{}
			return out
		},
		func(toplevel string, status *leapmuxv1.GitRepoStatus) {
			mu.Lock()
			published = append(published, &leapmuxv1.GitRepoStateLevel{
				Toplevel: toplevel,
				Status:   status,
			})
			mu.Unlock()
		},
	)
	defer cache.Stop()

	// Empty directory is skipped; duplicate dirs coalesce before the debounce fires.
	cache.TriggerRefresh("")
	cache.TriggerRefresh("   ")
	cache.TriggerRefresh("/repo/pkg/a")
	cache.TriggerRefresh("/repo/pkg/a")
	cache.TriggerDirs([]string{"/repo/pkg/b", "/not-a-repo"})

	// Snapshot before debounce returns empty purely from memory (zero git calls).
	assert.Empty(t, cache.Snapshot())
	mu.Lock()
	assert.Empty(t, batchCalls)
	mu.Unlock()

	clk.Advance(200 * time.Millisecond).MustWait(t.Context())
	<-flushed

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(published) == 1
	}, 2*time.Second, 5*time.Millisecond)

	mu.Lock()
	require.Len(t, batchCalls, 1)
	assert.Equal(t, []string{"/not-a-repo", "/repo/pkg/a", "/repo/pkg/b"}, batchCalls[0])
	require.Len(t, published, 1, "two subdirs of /repo must publish only one GitRepoStateLevel")
	assert.Equal(t, "/repo", published[0].GetToplevel())
	assert.Equal(t, "main", published[0].GetStatus().GetBranch())
	mu.Unlock()

	assert.Equal(t, "/repo", cache.ToplevelForDir("/repo/pkg/a"))
	assert.Equal(t, "/repo", cache.ToplevelForDir("/repo/pkg/b"))
	assert.Empty(t, cache.ToplevelForDir("/not-a-repo"))

	snap := cache.Snapshot()
	require.Len(t, snap, 1)
	assert.Equal(t, "main", snap[0].GetStatus().GetBranch())

	// Re-triggering with identical status emits no duplicate publish.
	cache.TriggerRefresh("/repo/pkg/a")
	clk.Advance(200 * time.Millisecond).MustWait(t.Context())
	<-flushed
	mu.Lock()
	assert.Len(t, batchCalls, 2)
	assert.Len(t, published, 1, "unchanged status must not republish")
	dirty = true
	branch = "feat/sync"
	mu.Unlock()

	// Changing branch/dirty emits a new publish.
	cache.TriggerRefresh("/repo/pkg/a")
	clk.Advance(200 * time.Millisecond).MustWait(t.Context())
	<-flushed
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(published) == 2
	}, 2*time.Second, 5*time.Millisecond)
	mu.Lock()
	assert.Equal(t, "feat/sync", published[1].GetStatus().GetBranch())
	assert.True(t, published[1].GetStatus().GetModified())
	mu.Unlock()
}

func TestGitRepoCache_StopCancelsInFlightProbe(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	started := make(chan struct{})
	var canceled atomic.Bool

	cache := newGitRepoCache(clk, 50*time.Millisecond,
		func(ctx context.Context, _ []string) []*leapmuxv1.GitRepoStatus {
			close(started)
			<-ctx.Done()
			canceled.Store(true)
			return nil
		},
		nil,
	)

	cache.TriggerRefresh("/repo")
	clk.Advance(50 * time.Millisecond)
	<-started

	cache.Stop()
	assert.True(t, canceled.Load(), "Stop must cancel in-flight git probes and wait for completion")
}

func TestGitRepoCache_ZeroSubscribeShelloutsAndDebounce(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	svc, d, _ := setupTestService(t)
	svc.GitRepos.Stop()
	svc.GitRepos = newGitRepoCache(clk, gitRepoCacheDebounce,
		func(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
			return svc.batchGitStatusFn(ctx, dirs)
		},
		func(toplevel string, status *leapmuxv1.GitRepoStatus) {
			if owner := svc.RegisteredBy(); !owner.IsZero() {
				svc.PrivateEvents.PublishGitRepoState(owner, toplevel, status)
			}
		},
	)
	defer svc.GitRepos.Stop()

	ctx := context.Background()
	dirs := []string{"/repo/pkg/a", "/repo/pkg/b", "/repo/pkg/c"}
	for i, dir := range dirs[:2] {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID:                 "agent-git-" + string(rune('1'+i)),
			WorkingDir:         dir,
			Title:              "Agent",
			TitleAutoGenerated: 1,
			Options:            "{}",
			AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
	}
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-git-1",
		WorkingDir: dirs[2],
		Title:      "Shell",
		Cols:       80,
		Rows:       24,
		Screen:     []byte{},
	}))

	var (
		mu         sync.Mutex
		branch     = "main"
		dirty      = false
		batchCalls atomic.Int32
		probed     = make(chan struct{}, 8)
	)
	svc.batchGitStatusFn = func(_ context.Context, gotDirs []string) []*leapmuxv1.GitRepoStatus {
		batchCalls.Add(1)
		mu.Lock()
		curBranch := branch
		curDirty := dirty
		mu.Unlock()
		out := make([]*leapmuxv1.GitRepoStatus, len(gotDirs))
		for i := range gotDirs {
			out[i] = &leapmuxv1.GitRepoStatus{
				Toplevel: "/repo",
				Branch:   curBranch,
				Modified: curDirty,
			}
		}
		probed <- struct{}{}
		return out
	}

	const numSubscribers = 5
	subCtx, cancelSubs := context.WithCancel(ctx)
	defer cancelSubs()

	type subState struct {
		booted chan struct{}
		done   chan struct{}
		mu     sync.Mutex
		levels []*leapmuxv1.GitRepoStateLevel
	}
	subs := make([]*subState, numSubscribers)
	reqBytes, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
		Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS},
	})
	require.NoError(t, err)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())

	for i := range numSubscribers {
		st := &subState{
			booted: make(chan struct{}),
			done:   make(chan struct{}),
		}
		subs[i] = st
		var bootOnce sync.Once
		writer := &syncBroadcastInspectWriter{
			testResponseWriter: newTestWriter(),
			onStream: func(frame *leapmuxv1.InnerStreamMessage) {
				if frame.GetEnd() {
					return
				}
				var evt leapmuxv1.WorkerPrivateEvent
				if proto.Unmarshal(frame.GetPayload(), &evt) != nil {
					return
				}
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					bootOnce.Do(func() { close(st.booted) })
					return
				}
				if gr := evt.GetStateUpdate().GetGitRepo(); gr != nil {
					st.mu.Lock()
					st.levels = append(st.levels, gr)
					st.mu.Unlock()
				}
			},
		}
		go func() {
			defer close(st.done)
			d.DispatchWith(subCtx, caller, &leapmuxv1.InnerRpcRequest{
				Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
				Payload: reqBytes,
			}, writer)
		}()
	}

	for i, st := range subs {
		select {
		case <-st.booted:
		case <-time.After(5 * time.Second):
			t.Fatalf("subscriber %d never completed bootstrap", i)
		}
	}

	assert.Zero(t, batchCalls.Load(), "WatchWorkerPrivateEvents subscribe must make zero batchGitStatusFn shell-outs")

	// Trigger 10 rapid refreshes across the 3 tabs in the same repo.
	for i := range 10 {
		svc.GitRepos.TriggerRefresh(dirs[i%len(dirs)])
	}
	assert.Zero(t, batchCalls.Load(), "refreshes must wait for debounce window")

	clk.Advance(gitRepoCacheDebounce).MustWait(t.Context())
	select {
	case <-probed:
	case <-time.After(5 * time.Second):
		t.Fatal("debounced git probe never ran")
	}

	assert.Equal(t, int32(1), batchCalls.Load(), "10 rapid triggers must coalesce into 1 batchGitStatusFn probe")
	for i, st := range subs {
		require.Eventuallyf(t, func() bool {
			st.mu.Lock()
			defer st.mu.Unlock()
			return len(st.levels) == 1
		}, 2*time.Second, 5*time.Millisecond, "subscriber %d did not receive initial GitRepoStateLevel", i)
		st.mu.Lock()
		assert.Equal(t, "/repo", st.levels[0].GetToplevel())
		assert.Equal(t, "main", st.levels[0].GetStatus().GetBranch())
		assert.False(t, st.levels[0].GetStatus().GetModified())
		st.mu.Unlock()
	}

	// Unchanged status must probe once more and push zero duplicate GitRepoStateLevel updates.
	svc.GitRepos.TriggerRefresh(dirs[0])
	clk.Advance(gitRepoCacheDebounce).MustWait(t.Context())
	select {
	case <-probed:
	case <-time.After(5 * time.Second):
		t.Fatal("second git probe never ran")
	}
	assert.Equal(t, int32(2), batchCalls.Load())

	// Now mutate status and trigger again: every subscriber must receive exactly one new frame.
	mu.Lock()
	branch = "feat/sync"
	dirty = true
	mu.Unlock()
	svc.GitRepos.TriggerRefresh(dirs[1])
	clk.Advance(gitRepoCacheDebounce).MustWait(t.Context())
	select {
	case <-probed:
	case <-time.After(5 * time.Second):
		t.Fatal("third git probe never ran")
	}
	assert.Equal(t, int32(3), batchCalls.Load())

	for i, st := range subs {
		require.Eventuallyf(t, func() bool {
			st.mu.Lock()
			defer st.mu.Unlock()
			return len(st.levels) == 2
		}, 2*time.Second, 5*time.Millisecond, "subscriber %d did not receive changed GitRepoStateLevel", i)
		st.mu.Lock()
		assert.Len(t, st.levels, 2, "unchanged probe must not emit a duplicate GitRepoStateLevel")
		assert.Equal(t, "feat/sync", st.levels[1].GetStatus().GetBranch())
		assert.True(t, st.levels[1].GetStatus().GetModified())
		st.mu.Unlock()
	}

	cancelSubs()
	for _, st := range subs {
		<-st.done
	}
}

func TestGitRepoCache_SerializesOverlappingFlushes(t *testing.T) {
	t.Parallel()

	ctx := testutil.DeadlineContext(t)
	clk := testutil.NewQuartzMock(t)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondStarted := make(chan struct{}, 1)
	var calls atomic.Int32

	cache := newGitRepoCache(clk, 50*time.Millisecond,
		func(_ context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
			n := calls.Add(1)
			if n == 1 {
				close(firstStarted)
				<-releaseFirst
				return []*leapmuxv1.GitRepoStatus{{Toplevel: "/repo", Branch: "stale-branch"}}
			}
			select {
			case secondStarted <- struct{}{}:
			default:
			}
			return []*leapmuxv1.GitRepoStatus{{Toplevel: "/repo", Branch: "fresh-branch"}}
		},
		nil,
	)
	defer cache.Stop()

	cache.TriggerRefresh("/repo")
	clk.Advance(50 * time.Millisecond)
	<-firstStarted

	// Trigger a second refresh while the first batchFn is still in flight.
	cache.TriggerRefresh("/repo")
	clk.Advance(50 * time.Millisecond)

	select {
	case <-secondStarted:
		close(releaseFirst)
		t.Fatal("overlapping runFlush started while first batchFn was still in flight")
	case <-time.After(30 * time.Millisecond):
	}

	// Trap the follow-up debounce timer armed in runFlush's defer so clk.Advance
	// never races ahead of it after the first flush updates the snapshot.
	followUp := clk.Trap().AfterFunc("git-repo-cache", "debounce")
	defer followUp.Close()
	close(releaseFirst)

	// Once the first flush completes and arms the follow-up debounce timer,
	// advancing the clock runs the follow-up flush.
	followUp.MustWait(ctx).MustRelease(ctx)
	followUp.Close()
	snap := cache.Snapshot()
	require.Len(t, snap, 1)
	assert.Equal(t, "stale-branch", snap[0].GetStatus().GetBranch())

	clk.Advance(50 * time.Millisecond).MustWait(ctx)
	select {
	case <-secondStarted:
	case <-ctx.Done():
		require.FailNow(t, "follow-up flush never started")
	}
	require.Eventually(t, func() bool {
		snap := cache.Snapshot()
		return len(snap) == 1 && snap[0].GetStatus().GetBranch() == "fresh-branch"
	}, 2*time.Second, 5*time.Millisecond)
}

func TestGitRepoCache_EvictsOrphanedRepoOnDeletedWorktree(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	var exists atomic.Bool
	exists.Store(true)

	cache := newGitRepoCache(clk, 50*time.Millisecond,
		func(_ context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
			out := make([]*leapmuxv1.GitRepoStatus, len(dirs))
			for i := range dirs {
				if exists.Load() {
					out[i] = &leapmuxv1.GitRepoStatus{Toplevel: "/wt-1", Branch: "feat"}
				}
			}
			return out
		},
		nil,
	)
	defer cache.Stop()

	cache.TriggerRefresh("/wt-1")
	clk.Advance(50 * time.Millisecond).MustWait(t.Context())
	require.Len(t, cache.Snapshot(), 1)

	exists.Store(false)
	cache.TriggerRefresh("/wt-1")
	clk.Advance(50 * time.Millisecond).MustWait(t.Context())
	assert.Empty(t, cache.Snapshot(), "deleting the last dir mapped to /wt-1 must evict /wt-1 from repos")
	assert.False(t, cache.NeedsProbe("/wt-1"), "probed non-git dir must be negatively cached")
}

func TestGitRepoCache_RepublishesColdAgentWhenToplevelResolves(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	svc, _, _ := setupTestService(t)
	svc.GitRepos.Stop()
	svc.GitRepos = newGitRepoCache(clk, gitRepoCacheDebounce,
		func(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
			return svc.batchGitStatusFn(ctx, dirs)
		},
		func(toplevel string, status *leapmuxv1.GitRepoStatus) {
			if owner := svc.RegisteredBy(); !owner.IsZero() {
				svc.PrivateEvents.PublishGitRepoState(owner, toplevel, status)
			}
		},
	)
	svc.GitRepos.SetOnDirsResolved(svc.republishTabsForGitDirs)
	defer svc.GitRepos.Stop()

	ctx := context.Background()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:                 "agent-cold-git",
		WorkingDir:         "/cold-repo/sub",
		Title:              "Cold Agent",
		TitleAutoGenerated: 1,
		Options:            "{}",
		AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	svc.batchGitStatusFn = func(_ context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
		out := make([]*leapmuxv1.GitRepoStatus, len(dirs))
		for i := range dirs {
			out[i] = &leapmuxv1.GitRepoStatus{Toplevel: "/cold-repo", Branch: "main"}
		}
		return out
	}

	subCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var toplevels []string
	subscribeReady(t, subCtx, svc.PrivateEvents, svc.RegisteredBy().String(), PrivateSubscribeOptions{
		Domains: map[leapmuxv1.WorkerStateDomain]bool{
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS: true,
		},
	}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		if a := evt.GetStateUpdate().GetAgentState(); a != nil && a.GetAgentId() == "agent-cold-git" {
			mu.Lock()
			toplevels = append(toplevels, a.GetGitToplevel())
			mu.Unlock()
		}
		return nil
	})

	// Initial publish on cold cache emits "" and schedules an async probe.
	svc.publishAgentState(ctx, "agent-cold-git", "", 0)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(toplevels) >= 1 && toplevels[0] == ""
	}, 2*time.Second, 5*time.Millisecond)

	// Debounced probe resolves /cold-repo/sub -> /cold-repo and republishes the agent.
	clk.Advance(gitRepoCacheDebounce).MustWait(t.Context())
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(toplevels) >= 2 && toplevels[len(toplevels)-1] == "/cold-repo"
	}, 2*time.Second, 5*time.Millisecond, "resolving a cold dir must republish affected agents with GitToplevel")
}

// A new tab states its directory before the Worker creates the worktree there. A probe that runs
// between the two finds no repository, and the creation must correct that answer.
func TestExecuteGitModeProbesANewWorktreeAgain(t *testing.T) {
	t.Parallel()

	clk := quartz.NewMock(t)
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.GitRepos.Stop()
	svc.GitRepos = newGitRepoCache(clk, gitRepoCacheDebounce, gitutil.BatchGetGitStatus, nil)
	defer svc.GitRepos.Stop()

	plan, err := svc.validateGitMode(t.Context(), initRepo(t), createWorktreeSetup("probed-early", ""))
	require.NoError(t, err)
	svc.GitRepos.TriggerColdDir(plan.WorktreePath)
	clk.Advance(gitRepoCacheDebounce).MustWait(t.Context())
	require.False(t, svc.GitRepos.NeedsProbe(plan.WorktreePath), "the early probe must cache its answer")
	require.Empty(t, svc.GitRepos.ToplevelForDir(plan.WorktreePath))

	result, err := svc.executeGitMode(t.Context(), plan)
	require.NoError(t, err)
	clk.Advance(gitRepoCacheDebounce).MustWait(t.Context())

	assert.NotEmpty(t, svc.GitRepos.ToplevelForDir(result.WorkingDir))
	repos := svc.GitRepos.Snapshot()
	require.Len(t, repos, 1)
	assert.Equal(t, "probed-early", repos[0].GetStatus().GetBranch())
}
