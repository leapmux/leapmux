package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func profileCaseAliases(t *testing.T, originalName, aliasName string) (string, string) {
	t.Helper()
	base := os.Getenv("LEAPMUX_TEST_EXT4_CASEFOLD_DIR")
	var directory string
	if base == "" {
		directory = t.TempDir()
	} else {
		var err error
		directory, err = os.MkdirTemp(base, "profile-")
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, os.RemoveAll(directory)) })
	}
	resolved, err := filepath.EvalSymlinks(directory)
	require.NoError(t, err)
	original := filepath.Join(resolved, originalName)
	alias := filepath.Join(resolved, aliasName)
	require.NoError(t, os.WriteFile(original, []byte("# reviewed startup file\n"), 0o600))
	info, err := testutil.StatByHandle(original)
	require.NoError(t, err)
	other, err := testutil.StatByHandle(alias)
	if base == "" && os.IsNotExist(err) {
		t.Skip("the test volume uses case-sensitive names")
	}
	require.NoError(t, err)
	require.True(t, os.SameFile(info, other))
	return original, alias
}

func confirmCasefoldedProfile(t *testing.T, host *Host, shell pb.SetupShell, path string) {
	t.Helper()
	review, err := host.ReviewProfile(t.Context(), shell, "", path)
	require.NoError(t, err)
	require.NoError(t, host.ConfirmProfile(t.Context(), review))
}

func TestReviewRequiresConsentForCasefoldedProfileAliases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX completion generator")
	}
	original, alias := profileCaseAliases(t, "config.nu", "Config.nu")
	preview := reviewCasefoldedProfiles(t, original, alias)
	var profiles []*pb.SetupChange
	for _, change := range preview.Changes {
		if change.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			profiles = append(profiles, change)
		}
	}
	require.Len(t, profiles, 1)
	assert.ElementsMatch(t, []string{original, alias}, profiles[0].Paths)
	assert.False(t, profiles[0].Actionable)
	assert.Contains(t, profiles[0].Summary, "The startup file is shared")
	assertFileBytes(t, original, "# reviewed startup file\n")
}

func TestUnverifiedCasefoldedAliasPreventsProfileWrite(t *testing.T) {
	if os.Getenv("LEAPMUX_TEST_EXT4_CASEFOLD_DIR") == "" {
		t.Skip("requires the disposable Linux casefold fixture")
	}
	original, alias := profileCaseAliases(t, "strasse.nu", "straße.nu")
	preview := reviewCasefoldedProfiles(t, original, alias)
	i := slices.IndexFunc(preview.Changes, func(change *pb.SetupChange) bool {
		return change.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE && slices.Contains(change.Paths, original)
	})
	require.NotEqual(t, -1, i)
	assert.False(t, preview.Changes[i].Actionable)
	assert.Contains(t, preview.Changes[i].Summary, "whether the startup filenames share an entry")
	assertFileBytes(t, original, "# reviewed startup file\n")
}

func reviewCasefoldedProfiles(t *testing.T, original, alias string) *pb.PreviewSetupResponse {
	t.Helper()
	host, account := fileTestHost(t)
	nu, zsh := filepath.Join(account.Home, "nu"), filepath.Join(account.Home, "zsh")
	testutil.WriteExecutable(t, nu, "#!/bin/sh\nexit 0\n")
	testutil.WriteExecutable(t, zsh, "#!/bin/sh\nexit 0\n")
	host.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{nu, zsh}, Default: nu}
	}
	confirmCasefoldedProfile(t, host, pb.SetupShell_SETUP_SHELL_NUSHELL, original)
	confirmCasefoldedProfile(t, host, pb.SetupShell_SETUP_SHELL_ZSH, alias)
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, inventory.InstalledShells, 2)
	var disabledID string
	for _, profile := range inventory.InstalledShells {
		require.True(t, profile.ProfileResolved)
		if profile.Shell == pb.SetupShell_SETUP_SHELL_ZSH {
			disabledID = profile.ProfileId
		}
	}
	require.NotEmpty(t, disabledID)
	intent := completionIntent(account)
	intent.Changes = []*pb.SetupChoice{{Key: profileKey(disabledID), Selected: false}}
	preview, err := host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	return preview
}

func TestProfileCaseAliasCannotBypassAnAdmittedUnit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX completion generator")
	}
	original, alias := profileCaseAliases(t, "config.nu", "Config.nu")
	identity, err := testutil.StatByHandle(original)
	require.NoError(t, err)
	host, account := fileTestHost(t)
	nu := filepath.Join(account.Home, "nu")
	testutil.WriteExecutable(t, nu, "#!/bin/sh\nexit 0\n")
	host.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{nu}, Default: nu}
	}
	confirmCasefoldedProfile(t, host, pb.SetupShell_SETUP_SHELL_NUSHELL, original)
	first, preview := reviewedRequest(t, host, completionIntent(account))
	admissions := 0
	host.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
		admissions++
		if admissions == 1 {
			return func() {}, nil
		}
		return nil, ErrReviewChanged
	}
	interrupted, err := host.Apply(t.Context(), first)
	require.NoError(t, err)
	host.config.AdmitUnit = nil
	require.Equal(t, 2, admissions)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, interrupted.Receipt.State)
	firstProfile := actionableProfileChange(t, preview, original)
	store, err := host.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	saved, err := store.load(first.OperationId)
	require.NoError(t, err)
	firstUnit := profileJournalUnit(t, saved, firstProfile.UnitId)
	require.Equal(t, pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD, firstUnit.ReservationState)

	confirmCasefoldedProfile(t, host, pb.SetupShell_SETUP_SHELL_NUSHELL, alias)
	second, preview := reviewedRequest(t, host, completionIntent(account))
	secondProfile := actionableProfileChange(t, preview, alias)
	require.NotEqual(t, firstProfile.UnitId, secondProfile.UnitId)
	require.Empty(t, second.Intent.Predecessors)
	_, err = host.Apply(t.Context(), second)
	require.NoError(t, err)
	saved, err = store.load(second.OperationId)
	require.NoError(t, err)
	secondUnit := profileJournalUnit(t, saved, secondProfile.UnitId)
	assert.Equal(t, pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED, secondUnit.ReservationState)
	assertFileBytes(t, alias, "# reviewed startup file\n")
	live, err := testutil.StatByHandle(alias)
	require.NoError(t, err)
	assert.True(t, os.SameFile(identity, live))
}

func actionableProfileChange(t *testing.T, preview *pb.PreviewSetupResponse, path string) *pb.SetupChange {
	t.Helper()
	i := slices.IndexFunc(preview.Changes, func(change *pb.SetupChange) bool {
		return change.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE && slices.Contains(change.Paths, path)
	})
	require.NotEqual(t, -1, i)
	require.True(t, preview.Changes[i].Actionable, preview.Changes[i].Summary)
	return preview.Changes[i]
}

func profileJournalUnit(t *testing.T, journal *pb.SetupJournal, unitID string) *pb.SetupJournalUnit {
	t.Helper()
	i := slices.IndexFunc(journal.Units, func(unit *pb.SetupJournalUnit) bool { return unit.UnitId == unitID })
	require.NotEqual(t, -1, i)
	return journal.Units[i]
}

func TestCasefoldedProfileAliasesStayPinnedWhileTheLeafIsCaptured(t *testing.T) {
	original, alias := profileCaseAliases(t, "config.nu", "Config.nu")
	parent, err := inspectParent(original)
	require.NoError(t, err)
	defer parent.close()
	directory, err := openReviewedDirectory(original, parent.ancestry)
	require.NoError(t, err)
	defer directory.parent.close()
	directory.profilePaths = []*pb.SetupProfilePath{
		{Path: original, ParentIdentity: parent.ancestry},
		{Path: alias, ParentIdentity: parent.ancestry},
	}
	require.NoError(t, directory.check())

	hardLink := filepath.Join(filepath.Dir(original), "other-profile")
	require.NoError(t, os.Link(original, hardLink))
	directory.profilePaths = append(directory.profilePaths, &pb.SetupProfilePath{Path: hardLink, ParentIdentity: parent.ancestry})
	assert.ErrorIs(t, directory.check(), ErrReviewChanged)
	directory.profilePaths = directory.profilePaths[:2]
	require.NoError(t, os.Remove(hardLink))

	capture := filepath.Join(filepath.Dir(original), "captured-profile")
	require.NoError(t, os.Rename(original, capture))
	require.NoFileExists(t, alias)
	require.NoError(t, directory.check())
	assertFileBytes(t, capture, "# reviewed startup file\n")
}
