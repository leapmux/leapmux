package cmd

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/sshworker"
)

type sshHostRow struct {
	ID                  string `json:"id" table:"ID,short"`
	Name                string `json:"name,omitempty" table:"NAME"`
	Target              string `json:"target" table:"TARGET"`
	State               string `json:"state" table:"STATE,state"`
	Gateway             string `json:"gateway_name,omitempty" table:"GATEWAY"`
	GatewayWorkerID     string `json:"gateway_worker_id,omitempty"`
	WorkerID            string `json:"worker_id,omitempty" table:"WORKER,short"`
	Stage               string `json:"stage,omitempty"`
	StageDetail         string `json:"stage_detail,omitempty"`
	ErrorCode           string `json:"error_code,omitempty"`
	ErrorMessage        string `json:"error_message,omitempty" table:"ERROR"`
	HostKeyType         string `json:"host_key_type,omitempty"`
	HostKeyFingerprint  string `json:"host_key_fingerprint,omitempty"`
	RemoteOS            string `json:"remote_os,omitempty"`
	RemoteArch          string `json:"remote_arch,omitempty"`
	RemoteHostname      string `json:"remote_hostname,omitempty"`
	RemoteWorkerVersion string `json:"remote_worker_version,omitempty"`
	TransportMode       string `json:"transport_mode,omitempty"`
	BinarySource        string `json:"binary_source,omitempty"`
	AutoConnect         bool   `json:"auto_connect,omitempty"`
	ForwardAgent        bool   `json:"forward_agent,omitempty"`
}

func (r sshHostRow) QuietLines() []string { return []string{r.ID} }

type sshHostListResult struct {
	Hosts []sshHostRow `json:"hosts"`
}

func (r sshHostListResult) DefaultHiddenColumns() []string {
	gateways := map[string]struct{}{}
	for _, h := range r.Hosts {
		if h.GatewayWorkerID != "" {
			gateways[h.GatewayWorkerID] = struct{}{}
		}
	}
	if len(gateways) <= 1 {
		return []string{"gateway_name"}
	}
	return nil
}

func (r sshHostListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Hosts))
	for _, h := range r.Hosts {
		out = append(out, h.ID)
	}
	return out
}

type sshConfigHostRow struct {
	Alias        string `json:"alias" table:"ALIAS"`
	Hostname     string `json:"hostname,omitempty" table:"HOSTNAME"`
	User         string `json:"user,omitempty" table:"USER"`
	Port         int32  `json:"port,omitempty" table:"PORT"`
	ProxyJump    string `json:"proxy_jump,omitempty" table:"PROXY JUMP"`
	IdentityFile string `json:"identity_file,omitempty"`
	AlreadySaved bool   `json:"already_saved,omitempty" table:"SAVED"`
	SavedHostID  string `json:"saved_host_id,omitempty"`
}

type sshConfigHostListResult struct {
	SSHAvailable bool               `json:"ssh_available"`
	SSHVersion   string             `json:"ssh_version,omitempty"`
	Hosts        []sshConfigHostRow `json:"hosts"`
}

func (r sshConfigHostListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Hosts))
	for _, h := range r.Hosts {
		out = append(out, h.Alias)
	}
	return out
}

type sshTestRow struct {
	Target                string   `json:"target"`
	Reachable             bool     `json:"reachable"`
	ErrorCode             string   `json:"error_code,omitempty"`
	ErrorMessage          string   `json:"error_message,omitempty"`
	HostKeyType           string   `json:"host_key_type,omitempty"`
	HostKeyFingerprint    string   `json:"host_key_fingerprint,omitempty"`
	RemoteOS              string   `json:"remote_os,omitempty"`
	RemoteArch            string   `json:"remote_arch,omitempty"`
	RemoteHostname        string   `json:"remote_hostname,omitempty"`
	ExistingWorkerVersion string   `json:"existing_worker_version,omitempty"`
	ExistingWorkerPath    string   `json:"existing_worker_path,omitempty"`
	DetectedAgents        []string `json:"detected_agents,omitempty"`
	LatencyMS             int64    `json:"latency_ms,omitempty"`
}

type sshTrustResult struct {
	Target         string `json:"target"`
	Host           string `json:"host,omitempty"`
	KeyType        string `json:"key_type,omitempty"`
	Fingerprint    string `json:"fingerprint,omitempty"`
	Trusted        bool   `json:"trusted"`
	AlreadyTrusted bool   `json:"already_trusted,omitempty"`
}

func (r sshTrustResult) QuietLines() []string {
	if r.Fingerprint != "" {
		return []string{r.Fingerprint}
	}
	return []string{r.Target}
}

type sshRemoveResult struct {
	ID               string `json:"id"`
	Removed          bool   `json:"removed"`
	DeregisterWorker bool   `json:"deregister_worker"`
	StopRemoteWorker bool   `json:"stop_remote_worker"`
	// Absent when the Worker stays, and when nobody could ask the machine.
	UnsentChanges *uint32 `json:"unsent_changes,omitempty"`
}

func (r sshRemoveResult) QuietLines() []string { return []string{r.ID} }

type sshBridgeResult struct {
	ID       string `json:"id"`
	Target   string `json:"target"`
	WorkerID string `json:"worker_id,omitempty"`
	Stopped  bool   `json:"stopped"`
}

func (r sshBridgeResult) QuietLines() []string {
	if r.WorkerID != "" {
		return []string{r.WorkerID}
	}
	return []string{r.ID}
}

func sshStateLabel(s leapmuxv1.SshHostState) string {
	return cmp.Or(enumToken(s), "disconnected")
}

func sshStageLabel(s leapmuxv1.SshHostStage) string {
	return enumToken(s)
}

func sshErrorCodeLabel(code leapmuxv1.SshErrorCode) string {
	if code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED {
		return ""
	}
	return cmp.Or(enumToken(code), strings.ToLower(code.String()))
}

func sshBinarySourceLabel(src leapmuxv1.SshBinarySource) string {
	return cmp.Or(enumToken(src), "auto")
}

func sshTransportModeLabel(mode leapmuxv1.SshTransportMode) string {
	return cmp.Or(enumToken(mode), "auto")
}

func parseSshBinarySource(raw string) (leapmuxv1.SshBinarySource, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, nil
	}
	if num, ok := parseEnumToken(leapmuxv1.SshBinarySource(0), trimmed); ok {
		return leapmuxv1.SshBinarySource(num), nil
	}
	return leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED, cli.Usagef(
		"invalid --binary-source %q; expected %s",
		raw, strings.Join(enumTokens(leapmuxv1.SshBinarySource(0)), ", "),
	)
}

func parseSshTransportMode(raw string) (leapmuxv1.SshTransportMode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO, nil
	}
	if num, ok := parseEnumToken(leapmuxv1.SshTransportMode(0), trimmed); ok {
		return leapmuxv1.SshTransportMode(num), nil
	}
	return leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED, cli.Usagef(
		"invalid --transport %q; expected %s",
		raw, strings.Join(enumTokens(leapmuxv1.SshTransportMode(0)), ", "),
	)
}

func formatSshConfigEndpoint(cfg *leapmuxv1.SshHostConfig) string {
	raw := strings.TrimSpace(cfg.GetTarget())
	if parsed, err := sshworker.ParseTarget(raw); err == nil {
		user := parsed.User
		if u := strings.TrimSpace(cfg.GetUser()); u != "" {
			user = u
		}
		port := parsed.Port
		if cfg.GetPort() > 0 {
			port = cfg.GetPort()
		}
		host := parsed.Host
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		out := host
		if user != "" {
			out = user + "@" + out
		}
		if port > 0 {
			out = fmt.Sprintf("%s:%d", out, port)
		}
		return out
	}
	return raw
}

func sshHostRowOf(h *leapmuxv1.SshHost, gw sshGateway) sshHostRow {
	cfg := h.GetConfig()
	st := h.GetStatus()
	name := cfg.GetDisplayName()
	if name == "" {
		name = cfg.GetTarget()
	}
	target := formatSshConfigEndpoint(cfg)
	var gatewayLabel string
	if gw.WorkerID != "" {
		gatewayLabel = gw.label()
	}
	return sshHostRow{
		ID:                  h.GetId(),
		Name:                name,
		Target:              target,
		State:               sshStateLabel(st.GetState()),
		Gateway:             gatewayLabel,
		GatewayWorkerID:     gw.WorkerID,
		WorkerID:            h.GetWorkerId(),
		Stage:               sshStageLabel(st.GetStage()),
		StageDetail:         st.GetStageDetail(),
		ErrorCode:           sshErrorCodeLabel(st.GetErrorCode()),
		ErrorMessage:        st.GetErrorMessage(),
		HostKeyType:         st.GetHostKey().GetKeyType(),
		HostKeyFingerprint:  st.GetHostKey().GetFingerprint(),
		RemoteOS:            st.GetRemoteOs(),
		RemoteArch:          st.GetRemoteArch(),
		RemoteHostname:      st.GetRemoteHostname(),
		RemoteWorkerVersion: st.GetRemoteWorkerVersion(),
		TransportMode:       sshTransportModeLabel(cfg.GetTransportMode()),
		BinarySource:        sshBinarySourceLabel(cfg.GetBinarySource()),
		AutoConnect:         cfg.GetAutoConnect(),
		ForwardAgent:        cfg.GetForwardAgent(),
	}
}

func sshTestRowOf(target string, res *leapmuxv1.SshTestResult) sshTestRow {
	return sshTestRow{
		Target:                target,
		Reachable:             res.GetReachable(),
		ErrorCode:             sshErrorCodeLabel(res.GetErrorCode()),
		ErrorMessage:          res.GetErrorMessage(),
		HostKeyType:           res.GetHostKey().GetKeyType(),
		HostKeyFingerprint:    res.GetHostKey().GetFingerprint(),
		RemoteOS:              res.GetRemoteOs(),
		RemoteArch:            res.GetRemoteArch(),
		RemoteHostname:        res.GetRemoteHostname(),
		ExistingWorkerVersion: res.GetExistingWorkerVersion(),
		ExistingWorkerPath:    res.GetExistingWorkerPath(),
		DetectedAgents:        res.GetDetectedAgents(),
		LatencyMS:             res.GetLatencyMs(),
	}
}

func sshPortFlag(inv *cli.Invocation) (int32, error) {
	if !inv.Changed("port") {
		return 0, nil
	}
	p, err := inv.Command.Flags().GetInt("port")
	if err != nil {
		return 0, err
	}
	if p < 1 || p > 65535 {
		return 0, cli.Usagef("--port must be between 1 and 65535, got %d", p)
	}
	return int32(p), nil
}

func sshDurationFlag(inv *cli.Invocation, name string, fallback time.Duration) (time.Duration, error) {
	d, err := inv.Command.Flags().GetDuration(name)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		if inv.Changed(name) {
			return 0, cli.Usagef("--%s must be greater than zero", name)
		}
		return fallback, nil
	}
	return d, nil
}
