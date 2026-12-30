package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// runOfCaller returns the Automation run that a call belongs to, or nil. The nearest agent of the call counts. These
// answers come in this order:
//
//   - The run that a sibling Worker states for a call that it relays. Only the Worker of a run has its rows.
//   - The run of this Worker that owns the nearest agent. A shell that a second agent restarted acts for agents of
//     different runs.
//   - The run stored with a tab at its creation or when its Automation was deleted (opened_by_run). That covers a tab
//     opened from another Worker, a child tab opened by a terminal, and a tab that outlived its Automation (see
//     keepRunOfTab).
//
// The result can be the message of the call itself, so nobody may change it.
func (svc *Service) runOfCaller(ctx context.Context, caller channel.Caller) (*leapmuxv1.CallingRun, error) {
	if caller.Run != nil || len(caller.Agents) == 0 {
		return caller.Run, nil
	}
	tabs := make([]string, 0, len(caller.Agents)+1)
	for _, opener := range caller.Agents {
		tabs = append(tabs, opener.ID)
	}
	for _, agentID := range tabs {
		run, err := runOfTab(ctx, svc.Queries, agentID)
		if err != nil {
			return nil, err
		}
		if run != nil {
			return callingRunOf(ctx, svc.Queries, run)
		}
	}
	for _, tabID := range append(tabs, caller.SourceTabID) {
		run, err := statedRunOfTab(ctx, svc.Queries, tabID)
		if err != nil || run != nil {
			return run, err
		}
	}
	return nil, nil
}

// callingRunOf states a run of this Worker. It returns nil when somebody deleted the Automation a moment ago.
func callingRunOf(ctx context.Context, q *db.Queries, run *db.AutomationRun) (*leapmuxv1.CallingRun, error) {
	row, err := q.GetAutomation(ctx, run.AutomationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the Automation of a run: %w", err)
	}
	spec, err := decodeAutomationSpec(row)
	if err != nil {
		return nil, err
	}
	calling := &leapmuxv1.CallingRun{
		CausedBy: append(slices.Clone([]string(run.CausedBy)), row.ID),
		AgentIds: run.Agents,
	}
	for _, ancestor := range row.Ancestors {
		calling.Creators = append(calling.Creators, &leapmuxv1.AutomationAncestor{AutomationId: ancestor.ID, Name: ancestor.Name})
	}
	calling.Creators = append(calling.Creators, &leapmuxv1.AutomationAncestor{AutomationId: row.ID, Name: spec.GetName()})
	return calling, nil
}

// statedRunOfTab returns the run in the row of a tab (see runOfCaller), or nil.
func statedRunOfTab(ctx context.Context, q *db.Queries, tabID string) (*leapmuxv1.CallingRun, error) {
	stated, err := q.GetStatedRunOfTab(ctx, tabID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the run that opened a tab: %w", err)
	}
	run := &leapmuxv1.CallingRun{}
	if err := proto.Unmarshal(stated, run); err != nil {
		return nil, fmt.Errorf("decode the run that opened a tab: %w", err)
	}
	return run, nil
}

// encodeCallingRun marshals a CallingRun for opened_by_run, returning nil when the call belongs to no run.
func encodeCallingRun(run *leapmuxv1.CallingRun) ([]byte, error) {
	if run == nil {
		return nil, nil
	}
	return proto.Marshal(run)
}

// encodeStatedRun resolves and marshals the CallingRun of caller for opened_by_run on a newly created tab.
func (svc *Service) encodeStatedRun(ctx context.Context, caller channel.Caller) ([]byte, error) {
	run, err := svc.runOfCaller(ctx, caller)
	if err != nil {
		return nil, err
	}
	return encodeCallingRun(run)
}

// CallSource states the source of a call that a tab of this Worker makes to a sibling Worker: the tab, the agents that
// the call acts for with their titles and workspaces, and the Automation run. The tab and the agents of caller come
// from the control token of the tab, and everything else comes from the rows of this Worker. So no process in a tab
// can choose a part of it.
func (svc *Service) CallSource(ctx context.Context, caller channel.Caller) (*leapmuxv1.CallSource, error) {
	run, err := svc.runOfCaller(ctx, caller)
	if err != nil {
		return nil, err
	}
	agents := slices.Clone(caller.Agents)
	for i := range agents {
		row, err := svc.Queries.GetAgentByID(ctx, agents[i].ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue // The agent lives on another Worker.
		}
		if err != nil {
			return nil, fmt.Errorf("read an agent of a relayed call: %w", err)
		}
		agents[i].Title, agents[i].WorkspaceID = row.Title, row.WorkspaceID
	}
	caller.Agents, caller.Run = agents, run
	return channel.CallSourceOf(caller), nil
}
