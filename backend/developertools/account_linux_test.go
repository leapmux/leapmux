package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinuxInstallationIdentityUsesAValidFallback(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "machine-id")
	fallback := filepath.Join(dir, "dbus-machine-id")
	want := "bd928058-8de9-481d-8a43-23dce66f28c3"
	require.NoError(t, os.WriteFile(fallback, []byte(want+"\n"), 0o600))
	for _, initial := range []string{"missing", "blank", "malformed"} {
		t.Run(initial, func(t *testing.T) {
			switch initial {
			case "blank":
				require.NoError(t, os.WriteFile(primary, []byte(" \n"), 0o600))
			case "malformed":
				require.NoError(t, os.WriteFile(primary, []byte("uninitialized\n"), 0o600))
			}
			id, err := readLinuxInstallationIdentity(primary, fallback)
			assert.NoError(t, err)
			assert.Equal(t, want, id)
		})
	}
	require.NoError(t, os.WriteFile(fallback, nil, 0o600))
	_, err := readLinuxInstallationIdentity(primary, fallback)
	assert.Error(t, err)
}
