package cmd

import (
	"strings"
	"time"

	"github.com/coder/quartz"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

const (
	defaultSshConnectTimeout      = 3 * time.Minute
	defaultSshTestTimeout         = 90 * time.Second
	sshStopWorkerTimeout          = 60 * time.Second
	sshGatewayProbeLimit          = 8
	sshGatewayProbeTimeout        = contracts.SessionVerifyTimeout
	sshCompletionMaxProbedWorkers = 4
	sshCompletionProbeTimeout     = 500 * time.Millisecond
	sshRegKeyDefaultTTL           = 5 * time.Minute
	sshRegKeyKeepaliveInterval    = 30 * time.Second
	sshRegKeyRenewThreshold       = 110 * time.Second
	sshRegKeyKeepaliveTimerTag    = "ssh.reg_key_keepalive"
)

// Tests drive the registration key keepalive with a mock clock.
var sshKeyClock quartz.Clock = quartz.NewReal()

func addSshBaseFlags(fs *pflag.FlagSet) {
	fs.String("user", "", "override SSH username")
	fs.Int("port", 0, "override SSH port (1-65535)")
	fs.String("identity", "", "path to SSH private key file")
	fs.String("proxy-jump", "", "SSH ProxyJump host specification")
}

func addSshConnectFlags(fs *pflag.FlagSet, workerBinaryUsage, forwardAgentUsage string) {
	addSshBaseFlags(fs)
	fs.String("remote-dir", "", "remote directory for Worker state and cached binaries")
	binarySources := enumTokens(leapmuxv1.SshBinarySource(0))
	fs.String("binary-source", "auto", "binary provisioning source: "+strings.Join(binarySources, ", "))
	cli.SetEnum(fs, "binary-source", binarySources...)
	fs.String("worker-binary", "", workerBinaryUsage)
	fs.Bool("forward-agent", false, forwardAgentUsage)
	fs.StringArray("ssh-option", nil, "additional safe OpenSSH -o Key=Value option; repeat for multiple")
	fs.Bool("trust-host-key", false, "trust an unknown host key on first contact (never bypasses a changed host key)")
	for _, name := range []string{"user", "port", "identity", "proxy-jump", "forward-agent", "ssh-option", "trust-host-key"} {
		cli.SetFlagGroup(fs, name, "Connection")
	}
	for _, name := range []string{"remote-dir", "binary-source", "worker-binary"} {
		cli.SetFlagGroup(fs, name, "Provisioning")
	}
}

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
		Short:   "Connect an SSH host as a LeapMux Worker, and start the Worker there when none runs",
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
			addSshConnectFlags(
				fs,
				"local Worker binary to upload (CLI local fallback / ssh bridge only; rejected when routing through a gateway Worker)",
				"forward local SSH agent (-o ForwardAgent=yes; remote agents inherit local SSH keys)",
			)
			transportModes := enumTokens(leapmuxv1.SshTransportMode(0))
			fs.String("transport", "auto", "connection transport: "+strings.Join(transportModes, ", "))
			cli.SetEnum(fs, "transport", transportModes...)
			fs.Bool("auto-connect", false, "automatically reconnect this SSH host when LeapMux starts")
			fs.Bool("no-wait", false, "start connecting asynchronously without waiting for the Worker to come online")
			fs.Duration("timeout", defaultSshConnectTimeout, "maximum time to wait for the SSH connection and the start of the Worker")
			cli.SetFlagGroup(fs, "name", "Connection")
			cli.SetFlagGroup(fs, "transport", "Provisioning")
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

	updateCmd := cli.NewLeaf(cli.Leaf{
		Use:     "update <host>",
		Short:   "Update the remote LeapMux binary and restart the detached SSH Worker",
		Mutates: true,
		Args: map[string]string{
			"host": "SSH host ID, unique ID prefix, display name, or target",
		},
		Examples: []cli.Example{
			{Command: "leapmux ssh update gpu-box"},
			{Comment: "Restart the remote Worker without re-downloading or re-uploading its binary.", Command: "leapmux ssh update gpu-box --restart-only"},
			{Comment: "Upload a cross-compiled Linux binary directly in zero-gateway mode.", Command: "leapmux ssh update gpu-box --worker-binary ./leapmux-linux-amd64"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("restart-only", false, "restart the remote Worker daemon without refreshing its binary")
			fs.String("worker-binary", "", "local Worker binary to upload (CLI local fallback only; rejected when routing through a gateway Worker)")
			fs.Bool("trust-host-key", false, "trust an unknown host key on first contact (never bypasses a changed host key)")
			fs.Bool("no-wait", false, "start updating asynchronously without waiting for the Worker to come online")
			fs.Duration("timeout", defaultSshConnectTimeout, "maximum time to wait for binary refresh and Worker restart")
		},
		Complete: completeSshHostArg,
		Run:      runSshUpdate,
	})

	removeCmd := cli.NewLeaf(cli.Leaf{
		Use:         "remove <host>",
		Aliases:     []string{"rm"},
		Short:       "Remove a saved SSH host and deregister its linked Worker by default",
		Mutates:     true,
		Destructive: true,
		Long: `Remove a saved SSH host, and deregister its Worker. The removed Worker still knows
the key of your workspace titles, so the command then creates a new key when you
have another Worker, as "leapmux worker deregister" does.`,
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
			addSshBaseFlags(fs)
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
			addSshBaseFlags(fs)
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
			addSshConnectFlags(
				fs,
				"local Worker binary to upload (overrides same-arch auto-upload)",
				"forward local SSH agent (-o ForwardAgent=yes)",
			)
		},
		Complete: completeSshTargetArg,
		Run:      runSshBridge,
	})
	cli.DisallowInheritedFlags(bridgeCmd, viaWorkerFlag)

	grp := withSshPolicy(cli.Group("ssh", "Connect and manage machines over SSH, without a LeapMux installation on them",
		listCmd,
		getCmd,
		connectCmd,
		disconnectCmd,
		reconnectCmd,
		updateCmd,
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
