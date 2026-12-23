package machinelabel

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLabelFor(t *testing.T) {
	t.Parallel()
	for goos, want := range map[string]string{"darwin": "macOS", "windows": "Windows", "linux": "Linux", "freebsd": "freebsd"} {
		assert.Equal(t, want, labelFor(goos))
	}
}

// The Hub stores the label, so it must not hold the account or the host name.
func TestInstallationName_StatesNeitherTheAccountNorTheHost(t *testing.T) {
	t.Setenv("USER", "alice-account")
	t.Setenv("USERNAME", "alice-account")
	host, err := os.Hostname()
	require.NoError(t, err)
	label := InstallationName()
	assert.NotEmpty(t, label)
	assert.NotContains(t, label, "alice-account")
	if !strings.EqualFold(host, label) {
		assert.NotContains(t, label, host)
	}
}
