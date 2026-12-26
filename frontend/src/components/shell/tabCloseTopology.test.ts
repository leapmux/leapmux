import type { LayoutTab } from '~/lib/layout'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { RemoveReviewedWorktreeResponseSchema, ReviewedWorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandCommittedSchema, LayoutCommandRejectedSchema, LayoutCommandRejectionReason } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { closeTopologyFingerprint, commitTabTopology, reportCloseRequest, startCheckoutRemoval, tabParticipatesInCheckoutClose, topologyTabs } from './tabCloseTopology'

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
    expect(tabParticipatesInCheckoutClose(TabType.ARTIFACT)).toBe(false)
    expect(tabParticipatesInCheckoutClose(TabType.ARTIFACTS)).toBe(false)
    expect(tabParticipatesInCheckoutClose(TabType.IMAGE)).toBe(false)
    for (const type of [
      TabType.UNSPECIFIED,
      TabType.AGENT,
      TabType.TERMINAL,
      TabType.BROWSER,
      TabType.FILE,
    ])
      expect(tabParticipatesInCheckoutClose(type)).toBe(true)
  })
})

describe('commitTabTopology', () => {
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
        const makeNativeRecord = (tabId: string): LayoutTab => ({
          tabId,
          tabType: TabType.AGENT,
          workspaceId: harness.workspaceId,
          tileId: 'tile-1',
          workerId: 'w-1',
          position: 'a',
          pinned: false,
          parentTabId: '',
          parentRev: 0n,
          nativeRootAgentId: '',
          attentionMode: 1,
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

  it('prefers fresh Hub record.pinned in topologyTabs, fingerprints pinned flips, and exposes TAB_PINNED rejectedReason', async () => {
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

        // closeTopologyFingerprint changes when pinned flips.
        expect(closeTopologyFingerprint(pinnedTopology)).not.toBe(closeTopologyFingerprint(unpinnedTopology))

        // commitTabTopology exposes rejectedReason: TAB_PINNED.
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
        expect(outcome.status).toBe('rejected')
        if (outcome.status !== 'committed') {
          expect('rejectedReason' in outcome ? outcome.rejectedReason : undefined).toBe(LayoutCommandRejectionReason.TAB_PINNED)
          expect(outcome.error).toContain('Unpin pinned tabs before closing them.')
        }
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
          parentTabId: '',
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
