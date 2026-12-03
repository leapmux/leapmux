package developertools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func fileTestHost(t *testing.T) (*Host, Account) {
	t.Helper()
	h, a := newTestHost(t)
	src := filepath.Join(a.Home, commandFilename("bundled-cli"))
	testutil.WriteExecutable(t, src, "#!/bin/sh\ncase \"$1\" in --version) echo "+quoteSh(version.Format())+";; completion) printf 'completion for %s\\n' \"$2\";; esac\n")
	h.config.Generator = src
	h.config.CommandSource = src
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/zsh"}, Default: "/bin/zsh"}
	}
	return h, a
}

func reviewedRequest(t *testing.T, h *Host, intent *pb.SetupIntent) (*pb.ApplySetupRequest, *pb.PreviewSetupResponse) {
	t.Helper()
	r, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	approvals, err := approvedChanges(r.Changes)
	require.NoError(t, err)
	require.NotEmpty(t, approvals)
	return &pb.ApplySetupRequest{OperationId: uuid.NewString(), Intent: intent, Approved: approvals, ReviewDigest: r.ReviewDigest}, r
}

func TestApplyLeavesAnExactBackupAndReplaysAfterRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture generator uses a POSIX shell")
	}
	h, a := fileTestHost(t)
	profile := filepath.Join(a.Home, ".zshrc")
	original := "export SECRET=private-test-value\ncompinit\n"
	require.NoError(t, os.WriteFile(profile, []byte(original), 0o640))
	req, preview := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS, pb.SetupTool_SETUP_TOOL_COMPLETION}})
	for _, entry := range preview.Changes {
		assert.NotContains(t, entry.Diff, "private-test-value")
	}
	assert.NoDirExists(t, a.stateRoot())
	out, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, out.Receipt.State)
	for _, entry := range out.Receipt.Items {
		require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, entry.Outcome, "%s: %s", entry.Paths, entry.Detail)
		if entry.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			backup, err := os.ReadFile(entry.BackupPath)
			require.NoError(t, err)
			assert.Equal(t, original, string(backup))
			assert.FileExists(t, entry.BackupPath+".metadata")
		}
	}
	for _, name := range []string{"leapmux", "lmx"} {
		target, err := os.Readlink(filepath.Join(a.Home, ".local", "bin", name))
		require.NoError(t, err)
		assert.Equal(t, h.config.CommandSource, target)
	}
	content, err := os.ReadFile(filepath.Join(a.Home, ".zsh", "completions", "_leapmux"))
	require.NoError(t, err)
	assert.Equal(t, "completion for zsh\n", string(content))
	content, err = os.ReadFile(profile)
	require.NoError(t, err)
	assert.Less(t, strings.Index(string(content), "fpath="), strings.Index(string(content), "\ncompinit\n"))
	info, err := os.Stat(profile)
	require.NoError(t, err)
	assert.EqualValues(t, 0o640, info.Mode().Perm())
	again, err := New(h.config).Apply(t.Context(), req)
	require.NoError(t, err)
	assert.True(t, proto.Equal(out.Receipt, again.Receipt))
	tampered := proto.CloneOf(req)
	tampered.Approved = nil
	_, err = h.Apply(t.Context(), tampered)
	assert.ErrorIs(t, err, ErrOperationConflict)
}

func TestApplyRechecksEachReviewedUnit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture generator uses a POSIX shell")
	}
	h, a := fileTestHost(t)
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION}})
	profile := filepath.Join(a.Home, ".zshrc")
	require.NoError(t, os.WriteFile(profile, []byte("my change\n"), 0o600))
	out, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	for _, entry := range out.Receipt.Items {
		if entry.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, entry.Outcome)
		} else {
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, entry.Outcome, entry.Detail)
		}
	}
	data, err := os.ReadFile(profile)
	require.NoError(t, err)
	assert.Equal(t, "my change\n", string(data))
	assert.FileExists(t, filepath.Join(a.Home, ".zsh", "completions", "_leapmux"))
}

func TestApplyRetainsRecoveryWhenReviewedDirectoryMovesAtPublication(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture generator uses a POSIX shell")
	}
	h, a := fileTestHost(t)
	zdir := filepath.Join(a.Home, "zsh")
	moved := filepath.Join(a.Home, "relocated")
	require.NoError(t, os.Mkdir(zdir, 0o700))
	path := filepath.Join(zdir, ".zshrc")
	require.NoError(t, os.WriteFile(path, []byte("compinit\n"), 0o600))
	h.config.Getenv = func(k string) string {
		if k == "ZDOTDIR" {
			return zdir
		}
		return ""
	}
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION}})
	h.beforePublication = func(file string) {
		if file == path {
			require.NoError(t, os.Rename(zdir, moved))
			require.NoError(t, os.Mkdir(zdir, 0o700))
			require.NoError(t, os.WriteFile(path, []byte("new occupant"), 0o600))
		}
	}
	out, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	var item *pb.SetupResultItem
	for _, i := range out.Receipt.Items {
		if i.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			item = i
		}
	}
	require.NotNil(t, item)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, item.Outcome)
	assert.Contains(t, item.Detail, "Recovery file")
	assert.FileExists(t, item.BackupPath)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "new occupant", string(data))
	data, err = os.ReadFile(filepath.Join(moved, ".zshrc"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "fpath=")
}

func TestKeptCommandClearsOnlyTheMatchingHistoricalEdit(t *testing.T) {
	h, a := fileTestHost(t)
	userDir := commandDirectories(a, h.config.Getenv, nil)[0].path
	require.NoError(t, os.MkdirAll(userDir, 0o700))
	path := filepath.Join(userDir, commandFilename("leapmux"))
	require.NoError(t, os.WriteFile(path, []byte("my command"), 0o600))
	intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
	req, _ := reviewedRequest(t, h, intent)
	applied, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	var pending *pb.SetupResultItem
	for _, it := range applied.Receipt.Items {
		if it.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT {
			pending = it
		}
	}
	require.NotNil(t, pending)
	require.NotEmpty(t, pending.ExpectedRevision)
	repair := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Repairs: []*pb.SetupRepair{{ResourceId: pending.ResourceId, Revision: pending.ExpectedRevision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP}}}
	keep, _ := reviewedRequest(t, h, repair)
	_, err = h.Apply(t.Context(), keep)
	require.NoError(t, err)
	fresh := New(h.config)
	result, err := fresh.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: req.OperationId})
	require.NoError(t, err)
	for _, it := range result.Receipt.Items {
		if it.ResourceId == pending.ResourceId {
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, it.NextAction)
			assert.Equal(t, keep.OperationId, it.SuccessorOperationId)
		}
	}
	review, err := fresh.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	for _, c := range review.Changes {
		if c.ResourceId == pending.ResourceId {
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_KEPT, c.Outcome)
		}
	}
	require.NoError(t, os.WriteFile(path, []byte("another edit"), 0o600))
	review, err = fresh.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	for _, c := range review.Changes {
		if c.ResourceId == pending.ResourceId {
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT, c.NextAction)
		}
	}
}

func TestApplyPreservesAProfilePermissionChangeDuringPreparation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode fixture")
	}
	h, a := fileTestHost(t)
	path := filepath.Join(a.Home, ".zshrc")
	require.NoError(t, os.WriteFile(path, []byte("compinit\n"), 0o640))
	request, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION}, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE})
	h.afterPrepared = func(current string) {
		if current == path {
			require.NoError(t, os.Chmod(path, 0o600))
		}
	}
	result, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	for _, it := range result.Receipt.Items {
		if it.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			assert.NotEqual(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, it.Outcome)
		}
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "compinit\n", string(data))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
