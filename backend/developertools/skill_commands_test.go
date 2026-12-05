package developertools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalSkillUninstallCarriesRemovalModeIntoRecovery(t *testing.T) {
	host, account := newTestHost(t)
	dir := filepath.Join(account.Home, "custom-skills")
	names := []string{"leapmux-review"}
	labels := []string{"custom"}
	_, err := host.LocalSkills(t.Context(), []string{dir}, labels, names, false, false, false)
	require.NoError(t, err)
	stop := stopSkillCommandAfterAdmission(host)
	receipt, err := host.LocalSkills(t.Context(), []string{dir}, labels, names, true, false, false)
	require.NoError(t, err)
	stop()
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, receipt.State)
	require.Equal(t, pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS, receipt.RequestedMode)
	path := filepath.Join(dir, names[0], "SKILL.md")
	item := findHeldSkillItem(t, receipt, path)
	fresh, review := reviewedRequest(t, host, skillCommandRecoveryIntent(receipt, item))
	assert.True(t, slices.ContainsFunc(review.Changes, func(change *pb.SetupChange) bool {
		return change.Actionable && change.Action == pb.SetupAction_SETUP_ACTION_REMOVE_OWNED && slices.Contains(change.Paths, path)
	}))
	result, err := host.Apply(t.Context(), fresh)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, result.Receipt.State)
	assert.NoFileExists(t, path)
}

func TestWorkerSkillUninstallKeepsThePolicyBehindHeldRemovals(t *testing.T) {
	host, account := boundSkillHost(t)
	const name = "leapmux-review"
	_, _, err := host.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AddSkills: []string{name}}, false)
	require.NoError(t, err)
	stop := stopSkillCommandAfterAdmission(host)
	_, _, err = host.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{RemoveSkills: []string{name}}, false)
	stop()
	require.ErrorContains(t, err, "the requested skill operation did not start")
	receipt := findInterruptedSkillCommand(t, host, account)
	require.Equal(t, pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS, receipt.RequestedMode)
	path := filepath.Join(account.Home, ".agents", "skills", name, "SKILL.md")
	file := findHeldSkillItem(t, receipt, path)
	policyIndex := slices.IndexFunc(receipt.Items, func(item *pb.SetupResultItem) bool { return item.Key.GetStartupUpdates() != nil })
	require.NotEqual(t, -1, policyIndex)
	policy := receipt.Items[policyIndex]
	require.True(t, policy.CanSupersede)
	policyIntent := skillCommandRecoveryIntent(receipt, policy)
	view, err := host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: policyIntent})
	require.NoError(t, err)
	assert.Empty(t, view.ReviewDigest, "policy cannot apply before the held file removal")
	fresh, _ := reviewedRequest(t, host, skillCommandRecoveryIntent(receipt, file))
	_, err = host.Apply(t.Context(), fresh)
	require.NoError(t, err)
	assert.NoFileExists(t, path)
	remaining, _ := reviewedRequest(t, host, policyIntent)
	_, err = host.Apply(t.Context(), remaining)
	require.NoError(t, err)
	state, err := skills.LoadWorkerState(host.config.PolicyDirectory)
	require.NoError(t, err)
	assert.False(t, state.Enrolls(skills.TargetAgents, name))
}

func TestMixedWorkerSkillReviewRefusesToInstallAPendingRemoval(t *testing.T) {
	host, account := boundSkillHost(t)
	const name = "leapmux-review"
	_, _, err := host.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AddSkills: []string{name}}, false)
	require.NoError(t, err)
	stop := stopSkillCommandAfterAdmission(host)
	_, _, err = host.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{
		AddSkills: []string{"leapmux"}, RemoveSkills: []string{name},
	}, false)
	stop()
	require.ErrorContains(t, err, "the requested skill operation did not start")
	receipt := findInterruptedSkillCommand(t, host, account)
	require.Equal(t, pb.SetupMode_SETUP_MODE_CONFIGURE, receipt.RequestedMode)
	path := filepath.Join(account.Home, ".agents", "skills", name, "SKILL.md")
	item := findHeldSkillItem(t, receipt, path)
	require.NoError(t, os.Remove(path))
	status, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	index := slices.IndexFunc(status.Resources, func(row *pb.SetupResource) bool { return row.Id == item.ResourceId })
	require.NotEqual(t, -1, index)
	resource := status.Resources[index]
	intent := skillCommandRecoveryIntent(receipt, item)
	intent.Repairs = []*pb.SetupRepair{{
		ResourceId: item.ResourceId, Revision: resource.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE,
	}}
	_, err = host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorContains(t, err, "this interrupted operation was removing the reviewed skill file")
	assert.NoFileExists(t, path)
}

func stopSkillCommandAfterAdmission(host *Host) func() {
	calls := 0
	host.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
		calls++
		if calls > 1 {
			return nil, ErrReviewChanged
		}
		return func() {}, nil
	}
	return func() { host.config.AdmitUnit = nil }
}

func findInterruptedSkillCommand(t *testing.T, host *Host, account Account) *pb.SetupReceipt {
	t.Helper()
	history, err := host.ListResults(t.Context(), &pb.ListSetupResultsRequest{DestinationId: account.destinationID()})
	require.NoError(t, err)
	index := slices.IndexFunc(history.Results, func(summary *pb.SetupResultSummary) bool {
		return summary.State == pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED
	})
	require.NotEqual(t, -1, index)
	result, err := host.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: history.Results[index].OperationId})
	require.NoError(t, err)
	return result.Receipt
}

func findHeldSkillItem(t *testing.T, receipt *pb.SetupReceipt, path string) *pb.SetupResultItem {
	t.Helper()
	index := slices.IndexFunc(receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.CanSupersede && slices.Contains(item.Paths, path)
	})
	require.NotEqual(t, -1, index)
	return receipt.Items[index]
}

func skillCommandRecoveryIntent(receipt *pb.SetupReceipt, item *pb.SetupResultItem) *pb.SetupIntent {
	return &pb.SetupIntent{DestinationId: receipt.DestinationId, Mode: receipt.RequestedMode, Predecessors: []*pb.SetupPredecessor{{
		OperationId: receipt.OperationId, UnitId: item.UnitId, JournalRevision: receipt.JournalRevision,
	}}}
}
