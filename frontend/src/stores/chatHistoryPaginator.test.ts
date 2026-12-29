import type { ChatStoreState } from './chat.store'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { createStore } from 'solid-js/store'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { CATCH_UP_GAP_LIMIT } from '~/generated/contracts/chat-history'
import { deferred } from '~/test-support/async'

// listAgentMessages is the only external dependency; hoist the mock so the factory
// can reference it (vi.mock is hoisted above imports).
const { listAgentMessages } = vi.hoisted(() => ({
  listAgentMessages: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAgentMessages,
  },
}))

const { createHistoryFetchRunner, createHistoryPaginator, landingPageLimit, linkWatchSignal } = await import('./chatHistoryPaginator')
const { ListAgentMessagesResponseSchema, MessagePageAnchor, MessageSource } = await import('~/generated/proto/leapmux/v1/agent_pb')

// The harness's cap/ceiling, distinct so an assertion can prove WHICH was used. The
// production wiring passes LIVE_TAIL_MESSAGE_LIMIT / RETAINED_MESSAGE_LIMIT.
const BASE = 150
const CEILING = 1200

function makeMsg(seq: bigint, id?: string): AgentChatMessage {
  return { seq, id: id ?? `m${seq}`, source: MessageSource.AGENT } as AgentChatMessage
}

function page(messages: AgentChatMessage[], hasMore: boolean, latestSeq?: bigint) {
  return {
    messages,
    hasMore,
    latestSeq,
  }
}

function harness(init: {
  messages: AgentChatMessage[]
  hasMoreOlder?: boolean
  hasMoreNewer?: boolean
  caughtUp?: () => boolean
  liveGet?: () => bigint
  viewportHeight?: number
}) {
  const [state, setState] = createStore<ChatStoreState>({
    messagesByAgent: { a: init.messages },
    loading: false,
    hasMoreOlder: { a: init.hasMoreOlder ?? true },
    hasMoreNewer: { a: init.hasMoreNewer ?? false },
    tailFillDeferred: {},
    catchingUp: {},
    fetchingOlder: {},
    fetchingNewer: {},
    initialLoadComplete: {},
    messageVersion: {},
  })

  const trimNewestEnd = vi.fn()
  const trimOldestEnd = vi.fn()
  const addMessage = vi.fn((agentId: string, msg: AgentChatMessage) => {
    setState('messagesByAgent', agentId, prev => [
      ...(prev ?? []),
      msg,
    ])
  })
  const mergeFetchedMessages = vi.fn(
    (agentId: string, fetched: AgentChatMessage[], side: 'older' | 'newer') => {
      setState('messagesByAgent', agentId, prev =>
        side === 'older'
          ? [
              ...fetched,
              ...(prev ?? []),
            ]
          : [
              ...(prev ?? []),
              ...fetched,
            ])
    },
  )

  const serverRows = (agentId: string) => state.messagesByAgent[agentId] ?? []
  const firstServer = (agentId: string) => serverRows(agentId)[0]?.seq
  const lastServer = (agentId: string) => serverRows(agentId).at(-1)?.seq

  const settleToWindow = vi.fn()
  const resetToEmptyIfStale = vi.fn()
  let recordedLiveTail = init.liveGet?.() ?? 0n
  const bumpLiveTail = vi.fn((_agentId: string, seq: bigint) => {
    if (seq > recordedLiveTail)
      recordedLiveTail = seq
  })
  const caughtUpToLiveTail = init.caughtUp
    ?? ((agentId: string) => (lastServer(agentId) ?? 0n) >= recordedLiveTail)
  const applyMessages = vi.fn()
  const setLandingRefillPages = vi.fn()
  const replaceTodos = vi.fn()
  const replaceBackgroundTasks = vi.fn()
  const markBackgroundTasksLoadFailed = vi.fn()
  const replaceGoal = vi.fn()

  // The store's wiring: one runner and one catch-up map, which the runner and the
  // paginator share.
  const catchUpAbort = new Map<string, AbortController>()
  const historyFetches = createHistoryFetchRunner({ setState, catchUpAbort })
  const paginator = createHistoryPaginator({
    state,
    setState,
    catchUpAbort,
    runHistoryFetch: historyFetches.runHistoryFetch,
    duringHistoryRead: historyFetches.duringHistoryRead,
    reconcileLoadedPage: vi.fn(),
    needsLatestAnchor: () => false,
    completeLatestAnchor: () => undefined,
    mergeFetchedMessages,
    applyMessages,
    setLandingRefillPages,
    liveTail: {
      get: init.liveGet ?? (() => recordedLiveTail),
      bump: bumpLiveTail,
      caughtUp: () => true,
      settleToWindow,
      resetToEmptyIfStale,
    } as never,
    maxLoaded: BASE,
    maxLoadedCeiling: CEILING,
    getFirstSeq: agentId => firstServer(agentId) ?? 0n,
    getLastSeq: agentId => lastServer(agentId) ?? 0n,
    getLoadedMessages: agentId => state.messagesByAgent[agentId] ?? [],
    getFirstMessageSeq: firstServer,
    getLastMessageSeq: lastServer,
    caughtUpToLiveTail,
    getViewportHeight: () => init.viewportHeight,
    addMessagePage: (agentId, messages) => {
      for (const message of messages)
        addMessage(agentId, message)
    },
    trimOldestEnd,
    trimNewestEnd,
    replaceTodos,
    replaceBackgroundTasks,
    markBackgroundTasksLoadFailed,
    replaceGoal,
  })

  return {
    state,
    setState,
    catchUpAbort,
    historyFetches,
    paginator,
    trimNewestEnd,
    trimOldestEnd,
    addMessage,
    applyMessages,
    setLandingRefillPages,
    settleToWindow,
    resetToEmptyIfStale,
    bumpLiveTail,
    caughtUpToLiveTail,
    getRecordedLiveTail: () => recordedLiveTail,
    replaceTodos,
    replaceBackgroundTasks,
    markBackgroundTasksLoadFailed,
    replaceGoal,
  }
}

describe('chatHistoryPaginator', () => {
  beforeEach(() => {
    listAgentMessages.mockReset()
  })

  it('supersedes both the watch page and a pending fallback on explicit navigation', async () => {
    const h = harness({ messages: [] })
    const held = deferred<ReturnType<typeof page>>()
    listAgentMessages.mockReturnValueOnce(held.promise).mockResolvedValueOnce(page([makeMsg(1n)], false, 1n))
    const effects = { allowProjection: () => true, onRow: vi.fn() }
    const { signal } = new AbortController()
    const replay = h.paginator.beginInitialReplay('w', 'a', signal, effects)
    h.paginator.cancelInitialReplay('a', signal)
    const recovery = h.paginator.loadInitialMessages('w', 'a', signal, effects)
    expect(h.paginator.acceptInitialPage('a', signal, create(ListAgentMessagesResponseSchema))).toBe(false)
    await h.paginator.jumpToOldestMessages('w', 'a')
    held.resolve(page([makeMsg(9n)], false, 9n))
    await Promise.all([replay, recovery])
    expect(effects.onRow).not.toHaveBeenCalled()
    expect(h.applyMessages).toHaveBeenCalledOnce()
    expect(h.applyMessages.mock.calls[0]?.[1]).toEqual([makeMsg(1n)])
  })

  describe('landingPageLimit', () => {
    it.each([
      [undefined, 16],
      [0, 16],
      [-1, 16],
      [Number.POSITIVE_INFINITY, 16],
      [320, 8],
      [1152, 24],
      [5000, 50],
    ])('uses %s pixels to select %s rows', (height, limit) => {
      expect(landingPageLimit(height)).toBe(limit)
    })

    it.each([1, 12])('applies a contract page cap of %s to every estimate', (limit) => {
      expect(landingPageLimit(undefined, limit)).toBe(limit)
      expect(landingPageLimit(-1, limit)).toBe(limit)
      expect(landingPageLimit(5000, limit)).toBe(limit)
    })
  })

  describe('catchUpToTail is viewport-aware', () => {
    it('caps the oldest end to the CEILING (not the base), preserving a scrolled-up buffer', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
      })
      listAgentMessages.mockResolvedValue(page([
        makeMsg(2n),
      ], false))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      expect(h.trimOldestEnd).toHaveBeenCalledWith('a', CEILING)
      expect(h.trimOldestEnd).not.toHaveBeenCalledWith('a', BASE)
    })
  })

  describe('catchUpToTail settles a stranded live tail when the server is drained', () => {
    it('clamps the recorded tail to the window when an empty page leaves it short (no re-issue wedge)', async () => {
      // The reader is at the tail (hasMoreNewer false) but the recorded live tail (5)
      // sits ahead of the loaded window (1) -- a tail row deleted with an indeterminate
      // broadcast that couldn't lower the high-water. The server has nothing more, so
      // the loop drains to an empty page; without a settle, caughtUp never resolves and
      // the continuous reconcile re-fires this empty fetch forever.
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
        caughtUp: () => false,
        liveGet: () => 5n,
      })
      listAgentMessages.mockResolvedValue(page([], false))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      expect(h.settleToWindow).toHaveBeenCalledWith('a', 5n, 1n)
      expect(h.resetToEmptyIfStale).not.toHaveBeenCalled()
    })

    it('resets to empty when the whole window emptied (server has nothing)', async () => {
      // No server rows remain (the entire history was deleted) yet the recorded tail is
      // still positive: settleToWindow refuses an empty window, so an empty window must
      // route to resetToEmptyIfStale instead.
      const h = harness({
        messages: [],
        hasMoreNewer: false,
        caughtUp: () => false,
        liveGet: () => 5n,
      })
      listAgentMessages.mockResolvedValue(page([], false))

      await h.paginator.catchUpToTail('w', 'a', 0n)

      expect(h.resetToEmptyIfStale).toHaveBeenCalledWith('a', 5n)
      expect(h.settleToWindow).not.toHaveBeenCalled()
    })

    it('does NOT settle when the drain caught up (recorded tail reached)', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
        caughtUp: () => true,
        liveGet: () => 1n,
      })
      listAgentMessages.mockResolvedValue(page([], false))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      expect(h.settleToWindow).not.toHaveBeenCalled()
      expect(h.resetToEmptyIfStale).not.toHaveBeenCalled()
    })
  })

  describe('catchUpToTail re-anchors an over-limit gap', () => {
    it('stops after one page, records the live tail, and skips the stale-tail clamp', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
      })
      const latestSeq = 2n + CATCH_UP_GAP_LIMIT + 1n
      listAgentMessages
        .mockResolvedValueOnce(page([
          makeMsg(2n),
        ], true, latestSeq))
        .mockResolvedValueOnce(page([
          makeMsg(3n),
        ], false, latestSeq))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      // Load-bearing: exactly one page fetched (the over-limit stop), the tail
      // recorded from resp.latestSeq, and the stale-tail clamp skipped so the
      // scheduler still sees the gap it must re-anchor.
      expect(listAgentMessages).toHaveBeenCalledTimes(1)
      expect(h.addMessage).not.toHaveBeenCalled()
      expect(h.bumpLiveTail).toHaveBeenCalledWith('a', latestSeq)
      expect(h.settleToWindow).not.toHaveBeenCalled()
      expect(h.resetToEmptyIfStale).not.toHaveBeenCalled()
    })

    it('drains a gap at the inclusive limit and finishes at the recorded tail', async () => {
      const latestSeq = 1n + CATCH_UP_GAP_LIMIT
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
      })
      listAgentMessages
        .mockResolvedValueOnce(page([
          makeMsg(2n),
        ], true, latestSeq))
        .mockResolvedValueOnce(page([
          makeMsg(latestSeq),
        ], false, latestSeq))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      expect(listAgentMessages).toHaveBeenCalledTimes(2)
      expect(h.getRecordedLiveTail()).toBe(latestSeq)
      expect(h.state.messagesByAgent.a?.at(-1)?.seq).toBe(latestSeq)
      expect(h.caughtUpToLiveTail('a')).toBe(true)
      expect(h.settleToWindow).not.toHaveBeenCalled()
      expect(h.resetToEmptyIfStale).not.toHaveBeenCalled()
    })

    it('drains by hasMore when latestSeq is absent', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
      })
      listAgentMessages
        .mockResolvedValueOnce(page([
          makeMsg(2n),
        ], true))
        .mockResolvedValueOnce(page([
          makeMsg(3n),
        ], false))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      expect(listAgentMessages).toHaveBeenCalledTimes(2)
      expect(h.bumpLiveTail).not.toHaveBeenCalled()
    })

    it('leaves evidence of more history after two pages with no reported tail', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
      })
      listAgentMessages
        .mockResolvedValueOnce(page([
          makeMsg(2n),
        ], true))
        .mockResolvedValueOnce(page([
          makeMsg(3n),
        ], true))
        .mockResolvedValueOnce(page([
          makeMsg(4n),
        ], false))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      expect(listAgentMessages).toHaveBeenCalledTimes(2)
      expect(h.state.messagesByAgent.a?.at(-1)?.seq).toBe(3n)
      expect(h.state.hasMoreNewer.a).toBe(true)
      expect(h.state.tailFillDeferred.a).toBe(true)
    })

    it('does not lower a live tail that a broadcast raised above the page tail', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
      })
      h.bumpLiveTail('a', 300n)
      listAgentMessages.mockResolvedValue(page([
        makeMsg(2n),
      ], false, 200n))

      await h.paginator.catchUpToTail('w', 'a', 1n)

      expect(h.bumpLiveTail).toHaveBeenLastCalledWith('a', 200n)
      expect(h.getRecordedLiveTail()).toBe(300n)
    })
  })

  it.each([
    { anchor: MessagePageAnchor.LATEST, jump: 'jumpToLatestMessages' },
    { anchor: MessagePageAnchor.OLDEST, jump: 'jumpToOldestMessages' },
  ] as const)('loads at most 16 rows for $jump', async ({ anchor, jump }) => {
    const row = makeMsg(1n)
    const h = harness({
      messages: [row],
    })
    listAgentMessages.mockResolvedValue(page([row], true))

    await expect(h.paginator[jump]('w', 'a')).resolves.toBe(true)

    expect(h.setLandingRefillPages).toHaveBeenCalledExactlyOnceWith('a', 1)
    expect(listAgentMessages).toHaveBeenCalledExactlyOnceWith(
      'w',
      { agentId: 'a', anchor, limit: 16 },
      {
        signal: expect.any(AbortSignal),
      },
    )
  })

  describe('jumpToLatestMessages ties its re-anchor fetch to the watch signal', () => {
    it('does NOT apply the latest page when the watch signal aborts mid-fetch (workspace switch)', async () => {
      // The empty-window re-anchor fires for a backgrounded agent; the user switches
      // workspaces mid-fetch, aborting the WatchEvents subscription. The fetch must
      // discard its result rather than write a LATEST page into the navigated-away
      // agent's window (the leak this signal threading closes).
      const h = harness({
        messages: [],
        hasMoreNewer: false,
        caughtUp: () => false,
        liveGet: () => 5n,
      })
      const watch = new AbortController()
      listAgentMessages.mockImplementation(async () => {
        watch.abort() // the subscription tore down while the request was in flight
        return page([
          makeMsg(10n),
        ], false)
      })

      await h.paginator.jumpToLatestMessages('w', 'a', watch.signal)

      expect(h.applyMessages).not.toHaveBeenCalled()
    })

    it('applies the latest page on a normal re-anchor (no watch abort)', async () => {
      const h = harness({
        messages: [],
        hasMoreNewer: false,
        caughtUp: () => true,
        liveGet: () => 0n,
      })
      listAgentMessages.mockResolvedValue(page([
        makeMsg(10n),
      ], false))

      await h.paginator.jumpToLatestMessages('w', 'a', new AbortController().signal)

      expect(h.applyMessages).toHaveBeenCalledWith('a', [
        makeMsg(10n),
      ], false)
    })

    it('frees the fetch flag when its abort signal ends it with no superseding fetch', async () => {
      // The reader abandons the jump, and no other history fetch starts. This fetch still
      // owns the flag, so it must clear the flag. Otherwise loadNewerPage, which returns
      // while the flag is set, loads no page until an unrelated history fetch resets it.
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      // A request that ends only when its signal aborts, as a request over a slow channel does.
      listAgentMessages.mockImplementation((_w: string, _req: unknown, options?: { signal?: AbortSignal }) =>
        new Promise((_resolve, reject) => {
          options?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
        }))
      const reader = new AbortController()

      const jump = h.paginator.jumpToLatestMessages('w', 'a', reader.signal)
      expect(h.state.fetchingNewer.a).toBe(true)
      reader.abort()

      await expect(jump).resolves.toBe(false)
      expect(h.state.fetchingNewer.a).toBe(false)
      expect(h.applyMessages).not.toHaveBeenCalled()
    })
  })

  describe('jumpToMessagesAroundSeq centers the window on a seq', () => {
    // Route the two parallel fetches by anchor so a test can return distinct
    // before/after pages and assert the cursor values.
    function routeByAnchor(before: ReturnType<typeof page>, after: ReturnType<typeof page>) {
      listAgentMessages.mockImplementation(async (_w: string, req: { anchor: number }) =>
        req.anchor === MessagePageAnchor.BEFORE
          ? before
          : after)
    }

    it('preserves the transcript window when the exact source message is missing', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
      })
      routeByAnchor(page([
        makeMsg(4n),
      ], false), page([
        makeMsg(6n),
      ], false))

      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n, undefined, 'source-message')).resolves.toBe(false)

      expect(h.applyMessages).not.toHaveBeenCalled()
    })

    it('requires the original message ID as well as the source sequence', async () => {
      const h = harness({ messages: [] })
      const replacement = makeMsg(5n, 'different-message')
      routeByAnchor(page([replacement], false), page([], false))
      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n, undefined, 'source-message')).resolves.toBe(false)
      expect(h.applyMessages).not.toHaveBeenCalled()

      const original = makeMsg(5n, 'source-message')
      routeByAnchor(page([original], false), page([], false))
      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n, undefined, 'source-message')).resolves.toBe(true)
      expect(h.applyMessages).toHaveBeenCalledExactlyOnceWith('a', [original], false)
    })

    it('keeps the newer copy of an id that moved across the seek cursor', async () => {
      const h = harness({
        messages: [],
        caughtUp: () => true,
      })
      const previous = makeMsg(4n, 'notification')
      const current = makeMsg(7n, 'notification')
      routeByAnchor(page([previous], true), page([current], false))

      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n)).resolves.toBe(true)

      expect(h.applyMessages).toHaveBeenCalledExactlyOnceWith('a', [current], true)
    })

    it('keeps the seek when retraction removes both landing pages', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      const survivorBefore = makeMsg(4n)
      const survivorAfter = makeMsg(8n)
      listAgentMessages
        .mockResolvedValueOnce(page([
          makeMsg(5n),
        ], true))
        .mockResolvedValueOnce(page([
          makeMsg(6n),
        ], true))
        .mockImplementation(async (_worker, request) => request.anchor === MessagePageAnchor.BEFORE
          ? page([survivorBefore], false)
          : page([survivorAfter], false))

      const seek = h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n)
      expect(listAgentMessages).toHaveBeenCalledTimes(2)
      h.historyFetches.noteRetractions('a', new Set([5n, 6n]))

      await expect(seek).resolves.toBe(true)
      expect(h.applyMessages).toHaveBeenCalledExactlyOnceWith('a', [survivorBefore, survivorAfter], false)
      expect(h.resetToEmptyIfStale).not.toHaveBeenCalled()
    })

    it('releases the sibling seek request when its other page fails', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
      })
      const failure = new Error('Could not read the older seek page.')
      let newerSignal: AbortSignal | undefined
      listAgentMessages.mockImplementation((_worker, request, options) => {
        if (request.anchor === MessagePageAnchor.BEFORE)
          return Promise.reject(failure)
        newerSignal = options.signal
        return new Promise(() => {})
      })

      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 8n)).rejects.toBe(failure)
      expect(newerSignal?.aborted).toBe(true)
      expect(h.applyMessages).not.toHaveBeenCalled()
    })

    it('uses the taller viewport while keeping the seek to two requests', async () => {
      const h = harness({ messages: [], viewportHeight: 5000 })
      routeByAnchor(page([], false), page([], false))

      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 10n)).resolves.toBe(true)

      expect(listAgentMessages.mock.calls.map(([, request]) => [request.anchor, request.limit])).toEqual([
        [MessagePageAnchor.BEFORE, 25],
        [MessagePageAnchor.AFTER, 50],
      ])
      expect(h.setLandingRefillPages).toHaveBeenCalledExactlyOnceWith('a', 0)
    })

    it('fetches BEFORE seq+1 and AFTER seq, applies the concatenated window, and sets flags', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      routeByAnchor(
        page([
          makeMsg(4n),
          makeMsg(5n),
        ], true), // more older history exists
        page([
          makeMsg(6n),
          makeMsg(7n),
        ], false),
      )

      // The jump reports that its page replaced the window.
      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n)).resolves.toBe(true)

      // Cursor values: BEFORE is exclusive at seq+1 (includes the target), AFTER at seq.
      expect(listAgentMessages).toHaveBeenCalledWith('w', expect.objectContaining({ anchor: MessagePageAnchor.BEFORE, cursorSeq: 6n, limit: 8 }), expect.anything())
      expect(listAgentMessages).toHaveBeenCalledWith('w', expect.objectContaining({ anchor: MessagePageAnchor.AFTER, cursorSeq: 5n, limit: 16 }), expect.anything())
      // One window swap with the disjoint, ascending concatenation; hasMoreOlder from before.
      expect(h.applyMessages).toHaveBeenCalledWith('a', [
        makeMsg(4n),
        makeMsg(5n),
        makeMsg(6n),
        makeMsg(7n),
      ], true)
      // after.hasMore=false and caughtUp -> no newer.
      expect(h.state.hasMoreNewer.a).toBe(false)
    })

    it('does not overflow the BEFORE cursor when seeking the maximum int64 seq', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      const maxInt64Seq = 9223372036854775807n
      listAgentMessages.mockImplementation(async (_w: string, req: { anchor: number }) =>
        req.anchor === MessagePageAnchor.LATEST
          ? page([
              makeMsg(maxInt64Seq),
            ], true)
          : page([], false))

      await h.paginator.jumpToMessagesAroundSeq('w', 'a', maxInt64Seq)

      expect(listAgentMessages).toHaveBeenCalledExactlyOnceWith('w', expect.objectContaining({
        anchor: MessagePageAnchor.LATEST,
        limit: 16,
      }), expect.anything())
      expect(listAgentMessages).not.toHaveBeenCalledWith('w', expect.objectContaining({
        cursorSeq: maxInt64Seq + 1n,
      }), expect.anything())
      expect(h.applyMessages).toHaveBeenCalledWith('a', [
        makeMsg(maxInt64Seq),
      ], true)
      expect(h.state.hasMoreNewer.a).toBe(false)
    })

    it('keeps hasMoreNewer set when a live message bumped the tail during the fetch (!caughtUp)', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => false,
      })
      routeByAnchor(page([
        makeMsg(5n),
      ], false), page([
        makeMsg(6n),
      ], false))

      await h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n)

      // after.hasMore=false, but !caughtUpToLiveTail forces hasMoreNewer true.
      expect(h.state.hasMoreNewer.a).toBe(true)
    })

    it('lands on the surviving newest rows when the target seq is in a deleted prefix', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      // BEFORE empty (nothing at-or-below the deleted target), AFTER has survivors.
      routeByAnchor(page([], false), page([
        makeMsg(8n),
        makeMsg(9n),
      ], false))

      await h.paginator.jumpToMessagesAroundSeq('w', 'a', 3n)

      // hasMoreOlder from before.hasMore=false (nothing older survives).
      expect(h.applyMessages).toHaveBeenCalledWith('a', [
        makeMsg(8n),
        makeMsg(9n),
      ], false)
    })

    it('carries the watch signal to BOTH page requests, so a caller can abort the round trip', async () => {
      // The seek that asked for this page can give up mid-flight (the rail's scrub moves on).
      // Suppressing its landing is not enough: the fetch would still arrive and SWAP THE
      // WINDOW, leaving the reader's own scroll position over a window centred somewhere they
      // abandoned. The signal has to reach the transport.
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      const watch = new AbortController()
      // Hold both pages in flight, so the abort lands while the requests are still open --
      // which is the only moment aborting them means anything.
      let releaseBefore: (() => void) | undefined
      listAgentMessages.mockImplementation((_w: string, req: { anchor: number }) =>
        req.anchor === MessagePageAnchor.BEFORE
          ? new Promise((resolve) => {
              releaseBefore = () => resolve(page([
                makeMsg(5n),
              ], false))
            })
          : Promise.resolve(page([
              makeMsg(6n),
            ], false)))

      const jump = h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n, watch.signal)
      await Promise.resolve()

      const signals = listAgentMessages.mock.calls.map((call: unknown[]) => (call[2] as { signal?: AbortSignal } | undefined)?.signal)
      expect(signals).toHaveLength(2)
      expect(signals.every((sig?: AbortSignal) => sig !== undefined)).toBe(true)
      expect(signals.some((sig?: AbortSignal) => sig?.aborted === true)).toBe(false)

      // The caller gives up: every request it opened is aborted, not merely ignored.
      watch.abort()
      expect(signals.every((sig?: AbortSignal) => sig?.aborted === true)).toBe(true)

      releaseBefore?.()
      await expect(jump).resolves.toBe(false)
      expect(h.applyMessages).not.toHaveBeenCalled() // and nothing swaps the window afterwards
    })

    it('leaves the window untouched when the fetch rejects because it was aborted', async () => {
      // An abort is how this fetch is designed to end early, so it must not read as a failure
      // and must not disturb the window the reader is looking at.
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      const watch = new AbortController()
      listAgentMessages.mockImplementation(async () => {
        watch.abort()
        throw new DOMException('aborted', 'AbortError')
      })

      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n, watch.signal)).resolves.toBe(false)
      expect(h.applyMessages).not.toHaveBeenCalled()
    })

    it('empties the window and resets a stale tail when the history vanished around the seq', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        caughtUp: () => true,
      })
      routeByAnchor(page([], false), page([], false))

      // The empty window replaced the window also, so the jump reports it as applied.
      await expect(h.paginator.jumpToMessagesAroundSeq('w', 'a', 5n)).resolves.toBe(true)

      expect(h.applyMessages).toHaveBeenCalledWith('a', [], false)
      expect(h.resetToEmptyIfStale).toHaveBeenCalledWith('a', expect.anything())
    })
  })

  describe('catchUpToTail is idempotent under the continuous reconcile effect', () => {
    it('skips a re-kick while a catch-up is already draining the agent (no RPC thrash)', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
      })
      // The first page hangs so the catch-up stays in flight; the second kick (what the
      // reconcile effect fires on every window/live-tail mutation) must no-op rather than
      // abort and re-issue the in-flight page.
      let resolveFirst!: (v: ReturnType<typeof page>) => void
      listAgentMessages.mockReturnValueOnce(new Promise<ReturnType<typeof page>>((r) => {
        resolveFirst = r
      }))

      const first = h.paginator.catchUpToTail('w', 'a', 1n)
      await h.paginator.catchUpToTail('w', 'a', 1n) // re-kick: guarded, returns at once

      expect(listAgentMessages).toHaveBeenCalledTimes(1)

      // Let the first drain (one page, no more) and confirm the slot is released so a
      // LATER kick (a genuinely new lag) can run again.
      resolveFirst(page([
        makeMsg(2n),
      ], false))
      await first
      listAgentMessages.mockResolvedValue(page([
        makeMsg(3n),
      ], false))
      await h.paginator.catchUpToTail('w', 'a', 2n)
      expect(listAgentMessages).toHaveBeenCalledTimes(2)
    })
  })

  describe('exhaustion-forced deferred tail fill', () => {
    it('advances over a fully retracted forward page while more rows exist', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        liveGet: () => 9n,
      })
      listAgentMessages
        .mockResolvedValueOnce(page([
          makeMsg(2n),
          makeMsg(4n),
        ], true, 9n))
        .mockResolvedValueOnce(page([
          makeMsg(9n),
        ], false, 9n))

      const fill = h.paginator.forwardFillToLiveTail('w', 'a', new AbortController().signal, 9n)
      expect(listAgentMessages).toHaveBeenCalledTimes(1)
      h.historyFetches.noteRetractions('a', new Set([2n, 4n]))
      await fill

      expect(listAgentMessages.mock.calls.map(([, request]) => request.cursorSeq)).toEqual([1n, 4n])
      expect(h.state.messagesByAgent.a?.map(message => message.seq)).toEqual([1n, 9n])
      expect(h.state.hasMoreNewer.a).toBe(false)
      expect(h.state.tailFillDeferred.a).toBe(false)
    })

    it('marks the gap deferred (not a settled wall) when a storm outruns the bounded fill', async () => {
      // caughtUpToLiveTail never settles (a sustained broadcast storm) while every round
      // still advances the window, so the bounded fill runs out of attempts and PARKS:
      // hasMoreNewer is re-flagged AND the gap is tagged exhaustion-forced so the
      // reconcile resumes it (rather than stranding a following reader behind the affordance).
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
        caughtUp: () => false,
      })
      let next = 2n
      listAgentMessages.mockImplementation(() => {
        const m = makeMsg(next)
        next += 1n
        return Promise.resolve(page([m], false)) // server tail reached, but live tail moved on
      })
      await h.paginator.forwardFillToLiveTail('w', 'a', new AbortController().signal, 0n)
      expect(h.state.hasMoreNewer.a).toBe(true)
      expect(h.state.tailFillDeferred.a).toBe(true)
    })

    it('makes resumeDeferredTailFill a no-op when no deferral is armed', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
      })
      await h.paginator.resumeDeferredTailFill('w', 'a')
      expect(listAgentMessages).not.toHaveBeenCalled()
    })

    it('a fresh fill that is already caught up clears a prior deferral', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: true,
      }) // caughtUp default true
      h.setState('tailFillDeferred', 'a', true)
      await h.paginator.forwardFillToLiveTail('w', 'a', new AbortController().signal, 0n)
      // Entry clears it; caught up so the exhaustion branch never re-arms it.
      expect(h.state.tailFillDeferred.a).toBe(false)
    })

    it('resumes a parked fill in resumeDeferredTailFill and clears the deferral once the storm subsides', async () => {
      let caught = false
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
        caughtUp: () => caught,
      })
      let next = 2n
      listAgentMessages.mockImplementation(() => {
        const m = makeMsg(next)
        next += 1n
        return Promise.resolve(page([m], false))
      })
      // The storm parks the fill.
      await h.paginator.forwardFillToLiveTail('w', 'a', new AbortController().signal, 0n)
      expect(h.state.tailFillDeferred.a).toBe(true)
      // The storm subsides (caught up now): the reconcile-driven resume clears the deferral.
      caught = true
      await h.paginator.resumeDeferredTailFill('w', 'a')
      expect(h.state.tailFillDeferred.a).toBe(false)
    })
  })

  describe('catchUpToTail frees the single-flight slot at abort time', () => {
    it('lets a re-kick run instead of dropping it when a prior loop was aborted mid-await', async () => {
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
        caughtUp: () => false,
        liveGet: () => 9n,
      })
      const watch = new AbortController()
      let resolveFirst: (v: ReturnType<typeof page>) => void = () => {}
      listAgentMessages.mockReturnValueOnce(new Promise((r) => {
        resolveFirst = r
      }))
      const first = h.paginator.catchUpToTail('w', 'a', 1n, watch.signal)
      await Promise.resolve() // let the first loop reach its hung await
      watch.abort() // teardown aborts it; the slot must free NOW, not at resume
      listAgentMessages.mockResolvedValue(page([
        makeMsg(2n),
      ], false))
      await h.paginator.catchUpToTail('w', 'a', 1n) // re-kick
      expect(listAgentMessages).toHaveBeenCalledTimes(2) // would be 1 if the slot were still held
      resolveFirst(page([], false))
      await first
    })

    it('an aborted loop resuming late does NOT clobber a superseding loop\'s single-flight slot', async () => {
      // The abort listener frees the slot INSTANTLY on abort, so a re-kick can start a new
      // (superseding) loop while the aborted one is still suspended on its signal-less RPC.
      // When that aborted loop finally resumes into its `finally`, it must NOT delete the
      // superseding loop's slot -- else the next reconcile tick passes the single-flight guard,
      // starts a THIRD loop, and aborts the superseding loop's in-flight page (RPC thrash).
      const h = harness({
        messages: [
          makeMsg(1n),
        ],
        hasMoreNewer: false,
        caughtUp: () => false,
        liveGet: () => 9n,
      })
      const watch = new AbortController()
      let resolveFirst: (v: ReturnType<typeof page>) => void = () => {}
      let resolveSecond: (v: ReturnType<typeof page>) => void = () => {}
      listAgentMessages
        .mockReturnValueOnce(new Promise((r) => { resolveFirst = r })) // loop 1 hangs
        .mockReturnValueOnce(new Promise((r) => { resolveSecond = r })) // loop 2 (superseding) hangs

      const first = h.paginator.catchUpToTail('w', 'a', 1n, watch.signal)
      await Promise.resolve()
      watch.abort() // aborts loop 1; the abort listener frees the slot immediately
      const second = h.paginator.catchUpToTail('w', 'a', 1n) // superseding loop 2 claims the freed slot
      await Promise.resolve()
      expect(listAgentMessages).toHaveBeenCalledTimes(2)

      // Loop 1's aborted RPC resolves LATE; its finally must leave loop 2's slot intact.
      resolveFirst(page([], false))
      await first

      // A reconcile re-kick while loop 2 is still draining: guarded OFF iff its slot survived.
      await h.paginator.catchUpToTail('w', 'a', 1n)
      expect(listAgentMessages).toHaveBeenCalledTimes(2) // 3 if loop 1 clobbered loop 2's slot

      resolveSecond(page([], false))
      await second
    })
  })
})

describe('linkWatchSignal', () => {
  it('aborts the controller immediately when the watch signal is already aborted', () => {
    const watch = new AbortController()
    watch.abort()
    const controller = new AbortController()
    linkWatchSignal(controller, watch.signal)
    expect(controller.signal.aborted).toBe(true)
  })

  it('aborts the controller when the watch signal fires later', () => {
    const watch = new AbortController()
    const controller = new AbortController()
    linkWatchSignal(controller, watch.signal)
    expect(controller.signal.aborted).toBe(false)
    watch.abort()
    expect(controller.signal.aborted).toBe(true)
  })

  it('removes its watch-signal listener once the controller is aborted (no per-fetch leak)', () => {
    const watch = new AbortController()
    const remove = vi.spyOn(watch.signal, 'removeEventListener')
    const controller = new AbortController()
    linkWatchSignal(controller, watch.signal)
    // A superseding fetch aborts the prior controller; the watch-signal listener
    // must come off so a long-lived subscription doesn't accumulate one per fetch.
    controller.abort()
    expect(remove).toHaveBeenCalledWith('abort', expect.any(Function))
    // And the now-removed listener must NOT re-abort a fresh controller when the
    // watch signal later fires.
    const survivor = new AbortController()
    linkWatchSignal(survivor, watch.signal)
    // The first controller is already aborted; firing the watch signal should only
    // touch the survivor, proving the first listener is gone.
    watch.abort()
    expect(survivor.signal.aborted).toBe(true)
  })

  it('returns an idempotent cleanup for a normally completed fetch', () => {
    const watch = new AbortController()
    const remove = vi.spyOn(watch.signal, 'removeEventListener')
    const controller = new AbortController()
    const cleanup = linkWatchSignal(controller, watch.signal)
    cleanup()
    cleanup()
    expect(remove).toHaveBeenCalledTimes(1)
    expect(remove).toHaveBeenCalledWith('abort', expect.any(Function))
    expect(controller.signal.aborted).toBe(false)
  })

  it('cleans up the watch listener when catchuptotail completes normally', async () => {
    const watch = new AbortController()
    const remove = vi.spyOn(watch.signal, 'removeEventListener')
    const h = harness({
      messages: [
        makeMsg(1n),
      ],
      hasMoreNewer: false,
    })
    listAgentMessages.mockResolvedValue(page([], false))

    await h.paginator.catchUpToTail('w', 'a', 1n, watch.signal)

    expect(remove).toHaveBeenCalledWith('abort', expect.any(Function))
  })

  it('does nothing without a watch signal', () => {
    const controller = new AbortController()
    expect(() => linkWatchSignal(controller, undefined)).not.toThrow()
    expect(controller.signal.aborted).toBe(false)
  })
})

describe('createHistoryFetchRunner', () => {
  /** Start a history fetch whose body waits until the test releases it with `value`. */
  function startHeldFetch<T>(
    runner: ReturnType<typeof createHistoryFetchRunner>,
    agentId: string,
    flag: 'fetchingOlder' | 'fetchingNewer',
    abortSignal?: AbortSignal,
  ) {
    let signal: AbortSignal | undefined
    let release: (value: T) => void = () => {}
    const done = runner.runHistoryFetch(agentId, flag, (bodySignal) => {
      signal = bodySignal
      return new Promise<T>((resolve) => {
        release = resolve
      })
    }, abortSignal)
    return {
      done,
      signal: () => signal,
      release: (value: T) => release(value),
    }
  }

  it('supersedes the previous fetch and the catch-up loop, and keeps the flag of the newest fetch', async () => {
    const h = harness({
      messages: [
        makeMsg(1n),
      ],
    })
    const catchUp = new AbortController()
    h.catchUpAbort.set('a', catchUp)
    h.setState('tailFillDeferred', 'a', true)

    const older = startHeldFetch<string>(h.historyFetches, 'a', 'fetchingOlder')
    // A user fetch ends the background catch-up and its deferred fill.
    expect(catchUp.signal.aborted).toBe(true)
    expect(h.state.tailFillDeferred.a).toBe(false)
    expect(h.state.fetchingOlder.a).toBe(true)

    // A fetch in the other direction aborts it and resets its flag.
    const newer = startHeldFetch<string>(h.historyFetches, 'a', 'fetchingNewer')
    expect(older.signal()?.aborted).toBe(true)
    expect(h.state.fetchingOlder.a).toBe(false)
    expect(h.state.fetchingNewer.a).toBe(true)

    // A fetch in the same direction aborts it also. The superseded fetch settles first.
    // It no longer owns the fetch, so it leaves the flag of the newest fetch set.
    const newest = startHeldFetch<string>(h.historyFetches, 'a', 'fetchingNewer')
    expect(newer.signal()?.aborted).toBe(true)
    expect(newest.signal()?.aborted).toBe(false)
    newer.release('newer')
    await expect(newer.done).resolves.toBe('newer')
    expect(h.state.fetchingNewer.a).toBe(true)

    older.release('older')
    await expect(older.done).resolves.toBe('older')
    newest.release('newest')
    await expect(newest.done).resolves.toBe('newest')
    expect(h.state.fetchingOlder.a).toBe(false)
    expect(h.state.fetchingNewer.a).toBe(false)
  })

  it('clears its flag and passes the rejection through when its body fails', async () => {
    const h = harness({
      messages: [
        makeMsg(1n),
      ],
    })

    await expect(h.historyFetches.runHistoryFetch('a', 'fetchingOlder', async () => {
      throw new Error('the worker is unavailable')
    })).rejects.toThrow('the worker is unavailable')

    expect(h.state.fetchingOlder.a).toBe(false)
  })

  it('aborts the fetch of one agent and drops its link to the abort signal in forget', async () => {
    const h = harness({
      messages: [
        makeMsg(1n),
      ],
    })
    const reader = new AbortController()
    const remove = vi.spyOn(reader.signal, 'removeEventListener')
    const forgotten = startHeldFetch<void>(h.historyFetches, 'a', 'fetchingNewer', reader.signal)
    const other = startHeldFetch<void>(h.historyFetches, 'b', 'fetchingNewer')

    h.historyFetches.forget('a')

    expect(forgotten.signal()?.aborted).toBe(true)
    expect(remove).toHaveBeenCalledWith('abort', expect.any(Function))
    expect(other.signal()?.aborted).toBe(false)

    // The agent opens again with the same id. The forgotten fetch settles late, and
    // it leaves the flag of the new fetch set.
    const reopened = startHeldFetch<void>(h.historyFetches, 'a', 'fetchingNewer')
    forgotten.release()
    await forgotten.done
    expect(reopened.signal()?.aborted).toBe(false)
    expect(h.state.fetchingNewer.a).toBe(true)

    reopened.release()
    other.release()
    await Promise.all([
      reopened.done,
      other.done,
    ])
    expect(h.state.fetchingNewer.a).toBe(false)
    expect(h.state.fetchingNewer.b).toBe(false)
  })
})

/**
 * The cold-start page carries the registry, and `background_tasks_loaded=false`
 * says the worker's query FAILED (a child agent reports loaded=true with an
 * empty list). The section is hidden when the registry is empty, so treating a
 * failure as emptiness took the whole section off screen with nothing to say
 * why -- which a database missing a column did, leaving only a slog.Warn.
 */
describe('chatHistoryPaginator background-task snapshot', () => {
  beforeEach(() => {
    listAgentMessages.mockReset()
  })

  // The worker omits a snapshot it could not read.
  function latestPage(loaded: boolean) {
    return {
      messages: [],
      hasMore: false,
      todos: { todos: [] },
      ...(loaded
        ? {
            backgroundTasks: { tasks: [] },
          }
        : {}),
    }
  }

  it('applies the registry when the worker answered', async () => {
    const h = harness({ messages: [] })
    listAgentMessages.mockResolvedValue(latestPage(true))

    await h.paginator.loadInitialMessages('w', 'a')

    expect(h.replaceBackgroundTasks).toHaveBeenCalledWith('a', [])
    expect(h.markBackgroundTasksLoadFailed).not.toHaveBeenCalled()
  })

  it('records a failure when the worker could not answer', async () => {
    const h = harness({ messages: [] })
    listAgentMessages.mockResolvedValue(latestPage(false))

    await h.paginator.loadInitialMessages('w', 'a')

    expect(h.markBackgroundTasksLoadFailed).toHaveBeenCalledWith('a')
    // ...and the registry is NOT overwritten: the absent snapshot says the
    // query failed, not that the registry is empty.
    expect(h.replaceBackgroundTasks).not.toHaveBeenCalled()
  })

  it('applies the to-do list only when the page carries its snapshot', async () => {
    const h = harness({ messages: [] })
    listAgentMessages.mockResolvedValue({
      ...latestPage(true),
      todos: {
        todos: [
          { content: 'Run tests' },
        ],
      },
    })

    await h.paginator.loadInitialMessages('w', 'a')
    expect(h.replaceTodos).toHaveBeenCalledWith('a', [
      { content: 'Run tests' },
    ])

    const absent = harness({ messages: [] })
    listAgentMessages.mockResolvedValue({
      messages: [],
      hasMore: false,
      backgroundTasks: { tasks: [] },
    })

    await absent.paginator.loadInitialMessages('w', 'a')
    expect(absent.replaceTodos, 'an absent snapshot leaves the list alone').not.toHaveBeenCalled()
  })

  /**
   * The OTHER way the registry cannot be read. An absent in-band snapshot only
   * travels on a response that arrived; when the call itself rejects, nothing applies the
   * page at all -- and the section, which is hidden while empty, would leave the
   * screen with nothing to say why.
   */
  it('records a failure when the cold-start call itself rejects', async () => {
    const h = harness({ messages: [] })
    listAgentMessages.mockRejectedValue(new Error('worker unreachable'))

    await expect(h.paginator.loadInitialMessages('w', 'a')).rejects.toThrow('worker unreachable')

    expect(h.markBackgroundTasksLoadFailed).toHaveBeenCalledWith('a')
  })

  /**
   * The session goal travels with its ORDERING STAMP, and this is the path the
   * stamp exists for: the worker reads the row here, and the browser applies
   * the answer a round trip later, so a goal change in between must win. The
   * store drops a strictly older stamp -- but only if this hand-off carries it.
   */
  it('applies the goal and the stamp that orders it', async () => {
    const h = harness({ messages: [] })
    const goal = { objective: 'ship it' }
    listAgentMessages.mockResolvedValue({
      ...latestPage(true),
      goal: {
        goal,
        supportedActions: [1],
        goalUpdatedAt: '2026-09-06T10:00:00.000Z',
      },
    })

    await h.paginator.loadInitialMessages('w', 'a')

    expect(h.replaceGoal).toHaveBeenCalledWith('a', goal, [1], '2026-09-06T10:00:00.000Z')
  })

  /**
   * A CHILD agent answers a present snapshot with an ABSENT goal, and that write is
   * what clears a goal a tab inherited from a previous root -- so an absent goal
   * still has to be applied, with its stamp.
   */
  it('applies an absent goal, so a tab does not keep a previous root\'s', async () => {
    const h = harness({ messages: [] })
    listAgentMessages.mockResolvedValue({
      ...latestPage(true),
      goal: { goal: undefined, supportedActions: [], goalUpdatedAt: '2026-09-06T10:00:00.000Z' },
    })

    await h.paginator.loadInitialMessages('w', 'a')

    expect(h.replaceGoal).toHaveBeenCalledWith('a', undefined, [], '2026-09-06T10:00:00.000Z')
  })

  // A DB error omits the goal snapshot, and skipping the write is what stops a
  // transient failure from blanking a live card.
  it('leaves the goal alone when the worker could not read it', async () => {
    const h = harness({ messages: [] })
    listAgentMessages.mockResolvedValue(latestPage(true))

    await h.paginator.loadInitialMessages('w', 'a')

    expect(h.replaceGoal).not.toHaveBeenCalled()
  })

  it('supersedes an aborted loadInitialMessages awaiting finally on rapid bounce instead of short-circuiting', async () => {
    const h = harness({ messages: [] })
    const firstDeferred = deferred<ReturnType<typeof latestPage>>()
    const secondDeferred = deferred<ReturnType<typeof latestPage>>()
    let firstSignal: AbortSignal | undefined
    let secondSignal: AbortSignal | undefined
    listAgentMessages
      .mockImplementationOnce((_w, _req, opts) => {
        firstSignal = opts?.signal
        return firstDeferred.promise
      })
      .mockImplementationOnce((_w, _req, opts) => {
        secondSignal = opts?.signal
        return secondDeferred.promise
      })

    const firstController = new AbortController()
    const firstPromise = h.paginator.loadInitialMessages('w', 'a', firstController.signal)
    expect(listAgentMessages).toHaveBeenCalledTimes(1)
    expect(firstSignal?.aborted).toBe(false)

    // Abort the first fetch (e.g. A -> B), then bounce back (B -> A) before the
    // first RPC rejects/settles its `finally` block.
    firstController.abort()
    expect(firstSignal?.aborted).toBe(true)
    expect(h.state.fetchingOlder.a).toBe(false)

    const secondController = new AbortController()
    const secondPromise = h.paginator.loadInitialMessages('w', 'a', secondController.signal)
    expect(listAgentMessages).toHaveBeenCalledTimes(2)
    expect(secondSignal?.aborted).toBe(false)

    firstDeferred.reject(new DOMException('aborted', 'AbortError'))
    secondDeferred.resolve(latestPage(false))
    await Promise.all([firstPromise, secondPromise])

    expect(h.applyMessages).toHaveBeenCalledTimes(1)
  })
})
