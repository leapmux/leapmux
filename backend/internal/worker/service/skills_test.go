package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/skills"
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
	svc.SetupAccount = func(context.Context) (devtools.Account, error) {
		return devtoolstest.WithDefaultDataRoot(devtools.Account{
			ID:             "test",
			Name:           "test",
			Home:           home,
			InstallationID: "test",
			LocalData:      home,
			RoamingData:    home,
			Documents:      home,
		}), nil
	}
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

	initial := getWorkerSkills(t, d)
	assert.False(t, initial.GetAutoSync())
	assert.Equal(t, []string{string(skills.TargetAgents)}, initial.GetTargets())
	require.Len(t, initial.GetSkills(), len(skills.Catalog()))
	for _, s := range initial.GetSkills() {
		assert.False(t, s.GetEnabled())
		assert.Equal(t, string(skills.StateNotInstalled), s.GetState())
	}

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

	// Simulate startup auto-sync restoring a deleted enabled skill while preserving a user-edited skill.
	require.NoError(t, os.RemoveAll(filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux")))
	require.NoError(t, os.WriteFile(claudeSkill, []byte("# user custom\n"), 0o644))

	require.NoError(t, svc.newSetupHost().RefreshOnStartup(t.Context()))
	assert.FileExists(t, agentsSkill, "startup auto-sync must reinstall enabled skill")
	gotCustom, err := os.ReadFile(claudeSkill)
	require.NoError(t, err)
	assert.Equal(t, "# user custom\n", string(gotCustom), "startup auto-sync must not overwrite local edits")

	// Dry-run removal leaves disk and state untouched.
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

	agentsReviewPath := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
	claudeReviewPath := filepath.Join(svc.HomeDir, ".claude", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(claudeReviewPath, []byte("# edited in claude\n"), 0o644))

	resp := getWorkerSkills(t, d)
	assert.Equal(t, []string{"agents", "claude"}, resp.GetTargets())
	assert.Equal(t, filepath.Join(svc.HomeDir, ".agents", "skills"), resp.GetPrimarySkillsDir())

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

	review := findSkillStatus(t, resp, "leapmux-review")
	assert.Equal(t, string(skills.StateModified), review.GetState())
	assert.Equal(t, agentsReviewPath, review.GetPath())
	assert.Equal(t, skills.BundledVersion(), review.GetInstalledVersion())
	require.Len(t, review.GetTargets(), 2)
	assert.Equal(t, "agents", review.GetTargets()[0].GetTarget())
	assert.Equal(t, string(skills.StateUpToDate), review.GetTargets()[0].GetState())
	assert.Equal(t, "claude", review.GetTargets()[1].GetTarget())
	assert.Equal(t, string(skills.StateModified), review.GetTargets()[1].GetState())

	core := findSkillStatus(t, resp, "leapmux")
	assert.Equal(t, string(skills.StateUpToDate), core.GetState())
}

func TestWorkerSkills_AtomicDeltasAndOutcomes(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)

	agentsDir := filepath.Join(svc.HomeDir, ".agents", "skills")
	claudeDir := filepath.Join(svc.HomeDir, ".claude", "skills")

	addResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills: []string{"leapmux"},
	})
	require.Len(t, addResp.GetOutcomes(), 1)
	assert.Equal(t, "leapmux", addResp.GetOutcomes()[0].GetName())
	assert.Equal(t, "agents", addResp.GetOutcomes()[0].GetTarget())
	assert.Equal(t, string(skills.ActionInstalled), addResp.GetOutcomes()[0].GetAction())
	assert.Equal(t, filepath.Join(agentsDir, "leapmux", "SKILL.md"), addResp.GetOutcomes()[0].GetPath())

	addTargetResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddTargets: []string{"claude"},
	})
	assert.Equal(t, []string{"agents", "claude"}, addTargetResp.GetState().GetTargets())
	require.Len(t, addTargetResp.GetOutcomes(), 1)
	assert.FileExists(t, filepath.Join(claudeDir, "leapmux", "SKILL.md"))

	allNames := skills.Names()
	addAllResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddAllSkills: true,
	})
	for _, s := range addAllResp.GetState().GetSkills() {
		assert.True(t, s.GetEnabled(), "skill %s should be enabled", s.GetName())
		assert.Equal(t, string(skills.StateUpToDate), s.GetState(), "skill %s should be up_to_date", s.GetName())
	}
	assert.Len(t, addAllResp.GetOutcomes(), (len(allNames)-1)*2)

	remTargetResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveTargets: []string{"claude"},
	})
	assert.Equal(t, []string{"agents"}, remTargetResp.GetState().GetTargets())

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
	assert.Equal(t, string(skills.ActionRemoved), forceRemove.GetOutcomes()[0].GetAction())
	_, statErr := os.Stat(agentsReviewPath)
	assert.ErrorIs(t, statErr, os.ErrNotExist)

	removeAllResp := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveAllSkills: true,
	})
	assert.Len(t, removeAllResp.GetOutcomes(), len(allNames))
	for _, s := range removeAllResp.GetState().GetSkills() {
		assert.False(t, s.GetEnabled())
		assert.Equal(t, string(skills.StateNotInstalled), s.GetState())
	}
}

func TestWorkerSkills_StrictConflictsAndErrorCodes(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)

	// Unknown skill returns NotFound.
	w := newTestWriter()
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

	// Locally modified skill returns Aborted under StrictConflicts while unrelated skill succeeds.
	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AddSkills: []string{"leapmux-review"}})
	reviewPath := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(reviewPath, []byte("# user modified\n"), 0o644))

	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills:       []string{"leapmux-review"},
		StrictConflicts: true,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Aborted), w.errors[0].code)

	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddSkills:       []string{"leapmux"},
		StrictConflicts: true,
	})
	gotReview, err := os.ReadFile(reviewPath)
	require.NoError(t, err)
	assert.Equal(t, "# user modified\n", string(gotReview))

	// StrictConflicts on RemoveSkills returns Aborted for modified skill.
	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		RemoveSkills:    []string{"leapmux-review"},
		StrictConflicts: true,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Aborted), w.errors[0].code)
	assert.True(t, findSkillStatus(t, getWorkerSkills(t, d), "leapmux-review").GetEnabled())

	// Unmanaged skill directory returns Aborted under StrictConflicts.
	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{RemoveSkills: []string{"leapmux"}})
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

func TestWorkerSkills_NilRequestAndDiffOutput(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)

	got, code, err := svc.updateWorkerSkills(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, codes.OK, code)
	assert.Empty(t, got.GetOutcomes())
	assert.False(t, got.GetState().GetAutoSync())

	// DiffWorkerSkills returns unified diff for edited skill.
	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AddSkills: []string{"leapmux-review"}})
	skillPath := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(skillPath, []byte("# local edit\n"), 0o644))

	diffWriter := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, &leapmuxv1.DiffWorkerSkillsRequest{SkillNames: []string{"leapmux-review"}}, diffWriter)
	require.Empty(t, diffWriter.errors)
	require.Len(t, diffWriter.responses, 1)
	var diff leapmuxv1.DiffWorkerSkillsResponse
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
	assert.Equal(t, skillPath, reply.Results[0].Path)
	assert.NotEmpty(t, reply.Results[0].Files)
}

func TestWorkerSkillsKeepsAnEmptySelectionAfterRestart(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)

	installed := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{AddSkills: []string{"leapmux-review"}})
	require.Empty(t, installed.GetFailure())

	// Explicitly removing the last target persists "skill_targets": [] in state.json.
	cleared := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{RemoveTargets: []string{"agents"}})
	assert.Empty(t, cleared.GetState().GetTargets())
	assert.Empty(t, cleared.GetState().GetConfiguredTargets())

	// Restarting a second Worker service sharing the same account state keeps empty targets.
	restarted, newDispatcher, _ := setupTestService(t)
	restarted.HomeDir, restarted.DataDir = svc.HomeDir, svc.DataDir
	restarted.WorkerID, restarted.SetupAccount = svc.WorkerID, svc.SetupAccount
	restarted.StartSetupRefresh(t.Context())
	<-restarted.SetupStartupDone()

	reloaded := getWorkerSkills(t, newDispatcher)
	assert.Empty(t, reloaded.GetTargets())
	assert.Empty(t, reloaded.GetConfiguredTargets())
}

func TestWorkerSkillsAndDevtoolsShareStateJSON(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	setupGrant := authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_SETUP).Close()

	dispatchSetup := func(method string, msg proto.Message) *testResponseWriter {
		t.Helper()
		return setupDispatch(t, d, "user-1", setupGrant, method, msg)
	}

	// 1. UpdateWorkerSkills turns on auto-sync and installs selected skills into state.json.
	autoSync := true
	updated := updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{
		AutoSync:            &autoSync,
		UpdateEnabledSkills: true,
		EnabledSkills:       []string{"leapmux", "leapmux-review"},
		Targets:             []string{"agents"},
		SyncNow:             true,
	})
	require.Empty(t, updated.GetFailure())

	// GetDevtools reads the same state.json and reports Agents ON with 2 installed skills.
	getW := dispatchSetup(leapmuxv1connect.WorkerSystemServiceGetDevtoolsProcedure, &leapmuxv1.GetDevtoolsRequest{})
	require.Empty(t, getW.errors)
	require.Len(t, getW.responses, 1)
	var devToolsResp leapmuxv1.GetDevtoolsResponse
	require.NoError(t, proto.Unmarshal(getW.responses[0].GetPayload(), &devToolsResp))
	assert.Equal(t, leapmuxv1.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, devToolsResp.GetStatus().GetAgents().GetState())
	assert.Equal(t, uint32(2), devToolsResp.GetStatus().GetAgents().GetSkillHealth().GetCurrent())

	// 2. A failed UpdateWorkerSkills blocked by a non-directory file returns an error and leaves state.json untouched.
	blocker := filepath.Join(svc.HomeDir, ".claude", "skills")
	require.NoError(t, os.MkdirAll(filepath.Dir(blocker), 0o755))
	require.NoError(t, os.WriteFile(blocker, []byte("not a dir"), 0o600))
	failW := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, &leapmuxv1.UpdateWorkerSkillsRequest{
		AddTargets: []string{"claude"},
		SyncNow:    true,
	}, failW)
	require.NotEmpty(t, failW.errors)
	assert.Equal(t, []string{"agents"}, getWorkerSkills(t, d).GetConfiguredTargets())
	getAfterFail := dispatchSetup(leapmuxv1connect.WorkerSystemServiceGetDevtoolsProcedure, &leapmuxv1.GetDevtoolsRequest{})
	require.Empty(t, getAfterFail.errors)
	var afterFailResp leapmuxv1.GetDevtoolsResponse
	require.NoError(t, proto.Unmarshal(getAfterFail.responses[0].GetPayload(), &afterFailResp))
	assert.Equal(t, leapmuxv1.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, afterFailResp.GetStatus().GetAgents().GetState())
	require.NoError(t, os.Remove(blocker))

	// 3. SetDevtools (SCOPE_WORKER_SETUP) turning Agents off updates state.json for both RPCs.
	off := false
	setOffW := dispatchSetup(leapmuxv1connect.WorkerSystemServiceSetDevtoolsProcedure, &leapmuxv1.SetDevtoolsRequest{Agents: &off})
	require.Empty(t, setOffW.errors)
	require.Len(t, setOffW.responses, 1)
	var setOffResp leapmuxv1.SetDevtoolsResponse
	require.NoError(t, proto.Unmarshal(setOffW.responses[0].GetPayload(), &setOffResp))
	assert.Equal(t, leapmuxv1.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, setOffResp.GetStatus().GetAgents().GetState())

	wsAfterOff := getWorkerSkills(t, d)
	assert.False(t, wsAfterOff.GetAutoSync())
	for _, s := range wsAfterOff.GetSkills() {
		assert.False(t, s.GetEnabled(), "skill %s should be disabled after SetDevtools(Agents=false)", s.GetName())
	}

	// 4. SetDevtools turning Agents back on enables all bundled skills in both views.
	on := true
	setOnW := dispatchSetup(leapmuxv1connect.WorkerSystemServiceSetDevtoolsProcedure, &leapmuxv1.SetDevtoolsRequest{Agents: &on})
	require.Empty(t, setOnW.errors)
	require.Len(t, setOnW.responses, 1)
	var setOnResp leapmuxv1.SetDevtoolsResponse
	require.NoError(t, proto.Unmarshal(setOnW.responses[0].GetPayload(), &setOnResp))
	assert.Equal(t, leapmuxv1.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, setOnResp.GetStatus().GetAgents().GetState())
	assert.Equal(t, uint32(2*len(skills.Catalog())), setOnResp.GetStatus().GetAgents().GetSkillHealth().GetCurrent())

	wsAfterOn := getWorkerSkills(t, d)
	assert.True(t, wsAfterOn.GetAutoSync())
	for _, s := range wsAfterOn.GetSkills() {
		assert.True(t, s.GetEnabled(), "skill %s should be enabled after SetDevtools(Agents=true)", s.GetName())
	}
	dir := filepath.Join(svc.HomeDir, ".agents", "skills")
	require.FileExists(t, filepath.Join(dir, "leapmux-review", "SKILL.md"))
	updateWorkerSkillsOK(t, d, &leapmuxv1.UpdateWorkerSkillsRequest{UpdateEnabledSkills: true, EnabledSkills: []string{"leapmux"}, SyncNow: true})
	for _, skill := range getWorkerSkills(t, d).GetSkills() {
		assert.Equal(t, skill.GetName() == "leapmux", skill.GetEnabled())
	}
	assert.NoDirExists(t, filepath.Join(dir, "leapmux-review"))
	assert.FileExists(t, filepath.Join(dir, "leapmux", "SKILL.md"))
	subset := dispatchSetup(leapmuxv1connect.WorkerSystemServiceGetDevtoolsProcedure, &leapmuxv1.GetDevtoolsRequest{})
	require.Len(t, subset.responses, 1)
	require.NoError(t, proto.Unmarshal(subset.responses[0].GetPayload(), &devToolsResp))
	assert.Equal(t, uint32(2), devToolsResp.GetStatus().GetAgents().GetSkillHealth().GetCurrent())
	disabled := dispatchSetup(leapmuxv1connect.WorkerSystemServiceSetDevtoolsProcedure, &leapmuxv1.SetDevtoolsRequest{Agents: &off})
	require.Empty(t, disabled.errors)
	assert.False(t, getWorkerSkills(t, d).GetAutoSync())
	assert.NoDirExists(t, filepath.Join(dir, "leapmux"))

}
