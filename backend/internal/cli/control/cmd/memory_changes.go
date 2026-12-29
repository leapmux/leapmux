package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
	"github.com/leapmux/leapmux/util/repopaths"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// ---------------------------------------------------------------------------
// Changes of the entries
// ---------------------------------------------------------------------------

// memoryChange is what became of one change.
type memoryChange struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// State is "saved" or "waiting_for_hub".
	State    string         `json:"state"`
	Level    memoryLevelRef `json:"level"`
	Revision uint64         `json:"revision,omitempty"`
	ChangeID string         `json:"change_id,omitempty"`
	verb     string
}

func (c memoryChange) lines() []string {
	switch c.State {
	case memoryWaitsForHub:
		return []string{
			fmt.Sprintf("%s %s: %s", c.verb, cli.ShortID(c.ID), c.Title),
			"Saved on this machine. LeapMux sends it to your other machines when it reaches the Hub.",
		}
	default:
		return []string{fmt.Sprintf("%s %s: %s", c.verb, cli.ShortID(c.ID), c.Title)}
	}
}

// memoryChanged is the result of a command that changes one entry.
type memoryChanged struct {
	memoryChange
	// RunningReaders counts the running agents that have read the old text.
	RunningReaders uint32 `json:"running_readers,omitempty"`
	next           string
}

func (c memoryChanged) RenderText(w io.Writer) error {
	return writeMemoryLines(w, c.lines(), c.RunningReaders, c.next)
}

func (c memoryChanged) QuietLines() []string { return []string{c.ID} }

// memoryChangedEntries is the result of a command that changes several entries.
type memoryChangedEntries struct {
	Entries        []memoryChange `json:"entries"`
	RunningReaders uint32         `json:"running_readers,omitempty"`
	next           string
}

func (c memoryChangedEntries) RenderText(w io.Writer) error {
	var lines []string
	for _, entry := range c.Entries {
		lines = append(lines, entry.lines()...)
	}
	return writeMemoryLines(w, lines, c.RunningReaders, c.next)
}

func writeMemoryLines(w io.Writer, lines []string, readers uint32, next string) error {
	if text := countedAgents(readers, "1 running agent has read the old text. It gets the change with its next input.",
		"%d running agents have read the old text. They get the change with their next input."); text != "" {
		lines = append(lines, text)
	}
	if next != "" {
		lines = append(lines, next)
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

// memoryConflict is what a command prints for a change that does not fit the present entry. It holds the
// present entries, because nothing of their batch was saved.
type memoryConflict struct {
	Present []memoryEntry `json:"present"`
	// Entries and RunningReaders belong to the earlier batches, which are saved.
	Entries        []memoryChange `json:"entries,omitempty"`
	RunningReaders uint32         `json:"running_readers,omitempty"`
	next           string
	// yours is the text that the user gave, so that it is not lost.
	yours string
}

// QuietLines has only what the command changed, because a script takes each line for that.
func (c memoryConflict) QuietLines() []string {
	ids := make([]string, len(c.Entries))
	for i, entry := range c.Entries {
		ids[i] = entry.ID
	}
	return ids
}

func (c memoryConflict) RenderText(w io.Writer) error {
	var b strings.Builder
	if len(c.Entries) > 0 {
		if err := (memoryChangedEntries{Entries: c.Entries, RunningReaders: c.RunningReaders, next: c.next}).RenderText(&b); err != nil {
			return err
		}
		b.WriteByte('\n')
	}
	for _, entry := range c.Present {
		fmt.Fprintf(&b, "The present text of %s, %s:\n\n%s\n\n%s\n\n", cli.ShortID(entry.ID), memoryVersionLine(entry), termsanitize.SingleLine(entry.Title), termsanitize.Text(entry.Text))
	}
	if c.yours != "" {
		fmt.Fprintf(&b, "Your text:\n\n%s\n\n", termsanitize.Text(c.yours))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// memoryWrite is a change of entries by one command.
type memoryWrite struct {
	changes []*leapmuxv1.MemoryEntryChange
	verb    string
	// yours is the text of the user for a conflict, and conflict its reason.
	yours, conflict string
	// edited says that the user wrote yours in an editor. The file of the editor is gone.
	edited bool
	next   string
	// countReaders says that running agents can have read the old text.
	countReaders bool
	// replaced is the passage of --replace.
	replaced string
	// statesText says that the change can write a title or a text. The Worker then stores the branch of the
	// present folder with it.
	statesText bool
}

// change makes the changes. Two changes of one entry have one result. Each batch is saved completely or not
// at all, so a failure of a later one leaves the earlier ones saved. The command then prints them before the
// failure.
func (m *memoryCall) change(write memoryWrite) (memoryChangedEntries, error) {
	result := memoryChangedEntries{Entries: []memoryChange{}, next: write.next}
	var changed []*leapmuxv1.MemoryEntryView
	var failure error
	var conflict memoryConflict
	folder := ""
	if write.statesText {
		folder = m.presentFolder()
	}
	for batch := range slices.Chunk(write.changes, contracts.MemoryLimitsChangesPerBatch) {
		resp := &leapmuxv1.ChangeMemoryEntriesResponse{}
		failure = m.call(leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, &leapmuxv1.ChangeMemoryEntriesRequest{
			ChangeId: newChangeID(), Changes: batch, Folder: folder,
		}, resp)
		if failure == nil {
			conflict, failure = m.conflictOf(write, resp.GetResults(), len(result.Entries) > 0)
		}
		if failure != nil {
			failure = partialFailure(result.Entries, len(write.changes), len(batch), failure)
			break
		}
		for i, r := range resp.GetResults() {
			if slices.ContainsFunc(result.Entries, func(c memoryChange) bool { return c.ID == batch[i].GetEntryId() }) {
				continue
			}
			view := r.GetEntry()
			title, level := view.GetEntry().GetTitle(), view.GetEntry().GetLevel()
			one := memoryChange{
				ID: batch[i].GetEntryId(), Title: title, Level: m.levelRef(level), Revision: view.GetRevision(), ChangeID: view.GetChangeId(),
				State: memorySaved, verb: write.verb,
			}
			if view.GetWaiting() {
				one.State = memoryWaitsForHub
			}
			if view != nil {
				changed = append(changed, view)
			}
			result.Entries = append(result.Entries, one)
		}
	}
	if write.countReaders && len(changed) > 0 {
		result.RunningReaders = m.runningReaders(changed)
	}
	if len(changed) == 0 {
		result.next = ""
	}
	switch {
	case len(conflict.Present) > 0:
		conflict.Entries, conflict.RunningReaders, conflict.next = result.Entries, result.RunningReaders, result.next
		failure = m.inv.Printer.PartialResult(conflict, failure)
	case failure != nil && len(result.Entries) > 0:
		failure = m.inv.Printer.PartialResult(result, failure)
	case failure != nil && write.edited:
		showUnsavedText(m.inv, write.yours)
	}
	return result, failure
}

// partialFailure puts what the earlier batches did before the reason why the next one, with size changes,
// is not saved. Without an earlier batch, it returns the failure as it is.
func partialFailure(done []memoryChange, total, size int, failure error) error {
	if len(done) == 0 {
		return failure
	}
	text := fmt.Sprintf("Changed %d of %d entries", len(done), total)
	out := *cli.FromError(failure)
	if hasNoAnswer(failure) {
		text += fmt.Sprintf(". Nobody knows whether the next %d are saved: ", size)
	} else {
		text += ". "
	}
	out.Message = text + out.Message
	return &out
}

// hasNoAnswer reports whether a call failed without an answer of the Worker, so that nobody knows what the
// Worker did.
func hasNoAnswer(err error) bool {
	var coded *codedRPCError
	return errors.As(err, &coded) && coded.Code != stageRPCError
}

// showUnsavedText prints a text from an editor that could not be saved, so that it is not lost.
func showUnsavedText(inv *cli.Invocation, text string) {
	_ = inv.Printer.Notice("Your text:\n\n%s\n", text)
}

// conflictOf returns the present entries of a batch that did not fit, and the failure. later says that
// earlier batches are saved.
func (m *memoryCall) conflictOf(write memoryWrite, results []*leapmuxv1.MemoryChangeResult, later bool) (memoryConflict, error) {
	conflict := memoryConflict{yours: write.yours}
	for _, r := range results {
		if r.GetOutcome() == leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT {
			conflict.Present = append(conflict.Present, m.entry(r.GetEntry()))
		}
	}
	if len(conflict.Present) == 0 {
		return conflict, nil
	}
	first := cli.ShortID(conflict.Present[0].ID)
	reason := cmp.Or(write.conflict, "entry "+first+" changed since you read it, so nothing is saved")
	if later {
		reason = "Entry " + first + " changed since you read it, so the other ones are not saved."
	}
	if present := conflict.Present[0]; write.replaced != "" && strings.Contains(present.Title, write.replaced) && !strings.Contains(present.Text, write.replaced) {
		return conflict, cli.Newf(cli.CodeConflict, "%s", reason).WithHint("The title has these words. Change it with --title.")
	}
	return conflict, cli.Newf(cli.CodeConflict, "%s", reason).WithHint("read it again: leapmux memory get %s", first)
}

// changeOne is change for one entry.
func (m *memoryCall) changeOne(write memoryWrite) (memoryChanged, error) {
	result, err := m.change(write)
	if err != nil {
		return memoryChanged{}, err
	}
	return memoryChanged{memoryChange: result.Entries[0], RunningReaders: result.RunningReaders, next: result.next}, nil
}

func requireMemoryTitle(inv *cli.Invocation) (string, error) {
	title := strings.TrimSpace(stringFlag(inv, "title"))
	if inv.Changed("title") && title == "" {
		return "", cli.Usagef("--title is empty")
	}
	return title, nil
}

func runMemoryCreate(inv *cli.Invocation) (any, error) {
	title, err := requireMemoryTitle(inv)
	if err != nil {
		return nil, err
	}
	stated := statedMemoryLevel{kind: levelUser}
	switch {
	case inv.Changed("level"):
		if stated, err = readMemoryLevel(stringFlag(inv, "level")); err != nil {
			return nil, err
		}
	case isAgentTab():
		return nil, cli.Usagef("An agent must state the level of a new entry.").
			WithHint("Use --level repository for later work in this repository, --level workspace for the present task only, or --level user for every repository of the user.")
	}
	text, err := inputText(inv, "text")
	if err != nil {
		return nil, err
	}
	var result memoryChanged
	err = withMemory(inv, func(m *memoryCall) error {
		level, err := m.level(stated, true)
		if err != nil {
			return err
		}
		result, err = m.changeOne(memoryWrite{verb: "Saved", statesText: true, changes: []*leapmuxv1.MemoryEntryChange{{
			EntryId: newChangeID(), Change: &leapmuxv1.MemoryEntryChange_Add{Add: &leapmuxv1.MemoryEntryDraft{Title: title, Text: text, Level: level}},
		}}})
		return err
	})
	if stated == (statedMemoryLevel{kind: levelRepository}) && isNoRepository(err) {
		e := *cli.FromError(err)
		return nil, e.WithHint("Use --level workspace.")
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// isNoRepository reports whether a call failed because its folder belongs to no repository. This computer or the
// Worker says so.
func isNoRepository(err error) bool {
	return errors.Is(err, repoidentity.ErrNoRepository) || err != nil && cli.FromError(err).Message == memory.NoRepositoryText
}

func runMemoryEdit(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	title, err := requireMemoryTitle(inv)
	if err != nil {
		return nil, err
	}
	edit := &leapmuxv1.MemoryTextEdit{}
	if title != "" {
		edit.Title = &title
	}
	write := memoryWrite{verb: "Changed", countReaders: true, statesText: true, replaced: stringFlag(inv, "replace")}
	hasText := inv.HasArg("text") || inv.Changed("file")
	var ways []string
	for _, way := range []struct {
		name  string
		given bool
	}{{"a text", hasText}, {"--replace", inv.Changed("replace")}, {"--append", inv.Changed("append")}} {
		if way.given {
			ways = append(ways, way.name)
		}
	}
	var editor *cli.Editor
	switch {
	case len(ways) > 1:
		return nil, cli.Usagef("give only one of %s", strings.Join(ways, " and "))
	case inv.Changed("replace") != inv.Changed("with"):
		return nil, cli.Usagef("--replace and --with belong together")
	case hasText:
		if handle.version == "" {
			return nil, cli.Usagef("Give the revision that you read, such as %s@3, or change a part with --replace.", handle.id)
		}
		text, err := inputText(inv, "text")
		if err != nil {
			return nil, err
		}
		edit.Text, write.yours = &leapmuxv1.MemoryTextEdit_FullText{FullText: text}, text
	case inv.Changed("replace"):
		if stringFlag(inv, "replace") == "" {
			return nil, cli.Usagef("--replace is empty")
		}
		edit.Text = &leapmuxv1.MemoryTextEdit_Replacement{Replacement: &leapmuxv1.MemoryTextReplacement{OldText: stringFlag(inv, "replace"), NewText: stringFlag(inv, "with")}}
	case inv.Changed("append"):
		if strings.TrimSpace(stringFlag(inv, "append")) == "" {
			return nil, cli.Usagef("--append is empty")
		}
		edit.Text = &leapmuxv1.MemoryTextEdit_Append{Append: stringFlag(inv, "append")}
	case title == "":
		if !cli.Interactive(inv) {
			return nil, cli.Usagef("missing [text]").
				WithHint(`give the new text, "-" to read stdin, --file, --replace with --with, --append, or --title`)
		}
		if editor, err = cli.FindEditor(); err != nil {
			return nil, err
		}
	}
	var result any
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries([]memoryHandle{handle})
		if err != nil {
			return err
		}
		entry := found[0]
		if editor != nil {
			before := entry.view.GetEntry().GetText()
			if entry.expected == "" {
				entry.expected = entry.view.GetChangeId()
			}
			text, err := m.editText(editor, "leapmux-memory.md", before+"\n")
			if err != nil {
				return err
			}
			if text = strings.TrimSpace(text); text == strings.TrimSpace(before) {
				_ = inv.Printer.Notice("The text is the same, so nothing changed.")
				result = memoryEntryDetail{memoryEntry: m.entry(entry.view)}
				return nil
			}
			if text == "" {
				return cli.Usagef("the text is empty, so nothing changed").WithHint("delete the entry: leapmux memory delete %s", cli.ShortID(entry.view.GetEntryId()))
			}
			edit.Text, write.yours, write.edited = &leapmuxv1.MemoryTextEdit_FullText{FullText: text}, text, true
		}
		if edit.GetReplacement() != nil && (entry.expected == "" || entry.expected == entry.view.GetChangeId()) {
			write.conflict = "the passage of --replace does not occur exactly once in entry " + cli.ShortID(entry.view.GetEntryId()) + ", so nothing is saved"
		}
		write.changes = []*leapmuxv1.MemoryEntryChange{{EntryId: entry.view.GetEntryId(), ExpectedChangeId: entry.expected, Change: &leapmuxv1.MemoryEntryChange_Edit{Edit: edit}}}
		result, err = m.changeOne(write)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// changeEntries runs a command that makes the same change to each entry of the command line.
func changeEntries(inv *cli.Invocation, write memoryWrite, change func(m *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error)) (any, error) {
	handles, err := readMemoryHandles(inv.Variadic("entry"))
	if err != nil {
		return nil, err
	}
	var result memoryChangedEntries
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries(handles)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, entry := range found {
			if seen[entry.view.GetEntryId()] {
				continue
			}
			seen[entry.view.GetEntryId()] = true
			one, err := change(m, entry)
			if err != nil {
				return err
			}
			one.EntryId = entry.view.GetEntryId()
			write.changes = append(write.changes, one)
		}
		result, err = m.change(write)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemoryMove(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevel(stringFlag(inv, "to"))
	if err != nil {
		return nil, err
	}
	var level *leapmuxv1.MemoryLevel
	return changeEntries(inv, memoryWrite{verb: "Moved"}, func(m *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error) {
		if level == nil {
			var err error
			if level, err = m.level(stated, true); err != nil {
				return nil, err
			}
		}
		return &leapmuxv1.MemoryEntryChange{ExpectedChangeId: entry.expected, Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: level}}, nil
	})
}

func runMemoryDelete(inv *cli.Invocation) (any, error) {
	write := memoryWrite{verb: "Deleted", countReaders: true, next: "LeapMux keeps a deleted entry for 30 days. Bring it back with: leapmux memory restore <entry>"}
	return changeEntries(inv, write, func(_ *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error) {
		return &leapmuxv1.MemoryEntryChange{ExpectedChangeId: entry.expected, Change: &leapmuxv1.MemoryEntryChange_Delete{Delete: &emptypb.Empty{}}}, nil
	})
}

func runMemoryUndo(inv *cli.Invocation) (any, error) {
	return changeEntries(inv, memoryWrite{verb: "Undone", countReaders: true}, func(m *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error) {
		if err := m.checkUndo(entry.view); err != nil {
			return nil, err
		}
		// Without a stated version, the command undoes the change that it just read, and no later one.
		return &leapmuxv1.MemoryEntryChange{ExpectedChangeId: cmp.Or(entry.expected, entry.view.GetChangeId()), Change: &leapmuxv1.MemoryEntryChange_Undo{Undo: &emptypb.Empty{}}}, nil
	})
}

// checkUndo is checkArrival for an undo. The entry returns to the level of the version before the present
// one. Nothing arrives when that version is a deleted one, and when the entry has none.
func (m *memoryCall) checkUndo(present *leapmuxv1.MemoryEntryView) error {
	if present.GetReplacesChangeId() == "" {
		return nil
	}
	history, err := m.history(present.GetEntryId())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(history, func(v *leapmuxv1.MemoryEntryView) bool { return v.GetChangeId() == present.GetReplacesChangeId() })
	if i < 0 || history[i].GetDeleted() { // The Worker refuses an undo to a version that is gone.
		return nil
	}
	return m.checkArrival(present, history[i].GetEntry().GetLevel())
}

func runMemoryRestore(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	revision := strings.TrimSpace(stringFlag(inv, "revision"))
	if inv.Changed("revision") && revision == "" {
		return nil, cli.Usagef("--revision is empty")
	}
	var stated statedMemoryLevel
	if inv.Changed("to") {
		if stated, err = readMemoryLevel(stringFlag(inv, "to")); err != nil {
			return nil, err
		}
	}
	var result memoryChanged
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries([]memoryHandle{handle})
		if err != nil {
			return err
		}
		view := found[0].view
		if revision == "" && !view.GetDeleted() {
			return cli.Usagef("entry %s is not deleted, so give the version with --revision", cli.ShortID(view.GetEntryId())).
				WithHint("list its versions: leapmux memory get %s --history", cli.ShortID(view.GetEntryId()))
		}
		restore, arrives := &leapmuxv1.MemoryEntryChange_RestoreChangeId{}, view.GetEntry().GetLevel()
		if revision != "" {
			version, err := m.version(view, revision)
			if err != nil {
				return err
			}
			restore.RestoreChangeId = version.GetChangeId()
			arrives = version.GetEntry().GetLevel()
		}
		changes := []*leapmuxv1.MemoryEntryChange{{EntryId: view.GetEntryId(), ExpectedChangeId: found[0].expected, Change: restore}}
		if stated.kind != "" {
			level, err := m.level(stated, true)
			if err != nil {
				return err
			}
			changes = append(changes, &leapmuxv1.MemoryEntryChange{EntryId: view.GetEntryId(), Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: level}})
		} else if err := m.checkArrival(view, arrives); err != nil {
			return err
		}
		result, err = m.changeOne(memoryWrite{verb: "Restored", countReaders: true, changes: changes})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemorySetFile(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	file, passage := strings.TrimSpace(stringFlag(inv, "path")), strings.TrimSpace(stringFlag(inv, "passage"))
	switch {
	case file == "":
		return nil, cli.Usagef("--path is empty")
	case passage == "":
		return nil, cli.Usagef("--passage is empty")
	case inv.Changed("branch") && strings.TrimSpace(stringFlag(inv, "branch")) == "":
		return nil, cli.Usagef("--branch is empty")
	}
	if !filepath.IsAbs(file) {
		if file, err = filepath.Abs(file); err != nil {
			return nil, cli.Wrap(cli.CodeInternal, err, "find the present folder")
		}
	}
	var result memoryChanged
	err = withMemory(inv, func(m *memoryCall) error {
		var repoKey, relative, attachedBranch string
		_, inTab := m.s.c.(*control.WorkerIPCClient)
		if inTab || inv.Changed("worker") {
			info := &leapmuxv1.GetGitInfoResponse{}
			if err := m.call(leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: filepath.Dir(file)}, info); err != nil {
				return err
			}
			if info.GetCheckoutRoot() == "" {
				return cli.Newf(cli.CodeNotFound, "%s is not in a Git checkout", file)
			}
			root, target := slashWorkerPath(info.GetCheckoutRoot()), slashWorkerPath(file)
			var inside bool
			relative, inside = relativeWorkerPath(root, target)
			if !inside {
				// The folder can have a second name, such as /tmp for /private/tmp.
				stat := &leapmuxv1.StatFileResponse{}
				if err := m.call(leapmuxv1connect.WorkerFileServiceStatFileProcedure, &leapmuxv1.StatFileRequest{Path: filepath.Dir(file)}, stat); err != nil {
					return err
				}
				if relative, inside = relativeWorkerPath(root, path.Join(slashWorkerPath(stat.GetCanonicalPath()), path.Base(target))); !inside {
					return cli.Newf(cli.CodeNotFound, "%s is not in the checkout %s", file, root)
				}
			}
			repoKey, attachedBranch = info.GetRepositoryKey(), info.GetAttachedBranch()
		} else {
			root, ok := repopaths.GitToplevel(filepath.Dir(file))
			if !ok {
				return cli.Newf(cli.CodeNotFound, "%s is not in a Git checkout", file)
			}
			var inside bool
			relative, inside = relativeWorkerPath(slashWorkerPath(root), slashWorkerPath(file))
			if !inside {
				if canonDir, canonErr := filepath.EvalSymlinks(filepath.Dir(file)); canonErr == nil {
					relative, inside = relativeWorkerPath(slashWorkerPath(root), path.Join(slashWorkerPath(canonDir), path.Base(slashWorkerPath(file))))
				}
				if !inside {
					return cli.Newf(cli.CodeNotFound, "%s is not in the checkout %s", file, root)
				}
			}
			var keyErr error
			repoKey, keyErr = repoidentity.MainKey(m.s.ctx, gitutil.RepositorySource, root)
			if errors.Is(keyErr, repoidentity.ErrNoRepository) || (keyErr == nil && repoKey == "") {
				return cli.Newf(cli.CodeNotFound, "%s is in no repository that the shared memory knows", root).WithCause(repoidentity.ErrNoRepository)
			}
			if keyErr != nil {
				return cli.Wrap(cli.CodeInternal, keyErr, "read the repository of "+root)
			}
			if strings.TrimSpace(stringFlag(inv, "branch")) == "" {
				if out, bErr := gitutil.Output(m.s.ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD"); bErr == nil {
					attachedBranch = strings.TrimSpace(out)
				}
			}
		}
		branch := cmp.Or(strings.TrimSpace(stringFlag(inv, "branch")), attachedBranch)
		if branch == "" {
			return cli.Usagef("the checkout has no branch now, so give it with --branch")
		}
		found, err := m.findEntries([]memoryHandle{handle})
		if err != nil {
			return err
		}
		result, err = m.changeOne(memoryWrite{verb: "Saved the passage of", changes: []*leapmuxv1.MemoryEntryChange{{
			EntryId: found[0].view.GetEntryId(), ExpectedChangeId: found[0].expected,
			Change: &leapmuxv1.MemoryEntryChange_SetPassage{SetPassage: &leapmuxv1.MemoryPassageReport{
				Passage: &leapmuxv1.MemoryFilePassage{RepositoryKey: repoKey, Path: relative, Passage: passage, Branch: branch},
				TaskId:  strings.TrimSpace(stringFlag(inv, "task")),
			}},
		}}})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
