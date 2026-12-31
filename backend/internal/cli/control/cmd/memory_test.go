package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

const (
	entryPort  = "8f2kport0000"
	entryClock = "q7r2clock000"
)

func portEntry() *leapmuxv1.MemoryEntryView {
	return memoryTestEntry(entryPort, 3, "Port of the test database", "The test database needs port 5432.")
}

func clockEntry() *leapmuxv1.MemoryEntryView {
	return memoryTestEntry(entryClock, 1, "Retry tests use a fake clock", "Never sleep in internal/retry.")
}

func rowsOf(t *testing.T, data map[string]any, list string) []map[string]any {
	t.Helper()
	raw, ok := data[list].([]any)
	require.True(t, ok, "%s in %v", list, data)
	rows := make([]map[string]any, len(raw))
	for i, row := range raw {
		rows[i] = row.(map[string]any)
	}
	return rows
}

func TestMemoryList(t *testing.T) {
	deleted := memoryTestEntry("dead00000000", 2, "Old", "Gone.")
	deleted.Deleted = true
	workspace := clockEntry()
	workspace.Entry.Level = workspaceLevel(ciWorkspace)
	machine := newFakeMemory(portEntry(), workspace, deleted)
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	out := runControl(t, "memory", "list")
	rows := rowsOf(t, out.Data(t), "entries")
	require.Len(t, rows, 2)
	assert.Equal(t, entryPort, rows[0]["id"])
	assert.Equal(t, "repository:github.com/acme/app", rows[0]["level"], "in the form that --level takes")
	assert.Equal(t, "saved", rows[0]["state"])
	assert.EqualValues(t, 3, rows[0]["revision"])
	assert.Equal(t, entryPort+"-change-3", rows[0]["change_id"])
	assert.Equal(t, map[string]any{"kind": "agent", "agent_id": "agent-1", "provider": "codex", "title": "Fix the retry"}, rows[0]["changed_by"])
	assert.Equal(t, "2026-12-26T05:00:00.000Z", rows[0]["changed_at"])
	assert.NotContains(t, rows[0], "agent_has")
	assert.Equal(t, "workspace:"+ciWorkspace, rows[1]["level"])
	assert.Empty(t, out.Stderr)
	store := called[*leapmuxv1.GetAccountStoreRequest](machine, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure)
	require.Len(t, store, 1)
	assert.True(t, store[0].GetRefresh(), "the machine asks the Hub first")

	text := runControlText(t, "memory", "ls", "--deleted")
	require.Zero(t, text.Code, text.Stderr)
	assert.Regexp(t, `ID +TITLE +LEVEL +REV +STATE +BY +CHANGED`, text.Stdout)
	assert.Contains(t, text.Stdout, "workspace CI", "the title of the workspace")
	assert.Contains(t, text.Stdout, "Codex (Fix the retry)")
	assert.Regexp(t, `dead0000 +Old .* deleted`, text.Stdout)

	assert.Equal(t, entryPort+"\n"+entryClock+"\n", runControlText(t, "memory", "list", "-q").Stdout)

	runControl(t, "memory", "list", "--search", "sleep", "--level", "user", "--level", "repository:github.com/acme/app", "--level", "workspace:title:CI").Data(t)
	lists := called[*leapmuxv1.ListMemoryRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure)
	last := lists[len(lists)-1]
	assert.Equal(t, "sleep", last.GetSearch())
	require.Len(t, last.GetLevels(), 3)
	assert.NotNil(t, last.GetLevels()[0].GetUser())
	assert.Equal(t, "github.com/acme/app", last.GetLevels()[1].GetRepositoryKey())
	assert.Equal(t, ciWorkspace, last.GetLevels()[2].GetWorkspaceId())
}

func TestMemoryList_OfADeletedWorkspace(t *testing.T) {
	spike, unknown := memoryTestEntry("dead00000000", 2, "Old", "Gone."), memoryTestEntry("dead11111111", 2, "Older", "Gone.")
	spike.Deleted, unknown.Deleted = true, true
	spike.Entry.Level, unknown.Entry.Level = workspaceLevel("gone00000000"), workspaceLevel("gone11111111")
	machine := newFakeMemory(spike, unknown)
	machine.gone = []*leapmuxv1.MemoryGoneLevel{{Level: spike.GetEntry().GetLevel(), Name: "OAuth spike"}, {Level: unknown.GetEntry().GetLevel()}}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	text := runControlText(t, "memory", "list", "--deleted")
	require.Zero(t, text.Code, text.Stderr)
	assert.Contains(t, text.Stdout, "deleted workspace OAuth spike")
	assert.Contains(t, text.Stdout, "deleted workspace gone1111", "nobody can read its title any more")
	assert.Equal(t, "workspace:gone00000000", rowsOf(t, runControl(t, "memory", "list", "--deleted").Data(t), "entries")[0]["level"])
}

func TestMemoryList_SaysThatTheMemoryIsOff(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.state.Enabled = false
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	out := runControl(t, "memory", "list")
	assert.Len(t, rowsOf(t, out.Data(t), "entries"), 1, "the user can always read it")
	assert.Contains(t, out.Stderr, "The shared memory is off")
}

func TestMemory_ALevelThatDoesNotExistFailsBeforeAConnection(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	for _, level := range []string{"", "team", "user:me", "repository:", "workspace: ", "Repository"} {
		f := runControl(t, "memory", "list", "--level", level).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "is no level", "%q", level)
	}
	assert.Zero(t, machine.countCalls())
	f := runControl(t, "memory", "list", "--level", "repository:payments").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "neither a path nor the key")
	runControl(t, "memory", "list", "--level", "role").requireFailure(t, cli.CodeUsage)
}

// A path belongs to this computer, so this computer finds the key, and every machine can answer.
func TestMemory_ThePresentFolderIsARepository(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	dir := testutil.NewGitRepo(t)
	require.NoError(t, exec.Command("git", "-C", dir, "remote", "add", "origin", "git@github.com:Acme/App.git").Run())
	t.Chdir(dir)
	for _, level := range []string{"repository", "repository:.", "repository:" + dir} {
		runControl(t, "memory", "list", "--level", level).Data(t)
	}
	for _, list := range called[*leapmuxv1.ListMemoryRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure) {
		require.Len(t, list.GetLevels(), 1)
		assert.Equal(t, "github.com/acme/app", list.GetLevels()[0].GetRepositoryKey())
	}
	t.Chdir(t.TempDir())
	runControl(t, "memory", "list", "--level", "repository").requireFailure(t, cli.CodeNotFound)

	// With --worker, the path belongs to that machine.
	runControl(t, "memory", "list", "--level", "repository:/srv/app", "--worker", "id:worker-A").Data(t)
	lists := called[*leapmuxv1.ListMemoryRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure)
	assert.Equal(t, "/srv/app", lists[len(lists)-1].GetLevels()[0].GetRepositoryPath())
	runControl(t, "memory", "list", "--level", "repository", "--worker", "id:worker-A").requireFailure(t, cli.CodeUsage)
}

func TestMemoryGet(t *testing.T) {
	entry := portEntry()
	entry.Entry.Confirmed = true
	entry.WaitingRequestId = "askask000000"
	entry.Entry.Passage = &leapmuxv1.MemoryFilePassage{RepositoryKey: "github.com/acme/app", Path: "AGENTS.md", Branch: "feat/docs", Passage: "- The test database needs port 5432."}
	older := memoryTestEntry(entryPort, 2, "Port", "The test database needs port 5431.")
	older.ChangedBy = byUser()
	machine := newFakeMemory(entry)
	machine.history[entryPort] = []*leapmuxv1.MemoryEntryView{entry, older}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	data := runControl(t, "memory", "get", "8f2k").Data(t)
	assert.Equal(t, entryPort, data["id"])
	assert.Equal(t, "The test database needs port 5432.", data["text"])
	assert.Equal(t, true, data["confirmed"])
	assert.Equal(t, "askask000000", data["request_id"])
	assert.Equal(t, "AGENTS.md", data["passage"].(map[string]any)["path"])
	assert.NotContains(t, data, "history")
	assert.Len(t, rowsOf(t, runControl(t, "memory", "get", "8f2k", "--history").Data(t), "history"), 2)
	assert.Equal(t, "The test database needs port 5431.", runControl(t, "memory", "get", "8f2k@2").Data(t)["text"], "an earlier version")

	text := runControlText(t, "memory", "get", "8f2k", "--history").Stdout
	assert.True(t, strings.HasPrefix(text, "Port of the test database\nid: "+entryPort+"\n"), text)
	assert.Contains(t, text, "version: revision 3 by Codex (Fix the retry), 2026-12-26T05:00:00.000Z (8f2kport)")
	assert.Contains(t, text, "passage: AGENTS.md on feat/docs\n")
	machine.set(func() { entry.Entry.Passage.DefaultBranch = "main" })
	assert.Contains(t, runControlText(t, "memory", "get", "8f2k").Stdout, "passage: AGENTS.md on feat/docs, not on main yet\n")
	machine.set(func() { entry.Entry.Passage.FileChanged = true })
	assert.Contains(t, runControlText(t, "memory", "get", "8f2k").Stdout, "passage: AGENTS.md on feat/docs. The file changed on main without this passage, so look at it\n")
	assert.Equal(t, true, runControl(t, "memory", "get", "8f2k").Data(t)["passage"].(map[string]any)["file_changed"])
	assert.Contains(t, text, "-The test database needs port 5431.\n+The test database needs port 5432.\n")
	assert.Contains(t, text, "The earliest known version is revision 2 by you")

	f := runControl(t, "memory", "get", "nope").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Hints[0], "leapmux memory list")
}

// withOrigin gives an entry the branch from which its text comes.
func withOrigin(entry *leapmuxv1.MemoryEntryView, state leapmuxv1.MemoryBranchState, origin *leapmuxv1.MemoryOrigin) *leapmuxv1.MemoryEntryView {
	if origin != nil {
		origin.RepositoryKey = "github.com/acme/app"
	}
	entry.Entry.Origin, entry.OriginState = origin, state
	entry.Entry.StatedAt = timestamppb.New(time.Date(2026, 12, 18, 23, 30, 0, 0, time.UTC))
	if state == branchStateGone {
		entry.OriginMissingSince = timestamppb.New(time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC))
	}
	return entry
}

const (
	branchStateOpen   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_UNSPECIFIED
	branchStateMerged = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED
	branchStateGone   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE
)

func TestMemoryGet_From(t *testing.T) {
	const commit = "77b01fd3aa55"
	for name, c := range map[string]struct {
		state  leapmuxv1.MemoryBranchState
		origin *leapmuxv1.MemoryOrigin
		line   string // Empty: no line.
		mark   string // Empty: no column.
		data   map[string]any
	}{
		"open": {
			branchStateOpen, &leapmuxv1.MemoryOrigin{Branch: "feat/token-store", Commit: commit}, "feat/token-store at 77b01fd, not merged", "feat/token-store",
			map[string]any{"branch": "feat/token-store", "commit": commit, "state": "open"},
		},
		"merged": {
			branchStateMerged, &leapmuxv1.MemoryOrigin{Branch: "feat/oven", Commit: commit}, "feat/oven at 77b01fd, merged", "",
			map[string]any{"branch": "feat/oven", "commit": commit, "state": "merged"},
		},
		"the default branch": {
			branchStateMerged, &leapmuxv1.MemoryOrigin{Branch: "main", Commit: commit, DefaultBranch: true}, "main at 77b01fd", "",
			map[string]any{"branch": "main", "commit": commit, "state": "merged"},
		},
		"gone": {
			branchStateGone, &leapmuxv1.MemoryOrigin{Branch: "feat/fast", Commit: commit}, "feat/fast at 77b01fd, gone since 2026-11-02", "feat/fast",
			map[string]any{"branch": "feat/fast", "commit": commit, "state": "gone", "missing_since": "2026-11-02T01:00:00.000Z"},
		},
		"a detached HEAD": {
			branchStateOpen, &leapmuxv1.MemoryOrigin{Commit: commit}, "commit 77b01fd, not merged", "commit 77b01fd",
			map[string]any{"commit": commit, "state": "open"},
		},
		"a branch that Git did not give": {branchStateOpen, &leapmuxv1.MemoryOrigin{}, "", "", map[string]any{}},
		"no branch":                      {branchStateOpen, nil, "", "", nil},
		"a name with an escape sequence": {
			branchStateOpen, &leapmuxv1.MemoryOrigin{Branch: "feat/\x1b[31mred", Commit: commit}, "feat/", "feat/",
			map[string]any{"branch": "feat/\x1b[31mred", "commit": commit, "state": "open"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			startMemory(t, map[string]*fakeMemory{"worker-A": newFakeMemory(withOrigin(portEntry(), c.state, c.origin), clockEntry())}, onlineWorkers("worker-A")...)
			data := runControl(t, "memory", "get", "8f2k").Data(t)
			assert.Equal(t, "2026-12-18T23:30:00.000Z", data["stated_at"])
			if c.data == nil {
				assert.NotContains(t, data, "origin")
			} else {
				c.data["repository"] = "github.com/acme/app"
				assert.Equal(t, c.data, data["origin"])
			}
			text := runControlText(t, "memory", "get", "8f2k").Stdout
			assert.Contains(t, text, "\nwritten: 2026-12-18\n")
			assert.NotContains(t, text, "\x1b")
			if c.line == "" {
				assert.NotContains(t, text, "\nfrom:")
			} else {
				assert.Contains(t, text, "\nfrom: "+c.line)
			}

			table := runControlText(t, "memory", "list").Stdout
			assert.NotContains(t, table, "\x1b")
			if c.mark == "" {
				assert.NotContains(t, table, "BRANCH")
			} else {
				assert.Regexp(t, `CHANGED +BRANCH\n8f2kport .* `+regexp.QuoteMeta(c.mark), table)
			}
		})
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": newFakeMemory(portEntry())}, onlineWorkers("worker-A")...)
	assert.NotContains(t, runControlText(t, "memory", "get", "8f2k").Stdout, "written:", "an older build gave no date")
	assert.NotContains(t, runControl(t, "memory", "get", "8f2k").Data(t), "stated_at")
}

// The column has the marks, and a merged entry beside them has none.
func TestMemoryList_Branch(t *testing.T) {
	open := withOrigin(portEntry(), branchStateOpen, &leapmuxv1.MemoryOrigin{Branch: "feat/a", Commit: "c1"})
	merged := withOrigin(clockEntry(), branchStateMerged, &leapmuxv1.MemoryOrigin{Branch: "feat/b", Commit: "c2"})
	startMemory(t, map[string]*fakeMemory{"worker-A": newFakeMemory(open, merged)}, onlineWorkers("worker-A")...)
	table := runControlText(t, "memory", "list").Stdout
	assert.Regexp(t, `CHANGED +BRANCH\n8f2kport .* feat/a\n`, table)
	assert.NotContains(t, table, "feat/b")
	rows := rowsOf(t, runControl(t, "memory", "list").Data(t), "entries")
	assert.Equal(t, "open", rows[0]["origin"].(map[string]any)["state"])
	assert.Equal(t, "merged", rows[1]["origin"].(map[string]any)["state"])
}

func TestMemory_AnAmbiguousEntry(t *testing.T) {
	startMemory(t, map[string]*fakeMemory{"worker-A": newFakeMemory(memoryTestEntry("abcd1", 1, "One", "1"), memoryTestEntry("abcd2", 1, "Two", "2"))}, onlineWorkers("worker-A")...)
	f := runControl(t, "memory", "get", "abcd").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Contains(t, f.Message, "matches 2 entries")
	runControl(t, "memory", "get", "abc").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "One", runControl(t, "memory", "get", "abcd1").Data(t)["title"])
}

func TestMemoryCreate(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	data := runControl(t, "memory", "create", "Use port 5433.", "--title", "Port", "--level", "repository:github.com/acme/app").Data(t)
	assert.Equal(t, "saved", data["state"])
	assert.Equal(t, "Port", data["title"])
	assert.NotContains(t, data, "request_id")
	changes := machine.changes()
	require.Len(t, changes, 1)
	add := changes[0].GetChanges()[0].GetAdd()
	assert.Equal(t, data["id"], changes[0].GetChanges()[0].GetEntryId())
	assert.Equal(t, "Use port 5433.", add.GetText())
	assert.Equal(t, "github.com/acme/app", add.GetLevel().GetRepositoryKey())
	assert.Regexp(t, `^[A-Za-z0-9-]{1,48}$`, changes[0].GetChangeId())

	file := filepath.Join(t.TempDir(), "note.md")
	require.NoError(t, os.WriteFile(file, []byte("From a file.\n"), 0o600))
	runControl(t, "memory", "new", "--title", "File", "--file", file).Data(t)
	runControlIn(t, "From stdin.", "memory", "create", "-", "--title", "Stdin", "--json").Data(t)
	changes = machine.changes()
	assert.Equal(t, "From a file.\n", changes[1].GetChanges()[0].GetAdd().GetText())
	assert.NotNil(t, changes[1].GetChanges()[0].GetAdd().GetLevel().GetUser(), "a user saves for every agent")
	assert.Equal(t, "From stdin.", changes[2].GetChanges()[0].GetAdd().GetText())

	text := runControlText(t, "memory", "create", "Use port 5433.", "--title", "Port").Stdout
	assert.Regexp(t, `^Saved \S{8}: Port\n$`, text)
	id := runControlText(t, "memory", "create", "Use port 5433.", "--title", "Port", "-q").Stdout
	assert.Equal(t, machine.changes()[4].GetChanges()[0].GetEntryId()+"\n", id)

	before := machine.countCalls()
	for _, args := range [][]string{
		{"--title", "Port"}, {"text"}, {"  ", "--title", "Port"}, {"text", "--title", " "}, {"text", "--title", "Port", "--file", file}, {"text", "--title", "x", "--file", ""},
	} {
		runControl(t, append([]string{"memory", "create"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Equal(t, before, machine.countCalls(), "a wrong command line fails before it reaches a machine")
}

func TestMemoryCreate_AnAgentStatesTheLevel(t *testing.T) {
	machine := newFakeMemory()
	startMemoryTab(t, machine)
	for _, args := range [][]string{{"create"}, {"new"}} {
		f := runControl(t, append(append([]string{"memory"}, args...), "Use port 5433.", "--title", "Port")...).requireFailure(t, cli.CodeUsage)
		assert.Equal(t, "An agent must state the level of a new entry.", f.Message)
		assert.Equal(t, []string{"Use --level repository for later work in this repository, --level workspace for the present task only, or --level user for every repository of the user."}, f.Hints)
	}
	assert.Zero(t, machine.countCalls(), "the command fails before it reaches a machine")

	t.Setenv("LEAPMUX_CONTROL_WORKING_DIR", "/repo")
	level := func(stated string) *leapmuxv1.MemoryLevel {
		runControl(t, "memory", "create", "Use port 5433.", "--title", "Port", "--level", stated).Data(t)
		changes := machine.changes()
		return changes[len(changes)-1].GetChanges()[0].GetAdd().GetLevel()
	}
	assert.True(t, proto.Equal(workspaceLevel(""), level("workspace")), "the Worker fills the ID in")
	assert.Equal(t, "/repo", level("repository").GetRepositoryPath(), "the folder of the tab")
	assert.NotNil(t, level("user").GetUser())
	store := called[*leapmuxv1.GetAccountStoreRequest](machine, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure)
	assert.False(t, store[0].GetRefresh(), "the Worker of a tab has every change already")

	machine.set(func() {
		machine.failure[leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure] = &titleFailure{codes.InvalidArgument, memory.NoRepositoryText}
	})
	f := runControl(t, "memory", "create", "x", "--title", "x", "--level", "repository").requireFailure(t, cli.CodeInvalidArgument)
	assert.Equal(t, memory.NoRepositoryText, f.Message)
	assert.Equal(t, []string{"Use --level workspace."}, f.Hints)
	f = runControl(t, "memory", "create", "x", "--title", "x", "--level", "repository:/elsewhere").requireFailure(t, cli.CodeInvalidArgument)
	assert.Empty(t, f.Hints, "the agent named this folder")
}

// A user outside of a tab. The computer finds the repository itself.
func TestMemoryCreate_OutsideOfARepository(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	t.Chdir(t.TempDir())
	f := runControl(t, "memory", "create", "x", "--title", "x", "--level", "repository").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Message, "is in no repository that the shared memory knows")
	assert.Equal(t, []string{"Use --level workspace."}, f.Hints)
	assert.Empty(t, machine.changes())
	assert.Contains(t, runControl(t, "memory", "list", "--level", "repository").requireFailure(t, cli.CodeNotFound).Message, "is in no repository")
}

// Git gives the reason, and often the command that corrects it. The workspace is no better level then.
func TestMemoryCreate_GitFails(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	dir := testutil.NewGitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core\n"), 0o600))
	t.Chdir(dir)
	for _, args := range [][]string{{"create", "x", "--title", "x", "--level", "repository"}, {"list", "--level", "repository"}} {
		f := runControl(t, append([]string{"memory"}, args...)...).requireFailure(t, cli.CodeInternal)
		assert.Contains(t, f.Message, "bad config line 1", args[0])
		assert.NotContains(t, f.Message, "no repository", args[0])
		assert.Empty(t, f.Hints, args[0])
	}
	assert.Empty(t, machine.changes())
}

// The Worker reads the branch of the folder in which the command runs, and not the one of the tab.
func TestMemory_TheFolderOfTheCommand(t *testing.T) {
	folder := t.TempDir()
	t.Chdir(folder)
	folder, err := os.Getwd()
	require.NoError(t, err)
	folders := func(machine *fakeMemory) []string {
		for _, args := range [][]string{
			{"create", "x", "--title", "x", "--level", "user"}, {"edit", "8f2k", "--append", "x"}, {"move", "8f2k", "--to", "user"}, {"delete", "8f2k"}, {"undo", "8f2k"},
		} {
			runControl(t, append([]string{"memory"}, args...)...).Data(t)
		}
		var folders []string
		for _, change := range machine.changes() {
			folders = append(folders, change.GetFolder())
		}
		return folders
	}
	t.Run("in a tab", func(t *testing.T) {
		machine := newFakeMemory(portEntry())
		startMemoryTab(t, machine)
		t.Setenv("LEAPMUX_CONTROL_WORKING_DIR", "/repo")
		assert.Equal(t, []string{folder, folder, "", "", ""}, folders(machine), "only a new text has a branch")
	})
	t.Run("outside of a tab", func(t *testing.T) {
		machine := newFakeMemory(portEntry())
		startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
		assert.Equal(t, []string{"", "", "", "", ""}, folders(machine), "another machine can answer")
	})
}

// The account has more than one workspace, so only the tab of the agent says which one is meant.
func TestMemory_AnAgentSavesInTheWorkspaceOfItsTab(t *testing.T) {
	start := func(t *testing.T, tabType string, tab *leapmuxv1.WorkspaceTab) *fakeMemory {
		machine := newFakeMemory()
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A"), workspaces: []*leapmuxv1.Workspace{{Id: "ws-0"}, {Id: "ws-1"}}, locateTab: tab}, machine)
		t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", tabType)
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", "tab-1")
		return machine
	}
	levelOfList := func(machine *fakeMemory) *leapmuxv1.MemoryLevel {
		return called[*leapmuxv1.ListMemoryRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure)[0].GetLevels()[0]
	}

	// The Hub does not know the tab here, as while it is away. The Worker of the agent fills the ID in.
	t.Run("an agent", func(t *testing.T) {
		machine := start(t, "agent", nil)
		runControl(t, "memory", "create", "Use port 5433.", "--title", "Port", "--level", "workspace").Data(t)
		assert.True(t, proto.Equal(workspaceLevel(""), machine.changes()[0].GetChanges()[0].GetAdd().GetLevel()))
		runControl(t, "memory", "list", "--level", "workspace").Data(t)
		assert.True(t, proto.Equal(workspaceLevel(""), levelOfList(machine)))
		assert.Equal(t, "workspace:"+ciWorkspace, runControl(t, "memory", "instructions", "get", "workspace").Data(t)["level"], "the Worker knows its ID")
	})
	t.Run("a terminal", func(t *testing.T) {
		machine := start(t, "terminal", &leapmuxv1.WorkspaceTab{
			Tab: &leapmuxv1.TabIdent{TabId: "tab-1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
		})
		runControl(t, "memory", "create", "Use port 5433.", "--title", "Port", "--level", "workspace").Data(t)
		assert.Equal(t, "ws-1", machine.changes()[0].GetChanges()[0].GetAdd().GetLevel().GetWorkspaceId())
		runControl(t, "memory", "list", "--level", "workspace").Data(t)
		assert.Equal(t, "ws-1", levelOfList(machine).GetWorkspaceId())
	})
}

// A machine knows only the archived workspaces of its own open agents, so the command asks the Hub.
func TestMemory_AnArchivedWorkspaceTakesNothingNew(t *testing.T) {
	entry, deleted := portEntry(), memoryTestEntry("lost00000000", 2, "Lost", "x")
	deleted.Deleted = true
	// These two stand in the archived workspace already, or they come from there.
	stands, gone := memoryTestEntry("here00000000", 1, "Here", "x"), memoryTestEntry("gone00000000", 2, "Gone", "x")
	stands.Entry.Level, gone.Entry.Level, gone.Deleted = workspaceLevel(ciArchived), workspaceLevel(ciArchived), true
	machine := newFakeMemory(entry, deleted, stands, gone)
	// An undo returns to the version that the present one replaced, and not to another one of that time.
	undoes := func(entryID string, present, before, other *leapmuxv1.MemoryLevel) *leapmuxv1.MemoryEntryView {
		now, replaced, twin := memoryTestEntry(entryID, 2, entryID, "x"), memoryTestEntry(entryID, 1, entryID, "x"), memoryTestEntry(entryID, 1, entryID, "y")
		now.Entry.Level, replaced.Entry.Level, twin.Entry.Level = present, before, other
		now.ReplacesChangeId, twin.ChangeId = replaced.GetChangeId(), "twin-of-"+entryID
		machine.entries = append(machine.entries, now)
		machine.history[entryID] = []*leapmuxv1.MemoryEntryView{now, twin, replaced}
		return replaced
	}
	repository := repositoryKeyLevel("github.com/acme/app")
	undoes("back00000000", repository, workspaceLevel(ciArchived), repository)
	undoes("away00000000", repository, repository, workspaceLevel(ciArchived))
	undoes("same00000000", workspaceLevel(ciArchived), workspaceLevel(ciArchived), workspaceLevel(ciArchived))
	undoes("goes00000000", repository, workspaceLevel(ciArchived), repository).Deleted = true
	machine.items = []*leapmuxv1.ImportableMemory{importTestItem("one", importNew, workspaceLevel(ciArchived)), importTestItem("two", importNew, userLevel())}
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.workspaces = append(harness.hub.workspaces, &leapmuxv1.Workspace{
		Id: ciArchived, CreatedBy: hubChannelUser, ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
	})
	harness.titles.rename(ciArchived, "Old")
	file := filepath.Join(t.TempDir(), "memory.md")
	require.NoError(t, os.WriteFile(file, []byte("An exported file."), 0o600))

	for _, level := range []string{"workspace:" + ciArchived, "workspace:title:Old"} {
		for _, args := range [][]string{
			{"create", "Text.", "--title", "New", "--level", level},
			{"move", "8f2k", "--to", level},
			{"restore", "lost", "--to", level},
			{"instructions", "edit", level, "Text."},
			{"import", "codex", "--select", "two", "--level", level},
			{"import", "codex", "--select", "two=" + level},
		} {
			f := runControl(t, append([]string{"memory"}, args...)...).requireFailure(t, cli.CodeConflict)
			assert.Equal(t, "This workspace is archived.", f.Message, "%v", args)
			assert.Equal(t, []string{"restore it first: leapmux workspace unarchive " + ciArchived}, f.Hints, "%v", args)
		}
		for _, args := range [][]string{{"list", "--level", level}, {"instructions", "get", level}, {"export", "--level", level}} {
			assert.Zero(t, runControl(t, append([]string{"memory"}, args...)...).Code, "%v: reading stays possible", args)
		}
	}
	for _, args := range [][]string{{"restore", "gone"}, {"undo", "back"}} {
		f := runControl(t, append([]string{"memory"}, args...)...).requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "This workspace is archived.", f.Message, "%v: the level that the change has", args)
	}
	for _, args := range [][]string{{"--select", "one"}, {"--all"}} {
		f := runControl(t, append([]string{"memory", "import", file}, args...)...).requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "This workspace is archived.", f.Message, "%v: the level that the file gives", args)
	}
	for _, procedure := range []string{
		leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
		leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure,
	} {
		assert.Empty(t, called[proto.Message](machine, procedure), procedure)
	}

	runControl(t, "memory", "create", "Text.", "--title", "New", "--level", "workspace:"+ciWorkspace).Data(t)
	runControl(t, "memory", "import", file, "--select", "one", "--level", "workspace:"+ciWorkspace).Data(t)
	runControl(t, "memory", "edit", "8f2k", "--append", "x").Data(t)
	// The first one is a creation, so its undo deletes the entry. The last one is a restored entry, so it does the same.
	runControl(t, "memory", "undo", "8f2k", "away", "same", "goes").Data(t)
}

func TestMemoryEdit(t *testing.T) {
	entry := portEntry()
	entry.RunningReaders = 1
	machine, other := newFakeMemory(entry), newFakeMemory(portEntry())
	other.entries[0].RunningReaders = 1
	startMemory(t, map[string]*fakeMemory{"worker-A": machine, "worker-B": other}, onlineWorkers("worker-A", "worker-B")...)
	last := func() *leapmuxv1.MemoryEntryChange {
		changes := machine.changes()
		return changes[len(changes)-1].GetChanges()[0]
	}

	data := runControl(t, "memory", "edit", "8f2k", "--replace", "5432", "--with", "5433").Data(t)
	assert.Equal(t, "saved", data["state"])
	assert.EqualValues(t, 2, data["running_readers"], "the agents of every online machine")
	assert.Equal(t, "5432", last().GetEdit().GetReplacement().GetOldText())
	assert.Equal(t, "5433", last().GetEdit().GetReplacement().GetNewText())
	assert.Empty(t, last().GetExpectedChangeId())

	text := runControlText(t, "memory", "edit", "8f2k@3", "A whole new text.", "--title", "New title").Stdout
	assert.Equal(t, "Changed 8f2kport: Port of the test database\n2 running agents have read the old text. They get the change with their next input.\n", text)
	assert.Equal(t, "A whole new text.", last().GetEdit().GetFullText())
	assert.Equal(t, "New title", last().GetEdit().GetTitle())
	assert.Equal(t, entryPort+"-change-3", last().GetExpectedChangeId())

	runControl(t, "memory", "edit", "8f2k", "--title", "Only a title").Data(t)
	assert.Nil(t, last().GetEdit().GetText())
	runControl(t, "memory", "edit", "8f2k", "--replace", "5432", "--with", "").Data(t)
	assert.Empty(t, last().GetEdit().GetReplacement().GetNewText(), "an empty replacement deletes the passage")

	count := machine.countCalls()
	f := runControl(t, "memory", "edit", "8f2k", "A whole new text.").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "Give the revision that you read, such as 8f2k@3, or change a part with --replace.", f.Message)
	for _, args := range [][]string{
		{"8f2k", "--replace", "x"}, {"8f2k", "--with", "x"}, {"8f2k", "--replace", "", "--with", "x"}, {"8f2k", "--append", " "},
		{"8f2k@3", "text", "--append", "x"}, {"8f2k@", "text"}, {"8f2k", "--title", ""}, {"", "--title", "x"},
	} {
		runControl(t, append([]string{"memory", "edit"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Equal(t, count, machine.countCalls())
}

func TestMemoryEdit_WordsOfTheTitle(t *testing.T) {
	present := memoryTestEntry(entryPort, 3, "The test database needs port 5432", "Port 5431 belongs to the main one.")
	machine := newFakeMemory(present)
	machine.outcome = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT
	startMemoryTab(t, machine)
	titleHint := "The title has these words. Change it with --title."
	for name, c := range map[string]struct {
		words   string
		inTitle bool
	}{
		"only in the title":    {"5432", true},
		"nowhere":              {"5433", false},
		"in both":              {"543", false},
		"only in the text":     {"main", false},
		"in the title, in one": {"needs port 5432", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := runControl(t, "memory", "edit", "8f2k", "--replace", c.words, "--with", "x").requireFailure(t, cli.CodeConflict)
			assert.Equal(t, "the passage of --replace does not occur exactly once in entry 8f2kport, so nothing is saved", f.Message)
			assert.Equal(t, c.inTitle, slices.Contains(f.Hints, titleHint), "%v", f.Hints)
			assert.Len(t, f.Hints, 1)
		})
	}
}

// The text at the start of a session and the skill give commands to agents. Each one has to exist, and LeapMux
// answers its prompt.
func TestMemoryTexts_CommandsParse(t *testing.T) {
	skill, err := os.ReadFile(testutil.RepoPath(t, "skills", "leapmux", "references", "memory.md"))
	require.NoError(t, err)
	level := memory.Level{Kind: memory.LevelUser}
	long := strings.Repeat("A long text without an end ", 40)
	entries := []memory.AgentEntry{{ID: "8f2kport0000", ShortID: "8f2kport", Level: level, Title: "T", Text: long}}
	for i := range 500 {
		id := fmt.Sprintf("entry%03d0000", i)
		entries = append(entries, memory.AgentEntry{ID: id, ShortID: id[:8], Level: level, Title: strings.Repeat("t", 60), Text: long})
	}
	view := memory.AgentView{Enabled: true, Entries: entries}
	command := regexp.MustCompile("leapmux memory [a-z][^\n`\\]]*")
	word := regexp.MustCompile(`"[^"]*"|\S+`)
	values := strings.NewReplacer("<id>", "8f2k", "<notice>", "r-3f8a", "<task>", "t1", "<text>", "words", "<title>", "words", "<word>", "words",
		"<old words of the text>", "words", "<new words>", "words", "<level>", "user")
	// The user runs these, or LeapMux asks the user first (PlainCommand stays entry-only).
	exceptions := []string{
		"leapmux memory incorporate",
		"leapmux memory tidy",
		"leapmux memory tidy --dry-run",
		"leapmux memory instructions edit user \"words\"",
		"leapmux memory enable",
		"leapmux memory disable",
		"leapmux memory notices",
		"leapmux memory notices r-3f8a",
		"leapmux memory revert r-3f8a",
		"leapmux memory dismiss r-3f8a",
	}
	for source, text := range map[string]string{"the start text": memory.StartText(view).Text, "the skill": string(skill)} {
		var verbs []string
		for _, found := range command.FindAllString(text, -1) {
			line := strings.TrimRight(values.Replace(found), " .")
			assert.NotContains(t, line, "<", "%s has a placeholder that this test does not know: %s", source, found)
			words := word.FindAllString(line, -1)
			for i := range words {
				words[i] = strings.Trim(words[i], `"`)
			}
			leaf, rest, err := newMemoryCommand().Find(words[2:])
			require.NoError(t, err, line)
			require.True(t, leaf.Runnable(), "%s: %s", source, line)
			require.NoError(t, leaf.ParseFlags(rest), line)
			require.NoError(t, leaf.ValidateArgs(leaf.Flags().Args()), line)
			if !slices.Contains(exceptions, line) {
				assert.True(t, memory.PlainCommand(line), "%s: %s", source, line)
			}
			verbs = append(verbs, leaf.Name())
		}
		for _, verb := range []string{"list", "get", "create", "edit", "delete"} {
			assert.Contains(t, verbs, verb, source)
		}
	}
}

func TestMemoryEdit_ARevisionWithTwoVersions(t *testing.T) {
	first, second := memoryTestEntry(entryPort, 4, "Port", "5433"), memoryTestEntry(entryPort, 4, "Port", "5434")
	first.ChangeId, second.ChangeId = "aaaaaaaaaaaa", "bbbbbbbbbbbb"
	machine := newFakeMemory(first)
	machine.history[entryPort] = []*leapmuxv1.MemoryEntryView{first, second}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := runControl(t, "memory", "edit", "8f2k@4", "text").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Contains(t, f.Message, "2 versions with the number 4")
	text := runControlText(t, "memory", "edit", "8f2k@4", "text")
	assert.Contains(t, text.Stderr, "aaaaaaaaaaaa")
	assert.Contains(t, text.Stderr, "bbbbbbbbbbbb")
	runControl(t, "memory", "edit", "8f2k@bbbb", "text").Data(t)
	assert.Equal(t, "bbbbbbbbbbbb", machine.changes()[0].GetChanges()[0].GetExpectedChangeId())
	runControl(t, "memory", "edit", "8f2k@9", "text").requireFailure(t, cli.CodeNotFound)
}

func TestMemoryEdit_AConflictShowsBothTexts(t *testing.T) {
	present := memoryTestEntry(entryPort, 4, "Port", "Somebody else wrote this.")
	machine := newFakeMemory(present)
	machine.history[entryPort] = []*leapmuxv1.MemoryEntryView{present, portEntry()}
	machine.outcome = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	out := runControl(t, "memory", "edit", "8f2k@3", "My text.")
	assert.Equal(t, cli.ExitFailure, out.Code)
	lines := strings.Split(strings.TrimSpace(out.Stdout), "\n")
	require.Len(t, lines, 2, "the present entry, and then the failure")
	assert.Contains(t, lines[0], "Somebody else wrote this.")
	assert.Contains(t, lines[1], `"code":"conflict"`)

	text := runControlText(t, "memory", "edit", "8f2k@3", "My text.")
	assert.Equal(t, cli.ExitFailure, text.Code)
	assert.Contains(t, text.Stdout, "Somebody else wrote this.")
	assert.Contains(t, text.Stdout, "Your text:\n\nMy text.\n", "the text of the user is not lost")
	assert.Contains(t, text.Stderr, "changed since you read it, so nothing is saved")

	text = runControlText(t, "memory", "edit", "8f2k", "--replace", "x", "--with", "y")
	assert.Contains(t, text.Stderr, "does not occur exactly once")
}

// Only a batch of 100 entries is complete or not at all, so a later failure leaves the earlier ones saved.
func TestMemory_AFailureAfterTheFirstBatch(t *testing.T) {
	const total, batch = 150, contracts.MemoryLimitsChangesPerBatch
	var entries []*leapmuxv1.MemoryEntryView
	var ids []string
	for i := range total {
		ids = append(ids, fmt.Sprintf("e%03dentry0000", i))
		entries = append(entries, memoryTestEntry(ids[i], 1, fmt.Sprintf("Entry %d", i), "x"))
	}
	start := func(t *testing.T, second *fakeBatch) *fakeMemory {
		machine := newFakeMemory(entries...)
		machine.secondBatch = second
		startMemoryTab(t, machine)
		return machine
	}
	command := func(args ...string) []string { return append(append([]string{"memory"}, args...), ids...) }
	// partial returns the result that a failed command prints before its error.
	partial := func(t *testing.T, out cliOutcome) map[string]any {
		t.Helper()
		events := out.Events(t)
		require.Len(t, events, 1, out.Stdout)
		return events[0]
	}
	savedIDs := func(t *testing.T, data map[string]any) []string {
		t.Helper()
		var saved []string
		for _, row := range rowsOf(t, data, "entries") {
			saved = append(saved, row["id"].(string))
		}
		return saved
	}

	t.Run("a conflict", func(t *testing.T) {
		machine := start(t, &fakeBatch{conflicts: ids[120]})
		out := runControl(t, command("delete")...)
		f := out.requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "Changed 100 of 150 entries. Entry e120entr changed since you read it, so the other ones are not saved.", f.Message)
		assert.Equal(t, []string{"read it again: leapmux memory get e120entr"}, f.Hints)
		data := partial(t, out)
		assert.Equal(t, ids[:batch], savedIDs(t, data))
		require.Len(t, rowsOf(t, data, "present"), 1)
		assert.Equal(t, ids[120], rowsOf(t, data, "present")[0]["id"])
		assert.Len(t, machine.changes(), 2, "the command stops there")

		machine.set(func() { machine.calls = nil })
		text := runControlText(t, command("delete")...)
		assert.Contains(t, text.Stdout, "Deleted e099entr: Entry 99\nLeapMux keeps a deleted entry for 30 days.")
		assert.NotContains(t, text.Stdout, "Deleted e100entr")
		assert.Contains(t, text.Stdout, "The present text of e120entr")
		assert.NotContains(t, text.Stderr, "nothing is saved")

		machine.set(func() { machine.calls = nil })
		assert.Equal(t, strings.Join(ids[:batch], "\n")+"\n", runControlText(t, command("delete", "-q")...).Stdout, "each line is a deleted entry")
	})
	t.Run("a refusal", func(t *testing.T) {
		start(t, &fakeBatch{failure: &titleFailure{codes.FailedPrecondition, "This level holds 500 entries, the most that it can hold."}})
		out := runControl(t, command("move", "--to", "user")...)
		f := out.requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "Changed 100 of 150 entries. This level holds 500 entries, the most that it can hold.", f.Message)
		assert.Equal(t, ids[:batch], savedIDs(t, partial(t, out)))
	})
	t.Run("a missing answer", func(t *testing.T) {
		limit := memoryDeadline
		t.Cleanup(func() { memoryDeadline = limit })
		var expire context.CancelCauseFunc
		memoryDeadline = func(parent context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancelCause(parent)
			expire = cancel
			return ctx, func() { cancel(nil) }
		}
		start(t, &fakeBatch{lost: func() { expire(context.DeadlineExceeded) }})
		out := runControl(t, command("undo")...)
		f := out.Failure(t)
		assert.Regexp(t, `^Changed 100 of 150 entries\. Nobody knows whether the next 50 are saved: `, f.Message)
		assert.Equal(t, ids[:batch], savedIDs(t, partial(t, out)))
	})
	t.Run("the first batch", func(t *testing.T) {
		machine := start(t, nil)
		machine.outcome = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT
		out := runControl(t, command("delete")...)
		assert.Contains(t, out.requireFailure(t, cli.CodeConflict).Message, "entry e000entr changed since you read it, so nothing is saved")
		assert.NotContains(t, partial(t, out), "entries")
	})
}

func TestMemoryMoveDeleteAndUndo(t *testing.T) {
	machine := newFakeMemory(portEntry(), clockEntry())
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	rows := rowsOf(t, runControl(t, "memory", "mv", "8f2k", "q7r2", "8f2kport", "--to", "workspace:"+ciWorkspace).Data(t), "entries")
	require.Len(t, rows, 2, "an entry that two arguments give counts once")
	changes := machine.changes()[0].GetChanges()
	require.Len(t, changes, 2)
	assert.Equal(t, ciWorkspace, changes[1].GetMoveTo().GetWorkspaceId())

	text := runControlText(t, "memory", "rm", "8f2k@3").Stdout
	assert.Equal(t, "Deleted 8f2kport: Port of the test database\nLeapMux keeps a deleted entry for 30 days. Bring it back with: leapmux memory restore <entry>\n", text)
	deleted := machine.changes()[1].GetChanges()[0]
	assert.NotNil(t, deleted.GetDelete())
	assert.Equal(t, entryPort+"-change-3", deleted.GetExpectedChangeId())

	assert.Equal(t, entryPort+"\n", runControlText(t, "memory", "undo", "8f2k", "-q").Stdout)
	undone := machine.changes()[2].GetChanges()[0]
	assert.NotNil(t, undone.GetUndo())
	assert.Equal(t, entryPort+"-change-3", undone.GetExpectedChangeId(), "the change that the command read, and no later one")

	runControl(t, "memory", "move", "8f2k", "--to", "nowhere").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "move", "8f2k").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "delete", "8f2k", "nope").requireFailure(t, cli.CodeNotFound)
	assert.Len(t, machine.changes(), 3, "one unknown entry stops the whole command")
}

func TestMemoryRestore(t *testing.T) {
	gone := portEntry()
	gone.Deleted = true
	machine := newFakeMemory(gone, clockEntry())
	machine.history[entryPort] = []*leapmuxv1.MemoryEntryView{gone, memoryTestEntry(entryPort, 2, "Port", "5431")}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	runControl(t, "memory", "restore", "8f2k").Data(t)
	runControl(t, "memory", "restore", "8f2k", "--revision", "2", "--to", "user").Data(t)
	changes := machine.changes()
	assert.IsType(t, &leapmuxv1.MemoryEntryChange_RestoreChangeId{}, changes[0].GetChanges()[0].GetChange())
	assert.Empty(t, changes[0].GetChanges()[0].GetRestoreChangeId(), "the entry as it was")
	require.Len(t, changes[1].GetChanges(), 2, "one write for the version and the level")
	assert.Equal(t, entryPort+"-change-2", changes[1].GetChanges()[0].GetRestoreChangeId())
	assert.NotNil(t, changes[1].GetChanges()[1].GetMoveTo().GetUser())

	f := runControl(t, "memory", "restore", "q7r2").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "is not deleted")
	runControl(t, "memory", "restore", "8f2k", "--revision", "").requireFailure(t, cli.CodeUsage)
}

func waitingFileMatch(id string) *leapmuxv1.MemoryRequestView {
	return &leapmuxv1.MemoryRequestView{
		RequestId: id, ChangeId: id + "-change", Present: portEntry(),
		Request: &leapmuxv1.MemoryRequest{
			State:   leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
			AskedBy: byCodex(), AskedAt: timestamppb.New(memoryTestTime),
			Question: &leapmuxv1.MemoryRequest_FileMatch{FileMatch: &leapmuxv1.MemoryFileMatch{
				EntryId: entryPort,
				Passage: &leapmuxv1.MemoryFilePassage{Path: "AGENTS.md", Branch: "docs", DefaultBranch: "main"},
			}},
		},
	}
}

func TestMemoryRequests(t *testing.T) {
	remote := &leapmuxv1.MemoryRequestView{RequestId: "ask3remote00", ChangeId: "ask3-change", Request: &leapmuxv1.MemoryRequest{
		State:    leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
		Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{Folder: "/repo", PreviousKey: "github.com/a/x", PresentKey: "github.com/b/x"}},
	}}
	file := waitingFileMatch("ask4file0000")
	denied := waitingFileMatch("ask5denied00")
	denied.Request.State, denied.Request.DecisionNote = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED, "Keep it."
	ended := waitingFileMatch("ask7ended000")
	ended.Request.State, ended.Request.EndedReason = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WITHDRAWN, "The entry was deleted."
	ended.Refusal = "This question does not wait any more. The entry was deleted."

	machine := newFakeMemory(portEntry())
	machine.requests = []*leapmuxv1.MemoryRequestView{remote, file, denied, ended}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	rows := rowsOf(t, runControl(t, "memory", "requests").Data(t), "requests")
	require.Len(t, rows, 2)
	assert.Equal(t, []any{"remote_changed", "in_agents_md"}, []any{rows[0]["kind"], rows[1]["kind"]})
	assert.Equal(t, "github.com/a/x", rows[0]["previous_repository"])
	assert.Equal(t, "docs", rows[1]["passage"].(map[string]any)["branch"])
	assert.Equal(t, "In AGENTS.md on main", rows[1]["reason"])

	all := rowsOf(t, runControl(t, "memory", "requests", "--all").Data(t), "requests")
	require.Len(t, all, 4)
	assert.Equal(t, "denied", all[2]["state"])
	assert.Equal(t, "withdrawn", all[3]["state"])
	assert.Equal(t, "The entry was deleted.", all[3]["problem"])

	for _, command := range []string{"approve", "deny"} {
		failure := runControl(t, "memory", command, "ask7").requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "This question does not wait any more. The entry was deleted.", failure.Message)
	}

	one := runControl(t, "memory", "requests", "ask5").Data(t)
	assert.Equal(t, "denied", one["state"])
	assert.Equal(t, "Keep it.", one["decision_note"])
	runControl(t, "memory", "requests", "nope").requireFailure(t, cli.CodeNotFound)
	runControl(t, "memory", "requests", "ask5", "--all").requireFailure(t, cli.CodeUsage)
	assert.Regexp(t, `ID +KIND +TITLE +STATE +PROBLEM +REASON +FROM +ASKED`, runControlText(t, "memory", "requests").Stdout)
}

// LeapMux asks only after the passage arrived on the default branch. The user compares it with the entry.
func TestMemoryRequests_APassageThatArrived(t *testing.T) {
	passage := &leapmuxv1.MemoryFilePassage{
		RepositoryKey: "github.com/acme/app", Path: "docs/AGENTS.md", Branch: "docs", DefaultBranch: "main", Passage: "- The tests need port 5432.\n  Ask Kim first.", ReportedAt: timestamppb.New(memoryTestTime),
	}
	present := portEntry()
	present.Entry.Passage = passage
	file := &leapmuxv1.MemoryRequestView{RequestId: "ask4file0000", Present: present, Request: &leapmuxv1.MemoryRequest{
		State:    leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
		Question: &leapmuxv1.MemoryRequest_FileMatch{FileMatch: &leapmuxv1.MemoryFileMatch{EntryId: entryPort, Passage: proto.CloneOf(passage)}},
	}}
	machine := newFakeMemory(present)
	machine.requests = []*leapmuxv1.MemoryRequestView{file}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	text := runControlText(t, "memory", "requests", "ask4").Stdout
	assert.Contains(t, text, "\npassage:  docs/AGENTS.md on main:\n          - The tests need port 5432.\n            Ask Kim first.\n")
	assert.Contains(t, text, "The test database needs port 5432.", "the entry that an approval deletes")
	assert.NotContains(t, text, "yet", "the file has the passage")
	assert.NotContains(t, text, "docs, ")
	one := runControl(t, "memory", "requests", "ask4").Data(t)
	assert.Equal(t, map[string]any{
		"repository": "github.com/acme/app", "path": "docs/AGENTS.md", "branch": "docs", "default_branch": "main", "passage": passage.GetPassage(),
	}, one["passage"])
	assert.NotContains(t, one["present"], "passage", "the question has it")

	present.Entry.Passage = proto.CloneOf(passage)
	present.Entry.Passage.Passage = "- Another sentence of the file."
	assert.Contains(t, runControlText(t, "memory", "requests", "ask4").Stdout, "docs/AGENTS.md on docs, not on main yet")
}

// The user decides by these texts, so nothing in them may stay out of sight.
func TestMemoryRequests_ShowHiddenCharacters(t *testing.T) {
	const bad, sign = "a\u202eb\u200bc\U000E0041d\x1b[2Ke", `a\u{202e}b\u{200b}c\u{e0041}d\u{1b}[2Ke`
	file := waitingFileMatch("ask3file0000")
	file.Request.AskedBy.GetAgent().Title = "agent " + bad
	file.Request.Question = &leapmuxv1.MemoryRequest_FileMatch{FileMatch: &leapmuxv1.MemoryFileMatch{EntryId: entryPort, Passage: &leapmuxv1.MemoryFilePassage{
		Path: "dir " + bad + "\nstate: allowed/AGENTS.md", DefaultBranch: "main " + bad, Passage: "passage " + bad,
	}}}
	machine := newFakeMemory(portEntry())
	machine.requests = []*leapmuxv1.MemoryRequestView{file}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	text := runControlText(t, "memory", "requests", "ask3").Stdout
	for _, part := range []string{"dir ", "main ", "passage ", "agent "} {
		assert.Contains(t, text, part+sign)
	}
	assert.Contains(t, text, sign+`\u{a}state: allowed/AGENTS.md on main `, "the path stays on one line")
}

func TestMemoryApproveDenyAndSnooze(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.requests = []*leapmuxv1.MemoryRequestView{waitingFileMatch("ask1file0000")}
	machine.notices = []*leapmuxv1.MemoryNoticeView{{
		NoticeId: "r-rev100000000", ChangeId: "notice-chg-1", Summary: "Changed role “Reviewer”",
		Notice: &leapmuxv1.MemoryNotice{
			Target: &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_RoleId{RoleId: reviewerRole}},
			Kind:   leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, ChangedBy: byCodex(), ChangedAt: timestamppb.New(memoryTestTime),
		},
	}}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	assert.Equal(t, "allowed", runControl(t, "memory", "approve", "ask1").Data(t)["state"])
	assert.Equal(t, "denied", runControl(t, "memory", "deny", "ask1", "--reason", "No.").Data(t)["state"])
	decisions := called[*leapmuxv1.DecideMemoryRequestRequest](machine, leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure)
	require.Len(t, decisions, 2)
	assert.Equal(t, "ask1file0000-change", decisions[0].GetExpectedChangeId())
	assert.False(t, decisions[1].GetAllow())
	assert.Equal(t, "No.", decisions[1].GetNote())

	// Snooze works for both pending requests and active notices.
	before := time.Now()
	data := runControl(t, "memory", "snooze", "ask1").Data(t)
	assert.Equal(t, "question", data["kind"])
	assert.NotEmpty(t, data["snoozed_until"])
	assert.NotContains(t, runControl(t, "memory", "snooze", "ask1", "--off").Data(t), "snoozed_until")
	snoozes := called[*leapmuxv1.SnoozeMemoryRequestRequest](machine, leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure)
	assert.WithinDuration(t, before.Add(30*time.Minute), snoozes[0].GetUntil().AsTime(), time.Minute)
	assert.Nil(t, snoozes[1].GetUntil())

	noticeSnooze := runControl(t, "memory", "snooze", "r-rev1", "--duration", "2h").Data(t)
	assert.Equal(t, "notice", noticeSnooze["kind"])
	assert.Equal(t, "r-rev100000000", noticeSnooze["id"])
	assert.NotContains(t, runControl(t, "memory", "snooze", "r-rev1", "--off").Data(t), "snoozed_until")
	setNotices := called[*leapmuxv1.SetMemoryNoticeRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure)
	require.Len(t, setNotices, 2)
	assert.WithinDuration(t, before.Add(2*time.Hour), setNotices[0].GetSnooze().GetUntil().AsTime(), time.Minute)
	assert.Nil(t, setNotices[1].GetSnooze().GetUntil())

	// Ambiguous prefix matching both a request and a notice fails cleanly.
	machine.set(func() {
		machine.requests = append(machine.requests, waitingFileMatch("same11110000"))
		machine.notices = append(machine.notices, &leapmuxv1.MemoryNoticeView{NoticeId: "same11119999", ChangeId: "c", Summary: "Same prefix"})
	})
	ambig := runControl(t, "memory", "snooze", "same1111").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Len(t, ambig.Candidates, 2)

	runControl(t, "memory", "snooze", "ask1", "--off", "--duration", "1h").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "snooze", "ask1", "--duration", "0s").requireFailure(t, cli.CodeUsage)
}

func TestMemoryInstructions(t *testing.T) {
	machine := newFakeMemory()
	machine.roles = []*leapmuxv1.MemoryRoleView{{RoleId: "role1reviewer", Revision: 2, Role: &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "Look for races."}}}
	machine.instructions = []*leapmuxv1.MemoryInstructionsView{{
		Instructions: &leapmuxv1.MemoryInstructions{Level: userLevel(), Text: "Answer in English."}, Revision: 1, ChangeId: "instructions-1",
	}}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	data := runControl(t, "memory", "instructions", "get", "user").Data(t)
	assert.Equal(t, "Answer in English.", data["text"])
	assert.Equal(t, "user", data["level"])
	assert.Equal(t, "Look for races.", runControl(t, "memory", "instructions", "get", "role:reviewer").Data(t)["text"])

	assert.Equal(t, "Be short.", runControl(t, "memory", "instructions", "edit", "user", "Be short.").Data(t)["text"])
	runControl(t, "memory", "instructions", "edit", "user", "--clear").Data(t)
	edits := called[*leapmuxv1.SetMemoryInstructionsRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure)
	require.Len(t, edits, 2)
	assert.Equal(t, "instructions-1", edits[0].GetExpectedChangeId())
	assert.Empty(t, edits[1].GetText())

	runControl(t, "memory", "instructions", "edit", "user").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "instructions", "edit", "user", "x", "--clear").requireFailure(t, cli.CodeUsage)
	f := runControl(t, "memory", "instructions", "edit", "role:reviewer", "x").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Hints[0], "leapmux role edit")

	machine.set(func() { machine.instructions = nil })
	out := runControl(t, "memory", "instructions", "get", "user")
	assert.Empty(t, out.Data(t)["text"])
	assert.Contains(t, out.Stderr, "no instructions")
}

// An answer has the instructions of each linked repository, and of each remote of a clone, in any order.
func TestMemoryInstructions_OfALinkedRepository(t *testing.T) {
	const a, b = "github.com/acme/a", "github.com/acme/b"
	of := func(key string) *leapmuxv1.MemoryInstructionsView {
		return &leapmuxv1.MemoryInstructionsView{
			Instructions: &leapmuxv1.MemoryInstructions{Level: repositoryKeyLevel(key), Text: "Text of " + key + "."}, Revision: 1, ChangeId: "change-of-" + key,
		}
	}
	for name, tc := range map[string]struct {
		stored         []*leapmuxv1.MemoryInstructionsView
		text, expected string
	}{
		"the other one first":  {[]*leapmuxv1.MemoryInstructionsView{of(b), of(a)}, "Text of " + a + ".", "change-of-" + a},
		"the stated one first": {[]*leapmuxv1.MemoryInstructionsView{of(a), of(b)}, "Text of " + a + ".", "change-of-" + a},
		"only the other one":   {[]*leapmuxv1.MemoryInstructionsView{of(b)}, "", ""},
		"none has any":         {},
	} {
		t.Run(name, func(t *testing.T) {
			machine := newFakeMemory()
			machine.instructions, machine.git = tc.stored, &leapmuxv1.GetGitInfoResponse{RepositoryKey: a}
			startMemoryTab(t, machine)
			// Only the Worker knows the main key of a path, such as the one of the remote "upstream".
			for _, level := range []string{"repository:" + a, "repository:/srv/fork"} {
				data := runControl(t, "memory", "instructions", "get", level).Data(t)
				assert.Equal(t, tc.text, data["text"], level)
				assert.Equal(t, "repository:"+a, data["level"], level)
				runControl(t, "memory", "instructions", "edit", level, "--clear").Data(t)
				edits := called[*leapmuxv1.SetMemoryInstructionsRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure)
				last := edits[len(edits)-1]
				assert.Equal(t, a, last.GetLevel().GetRepositoryKey(), "%s: the level that the command read", level)
				assert.Equal(t, tc.expected, last.GetExpectedChangeId(), level)
			}
		})
	}
}

// A repository without a remote has no key until something is saved there.
func TestMemoryInstructions_OfARepositoryWithoutAKey(t *testing.T) {
	machine := newFakeMemory()
	startMemoryTab(t, machine)
	out := runControl(t, "memory", "instructions", "get", "repository:/srv/new")
	assert.Equal(t, "repository:/srv/new", out.Data(t)["level"])
	assert.Contains(t, out.Stderr, "no instructions")
	runControl(t, "memory", "instructions", "edit", "repository:/srv/new", "Be short.").Data(t)
	edits := called[*leapmuxv1.SetMemoryInstructionsRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure)
	assert.Equal(t, "/srv/new", edits[0].GetLevel().GetRepositoryPath(), "the Worker makes the key")
}

// An agent gets only the entries of the one key of its repository, so each spelling means this key.
func TestMemory_EachSpellingOfARepositoryIsOneLevel(t *testing.T) {
	machine := newFakeMemory(portEntry())
	short := memoryTestEntry("short0000000", 1, "Short", "x")
	short.Entry.Level = repositoryKeyLevel("gitserver/acme/app")
	machine.entries = append(machine.entries, short)
	machine.links = []*leapmuxv1.MemoryRepositoryGroup{{RepositoryKeys: []string{"box/acme/app", "github.com/acme/app"}}}
	startMemoryTab(t, machine)
	for _, stated := range []string{
		"github.com/acme/payments-api", "github.com/Acme/Payments-API", "GitHub.com/acme/payments-api.git/", "https://github.com/acme/payments-api.git",
		"https://me:secret@github.com/acme/payments-api", "me:secret@github.com/acme/payments-api", "git@github.com:acme/payments-api.git", "ssh://git@ssh.github.com:443/acme/payments-api",
	} {
		out := runControl(t, "memory", "create", "Text.", "--title", "New", "--level", "repository:"+stated)
		assert.Equal(t, "repository:github.com/acme/payments-api", out.Data(t)["level"], stated)
		changes := machine.changes()
		assert.Equal(t, "github.com/acme/payments-api", changes[len(changes)-1].GetChanges()[0].GetAdd().GetLevel().GetRepositoryKey(), stated)
		if stated == "github.com/acme/payments-api" {
			assert.Empty(t, out.Stderr)
		} else {
			assert.Equal(t, "Uses the repository github.com/acme/payments-api.\n", out.Stderr, stated)
		}
	}
	// A host can have a short name, and "acme/app" looks the same. So the memory must know such a key.
	for _, key := range []string{"gitserver/acme/app", "box/acme/app"} {
		runControl(t, "memory", "list", "--level", "repository:"+key).Data(t)
	}
	runControl(t, "memory", "list", "--level", "repository:https://newserver/acme/app").Data(t)

	saved := len(machine.changes())
	for _, stated := range []string{"acme/app", "Acme/App.git", "https://github.com/", "local/app", "ext::ssh host acme/app", "me:sec/ret@github.com:acme/app"} {
		f := runControl(t, "memory", "create", "Text.", "--title", "New", "--level", "repository:"+stated).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "is neither a path nor the key of a repository", stated)
		assert.Equal(t, []string{`give a path, such as "repository:.", a key, such as "repository:github.com/acme/app", or the URL of the repository`}, f.Hints)
		runControl(t, "memory", "link", stated, "github.com/acme/app").requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, machine.changes(), saved)
	for _, call := range machine.calls {
		assert.NotContains(t, fmt.Sprint(call.request), "sec", "no password leaves this computer")
	}
}

// The list of a level prints the start of an ID. An agent reads each entry with it, also one that it does
// not get by itself.
func TestMemory_AnAgentReadsAnEntryOfAnotherLevel(t *testing.T) {
	machine, tabs := newFakeMemory(portEntry()), &agentTabs{}
	machine.elsewhere = []*leapmuxv1.MemoryEntryView{memoryTestEntry("othr1entry00", 2, "Other", "Text."), memoryTestEntry("othr2entry00", 1, "Second", "x")}
	machine.byAgent, machine.others = true, tabs
	startMemoryTab(t, machine)
	printed := cli.ShortID(rowsOf(t, runControl(t, "memory", "list", "--level", "repository:github.com/acme/other").Data(t), "entries")[1]["id"].(string))
	require.Equal(t, "othr1ent", printed)
	assert.Equal(t, "Text.", runControl(t, "memory", "get", printed, "--history").Data(t)["text"])
	assert.Equal(t, "Text.", runControl(t, "memory", "get", printed+"@2").Data(t)["text"])
	runControl(t, "memory", "incorporate", printed, "--agent", "agent-1").Data(t)
	assert.Equal(t, []string{"othr1entry00"}, incorporations(machine)[0].GetEntryIds())

	f := runControl(t, "memory", "get", "othr").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Contains(t, f.Message, "matches 2 entries")
	assert.Equal(t, []cli.Candidate{{ID: "othr1entry00", Kind: "entry", Title: "Other"}, {ID: "othr2entry00", Kind: "entry", Title: "Second"}}, f.Candidates)
	runControl(t, "memory", "get", "oth").requireFailure(t, cli.CodeNotFound)

	// Reading is all that the agent can do. The Worker refuses the change, and the command passes it on.
	machine.set(func() {
		machine.failure[leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure] = &titleFailure{codes.PermissionDenied, "This entry stands on a level that you do not get."}
	})
	f = runControl(t, "memory", "delete", printed).requireFailure(t, cli.CodePermissionDenied)
	assert.Equal(t, "This entry stands on a level that you do not get.", f.Message)

	// A machine that fails says so. It must not say that the entry does not exist.
	machine.set(func() {
		machine.failure[leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure] = &titleFailure{codes.Internal, "the disk is broken"}
	})
	assert.Contains(t, runControl(t, "memory", "get", printed).requireFailure(t, cli.CodeInternal).Message, "the disk is broken")
}

func TestMemorySetFile(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.git = &leapmuxv1.GetGitInfoResponse{CheckoutRoot: "/repo", AttachedBranch: "feat/docs", RepositoryKey: "github.com/acme/app"}
	startMemoryTab(t, machine)
	const passage = "- The test database needs port 5433, because 5432 belongs to the main one."
	runControl(t, "memory", "set-file", "8f2k", "--path", "/repo/docs/AGENTS.md", "--passage", passage, "--task", "task-1").Data(t)
	runControl(t, "memory", "set-file", "8f2k", "--path", "/repo/AGENTS.md", "--passage", passage, "--branch", "other").Data(t)
	report := machine.changes()[0].GetChanges()[0].GetSetPassage()
	assert.Equal(t, "docs/AGENTS.md", report.GetPassage().GetPath())
	assert.Equal(t, "feat/docs", report.GetPassage().GetBranch(), "the present branch")
	assert.Equal(t, "github.com/acme/app", report.GetPassage().GetRepositoryKey())
	assert.Equal(t, passage, report.GetPassage().GetPassage())
	assert.Equal(t, "task-1", report.GetTaskId())
	assert.Equal(t, "other", machine.changes()[1].GetChanges()[0].GetSetPassage().GetPassage().GetBranch())

	machine.set(func() { machine.git.AttachedBranch = "" })
	runControl(t, "memory", "set-file", "8f2k", "--path", "/repo/AGENTS.md", "--passage", passage).requireFailure(t, cli.CodeUsage)
	machine.set(func() { machine.git = &leapmuxv1.GetGitInfoResponse{} })
	runControl(t, "memory", "set-file", "8f2k", "--path", "/tmp/AGENTS.md", "--passage", passage).requireFailure(t, cli.CodeNotFound)
	runControl(t, "memory", "set-file", "8f2k", "--path", "/repo/AGENTS.md").requireFailure(t, cli.CodeUsage)
}

func TestMemoryLinkAndUnlink(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	data := runControl(t, "memory", "link", "github.com/acme/app", "repository:git.example.com/acme/app").Data(t)
	assert.Equal(t, []any{"github.com/acme/app", "git.example.com/acme/app"}, data["repositories"])
	assert.Equal(t, "github.com/acme/app", runControl(t, "memory", "unlink", "github.com/acme/app").Data(t)["repository"])
	data = runControl(t, "memory", "link", "https://me:secret@github.com/Acme/App.git", "git@git.example.com:acme/app").Data(t)
	assert.Equal(t, []any{"github.com/acme/app", "git.example.com/acme/app"}, data["repositories"], "the keys that the Worker gets")
	runControl(t, "memory", "link", "github.com/acme/app").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "unlink", " ").requireFailure(t, cli.CodeUsage)
}

func TestMemoryStatus(t *testing.T) {
	machine := newFakeMemory()
	now := time.Now()
	machine.machines = []*leapmuxv1.AccountStoreMachine{
		{WorkerId: "worker-A", HasCopy: true, UpToDate: true, LastContactAt: timestamppb.New(now)},
		{WorkerId: "worker-B", HasCopy: true},
		{WorkerId: "worker-C"},
		{WorkerId: "worker-D", HasCopy: true, LastContactAt: timestamppb.New(now.Add(-73 * time.Hour))},
		{WorkerId: "worker-E", HasCopy: true, LastContactAt: timestamppb.New(now.Add(-40 * 24 * time.Hour))},
		{WorkerId: "worker-F", HasCopy: true, KeyChanged: true},
		{WorkerId: "worker-G", LastContactAt: timestamppb.New(now.Add(-49 * time.Hour))},
	}
	workerB, workerC := newFakeMemory(), newFakeMemory()
	workerB.status, workerC.status = storeWaitsForCopy, storeWaitsForFirst
	workers := append(onlineWorkers("worker-A", "worker-B", "worker-C"), workerRows("worker-D", "worker-E", "worker-F", "worker-G")...)
	startMemory(t, map[string]*fakeMemory{"worker-A": machine, "worker-B": workerB, "worker-C": workerC}, workers...)

	data := runControl(t, "memory", "status").Data(t)
	assert.Equal(t, true, data["enabled"])
	assert.NotContains(t, data, "mode")
	assert.Equal(t, "mac-mini", data["answered_by"])
	var states []any
	for _, row := range rowsOf(t, data, "machines") {
		states = append(states, row["state"])
	}
	assert.Equal(t, []any{"up_to_date", "gets_changes", "waits_for_copy", "offline", "offline", "key_changed", "offline"}, states)
	text := runControlText(t, "memory", "status").Stdout
	for _, sentence := range []string{
		"enabled: ", "Up to date", "Gets the last changes…", "Waits for a copy", "Offline for 3 days. It gets the changes when it is back.",
		"Offline for 40 days. It gets a full copy when it is back.", "Offline for 2 days. It gets a full copy when it is back.", "Its key changed, so it gets nothing",
	} {
		assert.Contains(t, text, sentence)
	}
}

func TestMemorySwitchText_IsTheOneOfTheContract(t *testing.T) {
	machine, other := newFakeMemory(), newFakeMemory()
	machine.state = &leapmuxv1.MemoryState{AgentsAtNextStart: 1}
	other.state = &leapmuxv1.MemoryState{AgentsAtNextStart: 1}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine, "worker-B": other}, onlineWorkers("worker-A", "worker-B")...)

	data := runControl(t, "memory", "enable").Data(t)
	assert.Equal(t, true, data["enabled"])
	assert.EqualValues(t, 2, data["agents_at_next_start"])
	assert.Equal(t, "The shared memory is on.\n"+contracts.MemorySwitchText+"\nThe own memories of 2 running agents change at their next start.\n", runControlText(t, "memory", "enable").Stdout)
	help := runControlText(t, "memory", "enable", "--help").Stdout
	assert.Contains(t, strings.Join(strings.Fields(help), " "), contracts.MemorySwitchText)
	assert.Equal(t, "The shared memory is off.\nThe own memories of 2 running agents change at their next start.\n", runControlText(t, "memory", "disable").Stdout)
}

func TestMemoryExport(t *testing.T) {
	machine := newFakeMemory()
	machine.markdown = "# LeapMux memory\n\n## You\n"
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	out := runControlText(t, "memory", "export", "--level", "user")
	assert.Equal(t, machine.markdown, out.Stdout, "a script can redirect it")
	assert.Contains(t, out.Stderr, "It has no earlier versions, no deleted entries, and no workspace titles.")
	assert.Equal(t, machine.markdown, runControl(t, "memory", "export").Data(t)["markdown"])
	exports := called[*leapmuxv1.ExportMemoryRequest](machine, leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure)
	assert.Len(t, exports[0].GetLevels(), 1)
	assert.Empty(t, exports[1].GetLevels())

	file := filepath.Join(t.TempDir(), "memory.md")
	require.NoError(t, os.WriteFile(file, []byte("old"), 0o644))
	assert.Equal(t, file, runControl(t, "memory", "export", "--output", file).Data(t)["file"])
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, machine.markdown, string(content))
	info, err := os.Stat(file)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	runControl(t, "memory", "export", "--output", "").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "export", "--output", filepath.Join(t.TempDir(), "absent", "memory.md")).requireFailure(t, cli.CodeInternal)
}

func TestMemory_AnAgentReadsAndSavesButDoesNotDecide(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.byAgent = true
	machine.requests = []*leapmuxv1.MemoryRequestView{waitingFileMatch("ask1file0000")}
	machine.notices = []*leapmuxv1.MemoryNoticeView{{
		NoticeId: "r-rev100000000", ChangeId: "n-1", Summary: "Changed role “Reviewer”",
		Notice: &leapmuxv1.MemoryNotice{
			Target: &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_RoleId{RoleId: reviewerRole}},
			Kind:   leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, ChangedBy: byCodex(), ChangedAt: timestamppb.New(memoryTestTime),
		},
	}}
	startMemoryTab(t, machine)
	file := filepath.Join(t.TempDir(), "memory.md")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	for _, args := range [][]string{
		{"approve", "ask1"}, {"deny", "ask1"}, {"snooze", "ask1"}, {"snooze", "r-rev1"}, {"dismiss", "r-rev1"},
		{"link", "github.com/a/x", "github.com/b/x"}, {"unlink", "github.com/a/x"},
		{"import"}, {"import", "codex"}, {"import", file, "--all"},
	} {
		f := runControl(t, append([]string{"memory"}, args...)...).requireFailure(t, cli.CodePermissionDenied)
		assert.Equal(t, "An agent cannot do this, because only the user decides about the shared memory.", f.Message, "%v", args)
	}
	for _, args := range [][]string{
		{"list"}, {"get", "8f2k"}, {"requests"}, {"requests", "ask1"}, {"notices"}, {"notices", "r-rev1"}, {"revert", "r-rev1"},
		{"instructions", "get", "user"}, {"status"}, {"export"},
		{"create", "x", "--title", "x", "--level", "workspace"}, {"edit", "8f2k", "--append", "x"}, {"move", "8f2k", "--to", "user"}, {"delete", "8f2k"}, {"undo", "8f2k"},
		{"instructions", "edit", "user", "x"}, {"enable"}, {"disable"},
	} {
		runControl(t, append([]string{"memory"}, args...)...).Data(t)
	}
}

func TestMemoryNotices_ListDetailDismissAndRevert(t *testing.T) {
	const hidden, shown = "a\u202eb", `a\u{202e}b`
	roleNotice := &leapmuxv1.MemoryNoticeView{
		NoticeId: "r-rev100000000", Revision: 2, ChangeId: "notice-chg-2",
		EarlierVersions:      2,
		DeletedEntries:       3,
		Summary:              "Deleted role “Reviewer " + hidden + "” and 3 entries",
		HasPermissionWarning: true,
		PermissionWarning:    "Runs with Bypass permissions",
		Notice: &leapmuxv1.MemoryNotice{
			Target:    &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_RoleId{RoleId: reviewerRole}},
			Kind:      leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED,
			ChangedBy: byCodex(), ChangedAt: timestamppb.New(memoryTestTime),
			TargetLabel: "Reviewer " + hidden,
		},
	}
	machine := newFakeMemory()
	machine.notices = []*leapmuxv1.MemoryNoticeView{roleNotice}
	machine.noticeDetails[roleNotice.GetNoticeId()] = &leapmuxv1.GetMemoryNoticeResponse{
		Notice: roleNotice,
		TotalDifferences: []*leapmuxv1.MemoryNoticeDifference{
			{Label: "Permissions", OldValue: "Smart", NewValue: "Bypass " + hidden, IsWarning: true},
		},
		EarlierVersions: []*leapmuxv1.MemoryNoticeEarlierVersion{
			{
				Number: 2, RestoreChangeId: "v2-chg", ReplacedAt: timestamppb.New(memoryTestTime), ReplacedBy: byCodex(),
				Differences: []*leapmuxv1.MemoryNoticeDifference{{Label: "Status", OldValue: "Active", NewValue: "Deleted"}},
			},
			{
				Number: 1, RestoreChangeId: "v1-chg", ReplacedAt: timestamppb.New(memoryTestTime.Add(-time.Hour)), ReplacedBy: byCodex(),
				Differences: []*leapmuxv1.MemoryNoticeDifference{{Label: "Permissions", OldValue: "Smart", NewValue: "Bypass"}},
			},
		},
	}
	machine.restoreNoticeResp = &leapmuxv1.RestoreMemoryNoticeTargetResponse{
		RestoredEntries: 2,
		SkippedEntries:  1,
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	// List notices (JSON and table).
	rows := rowsOf(t, runControl(t, "memory", "notices").Data(t), "notices")
	require.Len(t, rows, 1)
	assert.Equal(t, "r-rev100000000", rows[0]["id"])
	assert.Equal(t, "deleted", rows[0]["kind"])
	assert.EqualValues(t, 2, rows[0]["versions"])
	table := runControlText(t, "memory", "notices").Stdout
	assert.Regexp(t, `ID +KIND +TARGET +BY +VERSIONS +CHANGED`, table)
	assert.Contains(t, table, "r-rev100")

	// Detail notice shows cumulative diff, earlier versions, Bypass warning, deleted entries, and escapes hidden characters.
	detail := runControlText(t, "memory", "notices", "r-rev1").Stdout
	assert.Contains(t, detail, "Reviewer "+shown)
	assert.Contains(t, detail, "deleted entries: 3 (restored together with this role)")
	assert.Contains(t, detail, "warning: Runs with Bypass permissions")
	assert.Contains(t, detail, "Changes since version 1")
	assert.Contains(t, detail, "after: Bypass "+shown)
	assert.Contains(t, detail, "Earlier versions. Bring one back with: leapmux memory revert r-rev100 --version <number>")
	assert.Contains(t, detail, "Version 2, until")
	assert.Contains(t, detail, "Version 1, until")

	// Revert with --version and restored/skipped entry counts.
	revText := runControlText(t, "memory", "revert", "r-rev1", "--version", "2").Stdout
	assert.Contains(t, revText, "Restored Role: Reviewer "+shown+" and 2 entries to version 2.")
	assert.Contains(t, revText, "1 entry already restored or moved elsewhere was left untouched.")
	reverts := called[*leapmuxv1.RestoreMemoryNoticeTargetRequest](machine, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure)
	require.Len(t, reverts, 1)
	assert.Equal(t, uint32(2), reverts[0].GetVersion())
	assert.Equal(t, "notice-chg-2", reverts[0].GetExpectedChangeId())

	// Dismiss sends ExpectedChangeId and Dismiss action.
	disText := runControlText(t, "memory", "dismiss", "r-rev1").Stdout
	assert.Equal(t, "Dismissed notice r-rev100.\n", disText)
	dismisses := called[*leapmuxv1.SetMemoryNoticeRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure)
	require.Len(t, dismisses, 1)
	assert.NotNil(t, dismisses[0].GetDismiss())
	assert.Equal(t, "notice-chg-2", dismisses[0].GetExpectedChangeId())

	// Error cases (including refusal on untouched CREATED notice).
	runControl(t, "memory", "notices", "nope").requireFailure(t, cli.CodeNotFound)
	runControl(t, "memory", "dismiss", "nope").requireFailure(t, cli.CodeNotFound)
	runControl(t, "memory", "revert", "nope").requireFailure(t, cli.CodeNotFound)
	runControl(t, "memory", "revert", "r-rev1", "--version", "0").requireFailure(t, cli.CodeUsage)

	machine.set(func() {
		machine.notices = append(machine.notices, &leapmuxv1.MemoryNoticeView{
			NoticeId:        "e-new100000000",
			ChangeId:        "notice-new-1",
			EarlierVersions: 0,
			Notice: &leapmuxv1.MemoryNotice{
				Target:      &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_EntryId{EntryId: "e-new"}},
				Kind:        leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED,
				TargetLabel: "Fresh fact",
				ChangedBy:   byCodex(),
				ChangedAt:   timestamppb.New(memoryTestTime),
			},
		})
		machine.failure[leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure] = &titleFailure{
			code:    codes.FailedPrecondition,
			message: "This item has no earlier version to restore. Delete it instead.",
		}
	})
	untouchedOut := runControl(t, "memory", "revert", "e-new1")
	untouchedOut.requireFailure(t, cli.CodeConflict)
	assert.Contains(t, untouchedOut.Stderr, "no earlier version to restore")
}

// In a tab, a call with --hub would act as the user, so the rules for an agent would not hold.
func TestMemory_HasNoFlagThatLeavesTheTab(t *testing.T) {
	startMemoryTab(t, newFakeMemory(portEntry()))
	for _, flag := range []string{"--hub=https://example.com", "--ssh=box", "--via-worker=box"} {
		runControl(t, "memory", "list", flag).requireFailure(t, cli.CodeUsage)
	}
}

func TestMemory_WithoutAnOnlineWorker(t *testing.T) {
	startMemory(t, nil, workerRows("worker-A")...)
	for _, args := range [][]string{{"list"}, {"create", "x", "--title", "x"}, {"status"}} {
		out := runControl(t, append([]string{"memory"}, args...)...)
		f := out.requireFailure(t, cli.CodeWorkerOffline)
		assert.Equal(t, "None of your machines is online. They keep the shared memory, so start one of them.", f.Message)
		assert.Equal(t, 7, out.Code)
	}
}

func TestMemory_AsksTheNextWorker(t *testing.T) {
	broken, waits, ready := newFakeMemory(), newFakeMemory(), newFakeMemory(portEntry())
	broken.failure[leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure] = &titleFailure{codes.Internal, "the disk is broken"}
	waits.status = storeWaitsForCopy
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": broken, "worker-B": waits, "worker-C": ready}, onlineWorkers("worker-A", "worker-B", "worker-C")...)
	out := runControl(t, "memory", "list")
	assert.Len(t, rowsOf(t, out.Data(t), "entries"), 1)
	assert.Empty(t, out.Stderr, "the answer is complete")
	assert.Zero(t, len(called[*leapmuxv1.ListMemoryRequest](waits, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure)))
	assert.Equal(t, []string{"worker-A", "worker-B", "worker-C"}, harness.openedWorkers()[:3])

	// One machine is enough, and it is the stated one.
	runControl(t, "memory", "list", "--worker", "id:worker-B").Data(t)
	assert.Len(t, called[*leapmuxv1.ListMemoryRequest](waits, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure), 1)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-B")
	runControl(t, "memory", "list").Data(t)
	assert.Len(t, called[*leapmuxv1.ListMemoryRequest](waits, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure), 2)
}

func TestMemory_AMachineThatHangs(t *testing.T) {
	hanging := newFakeMemory()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hanging.hangs = release
	startMemory(t, map[string]*fakeMemory{"worker-A": hanging, "worker-B": newFakeMemory(portEntry())}, onlineWorkers("worker-A", "worker-B")...)
	memoryNextMachineDelay = 100 * time.Millisecond
	assert.Len(t, rowsOf(t, runControl(t, "memory", "list").Data(t), "entries"), 1)
}

func TestMemory_WaitsForItsFirstCopy(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.name, machine.status = "laptop", storeWaitsForFirst
	machine.machines = []*leapmuxv1.AccountStoreMachine{{WorkerId: "worker-A"}, {WorkerId: "worker-offline", HasCopy: true}, {WorkerId: "worker-changed", HasCopy: true, KeyChanged: true}}
	refused := &titleFailure{codes.FailedPrecondition, "This machine waits for a copy of the shared memory, so it can only save new entries."}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, append(onlineWorkers("worker-A"), workerRows("worker-offline")...)...)

	for _, args := range [][]string{{"list"}, {"status"}} {
		out := runControl(t, append([]string{"memory"}, args...)...)
		out.Data(t)
		assert.Contains(t, out.Stderr, "laptop waits for its first copy of the shared memory, so this list is not complete. Start one of these machines: worker-o.", "%v", args)
	}
	assert.NotContains(t, runControl(t, "memory", "status").Data(t), "enabled", "it does not know the setting")

	data := runControl(t, "memory", "create", "x", "--title", "x").Data(t)
	assert.Equal(t, "waiting_for_hub", data["state"])
	assert.Contains(t, runControlText(t, "memory", "create", "x", "--title", "x").Stdout, "Saved on this machine. LeapMux sends it to your other machines when it reaches the Hub.")
	machine.set(func() { machine.failure[leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure] = refused })
	f := runControl(t, "memory", "edit", "8f2k", "--append", "x").requireFailure(t, cli.CodeConflict)
	assert.Equal(t, refused.message, f.Message)

	machine.set(func() { machine.status = storeWaitsForCopy })
	out := runControl(t, "memory", "list")
	assert.Contains(t, out.Stderr, "laptop gets the last changes, so this can be out of date.")
	assert.Equal(t, true, runControl(t, "memory", "status").Data(t)["enabled"], "an old copy knows the setting")
}

// Only the machine of an agent knows what the agent read.
func TestMemory_AsksTheMachineOfTheAgent(t *testing.T) {
	agentID := fullTestID("agent")
	first, own := newFakeMemory(portEntry()), newFakeMemory(portEntry(), clockEntry(), memoryTestEntry("lost00000000", 1, "Lost", "x"), memoryTestEntry("next00000000", 1, "Next", "x"))
	own.entries[0].HeldChangeId = entryPort + "-change-2"
	own.entries[1].HeldChangeId = own.entries[1].GetChangeId()
	own.entries[2].HeldChangeId, own.entries[2].Lost = own.entries[2].GetChangeId(), true
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": first, "worker-B": own}, onlineWorkers("worker-A", "worker-B")...)
	harness.hub.locateTab = &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabId: agentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, TileId: "root-1", WorkerId: "worker-B", WorkspaceId: ciWorkspace,
	}

	rows := rowsOf(t, runControl(t, "memory", "list", "--agent", agentID).Data(t), "entries")
	var has []any
	for _, row := range rows {
		has = append(has, row["agent_has"])
	}
	assert.Equal(t, []any{"older", "yes", "no longer", "with its next input"}, has)
	assert.Zero(t, first.countCalls())
	lists := called[*leapmuxv1.ListMemoryRequest](own, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure)
	assert.Equal(t, agentID, lists[0].GetAgentId())
	assert.Contains(t, runControlText(t, "memory", "list", "--agent", agentID).Stdout, "AGENT HAS")
	runControl(t, "memory", "list", "--agent", agentID, "--worker", "worker-A").requireFailure(t, cli.CodeUsage)
}

func TestWorkspaceDelete_CountsTheEntriesOfTheMemory(t *testing.T) {
	waits := newFakeMemory()
	waits.status = storeWaitsForFirst
	for name, machine := range map[string]*fakeMemory{
		"with entries": newFakeMemory(portEntry(), clockEntry()), "empty": newFakeMemory(), "no machine answers": nil, "a machine without a copy": waits,
	} {
		t.Run(name, func(t *testing.T) {
			harness := startAccountHub(t)
			// Before the first command, because each command can ask every online machine.
			harness.perWorker = map[string]controlipc.LocalDispatcher{}
			if machine != nil {
				harness.perWorker["worker-B"] = machine
			}
			workspaceID, _ := runControl(t, "workspace", "create", "CI").Data(t)["id"].(string)
			require.NotEmpty(t, workspaceID)
			harness.hub.layout = newStateBuilder().workspace(workspaceID, "root-1").leafNode("root-1", "", "m").st
			if machine == nil {
				harness.hub.workers = workerRows("worker-A")
			} else {
				harness.hub.workers = onlineWorkers("worker-B")
			}
			out := runControl(t, "workspace", "delete", workspaceID)
			data := out.Data(t)
			switch name {
			case "with entries":
				assert.EqualValues(t, 2, data["memory_entries"])
				assert.Contains(t, out.Stderr, "2 entries of the shared memory in this workspace: LeapMux moves them to Deleted")
				lists := called[*leapmuxv1.ListMemoryRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure)
				assert.Equal(t, workspaceID, lists[0].GetLevels()[0].GetWorkspaceId())
				assert.Empty(t, machine.changes(), "the account store moves them by itself")
			case "empty":
				assert.EqualValues(t, 0, data["memory_entries"])
				assert.NotContains(t, out.Stderr, "shared memory")
			default:
				assert.NotContains(t, data, "memory_entries", "nobody counted them")
				assert.Contains(t, out.Stderr, "No online machine could count the entries of the shared memory in this workspace. LeapMux moves them to Deleted, and keeps them there for 30 days.")
			}
		})
	}
}

func TestMemoryCompletion(t *testing.T) {
	deleted := memoryTestEntry("dead00000000", 2, "Old", "Gone.")
	deleted.Deleted = true
	machine := newFakeMemory(portEntry(), clockEntry(), deleted)
	machine.requests = []*leapmuxv1.MemoryRequestView{waitingFileMatch("ask1file0000")}
	machine.notices = []*leapmuxv1.MemoryNoticeView{{NoticeId: "r-rev100000000", Summary: "Changed role"}}
	startMemoryTab(t, machine)
	for _, tc := range []struct {
		args    []string
		has     []string
		without string
	}{
		{[]string{"get", ""}, []string{"\tPort of the test database\n", "\tRetry tests use a fake clock\n"}, "Old"},
		{[]string{"get", "8f"}, []string{"8f2k"}, "q7r2"},
		{[]string{"delete", "8f2k", "q7"}, []string{"q7r2"}, "8f2k"},
		{[]string{"restore", "dead"}, []string{"dead"}, "8f2k"},
		{[]string{"approve", ""}, []string{"ask1", "\tPort of the test database"}, "q7r2"},
		{[]string{"notices", ""}, []string{"r-rev1", "\tChanged role"}, "ask1"},
		{[]string{"snooze", ""}, []string{"ask1", "r-rev1"}, "q7r2"},
		{[]string{"move", "8f2k", "--to", "rep"}, []string{"repository\n", "repository:\n"}, "user"},
		{[]string{"instructions", "get", "u"}, []string{"user\n"}, "role"},
	} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete", "memory"}, tc.args...)...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		for _, want := range tc.has {
			assert.Contains(t, out.Stdout, want, "%v", tc.args)
		}
		assert.NotContains(t, out.Stdout, tc.without, "%v", tc.args)
	}
}

func TestPlainCommand_FlagParityWithCLI(t *testing.T) {
	t.Parallel()
	root := NewCommand()
	refused := memory.RefusedPlainFlags()
	allowed := memory.PlainCommandFlags()
	require.NotEmpty(t, allowed)

	for verb, wantFlags := range allowed {
		parts := append([]string{"memory"}, strings.Fields(verb)...)
		leaf, rest, err := root.Find(parts)
		require.NoError(t, err, "verb %q", verb)
		require.Empty(t, rest, "verb %q", verb)
		require.NotNil(t, leaf, "verb %q", verb)

		// Collect every flag available on this leaf (local + non-disallowed inherited).
		cliFlags := map[string]bool{}
		addFlag := func(f *pflag.Flag) {
			takesValue := f.Value.Type() != "bool"
			longToken := "--" + f.Name
			if slices.Contains(refused, longToken) {
				assert.NotContains(t, wantFlags, longToken, "verb %q must not allow refused flag %s", verb, longToken)
				return
			}
			cliFlags[longToken] = takesValue
			if f.Shorthand != "" {
				cliFlags["-"+f.Shorthand] = takesValue
			}
		}
		leaf.Flags().VisitAll(addFlag)
		leaf.InheritedFlags().VisitAll(func(f *pflag.Flag) {
			if cli.IsInheritedFlagDisallowed(leaf, f.Name) {
				return
			}
			addFlag(f)
		})
		// Cobra adds --help/-h lazily when HelpFunc/InitDefaultHelpFlag runs.
		leaf.InitDefaultHelpFlag()
		if hf := leaf.Flags().Lookup("help"); hf != nil {
			addFlag(hf)
		}

		for token, takesValue := range cliFlags {
			gotTakesValue, ok := wantFlags[token]
			assert.True(t, ok, "verb %q CLI flag %s must be classified in PlainCommand (allowlist or RefusedPlainFlags)", verb, token)
			if ok {
				assert.Equal(t, takesValue, gotTakesValue, "verb %q flag %s takesValue mismatch", verb, token)
			}
		}
		for token := range wantFlags {
			_, ok := cliFlags[token]
			assert.True(t, ok, "verb %q PlainCommand allowlist entry %s does not exist on CLI command", verb, token)
		}
		_ = (*cobra.Command)(leaf)
	}
}

func TestMemoryNotices_CLIRegressions(t *testing.T) {
	t.Run("id:notice- prefix resolves and EarlierVersions actor escapes hidden Unicode", func(t *testing.T) {
		machine := newFakeMemory()
		actorWithHidden := byCodex()
		actorWithHidden.GetAgent().Title = "Sneaky\u202eBot"
		machine.notices = []*leapmuxv1.MemoryNoticeView{{
			NoticeId: "settings",
			ChangeId: "set-chg-1",
			Summary:  "Shared memory: Off → On",
			Notice: &leapmuxv1.MemoryNotice{
				Kind:      leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED,
				Target:    memory.SettingsNoticeTarget(),
				ChangedBy: byCodex(),
				ChangedAt: timestamppb.New(memoryTestTime),
			},
		}}
		machine.noticeDetails["settings"] = &leapmuxv1.GetMemoryNoticeResponse{
			Notice: machine.notices[0],
			EarlierVersions: []*leapmuxv1.MemoryNoticeEarlierVersion{{
				Number:     1,
				ReplacedAt: timestamppb.New(memoryTestTime),
				ReplacedBy: actorWithHidden,
			}},
		}
		startMemoryTab(t, machine)

		out := runControlText(t, "memory", "notices", "id:notice-settings").Stdout
		assert.Contains(t, out, `Sneaky\u{202e}Bot`)
		assert.NotContains(t, out, "\u202e")

		// Snooze with id:notice-settings succeeds even when Shared Memory is Off (ListMemoryRequests returns ErrOff).
		machine.set(func() { machine.state.Enabled = false })
		snoozeData := runControl(t, "memory", "snooze", "id:notice-settings", "--duration", "30m").Data(t)
		assert.Equal(t, "settings", snoozeData["id"])
		assert.Equal(t, "notice", snoozeData["kind"])
	})

	t.Run("agent instructions edit while Shared Memory is Off returns ErrOff on Aborted fallback", func(t *testing.T) {
		machine := newFakeMemory()
		machine.byAgent = true
		machine.state.Enabled = false
		machine.failure = map[string]*titleFailure{
			leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure: {code: codes.Aborted, message: "Somebody changed this meanwhile."},
		}
		startMemoryTab(t, machine)
		t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", "agent-1")

		errOut := runControl(t, "memory", "instructions", "edit", "user", "New rule.").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, strings.ToLower(errOut.Message), "shared memory is off")
	})
}

func TestMemorySearchCommand(t *testing.T) {
	machine := newFakeMemory(portEntry())
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			if method == leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure {
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{{
					Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY,
					HitId:    "memory:8f2k",
					WorkerId: "worker-A",
					Title:    "Port of the test database",
					Snippet:  []*leapmuxv1.SearchTextSegment{{Text: "needs port 5432", Matched: true}},
					Target: &leapmuxv1.SearchHit_Memory{
						Memory: &leapmuxv1.MemoryHitTarget{EntryId: "8f2k", Level: "user"},
					},
				}}, &leapmuxv1.SearchStreamEnd{Complete: true})
				return
			}
			machine.DispatchWith(t.Context(), channel.Caller{}, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
		},
	}
	hub := &recordingHub{
		workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
	}
	startSpawnIPC(t, hub, disp)

	data := runControl(t, "memory", "search", "5432", "--level", "user").Data(t)
	hits, ok := data["hits"].([]any)
	require.True(t, ok)
	require.Len(t, hits, 1)
	first := hits[0].(map[string]any)
	assert.Equal(t, "memory:8f2k", first["locator"])
	assert.Equal(t, "leapmux memory get 8f2k", first["follow_up"])
}

func TestMemorySearch_SD4_ResolvesAndValidatesLevels(t *testing.T) {
	var (
		mu             sync.Mutex
		capturedLevels [][]string
	)
	const reviewerRoleID = "role12345678"
	machine := newFakeMemory(portEntry())
	machine.roles = []*leapmuxv1.MemoryRoleView{{
		RoleId: reviewerRoleID,
		Role:   &leapmuxv1.MemoryRole{Name: "Reviewer"},
	}}
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			if method == leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure {
				var req leapmuxv1.SearchMemoryRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				mu.Lock()
				capturedLevels = append(capturedLevels, slices.Clone(req.GetLevels()))
				mu.Unlock()
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
				return
			}
			machine.DispatchWith(t.Context(), channel.Caller{}, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
		},
	}
	hub := &recordingHub{
		workers:    []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		workspaces: []*leapmuxv1.Workspace{{Id: ciWorkspace, CreatedBy: hubChannelUser}},
		titles:     map[string]string{ciWorkspace: "CI"},
	}
	h := startHubChannelHarness(t, hub, disp)
	h.dispatcher.Handle(leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure, channel.Registration{Streaming: true}, disp.DispatchWith)
	t.Setenv("LEAPMUX_HUB", h.url)

	// Invalid --level values must fail with CodeUsage before dialing any Worker RPC.
	for _, bad := range []string{"", "team", "user:me", "repository:", "workspace: ", "Repository"} {
		f := runControl(t, "memory", "search", "5432", "--level", bad).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "is no level", "%q", bad)
	}
	assert.Empty(t, capturedLevels, "invalid --level must fail before dialing")
	assert.Zero(t, machine.countCalls(), "invalid --level must fail before dialing")

	// Named workspace, repository key, named role, and user resolve to canonical SearchMemoryRequest.Levels.
	_ = runControl(t, "memory", "search", "5432",
		"--level", "user",
		"--level", "workspace:title:CI",
		"--level", "repository:github.com/acme/app",
		"--level", "role:Reviewer",
	).Data(t)
	require.Len(t, capturedLevels, 1)
	assert.Equal(t, []string{
		"user",
		"workspace:" + ciWorkspace,
		"repository:github.com/acme/app",
		"role:" + reviewerRoleID,
	}, capturedLevels[0])

	// Local repository path shorthand resolves to repository:<key>.
	repoDir := testutil.NewGitRepo(t)
	require.NoError(t, exec.Command("git", "-C", repoDir, "remote", "add", "origin", "git@github.com:Acme/App.git").Run())
	t.Chdir(repoDir)
	_ = runControl(t, "memory", "search", "5432", "--level", "repository").Data(t)
	require.Len(t, capturedLevels, 2)
	assert.Equal(t, []string{"repository:github.com/acme/app"}, capturedLevels[1])

	// Inside an agent tab targeting its own Worker, calling-tab shorthand "--level workspace"
	// serializes to "workspace:" so the Worker fills in the agent's own workspace ID.
	t.Run("calling-tab workspace shorthand", func(t *testing.T) {
		var tabLevels []string
		tabMachine := newFakeMemory(portEntry())
		tabDisp := &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				if method == leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure {
					var req leapmuxv1.SearchMemoryRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					tabLevels = slices.Clone(req.GetLevels())
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
					return
				}
				tabMachine.DispatchWith(t.Context(), channel.Caller{}, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
			},
		}
		startSpawnIPC(t, &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}, tabDisp)
		t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", "agent-1")

		_ = runControl(t, "memory", "search", "5432", "--level", "workspace").Data(t)
		assert.Equal(t, []string{"workspace:"}, tabLevels)

		// Inside a tab (or with --worker), repository path levels resolve to MemoryLevel_RepositoryPath
		// and must serialize with the distinct "repository_path:" prefix so the Worker resolves the path.
		_ = runControl(t, "memory", "search", "5432", "--level", "repository").Data(t)
		assert.Equal(t, []string{"repository_path:" + repoDir}, tabLevels)
	})

	t.Run("remote worker repository path", func(t *testing.T) {
		prevLen := len(capturedLevels)
		_ = runControl(t, "memory", "search", "5432", "--worker", "worker-A", "--level", "repository:/srv/repos/payments").Data(t)
		require.Len(t, capturedLevels, prevLen+1)
		assert.Equal(t, []string{"repository_path:/srv/repos/payments"}, capturedLevels[prevLen])
	})
}
