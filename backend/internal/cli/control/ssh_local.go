package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/version"
)

const (
	localSshHostsFileName = "ssh-hosts.json"
	localSshHostsVersion  = 1
)

// PersistedLocalSshConfig is the JSON configuration stored inside
// <ConfigDir>/ssh-hosts.json for CLI Distributed SSH hosts.
type PersistedLocalSshConfig struct {
	Target          string   `json:"target"`
	DisplayName     string   `json:"display_name,omitempty"`
	User            string   `json:"user,omitempty"`
	Port            int32    `json:"port,omitempty"`
	IdentityFile    string   `json:"identity_file,omitempty"`
	ProxyJump       string   `json:"proxy_jump,omitempty"`
	RemoteDataDir   string   `json:"remote_data_dir,omitempty"`
	ForwardAgent    bool     `json:"forward_agent,omitempty"`
	ExtraSshOptions []string `json:"extra_ssh_options,omitempty"`
}

// PersistedLocalSshHost is one saved SSH host entry in <ConfigDir>/ssh-hosts.json.
type PersistedLocalSshHost struct {
	ID              string                  `json:"id"`
	HubOrigin       string                  `json:"hub_origin,omitempty"`
	UserID          string                  `json:"user_id,omitempty"`
	WorkerID        string                  `json:"worker_id,omitempty"`
	Config          PersistedLocalSshConfig `json:"config"`
	BinarySource    int32                   `json:"binary_source"`
	TransportMode   int32                   `json:"transport_mode"`
	AutoConnect     bool                    `json:"auto_connect,omitempty"`
	CreatedAtMs     int64                   `json:"created_at_ms"`
	UpdatedAtMs     int64                   `json:"updated_at_ms"`
	LastConnectedMs int64                   `json:"last_connected_at_ms,omitempty"`
}

type localSshHostsFile struct {
	Version   int                     `json:"version"`
	HubOrigin string                  `json:"hub_origin,omitempty"`
	UserID    string                  `json:"user_id,omitempty"`
	Hosts     []PersistedLocalSshHost `json:"hosts"`
}

// LocalSshHostStore manages <ConfigDir>/ssh-hosts.json (mode 0600) for CLI
// Distributed-mode SSH hosts when the target Hub has ssh_hosts_enabled == false.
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

// Path returns the on-disk file path.
func (s *LocalSshHostStore) Path() string { return s.path }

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

func (s *LocalSshHostStore) saveLocked(doc localSshHostsFile, hubOrigin, userID string) error {
	doc.Version = localSshHostsVersion
	if hubOrigin != "" {
		doc.HubOrigin = hubOrigin
	}
	if userID != "" {
		doc.UserID = userID
	}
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
	entryHub := entry.HubOrigin
	if entryHub == "" {
		entryHub = doc.HubOrigin
	}
	entryUser := entry.UserID
	if entryUser == "" {
		entryUser = doc.UserID
	}
	if hubOrigin != "" && entryHub != "" && !strings.EqualFold(strings.TrimRight(entryHub, "/"), strings.TrimRight(hubOrigin, "/")) {
		return false
	}
	if userID != "" && entryUser != "" && entryUser != userID {
		return false
	}
	return true
}

func persistedToProto(entry PersistedLocalSshHost) *leapmuxv1.SshHost {
	binSrc := leapmuxv1.SshBinarySource(entry.BinarySource)
	if binSrc == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED {
		binSrc = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	}
	transport := leapmuxv1.SshTransportMode(entry.TransportMode)
	if transport == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED {
		transport = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO
	}
	return &leapmuxv1.SshHost{
		Id:       entry.ID,
		WorkerId: entry.WorkerID,
		Config: &leapmuxv1.SshHostConfig{
			Target:          entry.Config.Target,
			DisplayName:     entry.Config.DisplayName,
			User:            entry.Config.User,
			Port:            entry.Config.Port,
			IdentityFile:    entry.Config.IdentityFile,
			ProxyJump:       entry.Config.ProxyJump,
			RemoteDataDir:   entry.Config.RemoteDataDir,
			BinarySource:    binSrc,
			TransportMode:   transport,
			AutoConnect:     entry.AutoConnect,
			ForwardAgent:    entry.Config.ForwardAgent,
			ExtraSshOptions: slices.Clone(entry.Config.ExtraSshOptions),
		},
		Status: &leapmuxv1.SshHostStatus{
			State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
		},
		CreatedAtMs:       entry.CreatedAtMs,
		UpdatedAtMs:       entry.UpdatedAtMs,
		LastConnectedAtMs: entry.LastConnectedMs,
	}
}

func protoConfigToPersisted(cfg *leapmuxv1.SshHostConfig) (PersistedLocalSshConfig, int32, int32, bool) {
	binSrc := cfg.GetBinarySource()
	if binSrc == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED {
		binSrc = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	}
	transport := cfg.GetTransportMode()
	if transport == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED {
		transport = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO
	}
	return PersistedLocalSshConfig{
		Target:          strings.TrimSpace(cfg.GetTarget()),
		DisplayName:     strings.TrimSpace(cfg.GetDisplayName()),
		User:            strings.TrimSpace(cfg.GetUser()),
		Port:            cfg.GetPort(),
		IdentityFile:    strings.TrimSpace(cfg.GetIdentityFile()),
		ProxyJump:       strings.TrimSpace(cfg.GetProxyJump()),
		RemoteDataDir:   strings.TrimSpace(cfg.GetRemoteDataDir()),
		ForwardAgent:    cfg.GetForwardAgent(),
		ExtraSshOptions: slices.Clone(cfg.GetExtraSshOptions()),
	}, int32(binSrc), int32(transport), cfg.GetAutoConnect()
}

// List returns every saved SSH host for (hubOrigin, userID).
func (s *LocalSshHostStore) List(hubOrigin, userID string) ([]*leapmuxv1.SshHost, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]*leapmuxv1.SshHost, 0, len(doc.Hosts))
	for _, entry := range doc.Hosts {
		if entryMatchesScope(entry, doc, hubOrigin, userID) {
			out = append(out, persistedToProto(entry))
		}
	}
	return out, nil
}

// Upsert creates or updates a saved SSH host matched by canonical target for
// (hubOrigin, userID), preserving existing ID and WorkerID on update.
func (s *LocalSshHostStore) Upsert(hubOrigin, userID string, cfg *leapmuxv1.SshHostConfig) (*leapmuxv1.SshHost, error) {
	if err := sshworker.ValidateConfig(cfg); err != nil {
		return nil, err
	}
	canon, err := sshworker.CanonicalTarget(cfg)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	persistedCfg, binSrc, transport, autoConnect := protoConfigToPersisted(cfg)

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
			if err := s.saveLocked(doc, hubOrigin, userID); err != nil {
				return nil, err
			}
			return persistedToProto(*entry), nil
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
	if err := s.saveLocked(doc, hubOrigin, userID); err != nil {
		return nil, err
	}
	return persistedToProto(entry), nil
}

// SetWorkerID updates the linked Worker ID and last_connected_at_ms for id.
func (s *LocalSshHostStore) SetWorkerID(hubOrigin, userID, id, workerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadLocked()
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for i := range doc.Hosts {
		if doc.Hosts[i].ID == id && entryMatchesScope(doc.Hosts[i], doc, hubOrigin, userID) {
			doc.Hosts[i].WorkerID = workerID
			doc.Hosts[i].UpdatedAtMs = now
			if workerID != "" {
				doc.Hosts[i].LastConnectedMs = now
			}
			return s.saveLocked(doc, hubOrigin, userID)
		}
	}
	return nil
}

// Delete removes the host matching id for (hubOrigin, userID) and returns it.
func (s *LocalSshHostStore) Delete(hubOrigin, userID, id string) (*leapmuxv1.SshHost, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	for i := range doc.Hosts {
		if doc.Hosts[i].ID == id && entryMatchesScope(doc.Hosts[i], doc, hubOrigin, userID) {
			removed := persistedToProto(doc.Hosts[i])
			doc.Hosts = append(doc.Hosts[:i], doc.Hosts[i+1:]...)
			if err := s.saveLocked(doc, hubOrigin, userID); err != nil {
				return nil, err
			}
			return removed, nil
		}
	}
	return nil, fmt.Errorf("SSH host %q not found", id)
}

// ResolveHost finds one saved SSH host by exact ID, unique ID prefix (>= 4 chars),
// case-insensitive display name, exact raw target, or canonical target.
func ResolveSshHostInSlice(hosts []*leapmuxv1.SshHost, ref string) (*leapmuxv1.SshHost, []*leapmuxv1.SshHost) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, nil
	}
	// 1. Exact ID match.
	for _, h := range hosts {
		if h.GetId() == trimmed {
			return h, nil
		}
	}
	// 2. Canonical target match.
	var wantCanon string
	if c, err := sshworker.CanonicalTarget(&leapmuxv1.SshHostConfig{Target: trimmed}); err == nil {
		wantCanon = c
	}
	for _, h := range hosts {
		if strings.EqualFold(h.GetConfig().GetTarget(), trimmed) {
			return h, nil
		}
		if wantCanon != "" {
			if c, err := sshworker.CanonicalTarget(h.GetConfig()); err == nil && c == wantCanon {
				return h, nil
			}
		}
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

// HubSshEnabled reports whether the connected Hub runs Hub-side SSH supervision.
func HubSshEnabled(ctx context.Context, c *HubClient) (bool, error) {
	if c == nil {
		return false, errors.New("hub client is nil")
	}
	resp, err := c.SystemService().GetSystemInfo(ctx, &leapmuxv1.GetSystemInfoRequest{})
	if err != nil {
		return false, err
	}
	return resp.GetSshHostsEnabled(), nil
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

// LocalSshManager runs sshworker.Supervisor locally inside the CLI process when
// connected to a Distributed Hub whose ssh_hosts_enabled flag is false.
type LocalSshManager struct {
	Client          *HubClient
	Store           *LocalSshHostStore
	Runner          *sshworker.Runner
	BinaryProvider  *sshworker.BinaryProvider
	LocalBinaryPath string
	OnStatusChange  func(status *leapmuxv1.SshHostStatus)
}

// NewLocalSshManager constructs a CLI Distributed-mode SSH manager for client.
func NewLocalSshManager(client *HubClient, store *LocalSshHostStore) (*LocalSshManager, error) {
	if client == nil {
		return nil, errors.New("hub client is required")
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

func (m *LocalSshManager) newSupervisor(ctx context.Context) (*sshworker.Supervisor, string, error) {
	ownerID := m.ownerUserID(ctx)
	endpoint, err := hubtransport.New(m.Client.HubURL)
	if err != nil {
		return nil, "", fmt.Errorf("prepare Hub transport for SSH bridge: %w", err)
	}
	cb := &cliSshCallbacks{
		client:    m.Client,
		store:     m.Store,
		hubOrigin: m.Client.HubURL,
		userID:    ownerID,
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
		Endpoint:        endpoint,
		Callbacks:       cb,
		OnStatusChange: func(_, _, _ string, status *leapmuxv1.SshHostStatus, _ int64) {
			if m.OnStatusChange != nil && status != nil {
				m.OnStatusChange(status)
			}
		},
	})
	if err != nil {
		return nil, "", err
	}
	return sup, ownerID, nil
}

// EffectiveOverrideBinary returns overridePath when non-empty, else $LEAPMUX_SSH_WORKER_BINARY.
func EffectiveOverrideBinary(overridePath string) string {
	if trimmed := strings.TrimSpace(overridePath); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(os.Getenv("LEAPMUX_SSH_WORKER_BINARY"))
}

// List returns saved Distributed SSH hosts enriched with live Hub Worker online status.
func (m *LocalSshManager) List(ctx context.Context) ([]*leapmuxv1.SshHost, error) {
	ownerID := m.ownerUserID(ctx)
	hosts, err := m.Store.List(m.Client.HubURL, ownerID)
	if err != nil {
		return nil, err
	}
	for _, h := range hosts {
		if h.GetWorkerId() == "" {
			continue
		}
		online, onlineErr := IsWorkerOnline(ctx, m.Client, h.GetWorkerId())
		if onlineErr == nil && online {
			h.Status = &leapmuxv1.SshHostStatus{
				State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED,
				Stage: "connected",
			}
		}
	}
	return hosts, nil
}

// Test probes SSH reachability, host key, remote platform, and detected agents locally.
func (m *LocalSshManager) Test(ctx context.Context, cfg *leapmuxv1.SshHostConfig, trustHostKey bool, expectedFingerprint string) (*leapmuxv1.SshTestResult, error) {
	sup, _, err := m.newSupervisor(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sup.Shutdown(context.Background()) }()
	return sup.Test(ctx, cfg, trustHostKey, expectedFingerprint)
}

// LocalConnectOptions configures a local Distributed SSH connect or bridge call.
type LocalConnectOptions struct {
	Config                     *leapmuxv1.SshHostConfig
	OverrideBinaryPath         string
	TrustHostKey               bool
	ExpectedHostKeyFingerprint string
	WaitOnline                 bool
	EphemeralRunID             string
}

// StartBridge connects host via a local sshworker.Supervisor and returns the
// updated SshHost alongside a cleanup function that shuts down the supervisor.
// If the host's linked Worker is already online on the Hub and forceBridge is
// false, it reuses that Worker immediately without opening a duplicate bridge.
func (m *LocalSshManager) StartBridge(ctx context.Context, opts LocalConnectOptions, forceBridge bool) (*leapmuxv1.SshHost, func() error, error) {
	ownerID := m.ownerUserID(ctx)
	host, err := m.Store.Upsert(m.Client.HubURL, ownerID, opts.Config)
	if err != nil {
		return nil, nil, err
	}
	if !forceBridge && host.GetWorkerId() != "" {
		online, checkErr := IsWorkerOnline(ctx, m.Client, host.GetWorkerId())
		if checkErr == nil && online {
			host.Status = &leapmuxv1.SshHostStatus{
				State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED,
				Stage: "connected",
			}
			return host, func() error { return nil }, nil
		}
	}
	sup, _, err := m.newSupervisor(ctx)
	if err != nil {
		return nil, nil, err
	}
	spec := sshworker.HostSpec{
		ID:                 host.GetId(),
		OwnerUserID:        ownerID,
		Config:             host.GetConfig(),
		WorkerID:           host.GetWorkerId(),
		OverrideBinaryPath: EffectiveOverrideBinary(opts.OverrideBinaryPath),
		DirectHubURL:       m.Client.HubURL,
		EphemeralRunID:     opts.EphemeralRunID,
	}
	res, err := sup.Connect(ctx, spec, sshworker.ConnectOptions{
		TrustHostKey:               opts.TrustHostKey,
		ExpectedHostKeyFingerprint: opts.ExpectedHostKeyFingerprint,
		WaitOnline:                 opts.WaitOnline,
	})
	if err != nil {
		_ = sup.Shutdown(context.Background())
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
	cleanup := func() error {
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return sup.Shutdown(shutCtx)
	}
	return host, cleanup, nil
}

// StopRemoteWorker stops the remote Worker daemon on host without holding a bridge.
func (m *LocalSshManager) StopRemoteWorker(ctx context.Context, host *leapmuxv1.SshHost) error {
	sup, ownerID, err := m.newSupervisor(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = sup.Shutdown(context.Background()) }()
	return sup.StopRemoteWorker(ctx, sshworker.HostSpec{
		ID:           host.GetId(),
		OwnerUserID:  ownerID,
		Config:       host.GetConfig(),
		WorkerID:     host.GetWorkerId(),
		DirectHubURL: m.Client.HubURL,
	})
}

// Remove deletes host from local persistence and optionally deregisters its
// linked Worker on the Hub and/or stops the remote Worker daemon.
func (m *LocalSshManager) Remove(ctx context.Context, host *leapmuxv1.SshHost, deregisterWorker, stopRemoteWorker bool) error {
	ownerID := m.ownerUserID(ctx)
	if stopRemoteWorker {
		if err := m.StopRemoteWorker(ctx, host); err != nil {
			return err
		}
	}
	if deregisterWorker && host.GetWorkerId() != "" {
		if _, err := m.Client.WorkerManagementService().DeregisterWorker(ctx, &leapmuxv1.DeregisterWorkerRequest{
			WorkerId: host.GetWorkerId(),
		}); err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			return err
		}
	}
	_, err := m.Store.Delete(m.Client.HubURL, ownerID, host.GetId())
	return err
}

type cliSshCallbacks struct {
	client    *HubClient
	store     *LocalSshHostStore
	hubOrigin string
	userID    string
}

func (c *cliSshCallbacks) MintRegistrationKey(ctx context.Context, _, _ string) (string, string, error) {
	resp, err := c.client.WorkerManagementService().CreateRegistrationKey(ctx, &leapmuxv1.CreateRegistrationKeyRequest{})
	if err != nil {
		return "", "", fmt.Errorf("create registration key: %w", err)
	}
	key := resp.GetRegistrationKey()
	if key == "" {
		return "", "", errors.New("hub returned an empty registration key")
	}
	return key, key, nil
}

func (c *cliSshCallbacks) RevokeRegistrationKey(ctx context.Context, _, keyID string) error {
	if keyID == "" {
		return nil
	}
	_, err := c.client.WorkerManagementService().RevokeRegistrationKey(ctx, &leapmuxv1.RevokeRegistrationKeyRequest{
		RegistrationKey: keyID,
	})
	if err != nil && connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	return err
}

func (c *cliSshCallbacks) CheckWorkerExists(ctx context.Context, _, sshHostID, workerID string) (bool, error) {
	if workerID == "" {
		return false, nil
	}
	hosts, err := c.store.List(c.hubOrigin, c.userID)
	if err == nil {
		for _, h := range hosts {
			if h.GetWorkerId() == workerID && h.GetId() != sshHostID {
				return false, nil
			}
		}
	}
	_, err = c.client.WorkerManagementService().GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (c *cliSshCallbacks) SetWorkerID(_ context.Context, _, sshHostID, workerID string) error {
	return c.store.SetWorkerID(c.hubOrigin, c.userID, sshHostID, workerID)
}

func (c *cliSshCallbacks) WaitWorkerOnline(ctx context.Context, _, workerID string) error {
	if workerID == "" {
		return errors.New("worker ID is empty")
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		online, err := IsWorkerOnline(ctx, c.client, workerID)
		if err == nil && online {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
