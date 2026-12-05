package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func configureSkillFixture(t *testing.T, svc *Service) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	svc.HomeDir, svc.DataDir = home, dir
	svc.WorkerID = "fixture-worker"
	svc.SetupAuthority = "fixture-hub"
	svc.SetupAccount = func(context.Context) (developertools.Account, error) {
		return developertools.Account{ID: "test", Name: "test", Home: home, InstallationID: "test", LocalData: home, RoamingData: home, Documents: home}, nil
	}
	svc.AcceptSetupIdentity(t.Context(), svc.RegisteredBy().String())
}

func getWorkerSkills(t *testing.T, d *testServiceDispatcher) *leapmuxv1.GetWorkerSkillsResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSkillsProcedure, &leapmuxv1.GetWorkerSkillsRequest{}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetWorkerSkillsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	return &resp
}

func updateWorkerSkillsOK(t *testing.T, d *testServiceDispatcher, req *leapmuxv1.UpdateWorkerSkillsRequest) *leapmuxv1.UpdateWorkerSkillsResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, req, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.UpdateWorkerSkillsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	return &resp
}

func findSkillStatus(t *testing.T, resp *leapmuxv1.GetWorkerSkillsResponse, name string) *leapmuxv1.WorkerSkillStatus {
	t.Helper()
	for _, s := range resp.GetSkills() {
		if s.GetName() == name {
			return s
		}
	}
	t.Fatalf("skill %q not found in response", name)
	return nil
}

func TestWorkerSkills_GetUpdateAndStartupSync(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)

	// Initial state: auto-sync off, all bundled skills not_installed.
	initial := getWorkerSkills(t, d)
	assert.False(t, initial.GetAutoSync())
	assert.Equal(t, []string{string(skills.TargetAgents)}, initial.GetTargets())
	require.Len(t, initial.GetSkills(), len(skills.Catalog()))
	for _, s := range initial.GetSkills() {
		assert.False(t, s.GetEnabled())
		assert.Equal(t, string(skills.StateNotInstalled), s.GetState())
	}

	// Enable auto-sync + two skills across agents and claude targets.
	autoSync := true
	updated := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AutoSync:            &autoSync,
		UpdateEnabledSkills: true,
		EnabledSkills:       []string{"leapmux", "leapmux-review"},
		Targets:             []string{"agents", "claude"},
		SyncNow:             true,
	})
	assert.True(t, updated.GetState().GetAutoSync())
	assert.Equal(t, []string{"agents", "claude"}, updated.GetState().GetTargets())
	assert.Len(t, updated.GetOutcomes(), 4)

	agentsSkill := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux", "SKILL.md")
	claudeSkill := filepath.Join(svc.HomeDir, ".claude", "skills", "leapmux-review", "SKILL.md")
	claudeCore := filepath.Join(svc.HomeDir, ".claude", "skills", "leapmux", "SKILL.md")
	assert.FileExists(t, agentsSkill)
	assert.FileExists(t, claudeCore)
	assert.FileExists(t, claudeSkill)

	// Simulate startup auto-sync restoring a deleted enabled skill while
	// preserving a user-edited skill.
	require.NoError(t, os.RemoveAll(filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux")))
	require.NoError(t, os.WriteFile(claudeSkill, []byte("# user custom\n"), 0o644))

	svc.SyncConfiguredSkills()
	assert.FileExists(t, agentsSkill, "startup auto-sync must reinstall enabled skill")
	gotCustom, err := os.ReadFile(claudeSkill)
	require.NoError(t, err)
	assert.Equal(t, "# user custom\n", string(gotCustom), "startup auto-sync must not overwrite local edits")

	// An explicit named removal covers every configured directory.
	removal := &leapmuxv1.UpdateWorkerSkillsRequest{RemoveSkills: []string{"leapmux"}, DryRun: true}
	preview := updateWorkerSkillsOK(t, d, removal)
	assert.False(t, findSkillStatus(t, preview.GetState(), "leapmux").GetEnabled())
	require.Len(t, preview.GetOutcomes(), 2)
	for _, outcome := range preview.GetOutcomes() {
		assert.Equal(t, "leapmux", outcome.GetName())
		assert.Equal(t, string(skills.ActionRemoved), outcome.GetAction())
		assert.FileExists(t, outcome.GetPath())
	}
	assert.True(t, findSkillStatus(t, getWorkerSkills(t, d), "leapmux").GetEnabled())

	removal.DryRun = false
	result := updateWorkerSkillsOK(t, d, removal)
	assert.Empty(t, result.GetFailure())
	assert.Equal(t, []string{"agents", "claude"}, result.GetState().GetTargets())
	assert.True(t, result.GetState().GetAutoSync())
	removed := findSkillStatus(t, getWorkerSkills(t, d), "leapmux")
	assert.False(t, removed.GetEnabled())
	require.Len(t, removed.GetTargets(), 2)
	for _, target := range removed.GetTargets() {
		assert.Equal(t, string(skills.StateNotInstalled), target.GetState())
	}
	assert.NoFileExists(t, agentsSkill)
	assert.NoFileExists(t, claudeCore)
	after, err := os.ReadFile(claudeSkill)
	require.NoError(t, err)
	assert.Equal(t, gotCustom, after)
}

func TestWorkerSkills_GetReportsReferencesAndAggregatesPerTargetDrift(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)

	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills:  []string{"leapmux", "leapmux-review"},
		AddTargets: []string{"claude"},
	})

	// Edit leapmux-review only in the secondary target (claude) while keeping
	// the primary target (agents) up to date.
	agentsReviewPath := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
	claudeReviewPath := filepath.Join(svc.HomeDir, ".claude", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(claudeReviewPath, []byte("# edited in claude\n"), 0o644))

	resp := getWorkerSkills(t, d)
	assert.Equal(t, []string{"agents", "claude"}, resp.GetTargets())
	assert.Equal(t, filepath.Join(svc.HomeDir, ".agents", "skills"), resp.GetPrimarySkillsDir())

	// Every skill must carry its bundled references, and at least one bundled
	// skill has companion references.
	cat := skills.Catalog()
	require.Len(t, resp.GetSkills(), len(cat))
	sawRefs := false
	for i, want := range cat {
		got := resp.GetSkills()[i]
		assert.Equal(t, want.Name, got.GetName())
		assert.Equal(t, want.References, got.GetReferences())
		if len(want.References) > 0 {
			sawRefs = true
		}
	}
	assert.True(t, sawRefs, "catalog should include at least one skill with references")

	// Secondary-target drift surfaces as aggregate worst-case state on the row
	// while top-level Path and InstalledVersion remain anchored to primary.
	review := findSkillStatus(t, resp, "leapmux-review")
	assert.Equal(t, string(skills.StateModified), review.GetState())
	assert.Equal(t, agentsReviewPath, review.GetPath())
	assert.Equal(t, skills.BundledVersion(), review.GetInstalledVersion())
	require.Len(t, review.GetTargets(), 2)
	assert.Equal(t, "agents", review.GetTargets()[0].GetTarget())
	assert.Equal(t, string(skills.StateUpToDate), review.GetTargets()[0].GetState())
	assert.Equal(t, agentsReviewPath, review.GetTargets()[0].GetPath())
	assert.Equal(t, skills.BundledVersion(), review.GetTargets()[0].GetInstalledVersion())
	assert.Equal(t, "claude", review.GetTargets()[1].GetTarget())
	assert.Equal(t, string(skills.StateModified), review.GetTargets()[1].GetState())
	assert.Equal(t, claudeReviewPath, review.GetTargets()[1].GetPath())
	assert.Equal(t, skills.BundledVersion(), review.GetTargets()[1].GetInstalledVersion())

	// An unmodified installed skill stays up_to_date across both targets.
	core := findSkillStatus(t, resp, "leapmux")
	assert.Equal(t, string(skills.StateUpToDate), core.GetState())
	require.Len(t, core.GetTargets(), 2)
	assert.Equal(t, string(skills.StateUpToDate), core.GetTargets()[0].GetState())
	assert.Equal(t, string(skills.StateUpToDate), core.GetTargets()[1].GetState())
}

func TestWorkerSkills_AtomicDeltasAndOutcomes(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)

	agentsDir := filepath.Join(svc.HomeDir, ".agents", "skills")
	claudeDir := filepath.Join(svc.HomeDir, ".claude", "skills")

	// AddSkills installs one skill and reports its exact outcome.
	addResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills: []string{"leapmux"},
	})
	require.Len(t, addResp.GetOutcomes(), 1)
	assert.Equal(t, "leapmux", addResp.GetOutcomes()[0].GetName())
	assert.Equal(t, "agents", addResp.GetOutcomes()[0].GetTarget())
	assert.Equal(t, string(skills.ActionInstalled), addResp.GetOutcomes()[0].GetAction())
	assert.Equal(t, filepath.Join(agentsDir, "leapmux", "SKILL.md"), addResp.GetOutcomes()[0].GetPath())

	// AddTargets syncs already-enabled skills into the newly added target.
	addTargetResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddTargets: []string{"claude"},
	})
	assert.Equal(t, []string{"agents", "claude"}, addTargetResp.GetState().GetTargets())
	require.Len(t, addTargetResp.GetOutcomes(), 1)
	assert.Equal(t, "leapmux", addTargetResp.GetOutcomes()[0].GetName())
	assert.Equal(t, "claude", addTargetResp.GetOutcomes()[0].GetTarget())
	assert.Equal(t, string(skills.ActionInstalled), addTargetResp.GetOutcomes()[0].GetAction())
	assert.FileExists(t, filepath.Join(claudeDir, "leapmux", "SKILL.md"))

	// AddAllSkills enables and installs all remaining bundled skills across targets.
	allNames := skills.Names()
	addAllResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddAllSkills: true,
	})
	for _, s := range addAllResp.GetState().GetSkills() {
		assert.True(t, s.GetEnabled(), "skill %s should be enabled", s.GetName())
		assert.Equal(t, string(skills.StateUpToDate), s.GetState(), "skill %s should be up_to_date", s.GetName())
	}
	assert.Len(t, addAllResp.GetOutcomes(), (len(allNames)-1)*2)

	// RemoveTargets drops claude from configured targets while keeping agents.
	remTargetResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveTargets: []string{"claude"},
	})
	assert.Equal(t, []string{"agents"}, remTargetResp.GetState().GetTargets())

	// Modify leapmux-review on disk, disable it without Force (skipped), then
	// force-remove the already-disabled modified skill via RemoveSkills + Force.
	agentsReviewPath := filepath.Join(agentsDir, "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(agentsReviewPath, []byte("# local edit\n"), 0o644))

	softRemove := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveSkills: []string{"leapmux-review"},
	})
	assert.False(t, findSkillStatus(t, softRemove.GetState(), "leapmux-review").GetEnabled())
	require.Len(t, softRemove.GetOutcomes(), 1)
	assert.Equal(t, string(skills.ActionSkippedModified), softRemove.GetOutcomes()[0].GetAction())
	assert.FileExists(t, agentsReviewPath)

	forceRemove := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveSkills: []string{"leapmux-review"},
		Force:        true,
	})
	require.Len(t, forceRemove.GetOutcomes(), 1)
	assert.Equal(t, "leapmux-review", forceRemove.GetOutcomes()[0].GetName())
	assert.Equal(t, "agents", forceRemove.GetOutcomes()[0].GetTarget())
	assert.Equal(t, string(skills.ActionRemoved), forceRemove.GetOutcomes()[0].GetAction())
	_, statErr := os.Stat(agentsReviewPath)
	assert.ErrorIs(t, statErr, os.ErrNotExist)

	// RemoveAllSkills disables and removes all bundled skills.
	removeAllResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveAllSkills: true,
	})
	assert.Len(t, removeAllResp.GetOutcomes(), len(allNames))
	for _, s := range removeAllResp.GetState().GetSkills() {
		assert.False(t, s.GetEnabled(), "skill %s should be disabled", s.GetName())
		assert.Equal(t, string(skills.StateNotInstalled), s.GetState(), "skill %s should be not_installed", s.GetName())
	}
}

func TestWorkerSkills_StrictConflictsAndErrorCodes(t *testing.T) {
	svc, d, _ := setupTestService(t)

	// Unconfigured HomeDir/DataDir returns FailedPrecondition.
	svc.HomeDir = ""
	svc.DataDir = ""
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills: []string{"leapmux"},
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)

	configureSkillFixture(t, svc)

	// Unknown skill returns NotFound.
	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills: []string{"no-such-skill"},
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.NotFound), w.errors[0].code)

	// Invalid target returns InvalidArgument.
	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddTargets: []string{"not-a-target"},
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)

	// Combining replacement and delta fields returns InvalidArgument.
	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		UpdateEnabledSkills: true,
		AddSkills:           []string{"leapmux"},
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)

	// Seed a locally modified skill (leapmux-review) and verify StrictConflicts
	// returns Aborted when targeting it, while adding an unrelated skill succeeds
	// without clobbering the modified skill.
	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills: []string{"leapmux-review"},
	})
	reviewPath := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(reviewPath, []byte("# user modified\n"), 0o644))

	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills:       []string{"leapmux-review"},
		StrictConflicts: true,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Aborted), w.errors[0].code)

	// Adding an unrelated skill with StrictConflicts must succeed and keep the
	// modified skill untouched.
	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills:       []string{"leapmux"},
		StrictConflicts: true,
	})
	gotReview, err := os.ReadFile(reviewPath)
	require.NoError(t, err)
	assert.Equal(t, "# user modified\n", string(gotReview))
	assert.FileExists(t, filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux", "SKILL.md"))

	// StrictConflicts on RemoveSkills also returns Aborted for a modified skill.
	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveSkills:    []string{"leapmux-review"},
		StrictConflicts: true,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Aborted), w.errors[0].code)
	assert.True(t, findSkillStatus(t, getWorkerSkills(t, d), "leapmux-review").GetEnabled())

	// StrictConflicts on an unmanaged skill directory returns Aborted without
	// overwriting user content.
	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveSkills: []string{"leapmux"},
	})
	unmanagedDir := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux")
	require.NoError(t, os.MkdirAll(unmanagedDir, 0o755))
	unmanagedPath := filepath.Join(unmanagedDir, "SKILL.md")
	require.NoError(t, os.WriteFile(unmanagedPath, []byte("# unmanaged\n"), 0o644))

	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills:       []string{"leapmux"},
		StrictConflicts: true,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Aborted), w.errors[0].code)
	gotUnmanaged, err := os.ReadFile(unmanagedPath)
	require.NoError(t, err)
	assert.Equal(t, "# unmanaged\n", string(gotUnmanaged))

	t.Run("unsafe symlink returns Aborted even when Force is true", func(t *testing.T) {
		requireSymlinkSupport(t)
		require.NoError(t, os.RemoveAll(unmanagedDir))
		outsideDir := t.TempDir()
		require.NoError(t, os.Symlink(outsideDir, unmanagedDir))

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
			AddSkills: []string{"leapmux"},
			Force:     true,
		}, w)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.Aborted), w.errors[0].code)
	})
}

func TestWorkerSkills_EmptyHomeDirAndNilRequest(t *testing.T) {
	svc, d, _ := setupTestService(t)
	svc.HomeDir = ""
	svc.DataDir = t.TempDir()

	// GetWorkerSkills without HomeDir falls back to not_installed and empty PrimarySkillsDir.
	resp := getWorkerSkills(t, d)
	assert.Empty(t, resp.GetPrimarySkillsDir())
	assert.Equal(t, []string{string(skills.TargetAgents)}, resp.GetTargets())
	require.Len(t, resp.GetSkills(), len(skills.Catalog()))
	for _, s := range resp.GetSkills() {
		assert.Equal(t, string(skills.StateNotInstalled), s.GetState())
		require.Len(t, s.GetTargets(), 1)
		assert.Equal(t, string(skills.StateNotInstalled), s.GetTargets()[0].GetState())
	}

	// updateWorkerSkills tolerates a nil request once HomeDir and DataDir are set.
	configureSkillFixture(t, svc)
	got, code, err := svc.updateWorkerSkills(t.Context(), channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant()), nil)
	require.NoError(t, err)
	assert.Equal(t, codes.OK, code)
	assert.Empty(t, got.GetOutcomes())
	assert.False(t, got.GetState().GetAutoSync())
}

func TestWorkerSkillsStatusDetectsAnIdenticalForeignReplacement(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	installed := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AddSkills: []string{"leapmux-review"}})
	require.Empty(t, installed.GetFailure())
	status := func() *leapmuxv1.WorkerSkillTargetStatus {
		t.Helper()
		row := findSkillStatus(t, getWorkerSkills(t, d), "leapmux-review")
		require.Len(t, row.GetTargets(), 1)
		return row.GetTargets()[0]
	}
	before := status()
	require.Equal(t, string(skills.StateUpToDate), before.GetState())
	path := before.GetPath()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	original, err := testutil.StatByHandle(path)
	require.NoError(t, err)
	moved := filepath.Join(svc.HomeDir, "original-skill")
	require.NoError(t, os.Rename(path, moved))
	require.NoError(t, os.WriteFile(path, content, original.Mode().Perm()))
	replacement, err := os.Stat(path)
	require.NoError(t, err)
	require.False(t, os.SameFile(original, replacement))
	assert.Equal(t, string(skills.StateModified), status().GetState())
	diffWriter := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, &leapmuxv1.DiffWorkerSkillsRequest{SkillNames: []string{"leapmux-review"}}, diffWriter)
	var diff leapmuxv1.DiffWorkerSkillsResponse
	require.Empty(t, diffWriter.errors)
	require.Len(t, diffWriter.responses, 1)
	require.NoError(t, proto.Unmarshal(diffWriter.responses[0].GetPayload(), &diff))
	wire, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(&diff)
	require.NoError(t, err)
	var reply struct {
		Results []struct {
			Target string
			State  string
			Path   string
			Files  []json.RawMessage
		}
	}
	require.NoError(t, json.Unmarshal(wire, &reply))
	require.Len(t, reply.Results, 1, string(wire))
	assert.Equal(t, "agents", reply.Results[0].Target)
	assert.Equal(t, string(skills.StateModified), reply.Results[0].State)
	assert.Equal(t, path, reply.Results[0].Path)
	assert.Empty(t, reply.Results[0].Files)

	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Rename(moved, path))
	require.Equal(t, string(skills.StateUpToDate), status().GetState())
	require.NoError(t, os.Link(path, path+".link"))
	assert.Equal(t, string(skills.StateNeedsReview), status().GetState())
}

func TestWorkerSkillsStatusRejectsARedirectedRoot(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	installed := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AddSkills: []string{"leapmux-review"}})
	root := installed.GetState().GetPrimarySkillsDir()
	require.DirExists(t, root)
	moved := filepath.Join(svc.HomeDir, "moved-skills")
	require.NoError(t, os.Rename(root, moved))
	if err := os.Symlink(moved, root); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
	row := findSkillStatus(t, getWorkerSkills(t, d), "leapmux-review")
	require.Len(t, row.GetTargets(), 1)
	assert.Equal(t, "needs_review", row.GetTargets()[0].GetState())
	assert.Empty(t, row.GetTargets()[0].GetInstalledVersion())
}

func TestWorkerSkillsKeepsAnEmptySelectionAfterRestart(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	installed := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AddSkills: []string{"leapmux-review"}})
	require.Empty(t, installed.GetFailure())
	path := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux-review", "SKILL.md")

	current, ok := svc.SetupAssociation().Current()
	require.True(t, ok)
	bound, err := svc.SetupAssociation().Bind(current, "worker", current.OwnerID, "", false)
	require.NoError(t, err)
	inventory, err := bound.Inspect(t.Context(), nil)
	require.NoError(t, err)
	intent := &leapmuxv1.SetupIntent{
		DestinationId: inventory.GetDestinationId(), Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE,
		Tools:   []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_SKILLS},
		Changes: []*leapmuxv1.SetupChoice{{Key: &leapmuxv1.SetupKey{Option: &leapmuxv1.SetupKey_SkillTarget{SkillTarget: "agents"}}, Selected: false}},
	}
	preview, err := bound.Preview(t.Context(), &leapmuxv1.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	req := &leapmuxv1.ApplySetupRequest{Intent: intent, OperationId: uuid.NewString(), ReviewDigest: preview.GetReviewDigest(), RecoveryScopeId: preview.GetRecoveryScopeId()}
	for _, change := range preview.GetChanges() {
		if change.GetActionable() {
			req.Approved = append(req.Approved, &leapmuxv1.SetupApproval{ChangeId: change.GetId(), Precondition: change.GetPrecondition(), UnitId: change.GetUnitId()})
		}
	}
	result, err := bound.Apply(t.Context(), req)
	require.NoError(t, err)
	for _, item := range result.GetReceipt().GetItems() {
		assert.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED, item.GetOutcome(), item.GetDetail())
	}
	immediate := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AutoSync: proto.Bool(true)})
	assert.Empty(t, immediate.GetFailure())
	assertEmptySkillTargets := func(state *leapmuxv1.GetWorkerSkillsResponse) {
		t.Helper()
		require.NotNil(t, state)
		assert.Empty(t, state.GetTargets())
		assert.Empty(t, state.GetPrimarySkillsDir())
		for _, row := range state.GetSkills() {
			assert.Empty(t, row.GetTargets())
		}
	}
	assertEmptySkillTargets(immediate.GetState())
	assert.FileExists(t, path)

	restarted, newDispatcher, _ := setupTestService(t)
	restarted.HomeDir, restarted.DataDir = svc.HomeDir, svc.DataDir
	restarted.WorkerID, restarted.SetupAuthority, restarted.SetupAccount = svc.WorkerID, svc.SetupAuthority, svc.SetupAccount
	restarted.AcceptSetupIdentity(t.Context(), restarted.RegisteredBy().String())
	<-restarted.setupRefresh.DoneChan()
	assertEmptySkillTargets(getWorkerSkills(t, newDispatcher))
	assert.FileExists(t, path)
}

func TestWorkerSkillsReturnsPartialResultsWithBackupSteps(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	name := "leapmux-review"
	first := filepath.Join(svc.HomeDir, ".agents", "skills", name, "SKILL.md")
	second := filepath.Join(svc.HomeDir, ".claude", "skills", name, "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(first), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Dir(second), 0o700))
	require.NoError(t, os.WriteFile(first, []byte("previous bytes"), 0o600))

	svc.DisconnectSetup()
	host := developertools.New(developertools.Config{
		Account: svc.SetupAccount, WorkerID: svc.WorkerID, PolicyDirectory: svc.DataDir,
		Now: func() time.Time {
			require.NoError(t, os.WriteFile(second, []byte("concurrent local file"), 0o600))
			return time.Now()
		},
	})
	_, _, err := svc.SetupAssociation().Publish(t.Context(), host, svc.SetupAuthority, svc.RegisteredBy().String())
	require.NoError(t, err)
	resp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AddSkills: []string{name}, AddTargets: []string{"claude"}, Force: true})
	require.NotEmpty(t, resp.GetFailure())
	require.Len(t, resp.GetOutcomes(), 2)
	success, failure := resp.GetOutcomes()[0], resp.GetOutcomes()[1]
	require.Equal(t, "agents", success.GetTarget())
	assert.Equal(t, "updated", success.GetAction())
	backup, err := os.ReadFile(success.GetBackupPath())
	require.NoError(t, err)
	assert.Equal(t, "previous bytes", string(backup))
	assert.True(t, slices.ContainsFunc(success.GetSteps(), func(step *leapmuxv1.SetupResultItem) bool {
		return step.GetBackupPath() == success.GetBackupPath() && slices.Contains(step.GetPaths(), first)
	}))
	require.Equal(t, "claude", failure.GetTarget())
	assert.Equal(t, "failed", failure.GetAction())
	assert.True(t, slices.ContainsFunc(failure.GetSteps(), func(step *leapmuxv1.SetupResultItem) bool {
		return step.GetOutcome() == leapmuxv1.SetupOutcome_SETUP_OUTCOME_FAILED && slices.Contains(step.GetPaths(), second)
	}))
	assert.Equal(t, []string{"agents"}, resp.GetState().GetTargets(), "a partial write cannot commit its new startup policy")
	wire, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(resp)
	require.NoError(t, err)
	var result struct{ Receipt json.RawMessage }
	require.NoError(t, json.Unmarshal(wire, &result))
	require.NotEmpty(t, result.Receipt, "an admitted partial mutation reports its durable receipt")
	receipt := new(leapmuxv1.SetupReceipt)
	require.NoError(t, protojson.Unmarshal(result.Receipt, receipt))
	require.NotEmpty(t, receipt.OperationId)
	resultWriter := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetSetupResultProcedure, &leapmuxv1.GetSetupResultRequest{
		OperationId: receipt.OperationId, DestinationId: receipt.DestinationId, RecoveryScopeId: receipt.RecoveryScopeId,
	}, resultWriter)
	var saved leapmuxv1.GetSetupResultResponse
	require.Empty(t, resultWriter.errors)
	require.Len(t, resultWriter.responses, 1)
	require.NoError(t, proto.Unmarshal(resultWriter.responses[0].GetPayload(), &saved))
	require.NotNil(t, saved.Receipt)
	assert.Equal(t, receipt.OperationId, saved.Receipt.OperationId)
	assert.Equal(t, receipt.RecoveryScopeId, saved.Receipt.RecoveryScopeId)
	assert.True(t, slices.ContainsFunc(saved.Receipt.Items, func(step *leapmuxv1.SetupResultItem) bool {
		return step.GetBackupPath() == success.GetBackupPath() && slices.Contains(step.GetPaths(), first)
	}))

}
