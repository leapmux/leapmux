package service

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/repopaths"
)

// The import brings texts into the shared memory: the notes that an agent wrote with the own memory
// of its program, and a file of ExportMemory. The packages of the providers read the notes, and the
// package memory has the rules. This file makes one list out of both.

var (
	errImportNeedsFiles = &memory.Refusal{Code: codes.PermissionDenied, Text: "The notes of a program are files on this machine, so the import needs the file:read permission."}
	errNoImportOrigin   = &memory.Refusal{Code: codes.InvalidArgument, Text: "Give a program that keeps notes, or a file of leapmux memory export."}
	errImportFileSize   = &memory.Refusal{Code: codes.InvalidArgument, Text: "The file is longer than " + strconv.Itoa(contracts.MemoryLimitsImportFileMaxBytes>>20) + " MiB."}
	errNoImportItem     = &memory.Refusal{Code: codes.InvalidArgument, Text: "Select at least one item, and each one once."}
	errUnreadableItem   = &memory.Refusal{Code: codes.InvalidArgument, Text: "LeapMux cannot read one of the items."}
)

// ---------------------------------------------------------------------------
// The notes of the programs
// ---------------------------------------------------------------------------

// importQuery is where the readers look. It finds the folders once for several programs.
func (svc *Service) importQuery(ctx context.Context) agent.NoteQuery {
	q := agent.NoteQuery{
		HomeDir: svc.HomeDir,
		RepositoryKey: func(ctx context.Context, folder string) string {
			key, err := repoidentity.MainKey(ctx, gitutil.RepositorySource, folder)
			if err != nil {
				slog.Debug("cannot find the repository of a folder", "error", err)
			}
			return key
		},
	}
	stored, err := svc.Queries.ListKnownFolders(ctx)
	if err != nil {
		slog.Error("cannot read the known folders; the import suggests no repository", "error", err)
		return q
	}
	add := func(folder string) {
		if !slices.Contains(q.Folders, folder) {
			q.Folders = append(q.Folders, folder)
		}
	}
	// One folder can have two spellings, such as /tmp and /private/tmp on macOS.
	seen := map[string]bool{}
	byRepository := map[string]int{}
	addCheckout := func(repository int, root string) {
		add(root)
		if name := pathutil.Canonicalize(root); !seen[name] {
			seen[name] = true
			q.Checkouts[repository] = append(q.Checkouts[repository], root)
		}
	}
	for _, folder := range stored {
		add(filepath.Clean(folder))
		root, ok := repopaths.GitToplevel(folder)
		if !ok {
			continue // It can be gone.
		}
		exclude, ok := repopaths.GitInfoExcludePath(root)
		if !ok {
			add(root)
			continue
		}
		gitDir := filepath.Dir(filepath.Dir(exclude))
		repository, known := byRepository[pathutil.Canonicalize(gitDir)]
		if !known {
			repository = len(q.Checkouts)
			byRepository[pathutil.Canonicalize(gitDir)] = repository
			q.Checkouts = append(q.Checkouts, nil)
			if filepath.Base(gitDir) == ".git" { // Otherwise the repository is bare, and has no main checkout.
				addCheckout(repository, filepath.Dir(gitDir))
			}
		}
		addCheckout(repository, root)
	}
	return q
}

// readNotes returns the notes of a program. problem says why the import takes nothing from it.
func (svc *Service) readNotes(ctx context.Context, program leapmuxv1.AgentProvider, q agent.NoteQuery) (notes []agent.Note, problem string, err error) {
	registration, _ := svc.Agents.Registry().Registration(program)
	if registration.OwnMemory.Notes == nil {
		return nil, "", errNoImportOrigin
	}
	name := agentlabels.DisplayName(program)
	notes, err = registration.OwnMemory.Notes.ReadNotes(ctx, q)
	switch {
	case err == nil:
		return notes, "", nil
	case errors.Is(err, agent.ErrUnknownNotes):
		return nil, name + " stores its notes in a newer form. LeapMux does not know it yet, so it imports nothing.", nil
	case errors.Is(err, agent.ErrTooManyNotes):
		return nil, name + " has more notes than LeapMux can show, so it imports nothing.", nil
	case ctx.Err() != nil:
		return nil, "", ctx.Err()
	default:
		slog.Warn("cannot read the notes of a program", "program", program, "error", err)
		return nil, "LeapMux cannot read the notes of " + name + ".", nil
	}
}

func (svc *Service) handleListMemoryPrograms(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListMemoryProgramsRequest, sender channel.ResponseWriter) {
	if !caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
		sendMemoryError(sender, "", errImportNeedsFiles)
		return
	}
	q := svc.importQuery(ctx)
	programs := make([]*leapmuxv1.MemoryProgram, len(contracts.MemoryImportPrograms))
	var wg sync.WaitGroup
	for i, program := range contracts.MemoryImportPrograms {
		wg.Go(func() {
			notes, problem, err := svc.readNotes(ctx, program, q)
			if err == nil && (len(notes) > 0 || problem != "") {
				programs[i] = &leapmuxv1.MemoryProgram{Program: program, Notes: uint32(len(notes)), Problem: problem}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		sendMemoryError(sender, "read the notes of the programs", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListMemoryProgramsResponse{
		Programs: slices.DeleteFunc(programs, func(p *leapmuxv1.MemoryProgram) bool { return p == nil }),
	})
}

// ---------------------------------------------------------------------------
// The list
// ---------------------------------------------------------------------------

// importSource is what an import reads.
type importSource struct {
	// The notes of one program, by the ID of the item.
	program leapmuxv1.AgentProvider
	notes   []agent.Note
	// The items of a file. The ID of an item is its number.
	file []memory.ExportItem
}

func (svc *Service) readImportSource(ctx context.Context, caller channel.Caller, origin *leapmuxv1.MemoryImportOrigin) (importSource, error) {
	switch o := origin.GetOrigin().(type) {
	case *leapmuxv1.MemoryImportOrigin_Program:
		if !caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
			return importSource{}, errImportNeedsFiles
		}
		notes, problem, err := svc.readNotes(ctx, o.Program, svc.importQuery(ctx))
		if problem != "" {
			err = &memory.Refusal{Code: codes.FailedPrecondition, Text: problem}
		}
		return importSource{program: o.Program, notes: notes}, err
	case *leapmuxv1.MemoryImportOrigin_ExportFile:
		if len(o.ExportFile) > contracts.MemoryLimitsImportFileMaxBytes {
			return importSource{}, errImportFileSize
		}
		items, err := memory.ParseExport(string(o.ExportFile))
		if err != nil || !utf8.Valid(o.ExportFile) {
			return importSource{}, &memory.Refusal{Code: codes.InvalidArgument, Text: memory.ErrNoExport.Error()}
		}
		return importSource{file: items}, nil
	default:
		return importSource{}, errNoImportOrigin
	}
}

// importList compares the items of one source with the memory.
type importList struct {
	svc *Service
	importSource
	index *memory.Imports
	from  *memory.FileImport
	// levels has the suggested level of each folder, because many notes share one.
	levels map[string]*leapmuxv1.MemoryLevel
}

func (svc *Service) newImportList(m memoryView, source importSource) *importList {
	return &importList{
		svc: svc, importSource: source, index: m.Imports(), from: m.FileImport(source.file), levels: map[string]*leapmuxv1.MemoryLevel{},
	}
}

func (l *importList) len() int { return len(l.notes) + len(l.file) }

func (l *importList) item(ctx context.Context, i int) (*leapmuxv1.ImportableMemory, error) {
	if l.file != nil {
		return l.fileItem(i), nil
	}
	return l.noteItem(ctx, l.notes[i])
}

func (l *importList) find(itemID string) int {
	if l.file != nil {
		if n, err := strconv.Atoi(itemID); err == nil && n >= 1 && n <= len(l.file) && strconv.Itoa(n) == itemID {
			return n - 1
		}
		return -1
	}
	return slices.IndexFunc(l.notes, func(n agent.Note) bool { return n.ID == itemID })
}

func (l *importList) note(n agent.Note) memory.Note {
	return memory.Note{Program: l.program, WorkerID: l.svc.WorkerID, ItemID: n.ID, Title: n.Title, Text: n.Text, ModifiedAt: n.ModifiedAt}
}

func (l *importList) noteItem(ctx context.Context, n agent.Note) (*leapmuxv1.ImportableMemory, error) {
	item := &leapmuxv1.ImportableMemory{ItemId: n.ID, Title: n.Title, Text: n.Text, Parts: 1, Folder: n.Folder}
	if !n.ModifiedAt.IsZero() {
		item.ModifiedAt = timestamppb.New(n.ModifiedAt)
	}
	if folderLevel := l.levelOf(ctx, n.Folder); folderLevel != nil {
		item.SuggestedLevel, item.RepositoryKey = folderLevel, folderLevel.GetRepositoryKey()
	}
	if n.OfUser {
		item.SuggestedLevel = memory.Level{Kind: memory.LevelUser}.Proto()
	}
	if n.Problem != "" {
		slog.Debug("cannot read a note of a program", "program", l.program, "problem", n.Problem)
		item.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNREADABLE
		return item, nil
	}
	note := l.note(n)
	state, err := l.index.NoteState(note)
	if err != nil {
		return nil, err
	}
	item.ItemSha256 = note.Sum()
	showImportState(item, state)
	return item, nil
}

func showImportState(item *leapmuxv1.ImportableMemory, state memory.ImportState) {
	item.State, item.Parts, item.EntryIds = state.State, uint32(state.Parts), state.EntryIDs
	item.SavedText, item.SecretName = state.SavedText, state.SecretName
	if state.SecretName != "" {
		item.Text = "" // Nobody can import it, so it stays where it is.
	}
}

// levelOf returns the level of the repository that holds a folder. A repository without a key gets
// one when the first entry comes, so its path stands for it.
func (l *importList) levelOf(ctx context.Context, folder string) *leapmuxv1.MemoryLevel {
	if folder == "" {
		return nil
	}
	if level, ok := l.levels[folder]; ok {
		return level
	}
	var level *leapmuxv1.MemoryLevel
	key, err := repoidentity.MainKey(ctx, gitutil.RepositorySource, folder)
	switch {
	case err == nil && key != "":
		level = memory.Level{Kind: memory.LevelRepository, ID: key}.Proto()
	case err == nil:
		if _, inRepository := repopaths.GitToplevel(folder); inRepository {
			if info, err := os.Stat(folder); err == nil && info.IsDir() {
				level = &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryPath{RepositoryPath: folder}}
			}
		}
	default:
		slog.Debug("cannot find the repository of a note", "error", err)
	}
	l.levels[folder] = level
	return level
}

func (l *importList) fileItem(i int) *leapmuxv1.ImportableMemory {
	item := l.file[i]
	out := &leapmuxv1.ImportableMemory{ItemId: strconv.Itoa(i + 1), Title: item.Heading, Parts: 1, ItemSha256: item.Sum()}
	switch {
	case item.Problem != "":
		out.State = leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNREADABLE
		return out
	case item.Entry != nil:
		out.Text, out.Confirmed = item.Entry.GetText(), item.Entry.GetConfirmed()
	case item.Instructions != nil:
		out.Text = item.Instructions.GetText()
		out.Other = &leapmuxv1.ImportableMemory_LevelInstructions{LevelInstructions: &emptypb.Empty{}}
	case item.Role != nil:
		out.Text = item.Role.GetInstructions()
		out.Other = &leapmuxv1.ImportableMemory_Role{Role: item.Role}
	case item.Group != nil:
		out.Other = &leapmuxv1.ImportableMemory_RepositoryGroup{RepositoryGroup: item.Group}
	}
	out.SuggestedLevel = l.from.Level(item)
	out.RepositoryKey = out.GetSuggestedLevel().GetRepositoryKey()
	out.GoneLevel = l.from.GoneLevel(item)
	state := l.from.State(item)
	showImportState(out, state)
	if state.SecretName != "" && item.Role != nil {
		out.Other = &leapmuxv1.ImportableMemory_Role{Role: &leapmuxv1.MemoryRole{Name: item.Role.GetName()}}
	}
	return out
}

func (svc *Service) handleListImportableMemories(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListImportableMemoriesRequest, sender channel.ResponseWriter) {
	const what = "read what the memory can import"
	source, err := svc.readImportSource(ctx, caller, r.GetOrigin())
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	svc.refreshAccountStore(ctx) // Another machine can have imported the same file.
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	list := svc.newImportList(m, source)
	resp := &leapmuxv1.ListImportableMemoriesResponse{Items: make([]*leapmuxv1.ImportableMemory, list.len())}
	for i := range resp.Items {
		if resp.Items[i], err = list.item(ctx, i); err != nil {
			sendMemoryError(sender, what, err)
			return
		}
	}
	sendProtoResponse(sender, resp)
}

// ---------------------------------------------------------------------------
// The import
// ---------------------------------------------------------------------------

func (svc *Service) handleImportMemories(ctx context.Context, caller channel.Caller, r *leapmuxv1.ImportMemoriesRequest, sender channel.ResponseWriter) {
	const what = "import into the shared memory"
	resp, err := svc.importMemories(ctx, caller, r)
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) importMemories(ctx context.Context, caller channel.Caller, r *leapmuxv1.ImportMemoriesRequest) (*leapmuxv1.ImportMemoriesResponse, error) {
	if !callerChangeID.MatchString(r.GetChangeId()) {
		return nil, errMemoryChangeID
	}
	selected := map[string]bool{}
	for _, s := range r.GetSelections() {
		selected[s.GetItemId()] = true
	}
	if len(selected) == 0 || len(selected) != len(r.GetSelections()) {
		return nil, errNoImportItem
	}
	source, err := svc.readImportSource(ctx, caller, r.GetOrigin())
	if err != nil {
		return nil, err
	}
	// The app can close directly after the call, and the import must still finish.
	ctx = context.WithoutCancel(ctx)
	svc.refreshAccountStore(ctx)
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		return nil, err
	}
	list := svc.newImportList(svc.memoryOf(ctx, view), source)
	resp := &leapmuxv1.ImportMemoriesResponse{}
	var notes []memory.SelectedNote
	var items []memory.SelectedItem
	for _, s := range r.GetSelections() {
		i := list.find(s.GetItemId())
		if i < 0 {
			// The program deleted its note.
			resp.Changed = append(resp.Changed, &leapmuxv1.ImportableMemory{
				ItemId: s.GetItemId(), Title: s.GetItemId(), Parts: 1, State: leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNREADABLE,
			})
			continue
		}
		present, err := list.item(ctx, i)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(present.GetItemSha256(), s.GetItemSha256()) {
			resp.Changed = append(resp.Changed, present)
			continue
		}
		if present.GetState() == leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNREADABLE {
			return nil, errUnreadableItem
		}
		level := s.GetLevel()
		if level.GetRepositoryPath() != "" {
			stored, err := svc.memoryLevelToStore(ctx, level)
			if err != nil {
				return nil, err
			}
			level = stored.Proto()
		}
		if source.file != nil {
			item := source.file[i]
			items = append(items, memory.SelectedItem{
				ExportItem: item, Level: level, NewTitle: s.Title, NewText: s.Text,
				// A repeated call has the same change ID. With another file, it must not find this item.
				NewID: id.Derive("leapmux memory import", r.GetChangeId(), s.GetItemId(), string(item.Sum())),
			})
		} else {
			notes = append(notes, memory.SelectedNote{Note: list.note(source.notes[i]), Level: level, NewTitle: s.Title, NewText: s.Text})
		}
	}
	outcomes, err := svc.AccountStore.ChangeAll(ctx, r.GetChangeId(), svc.memoryBuild(ctx, caller, notWaiting(func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		if source.file != nil {
			return memory.ImportFile(m.Model, source.file, items)
		}
		return memory.ImportNotes(m.Model, notes)
	})))
	if err != nil {
		return nil, err
	}
	if view, err = svc.AccountStore.View(ctx); err != nil {
		return nil, err
	}
	m := svc.memoryOf(ctx, view)
	for _, outcome := range outcomes {
		for _, stored := range outcome.Versions {
			v := memoryVersion(stored)
			switch {
			case v.Object.GetMemoryNotice() != nil:
				// Clearing an active notice is not an imported item.
			case v.Entry() == nil:
				resp.Others++
			case !v.Object.GetDeleted():
				resp.Entries = append(resp.Entries, m.entryView(v))
			}
		}
	}
	return resp, nil
}
