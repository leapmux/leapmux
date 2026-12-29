package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContainmentMountBoundary(t *testing.T) {
	t.Parallel()
	require.NoError(t, checkMountPoint("/", "/"))
	require.Error(t, checkMountPoint("/", "/Volumes/Other"))
	require.Error(t, checkMountPoint("", ""))
	_, err := readCheckoutMounts(t.TempDir() + "/missing")
	require.Error(t, err)
}
