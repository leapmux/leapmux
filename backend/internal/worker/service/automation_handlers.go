package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The calls of WorkerAutomationService. The engine and the saves have the rules. A handler reads the request, calls one of
// them, and shows the result.

const (
	runsPageDefault = 50
	runsPageMax     = 200
)

var (
	errRunGone       = &rpcStatusError{code: codes.NotFound, message: "This run does not exist any more."}
	errPinsUnknown   = &rpcStatusError{code: codes.Unavailable, message: "This machine has no connection to the Hub, so it does not know which runs have a pinned tab. Try again when it is online."}
	errNoCommand     = &rpcStatusError{code: codes.InvalidArgument, message: "The request has no command."}
	errUnknownChange = &rpcStatusError{code: codes.InvalidArgument, message: "kind must be PAUSE, RESUME, or DELETE."}
)

func registerAutomationHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, dispatchPlain, svc.handleListAutomations)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, dispatchPlain, svc.handleGetAutomation)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceListAutomationVersionsProcedure, dispatchPlain, svc.handleListAutomationVersions)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure, dispatchPlain, svc.handleListAutomationRuns)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceGetAutomationSettingsProcedure, dispatchPlain, svc.handleGetAutomationSettings)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServicePreviewAutomationTimeProcedure, dispatchPlain, svc.handlePreviewAutomationTime)

	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure, dispatchTracked, svc.handleSaveAutomation)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceRestoreAutomationProcedure, dispatchTracked, svc.handleRestoreAutomation)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure, dispatchTracked, svc.handleRunAutomation)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure, dispatchTracked, svc.handleStopAutomationRun)
	// A deletion, a command, and a round can take minutes. The shutdown ends each of them and waits for it itself, so it must
	// not wait for these calls also.
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, dispatchPlain, svc.handleChangeAutomationState)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure, dispatchPlain, svc.handleTestAutomationCommand)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, dispatchPlain, svc.handleRetryAutomationEvent)

	registerUserOnly(d, leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, dispatchTracked, svc.handleSetAutomationNotice)
	registerUserOnly(d, leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure, dispatchTracked, svc.handleSetAutomationSettings)
	registerAutomationWebhookHandlers(d, svc)
}

// sendAutomationError answers with the refusal in err. For a fault of this machine, what says in the log what failed.
func sendAutomationError(sender channel.ResponseWriter, what string, err error) {
	if status, isStatus := errors.AsType[*rpcStatusError](err); isStatus {
		sendStatusError(sender, status)
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		_ = sender.SendError(int32(codes.Canceled), "The call ended before this machine finished.")
		return
	}
	slog.Error("a call of the Automations failed", "call", what, "error", err)
	sendInternalError(sender, "LeapMux could not "+what+".")
}

func (svc *Service) handleListAutomations(ctx context.Context, _ channel.Caller, _ *leapmuxv1.ListAutomationsRequest, sender channel.ResponseWriter) {
	levels, err := svc.automations.allLevels(ctx)
	if err != nil {
		sendAutomationError(sender, "read the Automations", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListAutomationsResponse{Automations: levels})
}

func (svc *Service) handleGetAutomation(ctx context.Context, _ channel.Caller, r *leapmuxv1.GetAutomationRequest, sender channel.ResponseWriter) {
	response, err := svc.getAutomation(ctx, r.GetAutomationId())
	if err != nil {
		sendAutomationError(sender, "read the Automation", err)
		return
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) getAutomation(ctx context.Context, automationID string) (*leapmuxv1.GetAutomationResponse, error) {
	row, err := svc.shownAutomation(ctx, svc.Queries, automationID)
	if err != nil {
		return nil, err
	}
	response := &leapmuxv1.GetAutomationResponse{}
	if response.Automation, err = svc.automations.level(ctx, &row); err != nil {
		return nil, err
	}
	if response.Spec, err = decodeAutomationSpec(row); err != nil {
		return nil, err
	}
	machine, _, _ := svc.Identity()
	if response.File, err = automationfile.Write(response.GetSpec(), machine, svc.roleNames(ctx)); err != nil {
		return nil, fmt.Errorf("write the file of an Automation: %w", err)
	}
	folders, err := svc.Queries.CountScratchFoldersOfAutomation(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("count the scratch folders of an Automation: %w", err)
	}
	response.ScratchFolders = uint32(folders)
	response.EarlierVersions, response.TotalDifferences, err = svc.earlierVersions(ctx, &row)
	return response, err
}

func (svc *Service) handleListAutomationVersions(ctx context.Context, _ channel.Caller, r *leapmuxv1.ListAutomationVersionsRequest, sender channel.ResponseWriter) {
	versions, hasMore, err := svc.listAutomationVersions(ctx, r)
	if err != nil {
		sendAutomationError(sender, "read the earlier versions", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListAutomationVersionsResponse{Versions: versions, HasMore: hasMore})
}

// roleNames returns a function that gives the name of a role, or "" for one that this machine does not know.
func (svc *Service) roleNames(ctx context.Context) func(roleID string) string {
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		return nil // The file then has the IDs, and it is still complete.
	}
	return func(roleID string) string {
		if view.IsDeleted(seal.MemoryObjectPrefix + roleID) {
			return ""
		}
		role, _ := view.Object(seal.MemoryObjectPrefix + roleID)
		return role.Object.GetMemoryRole().GetName()
	}
}

func (svc *Service) handleListAutomationRuns(ctx context.Context, _ channel.Caller, r *leapmuxv1.ListAutomationRunsRequest, sender channel.ResponseWriter) {
	runs, hasMore, err := svc.listAutomationRuns(ctx, r)
	if err != nil {
		sendAutomationError(sender, "read the runs", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListAutomationRunsResponse{Runs: runs, HasMore: hasMore})
}

func (svc *Service) listAutomationRuns(ctx context.Context, r *leapmuxv1.ListAutomationRunsRequest) (runs []*leapmuxv1.AutomationRun, hasMore bool, err error) {
	if _, _, err := svc.automationOf(ctx, r.GetAutomationId()); err != nil {
		return nil, false, err
	}
	before := int64(math.MaxInt64)
	if r.GetBeforeRunId() != "" {
		last, err := svc.Queries.GetAutomationRun(ctx, r.GetBeforeRunId())
		if errors.Is(err, sql.ErrNoRows) || err == nil && last.AutomationID != r.GetAutomationId() {
			return nil, false, errRunGone
		}
		if err != nil {
			return nil, false, fmt.Errorf("read the last run of a page: %w", err)
		}
		before = last.Sequence
	}
	size := int64(min(cmp.Or(r.GetPageSize(), runsPageDefault), runsPageMax))
	lines, err := svc.Queries.ListAutomationRuns(ctx, db.ListAutomationRunsParams{AutomationID: r.GetAutomationId(), Before: before, Runs: size + 1})
	if err != nil {
		return nil, false, fmt.Errorf("list the runs of an Automation: %w", err)
	}
	if hasMore = int64(len(lines)) > size; hasMore {
		lines = lines[:size]
	}
	runs, err = svc.automations.runsForClient(ctx, lines)
	return runs, hasMore, err
}

func (svc *Service) handleGetAutomationSettings(ctx context.Context, _ channel.Caller, _ *leapmuxv1.GetAutomationSettingsRequest, sender channel.ResponseWriter) {
	keep, err := svc.automationKeepRuns(ctx)
	if err != nil {
		sendAutomationError(sender, "read the settings of the Automations", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.GetAutomationSettingsResponse{Settings: &leapmuxv1.AutomationSettings{KeepRuns: uint32(keep)}})
}

func (svc *Service) handleSetAutomationSettings(ctx context.Context, _ channel.Caller, r *leapmuxv1.SetAutomationSettingsRequest, sender channel.ResponseWriter) {
	deleted, err := svc.setAutomationSettings(ctx, r)
	if err != nil {
		sendAutomationError(sender, "store the settings of the Automations", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.SetAutomationSettingsResponse{DeletedRuns: deleted})
}

// setAutomationSettings returns how many runs the new number deletes. Only the Hub knows the pinned tabs, so a dry run needs
// it. A save works without it, and the cleanup waits for the next connection.
func (svc *Service) setAutomationSettings(ctx context.Context, r *leapmuxv1.SetAutomationSettingsRequest) (deleted uint32, err error) {
	keep := r.GetSettings().GetKeepRuns()
	if r.GetSettings() == nil || keep > contracts.AutomationKeepRunsMax {
		return 0, &rpcStatusError{code: codes.InvalidArgument, message: fmt.Sprintf("keep_runs must be %d to %d, or 0 for every run.", contracts.AutomationKeepRunsMin, contracts.AutomationKeepRunsMax)}
	}
	if svc.hubConnected() {
		old, err := svc.automations.oldRuns(ctx, int64(keep))
		if err != nil && r.GetDryRun() {
			return 0, err
		}
		if err != nil {
			slog.Warn("count the runs that a new setting deletes failed", "error", err)
		}
		deleted = uint32(len(old))
	} else if r.GetDryRun() {
		return 0, errPinsUnknown
	}
	if r.GetDryRun() {
		return deleted, nil
	}
	if err := svc.Queries.SetAutomationKeepRuns(ctx, db.SetAutomationKeepRunsParams{KeepRuns: int64(keep), UpdatedAt: sqltime.NewSQLiteTime(svc.Clock.Now())}); err != nil {
		return 0, fmt.Errorf("store how many runs stay: %w", err)
	}
	svc.automations.cleanUpSoon()
	return deleted, nil
}

func (svc *Service) handlePreviewAutomationTime(_ context.Context, _ channel.Caller, r *leapmuxv1.PreviewAutomationTimeRequest, sender channel.ResponseWriter) {
	sendProtoResponse(sender, svc.previewAutomationTime(r.GetTime()))
}

// previewAutomationTime calculates the next start of a schedule as a save does.
func (svc *Service) previewAutomationTime(requested *leapmuxv1.AutomationSchedule) *leapmuxv1.PreviewAutomationTimeResponse {
	spec := &leapmuxv1.AutomationSpec{Events: []*leapmuxv1.AutomationEvent{{Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{
		Expression: requested.GetExpression(), TimeZone: requested.GetTimeZone(), RandomDelaySeconds: requested.GetRandomDelaySeconds(),
	}}}}}
	schedule := spec.GetEvents()[0].GetTime()
	if faults := append(svc.fillInZones(spec), automationfile.CheckTime(schedule)...); len(faults) > 0 {
		return &leapmuxv1.PreviewAutomationTimeResponse{Fault: faults[0].Text}
	}
	plan, err := planOf(schedule)
	if err != nil {
		return &leapmuxv1.PreviewAutomationTimeResponse{Fault: err.Error()}
	}
	planned, exists := plan.schedule.Next(svc.Clock.Now())
	if !exists {
		return &leapmuxv1.PreviewAutomationTimeResponse{Fault: "This schedule has no time in the next years."}
	}
	return &leapmuxv1.PreviewAutomationTimeResponse{PlannedAt: timestamppb.New(planned), LatestAt: timestamppb.New(plan.lastStart(planned))}
}

func (svc *Service) handleSaveAutomation(ctx context.Context, caller channel.Caller, r *leapmuxv1.SaveAutomationRequest, sender channel.ResponseWriter) {
	response := &leapmuxv1.SaveAutomationResponse{}
	author, err := svc.authorOf(ctx, caller)
	var saved saveResult
	if err == nil {
		saved, err = svc.saveAutomation(ctx, author, r)
	}
	if err == nil {
		response.Automation, response.Faults, err = svc.savedForClient(ctx, saved)
	}
	if err != nil {
		sendAutomationError(sender, "save the Automation", err)
		return
	}
	sendProtoResponse(sender, response)
}

// savedForClient returns the level of a saved Automation, or the faults of a save that stored nothing.
func (svc *Service) savedForClient(ctx context.Context, saved saveResult) (*leapmuxv1.Automation, []*leapmuxv1.AutomationFault, error) {
	if saved.row == nil {
		faults := make([]*leapmuxv1.AutomationFault, len(saved.faults))
		for i, fault := range saved.faults {
			faults[i] = &leapmuxv1.AutomationFault{Field: fault.Field, Text: fault.Text}
		}
		return nil, faults, nil
	}
	level, err := svc.automations.level(ctx, saved.row)
	return level, nil, err
}

func (svc *Service) handleRestoreAutomation(ctx context.Context, caller channel.Caller, r *leapmuxv1.RestoreAutomationRequest, sender channel.ResponseWriter) {
	response := &leapmuxv1.RestoreAutomationResponse{}
	author, err := svc.authorOf(ctx, caller)
	var saved saveResult
	if err == nil {
		saved, err = svc.restoreAutomation(ctx, author, r)
	}
	if err == nil {
		response.Automation, response.Faults, err = svc.savedForClient(ctx, saved)
	}
	if err != nil {
		sendAutomationError(sender, "restore the Automation", err)
		return
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) handleChangeAutomationState(ctx context.Context, caller channel.Caller, r *leapmuxv1.ChangeAutomationStateRequest, sender channel.ResponseWriter) {
	response, err := svc.changeAutomationState(ctx, caller, r)
	if err != nil {
		sendAutomationError(sender, "change the state of the Automation", err)
		return
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) handleRunAutomation(ctx context.Context, caller channel.Caller, r *leapmuxv1.RunAutomationRequest, sender channel.ResponseWriter) {
	run, err := svc.automations.RunNow(ctx, caller, r.GetAutomationId(), r.GetRequestId(), r.GetText())
	if err != nil {
		sendQueueError(sender, err) // The text can go into the queue of an agent.
		return
	}
	svc.sendRun(ctx, run, sender, func(run *leapmuxv1.AutomationRun) {
		sendProtoResponse(sender, &leapmuxv1.RunAutomationResponse{Run: run})
	})
}

func (svc *Service) handleStopAutomationRun(ctx context.Context, _ channel.Caller, r *leapmuxv1.StopAutomationRunRequest, sender channel.ResponseWriter) {
	run, err := svc.stopAutomationRun(ctx, r.GetRunId())
	if err != nil {
		sendAutomationError(sender, "stop the run", err)
		return
	}
	svc.sendRun(ctx, run, sender, func(run *leapmuxv1.AutomationRun) {
		sendProtoResponse(sender, &leapmuxv1.StopAutomationRunResponse{Run: run})
	})
}

func (svc *Service) stopAutomationRun(ctx context.Context, runID string) (*db.AutomationRun, error) {
	run, err := svc.Queries.GetAutomationRun(ctx, runID)
	if err == nil {
		// The run of another owner of this machine does not exist for this one.
		if _, _, err = svc.automationOf(ctx, run.AutomationID); err == nil {
			err = svc.automations.stopRun(ctx, runID)
		}
	}
	if err == nil {
		run, err = svc.Queries.GetAutomationRun(ctx, runID)
	}
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errAutomationGone) {
		return nil, errRunGone
	}
	return &run, err
}

func (svc *Service) sendRun(ctx context.Context, run *db.AutomationRun, sender channel.ResponseWriter, send func(*leapmuxv1.AutomationRun)) {
	runs, err := svc.automations.runsForClient(ctx, []db.AutomationRun{*run})
	if err != nil {
		sendAutomationError(sender, "read the run", err)
		return
	}
	send(runs[0])
}

func (svc *Service) handleTestAutomationCommand(ctx context.Context, _ channel.Caller, r *leapmuxv1.TestAutomationCommandRequest, sender channel.ResponseWriter) {
	outcome, err := svc.automations.testCommand(ctx, r)
	if err != nil {
		sendAutomationError(sender, "test the command", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.TestAutomationCommandResponse{Outcome: outcome})
}

// testCommand runs a check or a condition as a round does, and stores nothing. The end of the call and the shutdown of the
// Worker end the command.
func (e *AutomationEngine) testCommand(ctx context.Context, r *leapmuxv1.TestAutomationCommandRequest) (*leapmuxv1.AutomationCommandOutcome, error) {
	command := cmp.Or(r.GetCheck().GetCommand(), r.GetOnlyIf().GetCommand())
	if strings.TrimSpace(command) == "" {
		return nil, errNoCommand
	}
	done, ok := e.work.Begin(nil)
	if !ok {
		return nil, context.Canceled
	}
	defer done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	if r.GetCheck() != nil {
		return e.runCheck(ctx, r.GetCheck(), r.GetLaunch())
	}
	return e.askCondition(ctx, r.GetOnlyIf(), r.GetLaunch())
}

func (svc *Service) handleRetryAutomationEvent(ctx context.Context, caller channel.Caller, r *leapmuxv1.RetryAutomationEventRequest, sender channel.ResponseWriter) {
	if err := svc.automations.Retry(ctx, caller, r.GetAutomationId(), r.GetEventId()); err != nil {
		sendAutomationError(sender, "handle the event", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.RetryAutomationEventResponse{})
}

func (svc *Service) handleSetAutomationNotice(ctx context.Context, _ channel.Caller, r *leapmuxv1.SetAutomationNoticeRequest, sender channel.ResponseWriter) {
	var err error
	switch change := r.GetChange().(type) {
	case *leapmuxv1.SetAutomationNoticeRequest_Dismiss:
		err = svc.dismissAutomationEntry(ctx, r.GetAutomationId(), change.Dismiss, r.GetExpectedRevision())
	case *leapmuxv1.SetAutomationNoticeRequest_Snooze:
		err = svc.snoozeAutomationEntry(ctx, r.GetAutomationId(), change.Snooze, r.GetExpectedRevision())
	default:
		err = errNoSuchEntry
	}
	if err != nil {
		sendAutomationError(sender, "hide the entry", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.SetAutomationNoticeResponse{})
}
