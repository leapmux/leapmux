import type { CatchUpPhase } from './agentEvents'
import type { WatchEventsHandle } from '~/api/workerRpc'
import type { AgentEvent, TerminalEvent } from '~/generated/proto/leapmux/v1/watch_pb'
import type { createLoadingSignal } from '~/hooks/createLoadingSignal'
import type { AgentActivityStore } from '~/stores/agentActivity.store'
import type { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import type { createAgentSessionStore } from '~/stores/agentSession.store'
import type { createChatStore } from '~/stores/chat.store'
import type { createControlStore } from '~/stores/control.store'
import type { QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import type { WorkerOnlineStore } from '~/stores/workerOnline.store'
import { batch, createEffect, createMemo, onCleanup, untrack } from 'solid-js'
import { showWarnToastUnlessDisconnected } from '~/components/common/Toast'
import { addTerminalInstanceReadyListener, getTerminalInstance } from '~/components/terminal/TerminalView'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WatchMode, WatchReplayMode } from '~/generated/proto/leapmux/v1/watch_pb'
import { sameKeys } from '~/lib/sameKeys'
import { applyTerminalData, bufferHasVisibleContent } from '~/lib/terminal'
import { isPublishedActivityState } from '~/stores/agentActivity.store'
import { exceedsCatchUpGapLimit } from '~/stores/chatLiveTail'
import { createPerAgentStore } from '~/stores/chatPerAgentStore'
import { parseTabKey } from '~/stores/tab.helpers'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import {
  clearPerTurnLiveState,
  handleActivityChanged,
  handleAgentMessage,
  handleAgentStatusChange,
  handleControlRequest,
} from './agentEvents'
import {
  applyTerminalStatusChange,
  handleTerminalBell,
  handleTerminalNotification,
  handleTerminalProgress,
  handleTerminalTitleChanged,
  markTerminalExited,
} from './terminalEvents'
import { useWatchEventsStreams } from './useWatchEventsStreams'
import { agentWatchEntry, buildWatchPlans } from './watchPlan'

function warnChatHistoryLoadFailed(err: unknown): void {
  showWarnToastUnlessDisconnected('Failed to load chat history', err)
}

/** Retain a terminal frame until its xterm instance mounts. */
export interface PendingTerminalDataFrame {
  data: Uint8Array
  isSnapshot: boolean
  endOffset: bigint
}

/**
 * Limit the number of buffered frames per terminal before its xterm instance mounts.
 * Without this limit, a terminal that never mounts retains every live output frame.
 * This can occur when the terminal stays hidden or its startup or rendering fails.
 * A later snapshot restores the content from the worker's ring buffer.
 */
export const MAX_PENDING_TERMINAL_FRAMES = 256

/**
 * Queue TerminalData until an xterm instance mounts. A snapshot removes the earlier deltas.
 * Return true when the frame limit removes the oldest frames.
 * The caller must then request a full snapshot because incremental catch-up cannot restore those bytes.
 * See TerminalMeta.needsResync.
 */
export function enqueuePendingTerminalData(
  pending: Map<string, PendingTerminalDataFrame[]>,
  terminalId: string,
  frame: PendingTerminalDataFrame,
): boolean {
  const queue = pending.get(terminalId) ?? []
  if (frame.isSnapshot)
    queue.length = 0
  queue.push(frame)
  // Remove the oldest frames when a terminal never mounts.
  // A snapshot clears the queue, so this limit applies to a long sequence of deltas.
  let evicted = false
  if (queue.length > MAX_PENDING_TERMINAL_FRAMES) {
    queue.splice(0, queue.length - MAX_PENDING_TERMINAL_FRAMES)
    evicted = true
  }
  pending.set(terminalId, queue)
  return evicted
}

/**
 * Collect the agent tabs of the supplied offline workers.
 * The caller supplies tabs from every workspace in the account.
 * A tab that another worker hosts retains its connected state.
 */
export function collectOfflineAgents(
  tabs: readonly Tab[],
  offlineWorkerIds: ReadonlySet<string>,
): AgentTab[] {
  return tabs.filter((tab): tab is AgentTab => isAgentTab(tab) && offlineWorkerIds.has(tab.workerId ?? ''))
}

/**
 * Clear the agent's live indicators when its worker goes offline.
 * A lost connection can omit these events:
 * - The result row.
 * - The turn-end divider.
 * - The INACTIVE status change.
 * Those events normally clear the indicators.
 * This separate cleanup prevents stale thinking counters and tool badges throughout the outage.
 * The export permits direct tests without the connection hook's internal offline signal.
 */
export function clearOfflineAgentState(
  agentId: string,
  stores: {
    chatStore: ReturnType<typeof createChatStore>
    agentSessionStore: ReturnType<typeof createAgentSessionStore>
    agentActivityStore?: AgentActivityStore
  },
): void {
  // An offline worker cannot report that the agent settled.
  // Remove its stored activity level so the view removes the spinner and the unusable Interrupt button.
  stores.agentActivityStore?.forget(agentId)
  stores.chatStore.clearLiveCompaction(agentId)
  stores.agentSessionStore.clearModelAPIRetry(agentId)
  clearPerTurnLiveState(agentId, stores)
}

interface ReplayPaging {
  pageLimit: number | undefined
  skipped: boolean
}

function needsTailReanchor(lastSeq: bigint, liveSeq: bigint, mayReplaceWindow: boolean, replay?: ReplayPaging): boolean {
  return lastSeq === 0n || (mayReplaceWindow && exceedsCatchUpGapLimit(liveSeq, lastSeq, replay?.pageLimit))
}

export function reconcileLaggingTails(deps: {
  agentTabs: () => ReadonlyArray<{ id: string, workerId: string }>
  hasNewerMessages: (agentId: string) => boolean
  hasPendingLatestAnchor?: (agentId: string) => boolean
  caughtUpToLiveTail: (agentId: string) => boolean
  isTailFillDeferred: (agentId: string) => boolean
  getLastSeq: (agentId: string) => bigint
  getLiveTailSeq: (agentId: string) => bigint
  getReplayPaging?: (agentId: string) => ReplayPaging | undefined
  clearReplayPaging?: (agentId: string) => void
  isFetchingNewer: (agentId: string) => boolean
  isFetchingOlder: (agentId: string) => boolean
  isReplaying: (agentId: string) => boolean
  keepsReadingPosition: (agentId: string) => boolean
  keepHistoryWindow: (agentId: string) => void
  catchUpToTail: (workerId: string, agentId: string, afterSeq: bigint) => void
  resumeDeferredTailFill: (workerId: string, agentId: string) => void
  jumpToLatest: (workerId: string, agentId: string) => void
}): void {
  for (const tab of deps.agentTabs()) {
    if (!tab.workerId)
      continue
    if (deps.isFetchingNewer(tab.id) || deps.isFetchingOlder(tab.id))
      continue
    if (deps.hasPendingLatestAnchor?.(tab.id)) {
      deps.jumpToLatest(tab.workerId, tab.id)
      continue
    }
    if (deps.caughtUpToLiveTail(tab.id)) {
      if (!deps.isReplaying(tab.id))
        deps.clearReplayPaging?.(tab.id)
      continue
    }
    const lastSeq = deps.getLastSeq(tab.id)
    const atTail = !deps.hasNewerMessages(tab.id)
    const deferred = deps.isTailFillDeferred(tab.id)
    const requiresReplacement = needsTailReanchor(lastSeq, deps.getLiveTailSeq(tab.id), atTail || deferred, deps.getReplayPaging?.(tab.id))
    if (lastSeq > 0n && (requiresReplacement || deferred) && deps.keepsReadingPosition(tab.id)) {
      deps.keepHistoryWindow(tab.id)
      continue
    }
    // Automatic recovery skips a large gap. Reader-driven paging still crosses it.
    if (requiresReplacement) {
      deps.jumpToLatest(tab.workerId, tab.id)
      continue
    }
    // WatchEvents supplies the first page of a small gap. Read any remainder after replay.
    if (deps.isReplaying(tab.id))
      continue
    if (atTail)
      deps.catchUpToTail(tab.workerId, tab.id, lastSeq)
    else if (deferred)
      deps.resumeDeferredTailFill(tab.workerId, tab.id)
  }
}

export interface WorkspaceConnectionParams {
  chatStore: ReturnType<typeof createChatStore>
  agentInputQueueStore: ReturnType<typeof createAgentInputQueueStore>
  view: TabView
  metadata: TabMetadataStore
  selection: TabSelectionStore
  controlStore: ReturnType<typeof createControlStore>
  agentSessionStore: ReturnType<typeof createAgentSessionStore>
  agentActivityStore: AgentActivityStore
  settingsLoading: ReturnType<typeof createLoadingSignal>
  repoGitStore: ReturnType<typeof createRepoGitStore>
  quakeStore: QuakeTerminalStore
  /**
   * The focused tab's quake key, or null when the tab has none.
   * Use the shell's accessor so this hook and QuakeTerminalPanel select the same visible shell.
   * See isQuakeEntryOnScreen.
   */
  getActiveQuakeKeyId: () => string | null
  getActiveWorkspaceId: () => string | null
  /**
   * Play the alert after the worker reports that the agent settled. handleAgentSettled sets the
   * badge.
   */
  onAgentSettled?: (agentId: string, numToolUses?: number) => void
  canNotifyOnCompletion?: (agentId: string) => boolean
  /**
   * Refresh git status and the directory tree after each turn ends.
   * onAgentSettled can occur later when a subagent still runs after that turn.
   * The working tree needs a refresh at the turn boundary in either case.
   */
  onTurnEndRefresh?: (agentId: string) => void
  /**
   * Called once each time a worker that this client marked offline becomes
   * reachable again, with that worker's id.
   *
   * The watch replay after a reconnect cannot move every tab to the state of
   * the worker: it states a status only for a terminal in FULL mode, so a
   * background terminal learns nothing from it.
   *
   * AppShell passes `reaskWorkerTerminals` of `useTabHydrators`, which asks the
   * worker again for every terminal on it.
   */
  onWorkerReconnected?: (workerId: string) => void
  /**
   * The workers whose watch stream this client lost. This hook is the one
   * writer, and the surfaces that show a terminal status read the store.
   */
  workerOnline: WorkerOnlineStore
  /**
   * Bring a tab on screen, as a click on it in the sidebar does. A click on a
   * terminal's desktop notification reveals the terminal's tab through it.
   */
  revealTab: (tab: Tab) => void
  /** True when a draft tab currently covers the tile's active real tab. */
  isTileCoveredByDraft?: (tileId: string) => boolean
}

type ReplayTopic = 'activity' | 'goal' | 'tasks'

interface RequestedReplay {
  workerId: string
  rootAgentId: string | undefined
  replayId: bigint
  cursorSeq: bigint
  observedThrough: bigint
  replayCoveredThrough: bigint | undefined
  liveClaims: Set<ReplayTopic>
}

export function useWorkspaceConnection(params: WorkspaceConnectionParams) {
  const { chatStore, agentInputQueueStore, view, metadata, selection, controlStore, agentSessionStore, agentActivityStore, settingsLoading, repoGitStore } = params
  const pendingReanchors = new Map<string, { signal: AbortSignal | undefined, result: Promise<boolean> }>()
  const replayPaging = createPerAgentStore<ReplayPaging | undefined>(undefined)
  let abortSignalFor: (workerId: string) => AbortSignal | undefined = () => undefined
  let agentReplaySignal: (workerId: string, agentId: string) => AbortSignal | undefined = () => undefined

  const recoverySignal = (workerId: string, agentId: string) =>
    agentReplaySignal(workerId, agentId) ?? abortSignalFor(workerId)

  const mayReplaceHistory = (agentId: string): boolean =>
    !chatStore.viewportJumpPending(agentId) && (chatStore.getLastSeq(agentId) === 0n || !chatStore.keepsReadingPosition(agentId))

  function reanchorHistory(workerId: string, agentId: string): void {
    const signal = recoverySignal(workerId, agentId)
    const deletion = chatStore.hasPendingLatestAnchor(agentId)
    if (deletion && !agentReplaySignal(workerId, agentId))
      return
    const pending = pendingReanchors.get(agentId)
    if (pending && pending.signal === signal)
      return
    const mayReplace = () => view.getAgentTab(agentId)?.workerId === workerId && mayReplaceHistory(agentId)
    const pageLimit = replayPaging.get(agentId)?.pageLimit
    function request() {
      return chatStore.jumpToLatestMessages(workerId, agentId, signal, {
        mayReplace,
        pageLimit,
        reportForwardFillError: warnChatHistoryLoadFailed,
      })
    }
    const result = request().catch((error: unknown) => {
      // One retry can recover a transient failure without repeatedly retrying an empty window.
      if (!deletion || signal?.aborted || signal !== agentReplaySignal(workerId, agentId)
        || view.getAgentTab(agentId)?.workerId !== workerId || !chatStore.hasPendingLatestAnchor(agentId)) {
        throw error
      }
      return request()
    })
    const owner = { signal, result }
    pendingReanchors.set(agentId, owner)
    void result.catch(warnChatHistoryLoadFailed).finally(() => {
      if (pendingReanchors.get(agentId) === owner)
        pendingReanchors.delete(agentId)
    })
  }

  // Retain each transmitted FULL receipt and its independent live topic claims.
  const resumeTails = new Map<string, RequestedReplay>()
  // Retain TerminalData until the xterm instance mounts.
  // A snapshot removes earlier deltas that it replaces.
  const pendingTerminalData = new Map<string, PendingTerminalDataFrame[]>()

  function flushPendingTerminalData(terminalId: string): void {
    const queued = pendingTerminalData.get(terminalId)
    if (!queued?.length)
      return
    const instance = getTerminalInstance(terminalId)
    if (!instance)
      return
    pendingTerminalData.delete(terminalId)
    const tab = view.getTerminalTab(terminalId)
    const checkContent = tab && !tab.contentReady
    let lastOffset = metadata.get(terminalId)?.lastOffset ?? 0
    for (const frame of queued) {
      const onParsed = () => {
        if (checkContent && bufferHasVisibleContent(instance.terminal))
          metadata.patch(terminalId, { contentReady: true })
      }
      lastOffset = applyTerminalData(instance, frame.isSnapshot
        ? {
            kind: 'snapshot',
            data: frame.data,
            endOffset: Number(frame.endOffset),
            onParsed,
          }
        : {
            kind: 'delta',
            data: frame.data,
            endOffset: Number(frame.endOffset),
            currentOffset: lastOffset,
            onParsed,
          })
      if (frame.isSnapshot)
        metadata.patch(terminalId, { needsResync: false })
    }
    metadata.patch(terminalId, { lastOffset })
  }

  onCleanup(addTerminalInstanceReadyListener((id) => {
    flushPendingTerminalData(id)
  }))

  // The terminals that the view holds, placed or detached. Compared as a set, so
  // the sweep below runs when one leaves and not for each change of a tab.
  const viewTerminalIds = createMemo<Set<string>>(() => new Set([
    ...view.all().filter(isTerminalTab),
    ...view.detachedTerminalTabs(),
  ].map(tab => tab.id)), new Set(), { equals: sameKeys })

  // Release the queue of a terminal that left the view. No instance mounts for
  // it, and no later frame arrives to notice, because the watch plan drops the
  // terminal with its tab. This is the one release, for every way that a
  // terminal leaves: a close here, a close on another client, or a quake panel
  // that lets go of its shell.
  createEffect(() => {
    const terminalIds = viewTerminalIds()
    for (const terminalId of pendingTerminalData.keys()) {
      if (!terminalIds.has(terminalId))
        pendingTerminalData.delete(terminalId)
    }
  })

  let agentWorkers = new Map<string, string>()
  createEffect(() => {
    const current = new Map<string, string>()
    for (const tab of view.all()) {
      if (isAgentTab(tab) && tab.workerId)
        current.set(tab.id, tab.workerId)
    }
    for (const [agentId, workerId] of agentWorkers) {
      if (current.get(agentId) === workerId)
        continue
      const receipt = resumeTails.get(agentId)
      if (receipt === undefined || receipt.workerId === workerId)
        agentSessionStore.forgetAgentWatch(agentId, receipt?.replayId)
    }
    agentWorkers = current
  })

  const setWorkerOnline = (workerId: string, online: boolean) => {
    if (!params.workerOnline.setOnline(workerId, online) || !online)
      return
    // Release optimistic branch pins when the worker reconnects. Retain the branch values.
    // A pin rejects a broadcast that still reports the branch before a successful local change.
    // The lost connection ends that claim.
    // Without this release, a background tab can retain its pin until the page closes.
    // Such a tab issues no refresh that can confirm the new branch and remove the pin.
    repoGitStore.releaseBranchPinsForWorker(workerId)
    params.onWorkerReconnected?.(workerId)
  }

  /**
   * Require an open quake panel whose directory belongs to the focused tab.
   * Use the same accessor that QuakeTerminalPanel uses to select its visible entry.
   * A separate selection rule can put a visible shell in NOTIFY mode and stop its output.
   * Define this function before the watch-plan memo.
   * createMemo runs immediately, so a later const definition would throw before initialization.
   */
  const isQuakeEntryOnScreen = (entry: { keyId: string, open: boolean }): boolean =>
    entry.open && params.getActiveQuakeKeyId() === entry.keyId

  const watchPlans = createMemo(() =>
    buildWatchPlans(
      params.view.all(),
      params.getActiveWorkspaceId(),
      tileId => selection.activeKeyForTile(tileId),
      {
        agentReplayIdentity: agentId => replayRootFor(agentId, view.getAgentTab(agentId)?.workerId ?? '') ?? '',
        terminalAfterOffset: terminalId => untrack(() => metadata.get(terminalId)?.lastOffset ?? 0),
        // Track the resync flag so each set or clear sends the updated plan.
        // Do not track lastOffset, which changes for each pseudoterminal output chunk.
        terminalNeedsResync: terminalId => metadata.get(terminalId)?.needsResync === true,
        getAgentTab: (agentId: string) => view.getAgentTab(agentId),
        // Use FULL only for the open quake panel that belongs to the focused tab.
        // Use NOTIFY for the other shells to retain these updates:
        // - Cursor changes.
        // - Bells.
        // - Titles.
        // A reopened panel can then catch up from the worker's ring buffer.
        detachedTerminals: params.quakeStore.liveEntries().map(entry => ({
          terminalId: entry.terminalId,
          workerId: entry.workerId,
          mode: isQuakeEntryOnScreen(entry)
            ? WatchMode.FULL
            : WatchMode.NOTIFY,
        })),
      },
    ),
  )

  async function refreshRetainedRevisions(workerId: string, agentId: string, signal: AbortSignal, handle: WatchEventsHandle): Promise<void> {
    // Read the operation chosen by the reconciliation effect after the replay update.
    await Promise.resolve()
    const pending = pendingReanchors.get(agentId)
    if (pending?.signal === signal && await pending.result.catch(() => false))
      return
    if (!signal.aborted)
      await chatStore.refreshLoadedMessages(workerId, agentId, signal, handle)
  }

  /** Use the worker's root field, or a complete same-worker parent chain. */
  function replayRootFor(agentId: string, workerId: string): string | undefined {
    const visited = new Set<string>()
    let current = agentId
    while (!visited.has(current)) {
      visited.add(current)
      const tab = view.getAgentTab(current)
      if (!tab || tab.workerId !== workerId)
        return undefined
      if (tab.rootAgentId) {
        const root = view.getAgentTab(tab.rootAgentId)
        return root && root.workerId !== workerId
          ? undefined
          : tab.rootAgentId
      }
      if (!tab.parentAgentId)
        return current
      current = tab.parentAgentId
    }
    return undefined
  }

  /** Validate the exact transmitted origin before any replay effect. */
  function activeReplayFor(agentEvent: AgentEvent, streamWorkerId: string): RequestedReplay | undefined {
    const origin = agentEvent.replay?.agentId ?? ''
    const replayId = agentEvent.replay?.replayId ?? 0n
    const requested = resumeTails.get(origin)
    if (!origin || !requested || requested.workerId !== streamWorkerId
      || requested.replayId !== replayId
      || !agentSessionStore.acceptsReplay(origin, replayId)) {
      return undefined
    }
    if (view.getAgentTab(origin)?.workerId !== streamWorkerId)
      return undefined
    const destination = view.getAgentTab(agentEvent.agentId)
    if (destination && destination.workerId !== streamWorkerId)
      return undefined
    if (agentEvent.agentId !== origin) {
      const kind = agentEvent.event.case
      if (replayRootFor(origin, streamWorkerId) !== requested.rootAgentId
        || (kind !== 'goalChanged' && kind !== 'backgroundTasksChanged')
        || requested.rootAgentId === undefined || agentEvent.agentId !== requested.rootAgentId) {
        return undefined
      }
    }
    return requested
  }

  /** Protect each active receipt's root topic after an accepted live publication. */
  function claimRootTopic(workerId: string, agentId: string, topic: 'goal' | 'tasks'): void {
    for (const [origin, requested] of resumeTails) {
      if (requested.workerId === workerId
        && (requested.rootAgentId === agentId || origin === agentId)
        && agentSessionStore.acceptsReplay(origin, requested.replayId)) {
        requested.liveClaims.add(topic)
      }
    }
  }

  const handleAgentEvent = (agentEvent: AgentEvent, streamWorkerId: string, handle: WatchEventsHandle) => {
    const agentId = agentEvent.agentId
    const inner = agentEvent.event
    const isReplay = agentEvent.replay !== undefined
    const replayId = agentEvent.replay?.replayId ?? 0n
    const requested = isReplay
      ? activeReplayFor(agentEvent, streamWorkerId)
      : undefined
    if (isReplay && !requested && inner.case !== 'agentMessage')
      return
    const resumeTail = requested?.observedThrough

    // Use the frame's replay flag because live and replay events share this stream.
    // The worker registers the live watch before it sends replay events.
    // Arrival order cannot identify the delivery phase.
    // An inferred phase can suppress these effects during replay:
    // - A prompt badge.
    // - A plan title.
    // - INACTIVE cleanup.
    // See AgentEvent.replay.
    const catchUpPhase: CatchUpPhase = isReplay ? 'catchingUp' : 'live'
    const noteLiveAgentEvent = (provesRunning: boolean) => {
      if (catchUpPhase !== 'live')
        return
      const wid = view.getAgentTab(agentId)?.workerId || streamWorkerId || ''
      if (wid)
        setWorkerOnline(wid, true)
      const current = view.getAgentTab(agentId)
      if (provesRunning && current?.agentStatus === AgentStatus.INACTIVE) {
        // Record the live status so a pending ListAgents reply cannot restore its older answer.
        // See TabMetadataStore.liveStatusEpoch.
        metadata.patchLiveStatus(agentId, { agentStatus: AgentStatus.ACTIVE })
      }
    }

    switch (inner.case) {
      case 'agentMessage': {
        if (!isReplay && view.getAgentTab(agentId)?.workerId !== streamWorkerId)
          break
        // The Worker emits the result of one ordered AFTER query for this receipt.
        const previousCoverage = requested?.replayCoveredThrough
        const extendsCoverage = previousCoverage !== undefined && inner.value.seq > previousCoverage
        if (requested && extendsCoverage)
          requested.replayCoveredThrough = inner.value.seq
        if (chatStore.isMessageRetracted(agentId, inner.value.seq, handle))
          break
        if (!inner.value.transcriptOnly)
          noteLiveAgentEvent(inner.value.seq > 0n)
        handleAgentMessage(
          agentId,
          inner.value,
          {
            agentSessionStore,
            chatStore,
            view,
            metadata,
            selection,
            getActiveWorkspaceId: params.getActiveWorkspaceId,
            ...(params.isTileCoveredByDraft
              ? { isTileCoveredByDraft: params.isTileCoveredByDraft }
              : {}),
          },
          catchUpPhase,
          replayId,
          isReplay && !requested
            ? 'retain-transcript'
            : 'apply-current-state',
          extendsCoverage ? previousCoverage : undefined,
        )
        break
      }
      case 'messagesRetracted': {
        if (view.getAgentTab(agentId)?.workerId !== streamWorkerId)
          break
        chatStore.retractMessages(agentId, inner.value.seqs, handle)
        break
      }
      case 'statusChange':
        handleAgentStatusChange(
          agentId,
          inner.value,
          catchUpPhase,
          {
            agentSessionStore,
            chatStore,
            view,
            metadata,
            selection,
            getActiveWorkspaceId: params.getActiveWorkspaceId,
            ...(params.isTileCoveredByDraft
              ? { isTileCoveredByDraft: params.isTileCoveredByDraft }
              : {}),
            controlStore,
            repoGitStore,
          },
          settingsLoading,
          () => setWorkerOnline(view.getAgentTab(agentId)?.workerId || streamWorkerId || '', true),
          streamWorkerId,
          replayId,
        )
        break
      case 'controlRequest':
      case 'controlResponseChanged':
        if (inner.case === 'controlRequest')
          noteLiveAgentEvent(true)
        handleControlRequest(
          agentId,
          inner.value,
          catchUpPhase,
          {
            agentSessionStore,
            chatStore,
            view,
            metadata,
            selection,
            getActiveWorkspaceId: params.getActiveWorkspaceId,
            ...(params.isTileCoveredByDraft
              ? { isTileCoveredByDraft: params.isTileCoveredByDraft }
              : {}),
            controlStore,
          },
        )
        break
      case 'controlCancel':
        controlStore.cancelRequest(agentId, inner.value)
        break
      case 'turnEnd':
        // Refresh git status and the directory tree after each turn ends.
        // The working tree can change even when a subagent still runs.
        // handleAgentSettled plays the alert after a published transition out of WORKING.
        // An alert here would report completion while that subagent still runs.
        params.onTurnEndRefresh?.(agentId)
        break
      case 'inputQueueChanged': {
        agentInputQueueStore.apply(agentId, inner.value.snapshot)
        break
      }
      case 'todosChanged': {
        const tc = inner.value
        chatStore.todos.replace(agentId, tc.todos)
        break
      }
      case 'goalChanged': {
        // The root agent owns its goal card and section visibility.
        // GoalChanged requires FULL interest. A child FULL replay can project its root's goal snapshot.
        const gc = inner.value
        if (requested?.liveClaims.has('goal'))
          break
        const outcome = chatStore.goal.replace(agentId, gc.goal, gc.supportedActions, gc.goalUpdatedAt)
        if (catchUpPhase === 'live' && outcome !== 'stale') {
          claimRootTopic(streamWorkerId, agentId, 'goal')
          if (outcome === 'progress-cleared')
            agentSessionStore.claimGoalProgressClear(agentId, { phase: 'live' })
        }
        break
      }
      case 'backgroundTasksChanged': {
        // The root agent owns the registry and receives it through its existing WatchAgentEntry.
        // NOTIFY delivery keeps the sidebar and badge current when the root tab is hidden.
        const bc = inner.value
        if (requested?.liveClaims.has('tasks'))
          break
        chatStore.backgroundTasks.replace(agentId, bc.tasks)
        if (catchUpPhase === 'live')
          claimRootTopic(streamWorkerId, agentId, 'tasks')
        break
      }
      case 'activityChanged': {
        if (!isPublishedActivityState(inner.value.state))
          break
        const active = resumeTails.get(agentId)
        if (catchUpPhase === 'live' && active?.workerId === streamWorkerId
          && view.getAgentTab(agentId)?.workerId === streamWorkerId
          && agentSessionStore.acceptsReplay(agentId, active.replayId)) {
          active.liveClaims.add('activity')
        }
        // Apply the worker's authoritative activity transition, including through NOTIFY delivery.
        // A hidden tab can then receive its alert and badge when the agent settles.
        // A live transition still alerts while replay occurs.
        // catchUpStart supplies the replay baseline separately and produces no alert.
        // The worker sends no activityChanged event during replay.
        handleActivityChanged(agentId, inner.value, {
          metadata,
          selection,
          view,
          getActiveWorkspaceId: params.getActiveWorkspaceId,
          ...(params.isTileCoveredByDraft
            ? { isTileCoveredByDraft: params.isTileCoveredByDraft }
            : {}),
          agentActivityStore,
          canNotifyOnCompletion: params.canNotifyOnCompletion,
          ...(params.onAgentSettled !== undefined
            ? { onAgentSettled: params.onAgentSettled }
            : {}),
        })
        break
      }
      case 'catchUpStart': {
        const needsAnchor = batch(() => {
          if (requested) {
            replayPaging.set(agentId, {
              pageLimit: inner.value.replayPageLimit,
              skipped: inner.value.messageReplaySkipped,
            })
          }
          return chatStore.reconcileAuthoritativeTail(agentId, inner.value.latestSeq, resumeTail, false, handle)
        })
        if (!needsAnchor && requested && requested.cursorSeq > 0n && chatStore.isInitialLoadComplete(agentId)) {
          const signal = agentReplaySignal(streamWorkerId, agentId)
          if (signal && !signal.aborted)
            void refreshRetainedRevisions(streamWorkerId, agentId, signal, handle).catch(warnChatHistoryLoadFailed)
        }
        // Restore an unclaimed valid activity level without an alert.
        // A valid live publication retains its activity claim until replay ends.
        // Tail reconciliation still applies when that claim refuses the older baseline.
        // See AgentActivityStore.seedPublished.
        if (!requested?.liveClaims.has('activity') && isPublishedActivityState(inner.value.activityState))
          agentActivityStore.seedPublished(agentId, inner.value.activityState)
        break
      }
      case 'catchUpComplete': {
        requested?.liveClaims.clear()
        agentSessionStore.retireReplay(agentId, replayId)
        batch(() => {
          chatStore.reconcileAuthoritativeTail(
            agentId,
            inner.value.latestSeq,
            inner.value.startTailSeq === undefined
              ? resumeTail
              : inner.value.startTailSeq,
            true,
            handle,
          )
          chatStore.setCatchingUp(agentId, false)
        })
        void chatStore.loadLandmarks(streamWorkerId, agentId, agentReplaySignal(streamWorkerId, agentId))
        break
      }
    }
  }

  /**
   * The one client transition for a shell that exited.
   *
   * A shell exit reaches this client in two shapes:
   * - A live `closed` event.
   * - A replayed EXITED status, for a shell that exited before the watch began.
   *
   * Both take this path, so every later exit step applies to both shapes.
   *
   * A quake terminal retracts its panel and releases its instance. The worker
   * writes no exit notice into a quake terminal, so a panel that stayed open
   * would show a dead shell that drops every key.
   *
   * A terminal tab is marked EXITED. The tab stays and offers a restart.
   *
   * The queued frames stay with the terminal. A terminal tab shows them when its
   * instance mounts, and the frame queued just before a replayed EXITED is the
   * last screen, because the worker replays the screen of a terminal before its
   * status. The sweep of `viewTerminalIds` releases them when the terminal
   * leaves the view.
   */
  /**
   * Find a quake terminal by ID and apply the same visibility rule as its watch entry.
   * The bell and notification handlers receive only that ID.
   * A separate rule could make watch mode and desktop notifications disagree about the visible shell.
   */
  const isQuakeTerminalOnScreen = (terminalId: string): boolean => {
    const entry = params.quakeStore.entryForTerminal(terminalId)
    return entry !== undefined && isQuakeEntryOnScreen(entry)
  }

  const terminalBadgeDeps = {
    metadata,
    selection,
    getActiveWorkspaceId: params.getActiveWorkspaceId,
    ...(params.isTileCoveredByDraft
      ? { isTileCoveredByDraft: params.isTileCoveredByDraft }
      : {}),
    view,
    isDetachedOnScreen: isQuakeTerminalOnScreen,
    detachedOwnerOf: params.quakeStore.badgeTabFor,
    revealTabById: (tabId: string) => {
      const tab = view.all().find(candidate => candidate.id === tabId)
      if (tab)
        params.revealTab(tab)
    },
  }

  const applyShellExit = (terminalId: string, opts?: { live?: boolean, exitCode?: number | undefined }) => {
    if (params.quakeStore.isQuakeTerminal(terminalId))
      params.quakeStore.handleShellExit(terminalId)
    else
      markTerminalExited(metadata, terminalId, opts, terminalBadgeDeps)
  }

  const handleTerminalEvent = (termEvent: TerminalEvent, streamWorkerId: string) => {
    const terminalId = termEvent.terminalId

    switch (termEvent.event.case) {
      case 'data': {
        const { data, isSnapshot, endOffset } = termEvent.event.value
        // Discard a frame of a terminal that left the view, because no instance can mount to read it.
        if (!view.getTerminalTab(terminalId))
          break
        const instance = getTerminalInstance(terminalId)
        if (!instance) {
          // Skip empty non-snapshot frames (such as caught-up replay-complete barriers);
          // they carry no terminal bytes for a late-mounting xterm instance and must not
          // consume pending-frame slots or trigger eviction.
          if (!isSnapshot && data.length === 0)
            break
          // Advance lastOffset only after a live instance receives the bytes.
          // An earlier advance would skip catch-up and leave a late instance blank.
          // Request a full snapshot if the frame limit removes bytes that incremental catch-up cannot restore.
          const evicted = enqueuePendingTerminalData(pendingTerminalData, terminalId, { data, isSnapshot, endOffset })
          if (evicted)
            metadata.patch(terminalId, { needsResync: true })
          break
        }
        const tab = view.getTerminalTab(terminalId)
        const checkContent = tab && !tab.contentReady
        const onParsed = () => {
          if (checkContent && bufferHasVisibleContent(instance.terminal))
            metadata.patch(terminalId, { contentReady: true })
        }
        const newOffset = applyTerminalData(instance, isSnapshot
          ? {
              kind: 'snapshot',
              data,
              endOffset: Number(endOffset),
              onParsed,
            }
          : {
              kind: 'delta',
              data,
              endOffset: Number(endOffset),
              currentOffset: metadata.get(terminalId)?.lastOffset ?? 0,
              onParsed,
            })
        // An applied snapshot restores the buffer from the worker's ring.
        // Clear the flag that requests another full snapshot.
        metadata.patch(terminalId, {
          lastOffset: newOffset,
          ...(isSnapshot
            ? { needsResync: false }
            : {}),
        })
        break
      }
      case 'closed':
        // A quake terminal closes, and its next open starts a fresh shell. A
        // terminal tab reads EXITED and offers a restart.
        applyShellExit(terminalId, { live: true, exitCode: termEvent.event.value.exitCode })
        break
      case 'statusChange':
        applyTerminalStatusChange(
          metadata,
          repoGitStore,
          view.getTerminalTab(terminalId),
          terminalId,
          termEvent.event.value,
          id => applyShellExit(id, { live: false }),
          streamWorkerId,
          terminalBadgeDeps,
        )
        break
      case 'bell':
        handleTerminalBell(terminalId, terminalBadgeDeps)
        break
      case 'notification':
        handleTerminalNotification(terminalId, termEvent.event.value, terminalBadgeDeps)
        break
      case 'titleChanged':
        handleTerminalTitleChanged(terminalId, termEvent.event.value, metadata)
        break
      case 'progress':
        handleTerminalProgress(terminalId, termEvent.event.value, metadata)
        break
    }
  }

  const streams = useWatchEventsStreams({
    view,
    plans: watchPlans,
    readAgentReplay: (agentId) => {
      const loadedTail = chatStore.getLastSeq(agentId)
      // At the loaded tail, replay starts at the first missing row. The observed
      // sequence can lead the window if the append guard refused an arrival.
      const cursor = loadedTail > 0n && !chatStore.hasNewerMessages(agentId)
        ? loadedTail
        : chatStore.getResumeAfterSeq(agentId)
      const entry = agentWatchEntry(agentId, cursor, loadedTail, WatchMode.FULL)
      if (cursor > 0n)
        entry.replayPageLimit = chatStore.replayPageLimit(agentId)
      return entry
    },
    onEvent: (workerId, resp, handle) => {
      switch (resp.event.case) {
        case 'agentEvent':
          handleAgentEvent(resp.event.value, workerId, handle)
          break
        case 'terminalEvent':
          handleTerminalEvent(resp.event.value, workerId)
          break
      }
    },
    onHandleRetired: chatStore.retireWatchHandle,
    onAgentInterestApplied: chatStore.retainWatchRetractions,
    onWorkerOnline: setWorkerOnline,
    onReplayRequested: (workerId, replayId, entries, identities) => {
      batch(() => {
        for (const entry of entries) {
          replayPaging.clear(entry.agentId)
          agentSessionStore.beginReplay(entry.agentId, replayId)
          resumeTails.set(entry.agentId, {
            workerId,
            rootAgentId: identities.get(entry.agentId) || undefined,
            replayId,
            cursorSeq: entry.cursorSeq,
            observedThrough: chatStore.getResumeAfterSeq(entry.agentId),
            replayCoveredThrough: entry.replay === WatchReplayMode.AFTER_CURSOR || entry.replay === WatchReplayMode.AFTER_CURSOR_OR_NONE
              ? entry.cursorSeq
              : undefined,
            liveClaims: new Set<ReplayTopic>(),
          })
          chatStore.setCatchingUp(entry.agentId, true)
        }
      })
    },
    onReplayRetired: (workerId, replayId, agentIds, reason) => {
      batch(() => {
        for (const agentId of agentIds) {
          const requested = resumeTails.get(agentId)
          if (requested && requested.workerId !== workerId)
            continue
          if (reason === 'removed')
            agentSessionStore.removeReplay(agentId, replayId)
          else
            agentSessionStore.retireReplay(agentId, replayId)
          if (resumeTails.get(agentId)?.replayId === replayId) {
            resumeTails.delete(agentId)
            replayPaging.remove(agentId)
            chatStore.setCatchingUp(agentId, false)
          }
        }
      })
    },
    onPromoted: (workerId, agentIds) => {
      for (const agentId of agentIds) {
        const signal = agentReplaySignal(workerId, agentId)
        if (!signal || signal.aborted)
          continue
        chatStore.notifyFullWatchPromotion(agentId, signal)
        // A buffered FULL acknowledgment can arrive before the Worker is marked online.
        if (chatStore.hasPendingLatestAnchor(agentId))
          reanchorHistory(workerId, agentId)
        else if (!chatStore.isInitialLoadComplete(agentId))
          void chatStore.loadInitialMessages(workerId, agentId).catch(warnChatHistoryLoadFailed)
      }
    },
  })
  abortSignalFor = streams.abortSignalFor
  agentReplaySignal = streams.agentReplaySignal

  // Clear the live indicators of each offline worker's agents.
  // A terminal needs no write: its surfaces derive DISCONNECTED from the same store (terminalDisplayStatus).
  // Retain the git store's last known working-tree state, as RepoGitStore.refresh does after a failed read.
  // Tab.gitToplevel also survives the outage. branchKeys.repoKeyAndLabel still groups tabs by that field.
  // Removing the git entry here would leave those groups without their branch labels.
  //
  // A background agent tab does not automatically restore a removed git entry:
  // - useTabHydrators retains its hydrated state for the page lifetime.
  // - A turn end supplies a new git status only for the agent whose turn ended.
  // - Replay supplies git status only when the client promotes the agent to FULL.
  // The user would otherwise need to select each tab or request a Files refresh after every outage.
  //
  // Permanent removal has a separate caller. useWorkerSection retains git entries after worker deregistration also.
  // RepoGitState.nonRepoProbeIgnored permits later non-repository answers if the repository disappears during the outage.
  createEffect(() => {
    const offline = params.workerOnline.offlineIds()
    if (offline.size === 0)
      return
    untrack(() => {
      const agents = collectOfflineAgents(params.view.all(), offline)
      batch(() => {
        for (const tab of agents) {
          // This direct status patch does not call handleAgentInactive.
          // Clear the live indicators here before that patch.
          clearOfflineAgentState(tab.id, { chatStore, agentSessionStore, agentActivityStore })
          const patch: Partial<AgentTab> = {}
          if (tab.agentStatus === AgentStatus.ACTIVE)
            patch.agentStatus = AgentStatus.INACTIVE
          if (tab.startupPrompt != null)
            patch.startupPrompt = null
          if (Object.keys(patch).length > 0)
            metadata.patch(tab.id, patch)
        }
      })
    })
  })

  // Load history when a newly selected agent tab did not load it through onPromoted.
  createEffect(() => {
    const activeKey = selection.activeKeyForWorkspace(params.getActiveWorkspaceId() ?? '')
    if (!activeKey)
      return
    const parsed = parseTabKey(activeKey)
    if (!parsed || parsed.type !== TabType.AGENT)
      return
    const tabId = parsed.id
    if (chatStore.isInitialLoadComplete(tabId))
      return
    const agent = view.getAgentTab(tabId)
    if (!agent || !agent.workerId)
      return
    chatStore.loadInitialMessages(agent.workerId, tabId).catch(warnChatHistoryLoadFailed)
    void chatStore.loadLandmarks(agent.workerId, tabId, abortSignalFor(agent.workerId))
  })

  createEffect(() => reconcileLaggingTails({
    agentTabs: () => params.view.all()
      .filter(t => t.type === TabType.AGENT)
      .map(t => ({ id: t.id, workerId: t.workerId ?? '' })),
    hasNewerMessages: id => chatStore.hasNewerMessages(id),
    hasPendingLatestAnchor: chatStore.hasPendingLatestAnchor,
    caughtUpToLiveTail: id => chatStore.caughtUpToLiveTail(id),
    isTailFillDeferred: id => chatStore.isTailFillDeferred(id),
    getLastSeq: id => chatStore.getLastSeq(id),
    getLiveTailSeq: id => chatStore.liveTail.get(id),
    getReplayPaging: replayPaging.get,
    clearReplayPaging: replayPaging.clear,
    isFetchingNewer: id => chatStore.isFetchingNewer(id),
    isFetchingOlder: id => chatStore.isFetchingOlder(id) || chatStore.viewportJumpPending(id),
    isReplaying: id => chatStore.state.catchingUp[id] === true,
    keepsReadingPosition: chatStore.keepsReadingPosition,
    keepHistoryWindow: chatStore.keepHistoryWindow,
    catchUpToTail: (workerId, agentId, afterSeq) => {
      void chatStore.catchUpToTail(workerId, agentId, afterSeq, recoverySignal(workerId, agentId), replayPaging.get(agentId)).catch(warnChatHistoryLoadFailed)
    },
    resumeDeferredTailFill: (workerId, agentId) => {
      void chatStore.resumeDeferredTailFill(workerId, agentId, recoverySignal(workerId, agentId), {
        mayContinue: () => mayReplaceHistory(agentId),
        pageLimit: replayPaging.get(agentId)?.pageLimit,
      }).catch(warnChatHistoryLoadFailed)
    },
    jumpToLatest: (workerId, agentId) => {
      // The view can react to a disconnect before the watch retires its receipt.
      if (untrack(() => params.workerOnline.isOnline(workerId)))
        reanchorHistory(workerId, agentId)
    },
  }))

  return { reconnectNow: streams.reconnectNow, isWaiting: streams.isWaiting }
}
