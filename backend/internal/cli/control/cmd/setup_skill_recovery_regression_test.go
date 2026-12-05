package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

func applyFixtureSetup(t *testing.T, host *developertools.Host, intent *pb.SetupIntent) *pb.SetupReceipt {
	t.Helper()
	preview, err := host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	request := &pb.ApplySetupRequest{
		Intent: intent, OperationId: uuid.NewString(), ReviewDigest: preview.ReviewDigest,
		RecoveryScopeId: preview.RecoveryScopeId,
	}
	for _, change := range preview.Changes {
		if change.Actionable {
			request.Approved = append(request.Approved, &pb.SetupApproval{
				ChangeId: change.Id, UnitId: change.UnitId, Precondition: change.Precondition,
			})
		}
	}
	require.NotEmpty(t, request.Approved)
	result, err := host.Apply(t.Context(), request)
	require.NoError(t, err)
	return result.Receipt
}

func TestSetupCLIReviewsTwoDecisionsInOneSkillUnit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX skill fixture")
	}
	isolateCLIEnv(t)
	f := newSetupFixture(t)
	var hold atomic.Bool
	var admissions atomic.Int32
	f.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
		if hold.Load() && admissions.Add(1) > 1 {
			return nil, developertools.ErrReviewChanged
		}
		return func() {}, nil
	}
	h := developertools.New(f.config)
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	intent := &pb.SetupIntent{
		DestinationId: status.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS},
		Changes: []*pb.SetupChoice{
			{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "agents"}}, Selected: true},
		},
	}
	for _, name := range skills.Names() {
		intent.Changes = append(intent.Changes, &pb.SetupChoice{
			Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: name}}, Selected: name == "leapmux-review",
		})
	}

	skillDir := filepath.Join(f.home, ".agents", "skills", "leapmux-review")
	for _, directory := range []string{"agents", "references"} {
		require.NoError(t, os.MkdirAll(filepath.Join(skillDir, directory), 0o700))
	}
	hold.Store(true)
	previous := applyFixtureSetup(t, h, intent)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, previous.State)
	hold.Store(false)
	keptPath, replacedPath := filepath.Join(skillDir, "SKILL.md"), filepath.Join(skillDir, "references", "review-schemas.md")
	originals := map[string]string{keptPath: "keep these bytes", replacedPath: "back up these bytes"}
	for path, original := range originals {
		require.NoFileExists(t, path)
		require.NoError(t, os.WriteFile(path, []byte(original), 0o600))
	}
	status, err = h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	resources := make(map[string]*pb.SetupResource, len(status.Resources))
	for _, row := range status.Resources {
		resources[row.Path] = row
	}
	kept, replaced := resources[keptPath], resources[replacedPath]
	require.NotNil(t, kept)
	require.NotNil(t, replaced)
	var unit string
	for _, item := range previous.Items {
		if item.ResourceId == kept.Id {
			unit = item.UnitId
		}
	}
	require.NotEmpty(t, unit)

	command := []string{"setup", "repair", "--this-computer", "--operation", previous.OperationId, "--unit", unit, "--json"}
	one := f.run(append(append([]string{}, command...), "--resource", kept.Id, "--revision", kept.Revision, "--keep", "--dry-run")...)
	require.Equal(t, cli.ExitFailure, one.Code, one.Stdout+one.Stderr)
	assert.Contains(t, one.Stdout, "protected file")
	choices := append(command,
		"--resource", kept.Id, "--revision", kept.Revision, "--decision", "keep",
		"--resource", replaced.Id, "--revision", replaced.Revision, "--decision", "backup-and-replace",
	)
	dry := f.run(append(append([]string{}, choices...), "--dry-run")...)
	require.Equal(t, cli.ExitOK, dry.Code, dry.Stdout+dry.Stderr)
	assert.Contains(t, dry.Stdout, "SETUP_ACTION_KEEP_EDIT")
	assert.Contains(t, dry.Stdout, "SETUP_ACTION_BACK_UP_AND_REPLACE")
	for path, original := range originals {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, original, string(data))
	}

	done := f.run(append(choices, "--yes")...)
	require.Equal(t, cli.ExitOK, done.Code, done.Stdout+done.Stderr)
	var result struct {
		Data struct {
			Destinations []struct{ Receipt json.RawMessage }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(done.Stdout), &result))
	require.Len(t, result.Data.Destinations, 1)
	receipt := new(pb.SetupReceipt)
	require.NoError(t, protojson.Unmarshal(result.Data.Destinations[0].Receipt, receipt))
	var backup string
	for _, item := range receipt.Items {
		if item.ResourceId == replaced.Id {
			backup = item.BackupPath
		}
		assert.Equal(t, unit, item.UnitId)
	}
	require.NotEmpty(t, backup)
	backupBytes, err := os.ReadFile(backup)
	require.NoError(t, err)
	assert.Equal(t, "back up these bytes", string(backupBytes))
	current, err := os.ReadFile(replacedPath)
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(current), "review"))
	assert.NotEqual(t, backupBytes, current)
	keptBytes, err := os.ReadFile(keptPath)
	require.NoError(t, err)
	assert.Equal(t, "keep these bytes", string(keptBytes))
}

func TestSetupCLIRecoversTheAdmittedStartupOnlyChoice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX Worker policy fixture")
	}
	for _, selected := range []bool{false, true} {
		t.Run(map[bool]string{false: "disable", true: "enable"}[selected], func(t *testing.T) {
			const origin = "https://setup-startup-policy.example"
			const owner = "owner"
			local, remote := newSetupFixture(t), newSetupFixture(t)
			worker := id.Generate()
			remote.config.WorkerID = worker
			remote.config.PolicyDirectory = filepath.Join(remote.home, "worker-policy")
			require.NoError(t, os.Mkdir(remote.config.PolicyDirectory, 0o700))
			store, err := developertools.PolicyStoreIdentity(remote.config.PolicyDirectory)
			require.NoError(t, err)
			var hold atomic.Bool
			var calls atomic.Int32
			remote.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
				if hold.Load() && calls.Add(1) > 1 {
					return nil, developertools.ErrReviewChanged
				}
				return func() {}, nil
			}
			host := developertools.New(remote.config).ForPrincipal(developertools.Principal{
				Kind: "worker", UserID: owner, AuthorityID: origin, WorkerID: worker,
				PolicyOwnerID: owner, PolicyStoreID: store, CanReadFiles: true,
			})
			status, err := host.Inspect(t.Context(), nil)
			require.NoError(t, err)
			choice := func(value bool) *pb.SetupChoice {
				return &pb.SetupChoice{Key: &pb.SetupKey{Option: &pb.SetupKey_StartupUpdates{StartupUpdates: &pb.SetupUnit{}}}, Selected: value}
			}
			enroll := &pb.SetupIntent{
				DestinationId: status.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
				Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS},
				Changes: []*pb.SetupChoice{
					{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "agents"}}, Selected: true},
					choice(!selected),
				},
			}
			for _, name := range skills.Names() {
				enroll.Changes = append(enroll.Changes, &pb.SetupChoice{
					Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: name}}, Selected: name == "leapmux-review",
				})
			}
			installed := applyFixtureSetup(t, host, enroll)
			require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, installed.State)
			path := filepath.Join(remote.home, ".agents", "skills", "leapmux-review", "SKILL.md")
			contents, err := os.ReadFile(path)
			require.NoError(t, err)
			previous, err := skills.LoadWorkerState(remote.config.PolicyDirectory)
			require.NoError(t, err)
			require.Equal(t, !selected, previous.AutoSync)
			require.NotEmpty(t, previous.ResolvedRoots)
			policyPath := filepath.Join(remote.config.PolicyDirectory, skills.WorkerStateFileName)
			before, err := os.ReadFile(policyPath)
			require.NoError(t, err)

			hold.Store(true)
			interrupted := applyFixtureSetup(t, host, &pb.SetupIntent{
				DestinationId: status.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Changes: []*pb.SetupChoice{choice(selected)},
			})
			require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, interrupted.State)
			require.Len(t, interrupted.Items, 1)
			hold.Store(false)
			currentVersion := version.Value
			t.Cleanup(func() { version.Value = currentVersion })
			version.Value = "subsequent-build-for-setup-recovery"
			_, err = host.Resume(t.Context(), &pb.ResumeSetupRequest{
				DestinationId: status.DestinationId, OperationId: interrupted.OperationId, RecoveryScopeId: interrupted.RecoveryScopeId,
			})
			require.ErrorIs(t, err, developertools.ErrReviewChanged)

			connectSetupWorker(t, host, worker, owner, origin)
			review := []string{"setup", "repair", "--worker", worker, "--operation", interrupted.OperationId, "--unit", interrupted.Items[0].UnitId, "--json"}
			dry := local.run(append(append([]string{}, review...), "--dry-run")...)
			require.Equal(t, cli.ExitOK, dry.Code, dry.Stdout+dry.Stderr)
			assert.Contains(t, dry.Stdout, "Change automatic skill updates")
			untouched, err := os.ReadFile(policyPath)
			require.NoError(t, err)
			assert.Equal(t, before, untouched)
			applied := local.run(append(review, "--yes")...)
			require.Equal(t, cli.ExitOK, applied.Code, applied.Stdout+applied.Stderr)
			next, err := skills.LoadWorkerState(remote.config.PolicyDirectory)
			require.NoError(t, err)
			assert.Equal(t, selected, next.AutoSync)
			assert.Equal(t, previous.Enabled, next.Enabled)
			assert.Equal(t, previous.ResolvedRoots, next.ResolvedRoots)
			stillInstalled, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, contents, stillInstalled)
			parent, err := host.Result(t.Context(), &pb.GetSetupResultRequest{
				DestinationId: status.DestinationId, OperationId: interrupted.OperationId, RecoveryScopeId: interrupted.RecoveryScopeId,
			})
			require.NoError(t, err)
			require.Len(t, parent.Receipt.Items, 1)
			assert.NotEmpty(t, parent.Receipt.Items[0].SuccessorOperationId)
		})
	}
}
