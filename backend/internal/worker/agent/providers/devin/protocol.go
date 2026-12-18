package devin

import (
	"encoding/json"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Devin's extension requests. The notifications that both the Worker and the
// browser read are in the contract.
const (
	devinListStepsMethod      = "_cognition.ai/revert/listSteps"
	devinForkFromStepMethod   = "_cognition.ai/revert/forkFromStep"
	devinGoalGetMethod        = "_cognition.ai/goal/get"
	devinGoalSetMethod        = "_cognition.ai/goal/set"
	devinGoalResumeMethod     = "_cognition.ai/goal/resume"
	devinGoalClearMethod      = "_cognition.ai/goal/clear"
	devinCancelSubagentMethod = "_cognition.ai/subagent/cancel"
)

// The `_meta` keys that only the Worker reads or writes.
const (
	// devinMetaClientMessageID is the id of one user message. Devin keeps the id
	// that the client states when it is a UUID, and it makes its own otherwise.
	devinMetaClientMessageID = "cognition.ai/clientMessageId"
	// devinMetaStreamingMessageID identifies the model answer of a text chunk.
	devinMetaStreamingMessageID = "cognition.ai/streamingMessageId"
	// devinMetaDisplayMessage and devinMetaInstant mark text of the CLI itself.
	devinMetaDisplayMessage = "cognition.ai/displayMessage"
	devinMetaInstant        = "cognition.ai/instant"

	devinMetaSessionStatus = "cognition.ai/daemon/sessionStatus"
	devinMetaGoal          = "cognition.ai/goal"

	devinMetaSubagentContext   = "cognition.ai/subagent_context"
	devinMetaSubagentStarted   = "cognition.ai/subagent_started"
	devinMetaSubagentCompleted = "cognition.ai/subagent_completed"
	devinMetaSubagentPaused    = "cognition.ai/subagent_paused"
	devinMetaScriptedRun       = "cognition.ai/scripted_run"

	devinMetaBackgroundShellID = "cognition.ai/backgroundShellId"
	devinMetaBackgroundCommand = "cognition.ai/backgroundCommand"
	devinMetaJudging           = "cognition.ai/judging"
	// devinMetaTerminalExit holds the exit of a command. The key carries no prefix of Devin.
	devinMetaTerminalExit = "terminal_exit"

	// devinMetaToolCallID marks a form that asks the agent's own question. The
	// form of an MCP server states no tool call.
	devinMetaToolCallID       = "cognition.ai/toolCallId"
	devinMetaAllowOther       = "cognition.ai/allowOther"
	devinMetaDescription      = "cognition.ai/description"
	devinMetaPartialContent   = "cognition.ai/partialContent"
	devinMetaPermissionReason = "cognition.ai/permissionReason"
	devinMetaPlanFilePath     = "cognition.ai/planFilePath"

	devinMetaRevert = "cognition.ai/revert"
	devinMetaForce  = "cognition.ai/force"
)

// devinRootAgentID is the owner that Devin states for the main agent, where it
// states the agent id of a subagent otherwise.
const devinRootAgentID = "root"

// devinClientCapabilities is the `_meta` of the initialize request's client
// capabilities. It switches on the extensions that LeapMux reads:
//
//   - `subagentSupport` and `subagentControl`: the updates of each subagent, and
//     the request that stops one.
//   - `messageGrouping`: the message id of each text chunk, and the arguments of
//     a tool call while the model writes them.
//   - `revert`: the steps of a session, which the fork needs.
//   - `partialContent`: an answer that leaves a question open.
//
// `multiRootWorkspace` stays out. It adds a `workspace-dirs` option whose value
// is a JSON array in a string, and `additionalDirectories` works without it.
func devinClientCapabilities() map[string]any {
	return map[string]any{
		"cognition.ai/subagentSupport": true,
		"cognition.ai/subagentControl": true,
		"cognition.ai/messageGrouping": true,
		devinMetaRevert:                true,
		devinMetaPartialContent:        true,
	}
}

// devinSubagentID returns the agent that owns an update, from its `_meta`. It is
// "" for an update that states no owner.
func devinSubagentID(metadata map[string]json.RawMessage) string {
	return providerkit.StringField(metadata[devinMetaSubagentContext], "parentAgentId")
}
