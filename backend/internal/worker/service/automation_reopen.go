package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// reopenedTab is a closed agent of an Automation run whose tab the user reopens. A closed agent never takes an input again,
// so the reopened tab gets a new agent with a copy of the transcript. This one takes the place of the closed agent in the
// run, and then each rule of the run holds for it: an ended run starts its program only with a message of the user, the
// next run closes it, and so does the cleanup.
type reopenedTab struct {
	runID    string
	closedID string
	// isOwn says that the closed agent is the own agent of the run.
	isOwn bool
	// openers are the agents that opened the closed agent. The own agent of a run has none.
	openers channel.CallingAgents
}

// checkReopening refuses a request that cannot reopen a tab.
func checkReopening(caller channel.Caller, r *leapmuxv1.OpenAgentRequest) error {
	if r.GetReopenedAgentId() == "" {
		return nil
	}
	// Only the user continues an ended run, so no agent takes the place of another one in it.
	if len(caller.Agents) > 0 {
		return &rpcStatusError{code: codes.PermissionDenied, message: msgReopenByAgent}
	}
	if _, resumes := r.GetSessionSource().(*leapmuxv1.OpenAgentRequest_ResumeSessionId); !resumes {
		return &rpcStatusError{code: codes.InvalidArgument, message: "reopened_agent_id requires resume_session_id"}
	}
	return nil
}

// readReopenedTab returns the place that the new agent of a reopened tab takes, or nil for an ordinary tab. It ends the run
// of a closed own agent: the engine does the same, but it hears of the close only a moment later.
//
// A run without the tab of its own agent stops at each input (see readRunState). So an opened agent whose run has no such
// tab gets an ordinary tab, because its program would never answer.
func (svc *Service) readReopenedTab(ctx context.Context, closedID string) (*reopenedTab, error) {
	if closedID == "" {
		return nil, nil
	}
	run, err := runOfTab(ctx, svc.Queries, closedID)
	if err != nil || run == nil {
		return nil, err
	}
	closed, err := svc.getAgentByID(ctx, closedID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) { // The Worker deletes the rows of old closed agents.
		return nil, fmt.Errorf("read the closed agent of a run: %w", err)
	}
	if err == nil && !closed.ClosedAt.Valid {
		return nil, errNativeSessionAlreadyOpen
	}
	tab := &reopenedTab{runID: run.ID, closedID: closedID, isOwn: run.AgentID == closedID, openers: closed.OpenedByAgents}
	if tab.isOwn {
		if err := svc.automations.stopRun(ctx, run.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("end the run of a closed tab: %w", err)
		}
		return tab, nil
	}
	own, err := svc.getAgentByID(ctx, run.AgentID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && own.ClosedAt.Valid {
		return nil, nil
	}
	return tab, err
}

// takePlace puts the new agent into the place of the closed one, in the transaction that stores the new agent. So the run
// never has an agent without a tab, and no other agent loses its run.
func (tab *reopenedTab) takePlace(ctx context.Context, svc *Service, q *db.Queries, agent channel.CallingAgent) error {
	// The cleanup reads the run in a write transaction after its claim. So one of the two always sees the other.
	if svc.automations.claims.isClaimed(tab.runID) {
		return &rpcStatusError{code: codes.FailedPrecondition, message: msgRunIsDeleted}
	}
	if tab.isOwn {
		if err := tab.takeRun(ctx, q, agent.ID); err != nil {
			return err
		}
	}
	// The closed agent stands behind what it opened, and the new one does so from now on.
	if err := errors.Join(
		q.ReplaceOpenerOfAgents(ctx, db.ReplaceOpenerOfAgentsParams{ClosedAgentID: tab.closedID, AgentID: agent.ID}),
		q.ReplaceOpenerOfTerminals(ctx, db.ReplaceOpenerOfTerminalsParams{ClosedAgentID: tab.closedID, AgentID: agent.ID}),
	); err != nil {
		return fmt.Errorf("replace a closed agent of a run as the opener: %w", err)
	}
	if !tab.isOwn {
		return nil
	}
	// The closed agent stays a part of the run: a page of the browser and a message that it sent still refer to it.
	if err := q.SetOpenersOfAgent(ctx, db.SetOpenersOfAgentParams{ID: tab.closedID, OpenedByAgents: channel.CallingAgents{agent}}); err != nil {
		return fmt.Errorf("keep a closed agent in its run: %w", err)
	}
	return nil
}

// takeRun makes the new agent the own one of the run.
func (tab *reopenedTab) takeRun(ctx context.Context, q *db.Queries, agentID string) error {
	run, err := q.GetAutomationRun(ctx, tab.runID)
	if errors.Is(err, sql.ErrNoRows) {
		return errAutomationGone
	}
	if err != nil {
		return fmt.Errorf("read the run of a reopened tab: %w", err)
	}
	// The ID in a folder stays, because a file in the worktree has it also (see markWorktree).
	if i := stored.FolderOfTab(run.Folders, tab.closedID); i >= 0 {
		run.Folders[i].IsOwn = true
	}
	changed, err := q.ReplaceOwnAgentOfRun(ctx, db.ReplaceOwnAgentOfRunParams{ID: run.ID, ClosedAgentID: tab.closedID, AgentID: agentID, Folders: run.Folders})
	if err != nil {
		return fmt.Errorf("give a run its reopened agent: %w", err)
	}
	if changed == 0 {
		return errRunWorksAgain
	}
	return nil
}

// finishReopening does what follows takePlace after the commit, before anybody knows the new tab. The queue of an ended run
// gets its pause. After a stop of the Worker in between, decideAfterRestart does the same.
func (svc *Service) finishReopening(ctx context.Context, tab *reopenedTab, agentID string) {
	run, err := svc.Queries.GetAutomationRun(ctx, tab.runID)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		slog.Error("read the run of a reopened tab failed", "run_id", tab.runID, "error", err)
		return
	}
	if run.ReleasedAt.Valid {
		svc.automations.holdQueues(ctx, &run, []string{agentID})
	}
	svc.publishAgentsOfRun(ctx, run.ID)
	svc.automations.publishRuns(run.AutomationID)
}

// waitsForUserAfterReopening reports whether the start of a new agent ends before its program, because the user reopened a
// tab of an ended run. This holds also while the run still has an open program, which is no reason to start another one. The
// creation is complete then: the agent resumes a session in a folder that exists, so a message starts the program as after
// a restart of the Worker.
//
// Every other creation that an ended run holds keeps its state, because its first start needs more than the row has (see
// interruptionRunEnded).
func (svc *Service) waitsForUserAfterReopening(ctx context.Context, op *creationOperation, agentID string) bool {
	if op == nil || !reopensTab(op.request) {
		return false
	}
	run, err := runOfTab(ctx, svc.Queries, agentID)
	return err == nil && run != nil && run.EndedAt.Valid // The start itself reports a fault.
}

// reopensTab reports whether a request opens a tab again that the user closed.
func reopensTab(request proto.Message) bool {
	r, ok := request.(*leapmuxv1.OpenAgentRequest)
	return ok && r.GetReopenedAgentId() != ""
}

// reopensTabOfCreation is reopensTab for a stored creation that is not complete.
func reopensTabOfCreation(row db.TabCreation) (bool, error) {
	if row.TabType != int64(leapmuxv1.TabType_TAB_TYPE_AGENT) {
		return false, nil
	}
	request := &leapmuxv1.OpenAgentRequest{}
	if err := proto.Unmarshal(row.RequestPayload, request); err != nil {
		return false, fmt.Errorf("decode pending tab creation request: %w", err)
	}
	return reopensTab(request), nil
}
