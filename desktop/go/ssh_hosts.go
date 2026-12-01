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
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/version"
)

const (
	desktopSshHostFileVersion   = 1
	desktopSshStopRemoteTimeout = 45 * time.Second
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

type ownerCookieCred struct {
	header string
	origin string
	epoch  uint64
}

// DesktopSshManager supervises local SSH Workers against a remote Hub when
// LeapMux Desktop runs in Distributed mode.
//
// Cookie isolation invariant: WorkerManagementService RPCs authenticate using
// the active HubProxy's session cookie jar (or an explicit same-origin
// hub_cookie_header override), while sshworker.Supervisor's BridgeProxy uses
// only proxy.endpoint (zero cookies) so remote SSH Workers never receive any
// user session cookie.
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
	proxy       *HubProxy
	hubOrigin   string
	endpoint    *hubtransport.Endpoint
	supervisor  *sshworker.Supervisor
	epochCtx    context.Context
	epochCancel context.CancelFunc

	// Optional explicit per-owner cookie overrides (used when a caller supplies
	// hub_cookie_header directly instead of relying on proxy.jar). Scoped to
	// current resetEpoch and cleared on every epoch retirement.
	ownerCookies map[string]ownerCookieCred
	// In-memory owner lookup for active hosts so callbacks can locate the file.
	hostOwners map[string]string
	// Users whose auto_connect hosts have already been launched in this epoch.
	autoConnectedUsers map[string]struct{}
}

// NewDesktopSshManager creates a DesktopSshManager with resetEpoch initialized
// to 1 (0 is always rejected as an uninitialized/invalid epoch).
func NewDesktopSshManager(localBinaryPath string) *DesktopSshManager {
	epochCtx, epochCancel := context.WithCancel(context.Background())
	return &DesktopSshManager{
		resetEpoch:         1,
		retiringEpochs:     make(map[uint64]chan struct{}),
		localBinaryPath:    localBinaryPath,
		overrideBinaryPath: os.Getenv(sshworker.EnvSSHWorkerBinary),
		epochCtx:           epochCtx,
		epochCancel:        epochCancel,
		ownerCookies:       make(map[string]ownerCookieCred),
		hostOwners:         make(map[string]string),
		autoConnectedUsers: make(map[string]struct{}),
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
	m.retireEpoch(proxy, false)
}

// ResetConnectionSession retires the current auth session's SSH bridges after a
// Distributed sign-in/account switch while keeping the active HubProxy bound.
func (m *DesktopSshManager) ResetConnectionSession() {
	m.retireEpoch(nil, true)
	m.emitChanged()
}

// CloseAll retires all active SSH bridges, clears transient cookies, and
// detaches any Distributed HubProxy.
func (m *DesktopSshManager) CloseAll() {
	m.retireEpoch(nil, false)
}

func (m *DesktopSshManager) retireEpoch(nextProxy *HubProxy, keepCurrentProxy bool) uint64 {
	m.mu.Lock()
	predecessor := m.latestReset
	done := make(chan struct{})
	retiredEpoch := m.resetEpoch
	m.resetEpoch++
	newEpoch := m.resetEpoch
	m.latestReset = done
	m.retiringEpochs[retiredEpoch] = done

	oldSup := m.supervisor
	oldCancel := m.epochCancel
	m.supervisor = nil
	m.ownerCookies = make(map[string]ownerCookieCred)
	m.hostOwners = make(map[string]string)
	m.autoConnectedUsers = make(map[string]struct{})
	m.epochCtx, m.epochCancel = context.WithCancel(context.Background())

	targetProxy := nextProxy
	if keepCurrentProxy {
		targetProxy = m.proxy
	}
	if targetProxy != nil {
		m.proxy = targetProxy
		m.hubOrigin = targetProxy.baseURL
		m.endpoint = targetProxy.endpoint
		sup, err := m.newSupervisorLocked(targetProxy, newEpoch)
		if err == nil {
			m.supervisor = sup
		}
	} else {
		m.proxy = nil
		m.hubOrigin = ""
		m.endpoint = nil
	}
	m.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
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

	return newEpoch
}

func (m *DesktopSshManager) newSupervisorLocked(proxy *HubProxy, epoch uint64) (*sshworker.Supervisor, error) {
	return sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          m.runner,
		LocalBinaryPath: m.localBinaryPath,
		Version:         version.Value,
		Commit:          version.CommitHash,
		Endpoint:        proxy.endpoint,
		Callbacks:       m.newRegistrationCallbacks(proxy, proxy.baseURL, epoch),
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

func proxyHasSessionCookie(proxy *HubProxy) bool {
	if proxy == nil || proxy.client == nil || proxy.client.Jar == nil {
		return false
	}
	base, err := proxy.resolvedBase()
	if err != nil {
		return false
	}
	for _, c := range proxy.client.Jar.Cookies(base) {
		if strings.TrimSpace(c.Value) != "" {
			return true
		}
	}
	return false
}

func (m *DesktopSshManager) validateFencedAuthLocked(
	authCtx *desktoppb.DesktopSshAuthContext,
	proxy *HubProxy,
	requireSession bool,
) (string, string, error) {
	if authCtx == nil {
		return "", "", errors.New("ssh auth context is required")
	}
	expectedUserID := strings.TrimSpace(authCtx.GetExpectedUserId())
	if expectedUserID == "" {
		return "", "", errors.New("expected_user_id is required")
	}
	if authCtx.GetResetEpoch() == 0 {
		return "", "", errors.New("reset_epoch must be non-zero")
	}
	if authCtx.GetResetEpoch() != m.resetEpoch {
		return "", "", errors.New("stale reset_epoch: SSH host listing has been reset")
	}

	cookieHeader := strings.TrimSpace(authCtx.GetHubCookieHeader())
	cookieOrigin := strings.TrimSpace(authCtx.GetHubCookieOrigin())
	if (cookieHeader == "") != (cookieOrigin == "") {
		return "", "", errors.New("the Hub cookie and its source origin must be supplied together")
	}
	if cookieHeader != "" {
		parsedOrigin, err := url.Parse(cookieOrigin)
		if err != nil || !sameHubOrigin(parsedOrigin, proxy.base) {
			return "", "", errors.New("the Hub cookie source does not match the current connection")
		}
	}
	if requireSession && cookieHeader == "" && !proxyHasSessionCookie(proxy) {
		return "", "", errors.New("an authenticated Hub session cookie is required for this operation")
	}
	return expectedUserID, cookieHeader, nil
}

func (m *DesktopSshManager) recordOwnerAuthLocked(expectedUserID, hostID, cookieHeader, cookieOrigin string) {
	if cookieHeader != "" {
		m.ownerCookies[expectedUserID] = ownerCookieCred{
			header: cookieHeader,
			origin: cookieOrigin,
			epoch:  m.resetEpoch,
		}
	}
	m.hostOwners[hostID] = expectedUserID
}

func findHostByID(hosts []persistedSshHost, id string) int {
	for i := range hosts {
		if hosts[i].ID == id {
			return i
		}
	}
	return -1
}

// ListSshHosts returns all persisted SSH hosts for (currentHubOrigin, expected_user_id)
// together with the current monotonic reset_epoch (>= 1).
// List validates expected_user_id only (never reset_epoch or hub_cookie_origin),
// and triggers persisted auto_connect hosts once per (epoch, user) when the
// HubProxy carries an authenticated Hub session cookie.
func (m *DesktopSshManager) ListSshHosts(req *desktoppb.ListSshHostsDesktopRequest) (*desktoppb.ListSshHostsDesktopResponse, error) {
	expectedUserID := strings.TrimSpace(req.GetAuth().GetExpectedUserId())
	if expectedUserID == "" {
		return nil, errors.New("expected_user_id is required")
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	epoch := m.resetEpoch
	epochCtx := m.epochCtx
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	var autoConnectSpecs []sshworker.HostSpec
	if proxyHasSessionCookie(proxy) {
		if _, done := m.autoConnectedUsers[expectedUserID]; !done {
			m.autoConnectedUsers[expectedUserID] = struct{}{}
			for i := range file.Hosts {
				rec := &file.Hosts[i]
				if rec.AutoConnect {
					m.hostOwners[rec.ID] = expectedUserID
					autoConnectSpecs = append(autoConnectSpecs, m.hostSpecLocked(expectedUserID, rec, hubOrigin))
				}
			}
		}
	}

	out := make([]*leapmuxv1.SshHost, 0, len(file.Hosts))
	for i := range file.Hosts {
		out = append(out, hostRecordToProto(&file.Hosts[i], sup))
	}
	m.mu.Unlock()

	for _, spec := range autoConnectSpecs {
		_, _ = sup.Connect(epochCtx, spec, sshworker.ConnectOptions{
			Async: true,
		})
	}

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
// optionally initiates connection immediately (requiring an authenticated Hub
// session only when connect_now is true).
func (m *DesktopSshManager) CreateSshHost(ctx context.Context, req *desktoppb.CreateSshHostDesktopRequest) (*desktoppb.CreateSshHostDesktopResponse, error) {
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, err
	}
	cfg, canonicalTarget, err := sshworker.NormalizeAndValidateConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, cookieHeader, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, req.GetConnectNow())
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
		m.recordOwnerAuthLocked(expectedUserID, rec.ID, cookieHeader, strings.TrimSpace(req.GetAuth().GetHubCookieOrigin()))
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
// while the host is live (connected/connecting/reconnecting), it requires an
// authenticated Hub session and triggers an async reconnect; otherwise it
// updates without dropping any active bridge.
func (m *DesktopSshManager) UpdateSshHost(ctx context.Context, req *desktoppb.UpdateSshHostDesktopRequest) (*desktoppb.UpdateSshHostDesktopResponse, error) {
	hostID := strings.TrimSpace(req.GetId())
	if hostID == "" {
		return nil, errors.New("id is required")
	}
	cfg, canonicalTarget, err := sshworker.NormalizeAndValidateConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, cookieHeader, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false)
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
	connChanged := sshworker.ConnectionFieldsChanged(recordConfigToProto(&existing), cfg)

	liveState := sup.Status(hostID).GetState()
	needsLiveReconnect := connChanged && (liveState == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED ||
		liveState == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING ||
		liveState == leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING)
	if needsLiveReconnect {
		if _, cookieHeader, err = m.validateFencedAuthLocked(req.GetAuth(), proxy, true); err != nil {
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
		m.recordOwnerAuthLocked(expectedUserID, existing.ID, cookieHeader, strings.TrimSpace(req.GetAuth().GetHubCookieOrigin()))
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

// DeleteSshHost deletes a saved SSH host. Requires an authenticated Hub session
// ONLY when deregister_worker is true so expired sessions never block local removal.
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
	expectedUserID, cookieHeader, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, req.GetDeregisterWorker())
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	idx := findHostByID(file.Hosts, hostID)
	if idx < 0 {
		m.mu.Unlock()
		return nil, errors.New("ssh host not found")
	}
	target := file.Hosts[idx]
	spec := m.hostSpecLocked(expectedUserID, &target, hubOrigin)
	m.mu.Unlock()

	// Deregister linked Worker FIRST while the bridge is still up so the live
	// remote Worker receives Deregister and clears its state.json.
	if req.GetDeregisterWorker() && target.WorkerID != "" {
		client := newWorkerMgmtClient(proxy, cookieHeader)
		if _, deregErr := client.DeregisterWorker(ctx, &leapmuxv1.DeregisterWorkerRequest{
			WorkerId: target.WorkerID,
		}); deregErr != nil && connect.CodeOf(deregErr) != connect.CodeNotFound {
			return nil, fmt.Errorf("deregister linked worker: %w", deregErr)
		}
	}

	if req.GetStopRemoteWorker() {
		_ = sup.Disconnect(ctx, target.ID, false)
		stopCtx, stopCancel := context.WithTimeout(ctx, desktopSshStopRemoteTimeout)
		stopErr := sup.StopRemoteWorker(stopCtx, spec)
		stopCancel()
		if stopErr != nil {
			return nil, fmt.Errorf("stop remote worker: %w", stopErr)
		}
	}
	_ = sup.Remove(ctx, target.ID)

	m.mu.Lock()
	delete(m.hostOwners, target.ID)
	latestFile, loadErr := m.loadHostsLocked(hubOrigin, expectedUserID)
	if loadErr != nil {
		m.mu.Unlock()
		return nil, loadErr
	}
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
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, err
	}

	m.mu.Lock()
	proxy, hubOrigin, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, cookieHeader, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, true)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	idx := findHostByID(file.Hosts, hostID)
	if idx < 0 {
		m.mu.Unlock()
		return nil, errors.New("ssh host not found")
	}
	target := file.Hosts[idx]
	m.recordOwnerAuthLocked(expectedUserID, target.ID, cookieHeader, strings.TrimSpace(req.GetAuth().GetHubCookieOrigin()))
	spec := m.hostSpecLocked(expectedUserID, &target, hubOrigin)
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
		if rIdx := findHostByID(reloaded.Hosts, hostID); rIdx >= 0 {
			target = reloaded.Hosts[rIdx]
		}
	}
	protoHost := hostRecordToProto(&target, sup)
	m.mu.Unlock()

	return &desktoppb.ConnectSshHostDesktopResponse{Host: protoHost}, nil
}

// DisconnectSshHost disconnects an active SSH bridge without requiring an
// authenticated Hub session so local teardown always succeeds.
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
	expectedUserID, _, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	file, err := m.loadHostsLocked(hubOrigin, expectedUserID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	idx := findHostByID(file.Hosts, hostID)
	if idx < 0 {
		m.mu.Unlock()
		return nil, errors.New("ssh host not found")
	}
	target := file.Hosts[idx]
	spec := m.hostSpecLocked(expectedUserID, &target, hubOrigin)
	m.mu.Unlock()

	if err := sup.Disconnect(ctx, target.ID, false); err != nil {
		return nil, err
	}
	if req.GetStopRemoteWorker() {
		stopCtx, stopCancel := context.WithTimeout(ctx, desktopSshStopRemoteTimeout)
		stopErr := sup.StopRemoteWorker(stopCtx, spec)
		stopCancel()
		if stopErr != nil {
			return nil, stopErr
		}
	}
	m.emitChanged()
	return &desktoppb.DisconnectSshHostDesktopResponse{
		Host: hostRecordToProto(&target, sup),
	}, nil
}

// TestSshHost probes SSH connectivity, host-key status, platform metadata, and
// installed coding agents without requiring a Hub session.
func (m *DesktopSshManager) TestSshHost(ctx context.Context, req *desktoppb.TestSshHostDesktopRequest) (*desktoppb.TestSshHostDesktopResponse, error) {
	if err := sshworker.ValidateTrustHostKey(req.GetTrustHostKey(), req.GetExpectedHostKeyFingerprint()); err != nil {
		return nil, err
	}
	cfg, _, err := sshworker.NormalizeAndValidateConfig(req.GetConfig())
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	proxy, _, sup, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if _, _, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false); err != nil {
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
// Hub session.
func (m *DesktopSshManager) DiscoverSshConfigHosts(ctx context.Context, req *desktoppb.DiscoverSshConfigHostsDesktopRequest) (*desktoppb.DiscoverSshConfigHostsDesktopResponse, error) {
	m.mu.Lock()
	proxy, hubOrigin, _, err := m.requireDistributedLocked()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	expectedUserID, _, err := m.validateFencedAuthLocked(req.GetAuth(), proxy, false)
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
	savedRefs := make([]sshworker.SavedHostRef, len(file.Hosts))
	for i := range file.Hosts {
		rec := &file.Hosts[i]
		savedRefs[i] = sshworker.SavedHostRef{ID: rec.ID, Config: recordConfigToProto(rec)}
	}
	sshworker.AnnotateDiscoveredHosts(resp.GetHosts(), savedRefs)
	return &desktoppb.DiscoverSshConfigHostsDesktopResponse{
		Hosts:        resp.GetHosts(),
		SshAvailable: resp.GetSshAvailable(),
		SshVersion:   resp.GetSshVersion(),
	}, nil
}

// ResetSshHosts retires the requested reset_epoch, disconnecting all active
// bridges and clearing transient cookies without requiring any Hub session.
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
	m.mu.Unlock()

	newEpoch := m.retireEpoch(nil, true)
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
	if err := atomicfile.MkdirAllPrivate(dir); err != nil {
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
	if err := atomicfile.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write desktop ssh hosts file: %w", err)
	}
	return nil
}

// newRegistrationCallbacks builds a shared sshworker.ConnectRegistrationCallbacks
// pinned to the exact (proxy, hubOrigin, epoch) that created it.
func (m *DesktopSshManager) newRegistrationCallbacks(proxy *HubProxy, hubOrigin string, epoch uint64) sshworker.RegistrationCallbacks {
	return sshworker.NewConnectRegistrationCallbacks(sshworker.ConnectRegistrationCallbacksConfig{
		ClientForOwner: func(ownerUserID string) (leapmuxv1connect.WorkerManagementServiceClient, error) {
			m.mu.Lock()
			stale := epoch != 0 && m.resetEpoch != epoch
			activeProxy := proxy
			activeOrigin := hubOrigin
			if activeProxy == nil {
				activeProxy = m.proxy
				activeOrigin = m.hubOrigin
			}
			activeEpoch := epoch
			if activeEpoch == 0 {
				activeEpoch = m.resetEpoch
			}
			var cookieOverride string
			if ownerUserID != "" {
				if cred, ok := m.ownerCookies[ownerUserID]; ok && cred.epoch == activeEpoch && cred.header != "" {
					cookieOverride = cred.header
				}
			}
			m.mu.Unlock()

			if stale {
				return nil, errors.New("stale reset_epoch: SSH host session was reset")
			}
			if activeProxy == nil || activeOrigin == "" {
				return nil, errors.New("desktop SSH manager is not connected to a Distributed Hub")
			}
			if cookieOverride == "" && !proxyHasSessionCookie(activeProxy) {
				return nil, errors.New("hub session cookie is unavailable or expired for this SSH host")
			}
			return newWorkerMgmtClient(activeProxy, cookieOverride), nil
		},
		IsWorkerLinkedElsewhere: func(_ context.Context, ownerUserID, sshHostID, workerID string) (bool, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if epoch != 0 && m.resetEpoch != epoch {
				return false, errors.New("stale reset_epoch: SSH host session was reset")
			}
			activeOrigin := hubOrigin
			if activeOrigin == "" {
				activeOrigin = m.hubOrigin
			}
			file, loadErr := m.loadHostsLocked(activeOrigin, ownerUserID)
			if loadErr != nil {
				return false, loadErr
			}
			for i := range file.Hosts {
				if file.Hosts[i].WorkerID == workerID && file.Hosts[i].ID != sshHostID {
					return true, nil
				}
			}
			return false, nil
		},
		PersistWorkerID: func(_ context.Context, ownerUserID, sshHostID, workerID string) error {
			m.mu.Lock()
			if epoch != 0 && m.resetEpoch != epoch {
				m.mu.Unlock()
				return nil
			}
			activeOrigin := hubOrigin
			if activeOrigin == "" {
				activeOrigin = m.hubOrigin
			}
			if activeOrigin == "" || (hubOrigin != "" && m.hubOrigin != hubOrigin) {
				m.mu.Unlock()
				return nil
			}
			if ownerUserID == "" {
				ownerUserID = m.hostOwners[sshHostID]
			}
			if ownerUserID == "" {
				m.mu.Unlock()
				return nil
			}
			file, err := m.loadHostsLocked(activeOrigin, ownerUserID)
			if err != nil {
				m.mu.Unlock()
				return err
			}
			nowMs := time.Now().UTC().UnixMilli()
			updated := false
			if idx := findHostByID(file.Hosts, sshHostID); idx >= 0 {
				file.Hosts[idx].WorkerID = workerID
				file.Hosts[idx].LastConnectedAtMs = nowMs
				file.Hosts[idx].UpdatedAtMs = nowMs
				updated = true
			}
			if updated {
				err = m.saveHostsLocked(activeOrigin, ownerUserID, file)
			}
			m.mu.Unlock()
			if updated && err == nil {
				m.emitChanged()
			}
			return err
		},
	})
}

func newWorkerMgmtClient(proxy *HubProxy, cookieOverride string) leapmuxv1connect.WorkerManagementServiceClient {
	base := proxy.client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	httpClient := &http.Client{
		Transport:     base,
		CheckRedirect: proxy.client.CheckRedirect,
		Timeout:       hubtransport.DefaultUnaryTimeout,
	}
	if cookieOverride != "" {
		httpClient.Transport = fixedCookieTransport{
			base:   base,
			origin: proxy.base,
			header: cookieOverride,
		}
	} else if proxy.jar != nil {
		httpClient.Jar = proxy.jar.requestJar(proxy.base)
	} else {
		httpClient.Jar = proxy.client.Jar
	}
	return leapmuxv1connect.NewWorkerManagementServiceClient(
		connect.NewClient(connecthttp.NewTransport(httpClient, proxy.baseURL, connecthttp.WithReadMaxBytes(0))),
	)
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
