package service

import (
	"context"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func TestPrivateCheckpointResume(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	seedAgent(t, svc, "agent")
	caller := channel.NewCaller(userid.MustNew("user-1"), mustScopes("worker:read agent:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	req := &leapmuxv1.WatchWorkerPrivateEventsRequest{BatchSnapshot: true, ClientId: "page"}
	events := privateBootstrapFrames(t, dispatcher, caller, req)
	boot := events[len(events)-1].GetStateUpdate().GetBootstrapComplete()
	require.NotEmpty(t, boot.CheckpointId)
	req.WorkerBootId, req.CheckpointId = boot.WorkerBootId, boot.CheckpointId
	events = privateBootstrapFrames(t, dispatcher, caller, req)
	require.Equal(t, boot.CheckpointId, events[0].GetStateBatch().GetBaseCheckpointId())
	for _, e := range events {
		for _, u := range e.GetStateBatch().GetUpdates() {
			require.Nil(t, u.GetAgentState())
		}
	}
}

func TestPrivateCheckpointScope(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	seedAgent(t, svc, "agent")
	owner := channel.NewCaller(userid.MustNew("user-1"), mustScopes("worker:read agent:read file:read"))
	owner.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	req := &leapmuxv1.WatchWorkerPrivateEventsRequest{BatchSnapshot: true, ClientId: "page"}
	initial := privateBootstrapFrames(t, dispatcher, owner, req)
	boot := initial[len(initial)-1].GetStateUpdate().GetBootstrapComplete()
	require.NotEmpty(t, boot.CheckpointId)
	req.CheckpointId, req.WorkerBootId = boot.CheckpointId, boot.WorkerBootId
	for _, change := range []string{"client", "boot", "origin", "grant", "domain", "entity", "other Hub client"} {
		c := owner
		r := proto.CloneOf(req)
		switch change {
		case "client":
			r.ClientId = "another"
		case "boot":
			r.WorkerBootId = "unknown"
		case "origin":
			c.Origin = channel.CallerOriginLocalIPC
		case "grant":
			c.Scopes = mustScopes("worker:read file:read")
		case "domain":
			r.Domains = []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO}
		case "entity":
			r.AgentIds = []string{"other"}
		case "other Hub client":
			r.ClientId = ""
		}
		frames := privateBootstrapFrames(t, dispatcher, c, r)
		require.Empty(t, frames[0].GetStateBatch().GetBaseCheckpointId(), change)
		found := false
		for _, frame := range frames {
			for _, u := range frame.GetStateBatch().GetUpdates() {
				if u.GetAgentState() != nil {
					found = true
				}
			}
		}
		require.Equal(t, change != "grant" && change != "domain" && change != "entity", found, change)
	}
	require.Equal(t, req.CheckpointId, privateBootstrapFrames(t, dispatcher, owner, req)[0].GetStateBatch().GetBaseCheckpointId())
	require.Empty(t, privateBootstrapFrames(t, dispatcher, owner, req)[0].GetStateBatch().GetBaseCheckpointId())
}

func TestPrivateCheckpointOwner(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	read := func(user, checkpoint, wantBase string, wantTabs ...string) string {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		owner := userid.MustNew(user)
		caller := channel.NewCaller(owner, mustScopes("worker:read file:read"))
		caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
		opts := PrivateSubscribeOptions{BatchSnapshot: true, ClientID: "page", caller: caller, WorkerBootID: bus.BootID(), CheckpointID: checkpoint}
		var next string
		var tabs []string
		err := bus.SnapshotAndSubscribe(ctx, owner, opts, func(_ context.Context, account userid.UserID) (PrivateSnapshotResult, error) {
			return PrivateSnapshotResult{Updates: []*leapmuxv1.WorkerStateUpdate{
				tabPayloadRegisteredUpdate(account.String(), filePayloadFor("/repo/a"), tabViewerDetails{}),
			}}, nil
		}, func(_ context.Context, event *leapmuxv1.WorkerPrivateEvent) error {
			if batch := event.GetStateBatch(); batch != nil {
				require.Equal(t, new(wantBase), batch.BaseCheckpointId)
				for _, update := range batch.Updates {
					tabs = append(tabs, update.GetTabPayloadRegistered().GetTabId())
				}
			}
			if end := event.GetStateUpdate().GetBootstrapComplete(); end != nil {
				next = end.CheckpointId
				cancel()
			}
			return nil
		})
		require.NoError(t, err)
		require.NotEmpty(t, next)
		require.Equal(t, wantTabs, tabs)
		return next
	}
	token := read("first", "", "", "first")
	read("second", token, "", "second")
	read("first", token, token)
}

func TestPrivateCheckpointLiveChanges(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("user-1")
	caller := channel.NewCaller(owner, mustScopes("worker:read agent:read file:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	opts := PrivateSubscribeOptions{BatchSnapshot: true, ClientID: "page", caller: caller}
	initial := &leapmuxv1.AgentStateLevel{AgentId: "a", Title: "original"}
	updates := []*leapmuxv1.WorkerStateUpdate{
		{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: initial}},
		tabPayloadRegisteredUpdate("deleted", filePayloadFor("/repo/deleted"), tabViewerDetails{}),
		tabStatusChangedUpdate(leapmuxv1.TabType_TAB_TYPE_AGENT, "a", &leapmuxv1.TabStatus{Text: "busy"}),
	}
	run := func(first bool) []*leapmuxv1.WorkerStateUpdate {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var got []*leapmuxv1.WorkerStateUpdate
		err := bus.SnapshotAndSubscribe(ctx, owner, opts, func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
			return PrivateSnapshotResult{Updates: updates}, nil
		}, func(_ context.Context, event *leapmuxv1.WorkerPrivateEvent) error {
			if b := event.GetStateBatch(); b != nil {
				require.Equal(t, opts.CheckpointID, b.GetBaseCheckpointId())
				got = append(got, b.Updates...)
			}
			u := event.GetStateUpdate()
			switch {
			case u.GetBootstrapComplete() != nil:
				opts.CheckpointID = u.GetBootstrapComplete().CheckpointId
				opts.WorkerBootID = bus.BootID()
				if first {
					require.Nil(t, bus.checkpoints.claim(owner, bus.BootID(), opts))
					bus.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "a", Title: "changed"}, "", 0)
				} else {
					cancel()
				}
			case u.GetAgentState() != nil:
				bus.PublishTabPayloadRegistered(owner, "live", filePayloadFor("/repo/live"), tabViewerDetails{})
			case u.GetTabPayloadRegistered() != nil:
				cancel()
			}
			return nil
		})
		require.NoError(t, err)
		return got
	}
	require.Len(t, run(true), 3)
	updates = updates[:1]
	got := run(false)
	require.Len(t, got, 4)
	require.True(t, proto.Equal(initial, got[0].GetAgentState()))
	var removed []string
	for _, u := range got[1:] {
		if status := u.GetTabStatusChanged(); status != nil {
			require.Nil(t, status.Status)
			removed = append(removed, status.TabId)
		} else {
			removed = append(removed, u.GetTabPayloadRevoked().GetTabId())
		}
	}
	require.ElementsMatch(t, []string{"deleted", "live", "a"}, removed)
	require.Empty(t, run(false))
}

func TestPrivateCheckpointRetention(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	clock := quartz.NewMock(t)
	cache := &bus.checkpoints
	cache.clock = clock
	owner := userid.MustNew("user-1")
	caller := channel.NewCaller(owner, mustScopes("agent:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	opts := PrivateSubscribeOptions{BatchSnapshot: true, ClientID: "c", caller: caller, WorkerBootID: bus.BootID()}
	add := func(size int) string {
		return cache.admit(&privateCheckpoint{id: id.Generate(), owner: owner, client: "c", origin: caller.Origin, grants: caller.Scopes, size: size})
	}
	opts.CheckpointID = add(1)
	other := userid.MustNew("other")
	wrong := opts
	wrong.caller.UserID = other
	require.Nil(t, cache.claim(other, bus.BootID(), wrong))
	require.NotNil(t, cache.claim(owner, bus.BootID(), opts))
	opts.CheckpointID = add(1)
	clock.Advance(time.Second).MustWait(t.Context())
	add(privateCheckpointBytes)
	clock.Advance(time.Second).MustWait(t.Context())
	require.Nil(t, cache.claim(owner, bus.BootID(), opts))
	opts.CheckpointID = add(1)
	cache.entries[opts.CheckpointID].active = true
	clock.Advance(privateCheckpointIdle).MustWait(t.Context())
	cache.retire(opts.CheckpointID, true)
	require.Nil(t, cache.claim(owner, bus.BootID(), opts))
	for range privateCheckpointCount + 1 {
		add(1)
	}
	require.Len(t, cache.entries, privateCheckpointCount)
	bus.Stop()
	require.Empty(t, cache.entries)
}

func TestPrivateCheckpointFallback(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("user-1")
	caller := channel.NewCaller(owner, mustScopes("agent:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	opts := PrivateSubscribeOptions{BatchSnapshot: true, ClientID: "c", caller: caller}
	sub := privateEventSubscriber{owner: owner}
	agent := &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: &leapmuxv1.AgentStateLevel{AgentId: "a"}}}
	attention := &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabAttention{TabAttention: &leapmuxv1.TabAttentionState{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a"}}}}
	_, base, _ := sub.snapshotChanges(opts, PrivateSnapshotResult{Updates: []*leapmuxv1.WorkerStateUpdate{agent, attention}}, nil)
	require.NotNil(t, base)
	for _, incomplete := range []bool{true, false} {
		updates, next, token := sub.snapshotChanges(opts, PrivateSnapshotResult{Updates: []*leapmuxv1.WorkerStateUpdate{agent}, payloadsIncomplete: incomplete}, base)
		require.Empty(t, token)
		require.Len(t, updates, 1)
		require.True(t, proto.Equal(agent, updates[0]))
		require.Equal(t, incomplete, next == nil)
	}
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	err := bus.SnapshotAndSubscribe(t.Context(), owner, opts, nil, func(_ context.Context, e *leapmuxv1.WorkerPrivateEvent) error {
		if e.GetStateUpdate().GetBootstrapComplete() != nil {
			return context.Canceled
		}
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, bus.checkpoints.entries)
}

func TestPrivateCheckpointConcurrentClaim(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	owner := userid.MustNew("user-1")
	caller := channel.NewCaller(owner, mustScopes("worker:read file:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	opts := PrivateSubscribeOptions{BatchSnapshot: true, ClientID: "page", caller: caller}
	level := tabPayloadRegisteredUpdate("file", filePayloadFor("/repo/file"), tabViewerDetails{})
	snapshot := PrivateSnapshotResult{Updates: []*leapmuxv1.WorkerStateUpdate{level}}
	sub := &privateEventSubscriber{owner: owner}
	_, checkpoint, _ := sub.snapshotChanges(opts, snapshot, nil)
	opts.WorkerBootID = bus.BootID()
	opts.CheckpointID = bus.checkpoints.admit(checkpoint)
	require.NotEmpty(t, opts.CheckpointID)
	bus.checkpoints.retire(opts.CheckpointID, true)

	start := make(chan struct{})
	results := make(chan *privateCheckpoint, 2)
	for range 2 {
		go func() {
			<-start
			results <- bus.checkpoints.claim(owner, bus.BootID(), opts)
		}()
	}
	close(start)
	var resumed, replaced int
	for range 2 {
		base := <-results
		updates, _, marker := sub.snapshotChanges(opts, snapshot, base)
		if marker == "" {
			replaced++
			require.Len(t, updates, 1)
			require.True(t, proto.Equal(level, updates[0]))
		} else {
			resumed++
			require.Equal(t, opts.CheckpointID, marker)
			require.Empty(t, updates)
		}
	}
	require.Equal(t, 1, resumed)
	require.Equal(t, 1, replaced)
}

func TestPrivateCheckpointRequiresOwner(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("owner")
	caller := channel.NewCaller(owner, mustScopes("worker:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	opts := PrivateSubscribeOptions{BatchSnapshot: true, ClientID: "page", caller: caller, WorkerBootID: bus.BootID()}
	empty := userid.UserID{}
	unowned := opts
	unowned.caller.UserID = empty
	require.False(t, unowned.canResume(empty))
	require.False(t, unowned.canResume(owner))
	require.False(t, opts.canResume(empty))
	require.True(t, opts.canResume(owner))
	entry := &privateCheckpoint{id: id.Generate(), client: opts.ClientID, origin: caller.Origin, grants: caller.Scopes}
	opts.CheckpointID = bus.checkpoints.admit(entry)
	require.NotEmpty(t, opts.CheckpointID)
	require.Nil(t, bus.checkpoints.claim(owner, bus.BootID(), opts))
	entry.owner = owner
	require.Nil(t, bus.checkpoints.claim(empty, bus.BootID(), opts))
	require.Same(t, entry, bus.checkpoints.claim(owner, bus.BootID(), opts))
}

func TestPrivateCheckpointDirtyRetention(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	clock := quartz.NewMock(t)
	cache := &bus.checkpoints
	cache.clock = clock
	entry := &privateCheckpoint{id: "key", levels: make(map[privateStateKey]privateLevel)}
	token := cache.admit(entry)
	u := tabPayloadRegisteredUpdate("a", filePayloadFor("/repo/very-long-path"), tabViewerDetails{})
	key, ok := classifyWorkerStateUpdate(u)
	require.True(t, ok)
	cache.markDirty(token, u)
	level := entry.levels[key]
	require.True(t, level.dirty)
	assert.Equal(t, "a", level.update.GetTabPayloadRevoked().GetTabId())
	assert.Less(t, entry.size, proto.Size(u))
	assert.Equal(t, entry.size, cache.bytes)
	clock.Advance(privateCheckpointIdle).MustWait(t.Context())
	cache.markDirty(token, u)
	assert.Empty(t, cache.entries)
	assert.Zero(t, cache.bytes)
}

func BenchmarkDirtyPrivateLevel(b *testing.B) {
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	var token string
	for range privateCheckpointCount {
		token = bus.checkpoints.admit(&privateCheckpoint{id: id.Generate(), levels: make(map[privateStateKey]privateLevel)})
	}
	u := tabStatusChangedUpdate(leapmuxv1.TabType_TAB_TYPE_AGENT, "id", &leapmuxv1.TabStatus{Text: "working"})
	for b.Loop() {
		bus.checkpoints.markDirty(token, u)
	}
}

func TestPrivateCheckpointDirtyAttentionNeedsFullFallbackOnlyWhenAbsent(t *testing.T) {
	t.Parallel()
	bus := NewPrivateEventsBus()
	defer bus.Stop()
	owner := userid.MustNew("owner")
	caller := channel.NewCaller(owner, mustScopes("worker:read agent:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	opts := PrivateSubscribeOptions{BatchSnapshot: true, ClientID: "page", caller: caller}
	sub := privateEventSubscriber{owner: owner}
	attention := &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabAttention{
		TabAttention: &leapmuxv1.TabAttentionState{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a"}},
	}}
	snap := PrivateSnapshotResult{Updates: []*leapmuxv1.WorkerStateUpdate{attention}}
	_, base, _ := sub.snapshotChanges(opts, snap, nil)
	token := bus.checkpoints.admit(base)
	bus.checkpoints.markDirty(token, attention)
	require.Positive(t, base.size)
	changed, _, resumed := sub.snapshotChanges(opts, snap, base)
	assert.Equal(t, token, resumed)
	assert.Equal(t, snap.Updates, changed)
	_, next, resumed := sub.snapshotChanges(opts, PrivateSnapshotResult{}, base)
	assert.Empty(t, resumed)
	assert.NotNil(t, next)
}
