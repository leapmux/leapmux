//go:build unix

package config

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func makeRegistrationRecordPublic(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.Chmod(path, 0o644))
}

func TestPrivateRegistrationReadersRejectFIFOs(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, reader := range registrationRecordReaders(t) {
		t.Run(reader.name, func(t *testing.T) {
			cfg := &Config{DataDir: t.TempDir()}
			path := reader.path(cfg)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, unix.Mkfifo(path, 0o600))
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperPrivateRegistrationFIFO$")
			command.Env = append(os.Environ(), "LEAPMUX_TEST_REGISTRATION_FIFO="+reader.name, "LEAPMUX_TEST_REGISTRATION_FIFO_DIR="+cfg.DataDir)
			output, err := command.CombinedOutput()
			require.NoError(t, ctx.Err(), "the credential reader blocked on a FIFO without a writer")
			require.NoError(t, err, "%s", output)
			require.Contains(t, string(output), "not a regular private file")
		})
	}
}

func TestHelperPrivateRegistrationFIFO(t *testing.T) {
	kind := os.Getenv("LEAPMUX_TEST_REGISTRATION_FIFO")
	if kind == "" {
		return
	}
	cfg := &Config{DataDir: os.Getenv("LEAPMUX_TEST_REGISTRATION_FIFO_DIR")}
	var err error
	switch kind {
	case "state":
		_, err = cfg.LoadState()
	case "pending":
		_, err = cfg.LoadPendingRegistration()
	default:
		os.Exit(2)
	}
	if err == nil || !strings.Contains(err.Error(), "not a regular private file") {
		os.Exit(3)
	}
	if _, writeErr := fmt.Fprintln(os.Stdout, err); writeErr != nil {
		os.Exit(4)
	}
	os.Exit(0)
}
