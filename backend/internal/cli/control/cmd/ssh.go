package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/sshworker"
)

const (
	defaultSshConnectTimeout = 3 * time.Minute
	defaultSshTestTimeout    = 90 * time.Second
	sshStopWorkerTimeout     = 60 * time.Second
)

func newSshCommand() *cobra.Command {
	listCmd := cli.NewLeaf(cli.Leaf{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List configured SSH hosts and their connection state",
		Examples: []cli.Example{
			{Command: "leapmux ssh list"},
			{Command: "leapmux ssh list --json"},
		},
		Run: runSshList,
	})

	getCmd := cli.NewLeaf(cli.Leaf{
		Use:   "get <host>",
		Short: "Show configuration and live status for one SSH host",
		Args: map[string]string{
			"host": "SSH host ID, unique ID prefix, display name, or target",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh get gpu-box"},
		},
		Complete: completeSshHostArg,
		Run:      runSshGet,
	})

	connectCmd := cli.NewLeaf(cli.Leaf{
		Use:     "connect <target>",
		Short:   "Connect an SSH host as a LeapMux Worker (bootstraps automatically when needed)",
		Mutates: true,
		Args: map[string]string{
			"target": "SSH config alias, user@host[:port], or ssh://user@host[:port]",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh connect gpu-box"},
			{Comment: "Connect with an explicit display name and jump host.", Command: "leapmux ssh connect alice@10.0.0.42 --name gpu-box --proxy-jump bastion"},
			{Comment: "Trust an unknown host key non-interactively on first contact.", Command: "leapmux ssh connect gpu-box --trust-host-key"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("name", "", "optional display name for the SSH host and Worker")
			fs.String("user", "", "override SSH username")
			fs.Int("port", 0, "override SSH port (1-65535)")
			fs.String("identity", "", "path to SSH private key file")
			fs.String("proxy-jump", "", "SSH ProxyJump host specification")
			fs.String("remote-dir", "", "remote directory for Worker state and cached binaries")
			fs.String("binary-source", "auto", "binary provisioning source: auto, upload, download, or existing")
			cli.SetEnum(fs, "binary-source", "auto", "upload", "download", "existing")
			fs.String("worker-binary", "", "local Worker binary to upload (CLI Distributed mode only; rejected when Hub SSH is enabled)")
			fs.String("transport", "auto", "connection transport: auto, bridge, or direct")
			cli.SetEnum(fs, "transport", "auto", "bridge", "direct")
			fs.Bool("auto-connect", false, "automatically reconnect this SSH host when LeapMux starts")
			fs.Bool("forward-agent", false, "forward local SSH agent (-o ForwardAgent=yes; remote agents inherit local SSH keys)")
			fs.StringArray("ssh-option", nil, "additional safe OpenSSH -o Key=Value option; repeat for multiple")
			fs.Bool("trust-host-key", false, "trust an unknown host key on first contact (never bypasses a changed host key)")
			fs.Bool("no-wait", false, "start connecting asynchronously without waiting for the Worker to come online")
			fs.Duration("timeout", defaultSshConnectTimeout, "maximum time to wait for SSH bootstrap and Worker startup")
			for _, name := range []string{"name", "user", "port", "identity", "proxy-jump", "forward-agent", "ssh-option", "trust-host-key"} {
				cli.SetFlagGroup(fs, name, "Connection")
			}
			for _, name := range []string{"remote-dir", "binary-source", "worker-binary", "transport"} {
				cli.SetFlagGroup(fs, name, "Provisioning")
			}
			for _, name := range []string{"auto-connect", "no-wait", "timeout"} {
				cli.SetFlagGroup(fs, name, "Wait")
			}
		},
		Complete: completeSshTargetArg,
		Run:      runSshConnect,
	})

	disconnectCmd := cli.NewLeaf(cli.Leaf{
		Use:     "disconnect <host>",
		Short:   "Disconnect an SSH host bridge (remote Worker tabs survive unless --stop-worker is set)",
		Mutates: true,
		Args: map[string]string{
			"host": "SSH host ID, unique ID prefix, display name, or target",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh disconnect gpu-box"},
			{Comment: "Also stop the remote Worker daemon.", Command: "leapmux ssh disconnect gpu-box --stop-worker"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("stop-worker", false, "stop the remote Worker daemon (ends remote agents and terminals)")
		},
		Complete: completeSshHostArg,
		Run:      runSshDisconnect,
	})

	reconnectCmd := cli.NewLeaf(cli.Leaf{
		Use:     "reconnect <host>",
		Short:   "Reconnect a saved SSH host",
		Mutates: true,
		Args: map[string]string{
			"host": "SSH host ID, unique ID prefix, display name, or target",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh reconnect gpu-box"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("trust-host-key", false, "trust an unknown host key on first contact (never bypasses a changed host key)")
			fs.Bool("no-wait", false, "start reconnecting asynchronously without waiting for the Worker to come online")
			fs.Duration("timeout", defaultSshConnectTimeout, "maximum time to wait for SSH reconnection")
		},
		Complete: completeSshHostArg,
		Run:      runSshReconnect,
	})

	removeCmd := cli.NewLeaf(cli.Leaf{
		Use:         "remove <host>",
		Aliases:     []string{"rm"},
		Short:       "Remove a saved SSH host and deregister its linked Worker by default",
		Mutates:     true,
		Destructive: true,
		Args: map[string]string{
			"host": "SSH host ID, unique ID prefix, display name, or target",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh remove gpu-box"},
			{Comment: "Remove the SSH host entry while keeping the registered Worker.", Command: "leapmux ssh remove gpu-box --keep-worker"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("keep-worker", false, "keep the linked LeapMux Worker registration on the Hub")
			fs.Bool("stop-worker", false, "stop the remote Worker daemon before removing")
		},
		Complete: completeSshHostArg,
		Run:      runSshRemove,
	})

	testCmd := cli.NewLeaf(cli.Leaf{
		Use:   "test <target>",
		Short: "Test SSH connectivity, host key status, remote platform, and detected agents",
		Args: map[string]string{
			"target": "saved SSH host or raw SSH target (alias, user@host[:port], or ssh://...)",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh test gpu-box"},
			{Command: "leapmux ssh test alice@10.0.0.42:2222 --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("user", "", "override SSH username")
			fs.Int("port", 0, "override SSH port (1-65535)")
			fs.String("identity", "", "path to SSH private key file")
			fs.String("proxy-jump", "", "SSH ProxyJump host specification")
			fs.Bool("trust-host-key", false, "trust an unknown host key on first contact (never bypasses a changed host key)")
			fs.Duration("timeout", defaultSshTestTimeout, "maximum time to wait for the SSH probe")
		},
		Complete: completeSshTargetArg,
		Run:      runSshTest,
	})

	configListCmd := cli.NewLeaf(cli.Leaf{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List hosts discovered from ~/.ssh/config",
		Examples: []cli.Example{
			{Command: "leapmux ssh config list"},
		},
		Run: runSshConfigList,
	})
	configGroup := cli.Group("config", "Inspect hosts discovered from ~/.ssh/config", configListCmd)

	trustCmd := cli.NewLeaf(cli.Leaf{
		Use:     "trust <target-or-host>",
		Short:   "Verify and trust an unknown SSH host key in known_hosts (refuses changed keys)",
		Mutates: true,
		Args: map[string]string{
			"target-or-host": "saved SSH host or raw SSH target",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh trust gpu-box"},
			{Command: "leapmux ssh trust gpu-box --yes"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("user", "", "override SSH username")
			fs.Int("port", 0, "override SSH port (1-65535)")
			fs.String("identity", "", "path to SSH private key file")
			fs.String("proxy-jump", "", "SSH ProxyJump host specification")
			fs.Bool("yes", false, "skip interactive confirmation prompt for an unknown host key")
		},
		Complete: completeSshTargetArg,
		Run:      runSshTrust,
	})

	bridgeCmd := cli.NewLeaf(cli.Leaf{
		Use:     "bridge <target>",
		Short:   "Run a foreground SSH bridge for a Distributed Hub (exits cleanly on Ctrl-C)",
		Mutates: true,
		Args: map[string]string{
			"target": "SSH config alias, user@host[:port], or ssh://user@host[:port]",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh bridge gpu-box"},
			{Command: "leapmux ssh bridge alice@10.0.0.42 --proxy-jump bastion"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("user", "", "override SSH username")
			fs.Int("port", 0, "override SSH port (1-65535)")
			fs.String("identity", "", "path to SSH private key file")
			fs.String("proxy-jump", "", "SSH ProxyJump host specification")
			fs.String("remote-dir", "", "remote directory for Worker state and cached binaries")
			fs.String("binary-source", "auto", "binary provisioning source: auto, upload, download, or existing")
			cli.SetEnum(fs, "binary-source", "auto", "upload", "download", "existing")
			fs.String("worker-binary", "", "local Worker binary to upload (overrides same-arch auto-upload)")
			fs.Bool("forward-agent", false, "forward local SSH agent (-o ForwardAgent=yes)")
			fs.StringArray("ssh-option", nil, "additional safe OpenSSH -o Key=Value option; repeat for multiple")
			fs.Bool("trust-host-key", false, "trust an unknown host key on first contact (never bypasses a changed host key)")
			for _, name := range []string{"user", "port", "identity", "proxy-jump", "forward-agent", "ssh-option", "trust-host-key"} {
				cli.SetFlagGroup(fs, name, "Connection")
			}
			for _, name := range []string{"remote-dir", "binary-source", "worker-binary"} {
				cli.SetFlagGroup(fs, name, "Provisioning")
			}
		},
		Complete: completeSshTargetArg,
		Run:      runSshBridge,
	})

	grp := withSshPolicy(cli.Group("ssh", "Connect, inspect, and manage zero-install SSH-hosted Workers",
		listCmd,
		getCmd,
		connectCmd,
		disconnectCmd,
		reconnectCmd,
		removeCmd,
		testCmd,
		configGroup,
		trustCmd,
		bridgeCmd,
	), commandSshPolicy{sshManagement: true})
	cli.DisallowInheritedFlags(grp, "ssh")
	return grp
}

// rejectSshMutationInsideTab enforces the tab-sandbox boundary on all 8
// non-read-only `leapmux ssh` subcommands. Only `ssh list` and `ssh get` are
// permitted inside a LeapMux tab.
func rejectSshMutationInsideTab() error {
	if inTabEnv() {
		return cli.Newf(cli.CodePermissionDenied, "this ssh command is not allowed inside a LeapMux tab").
			WithHint(`run it outside a LeapMux tab; only "leapmux ssh list" and "leapmux ssh get" are available inside a tab`)
	}
	return nil
}

// Output row types ---------------------------------------------------------

type sshHostRow struct {
	ID                  string `json:"id" table:"ID,short"`
	Name                string `json:"name,omitempty" table:"NAME"`
	Target              string `json:"target" table:"TARGET"`
	State               string `json:"state" table:"STATE,state"`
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
	switch s {
	case leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED:
		return "connected"
	case leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING:
		return "connecting"
	case leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING:
		return "reconnecting"
	case leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED:
		return "disconnected"
	case leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR:
		return "error"
	default:
		return "disconnected"
	}
}

func sshStageLabel(s leapmuxv1.SshHostStage) string {
	switch s {
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_UNSPECIFIED:
		return ""
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING:
		return "probing"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_CHECKING_BINARY:
		return "checking_binary"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY:
		return "uploading_binary"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY:
		return "downloading_binary"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING:
		return "registering"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER:
		return "starting_worker"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL:
		return "connecting_channel"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY:
		return "ready"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_RECONNECTING:
		return "reconnecting"
	case leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED:
		return "worker_deleted"
	default:
		return ""
	}
}

func sshErrorCodeLabel(code leapmuxv1.SshErrorCode) string {
	switch code {
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED:
		return ""
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_SSH_UNAVAILABLE:
		return "ssh_unavailable"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN:
		return "host_key_unknown"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED:
		return "host_key_changed"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED:
		return "auth_failed"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE:
		return "unreachable"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM:
		return "unsupported_platform"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC:
		return "remote_noexec"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE:
		return "binary_unavailable"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED:
		return "registration_failed"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED:
		return "bridge_disconnected"
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT:
		return "timeout"
	default:
		return strings.ToLower(code.String())
	}
}

func sshBinarySourceLabel(src leapmuxv1.SshBinarySource) string {
	switch src {
	case leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD:
		return "upload"
	case leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD:
		return "download"
	case leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING:
		return "existing"
	default:
		return "auto"
	}
}

func sshTransportModeLabel(mode leapmuxv1.SshTransportMode) string {
	switch mode {
	case leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE:
		return "bridge"
	case leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT:
		return "direct"
	default:
		return "auto"
	}
}

func parseSshBinarySource(raw string) (leapmuxv1.SshBinarySource, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, nil
	case "upload":
		return leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD, nil
	case "download":
		return leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD, nil
	case "existing":
		return leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING, nil
	default:
		return leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED, cli.Usagef("invalid --binary-source %q; expected auto, upload, download, or existing", raw)
	}
}

func parseSshTransportMode(raw string) (leapmuxv1.SshTransportMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO, nil
	case "bridge":
		return leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE, nil
	case "direct":
		return leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT, nil
	default:
		return leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED, cli.Usagef("invalid --transport %q; expected auto, bridge, or direct", raw)
	}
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

func sshHostRowOf(h *leapmuxv1.SshHost) sshHostRow {
	cfg := h.GetConfig()
	st := h.GetStatus()
	name := cfg.GetDisplayName()
	if name == "" {
		name = cfg.GetTarget()
	}
	target := formatSshConfigEndpoint(cfg)
	return sshHostRow{
		ID:                  h.GetId(),
		Name:                name,
		Target:              target,
		State:               sshStateLabel(st.GetState()),
		WorkerID:            h.GetWorkerId(),
		Stage:               sshStageLabel(st.GetStage()),
		StageDetail:         st.GetStageDetail(),
		ErrorCode:           sshErrorCodeLabel(st.GetErrorCode()),
		ErrorMessage:        st.GetErrorMessage(),
		HostKeyType:         st.GetHostKeyType(),
		HostKeyFingerprint:  st.GetHostKeyFingerprint(),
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
		HostKeyType:           res.GetHostKeyType(),
		HostKeyFingerprint:    res.GetHostKeyFingerprint(),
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

func canPromptSshInteractive(inv *cli.Invocation) bool {
	if os.Getenv("LEAPMUX_CONTROL_NO_PROMPT") != "" {
		return false
	}
	if inv != nil && inv.Printer != nil && inv.Printer.Format != cli.FormatText {
		return false
	}
	in := os.Stdin
	if inv != nil && inv.Stdin != nil {
		f, ok := inv.Stdin.(*os.File)
		if !ok {
			return false
		}
		in = f
	}
	return cli.IsTerminalFile(in)
}

func promptTrustHostKey(inv *cli.Invocation, label, endpoint, keyType, fingerprint string) (bool, error) {
	errOut := errOutOf(inv)
	if errOut == nil {
		errOut = os.Stderr
	}
	in := inv.Stdin
	if in == nil {
		in = os.Stdin
	}
	_, _ = fmt.Fprintf(errOut, "First time connecting to %q.\n", cli.SanitizeSingleLine(label))
	_, _ = fmt.Fprintf(errOut, "  Host:        %s\n", cli.SanitizeSingleLine(endpoint))
	_, _ = fmt.Fprintf(errOut, "  Key type:    %s\n", cli.SanitizeSingleLine(keyType))
	_, _ = fmt.Fprintf(errOut, "  Fingerprint: %s\n", cli.SanitizeSingleLine(fingerprint))
	_, _ = fmt.Fprintf(errOut, "Trust this host key? [y/N]: ")
	line, err := cli.ReadLine(inv.Context, in)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", nil
}

func sshErrorKnownHostsEntry(err error) string {
	var se *sshworker.SshError
	if errors.As(err, &se) {
		return se.HostKeyKnownHostsEntry
	}
	return ""
}

func formatKnownHostsResetEntry(knownHostsEntry, target string) string {
	entry := strings.TrimSpace(knownHostsEntry)
	if entry == "" {
		if parsed, err := sshworker.ParseTarget(strings.TrimSpace(target)); err == nil {
			if parsed.Port > 0 && parsed.Port != 22 {
				entry = fmt.Sprintf("[%s]:%d", parsed.Host, parsed.Port)
			} else {
				entry = parsed.Host
			}
		} else {
			entry = strings.TrimSpace(target)
		}
	}
	if entry == "" {
		return "<host>"
	}
	return shellquote.POSIX.Arg(entry)
}

func hostKeyChangedCLIError(target, knownHostsEntry, keyType, fingerprint string) error {
	msg := fmt.Sprintf("SSH host key for %q has changed; connection refused", target)
	if fingerprint != "" {
		msg += fmt.Sprintf(" (presented %s %s)", keyType, fingerprint)
	}
	return cli.Newf(cli.CodePermissionDenied, "%s", msg).
		WithHint(`verify the server key with its administrator, then reset with "ssh-keygen -R %s"`, formatKnownHostsResetEntry(knownHostsEntry, target))
}

func hostKeyUnknownCLIError(target, keyType, fingerprint string) error {
	msg := fmt.Sprintf("SSH host key for %q is unknown", target)
	if fingerprint != "" {
		msg += fmt.Sprintf(" (%s %s)", keyType, fingerprint)
	}
	return cli.Newf(cli.CodePermissionDenied, "%s", msg).
		WithHint(`verify and trust it with "leapmux ssh trust %s" or pass --trust-host-key`, target)
}

func confirmTrustUnknownHostKey(
	inv *cli.Invocation,
	label, endpoint, keyType, fingerprint string,
	autoTrust bool,
	nonInteractiveErr error,
	abortedMsg string,
) error {
	if autoTrust {
		return nil
	}
	if !canPromptSshInteractive(inv) {
		return nonInteractiveErr
	}
	if label == "" {
		label = endpoint
	}
	ok, err := promptTrustHostKey(inv, label, endpoint, keyType, fingerprint)
	if err != nil {
		return err
	}
	if !ok {
		return cli.Newf(cli.CodePermissionDenied, "%s", abortedMsg)
	}
	return nil
}

// preTrustHubHostKey inspects the remote host key on the Hub without running
// remote shell commands when a caller asks for `--trust-host-key --no-wait`
// (async connect does not surface HOST_KEY_UNKNOWN synchronously). Returns the
// verified fingerprint to pass on the async connect request, or empty string
// when the host key is already trusted.
func preTrustHubHostKey(
	ctx context.Context,
	c *control.HubClient,
	cfg *leapmuxv1.SshHostConfig,
) (trust bool, expectedFP string, err error) {
	resp, err := c.SshHostServiceLong().TrustSshHostKey(ctx, &leapmuxv1.TrustSshHostKeyRequest{
		Config: cfg,
		Trust:  false,
	})
	if err != nil {
		return false, "", err
	}
	res := resp.GetResult()
	switch res.GetState() {
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
		return false, "", hostKeyChangedCLIError(cfg.GetTarget(), res.GetHostKeyKnownHostsEntry(), res.GetHostKeyType(), res.GetHostKeyFingerprint())
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN:
		fp := res.GetHostKeyFingerprint()
		if fp == "" {
			return false, "", hostKeyUnknownCLIError(cfg.GetTarget(), res.GetHostKeyType(), fp)
		}
		return true, fp, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
		return false, "", nil
	default:
		return false, "", nil
	}
}

// resolveHubOrLocalSshHosts lists SSH hosts from the Hub (when Hub SSH is enabled
// or via read-only tab IPC) or from the local CLI Distributed store.
func listSshHostsForPeer(ctx context.Context, peer control.Peer) (hosts []*leapmuxv1.SshHost, hubEnabled bool, err error) {
	switch c := peer.(type) {
	case *control.WorkerIPCClient:
		var resp leapmuxv1.ListSshHostsResponse
		if err := hubCallUnary(ctx, peer, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{}, &resp); err != nil {
			return nil, false, err
		}
		return resp.GetHosts(), true, nil
	case *control.HubClient:
		enabled, err := control.HubSshEnabled(ctx, c)
		if err != nil {
			return nil, false, err
		}
		if enabled {
			var resp leapmuxv1.ListSshHostsResponse
			if err := hubCallUnary(ctx, c, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{}, &resp); err != nil {
				return nil, true, err
			}
			return resp.GetHosts(), true, nil
		}
		mgr, err := control.NewLocalSshManager(c, nil)
		if err != nil {
			return nil, false, err
		}
		localHosts, err := mgr.List(ctx)
		return localHosts, false, err
	default:
		return nil, false, fmt.Errorf("unsupported control peer %T", peer)
	}
}

func resolveSavedSshHost(hosts []*leapmuxv1.SshHost, ref string) (*leapmuxv1.SshHost, error) {
	found, amb := control.ResolveSshHostInSlice(hosts, ref)
	if found != nil {
		return found, nil
	}
	if len(amb) > 0 {
		candidates := make([]cli.Candidate, 0, len(amb))
		for _, h := range amb {
			label := h.GetConfig().GetDisplayName()
			if label == "" {
				label = h.GetConfig().GetTarget()
			}
			candidates = append(candidates, cli.Candidate{ID: h.GetId(), Kind: "ssh_host", Title: label})
		}
		e := cli.Newf(cli.CodeAmbiguousTarget, "%d SSH hosts match %q", len(candidates), ref)
		e.Candidates = candidates
		return nil, e
	}
	return nil, cli.Newf(cli.CodeNotFound, "no SSH host matches %q", ref).
		WithHint(`list configured SSH hosts with "leapmux ssh list"`)
}

// Command implementations --------------------------------------------------

func runSshList(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	hosts, _, err := listSshHostsForPeer(s.ctx, s.c)
	if err != nil {
		return nil, err
	}
	rows := make([]sshHostRow, 0, len(hosts))
	for _, h := range hosts {
		rows = append(rows, sshHostRowOf(h))
	}
	return sshHostListResult{Hosts: rows}, nil
}

func runSshGet(inv *cli.Invocation) (any, error) {
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	hosts, _, err := listSshHostsForPeer(s.ctx, s.c)
	if err != nil {
		return nil, err
	}
	host, err := resolveSavedSshHost(hosts, ref)
	if err != nil {
		return nil, err
	}
	return sshHostRowOf(host), nil
}

func buildSshConfigFromFlags(inv *cli.Invocation, target string, base *leapmuxv1.SshHostConfig) (*leapmuxv1.SshHostConfig, error) {
	cfg := &leapmuxv1.SshHostConfig{
		Target:        target,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	}
	if base != nil {
		cfg.Target = base.GetTarget()
		cfg.DisplayName = base.GetDisplayName()
		cfg.User = base.GetUser()
		cfg.Port = base.GetPort()
		cfg.IdentityFile = base.GetIdentityFile()
		cfg.ProxyJump = base.GetProxyJump()
		cfg.RemoteDataDir = base.GetRemoteDataDir()
		cfg.BinarySource = base.GetBinarySource()
		cfg.TransportMode = base.GetTransportMode()
		cfg.AutoConnect = base.GetAutoConnect()
		cfg.ForwardAgent = base.GetForwardAgent()
		cfg.ExtraSshOptions = append([]string(nil), base.GetExtraSshOptions()...)
	}
	if strings.TrimSpace(target) != "" && base == nil {
		cfg.Target = strings.TrimSpace(target)
	}
	if inv.Changed("name") {
		cfg.DisplayName = strings.TrimSpace(stringFlag(inv, "name"))
	}
	if inv.Changed("user") {
		cfg.User = strings.TrimSpace(stringFlag(inv, "user"))
	}
	if port, err := sshPortFlag(inv); err != nil {
		return nil, err
	} else if port > 0 {
		cfg.Port = port
	}
	if inv.Changed("identity") {
		cfg.IdentityFile = strings.TrimSpace(stringFlag(inv, "identity"))
	}
	if inv.Changed("proxy-jump") {
		cfg.ProxyJump = strings.TrimSpace(stringFlag(inv, "proxy-jump"))
	}
	if inv.Changed("remote-dir") {
		cfg.RemoteDataDir = strings.TrimSpace(stringFlag(inv, "remote-dir"))
	}
	if inv.Changed("binary-source") {
		src, err := parseSshBinarySource(stringFlag(inv, "binary-source"))
		if err != nil {
			return nil, err
		}
		cfg.BinarySource = src
	}
	if inv.Changed("transport") {
		tr, err := parseSshTransportMode(stringFlag(inv, "transport"))
		if err != nil {
			return nil, err
		}
		cfg.TransportMode = tr
	}
	if inv.Changed("auto-connect") {
		cfg.AutoConnect = boolFlag(inv, "auto-connect")
	}
	if inv.Changed("forward-agent") {
		cfg.ForwardAgent = boolFlag(inv, "forward-agent")
	}
	if inv.Changed("ssh-option") {
		cfg.ExtraSshOptions = inv.StringArray("ssh-option")
	}
	if err := sshworker.ValidateConfig(cfg); err != nil {
		return nil, cli.Usagef("invalid SSH host configuration: %v", err)
	}
	return cfg, nil
}

func runSshConnect(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target")
	if err != nil {
		return nil, err
	}
	timeout, err := sshDurationFlag(inv, "timeout", defaultSshConnectTimeout)
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	hosts, hubEnabled, err := listSshHostsForPeer(ctx, c)
	if err != nil {
		return nil, err
	}

	workerBinary := strings.TrimSpace(stringFlag(inv, "worker-binary"))
	if workerBinary != "" && hubEnabled {
		return nil, cli.Usagef("--worker-binary is only supported when SSH runs locally in Distributed mode (this Hub has ssh_hosts_enabled=true)").
			WithHint("set LEAPMUX_SSH_WORKER_BINARY on the Hub process to override the uploaded Worker binary")
	}

	var baseCfg *leapmuxv1.SshHostConfig
	if saved, _ := control.ResolveSshHostInSlice(hosts, target); saved != nil {
		baseCfg = saved.GetConfig()
	}
	cfg, err := buildSshConfigFromFlags(inv, target, baseCfg)
	if err != nil {
		return nil, err
	}
	trustFlag := boolFlag(inv, "trust-host-key")
	noWait := boolFlag(inv, "no-wait")

	if hubEnabled {
		host, err := ensureHubSshHostWithPrompt(ctx, inv, c, cfg, trustFlag, !noWait)
		if err != nil {
			return nil, err
		}
		return sshHostRowOf(host), nil
	}

	// Distributed Hub (ssh_hosts_enabled == false): run locally via LocalSshManager.
	mgr, err := control.NewLocalSshManager(c, nil)
	if err != nil {
		return nil, err
	}
	if cfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE {
		return nil, cli.Usagef("persistent SSH bridge mode on a Hub with SSH disabled must stay running in the foreground").
			WithHint(`run "leapmux ssh bridge %s" to hold the SSH bridge open, or pass --transport direct if the remote host can reach the Hub directly`, target)
	}
	host, cleanup, err := connectLocalSshWithPrompt(ctx, inv, mgr, control.LocalConnectOptions{
		Config:             cfg,
		OverrideBinaryPath: workerBinary,
		TrustHostKey:       trustFlag,
		WaitOnline:         !noWait,
		ForceDirect:        cfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	}, false)
	if cleanup != nil {
		_ = cleanup()
	}
	if err != nil {
		return nil, err
	}
	return sshHostRowOf(host), nil
}

// ensureHubSshHostWithPrompt calls EnsureSshHost on a Hub with SSH enabled,
// handling unknown host keys via --trust-host-key (pinning the presented
// fingerprint) or an interactive TTY confirmation prompt, while never bypassing
// HOST_KEY_CHANGED.
func ensureHubSshHostWithPrompt(
	ctx context.Context,
	inv *cli.Invocation,
	c *control.HubClient,
	cfg *leapmuxv1.SshHostConfig,
	trustFlag bool,
	waitOnline bool,
) (*leapmuxv1.SshHost, error) {
	var (
		initTrust bool
		initFP    string
	)
	if trustFlag && !waitOnline {
		var pErr error
		initTrust, initFP, pErr = preTrustHubHostKey(ctx, c, cfg)
		if pErr != nil {
			return nil, pErr
		}
	}
	resp, err := c.SshHostServiceLong().EnsureSshHost(ctx, &leapmuxv1.EnsureSshHostRequest{
		Config:                     cfg,
		TrustHostKey:               initTrust,
		ExpectedHostKeyFingerprint: initFP,
		WaitOnline:                 waitOnline,
	})
	if err != nil {
		return nil, err
	}
	host := resp.GetHost()
	if host == nil {
		return nil, errors.New("hub returned an empty SSH host response")
	}
	return handleHubConnectResult(ctx, inv, c, host, cfg.GetDisplayName(), cfg.GetTarget(), trustFlag, waitOnline, "host key not trusted; connection aborted")
}

func handleHubConnectResult(
	ctx context.Context,
	inv *cli.Invocation,
	c *control.HubClient,
	host *leapmuxv1.SshHost,
	label, target string,
	trustFlag, waitOnline bool,
	abortedMsg string,
) (*leapmuxv1.SshHost, error) {
	st := host.GetStatus()
	switch st.GetErrorCode() {
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED:
		return nil, hostKeyChangedCLIError(target, st.GetHostKeyKnownHostsEntry(), st.GetHostKeyType(), st.GetHostKeyFingerprint())
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN:
		fp := st.GetHostKeyFingerprint()
		keyType := st.GetHostKeyType()
		if fp == "" {
			return nil, hostKeyUnknownCLIError(target, keyType, fp)
		}
		if err := confirmTrustUnknownHostKey(
			inv, label, target, keyType, fp, trustFlag,
			hostKeyUnknownCLIError(target, keyType, fp),
			abortedMsg,
		); err != nil {
			return nil, err
		}
		retryResp, rErr := c.SshHostServiceLong().ConnectSshHost(ctx, &leapmuxv1.ConnectSshHostRequest{
			Id:                         host.GetId(),
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: fp,
			WaitOnline:                 waitOnline,
		})
		if rErr != nil {
			return nil, rErr
		}
		host = retryResp.GetHost()
		if host.GetStatus().GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
			return nil, hostKeyChangedCLIError(target, host.GetStatus().GetHostKeyKnownHostsEntry(), host.GetStatus().GetHostKeyType(), host.GetStatus().GetHostKeyFingerprint())
		}
	default:
	}
	if waitOnline && host.GetStatus().GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR {
		msg := host.GetStatus().GetErrorMessage()
		if msg == "" {
			msg = "SSH connection failed"
		}
		return nil, cli.Newf(cli.CodeInternal, "%s", msg)
	}
	return host, nil
}

func connectLocalSshWithPrompt(
	ctx context.Context,
	inv *cli.Invocation,
	mgr *control.LocalSshManager,
	opts control.LocalConnectOptions,
	forceBridge bool,
) (*leapmuxv1.SshHost, func() error, error) {
	firstOpts := opts
	firstOpts.TrustHostKey = false
	firstOpts.ExpectedHostKeyFingerprint = ""

	host, cleanup, err := mgr.StartBridge(ctx, firstOpts, forceBridge)
	if err == nil {
		return host, cleanup, nil
	}
	code := sshworker.ErrorCodeOf(err)
	st := host.GetStatus()
	if code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED || st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
		return nil, nil, hostKeyChangedCLIError(opts.Config.GetTarget(), cmp.Or(st.GetHostKeyKnownHostsEntry(), sshErrorKnownHostsEntry(err)), st.GetHostKeyType(), st.GetHostKeyFingerprint())
	}
	if code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN {
		fp := st.GetHostKeyFingerprint()
		keyType := st.GetHostKeyType()
		if fp == "" {
			if probe, pErr := sshworker.ProbeHostKey(ctx, mgr.Runner, opts.Config); pErr == nil {
				fp = probe.Fingerprint
				keyType = probe.KeyType
			}
		}
		if fp == "" {
			return nil, nil, hostKeyUnknownCLIError(opts.Config.GetTarget(), keyType, fp)
		}
		if err := confirmTrustUnknownHostKey(
			inv, opts.Config.GetDisplayName(), opts.Config.GetTarget(), keyType, fp, opts.TrustHostKey,
			hostKeyUnknownCLIError(opts.Config.GetTarget(), keyType, fp),
			"host key not trusted; connection aborted",
		); err != nil {
			return nil, nil, err
		}
		retryOpts := opts
		retryOpts.TrustHostKey = true
		retryOpts.ExpectedHostKeyFingerprint = fp
		host, cleanup, err = mgr.StartBridge(ctx, retryOpts, forceBridge)
		if err != nil {
			if sshworker.ErrorCodeOf(err) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				return nil, nil, hostKeyChangedCLIError(opts.Config.GetTarget(), cmp.Or(host.GetStatus().GetHostKeyKnownHostsEntry(), sshErrorKnownHostsEntry(err)), host.GetStatus().GetHostKeyType(), host.GetStatus().GetHostKeyFingerprint())
			}
			return nil, nil, err
		}
		return host, cleanup, nil
	}
	return nil, nil, err
}

func runSshDisconnect(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	stopWorker := boolFlag(inv, "stop-worker")
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if stopWorker {
		ctx, cancel = context.WithTimeout(s.ctx, sshStopWorkerTimeout)
	} else {
		ctx, cancel = rpcDeadline(s.ctx)
	}
	defer cancel()

	hosts, hubEnabled, err := listSshHostsForPeer(ctx, c)
	if err != nil {
		return nil, err
	}
	host, err := resolveSavedSshHost(hosts, ref)
	if err != nil {
		return nil, err
	}
	if hubEnabled {
		resp, err := c.SshHostServiceLong().DisconnectSshHost(ctx, &leapmuxv1.DisconnectSshHostRequest{
			Id:               host.GetId(),
			StopRemoteWorker: stopWorker,
		})
		if err != nil {
			return nil, err
		}
		return sshHostRowOf(resp.GetHost()), nil
	}

	if !stopWorker {
		return nil, cli.Usagef("this Hub has SSH disabled; there is no persistent Hub-managed SSH bridge to disconnect for %q", host.GetConfig().GetTarget()).
			WithHint(`stop the foreground "leapmux ssh bridge" process directly, or pass --stop-worker to stop the remote Worker daemon`)
	}
	mgr, err := control.NewLocalSshManager(c, nil)
	if err != nil {
		return nil, err
	}
	if err := mgr.StopRemoteWorker(ctx, host); err != nil {
		return nil, err
	}
	host.Status = &leapmuxv1.SshHostStatus{
		State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
	}
	return sshHostRowOf(host), nil
}

func runSshReconnect(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	timeout, err := sshDurationFlag(inv, "timeout", defaultSshConnectTimeout)
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	hosts, hubEnabled, err := listSshHostsForPeer(ctx, c)
	if err != nil {
		return nil, err
	}
	host, err := resolveSavedSshHost(hosts, ref)
	if err != nil {
		return nil, err
	}
	trustFlag := boolFlag(inv, "trust-host-key")
	noWait := boolFlag(inv, "no-wait")

	if hubEnabled {
		// Force a fresh bridge when already connected/connecting/reconnecting so
		// `leapmux ssh reconnect` never acts as a silent no-op.
		state := host.GetStatus().GetState()
		if state == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED ||
			state == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING ||
			state == leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING {
			if _, dErr := c.SshHostServiceLong().DisconnectSshHost(ctx, &leapmuxv1.DisconnectSshHostRequest{
				Id:               host.GetId(),
				StopRemoteWorker: false,
			}); dErr != nil {
				return nil, dErr
			}
		}
		var (
			initTrust bool
			initFP    string
		)
		if trustFlag && noWait {
			var pErr error
			initTrust, initFP, pErr = preTrustHubHostKey(ctx, c, host.GetConfig())
			if pErr != nil {
				return nil, pErr
			}
		}
		resp, err := c.SshHostServiceLong().ConnectSshHost(ctx, &leapmuxv1.ConnectSshHostRequest{
			Id:                         host.GetId(),
			TrustHostKey:               initTrust,
			ExpectedHostKeyFingerprint: initFP,
			WaitOnline:                 !noWait,
		})
		if err != nil {
			return nil, err
		}
		updated, err := handleHubConnectResult(
			ctx, inv, c, resp.GetHost(),
			host.GetConfig().GetDisplayName(), host.GetConfig().GetTarget(),
			trustFlag, !noWait, "host key not trusted; reconnection aborted",
		)
		if err != nil {
			return nil, err
		}
		return sshHostRowOf(updated), nil
	}

	mgr, err := control.NewLocalSshManager(c, nil)
	if err != nil {
		return nil, err
	}
	cfg := host.GetConfig()
	if cfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE {
		return nil, cli.Usagef("persistent SSH bridge mode on a Hub with SSH disabled must stay running in the foreground").
			WithHint(`run "leapmux ssh bridge %s"`, cfg.GetTarget())
	}
	reconnected, cleanup, err := connectLocalSshWithPrompt(ctx, inv, mgr, control.LocalConnectOptions{
		Config:       cfg,
		TrustHostKey: trustFlag,
		WaitOnline:   !noWait,
		ForceDirect:  cfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	}, false)
	if cleanup != nil {
		_ = cleanup()
	}
	if err != nil {
		return nil, err
	}
	return sshHostRowOf(reconnected), nil
}

func runSshRemove(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	deregister := !boolFlag(inv, "keep-worker")
	stopRemote := boolFlag(inv, "stop-worker")
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if stopRemote {
		ctx, cancel = context.WithTimeout(s.ctx, sshStopWorkerTimeout)
	} else {
		ctx, cancel = rpcDeadline(s.ctx)
	}
	defer cancel()

	hosts, hubEnabled, err := listSshHostsForPeer(ctx, c)
	if err != nil {
		return nil, err
	}
	host, err := resolveSavedSshHost(hosts, ref)
	if err != nil {
		return nil, err
	}

	if hubEnabled {
		if _, err := c.SshHostServiceLong().DeleteSshHost(ctx, &leapmuxv1.DeleteSshHostRequest{
			Id:               host.GetId(),
			DeregisterWorker: deregister,
			StopRemoteWorker: stopRemote,
		}); err != nil {
			return nil, err
		}
	} else {
		mgr, err := control.NewLocalSshManager(c, nil)
		if err != nil {
			return nil, err
		}
		if err := mgr.Remove(ctx, host, deregister, stopRemote); err != nil {
			return nil, err
		}
	}
	return sshRemoveResult{
		ID:               host.GetId(),
		Removed:          true,
		DeregisterWorker: deregister,
		StopRemoteWorker: stopRemote,
	}, nil
}

func runSshTest(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target")
	if err != nil {
		return nil, err
	}
	timeout, err := sshDurationFlag(inv, "timeout", defaultSshTestTimeout)
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	hosts, hubEnabled, err := listSshHostsForPeer(ctx, c)
	if err != nil {
		return nil, err
	}
	var baseCfg *leapmuxv1.SshHostConfig
	if saved, _ := control.ResolveSshHostInSlice(hosts, target); saved != nil {
		baseCfg = saved.GetConfig()
	}
	cfg, err := buildSshConfigFromFlags(inv, target, baseCfg)
	if err != nil {
		return nil, err
	}
	trustFlag := boolFlag(inv, "trust-host-key")

	runTestOnce := func(trust bool, expectedFP string) (*leapmuxv1.SshTestResult, error) {
		if hubEnabled {
			resp, rErr := c.SshHostServiceLong().TestSshHost(ctx, &leapmuxv1.TestSshHostRequest{
				Config:                     cfg,
				TrustHostKey:               trust,
				ExpectedHostKeyFingerprint: expectedFP,
			})
			if rErr != nil {
				return nil, rErr
			}
			return resp.GetResult(), nil
		}
		mgr, mErr := control.NewLocalSshManager(c, nil)
		if mErr != nil {
			return nil, mErr
		}
		return mgr.Test(ctx, cfg, trust, expectedFP)
	}

	res, err := runTestOnce(false, "")
	if err != nil {
		return nil, err
	}
	if !res.GetReachable() && res.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN && trustFlag && res.GetHostKeyFingerprint() != "" {
		res, err = runTestOnce(true, res.GetHostKeyFingerprint())
		if err != nil {
			return nil, err
		}
	}
	return sshTestRowOf(cfg.GetTarget(), res), nil
}

func runSshConfigList(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	var (
		resp       *leapmuxv1.DiscoverSshConfigHostsResponse
		savedLocal []*leapmuxv1.SshHost
	)
	s, c, err := openDirectHubSession(inv)
	if err == nil {
		defer s.Close()
		ctx, cancel := rpcDeadline(s.ctx)
		defer cancel()
		if enabled, eErr := control.HubSshEnabled(ctx, c); eErr == nil && enabled {
			hubResp, dErr := c.SshHostService().DiscoverSshConfigHosts(ctx, &leapmuxv1.DiscoverSshConfigHostsRequest{})
			if dErr != nil {
				return nil, dErr
			}
			resp = hubResp
		} else if eErr == nil {
			if mgr, mErr := control.NewLocalSshManager(c, nil); mErr == nil {
				if localHosts, lErr := mgr.ListSaved(ctx); lErr == nil {
					savedLocal = localHosts
				}
			}
		}
	}
	if resp == nil {
		ctx, cancel := rpcDeadline(inv.Context)
		defer cancel()
		localResp, dErr := sshworker.DiscoverSSHConfigHosts(ctx, "")
		if dErr != nil {
			return nil, dErr
		}
		if len(savedLocal) > 0 {
			savedRefs := make([]sshworker.SavedHostRef, len(savedLocal))
			for i, h := range savedLocal {
				savedRefs[i] = sshworker.SavedHostRef{ID: h.GetId(), Config: h.GetConfig()}
			}
			sshworker.AnnotateDiscoveredHosts(localResp.GetHosts(), savedRefs)
		}
		resp = localResp
	}

	rows := make([]sshConfigHostRow, 0, len(resp.GetHosts()))
	for _, h := range resp.GetHosts() {
		rows = append(rows, sshConfigHostRow{
			Alias:        h.GetAlias(),
			Hostname:     h.GetHostname(),
			User:         h.GetUser(),
			Port:         h.GetPort(),
			ProxyJump:    h.GetProxyJump(),
			IdentityFile: h.GetIdentityFile(),
			AlreadySaved: h.GetAlreadySaved(),
			SavedHostID:  h.GetSavedHostId(),
		})
	}
	return sshConfigHostListResult{
		SSHAvailable: resp.GetSshAvailable(),
		SSHVersion:   resp.GetSshVersion(),
		Hosts:        rows,
	}, nil
}

func sshHostKeyFailureCLIError(res *leapmuxv1.SshHostKeyResult, fallback string) error {
	msg := res.GetErrorMessage()
	if msg == "" {
		msg = fallback
	}
	code := cli.CodeInternal
	switch res.GetErrorCode() {
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT:
		code = cli.CodeTimeout
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_SSH_UNAVAILABLE,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED:
		code = cli.CodeUnavailable
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED:
		code = cli.CodePermissionDenied
	default:
	}
	return cli.Newf(code, "%s", msg)
}

func runSshTrust(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target-or-host")
	if err != nil {
		return nil, err
	}
	yesFlag := boolFlag(inv, "yes")

	// Try to connect to Hub to resolve saved hosts and check whether this
	// caller manages SSH hosts through the Hub.
	var (
		c          *control.HubClient
		hubEnabled bool
		baseCfg    *leapmuxv1.SshHostConfig
	)
	if s, hc, sErr := openDirectHubSession(inv); sErr == nil {
		defer s.Close()
		c = hc
		checkCtx, cancel := rpcDeadline(s.ctx)
		hosts, enabled, lErr := listSshHostsForPeer(checkCtx, hc)
		cancel()
		if lErr == nil {
			hubEnabled = enabled
			if saved, _ := control.ResolveSshHostInSlice(hosts, target); saved != nil {
				baseCfg = saved.GetConfig()
			}
		}
	}

	cfg, err := buildSshConfigFromFlags(inv, target, baseCfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(inv.Context, defaultSshTestTimeout)
	defer cancel()

	if hubEnabled && c != nil {
		// Hub-side trust: inspect host key without running remote shell commands.
		resp, err := c.SshHostServiceLong().TrustSshHostKey(ctx, &leapmuxv1.TrustSshHostKeyRequest{
			Config: cfg,
			Trust:  false,
		})
		if err != nil {
			return nil, err
		}
		res := resp.GetResult()
		switch res.GetState() {
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
			return nil, hostKeyChangedCLIError(cfg.GetTarget(), res.GetHostKeyKnownHostsEntry(), res.GetHostKeyType(), res.GetHostKeyFingerprint())
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
			return sshTrustResult{
				Target:         cfg.GetTarget(),
				Host:           cfg.GetTarget(),
				KeyType:        res.GetHostKeyType(),
				Fingerprint:    res.GetHostKeyFingerprint(),
				Trusted:        true,
				AlreadyTrusted: true,
			}, nil
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN:
			fp := res.GetHostKeyFingerprint()
			keyType := res.GetHostKeyType()
			if fp == "" {
				return nil, cli.Newf(cli.CodeInternal, "failed to retrieve host key fingerprint for %q", cfg.GetTarget())
			}
			if err := confirmTrustUnknownHostKey(
				inv, cfg.GetTarget(), cfg.GetTarget(), keyType, fp, yesFlag,
				cli.Usagef("refusing to trust unknown host key non-interactively (key %s %s)", keyType, fp).
					WithHint("re-run interactively or pass --yes after verifying the fingerprint"),
				"host key not trusted",
			); err != nil {
				return nil, err
			}
			trustResp, tErr := c.SshHostServiceLong().TrustSshHostKey(ctx, &leapmuxv1.TrustSshHostKeyRequest{
				Config:                     cfg,
				Trust:                      true,
				ExpectedHostKeyFingerprint: fp,
			})
			if tErr != nil {
				return nil, tErr
			}
			trustRes := trustResp.GetResult()
			switch trustRes.GetState() {
			case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
				return nil, hostKeyChangedCLIError(cfg.GetTarget(), trustRes.GetHostKeyKnownHostsEntry(), trustRes.GetHostKeyType(), trustRes.GetHostKeyFingerprint())
			case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
				return sshTrustResult{
					Target:         cfg.GetTarget(),
					Host:           cfg.GetTarget(),
					KeyType:        cmp.Or(trustRes.GetHostKeyType(), keyType),
					Fingerprint:    cmp.Or(trustRes.GetHostKeyFingerprint(), fp),
					Trusted:        true,
					AlreadyTrusted: !trustRes.GetNewlyTrusted(),
				}, nil
			case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
				leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
				return nil, sshHostKeyFailureCLIError(trustRes, fmt.Sprintf("failed to trust host key for %q", cfg.GetTarget()))
			default:
				return nil, sshHostKeyFailureCLIError(trustRes, fmt.Sprintf("failed to trust host key for %q", cfg.GetTarget()))
			}
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
			return nil, sshHostKeyFailureCLIError(res, fmt.Sprintf("failed to verify host key for %q", cfg.GetTarget()))
		default:
			return nil, sshHostKeyFailureCLIError(res, fmt.Sprintf("failed to verify host key for %q", cfg.GetTarget()))
		}
	}

	// Local OpenSSH host-key check & trust.
	runner := &sshworker.Runner{}
	state, err := sshworker.CheckHostKey(ctx, runner, cfg)
	switch state {
	case sshworker.HostKeyChanged:
		probe, _ := sshworker.ProbeHostKey(ctx, runner, cfg)
		entry := cmp.Or(sshErrorKnownHostsEntry(err), sshworker.ResolveKnownHostsEntry(ctx, runner, cfg))
		return nil, hostKeyChangedCLIError(cfg.GetTarget(), entry, probe.KeyType, probe.Fingerprint)
	case sshworker.HostKeyTrusted:
		probe, _ := sshworker.ProbeHostKey(ctx, runner, cfg)
		return sshTrustResult{
			Target:         cfg.GetTarget(),
			Host:           cfg.GetTarget(),
			KeyType:        probe.KeyType,
			Fingerprint:    probe.Fingerprint,
			Trusted:        true,
			AlreadyTrusted: true,
		}, nil
	case sshworker.HostKeyUnknown:
		probe, pErr := sshworker.ProbeHostKey(ctx, runner, cfg)
		if pErr != nil {
			return nil, pErr
		}
		if err := confirmTrustUnknownHostKey(
			inv, cfg.GetTarget(), cfg.GetTarget(), probe.KeyType, probe.Fingerprint, yesFlag,
			cli.Usagef("refusing to trust unknown host key non-interactively (key %s %s)", probe.KeyType, probe.Fingerprint).
				WithHint("re-run interactively or pass --yes after verifying the fingerprint"),
			"host key not trusted",
		); err != nil {
			return nil, err
		}
		if tErr := sshworker.TrustHostKey(ctx, runner, cfg, probe.Fingerprint); tErr != nil {
			if sshworker.ErrorCodeOf(tErr) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				entry := cmp.Or(sshErrorKnownHostsEntry(tErr), sshworker.ResolveKnownHostsEntry(ctx, runner, cfg))
				return nil, hostKeyChangedCLIError(cfg.GetTarget(), entry, probe.KeyType, probe.Fingerprint)
			}
			return nil, tErr
		}
		return sshTrustResult{
			Target:      cfg.GetTarget(),
			Host:        cfg.GetTarget(),
			KeyType:     probe.KeyType,
			Fingerprint: probe.Fingerprint,
			Trusted:     true,
		}, nil
	default:
		if err != nil {
			if sshworker.ErrorCodeOf(err) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				probe, _ := sshworker.ProbeHostKey(ctx, runner, cfg)
				entry := cmp.Or(sshErrorKnownHostsEntry(err), sshworker.ResolveKnownHostsEntry(ctx, runner, cfg))
				return nil, hostKeyChangedCLIError(cfg.GetTarget(), entry, probe.KeyType, probe.Fingerprint)
			}
			return nil, err
		}
		return nil, cli.Newf(cli.CodeInternal, "unexpected SSH host key state for %q", cfg.GetTarget())
	}
}

func runSshBridge(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target")
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	mgr, err := control.NewLocalSshManager(c, nil)
	if err != nil {
		return nil, err
	}
	mgr.OnStatusChange = func(st *leapmuxv1.SshHostStatus) {
		if inv.Printer != nil && inv.Printer.Format == cli.FormatText && st != nil && st.GetStageDetail() != "" {
			_ = inv.Printer.Notice("ssh bridge: %s", st.GetStageDetail())
		}
	}

	var baseCfg *leapmuxv1.SshHostConfig
	if existing, lErr := mgr.ListSaved(s.ctx); lErr == nil {
		if saved, _ := control.ResolveSshHostInSlice(existing, target); saved != nil {
			baseCfg = saved.GetConfig()
		}
	}
	cfg, err := buildSshConfigFromFlags(inv, target, baseCfg)
	if err != nil {
		return nil, err
	}
	cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE

	connectCtx, connectCancel := context.WithTimeout(s.ctx, defaultSshConnectTimeout)
	host, cleanup, err := connectLocalSshWithPrompt(connectCtx, inv, mgr, control.LocalConnectOptions{
		Config:             cfg,
		OverrideBinaryPath: stringFlag(inv, "worker-binary"),
		TrustHostKey:       boolFlag(inv, "trust-host-key"),
		WaitOnline:         true,
	}, true)
	connectCancel()
	if err != nil {
		return nil, err
	}
	defer func() {
		if cleanup != nil {
			_ = cleanup()
		}
	}()

	if inv.Printer != nil {
		_ = inv.Printer.Notice("bridging SSH host %s as Worker %s; press Ctrl-C to stop", cfg.GetTarget(), host.GetWorkerId())
	}
	<-s.ctx.Done()
	return sshBridgeResult{
		ID:       host.GetId(),
		Target:   cfg.GetTarget(),
		WorkerID: host.GetWorkerId(),
		Stopped:  true,
	}, nil
}

// Shell completions --------------------------------------------------------

func completeSshFlag(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSshTargets(cmd, toComplete, true)
}

func completeSshHostArg(cmd *cobra.Command, _ cli.ArgSpec, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSshTargets(cmd, toComplete, false)
}

func completeSshTargetArg(cmd *cobra.Command, _ cli.ArgSpec, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSshTargets(cmd, toComplete, true)
}

func completeSshTargets(cmd *cobra.Command, toComplete string, includeConfigHosts bool) ([]string, cobra.ShellCompDirective) {
	ctx, cancel := completionContext(cmd)
	defer cancel()

	seen := map[string]struct{}{}
	var out []string
	add := func(value, desc string) {
		clean := cli.SanitizeSingleLine(value)
		if clean == "" {
			return
		}
		if _, dup := seen[clean]; dup {
			return
		}
		if !strings.HasPrefix(strings.ToLower(clean), strings.ToLower(toComplete)) {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, formatCompletionCandidate(clean, desc))
	}

	if c, err := controlClientForCompletion(cmd); err == nil {
		if hosts, _, err := listSshHostsForPeer(ctx, c); err == nil {
			for _, h := range hosts {
				name := h.GetConfig().GetDisplayName()
				target := h.GetConfig().GetTarget()
				if name != "" {
					add(name, target+" ("+sshStateLabel(h.GetStatus().GetState())+")")
				}
				add(target, sshStateLabel(h.GetStatus().GetState()))
			}
		}
	}

	if includeConfigHosts && !inTabEnv() {
		for _, alias := range sshworker.DiscoverSSHConfigAliases("", toComplete) {
			add(alias, "~/.ssh/config")
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}
