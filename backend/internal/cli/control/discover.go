package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/spf13/pflag"

	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/util/canonicalpath"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/solo"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// localHubProbeTimeout keeps a command fast when no local Hub runs. The tests
// replace it, because a loaded machine can take longer to connect.
var localHubProbeTimeout = 150 * time.Millisecond

// DiscoverLocalHub probes local solo, dev, and standalone Hub IPC endpoints
// concurrently under one shared deadline so commands work out of the box after
// `leapmux up`. Priority order is deterministic: solo, then dev, then
// standalone.
//
// On Unix, solo and dev Hubs bind `<runtime_dir(data_dir/hub)>/hub.sock`, and a
// standalone Hub binds `<runtime_dir(data_dir)>/hub.sock`, where LocalInstances
// selects the data_dir of each mode (with a fallback to ShortRuntimeRoot when
// LEAPMUX_RUNTIME_DIR is unset, so a login shell discovers a Linux boot service
// started without XDG_RUNTIME_DIR). On Windows, local Hubs bind the per-user
// named pipe `npipe:leapmux-hub-<SID>`. LEAPMUX_CONTROL_CONFIG_DIR and
// LEAPMUX_CONTROL_STATE_DIR isolate the CLI, so with one of them set, no Hub is
// discovered on any platform.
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

// ErrIsolated reports that LEAPMUX_CONTROL_CONFIG_DIR or
// LEAPMUX_CONTROL_STATE_DIR isolates this CLI from the files of its account, so
// that the CLI reaches no local instance of the account.
var ErrIsolated = errors.New("LEAPMUX_CONTROL_CONFIG_DIR or LEAPMUX_CONTROL_STATE_DIR is set, so this CLI does not use the local instances of its account")

// isolated reports whether LEAPMUX_CONTROL_CONFIG_DIR or
// LEAPMUX_CONTROL_STATE_DIR isolates this CLI.
func isolated() bool {
	return os.Getenv("LEAPMUX_CONTROL_CONFIG_DIR") != "" || os.Getenv("LEAPMUX_CONTROL_STATE_DIR") != ""
}

// The local modes of LeapMux, as LocalInstances takes them.
const (
	ModeSolo   = "solo"
	ModeDev    = "dev"
	ModeHub    = "hub"
	ModeWorker = "worker"
)

// LocalInstance is the data directory of one local mode of the account.
type LocalInstance struct {
	Mode    string
	DataDir string
	// Err reports why the data directory of the mode could not be selected,
	// such as a configuration file that does not parse.
	Err error
}

// LocalInstances selects the data directory of each of modes as
// `leapmux daemon <mode> status` does without flags: from the default
// configuration file of the mode, its environment variables, and its
// defaults, which follow XDG_CONFIG_HOME and XDG_DATA_HOME. It returns
// ErrIsolated when one of the two variables isolates this CLI, so that an
// isolated run never reaches the account's own instances.
func LocalInstances(modes ...string) ([]LocalInstance, error) {
	if isolated() {
		return nil, ErrIsolated
	}
	out := make([]LocalInstance, 0, len(modes))
	for _, mode := range modes {
		dataDir, err := selectLocalDataDirectory(mode)
		out = append(out, LocalInstance{Mode: mode, DataDir: dataDir, Err: err})
	}
	return out, nil
}

// selectLocalDataDirectory selects the data directory of mode through the
// selector of its own configuration.
func selectLocalDataDirectory(mode string) (string, error) {
	fs := pflag.NewFlagSet(mode, pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch mode {
	case ModeSolo, ModeDev:
		flags := solo.Flags(solo.Config{DevMode: mode == ModeDev})
		flags.Register(fs)
		if err := fs.Parse(nil); err != nil {
			return "", err
		}
		return solo.SelectParsedDataDirectory(flags, fs)
	case ModeHub:
		flags := hubconfig.NewFlags(hubconfig.LoadOptions{})
		flags.Register(fs)
		if err := fs.Parse(nil); err != nil {
			return "", err
		}
		return flags.SelectDataDirectory(fs)
	case ModeWorker:
		flags := workerconfig.NewFlags(workerconfig.LoadOptions{})
		flags.Register(fs)
		if err := fs.Parse(nil); err != nil {
			return "", err
		}
		return flags.SelectDataDirectory(fs)
	}
	return "", fmt.Errorf("unknown mode %q", mode)
}

func localHubCandidates() []string {
	// An isolated run never reaches the account's own Hub, through its socket
	// or through the per-user named pipe of Windows.
	if isolated() {
		return nil
	}
	if runtime.GOOS == "windows" {
		if addr, err := locallisten.DefaultHubAddress(""); err == nil && addr != "" {
			return []string{addr}
		}
		return nil
	}
	instances, err := LocalInstances(ModeSolo, ModeDev, ModeHub)
	if err != nil {
		return nil
	}
	var out []string
	fallbackRoot := ""
	if os.Getenv(accountpaths.RuntimeDirEnv) == "" {
		if short := accountpaths.ShortRuntimeRoot(); short != accountpaths.RuntimeRoot(os.Getenv) {
			fallbackRoot = short
		}
	}
	for _, instance := range instances {
		if instance.Err != nil {
			continue
		}
		hubDir := instance.DataDir
		if instance.Mode != ModeHub {
			// A solo or dev instance runs its Hub in the hub component of its
			// data directory.
			hubDir = filepath.Join(hubDir, string(lifecycle.RoleHub))
		}
		if _, err := os.Stat(locallisten.DefaultHubSocketPath(hubDir)); err == nil {
			if addr, err := locallisten.DefaultHubAddress(hubDir); err == nil {
				out = append(out, addr)
			}
		} else if fallbackRoot != "" {
			// A Linux systemd boot service runs without XDG_RUNTIME_DIR and
			// binds hub.sock beneath ShortRuntimeRoot (/tmp/leapmux-<uid>).
			var canonical string
			if resolved, err := canonicalpath.Directory(hubDir); err == nil {
				canonical = resolved
			} else {
				canonical = filepath.Clean(hubDir)
			}
			fallbackSock := filepath.Join(fallbackRoot, accountpaths.InstanceHash(canonical), locallisten.HubSocketName)
			if _, err := os.Stat(fallbackSock); err == nil {
				out = append(out, string(locallisten.SchemeUnix)+":"+fallbackSock)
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
