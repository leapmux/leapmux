package service

import (
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// An agent must not decide its own permission prompts, and must not turn them off.
//
// Each tab holds a control token, and `leapmux` commands in the tab use it. So an
// agent that may run one `leapmux` command could otherwise approve every other
// command itself. It could also open a terminal and let that terminal do it.
// channel.Caller.Agents therefore states every agent that a call acts for, and
// agentRules states for each procedure which agents may call it.
//
// The rules list who may NOT decide, so they stop an agent that acts alone and no
// other one. These ways stay open:
//
//   - Another agent. An agent can answer the prompts and change the permissions of
//     every agent that did not open it, also of one that it did not open. So two
//     agents that nobody opened can decide for each other.
//   - A new agent. An agent can open an agent with wider permissions than its own.
//     The permission prompt for that command is the place to refuse it.
//   - A terminal that somebody else opened. An agent can type a `leapmux` command into
//     a terminal of the user or of another agent. The later call carries only the token
//     of the terminal, so the Worker cannot tell who typed the command. A command that
//     an agent runs through a restart is different: see restartedShellAgents.
//   - A saved sign-in. `leapmux --hub` uses the sign-in that the user saved on the
//     machine, and the Worker sees a call of the user.
//   - The local socket of solo mode. A program of the same operating system account
//     can connect to it without a sign-in, and is then an administrator.

// agentSpawnInfo returns what the control token of an agent takes from its row: the tab,
// the provider, and the agents that its process acts for, which are the agent itself and
// the agents that opened it. The caller fills in the fields of the launch.
func agentSpawnInfo(row db.Agent) AgentSpawnInfo {
	return AgentSpawnInfo{
		TabID:         row.ID,
		AgentProvider: agentlabels.CLIAlias(row.AgentProvider),
		Agents:        append([]channel.CallingAgent{{ID: row.ID, Provider: row.AgentProvider}}, row.OpenedByAgents...),
	}
}

// restartedShellAgents returns the agents that the shell of a restarted terminal acts
// for. The agents that opened the terminal stay in the list, because they chose the
// terminal. The agents of the caller join them only when the restart runs a command,
// because the caller then chose what runs in the shell.
//
// The row of the terminal keeps the openers alone, so the next restart without a
// command gives the user a shell that acts for no other agent. Until then, a
// `leapmux` command that the user types in this shell counts as the agent's.
func restartedShellAgents(caller channel.Caller, command string, openers []channel.CallingAgent) []channel.CallingAgent {
	if command == "" {
		return openers
	}
	agents := slices.Clone(caller.Agents)
	for _, opener := range openers {
		if !caller.ActsFor(opener.ID) {
			agents = append(agents, opener)
		}
	}
	return agents
}

// agentCallers states which agents may call a procedure for its target agent. The user
// may always call it.
type agentCallers int

const (
	// anyAgent leaves the procedure open, because it decides no permission.
	anyAgent agentCallers = iota + 1
	// notItself refuses the target, and each agent and terminal that the target opened,
	// directly or through other agents. Every other agent may call the procedure.
	notItself
)

// agentRule is the rule of one procedure for the calls that act for an agent.
type agentRule struct {
	callers agentCallers
	// refusal is the message of the refusal. It tells the agent what it can do instead.
	refusal string
	// decides reports whether a request needs the rule. Nil means every request.
	decides func(proto.Message) bool
}

// userOnlyProcedures lists each procedure that refuses every agent, with the refusal. It tells
// the agent what it can do instead. registerUserOnly applies it, and registrar.register panics
// when a procedure uses one of the two without the other.
var userOnlyProcedures = map[string]string{
	// The queue records no writer of an edit, so the recipient and the transcript take
	// the edited text for the words of the user. Nothing that an agent wrote needs the
	// edit: the queue refuses an edit of an agent message to everybody (see
	// inputqueue.ErrAgentMessageEdit).
	leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure: msgEdit,
	leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure:    msgEdit,
	// A mark and a comment state what the user saw and wrote.
	leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure:           msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure:     msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure:   msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure: msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure:  msgReviewByAgent,

	leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure: msgRenameWorkspace,

	leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure:  memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure:         memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure:      memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure:    memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure:    memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure: memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure: memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure:         memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure:       memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure:     memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure: memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure:         memory.ErrOnlyUser.Text,
}

// agentRules states the rule of every other procedure that can change an agent, a terminal, or the
// shared memory.
// registrar.register panics when such a procedure stands in neither list, so a new one cannot
// forget it.
var agentRules = map[string]agentRule{
	leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure:             {callers: notItself, refusal: msgDecision},
	leapmuxv1connect.WorkerAgentServiceAnswerControlGroupProcedure:        {callers: notItself, refusal: msgDecision},
	leapmuxv1connect.WorkerAgentServiceRecordControlResponseProcedure:     {callers: notItself, refusal: msgDecision},
	leapmuxv1connect.WorkerAgentServiceRespondAgentStartupPromptProcedure: {callers: notItself, refusal: msgDecision},
	leapmuxv1connect.WorkerAgentServiceApproveAutoReviewDenialProcedure:   {callers: notItself, refusal: msgDecision},
	// A raw message can hold anything that the protocol of the provider offers, a
	// change of the permission mode included.
	leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure: {callers: notItself, refusal: msgRaw},
	leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure: {callers: notItself, refusal: msgSettings, decides: func(m proto.Message) bool {
		return !changesOnlyModelOrEffort(m.(*leapmuxv1.UpdateAgentSettingsRequest).GetSettings())
	}},
	leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure: {callers: notItself, refusal: msgCommand, decides: func(m proto.Message) bool {
		return isProviderCommand(m.(*leapmuxv1.EnqueueAgentInputRequest).GetText())
	}},
	// A runtime can read the objective as an input of its own, and then run the slash
	// command that it holds.
	leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure: {callers: notItself, refusal: msgCommand, decides: func(m proto.Message) bool {
		return isProviderCommand(m.(*leapmuxv1.UpdateAgentGoalRequest).GetObjective())
	}},

	leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:                       {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure:                     {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure:                  {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure:             {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure:                    {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure:                  {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceAdvanceAgentReadPositionProcedure:        {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure:    {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRemoveAgentSecretProcedure:               {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceCancelQueuedAgentInputEditProcedure: {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure:     {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceMoveQueuedAgentInputProcedure:       {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure:   {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure:      {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure:    {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure:     {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure:      {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceRecoverAgentInputProcessProcedure:   {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure:            {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure:           {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure:         {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure:             {callers: anyAgent},
	leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure:             {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceSetQuakePanelProcedure:                 {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:                 {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure:              {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceSendInputProcedure:                    {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure:               {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure:               {callers: anyAgent},
	// The mode of the memory decides whether the user must allow the change (see memory.Apply).
	leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure: {callers: anyAgent},
	// The task of an agent is not stored, so it lets no confirmed entry go without a question.
	leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure: {callers: anyAgent},
}

// needsAgentRule reports whether a procedure that requires scope must stand in agentRules or in
// userOnlyProcedures.
func needsAgentRule(scope leapmuxv1.Scope) bool {
	return scope == leapmuxv1.Scope_SCOPE_AGENT_WRITE || scope == leapmuxv1.Scope_SCOPE_TERMINAL_WRITE || scope == leapmuxv1.Scope_SCOPE_MEMORY_WRITE
}

// refuseAgentCall applies rule to a call for the agent targetID. It answers the refusal
// and returns true when the call acts for an agent that the rule does not admit.
func (svc *Service) refuseAgentCall(caller channel.Caller, rule agentRule, request proto.Message, targetID string, sender channel.ResponseWriter) bool {
	if len(caller.Agents) == 0 || rule.callers != notItself || rule.decides != nil && !rule.decides(request) {
		return false
	}
	// A virtual child has no process of its own, so a decision about it belongs to
	// its root agent.
	rootID, err := svc.Queries.GetRootAgentID(bgCtx(), targetID)
	if err != nil {
		slog.Error("failed to resolve the root agent of a decision", "agent_id", targetID, "error", err)
		sendInternalError(sender, "failed to verify the caller")
		return true
	}
	if !caller.ActsFor(rootID) && !caller.ActsFor(targetID) {
		return false
	}
	sendPermissionDenied(sender, rule.refusal)
	return true
}

// The refusals of agentRules and of userOnlyProcedures.
const (
	msgDecision = "an agent cannot answer its own requests, or those of an agent that opened it; ask the user to answer this one"
	msgRaw      = "an agent cannot send a raw message to itself, or to an agent that opened it"
	msgSettings = "an agent cannot change its own permissions, role, or other options, or those of an agent that opened it; ask the user to change these. It can change the model and the effort"
	msgCommand  = "an agent cannot send this slash command to itself, or to an agent that opened it, because the command could change permissions; describe the task in words, or ask the user"
	msgEdit     = "an agent cannot edit a queued message, because the edited text would count as the words of the user; to change your own message, remove it from the queue and send it again with the new text or the new time"

	msgReviewByAgent   = "an agent can read the review of the user, but it cannot change it"
	msgRenameWorkspace = "a process in a LeapMux tab cannot rename a workspace"
	msgAttention       = "an agent cannot hide its own tab, or the tab of an agent that opened it, from the list of tabs that need attention"
)

// changesOnlyModelOrEffort reports whether settings leaves every permission and the role alone. An agent
// that chooses its own role would choose the instructions that the user wrote for another task.
//
// It lists what an agent MAY change. Providers use different options for their
// permissions, and a list of those would miss the option of the next provider.
func changesOnlyModelOrEffort(settings *leapmuxv1.AgentSettings) bool {
	if settings.GetPermissionPreset() != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED || settings.RoleId != nil {
		return false
	}
	for id := range settings.GetOptions() {
		if id != agent.OptionIDModel && id != agent.OptionIDEffort {
			return false
		}
	}
	return true
}

// isProviderCommand reports whether text starts with a slash command that the
// runtime of an agent interprets, such as `/permission` of DeepSeek Harness. The
// commands that LeapMux handles itself, `/clear` and `/compact`, are none.
func isProviderCommand(text string) bool {
	kind := inputqueue.ExactCommandClassifier{}.Classify(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, text)
	return kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE && startsWithCommand(text)
}

// startsWithCommand reports whether text starts with a slash command.
func startsWithCommand(text string) bool {
	name, slash := strings.CutPrefix(strings.TrimSpace(text), "/")
	if !slash {
		return false
	}
	if end := strings.IndexFunc(name, unicode.IsSpace); end >= 0 {
		name = name[:end]
	}
	// A path such as /etc/hosts is no command.
	return name != "" && !strings.Contains(name, "/")
}
