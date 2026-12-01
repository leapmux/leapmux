package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
)

const ephemeralHubShutdownTimeout = 45 * time.Second

// StartEphemeralSshHub boots a zero-TCP local-IPC Solo Hub inside a temporary
// directory for one-shot CLI `--ssh` commands when no persistent Hub is running.
// Remote Workers managed by this Hub run in isolated ephemeral directories
// (`~/.local/share/leapmux/ssh-worker/ephemeral/<run-id>`) and are stopped and
// cleaned up when the returned close function runs.
func StartEphemeralSshHub(ctx context.Context) (client *HubClient, workspaceID string, closeFn func() error, err error) {
	tmpDir, listenURL, err := newEphemeralHubTempDir()
	if err != nil {
		return nil, "", nil, err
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
		return nil, "", nil, fmt.Errorf("canonicalize ephemeral Hub data directory: %w", err)
	}
	lease, err := lifecycle.AcquireDirectory(
		lifecycle.NewDirectoryOwner(lifecycle.RoleHub, canonicalDataDir),
		lifecycle.RoleHub,
		canonicalDataDir,
	)
	if err != nil {
		restoreLogLevel()
		cleanupTmp()
		return nil, "", nil, fmt.Errorf("acquire ephemeral Hub directory lease: %w", err)
	}

	runID := "ephem-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	cfg := &hubconfig.Config{
		DataDir:    canonicalDataDir,
		Listen:     []string{listenURL},
		Storage:    hubconfig.StorageConfig{Type: hubconfig.StorageTypeSQLite},
		SoloMode:   true,
		SshEnabled: ptrconv.Ptr(true),
	}

	opts := []hub.ServerOption{
		hub.WithSshEphemeral(runID),
	}
	if localBin := resolveHostExecutablePath(); localBin != "" {
		opts = append(opts, hub.WithLocalWorkerBinary(localBin))
	}

	srv, err := hub.NewServer(cfg, lease, opts...)
	if err != nil {
		// hub.NewServer closes lease on construction failure.
		restoreLogLevel()
		cleanupTmp()
		return nil, "", nil, fmt.Errorf("create ephemeral SSH Hub: %w", err)
	}

	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(serveCtx)
	}()

	var closeOnce sync.Once
	var closeErr error
	shutdownHub := func() error {
		closeOnce.Do(func() {
			cancelServe()
			timer := time.NewTimer(ephemeralHubShutdownTimeout)
			defer timer.Stop()
			select {
			case sErr := <-serveDone:
				if sErr != nil && !errors.Is(sErr, context.Canceled) {
					closeErr = sErr
				}
			case <-timer.C:
				closeErr = fmt.Errorf("ephemeral SSH Hub shutdown timed out after %s", ephemeralHubShutdownTimeout)
			}
			restoreLogLevel()
			cleanupTmp()
		})
		return closeErr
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
		return nil, "", nil, fmt.Errorf("start ephemeral SSH Hub: %w", sErr)
	case <-ctx.Done():
		_ = shutdownHub()
		return nil, "", nil, ctx.Err()
	}

	hc, err := NewClientOrAnonymous(listenURL)
	if err != nil {
		_ = shutdownHub()
		return nil, "", nil, fmt.Errorf("connect to ephemeral SSH Hub: %w", err)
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
		_ = shutdownHub()
		return nil, "", nil, fmt.Errorf("create ephemeral workspace: %w", err)
	}

	return hc, wsResp.GetWorkspaceId(), shutdownHub, nil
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

func resolveHostExecutablePath() string {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved
	}
	return exe
}
