package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

const (
	importNew        = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_NEW
	importSaved      = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED
	importSecret     = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SECRET
	importIncomplete = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_INCOMPLETE
)

func importTestItem(id string, state leapmuxv1.MemoryImportState, level *leapmuxv1.MemoryLevel) *leapmuxv1.ImportableMemory {
	return &leapmuxv1.ImportableMemory{
		ItemId: id, Title: "Title of " + id, Text: "text", Parts: 1, State: state, SuggestedLevel: level, RepositoryKey: level.GetRepositoryKey(), ItemSha256: []byte(id),
	}
}

func importRequests(f *fakeMemory) []*leapmuxv1.ImportMemoriesRequest {
	return called[*leapmuxv1.ImportMemoriesRequest](f, leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure)
}

func importOrigins(f *fakeMemory) []*leapmuxv1.MemoryImportOrigin {
	var origins []*leapmuxv1.MemoryImportOrigin
	for _, list := range called[*leapmuxv1.ListImportableMemoriesRequest](f, leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure) {
		origins = append(origins, list.GetOrigin())
	}
	return origins
}

func TestMemoryImport_ListsThePrograms(t *testing.T) {
	machine := newFakeMemory()
	machine.programs = []*leapmuxv1.MemoryProgram{
		{Program: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Notes: 125},
		{Program: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, Problem: "Grok Build stores its notes in a newer form."},
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	rows := rowsOf(t, runControl(t, "memory", "import").Data(t), "programs")
	assert.Equal(t, map[string]any{"program": "codex", "notes": float64(125)}, rows[0])
	assert.Equal(t, "Grok Build stores its notes in a newer form.", rows[1]["problem"])
	for _, flag := range []string{"--all", "--dry-run", "--select=x", "--level=user", "--repository=."} {
		runControl(t, "memory", "import", flag).requireFailure(t, cli.CodeUsage)
	}
	machine.set(func() { machine.programs = nil })
	assert.Contains(t, runControl(t, "memory", "import").Stderr, "No agent program keeps notes on mac-mini.")
}

func TestMemoryImport_AFileOrAProgram(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("codex", []byte("a file with the name of a program"), 0o600))
	runControl(t, "memory", "import", "codex").Data(t)
	runControl(t, "memory", "import", "./codex").Data(t)
	runControlIn(t, "from stdin", "memory", "import", "-", "--json").Data(t)
	origins := importOrigins(machine)
	require.Len(t, origins, 3)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, origins[0].GetProgram())
	assert.Equal(t, "a file with the name of a program", string(origins[1].GetExportFile()))
	assert.Equal(t, "from stdin", string(origins[2].GetExportFile()))

	count := machine.countCalls()
	runControl(t, "memory", "import", "absent.md").requireFailure(t, cli.CodeUsage)
	f := runControl(t, "memory", "import", "copilot").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "GitHub Copilot")
	f = runControl(t, "memory", "import", "codex", "--all").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "--all applies only to a file")
	runControl(t, "memory", "import", "./codex", "--all", "--select", "1").requireFailure(t, cli.CodeUsage)
	runControl(t, "memory", "import", "./codex", "--repository", ".").requireFailure(t, cli.CodeUsage)
	large, err := os.Create("large.md")
	require.NoError(t, err)
	require.NoError(t, large.Truncate(9<<20))
	require.NoError(t, large.Close())
	runControl(t, "memory", "import", "large.md").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, count, machine.countCalls(), "each one fails before it reaches a machine")
}

func TestMemoryImport_SelectsNotes(t *testing.T) {
	machine := newFakeMemory()
	repository := repositoryKeyLevel("github.com/acme/app")
	machine.items = []*leapmuxv1.ImportableMemory{
		importTestItem("app/port.md", importNew, repository), importTestItem("app/a=b.md", importNew, nil), importTestItem("other/port.md", importNew, nil),
		importTestItem("app/token.md", importSecret, repository),
	}
	machine.items[3].SecretName = "GitHub token"
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	out := runControl(t, "memory", "import", "claude")
	rows := rowsOf(t, out.Data(t), "items")
	require.Len(t, rows, 4)
	assert.Equal(t, "repository:github.com/acme/app", rows[0]["level"])
	assert.NotContains(t, rows[1], "level")
	assert.Equal(t, "GitHub token", rows[3]["secret"])
	assert.Contains(t, out.Stderr, "Nothing is saved yet.")
	assert.Empty(t, importRequests(machine))

	data := runControl(t, "memory", "import", "claude", "--select", "app/port.md", "--select", "a=b.md=user", "--select", "app/port.md").Data(t)
	assert.Len(t, data["entries"], 2)
	selections := importRequests(machine)[0].GetSelections()
	require.Len(t, selections, 2, "an item counts once")
	assert.Equal(t, "app/port.md", selections[0].GetItemId())
	assert.Equal(t, "github.com/acme/app", selections[0].GetLevel().GetRepositoryKey(), "the suggested level")
	assert.Equal(t, []byte("app/port.md"), selections[0].GetItemSha256())
	assert.Equal(t, "app/a=b.md", selections[1].GetItemId())
	assert.NotNil(t, selections[1].GetLevel().GetUser())

	runControl(t, "memory", "import", "claude", "--select", "other/port.md", "--level", "user").Data(t)
	assert.NotNil(t, importRequests(machine)[1].GetSelections()[0].GetLevel().GetUser())
	dry := rowsOf(t, runControl(t, "memory", "import", "claude", "--select", "app/port.md=user", "--dry-run").Data(t), "items")
	assert.Equal(t, "user", dry[0]["level"])
	assert.Len(t, importRequests(machine), 2, "--dry-run saves nothing")
	assert.Equal(t, "Saved 1 entry.\n", runControlText(t, "memory", "import", "claude", "--select", "app/port.md").Stdout)

	f := runControl(t, "memory", "import", "claude", "--select", "port.md").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Contains(t, f.Message, "matches 2 items")
	runControl(t, "memory", "import", "claude", "--select", "nope").requireFailure(t, cli.CodeNotFound)
	f = runControl(t, "memory", "import", "claude", "--select", "other/port.md").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Hints[0], "--select other/port.md=<level>")
	f = runControl(t, "memory", "import", "claude", "--select", "app/token.md").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "contains a GitHub token")
	runControl(t, "memory", "import", "claude", "--select", "app/port.md=").requireFailure(t, cli.CodeUsage)
}

func TestMemoryImport_TheNotesOfARepository(t *testing.T) {
	dir := t.TempDir()
	machine := newFakeMemory()
	inside, sibling, other, loose := importTestItem("1111", importNew, repositoryKeyLevel("github.com/acme/app")), importTestItem("2222", importNew, repositoryKeyLevel("github.com/acme/app")),
		importTestItem("3333", importNew, repositoryKeyLevel("github.com/acme/web")), importTestItem("4444", importNew, nil)
	inside.Folder, sibling.Folder, other.Folder, loose.Folder = filepath.Join(dir, "backend"), "/worktrees/app", dir+"-web", dir
	machine.items = []*leapmuxv1.ImportableMemory{inside, sibling, other, loose, importTestItem("5555", importNew, userLevel())}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	var ids []any
	for _, row := range rowsOf(t, runControl(t, "memory", "import", "codex", "--repository", dir).Data(t), "items") {
		ids = append(ids, row["id"])
	}
	assert.Equal(t, []any{"1111", "2222", "4444"}, ids, "also the worktree of the same repository")
	runControl(t, "memory", "import", "codex", "--repository", dir, "--select", "3333").requireFailure(t, cli.CodeNotFound)
}

func TestMemoryImport_EverythingNewOfAFile(t *testing.T) {
	machine := newFakeMemory()
	role := importTestItem("3", importNew, nil)
	role.Other = &leapmuxv1.ImportableMemory_Role{Role: &leapmuxv1.MemoryRole{Name: "Reviewer"}}
	machine.items = []*leapmuxv1.ImportableMemory{
		importTestItem("1", importNew, userLevel()), importTestItem("2", importSaved, userLevel()), role, importTestItem("4", importNew, nil),
		importTestItem("5", importSecret, userLevel()), importTestItem("6", importIncomplete, userLevel()),
		importTestItem("7", leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_DELETED, userLevel()),
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	file := filepath.Join(t.TempDir(), "memory.md")
	require.NoError(t, os.WriteFile(file, []byte("# LeapMux memory"), 0o600))
	selected := func(i int) (ids []string) {
		for _, s := range importRequests(machine)[i].GetSelections() {
			ids = append(ids, s.GetItemId())
		}
		return ids
	}
	out := runControl(t, "memory", "import", file, "--all")
	out.Data(t)
	assert.Equal(t, []string{"1", "3", "6"}, selected(0))
	assert.Contains(t, out.Stderr, "1 item. Give one with --level.")
	assert.Contains(t, out.Stderr, "LeapMux cannot save it: 1 item.")
	assert.Contains(t, out.Stderr, "or because you deleted it: 1 item.")
	runControl(t, "memory", "import", file, "--all", "--level", "user").Data(t)
	assert.Equal(t, []string{"1", "3", "4", "6"}, selected(1))

	machine.set(func() {
		machine.changedItems = []*leapmuxv1.ImportableMemory{importTestItem("1", importNew, userLevel())}
	})
	text := runControlText(t, "memory", "import", file, "--all")
	assert.Equal(t, cli.ExitFailure, text.Code)
	assert.Contains(t, text.Stdout, "Not saved, because it changed meanwhile: 1")
	assert.Contains(t, text.Stderr, "1 item changed since the command read the source")

	machine.set(func() { machine.items = machine.items[1:2] })
	assert.Empty(t, runControl(t, "memory", "import", file, "--all").Data(t)["entries"], "a second import saves nothing twice")
	assert.Len(t, importRequests(machine), 3)
}
