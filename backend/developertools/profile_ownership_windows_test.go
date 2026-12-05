package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestConfirmedWindowsProfileAcceptsADefaultOwnedFileInAPrivateDirectory(t *testing.T) {
	private, err := useronly.MkdirTemp(t.TempDir(), "profile")
	require.NoError(t, err)
	path := filepath.Join(private, "profile.ps1")
	require.NoError(t, os.WriteFile(path, []byte("# local setting\n"), 0o600))
	parent, err := inspectParent(path)
	require.NoError(t, err)
	defer parent.close()
	leaf, err := confirmedProfileLeaf(parent)
	require.NoError(t, err)
	assert.NotEmpty(t, leaf.objectID)
}

func TestWindowsProfileOwnershipStillRequiresARestrictedWriteACL(t *testing.T) {
	user, err := useronly.CurrentUserSID()
	require.NoError(t, err)
	for _, tc := range []struct {
		name          string
		owner         string
		foreignAccess string
		reason        string
	}{
		{"account owner and read-only users", user, "FR", ""},
		{"account owner and writable users", user, "FW", "another account or group to write"},
		{"foreign owner and read-only users", "S-1-5-19", "FR", "owner differs from the current account"},
		{"installer owner and read-only users", "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", "FR", "system or administrator owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString("O:" + tc.owner + "D:P(A;;FA;;;" + user + ")(A;;" + tc.foreignAccess + ";;;BU)")
			require.NoError(t, err)
			err = checkProfileDescriptor(sd)
			if tc.reason == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.reason)
			}
		})
	}
}
