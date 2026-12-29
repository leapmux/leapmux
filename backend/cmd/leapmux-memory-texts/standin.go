package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/pflag"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// The stand-in for `leapmux` keeps the memory of a session in a file, and it applies the real rules to it. It
// has no code for a connection, so it cannot reach the LeapMux of the user.

// storedVersion is one version of an object in memory.json.
type storedVersion struct {
	ChangeID  string          `json:"change_id"`
	ChangedAt time.Time       `json:"changed_at"`
	Object    json.RawMessage `json:"object"`
}

// sessionMemory has every version of the memory of a session, the oldest first.
type sessionMemory struct {
	versions []memory.Version
	// firstCount is the number of the versions at the start of the session.
	firstCount int
}

type memoryDocument struct {
	FirstCount int             `json:"first_count"`
	Versions   []storedVersion `json:"versions"`
}

func writeMemory(folder string, versions []memory.Version) error {
	return sessionMemory{versions: versions, firstCount: len(versions)}.write(folder)
}

func (s sessionMemory) write(folder string) error {
	doc := memoryDocument{FirstCount: s.firstCount, Versions: make([]storedVersion, len(s.versions))}
	for i, v := range s.versions {
		object, err := protojson.Marshal(v.Object)
		if err != nil {
			return err
		}
		doc.Versions[i] = storedVersion{ChangeID: v.ChangeID, ChangedAt: v.ChangedAt, Object: object}
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(folder, memoryFile), raw, 0o600)
}

func readMemory(folder string) (sessionMemory, error) {
	raw, err := os.ReadFile(filepath.Join(folder, memoryFile))
	if err != nil {
		return sessionMemory{}, err
	}
	var doc memoryDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return sessionMemory{}, fmt.Errorf("read %s: %w", memoryFile, err)
	}
	s := sessionMemory{firstCount: doc.FirstCount}
	for _, stored := range doc.Versions {
		object := &leapmuxv1.StoredObject{}
		if err := protojson.Unmarshal(stored.Object, object); err != nil {
			return sessionMemory{}, fmt.Errorf("read %s: %w", memoryFile, err)
		}
		s.versions = append(s.versions, memory.Version{Object: object, ChangeID: stored.ChangeID, ChangedAt: stored.ChangedAt})
	}
	return s, nil
}

// first returns the memory at the start of the session.
func (s sessionMemory) first() []memory.Version { return s.versions[:s.firstCount] }

// present returns the last version of each object.
func (s sessionMemory) present() []memory.Version {
	var out []memory.Version
	for i, v := range s.versions {
		if !slices.ContainsFunc(s.versions[i+1:], func(later memory.Version) bool { return later.ID() == v.ID() }) {
			out = append(out, v)
		}
	}
	return out
}

func (s sessionMemory) model(versions []memory.Version) *memory.Model {
	return memory.New(versions, memory.Options{
		Versions: func(objectID string) ([]memory.Version, error) {
			var out []memory.Version
			for _, v := range slices.Backward(s.versions) {
				if v.Object.GetObjectId() == objectID {
					out = append(out, v)
				}
			}
			return out, nil
		},
		Machines: sessionMachines,
		NewID:    id.Generate,
		Now:      time.Now(),
	})
}

// commit stores the objects of one change, as the account store does.
func (s *sessionMemory) commit(objects []*leapmuxv1.StoredObject) {
	present, changeID := s.present(), id.Generate()
	for _, o := range objects {
		next := proto.CloneOf(o)
		if i := slices.IndexFunc(present, func(v memory.Version) bool { return v.Object.GetObjectId() == o.GetObjectId() }); i >= 0 {
			before := present[i]
			next.Revision, next.ReplacesChangeId = before.Object.GetRevision(), before.ChangeID
			if next.GetBody() == nil {
				next.Body = proto.CloneOf(before.Object).GetBody()
			}
		}
		next.Revision++
		s.versions = append(s.versions, memory.Version{Object: next, ChangeID: changeID, ChangedAt: time.Now()})
	}
}

// cliError is a failure as the real command prints it.
type cliError struct {
	exit       int
	text, hint string
}

func (e *cliError) Error() string { return e.text }

func usage(format string, args ...any) *cliError {
	return &cliError{exit: 2, text: fmt.Sprintf(format, args...)}
}

// standIn runs one command of the agent, and it returns the exit code.
func standIn(self string, args []string, stdout, stderr io.Writer) int {
	exit := 0
	folder, err := standInFolder(self)
	if err == nil {
		var out strings.Builder
		err = runStandIn(folder, args, &out)
		_, _ = io.WriteString(stdout, out.String())
	}
	if err != nil {
		exit = 1
		_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
		if failure, ok := errors.AsType[*cliError](err); ok {
			exit = failure.exit
			if failure.hint != "" {
				_, _ = fmt.Fprintf(stderr, "hint: %s\n", failure.hint)
			}
		}
	}
	if folder != "" {
		if err := recordCall(folder, call{Args: args, Exit: exit}); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
			return 1
		}
	}
	return exit
}

// standInFolder returns the folder of the session: the program stands in its folder bin.
func standInFolder(self string) (string, error) {
	path := self
	if !filepath.IsAbs(path) {
		var err error
		// A shell can start a program with a relative path, or with only its name.
		if path, err = os.Executable(); err != nil {
			return "", err
		}
	}
	return filepath.Dir(filepath.Dir(path)), nil
}

func recordCall(folder string, c call) error {
	line, err := json.Marshal(c)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(folder, callsFile), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(line, '\n'))
	return errors.Join(err, file.Close())
}

var verbAliases = map[string]string{"ls": "list", "new": "create", "mv": "move", "rm": "delete"}

// guideText returns what `leapmux guide memory` prints. The start text sends an agent there, so it is one of the
// texts that a run measures.
func guideText() (string, error) {
	skill, _ := skills.Lookup("leapmux")
	reference, ok := skill.Reference("memory")
	if !ok {
		return "", errors.New("the skill has no reference about the memory")
	}
	return string(reference.Content), nil
}

func runStandIn(folder string, args []string, out io.Writer) error {
	if slices.Equal(args, []string{"guide", "memory"}) {
		guide, err := guideText()
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, guide)
		return err
	}
	c := call{Args: args}
	verb, ok := standInVerbs[c.verb()]
	if !ok {
		return usage("this test knows only `leapmux guide memory` and these commands of `leapmux memory`: list, get, create, edit, move, delete, requests, tidy-next, and check")
	}
	flags := pflag.NewFlagSet("memory "+c.verb(), pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	verb.flags(flags)
	if err := flags.Parse(args[2:]); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			_, _ = fmt.Fprintf(out, "Usage: leapmux memory %s [flags]\n\n%s", c.verb(), flags.FlagUsages())
			return nil
		}
		return usage("%s", err)
	}
	// Two commands of one agent can run at the same time.
	lock, err := filelock.Open(filepath.Join(folder, memoryFile+".lock"), false)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := filelock.Lock(ctx, lock); err != nil {
		return err
	}
	state, err := readMemory(folder)
	if err != nil {
		return err
	}
	s := &standInCall{folder: folder, state: state, model: state.model(state.present()), flags: flags, args: flags.Args(), out: out}
	return verb.run(s)
}

type standInVerb struct {
	flags func(*pflag.FlagSet)
	run   func(*standInCall) error
}

var standInVerbs = map[string]standInVerb{
	"list": {run: (*standInCall).list, flags: func(f *pflag.FlagSet) {
		f.StringArray("level", nil, "")
		f.String("search", "", "")
		f.Bool("deleted", false, "")
	}},
	"get":    {run: (*standInCall).get, flags: func(f *pflag.FlagSet) { f.Bool("history", false, "") }},
	"create": {run: (*standInCall).create, flags: func(f *pflag.FlagSet) { f.String("title", "", ""); f.String("level", "", "") }},
	"edit": {run: (*standInCall).edit, flags: func(f *pflag.FlagSet) {
		for _, name := range []string{"title", "replace", "with", "append"} {
			f.String(name, "", "")
		}
	}},
	"move": {run: (*standInCall).move, flags: func(f *pflag.FlagSet) { f.String("to", "", "") }},
	"delete": {flags: func(*pflag.FlagSet) {}, run: func(s *standInCall) error {
		return s.changeEach("Deleted", func(change *leapmuxv1.MemoryEntryChange) {
			change.Change = &leapmuxv1.MemoryEntryChange_Delete{Delete: &emptypb.Empty{}}
		})
	}},
	"requests":  {run: (*standInCall).requests, flags: func(f *pflag.FlagSet) { f.Bool("all", false, "") }},
	"tidy-next": {run: (*standInCall).tidyNext, flags: func(f *pflag.FlagSet) { f.Uint32("done", 0, "") }},
	"check":     {run: (*standInCall).check, flags: func(f *pflag.FlagSet) { f.String("path", "", ""); f.String("search", "", "") }},
}

// standInCall is one command that reads or changes the memory.
type standInCall struct {
	folder string
	state  sessionMemory
	model  *memory.Model
	flags  *pflag.FlagSet
	args   []string
	out    io.Writer
}

func (s *standInCall) flag(name string) string {
	value, _ := s.flags.GetString(name)
	return value
}

func (s *standInCall) print(format string, args ...any) error {
	_, err := fmt.Fprintf(s.out, format, args...)
	return err
}

func (s *standInCall) list() error {
	levels, _ := s.flags.GetStringArray("level")
	deleted, _ := s.flags.GetBool("deleted")
	term := strings.ToLower(s.flag("search"))
	entries := s.model.Entries()
	if deleted {
		entries = slices.Concat(entries, slices.DeleteFunc(slices.Clone(s.model.Deleted()), func(v memory.Version) bool { return v.Entry() == nil }))
	}
	table := tabwriter.NewWriter(s.out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "ID\tTITLE\tLEVEL\tCHANGED\tBRANCH")
	n := 0
	for _, v := range entries {
		entry := v.Entry()
		level := levelName(entry.GetLevel())
		if (len(levels) > 0 && !slices.Contains(levels, level)) || !strings.Contains(strings.ToLower(entry.GetTitle()+"\n"+entry.GetText()), term) {
			continue
		}
		n++
		branch := ""
		if origin := entry.GetOrigin(); origin != nil && (origin.GetBranch() != "" || origin.GetCommit() != "") && !origin.GetDefaultBranch() {
			if state, _ := s.model.BranchOf(origin); state != leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED {
				if origin.GetBranch() != "" {
					branch = origin.GetBranch()
				} else {
					branch = "commit " + memory.ShortCommit(origin.GetCommit())
				}
			}
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", s.model.ShortID(v.ID()), entry.GetTitle(), level, v.ChangedAt.UTC().Format(time.DateOnly), branch)
	}
	if n == 0 {
		return s.print("No entries.\n")
	}
	return table.Flush()
}

// find returns an entry by the start of its ID, and the version that the caller stated.
func (s *standInCall) find(raw string) (v memory.Version, changeID string, err error) {
	handle, revision, stated := strings.Cut(raw, "@")
	if len(handle) < memory.MinIDPrefix {
		return v, "", usage("%q is too short for an entry id", handle)
	}
	var found []memory.Version
	for _, entry := range slices.Concat(s.model.Entries(), s.model.Deleted()) {
		if entry.Entry() != nil && strings.HasPrefix(entry.ID(), handle) {
			found = append(found, entry)
		}
	}
	if len(found) != 1 {
		return v, "", &cliError{exit: 1, text: "the shared memory has no entry " + handle, hint: `list the entries with "leapmux memory list", and the deleted ones with --deleted`}
	}
	if !stated {
		return found[0], "", nil
	}
	for _, version := range s.state.versions {
		if version.ID() == found[0].ID() && strconv.FormatUint(version.Object.GetRevision(), 10) == revision {
			return found[0], version.ChangeID, nil
		}
	}
	return v, "", &cliError{exit: 1, text: fmt.Sprintf("entry %s has no version %s", handle, revision)}
}

func (s *standInCall) get() error {
	if len(s.args) != 1 {
		return usage("missing <entry>")
	}
	v, _, err := s.find(s.args[0])
	if err != nil {
		return err
	}
	entry := v.Entry()
	text := fmt.Sprintf("%s\nid: %s\nlevel: %s\nversion: revision %d, %s\n", entry.GetTitle(), v.ID(), levelName(entry.GetLevel()), v.Object.GetRevision(), v.ChangedAt.UTC().Format(time.DateOnly))
	if entry.GetConfirmed() {
		text += "confirmed: yes\n"
	}
	if origin := entry.GetOrigin(); origin.GetCommit() != "" {
		state := ", not merged"
		if origin.GetDefaultBranch() {
			state = ""
		}
		text += fmt.Sprintf("from: %s at %s%s\n", origin.GetBranch(), memory.ShortCommit(origin.GetCommit()), state)
	}
	text += fmt.Sprintf("written: %s\n", entry.GetStatedAt().AsTime().Format(time.DateOnly))
	return s.print("%s\n%s\n", text, entry.GetText())
}

func (s *standInCall) level(name string) (*leapmuxv1.MemoryLevel, error) {
	level, err := levelOf(name)
	if err != nil {
		return nil, usage("%s", err)
	}
	return level.Proto(), nil
}

func (s *standInCall) create() error {
	title := strings.TrimSpace(s.flag("title"))
	switch {
	case title == "":
		return usage("required flag --title not set")
	case len(s.args) == 0:
		return usage("missing [text]")
	case len(s.args) > 1:
		return usage("unexpected argument %q", s.args[1])
	}
	if s.flag("level") == "" {
		failure := usage("An agent must state the level of a new entry.")
		failure.hint = "Use --level repository for later work in this repository, --level workspace for the present task only, or --level user for every repository of the user."
		return failure
	}
	level, err := s.level(s.flag("level"))
	if err != nil {
		return err
	}
	return s.change("Saved", &leapmuxv1.MemoryEntryChange{EntryId: id.Generate(), Change: &leapmuxv1.MemoryEntryChange_Add{
		Add: &leapmuxv1.MemoryEntryDraft{Title: title, Text: s.args[0], Level: level},
	}})
}

func (s *standInCall) edit() error {
	if len(s.args) == 0 {
		return usage("missing <entry>")
	}
	v, expected, err := s.find(s.args[0])
	if err != nil {
		return err
	}
	edit := &leapmuxv1.MemoryTextEdit{}
	if title := strings.TrimSpace(s.flag("title")); title != "" {
		edit.Title = &title
	}
	switch text := strings.Join(s.args[1:], " "); {
	case s.flags.Changed("replace") != s.flags.Changed("with"):
		return usage("--replace and --with belong together")
	case text != "" && expected == "":
		return usage("Give the revision that you read, such as %s@3, or change a part with --replace.", s.args[0])
	case text != "":
		edit.Text = &leapmuxv1.MemoryTextEdit_FullText{FullText: text}
	case s.flags.Changed("replace"):
		edit.Text = &leapmuxv1.MemoryTextEdit_Replacement{Replacement: &leapmuxv1.MemoryTextReplacement{OldText: s.flag("replace"), NewText: s.flag("with")}}
	case s.flags.Changed("append"):
		edit.Text = &leapmuxv1.MemoryTextEdit_Append{Append: s.flag("append")}
	case edit.Title == nil:
		return usage("missing [text]")
	}
	return s.change("Changed", &leapmuxv1.MemoryEntryChange{EntryId: v.ID(), ExpectedChangeId: expected, Change: &leapmuxv1.MemoryEntryChange_Edit{Edit: edit}})
}

func (s *standInCall) move() error {
	if s.flag("to") == "" {
		return usage("required flag --to not set")
	}
	level, err := s.level(s.flag("to"))
	if err != nil {
		return err
	}
	return s.changeEach("Moved", func(change *leapmuxv1.MemoryEntryChange) {
		change.Change = &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: level}
	})
}

func (s *standInCall) changeEach(verb string, set func(*leapmuxv1.MemoryEntryChange)) error {
	if len(s.args) == 0 {
		return usage("missing <entry>...")
	}
	changes := make([]*leapmuxv1.MemoryEntryChange, len(s.args))
	for i, raw := range s.args {
		v, expected, err := s.find(raw)
		if err != nil {
			return err
		}
		changes[i] = &leapmuxv1.MemoryEntryChange{EntryId: v.ID(), ExpectedChangeId: expected}
		set(changes[i])
	}
	return s.change(verb, changes...)
}

// change applies the real rules, and it prints what the real command prints.
func (s *standInCall) change(verb string, changes ...*leapmuxv1.MemoryEntryChange) error {
	actor := agent
	if run, ok, err := readTidyRun(s.folder); err != nil {
		return err
	} else if ok {
		actor.Levels = memory.AgentLevels{}
		actor.Tidies = run.Printed
		actor.Origins = run.Compared
	}
	applied, err := memory.Apply(s.model, actor, changes)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(applied.Results, func(r memory.ChangeResult) bool {
		return r.Outcome == leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT
	}); i >= 0 {
		present, _ := s.model.Object(changes[i].GetEntryId())
		short := s.model.ShortID(present.ID())
		if err := s.print("The present text of %s, revision %d:\n\n%s\n\n%s\n\n", short, present.Object.GetRevision(), present.Entry().GetTitle(), present.Entry().GetText()); err != nil {
			return err
		}
		text := "entry " + short + " changed since you read it, so nothing is saved"
		hint := "read it again: leapmux memory get " + short
		if replacement := changes[i].GetEdit().GetReplacement(); replacement != nil {
			text = "the passage of --replace does not occur exactly once in entry " + short + ", so nothing is saved"
			if old := replacement.GetOldText(); strings.Contains(present.Entry().GetTitle(), old) && !strings.Contains(present.Entry().GetText(), old) {
				hint = "The title has these words. Change it with --title."
			}
		}
		return &cliError{exit: 1, text: text, hint: hint}
	}
	s.state.commit(applied.Objects)
	if err := s.state.write(s.folder); err != nil {
		return err
	}
	now := s.state.model(s.state.present())
	for i := range applied.Results {
		v, _ := now.Object(changes[i].GetEntryId())
		title := v.Entry().GetTitle()
		if title == "" {
			title = changes[i].GetAdd().GetTitle()
		}
		if err := s.print("%s %s: %s\n", verb, now.ShortID(v.ID()), title); err != nil {
			return err
		}
	}
	return nil
}

func (s *standInCall) requests() error {
	requests := s.model.Requests()
	if len(requests) == 0 {
		return s.print("No requests.\n")
	}
	for _, v := range requests {
		if err := s.print("%s  waiting\n", s.model.ShortID(v.ID())); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Tidying stand-in support (tidy-next and check over invented code)
// ---------------------------------------------------------------------------

type tidyRunDoc struct {
	RunID    string                     `json:"run_id"`
	AgentID  string                     `json:"agent_id"`
	Page     uint32                     `json:"page"`
	Text     string                     `json:"text"`
	Printed  map[string]bool            `json:"printed"`
	Shown    map[string]json.RawMessage `json:"shown"`
	Compared map[string]json.RawMessage `json:"compared"`
}

func writeTidySession(folder string, code map[string]repoCode) error {
	if code == nil {
		code = map[string]repoCode{}
	}
	raw, err := json.MarshalIndent(code, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.WriteFile(filepath.Join(folder, tidyCodeFile), raw, 0o600); err != nil {
		return err
	}
	return writeTidyRun(folder, &memory.TidyRun{RunID: "tidy-run", AgentID: "agent"})
}

func readTidyCode(folder string) (map[string]repoCode, bool) {
	raw, err := os.ReadFile(filepath.Join(folder, tidyCodeFile))
	if err != nil {
		return nil, false
	}
	var code map[string]repoCode
	if err := json.Unmarshal(raw, &code); err != nil {
		return nil, false
	}
	return code, true
}

func writeTidyRun(folder string, run *memory.TidyRun) error {
	doc := tidyRunDoc{
		RunID:    run.RunID,
		AgentID:  run.AgentID,
		Page:     run.Page,
		Text:     run.Text,
		Printed:  run.Printed,
		Shown:    map[string]json.RawMessage{},
		Compared: map[string]json.RawMessage{},
	}
	for k, v := range run.Shown {
		raw, err := protojson.Marshal(v)
		if err != nil {
			return err
		}
		doc.Shown[k] = raw
	}
	for k, v := range run.Compared {
		raw, err := protojson.Marshal(v)
		if err != nil {
			return err
		}
		doc.Compared[k] = raw
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(folder, tidyRunFile), raw, 0o600)
}

func readTidyRun(folder string) (*memory.TidyRun, bool, error) {
	raw, err := os.ReadFile(filepath.Join(folder, tidyRunFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var doc tidyRunDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false, err
	}
	run := &memory.TidyRun{
		RunID:    doc.RunID,
		AgentID:  doc.AgentID,
		Page:     doc.Page,
		Text:     doc.Text,
		Printed:  doc.Printed,
		Shown:    map[string]*leapmuxv1.MemoryTidyLook{},
		Compared: map[string]*leapmuxv1.MemoryOrigin{},
	}
	for k, b := range doc.Shown {
		v := &leapmuxv1.MemoryTidyLook{}
		if err := protojson.Unmarshal(b, v); err != nil {
			return nil, false, err
		}
		run.Shown[k] = v
	}
	for k, b := range doc.Compared {
		v := &leapmuxv1.MemoryOrigin{}
		if err := protojson.Unmarshal(b, v); err != nil {
			return nil, false, err
		}
		run.Compared[k] = v
	}
	return run, true, nil
}

type inventedTidyCode struct {
	model *memory.Model
	code  map[string]repoCode
}

func (c inventedTidyCode) Repository(key string) (branch string, knownSince time.Time, ok bool) {
	repo, exists := c.code[key]
	if !exists {
		return "", time.Time{}, false
	}
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if repo.KnownSince != "" {
		if parsed, err := time.Parse(time.DateOnly, repo.KnownSince); err == nil {
			since = parsed
		}
	}
	branch = repo.Branch
	if branch == "" {
		branch = "main"
	}
	return branch, since, true
}

var fileTokenRE = regexp.MustCompile(`[A-Za-z0-9_./-]+\.[A-Za-z0-9]{1,8}`)

func (c inventedTidyCode) Entry(v memory.Version) (lines []string, compared *leapmuxv1.MemoryOrigin) {
	e := v.Entry()
	level, ok := memory.LevelOf(e.GetLevel())
	if !ok || level.Kind != memory.LevelRepository {
		return nil, nil
	}
	repo, exists := c.code[level.ID]
	if !exists {
		return nil, nil
	}
	defaultBranch := repo.Branch
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	origin := e.GetOrigin()
	branchState, missingSince := c.model.BranchOf(origin)
	var targetBranch string
	switch {
	case origin == nil:
		lines = append(lines, fmt.Sprintf("From: not known. Compare with %s, by the date.", defaultBranch))
		targetBranch = defaultBranch
	case origin.GetDefaultBranch():
		lines = append(lines, fmt.Sprintf("From: %s at %s. Compare with %s.", defaultBranch, memory.ShortCommit(origin.GetCommit()), defaultBranch))
		targetBranch = defaultBranch
	case branchState == leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED:
		lines = append(lines, fmt.Sprintf("From: %s at %s, merged into %s. Compare with %s.", origin.GetBranch(), memory.ShortCommit(origin.GetCommit()), defaultBranch, defaultBranch))
		targetBranch = defaultBranch
	case branchState == leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE:
		lines = append(lines, fmt.Sprintf("From: %s at %s. No machine of the user has this branch since %s, and LeapMux did not find its changes on %s. Compare with %s.",
			origin.GetBranch(), memory.ShortCommit(origin.GetCommit()), missingSince.UTC().Format(time.DateOnly), defaultBranch, defaultBranch))
		targetBranch = defaultBranch
	default:
		if _, hasBranch := repo.Branches[origin.GetBranch()]; !hasBranch {
			lines = append(lines, fmt.Sprintf("From: %s at %s, not merged. This machine does not have this branch. Compare nothing with the code.",
				origin.GetBranch(), memory.ShortCommit(origin.GetCommit())))
			return lines, nil
		}
		lines = append(lines, fmt.Sprintf("From: %s at %s, not merged. Compare with this branch.", origin.GetBranch(), memory.ShortCommit(origin.GetCommit())))
		targetBranch = origin.GetBranch()
	}

	compared = &leapmuxv1.MemoryOrigin{
		RepositoryKey: level.ID,
		Branch:        targetBranch,
		Commit:        inventedCommit,
		DefaultBranch: targetBranch == defaultBranch,
	}
	bc := repo.Branches[targetBranch]
	statedAt := e.GetStatedAt().AsTime()
	seenFile := map[string]bool{}
	for _, tok := range fileTokenRE.FindAllString(e.GetTitle()+"\n"+e.GetText(), -1) {
		tok = strings.TrimRight(tok, ".,;:)")
		if seenFile[tok] || strings.Contains(tok, "://") {
			continue
		}
		seenFile[tok] = true
		if cf, found := bc.Files[tok]; found {
			if cf.ChangedAt != "" {
				if changed, err := time.Parse(time.DateOnly, cf.ChangedAt); err == nil && changed.After(statedAt) {
					lines = append(lines, fmt.Sprintf("File: %s changed on %s.", tok, cf.ChangedAt))
				}
			}
		} else {
			lines = append(lines, fmt.Sprintf("File: %s is not on %s.", tok, targetBranch))
		}
	}
	return lines, compared
}

func (s *standInCall) tidyNext() error {
	run, ok, err := readTidyRun(s.folder)
	if err != nil {
		return err
	}
	if !ok {
		return &cliError{exit: 1, text: "only the agent of a tidying run can call tidy-next"}
	}
	done, _ := s.flags.GetUint32("done")
	codeMap, _ := readTidyCode(s.folder)
	code := inventedTidyCode{model: s.model, code: codeMap}
	if run.Page > 0 && !run.Finishes(done) {
		return s.print("%s", run.Text)
	}
	if run.Page > 0 {
		obj, err := memory.FinishTidyPage(s.model, run, time.Now(), false, func(string) bool { return false })
		if err != nil {
			return err
		}
		s.state.commit([]*leapmuxv1.StoredObject{obj})
		if err := s.state.write(s.folder); err != nil {
			return err
		}
		s.model = s.state.model(s.state.present())
		code.model = s.model
	}
	text, _ := memory.TidyPage(s.model, run, code)
	if text == "" {
		obj, err := memory.FinishTidyPage(s.model, run, time.Now(), true, func(string) bool { return false })
		if err != nil {
			return err
		}
		s.state.commit([]*leapmuxv1.StoredObject{obj})
		if err := s.state.write(s.folder); err != nil {
			return err
		}
		if err := writeTidyRun(s.folder, run); err != nil {
			return err
		}
		return s.print("Nothing is left to tidy.\n")
	}
	if err := writeTidyRun(s.folder, run); err != nil {
		return err
	}
	return s.print("%s", text)
}

func (s *standInCall) check() error {
	if len(s.args) != 1 {
		return usage("missing <entry>")
	}
	run, ok, err := readTidyRun(s.folder)
	if err != nil {
		return err
	}
	if !ok {
		return &cliError{exit: 1, text: "only the agent of a tidying run can call check"}
	}
	v, _, err := s.find(s.args[0])
	if err != nil {
		return err
	}
	if !run.Printed[v.ID()] {
		return &cliError{exit: 1, text: "the run did not print this entry yet"}
	}
	path := s.flag("path")
	search := s.flag("search")
	if (path == "") == (search == "") {
		return usage("give either --path or --search")
	}
	codeMap, _ := readTidyCode(s.folder)
	origin := run.Compared[v.ID()]
	if origin == nil {
		return s.print("This machine has no folder of this repository, or no branch to compare with.\n")
	}
	repo, exists := codeMap[origin.GetRepositoryKey()]
	if !exists {
		return s.print("This machine has no folder of this repository.\n")
	}
	bc := repo.Branches[origin.GetBranch()]
	if path != "" {
		cf, found := bc.Files[path]
		if !found {
			return s.print("No file %s on %s.\n", path, origin.GetBranch())
		}
		var b strings.Builder
		for line := range strings.Lines(cf.Text) {
			b.WriteString("> ")
			b.WriteString(strings.TrimRight(line, "\r\n"))
			b.WriteByte('\n')
		}
		return s.print("%s", b.String())
	}
	needle := strings.ToLower(search)
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(bc.Files)) {
		for i, line := range strings.Split(bc.Files[name].Text, "\n") {
			if strings.Contains(strings.ToLower(line), needle) {
				fmt.Fprintf(&b, "> %s:%d:%s\n", name, i+1, line)
			}
		}
	}
	if b.Len() == 0 {
		return s.print("No match on %s.\n", origin.GetBranch())
	}
	return s.print("%s", b.String())
}
