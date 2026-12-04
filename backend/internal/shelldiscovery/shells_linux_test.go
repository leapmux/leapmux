package shelldiscovery

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinuxDefaultShellUsesTheNSSAccountRecord(t *testing.T) {
	dir := t.TempDir()
	fallback := filepath.Join(dir, "passwd")
	require.NoError(t, os.WriteFile(fallback, []byte("local:x:2400:2400::/home/local:/bin/sh\n"), 0o600))
	lookup := func() ([]byte, error) {
		return []byte("remote:x:2401:2401::/home/remote:/bin/bash\n"), nil
	}
	login, found := lookupLinuxLogin("2401", fallback, lookup)
	require.True(t, found)
	assert.Equal(t, LinuxLogin{Name: "remote", UID: "2401", Home: "/home/remote", Shell: "/bin/bash"}, login)
	assert.Equal(t, "/bin/bash", discover([]string{login.Shell}, nil, nil).Default)
	local, found := lookupLinuxLogin("2400", fallback, lookup)
	require.True(t, found)
	assert.Equal(t, "/bin/sh", local.Shell)
}
