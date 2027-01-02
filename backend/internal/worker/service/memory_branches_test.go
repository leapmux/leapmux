package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

const (
	branchOpen   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_UNSPECIFIED
	branchMerged = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED
	branchGone   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE
)

// branchFixture is a machine whose agent works in a clone. Its default branch is the local main.
type branchFixture struct {
	*memoryFixture
	look passageLook
}

func newBranchFixture(t *testing.T) *branchFixture {
	t.Helper()
	return branchFixtureOf(newMemoryFixture(t))
}

func branchFixtureOf(m *memoryFixture) *branchFixture {
	m.t.Helper()
	m.enable()
	return &branchFixture{memoryFixture: m, look: newPassageLook(m.svc)}
}

// secondMachine is another machine of the user, with a Service and a clone of the same repository.
func (f *branchFixture) secondMachine() *branchFixture {
	f.t.Helper()
	svc, d, _ := setupTestService(f.t)
	svc.WorkerID = "worker-2"
	svc.memoryOriginTimeout = inputQueueWait
	svc.memoryCloneReadTimeout = inputQueueWait
	keys := workerkeystest.Keys(workerkeystest.SeededWorkerFill)
	f.hub.Register(svc.WorkerID, keys)
	other := &accountStoreFixture{svc: svc, d: d, hub: f.hub, calls: &accountstoretest.Calls{Hub: f.hub, WorkerID: svc.WorkerID}}
	other.params = AccountStoreParams{
		Hub: other.calls, Sealer: &accountstoretest.Sealer{Hub: f.hub, WorkerID: svc.WorkerID}, Keys: keys, Pins: accountstoretest.NewPins(),
		Connected: func() bool { return !other.offline.Load() },
	}
	other.stopStore = startAccountStore(f.t, svc.SetUpAccountStore(other.params))
	m := &memoryFixture{accountStoreFixture: other, t: f.t, changes: 1000, repo: filepath.Join(f.t.TempDir(), "clone")}
	run(f.t, f.t.TempDir(), "git", "clone", "-q", f.repo, m.repo)
	testutil.PinGitTestConfig(f.t, m.repo)
	run(f.t, m.repo, "git", "remote", "set-url", "origin", "https://git.example.com/acme/payments.git")
	run(f.t, m.repo, "git", "remote", "set-head", "origin", "--delete") // The default branch is the local main.
	m.agent("agent-1", db.CreateAgentParams{WorkingDir: m.repo, WorkspaceID: "ws1", Title: "Codex"})
	second := &branchFixture{memoryFixture: m, look: newPassageLook(svc)}
	second.sync() // It asks for a full copy.
	f.svc.AccountStore.Trigger()
	testutil.RequireEventually(f.t, func() bool { return len(f.hub.Copies()) == 1 }, "the first machine must send the copy")
	second.sync()
	// An agent there makes the clone known.
	second.apply(agentTabCaller("agent-1"), addEntry("known", onRepository(testRepositoryKey), "x"))
	f.sync()
	require.Len(f.t, f.svc.memoryMachines(), 2)
	require.Len(f.t, second.svc.memoryMachines(), 2)
	return second
}

func (f *branchFixture) sync() { f.svc.AccountStore.Refresh(f.t.Context()) }

func (f *branchFixture) git(args ...string) string {
	f.t.Helper()
	return strings.TrimSpace(run(f.t, f.repo, "git", args...))
}

func commitFile(t *testing.T, dir, name, text string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	run(t, dir, "git", "add", "-A")
	run(t, dir, "git", "commit", "-q", "-m", "Write "+name)
	return strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
}

func (f *branchFixture) commit(name, text string) string {
	f.t.Helper()
	return commitFile(f.t, f.repo, name, text)
}

// applyIn makes a change from a present directory.
func (f *branchFixture) applyIn(caller channel.Caller, folder string, changes ...*leapmuxv1.MemoryEntryChange) {
	f.t.Helper()
	resp := &leapmuxv1.ChangeMemoryEntriesResponse{}
	f.call(caller, leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, &leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: f.nextChange(), Changes: changes, Folder: folder}, resp)
	for _, result := range resp.GetResults() {
		require.Equal(f.t, memorySaved, result.GetOutcome())
	}
}

func (f *branchFixture) origin(entryID string) *leapmuxv1.MemoryOrigin {
	f.t.Helper()
	return f.get(entryID).GetEntry().GetOrigin()
}

// run looks once, and it reports whether that wrote something.
func (f *branchFixture) run() (wrote bool) {
	f.t.Helper()
	f.sync()
	before := f.svc.AccountStore.Level(f.t.Context()).GetPosition()
	f.look.run(f.t.Context())
	return f.svc.AccountStore.Level(f.t.Context()).GetPosition() != before
}

// restart forgets what the loop remembers.
func (f *branchFixture) restart() {
	f.look = newPassageLook(f.svc)
}

func (f *branchFixture) state(entryID string) leapmuxv1.MemoryBranchState {
	f.t.Helper()
	f.sync()
	return f.get(entryID).GetOriginState()
}

// saveOnBranch makes a branch with two commits, and an entry e from the first one.
func (f *branchFixture) saveOnBranch(branch string) string {
	f.t.Helper()
	f.git("switch", "-q", "-c", branch)
	commit := f.commit("work.txt", "one\n")
	f.applyIn(agentTabCaller("agent-1"), "", addEntry("e", onRepository(testRepositoryKey), "x"))
	f.commit("work.txt", "one\ntwo\n")
	require.Equal(f.t, commit, f.origin("e").GetCommit())
	return commit
}

func (f *branchFixture) deleteBranch(branch string) {
	f.t.Helper()
	f.git("switch", "-q", "main")
	f.git("branch", "-q", "-D", branch)
}

func (f *branchFixture) squash(branch string) {
	f.t.Helper()
	f.git("switch", "-q", "main")
	f.git("merge", "-q", "--squash", branch)
	f.git("commit", "-q", "-m", "Squash "+branch)
}

// ---------------------------------------------------------------------------
// The origin of a text
// ---------------------------------------------------------------------------

func TestMemoryOrigin_TheFolder(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	agent := agentTabCaller("agent-1")
	main := f.git("rev-parse", "HEAD")
	onMain := &leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey, Branch: "main", Commit: main, DefaultBranch: true}
	want := func(entryID string, want *leapmuxv1.MemoryOrigin) {
		t.Helper()
		assert.True(t, proto.Equal(want, f.origin(entryID)), "%s: %v", entryID, f.origin(entryID))
	}

	f.applyIn(agent, "", addEntry("tab", onRepository(testRepositoryKey), "x"))
	want("tab", onMain)

	// The tab stands on main, and the agent works in a worktree that it made itself.
	tree := filepath.Join(t.TempDir(), "tree")
	f.git("worktree", "add", "-q", "-b", "feat/tokens", tree)
	commit := commitFile(t, tree, "tokens.txt", "x\n")
	require.NoError(t, os.Mkdir(filepath.Join(tree, "docs"), 0o700))
	inTree := &leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey, Branch: "feat/tokens", Commit: commit}
	f.applyIn(agent, filepath.Join(tree, "docs"), addEntry("tree", onRepository(testRepositoryKey), "x"), addEntry("here", onWorkspace("ws1"), "x"))
	want("tree", inTree)
	want("here", inTree)
	f.applyIn(agent, tree, appendText("tab", "More."))
	want("tab", inTree)
	f.applyIn(agent, "", addEntry("wide", onWorkspace("ws1"), "x"))
	want("wide", onMain)

	// A folder of somebody else, and one that does not exist.
	foreign := initRepo(t)
	run(t, foreign, "git", "remote", "add", "origin", "https://git.example.com/acme/other.git")
	run(t, foreign, "git", "switch", "-q", "-c", "feat/foreign")
	for id, folder := range map[string]string{"foreign": foreign, "gone": filepath.Join(tree, "nothing"), "relative": "docs"} {
		f.applyIn(agent, folder, addEntry(id, onRepository(testRepositoryKey), "x"), addEntry(id+"-here", onWorkspace("ws1"), "x"))
		want(id, onMain)
		want(id+"-here", onMain)
	}

	// The user in a terminal, in the app, and outside a tab.
	f.applyIn(tabCaller("terminal-of-user"), tree, addEntry("terminal", onRepository(testRepositoryKey), "x"), addEntry("terminal-other", onRepository("git.example.com/acme/other"), "x"))
	want("terminal", inTree)
	want("terminal-other", nil)
	f.applyIn(direct(), "", addEntry("app", onRepository(testRepositoryKey), "x"), appendText("tree", "The words of the user."))
	want("app", nil)
	want("tree", inTree)

	// A caller cannot state an origin, and an entry for every agent has none.
	f.applyIn(direct(), tree, addEntry("user", onUser(), "x"))
	want("user", nil)
}

func TestMemoryOrigin_TheCheckouts(t *testing.T) {
	t.Parallel()
	save := func(f *branchFixture, folder string) *leapmuxv1.MemoryOrigin {
		f.applyIn(agentTabCaller("agent-1"), folder, addEntry("e", onRepository(testRepositoryKey), "x"))
		return f.origin("e")
	}
	for name, tc := range map[string]struct {
		build func(f *branchFixture) (want *leapmuxv1.MemoryOrigin)
	}{
		"a branch without a commit": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "-c", "feat")
			return &leapmuxv1.MemoryOrigin{Branch: "feat", Commit: f.git("rev-parse", "HEAD"), BeforeFirstCommit: true}
		}},
		"a branch after its merge": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "-c", "feat")
			commit := f.commit("a.txt", "a")
			f.git("switch", "-q", "main")
			f.git("merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
			f.git("switch", "-q", "feat")
			return &leapmuxv1.MemoryOrigin{Branch: "feat", Commit: commit, BeforeFirstCommit: true}
		}},
		"a branch on top of another one": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "-c", "feat/a")
			f.commit("a.txt", "a")
			f.git("switch", "-q", "-c", "feat/b")
			return &leapmuxv1.MemoryOrigin{Branch: "feat/b", Commit: f.git("rev-parse", "HEAD"), BeforeFirstCommit: true}
		}},
		"a pushed branch": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "-c", "feat")
			commit := f.commit("a.txt", "a")
			f.git("update-ref", "refs/remotes/origin/feat", commit)
			return &leapmuxv1.MemoryOrigin{Branch: "feat", Commit: commit}
		}},
		"files that nobody committed": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "-c", "feat")
			commit := f.commit("a.txt", "a")
			require.NoError(f.t, os.WriteFile(filepath.Join(f.repo, "a.txt"), []byte("b"), 0o600))
			return &leapmuxv1.MemoryOrigin{Branch: "feat", Commit: commit}
		}},
		"a detached commit of its own": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "--detach")
			return &leapmuxv1.MemoryOrigin{Commit: f.commit("a.txt", "a")}
		}},
		"a detached commit of a branch": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "-c", "feat")
			commit := f.commit("a.txt", "a")
			f.git("switch", "-q", "--detach")
			return &leapmuxv1.MemoryOrigin{Commit: commit}
		}},
		"a detached commit of main": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "--detach")
			return &leapmuxv1.MemoryOrigin{Commit: f.git("rev-parse", "HEAD"), DefaultBranch: true}
		}},
		"no default branch": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("branch", "-q", "-m", "main", "trunk")
			return nil
		}},
		"no commit yet": {func(f *branchFixture) *leapmuxv1.MemoryOrigin {
			f.git("switch", "-q", "--orphan", "fresh")
			return &leapmuxv1.MemoryOrigin{}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			want := tc.build(f)
			if want != nil {
				want.RepositoryKey = testRepositoryKey
			}
			got := save(f, "")
			assert.True(t, proto.Equal(want, got), "%v", got)
		})
	}

	t.Run("a repository without a remote", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		f.git("remote", "remove", "origin")
		f.git("switch", "-q", "-c", "feat")
		commit := f.commit("a.txt", "a")
		f.applyIn(agentTabCaller("agent-1"), "", addEntry("e", onPath(f.repo), "x"))
		origin := f.origin("e")
		assert.Equal(t, f.get("e").GetEntry().GetLevel().GetRepositoryKey(), origin.GetRepositoryKey())
		assert.Equal(t, "feat", origin.GetBranch())
		assert.Equal(t, commit, origin.GetCommit())
		assert.False(t, origin.GetDefaultBranch())
	})

	t.Run("a workspace with two repositories", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		other := initRepo(t)
		run(t, other, "git", "remote", "add", "origin", "https://git.example.com/acme/labels.git")
		run(t, other, "git", "switch", "-q", "-c", "feat/labels")
		commit := commitFile(t, other, "a.txt", "a")
		f.agent("agent-2", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1", Title: "Codex"})
		_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET additional_dirs = json_array(?) WHERE id = 'agent-2'", other)
		require.NoError(t, err)
		agent := agentTabCaller("agent-2")
		f.applyIn(agent, other, addEntry("labels", onWorkspace("ws1"), "x"))
		f.applyIn(agent, f.repo, addEntry("payments", onWorkspace("ws1"), "x"))
		f.applyIn(agent, "", addEntry("deep", onRepository("git.example.com/acme/labels"), "x"))
		want := &leapmuxv1.MemoryOrigin{RepositoryKey: "git.example.com/acme/labels", Branch: "feat/labels", Commit: commit}
		assert.True(t, proto.Equal(want, f.origin("labels")), "%v", f.origin("labels"))
		assert.True(t, proto.Equal(want, f.origin("deep")), "the folder of the agent that belongs to the level: %v", f.origin("deep"))
		assert.Equal(t, testRepositoryKey, f.origin("payments").GetRepositoryKey())
	})
}

// The entry is saved in each case, and it says nothing about a branch that nobody read.
func TestMemoryOrigin_GitFails(t *testing.T) {
	t.Parallel()
	for name, fails := range map[string]func(f *branchFixture){
		// Git still finds the repository and its remotes.
		"a damaged commit": func(f *branchFixture) {
			head := f.git("rev-parse", "HEAD")
			object := filepath.Join(f.repo, ".git", "objects", head[:2], head[2:])
			require.NoError(f.t, os.Chmod(object, 0o600))
			require.NoError(f.t, os.WriteFile(object, []byte("damaged"), 0o600))
		},
		"a branch whose name is not UTF-8": func(f *branchFixture) {
			const name = "refs/heads/feat/\xff\xfe"
			refs := "# pack-refs with: peeled fully-peeled sorted \n" + f.git("rev-parse", "HEAD") + " " + name + "\n"
			require.NoError(f.t, os.WriteFile(filepath.Join(f.repo, ".git", "packed-refs"), []byte(refs), 0o600))
			require.NoError(f.t, os.WriteFile(filepath.Join(f.repo, ".git", "HEAD"), []byte("ref: "+name+"\n"), 0o600))
		},
		"nobody can read the remotes": func(f *branchFixture) {
			require.NoError(f.t, os.WriteFile(filepath.Join(f.repo, ".git", "config"), []byte("[remote"), 0o600))
		},
	} {
		for kind, level := range map[string]*leapmuxv1.MemoryLevel{"repository": onRepository(testRepositoryKey), "workspace": onWorkspace("ws1")} {
			t.Run(name+", "+kind, func(t *testing.T) {
				t.Parallel()
				f := newBranchFixture(t)
				terminal := tabCaller("terminal-of-user") // An agent gets no level of a repository that nobody can identify.
				f.git("switch", "-q", "-c", "feat")
				f.commit("a.txt", "a")
				f.applyIn(terminal, f.repo, addEntry("present", level, "x"))
				require.Equal(t, "feat", f.origin("present").GetBranch())
				f.git("switch", "-q", "main")
				f.commit("b.txt", "b")
				fails(f)
				f.applyIn(terminal, f.repo, addEntry("new", level, "x"), appendText("present", "Written on main."))
				unknown := &leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey}
				assert.True(t, proto.Equal(unknown, f.origin("present")), "the text does not come from feat any more: %v", f.origin("present"))
				if kind == "workspace" && name == "nobody can read the remotes" {
					unknown = nil // Nobody knows the repository.
				}
				assert.True(t, proto.Equal(unknown, f.origin("new")), "%v", f.origin("new"))
			})
		}
	}
}

// Git needs longer than Service.memoryOriginTimeout. The first folder that fails ends the search, because another folder of
// the agent can stand on another branch.
func TestOriginSource_WithoutTime(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.git("switch", "-q", "-c", "feat")
	f.commit("a.txt", "a")
	agent := agentTabCaller("agent-1")
	f.applyIn(agent, "", addEntry("deep", onRepository(testRepositoryKey), "x"), addEntry("wide", onWorkspace("ws1"), "x"))
	f.apply(direct(), addEntry("app", onUser(), "x"))
	row, err := f.svc.memoryAgent(t.Context(), "agent-1")
	require.NoError(t, err)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	source := &originSource{svc: f.svc, agent: &row, found: map[memory.Level]foundOrigin{}}
	got := source.origins(over, memoryView{Model: f.model()}, []*leapmuxv1.MemoryEntryChange{
		appendText("deep", "y"), appendText("wide", "y"), appendText("app", "y"), addEntry("new", onWorkspace("ws1"), "x"),
	})
	unknown := &leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey}
	require.Len(t, got, 2, "%v", got)
	assert.True(t, proto.Equal(unknown, got["deep"]), "%v", got["deep"])
	assert.True(t, proto.Equal(unknown, got["wide"]), "%v", got["wide"])
}

// An agent has two folders, and nobody can read the first one.
func TestMemoryOrigin_NoOtherFolderAfterAFailure(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	other := initRepo(t)
	run(t, other, "git", "remote", "add", "origin", "https://git.example.com/acme/labels.git")
	run(t, other, "git", "switch", "-q", "-c", "feat/labels")
	f.agent("agent-2", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1", Title: "Codex"})
	_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET additional_dirs = json_array(?) WHERE id = 'agent-2'", other)
	require.NoError(t, err)
	agent := agentTabCaller("agent-2")
	f.applyIn(agent, "", addEntry("e", onWorkspace("ws1"), "x"))
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, ".git", "config"), []byte("[remote"), 0o600))
	f.applyIn(agent, "", appendText("e", "More."))
	assert.True(t, proto.Equal(&leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey}, f.origin("e")), "%v", f.origin("e"))
}

// A repository without a remote has an ID of its own, and LeapMux cannot write a new one.
func TestMemoryOrigin_ARepositoryWithoutItsID(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.git("remote", "remove", "origin")
	f.git("switch", "-q", "-c", "feat")
	f.commit("a.txt", "a")
	agent := agentTabCaller("agent-1")
	f.applyIn(agent, "", addEntry("e", onWorkspace("ws1"), "x"))
	key := f.origin("e").GetRepositoryKey()
	require.Equal(t, "feat", f.origin("e").GetBranch())
	require.NotEmpty(t, key)
	f.git("switch", "-q", "main")
	require.NoError(t, os.RemoveAll(filepath.Join(f.repo, ".git", "leapmux")))
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, ".git", "leapmux"), nil, 0o600))
	f.applyIn(agent, "", appendText("e", "More."))
	assert.True(t, proto.Equal(&leapmuxv1.MemoryOrigin{RepositoryKey: key}, f.origin("e")), "%v", f.origin("e"))
}

// The command runs in a linked worktree that nobody can read. The folder of the agent stands on main.
func TestMemoryOrigin_ADamagedWorktree(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	tree := filepath.Join(t.TempDir(), "tree")
	f.git("worktree", "add", "-q", "-b", "feat", tree)
	require.NoError(t, os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+filepath.Join(tree, "nowhere")+"\n"), 0o600))
	agent := agentTabCaller("agent-1")
	f.applyIn(agent, "", addEntry("present", onWorkspace("ws1"), "x"))
	require.True(t, f.origin("present").GetDefaultBranch())
	f.applyIn(agent, tree, addEntry("deep", onRepository(testRepositoryKey), "x"), addEntry("wide", onWorkspace("ws1"), "x"), appendText("present", "More."))
	unknown := &leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey}
	assert.True(t, proto.Equal(unknown, f.origin("deep")), "%v", f.origin("deep"))
	assert.True(t, proto.Equal(unknown, f.origin("present")), "%v", f.origin("present"))
	assert.Nil(t, f.origin("wide"), "nobody knows the repository")
}

// The checkout belongs to the level on which the entry stands when the rules decide.
func TestMemoryOrigin_AMoveBeforeTheEdit(t *testing.T) {
	t.Parallel()

	t.Run("in the same call", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		f.git("switch", "-q", "-c", "feat")
		commit := f.commit("a.txt", "a")
		terminal := tabCaller("terminal-of-user")
		f.applyIn(terminal, f.repo, addEntry("e", onUser(), "x"), addEntry("back", onRepository(testRepositoryKey), "x"))
		require.Nil(t, f.origin("e"))
		f.applyIn(terminal, f.repo, moveEntry("e", onRepository(testRepositoryKey)), appendText("e", "y"), moveEntry("back", onUser()), appendText("back", "y"))
		want := &leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey, Branch: "feat", Commit: commit}
		assert.True(t, proto.Equal(want, f.origin("e")), "%v", f.origin("e"))
		assert.Nil(t, f.origin("back"))
	})

	t.Run("on another machine, at the same moment", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := f.secondMachine()
		f.git("switch", "-q", "-c", "feat")
		commit := f.commit("a.txt", "a")
		f.apply(direct(), addEntry("e", onUser(), "x"))
		second.sync()
		moved := false
		f.calls.SetBefore(func(name string, _ proto.Message) error {
			if name == accountstoretest.Commit && !moved {
				moved = true
				second.apply(direct(), moveEntry("e", onRepository(testRepositoryKey)))
			}
			return nil
		})
		f.applyIn(tabCaller("terminal-of-user"), f.repo, appendText("e", "y"))
		require.True(t, moved)
		assert.Equal(t, "x\ny", f.get("e").GetEntry().GetText())
		want := &leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey, Branch: "feat", Commit: commit}
		assert.True(t, proto.Equal(want, f.origin("e")), "%v", f.origin("e"))
	})
}

// ---------------------------------------------------------------------------
// What became of the branch
// ---------------------------------------------------------------------------

func TestMemoryBranch_AMerge(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	assert.False(t, f.run(), "an open branch needs no row")
	assert.Equal(t, branchOpen, f.state("e"))
	changed := f.get("e").GetChangeId()
	f.git("switch", "-q", "main")
	f.git("merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
	assert.True(t, f.run())
	assert.Equal(t, branchMerged, f.state("e"))
	assert.Equal(t, changed, f.get("e").GetChangeId(), "the entry did not change")
	f.git("revert", "--no-edit", "-m", "1", "HEAD")
	assert.False(t, f.run(), "a merged branch stays merged")
	assert.Equal(t, branchMerged, f.state("e"))
	tips, err := f.svc.Queries.ListMemoryBranchTips(t.Context(), "user-1")
	require.NoError(t, err)
	assert.Empty(t, tips, "nobody needs the tip any more")
}

// main has the change of the entry, and the branch still has other work. The entry describes the code of the branch.
func TestMemoryBranch_APartOfTheWork(t *testing.T) {
	t.Parallel()
	for name, deletes := range map[string]bool{"the branch goes on": false, "the branch is deleted": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			commit := f.saveOnBranch("feat")
			f.run()
			f.git("switch", "-q", "main")
			f.commit("m.txt", "main moved\n")
			f.git("cherry-pick", commit)
			if deletes {
				f.git("branch", "-q", "-D", "feat")
			}
			f.run()
			assert.Equal(t, branchOpen, f.state("e"))
			text := memory.StartText(f.model().ViewOf(memory.AgentLevels{Repositories: []string{testRepositoryKey}})).Text
			assert.Contains(t, text, ", from feat: Title of e")
		})
	}
}

// The same on another machine, which only fetches the branch. The branch there never has the commit of the entry again.
func TestMemoryBranch_APartOfTheWork_OfAnotherMachine(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	second := f.secondMachine()
	fetch := func() {
		second.git("fetch", "-q", "--update-head-ok", f.repo, "+refs/heads/feat:refs/remotes/origin/feat", "+refs/heads/main:refs/heads/main")
	}
	f.git("switch", "-q", "-c", "feat")
	commit := f.commit("a.txt", "one\n")
	f.applyIn(agentTabCaller("agent-1"), "", addEntry("e", onRepository(testRepositoryKey), "x"))
	fetch()
	f.run()
	second.run()

	f.commit("b.txt", "two\n")
	f.git("switch", "-q", "main")
	f.commit("m.txt", "main moved\n")
	f.git("cherry-pick", commit)
	f.git("rebase", "-q", "main", "feat")
	f.run()
	fetch()
	second.run()
	assert.Equal(t, branchOpen, f.state("e"), "main lacks b.txt")
	f.squash("feat")
	fetch()
	second.run()
	assert.Equal(t, branchMerged, f.state("e"))
}

// The branch goes on after its merge. An entry of the merged part is merged, and a new one is not.
func TestMemoryBranch_GoesOnAfterItsMerge(t *testing.T) {
	t.Parallel()
	for name, looksBefore := range map[string]bool{"a look before the new commit": true, "no look before the new commit": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			f.saveOnBranch("feat")
			f.applyIn(agentTabCaller("agent-1"), "", addEntry("last", onRepository(testRepositoryKey), "x"))
			f.git("switch", "-q", "main")
			f.git("merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
			f.git("switch", "-q", "feat")
			require.NoError(t, os.WriteFile(filepath.Join(f.repo, "new.txt"), []byte("new work\n"), 0o600))
			f.applyIn(agentTabCaller("agent-1"), "", addEntry("new", onRepository(testRepositoryKey), "x"))
			require.Equal(t, f.origin("last").GetCommit(), f.origin("new").GetCommit(), "the two differ only in what they say about this commit")
			if looksBefore {
				f.run()
				assert.Equal(t, branchMerged, f.state("last"))
				assert.Equal(t, branchOpen, f.state("new"), "main has the commit, and it lacks new.txt")
			}
			f.commit("new.txt", "new work\n")
			f.run()
			assert.Equal(t, branchMerged, f.state("e"), "main has the commit of the entry itself")
			assert.Equal(t, branchMerged, f.state("last"))
			assert.Equal(t, branchOpen, f.state("new"))
			text := memory.StartText(f.model().ViewOf(memory.AgentLevels{Repositories: []string{testRepositoryKey}})).Text
			assert.Contains(t, text, ", from feat: Title of new")
			assert.NotContains(t, text, ", from feat: Title of last")
			f.run()
			tips, err := f.svc.Queries.ListMemoryBranchTips(t.Context(), "user-1")
			require.NoError(t, err)
			require.Len(t, tips, 1, "nobody needs the tips for the merged part any more")
			assert.True(t, tips[0].BeforeFirstCommit)
			assert.Equal(t, f.git("rev-parse", "feat"), tips[0].Tip)
			f.squash("feat")
			f.run()
			assert.Equal(t, branchMerged, f.state("new"))
		})
	}

	t.Run("a squash-merged branch reused after a background look", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		f.saveOnBranch("feat")
		f.run()
		f.squash("feat")
		f.run()
		require.Equal(t, branchMerged, f.state("e"), "background look caches HasWorkOf == Yes for feat")

		// Reuse the same branch for new work without creating a commit yet.
		f.git("switch", "-q", "feat")
		require.NoError(t, os.WriteFile(filepath.Join(f.repo, "second.txt"), []byte("more work\n"), 0o600))
		f.applyIn(agentTabCaller("agent-1"), "", addEntry("reused", onRepository(testRepositoryKey), "x"))
		assert.True(t, f.origin("reused").GetBeforeFirstCommit(), "cached merged work marks the reused branch before its next commit")
		f.run()
		assert.Equal(t, branchOpen, f.state("reused"), "new entry stays open until its new work merges")
	})
}

// The clone learns about a merge only with a fetch.
func TestMemoryBranch_AMergeAtTheServer(t *testing.T) {
	t.Parallel()
	for name, deleted := range map[string]bool{"the branch stays": false, "the branch is deleted before the fetch": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			f.git("update-ref", "refs/remotes/origin/main", "main")
			f.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
			f.saveOnBranch("feat")
			f.run()
			squash := func() string {
				f.git("switch", "-q", "-c", "server", "origin/main")
				f.git("merge", "-q", "--squash", "feat")
				f.git("commit", "-q", "-m", "Squash")
				commit := f.git("rev-parse", "HEAD")
				f.git("switch", "-q", "main")
				f.git("branch", "-q", "-D", "server")
				return commit
			}()
			if deleted {
				f.deleteBranch("feat")
				for range 3 {
					assert.False(t, f.run(), "the default branch did not move since then")
				}
				assert.Equal(t, branchOpen, f.state("e"))
				f.restart()
			}
			f.git("update-ref", "refs/remotes/origin/main", squash)
			assert.True(t, f.run())
			assert.Equal(t, branchMerged, f.state("e"))
		})
	}
}

// The branch lives on in another form after its name is gone. The clone misses it only from the deletion of this form
// on, so an earlier commit of the default branch says nothing.
func TestMemoryBranch_AMergeAtTheServer_AfterItsNameIsGone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		keeps, deletes func(f *branchFixture, tree string)
	}{
		"under another name": {
			keeps:   func(f *branchFixture, _ string) { f.git("branch", "-m", "feat", "better") },
			deletes: func(f *branchFixture, _ string) { f.deleteBranch("better") },
		},
		"below another branch": {
			keeps: func(f *branchFixture, _ string) {
				f.git("switch", "-q", "-c", "next")
				f.git("branch", "-q", "-D", "feat")
			},
			deletes: func(f *branchFixture, _ string) { f.deleteBranch("next") },
		},
		"in a detached worktree": {
			keeps: func(f *branchFixture, tree string) {
				f.git("worktree", "add", "-q", "--detach", tree, "feat")
				f.deleteBranch("feat")
			},
			deletes: func(f *branchFixture, tree string) { f.git("worktree", "remove", tree) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			tree := filepath.Join(t.TempDir(), "tree")
			f.git("update-ref", "refs/remotes/origin/main", "main")
			f.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
			f.saveOnBranch("feat")
			tip := f.git("rev-parse", "feat")
			f.run()
			tc.keeps(f, tree)
			f.run()
			// The server gets another commit, and then a squash of the branch.
			server := filepath.Join(t.TempDir(), "server")
			f.git("worktree", "add", "-q", "--detach", server, "main")
			f.git("update-ref", "refs/remotes/origin/main", commitFile(t, server, "other.txt", "o\n"))
			f.run()
			assert.Equal(t, branchOpen, f.state("e"))
			tc.deletes(f, tree)
			for range 3 {
				f.run()
				assert.Equal(t, branchOpen, f.state("e"), "the clone can still learn about the merge")
			}
			run(t, server, "git", "merge", "-q", "--squash", tip)
			run(t, server, "git", "commit", "-q", "-m", "Squash")
			f.git("update-ref", "refs/remotes/origin/main", strings.TrimSpace(run(t, server, "git", "rev-parse", "HEAD")))
			assert.True(t, f.run())
			assert.Equal(t, branchMerged, f.state("e"))
		})
	}
}

func TestMemoryBranch_ARestartAfterTheDeletion(t *testing.T) {
	t.Parallel()
	for name, seen := range map[string]bool{"with a stored tip": true, "without one": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			f.saveOnBranch("feat")
			if seen {
				f.run()
			}
			f.squash("feat")
			f.deleteBranch("feat")
			f.restart()
			f.run()
			assert.Equal(t, map[bool]leapmuxv1.MemoryBranchState{true: branchMerged, false: branchOpen}[seen], f.state("e"), "the squash has two commits, and the entry knows only the first one")
			f.commit("three.txt", "three\n")
			assert.False(t, f.run(), "without the last tip, nobody can say that the work is not there")
		})
	}
}

// Each of these cases must not lose an entry.
func TestMemoryBranch_Gone(t *testing.T) {
	t.Parallel()

	t.Run("the review changed a squash, and the branch is deleted", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := f.secondMachine()
		f.saveOnBranch("feat")
		f.run()
		f.git("switch", "-q", "main")
		f.git("merge", "-q", "--squash", "feat")
		f.commit("work.txt", "one\na change of the review\n")
		f.deleteBranch("feat")
		assert.False(t, f.run(), "the first look after the loss")
		f.commit("three.txt", "three\n")
		assert.True(t, f.run())
		assert.Equal(t, branchOpen, f.state("e"), "the other machine did not answer")
		since := f.svc.Clock.Now()
		assert.True(t, second.run())
		for _, machine := range []*branchFixture{f, second} {
			assert.Equal(t, branchGone, machine.state("e"))
			assert.WithinDuration(t, since, machine.get("e").GetOriginMissingSince().AsTime(), time.Minute)
			assert.False(t, machine.run())
			machine.restart()
			assert.False(t, machine.run(), "a machine that answered already writes nothing after a restart")
		}
		text := memory.StartText(f.model().ViewOf(memory.AgentLevels{Repositories: []string{testRepositoryKey}})).Text
		assert.Contains(t, text, ", from feat: Title of e")

		// Somebody finds the branch again, and it is merged later.
		commit := f.origin("e").GetCommit()
		f.git("branch", "feat", commit)
		assert.True(t, f.run())
		assert.Equal(t, branchOpen, f.state("e"))
		f.git("merge", "-q", "--no-ff", "-X", "ours", "-m", "Merge feat", "feat")
		assert.True(t, f.run())
		assert.Equal(t, branchMerged, second.state("e"))
	})

	// The user cloned again there, so the clone does not have the commit of the entry.
	t.Run("a new clone on the machine that had the branch", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := f.secondMachine()
		f.saveOnBranch("feat")
		run(t, second.repo, "git", "fetch", "-q", f.repo, "feat:feat")
		f.run()
		f.deleteBranch("feat")
		f.run()
		f.commit("three.txt", "three\n")
		require.True(t, f.run())
		require.True(t, second.run(), "it has the branch")
		require.NoError(t, os.RemoveAll(second.repo))
		run(t, t.TempDir(), "git", "clone", "-q", "file://"+filepath.ToSlash(f.repo), second.repo) // A clone of a path copies every object.
		run(t, second.repo, "git", "remote", "set-url", "origin", "https://git.example.com/acme/payments.git")
		run(t, second.repo, "git", "remote", "set-head", "origin", "--delete")
		assert.False(t, second.run(), "it can learn about a merge with the next fetch")
		run(t, second.repo, "git", "config", "user.email", "test@test.com")
		run(t, second.repo, "git", "config", "user.name", "Test")
		commitFile(t, second.repo, "four.txt", "four\n")
		assert.True(t, second.run())
		assert.True(t, f.run())
		assert.Equal(t, branchGone, f.state("e"))
	})

	// Two clones of the other machine lost the commit of the entry, and only one of them learned something new.
	t.Run("two new clones on the machine that had the branch", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := f.secondMachine()
		clone := func(dir string) {
			run(t, t.TempDir(), "git", "clone", "-q", "file://"+filepath.ToSlash(f.repo), dir)
			run(t, dir, "git", "remote", "set-url", "origin", "https://git.example.com/acme/payments.git")
			run(t, dir, "git", "remote", "set-head", "origin", "--delete")
			run(t, dir, "git", "config", "user.email", "test@test.com")
			run(t, dir, "git", "config", "user.name", "Test")
		}
		other := filepath.Join(t.TempDir(), "clone")
		clone(other)
		second.agent("agent-2", db.CreateAgentParams{WorkingDir: other, WorkspaceID: "ws1", Title: "Codex"})
		f.saveOnBranch("feat")
		run(t, second.repo, "git", "fetch", "-q", f.repo, "feat:feat")
		f.run()
		f.deleteBranch("feat")
		f.run()
		f.commit("three.txt", "three\n")
		require.True(t, f.run())
		require.True(t, second.run(), "it has the branch")
		require.NoError(t, os.RemoveAll(second.repo))
		clone(second.repo)
		assert.False(t, second.run(), "each clone can learn about a merge with the next fetch")
		commitFile(t, other, "four.txt", "four\n")
		assert.False(t, second.run(), "the first clone still can")
		assert.Equal(t, branchOpen, f.state("e"))
		commitFile(t, second.repo, "five.txt", "five\n")
		assert.True(t, second.run())
		assert.True(t, f.run())
		assert.Equal(t, branchGone, f.state("e"))
	})

	t.Run("the other machine has the branch", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := f.secondMachine()
		f.saveOnBranch("feat")
		f.run()
		run(t, second.repo, "git", "fetch", "-q", f.repo, "feat:feat")
		f.deleteBranch("feat")
		f.run()
		f.commit("three.txt", "three\n")
		assert.True(t, f.run())
		assert.True(t, second.run())
		assert.Equal(t, branchOpen, f.state("e"))
		for range 3 {
			assert.False(t, f.run(), "nobody writes in turns")
			assert.False(t, second.run())
		}

		// The last machine deletes the branch also. Then every machine must look again.
		second.git("branch", "-q", "-D", "feat")
		assert.False(t, second.run())
		commitFile(t, second.repo, "four.txt", "four\n")
		assert.True(t, second.run())
		assert.Equal(t, branchOpen, f.state("e"))
		assert.True(t, f.run())
		assert.Equal(t, branchGone, second.state("e"))
	})

	// secondMisses lets the other machine have the branch, delete it, and start the row.
	secondMisses := func(f, second *branchFixture, branch string) {
		f.t.Helper()
		run(f.t, second.repo, "git", "fetch", "-q", f.repo, branch+":"+branch)
		second.run()
		second.git("branch", "-q", "-D", branch)
		second.run()
		commitFile(f.t, second.repo, "z.txt", "z\n")
		require.True(f.t, second.run(), "it is the first machine that misses the branch")
	}

	t.Run("a detached worktree has the work", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := f.secondMachine()
		f.saveOnBranch("feat")
		f.run()
		f.git("worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "tree"), "feat")
		secondMisses(f, second, "feat")
		f.deleteBranch("feat")
		assert.True(t, f.run(), "it says that it has the work")
		f.commit("three.txt", "three\n")
		for range 2 {
			assert.False(t, f.run())
			assert.False(t, second.run())
		}
		assert.Equal(t, branchOpen, f.state("e"))
	})

	t.Run("another branch was built on it", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := f.secondMachine()
		f.saveOnBranch("feat/a")
		f.run()
		f.git("branch", "feat/b")
		secondMisses(f, second, "feat/a")
		f.deleteBranch("feat/a")
		assert.True(t, f.run(), "it says that it has the work")
		f.commit("three.txt", "three\n")
		for range 2 {
			assert.False(t, f.run())
			assert.False(t, second.run())
		}
		assert.Equal(t, branchOpen, f.state("e"))
		f.squash("feat/b")
		assert.True(t, f.run(), "the work arrived with the other branch")
		assert.Equal(t, branchMerged, f.state("e"))
	})
}

// After a rebase, no branch has the commit of the entry any more. The last tip and the moves still find the branch.
func TestMemoryBranch_RebasedAndRenamed(t *testing.T) {
	t.Parallel()
	for name, renameFirst := range map[string]bool{"rebased, then renamed": false, "renamed, then rebased": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			f.saveOnBranch("feat")
			f.run()
			f.git("switch", "-q", "main")
			f.commit("m.txt", "main moved\n")
			f.git("switch", "-q", "feat")
			if renameFirst {
				f.git("branch", "-m", "feat", "better")
				f.run()
			}
			f.git("rebase", "-q", "main")
			f.run()
			if !renameFirst {
				f.git("branch", "-m", "feat", "better")
				f.run()
			}
			f.git("switch", "-q", "main")
			f.commit("three.txt", "three\n")
			f.run()
			assert.Equal(t, branchOpen, f.state("e"))
			f.squash("better")
			f.run()
			assert.Equal(t, branchMerged, f.state("e"))
		})
	}
}

// Only the second machine has the squash of the branch, and its question fails for a moment.
func TestMemoryBranch_AFailureAfterTheLoss(t *testing.T) {
	t.Parallel()
	for name, answersBefore := range map[string]bool{"it said that it has the branch": true, "it did not answer yet": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			second := f.secondMachine()
			run(t, second.repo, "git", "config", "user.email", "test@test.com")
			run(t, second.repo, "git", "config", "user.name", "Test")
			f.saveOnBranch("feat")
			f.run()
			run(t, second.repo, "git", "fetch", "-q", f.repo, "feat:feat")
			second.run()
			f.deleteBranch("feat")
			f.run()
			f.commit("three.txt", "three\n")
			require.True(t, f.run(), "the first machine misses the branch")
			if answersBefore {
				require.True(t, second.run())
			}

			tip := second.git("rev-parse", "feat")
			second.git("branch", "-q", "-D", "feat")
			if answersBefore {
				assert.False(t, second.run(), "the first look after the loss")
			}
			second.git("merge", "-q", "--squash", tip)
			second.git("commit", "-q", "-m", "Squash")
			tree := second.git("rev-parse", "main^{tree}")
			object := filepath.Join(second.repo, ".git", "objects", tree[:2], tree[2:])
			require.NoError(t, os.Rename(object, object+"-away"))
			for range 2 {
				assert.False(t, second.run(), "no answer is no evidence")
			}
			assert.Equal(t, branchOpen, f.state("e"))
			require.NoError(t, os.Rename(object+"-away", object))
			assert.True(t, second.run())
			assert.Equal(t, branchMerged, f.state("e"))
		})
	}
}

// A machine gives one answer for all of its clones.
func TestMemoryBranch_SeveralClones(t *testing.T) {
	t.Parallel()
	// addClone makes a second clone, which an agent makes known.
	addClone := func(f *branchFixture) string {
		dir := filepath.Join(f.t.TempDir(), "clone")
		run(f.t, f.t.TempDir(), "git", "clone", "-q", f.repo, dir)
		run(f.t, dir, "git", "remote", "set-url", "origin", "https://git.example.com/acme/payments.git")
		run(f.t, dir, "git", "remote", "set-head", "origin", "--delete")
		run(f.t, dir, "git", "config", "user.email", "test@test.com")
		run(f.t, dir, "git", "config", "user.name", "Test")
		f.agent("agent-2", db.CreateAgentParams{WorkingDir: dir, WorkspaceID: "ws1", Title: "Codex"})
		f.applyIn(agentTabCaller("agent-2"), "", addEntry("known", onRepository(testRepositoryKey), "x"))
		return dir
	}

	t.Run("only the second one has the branch", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := addClone(f)
		f.saveOnBranch("feat")
		f.run()
		run(t, second, "git", "fetch", "-q", f.repo, "feat:feat")
		f.deleteBranch("feat")
		f.run()
		f.commit("three.txt", "three\n")
		for range 3 {
			assert.False(t, f.run())
		}
		assert.Equal(t, branchOpen, f.state("e"))
		run(t, second, "git", "branch", "-q", "-D", "feat")
		assert.True(t, f.run())
		for range 3 {
			assert.False(t, f.run())
		}
		assert.Equal(t, branchGone, f.state("e"), "the only machine answered for both clones")
	})

	t.Run("one is away", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		// Nothing else stands beside it, as for a disk that is away.
		second := addClone(f)
		f.saveOnBranch("feat")
		f.run()
		f.deleteBranch("feat")
		f.run()
		away := filepath.Join(t.TempDir(), "away")
		require.NoError(t, os.Rename(second, away))
		f.commit("three.txt", "three\n")
		assert.False(t, f.run(), "it can have the branch")
		require.NoError(t, os.Mkdir(second, 0o700))
		assert.False(t, f.run(), "an empty folder proves nothing")
		require.NoError(t, os.Remove(second))
		require.NoError(t, os.Rename(away, second))
		assert.True(t, f.run())
		assert.Equal(t, branchGone, f.state("e"))
	})

	t.Run("somebody deletes or moves one", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		deleted, moved := addClone(f), filepath.Join(t.TempDir(), "clone")
		run(t, filepath.Dir(moved), "git", "clone", "-q", f.repo, moved)
		run(t, moved, "git", "remote", "set-url", "origin", "https://git.example.com/acme/payments.git")
		f.agent("agent-3", db.CreateAgentParams{WorkingDir: moved, WorkspaceID: "ws1", Title: "Codex"})
		f.saveOnBranch("feat")
		f.run()
		f.deleteBranch("feat")
		f.run()
		for _, clone := range []string{deleted, moved} {
			require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(clone), "notes.txt"), nil, 0o600))
		}
		require.NoError(t, os.RemoveAll(deleted))
		require.NoError(t, os.Rename(moved, moved+"-later"))
		f.commit("three.txt", "three\n")
		assert.True(t, f.run())
		assert.Equal(t, branchGone, f.state("e"), "neither one can have the branch")
	})

	// Git leaves the remote HEAD out then, and nobody can say "merged" there.
	t.Run("one has no default branch", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := addClone(f)
		run(t, second, "git", "branch", "-q", "-m", "main", "side")
		run(t, second, "git", "update-ref", "-d", "refs/remotes/origin/main")
		f.saveOnBranch("feat")
		run(t, second, "git", "fetch", "-q", f.repo, "feat:feat")
		f.run()
		f.deleteBranch("feat")
		f.run()
		f.commit("three.txt", "three\n")
		assert.False(t, f.run())
		assert.Equal(t, branchOpen, f.state("e"), "it has the branch")
		run(t, second, "git", "branch", "-q", "-D", "feat")
		assert.True(t, f.run())
		assert.Equal(t, branchGone, f.state("e"))
	})

	t.Run("an idle agent works in one", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		other := filepath.Join(t.TempDir(), "clone")
		run(t, t.TempDir(), "git", "clone", "-q", f.repo, other)
		run(t, other, "git", "remote", "set-url", "origin", "https://git.example.com/acme/payments.git")
		f.agent("agent-2", db.CreateAgentParams{WorkingDir: other, WorkspaceID: "ws1", Title: "Codex"})
		f.saveOnBranch("feat")
		run(t, other, "git", "fetch", "-q", f.repo, "feat:feat")
		f.run()
		f.deleteBranch("feat")
		f.run()
		f.commit("three.txt", "three\n")
		assert.False(t, f.run())
		assert.Equal(t, branchOpen, f.state("e"))
	})

	// The server squashes the branch, and a push option deletes it there. Only one clone fetches.
	t.Run("the clone that had it did not fetch the squash", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := addClone(f)
		f.saveOnBranch("feat")
		f.run()
		server := filepath.Join(t.TempDir(), "server")
		run(t, t.TempDir(), "git", "clone", "-q", f.repo, server)
		run(t, server, "git", "config", "user.email", "test@test.com")
		run(t, server, "git", "config", "user.name", "Test")
		run(t, server, "git", "switch", "-q", "main")
		run(t, server, "git", "merge", "-q", "--squash", "origin/feat")
		run(t, server, "git", "commit", "-q", "-m", "Squash feat")
		f.deleteBranch("feat")
		f.run()
		run(t, second, "git", "pull", "-q", "--ff-only", server, "main")
		assert.False(t, f.run(), "the squash moved the main of the other clone, and this clone does not know it")
		assert.Equal(t, branchOpen, f.state("e"))
		f.git("pull", "-q", "--ff-only", server, "main")
		assert.True(t, f.run())
		assert.Equal(t, branchMerged, f.state("e"))
	})

	t.Run("the other one merges it", func(t *testing.T) {
		t.Parallel()
		f := newBranchFixture(t)
		second := addClone(f)
		f.saveOnBranch("feat")
		f.run()
		run(t, second, "git", "fetch", "-q", f.repo, "feat:feat")
		run(t, second, "git", "merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
		assert.True(t, f.run())
		assert.Equal(t, branchMerged, f.state("e"))
	})
}

// A machine that never had the branch knows only other branches with the commit of the entry.
func TestMemoryBranch_AMachineWithoutTheBranch(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	second := f.secondMachine()
	f.git("switch", "-q", "-c", "feat")
	f.applyIn(agentTabCaller("agent-1"), "", addEntry("e", onRepository(testRepositoryKey), "x"))
	require.True(t, f.origin("e").GetBeforeFirstCommit())
	f.run()
	second.git("switch", "-q", "-c", "other")
	commitFile(t, second.repo, "other.txt", "x\n")
	second.git("switch", "-q", "main")
	second.git("merge", "-q", "--no-ff", "-m", "Merge other", "other")
	assert.False(t, second.run())
	assert.Equal(t, branchOpen, second.state("e"))
}

// A clone can have an old branch with the name of a new one. It never had the commit of the entry.
func TestMemoryBranch_AnOldBranchOfAnotherMachine(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	second := f.secondMachine()
	f.git("switch", "-q", "-c", "fix")
	f.commit("old.txt", "old\n")
	f.run()
	second.saveOnBranch("fix")
	second.run()
	f.run()
	f.squash("fix")
	assert.False(t, f.run())
	f.git("branch", "-q", "-D", "fix")
	f.run()
	f.commit("three.txt", "three\n")
	f.run()
	assert.Equal(t, branchOpen, second.state("e"))
}

// The user changes the remote of a clone, and keeps its memory. The entry has the old key.
func TestMemoryBranch_ANewRemote(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	f.git("remote", "set-url", "origin", "https://git.example.com/acme/billing.git")
	f.list(agentTabCaller("agent-1"), &leapmuxv1.ListMemoryRequest{})
	var question *leapmuxv1.MemoryRequestView
	testutil.RequireEventually(t, func() bool {
		waiting := f.requests(false)
		if len(waiting) == 1 {
			question = waiting[0]
		}
		return question != nil
	}, "LeapMux must ask about the new remote")
	f.squash("feat")
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
		&leapmuxv1.DecideMemoryRequestRequest{RequestId: question.GetRequestId(), Allow: true, ChangeId: f.nextChange()}, &leapmuxv1.DecideMemoryRequestResponse{})
	f.run()
	assert.Equal(t, branchMerged, f.state("e"))
}

// A bare repository has its work in linked worktrees, and Git finds it only when somebody states it.
func TestMemoryBranch_ABareRepository(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	dir := t.TempDir()
	bare, feat, main := filepath.Join(dir, "payments.git"), filepath.Join(dir, "feat"), filepath.Join(dir, "main")
	run(t, dir, "git", "clone", "-q", "--bare", f.repo, bare)
	for _, args := range [][]string{
		{"remote", "set-url", "origin", "https://git.example.com/acme/payments.git"}, {"config", "user.email", "test@test.com"}, {"config", "user.name", "Test"},
		{"worktree", "add", "-q", "-b", "feat", feat}, {"worktree", "add", "-q", main, "main"},
	} {
		run(t, bare, "git", append([]string{"--git-dir=" + bare}, args...)...)
	}
	commit := commitFile(t, feat, "work.txt", "one\n")
	f.agent("agent-2", db.CreateAgentParams{WorkingDir: feat, WorkspaceID: "ws1", Title: "Codex"})
	f.applyIn(agentTabCaller("agent-2"), "", addEntry("e", onRepository(testRepositoryKey), "x"))
	require.True(t, proto.Equal(&leapmuxv1.MemoryOrigin{RepositoryKey: testRepositoryKey, Branch: "feat", Commit: commit}, f.origin("e")), "%v", f.origin("e"))
	run(t, main, "git", "merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
	assert.True(t, f.run())
	assert.Equal(t, branchMerged, f.state("e"))
}

// In a clone of a path, Git takes the branch on which somebody works for the default branch.
func TestMemoryBranch_ACloneOfAPath(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	dir := filepath.Join(t.TempDir(), "scratch")
	run(t, t.TempDir(), "git", "clone", "-q", f.repo, dir)
	f.agent("agent-2", db.CreateAgentParams{WorkingDir: dir, WorkspaceID: "ws1", Title: "Codex"})
	f.applyIn(agentTabCaller("agent-2"), "", addEntry("scratch", onRepository(testRepositoryKey), "x"))
	assert.Equal(t, "feat", f.origin("scratch").GetBranch())
	assert.False(t, f.origin("scratch").GetDefaultBranch())
	f.run()
	assert.Equal(t, branchOpen, f.state("e"), "nobody merged the branch")
}

// Two entries of one branch have different commits, and only the first one gets merged.
func TestMemoryBranch_TwoEntriesOfOneBranch(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.git("switch", "-q", "-c", "feat")
	first := f.commit("work.txt", "one\n")
	f.applyIn(agentTabCaller("agent-1"), "", addEntry("old", onRepository(testRepositoryKey), "x"))
	f.git("update-ref", "refs/remotes/origin/feat", first)
	f.commit("more.txt", "two\n")
	f.applyIn(agentTabCaller("agent-1"), "", addEntry("new", onRepository(testRepositoryKey), "x"))
	f.run()
	f.deleteBranch("feat")
	f.run()
	f.git("merge", "-q", "--squash", "origin/feat")
	f.git("commit", "-q", "-m", "Squash")
	f.git("update-ref", "-d", "refs/remotes/origin/feat")
	f.run()
	assert.Equal(t, branchMerged, f.state("old"))
	assert.Equal(t, branchOpen, f.state("new"))
}

// Only one store still has an earlier version of the entry, such as after a full copy. The row of its branch then
// has a use for one machine and none for the other one.
func TestMemoryBranch_TwoMachinesEnd(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	second := f.secondMachine()
	f.saveOnBranch("feat")
	f.git("switch", "-q", "main")
	f.git("merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
	f.applyIn(agentTabCaller("agent-1"), "", appendText("e", "More."))
	require.True(t, f.run())
	f.hub.Now = f.hub.Now.Add((contracts.MemoryLimitsRecoverDays + 1) * 24 * time.Hour)
	f.sync()
	second.sync()
	second.restart() // It reads the versions again, and the first machine still remembers the old ones.
	writes := 0
	for range 5 {
		for _, machine := range []*branchFixture{f, second} {
			if machine.run() {
				writes++
			}
		}
	}
	assert.Zero(t, writes, "a row that only goes away is no news")
}

// A clone that was damaged for a moment, or a question without time, gives no answer to remember.
func TestMemoryBranch_AFailureIsNoAnswer(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	f.squash("feat")
	tree := f.git("rev-parse", "main^{tree}")
	object := filepath.Join(f.repo, ".git", "objects", tree[:2], tree[2:])
	require.NoError(t, os.Rename(object, object+"-away"))
	f.sync()
	assert.False(t, f.look.run(t.Context()), "the next look must come soon")
	assert.Equal(t, branchOpen, f.state("e"))
	require.NoError(t, os.Rename(object+"-away", object))
	assert.True(t, f.look.run(t.Context()))
	assert.Equal(t, branchMerged, f.state("e"))
}

// A question that never gets an answer in a clone waits for a move of one of the branches. Otherwise, the loop would
// ask everything again each minute.
func TestMemoryBranch_AQuestionWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	// cloneOf makes a clone with a branch, in which an agent saves an entry e.
	cloneOf := func(f *branchFixture, options ...string) string {
		dir := filepath.Join(f.t.TempDir(), "clone")
		f.git("config", "uploadpack.allowFilter", "true")
		run(f.t, f.t.TempDir(), "git", append(append([]string{"clone", "-q"}, options...), "file://"+filepath.ToSlash(f.repo), dir)...)
		run(f.t, dir, "git", "config", "user.email", "test@test.com")
		run(f.t, dir, "git", "config", "user.name", "Test")
		run(f.t, dir, "git", "switch", "-q", "feat")
		commitFile(f.t, dir, "s.txt", "s\n")
		f.agent("agent-2", db.CreateAgentParams{WorkingDir: dir, WorkspaceID: "ws1", Title: "Codex"})
		return dir
	}
	for name, build := range map[string]func(f *branchFixture) (dir string){
		"a shallow clone": func(f *branchFixture) string {
			f.git("switch", "-q", "-c", "feat")
			f.commit("a.txt", "a\n")
			f.git("switch", "-q", "main")
			f.commit("b.txt", "b\n")
			f.commit("c.txt", "c\n")
			return cloneOf(f, "--depth=1", "--no-single-branch")
		},
		"a partial clone": func(f *branchFixture) string {
			const lines = "1\n2\n3\n4\n5\n6\n7\n8\n9\n"
			f.commit("shared.txt", lines)
			f.git("switch", "-q", "-c", "feat")
			f.commit("shared.txt", "1 feat\n"+lines[2:])
			f.git("switch", "-q", "main")
			f.commit("shared.txt", lines[:16]+"9 main\n")
			f.git("switch", "-q", "feat") // The clone checks this branch out, and it gets no file of main.
			return cloneOf(f, "--filter=blob:none")
		},
		"a branch without a common commit": func(f *branchFixture) string {
			f.git("switch", "-q", "--orphan", "feat")
			f.commit("index.html", "x\n")
			f.git("switch", "-q", "main")
			return cloneOf(f)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newBranchFixture(t)
			dir := build(f)
			run(t, dir, "git", "remote", "set-head", "origin", "main")
			run(t, dir, "git", "remote", "set-url", "origin", "https://git.example.com/acme/payments.git")
			f.applyIn(agentTabCaller("agent-2"), "", addEntry("e", onRepository(testRepositoryKey), "x"))
			require.Equal(t, "feat", f.origin("e").GetBranch())
			for range 3 {
				f.sync()
				assert.True(t, f.look.run(t.Context()), "the next look can wait")
			}
			assert.Equal(t, branchOpen, f.state("e"))
			known := map[string]gitutil.Answer{}
			for question, answer := range f.look.branches.work {
				known[question.tip] = answer
			}
			tip := strings.TrimSpace(run(t, dir, "git", "rev-parse", "feat"))
			assert.Equal(t, map[string]gitutil.Answer{tip: gitutil.Uncertain}, known, "nobody asks again")
		})
	}
}

// A file can state something that is no commit.
func TestMemoryBranch_AnOriginWithoutACommitID(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.sync()
	owner := f.svc.RegisteredBy()
	require.False(t, owner.IsZero())
	clones, err := f.svc.memoryClones(t.Context(), owner)
	require.NoError(t, err)
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	complete, err := f.look.branches.run(t.Context(), f.svc.memoryOf(t.Context(), view), owner, clones, []*leapmuxv1.MemoryOrigin{{RepositoryKey: testRepositoryKey, Branch: "old", Commit: "c1"}}, nil)
	require.NoError(t, err)
	assert.True(t, complete)
}

// A clone that needs too long says nothing, so the entry stays as it is. The next look asks again.
func TestMemoryBranch_ACloneThatDoesNotAnswerInTime(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	f.git("switch", "-q", "main")
	f.git("merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
	enough := f.svc.memoryCloneReadTimeout
	f.svc.memoryCloneReadTimeout = time.Nanosecond
	assert.False(t, f.run())
	assert.Equal(t, branchOpen, f.state("e"))
	f.svc.memoryCloneReadTimeout = enough
	assert.True(t, f.run())
	assert.Equal(t, branchMerged, f.state("e"))
}

// Many branches of one slow clone must not hold up the others. The next look goes on.
func TestBranchLookState_AClone_WithoutTime(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.sync()
	owner := f.svc.RegisteredBy()
	require.False(t, owner.IsZero())
	clones, err := f.svc.memoryClones(t.Context(), owner)
	require.NoError(t, err)
	require.Len(t, clones, 1)
	state := &branchLookState{svc: f.svc, spent: map[string]time.Duration{clones[0].gitDir: cloneAskTimeout}, complete: true}
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	look, err := state.look(t.Context(), f.svc.memoryOf(t.Context(), view), f.origin("e"), clones)
	require.NoError(t, err)
	assert.False(t, state.complete, "the next look must come soon")
	assert.False(t, look.Missing, "nobody asked whether the branch is there")
	assert.False(t, look.Merged)
}

func TestIsDeletedClone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "other"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "present", ".git"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "empty"), 0o700))
	for _, tc := range []struct {
		gitDir string
		want   bool
	}{
		{filepath.Join(dir, "gone", ".git"), true},
		{filepath.Join(dir, "gone.git"), true},
		{filepath.Join(dir, "present", ".git"), false},
		{filepath.Join(dir, "empty", "gone", ".git"), false},
		{filepath.Join(dir, "away", "clone", ".git"), false},
		{"/Volumes/leapmux-test-away/.git", false},
		{"/mnt/leapmux-test-away/.git", false},
		{"/media/leapmux-test-user/away/.git", false},
		{"/run/media/leapmux-test-user/away/.git", false},
	} {
		assert.Equal(t, tc.want, isDeletedClone(tc.gitDir), tc.gitDir)
	}
}

func TestMemoryBranch_AWriteThatFailsComesBack(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	f.squash("feat")
	f.sync()
	f.calls.SetBefore(func(name string, _ proto.Message) error {
		if name == accountstoretest.Commit {
			return context.DeadlineExceeded
		}
		return nil
	})
	assert.False(t, f.look.run(t.Context()), "the next look must come soon")
	tips, err := f.svc.Queries.ListMemoryBranchTips(t.Context(), "user-1")
	require.NoError(t, err)
	require.Len(t, tips, 1)
	assert.Empty(t, tips[0].MissedBase, "the clone still has the branch")
	f.calls.SetBefore(nil)
	f.run()
	assert.Equal(t, branchMerged, f.state("e"))
}

// The answers of an earlier look stay while nothing moved.
func TestMemoryBranch_AsksOnlyAfterAMove(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	f.run() // The first look stored the tip, which is a part of the question.
	require.Len(t, f.look.branches.answers, 1)
	mark := func() {
		for question, answer := range f.look.branches.answers {
			answer.merged = true // A wrong answer, which shows whether somebody asks again.
			f.look.branches.answers[question] = answer
		}
	}
	mark()
	f.git("switch", "-q", "-c", "unrelated")
	f.commit("other.txt", "x\n")
	f.run()
	assert.Equal(t, branchMerged, f.state("e"), "nobody asked again, also after a commit on another branch")

	f = newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	f.run()
	mark()
	f.commit("three.txt", "three\n")
	f.run()
	assert.Equal(t, branchOpen, f.state("e"), "the branch moved")
}

// An edit gives an entry another origin, and the history still shows what became of the first one.
func TestMemoryBranch_AnEarlierVersion(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.git("switch", "-q", "main")
	f.applyIn(agentTabCaller("agent-1"), "", appendText("e", "More."))
	require.True(t, f.origin("e").GetDefaultBranch())
	f.run()
	f.git("merge", "-q", "--no-ff", "-m", "Merge feat", "feat")
	assert.True(t, f.run())
	resp := &leapmuxv1.GetMemoryEntryResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: "e", History: true}, resp)
	require.Len(t, resp.GetHistory(), 2)
	assert.Equal(t, "feat", resp.GetHistory()[1].GetEntry().GetOrigin().GetBranch())
	assert.Equal(t, branchMerged, resp.GetHistory()[1].GetOriginState())
}

func TestMemoryBranch_NothingWhileTheMemoryIsOff(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.git("switch", "-q", "main")
	f.git("merge", "-q", "feat")
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: new(false), ChangeId: f.nextChange()}, &leapmuxv1.SetMemorySettingsResponse{})
	assert.False(t, f.run())
	f.enable()
	assert.True(t, f.run())
}

// A new entry can come from a branch that somebody deletes soon, so the loop looks after each change.
func TestMemoryBranchLoop_LooksAfterAChange(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	clock := quartz.NewMock(t)
	f.svc.Clock = clock
	trap := clock.Trap().NewTimer(passageLookTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := f.svc.StartMemoryPassageLoop(ctx)
	for len(f.svc.passageLooks) > 0 {
		<-f.svc.passageLooks
	}
	trap.MustWait(ctx).MustRelease(ctx) // The loop waits for a sign.
	f.saveOnBranch("feat")
	pause := trap.MustWait(ctx)
	pause.MustRelease(ctx)
	assert.Equal(t, passageLookPause, pause.Duration)
	tips, err := f.svc.Queries.ListMemoryBranchTips(ctx, "user-1")
	require.NoError(t, err)
	assert.Len(t, tips, 1)
	cancel()
	<-done
}

// The Worker does not reach the Hub, and nothing gives a sign when it does again.
func TestMemoryBranchLoop_LooksAgainAfterAFailure(t *testing.T) {
	t.Parallel()
	f := newBranchFixture(t)
	f.saveOnBranch("feat")
	f.run()
	f.squash("feat")
	clock := quartz.NewMock(t)
	f.svc.Clock = clock
	trap := clock.Trap().NewTimer(passageLookTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	f.offline.Store(true)
	done := f.svc.StartMemoryPassageLoop(ctx)
	next := func() time.Duration {
		timer := trap.MustWait(testutil.DeadlineContext(t))
		timer.MustRelease(ctx)
		return timer.Duration
	}
	assert.Equal(t, passageLookInterval, next())
	f.svc.lookForMemoryPassages()
	assert.Equal(t, passageLookPause, next())
	clock.Advance(passageLookPause).MustWait(ctx)
	for next() != passageLookRetry { // A sign can wait already.
		clock.Advance(passageLookPause).MustWait(ctx)
	}
	f.offline.Store(false)
	f.svc.AccountStore.Trigger()
	clock.Advance(passageLookRetry).MustWait(ctx)
	assert.Equal(t, passageLookPause, next())
	assert.Equal(t, branchMerged, f.state("e"))
	cancel()
	<-done
}

func (f *memoryFixture) model() *memory.Model {
	f.t.Helper()
	view, err := f.svc.AccountStore.View(f.t.Context())
	require.NoError(f.t, err)
	return f.svc.memoryOf(f.t.Context(), view).Model
}
