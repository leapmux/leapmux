import type { LayoutState } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { InspectTabsCloseResponseSchema, InspectWorktreeRemovalResponseSchema, RemoveReviewedWorktreeResponseSchema, ReviewedWorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandCommittedSchema, LayoutStateSnapshotSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { deferred, settle } from '~/test-support/async'
import { withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { useWorktreeCloseReview } from './useWorktreeCloseReview'

function snapshotFromLayoutState(state: LayoutState | null | undefined) {
  if (!state)
    return undefined
  return create(LayoutStateSnapshotSchema, {
    userId: state.userId,
    rev: state.rev,
    workspaces: Object.values(state.workspaces).map(ws => ({
      workspaceId: ws.workspaceId,
      rootNodeId: ws.rootNodeId,
      pins: (ws.pins ?? []).map(p => ({ pinId: p.pinId, workerId: p.workerId })),
    })),
    nodes: Object.values(state.nodes).map(n => ({
      nodeId: n.nodeId,
      workspaceId: n.workspaceId,
      kind: n.kind,
      parentId: n.parentId,
      position: n.position,
      direction: n.direction ?? 0,
      ratios: [...n.ratios],
      gridRows: n.gridRows,
      gridCols: n.gridCols,
      rowRatios: [...n.rowRatios],
      colRatios: [...n.colRatios],
    })),
    floatingWindows: Object.values(state.floatingWindows).map(fw => ({
      windowId: fw.windowId,
      workspaceId: fw.workspaceId,
      rootNodeId: fw.rootNodeId,
      x: fw.x,
      y: fw.y,
      width: fw.width,
      height: fw.height,
      opacity: fw.opacity,
    })),
    tabs: Object.values(state.tabs).map(t => ({
      tab: { tabType: t.tabType, tabId: t.tabId },
      workspaceId: t.workspaceId,
      tileId: t.tileId,
      workerId: t.workerId,
      position: t.position,
      pinned: t.pinned,
      parentTabId: t.parentTabId,
      parentRev: t.parentRev,
      nativeRootAgentId: t.nativeRootAgentId,
      attentionMode: t.attentionMode,
      ...(t.displayMode !== undefined
        ? { displayMode: t.displayMode }
        : {}),
      ...(t.fileViewMode !== undefined
        ? { fileViewMode: t.fileViewMode }
        : {}),
      ...(t.fileDiffBase !== undefined
        ? { fileDiffBase: t.fileDiffBase }
        : {}),
      ...(t.artifactViewMode !== undefined
        ? { artifactViewMode: t.artifactViewMode }
        : {}),
    })),
  })
}

vi.mock('~/api/clients', () => ({
  layoutClient: {
    getLayoutSnapshot: async () => ({
      snapshot: snapshotFromLayoutState(getLayoutBridge()?.speculativeState()),
    }),
  },
}))
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    inspectTabsClose: vi.fn(),
    inspectWorktreeRemoval: vi.fn(),
    removeReviewedWorktree: vi.fn(),
  },
}))

describe('reviewed worktree removal', () => {
  it('keeps a secondary reference out of a direct close', () => withTestLayoutBridge(async (harness) => {
    const publisher = createCanonicalTabPublisher(harness)
    publisher.publish(TabType.AGENT, 'primary', { workerId: 'worker' })
    publisher.publish(TabType.AGENT, 'extra', { workerId: 'worker' })
    const stores = createTestTabStores(harness.workspaceId)
    const closeTabWithAction = vi.fn()
    const actions = useWorktreeCloseReview({
      ...stores,
      closeTabWithAction,
      retireAgentTabLocally: vi.fn(),
      ownerWorkspaceFor: vi.fn(),
      migrateFocusAfterTabClose: vi.fn(),
    })
    const reviewed = actions.captureWorktreeTabReview([
      stores.view.getAgentTab('primary')!,
    ])
    harness.onCommit = async () => ({
      kind: 'committed',
      value: create(LayoutCommandCommittedSchema, {}),
    })
    vi.mocked(workerGit.inspectWorktreeRemoval).mockResolvedValue(create(InspectWorktreeRemovalResponseSchema, {
      liveTabs: [
        { tabId: 'primary', tabType: TabType.AGENT },
      ],
      blockedReason: 'additional directory',
    }))
    expect(await actions.closeWorktreeTabsKeeping('worker', '/work', reviewed)).toBe(true)
    expect(closeTabWithAction).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'primary' }), expect.anything(), true)
  }))

  it.each([false, true])('reports all Hub targets when another agent uses the checkout after proof, force=%s', force => withTestLayoutBridge(async (harness) => {
    vi.clearAllMocks()
    const publisher = createCanonicalTabPublisher(harness)
    publisher.publish(TabType.AGENT, 'primary', { workerId: 'worker' })
    publisher.publish(TabType.TERMINAL, 'child', { workerId: 'other', parentTabId: 'primary' })
    const stores = createTestTabStores(harness.workspaceId)
    const actions = useWorktreeCloseReview({
      ...stores,
      closeTabWithAction: vi.fn(),
      retireAgentTabLocally: vi.fn(),
      ownerWorkspaceFor: vi.fn(),
      migrateFocusAfterTabClose: vi.fn(),
    })
    const reviewed = actions.captureWorktreeTabReview([
      stores.view.getAgentTab('primary')!,
    ])
    const held = deferred<void>()
    const entered = deferred<void>()
    harness.onCommit = async () => {
      entered.resolve()
      await held.promise
      return {
        kind: 'committed',
        value: create(LayoutCommandCommittedSchema, {}),
      }
    }
    const direct = [
      { tabId: 'primary', tabType: TabType.AGENT },
    ]
    vi.mocked(workerGit.inspectWorktreeRemoval).mockResolvedValue(create(InspectWorktreeRemovalResponseSchema, { liveTabs: direct }))
    vi.mocked(workerGit.inspectTabsClose).mockImplementation(async worker => create(InspectTabsCloseResponseSchema, {
      checkouts: worker === 'worker'
        ? [
            { checkoutPath: '/work', tabs: direct },
          ]
        : [],
    }))
    vi.mocked(workerGit.removeReviewedWorktree).mockResolvedValue(create(RemoveReviewedWorktreeResponseSchema, { outcome: ReviewedWorktreeRemovalOutcome.REFUSED, errorHint: 'additional directory' }))
    const result = actions.closeReviewedWorktree({
      workerId: 'worker',
      path: '/work',
      selectionId: 'proof',
      force,
      reviewed,
    })
    await Promise.race([
      entered.promise,
      result.then(() => { throw new Error('did not reach the Hub') }),
    ])
    expect(workerGit.removeReviewedWorktree).not.toHaveBeenCalled()
    publisher.publish(TabType.AGENT, 'new-agent', { workerId: 'worker' })
    held.resolve()
    expect(await result).toBe(true)
    await settle()
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('The Hub confirmed a close request for 2 tabs.')
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith(expect.stringMatching(/AGENT primary.*TERMINAL child.*refused.*additional directory/s))
    expect(workerGit.removeReviewedWorktree).toHaveBeenCalledWith('worker', expect.objectContaining({
      closingTabs: [
        expect.objectContaining(direct[0]!),
      ],
    }), expect.anything())
    expect(stores.view.getAgentTab('new-agent')).toBeDefined()
  }))
})
