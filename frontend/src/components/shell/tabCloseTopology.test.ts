import type { MessageInitShape } from '@bufbuild/protobuf'
import type { CloseTabTreeReview } from './CloseTabTreeDialog'
import type { LayoutTab } from '~/lib/layout'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { BranchGitStateSchema, LastTabCloseTarget, RemoveReviewedWorktreeResponseSchema, ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition, TabCloseCheckoutReviewSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandCommittedSchema, LayoutCommandRejectedSchema, LayoutCommandRejectionReason } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { makeLayoutTab } from '~/test-support/layoutState'
import { createTestTabStores } from '~/test-support/tabStores'
import { closeTopologyFingerprint, commitTabTopology, reportCloseRequest, sameCheckoutReview, startCheckoutRemoval, tabParticipatesInCheckoutClose, topologyTabs } from './tabCloseTopology'

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    removeReviewedWorktree: vi.fn(),
  },
}))

const mockShowInfoToast = vi.hoisted(() => vi.fn())
const mockShowWarnToast = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: mockShowInfoToast,
  showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
}))

describe('tabParticipatesInCheckoutClose', () => {
  it('excludes non-Git viewer tabs that own no checkout while keeping all other tab types', () => {
    for (const type of [
      TabType.ARTIFACT,
      TabType.ARTIFACT_GROUP,
      TabType.ARTIFACTS,
      TabType.IMAGE,
      TabType.USAGE,
      TabType.SIDE_CHATS,
    ])
      expect(tabParticipatesInCheckoutClose(type), TabType[type]).toBe(false)
    for (const type of [
      TabType.UNSPECIFIED,
      TabType.AGENT,
      TabType.TERMINAL,
      TabType.BROWSER,
      TabType.FILE,
      99 as TabType,
    ])
      expect(tabParticipatesInCheckoutClose(type), TabType[type]).toBe(true)
  })
})

describe('commitTabTopology', () => {
  // The user answered before this. After the Hub removed a tab, its Worker always ends the session.
  it('closes a Computer tab without a question to its Worker', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ rootTileId: 'tile-1' })
        const stores = createTestTabStores(harness.workspaceId)
        const commit = vi.fn(async () => ({ kind: 'committed' as const, value: create(LayoutCommandCommittedSchema, {}) }))
        harness.onCommit = commit
        const ordinary = [makeLayoutTab({ tabType: TabType.COMPUTER, tabId: 'computer-1', workerId: 'worker-1', tileId: 'tile-1', workspaceId: harness.workspaceId })]
        const closeTabWithAction = vi.fn(async () => undefined)
        const outcome = await commitTabTopology({
          view: stores.view,
          layoutStore: stores.layoutStore,
          retireAgentTabLocally: vi.fn(),
          ownerWorkspaceFor: () => harness.workspaceId,
          migrateFocusAfterTabClose: vi.fn(),
          closeTabWithAction,
        }, { ordinary, native: [], guards: [] }, [{ type: TabType.COMPUTER, id: 'computer-1', workspaceId: harness.workspaceId, tileId: 'tile-1', workerId: 'worker-1' }])
        expect(outcome.status).toBe('committed')
        expect(commit).toHaveBeenCalledOnce()
        expect(closeTabWithAction).toHaveBeenCalledOnce()
      }
      finally {
        dispose()
      }
    })
  })

  // The local cleanup of a native view runs after the Hub committed the close.
  // Nothing awaits its promise but the caller that reads `results`, so a throw
  // there must become the warning that an ordinary close's failure shows, not
  // an unhandled rejection.
  it('warns, and resolves undefined, when the local cleanup of a native view throws', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ rootTileId: 'tile-1' })
        const stores = createTestTabStores(harness.workspaceId)
        harness.onCommit = vi.fn(async () => ({
          kind: 'committed' as const,
          value: create(LayoutCommandCommittedSchema, {}),
        }))
        const failure = new Error('the agent store is gone')
        const tab = {
          type: TabType.AGENT,
          id: 'native-1',
          workspaceId: harness.workspaceId,
          tileId: 'tile-1',
          title: 'Native view',
        } as Tab
        const makeNativeRecord = (tabId: string) => makeLayoutTab({
          tabId,
          workspaceId: harness.workspaceId,
          tileId: 'tile-1',
          position: 'a',
          parentRev: 0n,
        })
        const unhandled = vi.fn()
        process.on('unhandledRejection', unhandled)
        try {
          const outcome = await commitTabTopology({
            view: stores.view,
            layoutStore: stores.layoutStore,
            retireAgentTabLocally: () => {
              throw failure
            },
            ownerWorkspaceFor: () => harness.workspaceId,
            migrateFocusAfterTabClose: vi.fn(),
            closeTabWithAction: vi.fn(),
          }, {
            ordinary: [],
            native: [
              makeNativeRecord('native-1'),
              makeNativeRecord('hidden'),
            ],
            guards: [],
          }, [tab])

          expect(outcome.status).toBe('committed')
          if (outcome.status !== 'committed')
            return
          expect(outcome.closeTargets).toEqual([
            { tabId: 'native-1', tabType: TabType.AGENT, label: 'Native view' },
            { tabId: 'hidden', tabType: TabType.AGENT, label: '' },
          ])
          reportCloseRequest({ ...outcome, closeTargets: [] })
          reportCloseRequest({
            ...outcome,
            isCurrent: () => false,
          })
          expect(mockShowInfoToast).not.toHaveBeenCalled()
          reportCloseRequest(outcome)
          expect(mockShowInfoToast).toHaveBeenCalledExactlyOnceWith('The Hub confirmed a close request for 2 tabs.')
          await expect(outcome.results.get('native-1')).resolves.toBeUndefined()
          expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Closed Native view, but cleanup could not finish.', failure)
          await new Promise(resolve => setTimeout(resolve, 0))
          expect(unhandled).not.toHaveBeenCalled()
        }
        finally {
          process.off('unhandledRejection', unhandled)
          harness.dispose()
        }
      }
      finally {
        dispose()
      }
    })
  })

  it('prefers fresh Hub record.pinned in topologyTabs, keeps pins out of the fingerprint, and reports TAB_PINNED as stale', async () => {
    await createRoot(async (dispose) => {
      const harness = installTestLayoutBridge({ workspaceId: 'ws-1', rootTileId: 'tile-1' })
      try {
        addTestTab({ type: TabType.AGENT, id: 'a-1', tileId: 'tile-1', position: 'a', workerId: 'w-1', pinned: false })
        const stores = createTestTabStores(harness.workspaceId)
        expect(stores.view.getById(TabType.AGENT, 'a-1')?.pinned).toBe(false)

        const freshRecord: LayoutTab = {
          ...harness.confirmedState.tabs['a-1']!,
          pinned: true,
        }
        const freshState = {
          ...harness.confirmedState,
          tabs: { 'a-1': freshRecord },
        }
        const pinnedTopology = { ordinary: [freshRecord], native: [], guards: [] }
        const unpinnedTopology = { ordinary: [{ ...freshRecord, pinned: false }], native: [], guards: [] }

        // topologyTabs overlays fresh Hub pinned: true onto stale local view pinned: false.
        const tabs = topologyTabs(stores.view, pinnedTopology, freshState)
        expect(tabs).toHaveLength(1)
        expect(tabs[0]?.pinned).toBe(true)

        // An unpin after the review changes nothing that the user confirmed.
        const native = { ...freshRecord, tabId: 'n-1', nativeRootAgentId: 'a-1' }
        expect(closeTopologyFingerprint({ ...pinnedTopology, native: [native] }))
          .toBe(closeTopologyFingerprint({ ...unpinnedTopology, native: [{ ...native, pinned: false }] }))

        // The review was made before the pin, so it is out of date.
        harness.onCommit = vi.fn(async () => ({
          kind: 'rejected' as const,
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.TAB_PINNED,
            message: 'cannot close 1 pinned tab',
          }),
        }))
        const outcome = await commitTabTopology({
          view: stores.view,
          layoutStore: stores.layoutStore,
          retireAgentTabLocally: vi.fn(),
          ownerWorkspaceFor: () => null,
          migrateFocusAfterTabClose: vi.fn(),
          closeTabWithAction: vi.fn(),
        }, unpinnedTopology, tabs)
        expect(outcome.status).toBe('stale')
      }
      finally {
        harness.dispose()
        dispose()
      }
    })
  })
})

describe('startCheckoutRemoval', () => {
  it.each([
    'confirmed',
    'refused',
    'uncertain',
    'disconnected',
    'changed account',
    'no tabs',
  ])('reports only established facts on %s', async (scenario) => {
    vi.clearAllMocks()
    const response = create(RemoveReviewedWorktreeResponseSchema, {
      outcome: scenario === 'confirmed'
        ? ReviewedWorktreeRemovalOutcome.CONFIRMED
        : scenario === 'refused'
          ? ReviewedWorktreeRemovalOutcome.REFUSED
          : ReviewedWorktreeRemovalOutcome.UNCERTAIN,
      errorHint: scenario === 'refused'
        ? 'another checkout user'
        : 'no receipt',
    })
    const waiting = deferred<typeof response>()
    vi.mocked(workerGit.removeReviewedWorktree).mockReturnValueOnce(waiting.promise)
    let current = true
    const targets = scenario === 'no tabs'
      ? []
      : [
          { tabType: TabType.AGENT, tabId: 'one', label: 'Shared' },
          { tabType: TabType.AGENT, tabId: 'two', label: 'Shared' },
          { tabType: TabType.AGENT, tabId: 'absent', label: '' },
        ]
    const onCheckoutRemoved = vi.fn()
    startCheckoutRemoval('worker', '/work', 'selection', [], false, {
      closeTargets: targets,
      isCurrent: () => current,
      onCheckoutRemoved,
    })
    expect(onCheckoutRemoved).not.toHaveBeenCalled()
    expect(mockShowInfoToast).not.toHaveBeenCalled()
    if (scenario === 'changed account')
      current = false
    if (scenario === 'disconnected')
      waiting.reject(new Error('transport'))
    else waiting.resolve(response)
    await settle()
    if (scenario === 'confirmed') {
      expect(onCheckoutRemoved).toHaveBeenCalledExactlyOnceWith('worker', '/work')
      expect(mockShowInfoToast).toHaveBeenCalledExactlyOnceWith('Deleted worktree /work.')
      expect(mockShowWarnToast).not.toHaveBeenCalled()
      return
    }
    expect(onCheckoutRemoved).not.toHaveBeenCalled()
    expect(mockShowInfoToast).not.toHaveBeenCalled()
    if (!current) {
      expect(mockShowWarnToast).not.toHaveBeenCalled()
      return
    }
    const outcome = scenario === 'refused'
      ? 'The Worker refused to remove /work. another checkout user'
      : scenario === 'disconnected'
        ? 'The Worker could not confirm removal of /work.'
        : 'The Worker could not confirm removal of /work. no receipt'
    const prefix = scenario === 'no tabs'
      ? ''
      : 'The Hub confirmed a close request for AGENT one (Shared), AGENT two (Shared), AGENT absent. '
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(prefix + outcome)
  })
})

describe('topologyTabs', () => {
  it('projects record.attentionMode from the layout snapshot onto both known and snapshot-only tabs', () => {
    createRoot((dispose) => {
      const harness = installTestLayoutBridge({ rootTileId: 'tile-1' })
      try {
        const stores = createTestTabStores(harness.workspaceId)
        addTestTab({
          type: TabType.AGENT,
          id: 'known-tab',
          tileId: 'tile-1',
          workerId: 'w-1',
          attentionMode: TabAttentionMode.NORMAL,
        })
        const knownRecord: LayoutTab = {
          ...harness.confirmedState.tabs['known-tab']!,
          attentionMode: TabAttentionMode.DELEGATED,
        }
        const snapshotOnlyRecord: LayoutTab = {
          tabId: 'snapshot-only',
          tabType: TabType.TERMINAL,
          workspaceId: harness.workspaceId,
          tileId: 'tile-1',
          workerId: 'w-1',
          position: 'b',
          pinned: false,
          parentTabId: '',
          createdRev: 0n,
          parentRev: 0n,
          nativeRootAgentId: '',
          attentionMode: TabAttentionMode.MUTED,
        }
        const projected = topologyTabs(stores.view, {
          ordinary: [knownRecord, snapshotOnlyRecord],
          native: [],
          guards: [],
        }, harness.confirmedState)
        expect(projected.map(t => [t.id, t.attentionMode])).toEqual([
          ['known-tab', TabAttentionMode.DELEGATED],
          ['snapshot-only', TabAttentionMode.MUTED],
        ])
      }
      finally {
        harness.dispose()
        dispose()
      }
    })
  })
})

describe('sameCheckoutReview', () => {
  const review = (over: Partial<Omit<MessageInitShape<typeof TabCloseCheckoutReviewSchema>, '$typeName'>>): CloseTabTreeReview => ({
    tabs: [],
    busy: [],
    hints: [],
    checkouts: [
      {
        workerId: 'w-1',
        review: create(TabCloseCheckoutReviewSchema, {
          target: LastTabCloseTarget.WORKTREE,
          disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
          checkoutPath: '/repo',
          branchName: 'feature',
          headSha: 'abc',
          gitState: create(BranchGitStateSchema),
          ...over,
        }),
      },
    ],
  })
  const unverified = {
    disposition: TabCloseCheckoutDisposition.UNVERIFIED,
    errorHint: 'a mount is below the worktree',
    gitState: undefined,
  }
  const nested = { state: { case: 'forceRequired' as const, value: { reasons: ['nested checkout'] } } }

  it.each([
    { label: 'the same checkout', before: {}, after: {}, same: true },
    { label: 'a removal verdict that only the walk completes', before: { worktreeRemovalVerdict: nested }, after: {}, same: true },
    { label: 'a new change in the files', before: {}, after: { gitState: create(BranchGitStateSchema, { hasUncommittedChanges: true }) }, same: false },
    { label: 'a new commit', before: {}, after: { headSha: 'def' }, same: false },
    { label: 'a checkout that became unverified', before: {}, after: unverified, same: false },
    { label: 'an unverified checkout that the quick read can verify', before: unverified, after: {}, same: true },
    { label: 'an unverified checkout on a new commit', before: unverified, after: { headSha: 'def' }, same: false },
  ])('compares $label', ({ before, after, same }) => {
    expect(sameCheckoutReview(review(before), review(after))).toBe(same)
  })

  it('reports a checkout that disappeared', () => {
    expect(sameCheckoutReview(review(unverified), { ...review({}), checkouts: [] })).toBe(false)
  })
})
