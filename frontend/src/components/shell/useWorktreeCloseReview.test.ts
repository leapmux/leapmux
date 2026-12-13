import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { InspectTabsCloseResponseSchema, InspectWorktreeRemovalResponseSchema, RemoveReviewedWorktreeResponseSchema, ReviewedWorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/git_pb'
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { deferred, settle } from '~/test-support/async'
import { withTestBridge } from '~/test-support/crdtBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { useWorktreeCloseReview } from './useWorktreeCloseReview'

vi.mock('~/api/clients', () => ({
  userCRDTClient: {
    getMaterialized: async () => ({
      state: getCRDTBridge()?.speculativeState(),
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
  it('keeps a secondary reference out of a direct close', () => withTestBridge(async (harness) => {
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
    getCRDTBridge()!.commit = async () => ({ kind: 'committed' })
    vi.mocked(workerGit.inspectWorktreeRemoval).mockResolvedValue(create(InspectWorktreeRemovalResponseSchema, {
      liveTabs: [
        { tabId: 'primary', tabType: TabType.AGENT },
      ],
      blockedReason: 'additional directory',
    }))
    expect(await actions.closeWorktreeTabsKeeping('worker', '/work', reviewed)).toBe(true)
    expect(closeTabWithAction).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'primary' }), expect.anything(), true)
  }))

  it.each([false, true])('reports all Hub targets when another agent uses the checkout after proof, force=%s', force => withTestBridge(async (harness) => {
    vi.clearAllMocks()
    const bridge = getCRDTBridge()!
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
    bridge.commit = async () => {
      entered.resolve()
      await held.promise
      return { kind: 'committed' }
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
