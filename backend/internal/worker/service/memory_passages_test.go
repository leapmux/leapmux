package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	testPassage = "- Retry tests use a fake clock from quartz.NewMock.\n  Never sleep in internal/retry."
	testEntry   = "Retry tests use a fake clock. Never sleep in internal/retry."
)

// passageFixture has one entry of the repository, and a clone whose default branch is main.
type passageFixture struct {
	*memoryFixture
	look    passageLook
	commits int
	// reported says that an agent reported a passage. Each later commit is younger than the report.
	reported bool
}

func newPassageFixture(t *testing.T, confirmed bool) *passageFixture {
	t.Helper()
	return passageFixtureOf(newMemoryFixture(t), confirmed)
}

func passageFixtureOf(m *memoryFixture, confirmed bool) *passageFixture {
	m.t.Helper()
	f := &passageFixture{memoryFixture: m}
	f.look = newPassageLook(f.svc)
	f.enable()
	caller := agentTabCaller("agent-1")
	if confirmed {
		caller = direct()
	}
	f.apply(caller, addEntry("e", onRepository(testRepositoryKey), testEntry))
	return f
}

// commit writes AGENTS.md on a branch. Each commit is one minute younger than the one before.
func (f *passageFixture) commit(branch, text string) {
	f.t.Helper()
	f.commits++
	at := time.Now().Add(time.Duration(f.commits) * time.Minute)
	if !f.reported {
		at = at.Add(-time.Hour)
	}
	commitAgentsFile(f.t, f.repo, branch, text, at)
}

func commitAgentsFile(t *testing.T, repo, branch, text string, at time.Time) {
	t.Helper()
	run(t, repo, "git", "checkout", "-q", "-B", branch)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte(text), 0o644))
	run(t, repo, "git", "add", "AGENTS.md")
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "Edit AGENTS.md")
	cmd.Dir, cmd.Env = repo, append(os.Environ(), "GIT_COMMITTER_DATE="+at.Format(time.RFC3339))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// report says as an agent that a passage holds the fact of an entry.
func (f *passageFixture) report(entryID, taskID string) {
	f.t.Helper()
	results := f.apply(agentTabCaller("agent-1"), &leapmuxv1.MemoryEntryChange{EntryId: entryID, Change: &leapmuxv1.MemoryEntryChange_SetPassage{SetPassage: &leapmuxv1.MemoryPassageReport{
		Passage: &leapmuxv1.MemoryFilePassage{RepositoryKey: testRepositoryKey, Path: "AGENTS.md", Passage: testPassage, Branch: "docs", DefaultBranch: "a lie", FileChanged: true},
		TaskId:  taskID,
	}}})
	require.Equal(f.t, memorySaved, results[0].GetOutcome())
	f.reported = true
}

func (f *passageFixture) run() { f.look.run(f.t.Context()) }

func (f *passageFixture) prompt(caller channel.Caller, entryIDs ...string) *leapmuxv1.GetMemoryIncorporationPromptResponse {
	f.t.Helper()
	resp := &leapmuxv1.GetMemoryIncorporationPromptResponse{}
	f.call(caller, leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure, &leapmuxv1.GetMemoryIncorporationPromptRequest{WorkingDir: f.repo, EntryIds: entryIDs}, resp)
	return resp
}

func TestMemoryPassage_ArrivesInTheDefaultBranch(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, false)
	f.commit("main", "# Rules\n")
	f.commit("docs", "# Rules\n\n"+testPassage+"\n")
	f.report("e", "")
	passage := f.get("e").GetEntry().GetPassage()
	assert.Equal(t, "main", passage.GetDefaultBranch(), "the Worker states the branch, and no caller can")
	assert.False(t, passage.GetFileChanged())
	f.run()
	assert.False(t, f.get("e").GetDeleted(), "it is on docs only")
	assert.False(t, f.get("e").GetEntry().GetPassage().GetFileChanged(), "nobody changed the file on main since the report")

	run(t, f.repo, "git", "checkout", "-q", "main")
	run(t, f.repo, "git", "merge", "-q", "--no-ff", "-m", "Merge docs", "docs")
	f.run()
	gone := f.get("e")
	assert.True(t, gone.GetDeleted())
	assert.Equal(t, "agent-1", gone.GetChangedBy().GetAgent().GetAgentId())
	f.apply(direct(), undoEntry("e", ""))
	f.run()
	assert.False(t, f.get("e").GetDeleted(), "an undo holds")
}

func TestMemoryPassage_AnotherTextArrives(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, true)
	f.commit("main", "# Rules\n")
	f.report("e", f.prompt(direct()).GetTaskId())
	f.run()
	f.commit("main", "# Rules\n\n- Retry tests use a fake clock.\n")
	f.run()
	present := f.get("e")
	assert.False(t, present.GetDeleted())
	assert.True(t, present.GetEntry().GetPassage().GetFileChanged())
	f.commit("main", "# Other rules\n")
	f.run()
	assert.Equal(t, present.GetChangeId(), f.get("e").GetChangeId(), "the entry says it once")

	// Somebody removes the file.
	run(t, f.repo, "git", "rm", "-q", "AGENTS.md")
	run(t, f.repo, "git", "commit", "-q", "-m", "Remove it")
	f.run()
	assert.Equal(t, present.GetChangeId(), f.get("e").GetChangeId())
	f.commit("main", testPassage)
	f.run()
	assert.True(t, f.get("e").GetDeleted(), "the passage can still arrive")
}

func TestMemoryPassage_AConfirmedEntry(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		task func(f *passageFixture) string
		asks bool
	}{
		"with the task of the user": {func(f *passageFixture) string { return f.prompt(direct()).GetTaskId() }, false},
		"with a task of another entry": {func(f *passageFixture) string {
			f.apply(direct(), addEntry("other", onRepository(testRepositoryKey), testEntry))
			return f.prompt(direct(), "other").GetTaskId()
		}, true},
		"with an unknown task": {func(*passageFixture) string { return "nobody-knows-it" }, true},
		"without a task":       {func(*passageFixture) string { return "" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPassageFixture(t, true)
			f.report("e", tc.task(f))
			f.commit("main", testPassage)
			f.run()
			assert.Equal(t, !tc.asks, f.get("e").GetDeleted())
			if !tc.asks {
				assert.Empty(t, f.requests(false))
				return
			}
			questions := f.requests(false)
			require.Len(t, questions, 1)
			assert.Equal(t, "main", questions[0].GetRequest().GetFileMatch().GetPassage().GetDefaultBranch())
			f.commit("main", testPassage+"\n\nMore.\n")
			f.run()
			f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure, &leapmuxv1.SnoozeMemoryRequestRequest{
				RequestId: questions[0].GetRequestId(), ChangeId: f.nextChange(), Until: timestamppb.New(time.Now().Add(time.Hour)),
			}, &emptypb.Empty{})
			f.commit("main", testPassage+"\n\nEven more.\n")
			f.run()
			require.Len(t, f.requests(false), 1, "one question for several commits")
		})
	}
}

func TestMemoryPassage_TheAnswers(t *testing.T) {
	t.Parallel()
	for _, deletes := range []bool{true, false} {
		f := newPassageFixture(t, true)
		f.report("e", "")
		f.commit("main", testPassage)
		f.run()
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, &leapmuxv1.DecideMemoryRequestRequest{
			RequestId: f.requests(false)[0].GetRequestId(), Allow: deletes, ChangeId: f.nextChange(),
		}, &leapmuxv1.DecideMemoryRequestResponse{})
		assert.Equal(t, deletes, f.get("e").GetDeleted())
		if !deletes {
			assert.Nil(t, f.get("e").GetEntry().GetPassage())
		}
		f.commit("main", testPassage+"\nMore.")
		f.run()
		assert.Empty(t, f.requests(false), "LeapMux does not ask for this passage again")
	}
}

// For a fork, the work arrives in the repository that the fork comes from.
func TestMemoryPassage_AFork(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, false)
	run(t, f.repo, "git", "remote", "add", "upstream", "https://git.example.com/upstream/payments.git")
	f.commit("main", testPassage)
	fork := run(t, f.repo, "git", "rev-parse", "HEAD~1")
	run(t, f.repo, "git", "update-ref", "refs/remotes/upstream/trunk", fork[:40])
	run(t, f.repo, "git", "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/trunk")
	f.report("e", "")
	f.run()
	assert.False(t, f.get("e").GetDeleted(), "only the fork has it")
	assert.Equal(t, "trunk", f.get("e").GetEntry().GetPassage().GetDefaultBranch())
	run(t, f.repo, "git", "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	f.run()
	assert.True(t, f.get("e").GetDeleted())
}

func TestMemoryPassage_ReadsAnUnchangedBranchOnce(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, false)
	f.commit("main", "# Rules\n")
	f.report("e", "")
	f.run()
	require.Len(t, f.look.commits, 1)
	f.commit("main", testPassage)
	head := strings.TrimSpace(run(t, f.repo, "git", "rev-parse", "main"))
	for place := range f.look.commits {
		assert.NotEqual(t, head, f.look.commits[place])
		f.look.commits[place] = head
	}
	f.run()
	assert.False(t, f.get("e").GetDeleted(), "the Worker does not look at the same commit again")
	f.look.commits = nil // As after a restart.
	f.run()
	assert.True(t, f.get("e").GetDeleted())
	f.run()
	assert.Empty(t, f.look.commits, "a passage that is gone takes no memory")
}

// A partial clone does not have a file before Git needs it. LeapMux never fetches, so this is no answer.
func TestMemoryPassage_APartialClone(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, false)
	f.commit("main", "# Rules\n")
	f.report("e", "")
	server, clone := filepath.Join(t.TempDir(), "server"), filepath.Join(t.TempDir(), "clone")
	run(t, t.TempDir(), "git", "clone", "-q", f.repo, server)
	run(t, server, "git", "config", "user.email", "test@test.com")
	run(t, server, "git", "config", "user.name", "Test")
	run(t, server, "git", "config", "uploadpack.allowFilter", "true")
	commitAgentsFile(t, server, "main", "# Rules\n\n"+testPassage+"\n", time.Now().Add(time.Hour))
	run(t, t.TempDir(), "git", "clone", "-q", "--no-checkout", "--filter=blob:none", testutil.LocalGitFileURL(server), clone)
	run(t, clone, "git", "remote", "add", "upstream", "https://git.example.com/acme/payments.git")
	f.agent("agent-2", db.CreateAgentParams{WorkingDir: clone, WorkspaceID: "ws1", Title: "Codex"})
	packs := func() []string {
		names, err := filepath.Glob(filepath.Join(clone, ".git", "objects", "pack", "*.pack"))
		require.NoError(t, err)
		return names
	}
	before := packs()
	for range 2 {
		assert.True(t, f.look.run(t.Context()), "the next look can wait")
	}
	assert.Equal(t, before, packs(), "nothing comes from the server")
	assert.False(t, f.get("e").GetDeleted())
	assert.False(t, f.get("e").GetEntry().GetPassage().GetFileChanged(), "nobody read the file")
	run(t, clone, "git", "checkout", "-q", "main") // Git gets the file, and no branch moves.
	f.run()
	assert.True(t, f.get("e").GetDeleted())
}

// The task stands on the machine of the agent, and any machine shows the result.
func TestMemoryPassage_TwoMachines(t *testing.T) {
	t.Parallel()
	m := newMemoryFixture(t)
	other := m.otherMachine(t, "worker-2")
	f := passageFixtureOf(m, true)
	f.report("e", f.prompt(direct()).GetTaskId())
	f.commit("main", testPassage)
	f.run()
	require.True(t, f.get("e").GetDeleted())
	other.Refresh(t.Context())
	view, err := other.View(t.Context())
	require.NoError(t, err)
	v, ok := view.Object("memory/e")
	require.True(t, ok)
	assert.True(t, v.Object.GetDeleted())
}

func TestMemoryPassage_NothingWithoutTheHubOrWithTheMemoryOff(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, false)
	f.report("e", "")
	f.commit("main", testPassage)
	f.offline.Store(true)
	f.run()
	assert.False(t, f.get("e").GetDeleted())
	f.offline.Store(false)
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: new(false), ChangeId: f.nextChange()}, &emptypb.Empty{})
	f.run()
	assert.False(t, f.get("e").GetDeleted())
	f.enable()
	f.run()
	assert.True(t, f.get("e").GetDeleted(), "a look that could not write does not count")
}

func TestMemoryIncorporation_ThePrompt(t *testing.T) {
	t.Parallel()
	const call = leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure
	f := newPassageFixture(t, true)
	resp := f.prompt(direct())
	require.NotEmpty(t, resp.GetTaskId())
	assert.Contains(t, resp.GetPrompt(), " --task "+resp.GetTaskId()+"\n")
	assert.Regexp(t, `\[e\] repository, confirmed, \d{4}-\d\d-\d\d: Title of e`, resp.GetPrompt())
	assert.NotEqual(t, resp.GetTaskId(), f.prompt(direct()).GetTaskId())
	assert.True(t, f.svc.startedByUser(t.Context(), resp.GetTaskId(), "e"))

	own := f.prompt(agentTabCaller("agent-1"))
	assert.Empty(t, own.GetTaskId())
	assert.NotContains(t, own.GetPrompt(), "--task")
	var stored int
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), `SELECT COUNT(DISTINCT task_id) FROM memory_incorporations`).Scan(&stored))
	assert.Equal(t, 2, stored, "the task of an agent is not stored")

	request := func(dir string, ids ...string) *leapmuxv1.GetMemoryIncorporationPromptRequest {
		return &leapmuxv1.GetMemoryIncorporationPromptRequest{WorkingDir: dir, EntryIds: ids}
	}
	for name, tc := range map[string]struct {
		req  *leapmuxv1.GetMemoryIncorporationPromptRequest
		code int32
	}{
		"no repository":    {request(t.TempDir()), codeInvalidArgument},
		"an unknown entry": {request(f.repo, "nope"), int32(codes.NotFound)},
		"no folder":        {request(""), codeInvalidArgument},
	} {
		assert.Equal(t, tc.code, f.callAs(t, direct(), call, tc.req, &emptypb.Empty{}).code, name)
	}
	reader := channel.Caller{UserID: userid.MustNew("user-1"), Scopes: mustScopes("memory:read")}
	assert.Equal(t, codePermissionDenied, f.callAs(t, reader, call, request(f.repo), &emptypb.Empty{}).code, "the task can delete confirmed entries")

	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: new(false), ChangeId: f.nextChange()}, &emptypb.Empty{})
	assert.Equal(t, codeFailedPrecondition, f.callAs(t, direct(), call, request(f.repo), &emptypb.Empty{}).code)
}

func TestMemoryIncorporation_ATaskEndsAfter30Days(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, true)
	task := f.prompt(direct()).GetTaskId()
	now := f.svc.Clock.Now()
	runCleanup(t.Context(), f.svc.DB, f.svc.InputQueue, now.Add(memoryIncorporationRetention-time.Minute), nil)
	assert.True(t, f.svc.startedByUser(t.Context(), task, "e"))
	runCleanup(t.Context(), f.svc.DB, f.svc.InputQueue, now.Add(memoryIncorporationRetention+time.Minute), nil)
	assert.False(t, f.svc.startedByUser(t.Context(), task, "e"))
}

func TestMemoryPassageLoop(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, false)
	f.report("e", "")
	f.commit("main", testPassage)
	clock := quartz.NewMock(t)
	f.svc.Clock = clock
	for len(f.svc.passageLooks) > 0 {
		<-f.svc.passageLooks
	}
	trap := clock.Trap().NewTimer(passageLookTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := f.svc.StartMemoryPassageLoop(ctx)
	// next returns the next wait of the loop.
	next := func() time.Duration {
		t.Helper()
		timer := trap.MustWait(testutil.DeadlineContext(t))
		timer.MustRelease(ctx)
		return timer.Duration
	}
	assert.Equal(t, passageLookInterval, next())
	f.svc.GitRepos.TriggerRefresh(f.repo) // A flush gives the sign.
	assert.Equal(t, passageLookPause, next())
	assert.True(t, f.get("e").GetDeleted())
	clock.Advance(passageLookPause).MustWait(ctx)
	assert.Equal(t, passageLookInterval, next())
	// The deletion changed the memory, so the loop looks once more. That look changes nothing.
	assert.Equal(t, passageLookPause, next())
	clock.Advance(passageLookPause).MustWait(ctx)
	assert.Equal(t, passageLookInterval, next())
	assert.Empty(t, f.svc.passageLooks)
	cancel()
	<-done
}
