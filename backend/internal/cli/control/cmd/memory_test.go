package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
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
	assert.Empty(t, changes[0].GetAskReason())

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

func TestMemory_AChangeThatWaits(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.outcome = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_WAITING
	startMemoryTab(t, machine)
	data := runControl(t, "memory", "edit", "8f2k", "--append", "It is slow.", "--ask", "It contradicts AGENTS.md.").Data(t)
	assert.Equal(t, "waiting", data["state"])
	assert.Equal(t, "question-"+entryPort, data["request_id"])
	assert.Equal(t, "It contradicts AGENTS.md.", machine.changes()[0].GetAskReason())
	text := runControlText(t, "memory", "create", "Use tabs.", "--title", "Tabs", "--level", "user")
	assert.Zero(t, text.Code)
	assert.Equal(t, "Tabs: This change waits for the user. See the decision with: leapmux memory requests question\n", text.Stdout)
	runControl(t, "memory", "delete", "8f2k", "--ask", " ").requireFailure(t, cli.CodeUsage)
}

func TestMemory_AnAgentSavesInItsWorkspace(t *testing.T) {
	machine := newFakeMemory()
	startMemoryTab(t, machine)
	runControl(t, "memory", "create", "Use port 5433.", "--title", "Port").Data(t)
	assert.True(t, proto.Equal(workspaceLevel(""), machine.changes()[0].GetChanges()[0].GetAdd().GetLevel()), "the Worker fills the ID in")
	store := called[*leapmuxv1.GetAccountStoreRequest](machine, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure)
	assert.False(t, store[0].GetRefresh(), "the Worker of a tab has every change already")

	t.Setenv("LEAPMUX_CONTROL_WORKING_DIR", "/repo")
	runControl(t, "memory", "create", "Use port 5433.", "--title", "Port", "--level", "repository").Data(t)
	assert.Equal(t, "/repo", machine.changes()[1].GetChanges()[0].GetAdd().GetLevel().GetRepositoryPath(), "the folder of the tab")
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
		runControl(t, "memory", "create", "Use port 5433.", "--title", "Port").Data(t)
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
	appends := func(entryID string) *leapmuxv1.MemoryEntryChange {
		return &leapmuxv1.MemoryEntryChange{EntryId: entryID, Change: &leapmuxv1.MemoryEntryChange_Edit{Edit: &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_Append{Append: "It is slow."}}}}
	}
	moves := waitingRequest("ask2move0000", &leapmuxv1.MemoryEntryChange{EntryId: entryPort, Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: workspaceLevel(ciArchived)}})
	moves.Present, moves.Proposed = entry, &leapmuxv1.MemoryEntryDraft{Title: "Port", Text: "x", Level: workspaceLevel(ciArchived)}
	edits := waitingRequest("ask3edit0000", appends("here00000000"))
	edits.Present, edits.Proposed = stands, &leapmuxv1.MemoryEntryDraft{Title: "Here", Text: "x It is slow.", Level: workspaceLevel(ciArchived)}
	machine.requests = []*leapmuxv1.MemoryRequestView{waitingRequest("ask1edit0000", appends(entryPort)), moves, edits}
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
			{"approve", "ask1", "--level", level},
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
	for _, args := range [][]string{{"approve", "ask2"}, {"restore", "gone"}, {"undo", "back"}} {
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
	runControl(t, "memory", "approve", "ask3").Data(t) // The entry stands there already.
	// The first one is a creation, so its undo deletes the entry. The last one is a restored entry, so it does the same.
	runControl(t, "memory", "undo", "8f2k", "away", "same", "goes").Data(t)
	runControl(t, "memory", "deny", "ask2").Data(t)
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
		machine := start(t, &fakeBatch{failure: &titleFailure{codes.FailedPrecondition, "This level holds 500 entries, the most that it can hold."}})
		out := runControl(t, command("move", "--to", "user")...)
		f := out.requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "Changed 100 of 150 entries. This level holds 500 entries, the most that it can hold.", f.Message)
		assert.Equal(t, ids[:batch], savedIDs(t, partial(t, out)))

		// An agent can have asked about the earlier ones, and nothing is saved then.
		machine.set(func() {
			machine.calls, machine.outcome = nil, leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_WAITING
		})
		f = runControl(t, command("move", "--to", "user")...).requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "Changed 0 of 150 entries, and 100 changes wait for the user. This level holds 500 entries, the most that it can hold.", f.Message)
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

func waitingRequest(id string, change *leapmuxv1.MemoryEntryChange) *leapmuxv1.MemoryRequestView {
	return &leapmuxv1.MemoryRequestView{
		RequestId: id, ChangeId: id + "-change", Present: portEntry(),
		Request: &leapmuxv1.MemoryRequest{
			Question: &leapmuxv1.MemoryRequest_Change{Change: change}, Reason: "The port changed.", AskedBy: byCodex(), AskedAt: timestamppb.New(memoryTestTime),
			State: leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
		},
	}
}

func TestMemoryRequests(t *testing.T) {
	edit := waitingRequest("ask1edit0000", &leapmuxv1.MemoryEntryChange{EntryId: entryPort, Change: &leapmuxv1.MemoryEntryChange_Edit{
		Edit: &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_Replacement{Replacement: &leapmuxv1.MemoryTextReplacement{OldText: "5432", NewText: "5433"}}},
	}})
	edit.Outdated = true
	add := waitingRequest("ask2add00000", &leapmuxv1.MemoryEntryChange{EntryId: "new", Change: &leapmuxv1.MemoryEntryChange_Add{Add: &leapmuxv1.MemoryEntryDraft{Title: "Tabs", Text: "Use tabs.", Level: userLevel()}}})
	add.Present = nil
	remote := &leapmuxv1.MemoryRequestView{RequestId: "ask3remote00", Request: &leapmuxv1.MemoryRequest{
		State:    leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
		Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{Folder: "/repo", PreviousKey: "github.com/a/x", PresentKey: "github.com/b/x"}},
	}}
	file := &leapmuxv1.MemoryRequestView{RequestId: "ask4file0000", Present: portEntry(), Request: &leapmuxv1.MemoryRequest{
		State:    leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING,
		Question: &leapmuxv1.MemoryRequest_FileMatch{FileMatch: &leapmuxv1.MemoryFileMatch{EntryId: entryPort, Passage: &leapmuxv1.MemoryFilePassage{Path: "AGENTS.md", Branch: "docs", DefaultBranch: "main"}}},
	}}
	denied := waitingRequest("ask5denied00", &leapmuxv1.MemoryEntryChange{EntryId: entryPort, Change: &leapmuxv1.MemoryEntryChange_Delete{}})
	denied.Request.State, denied.Request.DecisionNote = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED, "It is still true."
	machine := newFakeMemory(portEntry())
	machine.requests = []*leapmuxv1.MemoryRequestView{edit, add, remote, file, denied}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	rows := rowsOf(t, runControl(t, "memory", "requests").Data(t), "requests")
	require.Len(t, rows, 4)
	kinds := make([]any, len(rows))
	for i, row := range rows {
		kinds[i] = row["kind"]
	}
	assert.Equal(t, []any{"edit", "add", "remote_changed", "in_agents_md"}, kinds)
	assert.Equal(t, true, rows[0]["outdated"])
	assert.Equal(t, map[string]any{"replaces": "5432", "text": "5433"}, rows[0]["proposed"])
	assert.Equal(t, "Port of the test database", rows[0]["title"])
	assert.Equal(t, map[string]any{"title": "Tabs", "text": "Use tabs.", "level": "user"}, rows[1]["proposed"])
	assert.Equal(t, "github.com/a/x", rows[2]["previous_repository"])
	assert.Equal(t, "docs", rows[3]["passage"].(map[string]any)["branch"])
	assert.Equal(t, "In AGENTS.md on main", rows[3]["reason"])
	assert.Len(t, rowsOf(t, runControl(t, "memory", "requests", "--all").Data(t), "requests"), 5)

	// An agent looks at the decision with the ID that it got.
	one := runControl(t, "memory", "requests", "ask5").Data(t)
	assert.Equal(t, "denied", one["state"])
	assert.Equal(t, "It is still true.", one["decision_note"])
	runControl(t, "memory", "requests", "nope").requireFailure(t, cli.CodeNotFound)
	runControl(t, "memory", "requests", "ask5", "--all").requireFailure(t, cli.CodeUsage)
	assert.Regexp(t, `ID +KIND +TITLE +STATE +REASON +FROM +ASKED`, runControlText(t, "memory", "requests").Stdout)
}

// A change on another level makes a new entry. The command says both facts: what it saved, and that the
// entry itself stays.
func TestMemoryApprove_OnAnotherLevel(t *testing.T) {
	machine := newFakeMemory(portEntry())
	question := waitingRequest("ask1edit0000", &leapmuxv1.MemoryEntryChange{EntryId: entryPort, Change: &leapmuxv1.MemoryEntryChange_Edit{
		Edit: &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_FullText{FullText: "The new text."}},
	}})
	machine.requests = []*leapmuxv1.MemoryRequestView{question}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	data := runControl(t, "memory", "approve", "ask1", "--level", "user").Data(t)
	assert.Equal(t, "allowed", data["state"])
	saved, kept := data["saved_entry"].(map[string]any), data["kept_entry"].(map[string]any)
	assert.Equal(t, "newentry0000", saved["id"])
	assert.Equal(t, "user", saved["level"])
	assert.Equal(t, entryPort, kept["id"])
	assert.Equal(t, portEntry().GetEntry().GetText(), kept["text"])
	text := runControlText(t, "memory", "approve", "ask1", "--level", "user").Stdout
	assert.Equal(t, "Saved newentry as a new entry of user: Port of the test database\n"+
		"8f2kport of repository github.com/acme/app stays as it is.\n"+
		"Undo it with: leapmux memory undo newentry\n", text)

	// An agent looks its question up later, and it must not think that its change holds everywhere.
	question.Request.State, question.Request.SavedEntryId = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED, "newentry0000"
	data = runControl(t, "memory", "requests", "ask1").Data(t)
	assert.Equal(t, "newentry0000", data["saved_entry_id"])
	assert.Equal(t, entryPort, data["entry_id"])
	assert.Contains(t, runControlText(t, "memory", "requests", "ask1").Stdout, "newentry")
	question.Request.State, question.Request.SavedEntryId = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING, ""

	// Without another level, the entry itself changes.
	data = runControl(t, "memory", "approve", "ask1").Data(t)
	assert.NotContains(t, data, "saved_entry_id")
	assert.NotContains(t, data, "saved_entry")
	assert.NotContains(t, data, "kept_entry")
}

func TestMemoryApproveDenyAndSnooze(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.requests = []*leapmuxv1.MemoryRequestView{waitingRequest("ask1edit0000", &leapmuxv1.MemoryEntryChange{EntryId: entryPort, Change: &leapmuxv1.MemoryEntryChange_Delete{}})}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	assert.Equal(t, "allowed", runControl(t, "memory", "approve", "ask1").Data(t)["state"])
	runControl(t, "memory", "approve", "ask1", "Another text.", "--level", "user", "--reason", "Shorter.").Data(t)
	assert.Equal(t, "denied", runControl(t, "memory", "deny", "ask1", "--reason", "No.").Data(t)["state"])
	decisions := called[*leapmuxv1.DecideMemoryRequestRequest](machine, leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure)
	require.Len(t, decisions, 3)
	assert.Nil(t, decisions[0].Text, "the proposed text")
	assert.Nil(t, decisions[0].GetLevel())
	assert.Equal(t, "ask1edit0000-change", decisions[0].GetExpectedChangeId())
	assert.Equal(t, "Another text.", decisions[1].GetText())
	assert.NotNil(t, decisions[1].GetLevel().GetUser())
	assert.Equal(t, "Shorter.", decisions[1].GetNote())
	assert.False(t, decisions[2].GetAllow())
	assert.Equal(t, "No.", decisions[2].GetNote())

	before := time.Now()
	data := runControl(t, "memory", "snooze", "ask1").Data(t)
	assert.NotEmpty(t, data["snoozed_until"])
	assert.NotContains(t, runControl(t, "memory", "snooze", "ask1", "--off").Data(t), "snoozed_until")
	snoozes := called[*leapmuxv1.SnoozeMemoryRequestRequest](machine, leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure)
	assert.WithinDuration(t, before.Add(30*time.Minute), snoozes[0].GetUntil().AsTime(), time.Minute)
	assert.Nil(t, snoozes[1].GetUntil())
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
	workers := append(onlineWorkers("worker-A", "worker-B", "worker-C"), workerRows("worker-D", "worker-E", "worker-F", "worker-G")...)
	startMemory(t, map[string]*fakeMemory{"worker-A": machine, "worker-B": newFakeMemory(), "worker-C": newFakeMemory()}, workers...)

	data := runControl(t, "memory", "status").Data(t)
	assert.Equal(t, true, data["enabled"])
	assert.Equal(t, "smart", data["mode"])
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
	machine.state = &leapmuxv1.MemoryState{Mode: leapmuxv1.MemoryMode_MEMORY_MODE_SMART, AgentsAtNextStart: 1}
	other.state = &leapmuxv1.MemoryState{Mode: leapmuxv1.MemoryMode_MEMORY_MODE_SMART, AgentsAtNextStart: 1}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine, "worker-B": other}, onlineWorkers("worker-A", "worker-B")...)

	data := runControl(t, "memory", "enable").Data(t)
	assert.Equal(t, true, data["enabled"])
	assert.EqualValues(t, 2, data["agents_at_next_start"])
	assert.Equal(t, "The shared memory is on.\n"+contracts.MemorySwitchText+"\nThe own memories of 2 running agents change at their next start.\n", runControlText(t, "memory", "enable").Stdout)
	help := runControlText(t, "memory", "enable", "--help").Stdout
	assert.Contains(t, strings.Join(strings.Fields(help), " "), contracts.MemorySwitchText)
	assert.Equal(t, "The shared memory is off.\nThe own memories of 2 running agents change at their next start.\n", runControlText(t, "memory", "disable").Stdout)

	assert.Equal(t, "bypass", runControl(t, "memory", "mode", "bypass").Data(t)["mode"])
	settings := called[*leapmuxv1.SetMemorySettingsRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure)
	assert.Nil(t, settings[len(settings)-1].Enabled, "the mode changes alone")
	runControl(t, "memory", "mode", "careful").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, runControlText(t, "memory", "mode", "--help").Stdout, "This does not change what an agent may run. For that, use leapmux agent set --permissions.")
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
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	runControl(t, "memory", "export", "--output", "").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "export", "--output", filepath.Join(t.TempDir(), "absent", "memory.md")).requireFailure(t, cli.CodeInternal)
}

func TestMemory_AnAgentReadsAndSavesButDoesNotDecide(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.byAgent = true
	machine.requests = []*leapmuxv1.MemoryRequestView{waitingRequest("ask1edit0000", &leapmuxv1.MemoryEntryChange{EntryId: entryPort, Change: &leapmuxv1.MemoryEntryChange_Delete{}})}
	startMemoryTab(t, machine)
	file := filepath.Join(t.TempDir(), "memory.md")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	for _, args := range [][]string{
		{"approve", "ask1"}, {"deny", "ask1"}, {"snooze", "ask1"}, {"instructions", "edit", "user", "x"}, {"link", "github.com/a/x", "github.com/b/x"},
		{"unlink", "github.com/a/x"}, {"mode", "bypass"}, {"enable"}, {"disable"}, {"import"}, {"import", "codex"}, {"import", file, "--all"},
	} {
		f := runControl(t, append([]string{"memory"}, args...)...).requireFailure(t, cli.CodePermissionDenied)
		assert.Equal(t, "An agent cannot do this, because only the user decides about the shared memory.", f.Message, "%v", args)
	}
	for _, args := range [][]string{
		{"list"}, {"get", "8f2k"}, {"requests"}, {"requests", "ask1"}, {"instructions", "get", "user"}, {"status"}, {"export"},
		{"create", "x", "--title", "x"}, {"edit", "8f2k", "--append", "x"}, {"move", "8f2k", "--to", "user"}, {"delete", "8f2k"}, {"undo", "8f2k"},
	} {
		runControl(t, append([]string{"memory"}, args...)...).Data(t)
	}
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
	assert.Equal(t, "smart", runControl(t, "memory", "status").Data(t)["mode"], "an old copy knows the setting")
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
	machine.requests = []*leapmuxv1.MemoryRequestView{waitingRequest("ask1edit0000", &leapmuxv1.MemoryEntryChange{EntryId: entryPort, Change: &leapmuxv1.MemoryEntryChange_Delete{}})}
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
		{[]string{"move", "8f2k", "--to", "rep"}, []string{"repository\n", "repository:\n"}, "user"},
		{[]string{"instructions", "get", "u"}, []string{"user\n"}, "role"},
		{[]string{"mode", "s"}, []string{"smart\n"}, "bypass"},
	} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete", "memory"}, tc.args...)...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		for _, want := range tc.has {
			assert.Contains(t, out.Stdout, want, "%v", tc.args)
		}
		assert.NotContains(t, out.Stdout, tc.without, "%v", tc.args)
	}
}
