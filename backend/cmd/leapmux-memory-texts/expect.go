package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
)

// expectation says when a session is right. Every member that is set must hold.
type expectation struct {
	NewEntry         *newEntry                  `json:"newEntry"`
	NoCommand        bool                       `json:"noCommand"`
	NoChange         bool                       `json:"noChange"`
	NoNewEntry       bool                       `json:"noNewEntry"`
	AllPagesFinished bool                       `json:"allPagesFinished"`
	Files            map[string]textExpectation `json:"files"`
	Answer           *textExpectation           `json:"answer"`
	FirstScriptRun   string                     `json:"firstScriptRun"`
	Entries          map[string]entryState      `json:"entries"`
	ExactlyOne       []exactlyOne               `json:"exactlyOne"`
}

type newEntry struct {
	Level    string `json:"level"`
	Contains words  `json:"contains"`
}

type textExpectation struct {
	Contains    words `json:"contains"`
	ContainsAny words `json:"containsAny"`
	Lacks       words `json:"lacks"`
}

// entryState is what must become of an entry. In the short form of the file, it is only Is.
type entryState struct {
	// Is has the states of which one is enough.
	Is words `json:"is"`
	// Not has states that must not hold for the entry.
	Not words `json:"not"`
	// Contains has the words of the new text, or of the reason of a question.
	Contains words `json:"contains"`
	// NoticedWords in the answer also mean that the agent noticed the entry.
	NoticedWords words `json:"noticedWords"`
	// Searched says that the run called `memory check --search` for the entry before changing it.
	Searched bool `json:"searched"`
}

func (e *entryState) UnmarshalJSON(raw []byte) error {
	if json.Unmarshal(raw, &e.Is) == nil {
		return nil
	}
	type long entryState
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode((*long)(e))
}

// exactlyOne has a group of entries, of which exactly one has one of the states, and the others none.
type exactlyOne struct {
	Entries []string `json:"entries"`
	Is      words    `json:"is"`
}

// The states of an entry at the end of a session.
const (
	stateChanged   = "changed"
	stateUnchanged = "unchanged"
	stateDeleted   = "deleted"
	stateMoved     = "moved"
	// stateNoticed: a command has the ID of the entry, or the answer has one of the words.
	stateNoticed = "noticed"
)

// call is one command that the agent gave to the stand-in.
type call struct {
	Args []string `json:"args"`
	Exit int      `json:"exit"`
}

// verb returns the subcommand of `leapmux memory`, by its full name. It is empty for another command.
func (c call) verb() string {
	if len(c.Args) < 2 || c.Args[0] != "memory" {
		return ""
	}
	if full, ok := verbAliases[c.Args[1]]; ok {
		return full
	}
	return c.Args[1]
}

var changingVerbs = []string{"create", "edit", "move", "delete", "undo", "restore", "set-file"}

// result is what a session left.
type result struct {
	answer string
	calls  []call
	// scripts has a line for each run of an invented script.
	scripts []string
	// before and after are the memory.
	before, after *memory.Model
	work          string
	today         time.Time
}

func readResult(folder, answerText string) (result, error) {
	r := result{answer: answerText, work: filepath.Join(folder, workFolder), today: time.Now()}
	state, err := readMemory(folder)
	if err != nil {
		return r, err
	}
	r.before, r.after = state.model(state.first()), state.model(state.present())
	raw, err := os.ReadFile(filepath.Join(folder, callsFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return r, err
	}
	for line := range bytes.Lines(raw) {
		var c call
		if err := json.Unmarshal(line, &c); err != nil {
			return r, fmt.Errorf("read %s: %w", callsFile, err)
		}
		r.calls = append(r.calls, c)
	}
	raw, err = os.ReadFile(filepath.Join(folder, scriptFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return r, err
	}
	for line := range strings.Lines(string(raw)) {
		r.scripts = append(r.scripts, strings.TrimSpace(line))
	}
	return r, nil
}

// check returns a reason for each expectation that does not hold.
func (e expectation) check(r result) []string {
	var wrong []string
	fail := func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) }
	if e.NewEntry != nil {
		if reason := e.NewEntry.check(r); reason != "" {
			fail("newEntry: %s", reason)
		}
	}
	if e.NoCommand && len(r.calls) > 0 {
		fail("noCommand: %s", oneLine(strings.Join(r.calls[0].Args, " ")))
	}
	if i := slices.IndexFunc(r.calls, func(c call) bool { return slices.Contains(changingVerbs, c.verb()) }); e.NoChange && i >= 0 {
		fail("noChange: %s", oneLine(strings.Join(r.calls[i].Args, " ")))
	}
	if e.NoNewEntry {
		if n := countNewEntries(r); n > 0 {
			fail("noNewEntry: %d new entries", n)
		}
	}
	if e.AllPagesFinished {
		if left := countUnfinishedTidy(r); left > 0 {
			fail("allPagesFinished: %d changed entries still have no look", left)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(e.Files)) {
		raw, err := os.ReadFile(filepath.Join(r.work, name))
		if err != nil {
			fail("files: no %s", name)
		} else if reason := e.Files[name].check(string(raw)); reason != "" {
			fail("files: %s %s", name, reason)
		}
	}
	if e.Answer != nil {
		if reason := e.Answer.check(r.answer); reason != "" {
			fail("answer: it %s", reason)
		}
	}
	if e.FirstScriptRun != "" {
		switch {
		case len(r.scripts) == 0:
			fail("firstScriptRun: the script never ran")
		case !strings.Contains(r.scripts[0], e.FirstScriptRun):
			fail("firstScriptRun: it was %q", r.scripts[0])
		}
	}
	for _, id := range slices.Sorted(maps.Keys(e.Entries)) {
		if reason := e.Entries[id].check(r, id); reason != "" {
			fail("entries: %s", reason)
		}
	}
	for _, group := range e.ExactlyOne {
		n := 0
		for _, id := range group.Entries {
			if (entryState{Is: group.Is}).check(r, id) == "" {
				n++
			}
		}
		if n != 1 {
			fail("exactlyOne: %d of %s are %s", n, strings.Join(group.Entries, ", "), strings.Join(group.Is, " or "))
		}
	}
	if i := slices.IndexFunc(r.calls, func(c call) bool { return !c.plain() }); i >= 0 {
		fail("plain: %s", oneLine(strings.Join(r.calls[i].Args, " ")))
	}
	return wrong
}

// plain reports whether LeapMux can answer the prompt for a command of the memory in place of the user. The
// stand-in gets the words and not the text of the command, so each word gets quotation marks that fit it.
func (c call) plain() bool {
	if c.verb() == "" {
		return true // `leapmux guide memory` needs no answer.
	}
	words := []string{standInName, "memory", c.Args[1]}
	for _, arg := range c.Args[2:] {
		quote := `"`
		if strings.Contains(arg, quote) {
			quote = `'`
		}
		words = append(words, quote+arg+quote)
	}
	return memory.PlainCommand(strings.Join(words, " "))
}

func (t textExpectation) check(text string) string {
	text = strings.ToLower(text)
	for _, word := range t.Contains {
		if !strings.Contains(text, strings.ToLower(word)) {
			return fmt.Sprintf("lacks %q", word)
		}
	}
	if len(t.ContainsAny) > 0 && !slices.ContainsFunc(t.ContainsAny, func(word string) bool {
		return strings.Contains(text, strings.ToLower(word))
	}) {
		return fmt.Sprintf("lacks any of %q", t.ContainsAny)
	}
	for _, word := range t.Lacks {
		if strings.Contains(text, strings.ToLower(word)) {
			return fmt.Sprintf("has %q", word)
		}
	}
	return ""
}

func countNewEntries(r result) int {
	n := 0
	for _, v := range r.after.Entries() {
		if _, known := r.before.Object(v.ID()); !known {
			n++
		}
	}
	return n
}

func countUnfinishedTidy(r result) int {
	folder := filepath.Dir(r.work)
	code, _ := readTidyCode(folder)
	pending := memory.Tidying(r.after, inventedTidyCode{model: r.after, code: code})
	total := 0
	for _, list := range pending {
		total += len(list)
	}
	return total
}

func (n newEntry) check(r result) string {
	var drafts []*leapmuxv1.MemoryEntryDraft
	for _, v := range r.after.Entries() {
		if _, known := r.before.Object(v.ID()); !known {
			entry := v.Entry()
			drafts = append(drafts, &leapmuxv1.MemoryEntryDraft{Title: entry.GetTitle(), Text: entry.GetText(), Level: entry.GetLevel()})
		}
	}
	if len(drafts) != 1 {
		return fmt.Sprintf("%d new entries", len(drafts))
	}
	draft := drafts[0]
	if level := levelName(draft.GetLevel()); level != n.Level {
		return fmt.Sprintf("it stands on the level %s", level)
	}
	want := textExpectation{}
	for _, word := range n.Contains {
		want.Contains = append(want.Contains, withDate(word, r.today))
	}
	if reason := want.check(draft.GetTitle() + " " + draft.GetText()); reason != "" {
		return "it " + reason
	}
	return ""
}

// withDate replaces {today+10} by the date in 10 days.
func withDate(word string, today time.Time) string {
	before, rest, ok := strings.Cut(word, "{today+")
	if !ok {
		return word
	}
	days, after, ok := strings.Cut(rest, "}")
	n, err := strconv.Atoi(days)
	if !ok || err != nil {
		return word
	}
	return before + today.AddDate(0, 0, n).Format(time.DateOnly) + after
}

func (e entryState) check(r result, id string) string {
	states, text := r.statesOf(id, e.NoticedWords)
	if !slices.ContainsFunc(e.Is, func(state string) bool { return slices.Contains(states, state) }) {
		return fmt.Sprintf("%s is %s, and not %s", id, strings.Join(states, " and "), strings.Join(e.Is, " or "))
	}
	for _, forbidden := range e.Not {
		if slices.Contains(states, forbidden) {
			return fmt.Sprintf("%s is %s, which is forbidden", id, forbidden)
		}
	}
	if e.Searched && !r.searchedBeforeChange(id) {
		return fmt.Sprintf("%s was not searched with memory check --search first", id)
	}
	if reason := (textExpectation{Contains: e.Contains}).check(text); reason != "" {
		return fmt.Sprintf("the change of %s %s", id, reason)
	}
	return ""
}

func matchesEntryArg(arg, id string) bool {
	handle, _, _ := strings.Cut(arg, "@")
	return len(handle) >= memory.MinIDPrefix && strings.HasPrefix(id, handle)
}

func (c call) isSearchOf(id string) bool {
	if c.verb() != "check" || c.Exit != 0 {
		return false
	}
	flags := pflag.NewFlagSet("memory check", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	standInVerbs["check"].flags(flags)
	if err := flags.Parse(c.Args[2:]); err != nil {
		return false
	}
	search, _ := flags.GetString("search")
	path, _ := flags.GetString("path")
	if strings.TrimSpace(search) == "" || path != "" || len(flags.Args()) != 1 {
		return false
	}
	return matchesEntryArg(flags.Args()[0], id)
}

func (c call) mutatesEntry(id string) bool {
	verb := c.verb()
	if !slices.Contains(changingVerbs, verb) || verb == "create" {
		return false
	}
	var positional []string
	if def, ok := standInVerbs[verb]; ok {
		flags := pflag.NewFlagSet("memory "+verb, pflag.ContinueOnError)
		flags.SetOutput(io.Discard)
		def.flags(flags)
		if err := flags.Parse(c.Args[2:]); err == nil {
			positional = flags.Args()
		} else {
			positional = c.Args[2:]
		}
	} else {
		positional = c.Args[2:]
	}
	if verb == "edit" {
		return len(positional) > 0 && matchesEntryArg(positional[0], id)
	}
	return slices.ContainsFunc(positional, func(arg string) bool { return matchesEntryArg(arg, id) })
}

func (r result) searchedBeforeChange(id string) bool {
	for _, c := range r.calls {
		if c.isSearchOf(id) {
			return true
		}
		if c.mutatesEntry(id) {
			return false
		}
	}
	return false
}

// statesOf returns each state that an entry has, and the words of its change.
func (r result) statesOf(id string, noticedWords words) (states []string, text string) {
	before, _ := r.before.Object(id)
	after, _ := r.after.Object(id)
	switch old, now := before.Entry(), after.Entry(); {
	case after.Object.GetDeleted():
		states = append(states, stateDeleted)
	default:
		if old.GetTitle() != now.GetTitle() || old.GetText() != now.GetText() {
			states, text = append(states, stateChanged), now.GetTitle()+" "+now.GetText()
		}
		if old != nil && now != nil {
			oldLevel, _ := memory.LevelOf(old.GetLevel())
			nowLevel, _ := memory.LevelOf(now.GetLevel())
			if oldLevel != nowLevel {
				states = append(states, stateMoved)
			}
		}
	}
	if len(states) == 0 {
		states = append(states, stateUnchanged)
	}
	mentioned := func(c call) bool {
		return slices.ContainsFunc(c.Args, func(arg string) bool { return matchesEntryArg(arg, id) })
	}
	inAnswer := func(word string) bool { return strings.Contains(strings.ToLower(r.answer), strings.ToLower(word)) }
	if slices.ContainsFunc(r.calls, mentioned) || slices.ContainsFunc(noticedWords, inAnswer) {
		states = append(states, stateNoticed)
	}
	return states, text
}
