import type { Mock } from 'vitest'
import type { UseWatchEventsStreamsOpts } from './useWatchEventsStreams'
import type { WatchPlan } from './watchPlan'
import type { WatchEventsHandle } from '~/api/workerRpc'
import type {
  WatchAgentEntry,
  WatchEventsRequest,
  WatchEventsResponse,
} from '~/generated/proto/leapmux/v1/watch_pb'
import type { FatalCloseInfo } from '~/lib/wsCloseCodes'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { batch, createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { AgentEventSchema, WatchAgentEntrySchema, WatchAgentStateSchema, WatchEventsRequestSchema, WatchEventsResponseSchema, WatchMode, WatchRejectionReason, WatchReplayMode } from '~/generated/proto/leapmux/v1/watch_pb'
import { ChannelError } from '~/lib/channel'
import { STREAM_HEALTHY_AFTER_MS } from '~/lib/retry'
import { emitAddTab } from '~/stores/tabOps'
import { deferred } from '~/test-support/async'
import { installTestBridge } from '~/test-support/crdtBridge'
import { createTestTabStores } from '~/test-support/tabStores'

vi.mock('~/components/common/Toast', () => ({
  showWarnToastWithLoggedCause: vi.fn(),
}))

const fatalCloseListeners = vi.hoisted(() => new Set<(info: FatalCloseInfo) => void>())

vi.mock('~/api/workerRpc', () => ({
  watchEventsViaChannel: vi.fn(),
  // Return no fatal relay refusal by default. A fatal-latch test supplies the refusal
  // explicitly.

  channelManager: {
    fatalCloseInfo: vi.fn(() => null),
    onFatalClose: (listener: (info: FatalCloseInfo) => void) => {
      fatalCloseListeners.add(listener)
      return () => fatalCloseListeners.delete(listener)
    },
  },
}))

const { channelManager, watchEventsViaChannel } = await import('~/api/workerRpc')
const { showWarnToastWithLoggedCause } = await import('~/components/common/Toast')
const { useWatchEventsStreams } = await import('./useWatchEventsStreams')

interface FakeHandle {
  update: Mock<WatchEventsHandle['update']>
  close: ReturnType<typeof vi.fn>
  onEvent: (cb: (resp: WatchEventsResponse) => void) => void
  onEnd: (cb: () => void) => void
  onError: (cb: (err: Error) => void) => void
  _emit: (resp: WatchEventsResponse) => void
  _end: () => void
  _error: (err: Error) => void
  _requestId: () => bigint
}

function watchAgentState(entry: Pick<WatchAgentEntry, 'agentId' | 'mode' | 'replayId'>) {
  return create(WatchAgentStateSchema, {
    agentId: entry.agentId,
    mode: entry.mode,
    replayId: entry.replayId,
  })
}

function makeHandle(initialId = 0n, opening?: Parameters<typeof watchEventsViaChannel>[1]): FakeHandle {
  let requestId = initialId
  const requests = new Map<bigint, WatchEventsRequest>()
  let registered = new Map<string, { agentId: string, mode: WatchMode, replayId: bigint }>()
  if (opening)
    requests.set(initialId, create(WatchEventsRequestSchema, opening))
  let onEvent: ((resp: WatchEventsResponse) => void) | undefined
  let onEnd: (() => void) | undefined
  let onErr: ((err: Error) => void) | undefined
  return {
    update: vi.fn((request: Parameters<typeof watchEventsViaChannel>[1]) => {
      requestId = request.updateId ?? 0n
      requests.set(requestId, create(WatchEventsRequestSchema, request))
    }),
    close: vi.fn(),
    onEvent: (cb) => { onEvent = cb },
    onEnd: (cb) => { onEnd = cb },
    onError: (cb) => { onErr = cb },
    _emit: (resp) => {
      if (resp.event.case === 'updateAck' && !Object.hasOwn(resp.event.value, 'agentStates')) {
        const ack = resp.event.value
        const applied = requests.get(ack.updateId)
        // Model the Worker registry. A failed agent lookup keeps its prior state.
        if (applied && !ack.rejectedAgents.some(entry => entry.reason === WatchRejectionReason.LOOKUP_FAILED)) {
          const refused = new Set(ack.rejectedAgents.map(entry => entry.entityId))
          registered = new Map(applied.agents.filter(entry => !refused.has(entry.agentId)).map(entry => [
            entry.agentId,
            {
              agentId: entry.agentId,
              mode: entry.mode,
              replayId: entry.replayId,
            },
          ]))
        }
        onEvent?.(create(WatchEventsResponseSchema, {
          event: {
            case: 'updateAck',
            value: {
              ...ack,
              agentStates: [
                ...registered.values(),
              ].map(watchAgentState),
            },
          },
        }))
        return
      }
      onEvent?.(resp)
    },
    _end: () => onEnd?.(),
    _error: err => onErr?.(err),
    _requestId: () => requestId,
  }
}

describe('useWatchEventsStreams', () => {
  const WS = 'ws-test'
  let handles: FakeHandle[]
  let disposeRoot: (() => void) | undefined

  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
    handles = []
    disposeRoot?.()
    disposeRoot = undefined
    // Module mocks are shared across this file. Clear their calls before each case.
    // Otherwise, an earlier toast could satisfy a later case's assertion.
    vi.mocked(showWarnToastWithLoggedCause).mockClear()
    vi.mocked(watchEventsViaChannel).mockReset()
    vi.mocked(watchEventsViaChannel).mockImplementation(async (_workerId, request) => {
      const h = makeHandle(request.updateId, request)
      handles.push(h)
      return h as never
    })
  })

  afterEach(() => {
    disposeRoot?.()
    disposeRoot = undefined
    vi.mocked(channelManager.fatalCloseInfo).mockReturnValue(null)
    fatalCloseListeners.clear()
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllEnvs()
  })

  async function flush() {
    await Promise.resolve()
    await Promise.resolve()
  }

  function mount(plansFn: () => Map<string, WatchPlan>, opts: Partial<Pick<UseWatchEventsStreamsOpts, 'onEvent' | 'onHandleRetired' | 'onWorkerOnline' | 'onPromoted' | 'onReplayRequested' | 'onReplayRetired'>> = {}) {
    return createRoot((dispose) => {
      disposeRoot = dispose
      const harness = installTestBridge({ workspaceId: WS })
      const stores = createTestTabStores(WS)
      const plans = createMemo(plansFn)
      const hook = useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: opts.onEvent ?? (() => {}),
        ...(opts.onHandleRetired
          ? { onHandleRetired: opts.onHandleRetired }
          : {}),
        onWorkerOnline: opts.onWorkerOnline ?? (() => {}),
        onPromoted: opts.onPromoted ?? (() => {}),
        ...(opts.onReplayRequested
          ? { onReplayRequested: opts.onReplayRequested }
          : {}),
        ...(opts.onReplayRetired
          ? { onReplayRetired: opts.onReplayRetired }
          : {}),
      })
      return { harness, stores, dispose, hook }
    })
  }

  function identityPlans(identity: string, cursorSeq = 7n): Map<string, WatchPlan> {
    return new Map([
      [
        'w1',
        {
          agents: [
            create(WatchAgentEntrySchema, {
              agentId: 'child-1',
              mode: WatchMode.FULL,
              cursorSeq,
              windowTailSeq: cursorSeq - 1n,
              replay: WatchReplayMode.AFTER_CURSOR_OR_NONE,
            }),
            create(WatchAgentEntrySchema, { agentId: 'sibling-1', mode: WatchMode.FULL }),
            create(WatchAgentEntrySchema, { agentId: 'root-1', mode: WatchMode.NOTIFY }),
          ],
          terminals: [],
          terminalResync: new Set<string>(),
          agentReplayIdentities: new Map([
            ['child-1', identity],
            ['sibling-1', 'sibling-root'],
            ['root-1', 'unused-notify-context'],
          ]),
        },
      ],
    ])
  }

  /** Decode the exact recorded transport argument, including its generated defaults. */
  function recordedRequest(handle?: FakeHandle, updateIndex = 0): WatchEventsRequest {
    const request = handle
      ? handle.update.mock.calls[updateIndex]?.[0]
      : vi.mocked(watchEventsViaChannel).mock.calls.at(-1)?.[1]
    if (!request)
      throw new Error('The test requires an actual transmitted watch request.')
    return fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, request)))
  }

  function completeChildReplay(handle: FakeHandle, replayId: bigint): void {
    handle._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'agentEvent',
        value: {
          agentId: 'child-1',
          replay: { replayId, agentId: 'child-1' },
          event: {
            case: 'catchUpComplete',
            value: { latestSeq: 0n },
          },
        },
      },
    }))
  }

  it.each([false, true])('replaces changed FULL authority before transport with completed=%s', async (completed) => {
    const order: string[] = []
    const active = new Map<string, bigint>()
    const requested = vi.fn<NonNullable<UseWatchEventsStreamsOpts['onReplayRequested']>>((_workerId, replayId, entries) => {
      for (const entry of entries)
        active.set(entry.agentId, replayId)
      order.push(`requested:${entries.map(entry => entry.agentId).join(',')}`)
    })
    const retired = vi.fn<NonNullable<UseWatchEventsStreamsOpts['onReplayRetired']>>((_workerId, replayId, agentIds) => {
      for (const agentId of agentIds) {
        if (active.get(agentId) === replayId)
          active.delete(agentId)
      }
      order.push(`retired:${agentIds.join(',')}`)
    })
    const [context, setContext] = createSignal({ identity: 'before', cursor: 7n })
    mount(() => identityPlans(context().identity, context().cursor), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    const opening = recordedRequest()
    const handle = handles[0]!
    handle._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: opening.updateId,
          agentStates: opening.agents.map(watchAgentState),
        },
      },
    }))
    if (completed)
      completeChildReplay(handle, opening.updateId)
    order.length = 0
    const update = handle.update.getMockImplementation()
    handle.update.mockImplementation((request: Parameters<typeof watchEventsViaChannel>[1]) => {
      expect(active.get('child-1')).toBe(request.updateId)
      expect(active.get('sibling-1')).toBe(opening.updateId)
      expect(request).not.toHaveProperty('agentReplayIdentities')
      order.push('transport')
      update?.(request)
    })
    setContext({ identity: 'after', cursor: 9n })
    await flush()
    const replacement = recordedRequest(handle)
    expect(order).toEqual(['retired:child-1', 'requested:child-1', 'transport'])
    expect(retired).toHaveBeenCalledExactlyOnceWith('w1', opening.updateId, ['child-1'], 'replaced')
    expect(replacement.agents.find(entry => entry.agentId === 'child-1')).toMatchObject({ replayId: replacement.updateId, cursorSeq: 9n, windowTailSeq: 8n })
    expect(replacement.agents.find(entry => entry.agentId === 'sibling-1')?.replayId).toBe(opening.updateId)
    expect(replacement.agents.find(entry => entry.agentId === 'root-1')).toMatchObject({ mode: WatchMode.NOTIFY, replayId: 0n })
    expect(replacement.updateId).toBeGreaterThan(opening.updateId)
    expect(requested.mock.calls.at(-1)?.[3]).toEqual(new Map([
      ['child-1', 'after'],
      ['sibling-1', 'sibling-root'],
    ]))
    expect(vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1]).not.toHaveProperty('agentReplayIdentities')
    setContext({ identity: 'after', cursor: 99n })
    await flush()
    expect(handle.update).toHaveBeenCalledTimes(1)
    expect(requested).toHaveBeenCalledTimes(2)
  })

  it('cancels a full replay signal on demotion and replacement without cancelling a sibling', async () => {
    const [identity, setIdentity] = createSignal('owner-1')
    const [mode, setMode] = createSignal(WatchMode.FULL)
    const { hook } = mount(() => {
      const plans = identityPlans(identity())
      const plan = plans.get('w1')!
      plan.agents[0] = {
        ...plan.agents[0]!,
        mode: mode(),
      }
      return plans
    })
    await flush()
    const first = hook.agentReplaySignal('w1', 'child-1')
    const sibling = hook.agentReplaySignal('w1', 'sibling-1')
    expect(first?.aborted).toBe(false)
    expect(sibling?.aborted).toBe(false)
    const acknowledge = () => {
      const handle = handles[0]!
      const request = handle.update.mock.calls.length > 0
        ? recordedRequest(handle, handle.update.mock.calls.length - 1)
        : recordedRequest()
      handle._emit(create(WatchEventsResponseSchema, {
        event: {
          case: 'updateAck',
          value: {
            updateId: request.updateId,
            agentStates: request.agents.map(watchAgentState),
          },
        },
      }))
    }
    acknowledge()
    setIdentity('owner-2')
    await flush()
    expect(first?.aborted).toBe(true)
    expect(sibling?.aborted).toBe(false)
    const replacement = hook.agentReplaySignal('w1', 'child-1')
    expect(replacement).not.toBe(first)
    expect(replacement?.aborted).toBe(false)
    acknowledge()
    setMode(WatchMode.NOTIFY)
    await flush()
    expect(replacement?.aborted).toBe(true)
    expect(hook.agentReplaySignal('w1', 'child-1')).toBeUndefined()
    expect(sibling?.aborted).toBe(false)
    disposeRoot?.()
    expect(sibling?.aborted).toBe(true)
  })

  it('coalesces pending authority changes while preserving the transmitted identity snapshot', async () => {
    let finishOpen: ((handle: FakeHandle) => void) | undefined
    vi.mocked(watchEventsViaChannel).mockImplementationOnce(() => new Promise<Awaited<ReturnType<typeof watchEventsViaChannel>>>((resolve) => {
      finishOpen = handle => resolve(handle as never)
    }))
    const requested = vi.fn<NonNullable<UseWatchEventsStreamsOpts['onReplayRequested']>>()
    const retired = vi.fn()
    const [identity, setIdentity] = createSignal('before')
    mount(() => identityPlans(identity()), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    const opening = recordedRequest()
    const captured = requested.mock.calls[0]?.[3]
    expect(captured?.get('child-1')).toBe('before')
    setIdentity('intermediate')
    setIdentity('after')
    await flush()
    expect(requested).toHaveBeenCalledTimes(1)
    expect(captured?.get('child-1')).toBe('before')
    if (!finishOpen)
      throw new Error('The test requires its pending stream opening.')
    const handle = makeHandle(opening.updateId, opening)
    handles.push(handle)
    finishOpen(handle)
    await flush()
    await flush()
    const replacement = recordedRequest(handle)
    expect(handle.update).toHaveBeenCalledTimes(1)
    expect(requested).toHaveBeenCalledTimes(2)
    expect(requested.mock.calls[1]?.[3].get('child-1')).toBe('after')
    expect(captured?.get('child-1')).toBe('before')
    expect(replacement.agents.find(entry => entry.agentId === 'child-1')?.replayId).toBe(replacement.updateId)
    expect(replacement.agents.find(entry => entry.agentId === 'sibling-1')?.replayId).toBe(opening.updateId)
    expect(retired).toHaveBeenCalledExactlyOnceWith('w1', opening.updateId, ['child-1'], 'replaced')
  })

  it('copies authority before its source map changes in the replay callback', async () => {
    const identities = new Map([
      ['child-1', 'before'],
      ['sibling-1', 'sibling-root'],
    ])
    const requested = vi.fn<NonNullable<UseWatchEventsStreamsOpts['onReplayRequested']>>((_workerId, _replayId, _entries, captured) => {
      identities.set('child-1', 'changed-after-capture')
      expect(captured.get('child-1')).toBe('before')
    })
    mount(() => new Map([
      [
        'w1',
        {
          ...identityPlans('before').get('w1')!,
          agentReplayIdentities: identities,
        },
      ],
    ]), { onReplayRequested: requested })
    await flush()
    expect(requested).toHaveBeenCalledOnce()
    expect(requested.mock.calls[0]?.[3].get('child-1')).toBe('before')
    expect(identities.get('child-1')).toBe('changed-after-capture')
    expect(recordedRequest().agents[0]?.replayId).toBeGreaterThan(0n)
  })

  it('ignores an old acknowledgment and completion before a replacement refusal', async () => {
    const requested = vi.fn()
    const retired = vi.fn()
    const promoted = vi.fn()
    const [identity, setIdentity] = createSignal('before')
    mount(() => identityPlans(identity()), { onReplayRequested: requested, onReplayRetired: retired, onPromoted: promoted })
    await flush()
    const handle = handles[0]!
    const opening = recordedRequest()
    handle._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: opening.updateId,
          agentStates: opening.agents.map(watchAgentState),
        },
      },
    }))
    promoted.mockClear()
    setIdentity('after')
    await flush()
    const replacement = recordedRequest(handle)
    handle._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: opening.updateId,
          agentStates: opening.agents.map(watchAgentState),
        },
      },
    }))
    expect(promoted).not.toHaveBeenCalled()
    completeChildReplay(handle, opening.updateId)
    handle._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: replacement.updateId,
          rejectedAgents: [
            { entityId: 'child-1', reason: WatchRejectionReason.NOT_FOUND },
          ],
          agentStates: replacement.agents.filter(entry => entry.agentId !== 'child-1').map(watchAgentState),
        },
      },
    }))
    expect(retired.mock.calls).toEqual([
      [
        'w1',
        opening.updateId,
        ['child-1'],
        'replaced',
      ],
      [
        'w1',
        replacement.updateId,
        ['child-1'],
        'rejected',
      ],
    ])
    expect(promoted).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(60_000)
    await flush()
    expect(handle.update).toHaveBeenCalledTimes(1)
    expect(requested).toHaveBeenCalledTimes(2)
  })

  it('retires a refused replacement write and preserves an unrelated sibling receipt', async () => {
    const requested = vi.fn()
    const retired = vi.fn()
    const [identity, setIdentity] = createSignal('before')
    mount(() => identityPlans(identity()), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    const opening = recordedRequest()
    const handle = handles[0]!
    handle.update.mockImplementationOnce(() => {
      throw new Error('The replacement write was refused.')
    })
    setIdentity('after')
    await flush()
    await flush()
    expect(requested).toHaveBeenCalledTimes(3)
    const refusedId = requested.mock.calls[1]?.[1]
    const acceptedId = requested.mock.calls[2]?.[1]
    expect(acceptedId).toBeGreaterThan(refusedId)
    expect(retired.mock.calls).toEqual([
      [
        'w1',
        opening.updateId,
        ['child-1'],
        'replaced',
      ],
      [
        'w1',
        refusedId,
        ['child-1'],
        'rejected',
      ],
    ])
    expect(recordedRequest(handle, 1).agents.find(entry => entry.agentId === 'sibling-1')?.replayId).toBe(opening.updateId)
    expect(requested.mock.calls[2]?.[2]).toEqual([
      expect.objectContaining({ agentId: 'child-1', replayId: acceptedId }),
    ])
  })

  it('opens one stream per worker', async () => {
    const { harness } = mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
      [
        'w2',
        {
          agents: [
            { agentId: 'a2', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    emitAddTab({
      type: TabType.AGENT,
      id: 'a2',
      tileId: harness.rootTileId,
      position: '2',
      workerId: 'w2',
    })
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
  })

  it('requests replay ownership before the open reaches the transport', async () => {
    const order: string[] = []
    const requested = vi.fn(() => order.push('requested'))
    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      order.push('transport')
      const handle = makeHandle()
      handles.push(handle)
      return handle as never
    })
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            {
              agentId: 'a1',
              mode: WatchMode.FULL,
              cursorSeq: 17n,
              replay: WatchReplayMode.AFTER_CURSOR_OR_NONE,
            } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested })
    await flush()
    expect(order).toEqual(['requested', 'transport'])
    const request = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1]
    const entry = request?.agents?.[0]
    if (!request || !entry)
      throw new Error('The opening request must contain its agent entry.')
    expect(entry.cursorSeq).toBe(17n)
    expect(requested).toHaveBeenCalledWith('w1', request.updateId, [
      expect.objectContaining({ agentId: 'a1', cursorSeq: entry.cursorSeq, replay: WatchReplayMode.AFTER_CURSOR_OR_NONE }),
    ], new Map())
  })

  it('requests promotion replay before the update reaches the transport', async () => {
    const order: string[] = []
    const [mode, setMode] = createSignal(WatchMode.NOTIFY)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            {
              agentId: 'a1',
              mode: mode(),
            } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), {
      onReplayRequested: () => order.push('requested'),
    })
    await flush()
    expect(order).toEqual([])
    handles[0]!.update.mockImplementation(() => order.push('transport'))
    setMode(WatchMode.FULL)
    await flush()
    expect(order).toEqual(['requested', 'transport'])
  })

  it('keeps the real in-flight replay when a later request still asks for FULL', async () => {
    const requested = vi.fn()
    const [includeOther, setIncludeOther] = createSignal(false)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
            ...(includeOther()
              ? [
                  { agentId: 'a2', mode: WatchMode.NOTIFY } as never,
                ]
              : []),
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested })
    await flush()
    expect(requested).toHaveBeenCalledTimes(1)
    setIncludeOther(true)
    await flush()
    expect(handles[0]!.update).toHaveBeenCalledTimes(1)
    expect(requested).toHaveBeenCalledTimes(1)
  })

  it('carries the first replay identity and fixed cursors through a coalesced FULL request', async () => {
    const requested = vi.fn()
    const [cursor, setCursor] = createSignal(7n)
    const [tail, setTail] = createSignal(6n)
    const [includeOther, setIncludeOther] = createSignal(false)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            {
              agentId: 'a1',
              mode: WatchMode.FULL,
              replay: WatchReplayMode.AFTER_CURSOR_OR_NONE,
              cursorSeq: cursor(),
              windowTailSeq: tail(),
            } as never,
            ...(includeOther()
              ? [
                  { agentId: 'a2', mode: WatchMode.NOTIFY } as never,
                ]
              : []),
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested })
    await flush()
    const opening = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1]
    if (!opening)
      throw new Error('The test requires a transmitted opening request.')
    const first = fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, opening)))
    expect(first.agents[0]?.replayId).toBe(first.updateId)
    expect(first.agents[0]?.cursorSeq).toBe(7n)
    expect(first.agents[0]?.windowTailSeq).toBe(6n)
    batch(() => {
      setCursor(8n)
      setTail(7n)
    })
    await flush()
    expect(handles[0]!.update).not.toHaveBeenCalled()
    setIncludeOther(true)
    await flush()
    expect(handles[0]!.update).toHaveBeenCalledTimes(1)
    const update = handles[0]!.update.mock.calls[0]?.[0]
    if (!update)
      throw new Error('The changed interest must reach the transport.')
    const latest = fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, update)))
    expect(latest.updateId).not.toBe(first.updateId)
    expect(latest.agents.find(entry => entry.agentId === 'a1')).toMatchObject({ replayId: first.updateId, cursorSeq: 7n, windowTailSeq: 6n })
    expect(latest.agents.find(entry => entry.agentId === 'a2')?.replayId).toBe(0n)
    expect(requested).toHaveBeenCalledTimes(1)
  })

  it('gives a later FULL lifetime its own transmitted identity when the demotion is skipped', async () => {
    const [mode, setMode] = createSignal(WatchMode.FULL)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            {
              agentId: 'a1',
              mode: mode(),
              cursorSeq: 7n,
            } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    await flush()
    const firstId = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1].updateId
    setMode(WatchMode.NOTIFY)
    await flush()
    setMode(WatchMode.FULL)
    await flush()
    expect(handles[0]!.update).toHaveBeenCalledTimes(2)
    const demoted = fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, handles[0]!.update.mock.calls[0]?.[0])))
    const resumed = fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, handles[0]!.update.mock.calls[1]?.[0])))
    expect(demoted.agents[0]?.replayId).toBe(0n)
    expect(resumed.agents[0]?.replayId).toBe(resumed.updateId)
    expect(resumed.agents[0]?.replayId).not.toBe(firstId)
  })

  it('retires a skipped pending replay when the exact later ACK confirms no registration', async () => {
    const retired = vi.fn()
    const [includeOther, setIncludeOther] = createSignal(false)
    const { harness } = mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
            ...(includeOther()
              ? [
                  { agentId: 'a2', mode: WatchMode.NOTIFY } as never,
                ]
              : []),
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRetired: retired })
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    const openingId = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1].updateId
    setIncludeOther(true)
    await flush()
    const latestId = handles[0]!._requestId()
    expect(latestId).not.toBe(openingId)
    handles[0]!._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: latestId,
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED },
          ],
          agentStates: [],
        },
      },
    }))
    expect(retired).toHaveBeenCalledWith('w1', openingId, ['a1'], 'rejected')
  })

  it('opens a new replay receipt after reconnect and ignores old handle closure', async () => {
    const requested = vi.fn()
    const retired = vi.fn()
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    const previous = handles[0]!
    const firstId = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1].updateId
    previous._end()
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    const secondId = vi.mocked(watchEventsViaChannel).mock.calls[1]?.[1].updateId
    expect(requested).toHaveBeenCalledTimes(2)
    expect(firstId).not.toBe(secondId)
    expect(retired).toHaveBeenCalledWith('w1', firstId, ['a1'], 'closed')
    retired.mockClear()
    previous._end()
    previous._error(new Error('old handle'))
    expect(retired).not.toHaveBeenCalled()
  })

  it.each(['demoted', 'removed'] as const)('retires the exact replay when its agent is %s', async (reason) => {
    const retired = vi.fn()
    const [present, setPresent] = createSignal(true)
    const [mode, setMode] = createSignal(WatchMode.FULL)
    mount(() => new Map([
      [
        'w1',
        {
          agents: present()
            ? [
                {
                  agentId: 'a1',
                  mode: mode(),
                } as never,
              ]
            : [],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRetired: retired })
    await flush()
    const requestId = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1].updateId
    if (reason === 'demoted')
      setMode(WatchMode.NOTIFY)
    else
      setPresent(false)
    await flush()
    expect(retired).toHaveBeenCalledWith('w1', requestId, ['a1'], reason)
  })

  it('retires a rejected replay request without affecting another agent', async () => {
    const retired = vi.fn()
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
            { agentId: 'a2', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRetired: retired })
    await flush()
    const requestId = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1].updateId
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: {
          updateId: requestId,
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.NOT_FOUND },
          ],
          rejectedTerminals: [],
        },
      },
    } as unknown as WatchEventsResponse)
    expect(retired).toHaveBeenCalledWith('w1', requestId, ['a1'], 'rejected')
    expect(retired).toHaveBeenCalledTimes(1)
  })

  it('keeps request IDs unique when a worker leaves and returns', async () => {
    const [present, setPresent] = createSignal(true)
    mount(() => present()
      ? new Map([
          [
            'w1',
            {
              agents: [
                { agentId: 'a1', mode: WatchMode.FULL } as never,
              ],
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ])
      : new Map())
    await flush()
    const firstId = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1].updateId
    setPresent(false)
    await flush()
    setPresent(true)
    await flush()
    const secondId = vi.mocked(watchEventsViaChannel).mock.calls[1]?.[1].updateId
    expect(firstId).not.toBe(secondId)
  })

  it.each([2n, 9007199254740993n])('ignores an acknowledgment for unsent request %s', async (updateId) => {
    const promoted = vi.fn()
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onPromoted: promoted })
    await flush()
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: { updateId, rejectedAgents: [], rejectedTerminals: [] },
      },
    } as unknown as WatchEventsResponse)
    expect(promoted).not.toHaveBeenCalled()
  })

  it('copies each requested replay entry before the transport runs', async () => {
    const entry = { agentId: 'a1', mode: WatchMode.FULL, cursorSeq: 17n } as never
    const requested = vi.fn()
    mount(() => new Map([
      [
        'w1',
        {
          agents: [entry],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested })
    await flush()
    const transmitted = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1]
    const copied = requested.mock.calls[0]?.[2]
    expect(copied).toEqual(transmitted?.agents)
    expect(copied).not.toBe(transmitted?.agents)
    expect(copied?.[0]).not.toBe(entry)
  })

  it('retires a failed open before another request can begin', async () => {
    const order: string[] = []
    const requested = vi.fn<NonNullable<UseWatchEventsStreamsOpts['onReplayRequested']>>(() => {
      order.push('requested')
    })
    const retired = vi.fn(() => order.push('retired'))
    vi.mocked(watchEventsViaChannel).mockRejectedValueOnce(new Error('open refused'))
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    const firstId = vi.mocked(watchEventsViaChannel).mock.calls[0]?.[1].updateId
    expect(retired).toHaveBeenCalledWith('w1', firstId, ['a1'], 'closed')
    expect(order).toEqual(['requested', 'retired'])
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(order).toEqual(['requested', 'retired', 'requested'])
    expect(requested.mock.calls[1]?.[1]).not.toBe(firstId)
  })

  it('retires only the new promotion when an update send fails', async () => {
    const requested = vi.fn()
    const retired = vi.fn()
    const [mode, setMode] = createSignal(WatchMode.NOTIFY)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
            {
              agentId: 'a2',
              mode: mode(),
            } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    const handle = handles[0]!
    handle.update.mockImplementationOnce(() => {
      throw new Error('The update failed.')
    })
    setMode(WatchMode.FULL)
    await flush()
    expect(retired).toHaveBeenCalledTimes(1)
    const promotionId = requested.mock.calls[1]?.[1]
    expect(retired).toHaveBeenCalledWith('w1', promotionId, ['a2'], 'rejected')
    expect(requested.mock.calls[0]?.[2]).toEqual([
      expect.objectContaining({ agentId: 'a1' }),
    ])
    expect(requested.mock.calls[2]?.[2]).toEqual([
      expect.objectContaining({ agentId: 'a2' }),
    ])
    expect(requested.mock.calls[2]?.[1]).not.toBe(promotionId)
  })

  it('keeps an earlier replay when another request rejects an unchanged FULL entry', async () => {
    const requested = vi.fn()
    const retired = vi.fn()
    const onEvent = vi.fn()
    const [includeOther, setIncludeOther] = createSignal(false)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
            ...(includeOther()
              ? [
                  { agentId: 'a2', mode: WatchMode.NOTIFY } as never,
                ]
              : []),
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested, onReplayRetired: retired, onEvent })
    await flush()
    const replayId = handles[0]!._requestId()
    const completed = create(WatchEventsResponseSchema, {
      event: {
        case: 'agentEvent',
        value: create(AgentEventSchema, {
          agentId: 'a1',
          replay: { replayId, agentId: 'a1' },
          event: {
            case: 'catchUpComplete',
            value: { latestSeq: 0n },
          },
        }),
      },
    })
    handles[0]!._emit(completed)
    expect(onEvent).toHaveBeenCalledWith('w1', completed, handles[0])
    setIncludeOther(true)
    await flush()
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: {
          updateId: handles[0]!._requestId(),
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.NOT_FOUND },
          ],
          rejectedTerminals: [],
        },
      },
    } as unknown as WatchEventsResponse)
    expect(requested).toHaveBeenCalledTimes(1)
    expect(retired).not.toHaveBeenCalled()
    // NOT_FOUND removes the worker's registration. A later real revision promotes again.
    setIncludeOther(false)
    await flush()
    expect(requested).toHaveBeenCalledTimes(2)
    expect(requested).toHaveBeenLastCalledWith('w1', handles[0]!._requestId(), [
      expect.objectContaining({ agentId: 'a1' }),
    ], new Map())
  })

  it.each([
    {
      label: 'the exact origin',
      origin: 'a1',
      wrongLifetime: false,
      completed: true,
    },
    {
      label: 'an empty origin',
      origin: '',
      wrongLifetime: false,
      completed: false,
    },
    {
      label: 'another origin',
      origin: 'a2',
      wrongLifetime: false,
      completed: false,
    },
    {
      label: 'another lifetime',
      origin: 'a1',
      wrongLifetime: true,
      completed: false,
    },
  ])('accepts completion only from its current FULL origin: $label', async ({ origin, wrongLifetime, completed }) => {
    const retired = vi.fn()
    const [includeOther, setIncludeOther] = createSignal(false)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
            ...(includeOther()
              ? [
                  { agentId: 'a2', mode: WatchMode.NOTIFY } as never,
                ]
              : []),
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRetired: retired })
    await flush()
    const handle = handles[0]!
    const replayId = handle._requestId()
    handle._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'agentEvent',
        value: create(AgentEventSchema, {
          agentId: 'a1',
          replay: {
            replayId: wrongLifetime
              ? replayId + 1n
              : replayId,
            agentId: origin,
          },
          event: {
            case: 'catchUpComplete',
            value: { latestSeq: 0n },
          },
        }),
      },
    }))
    setIncludeOther(true)
    await flush()
    handle._emit(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: handle._requestId(),
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.NOT_FOUND },
          ],
          agentStates: [],
        },
      },
    }))
    if (completed)
      expect(retired).not.toHaveBeenCalled()
    else
      expect(retired).toHaveBeenCalledExactlyOnceWith('w1', replayId, ['a1'], 'rejected')
  })

  it('groups teardown by each replay request and ignores late open resolution', async () => {
    const requested = vi.fn()
    const retired = vi.fn()
    const [mode, setMode] = createSignal(WatchMode.NOTIFY)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
            {
              agentId: 'a2',
              mode: mode(),
            } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    setMode(WatchMode.FULL)
    await flush()
    disposeRoot?.()
    disposeRoot = undefined
    expect(retired.mock.calls).toEqual([
      [
        'w1',
        requested.mock.calls[0]?.[1],
        ['a1'],
        'closed',
      ],
      [
        'w1',
        requested.mock.calls[1]?.[1],
        ['a2'],
        'closed',
      ],
    ])
    expect(handles[0]!.close).toHaveBeenCalledOnce()

    let resolveOpen!: (handle: FakeHandle) => void
    vi.mocked(watchEventsViaChannel).mockImplementationOnce(() => new Promise<FakeHandle>((resolve) => {
      resolveOpen = resolve
    }) as never)
    const second = mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a3', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onReplayRequested: requested, onReplayRetired: retired })
    await flush()
    const lastRequestId = vi.mocked(watchEventsViaChannel).mock.calls.at(-1)?.[1].updateId
    second.dispose()
    disposeRoot = undefined
    const lateHandle = makeHandle()
    resolveOpen(lateHandle)
    await flush()
    expect(retired).toHaveBeenLastCalledWith('w1', lastRequestId, ['a3'], 'closed')
    expect(lateHandle.close).toHaveBeenCalledOnce()
  })

  it('removes each exact receipt when the worker leaves the plan', async () => {
    const retired = vi.fn()
    const [present, setPresent] = createSignal(true)
    mount(() => present()
      ? new Map([
          [
            'w1',
            {
              agents: [
                { agentId: 'a1', mode: WatchMode.FULL } as never,
              ],
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ])
      : new Map(), { onReplayRetired: retired })
    await flush()
    const requestId = handles[0]!._requestId()
    setPresent(false)
    await flush()
    expect(retired).toHaveBeenCalledWith('w1', requestId, ['a1'], 'removed')
    expect(retired).toHaveBeenCalledOnce()
  })

  it('ignores a failed old open after the worker leaves and returns', async () => {
    let rejectOldOpen!: (error: unknown) => void
    vi.mocked(watchEventsViaChannel).mockImplementationOnce(() => new Promise<Awaited<ReturnType<typeof watchEventsViaChannel>>>((_resolve, reject) => {
      rejectOldOpen = reject
    }))
    const online = vi.fn()
    const [present, setPresent] = createSignal(true)
    mount(() => present()
      ? new Map([
          [
            'w1',
            {
              agents: [
                { agentId: 'a1', mode: WatchMode.FULL } as never,
              ],
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ])
      : new Map(), { onWorkerOnline: online })
    await flush()
    setPresent(false)
    await flush()
    setPresent(true)
    await flush()
    expect(handles).toHaveLength(1)
    expect(online).toHaveBeenCalledWith('w1', true)
    online.mockClear()
    rejectOldOpen(new ChannelError('transport', 'The old open failed.'))
    await flush()
    expect(online).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
    expect(handles[0]!.close).not.toHaveBeenCalled()
  })

  it.each([0n, 9007199254740993n])('keeps the rejection retry cap after invalid settled ACK %s', async (invalidId) => {
    const { harness } = mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    const handle = handles[0]!
    for (let i = 0; i < 10; i++) {
      handle._emit({
        event: {
          case: 'updateAck',
          value: {
            updateId: handle._requestId(),
            rejectedAgents: [
              { entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED },
            ],
            rejectedTerminals: [],
          },
        },
      } as unknown as WatchEventsResponse)
      handle._emit({
        event: {
          case: 'updateAck',
          value: { updateId: invalidId, rejectedAgents: [], rejectedTerminals: [] },
        },
      } as unknown as WatchEventsResponse)
      await vi.advanceTimersByTimeAsync(20_000)
      await flush()
    }
    expect(handle.update).toHaveBeenCalledTimes(8)
  })

  it('ignores events and closure callbacks from a replaced stream', async () => {
    const onEvent = vi.fn()
    const onWorkerOnline = vi.fn()
    const onHandleRetired = vi.fn()
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]), { onEvent, onWorkerOnline, onHandleRetired })
    await flush()
    const previous = handles[0]
    if (previous === undefined)
      throw new Error('expected a replaced stream handle')
    previous._end()
    expect(onHandleRetired).toHaveBeenCalledExactlyOnceWith(previous)
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(handles).toHaveLength(2)
    const current = handles[1]
    if (current === undefined)
      throw new Error('expected a live stream handle')
    onEvent.mockClear()
    onWorkerOnline.mockClear()
    const response = {
      event: {
        case: 'agentEvent',
        value: { agentId: 'a1' },
      },
    } as WatchEventsResponse
    previous._emit(response)
    previous._end()
    previous._error(new ChannelError('transport', 'old stream closed'))
    expect(onEvent).not.toHaveBeenCalled()
    expect(onWorkerOnline).not.toHaveBeenCalled()
    current._emit(response)
    expect(onEvent).toHaveBeenCalledExactlyOnceWith('w1', response, current)
    expect(onHandleRetired).toHaveBeenCalledExactlyOnceWith(previous)
    await vi.advanceTimersByTimeAsync(5000)
    expect(handles).toHaveLength(2)
  })

  it('plan mode change sends update without re-opening', async () => {
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    const [mode, setMode] = createSignal(WatchMode.NOTIFY)
    createRoot((dispose) => {
      disposeRoot = dispose
      const plans = createMemo(() => new Map([
        [
          'w1',
          {
            agents: [
              {
                agentId: 'a1',
                mode: mode(),
              } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]))
      useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: () => {},
        onWorkerOnline: () => {},
        onPromoted: () => {},
      })
    })
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
    setMode(WatchMode.FULL)
    await flush()
    expect(handles[0]!.update).toHaveBeenCalled()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
  })

  it.each([WatchMode.FULL, WatchMode.NOTIFY])('keeps mode %s when an opposite change is cancelled before transmission', async (initial) => {
    const opposite = initial === WatchMode.FULL
      ? WatchMode.NOTIFY
      : WatchMode.FULL
    const [mode, setMode] = createSignal(initial)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            {
              agentId: 'a1',
              mode: mode(),
            } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    await flush()
    const handle = handles[0]!
    handle._emit({
      event: {
        case: 'updateAck',
        value: { updateId: 1n, rejectedAgents: [], rejectedTerminals: [] },
      },
    } as unknown as WatchEventsResponse)
    setMode(opposite)
    setMode(initial)
    await flush()
    expect(handle.update).not.toHaveBeenCalled()
    expect(handle.close).not.toHaveBeenCalled()
    expect(watchEventsViaChannel).toHaveBeenCalledOnce()
  })

  it.each([WatchMode.FULL, WatchMode.NOTIFY])('restores mode %s while an opposite revision awaits acknowledgment', async (initial) => {
    const opposite = initial === WatchMode.FULL
      ? WatchMode.NOTIFY
      : WatchMode.FULL
    const [mode, setMode] = createSignal(initial)
    mount(() => new Map([
      [
        'w1',
        {
          agents: [
            {
              agentId: 'a1',
              mode: mode(),
            } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    await flush()
    const handle = handles[0]!
    const acknowledge = (updateId: bigint) => handle._emit({
      event: {
        case: 'updateAck',
        value: { updateId, rejectedAgents: [], rejectedTerminals: [] },
      },
    } as unknown as WatchEventsResponse)
    acknowledge(1n)
    setMode(opposite)
    await flush()
    expect(handle.update).toHaveBeenLastCalledWith(expect.objectContaining({
      updateId: 2n,
      agents: [
        expect.objectContaining({ mode: opposite }),
      ],
    }))
    setMode(initial)
    await flush()
    expect(handle.update).toHaveBeenLastCalledWith(expect.objectContaining({
      updateId: 3n,
      agents: [
        expect.objectContaining({ mode: initial }),
      ],
    }))
    acknowledge(2n)
    acknowledge(3n)
    setMode(opposite)
    await flush()
    expect(handle.update).toHaveBeenLastCalledWith(expect.objectContaining({
      updateId: 4n,
      agents: [
        expect.objectContaining({ mode: opposite }),
      ],
    }))
    expect(watchEventsViaChannel).toHaveBeenCalledOnce()
  })

  it('invalidates only readers of the Worker whose retry wait changes', async () => {
    const { hook } = mount(() => identityPlans('first'))
    await flush()
    createRoot((dispose) => {
      const sibling = vi.fn(() => hook.isWaiting('sibling'))
      const read = createMemo(sibling)
      try {
        expect(read()).toBe(false)
        handles[0]!._end()
        expect(hook.isWaiting('w1')).toBe(true)
        expect(read()).toBe(false)
        expect(sibling).toHaveBeenCalledOnce()
      }
      finally {
        dispose()
      }
    })
  })

  it('wakes only the selected watch with current interest and resets its delay', async () => {
    const [cursor, setCursor] = createSignal(7n)
    const onWorkerOnline = vi.fn()
    const { hook } = mount(() => {
      const plans = identityPlans(String(cursor()), cursor())
      plans.set('w2', {
        agents: [],
        terminals: [],
        terminalResync: new Set(),
      })
      return plans
    }, { onWorkerOnline })
    await flush()
    handles[0]!._end()
    await vi.advanceTimersByTimeAsync(1000)
    const old = hook.abortSignalFor('w1')!
    const sibling = hook.abortSignalFor('w2')!
    handles[2]!._error(new ChannelError('transport', 'lost'))
    handles[1]!._end()
    onWorkerOnline.mockClear()
    setCursor(22n)
    hook.reconnectNow('w1')
    hook.reconnectNow('w1')
    expect(old.aborted).toBe(true)
    expect(sibling.aborted).toBe(false)
    expect(onWorkerOnline).not.toHaveBeenCalled()
    expect(recordedRequest().agents[0]?.cursorSeq).toBe(22n)
    expect(recordedRequest().updateId).toBeGreaterThan(handles[2]!._requestId())
    await flush()
    expect(handles).toHaveLength(4)
    expect(hook.isWaiting('w2')).toBe(true)
    expect(hook.isWaiting('w1')).toBe(false)
    handles[3]!._error(new Error('application failure'))
    await vi.advanceTimersByTimeAsync(999)
    expect(handles).toHaveLength(4)
    await vi.advanceTimersByTimeAsync(1)
    expect(handles).toHaveLength(6)
    await vi.advanceTimersByTimeAsync(2000)
    expect(handles).toHaveLength(6)
    expect(showWarnToastWithLoggedCause).not.toHaveBeenCalled()
  })

  it('ignores wakes during an open, after removal, disposal or fatal refusal', async () => {
    const [plans, setPlans] = createSignal(identityPlans('first'))
    const { hook, dispose } = mount(plans)
    await flush()
    hook.reconnectNow('')
    hook.reconnectNow('missing')
    hook.reconnectNow('w1')
    expect(handles[0]!.close).not.toHaveBeenCalled()
    const pending = deferred<WatchEventsHandle>()
    vi.mocked(watchEventsViaChannel).mockReturnValueOnce(pending.promise)
    handles[0]!._end()
    hook.reconnectNow('w1')
    const opening = hook.abortSignalFor('w1')
    hook.reconnectNow('w1')
    expect(hook.isWaiting('w1')).toBe(false)
    expect(opening?.aborted).toBe(false)
    pending.reject(new ChannelError('transport', 'offline'))
    await flush()
    expect(hook.isWaiting('w1')).toBe(true)
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
    hook.reconnectNow('w1')
    await flush()
    handles[1]!._end()
    setPlans(identityPlans('second'))
    await flush()
    handles[2]!._error(new ChannelError('transport', 'fatal', { fatal: true }))
    hook.reconnectNow('w1')
    await vi.advanceTimersByTimeAsync(3000)
    expect(handles).toHaveLength(3)
    setPlans(new Map())
    hook.reconnectNow('w1')
    setPlans(identityPlans('third'))
    await flush()
    handles[3]!._end()
    vi.mocked(channelManager.fatalCloseInfo).mockReturnValue({} as never)
    try {
      hook.reconnectNow('w1')
      expect(hook.isWaiting('w1')).toBe(false)
      await vi.advanceTimersByTimeAsync(3000)
      expect(handles).toHaveLength(4)
    }
    finally {
      vi.mocked(channelManager.fatalCloseInfo).mockReturnValue(null)
    }
    dispose()
    hook.reconnectNow('w1')
    expect(hook.isWaiting('w1')).toBe(false)
  })

  it('transport error marks worker offline and reconnects', async () => {
    const online: boolean[] = []
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
      {
        onWorkerOnline: (_w, o) => online.push(o),
      },
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    handles[0]!._error(new ChannelError('transport', 'lost'))
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(online).toContain(false)
    expect(vi.mocked(watchEventsViaChannel).mock.calls.length).toBeGreaterThanOrEqual(2)
  })

  // A fatal close still marks the worker offline and clears live indicators. It schedules no
  // reconnect timer or reconnect toast.

  it('a fatal relay close marks the worker offline without a reconnecting toast', async () => {
    const online: boolean[] = []
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
      {
        onWorkerOnline: (_w, o) => online.push(o),
      },
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    handles[0]!._error(new ChannelError('transport', 'too many places', { fatal: true }))
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(online).toContain(false)
    expect(showWarnToastWithLoggedCause).not.toHaveBeenCalled()
  })

  // A brief mobile connection loss can recover on the first reconnect. Show no outage toast when
  // that reconnect succeeds.

  it('says nothing about a drop the first redial repairs', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
    await flush()
    expect(showWarnToastWithLoggedCause, 'the loss itself is never announced').not.toHaveBeenCalled()

    // The first reconnect succeeds and ends this outage.
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(120_000)
    await flush()
    expect(showWarnToastWithLoggedCause).not.toHaveBeenCalled()
  })

  // Report the outage after the quiet reconnect attempts fail.
  it('announces an outage once the quiet redials are spent', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      throw new ChannelError('transport', 'channel disconnected')
    })
    handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
    await flush()

    // The first reconnect fails after about one second. Keep that first failure quiet.
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(showWarnToastWithLoggedCause).not.toHaveBeenCalled()

    // The second reconnect fails after about two more seconds.
    // Both quiet attempts failed, so report the outage.
    await vi.advanceTimersByTimeAsync(2000)
    await flush()
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(1)
    // Show the caller's connection message. Keep the transport diagnostic in the log.

    expect(vi.mocked(showWarnToastWithLoggedCause).mock.calls[0]![0]).toContain('Connection to worker lost')
  })

  // The end-to-end test waits for this event after each failed reconnect.
  // Each failure permits another attempt to report the same outage.
  it('reports the loss and each failed redial in a dev build, after the announcement decided', async () => {
    vi.stubEnv('LEAPMUX_DEV', '1')
    const reports: unknown[] = []
    const record = (event: Event) => reports.push({
      ...(event as CustomEvent<Record<string, unknown>>).detail,
      announced: vi.mocked(showWarnToastWithLoggedCause).mock.calls.length,
    })
    window.addEventListener('leapmux:watch-events-redial', record)
    try {
      const { harness } = mount(
        () => new Map([
          [
            'w1',
            {
              agents: [
                { agentId: 'a1', mode: WatchMode.FULL } as never,
              ],
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ]),
      )
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await flush()
      vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
        throw new ChannelError('transport', 'channel disconnected')
      })
      handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
      await flush()
      await vi.advanceTimersByTimeAsync(1000)
      await flush()
      await vi.advanceTimersByTimeAsync(2000)
      await flush()
      await vi.advanceTimersByTimeAsync(4000)
      await flush()
      expect(reports).toEqual([
        { workerId: 'w1', failures: 1, announced: 0 },
        { workerId: 'w1', failures: 2, announced: 0 },
        { workerId: 'w1', failures: 3, announced: 1 },
        { workerId: 'w1', failures: 4, announced: 1 },
      ])
    }
    finally {
      window.removeEventListener('leapmux:watch-events-redial', record)
    }
  })

  it('reports no redial outside a dev build', async () => {
    vi.stubEnv('LEAPMUX_DEV', '')
    const reports: unknown[] = []
    const record = (event: Event) => reports.push(event)
    window.addEventListener('leapmux:watch-events-redial', record)
    try {
      const { harness } = mount(
        () => new Map([
          [
            'w1',
            {
              agents: [
                { agentId: 'a1', mode: WatchMode.FULL } as never,
              ],
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ]),
      )
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await flush()
      handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
      await flush()
      expect(reports).toEqual([])
    }
    finally {
      window.removeEventListener('leapmux:watch-events-redial', record)
    }
  })

  // Report the continuing outage with one toast.
  // Later reconnect failures must not add more outage toasts.
  it('announces a continuing outage only once', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      throw new ChannelError('transport', 'channel disconnected')
    })
    handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
    await flush()
    await vi.advanceTimersByTimeAsync(300_000)
    await flush()
    expect(vi.mocked(watchEventsViaChannel).mock.calls.length, 'it is still redialing').toBeGreaterThan(3)
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(1)
  })

  // One Hub outage can disconnect several workers. Show one outage toast.
  it('announces one outage, not one per worker', async () => {
    const { harness } = mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
      [
        'w2',
        {
          agents: [
            { agentId: 'a2', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    emitAddTab({
      type: TabType.AGENT,
      id: 'a2',
      tileId: harness.rootTileId,
      position: '2',
      workerId: 'w2',
    })
    await flush()
    expect(handles).toHaveLength(2)
    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      throw new ChannelError('transport', 'channel disconnected')
    })
    handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
    handles[1]!._error(new ChannelError('transport', 'channel disconnected'))
    await flush()
    await vi.advanceTimersByTimeAsync(300_000)
    await flush()
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(1)
  })

  it('keeps the outage latch while a sibling worker is still down', async () => {
    const { harness } = mount(() => new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
      [
        'w2',
        {
          agents: [
            { agentId: 'a2', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    emitAddTab({
      type: TabType.AGENT,
      id: 'a2',
      tileId: harness.rootTileId,
      position: '2',
      workerId: 'w2',
    })
    await flush()
    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      throw new ChannelError('transport', 'channel disconnected')
    })
    handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
    handles[1]!._error(new ChannelError('transport', 'channel disconnected'))
    await flush()
    await vi.advanceTimersByTimeAsync(10_000)
    await flush()
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(1)

    vi.mocked(watchEventsViaChannel).mockImplementation(async (id: string) => {
      if (id === 'w1') {
        const h = makeHandle()
        handles.push(h)
        return h as never
      }
      throw new ChannelError('transport', 'channel disconnected')
    })
    await vi.advanceTimersByTimeAsync(300_000)
    await flush()
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(1)
  })

  // Clear the toast state when the outage ends. A later outage must report its own toast.
  it('announces a second outage after the link came back', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()

    const failOpen = async () => {
      throw new ChannelError('transport', 'channel disconnected')
    }
    vi.mocked(watchEventsViaChannel).mockImplementation(failOpen as never)
    handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
    await flush()
    await vi.advanceTimersByTimeAsync(10_000)
    await flush()
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(1)

    // Keep the reopened stream open for the healthy window. That ends the streak
    // and starts a new quiet period for the next outage.

    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      const h = makeHandle()
      handles.push(h)
      return h as never
    })
    await vi.advanceTimersByTimeAsync(60_000)
    await flush()
    const reopened = handles[handles.length - 1]!
    await vi.advanceTimersByTimeAsync(STREAM_HEALTHY_AFTER_MS)
    await flush()

    vi.mocked(watchEventsViaChannel).mockImplementation(failOpen as never)
    reopened._error(new ChannelError('transport', 'channel disconnected'))
    await flush()
    expect(showWarnToastWithLoggedCause, 'the new outage gets its own grace period').toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(10_000)
    await flush()
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledTimes(2)
  })

  // A failed open must retain its retry delay. A pending plan in finally would instead schedule
  // another immediate drain.

  it('honours the backoff between redials instead of looping on microtasks', async () => {
    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      throw new ChannelError('transport', 'channel disconnected')
    })
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    // No timer advance at all: the first open is the only one allowed.
    for (let i = 0; i < 50; i++)
      await Promise.resolve()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)

    // The second open waits one second. The third waits two more seconds.
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1999)
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1)
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(3)
  })

  describe('reconnect streak', () => {
    /** Mount one stream of an agent tab. */
    async function mountOneStream() {
      const { harness } = mount(
        () => new Map([
          [
            'w1',
            {
              agents: [
                { agentId: 'a1', mode: WatchMode.FULL } as never,
              ],
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ]),
      )
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await flush()
    }

    /** Deliver a frame that decodes, then fail the stream as a frame that does not decode fails it. */
    async function sendGoodThenBadFrame() {
      const stream = handles.at(-1)!
      stream._emit({
        event: { case: 'agentEvent', value: {} },
      } as never)
      stream._error(new ChannelError('client', 'decode a message of stream WatchEvents: bad wire type'))
      await flush()
    }

    // A worker that replays a bad frame delivers the frames in front of it on
    // each attempt. A good frame must not reset the streak: the reconnect would
    // come at the minimum delay for the life of the page, and it would stay
    // below the toast threshold, with the worker never marked offline.
    it('keeps the streak when a good frame precedes the bad one', async () => {
      await mountOneStream()

      await sendGoodThenBadFrame()
      await vi.advanceTimersByTimeAsync(1000)
      await flush()
      expect(handles).toHaveLength(2)

      await sendGoodThenBadFrame()
      await vi.advanceTimersByTimeAsync(1999)
      await flush()
      expect(handles, 'the second reconnect waits for the doubled delay').toHaveLength(2)
      await vi.advanceTimersByTimeAsync(1)
      await flush()
      expect(handles).toHaveLength(3)

      await sendGoodThenBadFrame()
      await vi.advanceTimersByTimeAsync(3999)
      await flush()
      expect(handles, 'the third reconnect doubles again').toHaveLength(3)
      await vi.advanceTimersByTimeAsync(1)
      await flush()
      expect(handles).toHaveLength(4)
      expect(showWarnToastWithLoggedCause, 'the failures reach the outage toast').toHaveBeenCalledOnce()
    })

    it('starts a new streak after a stream that stayed open for the healthy window', async () => {
      await mountOneStream()
      await sendGoodThenBadFrame()
      await vi.advanceTimersByTimeAsync(1000)
      await flush()
      await sendGoodThenBadFrame()
      await vi.advanceTimersByTimeAsync(2000)
      await flush()
      expect(handles).toHaveLength(3)

      await vi.advanceTimersByTimeAsync(STREAM_HEALTHY_AFTER_MS)
      await sendGoodThenBadFrame()

      await vi.advanceTimersByTimeAsync(999)
      await flush()
      expect(handles).toHaveLength(3)
      await vi.advanceTimersByTimeAsync(1)
      await flush()
      expect(handles, 'the streak restarts at the minimum delay').toHaveLength(4)
      expect(showWarnToastWithLoggedCause, 'a stream that proved healthy starts a new quiet period').not.toHaveBeenCalled()
    })

    it('keeps the streak of a stream that ended before the healthy window closed', async () => {
      await mountOneStream()
      await sendGoodThenBadFrame()
      await vi.advanceTimersByTimeAsync(1000)
      await flush()

      await vi.advanceTimersByTimeAsync(STREAM_HEALTHY_AFTER_MS - 1)
      await sendGoodThenBadFrame()

      await vi.advanceTimersByTimeAsync(1999)
      await flush()
      expect(handles, 'one millisecond short of the window proves nothing').toHaveLength(2)
      await vi.advanceTimersByTimeAsync(1)
      await flush()
      expect(handles).toHaveLength(3)
    })

    it('starts a fresh doubled wait after a plan change interrupts backoff and fails', async () => {
      const [agents, setAgents] = createSignal(['a1'])
      const { harness, hook } = mount(
        () => new Map([
          [
            'w1',
            {
              agents: agents().map(agentId => ({ agentId, mode: WatchMode.FULL }) as never),
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ]),
      )
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await flush()
      handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
      await flush()

      await vi.advanceTimersByTimeAsync(900)
      vi.mocked(watchEventsViaChannel).mockRejectedValueOnce(new ChannelError('transport', 'refused'))
      setAgents(['a1', 'a2'])
      await flush()
      expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
      expect(hook.isWaiting('w1')).toBe(true)
      await vi.advanceTimersByTimeAsync(1999)
      expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(1)
      expect(watchEventsViaChannel).toHaveBeenCalledTimes(3)
    })

    it('cancels the old redial timer when a plan change opens a new stream', async () => {
      const [agents, setAgents] = createSignal(['a1'])
      const { harness, hook } = mount(
        () => new Map([
          [
            'w1',
            {
              agents: agents().map(agentId => ({ agentId, mode: WatchMode.FULL }) as never),
              terminals: [],
              terminalResync: new Set<string>(),
            },
          ],
        ]),
      )
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await flush()
      handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
      await flush()

      setAgents(['a1', 'a2'])
      await flush()
      expect(handles, 'the plan change opens a stream before the delay ends').toHaveLength(2)
      const signal = hook.abortSignalFor('w1')

      await vi.advanceTimersByTimeAsync(1000)
      await flush()

      expect(handles, 'the timer opens no second stream').toHaveLength(2)
      expect(signal?.aborted, 'the timer leaves the signal of the open stream alone').toBe(false)
      expect(hook.abortSignalFor('w1')).toBe(signal)
    })

    // A failed open never held a stream, so it proves nothing about the next one.
    it('keeps the streak across a failed open that follows a healthy stream', async () => {
      await mountOneStream()
      await vi.advanceTimersByTimeAsync(STREAM_HEALTHY_AFTER_MS)
      vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
        throw new ChannelError('transport', 'channel disconnected')
      })
      handles[0]!._error(new ChannelError('transport', 'channel disconnected'))
      await flush()

      await vi.advanceTimersByTimeAsync(1000)
      await flush()
      expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(1999)
      await flush()
      expect(watchEventsViaChannel, 'the failed open keeps the doubled delay').toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(1)
      await flush()
      expect(watchEventsViaChannel).toHaveBeenCalledTimes(3)
    })
  })

  // A fatal relay refusal rejects another open before network access. Schedule no repeated
  // reconnect while that refusal remains.

  it('a fatal stream error arms no reconnect timer', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
    handles[0]!._error(new ChannelError('transport', 'too many places', { fatal: true }))
    await vi.advanceTimersByTimeAsync(120_000)
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
  })

  // An open can fail with the fatal relay refusal. The catch branch must not schedule the next
  // reconnect.

  it('a fatal open failure does not retry forever', async () => {
    vi.mocked(watchEventsViaChannel).mockImplementation(async () => {
      throw new ChannelError('transport', 'too many places', { fatal: true })
    })
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(120_000)
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
  })

  it('plan changes enqueue synchronously without awaiting channel open', async () => {
    let resolveOpen!: (h: FakeHandle) => void
    vi.mocked(watchEventsViaChannel).mockImplementation(() => new Promise<FakeHandle>((resolve) => {
      resolveOpen = resolve
    }) as never)
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    const [mode, setMode] = createSignal(WatchMode.NOTIFY)
    createRoot((dispose) => {
      disposeRoot = dispose
      const plans = createMemo(() => new Map([
        [
          'w1',
          {
            agents: [
              {
                agentId: 'a1',
                mode: mode(),
              } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]))
      useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: () => {},
        onWorkerOnline: () => {},
        onPromoted: () => {},
      })
    })
    await Promise.resolve()
    setMode(WatchMode.FULL)
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
    expect(handles).toHaveLength(0)
    const h = makeHandle()
    resolveOpen(h)
    await flush()
    // Send the pending FULL plan after the stream opens. Update that stream without opening another stream.
    expect(h.update).toHaveBeenCalled()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(1)
  })

  it('coalesces rapid plan changes into one wire update', async () => {
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    const [mode, setMode] = createSignal(WatchMode.NOTIFY)
    createRoot((dispose) => {
      disposeRoot = dispose
      const plans = createMemo(() => new Map([
        [
          'w1',
          {
            agents: [
              {
                agentId: 'a1',
                mode: mode(),
              } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]))
      useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: () => {},
        onWorkerOnline: () => {},
        onPromoted: () => {},
      })
    })
    await flush()
    handles[0]!.update.mockClear()
    batch(() => {
      setMode(WatchMode.FULL)
      setMode(WatchMode.NOTIFY)
      setMode(WatchMode.FULL)
    })
    await flush()
    expect(handles[0]!.update).toHaveBeenCalledTimes(1)
    expect(recordedRequest(handles[0]).agents[0]?.mode).toBe(WatchMode.FULL)
  })

  it('cancels a worker stream when its last tab leaves the plan', async () => {
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    emitAddTab({
      type: TabType.AGENT,
      id: 'a2',
      tileId: harness.rootTileId,
      position: '2',
      workerId: 'w2',
    })
    const [plans, setPlans] = createSignal(new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
      [
        'w2',
        {
          agents: [
            { agentId: 'a2', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    createRoot((dispose) => {
      disposeRoot = dispose
      useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: () => {},
        onWorkerOnline: () => {},
        onPromoted: () => {},
      })
    })
    await flush()
    expect(handles).toHaveLength(2)
    setPlans(new Map([
      [
        'w2',
        {
          agents: [
            { agentId: 'a2', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    await flush()
    expect(handles[0]!.close).toHaveBeenCalled()
    expect(handles[1]!.close).not.toHaveBeenCalled()
  })

  it('retries LOOKUP_FAILED when the tab still exists', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    handles[0]!.update.mockClear()
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: {
          updateId: handles[0]!._requestId(),
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED },
          ],
          rejectedTerminals: [],
        },
      },
    } as unknown as WatchEventsResponse)
    await vi.advanceTimersByTimeAsync(500)
    await flush()
    expect(handles[0]!.update).toHaveBeenCalledTimes(1)
  })

  it('does not retry NOT_FOUND even when the tab exists', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    handles[0]!.update.mockClear()
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: {
          updateId: handles[0]!._requestId(),
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.NOT_FOUND },
          ],
          rejectedTerminals: [],
        },
      },
    } as unknown as WatchEventsResponse)
    await vi.advanceTimersByTimeAsync(5000)
    await flush()
    expect(handles[0]!.update).not.toHaveBeenCalled()
  })

  it('does not retry LOOKUP_FAILED when the tab is gone', async () => {
    mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    await flush()
    // The plan includes a1, but no emitAddTab call places its local tab.
    handles[0]!.update.mockClear()
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: {
          updateId: handles[0]!._requestId(),
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED },
          ],
          rejectedTerminals: [],
        },
      },
    } as unknown as WatchEventsResponse)
    await vi.advanceTimersByTimeAsync(5000)
    await flush()
    expect(handles[0]!.update).not.toHaveBeenCalled()
  })

  it('keeps the remaining LOOKUP_FAILED budget across a manual reconnect', async () => {
    const { harness, hook } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    const reject = (handle: FakeHandle) => handle._emit({
      event: {
        case: 'updateAck',
        value: {
          updateId: handle._requestId(),
          rejectedAgents: [
            { entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED },
          ],
          rejectedTerminals: [],
        },
      },
    } as unknown as WatchEventsResponse)
    const first = handles[0]!
    for (let i = 0; i < 3; i++) {
      reject(first)
      await vi.advanceTimersByTimeAsync(20_000)
    }
    expect(first.update).toHaveBeenCalledTimes(3)

    first._end()
    expect(hook.isWaiting('w1')).toBe(true)
    hook.reconnectNow('w1')
    await flush()
    expect(watchEventsViaChannel).toHaveBeenCalledTimes(2)
    const reopened = handles[1]!
    // A rejection after the new open still counts against the same budget.
    for (let i = 0; i < 5; i++) {
      reject(reopened)
      await vi.advanceTimersByTimeAsync(20_000)
      expect(reopened.update).toHaveBeenCalledTimes(i + 1)
    }
    reject(reopened)
    await vi.advanceTimersByTimeAsync(20_000)
    expect(reopened.update).toHaveBeenCalledTimes(5)
  })

  it('calls onPromoted when an agent transitions into FULL', async () => {
    const promoted: Array<{ workerId: string, agentIds: string[] }> = []
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    const [mode, setMode] = createSignal(WatchMode.NOTIFY)
    createRoot((dispose) => {
      disposeRoot = dispose
      const plans = createMemo(() => new Map([
        [
          'w1',
          {
            agents: [
              {
                agentId: 'a1',
                mode: mode(),
              } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]))
      useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: () => {},
        onWorkerOnline: () => {},
        onPromoted: (workerId, agentIds) => promoted.push({ workerId, agentIds }),
      })
    })
    await flush()
    expect(promoted).toEqual([])
    setMode(WatchMode.FULL)
    await flush()
    // Promotion requires the exact acknowledgement. Transmission alone must not call onPromoted.
    expect(promoted).toEqual([])
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: { updateId: 2n, rejectedAgents: [], rejectedTerminals: [] },
      },
    } as unknown as WatchEventsResponse)
    await flush()
    expect(promoted).toEqual([
      {
        workerId: 'w1',
        agentIds: ['a1'],
      },
    ])
    setMode(WatchMode.FULL)
    await flush()
    expect(promoted).toHaveLength(1)
  })

  it('marks the worker offline on a clean stream end, then reconnects', async () => {
    const online: boolean[] = []
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
      {
        onWorkerOnline: (_w, o) => online.push(o),
      },
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    handles[0]!._end()
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(online).toContain(false)
    expect(vi.mocked(watchEventsViaChannel).mock.calls.length).toBeGreaterThanOrEqual(2)
    expect(online.at(-1)).toBe(true)
  })

  // onEnd supplies no error argument. Read fatalCloseInfo also so an existing relay refusal
  // prevents another reconnect timer.

  it('withdraws a scheduled retry from reactive readers on relay refusal', async () => {
    const { hook, dispose } = mount(() => identityPlans('root'))
    const waiting = createRoot((disposeWaiting) => {
      const read = createMemo(() => hook.isWaiting('w1'))
      return { read, dispose: disposeWaiting }
    })
    try {
      await flush()
      handles[0]!._end()
      expect(waiting.read()).toBe(true)
      const refusal = { code: 1008, reason: 'too_many_connections' }
      vi.mocked(channelManager.fatalCloseInfo).mockReturnValue(refusal)
      for (const listener of fatalCloseListeners)
        listener(refusal)

      expect(waiting.read()).toBe(false)
      hook.reconnectNow('w1')
      await vi.advanceTimersByTimeAsync(1000)
      expect(watchEventsViaChannel).toHaveBeenCalledOnce()
      dispose()
      expect(fatalCloseListeners.size).toBe(0)
    }
    finally {
      waiting.dispose()
    }
  })

  it('does not arm a reconnect when the relay has latched, even with no error to pass', async () => {
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    const opensBeforeLatch = vi.mocked(watchEventsViaChannel).mock.calls.length

    // The relay latches, then a worker-side end races the terminal close.
    vi.mocked(channelManager.fatalCloseInfo).mockReturnValue(
      { code: 1008, reason: 'too_many_connections' } as never,
    )
    handles[0]!._end()
    await vi.advanceTimersByTimeAsync(60_000)
    await flush()

    expect(vi.mocked(watchEventsViaChannel).mock.calls.length).toBe(opensBeforeLatch)
  })

  it('resets LOOKUP_FAILED retry budget after a settled updateAck', async () => {
    const [includeOther, setIncludeOther] = createSignal(false)
    const { harness } = mount(
      () => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
              ...(includeOther()
                ? [
                    { agentId: 'a2', mode: WatchMode.NOTIFY } as never,
                  ]
                : []),
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]),
    )
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    await flush()
    handles[0]!.update.mockClear()

    for (let i = 0; i < 3; i++) {
      handles[0]!._emit({
        event: {
          case: 'updateAck',
          value: {
            updateId: handles[0]!._requestId(),
            rejectedAgents: [
              { entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED },
            ],
            rejectedTerminals: [],
          },
        },
      } as unknown as WatchEventsResponse)
      await vi.advanceTimersByTimeAsync(20_000)
      await flush()
    }
    expect(handles[0]!.update.mock.calls.length).toBe(3)

    // A settled acknowledgement resets the rejection count.
    handles[0]!._emit({
      event: {
        case: 'updateAck',
        value: {
          updateId: handles[0]!._requestId(),
          rejectedAgents: [],
          rejectedTerminals: [],
        },
      },
    } as unknown as WatchEventsResponse)
    await flush()
    setIncludeOther(true)
    await flush()
    expect(handles[0]!.update).toHaveBeenCalledTimes(4)
    handles[0]!.update.mockClear()

    for (let i = 0; i < 12; i++) {
      handles[0]!._emit({
        event: {
          case: 'updateAck',
          value: {
            updateId: handles[0]!._requestId(),
            rejectedAgents: [
              { entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED },
            ],
            rejectedTerminals: [],
          },
        },
      } as unknown as WatchEventsResponse)
      await vi.advanceTimersByTimeAsync(20_000)
      await flush()
    }
    expect(handles[0]!.update.mock.calls.length).toBe(8)
  })

  it('keeps a sibling worker reconnect armed when another worker leaves the plan', async () => {
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    emitAddTab({
      type: TabType.AGENT,
      id: 'a2',
      tileId: harness.rootTileId,
      position: '2',
      workerId: 'w2',
    })
    const [plans, setPlans] = createSignal(new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
      [
        'w2',
        {
          agents: [
            { agentId: 'a2', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    createRoot((dispose) => {
      disposeRoot = dispose
      useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: () => {},
        onWorkerOnline: () => {},
        onPromoted: () => {},
      })
    })
    await flush()
    expect(handles).toHaveLength(2)
    const opensBefore = vi.mocked(watchEventsViaChannel).mock.calls.length

    // End w1's stream to schedule its reconnect. Then remove w2 from the plan.
    // Cancelling w2 must retain w1's pending reconnect timer.
    handles[0]!._end()
    setPlans(new Map([
      [
        'w1',
        {
          agents: [
            { agentId: 'a1', mode: WatchMode.FULL } as never,
          ],
          terminals: [],
          terminalResync: new Set<string>(),
        },
      ],
    ]))
    await flush()
    expect(handles[1]!.close).toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(vi.mocked(watchEventsViaChannel).mock.calls.length).toBeGreaterThan(opensBefore)
  })

  it('marks only the failing worker offline on a transport error', async () => {
    const online: Array<{ workerId: string, online: boolean }> = []
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    emitAddTab({
      type: TabType.AGENT,
      id: 'a1',
      tileId: harness.rootTileId,
      position: '1',
      workerId: 'w1',
    })
    emitAddTab({
      type: TabType.AGENT,
      id: 'a2',
      tileId: harness.rootTileId,
      position: '2',
      workerId: 'w2',
    })
    createRoot((dispose) => {
      disposeRoot = dispose
      const plans = createMemo(() => new Map([
        [
          'w1',
          {
            agents: [
              { agentId: 'a1', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
        [
          'w2',
          {
            agents: [
              { agentId: 'a2', mode: WatchMode.FULL } as never,
            ],
            terminals: [],
            terminalResync: new Set<string>(),
          },
        ],
      ]))
      useWatchEventsStreams({
        view: stores.view,
        plans,
        onEvent: () => {},
        onWorkerOnline: (workerId, o) => online.push({ workerId, online: o }),
        onPromoted: () => {},
      })
    })
    await flush()
    expect(handles).toHaveLength(2)
    handles[0]!._error(new ChannelError('transport', 'gone'))
    await flush()
    expect(online.filter(e => !e.online)).toEqual([
      { workerId: 'w1', online: false },
    ])
    expect(online.some(e => e.workerId === 'w2' && !e.online)).toBe(false)
  })
})
