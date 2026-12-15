import type {
  ExecuteLayoutCommandsRequest,
  ExecuteLayoutCommandsResponse,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import {
  AddCheckoutPinCommandSchema,
  CheckoutPinRecordSchema,
  ExecuteLayoutCommandsResponseSchema,
  LayoutCommandCommittedSchema,
  LayoutCommandRejectedSchema,
  LayoutCommandRejectionReason,
  LayoutCommandResultSchema,
  LayoutCommandSchema,
  LayoutNodeRecordSchema,
  LayoutStateSnapshotSchema,
  NodeKind,
  SplitTileCommandSchema,
  UpdateSplitRatiosCommandSchema,
  WorkspaceLayoutSummarySchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import {
  UserSyncBootstrapSchema,
  UserSyncDeltaSchema,
  WatchUserEventSchema,
} from '~/generated/proto/leapmux/v1/user_sync_pb'
import {
  KEY_PENDING_PIN_COMMANDS,
  localStorageGet,
  localStorageSet,
  resetBrowserStorageForTests,
  setStorageAccountForTests,
  storageAccountFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { frameBytes } from '~/lib/channelFraming'
import { getLayoutBridge, setLayoutBridge } from '~/lib/layout'
import { createActiveClientStore } from '~/lib/presence/activeClient'
import { rejectionLabel, useLayoutRuntime } from './useLayoutRuntime'

const warnToastSpy = vi.fn()
const stickyWarnToastSpy = vi.fn()

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => warnToastSpy(...args),
  showStickyWarnToast: (...args: unknown[]) => stickyWarnToastSpy(...args),
}))

class FakeWebSocket {
  static instances: FakeWebSocket[] = []
  binaryType = 'arraybuffer'
  private listeners = new Map<string, Set<(ev: unknown) => void>>()
  closed = false

  constructor(public url: string, public protocols?: string[]) {
    FakeWebSocket.instances.push(this)
  }

  addEventListener(type: string, fn: (ev: unknown) => void) {
    let set = this.listeners.get(type)
    if (!set) {
      set = new Set()
      this.listeners.set(type, set)
    }
    set.add(fn)
  }

  emitFrame(evt: ReturnType<typeof create<typeof WatchUserEventSchema>>) {
    const framed = frameBytes(toBinary(WatchUserEventSchema, evt))
    const buf = framed.buffer.slice(framed.byteOffset, framed.byteOffset + framed.byteLength)
    for (const fn of this.listeners.get('message') ?? [])
      fn({ data: buf })
  }

  close() {
    this.closed = true
  }
}

const USER_ID = 'user-layout-runtime'
const ACCOUNT = storageAccountFor(TEST_HUB, USER_ID)

function makeSnapshot(opts?: { userId?: string, rev?: bigint, pins?: Array<{ pinId: string, workerId: string }> }) {
  return create(LayoutStateSnapshotSchema, {
    userId: opts?.userId ?? USER_ID,
    rev: opts?.rev ?? 1n,
    workspaces: [
      create(WorkspaceLayoutSummarySchema, {
        workspaceId: 'ws-1',
        rootNodeId: 'root-1',
        pins: (opts?.pins ?? []).map(p => create(CheckoutPinRecordSchema, p)),
      }),
    ],
    nodes: [
      create(LayoutNodeRecordSchema, {
        nodeId: 'root-1',
        workspaceId: 'ws-1',
        kind: NodeKind.LEAF,
      }),
    ],
  })
}

async function flushMicrotasks(turns = 6): Promise<void> {
  for (let i = 0; i < turns; i++)
    await Promise.resolve()
}

describe('useLayoutRuntime', () => {
  const origWebSocket = globalThis.WebSocket

  beforeEach(() => {
    FakeWebSocket.instances = []
    warnToastSpy.mockReset()
    stickyWarnToastSpy.mockReset()
    resetBrowserStorageForTests()
    setStorageAccountForTests(USER_ID)
    globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket
  })

  afterEach(() => {
    setLayoutBridge(null)
    globalThis.WebSocket = origWebSocket
  })

  it('refuses bootstrap for another tenant and adopts matching tenant bootstrap', async () => {
    await createRoot(async (dispose) => {
      const [account] = createSignal(ACCOUNT)
      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        activeClient: createActiveClientStore(),
        buildWsUrl: () => 'ws://test/ws/userevents',
      })

      await flushMicrotasks()
      const ws = FakeWebSocket.instances.at(-1)!
      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: 'other-user',
            subscriberClientId: 'sub-other',
            rev: 1n,
            layout: makeSnapshot({ userId: 'other-user' }),
          }),
        },
      }))
      expect(runtime.layoutState()).toBeNull()
      expect(runtime.userEvents.bootstrapped()).toBe(false)

      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: USER_ID,
            subscriberClientId: 'sub-1',
            rev: 1n,
            layout: makeSnapshot(),
          }),
        },
      }))
      expect(runtime.userEvents.bootstrapped()).toBe(true)
      expect(runtime.effectiveClientId()).toBe('sub-1')
      expect(runtime.layoutState()?.workspaces['ws-1']?.rootNodeId).toBe('root-1')
      dispose()
    })
  })

  it('tracks latestSeqForTile and clears it once authoritative snapshot confirms the tile', async () => {
    await createRoot(async (dispose) => {
      const [account] = createSignal(ACCOUNT)
      const executeLayoutCommands = vi.fn(async (req: ExecuteLayoutCommandsRequest): Promise<ExecuteLayoutCommandsResponse> =>
        create(ExecuteLayoutCommandsResponseSchema, {
          rev: 2n,
          ackedClientSeq: req.commands.at(-1)?.clientSeq ?? 0n,
          results: req.commands.map(env => create(LayoutCommandResultSchema, {
            clientSeq: env.clientSeq,
            idempotencyKey: env.idempotencyKey,
            outcome: {
              case: 'committed',
              value: create(LayoutCommandCommittedSchema, { rev: 2n }),
            },
          })),
        }),
      )

      useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        activeClient: createActiveClientStore(),
        client: { executeLayoutCommands } as never,
        buildWsUrl: () => 'ws://test/ws/userevents',
      })

      await flushMicrotasks()
      const ws = FakeWebSocket.instances.at(-1)!
      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: USER_ID,
            rev: 1n,
            layout: makeSnapshot(),
          }),
        },
      }))

      const bridge = getLayoutBridge()!
      const seq = bridge.enqueue(create(LayoutCommandSchema, {
        kind: {
          case: 'splitTile',
          value: create(SplitTileCommandSchema, {
            tileId: 'root-1',
            direction: SplitDirection.VERTICAL,
            childAId: 'tile-a',
            childBId: 'tile-b',
          }),
        },
      }))
      expect(bridge.latestSeqForTile('tile-b')).toBe(seq)

      const waitBarrier = bridge.flushThrough(seq)
      bridge.flushNow()
      await flushMicrotasks()

      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'delta',
          value: create(UserSyncDeltaSchema, {
            rev: 2n,
            ackedClientSeqs: {
              layout: BigInt(seq),
            },
            layout: makeSnapshot({ rev: 2n }),
          }),
        },
      }))
      await waitBarrier
      expect(bridge.latestSeqForTile('tile-b')).toBe(0)
      dispose()
    })
  })

  it('drops fire-and-forget NOT_FOUND rejections silently without warning toast', async () => {
    await createRoot(async (dispose) => {
      const [account] = createSignal(ACCOUNT)
      const executeLayoutCommands = vi.fn(async (req: ExecuteLayoutCommandsRequest): Promise<ExecuteLayoutCommandsResponse> =>
        create(ExecuteLayoutCommandsResponseSchema, {
          rev: 1n,
          ackedClientSeq: req.commands.at(-1)?.clientSeq ?? 0n,
          results: req.commands.map(env => create(LayoutCommandResultSchema, {
            clientSeq: env.clientSeq,
            idempotencyKey: env.idempotencyKey,
            outcome: {
              case: 'rejected',
              value: create(LayoutCommandRejectedSchema, {
                reason: LayoutCommandRejectionReason.NOT_FOUND,
                message: 'split node not found',
              }),
            },
          })),
        }),
      )

      useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        activeClient: createActiveClientStore(),
        client: { executeLayoutCommands } as never,
        buildWsUrl: () => 'ws://test/ws/userevents',
      })

      await flushMicrotasks()
      const ws = FakeWebSocket.instances.at(-1)!
      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: USER_ID,
            rev: 1n,
            layout: makeSnapshot(),
          }),
        },
      }))

      const bridge = getLayoutBridge()!
      bridge.enqueue(create(LayoutCommandSchema, {
        kind: {
          case: 'updateSplitRatios',
          value: create(UpdateSplitRatiosCommandSchema, {
            nodeId: 'deleted-split',
            ratios: [0.3, 0.7],
          }),
        },
      }))
      bridge.flushNow()
      await flushMicrotasks()

      expect(warnToastSpy).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('persists unknown checkout pin commands, reconciles on bootstrap, auto-retries, and warns only on background rejection', async () => {
    await createRoot(async (dispose) => {
      const [account] = createSignal(ACCOUNT)
      let nextMode: 'throw' | 'reject' | 'commit' = 'throw'
      const seenKeys: string[] = []
      const executeLayoutCommands = vi.fn(async (req: ExecuteLayoutCommandsRequest): Promise<ExecuteLayoutCommandsResponse> => {
        for (const env of req.commands)
          seenKeys.push(env.idempotencyKey)
        if (nextMode === 'throw')
          throw new ConnectError('offline', Code.Unavailable)
        if (nextMode === 'reject') {
          return create(ExecuteLayoutCommandsResponseSchema, {
            rev: 1n,
            ackedClientSeq: req.commands.at(-1)?.clientSeq ?? 0n,
            results: req.commands.map(env => create(LayoutCommandResultSchema, {
              clientSeq: env.clientSeq,
              idempotencyKey: env.idempotencyKey,
              outcome: {
                case: 'rejected',
                value: create(LayoutCommandRejectedSchema, {
                  reason: LayoutCommandRejectionReason.VALUE_DOMAIN,
                  message: 'reservation expired',
                }),
              },
            })),
          })
        }
        return create(ExecuteLayoutCommandsResponseSchema, {
          rev: 2n,
          ackedClientSeq: req.commands.at(-1)?.clientSeq ?? 0n,
          results: req.commands.map(env => create(LayoutCommandResultSchema, {
            clientSeq: env.clientSeq,
            idempotencyKey: env.idempotencyKey,
            outcome: {
              case: 'committed',
              value: create(LayoutCommandCommittedSchema, { rev: 2n }),
            },
          })),
        })
      })

      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        canWriteWorkspace: () => true,
        activeClient: createActiveClientStore(),
        client: { executeLayoutCommands } as never,
        buildWsUrl: () => 'ws://test/ws/userevents',
      })

      await flushMicrotasks()
      const ws = FakeWebSocket.instances.at(-1)!
      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: USER_ID,
            rev: 1n,
            layout: makeSnapshot(),
          }),
        },
      }))

      const bridge = getLayoutBridge()!
      const outcome = await bridge.commit(create(LayoutCommandSchema, {
        kind: {
          case: 'addCheckoutPin',
          value: create(AddCheckoutPinCommandSchema, {
            workspaceId: 'ws-1',
            workerId: 'w-1',
            pinId: 'pin-1',
          }),
        },
      }), { idempotencyKey: 'idem-pin-1' })
      expect(outcome.kind).toBe('unknown')
      expect(runtime.retryablePinEdits()).toEqual([
        { batchId: 'idem-pin-1', idempotencyKey: 'idem-pin-1', workspaceId: 'ws-1' },
      ])
      expect(localStorageGet(KEY_PENDING_PIN_COMMANDS)).toEqual([
        {
          idempotencyKey: 'idem-pin-1',
          kind: 'add',
          workspaceId: 'ws-1',
          workerId: 'w-1',
          pinId: 'pin-1',
        },
      ])

      // Manual retry that rejects prunes immediately without double-toasting
      nextMode = 'reject'
      const manual = await runtime.retryPinEdit('idem-pin-1')
      expect(manual.kind).toBe('rejected')
      expect(runtime.retryablePinEdits()).toEqual([])
      expect(warnToastSpy).not.toHaveBeenCalled()
      expect(seenKeys).toEqual(['idem-pin-1', 'idem-pin-1'])

      // Background auto-retry on bootstrap rejection DOES warn and prune
      localStorageSet(KEY_PENDING_PIN_COMMANDS, [
        {
          idempotencyKey: 'idem-pin-2',
          kind: 'add',
          workspaceId: 'ws-1',
          workerId: 'w-1',
          pinId: 'pin-2',
        },
      ])
      runtime.recordUnknownPinCommand({
        idempotencyKey: 'idem-pin-2',
        kind: 'add',
        workspaceId: 'ws-1',
        workerId: 'w-1',
        pinId: 'pin-2',
      })
      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: USER_ID,
            rev: 2n,
            layout: makeSnapshot({ rev: 2n }),
          }),
        },
      }))
      await flushMicrotasks()
      expect(runtime.retryablePinEdits()).toEqual([])
      expect(warnToastSpy).toHaveBeenCalledTimes(1)

      // Bootstrap carrying pin already prunes without retrying
      runtime.recordUnknownPinCommand({
        idempotencyKey: 'idem-pin-3',
        kind: 'add',
        workspaceId: 'ws-1',
        workerId: 'w-1',
        pinId: 'pin-3',
      })
      const callsBefore = executeLayoutCommands.mock.calls.length
      ws.emitFrame(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: USER_ID,
            rev: 3n,
            layout: makeSnapshot({
              rev: 3n,
              pins: [
                { pinId: 'pin-3', workerId: 'w-1' },
              ],
            }),
          }),
        },
      }))
      await flushMicrotasks()
      expect(runtime.retryablePinEdits()).toEqual([])
      expect(executeLayoutCommands.mock.calls.length).toBe(callsBefore)

      dispose()
    })
  })

  it('formats LayoutCommandRejected, ConnectError, Error, and unknown reasons in rejectionLabel', () => {
    expect(rejectionLabel(create(LayoutCommandRejectedSchema, {
      reason: LayoutCommandRejectionReason.WORKSPACE_ARCHIVED,
      message: 'ignored raw message',
    }))).toBe('This workspace is archived and cannot be modified.')
    expect(rejectionLabel(create(LayoutCommandRejectedSchema, {
      reason: LayoutCommandRejectionReason.FLOATING_MOVE_WITH_DESCENDANTS,
    }))).toBe('Close or move tabs out of the floating window before moving it to another workspace.')
    expect(rejectionLabel(create(LayoutCommandRejectedSchema, {
      reason: LayoutCommandRejectionReason.UNSPECIFIED,
      message: 'Custom hub reason.',
    }))).toBe('Custom hub reason.')
    expect(rejectionLabel(new ConnectError('The test refused this viewer close.', Code.PermissionDenied)))
      .toBe('The test refused this viewer close.')
    expect(rejectionLabel(new Error('Plain error message.'))).toBe('Plain error message.')
    expect(rejectionLabel(null)).toBe('The Hub rejected this layout change.')
  })
})
