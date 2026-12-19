// Package devin implements the Devin CLI provider on the ACP base. Devin runs
// through `devin acp --process-model in-process`, and it extends the Agent
// Client Protocol under `_cognition.ai/` and the `cognition.ai/` keys of
// `_meta` with these parts:
//
//   - A prompt that arrives during a turn steers it, and an echo of the prompt
//     states when the model reads it.
//   - Turns that Devin starts by itself, each with an `agent_stopped` end.
//   - Subagents that stream in the parent session under a tag.
//   - Shell commands that move to the background and outlive their turn.
//   - Goals, a fork of a session, and a context compaction that runs after its
//     prompt already returned.
//
// The protocol omits a part of each tool result. The session store of Devin
// (sessions.db) holds it, and the package reads that store and never writes it.
package devin
