//go:build linux || darwin

package hermes

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"golang.org/x/sys/unix"
)

// Hermes uses the first eight digest bytes of its canonical home to
// identify the private fallback directory when the socket path is too long.
func gatewaySocketDir(home string) string {
	digest := sha256.Sum256([]byte(home))
	return fmt.Sprintf("hermes-gw-%x", digest[:8])
}

func privateGatewayNode(info os.FileInfo, kind, mask os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode().Type() == kind && info.Mode().Perm()&mask == 0
}

func readPrivateGatewayFile(path string, limit int64) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, agent.ErrGatewayUnsupported
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !privateGatewayNode(info, 0, 0077) {
		return nil, agent.ErrGatewayUnverified
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return nil, agent.ErrGatewayUnverified
	}
	return data, nil
}

func gatewaySocketPath(home string) (string, error) {
	canonical, err := filepath.EvalSymlinks(home)
	if err != nil || canonical != home {
		return "", agent.ErrGatewayUnsupported
	}
	info, err := os.Lstat(home)
	if err != nil || !privateGatewayNode(info, os.ModeDir, 0022) {
		return "", agent.ErrGatewayUnverified
	}
	direct := filepath.Join(home, "gateway.sock")
	info, err = os.Lstat(direct)
	if err == nil {
		if !privateGatewayNode(info, os.ModeSocket, 0) {
			return "", agent.ErrGatewayUnverified
		}
		if info.Mode().Perm()&0077 == 0 {
			return direct, nil
		}
	} else if !os.IsNotExist(err) {
		return "", agent.ErrGatewayUnverified
	}
	raw, err := readPrivateGatewayFile(filepath.Join(home, "gateway.sock.path"), 4096)
	if err != nil {
		return "", err
	}
	target := strings.TrimSpace(string(raw))
	dir := filepath.Dir(target)
	canonical, err = filepath.EvalSymlinks(target)
	if err != nil || !filepath.IsAbs(target) || canonical != target || filepath.Base(target) != "control.sock" || filepath.Base(dir) != gatewaySocketDir(home) {
		return "", agent.ErrGatewayUnverified
	}
	info, err = os.Lstat(dir)
	if err != nil || !privateGatewayNode(info, os.ModeDir, 0077) {
		return "", agent.ErrGatewayUnverified
	}
	info, err = os.Lstat(target)
	if err != nil || !privateGatewayNode(info, os.ModeSocket, 0077) {
		return "", agent.ErrGatewayUnverified
	}
	return target, nil
}

func dialGatewayControl(ctx context.Context, home string) (net.Conn, controlPeer, error) {
	path, err := gatewaySocketPath(home)
	if err != nil {
		return nil, controlPeer{}, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, controlPeer{}, agent.ErrGatewayUnverified
	}
	raw, err := conn.(*net.UnixConn).SyscallConn()
	var peer controlPeer
	var peerErr error
	if err == nil {
		err = raw.Control(func(fd uintptr) { peer, peerErr = gatewayPeer(int(fd)) })
	}
	if err != nil || peerErr != nil || peer.pid < 1 || int(peer.uid) != os.Geteuid() {
		_ = conn.Close()
		return nil, controlPeer{}, agent.ErrGatewayUnverified
	}
	return conn, peer, nil
}
