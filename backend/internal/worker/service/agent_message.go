package service

import (
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// A message between agents (AGENT_INPUT_KIND_AGENT_MESSAGE) carries its
// sender: agentMessageSender reads the sender from the caller, which the
// request cannot state, so no caller can forge or drop it. The caller states
// the agents of the control token that made the call, or the agents that a
// sibling Worker states for a call that it relays (see CallSource).
//
// The recipient reads the message exactly as the sender wrote it, as it reads
// the user's own message: LeapMux adds no words, so a slash command in it runs
// as a command. The transcript row and the queue state the sender, which the
// browser and the CLI show beside the message.
//
// An agent that sends a message to itself gets an agent message from itself,
// not a user message, and an agent can still hold a note for a later turn,
// such as a reminder that "agent send self --at" schedules.

// agentMessageSender returns the agent that a call acts for, or nil for a call of the
// user: from the browser, from the CLI outside a tab, or from a terminal that the
// user opened. A terminal that an agent opened sends as that agent, because the
// agent chose what runs in it.
func agentMessageSender(caller channel.Caller) *inputqueue.AgentSender {
	if len(caller.Agents) == 0 {
		return nil
	}
	nearest := caller.Agents[0]
	return &inputqueue.AgentSender{TabID: nearest.ID, Provider: nearest.Provider}
}
