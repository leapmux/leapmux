package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// The refusals of Run Now. A person or an agent reads them.
var (
	errRunLedToCall   = &rpcStatusError{code: codes.FailedPrecondition, message: "A run of this Automation led to this call, so it cannot start another one."}
	errRunByHandWorks = &rpcStatusError{code: codes.FailedPrecondition, message: "A run that you started still works."}
	errRunByHandOpens = &rpcStatusError{code: codes.Unavailable, message: "The run that you started opens its tab now, so its agent cannot read this text yet. Try again in a moment."}
	errRequestIsOther = &rpcStatusError{code: codes.InvalidArgument, message: "This request ID belongs to another call."}
	errRequestID      = &rpcStatusError{code: codes.InvalidArgument, message: "request_id must have letters, digits, \"-\", and \"_\" only."}
)

// errGetsText ends the decision of Run Now without a new run, because the text goes to the agent of a run that works.
var errGetsText = errors.New("a run by hand works, so its agent gets the text")

// RunNow starts a run of an Automation by hand, also while the Automation is paused, and it never asks the condition. It
// returns the new run, or the run whose agent got the text. The first case that holds counts:
//
//  1. A repeated requestID: the first call decided, and nothing changes.
//  2. A run of this Automation led to the call: refused, because the Automation would start itself again and again.
//  3. A run by hand works: its agent gets the text as an ordinary message of the caller, and without a text the call is
//     refused. All rules for such a message count, so one of the user ends the time limit of the run.
//  4. Another run works in the same folder: refused.
//
// The error is an *rpcStatusError with a text for the caller, an error of the queue (sendQueueError), or a fault of this
// machine.
func (e *AutomationEngine) RunNow(ctx context.Context, caller channel.Caller, automationID, requestID, text string) (*db.AutomationRun, error) {
	if !tabcreation.ValidTabID(requestID) {
		return nil, errRequestID
	}
	if len(text) > contracts.AutomationRunTextMaxBytes {
		return nil, &rpcStatusError{code: codes.InvalidArgument, message: fmt.Sprintf("The text has %d bytes, and at most %d are possible.", len(text), contracts.AutomationRunTextMaxBytes)}
	}
	row, spec, err := e.svc.automationOf(ctx, automationID)
	if err != nil {
		return nil, err
	}
	if row.WorkspaceState == workspaceDeleting {
		return nil, errAutomationGone
	}

	var runID string
	var works *db.AutomationRun
	err = e.underLock(func() (then []func(), err error) {
		// Under the lock, because the same call can come twice at the same moment.
		known, err := e.runOfRequest(ctx, automationID, requestID)
		if err != nil {
			return nil, err
		}
		if known != nil {
			runID = known.ID
			return nil, nil
		}
		causedBy, err := e.svc.causeOfCall(ctx, caller, automationID)
		switch {
		case err != nil:
			return nil, err
		case !e.svc.hubConnected():
			return nil, errAutomationsOffline
		}
		cause := runCause{title: runNowTitle, text: text, causedBy: causedBy}
		then, err = e.storeDecision(ctx, automationID, "", spec.GetLaunch(), func(q *db.Queries, open []db.AutomationRun) error {
			row, err := q.GetAutomation(ctx, automationID)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return errAutomationGone
			case err != nil:
				return fmt.Errorf("read the Automation: %w", err)
			case row.WorkspaceState == workspaceDeleting || row.WorkspaceState == workspaceDeleted:
				return errAutomationGone
			case row.WorkspaceState != workspaceReady:
				return errNoWorkspaceYet
			}
			latestSpec, err := decodeAutomationSpec(row)
			if err != nil {
				return err
			}
			if latestSpec.GetTerminal() != nil && text != "" {
				return &rpcStatusError{code: codes.InvalidArgument, message: "Run Now with Text is available only for agent runs."}
			}
			sharesFolder := runsShareFolder(latestSpec.GetLaunch())
			if works = runInTheWay(open, "", false); works != nil {
				if strings.TrimSpace(text) == "" || works.TerminalID != "" {
					return errRunByHandWorks
				}
				if _, err := q.GetAgentID(ctx, works.AgentID); errors.Is(err, sql.ErrNoRows) {
					return errRunByHandOpens
				} else if err != nil {
					return fmt.Errorf("read the agent of a run: %w", err)
				}
				return errGetsText
			}
			if runInTheWay(open, "", sharesFolder) != nil {
				return errFolderInUse
			}
			if older := endedRuns(open, "", sharesFolder); len(older) > 0 {
				return closesFirst{older}
			}
			return e.insertRun(ctx, q, automationID, requestID, latestSpec, cause, e.svc.Clock.Now())
		})
		if err == nil {
			runID = requestID
			then = append(then, e.beginRun(automationID, requestID), func() { e.publishRuns(automationID) })
		}
		return then, err
	})
	if errors.Is(err, errGetsText) {
		if err := e.svc.refuseOwnCommand(ctx, caller, works.AgentID, text); err != nil {
			return nil, err
		}
		runID = works.ID
		// The message counts also when the caller leaves now, as for each other message.
		_, _, err = e.svc.enqueueForCaller(bgCtx(), caller, inputqueue.NewItem{
			ID: requestID, AgentID: works.AgentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
			Sender: agentMessageSender(caller), Text: text, ReclassifyOnEdit: true,
		}, false)
	}
	if err != nil {
		return nil, err
	}
	run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	return &run, nil
}

// causeOfCall returns the Automations whose runs led to a call that starts a run of an Automation. It refuses the call when
// this Automation is one of them, because the Automation would start itself again and again.
func (svc *Service) causeOfCall(ctx context.Context, caller channel.Caller, automationID string) (stored.IDs, error) {
	calling, err := svc.runOfCaller(ctx, caller)
	if err == nil && slices.Contains(calling.GetCausedBy(), automationID) {
		err = errRunLedToCall
	}
	return calling.GetCausedBy(), err
}

// refuseOwnCommand refuses a slash command that an agent sends to an agent behind its call, because the command could change
// permissions. agentRules has the same rule for a message that identifies its agent. Here, only the run identifies it.
func (svc *Service) refuseOwnCommand(ctx context.Context, caller channel.Caller, agentID, text string) error {
	if len(caller.Agents) == 0 {
		return nil
	}
	isCmd, err := svc.isProviderCommandForAgent(ctx, agentID, text)
	if err != nil {
		return fmt.Errorf("verify command for agent %s: %w", agentID, err)
	}
	if !isCmd {
		return nil
	}
	isBehind, err := svc.standsBehind(ctx, caller, agentID)
	if err != nil || !isBehind {
		return err
	}
	return &rpcStatusError{code: codes.PermissionDenied, message: msgCommand}
}

// runOfRequest returns what an earlier call with the same ID gave: the run with this ID, or the run whose agent got the
// text with this ID. It returns nil for a new ID.
func (e *AutomationEngine) runOfRequest(ctx context.Context, automationID, requestID string) (*db.AutomationRun, error) {
	run, err := e.svc.Queries.GetAutomationRun(ctx, requestID)
	if errors.Is(err, sql.ErrNoRows) {
		run, err = e.svc.Queries.GetRunOfInput(ctx, db.GetRunOfInputParams{AutomationID: automationID, InputID: requestID})
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("look for an earlier call: %w", err)
	case run.AutomationID != automationID:
		return nil, errRequestIsOther
	}
	return &run, nil
}

// endAllRuns ends every run of an Automation, and returns when their programs are gone. A deletion calls it after it
// stored DELETING, so no run starts any more and no input continues one. A repeated call does the rest.
func (e *AutomationEngine) endAllRuns(ctx context.Context, automationID string) error {
	open, err := e.svc.Queries.ListOpenRunsOfAutomation(ctx, automationID)
	if err != nil {
		return fmt.Errorf("list the open runs of an Automation: %w", err)
	}
	var errs error
	for i := range open {
		errs = errors.Join(errs, e.stopRun(ctx, open[i].ID))
	}
	return errors.Join(errs, e.awaitEach(ctx, automationID, e.stops.running(), e.stops.wait))
}

// awaitOpenings returns when the engine does not open the tab of a run of an Automation any more. Every run ended before.
//
// An opening finds that its run ended, and then it opens no tab. Without the row of the run, it could not find that, so a
// deletion waits here before its last step. The tabs must be closed: the opening of a tab that exists already goes on
// until then, because the user could continue the run.
func (e *AutomationEngine) awaitOpenings(ctx context.Context, automationID string) error {
	e.mu.Lock()
	openings := maps.Clone(e.openings)
	e.mu.Unlock()
	return e.awaitEach(ctx, automationID, slices.Collect(maps.Keys(openings)), func(ctx context.Context, runID string) error {
		select {
		case <-openings[runID]:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

// awaitEach calls wait for each of these runs that belongs to an Automation.
func (e *AutomationEngine) awaitEach(ctx context.Context, automationID string, runIDs []string, wait func(ctx context.Context, runID string) error) error {
	var errs error
	for _, runID := range runIDs {
		run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
		if err == nil && run.AutomationID == automationID {
			err = wait(ctx, runID)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			errs = errors.Join(errs, fmt.Errorf("wait for a run that ends: %w", err))
		}
	}
	return errs
}
