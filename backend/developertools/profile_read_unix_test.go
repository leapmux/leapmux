//go:build darwin || linux

package developertools

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManagedProfileRepairRequiresTheFileReadGrant(t *testing.T) {
	host, account := fileTestHost(t)
	profile := filepath.Join(account.Home, ".zshrc")
	require.NoError(t, os.WriteFile(profile, []byte("compinit\n"), 0o600))
	request, _ := reviewedRequest(t, host, completionIntent(account))
	_, err := host.Apply(t.Context(), request)
	require.NoError(t, err)
	installed, err := os.ReadFile(profile)
	require.NoError(t, err)
	edited := bytes.Replace(installed, []byte(profileBegin+"\n"), []byte(profileBegin+"\n# local setting\n"), 1)
	require.NotEqual(t, installed, edited)
	require.NoError(t, os.WriteFile(profile, edited, 0o600))

	host.config.WorkerID = "worker"
	owner := Principal{Kind: "worker", AuthorityID: "hub", WorkerID: "worker", UserID: "owner", PolicyOwnerID: "owner"}
	limited := host.ForPrincipal(owner)
	inventory, err := limited.Inspect(t.Context(), nil)
	require.NoError(t, err)
	index := slices.IndexFunc(inventory.Resources, func(row *pb.SetupResource) bool { return row.Path == profile })
	require.NotEqual(t, -1, index)
	row := inventory.Resources[index]
	intent := &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Repairs: []*pb.SetupRepair{{ResourceId: row.Id, Revision: row.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}},
	}
	preview, err := limited.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorIs(t, err, ErrFileReadRequired)
	require.Nil(t, preview)

	owner.CanReadFiles = true
	granted := host.ForPrincipal(owner)
	request, preview = reviewedRequest(t, granted, intent)
	require.Len(t, preview.Changes, 1)
	assert.Contains(t, preview.Changes[0].Diff, "-# local setting")
	_, err = limited.Apply(t.Context(), request)
	require.ErrorIs(t, err, ErrFileReadRequired)
	assertFileBytes(t, profile, string(edited))
	result, err := granted.Apply(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, result.Receipt.Items, 1)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, result.Receipt.Items[0].Outcome)
	assertFileBytes(t, result.Receipt.Items[0].BackupPath, string(edited))
}

func TestOversizedProfileLeavesUnrelatedChoicesAvailable(t *testing.T) {
	host, account := fileTestHost(t)
	path := filepath.Join(account.Home, ".zshrc")
	file, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, file.Truncate(maxSetupText+1))
	require.NoError(t, file.Close())
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	var row *pb.SetupResource
	for _, r := range inventory.Resources {
		if r.Path == path {
			row = r
			break
		}
	}
	require.NotNil(t, row)
	assert.Equal(t, pb.SetupState_SETUP_STATE_NEEDS_REVIEW, row.State)
	assert.Contains(t, row.Reason, "preview limit")
	_, err = verificationFileEvidence(t.Context(), path, nil, nil)
	require.ErrorContains(t, err, "preview limit")
	req, _ := reviewedRequest(t, host, &pb.SetupIntent{DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}})
	result, err := host.Apply(t.Context(), req)
	require.NoError(t, err)
	require.NotEmpty(t, result.Receipt.Items)
	stat, err := os.Stat(path)
	require.NoError(t, err)
	assert.EqualValues(t, maxSetupText+1, stat.Size())
}

func TestManualProfilePreviewProtectsLocallyEditedBlock(t *testing.T) {
	host, account := fileTestHost(t)
	path := filepath.Join(account.Home, ".zshrc")
	require.NoError(t, os.WriteFile(path, []byte("compinit\n"), 0o600))
	req, _ := reviewedRequest(t, host, completionIntent(account))
	_, err := host.Apply(t.Context(), req)
	require.NoError(t, err)
	installed, err := os.ReadFile(path)
	require.NoError(t, err)
	edited := bytes.Replace(installed, []byte(profileBegin+"\n"), []byte(profileBegin+"\n# private edit\n"), 1)
	require.NotEqual(t, installed, edited)
	require.NoError(t, os.WriteFile(path, edited, 0o600))
	accountState, err := readAccountState(account)
	require.NoError(t, err)
	scan, err := host.newInventory(t.Context(), account, accountState)
	require.NoError(t, err)
	var resource *fileResource
	for _, r := range scan.files {
		if r.row.Path == path {
			resource = r
			break
		}
	}
	require.NotNil(t, resource)
	require.NotEmpty(t, resource.profiles)
	store, err := host.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	change := fileChange(resource, pb.SetupAction_SETUP_ACTION_EDIT_PROFILE, "Review the startup file.")
	store.principal.CanReadFiles = false
	require.ErrorIs(t, store.planManualProfile(t.Context(), change, resource, *resource.profiles[0], false, true), ErrFileReadRequired)
	assert.Empty(t, change.review.Diff)
	store.principal.CanReadFiles = true
	require.NoError(t, store.planManualProfile(t.Context(), change, resource, *resource.profiles[0], false, true))
	assert.Contains(t, change.review.Diff, "-# private edit")
	assert.False(t, change.review.Actionable)
	assertFileBytes(t, path, string(edited))
}
