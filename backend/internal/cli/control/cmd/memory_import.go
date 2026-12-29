package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newMemoryImportLeaf(workerFlag func(*pflag.FlagSet)) *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "import [source]",
		Short:   "Import the notes of an agent program, or a file of \"memory export\"",
		Mutates: true,
		Long: `Import the notes that an agent program keeps on a machine, or a file of "memory
export".

Without a source, the command lists the programs that have notes. With a source alone, it
lists what you can import, and it saves nothing. --select saves single items, and --all
saves everything of a file that is new and has a level.

A second import finds what the first one saved, so it saves nothing twice. An agent cannot
use this command.`,
		Args: map[string]string{
			"source": `The CLI name of an agent program, such as "codex", or a file of "memory export", or "-" to read that file from standard input. Write "./codex" for a file with the name of a program.`,
		},
		Examples: []cli.Example{
			{Command: "leapmux memory import"},
			{Command: "leapmux memory import codex --repository ."},
			{Command: "leapmux memory import claude --select port-of-the-test-database.md=repository"},
			{Command: "leapmux memory import memory.md --all"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("dry-run", false, "list what the command would save, and save nothing")
			fs.StringArray("select", nil, `save this item, as "<id>" or "<id>=<level>"; repeat it for several`)
			fs.Bool("all", false, "save everything that is new and has a level; only for a file")
			fs.String("repository", "", "take only the notes of the repository with this folder")
			fs.String("level", "", "the level for each selected item without one of its own: "+memoryLevelHelp)
			workerFlag(fs)
		},
		FlagComplete: map[string]cobra.CompletionFunc{"level": completeMemoryLevel},
		Complete: func(_ *cobra.Command, _ cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
			return completeWords(memoryImportPrograms(), word), cobra.ShellCompDirectiveDefault
		},
		Run: runMemoryImport,
	})
}

func memoryImportPrograms() []string {
	names := make([]string, len(contracts.MemoryImportPrograms))
	for i, program := range contracts.MemoryImportPrograms {
		names[i] = agentlabels.CLIAlias(program)
	}
	slices.Sort(names)
	return names
}

// memoryProgram is an agent program that keeps notes on the machine.
type memoryProgram struct {
	Program string `json:"program" table:"PROGRAM"`
	Notes   uint32 `json:"notes" table:"NOTES"`
	// Problem says why the import takes nothing from the program.
	Problem string `json:"problem,omitempty" table:"PROBLEM"`
}

// memoryImportItem is one note of a program, or one item of an exported file.
type memoryImportItem struct {
	ID    string `json:"id" table:"ID"`
	Title string `json:"title" table:"TITLE"`
	// Kind is "entry", "instructions", "role", or "linked_repositories".
	Kind string `json:"kind" table:"KIND"`
	// State is "new", "saved", "changed", "both_changed", "deleted", "secret", "too_long", "unreadable",
	// or "incomplete".
	State string `json:"state" table:"STATE,state"`
	// Level is absent when the source gives none. The user must then choose one.
	Level  *memoryLevelRef `json:"level,omitempty" table:"LEVEL"`
	Folder string          `json:"folder,omitempty"`
	Text   string          `json:"text,omitempty"`
	// SavedText is the text in LeapMux, for an item that changed on both sides.
	SavedText string `json:"saved_text,omitempty"`
	Secret    string `json:"secret,omitempty"`
	// Entries is how many entries the item becomes, because a long note is split.
	Entries uint32 `json:"entries,omitempty"`
}

type memoryImportItems struct {
	Items []memoryImportItem `json:"items"`
}

func (m *memoryCall) importItem(item *leapmuxv1.ImportableMemory, level *leapmuxv1.MemoryLevel) memoryImportItem {
	out := memoryImportItem{
		ID: item.GetItemId(), Title: item.GetTitle(), Kind: "entry", State: enumToken(item.GetState()), Folder: item.GetFolder(),
		Text: item.GetText(), SavedText: item.GetSavedText(), Secret: item.GetSecretName(),
	}
	switch item.GetOther().(type) {
	case *leapmuxv1.ImportableMemory_LevelInstructions:
		out.Kind = "instructions"
	case *leapmuxv1.ImportableMemory_Role:
		out.Kind = levelRole
	case *leapmuxv1.ImportableMemory_RepositoryGroup:
		out.Kind = "linked_repositories"
	default:
		out.Entries = item.GetParts()
	}
	if level != nil {
		ref := m.levelRef(level)
		out.Level = &ref
	}
	return out
}

// memoryImported is the result of an import.
type memoryImported struct {
	Entries []memoryEntry `json:"entries"`
	// Others counts the instructions, the roles, and the links of a file.
	Others uint32 `json:"others,omitempty"`
	// Changed has the items whose source changed since the command read it. They are not saved.
	Changed []memoryImportItem `json:"changed,omitempty"`
}

func (i memoryImported) RenderText(w io.Writer) error {
	saved := pluralize(len(i.Entries), "entry", "entries")
	if i.Others > 0 {
		saved += " and " + pluralize(int(i.Others), "other item")
	}
	lines := []string{"Saved " + saved + "."}
	for _, item := range i.Changed {
		lines = append(lines, "Not saved, because it changed meanwhile: "+item.ID)
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

func (i memoryImported) QuietLines() []string {
	ids := make([]string, len(i.Entries))
	for n, entry := range i.Entries {
		ids[n] = entry.ID
	}
	return ids
}

// readMemoryImportSource reads which source the user means, before the command connects to anything.
func readMemoryImportSource(inv *cli.Invocation) (*leapmuxv1.MemoryImportOrigin, error) {
	source := inv.Arg("source")
	if strings.TrimSpace(source) == "" {
		return nil, cli.Usagef("the source is empty")
	}
	if program, ok := agentlabels.ParseProvider(source); ok {
		if !slices.Contains(contracts.MemoryImportPrograms, program) {
			return nil, cli.Usagef("LeapMux cannot import the memory of %s", agentlabels.DisplayName(program)).
				WithHint("it can import the notes of: %s", strings.Join(memoryImportPrograms(), ", "))
		}
		return &leapmuxv1.MemoryImportOrigin{Origin: &leapmuxv1.MemoryImportOrigin_Program{Program: program}}, nil
	}
	if info, err := os.Stat(source); err == nil && info.Size() > contracts.MemoryLimitsImportFileMaxBytes {
		return nil, cli.Usagef("%s is longer than %d MiB", source, contracts.MemoryLimitsImportFileMaxBytes>>20)
	}
	content, err := readFileOrStdin(inv.Stdin, source, "the file")
	if err != nil {
		return nil, err
	}
	if len(content) > contracts.MemoryLimitsImportFileMaxBytes {
		return nil, cli.Usagef("the file is longer than %d MiB", contracts.MemoryLimitsImportFileMaxBytes>>20)
	}
	return &leapmuxv1.MemoryImportOrigin{Origin: &leapmuxv1.MemoryImportOrigin_ExportFile{ExportFile: content}}, nil
}

func runMemoryImport(inv *cli.Invocation) (any, error) {
	selected := inv.StringArray("select")
	if !inv.HasArg("source") {
		for _, flag := range []string{"dry-run", "select", "all", "repository", "level"} {
			if inv.Changed(flag) {
				return nil, cli.Usagef("--%s needs a program or a file", flag)
			}
		}
		return listMemoryPrograms(inv)
	}
	origin, err := readMemoryImportSource(inv)
	if err != nil {
		return nil, err
	}
	fromFile, all := origin.GetExportFile() != nil, boolFlag(inv, "all")
	switch {
	case all && !fromFile:
		return nil, cli.Usagef("--all applies only to a file, because an agent program can have more notes than an agent can read").
			WithHint("select the notes with --select <id>")
	case all && len(selected) > 0:
		return nil, cli.Usagef("give --all or --select, not both")
	case fromFile && inv.Changed("repository"):
		return nil, cli.Usagef("--repository applies only to an agent program")
	}
	var stated statedMemoryLevel
	if inv.Changed("level") {
		if stated, err = readMemoryLevel(stringFlag(inv, "level")); err != nil {
			return nil, err
		}
	}
	var result any
	err = withMemory(inv, func(m *memoryCall) error {
		listed := &leapmuxv1.ListImportableMemoriesResponse{}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure, &leapmuxv1.ListImportableMemoriesRequest{Origin: origin}, listed); err != nil {
			return err
		}
		items := listed.GetItems()
		if inv.Changed("repository") {
			if items, err = notesOfRepository(items, stringFlag(inv, "repository")); err != nil {
				return err
			}
		}
		result, err = m.importItems(origin, items, memoryImportChoice{selected: selected, all: all, level: stated, dryRun: boolFlag(inv, "dry-run")})
		return err
	})
	if err != nil {
		return nil, err
	}
	if imported, ok := result.(memoryImported); ok && len(imported.Changed) > 0 {
		return nil, inv.Printer.PartialResult(imported, cli.Newf(cli.CodeConflict, "%s changed since the command read the source", pluralize(len(imported.Changed), "item")).
			WithHint("run the same command again"))
	}
	return result, nil
}

func listMemoryPrograms(inv *cli.Invocation) (any, error) {
	result := struct {
		Programs []memoryProgram `json:"programs"`
	}{Programs: []memoryProgram{}}
	err := withMemory(inv, func(m *memoryCall) error {
		resp := &leapmuxv1.ListMemoryProgramsResponse{}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure, &leapmuxv1.ListMemoryProgramsRequest{}, resp); err != nil {
			return err
		}
		for _, program := range resp.GetPrograms() {
			result.Programs = append(result.Programs, memoryProgram{Program: agentlabels.CLIAlias(program.GetProgram()), Notes: program.GetNotes(), Problem: program.GetProblem()})
		}
		if len(result.Programs) == 0 {
			_ = inv.Printer.Notice("No agent program keeps notes on %s.", m.ownName())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// notesOfRepository returns the notes of the repository that holds a folder. A note states the folder
// where the program worked, which can be the folder, one inside it, or one around it. Each other folder
// of the same repository then counts too.
func notesOfRepository(items []*leapmuxv1.ImportableMemory, folder string) ([]*leapmuxv1.ImportableMemory, error) {
	if strings.TrimSpace(folder) == "" {
		return nil, cli.Usagef("--repository is empty")
	}
	folder, err := localFolder(folder)
	if err != nil {
		return nil, err
	}
	near := func(other string) bool {
		if other == "" {
			return false
		}
		_, inside := relativeWorkerPath(slashWorkerPath(folder), slashWorkerPath(other))
		_, around := relativeWorkerPath(slashWorkerPath(other), slashWorkerPath(folder))
		return inside || around
	}
	keys := map[string]bool{}
	for _, item := range items {
		if item.GetRepositoryKey() != "" && near(item.GetFolder()) {
			keys[item.GetRepositoryKey()] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(items), func(item *leapmuxv1.ImportableMemory) bool {
		if item.GetRepositoryKey() != "" {
			return !keys[item.GetRepositoryKey()]
		}
		return !near(item.GetFolder())
	}), nil
}

// memoryImportChoice is what the user wants to import.
type memoryImportChoice struct {
	selected []string
	all      bool
	level    statedMemoryLevel
	dryRun   bool
}

// chosenImport is one item that the command saves.
type chosenImport struct {
	item  *leapmuxv1.ImportableMemory
	level *leapmuxv1.MemoryLevel
}

func (m *memoryCall) importItems(origin *leapmuxv1.MemoryImportOrigin, items []*leapmuxv1.ImportableMemory, choice memoryImportChoice) (any, error) {
	if len(choice.selected) == 0 && !choice.all {
		listed := memoryImportItems{Items: []memoryImportItem{}}
		for _, item := range items {
			listed.Items = append(listed.Items, m.importItem(item, item.GetSuggestedLevel()))
		}
		if !choice.dryRun && len(items) > 0 {
			hint := "Nothing is saved yet. Select items with --select <id>."
			if origin.GetExportFile() != nil {
				hint = "Nothing is saved yet. Select items with --select <id>, or take everything that is new with --all."
			}
			_ = m.inv.Printer.Notice("%s", hint)
		}
		return listed, nil
	}
	var chosen []chosenImport
	var err error
	if choice.all {
		chosen, err = m.everyNewItem(items, choice.level)
	} else {
		chosen, err = m.selectedItems(items, choice)
	}
	if err != nil {
		return nil, err
	}
	for _, one := range chosen {
		if err := m.checkTarget(one.level); err != nil { // The source can suggest the level.
			return nil, err
		}
	}
	if choice.dryRun {
		listed := memoryImportItems{Items: []memoryImportItem{}}
		for _, one := range chosen {
			listed.Items = append(listed.Items, m.importItem(one.item, one.level))
		}
		return listed, nil
	}
	result := memoryImported{Entries: []memoryEntry{}}
	if len(chosen) == 0 {
		return result, nil
	}
	request := &leapmuxv1.ImportMemoriesRequest{ChangeId: newChangeID(), Origin: origin}
	for _, one := range chosen {
		request.Selections = append(request.Selections, &leapmuxv1.MemoryImportSelection{ItemId: one.item.GetItemId(), Level: one.level, ItemSha256: one.item.GetItemSha256()})
	}
	resp := &leapmuxv1.ImportMemoriesResponse{}
	if err := m.decide(leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, request, resp); err != nil {
		return nil, err
	}
	for _, view := range resp.GetEntries() {
		result.Entries = append(result.Entries, m.entry(view))
	}
	result.Others = resp.GetOthers()
	for _, item := range resp.GetChanged() {
		result.Changed = append(result.Changed, m.importItem(item, item.GetSuggestedLevel()))
	}
	return result, nil
}

// everyNewItem returns each item of a file that is new and has a level. It says how many it leaves out.
func (m *memoryCall) everyNewItem(items []*leapmuxv1.ImportableMemory, stated statedMemoryLevel) ([]chosenImport, error) {
	fallback, err := m.statedLevelToStore(stated)
	if err != nil {
		return nil, err
	}
	var chosen []chosenImport
	withoutLevel, unusable, known := 0, 0, 0
	for _, item := range items {
		level := item.GetSuggestedLevel()
		if level == nil {
			level = fallback
		}
		switch item.GetState() {
		case leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_NEW, leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_INCOMPLETE:
			if level == nil && importNeedsLevel(item) {
				withoutLevel++
				continue
			}
			chosen = append(chosen, chosenImport{item: item, level: level})
		case leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SECRET, leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_TOO_LONG, leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNREADABLE:
			unusable++
		case leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_CHANGED, leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_BOTH_CHANGED, leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_DELETED:
			known++
		case leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SAVED, leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNSPECIFIED:
		}
	}
	if known > 0 {
		_ = m.inv.Printer.Notice("Left out, because the shared memory has another text for it, or because you deleted it: %s. Save one with --select.", pluralize(known, "item"))
	}
	if withoutLevel > 0 {
		_ = m.inv.Printer.Notice("Left out, because the file gives no level that exists: %s. Give one with --level.", pluralize(withoutLevel, "item"))
	}
	if unusable > 0 {
		_ = m.inv.Printer.Notice(`Left out, because LeapMux cannot save it: %s. See the reason with --dry-run.`, pluralize(unusable, "item"))
	}
	return chosen, nil
}

func (m *memoryCall) statedLevelToStore(stated statedMemoryLevel) (*leapmuxv1.MemoryLevel, error) {
	if stated.kind == "" {
		return nil, nil
	}
	return m.level(stated, true)
}

// importNeedsLevel reports whether an item belongs to a level. A role and a link of repositories do not.
func importNeedsLevel(item *leapmuxv1.ImportableMemory) bool {
	switch item.GetOther().(type) {
	case *leapmuxv1.ImportableMemory_Role, *leapmuxv1.ImportableMemory_RepositoryGroup:
		return false
	default:
		return true
	}
}

// selectedItems finds the items of --select, each with its level: the one after "=", else --level, else
// the one that the source suggests.
func (m *memoryCall) selectedItems(items []*leapmuxv1.ImportableMemory, choice memoryImportChoice) ([]chosenImport, error) {
	fallback, err := m.statedLevelToStore(choice.level)
	if err != nil {
		return nil, err
	}
	var chosen []chosenImport
	for _, raw := range choice.selected {
		item, own, err := findImportItem(items, raw)
		if err != nil {
			return nil, err
		}
		level := item.GetSuggestedLevel()
		if fallback != nil {
			level = fallback
		}
		if own != "" {
			stated, err := readMemoryLevel(own)
			if err != nil {
				return nil, err
			}
			if level, err = m.level(stated, true); err != nil {
				return nil, err
			}
		}
		switch {
		case item.GetState() == leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_SECRET:
			return nil, cli.Usagef("%s contains a %s, and LeapMux does not save secrets in the memory", item.GetItemId(), item.GetSecretName())
		case item.GetState() == leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_TOO_LONG:
			return nil, cli.Usagef("%s has a paragraph that is longer than an entry can be", item.GetItemId())
		case item.GetState() == leapmuxv1.MemoryImportState_MEMORY_IMPORT_STATE_UNREADABLE:
			return nil, cli.Usagef("LeapMux cannot read %s", item.GetItemId())
		case level == nil && importNeedsLevel(item):
			return nil, cli.Usagef("the source gives no level for %s", item.GetItemId()).WithHint("give one: --select %s=<level>", item.GetItemId())
		case slices.ContainsFunc(chosen, func(c chosenImport) bool { return c.item == item }):
			continue
		}
		chosen = append(chosen, chosenImport{item: item, level: level})
	}
	return chosen, nil
}

// findImportItem finds an item by "<id>" or "<id>=<level>". The ID of a note is often the name of a file,
// so it can hold "=" itself.
func findImportItem(items []*leapmuxv1.ImportableMemory, raw string) (item *leapmuxv1.ImportableMemory, level string, err error) {
	raw = strings.TrimSpace(raw)
	idOf := (*leapmuxv1.ImportableMemory).GetItemId
	if i := slices.IndexFunc(items, func(item *leapmuxv1.ImportableMemory) bool { return idOf(item) == raw }); i >= 0 {
		return items[i], "", nil
	}
	id := raw
	if cut := strings.LastIndexByte(raw, '='); cut >= 0 {
		id, level = raw[:cut], raw[cut+1:]
		if level == "" {
			return nil, "", cli.Usagef("--select %s has no level after the =", raw)
		}
	}
	item, matches, ok := lookupByIDPrefixMin(items, id, minMemoryPrefix, idOf)
	if ok {
		return item, level, nil
	}
	// The name of the file alone is enough for a note in a folder.
	if len(matches) == 0 {
		matches = slices.DeleteFunc(slices.Clone(items), func(item *leapmuxv1.ImportableMemory) bool { return id == "" || filepath.Base(idOf(item)) != id })
		if len(matches) == 1 {
			return matches[0], level, nil
		}
	}
	if len(matches) == 0 {
		return nil, "", cli.Newf(cli.CodeNotFound, "the source has no item %q", id).WithHint("list its items: leave out --select")
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d items", id, len(matches)).WithHint("give the whole id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: idOf(match), Kind: "item", Title: match.GetTitle()})
	}
	return nil, "", e
}
