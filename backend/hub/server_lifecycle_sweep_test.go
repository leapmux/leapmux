package hub

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type lifecycleSweepTestStore struct {
	store.Store
	outbox *lifecycleSweepTestOutbox
}

func (s lifecycleSweepTestStore) LifecycleOutbox() store.LifecycleOutboxStore { return s.outbox }

type lifecycleSweepTestOutbox struct {
	store.LifecycleOutboxStore
	pages chan string
	mu    sync.Mutex
	fail  map[string]bool
}

func (o *lifecycleSweepTestOutbox) failReads(owner string, fail bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.fail[owner] = fail
}

func (o *lifecycleSweepTestOutbox) ListPending(ctx context.Context, params store.ListPendingLifecycleOutboxParams) ([]store.LifecycleOutboxRow, error) {
	o.mu.Lock()
	fail := o.fail[params.UserID.String()]
	o.mu.Unlock()
	if fail {
		return nil, errors.New("injected lifecycle outbox read failure")
	}
	return o.LifecycleOutboxStore.ListPending(ctx, params)
}

func (o *lifecycleSweepTestOutbox) ListPendingLifecycleOwners(ctx context.Context, after string, limit int32) ([]string, error) {
	select {
	case o.pages <- after:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return o.LifecycleOutboxStore.ListPendingLifecycleOwners(ctx, after, limit)
}

func TestServeSweepsWorkspaceLifecycleWithoutWorkers(t *testing.T) {
	ctx := t.Context()
	srv := newLeasedTestServer(t)
	base := srv.Store()
	// The production sweep reads 64 owners. Keep one owner for a later
	// deletion and give the boot sweep one more pending owner than fits.
	owners := make([]string, 66)
	for i := range owners {
		owners[i] = storetest.SeedUser(t, base, fmt.Sprintf("sweep-owner-%d", i)).ID
	}
	slices.Sort(owners)
	failing, late, samePage, firstPageEnd, overflow := owners[0], owners[1], owners[2], owners[64], owners[65]
	outbox := &lifecycleSweepTestOutbox{LifecycleOutboxStore: base.LifecycleOutbox(), pages: make(chan string, 1), fail: make(map[string]bool)}
	wrapped := lifecycleSweepTestStore{Store: base, outbox: outbox}
	srv.store = wrapped
	srv.crdtRegistry.Shutdown(30 * time.Second)
	srv.crdtRegistry = crdt.NewRegistry(func(ctx context.Context, owner userid.UserID) (*crdt.Manager, error) {
		manager := crdt.NewManager(owner, service.NewCRDTJournal(wrapped), service.NewCRDTAuthChecker(wrapped), nil, time.Now)
		if err := manager.Bootstrap(ctx); err != nil {
			return nil, err
		}
		return manager, nil
	}, nil, crdt.WithLifecycleOutbox(service.NewLifecycleOutboxReader(wrapped)))
	workspaces := service.NewWorkspaceService(wrapped, srv.crdtRegistry, nil)
	asOwner := func(owner string) context.Context {
		return auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(owner)})
	}
	workspaceIDs := make(map[string]string, len(owners))
	for _, owner := range owners {
		created, err := workspaces.CreateWorkspace(asOwner(owner), &leapmuxv1.CreateWorkspaceRequest{Title: "Empty workspace"})
		require.NoError(t, err)
		workspaceIDs[owner] = created.GetWorkspaceId()
	}
	deleteWithReadFailure := func(owner string) {
		t.Helper()
		outbox.failReads(owner, true)
		result, err := workspaces.DeleteWorkspace(asOwner(owner), &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: workspaceIDs[owner]})
		require.NoError(t, err)
		require.True(t, result.GetLifecyclePending())
		require.Empty(t, result.GetWorkerTabs())
		_, err = workspaces.GetWorkspace(asOwner(owner), &leapmuxv1.GetWorkspaceRequest{WorkspaceId: workspaceIDs[owner]})
		require.Error(t, err, "the workspace delete has committed despite the failed drain")
	}
	for _, owner := range owners {
		if owner != late {
			deleteWithReadFailure(owner)
		}
		if owner != failing {
			outbox.failReads(owner, false)
		}
	}

	// The deadline window limits the mock-clock waits only. The seeding above
	// takes several seconds on a loaded Windows runner, so it runs on the
	// test's own context, and so does the server that the waits observe.
	waitCtx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	srv.lifecycleSweepClock = clock
	trap := clock.Trap().NewTicker("periodic.ticker")
	serveCtx, cancel := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(serveCtx) }()
	t.Cleanup(func() {
		trap.Close()
		cancel()
		require.NoError(t, <-served)
	})
	page := func(after string) {
		t.Helper()
		select {
		case cursor := <-outbox.pages:
			require.Equal(t, after, cursor)
		case <-waitCtx.Done():
			t.Fatal("the workspace lifecycle sweep did not read its next page")
		}
	}
	pending := func(owner string, want bool) {
		t.Helper()
		rows, err := base.LifecycleOutbox().ListPending(ctx, store.ListPendingLifecycleOutboxParams{UserID: userid.MustNew(owner), Limit: 1})
		require.NoError(t, err)
		assert.Equal(t, want, len(rows) != 0, "pending lifecycle for %s", owner)
	}
	page("")
	ticker := trap.MustWait(waitCtx)
	interval := ticker.Duration
	require.Equal(t, 30*time.Second, interval)
	ticker.MustRelease(waitCtx)
	pending(failing, true)
	pending(samePage, false)
	pending(overflow, true)

	deleteWithReadFailure(late)
	outbox.failReads(late, false)
	advancePage := func(after string) {
		t.Helper()
		clock.Advance(interval).MustWait(waitCtx)
		page(after)
	}
	advancePage(firstPageEnd)
	advancePage("")
	pending(overflow, false)
	advancePage("")
	pending(late, false)
	pending(failing, true)

	outbox.failReads(failing, false)
	advancePage("")
	advancePage("")
	pending(failing, false)
}
