package storetest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *Suite) testSshHosts(t *testing.T) {
	t.Run("CRUD, unique target and worker constraints, SetWorkerID, ClearWorkerID, ListAutoConnect, DeleteByOwner", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "ssh-alice")
		bob := SeedUser(t, st, "ssh-bob")
		deletedUser := SeedUser(t, st, "ssh-deleted")
		aliceUID := userid.MustNew(alice.ID)
		bobUID := userid.MustNew(bob.ID)
		deletedUID := userid.MustNew(deletedUser.ID)

		w1 := SeedWorker(t, st, alice.ID)
		w2 := SeedWorker(t, st, alice.ID)

		// 1. Create two hosts for Alice (both initially NULL worker_id) and one
		// with the SAME target for Bob (allowed across different owners).
		hostA1 := id.Generate()
		hostA2 := id.Generate()
		hostB1 := id.Generate()
		hostDel := id.Generate()

		require.NoError(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
			ID:              hostA1,
			OwnerUserID:     aliceUID,
			CanonicalTarget: "alice@gpu-box:2222",
			Config: store.SshHostConfigPayload{
				Target:          "gpu-box",
				DisplayName:     "GPU Box",
				User:            "alice",
				Port:            2222,
				IdentityFile:    "~/.ssh/id_ed25519",
				ProxyJump:       "bastion",
				RemoteDataDir:   "~/.local/share/leapmux/ssh-worker",
				ForwardAgent:    true,
				ExtraSshOptions: []string{"ConnectTimeout=15"},
			},
			BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD,
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
			AutoConnect:   true,
		}))
		require.NoError(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
			ID:              hostA2,
			OwnerUserID:     aliceUID,
			CanonicalTarget: "devbox",
			Config:          store.SshHostConfigPayload{Target: "devbox", DisplayName: "Dev Box"},
			BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
			AutoConnect:     false,
		}))
		require.NoError(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
			ID:              hostB1,
			OwnerUserID:     bobUID,
			CanonicalTarget: "alice@gpu-box:2222",
			Config:          store.SshHostConfigPayload{Target: "gpu-box", DisplayName: "Bob GPU"},
			BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
			AutoConnect:     true,
		}))
		require.NoError(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
			ID:              hostDel,
			OwnerUserID:     deletedUID,
			CanonicalTarget: "old-box",
			Config:          store.SshHostConfigPayload{Target: "old-box"},
			BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
			AutoConnect:     true,
		}))

		// Duplicate (owner_user_id, target_hash) returns store.ErrConflict.
		err := st.SshHosts().Create(ctx, store.CreateSshHostParams{
			ID:              id.Generate(),
			OwnerUserID:     aliceUID,
			CanonicalTarget: "alice@gpu-box:2222",
			Config:          store.SshHostConfigPayload{Target: "gpu-box"},
			BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
			AutoConnect:     true,
		})
		assert.ErrorIs(t, err, store.ErrConflict)

		// GetByID & GetByOwnerAndTarget round-trip every encrypted field.
		got, err := st.SshHosts().GetByID(ctx, hostA1)
		require.NoError(t, err)
		assert.Equal(t, hostA1, got.ID)
		assert.Equal(t, alice.ID, got.OwnerUserID)
		assert.Empty(t, got.WorkerID)
		assert.Equal(t, "gpu-box", got.Config.Target)
		assert.Equal(t, "GPU Box", got.Config.DisplayName)
		assert.Equal(t, "alice", got.Config.User)
		assert.Equal(t, int32(2222), got.Config.Port)
		assert.Equal(t, "~/.ssh/id_ed25519", got.Config.IdentityFile)
		assert.Equal(t, "bastion", got.Config.ProxyJump)
		assert.Equal(t, "~/.local/share/leapmux/ssh-worker", got.Config.RemoteDataDir)
		assert.True(t, got.Config.ForwardAgent)
		assert.Equal(t, []string{"ConnectTimeout=15"}, got.Config.ExtraSshOptions)
		assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD, got.BinarySource)
		assert.Equal(t, leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE, got.TransportMode)
		assert.True(t, got.AutoConnect)
		assert.Nil(t, got.LastConnectedAt)

		byTarget, err := st.SshHosts().GetByOwnerAndTarget(ctx, aliceUID, "alice@gpu-box:2222")
		require.NoError(t, err)
		assert.Equal(t, hostA1, byTarget.ID)

		// ListByOwner isolates per owner.
		aliceHosts, err := st.SshHosts().ListByOwner(ctx, aliceUID)
		require.NoError(t, err)
		require.Len(t, aliceHosts, 2)

		// Soft-delete deletedUser -> ListAutoConnect(false) excludes deletedUser's
		// host AND Alice's auto_connect=false host; ListAutoConnect(true) also
		// excludes non-admin owners.
		require.NoError(t, st.Users().UpdateAdmin(ctx, store.UpdateUserAdminParams{
			ID:      alice.ID,
			IsAdmin: true,
		}))
		require.NoError(t, st.Users().Delete(ctx, deletedUser.ID))
		autoHosts, err := st.SshHosts().ListAutoConnect(ctx, false)
		require.NoError(t, err)
		autoIDs := make([]string, 0, len(autoHosts))
		for _, h := range autoHosts {
			autoIDs = append(autoIDs, h.ID)
		}
		assert.ElementsMatch(t, []string{hostA1, hostB1}, autoIDs)

		adminAutoHosts, err := st.SshHosts().ListAutoConnect(ctx, true)
		require.NoError(t, err)
		require.Len(t, adminAutoHosts, 1)
		assert.Equal(t, hostA1, adminAutoHosts[0].ID)

		// SetWorkerID links worker + sets last_connected_at; duplicate worker_id conflicts.
		connTime := time.Now().UTC().Truncate(time.Millisecond)
		require.NoError(t, st.SshHosts().SetWorkerID(ctx, hostA1, &w1.ID, &connTime))
		gotAfterLink, err := st.SshHosts().GetByWorkerID(ctx, w1.ID)
		require.NoError(t, err)
		assert.Equal(t, hostA1, gotAfterLink.ID)
		assert.Equal(t, w1.ID, gotAfterLink.WorkerID)
		require.NotNil(t, gotAfterLink.LastConnectedAt)
		assert.WithinDuration(t, connTime, *gotAfterLink.LastConnectedAt, time.Second)

		// Linking same worker to hostA2 fails with store.ErrConflict.
		err = st.SshHosts().SetWorkerID(ctx, hostA2, &w1.ID, nil)
		assert.ErrorIs(t, err, store.ErrConflict)

		// Updating worker_id with nil connectedAt preserves last_connected_at.
		require.NoError(t, st.SshHosts().SetWorkerID(ctx, hostA1, &w2.ID, nil))
		gotRelinked, err := st.SshHosts().GetByID(ctx, hostA1)
		require.NoError(t, err)
		assert.Equal(t, w2.ID, gotRelinked.WorkerID)
		require.NotNil(t, gotRelinked.LastConnectedAt)
		assert.WithinDuration(t, connTime, *gotRelinked.LastConnectedAt, time.Second)

		// ClearWorkerID clears linked row and returns it; unlinked worker returns (nil, nil).
		cleared, err := st.SshHosts().ClearWorkerID(ctx, w2.ID)
		require.NoError(t, err)
		require.NotNil(t, cleared)
		assert.Equal(t, hostA1, cleared.ID)
		assert.Empty(t, cleared.WorkerID)

		gotCleared, err := st.SshHosts().GetByID(ctx, hostA1)
		require.NoError(t, err)
		assert.Empty(t, gotCleared.WorkerID)

		unlinked, err := st.SshHosts().ClearWorkerID(ctx, "wrk-not-linked")
		require.NoError(t, err)
		assert.Nil(t, unlinked)

		// Cross-owner Update must return ErrNotFound and leave the owner's row untouched.
		err = st.SshHosts().Update(ctx, store.UpdateSshHostParams{
			ID:              hostA2,
			OwnerUserID:     bobUID,
			CanonicalTarget: "hijacked",
			Config:          store.SshHostConfigPayload{Target: "hijacked", DisplayName: "Hijacked"},
			BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		})
		assert.ErrorIs(t, err, store.ErrNotFound)

		// Update changes encrypted config, target_hash, and enums.
		require.NoError(t, st.SshHosts().Update(ctx, store.UpdateSshHostParams{
			ID:              hostA2,
			OwnerUserID:     aliceUID,
			CanonicalTarget: "devbox-v2",
			Config:          store.SshHostConfigPayload{Target: "devbox-v2", DisplayName: "Dev Box v2"},
			BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD,
			TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
			AutoConnect:     true,
		}))
		updated, err := st.SshHosts().GetByOwnerAndTarget(ctx, aliceUID, "devbox-v2")
		require.NoError(t, err)
		assert.Equal(t, hostA2, updated.ID)
		assert.Equal(t, "Dev Box v2", updated.Config.DisplayName)
		assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD, updated.BinarySource)
		assert.Equal(t, leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT, updated.TransportMode)
		assert.True(t, updated.AutoConnect)

		// Delete single row; second delete returns ErrNotFound.
		require.NoError(t, st.SshHosts().Delete(ctx, hostA2))
		assert.ErrorIs(t, st.SshHosts().Delete(ctx, hostA2), store.ErrNotFound)

		// DeleteByOwner removes Alice's remaining hosts without touching Bob's.
		require.NoError(t, st.SshHosts().DeleteByOwner(ctx, aliceUID))
		aliceAfter, err := st.SshHosts().ListByOwner(ctx, aliceUID)
		require.NoError(t, err)
		assert.Empty(t, aliceAfter)

		bobAfter, err := st.SshHosts().ListByOwner(ctx, bobUID)
		require.NoError(t, err)
		require.Len(t, bobAfter, 1)
		assert.Equal(t, hostB1, bobAfter[0].ID)
	})

	t.Run("zero-id and missing-row guards", func(t *testing.T) {
		st := s.NewStore(t)
		var zeroUID userid.UserID

		list, err := st.SshHosts().ListByOwner(ctx, zeroUID)
		require.NoError(t, err)
		assert.Empty(t, list)

		_, err = st.SshHosts().GetByOwnerAndTarget(ctx, zeroUID, "any")
		assert.ErrorIs(t, err, store.ErrNotFound)

		assert.ErrorIs(t, st.SshHosts().DeleteByOwner(ctx, zeroUID), store.ErrInvalidArgument)
		assert.ErrorIs(t, st.SshHosts().Create(ctx, store.CreateSshHostParams{
			ID:            id.Generate(),
			OwnerUserID:   zeroUID,
			Config:        store.SshHostConfigPayload{Target: "box"},
			BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		}), store.ErrInvalidArgument)
		assert.ErrorIs(t, st.SshHosts().Delete(ctx, "nonexistent"), store.ErrNotFound)
		assert.ErrorIs(t, st.SshHosts().SetWorkerID(ctx, "nonexistent", nil, nil), store.ErrNotFound)
	})
}
