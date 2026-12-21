package sshworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

func TestRemoteLifecycle(t *testing.T) {
	t.Parallel()
	var preflight bytes.Buffer
	require.NoError(t, WriteWorkerPreflight(&preflight))
	for _, bad := range []string{"{}", strings.Replace(preflight.String(), `"lifecycle":true`, `"lifecycle":false`, 1), preflight.String() + "{}", strings.Repeat(" ", 65536) + preflight.String()} {
		_, err := ParseWorkerPreflight([]byte(bad))
		require.Error(t, err)
	}
	dir := filepath.Join(t.TempDir(), "hubs", "0123456789abcdef")
	require.NoError(t, atomicfile.MkdirAllPrivate(lifecycle.PathsOf(dir).Dir))
	marker := pausedWorker{WorkerID: "current", AttemptID: strings.Repeat("a", 32)}
	raw, err := json.Marshal(marker)
	require.NoError(t, err)
	require.NoError(t, atomicfile.WriteFileDurable(pausePath(dir), raw, 0600))
	for _, mode := range []BridgeTransportMode{"automatic_bridge", "automatic_direct"} {
		env := BootstrapEnvelope{HubKey: "0123456789abcdef", TransportMode: mode}
		require.NoError(t, env.decodeTransport())
		require.ErrorIs(t, checkPromotionSelection(env, dir), ErrWorkerPaused)
		require.ErrorIs(t, wakeOrSpawnDetachedWorker(t.Context(), env, dir, lifecycle.PathsOf(dir), RemoteBridgeOptions{}), ErrWorkerPaused)
		require.NoFileExists(t, lifecycle.PathsOf(dir).RuntimeRecord)
		require.True(t, errors.Is(controlEventError(BridgeControlEvent{ErrorCode: classifyBridgeError(ErrWorkerPaused, BridgeErrorInvalidRequest)}), ErrWorkerPaused))
	}
	require.Error(t, clearPause(dir, "other", ""))
	require.NoError(t, clearPause(dir, "current", marker.AttemptID))
	require.NoFileExists(t, pausePath(dir))
	for _, mode := range []BridgeTransportMode{"restart_bridge", "restart_direct", "refresh_bridge", "refresh_direct"} {
		env := BootstrapEnvelope{TransportMode: mode, RestartWorker: true, HubKey: "0123456789abcdef", PromotionIdentity: "absent"}
		require.NoError(t, env.decodeTransport())
		path := promotionPath(dir, env.HubKey)
		require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Dir(path)))
		require.NoError(t, checkPromotionSelection(env, dir))
		testutil.WriteExecutable(t, path, "#!/bin/sh\nexit 1\n")
		require.ErrorIs(t, checkPromotionSelection(env, dir), ErrHostChanged)
		require.NoError(t, os.Remove(path))
	}
	for _, bad := range []string{`{"transport_mode":"lifecycle"}`, `{"transport_mode":"automatic_unknown"}`, `{"transport_mode":"restart_bridge","restart_worker":true}`, strings.Repeat("x", 65537)} {
		require.Error(t, RunRemoteBridge(context.Background(), strings.NewReader(bad+"\n"), new(bytes.Buffer), RemoteBridgeOptions{}))
	}
}

func TestRemoteLifecycleStagingAlias(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	dir := filepath.Join(root, "hubs", "0123456789abcdef")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	canonical, err := lifecycle.CanonicalDir(dir)
	require.NoError(t, err)
	exe := filepath.Join(link, ".refresh-abcd", "bin", "override", "leapmux")
	require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Join(root, ".refresh-abcd", "bin", "override")))
	testutil.WriteExecutable(t, exe, "#!/bin/sh\nexit 1\n")
	require.True(t, stagedExecutable(exe, canonical))
	require.False(t, stagedExecutable(exe, filepath.Join(t.TempDir(), "hubs", "other")))
}

func TestReviewedPreflightRejectsChangedConfig(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("SSH hosts use POSIX launch commands")
	}
	dir := t.TempDir()
	state, err := accountpaths.StateDirForDataDir(dir)
	require.NoError(t, err)
	require.NoError(t, atomicfile.MkdirAllPrivate(state))
	config := filepath.Join(state, "worker.yaml")
	require.NoError(t, atomicfile.WriteFile(config, []byte("{}\n"), 0600))
	exe := filepath.Join(dir, "candidate")
	testutil.WriteExecutable(t, exe, `#!/bin/sh
while [ "$1" != "--config" ]; do shift || exit 1; done
printf 'log_level: verbose\n' > "$2"
printf '%s\n' '{"lifecycle":true,"build":{"version":"candidate","commitHash":"","commitTime":"","buildTime":"","branch":""}}'
`)
	settings, err := (ReviewedLifecycleRequest{}).preflight(t.Context(), exe, dir)
	require.NoError(t, err)
	require.False(t, settings.current())
}

func TestAutomaticFirstRegistration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	paths, err := lifecycle.PathsFor(dir)
	require.NoError(t, err)
	r := remoteRegistration{}
	env := BootstrapEnvelope{automatic: true}
	_, _, _, err = r.ensure(t.Context(), env, paths.DataDir, paths, "https://hub.example.test", RemoteBridgeOptions{})
	require.ErrorIs(t, err, ErrRegistrationRequired)
	env.AutomaticWorkerID = "previously-linked"
	_, _, _, err = r.ensure(t.Context(), env, paths.DataDir, paths, "https://hub.example.test", RemoteBridgeOptions{})
	require.ErrorIs(t, err, ErrHostChanged)
}
