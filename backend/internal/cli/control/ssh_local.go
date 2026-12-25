package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshconfig"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/validate"
	"github.com/leapmux/leapmux/util/version"
)

const (
	localSshHostsFileName       = "ssh-hosts.json"
	localSshHostsVersion        = 1
	localSshFileLockTimeout     = 15 * time.Second
	localSshMaxListPages        = 500
	localSshShutdownTimeout     = 15 * time.Second
	ephemeralSshShutdownTimeout = 45 * time.Second
)

// PersistedLocalSshHost is one saved SSH host entry in <ConfigDir>/ssh-hosts.json.
type PersistedLocalSshHost struct {
	ID              string            `json:"id"`
	HubOrigin       string            `json:"hub_origin,omitempty"`
	UserID          string            `json:"user_id,omitempty"`
	WorkerID        string            `json:"worker_id,omitempty"`
	Config          sshconfig.Payload `json:"config"`
	BinarySource    int32             `json:"binary_source"`
	TransportMode   int32             `json:"transport_mode"`
	AutoConnect     bool              `json:"auto_connect,omitempty"`
	CreatedAtMs     int64             `json:"created_at_ms"`
	UpdatedAtMs     int64             `json:"updated_at_ms"`
	LastConnectedMs int64             `json:"last_connected_at_ms,omitempty"`
}

type localSshHostsFile struct {
	Version   int                     `json:"version"`
	HubOrigin string                  `json:"hub_origin,omitempty"`
	UserID    string                  `json:"user_id,omitempty"`
	Hosts     []PersistedLocalSshHost `json:"hosts"`
}

// LocalSshHostStore manages <ConfigDir>/ssh-hosts.json (mode 0600) for local
// CLI SSH hosts when no online SSH-capable gateway Worker is available or in
// foreground `ssh bridge` and standalone ephemeral runs.
type LocalSshHostStore struct {
	mu   sync.Mutex
	path string
}

// DefaultLocalSshHostStore opens the SSH host store at <ConfigDir>/ssh-hosts.json.
func DefaultLocalSshHostStore() (*LocalSshHostStore, error) {
	dir, err := ConfigDir()
	if err != nil {
		return nil, err
	}
	return &LocalSshHostStore{path: filepath.Join(dir, localSshHostsFileName)}, nil
}

// NewLocalSshHostStore opens a store backed by an explicit file path (for tests).
func NewLocalSshHostStore(path string) *LocalSshHostStore {
	return &LocalSshHostStore{path: path}
}

func (s *LocalSshHostStore) withLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lockPath := s.path + ".lock"
	lockFile, err := filelock.Open(lockPath, false)
	if err != nil {
		return fmt.Errorf("open %s: %w", lockPath, err)
	}
	defer func() { _ = lockFile.Close() }()

	lockCtx, cancel := context.WithTimeout(context.Background(), localSshFileLockTimeout)
	defer cancel()
	if err := filelock.Lock(lockCtx, lockFile); err != nil {
		return fmt.Errorf("lock %s: %w", lockPath, err)
	}
	defer func() { _ = filelock.Unlock(lockFile) }()

	return fn()
}

func (s *LocalSshHostStore) loadLocked() (localSshHostsFile, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return localSshHostsFile{Version: localSshHostsVersion}, nil
		}
		return localSshHostsFile{}, fmt.Errorf("read %s: %w", s.path, err)
	}
	var doc localSshHostsFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return localSshHostsFile{}, fmt.Errorf("parse %s: %w", s.path, err)
	}
	if doc.Version == 0 {
		doc.Version = localSshHostsVersion
	}
	return doc, nil
}

func (s *LocalSshHostStore) saveLocked(doc localSshHostsFile) error {
	doc.Version = localSshHostsVersion
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.path, data, 0o600)
}

func entryMatchesScope(entry PersistedLocalSshHost, doc localSshHostsFile, hubOrigin, userID string) bool {
	wantHub := CanonicalHubURL(hubOrigin)
	wantUser := strings.TrimSpace(userID)
	if wantHub == "" || wantUser == "" {
		return false
	}
	entryHub := CanonicalHubURL(cmp.Or(entry.HubOrigin, doc.HubOrigin))
	entryUser := strings.TrimSpace(cmp.Or(entry.UserID, doc.UserID))
	if entryHub == "" || entryUser == "" {
		return false
	}
	return SameHubURL(entryHub, wantHub) && entryUser == wantUser
}

func persistedToProto(entry PersistedLocalSshHost) *leapmuxv1.SshHost {
	return &leapmuxv1.SshHost{
		Id:       entry.ID,
		WorkerId: entry.WorkerID,
		Config: entry.Config.ToProto(
			leapmuxv1.SshBinarySource(entry.BinarySource),
			leapmuxv1.SshTransportMode(entry.TransportMode),
			entry.AutoConnect,
		),
		Status: &leapmuxv1.SshHostStatus{
			State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
		},
		CreatedAtMs:       entry.CreatedAtMs,
		UpdatedAtMs:       entry.UpdatedAtMs,
		LastConnectedAtMs: entry.LastConnectedMs,
	}
}

// List returns every saved SSH host for (hubOrigin, userID). Both hubOrigin
// and userID must be non-empty; empty scope parameters return an empty slice.
func (s *LocalSshHostStore) List(hubOrigin, userID string) ([]*leapmuxv1.SshHost, error) {
	if CanonicalHubURL(hubOrigin) == "" || strings.TrimSpace(userID) == "" {
		return nil, nil
	}
	var out []*leapmuxv1.SshHost
	err := s.withLock(func() error {
		doc, err := s.loadLocked()
		if err != nil {
			return err
		}
		out = make([]*leapmuxv1.SshHost, 0, len(doc.Hosts))
		for _, entry := range doc.Hosts {
			if entryMatchesScope(entry, doc, hubOrigin, userID) {
				out = append(out, persistedToProto(entry))
			}
		}
		return nil
	})
	return out, err
}

// Upsert creates or updates a saved SSH host matched by canonical target for
// (hubOrigin, userID), preserving existing ID and WorkerID on update.
func (s *LocalSshHostStore) Upsert(hubOrigin, userID string, cfg *leapmuxv1.SshHostConfig) (*leapmuxv1.SshHost, error) {
	hubOrigin = CanonicalHubURL(hubOrigin)
	userID = strings.TrimSpace(userID)
	if hubOrigin == "" || userID == "" {
		return nil, errors.New("hubOrigin and userID are required to store a local SSH host")
	}
	normalized, canon, err := sshworker.NormalizeAndValidateConfig(cfg)
	if err != nil {
		return nil, err
	}

	var result *leapmuxv1.SshHost
	err = s.withLock(func() error {
		doc, err := s.loadLocked()
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		persistedCfg := sshconfig.FromProto(normalized)
		binSrc := int32(normalized.GetBinarySource())
		transport := int32(normalized.GetTransportMode())
		autoConnect := normalized.GetAutoConnect()

		for i := range doc.Hosts {
			entry := &doc.Hosts[i]
			if !entryMatchesScope(*entry, doc, hubOrigin, userID) {
				continue
			}
			existingProto := persistedToProto(*entry)
			existingCanon, cErr := sshworker.CanonicalTarget(existingProto.GetConfig())
			if cErr == nil && existingCanon == canon {
				entry.HubOrigin = hubOrigin
				entry.UserID = userID
				entry.Config = persistedCfg
				entry.BinarySource = binSrc
				entry.TransportMode = transport
				entry.AutoConnect = autoConnect
				entry.UpdatedAtMs = now
				if err := s.saveLocked(doc); err != nil {
					return err
				}
				result = persistedToProto(*entry)
				return nil
			}
		}

		entry := PersistedLocalSshHost{
			ID:            uuid.NewString(),
			HubOrigin:     hubOrigin,
			UserID:        userID,
			Config:        persistedCfg,
			BinarySource:  binSrc,
			TransportMode: transport,
			AutoConnect:   autoConnect,
			CreatedAtMs:   now,
			UpdatedAtMs:   now,
		}
		doc.Hosts = append(doc.Hosts, entry)
		if err := s.saveLocked(doc); err != nil {
			return err
		}
		result = persistedToProto(entry)
		return nil
	})
	return result, err
}

func (s *LocalSshHostStore) updateHostLocked(
	hubOrigin, userID, id string,
	errOnMissing bool,
	mutate func(host *PersistedLocalSshHost, now int64),
) (*leapmuxv1.SshHost, error) {
	hubOrigin = CanonicalHubURL(hubOrigin)
	userID = strings.TrimSpace(userID)
	if hubOrigin == "" || userID == "" {
		return nil, errors.New("hubOrigin and userID are required to update a local SSH host")
	}
	var updated *leapmuxv1.SshHost
	err := s.withLock(func() error {
		doc, err := s.loadLocked()
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		for i := range doc.Hosts {
			if doc.Hosts[i].ID == id && entryMatchesScope(doc.Hosts[i], doc, hubOrigin, userID) {
				doc.Hosts[i].HubOrigin = hubOrigin
				doc.Hosts[i].UserID = userID
				doc.Hosts[i].UpdatedAtMs = now
				mutate(&doc.Hosts[i], now)
				if err := s.saveLocked(doc); err != nil {
					return err
				}
				updated = persistedToProto(doc.Hosts[i])
				return nil
			}
		}
		if errOnMissing {
			return cli.Newf(cli.CodeNotFound, "local SSH host %q not found", id)
		}
		return nil
	})
	return updated, err
}

// SetDisplayName updates the display_name for id in (hubOrigin, userID).
func (s *LocalSshHostStore) SetDisplayName(hubOrigin, userID, id, displayName string) (*leapmuxv1.SshHost, error) {
	cleaned := validate.CleanName(displayName)
	return s.updateHostLocked(hubOrigin, userID, id, true, func(host *PersistedLocalSshHost, _ int64) {
		host.Config.DisplayName = cleaned
	})
}

// SetWorkerID updates the linked Worker ID and last_connected_at_ms for id.
func (s *LocalSshHostStore) SetWorkerID(hubOrigin, userID, id, workerID string) error {
	_, err := s.updateHostLocked(hubOrigin, userID, id, false, func(host *PersistedLocalSshHost, now int64) {
		host.WorkerID = workerID
		if workerID != "" {
			host.LastConnectedMs = now
		}
	})
	return err
}

// Delete removes the host matching id for (hubOrigin, userID) and returns it.
func (s *LocalSshHostStore) Delete(hubOrigin, userID, id string) (*leapmuxv1.SshHost, error) {
	hubOrigin = CanonicalHubURL(hubOrigin)
	userID = strings.TrimSpace(userID)
	if hubOrigin == "" || userID == "" {
		return nil, errors.New("hubOrigin and userID are required to delete a local SSH host")
	}
	var removed *leapmuxv1.SshHost
	err := s.withLock(func() error {
		doc, err := s.loadLocked()
		if err != nil {
			return err
		}
		for i := range doc.Hosts {
			if doc.Hosts[i].ID == id && entryMatchesScope(doc.Hosts[i], doc, hubOrigin, userID) {
				removed = persistedToProto(doc.Hosts[i])
				doc.Hosts = append(doc.Hosts[:i], doc.Hosts[i+1:]...)
				return s.saveLocked(doc)
			}
		}
		return fmt.Errorf("SSH host %q not found", id)
	})
	return removed, err
}

// ResolveSshHostInSlice finds one saved SSH host by exact ID, unique ID prefix
// (>= 4 chars), case-insensitive display name, exact raw target, or canonical target.
func ResolveSshHostInSlice(hosts []*leapmuxv1.SshHost, ref string) (*leapmuxv1.SshHost, []*leapmuxv1.SshHost) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, nil
	}
	// 1. Exact ID match.
	var byID []*leapmuxv1.SshHost
	for _, h := range hosts {
		if h.GetId() == trimmed {
			byID = append(byID, h)
		}
	}
	if len(byID) == 1 {
		return byID[0], nil
	}
	if len(byID) > 1 {
		return nil, byID
	}
	// 2. Canonical target match.
	var wantCanon string
	if c, err := sshworker.CanonicalTarget(&leapmuxv1.SshHostConfig{Target: trimmed}); err == nil {
		wantCanon = c
	}
	var byTarget []*leapmuxv1.SshHost
	for _, h := range hosts {
		if strings.EqualFold(h.GetConfig().GetTarget(), trimmed) {
			byTarget = append(byTarget, h)
			continue
		}
		if wantCanon != "" {
			if c, err := sshworker.CanonicalTarget(h.GetConfig()); err == nil && c == wantCanon {
				byTarget = append(byTarget, h)
			}
		}
	}
	if len(byTarget) == 1 {
		return byTarget[0], nil
	}
	if len(byTarget) > 1 {
		return nil, byTarget
	}
	// 3. Case-insensitive display name match.
	var byName []*leapmuxv1.SshHost
	for _, h := range hosts {
		if dn := strings.TrimSpace(h.GetConfig().GetDisplayName()); dn != "" && strings.EqualFold(dn, trimmed) {
			byName = append(byName, h)
		}
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	if len(byName) > 1 {
		return nil, byName
	}
	// 4. Unique ID prefix (>= 4 chars).
	if len(trimmed) >= 4 {
		var byPrefix []*leapmuxv1.SshHost
		for _, h := range hosts {
			if strings.HasPrefix(h.GetId(), trimmed) {
				byPrefix = append(byPrefix, h)
			}
		}
		if len(byPrefix) == 1 {
			return byPrefix[0], nil
		}
		if len(byPrefix) > 1 {
			return nil, byPrefix
		}
	}
	return nil, nil
}

// IsWorkerOnline reports whether workerID exists on the Hub and is currently online.
func IsWorkerOnline(ctx context.Context, c *HubClient, workerID string) (bool, error) {
	if c == nil || strings.TrimSpace(workerID) == "" {
		return false, nil
	}
	resp, err := c.WorkerManagementService().GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	return resp.GetWorker().GetOnline(), nil
}

func listWorkersOnlineMap(ctx context.Context, c *HubClient) (map[string]bool, error) {
	online := make(map[string]bool)
	cursor := ""
	for range localSshMaxListPages {
		resp, err := c.WorkerManagementService().ListWorkers(ctx, &leapmuxv1.ListWorkersRequest{
			Page: &leapmuxv1.PageRequest{
				Limit:  contracts.MaxPageLimit,
				Cursor: cursor,
			},
		})
		if err != nil {
			return nil, err
		}
		for _, w := range resp.GetWorkers() {
			online[w.GetId()] = w.GetOnline()
		}
		next := resp.GetPage().GetNextCursor()
		if next == "" {
			return online, nil
		}
		if next == cursor {
			return nil, errors.New("list Workers: next-page cursor did not advance")
		}
		cursor = next
	}
	return nil, fmt.Errorf("list Workers: pagination exceeded %d pages", localSshMaxListPages)
}

// LocalSshManager runs sshworker.Supervisor locally inside the CLI process when
// no online SSH-capable gateway Worker is available, or for foreground
// `leapmux ssh bridge` and standalone ephemeral runs.
type LocalSshManager struct {
	Client          *HubClient
	Store           *LocalSshHostStore
	Runner          *sshworker.Runner
	BinaryProvider  *sshworker.BinaryProvider
	LocalBinaryPath string
	// DialPipe, when non-nil, dials an in-process Hub bridge listener directly
	// (such as an ephemeral Solo Hub's BridgeDial) instead of building a
	// hubtransport.Endpoint from Client.HubURL.
	DialPipe       func(ctx context.Context) (net.Conn, error)
	OnStatusChange func(status *leapmuxv1.SshHostStatus)
}

// NewLocalSshManager constructs a local CLI SSH manager for client.
func NewLocalSshManager(client *HubClient, store *LocalSshHostStore) (*LocalSshManager, error) {
	if client == nil {
		return nil, errors.New("the Hub client is required")
	}
	if store == nil {
		var err error
		store, err = DefaultLocalSshHostStore()
		if err != nil {
			return nil, err
		}
	}
	localBin, _ := os.Executable()
	return &LocalSshManager{
		Client:          client,
		Store:           store,
		Runner:          &sshworker.Runner{},
		LocalBinaryPath: localBin,
	}, nil
}

func (m *LocalSshManager) ownerUserID(ctx context.Context) string {
	if m.Client.UserID != "" {
		return m.Client.UserID
	}
	resp, err := m.Client.AuthService().GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	if err == nil && resp.GetSessionReport().GetUser().GetId() != "" {
		m.Client.UserID = resp.GetSessionReport().GetUser().GetId()
		return m.Client.UserID
	}
	return "cli-local"
}

func (m *LocalSshManager) newSupervisor(ctx context.Context, withHubEndpoint bool) (*sshworker.Supervisor, string, func(), error) {
	var (
		ownerID         string
		dialPipe        func(context.Context) (net.Conn, error)
		endpoint        *hubtransport.Endpoint
		cb              sshworker.RegistrationCallbacks
		persistWorkerID func(context.Context, string, string, string) error
	)
	if withHubEndpoint {
		ownerID = m.ownerUserID(ctx)
		if m.DialPipe != nil {
			dialPipe = m.DialPipe
		} else {
			var err error
			endpoint, err = hubtransport.New(m.Client.HubURL)
			if err != nil {
				return nil, "", nil, fmt.Errorf("prepare Hub transport for SSH bridge: %w", err)
			}
		}
		cb = m.newRegistrationCallbacks(ownerID)
		persistWorkerID = func(_ context.Context, ownerUserID, sshHostID, workerID string) error {
			return m.Store.SetWorkerID(m.Client.HubURL, cmp.Or(ownerUserID, ownerID), sshHostID, workerID)
		}
	}
	runner := m.Runner
	if runner == nil {
		runner = &sshworker.Runner{}
	}
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          runner,
		BinaryProvider:  m.BinaryProvider,
		LocalBinaryPath: m.LocalBinaryPath,
		Version:         version.Value,
		Commit:          version.CommitHash,
		DialPipe:        dialPipe,
		Endpoint:        endpoint,
		Callbacks:       cb,
		PersistWorkerID: persistWorkerID,
		OnStatusChange: func(_, _, _ string, status *leapmuxv1.SshHostStatus, _ int64) {
			if m.OnStatusChange != nil && status != nil {
				m.OnStatusChange(status)
			}
		},
	})
	if err != nil {
		if endpoint != nil {
			endpoint.CloseIdleConnections()
		}
		return nil, "", nil, err
	}
	closeEndpoint := func() {
		if endpoint != nil {
			endpoint.CloseIdleConnections()
		}
	}
	return sup, ownerID, closeEndpoint, nil
}

// ListSaved returns saved Distributed SSH hosts from the local store without
// querying the Hub for live Worker online status.
func (m *LocalSshManager) ListSaved(ctx context.Context) ([]*leapmuxv1.SshHost, error) {
	ownerID := m.ownerUserID(ctx)
	return m.Store.List(m.Client.HubURL, ownerID)
}

// List returns saved Distributed SSH hosts enriched with live Hub Worker online
// status in one batched ListWorkers pass.
func (m *LocalSshManager) List(ctx context.Context) ([]*leapmuxv1.SshHost, error) {
	return m.ListWithOnlineMap(ctx, nil)
}

// ListWithOnlineMap returns saved Distributed SSH hosts enriched with live Hub
// Worker online status. When onlineByID is non-nil it reuses that pre-fetched
// map instead of paginating ListWorkers a second time.
func (m *LocalSshManager) ListWithOnlineMap(ctx context.Context, onlineByID map[string]bool) ([]*leapmuxv1.SshHost, error) {
	hosts, err := m.ListSaved(ctx)
	if err != nil {
		return nil, err
	}
	needsCheck := false
	for _, h := range hosts {
		if h.GetWorkerId() != "" {
			needsCheck = true
			break
		}
	}
	if !needsCheck {
		return hosts, nil
	}
	if onlineByID == nil {
		var listErr error
		onlineByID, listErr = listWorkersOnlineMap(ctx, m.Client)
		if listErr != nil {
			// Fallback for narrow scopes or minimal test stubs that do not serve ListWorkers.
			for _, h := range hosts {
				if h.GetWorkerId() == "" {
					continue
				}
				if online, onlineErr := IsWorkerOnline(ctx, m.Client, h.GetWorkerId()); onlineErr == nil && online {
					h.Status = &leapmuxv1.SshHostStatus{
						State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED,
						Stage: leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY,
					}
				}
			}
			return hosts, nil
		}
	}
	for _, h := range hosts {
		if wid := h.GetWorkerId(); wid != "" && onlineByID[wid] {
			h.Status = &leapmuxv1.SshHostStatus{
				State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED,
				Stage: leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY,
			}
		}
	}
	return hosts, nil
}

// Test probes SSH reachability, host key, remote platform, and detected agents locally.
func (m *LocalSshManager) Test(ctx context.Context, cfg *leapmuxv1.SshHostConfig, trustHostKey bool, expectedFingerprint string) (*leapmuxv1.SshTestResult, error) {
	sup, _, closeEndpoint, err := m.newSupervisor(ctx, false)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = sup.Shutdown(context.Background())
		closeEndpoint()
	}()
	return sup.Test(ctx, cfg, sshworker.TestOptions{
		TrustHostKey:               trustHostKey,
		ExpectedHostKeyFingerprint: expectedFingerprint,
	})
}

// LocalConnectOptions configures a local Distributed SSH connect or bridge call.
type LocalConnectOptions struct {
	Config                     *leapmuxv1.SshHostConfig
	OverrideBinaryPath         string
	TrustHostKey               bool
	ExpectedHostKeyFingerprint string
	WaitOnline                 bool
	EphemeralRunID             string
	// ForceDirect overrides AUTO transport to DIRECT for this connect attempt
	// without mutating the persisted transport_mode in ssh-hosts.json.
	ForceDirect bool
	// RestartWorker asks `_ssh-bridge` to gracefully stop and respawn the
	// detached remote Worker with the resolved binary.
	RestartWorker bool
	// RefreshBinary skips the remote cached binary (and remote PATH under AUTO)
	// to re-upload or re-download a fresh binary before launching.
	RefreshBinary bool
}

// StartBridge connects host via a local sshworker.Supervisor and returns the
// updated SshHost alongside a cleanup function that shuts down the supervisor.
// If the host's linked Worker is already online on the Hub and forceBridge,
// RestartWorker, and RefreshBinary are false, it reuses that Worker
// immediately without opening a duplicate bridge.
func (m *LocalSshManager) StartBridge(ctx context.Context, opts LocalConnectOptions, forceBridge bool) (*leapmuxv1.SshHost, func() error, error) {
	ownerID := m.ownerUserID(ctx)
	host, err := m.Store.Upsert(m.Client.HubURL, ownerID, opts.Config)
	if err != nil {
		return nil, nil, err
	}
	if !forceBridge && !opts.RestartWorker && !opts.RefreshBinary && host.GetWorkerId() != "" {
		online, checkErr := IsWorkerOnline(ctx, m.Client, host.GetWorkerId())
		if checkErr == nil && online {
			host.Status = &leapmuxv1.SshHostStatus{
				State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED,
				Stage: leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY,
			}
			return host, func() error { return nil }, nil
		}
	}
	if m.DialPipe == nil && locallisten.IsLocal(m.Client.HubURL) {
		return nil, nil, cli.Usagef("local SSH bridge cannot target local-IPC Hub socket %q directly", m.Client.HubURL).
			WithHint(`use "leapmux ssh connect" through the Solo daemon's built-in gateway Worker, or target a TCP/HTTP(S) Hub with --hub`)
	}
	sup, _, closeEndpoint, err := m.newSupervisor(ctx, true)
	if err != nil {
		return nil, nil, err
	}
	runCfg := proto.CloneOf(host.GetConfig())
	if opts.ForceDirect && runCfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO {
		runCfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT
	}
	directHubURL := m.Client.HubURL
	if m.DialPipe != nil {
		directHubURL = ""
	}
	connectTrust := opts.TrustHostKey
	connectFP := strings.TrimSpace(opts.ExpectedHostKeyFingerprint)
	if connectTrust && connectFP == "" {
		hkRes, hkErr := sup.CheckOrTrustHostKey(ctx, runCfg, false, "")
		if hkErr != nil {
			_ = sup.Shutdown(context.Background())
			closeEndpoint()
			return host, nil, hkErr
		}
		hk := hkRes.GetHostKey()
		switch hkRes.GetState() {
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
			connectTrust = false
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
			_ = sup.Shutdown(context.Background())
			closeEndpoint()
			host.Status = &leapmuxv1.SshHostStatus{
				State:        leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
				ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
				ErrorMessage: hkRes.GetErrorMessage(),
				HostKey:      proto.CloneOf(hk),
			}
			return host, nil, &sshworker.SshError{
				Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
				Message:                cmp.Or(hkRes.GetErrorMessage(), "Remote SSH host key has changed"),
				HostKeyType:            hk.GetKeyType(),
				HostKeyFingerprint:     hk.GetFingerprint(),
				HostKeyKnownHostsEntry: hk.GetKnownHostsEntry(),
			}
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN:
			connectFP = strings.TrimSpace(hk.GetFingerprint())
			if connectFP == "" {
				_ = sup.Shutdown(context.Background())
				closeEndpoint()
				host.Status = &leapmuxv1.SshHostStatus{
					State:        leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
					ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
					ErrorMessage: hkRes.GetErrorMessage(),
					HostKey:      proto.CloneOf(hk),
				}
				return host, nil, &sshworker.SshError{
					Code:        leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
					Message:     cmp.Or(hkRes.GetErrorMessage(), "SSH host key is unknown"),
					HostKeyType: hk.GetKeyType(),
				}
			}
		default:
			_ = sup.Shutdown(context.Background())
			closeEndpoint()
			code := hkRes.GetErrorCode()
			if code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED {
				code = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE
			}
			msg := cmp.Or(hkRes.GetErrorMessage(), "failed to verify SSH host key")
			host.Status = &leapmuxv1.SshHostStatus{
				State:        leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
				ErrorCode:    code,
				ErrorMessage: msg,
			}
			return host, nil, &sshworker.SshError{Code: code, Message: msg}
		}
	}
	spec := sshworker.HostSpec{
		ID:                 host.GetId(),
		OwnerUserID:        ownerID,
		Config:             runCfg,
		WorkerID:           host.GetWorkerId(),
		OverrideBinaryPath: cmp.Or(strings.TrimSpace(opts.OverrideBinaryPath), strings.TrimSpace(os.Getenv(sshworker.EnvSSHWorkerBinary))),
		DirectHubURL:       directHubURL,
		EphemeralRunID:     opts.EphemeralRunID,
	}
	res, err := sup.Connect(ctx, spec, sshworker.ConnectOptions{
		TrustHostKey:               connectTrust,
		ExpectedHostKeyFingerprint: connectFP,
		WaitOnline:                 opts.WaitOnline,
		ForceReconnect:             opts.RestartWorker || opts.RefreshBinary,
		RestartWorker:              opts.RestartWorker,
		RefreshBinary:              opts.RefreshBinary,
	})
	if err != nil {
		_ = sup.Shutdown(context.Background())
		closeEndpoint()
		if res.Status != nil {
			host.Status = res.Status
		}
		return host, nil, err
	}
	if res.WorkerID != "" {
		host.WorkerId = res.WorkerID
	}
	if res.Status != nil {
		host.Status = res.Status
	}
	shutdownTimeout := localSshShutdownTimeout
	if opts.EphemeralRunID != "" {
		shutdownTimeout = ephemeralSshShutdownTimeout
	}
	cleanup := func() error {
		shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		shutErr := sup.Shutdown(shutCtx)
		closeEndpoint()
		return shutErr
	}
	return host, cleanup, nil
}

// StopRemoteWorker stops the remote Worker daemon on host without holding a bridge.
func (m *LocalSshManager) StopRemoteWorker(ctx context.Context, host *leapmuxv1.SshHost) error {
	sup, ownerID, closeEndpoint, err := m.newSupervisor(ctx, true)
	if err != nil {
		return err
	}
	defer func() {
		_ = sup.Shutdown(context.Background())
		closeEndpoint()
	}()
	return sup.StopRemoteWorker(ctx, sshworker.HostSpec{
		ID:           host.GetId(),
		OwnerUserID:  ownerID,
		Config:       host.GetConfig(),
		WorkerID:     host.GetWorkerId(),
		DirectHubURL: m.Client.HubURL,
	})
}

// UpdateDisplayName updates the display_name of one saved local SSH host.
func (m *LocalSshManager) UpdateDisplayName(ctx context.Context, hostID, displayName string) (*leapmuxv1.SshHost, error) {
	return m.Store.SetDisplayName(m.Client.HubURL, m.ownerUserID(ctx), hostID, displayName)
}

// Remove deletes host from local persistence and optionally deregisters its
// linked Worker on the Hub and/or stops the remote Worker daemon.
// DeregisterWorker runs BEFORE StopRemoteWorker so a connected remote Worker
// receives Deregister and clears its remote state.json before shutting down.
// The result says what became of the title key that the Worker knows.
func (m *LocalSshManager) Remove(ctx context.Context, host *leapmuxv1.SshHost, deregisterWorker, stopRemoteWorker bool) (titleKey TitleKeyResult, err error) {
	ownerID := m.ownerUserID(ctx)
	if deregisterWorker && host.GetWorkerId() != "" {
		titleKey, err = m.Client.RemoveWorker(ctx, host.GetWorkerId())
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			return titleKey, err
		}
	}
	if stopRemoteWorker {
		if err := m.StopRemoteWorker(ctx, host); err != nil {
			return titleKey, err
		}
	}
	_, err = m.Store.Delete(m.Client.HubURL, ownerID, host.GetId())
	return titleKey, err
}

func (m *LocalSshManager) newRegistrationCallbacks(userID string) sshworker.RegistrationCallbacks {
	hubOrigin := m.Client.HubURL
	return sshworker.NewConnectRegistrationCallbacks(sshworker.ConnectRegistrationCallbacksConfig{
		Client: m.Client.WorkerManagementService(),
		IsWorkerLinkedElsewhere: func(_ context.Context, sshHostID, workerID string) (bool, error) {
			hosts, err := m.Store.List(hubOrigin, userID)
			if err != nil {
				return false, err
			}
			for _, h := range hosts {
				if h.GetWorkerId() == workerID && h.GetId() != sshHostID {
					return true, nil
				}
			}
			return false, nil
		},
	})
}
