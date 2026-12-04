package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestMatchedExternalCommandIsReadyWithoutClaimingItsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX manual commands install symbolic links")
	}
	h, a := newTestHost(t)
	dir := filepath.Join(a.Home, ".local", "bin")
	require.NoError(t, os.MkdirAll(dir, 0700))
	h.config.CommandSource = filepath.Join(a.Home, "expected-cli")
	testutil.WriteExecutable(t, h.config.CommandSource, "reviewed program")
	other := filepath.Join(a.Home, "other-cli")
	testutil.WriteExecutable(t, other, "other program")
	h.config.Getenv = func(k string) string {
		if k == "PATH" {
			return dir
		}
		return ""
	}
	location := filepath.Join(dir, "lmx")
	for _, tc := range []struct {
		label, pointsAt string
		outcome         pb.SetupOutcome
	}{{"reviewed source", h.config.CommandSource, pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED}, {"different source", other, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW}, {"rewritten target", filepath.Dir(h.config.CommandSource) + "/./" + filepath.Base(h.config.CommandSource), pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW}} {
		t.Run(tc.label, func(t *testing.T) {
			require.NoError(t, os.Symlink(tc.pointsAt, location))
			t.Cleanup(func() { require.NoError(t, os.Remove(location)) })
			status, err := h.Inspect(t.Context(), nil)
			require.NoError(t, err)
			target := ""
			for _, r := range status.Resources {
				if r.Path == location {
					target = r.Id
					assert.Equal(t, pb.SetupState_SETUP_STATE_UNMANAGED, r.State)
				}
			}
			require.NotEmpty(t, target)
			preview, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}})
			require.NoError(t, err)
			for _, c := range preview.Changes {
				if c.ResourceId == target {
					assert.False(t, c.Actionable)
					assert.Equal(t, tc.outcome, c.Outcome)
					return
				}
			}
			t.Fatal("preview omitted the reviewed command path")
		})
	}
}

func TestManualConfirmationResolvesOnlyTheMatchingParentItem(t *testing.T) {
	h, a := newTestHost(t)
	s, err := h.journalStore(t.Context(), a.destinationID())
	require.NoError(t, err)
	parent := s.newJournal(uuid.NewString(), 1)
	parent.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: parent.Receipt.OperationId, Intent: &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE}}}
	parent.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
	item := &pb.SetupResultItem{Action: pb.SetupAction_SETUP_ACTION_MANUAL_STEP, Outcome: pb.SetupOutcome_SETUP_OUTCOME_NEEDS_PERMISSION, NextAction: pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK, ResourceId: "lmx", ExpectedRevision: "lmx-revision", ManualCommand: "reviewed manual step"}
	sibling := proto.CloneOf(item)
	sibling.ResourceId = "leapmux"
	sibling.ExpectedRevision = "sibling-revision"
	parent.Receipt.Items = []*pb.SetupResultItem{item, sibling}
	child := s.newJournal(uuid.NewString(), 2)
	child.Input = &pb.SetupJournal_Verification{Verification: &pb.VerifySetupRequest{OperationId: child.Receipt.OperationId, ParentOperationId: parent.Receipt.OperationId, ResourceId: item.ResourceId, ResourceRevision: item.ExpectedRevision}}
	child.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
	child.Receipt.Items = []*pb.SetupResultItem{{ResourceId: item.ResourceId, Outcome: pb.SetupOutcome_SETUP_OUTCOME_APPLIED, VerifiedRevision: item.ExpectedRevision}}
	require.NoError(t, withAccountLock(t.Context(), a, func() error {
		if err := s.save(parent, true); err != nil {
			return err
		}
		return s.save(child, true)
	}))
	out, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: parent.Receipt.OperationId})
	require.NoError(t, err)
	actual := out.Receipt.Items[0]
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, actual.Outcome)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, actual.NextAction)
	assert.Equal(t, item.ExpectedRevision, actual.VerifiedRevision)
	assert.Empty(t, actual.ManualCommand)
	assert.True(t, proto.Equal(sibling, out.Receipt.Items[1]))
	original, err := s.load(parent.Receipt.OperationId)
	require.NoError(t, err)
	assert.True(t, proto.Equal(item, original.Receipt.Items[0]))
}

func TestCommandSourceProofRetainsFileAndParentEvidence(t *testing.T) {
	f := observedFile{identity: fileIdentity{object: "object", links: 1}, digest: "digest", mode: 0755, access: "access", ancestor: "parent"}
	for _, tc := range []struct {
		name   string
		change func(*observedFile)
	}{
		{"replace file", func(o *observedFile) { o.identity.object = "replacement" }},
		{"edit contents", func(o *observedFile) { o.digest = "different" }},
		{"change mode", func(o *observedFile) { o.mode = 0700 }},
		{"change access controls", func(o *observedFile) { o.access = "different" }},
		{"replace ancestor", func(o *observedFile) { o.ancestor = "new-parent" }},
		{"remove source", func(o *observedFile) { o.missing = "source" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := f
			tc.change(&changed)
			assert.NotEqual(t, f.commandSourceRevision(), changed.commandSourceRevision())
		})
	}
	linked := f
	linked.identity.links++
	assert.NotEqual(t, f.revision(), linked.revision())
	if runtime.GOOS == "windows" {
		assert.Equal(t, f.commandSourceRevision(), linked.commandSourceRevision())
	} else {
		assert.NotEqual(t, f.commandSourceRevision(), linked.commandSourceRevision())
	}
}

func TestManualConfirmationReportsManualLinkFailure(t *testing.T) {
	h, account := newTestHost(t)
	store, err := h.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	parent := store.newJournal(uuid.NewString(), 1)
	parent.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: parent.Receipt.OperationId}}
	parent.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
	item := &pb.SetupResultItem{
		ChangeId: "manual-command", ResourceId: "manual-command", ExpectedRevision: "reviewed",
		Action: pb.SetupAction_SETUP_ACTION_MANUAL_STEP, NextAction: pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK,
	}
	parent.Receipt.Items = []*pb.SetupResultItem{item}
	require.NoError(t, store.save(parent, true))
	h.verifySpelling = func(context.Context, *Host, Account, shellVerification, string) error {
		t.Fatal("the manual command started a shell probe")
		return nil
	}
	result, err := h.Verify(t.Context(), &pb.VerifySetupRequest{
		OperationId: uuid.NewString(), DestinationId: account.destinationID(), ParentOperationId: parent.Receipt.OperationId, RecoveryScopeId: parent.Receipt.RecoveryScopeId,
		ResourceId: item.ResourceId, ResourceRevision: item.ExpectedRevision,
	})
	require.NoError(t, err)
	require.Len(t, result.Receipt.Items, 1)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, result.Receipt.Items[0].Outcome)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REINSPECT, result.Receipt.Items[0].NextAction)
	assert.Contains(t, result.Receipt.Items[0].Detail, "manual command link")
	assert.NotContains(t, result.Receipt.Items[0].Detail, "shell")
}
