package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hub"
	"github.com/leapmux/leapmux/internal/cli/control"
	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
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
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH POSIX shell bootstrap E2E runs on Unix hosts")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh binary not found in PATH")
	}

	// Build a short temp root so Unix socket paths stay well within sun_path limits.
	root, err := os.MkdirTemp("", "lmx-sshe2e-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })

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

	// Point this process's Hub Supervisor at the disposable ssh_config/known_hosts
	// and our compiled test binary for zero-install upload.
	t.Setenv("LEAPMUX_SSH_CONFIG", sshConfigPath)
	t.Setenv("LEAPMUX_SSH_KNOWN_HOSTS", knownHostsPath)
	t.Setenv("LEAPMUX_SSH_WORKER_BINARY", os.Args[0])

	// Start a real in-process Solo Hub (zero TCP, local IPC + non-IPC bridge pipeListener).
	hubDataDir := filepath.Join(root, "hub")
	canonicalHubDir, err := lifecycle.CanonicalDir(hubDataDir)
	require.NoError(t, err)
	lease, err := lifecycle.AcquireDirectory(
		lifecycle.NewDirectoryOwner(lifecycle.RoleHub, canonicalHubDir),
		lifecycle.RoleHub,
		canonicalHubDir,
	)
	require.NoError(t, err)

	listenURL := locallistentest.UniqueListenURL(t, "lmx-sshe2e-hub")
	hubCfg := &hubconfig.Config{
		DataDir:    canonicalHubDir,
		Listen:     []string{listenURL},
		Storage:    hubconfig.StorageConfig{Type: hubconfig.StorageTypeSQLite},
		SoloMode:   true,
		SshEnabled: ptrconv.Ptr(true),
	}
	srv, err := hub.NewServer(hubCfg, lease, hub.WithLocalWorkerBinary(os.Args[0]))
	require.NoError(t, err)

	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(serveCtx) }()
	t.Cleanup(func() {
		cancelServe()
		select {
		case sErr := <-serveDone:
			if sErr != nil && !errors.Is(sErr, context.Canceled) {
				t.Errorf("hub.Server shutdown returned error: %v", sErr)
			}
		case <-time.After(30 * time.Second):
			t.Errorf("hub.Server did not shut down within 30s")
		}
	})

	select {
	case <-srv.Ready():
	case sErr := <-serveDone:
		t.Fatalf("hub.Server exited before ready: %v", sErr)
	case <-time.After(15 * time.Second):
		t.Fatal("hub.Server did not become ready in time")
	}

	// Create one default workspace on the persistent Hub.
	hc, err := control.NewClientOrAnonymous(listenURL)
	require.NoError(t, err)
	wsResp, err := hc.WorkspaceService().CreateWorkspace(t.Context(), &leapmuxv1.CreateWorkspaceRequest{Title: "E2E SSH Workspace"})
	require.NoError(t, err)
	require.NotEmpty(t, wsResp.GetWorkspaceId())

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

	// 1. Discover alias from LEAPMUX_SSH_CONFIG.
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
	workerID, _ := connData["worker_id"].(string)
	require.NotEmpty(t, workerID)
	removedRemoteWorker := false
	t.Cleanup(func() {
		if removedRemoteWorker {
			return
		}
		_, _, _ = runMain(t, []string{"ssh", "remove", alias, "--stop-worker", "--json"}, baseEnv...)
	})

	// Confirm worker list joins ssh_target cleanly.
	wkListData := runCLIJSON(t, []string{"worker", "list"}, baseEnv...)
	wkRows := wkListData["workers"].([]any)
	require.Len(t, wkRows, 1)
	assert.Equal(t, workerID, wkRows[0].(map[string]any)["id"])
	assert.Equal(t, alias, wkRows[0].(map[string]any)["ssh_target"])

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

	// Record persistent Hub state.json mtime/bytes before standalone ephemeral runs.
	hubsDir := filepath.Join(remoteHome, ".local", "share", "leapmux", "ssh-worker", "hubs")
	var persistentStatePath string
	var persistentStateBefore []byte
	require.NoError(t, filepath.Walk(hubsDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr == nil && !info.IsDir() && filepath.Base(path) == "state.json" {
			persistentStatePath = path
			persistentStateBefore, _ = os.ReadFile(path)
		}
		return nil
	}))
	require.NotEmpty(t, persistentStatePath, "persistent SSH Worker must write state.json under hubs/")
	require.NotEmpty(t, persistentStateBefore)

	// 9. Standalone Ephemeral --ssh with NO Hub configured or running!
	ephemCfgDir := filepath.Join(root, "ephem-cli-cfg")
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

	// Persistent state.json must be completely untouched, and remote ephemeral/<run-id> cleaned up.
	persistentStateAfter, err := os.ReadFile(persistentStatePath)
	require.NoError(t, err)
	assert.Equal(t, persistentStateBefore, persistentStateAfter, "ephemeral CLI run must not touch persistent state.json")

	ephemRemoteDir := filepath.Join(remoteHome, ".local", "share", "leapmux", "ssh-worker", "ephemeral")
	if entries, readErr := os.ReadDir(ephemRemoteDir); readErr == nil {
		for _, e := range entries {
			assert.False(t, strings.HasPrefix(e.Name(), "ephem-"), "ephemeral run directory %q was not cleaned up", e.Name())
		}
	}

	// Cleanly stop the persistent remote SSH Worker before test teardown.
	_ = runCLIJSON(t, []string{"ssh", "remove", alias, "--stop-worker"}, baseEnv...)
	removedRemoteWorker = true
}
