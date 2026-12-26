package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// A client creates a workspace at the Hub first, and a machine saves its title after that. The
// title then prints as workspace.renamed, because workspace.created could not show it.
func TestEventTitles_AFirstTitleAfterTheCreationPrints(t *testing.T) {
	d := newDirectStream(t)
	d.workspace = ""
	require.NoError(t, d.onHubEvent(workspacesDeltaEvent(&leapmuxv1.Workspace{Id: "ws-1"}, &leapmuxv1.Workspace{Id: "ws-3"})))
	created := d.events(t)
	require.Equal(t, []string{kindWorkspaceCreated}, kindsOf(created))
	assert.Empty(t, created[0].Title)
	assert.Equal(t, "ws-3", created[0].Summary)

	d.rename(t, "ws-3", "Third")
	named := d.events(t)
	require.Equal(t, []string{kindWorkspaceRenamed}, kindsOf(named))
	assert.Equal(t, "ws-3", named[0].WorkspaceID)
	assert.Equal(t, "Third", named[0].Title)
	assert.False(t, named[0].Reconciled)
}

// A stream can start while no machine is online. The titles that arrive later are no renames.
func TestEventTitles_ALateTitleIsNoRename(t *testing.T) {
	d := newDirectStream(t)
	d.workspaces = map[string]streamWorkspace{"ws-1": {}}
	d.rename(t, "ws-2", "Other")
	assert.Empty(t, d.events(t))
	assert.Equal(t, "First", d.workspaces["ws-1"].title)
	d.rename(t, "ws-1", "Later")
	assert.Equal(t, []string{kindWorkspaceRenamed}, kindsOf(d.events(t)))
}

func TestEventTitles_ReadsOnlyForANewPosition(t *testing.T) {
	d := newDirectStream(t)
	reads := func() int { return len(d.titles.readFrom) }
	before := reads()
	d.stateUpdate(t, d.titles.levelUpdate())
	assert.Equal(t, before, reads(), "the stream has the titles of this position")

	d.titles.status = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_COPY
	d.rename(t, "ws-1", "Later")
	assert.Equal(t, before, reads(), "a Worker that waits for a copy has old titles")
	d.titles.status = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY
	d.stateUpdate(t, d.titles.levelUpdate())
	assert.Equal(t, []string{kindWorkspaceRenamed}, kindsOf(d.events(t)))
	assert.Equal(t, []string{"worker-A"}, d.titles.readFrom[before:], "the Worker that reported the change gives the titles")

	d.titleWorkerID = "worker-B"
	d.rename(t, "ws-1", "Latest")
	assert.Equal(t, before+1, reads(), "the stream follows one Worker for the titles")
}

func TestEventTitles_AStreamThatShowsNoTitleReadsNone(t *testing.T) {
	for name, configure := range map[string]func(*directStream){
		"a stream of one tab":          func(d *directStream) { d.tabID = directAgent },
		"no kind of the workspaces":    func(d *directStream) { d.printer.filter = kindFilter{selected: map[string]bool{kindTabOpened: true}} },
		"a consumer without an output": func(d *directStream) { d.printer = nil },
	} {
		d := newDirectStream(t)
		configure(d)
		before := len(d.titles.readFrom)
		d.refreshTitles("")
		assert.Len(t, d.titles.readFrom, before, name)
	}
}

// Every Worker has all titles, so one stream is enough, also of a Worker without a tab. The stream
// of another Worker takes over when the first one goes offline.
func TestEventTitles_FollowAnyOnlineWorker(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"workspace"}, titles: map[string]string{"ws-1": "One"}})
	hub := h.session()
	start := snapshotEvent([]string{"ws-1"})
	start.GetBootstrap().Workers = &leapmuxv1.WorkersDelta{Workers: onlineWorkers("worker-C", "worker-B")}
	hub.send(start)
	b := h.worker("worker-B")
	receive(t, h.ctx, b.priv.opened)
	h.bringLive(b, h.titles.levelUpdate())
	assert.Contains(t, h.nextNotice(), " stream.ready ")

	b.priv.push(privateStateEvent(h.titles.rename("ws-1", "Two")))
	assert.Equal(t, "Two", h.next().Title)

	h.titles.rename("ws-1", "Three")
	hub.send(&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{Delta: &leapmuxv1.UserSyncDelta{
		Rev: 2, Workers: &leapmuxv1.WorkersDelta{Workers: append(workerRows("worker-B"), onlineWorkers("worker-C")...)},
	}}})
	receive(t, h.ctx, b.priv.cancelled)
	c := h.worker("worker-C")
	receive(t, h.ctx, c.priv.opened)
	h.bringLive(c, h.titles.levelUpdate())
	renamed := h.next()
	assert.Equal(t, kindWorkspaceRenamed, renamed.Kind)
	assert.Equal(t, "Three", renamed.Title, "a rename between the two streams prints also")
}

// A failed read must not lose a rename. The Worker pushes its level only once.
func TestEventTitles_AFailedReadComesAgain(t *testing.T) {
	d := newDirectStream(t)
	d.workspace = ""
	clock := d.clock.(*quartz.Mock)
	failures := 2
	d.titles.before = func(context.Context, string) *titleFailure {
		if failures == 0 {
			return nil
		}
		failures--
		return &titleFailure{message: "the machine is busy"}
	}
	d.rename(t, "ws-1", "Release")
	assert.Empty(t, d.events(t))
	again := func(after time.Duration) {
		t.Helper()
		due := d.titleRetryDue()
		require.NotNil(t, due)
		clock.Advance(after).MustWait(t.Context())
		<-due
		require.NoError(t, d.readTitlesAgain())
	}
	again(firstTitleDelay)
	assert.Empty(t, d.events(t), "the second read fails also")
	again(2 * firstTitleDelay)
	events := d.events(t)
	require.Equal(t, []string{kindWorkspaceRenamed}, kindsOf(events))
	assert.Equal(t, "Release", events[0].Title)
	assert.Nil(t, d.titleRetryDue(), "the stream has the titles of this position")
}

// Another Worker can answer in place of the asked one, and it can be behind.
func TestEventTitles_OlderTitlesChangeNothing(t *testing.T) {
	d := newDirectStream(t)
	d.workspace = ""
	d.rename(t, "ws-1", "Release")
	require.Len(t, d.events(t), 1)
	newest := d.readTitles
	d.readTitles = func(context.Context, string) (streamTitles, error) {
		return streamTitles{byID: map[string]string{"ws-1": "First"}, position: 1}, nil
	}
	d.titles.rename("ws-1", "Release 2")
	d.stateUpdate(t, d.titles.levelUpdate())
	assert.Empty(t, d.events(t))
	assert.Equal(t, "Release", d.workspaces["ws-1"].title)
	d.readTitles = newest
	require.NoError(t, d.readTitlesAgain())
	assert.Equal(t, "Release 2", d.workspaces["ws-1"].title)
}

// A Worker that waits for a copy hears of no rename, and nobody may ever send that copy.
func TestEventTitles_LeaveAWorkerWithoutTitles(t *testing.T) {
	waiting := &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AccountStore{AccountStore: &leapmuxv1.AccountStoreLevel{
		Status: leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_FIRST_COPY,
	}}}
	h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"workspace"}, titles: map[string]string{"ws-1": "One"}})
	hub := h.session()
	start := snapshotEvent([]string{"ws-1"})
	start.GetBootstrap().Workers = &leapmuxv1.WorkersDelta{Workers: onlineWorkers("worker-B", "worker-C")}
	hub.send(start)
	b := h.worker("worker-B")
	receive(t, h.ctx, b.priv.opened)
	b.priv.push(privateStateEvent(waiting))
	h.bringLive(b)
	c := h.worker("worker-C")
	receive(t, h.ctx, c.priv.opened)
	receive(t, h.ctx, b.priv.cancelled)
	h.bringLive(c, h.titles.levelUpdate())
	assert.Contains(t, h.nextNotice(), " stream.ready ")
	c.priv.push(privateStateEvent(h.titles.rename("ws-1", "Two")))
	assert.Equal(t, "Two", h.next().Title)
}

// Without a better Worker, the stream stays, and it hears when the titles arrive.
func TestEventTitles_StayWithTheOnlyWorker(t *testing.T) {
	d := newDirectStream(t)
	d.workspace = ""
	d.onlineWorkers = []string{"worker-A"}
	d.titles.status = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_COPY
	d.rename(t, "ws-1", "Release")
	assert.Equal(t, "worker-A", d.titleWorkerID)
	assert.Empty(t, d.events(t))
	d.titles.status = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY
	d.stateUpdate(t, d.titles.levelUpdate())
	assert.Equal(t, []string{kindWorkspaceRenamed}, kindsOf(d.events(t)))
}
