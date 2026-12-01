package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshconfig"
)

const stopRemoteWorkerTimeout = 45 * time.Second

// HubSshCallbacks implements sshworker.RegistrationCallbacks against the
// in-process Hub store, worker manager, and CRDT registry.
type HubSshCallbacks struct {
	Store                    store.Store
	Hasher                   auth.SecretHasher
	WorkerMgr                *workermgr.Manager
	Registry                 *crdt.Registry
	BroadcastSshHostsChanged func(userID string)
}

var _ sshworker.RegistrationCallbacks = (*HubSshCallbacks)(nil)

func (c *HubSshCallbacks) MintRegistrationKey(ctx context.Context, ownerUserID, _ string) (string, string, error) {
	uid, ok := userid.New(ownerUserID)
	if !ok {
		return "", "", errors.New("ssh callbacks: blank owner user ID")
	}
	keyID := id.Generate()
	keySecret := id.Generate()
	expiresAt := time.Now().UTC().Add(RegistrationKeyTTL)
	if err := c.Store.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{
		ID:        keyID,
		KeyHash:   c.Hasher.Hash(keySecret),
		CreatedBy: uid,
		ExpiresAt: expiresAt,
	}); err != nil {
		return "", "", fmt.Errorf("create registration key: %w", err)
	}
	return keyID, keySecret, nil
}

func (c *HubSshCallbacks) RevokeRegistrationKey(ctx context.Context, ownerUserID, keyID string) error {
	uid, ok := userid.New(ownerUserID)
	if !ok || keyID == "" {
		return nil
	}
	_, err := c.Store.RegistrationKeys().SoftDelete(ctx, store.SoftDeleteRegistrationKeyParams{
		ID:        keyID,
		CreatedBy: uid,
	})
	return err
}

func (c *HubSshCallbacks) CheckWorkerExists(ctx context.Context, ownerUserID, sshHostID, workerID string) (bool, error) {
	uid, ok := userid.New(ownerUserID)
	if !ok || workerID == "" {
		return false, nil
	}
	w, err := c.Store.Workers().GetOwned(ctx, store.GetOwnedWorkerParams{
		WorkerID: workerID,
		UserID:   uid,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if w.DeletedAt != nil {
		return false, nil
	}
	linked, err := c.Store.SshHosts().GetByWorkerID(ctx, workerID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	if linked != nil && linked.ID != sshHostID {
		return false, nil
	}
	return true, nil
}

func (c *HubSshCallbacks) SetWorkerID(ctx context.Context, ownerUserID, sshHostID, workerID string) error {
	now := time.Now().UTC()
	var wPtr *string
	if workerID != "" {
		wPtr = &workerID
	}
	if err := c.Store.SshHosts().SetWorkerID(ctx, sshHostID, wPtr, &now); err != nil {
		return err
	}
	if c.BroadcastSshHostsChanged != nil {
		c.BroadcastSshHostsChanged(ownerUserID)
	}
	return nil
}

func (c *HubSshCallbacks) WaitWorkerOnline(ctx context.Context, ownerUserID, workerID string) error {
	if c.WorkerMgr == nil || workerID == "" {
		return nil
	}
	uid, ok := userid.New(ownerUserID)
	if !ok {
		return errors.New("ssh callbacks: blank owner user ID")
	}
	userInfo := &auth.UserInfo{ID: uid}

	for {
		var (
			wakeCh  <-chan struct{}
			release = func() {}
		)
		if c.Registry != nil {
			wakeCh, release = c.Registry.WorkerInventoryWake(ownerUserID)
		}

		conn, err := c.WorkerMgr.ConnForUser(ctx, userInfo, workerID)
		if err != nil {
			release()
			return err
		}
		if conn != nil {
			release()
			return nil
		}
		if wakeCh == nil {
			release()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		select {
		case <-wakeCh:
			release()
		case <-ctx.Done():
			release()
			return ctx.Err()
		}
	}
}

// SshHostServiceDeps configures SshHostService.
type SshHostServiceDeps struct {
	Store                    store.Store
	Supervisor               *sshworker.Supervisor
	WorkerEffects            *WorkerDeregisterEffects
	BroadcastSshHostsChanged func(userID string)
	SshEnabled               bool
	SoloMode                 bool
	DirectHubURL             func(ctx context.Context) string
	OverrideBinaryPath       string
	EphemeralRunID           string
}

// SshHostService implements leapmux.v1.SshHostService on the Hub.
type SshHostService struct {
	store                    store.Store
	supervisor               *sshworker.Supervisor
	workerEffects            *WorkerDeregisterEffects
	broadcastSshHostsChanged func(userID string)
	sshEnabled               bool
	soloMode                 bool
	directHubURL             func(ctx context.Context) string
	overrideBinaryPath       string
	ephemeralRunID           string
}

var _ leapmuxv1connect.SshHostServiceHandler = (*SshHostService)(nil)

// CanUserManageHubSshHosts reports the single Hub rule deciding whether a
// signed-in account may manage SSH hosts through this Hub.
func CanUserManageHubSshHosts(sshEnabled, soloMode, isAdmin bool) bool {
	return sshEnabled && (soloMode || isAdmin)
}

// NewSshHostService builds the Hub's SshHostService handler.
// Always mounted on the Hub Connect mux; when SshEnabled is false, all 9
// mutating and network-probing RPCs return CodeFailedPrecondition.
func NewSshHostService(deps SshHostServiceDeps) *SshHostService {
	return &SshHostService{
		store:                    deps.Store,
		supervisor:               deps.Supervisor,
		workerEffects:            deps.WorkerEffects,
		broadcastSshHostsChanged: deps.BroadcastSshHostsChanged,
		sshEnabled:               deps.SshEnabled,
		soloMode:                 deps.SoloMode,
		directHubURL:             deps.DirectHubURL,
		overrideBinaryPath:       deps.OverrideBinaryPath,
		ephemeralRunID:           deps.EphemeralRunID,
	}
}

// HandleWorkerDeregistered cleans up any SSH host linked to a deregistered
// Worker AFTER Deregister has been delivered to the live Worker.
func (s *SshHostService) HandleWorkerDeregistered(ctx context.Context, workerID, ownerID string) {
	if s == nil || s.store == nil || workerID == "" {
		return
	}
	cleared, err := s.store.SshHosts().ClearWorkerID(ctx, workerID)
	if err != nil || cleared == nil {
		return
	}
	if s.supervisor != nil {
		_ = s.supervisor.Disconnect(ctx, cleared.ID, false)
	}
	if s.broadcastSshHostsChanged != nil {
		if ownerID != "" {
			s.broadcastSshHostsChanged(ownerID)
		} else if cleared.OwnerUserID != "" {
			s.broadcastSshHostsChanged(cleared.OwnerUserID)
		}
	}
}

// StartAutoConnect connects every saved auto_connect SSH host asynchronously
// after the Hub's bridge listener has started serving. In multi-user mode,
// only active administrator accounts are auto-connected.
func (s *SshHostService) StartAutoConnect(ctx context.Context) {
	if s == nil || !s.sshEnabled || s.supervisor == nil || s.store == nil {
		return
	}
	hosts, err := s.store.SshHosts().ListAutoConnect(ctx, !s.soloMode)
	if err != nil {
		return
	}
	for i := range hosts {
		h := hosts[i]
		_, _ = s.supervisor.Connect(ctx, s.hostSpec(ctx, &h), sshworker.ConnectOptions{
			Async: true,
		})
	}
}

func (s *SshHostService) ListSshHosts(ctx context.Context, _ *leapmuxv1.ListSshHostsRequest) (*leapmuxv1.ListSshHostsResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.SshHosts().ListByOwner(ctx, user.ID)
	if err != nil {
		return nil, storeConnectError(err, "list ssh hosts")
	}
	out := make([]*leapmuxv1.SshHost, 0, len(rows))
	for i := range rows {
		out = append(out, s.hostToProto(&rows[i]))
	}
	return &leapmuxv1.ListSshHostsResponse{Hosts: out}, nil
}

func (s *SshHostService) GetSshHost(ctx context.Context, req *leapmuxv1.GetSshHostRequest) (*leapmuxv1.GetSshHostResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.loadOwnedSshHost(ctx, user, req.GetId())
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.GetSshHostResponse{Host: s.hostToProto(row)}, nil
}

func (s *SshHostService) CreateSshHost(ctx context.Context, req *leapmuxv1.CreateSshHostRequest) (*leapmuxv1.CreateSshHostResponse, error) {
	user, err := s.requireSshAccess(ctx)
	if err != nil {
		return nil, err
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	cfg, canonicalTarget, err := validateAndNormalizeSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	hostID := id.Generate()
	err = s.store.SshHosts().Create(ctx, store.CreateSshHostParams{
		ID:              hostID,
		OwnerUserID:     user.ID,
		CanonicalTarget: canonicalTarget,
		Config:          protoToPayload(cfg),
		BinarySource:    cfg.BinarySource,
		TransportMode:   cfg.TransportMode,
		AutoConnect:     cfg.AutoConnect,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, connect.Errorf(connect.CodeAlreadyExists, "an SSH host for %q already exists", cfg.GetTarget())
		}
		return nil, storeConnectError(err, "create ssh host")
	}

	row, err := s.store.SshHosts().GetByID(ctx, hostID)
	if err != nil {
		return nil, storeConnectError(err, "load created ssh host")
	}
	if s.broadcastSshHostsChanged != nil {
		s.broadcastSshHostsChanged(user.ID.String())
	}

	if req.GetConnectNow() && s.supervisor != nil {
		if _, connErr := s.supervisor.Connect(ctx, s.hostSpec(ctx, row), sshworker.ConnectOptions{
			TrustHostKey:               req.GetTrustHostKey(),
			ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
			Async:                      true,
		}); connErr != nil {
			var sshErr *sshworker.SshError
			if !errors.As(connErr, &sshErr) {
				return nil, connectErrorForSsh(connErr)
			}
		}
	}

	return &leapmuxv1.CreateSshHostResponse{Host: s.hostToProto(row)}, nil
}

func (s *SshHostService) UpdateSshHost(ctx context.Context, req *leapmuxv1.UpdateSshHostRequest) (*leapmuxv1.UpdateSshHostResponse, error) {
	user, err := s.requireSshAccess(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := s.loadOwnedSshHost(ctx, user, req.GetId())
	if err != nil {
		return nil, err
	}
	cfg, canonicalTarget, err := validateAndNormalizeSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	newPayload := protoToPayload(cfg)
	connChanged := sshworker.ConnectionFieldsChanged(payloadToProto(existing), cfg)

	err = s.store.SshHosts().Update(ctx, store.UpdateSshHostParams{
		ID:              existing.ID,
		OwnerUserID:     user.ID,
		CanonicalTarget: canonicalTarget,
		Config:          newPayload,
		BinarySource:    cfg.BinarySource,
		TransportMode:   cfg.TransportMode,
		AutoConnect:     cfg.AutoConnect,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, connect.Errorf(connect.CodeAlreadyExists, "an SSH host for %q already exists", cfg.GetTarget())
		}
		return nil, storeConnectError(err, "update ssh host")
	}

	updated, err := s.store.SshHosts().GetByID(ctx, existing.ID)
	if err != nil {
		return nil, storeConnectError(err, "reload ssh host")
	}

	if connChanged && s.supervisor != nil {
		st := s.supervisor.Status(existing.ID)
		if st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED ||
			st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING ||
			st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING {
			_, _ = s.supervisor.Reconnect(ctx, s.hostSpec(ctx, updated), sshworker.ConnectOptions{
				Async: true,
			})
		}
	}

	if s.broadcastSshHostsChanged != nil {
		s.broadcastSshHostsChanged(user.ID.String())
	}
	return &leapmuxv1.UpdateSshHostResponse{Host: s.hostToProto(updated)}, nil
}

func (s *SshHostService) DeleteSshHost(ctx context.Context, req *leapmuxv1.DeleteSshHostRequest) (*leapmuxv1.DeleteSshHostResponse, error) {
	user, err := s.requireSshAccess(ctx)
	if err != nil {
		return nil, err
	}
	host, err := s.loadOwnedSshHost(ctx, user, req.GetId())
	if err != nil {
		return nil, err
	}

	// If deregister_worker is requested, deregister the Worker FIRST while the
	// SSH bridge is still up so the live remote Worker receives Deregister and
	// clears its remote state.json.
	if req.GetDeregisterWorker() && host.WorkerID != "" {
		n, deregErr := s.store.Workers().Deregister(ctx, store.DeregisterWorkerParams{
			ID:           host.WorkerID,
			RegisteredBy: user.ID,
		})
		if deregErr != nil {
			return nil, storeConnectError(deregErr, "deregister linked worker")
		}
		if n > 0 {
			s.workerEffects.Apply(ctx, host.WorkerID, user.ID.String())
		}
	}

	if s.supervisor != nil {
		if req.GetStopRemoteWorker() {
			_ = s.supervisor.Disconnect(ctx, host.ID, false)
			stopCtx, stopCancel := context.WithTimeout(ctx, stopRemoteWorkerTimeout)
			stopErr := s.supervisor.StopRemoteWorker(stopCtx, s.hostSpec(ctx, host))
			stopCancel()
			if stopErr != nil {
				return nil, connectErrorForSsh(stopErr)
			}
		}
		_ = s.supervisor.Remove(ctx, host.ID)
	}

	if err := s.store.SshHosts().Delete(ctx, host.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, storeConnectError(err, "delete ssh host")
	}
	if s.broadcastSshHostsChanged != nil {
		s.broadcastSshHostsChanged(user.ID.String())
	}
	return &leapmuxv1.DeleteSshHostResponse{}, nil
}

func (s *SshHostService) ConnectSshHost(ctx context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error) {
	user, err := s.requireSshAccess(ctx)
	if err != nil {
		return nil, err
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	host, err := s.loadOwnedSshHost(ctx, user, req.GetId())
	if err != nil {
		return nil, err
	}
	if s.supervisor == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "Hub-hosted SSH hosts are disabled on this server")
	}

	_, connErr := s.supervisor.Connect(ctx, s.hostSpec(ctx, host), sshworker.ConnectOptions{
		TrustHostKey:               req.GetTrustHostKey(),
		ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
		WaitOnline:                 req.GetWaitOnline(),
		Async:                      !req.GetWaitOnline(),
	})
	if connErr != nil {
		var sshErr *sshworker.SshError
		if !errors.As(connErr, &sshErr) {
			return nil, connectErrorForSsh(connErr)
		}
	}

	reloaded, err := s.store.SshHosts().GetByID(ctx, host.ID)
	if err == nil {
		host = reloaded
	}
	return &leapmuxv1.ConnectSshHostResponse{Host: s.hostToProto(host)}, nil
}

func (s *SshHostService) DisconnectSshHost(ctx context.Context, req *leapmuxv1.DisconnectSshHostRequest) (*leapmuxv1.DisconnectSshHostResponse, error) {
	user, err := s.requireSshAccess(ctx)
	if err != nil {
		return nil, err
	}
	host, err := s.loadOwnedSshHost(ctx, user, req.GetId())
	if err != nil {
		return nil, err
	}
	if s.supervisor != nil {
		if err := s.supervisor.Disconnect(ctx, host.ID, false); err != nil {
			return nil, connectErrorForSsh(err)
		}
		if req.GetStopRemoteWorker() {
			if err := s.supervisor.StopRemoteWorker(ctx, s.hostSpec(ctx, host)); err != nil {
				return nil, connectErrorForSsh(err)
			}
		}
	}
	if s.broadcastSshHostsChanged != nil {
		s.broadcastSshHostsChanged(user.ID.String())
	}
	return &leapmuxv1.DisconnectSshHostResponse{Host: s.hostToProto(host)}, nil
}

func (s *SshHostService) TestSshHost(ctx context.Context, req *leapmuxv1.TestSshHostRequest) (*leapmuxv1.TestSshHostResponse, error) {
	if _, err := s.requireSshAccess(ctx); err != nil {
		return nil, err
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	cfg, _, err := validateAndNormalizeSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}
	if s.supervisor == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "Hub-hosted SSH hosts are disabled on this server")
	}
	res, err := s.supervisor.Test(ctx, cfg, req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint())
	if err != nil {
		return nil, connectErrorForSsh(err)
	}
	return &leapmuxv1.TestSshHostResponse{Result: res}, nil
}

func (s *SshHostService) TrustSshHostKey(ctx context.Context, req *leapmuxv1.TrustSshHostKeyRequest) (*leapmuxv1.TrustSshHostKeyResponse, error) {
	if _, err := s.requireSshAccess(ctx); err != nil {
		return nil, err
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrust(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	cfg, _, err := validateAndNormalizeSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}
	if s.supervisor == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "Hub-hosted SSH hosts are disabled on this server")
	}
	res, err := s.supervisor.CheckOrTrustHostKey(ctx, cfg, req.GetTrust(), req.GetExpectedHostKeyFingerprint())
	if err != nil {
		return nil, connectErrorForSsh(err)
	}
	return &leapmuxv1.TrustSshHostKeyResponse{Result: res}, nil
}

func (s *SshHostService) DiscoverSshConfigHosts(ctx context.Context, _ *leapmuxv1.DiscoverSshConfigHostsRequest) (*leapmuxv1.DiscoverSshConfigHostsResponse, error) {
	user, err := s.requireSshAccess(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := sshworker.DiscoverSSHConfigHosts(ctx, "")
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("discover ssh config hosts: %w", err))
	}
	savedRows, err := s.store.SshHosts().ListByOwner(ctx, user.ID)
	if err != nil {
		return nil, storeConnectError(err, "list saved ssh hosts")
	}
	savedRefs := make([]sshworker.SavedHostRef, len(savedRows))
	for i := range savedRows {
		row := &savedRows[i]
		savedRefs[i] = sshworker.SavedHostRef{ID: row.ID, Config: payloadToProto(row)}
	}
	sshworker.AnnotateDiscoveredHosts(resp.GetHosts(), savedRefs)
	return resp, nil
}

func (s *SshHostService) EnsureSshHost(ctx context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
	user, err := s.requireSshAccess(ctx)
	if err != nil {
		return nil, err
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	cfg, canonicalTarget, err := validateAndNormalizeSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	var (
		host    *store.SshHost
		created bool
	)
	host, err = s.store.SshHosts().GetByOwnerAndTarget(ctx, user.ID, canonicalTarget)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return nil, storeConnectError(err, "lookup ssh host")
		}
		hostID := id.Generate()
		createErr := s.store.SshHosts().Create(ctx, store.CreateSshHostParams{
			ID:              hostID,
			OwnerUserID:     user.ID,
			CanonicalTarget: canonicalTarget,
			Config:          protoToPayload(cfg),
			BinarySource:    cfg.BinarySource,
			TransportMode:   cfg.TransportMode,
			AutoConnect:     cfg.AutoConnect,
		})
		if createErr != nil {
			if errors.Is(createErr, store.ErrConflict) {
				// Concurrent EnsureSshHost won the race; load the winning row.
				host, err = s.store.SshHosts().GetByOwnerAndTarget(ctx, user.ID, canonicalTarget)
				if err != nil {
					return nil, storeConnectError(err, "reload conflicting ssh host")
				}
			} else {
				return nil, storeConnectError(createErr, "create ssh host")
			}
		} else {
			created = true
			host, err = s.store.SshHosts().GetByID(ctx, hostID)
			if err != nil {
				return nil, storeConnectError(err, "load ensured ssh host")
			}
			if s.broadcastSshHostsChanged != nil {
				s.broadcastSshHostsChanged(user.ID.String())
			}
		}
	}

	if s.supervisor != nil {
		_, connErr := s.supervisor.Connect(ctx, s.hostSpec(ctx, host), sshworker.ConnectOptions{
			TrustHostKey:               req.GetTrustHostKey(),
			ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
			WaitOnline:                 req.GetWaitOnline(),
			Async:                      !req.GetWaitOnline(),
		})
		if connErr != nil {
			var sshErr *sshworker.SshError
			if !errors.As(connErr, &sshErr) {
				return nil, connectErrorForSsh(connErr)
			}
		}
		if reloaded, rErr := s.store.SshHosts().GetByID(ctx, host.ID); rErr == nil {
			host = reloaded
		}
	}

	return &leapmuxv1.EnsureSshHostResponse{
		Host:    s.hostToProto(host),
		Created: created,
	}, nil
}

func (s *SshHostService) requireSshAccess(ctx context.Context) (*auth.UserInfo, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if !s.sshEnabled {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			"Hub-hosted SSH hosts are disabled on this server; run SSH from LeapMux Desktop or CLI, or enable --ssh-enabled on the Hub")
	}
	if !s.soloMode && !user.IsAdmin {
		return nil, connect.NewError(connect.CodePermissionDenied,
			"Hub-hosted SSH host management requires an administrator account")
	}
	return user, nil
}

func (s *SshHostService) loadOwnedSshHost(ctx context.Context, user *auth.UserInfo, hostID string) (*store.SshHost, error) {
	if strings.TrimSpace(hostID) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "id is required")
	}
	if user == nil {
		return nil, connect.NewError(connect.CodeNotFound, "ssh host not found")
	}
	row, err := s.store.SshHosts().GetByID(ctx, hostID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.NewError(connect.CodeNotFound, "ssh host not found")
		}
		return nil, storeConnectError(err, "get ssh host")
	}
	if !user.ID.Matches(row.OwnerUserID) {
		return nil, connect.NewError(connect.CodeNotFound, "ssh host not found")
	}
	return row, nil
}

func (s *SshHostService) hostSpec(ctx context.Context, row *store.SshHost) sshworker.HostSpec {
	directURL := ""
	if s.directHubURL != nil {
		directURL = s.directHubURL(ctx)
	}
	return sshworker.HostSpec{
		ID:                 row.ID,
		OwnerUserID:        row.OwnerUserID,
		Config:             payloadToProto(row),
		WorkerID:           row.WorkerID,
		OverrideBinaryPath: s.overrideBinaryPath,
		DirectHubURL:       directURL,
		EphemeralRunID:     s.ephemeralRunID,
	}
}

func (s *SshHostService) hostToProto(row *store.SshHost) *leapmuxv1.SshHost {
	status := &leapmuxv1.SshHostStatus{
		State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
	}
	workerID := row.WorkerID
	var lastConnectedAtMs int64
	if row.LastConnectedAt != nil {
		lastConnectedAtMs = row.LastConnectedAt.UTC().UnixMilli()
	}
	if s.supervisor != nil {
		liveWorkerID, liveStatus, liveLastMs := s.supervisor.Snapshot(row.ID)
		if liveStatus != nil {
			status = liveStatus
		}
		if workerID == "" && liveWorkerID != "" {
			workerID = liveWorkerID
		}
		if liveLastMs > lastConnectedAtMs {
			lastConnectedAtMs = liveLastMs
		}
	}
	return &leapmuxv1.SshHost{
		Id:                row.ID,
		Config:            payloadToProto(row),
		WorkerId:          workerID,
		Status:            status,
		CreatedAtMs:       row.CreatedAt.UTC().UnixMilli(),
		UpdatedAtMs:       row.UpdatedAt.UTC().UnixMilli(),
		LastConnectedAtMs: lastConnectedAtMs,
	}
}

func validateAndNormalizeSshConfig(in *leapmuxv1.SshHostConfig) (*leapmuxv1.SshHostConfig, string, error) {
	cfg, canonicalTarget, err := sshworker.NormalizeAndValidateConfig(in)
	if err != nil {
		return nil, "", connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if cfg.IdentityFile != "" {
		if err := sshworker.ValidateConfinedIdentityFile(cfg.IdentityFile); err != nil {
			return nil, "", connect.NewError(connect.CodeInvalidArgument, err.Error())
		}
	}
	return cfg, canonicalTarget, nil
}

func protoToPayload(cfg *leapmuxv1.SshHostConfig) sshconfig.Payload {
	return sshconfig.FromProto(cfg)
}

func payloadToProto(row *store.SshHost) *leapmuxv1.SshHostConfig {
	return row.Config.ToProto(row.BinarySource, row.TransportMode, row.AutoConnect)
}

func connectErrorForSsh(err error) error {
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, err.Error())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.NewError(connect.CodeDeadlineExceeded, err.Error())
	}
	if errors.Is(err, sshworker.ErrSupervisorDraining) {
		return connect.NewError(connect.CodeUnavailable, err.Error())
	}
	return wrappedConnectError(connect.CodeInternal, err)
}
