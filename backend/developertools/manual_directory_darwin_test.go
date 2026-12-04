package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMissingMacOSSystemCommandDirectoryCanBeReviewed(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	bin := filepath.Join(root, "bin")
	command := filepath.Join(bin, "leapmux")
	trust := func(path string) bool {
		return path == root || path == bin
	}
	initial, err := inspectSystemCommandDirectory(command, trust)
	require.NoError(t, err)
	assert.True(t, initial.missing)
	change := func() *plannedChange {
		return &plannedChange{
			review: &pb.SetupChange{Action: pb.SetupAction_SETUP_ACTION_INSTALL_COMMAND, Actionable: true},
			step:   &pb.SetupJournalStep{Path: command, StableSource: filepath.Join(root, "bundled CLI")},
		}
	}
	creation := change()
	planSystemCommand(creation, observedFile{}, initial, nil)
	assert.Equal(t, pb.SetupAction_SETUP_ACTION_MANUAL_STEP, creation.review.Action)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REINSPECT, creation.recovery)
	assert.Equal(t, "sudo mkdir -p "+quoteSh(bin), creation.manual)
	assert.NoDirExists(t, bin)
	require.NoError(t, os.Mkdir(bin, 0o700))
	fresh, err := inspectSystemCommandDirectory(command, trust)
	require.NoError(t, err)
	assert.False(t, fresh.missing)
	// The fixture uses an account-owned directory. Model the permission of
	// the real system directory to exercise the manual link plan.
	fresh.writable = false
	link := change()
	planSystemCommand(link, observedFile{}, fresh, nil)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK, link.recovery)
	assert.Equal(t, manualLinkCommand(link.step.StableSource, command), link.manual)
	require.NoError(t, os.Remove(bin))
	require.NoError(t, os.Symlink(root, bin))
	_, err = inspectSystemCommandDirectory(command, trust)
	assert.Error(t, err)
}
