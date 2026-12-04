package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// A message between agents (AGENT_INPUT_KIND_AGENT_MESSAGE) carries its
// sender: agentMessageSender reads the sender from the caller, which the
// request cannot state, so no caller can forge or drop it. The caller states
// the tab of the control token that made the call, or the tab that a sibling
// Worker states for a call that it relays (see CallSource).
//
// The recipient reads the message exactly as the sender wrote it, as it reads
// the user's own message: LeapMux adds no words, so a slash command in it runs
// as a command. The transcript row and the queue state the sender, which the
// browser and the CLI show beside the message.
//
// An agent that sends a message to itself gets an agent message from itself,
// not a user message, and an agent can still hold a note for a later turn,
// such as a reminder that "agent send self --at" schedules.

// DescribeCallSource states the tab tabID of this Worker as the source of a
// call: the tab, and for an agent tab the agent's provider.
// The local IPC router asks for it when it relays a call from tabID to a
// sibling Worker, which holds no row for the tab; agentMessageSender asks for
// it when the call stays here. One description serves both, so a message
// reads the same whichever Worker the recipient runs on.
//
// A tab is an agent tab exactly when this Worker holds a root agent with its
// id; a terminal tab states no provider. A child agent has no process and no
// token, so no call comes from one, and it states no provider either.
func (svc *Service) DescribeCallSource(ctx context.Context, tabID string) (*leapmuxv1.CallSource, error) {
	source := &leapmuxv1.CallSource{TabId: tabID}
	row, err := svc.Queries.GetAgentByID(ctx, tabID)
	if errors.Is(err, sql.ErrNoRows) {
		return source, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the agent of the calling tab: %w", err)
	}
	if !row.ParentAgentID.Valid {
		source.AgentProvider = row.AgentProvider
	}
	return source, nil
}

// agentMessageSender returns the agent tab that made the call, or nil when no
// agent made it: the browser or the CLI outside a tab, a terminal tab, or a
// quake terminal.
//
// A call that a sibling Worker relays carries the provider that the sibling
// stated, and this Worker never looks for the sibling's tab in its own rows:
// a tab id of the sibling proves nothing about a row here. Any other call
// comes from a local token, and this Worker describes the tab itself.
func (svc *Service) agentMessageSender(caller channel.Caller) (*inputqueue.AgentSender, error) {
	if caller.SourceTabID == "" {
		return nil, nil
	}
	provider := caller.SourceProvider
	if caller.RelayWorkerID == "" {
		source, err := svc.DescribeCallSource(bgCtx(), caller.SourceTabID)
		if err != nil {
			return nil, err
		}
		provider = source.GetAgentProvider()
	}
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return nil, nil
	}
	return &inputqueue.AgentSender{TabID: caller.SourceTabID, Provider: provider}, nil
}
