//go:build darwin || linux

package hermes

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewayControlPeer(t *testing.T) {
	t.Parallel()
	for _, pointer := range []bool{false, true} {
		root, err := filepath.EvalSymlinks(testutil.ShortTempDir(t, "gateway"))
		require.NoError(t, err)
		home := filepath.Join(root, ".hermes")
		require.NoError(t, os.Mkdir(home, 0700))
		path := filepath.Join(home, "gateway.sock")
		if pointer {
			path = filepath.Join(root, gatewaySocketDir(home), "control.sock")
			require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
			require.NoError(t, os.WriteFile(filepath.Join(home, "gateway.sock.path"), []byte(path), 0600))
		}
		server, err := net.Listen("unix", path)
		require.NoError(t, err)
		require.NoError(t, os.Chmod(path, 0600))
		accepted := make(chan net.Conn, 1)
		go func() { c, _ := server.Accept(); accepted <- c }()
		ctx, cancel := context.WithCancel(t.Context())
		conn, peer, err := dialGatewayControl(ctx, home)
		cancel()
		_ = server.Close()
		if c := <-accepted; c != nil {
			_ = c.Close()
		}
		require.NoError(t, err)
		_ = conn.Close()
		assert.Equal(t, os.Getpid(), peer.pid)
		assert.Equal(t, os.Geteuid(), int(peer.uid))
	}
}

func TestGatewaySocketPathRejectsUnsafeDiscovery(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(testutil.ShortTempDir(t, "gw"))
	require.NoError(t, err)
	home := filepath.Join(root, ".hermes")
	require.NoError(t, os.Mkdir(home, 0700))
	dir := filepath.Join(root, gatewaySocketDir(home))
	require.NoError(t, os.Mkdir(dir, 0700))
	socket := filepath.Join(dir, "control.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	require.NoError(t, os.Chmod(socket, 0600))
	pointer := filepath.Join(home, "gateway.sock.path")
	write := func(value string) {
		t.Helper()
		require.NoError(t, os.WriteFile(pointer, []byte(value), 0600))
	}
	refuse := func(path string) {
		t.Helper()
		target, err := gatewaySocketPath(path)
		assert.Error(t, err, path)
		assert.Empty(t, target)
	}
	refuse(home)
	for _, value := range []string{"", "control.sock", socket + "\xff", socket + strings.Repeat(" ", 4097)} {
		write(value)
		refuse(home)
	}
	write(socket)
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(home, alias))
	refuse(alias)
	for _, node := range []struct {
		path            string
		unsafe, private os.FileMode
	}{
		{home, 0770, 0700},
		{pointer, 0644, 0600},
		{dir, 0755, 0700},
		{socket, 0660, 0600},
	} {
		require.NoError(t, os.Chmod(node.path, node.unsafe))
		refuse(home)
		info, err := os.Stat(node.path)
		require.NoError(t, err)
		assert.Equal(t, node.unsafe, info.Mode().Perm(), "discovery must not repair permissions")
		require.NoError(t, os.Chmod(node.path, node.private))
	}
	target, err := gatewaySocketPath(home)
	require.NoError(t, err)
	assert.Equal(t, socket, target)
	// A valid pointer cannot make a redirected direct socket safe.
	require.NoError(t, os.Symlink(socket, filepath.Join(home, "gateway.sock")))
	refuse(home)
}

// TestDisposableGatewayPeer runs only as a child of the targeting test.
// No Hermes binary, socket or service manager participates.
func TestDisposableGatewayPeer(t *testing.T) {
	path := os.Getenv("LEAPMUX_TEST_DISPOSABLE_GATEWAY_SOCKET")
	if path == "" {
		return
	}
	received := make(chan os.Signal, 1)
	signal.Notify(received, syscall.SIGUSR1)
	defer signal.Stop(received)
	listener, err := net.Listen("unix", path)
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	require.NoError(t, os.Chmod(path, 0600))
	_, err = fmt.Fprintln(os.Stdout, "ready")
	require.NoError(t, err)
	conn, err := listener.Accept()
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	<-received
	_, err = fmt.Fprintln(os.Stdout, "received")
	require.NoError(t, err)
}

func TestGatewayControlPeerSignal(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	root, err := filepath.EvalSymlinks(testutil.ShortTempDir(t, "peer"))
	require.NoError(t, err)
	home := filepath.Join(root, ".hermes")
	require.NoError(t, os.Mkdir(home, 0700))
	path := filepath.Join(home, "gateway.sock")
	exe, err := os.Executable()
	require.NoError(t, err)
	start := func() (signalTarget, func()) {
		t.Helper()
		childCtx, stop := context.WithCancel(ctx)
		cmd := exec.CommandContext(childCtx, exe, "-test.run=^TestDisposableGatewayPeer$")
		cmd.Env = append(os.Environ(), "LEAPMUX_TEST_DISPOSABLE_GATEWAY_SOCKET="+path)
		stdout, err := cmd.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, cmd.Start())
		join := sync.OnceValue(cmd.Wait)
		t.Cleanup(func() { stop(); _ = join() })
		scanner := bufio.NewScanner(stdout)
		require.True(t, scanner.Scan())
		require.Equal(t, "ready", scanner.Text())
		conn, peer, err := dialGatewayControl(ctx, home)
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		require.Equal(t, cmd.Process.Pid, peer.pid)
		target, err := openGatewayTarget(peer)
		require.NoError(t, err)
		t.Cleanup(target.close)
		return target, func() {
			t.Helper()
			require.True(t, scanner.Scan())
			require.Equal(t, "received", scanner.Text())
			require.NoError(t, join())
			exited, err := target.exited()
			require.NoError(t, err)
			require.True(t, exited)
		}
	}
	first, wait := start()
	require.NoError(t, first.signalRestart())
	wait()
	second, wait := start()
	require.Error(t, first.signalRestart())
	require.NoError(t, second.signalRestart())
	wait()
}

func TestGatewaySocketPathSystemAlias(t *testing.T) {
	t.Parallel()
	root := testutil.ShortTempDir(t, "gateway")
	canonical, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	home := filepath.Join(canonical, ".hermes")
	require.NoError(t, os.Mkdir(home, 0700))
	private := filepath.Join(root, gatewaySocketDir(home))
	require.NoError(t, os.Mkdir(private, 0700))
	socket := filepath.Join(private, "control.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	require.NoError(t, os.Chmod(socket, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(home, "gateway.sock.path"), []byte(socket), 0600))
	conn, peer, err := dialGatewayControl(t.Context(), home)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	assert.Equal(t, os.Getpid(), peer.pid)
}

func TestGatewayControlRejectsWrongPeerCredentials(t *testing.T) {
	t.Parallel()
	for _, mismatch := range []string{"uid", "pid"} {
		t.Run(mismatch, func(t *testing.T) {
			t.Parallel()
			home, err := filepath.EvalSymlinks(testutil.ShortTempDir(t, "gw-peer"))
			require.NoError(t, err)
			path := filepath.Join(home, "gateway.sock")
			listener, err := net.Listen("unix", path)
			require.NoError(t, err)
			t.Cleanup(func() { _ = listener.Close() })
			require.NoError(t, os.Chmod(path, 0600))
			replyDone := make(chan struct{})
			go func() {
				defer close(replyDone)
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				if _, err := bufio.NewReader(conn).ReadString('\n'); err != nil {
					return
				}
				identity := strings.ReplaceAll(gatewayIdentityFixture, "/account/.hermes", home)
				identity = strings.Replace(identity, `"pid":123`, fmt.Sprintf(`"pid":%d`, os.Getpid()), 1)
				_, _ = fmt.Fprintf(conn, `{"id":1,"protocol":1,"ok":true,"result":%s}`+"\n", identity)
			}()
			dial := gatewayControl(func(ctx context.Context, home string) (net.Conn, controlPeer, error) {
				return dialGatewayControlWithPeer(ctx, home, func(fd int) (controlPeer, error) {
					peer, err := gatewayPeer(fd)
					if mismatch == "uid" {
						peer.uid++
					} else {
						peer.pid++
					}
					return peer, err
				})
			})
			ctx := testutil.WallClockContext(t)
			raw, peer, err := dial.query(ctx, home, "identify", time.Second)
			if mismatch == "uid" {
				require.ErrorIs(t, err, agent.ErrGatewayUnverified)
			} else {
				require.NoError(t, err)
				_, err := readGatewayIdentity(raw, peer, home)
				require.ErrorIs(t, err, agent.ErrGatewayUnverified)
			}
			testutil.Receive(t, replyDone, "disposable socket response")
		})
	}
}
