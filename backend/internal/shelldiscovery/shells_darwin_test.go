package shelldiscovery

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirectoryServicesPreservesSpacesInTheDefaultShell(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Custom Shells")
	require.NoError(t, os.Mkdir(dir, 0o700))
	shell := filepath.Join(dir, "zsh")
	testutil.WriteExecutable(t, shell, "shell fixture")
	for _, out := range []string{"UserShell:\n " + shell + "\n", "UserShell: " + shell + "\n"} {
		path := parseDirectoryServicesShell([]byte(out))
		result := discover([]string{path}, nil, nil)
		assert.Equal(t, shell, result.Default)
	}
}
