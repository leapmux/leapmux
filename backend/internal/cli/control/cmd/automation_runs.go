package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
)

// The runs of an Automation: the list, the start by hand, and the stop.

const (
	defaultRunLines = 20
	maxRunLines     = 200 // The machine gives at most this many at once.
	// runTextLines is how many lines of an output the list shows.
	runTextLines = 3
)

// Why the cleanup leaves a finished run alone.
const (
	keptPinned         = "pinned"
	keptFolderPinned   = "folder_pinned"
	keptOtherWorkspace = "other_workspace"
	keptUserWrote      = "user_wrote"
)

var keptTexts = map[string]string{
	keptPinned:         "its tab is pinned",
	keptFolderPinned:   "its folder is pinned",
	keptOtherWorkspace: "its tab is in another workspace",
	keptUserWrote:      "you wrote to its agent",
}

// automationRunRow is one line of the list: a run, or an event that started none.
type automationRunRow struct {
	ID           string `json:"id"`
	AutomationID string `json:"automation_id"`
	// Status is "starting", "working", "finished", "stopped", "failed", or "interrupted" for a run. A line without a run has
	// "skipped", "missed", "condition_not_met", or "condition_failed".
	Status string `json:"status"`
	// WaitsForUser says that no agent of the run works, and that one of them asks the user something.
	WaitsForUser bool `json:"waits_for_user,omitempty"`
	// Title is what started the run: the title of the event, or "Run Now".
	Title     string `json:"title"`
	EventID   string `json:"event_id,omitempty"`
	PlannedAt string `json:"planned_at,omitempty"`
	ExitCode  *int32 `json:"exit_code,omitempty"`
	// Text is the output of the check, or the text of Run Now.
	Text string `json:"text,omitempty"`
	// Failure says why the run failed. For "condition_failed", it has the last lines of the condition.
	Failure string `json:"failure,omitempty"`
	// Notice says what was different in this run, or why a time was skipped.
	Notice          string `json:"notice,omitempty"`
	AgentID         string `json:"agent_id,omitempty"`
	TerminalID      string `json:"terminal_id,omitempty"`
	Command         string `json:"command,omitempty"`
	Shell           string `json:"shell,omitempty"`
	CommandExitCode *int32 `json:"command_exit_code,omitempty"`
	Branch          string `json:"branch,omitempty"`
	LastReply       string `json:"last_reply,omitempty"`
	AddedLines      int32  `json:"added_lines,omitempty"`
	DeletedLines    int32  `json:"deleted_lines,omitempty"`
	StartedAt       string `json:"started_at,omitempty"`
	// EndedAt is the last question for a line without a run.
	EndedAt string `json:"ended_at,omitempty"`
	// ClosesAt is when LeapMux closes the program. It is absent while the run waits for the user, and without a time limit.
	ClosesAt string `json:"closes_at,omitempty"`
	// ProgramOpen says that an agent of an ended run can still wake up.
	ProgramOpen bool `json:"program_open,omitempty"`
	// UserWrote says that the run has no time limit, and that the cleanup leaves it alone.
	UserWrote bool `json:"user_wrote,omitempty"`
	// Kept has the reasons why the cleanup leaves the run alone: "pinned", "folder_pinned", "other_workspace", "user_wrote".
	Kept []string `json:"kept,omitempty"`
	// KeptFolders are the folders that the cleanup did not delete.
	KeptFolders []automationKeptFolder `json:"kept_folders,omitempty"`
	// Opened has the agents that the run opened, also on other machines.
	Opened []automationOpenedAgent `json:"opened,omitempty"`

	run *leapmuxv1.AutomationRun
	// ref selects the Automation in a hint.
	ref string
}

// automationKeptFolder is a folder of a run that stays.
type automationKeptFolder struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	// Scratch is false for a worktree.
	Scratch bool `json:"scratch,omitempty"`
	// AgentTitle belongs to an agent or a terminal that the run opened. It is absent for the own agent of the run.
	AgentTitle string `json:"agent_title,omitempty"`
	// DeletionFailed is true when Reason already states a failed deletion instead of why the folder stays.
	DeletionFailed bool `json:"deletion_failed,omitempty"`
}

func keptFoldersOf(folders []*leapmuxv1.AutomationRunFolder) []automationKeptFolder {
	var out []automationKeptFolder
	for _, folder := range folders {
		out = append(out, automationKeptFolder{
			Path: folder.GetPath(), Reason: folder.GetReason(), Scratch: folder.GetScratch(),
			AgentTitle: folder.GetAgentTitle(), DeletionFailed: folder.GetDeletionFailed(),
		})
	}
	return out
}

func (f automationKeptFolder) sentence() string {
	if f.DeletionFailed {
		return strings.TrimSuffix(f.Reason, ".") + "."
	}
	kind := "worktree"
	if f.Scratch {
		kind = "scratch folder"
	}
	if f.AgentTitle != "" {
		kind += " of “" + f.AgentTitle + "”"
	}
	return "The " + kind + " " + visiblePath(f.Path) + " stays: " + strings.TrimSuffix(f.Reason, ".") + "."
}

// automationOpenedAgent is an agent that a run opened, also through others.
type automationOpenedAgent struct {
	ID       string `json:"id"`
	Title    string `json:"title,omitempty"`
	Provider string `json:"provider,omitempty"`
	State    string `json:"state,omitempty"`
	WorkerID string `json:"worker_id"`
	Worker   string `json:"worker,omitempty"`
	// OtherMachine says that the agent goes on by itself: no stop and no time limit of the run reaches it.
	OtherMachine bool `json:"other_machine,omitempty"`

	machine string
}

func automationRunRowOf(run *leapmuxv1.AutomationRun, ref string) automationRunRow {
	return automationRunRow{
		ID: run.GetRunId(), AutomationID: run.GetAutomationId(), Status: enumToken(run.GetStatus()), WaitsForUser: run.GetWaitsForUser(), Title: run.GetTitle(),
		EventID: run.GetEventId(), PlannedAt: formatTime(run.GetPlannedAt()), ExitCode: run.ExitCode, Text: run.GetText(), Failure: run.GetFailure(), Notice: run.GetNotice(),
		TerminalID: run.GetTerminalId(), Command: run.GetTerminal().GetCommand(), Shell: run.GetTerminal().GetShell(), CommandExitCode: run.CommandExitCode,
		AgentID: run.GetAgentId(), Branch: run.GetBranch(), LastReply: run.GetLastReply(), AddedLines: run.GetAddedLines(), DeletedLines: run.GetDeletedLines(),
		StartedAt: formatTime(run.GetStartedAt()), EndedAt: formatTime(run.GetEndedAt()), ClosesAt: formatTime(run.GetDeadline()),
		ProgramOpen: run.GetProgramOpen(), UserWrote: run.GetUserWrote(), KeptFolders: keptFoldersOf(run.GetKeptFolders()), run: run, ref: ref,
	}
}

// isRun is false for a line that says why an event started no run.
func (r *automationRunRow) isRun() bool {
	switch r.run.GetStatus() {
	case leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_SKIPPED, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_MISSED,
		leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_CONDITION_NOT_MET, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_CONDITION_FAILED,
		leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_TOO_FEW_CHANGES:
		return false
	default:
		return true
	}
}

// statusText is the status in the words of the app.
func (r *automationRunRow) statusText() string {
	if r.WaitsForUser {
		return "Waits for you"
	}
	if r.run.GetStatus() == leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING {
		return "Starts"
	}
	if r.run.GetStatus() == leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_TOO_FEW_CHANGES {
		return "Skipped"
	}
	words := tokenWords(r.Status)
	return strings.ToUpper(words[:1]) + words[1:]
}

// addTo writes the run. With isComplete, every text is there from its first to its last line.
func (r *automationRunRow) addTo(p *textPage, isComplete bool) {
	started, ended := momentOf(r.run.GetStartedAt(), "").TextValue(), momentOf(r.run.GetEndedAt(), "").TextValue()
	when := started
	switch {
	case ended == "" || ended == started:
	case r.isRun():
		when += " to " + ended
	default:
		when = ended + ". The problem is there since " + started
	}
	p.line(0, "%s: %s, %s", cli.ShortID(r.ID), r.statusText(), when)
	cause := r.Title
	if planned := momentOf(r.run.GetPlannedAt(), "").TextValue(); planned != "" {
		cause += ", planned for " + planned
	}
	if r.ExitCode != nil {
		cause += fmt.Sprintf(", exit code %d", *r.ExitCode)
	}
	p.key(2, "event", cause)
	r.addText(p, r.Text, isComplete)
	if r.isRun() {
		r.addRun(p, isComplete)
	}
	if r.Failure != "" {
		p.line(2, "reason:")
		r.addText(p, r.Failure, isComplete)
	}
	if r.Notice != "" {
		p.line(2, "%s", r.Notice)
	}
	for _, folder := range r.KeptFolders {
		p.line(2, "%s", folder.sentence())
	}
	for _, agent := range r.Opened {
		text := fmt.Sprintf("%s “%s” (%s)", cli.ShortID(agent.ID), agent.Title, cmp.Or(tokenWords(agent.State), "state unknown"))
		if agent.OtherMachine {
			text += " on " + agent.machine + ". It goes on by itself."
		}
		p.key(2, "opened", text)
	}
}

// addRun writes what only a run has.
func (r *automationRunRow) addRun(p *textPage, isComplete bool) {
	if r.Command != "" {
		p.key(2, "shell", r.Shell)
		if r.CommandExitCode != nil {
			p.key(2, "command exit code", fmt.Sprint(*r.CommandExitCode))
		}
		if isComplete {
			p.block(2, r.Command, true)
		}
	}
	if r.TerminalID != "" {
		p.key(2, "terminal", cli.ShortID(r.TerminalID))
	} else if r.AgentID != "" {
		p.key(2, "agent", cli.ShortID(r.AgentID))
	} else if r.EndedAt != "" {
		p.line(2, "Its tab is closed.")
	}
	p.key(2, "branch", r.Branch)
	if r.AddedLines != 0 || r.DeletedLines != 0 {
		p.line(2, "changed lines: +%d -%d", r.AddedLines, r.DeletedLines)
	}
	closes := momentOf(r.run.GetDeadline(), "").TextValue()
	switch hasEnd := r.EndedAt != ""; {
	case hasEnd && !r.ProgramOpen:
	case r.UserWrote:
		p.line(2, "No time limit stops it, because you wrote to its agent.")
	case closes == "":
	case hasEnd:
		p.line(2, "Its program closes at %s.", closes)
	default:
		p.line(2, "LeapMux stops it at %s.", closes)
	}
	if r.LastReply != "" {
		p.line(2, "last reply:")
		r.addText(p, r.LastReply, isComplete)
	}
	if len(r.Kept) > 0 {
		reasons := make([]string, len(r.Kept))
		for i, reason := range r.Kept {
			reasons[i] = keptTexts[reason]
		}
		p.line(2, "Stays: %s.", strings.Join(reasons, ", "))
	}
}

// addText writes a text of several lines, or its first ones and a command that shows the rest.
func (r *automationRunRow) addText(p *textPage, text string, isComplete bool) {
	if text == "" {
		return
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if isComplete || len(lines) <= runTextLines {
		p.block(4, text, false)
		return
	}
	p.block(4, strings.Join(lines[:runTextLines], "\n"), false)
	p.line(4, "… %s. Show everything with: leapmux automation runs %s --run %s", pluralize(len(lines)-runTextLines, "more line"), r.ref, cli.ShortID(r.ID))
}

func (r automationRunRow) QuietLines() []string { return []string{r.ID} }

func (r automationRunRow) RenderText(w io.Writer) error {
	p := &textPage{}
	r.addTo(p, true)
	return p.writeTo(w)
}

// automationRuns is the result of `automation runs`.
type automationRuns struct {
	// Runs has the newest one first.
	Runs    []automationRunRow `json:"runs"`
	HasMore bool               `json:"has_more,omitempty"`
}

func (r automationRuns) QuietLines() []string {
	ids := make([]string, len(r.Runs))
	for i, run := range r.Runs {
		ids[i] = run.ID
	}
	return ids
}

func (r automationRuns) RenderText(w io.Writer) error {
	p := &textPage{}
	for i := range r.Runs {
		if i > 0 {
			p.b.WriteString("\n")
		}
		r.Runs[i].addTo(p, false)
	}
	return p.writeTo(w)
}

// readRuns reads one page of the list, which starts after the run before, or with the newest one.
func (a *automationCall) readRuns(machine *automationMachine, automationID, before string, size uint32) (*leapmuxv1.ListAutomationRunsResponse, error) {
	resp := &leapmuxv1.ListAutomationRunsResponse{}
	err := a.call(machine.id, leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure, &leapmuxv1.ListAutomationRunsRequest{AutomationId: automationID, BeforeRunId: before, PageSize: size}, resp)
	return resp, err
}

// findRun finds a line of the list of an Automation by its ID or by a prefix of it. The machine has no call for one run, so
// this reads the list to its end, or to a whole ID.
func (a *automationCall) findRun(f *foundAutomation, flag, raw string) (*leapmuxv1.AutomationRun, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, cli.Usagef("--%s is empty", flag)
	}
	handle, err := normalizeIDHandle(raw, "run id")
	if err != nil {
		return nil, err
	}
	var runs []*leapmuxv1.AutomationRun
	for before := ""; ; {
		page, err := a.readRuns(f.machine, f.GetAutomationId(), before, maxRunLines)
		if err != nil {
			return nil, err
		}
		for _, run := range page.GetRuns() {
			if run.GetRunId() == handle {
				return run, nil
			}
		}
		runs = append(runs, page.GetRuns()...)
		if !page.GetHasMore() || len(page.GetRuns()) == 0 {
			break
		}
		before = runs[len(runs)-1].GetRunId()
	}
	run, matches, ok := lookupByIDPrefixMin(runs, handle, resolve.MinPrefixLength, (*leapmuxv1.AutomationRun).GetRunId)
	if ok {
		return run, nil
	}
	if len(matches) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "%s has no run %s.", f.GetName(), handle).WithHint("list its runs: leapmux automation runs %s", f.ref())
	}
	return nil, ambiguousRun(handle, matches)
}

func ambiguousRun(handle string, matches []*leapmuxv1.AutomationRun) error {
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d runs", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetRunId(), Kind: "run", Title: match.GetTitle()})
	}
	return e
}

func runAutomationRuns(inv *cli.Invocation) (any, error) {
	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	switch {
	case limit < 1 || limit > maxRunLines:
		return nil, cli.Usagef("--limit must be between 1 and %d", maxRunLines)
	case inv.Changed("run") && (inv.Changed("before") || inv.Changed("limit")):
		return nil, cli.Usagef("--run shows one run, so --before and --limit do not apply")
	}
	var result any
	err = withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		if inv.Changed("run") {
			run, err := a.findRun(found, "run", stringFlag(inv, "run"))
			if err != nil {
				return err
			}
			rows := []automationRunRow{automationRunRowOf(run, found.ref())}
			a.completeRuns(found, rows)
			result = rows[0]
			return nil
		}
		before := ""
		if inv.Changed("before") {
			run, err := a.findRun(found, "before", stringFlag(inv, "before"))
			if err != nil {
				return err
			}
			before = run.GetRunId()
		}
		page, err := a.readRuns(found.machine, found.GetAutomationId(), before, uint32(limit))
		if err != nil {
			return err
		}
		list := automationRuns{Runs: make([]automationRunRow, len(page.GetRuns())), HasMore: page.GetHasMore()}
		for i, run := range page.GetRuns() {
			list.Runs[i] = automationRunRowOf(run, found.ref())
		}
		a.completeRuns(found, list.Runs)
		result = list
		if inv.Printer.Format == cli.FormatText {
			a.noteAboutRuns(found, list)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// noteAboutRuns says what the list itself does not show: why nothing starts now, and that there are earlier runs.
func (a *automationCall) noteAboutRuns(f *foundAutomation, list automationRuns) {
	note := func(format string, args ...any) {
		_ = a.inv.Printer.Notice("%s", visibleLine(fmt.Sprintf(format, args...)))
	}
	if state := automationState(f.Automation); state != automationActive {
		note("%s is %s.", f.GetName(), automationStateText(f.Automation))
	}
	for _, problem := range automationProblemsOf(f.Automation) {
		note("%s. See it with: leapmux automation get %s", problem.sentence(), f.ref())
	}
	if len(list.Runs) == 0 {
		note("%s has no run yet.", f.GetName())
	}
	if list.HasMore {
		note("There are earlier runs. List them with: leapmux automation runs %s --before %s", f.ref(), cli.ShortID(list.Runs[len(list.Runs)-1].ID))
	}
}

// completeRuns adds what the machine of the Automation does not know: the agents that a run opened on other machines, and why
// the cleanup leaves a run alone. A caller without the right for these calls gets the list without them.
func (a *automationCall) completeRuns(f *foundAutomation, rows []automationRunRow) {
	hasTab := slices.ContainsFunc(rows, func(row automationRunRow) bool { return row.AgentID != "" || row.TerminalID != "" })
	if !hasTab {
		return
	}
	agents, isComplete := a.openedAgents(f, rows)
	kept, err := a.keptRuns(f, rows, agents)
	if err != nil {
		slog.Debug("cannot read the pins of the tabs", "error", err)
		_ = a.inv.Printer.Notice("LeapMux could not read the pins, so the list does not say which runs stay because of a pin.")
	}
	if !isComplete {
		_ = a.inv.Printer.Notice("Not every machine answered, so the list can miss agents that a run opened.")
	}
	for i := range rows {
		rows[i].Kept = kept[rows[i].ID]
		for _, agent := range agents[rows[i].ID] {
			rows[i].Opened = append(rows[i].Opened, automationOpenedAgent{
				ID: agent.info.GetId(), Title: agent.info.GetTitle(), Provider: agentlabels.CLIAlias(agent.info.GetAgentProvider()), State: subagentDisplayState(agent.info, enumToken(agent.info.GetStatus())),
				WorkerID: agent.machine.id, Worker: agent.machine.name, OtherMachine: agent.machine.id != f.machine.id, machine: agent.machine.label(),
			})
		}
	}
}

// openedAgent is an agent with its machine.
type openedAgent struct {
	info    *leapmuxv1.AgentInfo
	machine *automationMachine
}

// openedAgents returns the agents that each run opened, by the ID of the run, over several steps and over each machine that
// answered.
func (a *automationCall) openedAgents(f *foundAutomation, rows []automationRunRow) (ofRun map[string][]openedAgent, isComplete bool) {
	ofRun, isComplete = map[string][]openedAgent{}, len(f.all.missing) == 0
	runOf := map[string]string{} // By the ID of an agent of the run.
	for _, row := range rows {
		if row.AgentID != "" {
			runOf[row.AgentID] = row.ID
		}
	}
	workerIDs := make([]string, len(f.all.online))
	for i, machine := range f.all.online {
		workerIDs[i] = machine.id
	}
	for openers := slices.Sorted(maps.Keys(runOf)); len(openers) > 0; {
		answers := askMachines(workerIDs, func(workerID string) (*leapmuxv1.ListAgentsResponse, error) {
			resp := &leapmuxv1.ListAgentsResponse{}
			err := a.call(workerID, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{SpawnedByAgentIds: openers}, resp)
			return resp, err
		})
		openers = nil
		for _, answer := range answers {
			if answer.err != nil {
				slog.Debug("cannot list the agents that a run opened", "worker_id", answer.workerID, "error", answer.err)
				isComplete = false
				continue
			}
			for _, agent := range answer.value.GetAgents() {
				runID, isOpened := runOf[agent.GetSpawnedByAgentId()]
				if _, known := runOf[agent.GetId()]; !isOpened || known {
					continue
				}
				runOf[agent.GetId()] = runID
				openers = append(openers, agent.GetId())
				ofRun[runID] = append(ofRun[runID], openedAgent{info: agent, machine: f.all.machine(answer.workerID)})
			}
		}
	}
	return ofRun, isComplete
}

// keptRuns returns the reasons why the cleanup leaves each ended run alone, by the ID of the run. The machine decides by the
// same facts: only the Hub knows the pins and the workspaces of the tabs. After an error, the result has only the runs to
// which the user wrote.
func (a *automationCall) keptRuns(f *foundAutomation, rows []automationRunRow, opened map[string][]openedAgent) (map[string][]string, error) {
	kept := map[string][]string{}
	raw, err := fetchLayoutSnapshot(a.s.ctx, a.s.c, nil)
	layout := indexLayoutSnapshot(raw)
	pinnedFolders := a.pinnedFolders(f.machine.id, layout)
	hasOwnWorktree := false
	if len(pinnedFolders) > 0 {
		resp, readErr := a.read(f)
		hasOwnWorktree, err = resp.GetSpec().GetLaunch().GetGitSetup().GetCreateWorktree() != nil, errors.Join(err, readErr)
	}
	for _, row := range rows {
		tabID := cmp.Or(row.AgentID, row.TerminalID)
		if row.EndedAt == "" || tabID == "" {
			continue
		}
		tabs, folders := []string{tabID}, []string(nil)
		if len(pinnedFolders) > 0 {
			folders = a.foldersOfRun(f, row, opened[row.ID], hasOwnWorktree)
		}
		for _, agent := range opened[row.ID] {
			if agent.machine.id == f.machine.id {
				tabs = append(tabs, agent.info.GetId())
			}
		}
		inLayout := func(fits func(tab *leapmuxv1.LayoutTabRecord) bool) bool {
			return slices.ContainsFunc(tabs, func(id string) bool { return layout.Tabs[id] != nil && fits(layout.Tabs[id]) })
		}
		for _, reason := range []struct {
			name  string
			holds bool
		}{
			{keptPinned, inLayout((*leapmuxv1.LayoutTabRecord).GetPinned)},
			{keptFolderPinned, slices.ContainsFunc(folders, func(folder string) bool { return isAnyInWorkerFolder(pinnedFolders, folder) })},
			{keptOtherWorkspace, inLayout(func(tab *leapmuxv1.LayoutTabRecord) bool { return tab.GetWorkspaceId() != f.GetWorkspaceId() })},
			{keptUserWrote, row.UserWrote},
		} {
			if reason.holds {
				kept[row.ID] = append(kept[row.ID], reason.name)
			}
		}
	}
	return kept, err
}

func isAnyInWorkerFolder(paths []string, folder string) bool {
	return slices.ContainsFunc(paths, func(path string) bool {
		_, isInside := relativeWorkerPath(slashWorkerPath(folder), slashWorkerPath(path))
		return isInside
	})
}

// pinnedFolders returns the paths of the folders that the user pinned on a machine.
func (a *automationCall) pinnedFolders(workerID string, layout *layoutSnapshot) []string {
	var pinIDs []string
	for _, workspace := range layout.Workspaces {
		for _, pin := range workspace.GetPins() {
			if pin.GetWorkerId() == workerID {
				pinIDs = append(pinIDs, pin.GetPinId())
			}
		}
	}
	if len(pinIDs) == 0 {
		return nil
	}
	w, err := a.channel(workerID).open(a.s.ctx)
	if err != nil {
		slog.Debug("cannot read the folders of the pins", "worker_id", workerID, "error", err)
		return nil
	}
	return slices.Collect(maps.Values(dirsOfPins(a.s.ctx, w, workerID, pinIDs)))
}

// foldersOfRun returns the folders that belong to a run: the new worktree or the scratch folder of its main tab, and the
// scratch folders of the agents that it opened. Only the machine knows which worktree an opened agent created.
func (a *automationCall) foldersOfRun(f *foundAutomation, row automationRunRow, opened []openedAgent, hasOwnWorktree bool) []string {
	var folders []string
	add := func(agent *leapmuxv1.AgentInfo, isWorktreeOfRun bool) {
		switch {
		case agent.GetScratchId() != "":
			folders = append(folders, agent.GetWorkingDir())
		case isWorktreeOfRun && agent.GetGitStatus().GetToplevel() != "":
			folders = append(folders, agent.GetGitStatus().GetToplevel())
		}
	}
	if row.TerminalID != "" {
		resp := &leapmuxv1.ListTerminalsResponse{}
		if err := a.call(f.machine.id, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{TabIds: []string{row.TerminalID}}, resp); err != nil {
			return nil
		}
		for _, terminal := range resp.GetTerminals() {
			if terminal.GetScratchId() != "" {
				folders = append(folders, terminal.GetWorkingDir())
			} else if hasOwnWorktree && terminal.GetGitStatus().GetToplevel() != "" {
				folders = append(folders, terminal.GetGitStatus().GetToplevel())
			}
		}
		return folders
	}
	resp := &leapmuxv1.ListAgentsResponse{}
	if err := a.call(f.machine.id, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{TabIds: []string{row.AgentID}}, resp); err != nil {
		slog.Debug("cannot read the folder of a run", "run_id", row.ID, "error", err)
	}
	for _, agent := range resp.GetAgents() {
		add(agent, hasOwnWorktree)
	}
	for _, agent := range opened {
		if agent.machine.id == f.machine.id {
			add(agent.info, false)
		}
	}
	return folders
}

// ---------------------------------------------------------------------------
// Start and stop
// ---------------------------------------------------------------------------

// automationStarted is the result of `automation run`.
type automationStarted struct {
	RunID        string `json:"run_id"`
	AutomationID string `json:"automation_id"`
	Name         string `json:"name"`
	// Started is false when a run by hand works. Its agent then got the text as a message.
	Started bool   `json:"started"`
	Status  string `json:"status,omitempty"`

	byAgent bool
}

func (s automationStarted) QuietLines() []string { return []string{s.RunID} }

func (s automationStarted) RenderText(w io.Writer) error {
	p := &textPage{}
	ref := cli.ShortID(s.RunID)
	switch {
	case s.Started:
		p.line(0, "Started the run %s of %s.", ref, s.Name)
	case s.byAgent:
		p.line(0, "The run %s of %s works already, so its agent got the text as a message from you.", ref, s.Name)
	default:
		p.line(0, "The run %s of %s works already, so its agent got the text as your message. No time limit stops this run any more.", ref, s.Name)
	}
	return p.writeTo(w)
}

func runAutomationRun(inv *cli.Invocation) (any, error) {
	text, hasText, err := automationRunText(inv)
	if err != nil {
		return nil, err
	}
	var result automationStarted
	err = withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		request := &leapmuxv1.RunAutomationRequest{AutomationId: found.GetAutomationId(), RequestId: newChangeID()}
		if hasText {
			request.Text = text
		}
		resp := &leapmuxv1.RunAutomationResponse{}
		if err := a.callSlow(found.machine.id, leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure, request, resp); err != nil {
			return err
		}
		run := resp.GetRun()
		result = automationStarted{
			RunID: run.GetRunId(), AutomationID: found.GetAutomationId(), Name: found.GetName(), Started: run.GetRunId() == request.GetRequestId(),
			Status: enumToken(run.GetStatus()), byAgent: isAgentTab(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// automationRunText reads the text of --text or --file.
func automationRunText(inv *cli.Invocation) (text string, hasText bool, err error) {
	switch {
	case inv.Changed("text") && inv.Changed("file"):
		return "", false, cli.Usagef("give the text with --text or with --file, not with both")
	case inv.Changed("text"):
		text, err = nonEmptyText(stringFlag(inv, "text"))
	case inv.Changed("file"):
		var data []byte
		if data, err = readFileOrStdin(inv.Stdin, stringFlag(inv, "file"), "--file"); err == nil {
			text, err = nonEmptyText(string(data))
		}
	default:
		return "", false, nil
	}
	if size := len(text); err == nil && size > contracts.AutomationRunTextMaxBytes {
		err = cli.Usagef("the text has %d bytes, and at most %d are possible", size, contracts.AutomationRunTextMaxBytes)
	}
	return text, true, err
}

// automationStopped is the result of `automation stop`.
type automationStopped struct {
	RunID        string `json:"run_id"`
	AutomationID string `json:"automation_id"`
	Name         string `json:"name"`
	// Status is "stopped", or the earlier end of a run that ended before.
	Status string `json:"status"`
}

func (s automationStopped) QuietLines() []string { return []string{s.RunID} }

func (s automationStopped) RenderText(w io.Writer) error {
	p := &textPage{}
	if s.Status == enumToken(leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STOPPED) {
		p.line(0, "The run %s of %s is stopped. Its tabs and its files stay.", cli.ShortID(s.RunID), s.Name)
	} else {
		p.line(0, "The run %s of %s ended before (%s). Its program is closed.", cli.ShortID(s.RunID), s.Name, tokenWords(s.Status))
	}
	return p.writeTo(w)
}

func runAutomationStop(inv *cli.Invocation) (any, error) {
	handle, err := normalizeIDHandle(inv.Arg("run"), "run id")
	if err != nil {
		return nil, err
	}
	var result automationStopped
	err = withAutomations(inv, func(a *automationCall) error {
		all, err := a.machines()
		if err != nil {
			return err
		}
		runID, machines := handle, all.online
		if !resolve.IsGeneratedID(handle) {
			run, machine, err := a.runWithPrefix(all, handle)
			if err != nil {
				return err
			}
			runID, machines = run.GetRunId(), []*automationMachine{machine}
		}
		for _, machine := range machines {
			resp := &leapmuxv1.StopAutomationRunResponse{}
			err := a.callSlow(machine.id, leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure, &leapmuxv1.StopAutomationRunRequest{RunId: runID}, resp)
			if connect.CodeOf(err) == connect.CodeNotFound {
				continue // The run stands on another machine.
			}
			if err != nil {
				return err
			}
			run := resp.GetRun()
			result = automationStopped{RunID: run.GetRunId(), AutomationID: run.GetAutomationId(), Status: enumToken(run.GetStatus()), Name: machine.nameOf(run.GetAutomationId())}
			return nil
		}
		return all.notFound("the run " + handle)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *automationMachine) nameOf(automationID string) string {
	for _, automation := range m.automations {
		if automation.GetAutomationId() == automationID {
			return automation.GetName()
		}
	}
	return cli.ShortID(automationID)
}

// runWithPrefix looks for a run in the newest lines of each Automation, because a run that works is there. A whole ID needs no
// such search.
func (a *automationCall) runWithPrefix(all *automationMachines, prefix string) (*leapmuxv1.AutomationRun, *automationMachine, error) {
	workerIDs := make([]string, len(all.online))
	for i, machine := range all.online {
		workerIDs[i] = machine.id
	}
	machineOf := map[*leapmuxv1.AutomationRun]*automationMachine{}
	var runs []*leapmuxv1.AutomationRun
	for _, answer := range askMachines(workerIDs, func(workerID string) (runs []*leapmuxv1.AutomationRun, err error) {
		machine := all.machine(workerID)
		for _, automation := range machine.automations {
			if isDeletedAutomation(automation) {
				continue
			}
			page, err := a.readRuns(machine, automation.GetAutomationId(), "", maxRunLines)
			if err != nil {
				return nil, err
			}
			runs = append(runs, page.GetRuns()...)
		}
		return runs, nil
	}) {
		if answer.err != nil {
			return nil, nil, answer.err
		}
		for _, run := range answer.value {
			machineOf[run] = all.machine(answer.workerID)
		}
		runs = append(runs, answer.value...)
	}
	run, matches, ok := lookupByIDPrefixMin(runs, prefix, resolve.MinPrefixLength, (*leapmuxv1.AutomationRun).GetRunId)
	switch {
	case ok:
		return run, machineOf[run], nil
	case len(matches) > 0:
		return nil, nil, ambiguousRun(prefix, matches)
	}
	return nil, nil, all.notFound("the run "+prefix).
		WithHint("This looked at the newest %d runs of each Automation. Give the whole id of an earlier one, as --json prints it.", maxRunLines)
}
