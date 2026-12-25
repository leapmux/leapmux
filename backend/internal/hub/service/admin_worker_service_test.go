package service_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
	"google.golang.org/protobuf/proto"
)

type adminWorkerEnv struct {
	client   leapmuxv1connect.AdminWorkerServiceClient
	st       store.Store
	token    string
	userID   string
	presence *fakeWorkerPresence
}

// fakeWorkerPresence answers the admin service's one registry question from a set
// the test controls. No Worker is online unless the test says so.
type fakeWorkerPresence struct {
	online map[string]bool
}

func (f *fakeWorkerPresence) OnlineForTrustedPath(workerID string) bool {
	return f.online[workerID]
}

func setupAdminWorkerTest(t *testing.T) *adminWorkerEnv {
	t.Helper()
	return setupAdminWorkerTestWith(t, &fakeWorkerPresence{online: map[string]bool{}})
}

// setupAdminWorkerTestWith is setupAdminWorkerTest with the registry the test
// controls, for the bundled-Worker guard.
func setupAdminWorkerTestWith(t *testing.T, presence *fakeWorkerPresence) *adminWorkerEnv {
	t.Helper()

	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(context.Background()))

	hash, err := password.Hash("adminpass123")
	require.NoError(t, err)
	admin, err := service.CreateUser(context.Background(), st, service.CreateUserParams{
		Username:              "admin",
		PasswordHash:          hash,
		DisplayName:           "Admin",
		FirstCredentialExempt: true,
		IsAdmin:               true,
	})
	require.NoError(t, err)
	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "admin", "adminpass123", auth.DefaultSessionDuration)
	// Every AdminWorkerService procedure now needs the elevation window.
	hubtestutil.ElevateSession(t, st, hubtestutil.SessionIDFromCookie(t, session.Token), admin.ID)

	mux := http.NewServeMux()
	// A real effects value over a real delegation-scope cache. The notifier
	// needs a worker manager and the workers-changed notification needs a CRDT
	// registry, and this harness builds neither; Apply skips the effects it
	// was not given.
	effects := service.NewWorkerDeregisterEffects(auth.NewDelegationScopeCache(st), nil, nil)
	interceptor, _ := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterAdminWorkerServiceHandler(connectServer,
		service.NewAdminWorkerService(st, presence, effects))
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewUnstartedServer(mux)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	return &adminWorkerEnv{
		client:   leapmuxv1connect.NewAdminWorkerServiceClient(connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL, connecthttp.WithReadMaxBytes(0), connecthttp.WithGRPC()))),
		st:       st,
		token:    session.Token,
		userID:   admin.ID,
		presence: presence,
	}
}

func TestAdminWorkerService_DeregisterAndGet(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	_, err := env.client.GetWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceGetWorkerRequest{}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "id is required")

	_, err = env.client.DeregisterWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = env.client.DeregisterWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{
		Id: "missing",
	}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "not found or not active")

	// A filter that is present but selects nothing is a malformed request,
	// not "every owner": only an ABSENT selector lists every owner.
	_, err = env.client.ListWorkers(authedReq(ctx, &leapmuxv1.AdminWorkerServiceListWorkersRequest{
		User: &leapmuxv1.UserSelector{},
	}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "selects no id or username")

	worker := storetest.SeedWorker(t, env.st, env.userID)

	got, err := env.client.GetWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceGetWorkerRequest{
		Id: worker.ID,
	}, env.token))
	require.NoError(t, err)
	assert.Equal(t, worker.ID, got.GetWorker().GetId())
	assert.Equal(t, "admin", got.GetWorker().GetOwnerUsername())

	_, err = env.client.DeregisterWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{
		Id: worker.ID,
	}, env.token))
	require.NoError(t, err)

	got, err = env.client.GetWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceGetWorkerRequest{
		Id: worker.ID,
	}, env.token))
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorkerStatus_WORKER_STATUS_DELETED, got.GetWorker().GetStatus())
	assert.Equal(t, "admin", got.GetWorker().GetOwnerUsername())

	_, err = env.client.DeregisterWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{
		Id: worker.ID,
	}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// expiredRegistrationKeys is the backlog the drain case seeds. It is larger
// than the purge query's own batch (LIMIT 1000 in every dialect), so the
// handler MUST take more than one pass to clear it. A correct loop and a
// loop that stops after the first short page drain a one-batch backlog
// identically, so such a backlog cannot pin the drain at all.
//
// The number is coupled to that LIMIT, and it is the weaker half of the
// coverage on purpose: it is what exercises the REAL query, while
// TestPurgeExpiredRegistrationKeysDrainsUntilAPassDeletesNothing pins the
// stop rule itself through a seam and needs no copy of the batch size.
const expiredRegistrationKeys = 1001

// TestAdminWorkerService_PurgeExpiredRegistrationKeysDrainsEveryBatch pins
// the drain against the real query. The loop used to break on a page
// shorter than a hardcoded 1000, a second copy of the query's own LIMIT:
// change the SQL and the purge silently stops after one page, leaving a
// backlog nothing reports. The shared helper ends on a pass that deletes
// NOTHING, which needs no copy of that number.
func TestAdminWorkerService_PurgeExpiredRegistrationKeysDrainsEveryBatch(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	expired := time.Now().UTC().Add(-time.Hour)
	for range expiredRegistrationKeys {
		require.NoError(t, env.st.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{KeyHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
			ID:        id.Generate(),
			CreatedBy: userid.MustNew(env.userID),
			ExpiresAt: expired,
		}))
	}
	// A live key the purge must leave alone: the drain is not "delete every
	// registration key until none is left".
	liveKey := id.Generate()
	require.NoError(t, env.st.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{KeyHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		ID:        liveKey,
		CreatedBy: userid.MustNew(env.userID),
		ExpiresAt: time.Now().UTC().Add(time.Hour),
	}))

	got, err := env.client.PurgeExpiredRegistrationKeys(authedReq(ctx,
		&leapmuxv1.PurgeExpiredRegistrationKeysRequest{}, env.token))
	require.NoError(t, err)
	assert.Equal(t, int64(expiredRegistrationKeys), got.GetPurged(),
		"a backlog larger than one batch is cleared in one call")

	// The backlog is gone from the table, not merely counted as gone.
	remaining, err := env.client.ListRegistrationKeys(authedReq(ctx, &leapmuxv1.ListRegistrationKeysRequest{
		IncludeExpired: true,
	}, env.token))
	require.NoError(t, err)
	require.Len(t, remaining.GetKeys(), 1)
	assert.Equal(t, liveKey, remaining.GetKeys()[0].GetId(), "an unexpired key survives the purge")

	// Idempotent: a second call finds nothing and reports zero.
	got, err = env.client.PurgeExpiredRegistrationKeys(authedReq(ctx,
		&leapmuxv1.PurgeExpiredRegistrationKeysRequest{}, env.token))
	require.NoError(t, err)
	assert.Zero(t, got.GetPurged())
}

// TestAdminWorkerService_ListRegistrationKeysPagesThroughEveryKey pins the
// page wiring of the key listing: the limit caps one reply, the cursor reaches
// the rest, the final page states that no rows remain, and a malformed cursor
// is the caller's to fix.
func TestAdminWorkerService_ListRegistrationKeysPagesThroughEveryKey(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	var seeded []string
	for range 3 {
		keyID := id.Generate()
		require.NoError(t, env.st.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{KeyHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
			ID:        keyID,
			CreatedBy: userid.MustNew(env.userID),
			ExpiresAt: time.Now().UTC().Add(time.Hour),
		}))
		seeded = append(seeded, keyID)
	}
	list := func(page *leapmuxv1.PageRequest) (*leapmuxv1.ListRegistrationKeysResponse, error) {
		return env.client.ListRegistrationKeys(authedReq(ctx, &leapmuxv1.ListRegistrationKeysRequest{Page: page}, env.token))
	}

	first, err := list(&leapmuxv1.PageRequest{Limit: 2})
	require.NoError(t, err)
	require.Len(t, first.GetKeys(), 2, "the limit caps one page")
	require.NotEmpty(t, first.GetPage().GetNextCursor(), "a full page states where the next one starts")

	last, err := list(&leapmuxv1.PageRequest{Limit: 2, Cursor: first.GetPage().GetNextCursor()})
	require.NoError(t, err)
	require.Len(t, last.GetKeys(), 1)
	assert.Empty(t, last.GetPage().GetNextCursor(), "the final page states that no rows remain")

	var listed []string
	for _, k := range append(first.GetKeys(), last.GetKeys()...) {
		listed = append(listed, k.GetId())
		assert.Equal(t, "admin", k.GetCreatorUsername())
	}
	assert.ElementsMatch(t, seeded, listed, "the pages hold every key once")

	_, err = list(&leapmuxv1.PageRequest{Cursor: "not-a-cursor"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestAdminWorkerService_ListRegistrationKeysCarriesNoKey(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	token := env.login(t, hubtestutil.TestAdminUsername, hubtestutil.TestAdminPassword)
	// The AdminWorkerService listing below now needs the elevation window.
	hubtestutil.ElevateSession(t, env.store, hubtestutil.SessionIDFromCookie(t, token), env.adminID(t))
	key, err := env.mgmtClient.CreateRegistrationKey(authedReq(t.Context(), &leapmuxv1.CreateRegistrationKeyRequest{}, token))
	require.NoError(t, err)
	mux := http.NewServeMux()
	server := connect.NewServer(hubtestutil.NewStoreAuthInterceptor(t, env.store))
	leapmuxv1connect.RegisterAdminWorkerServiceHandler(server, service.NewAdminWorkerService(env.store, env.wMgr, nil))
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	client := leapmuxv1connect.NewAdminWorkerServiceClient(connect.NewClient(connecthttp.NewTransport(httpServer.Client(), httpServer.URL)))
	listed, err := client.ListRegistrationKeys(authedReq(t.Context(), &leapmuxv1.ListRegistrationKeysRequest{}, token))
	require.NoError(t, err)
	require.Len(t, listed.GetKeys(), 1)
	assert.Equal(t, env.adminID(t), listed.GetKeys()[0].GetCreatedBy())
	raw, err := proto.Marshal(listed)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), key.GetRegistrationKey())
}

// An expired key has nothing left to revoke. The listing with expired keys still
// shows the row, so the operator's revoke says that the key exists but is dead,
// and leaves its expiry, so the purge still deletes it on schedule.
func TestAdminWorkerService_RevokeRegistrationKeyRefusesAnExpiredKey(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	expired := time.Now().UTC().Add(-time.Hour)
	keyID := id.Generate()
	require.NoError(t, env.st.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{KeyHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		ID:        keyID,
		CreatedBy: userid.MustNew(env.userID),
		ExpiresAt: expired,
	}))

	_, err := env.client.RevokeRegistrationKey(authedReq(ctx,
		&leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyRequest{Id: keyID}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "registration key "+keyID+" is already revoked, consumed or expired")

	got, err := env.st.RegistrationKeys().GetByID(ctx, keyID)
	require.NoError(t, err)
	assert.WithinDuration(t, expired, got.ExpiresAt, time.Second, "the refused revoke leaves the expiry")
}

// A live key revokes once. The second revoke finds the row dead, so a script can
// tell it from a mistyped id.
func TestAdminWorkerService_RevokeRegistrationKeyRefusesARevokedKey(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	keyID := id.Generate()
	require.NoError(t, env.st.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{KeyHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		ID:        keyID,
		CreatedBy: userid.MustNew(env.userID),
		ExpiresAt: time.Now().UTC().Add(time.Hour),
	}))
	_, err := env.client.RevokeRegistrationKey(authedReq(ctx,
		&leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyRequest{Id: keyID}, env.token))
	require.NoError(t, err)

	_, err = env.client.RevokeRegistrationKey(authedReq(ctx,
		&leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyRequest{Id: keyID}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

// A consumed key is one of the three dead states that the refusal states.
func TestAdminWorkerService_RevokeRegistrationKeyRefusesAConsumedKey(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	keyID := id.Generate()
	require.NoError(t, env.st.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{KeyHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		ID:        keyID,
		CreatedBy: userid.MustNew(env.userID),
		ExpiresAt: time.Now().UTC().Add(time.Hour),
	}))
	_, err := env.st.RegistrationKeys().Consume(ctx, keyID)
	require.NoError(t, err)

	_, err = env.client.RevokeRegistrationKey(authedReq(ctx,
		&leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyRequest{Id: keyID}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

// An id that the Hub does not know answers NotFound, so a script can tell a typo
// from a dead key.
func TestAdminWorkerService_RevokeRegistrationKeyAnswersNotFoundForAnUnknownKey(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)

	_, err := env.client.RevokeRegistrationKey(authedReq(context.Background(),
		&leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyRequest{Id: "no-such-key"}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "registration key not found: no-such-key")
}

// regKeyReadFailStore fails each registration key read by id.
type regKeyReadFailStore struct {
	store.Store
}

func (s regKeyReadFailStore) RegistrationKeys() store.RegistrationKeyStore {
	return regKeyReadFailKeys{RegistrationKeyStore: s.Store.RegistrationKeys()}
}

type regKeyReadFailKeys struct {
	store.RegistrationKeyStore
}

func (regKeyReadFailKeys) GetByID(context.Context, string) (*store.WorkerRegistrationKey, error) {
	return nil, errors.New("registration key read failed")
}

// The read after a revoke that changed nothing can fail. That failure says
// nothing about the key, so it answers Internal, not NotFound.
func TestAdminWorkerService_RevokeRegistrationKeyReportsAFailedRead(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	svc := service.NewAdminWorkerService(regKeyReadFailStore{Store: env.st}, env.presence, nil)

	_, err := svc.RevokeRegistrationKey(context.Background(),
		&leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyRequest{Id: "no-such-key"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
}

// TestAdminWorkerService_GetWorkerReportsADeletedOwner pins the case
// GetAdmin exists for.
//
// GetWorker used to read the worker row and then the owner row separately,
// and rebuilding the owner projection in Go got all three fields wrong for
// a soft-deleted owner: it reported the deleted account's username where
// the listing reports "", it left owner_deleted false on every row, and it
// turned a real store fault into "no owner". A LIVE owner reads the same
// under either implementation, so only a deleted one tells them apart.
//
// This test asserts both surfaces TOGETHER, because the value of one query
// is that the single-row read and the listing cannot disagree.
func TestAdminWorkerService_GetWorkerReportsADeletedOwner(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	victim := storetest.SeedUser(t, env.st, "victim")
	worker := storetest.SeedWorker(t, env.st, victim.ID)

	live, err := env.client.GetWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceGetWorkerRequest{
		Id: worker.ID,
	}, env.token))
	require.NoError(t, err)
	assert.Equal(t, "victim", live.GetWorker().GetOwnerUsername())
	assert.False(t, live.GetWorker().GetOwnerDeleted())

	require.NoError(t, env.st.Users().Delete(ctx, victim.ID))

	deleted, err := env.client.GetWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceGetWorkerRequest{
		Id: worker.ID,
	}, env.token))
	require.NoError(t, err, "the worker row outlives its owner and stays inspectable")
	assert.True(t, deleted.GetWorker().GetOwnerDeleted(),
		"a soft-deleted owner is reported as deleted")
	assert.Empty(t, deleted.GetWorker().GetOwnerUsername(),
		"a soft-deleted owner's username is freed, so it is not a handle the surface may print")
	assert.Equal(t, victim.ID, deleted.GetWorker().GetRegisteredBy(),
		"the owner id stays, which is the only stable handle left")

	listed, err := env.client.ListWorkers(authedReq(ctx, &leapmuxv1.AdminWorkerServiceListWorkersRequest{
		User: service.SelectUserByID(victim.ID),
	}, env.token))
	require.NoError(t, err)
	require.Len(t, listed.GetWorkers(), 1)
	assert.Equal(t, deleted.GetWorker().GetOwnerDeleted(), listed.GetWorkers()[0].GetOwnerDeleted(),
		"the single-row read and the listing report one projection")
	assert.Equal(t, deleted.GetWorker().GetOwnerUsername(), listed.GetWorkers()[0].GetOwnerUsername())
}

// TestAdminWorkerService_ListWorkersCapsAnOversizedPageLimit pins the
// ceiling on the cross-user listing. It is the widest read on the admin
// surface -- every worker of every user -- so a caller-chosen page size
// with no cap is the one that costs the most.
func TestAdminWorkerService_ListWorkersCapsAnOversizedPageLimit(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	ctx := context.Background()

	owner := userid.MustNew(env.userID)
	for range contracts.MaxPageLimit + 1 {
		require.NoError(t, env.st.Workers().Create(ctx, store.CreateWorkerParams{
			ID:            id.Generate(),
			AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
			RegisteredBy:  owner,
			PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
		}))
	}

	page, err := env.client.ListWorkers(authedReq(ctx, &leapmuxv1.AdminWorkerServiceListWorkersRequest{
		Page: &leapmuxv1.PageRequest{Limit: 100000},
	}, env.token))
	require.NoError(t, err)
	assert.Len(t, page.GetWorkers(), contracts.MaxPageLimit,
		"an oversized limit is capped, not honoured")
	require.NotEmpty(t, page.GetPage().GetNextCursor(), "a capped page says where the next one starts")

	next, err := env.client.ListWorkers(authedReq(ctx, &leapmuxv1.AdminWorkerServiceListWorkersRequest{
		Page: &leapmuxv1.PageRequest{Limit: 100000, Cursor: page.GetPage().GetNextCursor()},
	}, env.token))
	require.NoError(t, err)
	assert.Len(t, next.GetWorkers(), 1)
	assert.Empty(t, next.GetPage().GetNextCursor())
}

func TestAdminWorkerService_DeregistrationRequiresANewAccountKey(t *testing.T) {
	t.Parallel()
	env := setupAdminWorkerTest(t)
	owner := storetest.SeedUser(t, env.st, "rotation-owner")
	worker := storetest.SeedWorker(t, env.st, owner.ID)
	requireRotationAfter(t, env.st, userid.MustNew(owner.ID), worker.ID, func() {
		_, err := env.client.DeregisterWorker(authedReq(t.Context(), &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{Id: worker.ID}, env.token))
		require.NoError(t, err)
	})
}

// An administrator cannot deregister a CONNECTED bundled Worker: the app would
// run with no local Worker until its next launch, which would then register a
// fresh one anyway. An OFFLINE one is removable -- that is the only cleanup for
// the ACTIVE row a launch leaves behind when the app's state file was lost -- and
// a deleted one reads like any other inactive row.
func TestAdminWorkerService_DeregisterOfABundledWorker(t *testing.T) {
	t.Parallel()

	createBundled := func(t *testing.T, env *adminWorkerEnv) string {
		t.Helper()
		workerID := id.Generate()
		require.NoError(t, env.st.Workers().Create(context.Background(), store.CreateWorkerParams{
			ID:             workerID,
			AuthTokenHash:  hubtestutil.TestSecretHasher().Hash(id.Generate()),
			RegisteredBy:   userid.MustNew(env.userID),
			AutoRegistered: true,
			PublicKeys:     storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
		}))
		return workerID
	}

	t.Run("connected", func(t *testing.T) {
		t.Parallel()
		env := setupAdminWorkerTest(t)
		workerID := createBundled(t, env)
		env.presence.online[workerID] = true

		callCtx, req := authedReq(context.Background(), &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{Id: workerID}, env.token)
		_, err := env.client.DeregisterWorker(callCtx, req)
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "the bundled local worker is connected; deregister it only while it is offline")

		row, err := env.st.Workers().GetByIDIncludeDeleted(context.Background(), workerID)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.WorkerStatus_WORKER_STATUS_ACTIVE, row.Status,
			"a refused request changes no row")
	})

	t.Run("offline", func(t *testing.T) {
		t.Parallel()
		env := setupAdminWorkerTest(t)
		workerID := createBundled(t, env)

		callCtx, req := authedReq(context.Background(), &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{Id: workerID}, env.token)
		_, err := env.client.DeregisterWorker(callCtx, req)
		require.NoError(t, err)

		row, err := env.st.Workers().GetByIDIncludeDeleted(context.Background(), workerID)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.WorkerStatus_WORKER_STATUS_DELETED, row.Status)
	})

	t.Run("deleted", func(t *testing.T) {
		t.Parallel()
		env := setupAdminWorkerTest(t)
		workerID := createBundled(t, env)
		require.NoError(t, env.st.Workers().MarkDeleted(context.Background(), workerID))

		callCtx, req := authedReq(context.Background(), &leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest{Id: workerID}, env.token)
		_, err := env.client.DeregisterWorker(callCtx, req)
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "not found or not active")
	})
}

// The status of a Worker is its REGISTRATION, so an offline Worker is "active"
// too. The two reads therefore report the connection beside it, and both from
// the registry: the stored row says nothing about it.
func TestAdminWorkerService_ReportsWhichWorkersAreOnline(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := setupAdminWorkerTest(t)
	ids := seedWorkersForOwner(t, env.st, userid.MustNew(env.userID), 2)
	connected, offline := ids[0], ids[1]
	env.presence.online[connected] = true

	list, err := env.client.ListWorkers(authedReq(ctx, &leapmuxv1.AdminWorkerServiceListWorkersRequest{}, env.token))
	require.NoError(t, err)
	online := map[string]bool{}
	for _, worker := range list.GetWorkers() {
		assert.Equal(t, leapmuxv1.WorkerStatus_WORKER_STATUS_ACTIVE, worker.GetStatus())
		online[worker.GetId()] = worker.GetOnline()
	}
	assert.Equal(t, map[string]bool{connected: true, offline: false}, online)

	for workerID, want := range online {
		got, err := env.client.GetWorker(authedReq(ctx, &leapmuxv1.AdminWorkerServiceGetWorkerRequest{Id: workerID}, env.token))
		require.NoError(t, err)
		assert.Equal(t, want, got.GetWorker().GetOnline(), "the two reads must agree")
	}
}

// The bundled-Worker guard asks the registry whether a Worker is connected. A
// missing registry must fail at construction: read as "every Worker is offline",
// it would silently let an administrator stop a running bundled Worker.
func TestNewAdminWorkerService_RequiresAWorkerRegistry(t *testing.T) {
	t.Parallel()

	const want = "service: NewAdminWorkerService requires a worker registry"
	assert.PanicsWithValue(t, want, func() {
		service.NewAdminWorkerService(nil, nil, nil)
	}, "a nil registry")
	assert.PanicsWithValue(t, want, func() {
		service.NewAdminWorkerService(nil, (*workermgr.Manager)(nil), nil)
	}, "a typed-nil registry is as missing as a nil one")
	assert.NotPanics(t, func() {
		service.NewAdminWorkerService(nil, workermgr.New(workermgr.DenyAllReach()), nil)
	}, "the deregistration effects stay optional")
}
