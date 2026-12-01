package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hub"
	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
)

const ephemeralHubShutdownTimeout = 45 * time.Second

// EphemeralSshHub holds a temporary zero-TCP Solo Hub started for one-shot
// standalone CLI `--ssh` commands when no persistent Hub is reachable.
// Callers supervise the remote SSH bridge locally via LocalSshManager using
// BridgeDial and an isolated ssh-hosts.json inside TmpDir, then tear down in
// strict order via CloseWithBridge (stop Hub -> shut down bridge -> remove TmpDir).
type EphemeralSshHub struct {
	Client      *HubClient
	WorkspaceID string
	TmpDir      string
	BridgeDial  func(ctx context.Context) (net.Conn, error)

	stopHubOnce sync.Once
	stopHubErr  error
	stopHubFn   func() error

	removeTmpOnce sync.Once
	removeTmpFn   func()
}

// StopHub cancels the in-process Hub, waits for it to finish shutting down,
// and restores the process log level. It leaves TmpDir intact so any local SSH
// supervisor sharing TmpDir can finish shutting down before RemoveTempDir runs.
func (e *EphemeralSshHub) StopHub() error {
	if e == nil {
		return nil
	}
	e.stopHubOnce.Do(func() {
		if e.stopHubFn != nil {
			e.stopHubErr = e.stopHubFn()
		}
	})
	return e.stopHubErr
}

// RemoveTempDir removes TmpDir and its ephemeral database, pins, and host store.
func (e *EphemeralSshHub) RemoveTempDir() {
	if e == nil {
		return
	}
	e.removeTmpOnce.Do(func() {
		if e.removeTmpFn != nil {
			e.removeTmpFn()
		}
	})
}

// CloseWithBridge stops the ephemeral Hub, runs bridgeCleanup (when non-nil),
// and removes TmpDir in that exact order.
func (e *EphemeralSshHub) CloseWithBridge(bridgeCleanup func() error) error {
	if e == nil {
		if bridgeCleanup != nil {
			return bridgeCleanup()
		}
		return nil
	}
	hubErr := e.StopHub()
	var bridgeErr error
	if bridgeCleanup != nil {
		bridgeErr = bridgeCleanup()
	}
	e.RemoveTempDir()
	return errors.Join(hubErr, bridgeErr)
}

// Close stops the ephemeral Hub and removes TmpDir. Idempotent.
func (e *EphemeralSshHub) Close() error {
	return e.CloseWithBridge(nil)
}

// StartEphemeralSshHub boots a zero-TCP local-IPC Solo Hub inside a temporary
// directory for one-shot CLI `--ssh` commands when no persistent Hub is running.
// It exposes BridgeDial for the CLI's LocalSshManager so remote Workers dial
// the ephemeral Hub over an in-process non-IPC pipe without opening TCP ports.
func StartEphemeralSshHub(ctx context.Context) (*EphemeralSshHub, error) {
	tmpDir, listenURL, err := newEphemeralHubTempDir()
	if err != nil {
		return nil, err
	}
	cleanupTmp := func() { _ = os.RemoveAll(tmpDir) }

	// Suppress info-level Hub startup chatter on stderr unless the caller
	// explicitly set LEAPMUX_LOG_LEVEL.
	prevLevel := logging.GetLevel()
	levelSuppressed := false
	if prevLevel < slog.LevelError && strings.TrimSpace(os.Getenv("LEAPMUX_LOG_LEVEL")) == "" {
		logging.SetLevel(slog.LevelError)
		levelSuppressed = true
	}
	restoreLogLevel := func() {
		if levelSuppressed {
			logging.SetLevel(prevLevel)
		}
	}

	dataDir := filepath.Join(tmpDir, "d")
	canonicalDataDir, err := lifecycle.CanonicalDir(dataDir)
	if err != nil {
		restoreLogLevel()
		cleanupTmp()
		return nil, fmt.Errorf("canonicalize ephemeral Hub data directory: %w", err)
	}
	lease, err := lifecycle.AcquireDirectory(
		lifecycle.NewDirectoryOwner(lifecycle.RoleHub, canonicalDataDir),
		lifecycle.RoleHub,
		canonicalDataDir,
	)
	if err != nil {
		restoreLogLevel()
		cleanupTmp()
		return nil, fmt.Errorf("acquire ephemeral Hub directory lease: %w", err)
	}

	cfg := &hubconfig.Config{
		DataDir:  canonicalDataDir,
		Listen:   []string{listenURL},
		Storage:  hubconfig.StorageConfig{Type: hubconfig.StorageTypeSQLite},
		SoloMode: true,
	}

	srv, err := hub.NewServer(cfg, lease)
	if err != nil {
		// hub.NewServer closes lease on construction failure.
		restoreLogLevel()
		cleanupTmp()
		return nil, fmt.Errorf("create ephemeral SSH Hub: %w", err)
	}

	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(serveCtx)
	}()

	ephem := &EphemeralSshHub{
		TmpDir:     tmpDir,
		BridgeDial: srv.BridgeDial,
		stopHubFn: func() error {
			cancelServe()
			timer := time.NewTimer(ephemeralHubShutdownTimeout)
			defer timer.Stop()
			var stopErr error
			select {
			case sErr := <-serveDone:
				if sErr != nil && !errors.Is(sErr, context.Canceled) {
					stopErr = sErr
				}
			case <-timer.C:
				stopErr = fmt.Errorf("ephemeral SSH Hub shutdown timed out after %s", ephemeralHubShutdownTimeout)
			}
			restoreLogLevel()
			return stopErr
		},
		removeTmpFn: cleanupTmp,
	}

	select {
	case <-srv.Ready():
	case sErr := <-serveDone:
		cancelServe()
		restoreLogLevel()
		cleanupTmp()
		if sErr == nil {
			sErr = errors.New("ephemeral SSH Hub exited before becoming ready")
		}
		return nil, fmt.Errorf("start ephemeral SSH Hub: %w", sErr)
	case <-ctx.Done():
		_ = ephem.Close()
		return nil, ctx.Err()
	}

	hc, err := NewClientOrAnonymous(listenURL)
	if err != nil {
		_ = ephem.Close()
		return nil, fmt.Errorf("connect to ephemeral SSH Hub: %w", err)
	}

	// Isolate TOFU worker key pins inside the temporary directory so one-shot
	// ephemeral runs never pollute the user's persistent pins store.
	if pinInner, pinErr := tofupins.Open(tofupins.Options{
		Path:     filepath.Join(tmpDir, "pins.json"),
		DirMode:  0o700,
		FileMode: 0o600,
	}); pinErr == nil {
		hc.pins = &PinStore{inner: pinInner}
	}

	wsResp, err := hc.WorkspaceService().CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{
		Title: "Ephemeral SSH",
	})
	if err != nil {
		_ = ephem.Close()
		return nil, fmt.Errorf("create ephemeral workspace: %w", err)
	}

	ephem.Client = hc
	ephem.WorkspaceID = wsResp.GetWorkspaceId()
	return ephem, nil
}

func newEphemeralHubTempDir() (dir, listenURL string, err error) {
	if runtime.GOOS == "windows" {
		dir, err = os.MkdirTemp("", "lmx-ephem-*")
		if err != nil {
			return "", "", fmt.Errorf("create ephemeral Hub temp directory: %w", err)
		}
		pipeID := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		return dir, fmt.Sprintf("npipe:leapmux-ephem-%d-%s", os.Getpid(), pipeID), nil
	}
	dir, err = os.MkdirTemp("", "lmx-")
	if err != nil {
		return "", "", fmt.Errorf("create ephemeral Hub temp directory: %w", err)
	}
	sockPath := filepath.Join(dir, "h.sock")
	if len(sockPath) > locallisten.MaxUnixSocketPathBytes() {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "lmx-")
		if err != nil {
			return "", "", fmt.Errorf("create short ephemeral Hub temp directory: %w", err)
		}
		sockPath = filepath.Join(dir, "h.sock")
	}
	_ = os.Chmod(dir, 0o700)
	return dir, "unix:" + sockPath, nil
}
