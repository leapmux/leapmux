package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// How an Automation looks in the output. JSON keeps every text as it is. The text output shows each hidden character as a
// sign, because the user judges an Automation by it.

// textPage builds the text of a result. Each method gives the hidden characters of its values a sign.
type textPage struct{ b strings.Builder }

func indented(indent int) string { return strings.Repeat(" ", indent) }

// line adds one line. A line break in the text becomes a space.
func (p *textPage) line(indent int, format string, args ...any) {
	p.b.WriteString(indented(indent) + visibleLine(fmt.Sprintf(format, args...)) + "\n")
}

// key adds a line with a value, or nothing without one.
func (p *textPage) key(indent int, key, value string) {
	if value != "" {
		p.line(indent, "%s: %s", key, value)
	}
}

// block adds a text of several lines. isCode also shows a space of another kind as a sign, as in a command or a path.
func (p *textPage) block(indent int, text string, isCode bool) {
	if isCode {
		text = visibleCode(text)
	} else {
		text = visibleText(text)
	}
	for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		if line != "" {
			line = indented(indent) + line
		}
		p.b.WriteString(line + "\n")
	}
}

// heading starts a part, with an empty line before it.
func (p *textPage) heading(format string, args ...any) {
	if p.b.Len() > 0 {
		p.b.WriteString("\n")
	}
	p.line(0, format, args...)
}

func (p *textPage) writeTo(w io.Writer) error {
	_, err := io.WriteString(w, termsanitize.Text(p.b.String()))
	return err
}

// automationMoment is a time in the zone in which the user reads it. JSON has it in UTC, as each other time.
type automationMoment struct {
	at   time.Time
	zone *time.Location
}

// momentOf returns a time in the zone of a schedule, or in the one of this computer without a zone.
func momentOf(at *timestamppb.Timestamp, zone string) automationMoment {
	if at == nil {
		return automationMoment{}
	}
	location := time.Local
	if zone != "" {
		if known, err := automation.LoadZone(zone); err == nil {
			location = known
		}
	}
	return automationMoment{at: at.AsTime(), zone: location}
}

func (m automationMoment) IsZero() bool { return m.at.IsZero() }

func (m automationMoment) MarshalJSON() ([]byte, error) {
	return []byte(`"` + formatWallTime(m.at) + `"`), nil
}

func (m automationMoment) TextValue() string {
	if m.IsZero() {
		return ""
	}
	return m.at.In(m.zone).Format(time.RFC3339)
}

// The states of an Automation.
const (
	automationActive  = "active"
	automationPaused  = "paused"
	automationDeleted = "deleted"
)

func automationState(automation *leapmuxv1.Automation) string {
	switch {
	case isDeletedAutomation(automation):
		return automationDeleted
	case automation.GetPauseReason() != leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_UNSPECIFIED:
		return automationPaused
	default:
		return automationActive
	}
}

// automationStateText is the state with the reason of a pause.
func automationStateText(automation *leapmuxv1.Automation) string {
	state := automationState(automation)
	if state != automationPaused {
		return state
	}
	switch automation.GetPauseReason() {
	case leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER:
		return "paused by you"
	case leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_AGENT:
		return "paused by an agent"
	case leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_ARCHIVED:
		return "paused, because its workspace is in the archive"
	case leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED:
		return "paused, because its workspace was deleted"
	case leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_ROLE_DELETED:
		return "paused, because its role was deleted"
	case leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED:
		return fmt.Sprintf("paused, because %d runs failed in a row", contracts.AutomationFailedRunsBeforePause)
	default:
		return state
	}
}

// automationRunCounts says how the runs of an Automation stand.
type automationRunCounts struct {
	// Working counts the runs without an end, also the ones that wait for the user or hold back others.
	Working        uint32 `json:"working"`
	WaitingForUser uint32 `json:"waiting_for_user"`
	// Failed counts the runs that failed, were interrupted, or reached their time limit, until the user dismisses them.
	Failed uint32 `json:"failed"`
	// Blocking counts the runs that the user continued and that hold back other ones.
	Blocking uint32 `json:"blocking"`
}

func automationRunCountsOf(automation *leapmuxv1.Automation) automationRunCounts {
	counts := automationRunCounts{Working: automation.GetWorkingRuns()}
	for _, alert := range automation.GetRunAlerts() {
		switch alert.GetKind() {
		case leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_WAITS_FOR_USER:
			counts.WaitingForUser++
		case leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED, leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT:
			counts.Failed++
		case leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_BLOCKS:
			counts.Blocking++
		case leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_UNSPECIFIED:
		}
	}
	return counts
}

func (c automationRunCounts) TextValue() string {
	var parts []string
	add := func(n uint32, one, several string) {
		if n > 0 {
			parts = append(parts, pluralize(int(n), one, several))
		}
	}
	add(c.WaitingForUser, "waits for you", "wait for you")
	add(c.Failed, "failed", "failed")
	add(c.Blocking, "blocks others", "block others")
	if others := c.WaitingForUser + c.Blocking; c.Working > others {
		add(c.Working-others, "works", "work")
	}
	return strings.Join(parts, ", ")
}

// automationProblem is why LeapMux starts no run, or cannot know whether it must.
type automationProblem struct {
	// Kind is "condition_failed", "check_failed", or "event_paused".
	Kind    string `json:"kind"`
	EventID string `json:"event_id,omitempty"`
	// EventTitle belongs to the event. For the condition, it is the newest event whose run it stopped.
	EventTitle string           `json:"event_title,omitempty"`
	Since      automationMoment `json:"since"`
	// Text has the last lines of the command, or the reason.
	Text string `json:"text,omitempty"`
}

const (
	problemCondition   = "condition_failed"
	problemCheck       = "check_failed"
	problemEventPaused = "event_paused"
)

func (p automationProblem) sentence() string {
	switch p.Kind {
	case problemCondition:
		return "The condition fails, so no run starts"
	case problemCheck:
		return fmt.Sprintf("The check “%s” cannot look", p.EventTitle)
	default:
		return fmt.Sprintf("%d runs did not solve “%s”, so it is paused", contracts.AutomationUnsolvedRunsBeforePause, p.EventTitle)
	}
}

type automationProblems []automationProblem

func (p automationProblems) TextValue() string {
	sentences := make([]string, len(p))
	for i, problem := range p {
		sentences[i] = problem.sentence()
	}
	return strings.Join(sentences, ". ")
}

func automationProblemsOf(automation *leapmuxv1.Automation) automationProblems {
	var problems automationProblems
	if condition := automation.GetCondition(); condition.GetFailingSince() != nil {
		problems = append(problems, automationProblem{Kind: problemCondition, EventTitle: condition.GetEventTitle(), Since: momentOf(condition.GetFailingSince(), ""), Text: condition.GetFailure()})
	}
	for _, event := range automation.GetEvents() {
		if event.GetFailingSince() != nil {
			problems = append(problems, automationProblem{Kind: problemCheck, EventID: event.GetEventId(), EventTitle: event.GetTitle(), Since: momentOf(event.GetFailingSince(), ""), Text: event.GetFailure()})
		}
		if event.GetPausedSince() != nil {
			problems = append(problems, automationProblem{Kind: problemEventPaused, EventID: event.GetEventId(), EventTitle: event.GetTitle(), Since: momentOf(event.GetPausedSince(), "")})
		}
	}
	return problems
}

// automationNews is what an agent did with an Automation since the user last dismissed the news.
type automationNews struct {
	// Kind is "created", "changed", or "deleted".
	Kind string       `json:"kind"`
	By   *changeActor `json:"by,omitempty"`
	// EarlierVersions counts the versions that agents replaced since then.
	EarlierVersions uint32 `json:"earlier_versions,omitempty"`
	// Runs is how many runs a deleted Automation had.
	Runs uint32 `json:"runs,omitempty"`
}

func (n automationNews) TextValue() string {
	text := n.Kind
	if n.By != nil {
		text += " by " + n.By.name
	}
	return text
}

func automationNewsOf(automation *leapmuxv1.Automation) *automationNews {
	if automation.GetNews() == leapmuxv1.AutomationNews_AUTOMATION_NEWS_UNSPECIFIED {
		return nil
	}
	news := &automationNews{Kind: enumToken(automation.GetNews()), EarlierVersions: automation.GetEarlierVersions(), Runs: automation.GetRuns()}
	if by := automation.GetNewsBy(); by != nil {
		news.By = agentActorOf(by)
	}
	return news
}

// automationRow is one Automation in a result.
type automationRow struct {
	ID       string `json:"id" table:"ID,short"`
	Name     string `json:"name" table:"NAME"`
	WorkerID string `json:"worker_id"`
	// Worker is the name of the machine. It is absent when the machine did not give it.
	Worker      string `json:"worker,omitempty" table:"WORKER"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Revision    uint64 `json:"revision"`
	// State is "active", "paused", or "deleted" by an agent.
	State string `json:"state" table:"STATE,state"`
	// PauseReason is "user", "agent", "workspace_archived", "workspace_deleted", "role_deleted", or "runs_failed".
	PauseReason string `json:"pause_reason,omitempty"`
	// NextAt is when the next event is due. It is absent for a paused Automation, and while a run holds each event back.
	NextAt       automationMoment    `json:"next_at,omitzero" table:"NEXT"`
	Runs         automationRunCounts `json:"runs" table:"RUNS"`
	Problems     automationProblems  `json:"problems,omitempty" table:"PROBLEMS"`
	News         *automationNews     `json:"news,omitempty" table:"NEWS"`
	RunsTerminal bool                `json:"runs_terminal,omitempty"`
	// Provider is the program that an agent run starts now.
	Provider       string       `json:"provider,omitempty"`
	Permissions    string       `json:"permissions,omitempty"`
	PermissionMode string       `json:"permission_mode,omitempty"`
	Repository     string       `json:"repository,omitempty"`
	CreatedBy      *changeActor `json:"created_by,omitempty"`
	// CreatedByRunsOf has the Automations whose runs led to this one, the nearest one last.
	CreatedByRunsOf []automationAncestor `json:"created_by_runs_of,omitempty"`
	CreatedAt       string               `json:"created_at,omitempty"`
	UpdatedAt       string               `json:"updated_at,omitempty"`
}

type automationAncestor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func automationRowOf(automation *leapmuxv1.Automation, machine *automationMachine) automationRow {
	row := automationRow{
		ID: automation.GetAutomationId(), Name: automation.GetName(), WorkerID: machine.id, Worker: machine.name, WorkspaceID: automation.GetWorkspaceId(),
		Revision: automation.GetRevision(), State: automationState(automation), PauseReason: enumToken(automation.GetPauseReason()),
		NextAt: nextMoment(automation.GetEvents()), Runs: automationRunCountsOf(automation),
		Problems: automationProblemsOf(automation), News: automationNewsOf(automation),
		RunsTerminal: automation.GetTerminal() != nil, PermissionMode: automation.GetPermissionMode(), Repository: automation.GetRepositoryKey(),
		CreatedAt: formatTime(automation.GetCreatedAt()), UpdatedAt: formatTime(automation.GetUpdatedAt()),
	}
	if !row.RunsTerminal {
		row.Provider = agentlabels.CLIAlias(automation.GetAgentProvider())
	}
	if preset := automation.GetPermissionPreset(); preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		row.Permissions = optionids.PermissionPresetName(preset)
	}
	if by := automation.GetCreatedBy(); by != nil {
		row.CreatedBy = agentActorOf(by)
	}
	for _, ancestor := range automation.GetAncestors() {
		row.CreatedByRunsOf = append(row.CreatedByRunsOf, automationAncestor{ID: ancestor.GetAutomationId(), Name: ancestor.GetName()})
	}
	return row
}

// nextMoment returns when the first event is due.
func nextMoment(events []*leapmuxv1.AutomationEventState) automationMoment {
	var first automationMoment
	for _, event := range events {
		if next := momentOf(event.GetNextDueAt(), event.GetTime().GetTimeZone()); !next.IsZero() && (first.IsZero() || next.at.Before(first.at)) {
			first = next
		}
	}
	return first
}

// automationList is the result of `automation list`.
type automationList struct {
	Automations []automationRow `json:"automations"`
	// DeletedByAgents counts the Automations that an agent deleted, and that the user did not dismiss. --deleted lists them.
	DeletedByAgents int             `json:"deleted_by_agents,omitempty"`
	WorkerWarnings  []workerWarning `json:"worker_warnings,omitempty"`
}

func (automationList) MapText(text string) string { return visibleText(text) }

func (l automationList) QuietLines() []string {
	ids := make([]string, len(l.Automations))
	for i, row := range l.Automations {
		ids[i] = row.ID
	}
	return ids
}

func (l automationList) DefaultHiddenColumns() []string {
	var hidden []string
	for column, isUsed := range map[string]func(row automationRow) bool{
		"worker":   func(row automationRow) bool { return row.WorkerID != l.Automations[0].WorkerID },
		"next_at":  func(row automationRow) bool { return !row.NextAt.IsZero() },
		"runs":     func(row automationRow) bool { return row.Runs != (automationRunCounts{}) },
		"problems": func(row automationRow) bool { return len(row.Problems) > 0 },
		"news":     func(row automationRow) bool { return row.News != nil },
	} {
		if !slices.ContainsFunc(l.Automations, isUsed) {
			hidden = append(hidden, column)
		}
	}
	return hidden
}

func runAutomationList(inv *cli.Invocation) (any, error) {
	result, asked := automationList{Automations: []automationRow{}}, 0
	wantDeleted := boolFlag(inv, "deleted")
	err := withAutomations(inv, func(a *automationCall) error {
		all, err := a.machines()
		if err != nil {
			return err
		}
		for _, machine := range all.online {
			for _, automation := range machine.automations {
				isDeleted := isDeletedAutomation(automation)
				if isDeleted {
					result.DeletedByAgents++
				}
				if isDeleted == wantDeleted {
					result.Automations = append(result.Automations, automationRowOf(automation, machine))
				}
			}
		}
		result.WorkerWarnings, asked = all.missing, len(all.online)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(result.Automations, func(x, y automationRow) int {
		return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	if inv.Printer.Format != cli.FormatText {
		return result, nil
	}
	warnOfSkippedWorkers(inv, result.WorkerWarnings, asked)
	switch deleted := result.DeletedByAgents; {
	case wantDeleted:
	case deleted == 1:
		_ = inv.Printer.Notice("An agent deleted 1 Automation, and you did not dismiss it yet. Show it with: leapmux automation list --deleted")
	case deleted > 1:
		_ = inv.Printer.Notice("Agents deleted %d Automations, and you did not dismiss them yet. Show them with: leapmux automation list --deleted", deleted)
	}
	if len(result.Automations) == 0 {
		text := "There is no Automation. Create one with: leapmux automation create <file>"
		if wantDeleted {
			text = "There is no Automation that an agent deleted and that you did not dismiss."
		}
		_ = inv.Printer.Notice("%s", text)
	}
	result.DeletedByAgents, result.WorkerWarnings = 0, nil // The notices say it, and the table then has no heading.
	return result, nil
}
