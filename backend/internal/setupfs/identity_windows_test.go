package setupfs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestNTFSIdentityFollowsTheFileAcrossCreationTimeChanges(t *testing.T) {
	// NTFS reported these values on either side of publishing one staged file.
	staged := windows.ByHandleFileInformation{
		VolumeSerialNumber: 1289416398, FileIndexHigh: 2621440, FileIndexLow: 1713787,
		NumberOfLinks: 1, CreationTime: windows.Filetime{HighDateTime: 31294404, LowDateTime: 349281400},
	}
	published := staged
	published.CreationTime.LowDateTime = 346517213
	before, err := windowsIdentity(staged, "NTFS")
	require.NoError(t, err)
	after, err := windowsIdentity(published, "NTFS")
	require.NoError(t, err)
	assert.Equal(t, before, after)

	// A different record generation with the same timestamps is a different file.
	replacement := published
	replacement.FileIndexHigh += 1 << 16
	other, err := windowsIdentity(replacement, "NTFS")
	require.NoError(t, err)
	assert.NotEqual(t, after.Object, other.Object)
	replacement = published
	replacement.VolumeSerialNumber++
	other, err = windowsIdentity(replacement, "NTFS")
	require.NoError(t, err)
	assert.NotEqual(t, after.Object, other.Object)

	_, err = windowsIdentity(windows.ByHandleFileInformation{CreationTime: staged.CreationTime}, "NTFS")
	require.Error(t, err)
	before, err = windowsIdentity(staged, "other filesystem")
	require.NoError(t, err)
	after, err = windowsIdentity(published, "other filesystem")
	require.NoError(t, err)
	assert.NotEqual(t, before.Object, after.Object)
}
