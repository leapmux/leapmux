package hermes

import "github.com/leapmux/leapmux/generated/contracts"

// Hermes's own words that only the Worker reads. The words that the browser also
// reads are in contracts/hermes-protocol.json. The source of every word is
// apps/shared/src/gateway-contract.generated.ts of Hermes 1.0.5.

// gatewaySubprotocol is the WebSocket subprotocol of the one protocol version
// that this package speaks. The gateway must select it.
const gatewaySubprotocol = "hermes-gateway-v1"

// sessionSource is the launch policy of a session that LeapMux creates. It is
// the policy of Hermes's own terminal UI, and Hermes documents it for other
// local clients.
const sessionSource = "tui"

// The client identity that Hermes shows beside a session.
const clientName = "leapmux"

// The methods that the Worker calls.
const (
	methodCapabilities     = "client.capabilities"
	methodDescribe         = "runtime.describe"
	methodPing             = "ping"
	methodSessionCreate    = "session.create"
	methodSessionResume    = "session.resume"
	methodSessionDetach    = "session.detach"
	methodSessionEvents    = "session.events.since"
	methodSessionInterrupt = "session.interrupt"
	methodSessionSteer     = "session.steer"
	methodSessionMutate    = "session.mutate"
	methodSessionControl   = "session.control"
	methodControlRead      = "session.control.read"
	methodTranscript       = "session.transcript"
	methodPromptSubmit     = "prompt.submit"
	methodPromptCancel     = "prompt.cancel"
	methodResolveUnknown   = "prompt.resolve_unknown"
	methodSlashExec        = "slash.exec"
	methodCommandsCatalog  = "commands.catalog"
	methodApprovalRespond  = "approval.respond"
	methodClarifyRespond   = "clarify.respond"
	methodConfigGet        = "config.get"
	methodConfigSet        = "config.set"
	methodModelOptions     = "model.options"
	methodFileAttach       = "file.attach"
	methodImageAttach      = "image.attach_bytes"
	methodMediaAttach      = "media.attach_bytes"
	methodProcessList      = "process.list"
	methodProcessStop      = "process.stop"
	methodSubagentSteer    = "subagent.steer"
	methodSubagentStop     = "subagent.interrupt"
	methodSubagentList     = "subagent.list"
)

// The gateway events that the Worker handles alone.
const (
	eventMessageDelta       = "message.delta"
	eventMessageInterim     = "message.interim"
	eventReasoningDelta     = "reasoning.delta"
	eventToolGenerating     = "tool.generating"
	eventSessionInfo        = "session.info"
	eventAgentStep          = "agent.step"
	eventSessionUsage       = "session.usage"
	eventSessionControl     = "session.control.update"
	eventTodoUpdated        = "todo.updated"
	eventApprovalRequest    = "approval.request"
	eventApprovalSettled    = "approval.settled"
	eventClarifyRequest     = "clarify.request"
	eventClarifySettled     = "clarify.settled"
	eventRequestCancel      = "request.cancel"
	eventReplayGap          = "session.replay_gap"
	eventSessionsChanged    = "sessions.changed"
	eventTerminalOutput     = "agent.terminal.output"
	eventSubagentStart      = "subagent.start"
	eventSubagentTool       = "subagent.tool"
	eventSubagentThinking   = "subagent.thinking"
	eventSubagentProgress   = "subagent.progress"
	eventSubagentRequested  = "subagent.spawn_requested"
	statusCompacting        = "compacting"
	statusGoal              = "goal"
	operationModel          = "model"
	operationReasoning      = "reasoning"
	mutationDeferred        = "deferred"
	mutationRefused         = "refused"
	operationBranch         = "branch"
	configKeyYolo           = "yolo"
	configKeyFast           = "fast"
	configKeyServiceTier    = "service_tier"
	serviceTierFast         = "fast"
	serviceTierNormal       = "normal"
	endReasonUserClosed     = "user_closed"
	admissionUnknown        = "unknown"
	admissionStarted        = "started"
	dispatchSend            = "send"
	dispatchSkill           = "skill"
	requestClarify          = "clarify"
	requestSudo             = "sudo"
	requestSecret           = "secret"
	requestVaultUnlock      = "vault.unlock_prompt"
	requestVaultSaveLogin   = "vault.save_login"
	requestVaultCode        = "vault.code"
	steerStatusQueued       = "queued"
	displayKindSteer        = "steer"
	displayKindFailedTurn   = "failed_turn"
	historyRoleUser         = "user"
	historyRoleAssistant    = "assistant"
	historyRoleTool         = "tool"
	goalStatusActive        = "active"
	goalStatusPaused        = "paused"
	goalStatusDone          = "done"
	goalStatusCleared       = "cleared"
	goalControlPause        = "goal.pause"
	goalControlResume       = "goal.resume"
	goalControlClear        = "goal.clear"
	toolResultStatusBlocked = "blocked"
)

// noticeEvents state something to the user outside of the turn's own messages.
// Each one becomes a notice of the transcript.
var noticeEvents = map[string]struct{}{
	contracts.HermesEventReviewSummary:       {},
	contracts.HermesEventPluginCard:          {},
	contracts.HermesEventNoticeShown:         {},
	contracts.HermesEventBackgroundAnswer:    {},
	contracts.HermesEventSideAnswer:          {},
	contracts.HermesEventOutputRisk:          {},
	contracts.HermesEventAdvisorAnswer:       {},
	contracts.HermesEventFreeTierChallenge:   {},
	contracts.HermesEventBillingVerification: {},
	contracts.HermesEventConnectionRequest:   {},
}

// silentEvents carry state that the Worker reads elsewhere, or drive a part of
// Hermes's own clients that LeapMux does not have. The transcript shows none of
// them.
//
//   - agent.print repeats the text of a status update or of the turn's end.
//   - reasoning.available repeats the reasoning of the turn's end. The reasoning of
//     the model is reasoning.delta.
//   - The moa events count the advisors of one model call. moa.reference holds the
//     answer of an advisor.
//   - approval.cancelled repeats approval.settled for another client.
var silentEvents = map[string]struct{}{
	"agent.print":              {},
	"approval.cancelled":       {},
	"browser.progress":         {},
	"connection.update":        {},
	"message.reaction":         {},
	"moa.aggregating":          {},
	"moa.phase":                {},
	"moa.progress":             {},
	"notification.clear":       {},
	"onboarding.ended":         {},
	"pane.reveal":              {},
	"preview.close":            {},
	"preview.open":             {},
	"preview.restart.complete": {},
	"preview.restart.progress": {},
	"reaction":                 {},
	"reasoning.available":      {},
	"session.reclaimed":        {},
	"session.resume_progress":  {},
	"session.title":            {},
	"terminal.close":           {},
	"tip.show":                 {},
	"tool.progress":            {},
	"voice.interrupted":        {},
	"voice.partial":            {},
	"voice.status":             {},
	"voice.transcript":         {},
	"wake.detected":            {},
}

// The reasons that the Worker reads in `error.data.reason`.
const (
	reasonStaleGeneration  = "stale_generation"
	reasonRevisionConflict = "revision_conflict"
	reasonUnsupportedSlash = "unsupported_command"
)

// rpcMethodNotFound is the JSON-RPC code for a request that the Worker does not
// support. Hermes continues without an answer then.
const rpcMethodNotFound = -32601
