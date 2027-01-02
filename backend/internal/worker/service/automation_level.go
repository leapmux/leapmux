package service

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/automation"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/validate"
)

// What a client reads about an Automation and about its runs. Every text of a command, of Git, and of a program is clean
// already: the code that stored it called shellwrap.CleanOutput.

// allLevels returns the level of each Automation of the present owner, also of one that an agent deleted and whose entry
// the user did not dismiss.
func (e *AutomationEngine) allLevels(ctx context.Context) ([]*leapmuxv1.Automation, error) {
	ownerID, ok := userid.OwnerFilter(e.svc.RegisteredBy())
	if !ok {
		return nil, nil
	}
	rows, err := e.svc.Queries.ListShownAutomations(ctx, db.ListShownAutomationsParams{OwnerUserID: ownerID, HubUrl: e.svc.sshHubScopeURL()})
	if err != nil {
		return nil, fmt.Errorf("list the Automations: %w", err)
	}
	levels := make([]*leapmuxv1.Automation, len(rows))
	for i := range rows {
		if levels[i], err = e.level(ctx, &rows[i]); err != nil {
			return nil, err
		}
	}
	return levels, nil
}

// level is what the lists and Needs Attention show about an Automation. Each change of it goes to each device, so it has no
// long text.
func (e *AutomationEngine) level(ctx context.Context, row *db.Automation) (*leapmuxv1.Automation, error) {
	spec, err := decodeAutomationSpec(*row)
	if err != nil {
		return nil, err
	}
	q, now, launch := e.svc.Queries, e.svc.Clock.Now(), spec.GetLaunch()
	level := &leapmuxv1.Automation{
		AutomationId: row.ID, WorkspaceId: row.WorkspaceID, Revision: uint64(row.Revision), Name: spec.GetName(),
		PermissionPreset: launch.GetPermissionPreset(),
		PermissionMode:   launch.GetOptions()[agent.OptionIDPermissionMode], RepositoryKey: e.repositoryKeyOf(row.ID, launch),
		CreatedAt: timestamppb.New(row.CreatedAt.Time), UpdatedAt: timestamppb.New(row.UpdatedAt.Time),
		Runs: uint32(row.DeletedRuns), TidiesMemory: spec.GetTidiesMemory(),
	}
	if term := spec.GetTerminal(); term != nil {
		start, size := commandStart(term.GetCommand())
		level.Terminal = &leapmuxv1.AutomationTerminalState{CommandStart: start, CommandBytes: size}
	} else {
		level.AgentProvider = e.svc.programOf(ctx, launch)
	}
	if level.CreatedBy, err = decodeAgentActor(row.CreatedBy); err != nil {
		return nil, err
	}
	for _, ancestor := range row.Ancestors {
		level.Ancestors = append(level.Ancestors, &leapmuxv1.AutomationAncestor{AutomationId: ancestor.ID, Name: ancestor.Name})
	}
	if row.News != nil {
		level.News = *row.News
		if level.NewsBy, err = decodeAgentActor(row.NewsBy); err != nil {
			return nil, err
		}
	}
	// A deleted Automation keeps its pause for a restore, and it has nothing that somebody could resume.
	if row.PauseReason != nil && level.GetNews() != newsDeleted {
		level.PauseReason = *row.PauseReason
	}
	open, err := q.ListOpenRunsOfAutomation(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("list the open runs of an Automation: %w", err)
	}
	for i := range open {
		if !open[i].EndedAt.Valid {
			level.WorkingRuns++
		}
	}
	if level.Events, err = e.eventStates(ctx, row, spec, open); err != nil {
		return nil, err
	}
	if level.Condition, err = e.conditionState(ctx, row, spec); err != nil {
		return nil, err
	}
	if level.RunAlerts, err = e.runAlerts(ctx, row, open); err != nil {
		return nil, err
	}
	snoozes, err := q.ListAutomationSnoozes(ctx, db.ListAutomationSnoozesParams{AutomationID: row.ID, Now: sqltime.NewSQLiteTime(now)})
	if err != nil {
		return nil, fmt.Errorf("list the hidden entries of an Automation: %w", err)
	}
	for _, snooze := range snoozes {
		level.Snoozes = append(level.Snoozes, &leapmuxv1.AutomationSnooze{Entry: snooze.Entry, Until: timestamppb.New(snooze.SnoozedUntil.Time)})
	}
	replaced, err := q.CountReplacedAutomationSpecs(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("count the earlier versions of an Automation: %w", err)
	}
	level.EarlierVersions = uint32(replaced)
	return level, nil
}

func decodeAgentActor(stored []byte) (*leapmuxv1.AgentActor, error) {
	if stored == nil {
		return nil, nil
	}
	actor := &leapmuxv1.AgentActor{}
	if err := proto.Unmarshal(stored, actor); err != nil {
		return nil, fmt.Errorf("decode the agent behind an Automation: %w", err)
	}
	return actor, nil
}

// programOf returns the program that an agent of a launch starts now. A role gives it when the launch does not.
func (svc *Service) programOf(ctx context.Context, launch *leapmuxv1.AgentLaunch) leapmuxv1.AgentProvider {
	provider := launch.GetAgentProvider()
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && launch.GetRoleId() != "" && svc.AccountStore != nil {
		if view, err := svc.AccountStore.View(ctx); err == nil {
			role, _ := view.Object(seal.MemoryObjectPrefix + launch.GetRoleId())
			if agents := role.Object.GetMemoryRole().GetAgents(); len(agents) > 0 {
				provider = agents[0].GetProvider()
			}
		}
	}
	return agent.ProviderOrDefault(provider)
}

// eventStates returns what LeapMux knows about each event of a spec now. The open runs are the ones of the Automation.
func (e *AutomationEngine) eventStates(ctx context.Context, row *db.Automation, spec *leapmuxv1.AutomationSpec, open []db.AutomationRun) ([]*leapmuxv1.AutomationEventState, error) {
	stored, err := e.svc.Queries.ListAutomationEvents(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("list the events of an Automation: %w", err)
	}
	startsRuns := row.WorkspaceState == workspaceReady && row.PauseReason == nil
	sharesFolder := runsShareFolder(spec.GetLaunch())
	states := make([]*leapmuxv1.AutomationEventState, len(spec.GetEvents()))
	for i, event := range spec.GetEvents() {
		state := &leapmuxv1.AutomationEventState{EventId: event.GetEventId(), Title: automation.EventTitle(event)}
		states[i] = state
		if webhook := event.GetWebhook(); webhook != nil {
			info, err := e.webhookEventState(ctx, row.ID, event.GetEventId(), webhook)
			if err != nil {
				return nil, err
			}
			state.Kind = &leapmuxv1.AutomationEventState_Webhook{Webhook: info}
			continue
		}
		check := event.GetCheck()
		if check != nil {
			start, size := commandStart(check.GetCommand())
			state.Kind = &leapmuxv1.AutomationEventState_Check{Check: &leapmuxv1.AutomationCheckState{
				CommandStart: start, CommandBytes: size, IntervalSeconds: check.GetIntervalSeconds(),
			}}
		} else {
			state.Kind = &leapmuxv1.AutomationEventState_Time{Time: event.GetTime()}
		}
		at := slices.IndexFunc(stored, func(s db.AutomationEvent) bool { return s.EventID == event.GetEventId() })
		if at < 0 {
			continue // The Automation is deleted, and only its entry is left.
		}
		now := &stored[at]
		if startsRuns && (check == nil || runInTheWay(open, now.EventID, sharesFolder) == nil) {
			state.NextDueAt = timestamppb.New(now.NextDueAt.Time)
		}
		if check == nil {
			continue
		}
		if now.Failures >= contracts.AutomationCheckFailuresBeforeNotice {
			state.FailingSince, state.Failure = timestamppb.New(now.FailingSince.Time), now.Failure
		}
		unsolved, err := readUnsolvedRuns(ctx, e.svc.Queries, row.ID, now.EventID, now.SolvedAfterRun.Int64)
		if err != nil {
			return nil, err
		}
		if unsolved.isPaused() {
			state.PausedSince = timestamppb.New(unsolved.pausedSince)
		}
	}
	return states, nil
}

// commandStart returns the start of a command for a list, and the size of the whole command.
func commandStart(command string) (start string, size uint32) {
	return validate.TruncateToBytes(command, contracts.AutomationCommandStartBytes), uint32(len(command))
}

// conditionState returns what LeapMux knows about the condition, or nil without one. While it fails, each event whose
// newest line says so waits for Try Again.
func (e *AutomationEngine) conditionState(ctx context.Context, row *db.Automation, spec *leapmuxv1.AutomationSpec) (*leapmuxv1.AutomationConditionState, error) {
	if spec.GetOnlyIf() == nil {
		return nil, nil
	}
	state := &leapmuxv1.AutomationConditionState{}
	state.CommandStart, state.CommandBytes = commandStart(spec.GetOnlyIf().GetCommand())
	if !row.ConditionFailingSince.Valid {
		return state, nil
	}
	state.FailingSince, state.Failure = timestamppb.New(row.ConditionFailingSince.Time), row.ConditionFailure
	var newest *db.AutomationRun
	for _, event := range spec.GetEvents() {
		line, err := newestLineOfEvent(ctx, e.svc.Queries, row.ID, event.GetEventId())
		if err != nil {
			return nil, err
		}
		if line == nil || line.Status != lineConditionFailed {
			continue
		}
		state.StoppedEvents++
		if newest == nil || line.Sequence > newest.Sequence {
			newest, state.EventTitle = line, automation.EventTitle(event)
		}
	}
	return state, nil
}

// runsForClient returns lines of the list of an Automation as a client gets them.
func (e *AutomationEngine) runsForClient(ctx context.Context, lines []db.AutomationRun) ([]*leapmuxv1.AutomationRun, error) {
	var ids db.ListOpenRunTabIDsAmongParams
	for i := range lines {
		if lines[i].AgentID != "" {
			ids.Ids = append(ids.Ids, lines[i].AgentID)
		} else if lines[i].TerminalID != "" {
			ids.TerminalIds = append(ids.TerminalIds, lines[i].TerminalID)
		}
	}
	open, err := e.svc.Queries.ListOpenRunTabIDsAmong(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list the open tabs of the runs: %w", err)
	}
	base, err := e.svc.scratchBase()
	if err != nil {
		return nil, err
	}
	runs := make([]*leapmuxv1.AutomationRun, len(lines))
	for i := range lines {
		runs[i] = e.runForClient(&lines[i], slices.Contains(open, lines[i].TabID), base)
	}
	return runs, nil
}

// runForClient is runsForClient for one line. hasTab says that the main tab is open.
func (e *AutomationEngine) runForClient(line *db.AutomationRun, hasTab bool, scratchBase string) *leapmuxv1.AutomationRun {
	run := &leapmuxv1.AutomationRun{
		RunId: line.ID, AutomationId: line.AutomationID, EventId: line.EventID, Status: line.Status, Branch: line.Branch, Title: line.Title,
		PlannedAt: optionalTimestamp(line.PlannedAt), Text: line.CauseText, LastReply: line.LastReply, Failure: line.Failure,
		AddedLines: int32(line.AddedLines), DeletedLines: int32(line.DeletedLines),
		StartedAt: timestamppb.New(line.StartedAt.Time), EndedAt: optionalTimestamp(line.EndedAt),
		ProgramOpen: line.EndedAt.Valid && !line.ReleasedAt.Valid, UserWrote: line.UserInputAt.Valid, Notice: line.Notice,
	}
	if line.ExitCode.Valid {
		run.ExitCode = new(int32(line.ExitCode.Int64))
	}
	// The tab of a run that starts does not exist yet.
	if hasTab || line.Status == runStarting {
		run.AgentId = line.AgentID
		run.TerminalId = line.TerminalID
	}
	if line.TerminalID != "" {
		run.Terminal = &leapmuxv1.AutomationTerminal{Command: line.TerminalCommand, Shell: line.TerminalShell}
		if line.CommandExitCode.Valid {
			run.CommandExitCode = new(int32(line.CommandExitCode.Int64))
		}
	}
	waits, deadline := e.liveRun(line)
	run.WaitsForUser = waits
	if deadline != nil {
		run.Deadline = timestamppb.New(*deadline)
	}
	for _, folder := range line.Folders {
		if folder.Kept == "" {
			continue
		}
		kept := &leapmuxv1.AutomationRunFolder{Path: folder.Worktree, Reason: folder.Kept, AgentTitle: folder.Title, DeletionFailed: folder.DeletionFailed}
		if folder.ScratchID != "" {
			kept.Path, kept.Scratch = filepath.Join(scratchBase, folder.ScratchID), true
		}
		run.KeptFolders = append(run.KeptFolders, kept)
	}
	return run
}

func optionalTimestamp(at sqltime.SQLiteNullTime) *timestamppb.Timestamp {
	if !at.Valid {
		return nil
	}
	return timestamppb.New(at.Time)
}
