import type { ExecuteLayoutCommandsRequest, ExecuteLayoutCommandsResponse } from '~/generated/proto/leapmux/v1/layout_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent } from '~/api/workerRpc'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ExecuteLayoutCommandsResponseSchema, LayoutCommandRejectionReason, LayoutStateSnapshotSchema, NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { UserSyncBootstrapSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { resetBrowserStorageForTests, setStorageAccountForTests, storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { getLayoutBridge, layoutStateFromSnapshot, projectLayoutCommand, setLayoutBridge } from '~/lib/layout'
import { deserializeDraftTabs, serializeDraftTabs } from '~/stores/draftTabs.persistence'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createLayoutStore } from '~/stores/layout.store'
import { submitLayout } from '~/stores/layoutOps'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { buildCloseTileCommand } from '~/stores/tileOps'
import { deferred, settle } from '~/test-support/async'
import { createTestTabStores } from '~/test-support/tabStores'
import { useCrossWorkspaceMove } from './useCrossWorkspaceMove'
import { useLayoutRuntime } from './useLayoutRuntime'
import { useTabCreation } from './useTabCreation'

const owner = 'layout-gesture-user'
const workspace = 'source'
const target = 'destination'

vi.mock('~/components/common/Toast', () => ({ showWarnToast: vi.fn() }))

function setup(withLinks = false) {
  const [account, setAccount] = createSignal<StorageAccount | null>(storageAccountFor(TEST_HUB, owner))
  const [activeWorkspace, setActiveWorkspace] = createSignal<string>(workspace)
  const requests: { request: ExecuteLayoutCommandsRequest, reply: ReturnType<typeof deferred<ExecuteLayoutCommandsResponse>> }[] = []
  const client = {
    executeLayoutCommands(request: ExecuteLayoutCommandsRequest) {
      const reply = deferred<ExecuteLayoutCommandsResponse>()
      requests.push({ request, reply })
      return reply.promise
    },
  } as never
  const runtime = useLayoutRuntime({ storageAccount: account, onAccountEnd: () => () => {}, getWorkspaceId: activeWorkspace, client, unloadClient: client, reconnect: async () => {} })
  const initial = layoutStateFromSnapshot(create(LayoutStateSnapshotSchema, {
    userId: owner,
    rev: 20n,
    workspaces: [{ workspaceId: workspace, rootNodeId: 'root' }, { workspaceId: target, rootNodeId: 'target' }],
    nodes: [
      { nodeId: 'root', workspaceId: workspace, kind: NodeKind.SPLIT, direction: SplitDirection.HORIZONTAL, ratios: [0.5, 0.5] },
      { nodeId: 'left', workspaceId: workspace, parentId: 'root', position: '0', kind: NodeKind.LEAF },
      { nodeId: 'right', workspaceId: workspace, parentId: 'root', position: '1', kind: NodeKind.LEAF },
      { nodeId: 'target', workspaceId: target, kind: NodeKind.LEAF },
    ],
    tabs: [
      { tab: { tabId: 'parent', tabType: TabType.AGENT }, workspaceId: workspace, tileId: 'right', workerId: 'worker', position: 'n' },
      ...(withLinks
        ? ['child-one', 'child-two'].map((tabId, index) => ({
            tab: { tabId, tabType: TabType.AGENT },
            workspaceId: workspace,
            tileId: 'right',
            workerId: 'worker',
            parentTabId: 'parent',
            position: ['f', 't'][index]!,
          }))
        : []),
    ],
  }))
  const push = (state: typeof initial, ack = 0n) => runtime.applySyncBootstrap(
    create(UserSyncBootstrapSchema, { userId: owner, ackedClientSeqs: { layout: ack } }),
    { id: 'B'.repeat(48), state },
  )
  push(initial)
  const bridge = getLayoutBridge()!
  const stores = createTestTabStores(workspace)
  const drafts = createDraftTabStore({ placement: stores.layoutStore.placement })
  const layoutStore = createLayoutStore({ placement: stores.layoutStore.placement, drafts, getWorkspaceId: activeWorkspace, projection: stores.projection })
  return { ...stores, layoutStore, drafts, bridge, initial, push, requests, setAccount, activeWorkspace, setActiveWorkspace }
}

beforeEach(async () => {
  await resetBrowserStorageForTests()
  setStorageAccountForTests(owner)
})

afterEach(() => {
  setLayoutBridge(null)
  vi.restoreAllMocks()
})

describe('layout gestures with the layout runtime', () => {
  it.each(['commit', 'refusal'] as const)('uses the correlated promotion for a launch after %s', outcome => createRoot(async (dispose) => {
    try {
      const h = setup()
      const draft = h.drafts.openDraft({ workspaceId: workspace, tileId: 'right' })
      h.drafts.edit(draft.id, { prompt: 'Original draft' })
      const promotions = new Map<string, string>()
      const command = buildCloseTileCommand(h.initial, 'left', { promoted: promotions, expectedWorkspaceId: workspace, close: { enforceExpectedPhysicalTabs: true } })
      const projected = projectLayoutCommand(h.initial, command)
      submitLayout(h.bridge, command, h.layoutStore.placement, promotions, { drafts: h.drafts })
      expect(h.drafts.effectiveTileId(draft)).toBe('root')
      const { clientSeq, idempotencyKey } = h.requests[0]!.request.commands[0]!
      const rev = 29n
      if (outcome === 'commit')
        h.push({ ...projected.state, rev }, clientSeq)
      h.drafts.edit(draft.id, { prompt: 'Edit during confirmation' })
      const persisted = serializeDraftTabs(h.drafts)
      const reloaded = createDraftTabStore()
      reloaded.hydratePersisted(deserializeDraftTabs(JSON.parse(JSON.stringify(persisted))))
      expect(persisted.selected).toEqual({ right: draft.id })
      expect(reloaded.get(draft.id)).toMatchObject({ tileId: 'right', forms: { agent: { prompt: 'Edit during confirmation' } } })

      const coordinator = useTabCreation({
        ...h,
        userId: () => owner,
        state: h.bridge.speculativeState,
        activeWorkspaceId: h.activeWorkspace,
        repoGitStore: createRepoGitStore(),
        settingsPendingAxes: () => new Set(),
        selectWorkspace: h.setActiveWorkspace,
        focusEditor: vi.fn(),
      })
      const open = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new ConnectError('Stop after inspecting the request', Code.InvalidArgument))
      const onError = vi.fn()
      const launch = coordinator.openAgent({
        workerId: 'worker',
        workspaceId: workspace,
        retryKey: draft.id,
        onError,
        request: { launch: { workingDir: '/repo', agentProvider: AgentProvider.CLAUDE_CODE } },
        draftOrigin: h.drafts.originFor(draft),
      })
      await settle()
      expect(open).not.toHaveBeenCalled()
      h.requests[0]!.reply.resolve(create(ExecuteLayoutCommandsResponseSchema, {
        ackedClientSeq: clientSeq,
        rev: outcome === 'commit' ? rev : h.initial.rev,
        results: [{ clientSeq, idempotencyKey, outcome: outcome === 'commit'
          ? { case: 'committed', value: { rev, previousLayoutRev: h.initial.rev, effects: projected.effects! } }
          : { case: 'rejected', value: { reason: LayoutCommandRejectionReason.NOT_FOUND } } }],
      }))
      expect(await launch).toBe(false)
      if (outcome === 'commit') {
        expect(open).toHaveBeenCalledOnce()
        expect(open.mock.calls[0]?.[1].creation?.placement).toMatchObject({
          destination: { case: 'tileId', value: 'root' },
          expectedLeafRev: rev,
        })
      }
      else {
        expect(open).not.toHaveBeenCalled()
        expect(onError).toHaveBeenCalledOnce()
        expect(h.drafts.selected('right')?.id).toBe(draft.id)
      }
      expect(h.drafts.get(draft.id)?.tileId).toBe(outcome === 'commit' ? 'root' : 'right')
    }
    finally {
      dispose()
    }
  }))

  it.each([0, 2].flatMap(count => (['committed', 'rejected', 'unknown', 'account switch'] as const).map(outcome => ({ count, outcome }))))('correlates transfer notice with $outcome and $count reported links', ({ count, outcome }) => createRoot(async (dispose) => {
    try {
      // Make prediction and receipt counts differ to distinguish their sources.
      const h = setup(count === 0)
      const announceDetachedLinks = vi.fn()
      const { move } = useCrossWorkspaceMove({
        ...h,
        getActiveWorkspaceId: h.activeWorkspace,
        focusTile: h.layoutStore.setFocusedTile,
        announceDetachedLinks,
      })
      move(target, `${TabType.AGENT}:parent`, workspace)
      expect(h.view.getAgentTab('parent')?.workspaceId).toBe(target)
      expect(announceDetachedLinks).not.toHaveBeenCalled()
      h.requests[0]!.reply.reject(new ConnectError('The connection lost the first response', Code.Unavailable))
      await settle()
      expect(h.requests).toHaveLength(2)
      expect(h.requests[1]!.request).toEqual(h.requests[0]!.request)
      expect(announceDetachedLinks).not.toHaveBeenCalled()
      const { command, clientSeq, idempotencyKey } = h.requests[1]!.request.commands[0]!
      const projected = projectLayoutCommand(h.initial, command!)
      if (outcome === 'account switch')
        h.setAccount(null)
      if (outcome === 'unknown') {
        h.requests[1]!.reply.reject(new ConnectError('The connection also lost the retry response', Code.Unavailable))
      }
      else {
        h.requests[1]!.reply.resolve(create(ExecuteLayoutCommandsResponseSchema, {
          ackedClientSeq: clientSeq,
          rev: 21n,
          results: [{ clientSeq, idempotencyKey, outcome: outcome === 'rejected'
            ? { case: 'rejected', value: { reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE } }
            : { case: 'committed', value: { rev: 21n, previousLayoutRev: h.initial.rev, effects: projected.effects!, detachedLinkCount: count } } }],
        }))
      }
      await settle()
      expect(h.requests).toHaveLength(2)
      expect(announceDetachedLinks.mock.calls).toEqual(outcome === 'committed' ? [[count]] : [])
    }
    finally {
      dispose()
    }
  }))
})
