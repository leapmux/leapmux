import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { InspectTabsCloseResponseSchema, InspectWorktreeRemovalResponseSchema, RemoveReviewedWorktreeResponseSchema, ReviewedWorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandCommittedSchema, LayoutCommandRejectedSchema, LayoutCommandRejectionReason } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { emitSetTabPinned } from '~/stores/tabOps'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { snapshotFromLayoutState } from '~/test-support/layoutState'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { useWorktreeCloseReview } from './useWorktreeCloseReview'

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

  describe('a pin that changes while the review is open', () => {
    const setup = (harness: Parameters<Parameters<typeof withTestLayoutBridge>[0]>[0], pinned: boolean) => {
      vi.clearAllMocks()
      addTestTab({ type: TabType.AGENT, id: 'primary', tileId: harness.rootTileId, workerId: 'worker', pinned })
      const stores = createTestTabStores(harness.workspaceId)
      const actions = useWorktreeCloseReview({
        ...stores,
        closeTabWithAction: vi.fn(),
        retireAgentTabLocally: vi.fn(),
        ownerWorkspaceFor: vi.fn(),
        migrateFocusAfterTabClose: vi.fn(),
      })
      const direct = [{ tabId: 'primary', tabType: TabType.AGENT }]
      vi.mocked(workerGit.inspectWorktreeRemoval).mockResolvedValue(create(InspectWorktreeRemovalResponseSchema, { liveTabs: direct }))
      vi.mocked(workerGit.inspectTabsClose).mockResolvedValue(create(InspectTabsCloseResponseSchema, {
        checkouts: [{ checkoutPath: '/work', tabs: direct }],
      }))
      return { actions, reviewed: actions.captureWorktreeTabReview([stores.view.getAgentTab('primary')!]) }
    }

    it('closes the tabs after an unpin without a second review', () => withTestLayoutBridge(async (harness) => {
      const { actions, reviewed } = setup(harness, true)
      emitSetTabPinned(TabType.AGENT, 'primary', false)
      const onCommit = vi.fn(async () => ({ kind: 'committed' as const, value: create(LayoutCommandCommittedSchema, {}) }))
      harness.onCommit = onCommit
      expect(await actions.closeWorktreeTabsKeeping('worker', '/work', reviewed)).toBe(true)
      expect(onCommit).toHaveBeenCalledOnce()
    }))

    it.each(['keep', 'delete'])('refreshes the review when the Hub refuses a new pin, action=%s', action => withTestLayoutBridge(async (harness) => {
      const { actions, reviewed } = setup(harness, false)
      harness.onCommit = async () => {
        addTestTab({ type: TabType.AGENT, id: 'primary', tileId: harness.rootTileId, workerId: 'worker', pinned: true })
        return {
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.TAB_PINNED, message: 'pinned' }),
        }
      }
      const onRefresh = vi.fn()
      expect(await (action === 'keep'
        ? actions.closeWorktreeTabsKeeping('worker', '/work', reviewed, onRefresh)
        : actions.closeReviewedWorktree({ workerId: 'worker', path: '/work', selectionId: 'proof', reviewed, onRefresh }))).toBe(false)
      expect(onRefresh).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        tabs: [expect.objectContaining({ id: 'primary', pinned: true })],
      }))
      expect(showWarnToast).not.toHaveBeenCalled()
    }))
  })
})
