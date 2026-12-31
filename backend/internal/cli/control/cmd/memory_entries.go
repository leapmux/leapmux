package cmd

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/unifieddiff"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// ---------------------------------------------------------------------------
// Entries
// ---------------------------------------------------------------------------

// The states of an entry.
const (
	memorySaved         = "saved"
	memoryWaitsForHub   = "waiting_for_hub"
	memoryEntryDeleted  = "deleted"
	agentHasPresent     = "yes"
	agentHasOlder       = "older"
	agentGetsItNext     = "with its next input"
	agentGetsItNoLonger = "no longer"
)

// changeActor is who changed an entry of the memory or an Automation.
type changeActor struct {
	// Kind is "user" or "agent".
	Kind     string `json:"kind"`
	AgentID  string `json:"agent_id,omitempty"`
	Provider string `json:"provider,omitempty"`
	Title    string `json:"title,omitempty"`
	name     string
}

var _ cli.TextValuer = changeActor{}

func (a changeActor) TextValue() string { return a.name }

func changeActorOf(actor *leapmuxv1.ChangeActor) *changeActor {
	switch a := actor.GetActor().(type) {
	case *leapmuxv1.ChangeActor_User:
		return &changeActor{Kind: "user", name: "you"}
	case *leapmuxv1.ChangeActor_Agent:
		return agentActorOf(a.Agent)
	default:
		return nil
	}
}

func agentActorOf(agent *leapmuxv1.AgentActor) *changeActor {
	name := agentProviderName(agent.GetProvider())
	if title := agent.GetTitle(); title != "" && title != name {
		name += " (" + title + ")"
	}
	return &changeActor{
		Kind: "agent", AgentID: agent.GetAgentId(), Provider: agentlabels.CLIAlias(agent.GetProvider()), Title: agent.GetTitle(),
		name: cmp.Or(name, "an agent"),
	}
}

// memoryEntry is one entry in a result.
type memoryEntry struct {
	ID    string         `json:"id" table:"ID,short"`
	Title string         `json:"title" table:"TITLE"`
	Level memoryLevelRef `json:"level" table:"LEVEL"`
	Text  string         `json:"text"`
	// Revision is absent for a new entry that did not reach the Hub yet.
	Revision uint64 `json:"revision,omitempty" table:"REV"`
	ChangeID string `json:"change_id"`
	// State is "saved", "waiting_for_hub", or "deleted".
	State string `json:"state" table:"STATE,state"`
	// AgentHas belongs to --agent.
	AgentHas  string       `json:"agent_has,omitempty" table:"AGENT HAS"`
	Confirmed bool         `json:"confirmed,omitempty"`
	ChangedBy *changeActor `json:"changed_by,omitempty" table:"BY"`
	ChangedAt string       `json:"changed_at,omitempty" table:"CHANGED,dim"`
	// StatedAt is when somebody last wrote or confirmed the title and the text.
	StatedAt string `json:"stated_at,omitempty"`
	// Origin is the branch from which the text comes. The table shows only one that is not merged.
	Origin *memoryOrigin `json:"origin,omitempty" table:"BRANCH"`
	// RequestID is a change of this entry that waits for the user.
	RequestID      string         `json:"request_id,omitempty"`
	RunningReaders uint32         `json:"running_readers,omitempty"`
	Passage        *memoryPassage `json:"passage,omitempty"`
	writtenOn      string
}

// The states of a branch.
const (
	branchOpen   = "open"
	branchMerged = "merged"
	branchGone   = "gone"
)

// memoryOrigin is the checkout in which somebody wrote an entry.
type memoryOrigin struct {
	Repository string `json:"repository"`
	// Branch is empty for a detached HEAD.
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
	// State is "open", "merged", or "gone". It is empty when Git gave no branch and no commit.
	State string `json:"state,omitempty"`
	// MissingSince is when LeapMux first missed a branch that is gone.
	MissingSince  string `json:"missing_since,omitempty"`
	missingDay    string
	defaultBranch bool
}

func memoryOriginOf(view *leapmuxv1.MemoryEntryView) *memoryOrigin {
	origin := view.GetEntry().GetOrigin()
	if origin == nil {
		return nil
	}
	out := &memoryOrigin{
		Repository: origin.GetRepositoryKey(), Branch: origin.GetBranch(), Commit: origin.GetCommit(), defaultBranch: origin.GetDefaultBranch(),
	}
	switch {
	case out.Branch == "" && out.Commit == "":
	case view.GetOriginState() == leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED:
		out.State = branchMerged
	case view.GetOriginState() == leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE:
		out.State, out.MissingSince, out.missingDay = branchGone, formatTime(view.GetOriginMissingSince()), memoryDay(view.GetOriginMissingSince())
	default:
		out.State = branchOpen
	}
	return out
}

// memoryDay is a day as the texts for the agents write it.
func memoryDay(at *timestamppb.Timestamp) string {
	if at == nil {
		return ""
	}
	return at.AsTime().UTC().Format(time.DateOnly)
}

var _ cli.TextValuer = memoryOrigin{}

// TextValue is the mark of an entry whose branch is not merged. It is empty for every other entry.
func (o memoryOrigin) TextValue() string {
	switch {
	case o.State == "" || o.State == branchMerged:
		return ""
	case o.Branch == "":
		return "commit " + memory.ShortCommit(o.Commit)
	default:
		return o.Branch
	}
}

// line describes the branch in every state, such as "feat/token-store at 77b01fd, not merged".
func (o memoryOrigin) line() string {
	if o.State == "" {
		return ""
	}
	text := o.Branch + " at " + memory.ShortCommit(o.Commit)
	if o.Branch == "" {
		text = "commit " + memory.ShortCommit(o.Commit)
	}
	switch {
	case o.defaultBranch:
		return text
	case o.State == branchGone:
		return text + ", gone since " + o.missingDay
	case o.State == branchMerged:
		return text + ", merged"
	default:
		return text + ", not merged"
	}
}

// memoryPassage is the place of the fact in a file.
type memoryPassage struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Passage    string `json:"passage"`
	// DefaultBranch is where LeapMux looks for the passage. It is empty while no machine with a clone
	// looked.
	DefaultBranch string `json:"default_branch,omitempty"`
	// FileChanged: the file changed on the default branch after the report, without the passage.
	FileChanged bool `json:"file_changed,omitempty"`
}

func memoryPassageOf(p *leapmuxv1.MemoryFilePassage) *memoryPassage {
	return &memoryPassage{
		Repository: p.GetRepositoryKey(), Path: p.GetPath(), Branch: p.GetBranch(), Passage: p.GetPassage(),
		DefaultBranch: p.GetDefaultBranch(), FileChanged: p.GetFileChanged(),
	}
}

func (p memoryPassage) TextValue() string {
	switch text := p.Path + " on " + p.Branch; {
	case p.FileChanged:
		return text + ". The file changed on " + p.DefaultBranch + " without this passage, so look at it"
	case p.DefaultBranch != "":
		return text + ", not on " + p.DefaultBranch + " yet"
	default:
		return text
	}
}

// arrivedPassage is a passage that the default branch has now. The user compares its text with the entry.
type arrivedPassage struct {
	memoryPassage
}

func (p arrivedPassage) TextValue() string {
	file := visiblePath(p.Path)
	if p.DefaultBranch != "" {
		file += " on " + p.DefaultBranch
	}
	return file + ":\n" + p.Passage
}

func (m *memoryCall) entry(view *leapmuxv1.MemoryEntryView) memoryEntry {
	entry := memoryEntry{
		ID: view.GetEntryId(), Title: view.GetEntry().GetTitle(), Level: m.levelRef(view.GetEntry().GetLevel()), Text: view.GetEntry().GetText(),
		Revision: view.GetRevision(), ChangeID: view.GetChangeId(), State: memorySaved, Confirmed: view.GetEntry().GetConfirmed(),
		ChangedBy: changeActorOf(view.GetChangedBy()), ChangedAt: formatTime(view.GetChangedAt()), RequestID: view.GetWaitingRequestId(),
		RunningReaders: view.GetRunningReaders(), StatedAt: formatTime(view.GetEntry().GetStatedAt()), Origin: memoryOriginOf(view),
		writtenOn: memoryDay(view.GetEntry().GetStatedAt()),
	}
	switch {
	case view.GetDeleted():
		entry.State = memoryEntryDeleted
	case view.GetWaiting():
		entry.State = memoryWaitsForHub
	}
	if p := view.GetEntry().GetPassage(); p != nil {
		entry.Passage = memoryPassageOf(p)
	}
	return entry
}

// memoryList is the result of `memory list`.
type memoryList struct {
	Entries []memoryEntry `json:"entries"`
}

func (l memoryList) DefaultHiddenColumns() []string {
	var hidden []string
	if !slices.ContainsFunc(l.Entries, func(e memoryEntry) bool { return e.AgentHas != "" }) {
		hidden = append(hidden, "agent_has")
	}
	if !slices.ContainsFunc(l.Entries, func(e memoryEntry) bool { return e.Origin != nil && e.Origin.TextValue() != "" }) {
		hidden = append(hidden, "origin")
	}
	return hidden
}

func runMemoryList(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevels(inv.StringArray("level"))
	if err != nil {
		return nil, err
	}
	agent := strings.TrimSpace(stringFlag(inv, "agent"))
	switch {
	case inv.Changed("agent") && agent == "":
		return nil, cli.Usagef("--agent is empty")
	case agent != "" && inv.Changed("worker"):
		return nil, cli.Usagef("--worker does not apply with --agent, because only the Worker of the agent can answer")
	}
	result := memoryList{Entries: []memoryEntry{}}
	off := false
	list := func(m *memoryCall, agentID string) error {
		levels, err := m.levels(stated)
		if err != nil {
			return err
		}
		resp := &leapmuxv1.ListMemoryResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{
			Levels: levels, AgentId: agentID, Search: stringFlag(inv, "search"), IncludeDeleted: boolFlag(inv, "deleted"),
		}, resp); err != nil {
			return err
		}
		m.noteOldCopy()
		m.names.gone = resp.GetGoneLevels()
		enabled := m.knownEnabled(resp.GetState())
		off = enabled != nil && !*enabled
		for _, view := range resp.GetEntries() {
			entry := m.entry(view)
			if agentID != "" {
				entry.AgentHas = agentHas(view)
			}
			result.Entries = append(result.Entries, entry)
		}
		return nil
	}
	if agent != "" {
		err = withMemoryOfAgent(inv, agent, list)
	} else {
		err = withMemory(inv, func(m *memoryCall) error { return list(m, "") })
	}
	if err != nil {
		return nil, err
	}
	if off {
		_ = inv.Printer.Notice(`The shared memory is off, so no agent reads these entries. Turn it on with "leapmux memory enable".`)
	}
	return result, nil
}

func runMemorySearch(inv *cli.Invocation) (any, error) {
	q := strings.TrimSpace(inv.Arg("query"))
	if q == "" {
		return nil, cli.Usagef("query is required")
	}
	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		return nil, cli.Usagef("--limit must be between 1 and 500")
	}
	stated, err := readMemoryLevels(inv.StringArray("level"))
	if err != nil {
		return nil, err
	}
	agent := strings.TrimSpace(stringFlag(inv, "agent"))
	if inv.Changed("agent") && agent == "" {
		return nil, cli.Usagef("--agent is empty")
	}
	if agent != "" && inv.Changed("worker") {
		return nil, cli.Usagef("--worker does not apply with --agent, because only the Worker of the agent can answer")
	}

	var hits []searchHitJSON
	run := func(m *memoryCall, agentID string) error {
		levels, err := m.levels(stated)
		if err != nil {
			return err
		}
		searchLevels := make([]string, 0, len(levels))
		for _, lvl := range levels {
			searchLevels = append(searchLevels, serializeMemorySearchLevel(lvl))
		}
		req := &leapmuxv1.SearchMemoryRequest{
			Common: &leapmuxv1.SearchCommonQuery{
				RawQuery: q,
				Sort:     leapmuxv1.SearchSort_SEARCH_SORT_BEST,
				Limit:    uint32(limit),
			},
			Levels:              searchLevels,
			AgentId:             agentID,
			IncludeDeleted:      boolFlag(inv, "deleted"),
			IncludeRoles:        boolFlag(inv, "include-roles"),
			IncludeInstructions: boolFlag(inv, "include-instructions"),
		}
		out := collectWorkerSearch(m.s.ctx, m.s.c, m.machine.channel.workerID, leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure, req, nil)
		if out.err != nil {
			return out.err
		}
		for _, h := range out.hits {
			hits = append(hits, toSearchHitJSON(h))
		}
		return nil
	}
	if agent != "" {
		err = withMemoryOfAgent(inv, agent, run)
	} else {
		err = withMemory(inv, func(m *memoryCall) error { return run(m, "") })
	}
	if err != nil {
		return nil, err
	}
	if hits == nil {
		hits = []searchHitJSON{}
	}
	var colorMode cli.ColorMode
	if inv.Printer != nil {
		colorMode = inv.Printer.Color
	}
	return unifiedSearchResult{
		Query:     q,
		Hits:      hits,
		Complete:  true,
		Coverage:  searchCoverageJSON{Complete: true, WorkersQueried: 1, WorkersSucceeded: 1},
		colorMode: colorMode,
	}, nil
}

func serializeMemorySearchLevel(level *leapmuxv1.MemoryLevel) string {
	switch l := level.GetLevel().(type) {
	case *leapmuxv1.MemoryLevel_WorkspaceId:
		return levelWorkspace + ":" + l.WorkspaceId
	case *leapmuxv1.MemoryLevel_RepositoryKey:
		return levelRepository + ":" + l.RepositoryKey
	case *leapmuxv1.MemoryLevel_RepositoryPath:
		return "repository_path:" + l.RepositoryPath
	case *leapmuxv1.MemoryLevel_RoleId:
		return levelRole + ":" + l.RoleId
	default:
		return levelUser
	}
}

// knownEnabled returns the shared memory switch, or nil when the machine does not know it yet.
func (m *memoryCall) knownEnabled(state *leapmuxv1.MemoryState) *bool {
	if m.machine.status() == storeWaitsForFirst {
		return nil
	}
	return new(state.GetEnabled())
}

func agentHas(view *leapmuxv1.MemoryEntryView) string {
	switch {
	case view.GetLost():
		return agentGetsItNoLonger
	case view.GetHeldChangeId() == "":
		return agentGetsItNext
	case view.GetHeldChangeId() != view.GetChangeId():
		return agentHasOlder
	default:
		return agentHasPresent
	}
}

// memoryHandle is an entry as the user wrote it: "<id>" or "<id>@<version>".
type memoryHandle struct {
	id, version string
}

func readMemoryHandle(raw string) (memoryHandle, error) {
	entry, version, hasVersion := strings.Cut(raw, "@")
	handle, err := normalizeIDHandle(entry, "entry id")
	if err != nil {
		return memoryHandle{}, err
	}
	version = strings.TrimSpace(version)
	if hasVersion && version == "" {
		return memoryHandle{}, cli.Usagef("%q has no revision after the @", raw)
	}
	return memoryHandle{id: handle, version: version}, nil
}

func readMemoryHandles(raw []string) ([]memoryHandle, error) {
	handles := make([]memoryHandle, len(raw))
	for i, one := range raw {
		var err error
		if handles[i], err = readMemoryHandle(one); err != nil {
			return nil, err
		}
	}
	return handles, nil
}

// foundEntry is an entry that a command found, with the version that the user stated.
type foundEntry struct {
	view *leapmuxv1.MemoryEntryView
	// expected is the change of the version that the user stated, or "".
	expected string
}

// findEntries finds the entries of the command line. One list serves each entry that it has.
func (m *memoryCall) findEntries(handles []memoryHandle) ([]foundEntry, error) {
	resp := &leapmuxv1.ListMemoryResponse{}
	if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{IncludeDeleted: true}, resp); err != nil {
		return nil, err
	}
	found := make([]foundEntry, len(handles))
	for i, handle := range handles {
		view, err := findMemoryEntry(m.call, resp.GetEntries(), handle.id)
		if err != nil {
			return nil, err
		}
		found[i].view = view
		if handle.version != "" {
			version, err := m.version(view, handle.version)
			if err != nil {
				return nil, err
			}
			found[i].expected = version.GetChangeId()
		}
	}
	return found, nil
}

// findMemoryEntry finds an entry by its ID, or by a prefix of its ID. The list of an agent has only what
// it gets, and the agent can read each other entry too, so the Worker looks for one that is not there.
func findMemoryEntry(call workerCaller, entries []*leapmuxv1.MemoryEntryView, handle string) (*leapmuxv1.MemoryEntryView, error) {
	view, matches, ok := lookupByIDPrefixMin(entries, handle, minMemoryPrefix, (*leapmuxv1.MemoryEntryView).GetEntryId)
	if ok {
		return view, nil
	}
	if len(matches) == 0 {
		resp := &leapmuxv1.GetMemoryEntryResponse{}
		err := call(leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: handle}, resp)
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			return nil, err
		}
		if resp.GetEntry() != nil {
			return resp.GetEntry(), nil
		}
		matches = resp.GetMatches()
	}
	if len(matches) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "the shared memory has no entry %s", handle).
			WithHint(`list the entries with "leapmux memory list", and the deleted ones with --deleted`)
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d entries", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetEntryId(), Kind: "entry", Title: match.GetEntry().GetTitle()})
	}
	return nil, e
}

func (m *memoryCall) history(entryID string) ([]*leapmuxv1.MemoryEntryView, error) {
	resp := &leapmuxv1.GetMemoryEntryResponse{}
	err := m.call(leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: entryID, History: true}, resp)
	return resp.GetHistory(), err
}

// version finds a version of an entry by its number, by its change ID, or by a prefix of that ID. Two
// versions can have one number after a restored backup, so the number alone can be ambiguous.
func (m *memoryCall) version(view *leapmuxv1.MemoryEntryView, stated string) (*leapmuxv1.MemoryEntryView, error) {
	history, err := m.history(view.GetEntryId())
	if err != nil {
		return nil, err
	}
	matches := slices.DeleteFunc(slices.Clone(history), func(v *leapmuxv1.MemoryEntryView) bool {
		return strconv.FormatUint(v.GetRevision(), 10) != stated && (len(stated) < minMemoryPrefix || !strings.HasPrefix(v.GetChangeId(), stated))
	})
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return nil, cli.Newf(cli.CodeNotFound, "entry %s has no version %s", cli.ShortID(view.GetEntryId()), stated).
			WithHint("list its versions: leapmux memory get %s --history", cli.ShortID(view.GetEntryId()))
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "entry %s has %d versions with the number %s", cli.ShortID(view.GetEntryId()), len(matches), stated).
		WithHint("give the change id in place of the number, such as %s@%s", cli.ShortID(view.GetEntryId()), cli.ShortID(matches[0].GetChangeId()))
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetChangeId(), Kind: "version", Title: match.GetEntry().GetTitle()})
	}
	return nil, e
}

// memoryEntryDetail is the result of `memory get`.
type memoryEntryDetail struct {
	memoryEntry
	// History has the versions, the newest first.
	History []memoryEntry `json:"history,omitempty"`
}

func (d memoryEntryDetail) RenderText(w io.Writer) error {
	var b strings.Builder
	line := func(key, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", key, termsanitize.SingleLine(value))
		}
	}
	fmt.Fprintf(&b, "%s\n", termsanitize.SingleLine(d.Title))
	line("id", d.ID)
	line("level", d.Level.shown)
	line("version", memoryVersionLine(d.memoryEntry))
	line("written", d.writtenOn)
	if d.Origin != nil {
		line("from", d.Origin.line())
	}
	if d.State != memorySaved {
		line("state", d.State)
	}
	if d.Confirmed {
		line("confirmed", "yes")
	}
	if d.Passage != nil {
		line("passage", d.Passage.TextValue())
	}
	if d.RequestID != "" {
		line("waiting change", cli.ShortID(d.RequestID))
	}
	fmt.Fprintf(&b, "\n%s\n", termsanitize.Text(d.Text))
	for i := 1; i < len(d.History); i++ {
		newer, older := d.History[i-1], d.History[i]
		fmt.Fprintf(&b, "\nChanges of %s:\n%s", memoryVersionLine(newer), memoryDiff(older, newer))
		if i == len(d.History)-1 {
			fmt.Fprintf(&b, "\nThe earliest known version is %s.\n", memoryVersionLine(older))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// memoryVersionLine describes one version, such as "revision 3 by Codex, 2026-12-26T05:00:00Z (3kf82m1q)".
func memoryVersionLine(e memoryEntry) string {
	line := "not sent yet"
	if e.Revision > 0 {
		line = "revision " + strconv.FormatUint(e.Revision, 10)
	}
	if e.ChangedBy != nil {
		line += " by " + e.ChangedBy.name
	}
	if e.ChangedAt != "" {
		line += ", " + e.ChangedAt
	}
	return line + " (" + cli.ShortID(e.ChangeID) + ")"
}

func memoryDiff(older, newer memoryEntry) string {
	whole := func(e memoryEntry) string {
		return "title: " + e.Title + "\nlevel: " + e.Level.shown + "\nstate: " + strings.Replace(e.State, memoryWaitsForHub, memorySaved, 1) + "\n\n" + e.Text + "\n"
	}
	return termsanitize.Text(unifieddiff.UnifiedDiff(cli.ShortID(older.ChangeID), cli.ShortID(newer.ChangeID), whole(older), whole(newer)))
}

func runMemoryGet(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	var result memoryEntryDetail
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries([]memoryHandle{{id: handle.id}})
		if err != nil {
			return err
		}
		view := found[0].view
		if handle.version != "" {
			if view, err = m.version(view, handle.version); err != nil {
				return err
			}
		}
		result.memoryEntry = m.entry(view)
		if boolFlag(inv, "history") {
			history, err := m.history(view.GetEntryId())
			if err != nil {
				return err
			}
			for _, version := range history {
				result.History = append(result.History, m.entry(version))
			}
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
