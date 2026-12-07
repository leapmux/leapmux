//go:build windows

package developertools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_WindowsLockedRenameAside(t *testing.T) {
	h, a := newTestHost(t)
	src1 := filepath.Join(a.Home, "leapmux-v1.exe")
	src2 := filepath.Join(a.Home, "leapmux-v2.exe")
	testutil.WriteExecutable(t, src1, "version 1 binary")
	testutil.WriteExecutable(t, src2, "version 2 binary")
	h.cfg.CommandSource = src1

	on := true
	_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)

	binDir := userCommandDir(a)
	leapmuxPath := filepath.Join(binDir, commandFilename("leapmux"))

	// Hold an open handle to simulate a running binary during upgrade.
	locked, err := os.Open(leapmuxPath)
	require.NoError(t, err)

	h.cfg.CommandSource = src2
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)
	got, err := os.ReadFile(leapmuxPath)
	require.NoError(t, err)
	assert.Equal(t, "version 2 binary", string(got))
	require.NoError(t, locked.Close())

	// Next run sweeps the .*-old-*.exe file.
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)
	entries, err := os.ReadDir(binDir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.Contains(e.Name(), "-old-"), "stale rename-aside file %s must be swept", e.Name())
	}

	// Self-uninstall while locked renames aside cleanly.
	locked2, err := os.Open(leapmuxPath)
	require.NoError(t, err)
	off := false
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.NoFileExists(t, leapmuxPath)
	require.NoError(t, locked2.Close())
	sweepOldWindowsBinaries(binDir)
}
