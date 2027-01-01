import type { NewTabTarget } from './AppShellDialogs'
import type { TabContext } from './tabContext'
import type { TabCreationCoordinator } from './useTabCreation'
import type { ControlAnswerGroupHandler, ControlAnswerHandler, ControlAnswerResult } from '~/components/chat/controls/types'
import type { ProviderSettingChange } from '~/components/chat/providerSettings'
import type { WorktreeCloseChoice } from '~/components/shell/closeTabOnWorker'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { AgentActivityStore } from '~/stores/agentActivity.store'
import type { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import type { createAgentSessionStore } from '~/stores/agentSession.store'
import type { createChatStore } from '~/stores/chat.store'
import type { GoalAction } from '~/stores/chatGoal'
import type { createControlStore } from '~/stores/control.store'
import type { AgentTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { Code } from '@connectrpc/connect'
import { workspaceBootstrapTimeoutMs } from '~/api/transport'

import { workerAgent } from '~/api/workerRpc'
import { ControlResponseDeliveryError } from '~/components/chat/controls/controlResponseError'
import { openAgentRequestOptions } from '~/components/chat/providers/registry'
import { PERMISSION_PRESET_SPECS } from '~/components/chat/providerSettings'
import { optionGroupLabel } from '~/components/chat/settingsGroups'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { closeTabOnWorker, NO_WORKTREE_CHOICE } from '~/components/shell/closeTabOnWorker'
import { AgentOptionSettlementState, ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { createAvailableProvidersStore, useAvailableProviders } from '~/hooks/useAvailableProviders'
import { ChannelError } from '~/lib/channelError'
import { resolveInstalledDefaultProvider } from '~/lib/launchDefaults'
import { getLayoutBridge } from '~/lib/layout'
import { getMruProviders, touchMruProvider } from '~/lib/mruAgentProviders'
import { getTabInstanceId } from '~/lib/sync/clientId'
import { accountStore } from '~/stores/accountStore.store'
import { goalActionToProto } from '~/stores/chatGoal'
import { setOptionValue, tabDisplayLabel } from '~/stores/tab.helpers'
import { emitRemoveTab, emitRemoveTabs, hasLiveTabRecord } from '~/stores/tabOps'
import { resolveLaunchContext } from './launchContext'
import { suggestedFolderHandlers } from './launchFolder'
import { forgetRetiredAgents } from './retiredTabCleanup'
import '~/components/chat/providers'

export interface UseAgentOperationsProps {
  /** The provider lists that the whole app shares. A caller without one gets its own. */
  providerStore?: ReturnType<typeof createAvailableProvidersStore>
  creation: TabCreationCoordinator
  agentSessionStore: ReturnType<typeof createAgentSessionStore>
  agentInputQueueStore: ReturnType<typeof createAgentInputQueueStore>
  chatStore: ReturnType<typeof createChatStore>
  controlStore: ReturnType<typeof createControlStore>
  agentActivityStore: AgentActivityStore
  view: TabView
  metadata: TabMetadataStore
  selection: TabSelectionStore
  getActiveWorkspaceId: () => string | null
  settingsLoading: {
    start: (key?: string, axes?: readonly string[]) => void
    stop: (key?: string, axes?: readonly string[]) => void
  }
  isActiveWorkspaceMutatable: () => boolean
  activeWorkspace: () => Workspace | null
  getCurrentTabContext: () => Pick<TabContext, 'workerId' | 'workingDir'>
  isWorkerAvailableForLaunch: (workerId: string) => boolean
  openAgentDraft: (target: NewTabTarget) => void
  setNewAgentLoadingProvider: (provider: AgentProvider | null) => void
  focusEditor?: () => void
  forceScrollToBottom?: () => void
  releaseAgentComposerActionState: (agentId: string) => void
  /** Optional direct-input hook for auto-promoting `DELEGATED` agent tabs to `NORMAL`. */
  onDirectInput?: ((tab: AgentTab) => void) | undefined
}

/**
 * Whether the Worker refused an answer to a control request as invalid. It checks each
 * answer before it stores or sends anything, so the request still waits, and its state
 * stays as it is. After any other failure, the browser cannot tell what the Worker did.
 */
function isInvalidAnswerRefusal(error: unknown): boolean {
  return error instanceof ChannelError && error.source === 'rpc' && error.code === Code.InvalidArgument
}

/** An agent for `openAgentInWorkspace` to open, and where. */
export interface WorkspaceAgentOpen {
  checkoutPinId?: string | undefined
  workspaceId: string
  workerId: string
  workingDir: string
  agentProvider: AgentProvider
  /** The provider's session to resume; absent starts a new one. */
  sessionId?: string | undefined
  /** See `TabCreationOrigin.select`. Default true. */
  select?: boolean | undefined
  /** Set for a suggested folder: runs in place of an error when the folder is gone. */
  onFolderGone?: (() => void) | undefined
}

/** What the response of the Worker says about the answer that the user sent. */
function answerResultOf({ state, answeredBefore }: { state: ControlResponseState, answeredBefore?: boolean }): ControlAnswerResult {
  switch (state) {
    case ControlResponseState.COMPLETED:
      return answeredBefore
        ? 'answered-before'
        : 'answered'
    case ControlResponseState.CANCELED:
      return 'answered-before'
    default:
      return 'failed'
  }
}

/** How `handleOpenAgent` shows the agent that it opens. */
export interface HandleOpenAgentOptions {
  /** See `TabCreationOrigin.select`. Default true. */
  select?: boolean | undefined
}

export function useAgentOperations(props: UseAgentOperationsProps) {
  const providerStore = props.providerStore ?? createAvailableProvidersStore()
  useAvailableProviders(
    () => props.getCurrentTabContext().workerId,
    () => true,
    providerStore,
  )

  /** Look up the workerId for a given agent from the projection join. */
  const getAgentWorkerId = (agentId: string): string => {
    return props.view.getAgentTab(agentId)?.workerId ?? ''
  }

  const notifyDirectInput = (agentId: string) => {
    const tab = props.view.getAgentTab(agentId)
    if (tab)
      props.onDirectInput?.(tab)
  }

  const resolvePreferredProvider = (workerId: string): AgentProvider | null => {
    const available = providerStore.providers(workerId) ?? []
    if (available.length === 0)
      return null

    const defaultProvider = resolveInstalledDefaultProvider(accountStore.launchDefaultForNewTab().provider, available)
    if (defaultProvider !== undefined)
      return defaultProvider

    const activeTab = props.selection.activeTabForWorkspace(props.getActiveWorkspaceId() ?? '')
    if (activeTab?.type === TabType.AGENT && activeTab.agentProvider && available.includes(activeTab.agentProvider))
      return activeTab.agentProvider

    const mru = getMruProviders().find(p => available.includes(p))
    if (mru)
      return mru

    return available[0] ?? null
  }

  // Create through Worker publication and return after local observation:
  // the id of the new agent tab once this window shows it, or undefined when
  // no agent opened. Record account-scoped provider usage after the Worker
  // confirms the commit.
  const openAgentInWorkspace = async (open: WorkspaceAgentOpen): Promise<string | undefined> => {
    if (!props.isWorkerAvailableForLaunch(open.workerId))
      return undefined
    let observedTabId: string | undefined
    const onError = (error: unknown) => showWarnToast('Failed to open agent', error)
    const observed = await props.creation.openAgent({
      workspaceId: open.workspaceId,
      workerId: open.workerId,
      retryKey: 'agent-operations',
      request: {
        launch: {
          agentProvider: open.agentProvider,
          workingDir: open.workingDir,
          ...(open.checkoutPinId
            ? { checkoutPinId: open.checkoutPinId }
            : {}),
          ...openAgentRequestOptions(open.agentProvider),
        },
        ...(open.sessionId
          ? {
              sessionSource: {
                case: 'resumeSessionId' as const,
                value: open.sessionId,
              },
            }
          : {}),
      },
      select: open.select,
      onCommitted: () => touchMruProvider(open.agentProvider),
      onObserved: (tab) => {
        if (tab)
          observedTabId = tab.id
      },
      ...(open.onFolderGone
        ? suggestedFolderHandlers(open, open.onFolderGone, onError)
        : { onError }),
    })
    return observed
      ? observedTabId
      : undefined
  }
  let openGeneration = 0

  // Open a new agent in the active workspace (for click handlers).
  // For a live target, use the explicit provider or choose from the active
  // agent tab's provider, the MRU provider and the Worker's available providers.
  // Open configuration when a selected launch needs a Worker, folder or provider.
  //
  // `target` says WHERE the agent runs, and `resolveLaunchContext` states the
  // rule. Omit it and the agent follows the active tab, as the tab bar needs.
  // The branch context menu passes the branch's own worker and checkout instead
  // -- that branch is often on a different machine than the focused tab.
  //
  // The target does NOT decide the workspace: the tab is placed on the ACTIVE
  // workspace's focused tile, so a caller acting on another workspace's branch
  // selects that workspace first.
  //
  // Resolves with the id of the new agent tab once this window shows it. It
  // resolves with undefined when no agent opened, and when the new agent
  // dialog opened instead: the dialog opens the agent, if any, on its own.
  const handleOpenAgent = async (providerOverride?: AgentProvider, target?: NewTabTarget, options: HandleOpenAgentOptions = {}): Promise<string | undefined> => {
    if (!props.isActiveWorkspaceMutatable())
      return undefined
    const ws = props.activeWorkspace()
    if (!ws)
      return undefined
    const { workerId, workingDir, exact } = resolveLaunchContext(target ?? {}, props.getCurrentTabContext())
    const provider = workerId && workingDir && props.isWorkerAvailableForLaunch(workerId)
      ? providerOverride ?? resolvePreferredProvider(workerId)
      : null
    // The launcher resolves the same target by the same rule. It then replaces
    // the location of an active tab that is offline or lost its folder.
    const openLauncher = () => {
      if (options.select === false)
        return
      props.openAgentDraft({
        ...target,
        ...(providerOverride === undefined
          ? {}
          : { provider: providerOverride }),
      })
    }
    if (provider === null) {
      openLauncher()
      return undefined
    }
    const requestGeneration = ++openGeneration
    props.setNewAgentLoadingProvider(provider)
    try {
      // Only a successful open counts as a use: a refused or failed open
      // records nothing, so the MRU list keeps reflecting real usage.
      return await openAgentInWorkspace({
        checkoutPinId: target?.checkoutPinId,
        workspaceId: ws.id,
        workerId,
        workingDir,
        agentProvider: provider,
        select: options.select,
        onFolderGone: exact
          ? undefined
          : openLauncher,
      })
    }
    finally {
      if (requestGeneration === openGeneration)
        props.setNewAgentLoadingProvider(null)
    }
  }

  // Answers ONE control request INSTANCE: the one the caller captured before it
  // acted (AgentEditorPanel / controlResponseHandling). The request carries the
  // agent id, the request id and the per-instance claim token together, so the
  // answer cannot pair an id from one instance with a token from another. It
  // still carries all three after the request leaves the store, which is what a
  // double-submit or an answer-after-cancel race needs.
  //
  // A decision goes to AnswerControl, where the Worker's provider builds the
  // runtime's own answer. A recording goes to RecordControlResponse, which saves
  // the response that the Worker already holds, or reports its state. Neither
  // RPC takes an answer that the browser wrote.
  const handleControlAnswer = async (
    request: Parameters<ControlAnswerHandler>[0],
    answer: Parameters<ControlAnswerHandler>[1],
    /** An answer from outside the chat leaves the chat where the reader left it. */
    options: { scrollActiveChat: boolean } = { scrollActiveChat: true },
  ): Promise<ControlAnswerResult> => {
    if (options.scrollActiveChat)
      props.forceScrollToBottom?.()
    const { agentId, requestId } = request
    notifyDirectInput(agentId)
    const workerId = getAgentWorkerId(agentId)
    // Use the captured request's token even if a new request reuses its ID.
    const claimToken = request.claimToken ?? ''
    let response
    try {
      response = answer.kind === 'decision'
        ? await workerAgent.answerControl(workerId, {
            agentId,
            requestId,
            claimToken,
            decision: answer.decision,
            clientId: getTabInstanceId(),
          })
        : await workerAgent.recordControlResponse(workerId, {
            agentId,
            requestId,
            claimToken,
          })
    }
    catch (error) {
      if (!isInvalidAnswerRefusal(error))
        props.controlStore.setResponseState(request, ControlResponseState.UNSPECIFIED)
      throw error
    }
    props.controlStore.setResponseState(request, response.state)
    if (response.error)
      throw new ControlResponseDeliveryError(response.state, response.error)
    const result = answerResultOf(response)
    if (result !== 'failed')
      props.controlStore.removeRequest(agentId, requestId, request.claimToken)
    return result
  }

  const handleControlAnswerGroup: ControlAnswerGroupHandler = async (entries) => {
    if (entries.length === 0)
      return 'failed'
    if (entries.length === 1) {
      const only = entries[0]!
      return handleControlAnswer(only.request, { kind: 'decision', decision: only.decision })
    }
    props.forceScrollToBottom?.()
    const agentId = entries[0]!.request.agentId
    notifyDirectInput(agentId)
    const workerId = getAgentWorkerId(agentId)
    let response
    try {
      response = await workerAgent.answerControlGroup(workerId, {
        agentId,
        items: entries.map(entry => ({
          requestId: entry.request.requestId,
          claimToken: entry.request.claimToken ?? '',
          decision: entry.decision,
        })),
        clientId: getTabInstanceId(),
      })
    }
    catch (error) {
      if (!isInvalidAnswerRefusal(error)) {
        for (const entry of entries)
          props.controlStore.setResponseState(entry.request, ControlResponseState.UNSPECIFIED)
      }
      throw error
    }
    if (response.error)
      throw new ControlResponseDeliveryError(response.state, response.error)
    const result = answerResultOf(response)
    if (result !== 'failed') {
      for (const entry of entries)
        props.controlStore.removeRequest(entry.request.agentId, entry.request.requestId, entry.request.claimToken)
    }
    return result
  }

  // Interrupt the given agent's current turn. The worker dispatches
  // the provider-specific signal (Codex turn/cancel, Claude Code
  // interrupt control payload, etc.), so the frontend doesn't have
  // to synthesize provider JSON.
  const handleInterrupt = async (agentId: string) => {
    try {
      const workerId = getAgentWorkerId(agentId)
      await workerAgent.interruptAgent(workerId, { agentId })
    }
    catch (err) {
      showWarnToast('Failed to interrupt', err)
    }
  }

  /**
   * Ask the worker to set, clear, pause or resume a session goal, and let a refusal
   * reach the caller.
   *
   * Writes nothing locally on success. Every provider echoes a goal change back
   * as a notification, so an optimistic write would race an echo already in
   * flight and the control would visibly flip back -- the same discipline
   * handleInterrupt keeps.
   *
   * A provider states its own reason -- ZCode answers "Cannot manage goals while a prompt
   * is running" -- and where the reader reads it depends on which surface asked. The Set
   * dialog stays open and has a slot for a refusal, so it states the provider's words
   * there. See RL-004.
   */
  const updateGoal = async (agentId: string, action: GoalAction, objective?: string): Promise<void> => {
    await workerAgent.updateAgentGoal(getAgentWorkerId(agentId), {
      agentId,
      action: goalActionToProto(action),
      objective: objective ?? '',
    })
  }

  /**
   * A goal verb from the card's own menu. Its refusal has no dialog to land in, so it
   * reports through a toast and answers whether the verb took effect.
   */
  const handleGoalAction = async (agentId: string, action: GoalAction, objective?: string) => {
    try {
      await updateGoal(agentId, action, objective)
      return true
    }
    catch (err) {
      showWarnToast('Failed to update the session goal', err)
      return false
    }
  }

  /**
   * Record the reader's approval of one action that the agent's automatic reviewer
   * denied, so the agent may retry it once.
   *
   * A refusal reports through a toast and still reaches the caller, so the control that
   * asked can re-enable itself. A repeated approval of one review succeeds, because the
   * worker records each review's approval once.
   */
  const handleApproveAutoReviewDenial = async (agentId: string, messageId: string, reviewId: string): Promise<void> => {
    notifyDirectInput(agentId)
    try {
      await workerAgent.approveAutoReviewDenial(getAgentWorkerId(agentId), { agentId, messageId, reviewId })
    }
    catch (err) {
      showWarnToast('Failed to approve the action', err)
      throw err
    }
  }

  const handleRespondAgentStartupPrompt = async (agentId: string, promptId: string, proceed: boolean): Promise<void> => {
    notifyDirectInput(agentId)
    try {
      await workerAgent.respondAgentStartupPrompt(getAgentWorkerId(agentId), { agentId, promptId, proceed })
    }
    catch (err) {
      showWarnToast('Failed to send startup confirmation', err)
      throw err
    }
  }

  /**
   * Ask the worker to stop the running turn and send its input again on a
   * faster model. It resolves true when the worker accepts the retry. A
   * refusal shows a toast and resolves false, so the call never rejects.
   *
   * The worker answers when it accepts the retry, before the stop and the new
   * turn. The transcript reports a failure of those later steps, not this call.
   */
  const handleRetryTurn = async (agentId: string, turnId: string, model: string): Promise<boolean> => {
    notifyDirectInput(agentId)
    try {
      await workerAgent.retryAgentTurn(getAgentWorkerId(agentId), { agentId, turnId, model })
      return true
    }
    catch (err) {
      showWarnToast('Failed to retry on a faster model', err)
      return false
    }
  }

  const settingVersions = new Map<string, Map<string, number>>()
  const pendingSettingRequests = new Map<string, number>()

  const beginSettingRequest = (agentId: string, keys: readonly string[]) => {
    const versions = settingVersions.get(agentId) ?? new Map<string, number>()
    settingVersions.set(agentId, versions)
    for (const key of keys)
      versions.set(key, (versions.get(key) ?? 0) + 1)
    pendingSettingRequests.set(agentId, (pendingSettingRequests.get(agentId) ?? 0) + 1)
    return new Map(versions)
  }

  const finishSettingRequest = (agentId: string) => {
    const pending = (pendingSettingRequests.get(agentId) ?? 1) - 1
    if (pending > 0) {
      pendingSettingRequests.set(agentId, pending)
      return
    }
    pendingSettingRequests.delete(agentId)
    settingVersions.delete(agentId)
  }

  const requestStillOwnsAxis = (agentId: string, versions: Map<string, number>, axis: string) =>
    (settingVersions.get(agentId)?.get(axis) ?? 0) === (versions.get(axis) ?? 0)

  const reconcileSettingSettlements = (
    agentId: string,
    requestVersions: Map<string, number>,
    settlements: Awaited<ReturnType<typeof workerAgent.updateAgentSettings>>['optionSettlements'],
  ) => {
    const current = props.view.getAgentTab(agentId)?.optionValues || {}
    const reconciled = { ...current }
    let changed = false
    for (const [axis, settlement] of Object.entries(settlements)) {
      if (settlement.state !== AgentOptionSettlementState.CONFIRMED || !requestStillOwnsAxis(agentId, requestVersions, axis))
        continue
      if (settlement.value === undefined) {
        if (axis in reconciled) {
          delete reconciled[axis]
          changed = true
        }
      }
      else if (reconciled[axis] !== settlement.value) {
        reconciled[axis] = settlement.value
        changed = true
      }
    }
    if (changed)
      props.metadata.patch(agentId, { optionValues: reconciled })
  }

  /** Give a running agent another role, or none with an empty ID. The state of the agent brings the change to its tab. */
  const handleAgentRoleChange = async (agentId: string, roleId: string) => {
    const agent = props.view.getAgentTab(agentId)
    if (!agent?.workerId)
      return
    try {
      await workerAgent.updateAgentSettings(agent.workerId, { agentId, settings: { roleId } })
      showInfoToast(roleId === ''
        ? `${tabDisplayLabel(agent)} works without a role from its next input on.`
        : `${tabDisplayLabel(agent)} gets the role with its next input.`)
    }
    catch (err) {
      showWarnToast('Failed to change the role', err)
    }
  }

  /**
   * The single entry point for each settings change.
   *
   * Every change is a map of option-group id -> value. A plain option pick sets one
   * axis, and an action button such as Codex "Bypass permissions" sets several. The
   * handler writes every axis optimistically into the tab's one generic `optionValues`
   * map, keyed by group id, for the well-known axes and the provider extras alike.
   * Then it sends one updateAgentSettings RPC that carries `{ options: sets }`. The
   * worker owns the live application, the restart fallback, and the settlement of the
   * complete change.
   */
  const handleAgentSettingChange = async (agentId: string, change: ProviderSettingChange) => {
    const { sets } = change
    const permissionPreset = PERMISSION_PRESET_SPECS.find(spec => spec.kind === change.permissionPreset)?.protoKind
    const keys = Object.keys(sets)
    if (keys.length === 0)
      return
    const agent = props.view.getAgentTab(agentId)
    if (!agent || !agent.workerId)
      return
    // Refuse a change for an agent that has reported no option catalog yet: there is no group to
    // back the optimistic write, so the UI would show a selection nothing can reconcile, and the
    // RPC would target an axis the running session may not validate. The pre-unification model/effort
    // handler refused the same way on an empty availableModels list; programmatic callers (the
    // control-request bypass switch, the plan-mode toggle) can otherwise reach here
    // with an empty catalog because a static provider constant controls their visibility, not the
    // live catalog.
    if (!agent.optionGroups || agent.optionGroups.length === 0)
      return

    // Capture each axis's prior optimistic value so a rollback can restore it exactly --
    // including deleting a key that had none. Writing '' instead would make
    // agentTabOptionGroups treat '' as a real override and blank the group's selection
    // (showing its default) rather than falling through to the catalog's confirmed currentValue.
    const priors = keys.map(key => ({
      key,
      hadPrevious: agent.optionValues != null && key in agent.optionValues,
      previous: agent.optionValues?.[key],
    }))

    // Optimistic update -- apply EVERY axis in one patch so a multi-axis change shows its
    // combined state atomically. setOptionValue preserves the other axes' optimistic values and
    // enforces the "never store empty" invariant (an empty value deletes the key rather than
    // blanking the group with a spurious '' override).
    let optimistic = agent.optionValues
    for (const key of keys) {
      const value = sets[key]
      // Unreachable — key comes from Object.keys(sets) — and '' would carry
      // meaning here, so the guard skips instead of defaulting.
      if (value === undefined)
        continue
      optimistic = setOptionValue(optimistic, key, value)
    }
    props.metadata.patch(agentId, { optionValues: optimistic })

    const requestVersions = beginSettingRequest(agentId, keys)

    // Scope the in-flight marker to THIS agent AND to the axes this change touches, so the
    // statusChange handler suppresses optimistic-value overwrites only for these axes on this
    // agent -- another agent's unrelated push, and a server-initiated change to a DIFFERENT axis
    // on this same agent, still apply their own confirmed current values.
    props.settingsLoading.start(agentId, keys)
    let resp: Awaited<ReturnType<typeof workerAgent.updateAgentSettings>>
    try {
      resp = await workerAgent.updateAgentSettings(
        agent.workerId,
        {
          agentId,
          settings: {
            options: { ...sets },
            ...(permissionPreset === undefined
              ? {}
              : { permissionPreset }),
          },
        },
        {
          timeoutMs: workspaceBootstrapTimeoutMs(),
        },
      )
    }
    catch (err) {
      // Roll back every axis this change set (other axes preserved via the spread). Restore
      // each axis's prior value, or delete its key when it had no optimistic value before --
      // so the group falls back to the catalog's confirmed currentValue instead of a spurious
      // empty override.
      //
      // Roll back an axis only when this request still owns its version. A newer
      // request can select the same value, so value equality cannot detect this race.
      const current = props.view.getAgentTab(agentId)
      const rolledBack = {
        ...current?.optionValues,
      }
      let didRollback = false
      for (const { key, hadPrevious, previous } of priors) {
        if (!requestStillOwnsAxis(agentId, requestVersions, key))
          continue
        didRollback = true
        if (hadPrevious)
          rolledBack[key] = previous as string
        else
          delete rolledBack[key]
      }
      if (didRollback)
        props.metadata.patch(agentId, { optionValues: rolledBack })
      props.settingsLoading.stop(agentId, keys)
      finishSettingRequest(agentId)
      showWarnToast(`Failed to change ${keys.map(key => optionGroupLabel(agent.optionGroups, key)).join(', ')}`, err)
      return
    }
    // The RPC succeeded. Clear the in-flight marker and reconcile OUTSIDE the rollback
    // guard above: a fault while reconciling a confirmed change must not be mistaken for
    // an RPC failure, which would revert the just-applied value and pop a false error
    // toast. Stop FIRST so a (theoretical) reconcile fault can't strand the spinner until
    // the safety-net timeout; reconcile runs synchronously right after, so no status push
    // can interleave and overwrite the optimistic value before it snaps.
    props.settingsLoading.stop(agentId, keys)
    try {
      reconcileSettingSettlements(agentId, requestVersions, resp.optionSettlements ?? {})
    }
    finally {
      finishSettingRequest(agentId)
    }
  }

  /**
   * Forget the state of one agent tab that this client closes.
   *
   * Separate from the tombstone, because the two have different owners: the
   * tombstone is one CRDT op that a caller may want to batch with others, and
   * this is state that only this client holds. The metadata sweep forgets the
   * same state when a tab leaves by another path, such as a close in another
   * window. This call does not wait for that sweep.
   */
  const retireAgentTabLocally = (agentId: string) => {
    const retired = new Set([agentId])
    forgetRetiredAgents(props, retired, props.metadata.endedTabs(retired))
  }

  // Close an agent.
  //
  // All store mutations run synchronously so the UI updates the moment
  // the caller returns. The worker close RPC and Hub unregister are
  // fire-and-forget; failures are surfaced via toast without blocking
  // the UI or rolling back the local state — the tab is already gone.
  const handleAgentClose = (agentId: string, worktree: WorktreeCloseChoice = NO_WORKTREE_CHOICE, committedWorkerId?: string): Promise<TabCloseOutcome | undefined> => {
    const workerId = committedWorkerId ?? getAgentWorkerId(agentId)
    const bridge = getLayoutBridge()

    // Synchronous local cleanup: the tab disappears immediately.
    retireAgentTabLocally(agentId)
    if (committedWorkerId === undefined)
      emitRemoveTab(TabType.AGENT, agentId)

    // The TombstoneTab op above is the removal: the tab leaves the projection
    // and therefore every view, and the hub broadcasts it to peer clients via
    // /ws/userevents.
    //
    // Background: kill the subprocess, DB-close the agent, optionally
    // remove the worktree. Partial failures come back as a non-empty
    // failure_message on the close's outcome; the resolved result lets the
    // delete-branch flow report the actual worktree outcome.
    const result = closeTabOnWorker(workerId, { type: TabType.AGENT, id: agentId }, worktree, 'Failed to close agent')

    // Confirmed ordinary teardown includes the Worker's canonical native sweep.
    // That sweep publishes the layout events which retire a late view, so this
    // path only reclaims local state for the ids the Worker reports.
    void result.then((resp) => {
      if (!resp || getLayoutBridge() !== bridge)
        return
      if (committedWorkerId !== undefined) {
        // Confirmed ordinary teardown includes the Worker's canonical native
        // sweep, which publishes its own layout events. This client publishes
        // no second tombstone here. An event can land before this outcome, so a
        // reported view may be gone from the projection while its per-agent
        // stores remain. Every reported id is reclaimed for that reason.
        if (resp.teardownState === TabTeardownState.CONFIRMED) {
          for (const id of resp.descendantAgentIds ?? [])
            retireAgentTabLocally(id)
        }
        return
      }
      // The unacknowledged close publishes the descendant tombstones itself.
      // The Hub rejects a tombstone for an id it has no record for, and that
      // rejection fails the whole batch, so only live records are sent.
      const ids = (resp.descendantAgentIds ?? []).filter(hasLiveTabRecord)
      for (const id of ids)
        retireAgentTabLocally(id)
      if (ids.length > 0)
        emitRemoveTabs(TabType.AGENT, ids)
    })

    return result
  }

  return {
    providerStore,
    resolvePreferredProvider,
    failoverAgent: workerAgent.failoverAgent,
    openAgentInWorkspace,
    handleOpenAgent,
    handleControlAnswer,
    handleControlAnswerGroup,
    handleInterrupt,
    updateGoal,
    handleGoalAction,
    handleApproveAutoReviewDenial,
    handleRespondAgentStartupPrompt,
    handleRetryTurn,
    handleAgentSettingChange,
    handleAgentRoleChange,
    handleAgentClose,
    retireAgentTabLocally,
  }
}
