package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/google/uuid"

	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/version"
)

const (
	desktopSshHostFileVersion   = 1
	desktopSshStopRemoteTimeout = 10 * time.Second
	desktopSshWaitOnlinePoll    = 250 * time.Millisecond
)

type persistedSshHostFile struct {
	Version   int                `json:"version"`
	HubOrigin string             `json:"hub_origin"`
	UserID    string             `json:"user_id"`
	Hosts     []persistedSshHost `json:"hosts"`
}

type persistedSshHostConfig struct {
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

type persistedSshHost struct {
	ID                string                 `json:"id"`
	WorkerID          string                 `json:"worker_id,omitempty"`
	Config            persistedSshHostConfig `json:"config"`
	BinarySource      int32                  `json:"binary_source"`
	TransportMode     int32                  `json:"transport_mode"`
	AutoConnect       bool                   `json:"auto_connect,omitempty"`
	CreatedAtMs       int64                  `json:"created_at_ms"`
	UpdatedAtMs       int64                  `json:"updated_at_ms"`
	LastConnectedAtMs int64                  `json:"last_connected_at_ms,omitempty"`
}

type hostCookieCred struct {
	ownerUserID string
	header      string
	origin      string
	epoch       uint64
}

// DesktopSshManager supervises local SSH Workers against a remote Hub when
// LeapMux Desktop runs in Distributed mode.
//
// Cookie isolation invariant: hub_cookie_header is held strictly in memory for
// user-authenticated WorkerManagementService RPCs (CreateRegistrationKey,
// RevokeRegistrationKey, GetWorker, DeregisterWorker) and is NEVER persisted to
// disk or passed onto sshworker.Supervisor's BridgeProxy transport.
type DesktopSshManager struct {
	mu             sync.Mutex
	resetEpoch     uint64
	retiringEpochs map[uint64]chan struct{}
	latestReset    <-chan struct{}

	storeDir           string
	localBinaryPath    string
	overrideBinaryPath string
	runner             *sshworker.Runner
	onChanged          func()

	// Active Distributed-mode connection state.
	proxy      *HubProxy
	hubOrigin  string
	endpoint   *hubtransport.Endpoint
	supervisor *sshworker.Supervisor

	// Transient in-memory cookies keyed by sshHostID, scoped to current resetEpoch.
	// Cleared on disconnect, delete, reset, and connection teardown.
	hostCookies map[string]hostCookieCred
	// In-memory owner lookup for active hosts so callbacks can locate the file.
	hostOwners map[string]string
}

// NewDesktopSshManager creates a DesktopSshManager with resetEpoch initialized
// to 1 (0 is always rejected as an uninitialized/invalid epoch).
func NewDesktopSshManager(localBinaryPath string) *DesktopSshManager {
	return &DesktopSshManager{
		resetEpoch:         1,
		retiringEpochs:     make(map[uint64]chan struct{}),
		localBinaryPath:    localBinaryPath,
		overrideBinaryPath: os.Getenv("LEAPMUX_SSH_WORKER_BINARY"),
		hostCookies:        make(map[string]hostCookieCred),
		hostOwners:         make(map[string]string),
	}
}

func (m *DesktopSshManager) resolveStoreDir() (string, error) {
	if m.storeDir != "" {
		return m.storeDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "leapmux", "desktop", "ssh-hosts"), nil
}

func sshHostsFilePath(storeDir, hubOrigin, userID string) string {
	sum := sha256.Sum256([]byte(hubOrigin + "|" + userID))
	return filepath.Join(storeDir, "hosts_"+hex.EncodeToString(sum[:])+".json")
}

// SetDistributedProxy binds the manager to a Distributed-mode HubProxy and
// retires any previous epoch's bridges.
func (m *DesktopSshManager) SetDistributedProxy(proxy *HubProxy) {
	m.rotateConnection(proxy)
}

// CloseAll retires all active SSH bridges, clears transient cookies, and
// detaches any Distributed HubProxy.
func (m *DesktopSshManager) CloseAll() {
	m.rotateConnection(nil)
}

func (m *DesktopSshManager) rotateConnection(proxy *HubProxy) {
	m.mu.Lock()
	predecessor := m.latestReset
	done := make(chan struct{})
	retiredEpoch := m.resetEpoch
	m.resetEpoch++
	m.latestReset = done
	m.retiringEpochs[retiredEpoch] = done

	oldSup := m.supervisor
	m.supervisor = nil
	m.hostCookies = make(map[string]hostCookieCred)
	m.hostOwners = make(map[string]string)

	if proxy != nil {
		m.proxy = proxy
		m.hubOrigin = proxy.baseURL
		m.endpoint = proxy.endpoint
		sup, err := m.newSupervisorLocked(proxy.endpoint)
		if err == nil {
			m.supervisor = sup
		}
	} else {
		m.proxy = nil
		m.hubOrigin = ""
		m.endpoint = nil
	}
	m.mu.Unlock()

	if oldSup != nil {
		_ = oldSup.Shutdown(context.Background())
	}
	if predecessor != nil {
		<-predecessor
	}

	m.mu.Lock()
	delete(m.retiringEpochs, retiredEpoch)
	if m.latestReset == done {
		m.latestReset = nil
	}
	close(done)
	m.mu.Unlock()
}

func (m *DesktopSshManager) newSupervisorLocked(endpoint *hubtransport.Endpoint) (*sshworker.Supervisor, error) {
	return sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          m.runner,
		LocalBinaryPath: m.localBinaryPath,
		Version:         version.Value,
		Commit:          version.CommitHash,
		Endpoint:        endpoint,
		Callbacks:       &desktopSshCallbacks{mgr: m},
		OnStatusChange: func(_, _, _ string, _ *leapmuxv1.SshHostStatus, _ int64) {
			m.emitChanged()
		},
	})
}

func (m *DesktopSshManager) emitChanged() {
	if m.onChanged != nil {
		m.onChanged()
	}
}

func (m *DesktopSshManager) requireDistributedLocked() (*HubProxy, string, *sshworker.Supervisor, error) {
	if m.proxy == nil || m.hubOrigin == "" || m.supervisor == nil {
		return nil, "", nil, errors.New("desktop SSH hosts require an active Distributed Hub connection")
	}
	return m.proxy, m.hubOrigin, m.supervisor, nil
}

func (m *DesktopSshManager) validateFencedAuthLocked(
	authCtx *desktoppb.DesktopSshAuthContext,
	proxy *HubProxy,
	requireCookie bool,
) (string, error) {
	if authCtx == nil {
		return "", errors.New("ssh auth context is required")
	}
	expectedUserID := strings.TrimSpace(authCtx.GetExpectedUserId())
	if expectedUserID == "" {
		return "", errors.New("expected_user_id is required")
	}
	if authCtx.GetResetEpoch() == 0 {
		return "", errors.New("reset_epoch must be non-zero")
	}
	if authCtx.GetResetEpoch() != m.resetEpoch {
		return "", errors.New("stale reset_epoch: SSH host listing has been reset")
	}

	cookieHeader := strings.TrimSpace(authCtx.GetHubCookieHeader())
	cookieOrigin := strings.TrimSpace(authCtx.GetHubCookieOrigin())
	if (cookieHeader == "") != (cookieOrigin == "") {
		return "", errors.New("the Hub cookie and its source origin must be supplied together")
	}
	if requireCookie && cookieHeader == "" {
		return "", errors.New("an authenticated Hub session cookie is required for this operation")
	}
	if cookieHeader != "" {
		parsedOrigin, err := url.Parse(cookieOrigin)
		if err != nil || !sameHubOrigin(parsedOrigin, proxy.base) {
			return "", errors.New("the Hub cookie source does not match the current connection")
		}
	}
	return expectedUserID, nil
}

// ListSshHosts returns all persisted SSH hosts for (currentHubOrigin, expected_user_id)
// together with the current monotonic reset_epoch (>= 1).
// List validates expected_user_id only (never reset_epoch or hub_cookie_origin).
func (m *DesktopSshManager) ListSshHosts(req *desktoppb.ListSshHostsDesktopRequest) (*desktoppb.ListSshHostsDesktopResponse, error) {
	expectedUserID := strings.TrimSpace(req.GetAuth().GetExpectedUserId())
	if expectedUserID == "" {
		return nil, errors.New("expected_user_id is required")
	}

	m.mu.Lock()
	_, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	epoch := m.resetEpoch
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	out := make([]*leapmuxv1.SshHost, 0, len(file.Hosts))
	for i := range file.Hosts {
		out = append(out, hostRecordToProto(&file.Hosts[i], sup))
	}
	m.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].GetCreatedAtMs() != out[j].GetCreatedAtMs() {
			return out[i].GetCreatedAtMs() < out[j].GetCreatedAtMs()
		}
		return out[i].GetId() < out[j].GetId()
	})
	return &desktoppb.ListSshHostsDesktopResponse{
		Hosts:      out,
		ResetEpoch: epoch,
	}, nil
}

// CreateSshHost creates and persists an SSH host for the current user and
// optionally initiates connection immediately (requiring a Hub cookie only when
// connect_now is true).
func (m *DesktopSshManager) CreateSshHost(ctx context.Context, req *desktoppb.CreateSshHostDesktopRequest) (*desktoppb.CreateSshHostDesktopResponse, error) {
	if req.GetTrustHostKey() && strings.TrimSpace(req.GetExpectedHostKeyFingerprint()) == "" {
		return nil, errors.New("expected_host_key_fingerprint is required when trust_host_key is true")
	}
	cfg, canonicalTarget, err := normalizeDesktopSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, req.GetConnectNow())
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	for i := range file.Hosts {
		existingCanon, cErr := sshworker.CanonicalTarget(recordConfigToProto(&file.Hosts[i]))
		if cErr == nil && existingCanon == canonicalTarget {
			m.mu.Unlock()
			return nil, fmt.Errorf("an SSH host for %q already exists", cfg.GetTarget())
		}
	}

	nowMs := time.Now().UTC().UnixMilli()
	rec := persistedSshHost{
		ID:            uuid.NewString(),
		Config:        protoToPersistedConfig(cfg),
		BinarySource:  int32(cfg.GetBinarySource()),
		TransportMode: int32(cfg.GetTransportMode()),
		AutoConnect:   cfg.GetAutoConnect(),
		CreatedAtMs:   nowMs,
		UpdatedAtMs:   nowMs,
	}
	file.Hosts = append(file.Hosts, rec)
	if err := m.saveHostsLocked(hubOrigin, expectedUserID, file); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	var spec sshworker.HostSpec
	if req.GetConnectNow() {
		m.hostCookies[rec.ID] = hostCookieCred{
			ownerUserID: expectedUserID,
			header:      strings.TrimSpace(req.GetAuth().GetHubCookieHeader()),
			origin:      strings.TrimSpace(req.GetAuth().GetHubCookieOrigin()),
			epoch:       m.resetEpoch,
		}
		m.hostOwners[rec.ID] = expectedUserID
		spec = m.hostSpecLocked(expectedUserID, &rec, hubOrigin)
	}
	m.mu.Unlock()

	m.emitChanged()

	if req.GetConnectNow() {
		if _, connErr := sup.Connect(ctx, spec, sshworker.ConnectOptions{
			TrustHostKey:               req.GetTrustHostKey(),
			ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
			Async:                      true,
		}); connErr != nil {
			var sshErr *sshworker.SshError
			if !errors.As(connErr, &sshErr) {
				return nil, connErr
			}
		}
	}

	return &desktoppb.CreateSshHostDesktopResponse{
		Host: hostRecordToProto(&rec, sup),
	}, nil
}

// UpdateSshHost updates a saved SSH host. If connection-affecting fields change
// while the host is live (connected/connecting/reconnecting), it requires a Hub
// cookie and triggers an async reconnect; otherwise it updates without dropping
// any active bridge and without requiring a Hub cookie.
func (m *DesktopSshManager) UpdateSshHost(ctx context.Context, req *desktoppb.UpdateSshHostDesktopRequest) (*desktoppb.UpdateSshHostDesktopResponse, error) {
	hostID := strings.TrimSpace(req.GetId())
	if hostID == "" {
		return nil, errors.New("id is required")
	}
	cfg, canonicalTarget, err := normalizeDesktopSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	// First verify user, epoch, and optional cookie origin before reading state.
	expectedUserID, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	idx := -1
	for i := range file.Hosts {
		if file.Hosts[i].ID == hostID {
			idx = i
			continue
		}
		existingCanon, cErr := sshworker.CanonicalTarget(recordConfigToProto(&file.Hosts[i]))
		if cErr == nil && existingCanon == canonicalTarget {
			m.mu.Unlock()
			return nil, fmt.Errorf("an SSH host for %q already exists", cfg.GetTarget())
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return nil, errors.New("ssh host not found")
	}

	existing := file.Hosts[idx]
	nextCfg := protoToPersistedConfig(cfg)
	connChanged := desktopConnectionFieldsChanged(&existing, nextCfg, int32(cfg.GetBinarySource()), int32(cfg.GetTransportMode()))

	liveState := sup.Status(hostID).GetState()
	needsLiveReconnect := connChanged && (liveState == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED ||
		liveState == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING ||
		liveState == leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING)
	if needsLiveReconnect {
		if _, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, true); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}

	existing.Config = nextCfg
	existing.BinarySource = int32(cfg.GetBinarySource())
	existing.TransportMode = int32(cfg.GetTransportMode())
	existing.AutoConnect = cfg.GetAutoConnect()
	existing.UpdatedAtMs = time.Now().UTC().UnixMilli()
	file.Hosts[idx] = existing
	if err := m.saveHostsLocked(hubOrigin, expectedUserID, file); err != nil {
		m.mu.Unlock()
		return nil, err
	}

	var spec sshworker.HostSpec
	if needsLiveReconnect {
		m.hostCookies[existing.ID] = hostCookieCred{
			ownerUserID: expectedUserID,
			header:      strings.TrimSpace(req.GetAuth().GetHubCookieHeader()),
			origin:      strings.TrimSpace(req.GetAuth().GetHubCookieOrigin()),
			epoch:       m.resetEpoch,
		}
		m.hostOwners[existing.ID] = expectedUserID
		spec = m.hostSpecLocked(expectedUserID, &existing, hubOrigin)
	}
	m.mu.Unlock()

	if needsLiveReconnect {
		_, _ = sup.Reconnect(ctx, spec, sshworker.ConnectOptions{Async: true})
	}
	m.emitChanged()

	return &desktoppb.UpdateSshHostDesktopResponse{
		Host: hostRecordToProto(&existing, sup),
	}, nil
}

// DeleteSshHost deletes a saved SSH host. Requires a Hub cookie ONLY when
// deregister_worker is true so expired cookies never block local removal.
func (m *DesktopSshManager) DeleteSshHost(ctx context.Context, req *desktoppb.DeleteSshHostDesktopRequest) (*desktoppb.DeleteSshHostDesktopResponse, error) {
	hostID := strings.TrimSpace(req.GetId())
	if hostID == "" {
		return nil, errors.New("id is required")
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, req.GetDeregisterWorker())
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	idx := -1
	for i := range file.Hosts {
		if file.Hosts[i].ID == hostID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return nil, errors.New("ssh host not found")
	}
	target := file.Hosts[idx]
	spec := m.hostSpecLocked(expectedUserID, &target, hubOrigin)
	cookieHeader := strings.TrimSpace(req.GetAuth().GetHubCookieHeader())
	m.mu.Unlock()

	// Deregister linked Worker FIRST while the bridge is still up so the live
	// remote Worker receives Deregister and clears its state.json.
	if req.GetDeregisterWorker() && target.WorkerID != "" {
		client := newCookieWorkerMgmtClient(proxy, cookieHeader)
		_, _ = client.DeregisterWorker(ctx, &leapmuxv1.DeregisterWorkerRequest{
			WorkerId: target.WorkerID,
		})
	}

	_ = sup.Remove(ctx, target.ID)
	if req.GetStopRemoteWorker() {
		stopCtx, stopCancel := context.WithTimeout(ctx, desktopSshStopRemoteTimeout)
		_ = sup.StopRemoteWorker(stopCtx, spec)
		stopCancel()
	}

	m.mu.Lock()
	delete(m.hostCookies, target.ID)
	delete(m.hostOwners, target.ID)
	if latestFile, loadErr := m.loadHostsLocked(hubOrigin, expectedUserID); loadErr == nil {
		filtered := make([]persistedSshHost, 0, len(latestFile.Hosts))
		for i := range latestFile.Hosts {
			if latestFile.Hosts[i].ID != target.ID {
				filtered = append(filtered, latestFile.Hosts[i])
			}
		}
		latestFile.Hosts = filtered
		if saveErr := m.saveHostsLocked(hubOrigin, expectedUserID, latestFile); saveErr != nil {
			m.mu.Unlock()
			return nil, saveErr
		}
	}
	m.mu.Unlock()

	m.emitChanged()
	return &desktoppb.DeleteSshHostDesktopResponse{}, nil
}

// ConnectSshHost initiates or waits for an SSH bridge and remote Worker
// connection against the connected Distributed Hub.
func (m *DesktopSshManager) ConnectSshHost(ctx context.Context, req *desktoppb.ConnectSshHostDesktopRequest) (*desktoppb.ConnectSshHostDesktopResponse, error) {
	hostID := strings.TrimSpace(req.GetId())
	if hostID == "" {
		return nil, errors.New("id is required")
	}
	if req.GetTrustHostKey() && strings.TrimSpace(req.GetExpectedHostKeyFingerprint()) == "" {
		return nil, errors.New("expected_host_key_fingerprint is required when trust_host_key is true")
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, true)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	var target *persistedSshHost
	for i := range file.Hosts {
		if file.Hosts[i].ID == hostID {
			copyRec := file.Hosts[i]
			target = &copyRec
			break
		}
	}
	if target == nil {
		m.mu.Unlock()
		return nil, errors.New("ssh host not found")
	}
	m.hostCookies[target.ID] = hostCookieCred{
		ownerUserID: expectedUserID,
		header:      strings.TrimSpace(req.GetAuth().GetHubCookieHeader()),
		origin:      strings.TrimSpace(req.GetAuth().GetHubCookieOrigin()),
		epoch:       m.resetEpoch,
	}
	m.hostOwners[target.ID] = expectedUserID
	spec := m.hostSpecLocked(expectedUserID, target, hubOrigin)
	m.mu.Unlock()

	_, connErr := sup.Connect(ctx, spec, sshworker.ConnectOptions{
		TrustHostKey:               req.GetTrustHostKey(),
		ExpectedHostKeyFingerprint: req.GetExpectedHostKeyFingerprint(),
		WaitOnline:                 req.GetWaitOnline(),
		Async:                      !req.GetWaitOnline(),
	})
	if connErr != nil {
		var sshErr *sshworker.SshError
		if !errors.As(connErr, &sshErr) {
			return nil, connErr
		}
	}

	m.mu.Lock()
	if reloaded, rErr := m.loadHostsLocked(hubOrigin, expectedUserID); rErr == nil {
		for i := range reloaded.Hosts {
			if reloaded.Hosts[i].ID == hostID {
				copyRec := reloaded.Hosts[i]
				target = &copyRec
				break
			}
		}
	}
	protoHost := hostRecordToProto(target, sup)
	m.mu.Unlock()

	return &desktoppb.ConnectSshHostDesktopResponse{Host: protoHost}, nil
}

// DisconnectSshHost disconnects an active SSH bridge without requiring a Hub
// cookie so local teardown always succeeds.
func (m *DesktopSshManager) DisconnectSshHost(ctx context.Context, req *desktoppb.DisconnectSshHostDesktopRequest) (*desktoppb.DisconnectSshHostDesktopResponse, error) {
	hostID := strings.TrimSpace(req.GetId())
	if hostID == "" {
		return nil, errors.New("id is required")
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	var target *persistedSshHost
	for i := range file.Hosts {
		if file.Hosts[i].ID == hostID {
			copyRec := file.Hosts[i]
			target = &copyRec
			break
		}
	}
	if target == nil {
		m.mu.Unlock()
		return nil, errors.New("ssh host not found")
	}
	spec := m.hostSpecLocked(expectedUserID, target, hubOrigin)
	delete(m.hostCookies, target.ID)
	m.mu.Unlock()

	if err := sup.Disconnect(ctx, target.ID, false); err != nil {
		return nil, err
	}
	if req.GetStopRemoteWorker() {
		if err := sup.StopRemoteWorker(ctx, spec); err != nil {
			return nil, err
		}
	}
	m.emitChanged()
	return &desktoppb.DisconnectSshHostDesktopResponse{
		Host: hostRecordToProto(target, sup),
	}, nil
}

// TestSshHost probes SSH connectivity, host-key status, platform metadata, and
// installed coding agents without requiring a Hub cookie.
func (m *DesktopSshManager) TestSshHost(ctx context.Context, req *desktoppb.TestSshHostDesktopRequest) (*desktoppb.TestSshHostDesktopResponse, error) {
	if req.GetTrustHostKey() && strings.TrimSpace(req.GetExpectedHostKeyFingerprint()) == "" {
		return nil, errors.New("expected_host_key_fingerprint is required when trust_host_key is true")
	}
	cfg, _, err := normalizeDesktopSshConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	proxy, _, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if _, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Unlock()

	res, err := sup.Test(ctx, cfg, req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint())
	if err != nil {
		return nil, err
	}
	return &desktoppb.TestSshHostDesktopResponse{Result: res}, nil
}

// DiscoverSshConfigHosts parses local ~/.ssh/config aliases and marks entries
// already saved for the current (hubOrigin, expectedUserID) without requiring a
// Hub cookie.
func (m *DesktopSshManager) DiscoverSshConfigHosts(ctx context.Context, req *desktoppb.DiscoverSshConfigHostsDesktopRequest) (*desktoppb.DiscoverSshConfigHostsDesktopResponse, error) {
	m.mu.Lock()
	proxy, hubOrigin, _, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}

	resp, err := sshworker.DiscoverSSHConfigHosts(ctx, "")
	if err != nil {
		return nil, err
	}
	savedByTarget := make(map[string]string, len(file.Hosts)*2)
	for i := range file.Hosts {
		rec := &file.Hosts[i]
		savedByTarget[strings.ToLower(strings.TrimSpace(rec.Config.Target))] = rec.ID
		if canonical, cErr := sshworker.CanonicalTarget(recordConfigToProto(rec)); cErr == nil {
			savedByTarget[strings.ToLower(canonical)] = rec.ID
		}
	}
	for _, h := range resp.GetHosts() {
		if savedID, ok := savedByTarget[strings.ToLower(strings.TrimSpace(h.GetAlias()))]; ok {
			h.AlreadySaved = true
			h.SavedHostId = savedID
		}
	}
	return &desktoppb.DiscoverSshConfigHostsDesktopResponse{
		Hosts:        resp.GetHosts(),
		SshAvailable: resp.GetSshAvailable(),
		SshVersion:   resp.GetSshVersion(),
	}, nil
}

// ResetSshHosts retires the requested reset_epoch, disconnecting all active
// bridges and clearing transient cookies without requiring any Hub cookie.
// Replays of an already-retired epoch (< currentEpoch) are no-ops that join the
// prior cleanup so a late reset can never disconnect a successor user's bridges.
func (m *DesktopSshManager) ResetSshHosts(req *desktoppb.ResetSshHostsDesktopRequest) (*desktoppb.ResetSshHostsDesktopResponse, error) {
	reqEpoch := req.GetResetEpoch()
	if reqEpoch == 0 {
		return nil, errors.New("reset_epoch must be non-zero")
	}

	m.mu.Lock()
	current := m.resetEpoch
	if reqEpoch > current {
		m.mu.Unlock()
		return nil, fmt.Errorf("reset_epoch %d is ahead of current epoch %d", reqEpoch, current)
	}
	if reqEpoch < current {
		done := m.retiringEpochs[reqEpoch]
		m.mu.Unlock()
		if done != nil {
			<-done
		}
		m.mu.Lock()
		latest := m.resetEpoch
		m.mu.Unlock()
		return &desktoppb.ResetSshHostsDesktopResponse{ResetEpoch: latest}, nil
	}

	// Retire current epoch.
	predecessor := m.latestReset
	done := make(chan struct{})
	m.resetEpoch++
	newEpoch := m.resetEpoch
	m.latestReset = done
	m.retiringEpochs[reqEpoch] = done

	oldSup := m.supervisor
	m.hostCookies = make(map[string]hostCookieCred)
	m.hostOwners = make(map[string]string)
	if m.endpoint != nil {
		if freshSup, err := m.newSupervisorLocked(m.endpoint); err == nil {
			m.supervisor = freshSup
		} else {
			m.supervisor = nil
		}
	} else {
		m.supervisor = nil
	}
	m.mu.Unlock()

	if oldSup != nil {
		_ = oldSup.Shutdown(context.Background())
	}
	if predecessor != nil {
		<-predecessor
	}

	m.mu.Lock()
	delete(m.retiringEpochs, reqEpoch)
	if m.latestReset == done {
		m.latestReset = nil
	}
	close(done)
	m.mu.Unlock()

	m.emitChanged()
	return &desktoppb.ResetSshHostsDesktopResponse{ResetEpoch: newEpoch}, nil
}

func (m *DesktopSshManager) hostSpecLocked(ownerUserID string, rec *persistedSshHost, hubOrigin string) sshworker.HostSpec {
	return sshworker.HostSpec{
		ID:                 rec.ID,
		OwnerUserID:        ownerUserID,
		Config:             recordConfigToProto(rec),
		WorkerID:           rec.WorkerID,
		OverrideBinaryPath: m.overrideBinaryPath,
		DirectHubURL:       hubOrigin,
	}
}

func (m *DesktopSshManager) loadHostsLocked(hubOrigin, userID string) (*persistedSshHostFile, error) {
	dir, err := m.resolveStoreDir()
	if err != nil {
		return nil, err
	}
	path := sshHostsFilePath(dir, hubOrigin, userID)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &persistedSshHostFile{
				Version:   desktopSshHostFileVersion,
				HubOrigin: hubOrigin,
				UserID:    userID,
				Hosts:     []persistedSshHost{},
			}, nil
		}
		return nil, fmt.Errorf("read desktop ssh hosts: %w", err)
	}
	var file persistedSshHostFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parse desktop ssh hosts: %w", err)
	}
	if file.Hosts == nil {
		file.Hosts = []persistedSshHost{}
	}
	return &file, nil
}

func (m *DesktopSshManager) saveHostsLocked(hubOrigin, userID string, file *persistedSshHostFile) error {
	dir, err := m.resolveStoreDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create desktop ssh hosts directory: %w", err)
	}
	file.Version = desktopSshHostFileVersion
	file.HubOrigin = hubOrigin
	file.UserID = userID
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal desktop ssh hosts: %w", err)
	}
	path := sshHostsFilePath(dir, hubOrigin, userID)
	tmp, err := os.CreateTemp(dir, ".hosts-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp desktop ssh hosts file: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod desktop ssh hosts file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write desktop ssh hosts file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close desktop ssh hosts file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace desktop ssh hosts file: %w", err)
	}
	return nil
}

// desktopSshCallbacks bridges sshworker.Supervisor lifecycle callbacks to the
// remote Hub using the transient per-host cookie header via fixedCookieTransport.
type desktopSshCallbacks struct {
	mgr *DesktopSshManager
}

var _ sshworker.RegistrationCallbacks = (*desktopSshCallbacks)(nil)

func (c *desktopSshCallbacks) clientForOwner(ownerUserID, sshHostID string) (leapmuxv1connect.WorkerManagementServiceClient, string, error) {
	c.mgr.mu.Lock()
	proxy := c.mgr.proxy
	hubOrigin := c.mgr.hubOrigin
	currentEpoch := c.mgr.resetEpoch
	var cookieHeader string
	if sshHostID != "" {
		if cred, ok := c.mgr.hostCookies[sshHostID]; ok && cred.epoch == currentEpoch && cred.ownerUserID == ownerUserID && cred.header != "" {
			cookieHeader = cred.header
		}
	}
	if cookieHeader == "" && ownerUserID != "" {
		for _, cred := range c.mgr.hostCookies {
			if cred.epoch == currentEpoch && cred.ownerUserID == ownerUserID && cred.header != "" {
				cookieHeader = cred.header
				break
			}
		}
	}
	c.mgr.mu.Unlock()

	if proxy == nil || hubOrigin == "" {
		return nil, "", errors.New("desktop SSH manager is not connected to a Distributed Hub")
	}
	if cookieHeader == "" {
		return nil, "", errors.New("hub session cookie is unavailable or expired for this SSH host")
	}
	return newCookieWorkerMgmtClient(proxy, cookieHeader), hubOrigin, nil
}

func (c *desktopSshCallbacks) MintRegistrationKey(ctx context.Context, ownerUserID, _ string) (string, string, error) {
	client, _, err := c.clientForOwner(ownerUserID, "")
	if err != nil {
		return "", "", err
	}
	resp, err := client.CreateRegistrationKey(ctx, &leapmuxv1.CreateRegistrationKeyRequest{})
	if err != nil {
		return "", "", fmt.Errorf("mint registration key on remote Hub: %w", err)
	}
	key := resp.GetRegistrationKey()
	if key == "" {
		return "", "", errors.New("remote Hub returned an empty registration key")
	}
	return key, key, nil
}

func (c *desktopSshCallbacks) RevokeRegistrationKey(ctx context.Context, ownerUserID, keyID string) error {
	if keyID == "" {
		return nil
	}
	client, _, err := c.clientForOwner(ownerUserID, "")
	if err != nil {
		return nil
	}
	_, err = client.RevokeRegistrationKey(ctx, &leapmuxv1.RevokeRegistrationKeyRequest{
		RegistrationKey: keyID,
	})
	return err
}

func (c *desktopSshCallbacks) CheckWorkerExists(ctx context.Context, ownerUserID, sshHostID, workerID string) (bool, error) {
	if workerID == "" {
		return false, nil
	}
	client, hubOrigin, err := c.clientForOwner(ownerUserID, sshHostID)
	if err != nil {
		return false, err
	}
	resp, err := client.GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	if resp.GetWorker() == nil {
		return false, nil
	}

	// Refuse reusing a Worker already linked to another saved SSH host.
	c.mgr.mu.Lock()
	defer c.mgr.mu.Unlock()
	file, loadErr := c.mgr.loadHostsLocked(hubOrigin, ownerUserID)
	if loadErr != nil {
		return false, loadErr
	}
	for i := range file.Hosts {
		if file.Hosts[i].WorkerID == workerID && file.Hosts[i].ID != sshHostID {
			return false, nil
		}
	}
	return true, nil
}

func (c *desktopSshCallbacks) SetWorkerID(_ context.Context, ownerUserID, sshHostID, workerID string) error {
	c.mgr.mu.Lock()
	hubOrigin := c.mgr.hubOrigin
	if ownerUserID == "" {
		ownerUserID = c.mgr.hostOwners[sshHostID]
	}
	if hubOrigin == "" || ownerUserID == "" {
		c.mgr.mu.Unlock()
		return nil
	}
	file, err := c.mgr.loadHostsLocked(hubOrigin, ownerUserID)
	if err != nil {
		c.mgr.mu.Unlock()
		return err
	}
	nowMs := time.Now().UTC().UnixMilli()
	updated := false
	for i := range file.Hosts {
		if file.Hosts[i].ID == sshHostID {
			file.Hosts[i].WorkerID = workerID
			file.Hosts[i].LastConnectedAtMs = nowMs
			file.Hosts[i].UpdatedAtMs = nowMs
			updated = true
			break
		}
	}
	if updated {
		err = c.mgr.saveHostsLocked(hubOrigin, ownerUserID, file)
	}
	c.mgr.mu.Unlock()
	if updated && err == nil {
		c.mgr.emitChanged()
	}
	return err
}

func (c *desktopSshCallbacks) WaitWorkerOnline(ctx context.Context, ownerUserID, workerID string) error {
	if workerID == "" {
		return nil
	}
	client, _, err := c.clientForOwner(ownerUserID, "")
	if err != nil {
		return nil
	}
	ticker := time.NewTicker(desktopSshWaitOnlinePoll)
	defer ticker.Stop()

	for {
		resp, err := client.GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
		if err == nil && resp.GetWorker().GetOnline() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func newCookieWorkerMgmtClient(proxy *HubProxy, cookieHeader string) leapmuxv1connect.WorkerManagementServiceClient {
	base := proxy.client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	httpClient := &http.Client{
		Transport: fixedCookieTransport{
			base:   base,
			origin: proxy.base,
			header: cookieHeader,
		},
	}
	return leapmuxv1connect.NewWorkerManagementServiceClient(
		connect.NewClient(connecthttp.NewTransport(httpClient, proxy.baseURL, connecthttp.WithReadMaxBytes(0))),
	)
}

func normalizeDesktopSshConfig(in *leapmuxv1.SshHostConfig) (*leapmuxv1.SshHostConfig, string, error) {
	if in == nil {
		return nil, "", errors.New("config is required")
	}
	cfg := &leapmuxv1.SshHostConfig{
		Target:          strings.TrimSpace(in.GetTarget()),
		DisplayName:     strings.TrimSpace(in.GetDisplayName()),
		User:            strings.TrimSpace(in.GetUser()),
		Port:            in.GetPort(),
		IdentityFile:    strings.TrimSpace(in.GetIdentityFile()),
		ProxyJump:       strings.TrimSpace(in.GetProxyJump()),
		RemoteDataDir:   strings.TrimSpace(in.GetRemoteDataDir()),
		BinarySource:    in.GetBinarySource(),
		TransportMode:   in.GetTransportMode(),
		AutoConnect:     in.GetAutoConnect(),
		ForwardAgent:    in.GetForwardAgent(),
		ExtraSshOptions: slices.Clone(in.GetExtraSshOptions()),
	}
	if cfg.BinarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED {
		cfg.BinarySource = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	}
	if cfg.TransportMode == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED {
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO
	}
	if err := sshworker.ValidateConfig(cfg); err != nil {
		return nil, "", err
	}
	canonical, err := sshworker.CanonicalTarget(cfg)
	if err != nil {
		return nil, "", err
	}
	return cfg, canonical, nil
}

func protoToPersistedConfig(cfg *leapmuxv1.SshHostConfig) persistedSshHostConfig {
	return persistedSshHostConfig{
		Target:          cfg.GetTarget(),
		DisplayName:     cfg.GetDisplayName(),
		User:            cfg.GetUser(),
		Port:            cfg.GetPort(),
		IdentityFile:    cfg.GetIdentityFile(),
		ProxyJump:       cfg.GetProxyJump(),
		RemoteDataDir:   cfg.GetRemoteDataDir(),
		ForwardAgent:    cfg.GetForwardAgent(),
		ExtraSshOptions: slices.Clone(cfg.GetExtraSshOptions()),
	}
}

func recordConfigToProto(rec *persistedSshHost) *leapmuxv1.SshHostConfig {
	return &leapmuxv1.SshHostConfig{
		Target:          rec.Config.Target,
		DisplayName:     rec.Config.DisplayName,
		User:            rec.Config.User,
		Port:            rec.Config.Port,
		IdentityFile:    rec.Config.IdentityFile,
		ProxyJump:       rec.Config.ProxyJump,
		RemoteDataDir:   rec.Config.RemoteDataDir,
		BinarySource:    leapmuxv1.SshBinarySource(rec.BinarySource),
		TransportMode:   leapmuxv1.SshTransportMode(rec.TransportMode),
		AutoConnect:     rec.AutoConnect,
		ForwardAgent:    rec.Config.ForwardAgent,
		ExtraSshOptions: slices.Clone(rec.Config.ExtraSshOptions),
	}
}

func hostRecordToProto(rec *persistedSshHost, sup *sshworker.Supervisor) *leapmuxv1.SshHost {
	status := &leapmuxv1.SshHostStatus{
		State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
	}
	workerID := rec.WorkerID
	lastConnectedAtMs := rec.LastConnectedAtMs
	if sup != nil {
		liveWorkerID, liveStatus, liveLastMs := sup.Snapshot(rec.ID)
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
		Id:                rec.ID,
		Config:            recordConfigToProto(rec),
		WorkerId:          workerID,
		Status:            status,
		CreatedAtMs:       rec.CreatedAtMs,
		UpdatedAtMs:       rec.UpdatedAtMs,
		LastConnectedAtMs: lastConnectedAtMs,
	}
}

func desktopConnectionFieldsChanged(
	existing *persistedSshHost,
	next persistedSshHostConfig,
	nextBinary int32,
	nextTransport int32,
) bool {
	return existing.Config.Target != next.Target ||
		existing.Config.User != next.User ||
		existing.Config.Port != next.Port ||
		existing.Config.IdentityFile != next.IdentityFile ||
		existing.Config.ProxyJump != next.ProxyJump ||
		existing.Config.RemoteDataDir != next.RemoteDataDir ||
		existing.Config.ForwardAgent != next.ForwardAgent ||
		!slices.Equal(existing.Config.ExtraSshOptions, next.ExtraSshOptions) ||
		existing.BinarySource != nextBinary ||
		existing.TransportMode != nextTransport
}
