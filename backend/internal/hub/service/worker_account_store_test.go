package service_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

// accountWorker is a registered Worker. With an open stream, it counts its nudges.
type accountWorker struct {
	env   *regKeyEnv
	id    string
	token string
	hash  seal.HistoryHash
	held  uint64

	mu     sync.Mutex
	nudges int
}

func newAccountWorker(t *testing.T, env *regKeyEnv) *accountWorker {
	t.Helper()
	_, token := registerSelfDeregisterableWorker(t, env, t.Context())
	worker, err := env.store.Workers().GetByAuthTokenHashIncludeDeleted(t.Context(), hubtestutil.TestSecretHasher().Hash(token))
	require.NoError(t, err)
	return &accountWorker{env: env, id: worker.ID, token: token}
}

// open registers the stream of the Worker, and returns the function that ends it.
func (w *accountWorker) open(t *testing.T) (end func()) {
	t.Helper()
	conn := workermgrtest.NewConnWithWrite(t, w.id, func(message *leapmuxv1.ConnectResponse) error {
		if message.GetAccountStoreNudge() != nil {
			w.mu.Lock()
			w.nudges++
			w.mu.Unlock()
		}
		return nil
	})
	_, err := w.env.wMgr.Register(conn)
	require.NoError(t, err)
	return func() { w.env.wMgr.Unregister(w.id, conn) }
}

// takeNudges returns the nudges since the last call.
func (w *accountWorker) takeNudges() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	count := w.nudges
	w.nudges = 0
	return count
}

// requireNudged waits until the stream wrote the nudge, and then forgets it.
func (w *accountWorker) requireNudged(t *testing.T, msg string) {
	t.Helper()
	require.Eventually(t, func() bool { return w.takeNudges() > 0 }, 10*time.Second, time.Millisecond, msg)
}

func (w *accountWorker) ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, info := connect.NewClientContext(t.Context())
	info.RequestHeader().Set("Authorization", "Bearer "+w.token)
	return ctx
}

func (w *accountWorker) position() *leapmuxv1.AccountStorePosition {
	return &leapmuxv1.AccountStorePosition{Position: w.held, HistoryHash: w.hash[:]}
}

// change is a valid change of one new object with a key for each Worker of the user.
func (w *accountWorker) change(t *testing.T, objectIDs ...string) *leapmuxv1.CommitAccountChangeRequest {
	t.Helper()
	sealed, _, err := seal.SealChange("user", "change", []byte("text"))
	require.NoError(t, err)
	req := &leapmuxv1.CommitAccountChangeRequest{ChangeId: id.Generate(), Held: w.position(), Sealed: sealed}
	for _, objectID := range objectIDs {
		req.Objects = append(req.Objects, &leapmuxv1.AccountChangeObject{ObjectId: objectID, Revision: 1})
	}
	snapshot, err := w.env.store.Workers().InventorySnapshot(t.Context(), userid.MustNew(w.env.adminID(t)))
	require.NoError(t, err)
	for _, workerID := range snapshot.WorkerIDs {
		req.Keys = append(req.Keys, &leapmuxv1.WrappedAccountKey{WorkerId: workerID, WrappedKey: wrappedChangeKey(t, workerID)})
	}
	return req
}

// receiverKeys are the public keys of a Worker that no test opens. One real key pair is
// enough, because the generation takes a moment.
var receiverKeys = sync.OnceValues(func() (*leapmuxv1.WorkerPublicKeys, error) {
	keypair, err := noise.GenerateCompositeKeypair()
	if err != nil {
		return nil, err
	}
	return workerkeys.Of(keypair)
})

func wrappedChangeKey(t *testing.T, workerID string) []byte {
	t.Helper()
	keys, err := receiverKeys()
	require.NoError(t, err)
	wrapped, err := seal.WrapChangeKey(keys, workerID, seal.PurposeAccountChange, "change", make([]byte, seal.ChangeKeySize))
	require.NoError(t, err)
	return wrapped
}

// read takes over every change.
func (w *accountWorker) read(t *testing.T) {
	t.Helper()
	for {
		resp, err := w.env.connectorClient.SyncAccountStore(w.ctx(t), &leapmuxv1.SyncAccountStoreRequest{Held: w.position()})
		require.NoError(t, err)
		require.NotNil(t, resp.GetChanges())
		for _, change := range resp.GetChanges().GetChanges() {
			w.held, w.hash = change.GetPosition(), seal.NextHistoryHash(w.hash, change.GetChangeId(), change.GetCommittedAt().AsTime())
		}
		if len(resp.GetChanges().GetChanges()) == 0 {
			return
		}
	}
}

func (w *accountWorker) write(t *testing.T) {
	t.Helper()
	resp, err := w.env.connectorClient.CommitAccountChange(w.ctx(t), w.change(t, "memory/"+id.Generate()))
	require.NoError(t, err)
	require.NotNil(t, resp.GetCommitted())
	w.read(t)
}

func TestAccountStoreCalls_NudgeTheWorkersThatMustAsk(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	first := newAccountWorker(t, env)
	first.open(t)
	second := newAccountWorker(t, env)
	second.open(t)
	first.requireNudged(t, "a new Worker is registered")
	third := newAccountWorker(t, env)
	endThird := third.open(t)
	first.requireNudged(t, "a new Worker is registered")
	second.requireNudged(t, "a new Worker is registered")
	workers := []*accountWorker{first, second, third}
	quiet := func(msg string, some ...*accountWorker) {
		t.Helper()
		for _, w := range some {
			assert.Zero(t, w.takeNudges(), msg)
		}
	}

	first.write(t)
	for _, w := range workers {
		w.requireNudged(t, "a change waits, also for the writer")
	}
	second.read(t)
	quiet("a confirmation concerns nobody else", workers...)

	conflict, err := env.connectorClient.CommitAccountChange(first.ctx(t), &leapmuxv1.CommitAccountChangeRequest{
		ChangeId: "refused", Held: first.position(), Sealed: first.change(t).GetSealed(), Keys: first.change(t).GetKeys(),
		Objects: []*leapmuxv1.AccountChangeObject{{ObjectId: "memory/new", Revision: 2}},
	})
	require.NoError(t, err)
	require.NotNil(t, conflict.GetConflict())
	quiet("a refused change", workers...)

	wait := func() *leapmuxv1.SyncAccountStoreResponse {
		resp, err := env.connectorClient.SyncAccountStore(third.ctx(t), &leapmuxv1.SyncAccountStoreRequest{Held: third.position(), NeedsCopy: true})
		require.NoError(t, err)
		return resp
	}
	require.NotNil(t, wait().GetWaitForCopy())
	first.requireNudged(t, "another Worker needs a copy")
	second.requireNudged(t, "another Worker needs a copy")
	wait()
	quiet("the same Worker still waits", workers...)

	envelopes, key, err := seal.SealCopy("user", "copy-1", [][]byte{[]byte("one"), []byte("two")})
	require.NoError(t, err)
	require.Len(t, key, seal.ChangeKeySize)
	wrapped := wrappedChangeKey(t, third.id)
	put := func(page uint32, wrappedKey []byte) *leapmuxv1.PutAccountCopyPageResponse {
		resp, err := env.connectorClient.PutAccountCopyPage(first.ctx(t), &leapmuxv1.PutAccountCopyPageRequest{
			ForWorkerId: third.id, CopyId: "copy-1", Held: first.position(), Page: page, Pages: 2, Sealed: envelopes[page-1], WrappedKey: wrappedKey,
		})
		require.NoError(t, err)
		return resp
	}
	require.NotNil(t, put(1, wrapped).GetStored())
	quiet("the copy is not complete", workers...)
	require.NotNil(t, put(2, nil).GetStored())
	third.requireNudged(t, "its copy is complete")
	quiet("only the receiver hears of it", first, second)
	offer := wait().GetCopy()
	require.NotNil(t, offer)
	assert.Equal(t, wrapped, offer.GetWrappedKey())
	page, err := env.connectorClient.GetAccountCopyPage(third.ctx(t), &leapmuxv1.GetAccountCopyPageRequest{CopyId: "copy-1", Page: 2})
	require.NoError(t, err)
	assert.Equal(t, envelopes[1], page.GetSealed())
	_, err = env.connectorClient.GetAccountCopyPage(third.ctx(t), &leapmuxv1.GetAccountCopyPageRequest{CopyId: "copy-1", Page: 3})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	hash := bytes.Repeat([]byte{5}, 32)
	first.held, first.hash = 9, seal.HistoryHash{9}
	rebuild := func(seen uint64) bool {
		resp, err := env.connectorClient.RebuildAccountStore(first.ctx(t), &leapmuxv1.RebuildAccountStoreRequest{
			Held: first.position(), Proposed: &leapmuxv1.AccountStorePosition{Position: 10, HistoryHash: hash}, SeenHeadPosition: seen,
		})
		require.NoError(t, err)
		return resp.GetRebuilt()
	}
	require.False(t, rebuild(0))
	quiet("a refused rebuild", workers...)
	require.True(t, rebuild(1))
	second.requireNudged(t, "the order started again")
	third.requireNudged(t, "the order started again")
	quiet("the Worker that started it knows it", first)

	// The Hub waits for an answer of a connected Worker, and this one has none.
	endThird()
	require.NoError(t, env.deregisterSelfCall(t, t.Context(), third.token))
	first.requireNudged(t, "a Worker is gone")
	second.requireNudged(t, "a Worker is gone")
}

func TestAccountStoreCalls_RefuseEachWrongForm(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	w := newAccountWorker(t, env)
	w.write(t)
	edit := func(change func(*leapmuxv1.CommitAccountChangeRequest)) error {
		req := w.change(t, "memory/a")
		change(req)
		_, err := env.connectorClient.CommitAccountChange(w.ctx(t), req)
		return err
	}
	objects := func(count int) []*leapmuxv1.AccountChangeObject {
		out := make([]*leapmuxv1.AccountChangeObject, count)
		for i := range out {
			out[i] = &leapmuxv1.AccountChangeObject{ObjectId: "memory/" + id.Generate(), Revision: 1}
		}
		return out
	}
	oneObject := func(objectID string, revision uint64) func(*leapmuxv1.CommitAccountChangeRequest) {
		return func(req *leapmuxv1.CommitAccountChangeRequest) {
			req.Objects = []*leapmuxv1.AccountChangeObject{{ObjectId: objectID, Revision: revision}}
		}
	}
	const secret = "a-value-that-no-error-may-quote"
	for name, change := range map[string]func(*leapmuxv1.CommitAccountChangeRequest){
		"an empty change ID":          func(req *leapmuxv1.CommitAccountChangeRequest) { req.ChangeId = "" },
		"a change ID with 65 letters": func(req *leapmuxv1.CommitAccountChangeRequest) { req.ChangeId = strings.Repeat("x", 65) },
		"a change ID with a slash":    func(req *leapmuxv1.CommitAccountChangeRequest) { req.ChangeId = "a/" + secret },
		"no object":                   func(req *leapmuxv1.CommitAccountChangeRequest) { req.Objects = nil },
		"too many objects": func(req *leapmuxv1.CommitAccountChangeRequest) {
			req.Objects = objects(contracts.MemoryLimitsObjectsPerChange + 1)
		},
		"one object twice":             func(req *leapmuxv1.CommitAccountChangeRequest) { req.Objects = append(req.Objects, req.Objects...) },
		"an object of another kind":    oneObject("tab/"+secret, 1),
		"an object without an ID":      oneObject("memory/", 1),
		"an object ID with 65 letters": oneObject("memory/"+strings.Repeat("x", 65), 1),
		"a channel without an ID":      oneObject(seal.MessagingChannelObjectPrefix, 1),
		"a channel with a nested ID":   oneObject(seal.MessagingChannelObjectPrefix+"nested/channel", 1),
		"a channel ID with 65 letters": oneObject(seal.MessagingChannelObjectPrefix+strings.Repeat("x", 65), 1),
		"the revision 0":               oneObject("memory/a", 0),
		"no position":                  func(req *leapmuxv1.CommitAccountChangeRequest) { req.Held = nil },
		"a hash with 31 bytes":         func(req *leapmuxv1.CommitAccountChangeRequest) { req.Held.HistoryHash = make([]byte, 31) },
		"no envelope":                  func(req *leapmuxv1.CommitAccountChangeRequest) { req.Sealed = nil },
		"an envelope of another format": func(req *leapmuxv1.CommitAccountChangeRequest) {
			req.Sealed = append([]byte(secret), make([]byte, 1024-len(secret))...)
		},
		"an envelope of a wrong size": func(req *leapmuxv1.CommitAccountChangeRequest) { req.Sealed = req.Sealed[:1023] },
		"a key of a wrong size":       func(req *leapmuxv1.CommitAccountChangeRequest) { req.Keys[0].WrappedKey = req.Keys[0].WrappedKey[1:] },
		"a key of another format":     func(req *leapmuxv1.CommitAccountChangeRequest) { req.Keys[0].WrappedKey[0] ^= 1 },
	} {
		err := edit(change)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "%s: %v", name, err)
		assert.NotContains(t, err.Error(), secret, name)
	}
	require.NoError(t, edit(func(req *leapmuxv1.CommitAccountChangeRequest) {
		req.Objects = objects(contracts.MemoryLimitsObjectsPerChange)
	}))

	page := func(change func(*leapmuxv1.PutAccountCopyPageRequest)) error {
		req := &leapmuxv1.PutAccountCopyPageRequest{ForWorkerId: "other", CopyId: "copy-1", Held: w.position(), Page: 1, Pages: 128, Sealed: w.change(t).GetSealed(), WrappedKey: wrappedChangeKey(t, "other")}
		change(req)
		_, err := env.connectorClient.PutAccountCopyPage(w.ctx(t), req)
		return err
	}
	require.NoError(t, page(func(*leapmuxv1.PutAccountCopyPageRequest) {}))
	for name, change := range map[string]func(*leapmuxv1.PutAccountCopyPageRequest){
		"129 pages":                  func(req *leapmuxv1.PutAccountCopyPageRequest) { req.Pages = 129 },
		"no page":                    func(req *leapmuxv1.PutAccountCopyPageRequest) { req.Pages = 0 },
		"page 0":                     func(req *leapmuxv1.PutAccountCopyPageRequest) { req.Page = 0 },
		"a page after the last one":  func(req *leapmuxv1.PutAccountCopyPageRequest) { req.Page = 129 },
		"a wrong copy ID":            func(req *leapmuxv1.PutAccountCopyPageRequest) { req.CopyId = "a b" },
		"a first page without a key": func(req *leapmuxv1.PutAccountCopyPageRequest) { req.WrappedKey = nil },
		"a page of a wrong size":     func(req *leapmuxv1.PutAccountCopyPageRequest) { req.Sealed = make([]byte, 3<<10) },
		"a page above 2 MiB":         func(req *leapmuxv1.PutAccountCopyPageRequest) { req.Sealed = make([]byte, 4<<20) },
	} {
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(page(change)), name)
	}

	for name, req := range map[string]*leapmuxv1.SyncAccountStoreRequest{
		"no position":           {},
		"a wrong proposed hash": {Held: w.position(), Proposed: &leapmuxv1.AccountStorePosition{Position: 1}},
		"a wrong refused copy":  {Held: w.position(), RefusedCopyId: "a/b"},
		"a wrong workspace":     {Held: w.position(), UntitledWorkspaceIds: []string{"a/b"}},
		"an empty workspace":    {Held: w.position(), UntitledWorkspaceIds: []string{""}},
	} {
		_, err := env.connectorClient.SyncAccountStore(w.ctx(t), req)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), name)
	}
	for name, req := range map[string]*leapmuxv1.RebuildAccountStoreRequest{
		"no proposal":     {Held: w.position()},
		"no position":     {Proposed: w.position()},
		"a wrong object":  {Held: w.position(), Proposed: w.position(), Objects: []*leapmuxv1.AccountChangeObject{{ObjectId: "a", Revision: 1}}},
		"an object twice": {Held: w.position(), Proposed: w.position(), Objects: slices.Repeat([]*leapmuxv1.AccountChangeObject{{ObjectId: "memory/a", Revision: 1}}, 2)},
	} {
		_, err := env.connectorClient.RebuildAccountStore(w.ctx(t), req)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), name)
	}
}

func TestAccountStoreCalls_CommitAndSyncMessagingChannel(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	writer := newAccountWorker(t, env)
	reader := newAccountWorker(t, env)
	req := writer.change(t, seal.MessagingChannelObjectPrefix+"channel-1")
	resp, err := env.connectorClient.CommitAccountChange(writer.ctx(t), req)
	require.NoError(t, err)
	require.NotNil(t, resp.GetCommitted())

	sync, err := env.connectorClient.SyncAccountStore(reader.ctx(t), &leapmuxv1.SyncAccountStoreRequest{Held: reader.position()})
	require.NoError(t, err)
	changes := sync.GetChanges().GetChanges()
	require.Len(t, changes, 1)
	assert.Equal(t, req.GetChangeId(), changes[0].GetChangeId())
	assert.Equal(t, req.GetSealed(), changes[0].GetSealed())
}

func TestAccountStoreCalls_NeedTheTokenOfAnActiveWorker(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	w := newAccountWorker(t, env)
	valid := w.change(t, "memory/a")
	require.NoError(t, env.deregisterSelfCall(t, t.Context(), w.token))
	for name, token := range map[string]string{"a removed Worker": w.token, "an unknown token": "unknown", "no token": ""} {
		caller := &accountWorker{env: env, token: token}
		client := env.connectorClient
		calls := map[string]error{}
		_, calls["sync"] = client.SyncAccountStore(caller.ctx(t), &leapmuxv1.SyncAccountStoreRequest{Held: caller.position()})
		_, calls["commit"] = client.CommitAccountChange(caller.ctx(t), valid)
		_, calls["put"] = client.PutAccountCopyPage(caller.ctx(t), &leapmuxv1.PutAccountCopyPageRequest{})
		_, calls["get"] = client.GetAccountCopyPage(caller.ctx(t), &leapmuxv1.GetAccountCopyPageRequest{})
		_, calls["rebuild"] = client.RebuildAccountStore(caller.ctx(t), &leapmuxv1.RebuildAccountStoreRequest{})
		for call, err := range calls {
			assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "%s: %s", name, call)
		}
	}
}

// accountCopyReason returns the reason in the detail of a refusal.
func accountCopyReason(t *testing.T, err error) leapmuxv1.RpcErrorReason {
	t.Helper()
	connectErr, ok := errors.AsType[*connect.Error](err)
	require.True(t, ok, "%v", err)
	for _, detail := range connectErr.Details() {
		if detail.Type == "leapmux.v1.RpcError" {
			var refusal leapmuxv1.RpcError
			require.NoError(t, proto.Unmarshal(detail.Value, &refusal))
			return refusal.GetReason()
		}
	}
	return leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED
}

func requireLastCopyRefusal(t *testing.T, st store.Store, workerID string, err error) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_LAST_ACCOUNT_COPY, accountCopyReason(t, err))
	_, err = st.Workers().GetByID(t.Context(), workerID)
	require.NoError(t, err, "a refusal removes nothing")
}

func TestDeregisterWorker_AsksBeforeItRemovesTheOnlyCopy(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	token := env.login(t, "admin", "admin123")
	w := newAccountWorker(t, env)
	w.write(t)
	deregister := func(accept bool) error {
		_, err := env.mgmtClient.DeregisterWorker(authedReq(t.Context(), &leapmuxv1.DeregisterWorkerRequest{WorkerId: w.id, AcceptLastCopy: accept}, token))
		return err
	}
	requireLastCopyRefusal(t, env.store, w.id, deregister(false))
	require.NoError(t, deregister(true))
	_, err := env.store.Workers().GetByID(t.Context(), w.id)
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestDeregisterSelf_AsksBeforeItRemovesTheOnlyCopy(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	first, second := newAccountWorker(t, env), newAccountWorker(t, env)
	first.write(t)
	second.read(t)
	require.NoError(t, env.deregisterSelfCall(t, t.Context(), first.token), "the other one has everything")
	_, err := env.connectorClient.DeregisterSelf(second.ctx(t), &leapmuxv1.DeregisterSelfRequest{})
	requireLastCopyRefusal(t, env.store, second.id, err)
	_, err = env.connectorClient.DeregisterSelf(second.ctx(t), &leapmuxv1.DeregisterSelfRequest{AcceptLastCopy: true})
	require.NoError(t, err)
}

func TestAdminDeregisterWorker_AsksBeforeItRemovesTheOnlyCopy(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	owner := storetest.SeedUser(t, env.st, "last-copy-owner")
	worker := storetest.SeedWorker(t, env.st, owner.ID)
	storetest.SeedAccountChange(t, env.st, owner.ID, worker.ID, "workspace/a", time.Now())
	deregister := func(accept bool) error {
		_, err := env.client.DeregisterWorker(authedReq(t.Context(), &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{Id: worker.ID, AcceptLastCopy: accept}, env.token))
		return err
	}
	requireLastCopyRefusal(t, env.st, worker.ID, deregister(false))
	require.NoError(t, deregister(true))
}
