import type { MessageContextResolver } from '~/components/chat/messageContextResolver'
import type { AgentChatMessage, ListLandmarksResponse, ReconcileAgentMessagesResponse, RetainedMessageRevision } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createRoot, getOwner, runWithOwner } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createClassifiedEntryCache } from '~/components/chat/chatEntryCache'
import { createLandmarkLabelCache } from '~/components/chat/timeline/landmarkLabels'
import { LIVE_TAIL_MESSAGE_LIMIT, MESSAGE_PAGE_LIMIT, RETAINED_MESSAGE_LIMIT } from '~/generated/contracts/chat-history'
import { AgentChatMessageSchema, AgentProvider, ContentCompression, LandmarkKind, LandmarkSchema, ListAgentMessagesResponseSchema, ListLandmarksResponseSchema, MessageCompletion, MessagePageAnchor, MessageSource, ReconcileAgentMessagesResponseSchema, TodoItemSchema, TodoStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { parseMessageContent } from '~/lib/messageParser'
import { createChatStore } from '~/stores/chat.store'
import { testMessageContext } from '~/test-support/messageContext'
import '~/components/chat/providers'

// Mock workerRpc for loadInitialMessages / loadOlderMessages / loadNewerPage / catchUpToTail
const mockListAgentMessages = vi.fn()
const mockListLandmarks = vi.fn()
const mockReconcileAgentMessages = vi.fn()
vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAgentMessages: (...args: unknown[]) => mockListAgentMessages(...args),
    listLandmarks: (...args: unknown[]) => mockListLandmarks(...args),
    reconcileAgentMessages: (...args: unknown[]) => mockReconcileAgentMessages(...args),
  },
}))

function makeMessage(id: string, seq: bigint) {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(`{"content":"test"}`),
    seq,
  })
}

/** A message carrying a landmarkKind, to exercise the landmarks hooks. */
function makeLandmarkMessage(id: string, seq: bigint, landmarkKind: LandmarkKind, completion = MessageCompletion.UNSPECIFIED) {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(`{"content":"test"}`),
    seq,
    landmarkKind,
    completion,
  })
}

/**
 * A reseq broadcast: an existing message id re-emitted at a NEW (higher) seq, carrying
 * the explicit `previousSeq` marker the worker sets on a notification-thread
 * consolidation move (the seq it moved FROM). addMessage keys its reseq handling on
 * previousSeq, not on inferring a move from a seq change.
 */
function makeReseq(id: string, seq: bigint, previousSeq: bigint) {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(`{"content":"test"}`),
    seq,
    previousSeq,
  })
}

/** Build a message carrying a spanId, to exercise the tool_use ↔ tool_result span index. */
function makeSpanMessage(id: string, seq: bigint, spanId: string, content: string) {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify({ content })),
    contentCompression: ContentCompression.NONE,
    seq,
    spanId,
  })
}

/**
 * A Claude tool_use request that carries `spanId` (classifies as kind 'tool_use'). Pass
 * `previousSeq` to model a reseq broadcast that MOVED this row from an older seq.
 */
function makeToolUseSpan(id: string, seq: bigint, spanId: string, previousSeq = 0n, input: Record<string, unknown> = {}) {
  const raw = {
    type: 'assistant',
    message: {
      content: [
        { type: 'tool_use', name: 'Read', input },
      ],
    },
  }
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify(raw)),
    contentCompression: ContentCompression.NONE,
    seq,
    spanId,
    previousSeq,
    agentProvider: AgentProvider.CLAUDE_CODE,
  })
}

/** A Claude tool_result carrying `spanId` (classifies as kind 'tool_result'). */
function makeToolResultSpan(id: string, seq: bigint, spanId: string) {
  const raw = {
    type: 'user',
    span_type: 'Read',
    message: {
      role: 'user',
      content: [
        { type: 'tool_result', content: 'output', tool_use_id: 't1' },
      ],
    },
  }
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify(raw)),
    contentCompression: ContentCompression.NONE,
    seq,
    spanId,
    agentProvider: AgentProvider.CLAUDE_CODE,
  })
}

function makeUserMessage(id: string, seq: bigint, content: string, agentProvider?: AgentProvider) {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify({ content })),
    contentCompression: ContentCompression.NONE,
    seq,
    // MessageInit optionals reject an explicit undefined; omit when absent.
    ...(agentProvider === undefined
      ? {}
      : { agentProvider }),
  })
}

/** Build a raw assistant message containing a TodoWrite tool_use. */
function makeTodoWriteMessage(
  id: string,
  seq: bigint,
  todos: Array<{ content: string, status: string, activeForm: string }>,
) {
  const raw = {
    type: 'assistant',
    message: {
      content: [
        {
          type: 'tool_use',
          name: 'TodoWrite',
          input: { todos },
        },
      ],
    },
  }
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify(raw)),
    contentCompression: ContentCompression.NONE,
    seq,
  })
}

function jsonContent(value: unknown): Uint8Array {
  return new TextEncoder().encode(JSON.stringify(value))
}

function claudeToolUse(id: string, seq: bigint, spanId: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    content: jsonContent({
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          {
            type: 'tool_use',
            id: 'toolu_1',
            name: 'TaskGet',
            input: { task_id: 'task-1' },
          },
        ],
      },
    }),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
    spanId,
  })
}

function claudeToolResult(id: string, seq: bigint, spanId: string, content: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: jsonContent({
      type: 'user',
      message: {
        role: 'user',
        content: [
          { type: 'tool_result', tool_use_id: 'toolu_1', content },
        ],
      },
    }),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
    spanId,
  })
}

function landmarkMessage(id: string, seq: bigint, landmarkKind = LandmarkKind.USER_MESSAGE): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: jsonContent({ content: id }),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
    landmarkKind,
  })
}

function transcriptLandmark(seq: bigint, kind: LandmarkKind) {
  return create(LandmarkSchema, { seq, kind })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const storeContexts = new WeakMap<ReturnType<typeof createChatStore>, Map<string, MessageContextResolver>>()
function storeContext(store: ReturnType<typeof createChatStore>, agentId: string): MessageContextResolver {
  let contexts = storeContexts.get(store)
  if (!contexts) {
    contexts = new Map()
    storeContexts.set(store, contexts)
  }
  let resolver = contexts.get(agentId)
  if (!resolver) {
    resolver = testMessageContext({
      messages: () => store.getMessages(agentId),
      messageVersion: () => store.getMessageVersion(agentId),
      contentVersion: store.getMessageContentVersion,
      spanMessage: (spanId, side) => store.getSpanMessage(agentId, spanId, side),
      messageBySeq: seq => store.getLoadedMessageBySeq(agentId, seq),
      subscribe: observer => store.subscribeMessages(agentId, observer),
      subscribeWindowChanges: observer => store.subscribeWindowChanges(agentId, observer),
      retainContentVersion: id => store.retainMessageContentVersion(agentId, id),
    })
    contexts.set(agentId, resolver)
  }
  return resolver
}

describe('chatstore span content versions', () => {
  it('exposes same-seq tool_result content-version bumps by span id', () => {
    const store = createChatStore()
    const agentId = 'agent-1'
    const spanId = 'span-1'

    store.setMessages(agentId, [
      claudeToolUse('request-1', 1n, spanId),
      claudeToolResult('result-1', 2n, spanId, 'first result'),
    ])

    expect(JSON.stringify(storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.resolved?.parentObject)).toContain('first result')
    expect(storeContext(store, agentId).request({ spanId, agentSessionId: '' })?.revision).toEqual({
      id: 'request-1',
      seq: 1n,
      contentVersion: 0,
      supplementalRevision: 0n,
    })
    expect(storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.revision).toEqual({
      id: 'result-1',
      seq: 2n,
      contentVersion: 0,
      supplementalRevision: 0n,
    })
    expect((storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(0)
    expect((storeContext(store, agentId).request({ spanId, agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(0)

    store.addMessage(agentId, claudeToolResult('result-1', 2n, spanId, 'updated result'))

    expect(JSON.stringify(storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.resolved?.parentObject)).toContain('updated result')
    expect(storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.revision).toEqual({
      id: 'result-1',
      seq: 2n,
      contentVersion: 1,
      supplementalRevision: 0n,
    })
    expect((storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(1)
    expect((storeContext(store, agentId).request({ spanId, agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(0)
  })

  it('updates span revisions when a full window replace swaps a sibling at content version zero', () => {
    const store = createChatStore()
    const agentId = 'agent-1'
    const spanId = 'span-1'

    store.setMessages(agentId, [
      claudeToolUse('request-1', 1n, spanId),
      claudeToolResult('result-1', 2n, spanId, 'first result'),
    ])

    store.setMessages(agentId, [
      claudeToolUse('request-2', 3n, spanId),
      claudeToolResult('result-1', 2n, spanId, 'first result'),
    ])

    expect((storeContext(store, agentId).request({ spanId, agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(0)
    expect(storeContext(store, agentId).request({ spanId, agentSessionId: '' })?.revision).toEqual({
      id: 'request-2',
      seq: 3n,
      contentVersion: 0,
      supplementalRevision: 0n,
    })
  })

  it('returns zero when no result is indexed for a span id', () => {
    const store = createChatStore()
    const agentId = 'agent-1'
    const spanId = 'span-1'

    store.setMessages(agentId, [
      claudeToolUse('request-1', 1n, spanId),
    ])

    expect(storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.resolved).toBeUndefined()
    expect((storeContext(store, agentId).result({ spanId, agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(0)
  })
})

describe('chatstore loadlandmarks', () => {
  beforeEach(() => {
    mockListLandmarks.mockReset()
  })

  it('does not request landmarks before the worker id is available', async () => {
    const store = createChatStore()

    await store.loadLandmarks('', 'agent-1')

    expect(mockListLandmarks).not.toHaveBeenCalled()
    expect(store.getTimelineData('agent-1').loaded).toBe(false)
  })

  it('ignores an older overlapping response that resolves after a newer seed', async () => {
    const store = createChatStore()
    const older = deferred<ListLandmarksResponse>()
    const newer = deferred<ListLandmarksResponse>()
    mockListLandmarks
      .mockReturnValueOnce(older.promise)
      .mockReturnValueOnce(newer.promise)

    const firstLoad = store.loadLandmarks('worker-1', 'agent-1')
    const secondLoad = store.loadLandmarks('worker-1', 'agent-1')

    newer.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [
        transcriptLandmark(9n, LandmarkKind.USER_MESSAGE),
      ],
      minSeq: 1n,
      maxSeq: 9n,
    }))
    await secondLoad

    older.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [
        transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
      ],
      minSeq: 1n,
      maxSeq: 2n,
    }))
    await firstLoad

    expect(store.getTimelineData('agent-1').landmarks.map(m => m.seq)).toEqual([9n])
  })

  it('fences a pre-close seed still in flight across a close/reopen of the same agent', async () => {
    const store = createChatStore()
    const stale = deferred<ListLandmarksResponse>()
    const fresh = deferred<ListLandmarksResponse>()
    mockListLandmarks
      .mockReturnValueOnce(stale.promise)
      .mockReturnValueOnce(fresh.promise)

    // Open the agent: its seed RPC goes in flight, then the tab closes (forgetAgent) before it
    // lands. A per-agent epoch counter would restart at 0 here; the reopen below would mint the
    // SAME epoch this stale seed holds, so its late resolve would slip past the cancel guard.
    const firstLoad = store.loadLandmarks('worker-1', 'agent-1')
    store.forgetAgent('agent-1')

    // Reopen the same agent and seed it freshly.
    const secondLoad = store.loadLandmarks('worker-1', 'agent-1')
    fresh.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [
        transcriptLandmark(9n, LandmarkKind.USER_MESSAGE),
      ],
      minSeq: 9n,
      maxSeq: 9n,
    }))
    await secondLoad
    expect(store.getTimelineData('agent-1').landmarks.map(m => m.seq)).toEqual([9n])

    // The pre-close seed resolves LATE with stale landmarks: the monotonic epoch must fence it so it
    // can't clobber the reopened window.
    stale.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [
        transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
        transcriptLandmark(3n, LandmarkKind.USER_MESSAGE),
      ],
      minSeq: 2n,
      maxSeq: 3n,
    }))
    await firstLoad

    const timeline = store.getTimelineData('agent-1')
    expect(timeline.landmarks.map(m => m.seq)).toEqual([9n])
    expect(timeline.maxSeq).toBe(9n)
  })

  it('does not let an in-flight seed resurrect a landmark that a reap dropped', async () => {
    const store = createChatStore()
    store.addMessage('agent-1', landmarkMessage('m1', 1n))
    store.addMessage('agent-1', landmarkMessage('m2', 2n))
    store.liveTail.bump('agent-1', 2n)
    expect(store.getTimelineData('agent-1').landmarks.map(m => m.seq)).toEqual([1n, 2n])

    const stale = deferred<ListLandmarksResponse>()
    mockListLandmarks
      .mockReturnValueOnce(stale.promise)
      .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
        landmarks: [
          transcriptLandmark(1n, LandmarkKind.USER_MESSAGE),
        ],
        minSeq: 1n,
        maxSeq: 1n,
      }))
    const load = store.loadLandmarks('worker-1', 'agent-1')

    // The same catchUpComplete frame reseeds the landmarks AND reconciles the tail, so
    // the reap lands while the seed is in flight. The worker reports 1 as the
    // authoritative tail: the server deleted m2 while this client was disconnected.
    // reapPhantomRows drops the row and calls landmarks.remove for its seq.
    store.reconcileAuthoritativeTail('agent-1', 1n)
    expect(store.getMessages('agent-1').map(m => m.id)).toEqual(['m1'])
    expect(store.getTimelineData('agent-1').landmarks.map(m => m.seq)).toEqual([1n])

    // The seed left before the reap, so its response still carries seq 2. The
    // revision that remove() bumped makes the seeder discard this answer and ask
    // again, instead of re-adding a landmark for a row the server no longer holds.
    stale.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [
        transcriptLandmark(1n, LandmarkKind.USER_MESSAGE),
        transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
      ],
      minSeq: 1n,
      maxSeq: 2n,
    }))
    await load

    const timeline = store.getTimelineData('agent-1')
    expect(mockListLandmarks).toHaveBeenCalledTimes(2)
    expect(timeline.landmarks.map(m => m.seq)).toEqual([1n])
    expect(timeline.loaded).toBe(true)
  })

  it('retries a stale seed so a live landmark during startup still reveals the rail', async () => {
    const store = createChatStore()
    const stale = deferred<ListLandmarksResponse>()
    mockListLandmarks
      .mockReturnValueOnce(stale.promise)
      .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
        landmarks: [
          transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
        ],
        minSeq: 2n,
        maxSeq: 2n,
      }))

    const load = store.loadLandmarks('worker-1', 'agent-1')
    store.addMessage('agent-1', landmarkMessage('m2', 2n))
    stale.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [],
      minSeq: 0n,
      maxSeq: 0n,
    }))
    await load

    const timeline = store.getTimelineData('agent-1')
    expect(mockListLandmarks).toHaveBeenCalledTimes(2)
    expect(timeline.loaded).toBe(true)
    expect(timeline.landmarks.map(m => m.seq)).toEqual([2n])
  })

  it('schedules another landmarks seed when every immediate response races live landmark changes', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const store = createChatStore()
      const first = deferred<ListLandmarksResponse>()
      const second = deferred<ListLandmarksResponse>()
      const third = deferred<ListLandmarksResponse>()
      mockListLandmarks
        .mockReturnValueOnce(first.promise)
        .mockReturnValueOnce(second.promise)
        .mockReturnValueOnce(third.promise)
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(1n, LandmarkKind.USER_MESSAGE),
            transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
            transcriptLandmark(3n, LandmarkKind.USER_MESSAGE),
            transcriptLandmark(99n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: 1n,
          maxSeq: 99n,
        }))

      const load = store.loadLandmarks('worker-1', 'agent-1')

      store.addMessage('agent-1', landmarkMessage('m1', 1n))
      first.resolve(create(ListLandmarksResponseSchema, {
        landmarks: [],
        minSeq: 0n,
        maxSeq: 0n,
      }))
      await Promise.resolve()

      store.addMessage('agent-1', landmarkMessage('m2', 2n))
      second.resolve(create(ListLandmarksResponseSchema, {
        landmarks: [
          transcriptLandmark(1n, LandmarkKind.USER_MESSAGE),
        ],
        minSeq: 1n,
        maxSeq: 1n,
      }))
      await Promise.resolve()

      store.addMessage('agent-1', landmarkMessage('m3', 3n))
      third.resolve(create(ListLandmarksResponseSchema, {
        landmarks: [
          transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
        ],
        minSeq: 2n,
        maxSeq: 2n,
      }))
      await load

      expect(mockListLandmarks).toHaveBeenCalledTimes(3)
      expect(store.getTimelineData('agent-1').loaded).toBe(false)
      expect(warn).toHaveBeenCalledWith('landmarks seed retry scheduled', {
        agentId: 'agent-1',
        reason: 'live updates kept racing the seed',
        rescheduleDepth: 0,
      })

      await vi.runOnlyPendingTimersAsync()
      await Promise.resolve()

      expect(mockListLandmarks).toHaveBeenCalledTimes(4)
      const timeline = store.getTimelineData('agent-1')
      expect(timeline.loaded).toBe(true)
      expect(timeline.landmarks.map(m => m.seq)).toEqual([1n, 2n, 3n, 99n])
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('retries a FIRST seed whose range came back indeterminate, so a transient DB error does not hide the rail all session', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const store = createChatStore()
      // First seed: landmarks present but the worker's seq-range subquery failed (-1/-1). The
      // rail must stay hidden (loaded=false) yet schedule a retry -- the live add/remove path
      // can never reveal a never-seeded rail, so without the retry it hides for the session.
      mockListLandmarks
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(3n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: undefined, // indeterminate: the worker left the range unset (a DB error)
          maxSeq: undefined,
        }))
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(3n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: 1n,
          maxSeq: 8n,
        }))

      await store.loadLandmarks('worker-1', 'agent-1')
      expect(store.getTimelineData('agent-1').loaded).toBe(false)
      expect(warn).toHaveBeenCalledWith('landmarks seed retry scheduled', {
        agentId: 'agent-1',
        reason: 'first seed range indeterminate',
        rescheduleDepth: 0,
      })

      await vi.runOnlyPendingTimersAsync()
      await Promise.resolve()

      expect(mockListLandmarks).toHaveBeenCalledTimes(2)
      const timeline = store.getTimelineData('agent-1')
      expect(timeline.loaded).toBe(true)
      expect(timeline.minSeq).toBe(1n)
      expect(timeline.landmarks.map(m => m.seq)).toEqual([3n])
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('cancels a pending landmarks seed retry when reseeded without a worker', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const store = createChatStore()
      const first = deferred<ListLandmarksResponse>()
      const second = deferred<ListLandmarksResponse>()
      const third = deferred<ListLandmarksResponse>()
      mockListLandmarks
        .mockReturnValueOnce(first.promise)
        .mockReturnValueOnce(second.promise)
        .mockReturnValueOnce(third.promise)
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(99n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: 99n,
          maxSeq: 99n,
        }))

      const load = store.loadLandmarks('worker-1', 'agent-1')

      store.addMessage('agent-1', landmarkMessage('m1', 1n))
      first.resolve(create(ListLandmarksResponseSchema, {
        landmarks: [],
        minSeq: 0n,
        maxSeq: 0n,
      }))
      await Promise.resolve()
      store.addMessage('agent-1', landmarkMessage('m2', 2n))
      second.resolve(create(ListLandmarksResponseSchema, {
        landmarks: [],
        minSeq: 0n,
        maxSeq: 0n,
      }))
      await Promise.resolve()
      store.addMessage('agent-1', landmarkMessage('m3', 3n))
      third.resolve(create(ListLandmarksResponseSchema, {
        landmarks: [],
        minSeq: 0n,
        maxSeq: 0n,
      }))
      await load

      expect(mockListLandmarks).toHaveBeenCalledTimes(3)

      await store.loadLandmarks('', 'agent-1')
      await vi.runOnlyPendingTimersAsync()

      expect(mockListLandmarks).toHaveBeenCalledTimes(3)
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('stops reseeding after a capped number of retries when the range stays indeterminate, instead of polling forever', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const store = createChatStore()
      // The worker's seq-range subquery is PERSISTENTLY broken: every response carries landmarks but
      // an indeterminate (-1) range, so seed() keeps loaded=false. Without a cap this reschedules
      // a fetch every retry-delay for the whole session -- an infinite RPC poll.
      mockListLandmarks.mockResolvedValue(create(ListLandmarksResponseSchema, {
        landmarks: [
          transcriptLandmark(3n, LandmarkKind.USER_MESSAGE),
        ],
        minSeq: undefined, // indeterminate: the worker left the range unset (a DB error)
        maxSeq: undefined,
      }))

      await store.loadLandmarks('worker-1', 'agent-1')
      // Drive far more reschedule ticks than the cap allows; the chain must terminate.
      for (let i = 0; i < 20; i++) {
        await vi.runOnlyPendingTimersAsync()
        await Promise.resolve()
      }

      // Capped to MAX_LANDMARK_SEED_RESCHEDULES fetches total, then it gives up.
      expect(mockListLandmarks).toHaveBeenCalledTimes(5)
      expect(store.getTimelineData('agent-1').loaded).toBe(false)
      expect(warn).toHaveBeenCalledWith('landmarks seed gave up after retries', expect.objectContaining({
        agentId: 'agent-1',
        reason: 'first seed range indeterminate',
      }))
      // No pending timer remains -- the poll has genuinely stopped, not just paused.
      expect(vi.getTimerCount()).toBe(0)
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('reseeds a loaded agent whose reseed range came back indeterminate, healing a dropped beyond-horizon landmark', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const store = createChatStore()
      mockListLandmarks
        // 1) First seed: good range reveals the rail with landmark 2n.
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: 1n,
          maxSeq: 5n,
        }))
        // 2) Reseed: seq-range subquery failed (-1/-1) AND its snapshot missed the live 9n landmark
        //    noted below, so seed() drops 9n (horizon unknown) while staying loaded.
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: undefined, // indeterminate: the worker left the range unset (a DB error)
          maxSeq: undefined,
        }))
        // 3) Retry: horizon healed and now includes 9n -- restores the dropped landmark.
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
            transcriptLandmark(9n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: 1n,
          maxSeq: 9n,
        }))

      await store.loadLandmarks('worker-1', 'agent-1')
      expect(store.getTimelineData('agent-1').loaded).toBe(true)

      // A live send lands beyond the seeded horizon.
      store.addMessage('agent-1', landmarkMessage('m9', 9n))
      expect(store.getTimelineData('agent-1').landmarks.map(m => m.seq)).toEqual([2n, 9n])

      // The indeterminate reseed drops 9n transiently but MUST schedule a retry to heal it.
      await store.loadLandmarks('worker-1', 'agent-1')
      expect(store.getTimelineData('agent-1').landmarks.map(m => m.seq)).toEqual([2n])
      expect(warn).toHaveBeenCalledWith('landmarks seed retry scheduled', {
        agentId: 'agent-1',
        reason: 'reseed range indeterminate',
        rescheduleDepth: 0,
      })

      await vi.runOnlyPendingTimersAsync()
      await Promise.resolve()

      expect(mockListLandmarks).toHaveBeenCalledTimes(3)
      expect(store.getTimelineData('agent-1').landmarks.map(m => m.seq)).toEqual([2n, 9n])
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('retries a transient rpc rejection so a one-off failure does not hide the rail all session', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const store = createChatStore()
      // The initial seed RPC rejects once (a network blip). An outright rejection never reaches
      // seed(), so the indeterminate-range retry can't cover it; without a retry here the rail
      // stays hidden for the whole session (loaded never flips, and the live add/remove path
      // can't reveal a never-seeded rail). A capped retry heals it.
      mockListLandmarks
        .mockRejectedValueOnce(new Error('worker busy'))
        .mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
          landmarks: [
            transcriptLandmark(3n, LandmarkKind.USER_MESSAGE),
          ],
          minSeq: 1n,
          maxSeq: 8n,
        }))

      await store.loadLandmarks('worker-1', 'agent-1')
      expect(store.getTimelineData('agent-1').loaded).toBe(false)
      expect(warn).toHaveBeenCalledWith('failed to load landmarks', expect.objectContaining({ agentId: 'agent-1' }))
      expect(warn).toHaveBeenCalledWith('landmarks seed retry scheduled', {
        agentId: 'agent-1',
        reason: 'list landmarks rpc failed',
        rescheduleDepth: 0,
      })

      await vi.runOnlyPendingTimersAsync()
      await Promise.resolve()

      expect(mockListLandmarks).toHaveBeenCalledTimes(2)
      const timeline = store.getTimelineData('agent-1')
      expect(timeline.loaded).toBe(true)
      expect(timeline.landmarks.map(m => m.seq)).toEqual([3n])
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('skips the seed entirely when the subscription signal is already aborted', async () => {
    const store = createChatStore()
    const controller = new AbortController()
    controller.abort()

    await store.loadLandmarks('worker-1', 'agent-1', controller.signal)

    expect(mockListLandmarks).not.toHaveBeenCalled()
    expect(store.getTimelineData('agent-1').loaded).toBe(false)
  })

  it('ties the RPC to the subscription signal and drops a response that lands after teardown', async () => {
    const store = createChatStore()
    const controller = new AbortController()
    const inflight = deferred<ListLandmarksResponse>()
    mockListLandmarks.mockReturnValueOnce(inflight.promise)

    const load = store.loadLandmarks('worker-1', 'agent-1', controller.signal)
    // The RPC carries the subscription's signal, so a teardown aborts it mid-flight.
    expect(mockListLandmarks).toHaveBeenCalledWith('worker-1', { agentId: 'agent-1' }, { signal: controller.signal })

    // The subscription tears down (workspace switch / reconnect) before the response lands.
    controller.abort()
    inflight.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [
        transcriptLandmark(2n, LandmarkKind.USER_MESSAGE),
      ],
      minSeq: 1n,
      maxSeq: 2n,
    }))
    await load

    // The late response is dropped: no seed against a worker the reader navigated away from.
    expect(store.getTimelineData('agent-1').loaded).toBe(false)
    expect(store.getTimelineData('agent-1').landmarks).toEqual([])
  })

  it('does not log or retry when a torn-down subscription aborts the in-flight RPC', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const store = createChatStore()
      const controller = new AbortController()
      const inflight = deferred<ListLandmarksResponse>()
      mockListLandmarks.mockReturnValueOnce(inflight.promise)

      const load = store.loadLandmarks('worker-1', 'agent-1', controller.signal)
      // Teardown aborts the RPC, which rejects (AbortError) -- a deliberate cancellation, NOT a
      // transient failure, so it must neither warn nor schedule a retry (unlike a network blip).
      controller.abort()
      inflight.reject(new DOMException('aborted', 'AbortError'))
      await load

      expect(warn).not.toHaveBeenCalledWith('failed to load landmarks', expect.anything())
      expect(warn).not.toHaveBeenCalledWith('landmarks seed retry scheduled', expect.anything())
      expect(mockListLandmarks).toHaveBeenCalledTimes(1)
      expect(store.getTimelineData('agent-1').loaded).toBe(false)
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })
})

describe('createChatStore', () => {
  // Reset the RPC mock before every test so a sticky default (e.g. a
  // `mockResolvedValue`, not `...Once`) set by one test can't leak into the next
  // and silently satisfy an unmocked call -- which would mask a missing stub and
  // make the suite order-dependent. Individual tests still arm their own
  // per-call expectations after this.
  beforeEach(() => {
    mockListAgentMessages.mockReset()
    mockListLandmarks.mockReset()
    mockReconcileAgentMessages.mockReset()
  })

  it('merges a cold page with live arrivals, new supplements and retractions', async () => {
    const store = createChatStore()
    const { signal } = new AbortController()
    const onRow = vi.fn()
    const read = store.beginInitialReplay('worker', 'a', signal, { allowProjection: () => true, onRow })
    store.addMessage('a', { ...makeMessage('two', 2n), supplementalRevision: 3n })
    store.addMessage('a', makeMessage('three', 3n))
    store.retractMessages('a', [1n])
    const page = create(ListAgentMessagesResponseSchema, { messages: [makeMessage('one', 1n), makeMessage('two', 2n)] })
    expect(store.acceptInitialPage('a', signal, page)).toBe(true)
    expect(store.acceptInitialPage('a', signal, page)).toBe(false)
    await read
    expect(store.getMessages('a').map(m => [m.id, m.supplementalRevision])).toEqual([['two', 3n], ['three', 0n]])
    expect(onRow).toHaveBeenCalledOnce()
    expect(store.isInitialLoadComplete('a')).toBe(true)
  })

  it('should return empty array for unknown agent', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      expect(store.getMessages('unknown')).toEqual([])
      dispose()
    })
  })

  it('should reinsert a thread-merge update when the same ID gets a newer seq', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.addMessage('agent1', makeMessage('msg1', 1n))
      store.addMessage('agent1', makeMessage('msg2', 2n))

      // Thread merge: same ID as msg1, bumped seq
      const merged = makeMessage('msg1', 3n)
      store.addMessage('agent1', merged)

      const msgs = store.getMessages('agent1')
      expect(msgs).toHaveLength(2)
      expect(msgs[0]?.id).toBe('msg2')
      expect(msgs[0]?.seq).toBe(2n)
      expect(msgs[1]?.id).toBe('msg1')
      expect(msgs[1]?.seq).toBe(3n)
      dispose()
    })
  })

  it('does not bump the message version on a pure seq-dedup discard', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.addMessage('agent1', makeMessage('msg1', 5n))
      const versionBefore = store.getMessageVersion('agent1')
      // A different-id message reusing seq 5 is DISCARDED (seq already present), so
      // the window is byte-identical -- the version must not move, or every replayed
      // duplicate would needlessly wake the auto-scroll effect and the entry cache.
      store.addMessage('agent1', makeMessage('dup', 5n))
      expect(store.getMessages('agent1')).toHaveLength(1)
      expect(store.getMessageVersion('agent1')).toBe(versionBefore)
      dispose()
    })
  })

  it('keeps newer supplemental data when an older response arrives later', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      const newer = create(AgentChatMessageSchema, {
        ...makeMessage('supplemented', 1n),
        contentCompression: ContentCompression.NONE,
        supplementalContent: new TextEncoder().encode('{"provider":{"value":"newer"}}'),
        supplementalContentCompression: ContentCompression.NONE,
        supplementalRevision: 2n,
      })
      store.addMessage('agent-1', newer)
      store.addMessage('agent-1', create(AgentChatMessageSchema, {
        ...newer,
        supplementalContent: new TextEncoder().encode('{"provider":{"value":"older"}}'),
        supplementalRevision: 1n,
      }))
      const stored = store.getMessages('agent-1')[0]
      if (stored === undefined)
        throw new Error('expected the window to hold the supplemented message')
      expect(stored.supplementalRevision).toBe(2n)
      expect(parseMessageContent(stored).supplementalContent).toEqual({ value: 'newer' })
      expect(stored.content).toEqual(newer.content)
      dispose()
    })
  })

  it('refreshes cached rendering after a history snapshot adds a supplement', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      const original = makeUserMessage('supplemented', 1n, 'Original text')
      store.setMessages('agent-1', [original])
      const cache = createClassifiedEntryCache({
        messages: () => store.getMessages('agent-1'),
        contentVersionById: id => store.getMessageContentVersion(id),
        role: () => 'other',
        showHiddenMessages: () => false,
      })
      expect(cache.visibleEntries()[0]?.original.supplementalContent).toBeUndefined()
      store.setMessages('agent-1', [
        create(AgentChatMessageSchema, {
          ...original,
          supplementalContent: new TextEncoder().encode('{"provider":{"value":"recovered"}}'),
          supplementalContentCompression: ContentCompression.NONE,
          supplementalRevision: 1n,
        }),
      ])
      expect(cache.visibleEntries()[0]?.original.supplementalContent).toEqual({ value: 'recovered' })
      dispose()
    })
  })

  it('refreshes a message when only its supplemental content changes', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      const original = makeMessage('supplemented', 1n)
      original.contentCompression = ContentCompression.NONE
      store.addMessage('agent-1', original)
      const stored = store.state.messagesByAgent['agent-1']?.[0]
      if (stored === undefined)
        throw new Error('expected the agent window to hold the message')
      expect(parseMessageContent(stored).supplementalContent).toBeUndefined()
      const version = store.getMessageContentVersion(original.id)
      store.addMessage('agent-1', create(AgentChatMessageSchema, {
        ...original,
        supplementalContent: new TextEncoder().encode('{"provider":{"recovered":"result"}}'),
        supplementalContentCompression: ContentCompression.NONE,
      }))
      const rows = store.state.messagesByAgent['agent-1']
      expect(rows).toHaveLength(1)
      const updated = rows?.[0]
      if (updated === undefined)
        throw new Error('expected the agent window to hold the updated message')
      expect(updated.content).toEqual(original.content)
      expect(parseMessageContent(updated).supplementalContent).toEqual({ recovered: 'result' })
      expect(store.getMessageContentVersion(original.id)).toBeGreaterThan(version)
      dispose()
    })
  })

  it('does not churn on an identical same-seq re-delivery, but does on a real same-seq change', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.addMessage('agent1', makeMessage('notif', 5n))
      const versionAfterFirst = store.getMessageVersion('agent1')

      // An IDENTICAL re-delivery (same id, seq, AND content -- a reconnect replay or an
      // at-least-once stream dupe overlapping the loaded window) changes nothing, so the
      // version must not move: bumping it would needlessly re-run auto-scroll, re-check
      // the entry cache, and (in addMessage) force an O(window) span reindex for nothing.
      store.addMessage('agent1', makeMessage('notif', 5n))
      expect(store.getMessages('agent1')).toHaveLength(1)
      expect(store.getMessageVersion('agent1')).toBe(versionAfterFirst)

      // A genuine same-seq in-place update whose CONTENT BYTES changed (a notification
      // consolidation rewrote the body) must fall through and bump -- this is the field
      // sameAgentMessage compares via the serialized form, since protobuf equals()'s
      // instanceof-Uint8Array bytes check misfires across JS realms.
      const bodyChanged = create(AgentChatMessageSchema, {
        id: 'notif',
        source: MessageSource.USER,
        content: new TextEncoder().encode('{"content":"changed"}'),
        seq: 5n,
      })
      store.addMessage('agent1', bodyChanged)
      expect(store.getMessages('agent1')).toHaveLength(1)
      expect(store.getMessageVersion('agent1')).toBeGreaterThan(versionAfterFirst)

      dispose()
    })
  })

  it('drops phantom rows above the tail and clamps the live tail in reconcileAuthoritativeTail', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
        makeMessage('m3', 3n),
      ], false)
      store.liveTail.bump('a1', 3n)
      // The worker reports the authoritative tail is 2 (m3 was deleted while the
      // client was disconnected and never received the delete).
      store.reconcileAuthoritativeTail('a1', 2n)
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2'])
      expect(store.liveTail.get('a1')).toBe(2n)
      // window tail (2) now matches the recorded tail, so the affordance clears.
      expect(store.caughtUpToLiveTail('a1')).toBe(true)
      dispose()
    })
  })

  it('clears a seeded landmark via addMessage even when liveTail is still 0n during parallel load', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // ListLandmarks seeded seq 10 before loadInitialMessages populated liveTail.
      store.landmarks.seed('a1', [
        {
          seq: 10n,
          kind: LandmarkKind.FAILED_ROW,
          completion: MessageCompletion.ERROR,
          atMs: 1000,
        },
      ], 1n, 10n)
      expect(store.liveTail.get('a1')).toBe(0n)
      // Live update clears the error completion on seq 10.
      store.addMessage('a1', create(AgentChatMessageSchema, {
        id: 'm10',
        seq: 10n,
        source: MessageSource.AGENT,
        content: new TextEncoder().encode('{}'),
      }))
      expect(store.landmarks.get('a1').landmarks).toEqual([])
      dispose()
    })
  })

  it('removes out-of-window phantom landmarks in reconcileAuthoritativeTail and syncs landmarks on mergeFetchedMessages', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
      ], false)
      // Record an out-of-window landmark at seq 5 (e.g., reader scrolled up).
      store.landmarks.note('a1', {
        seq: 5n,
        kind: LandmarkKind.USER_MESSAGE,
        completion: MessageCompletion.UNSPECIFIED,
        atMs: 1000,
      })
      store.liveTail.bump('a1', 5n)
      store.reconcileAuthoritativeTail('a1', 2n)
      expect(store.landmarks.get('a1').landmarks.map(l => l.seq)).not.toContain(5n)

      // Fetched newer message with FAILED_ROW landmark syncs into landmarks store via setMessages.
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
        create(AgentChatMessageSchema, {
          id: 'm3',
          seq: 3n,
          source: MessageSource.AGENT,
          landmarkKind: LandmarkKind.FAILED_ROW,
          completion: MessageCompletion.ERROR,
          content: new TextEncoder().encode('{}'),
        }),
      ], false)
      expect(store.landmarks.get('a1').landmarks.map(l => l.seq)).toContain(3n)
      dispose()
    })
  })

  it('skips an unset (indeterminate) latest_seq in reconcileAuthoritativeTail (worker could not determine the tail)', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
      ], false)
      store.liveTail.bump('a1', 2n)
      store.reconcileAuthoritativeTail('a1', undefined)
      // Nothing trimmed, tail untouched -- we don't act on a value we can't trust.
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2'])
      expect(store.liveTail.get('a1')).toBe(2n)
      dispose()
    })
  })

  it('makes reconcileAuthoritativeTail PROBE on an indeterminate CatchUpComplete (nudges the live tail past the loaded tail)', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
      ], false)
      store.liveTail.bump('a1', 2n)
      expect(store.caughtUpToLiveTail('a1')).toBe(true)
      // CatchUpComplete with an indeterminate (unset) tail + probeIndeterminate=true: the
      // worker couldn't read its tail, so liveTail can't be raised authoritatively. Nudge
      // it one past the loaded tail so the continuous reconcile probes (catchUpToTail)
      // instead of trusting a possibly-partial replay as the tail; settleToWindow clamps
      // the nudge back down if nothing's actually there.
      store.reconcileAuthoritativeTail('a1', undefined, undefined, true)
      expect(store.liveTail.get('a1')).toBe(3n) // windowTail (2) + 1
      expect(store.caughtUpToLiveTail('a1')).toBe(false) // now lagging -> reconcile probes
      // Nothing is trimmed (no authoritative tail to reap against).
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2'])
      dispose()
    })
  })

  it('does NOT probe an indeterminate CatchUpStart (default) in reconcileAuthoritativeTail, leaving the tail untouched', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
      ], false)
      store.liveTail.bump('a1', 2n)
      // CatchUpStart path (probeIndeterminate defaults false): the replay hasn't run yet,
      // so a probe would race it. Leave liveTail untouched -- catchUpComplete probes.
      store.reconcileAuthoritativeTail('a1', undefined)
      expect(store.liveTail.get('a1')).toBe(2n)
      expect(store.caughtUpToLiveTail('a1')).toBe(true)
      dispose()
    })
  })

  it('keeps hasMoreNewer set in reconcileAuthoritativeTail when the window tail still lags the authoritative tail', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // Scrolled-up window holding [1,2] with the live tail recorded much higher.
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
      ], false)
      store.liveTail.bump('a1', 100n)
      // Authoritative tail is 50 (rows above 50 deleted while away, but 3..50 still
      // exist beyond the loaded window). No loaded row exceeds 50, so nothing trims,
      // but the recorded tail clamps to 50 and there are still newer messages to fetch.
      store.reconcileAuthoritativeTail('a1', 50n)
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2'])
      expect(store.liveTail.get('a1')).toBe(50n)
      expect(store.caughtUpToLiveTail('a1')).toBe(false)
      dispose()
    })
  })

  it('exempts a live arrival raced in during catch-up when reconcileAuthoritativeTail receives a reap ceiling', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // Replay began with the tail at 3 ([1,2,3] loaded). During catch-up m3 (seq 3)
      // was deleted (tail dropped to 2) and m4 (seq 4) was broadcast LIVE and appended.
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
        makeMessage('m3', 3n),
        makeMessage('m4', 4n),
      ], false)
      store.liveTail.bump('a1', 4n)
      // CatchUpComplete: latest_seq 2, start_tail_seq 3. The band (2, 3] reaps the
      // deleted-during-replay phantom m3; m4 (seq above the start tail) is a live
      // arrival, NOT a missed deletion, so it survives.
      store.reconcileAuthoritativeTail('a1', 2n, 3n)
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2', 'm4'])
      // The recorded live tail is NOT lowered below the live arrival (the old absolute
      // clamp to latest_seq would have erased it and wedged the affordance).
      expect(store.liveTail.get('a1')).toBe(4n)
      // The window tail (m4) matches the recorded tail, so "new messages below" is
      // correctly clear -- the old behavior reaped m4 and clamped the tail to 2, leaving
      // the window tail at 2 < a recorded tail that a later bump could not restore.
      expect(store.caughtUpToLiveTail('a1')).toBe(true)
      dispose()
    })
  })

  it('reaps every row beyond the tail when reconcileAuthoritativeTail receives no ceiling (indeterminate-cursor fallback)', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
        makeMessage('m3', 3n),
      ], false)
      store.liveTail.bump('a1', 3n)
      // With no ceiling (the fallback when the resume cursor is unknown) every loaded
      // row beyond the tail is reaped (m2, m3 deleted while disconnected).
      store.reconcileAuthoritativeTail('a1', 1n)
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1'])
      expect(store.liveTail.get('a1')).toBe(1n)
      dispose()
    })
  })

  it('caps the reap at the resume cursor when reconcileAuthoritativeTail runs at CatchUpStart, exempting a post-subscribe live arrival', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // The client subscribed with its loaded tail at 3 ([1,2,3]). During catch-up m3
      // (seq 3) was deleted server-side (true tail dropped to 2) and m4 (seq 4) raced in
      // LIVE before the CatchUpStart frame. CatchUpStart passes the resume cursor (3) as
      // the ceiling: the (2, 3] band reaps the phantom m3 while m4 (seq above the resume
      // cursor -- arrived AFTER subscribe) survives, instead of the old no-ceiling reap
      // that dropped m4 then re-added it from the replay burst (a flicker).
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
        makeMessage('m3', 3n),
        makeMessage('m4', 4n),
      ], false)
      store.liveTail.bump('a1', 4n)
      store.reconcileAuthoritativeTail('a1', 2n, 3n)
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2', 'm4'])
      expect(store.liveTail.get('a1')).toBe(4n)
      dispose()
    })
  })

  it('uses the resume cursor, NOT a reap-everything fallback, when reconcileAuthoritativeTail runs at CatchUpComplete with an indeterminate start tail', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // CatchUpComplete arrives with a DETERMINATE latest_seq (2) but an INDETERMINATE
      // start_tail_seq (-1, a failed worker readback). The handler now falls back to the
      // resume cursor (the loaded tail at subscribe, here 3) as the reap ceiling -- the
      // same bound catchUpStart uses -- so the live arrival m4 (seq above the resume
      // cursor) survives while the deleted-during-replay phantom m3 is still reaped.
      // Before the fix the handler passed `undefined`, reaping m4 AND clamping the
      // recorded tail to 2 -- losing the raced-in message (the line-620 reap-everything
      // behavior) until a later event re-discovered it.
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
        makeMessage('m3', 3n),
        makeMessage('m4', 4n),
      ], false)
      store.liveTail.bump('a1', 4n)
      const resumeCursor = 3n // = resumeTails.get(agentId) at subscribe
      store.reconcileAuthoritativeTail('a1', 2n, resumeCursor, true)
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2', 'm4'])
      expect(store.liveTail.get('a1')).toBe(4n) // live arrival's seq preserved, not clamped to 2
      expect(store.caughtUpToLiveTail('a1')).toBe(true)
      dispose()
    })
  })

  it('drops a live arrival beyond a catch-up gap in addMessage rather than tearing the window', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // Reconnect catch-up: a bounded WatchEvents replay has loaded only [1..50], while
      // CatchUpStart recorded the authoritative start-tail at 100 -- so seqs 51..100 are
      // KNOWN-but-unloaded. hasMoreNewer is false (the reader is following the tail, not
      // scrolled away), which the old hasMoreNewer-only guard treated as "caught up".
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m50', 50n),
      ], false)
      store.liveTail.bump('a1', 100n)
      expect(store.getLastSeq('a1')).toBe(50n)
      expect(store.state.hasMoreNewer.a1 ?? false).toBe(false)

      // A live message at seq 101 (beyond the known start-tail) arrives during catch-up.
      store.addMessage('a1', makeMessage('m101', 101n))

      // It must NOT splice into the window (which would leave a 51..100 gap below it with
      // the affordance wrongly clear and the forward-fill starting past the gap). It is
      // recorded in the live tail and left for catchUpToTail to forward-fill contiguously.
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm50'])
      expect(store.getLastSeq('a1')).toBe(50n)
      expect(store.liveTail.get('a1')).toBe(101n)
      // The window tail (50) still lags the recorded tail (101): the affordance stays lit.
      expect(store.caughtUpToLiveTail('a1')).toBe(false)
      dispose()
    })
  })

  it('keeps a contiguous replay frame within the known catch-up tail in addMessage', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // Same catch-up state: loaded [1..50], known tail 100, hasMoreNewer false.
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m50', 50n),
      ], false)
      store.liveTail.bump('a1', 100n)
      // The replay's next frame (seq 51, WITHIN the known tail) is the contiguous
      // continuation: it must be appended, not dropped as a beyond-tail arrival.
      store.addMessage('a1', makeMessage('m51', 51n))
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm50', 'm51'])
      expect(store.getLastSeq('a1')).toBe(51n)
      dispose()
    })
  })

  it('appends a contiguous live arrival at a followed tail in addMessage (no spurious catch-up drop)', () => {
    createRoot((dispose) => {
      const store = createChatStore()
      // Caught up: the recorded tail equals the window tail (no unfilled gap).
      store.setMessages('a1', [
        makeMessage('m1', 1n),
        makeMessage('m2', 2n),
      ], false)
      store.liveTail.bump('a1', 2n)
      store.addMessage('a1', makeMessage('m3', 3n))
      expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2', 'm3'])
      expect(store.caughtUpToLiveTail('a1')).toBe(true)
      dispose()
    })
  })

  describe('windowed pagination', () => {
    describe('setMessages with hasMore', () => {
      it('should set hasMoreOlder and initialLoadComplete', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
            makeMessage('m2', 2n),
          ], true)
          expect(store.hasOlderMessages('a1')).toBe(true)
          expect(store.isInitialLoadComplete('a1')).toBe(true)
          dispose()
        })
      })

      it('should default hasMore to false', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])
          expect(store.hasOlderMessages('a1')).toBe(false)
          expect(store.isInitialLoadComplete('a1')).toBe(true)
          dispose()
        })
      })
    })

    describe('getFirstSeq', () => {
      it('should return first message seq', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 5n),
            makeMessage('m2', 6n),
          ])
          expect(store.getFirstSeq('a1')).toBe(5n)
          dispose()
        })
      })

      it('should return 0n for empty agent', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          expect(store.getFirstSeq('a1')).toBe(0n)
          dispose()
        })
      })
    })

    describe('getLastSeq', () => {
      it('should return last message seq', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 5n),
            makeMessage('m2', 10n),
          ])
          expect(store.getLastSeq('a1')).toBe(10n)
          dispose()
        })
      })

      it('should return 0n for empty agent', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          expect(store.getLastSeq('a1')).toBe(0n)
          dispose()
        })
      })
    })

    describe('trimOldestEnd (background-tab cap)', () => {
      // The "trims oldest, keeps newest" happy path lives in the
      // 'trimNewestEnd / trimOldestEnd' describe below; this guards the
      // below-threshold no-op that the background-tab cap relies on.
      it('should not trim when below threshold', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          const messages = Array.from({ length: 100 }, (_, i) =>
            makeMessage(`m${i}`, BigInt(i + 1)))
          store.setMessages('a1', messages)
          store.trimOldestEnd('a1', 150)
          expect(store.getMessages('a1')).toHaveLength(100)
          dispose()
        })
      })
    })

    describe('trimBackgroundAgentsToBudget', () => {
      it('trims background agents in LRU order while never trimming visible agents', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          for (const [id, count] of [['vis', 1000], ['old', 700], ['mid', 700], ['recent', 700]] as const) {
            store.setMessages(id, Array.from({ length: count }, (_, i) =>
              makeMessage(`${id}-${i}`, BigInt(i + 1))))
          }

          // Total background = 2100, budget = 1500: trims 'old' (700 -> 50) -> total 1450 <= 1500.
          store.trimBackgroundAgentsToBudget(new Set(['vis']), 1500, ['old', 'mid', 'recent'])

          expect(store.getMessages('vis')).toHaveLength(1000)
          expect(store.getMessages('old')).toHaveLength(50)
          expect(store.getMessages('mid')).toHaveLength(700)
          expect(store.getMessages('recent')).toHaveLength(700)
          dispose()
        })
      })

      it('enforces the global ceiling even when every background agent is already under the per-tab cap', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          for (const id of ['bg-1', 'bg-2', 'bg-3']) {
            store.setMessages(id, Array.from({ length: 40 }, (_, i) =>
              makeMessage(`${id}-${i}`, BigInt(i + 1))))
          }

          // Total = 120, budget = 70: trims bg-1 (40 -> 0) and bg-2 (40 -> 30) -> total 70.
          store.trimBackgroundAgentsToBudget(new Set(), 70, ['bg-1', 'bg-2', 'bg-3'])

          expect(store.getMessages('bg-1')).toHaveLength(0)
          expect(store.getMessages('bg-2')).toHaveLength(30)
          expect(store.getMessages('bg-3')).toHaveLength(40)
          dispose()
        })
      })

      it('resets a background agent trimmed to zero messages back to cold state so return reloads history', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          for (const id of ['bg-1', 'bg-2']) {
            store.setMessages(id, Array.from({ length: 40 }, (_, i) =>
              makeMessage(`${id}-${i}`, BigInt(i + 1))))
          }
          store.trimNewestEnd('bg-1', 35)
          store.saveViewportScrollForRemount('bg-1', {
            anchor: { id: 'bg-1-5', offsetWithinRow: 12, seq: 6n },
            atBottom: false,
            hasMoreNewer: true,
          })
          expect(store.isInitialLoadComplete('bg-1')).toBe(true)
          expect(store.hasNewerMessages('bg-1')).toBe(true)
          expect(store.getResumeAfterSeq('bg-1')).toBe(40n)
          expect(store.viewportScroll.get('bg-1')).toBeDefined()

          // Total = 75, budget = 40: trims bg-1 (35 -> 0) and leaves bg-2 at 40.
          store.trimBackgroundAgentsToBudget(new Set(), 40, ['bg-1', 'bg-2'])

          expect(store.getMessages('bg-1')).toHaveLength(0)
          expect(store.isInitialLoadComplete('bg-1')).toBe(false)
          expect(store.hasOlderMessages('bg-1')).toBe(false)
          expect(store.hasNewerMessages('bg-1')).toBe(false)
          expect(store.isTailFillDeferred('bg-1')).toBe(false)
          expect(store.getResumeAfterSeq('bg-1')).toBe(0n)
          expect(store.viewportScroll.get('bg-1')).toBeUndefined()

          // Non-evicted background agent retains its loaded state.
          expect(store.getMessages('bg-2')).toHaveLength(40)
          expect(store.isInitialLoadComplete('bg-2')).toBe(true)
          expect(store.getResumeAfterSeq('bg-2')).toBe(40n)
          dispose()
        })
      })
    })

    describe('trimOldestToViewport', () => {
      // A window well over the ceiling so each clamp boundary actually trims.
      const fill = (store: ReturnType<typeof createChatStore>, n: number) =>
        store.setMessages('a1', Array.from({ length: n }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))

      it('applies the normal cap when keepNewest is below it (following the tail)', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          fill(store, 400)
          store.trimOldestToViewport('a1', 0) // following: no viewport to protect
          const trimmed = store.getMessages('a1')
          expect(trimmed).toHaveLength(LIVE_TAIL_MESSAGE_LIMIT)
          expect(trimmed.at(-1)!.seq).toBe(400n)
          dispose()
        })
      })

      it('floats the cap up to protect the viewport when keepNewest is between cap and ceiling', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          fill(store, 400)
          store.trimOldestToViewport('a1', 220)
          const trimmed = store.getMessages('a1')
          expect(trimmed).toHaveLength(220) // kept more than the cap so the reader's rows survive
          expect(trimmed[0]?.seq).toBe(181n)
          expect(trimmed.at(-1)!.seq).toBe(400n)
          dispose()
        })
      })

      it('clamps to the hard ceiling when keepNewest would exceed it (pathological pinned reader)', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          fill(store, RETAINED_MESSAGE_LIMIT + 300) // over the ceiling so the clamp trims
          store.trimOldestToViewport('a1', RETAINED_MESSAGE_LIMIT + 999) // keepNewest beyond the ceiling
          expect(store.getMessages('a1')).toHaveLength(RETAINED_MESSAGE_LIMIT)
          dispose()
        })
      })
    })

    describe('viewport save/restore', () => {
      it('should save and retrieve viewport scroll state', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          const scroll = {
            anchor: { id: 'm42', offsetWithinRow: 120 },
            atBottom: false,
            hasMoreNewer: false,
          }
          store.viewportScroll.set('a1', scroll)
          expect(store.viewportScroll.get('a1')).toEqual(scroll)
          dispose()
        })
      })

      it('should save at-bottom state', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          const scroll = { atBottom: true, hasMoreNewer: false }
          store.viewportScroll.set('a1', scroll)
          expect(store.viewportScroll.get('a1')).toEqual(scroll)
          dispose()
        })
      })

      it('should clear saved viewport scroll state', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.viewportScroll.set('a1', {
            anchor: { id: 'm1', offsetWithinRow: 120 },
            atBottom: false,
            hasMoreNewer: true,
          })
          store.viewportScroll.clear('a1')
          expect(store.viewportScroll.get('a1')).toBeUndefined()
          dispose()
        })
      })

      it('should return undefined for unsaved agent', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          expect(store.viewportScroll.get('unknown')).toBeUndefined()
          dispose()
        })
      })

      it('persists while the chat window is live when saveViewportScrollForRemount runs', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // A loaded window marks the agent's chat as live (initialLoadComplete).
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ], true)
          const scroll = {
            anchor: { id: 'm1', offsetWithinRow: 40 },
            atBottom: false,
            hasMoreNewer: false,
          }
          store.saveViewportScrollForRemount('a1', scroll)
          expect(store.viewportScroll.get('a1')).toEqual(scroll)
          dispose()
        })
      })

      it('skips a window that never finished its initial load when saveViewportScrollForRemount runs', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // No setMessages: initialLoadComplete is ABSENT (not merely deleted). A cold
          // window with no anchorable history has no reader position worth persisting, so
          // the gate skips it -- the falsy branch reached via a missing flag, not a reap.
          store.saveViewportScrollForRemount('a1', { atBottom: true, hasMoreNewer: false })
          expect(store.viewportScroll.get('a1')).toBeUndefined()
          dispose()
        })
      })

      it('does NOT resurrect an entry for a reaped agent when saveViewportScrollForRemount runs', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ], true)
          // Agent close reaps the whole per-agent state first (forgetAgent), and the
          // ChatView unmount-save fires AFTER it -- the save must not leak an entry back.
          store.forgetAgent('a1')
          store.saveViewportScrollForRemount('a1', { atBottom: true, hasMoreNewer: false })
          expect(store.viewportScroll.get('a1')).toBeUndefined()
          expect(store.viewportScroll.byAgent.a1).toBeUndefined()
          dispose()
        })
      })

      it('saves a live window whose TAB was scoped out (workspace switch) when saveViewportScrollForRemount runs', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // A workspace switch removes the tab (a tabStore concern) but never calls
          // forgetAgent, so the chat window stays live and the switch-away position must
          // survive for the switch-back restore -- the case a tabStore-liveness guard drops.
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ], true)
          const scroll = {
            anchor: { id: 'm1', offsetWithinRow: 8 },
            atBottom: false,
            hasMoreNewer: false,
          }
          store.saveViewportScrollForRemount('a1', scroll)
          expect(store.viewportScroll.get('a1')).toEqual(scroll)
          dispose()
        })
      })
    })

    describe('loadInitialMessages', () => {
      it('keeps the live arrival and settles a pending anchor when the cold page loses its only row', async () => {
        const store = createChatStore()
        const old = makeMessage('removed', 1n)
        const reply = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
        mockListAgentMessages.mockReturnValueOnce(reply.promise)

        const initial = store.loadInitialMessages('w1', 'a1')
        store.addMessage('a1', old)
        expect(store.retractMessages('a1', [1n])).toBe(true)
        store.addMessage('a1', makeMessage('arrival', 2n))
        reply.resolve({
          messages: [old],
          hasMore: false,
        })
        await initial

        expect(store.getMessages('a1').map(message => message.id)).toEqual(['arrival'])
        expect(store.isInitialLoadComplete('a1')).toBe(true)
        expect(store.hasPendingLatestAnchor('a1')).toBe(false)
      })

      it('does not restart the cold page when a live row changes the window', async () => {
        await createRoot(async (dispose) => {
          try {
            const store = createChatStore()
            const started = deferred<void>()
            const reply = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
            const applied = deferred<void>()
            mockListAgentMessages.mockImplementation(() => {
              started.resolve()
              return reply.promise
            })
            createEffect(() => {
              if (!store.isInitialLoadComplete('a1'))
                void store.loadInitialMessages('w1', 'a1').then(applied.resolve)
            })

            await started.promise
            store.addMessage('a1', makeMessage('arrival', 2n))
            reply.resolve({ messages: [], hasMore: false })
            await applied.promise

            expect(mockListAgentMessages).toHaveBeenCalledOnce()
            expect(store.getMessages('a1').map(message => message.id)).toEqual(['arrival'])
          }
          finally {
            dispose()
          }
        })
      })

      it('keeps concurrent resequences and newer supplemental content in the cold page', async () => {
        const store = createChatStore()
        const original = makeMessage('movement', 1n)
        const unchanged = makeMessage('unchanged-seq', 2n)
        store.addMessage('a1', original)
        store.addMessage('a1', unchanged)
        const reply = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
        mockListAgentMessages.mockReturnValueOnce(reply.promise)

        const initial = store.loadInitialMessages('w1', 'a1')
        store.addMessage('a1', makeReseq(original.id, 3n, original.seq))
        store.addMessage('a1', { ...unchanged, supplementalRevision: 2n })
        reply.resolve({
          messages: [
            original,
            { ...unchanged, supplementalRevision: 1n },
          ],
          hasMore: false,
        })
        await initial

        expect(store.getMessages('a1').map(message => [message.id, message.seq, message.supplementalRevision])).toEqual([
          [unchanged.id, 2n, 2n],
          [original.id, 3n, 0n],
        ])
      })

      it('should fetch and set messages with hasMore', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const messages = Array.from({ length: 50 }, (_, i) =>
            makeMessage(`m${i}`, BigInt(i + 1)))
          mockListAgentMessages.mockResolvedValueOnce({ messages, hasMore: true })

          await store.loadInitialMessages('w1', 'a1')
          expect(store.getMessages('a1')).toHaveLength(50)
          expect(store.hasOlderMessages('a1')).toBe(true)
          expect(store.isInitialLoadComplete('a1')).toBe(true)
          expect(mockListAgentMessages).toHaveBeenCalledWith('w1', { agentId: 'a1', anchor: MessagePageAnchor.LATEST, limit: MESSAGE_PAGE_LIMIT }, {
            signal: expect.any(AbortSignal),
          })
          dispose()
        })
      })

      it('should skip if already loaded', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          mockListAgentMessages.mockResolvedValueOnce({
            messages: [
              makeMessage('m1', 1n),
            ],
            hasMore: false,
          })

          await store.loadInitialMessages('w1', 'a1')
          const callCount = mockListAgentMessages.mock.calls.length

          await store.loadInitialMessages('w1', 'a1')
          expect(mockListAgentMessages).toHaveBeenCalledTimes(callCount) // No new call
          dispose()
        })
      })

      it('should track fetching state', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          let resolveFn: (value: unknown) => void
          const promise = new Promise(resolve => (resolveFn = resolve))
          mockListAgentMessages.mockReturnValueOnce(promise)

          const loadPromise = store.loadInitialMessages('w1', 'a1')
          expect(store.isFetchingOlder('a1')).toBe(true)

          resolveFn!({ messages: [], hasMore: false })
          await loadPromise

          expect(store.isFetchingOlder('a1')).toBe(false)
          dispose()
        })
      })
    })

    it('keeps the page fence after the producing watch handle retires', async () => {
      const store = createChatStore()
      const handle = {
        update: vi.fn(),
        close: vi.fn(),
        onEvent: vi.fn(),
        onEnd: vi.fn(),
        onError: vi.fn(),
      }
      store.setMessages('a1', [
        makeMessage('loaded', 10n),
      ], true)
      const retracted = makeLandmarkMessage('off-window', 8n, LandmarkKind.USER_MESSAGE)
      const older = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
      mockListAgentMessages.mockReturnValueOnce(older.promise)
      const page = store.loadOlderMessages('w1', 'a1')
      const observer = vi.fn()
      const unsubscribe = store.subscribeWindowChanges('a1', observer)

      const rev = store.landmarks.liveRevision('a1')
      store.retractMessages('a1', [8n], handle)
      expect(store.landmarks.liveRevision('a1')).toBe(rev + 1)
      expect(store.isMessageRetracted('a1', 8n, handle)).toBe(true)
      expect(observer.mock.calls[0]?.[0]?.includes(retracted)).toBe(true)
      store.retireWatchHandle(handle)
      expect(store.isMessageRetracted('a1', 8n, handle)).toBe(false)
      older.resolve({
        messages: [
          makeMessage('older-survivor', 7n),
          retracted,
        ],
        hasMore: false,
      })
      await page

      expect(store.getMessages('a1').map(message => message.seq)).toEqual([7n, 10n])
      expect(store.landmarks.get('a1').landmarks).toEqual([])
      unsubscribe()
    })

    it('keeps a stale latest page from restoring a row reaped by catch-up', async () => {
      const store = createChatStore()
      const surviving = makeMessage('surviving', 1n)
      const retracted = makeMessage('retracted', 9n)
      store.setMessages('a1', [surviving, retracted])
      const latest = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
      mockListAgentMessages.mockReturnValueOnce(latest.promise)
      const page = store.jumpToLatestMessages('w1', 'a1')

      store.reconcileAuthoritativeTail('a1', 1n, 9n)
      expect(store.getMessages('a1').map(message => message.seq)).toEqual([1n])
      latest.resolve({
        messages: [surviving, retracted],
        hasMore: false,
      })
      await page

      expect(store.getMessages('a1').map(message => message.seq)).toEqual([1n])
    })

    describe('refreshLoadedMessages', () => {
      it('reports an unavailable revision after applying other retained changes', async () => {
        const store = createChatStore()
        const unavailable = makeMessage('unavailable', 7n)
        const revised = {
          ...makeMessage('revised', 9n),
          supplementalRevision: 1n,
        }
        store.setMessages('a1', [
          unavailable,
          makeMessage('removed', 8n),
          makeMessage('revised', 9n),
        ])
        mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
          checkedMessages: 3,
          unavailableSeqs: [7n],
          retractedSeqs: [8n],
          revisedMessages: [revised],
        }))

        await expect(store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)).rejects.toThrow('Some revised chat messages could not be loaded.')

        expect(store.getMessages('a1')).toEqual([unavailable, revised])
      })

      it('limits continuation work and grows the request again when replies fit', async () => {
        const store = createChatStore()
        const rows = Array.from({ length: RETAINED_MESSAGE_LIMIT }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1)))
        store.setMessages('a1', rows)
        const widths: number[] = []
        let checked = 0
        mockReconcileAgentMessages.mockImplementation(async (_worker: string, request: { retained: RetainedMessageRevision[] }) => {
          const { retained } = request
          widths.push(retained.length)
          expect(retained[0]?.seq).toBe(BigInt(checked + 1))
          const count = checked < 5
            ? 1
            : retained.length
          const revisedMessages = rows.slice(checked, checked + count).map(row => ({ ...row, supplementalRevision: 1n }))
          checked += count
          return create(ReconcileAgentMessagesResponseSchema, { checkedMessages: count, revisedMessages })
        })

        await store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)

        expect(checked).toBe(rows.length)
        expect(widths.slice(0, 7)).toEqual([
          RETAINED_MESSAGE_LIMIT,
          2,
          2,
          2,
          2,
          2,
          4,
        ])
        expect(widths.reduce((total, width) => total + width, 0)).toBeLessThanOrEqual(3 * rows.length)
        expect(store.getMessages('a1').filter(message => message.supplementalRevision === 1n)).toHaveLength(rows.length)
      })

      it('refreshes a cached turn-end label after a revision-only reply', async () => {
        const cache = createLandmarkLabelCache()
        const store = createChatStore({ landmarkLabels: cache })
        function assistantText(text: string) {
          return new TextEncoder().encode(JSON.stringify({
            type: 'assistant',
            message: {
              content: [
                { type: 'text', text },
              ],
            },
          }))
        }
        const first = create(AgentChatMessageSchema, {
          id: 'body',
          seq: 1n,
          source: MessageSource.AGENT,
          agentProvider: AgentProvider.CLAUDE_CODE,
          content: assistantText('Before revision'),
          contentCompression: ContentCompression.NONE,
        })
        const end = {
          ...makeLandmarkMessage('end', 2n, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
          agentProvider: AgentProvider.CLAUDE_CODE,
        }
        store.setMessages('a1', [first, end])
        const warm = () => cache.warm('a1', [
          { seq: 2n, kind: LandmarkKind.TURN_END, floorSeq: 0n },
        ], {
          peek: () => undefined,
          loadedEndingAt: (seq, count) => store.getLoadedMessagesEndingAt('a1', seq, count),
          fetchMessages: async () => { throw new Error('The label must read the loaded window.') },
        })
        await warm()
        expect(cache.get('a1', 2n)).toContain('Before revision')
        mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
          checkedMessages: 2,
          revisedMessages: [
            {
              ...first,
              content: assistantText('After revision'),
              supplementalRevision: 1n,
            },
          ],
        }))

        await store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)
        await warm()

        expect(cache.get('a1', 2n)).toContain('After revision')
      })

      it('stops after an in-flight page when the retained window moves out of range', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const rows = Array.from({ length: 100 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1)))
          store.setMessages('a1', rows)
          const first = deferred<ReconcileAgentMessagesResponse>()
          mockReconcileAgentMessages.mockReturnValueOnce(first.promise)

          const refresh = store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)
          store.setMessages('a1', [
            makeMessage('new-window', 200n),
          ])
          first.resolve(create(ReconcileAgentMessagesResponseSchema, { checkedMessages: MESSAGE_PAGE_LIMIT }))
          await refresh

          expect(mockReconcileAgentMessages).toHaveBeenCalledTimes(1)
          expect(store.getLastSeq('a1')).toBe(200n)
          dispose()
        })
      })

      it('updates every loaded page without adding new rows or changing pagination', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const rows = Array.from({ length: MESSAGE_PAGE_LIMIT + 2 }, (_, index) => makeMessage(`m${index}`, BigInt(index + 100)))
          store.setMessages('a1', rows, true)
          const revised = rows.map(message => ({ ...message, supplementalRevision: 1n, completion: MessageCompletion.INTERRUPTED }))
          mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
            checkedMessages: MESSAGE_PAGE_LIMIT,
            revisedMessages: revised.slice(0, MESSAGE_PAGE_LIMIT),
          }))
          mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
            checkedMessages: 2,
            revisedMessages: [
              ...revised.slice(MESSAGE_PAGE_LIMIT),
              makeMessage('outside', 9999n),
            ],
          }))
          const signal = new AbortController().signal
          await store.refreshLoadedMessages('w1', 'a1', signal)
          expect(store.getMessages('a1').map(message => message.id)).toEqual(rows.map(message => message.id))
          expect(store.getMessages('a1').every(message => message.completion === MessageCompletion.INTERRUPTED && message.supplementalRevision === 1n)).toBe(true)
          expect(store.hasOlderMessages('a1')).toBe(true)
          expect(store.hasNewerMessages('a1')).toBe(false)
          expect(mockReconcileAgentMessages).toHaveBeenNthCalledWith(1, 'w1', {
            agentId: 'a1',
            retained: rows.map(({ seq, supplementalRevision }) => ({ seq, supplementalRevision })),
          }, { signal })
          expect(mockReconcileAgentMessages).toHaveBeenNthCalledWith(2, 'w1', {
            agentId: 'a1',
            retained: rows.slice(MESSAGE_PAGE_LIMIT).map(({ seq, supplementalRevision }) => ({ seq, supplementalRevision })),
          }, { signal })
          dispose()
        })
      })

      it('retracts missing sequences in a sparse retained window', async () => {
        const store = createChatStore()
        const first = makeMessage('first', 10n)
        const middle = makeMessage('middle', 20n)
        store.setMessages('a1', [
          first,
          makeMessage('removed-middle', 15n),
          middle,
          makeMessage('removed-tail', 30n),
        ], true)
        mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
          checkedMessages: 4,
          retractedSeqs: [15n, 30n],
        }))

        await store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)

        expect(store.getMessages('a1').map(message => message.seq)).toEqual([10n, 20n])
        expect(store.hasOlderMessages('a1')).toBe(true)
      })

      it('marks an empty window for workspace recovery after the last retained row is retracted', async () => {
        const store = createChatStore()
        store.setMessages('a1', [
          makeMessage('removed', 10n),
        ], true)
        mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
          checkedMessages: 1,
          retractedSeqs: [10n],
        }))

        await store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)

        expect(store.getMessages('a1')).toEqual([])
        expect(store.hasPendingLatestAnchor('a1')).toBe(true)
        expect(mockListAgentMessages).not.toHaveBeenCalled()
      })

      it('reports a missing captured row after concurrent window eviction', async () => {
        const store = createChatStore()
        const removed = makeMessage('evicted-while-refreshing', 10n)
        const surviving = makeMessage('surviving', 11n)
        store.setMessages('a1', [
          removed,
          surviving,
        ])
        const retracted = vi.fn()
        const unsubscribe = store.subscribeWindowChanges('a1', (change) => {
          if (change.kind === 'retraction' && change.includes(removed))
            retracted()
        })
        const reply = deferred<ReconcileAgentMessagesResponse>()
        mockReconcileAgentMessages.mockReturnValueOnce(reply.promise)
        const refresh = store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)
        store.trimOldestEnd('a1', 1)
        expect(retracted).not.toHaveBeenCalled()
        reply.resolve(create(ReconcileAgentMessagesResponseSchema, {
          checkedMessages: 2,
          retractedSeqs: [10n],
        }))
        await refresh

        expect(retracted).toHaveBeenCalledOnce()
        expect(store.getMessages('a1').map(row => row.id)).toEqual(['surviving'])
        unsubscribe()
      })

      it('keeps a newer live revision and excludes rows removed during the refresh', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const first = makeMessage('first', 10n)
          const second = makeMessage('second', 11n)
          store.setMessages('a1', [first, second], true)
          const reply = deferred<ReconcileAgentMessagesResponse>()
          mockReconcileAgentMessages.mockReturnValueOnce(reply.promise)
          const refresh = store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)
          store.setMessages('a1', [
            { ...second, supplementalRevision: 3n, completion: MessageCompletion.ERROR },
          ], true)
          reply.resolve(create(ReconcileAgentMessagesResponseSchema, {
            checkedMessages: 2,
            revisedMessages: [
              { ...first, supplementalRevision: 1n },
              { ...second, supplementalRevision: 2n, completion: MessageCompletion.COMPLETE },
            ],
          }))
          await refresh
          expect(store.getMessages('a1').map(message => [message.id, message.supplementalRevision, message.completion]))
            .toEqual([
              ['second', 3n, MessageCompletion.ERROR],
            ])
          dispose()
        })
      })

      it('refuses a replacement identity at the same sequence', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const original = makeMessage('first', 10n)
          store.setMessages('a1', [original])
          mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
            checkedMessages: 1,
            revisedMessages: [
              {
                ...makeMessage('another', 10n),
                supplementalRevision: 1n,
              },
            ],
          }))
          await store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)
          expect(store.getMessages('a1').map(message => message.id)).toEqual(['first'])
          dispose()
        })
      })

      it('discards a late response when the full watch is retired', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const original = makeMessage('first', 10n)
          store.setMessages('a1', [original])
          const reply = deferred<ReconcileAgentMessagesResponse>()
          mockReconcileAgentMessages.mockReturnValueOnce(reply.promise)
          const owner = new AbortController()
          const refresh = store.refreshLoadedMessages('w1', 'a1', owner.signal)
          owner.abort()
          reply.resolve(create(ReconcileAgentMessagesResponseSchema, {
            checkedMessages: 1,
            revisedMessages: [
              { ...original, supplementalRevision: 1n },
            ],
          }))
          await refresh
          expect(store.getMessages('a1')[0]?.supplementalRevision).toBe(0n)
          dispose()
        })
      })

      it('leaves the window intact after a request failure', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('first', 10n),
          ])
          mockReconcileAgentMessages.mockRejectedValueOnce(new Error('revision read unavailable'))
          await expect(store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)).rejects.toThrow('revision read unavailable')
          expect(store.getMessages('a1').map(message => message.id)).toEqual(['first'])
          expect(store.isFetchingOlder('a1')).toBe(false)
          expect(store.isFetchingNewer('a1')).toBe(false)
          dispose()
        })
      })

      it.each([0, -1, 3])('rejects a reply that claims to check %i of two retained rows', async (checkedMessages) => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('first', 10n),
            makeMessage('last', 12n),
          ])
          mockReconcileAgentMessages.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
            checkedMessages,
            retractedSeqs: [10n],
          }))
          await expect(store.refreshLoadedMessages('w1', 'a1', new AbortController().signal)).rejects.toThrow('invalid checked count')
          expect(store.getMessages('a1').map(message => message.id)).toEqual(['first', 'last'])
          dispose()
        })
      })

      it('does not fetch an empty window or an already retired watch', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const owner = new AbortController()
          await store.refreshLoadedMessages('w1', 'a1', owner.signal)
          store.setMessages('a1', [
            makeMessage('first', 10n),
          ])
          owner.abort()
          await store.refreshLoadedMessages('w1', 'a1', owner.signal)
          expect(mockListAgentMessages).not.toHaveBeenCalled()
          expect(mockReconcileAgentMessages).not.toHaveBeenCalled()
          dispose()
        })
      })
    })

    describe('loadOlderMessages', () => {
      it('should prepend older messages', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          // Set initial messages (seq 51-100)
          const initial = Array.from({ length: 50 }, (_, i) =>
            makeMessage(`m${i + 50}`, BigInt(i + 51)))
          store.setMessages('a1', initial, true)

          // Mock older messages (seq 1-50)
          const older = Array.from({ length: 50 }, (_, i) =>
            makeMessage(`m${i}`, BigInt(i + 1)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: older, hasMore: false })

          await store.loadOlderMessages('w1', 'a1')
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(100)
          expect(msgs[0]?.seq).toBe(1n)
          expect(msgs[99]?.seq).toBe(100n)
          expect(store.hasOlderMessages('a1')).toBe(false)
          expect(mockListAgentMessages).toHaveBeenCalledWith('w1', {
            agentId: 'a1',
            anchor: MessagePageAnchor.BEFORE,
            cursorSeq: 51n,
            limit: MESSAGE_PAGE_LIMIT,
          }, {
            signal: expect.any(AbortSignal),
          })
          dispose()
        })
      })

      it('should not fetch when hasMoreOlder is false', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ], false)

          const callCount = mockListAgentMessages.mock.calls.length
          await store.loadOlderMessages('w1', 'a1')
          expect(mockListAgentMessages).toHaveBeenCalledTimes(callCount)
          dispose()
        })
      })

      it('should not fetch when already fetching', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const initial = [
            makeMessage('m1', 10n),
          ]
          store.setMessages('a1', initial, true)

          let resolveFn: (value: unknown) => void
          const promise = new Promise(resolve => (resolveFn = resolve))
          mockListAgentMessages.mockReturnValueOnce(promise)

          const loadPromise = store.loadOlderMessages('w1', 'a1')
          const callCount = mockListAgentMessages.mock.calls.length

          // Second call should be a no-op
          await store.loadOlderMessages('w1', 'a1')
          expect(mockListAgentMessages).toHaveBeenCalledTimes(callCount)

          resolveFn!({ messages: [], hasMore: false })
          await loadPromise
          dispose()
        })
      })

      it('should deduplicate overlapping seqs', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m5', 5n),
            makeMessage('m6', 6n),
          ], true)

          // Return messages that overlap with existing ones
          const older = [
            makeMessage('m4', 4n),
            makeMessage('m5_dup', 5n),
          ]
          mockListAgentMessages.mockResolvedValueOnce({ messages: older, hasMore: false })

          await store.loadOlderMessages('w1', 'a1')
          const msgs = store.getMessages('a1')
          // Should have m4, m5, m6 — not m5_dup
          expect(msgs).toHaveLength(3)
          expect(msgs[0]?.seq).toBe(4n)
          expect(msgs[1]?.seq).toBe(5n)
          expect(msgs[2]?.seq).toBe(6n)
          dispose()
        })
      })
    })

    describe('catchUpToTail', () => {
      it('publishes one ordered page and exposes stable prefixes to synchronous observers', () => {
        const published: bigint[][] = []
        const observed: AgentChatMessage[][] = []
        const lastRows: bigint[] = []
        let observedTail: (() => bigint) | undefined
        const { store, dispose } = createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])
          createEffect(() => {
            published.push(store.getMessages('a1').map(row => row.seq))
          })
          const owner = getOwner()
          store.subscribeMessages('a1', () => {
            const lastSeq = store.getLastSeq('a1')
            if (lastSeq === 2n)
              observedTail = runWithOwner(owner, () => createMemo(() => store.getLastSeq('a1')))
            observed.push(store.getMessages('a1'))
            lastRows.push(store.getLoadedMessageBySeq('a1', lastSeq)!.seq)
          })
          return { store, dispose }
        })
        const initial = store.getMessages('a1')[0]

        store.addMessagePage('a1', [
          makeMessage('m2', 2n),
          makeMessage('m3', 3n),
          makeMessage('m4', 4n),
        ])

        expect(published).toEqual([
          [1n],
          [1n, 2n, 3n, 4n],
        ])
        expect(observed.map(prefix => prefix.map(row => row.seq))).toEqual([
          [1n],
          [1n, 2n],
          [1n, 2n, 3n],
        ])
        expect(lastRows).toEqual([1n, 2n, 3n])
        expect(observedTail?.()).toBe(4n)
        expect(store.getMessages('a1')[0]).toBe(initial)
        dispose()
      })

      it('keeps a saved prefix detached when insertion falls back on a collision', () => {
        const store = createChatStore()
        store.setMessages('a1', [
          makeMessage('first', 1n),
        ])
        const original = store.getMessages('a1')[0]
        let prefix: AgentChatMessage[] | undefined
        store.subscribeMessages('a1', (message) => {
          if (message.id === 'collision')
            prefix = store.getMessages('a1')
        })

        store.addMessagePage('a1', [
          makeMessage('second', 2n),
          makeMessage('collision', 2n),
        ])

        expect(prefix?.map(row => row.id)).toEqual(['first', 'second'])
        expect(prefix?.[0]).toBe(original)
        expect(store.getMessages('a1')[0]).toBe(original)
      })

      it('applies ordinary duplicate and resequence rules when a page stops appending', () => {
        const store = createChatStore()
        store.setMessages('a1', [
          makeMessage('old', 1n),
        ])
        store.addMessagePage('a1', [
          makeMessage('first', 2n),
          makeMessage('colliding', 2n),
          {
            ...makeMessage('old', 3n),
            previousSeq: 1n,
          },
          makeMessage('last', 4n),
        ])

        expect(store.getMessages('a1').map(row => [row.id, row.seq])).toEqual([
          ['first', 2n],
          ['old', 3n],
          ['last', 4n],
        ])
      })
      it('should fetch a single batch of newer messages', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          // Pre-load messages seq 1-50
          const initial = Array.from({ length: 50 }, (_, i) =>
            makeMessage(`m${i + 1}`, BigInt(i + 1)))
          store.setMessages('a1', initial)

          // Mock returns seq 51-75 with hasMore: false
          const newer = Array.from({ length: 25 }, (_, i) =>
            makeMessage(`m${i + 51}`, BigInt(i + 51)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: newer, hasMore: false })

          await store.catchUpToTail('w1', 'a1', 50n)
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(75)
          expect(msgs[0]?.seq).toBe(1n)
          expect(msgs[74]?.seq).toBe(75n)
          expect(mockListAgentMessages).toHaveBeenLastCalledWith('w1', {
            agentId: 'a1',
            anchor: MessagePageAnchor.AFTER,
            cursorSeq: 50n,
            limit: MESSAGE_PAGE_LIMIT,
          }, {
            signal: expect.any(AbortSignal),
          })
          dispose()
        })
      })

      it('should fetch multiple batches until hasMore is false', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          // Pre-load messages seq 1-50
          const initial = Array.from({ length: 50 }, (_, i) =>
            makeMessage(`m${i + 1}`, BigInt(i + 1)))
          store.setMessages('a1', initial)

          // First batch: seq 51-100, hasMore: true
          const batch1 = Array.from({ length: 50 }, (_, i) =>
            makeMessage(`m${i + 51}`, BigInt(i + 51)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: batch1, hasMore: true })

          // Second batch: seq 101-120, hasMore: false
          const batch2 = Array.from({ length: 20 }, (_, i) =>
            makeMessage(`m${i + 101}`, BigInt(i + 101)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: batch2, hasMore: false })

          await store.catchUpToTail('w1', 'a1', 50n)
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(120)
          expect(msgs[0]?.seq).toBe(1n)
          expect(msgs[119]?.seq).toBe(120n)

          // Verify two calls with correct cursors
          expect(mockListAgentMessages).toHaveBeenCalledTimes(2)
          expect(mockListAgentMessages).toHaveBeenNthCalledWith(1, 'w1', {
            agentId: 'a1',
            anchor: MessagePageAnchor.AFTER,
            cursorSeq: 50n,
            limit: MESSAGE_PAGE_LIMIT,
          }, {
            signal: expect.any(AbortSignal),
          })
          expect(mockListAgentMessages).toHaveBeenNthCalledWith(2, 'w1', {
            agentId: 'a1',
            anchor: MessagePageAnchor.AFTER,
            cursorSeq: 100n,
            limit: MESSAGE_PAGE_LIMIT,
          }, {
            signal: expect.any(AbortSignal),
          })
          dispose()
        })
      })

      it('should stop when abort signal is triggered', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])

          const controller = new AbortController()

          // First batch returns hasMore: true but we abort before the second
          const batch1 = Array.from({ length: 50 }, (_, i) =>
            makeMessage(`m${i + 2}`, BigInt(i + 2)))
          mockListAgentMessages.mockImplementation(async () => {
            // Abort after the first call completes
            controller.abort()
            return { messages: batch1, hasMore: true }
          })

          await store.catchUpToTail('w1', 'a1', 1n, controller.signal)

          // Should have made only one call because signal was aborted
          expect(mockListAgentMessages).toHaveBeenCalledTimes(1)
          dispose()
        })
      })

      it('discards an in-flight page when a user fetch supersedes the catch-up', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ]) // at tail, hasMoreNewer=false

          // Hold catch-up's first AFTER page pending so a user fetch can supersede
          // it mid-flight.
          let resolveCatchUp: (v: { messages: AgentChatMessage[], hasMore: boolean }) => void = () => {}
          const catchUpPage = new Promise<{ messages: AgentChatMessage[], hasMore: boolean }>((res) => {
            resolveCatchUp = res
          })
          mockListAgentMessages
            .mockReturnValueOnce(catchUpPage) // catch-up's first page (stays pending)
            .mockResolvedValueOnce({
              messages: [
                makeMessage('m1', 1n),
              ],
              hasMore: false,
            }) // jump's LATEST
            .mockResolvedValue({ messages: [], hasMore: false })

          const catchUpDone = store.catchUpToTail('w1', 'a1', 1n)
          await Promise.resolve() // let catch-up reach its first await

          // A user jump-to-latest supersedes catch-up: beginHistoryFetch aborts the
          // catchUpAbort controller synchronously on the call.
          const jumpDone = store.jumpToLatestMessages('w1', 'a1')

          // Resolve catch-up's now-superseded page: it must be DISCARDED, not spliced
          // in behind the jump's fresh window.
          resolveCatchUp({
            messages: [
              makeMessage('m2', 2n),
              makeMessage('m3', 3n),
            ],
            hasMore: true,
          })
          await catchUpDone
          await jumpDone

          const ids = store.getMessages('a1').map(m => m.id)
          expect(ids).not.toContain('m2')
          expect(ids).not.toContain('m3')
          expect(ids).toContain('m1')
          dispose()
        })
      })

      it('should handle no new messages', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])

          mockListAgentMessages.mockResolvedValueOnce({ messages: [], hasMore: false })

          await store.catchUpToTail('w1', 'a1', 1n)
          expect(store.getMessages('a1')).toHaveLength(1)
          expect(mockListAgentMessages).toHaveBeenCalledTimes(1)
          dispose()
        })
      })

      it('jump-to-latest settles the recorded tail when a chased seq has vanished (stalled)', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])
          // A live message at seq 5 was observed (recorded) then DELETED while we were
          // scrolled away, so the server can no longer give it back.
          store.liveTail.bump('a1', 5n)
          // LATEST re-anchors at [1,2,3]; every AFTER page is empty (seq 5 is gone).
          mockListAgentMessages.mockImplementation(async (_w: string, req: { anchor: MessagePageAnchor }) => {
            if (req.anchor === MessagePageAnchor.LATEST) {
              return {
                messages: [
                  makeMessage('m1', 1n),
                  makeMessage('m2', 2n),
                  makeMessage('m3', 3n),
                ],
                hasMore: false,
              }
            }
            return { messages: [], hasMore: false } // the vanished seq is unreachable
          })

          await store.jumpToLatestMessages('w1', 'a1')

          // A stalled round clamps the recorded tail DOWN to the window, so the
          // "new messages below" affordance can resolve instead of wedging forever.
          expect(store.liveTail.get('a1')).toBe(3n)
          expect(store.caughtUpToLiveTail('a1')).toBe(true)
          dispose()
        })
      })

      it('jump-to-latest keeps hasMoreNewer (no clamp) when a broadcast storm outruns the fill bound', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])
          // The recorded tail sits far ahead and stays there (an ongoing storm).
          store.liveTail.bump('a1', 100n)
          // LATEST re-anchors at [1]; each AFTER page advances the window by exactly
          // one, so EVERY fill round makes progress yet never catches the tail.
          mockListAgentMessages.mockImplementation(async (_w: string, req: { anchor: MessagePageAnchor, cursorSeq?: bigint }) => {
            if (req.anchor === MessagePageAnchor.LATEST) {
              return {
                messages: [
                  makeMessage('m1', 1n),
                ],
                hasMore: false,
              }
            }
            const cursor = req.cursorSeq ?? 0n
            // retryDedupStall probes just below the recorded tail (~99): unreachable.
            if (cursor >= 50n)
              return { messages: [], hasMore: false }
            const next = cursor + 1n
            return {
              messages: [
                makeMessage(`m${next}`, next),
              ],
              hasMore: false,
            }
          })

          await store.jumpToLatestMessages('w1', 'a1')

          // Still short of the live tail after the bound, but the gap is REACHABLE:
          // the recorded tail is NOT clamped away and hasMoreNewer stays set so a
          // later loadNewerPage / reconnect reconcile can pull it contiguously.
          expect(store.hasNewerMessages('a1')).toBe(true)
          expect(store.liveTail.get('a1')).toBe(100n)
          expect(store.caughtUpToLiveTail('a1')).toBe(false)
          dispose()
        })
      })

      it('should be a no-op when scrolled away from the tail (hasMoreNewer)', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          // 200 messages, then trim the newest end so hasMoreNewer is set.
          store.setMessages('a1', Array.from({ length: 200 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 150)
          expect(store.hasNewerMessages('a1')).toBe(true)

          await store.catchUpToTail('w1', 'a1', store.getLastSeq('a1'))
          expect(mockListAgentMessages).not.toHaveBeenCalled()
          dispose()
        })
      })

      it('stops fetching in resumeDeferredTailFill when its WatchEvents signal is already aborted', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])
          // Arm the exhaustion-forced deferral: an ongoing broadcast storm (recorded tail
          // far ahead) where every AFTER page advances by one but never catches up, so the
          // bounded fill runs out of attempts while still advancing -> tailFillDeferred set.
          store.liveTail.bump('a1', 100n)
          mockListAgentMessages.mockImplementation(async (_w: string, req: { anchor: MessagePageAnchor, cursorSeq?: bigint }) => {
            if (req.anchor === MessagePageAnchor.LATEST) {
              return {
                messages: [
                  makeMessage('m1', 1n),
                ],
                hasMore: false,
              }
            }
            const cursor = req.cursorSeq ?? 0n
            if (cursor >= 50n)
              return { messages: [], hasMore: false }
            const next = cursor + 1n
            return {
              messages: [
                makeMessage(`m${next}`, next),
              ],
              hasMore: false,
            }
          })
          await store.jumpToLatestMessages('w1', 'a1')
          expect(store.isTailFillDeferred('a1')).toBe(true)

          // Resume with an ALREADY-ABORTED subscription signal (the workspace switched /
          // worker changed): the loop must abort after at most its first probe rather than
          // draining the storm against a worker the reader navigated away from.
          mockListAgentMessages.mockClear()
          const controller = new AbortController()
          controller.abort()
          await store.resumeDeferredTailFill('w1', 'a1', controller.signal)
          expect(mockListAgentMessages.mock.calls.length).toBeLessThanOrEqual(1)
          dispose()
        })
      })

      it('stops the loop when a concurrent trim flips hasMoreNewer mid-loop', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()
          // At the tail (hasMoreNewer false) with room to trim.
          store.setMessages('a1', [
            makeMessage('m1', 1n),
            makeMessage('m2', 2n),
            makeMessage('m3', 3n),
          ])
          expect(store.hasNewerMessages('a1')).toBe(false)

          // The first forward page reports more pages, but as it lands a
          // concurrent older-history load trims the newest end -> hasMoreNewer.
          mockListAgentMessages.mockImplementationOnce(async () => {
            store.trimNewestEnd('a1', 1) // window -> [m1], hasMoreNewer = true
            return {
              messages: [
                makeMessage('m4', 4n),
              ],
              hasMore: true,
            }
          })
          // A second iteration would consume this page; the loop must NOT reach it.
          mockListAgentMessages.mockResolvedValue({
            messages: [
              makeMessage('m99', 99n),
            ],
            hasMore: false,
          })

          await store.catchUpToTail('w1', 'a1', 3n)
          // Exactly one fetch: the re-checked hasMoreNewer broke the loop.
          expect(mockListAgentMessages).toHaveBeenCalledTimes(1)
          expect(store.getMessages('a1').some(m => m.id === 'm99')).toBe(false)
          dispose()
        })
      })

      it('caps each page at the CEILING (not the base), sparing a scrolled-up reader on reconnect', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()
          // Start at the tail with 100 messages.
          store.setMessages('a1', Array.from({ length: 100 }, (_, i) => makeMessage(`m${i + 1}`, BigInt(i + 1))))

          // Two forward pages exceed the base cap and fit below the ceiling.
          for (let p = 0; p < 2; p++) {
            const start = 101 + p * 50
            const page = Array.from({ length: 50 }, (_, i) => makeMessage(`m${start + i}`, BigInt(start + i)))
            mockListAgentMessages.mockResolvedValueOnce({ messages: page, hasMore: p === 0 })
          }

          await store.catchUpToTail('w1', 'a1', 100n)

          const msgs = store.getMessages('a1')
          // catch-up caps the oldest end at the CEILING, not the base -- consistent with
          // loadNewerPage -- so a reconnect replay never reaps a scrolled-up reader's
          // older buffer (nor the rows below their anchor). 200 is under the ceiling, so
          // nothing is trimmed; the window grows to 200 and stays bounded by the ceiling.
          expect(msgs).toHaveLength(200)
          expect(msgs.length).toBeLessThanOrEqual(RETAINED_MESSAGE_LIMIT)
          expect(msgs[0]?.seq).toBe(1n) // oldest kept -- not reaped to the base
          expect(msgs.at(-1)!.seq).toBe(200n)
          expect(store.getLastSeq('a1')).toBe(200n)
          dispose()
        })
      })

      it('caps at the CEILING when a reconnect replay genuinely exceeds it (live tail retained, oldest trimmed)', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()
          // Seed just under the ceiling (seq 1..1150).
          const seed = RETAINED_MESSAGE_LIMIT - 50
          store.setMessages('a1', Array.from({ length: seed }, (_, i) => makeMessage(`m${i + 1}`, BigInt(i + 1))))
          // Two forward pages take the window past the ceiling.
          for (let p = 0; p < 2; p++) {
            const start = seed + 1 + p * 50
            const pg = Array.from({ length: 50 }, (_, i) => makeMessage(`m${start + i}`, BigInt(start + i)))
            mockListAgentMessages.mockResolvedValueOnce({ messages: pg, hasMore: p === 0 })
          }

          await store.catchUpToTail('w1', 'a1', BigInt(seed))

          const msgs = store.getMessages('a1')
          // The per-page ceiling trim binds: the window is capped at the ceiling, the
          // newest rows (the live tail) are retained, and the oldest end is trimmed.
          expect(msgs).toHaveLength(RETAINED_MESSAGE_LIMIT)
          expect(msgs.at(-1)!.seq).toBe(BigInt(seed + 100)) // live tail kept
          expect(msgs[0]?.seq).toBeGreaterThan(1n) // oldest trimmed to the ceiling
          expect(store.hasOlderMessages('a1')).toBe(true)
          dispose()
        })
      })
    })

    describe('atWindowCeiling', () => {
      // The filler must stop a full page BEFORE the hard ceiling so its last allowed
      // fetch can't cross it and drop the live tail -- so the threshold is
      // CEILING - MESSAGE_PAGE_LIMIT.
      const threshold = RETAINED_MESSAGE_LIMIT - MESSAGE_PAGE_LIMIT

      it('trips a full page BEFORE the hard ceiling', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          expect(store.atWindowCeiling('a1')).toBe(false) // empty window
          store.setMessages('a1', Array.from({ length: threshold - 1 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          expect(store.atWindowCeiling('a1')).toBe(false) // one short of the page-margin threshold
          store.addMessage('a1', makeMessage('edge', BigInt(threshold)))
          expect(store.atWindowCeiling('a1')).toBe(true) // at CEILING - MESSAGE_PAGE_LIMIT
          dispose()
        })
      })
    })

    describe('trimNewestEnd / trimOldestEnd', () => {
      it('trims the newest end and sets hasMoreNewer when older history was loaded', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 200 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 150)
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(150)
          expect(msgs[0]?.seq).toBe(1n) // kept the oldest end
          expect(msgs.at(-1)!.seq).toBe(150n)
          expect(store.hasNewerMessages('a1')).toBe(true)
          dispose()
        })
      })

      it('trims the oldest end and sets hasMoreOlder when newer messages were appended', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 200 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimOldestEnd('a1', 150)
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(150)
          expect(msgs[0]?.seq).toBe(51n) // kept the newest end
          expect(msgs.at(-1)!.seq).toBe(200n)
          expect(store.hasOlderMessages('a1')).toBe(true)
          expect(store.hasNewerMessages('a1')).toBe(false)
          dispose()
        })
      })
    })

    describe('span index stays window-scoped', () => {
      it('drops span entries for messages trimmed out of the window', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          const filler = Array.from({ length: 198 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1)))
          const request = makeSpanMessage('op', 199n, 's-new', 'REQUEST')
          const result = makeSpanMessage('res', 200n, 's-new', 'RESULT')
          store.setMessages('a1', [...filler, request, result])
          // Indexed and resolvable while in the window.
          expect(storeContext(store, 'a1').request({ spanId: 's-new', agentSessionId: '' })?.resolved?.parentObject?.content).toBe('REQUEST')
          expect(storeContext(store, 'a1').result({ spanId: 's-new', agentSessionId: '' })?.resolved?.parentObject?.content).toBe('RESULT')
          // Trimming the newest end (older history loaded) evicts seq 199/200.
          store.trimNewestEnd('a1', 150)
          expect(store.getMessages('a1').some(m => m.spanId === 's-new')).toBe(false)
          // The span index must not retain the trimmed request and result. Otherwise,
          // it grows unbounded across a long scroll-through and leaks the messages.
          expect(storeContext(store, 'a1').request({ spanId: 's-new', agentSessionId: '' })?.resolved).toBeUndefined()
          expect(storeContext(store, 'a1').result({ spanId: 's-new', agentSessionId: '' })?.resolved).toBeUndefined()
          dispose()
        })
      })

      it('does not swap request/result when the request is prepended after its result', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          // Window holds only the tool_result (seq 51); its request (seq 50) is
          // older. With no request loaded yet, the insertion-order heuristic
          // initially files the result as the request.
          const result = makeSpanMessage('res', 51n, 's1', 'RESULT')
          const filler = Array.from({ length: 49 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 52)))
          store.setMessages('a1', [result, ...filler], true)
          // Scroll up: the older page carries the real request (seq 50).
          const request = makeSpanMessage('op', 50n, 's1', 'REQUEST')
          mockListAgentMessages.mockResolvedValueOnce({
            messages: [request],
            hasMore: false,
          })
          await store.loadOlderMessages('w1', 'a1')
          // After the prepend and reindex over the seq-ascending window, request and
          // result are correctly separated rather than swapped.
          expect(storeContext(store, 'a1').request({ spanId: 's1', agentSessionId: '' })?.resolved?.parentObject?.content).toBe('REQUEST')
          expect(storeContext(store, 'a1').result({ spanId: 's1', agentSessionId: '' })?.resolved?.parentObject?.content).toBe('RESULT')
          dispose()
        })
      })

      it('routes a tool_result that arrives before its tool_use by classification, not arrival order', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // Live (incremental addMessage) delivery, OUT OF ORDER: the result is
          // appended before its request and nothing triggers a reindex. Routing by
          // classification keeps the result on the result side rather than
          // misfiling it as the request (the old insertion-order heuristic would).
          store.addMessage('a1', makeToolResultSpan('res', 51n, 's1'))
          // With only the result seen, the request lookup is empty (not the result).
          expect(storeContext(store, 'a1').request({ spanId: 's1', agentSessionId: '' })?.resolved).toBeUndefined()
          expect(storeContext(store, 'a1').result({ spanId: 's1', agentSessionId: '' })?.resolved?.parentObject?.type).toBe('user')
          // The request arrives afterward (lower seq); it must land on the request side.
          store.addMessage('a1', makeToolUseSpan('op', 50n, 's1'))
          expect(storeContext(store, 'a1').request({ spanId: 's1', agentSessionId: '' })?.resolved?.parentObject?.type).toBe('assistant')
          expect(storeContext(store, 'a1').result({ spanId: 's1', agentSessionId: '' })?.resolved?.parentObject?.type).toBe('user')
          dispose()
        })
      })

      it('does not index a span for a message discarded by the seq dedup', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // A server tool_result occupies seq 51 (span s1).
          store.setMessages('a1', [
            makeToolResultSpan('res', 51n, 's1'),
          ])
          expect(storeContext(store, 'a1').result({ spanId: 's1', agentSessionId: '' })?.resolved?.parentObject?.type).toBe('user')
          // A re-broadcast arrives with the SAME seq under a DIFFERENT id and span.
          // addMessage's dedup short-circuit discards it (seq 51 already present),
          // so it never enters the window -- and its span (s2) must NOT be indexed,
          // or the lookup would resolve to a never-rendered message no reindex heals.
          store.addMessage('a1', makeToolResultSpan('res-dup', 51n, 's2'))
          expect(store.getMessages('a1').some(m => m.id === 'res-dup')).toBe(false)
          expect(storeContext(store, 'a1').result({ spanId: 's2', agentSessionId: '' })?.resolved).toBeUndefined()
          dispose()
        })
      })
    })

    describe('loadOlderMessages trims the newest end', () => {
      it('grows a single older page without trimming (below the ceiling)', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          // A modest window (seq 51..200): well under the ceiling, so a scroll-up
          // page GROWS the window instead of trimming back to the base -- this is
          // what lets the visible buffer accumulate in a hidden-heavy stretch.
          const initial = Array.from({ length: LIVE_TAIL_MESSAGE_LIMIT }, (_, i) => makeMessage(`m${i + 50}`, BigInt(i + 51)))
          store.setMessages('a1', initial, true)
          const older = Array.from({ length: 50 }, (_, i) => makeMessage(`o${i}`, BigInt(i + 1)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: older, hasMore: true })

          await store.loadOlderMessages('w1', 'a1')
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(LIVE_TAIL_MESSAGE_LIMIT + 50) // grew, not capped at the base
          expect(msgs[0]?.seq).toBe(1n)
          expect(msgs.at(-1)!.seq).toBe(200n) // newest NOT trimmed
          expect(store.hasNewerMessages('a1')).toBe(false) // nothing dropped from the newest end
          dispose()
        })
      })

      it('caps the window at the ceiling and sets hasMoreNewer once the buffer is full', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          // The scrolled-up buffer is already full (ceiling-sized, seq 51..1250).
          const initial = Array.from({ length: RETAINED_MESSAGE_LIMIT }, (_, i) => makeMessage(`m${i + 50}`, BigInt(i + 51)))
          store.setMessages('a1', initial, true)
          // Older page (seq 1..50) pushes total over the ceiling.
          const older = Array.from({ length: 50 }, (_, i) => makeMessage(`o${i}`, BigInt(i + 1)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: older, hasMore: true })

          await store.loadOlderMessages('w1', 'a1')
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(RETAINED_MESSAGE_LIMIT)
          expect(msgs[0]?.seq).toBe(1n) // kept the oldest end the user scrolled to
          expect(msgs.at(-1)!.seq).toBe(BigInt(RETAINED_MESSAGE_LIMIT))
          expect(store.hasNewerMessages('a1')).toBe(true) // newest end finally trimmed
          expect(store.hasOlderMessages('a1')).toBe(true)
          dispose()
        })
      })
    })

    describe('loadNewerPage (single page, scroll-down)', () => {
      it('uses the viewport limit for a landing refill and a full page for ordinary paging', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const rows = [
            makeMessage('first', 1n),
            makeMessage('known-tail', 3n),
          ]
          store.setMessages('a1', rows)
          store.trimNewestEnd('a1', 1)
          store.reportViewport('a1', 320, false)
          mockListAgentMessages
            .mockResolvedValueOnce({
              messages: [
                makeMessage('middle', 2n),
              ],
              hasMore: true,
            })
            .mockResolvedValueOnce({
              messages: [rows[1]],
              hasMore: false,
            })

          await store.loadNewerPage('w1', 'a1', 'landing-refill')
          await store.loadNewerPage('w1', 'a1')

          expect(mockListAgentMessages.mock.calls.map(([, request]) => request.limit)).toEqual([8, MESSAGE_PAGE_LIMIT])
          expect(store.getMessages('a1').map(row => row.seq)).toEqual([1n, 2n, 3n])
          dispose()
        })
      })

      it.each([9n, undefined])('fences a reaped off-window sequence with watch cursor %s', async (cursor) => {
        const store = createChatStore()
        const initial = makeMessage('loaded', 7n)
        store.setMessages('a1', [
          initial,
          makeMessage('was-off-window', 9n),
        ])
        store.trimNewestEnd('a1', 1)
        const reply = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
        mockListAgentMessages.mockReturnValueOnce(reply.promise)

        const loading = store.loadNewerPage('w1', 'a1')
        store.reconcileAuthoritativeTail('a1', 8n, cursor)
        reply.resolve({
          messages: [
            makeMessage('surviving', 8n),
            makeMessage('removed', 9n),
            makeMessage('fresh', 10n),
          ],
          hasMore: false,
        })
        await loading

        expect(store.getMessages('a1').map(message => message.seq)).toEqual([7n, 8n, 10n])
      })

      it('appends a page, clears hasMoreNewer at the tail', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30, hasMoreNewer=true
          expect(store.getLastSeq('a1')).toBe(30n)

          const newer = Array.from({ length: 20 }, (_, i) => makeMessage(`n${i}`, BigInt(i + 31)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: newer, hasMore: false })

          await store.loadNewerPage('w1', 'a1')
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(50)
          expect(msgs.at(-1)!.seq).toBe(50n)
          expect(store.hasNewerMessages('a1')).toBe(false)
          expect(mockListAgentMessages).toHaveBeenLastCalledWith('w1', {
            agentId: 'a1',
            anchor: MessagePageAnchor.AFTER,
            cursorSeq: 30n,
            limit: MESSAGE_PAGE_LIMIT,
          }, {
            signal: expect.any(AbortSignal),
          })
          dispose()
        })
      })

      it('replaces a stale in-window row when the page carries its id under a NEW seq (reseq)', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30 (m0..m29), hasMoreNewer=true
          // m10 sits in the window at seq 11. The server consolidates it (notification
          // reseq -> MAX(seq)+1), so the scroll-down page carries the SAME id under a
          // new, higher seq. Seq-only dedup would miss it and insert a duplicate row
          // sharing one id -- which the id-keyed virtualizer collapses onto one slot.
          const reseqd = makeMessage('m10', 35n)
          const newer = [
            makeMessage('n31', 31n),
            reseqd,
          ]
          mockListAgentMessages.mockResolvedValueOnce({ messages: newer, hasMore: false })

          await store.loadNewerPage('w1', 'a1')
          const msgs = store.getMessages('a1')
          // Exactly one row carries id m10, and it is the reseq'd copy (seq 35), not
          // the stale seq-11 copy.
          const m10s = msgs.filter(m => m.id === 'm10')
          expect(m10s).toHaveLength(1)
          expect(m10s[0]?.seq).toBe(35n)
          // No id appears twice anywhere in the window.
          const ids = msgs.map(m => m.id)
          expect(new Set(ids).size).toBe(ids.length)
          // 30 in-window - 1 stale m10 + 2 appended (n31, reseq'd m10) = 31.
          expect(msgs).toHaveLength(31)
          // The reseq'd row is reinserted BY SEQ (35, after the seq-30 tail), not
          // merely appended -- the whole server window stays seq-ascending.
          const serverSeqs = msgs.map(m => m.seq)
          expect(serverSeqs).toEqual([...serverSeqs].sort((a, b) => (a < b
            ? -1
            : a > b
              ? 1
              : 0)))
          expect(serverSeqs.at(-1)).toBe(35n)
          dispose()
        })
      })

      it('replaces both the stale same-id copy AND the occupant when a reseq new seq collides with a DIFFERENT in-window row', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30 (m0..m29), hasMoreNewer=true
          // Reseq m10 (seq 11) to seq 21 -- which COLLIDES with m20 (seq 21), still in
          // the window. The id-keyed test admits the reseq and drops its stale same-id
          // copy (m10@11); the "replace" rule also drops the stale OCCUPANT m20@21,
          // because the reseq'd row authoritatively owns seq 21 now (a real server
          // reseq to MAX(seq)+1 never collides -- a collision means the occupant is
          // stale and its true position arrives in a later fetch).
          const reseqd = makeMessage('m10', 21n)
          mockListAgentMessages.mockResolvedValueOnce({
            messages: [
              makeMessage('n31', 31n),
              reseqd,
            ],
            hasMore: false,
          })

          await store.loadNewerPage('w1', 'a1')
          const msgs = store.getMessages('a1')
          // m10 appears exactly once, at its reseq'd seq 21 (not the stale 11).
          const m10s = msgs.filter(m => m.id === 'm10')
          expect(m10s).toHaveLength(1)
          expect(m10s[0]?.seq).toBe(21n)
          // No id appears twice anywhere in the window.
          const ids = msgs.map(m => m.id)
          expect(new Set(ids).size).toBe(ids.length)
          // The stale occupant m20 is REPLACED (dropped) -- the newcomer owns seq 21,
          // so seq 21 appears exactly once and there is no duplicate seq.
          expect(msgs.some(m => m.id === 'm20')).toBe(false)
          expect(msgs.filter(m => m.seq === 21n)).toHaveLength(1)
          // 30 in-window - stale m10@11 - replaced m20@21 + (n31, reseq'd m10@21) = 30.
          expect(msgs).toHaveLength(30)
          // The window stays strictly seq-ascending (no duplicate seq), so the binary
          // searches over the offset map remain valid.
          const serverSeqs = msgs.map(m => m.seq)
          expect(serverSeqs).toEqual([...serverSeqs].sort((a, b) => (a < b
            ? -1
            : a > b
              ? 1
              : 0)))
          dispose()
        })
      })

      it('is a no-op when already at the tail (hasMoreNewer false)', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ])
          await store.loadNewerPage('w1', 'a1')
          expect(mockListAgentMessages).not.toHaveBeenCalled()
          dispose()
        })
      })

      it('trims the oldest end when the appended page overflows the ceiling', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const ceiling = RETAINED_MESSAGE_LIMIT
          // A ceiling-full window (seq 1..ceiling) scrolled away from the tail.
          store.setMessages('a1', Array.from({ length: ceiling + 200 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', ceiling) // seq 1..ceiling, hasMoreNewer=true
          const newer = Array.from({ length: 50 }, (_, i) => makeMessage(`n${i}`, BigInt(ceiling + 1 + i)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: newer, hasMore: true })

          await store.loadNewerPage('w1', 'a1')
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(ceiling)
          expect(msgs.at(-1)!.seq).toBe(BigInt(ceiling + 50)) // newest appended kept
          expect(msgs[0]?.seq).toBe(51n) // oldest end trimmed by 50
          expect(store.hasOlderMessages('a1')).toBe(true)
          expect(store.hasNewerMessages('a1')).toBe(true) // still more newer
          dispose()
        })
      })

      it('keeps hasMoreNewer when a live message was dropped mid-fetch (latestLiveSeq beyond the page)', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30, hasMoreNewer=true
          // A live message beyond the window arrives mid-scroll: the live-append
          // guard drops it but records its seq as the observed live tail.
          store.addMessage('a1', makeMessage('live60', 60n))
          expect(store.liveTail.get('a1')).toBe(60n)
          // The scroll-down page raced that broadcast: it reaches seq 50 and the
          // server reports has_more=false, yet seq 60 is not in it.
          const newer = Array.from({ length: 20 }, (_, i) => makeMessage(`n${i}`, BigInt(i + 31)))
          mockListAgentMessages.mockResolvedValueOnce({ messages: newer, hasMore: false })

          await store.loadNewerPage('w1', 'a1')
          // has_more=false does NOT prove we reached the LIVE tail: hasMoreNewer
          // stays set so the gap (seq 60) is still reachable rather than stranded
          // with the view claiming to be at the bottom.
          expect(store.getLastSeq('a1')).toBe(50n)
          expect(store.hasNewerMessages('a1')).toBe(true)
          dispose()
        })
      })

      it('clears hasMoreNewer (clamping latestLiveSeq) when a dedup-stall reaches the server tail', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30, hasMoreNewer=true
          // A live message bumped latestLiveSeq beyond the real tail and was then
          // deleted server-side, so no forward page can ever reach it.
          store.addMessage('a1', makeMessage('live60', 60n))
          expect(store.liveTail.get('a1')).toBe(60n)
          // The scroll-down page reaches the genuine server tail (has_more=false)
          // and brings nothing new (seq 60 is gone): getLastSeq stays at 30.
          mockListAgentMessages.mockResolvedValueOnce({ messages: [], hasMore: false })

          await store.loadNewerPage('w1', 'a1')
          // Rather than wedging hasMoreNewer on forever chasing the vanished seq 60
          // (which would keep the scroll-to-bottom button lit and hide the
          // streaming tail), latestLiveSeq is clamped to the real tail so the view
          // settles at the bottom.
          expect(store.getLastSeq('a1')).toBe(30n)
          expect(store.liveTail.get('a1')).toBe(30n)
          expect(store.hasNewerMessages('a1')).toBe(false)
          dispose()
        })
      })

      it('keeps a message broadcast mid-fetch reachable rather than clamping it away with the dedup-stall', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30, hasMoreNewer=true, latestLiveSeq=50
          expect(store.liveTail.get('a1')).toBe(50n)
          // The recorded-but-unreached seqs (31..50) have vanished server-side, so
          // the forward page returns empty with has_more=false (a dedup-stall).
          // But WHILE that fetch is in flight, a genuinely-new message (seq 70) is
          // broadcast: the live-append guard drops it from the scrolled-away window
          // yet records its seq as the live tail (latestLiveSeq advances past the
          // entry snapshot of 50).
          mockListAgentMessages.mockImplementationOnce(async () => {
            store.addMessage('a1', makeMessage('live70', 70n))
            return { messages: [], hasMore: false }
          })

          await store.loadNewerPage('w1', 'a1')
          // The clamp must NOT discard seq 70: it is genuinely reachable (it arrived
          // after entry, so it isn't the vanished gap the clamp settles). Stranding
          // it would clear hasMoreNewer with the view falsely claiming to be at the
          // tail and the scroll-to-bottom affordance hidden. hasMoreNewer stays set
          // so a further scroll-down (or jump) pulls seq 70.
          expect(store.getLastSeq('a1')).toBe(30n)
          expect(store.liveTail.get('a1')).toBe(70n)
          expect(store.hasNewerMessages('a1')).toBe(true)
          dispose()
        })
      })
    })

    describe('addMessage live-append guard', () => {
      it('drops a genuinely-new tail message while scrolled away, recording latestLiveSeq', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 200 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 150) // window seq 1..150, hasMoreNewer=true
          expect(store.getLastSeq('a1')).toBe(150n)

          store.addMessage('a1', makeMessage('live201', 201n))
          expect(store.getMessages('a1')).toHaveLength(150) // dropped
          expect(store.liveTail.get('a1')).toBe(201n) // but recorded
          dispose()
        })
      })

      it('during catch-up drops a non-contiguous beyond-tail frame (recording the live tail) but splices a contiguous one', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ]) // at tail, lastSeq=1, hasMoreNewer=false
          store.setCatchingUp('a1', true)
          // seq 3 is more than one past the loaded tail (1): the bounded replay hasn't
          // filled seq 2 yet, so splicing would tear a hole. Dropped + recorded in
          // liveTail; the continuous reconcile forward-fills (1, 3] contiguously. This is
          // robust even when the worker's tail is indeterminate (liveTail can't be raised).
          store.addMessage('a1', makeMessage('m3', 3n))
          expect(store.getMessages('a1').find(m => m.id === 'm3')).toBeUndefined()
          expect(store.liveTail.get('a1')).toBe(3n)
          expect(store.caughtUpToLiveTail('a1')).toBe(false)
          // The next in-order replay page (contiguous, seq 2) IS spliced.
          store.addMessage('a1', makeMessage('m2', 2n))
          expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm2'])
          dispose()
        })
      })

      it('in the LIVE phase splices a non-contiguous beyond-tail frame (a delete-gap, not a catch-up gap)', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
          ]) // live phase (catchingUp false), lastSeq=1
          // A frame at seq 3 (for example, a failed input reserved seq 2): in the LIVE
          // phase the recorded-live-tail comparison keeps it (recordedLiveTail <= lastSeq),
          // so it SPLICES rather than drop+refetch -- the opposite of the catch-up phase.
          store.addMessage('a1', makeMessage('m3', 3n))
          expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1', 'm3'])
          dispose()
        })
      })

      it('still applies an in-place update to an already-windowed message', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 200 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 150) // window seq 1..150
          // m74 has seq 75 and is inside the window; re-send it (same id+seq).
          const updated = makeUserMessage('m74', 75n, 'edited')
          store.addMessage('a1', updated)
          const msgs = store.getMessages('a1')
          expect(msgs).toHaveLength(150)
          // Updated in place (content reflects the edit), not dropped.
          const m74 = msgs.find(m => m.id === 'm74')!
          expect(new TextDecoder().decode(m74.content)).toContain('edited')
          dispose()
        })
      })

      it('bumps the content version on a same-seq in-place update', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 3 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          // m1 has seq 2; no in-place update yet, so its content version is 0.
          expect(store.getMessageContentVersion('m1')).toBe(0)

          // Re-send m1 (same id+seq) with new content: a same-seq in-place merge,
          // which preserves the proxy/seq -- the version is the only signal a
          // consumer (the classified-entry cache / height estimate) can key on.
          store.addMessage('a1', makeUserMessage('m1', 2n, 'edited'))
          expect(store.getMessageContentVersion('m1')).toBe(1)
          store.addMessage('a1', makeUserMessage('m1', 2n, 'edited again'))
          expect(store.getMessageContentVersion('m1')).toBe(2)
          // An untouched row keeps version 0.
          expect(store.getMessageContentVersion('m0')).toBe(0)
          dispose()
        })
      })

      it('resolves a tool_result\'s request content version by spanId', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // A request (tool_use) and its result (tool_result) share one spanId. The
          // result sizes its diff from the REQUEST, so it must observe the request's
          // content version (which an in-place request edit increments).
          store.setMessages('a1', [
            makeToolUseSpan('op', 1n, 'spanX'),
            makeToolResultSpan('res', 2n, 'spanX'),
          ])
          expect((storeContext(store, 'a1').request({ spanId: 'spanX', agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(0)
          // The request's body is replaced in place with NEW content (same id+seq, edited
          // tool input) -> its version bumps, and the result's spanId lookup reflects it.
          store.addMessage('a1', makeToolUseSpan('op', 1n, 'spanX', 0n, { file_path: '/edited' }))
          expect((storeContext(store, 'a1').request({ spanId: 'spanX', agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(1)
          // An unindexed span has no request -> 0.
          expect((storeContext(store, 'a1').request({ spanId: 'nope', agentSessionId: '' })?.revision.contentVersion ?? 0)).toBe(0)
          dispose()
        })
      })

      it('reclaims content versions of rows trimmed off the oldest end, sparing kept rows', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 5 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          // Edit m0 (oldest, will be dropped) and m2 (kept) so both carry versions.
          store.addMessage('a1', makeUserMessage('m0', 1n, 'edited'))
          store.addMessage('a1', makeUserMessage('m2', 3n, 'edited'))
          expect(store.getMessageContentVersion('m0')).toBe(1)
          expect(store.getMessageContentVersion('m2')).toBe(1)

          store.trimOldestEnd('a1', 3) // keep newest 3 (m2..m4), drop m0/m1
          expect(store.getMessages('a1').map(m => m.id)).toEqual(['m2', 'm3', 'm4'])
          expect(store.getMessageContentVersion('m0')).toBe(0) // dropped -> reclaimed
          expect(store.getMessageContentVersion('m2')).toBe(1) // kept -> preserved
          dispose()
        })
      })

      it('reclaims content versions of rows dropped by a full-window replace, sparing kept rows', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 3 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          // Bump m0 (will be dropped) and m1 (will be kept by id across the replace).
          store.addMessage('a1', makeUserMessage('m0', 1n, 'edited'))
          store.addMessage('a1', makeUserMessage('m1', 2n, 'edited'))
          expect(store.getMessageContentVersion('m0')).toBe(1)
          expect(store.getMessageContentVersion('m1')).toBe(1)

          // A full-window replace (jump-to-latest / reconnect snapshot / setMessages)
          // drops m0 and m2 but re-lands m1. Without reclamation here the un-capped
          // messageContentVersions map would orphan m0's counter for the session.
          store.setMessages('a1', [
            makeMessage('m1', 2n),
            makeMessage('m9', 9n),
          ])
          expect(store.getMessageContentVersion('m0')).toBe(0) // dropped -> reclaimed
          expect(store.getMessageContentVersion('m1')).toBe(1) // re-landed -> preserved
          dispose()
        })
      })

      it('reclaims content versions of rows trimmed off the newest end', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 5 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.addMessage('a1', makeUserMessage('m4', 5n, 'edited')) // newest, will be dropped
          store.addMessage('a1', makeUserMessage('m0', 1n, 'edited')) // oldest, kept
          expect(store.getMessageContentVersion('m4')).toBe(1)

          store.trimNewestEnd('a1', 3) // keep oldest 3 (m0..m2), drop m3/m4
          expect(store.getMessages('a1').map(m => m.id)).toEqual(['m0', 'm1', 'm2'])
          expect(store.getMessageContentVersion('m4')).toBe(0) // dropped -> reclaimed
          expect(store.getMessageContentVersion('m0')).toBe(1) // kept -> preserved
          dispose()
        })
      })

      it('flows fresh content to the classified-entry cache on a same-seq in-place update', () => {
        createRoot((dispose) => {
          // End-to-end: the store reuses the proxy on a same-seq merge, so the
          // classified-entry cache (which keys freshness on seq) would render the
          // pre-update body unless the store both bumps the content version AND evicts
          // the by-reference parse cache. Wire a real cache to the store and prove it.
          const store = createChatStore()
          store.setMessages('a1', [
            makeUserMessage('m1', 1n, 'first'),
          ])
          const cache = createClassifiedEntryCache({
            messages: () => store.getMessages('a1'),
            contentVersionById: id => store.getMessageContentVersion(id),
            role: () => 'other',
            showHiddenMessages: () => false,
          })
          const before = cache.visibleEntries()[0]
          expect(JSON.stringify(before?.original.parentObject)).toContain('first')

          // Re-broadcast m1 with the SAME id+seq but new content: an in-place merge.
          store.addMessage('a1', makeUserMessage('m1', 1n, 'second'))
          const after = cache.visibleEntries()[0]
          expect(after).not.toBe(before) // rebuilt, not the stale cached ref
          expect(JSON.stringify(after?.original.parentObject)).toContain('second')
          expect(JSON.stringify(after?.original.parentObject)).not.toContain('first')
          dispose()
        })
      })

      it('inserts an in-range gap-fill but drops messages outside the loaded seq range', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // A windowed-away MIDDLE slice (so firstSeq > the global minimum) with a
          // gap at seq 175: seqs 100..174 then 176..300.
          const seqs = [
            ...Array.from({ length: 75 }, (_, i) => BigInt(100 + i)), // 100..174
            ...Array.from({ length: 125 }, (_, i) => BigInt(176 + i)), // 176..300
          ]
          store.setMessages('a1', seqs.map(s => makeMessage(`m${s}`, s)), true) // hasMoreOlder=true
          store.trimNewestEnd('a1', 150) // keep [100..174, 176..250]; hasMoreNewer=true
          expect(store.getFirstSeq('a1')).toBe(100n)
          expect(store.getLastSeq('a1')).toBe(250n)

          // In-range gap-fill: seq 175 sits inside [100, 250] and is missing, so
          // it is spliced into its ordered position rather than dropped.
          store.addMessage('a1', makeMessage('gap175', 175n))
          const afterGap = store.getMessages('a1')
          const idx = afterGap.findIndex(m => m.seq === 175n)
          expect(idx).toBeGreaterThan(0)
          expect(afterGap[idx - 1]?.seq).toBe(174n)
          expect(afterGap[idx + 1]?.seq).toBe(176n)

          // Older than the window's first server message (a re-broadcast of a row
          // trimmed away earlier): dropped, not prepended out of context.
          store.addMessage('a1', makeMessage('below99', 99n))
          expect(store.getMessages('a1').find(m => m.id === 'below99')).toBeUndefined()

          // Newer than the tail: dropped (recovered via forward-fetch / jump).
          store.addMessage('a1', makeMessage('above251', 251n))
          expect(store.getMessages('a1').find(m => m.id === 'above251')).toBeUndefined()
          dispose()
        })
      })

      it('drops a connect-time replay of an old message in front of a latest-page window (no gap)', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // A freshly-loaded LATEST page (seqs 1213..1262), with older history
          // still unloaded (hasMoreOlder) and at the tail (hasMoreNewer false).
          const seqs = Array.from({ length: 50 }, (_, i) => BigInt(1213 + i))
          store.setMessages('a1', seqs.map(s => makeMessage(`m${s}`, s)), true)
          expect(store.getFirstSeq('a1')).toBe(1213n)
          expect(store.hasOlderMessages('a1')).toBe(true)
          expect(store.hasNewerMessages('a1')).toBe(false)

          // A WatchEvents replay of the OLDEST message (seq 1) arrives via the
          // live path. It is below firstSeq with older history unloaded, so
          // splicing it in would tear a gap into the window -> dropped. (The old
          // guard only ran when hasMoreNewer, so it let this through.)
          store.addMessage('a1', makeMessage('replay1', 1n))
          const msgs = store.getMessages('a1')
          expect(msgs.find(m => m.id === 'replay1')).toBeUndefined()
          expect(msgs).toHaveLength(50)
          expect(store.getFirstSeq('a1')).toBe(1213n) // head unchanged -> no gap

          // A normal live append at the tail still works (not over-dropped).
          store.addMessage('a1', makeMessage('live1263', 1263n))
          expect(store.getMessages('a1').find(m => m.id === 'live1263')).toBeDefined()
          expect(store.getLastSeq('a1')).toBe(1263n)
          dispose()
        })
      })

      it('drops an in-place reseq that moves a windowed row beyond the live tail while scrolled away', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30, hasMoreNewer=true, latestLiveSeq=50
          expect(store.getLastSeq('a1')).toBe(30n)
          expect(store.hasNewerMessages('a1')).toBe(true)

          // A notification already in the window (m4 at seq 5) is consolidated on
          // the backend and reseq'd to a brand-new tail seq beyond the loaded
          // window. Reinserting it at seq 60 would tear a [31..60) gap AND advance
          // getLastSeq to 60, making caughtUpToLiveTail trivially true while
          // 31..50 stay unloaded (the forward-fetch cursor would skip the gap).
          store.addMessage('a1', makeReseq('m4', 60n, 5n))

          // The moved row is dropped from its old position; latestLiveSeq records
          // the new tail; getLastSeq stays at the window tail; not caught up.
          expect(store.getMessages('a1').find(m => m.id === 'm4')).toBeUndefined()
          expect(store.getMessages('a1')).toHaveLength(29)
          expect(store.getLastSeq('a1')).toBe(30n)
          expect(store.liveTail.get('a1')).toBe(60n)
          expect(store.caughtUpToLiveTail('a1')).toBe(false)
          dispose()
        })
      })

      it('still reseq-reinserts an in-place update at the tail when at the live tail', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          // At the live tail (hasMoreNewer false): a notification consolidation
          // reseq still reinserts in order, the normal behavior.
          store.addMessage('a1', makeMessage('notif', 1n))
          store.addMessage('a1', makeMessage('m2', 2n))
          store.addMessage('a1', makeReseq('notif', 3n, 1n))
          const msgs = store.getMessages('a1')
          expect(msgs.map(m => m.id)).toEqual(['m2', 'notif'])
          expect(store.getLastSeq('a1')).toBe(3n)
          dispose()
        })
      })
    })

    describe('getResumeAfterSeq', () => {
      it('returns the window tail when caught up to the live tail', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
            makeMessage('m2', 2n),
          ])
          expect(store.getResumeAfterSeq('a1')).toBe(2n)
          dispose()
        })
      })

      it('returns the live tail (not the lagging window tail) while scrolled away', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window tail 30, latestLiveSeq 50
          // Resuming a WatchEvents subscription from the window tail (30) would
          // make the worker replay 31..50 -- all dropped by the live-append guard.
          // Resume from the live tail so only genuinely-new messages replay.
          expect(store.getLastSeq('a1')).toBe(30n)
          expect(store.getResumeAfterSeq('a1')).toBe(50n)
          dispose()
        })
      })

      it('returns 0n for an unknown agent', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          expect(store.getResumeAfterSeq('nope')).toBe(0n)
          dispose()
        })
      })
    })

    describe('live tail recompute after server-side deletion', () => {
      it('clears a vanished live tail when jump-to-latest finds the server empty', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30, hasMoreNewer=true, latestLiveSeq=50
          // A live message beyond the window raises the live sequence. The server
          // then deletes the history while this client has no connection.
          store.addMessage('a1', makeMessage('live60', 60n)) // dropped beyond window
          expect(store.liveTail.get('a1')).toBe(60n)
          expect(store.caughtUpToLiveTail('a1')).toBe(false)

          // The server is now authoritatively empty: LATEST returns no messages.
          mockListAgentMessages.mockResolvedValueOnce({ messages: [], hasMore: false })
          await store.jumpToLatestMessages('w1', 'a1')

          expect(store.getMessages('a1')).toHaveLength(0)
          expect(store.liveTail.get('a1')).toBe(0n) // vanished tail cleared
          expect(store.caughtUpToLiveTail('a1')).toBe(true) // wedge resolved
          dispose()
        })
      })

      it('does NOT clear the live tail when jump-to-latest still returns messages', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // hasMoreNewer=true, latestLiveSeq=50
          // The server still has the latest page: jump catches up normally.
          mockListAgentMessages.mockResolvedValueOnce({
            messages: Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))),
            hasMore: false,
          })
          await store.jumpToLatestMessages('w1', 'a1')
          expect(store.getLastSeq('a1')).toBe(50n)
          expect(store.liveTail.get('a1')).toBe(50n) // not cleared
          expect(store.caughtUpToLiveTail('a1')).toBe(true)
          dispose()
        })
      })
    })

    it('reopens live append when a preserved newer gap is deleted', () => {
      const store = createChatStore()
      store.setMessages('a1', [
        makeMessage('m10', 10n),
      ])
      store.reconcileAuthoritativeTail('a1', 111n)
      store.keepHistoryWindow('a1')
      store.reconcileAuthoritativeTail('a1', 10n, 111n)

      expect(store.hasNewerMessages('a1')).toBe(false)
      expect(store.addMessage('a1', makeMessage('m112', 112n))).toBe(true)
    })

    describe('jumpToLatestMessages', () => {
      it('uses the reported tail even when its newest page is older', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          mockListAgentMessages
            .mockResolvedValueOnce({
              messages: [
                makeMessage('m10', 10n),
              ],
              hasMore: true,
              latestSeq: 11n,
            })
            .mockResolvedValueOnce({
              messages: [
                makeMessage('m11', 11n),
              ],
              hasMore: false,
              latestSeq: 11n,
            })

          await expect(store.jumpToLatestMessages('w1', 'a1')).resolves.toBe(true)

          expect(store.getMessages('a1').map(row => row.seq)).toEqual([10n, 11n])
          expect(mockListAgentMessages).toHaveBeenCalledTimes(2)
          dispose()
        })
      })

      it('discards rows above the latest page response’s reported tail', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const rows = [
            makeMessage('m9', 9n),
            makeMessage('deleted', 10n),
          ]
          store.setMessages('a1', rows)
          mockListAgentMessages.mockResolvedValueOnce({ messages: rows, hasMore: true, latestSeq: 9n })

          await expect(store.jumpToLatestMessages('w1', 'a1')).resolves.toBe(true)

          expect(store.getMessages('a1').map(row => row.seq)).toEqual([9n])
          expect(store.liveTail.get('a1')).toBe(9n)
          dispose()
        })
      })

      it('defers a third request and resumes after the loaded tail without skipping rows', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m50', 50n),
          ])
          store.liveTail.bump('a1', 51n)
          const page = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
          const sent = deferred<void>()
          const rows = [
            makeMessage('m52', 52n),
            makeMessage('m53', 53n),
          ]
          const cursors: bigint[] = []
          mockListAgentMessages
            .mockResolvedValueOnce({
              messages: [
                makeMessage('m50', 50n),
              ],
              hasMore: false,
            })
            .mockImplementationOnce((_worker, request: { cursorSeq: bigint }) => {
              cursors.push(request.cursorSeq)
              sent.resolve()
              return page.promise
            })
            .mockImplementation(async (_worker, request: { cursorSeq: bigint }) => {
              cursors.push(request.cursorSeq)
              return {
                messages: rows.filter(row => row.seq > request.cursorSeq),
                hasMore: false,
              }
            })

          const landing = store.jumpToLatestMessages('w1', 'a1')
          await sent.promise
          for (const row of rows)
            store.addMessage('a1', row)
          page.resolve({
            messages: [
              makeMessage('m51', 51n),
            ],
            hasMore: false,
          })
          await expect(landing).resolves.toBe(true)
          expect(cursors).toEqual([50n])
          expect(store.hasNewerMessages('a1')).toBe(true)
          expect(store.isTailFillDeferred('a1')).toBe(true)

          await store.resumeDeferredTailFill('w1', 'a1')

          expect(cursors).toEqual([50n, 51n])
          expect(store.getMessages('a1').map(row => row.seq)).toEqual([50n, 51n, 52n, 53n])
          expect(store.hasNewerMessages('a1')).toBe(false)
          dispose()
        })
      })

      it('ends its request and frees its fetch flag when the reader abandons the jump', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))), true)
          // A request that ends only when its signal aborts, as a request over a slow channel does.
          mockListAgentMessages.mockImplementationOnce((_workerId: string, _request: unknown, options?: { signal?: AbortSignal }) =>
            new Promise((_resolve, reject) => {
              options?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
            }))
          const reader = new AbortController()

          const jump = store.jumpToLatestMessages('w1', 'a1', reader.signal)
          expect(store.isFetchingNewer('a1')).toBe(true)
          // The request carries the signal of the fetch, so an abort ends it at the transport.
          expect(mockListAgentMessages).toHaveBeenCalledWith(
            'w1',
            { agentId: 'a1', anchor: MessagePageAnchor.LATEST, limit: 16 },
            {
              signal: expect.any(AbortSignal),
            },
          )
          reader.abort()

          // An abort is how the jump ends early, so it reports no failure.
          await expect(jump).resolves.toBe(false)
          // The flag is free at once: otherwise the old window loads no newer page until
          // the abandoned request returns.
          expect(store.isFetchingNewer('a1')).toBe(false)
          expect(store.getMessages('a1')).toHaveLength(50)
          dispose()
        })
      })

      it('rejects when its request fails with no abort', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))), true)
          mockListAgentMessages.mockRejectedValueOnce(new Error('the worker is unavailable'))

          await expect(store.jumpToLatestMessages('w1', 'a1', new AbortController().signal)).rejects.toThrow('the worker is unavailable')

          expect(store.getMessages('a1')).toHaveLength(50)
          expect(store.isFetchingNewer('a1')).toBe(false)
          dispose()
        })
      })

      it('snaps to the live tail and is gap-free across a mid-fetch live message', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // window seq 1..30, hasMoreNewer=true
          // Two live messages arrive while scrolled away; both dropped but recorded.
          store.addMessage('a1', makeMessage('live55', 55n))
          store.addMessage('a1', makeMessage('live60', 60n))
          expect(store.liveTail.get('a1')).toBe(60n)

          // jumpToLatest: the latest page only reaches seq 55 (raced the broadcast),
          // so a forward fill is needed to cover seq 56..60.
          mockListAgentMessages.mockResolvedValueOnce({
            messages: Array.from({ length: 40 }, (_, i) => makeMessage(`p${i}`, BigInt(i + 16))), // seq 16..55
            hasMore: true,
          })
          mockListAgentMessages.mockResolvedValueOnce({
            messages: Array.from({ length: 5 }, (_, i) => makeMessage(`q${i}`, BigInt(i + 56))), // seq 56..60
            hasMore: false,
          })

          // The jump reports that its page replaced the window.
          await expect(store.jumpToLatestMessages('w1', 'a1')).resolves.toBe(true)
          const msgs = store.getMessages('a1')
          expect(msgs.at(-1)!.seq).toBe(60n) // reached the true tail
          // Contiguous, no gap and no duplicate.
          const seqs = msgs.map(m => m.seq)
          for (let i = 1; i < seqs.length; i++)
            // The loop bound keeps i-1 in range; ?? 0n is the type-level guard alone.
            expect(seqs[i]).toBe((seqs[i - 1] ?? 0n) + 1n)
          expect(store.hasNewerMessages('a1')).toBe(false)
          dispose()
        })
      })

      it('keeps the followed live tail lean at the BASE cap during a large forward fill', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          const pageOf = (start: number, count: number) =>
            Array.from({ length: count }, (_, i) => makeMessage(`m${start + i}`, BigInt(start + i)))
          // Scrolled far away: window seq 1..30, hasMoreNewer=true.
          store.setMessages('a1', pageOf(1, 50))
          store.trimNewestEnd('a1', 30)
          // A burst raised the recorded live tail to seq 200 while we were away (each
          // live message dropped from the window but recorded as latestLiveSeq).
          store.addMessage('a1', makeMessage('live200', 200n))
          expect(store.liveTail.get('a1')).toBe(200n)

          mockListAgentMessages
            .mockResolvedValueOnce({
              messages: pageOf(35, 16),
              hasMore: true,
            })
            .mockResolvedValueOnce({
              messages: pageOf(51, 16),
              hasMore: true,
            })
            .mockResolvedValueOnce({
              messages: pageOf(67, 50),
              hasMore: true,
            })
            .mockResolvedValueOnce({
              messages: pageOf(117, 50),
              hasMore: true,
            })
            .mockResolvedValueOnce({
              messages: pageOf(167, 34),
              hasMore: false,
            })

          await store.jumpToLatestMessages('w1', 'a1')
          expect(mockListAgentMessages).toHaveBeenCalledTimes(2)
          expect(store.getLastSeq('a1')).toBe(66n)
          expect(store.isTailFillDeferred('a1')).toBe(true)
          await store.resumeDeferredTailFill('w1', 'a1')

          const msgs = store.getMessages('a1')
          // forwardFillToLiveTail trims each page to the BASE cap (150), NOT the
          // ceiling: a chat being followed at the live tail stays lean. A regression
          // capping this trim at RETAINED_MESSAGE_LIMIT would keep all 200.
          expect(msgs).toHaveLength(LIVE_TAIL_MESSAGE_LIMIT)
          expect(msgs.at(-1)!.seq).toBe(200n) // reached the live tail
          expect(msgs[0]?.seq).toBe(51n) // oldest end trimmed to keep the newest 150
          expect(store.hasOlderMessages('a1')).toBe(true) // trimming exposed older history
          expect(store.hasNewerMessages('a1')).toBe(false) // at the tail
          dispose()
        })
      })

      it('settles a stale recorded tail after an empty forward response', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const row = makeMessage('m50', 50n)
          store.setMessages('a1', [row])
          store.liveTail.bump('a1', 100n)
          mockListAgentMessages
            .mockResolvedValueOnce({
              messages: [row],
              hasMore: false,
            })
            .mockResolvedValueOnce({ messages: [], hasMore: false })

          await store.jumpToLatestMessages('w1', 'a1')

          expect(mockListAgentMessages).toHaveBeenCalledTimes(2)
          expect(store.liveTail.get('a1')).toBe(50n)
          expect(store.hasNewerMessages('a1')).toBe(false)
          expect(store.isTailFillDeferred('a1')).toBe(false)
          dispose()
        })
      })

      it('treats a reported zero tail as an empty window', async () => {
        await createRoot(async (dispose) => {
          const store = createChatStore()
          const removed = makeMessage('removed', 50n)
          store.setMessages('a1', [removed], true)
          mockListAgentMessages.mockResolvedValueOnce({
            messages: [removed],
            hasMore: true,
            latestSeq: 0n,
          })

          await store.jumpToLatestMessages('w1', 'a1')

          expect(store.getMessages('a1')).toEqual([])
          expect(store.liveTail.get('a1')).toBe(0n)
          expect(store.hasOlderMessages('a1')).toBe(false)
          expect(mockListAgentMessages).toHaveBeenCalledTimes(1)
          dispose()
        })
      })

      it('preserves a message broadcast mid-jump instead of clamping it out of latestLiveSeq', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1)))) // seq 1..50
          store.trimNewestEnd('a1', 30) // window 1..30, hasMoreNewer=true, latestLiveSeq=50
          // The LATEST fetch races a live broadcast: while it is in flight (and
          // hasMoreNewer is still true), seq 70 is broadcast, so the live-append
          // guard drops it but records it as the live tail (latestLiveSeq=70).
          mockListAgentMessages.mockImplementationOnce(async () => {
            store.addMessage('a1', makeMessage('live70', 70n))
            return {
              messages: Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))),
              hasMore: false,
            } // 1..50
          })
          // The forward query has an older snapshot, so it cannot see the broadcast yet.
          mockListAgentMessages.mockResolvedValueOnce({ messages: [], hasMore: false })

          await store.jumpToLatestMessages('w1', 'a1')
          // The window still ends at 50 after the forward request.
          expect(store.getLastSeq('a1')).toBe(50n)
          // ...but latestLiveSeq is NOT clamped down to 50: seq 70 advanced past the
          // entry snapshot (it arrived during the jump), so it is preserved for
          // later recovery rather than silently forgotten.
          expect(store.liveTail.get('a1')).toBe(70n)
          dispose()
        })
      })
    })

    describe('jumpToOldestMessages', () => {
      it('snaps to the earliest page: hasMoreOlder false, hasMoreNewer reflects has_more', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          // Window sits at the live tail (seq 151..200); older history exists.
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 151))), false)
          mockListAgentMessages.mockResolvedValueOnce({
            messages: Array.from({ length: 50 }, (_, i) => makeMessage(`o${i}`, BigInt(i + 1))), // seq 1..50
            hasMore: true,
          })

          // With no signal of the caller, the jump reports that its page replaced the window.
          await expect(store.jumpToOldestMessages('w1', 'a1')).resolves.toBe(true)
          const msgs = store.getMessages('a1')
          expect(msgs[0]?.seq).toBe(1n)
          expect(msgs.at(-1)!.seq).toBe(50n)
          expect(store.hasOlderMessages('a1')).toBe(false) // at the very start
          expect(store.hasNewerMessages('a1')).toBe(true) // more exist beyond it
          // The request carries the signal of the fetch, so an abort ends it at the transport.
          expect(mockListAgentMessages).toHaveBeenCalledWith(
            'w1',
            { agentId: 'a1', anchor: MessagePageAnchor.OLDEST, limit: 16 },
            {
              signal: expect.any(AbortSignal),
            },
          )
          dispose()
        })
      })

      /** A store whose window sits at the live tail (seq 151..200), with older history. */
      function storeAtTheTail() {
        const store = createChatStore()
        store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 151))), true)
        return store
      }
      const oldestPage = () => ({
        messages: Array.from({ length: 50 }, (_, i) => makeMessage(`o${i}`, BigInt(i + 1))), // seq 1..50
        hasMore: true,
      })

      it('leaves the window as it is when its signal aborts before the page arrives', async () => {
        await createRoot(async (dispose) => {
          const store = storeAtTheTail()
          let deliver: (page: unknown) => void = () => {}
          mockListAgentMessages.mockReturnValueOnce(new Promise((resolve) => {
            deliver = resolve
          }))
          const reader = new AbortController()

          const jump = store.jumpToOldestMessages('w1', 'a1', reader.signal)
          expect(store.isFetchingOlder('a1')).toBe(true)
          reader.abort()
          deliver(oldestPage())

          await expect(jump).resolves.toBe(false)
          expect(store.getMessages('a1')[0]?.seq).toBe(151n)
          expect(store.isFetchingOlder('a1')).toBe(false)
          dispose()
        })
      })

      it('leaves the window as it is for a signal that is aborted at the call', async () => {
        await createRoot(async (dispose) => {
          const store = storeAtTheTail()
          mockListAgentMessages.mockResolvedValueOnce(oldestPage())
          const reader = new AbortController()
          reader.abort()

          await expect(store.jumpToOldestMessages('w1', 'a1', reader.signal)).resolves.toBe(false)

          expect(store.getMessages('a1')[0]?.seq).toBe(151n)
          expect(store.isFetchingOlder('a1')).toBe(false)
          dispose()
        })
      })

      it('reports no failure when the request rejects after the abort', async () => {
        await createRoot(async (dispose) => {
          const store = storeAtTheTail()
          let fail: (reason: unknown) => void = () => {}
          mockListAgentMessages.mockReturnValueOnce(new Promise((_resolve, reject) => {
            fail = reject
          }))
          const reader = new AbortController()

          const jump = store.jumpToOldestMessages('w1', 'a1', reader.signal)
          reader.abort()
          fail(new Error('the transport ended the request'))

          await expect(jump).resolves.toBe(false)
          expect(store.getMessages('a1')[0]?.seq).toBe(151n)
          expect(store.isFetchingOlder('a1')).toBe(false)
          dispose()
        })
      })

      it('rejects when the request fails with no abort', async () => {
        await createRoot(async (dispose) => {
          const store = storeAtTheTail()
          mockListAgentMessages.mockRejectedValueOnce(new Error('the worker is unavailable'))

          await expect(store.jumpToOldestMessages('w1', 'a1', new AbortController().signal)).rejects.toThrow('the worker is unavailable')

          expect(store.getMessages('a1')[0]?.seq).toBe(151n)
          expect(store.isFetchingOlder('a1')).toBe(false)
          dispose()
        })
      })

      it('reports that another history fetch replaced it', async () => {
        await createRoot(async (dispose) => {
          const store = storeAtTheTail()
          let deliverOldest: (page: unknown) => void = () => {}
          mockListAgentMessages.mockReturnValueOnce(new Promise((resolve) => {
            deliverOldest = resolve
          }))
          const oldest = store.jumpToOldestMessages('w1', 'a1')

          // A jump to the latest page starts before the first request settles.
          mockListAgentMessages.mockResolvedValueOnce({
            messages: Array.from({ length: 50 }, (_, i) => makeMessage(`l${i}`, BigInt(i + 201))), // seq 201..250
            hasMore: true,
          })
          const latest = store.jumpToLatestMessages('w1', 'a1')
          deliverOldest(oldestPage())

          await expect(oldest).resolves.toBe(false)
          await expect(latest).resolves.toBe(true)
          expect(store.getMessages('a1')[0]?.seq).toBe(201n)
          expect(store.getMessages('a1').at(-1)!.seq).toBe(250n)
          dispose()
        })
      })
    })

    describe('fetch supersede', () => {
      it('a jump supersedes an in-flight fetch so it cannot wedge pagination', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockClear()
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // hasMoreNewer=true, window seq 1..30

          // A scroll-down fetch that never resolves would normally wedge
          // fetchingNewer (and thus all newer pagination) forever.
          let resolveStuck: (v: unknown) => void = () => {}
          mockListAgentMessages.mockReturnValueOnce(new Promise((r) => {
            resolveStuck = r
          }))
          const stuck = store.loadNewerPage('w1', 'a1')
          expect(store.isFetchingNewer('a1')).toBe(true)

          // A jump supersedes the stuck fetch and completes normally.
          mockListAgentMessages.mockResolvedValueOnce({
            messages: Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))),
            hasMore: false,
          })
          await store.jumpToLatestMessages('w1', 'a1')
          expect(store.isFetchingNewer('a1')).toBe(false) // not wedged
          expect(store.hasNewerMessages('a1')).toBe(false) // landed at the tail

          // When the stuck fetch finally resolves, its result is discarded
          // (superseded) and it must not clobber the flag or inject a ghost row.
          resolveStuck({
            messages: [
              makeMessage('ghost', 999n),
            ],
            hasMore: true,
          })
          await stuck
          expect(store.getMessages('a1').some(m => m.id === 'ghost')).toBe(false)
          expect(store.isFetchingNewer('a1')).toBe(false)
          dispose()
        })
      })

      it('a reconcile-driven jump aborted by the watch signal (no supersede) does not wedge fetchingNewer', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()
          store.setMessages('a1', Array.from({ length: 50 }, (_, i) => makeMessage(`m${i}`, BigInt(i + 1))))
          store.trimNewestEnd('a1', 30) // hasMoreNewer=true, window seq 1..30

          // The reconcile-driven empty-window re-anchor / catch-up jump ties its fetch to
          // the WatchEvents subscription. Its LATEST fetch hangs, then the subscription
          // tears down (workspace switch) mid-flight -- aborting the fetch with NO
          // superseding beginHistoryFetch to reset the flags.
          let resolveHung: (v: unknown) => void = () => {}
          mockListAgentMessages.mockReturnValueOnce(new Promise((r) => {
            resolveHung = r
          }))
          const watch = new AbortController()
          const jump = store.jumpToLatestMessages('w1', 'a1', watch.signal)
          expect(store.isFetchingNewer('a1')).toBe(true)

          // Teardown: the watch signal aborts the in-flight fetch.
          watch.abort()
          // The hung RPC finally resolves; the body observes signal.aborted and bails.
          resolveHung({ messages: [], hasMore: false })
          // The page never replaced the window, and the jump reports that.
          await expect(jump).resolves.toBe(false)

          // The flag MUST be cleared: a watch-aborted fetch that wasn't superseded
          // otherwise stranded fetchingNewer=true, wedging loadNewerPage and the
          // empty-window re-anchor (both gated on the flag) until an unrelated user fetch.
          expect(store.isFetchingNewer('a1')).toBe(false)

          // Proof the wedge is gone: a subsequent loadNewerPage actually fetches.
          mockListAgentMessages.mockResolvedValueOnce({
            messages: [
              makeMessage('newpage', 31n),
            ],
            hasMore: false,
          })
          await store.loadNewerPage('w1', 'a1')
          expect(store.getMessages('a1').some(m => m.id === 'newpage')).toBe(true)
          dispose()
        })
      })

      it('a jump supersedes an in-flight INITIAL load so its stale page cannot clobber the tail', async () => {
        await createRoot(async (dispose) => {
          mockListAgentMessages.mockReset()
          const store = createChatStore()

          // The initial LATEST fetch hangs (e.g. slow cold start).
          let releaseInitial: (v: unknown) => void = () => {}
          mockListAgentMessages.mockReturnValueOnce(new Promise((r) => {
            releaseInitial = r
          }))
          const initial = store.loadInitialMessages('w1', 'a1')
          expect(store.isFetchingOlder('a1')).toBe(true)

          // A jump-to-latest fires while it's still in flight and lands fresh.
          mockListAgentMessages.mockResolvedValueOnce({
            messages: [
              makeMessage('fresh', 99n),
            ],
            hasMore: false,
          })
          await store.jumpToLatestMessages('w1', 'a1')
          expect(store.getMessages('a1').map(m => m.id)).toEqual(['fresh'])

          // The stale initial page resolves last; superseded, it must be discarded
          // rather than overwriting the jump's window.
          releaseInitial({
            messages: [
              makeMessage('stale', 1n),
            ],
            hasMore: true,
          })
          await initial
          expect(store.getMessages('a1').map(m => m.id)).toEqual(['fresh'])
          expect(store.hasNewerMessages('a1')).toBe(false)
          dispose()
        })
      })
    })
  })

  describe('to-do list (server-authoritative)', () => {
    // The chat store does not extract todos from message content — the
    // worker persists every event in agent_todos and ships the current
    // snapshot via ListAgentMessagesResponse.todos and the
    // todos_changed broadcast. These tests cover the
    // server-authoritative hydration path.

    const sampleTodos = [
      create(TodoItemSchema, { content: 'Write tests', status: TodoStatus.COMPLETED, activeForm: 'Writing tests' }),
      create(TodoItemSchema, { content: 'Deploy', status: TodoStatus.IN_PROGRESS, activeForm: 'Deploying' }),
    ]

    it('hydrates todos from ListAgentMessagesResponse.todos on cold start', async () => {
      await createRoot(async (dispose) => {
        const store = createChatStore()
        mockListAgentMessages.mockResolvedValueOnce({
          messages: [
            makeMessage('m1', 1n),
          ],
          hasMore: false,
          todos: { todos: sampleTodos },
        })

        await store.loadInitialMessages('w1', 'a1')
        expect(store.todos.get('a1')).toEqual([
          // No id from this provider, so the reconciliation key is the row's
          // position paired with its content -- see TodoItem.rowKey.
          {
            id: undefined,
            rowKey: '0:Write tests',
            content: 'Write tests',
            status: 'completed',
            activeForm: 'Writing tests',
            description: undefined,
          },
          {
            id: undefined,
            rowKey: '1:Deploy',
            content: 'Deploy',
            status: 'in_progress',
            activeForm: 'Deploying',
            description: undefined,
          },
        ])
        dispose()
      })
    })

    it('treats a present empty todos snapshot as authoritative ("agent has none")', async () => {
      await createRoot(async (dispose) => {
        const store = createChatStore()
        // Seed a non-empty list, then deliver an authoritative empty snapshot:
        // it overwrites to empty.
        store.todos.replace('a1', sampleTodos)
        mockListAgentMessages.mockResolvedValueOnce({
          messages: [
            makeMessage('m1', 1n),
          ],
          hasMore: false,
          todos: { todos: [] },
        })

        await store.loadInitialMessages('w1', 'a1')
        expect(store.todos.get('a1')).toEqual([])
        dispose()
      })
    })

    it('leaves an existing list intact when todos failed to load (no snapshot)', async () => {
      await createRoot(async (dispose) => {
        const store = createChatStore()
        // A populated list (e.g. from a prior todos_changed broadcast).
        store.todos.replace('a1', sampleTodos)
        // jump-to-latest whose backend LoadTodos failed: the page carries no
        // to-do snapshot. It must NOT wipe the populated list.
        mockListAgentMessages.mockResolvedValueOnce({
          messages: [
            makeMessage('m1', 1n),
          ],
          hasMore: false,
        })

        await store.loadInitialMessages('w1', 'a1')
        expect(store.todos.get('a1')).toHaveLength(2)
        dispose()
      })
    })

    it('does not mutate todos when addMessage runs (broadcasts drive the list)', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeTodoWriteMessage('m1', 1n, [
          { content: 'Write tests', status: 'completed', activeForm: 'Writing tests' },
        ]))
        expect(store.todos.get('a1')).toEqual([])
        dispose()
      })
    })

    it('todos.replace applies the wire payload wholesale', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.todos.replace('a1', sampleTodos)
        expect(store.todos.get('a1')).toHaveLength(2)
        // A subsequent broadcast wins, including a clear.
        store.todos.replace('a1', [])
        expect(store.todos.get('a1')).toEqual([])
        dispose()
      })
    })

    it('returns empty array for an agent with no todos', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        expect(store.todos.get('a1')).toEqual([])
        dispose()
      })
    })
  })

  describe('message sequence endpoints', () => {
    it('returns the first message sequence from getFirstSeq', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.setMessages('a1', [
          makeMessage('s1', 5n),
          makeMessage('s2', 6n),
        ])
        expect(store.getFirstSeq('a1')).toBe(5n)
        dispose()
      })
    })
  })

  describe('messageVersion', () => {
    it('should return 0 for unknown agent', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        expect(store.getMessageVersion('unknown')).toBe(0)
        dispose()
      })
    })

    it('should increment on addMessage with a new message', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        expect(store.getMessageVersion('a1')).toBe(0)

        store.addMessage('a1', makeMessage('m1', 1n))
        expect(store.getMessageVersion('a1')).toBe(1)

        store.addMessage('a1', makeMessage('m2', 2n))
        expect(store.getMessageVersion('a1')).toBe(2)
        dispose()
      })
    })

    it('should increment on thread merge (same ID, updated content)', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeMessage('m1', 1n))
        expect(store.getMessageVersion('a1')).toBe(1)

        // Thread merge: same ID as m1, bumped seq
        store.addMessage('a1', makeMessage('m1', 3n))
        expect(store.getMessageVersion('a1')).toBe(2)
        dispose()
      })
    })

    it('should not increment on setMessages', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.setMessages('a1', [
          makeMessage('m1', 1n),
          makeMessage('m2', 2n),
        ])
        expect(store.getMessageVersion('a1')).toBe(0)
        dispose()
      })
    })

    it('should track versions independently per agent', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeMessage('m1', 1n))
        store.addMessage('a2', makeMessage('m2', 2n))
        store.addMessage('a1', makeMessage('m3', 3n))

        expect(store.getMessageVersion('a1')).toBe(2)
        expect(store.getMessageVersion('a2')).toBe(1)
        dispose()
      })
    })
  })

  describe('transcript landmarks', () => {
    it('records a landmark for a landmarked message in addMessage, keeping its kind', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeLandmarkMessage('m1', 1n, LandmarkKind.USER_MESSAGE))
        store.addMessage('a1', makeLandmarkMessage('m2', 2n, LandmarkKind.CONTROL_RESPONSE))
        store.addMessage('a1', makeMessage('m3', 3n)) // no landmark
        expect(store.landmarks.get('a1').landmarks).toEqual([
          {
            seq: 1n,
            kind: LandmarkKind.USER_MESSAGE,
            completion: MessageCompletion.UNSPECIFIED,
            atMs: 0,
          },
          {
            seq: 2n,
            kind: LandmarkKind.CONTROL_RESPONSE,
            completion: MessageCompletion.UNSPECIFIED,
            atMs: 0,
          },
        ])
        dispose()
      })
    })

    it('records the landmark even when the message is dropped beyond the loaded window', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        // Window holds [m2, m3] with older history unloaded (hasMoreOlder=true).
        store.setMessages('a1', [
          makeMessage('m2', 2n),
          makeMessage('m3', 3n),
        ], true)
        // A landmarked message for seq 1 (< firstSeq) belongs to the unloaded older region,
        // so the live-append guard DROPS it -- but the landmark is recorded first.
        const dropped = store.addMessage('a1', makeLandmarkMessage('m1', 1n, LandmarkKind.USER_MESSAGE))
        expect(dropped).toBe(false) // not loaded into the window
        expect(store.getMessages('a1').map(m => m.id)).toEqual(['m2', 'm3'])
        expect(store.landmarks.get('a1').landmarks).toEqual([
          {
            seq: 1n,
            kind: LandmarkKind.USER_MESSAGE,
            completion: MessageCompletion.UNSPECIFIED,
            atMs: 0,
          },
        ])
        dispose()
      })
    })

    it('moves a landmark on a reseq (previousSeq) instead of stranding a ghost at the old seq', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeLandmarkMessage('m1', 3n, LandmarkKind.CONTROL_RESPONSE))
        expect(store.landmarks.get('a1').landmarks).toEqual([
          {
            seq: 3n,
            kind: LandmarkKind.CONTROL_RESPONSE,
            completion: MessageCompletion.UNSPECIFIED,
            atMs: 0,
          },
        ])
        // A reseq MOVE re-emits the same id at a higher seq, carrying its landmark.
        const moved = create(AgentChatMessageSchema, {
          id: 'm1',
          source: MessageSource.USER,
          content: new TextEncoder().encode(`{"content":"test"}`),
          seq: 8n,
          previousSeq: 3n,
          landmarkKind: LandmarkKind.CONTROL_RESPONSE,
        })
        store.addMessage('a1', moved)
        // The landmark follows to seq 8 with no ghost left behind at seq 3.
        expect(store.landmarks.get('a1').landmarks).toEqual([
          {
            seq: 8n,
            kind: LandmarkKind.CONTROL_RESPONSE,
            completion: MessageCompletion.UNSPECIFIED,
            atMs: 0,
          },
        ])
        dispose()
      })
    })

    it('drops the landmarks of reaped phantom rows in reconcileAuthoritativeTail', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        // Two landmarked rows in the window; m2 was deleted server-side while the client was
        // disconnected, so the worker reports the authoritative tail is 1.
        store.addMessage('a1', makeLandmarkMessage('m1', 1n, LandmarkKind.USER_MESSAGE))
        store.addMessage('a1', makeLandmarkMessage('m2', 2n, LandmarkKind.CONTROL_RESPONSE))
        store.liveTail.bump('a1', 2n)
        expect(store.landmarks.get('a1').landmarks.map(m => m.seq)).toEqual([1n, 2n])

        store.reconcileAuthoritativeTail('a1', 1n)

        expect(store.getMessages('a1').map(m => m.id)).toEqual(['m1'])
        expect(store.landmarks.get('a1').landmarks.map(m => m.seq)).toEqual([1n])
        dispose()
      })
    })

    it('clears an agent\'s landmarks in forgetAgent', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeLandmarkMessage('m1', 1n, LandmarkKind.USER_MESSAGE))
        store.forgetAgent('a1')
        expect(store.landmarks.get('a1').loaded).toBe(false)
        expect(store.landmarks.get('a1').landmarks).toEqual([])
        dispose()
      })
    })

    it('takes the live-tail high-water over the seeded max in getTimelineData', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.landmarks.seed('a1', [
          {
            seq: 2n,
            kind: LandmarkKind.USER_MESSAGE,
            completion: MessageCompletion.UNSPECIFIED,
            atMs: 0,
          },
        ], 1n, 5n)
        // A beyond-window live message bumps liveTail past the seed's max.
        store.setMessages('a1', [
          makeMessage('m2', 2n),
        ], true)
        store.addMessage('a1', makeMessage('m9', 9n)) // dropped beyond window, bumps liveTail
        const timeline = store.getTimelineData('a1')
        expect(timeline.loaded).toBe(true)
        expect(timeline.minSeq).toBe(1n)
        expect(timeline.maxSeq).toBe(9n) // liveTail (9) > seedMax (5)
        dispose()
      })
    })

    it('seeds from the RPC and survives an RPC failure in loadLandmarks', async () => {
      mockListLandmarks.mockResolvedValueOnce(create(ListLandmarksResponseSchema, {
        landmarks: [
          transcriptLandmark(3n, LandmarkKind.USER_MESSAGE),
          transcriptLandmark(7n, LandmarkKind.CONTROL_RESPONSE),
        ],
        minSeq: 1n,
        maxSeq: 10n,
      }))
      await createRoot(async (dispose) => {
        const store = createChatStore()
        await store.loadLandmarks('w1', 'a1')
        const timeline = store.getTimelineData('a1')
        expect(timeline.landmarks.map(m => m.seq)).toEqual([3n, 7n])
        expect(timeline.minSeq).toBe(1n)
        expect(timeline.maxSeq).toBe(10n)

        // A failing RPC leaves the prior state intact (timeline stays as-is, no throw).
        mockListLandmarks.mockRejectedValueOnce(new Error('offline'))
        await store.loadLandmarks('w1', 'a1')
        expect(store.getTimelineData('a1').landmarks.map(m => m.seq)).toEqual([3n, 7n])
        dispose()
      })
    })

    it('removes the landmark of a row whose kind went away', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeLandmarkMessage('m9', 9n, LandmarkKind.COMPACTION))
        store.addMessage('a1', makeMessage('m10', 10n))
        expect(store.getTimelineData('a1').landmarks.map(m => m.seq)).toEqual([9n])

        store.addMessage('a1', makeLandmarkMessage('m9', 9n, LandmarkKind.UNSPECIFIED))
        expect(store.getTimelineData('a1').landmarks).toEqual([])
        dispose()
      })
    })

    it('records a landmark of the kind FAILED_ROW for an update of a loaded row', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        store.addMessage('a1', makeMessage('m4', 4n))
        expect(store.getTimelineData('a1').landmarks).toEqual([])

        store.addMessage('a1', makeLandmarkMessage('m4', 4n, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR))
        expect(store.getTimelineData('a1').landmarks).toEqual([
          {
            seq: 4n,
            kind: LandmarkKind.FAILED_ROW,
            completion: MessageCompletion.ERROR,
            atMs: 0,
          },
        ])
        dispose()
      })
    })

    it('leaves the live revision alone unless an update removes a stored landmark', () => {
      createRoot((dispose) => {
        const store = createChatStore()
        const rev0 = store.landmarks.liveRevision('a1')

        // New tail row with no landmark leaves live revision unchanged.
        store.addMessage('a1', makeMessage('m1', 1n))
        expect(store.landmarks.liveRevision('a1')).toBe(rev0)

        // Store a landmark at seq 2, then advance tail to 3.
        store.addMessage('a1', makeLandmarkMessage('m2', 2n, LandmarkKind.COMPACTION))
        const revAfterNote = store.landmarks.liveRevision('a1')
        expect(revAfterNote).toBe(rev0 + 1)
        store.addMessage('a1', makeMessage('m3', 3n))
        expect(store.landmarks.liveRevision('a1')).toBe(revAfterNote)

        // Update an earlier sequence that has no stored landmark: revision stays unchanged.
        store.addMessage('a1', makeMessage('m1', 1n))
        expect(store.landmarks.liveRevision('a1')).toBe(revAfterNote)

        // Update seq 2 to drop its stored landmark: revision increases.
        store.addMessage('a1', makeLandmarkMessage('m2', 2n, LandmarkKind.UNSPECIFIED))
        expect(store.landmarks.liveRevision('a1')).toBe(revAfterNote + 1)
        dispose()
      })
    })

    describe('getLoadedMessagesEndingAt', () => {
      it('returns the target message and up to count preceding loaded messages', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m1', 1n),
            makeMessage('m2', 2n),
            makeMessage('m3', 3n),
            makeMessage('m4', 4n),
          ], false)

          const slice = store.getLoadedMessagesEndingAt('a1', 4n, 2)
          expect(slice?.map(m => m.seq)).toEqual([2n, 3n, 4n])

          // Fewer than count precede seq 2, and no older messages remain: still valid.
          const headSlice = store.getLoadedMessagesEndingAt('a1', 2n, 3)
          expect(headSlice?.map(m => m.seq)).toEqual([1n, 2n])
          dispose()
        })
      })

      it('returns undefined when the target sequence is not loaded', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m5', 5n),
            makeMessage('m6', 6n),
          ], false)

          expect(store.getLoadedMessagesEndingAt('a1', 9n, 3)).toBeUndefined()
          dispose()
        })
      })

      it('returns undefined when fewer than count messages precede it and older messages remain', () => {
        createRoot((dispose) => {
          const store = createChatStore()
          store.setMessages('a1', [
            makeMessage('m10', 10n),
            makeMessage('m11', 11n),
            makeMessage('m12', 12n),
          ], true)

          // Only 1 message precedes seq 11 while older history remains unloaded.
          expect(store.getLoadedMessagesEndingAt('a1', 11n, 3)).toBeUndefined()
          // Two messages precede seq 12, which meets count=2.
          expect(store.getLoadedMessagesEndingAt('a1', 12n, 2)?.map(m => m.seq)).toEqual([10n, 11n, 12n])
          dispose()
        })
      })
    })

    it('forwards retractions, revisions, tail reaps, and agent forget to an injected landmark label invalidator', () => {
      createRoot((dispose) => {
        const invalidate = vi.fn()
        const invalidateAbove = vi.fn()
        const forget = vi.fn()
        const store = createChatStore({
          landmarkLabels: { invalidate, invalidateAbove, forget },
        })

        store.setMessages('a1', [
          makeLandmarkMessage('m1', 1n, LandmarkKind.USER_MESSAGE),
          makeLandmarkMessage('m2', 2n, LandmarkKind.TURN_END),
          makeLandmarkMessage('m3', 3n, LandmarkKind.USER_MESSAGE),
        ], false)

        // In-place update on an existing row invalidates its seq.
        store.addMessage('a1', {
          ...makeLandmarkMessage('m1', 1n, LandmarkKind.USER_MESSAGE),
          content: new TextEncoder().encode('edited'),
        })
        expect(invalidate).toHaveBeenCalledWith('a1', [1n])

        // Reconciling tail below seq 3 invalidates above 2n.
        store.reconcileAuthoritativeTail('a1', 2n)
        expect(invalidateAbove).toHaveBeenCalledWith('a1', 2n)

        // Closing the agent forgets its label bucket.
        store.forgetAgent('a1')
        expect(forget).toHaveBeenCalledWith('a1')
        dispose()
      })
    })

    it('clears landingRefillPages and aborts in-flight fetches when trimBackgroundAgentsToBudget evicts an agent to zero', async () => {
      await createRoot(async (dispose) => {
        try {
          const store = createChatStore()
          store.setMessages('bg', [makeMessage('m1', 1n), makeMessage('m2', 2n)], true)
          store.landingRefillPages.set('bg', 1)
          let olderSignal: AbortSignal | undefined
          const olderGate = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
          mockListAgentMessages.mockReset().mockImplementation((_w, _req, opts) => {
            olderSignal = opts?.signal
            return olderGate.promise
          })
          const olderPromise = store.loadOlderMessages('w1', 'bg')
          expect(olderSignal?.aborted).toBe(false)
          expect(store.isFetchingOlder('bg')).toBe(true)

          store.trimBackgroundAgentsToBudget(new Set(), 0, ['bg'])

          expect(store.getMessages('bg')).toEqual([])
          expect(store.isInitialLoadComplete('bg')).toBe(false)
          expect(store.landingRefillPages.get('bg')).toBeUndefined()
          expect(olderSignal?.aborted).toBe(true)
          expect(store.isFetchingOlder('bg')).toBe(false)

          olderGate.reject(new DOMException('aborted', 'AbortError'))
          await olderPromise.catch(() => {})
        }
        finally {
          dispose()
        }
      })
    })
  })
})
