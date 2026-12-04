package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestLinuxXFSDirectoryEntryIdentity(t *testing.T) {
	fixture := os.Getenv("LEAPMUX_TEST_XFS_ROOT")
	if fixture == "" {
		t.Skip("requires the disposable Linux XFS fixture")
	}
	dir, err := os.Open(fixture)
	require.NoError(t, err)
	defer func() { _ = dir.Close() }()
	var volume unix.Statfs_t
	require.NoError(t, unix.Fstatfs(int(dir.Fd()), &volume))
	require.EqualValues(t, unix.XFS_SUPER_MAGIC, volume.Type)

	original := filepath.Join(fixture, "config.nu")
	alias := filepath.Join(fixture, "Config.nu")
	other := filepath.Join(fixture, "hardlink.nu")
	require.NoError(t, os.WriteFile(original, []byte("fixture"), 0o600))
	require.NoError(t, os.Link(original, other))
	first, err := os.Stat(original)
	require.NoError(t, err)
	links, err := os.Stat(other)
	require.NoError(t, err)
	require.True(t, os.SameFile(first, links))

	// Exercise the comparison on the open directory before Setup verifies
	// inode birth times. Some legacy ASCII-CI volumes omit birth times.
	key := func(path string) string {
		return startupParentEntryKey(&inspectedParent{dir: dir, objectID: "XFS fixture", remaining: []string{filepath.Base(path)}})
	}
	require.NotEmpty(t, key(original))
	require.NotEmpty(t, key(alias))
	require.NotEmpty(t, key(other))
	assert.NotEqual(t, key(original), key(other))
	if os.Getenv("LEAPMUX_TEST_XFS_ASCII_CI") == "1" {
		diskAlias, err := os.Stat(alias)
		require.NoError(t, err)
		require.True(t, os.SameFile(first, diskAlias))
		assert.Equal(t, key(original), key(alias))
		assert.Equal(t, key("édit.nu"), key("éDIT.NU"))
		assert.NotEqual(t, key("édit.nu"), key("Édit.nu"))
	} else {
		require.NoFileExists(t, alias)
		assert.NotEqual(t, key(original), key(alias))
		require.NoError(t, os.WriteFile(alias, []byte("distinct entry"), 0o600))
		independent, err := os.Stat(alias)
		require.NoError(t, err)
		assert.False(t, os.SameFile(first, independent))
	}
}

func TestLinuxXFSGeometryRespectsASCIIModeAndUnreadableGeometry(t *testing.T) {
	parent := &inspectedParent{objectID: "pinned directory"}
	for _, scenario := range []struct {
		description string
		rule        entryNameRule
		first       string
		second      string
		matches     bool
	}{
		{"ordinary geometry", xfsGeometryV1{flags: 1 << 15}.entryNameRule(), "config.nu", "Config.nu", false},
		{"ASCII-CI geometry", xfsGeometryV1{flags: 1<<15 | 1<<12}.entryNameRule(), "config.nu", "Config.nu", true},
		{"ASCII-CI preserves non-ASCII", xfsGeometryV1{flags: 1 << 12}.entryNameRule(), "édit.nu", "Édit.nu", false},
		{"ASCII-CI folds letters beside Unicode", xfsGeometryV1{flags: 1 << 12}.entryNameRule(), "édit.nu", "éDIT.NU", true},
	} {
		t.Run(scenario.description, func(t *testing.T) {
			parent.remaining = []string{scenario.first}
			first := startupEntryKeyWithRule(parent, scenario.rule)
			parent.remaining = []string{scenario.second}
			second := startupEntryKeyWithRule(parent, scenario.rule)
			require.NotEmpty(t, first)
			require.NotEmpty(t, second)
			assert.Equal(t, scenario.matches, first == second)
		})
	}

	rule := xfsStartupEntryNameRule(-1)
	parent.remaining = []string{"config.nu"}
	assert.Empty(t, startupEntryKeyWithRule(parent, rule))
	parent.remaining = []string{"4567.89"}
	assert.Equal(t, startupEntryKeyWithRule(parent, entryNamesExact), startupEntryKeyWithRule(parent, rule))
}
