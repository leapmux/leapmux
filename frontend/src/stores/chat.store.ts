import type { LiveCompaction } from './chatCompaction'
import type { ChatTimelineData } from './chatLandmarks'
import type { PromptSuggestion } from './chatPromptSuggestion'
import type { ToolProgressEntry, ToolProgressUpdate } from './chatToolProgress'
import type { TurnRetryOffer } from './chatTurnRetryOffer'
import type { LandingRefillPages, SavedViewportScroll, ViewportHistoryIntent } from './chatTypes'
import type { WatchEventsHandle } from '~/api/workerRpc'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MessageRevision, MessageSpanIdentity, ToolSpanSide } from '~/lib/messageSpan'
import { toBinary } from '@bufbuild/protobuf'
import { batch, untrack } from 'solid-js'
import { createStore, produce, unwrap } from 'solid-js/store'
import { invalidateMessageClassificationCache } from '~/components/chat/messageClassifier'
import { LIVE_TAIL_MESSAGE_LIMIT, MESSAGE_PAGE_LIMIT, RETAINED_MESSAGE_LIMIT } from '~/generated/contracts/chat-history'
import { AgentChatMessageSchema, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { lowerBoundBySeq } from '~/lib/binarySearch'
import { invalidateMessageParseCache } from '~/lib/messageParser'
import { createBackgroundTaskStore } from './chatBackgroundTaskStore'
import { createLiveCompactionStore } from './chatCompaction'
import { createContentVersionStore } from './chatContentVersions'
import { createGoalStore } from './chatGoalStore'
import { createHistoryFetchRunner, createHistoryPaginator, landingPageLimit } from './chatHistoryPaginator'
import { createLandmarksStore, landmarkOfMessage, resolveRailRange } from './chatLandmarks'
import { createLandmarkSeeder } from './chatLandmarkSeeder'
import { createLiveTailTracker } from './chatLiveTail'
import { applyFreshMessage, firstMessageSeq, insertMessageBySeq, isReapablePhantom, lastMessageSeq, mergeWindow, preferNewerSupplement } from './chatMessageOrder'
import { OrderedChatPage } from './chatOrderedPage'
import { createPerAgentStore } from './chatPerAgentStore'
import { createPromptSuggestionStore } from './chatPromptSuggestion'
import { createSpanIndex } from './chatSpanIndex'
import { createTodoStore } from './chatTodoStore'
import { createToolProgressStore } from './chatToolProgress'
import { createTurnRetryOfferStore } from './chatTurnRetryOffer'

/** What happened to messages that a resolver may hold outside the loaded window. */
export type ChatWindowChange
  = | { kind: 'eviction', dropped: readonly AgentChatMessage[], kept: readonly AgentChatMessage[] }
    | { kind: 'retraction', includes: (message: Pick<AgentChatMessage, 'id' | 'seq'>) => boolean }
    | { kind: 'promotion', signal: AbortSignal }

/** Max number of loaded messages to keep for hidden/background agent tabs. */
export const MAX_BACKGROUND_CHAT_MESSAGES = 50

/** Max total loaded messages retained across all background agent tabs combined. */
export const MAX_TOTAL_BACKGROUND_CHAT_MESSAGES = 2400

/**
 * Compare every serialized message field, including its content bytes.
 * An identical delivery requires no merge.
 * The protobuf equals helper checks bytes through instanceof Uint8Array.
 * That check can refuse equal arrays from different JavaScript execution environments, including jsdom and browser workers.
 * Binary serialization compares those arrays without that type check and includes future schema fields.
 */
function sameAgentMessage(a: AgentChatMessage, b: AgentChatMessage): boolean {
  const ba = toBinary(AgentChatMessageSchema, a)
  const bb = toBinary(AgentChatMessageSchema, b)
  if (ba.length !== bb.length)
    return false
  for (let i = 0; i < ba.length; i++) {
    if (ba[i] !== bb[i])
      return false
  }
  return true
}
/**
 * Keep the loaded window and its pagination state reactive.
 * Separate stores own to-dos and saved viewport positions.
 * This interface contains only the window and the flags that its rules require.
 */
export interface ChatStoreState {
  messagesByAgent: Record<string, AgentChatMessage[]>
  loading: boolean
  /** Whether there are older messages available to fetch (per agent). */
  hasMoreOlder: Record<string, boolean>
  /**
   * Record whether newer messages remain outside each agent window.
   * Trimming the newest end sets this flag.
   * loadNewerPage clears it only when the response reports no newer history and the window reaches the recorded live tail.
   * A has_more=false response alone cannot establish that condition.
   * Other window operations set it for their selected range or temporary fill state.
   */
  hasMoreNewer: Record<string, boolean>
  /**
   * Record a reachable gap after forwardFillToLiveTail reaches its maximum attempt count.
   * The fill still advances, so hasMoreNewer stays true and the recorded tail remains unchanged.
   * Continuous tail reconciliation resumes this fill without a user action or reconnect.
   * A history window that the user selects has no such deferral.
   * beginHistoryFetch clears the deferral when a new user fetch supersedes the fill, including after the user scrolls upward.
   */
  tailFillDeferred: Record<string, boolean>
  /**
   * Record an active WatchEvents replay for each agent.
   * Subscription sets this flag and CatchUpComplete clears it.
   * CatchUpStart normally supplies the authoritative tail. An absent tail leaves liveTail dependent on the received messages.
   * The append guard therefore checks sequence contiguity while this flag is true.
   * When hasMoreNewer is false, this replay check refuses a skipped sequence and accepts the next contiguous frame.
   * See beyondUnloadedNewerTail.
   */
  catchingUp: Record<string, boolean>
  /** Whether a fetch for older messages is in progress (per agent). */
  fetchingOlder: Record<string, boolean>
  /** Whether a fetch for newer messages (or a jump-to-latest) is in progress. */
  fetchingNewer: Record<string, boolean>
  /** Whether initial load has completed for an agent. */
  initialLoadComplete: Record<string, boolean>
  /**
   * Increase the counter when addMessage changes the loaded window, including a notification update.
   * An identical or discarded duplicate leaves the counter unchanged.
   */
  messageVersion: Record<string, number>
}

/** Invalidation hook for an external landmark-label cache owned by the shell. */
export interface ChatStoreLandmarkLabelInvalidator {
  invalidate: (agentId: string, seqs: Iterable<bigint>) => void
  invalidateAbove: (agentId: string, ceilingSeq: bigint) => void
  forget: (agentId: string) => void
}

export interface ChatStoreOptions {
  landmarkLabels?: ChatStoreLandmarkLabelInvalidator
}

export function createChatStore(opts?: ChatStoreOptions) {
  const landmarkLabels = opts?.landmarkLabels
  const [state, setState] = createStore<ChatStoreState>({
    messagesByAgent: {},
    loading: false,
    hasMoreOlder: {},
    hasMoreNewer: {},
    tailFillDeferred: {},
    catchingUp: {},
    fetchingOlder: {},
    fetchingNewer: {},
    initialLoadComplete: {},
    messageVersion: {},
  })

  // Each composed store owns one concern.
  // The window uses those stores only for shared window changes.
  const bumpMessageVersion = (agentId: string) => setState('messageVersion', agentId, (prev = 0) => prev + 1)
  const messageObservers = new Map<string, Set<(message: AgentChatMessage) => void>>()
  const storedUserMessageObservers = new Set<(row: { agentId: string, messageId: string }) => void>()
  const windowObservers = new Map<string, Set<(change: ChatWindowChange) => void>>()
  function notifyObservers<Value>(observers: Set<(value: Value) => void> | undefined, agentId: string, value: Value): void {
    for (const observer of observers ?? []) {
      try {
        observer(value)
      }
      catch (error) {
        console.warn('Message context observer failed', { agentId, error })
      }
    }
  }
  const notifyMessageObservers = (agentId: string, message: AgentChatMessage) => {
    notifyObservers(messageObservers.get(agentId), agentId, message)
    if (message.source === MessageSource.USER && message.seq > 0n && storedUserMessageObservers.size > 0)
      notifyObservers(storedUserMessageObservers, agentId, { agentId, messageId: message.id })
  }
  const notifyWindowObservers = (agentId: string, change: ChatWindowChange) =>
    notifyObservers(windowObservers.get(agentId), agentId, change)

  function subscribeTo<Value>(registry: Map<string, Set<(value: Value) => void>>, agentId: string, observer: (value: Value) => void): () => void {
    let observers = registry.get(agentId)
    if (observers === undefined) {
      observers = new Set()
      registry.set(agentId, observers)
    }
    const set = observers
    set.add(observer)
    return () => {
      set.delete(observer)
      if (set.size === 0 && registry.get(agentId) === set)
        registry.delete(agentId)
    }
  }
  // A tool-progress update changes a badge in an existing header without increasing the message version.
  // A version change would wake automatic scrolling and the classified-entry cache.
  // Replacing the row could then discard the user's text selection.
  const toolProgress = createToolProgressStore()
  // The live turn-retry offer is per-turn state. It never persists to browser
  // storage, so it lives in its own slice beside the tool progress.
  const turnRetryOffer = createTurnRetryOfferStore()
  const liveCompaction = createLiveCompactionStore()
  const promptSuggestion = createPromptSuggestionStore()
  const todos = createTodoStore()
  const backgroundTasks = createBackgroundTaskStore()
  const goal = createGoalStore()
  // Retain the viewport position for each agent across tab switches.
  // The value needs these methods:
  // - get.
  // - set.
  // - clear.
  // It has no additional domain logic, so use createPerAgentStore directly.
  const viewportScroll = createPerAgentStore<SavedViewportScroll | undefined>(undefined)
  const landingRefillPages = createPerAgentStore<LandingRefillPages | undefined>(undefined)
  // Keep the last visible viewport available while its pane is hidden.
  const visibleViewports = new Map<string, { height: number, followRequested: boolean }>()
  const viewportReaders = new Map<string, () => ViewportHistoryIntent | undefined>()
  const orderedPages = new Map<string, OrderedChatPage<AgentChatMessage>>()
  const loadedRows = (agentId: string): readonly AgentChatMessage[] => {
    // Even a reader created during ingestion needs the publication dependency.
    const published = state.messagesByAgent[agentId]
    return orderedPages.get(agentId)?.rows ?? published ?? []
  }

  /** End the append transaction before a write that can reorder the window. */
  function publishOrderedPage(agentId: string, page = orderedPages.get(agentId)): void {
    if (!page || orderedPages.get(agentId) !== page)
      return
    orderedPages.delete(agentId)
    const rows = page.finish()
    if (rows.length > 0 && rows !== state.messagesByAgent[agentId])
      setState('messagesByAgent', agentId, rows)
  }
  // Track the highest observed server sequence, including messages outside the loaded window.
  // createLiveTailTracker owns its increase, reconciliation, and removal rules.
  const liveTail = createLiveTailTracker()
  // Retain timeline landmarks for notable messages and the complete history range.
  // ListLandmarks supplies the initial values. Live additions and removals update them.
  // Record a landmark even when its message stays outside the loaded window.
  const landmarks = createLandmarksStore()
  // createLandmarkSeeder reconciles ListLandmarks responses with live landmark changes.
  // It checks epochs and controls immediate and delayed retries, each with a maximum count.
  // loadLandmarks delegates to its load method. forgetAgent calls its forget method.
  // The separate landmarks store owns the landmark data.
  const landmarkSeeder = createLandmarkSeeder({ landmarks })

  /**
   * createSpanIndex links each tool span's request and result through their span identity.
   * It also uses the shared parse cache.
   * reindexSpans keeps that non-reactive index consistent with the loaded window.
   */
  const spanIdx = createSpanIndex()

  /**
   * Retain a separate controller for the background catchUpToTail loop.
   * beginHistoryFetch aborts that loop when a user fetch takes control of the window.
   * A background loop must not abort an unrelated initial or user fetch, so it does not change fetchAbort.
   */
  const catchUpAbort = new Map<string, AbortController>()
  // Run each history fetch of an agent under one controller, which a newer fetch supersedes.
  // createHistoryFetchRunner owns fetchAbort, beginHistoryFetch, and runHistoryFetch.
  const historyFetches = createHistoryFetchRunner({ setState, catchUpAbort })

  // Logical interest changes can retire a replay before its physical stream
  // stops delivering rows. Keep its deleted sequences until that handle retires.
  const watchRetractions = new WeakMap<WatchEventsHandle, Map<string, Set<bigint>>>()
  const pendingLatestAnchors = createPerAgentStore<boolean | undefined>(undefined)

  /**
   * Rebuild the span index from the current loaded window.
   * Rebuild after each change that removes or reorders rows:
   * - A trim.
   * - A prepend.
   * - A window replacement.
   * Otherwise, the index could retain removed rows and grow beyond the window's memory limit.
   * createSpanIndex uses message classification so a fetched request cannot occupy the result position.
   */
  function reindexSpans(agentId: string) {
    spanIdx.reindex(agentId, loadedRows(agentId))
  }

  // chatContentVersions tracks same-sequence content changes that preserve the store proxy.
  // A sequence-based cache cannot detect that change through the sequence alone.
  // The message context resolver and the classified-entry cache read the content version reactively.
  // An increased version makes both readers calculate their values from the new content.
  // The revision key of the classified-entry cache is also part of the height key of the row, so the list measures the row again.
  const contentVersions = createContentVersionStore()
  const contentVersionLeases = new Map<string, number>()

  /** Remove content versions for rows that left the window. */
  function forgetContentVersions(droppedIds: Iterable<string>) {
    const ids = [...droppedIds].filter(id => !contentVersionLeases.has(id))
    contentVersions.forget(ids)
  }

  /** Remove content versions for rows that left the window. */
  function reclaimDroppedRows(prev: AgentChatMessage[], kept: AgentChatMessage[]) {
    const keptIds = new Set(kept.map(m => m.id))
    forgetContentVersions(prev.filter(m => !keptIds.has(m.id)).map(m => m.id))
  }

  function syncLandmarksForMessages(agentId: string, messages: readonly AgentChatMessage[]): void {
    for (const message of messages) {
      if (message.previousSeq !== 0n)
        landmarks.remove(agentId, message.previousSeq)
      const landmark = landmarkOfMessage(message)
      if (landmark !== undefined)
        landmarks.note(agentId, landmark)
      else if (message.seq > 0n)
        landmarks.clear(agentId, message.seq)
    }
  }

  function commitRetraction(
    agentId: string,
    seqs: ReadonlySet<bigint>,
    includes: Extract<ChatWindowChange, { kind: 'retraction' }>['includes'],
    handle?: WatchEventsHandle,
    revisions: AgentChatMessage[] = [],
  ): boolean {
    if (seqs.size === 0) {
      notifyWindowObservers(agentId, { kind: 'retraction', includes })
      return false
    }
    if (handle) {
      let agents = watchRetractions.get(handle)
      if (!agents) {
        agents = new Map()
        watchRetractions.set(handle, agents)
      }
      let removed = agents.get(agentId)
      if (!removed) {
        removed = new Set()
        agents.set(agentId, removed)
      }
      for (const seq of seqs)
        removed.add(seq)
    }
    historyFetches.noteRetractions(agentId, seqs)
    return batch(() => {
      publishOrderedPage(agentId)
      const previous = state.messagesByAgent[agentId] ?? []
      const removedIds: string[] = []
      const surviving = hasLoadedRetraction(previous, seqs)
        ? previous.filter((message) => {
            if (!seqs.has(message.seq))
              return true
            removedIds.push(message.id)
            return false
          })
        : previous
      const next = revisions.length === 0
        ? surviving
        : mergeWindow(surviving, revisions, 'newer')
      const needsAnchor = removedIds.length > 0 && next.length === 0
      if (needsAnchor)
        pendingLatestAnchors.set(agentId, true)
      if (next !== previous) {
        if (next !== surviving) {
          publishWindowReplacement(agentId, surviving, next)
          invalidateNewSupplements(agentId, surviving, next)
          reclaimDroppedRows(surviving, next)
        }
        spanIdx.reindex(agentId, next)
        setState('messagesByAgent', agentId, next)
      }
      landmarks.removeSequences(agentId, seqs)
      landmarkLabels?.invalidate(agentId, seqs)
      notifyWindowObservers(agentId, { kind: 'retraction', includes })
      contentVersions.forget(removedIds)
      if (revisions.length > 0)
        syncLandmarksForMessages(agentId, revisions)
      for (const message of revisions) {
        notifyMessageObservers(agentId, message)
        liveTail.bump(agentId, message.seq)
      }
      return needsAnchor
    })
  }

  function hasLoadedRetraction(messages: AgentChatMessage[], sequences: ReadonlySet<bigint>): boolean {
    // Search individual sequences for a small deletion. A dense miss needs no copy either.
    if (sequences.size > 8)
      return messages.some(message => sequences.has(message.seq))
    for (const seq of sequences) {
      if (messages[lowerBoundBySeq(messages, seq)]?.seq === seq)
        return true
    }
    return false
  }

  function reconcileLoadedPage(agentId: string, sequences: readonly bigint[], revisions: AgentChatMessage[], handle?: WatchEventsHandle): void {
    commitExactMessageChanges(agentId, sequences, handle, revisions)
  }

  function retractMessages(agentId: string, sequences: readonly bigint[], handle?: WatchEventsHandle): boolean {
    return commitExactMessageChanges(agentId, sequences, handle)
  }

  function commitExactMessageChanges(agentId: string, sequences: readonly bigint[], handle?: WatchEventsHandle, revisions: AgentChatMessage[] = []): boolean {
    const seqs = new Set(sequences.filter(seq => seq > 0n))
    if (seqs.size > 0)
      return commitRetraction(agentId, seqs, message => seqs.has(message.seq), handle, revisions)
    mergeFetchedMessages(agentId, revisions, 'newer')
    return false
  }

  const hasPendingLatestAnchor = (agentId: string): boolean => pendingLatestAnchors.get(agentId) === true

  /**
   * Remove all chat state when the agent closes.
   * Window trims remove rows, but they do not remove the complete agent entry.
   * Without this cleanup, repeated agent opens and closes would retain state in every composed store.
   * Remove these entries together:
   * - The loaded messages and pagination flags.
   * - The live tail and span index.
   * - Each composed store's agent value.
   * Its one production caller, forgetRetiredAgents, also forgets the controls and the attachments.
   */
  function forgetAgent(agentId: string) {
    orderedPages.delete(agentId)
    messageObservers.delete(agentId)
    windowObservers.delete(agentId)
    // Abort history fetches and background catch-up, then remove their controllers.
    // A delayed response must not change the removed window.
    historyFetches.forget(agentId)
    pendingLatestAnchors.remove(agentId)
    catchUpAbort.get(agentId)?.abort()
    catchUpAbort.delete(agentId)
    // Remove the agent's row state:
    // - Content versions.
    // - Tool progress.
    // - Span indexes.
    const rows = state.messagesByAgent[agentId] ?? []
    forgetContentVersions(rows.map(m => m.id))
    toolProgress.clearAgent(agentId)
    spanIdx.reindex(agentId, [])
    // Delete every agent key from the window records.
    // An empty value would still retain an entry after the agent closes.
    setState(produce((s) => {
      delete s.messagesByAgent[agentId]
      delete s.hasMoreOlder[agentId]
      delete s.hasMoreNewer[agentId]
      delete s.tailFillDeferred[agentId]
      delete s.catchingUp[agentId]
      delete s.fetchingOlder[agentId]
      delete s.fetchingNewer[agentId]
      delete s.initialLoadComplete[agentId]
      delete s.messageVersion[agentId]
    }))
    // Drop the agent's entry in each composed per-agent sub-store.
    liveTail.forget(agentId)
    visibleViewports.delete(agentId)
    viewportReaders.delete(agentId)
    landmarks.forget(agentId)
    landmarkSeeder.forget(agentId)
    // Drop any cached landmark labels owned by the shell for this agent so stale
    // entries cannot survive a close and reopen of the same agent ID.
    landmarkLabels?.forget(agentId)
    todos.remove(agentId)
    backgroundTasks.remove(agentId)
    goal.remove(agentId)
    // The offer identifies a turn that the closed agent can no longer run. A
    // revive of this agent ID must not show the offer again.
    turnRetryOffer.clear(agentId)
    liveCompaction.clear(agentId)
    promptSuggestion.clear(agentId)
    viewportScroll.remove(agentId)
    landingRefillPages.remove(agentId)
  }

  /**
   * Reconcile the loaded window with the tail that CatchUpStart or CatchUpComplete reports.
   * Remove rows above latestSeq, except rows above a supplied reapCeilingSeq.
   * Reconcile the recorded live tail with the same exemption so the newer-message control cannot point past deleted history.
   * An absent latestSeq means that the worker could not read the tail. Do not remove rows against that absent value.
   *
   * The receipt cursor supplies reapCeilingSeq at CatchUpStart.
   * At CatchUpComplete, the dispatcher uses start_tail_seq or falls back to that receipt cursor.
   * A live frame can arrive before either baseline because the worker registers interest before replay.
   * Only rows in the interval (latestSeq, reapCeilingSeq] qualify for removal when a ceiling exists.
   * An omitted ceiling supplies no exemption.
   *
   * probeIndeterminate applies only after replay completes with an absent authoritative tail.
   * Increase the recorded tail to one sequence beyond a nonempty window so continuous reconciliation requests another page.
   * catchUpToTail then reads the actual tail. settleToWindow removes that increase when the server supplies no newer row.
   * CatchUpStart does not request this probe because it would race the active replay.
   */
  function reconcileAuthoritativeTail(
    agentId: string,
    latestSeq: bigint | undefined,
    reapCeilingSeq?: bigint,
    probeIndeterminate = false,
    handle?: WatchEventsHandle,
  ): boolean {
    if (latestSeq === undefined) {
      if (probeIndeterminate) {
        const windowTail = lastMessageSeq(state.messagesByAgent[agentId] ?? []) ?? 0n
        if (windowTail > 0n)
          liveTail.bump(agentId, windowTail + 1n)
      }
      return false
    }
    return batch(() => {
      // In-flight pages can hold rows past the window. Preserve deliveries
      // beyond the watch cursor, or beyond the observed tail if no cursor exists.
      historyFetches.noteReapedRange(agentId, latestSeq, reapCeilingSeq ?? liveTail.get(agentId))
      liveTail.setAuthoritative(agentId, latestSeq, reapCeilingSeq)
      publishOrderedPage(agentId)
      const includes = (message: Pick<AgentChatMessage, 'seq'>) => isReapablePhantom(message.seq, latestSeq, reapCeilingSeq)
      const seqs = new Set((state.messagesByAgent[agentId] ?? []).filter(includes).map(message => message.seq))
      // The observer can hold additional rows that already left the window.
      const needsAnchor = commitRetraction(agentId, seqs, includes, handle)
      // Also drop any out-of-window phantom landmarks recorded while scrolled up in history.
      landmarks.removeMatching(agentId, landmark => includes(landmark))
      landmarkLabels?.invalidateAbove(agentId, latestSeq)
      if (seqs.size > 0)
        setState('hasMoreNewer', agentId, (lastMessageSeq(state.messagesByAgent[agentId] ?? []) ?? 0n) < latestSeq)
      if ((lastMessageSeq(state.messagesByAgent[agentId] ?? []) ?? 0n) >= liveTail.get(agentId)) {
        setState('hasMoreNewer', agentId, false)
        setState('tailFillDeferred', agentId, false)
      }
      return needsAnchor
    })
  }

  /**
   * Update the loaded message that matches this ID.
   * A same-sequence update uses the indexed setter and preserves the store proxy.
   * A new sequence removes the old row and inserts the new row in sequence order.
   */
  function updateExistingMessage(agentId: string, prev: AgentChatMessage[], existingIdx: number, message: AgentChatMessage): boolean {
    const existing = prev[existingIdx]
    if (existing === undefined)
      return false
    if (existing.seq === message.seq) {
      const proxy = existing
      if (preferNewerSupplement(proxy, message) === proxy)
        return false
      // An identical delivery needs no merge.
      // Skip its state write and cache invalidation. The caller then skips the version increase and span-index rebuild also.
      // Those operations would recalculate unchanged content and wake automatic scrolling.
      // sameAgentMessage compares every serialized field, including content bytes. A changed body must still update.
      // unwrap removes the Solid proxy before serialization reads the fields.
      if (sameAgentMessage(unwrap(proxy), message))
        return false
      setState('messagesByAgent', agentId, existingIdx, message)
      // A same-sequence merge preserves the proxy, so caches that use its reference can retain old content.
      // Invalidate the parse and classification caches for that proxy.
      // Increase its content version so the message context resolver and the classified-entry cache read the new content.
      invalidateRenderedMessage(proxy)
      return true
    }
    const without = prev.filter((_, i) => i !== existingIdx)
    setState('messagesByAgent', agentId, insertMessageBySeq(without, message))
    return true
  }

  function invalidateRenderedMessage(message: AgentChatMessage): void {
    invalidateMessageParseCache(message)
    invalidateMessageClassificationCache(message)
    contentVersions.bump(message.id)
  }

  function invalidateNewSupplements(agentId: string, previous: AgentChatMessage[], next: AgentChatMessage[]): void {
    const previousById = new Map(previous.map(message => [message.id, message]))
    const revisedSeqs: bigint[] = []
    for (const message of next) {
      const old = previousById.get(message.id)
      if (old && old.seq === message.seq && message.supplementalRevision > old.supplementalRevision) {
        invalidateRenderedMessage(old)
        revisedSeqs.push(message.seq)
      }
    }
    if (revisedSeqs.length > 0)
      landmarkLabels?.invalidate(agentId, revisedSeqs)
  }

  /**
   * A notification consolidation can move an existing row beyond the loaded tail.
   * Inserting that new sequence across unloaded history would create a gap and advance the forward-paging cursor past it.
   * The window could then incorrectly appear caught up.
   * Remove the row from its old position instead.
   * The caller records the new sequence in liveTail.
   * loadNewerPage or jumpToLatestMessages later reads the missing range in sequence order.
   */
  function handleReseqMovedBeyondWindow(agentId: string, prev: AgentChatMessage[], existingIdx: number) {
    const dropped = prev[existingIdx]
    if (dropped === undefined)
      return
    setState('messagesByAgent', agentId, prev.filter((_, i) => i !== existingIdx))
    // Reclaim the content version when the row leaves the window. A notification
    // can receive an in-place update before it moves to a new sequence.
    forgetContentVersions([dropped.id])
  }

  /** Return the window when it holds more than `maxCount` messages, else null. */
  function windowOverMessageCap(agentId: string, maxCount: number): AgentChatMessage[] | null {
    if (loadedRows(agentId).length <= maxCount)
      return null
    publishOrderedPage(agentId)
    const prev = state.messagesByAgent[agentId]
    if (!prev || prev.length <= maxCount)
      return null
    return prev
  }

  /**
   * Install the retained rows after a trim.
   * Set the flag for the unloaded history on that side and rebuild the span index.
   */
  /**
   * Reset a background agent's message window back to cold state after full
   * budget eviction. Aborts in-flight history fetches and catch-up loops and
   * clears all window-derived per-agent state while preserving live non-window
   * metadata (todos, background tasks, goal, landmarks).
   */
  function resetAgentWindowToCold(agentId: string) {
    const dropped = loadedRows(agentId)
    orderedPages.delete(agentId)
    historyFetches.forget(agentId)
    pendingLatestAnchors.remove(agentId)
    catchUpAbort.get(agentId)?.abort()
    catchUpAbort.delete(agentId)
    batch(() => {
      if (dropped.length > 0) {
        notifyWindowObservers(agentId, { kind: 'eviction', dropped, kept: [] })
        forgetContentVersions(dropped.map(message => message.id))
      }
      setState('messagesByAgent', agentId, [])
      setState('initialLoadComplete', agentId, false)
      setState('hasMoreOlder', agentId, false)
      setState('hasMoreNewer', agentId, false)
      setState('tailFillDeferred', agentId, false)
      setState('catchingUp', agentId, false)
      setState('fetchingOlder', agentId, false)
      setState('fetchingNewer', agentId, false)
      reindexSpans(agentId)
      liveTail.forget(agentId)
      viewportScroll.clear(agentId)
      landingRefillPages.clear(agentId)
    })
  }

  function commitTrim(
    agentId: string,
    survivors: AgentChatMessage[],
    dropped: AgentChatMessage[],
    hasMoreField: 'hasMoreOlder' | 'hasMoreNewer',
  ) {
    batch(() => {
      // Publish before retiring the old index and its revisions. A resolver can then
      // retain both sides of a span before render effects observe the new window.
      notifyWindowObservers(agentId, { kind: 'eviction', dropped, kept: survivors })
      forgetContentVersions(dropped.map(message => message.id))
      setState('messagesByAgent', agentId, survivors)
      setState(hasMoreField, agentId, true)
      reindexSpans(agentId)
    })
  }

  /** A page can replace a sequence occupant as well as move the loaded window. */
  function publishWindowReplacement(agentId: string, before: AgentChatMessage[], after: AgentChatMessage[]): void {
    if (!windowObservers.has(agentId))
      return
    const idBySeq = new Map(after.map(message => [message.seq, message.id]))
    const seqById = new Map(after.map(message => [message.id, message.seq]))
    const includes = (message: Pick<AgentChatMessage, 'id' | 'seq'>): boolean => {
      const id = idBySeq.get(message.seq)
      const seq = seqById.get(message.id)
      return (id !== undefined && id !== message.id) || (seq !== undefined && seq !== message.seq)
    }
    notifyWindowObservers(agentId, { kind: 'retraction', includes })
    const dropped = before.filter(message => !seqById.has(message.id) && !includes(message))
    if (dropped.length > 0)
      notifyWindowObservers(agentId, { kind: 'eviction', dropped, kept: after })
  }

  /**
   * Merge a fetched page into the window and remove duplicate sequences.
   * Rebuild its span index.
   * An older page prepends history. A newer page inserts in sequence order and increases the recorded live tail.
   */
  function mergeFetchedMessages(agentId: string, fetched: AgentChatMessage[], side: 'older' | 'newer') {
    if (fetched.length === 0)
      return
    return batch(() => {
      publishOrderedPage(agentId)
      // Snapshot the previous window so the merge can reclaim dropped row state.
      const prevWindow = state.messagesByAgent[agentId] ?? []
      // chatMessageOrder.mergeWindow owns the pure ordering rules for plain arrays.
      // This store applies the reactive effects after that merge.
      const next = mergeWindow(prevWindow, fetched, side)
      publishWindowReplacement(agentId, prevWindow, next)
      if (next !== prevWindow) {
        invalidateNewSupplements(agentId, prevWindow, next)
        setState('messagesByAgent', agentId, next)
        reindexSpans(agentId)
        reclaimDroppedRows(prevWindow, next)
      }
      syncLandmarksForMessages(agentId, fetched)
      for (const message of fetched)
        notifyMessageObservers(agentId, message)
      if (side === 'newer') {
        for (const msg of fetched)
          liveTail.bump(agentId, msg.seq)
      }
    })
  }

  /**
   * Supply the shared window replacement for setMessages and loadInitialMessages.
   */
  function applyMessages(agentId: string, messages: AgentChatMessage[], hasMore: boolean) {
    return batch(() => {
      publishOrderedPage(agentId)
      const prevRows = state.messagesByAgent[agentId] ?? []
      const previousById = new Map(prevRows.map(message => [message.id, message]))
      const finalMessages = messages.map((message) => {
        const previous = previousById.get(message.id)
        return previous
          ? preferNewerSupplement(previous, message)
          : message
      })
      publishWindowReplacement(agentId, prevRows, finalMessages)
      invalidateNewSupplements(agentId, prevRows, finalMessages)
      // Reclaim content versions for rows that leave the window.
      reclaimDroppedRows(prevRows, finalMessages)
      // Rebuild the span index before the update wakes reactive computations.
      spanIdx.reindex(agentId, finalMessages)
      setState('messagesByAgent', agentId, finalMessages)
      syncLandmarksForMessages(agentId, finalMessages)
      for (const message of finalMessages)
        notifyMessageObservers(agentId, message)
      setState('hasMoreOlder', agentId, hasMore)
      // Default the replacement to the latest page, with no newer history outside the window.
      // Initial load and a jump to the latest page use that default.
      // jumpToOldestMessages immediately replaces hasMoreNewer with its response because it selects an older window.
      setState('hasMoreNewer', agentId, false)
      setState('initialLoadComplete', agentId, true)
      for (const msg of messages) {
        liveTail.bump(agentId, msg.seq)
      }
    })
  }

  const baseStore = {
    state,

    isMessageRetracted(agentId: string, seq: bigint, handle: WatchEventsHandle): boolean {
      return watchRetractions.get(handle)?.get(agentId)?.has(seq) ?? false
    },

    retainWatchRetractions(handle: WatchEventsHandle, fullAgents: ReadonlyMap<string, bigint>): void {
      const retractions = watchRetractions.get(handle)
      if (!retractions)
        return
      for (const agentId of retractions.keys()) {
        if (!fullAgents.has(agentId))
          retractions.delete(agentId)
      }
      if (retractions.size === 0)
        watchRetractions.delete(handle)
    },

    retireWatchHandle(handle: WatchEventsHandle): void {
      watchRetractions.delete(handle)
    },

    notifyFullWatchPromotion(agentId: string, signal: AbortSignal): void {
      notifyWindowObservers(agentId, { kind: 'promotion', signal })
    },

    subscribeMessages(agentId: string, observer: (message: AgentChatMessage) => void): () => void {
      return subscribeTo(messageObservers, agentId, observer)
    },

    /** Observe stored user rows from live updates and fetched history across agents. */
    subscribeStoredUserMessages(observer: (row: { agentId: string, messageId: string }) => void): () => void {
      storedUserMessageObservers.add(observer)
      return () => {
        storedUserMessageObservers.delete(observer)
      }
    },

    subscribeWindowChanges(agentId: string, observer: (change: ChatWindowChange) => void): () => void {
      return subscribeTo(windowObservers, agentId, observer)
    },

    getSpanMessage(agentId: string, identity: MessageSpanIdentity, side: ToolSpanSide): AgentChatMessage | undefined {
      // History changes rebuild the index without increasing the live-message counter.
      void state.messagesByAgent[agentId]
      void state.messageVersion[agentId]
      return side === 'request'
        ? spanIdx.getRequestMessage(agentId, identity)
        : spanIdx.getResultMessage(agentId, identity)
    },

    getMessages(agentId: string): AgentChatMessage[] {
      const published = state.messagesByAgent[agentId]
      return orderedPages.get(agentId)?.snapshot() ?? published ?? []
    },

    setMessages(agentId: string, messages: AgentChatMessage[], hasMore = false) {
      applyMessages(agentId, messages, hasMore)
    },

    /**
     * Decide whether seq would cross unloaded newer history beyond the current window.
     * Return false for an empty window or a sequence at or below its loaded tail.
     * Then apply these conditions in order:
     * - hasMoreNewer requires refusal beyond that loaded tail.
     * - Otherwise, during replay, refuse a sequence gap unless the active ordered page covers it.
     * - Otherwise, require both lastSeq < recordedLiveTail and seq > recordedLiveTail for refusal.
     * A contiguous replay frame needs no page coverage or authoritative tail.
     * After replay, use the recorded tail instead of contiguity so a deleted sequence does not require an unnecessary fetch.
     * recordedLiveTail identifies the observed tail before this message increases it.
     */
    beyondUnloadedNewerTail(agentId: string, seq: bigint, recordedLiveTail: bigint, replayCoveredThrough?: bigint): boolean {
      const lastSeq = this.getLastSeq(agentId)
      if (lastSeq === 0n || seq <= lastSeq)
        return false
      if (state.hasMoreNewer[agentId])
        return true
      if (state.catchingUp[agentId]) {
        // The current ordered AFTER replay can prove a deleted sequence is absent.
        const replayCoversTail = replayCoveredThrough !== undefined && replayCoveredThrough <= lastSeq
        return !replayCoversTail && seq > lastSeq + 1n
      }
      return lastSeq < recordedLiveTail && seq > recordedLiveTail
    },

    /**
     * Refuse a new message outside the loaded window when unloaded history separates it from that window.
     * Check both sides:
     * - beyondUnloadedNewerTail checks a newer message against the current replay or recorded tail.
     * - hasMoreOlder and message.seq < firstSeq identify a message before unloaded older history.
     * Accept a missing sequence within the loaded range. An empty window has no gap to protect.
     * liveTail still records a refused message's sequence. Paging or a jump can later read its range contiguously.
     * Pass recordedLiveTail from before this message increases the tail.
     */
    shouldDropBeyondWindow(agentId: string, message: AgentChatMessage, recordedLiveTail: bigint, replayCoveredThrough?: bigint): boolean {
      const firstSeq = this.getFirstSeq(agentId)
      const beyondTail = this.beyondUnloadedNewerTail(agentId, message.seq, recordedLiveTail, replayCoveredThrough)
      const beforeHead = !!state.hasMoreOlder[agentId] && firstSeq !== 0n && message.seq < firstSeq
      return beyondTail || beforeHead
    },

    /**
     * Identify an existing row that moves across an unloaded newer gap.
     * previousSeq > 0 identifies the worker's explicit move. beyondUnloadedNewerTail checks the new position.
     * The caller removes the old row instead of advancing the loaded tail past missing history.
     */
    isReseqMovedBeyondWindow(agentId: string, message: AgentChatMessage, recordedLiveTail: bigint): boolean {
      return message.previousSeq > 0n
        && this.beyondUnloadedNewerTail(agentId, message.seq, recordedLiveTail)
    },

    /**
     * Process a message whose ID already exists at existingIdx.
     * previousSeq identifies a notification consolidation that moves the row to a new sequence.
     * If that sequence crosses an unloaded newer gap, remove the old row through handleReseqMovedBeyondWindow.
     * addMessage already records the new sequence in liveTail.
     * Otherwise, update the row in place or insert it at its new sequence through updateExistingMessage.
     *
     * Return whether the row remains loaded and whether the window changes.
     * An identical same-sequence delivery leaves changed false.
     */
    applyExistingMessage(agentId: string, messages: AgentChatMessage[], existingIdx: number, message: AgentChatMessage, recordedLiveTail: bigint): { inWindow: boolean, changed: boolean } {
      const previous = messages[existingIdx]
      if (previous !== undefined && previous.seq !== message.seq) {
        const { id, seq } = previous
        notifyWindowObservers(agentId, {
          kind: 'retraction',
          includes: candidate => candidate.id === id && candidate.seq === seq,
        })
      }
      const reseqMovedBeyondWindow = this.isReseqMovedBeyondWindow(agentId, message, recordedLiveTail)
      let inWindow: boolean
      let changed = true
      if (reseqMovedBeyondWindow) {
        handleReseqMovedBeyondWindow(agentId, messages, existingIdx)
        inWindow = false
      }
      else {
        changed = updateExistingMessage(agentId, messages, existingIdx, message)
        inWindow = true
      }
      // Rebuild the span index after a changed row updates or leaves the window.
      // A content or sequence change can invalidate the index. An unchanged identical delivery requires no rebuild.
      if (changed)
        reindexSpans(agentId)
      return { inWindow, changed }
    },

    /**
     * Process a message whose ID does not exist in the window.
     * applyFreshMessage inserts it in sequence order or refuses a duplicate sequence under a different ID.
     * It returns the same array for an unchanged duplicate, so changed remains false.
     * A real window change returns a new array.
     * Return whether the message enters the window and whether the window changes.
     */
    insertFreshMessage(agentId: string, messages: AgentChatMessage[], message: AgentChatMessage): { inWindow: boolean, changed: boolean } {
      const { next, inserted } = applyFreshMessage(messages, message)
      const changed = next !== messages
      setState('messagesByAgent', agentId, next)
      // Index only an inserted message. A discarded duplicate has no loaded row for its span entry.
      // The incremental index requests a full rebuild if a span position would move to another message ID.
      if (inserted && spanIdx.index(agentId, message))
        reindexSpans(agentId)
      return { inWindow: inserted, changed }
    },

    addMessagePage(agentId: string, messages: readonly AgentChatMessage[]): void {
      if (messages.length === 0)
        return
      batch(() => {
        // An observer can reenter ingestion. It uses the existing owner's working range.
        const existing = orderedPages.get(agentId)
        const page = existing ?? new OrderedChatPage(state.messagesByAgent[agentId] ?? [])
        if (!existing)
          orderedPages.set(agentId, page)
        try {
          for (const message of messages)
            this.addMessage(agentId, message)
        }
        finally {
          if (!existing)
            publishOrderedPage(agentId, page)
        }
      })
    },

    addMessage(agentId: string, message: AgentChatMessage, replayCoveredThrough?: bigint): boolean {
      return batch(() => {
        notifyMessageObservers(agentId, message)
        // Read the recorded live tail before this message increases it.
        // beyondUnloadedNewerTail compares a live arrival against that earlier tail.
        const recordedLiveTail = liveTail.get(agentId)
        // Record the live sequence even when the loaded window refuses the message.
        // jumpToLatestMessages still needs that recorded tail.
        liveTail.bump(agentId, message.seq)

        // Record the transcript landmark before the window can refuse the message.
        // A previousSeq move removes the old landmark before recording the new one.
        // An update to a sequence at or below recordedLiveTail with no landmark clears
        // any stored landmark at that sequence.
        if (message.previousSeq !== 0n) {
          landmarks.remove(agentId, message.previousSeq)
          landmarkLabels?.invalidate(agentId, [message.previousSeq, message.seq])
        }
        const landmark = landmarkOfMessage(message)
        if (landmark !== undefined) {
          landmarks.note(agentId, landmark)
        }
        else if (
          message.seq > 0n
          && (
            message.seq <= recordedLiveTail
            || message.seq <= landmarks.get(agentId).seedMaxSeq
            || landmarks.hasActiveAttempt(agentId)
          )
        ) {
          landmarks.clear(agentId, message.seq)
          landmarkLabels?.invalidate(agentId, [message.seq])
        }

        // Look for a loaded row with this ID before processing the message.
        // A LEAPMUX notification can update or move its existing row during consolidation.
        const page = orderedPages.get(agentId)
        const existingIdx = page?.indexOf(message.id) ?? loadedRows(agentId).findLastIndex(row => row.id === message.id)

        // Refuse a new row that would cross unloaded history.
        // An existing row uses its separate update path instead. See shouldDropBeyondWindow.
        if (existingIdx === -1 && this.shouldDropBeyondWindow(agentId, message, recordedLiveTail, replayCoveredThrough))
          return false
        if (existingIdx === -1 && page?.append(message)) {
          if (spanIdx.index(agentId, message))
            reindexSpans(agentId)
          bumpMessageVersion(agentId)
          return true
        }

        // The shared single-row transition preserves resequences and in-place revisions.
        publishOrderedPage(agentId, page)
        const messages = state.messagesByAgent[agentId] ?? []

        // Select the existing-row or new-row method.
        // inWindow reports whether message.id remains loaded. changed reports an actual window change.
        // An unchanged duplicate requires no message-version increase or automatic-scroll update.
        const { inWindow, changed } = existingIdx !== -1
          ? this.applyExistingMessage(agentId, messages, existingIdx, message, recordedLiveTail)
          : this.insertFreshMessage(agentId, messages, message)

        if (changed) {
          if (existingIdx !== -1)
            landmarkLabels?.invalidate(agentId, [message.seq])
          bumpMessageVersion(agentId)
        }
        return inWindow
      })
    },

    getLastSeq(agentId: string): bigint {
      // The store uses 0n as the empty-window sentinel.
      return lastMessageSeq(loadedRows(agentId)) ?? 0n
    },

    /**
     * Return the row's content version, initially zero. See chatContentVersions.
     * A same-sequence content replacement increases it while retaining the row's ID and proxy.
     * The message context resolver and the classified-entry cache read this value reactively to detect that replacement.
     */
    getMessageContentVersion(id: string): number {
      return contentVersions.get(id)
    },

    /** Keep the content version while a resolver can still render the same payload. */
    retainMessageContentVersion(agentId: string, id: string): () => void {
      contentVersionLeases.set(id, (contentVersionLeases.get(id) ?? 0) + 1)
      let released = false
      return () => {
        if (released)
          return
        released = true
        const remaining = (contentVersionLeases.get(id) ?? 1) - 1
        if (remaining > 0) {
          contentVersionLeases.set(id, remaining)
          return
        }
        contentVersionLeases.delete(id)
        if (!untrack(() => loadedRows(agentId).some(message => message.id === id)))
          contentVersions.forget([id])
      }
    },

    /** Merge one `running_tool` broadcast into its span's live progress. */
    applyToolProgress(agentId: string, update: ToolProgressUpdate) {
      toolProgress.apply(agentId, update)
    },

    /**
     * Return the span's live tool progress, or undefined when no progress exists.
     * ToolRunningBadge reads it through its row context and subscribes independently.
     */
    getToolProgress(agentId: string, identity: MessageSpanIdentity): ToolProgressEntry | undefined {
      return toolProgress.get(agentId, identity)
    },

    /**
     * Remove the span's progress after its result row arrives.
     */
    dropToolProgress(agentId: string, identity: MessageSpanIdentity) {
      toolProgress.drop(agentId, identity)
    },

    /**
     * Remove every live tool-progress entry for the agent.
     * A lifecycle event or lost connection can omit a tool's result row.
     * The frontend then removes its remaining badges.
     */
    clearToolProgress(agentId: string) {
      toolProgress.clearAgent(agentId)
    },

    /** Record the live turn-retry offer that the worker made for the agent. */
    setTurnRetryOffer(agentId: string, offer: TurnRetryOffer) {
      turnRetryOffer.set(agentId, offer)
    },

    setLiveCompaction(agentId: string, value: LiveCompaction) {
      liveCompaction.set(agentId, value)
    },

    getLiveCompaction(agentId: string): LiveCompaction | undefined {
      return liveCompaction.get(agentId)
    },

    clearLiveCompaction(agentId: string) {
      liveCompaction.clear(agentId)
    },

    setPromptSuggestion(agentId: string, value: PromptSuggestion) {
      promptSuggestion.set(agentId, value)
    },

    getPromptSuggestion(agentId: string): PromptSuggestion | undefined {
      return promptSuggestion.get(agentId)
    },

    clearPromptSuggestion(agentId: string) {
      promptSuggestion.clear(agentId)
    },

    /**
     * Return the live turn-retry offer of the agent, or undefined when the
     * worker made none. TurnRetryOfferBanner reads it through its panel props.
     */
    getTurnRetryOffer(agentId: string): TurnRetryOffer | undefined {
      return turnRetryOffer.get(agentId)
    },

    /** Withdraw the live turn-retry offer of the agent. */
    clearTurnRetryOffer(agentId: string) {
      turnRetryOffer.clear(agentId)
    },

    setLoading(loading: boolean) {
      setState('loading', loading)
    },

    /**
     * Cap the window after prepending older history. Keep the oldest
     * `maxCount` messages and flag newer history.
     */
    trimNewestEnd(agentId: string, maxCount: number) {
      const prev = windowOverMessageCap(agentId, maxCount)
      if (!prev)
        return
      const survivors = prev.slice(0, maxCount)
      const dropped = prev.slice(maxCount)
      commitTrim(agentId, survivors, dropped, 'hasMoreNewer')
    },

    /**
     * Cap the window after appending newer history. Keep the newest
     * `maxCount` messages and flag older history.
     */
    trimOldestEnd(agentId: string, maxCount: number) {
      const prev = windowOverMessageCap(agentId, maxCount)
      if (!prev)
        return
      // The slice start is positive because the window length exceeds maxCount.
      const survivors = prev.slice(prev.length - maxCount)
      const droppedOldest = prev.slice(0, prev.length - maxCount)
      commitTrim(agentId, survivors, droppedOldest, 'hasMoreOlder')
    },

    /**
     * Enforce a global message ceiling across all background (non-visible)
     * agents in LRU (oldest-first) order. Visible agents are never trimmed.
     * Pass 1 trims over-cap background agents down to `MAX_BACKGROUND_CHAT_MESSAGES`;
     * Pass 2 trims the oldest background agents further only when the combined
     * count still exceeds `maxTotalMessages`.
     */
    trimBackgroundAgentsToBudget(
      visibleAgentIds: ReadonlySet<string>,
      maxTotalMessages: number,
      lruAgentIds: readonly string[],
    ) {
      const budget = Math.max(0, maxTotalMessages)
      const backgroundIds: string[] = []
      const seen = new Set<string>()
      let totalBackground = 0

      const collectCandidates = (ids: readonly string[]) => {
        for (const agentId of ids) {
          if (visibleAgentIds.has(agentId) || seen.has(agentId))
            continue
          const count = loadedRows(agentId).length
          if (count > 0) {
            seen.add(agentId)
            backgroundIds.push(agentId)
            totalBackground += count
          }
        }
      }
      collectCandidates(lruAgentIds)
      collectCandidates(Object.keys(state.messagesByAgent))

      if (totalBackground <= budget)
        return

      for (const agentId of backgroundIds) {
        if (totalBackground <= budget)
          return
        const count = loadedRows(agentId).length
        if (count <= MAX_BACKGROUND_CHAT_MESSAGES)
          continue
        this.trimOldestEnd(agentId, MAX_BACKGROUND_CHAT_MESSAGES)
        totalBackground -= count - loadedRows(agentId).length
      }

      for (const agentId of backgroundIds) {
        if (totalBackground <= budget)
          return
        const count = loadedRows(agentId).length
        if (count === 0)
          continue
        const target = Math.max(0, count - (totalBackground - budget))
        if (target === 0) {
          resetAgentWindowToCold(agentId)
        }
        else {
          this.trimOldestEnd(agentId, target)
        }
        totalBackground -= count - loadedRows(agentId).length
      }
    },

    /**
     * Trim the oldest rows while protecting the reader's current viewport.
     * minKeepNewest counts the rows from the viewport's top anchor through the tail.
     * The scroll hook calculates it so a normal trim preserves visible rows.
     * Hidden rows have zero height, so three screens of visible content can require many more loaded rows.
     * Use these limits:
     * - At the tail, zero selects LIVE_TAIL_MESSAGE_LIMIT.
     * - Above the tail, a larger count protects the viewport.
     * - RETAINED_MESSAGE_LIMIT remains the maximum even when the viewport needs more rows.
     * At that maximum, the trim can remove visible oldest rows and move the reader's position.
     */
    trimOldestToViewport(agentId: string, minKeepNewest: number) {
      const target = Math.min(
        RETAINED_MESSAGE_LIMIT,
        Math.max(LIVE_TAIL_MESSAGE_LIMIT, minKeepNewest),
      )
      this.trimOldestEnd(agentId, target)
    },

    /**
     * Compare the window tail with the highest observed live sequence, including refused window messages.
     * A has_more=false response does not prove that a broadcast during the fetch also entered the window.
     * Forward paging therefore checks this value before reporting the live tail.
     * The default zero means that no live sequence exists and any non-negative window tail satisfies it.
     */
    caughtUpToLiveTail(agentId: string): boolean {
      return liveTail.caughtUp(agentId, this.getLastSeq(agentId))
    },

    /**
     * Resume WatchEvents after the highest sequence that the client observes.
     * Include live messages that the loaded window refuses.
     * While the reader stays away from the tail, getLastSeq can remain below liveTail.
     * Resuming from that window position would repeat a page that the append guard refuses again.
     * Resume after the recorded live tail instead.
     * loadNewerPage or jumpToLatestMessages later reads the skipped range contiguously when the reader returns.
     */
    getResumeAfterSeq(agentId: string): bigint {
      const lastSeq = this.getLastSeq(agentId)
      const liveSeq = liveTail.get(agentId)
      return liveSeq > lastSeq
        ? liveSeq
        : lastSeq
    },

    /** Get the first sequence in the current window. */
    getFirstSeq(agentId: string): bigint {
      // The store uses zero for an empty window.
      return firstMessageSeq(loadedRows(agentId)) ?? 0n
    },

    hasOlderMessages(agentId: string): boolean {
      return state.hasMoreOlder[agentId] ?? false
    },

    hasNewerMessages(agentId: string): boolean {
      return state.hasMoreNewer[agentId] ?? false
    },

    /**
     * Report a reachable deferred gap after forward fill reaches its maximum attempt count.
     * Continuous reconciliation resumes that fill. It preserves a history window that the user selects without this flag.
     * See tailFillDeferred and resumeDeferredTailFill.
     */
    isTailFillDeferred(agentId: string): boolean {
      return state.tailFillDeferred[agentId] ?? false
    },

    /**
     * Record whether the WatchEvents replay remains active.
     * Subscription sets true and CatchUpComplete sets false.
     * During replay, the append guard uses sequence contiguity instead of the recorded-tail comparison.
     * A frame beyond an unloaded gap stays outside the window and remains available through later paging.
     * This check works even when the worker cannot report its tail.
     */
    setCatchingUp(agentId: string, value: boolean) {
      setState('catchingUp', agentId, value)
    },

    /**
     * Stop visible-buffer fetches when the window comes within one page of its maximum row count.
     * A further page could force a trim on the opposite side and remove the visible buffer or live tail.
     * Use RETAINED_MESSAGE_LIMIT - MESSAGE_PAGE_LIMIT as the threshold.
     * Stopping at the ceiling itself could permit a final page to exceed it before trimNewestEnd sets hasMoreNewer.
     * The one-page margin prevents that final fetch from removing the live tail.
     */
    atWindowCeiling(agentId: string): boolean {
      return loadedRows(agentId).length >= RETAINED_MESSAGE_LIMIT - MESSAGE_PAGE_LIMIT
    },

    isFetchingOlder(agentId: string): boolean {
      return state.fetchingOlder[agentId] ?? false
    },

    isFetchingNewer(agentId: string): boolean {
      return state.fetchingNewer[agentId] ?? false
    },

    isInitialLoadComplete(agentId: string): boolean {
      return state.initialLoadComplete[agentId] ?? false
    },

    getMessageVersion(agentId: string): number {
      return state.messageVersion[agentId] ?? 0
    },
  }

  // Create the paginator after baseStore exists and supply its dependencies explicitly.
  // Wrap each store method so baseStore remains its receiver for calls through this.
  // The paginator supplies closures and adds no receiver dependency of its own.
  const paginator = createHistoryPaginator({
    state,
    setState,
    catchUpAbort,
    runHistoryFetch: historyFetches.runHistoryFetch,
    duringHistoryRead: historyFetches.duringHistoryRead,
    reconcileLoadedPage,
    needsLatestAnchor: hasPendingLatestAnchor,
    completeLatestAnchor: pendingLatestAnchors.remove,
    mergeFetchedMessages,
    applyMessages,
    setLandingRefillPages: landingRefillPages.set,
    liveTail,
    maxLoaded: LIVE_TAIL_MESSAGE_LIMIT,
    maxLoadedCeiling: RETAINED_MESSAGE_LIMIT,
    getFirstSeq: agentId => baseStore.getFirstSeq(agentId),
    getLastSeq: agentId => baseStore.getLastSeq(agentId),
    getLoadedMessages: loadedRows,
    getFirstMessageSeq: agentId => firstMessageSeq(state.messagesByAgent[agentId] ?? []),
    getLastMessageSeq: agentId => lastMessageSeq(state.messagesByAgent[agentId] ?? []),
    caughtUpToLiveTail: agentId => baseStore.caughtUpToLiveTail(agentId),
    getViewportHeight: agentId => visibleViewports.get(agentId)?.height,
    addMessagePage: (agentId, messages) => baseStore.addMessagePage(agentId, messages),
    trimOldestEnd: (agentId, maxCount) => baseStore.trimOldestEnd(agentId, maxCount),
    trimNewestEnd: (agentId, maxCount) => baseStore.trimNewestEnd(agentId, maxCount),
    replaceTodos: todos.replace,
    replaceBackgroundTasks: backgroundTasks.replace,
    replaceGoal: goal.replace,
    markBackgroundTasksLoadFailed: backgroundTasks.markLoadFailed,
  })

  // Expose each composed store directly, including liveTail for recorded-tail reads.
  // Consumers call that store's canonical methods without forwarding aliases.
  // The window core still owns message changes and window rules. It also supplies annotations.
  return Object.assign(baseStore, paginator, {
    forgetAgent,
    retractMessages,
    hasPendingLatestAnchor,
    reconcileAuthoritativeTail,
    liveTail,
    landmarks,
    todos,
    backgroundTasks,
    goal,
    viewportScroll,
    landingRefillPages,
    replayPageLimit(agentId: string): number {
      return landingPageLimit(visibleViewports.get(agentId)?.height)
    },
    reportViewport(agentId: string, height: number, followRequested: boolean) {
      if (Number.isFinite(height) && height > 0)
        visibleViewports.set(agentId, { height, followRequested })
    },
    registerViewportReader(agentId: string, read: () => ViewportHistoryIntent | undefined): () => void {
      viewportReaders.set(agentId, read)
      return () => {
        if (viewportReaders.get(agentId) === read)
          viewportReaders.delete(agentId)
      }
    },
    viewportJumpPending(agentId: string): boolean {
      return viewportReaders.get(agentId)?.() === 'jumping'
    },
    keepsReadingPosition(agentId: string): boolean {
      const intent = viewportReaders.get(agentId)?.()
      if (intent === 'tail' || intent === 'history')
        return intent === 'history'
      const saved = viewportScroll.get(agentId)
      return saved === undefined
        ? visibleViewports.get(agentId)?.followRequested === false
        : !saved.atBottom
    },
    keepHistoryWindow(agentId: string) {
      batch(() => {
        setState('hasMoreNewer', agentId, true)
        setState('tailFillDeferred', agentId, false)
      })
    },
    /**
     * Return reactive timeline data for this agent:
     * - The transcript landmarks.
     * - The complete history range for the current window.
     * resolveRailRange owns the pure range rule. This selector supplies its reactive inputs.
     * Read it inside a memo or JSX to track every supplied input.
     */
    getTimelineData(agentId: string): ChatTimelineData {
      const data = landmarks.get(agentId)
      const messages = loadedRows(agentId)
      const windowFirstSeq = firstMessageSeq(messages)
      const windowLastSeq = lastMessageSeq(messages)
      const { minSeq, maxSeq } = resolveRailRange({
        seededMinSeq: data.minSeq,
        seedMaxSeq: data.seedMaxSeq,
        liveMaxSeq: liveTail.get(agentId),
        windowFirstSeq,
        windowLastSeq,
        hasOlderMessages: state.hasMoreOlder[agentId] ?? false,
      })
      return {
        loaded: data.loaded,
        minSeq,
        maxSeq,
        landmarks: data.landmarks,
      }
    },
    /**
     * Load the agent's transcript landmarks through createLandmarkSeeder.
     * watchSignal ties that request to the current WatchEvents subscription.
     * landmarkSeeder.load owns cancellation and retry rules.
     */
    loadLandmarks: landmarkSeeder.load,
    /**
     * Return the loaded message at seq and up to `count` loaded messages before it,
     * newest last. Returns undefined when `seq` is not loaded, or when fewer than
     * `count` messages precede it in the window while older messages remain.
     */
    getLoadedMessagesEndingAt(agentId: string, seq: bigint, count: number): AgentChatMessage[] | undefined {
      return untrack(() => {
        const messages = loadedRows(agentId)
        const idx = lowerBoundBySeq(messages, seq)
        if (messages[idx]?.seq !== seq)
          return undefined
        const neededBefore = Math.max(0, count)
        if (idx < neededBefore && (state.hasMoreOlder[agentId] ?? false))
          return undefined
        const start = Math.max(0, idx - neededBefore)
        return messages.slice(start, idx + 1)
      })
    },
    /**
     * Return the loaded message at seq, or undefined when it stays outside the window.
     * The scroll-rail hover preview can extract it without a fetch.
     * untrack prevents this lookup from adding message subscriptions to a reactive caller.
     * The image-tab resolver can reach it synchronously before its first await, so an imperative-call convention alone is insufficient.
     */
    getLoadedMessageBySeq(agentId: string, seq: bigint): AgentChatMessage | undefined {
      return untrack(() => {
        const messages = loadedRows(agentId)
        // Binary-search the window because its rows have unique ascending sequences.
        // A missing mark message requires no scan through every loaded row.
        const idx = lowerBoundBySeq(messages, seq)
        const hit = messages[idx]
        return hit?.seq === seq
          ? hit
          : undefined
      })
    },
    /** Lightweight revision read for a loaded message without running provider rendering resolution. */
    getLoadedMessageRevision(agentId: string, seq: bigint): MessageRevision | undefined {
      return untrack(() => {
        const hit = this.getLoadedMessageBySeq(agentId, seq)
        if (hit === undefined)
          return undefined
        return {
          id: hit.id,
          seq: hit.seq,
          contentVersion: contentVersions.get(hit.id),
          supplementalRevision: hit.supplementalRevision,
        }
      })
    },
    /**
     * Retain the viewport position for the next mount of this agent's live chat window.
     * A tile change or workspace switch can recreate ChatView over that same store.
     * Agent close calls forgetAgent before ChatView saves its position during unmount.
     * An unconditional save could recreate state for the removed agent.
     * Require this store's initialLoadComplete flag, which forgetAgent removes.
     * A tab can outlive the particular chat window that supplied the position, so tab existence does not establish this condition.
     */
    saveViewportScrollForRemount(agentId: string, scroll: SavedViewportScroll) {
      if (state.initialLoadComplete[agentId])
        viewportScroll.set(agentId, scroll)
    },
  })
}
