package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStaleManualLinkRequiresAFreshCommandReview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX link")
	}
	h, account := fileTestHost(t)
	bin := filepath.Join(account.Home, ".local", "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	path := filepath.Join(bin, "leapmux")
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return bin
		}
		return ""
	}
	source := h.config.CommandSource
	observation, err := observeRegular(t.Context(), path, false)
	require.NoError(t, err)
	src, err := observeRegular(t.Context(), source, false)
	require.NoError(t, err)
	store, err := h.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	intent := &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS},
	}
	op := uuid.NewString()
	parent := store.newJournal(op, 1)
	parent.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: op, Intent: intent}}
	parent.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
	step := &pb.SetupJournalStep{Operation: pb.SetupStepOperation_SETUP_STEP_OPERATION_RECORD_MANUAL_STEP, ChangeId: "operator-link", Path: path, ParentIdentity: observation.ancestor, StableSource: source, SourceRevision: src.commandSourceRevision()}
	resourceID := digestParts("command", pb.SetupDirectory_SETUP_DIRECTORY_USER.String(), "leapmux")
	item := &pb.SetupResultItem{
		ChangeId: step.ChangeId, ResourceId: resourceID, Key: directoryKey(pb.SetupDirectory_SETUP_DIRECTORY_USER),
		Action: pb.SetupAction_SETUP_ACTION_MANUAL_STEP, NextAction: pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK,
		Paths: []string{path}, ExpectedRevision: manualLinkRevision(path, step.ParentIdentity, source, step.SourceRevision),
	}
	parent.Steps = []*pb.SetupJournalStep{step}
	parent.Receipt.Items = []*pb.SetupResultItem{item}
	require.NoError(t, store.save(parent, true))
	h.verifyManualLink = func(ctx context.Context, saved *pb.SetupJournal, manual *pb.SetupResultItem) error {
		return confirmManualEntry(ctx, saved.Steps[0], manual)
	}
	verify := func() *pb.VerifySetupResponse {
		t.Helper()
		result, err := h.Verify(t.Context(), &pb.VerifySetupRequest{
			OperationId: uuid.NewString(), DestinationId: account.destinationID(), ParentOperationId: op,
			ResourceId: resourceID, ResourceRevision: item.ExpectedRevision, RecoveryScopeId: parent.Receipt.RecoveryScopeId,
		})
		require.NoError(t, err)
		return result
	}
	missing := verify()
	require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_VERIFY, missing.Receipt.Items[0].NextAction)
	replaceWithSameBytes(t, source)
	require.NoError(t, os.Symlink(source, path))
	stale := verify()
	require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REINSPECT, stale.Receipt.Items[0].NextAction)
	assert.Empty(t, stale.Receipt.Items[0].VerifiedRevision)
	assert.Equal(t, pb.SetupDirectory_SETUP_DIRECTORY_USER, stale.Receipt.Items[0].Key.GetCliDirectory())

	reviewed, preview := reviewedRequest(t, h, intent)
	assert.Contains(t, preview.Changes[0].Summary, "current")
	result, err := h.Apply(t.Context(), reviewed)
	require.NoError(t, err)
	require.NotNil(t, result.Receipt)
	old, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: op})
	require.NoError(t, err)
	require.Len(t, old.Receipt.Items, 1)
	assert.Equal(t, reviewed.OperationId, old.Receipt.Items[0].SuccessorOperationId)
	assert.Zero(t, old.Receipt.Items[0].NextAction)
	assert.Empty(t, old.Receipt.Items[0].VerifiedRevision)
}
