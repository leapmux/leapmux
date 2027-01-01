package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

const (
	importNew         = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_NEW
	importSaved       = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED
	importChanged     = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_CHANGED
	importBothChanged = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_BOTH_CHANGED
	importSecret      = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SECRET
	importUnreadable  = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNREADABLE
	importIncomplete  = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_INCOMPLETE

	claudeCode = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	zcodeAgent = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE

	oneEntryFile = "<!-- leapmux-memory-export 1 -->\n\n## You\n\n### Commits\n<!-- {\"id\":\"imported\",\"entry\":{\"level\":{\"user\":{}},\"confirmed\":true}} -->\n```text\nThe user prefers small commits.\n```\n"
)

func exportOrigin(content string) *leapmuxv1.MemoryImportOrigin {
	return &leapmuxv1.MemoryImportOrigin{Origin: &leapmuxv1.MemoryImportOrigin_ExportFile{ExportFile: []byte(content)}}
}

func programOrigin(program leapmuxv1.AgentProvider) *leapmuxv1.MemoryImportOrigin {
	return &leapmuxv1.MemoryImportOrigin{Origin: &leapmuxv1.MemoryImportOrigin_Program{Program: program}}
}

func importRequest(changeID string, origin *leapmuxv1.MemoryImportOrigin, selections ...*leapmuxv1.MemoryImportSelection) *leapmuxv1.ImportMemoriesRequest {
	return &leapmuxv1.ImportMemoriesRequest{ChangeId: changeID, Origin: origin, Selections: selections}
}

// selectAll selects each item of a file as it stands.
func selectAll(content string) []*leapmuxv1.MemoryImportSelection {
	items, err := memory.ParseExport(content)
	if err != nil {
		panic(err)
	}
	selections := make([]*leapmuxv1.MemoryImportSelection, len(items))
	for i, item := range items {
		selections[i] = &leapmuxv1.MemoryImportSelection{ItemId: strconv.Itoa(i + 1), ItemSha256: item.Sum()}
	}
	return selections
}

// programNotes stand in for the notes on the disk.
type programNotes struct {
	mu      sync.Mutex
	notes   map[leapmuxv1.AgentProvider][]agent.Note
	errs    map[leapmuxv1.AgentProvider]error
	queries []agent.NoteQuery
}

func (p *programNotes) set(program leapmuxv1.AgentProvider, notes ...agent.Note) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.notes[program] = notes
}

func (p *programNotes) fail(program leapmuxv1.AgentProvider, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.errs[program] = err
}

type importFixture struct {
	*memoryFixture
	programs *programNotes
}

func newImportFixture(t *testing.T) *importFixture {
	t.Helper()
	programs := &programNotes{notes: map[leapmuxv1.AgentProvider][]agent.Note{}, errs: map[leapmuxv1.AgentProvider]error{}}
	regs := providers.Registrations()
	for i := range regs {
		if regs[i].OwnMemory.Notes == nil {
			continue
		}
		program := regs[i].Provider
		regs[i].OwnMemory.Notes = agent.NoteReaderFunc(func(_ context.Context, q agent.NoteQuery) ([]agent.Note, error) {
			programs.mu.Lock()
			defer programs.mu.Unlock()
			programs.queries = append(programs.queries, q)
			return programs.notes[program], programs.errs[program]
		})
	}
	registry, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	return &importFixture{memoryFixture: newMemoryFixture(t, withRegistry(registry)), programs: programs}
}

func (f *importFixture) items(origin *leapmuxv1.MemoryImportOrigin) []*leapmuxv1.ImportableMemory {
	f.t.Helper()
	resp := &leapmuxv1.ListImportableMemoriesResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure, &leapmuxv1.ListImportableMemoriesRequest{Origin: origin}, resp)
	return resp.GetItems()
}

func (f *importFixture) importAll(origin *leapmuxv1.MemoryImportOrigin, items ...*leapmuxv1.ImportableMemory) *leapmuxv1.ImportMemoriesResponse {
	f.t.Helper()
	resp := &leapmuxv1.ImportMemoriesResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, importRequest(f.nextChange(), origin, selectItems(items...)...), resp)
	return resp
}

func selectItems(items ...*leapmuxv1.ImportableMemory) []*leapmuxv1.MemoryImportSelection {
	selections := make([]*leapmuxv1.MemoryImportSelection, len(items))
	for i, item := range items {
		selections[i] = &leapmuxv1.MemoryImportSelection{ItemId: item.GetItemId(), Level: item.GetSuggestedLevel(), ItemSha256: item.GetItemSha256()}
	}
	return selections
}

func importStates(items []*leapmuxv1.ImportableMemory) []leapmuxv1.MemoryImportState {
	states := make([]leapmuxv1.MemoryImportState, len(items))
	for i, item := range items {
		states[i] = item.GetState()
	}
	return states
}

func TestMemoryImport_ThePrograms(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	list := func() map[leapmuxv1.AgentProvider]string {
		resp := &leapmuxv1.ListMemoryProgramsResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure, &leapmuxv1.ListMemoryProgramsRequest{}, resp)
		out := map[leapmuxv1.AgentProvider]string{}
		for _, p := range resp.GetPrograms() {
			out[p.GetProgram()] = fmt.Sprintf("%d %s", p.GetNotes(), p.GetProblem())
		}
		return out
	}
	assert.Empty(t, list(), "a machine without notes")
	f.programs.set(claudeCode, agent.Note{ID: "a"}, agent.Note{ID: "b", Problem: "damaged"})
	f.programs.fail(leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, agent.ErrUnknownNotes)
	f.programs.fail(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.ErrTooManyNotes)
	f.programs.fail(zcodeAgent, errors.New("permission denied"))
	assert.Equal(t, map[leapmuxv1.AgentProvider]string{
		claudeCode: "2 ",
		leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD: "0 Grok Build stores its notes in a newer form. LeapMux does not know it yet, so it imports nothing.",
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX:      "0 Codex has more notes than LeapMux can show, so it imports nothing.",
		zcodeAgent: "0 LeapMux cannot read the notes of ZCode.",
	}, list(), "a program with a problem does not stop the others")
	assert.Len(t, f.items(programOrigin(claudeCode)), 2)
	refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure,
		&leapmuxv1.ListImportableMemoriesRequest{Origin: programOrigin(zcodeAgent)}, &leapmuxv1.ListImportableMemoriesResponse{})
	assert.Equal(t, testError{code: codeFailedPrecondition, message: "LeapMux cannot read the notes of ZCode."}, refusal)
}

func TestMemoryImport_TheRightForFiles(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	f.programs.set(claudeCode, agent.Note{ID: "a", Title: "A", Text: "Text."})
	caller := channel.Caller{UserID: userid.MustNew("user-1"), Scopes: mustScopes("memory:write")}
	refused := testError{code: codePermissionDenied, message: errImportNeedsFiles.Text}
	const (
		programs = leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure
		list     = leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure
		save     = leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure
	)
	assert.Equal(t, refused, f.callAs(t, caller, programs, &leapmuxv1.ListMemoryProgramsRequest{}, &leapmuxv1.ListMemoryProgramsResponse{}))
	assert.Equal(t, refused, f.callAs(t, caller, list, &leapmuxv1.ListImportableMemoriesRequest{Origin: programOrigin(claudeCode)}, &leapmuxv1.ListImportableMemoriesResponse{}))
	assert.Equal(t, refused, f.callAs(t, caller, save, importRequest("a", programOrigin(claudeCode), &leapmuxv1.MemoryImportSelection{ItemId: "a"}), &leapmuxv1.ImportMemoriesResponse{}))
	assert.Empty(t, f.programs.queries, "nobody read a file")
	// The caller has the file itself.
	assert.Zero(t, f.callAs(t, caller, list, &leapmuxv1.ListImportableMemoriesRequest{Origin: exportOrigin(oneEntryFile)}, &leapmuxv1.ListImportableMemoriesResponse{}))
	assert.Zero(t, f.callAs(t, caller, save, importRequest("b", exportOrigin(oneEntryFile), selectAll(oneEntryFile)...), &leapmuxv1.ImportMemoriesResponse{}))
	assert.Equal(t, "The user prefers small commits.", f.get("imported").GetEntry().GetText())
}

func TestMemoryImport_TheFoldersThatLeapMuxKnows(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	tree := filepath.Join(t.TempDir(), "tree")
	run(t, f.repo, "git", "commit", "--allow-empty", "-m", "x")
	run(t, f.repo, "git", "worktree", "add", tree)
	below := filepath.Join(tree, "deep", "er")
	require.NoError(t, os.MkdirAll(below, 0o755))
	plain := t.TempDir()
	f.agent("in-the-worktree", db.CreateAgentParams{WorkingDir: below})
	f.agent("in-no-repository", db.CreateAgentParams{WorkingDir: plain})
	f.agent("in-a-folder-that-is-gone", db.CreateAgentParams{WorkingDir: filepath.Join(plain, "gone")})
	f.programs.set(claudeCode)
	f.items(programOrigin(claudeCode))

	require.Len(t, f.programs.queries, 1)
	q := f.programs.queries[0]
	assert.Equal(t, f.svc.HomeDir, q.HomeDir)
	real := func(path string) string {
		resolved, err := filepath.EvalSymlinks(path)
		require.NoError(t, err)
		return resolved
	}
	assert.Subset(t, q.Folders, []string{f.repo, below, tree, plain, filepath.Join(plain, "gone")})
	require.Len(t, q.Checkouts, 1, "both checkouts belong to one repository")
	require.Len(t, q.Checkouts[0], 2)
	assert.Equal(t, real(f.repo), real(q.Checkouts[0][0]), "the main one comes first")
	assert.Equal(t, real(tree), real(q.Checkouts[0][1]))
	assert.Equal(t, testRepositoryKey, q.RepositoryKey(t.Context(), tree))
	assert.Empty(t, q.RepositoryKey(t.Context(), plain))
}

func TestMemoryImport_TheListOfAProgram(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	noRemote := initRepo(t)
	at := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	f.programs.set(claudeCode,
		agent.Note{ID: "repo", Title: "Port", Text: "It is 5433.", Folder: f.repo, ModifiedAt: at},
		agent.Note{ID: "user", Title: "Commits", Text: "Small ones.", Folder: f.repo, OfUser: true},
		agent.Note{ID: "nowhere", Title: "Rooms", Text: "Room 4."},
		agent.Note{ID: "gone", Title: "Old", Text: "Old.", Folder: filepath.Join(f.repo, "..", "gone")},
		agent.Note{ID: "no-remote", Title: "Local", Text: "Local.", Folder: noRemote},
		agent.Note{ID: "secret", Title: "Access", Text: "ghp_" + strings.Repeat("a", 36), Folder: f.repo},
		agent.Note{ID: "damaged", Title: "damaged.md", Problem: "the file is no text in UTF-8", Folder: f.repo},
	)
	items := f.items(programOrigin(claudeCode))
	require.Len(t, items, 7)
	sum := sha256.Sum256([]byte("It is 5433."))
	assert.True(t, proto.Equal(&leapmuxv1.ImportableMemory{
		ItemId: "repo", Title: "Port", Text: "It is 5433.", Parts: 1, Folder: f.repo, RepositoryKey: testRepositoryKey,
		SuggestedLevel: onRepository(testRepositoryKey), State: importNew, ModifiedAt: items[0].GetModifiedAt(), ItemSha256: sum[:],
	}, items[0]), "%v", items[0])
	assert.True(t, at.Equal(items[0].GetModifiedAt().AsTime()))
	assert.True(t, proto.Equal(onUser(), items[1].GetSuggestedLevel()))
	assert.Equal(t, testRepositoryKey, items[1].GetRepositoryKey(), "the list still shows where the note stood")
	assert.Nil(t, items[2].GetSuggestedLevel())
	assert.Nil(t, items[3].GetSuggestedLevel())
	assert.Equal(t, noRemote, items[4].GetSuggestedLevel().GetRepositoryPath(), "a repository without a remote gets its key with the first entry")
	assert.Equal(t, []leapmuxv1.MemoryImportState{importNew, importNew, importNew, importNew, importNew, importSecret, importUnreadable}, importStates(items))
	assert.Equal(t, "GitHub token", items[5].GetSecretName())
	assert.Empty(t, items[5].GetText(), "the secret stays where it is")

	resp := f.importAll(programOrigin(claudeCode), items[0], items[1], items[4])
	require.Len(t, resp.GetEntries(), 3)
	from := resp.GetEntries()[0].GetEntry().GetImportedFrom()
	assert.True(t, proto.Equal(&leapmuxv1.MemoryImportSource{Program: claudeCode, WorkerId: f.svc.WorkerID, ItemId: "repo", ItemSha256: sum[:], Part: 1, Parts: 1}, from), "%v", from)
	assert.False(t, resp.GetEntries()[0].GetEntry().GetConfirmed())
	assert.True(t, at.Equal(resp.GetEntries()[0].GetEntry().GetStatedAt().AsTime()), "the day when the program wrote the note")
	assert.WithinDuration(t, time.Now(), resp.GetEntries()[1].GetEntry().GetStatedAt().AsTime(), time.Hour, "nobody knows the day of this note")
	assert.True(t, repoidentity.IsLocal(resp.GetEntries()[2].GetEntry().GetLevel().GetRepositoryKey()), "%v", resp.GetEntries()[2])
	items = f.items(programOrigin(claudeCode))
	assert.Equal(t, []leapmuxv1.MemoryImportState{importSaved, importSaved, importNew, importNew, importSaved, importSecret, importUnreadable}, importStates(items))
	assert.NotEmpty(t, items[4].GetRepositoryKey())
}

// The program writes while the dialog is open.
func TestMemoryImport_ANoteThatChangedMeanwhile(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	f.programs.set(claudeCode,
		agent.Note{ID: "a", Title: "A", Text: "Old.", OfUser: true}, agent.Note{ID: "b", Title: "B", Text: "Same.", OfUser: true}, agent.Note{ID: "c", Title: "C", Text: "Gone.", OfUser: true})
	items := f.items(programOrigin(claudeCode))
	f.programs.set(claudeCode, agent.Note{ID: "a", Title: "A", Text: "New.", OfUser: true}, agent.Note{ID: "b", Title: "B", Text: "Same.", OfUser: true})
	resp := f.importAll(programOrigin(claudeCode), items...)
	require.Len(t, resp.GetEntries(), 1)
	assert.Equal(t, "Same.", resp.GetEntries()[0].GetEntry().GetText())
	require.Len(t, resp.GetChanged(), 2)
	assert.Equal(t, "New.", resp.GetChanged()[0].GetText(), "the app shows the new text")
	assert.Equal(t, importNew, resp.GetChanged()[0].GetState())
	assert.Equal(t, "c", resp.GetChanged()[1].GetItemId())
	assert.Equal(t, importUnreadable, resp.GetChanged()[1].GetState())
	assert.Len(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetEntries(), 1)

	f.importAll(programOrigin(claudeCode), resp.GetChanged()[0])
	f.programs.set(claudeCode, agent.Note{ID: "a", Title: "A", Text: "Newer.", OfUser: true})
	items = f.items(programOrigin(claudeCode))
	assert.Equal(t, []leapmuxv1.MemoryImportState{importChanged}, importStates(items))
	entryID := items[0].GetEntryIds()[0]
	f.apply(direct(), setText(entryID, f.get(entryID).GetChangeId(), "Mine."))
	items = f.items(programOrigin(claudeCode))
	assert.Equal(t, importBothChanged, items[0].GetState())
	assert.Equal(t, "Mine.", items[0].GetSavedText())
}

func TestMemoryImport_AnImportThatStops(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	const most = contracts.MemoryLimitsObjectsPerChange
	var parts []string
	for i := range most + 50 {
		parts = append(parts, strings.TrimSpace(strings.Repeat(fmt.Sprintf("word%d ", i), 400)))
	}
	f.programs.set(claudeCode, agent.Note{ID: "long", Title: "Long", Text: strings.Join(parts, "\n\n"), OfUser: true})
	origin := programOrigin(claudeCode)
	items := f.items(origin)
	require.EqualValues(t, len(parts), items[0].GetParts())
	commits := 0
	f.calls.SetBefore(func(name string, _ proto.Message) error {
		if name == accountstoretest.Commit {
			if commits++; commits > 1 {
				f.offline.Store(true)
				return errors.New("the Hub is gone")
			}
		}
		return nil
	})
	request := importRequest("import", origin, selectItems(items...)...)
	refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, request, &leapmuxv1.ImportMemoriesResponse{})
	require.NotZero(t, refusal)
	f.calls.SetBefore(nil)
	f.offline.Store(false)
	f.svc.AccountStore.Refresh(t.Context())

	items = f.items(origin)
	if items[0].GetState() != importSaved { // The second change can also wait for the Hub.
		assert.Equal(t, importIncomplete, items[0].GetState())
		assert.Len(t, items[0].GetEntryIds(), most)
	}
	// The same call again makes the rest.
	resp := &leapmuxv1.ImportMemoriesResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, request, resp)
	assert.Equal(t, []leapmuxv1.MemoryImportState{importSaved}, importStates(f.items(origin)))
	entries := f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetEntries()
	assert.Len(t, entries, len(parts), "each part stands once")
}

func TestMemoryImport_AFile(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	items := f.items(exportOrigin(oneEntryFile))
	require.Len(t, items, 1)
	assert.True(t, proto.Equal(&leapmuxv1.ImportableMemory{
		ItemId: "1", Title: "Commits", Text: "The user prefers small commits.", Parts: 1, SuggestedLevel: onUser(), State: importNew, Confirmed: true, ItemSha256: items[0].GetItemSha256(),
	}, items[0]), "%v", items[0])

	refuse := func(content []byte, text string) {
		t.Helper()
		origin := &leapmuxv1.MemoryImportOrigin{Origin: &leapmuxv1.MemoryImportOrigin_ExportFile{ExportFile: content}}
		refused := testError{code: codeInvalidArgument, message: text}
		assert.Equal(t, refused, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure, &leapmuxv1.ListImportableMemoriesRequest{Origin: origin}, &leapmuxv1.ListImportableMemoriesResponse{}))
		assert.Equal(t, refused, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, importRequest("x", origin, &leapmuxv1.MemoryImportSelection{ItemId: "1"}), &leapmuxv1.ImportMemoriesResponse{}))
	}
	refuse([]byte("# A README"), memory.ErrNoExport.Error())
	refuse([]byte(strings.Replace(oneEntryFile, "export 1", "export 2", 1)), memory.ErrNoExport.Error())
	refuse(append([]byte(oneEntryFile), 0xff), memory.ErrNoExport.Error())
	refuse(append([]byte(oneEntryFile), make([]byte, contracts.MemoryLimitsImportFileMaxBytes)...), "The file is longer than 8 MiB.")
	full := oneEntryFile + strings.Repeat("\n", contracts.MemoryLimitsImportFileMaxBytes-len(oneEntryFile))
	assert.Len(t, f.items(exportOrigin(full)), 1, "exactly 8 MiB")
}

// A file is the backup of an account, and another machine is offline while the user reads it back.
func TestMemoryImport_AFileOfManyObjects(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	other := f.otherMachine(t, "worker-2")
	other.Refresh(t.Context())
	var file strings.Builder
	file.WriteString("<!-- leapmux-memory-export 1 -->\n\n## You\n\n### Instructions\n<!-- {\"instructions\":{\"level\":{\"user\":{}}}} -->\n```text\nAnswer in English.\n```\n")
	for i := range 150 {
		fmt.Fprintf(&file, "\n### Entry %d\n<!-- {\"id\":\"e%d\",\"entry\":{\"level\":{\"roleId\":\"role\"}}} -->\n```text\nText %d.\n```\n", i, i, i)
	}
	file.WriteString("\n## Roles\n\n### Reviewer\n<!-- {\"id\":\"role\",\"role\":{}} -->\n```text\nRead every line.\n```\n\n## Linked repositories\n\n### a, b\n<!-- {\"repositoryGroup\":{\"repositoryKeys\":[\"a.example/x\",\"b.example/x\"]}} -->\n")
	origin := exportOrigin(file.String())
	items := f.items(origin)
	require.Len(t, items, 153)
	resp := f.importAll(origin, items...)
	assert.Len(t, resp.GetEntries(), 150)
	assert.EqualValues(t, 3, resp.GetOthers())
	for _, state := range importStates(f.items(origin)) {
		require.Equal(t, importSaved, state)
	}
	again := f.importAll(origin, items...)
	assert.Empty(t, again.GetEntries())
	assert.Zero(t, again.GetOthers())

	other.Refresh(t.Context())
	view, err := other.View(t.Context())
	require.NoError(t, err)
	assert.Len(t, view.Objects("memory/"), 153, "the other machine gets everything when it is back")
}

// Somebody can add an item to the file by hand. A repeated call finds what the first one wrote.
func TestMemoryImport_AnItemWithoutAnID(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	const byHand = "<!-- leapmux-memory-export 1 -->\n\n## You\n\n### Port\n```text\nIt is 5433.\n```\n\n### Commits\n```text\nSmall ones.\n```\n\n## Roles\n\n### Reviewer\n<!-- {\"role\":{}} -->\n```text\nRead every line.\n```\n"
	origin := exportOrigin(byHand)
	selections := selectItems(f.items(origin)...)
	require.Len(t, selections, 3)
	selections[0].Level = onRepository(testRepositoryKey)
	selections[1].Text = new("One change for each commit.")
	selections[2].Title = new("Auditor")
	request := importRequest("by-hand", origin, selections...)
	for _, call := range []string{"the first call", "a repeated call"} {
		resp := &leapmuxv1.ImportMemoriesResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, request, resp)
		assert.Len(t, resp.GetEntries(), 2, call)
		assert.EqualValues(t, 1, resp.GetOthers(), call)
		var texts []string
		for _, entry := range f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetEntries() {
			texts = append(texts, entry.GetEntry().GetText())
			assert.Equal(t, entry.GetEntry().GetText() == "It is 5433.", entry.GetEntry().GetLevel().GetRepositoryKey() == testRepositoryKey, call)
		}
		assert.ElementsMatch(t, []string{"It is 5433.", "One change for each commit."}, texts, call)
		roles := &leapmuxv1.ListMemoryRolesResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, roles)
		require.Len(t, roles.GetRoles(), 1, call)
		assert.Equal(t, "Auditor", roles.GetRoles()[0].GetRole().GetName(), call)
	}
}

func TestMemoryImport_WhatACallNeeds(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	f.programs.set(claudeCode, agent.Note{ID: "damaged", Title: "damaged.md", Problem: "x"}, agent.Note{ID: "ok", Title: "Ok", Text: "Ok."})
	origin := programOrigin(claudeCode)
	ok := selectItems(f.items(origin)[1])[0]
	for name, tc := range map[string]struct {
		req  *leapmuxv1.ImportMemoriesRequest
		text string
	}{
		"no selection":          {importRequest("c1", origin), errNoImportItem.Text},
		"one item twice":        {importRequest("c2", origin, ok, ok), errNoImportItem.Text},
		"a damaged item":        {importRequest("c3", origin, &leapmuxv1.MemoryImportSelection{ItemId: "damaged", Level: onUser()}), errUnreadableItem.Text},
		"no level":              {importRequest("c4", origin, ok), "“Ok”: Choose a level."},
		"no origin":             {importRequest("c5", nil, ok), errNoImportOrigin.Text},
		"a program without one": {importRequest("c6", programOrigin(leapmuxv1.AgentProvider_AGENT_PROVIDER_PI), ok), errNoImportOrigin.Text},
		"a bad change ID":       {importRequest("a.b", origin, ok), errMemoryChangeID.Text},
	} {
		got := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, tc.req, &leapmuxv1.ImportMemoriesResponse{})
		assert.Equal(t, testError{code: codeInvalidArgument, message: tc.text}, got, name)
	}
	assert.Empty(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetEntries())
}

// An exported entry that the user deleted long ago has no content any more, and its ID is still known.
func TestMemoryImport_AnEntryThatTheStoreForgot(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	f.importAll(exportOrigin(oneEntryFile), f.items(exportOrigin(oneEntryFile))...)
	f.apply(direct(), deleteEntry("imported"))
	f.hub.Now = f.hub.Now.Add((contracts.MemoryLimitsRecoverDays + 1) * 24 * time.Hour)
	f.apply(direct(), addEntry("another", onUser(), "x")) // The store looks at the time of the Hub.
	f.restartStore(t)
	f.svc.AccountStore.Refresh(t.Context())
	items := f.items(exportOrigin(oneEntryFile))
	assert.Equal(t, []leapmuxv1.MemoryImportState{importNew}, importStates(items))
	f.importAll(exportOrigin(oneEntryFile), items...)
	assert.Equal(t, "The user prefers small commits.", f.get("imported").GetEntry().GetText())
	assert.False(t, f.get("imported").GetDeleted())
}
