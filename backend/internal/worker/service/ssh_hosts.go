package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	sqlite3 "modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshconfig"
	"github.com/leapmux/leapmux/util/version"
)

const (
	stopRemoteWorkerTimeout = 45 * time.Second
	sshDrainTimeout         = 10 * time.Second
)

// registerSshHostHandlers registers every SshHostService method behind the
// worker owner gate and its proto-declared access scope.
func registerSshHostHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceListSshHostsProcedure, dispatchPlain, svc.handleListSshHosts)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceGetSshHostProcedure, dispatchPlain, svc.handleGetSshHost)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, dispatchPlain, svc.handleCreateSshHost)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, dispatchPlain, svc.handleUpdateSshHost)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, dispatchPlain, svc.handleDeleteSshHost)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, dispatchPlain, svc.handleConnectSshHost)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, dispatchPlain, svc.handleDisconnectSshHost)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceTestSshHostProcedure, dispatchPlain, svc.handleTestSshHost)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, dispatchPlain, svc.handleTrustSshHostKey)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceDiscoverSshConfigHostsProcedure, dispatchPlain, svc.handleDiscoverSshConfigHosts)
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, dispatchPlain, svc.handleEnsureSshHost)
}

// newWorkerSshSupervisor builds the Worker-owned SSH supervisor.
// ConfineIdentityFileToSSHDir is always true, LocalBinaryPath uses only
// ControlCLI without falling back to os.Executable, and HubBridgeDial takes
// strict precedence over HubEndpoint so Solo mode never dials local IPC.
func newWorkerSshSupervisor(svc *Service) *sshworker.Supervisor {
	var dialPipe func(context.Context) (net.Conn, error)
	var endpoint *hubtransport.Endpoint
	if svc.HubBridgeDial != nil {
		dialPipe = svc.HubBridgeDial
	} else {
		endpoint = svc.HubEndpoint
	}
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          &sshworker.Runner{ConfineIdentityFileToSSHDir: true},
		LocalBinaryPath: svc.ControlCLI,
		Version:         version.Value,
		Commit:          version.CommitHash,
		DialPipe:        dialPipe,
		Endpoint:        endpoint,
		Clock:           svc.Clock,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	if err != nil {
		panic(fmt.Sprintf("service.New: create ssh supervisor: %v", err))
	}
	return sup
}

// canonicalHubScopeURL canonicalizes http/https Hub origins and preserves
// unix:/npipe: Solo endpoints verbatim so Worker SQLite ssh_hosts rows stay
// isolated per Hub across restarts and URL spelling differences.
func canonicalHubScopeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "unix:") || strings.HasPrefix(lower, "npipe:") {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return strings.TrimRight(trimmed, "/")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme == "http" || scheme == "https") && u.Host != "" {
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if ip := net.ParseIP(host); ip != nil {
			host = ip.String()
		}
		port := u.Port()
		if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
			port = ""
		}
		if port != "" {
			return scheme + "://" + net.JoinHostPort(host, port)
		}
		if strings.Contains(host, ":") {
			return scheme + "://[" + host + "]"
		}
		return scheme + "://" + host
	}
	return strings.TrimRight(trimmed, "/")
}

func (svc *Service) sshHubScopeURL() string {
	if svc.HubEndpoint != nil {
		if scope := canonicalHubScopeURL(svc.HubEndpoint.URL()); scope != "" {
			return scope
		}
	}
	if svc.DirectHubURL != nil {
		if scope := canonicalHubScopeURL(svc.DirectHubURL(context.Background())); scope != "" {
			return scope
		}
	}
	return ""
}

func (svc *Service) resolveDirectHubURL(ctx context.Context) string {
	var raw string
	if svc.DirectHubURL != nil {
		raw = svc.DirectHubURL(ctx)
	} else if svc.HubEndpoint != nil {
		raw = svc.HubEndpoint.URL()
	}
	raw = strings.TrimSpace(raw)
	if !sshworker.IsValidDirectHubURL(raw) {
		return ""
	}
	return raw
}

func (svc *Service) persistSshHostWorkerID(ctx context.Context, ownerUserID, sshHostID, workerID string) error {
	owner, ok := userid.New(ownerUserID)
	if !ok {
		owner = svc.RegisteredBy()
	}
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		return errors.New("ssh persist worker id: owner user ID is missing")
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		return errors.New("ssh persist worker id: hub scope URL is missing")
	}
	var lastConnected sqltime.SQLiteNullTime
	if workerID != "" {
		lastConnected = sqltime.SQLiteNullTimeOf(svc.Clock.Now().UTC())
	}
	_, err := svc.Queries.UpdateSshHostWorkerLink(ctx, db.UpdateSshHostWorkerLinkParams{
		WorkerID:        workerID,
		LastConnectedAt: lastConnected,
		ID:              sshHostID,
		OwnerUserID:     ownerFilter,
		HubUrl:          hubScope,
	})
	if err != nil {
		return err
	}
	svc.publishSshHosts(ctx, owner)
	return nil
}

func (svc *Service) handleSshStatusChange(ownerUserID, sshHostID, workerID string, status *leapmuxv1.SshHostStatus, _ int64) {
	owner, ok := userid.New(ownerUserID)
	if !ok {
		owner = svc.RegisteredBy()
	}
	ownerFilter, filterOK := userid.OwnerFilter(owner)
	if !filterOK {
		return
	}
	if workerID == "" && status.GetStage() == leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED {
		if hubScope := svc.sshHubScopeURL(); hubScope != "" {
			if _, err := svc.Queries.ClearSshHostWorkerLink(bgCtx(), db.ClearSshHostWorkerLinkParams{
				ID:          sshHostID,
				OwnerUserID: ownerFilter,
				HubUrl:      hubScope,
			}); err != nil {
				slog.Warn("failed to clear ssh host worker link after remote worker deletion",
					"ssh_host_id", sshHostID, "error", err)
			}
		}
	}
	svc.publishSshHosts(bgCtx(), owner)
}

// startSshAutoConnect starts auto_connect SSH hosts once per owner after the
// Hub identifies this Worker's registrant. Callers must not hold ownerChangeMu.
func (svc *Service) startSshAutoConnect(owner userid.UserID) {
	if !svc.SshEnabled || svc.sshSupervisor == nil || svc.Queries == nil || svc.shuttingDown.Load() {
		return
	}
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		return
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		return
	}
	if _, loaded := svc.sshAutoConnectedOwners.LoadOrStore(ownerFilter, struct{}{}); loaded {
		return
	}
	ctx := bgCtx()
	rows, err := svc.Queries.ListAutoConnectSshHostsByOwnerHub(ctx, db.ListAutoConnectSshHostsByOwnerHubParams{
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	})
	if err != nil {
		slog.Warn("failed to list auto-connect ssh hosts", "owner", owner, "error", err)
		return
	}
	for i := range rows {
		row := rows[i]
		if _, err := svc.sshSupervisor.Connect(ctx, svc.sshHostSpec(ctx, &row), sshworker.ConnectOptions{
			Async: true,
		}); err != nil {
			slog.Warn("failed to start auto-connect ssh host",
				"ssh_host_id", row.ID, "error", err)
		}
	}
}

// publishSshHosts reads SQLite rows, overlays live supervisor snapshots, and
// broadcasts SshHostsChanged under sshPublishMu so overlapping CRUD mutations
// and supervisor callbacks cannot reorder snapshots and resurrect deleted hosts.
func (svc *Service) publishSshHosts(ctx context.Context, owner userid.UserID) {
	if svc.PrivateEvents == nil || svc.Queries == nil || owner.IsZero() {
		return
	}
	svc.sshPublishMu.Lock()
	defer svc.sshPublishMu.Unlock()
	hosts, err := svc.listSshHostsLocked(ctx, owner)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read ssh hosts for private-event publish", "owner", owner, "error", err)
		}
		return
	}
	svc.PrivateEvents.PublishSshHostsChanged(owner, hosts)
}

// snapshotSshHostsForPrivateEvents returns the bootstrap SshHostsChanged event
// for WatchWorkerPrivateEvents when SshEnabled is true. Returns nil when SSH is
// disabled or when SQLite read fails so a transient DB error never wipes client
// state with an empty list.
func (svc *Service) snapshotSshHostsForPrivateEvents(ctx context.Context, owner userid.UserID) []*leapmuxv1.WorkerPrivateEvent {
	if !svc.SshEnabled || svc.Queries == nil {
		return nil
	}
	svc.sshPublishMu.Lock()
	defer svc.sshPublishMu.Unlock()
	hosts, err := svc.listSshHostsLocked(ctx, owner)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read ssh hosts for private-event bootstrap", "owner", owner, "error", err)
		}
		return nil
	}
	return []*leapmuxv1.WorkerPrivateEvent{sshHostsChangedEvent(hosts)}
}

func (svc *Service) listSshHostsLocked(ctx context.Context, owner userid.UserID) ([]*leapmuxv1.SshHost, error) {
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, nil
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		return nil, nil
	}
	rows, err := svc.Queries.ListSshHostsByOwnerHub(ctx, db.ListSshHostsByOwnerHubParams{
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*leapmuxv1.SshHost, 0, len(rows))
	for i := range rows {
		out = append(out, svc.sshHostToProto(&rows[i]))
	}
	return out, nil
}

func (svc *Service) handleListSshHosts(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListSshHostsRequest, sender channel.ResponseWriter) {
	ownerFilter, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		sendProtoResponse(sender, &leapmuxv1.ListSshHostsResponse{})
		return
	}
	rows, err := svc.Queries.ListSshHostsByOwnerHub(ctx, db.ListSshHostsByOwnerHubParams{
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	})
	if err != nil {
		slog.Error("failed to list ssh hosts", "error", err)
		sendInternalError(sender, "failed to list ssh hosts")
		return
	}
	out := make([]*leapmuxv1.SshHost, 0, len(rows))
	for i := range rows {
		out = append(out, svc.sshHostToProto(&rows[i]))
	}
	sendProtoResponse(sender, &leapmuxv1.ListSshHostsResponse{Hosts: out})
}

func (svc *Service) handleGetSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.GetSshHostRequest, sender channel.ResponseWriter) {
	row, ok := svc.loadOwnedSshHost(ctx, caller.UserID, req.GetId(), sender)
	if !ok {
		return
	}
	sendProtoResponse(sender, &leapmuxv1.GetSshHostResponse{Host: svc.sshHostToProto(&row)})
}

func (svc *Service) handleCreateSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.CreateSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	cfg, canonicalTarget, ok := svc.validateAndNormalizeSshConfigForMutation(ctx, req.GetConfig(), sender)
	if !ok {
		return
	}
	ownerFilter, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	hubScope, ok := svc.requireSshHubScope(sender)
	if !ok {
		return
	}
	payloadJSON, err := marshalSshPayload(cfg)
	if err != nil {
		slog.Error("failed to marshal ssh host config", "error", err)
		sendInternalError(sender, "failed to encode ssh host config")
		return
	}

	row, err := svc.Queries.CreateSshHost(ctx, db.CreateSshHostParams{
		ID:            id.Generate(),
		OwnerUserID:   ownerFilter,
		HubUrl:        hubScope,
		TargetHash:    sshTargetHash(canonicalTarget),
		ConfigPayload: payloadJSON,
		BinarySource:  cfg.GetBinarySource(),
		TransportMode: cfg.GetTransportMode(),
		AutoConnect:   cfg.GetAutoConnect(),
	})
	if err != nil {
		if isSQLiteUniqueConstraint(err) {
			_ = sender.SendError(int32(codes.AlreadyExists), fmt.Sprintf("an SSH host for %q already exists", cfg.GetTarget()))
			return
		}
		slog.Error("failed to create ssh host", "error", err)
		sendInternalError(sender, "failed to create ssh host")
		return
	}

	svc.publishSshHosts(ctx, caller.UserID)

	if req.GetConnectNow() {
		if _, connErr := svc.sshSupervisor.Connect(ctx, svc.sshHostSpec(ctx, &row), sshworker.ConnectOptions{
			TrustHostKey:               req.GetTrustHostKey(),
			ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
			RegistrationKey:            strings.TrimSpace(req.GetRegistrationKey()),
			Async:                      true,
		}); connErr != nil {
			var sshErr *sshworker.SshError
			if !errors.As(connErr, &sshErr) {
				sendSshError(sender, connErr)
				return
			}
		}
	}

	sendProtoResponse(sender, &leapmuxv1.CreateSshHostResponse{Host: svc.sshHostToProto(&row)})
}

func (svc *Service) handleUpdateSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.UpdateSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	existing, ok := svc.loadOwnedSshHost(ctx, caller.UserID, req.GetId(), sender)
	if !ok {
		return
	}
	cfg, canonicalTarget, ok := svc.validateAndNormalizeSshConfigForMutation(ctx, req.GetConfig(), sender)
	if !ok {
		return
	}
	ownerFilter, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	hubScope, ok := svc.requireSshHubScope(sender)
	if !ok {
		return
	}
	payloadJSON, err := marshalSshPayload(cfg)
	if err != nil {
		slog.Error("failed to marshal ssh host config", "error", err)
		sendInternalError(sender, "failed to encode ssh host config")
		return
	}

	connChanged := sshworker.ConnectionFieldsChanged(sshRowToConfig(&existing), cfg)
	updated, err := svc.Queries.UpdateSshHostConfig(ctx, db.UpdateSshHostConfigParams{
		TargetHash:    sshTargetHash(canonicalTarget),
		ConfigPayload: payloadJSON,
		BinarySource:  cfg.GetBinarySource(),
		TransportMode: cfg.GetTransportMode(),
		AutoConnect:   cfg.GetAutoConnect(),
		ID:            existing.ID,
		OwnerUserID:   ownerFilter,
		HubUrl:        hubScope,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			sendNotFoundError(sender, "ssh host not found")
			return
		}
		if isSQLiteUniqueConstraint(err) {
			_ = sender.SendError(int32(codes.AlreadyExists), fmt.Sprintf("an SSH host for %q already exists", cfg.GetTarget()))
			return
		}
		slog.Error("failed to update ssh host", "ssh_host_id", existing.ID, "error", err)
		sendInternalError(sender, "failed to update ssh host")
		return
	}

	if connChanged {
		st := svc.sshSupervisor.Status(existing.ID)
		if st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED ||
			st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING ||
			st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING {
			_, _ = svc.sshSupervisor.Reconnect(ctx, svc.sshHostSpec(ctx, &updated), sshworker.ConnectOptions{
				Async: true,
			})
		}
	}

	svc.publishSshHosts(ctx, caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.UpdateSshHostResponse{Host: svc.sshHostToProto(&updated)})
}

func (svc *Service) handleDeleteSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.DeleteSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	host, ok := svc.loadOwnedSshHost(ctx, caller.UserID, req.GetId(), sender)
	if !ok {
		return
	}
	ownerFilter, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	hubScope, ok := svc.requireSshHubScope(sender)
	if !ok {
		return
	}

	if req.GetStopRemoteWorker() {
		_ = svc.sshSupervisor.Disconnect(ctx, host.ID, false)
		stopCtx, stopCancel := context.WithTimeout(ctx, stopRemoteWorkerTimeout)
		stopErr := svc.sshSupervisor.StopRemoteWorker(stopCtx, svc.sshHostSpec(ctx, &host))
		stopCancel()
		if stopErr != nil {
			sendSshError(sender, stopErr)
			return
		}
	}
	_ = svc.sshSupervisor.Remove(ctx, host.ID)

	if _, err := svc.Queries.DeleteSshHost(ctx, db.DeleteSshHostParams{
		ID:          host.ID,
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	}); err != nil {
		slog.Error("failed to delete ssh host", "ssh_host_id", host.ID, "error", err)
		sendInternalError(sender, "failed to delete ssh host")
		return
	}
	svc.publishSshHosts(ctx, caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.DeleteSshHostResponse{})
}

func (svc *Service) handleConnectSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.ConnectSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	regKey := strings.TrimSpace(req.GetRegistrationKey())
	if req.GetResetStaleRegistration() && regKey == "" {
		sendInvalidArgument(sender, "registration_key is required when reset_stale_registration is true")
		return
	}
	host, ok := svc.loadOwnedSshHost(ctx, caller.UserID, req.GetId(), sender)
	if !ok {
		return
	}
	if !svc.requireDirectTransportAvailable(ctx, host.TransportMode, sender) {
		return
	}

	_, connErr := svc.sshSupervisor.Connect(ctx, svc.sshHostSpec(ctx, &host), sshworker.ConnectOptions{
		TrustHostKey:               req.GetTrustHostKey(),
		ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
		WaitBootstrapped:           req.GetWaitBootstrapped(),
		RegistrationKey:            regKey,
		ResetStaleRegistration:     req.GetResetStaleRegistration(),
		Async:                      !req.GetWaitBootstrapped(),
	})
	if connErr != nil {
		var sshErr *sshworker.SshError
		if !errors.As(connErr, &sshErr) {
			sendSshError(sender, connErr)
			return
		}
	}

	if reloaded, ok := svc.reloadOwnedSshHost(ctx, caller.UserID, host.ID); ok {
		host = reloaded
	}
	sendProtoResponse(sender, &leapmuxv1.ConnectSshHostResponse{Host: svc.sshHostToProto(&host)})
}

func (svc *Service) handleDisconnectSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.DisconnectSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	host, ok := svc.loadOwnedSshHost(ctx, caller.UserID, req.GetId(), sender)
	if !ok {
		return
	}
	if err := svc.sshSupervisor.Disconnect(ctx, host.ID, false); err != nil {
		sendSshError(sender, err)
		return
	}
	if req.GetStopRemoteWorker() {
		stopCtx, stopCancel := context.WithTimeout(ctx, stopRemoteWorkerTimeout)
		stopErr := svc.sshSupervisor.StopRemoteWorker(stopCtx, svc.sshHostSpec(ctx, &host))
		stopCancel()
		if stopErr != nil {
			sendSshError(sender, stopErr)
			return
		}
	}
	svc.publishSshHosts(ctx, caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.DisconnectSshHostResponse{Host: svc.sshHostToProto(&host)})
}

func (svc *Service) handleTestSshHost(ctx context.Context, _ channel.Caller, req *leapmuxv1.TestSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	cfg, _, ok := validateSshConfigSyntax(req.GetConfig(), sender)
	if !ok {
		return
	}
	res, err := svc.sshSupervisor.Test(ctx, cfg, req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint())
	if err != nil {
		sendSshError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.TestSshHostResponse{Result: res})
}

func (svc *Service) handleTrustSshHostKey(ctx context.Context, _ channel.Caller, req *leapmuxv1.TrustSshHostKeyRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrust(), req.GetExpectedHostKeyFingerprint()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	cfg, _, ok := validateSshConfigSyntax(req.GetConfig(), sender)
	if !ok {
		return
	}
	res, err := svc.sshSupervisor.CheckOrTrustHostKey(ctx, cfg, req.GetTrust(), req.GetExpectedHostKeyFingerprint())
	if err != nil {
		sendSshError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.TrustSshHostKeyResponse{Result: res})
}

func (svc *Service) handleDiscoverSshConfigHosts(ctx context.Context, caller channel.Caller, _ *leapmuxv1.DiscoverSshConfigHostsRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	resp, err := sshworker.DiscoverSSHConfigHosts(ctx, "")
	if err != nil {
		slog.Error("failed to discover ssh config hosts", "error", err)
		sendInternalError(sender, "failed to discover ssh config hosts")
		return
	}
	ownerFilter, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	if hubScope := svc.sshHubScopeURL(); hubScope != "" {
		savedRows, listErr := svc.Queries.ListSshHostsByOwnerHub(ctx, db.ListSshHostsByOwnerHubParams{
			OwnerUserID: ownerFilter,
			HubUrl:      hubScope,
		})
		if listErr != nil {
			slog.Error("failed to list saved ssh hosts for discovery annotation", "error", listErr)
			sendInternalError(sender, "failed to list saved ssh hosts")
			return
		}
		savedRefs := make([]sshworker.SavedHostRef, len(savedRows))
		for i := range savedRows {
			row := &savedRows[i]
			savedRefs[i] = sshworker.SavedHostRef{ID: row.ID, Config: sshRowToConfig(row)}
		}
		sshworker.AnnotateDiscoveredHosts(resp.GetHosts(), savedRefs)
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleEnsureSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.EnsureSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	regKey := strings.TrimSpace(req.GetRegistrationKey())
	if req.GetResetStaleRegistration() && regKey == "" {
		sendInvalidArgument(sender, "registration_key is required when reset_stale_registration is true")
		return
	}
	cfg, canonicalTarget, ok := svc.validateAndNormalizeSshConfigForMutation(ctx, req.GetConfig(), sender)
	if !ok {
		return
	}
	ownerFilter, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	hubScope, ok := svc.requireSshHubScope(sender)
	if !ok {
		return
	}

	targetHash := sshTargetHash(canonicalTarget)
	var (
		host    db.SshHost
		created bool
	)
	host, err := svc.Queries.GetSshHostByTargetHash(ctx, db.GetSshHostByTargetHashParams{
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
		TargetHash:  targetHash,
	})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("failed to look up ssh host by target", "error", err)
			sendInternalError(sender, "failed to look up ssh host")
			return
		}
		payloadJSON, marshalErr := marshalSshPayload(cfg)
		if marshalErr != nil {
			slog.Error("failed to marshal ssh host config", "error", marshalErr)
			sendInternalError(sender, "failed to encode ssh host config")
			return
		}
		host, err = svc.Queries.CreateSshHost(ctx, db.CreateSshHostParams{
			ID:            id.Generate(),
			OwnerUserID:   ownerFilter,
			HubUrl:        hubScope,
			TargetHash:    targetHash,
			ConfigPayload: payloadJSON,
			BinarySource:  cfg.GetBinarySource(),
			TransportMode: cfg.GetTransportMode(),
			AutoConnect:   cfg.GetAutoConnect(),
		})
		if err != nil {
			if isSQLiteUniqueConstraint(err) {
				// Concurrent EnsureSshHost won the race; load the winning row.
				host, err = svc.Queries.GetSshHostByTargetHash(ctx, db.GetSshHostByTargetHashParams{
					OwnerUserID: ownerFilter,
					HubUrl:      hubScope,
					TargetHash:  targetHash,
				})
				if err != nil {
					slog.Error("failed to reload conflicting ssh host", "error", err)
					sendInternalError(sender, "failed to load ssh host")
					return
				}
			} else {
				slog.Error("failed to create ensured ssh host", "error", err)
				sendInternalError(sender, "failed to create ssh host")
				return
			}
		} else {
			created = true
			svc.publishSshHosts(ctx, caller.UserID)
		}
	}

	if !svc.requireDirectTransportAvailable(ctx, host.TransportMode, sender) {
		return
	}

	_, connErr := svc.sshSupervisor.Connect(ctx, svc.sshHostSpec(ctx, &host), sshworker.ConnectOptions{
		TrustHostKey:               req.GetTrustHostKey(),
		ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
		WaitBootstrapped:           req.GetWaitBootstrapped(),
		RegistrationKey:            regKey,
		ResetStaleRegistration:     req.GetResetStaleRegistration(),
		Async:                      !req.GetWaitBootstrapped(),
	})
	if connErr != nil {
		var sshErr *sshworker.SshError
		if !errors.As(connErr, &sshErr) {
			sendSshError(sender, connErr)
			return
		}
	}

	if reloaded, ok := svc.reloadOwnedSshHost(ctx, caller.UserID, host.ID); ok {
		host = reloaded
	}
	sendProtoResponse(sender, &leapmuxv1.EnsureSshHostResponse{
		Host:    svc.sshHostToProto(&host),
		Created: created,
	})
}

func (svc *Service) requireSshEnabled(sender channel.ResponseWriter) bool {
	if svc.SshEnabled && svc.sshSupervisor != nil {
		return true
	}
	sendFailedPrecondition(sender, "SSH host supervision is disabled on this worker")
	return false
}

func (svc *Service) requireSshHubScope(sender channel.ResponseWriter) (string, bool) {
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		sendFailedPrecondition(sender, "worker has no configured Hub URL for SSH host storage")
		return "", false
	}
	return hubScope, true
}

func (svc *Service) requireDirectTransportAvailable(ctx context.Context, mode leapmuxv1.SshTransportMode, sender channel.ResponseWriter) bool {
	if mode != leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT {
		return true
	}
	if svc.resolveDirectHubURL(ctx) != "" {
		return true
	}
	sendFailedPrecondition(sender, "direct SSH transport mode requires a reachable HTTP(S) Hub URL; use Auto or Bridge transport mode")
	return false
}

func (svc *Service) validateAndNormalizeSshConfigForMutation(ctx context.Context, in *leapmuxv1.SshHostConfig, sender channel.ResponseWriter) (*leapmuxv1.SshHostConfig, string, bool) {
	cfg, canonicalTarget, ok := validateSshConfigSyntax(in, sender)
	if !ok {
		return nil, "", false
	}
	if !svc.requireDirectTransportAvailable(ctx, cfg.GetTransportMode(), sender) {
		return nil, "", false
	}
	return cfg, canonicalTarget, true
}

func validateSshConfigSyntax(in *leapmuxv1.SshHostConfig, sender channel.ResponseWriter) (*leapmuxv1.SshHostConfig, string, bool) {
	cfg, canonicalTarget, err := sshworker.NormalizeAndValidateConfig(in)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return nil, "", false
	}
	if cfg.GetIdentityFile() != "" {
		if err := sshworker.ValidateConfinedIdentityFile(cfg.GetIdentityFile()); err != nil {
			sendInvalidArgument(sender, err.Error())
			return nil, "", false
		}
	}
	return cfg, canonicalTarget, true
}

func (svc *Service) loadOwnedSshHost(ctx context.Context, owner userid.UserID, hostID string, sender channel.ResponseWriter) (db.SshHost, bool) {
	if strings.TrimSpace(hostID) == "" {
		sendInvalidArgument(sender, "id is required")
		return db.SshHost{}, false
	}
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		sendNotFoundError(sender, "ssh host not found")
		return db.SshHost{}, false
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		sendNotFoundError(sender, "ssh host not found")
		return db.SshHost{}, false
	}
	row, err := svc.Queries.GetSshHostByID(ctx, db.GetSshHostByIDParams{
		ID:          hostID,
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			sendNotFoundError(sender, "ssh host not found")
			return db.SshHost{}, false
		}
		slog.Error("failed to get ssh host", "ssh_host_id", hostID, "error", err)
		sendInternalError(sender, "failed to get ssh host")
		return db.SshHost{}, false
	}
	return row, true
}

func (svc *Service) reloadOwnedSshHost(ctx context.Context, owner userid.UserID, hostID string) (db.SshHost, bool) {
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.SshHost{}, false
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		return db.SshHost{}, false
	}
	row, err := svc.Queries.GetSshHostByID(ctx, db.GetSshHostByIDParams{
		ID:          hostID,
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	})
	if err != nil {
		return db.SshHost{}, false
	}
	return row, true
}

func (svc *Service) sshHostSpec(ctx context.Context, row *db.SshHost) sshworker.HostSpec {
	return sshworker.HostSpec{
		ID:                 row.ID,
		OwnerUserID:        row.OwnerUserID,
		Config:             sshRowToConfig(row),
		WorkerID:           row.WorkerID,
		OverrideBinaryPath: strings.TrimSpace(os.Getenv(sshworker.EnvSSHWorkerBinary)),
		DirectHubURL:       svc.resolveDirectHubURL(ctx),
	}
}

func (svc *Service) sshHostToProto(row *db.SshHost) *leapmuxv1.SshHost {
	status := &leapmuxv1.SshHostStatus{
		State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
	}
	workerID := row.WorkerID
	var lastConnectedAtMs int64
	if row.LastConnectedAt.Valid {
		lastConnectedAtMs = row.LastConnectedAt.Time.UTC().UnixMilli()
	}
	if svc.sshSupervisor != nil {
		liveWorkerID, liveStatus, liveLastMs := svc.sshSupervisor.Snapshot(row.ID)
		if liveStatus != nil {
			status = liveStatus
		}
		if liveWorkerID != "" {
			workerID = liveWorkerID
		} else if liveStatus.GetStage() == leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED {
			workerID = ""
		}
		if liveLastMs > lastConnectedAtMs {
			lastConnectedAtMs = liveLastMs
		}
	}
	return &leapmuxv1.SshHost{
		Id:                row.ID,
		Config:            sshRowToConfig(row),
		WorkerId:          workerID,
		Status:            status,
		CreatedAtMs:       row.CreatedAt.Time.UTC().UnixMilli(),
		UpdatedAtMs:       row.UpdatedAt.Time.UTC().UnixMilli(),
		LastConnectedAtMs: lastConnectedAtMs,
	}
}

func sshTargetHash(canonicalTarget string) string {
	sum := sha256.Sum256([]byte(canonicalTarget))
	return hex.EncodeToString(sum[:])
}

func marshalSshPayload(cfg *leapmuxv1.SshHostConfig) (string, error) {
	b, err := json.Marshal(sshconfig.FromProto(cfg))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func sshRowToConfig(row *db.SshHost) *leapmuxv1.SshHostConfig {
	var payload sshconfig.Payload
	if err := json.Unmarshal([]byte(row.ConfigPayload), &payload); err != nil {
		slog.Warn("failed to unmarshal stored ssh host payload", "ssh_host_id", row.ID, "error", err)
	}
	return payload.ToProto(row.BinarySource, row.TransportMode, row.AutoConnect)
}

func isSQLiteUniqueConstraint(err error) bool {
	var sqliteErr *sqlite3.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code()
	return code == sqlitelib.SQLITE_CONSTRAINT_UNIQUE || code == sqlitelib.SQLITE_CONSTRAINT_PRIMARYKEY
}

// sendSshError translates an SSH domain or transport error into an inner-RPC
// error without ever emitting codes.Unavailable (which triggers exponential
// worker-RPC retries on the frontend).
func sendSshError(sender channel.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		_ = sender.SendError(int32(codes.Canceled), err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		_ = sender.SendError(int32(codes.DeadlineExceeded), err.Error())
	case errors.Is(err, sshworker.ErrSupervisorDraining):
		sendFailedPrecondition(sender, err.Error())
	default:
		sendInternalError(sender, err.Error())
	}
}
