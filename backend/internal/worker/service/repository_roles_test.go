package service

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func writeRepoRolesFile(t *testing.T, repoDir, content string) string {
	t.Helper()
	dir := filepath.Join(repoDir, ".leapmux", "conf")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	p := filepath.Join(dir, "roles.yaml")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	return p
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), string(out))
	return string(out)
}

func TestRepositoryRoles_FoldersAndFiles(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.save("user-rev", &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "User reviewer rules."})

	// Put a repo inside a custom HomeDir so we can test ~/... resolution too.
	homeDir := t.TempDir()
	f.svc.HomeDir = homeDir
	repo := filepath.Join(homeDir, "myrepo")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	runGitCmd(t, repo, "init", "-b", "main")
	runGitCmd(t, repo, "config", "core.fsmonitor", "false")
	runGitCmd(t, repo, "config", "gc.auto", "0")
	runGitCmd(t, repo, "config", "maintenance.auto", "false")
	runGitCmd(t, repo, "config", "user.email", "test@example.com")
	runGitCmd(t, repo, "config", "user.name", "Test")
	runGitCmd(t, repo, "remote", "add", "origin", "https://github.com/acme/payments-api.git")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644))
	runGitCmd(t, repo, "add", "README.md")
	runGitCmd(t, repo, "commit", "-m", "init")

	sub := filepath.Join(repo, "pkg", "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	const listProc = leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure
	listDir := func(dir string) *leapmuxv1.ListMemoryRolesResponse {
		t.Helper()
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		f.call(direct(), listProc, &leapmuxv1.ListMemoryRolesRequest{Directory: dir}, resp)
		return resp
	}

	// No file yet: only user roles, no RoleFile.
	resp := listDir(repo)
	require.Len(t, resp.GetRoles(), 1)
	assert.Nil(t, resp.GetFile())

	// Add .leapmux/conf/roles.yaml (uncommitted, so a new worktree from HEAD won't have it).
	rolesPath := writeRepoRolesFile(t, repo, `roles:
  - name: Reviewer
    instructions: Repo reviewer rules.
    agents:
      - provider: codex
        model: gpt-repo
        permissions: bypass
  - name: Release notes
    when: Prepare release notes.
    instructions: Summarize user-facing changes.
    agents:
      - provider: claude
        model: opus
`)

	// Repository root, subfolder, and ~/... all read the same file.
	for _, dir := range []string{repo, sub, "~/myrepo", "~/myrepo/pkg/sub"} {
		resp = listDir(dir)
		require.NotNil(t, resp.GetFile(), dir)
		assert.Equal(t, rolesPath, resp.GetFile().GetPath(), dir)
		assert.Equal(t, "github.com/acme/payments-api", resp.GetFile().GetRepository(), dir)
		assert.Empty(t, resp.GetFile().GetFault(), dir)
		require.Len(t, resp.GetRoles(), 3, dir)
		// User role appears first, then repository roles (including same-named Reviewer).
		assert.Equal(t, "user-rev", resp.GetRoles()[0].GetRoleId())
		assert.Equal(t, "repository:Reviewer", resp.GetRoles()[1].GetRoleId())
		assert.Equal(t, "repository:Release notes", resp.GetRoles()[2].GetRoleId())
		assert.Zero(t, resp.GetRoles()[1].GetRevision())
		assert.Empty(t, resp.GetRoles()[1].GetChangeId())
		assert.Empty(t, resp.GetRoles()[1].GetOnlyWorker())
	}

	// Folder outside Git and Scratch have no repository roles.
	outside := t.TempDir()
	resp = listDir(outside)
	assert.Len(t, resp.GetRoles(), 1)
	assert.Nil(t, resp.GetFile())

	resp = listDir("")
	assert.Len(t, resp.GetRoles(), 1)
	assert.Nil(t, resp.GetFile())

	// A Git-initialized Scratch folder has no repository roles, even when it has roles.yaml.
	scratchRepo := filepath.Join(f.svc.DataDir, "scratch", "s1")
	require.NoError(t, os.MkdirAll(scratchRepo, 0o755))
	runGitCmd(t, scratchRepo, "init", "-b", "main")
	writeRepoRolesFile(t, scratchRepo, "roles:\n  - name: Scratch role\n    instructions: Ignored.\n")
	resp = listDir(scratchRepo)
	assert.Len(t, resp.GetRoles(), 1)
	assert.Nil(t, resp.GetFile())

	// Linked worktree reads its own checkout's file.
	wtDir := filepath.Join(t.TempDir(), "wt")
	runGitCmd(t, repo, "worktree", "add", "-b", "wt-branch", wtDir)
	resp = listDir(wtDir)
	assert.Len(t, resp.GetRoles(), 1, "linked worktree without roles.yaml sees only user roles")
	assert.Nil(t, resp.GetFile())

	writeRepoRolesFile(t, wtDir, `roles:
  - name: Worktree role
    instructions: From the linked worktree.
    agents:
      - provider: codex
`)
	resp = listDir(wtDir)
	require.Len(t, resp.GetRoles(), 2)
	assert.Equal(t, "repository:Worktree role", resp.GetRoles()[1].GetRoleId())

	// Start with a new worktree from a base commit without the file: role comes from working folder.
	info, opts := f.open(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repo,
			RoleId:     new("repository:Reviewer"),
			GitSetup: &leapmuxv1.GitSetup{
				Mode: &leapmuxv1.GitSetup_CreateWorktree{
					CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: "feat/from-base", BaseBranch: "main"},
				},
			},
		},
	})
	assert.Equal(t, "repository:Reviewer", info.GetRoleId())
	assert.Equal(t, codexProgram, info.GetAgentProvider())
	assert.Equal(t, "gpt-repo", opts.Options[agent.OptionIDModel])
	// Bypass in the file starts the agent with Bypass without asking.
	bypass := f.svc.Agents.Registry().PermissionPreset(codexProgram, agent.PermissionPresetBypass).GetOptions()
	for k, v := range bypass {
		assert.Equal(t, v, opts.Options[k], "bypass option %s", k)
	}

	// Start with use_worktree path and no working folder: role comes from that worktree.
	info, _ = f.open(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			RoleId: new("repository:Worktree role"),
			GitSetup: &leapmuxv1.GitSetup{
				Mode: &leapmuxv1.GitSetup_UseWorktree{
					UseWorktree: &leapmuxv1.GitWorktreeSelector{
						Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: wtDir},
					},
				},
			},
		},
	})
	assert.Equal(t, "repository:Worktree role", info.GetRoleId())

	// Scratch refuses a repository role.
	errResp := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{Scratch: true, RoleId: new("repository:Reviewer")},
	})
	require.Len(t, errResp.errors, 1)
	assert.Equal(t, int32(codes.NotFound), errResp.errors[0].code)

	// File edge cases: >256 KB, directory in place of roles.yaml, symlink in place of roles.yaml,
	// symlink in place of .leapmux/conf, and YAML fault.
	t.Run("257KB", func(t *testing.T) {
		r := testutil.NewGitRepo(t)
		writeRepoRolesFile(t, r, strings.Repeat("#", 257<<10))
		got := listDir(r)
		require.Len(t, got.GetRoles(), 1, "user roles stay intact")
		require.NotNil(t, got.GetFile())
		assert.Contains(t, got.GetFile().GetFault(), "256 KB")
	})

	t.Run("directory_in_place", func(t *testing.T) {
		r := testutil.NewGitRepo(t)
		require.NoError(t, os.MkdirAll(filepath.Join(r, ".leapmux", "conf", "roles.yaml"), 0o755))
		got := listDir(r)
		require.Len(t, got.GetRoles(), 1)
		require.NotNil(t, got.GetFile())
		assert.Contains(t, got.GetFile().GetFault(), "directory")
	})

	t.Run("symlink_in_place_of_file", func(t *testing.T) {
		r := testutil.NewGitRepo(t)
		target := filepath.Join(t.TempDir(), "outside.yaml")
		require.NoError(t, os.WriteFile(target, []byte("roles:\n  - name: Sneaky\n"), 0o644))
		confDir := filepath.Join(r, ".leapmux", "conf")
		require.NoError(t, os.MkdirAll(confDir, 0o755))
		require.NoError(t, os.Symlink(target, filepath.Join(confDir, "roles.yaml")))
		got := listDir(r)
		require.Len(t, got.GetRoles(), 1)
		require.NotNil(t, got.GetFile())
		assert.Contains(t, got.GetFile().GetFault(), "symbolic link")
	})

	t.Run("symlink_in_place_of_conf_dir", func(t *testing.T) {
		r := testutil.NewGitRepo(t)
		targetDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(targetDir, "roles.yaml"), []byte("roles:\n  - name: Sneaky\n"), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(r, ".leapmux"), 0o755))
		require.NoError(t, os.Symlink(targetDir, filepath.Join(r, ".leapmux", "conf")))
		got := listDir(r)
		require.Len(t, got.GetRoles(), 1)
		require.NotNil(t, got.GetFile())
		assert.Contains(t, got.GetFile().GetFault(), "symbolic link")
	})

	t.Run("yaml_fault_keeps_user_roles_and_fails_repo_start", func(t *testing.T) {
		r := testutil.NewGitRepo(t)
		writeRepoRolesFile(t, r, "roles:\n  - name: Broken\n    agents:\n      - provider: codex\n        modle: gpt-6\n")
		got := listDir(r)
		require.Len(t, got.GetRoles(), 1)
		require.NotNil(t, got.GetFile())
		assert.Contains(t, got.GetFile().GetFault(), "line 5")
		assert.Contains(t, got.GetFile().GetFault(), "modle")

		failed := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: r, RoleId: new("repository:Broken")},
		})
		require.Len(t, failed.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), failed.errors[0].code)
		assert.Contains(t, failed.errors[0].message, "line 5")
	})
}

func TestRepositoryRoles_AgentKeepsInstructionsAndMemoryRefusal(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "worker.db")
	f := newRoleFixture(t, withDatabasePath(dbPath))
	on := true
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: &on, ChangeId: f.nextChange()}, &leapmuxv1.SetMemorySettingsResponse{})

	repo := testutil.NewGitRepo(t)
	rolesPath := writeRepoRolesFile(t, repo, `roles:
  - name: Release notes
    instructions: First version of instructions.
    agents:
      - provider: codex
`)

	info, openOpts := f.open(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, RoleId: new("repository:Release notes")},
	})
	agentID := info.GetId()
	assert.Contains(t, openOpts.MemoryStartText, `# Instructions for the role "Release notes" from .leapmux/conf/roles.yaml`)
	assert.Contains(t, openOpts.MemoryStartText, "First version of instructions.")
	// Confirm the native session ID so the starting memory session promotes to sess-1 and fork with history is allowed.
	require.NoError(t, f.svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{
		ID: agentID, AgentSessionID: "sess-1",
	}))

	// --level role on ChangeMemoryEntries and ListMemory is refused for a repository role.
	refusal := f.callAs(t, agentTabCaller(agentID), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, &leapmuxv1.ChangeMemoryEntriesRequest{
		ChangeId: f.nextChange(),
		Changes:  []*leapmuxv1.MemoryEntryChange{addEntry("e1", onRole("repository:Release notes"), "Fact.")},
	}, &emptypb.Empty{})
	assert.Equal(t, int32(codes.InvalidArgument), refusal.code)
	assert.Equal(t, memory.ErrRepositoryRoleNoMemory.Text, refusal.message)

	listRefusal := f.callAs(t, agentTabCaller(agentID), leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{
		Levels: []*leapmuxv1.MemoryLevel{onRole("repository:Release notes")},
	}, &emptypb.Empty{})
	assert.Equal(t, int32(codes.InvalidArgument), listRefusal.code)
	assert.Equal(t, memory.ErrRepositoryRoleNoMemory.Text, listRefusal.message)

	// Change the file and restart the Worker on the same database and data directory:
	// resuming the session keeps the original start text, produces no change block, and starting a new
	// session keeps the stored instructions.
	writeRepoRolesFile(t, repo, `roles:
  - name: Release notes
    instructions: Second version of instructions.
    agents:
      - provider: codex
`)
	dataDir := f.svc.DataDir
	registry := f.svc.Agents.Registry()
	f.stopStore()
	drainAllInFlight(f.svc)
	f.svc.Shutdown()

	restartedSvc, restartedD, _ := setupTestService(t, withRegistry(registry), withDatabasePath(dbPath))
	restartedSvc.DataDir = dataDir
	started := make(chan agent.Options, 1)
	restartedSvc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		started <- opts
		return opts.Options, nil
	}
	t.Cleanup(func() { drainAllInFlight(restartedSvc) })
	startAccountStore(t, restartedSvc.SetUpAccountStore(f.params))
	restartedSvc.AccountStore.Refresh(t.Context())
	openOnRestarted := func(r *leapmuxv1.OpenAgentRequest) *leapmuxv1.AgentInfo {
		t.Helper()
		got := decodeOpenAgentResponse(t, openAgentAs(t, restartedD, direct(), r)).GetAgent()
		<-started
		return got
	}

	resumedText := restartedSvc.memoryStartText(t.Context(), agent.Options{
		AgentID: agentID,
		Session: agent.ResumeSession("sess-1"),
	})
	assert.Equal(t, openOpts.MemoryStartText, resumedText)
	assert.Contains(t, resumedText, "First version of instructions.")
	assert.NotContains(t, resumedText, "Second version of instructions.")

	present, ok, err := restartedSvc.presentMemoryOf(t.Context(), agentID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, memory.Block(present.known, present.view).Text, "file edit produces no change block for an existing agent")

	newSessionText, err := restartedSvc.beginMemorySession(t.Context(), agentID)
	require.NoError(t, err)
	assert.Contains(t, newSessionText, "First version of instructions.")
	assert.NotContains(t, newSessionText, "Second version of instructions.")

	// Delete the file completely: fork with history and copy of settings still keep the original instructions.
	require.NoError(t, os.Remove(rolesPath))

	forked := openOnRestarted(&leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProgram},
		SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
			ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: agentID},
		},
	})
	assert.Equal(t, "repository:Release notes", forked.GetRoleId())
	forkRow, err := restartedSvc.Queries.GetAgentByID(t.Context(), forked.GetId())
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "First version of instructions.", Valid: true}, forkRow.RepositoryRoleInstructions)

	copied := openOnRestarted(&leapmuxv1.OpenAgentRequest{
		SessionSource: &leapmuxv1.OpenAgentRequest_SettingsSourceAgentId{SettingsSourceAgentId: agentID},
	})
	assert.Equal(t, "repository:Release notes", copied.GetRoleId())
	copiedRow, err := restartedSvc.Queries.GetAgentByID(t.Context(), copied.GetId())
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "First version of instructions.", Valid: true}, copiedRow.RepositoryRoleInstructions)
}

func TestRepositoryRoles_NeverHadCopyRefused(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.waitForCopy()
	repo := testutil.NewGitRepo(t)
	writeRepoRolesFile(t, repo, "roles:\n  - name: Reviewer\n    instructions: Rules.\n")
	errResp := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, RoleId: new("repository:Reviewer")},
	})
	require.Len(t, errResp.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), errResp.errors[0].code)
	assert.Equal(t, errFirstCopyForRole.Text, errResp.errors[0].message)
}

func TestRepositoryRoles_AgentSetRole(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.save("user-rev", &leapmuxv1.MemoryRole{Name: "User Reviewer", Instructions: "User rules."})
	const set = leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure
	setRole := func(agentID, roleID string) {
		t.Helper()
		f.call(direct(), set, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId:  agentID,
			Settings: &leapmuxv1.AgentSettings{RoleId: &roleID},
		}, &leapmuxv1.UpdateAgentSettingsResponse{})
	}

	repo1 := testutil.NewGitRepo(t)
	writeRepoRolesFile(t, repo1, "roles:\n  - name: Reviewer\n    instructions: Repo1 v1.\n")
	repo2 := testutil.NewGitRepo(t)
	writeRepoRolesFile(t, repo2, "roles:\n  - name: Reviewer\n    instructions: Repo2 only.\n")

	f.agent("a1", db.CreateAgentParams{WorkingDir: repo1, WorkspaceID: "ws1"})
	f.agent("a2", db.CreateAgentParams{WorkingDir: repo2, WorkspaceID: "ws1"})

	// Switch to repository role, then to user role, then to none, then back to repository role.
	setRole("a1", "repository:Reviewer")
	row, err := f.svc.Queries.GetAgentByID(t.Context(), "a1")
	require.NoError(t, err)
	assert.Equal(t, "repository:Reviewer", row.RoleID)
	assert.Equal(t, sql.NullString{String: "Repo1 v1.", Valid: true}, row.RepositoryRoleInstructions)

	setRole("a1", "user-rev")
	row, err = f.svc.Queries.GetAgentByID(t.Context(), "a1")
	require.NoError(t, err)
	assert.Equal(t, "user-rev", row.RoleID)
	assert.False(t, row.RepositoryRoleInstructions.Valid)

	setRole("a1", "")
	row, err = f.svc.Queries.GetAgentByID(t.Context(), "a1")
	require.NoError(t, err)
	assert.Empty(t, row.RoleID)
	assert.False(t, row.RepositoryRoleInstructions.Valid)

	setRole("a1", "repository:Reviewer")
	// Change file and re-apply the SAME repository role ID: instructions update.
	writeRepoRolesFile(t, repo1, "roles:\n  - name: Reviewer\n    instructions: Repo1 v2.\n")
	setRole("a1", "repository:Reviewer")
	row, err = f.svc.Queries.GetAgentByID(t.Context(), "a1")
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "Repo1 v2.", Valid: true}, row.RepositoryRoleInstructions)

	// Agent in another repository reads its own file.
	setRole("a2", "repository:Reviewer")
	row2, err := f.svc.Queries.GetAgentByID(t.Context(), "a2")
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "Repo2 only.", Valid: true}, row2.RepositoryRoleInstructions)
}

func TestRepositoryRoles_AutomationMissingAndRestoredAndExport(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	rolesPath := writeRepoRolesFile(t, repo, `roles:
  - name: Reviewer
    instructions: Repo automation rules.
    agents:
      - provider: claude
        permissions: smart
`)
	spec := scratchSpec(timeEvent("time", "daily 09:00"))
	spec.Launch = &leapmuxv1.AgentLaunch{
		AgentProvider: claudeCode,
		WorkingDir:    repo,
		RoleId:        new("repository:Reviewer"),
		Options:       map[string]string{agent.OptionIDPermissionMode: "acceptEdits"},
	}
	regs := providers.Registrations()
	for i := range regs {
		if regs[i].Provider == claudeCode {
			regs[i].Locator = agenttest.RetryableLocator("claude", func(context.Context) bool { return true })
		} else {
			regs[i].Locator = agenttest.MissingLocator()
		}
	}
	reg, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	f := newEventsFixture(t, spec, withRegistry(reg))
	f.opensAccountStore(t)
	// Also create a user role with the same name to verify GetAutomationResponse.file writes id:repository:Reviewer.
	f.saveRole(t, "user-rev", false, &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "User rules."})

	got, err := f.svc.getAutomation(t.Context(), "automation")
	require.NoError(t, err)
	assert.Contains(t, got.GetFile(), "role: id:repository:Reviewer\n")

	// Remove the roles file: two failed runs do NOT pause with ROLE_DELETED; restoring the file lets the next run start.
	require.NoError(t, os.Remove(rolesPath))
	f.at(t, "09:00:00")
	run1 := f.newest(t)
	assert.Equal(t, runFailed, run1.Status)
	assert.Contains(t, run1.Failure, "not in .leapmux/conf/roles.yaml")
	assert.Nil(t, f.automation(t).PauseReason)

	f.at(t, "29 09:00:00")
	run2 := f.newest(t)
	assert.Equal(t, runFailed, run2.Status)
	assert.Contains(t, run2.Failure, "not in .leapmux/conf/roles.yaml")
	assert.Nil(t, f.automation(t).PauseReason)

	// Restore before the 3rd failed run: run starts cleanly!
	writeRepoRolesFile(t, repo, `roles:
  - name: Reviewer
    instructions: Repo automation rules.
    agents:
      - provider: claude
        permissions: smart
`)
	f.at(t, "30 09:00:00")
	gotRun := f.newest(t)
	require.NotEqual(t, runFailed, gotRun.Status, "unexpected failure: %s", gotRun.Failure)
	f.finishesNow(t)
	assert.Nil(t, f.automation(t).PauseReason)

	// Now remove again and fail 3 runs in a row: pauses after 3rd failed run, and NOT with ROLE_DELETED.
	require.NoError(t, os.Remove(rolesPath))
	for _, ts := range []string{"2026-12-31 09:00:00", "2027-01-01 09:00:00", "2027-01-02 09:00:00"} {
		at, parseErr := time.ParseInLocation("2006-01-02 15:04:05", ts, time.UTC)
		require.NoError(t, parseErr)
		f.passes(t, f.clock.Until(at))
	}
	auto := f.automation(t)
	require.NotNil(t, auto.PauseReason)
	assert.Equal(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED, *auto.PauseReason)
	assert.NotEqual(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_ROLE_DELETED, *auto.PauseReason)
}

var _ context.Context // keep context import available when extending tests
