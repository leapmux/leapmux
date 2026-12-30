package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// savedAgentCreation exercises the real atomic persistence and publication records.
// Its caller supplies the Git checkpoint that an earlier Worker completed.
func savedAgentCreation(t *testing.T, svc *Service, intent creationStartupIntent) *creationOperation {
	t.Helper()
	request := &leapmuxv1.OpenAgentRequest{Creation: creationIntent("saved"), Launch: &leapmuxv1.AgentLaunch{WorkingDir: intent.Plan.WorkingDir}}
	hash, err := tabcreation.Fingerprint(request)
	require.NoError(t, err)
	op := &creationOperation{coordinator: svc.creations, caller: channel.NewCaller(userid.MustNew("user-1"), authscope.NonAdminGrant()), request: request, publication: &leapmuxv1.TabPublication{Creation: proto.CloneOf(request.GetCreation()), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, hash: hash}
	runtime := &agentCreationRuntime{Startup: intent}
	require.NoError(t, op.persist(runtime, func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
		return q.CreateAgent(ctx, db.CreateAgentParams{ID: "saved", WorkingDir: intent.Plan.PlannedWorkingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Title: "Saved agent", Options: "{}"})
	}))
	published, err := fixturePublishTab(t.Context(), op.publication)
	require.NoError(t, err)
	payload, err := proto.Marshal(published)
	require.NoError(t, err)
	changed, err := svc.Queries.PublishTabCreation(t.Context(), db.PublishTabCreationParams{State: creationPublished, PublicationResult: payload, UserID: "user-1", WorkerID: svc.WorkerID, TabID: "saved", State_2: creationPending})
	require.NoError(t, err)
	require.Equal(t, int64(1), changed)
	if intent.Result != nil && intent.Result.WorktreeID != "" {
		svc.registerTabForWorktree(intent.Result.WorktreeID, leapmuxv1.TabType_TAB_TYPE_AGENT, "saved")
	}
	return op
}

func TestCreationCheckpoint_ValidatesSavedGitIdentityWithoutMutation(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"unchanged", "advanced branch", "replacement repository", "different branch", "deleted tracking"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repository := initRepo(t)
			plan, err := svc.validateGitMode(t.Context(), repository, createWorktreeSetup("feature", ""))
			require.NoError(t, err)
			intent, err := svc.prepareCreationStartup(t.Context(), plan)
			require.NoError(t, err)
			op := savedAgentCreation(t, svc, intent)
			result, err := op.runCreationPhase0(t.Context())
			require.NoError(t, err)
			require.NotNil(t, result.CreatedGitIdentity)
			require.Equal(t, plan.PlannedRegistrationToken, result.CreatedGitIdentity.RegistrationToken)
			svc.GitRepos.Stop()
			switch scenario {
			case "unchanged":
			case "advanced branch":
				run(t, result.WorkingDir, "git", "commit", "--allow-empty", "-m", "advance saved branch")
			case "replacement repository":
				run(t, repository, "git", "worktree", "remove", "--force", result.WorkingDir)
				replacement := initRepo(t)
				require.NoError(t, os.Rename(replacement, result.WorkingDir))
			case "different branch":
				run(t, result.WorkingDir, "git", "checkout", "-b", "replacement-branch")
			case "deleted tracking":
				require.NoError(t, svc.Queries.DeleteWorktree(t.Context(), result.WorktreeID))
			default:
				t.Fatal("unsupported checkpoint scenario")
			}
			marker := filepath.Join(result.WorkingDir, "preserve.txt")
			require.NoError(t, os.WriteFile(marker, []byte("preserve existing files\n"), 0o600))
			headBefore, err := gitutil.Output(t.Context(), result.WorkingDir, "rev-parse", "HEAD")
			require.NoError(t, err)
			branchBefore, err := gitutil.Output(t.Context(), result.WorkingDir, "branch", "--show-current")
			require.NoError(t, err)
			recovered, recoveryErr := op.runCreationPhase0(t.Context())
			if scenario == "unchanged" || scenario == "advanced branch" {
				require.NoError(t, recoveryErr)
				assert.Equal(t, result.WorktreeID, recovered.WorktreeID)
				assert.False(t, recovered.Rollback.HasPartialMutation(), "a recovered checkpoint gains no deletion rights")
			} else {
				require.Error(t, recoveryErr, "a saved path alone does not establish Git identity")
			}
			content, err := os.ReadFile(marker)
			require.NoError(t, err)
			assert.Equal(t, "preserve existing files\n", string(content))
			headAfter, err := gitutil.Output(t.Context(), result.WorkingDir, "rev-parse", "HEAD")
			require.NoError(t, err)
			assert.Equal(t, headBefore, headAfter)
			branchAfter, err := gitutil.Output(t.Context(), result.WorkingDir, "branch", "--show-current")
			require.NoError(t, err)
			assert.Equal(t, strings.TrimSpace(branchBefore), strings.TrimSpace(branchAfter))
		})
	}
}

func TestCreationCheckpoint_RejectsDirectoryReplacedByFile(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	directory := filepath.Join(t.TempDir(), "working")
	require.NoError(t, os.Mkdir(directory, 0o700))
	plan := gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}
	op := savedAgentCreation(t, svc, creationStartupIntent{Plan: plan, Started: true, Result: &gitModeResult{WorkingDir: directory}})
	require.NoError(t, os.Remove(directory))
	require.NoError(t, os.WriteFile(directory, []byte("replacement file\n"), 0o600))
	_, err := op.runCreationPhase0(t.Context())
	require.Error(t, err)
	content, err := os.ReadFile(directory)
	require.NoError(t, err)
	assert.Equal(t, "replacement file\n", string(content))
}

func TestCreationRuntime_SaveRuntimeStoresObjectEnvelope(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	directory := t.TempDir()
	op := savedAgentCreation(t, svc, creationStartupIntent{Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}})
	op.runtime.startupIntent().Started = true
	require.NoError(t, op.saveRuntime(t.Context()))
	assertStoredCreationRuntime(t, op)
}

func TestCreationRuntime_CheckpointPhase0StoresObjectEnvelope(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	directory := t.TempDir()
	op := savedAgentCreation(t, svc, creationStartupIntent{Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}})
	result := gitModeResult{WorkingDir: directory}
	op.runtime.startupIntent().Started = true
	op.runtime.startupIntent().Result = &result
	require.NoError(t, op.checkpointPhase0(t.Context(), result))
	assertStoredCreationRuntime(t, op)
}

func assertStoredCreationRuntime(t *testing.T, op *creationOperation) {
	t.Helper()
	row, err := op.coordinator.svc.Queries.GetTabCreation(t.Context(), op.dbKey())
	require.NoError(t, err)
	var envelope struct {
		Runtime  map[string]json.RawMessage
		Scopes   []leapmuxv1.Scope
		Unscoped bool
	}
	require.NoError(t, json.Unmarshal(row.RuntimePayload, &envelope))
	require.NotNil(t, envelope.Runtime)
	var startup creationStartupIntent
	require.NoError(t, json.Unmarshal(envelope.Runtime["Startup"], &startup))
	assert.Equal(t, *op.runtime.startupIntent(), startup)
	assert.Equal(t, op.caller.Scopes.Scopes(), envelope.Scopes)
	assert.Equal(t, op.caller.Scopes.IsUnscoped(), envelope.Unscoped)
}

func TestCreationRecoveryChecksPinPathsAndCreatedWorktree(t *testing.T) {
	t.Parallel()
	t.Run("started worktree mutation", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repository := initRepo(t)
		pin, err := capturePin(ctx, repository)
		require.NoError(t, err)
		plan, err := svc.validateGitMode(ctx, pin.Path, createWorktreeSetup("interrupted-pin", ""))
		require.NoError(t, err)
		plan.PinnedSource = pin
		intent, err := svc.prepareCreationStartup(ctx, plan)
		require.NoError(t, err)
		intent.Started = true
		run(t, repository, "git", "branch", plan.BranchName, intent.ExpectedCommit)
		op := savedAgentCreation(t, svc, intent)
		redirectGitDirectory(t, pin.Identity.Git.GitDir)

		_, err = op.runCreationPhase0(ctx)
		require.ErrorIs(t, err, errPinChanged)
		require.NoDirExists(t, plan.WorktreePath)
	})
	t.Run("interrupted after creating destination", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repository := initRepo(t)
		source := filepath.Join(t.TempDir(), "source")
		run(t, repository, "git", "worktree", "add", "-b", "source", source)
		pin, err := capturePin(ctx, source)
		require.NoError(t, err)
		plan, err := svc.validateGitMode(ctx, pin.Path, createWorktreeSetup("interrupted-after-add", ""))
		require.NoError(t, err)
		plan.PinnedSource = pin
		intent, err := svc.prepareCreationStartup(ctx, plan)
		require.NoError(t, err)
		intent.Started = true
		op := savedAgentCreation(t, svc, intent)
		assertStoredCreationRuntime(t, op)
		run(t, repository, "git", "worktree", "add", "-b", plan.BranchName, plan.WorktreePath, intent.ExpectedCommit)
		svc.beforeGitIndexLockFn = func(gitDir string) {
			require.Equal(t, pin.Identity.Git.CommonDir, gitDir)
			run(t, repository, "git", "worktree", "move", source, source+"-kept")
			run(t, repository, "git", "worktree", "add", "-b", "replacement", source)
			require.Equal(t, intent.ExpectedCommit, strings.TrimSpace(run(t, plan.WorktreePath, "git", "rev-parse", "HEAD")))
		}

		_, err = op.runCreationPhase0(ctx)
		require.ErrorIs(t, err, errPinChanged)
		require.DirExists(t, plan.WorktreePath)
		require.Nil(t, op.runtime.startupIntent().Result)
	})
	t.Run("saved pinned directory", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		dir := filepath.Join(t.TempDir(), "pinned")
		require.NoError(t, os.Mkdir(dir, 0o700))
		pin, err := capturePin(ctx, dir)
		require.NoError(t, err)
		plan := gitModePlan{Mode: gitModeUseCurrent, WorkingDir: pin.Path, PlannedWorkingDir: pin.Path, PinnedSource: pin}
		intent := creationStartupIntent{Plan: plan, Started: true, Result: &gitModeResult{WorkingDir: pin.Path}}
		op := savedAgentCreation(t, svc, intent)
		require.NoError(t, os.Rename(dir, dir+"-old"))
		require.NoError(t, os.Mkdir(dir, 0o700))

		recovered, err := op.runCreationPhase0(ctx)
		require.NoError(t, err)
		require.Equal(t, pin.Path, recovered.WorkingDir)
	})
	t.Run("saved independent destination", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repository := initRepo(t)
		source := filepath.Join(t.TempDir(), "source")
		run(t, repository, "git", "worktree", "add", "-b", "source", source)
		pin, err := capturePin(ctx, source)
		require.NoError(t, err)
		plan, err := svc.validateGitMode(ctx, pin.Path, createWorktreeSetup("saved-destination", ""))
		require.NoError(t, err)
		plan.PinnedSource = pin
		intent, err := svc.prepareCreationStartup(ctx, plan)
		require.NoError(t, err)
		op := savedAgentCreation(t, svc, intent)
		result, err := op.runCreationPhase0(ctx)
		require.NoError(t, err)
		require.NotNil(t, result.CreatedDirectory)
		require.NotNil(t, result.CreatedGitIdentity)
		row, err := svc.Queries.GetTabCreation(ctx, op.dbKey())
		require.NoError(t, err)
		inputs, err := decodeCreationRecoveryInputs(row.RuntimePayload)
		require.NoError(t, err)
		var runtime agentCreationRuntime
		require.NoError(t, json.Unmarshal(inputs.Runtime, &runtime))
		require.Equal(t, result.CreatedDirectory, runtime.Startup.Result.CreatedDirectory)
		require.Equal(t, result.CreatedGitIdentity, runtime.Startup.Result.CreatedGitIdentity)
		var checkpoint map[string]json.RawMessage
		raw, err := json.Marshal(runtime.Startup.Result)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &checkpoint))
		checkpoint["CreatedDirectory"] = simulateRemount(t, checkpoint["CreatedDirectory"], "volume", "ID")
		checkpoint["CreatedGitIdentity"] = simulateRemount(t, checkpoint["CreatedGitIdentity"], "index", "gitDirID", "commonDirID")
		raw, err = json.Marshal(checkpoint)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &runtime.Startup.Result))
		op.runtime = &runtime
		restored, err := op.runCreationPhase0(ctx)
		require.NoError(t, err)
		require.Equal(t, result.WorktreeID, restored.WorktreeID)
		require.Zero(t, restored.Rollback)
		require.NoError(t, os.Rename(source, source+"-old"))
		require.NoError(t, os.Mkdir(source, 0o700))
		require.ErrorIs(t, pin.verify(ctx), errPinChanged)

		recovered, err := op.runCreationPhase0(ctx)
		require.NoError(t, err)
		require.Equal(t, result.WorkingDir, recovered.WorkingDir)
		require.NoError(t, svc.verifyCreatedGitBeforeLaunch(ctx, recovered))
		for _, missing := range []string{"absent", "malformed", "mismatched", "path"} {
			incomplete := recovered
			git := *recovered.CreatedGitIdentity
			switch missing {
			case "absent":
				git.RegistrationToken = ""
			case "malformed":
				git.RegistrationToken = "short"
			case "mismatched":
				git.RegistrationToken = id.Generate()
			case "path":
				git.GitDir = t.TempDir()
			}
			incomplete.CreatedGitIdentity = &git
			require.ErrorIs(t, svc.verifyCreatedGitBeforeLaunch(ctx, incomplete), errSelectedWorktreeChanged, missing)
		}
		for _, gitDir := range []string{result.CreatedGitIdentity.CommonDir, result.CreatedGitIdentity.GitDir} {
			originalGit := filepath.Join(t.TempDir(), "original-git")
			require.NoError(t, os.Rename(gitDir, originalGit))
			require.NoError(t, os.CopyFS(gitDir, os.DirFS(originalGit)))
			require.Equal(t, intent.ExpectedCommit, strings.TrimSpace(run(t, result.WorkingDir, "git", "rev-parse", "HEAD")))
			_, err = op.runCreationPhase0(ctx)
			require.NoError(t, err)
			require.NoError(t, svc.verifyCreatedGitBeforeLaunch(ctx, recovered))
			require.NoError(t, os.Remove(filepath.Join(result.CreatedGitIdentity.GitDir, "leapmux", "worktree-id")))
			_, err = op.runCreationPhase0(ctx)
			require.ErrorIs(t, err, errSelectedWorktreeChanged)
			require.ErrorIs(t, svc.verifyCreatedGitBeforeLaunch(ctx, recovered), errSelectedWorktreeChanged)
			require.NoError(t, os.Rename(gitDir, filepath.Join(t.TempDir(), "replacement-git")))
			require.NoError(t, os.Rename(originalGit, gitDir))
		}
		require.NoError(t, os.Rename(result.WorkingDir, result.WorkingDir+"-old"))
		require.NoError(t, os.Mkdir(result.WorkingDir, 0o700))
		_, err = op.runCreationPhase0(ctx)
		require.Error(t, err)
		require.ErrorIs(t, svc.verifyCreatedGitBeforeLaunch(ctx, recovered), errSelectedWorktreeChanged)
	})
}

func TestCreationCheckpointRegistrationEvidence(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	ctx := t.Context()
	plan, err := svc.validateGitMode(ctx, repo, createWorktreeSetup("registered", ""))
	require.NoError(t, err)
	intent, err := svc.prepareCreationStartup(ctx, plan)
	require.NoError(t, err)
	op := savedAgentCreation(t, svc, intent)
	for _, token := range []string{"", "invalid"} {
		invalid := intent
		invalid.Plan.PlannedRegistrationToken = token
		_, _, err := op.recoverCreationGit(ctx, &invalid)
		require.Error(t, err)
		_, err = svc.executeCreateWorktree(ctx, invalid.Plan)
		require.Error(t, err)
		require.NoDirExists(t, plan.WorktreePath)
		require.False(t, localBranchExists(t, repo, "registered"))
	}
	result, err := op.runCreationPhase0(ctx)
	require.NoError(t, err)
	for _, change := range []func(*gitModeResult){
		func(r *gitModeResult) { r.CreatedDirectory = nil },
		func(r *gitModeResult) { r.CreatedGitIdentity = nil },
		func(r *gitModeResult) { r.WorktreeID = "" },
		func(r *gitModeResult) {
			copy := *r.CreatedGitIdentity
			copy.RegistrationToken = id.Generate()
			r.CreatedGitIdentity = &copy
		},
	} {
		bad := result
		change(&bad)
		require.Error(t, op.validateSavedCheckpoint(ctx, &intent, bad))
	}
}

func TestCreationRecoveryBeforeFirstGitMutation(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	plan, err := svc.validateGitMode(t.Context(), repo, createWorktreeSetup("resumed", ""))
	require.NoError(t, err)
	intent, err := svc.prepareCreationStartup(t.Context(), plan)
	require.NoError(t, err)
	intent.Started = true
	op := savedAgentCreation(t, svc, intent)
	result, err := op.runCreationPhase0(t.Context())
	require.NoError(t, err)
	require.Equal(t, plan.PlannedRegistrationToken, result.CreatedGitIdentity.RegistrationToken)
	require.False(t, result.Rollback.HasPartialMutation(), "an interrupted intent never recovers rollback authority")
	require.False(t, op.runtime.startupIntent().Result.Rollback.HasPartialMutation())
}
