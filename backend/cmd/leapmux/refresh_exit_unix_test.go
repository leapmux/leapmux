//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/procutil"
)

// A refresh of the CLI's token is a rotation: the hub retires the old refresh
// secret when it answers. A terminal that closes sends SIGHUP, and more than
// once: the shell forwards it, and the kernel sends it when the shell exits.
// Before the exit hold, the first SIGHUP ended the command while the hub
// answered, and the credential file kept a secret that the hub had rotated
// away. The next refresh then presented it, the hub read that as a reuse and
// revoked the credential, and the user had to log in again.
//
// This test starts the real main as a child process, holds the hub's answer,
// and sends two SIGHUPs meanwhile. The child must save the rotated credential
// first, and only then end by the hang-up.
//
// The kernel delivers a signal some time after kill returns, a millisecond or
// more on macOS. The hub answers only after the child states that the hang-up
// arrived (procutil.HangUpNotice). Otherwise the hold could end before the
// delivery, and the command could exit with its own status first.
func TestControlCommandSavesARotationBeforeAHangUpEndsIt(t *testing.T) {
	// Use the sandbox credential directory and disable the tab CLI handoff
	// so the child executes this binary against the fixture Hub.
	locallistentest.SandboxHome(t)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", "")
	t.Setenv(controlenv.SocketVariable, "")
	t.Setenv(controlenv.TokenVariable, "")
	t.Setenv("LEAPMUX_HUB", "")

	refreshRequested := make(chan struct{}, 1)
	answerRefresh := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		select {
		case refreshRequested <- struct{}{}:
		default:
		}
		select {
		case <-answerRefresh:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":       "lmx_a_access_rotated",
			"refresh_token":      "rotated",
			"expires_in":         3600,
			"refresh_expires_in": 7776000,
			"token_id":           "tok-1",
		})
	})
	// After rotation, workspace list sends both RPCs concurrently. A response
	// could end the command before the OS delivers the re-raised SIGHUP.
	waitForDisconnect := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	mux.HandleFunc(leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, waitForDisconnect)
	mux.HandleFunc(leapmuxv1connect.SectionServiceListSectionsProcedure, waitForDisconnect)
	hub := hubtransporttest.NewServer(t, mux)
	t.Cleanup(hub.Close)
	// The access token is inside the renewal window, so the command refreshes
	// before its first call.
	require.NoError(t, control.SaveCredentials(hub.URL, control.CredentialFile{
		HubURL:       hub.URL,
		AccessToken:  "lmx_a_access_old",
		RefreshToken: "old",
		ExpiresAt:    time.Now().Add(10 * time.Second),
		UserID:       "usr_1",
		Username:     "alice",
	}))

	cmd := exec.Command(os.Args[0], "workspace", "list", "--hub", hub.URL)
	cmd.Env = append(os.Environ(), runMainEnv+"=1")
	// The copy goroutines of exec write these until Wait returns, and a
	// timeout branch below reads them before that, so each needs a lock.
	var stdout, stderr testutil.LogBuffer
	noticed := make(chan struct{})
	cmd.Stdout = &stdout
	cmd.Stderr = &noticeWatcher{buf: &stderr, notice: procutil.HangUpNotice, seen: noticed}
	require.NoError(t, cmd.Start())
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
	})

	select {
	case <-refreshRequested:
	case err := <-exited:
		require.FailNow(t, "the command ended before it refreshed its token, so the test proves nothing",
			"exit: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	case <-time.After(childTimeout):
		require.FailNow(t, "the command never refreshed its token, so the test proves nothing",
			"stderr: %s", stderr.String())
	}

	// The rotation is in flight. A closing terminal hangs the command up twice.
	require.NoError(t, cmd.Process.Signal(syscall.SIGHUP))
	require.NoError(t, cmd.Process.Signal(syscall.SIGHUP))
	select {
	case <-noticed:
	case err := <-exited:
		require.FailNow(t, "the command ended before the hold took the hang-up",
			"exit: %v\nstderr: %s", err, stderr.String())
	case <-time.After(childTimeout):
		require.FailNow(t, "the hold never took the hang-up", "stderr: %s", stderr.String())
	}
	close(answerRefresh)

	var waitErr error
	select {
	case waitErr = <-exited:
	case <-time.After(childTimeout):
		require.FailNow(t, "the command did not end after the hang-up", "stderr: %s", stderr.String())
	}

	stored, err := control.LoadCredentials(hub.URL)
	require.NoError(t, err)
	assert.Equal(t, "rotated", stored.RefreshToken,
		"the file must hold the rotated refresh secret; stderr: %s", stderr.String())
	assert.Equal(t, "lmx_a_access_rotated", stored.AccessToken)

	// The hang-up still takes effect, after the write.
	var exitErr *exec.ExitError
	require.True(t, errors.As(waitErr, &exitErr), "the command must end by the signal, got: %v\nstderr: %s", waitErr, stderr.String())
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	require.True(t, status.Signaled(), "the command exited with code %d before SIGHUP ended it\nstderr: %s", status.ExitStatus(), stderr.String())
	assert.Equal(t, syscall.SIGHUP, status.Signal())
}

// noticeWatcher is the standard error of a child process: it keeps what the
// child writes, and closes seen once that holds notice. exec writes to it from
// one goroutine at a time.
type noticeWatcher struct {
	buf    *testutil.LogBuffer
	notice string
	seen   chan struct{}
	once   sync.Once
}

func (w *noticeWatcher) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if strings.Contains(w.buf.String(), w.notice) {
		w.once.Do(func() { close(w.seen) })
	}
	return n, err
}
