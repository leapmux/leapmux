import type { LayoutRuntime } from './useLayoutRuntime'
import type {
  ExecuteLayoutCommandsRequest,
  ExecuteLayoutCommandsResponse,
} from '~/generated/proto/leapmux/v1/layout_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import { create, toBinary, toJsonString } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createComputed, createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SplitDirection, TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  AddCheckoutPinCommandSchema,
  CheckoutPinRecordSchema,
  CloseTabsCommandSchema,
  ExecuteLayoutCommandsRequestSchema,
  ExecuteLayoutCommandsResponseSchema,
  LayoutCommandCommittedSchema,
  LayoutCommandRejectedSchema,
  LayoutCommandRejectionReason,
  LayoutCommandResultSchema,
  LayoutCommandSchema,
  LayoutFloatingWindowRecordSchema,
  LayoutNodeRecordSchema,
  LayoutStateSnapshotSchema,
  LayoutTabRecordSchema,
  NodeKind,
  SetTabPinnedCommandSchema,
  SplitTileCommandSchema,
  UpdateFloatingWindowCommandSchema,
  UpdateSplitRatiosCommandSchema,
  WorkspaceLayoutSummarySchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { SectionItemSchema, SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import {
  UserSyncBootstrapSchema,
  UserSyncDeltaSchema,
} from '~/generated/proto/leapmux/v1/user_sync_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import {
  flushStorageWrites,
  KEY_LAYOUT_RELOAD,
  KEY_PENDING_PIN_COMMANDS,
  localStorageGet,
  localStorageSet,
  resetBrowserStorageForTests,
  sessionStorageClearForTests,
  sessionStorageGet,
  sessionStorageSet,
  setStorageAccountForTests,
  storageAccountFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { getLayoutBridge, layoutStateFromSnapshot, setLayoutBridge } from '~/lib/layout'
import { handOffLayoutCheckpoint, loadLayoutCheckpoint, saveLayoutCheckpoint } from '~/lib/layout/layoutCheckpoint'
import { resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { createArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import { createSectionStore } from '~/stores/section.store'
import { rehydrateTestStorageAccount, useTestStorage } from '~/test-support/persistentStorage'
import { rejectionLabel, useLayoutRuntime } from './useLayoutRuntime'

const warnToastSpy = vi.fn()

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => warnToastSpy(...args),
}))

const USER_ID = 'user-layout-runtime'
const ACCOUNT = storageAccountFor(TEST_HUB, USER_ID)

function makeSnapshot(opts?: {
  userId?: string
  rev?: bigint
  pins?: Array<{ pinId: string, workerId: string }>
  tabs?: Array<{ tabId: string, tabType?: TabType, tileId?: string }>
}) {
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
    tabs: (opts?.tabs ?? []).map(t => create(LayoutTabRecordSchema, {
      tab: create(TabIdentSchema, {
        tabType: t.tabType ?? TabType.AGENT,
        tabId: t.tabId,
      }),
      workspaceId: 'ws-1',
      tileId: t.tileId ?? 'root-1',
      workerId: 'w-1',
      position: 'n',
    })),
  })
}

async function flushMicrotasks(turns = 6): Promise<void> {
  for (let i = 0; i < turns; i++)
    await Promise.resolve()
}

describe('useLayoutRuntime', () => {
  beforeEach(() => {
    warnToastSpy.mockReset()
    setLayoutBridge(null)
    resetBrowserStorageForTests()
    setStorageAccountForTests(USER_ID)
  })

  afterEach(() => {
    setLayoutBridge(null)
  })

  it('refuses bootstrap for another tenant and adopts matching tenant bootstrap', async () => {
    await createRoot(async (dispose) => {
      const [account] = createSignal(ACCOUNT)
      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: 'other-user',
        subscriberClientId: 'sub-other',
        rev: 1n,
        layout: makeSnapshot({ userId: 'other-user' }),
      }))
      expect(runtime.layoutState()).toBeNull()

      runtime.setEffectiveClientId('sub-1')
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        subscriberClientId: 'sub-1',
        rev: 1n,
        layout: makeSnapshot(),
      }))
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

      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client: { executeLayoutCommands } as never,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot(),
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

      runtime.applySyncDelta(create(UserSyncDeltaSchema, {
        rev: 2n,
        ackedClientSeqs: {
          layout: BigInt(seq),
        },
        layout: makeSnapshot({ rev: 2n }),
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

      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client: { executeLayoutCommands } as never,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot(),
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
        client: { executeLayoutCommands } as never,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot(),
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
        { idempotencyKey: 'idem-pin-1', workspaceId: 'ws-1' },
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
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 2n,
        layout: makeSnapshot({ rev: 2n }),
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
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 3n,
        layout: makeSnapshot({
          rev: 3n,
          pins: [
            { pinId: 'pin-3', workerId: 'w-1' },
          ],
        }),
      }))
      await flushMicrotasks()
      expect(runtime.retryablePinEdits()).toEqual([])
      expect(executeLayoutCommands).toHaveBeenCalledTimes(callsBefore)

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

  it('registers setLayoutBridge synchronously on account setup and clears it on onAccountEnd', () => {
    let endListener: ((account: typeof ACCOUNT) => void) | undefined
    createRoot((dispose) => {
      const [account] = createSignal(ACCOUNT)
      expect(getLayoutBridge()).toBeNull()
      useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: (listener) => {
          endListener = listener
          return () => {
            endListener = undefined
          }
        },
        getWorkspaceId: () => 'ws-1',
      })
      expect(getLayoutBridge()).not.toBeNull()

      endListener?.(ACCOUNT)
      expect(getLayoutBridge()).toBeNull()
      dispose()
    })
  })

  it('surfaces TAB_SUBTREE_CHANGED rejection on commit and submitConfirmed CloseTabs', async () => {
    await createRoot(async (dispose) => {
      const [account] = createSignal(ACCOUNT)
      let resolveRpc: ((resp: ExecuteLayoutCommandsResponse) => void) | undefined
      const executeLayoutCommands = vi.fn((req: ExecuteLayoutCommandsRequest) =>
        new Promise<ExecuteLayoutCommandsResponse>((resolve) => {
          resolveRpc = resolve
          void req
        }),
      )

      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client: { executeLayoutCommands } as never,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot({
          tabs: [
            { tabId: 't-1', tabType: TabType.AGENT },
          ],
        }),
      }))

      const closeCmd = create(LayoutCommandSchema, {
        kind: {
          case: 'closeTabs',
          value: create(CloseTabsCommandSchema, {
            tabs: [
              create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 't-1' }),
            ],
          }),
        },
      })
      const bridge = getLayoutBridge()!

      // submitConfirmed applies no optimistic overlay while in flight and resolves rejected.
      const confirmedPromise = bridge.submitConfirmed(closeCmd, { reportRejection: true })
      expect(runtime.layoutState()?.tabs['t-1']).toBeDefined()
      const req1 = executeLayoutCommands.mock.calls[0]![0]!
      resolveRpc!(create(ExecuteLayoutCommandsResponseSchema, {
        rev: 1n,
        ackedClientSeq: req1.commands[0]!.clientSeq,
        results: [
          create(LayoutCommandResultSchema, {
            clientSeq: req1.commands[0]!.clientSeq,
            idempotencyKey: req1.commands[0]!.idempotencyKey,
            outcome: {
              case: 'rejected',
              value: create(LayoutCommandRejectedSchema, {
                reason: LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED,
                message: 'child tab added concurrently',
              }),
            },
          }),
        ],
      }))
      const confirmedOutcome = await confirmedPromise
      expect(confirmedOutcome.kind).toBe('rejected')
      if (confirmedOutcome.kind === 'rejected') {
        expect(confirmedOutcome.reason).toMatchObject({
          reason: LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED,
        })
      }
      expect(runtime.layoutState()?.tabs['t-1']).toBeDefined()
      expect(warnToastSpy).toHaveBeenCalledTimes(1)
      expect(warnToastSpy).toHaveBeenLastCalledWith('The tab hierarchy changed before this action could finish. Try again.')

      // commit removes speculatively, then reverts on TAB_SUBTREE_CHANGED rejection.
      const commitPromise = bridge.commit(closeCmd)
      expect(runtime.layoutState()?.tabs['t-1']).toBeUndefined()
      const req2 = executeLayoutCommands.mock.calls[1]![0]!
      resolveRpc!(create(ExecuteLayoutCommandsResponseSchema, {
        rev: 1n,
        ackedClientSeq: req2.commands[0]!.clientSeq,
        results: [
          create(LayoutCommandResultSchema, {
            clientSeq: req2.commands[0]!.clientSeq,
            idempotencyKey: req2.commands[0]!.idempotencyKey,
            outcome: {
              case: 'rejected',
              value: create(LayoutCommandRejectedSchema, {
                reason: LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED,
              }),
            },
          }),
        ],
      }))
      const commitOutcome = await commitPromise
      expect(commitOutcome.kind).toBe('rejected')
      expect(runtime.layoutState()?.tabs['t-1']).toBeDefined()
      dispose()
    })
  })

  it('prunes pending pins on UserSyncDelta confirmation, auto-retries to committed with original idempotencyKey, and deduplicates concurrent retries', async () => {
    await createRoot(async (dispose) => {
      const [account] = createSignal(ACCOUNT)
      const seenKeys: string[] = []
      const executeLayoutCommands = vi.fn(async (req: ExecuteLayoutCommandsRequest): Promise<ExecuteLayoutCommandsResponse> => {
        for (const env of req.commands)
          seenKeys.push(env.idempotencyKey)
        return create(ExecuteLayoutCommandsResponseSchema, {
          rev: 4n,
          ackedClientSeq: req.commands.at(-1)?.clientSeq ?? 0n,
          results: req.commands.map(env => create(LayoutCommandResultSchema, {
            clientSeq: env.clientSeq,
            idempotencyKey: env.idempotencyKey,
            outcome: {
              case: 'committed',
              value: create(LayoutCommandCommittedSchema, { rev: 4n }),
            },
          })),
        })
      })

      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        canWriteWorkspace: () => true,
        client: { executeLayoutCommands } as never,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot({ rev: 1n }),
      }))

      // (a) UserSyncDelta carrying the pin prunes pending pin without retrying.
      runtime.recordUnknownPinCommand({
        idempotencyKey: 'idem-delta-1',
        kind: 'add',
        workspaceId: 'ws-1',
        workerId: 'w-1',
        pinId: 'pin-delta-1',
      })
      expect(runtime.retryablePinEdits()).toHaveLength(1)
      runtime.applySyncDelta(create(UserSyncDeltaSchema, {
        rev: 2n,
        layout: makeSnapshot({
          rev: 2n,
          pins: [
            { pinId: 'pin-delta-1', workerId: 'w-1' },
          ],
        }),
      }))
      await flushMicrotasks()
      expect(runtime.retryablePinEdits()).toEqual([])
      expect(localStorageGet(KEY_PENDING_PIN_COMMANDS)).toBeUndefined()
      expect(executeLayoutCommands).not.toHaveBeenCalled()

      // (c) Reconnect bootstrap without the pin (e.g. peer deleted it) auto-retries
      // with the original idempotencyKey and prunes cleanly on committed.
      runtime.recordUnknownPinCommand({
        idempotencyKey: 'idem-commit-1',
        kind: 'add',
        workspaceId: 'ws-1',
        workerId: 'w-1',
        pinId: 'pin-commit-1',
      })
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 3n,
        layout: makeSnapshot({ rev: 3n }),
      }))
      await flushMicrotasks()
      expect(seenKeys).toEqual(['idem-commit-1'])
      expect(runtime.retryablePinEdits()).toEqual([])
      expect(localStorageGet(KEY_PENDING_PIN_COMMANDS)).toBeUndefined()
      expect(warnToastSpy).not.toHaveBeenCalled()

      // Concurrent manual retryPinEdit calls deduplicate into a single in-flight RPC.
      runtime.recordUnknownPinCommand({
        idempotencyKey: 'idem-dedup-1',
        kind: 'add',
        workspaceId: 'ws-1',
        workerId: 'w-1',
        pinId: 'pin-dedup-1',
      })
      let resolveManual!: (resp: ExecuteLayoutCommandsResponse) => void
      executeLayoutCommands.mockImplementationOnce(req => new Promise<ExecuteLayoutCommandsResponse>((resolve) => {
        for (const env of req.commands)
          seenKeys.push(env.idempotencyKey)
        resolveManual = resolve
      }))
      const callsBeforeDedup = executeLayoutCommands.mock.calls.length
      const firstRetry = runtime.retryPinEdit('idem-dedup-1')
      const secondRetry = runtime.retryPinEdit('idem-dedup-1')
      expect(firstRetry).toBe(secondRetry)
      expect(executeLayoutCommands).toHaveBeenCalledTimes(callsBeforeDedup + 1)

      const dedupReq = executeLayoutCommands.mock.calls.at(-1)![0]!
      resolveManual(create(ExecuteLayoutCommandsResponseSchema, {
        rev: 5n,
        ackedClientSeq: dedupReq.commands[0]!.clientSeq,
        results: [
          create(LayoutCommandResultSchema, {
            clientSeq: dedupReq.commands[0]!.clientSeq,
            idempotencyKey: dedupReq.commands[0]!.idempotencyKey,
            outcome: {
              case: 'committed',
              value: create(LayoutCommandCommittedSchema, { rev: 5n }),
            },
          }),
        ],
      }))
      const [res1, res2] = await Promise.all([firstRetry, secondRetry])
      expect(res1.kind).toBe('committed')
      expect(res2.kind).toBe('committed')
      expect(seenKeys).toEqual(['idem-commit-1', 'idem-dedup-1'])
      expect(runtime.retryablePinEdits()).toEqual([])
      expect(localStorageGet(KEY_PENDING_PIN_COMMANDS)).toBeUndefined()

      dispose()
    })
  })

  it('keeps HTTP receipts and retries pending pins once a stale layout bootstrap catches up', async () => {
    await createRoot(async (dispose) => {
      let resolveSplit!: (resp: ExecuteLayoutCommandsResponse) => void
      const executeLayoutCommands = vi.fn((req: ExecuteLayoutCommandsRequest) => new Promise<ExecuteLayoutCommandsResponse>((resolve) => {
        resolveSplit = resolve
        void req
      }))
      const client = { executeLayoutCommands } as never
      const unloadClient = { executeLayoutCommands } as never
      const [account] = createSignal<StorageAccount | null>(ACCOUNT)
      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client,
        unloadClient,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 10n,
        ackedClientSeqs: { layout: 50n },
        layout: makeSnapshot({ rev: 10n }),
      }))
      await flushMicrotasks()

      const bridge = getLayoutBridge()!
      const splitCmd = create(LayoutCommandSchema, {
        kind: {
          case: 'splitTile',
          value: create(SplitTileCommandSchema, {
            tileId: 'root-1',
            direction: SplitDirection.HORIZONTAL,
            childAId: 'child-a',
            childBId: 'child-b',
            ratios: [0.5, 0.5],
          }),
        },
      })
      const commitP = bridge.commit(splitCmd)
      const recordedSeq = bridge.latestSeqForTile('child-b')
      expect(recordedSeq).toBeGreaterThan(50)

      let barrierResolved = false
      const barrierP = bridge.flushThrough(recordedSeq).then(() => {
        barrierResolved = true
      })
      await flushMicrotasks()
      expect(barrierResolved).toBe(false)

      const sentReq = executeLayoutCommands.mock.calls[0]![0]!
      const sentSeq = sentReq.commands[0]!.clientSeq
      expect(Number(sentSeq)).toBe(recordedSeq)

      // Hub unary response carries ackedClientSeq (e.g. idempotency replay with no delta).
      resolveSplit(create(ExecuteLayoutCommandsResponseSchema, {
        rev: 11n,
        ackedClientSeq: sentSeq,
        results: [
          create(LayoutCommandResultSchema, {
            clientSeq: sentSeq,
            idempotencyKey: sentReq.commands[0]!.idempotencyKey,
            outcome: {
              case: 'committed',
              value: create(LayoutCommandCommittedSchema, { rev: 11n }),
            },
          }),
        ],
      }))
      await commitP
      await barrierP
      expect(barrierResolved).toBe(true)
      const committed = runtime.confirmedLayoutState()!
      expect(committed.nodes['child-b']).toBeDefined()
      runtime.recordUnknownPinCommand({
        idempotencyKey: 'pending-pin',
        kind: 'add',
        workspaceId: 'ws-1',
        workerId: 'w-1',
        pinId: 'pin-1',
      })
      executeLayoutCommands.mockImplementationOnce(async (req) => {
        const sent = req.commands[0]!
        return create(ExecuteLayoutCommandsResponseSchema, {
          rev: 12n,
          ackedClientSeq: sent.clientSeq,
          results: [create(LayoutCommandResultSchema, {
            clientSeq: sent.clientSeq,
            idempotencyKey: sent.idempotencyKey,
            outcome: { case: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 12n }) },
          })],
        })
      })
      const before = { id: 'A'.repeat(48), state: layoutStateFromSnapshot(makeSnapshot({ rev: 10n })) }
      runtime.layoutStream.accept(before)
      // A reconnect can confirm a base from before the HTTP receipt.
      // The outer revision may already include unrelated account updates.
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, { rev: 99n, userId: USER_ID }), before)
      expect(runtime.confirmedLayoutState()).toBe(committed)
      const intermediate = { id: 'B'.repeat(48), state: before.state }
      runtime.applySyncDelta(create(UserSyncDeltaSchema, { rev: 99n }), intermediate)
      runtime.layoutStream.accept(intermediate)
      expect(runtime.layoutStream.beginAttempt().baseline).toBe(intermediate)
      expect(runtime.confirmedLayoutState()).toBe(committed)
      expect(executeLayoutCommands).toHaveBeenCalledTimes(1)
      const caughtUp = { id: 'C'.repeat(48), state: { ...committed, rev: 11n } }
      runtime.applySyncDelta(create(UserSyncDeltaSchema, { rev: 99n, ackedClientSeqs: { layout: sentSeq } }), caughtUp)
      runtime.layoutStream.accept(caughtUp)
      expect(runtime.confirmedLayoutState()?.rev).toBe(11n)
      expect(runtime.confirmedLayoutState()?.nodes['child-b']).toBeDefined()
      await flushMicrotasks()
      expect(executeLayoutCommands).toHaveBeenCalledTimes(2)
      const retry = executeLayoutCommands.mock.calls[1]![0].commands[0]!
      expect(retry.idempotencyKey).toBe('pending-pin')
      expect(retry.clientSeq).toBeGreaterThan(sentSeq)
      expect(runtime.retryablePinEdits()).toEqual([])

      dispose()
    })
  })

  it('prunes rejected created tile IDs from tileCreationSeqs and flushes on window pagehide', async () => {
    await createRoot(async (dispose) => {
      const unloadCalls: ExecuteLayoutCommandsRequest[] = []
      const executeLayoutCommands = vi.fn(async (req: ExecuteLayoutCommandsRequest) => create(ExecuteLayoutCommandsResponseSchema, {
        rev: 2n,
        ackedClientSeq: 0n,
        results: req.commands.map(env => create(LayoutCommandResultSchema, {
          clientSeq: env.clientSeq,
          idempotencyKey: env.idempotencyKey,
          outcome: {
            case: 'rejected',
            value: create(LayoutCommandRejectedSchema, {
              reason: LayoutCommandRejectionReason.NOT_FOUND,
              message: 'missing target',
            }),
          },
        })),
      }))
      const client = { executeLayoutCommands } as never
      const unloadClient = {
        executeLayoutCommands: vi.fn(async (req: ExecuteLayoutCommandsRequest) => {
          unloadCalls.push(req)
          return create(ExecuteLayoutCommandsResponseSchema, { rev: 3n, ackedClientSeq: 0n, results: [] })
        }),
      } as never
      const [account] = createSignal<StorageAccount | null>(ACCOUNT)
      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client,
        unloadClient,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot({ rev: 1n }),
      }))
      await flushMicrotasks()

      const bridge = getLayoutBridge()!
      const badSplit = create(LayoutCommandSchema, {
        kind: {
          case: 'splitTile',
          value: create(SplitTileCommandSchema, {
            tileId: 'missing-node',
            direction: SplitDirection.HORIZONTAL,
            childAId: 'bad-a',
            childBId: 'bad-b',
            ratios: [0.5, 0.5],
          }),
        },
      })
      const outcome = await bridge.commit(badSplit)
      expect(outcome.kind).toBe('rejected')
      expect(bridge.latestSeqForTile('bad-b')).toBe(0)

      // Queued non-floating command flushes on window pagehide via unloadClient.
      bridge.enqueue(create(LayoutCommandSchema, {
        kind: {
          case: 'updateSplitRatios',
          value: create(UpdateSplitRatiosCommandSchema, {
            nodeId: 'root-1',
            ratios: [0.4, 0.6],
          }),
        },
      }))
      window.dispatchEvent(new Event('pagehide'))
      await flushMicrotasks()
      expect(unloadCalls.length).toBeGreaterThanOrEqual(1)

      dispose()
    })
  })

  describe('oversized layout changes on reload', () => {
    beforeEach(() => {
      sessionStorageClearForTests()
      vi.spyOn(performance, 'getEntriesByType').mockReturnValue([
        { type: 'reload' } as PerformanceNavigationTiming,
      ])
    })
    afterEach(() => {
      sessionStorageClearForTests()
      vi.restoreAllMocks()
    })

    function mount(userId: string, outcome: 'hold' | 'committed' | 'rejected' | 'unknown') {
      setStorageAccountForTests(userId)
      const sent: ExecuteLayoutCommandsRequest[] = []
      const keepalive = vi.fn()
      return createRoot((dispose) => {
        const runtime = useLayoutRuntime({
          storageAccount: () => storageAccountFor(TEST_HUB, userId),
          onAccountEnd: () => () => {},
          getWorkspaceId: () => 'ws-1',
          client: {
            async executeLayoutCommands(req: ExecuteLayoutCommandsRequest) {
              sent.push(req)
              if (outcome === 'hold')
                return new Promise<ExecuteLayoutCommandsResponse>(() => {})
              if (outcome === 'unknown')
                throw new ConnectError('disconnected', Code.Unavailable)
              return create(ExecuteLayoutCommandsResponseSchema, {
                results: req.commands.map(env => create(LayoutCommandResultSchema, {
                  clientSeq: env.clientSeq,
                  idempotencyKey: env.idempotencyKey,
                  outcome: outcome === 'committed'
                    ? {
                        case: 'committed',
                        value: create(LayoutCommandCommittedSchema, { rev: 5n }),
                      }
                    : {
                        case: 'rejected',
                        value: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.NOT_FOUND }),
                      },
                })),
              })
            },
          } as never,
          unloadClient: { executeLayoutCommands: keepalive } as never,
        })
        const bootstrap = (user = userId, rev = 1n) => {
          const layout = makeSnapshot({ userId: user, rev })
          layout.floatingWindows.push(create(LayoutFloatingWindowRecordSchema, {
            windowId: 'pane',
            workspaceId: 'ws-1',
            rootNodeId: 'pane-root',
            width: 640,
            height: 480,
            opacity: 0.8,
          }))
          runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
            userId: user,
            layout,
            ackedClientSeqs: { layout: 100n },
          }))
        }
        return {
          dispose,
          sent,
          keepalive,
          bootstrap,
          runtime,
        }
      })
    }

    function interruptBatch(count: number) {
      const first = mount(USER_ID, 'hold')
      first.bootstrap()
      const bridge = getLayoutBridge()!
      const tabs = Array.from({ length: count }, (_, index) => create(TabIdentSchema, {
        tabType: TabType.TERMINAL,
        tabId: String(index).padStart(48, 'a'),
      }))
      void bridge.submitConfirmed(create(LayoutCommandSchema, {
        kind: {
          case: 'closeTabs',
          value: create(CloseTabsCommandSchema, { tabs }),
        },
      }), { idempotencyKey: 'close-original' })
      bridge.enqueue(create(LayoutCommandSchema, {
        kind: {
          case: 'updateFloatingWindow',
          value: create(UpdateFloatingWindowCommandSchema, { windowId: 'pane', opacity: 0.65 }),
        },
      }), { idempotencyKey: 'opacity-original' })
      window.dispatchEvent(new Event('pagehide'))
      first.dispose()
      return first
    }

    it.each(['committed', 'rejected'] as const)('replays the batch in order and retires %s edits', async (outcome) => {
      const first = interruptBatch(1400)
      expect(first.keepalive).not.toHaveBeenCalled()
      const peer = mount('another-account', 'committed')
      peer.bootstrap()
      expect(peer.sent).toHaveLength(0)
      peer.dispose()

      resetTabInstanceIdForTest()
      const next = mount(USER_ID, outcome)
      next.bootstrap('different-user')
      expect(next.sent).toHaveLength(0)
      next.bootstrap()
      next.bootstrap()
      await flushMicrotasks()
      expect(next.sent).toHaveLength(1)
      const replay = next.sent[0]!.commands
      expect(replay.map(entry => entry.command?.kind.case)).toEqual(['closeTabs', 'updateFloatingWindow'])
      expect(replay.map(entry => entry.idempotencyKey)).toEqual(['close-original', 'opacity-original'])
      expect(next.sent[0]!.clientId).not.toBe(first.sent[0]!.clientId)
      expect(replay[0]!.clientSeq).toBeGreaterThan(100n)
      expect(replay[1]!.clientSeq).toBeGreaterThan(replay[0]!.clientSeq)
      expect(replay[0]!.command).toEqual(first.sent[0]!.commands[0]!.command)
      next.dispose()
      const last = mount(USER_ID, 'committed')
      last.bootstrap()
      expect(last.sent).toHaveLength(0)
      last.dispose()
    })

    it('preserves newer layout state when the Hub already committed the lost request', async () => {
      interruptBatch(1400)
      const next = mount(USER_ID, 'committed')
      next.bootstrap(USER_ID, 6n)
      expect(next.sent).toHaveLength(1)
      expect(next.runtime.layoutState()?.floatingWindows.pane?.opacity).toBe(0.8)
      await flushMicrotasks()
      expect(next.runtime.confirmedLayoutState()?.floatingWindows.pane?.opacity).toBe(0.8)
      next.dispose()
    })

    it('measures the transmitted JSON and keeps unconfirmed edits through another reload', async () => {
      const first = interruptBatch(800)
      const original = first.sent[0]!
      expect(toBinary(ExecuteLayoutCommandsRequestSchema, original).byteLength).toBeLessThan(60 * 1024)
      expect(new TextEncoder().encode(toJsonString(ExecuteLayoutCommandsRequestSchema, original)).length).toBeGreaterThan(60 * 1024)
      expect(first.keepalive).not.toHaveBeenCalled()
      const lost = mount(USER_ID, 'unknown')
      lost.bootstrap()
      await flushMicrotasks()
      expect(lost.sent.length).toBeGreaterThan(0)
      lost.dispose()
      const next = mount(USER_ID, 'committed')
      next.bootstrap()
      expect(next.sent[0]?.commands.map(item => item.idempotencyKey)).toEqual(['close-original', 'opacity-original'])
      next.dispose()
    })

    it('discards an unreadable batch without applying any part of it', () => {
      sessionStorageSet(KEY_LAYOUT_RELOAD, '{"commands":[{"idempotencyKey":"missing-command"}]}')
      const next = mount(USER_ID, 'committed')
      next.bootstrap()
      expect(next.sent).toHaveLength(0)
      expect(sessionStorageGet(KEY_LAYOUT_RELOAD)).toBeUndefined()
      next.dispose()
    })

    it('expires a batch ten minutes after saving even if it was read in the meantime', () => {
      const now = Date.now()
      const clock = vi.spyOn(Date, 'now').mockReturnValue(now)
      interruptBatch(1400)
      clock.mockReturnValue(now + 9 * 60_000)
      expect(sessionStorageGet(KEY_LAYOUT_RELOAD)).toBeDefined()
      clock.mockReturnValue(now + 10 * 60_000)
      const next = mount(USER_ID, 'committed')
      next.bootstrap()
      expect(next.sent).toHaveLength(0)
      expect(sessionStorageGet(KEY_LAYOUT_RELOAD)).toBeUndefined()
      next.dispose()
    })

    it('discards a copied batch when opening a new page instead of reloading', () => {
      interruptBatch(1400)
      vi.mocked(performance.getEntriesByType).mockReturnValue([
        { type: 'navigate' } as PerformanceNavigationTiming,
      ])
      const duplicate = mount(USER_ID, 'committed')
      duplicate.bootstrap()
      expect(duplicate.sent).toHaveLength(0)
      duplicate.dispose()
      vi.mocked(performance.getEntriesByType).mockReturnValue([
        { type: 'reload' } as PerformanceNavigationTiming,
      ])
      const next = mount(USER_ID, 'committed')
      next.bootstrap()
      expect(next.sent).toHaveLength(0)
      next.dispose()
    })
  })

  it('applies committed submitConfirmed CloseTabs to layoutState before UserSyncDelta arrives', async () => {
    await createRoot(async (dispose) => {
      const executeLayoutCommands = vi.fn(async (req: ExecuteLayoutCommandsRequest) => create(ExecuteLayoutCommandsResponseSchema, {
        rev: 2n,
        ackedClientSeq: req.commands[0]!.clientSeq,
        results: [
          create(LayoutCommandResultSchema, {
            clientSeq: req.commands[0]!.clientSeq,
            idempotencyKey: req.commands[0]!.idempotencyKey,
            outcome: {
              case: 'committed',
              value: create(LayoutCommandCommittedSchema, { rev: 2n }),
            },
          }),
        ],
      }))
      const client = { executeLayoutCommands } as never
      const unloadClient = { executeLayoutCommands } as never
      const [account] = createSignal<StorageAccount | null>(ACCOUNT)
      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client,
        unloadClient,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot({
          rev: 1n,
          tabs: [
            { tabId: 'term-1', tabType: TabType.TERMINAL, tileId: 'root-1' },
          ],
        }),
      }))
      await flushMicrotasks()
      expect(runtime.layoutState()?.tabs['term-1']).toBeDefined()

      const bridge = getLayoutBridge()!
      const closeCmd = create(LayoutCommandSchema, {
        kind: {
          case: 'closeTabs',
          value: create(CloseTabsCommandSchema, {
            tabs: [
              create(TabIdentSchema, { tabType: TabType.TERMINAL, tabId: 'term-1' }),
            ],
          }),
        },
      })
      const outcome = await bridge.submitConfirmed(closeCmd)
      expect(outcome.kind).toBe('committed')
      // The tab must already be absent from confirmed and speculative layout
      // state so follow-up cleanup (e.g. removing an emptied floating window)
      // does not race against the trailing WebSocket UserSyncDelta.
      expect(runtime.layoutState()?.tabs['term-1']).toBeUndefined()
      expect(runtime.confirmedLayoutState()?.tabs['term-1']).toBeUndefined()

      dispose()
    })
  })

  it('formats TAB_PINNED rejections and warns when setTabPinned cannot reach the Hub', async () => {
    expect(rejectionLabel(create(LayoutCommandRejectedSchema, {
      reason: LayoutCommandRejectionReason.TAB_PINNED,
    }))).toBe('Unpin pinned tabs before closing them.')

    await createRoot(async (dispose) => {
      const executeLayoutCommands = vi.fn(async () => {
        throw new ConnectError('offline', Code.Unavailable)
      })
      const [account] = createSignal<StorageAccount | null>(ACCOUNT)
      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client: { executeLayoutCommands } as never,
      })

      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot({
          rev: 1n,
          tabs: [
            { tabId: 't-1', tabType: TabType.AGENT, tileId: 'root-1' },
          ],
        }),
      }))
      await flushMicrotasks()

      const bridge = getLayoutBridge()!
      bridge.enqueue(create(LayoutCommandSchema, {
        kind: {
          case: 'setTabPinned',
          value: create(SetTabPinnedCommandSchema, {
            tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 't-1' }),
            pinned: true,
          }),
        },
      }))
      await bridge.flushNow()
      await flushMicrotasks()
      expect(warnToastSpy).toHaveBeenCalledWith('The layout change could not reach the Hub. Try again.')

      dispose()
    })
  })

  // The Hub pushes no layout for an archived workspace, so a delta drops it. The archive holds
  // it from then on. Nothing may see the moment between the two, because a list that loses its
  // tabs for one computation unmounts every terminal of the workspace.
  it('keeps the open workspace in the layout when somebody archives it, without a gap', () => {
    createRoot((dispose) => {
      const layoutWith = (ids: readonly string[], rev: bigint) => create(LayoutStateSnapshotSchema, {
        userId: USER_ID,
        rev,
        workspaces: ids.map(id => ({ workspaceId: id, rootNodeId: `root-${id}` })),
        nodes: ids.map(id => ({ nodeId: `root-${id}`, workspaceId: id, kind: NodeKind.LEAF })),
        tabs: ids.map(id => ({ tab: { tabType: TabType.AGENT, tabId: `tab-${id}` }, workspaceId: id, tileId: `root-${id}`, workerId: 'w-1', position: 'n' })),
      })
      const sectionStore = createSectionStore()
      sectionStore.setSections([
        create(SectionSchema, { id: 'live', sectionType: SectionType.WORKSPACES_IN_PROGRESS }),
        create(SectionSchema, { id: 'archive', sectionType: SectionType.WORKSPACES_ARCHIVED }),
      ])
      const place = (workspaceId: string, sectionId: string) => create(SectionItemSchema, { workspaceId, sectionId, position: 'n' })
      const [live, setLive] = createSignal<Workspace[]>([])
      const [runtime, setRuntime] = createSignal<LayoutRuntime>()
      const archive = createArchivedWorkspacesStore({
        userId: () => USER_ID,
        sectionStore,
        liveWorkspaces: live,
        liveLayout: () => runtime()?.liveLayoutState() ?? null,
        activeWorkspaceId: () => 'open',
      })
      const [account] = createSignal(ACCOUNT)
      const layout = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'open',
        archivedLayouts: archive.layouts,
      })
      setRuntime(layout)
      const rows = (ids: readonly string[]) => ids.map(id => create(WorkspaceSchema, { id }))
      batch(() => {
        layout.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId: USER_ID, rev: 1n, layout: layoutWith(['open', 'other'], 1n) }))
        setLive(rows(['open', 'other']))
        sectionStore.setItems([place('open', 'live'), place('other', 'live')])
        sectionStore.markLoaded()
      })
      const tabs = createMemo(() => [...layout.projection()?.workspaces.keys() ?? []].sort())
      const seen: string[][] = []
      createComputed(() => seen.push(tabs()))

      // An archive on another device, as one delta.
      batch(() => {
        layout.applySyncDelta(create(UserSyncDeltaSchema, { rev: 2n, layout: layoutWith(['other'], 2n) }))
        setLive(rows(['other']))
        sectionStore.setItems([place('open', 'archive'), place('other', 'live')])
      })
      // Another delta, while the archived workspace is open.
      layout.applySyncDelta(create(UserSyncDeltaSchema, { rev: 3n, layout: layoutWith(['other', 'third'], 3n) }))
      expect(Object.keys(layout.layoutState()!.tabs).sort()).toEqual(['tab-open', 'tab-other', 'tab-third'])
      expect(Object.keys(layout.liveLayoutState()!.workspaces).sort()).toEqual(['other', 'third'])
      expect(seen.every(ids => ids.includes('open'))).toBe(true)

      // An Unarchive: the live layout wins as soon as it holds the workspace again.
      batch(() => {
        layout.applySyncDelta(create(UserSyncDeltaSchema, { rev: 4n, layout: layoutWith(['open', 'other', 'third'], 4n) }))
        setLive(rows(['open', 'other', 'third']))
        sectionStore.setItems([place('open', 'live'), place('other', 'live'), place('third', 'live')])
      })
      expect(archive.layouts()).toEqual([])
      expect(layout.layoutState()).toBe(layout.liveLayoutState())

      // A deletion ends it.
      batch(() => {
        layout.applySyncDelta(create(UserSyncDeltaSchema, { rev: 5n, layout: layoutWith(['other'], 5n) }))
        setLive(rows(['other']))
        sectionStore.setItems([place('other', 'live')])
      })
      expect(Object.keys(layout.layoutState()!.workspaces)).toEqual(['other'])
      dispose()
    })
  })
})

describe('layout checkpoint authorization', () => {
  useTestStorage()

  it('keeps an unconfirmed workspace invisible and replaces it after revocation', async () => {
    await rehydrateTestStorageAccount(ACCOUNT)
    const initial = { id: 'T'.repeat(48), state: layoutStateFromSnapshot(makeSnapshot()) }
    saveLayoutCheckpoint(ACCOUNT, initial)
    await flushStorageWrites()
    handOffLayoutCheckpoint(await loadLayoutCheckpoint(ACCOUNT))
    createRoot((dispose) => {
      const runtime = useLayoutRuntime({ storageAccount: () => ACCOUNT, onAccountEnd: () => () => {}, getWorkspaceId: () => '' })
      expect(runtime.layoutStream.beginAttempt().baseline).toEqual(initial)
      expect(runtime.projection()).toBeNull()
      const replacement = {
        id: 'A'.repeat(48),
        state: layoutStateFromSnapshot(create(LayoutStateSnapshotSchema, { userId: USER_ID, rev: 2n })),
      }
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId: USER_ID }), replacement)
      runtime.layoutStream.accept(replacement)
      expect(runtime.layoutState()?.workspaces).toEqual({})
      expect(runtime.layoutStream.beginAttempt().baseline).toBe(replacement)
      dispose()
    })
  })
})
