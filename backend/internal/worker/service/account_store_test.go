package service

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

// accountStoreFixture is a Service with an account store whose Hub works. It belongs to the
// user "user-1", as each fixture of this package.
type accountStoreFixture struct {
	svc   *Service
	d     *testServiceDispatcher
	hub   *accountstoretest.Hub
	calls *accountstoretest.Calls
	// offline cuts the connection to the Hub.
	offline atomic.Bool
	// stopStore ends the goroutine of the store and waits for it.
	stopStore func()
	params    AccountStoreParams
}

func setupAccountStoreService(t *testing.T, opts ...setupOption) *accountStoreFixture {
	t.Helper()
	svc, d, _ := setupTestService(t, opts...)
	st, database := accountstoretest.OpenStore(t)
	f := &accountStoreFixture{svc: svc, d: d, hub: accountstoretest.NewHub(t, st, database, "user-1")}
	keys := workerkeystest.Keys(workerkeystest.SeededWorkerFill)
	f.hub.Register(svc.WorkerID, keys)
	f.calls = &accountstoretest.Calls{Hub: f.hub, WorkerID: svc.WorkerID}
	f.params = AccountStoreParams{
		Hub: f.calls, Sealer: &accountstoretest.Sealer{Hub: f.hub, WorkerID: svc.WorkerID}, Keys: keys, Pins: accountstoretest.NewPins(),
		Connected: func() bool { return !f.offline.Load() },
	}
	f.stopStore = startAccountStore(t, svc.SetUpAccountStore(f.params))
	return f
}

// restartStore opens the store again on the same database.
func (f *accountStoreFixture) restartStore(t *testing.T) {
	t.Helper()
	f.stopStore()
	f.stopStore = startAccountStore(t, f.svc.SetUpAccountStore(f.params))
}

func startAccountStore(t *testing.T, store *accountstore.Store) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := store.Start(ctx)
	stop = func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return stop
}

// otherMachine registers another machine of the user. It has no Service.
func (f *accountStoreFixture) otherMachine(t *testing.T, workerID string) *accountstore.Store {
	t.Helper()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), database))
	keys := workerkeystest.Keys(workerkeystest.SeededWorkerFill)
	f.hub.Register(workerID, keys)
	store := accountstore.New(accountstore.Options{
		DB: database, WorkerID: workerID, Keys: keys, Hub: &accountstoretest.Calls{Hub: f.hub, WorkerID: workerID},
		Sealer: &accountstoretest.Sealer{Hub: f.hub, WorkerID: workerID}, Pins: accountstoretest.NewPins(), Kinds: accountKinds{},
		Clock: quartz.NewReal(), Owner: func() userid.UserID { return f.hub.Owner }, Connected: func() bool { return true },
	})
	startAccountStore(t, store)
	store.Refresh(t.Context())
	return store
}

func writeObjects(t *testing.T, store *accountstore.Store, changeID string, objects ...*leapmuxv1.StoredObject) accountstore.Outcome {
	t.Helper()
	outcome, err := store.Change(t.Context(), changeID, func(accountstore.View) ([]*leapmuxv1.StoredObject, error) { return objects, nil })
	require.NoError(t, err)
	return outcome
}

// change writes objects at this machine.
func (f *accountStoreFixture) change(t *testing.T, changeID string, objects ...*leapmuxv1.StoredObject) accountstore.Outcome {
	t.Helper()
	return writeObjects(t, f.svc.AccountStore, changeID, objects...)
}

func titleObject(workspaceID, title string) *leapmuxv1.StoredObject {
	return &leapmuxv1.StoredObject{
		ObjectId: "workspace/" + workspaceID, ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_Workspace{Workspace: &leapmuxv1.WorkspaceInfo{Title: title}},
	}
}

func getAccountStore(t *testing.T, d *testServiceDispatcher, user string, refresh bool) (*leapmuxv1.GetAccountStoreResponse, *testResponseWriter) {
	t.Helper()
	w := newTestWriter()
	dispatchAs(d, userid.MustNew(user), leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: refresh}, w)
	resp := &leapmuxv1.GetAccountStoreResponse{}
	if len(w.errors) == 0 {
		require.Len(t, w.responses, 1)
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), resp))
	}
	return resp, w
}

func TestGetAccountStore(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	resp, _ := getAccountStore(t, f.d, "user-1", false)
	assert.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_CONNECTING, resp.GetLevel().GetStatus())
	assert.Empty(t, resp.GetMachines())

	f.change(t, "c1", titleObject("w1", "Payments"))
	resp, _ = getAccountStore(t, f.d, "user-1", false)
	assert.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY, resp.GetLevel().GetStatus())
	assert.EqualValues(t, 1, resp.GetLevel().GetWorkspacePosition())
	require.Len(t, resp.GetMachines(), 1)
	assert.Equal(t, "worker-1", resp.GetMachines()[0].GetWorkerId())
	assert.True(t, resp.GetMachines()[0].GetHasCopy())
	assert.True(t, resp.GetMachines()[0].GetUpToDate())

	_, refused := getAccountStore(t, f.d, "user-2", false)
	assert.NotEmpty(t, refused.errors, "only the owner of the Worker reads its store")
}

// The Hub tells nobody that a machine confirmed its copy. So only a call with refresh sees that the other machine does
// not have the only copy any more.
func TestGetAccountStore_RefreshSeesTheCopyOfAnotherMachine(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hasOnlyCopy := func(refresh bool) bool {
		t.Helper()
		resp, _ := getAccountStore(t, f.d, "user-1", refresh)
		i := slices.IndexFunc(resp.GetMachines(), func(m *leapmuxv1.AccountStoreMachine) bool { return m.GetWorkerId() == "worker-1" })
		require.GreaterOrEqual(t, i, 0)
		return resp.GetMachines()[i].GetOnlyCopy()
	}
	f.change(t, "c1", titleObject("w1", "Payments"))
	require.True(t, hasOnlyCopy(true))
	other := f.otherMachine(t, "worker-2") // It asks for a full copy.
	f.svc.AccountStore.Trigger()
	testutil.RequireEventually(t, func() bool { return len(f.hub.Copies()) == 1 }, "this machine must send the copy")
	other.Refresh(t.Context()) // It takes the copy over,
	other.Refresh(t.Context()) // and tells the Hub.
	require.False(t, f.hub.IsOnlyCopy("worker-1"), "the other machine has its copy")
	assert.True(t, hasOnlyCopy(false), "the last answer of the Hub is older")
	assert.False(t, hasOnlyCopy(true))
}

func TestAccountStoreLevel_ReachesTheStreamOfTheApp(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	rec := startPrivateEventRecorder(t, f.svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE)
	level := func(what string, want func(*leapmuxv1.AccountStoreLevel) bool) {
		t.Helper()
		for {
			evt := testutil.Receive(t, rec.ch, what)
			if l := evt.GetStateUpdate().GetAccountStore(); l != nil && want(l) {
				return
			}
		}
	}
	level("the first level of a stream", func(l *leapmuxv1.AccountStoreLevel) bool {
		return l.GetStatus() == leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_CONNECTING
	})
	f.change(t, "c1", titleObject("w1", "Payments"))
	level("the level after a change", func(l *leapmuxv1.AccountStoreLevel) bool {
		return l.GetStatus() == leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY && l.GetWorkspacePosition() == 1
	})
}

func TestAccountStoreLevel_NeedsWorkerRead(t *testing.T) {
	t.Parallel()
	update := accountStoreUpdate(&leapmuxv1.AccountStoreLevel{})
	domain := leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE
	for scopes, want := range map[string]bool{"worker:read": true, "account:read": false, "workspace:read": false} {
		caller := channel.Caller{UserID: userid.MustNew("user-1"), Scopes: mustScopes(scopes)}
		assert.Equal(t, want, privateDomainAllowed(caller, domain), scopes)
		assert.Equal(t, want, stateUpdateVisible(caller, update), scopes)
	}
}

// The title of a deleted workspace goes, and every other one stays.
func TestAccountKinds_DeletionsFor(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	f.hub.CreateWorkspace("w1")
	f.hub.CreateWorkspace("w2")
	f.change(t, "c1", titleObject("w1", "One"), titleObject("w2", "Two"))
	f.hub.DeleteWorkspace("w1")
	f.svc.AccountStore.Trigger()
	testutil.RequireEventually(t, func() bool {
		view, err := f.svc.AccountStore.View(t.Context())
		return err == nil && view.IsDeleted("workspace/w1")
	}, "the title of the deleted workspace must go")
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	title, ok := view.Object("workspace/w1")
	require.True(t, ok)
	assert.Equal(t, "One", title.Object.GetWorkspace().GetTitle(), "the content stays for 30 days")
	assert.NotNil(t, title.Object.GetChangedBy().GetUser())
	assert.False(t, view.IsDeleted("workspace/w2"))
	assert.Empty(t, accountKinds{}.DeletionsFor(t.Context(), view, []string{"w1", "unknown"}), "nothing goes twice")
}

func TestAccountStoreLevel_ProjectsLaunchDefaultsAndChangeID(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)

	// Initially absent.
	resp, _ := getAccountStore(t, f.d, "user-1", false)
	assert.Nil(t, resp.GetLevel().GetLaunchDefaults())
	assert.Empty(t, resp.GetLevel().GetLaunchDefaultsChangeId())

	// Committed write populates both LaunchDefaults and LaunchDefaultsChangeId.
	f.change(t, "ld-c1", &leapmuxv1.StoredObject{
		ObjectId:  "agents/launch-defaults",
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_LaunchDefaults{
			LaunchDefaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					Model:      "gpt-5.5",
					Effort:     "high",
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
				},
			},
		},
	})
	resp, _ = getAccountStore(t, f.d, "user-1", false)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, resp.GetLevel().GetLaunchDefaults().GetNewTabs().GetProvider())
	assert.Equal(t, "gpt-5.5", resp.GetLevel().GetLaunchDefaults().GetNewTabs().GetModel())
	assert.Equal(t, "ld-c1", resp.GetLevel().GetLaunchDefaultsChangeId())

	// A pending locally-unknown write in view.Waiting() also updates both LaunchDefaults and LaunchDefaultsChangeId.
	f2 := setupAccountStoreService(t)
	f2.offline.Store(true)
	f2.change(t, "ld-pending", &leapmuxv1.StoredObject{
		ObjectId:  "agents/launch-defaults",
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_LaunchDefaults{
			LaunchDefaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					Model:      "opus",
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
				},
			},
		},
	})
	resp2, _ := getAccountStore(t, f2.d, "user-1", false)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, resp2.GetLevel().GetLaunchDefaults().GetNewTabs().GetProvider())
	assert.Equal(t, "opus", resp2.GetLevel().GetLaunchDefaults().GetNewTabs().GetModel())
	assert.Equal(t, "ld-pending", resp2.GetLevel().GetLaunchDefaultsChangeId())
}
