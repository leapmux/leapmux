// Package accountstoretest gives a test the account store of one user at the Hub, on the real
// store functions with SQLite. It does not import accountstore, so the tests of that package
// use it also.
package accountstoretest

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// Start is the clock of the Hub at the start of each test.
var Start = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

// Hub is the account store of one user. Several stores can use it at the same time. Only one
// goroutine can change its fields.
type Hub struct {
	T     *testing.T
	Store store.TestableStore
	DB    *sql.DB
	Owner userid.UserID
	Now   time.Time

	// OnCommit sees each change that the Hub accepts for the first time.
	OnCommit func(workerID, changeID string, objects []*leapmuxv1.StoredObject, at time.Time)
	// OnRebuild sees each order that starts again from a Worker.
	OnRebuild func(workerID string)
	mu        sync.Mutex
	// texts has the readable objects of each change that a Sealer of this Hub sealed.
	texts map[string][]*leapmuxv1.StoredObject
	// BrokenCopies has the IDs of the copies that a Sealer damaged.
	BrokenCopies map[string]bool
}

// OpenStore opens an empty store of a Hub in memory.
func OpenStore(t *testing.T) (store.TestableStore, *sql.DB) {
	t.Helper()
	st, err := sqlite.OpenTestable(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	database, err := sqlite.TestDB(st)
	require.NoError(t, err)
	return st, database
}

// NewHub returns the account store of a new user with a fixed ID.
func NewHub(t *testing.T, st store.TestableStore, database *sql.DB, userID string) *Hub {
	t.Helper()
	owner, ok := userid.New(userID)
	require.True(t, ok)
	require.NoError(t, st.Users().Create(context.Background(), store.CreateUserParams{
		ID: userID, Username: userID, PasswordHash: "hash", DisplayName: userID, FirstCredentialExempt: true,
	}))
	return &Hub{
		T: t, Store: st, DB: database, Owner: owner, Now: Start,
		texts: map[string][]*leapmuxv1.StoredObject{}, BrokenCopies: map[string]bool{},
	}
}

// Register registers a Worker of the user.
func (h *Hub) Register(workerID string, keys *leapmuxv1.WorkerPublicKeys) {
	h.T.Helper()
	require.NoError(h.T, h.Store.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID: workerID, AuthTokenHash: storetest.FixtureSecretHash(workerID), RegisteredBy: h.Owner, PublicKeys: store.WorkerPublicKeysFromProto(keys),
	}))
}

// Remove ends the registration of a Worker.
func (h *Hub) Remove(workerID string) {
	h.T.Helper()
	_, err := h.Store.Workers().Deregister(context.Background(), store.DeregisterWorkerParams{ID: workerID, RegisteredBy: h.Owner})
	require.NoError(h.T, err)
}

// CreateWorkspace creates a workspace of the user with a fixed ID.
func (h *Hub) CreateWorkspace(workspaceID string) {
	h.T.Helper()
	require.NoError(h.T, h.Store.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID: workspaceID, OwnerUserID: h.Owner, RootNodeID: "root-" + workspaceID,
	}))
}

// DeleteWorkspace deletes a workspace of the user.
func (h *Hub) DeleteWorkspace(workspaceID string) {
	h.T.Helper()
	_, err := h.Store.Workspaces().SoftDelete(context.Background(), store.SoftDeleteWorkspaceParams{ID: workspaceID, OwnerUserID: h.Owner})
	require.NoError(h.T, err)
}

// Head returns the end of the order.
func (h *Hub) Head() store.AccountStoreHead {
	h.T.Helper()
	head, err := h.Store.AccountStore().GetHead(context.Background(), h.Owner)
	require.NoError(h.T, err)
	return head
}

// WaitingChanges returns how many changes the Hub still holds.
func (h *Hub) WaitingChanges() int {
	h.T.Helper()
	sizes, err := h.Store.AccountStore().ListChangeSizes(context.Background(), h.Owner, 0, 1<<20)
	require.NoError(h.T, err)
	return len(sizes)
}

// Copies returns the full copies that the Hub holds.
func (h *Hub) Copies() []store.AccountStoreCopy {
	h.T.Helper()
	copies, err := h.Store.AccountStore().ListCopies(context.Background(), h.Owner)
	require.NoError(h.T, err)
	return copies
}

// IsOnlyCopy reports whether the Hub refuses the removal of a Worker without a confirmation.
func (h *Hub) IsOnlyCopy(workerID string) bool {
	h.T.Helper()
	var only bool
	require.NoError(h.T, h.Store.RunInTransaction(context.Background(), func(tx store.Store) error {
		var err error
		only, err = store.IsOnlyAccountCopy(context.Background(), tx, h.Owner, workerID, h.Now)
		return err
	}))
	return only
}

// Remember keeps the readable objects of a change for OnCommit.
func (h *Hub) Remember(changeID string, message []byte) {
	change := &leapmuxv1.AccountChange{}
	if err := proto.Unmarshal(message, change); err != nil {
		panic(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.texts[changeID] = change.GetObjects()
}

// BeforeCall can answer a call in place of the Hub. name is the name of the call.
type BeforeCall func(name string, req proto.Message) error

// Calls makes the five calls of one Worker, as the service of the Hub answers them.
type Calls struct {
	Hub      *Hub
	WorkerID string

	// before answers a call in place of the Hub. A test changes it while the Worker makes calls in the background.
	before atomic.Pointer[BeforeCall]
	// TamperSync and TamperPage change an answer of the Hub.
	TamperSync func(*leapmuxv1.SyncAccountStoreResponse)
	TamperPage func(*leapmuxv1.GetAccountCopyPageResponse)
	// Keep stores each request in Requests.
	Keep     bool
	Requests []proto.Message
}

// The names of the calls for Calls.SetBefore.
const (
	Sync    = "SyncAccountStore"
	Commit  = "CommitAccountChange"
	PutPage = "PutAccountCopyPage"
	GetPage = "GetAccountCopyPage"
	Rebuild = "RebuildAccountStore"
)

// SetBefore lets before answer the next calls in place of the Hub. Nil gives all calls to the Hub again.
func (c *Calls) SetBefore(before BeforeCall) {
	if before == nil {
		c.before.Store(nil)
		return
	}
	c.before.Store(&before)
}

func (c *Calls) caller() store.AccountStoreCaller {
	return store.AccountStoreCaller{UserID: c.Hub.Owner, WorkerID: c.WorkerID, Now: sqltime.FloorMillis(c.Hub.Now)}
}

func answer[Resp any](c *Calls, name string, req proto.Message, fn func(store.Store) (Resp, error)) (Resp, error) {
	var resp Resp
	if c.Keep {
		c.Requests = append(c.Requests, proto.CloneOf(req))
	}
	if before := c.before.Load(); before != nil {
		if err := (*before)(name, req); err != nil {
			return resp, err
		}
	}
	err := c.Hub.Store.RunInTransaction(context.Background(), func(tx store.Store) error {
		var err error
		resp, err = fn(tx)
		return err
	})
	code := connect.CodeInternal
	switch {
	case err == nil:
		return resp, nil
	case errors.Is(err, store.ErrAccountStoreCaller):
		code = connect.CodeUnauthenticated
	case errors.Is(err, store.ErrInvalidArgument):
		code = connect.CodeInvalidArgument
	case errors.Is(err, store.ErrNotFound):
		code = connect.CodeNotFound
	}
	return resp, connect.NewError(code, err.Error())
}

// SyncAccountStore answers as the Hub does.
func (c *Calls) SyncAccountStore(ctx context.Context, req *leapmuxv1.SyncAccountStoreRequest) (*leapmuxv1.SyncAccountStoreResponse, error) {
	resp, err := answer(c, Sync, req, func(tx store.Store) (*leapmuxv1.SyncAccountStoreResponse, error) {
		resp, _, err := store.SyncAccountStore(ctx, tx, c.caller(), req)
		return resp, err
	})
	if err == nil && c.TamperSync != nil {
		c.TamperSync(resp)
	}
	return resp, err
}

// CommitAccountChange answers as the Hub does.
func (c *Calls) CommitAccountChange(ctx context.Context, req *leapmuxv1.CommitAccountChangeRequest) (*leapmuxv1.CommitAccountChangeResponse, error) {
	before := c.Hub.Head().Position
	resp, err := answer(c, Commit, req, func(tx store.Store) (*leapmuxv1.CommitAccountChangeResponse, error) {
		resp, _, err := store.CommitAccountChange(ctx, tx, c.caller(), req)
		return resp, err
	})
	if committed := resp.GetCommitted(); err == nil && committed.GetPosition() > before && c.Hub.OnCommit != nil {
		c.Hub.mu.Lock()
		objects := c.Hub.texts[req.GetChangeId()]
		c.Hub.mu.Unlock()
		c.Hub.OnCommit(c.WorkerID, req.GetChangeId(), objects, committed.GetCommittedAt().AsTime())
	}
	return resp, err
}

// PutAccountCopyPage answers as the Hub does.
func (c *Calls) PutAccountCopyPage(ctx context.Context, req *leapmuxv1.PutAccountCopyPageRequest) (*leapmuxv1.PutAccountCopyPageResponse, error) {
	return answer(c, PutPage, req, func(tx store.Store) (*leapmuxv1.PutAccountCopyPageResponse, error) {
		resp, _, err := store.PutAccountCopyPage(ctx, tx, c.caller(), req)
		return resp, err
	})
}

// GetAccountCopyPage answers as the Hub does.
func (c *Calls) GetAccountCopyPage(ctx context.Context, req *leapmuxv1.GetAccountCopyPageRequest) (*leapmuxv1.GetAccountCopyPageResponse, error) {
	resp, err := answer(c, GetPage, req, func(tx store.Store) (*leapmuxv1.GetAccountCopyPageResponse, error) {
		sealed, err := store.GetAccountCopyPage(ctx, tx, c.caller(), req.GetCopyId(), req.GetPage())
		return &leapmuxv1.GetAccountCopyPageResponse{Sealed: sealed}, err
	})
	if err == nil && c.TamperPage != nil {
		c.TamperPage(resp)
	}
	return resp, err
}

// RebuildAccountStore answers as the Hub does.
func (c *Calls) RebuildAccountStore(ctx context.Context, req *leapmuxv1.RebuildAccountStoreRequest) (*leapmuxv1.RebuildAccountStoreResponse, error) {
	resp, err := answer(c, Rebuild, req, func(tx store.Store) (*leapmuxv1.RebuildAccountStoreResponse, error) {
		rebuilt, _, err := store.RebuildAccountStore(ctx, tx, c.caller(), req)
		return &leapmuxv1.RebuildAccountStoreResponse{Rebuilt: rebuilt}, err
	})
	if err == nil && resp.GetRebuilt() && c.Hub.OnRebuild != nil {
		c.Hub.OnRebuild(c.WorkerID)
	}
	return resp, err
}
