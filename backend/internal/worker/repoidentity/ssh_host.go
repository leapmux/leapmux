package repoidentity

import (
	"bufio"
	"bytes"
	"context"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/sshbinary"
)

const (
	// sshHostTimeout limits `ssh -G`, because it runs each `Match exec` of the user.
	sshHostTimeout = 2 * time.Second
	// sshHostRetry is the pause after a failure, so that a command that hangs does not delay each
	// read of a Git status.
	sshHostRetry = 5 * time.Minute
)

// sshHosts keeps the hosts of this process. A user changes the configuration of SSH rarely, and a
// restart of the Worker reads it again.
var sshHosts = &hostResolver{read: readSSHHost, now: time.Now}

// hostResolver finds the real host behind a short name of the configuration of SSH.
type hostResolver struct {
	read func(ctx context.Context, host string) (string, error)
	now  func() time.Time

	mu    sync.Mutex
	hosts map[string]*resolvedHost
}

type resolvedHost struct {
	mu         sync.Mutex
	real       string
	retryAfter time.Time
}

// resolve returns the real host, or host itself after a failure.
func (r *hostResolver) resolve(ctx context.Context, host string) string {
	r.mu.Lock()
	if r.hosts == nil {
		r.hosts = map[string]*resolvedHost{}
	}
	entry, ok := r.hosts[host]
	if !ok {
		entry = &resolvedHost{}
		r.hosts[host] = entry
	}
	r.mu.Unlock()

	// One process for each host, also when many folders ask at the same moment.
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.real != "" {
		return entry.real
	}
	if r.now().Before(entry.retryAfter) {
		return host
	}
	limited, cancel := context.WithTimeout(ctx, sshHostTimeout)
	defer cancel()
	real, err := r.read(limited, host)
	switch {
	case err == nil && real != "":
		entry.real = real
		return real
	case ctx.Err() == nil:
		// The end of the caller says nothing about the host.
		entry.retryAfter = r.now().Add(sshHostRetry)
		slog.Debug("the configuration of ssh gives no host", "error", err)
	}
	return host
}

// readSSHHost asks ssh for the host behind a name. It opens no connection.
func readSSHHost(ctx context.Context, host string) (string, error) {
	binary := sshbinary.Resolve()
	if binary == "" {
		return "", exec.ErrNotFound
	}
	cmd := exec.CommandContext(ctx, binary, "-G", "--", host)
	// A command of `Match exec` can hold the pipe after the end of ssh.
	cmd.WaitDelay = 100 * time.Millisecond
	procutil.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	lines := bufio.NewScanner(bytes.NewReader(out))
	for lines.Scan() {
		if name, value, ok := strings.Cut(lines.Text(), " "); ok && name == "hostname" {
			return strings.TrimSpace(value), nil
		}
	}
	return "", lines.Err()
}
