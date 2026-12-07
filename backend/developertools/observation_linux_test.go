package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestLinuxLocalSkillVolumeAndPublicationVolume(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	child := filepath.Join(root, "sub")
	require.NoError(t, os.Mkdir(child, 0o700))

	rootDir, err := os.Open(root)
	require.NoError(t, err)
	defer func() { _ = rootDir.Close() }()

	childDir, err := os.Open(child)
	require.NoError(t, err)
	defer func() { _ = childDir.Close() }()

	assert.True(t, localSkillVolume(rootDir))
	assert.True(t, localSkillVolume(childDir))

	rootVol, err := publicationVolume(rootDir)
	require.NoError(t, err)
	require.NotEmpty(t, rootVol)
	childVol, err := publicationVolume(childDir)
	require.NoError(t, err)
	assert.Equal(t, rootVol, childVol)

	closedDir, err := os.Open(root)
	require.NoError(t, err)
	require.NoError(t, closedDir.Close())

	assert.False(t, localSkillVolume(closedDir))
	_, err = publicationVolume(closedDir)
	require.Error(t, err)
}

func TestLinuxEntryNameRuleClassification(t *testing.T) {
	t.Parallel()
	const linuxCasefoldFlag = 0x40000000 // FS_CASEFOLD_FL

	assert.Equal(t, entryNamesExact, linuxEntryNameRule(0, nil))
	assert.Equal(t, entryNamesExact, linuxEntryNameRule(0x10, nil))
	assert.Equal(t, entryNamesLinuxUnicodeFolded, linuxEntryNameRule(linuxCasefoldFlag, nil))
	assert.Equal(t, entryNamesLinuxUnicodeFolded, linuxEntryNameRule(linuxCasefoldFlag|0x10, nil))
	assert.Equal(t, entryNamesExact, linuxEntryNameRule(0, unix.ENOTTY))
	assert.Equal(t, entryNamesExact, linuxEntryNameRule(linuxCasefoldFlag, unix.ENOTTY))
	assert.Equal(t, entryNamesExact, linuxEntryNameRule(0, unix.EOPNOTSUPP))
	assert.Equal(t, entryNamesUnverified, linuxEntryNameRule(0, unix.EACCES))
	assert.Equal(t, entryNamesUnverified, linuxEntryNameRule(0, unix.EBADF))

	closedDir, err := os.Open(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, closedDir.Close())
	assert.Equal(t, entryNamesUnverified, startupEntryNameRule(closedDir))
}
