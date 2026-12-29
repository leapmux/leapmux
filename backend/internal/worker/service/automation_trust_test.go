package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
)

// Each start of an agent of a run asks nobody about its folder. The folder of the Automation counts for it only when
// LeapMux created the folder of the agent for the run, or when it is the checkout of the Automation itself. A folder cannot
// say by itself to which repository it belongs: its .git can point anywhere.
func TestRunTrust_EachStartOfAnAgentOfARun(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	repoInfo, err := queryGitPathInfo(t.Context(), repo)
	require.NoError(t, err)
	below := filepath.Join(repo, "below")
	require.NoError(t, os.Mkdir(below, 0o700))
	automationWorktree := filepath.Join(pathutil.Canonicalize(t.TempDir()), "automation-wt")
	require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "automation/base", automationWorktree))
	worktree := filepath.Join(pathutil.Canonicalize(t.TempDir()), "run")
	require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "automation/deps", worktree))
	otherWorktree := filepath.Join(pathutil.Canonicalize(t.TempDir()), "by-hand")
	require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "by-hand", otherWorktree))
	worktreeNoRepo := filepath.Join(pathutil.Canonicalize(t.TempDir()), "no-repo-wt")
	require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "automation/no-repo", worktreeNoRepo))
	other := pathutil.Canonicalize(initRepo(t))
	otherInfo, err := queryGitPathInfo(t.Context(), other)
	require.NoError(t, err)
	otherRepoWorktree := filepath.Join(pathutil.Canonicalize(t.TempDir()), "other-run")
	require.NoError(t, gitutil.Run(t.Context(), other, "worktree", "add", "-b", "automation/other", otherRepoWorktree))
	scratch := pathutil.Canonicalize(t.TempDir())
	// The folders of a stranger, such as unpacked archives.
	unpacked := func(dir, gitFile string) string {
		require.NoError(t, os.Mkdir(dir, 0o700))
		if gitFile == "" {
			require.NoError(t, os.Mkdir(filepath.Join(dir, ".git"), 0o700))
		} else {
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte(gitFile), 0o600))
		}
		return dir
	}
	beside := unpacked(repo+"-unpacked", "gitdir: ../"+filepath.Base(repo)+"/.git\n")
	inside := unpacked(filepath.Join(repo, "unpacked"), "gitdir: ../.git\n")
	emptyGit := unpacked(filepath.Join(repo, "empty"), "")

	for name, tc := range map[string]struct {
		ofAutomation, ofAgent string
		want                  *agent.RunTrust
	}{
		"a new worktree": {repo, worktree, &agent.RunTrust{SameAs: repo}},
		"a new worktree, from a folder in the repository":                 {below, worktree, &agent.RunTrust{SameAs: repo}},
		"a new worktree, when the Automation folder is a linked worktree": {automationWorktree, worktree, &agent.RunTrust{SameAs: automationWorktree}},
		"a new worktree in another repository":                            {repo, otherRepoWorktree, &agent.RunTrust{}},
		"a new worktree in another repository, from a linked worktree":    {automationWorktree, otherRepoWorktree, &agent.RunTrust{}},
		"a stored worktree without a repository":                          {repo, worktreeNoRepo, &agent.RunTrust{}},
		"the shared folder itself":                                        {repo, repo, &agent.RunTrust{SameAs: repo}},
		"a shared folder in the repository":                               {below, below, &agent.RunTrust{SameAs: repo}},
		"the top of the checkout":                                         {below, repo, &agent.RunTrust{SameAs: repo}},
		"a worktree that LeapMux did not create for the run":              {repo, otherWorktree, &agent.RunTrust{}},
		"a folder whose .git points into the repository":                  {repo, beside, &agent.RunTrust{}},
		"an unpacked folder in the checkout":                              {repo, inside, &agent.RunTrust{}},
		"an unpacked folder with an empty .git":                           {repo, emptyGit, &agent.RunTrust{}},
		"another repository":                                              {repo, other, &agent.RunTrust{}},
		"a folder without a repository":                                   {repo, scratch, &agent.RunTrust{}},
		"an Automation without a repository":                              {scratch, worktree, &agent.RunTrust{}},
		"an Automation with Scratch":                                      {"", worktree, &agent.RunTrust{}},
		"the folder of the Automation is gone":                            {filepath.Join(repo, "gone"), worktree, &agent.RunTrust{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			engine := engineFixtureOf(t, f, newJumpingClock(t))
			engine.saveSpec(t, &leapmuxv1.AutomationSpec{Name: "Automation", Launch: &leapmuxv1.AgentLaunch{WorkingDir: tc.ofAutomation}})
			engine.hasWorktrees(t,
				stored.Folder{TabID: "own", Worktree: worktree, Repository: repoInfo.CommonDir},
				stored.Folder{TabID: "helper", Worktree: otherRepoWorktree, Repository: otherInfo.CommonDir},
				stored.Folder{TabID: "helper", Worktree: worktreeNoRepo},
			)
			for _, agentID := range []string{"own", "helper", "ordinary"} {
				engine.exec(t, `UPDATE agents SET working_dir = ? WHERE id = ?`, tc.ofAgent, agentID)
				f.openAgent(t, agentID)
			}
			assert.Equal(t, []*agent.RunTrust{tc.want, tc.want, nil}, f.trusts, "an agent without a run asks the user")

			f.svc.Agents.StopAndWaitAgent("own")
			f.openAgent(t, "own")
			assert.Equal(t, tc.want, f.trusts[3], "also at a new start")
			f.svc.Agents.StopAndWaitAgent("own")
			setAutomationRun(t, f.svc, "own", runWorks+`, `+runHasUserInput)
			f.openAgent(t, "own")
			assert.Nil(t, f.trusts[4], "after an input of the user, somebody is there to ask")
		})
	}
}

// hasWorktrees stores worktrees that LeapMux created for the run.
func (f *engineFixture) hasWorktrees(t *testing.T, folders ...stored.Folder) {
	t.Helper()
	require.NoError(t, f.svc.Queries.SetAutomationRunFolders(t.Context(), db.SetAutomationRunFoldersParams{ID: "run-own", Folders: stored.Folders(folders)}))
}

func (f *runFixture) openAgent(t *testing.T, agentID string) {
	t.Helper()
	require.NoError(t, f.svc.ensureAgentRunning(agentID, resumeStoredSession, interactiveStart))
}

// A program that did not trust the folder leaves a notice in the list of the runs. It gives the folder that the user can
// trust, once for each content, and also after the end of the run. Another folder adds a sentence.
func TestRunTrust_TheNoticeOfARun(t *testing.T) {
	t.Parallel()
	home := pathutil.Canonicalize(t.TempDir())
	repo := filepath.Join(home, "src", "payments-api")
	require.NoError(t, os.MkdirAll(filepath.Dir(repo), 0o700))
	require.NoError(t, os.Rename(initRepo(t), repo))
	repoInfo, err := queryGitPathInfo(t.Context(), repo)
	require.NoError(t, err)
	worktree := filepath.Join(pathutil.Canonicalize(t.TempDir()), "run")
	require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "automation/deps", worktree))
	otherRepo := pathutil.Canonicalize(initRepo(t))
	otherRepoInfo, err := queryGitPathInfo(t.Context(), otherRepo)
	require.NoError(t, err)
	otherRepoWorktree := filepath.Join(pathutil.Canonicalize(t.TempDir()), "other-run")
	require.NoError(t, gitutil.Run(t.Context(), otherRepo, "worktree", "add", "-b", "automation/other", otherRepoWorktree))

	f := newEngineFixture(t)
	f.svc.HomeDir = home
	f.saveSpec(t, &leapmuxv1.AutomationSpec{Name: "Automation", Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo}})
	f.hasWorktrees(t,
		stored.Folder{TabID: "own", Worktree: worktree, Repository: repoInfo.CommonDir},
		stored.Folder{TabID: "helper", Worktree: otherRepoWorktree, Repository: otherRepoInfo.CommonDir},
	)
	report := func(agentID string, provider leapmuxv1.AgentProvider, path string, configuration ...string) {
		f.svc.Output.untrustedFolder(agentID, provider, path, configuration)
	}
	const copilot = leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	report("ordinary", copilot, worktree, "MCP servers")
	report("own", copilot, worktree, "MCP servers")
	want := "It worked without the MCP servers of the project, because GitHub Copilot does not trust " + filepath.Join("~", "src", "payments-api") + "."
	testutil.RequireEventually(t, func() bool { return f.run(t).Notice == want }, "the notice gives the folder of the Automation")

	testutil.RequireEventually(t, func() bool { return f.changes.Load() > 0 }, "the app hears of the notice")
	before := f.changes.Load()
	require.NoError(t, f.svc.storeUntrustedFolder(t.Context(), "own", copilot, worktree, []string{"MCP servers"}))
	assert.Equal(t, before, f.changes.Load(), "a repeated report changes nothing")

	setAutomationRun(t, f.svc, "own", runEndedClosed)
	report("helper", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, otherRepoWorktree, "hooks", "MCP servers")
	testutil.RequireEventually(t, func() bool {
		return f.run(t).Notice == want+" It worked without the hooks and MCP servers of the project, because ZCode does not trust "+otherRepoWorktree+"."
	}, "a worktree created in another repository stands in the notice itself: %s", f.run(t).Notice)
}

func TestShortenHomeAndJoinWithAnd(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"/home/ann/src": "~/src", "/home/ann": "~", "/home/ann/": "~", "/home/anna/src": "/home/anna/src", "/srv": "/srv",
	} {
		assert.Equal(t, want, shortenHome(path, "/home/ann"), path)
		assert.Equal(t, path, shortenHome(path, ""), "no home folder is known")
	}
	assert.Equal(t, "", joinWithAnd(nil))
	assert.Equal(t, "a", joinWithAnd([]string{"a"}))
	assert.Equal(t, "a and b", joinWithAnd([]string{"a", "b"}))
	assert.Equal(t, "a, b, and c", joinWithAnd([]string{"a", "b", "c"}))
}
