// Package hermes drives Hermes (`hermes`, Nous Research) through its gateway.
//
// Hermes runs one long-lived gateway process for each profile home. The gateway
// owns every session. The terminal UI, the desktop app and `hermes acp` are its
// clients, and so is this provider: it speaks `hermes-gateway-v1`, JSON-RPC 2.0
// over the gateway's loopback WebSocket. `hermes gateway attach --json --start`
// finds the gateway, or starts it, and returns a ticket for one connection.
//
// The files follow the provider package roles of CONTRIBUTING.md:
//
//   - attach.go: the attach command and its verdict.
//   - rpc.go: the WebSocket, the requests, the event stream and the reconnect.
//   - protocol.go and session_wire.go: the words and the wire types.
//   - start.go and session_lifecycle.go: the session that the agent drives.
//   - events.go: event dispatch.
//   - output.go: the transcript rows, the turns and the live progress.
//   - subagent.go and child_history.go: delegated children and their transcripts.
//   - background.go: background commands.
//   - control.go and control_prompt.go: approvals, questions and their answers.
//   - settings.go and catalog.go: the model, the effort, the mode and fast mode.
//   - control_cli.go: the `leapmux` command inside the commands of Hermes.
//
// # What the shared gateway changes
//
// The other native providers own the process that they talk to. Here the user's
// own clients can use the same gateway, and the same session, at the same time.
//
//   - An agent never stops, restarts or configures the gateway. Stop ends the
//     agent's turn, its background commands and its children, and then leaves
//     the session. RootPID is 0, because no process belongs to the agent.
//   - A turn can start that LeapMux did not submit: another client's prompt, the
//     next step of a goal, or the report of a background command or a child. The
//     transcript shows each one, with the prompt of another client.
//   - The gateway can end while the agent lives, for example after `hermes
//     update`. The agent attaches again and continues the session. A turn that
//     the gateway lost ends as a failed turn.
//
// Two settings belong to the profile and not to a session: the approval mode
// (`approvals.mode`, with its smart mode) and the personality. A LeapMux option
// belongs to one agent, so two agents would fight over the one value. This
// package therefore offers neither, and it shows the requests that the profile's
// own approval mode asks.
package hermes
