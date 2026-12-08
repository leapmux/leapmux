package control

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/pathutil"
)

const localHubProbeTimeout = 150 * time.Millisecond

// DiscoverLocalHub probes local solo, dev, and standalone Hub IPC endpoints
// concurrently under one shared deadline so commands work out of the box after
// `leapmux up`. Priority order is deterministic: solo, then dev, then
// standalone.
//
// On Unix, solo and dev Hubs bind `<data-root>/{solo,dev}/hub/hub.sock`, and
// a standalone Hub binds `<data-root>/hub/hub.sock`, where LocalDataRoot gives
// the data root. On Windows, local Hubs bind the per-user named pipe
// `npipe:leapmux-hub-<SID>`. LEAPMUX_CONTROL_CONFIG_DIR isolates the CLI, so
// with it set, no Hub is discovered on any platform.
func DiscoverLocalHub() string {
	candidates := localHubCandidates()
	if len(candidates) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), localHubProbeTimeout)
	defer cancel()
	if len(candidates) == 1 {
		if isLocalIPCLive(ctx, candidates[0]) {
			return candidates[0]
		}
		return ""
	}

	type probeResult struct {
		index int
		live  bool
	}
	results := make(chan probeResult, len(candidates))
	var wg sync.WaitGroup
	for i, candidate := range candidates {
		wg.Go(func() {
			results <- probeResult{index: i, live: isLocalIPCLive(ctx, candidate)}
		})
	}
	defer func() {
		cancel()
		wg.Wait()
	}()

	done := make([]bool, len(candidates))
	live := make([]bool, len(candidates))
	next := 0
	for range candidates {
		r := <-results
		done[r.index] = true
		live[r.index] = r.live
		for next < len(candidates) && done[next] {
			if live[next] {
				return candidates[next]
			}
			next++
		}
	}
	return ""
}

// LocalDataRoot returns the data root of the local LeapMux instances with ~
// expanded: each mode keeps its default data directory in it. It returns ""
// when LEAPMUX_CONTROL_CONFIG_DIR isolates this CLI from the files of its
// account, so that an isolated run never reaches the account's own Hub, or
// when the home directory is unknown.
func LocalDataRoot() string {
	if os.Getenv("LEAPMUX_CONTROL_CONFIG_DIR") != "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return pathutil.ExpandHome(internalconfig.DefaultDataRoot, home)
}

func localHubCandidates() []string {
	if runtime.GOOS == "windows" {
		// An isolated run never escapes to the per-user named pipe of the host.
		if os.Getenv("LEAPMUX_CONTROL_CONFIG_DIR") != "" {
			return nil
		}
		if addr, err := locallisten.DefaultHubAddress(""); err == nil && addr != "" {
			return []string{addr}
		}
		return nil
	}
	root := LocalDataRoot()
	if root == "" {
		return nil
	}
	var out []string
	for _, dataDir := range []string{
		filepath.Join(root, "solo", "hub"),
		filepath.Join(root, "dev", "hub"),
		filepath.Join(root, "hub"),
	} {
		if _, err := os.Stat(locallisten.DefaultHubSocketPath(dataDir)); err == nil {
			if addr, err := locallisten.DefaultHubAddress(dataDir); err == nil {
				out = append(out, addr)
			}
		}
	}
	return out
}

func isLocalIPCLive(ctx context.Context, addr string) bool {
	dial, err := locallisten.Dialer(addr)
	if err != nil {
		return false
	}
	conn, err := dial(ctx)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
