package service_test

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

type accountKeyNudges struct {
	mu  sync.Mutex
	ids []string
}

func (n *accountKeyNudges) NudgeAccountKey(workerID string) {
	n.mu.Lock()
	n.ids = append(n.ids, workerID)
	n.mu.Unlock()
}

func (n *accountKeyNudges) take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	ids := n.ids
	n.ids = nil
	return ids
}

type accountKeyEnv struct {
	st       store.Store
	owner    userid.UserID
	workerA  string
	workerB  string
	nudges   *accountKeyNudges
	svc      *service.AccountKeyService
	events   <-chan syncbus.Notification
	ownerCtx context.Context
}

func newAccountKeyEnv(t *testing.T, username string) accountKeyEnv {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, username)
	owner := userid.MustNew(user.ID)
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	events, unsubscribe := broadcaster.Subscribe(t.Context(), owner, false)
	t.Cleanup(unsubscribe)
	nudges := &accountKeyNudges{}
	return accountKeyEnv{
		st: st, owner: owner,
		workerA: storetest.SeedWorker(t, st, user.ID).ID, workerB: storetest.SeedWorker(t, st, user.ID).ID,
		nudges: nudges, svc: service.NewAccountKeyService(st, nudges, broadcaster), events: events,
		ownerCtx: auth.WithUser(t.Context(), &auth.UserInfo{ID: owner}),
	}
}

// requireAnnounced checks the effects of one committed write: each Worker of the
// request is nudged, and the clients of the user learn of the change.
func (e accountKeyEnv) requireAnnounced(t *testing.T, workerIDs ...string) {
	t.Helper()
	assert.ElementsMatch(t, workerIDs, e.nudges.take())
	select {
	case note := <-e.events:
		assert.NotZero(t, note.AccountDomains&syncbus.AccountDomainKeyring)
	default:
		t.Fatal("the clients of the user must learn of the change")
	}
}

func (e accountKeyEnv) requireSilent(t *testing.T, name string) {
	t.Helper()
	assert.Empty(t, e.nudges.take(), name)
	select {
	case note := <-e.events:
		t.Fatalf("%s: a refused write must announce nothing: %+v", name, note)
	default:
	}
}

func (e accountKeyEnv) envelopes(t *testing.T, workerID string) [][]byte {
	t.Helper()
	rows, err := e.st.AccountKeys().ListEnvelopes(t.Context(), e.owner, workerID)
	require.NoError(t, err)
	return store.MapSlice(rows, func(row store.WorkerSealedAccountKey) []byte { return row.SealedKeyring })
}

// sealedAccountKey seals a payload to a Worker. The Hub cannot open it, so the payload
// is not a real keyring.
func sealedAccountKey(t *testing.T, workerID string) *leapmuxv1.WorkerSealedAccountKey {
	t.Helper()
	envelope, err := seal.SealHybrid(workerkeystest.Keys(workerkeystest.SeededWorkerFill), workerID, seal.PurposeAccountKeyring, []byte("keyring"))
	require.NoError(t, err)
	return &leapmuxv1.WorkerSealedAccountKey{WorkerId: workerID, SealedKeyring: envelope}
}

func keyFingerprint(digit string) string { return strings.Repeat(digit, 64) }

func TestAccountKeyHeadAdvancesThroughTheService(t *testing.T) {
	t.Parallel()
	e := newAccountKeyEnv(t, "advance")
	head, err := e.svc.GetAccountKeyHead(e.ownerCtx, &leapmuxv1.GetAccountKeyHeadRequest{})
	require.NoError(t, err)
	assert.Nil(t, head.GetHead(), "no client created a key")
	assert.Empty(t, head.GetWorkerIdsWithoutKey())

	first, err := e.svc.AdvanceAccountKeyEpoch(e.ownerCtx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
		KeyFingerprint: keyFingerprint("1"), WorkerKeys: []*leapmuxv1.WorkerSealedAccountKey{sealedAccountKey(t, e.workerA)},
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, first.GetHead().GetCurrentEpoch())
	assert.Equal(t, keyFingerprint("1"), first.GetHead().GetKeyFingerprint())
	assert.False(t, first.GetHead().GetRotationRequired())
	e.requireAnnounced(t, e.workerA)

	head, err = e.svc.GetAccountKeyHead(e.ownerCtx, &leapmuxv1.GetAccountKeyHeadRequest{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, head.GetHead().GetCurrentEpoch())
	assert.Equal(t, []string{e.workerB}, head.GetWorkerIdsWithoutKey())

	put := &leapmuxv1.PutWorkerSealedAccountKeysRequest{
		ExpectedEpoch: 1, ExpectedKeyFingerprint: keyFingerprint("1"), WorkerKeys: []*leapmuxv1.WorkerSealedAccountKey{sealedAccountKey(t, e.workerB)},
	}
	_, err = e.svc.PutWorkerSealedAccountKeys(e.ownerCtx, put)
	require.NoError(t, err)
	e.requireAnnounced(t, e.workerB)
	head, err = e.svc.GetAccountKeyHead(e.ownerCtx, &leapmuxv1.GetAccountKeyHeadRequest{})
	require.NoError(t, err)
	assert.Empty(t, head.GetWorkerIdsWithoutKey())

	replacement := sealedAccountKey(t, e.workerB)
	put.WorkerKeys = []*leapmuxv1.WorkerSealedAccountKey{replacement}
	_, err = e.svc.PutWorkerSealedAccountKeys(e.ownerCtx, put)
	require.NoError(t, err)
	e.requireAnnounced(t, e.workerB)
	assert.Equal(t, [][]byte{replacement.GetSealedKeyring()}, e.envelopes(t, e.workerB), "the second envelope replaces the first one")
	assert.Len(t, e.envelopes(t, e.workerA), 1, "a put writes only the given envelopes")

	next, err := e.svc.AdvanceAccountKeyEpoch(e.ownerCtx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
		ExpectedEpoch: 1, ExpectedKeyFingerprint: keyFingerprint("1"), KeyFingerprint: keyFingerprint("2"),
		WorkerKeys: []*leapmuxv1.WorkerSealedAccountKey{sealedAccountKey(t, e.workerA), sealedAccountKey(t, e.workerB)},
	})
	require.NoError(t, err)
	assert.EqualValues(t, 2, next.GetHead().GetCurrentEpoch())
	e.requireAnnounced(t, e.workerA, e.workerB)

	started, err := e.svc.AdvanceAccountKeyEpoch(e.ownerCtx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
		ExpectedEpoch: 2, ExpectedKeyFingerprint: keyFingerprint("2"), KeyFingerprint: keyFingerprint("3"), StartOver: true,
	})
	require.NoError(t, err, "Start Over needs no Worker")
	assert.EqualValues(t, 3, started.GetHead().GetCurrentEpoch())
	e.requireAnnounced(t)
	assert.Len(t, e.envelopes(t, e.workerA), 1, "the envelope of the earlier line stays")
}

func TestAccountKeyWritesRefuseADelegationToken(t *testing.T) {
	t.Parallel()
	e := newAccountKeyEnv(t, "delegated-key")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: e.owner, Credential: auth.DelegationCredential("test-delegation", "worker-mint")})
	_, err := e.svc.AdvanceAccountKeyEpoch(ctx, &leapmuxv1.AdvanceAccountKeyEpochRequest{KeyFingerprint: keyFingerprint("1")})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = e.svc.PutWorkerSealedAccountKeys(ctx, &leapmuxv1.PutWorkerSealedAccountKeysRequest{
		WorkerKeys: []*leapmuxv1.WorkerSealedAccountKey{sealedAccountKey(t, e.workerA)},
	})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	e.requireSilent(t, "a delegation token")
	_, err = e.st.AccountKeys().GetHead(t.Context(), e.owner)
	require.ErrorIs(t, err, store.ErrNotFound)

	_, err = e.svc.GetAccountKeyHead(t.Context(), &leapmuxv1.GetAccountKeyHeadRequest{})
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestAccountKeyWritesAreRefusedWhole(t *testing.T) {
	t.Parallel()
	e := newAccountKeyEnv(t, "refused-key")
	foreign := storetest.SeedWorker(t, e.st, storetest.SeedUser(t, e.st, "refused-key-other").ID).ID
	removed := storetest.SeedWorker(t, e.st, e.owner.String()).ID
	require.NoError(t, e.st.Workers().MarkDeleted(t.Context(), removed))
	created := sealedAccountKey(t, e.workerA)
	_, err := e.svc.AdvanceAccountKeyEpoch(e.ownerCtx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
		KeyFingerprint: keyFingerprint("1"), WorkerKeys: []*leapmuxv1.WorkerSealedAccountKey{created},
	})
	require.NoError(t, err)
	e.requireAnnounced(t, e.workerA)

	good := func() *leapmuxv1.WorkerSealedAccountKey { return sealedAccountKey(t, e.workerB) }
	flipped := func(change func([]byte) []byte) *leapmuxv1.WorkerSealedAccountKey {
		key := sealedAccountKey(t, e.workerA)
		key.SealedKeyring = change(bytes.Clone(key.GetSealedKeyring()))
		return key
	}
	for name, tc := range map[string]struct {
		keys        []*leapmuxv1.WorkerSealedAccountKey
		epoch       uint32
		fingerprint string
		want        connect.Code
	}{
		"a wrong magic":            {[]*leapmuxv1.WorkerSealedAccountKey{good(), flipped(func(b []byte) []byte { b[0] = 'X'; return b })}, 1, keyFingerprint("1"), connect.CodeInvalidArgument},
		"a truncated envelope":     {[]*leapmuxv1.WorkerSealedAccountKey{good(), flipped(func(b []byte) []byte { return b[:1700] })}, 1, keyFingerprint("1"), connect.CodeInvalidArgument},
		"an empty envelope":        {[]*leapmuxv1.WorkerSealedAccountKey{good(), {WorkerId: e.workerA}}, 1, keyFingerprint("1"), connect.CodeInvalidArgument},
		"no Worker ID":             {[]*leapmuxv1.WorkerSealedAccountKey{good(), {SealedKeyring: created.GetSealedKeyring()}}, 1, keyFingerprint("1"), connect.CodeInvalidArgument},
		"one Worker twice":         {[]*leapmuxv1.WorkerSealedAccountKey{good(), good()}, 1, keyFingerprint("1"), connect.CodeInvalidArgument},
		"a Worker of another user": {[]*leapmuxv1.WorkerSealedAccountKey{good(), sealedAccountKey(t, foreign)}, 1, keyFingerprint("1"), connect.CodeNotFound},
		"a removed Worker":         {[]*leapmuxv1.WorkerSealedAccountKey{good(), sealedAccountKey(t, removed)}, 1, keyFingerprint("1"), connect.CodeNotFound},
		"an old epoch":             {[]*leapmuxv1.WorkerSealedAccountKey{good()}, 0, "", connect.CodeAborted},
		"another fingerprint":      {[]*leapmuxv1.WorkerSealedAccountKey{good()}, 1, keyFingerprint("9"), connect.CodeAborted},
	} {
		_, err := e.svc.AdvanceAccountKeyEpoch(e.ownerCtx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
			ExpectedEpoch: tc.epoch, ExpectedKeyFingerprint: tc.fingerprint, KeyFingerprint: keyFingerprint("2"), WorkerKeys: tc.keys,
		})
		require.Equal(t, tc.want, connect.CodeOf(err), "advance: %s", name)
		_, err = e.svc.PutWorkerSealedAccountKeys(e.ownerCtx, &leapmuxv1.PutWorkerSealedAccountKeysRequest{
			ExpectedEpoch: tc.epoch, ExpectedKeyFingerprint: tc.fingerprint, WorkerKeys: tc.keys,
		})
		require.Equal(t, tc.want, connect.CodeOf(err), "put: %s", name)
		e.requireSilent(t, name)
		assert.Empty(t, e.envelopes(t, e.workerB), name)
	}
	for name, fingerprint := range map[string]string{
		"empty": "", "short": "abcd", "uppercase": strings.Repeat("A", 64), "no hexadecimal": strings.Repeat("g", 64),
	} {
		_, err := e.svc.AdvanceAccountKeyEpoch(e.ownerCtx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
			ExpectedEpoch: 1, ExpectedKeyFingerprint: keyFingerprint("1"), KeyFingerprint: fingerprint,
			WorkerKeys: []*leapmuxv1.WorkerSealedAccountKey{good()},
		})
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "a new fingerprint: %s", name)
	}
	_, err = e.svc.AdvanceAccountKeyEpoch(e.ownerCtx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
		ExpectedEpoch: 1, ExpectedKeyFingerprint: keyFingerprint("1"), KeyFingerprint: keyFingerprint("2"),
	})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "no other device could get the new key")
	e.requireSilent(t, "an advance that is refused")

	head, err := e.st.AccountKeys().GetHead(t.Context(), e.owner)
	require.NoError(t, err)
	assert.EqualValues(t, 1, head.CurrentEpoch)
	assert.Equal(t, [][]byte{created.GetSealedKeyring()}, e.envelopes(t, e.workerA))
}

func TestReconcileNudgerSendsTheAccountKeyNudge(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	workers := workermgr.New(service.NewWorkerReachAuthorizer(st))
	sent := make(chan *leapmuxv1.ConnectResponse, 4)
	conn := workermgrtest.NewConnWithWrite(t, "worker-1", func(message *leapmuxv1.ConnectResponse) error {
		sent <- message
		return nil
	})
	_, err := workers.Register(conn)
	require.NoError(t, err)
	nudger := service.NewReconcileNudger(workers, nil)
	nudger.NudgeAccountKey("an-offline-worker")
	nudger.NudgeAccountKey("")
	(*service.ReconcileNudger)(nil).NudgeAccountKey("worker-1")
	nudger.NudgeAccountKey("worker-1")
	select {
	case message := <-sent:
		require.NotNil(t, message.GetAccountKeyNudge())
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the connected Worker got no nudge")
	}
	nudger.NudgeReconcile("worker-1")
	select {
	case message := <-sent:
		require.NotNil(t, message.GetReconcileNudge())
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the connected Worker got no reconcile nudge")
	}
}

// requireRotationAfter creates an account key with one envelope for workerID, runs
// remove, and checks that the envelope is gone and that the owner needs a new key.
func requireRotationAfter(t *testing.T, st store.Store, owner userid.UserID, workerID string, remove func()) {
	t.Helper()
	require.NoError(t, st.RunInTransaction(t.Context(), func(tx store.Store) error {
		_, err := store.AdvanceAccountKey(t.Context(), tx, store.AccountKeyAdvance{
			UserID: owner, KeyFingerprint: keyFingerprint("1"),
			Envelopes: []store.WorkerEnvelope{{WorkerID: workerID, SealedKeyring: sealedAccountKey(t, workerID).GetSealedKeyring()}},
		})
		return err
	}))
	remove()
	head, err := st.AccountKeys().GetHead(t.Context(), owner)
	require.NoError(t, err)
	assert.True(t, head.RotationRequired, "the removed Worker can hold the current key")
	envelopes, err := st.AccountKeys().ListEnvelopes(t.Context(), owner, workerID)
	require.NoError(t, err)
	assert.Empty(t, envelopes)
}

func TestWorkerReadsItsOwnSealedAccountKeys(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	_, token := registerSelfDeregisterableWorker(t, env, t.Context())
	worker, err := env.store.Workers().GetByAuthTokenHashIncludeDeleted(t.Context(), hubtestutil.TestSecretHasher().Hash(token))
	require.NoError(t, err)
	owner := userid.MustNew(worker.RegisteredBy)
	other := storetest.SeedWorker(t, env.store, worker.RegisteredBy)
	call := func(token string) ([][]byte, error) {
		ctx, info := connect.NewClientContext(t.Context())
		if token != "" {
			info.RequestHeader().Set("Authorization", "Bearer "+token)
		}
		resp, err := env.connectorClient.GetMySealedAccountKey(ctx, &leapmuxv1.GetMySealedAccountKeyRequest{})
		return resp.GetSealedKeyrings(), err
	}
	got, err := call(token)
	require.NoError(t, err)
	assert.Empty(t, got, "no client sealed a key for this Worker")

	first, second := sealedAccountKey(t, worker.ID).GetSealedKeyring(), sealedAccountKey(t, worker.ID).GetSealedKeyring()
	advance := func(epoch uint32, expected, next string, envelope []byte) {
		require.NoError(t, env.store.RunInTransaction(t.Context(), func(tx store.Store) error {
			_, err := store.AdvanceAccountKey(t.Context(), tx, store.AccountKeyAdvance{
				UserID: owner, ExpectedEpoch: epoch, ExpectedKeyFingerprint: expected, KeyFingerprint: next, StartOver: true,
				Envelopes: []store.WorkerEnvelope{
					{WorkerID: worker.ID, SealedKeyring: envelope},
					{WorkerID: other.ID, SealedKeyring: sealedAccountKey(t, other.ID).GetSealedKeyring()},
				},
			})
			return err
		}))
	}
	advance(0, "", keyFingerprint("1"), first)
	advance(1, keyFingerprint("1"), keyFingerprint("2"), second)
	got, err = call(token)
	require.NoError(t, err)
	assert.Equal(t, [][]byte{first, second}, got, "only its own envelopes, the oldest epoch first")

	_, err = call("")
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = call("no-such-token")
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestGetWorkerPublicKeysAnswersForAnOfflineWorker(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	token := env.login(t, hubtestutil.TestAdminUsername, hubtestutil.TestAdminPassword)
	worker := storetest.SeedWorker(t, env.store, env.adminID(t))
	require.False(t, env.wMgr.OnlineForTrustedPath(worker.ID))
	resp, err := env.mgmtClient.GetWorkerPublicKeys(authedReq(t.Context(), &leapmuxv1.GetWorkerPublicKeysRequest{WorkerId: worker.ID}, token))
	require.NoError(t, err)
	want := workerkeystest.Keys(workerkeystest.SeededWorkerFill)
	assert.Equal(t, want.GetP521(), resp.GetPublicKeys().GetP521())
	assert.Equal(t, want.GetMlkem(), resp.GetPublicKeys().GetMlkem())
	assert.Equal(t, want.GetSlhdsa(), resp.GetPublicKeys().GetSlhdsa())

	foreign := storetest.SeedWorker(t, env.store, storetest.SeedUser(t, env.store, "keys-other").ID)
	require.NoError(t, env.store.Workers().MarkDeleted(t.Context(), worker.ID))
	for name, workerID := range map[string]string{"a Worker of another user": foreign.ID, "a removed Worker": worker.ID, "an empty ID": ""} {
		_, err := env.mgmtClient.GetWorkerPublicKeys(authedReq(t.Context(), &leapmuxv1.GetWorkerPublicKeysRequest{WorkerId: workerID}, token))
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(err), name)
	}
}

func TestWorkerManagementDeregistrationRequiresANewAccountKey(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	token := env.login(t, hubtestutil.TestAdminUsername, hubtestutil.TestAdminPassword)
	owner := userid.MustNew(env.adminID(t))
	worker := storetest.SeedWorker(t, env.store, owner.String())
	events := env.subscribeUserEvents(t, owner.String())
	requireRotationAfter(t, env.store, owner, worker.ID, func() {
		_, err := env.mgmtClient.DeregisterWorker(authedReq(t.Context(), &leapmuxv1.DeregisterWorkerRequest{WorkerId: worker.ID}, token))
		require.NoError(t, err)
	})
	note := <-events
	assert.NotZero(t, note.AccountDomains&syncbus.AccountDomainKeyring)
}
