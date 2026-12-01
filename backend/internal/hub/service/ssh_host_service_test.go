package service_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/notifier"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/settingsregistry"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshconfig"
)

func sshTestCtx(userID string, isAdmin bool) context.Context {
	var uid userid.UserID
	if userID != "" {
		uid = userid.MustNew(userID)
	}
	return auth.WithUser(context.Background(), &auth.UserInfo{
		ID:       uid,
		Username: "user-" + userID,
		IsAdmin:  isAdmin,
	})
}

func newTestSshService(t *testing.T, st store.Store, sshEnabled, soloMode bool) (*service.SshHostService, *atomic.Int32) {
	t.Helper()
	var broadcasts atomic.Int32
	scopeCache := auth.NewDelegationScopeCache(st)
	wMgr := workermgr.New(service.NewWorkerReachAuthorizer(st))
	pendingReqs := workermgr.NewPendingRequests(func() time.Duration { return 5 * time.Second })
	notifierSvc := notifier.New(wMgr, pendingReqs, func() time.Duration { return 5 * time.Second })
	workerEffects := service.NewWorkerDeregisterEffects(scopeCache, notifierSvc, func(string) {})

	var sup *sshworker.Supervisor
	if sshEnabled {
		var err error
		sup, err = sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Callbacks: &service.HubSshCallbacks{
				Store:     st,
				Hasher:    hubtestutil.TestSecretHasher(),
				WorkerMgr: wMgr,
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = sup.Shutdown(context.Background())
		})
	}

	svc := service.NewSshHostService(service.SshHostServiceDeps{
		Store:         st,
		Supervisor:    sup,
		WorkerEffects: workerEffects,
		BroadcastSshHostsChanged: func(string) {
			broadcasts.Add(1)
		},
		SshEnabled: sshEnabled,
		SoloMode:   soloMode,
	})
	workerEffects.SetSshDeregisterHook(svc.HandleWorkerDeregistered)
	return svc, &broadcasts
}

func TestSshHostService_LoadOwnedRejectsZeroAndForeignOwners(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "ssh-owner")
	other := storetest.SeedUser(t, st, "ssh-other")
	svc, _ := newTestSshService(t, st, true, true)

	ownerCtx := sshTestCtx(owner.ID, true)
	created, err := svc.CreateSshHost(ownerCtx, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "owner-box.example"},
	})
	require.NoError(t, err)
	hostID := created.GetHost().GetId()

	// Control: real owner reads their host.
	got, err := svc.GetSshHost(ownerCtx, &leapmuxv1.GetSshHostRequest{Id: hostID})
	require.NoError(t, err)
	assert.Equal(t, hostID, got.GetHost().GetId())

	// Zero-ID caller must not load any host.
	zeroCtx := sshTestCtx("", true)
	_, err = svc.GetSshHost(zeroCtx, &leapmuxv1.GetSshHostRequest{Id: hostID})
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	// Foreign user must not load another user's host.
	otherCtx := sshTestCtx(other.ID, true)
	_, err = svc.GetSshHost(otherCtx, &leapmuxv1.GetSshHostRequest{Id: hostID})
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestSshHostService_DisabledReturnsFailedPreconditionOnMutatingAndProbingRPCs(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "ssh-disabled-owner")
	ownerUID := userid.MustNew(owner.ID)

	// Seed a pre-existing row so List/Get can still read it when SSH is disabled.
	require.NoError(t, st.SshHosts().Create(context.Background(), store.CreateSshHostParams{
		ID:              "host-seeded",
		OwnerUserID:     ownerUID,
		CanonicalTarget: "box.example",
		Config:          sshconfig.Payload{Target: "box.example"},
		BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	}))

	svc, _ := newTestSshService(t, st, false, false)
	ctx := sshTestCtx(owner.ID, true)

	// Read-only RPCs remain available.
	listResp, err := svc.ListSshHosts(ctx, &leapmuxv1.ListSshHostsRequest{})
	require.NoError(t, err)
	require.Len(t, listResp.GetHosts(), 1)

	getResp, err := svc.GetSshHost(ctx, &leapmuxv1.GetSshHostRequest{Id: "host-seeded"})
	require.NoError(t, err)
	assert.Equal(t, "host-seeded", getResp.GetHost().GetId())

	// All 8 mutating and network-probing RPCs return FailedPrecondition.
	_, err = svc.CreateSshHost(ctx, &leapmuxv1.CreateSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "new.example"}})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.UpdateSshHost(ctx, &leapmuxv1.UpdateSshHostRequest{Id: "host-seeded", Config: &leapmuxv1.SshHostConfig{Target: "box.example"}})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.DeleteSshHost(ctx, &leapmuxv1.DeleteSshHostRequest{Id: "host-seeded"})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.ConnectSshHost(ctx, &leapmuxv1.ConnectSshHostRequest{Id: "host-seeded"})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.DisconnectSshHost(ctx, &leapmuxv1.DisconnectSshHostRequest{Id: "host-seeded"})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.TestSshHost(ctx, &leapmuxv1.TestSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "box.example"}})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.TrustSshHostKey(ctx, &leapmuxv1.TrustSshHostKeyRequest{Config: &leapmuxv1.SshHostConfig{Target: "box.example"}})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.DiscoverSshConfigHosts(ctx, &leapmuxv1.DiscoverSshConfigHostsRequest{})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.EnsureSshHost(ctx, &leapmuxv1.EnsureSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "box.example"}})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestSshHostService_NonAdminRejectedWhenNotSoloMode(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	member := storetest.SeedUser(t, st, "ssh-member")
	admin := storetest.SeedUser(t, st, "ssh-admin")

	svc, _ := newTestSshService(t, st, true, false)
	memberCtx := sshTestCtx(member.ID, false)
	adminCtx := sshTestCtx(admin.ID, true)

	// Non-admin is denied all 9 mutating and network-probing RPCs.
	_, err := svc.CreateSshHost(memberCtx, &leapmuxv1.CreateSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "m.example"}})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.UpdateSshHost(memberCtx, &leapmuxv1.UpdateSshHostRequest{Id: "x", Config: &leapmuxv1.SshHostConfig{Target: "m.example"}})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.DeleteSshHost(memberCtx, &leapmuxv1.DeleteSshHostRequest{Id: "x"})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.ConnectSshHost(memberCtx, &leapmuxv1.ConnectSshHostRequest{Id: "x"})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.DisconnectSshHost(memberCtx, &leapmuxv1.DisconnectSshHostRequest{Id: "x"})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.TestSshHost(memberCtx, &leapmuxv1.TestSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "m.example"}})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.TrustSshHostKey(memberCtx, &leapmuxv1.TrustSshHostKeyRequest{Config: &leapmuxv1.SshHostConfig{Target: "m.example"}})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.DiscoverSshConfigHosts(memberCtx, &leapmuxv1.DiscoverSshConfigHostsRequest{})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = svc.EnsureSshHost(memberCtx, &leapmuxv1.EnsureSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "m.example"}})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// List still works for member (returns empty).
	listResp, err := svc.ListSshHosts(memberCtx, &leapmuxv1.ListSshHostsRequest{})
	require.NoError(t, err)
	assert.Empty(t, listResp.GetHosts())

	// Admin succeeds on mutating calls.
	created, err := svc.CreateSshHost(adminCtx, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "admin-box.example"},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, created.GetHost().GetId())
}

func TestSshHostService_CRUDValidationAndBroadcasts(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	sshDir := filepath.Join(tmpHome, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))
	validKey := filepath.Join(sshDir, "id_ed25519")
	require.NoError(t, os.WriteFile(validKey, []byte("dummy"), 0o600))

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "ssh-crud-owner")
	svc, broadcasts := newTestSshService(t, st, true, true)
	ctx := sshTestCtx(owner.ID, false)

	// Invalid identity_file outside ~/.ssh is rejected.
	_, err := svc.CreateSshHost(ctx, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:       "box.example",
			IdentityFile: "/etc/passwd",
		},
	})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// trust_host_key without fingerprint is rejected.
	_, err = svc.CreateSshHost(ctx, &leapmuxv1.CreateSshHostRequest{
		Config:       &leapmuxv1.SshHostConfig{Target: "box.example"},
		TrustHostKey: true,
	})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// Create valid host.
	created, err := svc.CreateSshHost(ctx, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:       "box.example",
			DisplayName:  "Box",
			IdentityFile: "~/.ssh/id_ed25519",
		},
	})
	require.NoError(t, err)
	host := created.GetHost()
	assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, host.GetConfig().GetBinarySource())
	assert.Equal(t, leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO, host.GetConfig().GetTransportMode())
	assert.Equal(t, int32(1), broadcasts.Load())

	// Duplicate canonical target returns AlreadyExists.
	_, err = svc.CreateSshHost(ctx, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "BOX.EXAMPLE"},
	})
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))

	// Update display name and auto_connect.
	updated, err := svc.UpdateSshHost(ctx, &leapmuxv1.UpdateSshHostRequest{
		Id: host.GetId(),
		Config: &leapmuxv1.SshHostConfig{
			Target:       "box.example",
			DisplayName:  "Renamed Box",
			IdentityFile: "~/.ssh/id_ed25519",
			AutoConnect:  true,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "Renamed Box", updated.GetHost().GetConfig().GetDisplayName())
	assert.True(t, updated.GetHost().GetConfig().GetAutoConnect())
	assert.Equal(t, int32(2), broadcasts.Load())

	// Disconnect an already-disconnected host succeeds and broadcasts.
	_, err = svc.DisconnectSshHost(ctx, &leapmuxv1.DisconnectSshHostRequest{Id: host.GetId()})
	require.NoError(t, err)
	assert.Equal(t, int32(3), broadcasts.Load())

	// Delete host.
	_, err = svc.DeleteSshHost(ctx, &leapmuxv1.DeleteSshHostRequest{Id: host.GetId()})
	require.NoError(t, err)
	assert.Equal(t, int32(4), broadcasts.Load())

	listResp, err := svc.ListSshHosts(ctx, &leapmuxv1.ListSshHostsRequest{})
	require.NoError(t, err)
	assert.Empty(t, listResp.GetHosts())
}

func TestSshHostService_EnsureSshHostIdempotentAndConcurrentConflict(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "ssh-ensure-owner")
	// Use nil supervisor so EnsureSshHost exercises pure store create/conflict/reload without dialing SSH.
	svc := service.NewSshHostService(service.SshHostServiceDeps{
		Store:      st,
		SshEnabled: true,
		SoloMode:   true,
	})
	ctx := sshTestCtx(owner.ID, true)

	const callers = 6
	var wg sync.WaitGroup
	ids := make([]string, callers)
	createdFlags := make([]bool, callers)
	errs := make([]error, callers)

	for i := range callers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := svc.EnsureSshHost(ctx, &leapmuxv1.EnsureSshHostRequest{
				Config: &leapmuxv1.SshHostConfig{Target: "race-host.example", User: "dev", Port: 2222},
			})
			errs[idx] = err
			if resp != nil {
				ids[idx] = resp.GetHost().GetId()
				createdFlags[idx] = resp.GetCreated()
			}
		}(i)
	}
	wg.Wait()

	createdCount := 0
	for i := range callers {
		require.NoError(t, errs[i])
		assert.NotEmpty(t, ids[i])
		assert.Equal(t, ids[0], ids[i], "all concurrent EnsureSshHost callers must converge on one host row")
		if createdFlags[i] {
			createdCount++
		}
	}
	assert.Equal(t, 1, createdCount, "exactly one concurrent caller creates the row")

	// Sequential call returns existing row with Created == false.
	again, err := svc.EnsureSshHost(ctx, &leapmuxv1.EnsureSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "dev@race-host.example:2222"},
	})
	require.NoError(t, err)
	assert.False(t, again.GetCreated())
	assert.Equal(t, ids[0], again.GetHost().GetId())
}

func TestSshHostService_DeleteWithDeregisterWorkerAndWorkerDeregisterHook(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "ssh-dereg-owner")
	ownerUID := userid.MustNew(owner.ID)
	ctx := sshTestCtx(owner.ID, true)

	svc, broadcasts := newTestSshService(t, st, true, true)

	// Seed a Worker and link it to an SSH host.
	hasher := hubtestutil.TestSecretHasher()
	workerID := "worker-ssh-linked"
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hasher.Hash("worker-token-1"),
		RegisteredBy:  ownerUID,
		PublicKeys:    storetest.WorkerKeys(1),
	}))
	created, err := svc.CreateSshHost(ctx, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "dereg-box.example"},
	})
	require.NoError(t, err)
	hostID := created.GetHost().GetId()
	now := time.Now().UTC()
	require.NoError(t, st.SshHosts().SetWorkerID(ctx, hostID, &workerID, &now))

	// First test HandleWorkerDeregistered directly (simulating Worker deregistration from WorkerManagementService).
	beforeBroadcasts := broadcasts.Load()
	svc.HandleWorkerDeregistered(ctx, workerID, owner.ID)

	got, err := svc.GetSshHost(ctx, &leapmuxv1.GetSshHostRequest{Id: hostID})
	require.NoError(t, err)
	assert.Empty(t, got.GetHost().GetWorkerId(), "deregistering the linked Worker must clear ssh_hosts.worker_id")
	assert.Greater(t, broadcasts.Load(), beforeBroadcasts, "clearing worker_id must broadcast SshHostsChanged")

	// Re-link another Worker and test DeleteSshHost with deregister_worker: true.
	workerID2 := "worker-ssh-linked-2"
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID:            workerID2,
		AuthTokenHash: hasher.Hash("worker-token-2"),
		RegisteredBy:  ownerUID,
		PublicKeys:    storetest.WorkerKeys(2),
	}))
	require.NoError(t, st.SshHosts().SetWorkerID(ctx, hostID, &workerID2, &now))

	_, err = svc.DeleteSshHost(ctx, &leapmuxv1.DeleteSshHostRequest{
		Id:               hostID,
		DeregisterWorker: true,
	})
	require.NoError(t, err)

	// Linked Worker must now be soft-deleted.
	_, err = st.Workers().GetByID(ctx, workerID2)
	assert.ErrorIs(t, err, store.ErrNotFound)
}

func TestSshHostService_AdminDeleteUserCascadesSshHosts(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	admin := storetest.SeedUser(t, st, "ssh-del-admin")
	target := storetest.SeedUser(t, st, "ssh-del-target")
	targetUID := userid.MustNew(target.ID)

	require.NoError(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
		ID:              "host-of-deleted-user",
		OwnerUserID:     targetUID,
		CanonicalTarget: "gone.example",
		Config:          sshconfig.Payload{Target: "gone.example"},
		BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	}))

	setMgr := settingsregistry.NewManager(st)
	require.NoError(t, setMgr.Load(ctx))
	tv, err := auth.NewTokenValidator(st, []byte("pepper-for-admin-delete-test-000"))
	require.NoError(t, err)

	var disconnectedOwners []string
	adminSvc := newAdminUserService(service.AdminUserServiceDeps{
		Store:     st,
		Settings:  setMgr,
		Validator: tv,
		DisconnectUserSsh: func(ownerUserID string) {
			disconnectedOwners = append(disconnectedOwners, ownerUserID)
		},
	})

	// Promote and then demote another admin: demotion must disconnect their SSH bridges.
	demotee := storetest.SeedUser(t, st, "ssh-demote-target")
	require.NoError(t, st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{ID: admin.ID, IsAdmin: true}))
	require.NoError(t, st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{ID: demotee.ID, IsAdmin: true}))

	adminCtx := auth.WithUser(ctx, &auth.UserInfo{
		ID:       userid.MustNew(admin.ID),
		Username: admin.Username,
		IsAdmin:  true,
		Solo:     true,
	})
	_, err = adminSvc.SetUserAdmin(adminCtx, &leapmuxv1.SetUserAdminRequest{
		User:    service.SelectUserByID(demotee.ID),
		IsAdmin: false,
	})
	require.NoError(t, err)
	assert.Contains(t, disconnectedOwners, demotee.ID, "demoting an admin must disconnect all SSH bridges they own")

	_, err = adminSvc.DeleteUser(adminCtx, &leapmuxv1.DeleteUserRequest{
		User: service.SelectUserByID(target.ID),
	})
	require.NoError(t, err)

	assert.Contains(t, disconnectedOwners, target.ID, "DeleteUser must disconnect all SSH bridges owned by the deleted user")
	_, err = st.SshHosts().GetByID(ctx, "host-of-deleted-user")
	assert.ErrorIs(t, err, store.ErrNotFound, "DeleteUser must delete the user's ssh_hosts rows")
}

func TestSshHostService_HubSshCallbacks(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	owner := storetest.SeedUser(t, st, "cb-owner")
	other := storetest.SeedUser(t, st, "cb-other")
	ownerUID := userid.MustNew(owner.ID)
	otherUID := userid.MustNew(other.ID)

	var broadcasts atomic.Int32
	wMgr := workermgr.New(service.NewWorkerReachAuthorizer(st))
	cb := &service.HubSshCallbacks{
		Store:                    st,
		Hasher:                   hubtestutil.TestSecretHasher(),
		WorkerMgr:                wMgr,
		BroadcastSshHostsChanged: func(string) { broadcasts.Add(1) },
	}

	// Mint and revoke registration key.
	keyID, keySecret, err := cb.MintRegistrationKey(ctx, owner.ID, "test")
	require.NoError(t, err)
	assert.NotEmpty(t, keyID)
	assert.NotEmpty(t, keySecret)
	require.NoError(t, cb.RevokeRegistrationKey(ctx, owner.ID, keyID))

	// Create two hosts and two workers to test CheckWorkerExists boundaries.
	require.NoError(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
		ID: "h1", OwnerUserID: ownerUID, CanonicalTarget: "h1.example",
		Config:       sshconfig.Payload{Target: "h1.example"},
		BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	}))
	require.NoError(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
		ID: "h2", OwnerUserID: ownerUID, CanonicalTarget: "h2.example",
		Config:       sshconfig.Payload{Target: "h2.example"},
		BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	}))
	hasher := hubtestutil.TestSecretHasher()
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID: "w-own", AuthTokenHash: hasher.Hash("w-own-tok"), RegisteredBy: ownerUID, PublicKeys: storetest.WorkerKeys(3),
	}))
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID: "w-other", AuthTokenHash: hasher.Hash("w-other-tok"), RegisteredBy: otherUID, PublicKeys: storetest.WorkerKeys(4),
	}))

	// Owned unlinked Worker exists.
	ok, err := cb.CheckWorkerExists(ctx, owner.ID, "h1", "w-own")
	require.NoError(t, err)
	assert.True(t, ok)

	// Foreign Worker is rejected.
	ok, err = cb.CheckWorkerExists(ctx, owner.ID, "h1", "w-other")
	require.NoError(t, err)
	assert.False(t, ok)

	// Link w-own to h1 via SetWorkerID.
	require.NoError(t, cb.SetWorkerID(ctx, owner.ID, "h1", "w-own"))
	assert.Equal(t, int32(1), broadcasts.Load())

	// Still valid for h1, but rejected for h2 (linked to a different SSH host).
	ok, err = cb.CheckWorkerExists(ctx, owner.ID, "h1", "w-own")
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = cb.CheckWorkerExists(ctx, owner.ID, "h2", "w-own")
	require.NoError(t, err)
	assert.False(t, ok)

	// Soft-deleted Worker returns false.
	require.NoError(t, st.Workers().MarkDeleted(ctx, "w-own"))
	ok, err = cb.CheckWorkerExists(ctx, owner.ID, "h1", "w-own")
	require.NoError(t, err)
	assert.False(t, ok)

	// WaitWorkerOnline returns permanent reach errors immediately (nonexistent/deleted Worker).
	registry := crdt.NewRegistry(nil, nil)
	t.Cleanup(func() { registry.Shutdown(time.Second) })
	cb.Registry = registry
	err = cb.WaitWorkerOnline(ctx, owner.ID, "w-does-not-exist")
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	// WaitWorkerOnline waits until ctx expires for a valid owned offline Worker.
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID:            "w-offline-owned",
		AuthTokenHash: cb.Hasher.Hash("tok-offline-owned"),
		RegisteredBy:  ownerUID,
		PublicKeys:    storetest.WorkerKeys(3),
	}))
	waitCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	err = cb.WaitWorkerOnline(waitCtx, owner.ID, "w-offline-owned")
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestAuthSystemInfoReportsSshHostsEnabled(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	setMgr := settingsregistry.NewManager(st)
	require.NoError(t, setMgr.Load(ctx))

	boolPtr := func(b bool) *bool { return &b }
	cases := []struct {
		name string
		cfg  *config.Config
		want bool
	}{
		{name: "standalone default disabled", cfg: &config.Config{}, want: false},
		{name: "solo default enabled", cfg: &config.Config{SoloMode: true}, want: true},
		{name: "dev default enabled", cfg: &config.Config{DevMode: true}, want: true},
		{name: "standalone explicit enabled", cfg: &config.Config{SshEnabled: boolPtr(true)}, want: true},
		{name: "solo explicit disabled", cfg: &config.Config{SoloMode: true, SshEnabled: boolPtr(false)}, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			authSvc := service.NewAuthService(service.AuthServiceDeps{
				SessionHasher: hubtestutil.TestSecretHasher(),
				Store:         st,
				Config:        tc.cfg,
				Settings:      setMgr,
				Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
			})
			require.NoError(t, authSvc.InitializeAccountState(ctx))
			sysSvc := service.NewSystemService(authSvc, setMgr)
			resp, err := sysSvc.GetSystemInfo(ctx, &leapmuxv1.GetSystemInfoRequest{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, resp.GetSshHostsEnabled())
		})
	}
}

func TestSessionReportCanManageSshHosts(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	setMgr := settingsregistry.NewManager(st)
	require.NoError(t, setMgr.Load(ctx))
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID:                    "usr-ssh-report-admin",
		Username:              "ssh-report-admin",
		PasswordHash:          "hash-admin",
		DisplayName:           "Admin",
		Email:                 "ssh-report-admin@example.com",
		EmailVerified:         true,
		FirstCredentialExempt: true,
		IsAdmin:               true,
	}))
	admin, err := st.Users().GetByID(ctx, "usr-ssh-report-admin")
	require.NoError(t, err)
	member := storetest.SeedUser(t, st, "ssh-report-member")

	boolPtr := func(b bool) *bool { return &b }
	cases := []struct {
		name    string
		cfg     *config.Config
		userID  string
		isAdmin bool
		want    bool
	}{
		{name: "solo enabled member", cfg: &config.Config{SoloMode: true}, userID: member.ID, isAdmin: false, want: true},
		{name: "solo explicitly disabled", cfg: &config.Config{SoloMode: true, SshEnabled: boolPtr(false)}, userID: admin.ID, isAdmin: true, want: false},
		{name: "multi-user disabled admin", cfg: &config.Config{}, userID: admin.ID, isAdmin: true, want: false},
		{name: "multi-user enabled admin", cfg: &config.Config{SshEnabled: boolPtr(true)}, userID: admin.ID, isAdmin: true, want: true},
		{name: "multi-user enabled member", cfg: &config.Config{SshEnabled: boolPtr(true)}, userID: member.ID, isAdmin: false, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			authSvc := service.NewAuthService(service.AuthServiceDeps{
				SessionHasher: hubtestutil.TestSecretHasher(),
				Store:         st,
				Config:        tc.cfg,
				Settings:      setMgr,
				Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
			})
			require.NoError(t, authSvc.InitializeAccountState(ctx))
			resp, err := authSvc.GetCurrentUser(sshTestCtx(tc.userID, tc.isAdmin), &leapmuxv1.GetCurrentUserRequest{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, resp.GetSessionReport().GetCanManageSshHosts())
		})
	}
}

func TestSshHostService_TrustSshHostKeyValidation(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	admin := storetest.SeedUser(t, st, "trust-admin")
	svc, _ := newTestSshService(t, st, true, true)
	ctx := sshTestCtx(admin.ID, true)

	_, err := svc.TrustSshHostKey(ctx, &leapmuxv1.TrustSshHostKeyRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "box.example"},
		Trust:  true,
	})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "trust=true requires expected_host_key_fingerprint")

	_, err = svc.TrustSshHostKey(ctx, &leapmuxv1.TrustSshHostKeyRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "box.example", IdentityFile: "/etc/passwd"},
	})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "identity_file outside ~/.ssh is rejected")
}
