import type { CatchUpPhase } from './agentEvents'
import type { WatchEventsHandle } from '~/api/workerRpc'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentEvent, TerminalEvent, WatchRejectionReason } from '~/generated/proto/leapmux/v1/watch_pb'
import type { createLoadingSignal } from '~/hooks/createLoadingSignal'
import type { TerminalDataPayload } from '~/lib/terminal'
import type { TerminalSize } from '~/lib/terminalResizer'
import type { AgentActivityStore } from '~/stores/agentActivity.store'
import type { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import type { createAgentSessionStore } from '~/stores/agentSession.store'
import type { createChatStore } from '~/stores/chat.store'
import type { HistoryProjection } from '~/stores/chatHistoryPaginator'
import type { createControlStore } from '~/stores/control.store'
import type { QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import type { WorkerOnlineStore } from '~/stores/workerOnline.store'
import { create, mergeFromBinary } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerAgentInput } from '~/api/workerRpc'
import { parsePersistedControlResponse } from '~/components/chat/persistedControlResponse'
import { showWarnToastUnlessDisconnected } from '~/components/common/Toast'
import { addTerminalInstanceReadyListener, getTerminalInstance } from '~/components/terminal/TerminalView'
import { MAX_CONFIGURABLE_MESSAGE_SIZE } from '~/generated/contracts/wire'
import { AgentBackgroundTaskSnapshotSchema, AgentTodoSnapshotSchema, LandmarkKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { ReplayFailure_Part, ReplayFailureReason, WatchReplayMode } from '~/generated/proto/leapmux/v1/watch_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { mapWith, mapWithout } from '~/lib/immutableCollections'
import { createLogger } from '~/lib/logger'
import { parseMessageContent } from '~/lib/messageParser'
import { sameKeys } from '~/lib/sameKeys'
import { applyTerminalData, bufferHasVisibleContent } from '~/lib/terminal'
import { exceedsCatchUpGapLimit } from '~/stores/chatLiveTail'
import { createPerAgentStore } from '~/stores/chatPerAgentStore'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import {
  clearPerTurnLiveState,
  handleAgentMessage,
  handleAgentOptionGroupsChanged,
} from './agentEvents'
import {
  applyTerminalStatusChange,
  createTerminalWatchInterest,
} from './terminalEvents'
import { useWatchEventsStreams } from './useWatchEventsStreams'
import { agentWatchEntry, buildWatchPlans, isTabOnScreen } from './watchPlan'

const log = createLogger('useWorkspaceConnection')

function warnChatHistoryLoadFailed(err: unknown): void {
  showWarnToastUnlessDisconnected('Failed to load chat history', err)
}

/** Retain a terminal frame until its xterm instance mounts. */
export interface PendingTerminalDataFrame {
  data: Uint8Array
  isSnapshot: boolean
  endOffset: bigint
  /** Whether the frame is a catch-up frame, which replays earlier output. */
  replayComplete: boolean
  /** The size that the PTY had when the Worker read the output. A catch-up frame has none, and gives zeros. */
  ptySize: TerminalSize
}

/** Describe a received frame to `applyTerminalData`. */
function terminalDataPayload(
  frame: PendingTerminalDataFrame,
  currentOffset: number,
  onParsed: () => void,
): TerminalDataPayload {
  const { data } = frame
  const endOffset = Number(frame.endOffset)
  return frame.isSnapshot
    ? {
        kind: 'snapshot',
        data,
        endOffset,
        onParsed,
      }
    : {
        kind: 'delta',
        data,
        endOffset,
        currentOffset,
        replayed: frame.replayComplete,
        ptySize: frame.ptySize,
        onParsed,
      }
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
 * See TerminalMeta.resyncId.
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
  // The private stream can disconnect while a content replay still owns its page.
  stores.agentSessionStore.clearLiveIndicators(agentId)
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

export interface CatalogFallbackReceipt {
  workerId: string
  replayId: bigint
}

export interface WorkspaceConnectionParams {
  setCatalogFallback?: (agentId: string, receipt: CatalogFallbackReceipt | undefined) => void
  chatStore: ReturnType<typeof createChatStore>
  agentInputQueueStore: ReturnType<typeof createAgentInputQueueStore>
  view: TabView
  metadata: TabMetadataStore
  visibleKeyForTile: (tileId: string) => string | null
  terminalWatch?: ReturnType<typeof createTerminalWatchInterest>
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
   * The workers whose Option 1b stream is offline. Written by
   * `useWorkerPrivateStreams`; this hook reacts to `offlineIds()` to clear
   * live indicators and guards `jumpToLatest` on `isOnline()`.
   */
  workerOnline: WorkerOnlineStore
}

interface ProjectionRead {
  workerId: string
  replayId: bigint
  superseded: Set<string>
}

type ListEvent = Extract<AgentEvent['event'], { case: 'todosChanged' | 'backgroundTasksChanged' }>
type ListPart = Extract<AgentEvent['event'], { case: 'todosPart' | 'backgroundTasksPart' }>

interface RequestedReplay extends ProjectionRead {
  partialLists?: Map<string, { event: ListEvent, bytes: number }>
  lifetime: AbortSignal
  initial: boolean
  accepted: boolean
  rejection?: WatchRejectionReason
  pageReceived: boolean
  pageLanded: boolean
  catalogReceived: boolean
  queueReceived: boolean
  finished: boolean
  rootAgentId: string | undefined
  cursorSeq: bigint
  observedThrough: bigint
}

export function useWorkspaceConnection(params: WorkspaceConnectionParams) {
  const { chatStore, agentInputQueueStore, view, metadata, visibleKeyForTile, controlStore, agentSessionStore, agentActivityStore, settingsLoading, repoGitStore } = params
  // Retain each transmitted FULL receipt and its independent live topic claims.
  const resumeTails = new Map<string, RequestedReplay>()
  const pendingReanchors = new Map<string, {
    signal: AbortSignal | undefined
    controller: AbortController
    projection: ProjectionRead
    result: Promise<boolean>
  }>()
  const replayPaging = createPerAgentStore<ReplayPaging | undefined>(undefined)
  let abortSignalFor: (workerId: string) => AbortSignal | undefined = () => undefined
  let agentReplaySignal: (workerId: string, agentId: string) => AbortSignal | undefined = () => undefined

  const recoverySignal = (workerId: string, agentId: string) =>
    agentReplaySignal(workerId, agentId) ?? abortSignalFor(workerId)

  const mayReplaceHistory = (agentId: string): boolean =>
    !chatStore.viewportJumpPending(agentId) && (chatStore.getLastSeq(agentId) === 0n || !chatStore.keepsReadingPosition(agentId))

  const isAgentVisible = (agentId: string) => isTabOnScreen(view.getAgentTab(agentId), params.getActiveWorkspaceId(), visibleKeyForTile)

  function reanchorHistory(workerId: string, agentId: string): void {
    if (!isAgentVisible(agentId))
      return
    const signal = recoverySignal(workerId, agentId)
    const deletion = chatStore.hasPendingLatestAnchor(agentId)
    if (deletion && !agentReplaySignal(workerId, agentId))
      return
    const pending = pendingReanchors.get(agentId)
    if (pending && pending.signal === signal)
      return
    const receipt = resumeTails.get(agentId)
    const currentReceipt = receipt?.workerId === workerId ? receipt : undefined
    const projection: ProjectionRead = {
      workerId,
      replayId: currentReceipt?.replayId ?? 0n,
      superseded: currentReceipt && !currentReceipt.finished
        ? new Set(currentReceipt.superseded)
        : new Set(),
    }
    const controller = new AbortController()
    const readSignal = signal ? AbortSignal.any([signal, controller.signal]) : controller.signal
    pending?.controller.abort()
    const mayReplace = () => view.getAgentTab(agentId)?.workerId === workerId && mayReplaceHistory(agentId)
    const pageLimit = replayPaging.get(agentId)?.pageLimit
    function request() {
      return chatStore.jumpToLatestMessages(workerId, agentId, readSignal, {
        mayReplace,
        pageLimit,
        allowProjection: kind => claimProjection(workerId, agentId, kind, projection),
        reportForwardFillError: warnChatHistoryLoadFailed,
      })
    }
    const result = request().catch((error: unknown) => {
      // One retry can recover a transient failure without repeatedly retrying an empty window.
      if (!deletion || !isAgentVisible(agentId) || readSignal.aborted || signal !== agentReplaySignal(workerId, agentId)
        || view.getAgentTab(agentId)?.workerId !== workerId || !chatStore.hasPendingLatestAnchor(agentId)) {
        throw error
      }
      return request()
    })
    const owner = { signal, controller, projection, result }
    pendingReanchors.set(agentId, owner)
    void result.catch(warnChatHistoryLoadFailed).finally(() => {
      if (pendingReanchors.get(agentId) === owner)
        pendingReanchors.delete(agentId)
    })
  }

  // Retain TerminalData until the xterm instance mounts.
  // A snapshot removes earlier deltas that it replaces.
  let nextResyncId = 0n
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
      lastOffset = applyTerminalData(instance, terminalDataPayload(frame, lastOffset, onParsed))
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

  /**
   * Require an open quake panel whose directory belongs to the focused tab.
   * Use the same accessor that QuakeTerminalPanel uses to select its visible entry.
   * Define this function before the watch-plan memo.
   * createMemo runs immediately, so a later const definition would throw before initialization.
   */
  const isQuakeEntryOnScreen = (entry: { keyId: string, open: boolean }): boolean =>
    entry.open && params.getActiveQuakeKeyId() === entry.keyId

  const watchPlans = createMemo(() =>
    buildWatchPlans(
      params.view.all(),
      params.getActiveWorkspaceId(),
      visibleKeyForTile,
      {
        agentReplayIdentity: agentId => replayRootFor(agentId, view.getAgentTab(agentId)?.workerId ?? '') ?? '',
        terminalResyncId: terminalId => metadata.get(terminalId)?.resyncId ?? 0n,
        // Subscribe only to the open quake panel that belongs to the focused tab.
        // Closed quake panels receive status and exit updates over Option 1b.
        detachedTerminals: params.quakeStore.liveEntries()
          .filter(isQuakeEntryOnScreen)
          .map(entry => ({
            terminalId: entry.terminalId,
            workerId: entry.workerId,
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

  function ownsRootList(origin: string, owner: string, receipt: RequestedReplay) {
    return !!owner && owner === receipt.rootAgentId && replayRootFor(origin, receipt.workerId) === owner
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
    // The replay of a subagent also carries the state of its root that the sidebar of the subagent tab shows.
    if (agentEvent.agentId !== origin) {
      const kind = agentEvent.event.case
      if (!ownsRootList(origin, agentEvent.agentId, requested)
        || (kind !== 'backgroundTasksChanged' && kind !== 'todosChanged' && kind !== 'todosPart' && kind !== 'backgroundTasksPart')) {
        return undefined
      }
    }
    return requested
  }

  interface StagedList {
    owner: string
    event: ListEvent
    candidates: Map<string, bigint>
  }
  interface PendingLandmarkSeed {
    workerId: string
    signal: AbortSignal
    controller?: AbortController
    receipt?: RequestedReplay
    requireInitialLoad: boolean
    requireOnline?: boolean
  }
  const staged = new Map<WatchEventsHandle, Map<string, StagedList>>()
  const recoveries = new Map<string, { controller: AbortController, receipt: RequestedReplay, reading: boolean }>()
  const [pendingLandmarkSeeds, setPendingLandmarkSeeds] = createSignal<ReadonlyMap<string, PendingLandmarkSeed>>(new Map())
  const standaloneLandmarkControllers = new Set<AbortController>()
  let disposed = false

  function canSeedLandmarks(agentId: string, entry: PendingLandmarkSeed): boolean {
    if (disposed || entry.signal.aborted || !isAgentVisible(agentId)
      || view.getAgentTab(agentId)?.workerId !== entry.workerId) {
      return false
    }
    if (entry.receipt) {
      if (entry.receipt.rejection !== undefined || resumeTails.get(agentId) !== entry.receipt)
        return false
    }
    else if (entry.requireOnline && !params.workerOnline.isOnline(entry.workerId)) {
      return false
    }
    return true
  }

  function clearPendingLandmarkSeed(agentId: string, abortOwned = true) {
    const existing = untrack(pendingLandmarkSeeds).get(agentId)
    if (!existing)
      return
    if (abortOwned && existing.controller) {
      existing.controller.abort()
      standaloneLandmarkControllers.delete(existing.controller)
    }
    setPendingLandmarkSeeds(prev => mapWithout(prev, agentId))
  }

  function startLandmarkSeed(agentId: string, entry: PendingLandmarkSeed) {
    const controller = entry.controller
    const pending = chatStore.loadLandmarks(entry.workerId, agentId, entry.signal)
    if (controller) {
      void Promise.resolve(pending).finally(() => {
        standaloneLandmarkControllers.delete(controller)
      })
    }
  }

  function scheduleLandmarkSeed(agentId: string, entry: PendingLandmarkSeed) {
    if (!canSeedLandmarks(agentId, entry))
      return
    if (!entry.requireInitialLoad || chatStore.isInitialLoadComplete(agentId)) {
      clearPendingLandmarkSeed(agentId)
      if (entry.controller)
        standaloneLandmarkControllers.add(entry.controller)
      startLandmarkSeed(agentId, entry)
      return
    }
    if (chatStore.isFetchingOlder(agentId) || chatStore.viewportJumpPending(agentId)) {
      const existing = untrack(pendingLandmarkSeeds).get(agentId)
      if (existing && !entry.controller && existing.receipt !== undefined && existing.receipt === entry.receipt)
        return
      if (existing?.controller) {
        existing.controller.abort()
        standaloneLandmarkControllers.delete(existing.controller)
      }
      if (entry.controller)
        standaloneLandmarkControllers.add(entry.controller)
      setPendingLandmarkSeeds(prev => mapWith(prev, agentId, entry))
    }
  }

  function scheduleStandaloneOrReceiptLandmarkSeed(agentId: string, receipt: RequestedReplay, standalone = false) {
    if (standalone) {
      const controller = new AbortController()
      scheduleLandmarkSeed(agentId, {
        workerId: receipt.workerId,
        signal: controller.signal,
        controller,
        requireInitialLoad: true,
        requireOnline: true,
      })
      return
    }
    scheduleLandmarkSeed(agentId, {
      workerId: receipt.workerId,
      signal: receipt.lifetime,
      receipt,
      requireInitialLoad: true,
    })
  }

  function discardRecovery(agentId: string) {
    clearPendingLandmarkSeed(agentId)
    const recovery = recoveries.get(agentId)
    if (recovery) {
      recovery.controller.abort()
      agentSessionStore.finishInitialHistory(agentId, recovery.receipt.replayId)
      recoveries.delete(agentId)
    }
  }

  function resetReads() {
    staged.clear()
    for (const controller of standaloneLandmarkControllers)
      controller.abort()
    standaloneLandmarkControllers.clear()
    setPendingLandmarkSeeds(new Map())
    for (const [id, receipt] of resumeTails) {
      chatStore.cancelInitialReplay(id, receipt.lifetime)
      agentSessionStore.finishInitialHistory(id, receipt.replayId)
      params.setCatalogFallback?.(id, undefined)
    }
    resumeTails.clear()
    for (const id of recoveries.keys())
      discardRecovery(id)
    for (const { controller } of pendingReanchors.values())
      controller.abort()
    pendingReanchors.clear()
  }
  onCleanup(onStorageAccountChange(resetReads))
  onCleanup(() => {
    disposed = true
    resetReads()
  })

  function projectionKey(owner: string, kind: HistoryProjection) {
    return `${kind}:${owner}`
  }

  // A live replacement wins over every overlapping snapshot. A newer
  // snapshot supersedes only older receipts for this owner and projection.
  function claimProjection(worker: string, owner: string, kind: HistoryProjection, source?: ProjectionRead) {
    const key = projectionKey(owner, kind)
    if (source?.superseded.has(key))
      return false
    const mark = (id: string, read: ProjectionRead, root?: string) => {
      if (read.workerId === worker && (owner === id || owner === root)
        && (!source || source.replayId > read.replayId)) {
        read.superseded.add(key)
      }
    }
    for (const [id, receipt] of resumeTails)
      mark(id, receipt, receipt.rootAgentId)
    for (const [id, { receipt, reading }] of recoveries) {
      if (reading)
        mark(id, receipt, receipt.rootAgentId)
    }
    for (const [id, { projection }] of pendingReanchors)
      mark(id, projection)
    return true
  }

  function applyList(worker: string, handle: WatchEventsHandle, owner: string, event: ListEvent, source?: RequestedReplay) {
    const placed = view.getAgentTab(owner)
    if (placed && placed.workerId !== worker)
      return
    const kind = event.case === 'todosChanged' ? 'todos' : 'tasks'
    const key = projectionKey(owner, kind)
    if (!source && !placed) {
      const candidates = new Map<string, bigint>()
      let confirmed = false
      for (const [child, receipt] of resumeTails) {
        if (receipt.workerId !== worker || receipt.rejection !== undefined || receipt.rootAgentId !== owner || replayRootFor(child, worker) !== owner)
          continue
        if (receipt.accepted) {
          confirmed = true
          break
        }
        candidates.set(child, receipt.replayId)
      }
      if (!confirmed) {
        if (candidates.size) {
          const pending = staged.get(handle) ?? new Map<string, StagedList>()
          pending.set(key, { owner, event, candidates })
          staged.set(handle, pending)
        }
        return
      }
    }
    if (!claimProjection(worker, owner, kind, source))
      return
    if (!source)
      staged.get(handle)?.delete(key)
    if (event.case === 'todosChanged')
      chatStore.todos.replace(owner, event.value.todos)
    else
      chatStore.backgroundTasks.replace(owner, event.value.tasks)
  }

  // Count complete encoded rows before decoding. The repeated watch
  // envelope costs channel bytes but takes no space in the assembled list.
  function receiveListPart(worker: string, handle: WatchEventsHandle, frame: AgentEvent, part: ListPart, receipt: RequestedReplay) {
    const owner = frame.agentId
    const key = projectionKey(owner, part.case === 'todosPart' ? 'todos' : 'tasks')
    if (receipt.superseded.has(key))
      return
    const pending = receipt.partialLists?.get(key)
    const bytes = (pending?.bytes ?? 0) + part.value.byteLength
    if (bytes > MAX_CONFIGURABLE_MESSAGE_SIZE) {
      receipt.partialLists?.delete(key)
      receipt.superseded.add(key)
      log.warn('The recovered list exceeds the message limit.', { owner })
      return
    }
    let event: ListEvent
    try {
      if (part.case === 'todosPart') {
        const target = pending?.event.case === 'todosChanged' ? pending.event.value : create(AgentTodoSnapshotSchema)
        event = { case: 'todosChanged', value: mergeFromBinary(AgentTodoSnapshotSchema, target, part.value) }
      }
      else {
        const target = pending?.event.case === 'backgroundTasksChanged' ? pending.event.value : create(AgentBackgroundTaskSnapshotSchema)
        event = { case: 'backgroundTasksChanged', value: mergeFromBinary(AgentBackgroundTaskSnapshotSchema, target, part.value) }
      }
    }
    catch (error) {
      receipt.partialLists?.delete(key)
      receipt.superseded.add(key)
      log.warn('Could not decode a recovered list.', { owner, error })
      return
    }
    if (frame.replay?.listContinues) {
      receipt.partialLists ??= new Map()
      receipt.partialLists.set(key, { event, bytes })
      return
    }
    receipt.partialLists?.delete(key)
    applyList(worker, handle, owner, event, receipt)
  }

  function confirmInterests(handle: WatchEventsHandle, actual: ReadonlyMap<string, bigint>, worker: string) {
    chatStore.retainWatchRetractions(handle, actual)
    for (const [id, receipt] of resumeTails) {
      if (receipt.workerId === worker)
        receipt.accepted = actual.get(id) === receipt.replayId
    }
    const pending = staged.get(handle)
    staged.delete(handle)
    for (const { owner, event, candidates } of pending?.values() ?? []) {
      for (const [child, id] of candidates) {
        const receipt = resumeTails.get(child)
        if (receipt?.workerId === worker && receipt.accepted && receipt.replayId === id
          && receipt.rootAgentId === owner && replayRootFor(child, worker) === owner) {
          applyList(worker, handle, owner, event)
          break
        }
      }
    }
  }

  function retireControl(agentId: string, message: AgentChatMessage) {
    if (message.landmarkKind !== LandmarkKind.CONTROL_RESPONSE)
      return
    const response = parsePersistedControlResponse(parseMessageContent(message))
    if (response?.requestId)
      controlStore.retireDeliveredRequest(agentId, response.requestId, response.claimToken || undefined)
  }

  const messageStores = { agentSessionStore, chatStore, view, metadata, visibleKeyForTile, getActiveWorkspaceId: params.getActiveWorkspaceId }
  function pageEffects(id: string, receipt: RequestedReplay) {
    return {
      allowProjection: (kind: HistoryProjection) => claimProjection(receipt.workerId, id, kind, receipt),
      onRow: (message: AgentChatMessage) => {
        handleAgentMessage(id, message, messageStores, 'catchingUp', receipt.replayId, 'landed-page')
        retireControl(id, message)
      },
    }
  }

  function recoverInitial(id: string, receipt: RequestedReplay) {
    const { workerId } = receipt
    if (recoveries.has(id))
      return
    // A replay failure on an open content watch proves the Worker can reply
    // even if its independent private subscription is still reconnecting.
    if (disposed || receipt.rejection !== undefined || !isAgentVisible(id)
      || view.getAgentTab(id)?.workerId !== workerId || (receipt.lifetime.aborted && !params.workerOnline.isOnline(workerId))
      || chatStore.isInitialLoadComplete(id) || chatStore.viewportJumpPending(id)) {
      agentSessionStore.finishInitialHistory(id, receipt.replayId)
      if (chatStore.isInitialLoadComplete(id) || chatStore.viewportJumpPending(id))
        scheduleStandaloneOrReceiptLandmarkSeed(id, receipt, receipt.lifetime.aborted || resumeTails.get(id) !== receipt)
      return
    }
    const controller = new AbortController()
    const recovery = { controller, receipt, reading: true }
    recoveries.set(id, recovery)
    const { signal } = controller
    const loadPromise = chatStore.loadInitialMessages(workerId, id, signal, pageEffects(id, receipt))
    scheduleLandmarkSeed(id, { workerId, signal, requireInitialLoad: true })
    void loadPromise.catch(warnChatHistoryLoadFailed).finally(() => {
      recovery.reading = false
      agentSessionStore.finishInitialHistory(id, receipt.replayId)
    })
  }

  function recoverQueue(id: string, receipt: RequestedReplay) {
    const { lifetime: signal, workerId } = receipt
    void workerAgentInput.listAgentInputQueue(workerId, { agentId: id }, { retryUnavailable: false, signal }).then(({ snapshot }) => {
      if (!signal.aborted && resumeTails.get(id) === receipt && view.getAgentTab(id)?.workerId === workerId)
        agentInputQueueStore.apply(id, snapshot)
    }).catch(() => {
      // Keep the last queue until the next live revision.
    })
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
    // See AgentEvent.replay.
    const catchUpPhase: CatchUpPhase = isReplay ? 'catchingUp' : 'live'

    switch (inner.case) {
      case 'agentMessage': {
        if (!isReplay && view.getAgentTab(agentId)?.workerId !== streamWorkerId)
          break
        // The queried predecessor includes rows that failed delivery.
        // The last received row alone cannot prove a sequence was deleted.
        const previous = agentEvent.replay?.previousSeq
        const coversGap = requested && requested.cursorSeq > 0n && previous !== undefined
          && previous >= requested.cursorSeq && previous < inner.value.seq
        if (chatStore.isMessageRetracted(agentId, inner.value.seq, handle))
          break
        handleAgentMessage(
          agentId,
          inner.value,
          messageStores,
          catchUpPhase,
          replayId,
          isReplay && !requested
            ? 'retain-transcript'
            : 'apply-current-state',
          coversGap ? previous : undefined,
        )
        retireControl(agentId, inner.value)
        break
      }
      case 'initialPage': {
        if (!requested?.initial || requested.pageReceived || !isAgentVisible(agentId))
          break
        requested.pageReceived = chatStore.acceptInitialPage(agentId, requested.lifetime, inner.value)
        break
      }
      case 'messagesRetracted': {
        if (view.getAgentTab(agentId)?.workerId !== streamWorkerId)
          break
        chatStore.retractMessages(agentId, inner.value.seqs, handle)
        break
      }
      case 'optionGroupsChanged': {
        if (!isReplay && view.getAgentTab(agentId)?.workerId !== streamWorkerId)
          break
        const receipt = requested ?? resumeTails.get(agentId)
        if (receipt?.workerId === streamWorkerId) {
          receipt.catalogReceived = true
          params.setCatalogFallback?.(agentId, undefined)
        }
        handleAgentOptionGroupsChanged(agentId, inner.value, { view, metadata }, settingsLoading)
        break
      }
      case 'inputQueueChanged': {
        if (requested && inner.value.snapshot)
          requested.queueReceived = true
        agentInputQueueStore.apply(agentId, inner.value.snapshot)
        break
      }
      case 'todosChanged':
      case 'backgroundTasksChanged':
        applyList(streamWorkerId, handle, agentId, inner, requested)
        break
      case 'todosPart':
      case 'backgroundTasksPart':
        if (requested?.initial && agentEvent.replay?.recoveryReason === ReplayFailureReason.DELIVERY_REJECTED)
          receiveListPart(streamWorkerId, handle, agentEvent, inner, requested)
        break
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
        break
      }
      case 'initialReplayFailed':
      case 'catchUpComplete': {
        if (!requested || (inner.case === 'initialReplayFailed' && !requested.initial))
          break
        delete requested.partialLists
        requested.finished = true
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
          if (!requested.catalogReceived)
            params.setCatalogFallback?.(agentId, { workerId: streamWorkerId, replayId })
          if (requested.initial && !requested.pageReceived) {
            chatStore.cancelInitialReplay(agentId, requested.lifetime)
            recoverInitial(agentId, requested)
          }
          else {
            scheduleLandmarkSeed(agentId, {
              workerId: streamWorkerId,
              signal: requested.lifetime,
              receipt: requested,
              requireInitialLoad: requested.initial && !requested.pageLanded,
            })
          }
          if (inner.case === 'initialReplayFailed') {
            const failures = inner.value.failedParts
            if (!requested.queueReceived && failures.some(f => f.part === ReplayFailure_Part.INPUT_QUEUE && f.ownerId === agentId))
              recoverQueue(agentId, requested)
            for (const { ownerId, part, reason } of failures) {
              if (ownerId !== agentId && !ownsRootList(agentId, ownerId, requested))
                continue
              if (part === ReplayFailure_Part.BACKGROUND_TASKS && !requested.superseded.has(projectionKey(ownerId, 'tasks')))
                chatStore.backgroundTasks.markLoadFailed(ownerId)
              if (part === ReplayFailure_Part.TODOS || part === ReplayFailure_Part.BACKGROUND_TASKS || part === ReplayFailure_Part.SESSION_INFO)
                log.warn('The Worker could not recover an initial replay snapshot.', { ownerId, part, reason })
            }
          }
          chatStore.setCatchingUp(agentId, false)
        })
        break
      }
      case undefined:
        break
    }
  }

  const terminalWatch = params.terminalWatch ?? createTerminalWatchInterest(params)

  const handleTerminalEvent = (termEvent: TerminalEvent, streamWorkerId: string) => {
    const terminalId = termEvent.terminalId
    if (view.getTerminalTab(terminalId)?.workerId !== streamWorkerId)
      return
    const applyShellExit = () => terminalWatch.onFullExit(streamWorkerId, terminalId, termEvent.shellInstanceId)

    switch (termEvent.event.case) {
      case 'data': {
        const { data, isSnapshot, endOffset, replayComplete, cols, rows } = termEvent.event.value
        const frame = {
          data,
          isSnapshot,
          endOffset,
          replayComplete,
          ptySize: { cols, rows },
        }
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
          const evicted = enqueuePendingTerminalData(pendingTerminalData, terminalId, frame)
          if (isSnapshot)
            metadata.patch(terminalId, { resyncId: 0n })
          else if (evicted && !metadata.get(terminalId)?.resyncId)
            metadata.patch(terminalId, { resyncId: ++nextResyncId })
          break
        }
        const tab = view.getTerminalTab(terminalId)
        const checkContent = tab && !tab.contentReady
        const onParsed = () => {
          if (checkContent && bufferHasVisibleContent(instance.terminal))
            metadata.patch(terminalId, { contentReady: true })
        }
        const newOffset = applyTerminalData(
          instance,
          terminalDataPayload(frame, metadata.get(terminalId)?.lastOffset ?? 0, onParsed),
        )
        // An applied snapshot restores the buffer from the worker's ring.
        // Clear the flag that requests another full snapshot.
        metadata.patch(terminalId, {
          lastOffset: newOffset,
          ...(isSnapshot
            ? { resyncId: 0n }
            : {}),
        })
        break
      }
      case 'closed':
        // A quake terminal closes, and its next open starts a fresh shell. A
        // terminal tab reads EXITED and offers a restart.
        applyShellExit()
        break
      case 'statusChange':
        if (termEvent.event.value.status === TerminalStatus.STARTUP_FAILED)
          terminalWatch.resetTerminal(streamWorkerId, terminalId)
        applyTerminalStatusChange(
          metadata,
          repoGitStore,
          view.getTerminalTab(terminalId),
          terminalId,
          termEvent.event.value,
          applyShellExit,
          streamWorkerId,
        )
        break
      case 'screenGeometry':
      case undefined:
        break
    }
    if (termEvent.event.case === 'data' && termEvent.event.value.replayComplete)
      terminalWatch.onScreenReady(streamWorkerId, terminalId)
  }

  const streams = useWatchEventsStreams({
    view,
    plans: watchPlans,
    onBeforeUnload: resetReads,
    onTerminalInterestChanged: terminalWatch.onTerminalInterestChanged,
    // Read output cursors at transmission. Ordinary PTY output must not
    // rebuild the interest plan or leave a reconnect using its old offset.
    readTerminalOffset: id => BigInt(metadata.get(id)?.lastOffset ?? 0),
    readAgentReplay: (agentId) => {
      if (!chatStore.isInitialLoadComplete(agentId) && !chatStore.viewportJumpPending(agentId))
        return { ...agentWatchEntry(agentId, 0n, 0n), replay: WatchReplayMode.INITIAL_PAGE }
      const loadedTail = chatStore.getLastSeq(agentId)
      // At the loaded tail, replay starts at the first missing row. The observed
      // sequence can lead the window if the append guard refused an arrival.
      const cursor = loadedTail > 0n && !chatStore.hasNewerMessages(agentId)
        ? loadedTail
        : chatStore.getResumeAfterSeq(agentId)
      const entry = agentWatchEntry(agentId, cursor, loadedTail)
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
        case 'updateAck':
        case undefined:
          break
      }
    },
    onHandleRetired: (handle) => {
      staged.delete(handle)
      chatStore.retireWatchHandle(handle)
    },
    onAgentInterestApplied: confirmInterests,
    onAgentReplayRejected: (worker, id, replayId, reason) => {
      const receipt = resumeTails.get(id)
      if (receipt?.workerId === worker && receipt.replayId === replayId) {
        receipt.rejection = reason
        discardRecovery(id)
        params.setCatalogFallback?.(id, undefined)
        if (receipt.finished)
          resumeTails.delete(id)
      }
    },
    onReplayRequested: (workerId, replayId, entries, identities, signals) => {
      batch(() => {
        for (const entry of entries) {
          replayPaging.clear(entry.agentId)
          discardRecovery(entry.agentId)
          const initial = entry.replay === WatchReplayMode.INITIAL_PAGE
          agentSessionStore.beginReplay(entry.agentId, replayId, initial)
          params.setCatalogFallback?.(entry.agentId, undefined)
          const receipt: RequestedReplay = {
            lifetime: signals.get(entry.agentId)!,
            initial,
            catalogReceived: false,
            queueReceived: false,
            pageReceived: false,
            pageLanded: false,
            accepted: false,
            finished: false,
            superseded: new Set(),
            workerId,
            rootAgentId: identities.get(entry.agentId) || undefined,
            replayId,
            cursorSeq: entry.cursorSeq,
            observedThrough: chatStore.getResumeAfterSeq(entry.agentId),
          }
          resumeTails.set(entry.agentId, receipt)
          if (receipt.initial) {
            const id = entry.agentId
            const { lifetime } = receipt
            const landed = () => {
              receipt.pageLanded = true
            }
            void chatStore.beginInitialReplay(workerId, id, lifetime, pageEffects(id, receipt), landed)
              ?.catch(warnChatHistoryLoadFailed)
              .finally(() => {
                if (receipt.pageReceived && recoveries.get(id)?.receipt !== receipt)
                  agentSessionStore.finishInitialHistory(id, replayId)
              })
          }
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
          if (requested?.replayId === replayId) {
            delete requested.partialLists
            chatStore.cancelInitialReplay(agentId, requested.lifetime)
            for (const pending of staged.values()) {
              for (const [key, list] of pending) {
                if (list.candidates.get(agentId) === replayId)
                  list.candidates.delete(agentId)
                if (!list.candidates.size)
                  pending.delete(key)
              }
            }
            const failed = (reason === 'closed' || reason === 'rejected') && requested.rejection === undefined
            params.setCatalogFallback?.(agentId, failed && !requested.catalogReceived
              ? { workerId, replayId }
              : undefined)
            resumeTails.delete(agentId)
            clearPendingLandmarkSeed(agentId)
            if (failed && requested.initial && !requested.pageLanded)
              recoverInitial(agentId, requested)
            else
              agentSessionStore.finishInitialHistory(agentId, replayId)
            replayPaging.remove(agentId)
            chatStore.setCatchingUp(agentId, false)
          }
        }
      })
    },
    onPromoted: (workerId, agentIds) => {
      for (const agentId of agentIds) {
        const signal = agentReplaySignal(workerId, agentId)
        if (!signal || signal.aborted || !isAgentVisible(agentId))
          continue
        chatStore.notifyFullWatchPromotion(agentId, signal)
        // A buffered FULL acknowledgment can arrive before the Worker is marked online.
        if (chatStore.hasPendingLatestAnchor(agentId))
          reanchorHistory(workerId, agentId)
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
          clearOfflineAgentState(tab.id, { chatStore, agentSessionStore, agentActivityStore })
        }
      })
    })
  })

  createEffect(() => {
    const waiting = pendingLandmarkSeeds()
    if (waiting.size === 0)
      return
    for (const [id, entry] of waiting) {
      const loaded = chatStore.isInitialLoadComplete(id)
      const fetchingOlder = chatStore.isFetchingOlder(id)
      const jumpPending = chatStore.viewportJumpPending(id)
      if (!canSeedLandmarks(id, entry)) {
        untrack(() => clearPendingLandmarkSeed(id))
        continue
      }
      if (!entry.requireInitialLoad || loaded) {
        untrack(() => {
          clearPendingLandmarkSeed(id, false)
          startLandmarkSeed(id, entry)
        })
        continue
      }
      if (!fetchingOlder && !jumpPending)
        untrack(() => clearPendingLandmarkSeed(id))
    }
  })

  createEffect(() => {
    const plans = watchPlans()
    for (const [id, { receipt }] of recoveries) {
      if (!plans.get(receipt.workerId)?.agents.some(a => a.agentId === id))
        discardRecovery(id)
    }
  })

  createEffect(() => reconcileLaggingTails({
    agentTabs: () => params.view.all()
      .filter(t => t.type === TabType.AGENT && isAgentVisible(t.id) && chatStore.isInitialLoadComplete(t.id))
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
