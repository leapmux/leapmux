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
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshconfig"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/util/version"
)

const (
	stopRemoteWorkerTimeout = 45 * time.Second
	sshDrainTimeout         = 10 * time.Second
)

type sshHostCacheEntry struct {
	row    db.SshHost
	config *leapmuxv1.SshHostConfig
}

type sshHostCacheKey struct {
	ownerFilter string
	hubScope    string
}

// sshHostsCache holds decoded ssh_hosts rows per (owner, hub_url) so frequent
// supervisor status and progress callbacks avoid repeated SQLite reads and JSON
// unmarshaling. Data flows strictly one way from SQLite: every DB write bumps
// gen and clears the map, and a read whose gen changed during the query never
// populates a stale snapshot.
type sshHostsCache struct {
	mu    sync.Mutex
	gen   uint64
	loads atomic.Int64
	items map[sshHostCacheKey][]sshHostCacheEntry
}

func (c *sshHostsCache) invalidate() {
	c.mu.Lock()
	c.gen++
	clear(c.items)
	c.mu.Unlock()
}

func (c *sshHostsCache) getOrLoad(
	ctx context.Context,
	key sshHostCacheKey,
	loadFn func(context.Context) ([]db.SshHost, error),
) ([]sshHostCacheEntry, error) {
	c.mu.Lock()
	if entries, ok := c.items[key]; ok {
		c.mu.Unlock()
		return entries, nil
	}
	readGen := c.gen
	c.mu.Unlock()

	c.loads.Add(1)
	rows, err := loadFn(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]sshHostCacheEntry, len(rows))
	for i := range rows {
		entries[i] = sshHostCacheEntry{
			row:    rows[i],
			config: sshRowToConfig(&rows[i]),
		}
	}

	c.mu.Lock()
	if c.gen == readGen {
		if c.items == nil {
			c.items = make(map[sshHostCacheKey][]sshHostCacheEntry)
		}
		c.items[key] = entries
	}
	c.mu.Unlock()
	return entries, nil
}

// sshPublishBatcher suppresses intermediate supervisor status callbacks for hosts
// undergoing a multi-step mutation or startup auto-connect batch, coalescing
// them into a single snapshot broadcast when the batch finishes.
type sshPublishBatcher struct {
	mu       sync.Mutex
	suppress map[string]int
	dirty    map[string]bool
}

func (b *sshPublishBatcher) suppressHost(hostID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.suppress[hostID] > 0 {
		b.dirty[hostID] = true
		return true
	}
	return false
}

func (b *sshPublishBatcher) begin(hostIDs ...string) func(forcePublish bool) bool {
	b.mu.Lock()
	if b.suppress == nil {
		b.suppress = make(map[string]int)
		b.dirty = make(map[string]bool)
	}
	for _, hostID := range hostIDs {
		b.suppress[hostID]++
	}
	b.mu.Unlock()

	var doneOnce sync.Once
	return func(forcePublish bool) bool {
		shouldPublish := false
		doneOnce.Do(func() {
			b.mu.Lock()
			for _, hostID := range hostIDs {
				if n := b.suppress[hostID] - 1; n > 0 {
					b.suppress[hostID] = n
					if forcePublish {
						b.dirty[hostID] = true
					}
				} else {
					delete(b.suppress, hostID)
					wasDirty := b.dirty[hostID]
					delete(b.dirty, hostID)
					if forcePublish || wasDirty {
						shouldPublish = true
					}
				}
			}
			b.mu.Unlock()
		})
		return shouldPublish
	}
}

// registerSshHostHandlers registers every SshHostService method behind the
// worker owner gate and its proto-declared access scope.
func registerSshHostHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.SshHostServiceListSshHostsProcedure, dispatchPlain, svc.handleListSshHosts)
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
		EncryptionMode:  svc.EncryptionMode,
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		AuthBroker:      svc.SshAuthBroker,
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

// sshHubScopeURL returns the canonical Hub scope key for Worker SQLite
// ssh_hosts isolation. HTTP(S) Hub URLs are canonicalized (preserving subpaths)
// while unix:/npipe: Solo endpoints stay verbatim.
func (svc *Service) sshHubScopeURL() string {
	if svc.HubEndpoint != nil {
		if scope := huburl.Canonical(svc.HubEndpoint.URL()); scope != "" {
			return scope
		}
	}
	if svc.DirectHubURL != nil {
		if scope := huburl.Canonical(svc.DirectHubURL(context.Background())); scope != "" {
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
	svc.sshHostsCache.invalidate()
	if !svc.sshPublishBatch.suppressHost(sshHostID) {
		svc.publishSshHosts(ctx, owner)
	}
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
			} else {
				svc.sshHostsCache.invalidate()
			}
		}
	}
	if svc.sshPublishBatch.suppressHost(sshHostID) {
		return
	}
	svc.publishSshHosts(bgCtx(), owner)
}

// startSshAutoConnect launches auto_connect SSH hosts once per owner on a
// background goroutine after the Hub identifies this Worker's registrant.
// Running asynchronously keeps ApplyWorkerIdentity off SQLite and supervisor
// locks on the Hub WebSocket receive loop; Shutdown drains the goroutine
// through sshAutoConnectGate before closing the database.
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
	done, admitted := svc.sshAutoConnectGate.Begin(nil)
	if !admitted {
		svc.sshAutoConnectedOwners.Delete(ownerFilter)
		return
	}
	ctx := svc.sshAutoConnectCtx
	if ctx == nil {
		ctx = bgCtx()
	}
	go func() {
		defer done()
		svc.runSshAutoConnect(ctx, owner, hubScope)
	}()
}

func (svc *Service) runSshAutoConnect(ctx context.Context, owner userid.UserID, hubScope string) {
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		return
	}
	rows, err := svc.Queries.ListAutoConnectSshHostsByOwnerHub(ctx, db.ListAutoConnectSshHostsByOwnerHubParams{
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to list auto-connect ssh hosts", "owner", owner, "error", err)
		}
		return
	}
	if len(rows) == 0 {
		return
	}
	hostIDs := make([]string, len(rows))
	for i := range rows {
		hostIDs[i] = rows[i].ID
	}
	finishPublish := svc.beginSshPublishBatch(owner, hostIDs...)
	defer finishPublish(ctx, false)

	for i := range rows {
		if ctx.Err() != nil || svc.shuttingDown.Load() {
			return
		}
		if err := svc.autoConnectSshHost(ctx, owner, rows[i].ID); err != nil && !errors.Is(err, sshworker.ErrSupervisorDraining) && ctx.Err() == nil {
			slog.Warn("failed to start auto-connect ssh host", "ssh_host_id", rows[i].ID, "error", err)
		}
	}
}

func (svc *Service) autoConnectSshHost(ctx context.Context, owner userid.UserID, hostID string) error {
	opts := sshworker.ConnectOptions{Automatic: true, Async: true, AllowSilentVaultReuse: true}
	release := svc.sshHostAccess.begin(hostID, &opts)
	if release == nil {
		return nil
	}
	defer release()
	row, err := svc.getOwnedSshHost(ctx, owner, hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || !row.AutoConnect {
		return err
	}
	_, err = svc.sshSupervisor.Connect(ctx, svc.sshHostSpec(ctx, &row), opts)
	return err
}

func (svc *Service) beginSshPublishBatch(owner userid.UserID, hostIDs ...string) func(ctx context.Context, forcePublish bool) {
	finish := svc.sshPublishBatch.begin(hostIDs...)
	return func(ctx context.Context, forcePublish bool) {
		if finish(forcePublish) {
			svc.publishSshHosts(ctx, owner)
		}
	}
}

// publishSshHosts builds the owner's SSH host list from the decoded row cache,
// overlays live supervisor snapshots, and broadcasts SshHostsChanged under
// sshPublishMu so overlapping CRUD mutations and supervisor callbacks cannot
// reorder snapshots and resurrect deleted hosts. When owner has no active
// private-event subscribers, it returns immediately without reading SQLite.
func (svc *Service) publishSshHosts(ctx context.Context, owner userid.UserID) {
	if svc.PrivateEvents == nil || svc.Queries == nil || owner.IsZero() || ctx.Err() != nil {
		return
	}
	if !svc.PrivateEvents.HasSubscribers(owner) {
		return
	}
	svc.sshPublishMu.Lock()
	defer svc.sshPublishMu.Unlock()
	if !svc.PrivateEvents.HasSubscribers(owner) {
		return
	}
	hosts, err := svc.listSshHosts(ctx, owner)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read ssh hosts for private-event publish", "owner", owner, "error", err)
		}
		return
	}
	svc.PrivateEvents.PublishSshHostsChanged(owner, hosts)
}

// snapshotSshHostsForPrivateEvents returns the bootstrap SshHostsChanged event
// for WatchWorkerPrivateEvents when SshEnabled is true. Returns (nil, nil) when
// SSH is disabled and returns an error on SQLite read failure so
// SnapshotAndSubscribe fails the stream instead of emitting an empty list.
func (svc *Service) snapshotSshHostsForPrivateEvents(ctx context.Context, owner userid.UserID) ([]*leapmuxv1.WorkerStateUpdate, error) {
	if !svc.SshEnabled || svc.Queries == nil {
		return nil, nil
	}
	svc.sshPublishMu.Lock()
	defer svc.sshPublishMu.Unlock()
	hosts, err := svc.listSshHosts(ctx, owner)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read ssh hosts for private-event bootstrap", "owner", owner, "error", err)
		}
		return nil, err
	}
	return []*leapmuxv1.WorkerStateUpdate{sshHostsChangedUpdate(hosts)}, nil
}

func (svc *Service) loadCachedSshHosts(ctx context.Context, owner userid.UserID, hubScope string) ([]sshHostCacheEntry, error) {
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, nil
	}
	key := sshHostCacheKey{ownerFilter: ownerFilter, hubScope: hubScope}
	return svc.sshHostsCache.getOrLoad(ctx, key, func(loadCtx context.Context) ([]db.SshHost, error) {
		return svc.Queries.ListSshHostsByOwnerHub(loadCtx, db.ListSshHostsByOwnerHubParams{
			OwnerUserID: ownerFilter,
			HubUrl:      hubScope,
		})
	})
}

func (svc *Service) listSshHosts(ctx context.Context, owner userid.UserID) ([]*leapmuxv1.SshHost, error) {
	if owner.IsZero() {
		return nil, nil
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		return nil, nil
	}
	entries, err := svc.loadCachedSshHosts(ctx, owner, hubScope)
	if err != nil {
		return nil, err
	}
	out := make([]*leapmuxv1.SshHost, 0, len(entries))
	for i := range entries {
		out = append(out, svc.sshHostToProtoWithConfig(&entries[i].row, proto.CloneOf(entries[i].config)))
	}
	return out, nil
}

func (svc *Service) handleListSshHosts(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListSshHostsRequest, sender channel.ResponseWriter) {
	if caller.UserID.IsZero() {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	hosts, err := svc.listSshHosts(ctx, caller.UserID)
	if err != nil {
		slog.Error("failed to list ssh hosts", "error", err)
		sendInternalError(sender, "failed to list ssh hosts")
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListSshHostsResponse{Hosts: hosts})
}

func hasAnySshConnectOption(opts *leapmuxv1.SshConnectOptions) bool {
	if opts == nil {
		return false
	}
	return opts.GetTrustHostKey() ||
		opts.GetExpectedHostKeyFingerprint() != "" ||
		opts.GetWaitBootstrapped() ||
		opts.GetRegistrationKey() != "" ||
		opts.GetResetStaleRegistration() ||
		opts.GetRequireResetConfirmation() ||
		strings.TrimSpace(opts.GetDesktopAuthGrantId()) != ""
}

func parseSshConnectOptions(opts *leapmuxv1.SshConnectOptions, target *leapmuxv1.SshRegistrationResetTarget, sender channel.ResponseWriter) (sshworker.ConnectOptions, bool) {
	if err := sshworker.ValidateTrustHostKey(opts.GetTrustHostKey(), opts.GetExpectedHostKeyFingerprint()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return sshworker.ConnectOptions{}, false
	}
	if opts.GetResetStaleRegistration() && opts.GetRequireResetConfirmation() && target == nil {
		sendInvalidArgument(sender, "a confirmed reset requires an exact SSH target")
		return sshworker.ConnectOptions{}, false
	}
	regKey := strings.TrimSpace(opts.GetRegistrationKey())
	if opts.GetResetStaleRegistration() && regKey == "" {
		sendInvalidArgument(sender, "registration_key is required when reset_stale_registration is true")
		return sshworker.ConnectOptions{}, false
	}
	return sshworker.ConnectOptions{
		TrustHostKey:               opts.GetTrustHostKey(),
		ExpectedHostKeyFingerprint: opts.GetExpectedHostKeyFingerprint(),
		RegistrationKey:            regKey,
		ResetStaleRegistration:     opts.GetResetStaleRegistration(),
		RequireResetConfirmation:   opts.GetRequireResetConfirmation(),
		DesktopAuthGrantID:         strings.TrimSpace(opts.GetDesktopAuthGrantId()),
		Async:                      !opts.GetWaitBootstrapped(),
	}, true
}

func (svc *Service) handleCreateSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.CreateSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	var admitted sshworker.ConnectResult
	var connectOpts sshworker.ConnectOptions
	if req.GetConnectNow() {
		var ok bool
		connectOpts, ok = parseSshConnectOptions(req.GetOptions(), nil, sender)
		if !ok {
			return
		}
	} else if hasAnySshConnectOption(req.GetOptions()) {
		sendInvalidArgument(sender, "connect options require connect_now to be true")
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

	hostID := id.Generate()
	release, ok := svc.beginSshHostAccess(hostID, &connectOpts, sender)
	if !ok {
		return
	}
	defer release()
	row, err := svc.Queries.CreateSshHost(ctx, db.CreateSshHostParams{
		ID:            hostID,
		OwnerUserID:   ownerFilter,
		HubUrl:        hubScope,
		TargetHash:    sshTargetHash(canonicalTarget),
		ConfigPayload: payloadJSON,
		BinarySource:  cfg.GetBinarySource(),
		TransportMode: cfg.GetTransportMode(),
		AutoConnect:   cfg.GetAutoConnect(),
	})
	if err != nil {
		if sqlitedb.IsUniqueConstraint(err) {
			_ = sender.SendError(int32(codes.AlreadyExists), fmt.Sprintf("an SSH host for %q already exists", cfg.GetTarget()))
			return
		}
		slog.Error("failed to create ssh host", "error", err)
		sendInternalError(sender, "failed to create ssh host")
		return
	}

	svc.sshHostsCache.invalidate()

	if req.GetConnectNow() {
		if connectOpts.Async {
			finishPublish := svc.beginSshPublishBatch(caller.UserID, row.ID)
			defer finishPublish(bgCtx(), true)
			if admitted, ok = svc.connectSshHost(ctx, &row, connectOpts, sender); !ok {
				return
			}
			finishPublish(bgCtx(), true)
		} else {
			if admitted, ok = svc.connectSshHost(ctx, &row, connectOpts, sender); !ok {
				svc.publishSshHosts(bgCtx(), caller.UserID)
				return
			}
			if reloaded, reloadErr := svc.getOwnedSshHost(ctx, caller.UserID, row.ID); reloadErr == nil {
				row = reloaded
			}
		}
	} else {
		svc.publishSshHosts(ctx, caller.UserID)
	}

	sendProtoResponse(sender, &leapmuxv1.CreateSshHostResponse{Host: svc.sshHostConnectResponse(&row, admitted)})
}

// Connects may join or supersede each other. A mutation invalidates all
// pending reads before touching the row, without waiting for bootstrap.
// The supervisor checks invalidation under its admission lock. An attempt
// admitted before that check is visible to the mutation's teardown.
type sshHostAccess struct {
	mu    sync.Mutex
	hosts map[string]*sshHostReaders // nil while a mutation owns the host
}

type sshHostReaders struct {
	invalidated chan struct{}
	count       int
}

func (a *sshHostAccess) exclusiveLocked(id string) func() {
	a.hosts[id] = nil
	return func() {
		a.mu.Lock()
		delete(a.hosts, id)
		a.mu.Unlock()
	}
}

// A stale review cannot supersede or cancel a pending Connect.
func (a *sshHostAccess) tryExclusive(id string) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, exists := a.hosts[id]; exists {
		return nil
	}
	if a.hosts == nil {
		a.hosts = make(map[string]*sshHostReaders)
	}
	return a.exclusiveLocked(id)
}

func (a *sshHostAccess) begin(id string, connect *sshworker.ConnectOptions) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hosts == nil {
		a.hosts = make(map[string]*sshHostReaders)
	}
	readers, exists := a.hosts[id]
	if exists && readers == nil {
		return nil
	}
	if connect == nil {
		if readers != nil {
			close(readers.invalidated)
		}
		return a.exclusiveLocked(id)
	}
	if readers == nil {
		readers = &sshHostReaders{invalidated: make(chan struct{})}
		a.hosts[id] = readers
	}
	readers.count++
	connect.HostInvalidated = readers.invalidated
	return func() {
		a.mu.Lock()
		readers.count--
		if readers.count == 0 && a.hosts[id] == readers {
			delete(a.hosts, id)
		}
		a.mu.Unlock()
	}
}

func (svc *Service) beginSshHostAccess(id string, connect *sshworker.ConnectOptions, sender channel.ResponseWriter) (func(), bool) {
	release := svc.sshHostAccess.begin(id, connect)
	if release == nil {
		sendFailedPrecondition(sender, "another change to this SSH host is in progress")
	}
	return release, release != nil
}

func (svc *Service) handleUpdateSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.UpdateSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	var admitted sshworker.ConnectResult
	var connectOpts sshworker.ConnectOptions
	if req.GetConnectNow() {
		var ok bool
		connectOpts, ok = parseSshConnectOptions(req.GetOptions(), nil, sender)
		if !ok {
			return
		}
	} else if hasAnySshConnectOption(req.GetOptions()) {
		sendInvalidArgument(sender, "connect options require connect_now to be true")
		return
	}
	release, ok := svc.beginSshHostAccess(req.GetId(), nil, sender)
	if !ok {
		return
	}
	defer release()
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

	oldCfg := sshRowToConfig(&existing)
	oldHash := sshworker.ParkedTestConfigHash(oldCfg)
	newHash := sshworker.ParkedTestConfigHash(cfg)
	connChanged := oldHash != newHash
	updateParams := db.UpdateSshHostConfigParams{
		TargetHash:    sshTargetHash(canonicalTarget),
		ConfigPayload: payloadJSON,
		BinarySource:  cfg.GetBinarySource(),
		TransportMode: cfg.GetTransportMode(),
		AutoConnect:   cfg.GetAutoConnect(),
		ID:            existing.ID,
		OwnerUserID:   ownerFilter,
		HubUrl:        hubScope,
	}
	var updated db.SshHost
	if connChanged {
		tx, txErr := svc.DB.BeginTx(ctx, nil)
		if txErr != nil {
			slog.Error("failed to begin ssh host update transaction", "ssh_host_id", existing.ID, "error", txErr)
			sendInternalError(sender, "failed to update ssh host")
			return
		}
		defer func() { _ = tx.Rollback() }()
		q := svc.Queries.WithTx(tx)
		updated, err = q.UpdateSshHostConfig(ctx, updateParams)
		if err == nil {
			_, err = q.ClearSshHostWorkerLink(ctx, db.ClearSshHostWorkerLinkParams{
				ID:          existing.ID,
				OwnerUserID: ownerFilter,
				HubUrl:      hubScope,
			})
		}
		if err == nil {
			err = tx.Commit()
		}
		if err == nil {
			updated.WorkerID = ""
		}
	} else {
		updated, err = svc.Queries.UpdateSshHostConfig(ctx, updateParams)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			sendNotFoundError(sender, "ssh host not found")
			return
		}
		if sqlitedb.IsUniqueConstraint(err) {
			_ = sender.SendError(int32(codes.AlreadyExists), fmt.Sprintf("an SSH host for %q already exists", cfg.GetTarget()))
			return
		}
		slog.Error("failed to update ssh host", "ssh_host_id", existing.ID, "error", err)
		sendInternalError(sender, "failed to update ssh host")
		return
	}
	svc.sshHostsCache.invalidate()
	if oldHash != newHash {
		svc.sshSupervisor.CancelParkedTestByConfigHash(ownerFilter, hubScope, oldHash)
	}

	if connChanged || req.GetConnectNow() {
		finishPublish := svc.beginSshPublishBatch(caller.UserID, existing.ID)
		defer finishPublish(bgCtx(), true)

		st := svc.sshSupervisor.Status(existing.ID)
		wasActive := st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED ||
			st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING ||
			st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING
		if connChanged {
			// ResetHostConfig stops any active bridge or connect attempt and
			// clears the old supervisor HostSpec (including the previous
			// server's WorkerID) while keeping the host entry so generation
			// increases monotonically.
			svc.sshSupervisor.ResetHostConfig(ctx, existing.ID)
			// Clear worker_id again after ResetHostConfig joins any in-flight
			// attempt so a late persistSshHostWorkerID from the stopped attempt
			// cannot survive.
			if _, clearErr := svc.Queries.ClearSshHostWorkerLink(bgCtx(), db.ClearSshHostWorkerLinkParams{
				ID:          existing.ID,
				OwnerUserID: ownerFilter,
				HubUrl:      hubScope,
			}); clearErr != nil {
				slog.Warn("failed to re-clear ssh host worker link after connection change",
					"ssh_host_id", existing.ID, "error", clearErr)
			}
			updated.WorkerID = ""
			svc.sshHostsCache.invalidate()
		}

		if req.GetConnectNow() {
			if !connChanged && wasActive {
				connectOpts.ForceReconnect = true
			}
			if admitted, ok = svc.connectSshHost(ctx, &updated, connectOpts, sender); !ok {
				return
			}
			if !connectOpts.Async {
				if reloaded, reloadErr := svc.getOwnedSshHost(ctx, caller.UserID, updated.ID); reloadErr == nil {
					updated = reloaded
				}
			}
		} else if connChanged && wasActive {
			admitted, _ = svc.sshSupervisor.Connect(ctx, svc.sshHostSpec(ctx, &updated), sshworker.ConnectOptions{
				Automatic:             true,
				Async:                 true,
				AllowSilentVaultReuse: true,
			})
		}
		finishPublish(bgCtx(), true)
	} else {
		svc.publishSshHosts(ctx, caller.UserID)
	}

	sendProtoResponse(sender, &leapmuxv1.UpdateSshHostResponse{Host: svc.sshHostConnectResponse(&updated, admitted)})
}

func (svc *Service) handleDeleteSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.DeleteSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	release, ok := svc.beginSshHostAccess(req.GetId(), nil, sender)
	if !ok {
		return
	}
	defer release()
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

	var finishPublish func(context.Context, bool)
	if req.GetStopRemoteWorker() {
		finishPublish = svc.beginSshPublishBatch(caller.UserID, host.ID)
		defer finishPublish(bgCtx(), false)
		_ = svc.sshSupervisor.Disconnect(ctx, host.ID, false)
		if !svc.stopRemoteSshWorker(ctx, &host, sender) {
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
	svc.sshHostsCache.invalidate()
	oldHash := sshworker.ParkedTestConfigHash(sshRowToConfig(&host))
	svc.sshSupervisor.CancelParkedTestByConfigHash(ownerFilter, hubScope, oldHash)
	if svc.SshAuthBroker != nil {
		forgetCtx, forgetCancel := context.WithTimeout(bgCtx(), 10*time.Second)
		defer forgetCancel()
		if err := svc.SshAuthBroker.ForgetHostCredentials(forgetCtx, host.ID); err != nil {
			slog.Warn("failed to forget saved SSH host credentials after host deletion",
				"ssh_host_id", host.ID, "error", err)
		}
	}
	if finishPublish != nil {
		finishPublish(bgCtx(), true)
	} else {
		svc.publishSshHosts(ctx, caller.UserID)
	}
	sendProtoResponse(sender, &leapmuxv1.DeleteSshHostResponse{})
}

func (svc *Service) handleConnectSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.ConnectSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	opts, ok := parseSshConnectOptions(req.GetOptions(), req.GetExpectedResetTarget(), sender)
	if !ok {
		return
	}
	opts.ForceReconnect = req.GetForceReconnect()
	opts.RestartWorker = req.GetRestartWorker()
	opts.RefreshBinary = req.GetRefreshBinary()
	target := req.GetExpectedResetTarget()
	if opts.RestartWorker || opts.RefreshBinary {
		if !opts.ForceReconnect {
			sendInvalidArgument(sender, "restart_worker and refresh_binary require force_reconnect to be true")
			return
		}
		if target != nil || opts.ResetStaleRegistration {
			sendInvalidArgument(sender, "restart_worker and refresh_binary cannot be combined with a registration reset")
			return
		}
	}
	if opts.ResetStaleRegistration && (opts.ForceReconnect || opts.RequireResetConfirmation) || target != nil {
		if !opts.ForceReconnect || !opts.ResetStaleRegistration || !opts.RequireResetConfirmation || !opts.Async ||
			opts.TrustHostKey || opts.ExpectedHostKeyFingerprint != "" || target.GetConfig() == nil ||
			strings.TrimSpace(target.GetWorkerId()) == "" || strings.TrimSpace(target.GetRuntimeId()) == "" || target.GetGeneration() == 0 {
			sendInvalidArgument(sender, "a confirmed reset requires a fresh asynchronous connection and the exact SSH target")
			return
		}
		opts.ExpectedResetTarget = target
	}
	access := &opts
	if target != nil {
		access = nil
	}
	release, ok := svc.beginSshHostAccess(req.GetId(), access, sender)
	if !ok {
		return
	}
	defer release()
	host, ok := svc.loadOwnedSshHost(ctx, caller.UserID, req.GetId(), sender)
	if !ok {
		return
	}
	if !svc.requireDirectTransportAvailable(ctx, host.TransportMode, sender) {
		return
	}

	admitted, ok := svc.connectSshHost(ctx, &host, opts, sender)
	if !ok {
		return
	}

	if !opts.Async {
		if reloaded, err := svc.getOwnedSshHost(ctx, caller.UserID, host.ID); err == nil {
			host = reloaded
		}
	}
	sendProtoResponse(sender, &leapmuxv1.ConnectSshHostResponse{Host: svc.sshHostConnectResponse(&host, admitted)})
}

func (svc *Service) handleDisconnectSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.DisconnectSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	release, ok := svc.beginSshHostAccess(req.GetId(), nil, sender)
	if !ok {
		return
	}
	defer release()
	host, ok := svc.loadOwnedSshHost(ctx, caller.UserID, req.GetId(), sender)
	if !ok {
		return
	}
	finishPublish := svc.beginSshPublishBatch(caller.UserID, host.ID)
	if err := svc.sshSupervisor.Disconnect(ctx, host.ID, false); err != nil {
		finishPublish(bgCtx(), false)
		sendSshError(sender, err)
		return
	}
	finishPublish(bgCtx(), true)

	if req.GetStopRemoteWorker() && !svc.stopRemoteSshWorker(ctx, &host, sender) {
		return
	}
	sendProtoResponse(sender, &leapmuxv1.DisconnectSshHostResponse{Host: svc.sshHostToProto(&host)})
}

func (svc *Service) handleTestSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.TestSshHostRequest, sender channel.ResponseWriter) {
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
	ownerFilter, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	hubScope := svc.sshHubScopeURL()
	res, err := svc.sshSupervisor.Test(ctx, cfg, sshworker.TestOptions{
		TrustHostKey:               req.GetTrustHostKey(),
		ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
		DesktopAuthGrantID:         strings.TrimSpace(req.GetDesktopAuthGrantId()),
		OwnerUserID:                ownerFilter,
		HubScope:                   hubScope,
	})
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
	if caller.UserID.IsZero() {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	if hubScope := svc.sshHubScopeURL(); hubScope != "" {
		savedEntries, listErr := svc.loadCachedSshHosts(ctx, caller.UserID, hubScope)
		if listErr != nil {
			slog.Error("failed to list saved ssh hosts for discovery annotation", "error", listErr)
			sendInternalError(sender, "failed to list saved ssh hosts")
			return
		}
		savedRefs := make([]sshworker.SavedHostRef, len(savedEntries))
		for i := range savedEntries {
			savedRefs[i] = sshworker.SavedHostRef{
				ID:     savedEntries[i].row.ID,
				Config: proto.CloneOf(savedEntries[i].config),
			}
		}
		sshworker.AnnotateDiscoveredHosts(resp.GetHosts(), savedRefs)
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleEnsureSshHost(ctx context.Context, caller channel.Caller, req *leapmuxv1.EnsureSshHostRequest, sender channel.ResponseWriter) {
	if !svc.requireSshEnabled(sender) || svc.refuseIfShuttingDown(sender) {
		return
	}
	opts, ok := parseSshConnectOptions(req.GetOptions(), nil, sender)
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
			if sqlitedb.IsUniqueConstraint(err) {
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
			svc.sshHostsCache.invalidate()
		}
	}

	// The target lookup and a concurrent creator can both return a row
	// that another request changes before this admission.
	release, ok := svc.beginSshHostAccess(host.ID, &opts, sender)
	if !ok {
		return
	}
	defer release()
	host, ok = svc.loadOwnedSshHost(ctx, caller.UserID, host.ID, sender)
	if !ok {
		return
	}
	if host.TargetHash != targetHash {
		sendFailedPrecondition(sender, "the saved SSH target changed")
		return
	}
	if !svc.requireDirectTransportAvailable(ctx, host.TransportMode, sender) {
		if created {
			svc.publishSshHosts(bgCtx(), caller.UserID)
		}
		return
	}

	var admitted sshworker.ConnectResult
	if created && opts.Async {
		finishPublish := svc.beginSshPublishBatch(caller.UserID, host.ID)
		defer finishPublish(bgCtx(), true)
		if admitted, ok = svc.connectSshHost(ctx, &host, opts, sender); !ok {
			return
		}
		finishPublish(bgCtx(), true)
	} else if admitted, ok = svc.connectSshHost(ctx, &host, opts, sender); !ok {
		if created {
			svc.publishSshHosts(bgCtx(), caller.UserID)
		}
		return
	}

	if !opts.Async {
		if reloaded, err := svc.getOwnedSshHost(ctx, caller.UserID, host.ID); err == nil {
			host = reloaded
		}
	}
	sendProtoResponse(sender, &leapmuxv1.EnsureSshHostResponse{
		Host:    svc.sshHostConnectResponse(&host, admitted),
		Created: created,
	})
}

// connectSshHost starts or joins a supervisor Connect call for row. Domain
// SshErrors are already recorded in the host's status snapshot and returned in
// the RPC response Host. Non-domain errors (cancellation, draining, internal
// faults) are sent to sender and return false.
func (svc *Service) connectSshHost(ctx context.Context, row *db.SshHost, opts sshworker.ConnectOptions, sender channel.ResponseWriter) (sshworker.ConnectResult, bool) {
	result, err := svc.sshSupervisor.Connect(ctx, svc.sshHostSpec(ctx, row), opts)
	if err != nil {
		var sshErr *sshworker.SshError
		if !errors.As(err, &sshErr) {
			sendSshError(sender, err)
			return sshworker.ConnectResult{}, false
		}
	}
	if !opts.Async {
		// Synchronous calls reload the saved row after bootstrap.
		return sshworker.ConnectResult{}, true
	}
	return result, true
}

// Async acknowledgments must identify the admitted attempt even when
// another client has already replaced it by the time publication finishes.
func (svc *Service) sshHostConnectResponse(row *db.SshHost, admitted sshworker.ConnectResult) *leapmuxv1.SshHost {
	if admitted.Status == nil {
		return svc.sshHostToProto(row)
	}
	return sshHostSnapshot(row, sshRowToConfig(row), admitted.WorkerID, admitted.Status, admitted.LastConnectedAtMs)
}

func (svc *Service) stopRemoteSshWorker(ctx context.Context, host *db.SshHost, sender channel.ResponseWriter) bool {
	stopCtx, stopCancel := context.WithTimeout(ctx, stopRemoteWorkerTimeout)
	defer stopCancel()
	if err := svc.sshSupervisor.StopRemoteWorker(stopCtx, svc.sshHostSpec(ctx, host)); err != nil {
		sendSshError(sender, err)
		return false
	}
	return true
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

func (svc *Service) getOwnedSshHost(ctx context.Context, owner userid.UserID, hostID string) (db.SshHost, error) {
	ownerFilter, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.SshHost{}, sql.ErrNoRows
	}
	hubScope := svc.sshHubScopeURL()
	if hubScope == "" {
		return db.SshHost{}, sql.ErrNoRows
	}
	return svc.Queries.GetSshHostByID(ctx, db.GetSshHostByIDParams{
		ID:          hostID,
		OwnerUserID: ownerFilter,
		HubUrl:      hubScope,
	})
}

func (svc *Service) loadOwnedSshHost(ctx context.Context, owner userid.UserID, hostID string, sender channel.ResponseWriter) (db.SshHost, bool) {
	if strings.TrimSpace(hostID) == "" {
		sendInvalidArgument(sender, "id is required")
		return db.SshHost{}, false
	}
	row, err := svc.getOwnedSshHost(ctx, owner, hostID)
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

func (svc *Service) sshHostSpec(ctx context.Context, row *db.SshHost) sshworker.HostSpec {
	return sshworker.HostSpec{
		ID:                 row.ID,
		OwnerUserID:        row.OwnerUserID,
		HubScope:           row.HubUrl,
		Config:             sshRowToConfig(row),
		WorkerID:           row.WorkerID,
		OverrideBinaryPath: strings.TrimSpace(os.Getenv(sshworker.EnvSSHWorkerBinary)),
		DirectHubURL:       svc.resolveDirectHubURL(ctx),
	}
}

func (svc *Service) sshHostToProto(row *db.SshHost) *leapmuxv1.SshHost {
	return svc.sshHostToProtoWithConfig(row, sshRowToConfig(row))
}

func (svc *Service) sshHostToProtoWithConfig(row *db.SshHost, cfg *leapmuxv1.SshHostConfig) *leapmuxv1.SshHost {
	status := &leapmuxv1.SshHostStatus{
		State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
	}
	workerID := row.WorkerID
	var lastConnectedAtMs int64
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
		lastConnectedAtMs = liveLastMs
	}
	return sshHostSnapshot(row, cfg, workerID, status, lastConnectedAtMs)
}

func sshHostSnapshot(row *db.SshHost, cfg *leapmuxv1.SshHostConfig, workerID string, status *leapmuxv1.SshHostStatus, lastConnectedAtMs int64) *leapmuxv1.SshHost {
	if row.LastConnectedAt.Valid {
		lastConnectedAtMs = max(lastConnectedAtMs, row.LastConnectedAt.Time.UTC().UnixMilli())
	}
	return &leapmuxv1.SshHost{
		Id:                row.ID,
		Config:            cfg,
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

// sendSshError translates an SSH domain or transport error into an inner-RPC
// error without ever emitting codes.Unavailable (which triggers exponential
// worker-RPC retries on the frontend).
func sendSshError(sender channel.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		_ = sender.SendError(int32(codes.Canceled), err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		_ = sender.SendError(int32(codes.DeadlineExceeded), err.Error())
	case errors.Is(err, sshworker.ErrHostChanged), errors.Is(err, sshworker.ErrSupervisorDraining), errors.Is(err, sshworker.ErrResetTargetChanged), errors.Is(err, sshworker.ErrResetPolicyConflict):
		sendFailedPrecondition(sender, err.Error())
	default:
		sendInternalError(sender, err.Error())
	}
}
