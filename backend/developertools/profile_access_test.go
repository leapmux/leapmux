package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSharedProfileGroupsByPhysicalParentAcrossAncestries(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, "config")
	original := []byte("# original\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))
	parent, err := inspectParent(path)
	require.NoError(t, err)
	defer parent.close()

	// Model two mount paths whose opened parent is the same directory.
	alias := *parent
	alias.ancestry = digestParts("alternate chain", parent.ancestry)
	firstKey, secondKey := startupParentEntryKey(parent), startupParentEntryKey(&alias)
	assert.Equal(t, firstKey, secondKey)
	first := &shellProfile{installation: &pb.SetupShellInstallation{ProfileId: "enabled", ProfileResolved: true, Edition: "Bash", ProfileScope: "login", Executable: "/bin/bash"}, loader: "loader"}
	second := &shellProfile{installation: &pb.SetupShellInstallation{ProfileId: "disabled", ProfileResolved: true, Edition: "Bash", ProfileScope: "interactive", Executable: "/bin/bash"}, loader: first.loader}
	groups := map[string][]*shellProfile{firstKey: {first}}
	groups[secondKey] = append(groups[secondKey], second)
	selected, err := keyID(profileKey(first.installation.ProfileId))
	require.NoError(t, err)
	observed, err := observeRegular(t.Context(), path, false)
	require.NoError(t, err)
	var store journalStore
	change, err := store.planProfile(t.Context(), &fileResource{
		row:      &pb.SetupResource{Path: path, Revision: observed.revision()},
		profiles: groups[firstKey],
		file:     observed,
	}, map[string]bool{selected: true}, false, nil)
	require.NoError(t, err)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, change.outcome)
	assert.False(t, change.review.Actionable)
	assert.Contains(t, change.review.Summary, "Bash login")
	assert.Contains(t, change.review.Summary, "Bash interactive")

	hardlink := filepath.Join(dir, "other")
	require.NoError(t, os.Link(path, hardlink))
	other, err := inspectParent(hardlink)
	require.NoError(t, err)
	defer other.close()
	assert.NotEqual(t, startupParentEntryKey(parent), startupParentEntryKey(other))

	first.installation.InteractiveProfile = path
	second.installation.InteractiveProfile = hardlink
	host, _ := newTestHost(t)
	scan := &inventory{
		reply:    &pb.InspectSetupResponse{},
		profiles: []shellProfile{*first, *second},
	}
	require.NoError(t, host.inspectFiles(t.Context(), scan, &pb.SetupAccountState{}))
	require.Len(t, scan.reply.Resources, 2)
	for _, row := range scan.reply.Resources {
		assert.Equal(t, pb.SetupState_SETUP_STATE_NEEDS_REVIEW, row.State)
		assert.Contains(t, row.Reason, "Multiple directory entries")
	}
}

func TestEntryNameRuleNormalize(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		rule entryNameRule
		in   string
		want string
		ok   bool
	}{
		{"exact keeps case", entryNamesExact, "Config.nu", "Config.nu", true},
		{"exact keeps empty", entryNamesExact, "", "", true},
		{"folded lowercases ASCII", entryNamesFolded, "Config.nu", "config.nu", true},
		{"folded lowercases Unicode", entryNamesFolded, "Édit.nu", "édit.nu", true},
		{"linux unicode folded lowercases ASCII", entryNamesLinuxUnicodeFolded, "Config.nu", "config.nu", true},
		{"linux unicode folded rejects non-ASCII", entryNamesLinuxUnicodeFolded, "straße.nu", "", false},
		{"unverified rejects entry", entryNamesUnverified, "config.nu", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.rule.normalize(tc.in)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}
