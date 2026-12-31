import type { LayoutRuntime } from './useLayoutRuntime'
import type {
  ExecuteLayoutCommandsRequest,
  ExecuteLayoutCommandsResponse,
} from '~/generated/proto/leapmux/v1/layout_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { LayoutBridge } from '~/lib/layout'
import { create, toBinary, toJsonString } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createComputed, createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { layoutClient } from '~/api/clients'
import { SplitDirection, TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  AddCheckoutPinCommandSchema,
  CheckoutPinRecordSchema,
  CloseFloatingWindowCommandSchema,
  CloseTabsCommandSchema,
  CloseTileCommandSchema,
  ExecuteLayoutCommandsRequestSchema,
  ExecuteLayoutCommandsResponseSchema,
  GetLayoutSnapshotResponseSchema,
  LayoutCommandCommittedSchema,
  LayoutCommandRejectedSchema,
  LayoutCommandRejectionReason,
  LayoutCommandResultSchema,
  LayoutCommandSchema,
  LayoutEffectsSchema,
  LayoutFloatingWindowRecordSchema,
  LayoutNodeRecordSchema,
  LayoutStateSnapshotSchema,
  LayoutTabRecordSchema,
  MoveLocationCommandSchema,
  NodeKind,
  ReplaceGridWithLeafCommandSchema,
  SetLocationOrderCommandSchema,
  SetTabPinnedCommandSchema,
  SidebarLocationRankSchema,
  SplitTileCommandSchema,
  TabCloseGuardSchema,
  UpdateFloatingWindowCommandSchema,
  UpdateSplitRatiosCommandSchema,
  WorkspaceLayoutSummarySchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { SectionItemSchema, SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import {
  LayoutRecordsSchema,
  LayoutSyncSchema,
  UserSyncBootstrapSchema,
  UserSyncDeltaSchema,
} from '~/generated/proto/leapmux/v1/user_sync_pb'
import { LayoutTabChangeKind, WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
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
import { getLayoutBridge, layoutStateFromSnapshot, projectLayoutCommand, setLayoutBridge } from '~/lib/layout'
import { handOffLayoutCheckpoint, loadLayoutCheckpoint, saveLayoutCheckpoint } from '~/lib/layout/layoutCheckpoint'
import { applyLayoutRecords } from '~/lib/layout/layoutSync'
import { resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { createArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import { createSectionStore } from '~/stores/section.store'
import { emitSetTabAttentionMode, submitLocationOrder, submitTabOrder } from '~/stores/tabOps'
import { buildCloseTileCommand, buildReplaceGridWithLeafCommand } from '~/stores/tileOps'
import { deferred } from '~/test-support/async'
import { snapshotFromLayoutState } from '~/test-support/layoutState'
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

  function controlledLayout(locationIds: Uint8Array[] = []) {
    const requests: { request: ExecuteLayoutCommandsRequest, reply: ReturnType<typeof deferred<ExecuteLayoutCommandsResponse>> }[] = []
    const executeLayoutCommands = (request: ExecuteLayoutCommandsRequest) => {
      const reply = deferred<ExecuteLayoutCommandsResponse>()
      requests.push({ request, reply })
      return reply.promise
    }
    const reconnect = vi.fn(async () => {})
    const [account, setAccount] = createSignal<StorageAccount | null>(ACCOUNT)
    const client = { executeLayoutCommands } as never
    const runtime = useLayoutRuntime({
      storageAccount: account,
      onAccountEnd: () => () => {},
      getWorkspaceId: () => 'ws-1',
      client,
      unloadClient: client,
      reconnect,
    })
    const snapshot = makeSnapshot({ rev: 10n, tabs: [...'abcd'].map(tabId => ({ tabId })) })
    snapshot.tabs.forEach((tab, index) => {
      tab.position = 'dhlt'[index]!
    })
    if (locationIds.length) {
      snapshot.workspaces[0]!.locationsArranged = true
      snapshot.workspaces[0]!.locationRanks = locationIds.map(locationId => create(SidebarLocationRankSchema, { workerId: 'w-1', locationId }))
    }
    let server = layoutStateFromSnapshot(snapshot)
    function push(rev: bigint, layout = 0n, latest = server) {
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId: USER_ID, ackedClientSeqs: { layout } }), { id: 'B'.repeat(48), state: { ...latest, rev } })
    }
    push(10n)
    const bridge = getLayoutBridge()!
    function answer(index: number, rev: bigint, previousLayoutRev: bigint, refused = -1) {
      const { request } = requests[index]!
      const results = request.commands.map(({ command, clientSeq, idempotencyKey }, i) => {
        if (i === refused)
          return create(LayoutCommandResultSchema, { clientSeq, idempotencyKey, outcome: { case: 'rejected', value: { reason: LayoutCommandRejectionReason.NOT_FOUND } } })
        const before = server
        const result = projectLayoutCommand(server, command!)
        expect(result.accepted).toBe(true)
        server = result.state
        const unchanged = (command!.kind.case === 'reorderTabs' || command!.kind.case === 'moveLocation' || command!.kind.case === 'setLocationOrder')
          ? !result.effects?.locationOrder && !result.effects?.rankChanges.length
          : (command!.kind.case === 'setTabParent' || command!.kind.case === 'setTabPinned')
              ? before.tabs === result.state.tabs
              : false
        return create(LayoutCommandResultSchema, { clientSeq, idempotencyKey, outcome: { case: 'committed', value: { rev, previousLayoutRev, effects: result.effects!, unchanged } } })
      })
      return create(ExecuteLayoutCommandsResponseSchema, { results, rev, ackedClientSeq: results.at(-1)!.clientSeq })
    }
    function setServer(next: ReturnType<typeof makeSnapshot>) {
      server = layoutStateFromSnapshot(next)
    }
    function committed(index: number, rev: bigint, previousLayoutRev: bigint, effects: ReturnType<typeof create<typeof LayoutEffectsSchema>> = create(LayoutEffectsSchema)) {
      const { clientSeq, idempotencyKey } = requests[index]!.request.commands[0]!
      return create(ExecuteLayoutCommandsResponseSchema, {
        rev,
        ackedClientSeq: clientSeq,
        results: [{ clientSeq, idempotencyKey, outcome: { case: 'committed', value: { rev, previousLayoutRev, effects } } }],
      })
    }
    function refuse(index: number, reason: LayoutCommandRejectionReason) {
      const { clientSeq, idempotencyKey } = requests[index]!.request.commands[0]!
      requests[index]!.reply.resolve(create(ExecuteLayoutCommandsResponseSchema, {
        ackedClientSeq: clientSeq,
        results: [{ clientSeq, idempotencyKey, outcome: { case: 'rejected', value: { reason } } }],
      }))
    }
    const order = (confirmed = false) => Object.values((confirmed ? bridge.confirmedState() : bridge.speculativeState())!.tabs)
      .sort((a, b) => a.position.localeCompare(b.position))
      .map(tab => tab.tabId)
      .join('')
    return { bridge, requests, reconnect, runtime, answer, committed, refuse, push, order, setAccount, setServer }
  }

  it('keeps the original inventory on retry even after a covering push', async () => {
    await createRoot(async (dispose) => {
      const location = (n: number) => new Uint8Array(32).fill(n)
      const { requests, answer, push } = controlledLayout([location(1), location(9), location(2)])
      const move = submitLocationOrder(create(MoveLocationCommandSchema, {
        workspaceId: 'ws-1',
        locationId: location(2),
        anchorLocationId: location(1),
        movableLocationIds: [location(1), location(2)],
        inventory: {
          workspaceId: 'ws-1',
          expectedArranged: true,
          expectedLocations: [1, 9, 2].map(n => ({ workerId: 'w-1', locationId: location(n) })),
          expectedRoots: [...'abcd'].map(tabId => ({ tab: { tabId, tabType: TabType.AGENT }, workerId: 'w-1' })),
          removedLocationIds: [location(9)],
        },
      }))
      const receipt = answer(0, 11n, 10n)
      push(11n, receipt.ackedClientSeq)
      requests[0]!.reply.reject(new ConnectError('lost', Code.Unavailable))
      await flushMicrotasks()
      expect(requests).toHaveLength(2)
      expect(requests[1]!.request).toEqual(requests[0]!.request)
      requests[1]!.reply.resolve(receipt)
      expect((await move).kind).toBe('committed')
      dispose()
    })
  })

  it('refuses a competing first arrangement even if it lists the same locations', () => {
    createRoot((dispose) => {
      const ids = [1, 2].map(n => new Uint8Array(32).fill(n))
      const { bridge } = controlledLayout(ids)
      const state = bridge.confirmedState()!
      const command = create(LayoutCommandSchema, { kind: { case: 'moveLocation', value: {
        workspaceId: 'ws-1',
        locationId: ids[1]!,
        anchorLocationId: ids[0]!,
        movableLocationIds: ids,
        inventory: {
          workspaceId: 'ws-1',
          expectedRoots: [...'abcd'].map(tabId => ({ tab: { tabId, tabType: TabType.AGENT }, workerId: 'w-1' })),
          addedLocations: ids.map(locationId => ({ workerId: 'w-1', locationId })),
        },
      } } })
      expect(projectLayoutCommand(state, command)).toEqual({ accepted: false, state })
      dispose()
    })
  })

  it.each([true, false])('sends one matching location move after held maintenance (commit: %s)', async (maintenanceAccepted) => {
    await createRoot(async (dispose) => {
      try {
        const location = (n: number) => new Uint8Array(32).fill(n)
        const ranks = [1, 9, 2].map(n => ({ workerId: 'w-1', locationId: location(n) }))
        const { bridge, requests, answer } = controlledLayout(ranks.map(r => r.locationId))
        const workspaceId = 'ws-1'
        const inventory = create(SetLocationOrderCommandSchema, {
          workspaceId,
          expectedArranged: true,
          expectedLocations: ranks,
          expectedRoots: ['a', 'b', 'c', 'd'].map(tabId => ({ tab: { tabId, tabType: TabType.AGENT }, workerId: 'w-1' })),
          removedLocationIds: [location(9)],
        })
        const maintenance = bridge.submitConfirmed(create(LayoutCommandSchema, {
          kind: { case: 'setLocationOrder', value: inventory },
        }))
        const move = submitLocationOrder(create(MoveLocationCommandSchema, {
          workspaceId,
          locationId: location(2),
          anchorLocationId: location(1),
          movableLocationIds: [location(1), location(2)],
          inventory,
        }))
        const order = (confirmed: boolean) => (confirmed ? bridge.confirmedState() : bridge.speculativeState())!
          .workspaces[workspaceId]!
          .locationRanks
          .map(rank => rank.locationId[0])
        expect(requests).toHaveLength(1)
        expect(order(false)).toEqual([2, 1])
        requests[0]!.reply.resolve(answer(0, 11n, 10n, maintenanceAccepted ? -1 : 0))
        expect((await maintenance).kind).toBe(maintenanceAccepted ? 'committed' : 'rejected')
        expect(order(false)).toEqual([2, 1])
        expect(requests).toHaveLength(2)
        const command = requests[1]!.request.commands[0]!.command!.kind
        expect(command.case).toBe('moveLocation')
        expect(command.case === 'moveLocation' && command.value.inventory).toEqual(maintenanceAccepted ? undefined : inventory)
        requests[1]!.reply.resolve(answer(1, 12n, maintenanceAccepted ? 11n : 10n))
        expect((await move).kind).toBe('committed')
        expect(order(true)).toEqual([2, 1])
      }
      finally {
        dispose()
      }
    })
  })

  it.each(['pin', 'parent', 'order'])('keeps layout coverage unchanged for a satisfied %s after an unrelated settings write', async (kind) => {
    await createRoot(async (dispose) => {
      const { bridge, push, answer, requests, reconnect } = controlledLayout()
      const tab = { tabId: 'a', tabType: TabType.AGENT }
      const command = create(LayoutCommandSchema, {
        kind: kind === 'parent'
          ? { case: 'setTabParent', value: { tab, expectedParent: { workspaceId: 'ws-1' } } }
          : { case: 'setTabPinned', value: { tab, pinned: false } },
      })
      const done = kind === 'order' ? submitTabOrder('ws-1', 'a', 'b', false) : bridge.commit(command)
      requests[0]!.reply.resolve(answer(0, 12n, 10n))
      expect((await done).kind).toBe('committed')
      push(11n)
      expect(bridge.confirmedState()?.rev).toBe(11n)
      expect(reconnect).not.toHaveBeenCalled()
      dispose()
    })
  })

  it.each([0, 1])('replays the remaining relative intent after refusal at index %i', async (refused) => {
    await createRoot(async (dispose) => {
      const { requests, runtime, answer, order, reconnect, push } = controlledLayout()
      const first = submitTabOrder('ws-1', 'a', 'b', false)
      const second = submitTabOrder('ws-1', 'd', 'a', false)
      const third = submitTabOrder('ws-1', 'c', 'b', false)
      expect(order()).toBe('dacb')
      runtime.applySyncDelta(create(UserSyncDeltaSchema, { rev: 11n }))
      requests[0]!.reply.resolve(answer(0, 11n, 10n))
      await first
      expect(requests[1]!.request.commands).toHaveLength(2)
      const result = answer(1, 12n, 10n, refused)
      requests[1]!.reply.resolve(result)
      const outcomes = await Promise.all([second, third])
      expect(outcomes[refused]?.kind).toBe('rejected')
      expect(outcomes[1 - refused]?.kind).toBe('committed')
      expect(order(true)).toBe(refused === 0 ? 'acbd' : 'dabc')
      expect(reconnect).not.toHaveBeenCalled()
      push(12n, result.ackedClientSeq)
      expect(order()).toBe(order(true))
      dispose()
    })
  })

  it.each(['gap', 'historical', 'missing effects', 'extra result', 'settings'])('checks HTTP coverage for %s', async (scenario) => {
    await createRoot(async (dispose) => {
      const { requests, bridge, answer, order, reconnect, push, runtime } = controlledLayout()
      const cmd = create(LayoutCommandSchema, { kind: { case: 'reorderTabs', value: {
        workspaceId: 'ws-1',
        source: { tab: { tabType: TabType.AGENT, tabId: 'd' } },
        anchor: { tab: { tabType: TabType.AGENT, tabId: 'a' } },
      } } })
      const pending = bridge.commit(cmd, scenario === 'historical' ? { idempotencyKey: 'restored' } : {})
      runtime.applySyncDelta(create(UserSyncDeltaSchema, { rev: 12n }))
      const response = answer(0, 12n, scenario === 'gap' ? 11n : 10n)
      const result = response.results[0]!
      if (scenario === 'missing effects' && result.outcome.case === 'committed')
        delete result.outcome.value.effects
      if (scenario === 'extra result')
        response.results.push(create(LayoutCommandResultSchema, { clientSeq: result.clientSeq + 1n, idempotencyKey: 'other' }))
      requests[0]!.reply.resolve(response)
      await pending
      expect(order(true)).toBe(scenario === 'settings' ? 'dabc' : 'abcd')
      expect(reconnect).toHaveBeenCalledTimes(scenario === 'settings' ? 0 : 1)
      push(12n, response.ackedClientSeq)
      expect(order()).toBe('dabc')
      expect(bridge.steps()).toHaveLength(0)
      dispose()
    })
  })

  it('cannot cover an omitted historical companion or a later fresh write past it', async () => {
    await createRoot(async (dispose) => {
      const { requests, bridge, committed, order, reconnect, setServer, push } = controlledLayout()
      const historical = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'reorderTabs', value: {
        workspaceId: 'ws-1',
        source: { tab: { tabId: 'd', tabType: TabType.AGENT } },
        anchor: { tab: { tabId: 'a', tabType: TabType.AGENT } },
      } } }), { idempotencyKey: 'original-x' })
      const fresh = submitTabOrder('ws-1', 'a', 'b', true)
      expect(requests[0]!.request.commands.map(entry => entry.idempotencyKey)).toEqual(['original-x'])
      const rank = (tabId: string, position: string) => create(LayoutEffectsSchema, {
        rankChanges: [{ tab: { tabId, tabType: TabType.AGENT }, position }],
      })
      requests[0]!.reply.resolve(committed(0, 11n, 10n, rank('d', 'b')))
      expect((await historical).kind).toBe('committed')
      expect(requests[1]!.request.commands).toHaveLength(1)
      expect(requests[1]!.request.commands[0]!.idempotencyKey).not.toBe('original-x')
      expect(order(true)).toBe('abcd')
      requests[1]!.reply.resolve(committed(1, 12n, 11n, rank('a', 'j')))
      expect((await fresh).kind).toBe('committed')
      expect(order(true)).toBe('abcd')
      expect(reconnect).toHaveBeenCalledOnce()
      const covering = makeSnapshot({ rev: 12n, tabs: [...'abcd'].map(tabId => ({ tabId })) })
      covering.tabs.forEach((tab, index) => {
        tab.position = 'jhfb'[index]!
      })
      setServer(covering)
      push(12n, requests[1]!.request.commands[0]!.clientSeq)
      expect(order(true)).toBe('dcba')
      expect(order()).toBe('dcba')
      expect(requests).toHaveLength(2)
      dispose()
    })
  })

  it.each(['receipt first', 'patch first'])('settles the complete original two-key retry with %s', async (delivery) => {
    await createRoot(async (dispose) => {
      const { requests, bridge, committed, order, reconnect, setServer, push } = controlledLayout()
      const blocker = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'setTabAttentionMode', value: {
        tab: { tabId: 'a', tabType: TabType.AGENT },
        attentionMode: TabAttentionMode.NORMAL,
      } } }))
      const first = submitTabOrder('ws-1', 'd', 'a', false)
      const second = submitTabOrder('ws-1', 'c', 'b', false)
      requests[0]!.reply.resolve(committed(0, 10n, 10n))
      await blocker
      expect(requests[1]!.request.commands).toHaveLength(2)
      requests[1]!.reply.reject(new ConnectError('reply lost', Code.Unavailable))
      await flushMicrotasks()
      expect(requests[2]!.request).toEqual(requests[1]!.request)
      const response = create(ExecuteLayoutCommandsResponseSchema, {
        ackedClientSeq: requests[2]!.request.commands[1]!.clientSeq,
        results: requests[2]!.request.commands.map(({ clientSeq, idempotencyKey }, index) => create(LayoutCommandResultSchema, {
          clientSeq,
          idempotencyKey,
          outcome: { case: 'committed', value: {
            rev: 11n,
            previousLayoutRev: 10n,
            effects: { rankChanges: [{ tab: { tabType: TabType.AGENT, tabId: index ? 'c' : 'd' }, position: index ? 'f' : 'b' }] },
          } },
        })),
      })
      const covering = makeSnapshot({ rev: 11n, tabs: [...'abcd'].map(tabId => ({ tabId })) })
      covering.tabs.forEach((tab, index) => {
        tab.position = 'dhfb'[index]!
      })
      setServer(covering)
      if (delivery === 'patch first')
        push(11n, response.ackedClientSeq)
      requests[2]!.reply.resolve(response)
      expect((await Promise.all([first, second])).map(result => result.kind)).toEqual(['committed', 'committed'])
      expect(order(true)).toBe('dacb')
      if (delivery === 'receipt first')
        push(11n, response.ackedClientSeq)
      expect(order(true)).toBe('dacb')
      expect(bridge.steps()).toHaveLength(0)
      expect(reconnect).not.toHaveBeenCalled()
      expect(requests).toHaveLength(3)
      dispose()
    })
  })

  it.each([
    { predecessor: 100n, receiptFirst: true },
    { predecessor: 100n, receiptFirst: false },
    { predecessor: 101n, receiptFirst: true },
    { predecessor: 101n, receiptFirst: false },
  ])('checks HTTP predecessor $predecessor with receipt first $receiptFirst through decoded patches', async ({ predecessor, receiptFirst }) => {
    await createRoot(async (dispose) => {
      const { requests, runtime, bridge, committed, reconnect } = controlledLayout()
      const header = { userId: USER_ID, rev: 100n, snapshotId: 'A'.repeat(48) }
      const records = create(LayoutRecordsSchema, {
        workspaces: [{ workspaceId: 'ws-1', rootNodeId: 'root-1' }],
        nodes: ['root-1', 'remote'].map(nodeId => ({ nodeId, workspaceId: 'ws-1', kind: NodeKind.LEAF })),
        floatingWindows: [{ windowId: 'remote-window', workspaceId: 'ws-1', rootNodeId: 'remote', width: 400, height: 300, opacity: 1 }],
        groups: [{
          workspaceId: 'ws-1',
          tileId: 'root-1',
          workerId: 'w-1',
          sharedPrefixLengths: [0, 0, 0, 0],
          tabs: [...'abcd'].map((tabId, index) => ({ tab: { tabId, tabType: TabType.AGENT }, position: 'dhlt'[index]! })),
        }],
      })
      const original = applyLayoutRecords(create(LayoutSyncSchema, header), records, USER_ID)
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId: USER_ID }), original)
      runtime.layoutStream.accept(original)
      const done = submitTabOrder('ws-1', 'd', 'a', false)
      const gap = predecessor === 101n
      const update = (tabId: string, position: string, tileId = 'root-1') => create(LayoutRecordsSchema, {
        groups: [{
          workspaceId: 'ws-1',
          tileId,
          workerId: 'w-1',
          sharedPrefixLengths: [0],
          tabs: [{ tab: { tabId, tabType: TabType.AGENT }, position }],
        }],
      })
      const next = (prior: typeof original, rev: bigint, id: string, records: ReturnType<typeof create<typeof LayoutRecordsSchema>>, ack = 0n) => {
        const patch = applyLayoutRecords(create(LayoutSyncSchema, { ...header, baseId: prior.id, snapshotId: id.repeat(48), rev }), records, USER_ID, prior)
        runtime.applySyncDelta(create(UserSyncDeltaSchema, { rev: 102n, ackedClientSeqs: { layout: ack } }), patch)
        runtime.layoutStream.accept(patch)
        return patch
      }
      const response = committed(0, 102n, predecessor, create(LayoutEffectsSchema, {
        rankChanges: [{ tab: { tabType: TabType.AGENT, tabId: 'd' }, position: 'b' }],
      }))
      if (receiptFirst) {
        requests[0]!.reply.resolve(response)
        await done
        expect(bridge.confirmedState()!.tabs.d!.position).toBe(gap ? 't' : 'b')
      }
      const intermediate = next(original, 101n, 'B', gap ? update('b', 'h', 'remote') : create(LayoutRecordsSchema))
      expect(runtime.layoutStream.beginAttempt().baseline).toBe(intermediate)
      expect(bridge.confirmedState()!.tabs.d!.position).toBe(receiptFirst && !gap ? 'b' : 't')
      const covering = next(intermediate, 102n, 'C', update('d', 'b'), response.ackedClientSeq)
      if (!receiptFirst) {
        requests[0]!.reply.resolve(response)
        expect((await done).kind).toBe('committed')
      }
      expect(runtime.layoutStream.beginAttempt().baseline).toBe(covering)
      expect(bridge.confirmedState()!.tabs.d!.position).toBe('b')
      expect(bridge.confirmedState()!.tabs.b!.tileId).toBe(gap ? 'remote' : 'root-1')
      expect(reconnect).toHaveBeenCalledTimes(Number(gap && receiptFirst))
      expect(bridge.steps()).toHaveLength(0)
      dispose()
    })
  })

  it.each([false, true])('retries the exact original order once and reconciles a lost receipt (lost %s)', async (lost) => {
    await createRoot(async (dispose) => {
      const { requests, answer, order, reconnect, push } = controlledLayout()
      const pending = submitTabOrder('ws-1', 'd', 'a', false)
      requests[0]!.reply.reject(new ConnectError('lost', Code.Unavailable))
      await flushMicrotasks()
      expect(requests[1]!.request).toEqual(requests[0]!.request)
      if (lost)
        requests[1]!.reply.reject(new ConnectError('lost', Code.Unavailable))
      else
        requests[1]!.reply.resolve(answer(1, 11n, 10n))
      expect((await pending).kind).toBe(lost ? 'unknown' : 'committed')
      expect(reconnect).toHaveBeenCalledTimes(Number(lost))
      expect(warnToastSpy).toHaveBeenCalledTimes(Number(lost))
      if (lost) {
        push(10n)
        expect(order()).toBe('abcd')
        const late = answer(0, 11n, 10n)
        push(11n, late.ackedClientSeq)
      }
      expect(order()).toBe('dabc')
      expect(requests).toHaveLength(2)
      dispose()
    })
  })

  it.each(['tabs', 'locations'])('keeps the newer %s placement when both deliveries of the older placement are refused', async (kind) => {
    await createRoot(async (dispose) => {
      resetTabInstanceIdForTest()
      const locationIds = kind === 'locations' ? [...'abcd'].map((_, i) => new Uint8Array(32).fill(i)) : []
      const saved = vi.fn()
      window.addEventListener('leapmux:layout-saved', saved)
      try {
        const old = controlledLayout(locationIds)
        const submit = (after: boolean) => kind === 'tabs'
          ? submitTabOrder('ws-1', 'b', 'd', after)
          : submitLocationOrder(create(MoveLocationCommandSchema, {
              workspaceId: 'ws-1',
              locationId: locationIds[1]!,
              anchorLocationId: locationIds[3]!,
              movableLocationIds: locationIds,
              after,
            }))
        const order = (harness: ReturnType<typeof controlledLayout>, confirmed = false) => {
          if (kind === 'tabs')
            return harness.order(confirmed)
          const state = confirmed ? harness.bridge.confirmedState() : harness.bridge.speculativeState()
          return state!.workspaces['ws-1']!.locationRanks.map(row => 'abcd'[row.locationId[0]!]).join('')
        }
        const stale = submit(true)
        expect(order(old)).toBe('acdb')
        expect(saved).not.toHaveBeenCalled()
        // The first connection loses its response while the server still holds the delivery.
        old.requests[0]!.reply.reject(new ConnectError('connection lost', Code.Unavailable))
        await flushMicrotasks()
        expect(old.requests[1]!.request).toEqual(old.requests[0]!.request)

        // Another sender on this lane reaches the Hub before either old delivery.
        const newer = controlledLayout(locationIds)
        const current = submit(false)
        const oldRequest = old.requests[0]!.request
        const newRequest = newer.requests[0]!.request
        expect(oldRequest.clientId).toMatch(/:layout$/)
        expect(newRequest.clientId).toBe(oldRequest.clientId)
        expect(newRequest.commands[0]!.clientSeq).toBe(oldRequest.commands[0]!.clientSeq + 1n)
        const receipt = newer.answer(0, 11n, 10n)
        newer.requests[0]!.reply.resolve(receipt)
        expect((await current).kind).toBe('committed')
        expect(order(newer, true)).toBe('acbd')
        expect(saved).toHaveBeenCalledOnce()
        old.push(11n, receipt.ackedClientSeq, newer.bridge.confirmedState()!)
        expect(order(old)).toBe('acbd')

        const { clientSeq, idempotencyKey } = oldRequest.commands[0]!
        const refusal = create(ExecuteLayoutCommandsResponseSchema, {
          rev: receipt.rev,
          ackedClientSeq: receipt.ackedClientSeq,
          results: [{ clientSeq, idempotencyKey, outcome: {
            case: 'rejected',
            value: { reason: LayoutCommandRejectionReason.ORDER_CHANGED },
          } }],
        })
        // The original delivery stores this refusal. Its response was lost.
        old.requests[0]!.reply.resolve(refusal)
        // The retry carries the same key and receives the stored refusal.
        old.requests[1]!.reply.resolve(refusal)
        expect((await stale).kind).toBe('rejected')
        expect(order(old, true)).toBe('acbd')
        expect(order(old)).toBe('acbd')
        expect(old.bridge.steps()).toHaveLength(0)
        expect(saved).toHaveBeenCalledOnce()
        expect(warnToastSpy).toHaveBeenCalledExactlyOnceWith(rejectionLabel(refusal.results[0]!.outcome.value))
      }
      finally {
        window.removeEventListener('leapmux:layout-saved', saved)
        dispose()
      }
    })
  })

  it.each(['early', 'reset', 'refusal', 'gap'])('requires a correlated producer revision through %s', async (scenario) => {
    await createRoot(async (dispose) => {
      const { bridge, requests, answer, push, setAccount } = controlledLayout()
      const settled = vi.fn()
      const split = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'splitTile', value: {
        tileId: 'root-1',
        childAId: 'left',
        childBId: 'right',
        direction: SplitDirection.HORIZONTAL,
        ratios: [0.5, 0.5],
      } } }), { onSettled: settled })
      const placement = bridge.awaitPlacement('ws-1', 'right')!.catch(() => undefined)
      const move = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'moveTab', value: {
        sourceWorkspaceId: 'ws-1',
        sourceTileId: 'left',
        targetWorkspaceId: 'ws-1',
        targetTileId: 'right',
        tab: { tabId: 'a', tabType: TabType.AGENT },
      } } }))
      const reply = answer(0, 12n, scenario === 'gap' ? 11n : 10n, scenario === 'refusal' ? 0 : -1)
      if (scenario === 'early' || scenario === 'reset')
        push(12n, reply.ackedClientSeq)
      if (scenario === 'reset')
        setAccount(null)
      expect(requests).toHaveLength(1)
      requests[0]!.reply.resolve(reply)
      await split
      if (scenario === 'gap') {
        expect(requests).toHaveLength(1)
        push(12n, reply.ackedClientSeq)
        await flushMicrotasks()
      }
      expect(settled).toHaveBeenCalledOnce()
      if (scenario === 'early' || scenario === 'gap') {
        expect(await placement).toBe(12n)
        expect(requests[1]!.request.commands[0]!.command!.expectedLeaves).toMatchObject([
          { tileId: 'left', workspaceId: 'ws-1', leafRev: 12n },
          { tileId: 'right', workspaceId: 'ws-1', leafRev: 12n },
        ])
        requests[1]!.reply.resolve(answer(1, 13n, 12n))
        expect((await move).kind).toBe('committed')
      }
      else {
        expect(await placement).toBeUndefined()
        expect((await move).kind).toBe(scenario === 'reset' ? 'unknown' : 'rejected')
        expect(requests).toHaveLength(1)
      }
      dispose()
    })
  })

  it('confirms ranks supplied by a covered receipt', async () => {
    await createRoot(async (dispose) => {
      const { requests, bridge, committed, reconnect } = controlledLayout()
      const move = submitTabOrder('ws-1', 'd', 'a', false)
      const effects = create(LayoutEffectsSchema, { rankChanges: [
        { tab: { tabType: TabType.AGENT, tabId: 'd' }, position: 'c' },
        { tab: { tabType: TabType.AGENT, tabId: 'a' }, position: 'g' },
      ] })
      requests[0]!.reply.resolve(committed(0, 11n, 10n, effects))
      await move
      expect(bridge.confirmedState()!.tabs.d!.position).toBe('c')
      expect(bridge.confirmedState()!.tabs.a!.position).toBe('g')
      expect(reconnect).not.toHaveBeenCalled()
      dispose()
    })
  })

  it.each(['wrong tab type', 'missing tab', 'duplicate tab', 'invalid position'])('does not apply rank effects with a %s', async (scenario) => {
    await createRoot(async (dispose) => {
      const { requests, bridge, committed, reconnect } = controlledLayout()
      const before = bridge.confirmedState()
      const move = submitTabOrder('ws-1', 'd', 'a', false)
      const rank = { tab: { tabType: TabType.AGENT, tabId: 'd' }, position: 'c' }
      const bad = scenario === 'duplicate tab'
        ? rank
        : {
            tab: { tabType: scenario === 'wrong tab type' ? TabType.FILE : TabType.AGENT, tabId: scenario === 'missing tab' ? 'missing' : 'b' },
            position: scenario === 'invalid position' ? 'a' : 'g',
          }
      requests[0]!.reply.resolve(committed(0, 11n, 10n, create(LayoutEffectsSchema, { rankChanges: [rank, bad] })))
      expect((await move).kind).toBe('committed')
      expect(bridge.confirmedState()).toBe(before)
      expect(reconnect).toHaveBeenCalledOnce()
      dispose()
    })
  })

  it.each(['reordered', 'arranged empty', 'foreign worker'])('checks a committed %s location list against its covered graph', async (scenario) => {
    await createRoot(async (dispose) => {
      const { requests, bridge, committed, push, setServer, reconnect } = controlledLayout()
      const snapshot = makeSnapshot({ rev: 10n })
      const locations = [1, 2, 3].map(id => ({ workerId: 'worker', locationId: new Uint8Array(32).fill(id) }))
      const clear = scenario === 'arranged empty'
      snapshot.workspaces[0]!.locationsArranged = true
      snapshot.workspaces[0]!.locationRanks = create(WorkspaceLayoutSummarySchema, { locationRanks: locations }).locationRanks
      if (!clear)
        snapshot.workspaces[0]!.pins = [create(CheckoutPinRecordSchema, { pinId: 'pin-worker', workerId: 'worker' })]
      setServer(snapshot)
      push(10n)
      const command = create(LayoutCommandSchema, {
        kind: clear
          ? { case: 'setLocationOrder', value: {
              workspaceId: 'ws-1',
              expectedArranged: true,
              expectedLocations: locations,
              removedLocationIds: locations.map(rank => rank.locationId),
            } }
          : { case: 'moveLocation', value: {
              workspaceId: 'ws-1',
              locationId: locations[2]!.locationId,
              anchorLocationId: locations[0]!.locationId,
              movableLocationIds: locations.map(rank => rank.locationId),
            } },
      })
      const change = bridge.commit(command)
      const foreign = scenario === 'foreign worker'
      const actual = clear ? [] : [locations[1]!, locations[2]!, { ...locations[0]!, workerId: foreign ? 'other' : 'worker' }]
      requests[0]!.reply.resolve(committed(0, 11n, 10n, create(LayoutEffectsSchema, {
        locationOrder: { workspaceId: 'ws-1', locations: actual },
      })))
      expect((await change).kind).toBe('committed')
      const workspace = bridge.confirmedState()!.workspaces['ws-1']!
      expect(workspace.locationsArranged).toBe(true)
      expect(workspace.locationRanks).toEqual(foreign ? locations : actual)
      expect(reconnect).toHaveBeenCalledTimes(Number(foreign))
      dispose()
    })
  })

  it('confirms a move while keeping the source when the receipt skipped cleanup', async () => {
    await createRoot(async (dispose) => {
      const { requests, bridge, committed, push, setServer, reconnect } = controlledLayout()
      const snapshot = makeSnapshot({ rev: 10n, tabs: [{ tabId: 'a', tileId: 'source' }] })
      snapshot.nodes.push(create(LayoutNodeRecordSchema, { nodeId: 'source', workspaceId: 'ws-1', kind: NodeKind.LEAF }))
      snapshot.floatingWindows.push(create(LayoutFloatingWindowRecordSchema, { windowId: 'window', workspaceId: 'ws-1', rootNodeId: 'source' }))
      setServer(snapshot)
      push(10n)
      const move = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'moveTab', value: {
        tab: { tabId: 'a', tabType: TabType.AGENT },
        sourceWorkspaceId: 'ws-1',
        sourceTileId: 'source',
        targetWorkspaceId: 'ws-1',
        targetTileId: 'root-1',
        cleanupFloatingWindowId: 'window',
      } } }))
      expect(bridge.speculativeState()!.floatingWindows.window).toBeUndefined()
      requests[0]!.reply.resolve(committed(0, 11n, 10n, create(LayoutEffectsSchema, { destinationTileId: 'root-1' })))
      await move
      expect(bridge.confirmedState()!.tabs.a!.tileId).toBe('root-1')
      expect(bridge.speculativeState()!.floatingWindows.window!.rootNodeId).toBe('source')
      expect(reconnect).not.toHaveBeenCalled()
      dispose()
    })
  })

  it.each([false, true])('refreshes after ORDER_CHANGED only when the current graph lacks the new membership (known %s)', async (known) => {
    await createRoot(async (dispose) => {
      const { requests, refuse, push, setServer, reconnect } = controlledLayout()
      const move = submitTabOrder('ws-1', 'd', 'a', false)
      if (known) {
        setServer(makeSnapshot({ rev: 11n, tabs: [...'bcd'].map(tabId => ({ tabId })) }))
        push(11n, requests[0]!.request.commands[0]!.clientSeq)
      }
      refuse(0, LayoutCommandRejectionReason.ORDER_CHANGED)
      expect((await move).kind).toBe('rejected')
      expect(reconnect).toHaveBeenCalledTimes(known ? 0 : 1)
      dispose()
    })
  })

  function popTab(bridge: LayoutBridge, cleanup = false) {
    return bridge.commit(create(LayoutCommandSchema, { kind: { case: 'addFloatingWindow', value: {
      workspaceId: 'ws-1',
      rootNodeId: 'floating-root',
      windowId: 'window',
      width: 400,
      height: 300,
      opacity: 1,
      popOut: {
        initialTab: { tabId: 'a', tabType: TabType.AGENT },
        sourceTileId: cleanup ? 'left' : 'root-1',
        ...(cleanup ? { cleanupMainParentSplitId: 'root-1' } : {}),
      },
    } } }))
  }

  function splitRoot(left: string, right: string) {
    return create(LayoutCommandSchema, { kind: { case: 'splitTile', value: {
      tileId: 'root-1',
      childAId: left,
      childBId: right,
      direction: SplitDirection.HORIZONTAL,
      ratios: [0.5, 0.5],
    } } })
  }

  it.each([false, true])('keeps the first promotion proof when a later pending command reuses its leaf (reset %s)', async (reset) => {
    await createRoot(async (dispose) => {
      const { bridge, requests, answer, push, setServer, setAccount } = controlledLayout()
      const snapshot = makeSnapshot({ rev: 10n, tabs: [{ tabId: 'a' }, { tabId: 'b' }] })
      const split = projectLayoutCommand(layoutStateFromSnapshot(snapshot), splitRoot('left', 'right'))
      setServer(snapshotFromLayoutState({ ...split.state, tabs: { ...split.state.tabs, b: { ...split.state.tabs.b!, tileId: 'right' } } })!)
      push(10n)
      const popped = popTab(bridge, true)
      const observed = vi.fn()
      void bridge.awaitPlacement('ws-1', 'root-1')!.then(observed, observed)
      const splitAgain = bridge.commit(splitRoot('next-left', 'next-right'))
      const close = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'closeTile', value: { tileId: 'next-right' } } }))
      expect(bridge.speculativeState()!.nodes['root-1']!.kind).toBe(NodeKind.LEAF)
      if (reset) {
        setAccount(null)
        await flushMicrotasks()
        expect(observed).toHaveBeenCalledExactlyOnceWith(expect.any(Error))
        expect((await popped).kind).toBe('unknown')
        expect((await splitAgain).kind).toBe('unknown')
        expect((await close).kind).toBe('unknown')
      }
      else {
        requests[0]!.reply.resolve(answer(0, 11n, 10n))
        await popped
        expect(observed).toHaveBeenCalledExactlyOnceWith(11n)
        expect(requests[1]?.request.commands[0]?.command?.expectedLeaves).toMatchObject([
          { workspaceId: 'ws-1', tileId: 'root-1', leafRev: 11n },
        ])
        requests[1]!.reply.resolve(answer(1, 12n, 11n))
        expect((await splitAgain).kind).toBe('committed')
        expect(requests[2]?.request.commands[0]?.command?.expectedLeaves).toMatchObject([
          { workspaceId: 'ws-1', tileId: 'next-right', leafRev: 12n },
        ])
        requests[2]!.reply.resolve(answer(2, 13n, 12n))
        expect((await close).kind).toBe('committed')
      }
      dispose()
    })
  })

  it.each(['matching promotion', 'early push', 'skipped cleanup', 'peer promotion', 'different receipt promotion'])(
    'settles a pending move to the same leaf ID after %s',
    async (scenario) => {
      await createRoot(async (dispose) => {
        const { bridge, requests, committed, refuse, push, setServer, reconnect } = controlledLayout()
        const initial = makeSnapshot({ rev: 10n, tabs: [{ tabId: 'a' }, { tabId: 'b' }, { tabId: 'x', tileId: 'external' }] })
        initial.tabs.forEach((tab, index) => {
          tab.position = 'dht'[index]!
        })
        initial.nodes.push(create(LayoutNodeRecordSchema, { nodeId: 'external', workspaceId: 'ws-1', kind: NodeKind.LEAF }))
        initial.floatingWindows.push(create(LayoutFloatingWindowRecordSchema, { windowId: 'existing', workspaceId: 'ws-1', rootNodeId: 'external' }))
        const split = projectLayoutCommand(layoutStateFromSnapshot(initial), splitRoot('left', 'right'))
        const original = snapshotFromLayoutState({ ...split.state, tabs: { ...split.state.tabs, b: { ...split.state.tabs.b!, tileId: 'right' } } })!
        setServer(original)
        push(10n)
        const popped = popTab(bridge, true)
        const move = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'moveTab', value: {
          tab: { tabId: 'x', tabType: TabType.AGENT },
          sourceWorkspaceId: 'ws-1',
          sourceTileId: 'external',
          targetWorkspaceId: 'ws-1',
          targetTileId: 'root-1',
        } } }))
        const independent = submitTabOrder('ws-1', 'x', 'b', false)
        expect(bridge.speculativeState()!.tabs.x!.tileId).toBe('root-1')
        expect(bridge.speculativeState()!.tabs.b!.tileId).toBe('root-1')
        window.dispatchEvent(new Event('pagehide'))
        window.dispatchEvent(new Event('pagehide'))
        expect(requests).toHaveLength(1)

        const peerWon = scenario === 'peer promotion' || scenario === 'different receipt promotion'
        const skipped = scenario === 'skipped cleanup'
        const success = !peerWon && !skipped
        const promoted = peerWon ? 'left' : 'right'
        const covering = create(LayoutStateSnapshotSchema, original)
        covering.rev = 11n
        covering.nodes.push(create(LayoutNodeRecordSchema, { nodeId: 'floating-root', workspaceId: 'ws-1', kind: NodeKind.LEAF }))
        covering.floatingWindows.push(create(LayoutFloatingWindowRecordSchema, { windowId: 'window', workspaceId: 'ws-1', rootNodeId: 'floating-root' }))
        covering.tabs.find(tab => tab.tab?.tabId === (peerWon ? 'b' : 'a'))!.tileId = 'floating-root'
        if (!skipped) {
          covering.nodes = covering.nodes.filter(node => node.nodeId !== 'left' && node.nodeId !== 'right')
          const root = covering.nodes.find(node => node.nodeId === 'root-1')!
          root.kind = NodeKind.LEAF
          root.ratios = []
          covering.tabs.find(tab => tab.tab?.tabId === (peerWon ? 'a' : 'b'))!.tileId = 'root-1'
        }
        const clientSeq = requests[0]!.request.commands[0]!.clientSeq
        setServer(covering)
        if (scenario === 'early push' || scenario === 'peer promotion')
          push(11n, scenario === 'early push' ? clientSeq : 0n)
        if (scenario === 'peer promotion') {
          const newPlacement = bridge.awaitPlacement('ws-1', 'root-1')
          void newPlacement?.catch(() => {})
          expect(newPlacement).toBeUndefined()
          refuse(0, LayoutCommandRejectionReason.ORDER_CHANGED)
          expect((await popped).kind).toBe('rejected')
        }
        else {
          requests[0]!.reply.resolve(committed(0, 11n, 10n, create(LayoutEffectsSchema, {
            destinationTileId: 'floating-root',
            removedNodeIds: skipped ? [] : ['left', 'right'],
            promotions: skipped ? [] : [{ fromTileId: promoted, toTileId: 'root-1' }],
          })))
          expect((await popped).kind).toBe('committed')
        }
        if (scenario === 'different receipt promotion') {
          expect(requests).toHaveLength(1)
          expect(reconnect).toHaveBeenCalledOnce()
          push(11n, clientSeq)
          await flushMicrotasks()
        }
        else {
          expect(reconnect).not.toHaveBeenCalled()
        }
        if (success) {
          expect(requests[1]?.request.commands[0]?.command?.expectedLeaves).toMatchObject([
            { workspaceId: 'ws-1', tileId: 'root-1', leafRev: 11n },
          ])
          requests[1]!.reply.resolve(committed(1, 12n, 11n, create(LayoutEffectsSchema, { destinationTileId: 'root-1' })))
          expect((await move).kind).toBe('committed')
        }
        else {
          expect(requests[1]?.request.commands[0]?.command?.kind.case).toBe('reorderTabs')
          expect((await move).kind).toBe('rejected')
          expect(bridge.speculativeState()!.tabs.x!.tileId).toBe('external')
          expect(bridge.confirmedState()!.nodes['root-1']!.kind).toBe(skipped ? NodeKind.SPLIT : NodeKind.LEAF)
        }
        const editIndex = success ? 2 : 1
        requests[editIndex]!.reply.resolve(committed(editIndex, 13n, success ? 12n : 11n, create(LayoutEffectsSchema, {
          rankChanges: [{ tab: { tabId: 'x', tabType: TabType.AGENT }, position: 'f' }],
        })))
        expect((await independent).kind).toBe('committed')
        expect(bridge.confirmedState()!.tabs.x!.position).toBe('f')
        expect(requests).toHaveLength(editIndex + 1)
        dispose()
      })
    },
  )

  it.each([false, true])('requires the producer proof for a reviewed floating close (refused %s)', async (refused) => {
    await createRoot(async (dispose) => {
      const { bridge, requests, answer } = controlledLayout()
      const popped = popTab(bridge)
      const closed = bridge.commit(create(LayoutCommandSchema, { kind: { case: 'closeFloatingWindow', value: {
        windowId: 'window',
        mode: {
          case: 'closeTabs',
          value: {
            enforceExpectedPhysicalTabs: true,
            expectedPhysicalTabs: [{ tabId: 'a', tabType: TabType.AGENT }],
          },
        },
      } } }))
      expect(bridge.speculativeState()!.floatingWindows.window).toBeUndefined()
      bridge.flushNow({ unload: true })
      expect(requests).toHaveLength(1)
      requests[0]!.reply.resolve(answer(0, 11n, 10n, refused ? 0 : -1))
      await popped
      if (refused) {
        expect(requests).toHaveLength(1)
        expect((await closed).kind).toBe('rejected')
      }
      else {
        expect(requests[1]?.request.commands[0]?.command?.expectedLeaves).toMatchObject([
          { workspaceId: 'ws-1', tileId: 'floating-root', leafRev: 11n },
        ])
        requests[1]!.reply.resolve(answer(1, 12n, 11n))
        expect((await closed).kind).toBe('committed')
      }
      dispose()
    })
  })

  it.each([
    { nested: false, refused: false },
    { nested: false, refused: true },
    { nested: true, refused: false },
    { nested: true, refused: true },
  ])('requires the producer proofs for a reviewed grid close (nested $nested, refused $refused)', async ({ nested, refused }) => {
    await createRoot(async (dispose) => {
      try {
        const { bridge, requests, answer, refuse, push, setServer } = controlledLayout()
        const root = nested ? 'left' : 'root-1'
        const confirmed = bridge.confirmedState()!
        const initial = nested ? projectLayoutCommand(confirmed, splitRoot(root, 'right')).state : confirmed
        setServer(snapshotFromLayoutState(initial)!)
        push(10n, 0n, initial)
        const makeGrid = (prefix: string) => create(LayoutCommandSchema, { kind: { case: 'makeGrid', value: {
          tileId: root,
          rows: 1,
          cols: 2,
          cells: [0, 1].map(index => ({ nodeId: `${prefix}-${index}`, position: `0,${index}` })),
        } } })
        const grid = bridge.commit(makeGrid('local'))
        const reviewed = bridge.speculativeState()!
        const close = {
          enforceExpectedPhysicalTabs: true,
          expectedPhysicalTabs: Object.values(reviewed.tabs).map(({ tabId, tabType }) => ({ tabId, tabType })),
        }
        const cmd = nested
          ? buildCloseTileCommand(reviewed, root, { expectedWorkspaceId: 'ws-1', recursive: true, close })
          : buildReplaceGridWithLeafCommand(reviewed, root, { migrateTabs: false, close }).command
        const closed = bridge.commit(cmd)
        expect(bridge.speculativeState()!.tabs.a).toBeUndefined()
        expect(requests).toHaveLength(1)
        if (refused) {
          const peer = projectLayoutCommand(initial, makeGrid('peer')).state
          push(11n, 0n, peer)
          refuse(0, LayoutCommandRejectionReason.NOT_FOUND)
          expect((await grid).kind).toBe('rejected')
          expect(requests).toHaveLength(1)
          expect((await closed).kind).toBe('rejected')
          expect(bridge.speculativeState()!.tabs.a!.tileId).toBe('peer-0')
        }
        else {
          const serverGrid = projectLayoutCommand(initial, makeGrid('local')).state
          push(11n, requests[0]!.request.commands[0]!.clientSeq, serverGrid)
          expect(requests).toHaveLength(1)
          requests[0]!.reply.resolve(answer(0, 11n, 10n))
          expect((await grid).kind).toBe('committed')
          expect(requests[1]?.request.commands[0]?.command?.expectedLeaves).toEqual([
            expect.objectContaining({ workspaceId: 'ws-1', tileId: 'local-0', leafRev: 11n }),
            expect.objectContaining({ workspaceId: 'ws-1', tileId: 'local-1', leafRev: 11n }),
          ])
          requests[1]!.reply.resolve(answer(1, 12n, 11n))
          expect((await closed).kind).toBe('committed')
          expect(bridge.confirmedState()!.tabs.a).toBeUndefined()
        }
      }
      finally {
        dispose()
      }
    })
  })

  it.each(['restored', 'archived', 'rearchived', 'archived beside a refusal'])('reconciles an order receipt in the current scope (%s)', async (scenario) => {
    await createRoot(async (dispose) => {
      const sections = createSectionStore()
      sections.setSections([
        create(SectionSchema, { id: 'live', sectionType: SectionType.WORKSPACES_IN_PROGRESS }),
        create(SectionSchema, { id: 'archive', sectionType: SectionType.WORKSPACES_ARCHIVED }),
      ])
      const mixed = scenario === 'archived beside a refusal'
      const mark = (archived: boolean) => sections.setItems([
        ...(mixed ? [create(SectionItemSchema, { workspaceId: 'peer', sectionId: 'live' })] : []),
        create(SectionItemSchema, { workspaceId: 'ws-1', sectionId: archived ? 'archive' : 'live', archivedLayoutRev: 10n }),
      ])
      const initiallyArchived = scenario === 'restored' || scenario === 'rearchived'
      mark(initiallyArchived)
      sections.markLoaded()
      const snapshot = makeSnapshot({ rev: 10n, tabs: [{ tabId: 'a' }, { tabId: 'b' }] })
      snapshot.tabs[1]!.position = 'y'
      const base = layoutStateFromSnapshot(snapshot)
      const archive = createArchivedWorkspacesStore({
        userId: () => USER_ID,
        sectionStore: sections,
        activeWorkspaceId: () => null,
        liveWorkspaces: () => [],
        liveLayout: () => null,
      })
      const blocker = deferred<ExecuteLayoutCommandsResponse>()
      const reply = deferred<ExecuteLayoutCommandsResponse>()
      const executeLayoutCommands = vi.fn((_req: ExecuteLayoutCommandsRequest) => reply.promise)
      if (mixed)
        executeLayoutCommands.mockReturnValueOnce(blocker.promise)
      const reconnect = vi.fn(async () => {})
      const runtime = useLayoutRuntime({
        storageAccount: () => ACCOUNT,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        archive,
        archivedLayouts: archive.layouts,
        client: { executeLayoutCommands } as never,
        reconnect,
      })
      const push = (archived: boolean, rev: bigint) => {
        const live = create(LayoutStateSnapshotSchema, archived ? { userId: USER_ID, rev } : { ...snapshot, rev })
        if (mixed) {
          live.workspaces.push(create(WorkspaceLayoutSummarySchema, { workspaceId: 'peer', rootNodeId: 'peer-root' }))
          live.nodes.push(create(LayoutNodeRecordSchema, { nodeId: 'peer-root', workspaceId: 'peer', kind: NodeKind.LEAF }))
          live.tabs.push(...['x', 'y'].map((tabId, index) => create(LayoutTabRecordSchema, {
            tab: { tabId, tabType: TabType.AGENT },
            workspaceId: 'peer',
            tileId: 'peer-root',
            position: index ? 'v' : 'n',
          })))
        }
        runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId: USER_ID, layout: live }))
      }
      if (initiallyArchived)
        archive.acceptOrderResult('ws-1', archive.lifetime('ws-1')!, base)
      push(initiallyArchived, 10n)
      const bridge = getLayoutBridge()!
      if (mixed) {
        emitSetTabAttentionMode(TabType.AGENT, 'x', TabAttentionMode.NORMAL)
        bridge.flushNow()
      }
      const move = submitTabOrder('ws-1', 'b', 'a', false)
      const peer = mixed ? submitTabOrder('peer', 'y', 'x', false) : undefined
      if (mixed) {
        const command = executeLayoutCommands.mock.calls[0]![0].commands[0]!
        blocker.resolve(create(ExecuteLayoutCommandsResponseSchema, { results: [{
          clientSeq: command.clientSeq,
          idempotencyKey: command.idempotencyKey,
          outcome: { case: 'committed', value: { rev: 10n, previousLayoutRev: 10n } },
        }] }))
        await flushMicrotasks()
      }
      const [sent, refused] = executeLayoutCommands.mock.calls[mixed ? 1 : 0]![0].commands
      expect(Boolean(refused)).toBe(mixed)
      batch(() => {
        mark(!initiallyArchived)
        push(!initiallyArchived, 11n)
      })
      const currentlyArchived = scenario !== 'restored'
      if (scenario === 'rearchived') {
        batch(() => {
          mark(true)
          push(true, 12n)
        })
      }
      if (currentlyArchived)
        archive.acceptOrderResult('ws-1', archive.lifetime('ws-1')!, base)
      const currentRead = deferred<ReturnType<typeof create<typeof GetLayoutSnapshotResponseSchema>>>()
      using getLayout = vi.spyOn(layoutClient, 'getLayoutSnapshot').mockReturnValue(currentRead.promise)
      const results = [create(LayoutCommandResultSchema, {
        clientSeq: sent!.clientSeq,
        idempotencyKey: sent!.idempotencyKey,
        outcome: { case: 'committed', value: {
          rev: 13n,
          previousLayoutRev: 11n,
          ...(scenario === 'restored' ? {} : { previousArchivedLayoutRev: 10n }),
          effects: { rankChanges: [{ tab: { tabId: 'b', tabType: TabType.AGENT }, position: 'b' }] },
        } },
      })]
      if (refused) {
        results.push(create(LayoutCommandResultSchema, {
          clientSeq: refused.clientSeq,
          idempotencyKey: refused.idempotencyKey,
          outcome: { case: 'rejected', value: { reason: LayoutCommandRejectionReason.NOT_FOUND } },
        }))
      }
      reply.resolve(create(ExecuteLayoutCommandsResponseSchema, { results }))
      expect((await move).kind).toBe('committed')
      if (mixed)
        expect((await peer)?.kind).toBe('rejected')
      expect(runtime.confirmedLayoutState()!.tabs.b!.position).toBe('y')
      expect(reconnect).toHaveBeenCalledTimes(currentlyArchived ? 0 : 1)
      expect(getLayout).toHaveBeenCalledTimes(currentlyArchived ? 1 : 0)
      if (currentlyArchived)
        expect(getLayout).toHaveBeenCalledWith({ workspaceIds: ['ws-1'] })
      dispose()
    })
  })

  it.each(['ack', 'receipt', 'new marker', 'receipt ahead of marker'])('keeps the archived preview through a live %s', async (order) => {
    await createRoot(async (dispose) => {
      const sections = createSectionStore()
      sections.setSections([create(SectionSchema, { id: 'archive', sectionType: SectionType.WORKSPACES_ARCHIVED })])
      const mark = (archivedLayoutRev: bigint) => sections.setItems(['ws-1', 'cold'].map(workspaceId =>
        create(SectionItemSchema, { workspaceId, sectionId: 'archive', position: 'n', archivedLayoutRev })))
      mark(10n)
      sections.markLoaded()
      const [runtime, setRuntime] = createSignal<LayoutRuntime>()
      const archive = createArchivedWorkspacesStore({
        userId: () => USER_ID,
        sectionStore: sections,
        activeWorkspaceId: () => null,
        liveWorkspaces: () => [],
        liveLayout: () => runtime()?.liveLayoutState() ?? null,
        orderPending: id => runtime()?.archiveOrderPending(id) ?? false,
      })
      const snapshot = makeSnapshot({ rev: 10n, tabs: [{ tabId: 'a' }, { tabId: 'b' }] })
      snapshot.tabs[1]!.position = 'y'
      archive.acceptOrderResult('ws-1', archive.lifetime('ws-1')!, layoutStateFromSnapshot(snapshot))
      const read = deferred<ReturnType<typeof create<typeof GetLayoutSnapshotResponseSchema>>>()
      const stale = deferred<ReturnType<typeof create<typeof GetLayoutSnapshotResponseSchema>>>()
      using getLayout = vi.spyOn(layoutClient, 'getLayoutSnapshot').mockReturnValueOnce(stale.promise).mockReturnValue(read.promise)
      const reply = deferred<ExecuteLayoutCommandsResponse>()
      const executeLayoutCommands = vi.fn((_req: ExecuteLayoutCommandsRequest) => reply.promise)
      const layout = useLayoutRuntime({
        storageAccount: () => ACCOUNT,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        archive,
        archivedLayouts: archive.layouts,
        client: { executeLayoutCommands } as never,
      })
      setRuntime(layout)
      layout.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId: USER_ID, layout: { userId: USER_ID, rev: 11n } }))
      if (order === 'receipt ahead of marker') {
        mark(11n)
        await flushMicrotasks()
      }
      const move = submitTabOrder('ws-1', 'b', 'a', false)
      const sent = executeLayoutCommands.mock.calls[0]![0].commands[0]!
      const transition = projectLayoutCommand(archive.layout('ws-1')!, sent.command!)
      const moved = () => layout.layoutState()!.tabs.b!.position < layout.layoutState()!.tabs.a!.position
      expect(moved()).toBe(true)
      const push = () => batch(() => {
        mark(order === 'new marker' ? 13n : 12n)
        layout.applySyncDelta(create(UserSyncDeltaSchema, {
          layout: { userId: USER_ID, rev: 13n },
          ackedClientSeqs: { layout: sent.clientSeq },
        }))
      })
      if (order === 'new marker') {
        void archive.refreshLayout('ws-1')
        await flushMicrotasks()
      }
      if (order === 'ack' || order === 'new marker')
        push()
      expect(moved()).toBe(true)
      const gap = order === 'new marker' || order === 'receipt ahead of marker'
      expect(getLayout).toHaveBeenCalledTimes(Number(gap))
      reply.resolve(create(ExecuteLayoutCommandsResponseSchema, {
        results: [{ clientSeq: sent.clientSeq, idempotencyKey: sent.idempotencyKey, outcome: { case: 'committed', value: {
          rev: 12n,
          previousLayoutRev: 11n,
          previousArchivedLayoutRev: order === 'receipt ahead of marker' ? 11n : 10n,
          effects: transition.effects!,
        } } }],
      }))
      expect((await move).kind).toBe('committed')
      if (order === 'receipt')
        push()
      expect(moved()).toBe(true)
      if (gap) {
        expect(getLayout).toHaveBeenCalledExactlyOnceWith({ workspaceIds: ['ws-1'] })
        expect(archive.layout('ws-1')!.rev).toBe(10n)
        stale.resolve(create(GetLayoutSnapshotResponseSchema, { snapshot: { ...snapshot, rev: order === 'new marker' ? 12n : 11n } }))
        await flushMicrotasks()
        expect(archive.layout('ws-1')!.rev).toBe(10n)
        expect(moved()).toBe(true)
        expect(getLayout).toHaveBeenCalledTimes(2)
        const latest = snapshotFromLayoutState({ ...transition.state, rev: order === 'new marker' ? 13n : 12n })!
        latest.workspaces[0]!.locationsArranged = true
        read.resolve(create(GetLayoutSnapshotResponseSchema, { snapshot: latest }))
        await flushMicrotasks()
        expect(archive.layout('ws-1')!.workspaces['ws-1']!.locationsArranged).toBe(true)
      }
      else {
        expect(getLayout).not.toHaveBeenCalled()
        expect(archive.layout('ws-1')!.rev).toBe(12n)
      }
      expect(moved()).toBe(true)
      expect(archive.layout('cold')).toBeUndefined()
      expect(getLayoutBridge()!.steps()).toHaveLength(0)
      expect(executeLayoutCommands).toHaveBeenCalledOnce()
      dispose()
    })
  })

  it.each([false, true])('keeps two archived orders independent of the live lane (archive predecessor gap %s)', async (gap) => {
    await createRoot(async (dispose) => {
      const sections = createSectionStore()
      sections.setSections([create(SectionSchema, { id: 'archive', sectionType: SectionType.WORKSPACES_ARCHIVED })])
      sections.setItems([create(SectionItemSchema, { workspaceId: 'ws-1', sectionId: 'archive', archivedLayoutRev: 10n })])
      sections.markLoaded()
      const archive = createArchivedWorkspacesStore({
        userId: () => USER_ID,
        sectionStore: sections,
        activeWorkspaceId: () => null,
        liveWorkspaces: () => [],
        liveLayout: () => null,
      })
      const archived = makeSnapshot({ rev: 10n, tabs: [...'abcd'].map(tabId => ({ tabId })) })
      archived.tabs.forEach((tab, index) => {
        tab.position = 'fhlt'[index]!
      })
      archive.acceptOrderResult('ws-1', archive.lifetime('ws-1')!, layoutStateFromSnapshot(archived))
      const live = create(LayoutStateSnapshotSchema, {
        userId: USER_ID,
        rev: 10n,
        workspaces: [{ workspaceId: 'live', rootNodeId: 'live-root' }],
        nodes: [{ workspaceId: 'live', nodeId: 'live-root', kind: NodeKind.LEAF }],
        tabs: ['x', 'y'].map((tabId, i) => ({
          workspaceId: 'live',
          tileId: 'live-root',
          workerId: 'w-1',
          tab: { tabId, tabType: TabType.AGENT },
          position: i ? 'v' : 'n',
        })),
      })
      const requests: { request: ExecuteLayoutCommandsRequest, reply: ReturnType<typeof deferred<ExecuteLayoutCommandsResponse>> }[] = []
      const executeLayoutCommands = (request: ExecuteLayoutCommandsRequest) => {
        const reply = deferred<ExecuteLayoutCommandsResponse>()
        requests.push({ request, reply })
        return reply.promise
      }
      const read = deferred<ReturnType<typeof create<typeof GetLayoutSnapshotResponseSchema>>>()
      using getLayout = vi.spyOn(layoutClient, 'getLayoutSnapshot').mockReturnValue(read.promise)
      const reconnect = vi.fn(async () => {})
      const runtime = useLayoutRuntime({
        storageAccount: () => ACCOUNT,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'live',
        archive,
        archivedLayouts: archive.layouts,
        client: { executeLayoutCommands } as never,
        reconnect,
      })
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId: USER_ID, layout: live }))
      const activeMove = submitTabOrder('live', 'y', 'x', false)
      const archivedMoves = [submitTabOrder('ws-1', 'd', 'a', false), submitTabOrder('ws-1', 'c', 'b', false)]
      const order = (workspaceId: string) => {
        const tabs = Object.values(runtime.layoutState()!.tabs).filter(tab => tab.workspaceId === workspaceId)
        return tabs.sort((a, b) => a.position.localeCompare(b.position)).map(tab => tab.tabId).join('')
      }
      expect(order('ws-1')).toBe('dacb')
      expect(order('live')).toBe('yx')
      const liveSent = requests[0]!.request.commands[0]!
      live.rev = 11n
      live.tabs[1]!.position = 'g'
      runtime.applySyncDelta(create(UserSyncDeltaSchema, { layout: live, ackedClientSeqs: { layout: liveSent.clientSeq } }))
      expect(order('ws-1')).toBe('dacb')
      expect(archive.layout('ws-1')!.rev).toBe(10n)
      const reply = (clientSeq: bigint, idempotencyKey: string, rev: bigint, tabId: string, position: string, previousArchivedLayoutRev?: bigint) =>
        create(LayoutCommandResultSchema, { clientSeq, idempotencyKey, outcome: { case: 'committed', value: {
          rev,
          previousLayoutRev: rev - 1n,
          previousArchivedLayoutRev,
          effects: { rankChanges: [{ tab: { tabId, tabType: TabType.AGENT }, position }] },
        } } })
      requests[0]!.reply.resolve(create(ExecuteLayoutCommandsResponseSchema, {
        results: [reply(liveSent.clientSeq, liveSent.idempotencyKey, 11n, 'y', 'g')],
      }))
      expect((await activeMove).kind).toBe('committed')
      const batch = requests[1]!.request.commands
      expect(batch).toHaveLength(2)
      expect(batch.map(entry => entry.command?.kind.value)).toMatchObject([
        { workspaceId: 'ws-1', source: { tab: { tabId: 'd' } } },
        { workspaceId: 'ws-1', source: { tab: { tabId: 'c' } } },
      ])
      requests[1]!.reply.resolve(create(ExecuteLayoutCommandsResponseSchema, {
        results: batch.map(({ clientSeq, idempotencyKey }, index) =>
          reply(clientSeq, idempotencyKey, 12n, index ? 'c' : 'd', index ? 'g' : 'c', gap ? 11n : 10n)),
      }))
      expect((await Promise.all(archivedMoves)).map(result => result.kind)).toEqual(['committed', 'committed'])
      expect(order('live')).toBe('yx')
      expect(order('ws-1')).toBe('dacb')
      expect(getLayout).toHaveBeenCalledTimes(Number(gap))
      expect(reconnect).not.toHaveBeenCalled()
      if (gap) {
        expect(archive.layout('ws-1')!.rev).toBe(10n)
        archived.rev = 12n
        archived.workspaces[0]!.locationsArranged = true
        archived.tabs[2]!.position = 'g'
        archived.tabs[3]!.position = 'c'
        read.resolve(create(GetLayoutSnapshotResponseSchema, { snapshot: archived }))
        await flushMicrotasks()
        expect(archive.layout('ws-1')!.workspaces['ws-1']!.locationsArranged).toBe(true)
      }
      expect(archive.layout('ws-1')!.rev).toBe(12n)
      expect(order('ws-1')).toBe('dacb')
      expect(requests).toHaveLength(2)
      dispose()
    })
  })

  it('keeps the exposed muted edit ahead of later coalesced normal edits', async () => {
    await createRoot(async (dispose) => {
      const { requests, bridge, answer, push, reconnect } = controlledLayout()
      const mute = (id: string, mode: TabAttentionMode) => emitSetTabAttentionMode(TabType.AGENT, id, mode)
      mute('a', TabAttentionMode.MUTED)
      bridge.flushNow()
      mute('b', TabAttentionMode.MUTED)
      bridge.flushNow({ unload: true })
      const duplicate = requests[1]!.request
      expect(duplicate.clientId).toBe('')
      expect(duplicate.commands).toHaveLength(2)
      const receipt = answer(1, 11n, 10n)
      mute('b', TabAttentionMode.MUTED)
      mute('b', TabAttentionMode.NORMAL)
      requests[0]!.reply.resolve(create(ExecuteLayoutCommandsResponseSchema, { results: receipt.results.slice(0, 1) }))
      await flushMicrotasks()
      expect(reconnect).toHaveBeenCalledOnce()
      expect(bridge.confirmedState()!.tabs.a!.attentionMode).not.toBe(TabAttentionMode.MUTED)
      const pending = requests[2]!.request.commands
      expect(pending).toHaveLength(2)
      expect(pending[0]!.idempotencyKey).toBe(duplicate.commands[1]!.idempotencyKey)
      expect(pending[1]!.idempotencyKey).not.toBe(pending[0]!.idempotencyKey)
      push(11n)
      const last = answer(2, 12n, 11n)
      requests[2]!.reply.resolve(last)
      await flushMicrotasks()
      push(12n, last.ackedClientSeq)
      requests[1]!.reply.resolve(receipt)
      await flushMicrotasks()
      expect(bridge.confirmedState()!.tabs.b!.attentionMode).toBe(TabAttentionMode.NORMAL)
      expect(bridge.steps()).toHaveLength(0)
      dispose()
    })
  })

  it.each([
    { unsafe: 'order', original: 'ordinary' },
    { unsafe: 'guarded sweep', original: 'ordinary' },
    { unsafe: 'guarded sweep', original: 'keepalive' },
    { unsafe: 'guarded sweep', original: 'oversized' },
    { unsafe: 'promoted destination', original: 'ordinary' },
  ])('withholds $unsafe and its suffix across repeated page hides after a $original send', async ({ unsafe, original }) => {
    await createRoot(async (dispose) => {
      const { bridge, requests, push, setServer } = controlledLayout()
      const snapshot = makeSnapshot({ rev: 10n, tabs: [...'abcd'].map(tabId => ({ tabId })) })
      snapshot.tabs.forEach((tab, index) => {
        tab.position = 'dhlt'[index]!
      })
      snapshot.nodes.push(create(LayoutNodeRecordSchema, { nodeId: 'source', workspaceId: 'ws-1', kind: NodeKind.LEAF }))
      snapshot.floatingWindows.push(create(LayoutFloatingWindowRecordSchema, { windowId: 'window', workspaceId: 'ws-1', rootNodeId: 'source' }))
      setServer(snapshot)
      push(10n)
      if (unsafe === 'promoted destination') {
        const initial = projectLayoutCommand(layoutStateFromSnapshot(snapshot), splitRoot('left', 'right'))
        // Leave the tab used by the dependent move outside the closing split.
        const ready = snapshotFromLayoutState({ ...initial.state, tabs: {
          ...initial.state.tabs,
          a: { ...initial.state.tabs.a!, tileId: 'source' },
        } })!
        setServer(ready)
        push(10n)
        bridge.enqueue(create(LayoutCommandSchema, { kind: { case: 'closeTile', value: { tileId: 'right' } } }))
      }
      else if (original === 'oversized') {
        bridge.enqueue(create(LayoutCommandSchema, { kind: { case: 'closeTabs', value: {
          tabs: Array.from({ length: 1400 }, (_, index) => ({ tabType: TabType.TERMINAL, tabId: String(index).padStart(48, 'a') })),
        } } }))
      }
      else {
        emitSetTabAttentionMode(TabType.AGENT, 'a', TabAttentionMode.MUTED)
      }
      bridge.flushNow({ unload: original === 'keepalive' })
      const completed = vi.fn()
      if (unsafe === 'guarded sweep') {
        void bridge.commit(create(LayoutCommandSchema, { kind: { case: 'closeFloatingWindow', value: {
          windowId: 'window',
          mode: {
            case: 'emptySweep',
            value: {
              expectedWorkspaceId: 'ws-1',
              expectedRootTileId: 'source',
            },
          },
        } } }), { onSettled: completed })
      }
      else if (unsafe === 'promoted destination') {
        void bridge.commit(create(LayoutCommandSchema, { kind: { case: 'moveTab', value: {
          tab: { tabId: 'a', tabType: TabType.AGENT },
          sourceWorkspaceId: 'ws-1',
          sourceTileId: 'source',
          targetWorkspaceId: 'ws-1',
          targetTileId: 'root-1',
        } } }), { onSettled: completed })
      }
      else {
        void submitTabOrder('ws-1', 'd', 'a', false)
      }
      emitSetTabAttentionMode(TabType.AGENT, 'c', TabAttentionMode.MUTED)
      for (let i = 0; i < 2; i++)
        window.dispatchEvent(new Event('pagehide'))
      expect(requests).toHaveLength(original === 'keepalive' ? 1 : 3)
      const first = requests[0]!.request.commands
      expect(first).toHaveLength(1)
      for (const { request } of requests.slice(1)) {
        expect(request.clientId).toBe('')
        expect(request.commands).toEqual(first)
      }
      const reload = sessionStorageGet(KEY_LAYOUT_RELOAD)
      if (original === 'oversized') {
        expect(typeof reload).toBe('string')
        expect(JSON.parse(reload as string).commands.map((entry: { idempotencyKey: string }) => entry.idempotencyKey))
          .toEqual([first[0]!.idempotencyKey])
        sessionStorageClearForTests()
      }
      else {
        expect(reload).toBeUndefined()
      }
      expect(completed).not.toHaveBeenCalled()
      dispose()
      await flushMicrotasks()
      if (unsafe !== 'order')
        expect(completed).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ kind: 'unknown' }))
    })
  })

  it('returns the explicit close fact with the applied replacement layout', () => {
    createRoot((dispose) => {
      const runtime = useLayoutRuntime({
        storageAccount: () => ACCOUNT,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
      })
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        layout: makeSnapshot({ tabs: [{ tabId: 'retired' }] }),
      }))
      const delta = create(UserSyncDeltaSchema, {
        layout: makeSnapshot({ rev: 2n, tabs: [{ tabId: 'successor' }, { tabId: 'unrelated' }] }),
        tabReplacements: [{
          tab: { tabType: TabType.AGENT, tabId: 'retired' },
          kind: LayoutTabChangeKind.CLOSED,
          before: { workspaceId: 'ws-1', tileId: 'root-1', workerId: 'w-1' },
          replacementTab: { tabType: TabType.AGENT, tabId: 'successor' },
        }],
      })
      expect(runtime.applySyncDelta(delta)).toEqual(delta.tabReplacements)
      expect(runtime.liveLayoutState()?.tabs).toHaveProperty('successor')
      expect(runtime.liveLayoutState()?.tabs).not.toHaveProperty('retired')
      expect(runtime.applySyncDelta(delta)).toEqual([])
      dispose()
    })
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

  it('tracks pending tile placement via awaitPlacement and clears it once authoritative snapshot confirms the tile', async () => {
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
              value: create(LayoutCommandCommittedSchema, {
                rev: 2n,
                previousLayoutRev: 1n,
                effects: create(LayoutEffectsSchema, { destinationTileId: 'tile-a' }),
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
          case: 'splitTile',
          value: create(SplitTileCommandSchema, {
            tileId: 'root-1',
            direction: SplitDirection.VERTICAL,
            childAId: 'tile-a',
            childBId: 'tile-b',
          }),
        },
      }))
      const placement = bridge.awaitPlacement('ws-1', 'tile-b')
      expect(placement).toBeDefined()
      await expect(placement).resolves.toBe(2n)
      expect(bridge.awaitPlacement('ws-1', 'tile-b')).toBeUndefined()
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
    }))).toBe('This action is unavailable in Archived.')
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
      const placementP = bridge.awaitPlacement('ws-1', 'child-b')
      expect(placementP).toBeDefined()

      let barrierResolved = false
      const barrierP = placementP!.then((rev) => {
        barrierResolved = true
        return rev
      })
      await flushMicrotasks()
      expect(barrierResolved).toBe(false)

      const sentReq = executeLayoutCommands.mock.calls[0]![0]!
      const sentSeq = sentReq.commands[0]!.clientSeq
      expect(Number(sentSeq)).toBeGreaterThan(50)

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
              value: create(LayoutCommandCommittedSchema, { rev: 11n, previousLayoutRev: 10n, effects: { destinationTileId: 'child-a' } }),
            },
          }),
        ],
      }))
      await commitP
      await expect(barrierP).resolves.toBe(11n)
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
      expect(bridge.awaitPlacement('ws-1', 'bad-b')).toBeUndefined()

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

describe('useLayoutRuntime bridge enqueue and reload safety', () => {
  it('forwards caller onAllocated callback from bridge.enqueue', () => {
    createRoot((dispose) => {
      const [account] = createSignal<StorageAccount | null>(ACCOUNT)
      const runtime = useLayoutRuntime({
        storageAccount: account,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => 'ws-1',
        client: { executeLayoutCommands: vi.fn(async () => new Promise(() => {})) } as never,
      })
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
        userId: USER_ID,
        rev: 1n,
        layout: makeSnapshot({ rev: 1n }),
      }))
      const bridge = getLayoutBridge()!
      const allocated = vi.fn()
      const seq = bridge.enqueue(create(LayoutCommandSchema, {
        kind: {
          case: 'updateSplitRatios',
          value: create(UpdateSplitRatiosCommandSchema, { nodeId: 'root-1', ratios: [0.5, 0.5] }),
        },
      }), { idempotencyKey: 'enq-key-1', onAllocated: allocated })
      expect(allocated).toHaveBeenCalledExactlyOnceWith(seq, 'enq-key-1')
      dispose()
    })
  })

  it('refuses keepalive resend on pagehide for guarded setTabPinned and guarded close commands', async () => {
    const guardedCommands = [
      create(LayoutCommandSchema, {
        kind: {
          case: 'setTabPinned',
          value: create(SetTabPinnedCommandSchema, {
            tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'tab-1' }),
            pinned: true,
            expectedWorkspaceId: 'ws-1',
          }),
        },
      }),
      create(LayoutCommandSchema, {
        kind: {
          case: 'closeTile',
          value: create(CloseTileCommandSchema, {
            tileId: 'root-1',
            enforceExpectedPhysicalTabs: true,
          }),
        },
      }),
      create(LayoutCommandSchema, {
        kind: {
          case: 'closeFloatingWindow',
          value: create(CloseFloatingWindowCommandSchema, {
            windowId: 'fw-1',
            mode: {
              case: 'closeTabs',
              value: {
                tabGuards: [create(TabCloseGuardSchema, { tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'tab-1' }) })],
              },
            },
          }),
        },
      }),
      create(LayoutCommandSchema, {
        kind: {
          case: 'replaceGridWithLeaf',
          value: create(ReplaceGridWithLeafCommandSchema, {
            gridNodeId: 'grid-1',
            tabGuards: [create(TabCloseGuardSchema, { tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'tab-1' }) })],
          }),
        },
      }),
      create(LayoutCommandSchema, {
        kind: {
          case: 'closeTabs',
          value: create(CloseTabsCommandSchema, {
            tabs: [create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'tab-1' })],
            guards: [create(TabCloseGuardSchema, { tab: create(TabIdentSchema, { tabType: TabType.AGENT, tabId: 'tab-1' }) })],
          }),
        },
      }),
    ]

    for (const cmd of guardedCommands) {
      createRoot((dispose) => {
        const unloadCalls: ExecuteLayoutCommandsRequest[] = []
        const [account] = createSignal<StorageAccount | null>(ACCOUNT)
        const runtime = useLayoutRuntime({
          storageAccount: account,
          onAccountEnd: () => () => {},
          getWorkspaceId: () => 'ws-1',
          client: { executeLayoutCommands: vi.fn(async () => new Promise(() => {})) } as never,
          unloadClient: {
            executeLayoutCommands: vi.fn(async (req: ExecuteLayoutCommandsRequest) => {
              unloadCalls.push(req)
              return create(ExecuteLayoutCommandsResponseSchema, { rev: 2n, ackedClientSeq: 0n, results: [] })
            }),
          } as never,
        })
        runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, {
          userId: USER_ID,
          rev: 1n,
          layout: makeSnapshot({ rev: 1n }),
        }))
        const bridge = getLayoutBridge()!
        bridge.enqueue(cmd)
        window.dispatchEvent(new Event('pagehide'))
        expect(unloadCalls, `expected ${cmd.kind.case} to skip keepalive unload`).toEqual([])
        dispose()
      })
    }
  })
})
