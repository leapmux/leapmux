/// <reference types="vitest/globals" />
import type { ComponentProps } from 'solid-js'
import type { Mock } from 'vitest'
import type { AppShellDialogStates } from './AppShellDialogs'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutState } from '~/lib/layout'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { KEEP_WORKTREE } from '~/components/shell/closeTabOnWorker'
import { useTabOperations } from '~/components/shell/useTabOperations'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCheckoutDiscovery, InspectTabsCloseResponseSchema, ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandCommittedSchema, LayoutStateSnapshotSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabCloseOutcomeSchema, TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { createDialogState, createUpdatableDialogState } from '~/hooks/createDialogState'
import { getLayoutBridge } from '~/lib/layout'
import { createChatStore } from '~/stores/chat.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred } from '~/test-support/async'
import { makeInspectResp } from '~/test-support/gitBranchFixtures'
import { installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { AppShellDialogs } from './AppShellDialogs'

// The suite beside this one replaces the tab operations with two vi.fn() to
// keep its import graph small. That stub cannot tell where a removal proof
// came from, so this file wires the real coordinator and the real dialog
// through the binding that AppShell passes to AppShellDialogs.

const CHECKOUT = '/reviewed'
const TAB_ID = 'agent-a'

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

const mockGetLayoutSnapshot = vi.fn(() => Promise.resolve({
  snapshot: snapshotFromLayoutState(getLayoutBridge()?.speculativeState()),
}))
const mockGetWorker = vi.fn()
const mockInspectTabsClose = vi.fn()
const mockInspectWorktreeRemoval = vi.fn()
const mockRemoveReviewedWorktree = vi.fn()

vi.mock('~/api/clients', () => ({
  layoutClient: {
    getLayoutSnapshot: () => mockGetLayoutSnapshot(),
  },
  workerClient: {
    getWorker: (...args: unknown[]) => mockGetWorker(...args),
  },
}))

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAgents: vi.fn(),
  },
  workerGit: {
    getGitInfo: vi.fn(),
    inspectTabsClose: (...args: unknown[]) => mockInspectTabsClose(...args),
    inspectWorktreeRemoval: (...args: unknown[]) => mockInspectWorktreeRemoval(...args),
    removeReviewedWorktree: (...args: unknown[]) => mockRemoveReviewedWorktree(...args),
    inspectLastTabClose: vi.fn(),
    pushBranch: vi.fn(),
    inspectBranchDeletion: vi.fn(),
    deleteBranch: vi.fn(),
  },
  workerPrivate: {
    registerTabPayload: vi.fn(),
  },
  workerTab: {
    closeTab: vi.fn(),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
  showErrorToast: vi.fn(),
}))

vi.mock('~/components/terminal/TerminalView', () => ({
  getTerminalInstance: vi.fn(() => undefined),
}))

function makeDialogs(): AppShellDialogStates {
  return {
    newWorkspace: createDialogState(),
    confirmDeleteWs: createDialogState(),
    confirmArchiveWs: createDialogState(),
    confirmEmptyArchive: createDialogState(),
    confirmLink: createDialogState(),
    lastTabConfirm: createUpdatableDialogState(),
    busyTabConfirm: createDialogState(),
    keyPinConfirm: createDialogState(),
    changeBranch: createDialogState(),
    deleteBranch: createDialogState(),
    setGoal: createDialogState(),
  }
}

/** The requests that carry a removal selection, without the live-membership reads. */
function selectionProofs(): unknown[][] {
  return mockInspectWorktreeRemoval.mock.calls
    .filter(([, request]: unknown[]) => Boolean((request as { removalSelectionId?: string }).removalSelectionId))
}

function reviewedCheckout() {
  return create(InspectTabsCloseResponseSchema, {
    checkouts: [
      {
        checkoutPath: CHECKOUT,
        disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
        tabs: [
          { tabType: TabType.AGENT, tabId: TAB_ID },
        ],
      },
    ],
  })
}

/** Answer each live-membership read with the one published tab. */
function answerLiveTabs() {
  mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean }) => {
    if (request.includeLiveTabs) {
      return Promise.resolve({
        liveTabs: [
          { tabType: TabType.AGENT, tabId: TAB_ID },
        ],
      })
    }
    return Promise.resolve({ blockedReason: '' })
  })
}

/**
 * Mount the real coordinator and the real dialogs, publish one agent tab, and
 * return the lever that opens the worktree dialog on a review of that tab.
 */
function mountReviewedDialog() {
  const harness = installTestLayoutBridge({ rootTileId: 'tile-1' })
  const publisher = createCanonicalTabPublisher(harness)
  const stores = createTestTabStores('ws-test')
  const { view, metadata, selection, layoutStore } = stores
  const chatStore = createChatStore()
  layoutStore.setFocusedTile('tile-1')
  publisher.publish(TabType.AGENT, TAB_ID, { workerId: 'w-1', tileId: 'tile-1', position: 'a' })

  const commit = vi.fn(async (_cmd: LayoutCommand) => ({
    kind: 'committed' as const,
    value: create(LayoutCommandCommittedSchema, {}),
  }))
  harness.onCommit = commit
  const handleAgentClose = vi.fn(async () => create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))
  const context = () => ({
    workerId: 'w-1',
    workingDir: '/tmp',
    homeDir: '/home/test',
    gitToplevel: CHECKOUT,
  })
  const checkMany = async () => ({ busyTabs: [], errors: [] })
  const creation = createTestTabCreation(stores)
  let ops!: ReturnType<typeof useTabOperations>
  let disposeOperations!: () => void
  createRoot((dispose) => {
    disposeOperations = dispose
    ops = useTabOperations({
      diffView: () => 'unified',
      openBrowserDraft: vi.fn(),
      view,
      metadata,
      selection,
      chatStore,
      layoutStore,
      agentOps: {
        handleAgentClose,
        retireAgentTabLocally: vi.fn(),
      } as never,
      termOps: {
        handleTerminalClose: vi.fn(),
      } as never,
      activeTab: () => selection.activeTabForWorkspace('ws-test'),
      getCurrentTabContext: context,
      focusEditor: vi.fn(),
      getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
      getActiveWorkspaceId: () => 'ws-test',
      busyProbe: {
        probe: async () => null,
        checkMany,
      },
      workerOnlineState: () => true,
      creation,
    })
  })
  const dialogs = makeDialogs()
  const props = {
    creation,
    dialogs,
    activeWorkspace: () => ({ id: 'ws-test' }),
    isWorkspaceMutatable: () => true,
    getCurrentTabContext: context,
    busyProbe: { checkMany },
    repoGitStore: createRepoGitStore(),
  } satisfies Partial<ComponentProps<typeof AppShellDialogs>>
  const rendered = render(() => (
    <AppShellDialogs {...(props as unknown as ComponentProps<typeof AppShellDialogs>)} tabOps={ops} />
  ))

  const tab = view.getAgentTab(TAB_ID)! as Tab
  const state = {
    workerId: 'w-1',
    gitToplevel: CHECKOUT,
    isWorktree: true,
    tabs: [tab],
  }
  return {
    dialogs,
    commit,
    publisher,
    handleAgentClose,
    open: () => dialogs.deleteBranch.open({
      ...state,
      worktreeTabReview: ops.captureWorktreeTabReview([tab]),
    }),
    unmount: () => {
      rendered.unmount()
      disposeOperations()
      harness.dispose()
    },
  }
}

/** Wait until one Delete button is idle, then arm and confirm it. */
async function confirmDelete() {
  await waitFor(() => expect(screen.getAllByRole('button', { name: 'Delete Worktree' })).toHaveLength(1))
  const deleteButton = screen.getByRole('button', { name: 'Delete Worktree' })
  await waitFor(() => expect(deleteButton).toBeEnabled())
  // ConfirmButton arms on the first click and fires on the second.
  fireEvent.click(deleteButton)
  await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm?' })).toBeInTheDocument())
  fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
}

function expectNothingDestroyed(commit: Mock, handleAgentClose: Mock) {
  expect(commit).not.toHaveBeenCalled()
  expect(handleAgentClose).not.toHaveBeenCalled()
  expect(mockRemoveReviewedWorktree).not.toHaveBeenCalled()
}

describe('AppShellDialogs reviewed worktree deletion', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerGit.getGitInfo).mockResolvedValue({ isGitRepo: false, checkoutDiscovery: GitCheckoutDiscovery.NO_WORKTREE } as never)
    vi.mocked(workerGit.inspectLastTabClose).mockResolvedValue({ shouldPrompt: false } as never)
    mockInspectTabsClose.mockResolvedValue(reviewedCheckout())
    mockRemoveReviewedWorktree.mockResolvedValue({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
    answerLiveTabs()
  })

  it('closes the dialog after the commit, while the Worker still removes the checkout', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: CHECKOUT, removalSelectionId: 'original-selection' }),
    )
    const removal = deferred<{ outcome: ReviewedWorktreeRemovalOutcome, branchCleanup?: { branchName: string, keptReason: string } }>()
    mockRemoveReviewedWorktree.mockReturnValue(removal.promise)
    const mounted = mountReviewedDialog()
    try {
      const { publisher } = mounted
      publisher.publish(TabType.AGENT, 'unplaced', { workerId: 'w-1', nativeRootAgentId: TAB_ID, tileId: 'absent' })
      mounted.commit.mockImplementationOnce(async (cmd) => {
        expect(cmd.kind.case).toBe('closeTabs')
        const tabIds = cmd.kind.case === 'closeTabs'
          ? cmd.kind.value.tabs.map(t => t.tabId)
          : []
        expect(tabIds).toEqual([TAB_ID, 'unplaced'])
        // A peer can close this native view before the Hub acknowledges the command.
        publisher.remove('unplaced')
        return {
          kind: 'committed' as const,
          value: create(LayoutCommandCommittedSchema, {}),
        }
      })
      mounted.open()
      await confirmDelete()

      await waitFor(() => expect(mockRemoveReviewedWorktree).toHaveBeenCalledOnce())
      await waitFor(() => expect(mounted.dialogs.deleteBranch.value()).toBeNull())
      // The close reports at the commit. The removal reports only with its reply.
      expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('The Hub confirmed a close request for 2 tabs.')

      removal.resolve({
        outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED,
        branchCleanup: { branchName: 'feature', keptReason: '' },
      })
      await waitFor(() => expect(showInfoToast).toHaveBeenCalledWith(`Deleted worktree ${CHECKOUT} and branch feature.`))
    }
    finally {
      mounted.unmount()
    }
  })

  it('proves the reviewed selection once, after the checkout read and before the commit', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: CHECKOUT, removalSelectionId: 'original-selection' }),
    )
    const checkoutRead = deferred<ReturnType<typeof reviewedCheckout>>()
    mockInspectTabsClose.mockImplementationOnce(() => checkoutRead.promise)
    const mounted = mountReviewedDialog()
    try {
      mounted.open()
      await confirmDelete()

      // The dialog proves nothing itself. While the coordinator still reads
      // the checkout, no selection has been sent.
      await waitFor(() => expect(mockInspectTabsClose).toHaveBeenCalledOnce())
      expect(selectionProofs()).toEqual([])
      expect(mounted.commit).not.toHaveBeenCalled()

      checkoutRead.resolve(reviewedCheckout())
      await waitFor(() => expect(mounted.dialogs.deleteBranch.value()).toBeNull())

      expect(selectionProofs()).toEqual([
        [
          'w-1',
          { path: CHECKOUT, removalSelectionId: 'original-selection', force: false },
        ],
      ])
      expect(mounted.commit).toHaveBeenCalledOnce()
      expect(mounted.handleAgentClose).toHaveBeenCalledExactlyOnceWith(TAB_ID, KEEP_WORKTREE, 'w-1')
      expect(mockRemoveReviewedWorktree).toHaveBeenCalledExactlyOnceWith('w-1', {
        path: CHECKOUT,
        removalSelectionId: 'original-selection',
        closingTabs: [
          expect.objectContaining({ tabType: TabType.AGENT, tabId: TAB_ID }),
        ],
        force: false,
      }, { waitWhileConnected: true, retryUnavailable: false })
    }
    finally {
      mounted.unmount()
    }
  })

  it('keeps everything open on a refused proof until the refreshed review is confirmed again', async () => {
    vi.mocked(workerGit.inspectBranchDeletion)
      .mockResolvedValueOnce(makeInspectResp({ isWorktree: true, worktreePath: CHECKOUT, removalSelectionId: 'original-selection' }))
      // The open-time inspection of the refreshed dialog issues a new selection.
      .mockResolvedValueOnce(makeInspectResp({ isWorktree: true, worktreePath: CHECKOUT, removalSelectionId: 'second-selection' }))
    mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean, removalSelectionId?: string }) => {
      if (request.includeLiveTabs) {
        return Promise.resolve({
          liveTabs: [
            { tabType: TabType.AGENT, tabId: TAB_ID },
          ],
        })
      }
      const refused = request.removalSelectionId === 'original-selection'
      return Promise.resolve({
        blockedReason: refused ? 'the selected checkout changed' : '',
      })
    })
    const mounted = mountReviewedDialog()
    try {
      mounted.open()
      await confirmDelete()

      await waitFor(() => expect(showWarnToast).toHaveBeenCalledWith('the selected checkout changed'))
      expectNothingDestroyed(mounted.commit, mounted.handleAgentClose)
      // The refusal replaced the dialog, and the replacement inspected the checkout again.
      expect(vi.mocked(workerGit.inspectBranchDeletion)).toHaveBeenCalledTimes(2)
      expect(screen.getByRole('dialog', { name: 'Delete Worktree' })).toBeInTheDocument()
      await waitFor(() => expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeEnabled())
      // A new selection alone destroys nothing. The user confirms the refreshed review first.
      expect(selectionProofs()).toEqual([
        [
          'w-1',
          { path: CHECKOUT, removalSelectionId: 'original-selection', force: false },
        ],
      ])
      expectNothingDestroyed(mounted.commit, mounted.handleAgentClose)

      await confirmDelete()
      await waitFor(() => expect(mounted.dialogs.deleteBranch.value()).toBeNull())
      expect(selectionProofs()).toEqual([
        [
          'w-1',
          { path: CHECKOUT, removalSelectionId: 'original-selection', force: false },
        ],
        [
          'w-1',
          { path: CHECKOUT, removalSelectionId: 'second-selection', force: false },
        ],
      ])
      expect(mounted.commit).toHaveBeenCalledOnce()
      expect(mockRemoveReviewedWorktree).toHaveBeenCalledExactlyOnceWith('w-1', {
        path: CHECKOUT,
        removalSelectionId: 'second-selection',
        closingTabs: [
          expect.objectContaining({ tabType: TabType.AGENT, tabId: TAB_ID }),
        ],
        force: false,
      }, { waitWhileConnected: true, retryUnavailable: false })
    }
    finally {
      mounted.unmount()
    }
  })

  it('keeps the same selection available when the proof cannot reach the Worker', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: CHECKOUT, removalSelectionId: 'original-selection' }),
    )
    mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean }) => {
      if (request.includeLiveTabs) {
        return Promise.resolve({
          liveTabs: [
            { tabType: TabType.AGENT, tabId: TAB_ID },
          ],
        })
      }
      return Promise.reject(new Error('Worker disconnected'))
    })
    const mounted = mountReviewedDialog()
    try {
      mounted.open()
      await confirmDelete()

      await waitFor(() => expect(showWarnToast).toHaveBeenCalledWith('The Worker could not verify the reviewed checkout.'))
      expectNothingDestroyed(mounted.commit, mounted.handleAgentClose)
      // A lost reply proves nothing about the checkout, so the dialog keeps its draft: the same selection is offered for a retry.
      expect(vi.mocked(workerGit.inspectBranchDeletion)).toHaveBeenCalledOnce()
      // The spinner stays visible for one second after it starts, so the
      // button needs longer than the default wait to offer the retry.
      await waitFor(() => expect(screen.getByRole('button', { name: 'Delete Worktree' })).toBeEnabled(), { timeout: 2_000 })
      expect(selectionProofs()).toEqual([
        [
          'w-1',
          { path: CHECKOUT, removalSelectionId: 'original-selection', force: false },
        ],
      ])
    }
    finally {
      mounted.unmount()
    }
  })

  it('stops before the proof when the checkout tabs cannot be read', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({ isWorktree: true, worktreePath: CHECKOUT, removalSelectionId: 'original-selection' }),
    )
    // A checkout that disappeared answers its live-membership read with an error.
    mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean }) => {
      return request.includeLiveTabs
        ? Promise.reject(new Error('not a git repository'))
        : Promise.resolve({ blockedReason: '' })
    })
    const mounted = mountReviewedDialog()
    try {
      mounted.open()
      await confirmDelete()

      await waitFor(() => expect(showWarnToast).toHaveBeenCalledWith('The Worker could not check the tabs for this checkout.'))
      expect(mockInspectTabsClose).not.toHaveBeenCalled()
      expect(selectionProofs()).toEqual([])
      expectNothingDestroyed(mounted.commit, mounted.handleAgentClose)
      expect(screen.getByRole('dialog', { name: 'Delete Worktree' })).toBeInTheDocument()
    }
    finally {
      mounted.unmount()
    }
  })

  it('forwards force=true through inspectWorktreeRemoval and removeReviewedWorktree when the user confirms force delete', async () => {
    vi.mocked(workerGit.inspectBranchDeletion).mockResolvedValue(
      makeInspectResp({
        isWorktree: true,
        worktreePath: CHECKOUT,
        removalSelectionId: 'force-selection',
        worktreeRemovalForceReasons: ['Initialized submodule "vendor/lib" (its contents were not inspected)'],
      }),
    )
    const mounted = mountReviewedDialog()
    try {
      mounted.open()
      const checkbox = await screen.findByRole('checkbox')
      fireEvent.click(checkbox)
      const deleteButton = screen.getByRole('button', { name: 'Force Delete Worktree' })
      await waitFor(() => expect(deleteButton).toBeEnabled())
      fireEvent.click(deleteButton)
      await waitFor(() => expect(screen.getByRole('button', { name: 'Confirm Force Delete?' })).toBeInTheDocument())
      fireEvent.click(screen.getByRole('button', { name: 'Confirm Force Delete?' }))

      await waitFor(() => expect(mounted.dialogs.deleteBranch.value()).toBeNull())
      expect(selectionProofs()).toEqual([
        [
          'w-1',
          { path: CHECKOUT, removalSelectionId: 'force-selection', force: true },
        ],
      ])
      expect(mockRemoveReviewedWorktree).toHaveBeenCalledExactlyOnceWith('w-1', {
        path: CHECKOUT,
        removalSelectionId: 'force-selection',
        closingTabs: [
          expect.objectContaining({ tabType: TabType.AGENT, tabId: TAB_ID }),
        ],
        force: true,
      }, { waitWhileConnected: true, retryUnavailable: false })
    }
    finally {
      mounted.unmount()
    }
  })
})
