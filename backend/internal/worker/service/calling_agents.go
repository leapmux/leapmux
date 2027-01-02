package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"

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
// An agent could also create an Automation whose run decides for it. The agent of a
// run has no opener, so each Automation keeps the agents behind it (automations.agents):
// for each creation and for each save by an agent, this agent, the agents that opened
// it, and the agents behind the run that it belongs to. A run may not decide about one
// of the agents behind the version that it started with. So one more agent or one more
// Automation in between changes nothing.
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
//     an agent runs through a restart is different: see terminalControlAgents.
//   - A saved sign-in. `leapmux --hub` uses the sign-in that the user saved on the
//     machine, and the Worker sees a call of the user.
//   - The local socket of solo mode. A program of the same operating system account
//     can connect to it without a sign-in, and is then an administrator.
//   - An Automation of somebody else. An agent can start it by hand with a text, and
//     its run reads the text. This is a message to another agent.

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

// terminalControlAgents returns the agents that the shell of a restarted terminal acts
// for. The agents that opened the terminal stay in the list, because they chose the
// terminal. The agents of the caller join them only when the restart runs a command,
// because the caller then chose what runs in the shell.
//
// The row of the terminal keeps the openers alone, so the next restart without a
// command gives the user a shell that acts for no other agent. Until then, a
// `leapmux` command that the user types in this shell counts as the agent's.
func terminalControlAgents(commandAgents, openers []channel.CallingAgent) []channel.CallingAgent {
	if len(commandAgents) == 0 {
		return openers
	}
	agents := slices.Clone(commandAgents)
	for _, opener := range openers {
		if !slices.ContainsFunc(commandAgents, func(agent channel.CallingAgent) bool { return agent.ID == opener.ID }) {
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
	// directly or through other agents. It also refuses a run of an Automation with the
	// target behind it. Every other agent may call the procedure.
	notItself
)

// agentRule is the rule of one procedure for the calls that act for an agent.
type agentRule struct {
	callers agentCallers
	// refusal is the message of the refusal. It tells the agent what it can do instead.
	refusal string
	// decides reports whether a request needs the rule. Nil means every request.
	decides func(proto.Message) bool
	// commandText extracts text that must be checked against the target agent's
	// provider command syntax before admitting an agent call.
	commandText func(proto.Message) string
	// startsProgram reports whether a request can start the program of its target without an input. Every
	// agent is refused such a call for an ended Automation run, because only the user continues a run. Nil
	// means that no request can.
	startsProgram func(proto.Message) bool
}

func everyRequest(proto.Message) bool { return true }

// userOnlyProcedures lists each procedure that refuses every agent, with the refusal. It tells
// the agent what it can do instead. registerUserOnly applies it, and registrar.register panics
// when a procedure uses one of the two without the other.
var userOnlyProcedures = map[string]string{
	// A side chat holds the private questions of the user.
	leapmuxv1connect.WorkerAgentServiceAskSideChatProcedure:       msgSideChatByAgent,
	leapmuxv1connect.WorkerAgentServiceWatchSideChatProcedure:     msgSideChatByAgent,
	leapmuxv1connect.WorkerAgentServiceListSideChatsProcedure:     msgSideChatByAgent,
	leapmuxv1connect.WorkerAgentServiceListSideChatStepsProcedure: msgSideChatByAgent,
	leapmuxv1connect.WorkerAgentServiceStopSideChatProcedure:      msgSideChatByAgent,
	leapmuxv1connect.WorkerAgentServiceDeleteSideChatProcedure:    msgSideChatByAgent,
	// The queue records no writer of an edit, so the recipient and the transcript take
	// the edited text for the words of the user. Nothing that an agent wrote needs the
	// edit: the queue refuses an edit of an agent message to everybody (see
	// inputqueue.ErrAgentMessageEdit).
	leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure: msgEdit,
	leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure:    msgEdit,
	// A mark and a comment state what the user saw and wrote.
	leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure:           msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure:   msgReviewWorkspaceByAgent,
	leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure:     msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure:   msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure: msgReviewByAgent,
	leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure:  msgReviewByAgent,

	leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure:   msgRenameWorkspace,
	leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure: msgDeleteScratchFolder,

	leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure:         memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure:    memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure:    memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure:        msgMemoryNotice,
	leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure: memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure: memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure:     memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure: memory.ErrOnlyUser.Text,
	leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure:         memory.ErrOnlyUser.Text,

	leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure:                msgAutomationNotice,
	leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure:              msgAutomationSettings,
	leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure:         "only the Worker owner can change a webhook signing secret",
	leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure:                   msgBrowserProfileByAgent,
	leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure:                  msgBrowserProfileByAgent,
	leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure:                  msgBrowserProfileByAgent,
	leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure:                  msgBrowserProfileByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure:        msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure:          msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure:  msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure: msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure:   msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure:     msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure:    msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure:    msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure:    msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure:      msgNotificationSettingsByAgent,
	leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure:                      msgManageSearchIndex,

	leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure:  msgComputerUserOnly,
	leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure: msgComputerUserOnly,
	leapmuxv1connect.WorkerComputerServiceSetComputerPickerProcedure:  msgComputerUserOnly,
	leapmuxv1connect.WorkerComputerServiceSetComputerPolicyProcedure:  msgComputerPolicyUserOnly,
}

// relayOnlyProcedures lists procedures that accept only an authenticated sibling
// Worker relay (no agents, no source tab). registerRelayListenerOnly applies the
// check before decoding, and registrar.register enforces this table.
var relayOnlyProcedures = map[string]string{
	leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure: messagingListenerRequired,
}

// agentRules states the rule of every other procedure that can change an agent, a terminal, the shared
// memory, or an Automation.
// registrar.register panics when such a procedure stands in neither list, so a new one cannot
// forget it.
var agentRules = map[string]agentRule{
	leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure:             {callers: notItself, refusal: msgSettings, startsProgram: everyRequest},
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
	leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure: {callers: notItself, refusal: msgCommand, commandText: func(m proto.Message) string {
		return m.(*leapmuxv1.EnqueueAgentInputRequest).GetText()
	}},
	// A runtime can read the objective as an input of its own, and then run the slash
	// command that it holds.
	leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure: {callers: notItself, refusal: msgCommand, commandText: func(m proto.Message) string {
		return m.(*leapmuxv1.UpdateAgentGoalRequest).GetObjective()
	}},

	leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:                       {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure:                     {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure:                  {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure:             {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure:                    {callers: anyAgent, startsProgram: everyRequest},
	leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure:                  {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceAdvanceAgentReadPositionProcedure:        {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure:    {callers: anyAgent},
	leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure:           {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceCancelQueuedAgentInputEditProcedure: {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure:     {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceMoveQueuedAgentInputProcedure:       {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure: {callers: anyAgent, startsProgram: func(m proto.Message) bool {
		return !m.(*leapmuxv1.SetAgentInputQueuePausedRequest).GetPaused()
	}},
	leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure:    {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure:  {callers: anyAgent},
	leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure:   {callers: anyAgent, startsProgram: everyRequest},
	leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure:    {callers: anyAgent, startsProgram: everyRequest},
	leapmuxv1connect.WorkerAgentInputServiceRecoverAgentInputProcessProcedure: {callers: anyAgent, startsProgram: everyRequest},
	leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure:          {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure:         {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure:       {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure:           {callers: anyAgent},
	leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure:           {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceSetQuakePanelProcedure:               {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:               {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure:            {callers: anyAgent, startsProgram: everyRequest},
	leapmuxv1connect.WorkerTerminalServiceSendInputProcedure:                  {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure:             {callers: anyAgent},
	leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure:             {callers: anyAgent},
	// High-impact entry writes and all role/instructions/settings/launch-defaults writes apply
	// immediately and record a post-change MemoryNotice for user review and restore.
	leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure:       {callers: anyAgent},
	leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure:     {callers: anyAgent},
	leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure:         {callers: anyAgent},
	leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure:            {callers: anyAgent},
	leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure:          {callers: anyAgent},
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure:         {callers: anyAgent},
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure: {callers: anyAgent},
	leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure:        {callers: anyAgent},
	// The task of an agent is not stored, so it lets no confirmed entry go without a question.
	leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure: {callers: anyAgent},
	// The handler itself enforces that only the active own agent of a tidying run may call this.
	leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure: {callers: anyAgent},
	// The user sees each change by an agent afterwards (see setNews). A run asks for permissions as each other
	// agent does.
	leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure:        {callers: anyAgent},
	leapmuxv1connect.WorkerAutomationServiceRestoreAutomationProcedure:     {callers: anyAgent},
	leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure:  {callers: anyAgent},
	leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure: {callers: anyAgent},
	leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure:         {callers: anyAgent},
	leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure:     {callers: anyAgent},
	leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure: {callers: anyAgent},

	leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure:        {callers: anyAgent},
	leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure:      {callers: anyAgent},
	leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure: {callers: anyAgent},
	leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure:      {callers: anyAgent},
	leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure:   {callers: anyAgent},
}

// needsAgentRule reports whether a procedure that requires scope must stand in agentRules or in
// userOnlyProcedures.
func needsAgentRule(scope leapmuxv1.Scope) bool {
	switch scope {
	case leapmuxv1.Scope_SCOPE_AGENT_WRITE,
		leapmuxv1.Scope_SCOPE_TERMINAL_WRITE,
		leapmuxv1.Scope_SCOPE_MEMORY_WRITE,
		leapmuxv1.Scope_SCOPE_AUTOMATION_WRITE,
		leapmuxv1.Scope_SCOPE_COMPUTER_WRITE,
		leapmuxv1.Scope_SCOPE_COMPUTER_ADMIN:
		return true
	default:
		return false
	}
}

// refuseAgentCall applies rule to a call for the agent targetID. It answers the refusal
// and returns true when the call acts for an agent that the rule does not admit.
func (svc *Service) refuseAgentCall(caller channel.Caller, rule agentRule, request proto.Message, targetID string, sender channel.ResponseWriter) bool {
	if len(caller.Agents) == 0 {
		return false
	}
	var decides bool
	if rule.callers == notItself {
		if rule.commandText != nil {
			cmd, err := svc.isProviderCommandForAgent(bgCtx(), targetID, rule.commandText(request))
			if err != nil {
				slog.Error("failed to resolve the target agent provider for command check", "agent_id", targetID, "error", err)
				sendInternalError(sender, "failed to verify the caller")
				return true
			}
			decides = cmd
		} else {
			decides = rule.decides == nil || rule.decides(request)
		}
	}
	starts := rule.startsProgram != nil && rule.startsProgram(request)
	if !decides && !starts {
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
	if decides {
		decidesForItself, err := svc.standsBehind(bgCtx(), caller, rootID, targetID)
		if err != nil {
			slog.Error("find the agents behind a decision failed", "agent_id", targetID, "error", err)
			sendInternalError(sender, "failed to verify the caller")
			return true
		}
		if decidesForItself {
			sendPermissionDenied(sender, rule.refusal)
			return true
		}
	}
	if starts {
		if err := svc.refuseProgramStart(bgCtx(), caller, rootID); err != nil {
			sendStatusError(sender, err)
			return true
		}
	}
	return false
}

// standsBehind reports whether one of these agents stands behind a call: the call acts for it, or the call belongs to a run
// of an Automation, and the agent stands behind this Automation.
func (svc *Service) standsBehind(ctx context.Context, caller channel.Caller, agentIDs ...string) (bool, error) {
	if slices.ContainsFunc(agentIDs, caller.ActsFor) {
		return true, nil
	}
	// An in-flight RPC or a call relayed from a sibling Worker can still
	// describe the caller with an older attempt identity.
	for _, agentID := range agentIDs {
		current := agentID
		for hop := 0; current != ""; hop++ {
			if hop > maxAgentReplacementHops {
				return true, nil
			}
			row, err := svc.getAgentByID(ctx, current)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return false, err
			}
			current = row.ReplacesAgentID
			if current != "" && caller.ActsFor(current) {
				return true, nil
			}
		}
	}
	run, err := svc.runOfCaller(ctx, caller)
	return slices.ContainsFunc(agentIDs, func(id string) bool { return slices.Contains(run.GetAgentIds(), id) }), err
}

// The refusals of agentRules and of userOnlyProcedures.
const (
	msgDecision = "an agent cannot answer its own requests, or those of an agent that opened it; ask the user to answer this one"
	msgRaw      = "an agent cannot send a raw message to itself, or to an agent that opened it"
	msgSettings = "an agent cannot change its own permissions, role, or other options, or those of an agent that opened it; ask the user to change these. It can change the model and the effort"
	msgCommand  = "an agent cannot send this slash command to itself, or to an agent that opened it, because the command could change permissions; describe the task in words, or ask the user"
	msgEdit     = "an agent cannot edit a queued message, because the edited text would count as the words of the user; to change your own message, remove it from the queue and send it again with the new text or the new time"

	msgReviewByAgent          = "an agent can read the review of the user, but it cannot change it"
	msgReviewWorkspaceByAgent = "an agent cannot read private workspace draft comments or attachments"
	msgRenameWorkspace        = "a process in a LeapMux tab cannot rename a workspace"
	msgDeleteScratchFolder    = "an agent cannot delete a scratch folder; ask the user to delete it"

	msgReopenByAgent = "an agent cannot reopen the closed tab of a user; open a new agent"

	msgAutomationNotice            = "an agent cannot hide from the user what an Automation did or what an agent changed; ask the user"
	msgAutomationSettings          = "an agent cannot change how many runs of an Automation this machine keeps; ask the user"
	msgMemoryNotice                = "an agent cannot hide from the user what an agent changed in shared memory or launch defaults; ask the user"
	msgBrowserProfileByAgent       = "an agent cannot manage browser profiles; ask the user"
	msgNotificationSettingsByAgent = "an agent cannot manage notification settings; ask the user"
	msgManageSearchIndex           = "an agent cannot rebuild, pause, clear, or change quotas on the search index; ask the user"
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
	return isProviderCommandForPlugin(agent.ProviderDefaults{}, nil, text)
}

// isProviderCommandForPlugin applies fail-closed command detection for a
// provider plugin: LeapMux's own exact /clear and /compact commands are allowed,
// while any provider-owned leading command (single-segment /cmd, colon-qualified
// /apps/web:deploy, provider trigger prefixes such as Codex $skill, or matched
// multi-segment commands from knownCommands) is blocked.
func isProviderCommandForPlugin(plugin agent.Provider, knownCommands []string, text string) bool {
	kind := inputqueue.ExactCommandClassifier{}.Classify(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, text)
	if kind != leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE {
		return false
	}
	if plugin == nil {
		plugin = agent.ProviderDefaults{}
	}
	return plugin.IsCommandText(text, knownCommands) || agent.DefaultIsCommandText(text, knownCommands)
}

// isProviderCommandForAgent resolves the target agent's provider first (failing
// closed on lookup error) and classifies text against that provider's command syntax.
func (svc *Service) isProviderCommandForAgent(ctx context.Context, targetID, text string) (bool, error) {
	if !agent.MayStartCommand(strings.TrimSpace(text)) {
		return false, nil
	}
	provider, err := svc.Queries.GetAgentProvider(ctx, targetID)
	if err != nil {
		return false, err
	}
	p := agent.ProviderOrDefault(provider)
	plugin := svc.Agents.Registry().Plugin(p)
	if agent.DefaultIsCommandText(text, nil) {
		return isProviderCommandForPlugin(plugin, nil, text), nil
	}
	known := svc.knownCommandNamesForAgent(ctx, targetID, p)
	return isProviderCommandForPlugin(plugin, known, text), nil
}

// startsWithCommand reports whether text starts with a default slash command.
func startsWithCommand(text string) bool {
	return agent.DefaultIsCommandText(text, nil)
}
