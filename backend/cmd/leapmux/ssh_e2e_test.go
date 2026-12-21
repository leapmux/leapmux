package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/tunnel"
	"google.golang.org/protobuf/proto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/solo"
	"github.com/leapmux/leapmux/sshworker/sshtest"
)

const stubClaudeAgentScript = `#!/bin/sh
if [ "$1" = "--version" ] || [ "$1" = "-v" ]; then
  echo "2.1.0 (Claude Code)"
  exit 0
fi
sid="ssh-e2e-session-1"
prev=""
for arg in "$@"; do
  if [ "$prev" = "--session-id" ]; then
    sid="$arg"
  fi
  prev="$arg"
done
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      req_id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"mode":"default"}}}\n' "$req_id"
      ;;
    *'"type":"user"'*"NEVER_REPLY"*)
      # Start the session, then leave this turn open, so a wait for its reply ends by its timeout.
      printf '{"type":"system","subtype":"init","session_id":"%s"}\n' "$sid"
      sleep 20
      ;;
    *'"type":"user"'*)
      uuid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"%s"}\n' "$sid"
      printf '{"type":"user","uuid":"%s","session_id":"%s","message":{"role":"user","content":"echo"}}\n' "$uuid" "$sid"
      printf '{"type":"assistant","session_id":"%s","message":{"id":"msg_1","role":"assistant","content":[{"type":"text","text":"SSH_AGENT_E2E_REPLY_OK"}]}}\n' "$sid"
      printf '{"type":"result","subtype":"success","session_id":"%s","is_error":false,"result":"SSH_AGENT_E2E_REPLY_OK"}\n' "$sid"
      ;;
  esac
done
`

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func runCLIJSON(t *testing.T, args []string, extraEnv ...string) map[string]any {
	t.Helper()
	fullArgs := append(append([]string(nil), args...), "--json")
	code, stdout, stderr := runMain(t, fullArgs, extraEnv...)
	require.Equal(t, 0, code, "command %v failed (exit=%d)\nstdout:\n%s\nstderr:\n%s", fullArgs, code, stdout, stderr)
	var env struct {
		Data  map[string]any `json:"data"`
		Error map[string]any `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &env), "invalid JSON from %v:\n%s", fullArgs, stdout)
	require.Nil(t, env.Error, "expected no error from %v:\n%s", fullArgs, stdout)
	require.NotNil(t, env.Data, "expected non-nil data from %v:\n%s", fullArgs, stdout)
	return env.Data
}

func startTCPEchoServer(t *testing.T) (addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func reserveFreeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

func TestSshE2E_ZeroInstallBootstrapAllFeaturesAndStandaloneEphemeral(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping SSH bootstrap E2E test in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH POSIX shell bootstrap E2E runs on Unix hosts")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh binary not found in PATH")
	}

	// A short temp root keeps the Unix socket paths well within sun_path limits.
	root := testutil.ShortTempDir(t, "lmx-sshe2e-")

	remoteHome := filepath.Join(root, "rhome")
	require.NoError(t, os.MkdirAll(remoteHome, 0o700))

	// Put a stub `claude` coding agent on the remote SSH PATH via testutil.WriteExecutable.
	fakeBinDir := filepath.Join(root, "fakebin")
	require.NoError(t, os.MkdirAll(fakeBinDir, 0o755))
	testutil.WriteExecutable(t, filepath.Join(fakeBinDir, "claude"), stubClaudeAgentScript)

	// Seed a remote file and a remote git repository inside remoteHome.
	remoteSampleFile := filepath.Join(remoteHome, "hello.txt")
	require.NoError(t, os.WriteFile(remoteSampleFile, []byte("hello from remote ssh worker\n"), 0o644))

	remoteGitRepo := testutil.NewGitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(remoteGitRepo, "dirty.txt"), []byte("untracked\n"), 0o644))

	// Start in-process OpenSSH-compatible test server.
	// Export LEAPMUX_TEST_RUN_MAIN=1 so the uploaded test binary executes main().
	remotePATH := fakeBinDir + string(os.PathListSeparator) + os.Getenv("PATH")
	sshSrv, err := sshtest.New(sshtest.Options{
		RemoteHome: remoteHome,
		ExtraEnv: map[string]string{
			runMainEnv: "1",
			"PATH":     remotePATH,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sshSrv.Close() })

	sshCfgDir := filepath.Join(root, "sshcfg")
	const alias = "e2e-devbox"
	sshConfigPath, _, knownHostsPath, err := sshSrv.WriteSSHConfig(sshCfgDir, alias)
	require.NoError(t, err)

	// Point the bundled local Worker's SSH Supervisor at the disposable
	// ssh_config/known_hosts and our compiled test binary for zero-install upload.
	t.Setenv("LEAPMUX_SSH_CONFIG", sshConfigPath)
	t.Setenv("LEAPMUX_SSH_KNOWN_HOSTS", knownHostsPath)
	t.Setenv("LEAPMUX_SSH_WORKER_BINARY", os.Args[0])

	// Start a real in-process Solo instance (zero TCP Hub + bundled SSH-capable local Worker).
	// Isolate SetupAccount into root so startup refresh never touches the host user's account.
	soloDir := filepath.Join(root, "solo")
	soloHome := filepath.Join(root, "solo-home")
	require.NoError(t, os.MkdirAll(soloHome, 0o700))
	inst, err := solo.Start(t.Context(), solo.Config{
		ConfigFile: filepath.Join(soloDir, "solo.yaml"),
		Args:       []string{"--data-dir", soloDir},
		NoTCP:      true,
		ControlCLI: os.Args[0],
		SetupAccount: func(context.Context) (devtools.Account, error) {
			return devtoolstest.WithDefaultDataRoot(devtools.Account{
				ID:             "ssh-e2e-solo",
				Name:           "ssh-e2e-solo",
				Home:           soloHome,
				InstallationID: "ssh-e2e-solo",
				LocalData:      filepath.Join(soloHome, "localdata"),
				RoamingData:    filepath.Join(soloHome, "roaming"),
				Documents:      filepath.Join(soloHome, "Documents"),
			}), nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		if stopErr := inst.Stop(); stopErr != nil {
			t.Errorf("solo.Instance.Stop returned error: %v", stopErr)
		}
	})

	listenURL := inst.LocalListenURL()
	require.NotEmpty(t, listenURL)

	// Create one default workspace on the persistent Solo Hub and wait for the
	// bundled local gateway Worker to come online.
	hc, err := control.NewClientOrAnonymous(listenURL)
	require.NoError(t, err)
	wsResp, err := hc.WorkspaceService().CreateWorkspace(t.Context(), &leapmuxv1.CreateWorkspaceRequest{Title: "E2E SSH Workspace"})
	require.NoError(t, err)
	require.NotEmpty(t, wsResp.GetWorkspaceId())

	var localGatewayWorkerID string
	require.Eventually(t, func() bool {
		resp, lErr := hc.WorkerManagementService().ListWorkers(t.Context(), &leapmuxv1.ListWorkersRequest{})
		if lErr != nil {
			return false
		}
		for _, w := range resp.GetWorkers() {
			if w.GetOnline() {
				localGatewayWorkerID = w.GetId()
				return true
			}
		}
		return false
	}, 20*time.Second, 100*time.Millisecond, "bundled local gateway Worker did not come online")

	cliConfigDir := filepath.Join(root, "cli-cfg")
	require.NoError(t, os.MkdirAll(cliConfigDir, 0o700))

	baseEnv := []string{
		"LEAPMUX_CONTROL_CONFIG_DIR=" + cliConfigDir,
		"LEAPMUX_HUB=" + listenURL,
		"LEAPMUX_SSH_CONFIG=" + sshConfigPath,
		"LEAPMUX_SSH_KNOWN_HOSTS=" + knownHostsPath,
		"LEAPMUX_SSH_WORKER_BINARY=" + os.Args[0],
		"LEAPMUX_CONTROL_NO_PROMPT=1",
		"LEAPMUX_CONTROL_SOCK=",
		"LEAPMUX_CONTROL_TOKEN=",
		"LEAPMUX_CONTROL_WORKER_ID=",
		"LEAPMUX_CONTROL_TAB_ID=",
		"LEAPMUX_SSH=",
	}

	// 1. Discover alias from LEAPMUX_SSH_CONFIG via bundled local gateway Worker.
	cfgData := runCLIJSON(t, []string{"ssh", "config", "list"}, baseEnv...)
	cfgHosts := cfgData["hosts"].([]any)
	require.Len(t, cfgHosts, 1)
	assert.Equal(t, alias, cfgHosts[0].(map[string]any)["alias"])

	// 2. Test fails with HOST_KEY_UNKNOWN on first contact, then trust pins it.
	testData := runCLIJSON(t, []string{"ssh", "test", alias}, baseEnv...)
	assert.Equal(t, false, testData["reachable"])
	assert.Equal(t, "host_key_unknown", testData["error_code"])
	assert.Equal(t, sshSrv.HostKeyFingerprint(), testData["host_key_fingerprint"])

	trustData := runCLIJSON(t, []string{"ssh", "trust", alias, "--yes"}, baseEnv...)
	assert.Equal(t, true, trustData["trusted"])
	assert.Equal(t, sshSrv.HostKeyFingerprint(), trustData["fingerprint"])

	// 3. Connect: zero-install upload + _ssh-bridge + detached remote Worker registration.
	connData := runCLIJSON(t, []string{"ssh", "connect", alias}, baseEnv...)
	assert.Equal(t, "connected", connData["state"])
	assert.Equal(t, localGatewayWorkerID, connData["gateway_worker_id"])
	workerID, _ := connData["worker_id"].(string)
	require.NotEmpty(t, workerID)
	assert.NotEqual(t, localGatewayWorkerID, workerID)
	removedRemoteWorker := false
	t.Cleanup(func() {
		if removedRemoteWorker {
			return
		}
		_, _, _ = runMain(t, []string{"ssh", "remove", alias, "--stop-worker", "--json"}, baseEnv...)
	})

	// Confirm worker list reports both bundled local Worker and SSH Worker with joined ssh_target.
	wkListData := runCLIJSON(t, []string{"worker", "list"}, baseEnv...)
	wkRows := wkListData["workers"].([]any)
	require.Len(t, wkRows, 2)
	var foundSshRow map[string]any
	for _, raw := range wkRows {
		row := raw.(map[string]any)
		if row["id"] == workerID {
			foundSshRow = row
		}
	}
	require.NotNil(t, foundSshRow, "expected remote SSH Worker %s in worker list", workerID)
	assert.Equal(t, alias, foundSshRow["ssh_target"])

	// 4. Exercise CLI commands through global --ssh and --worker ssh:<alias>.
	infoData := runCLIJSON(t, []string{"worker", "info", "--ssh", alias}, baseEnv...)
	assert.Equal(t, workerID, infoData["id"])
	assert.Equal(t, remoteHome, infoData["home_dir"])

	fileData := runCLIJSON(t, []string{"file", "read", remoteSampleFile, "--worker", "ssh:" + alias}, baseEnv...)
	assert.Equal(t, "hello from remote ssh worker\n", fileData["content"])

	gitData := runCLIJSON(t, []string{"git", "status", "--dir", remoteGitRepo, "--ssh", alias}, baseEnv...)
	assert.NotEmpty(t, gitData["branch"])

	// 5. Terminal open --wait --exit on remote SSH Worker.
	termWaitData := runCLIJSON(t, []string{
		"terminal", "open",
		"--ssh", alias,
		"--dir", remoteHome,
		"--command", "printf 'TERM_SSH_OK\\n'; exit",
		"--wait", "--exit",
	}, baseEnv...)
	assert.Equal(t, true, termWaitData["reached"])
	assert.Equal(t, "exited", termWaitData["status"])

	// 6. Tunnel forward through E2EE Noise_NK channel over SSH stdio mux to TCP echo server.
	echoAddr := startTCPEchoServer(t)
	fwdPort := reserveFreeLocalPort(t)
	fwdSpec := fmt.Sprintf("127.0.0.1:%d:%s", fwdPort, echoAddr)
	fwdCtx, fwdCancel := context.WithCancel(t.Context())
	fwdCmd := exec.CommandContext(fwdCtx, os.Args[0], "tunnel", "forward", fwdSpec, "--ssh", alias)
	fwdCmd.Env = append(append(os.Environ(), runMainEnv+"=1"), baseEnv...)
	var fwdStdout, fwdStderr lockedBuffer
	fwdCmd.Stdout, fwdCmd.Stderr = &fwdStdout, &fwdStderr
	require.NoError(t, fwdCmd.Start())
	t.Cleanup(func() {
		fwdCancel()
		_ = fwdCmd.Wait()
	})

	var tunnelConn net.Conn
	require.Eventually(t, func() bool {
		c, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwdPort), 200*time.Millisecond)
		if dialErr != nil {
			return false
		}
		tunnelConn = c
		return true
	}, 15*time.Second, 100*time.Millisecond, "tunnel forward did not listen on port %d", fwdPort)
	_, err = tunnelConn.Write([]byte("ping-over-ssh-e2ee\n"))
	require.NoError(t, err)
	replyBuf := make([]byte, len("ping-over-ssh-e2ee\n"))
	require.NoError(t, tunnelConn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = io.ReadFull(tunnelConn, replyBuf)
	require.NoError(t, err)
	assert.Equal(t, "ping-over-ssh-e2ee\n", string(replyBuf))
	_ = tunnelConn.Close()
	fwdCancel()
	_ = fwdCmd.Wait()

	// 7. Stub Claude coding agent open --wait on remote SSH Worker.
	agentData := runCLIJSON(t, []string{
		"agent", "open",
		"--ssh", alias,
		"--provider", "claude",
		"--dir", remoteHome,
		"--wait", "hello remote agent",
	}, baseEnv...)
	assert.Contains(t, fmt.Sprint(agentData), "SSH_AGENT_E2E_REPLY_OK")

	// 8. Disconnect & reconnect tab survival: open a persistent terminal tab,
	// disconnect SSH (keeping remote Worker alive), reconnect, and verify the
	// same terminal tab is still alive.
	openedTerm := runCLIJSON(t, []string{
		"terminal", "open",
		"--ssh", alias,
		"--dir", remoteHome,
		"--title", "persistent-ssh-term",
	}, baseEnv...)
	termTabID, _ := openedTerm["id"].(string)
	require.NotEmpty(t, termTabID)

	discData := runCLIJSON(t, []string{"ssh", "disconnect", alias}, baseEnv...)
	assert.Equal(t, "disconnected", discData["state"])

	reconnData := runCLIJSON(t, []string{"ssh", "reconnect", alias}, baseEnv...)
	assert.Equal(t, "connected", reconnData["state"])
	assert.Equal(t, workerID, reconnData["worker_id"], "reconnected SSH host must preserve the same Worker ID")

	survivingTerm := runCLIJSON(t, []string{"terminal", "get", termTabID}, baseEnv...)
	assert.Equal(t, termTabID, survivingTerm["id"])
	assert.Equal(t, "persistent-ssh-term", survivingTerm["title"])

	// Record persistent Hub credentials.json bytes before standalone ephemeral runs.
	hubsDir := filepath.Join(remoteHome, ".local", "share", "leapmux", "ssh-worker", "hubs")
	var persistentStatePath string
	var persistentStateBefore []byte
	require.NoError(t, filepath.Walk(hubsDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr == nil && !info.IsDir() && filepath.Base(path) == "credentials.json" {
			persistentStatePath = path
			persistentStateBefore, _ = os.ReadFile(path)
		}
		return nil
	}))
	require.NotEmpty(t, persistentStatePath, "persistent SSH Worker must write credentials.json under hubs/")
	require.NotEmpty(t, persistentStateBefore)

	// 9. Standalone Ephemeral --ssh with NO Hub configured or running!
	// LEAPMUX_CONTROL_CONFIG_DIR isolates each command below from the files of
	// the account, so no command discovers the persistent Solo Hub above, and
	// each one starts a temporary Hub.
	ephemCfgDir := filepath.Join(root, "ephem", "cli-cfg")
	require.NoError(t, os.MkdirAll(ephemCfgDir, 0o700))
	ephemEnv := []string{
		"LEAPMUX_CONTROL_CONFIG_DIR=" + ephemCfgDir,
		"LEAPMUX_HUB=",
		"LEAPMUX_SSH_CONFIG=" + sshConfigPath,
		"LEAPMUX_SSH_KNOWN_HOSTS=" + knownHostsPath,
		"LEAPMUX_SSH_WORKER_BINARY=" + os.Args[0],
		"LEAPMUX_CONTROL_NO_PROMPT=1",
		"LEAPMUX_CONTROL_SOCK=",
		"LEAPMUX_CONTROL_TOKEN=",
		"LEAPMUX_CONTROL_WORKER_ID=",
		"LEAPMUX_CONTROL_TAB_ID=",
		"LEAPMUX_SSH=",
	}

	ephemFile := runCLIJSON(t, []string{"file", "read", remoteSampleFile, "--ssh", alias}, ephemEnv...)
	assert.Equal(t, "hello from remote ssh worker\n", ephemFile["content"])

	ephemTerm := runCLIJSON(t, []string{
		"terminal", "open",
		"--ssh", alias,
		"--command", "printf 'EPHEM_TERM_OK\\n'; exit",
		"--wait", "--exit",
	}, ephemEnv...)
	assert.Equal(t, true, ephemTerm["reached"])
	assert.Equal(t, "exited", ephemTerm["status"])

	ephemAgent := runCLIJSON(t, []string{
		"agent", "open",
		"--ssh", alias,
		"--provider", "claude",
		"--wait", "hello ephemeral agent",
	}, ephemEnv...)
	assert.Contains(t, fmt.Sprint(ephemAgent), "SSH_AGENT_E2E_REPLY_OK")

	// A standalone command closes its temporary Hub when it exits, so no later
	// command reaches its agent. Each failed wait below keeps its receipt and
	// gives no recovery command. The stub does not answer a prompt that holds
	// NEVER_REPLY, so the first wait ends by its timeout.
	//
	// --timeout limits only the wait. The SSH bootstrap of the temporary Hub
	// keeps its own limit (sshBootstrapTimeout), so a wait shorter than the
	// bootstrap still ends by its timeout. The bootstrap takes about 2 seconds
	// on an idle machine and took up to 10 seconds at a load average of 76.
	const neverReplyTimeout = "3s"
	const ephemeralHubEnded = "this command started a temporary Hub and closes it when it exits, so no later command can check or replay this launch"
	type standaloneReceipt struct {
		RequestID    string `json:"request_id"`
		Disposition  string `json:"disposition"`
		QueryCommand string `json:"query_command"`
		RetryCommand string `json:"retry_command"`
	}
	type standaloneEnvelope struct {
		Data struct {
			Receipt standaloneReceipt `json:"receipt"`
		} `json:"data"`
		Error struct {
			Code    string             `json:"code"`
			Hints   []string           `json:"hints"`
			Receipt *standaloneReceipt `json:"receipt"`
		} `json:"error"`
	}
	decode := func(t *testing.T, name, stdout string) standaloneEnvelope {
		t.Helper()
		var env standaloneEnvelope
		require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stdout)), &env), "%s: invalid JSON from the standalone command:\n%s", name, stdout)
		return env
	}

	timedOutCode, timedOutOut, timedOutErr := runMain(t, []string{
		"agent", "open",
		"--ssh", alias,
		"--provider", "claude",
		"--wait", "--timeout", neverReplyTimeout, "--json",
		"NEVER_REPLY to this prompt",
	}, ephemEnv...)
	require.Equal(t, cli.ExitWaitEnded, timedOutCode, "stdout:\n%s\nstderr:\n%s", timedOutOut, timedOutErr)
	timedOut := decode(t, "timed out", timedOutOut)
	assert.Equal(t, standaloneReceipt{RequestID: timedOut.Data.Receipt.RequestID, Disposition: "in_progress"}, timedOut.Data.Receipt,
		"a partial result keeps its request ID and disposition, and gives no command")
	assert.NotEmpty(t, timedOut.Data.Receipt.RequestID)
	assert.Contains(t, timedOutErr, "disposition: in_progress (request_id: "+timedOut.Data.Receipt.RequestID+")")
	assert.Contains(t, timedOutErr, ephemeralHubEnded)
	assert.NotContains(t, timedOutOut+timedOutErr, "leapmux agent")

	mismatchCode, mismatchOut, mismatchErr := runMain(t, []string{
		"agent", "open",
		"--ssh", alias,
		"--provider", "claude",
		"--wait", "--output-schema", `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`,
		"--schema-retries", "0", "--json",
		"hello ephemeral agent",
	}, ephemEnv...)
	require.Equal(t, cli.ExitWaitEnded, mismatchCode, "stdout:\n%s\nstderr:\n%s", mismatchOut, mismatchErr)
	mismatch := decode(t, "schema mismatch", mismatchOut)
	assert.Equal(t, "conflict", mismatch.Error.Code)
	require.NotNil(t, mismatch.Error.Receipt, "stdout:\n%s", mismatchOut)
	assert.Equal(t, "in_progress", mismatch.Error.Receipt.Disposition)
	assert.Empty(t, mismatch.Error.Receipt.QueryCommand)
	assert.Empty(t, mismatch.Error.Receipt.RetryCommand)
	assert.Contains(t, mismatch.Error.Hints, "increase --schema-retries")
	assert.Contains(t, mismatch.Error.Hints, ephemeralHubEnded)
	assert.NotContains(t, mismatchOut+mismatchErr, "leapmux agent")

	// Persistent credentials.json must be completely untouched, standalone ssh-hosts.json
	// must stay isolated from LEAPMUX_CONTROL_CONFIG_DIR, and remote ephemeral/<run-id> cleaned up.
	persistentStateAfter, err := os.ReadFile(persistentStatePath)
	require.NoError(t, err)
	assert.Equal(t, persistentStateBefore, persistentStateAfter, "ephemeral CLI run must not touch persistent credentials.json")

	_, statErr := os.Stat(filepath.Join(ephemCfgDir, "ssh-hosts.json"))
	assert.True(t, os.IsNotExist(statErr), "ephemeral CLI run must not create ssh-hosts.json under LEAPMUX_CONTROL_CONFIG_DIR (got err=%v)", statErr)

	ephemRemoteDir := filepath.Join(remoteHome, ".local", "share", "leapmux", "ssh-worker", "ephemeral")
	if entries, readErr := os.ReadDir(ephemRemoteDir); readErr == nil {
		for _, e := range entries {
			assert.False(t, strings.HasPrefix(e.Name(), "ephem-"), "ephemeral run directory %q was not cleaned up", e.Name())
		}
	}

	// Exercise Connect through the CLI's local manager against this isolated
	// Hub. The private dialer keeps the fixture off the workstation network.
	t.Run("local CLI supervisor", func(t *testing.T) {
		mgr, err := control.NewLocalSshManager(hc, control.NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json")))
		require.NoError(t, err)
		mgr.DialPipe, err = locallisten.Dialer(listenURL)
		require.NoError(t, err)
		options := control.LocalConnectOptions{Config: &leapmuxv1.SshHostConfig{Target: alias, TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE}, WaitOnline: true, OverrideBinaryPath: os.Args[0]}
		first, closeFirst, err := mgr.StartBridge(t.Context(), options, true)
		require.NoError(t, err)
		require.NoError(t, closeFirst())
		t.Cleanup(func() { assert.NoError(t, mgr.StopRemoteWorker(context.Background(), first)) })
		for _, refresh := range []bool{true, false} {
			options.RestartWorker = true
			options.RefreshBinary = refresh
			updated, finish, err := mgr.StartBridge(t.Context(), options, true)
			require.NoError(t, err)
			require.Equal(t, first.WorkerId, updated.WorkerId)
			require.NoError(t, finish())
		}
	})

	t.Run("reviewed SSH restart and pause", func(t *testing.T) {
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", cliConfigDir)
		ctx := t.Context()
		call := func(ch *tunnel.Channel, method string, in, out proto.Message) {
			t.Helper()
			payload, err := proto.Marshal(in)
			require.NoError(t, err)
			op, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			resp, err := ch.CallRPC(op, method, payload)
			require.NoError(t, err)
			require.NoError(t, channelwire.ErrorOf(resp.GetError()))
			require.NoError(t, proto.Unmarshal(resp.GetPayload(), out))
		}
		for _, action := range []leapmuxv1.WorkerLifecycleAction{
			leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_REFRESH_AND_RESTART,
			leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART,
			leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP,
		} {
			gateway, err := hc.OpenE2EEChannel(ctx, ctx, localGatewayWorkerID)
			require.NoError(t, err)
			var listing leapmuxv1.ListSshHostsResponse
			call(gateway, rpc.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{}, &listing)
			require.Len(t, listing.Hosts, 1)
			host := listing.Hosts[0]
			require.Equal(t, workerID, host.WorkerId)
			remote, err := hc.OpenE2EEChannel(ctx, ctx, workerID)
			require.NoError(t, err)
			var info leapmuxv1.GetWorkerSystemInfoResponse
			call(remote, rpc.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &info)
			require.Equal(t, leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH, info.LaunchKind)
			target := &leapmuxv1.SshWorkerLifecycleTarget{HostId: host.Id, Config: host.Config, WorkerId: workerID, AttemptId: info.AttemptId, RuntimeId: host.Status.RuntimeId, Generation: host.Status.Generation}
			apply := &leapmuxv1.ApplySshWorkerLifecycleRequest{Target: target, Action: action}
			if action == leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_REFRESH_AND_RESTART {
				for _, stage := range []string{"00000000000000010000111122223333", "00000000000000020000111122223333"} {
					var staged leapmuxv1.StageSshWorkerRefreshResponse
					call(gateway, rpc.WorkerSystemServiceStageSshWorkerRefreshProcedure, &leapmuxv1.StageSshWorkerRefreshRequest{Target: target, StageId: stage}, &staged)
					require.NotNil(t, staged.Build)
					if strings.HasPrefix(stage, "0000000000000001") {
						call(gateway, rpc.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, &leapmuxv1.DiscardSshWorkerRefreshRequest{HostId: host.Id, StageId: stage}, &leapmuxv1.DiscardSshWorkerRefreshResponse{})
						remaining, err := filepath.Glob(filepath.Join(filepath.Dir(hubsDir), ".refresh-*"))
						require.NoError(t, err)
						require.Empty(t, remaining)
					} else {
						apply.StageId = stage
						apply.RefreshBuild = staged.Build
					}
				}
			}
			var review leapmuxv1.ReviewWorkerLifecycleResponse
			call(remote, rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure, &leapmuxv1.ReviewWorkerLifecycleRequest{AttemptId: info.AttemptId, Action: action, StageId: apply.StageId}, &review)
			apply.ReviewId = review.ReviewId
			var result leapmuxv1.ApplySshWorkerLifecycleResponse
			call(gateway, rpc.WorkerSystemServiceApplySshWorkerLifecycleProcedure, apply, &result)
			remote.Close()
			gateway.Close()
			if action == leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP {
				require.Equal(t, leapmuxv1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_STOPPED, result.Outcome)
				dir := filepath.Dir(persistentStatePath)
				marker := filepath.Join(dir, "lifecycle", "ssh-paused.json")
				require.FileExists(t, marker)
				env := sshworker.BootstrapEnvelope{TransportMode: "automatic_bridge", HubKey: filepath.Base(dir), RemoteDataDir: filepath.Dir(hubsDir)}
				data, err := json.Marshal(env)
				require.NoError(t, err)
				err = sshworker.RunRemoteBridge(ctx, bytes.NewReader(append(data, '\n')), io.Discard, sshworker.RemoteBridgeOptions{})
				require.ErrorIs(t, err, sshworker.ErrWorkerPaused)
				require.FileExists(t, marker)
				require.Equal(t, workerID, runCLIJSON(t, []string{"ssh", "connect", alias}, baseEnv...)["worker_id"])
				require.NoFileExists(t, marker)
				continue
			}
			require.Equal(t, leapmuxv1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_ACCEPTED, result.Outcome)
			require.NotEqual(t, info.AttemptId, result.ReplacementAttemptId)
			var replacement *tunnel.Channel
			require.Eventually(t, func() bool {
				replacement, err = hc.OpenE2EEChannel(ctx, ctx, workerID)
				return err == nil
			}, 30*time.Second, 100*time.Millisecond)
			var current leapmuxv1.GetWorkerSystemInfoResponse
			call(replacement, rpc.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &current)
			replacement.Close()
			require.Equal(t, result.ReplacementAttemptId, current.AttemptId)
			require.Equal(t, review.OperationId, current.RestartOperationId)
		}
		for _, args := range [][]string{{"ssh", "update", alias, "--restart-only"}, {"ssh", "update", alias}} {
			require.Equal(t, workerID, runCLIJSON(t, args, baseEnv...)["worker_id"])
		}
	})

	// Cleanly stop the persistent remote SSH Worker before test teardown.
	_ = runCLIJSON(t, []string{"ssh", "remove", alias, "--stop-worker"}, baseEnv...)
	removedRemoteWorker = true
}
