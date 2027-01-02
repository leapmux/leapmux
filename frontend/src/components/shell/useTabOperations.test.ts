import type { MessageInitShape } from '@bufbuild/protobuf'
import type { StructuralClose } from './tabCloseTopology'
import type { ArchivedPreviewState } from '~/components/shell/ArchivedPreviewDialog'
import type { TabBusyReason } from '~/components/shell/tabBusyProbe'
import type { TabCreationCoordinator } from '~/components/shell/useTabCreation'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { RegisterTabPayloadRequest } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { CloseTabRequestSchema } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { LayoutCommandOutcome, LayoutState, TabCloseTopology } from '~/lib/layout'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { TestLayoutBridgeHandle } from '~/test-support/layoutBridge'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { render } from 'solid-js/web'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { layoutClient } from '~/api/clients'
import { ControlRequestContent } from '~/components/chat/ControlRequestBanner'
import { createControlAnswerState } from '~/components/chat/controls/types'
import { KEEP_WORKTREE, NO_WORKTREE_CHOICE } from '~/components/shell/closeTabOnWorker'
import { closeCheckoutKey } from '~/components/shell/CloseTabTreeDialog'
import { BACKGROUND_CHAT_TRIM_GRACE_MS, useTabOperations } from '~/components/shell/useTabOperations'
import { AgentProvider, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType, WorktreeAction, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { GitCheckoutDiscovery, InspectLastTabCloseResponseSchema, InspectTabsCloseResponseSchema, LastTabCloseTarget, ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition, TabCloseReviewedPushSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  CloseArtifactViewerResponseSchema,
  CloseTileCommandSchema,
  LayoutCommandCommittedSchema,
  LayoutCommandRejectedSchema,
  LayoutCommandRejectionReason,
  LayoutCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabFileDiffBase, TabFileViewMode, TabInsertion } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalProcessSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import { RegisterTabPayloadRequestSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabCloseOutcomeSchema, TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { getLayoutBridge } from '~/lib/layout'
import { cancelSoftKeyboardTransfer, hasPendingSoftKeyboardTransfer } from '~/lib/softKeyboard'
import { createChatStore, MAX_BACKGROUND_CHAT_MESSAGES, MAX_TOTAL_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { createDraftTabStore, newDraft } from '~/stores/draftTabs.store'
import { contentYieldsFocus, endFocusRequest, wantsPromptFocus } from '~/stores/focusRequest.store'
import { tabKey } from '~/stores/tab.helpers'
import { emitRemoveTab, emitSetTabPinned, useConfirmedAttentionPromotionAck } from '~/stores/tabOps'
import { buildCloseTileCommand } from '~/stores/tileOps'
import { deferred, flush } from '~/test-support/async'
import { testControlRequest } from '~/test-support/controlRequests'
import { makeCommitLoss, makeWorktreeRemovalVerdict } from '~/test-support/gitBranchFixtures'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { snapshotFromLayoutState } from '~/test-support/layoutState'
import { createManualFrames } from '~/test-support/manualFrames'
import { makeMessage } from '~/test-support/messageFactory'
import { answerCloseTab } from '~/test-support/tabCloseOutcomes'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestFloatingWindowStore, createTestTabStores } from '~/test-support/tabStores'
import { REMOVE_REVIEWED, REVIEWED_HEAD } from '~/test-support/worktreeCloseChoices'

// Default: every FILE / AGENT / TERMINAL close path now routes through
// inspectLastTabClose, so a vi.fn() with no implementation would resolve
// to `undefined` and trip the `status.shouldPrompt` access. Default to
// the no-prompt happy path; per-test overrides use mockResolvedValueOnce.
// Each mock forwards the worker RPC's (workerId, req, ...) arguments, so
// the param list is typed as `unknown[]`; tests read them back via
// `mock.calls[0]` and narrow `req` with a per-call `as { ... }` cast.
let publisher: ReturnType<typeof createCanonicalTabPublisher>

function makeReviewedCheckout(tabId: string) {
  return create(InspectTabsCloseResponseSchema, {
    checkouts: [
      {
        checkoutPath: '/reviewed',
        disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
        tabs: [
          { tabType: TabType.AGENT, tabId },
        ],
      },
    ],
  })
}

const mockGetGitInfo = vi.fn()
const mockResolveCheckoutRoots = vi.fn()
const mockListAgents = vi.fn()
const mockListTerminals = vi.fn()
const mockInspectTabsClose = vi.fn()
const mockInspectWorktreeRemoval = vi.fn()
const mockRemoveReviewedWorktree = vi.fn()
const mockGetWorker = vi.fn()

/** The removal proofs among the live-membership reads of the same RPC. */
function selectionProofs(): unknown[][] {
  return mockInspectWorktreeRemoval.mock.calls
    .filter(([, request]: unknown[]) => Boolean((request as { removalSelectionId?: string }).removalSelectionId))
}
function committedOutcome(): LayoutCommandOutcome {
  return {
    kind: 'committed',
    value: create(LayoutCommandCommittedSchema, {}),
  }
}

const mockGetLayoutSnapshot = vi.fn((..._args: unknown[]) => Promise.resolve({
  snapshot: snapshotFromLayoutState(getLayoutBridge()?.speculativeState()),
}))

vi.mock('~/api/clients', () => ({
  layoutClient: {
    getLayoutSnapshot: (...args: unknown[]) => mockGetLayoutSnapshot(...args),
    closeArtifactViewer: vi.fn(),
  },
  workerClient: {
    getWorker: (...args: unknown[]) => mockGetWorker(...args),
  },
}))

const mockInspectLastTabClose = vi.fn((..._args: unknown[]) => Promise.resolve({ shouldPrompt: false } as unknown))
const mockPrepareReviewedPush = vi.fn()
const mockPushBranch = vi.fn((..._args: unknown[]) => {})
const mockRegisterTabPayload = vi.fn((..._args: unknown[]) => Promise.resolve({}))
function defaultUpdateArtifactTabRevision(_workerId: string, request: { tabId: string, address?: ArtifactAddress }) {
  return Promise.resolve({
    address: create(ArtifactAddressSchema, {
      ref: request.address?.ref,
      source: {
        reference: { case: 'tabId', value: request.tabId },
      },
    }),
  })
}
const mockUpdateArtifactTabRevision = vi.fn(defaultUpdateArtifactTabRevision)
const mockCloseTab = vi.fn<(workerId: string, request: MessageInitShape<typeof CloseTabRequestSchema>) => Promise<unknown>>(answerCloseTab())
const mockShowWarnToast = vi.fn()
const mockShowInfoToast = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAgents: (...args: unknown[]) => mockListAgents(...args),
  },
  workerArtifact: {
    updateArtifactTabRevision: (...args: unknown[]) => mockUpdateArtifactTabRevision(...args as [string, { tabId: string, address?: ArtifactAddress }]),
  },
  workerTerminal: {
    listTerminals: (...args: unknown[]) => mockListTerminals(...args),
  },
  workerGit: {
    resolveCheckoutRoots: (...args: unknown[]) => mockResolveCheckoutRoots(...args),
    getGitInfo: (...args: unknown[]) => mockGetGitInfo(...args),
    inspectTabsClose: (...args: unknown[]) => mockInspectTabsClose(...args),
    inspectWorktreeRemoval: (...args: unknown[]) => mockInspectWorktreeRemoval(...args),
    removeReviewedWorktree: (...args: unknown[]) => mockRemoveReviewedWorktree(...args),
    inspectLastTabClose: (...args: unknown[]) => mockInspectLastTabClose(...args),
    prepareReviewedPush: (...args: unknown[]) => mockPrepareReviewedPush(...args),
    pushBranch: (...args: unknown[]) => mockPushBranch(...args),
  },
  workerPrivate: {
    registerTabPayload: async (...args: unknown[]) => {
      const activePublisher = publisher
      const result = await mockRegisterTabPayload(...args)
      const [workerId, request] = args as [string, import('~/generated/proto/leapmux/v1/worker_private_pb').RegisterTabPayloadRequest]
      const kinds = {
        file: TabType.FILE,
        image: TabType.IMAGE,
        artifact: TabType.ARTIFACT,
        artifactGroup: TabType.ARTIFACT_GROUP,
        artifactLibrary: TabType.ARTIFACTS,
        browser: TabType.BROWSER,
        computer: TabType.COMPUTER,
        usage: TabType.USAGE,
        sideChats: TabType.SIDE_CHATS,
        memory: TabType.MEMORY,
        previousAttempt: TabType.PREVIOUS_ATTEMPT,
        automation: TabType.AUTOMATION,
        overview: TabType.OVERVIEW,
        search: TabType.SEARCH,
      } as const
      const kind = request.payload?.kind.case
      const type = kind === undefined
        ? TabType.UNSPECIFIED
        : kinds[kind]
      return {
        ...result,
        publication: activePublisher.publishCreation(type, workerId, request.creation),
      }
    },
  },
  workerTab: {
    closeTab: (...args: unknown[]) => mockCloseTab(...args as [string, MessageInitShape<typeof CloseTabRequestSchema>]),
  },
  // awaitTabCloseOutcome reads the identity signal of the open scope.
  channelManager: {
    captureOpenScope: () => ({
      identity: { signal: new AbortController().signal },
    }),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: (...args: unknown[]) => mockShowInfoToast(...args),
  showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
  showWarnToastWithLoggedCause: (...args: unknown[]) => mockShowWarnToast(...args),
}))

vi.mock('~/components/terminal/TerminalView', () => ({
  getTerminalInstance: vi.fn(() => undefined),
}))

function makeUserMessage(id: string, seq: bigint) {
  return makeMessage({
    id,
    seq,
    source: MessageSource.USER,
    content: new TextEncoder().encode('{"content":"test"}'),
  })
}

const DEFAULT_SCROLL_STATE: () => SavedViewportScroll | undefined = () => ({ atBottom: false, hasMoreNewer: false })

let nextPosition = 0

/** Place a FILE tab through the op path, with its path in metadata. */
function addFile(
  stores: ReturnType<typeof createTestTabStores>,
  id: string,
  tileId: string,
  filePath: string,
) {
  nextPosition += 1
  addTestTab({
    type: TabType.FILE,
    id,
    tileId,
    position: `p${nextPosition}`,
    workerId: 'w-1',
  })
  stores.metadata.patch(id, { filePath })
}

/** Place an agent tab through the op path. */
function addAgent(
  stores: ReturnType<typeof createTestTabStores>,
  id: string,
  tileId: string,
  position?: string,
  meta: Record<string, unknown> = {},
) {
  nextPosition += 1
  addTestTab({
    type: TabType.AGENT,
    id,
    tileId,
    position: position ?? `p${nextPosition}`,
    workerId: 'w-1',
  })
  if (Object.keys(meta).length > 0)
    stores.metadata.patch(id, meta)
}

function setup(
  getScrollState: () => SavedViewportScroll | undefined = DEFAULT_SCROLL_STATE,
  // Default ONLINE, because that is the normal state and it is the state in
  // which a transport failure must NOT be read as "the worker is gone".
  workerOnlineState: (workerId: string) => boolean | undefined = () => true,
  // `unbootstrapped` keys the stores at a workspace the bridge never
  // delivered, so placement has no projected tree to resolve to.
  // `busyReason` is what the busy probe reports for every tab; null (the
  // default) means nothing is running, which is the normal case.
  opts: {
    closeGuard?: Parameters<typeof useTabOperations>[0]['closeGuard']
    unbootstrapped?: boolean
    covered?: () => boolean
    onCheckoutRemoved?: Parameters<typeof useTabOperations>[0]['onCheckoutRemoved']
    onScratchClosed?: (workspaceId: string, workerId: string, path: string) => void
    onTabsClosed?: Parameters<typeof useTabOperations>[0]['onTabsClosed']
    pins?: Parameters<typeof useTabOperations>[0]['pins']
    emptyWorkspace?: boolean
    busyReason?: TabBusyReason | null
    getActiveWorkspaceId?: () => string | undefined
    creation?: TabCreationCoordinator
    isWorkspaceArchived?: (workspaceId: string) => boolean
    onArchivedPreview?: (preview: ArchivedPreviewState) => void
    /** The preferred layout of a diff; defaults to unified. */
    diffView?: Parameters<typeof useTabOperations>[0]['diffView']
    reviewBaseRef?: Parameters<typeof useTabOperations>[0]['reviewBaseRef']
    focusEditor?: () => void
    /** The Worker and directory of the current tab; defaults to `w-1` at `/tmp`. */
    tabContext?: { workerId: string, workingDir: string }
  } = {},
) {
  // Override the global test bridge with a known tile id so the
  // projection's root leaf is the tile these tests address.
  const harness = installTestLayoutBridge({ rootTileId: 'tile-1' })
  publisher = createCanonicalTabPublisher(harness)
  const stores = createTestTabStores(opts.unbootstrapped ? 'ws-never-bootstrapped' : 'ws-test')
  const { view, metadata, selection, layoutStore } = stores
  const chatStore = createChatStore()

  const tileId = 'tile-1'
  layoutStore.setFocusedTile(tileId)

  if (!opts.emptyWorkspace) {
    addAgent(stores, 'agent-a', tileId, 'a')
    addAgent(stores, 'agent-b', tileId, 'b')
    selection.setActiveById(TabType.AGENT, 'agent-a')
  }

  // handleAgentClose / handleTerminalClose return Promise<TabCloseOutcome |
  // undefined>, but these tests only assert how they're invoked (call args),
  // not the resolved outcome, so a plain vi.fn() (resolving undefined) is enough.
  const handleAgentClose = vi.fn()
  const handleTerminalClose = vi.fn()
  // The descendant path retires locally instead of firing a per-child RPC, so
  // this is the seam that records which subagents went, and in what order.
  const retireAgentTabLocally = vi.fn()

  const creation = opts.creation ?? createTestTabCreation(stores)
  const openBrowserDraft = vi.fn()
  const ops = useTabOperations({
    diffView: opts.diffView ?? (() => 'unified'),
    closeGuard: opts.closeGuard,
    reviewBaseRef: opts.reviewBaseRef,
    openBrowserDraft,
    openComputerDraft: vi.fn(),
    pins: opts.pins,
    onCheckoutRemoved: opts.onCheckoutRemoved,
    ...(opts.onScratchClosed
      ? { onScratchClosed: opts.onScratchClosed }
      : {}),
    ...(opts.onTabsClosed
      ? { onTabsClosed: opts.onTabsClosed }
      : {}),
    view,
    metadata,
    selection,
    visibleKeyForTile: tileId => opts.covered?.() ? null : selection.activeKeyForTile(tileId),
    chatStore,
    layoutStore,
    agentOps: {
      handleAgentClose,
      retireAgentTabLocally,
    } as never,
    termOps: {
      handleTerminalClose,
    } as never,
    activeTab: () => selection.activeTabForWorkspace('ws-test'),
    getCurrentTabContext: () => ({
      workerId: opts.tabContext?.workerId ?? 'w-1',
      workingDir: opts.tabContext?.workingDir ?? '/tmp',
      homeDir: '/home/test',
      gitToplevel: '',
    }),
    focusEditor: opts.focusEditor ?? vi.fn(),
    getScrollState,
    getActiveWorkspaceId: opts.getActiveWorkspaceId ?? (() => 'ws-test'),
    busyProbe: {
      probe: async () => opts.busyReason ?? null,
      checkMany: async tabs => ({ busyTabs: opts.busyReason ? tabs.map(tab => ({ tab, title: tab.id, reason: opts.busyReason! })) : [], errors: [] }),
    },
    workerOnlineState,
    creation,
    isWorkspaceArchived: opts.isWorkspaceArchived,
    onArchivedPreview: opts.onArchivedPreview,
  })

  return {
    ...stores,
    harness,
    openBrowserDraft,
    creation,
    chatStore,
    ops,
    tileId,
    handleAgentClose,
    handleTerminalClose,
    retireAgentTabLocally,
    addFile: (id: string, filePath: string, onTile = tileId) => addFile(stores, id, onTile, filePath),
    addAgent: (id: string, onTile = tileId, meta: Record<string, unknown> = {}) =>
      addAgent(stores, id, onTile, undefined, meta),
    addTerminal: (id: string, onTile = tileId) => {
      nextPosition += 1
      addTestTab({
        type: TabType.TERMINAL,
        id,
        tileId: onTile,
        position: `p${nextPosition}`,
        workerId: 'w-1',
      })
    },
  }
}

// The worktree outcome report crosses several awaits before it toasts: the
// per-tab close guard, the Promise.all over the group, the fold, then the
// message. A fixed tick count is brittle across all of them, so yield to the
// macrotask queue once, which drains every pending microtask first.
function settle() {
  return new Promise(resolve => setTimeout(resolve, 0))
}

describe('useTabOperations', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockPrepareReviewedPush.mockReset()
    mockPushBranch.mockReset()
    mockResolveCheckoutRoots.mockReset().mockImplementation(async (worker, { workingDirs }: { workingDirs: string[] }) => ({
      results: await Promise.all(workingDirs.map(async (workingDir) => {
        const info = await mockGetGitInfo(worker, { path: workingDir })
        return { workingDir, discovery: info.checkoutDiscovery, checkoutRoot: info.checkoutRoot ?? '' }
      })),
    }))
    mockGetGitInfo.mockReset()
    mockGetGitInfo.mockResolvedValue({ isGitRepo: false, checkoutDiscovery: GitCheckoutDiscovery.NO_WORKTREE })
    mockRegisterTabPayload.mockReset()
    mockUpdateArtifactTabRevision.mockReset()
    mockCloseTab.mockReset()
    mockRegisterTabPayload.mockImplementation(() => Promise.resolve({}))
    mockUpdateArtifactTabRevision.mockImplementation(defaultUpdateArtifactTabRevision)
    mockCloseTab.mockImplementation(answerCloseTab())
    mockShowWarnToast.mockReset()
    mockShowInfoToast.mockReset()
  })

  describe('file-tab E2EE worker round-trip', () => {
    it.each(['file', 'image'] as const)('waits for %s persistence and suppresses duplicate pending opens', async (kind) => {
      await createRoot(async (dispose) => {
        const persisted = deferred<object>()
        try {
          const { ops, view } = setup()
          mockRegisterTabPayload.mockReturnValueOnce(persisted.promise)
          const open = () => kind === 'file'
            ? ops.handleFileOpen('/tmp/pending.go')
            : ops.handleChatImageOpen({
                agentId: 'agent-a',
                seq: 42n,
                index: 0,
                title: 'Read',
                workerId: 'w-1',
                workingDir: '/tmp',
              })
          void open()
          void open()
          await flush()
          const type = kind === 'file'
            ? TabType.FILE
            : TabType.IMAGE
          expect(view.forWorkspace('ws-test').filter(t => t.type === type)).toHaveLength(0)
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          persisted.resolve({})
          await flush()
          expect(view.forWorkspace('ws-test').filter(t => t.type === type)).toHaveLength(1)
        }
        finally {
          persisted.resolve({})
          await flush()
          dispose()
        }
      })
    })

    it.each(['file', 'image'] as const)('retains a published %s when local placement changes', async (kind) => {
      await createRoot(async (dispose) => {
        const persisted = deferred<object>()
        try {
          const { ops, view, layoutStore } = setup()
          mockRegisterTabPayload.mockReturnValueOnce(persisted.promise)
          if (kind === 'file') {
            void ops.handleFileOpen('/tmp/unplaced.go')
          }
          else {
            ops.handleChatImageOpen({
              agentId: 'agent-a',
              seq: 42n,
              index: 0,
              title: 'Read',
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          const refused = vi.spyOn(layoutStore, 'placementTileId').mockReturnValue('')
          try {
            persisted.resolve({})
            await settle()
            expect(view.all().filter(t => t.type === (kind === 'file'
              ? TabType.FILE
              : TabType.IMAGE))).toHaveLength(1)
            expect(mockCloseTab).not.toHaveBeenCalled()
            expect(mockShowWarnToast).not.toHaveBeenCalled()
          }
          finally {
            refused.mockRestore()
          }
        }
        finally {
          persisted.resolve({})
          await settle()
          dispose()
        }
      })
    })

    it('retains a published payload after the active workspace changes', async () => {
      await createRoot(async (dispose) => {
        const persisted = deferred<object>()
        try {
          let activeWorkspace = 'ws-test'
          const { ops, view } = setup(DEFAULT_SCROLL_STATE, () => true, {
            getActiveWorkspaceId: () => activeWorkspace,
          })
          mockRegisterTabPayload.mockReturnValueOnce(persisted.promise)
          void ops.handleFileOpen('/tmp/workspace-changed.go')
          activeWorkspace = 'ws-other'
          persisted.resolve({})
          await settle()
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(true)
          expect(mockCloseTab).not.toHaveBeenCalled()
        }
        finally {
          persisted.resolve({})
          await settle()
          dispose()
        }
      })
    })

    it('allows retry after payload registration fails', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          mockRegisterTabPayload.mockRejectedValueOnce(new Error('registration failed'))
          void ops.handleFileOpen('/tmp/retry.go')
          await settle()
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(false)
          expect(mockShowWarnToast).toHaveBeenCalled()
          void ops.handleFileOpen('/tmp/retry.go')
          await settle()
          expect(view.all().filter(t => t.type === TabType.FILE)).toHaveLength(1)
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
        }
        finally {
          dispose()
        }
      })
    })

    describe('requestBrowserOpen', () => {
      it('never registers a Browser before interactive confirmation', async () => {
        await createRoot(async (dispose) => {
          const { ops } = setup()
          ops.requestBrowserOpen()
          await settle()
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
          dispose()
        })
      })

      it('captures the interactive target independently of Worker discovery and waits for submission', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, openBrowserDraft } = setup()
            ops.requestBrowserOpen()
            expect(openBrowserDraft).toHaveBeenCalledWith({})
            ops.requestBrowserOpen({ workerId: 'w-2', workingDir: '/other', checkoutPinId: 'pin' })
            expect(openBrowserDraft).toHaveBeenLastCalledWith({ workerId: 'w-2', workingDir: '/other', checkoutPinId: 'pin' })
            ops.requestBrowserOpen({ workerId: 'w-2' })
            expect(openBrowserDraft).toHaveBeenLastCalledWith({ workerId: 'w-2' })
            await settle()
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
          }
          finally { dispose() }
        })
      })

      it('does not seed a targetless Browser launcher from a real tab in the workspace history', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, openBrowserDraft } = setup(undefined, undefined, {
              tabContext: { workerId: '', workingDir: '' },
            })
            ops.requestBrowserOpen()
            expect(openBrowserDraft).toHaveBeenCalledExactlyOnceWith({})
          }
          finally { dispose() }
        })
      })

      it('keeps explicit browser launches independent from an implicit draft', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, view, metadata } = setup()
            metadata.patch('agent-a', { workingDir: '/repo' })
            const draft = newDraft({
              workspaceId: 'ws-test',
              tileId: 'tile',
              mode: 'browser',
              workerId: 'w-2',
              workingDir: '/repo',
              checkoutPinId: 'pin',
            }, 0)
            draft.forms.browser.url = ' 5173 '
            draft.forms.browser.networkWorkerId = 'w-1'
            await ops.submitBrowserDraft(draft, {
              workspaceId: 'ws-test',
              workerId: 'w-2',
              retryKey: 'test',
              onError: vi.fn(),
            })
            expect(mockRegisterTabPayload.mock.calls[0]?.[1]).toMatchObject({
              checkoutPinId: 'pin',
              payload: {
                workingDir: '/repo',
                kind: {
                  case: 'browser',
                  value: { networkWorkerId: 'w-1', url: 'http://localhost:5173', ownerTabId: '' },
                },
              },
              creation: {
                placement: { insertion: TabInsertion.LAST, relativeTabId: '' },
              },
            })
            expect(view.all().filter(t => t.type === TabType.BROWSER)).toHaveLength(1)
            expect(draft.forms.browser.url).toBe(' 5173 ')
          }
          finally { dispose() }
        })
      })
    })

    it('opens a Computer tab without the pin and the folder of the launch location', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          const draft = newDraft({
            workspaceId: 'ws-test',
            tileId: 'tile',
            mode: 'computer',
            workerId: 'w-1',
            workingDir: '/repo',
            checkoutPinId: 'pin-1',
          }, 0)
          await ops.submitComputerDraft(draft, {
            workspaceId: 'ws-test',
            workerId: 'w-1',
            retryKey: 'test',
            onError: vi.fn(),
          })
          expect(mockRegisterTabPayload.mock.calls[0]?.[1]).toMatchObject({
            checkoutPinId: '',
            payload: {
              workingDir: '',
              kind: {
                case: 'computer',
                value: { workerId: 'w-1', mode: ComputerSessionMode.PHYSICAL, displayId: '', ownerTabId: '' },
              },
            },
          })
          const opened = view.all().filter(t => t.type === TabType.COMPUTER)
          expect(opened).toHaveLength(1)
          expect(opened[0]?.workingDir).toBeUndefined()
        }
        finally { dispose() }
      })
    })

    it('keeps equal Browser URLs in distinct attempts and retries only the frozen request', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, tileId, view } = setup()
          const drafts = createDraftTabStore()
          const firstReply = deferred<Record<string, never>>()
          const secondReply = deferred<Record<string, never>>()
          mockRegisterTabPayload.mockReturnValueOnce(firstReply.promise).mockReturnValueOnce(secondReply.promise)
          const makeLaunch = (checkoutPinId: string) => {
            const draft = drafts.openDraft({
              workspaceId: 'ws-test',
              tileId,
              workerId: 'w-1',
              workingDir: '/repo',
              checkoutPinId,
              mode: 'browser',
            })
            drafts.edit(draft.id, { url: 'http://example.test/' })
            const origin = {
              workspaceId: draft.workspaceId,
              workerId: draft.forms.browser.workerId,
              retryKey: 'launcher',
              draftOrigin: drafts.originFor(draft),
              onError: () => drafts.fail(draft.id, 'Lost reply', false),
              onObserved: () => drafts.remove(draft.id),
            }
            return {
              draft,
              open: () => ops.submitBrowserDraft(draft, origin),
            }
          }
          const first = makeLaunch('pin-one')
          const one = first.open()
          const duplicateOne = first.open()
          const second = makeLaunch('pin-two')
          const two = second.open()
          const duplicateTwo = second.open()
          await settle()
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
          const firstRequest = mockRegisterTabPayload.mock.calls[0]![1]
          const secondRequest = mockRegisterTabPayload.mock.calls[1]![1]
          const firstId = first.draft.preparedTabId
          const secondId = second.draft.preparedTabId
          expect(firstId).toBeTruthy()
          expect(secondId).toBeTruthy()
          expect(firstId).not.toBe(secondId)
          expect(firstRequest).toMatchObject({
            checkoutPinId: 'pin-one',
            creation: { tabId: firstId },
          })
          expect(secondRequest).toMatchObject({
            checkoutPinId: 'pin-two',
            creation: { tabId: secondId },
          })

          secondReply.resolve({})
          firstReply.reject(new ChannelError('transport', 'Lost reply'))
          expect(await Promise.all([one, duplicateOne, two, duplicateTwo])).toEqual([false, false, true, true])
          const heldRetry = deferred<Record<string, never>>()
          mockRegisterTabPayload.mockReturnValueOnce(heldRetry.promise)
          const retry = drafts.recoverAttempt(first.draft.id)
          expect(await drafts.recoverAttempt(first.draft.id)).toBe(false)
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(3)
          expect(mockRegisterTabPayload.mock.calls[2]![1]).toEqual(firstRequest)
          heldRetry.resolve({})
          expect(await retry).toBe(true)
          expect(view.forTile(tileId).filter(tab => tab.type === TabType.BROWSER).map(tab => tab.id).sort()).toEqual([firstId, secondId].sort())
        }
        finally {
          dispose()
        }
      })
    })

    describe('handleBrowserOpen', () => {
      it('opens the URL that it is given on the host Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: 'w-2', workingDir: '', url: 'http://localhost:5173/' })
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-2')
            expect(req).toMatchObject({
              payload: {
                workingDir: '',
                kind: {
                  case: 'browser',
                  value: { url: 'http://localhost:5173/', networkWorkerId: '' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      it('states the network Worker of a routed tab', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', networkWorkerId: 'w-2' })
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-1')
            expect(req).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: { url: 'about:blank', networkWorkerId: 'w-2' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      // The Worker refuses its own id as the network Worker, so the host's own
      // network states no route.
      it('states no route when the network Worker is the host', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', networkWorkerId: 'w-1' })
            await settle()
            const [, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(req).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: { networkWorkerId: '' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      // Two opens that differ only in their network are two tabs, not one
      // pending attempt.
      it('keeps two opens apart that differ in their network Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            const pending = deferred<object>()
            mockRegisterTabPayload.mockImplementationOnce(() => pending.promise)
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp' })
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', networkWorkerId: 'w-2' })
            await flush()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            pending.resolve({})
            await settle()
          }
          finally {
            dispose()
          }
        })
      })

      // A refused open identifies the kind of tab that failed, and leaves the next
      // click free to try again.
      it('warns that the browser tab did not open, and lets the next click try again', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, view } = setup()
            const refusal = new Error('browsers are disabled on this Worker')
            mockRegisterTabPayload.mockRejectedValueOnce(refusal)
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp' })
            await settle()
            expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot open a browser tab', expect.anything())
            expect(view.all().some(t => t.type === TabType.BROWSER)).toBe(false)

            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp' })
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            expect(view.all().filter(t => t.type === TabType.BROWSER)).toHaveLength(1)
          }
          finally {
            dispose()
          }
        })
      })

      it('warns and registers nothing without a host Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: '', workingDir: '' })
            await settle()
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('no Worker was chosen'))
          }
          finally {
            dispose()
          }
        })
      })

      it('shares pending opens only for the same HTML snapshot when file names match', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            const pending = deferred<Record<string, unknown>>()
            mockRegisterTabPayload.mockImplementationOnce(() => pending.promise)
            const open = (content: Uint8Array) => ops.handleBrowserOpen({
              hostWorkerId: 'w-1',
              workingDir: '/work',
              offline: true,
              initialDocument: {
                source: {
                  case: 'inline',
                  value: { content, mediaType: 'text/html' },
                },
                title: 'index.html',
              },
            })
            const first = new TextEncoder().encode('<p>A</p>')
            const second = new TextEncoder().encode('<p>B</p>')
            open(first)
            open(first)
            open(second)
            await flush()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            expect(mockRegisterTabPayload.mock.calls[1]?.[1]).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: {
                    url: '',
                    networkWorkerId: '',
                    offline: true,
                    initialDocument: {
                      source: {
                        case: 'inline',
                        value: { content: second, mediaType: 'text/html' },
                      },
                    },
                  },
                },
              },
            })
            pending.resolve({})
            await settle()
          }
          finally {
            dispose()
          }
        })
      })

      it('opens offline artifact browser tabs with empty url, empty networkWorkerId, offline true, and distinct dedup keys', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            const pending = deferred<Record<string, unknown>>()
            mockRegisterTabPayload.mockImplementationOnce(() => pending.promise)
            ops.handleBrowserOpen({
              hostWorkerId: 'w-1',
              workingDir: '/tmp',
              offline: true,
              initialDocument: {
                source: {
                  case: 'address',
                  value: {
                    ref: { artifactId: 'html-1', revisionId: 'rev-1' },
                    source: {
                      reference: { case: 'library', value: true },
                    },
                  },
                },
                title: 'Mockup A',
              },
            })
            ops.handleBrowserOpen({
              hostWorkerId: 'w-1',
              workingDir: '/tmp',
              offline: true,
              initialDocument: {
                source: {
                  case: 'address',
                  value: {
                    ref: { artifactId: 'html-2', revisionId: 'rev-2' },
                    source: {
                      reference: { case: 'library', value: true },
                    },
                  },
                },
                title: 'Mockup B',
              },
            })
            await flush()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            expect(mockRegisterTabPayload.mock.calls[0]?.[1]).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: {
                    url: '',
                    networkWorkerId: '',
                    offline: true,
                    initialDocument: { title: 'Mockup A' },
                  },
                },
              },
            })
            pending.resolve({})
            await settle()
          }
          finally {
            dispose()
          }
        })
      })
    })

    it('makes handleFileOpen call RegisterTabPayload with the local path and the originating tab\'s working dir', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          void ops.handleFileOpen('/tmp/nested/myfile.go')
          // Allow the fire-and-forget E2EE call to dispatch.
          await Promise.resolve()
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
          expect(workerId).toBe('w-1')
          // The working dir is the CONTEXT's, not the file's own directory:
          // it is what the worker answers this tab's branch-context questions
          // from (last-tab close, sibling scan, push), so it has to name the
          // repo the user is working in rather than wherever the file sits.
          expect(req).toMatchObject({
            payload: {
              workingDir: '/tmp',
              kind: {
                case: 'file',
                value: { filePath: '/tmp/nested/myfile.go' },
              },
            },
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('registers a message reference, never the pixels, through handleImageOpen', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await Promise.resolve()
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
          expect(workerId).toBe('w-1')
          expect(req).toMatchObject({
            payload: {
              kind: {
                case: 'image',
                value: {
                  agentId: 'agent-a',
                  seq: 42n,
                  imageIndex: 1,
                  title: 'Read',
                },
              },
            },
          })
          expect((req as { payload?: { workingDir?: string } }).payload?.workingDir).toBe('')
          // The whole point of the reference: a screenshot must not reach the
          // tab layer, which the hub sees the identity half of.
          expect(JSON.stringify(req, (_k, v) => typeof v === 'bigint'
            ? String(v)
            : v))
            .not
            .toContain('base64')
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleImageOpen focus the existing tab instead of opening a second one', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          const opened = view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)
          expect(opened).toHaveLength(1)

          mockRegisterTabPayload.mockClear()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)).toHaveLength(1)
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleImageOpen open a separate tab for a different image of the same message', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)).toHaveLength(2)
        }
        finally {
          dispose()
        }
      })
    })

    it('renders no image tab without canonical publication after an uncertain reply', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          mockRegisterTabPayload.mockRejectedValueOnce(new Error('channel closed'))
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          // Publication remains unresolved after this transport failure.
          // Canonical events determine membership in the tab view.
          expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)).toHaveLength(0)
        }
        finally {
          dispose()
        }
      })
    })

    // The routing rule the whole click path rests on. The transcript's copy of
    // an image the agent read from disk is a downsample it sent to its model, so
    // a named path has to reach the FILE viewer instead -- same picture, full
    // resolution, straight off the Worker.
    it('makes handleChatImageOpen open the FILE itself when the provider gives a path', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            filePath: '/repo/shot.png',
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()

          const tabs = view.forWorkspace('ws-test')
          expect(tabs.filter(t => t.type === TabType.IMAGE)).toHaveLength(0)
          const files = tabs.filter(t => t.type === TabType.FILE)
          expect(files).toHaveLength(1)
          expect(files[0]).toMatchObject({ filePath: '/repo/shot.png' })
          // A FILE payload, so a peer resolves it as a path and not as a
          // message reference it would have to fetch an agent message for.
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          const [, req] = mockRegisterTabPayload.mock.calls[0] as [string, Record<string, unknown>]
          expect(req).toMatchObject({
            payload: {
              kind: { case: 'file' },
            },
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleChatImageOpen open an IMAGE tab when the image exists only in the transcript', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          // No filePath: an MCP screenshot, or a Bash whose stdout was a data
          // URI. Nothing on disk to open, so the reference is the only route.
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 3,
            title: 'screenshot',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()

          const tabs = view.forWorkspace('ws-test')
          expect(tabs.filter(t => t.type === TabType.FILE)).toHaveLength(0)
          const images = tabs.filter(t => t.type === TabType.IMAGE)
          expect(images).toHaveLength(1)
          // `index` becomes `imageIndex`, which is what the viewer resolves by.
          expect(images[0]).toMatchObject({ imageAgentId: 'agent-a', imageSeq: 42n, imageIndex: 3 })
        }
        finally {
          dispose()
        }
      })
    })

    // `''` is "no path", not a path. An extractor that fills `filePath` from a
    // field the wire left blank produces one, and routing it to the FILE branch
    // would open a viewer on the empty path -- which the worker refuses, so the
    // user would get a broken tab instead of the picture they clicked.
    it('makes handleChatImageOpen treat an empty path as no path', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            filePath: '',
            title: 'shot',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()

          const tabs = view.forWorkspace('ws-test')
          expect(tabs.filter(t => t.type === TabType.FILE)).toHaveLength(0)
          expect(tabs.filter(t => t.type === TabType.IMAGE)).toHaveLength(1)
        }
        finally {
          dispose()
        }
      })
    })

    // The click site names the Worker, and the focused tile does not get a
    // vote. A tile is focused by a click that BUBBLES from this very button, so
    // on the first click into an unfocused split the focused tile is still the
    // other one -- and registering the payload there writes it on a Worker that
    // has no such agent, leaving a tab that can never resolve.
    it('makes handleChatImageOpen register the image on the agent\'s worker, not the focused tile\'s', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-b',
            seq: 7n,
            index: 1,
            title: 'screenshot',
            workerId: 'w-2',
            workingDir: '/other',
          })
          await flush()

          const images = view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)
          expect(images).toHaveLength(1)
          expect(images[0]).toMatchObject({ workerId: 'w-2', workingDir: undefined })
          const [workerId] = mockRegisterTabPayload.mock.calls[0] as [string, Record<string, unknown>]
          expect(workerId).toBe('w-2')
        }
        finally {
          dispose()
        }
      })
    })

    // Same rule on the FILE branch: the path the agent named lives on the
    // agent's machine, so opening it against the focused tile's Worker asks the
    // wrong host for a file it does not have.
    it('makes handleChatImageOpen open a provider-given path on the agent\'s worker', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-b',
            seq: 7n,
            index: 0,
            filePath: '/other/shot.png',
            title: 'Read',
            workerId: 'w-2',
            workingDir: '/other',
          })
          await flush()

          const files = view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)
          expect(files).toHaveLength(1)
          expect(files[0]).toMatchObject({ filePath: '/other/shot.png', workerId: 'w-2' })
          const [workerId] = mockRegisterTabPayload.mock.calls[0] as [string, Record<string, unknown>]
          expect(workerId).toBe('w-2')
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleFileOpen seed the new tab with the originating tab\'s git group', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view, metadata } = setup()
          // The active agent knows its repo. Stamp the fields the sidebar
          // groups on; without the seed the file tab renders ungrouped until
          // the next git-status refresh reaches it.
          metadata.patch('agent-a', {
            workingDir: '/tmp',
            gitToplevel: '/tmp',
          })
          void ops.handleFileOpen('/tmp/myfile.go')
          await flush()
          const opened = view.forWorkspace('ws-test').find(t => t.type === TabType.FILE)
          expect(opened).toMatchObject({
            gitToplevel: '/tmp',
            workingDir: '/tmp',
          })
        }
        finally {
          dispose()
        }
      })
    })

    // A refused placement added no tab, so the worker must not persist a
    // file-tab path for the id either: the row (and its broadcast to peers)
    // would name a tab no tree holds, and only the hourly reconciler sweep
    // would remove it.
    it('makes handleFileOpen register no path and warn when placement refuses', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup(DEFAULT_SCROLL_STATE, () => true, { unbootstrapped: true })

          void ops.handleFileOpen('/tmp/orphan.go')
          await Promise.resolve()

          // The seeded agent tabs are outside this workspace's tree; the
          // claim is that no FILE tab joined them.
          expect(view.all().some(t => t.type === TabType.FILE), 'nothing was placed').toBe(false)
          expect(mockRegisterTabPayload, 'no phantom row for an unplaced tab id').not.toHaveBeenCalled()
          expect(mockShowWarnToast).toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    // Opening a file from a git filter tab starts it in the diff that tab shows.
    // The mode is what puts the diff-mode toolbar on screen at all, so losing it
    // silently downgrades the open to a plain read of the working copy.
    it('deduplicates a file diff by checkout, parent and mode', async () => {
      await createRoot(async (dispose) => {
        const { ops, view, metadata } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1' })
        const path = '/shared/file.go'
        mockGetGitInfo.mockImplementation(async (_workerId, { path }: { path: string }) => ({
          isGitRepo: true,
          checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
          repoRoot: '/repo-main',
          checkoutRoot: path.startsWith('/other/')
            ? '/other'
            : '/repo',
        }))
        const first = {
          workerId: 'w-1',
          workingDir: '/repo/src',
          parentTabId: 'agent-a',
        }
        const second = { ...first, workingDir: '/repo/other' }
        const otherCheckout = { ...first, workingDir: '/other/src' }
        const held = deferred<Record<string, never>>()
        mockRegisterTabPayload.mockReturnValueOnce(held.promise)
        const pending = ops.handleFileOpen(path, 'staged', first)
        const duplicate = ops.handleFileOpen(path, 'staged', second)
        const independent = ops.handleFileOpen(path, 'staged', otherCheckout)
        await settle()

        expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
        held.resolve({})
        await Promise.all([pending, duplicate, independent])
        const firstTab = view.forWorkspace('ws-test').find(tab => tab.type === TabType.FILE && tab.workingDir === first.workingDir)!
        expect(firstTab.gitToplevel).toBe('/repo')
        // Changing the view does not change the original open's identity.
        metadata.patch(firstTab.id, { fileViewMode: 'working', fileDiffBase: 'head-vs-working' })
        await ops.handleFileOpen(path, 'staged', second)
        await ops.handleFileOpen(path, 'changed', first)
        await ops.handleFileOpen(path, 'staged', { ...first, parentTabId: 'agent-b' })
        await ops.handleFileOpen(path, 'all')
        expect(mockRegisterTabPayload).toHaveBeenCalledTimes(4)
        expect(view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)).toHaveLength(4)
        dispose()
      })
    })

    it('resolves distinct literal Windows directories before comparing checkout keys', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, metadata } = setup()
          publisher.publish(TabType.AGENT, 'parent', { workerId: 'w-1' })
          const dirs = ['C:/Repo/src', 'C:/repo/src']
          for (const [index, workingDir] of dirs.entries()) {
            const id = `file-${index}`
            publisher.publish(TabType.FILE, id, { workerId: 'w-1', parentTabId: 'parent' })
            metadata.patch(id, { filePath: 'C:/same', workingDir })
          }
          mockGetGitInfo.mockResolvedValue({ checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND, checkoutRoot: 'C:/target' })
          mockResolveCheckoutRoots.mockImplementationOnce(async (_, { workingDirs }: { workingDirs: string[] }) => ({
            results: workingDirs.map(workingDir => ({
              workingDir,
              discovery: GitCheckoutDiscovery.WORKTREE_FOUND,
              checkoutRoot: workingDir === dirs[1] ? 'C:/target' : 'C:/other',
            })),
          }))
          const ok = await ops.handleFileOpen('C:/same', 'all', { workerId: 'w-1', workingDir: 'C:/target', parentTabId: 'parent' })
          expect(mockResolveCheckoutRoots.mock.calls[0]![1].workingDirs).toEqual(dirs)
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
          expect(ok).toBe(true)
        }
        finally { dispose() }
      })
    })

    it('cancels a pending directory batch when the file dialog closes', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, metadata } = setup()
          publisher.publish(TabType.AGENT, 'parent', { workerId: 'w-1' })
          for (let i = 0; i < 65; i++) {
            const id = `file-${i}`
            publisher.publish(TabType.FILE, id, { workerId: 'w-1', parentTabId: 'parent' })
            metadata.patch(id, { filePath: '/same', workingDir: `/dir-${i}` })
          }
          const dialog = new AbortController()
          const pending = deferred<{ results: never[] }>()
          const onError = vi.fn()
          mockGetGitInfo.mockResolvedValue({ checkoutDiscovery: GitCheckoutDiscovery.NO_WORKTREE })
          mockResolveCheckoutRoots.mockReturnValueOnce(pending.promise)
          const opening = ops.handleFileOpen('/same', 'all', {
            workerId: 'w-1',
            workingDir: '/repo',
            parentTabId: 'parent',
          }, undefined, { onError, signal: dialog.signal, viewIdentity: () => !dialog.signal.aborted })
          await settle()
          expect(mockResolveCheckoutRoots).toHaveBeenCalledOnce()
          dialog.abort()
          pending.resolve({ results: [] })
          await expect(opening).resolves.toBe(false)
          expect(mockResolveCheckoutRoots.mock.calls[0]![2].signal.aborted).toBe(true)
          expect(mockResolveCheckoutRoots).toHaveBeenCalledOnce()
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
          expect(onError).not.toHaveBeenCalled()
        }
        finally { dispose() }
      })
    })

    it.each([false, true])('reuses a matching sibling beyond a failed chunk with concurrent publication %s', async (late) => {
      await createRoot(async (dispose) => {
        try {
          const { ops, metadata } = setup()
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          const place = (i: number) => {
            const id = `file-${i}`
            publisher.publish(TabType.FILE, id, { workerId: 'w-1', parentTabId: 'agent-a' })
            metadata.patch(id, { filePath: '/same', workingDir: `/dir-${i}` })
          }
          for (let i = 0; i < (late ? 64 : 65); i++)
            place(i)
          mockGetGitInfo.mockResolvedValue({ checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND, checkoutRoot: '/repo' })
          mockResolveCheckoutRoots.mockImplementationOnce(async () => {
            if (late)
              place(64)
            throw new Error('unavailable')
          })
          const ok = await ops.handleFileOpen('/same', 'all', { workerId: 'w-1', workingDir: '/repo', parentTabId: 'agent-a' })
          expect(ok).toBe(true)
          expect(mockResolveCheckoutRoots.mock.calls.map(([, req]) => req.workingDirs.length)).toEqual([64, 1])
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('opens a file diff in the preferred layout, and reads the preference at each open', async () => {
      await createRoot(async (dispose) => {
        try {
          let diffView: 'unified' | 'split' = 'split'
          const { ops } = setup(undefined, undefined, {
            diffView: () => diffView,
          })
          const request = (call: number) => mockRegisterTabPayload.mock.calls[call]?.[1]

          await ops.handleFileOpen('/repo/a.go', 'changed')
          expect(request(0)).toMatchObject({
            creation: {
              presentation: { fileViewMode: TabFileViewMode.SPLIT_DIFF, fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING },
            },
          })

          diffView = 'unified'
          await ops.handleFileOpen('/repo/b.go', 'staged')
          expect(request(1)).toMatchObject({
            creation: {
              presentation: { fileViewMode: TabFileViewMode.UNIFIED_DIFF, fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED },
            },
          })

          // A file without changes shows no diff in either layout.
          diffView = 'split'
          await ops.handleFileOpen('/repo/c.go', 'all')
          expect(request(2)).toMatchObject({
            creation: {
              presentation: { fileViewMode: TabFileViewMode.WORKING },
            },
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('stores the base branch of the checkout in a tab that opens from Branch, and in no other', async () => {
      await createRoot(async (dispose) => {
        try {
          const reviewBaseRef = vi.fn(() => 'refs/heads/release/1.4')
          const { ops } = setup(undefined, undefined, { reviewBaseRef })
          await ops.handleFileOpen('/repo/a.go', 'branch', { workerId: 'w-1', workingDir: '/repo' })
          await ops.handleFileOpen('/repo/b.go', 'changed', { workerId: 'w-1', workingDir: '/repo' })
          expect(reviewBaseRef).toHaveBeenCalledExactlyOnceWith({ workerId: 'w-1', workingDir: '/repo' })
          expect(mockRegisterTabPayload.mock.calls.map(([, request]) => request)).toMatchObject([
            {
              payload: { kind: { value: { filePath: '/repo/a.go', baseRef: 'refs/heads/release/1.4' } } },
              creation: { presentation: { fileViewMode: TabFileViewMode.UNIFIED_DIFF, fileDiffBase: TabFileDiffBase.MERGE_BASE_VS_WORKING } },
            },
            { payload: { kind: { value: { filePath: '/repo/b.go', baseRef: '' } } } },
          ])
        }
        finally {
          dispose()
        }
      })
    })

    it('shows the diff of the branch in a tab that is already open, and only for Branch', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view, addFile, harness } = setup()
          addFile('open-file', '/repo/a.go')
          publisher.presentation(TabType.FILE, 'open-file', { fileViewMode: TabFileViewMode.WORKING })
          const at = { workerId: 'w-1', workingDir: '/repo' }
          await ops.handleFileOpen('/repo/a.go', 'changed', at)
          expect(view.getFileTab('open-file')?.fileViewMode).toBe('working')

          await ops.handleFileOpen('/repo/a.go', 'branch', at)
          expect(view.getFileTab('open-file')).toMatchObject({ fileViewMode: 'unified-diff', fileDiffBase: 'merge-base-vs-working' })
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()

          // The tab shows that diff already, so nothing goes to the Hub.
          const sent = harness.submittedCommands.length
          await ops.handleFileOpen('/repo/a.go', 'branch', at)
          expect(harness.submittedCommands).toHaveLength(sent)
        }
        finally {
          dispose()
        }
      })
    })

    it('changes only the local view of an open tab in an archived workspace', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, metadata, addFile, harness } = setup(undefined, undefined, { isWorkspaceArchived: () => true })
          addFile('open-file', '/repo/a.go')
          const sent = harness.submittedCommands.length
          await ops.handleFileOpen('/repo/a.go', 'branch', { workerId: 'w-1', workingDir: '/repo' })
          expect(metadata.get('open-file')).toMatchObject({ fileViewMode: 'unified-diff', fileDiffBase: 'merge-base-vs-working' })
          expect(harness.submittedCommands).toHaveLength(sent)
        }
        finally {
          dispose()
        }
      })
    })

    it('reuses an open diff after the preferred layout changed', async () => {
      await createRoot(async (dispose) => {
        try {
          let diffView: 'unified' | 'split' = 'unified'
          const { ops, view } = setup(undefined, undefined, {
            diffView: () => diffView,
          })
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          mockGetGitInfo.mockResolvedValue({
            isGitRepo: true,
            checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
            repoRoot: '/repo',
            checkoutRoot: '/repo',
          })
          const at = { workerId: 'w-1', workingDir: '/repo', parentTabId: 'agent-a' }

          await ops.handleFileOpen('/repo/a.go', 'staged', at)
          diffView = 'split'
          await ops.handleFileOpen('/repo/a.go', 'staged', at)

          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          expect(view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)).toHaveLength(1)
        }
        finally {
          dispose()
        }
      })
    })

    it('reuses a hydrated file in the same linked checkout even from another subdirectory', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, selection, metadata } = setup()
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          publisher.publish(TabType.FILE, 'hydrated', { workerId: 'w-1', parentTabId: 'agent-a' })
          metadata.patch('hydrated', { workingDir: '/linked/src', filePath: '/other-repo/file.go' })
          mockGetGitInfo.mockResolvedValue({
            isGitRepo: true,
            checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
            repoRoot: '/main',
            checkoutRoot: '/linked',
          })

          const result = await ops.handleFileOpen('/other-repo/file.go', 'all', {
            workerId: 'w-1',
            workingDir: '/linked/tests',
            parentTabId: 'agent-a',
          })

          expect(result).toBe(true)
          expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('hydrated')
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it.each(['unavailable', 'replaced'] as const)('opens an explicit File when an old matching checkout is %s', async (state) => {
      await createRoot(async (dispose) => {
        try {
          const { ops, metadata, view } = setup()
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          publisher.publish(TabType.FILE, 'previous-file', { workerId: 'w-1', parentTabId: 'agent-a' })
          metadata.patch('previous-file', {
            filePath: '/shared/file.go',
            workingDir: '/previous',
            checkoutRoot: state === 'replaced'
              ? '/healthy'
              : undefined,
          })
          mockGetGitInfo.mockImplementation(async (_workerId, { path }: { path: string }) => {
            if (path === '/previous' && state === 'unavailable')
              throw new Error('Could not inspect the previous checkout.')
            return { isGitRepo: true, checkoutRoot: path, checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND }
          })

          await expect(ops.handleFileOpen('/shared/file.go', 'all', {
            workerId: 'w-1',
            parentTabId: 'agent-a',
            workingDir: '/healthy',
          })).resolves.toBe(true)

          expect(mockGetGitInfo).toHaveBeenCalledWith('w-1', { path: '/previous' })
          expect(mockRegisterTabPayload).toHaveBeenCalledOnce()
          expect(view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)).toHaveLength(2)
        }
        finally {
          dispose()
        }
      })
    })

    it('reuses the navigation target even when the caller observes completion', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, metadata, selection } = setup()
          publisher.publish(TabType.FILE, 'open-file', { workerId: 'w-1', parentTabId: 'agent-a' })
          metadata.patch('open-file', { filePath: '/shared/file.go', workingDir: '/repo' })
          const observer = {
            onError: vi.fn(),
            onObserved: vi.fn(),
          }
          await expect(ops.handleFileOpen('/shared/file.go', 'all', {
            workerId: 'w-1',
            workingDir: '/repo',
          }, undefined, observer)).resolves.toBe(true)

          expect(observer.onObserved).toHaveBeenCalledOnce()
          expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('open-file')
          expect(mockGetGitInfo).not.toHaveBeenCalled()
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    // The Open File dialog offers Top-level beside a parent. A child File for
    // the same path is what navigation selects, and Top-level must not reuse it.
    it('keeps an explicit top-level File apart from the child that navigation reuses', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, metadata, selection, view } = setup()
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          publisher.publish(TabType.FILE, 'open-file', { workerId: 'w-1', parentTabId: 'agent-a' })
          metadata.patch('open-file', { filePath: '/shared/file.go', workingDir: '/repo' })
          mockGetGitInfo.mockResolvedValue({
            isGitRepo: true,
            checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
            checkoutRoot: '/repo',
          })
          const at = { workerId: 'w-1', workingDir: '/repo' }
          const observer = {
            onError: vi.fn(),
            onObserved: vi.fn(),
          }

          await expect(ops.handleFileOpen('/shared/file.go', 'all', at, undefined, observer)).resolves.toBe(true)
          expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('open-file')
          expect(observer.onObserved).toHaveBeenCalledOnce()
          expect(mockGetGitInfo).not.toHaveBeenCalled()

          await expect(ops.handleFileOpen('/shared/file.go', 'all', { ...at, parentTabId: '' }, undefined, observer)).resolves.toBe(true)

          // One checkout probe for the new placement, and one registration for it.
          expect(mockGetGitInfo).toHaveBeenCalledOnce()
          expect(mockRegisterTabPayload).toHaveBeenCalledOnce()
          const files = view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)
          const byParent = new Map(files.map(tab => [tab.parentTabId ?? '', tab.id]))
          expect(byParent.get('agent-a')).toBe('open-file')
          const topLevel = byParent.get('')
          expect(topLevel).toBeDefined()
          expect(topLevel).not.toBe('open-file')
          expect(selection.activeTabForWorkspace('ws-test')?.id).toBe(topLevel)
        }
        finally {
          dispose()
        }
      })
    })

    it('uses the working directory for verified non-Git opens and reports a failed checkout probe', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          mockGetGitInfo.mockResolvedValue({ isGitRepo: false, checkoutDiscovery: GitCheckoutDiscovery.NO_WORKTREE })
          const parent = { workerId: 'w-1', parentTabId: 'agent-a' }
          const file = '/shared/file.go'
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/plain' })).resolves.toBe(true)
          await expect(ops.handleFileOpen('/shared/./file.go', 'all', { ...parent, workingDir: '/plain/./' })).resolves.toBe(true)
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/other' })).resolves.toBe(true)
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)

          const error = new Error('The Worker could not read the working directory.')
          mockGetGitInfo.mockRejectedValueOnce(error)
          const onError = vi.fn()
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/unknown' }, undefined, { onError })).resolves.toBe(false)
          expect(onError).toHaveBeenCalledExactlyOnceWith(error)

          onError.mockClear()
          const diagnostic = 'Git could not read the checkout metadata.'
          mockGetGitInfo.mockResolvedValueOnce({ isGitRepo: false, checkoutDiscovery: GitCheckoutDiscovery.INDETERMINATE, errorHint: diagnostic })
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/damaged' }, undefined, { onError })).resolves.toBe(false)
          expect(onError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ message: diagnostic }))
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
          expect(view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)).toHaveLength(2)

          // An indeterminate reply without text still refuses, with a generic message.
          onError.mockClear()
          mockGetGitInfo.mockResolvedValueOnce({ isGitRepo: false, checkoutDiscovery: GitCheckoutDiscovery.INDETERMINATE })
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/unclassified' }, undefined, { onError })).resolves.toBe(false)
          expect(onError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ message: 'The Worker could not verify the Git checkout for this directory.' }))

          // A worktree result without its root identifies no checkout to place the File in.
          onError.mockClear()
          mockGetGitInfo.mockResolvedValueOnce({ isGitRepo: true, checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND, checkoutRoot: '' })
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/rootless' }, undefined, { onError })).resolves.toBe(false)
          expect(onError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ message: 'The Worker did not report the Git checkout for this directory.' }))
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
          expect(view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)).toHaveLength(2)

          // An intact administrative directory is a verified absence. The hint
          // does not refuse the open, and the normalized directory joins it.
          mockGetGitInfo.mockResolvedValue({ isGitRepo: false, checkoutDiscovery: GitCheckoutDiscovery.NO_WORKTREE, errorHint: 'This operation needs a work tree.' })
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/repo/.git' })).resolves.toBe(true)
          await expect(ops.handleFileOpen(file, 'all', { ...parent, workingDir: '/repo/.git/./' })).resolves.toBe(true)
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(3)
          expect(view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)).toHaveLength(3)
        }
        finally {
          dispose()
        }
      })
    })

    it('keeps one frozen file request across observers and exposes it to a replacement dialog after a lost reply', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, creation, view } = setup()
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          mockGetGitInfo.mockResolvedValue({
            isGitRepo: true,
            checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
            repoRoot: '/main',
            checkoutRoot: '/linked',
          })
          const firstReply = deferred<Record<string, never>>()
          mockRegisterTabPayload.mockReturnValueOnce(firstReply.promise)

          const firstView = {}
          const concurrentView = {}
          const firstError = vi.fn()
          const concurrentError = vi.fn()
          const open = (workingDir: string, viewIdentity: () => object, onError: (error: unknown) => void) =>
            ops.handleFileOpen('/other-repo/file.go', 'staged', {
              workerId: 'w-1',
              workingDir,
              parentTabId: 'agent-a',
            }, undefined, { viewIdentity, onError })
          const first = open('/linked/src', () => firstView, firstError)
          const concurrent = open('/linked/tests', () => concurrentView, concurrentError)
          await settle()
          firstReply.reject(new ChannelError('transport', 'first reply lost'))
          await expect(Promise.all([first, concurrent])).resolves.toEqual([false, false])
          expect(firstError).toHaveBeenCalledOnce()
          expect(concurrentError).toHaveBeenCalledOnce()
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)

          const replacementView = {}
          const replacementError = vi.fn()
          mockRegisterTabPayload.mockRejectedValueOnce(new ChannelError('transport', 'replacement reply lost'))
          await expect(open('/linked/docs', () => replacementView, replacementError)).resolves.toBe(false)
          expect(replacementError).toHaveBeenCalledOnce()
          expect(creation.hasUnresolvedFileOpen(replacementView)).toBe(true)

          const observed = vi.fn()
          await expect(creation.retryFileOpen({
            viewIdentity: () => replacementView,
            onError: replacementError,
            onObserved: observed,
          })).resolves.toBe(true)
          expect(observed).toHaveBeenCalledOnce()
          expect(creation.hasUnresolvedFileOpen(replacementView)).toBe(false)

          const requests = mockRegisterTabPayload.mock.calls.map(([, request]) =>
            toBinary(RegisterTabPayloadRequestSchema, request as RegisterTabPayloadRequest),
          )
          expect(requests).toHaveLength(3)
          expect(requests[1]).toEqual(requests[0])
          expect(requests[2]).toEqual(requests[0])
          const files = view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)
          expect(files).toHaveLength(1)
          expect(files[0]).toMatchObject({ workingDir: '/linked/src', gitToplevel: '/linked', parentTabId: 'agent-a' })
        }
        finally {
          dispose()
        }
      })
    })

    // A definitive input refusal ends the attempt. The same dialog then sends a
    // corrected path under a new identity instead of replaying the refused one.
    it('clears an unresolved file open after the Worker refuses its input', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, creation, view } = setup()
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          mockGetGitInfo.mockResolvedValue({
            isGitRepo: true,
            checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
            repoRoot: '/main',
            checkoutRoot: '/linked',
          })
          const dialog = {}
          const onError = vi.fn()
          const open = (filePath: string) => ops.handleFileOpen(filePath, 'staged', {
            workerId: 'w-1',
            workingDir: '/linked/src',
            parentTabId: 'agent-a',
          }, undefined, {
            viewIdentity: () => dialog,
            onError,
          })

          mockRegisterTabPayload.mockRejectedValueOnce(new ChannelError('rpc', 'The path is not readable.', { code: Code.InvalidArgument }))
          await expect(open('/other-repo/refused.md')).resolves.toBe(false)
          expect(onError).toHaveBeenCalledOnce()
          expect(creation.hasUnresolvedFileOpen(dialog)).toBe(false)

          await expect(open('/other-repo/corrected.md')).resolves.toBe(true)

          const requests = mockRegisterTabPayload.mock.calls.map(([, request]) => request as RegisterTabPayloadRequest)
          expect(requests).toHaveLength(2)
          expect(requests[1]!.creation?.tabId).not.toBe(requests[0]!.creation?.tabId)
          expect(requests.map(request => request.payload?.kind)).toMatchObject([
            {
              case: 'file',
              value: { filePath: '/other-repo/refused.md' },
            },
            {
              case: 'file',
              value: { filePath: '/other-repo/corrected.md' },
            },
          ])
          expect(view.forWorkspace('ws-test').filter(tab => tab.type === TabType.FILE)).toMatchObject([
            { filePath: '/other-repo/corrected.md' },
          ])
        }
        finally {
          dispose()
        }
      })
    })

    it('opens a file from a git filter tab in the diff view that tab names', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          void ops.handleFileOpen('/tmp/staged.go', 'staged')
          await flush()
          const opened = view.forWorkspace('ws-test').find(t => t.type === TabType.FILE)
          expect(opened).toMatchObject({
            fileViewMode: 'unified-diff',
            fileDiffBase: 'head-vs-staged',
            fileOpenSource: 'staged',
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('inspects then calls CloseTab without an answer when handleTabClose runs on a FILE tab', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-1', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-1')!
          // Worker reports the FILE close has siblings (or is not in a
          // worktree), so shouldPrompt=false and nobody asks the user. The
          // close says so — same shape as the AGENT / TERMINAL no-prompt path.
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          const ok = await ops.handleTabClose(tab)
          expect(ok).toBe(true)
          await Promise.resolve()
          expect(mockInspectLastTabClose).toHaveBeenCalledTimes(1)
          expect(mockCloseTab).toHaveBeenCalledTimes(1)
          const [workerId, req] = mockCloseTab.mock.calls[0] ?? []
          expect(workerId).toBe('w-1')
          expect((req as { tab: { tabType: TabType, tabId: string } }).tab).toEqual({ tabType: TabType.FILE, tabId: 'file-1' })
          expect((req as { worktreeAction: WorktreeAction }).worktreeAction).toBe(WorktreeAction.UNSPECIFIED)
        }
        finally {
          dispose()
        }
      })
    })

    const RUNNING_PROCESS: TabBusyReason = {
      kind: 'terminal-processes',
      // Through the generated schema: a conditional type over this union does
      // not distribute, so the cast it replaces resolved to `never` and checked
      // the fixture against nothing.
      processes: [
        create(TerminalProcessSchema, { pid: 51234, name: 'node' }),
      ],
      totalCount: 1,
    }

    describe('a Computer tab', () => {
      const IN_USE: TabBusyReason = { kind: 'computer-use', recordings: 'saved', applications: false }

      function setupComputer(busyReason: TabBusyReason | null, onTabsClosed?: Parameters<typeof useTabOperations>[0]['onTabsClosed']) {
        const pane = setup(undefined, undefined, { busyReason, ...(onTabsClosed ? { onTabsClosed } : {}) })
        addTestTab({ type: TabType.COMPUTER, id: 'computer-1', tileId: pane.tileId, position: 'z', workerId: 'w-1' })
        const isOpen = () => pane.view.all().some(tab => tab.id === 'computer-1')
        return { ...pane, isOpen, tab: pane.view.getById(TabType.COMPUTER, 'computer-1')! }
      }

      it.each([[false], [true]])('asks when the close deletes something, and the answer %s decides', async (confirmed) => {
        await createRoot(async (dispose) => {
          try {
            const { isOpen, ops, tab } = setupComputer(IN_USE)
            const closing = ops.handleTabClose(tab)
            await flush()
            expect(ops.busyTabConfirmDialog.value()!.reason).toEqual(IN_USE)
            expect(isOpen()).toBe(true)
            ops.busyTabConfirmDialog.value()!.resolve(confirmed)
            expect(await closing).toBe(confirmed)
            await flush()
            expect(isOpen()).toBe(!confirmed)
            expect(mockShowWarnToast).not.toHaveBeenCalled()
            // A Computer tab has no folder, so nobody asks about its checkout.
            expect(mockInspectLastTabClose).not.toHaveBeenCalled()
          }
          finally {
            dispose()
          }
        })
      })

      it('closes at once when nothing gets lost, and offers to open it again', async () => {
        await createRoot(async (dispose) => {
          try {
            const onTabsClosed = vi.fn()
            const { isOpen, ops, tab } = setupComputer(null, onTabsClosed)
            expect(await ops.handleTabClose(tab)).toBe(true)
            await flush()
            expect(ops.busyTabConfirmDialog.value()).toBeNull()
            expect(isOpen()).toBe(false)
            expect(onTabsClosed).toHaveBeenCalledExactlyOnceWith('ws-test', [expect.anything()], { showUndoToast: true })
          }
          finally {
            dispose()
          }
        })
      })
    })

    it('asks before closing a tab that is running work, and cancel leaves it open', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal, handleTerminalClose } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-busy')
          const tab = view.getById(TabType.TERMINAL, 'term-busy')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          const dlg = ops.busyTabConfirmDialog.value()
          expect(dlg).not.toBeNull()
          expect(dlg!.reason).toEqual(RUNNING_PROCESS)
          dlg!.resolve(false)

          expect(await closePromise).toBe(false)
          await flush()
          expect(view.all().some(t => t.id === 'term-busy')).toBe(true)
          expect(handleTerminalClose).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('closes the tab when the user confirms', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal, handleTerminalClose } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-confirm')
          const tab = view.getById(TabType.TERMINAL, 'term-confirm')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          ops.busyTabConfirmDialog.value()!.resolve(true)

          expect(await closePromise).toBe(true)
          // The commit phase is deferred to a microtask, so the teardown lands
          // after handleTabClose resolves.
          await flush()
          expect(handleTerminalClose).toHaveBeenCalledWith('term-confirm', NO_WORKTREE_CHOICE, 'w-1')
        }
        finally {
          dispose()
        }
      })
    })

    it('closes an idle tab with no prompt at all', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal } = setup()
          addTerminal('term-idle')
          const tab = view.getById(TabType.TERMINAL, 'term-idle')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          expect(await ops.handleTabClose(tab)).toBe(true)
          expect(ops.busyTabConfirmDialog.value()).toBeNull()
        }
        finally {
          dispose()
        }
      })
    })

    it('raises only the worktree prompt when the busy tab is also the last one', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, addTerminal, view } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-last-busy')
          const tab = view.getById(TabType.TERMINAL, 'term-last-busy')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          // The two prompts are mutually exclusive and the worktree one wins,
          // because one click must not answer two dialogs.
          expect(ops.busyTabConfirmDialog.value()).toBeNull()
          expect(ops.lastTabConfirmDialog.value()).not.toBeNull()
          // It wins by ABSORBING the busy fact, not by dropping it. That dialog
          // offers "Delete Worktree", and the user picking it is the one who
          // most needs to hear that a process is still writing into that
          // directory -- BranchStatusInfo only counts the tab.
          expect(ops.lastTabConfirmDialog.value()!.busyReason).toEqual(RUNNING_PROCESS)
          ops.lastTabConfirmDialog.value()!.resolve({ kind: 'cancel' })
          expect(await closePromise).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })

    it('skips the busy prompt when the caller already asked', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-bulk')
          const tab = view.getById(TabType.TERMINAL, 'term-bulk')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          // The bulk close listed every busy tab up front and the user answered
          // for all of them; asking again per tab would ask the same question
          // twice.
          expect(await ops.handleTabClose(tab, { skipBusyConfirm: true })).toBe(true)
          expect(ops.busyTabConfirmDialog.value()).toBeNull()
        }
        finally {
          dispose()
        }
      })
    })

    it('opens the last-tab dialog when handleTabClose runs on a FILE tab and shouldPrompt=true', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-last', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-last')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

          // Cancel the dialog. The FILE tab must remain and no worker
          // revoke must fire — regression guard for the original bug
          // where FILE closes skipped the inspect+confirm entirely and
          // there was nothing to cancel.
          const closePromise = ops.handleTabClose(tab)
          await flush()
          const dlg = ops.lastTabConfirmDialog.value()
          expect(dlg).not.toBeNull()
          dlg!.resolve({ kind: 'cancel' })
          const ok = await closePromise
          expect(ok).toBe(false)
          expect(view.all().some(t => t.id === 'file-last')).toBe(true)
          expect(mockCloseTab).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('forwards WorktreeAction.KEEP to CloseTab when handleTabClose gets close-anyway for a FILE tab', async () => {
      // Counterpart to the schedule-delete test below: the user chose
      // to close the last FILE tab but keep the worktree on disk.
      // CloseTab must still fire (the row + worktree link
      // need to come down) with KEEP so the worker side leaves the
      // worktree alone — same shape as the AGENT/TERMINAL close-anyway
      // path.
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-keep', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-keep')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          ops.lastTabConfirmDialog.value()!.resolve({ kind: 'close-anyway' })
          const ok = await closePromise
          expect(ok).toBe(true)
          await Promise.resolve()
          expect(mockCloseTab).toHaveBeenCalledTimes(1)
          const [, req] = mockCloseTab.mock.calls[0] ?? []
          expect((req as { worktreeAction: WorktreeAction }).worktreeAction).toBe(WorktreeAction.KEEP)
          expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worktree will be removed')
        }
        finally {
          dispose()
        }
      })
    })

    it('forwards WorktreeAction.REMOVE to CloseTab when handleTabClose gets schedule-delete for a FILE tab', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-delete', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-delete')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true, headCommit: REVIEWED_HEAD })
          mockCloseTab.mockImplementationOnce(answerCloseTab({
            worktreeRemoval: WorktreeRemovalOutcome.REMOVED,
            branchCleanup: { branchName: 'feature/login' },
          }))

          const closePromise = ops.handleTabClose(tab)
          await flush()
          ops.lastTabConfirmDialog.value()!.resolve({
            kind: 'schedule-delete',
            expectedHeadCommit: REVIEWED_HEAD,
            force: false,
            reviewedForceReasons: [],
          })
          const ok = await closePromise
          expect(ok).toBe(true)
          await Promise.resolve()
          expect(mockCloseTab).toHaveBeenCalledTimes(1)
          const [, req] = mockCloseTab.mock.calls[0] ?? []
          expect((req as { worktreeAction: WorktreeAction }).worktreeAction).toBe(WorktreeAction.REMOVE)
          expect((req as { expectedHeadCommit?: string }).expectedHeadCommit).toBe(REVIEWED_HEAD)
          expect((req as { forceWorktreeRemoval?: boolean }).forceWorktreeRemoval).toBe(false)
          // The report is the worker's verdict, not an optimistic promise at
          // click time: the toast follows the REMOVED outcome the close
          // response carries, and names the deleted branch.
          await settle()
          expect(mockShowInfoToast).toHaveBeenCalledWith('Worktree and branch feature/login removed')
          expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worktree will be removed')
          expect(mockShowWarnToast).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('renders no file tab without canonical publication after a registration transport failure', async () => {
      await createRoot(async (dispose) => {
        try {
          mockRegisterTabPayload.mockImplementationOnce(() => Promise.reject(new Error('e2ee failure')))
          const { view, ops } = setup()
          void ops.handleFileOpen('/tmp/myfile.go')
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(false)
          await settle()
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })
  })

  it('marks a tab as closing during decide phase, then clears once inspect resolves', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        const key = `${TabType.AGENT}:agent-a`

        let resolveInspect!: (value: { shouldPrompt: boolean }) => void
        mockInspectLastTabClose.mockImplementationOnce(() => new Promise((resolve) => {
          resolveInspect = resolve as typeof resolveInspect
        }))

        const closePromise = ops.handleTabClose(tab)
        expect(ops.closingTabKeys().has(key)).toBe(true)
        expect(handleAgentClose).not.toHaveBeenCalled()

        resolveInspect({ shouldPrompt: false })
        await closePromise

        // Decide phase done: spinner cleared, commit phase already ran.
        expect(ops.closingTabKeys().has(key)).toBe(false)
        expect(handleAgentClose).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('marks the parent and its children as closing until the review opens, and again while the close commits', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
        publisher.publish(TabType.AGENT, 'agent-c', { workerId: 'w-1' })
        const keys = ['agent-a', 'agent-b'].map(id => `${TabType.AGENT}:${id}`)
        const closing = () => [...ops.closingTabKeys()].sort()
        const review = makeReviewedCheckout('agent-a')
        const inspection = deferred<typeof review>()
        mockInspectTabsClose.mockReturnValueOnce(inspection.promise).mockResolvedValue(review)

        const cancelled = ops.handleTabClose(view.getAgentTab('agent-a')!)
        await settle()
        expect(ops.closeTree()).toBeNull()
        expect(closing()).toEqual(keys)
        inspection.resolve(review)
        await settle()
        expect(ops.closeTree()?.kind).toBe('close')
        expect(closing(), 'the open dialog shows the state now').toEqual([])
        ops.closeTree()!.cancel()
        await expect(cancelled).resolves.toBe(false)
        expect(closing()).toEqual([])

        const commit = deferred<ReturnType<typeof committedOutcome>>()
        harness.onCommit = vi.fn(() => commit.promise)
        const closed = ops.handleTabClose(view.getAgentTab('agent-a')!)
        await settle()
        const tree = ops.closeTree()!
        if (tree.kind !== 'close')
          throw new Error('expected close review')
        const confirmation = tree.confirm(new Set())
        await settle()
        expect(closing()).toEqual(keys)
        commit.resolve(committedOutcome())
        await confirmation
        await expect(closed).resolves.toBe(true)
        expect(closing()).toEqual([])
      }
      finally {
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it('marks a Computer tab below a closing parent, and shows its use in the review without a question about a checkout', async () => {
    await createRoot(async (dispose) => {
      try {
        const IN_USE: TabBusyReason = { kind: 'computer-use', recordings: false, applications: true }
        const { view, ops } = setup(undefined, undefined, { busyReason: IN_USE })
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.COMPUTER, 'computer-1', { workerId: 'w-1', parentTabId: 'agent-a' })
        mockInspectTabsClose.mockResolvedValue(makeReviewedCheckout('agent-a'))

        const closed = ops.handleTabClose(view.getAgentTab('agent-a')!)
        expect([...ops.closingTabKeys()].sort()).toEqual([`${TabType.AGENT}:agent-a`, `${TabType.COMPUTER}:computer-1`].sort())
        await settle()
        const tree = ops.closeTree()!
        if (tree.kind !== 'close')
          throw new Error('expected close review')
        expect(tree.review.tabs.map(tab => tab.id).sort()).toEqual(['agent-a', 'computer-1'])
        expect(tree.review.busy.map(({ tab, reason }) => [tab.id, reason])).toContainEqual(['computer-1', IN_USE])
        expect(mockInspectTabsClose.mock.calls.map(([, request]) => request.tabs)).toEqual([[{ tabType: TabType.AGENT, tabId: 'agent-a' }]])
        await tree.confirm(new Set())
        await expect(closed).resolves.toBe(true)
        expect(view.all().some(tab => tab.id === 'computer-1' || tab.id === 'agent-a')).toBe(false)
      }
      finally {
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it('keeps a child marked while its own close still runs after the close of its parent was cancelled', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
        const childKey = `${TabType.AGENT}:agent-b`
        const own = deferred<{ shouldPrompt: boolean }>()
        mockInspectLastTabClose.mockReturnValueOnce(own.promise)
        mockInspectTabsClose.mockResolvedValue(makeReviewedCheckout('agent-a'))

        const child = ops.handleTabClose(view.getAgentTab('agent-b')!)
        const parent = ops.handleTabClose(view.getAgentTab('agent-a')!)
        await settle()
        ops.closeTree()!.cancel()
        await expect(parent).resolves.toBe(false)
        expect([...ops.closingTabKeys()]).toEqual([childKey])

        own.resolve({ shouldPrompt: false })
        await child
        expect(ops.closingTabKeys().has(childKey)).toBe(false)
      }
      finally {
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it('closes a nested tab without an answer when Git confirmation is absent', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false, target: LastTabCloseTarget.NONE })

        await ops.handleTabClose(tab)

        expect(ops.lastTabConfirmDialog.value()).toBeNull()
        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', NO_WORKTREE_CHOICE, 'w-1')
      }
      finally {
        dispose()
      }
    })
  })

  it('closes the tab also when the Worker cannot say whether the folder is a scratch folder', async () => {
    await createRoot(async (dispose) => {
      try {
        const onScratchClosed = vi.fn()
        const { view, ops } = setup(undefined, undefined, { onScratchClosed })
        mockListAgents.mockRejectedValueOnce(new Error('the Worker is offline'))
        expect(await ops.handleTabClose(view.getAgentTab('agent-a')!)).toBe(true)
        expect(onScratchClosed).not.toHaveBeenCalled()
      }
      finally {
        mockListAgents.mockReset()
        dispose()
      }
    })
  })

  it('reports the retained path when the Worker confirms Scratch before the tab hydrates', async () => {
    await createRoot(async (dispose) => {
      try {
        const onScratchClosed = vi.fn()
        const { view, ops, harness } = setup(undefined, undefined, { onScratchClosed })
        const tab = view.getAgentTab('agent-a')!
        expect(tab.scratchId).toBeUndefined()
        const retained = deferred<{ agents: { id: string, workerId: string, scratchId: string, workingDir: string }[] }>()
        mockListAgents.mockReturnValueOnce(retained.promise)
        const commit = vi.fn(async () => committedOutcome())
        harness.onCommit = commit
        const closing = ops.handleTabClose(tab)
        await settle()
        expect(commit).not.toHaveBeenCalled()
        retained.resolve({
          agents: [
            {
              id: 'agent-a',
              workerId: 'w-1',
              scratchId: 'saved',
              workingDir: '/saved',
            },
          ],
        })
        expect(await closing).toBe(true)
        expect(onScratchClosed).toHaveBeenCalledExactlyOnceWith('ws-test', 'w-1', '/saved')
      }
      finally {
        mockListAgents.mockReset()
        dispose()
      }
    })
  })

  it.each([
    ['a scratch terminal', 'saved', ['/saved']],
    ['an ordinary terminal', '', []],
  ])('asks the Worker for the folder of %s that is not hydrated', async (_label, scratchId, reported) => {
    await createRoot(async (dispose) => {
      try {
        const onScratchClosed = vi.fn()
        const { view, ops, harness, addTerminal } = setup(undefined, undefined, { onScratchClosed })
        addTerminal('term-scratch')
        mockListTerminals.mockResolvedValueOnce({
          terminals: [{ terminalId: 'term-scratch', scratchId, workingDir: '/saved' }],
        })
        harness.onCommit = async () => committedOutcome()
        expect(await ops.handleTabClose(view.getTerminalTab('term-scratch')!)).toBe(true)
        expect(mockListTerminals).toHaveBeenCalledExactlyOnceWith('w-1', { tabIds: ['term-scratch'] })
        expect(onScratchClosed.mock.calls.map(call => call[2])).toEqual(reported)
      }
      finally {
        mockListTerminals.mockReset()
        dispose()
      }
    })
  })

  it('reports the retained Scratch path from hydrated metadata when the Worker is offline', async () => {
    await createRoot(async (dispose) => {
      try {
        const onScratchClosed = vi.fn()
        const { view, ops, metadata, harness } = setup(undefined, () => false, { onScratchClosed })
        metadata.patch('agent-a', { scratchId: 'saved', workingDir: '/saved' })
        mockInspectLastTabClose.mockRejectedValueOnce(new ChannelError('transport', 'channel closed by server'))
        harness.onCommit = async () => committedOutcome()
        expect(await ops.handleTabClose(view.getAgentTab('agent-a')!)).toBe(true)
        expect(onScratchClosed).toHaveBeenCalledExactlyOnceWith('ws-test', 'w-1', '/saved')
      }
      finally {
        dispose()
      }
    })
  })

  it('dialog cancel path: tab stays, handler not invoked, spinner cleared', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, handleTerminalClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        const key = `${TabType.AGENT}:agent-a`
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

        // Simulate the dialog resolving cancel as soon as it's opened.
        const closePromise = ops.handleTabClose(tab)
        // Wait for the handler to open the dialog; the dialog handle's
        // value() holds the resolve fn.
        await flush()
        const dlg = ops.lastTabConfirmDialog.value()
        expect(dlg).not.toBeNull()
        dlg!.resolve({ kind: 'cancel' })
        await closePromise

        expect(view.all().some(t => t.id === 'agent-a')).toBe(true)
        expect(handleAgentClose).not.toHaveBeenCalled()
        expect(handleTerminalClose).not.toHaveBeenCalled()
        expect(ops.closingTabKeys().has(key)).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it.each([
    'cancel',
    'retry',
    'changed',
    'removed',
    'replacement',
    'cancel submitted',
    'reinspect failed',
    'opt-out',
  ])('keeps one active pin choice through %s', async (scenario) => {
    await createRoot(async (dispose) => {
      try {
        const held = deferred<{ kind: 'unknown', batchId: string, pinId: string }>()
        const pins = {
          preparePin: vi.fn(() => held.promise),
          retryPinEdit: vi.fn(async () => committedOutcome()),
          hasPin: () => scenario !== 'removed',
          forWorkspace: () => [],
        }
        const { view, ops, handleAgentClose } = setup(undefined, undefined, { pins })
        const tab = view.getAgentTab('agent-a')!
        const status = create(InspectLastTabCloseResponseSchema, { shouldPrompt: true, target: LastTabCloseTarget.WORKTREE, worktreePath: '/checkout' })
        mockInspectLastTabClose.mockResolvedValueOnce(status).mockResolvedValueOnce(scenario === 'changed'
          ? { ...status, headCommit: 'new' }
          : status)
        const close = ops.handleTabClose(tab)
        await settle()
        const dialog = ops.lastTabConfirmDialog.value()!
        const first = dialog.keep!(true)
        void dialog.keep!(true)
        expect(pins.preparePin).toHaveBeenCalledOnce()
        expect(ops.lastTabConfirmDialog.value()?.pinPending).toBe(true)
        if (scenario === 'cancel')
          dialog.resolve({ kind: 'cancel' })
        if (scenario === 'opt-out')
          held.reject(new Error('offline'))
        else
          held.resolve({ kind: 'unknown', batchId: 'batch', pinId: 'pin' })
        await first
        expect(handleAgentClose).not.toHaveBeenCalled()
        if (scenario === 'cancel') {
          expect(await close).toBe(false)
          return
        }
        if (scenario === 'opt-out') {
          expect(ops.lastTabConfirmDialog.value()?.pinError).toContain('offline')
          await dialog.keep!(false)
        }
        else {
          expect(ops.lastTabConfirmDialog.value()?.retryBatchId).toBe('batch')
          const submitted = deferred<LayoutCommandOutcome>()
          pins.retryPinEdit.mockReturnValueOnce(submitted.promise)
          const retry = dialog.keep!(true)
          void dialog.keep!(true)
          dialog.resolve({ kind: 'close-anyway' })
          expect(ops.lastTabConfirmDialog.value()?.pinPending).toBe(true)
          expect(handleAgentClose).not.toHaveBeenCalled()
          if (scenario === 'reinspect failed') {
            mockInspectLastTabClose.mockReset().mockRejectedValueOnce(new Error('reinspection unavailable'))
          }
          if (scenario === 'cancel submitted')
            dialog.resolve({ kind: 'cancel' })
          if (scenario === 'replacement') {
            const next = ops.handleTabClose(view.getAgentTab('agent-b')!)
            await settle()
            const replacement = ops.lastTabConfirmDialog.value()!
            expect(replacement.tabId).toBe('agent-b')
            expect(replacement.resolve).not.toBe(dialog.resolve)
            const second = deferred<{ kind: 'unknown', batchId: string, pinId: string }>()
            pins.preparePin.mockReturnValueOnce(second.promise)
            const newKeep = replacement.keep!(true)
            submitted.resolve(committedOutcome())
            await retry
            expect(ops.lastTabConfirmDialog.value()?.pinPending).toBe(true)
            expect(ops.lastTabConfirmDialog.value()?.resolve).toBe(replacement.resolve)
            replacement.resolve({ kind: 'cancel' })
            second.resolve({ kind: 'unknown', batchId: 'other', pinId: 'second' })
            await newKeep
            expect(await next).toBe(false)
          }
          submitted.resolve(committedOutcome())
          await retry
          if (scenario === 'cancel submitted' || scenario === 'replacement') {
            expect(await close).toBe(false)
            expect(handleAgentClose).not.toHaveBeenCalled()
            return
          }
          if (scenario === 'reinspect failed') {
            expect(ops.lastTabConfirmDialog.value()?.pinError).toContain('reinspection unavailable')
            expect(handleAgentClose).not.toHaveBeenCalled()
            expect(mockCloseTab).not.toHaveBeenCalled()
            dialog.resolve({ kind: 'cancel' })
            expect(await close).toBe(false)
            return
          }
          expect(pins.retryPinEdit).toHaveBeenCalledExactlyOnceWith('batch')
        }
        if (scenario === 'changed' || scenario === 'removed') {
          expect(handleAgentClose).not.toHaveBeenCalled()
          dialog.resolve({ kind: 'cancel' })
          expect(await close).toBe(false)
          return
        }
        expect(await close).toBe(true)
        expect(handleAgentClose).toHaveBeenCalledTimes(1)
      }
      finally {
        mockInspectLastTabClose.mockReset()
        dispose()
      }
    })
  })

  it('dialog close-anyway path: commit runs with KEEP', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

        const closePromise = ops.handleTabClose(tab)
        await flush()
        ops.lastTabConfirmDialog.value()!.resolve({ kind: 'close-anyway' })
        await closePromise

        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', KEEP_WORKTREE, 'w-1')
      }
      finally {
        dispose()
      }
    })
  })

  it.each([
    { removal: WorktreeRemovalOutcome.REMOVED, current: true, notify: true },
    { removal: WorktreeRemovalOutcome.STILL_REFERENCED, current: true, notify: false },
    { removal: WorktreeRemovalOutcome.REMOVED, current: false, notify: false },
  ])('refreshes a pin only after confirmed last-tab removal ($removal, current $current)', async ({ removal, current, notify }) => {
    await createRoot(async (dispose) => {
      try {
        const onCheckoutRemoved = vi.fn()
        const { view, ops, handleAgentClose, harness } = setup(undefined, undefined, { onCheckoutRemoved, emptyWorkspace: true })
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        harness.onCommit = async () => committedOutcome()
        mockInspectLastTabClose.mockResolvedValueOnce({
          shouldPrompt: true,
          target: LastTabCloseTarget.WORKTREE,
          worktreePath: '/linked',
          worktreeId: 'wt-1',
          headCommit: REVIEWED_HEAD,
        })
        handleAgentClose.mockImplementationOnce(async () => {
          if (!current)
            installTestLayoutBridge({ rootTileId: 'other' })
          return create(TabCloseOutcomeSchema, { worktreeRemoval: removal })
        })
        const closing = ops.handleTabClose(view.getAgentTab('agent-a')!)
        await flush()
        ops.lastTabConfirmDialog.value()!.resolve({
          kind: 'schedule-delete',
          expectedHeadCommit: REVIEWED_HEAD,
          force: false,
          reviewedForceReasons: [],
        })
        expect(onCheckoutRemoved).not.toHaveBeenCalled()
        expect(await closing).toBe(true)
        expect(handleAgentClose).toHaveBeenCalledOnce()
        if (notify)
          expect(onCheckoutRemoved).toHaveBeenCalledExactlyOnceWith('w-1', '/linked')
        else
          expect(onCheckoutRemoved).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('dialog schedule-delete path: commit runs with REMOVE', async () => {
    await createRoot(async (dispose) => {
      try {
        const onCheckoutRemoved = vi.fn()
        const { view, ops, handleAgentClose } = setup(undefined, undefined, { onCheckoutRemoved })
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        // The dialog resolves the commit of the response that the user saw last,
        // which a refresh after a push can change, so the close pins that one
        // and not the first inspection's.
        mockInspectLastTabClose.mockResolvedValueOnce({
          shouldPrompt: true,
          target: LastTabCloseTarget.WORKTREE,
          worktreeId: 'wt-1',
          worktreePath: '/linked',
          headCommit: 'c1',
        })
        handleAgentClose.mockResolvedValue(create(TabCloseOutcomeSchema, {
          worktreeRemoval: WorktreeRemovalOutcome.REMOVED,
          branchCleanup: { branchName: 'feature/login', keptReason: 'Another worktree has this branch checked out.' },
        }))

        const closePromise = ops.handleTabClose(tab)
        await flush()
        expect(handleAgentClose).not.toHaveBeenCalled()
        ops.lastTabConfirmDialog.value()!.resolve({
          kind: 'schedule-delete',
          expectedHeadCommit: 'c2',
          force: true,
          reviewedForceReasons: ['The worktree has uncommitted or untracked changes'],
        })
        await closePromise

        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', {
          action: WorktreeAction.REMOVE,
          expectedHeadCommit: 'c2',
          force: true,
          reviewedForceReasons: ['The worktree has uncommitted or untracked changes'],
        }, 'w-1')
        // The single-tab close reports the worker's REAL outcome when it lands,
        // through the same mapper the Delete Branch dialog uses. It no longer
        // promises a removal at click time -- which left STILL_REFERENCED and a
        // degrade-to-KEEP silently contradicting what the user was told.
        await settle()
        expect(mockShowInfoToast).toHaveBeenCalledWith('Worktree removed')
        expect(onCheckoutRemoved).toHaveBeenCalledExactlyOnceWith('w-1', '/linked')
        expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worktree will be removed')
        expect(mockShowWarnToast).toHaveBeenCalledWith('Kept branch feature/login. Another worktree has this branch checked out.')
      }
      finally {
        dispose()
      }
    })
  })

  it('inspect error: toast shown, handler not invoked, spinner cleared', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const agentTab = view.getById(TabType.AGENT, 'agent-a')!
        const err = new Error('boom')
        mockInspectLastTabClose.mockRejectedValueOnce(err)

        await ops.handleTabClose(agentTab)

        expect(ops.closingTabKeys().has(`${TabType.AGENT}:agent-a`)).toBe(false)
        expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to prepare tab close', err)
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  /**
   * The offline close. A registered-but-OFFLINE worker never reaches a connect
   * code here: the hub tears down the channels its stream was carrying, so the
   * inspect rejects with a transport `ChannelError`. Before `isWorkerUnreachable`
   * matched that shape the close was refused with "Failed to prepare tab close",
   * and a user whose laptop was asleep could not retire the tab at all.
   *
   * The transport shape alone is NOT enough -- see the two tests below. It
   * takes a positive offline reading from the worker list, which is what
   * `workerOnlineState` supplies here.
   */
  it('offline worker: tombstones the tab without an answer instead of refusing the close', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup(DEFAULT_SCROLL_STATE, () => false)
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockRejectedValueOnce(
          new ChannelError('transport', 'channel closed by server'),
        )

        expect(await ops.handleTabClose(tab)).toBe(true)

        expect(mockShowWarnToast).not.toHaveBeenCalledWith('Failed to prepare tab close', expect.anything())
        expect(mockShowInfoToast).toHaveBeenCalledWith('Worker is unreachable; removing the tab without closing it.')
        // No answer: the inspection failed, so the dialog asked nothing.
        // (`handleAgentClose` is the seam that emits the CRDT tombstone; it is
        // stubbed here, so the assertion is that the commit phase RAN at all.)
        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', NO_WORKTREE_CHOICE, 'w-1')
      }
      finally {
        dispose()
      }
    })
  })

  /**
   * The bug this pair guards. `source: 'transport'` covers far more than "the
   * worker is offline": our own hub WebSocket dropping, a WS-open timeout, an
   * E2EE rekey timeout, the session key passing its hard ceiling, and any
   * non-ChannelError thrown on the send path. The CRDT branch rides a different
   * transport, so it stays healthy and the tombstone would commit -- silently
   * retiring a tab whose worktree may hold uncommitted work, against a machine
   * that is up and answering. Refusing the close (the user can retry) is the
   * only safe answer when the worker is not positively known to be offline.
   */
  it('online worker: a transport failure refuses the close instead of retiring the tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup(DEFAULT_SCROLL_STATE, () => true)
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockRejectedValueOnce(
          new ChannelError('transport', 'session key past hard ceiling'),
        )

        expect(await ops.handleTabClose(tab)).toBe(false)

        expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to prepare tab close', expect.anything())
        expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worker is unreachable; removing the tab without closing it.')
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('unknown liveness: a transport failure refuses the close (fails closed)', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup(DEFAULT_SCROLL_STATE, () => undefined)
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockRejectedValueOnce(
          new ChannelError('transport', 'channel closed by server'),
        )

        expect(await ops.handleTabClose(tab)).toBe(false)
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('degraded close: error_hint surfaces a warn toast but the close still proceeds', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        // Worker let the close proceed without a prompt only because git
        // was unavailable — shouldPrompt is false but error_hint is set.
        // The close must still win, and the user must be warned.
        mockInspectLastTabClose.mockResolvedValueOnce({
          shouldPrompt: false,
          errorHint: 'git state unavailable; closed without checking for uncommitted or unpushed changes',
        })

        await ops.handleTabClose(tab)

        expect(mockShowWarnToast).toHaveBeenCalledWith('git state unavailable; closed without checking for uncommitted or unpushed changes')
        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', NO_WORKTREE_CHOICE, 'w-1')
      }
      finally {
        dispose()
      }
    })
  })

  it('rapid double-close dedupes during decide phase', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!

        let resolveInspect!: (value: { shouldPrompt: boolean }) => void
        mockInspectLastTabClose.mockImplementationOnce(() => new Promise((resolve) => {
          resolveInspect = resolve as typeof resolveInspect
        }))

        const p1 = ops.handleTabClose(tab)
        const p2 = ops.handleTabClose(tab)

        // Only one inspect should have been dispatched.
        expect(mockInspectLastTabClose).toHaveBeenCalledTimes(1)

        resolveInspect({ shouldPrompt: false })
        await Promise.all([p1, p2])

        expect(handleAgentClose).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('defers trimming the previous agent past the switch and trims after the 30 s grace window', () => {
    vi.useFakeTimers()
    try {
      createRoot((dispose) => {
        const { view, chatStore, ops } = setup()
        const initial = Array.from({ length: 120 }, (_, i) =>
          makeUserMessage(`m${i + 1}`, BigInt(i + 1)))
        chatStore.setMessages('agent-a', initial)

        const nextTab = view.getById(TabType.AGENT, 'agent-b')!
        ops.handleTabSelect(nextTab)

        // Immediately after switching, agent-a keeps its full buffer (no synchronous trim).
        expect(chatStore.getMessages('agent-a')).toHaveLength(120)

        // Before 30 s grace expires, agent-a is still untouched.
        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS - 1)
        expect(chatStore.getMessages('agent-a')).toHaveLength(120)

        // After 30 s grace + idle fallback, agent-a trims to MAX_BACKGROUND_CHAT_MESSAGES.
        vi.advanceTimersByTime(50)
        const trimmed = chatStore.getMessages('agent-a')
        expect(trimmed).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES)
        expect(trimmed[0]?.seq).toBe(BigInt(120 - MAX_BACKGROUND_CHAT_MESSAGES + 1))
        expect(trimmed.at(-1)?.seq).toBe(120n)
        expect(chatStore.hasOlderMessages('agent-a')).toBe(true)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('cancels a pending deferred trim when returning to the agent before the grace window elapses', () => {
    vi.useFakeTimers()
    try {
      createRoot((dispose) => {
        const { view, chatStore, ops } = setup()
        chatStore.setMessages('agent-a', Array.from({ length: 120 }, (_, i) =>
          makeUserMessage(`m${i + 1}`, BigInt(i + 1))))

        const tabA = view.getById(TabType.AGENT, 'agent-a')!
        const tabB = view.getById(TabType.AGENT, 'agent-b')!

        ops.handleTabSelect(tabB)
        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS / 2)
        ops.handleTabSelect(tabA)

        // Returning before 30 s cancels the trim; advancing past 30 s preserves all 120 messages.
        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS + 100)
        expect(chatStore.getMessages('agent-a')).toHaveLength(120)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('schedules deferred trimming across workspace switches and enforces the 2400-message global background budget', () => {
    vi.useFakeTimers()
    try {
      createRoot((dispose) => {
        const [activeWs, setActiveWs] = createSignal<string | undefined>('ws-test')
        const { view, chatStore, ops, tileId, addAgent } = setup(DEFAULT_SCROLL_STATE, () => true, {
          getActiveWorkspaceId: activeWs,
        })
        for (const id of ['agent-c', 'agent-d', 'agent-e', 'agent-f'])
          addAgent(id, tileId)

        // Give 5 agents 600 messages each (3000 total > 2400 budget).
        for (const id of ['agent-a', 'agent-b', 'agent-c', 'agent-d', 'agent-e']) {
          chatStore.setMessages(id, Array.from({ length: 600 }, (_, i) =>
            makeUserMessage(`${id}-${i + 1}`, BigInt(i + 1))))
        }

        // Visit each agent briefly so they leave visibility in LRU order: a, b, c, d, then e via workspace switch.
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-b')!)
        vi.advanceTimersByTime(1000)
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-c')!)
        vi.advanceTimersByTime(1000)
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-d')!)
        vi.advanceTimersByTime(1000)
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-e')!)
        vi.advanceTimersByTime(1000)
        // Switching workspaces hides agent-e without calling handleTabSelect.
        setActiveWs('ws-other')

        // When agent-a's 30 s timer fires first, agent-a trims to 50 and the global
        // budget trims agent-b (oldest remaining LRU) to keep total <= 2400.
        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS - 4000 + 50)
        const totalAfterFirstExpiry = ['agent-a', 'agent-b', 'agent-c', 'agent-d', 'agent-e']
          .reduce((sum, id) => sum + chatStore.getMessages(id).length, 0)
        expect(chatStore.getMessages('agent-a')).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES)
        expect(totalAfterFirstExpiry).toBeLessThanOrEqual(MAX_TOTAL_BACKGROUND_CHAT_MESSAGES)

        // After agent-e's grace window elapses too, agent-e also trims.
        vi.advanceTimersByTime(5000)
        expect(chatStore.getMessages('agent-e')).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('skips deferred trim for a closed tab and cancels pending trims on account switch or cleanup', () => {
    vi.useFakeTimers()
    try {
      // 1. Account switch cancels pending trim.
      createRoot((dispose) => {
        const { view, chatStore, ops } = setup()
        chatStore.setMessages('agent-a', Array.from({ length: 100 }, (_, i) =>
          makeUserMessage(`m${i + 1}`, BigInt(i + 1))))
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-b')!)
        setStorageAccountForTests('https://hub.example:user-other')
        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS + 100)
        expect(chatStore.getMessages('agent-a')).toHaveLength(100)
        dispose()
      })

      // 2. Disposal cancels pending trim.
      let storeRef: ReturnType<typeof createChatStore> | undefined
      createRoot((dispose) => {
        const { view, chatStore, ops } = setup()
        storeRef = chatStore
        chatStore.setMessages('agent-a', Array.from({ length: 100 }, (_, i) =>
          makeUserMessage(`m${i + 1}`, BigInt(i + 1))))
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-b')!)
        dispose()
      })
      vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS + 100)
      expect(storeRef?.getMessages('agent-a')).toHaveLength(100)

      // 3. Closed tab before 30 s skips trim cleanly.
      createRoot((dispose) => {
        const { view, chatStore, ops } = setup()
        chatStore.setMessages('agent-a', Array.from({ length: 100 }, (_, i) =>
          makeUserMessage(`m${i + 1}`, BigInt(i + 1))))
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-b')!)
        emitRemoveTab(TabType.AGENT, 'agent-a')
        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS + 100)
        expect(chatStore.getMessages('agent-a')).toHaveLength(100)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  describe('the focus after the selection of an agent tab', () => {
    const composer = document.createElement('input')

    /** Show the prompt of an agent, and select its tab. */
    async function select(options?: Parameters<ReturnType<typeof useTabOperations>['handleTabSelect']>[1]) {
      document.body.append(composer)
      composer.focus()
      return createRoot(async (dispose) => {
        const { view, ops } = setup(undefined, undefined, { focusEditor: () => composer.focus() })
        const request = testControlRequest({ agentId: 'agent-b', requestId: 'r1' })
        const unmount = render(() => ControlRequestContent({
          request,
          answerState: createControlAnswerState(),
          optionsDisabled: false,
          controlSurface: request.prompt,
        }), document.body.appendChild(document.createElement('div')))
        onTestFinished(() => {
          unmount()
          dispose()
          document.body.replaceChildren()
        })
        composer.blur()
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-b')!, options)
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
        return { ops, view, banner: document.querySelector<HTMLElement>('[data-testid="control-banner"]')! }
      })
    }

    it('is on the composer', async () => {
      await select()
      expect(document.activeElement).toBe(composer)
      expect(wantsPromptFocus('agent-b')).toBe(false)
    })

    it('is on the prompt with the option, until the user moves it', async () => {
      const { banner } = await select({ focusPrompt: true })
      expect(document.activeElement).toBe(banner)
      // A composer that mounts later asks this before it takes the focus.
      expect(wantsPromptFocus('agent-b')).toBe(true)
      composer.focus()
      expect(wantsPromptFocus('agent-b')).toBe(false)
    })

    it('stays away from the content of the tab for a place elsewhere, also when a composer mounts later', async () => {
      const { ops, view } = await select({ focusElsewhere: true })
      expect(document.activeElement).toBe(document.body)
      expect(contentYieldsFocus('agent-b')).toBe(true)
      expect(wantsPromptFocus('agent-b')).toBe(false)
      ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-b')!)
      expect(contentYieldsFocus('agent-b')).toBe(false)
    })

    it('returns to the composer with the next selection', async () => {
      const { ops, view, banner } = await select({ focusPrompt: true })
      banner.blur()
      expect(wantsPromptFocus('agent-b')).toBe(true)
      ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-a')!)
      expect(wantsPromptFocus('agent-b')).toBe(false)
    })
  })

  it('clears a stale saved viewport when the outgoing tab has no restorable position', () => {
    createRoot((dispose) => {
      // The outgoing view is empty / all-hidden and scrolled away from the
      // bottom, so getScrollState() returns undefined.
      const { view, chatStore, ops, selection } = setup(() => undefined)
      // A prior visit left a saved anchor for agent-a.
      chatStore.viewportScroll.set('agent-a', {
        anchor: { id: 'old', offsetWithinRow: 40 },
        atBottom: false,
        hasMoreNewer: false,
      })
      expect(chatStore.viewportScroll.get('agent-a')).toBeDefined()

      const nextTab = view.getById(TabType.AGENT, 'agent-b')!
      ops.handleTabSelect(nextTab)
      selection.setActiveById(nextTab.type, nextTab.id)

      // The stale save is cleared rather than left to restore a wrong position.
      expect(chatStore.viewportScroll.get('agent-a')).toBeUndefined()
      dispose()
    })
  })

  it('saves the viewport when the outgoing tab has a restorable position', () => {
    createRoot((dispose) => {
      const saved = {
        anchor: { id: 'm5', offsetWithinRow: 12 },
        atBottom: false,
        hasMoreNewer: false,
      }
      const { view, chatStore, ops, selection } = setup(() => saved)

      const nextTab = view.getById(TabType.AGENT, 'agent-b')!
      ops.handleTabSelect(nextTab)
      selection.setActiveById(nextTab.type, nextTab.id)

      expect(chatStore.viewportScroll.get('agent-a')).toEqual(saved)
      dispose()
    })
  })

  it('trims a selected agent after a draft covers its tile', () => {
    vi.useFakeTimers()
    try {
      createRoot((dispose) => {
        const [covered, cover] = createSignal(false)
        const { chatStore } = setup(undefined, undefined, { covered })
        chatStore.setMessages('agent-a', Array.from({ length: 120 }, (_, i) => makeUserMessage(String(i), BigInt(i + 1))))
        cover(true)
        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS + 100)
        expect(chatStore.getMessages('agent-a')).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('does not trim when switching focus to a tab in a different tile', () => {
    vi.useFakeTimers()
    try {
      createRoot((dispose) => {
        const { view, chatStore, ops, selection, layoutStore, tileId, addAgent } = setup()
        const initial = Array.from({ length: MAX_BACKGROUND_CHAT_MESSAGES + 10 }, (_, i) =>
          makeUserMessage(`m${i + 1}`, BigInt(i + 1)))
        chatStore.setMessages('agent-a', initial)

        // A real second leaf: a tab parked on a tile id that isn't in the
        // projected tree would never resolve into the view at all.
        const otherTile = layoutStore.splitTile(tileId, 'horizontal')!
        addAgent('agent-c', otherTile)
        const nextTab = view.getById(TabType.AGENT, 'agent-c')!
        ops.handleTabSelect(nextTab)
        selection.setActiveById(nextTab.type, nextTab.id)

        vi.advanceTimersByTime(BACKGROUND_CHAT_TRIM_GRACE_MS + 100)
        const messages = chatStore.getMessages('agent-a')
        expect(messages).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES + 10)
        expect(messages[0]?.seq).toBe(1n)
        expect(messages.at(-1)?.seq).toBe(60n)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('focuses a mounted terminal tab synchronously on select so mobile gestures raise the soft keyboard', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const { getTerminalInstance } = await import('~/components/terminal/TerminalView')
    const element = document.createElement('div')
    const textarea = document.createElement('textarea')
    element.appendChild(textarea)
    document.body.appendChild(element)
    const focus = vi.fn(() => textarea.focus())
    vi.mocked(getTerminalInstance).mockReturnValue({
      terminal: { element, textarea, focus },
    } as never)

    try {
      createRoot((dispose) => {
        const { view, ops, tileId } = setup()
        publisher.publish(TabType.TERMINAL, 'term-sync', {
          workspaceId: 'ws-1',
          tileId,
          workerId: 'w-1',
        })
        const termTab = view.getById(TabType.TERMINAL, 'term-sync')!

        ops.handleTabSelect(termTab)

        // Focused synchronously during handleTabSelect, before rAF runs.
        expect(focus).toHaveBeenCalledOnce()
        expect(document.activeElement).toBe(textarea)

        frames.runFrames()
        expect(focus).toHaveBeenCalledOnce()
        dispose()
      })
    }
    finally {
      vi.mocked(getTerminalInstance).mockReturnValue(undefined)
      vi.unstubAllGlobals()
      element.remove()
    }
  })

  it('re-focuses a warm terminal on the rAF fallback when focus moved off its textarea after synchronous focus', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const { getTerminalInstance } = await import('~/components/terminal/TerminalView')
    const element = document.createElement('div')
    const textarea = document.createElement('textarea')
    const otherButton = document.createElement('button')
    element.appendChild(textarea)
    document.body.append(element, otherButton)
    const focus = vi.fn(() => textarea.focus())
    vi.mocked(getTerminalInstance).mockReturnValue({
      terminal: { element, textarea, focus },
    } as never)

    try {
      createRoot((dispose) => {
        const { view, ops, tileId } = setup()
        publisher.publish(TabType.TERMINAL, 'term-refocus', {
          workspaceId: 'ws-1',
          tileId,
          workerId: 'w-1',
        })
        const termTab = view.getById(TabType.TERMINAL, 'term-refocus')!

        ops.handleTabSelect(termTab)
        expect(focus).toHaveBeenCalledOnce()
        expect(document.activeElement).toBe(textarea)

        // Simulate focus stolen by another control before the paint frame.
        otherButton.focus()
        expect(document.activeElement).toBe(otherButton)

        frames.runFrames()
        expect(focus).toHaveBeenCalledTimes(2)
        expect(document.activeElement).toBe(textarea)
        dispose()
      })
    }
    finally {
      vi.mocked(getTerminalInstance).mockReturnValue(undefined)
      vi.unstubAllGlobals()
      element.remove()
      otherButton.remove()
    }
  })

  it('does not steal focus back to a terminal on rAF after switching away or focusing an input', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const { getTerminalInstance } = await import('~/components/terminal/TerminalView')
    const element = document.createElement('div')
    const textarea = document.createElement('textarea')
    const searchInput = document.createElement('input')
    element.appendChild(textarea)
    document.body.append(element, searchInput)
    const focus = vi.fn(() => textarea.focus())
    vi.mocked(getTerminalInstance).mockReturnValue({
      terminal: { element, textarea, focus },
    } as never)

    try {
      createRoot((dispose) => {
        const { view, ops, tileId } = setup()
        publisher.publish(TabType.TERMINAL, 'term-stale-raf', {
          workspaceId: 'ws-1',
          tileId,
          workerId: 'w-1',
        })
        const termTab = view.getById(TabType.TERMINAL, 'term-stale-raf')!
        const agentTab = view.getById(TabType.AGENT, 'agent-b')!

        // Case 1: Select terminal, then switch to agent-b before rAF fires.
        ops.handleTabSelect(termTab)
        expect(focus).toHaveBeenCalledTimes(1)
        ops.handleTabSelect(agentTab)
        searchInput.focus()
        frames.runFrames()
        expect(focus).toHaveBeenCalledTimes(1)
        expect(document.activeElement).toBe(searchInput)

        // Case 2: Select terminal, then focus a text input before rAF fires.
        ops.handleTabSelect(termTab)
        expect(focus).toHaveBeenCalledTimes(2)
        searchInput.focus()
        frames.runFrames()
        expect(focus).toHaveBeenCalledTimes(2)
        expect(document.activeElement).toBe(searchInput)
        dispose()
      })
    }
    finally {
      vi.mocked(getTerminalInstance).mockReturnValue(undefined)
      vi.unstubAllGlobals()
      element.remove()
      searchInput.remove()
    }
  })

  it('enforces the global background message budget on idle without waiting 30 s when total exceeds the ceiling', () => {
    vi.useFakeTimers()
    try {
      createRoot((dispose) => {
        const [activeWs, setActiveWs] = createSignal<string | undefined>('ws-test')
        const { view, chatStore, ops, tileId, addAgent } = setup(DEFAULT_SCROLL_STATE, () => true, {
          getActiveWorkspaceId: activeWs,
        })
        for (const id of ['agent-c', 'agent-d', 'agent-e'])
          addAgent(id, tileId)
        for (const id of ['agent-a', 'agent-b', 'agent-c', 'agent-d', 'agent-e']) {
          chatStore.setMessages(id, Array.from({ length: 600 }, (_, i) =>
            makeUserMessage(`${id}-${i + 1}`, BigInt(i + 1))))
        }

        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-b')!)
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-c')!)
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-d')!)
        ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-e')!)
        setActiveWs('ws-other')

        // Advance past idle fallback only (well under 30 s): global 2400 cap must already be enforced.
        vi.advanceTimersByTime(2_500)
        const total = ['agent-a', 'agent-b', 'agent-c', 'agent-d', 'agent-e']
          .reduce((sum, id) => sum + chatStore.getMessages(id).length, 0)
        expect(total).toBeLessThanOrEqual(MAX_TOTAL_BACKGROUND_CHAT_MESSAGES)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('primes the soft-keyboard bridge when selecting an unmounted terminal tab on a coarse-pointer device', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const originalMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: query === '(pointer: coarse)',
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      onchange: null,
      dispatchEvent: () => false,
    })) as typeof window.matchMedia
    try {
      createRoot((dispose) => {
        const { view, ops, tileId } = setup()
        publisher.publish(TabType.TERMINAL, 'term-unmounted', {
          workspaceId: 'ws-1',
          tileId,
          workerId: 'w-1',
        })
        const termTab = view.getById(TabType.TERMINAL, 'term-unmounted')!

        ops.handleTabSelect(termTab)

        expect(hasPendingSoftKeyboardTransfer()).toBe(true)

        // If nothing mounted to claim it, the deferred frame cleans up the bridge.
        frames.runFrames()
        expect(hasPendingSoftKeyboardTransfer()).toBe(false)
        dispose()
      })
    }
    finally {
      cancelSoftKeyboardTransfer()
      window.matchMedia = originalMatchMedia
      vi.unstubAllGlobals()
    }
  })

  it('blurs and refocuses an already-focused terminal textarea on coarse-pointer select when the keyboard is down', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const originalMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: query === '(pointer: coarse)',
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      onchange: null,
      dispatchEvent: () => false,
    })) as typeof window.matchMedia
    const { getTerminalInstance } = await import('~/components/terminal/TerminalView')
    const element = document.createElement('div')
    const textarea = document.createElement('textarea')
    element.appendChild(textarea)
    document.body.appendChild(element)
    textarea.focus()
    const order: string[] = []
    textarea.addEventListener('blur', () => order.push('blur'))
    const focus = vi.fn(() => {
      order.push('focus')
      textarea.focus()
    })
    vi.mocked(getTerminalInstance).mockReturnValue({
      terminal: { element, textarea, focus },
    } as never)

    try {
      createRoot((dispose) => {
        const { view, ops, tileId } = setup()
        publisher.publish(TabType.TERMINAL, 'term-reopen-kbd', {
          workspaceId: 'ws-1',
          tileId,
          workerId: 'w-1',
        })
        const termTab = view.getById(TabType.TERMINAL, 'term-reopen-kbd')!

        ops.handleTabSelect(termTab)

        expect(order).toEqual(['blur', 'focus'])
        expect(document.activeElement).toBe(textarea)
        dispose()
      })
    }
    finally {
      vi.mocked(getTerminalInstance).mockReturnValue(undefined)
      cancelSoftKeyboardTransfer()
      window.matchMedia = originalMatchMedia
      vi.unstubAllGlobals()
      element.remove()
    }
  })

  it.each([
    ['a tab rename is open', true],
    ['a place elsewhere gets the focus', false],
  ])('does not focus or prime the soft keyboard while %s', async (_label, renaming) => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const originalMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: query === '(pointer: coarse)',
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      onchange: null,
      dispatchEvent: () => false,
    })) as typeof window.matchMedia
    const { getTerminalInstance } = await import('~/components/terminal/TerminalView')
    const element = document.createElement('div')
    const textarea = document.createElement('textarea')
    element.appendChild(textarea)
    document.body.appendChild(element)
    const focus = vi.fn(() => textarea.focus())
    vi.mocked(getTerminalInstance).mockReturnValue({
      terminal: { element, textarea, focus },
    } as never)

    try {
      createRoot((dispose) => {
        const { view, ops, tileId } = setup()
        if (renaming)
          ops.setIsTabEditing(() => true)
        publisher.publish(TabType.TERMINAL, 'term-renaming', {
          workspaceId: 'ws-1',
          tileId,
          workerId: 'w-1',
        })
        const termTab = view.getById(TabType.TERMINAL, 'term-renaming')!

        ops.handleTabSelect(termTab, renaming
          ? {}
          : { focusElsewhere: true })
        frames.runFrames()

        expect(focus).not.toHaveBeenCalled()
        expect(hasPendingSoftKeyboardTransfer()).toBe(false)
        endFocusRequest()
        dispose()
      })
    }
    finally {
      vi.mocked(getTerminalInstance).mockReturnValue(undefined)
      cancelSoftKeyboardTransfer()
      window.matchMedia = originalMatchMedia
      vi.unstubAllGlobals()
      element.remove()
    }
  })
})

/**
 * Closing an agent tab closes the subagent tabs under it.
 *
 * A child agent tab is a transcript its parent's provider feeds; it owns no
 * process of its own. With the parent gone nothing can add to it, and the
 * sidebar promotes it to a top-level row claiming a lineage the user can no
 * longer see -- so the subtree goes with the tab the user closed.
 */
describe('useTabOperations.handleTabClose subagent sweep', () => {
  afterEach(() => {
    mockListAgents.mockReset()
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
  })

  /** Ids handleAgentClose was called with, in call order. */
  const closedIds = (fn: ReturnType<typeof vi.fn>) => fn.mock.calls.map(c => c[0] as string)

  it('closes open native descendants through an unhydrated native transcript', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, retireAgentTabLocally, harness } = setup()
        const at = { workerId: 'w-1', nativeRootAgentId: 'root' }
        publisher.publish(TabType.AGENT, 'root', { workerId: at.workerId })
        for (const id of ['native', 'grandchild', 'sibling'])
          publisher.publish(TabType.AGENT, id, at)
        mockListAgents.mockResolvedValueOnce({
          agents: [
            { id: 'native', parentAgentId: 'root' },
            { id: 'unopened', parentAgentId: 'native' },
            { id: 'grandchild', parentAgentId: 'unopened' },
            { id: 'sibling', parentAgentId: 'root' },
          ],
        })
        const commit = vi.fn(async (_cmd: LayoutCommand) => committedOutcome())
        harness.onCommit = commit

        const native = view.getAgentTab('native')!
        expect(native.parentAgentId).toBeUndefined()
        await expect(ops.handleTabClose(native)).resolves.toBe(true)

        expect(mockListAgents).toHaveBeenCalledExactlyOnceWith('w-1', {
          tabIds: ['native'],
          includeDescendants: true,
          lineageOnly: true,
        })
        expect(commit).toHaveBeenCalledOnce()
        const committedCmd = commit.mock.calls[0]![0]
        expect(committedCmd.kind.case).toBe('closeTabs')
        expect(committedCmd.kind.case === 'closeTabs'
          ? committedCmd.kind.value.tabs.map(t => t.tabId)
          : []).toEqual(['native', 'grandchild'])
        expect(closedIds(retireAgentTabLocally)).toEqual(['native', 'grandchild'])
        expect(mockInspectLastTabClose).not.toHaveBeenCalled()
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('closes every descendant, deepest first, when a root agent closes', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, metadata, handleAgentClose, retireAgentTabLocally } = setup()
        publisher.publish(TabType.AGENT, 'child-1', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        publisher.publish(TabType.AGENT, 'child-2', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        publisher.publish(TabType.AGENT, 'grandchild', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        metadata.patch('child-1', { parentAgentId: 'agent-a' })
        metadata.patch('child-2', { parentAgentId: 'agent-a' })
        metadata.patch('grandchild', { parentAgentId: 'child-1' })

        const ok = await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)
        expect(ok).toBe(true)

        for (const id of ['grandchild', 'child-1', 'child-2'])
          expect(view.getById(TabType.AGENT, id), `${id} is gone`).toBeUndefined()

        const ids = closedIds(retireAgentTabLocally)
        expect(new Set(ids)).toEqual(new Set(['grandchild', 'child-1', 'child-2']))
        expect(ids.indexOf('grandchild')).toBeLessThan(ids.indexOf('child-1'))
        expect(closedIds(handleAgentClose)).toEqual(['agent-a'])
      }
      finally {
        dispose()
      }
    })
  })

  /**
   * A child close is UI-only on the worker, and the ONE RPC the clicked tab
   * fires already stamps `closed_at` over the whole subtree -- so a call per
   * child would spend a round trip each to do nothing, and each response would
   * re-report a subtree the parent's answer already covered.
   */
  it('retires each subagent locally, with no RPC and no inspection of its own', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, metadata, handleAgentClose, retireAgentTabLocally } = setup()
        publisher.publish(TabType.AGENT, 'child-1', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        metadata.patch('child-1', { parentAgentId: 'agent-a' })

        await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)

        expect(mockInspectLastTabClose).toHaveBeenCalledTimes(1)
        expect(retireAgentTabLocally).toHaveBeenCalledWith('child-1')
        expect(
          handleAgentClose.mock.calls.map(c => c[0]),
          'only the clicked tab reaches the worker',
        ).toEqual(['agent-a'])
      }
      finally {
        dispose()
      }
    })
  })

  // The sweep runs in the COMMIT phase. A cancelled prompt leaves the whole
  // subtree open -- closing the children of a tab that survives would be the
  // worst possible outcome of saying "cancel".
  it('leaves the subtree open when the user cancels the close', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, metadata, handleAgentClose } = setup()
        publisher.publish(TabType.AGENT, 'child-1', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        metadata.patch('child-1', { parentAgentId: 'agent-a' })
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

        const closePromise = ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)
        await flush()
        ops.lastTabConfirmDialog.value()!.resolve({ kind: 'cancel' })

        expect(await closePromise).toBe(false)
        expect(handleAgentClose).not.toHaveBeenCalled()
        expect(view.getById(TabType.AGENT, 'child-1')).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('closes a subagent tab\'s own subagents when the subagent tab closes', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, metadata, handleAgentClose, retireAgentTabLocally } = setup()
        publisher.publish(TabType.AGENT, 'child-1', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        publisher.publish(TabType.AGENT, 'grandchild', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        metadata.patch('child-1', { parentAgentId: 'agent-a' })
        metadata.patch('grandchild', { parentAgentId: 'child-1' })
        mockListAgents.mockResolvedValueOnce({
          agents: [
            { id: 'child-1', parentAgentId: 'agent-a' },
            { id: 'grandchild', parentAgentId: 'child-1' },
          ],
        })

        const ok = await ops.handleTabClose(view.getById(TabType.AGENT, 'child-1')!)
        expect(ok).toBe(true)

        // A native subagent view close is UI-only, so it skips checkout inspection and Worker close RPC.
        expect(mockInspectLastTabClose).not.toHaveBeenCalled()
        expect(new Set(closedIds(retireAgentTabLocally))).toEqual(new Set(['child-1', 'grandchild']))
        expect(handleAgentClose).not.toHaveBeenCalled()
        expect(view.getById(TabType.AGENT, 'grandchild')).toBeUndefined()
        // ...and the SIBLING branch is untouched: only what is below this tab goes.
        expect(view.getById(TabType.AGENT, 'agent-b')).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('leaves an unrelated agent tab alone', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, metadata, handleAgentClose } = setup()
        publisher.publish(TabType.AGENT, 'child-of-b', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-b' })
        metadata.patch('child-of-b', { parentAgentId: 'agent-b' })

        await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)

        expect(closedIds(handleAgentClose)).toEqual(['agent-a'])
      }
      finally {
        dispose()
      }
    })
  })

  // Only AGENT native views belong to the subagent lineage; unrelated terminal tabs stay open.
  it('never closes a terminal tab when sweeping a root agent\'s subagents', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, metadata, addTerminal, handleAgentClose, handleTerminalClose, retireAgentTabLocally } = setup()
        publisher.publish(TabType.AGENT, 'child-1', { workerId: 'w-1', tileId: 'tile-1', nativeRootAgentId: 'agent-a' })
        metadata.patch('child-1', { parentAgentId: 'agent-a' })
        addTerminal('term-sibling')

        await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)

        expect(closedIds(retireAgentTabLocally)).toEqual(['child-1'])
        expect(closedIds(handleAgentClose)).toEqual(['agent-a'])
        expect(handleTerminalClose).not.toHaveBeenCalled()
        expect(view.getById(TabType.TERMINAL, 'term-sibling')).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })
})

/**
 * Closing a tab that belongs to a workspace other than the one on screen.
 *
 * This used to be a genuine special case with a silent-failure bug: the tab
 * existed ONLY in `workspaceStoreRegistry`'s frozen snapshot for workspace B,
 * so `tabStore.removeTab` (which filtered the ACTIVE store by id) found
 * nothing and merely emitted the tombstone, while `handleAgentClose` resolved
 * the worker id from the active store and skipped the close RPC entirely. The
 * agent kept running and the sidebar kept rendering the stale snapshot row.
 *
 * Now every workspace is in the one projection, so the tab is fully visible and
 * the tombstone removes it everywhere. What survives is narrower: the
 * agent/terminal helpers drive the ACTIVE workspace's worker context, so a tab
 * from elsewhere still needs its close RPC addressed to its own worker.
 */
describe('useTabOperations.handleTabClose cross-workspace', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(answerCloseTab())
  })

  /**
   * Wire ops for a client viewing `ws-active`, with one tab seeded into a
   * DIFFERENT workspace's tile. Both workspaces live in the same projection —
   * which is the point — so the seeded tab is readable through `view`.
   */
  function setupCrossWorkspace(type: TabType, id: string, meta: Record<string, unknown> = {}) {
    const harness = installTestLayoutBridge({ workspaceId: 'ws-other', rootTileId: 'tile-cross' })
    const stores = createTestTabStores('ws-other')
    const chatStore = createChatStore()
    const handleAgentClose = vi.fn()
    const handleTerminalClose = vi.fn()

    addTestTab({
      type,
      id,
      tileId: harness.rootTileId,
      position: 'a',
      workerId: 'w-other',
    })
    if (Object.keys(meta).length > 0)
      stores.metadata.patch(id, meta)

    const ops = useTabOperations({
      diffView: () => 'unified',
      openBrowserDraft: vi.fn(),
      openComputerDraft: vi.fn(),
      view: stores.view,
      metadata: stores.metadata,
      selection: stores.selection,
      visibleKeyForTile: tileId => stores.selection.activeKeyForTile(tileId),
      chatStore,
      layoutStore: stores.layoutStore,
      agentOps: { handleAgentClose } as never,
      termOps: { handleTerminalClose } as never,
      activeTab: () => stores.selection.activeTabForWorkspace('ws-active'),
      getCurrentTabContext: () => ({
        workerId: 'w-1',
        workingDir: '/tmp',
        homeDir: '/home/test',
        gitToplevel: '',
      }),
      focusEditor: vi.fn(),
      getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
      // The client is on ws-active; the seeded tab is on ws-other.
      getActiveWorkspaceId: () => 'ws-active',
      busyProbe: {
        probe: async () => null,
        checkMany: async () => ({ busyTabs: [], errors: [] }),
      },
      workerOnlineState: () => true,
      creation: createTestTabCreation(stores),
    })

    const tab = stores.view.getById(type, id)!
    expect(tab, 'the other workspace\'s tab is visible in the shared projection').toBeTruthy()
    expect(tab.workspaceId).toBe('ws-other')
    return {
      ...stores,
      ops,
      tab,
      handleAgentClose,
      handleTerminalClose,
    }
  }

  /**
   * A tab in an inactive workspace closes through the SHARED handler, not a
   * bespoke RPC call. That is the fix, and the assertion: the bespoke branch
   * skipped `clearAgent` / `clearAttachments` / `chatStore.forgetAgent`, so
   * closing an agent tab in an inactive workspace stranded its loaded window,
   * live tail, command streams and span index. Routing through the handler is
   * what makes those steps unskippable.
   */
  it('closes an agent in another workspace through the shared handler', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleAgentClose } = setupCrossWorkspace(TabType.AGENT, 'agent-cross')
      mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

      expect(await ops.handleTabClose(tab)).toBe(true)

      expect(handleAgentClose).toHaveBeenCalledWith('agent-cross', NO_WORKTREE_CHOICE, 'w-other')
      // And NOT by hand: a direct RPC here is exactly the duplicate that drifted.
      expect(mockCloseTab).not.toHaveBeenCalled()
      // No tombstone assertion: emitting it is the shared handler's job, and the
      // handler is stubbed here. Asserting it would only check that the stub was
      // told to do something. Routing IS the property under test -- the old
      // branch emitted the tombstone itself, which is precisely why it could skip
      // the handler's other cleanup steps unnoticed.
      dispose()
    })
  })

  // Terminal half of the same contract. The bespoke branch skipped
  // `disposeTerminalInstance`, which after a cross-workspace move is the last
  // chance to reclaim the terminal's pooled WebGL slot.
  it('closes a terminal in another workspace through the shared handler', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleTerminalClose } = setupCrossWorkspace(TabType.TERMINAL, 'term-cross')
      mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

      expect(await ops.handleTabClose(tab)).toBe(true)

      expect(handleTerminalClose).toHaveBeenCalledWith('term-cross', NO_WORKTREE_CHOICE, 'w-other')
      expect(mockCloseTab).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('closes a FILE tab in another workspace via closeTab', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, view, handleAgentClose, handleTerminalClose }
        = setupCrossWorkspace(TabType.FILE, 'file-cross', { filePath: '/repo/x.md' })
      mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

      expect(await ops.handleTabClose(tab)).toBe(true)

      // FILE follows the same contract as AGENT / TERMINAL: bypass the
      // active-workspace handlers, fire the worker RPC with the tab's own
      // workerId.
      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(handleTerminalClose).not.toHaveBeenCalled()
      expect(mockCloseTab).toHaveBeenCalledTimes(1)
      expect(mockCloseTab.mock.calls[0]?.[0]).toBe('w-other')
      expect(mockCloseTab.mock.calls[0]?.[1]).toMatchObject({
        tab: { tabType: TabType.FILE, tabId: 'file-cross' },
        worktreeAction: WorktreeAction.UNSPECIFIED,
      })
      expect(view.getById(TabType.FILE, 'file-cross')).toBeUndefined()
      dispose()
    })
  })
})

// Regression: closing the last tab on the focused tile used to
// leave focus on the now-empty tile, so the user saw the empty-tile
// placeholder while the surviving work lived on another tile.
// `migrateFocusAfterTabClose` follows the MRU-promoted active tab.
describe('useTabOperations.handleTabClose focus migration', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(answerCloseTab())
  })

  it('moves focusedTileId to the surviving active tab\'s tile when the focused tile empties', async () => {
    await createRoot(async (dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const stores = createTestTabStores('ws-test')
      const { view, metadata, selection, layoutStore } = stores
      const chatStore = createChatStore()

      // Real split so both tile ids exist in the projected tree.
      // `containsTileId` matches LEAF nodes only, and `useFocusInvariant`
      // (a layer above the layout store, which deliberately does not enforce
      // this itself) resets focus to firstLeaf when the focused tile id isn't
      // a live leaf. Use the actual leaf ids produced by `splitTile`, not the
      // pre-split root id.
      const otherTileId = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      // The split keeps both children as leaves; we just need to know
      // which one is the new childB so we can target the other.
      const focusTile = tileB === otherTileId
        ? tileA
        : tileB
      const otherLeafTile = otherTileId

      addFile(stores, 'file-a', focusTile, '/a')
      addFile(stores, 'file-b', otherLeafTile, '/b')
      layoutStore.setFocusedTile(focusTile)

      const ops = useTabOperations({
        diffView: () => 'unified',
        openBrowserDraft: vi.fn(),
        openComputerDraft: vi.fn(),
        view,
        metadata,
        selection,
        visibleKeyForTile: tileId => selection.activeKeyForTile(tileId),
        chatStore,
        layoutStore,
        agentOps: {
          handleAgentClose: vi.fn(),
        } as never,
        termOps: {
          handleTerminalClose: vi.fn(),
        } as never,
        activeTab: () => selection.activeTabForWorkspace('ws-test'),
        getCurrentTabContext: () => ({
          workerId: 'w-1',
          workingDir: '/tmp',
          homeDir: '/home/test',
          gitToplevel: '',
        }),
        focusEditor: vi.fn(),
        getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
        getActiveWorkspaceId: () => 'ws-test',
        busyProbe: {
          probe: async () => null,
          checkMany: async () => ({ busyTabs: [], errors: [] }),
        },
        workerOnlineState: () => true,
        creation: createTestTabCreation(stores),
      })

      await ops.handleTabClose(view.getById(TabType.FILE, 'file-a')!)

      // Focus follows the surviving tab. Asserted against file-b's CURRENT
      // tile rather than the id captured before the close: emptying one child
      // of the split leaves it single-child, and the projection collapses it,
      // re-keying the survivor to the SPLIT's node id.
      const survivingTile = view.getById(TabType.FILE, 'file-b')?.tileId
      expect(survivingTile).toBeTruthy()
      expect(layoutStore.focusedTileId()).toBe(survivingTile)
      dispose()
    })
  })

  it('leaves focus alone when other tabs remain on the focused tile', async () => {
    await createRoot(async (dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const stores = createTestTabStores('ws-test')
      const { view, metadata, selection, layoutStore } = stores
      const chatStore = createChatStore()

      const otherTileId = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      const focusTile = tileB === otherTileId
        ? tileA
        : tileB
      const otherLeafTile = otherTileId

      addFile(stores, 'file-a', focusTile, '/a')
      addFile(stores, 'file-b', focusTile, '/b')
      addFile(stores, 'file-c', otherLeafTile, '/c')
      layoutStore.setFocusedTile(focusTile)

      const ops = useTabOperations({
        diffView: () => 'unified',
        openBrowserDraft: vi.fn(),
        openComputerDraft: vi.fn(),
        view,
        metadata,
        selection,
        visibleKeyForTile: tileId => selection.activeKeyForTile(tileId),
        chatStore,
        layoutStore,
        agentOps: {
          handleAgentClose: vi.fn(),
        } as never,
        termOps: {
          handleTerminalClose: vi.fn(),
        } as never,
        activeTab: () => selection.activeTabForWorkspace('ws-test'),
        getCurrentTabContext: () => ({
          workerId: 'w-1',
          workingDir: '/tmp',
          homeDir: '/home/test',
          gitToplevel: '',
        }),
        focusEditor: vi.fn(),
        getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
        getActiveWorkspaceId: () => 'ws-test',
        busyProbe: {
          probe: async () => null,
          checkMany: async () => ({ busyTabs: [], errors: [] }),
        },
        workerOnlineState: () => true,
        creation: createTestTabCreation(stores),
      })

      await ops.handleTabClose(view.getById(TabType.FILE, 'file-a')!)

      // focusTile still has file-b, focus stays.
      expect(layoutStore.focusedTileId()).toBe(focusTile)
      dispose()
    })
  })
})

// --- Floating-window auto-cleanup ---
//
// We use FILE tabs to drive these tests because handleTabClose tombstones
// FILE tabs synchronously, so the removeIfEmpty cleanup runs against real
// projected state. AGENT/TERMINAL closes go through agentOps/termOps mocks
// that emit nothing.

function setupWithFloatingWindow(existingHarness?: TestLayoutBridgeHandle) {
  const harness = existingHarness ?? installTestLayoutBridge({ workspaceId: 'ws-test', rootTileId: 'main-tile' })
  const stores = createTestTabStores('ws-test')
  const { view, metadata, selection, layoutStore } = stores
  const chatStore = createChatStore()
  const floatingWindowStore = createTestFloatingWindowStore()

  const mainTileId = 'main-tile'
  layoutStore.setFocusedTile(mainTileId)

  const handleAgentClose = vi.fn()
  const handleTerminalClose = vi.fn()

  const ops = useTabOperations({
    diffView: () => 'unified',
    openBrowserDraft: vi.fn(),
    openComputerDraft: vi.fn(),
    view,
    metadata,
    selection,
    visibleKeyForTile: tileId => selection.activeKeyForTile(tileId),
    chatStore,
    layoutStore,
    floatingWindowStore,
    agentOps: {
      handleAgentClose,
      retireAgentTabLocally: vi.fn(),
    } as never,
    termOps: { handleTerminalClose } as never,
    activeTab: () => selection.activeTabForWorkspace('ws-test'),
    getCurrentTabContext: () => ({
      workerId: 'w-1',
      workingDir: '/tmp',
      homeDir: '/home/test',
      gitToplevel: '',
    }),
    focusEditor: vi.fn(),
    getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
    getActiveWorkspaceId: () => 'ws-test',
    busyProbe: {
      probe: async () => null,
      checkMany: async () => ({ busyTabs: [], errors: [] }),
    },
    workerOnlineState: () => true,
    creation: createTestTabCreation(stores),
  })

  return {
    ...stores,
    harness,
    floatingWindowStore,
    ops,
    mainTileId,
    addFile: (id: string, onTile: string, filePath: string) => addFile(stores, id, onTile, filePath),
    addAgent: (id: string, onTile: string) => addAgent(stores, id, onTile),
  }
}

describe('useTabOperations.handleTabClose floating-window cleanup', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(answerCloseTab())
  })

  it('confirms an exact artifact close when the local tab record is stale', async () => {
    const exactClose = vi.spyOn(layoutClient, 'closeArtifactViewer').mockResolvedValue(create(CloseArtifactViewerResponseSchema))
    try {
      await createRoot(async (dispose) => {
        try {
          const { mainTileId, ops, view, harness } = setupWithFloatingWindow()
          addTestTab({
            type: TabType.ARTIFACT,
            id: 'stale-viewer',
            tileId: mainTileId,
            position: 'a',
            workerId: 'w-1',
          })
          const viewer = view.getArtifactTab('stale-viewer')!
          const submit = vi.fn(async () => ({
            kind: 'rejected' as const,
            reason: create(LayoutCommandRejectedSchema, {
              reason: LayoutCommandRejectionReason.NOT_FOUND,
              message: 'tab not found',
            }),
          }))
          harness.onCommit = submit

          await expect(ops.handleTabClose(viewer)).resolves.toBe(true)
          expect(submit).toHaveBeenCalledOnce()
          expect(exactClose).toHaveBeenCalledExactlyOnceWith({ workerId: 'w-1', tabId: viewer.id })
          expect(mockCloseTab).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    }
    finally {
      exactClose.mockRestore()
    }
  })

  it('does not fall back to exact artifact close on an unknown transport failure', async () => {
    const exactClose = vi.spyOn(layoutClient, 'closeArtifactViewer').mockResolvedValue(create(CloseArtifactViewerResponseSchema))
    try {
      await createRoot(async (dispose) => {
        try {
          const { mainTileId, ops, view, harness } = setupWithFloatingWindow()
          addTestTab({
            type: TabType.ARTIFACT,
            id: 'unknown-viewer',
            tileId: mainTileId,
            position: 'a',
            workerId: 'w-1',
          })
          const viewer = view.getArtifactTab('unknown-viewer')!
          const submit = vi.fn(async () => ({ kind: 'unknown' as const, idempotencyKey: 'net-err' }))
          harness.onCommit = submit

          await expect(ops.handleTabClose(viewer)).resolves.toBe(false)
          expect(submit).toHaveBeenCalledOnce()
          expect(exactClose).not.toHaveBeenCalled()
          expect(mockCloseTab).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    }
    finally {
      exactClose.mockRestore()
    }
  })

  it('cleans up the window from the committed close when a concurrent move has not reached this client', async () => {
    await createRoot(async (dispose) => {
      try {
        const { floatingWindowStore, ops, view, harness } = setupWithFloatingWindow()
        const original = floatingWindowStore.addWindow()!
        const moved = floatingWindowStore.addWindow()!
        addTestTab({
          type: TabType.ARTIFACT,
          id: 'viewer',
          tileId: original.tileId,
          position: 'a',
          workerId: 'w-1',
        })
        const viewer = view.getArtifactTab('viewer')!
        const response = deferred<void>()
        const submit = vi.fn(async () => {
          await response.promise
          return {
            kind: 'committed' as const,
            value: create(LayoutCommandCommittedSchema, {
              closedArtifactPlacements: {
                [viewer.id]: { workspaceId: viewer.workspaceId, workerId: 'w-1', tileId: moved.tileId },
              },
            }),
          }
        })
        harness.onCommit = submit

        const close = ops.handleTabClose(viewer)
        expect(view.getArtifactTab(viewer.id)).toBeDefined()
        expect(floatingWindowStore.getWindow(moved.windowId)).toBeDefined()
        response.resolve()
        await expect(close).resolves.toBe(true)

        expect(submit).toHaveBeenCalledTimes(2)
        expect(harness.submittedCommands.at(-1)?.kind).toMatchObject({
          case: 'closeFloatingWindow',
          value: { windowId: moved.windowId, mode: { case: 'emptySweep', value: { expectedRootTileId: moved.tileId, expectedWorkspaceId: viewer.workspaceId } } },
        })
        expect(floatingWindowStore.getWindow(original.windowId)).toBeDefined()
        expect(floatingWindowStore.getWindow(moved.windowId)).toBeNull()
        expect(mockCloseTab).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('keeps an accepted artifact close when empty-window cleanup fails', async () => {
    await createRoot(async (dispose) => {
      try {
        const { floatingWindowStore, ops, view, harness } = setupWithFloatingWindow()
        const window = floatingWindowStore.addWindow()!
        addTestTab({
          type: TabType.ARTIFACT,
          id: 'viewer',
          tileId: window.tileId,
          position: 'a',
          workerId: 'w-1',
        })
        const viewer = view.getArtifactTab('viewer')!
        const submit = vi.fn(async () => ({
          kind: 'committed' as const,
          value: create(LayoutCommandCommittedSchema, {
            closedArtifactPlacements: {
              [viewer.id]: { workspaceId: viewer.workspaceId, workerId: 'w-1', tileId: window.tileId },
            },
          }),
        }))
        harness.onCommit = submit
        const cleanupError = new Error('The layout is unavailable')
        const cleanup = vi.spyOn(floatingWindowStore, 'removeIfEmpty').mockImplementation(() => {
          throw cleanupError
        })

        await expect(ops.handleTabClose(viewer)).resolves.toBe(true)

        expect(view.getArtifactTab(viewer.id)).toBeUndefined()
        expect(cleanup).toHaveBeenCalled()
        expect(floatingWindowStore.getWindow(window.windowId)).toBeDefined()
        expect(mockShowWarnToast).toHaveBeenCalledWith('The viewer closed, but its layout could not be updated.', cleanupError)
      }
      finally {
        dispose()
      }
    })
  })

  it('closing the last FILE tab in a single-tile floating window auto-removes the window', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addFile } = setupWithFloatingWindow()
        // The test bridge is installed, so addWindow() always returns a window.
        const { windowId, tileId } = floatingWindowStore.addWindow()!
        addFile('f1', tileId, '/a.txt')

        expect(floatingWindowStore.state.windows).toHaveLength(1)
        const tab = view.getById(TabType.FILE, 'f1')!

        const ok = await ops.handleTabClose(tab)
        expect(ok).toBe(true)
        // Auto-cleanup removed the now-empty floating window.
        expect(floatingWindowStore.state.windows).toHaveLength(0)
        expect(floatingWindowStore.getWindow(windowId)).toBeNull()
      }
      finally {
        dispose()
      }
    })
  })

  it('closing a FILE tab when sibling tiles in the same window still have tabs leaves the window intact', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addFile } = setupWithFloatingWindow()
        // The test bridge is installed, so addWindow() always returns a window.
        const { windowId, tileId } = floatingWindowStore.addWindow()!
        // Splitting flips the pre-split tile's kind from LEAF to SPLIT and
        // mints two new leaves, so `tileId` is no longer somewhere a tab can
        // live -- take both leaf ids from the window after the split.
        const newTileId = floatingWindowStore.splitTile(windowId, tileId, 'horizontal')!
        const leaves = [
          ...floatingWindowStore.getWindowTileIdSet(windowId) ?? [],
        ]
        const otherLeaf = leaves.find(id => id !== newTileId)!
        addFile('f1', otherLeaf, '/a.txt')
        addFile('f2', newTileId, '/b.txt')

        const tab = view.getById(TabType.FILE, 'f1')!
        const ok = await ops.handleTabClose(tab)
        expect(ok).toBe(true)
        // Sibling tile still has a tab → window stays.
        expect(floatingWindowStore.state.windows).toHaveLength(1)
        expect(floatingWindowStore.getWindow(windowId)).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('closing a FILE tab in the main layout never touches floating-window state', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addFile, mainTileId } = setupWithFloatingWindow()
        // Add an unrelated empty floating window — it should NOT be touched
        // by closes against the main layout.
        floatingWindowStore.addWindow()
        const startWindowCount = floatingWindowStore.state.windows.length
        addFile('main-file', mainTileId, '/a.txt')

        const tab = view.getById(TabType.FILE, 'main-file')!
        const ok = await ops.handleTabClose(tab)
        expect(ok).toBe(true)
        expect(floatingWindowStore.state.windows).toHaveLength(startWindowCount)
      }
      finally {
        dispose()
      }
    })
  })

  // The acknowledged close of a native view removes only the tab on Hub.
  // The window and the focus are client state that the command never touches.
  it('removes the floating window of a native view that the Hub acknowledges alone', async () => {
    const harness = installTestLayoutBridge({ workspaceId: 'ws-test', rootTileId: 'main-tile' })
    await createRoot(async (dispose) => {
      try {
        publisher = createCanonicalTabPublisher(harness)
        const { view, floatingWindowStore, ops, addAgent, mainTileId } = setupWithFloatingWindow(harness)
        addAgent('root', mainTileId)
        publisher.publish(TabType.AGENT, 'root', { workerId: 'w-1' })
        const { windowId, tileId } = floatingWindowStore.addWindow()!
        publisher.publish(TabType.AGENT, 'native-view', { workerId: 'w-1', tileId, nativeRootAgentId: 'root' })

        expect(await ops.handleTabClose(view.getById(TabType.AGENT, 'native-view')!)).toBe(true)

        expect(view.getById(TabType.AGENT, 'native-view')).toBeUndefined()
        expect(floatingWindowStore.getWindow(windowId)).toBeNull()
        expect(view.getById(TabType.AGENT, 'root'), 'the ordinary parent stays open').toBeDefined()
      }
      finally {
        harness.dispose()
        dispose()
      }
    })
  })

  it('keeps the main split of an acknowledged native close and moves focus to the surviving tab', async () => {
    const harness = installTestLayoutBridge({ workspaceId: 'ws-test', rootTileId: 'main-tile' })
    await createRoot(async (dispose) => {
      try {
        publisher = createCanonicalTabPublisher(harness)
        const { view, layoutStore, ops, addAgent } = setupWithFloatingWindow(harness)
        const otherTileId = layoutStore.splitTile('main-tile', 'horizontal')!
        const nativeTileId = layoutStore.getAllTileIds().find(tileId => tileId !== otherTileId)!
        layoutStore.setFocusedTile(nativeTileId)
        addAgent('root', otherTileId)
        addAgent('survivor', otherTileId)
        publisher.publish(TabType.AGENT, 'root', { workerId: 'w-1', tileId: otherTileId, position: 'a' })
        publisher.publish(TabType.AGENT, 'survivor', { workerId: 'w-1', tileId: otherTileId, position: 'b' })
        publisher.publish(TabType.AGENT, 'native-view', {
          workerId: 'w-1',
          tileId: nativeTileId,
          nativeRootAgentId: 'root',
        })

        expect(await ops.handleTabClose(view.getById(TabType.AGENT, 'native-view')!)).toBe(true)

        expect(view.getById(TabType.AGENT, 'native-view')).toBeUndefined()
        expect(layoutStore.getAllTileIds()).toHaveLength(2)
        expect(layoutStore.focusedTileId()).toBe(otherTileId)
      }
      finally {
        harness.dispose()
        dispose()
      }
    })
  })
})

// closeTabWithAction is the dialog-driven companion to handleTabClose:
// the user has already decided the worktree fate for an entire branch
// group, so per-tab last-tab inspection / confirmation prompts must NOT
// fire. The helper still runs the focus migration + empty-floating-
// window prune that an ad-hoc inline switch would skip.
describe('useTabOperations.closeTabWithAction', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(answerCloseTab())
  })

  it('dispatches AGENT tab to agentOps.handleAgentClose with the supplied action', () => {
    createRoot((dispose) => {
      const { view, ops, handleAgentClose, handleTerminalClose } = setup()
      const agent = view.getById(TabType.AGENT, 'agent-a')!

      void ops.closeTabWithAction(agent, REMOVE_REVIEWED)

      expect(handleAgentClose).toHaveBeenCalledTimes(1)
      expect(handleAgentClose).toHaveBeenCalledWith('agent-a', REMOVE_REVIEWED)
      expect(handleTerminalClose).not.toHaveBeenCalled()
      // Never goes through the inspect path — the dialog already chose
      // the worktree action.
      expect(mockInspectLastTabClose).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('does NOT add the closed tab to closingTabKeys (handleTabClose owns that signal)', () => {
    // closeTabWithAction is invoked from handleTabClose's commit phase
    // AFTER `finally { removeClosingTabKey(key) }` has fired. Re-adding
    // the key here would leak it for the entire close lifetime and
    // break the existing "spinner clears once inspect resolves"
    // contract. The dialog-driven flow leans on the worker's
    // idempotent close-agent / close-terminal handlers for dedup
    // instead of a client-side guard.
    createRoot((dispose) => {
      const { view, ops, handleAgentClose } = setup()
      const agent = view.getById(TabType.AGENT, 'agent-a')!

      void ops.closeTabWithAction(agent, REMOVE_REVIEWED)

      expect(handleAgentClose).toHaveBeenCalledTimes(1)
      expect(ops.closingTabKeys().has(`${TabType.AGENT}:agent-a`)).toBe(false)
      dispose()
    })
  })

  it('dispatches TERMINAL tab to termOps.handleTerminalClose with the supplied action', () => {
    createRoot((dispose) => {
      const { view, ops, handleAgentClose, handleTerminalClose, addTerminal } = setup()
      addTerminal('term-1')
      const term = view.getById(TabType.TERMINAL, 'term-1')!

      void ops.closeTabWithAction(term, KEEP_WORKTREE)

      expect(handleTerminalClose).toHaveBeenCalledTimes(1)
      expect(handleTerminalClose).toHaveBeenCalledWith('term-1', KEEP_WORKTREE)
      expect(handleAgentClose).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('removes FILE tabs locally (worktree-delete loop hands every tab in the group here)', () => {
    // The DeleteBranchDialog worktree-variant iterates every tab in the
    // branch group and calls closeTabWithAction(REMOVE). Leaving FILE
    // tabs in place would orphan them at paths the worker is about to
    // delete — opening them again would 404. The helper now mirrors
    // handleTabClose's FILE branch: remove the tab locally and let the
    // CRDT tombstone fan out. The worktreeAction is meaningless for
    // FILE tabs since they don't pin the worktree on the worker.
    createRoot((dispose) => {
      const { view, ops, handleAgentClose, handleTerminalClose, addFile } = setup()
      addFile('f1', '/x')
      const file = view.getById(TabType.FILE, 'f1')!

      void ops.closeTabWithAction(file, REMOVE_REVIEWED)

      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(handleTerminalClose).not.toHaveBeenCalled()
      expect(view.all().some(t => t.id === 'f1')).toBe(false)
      dispose()
    })
  })

  // The close sends the tab's own type. The worker reads the kind off the row
  // it deletes and uses the sent type as a fallback only, so an IMAGE tab
  // must not reach it labelled FILE.
  it('sends CloseTab with the IMAGE type for an IMAGE tab', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, tileId } = setup()
      addTestTab({
        type: TabType.IMAGE,
        id: 'img-1',
        tileId,
        position: 'p-img',
        workerId: 'w-1',
      })
      const image = view.getById(TabType.IMAGE, 'img-1')!
      mockCloseTab.mockImplementationOnce(answerCloseTab({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED }))

      const result = await ops.closeTabWithAction(image, REMOVE_REVIEWED)

      expect(mockCloseTab).toHaveBeenCalledExactlyOnceWith('w-1', {
        tab: { tabType: TabType.IMAGE, tabId: 'img-1' },
        worktreeAction: WorktreeAction.REMOVE,
        closeId: expect.any(String),
        expectedHeadCommit: REVIEWED_HEAD,
        forceWorktreeRemoval: false,
      })
      // The outcome event is the close outcome the delete-branch flow folds.
      expect(result?.worktreeRemoval).toBe(WorktreeRemovalOutcome.REMOVED)
      expect(view.getById(TabType.IMAGE, 'img-1')).toBeUndefined()
      dispose()
    })
  })

  // A payload tab with no worker has nobody to send CloseTab to. A REMOVE then
  // cannot reach the worktree, so the user hears so, and the outcome is
  // unknown rather than a clean no-op.
  it('warns and resolves no outcome for a REMOVE close of a payload tab with no worker', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, tileId } = setup()
      addTestTab({
        type: TabType.FILE,
        id: 'file-orphan',
        tileId,
        position: 'p-orphan',
        workerId: '',
      })
      const file = view.getById(TabType.FILE, 'file-orphan')!
      mockShowWarnToast.mockClear()

      const result = await ops.closeTabWithAction(file, REMOVE_REVIEWED)

      expect(result).toBeUndefined()
      expect(mockCloseTab).not.toHaveBeenCalled()
      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Closed the tab, but could not remove its worktree (no connection to the Worker).')
      expect(view.getById(TabType.FILE, 'file-orphan')).toBeUndefined()
      dispose()
    })
  })

  it('removes the parent floating window when closing its last tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addAgent } = setupWithFloatingWindow()
        // The test bridge is installed, so addWindow() always returns a window.
        const { windowId, tileId } = floatingWindowStore.addWindow()!
        // Add an AGENT tab to the floating tile; the floating window
        // now contains exactly one tab in one tile.
        addAgent('agent-float', tileId)

        // Simulate the worker close having already torn the tab off the
        // store (agentOps.handleAgentClose is mocked here, so we must
        // remove it ourselves to model the post-close state).
        const tab = view.getById(TabType.AGENT, 'agent-float')!
        emitRemoveTab(TabType.AGENT, 'agent-float')

        void ops.closeTabWithAction(tab, REMOVE_REVIEWED)

        expect(floatingWindowStore.state.windows).toHaveLength(0)
        expect(floatingWindowStore.getWindow(windowId)).toBeNull()
      }
      finally {
        dispose()
      }
    })
  })

  it('migrates focus to the surviving active tab\'s tile when the closed tab\'s tile is now empty', () => {
    createRoot((dispose) => {
      const { view, ops, selection, layoutStore, homeTileId, otherTileId } = setupForFocusMigration()
      // The home tile has agent-a (active); the other tile has agent-other.
      // Focus starts on the home tile; after closing agent-a (plus the
      // tombstone the worker close would have emitted) the home tile is empty
      // and focus must follow the active tab to the other one.
      const closed = view.getById(TabType.AGENT, 'agent-a')!
      selection.setActiveById(TabType.AGENT, 'agent-other')
      emitRemoveTab(TabType.AGENT, 'agent-a')
      layoutStore.setFocusedTile(homeTileId)

      void ops.closeTabWithAction(closed, REMOVE_REVIEWED)

      expect(layoutStore.focusedTileId()).toBe(otherTileId)
      dispose()
    })
  })

  it('keeps focus on a main tile that still displays a draft after closing its last real tab', () => {
    createRoot((dispose) => {
      try {
        const { view, ops, selection, layoutStore, homeTileId } = setupForFocusMigration()
        const drafts = createDraftTabStore()
        layoutStore.drafts = drafts
        const closed = view.getAgentTab('agent-a')!
        selection.setActiveById(TabType.AGENT, 'agent-other')
        layoutStore.setFocusedTile(homeTileId)
        const draft = drafts.openDraft({ workspaceId: 'ws-test', tileId: homeTileId }, view.forTile(homeTileId), closed.id)
        emitRemoveTab(TabType.AGENT, closed.id)

        void ops.closeTabWithAction(closed, REMOVE_REVIEWED)

        expect(layoutStore.focusedTileId()).toBe(homeTileId)
        expect(drafts.selected(homeTileId)?.id).toBe(draft.id)
      }
      finally {
        dispose()
      }
    })
  })

  // Keep deletes nothing, so the commits that a removal loses change nothing.
  it.each([
    { label: 'a worktree', commitLoss: undefined },
    {
      label: 'a worktree whose removal loses commits',
      commitLoss: makeCommitLoss(2),
    },
  ])('rechecks local checkout facts without preparing actions for a Keep confirmation of $label', async ({ commitLoss }) => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
        const root = view.getAgentTab('agent-a')!
        const prepared = makeReviewedCheckout(root.id)
        prepared.checkouts[0]!.removalSelectionId = 'remove-token'
        const verify = makeReviewedCheckout(root.id)
        for (const { checkouts } of [prepared, verify])
          checkouts[0]!.worktreeRemovalVerdict = makeWorktreeRemovalVerdict(undefined, [], commitLoss)
        mockInspectTabsClose.mockImplementation(async (_worker, request: { prepareCheckoutActions: boolean }) =>
          request.prepareCheckoutActions ? prepared : verify,
        )
        const commit = vi.fn(async (_cmd: LayoutCommand) => committedOutcome())
        harness.onCommit = commit
        const flow = ops.closeTabTree([root])
        await settle()

        const tree = ops.closeTree()!
        expect(tree.kind).toBe('close')
        if (tree.kind !== 'close')
          throw new Error('expected close review')
        await expect(tree.confirm(new Set())).resolves.toBeUndefined()
        await expect(flow).resolves.toBe(true)
        expect(mockInspectTabsClose.mock.calls.map(([, request]) => [request.prepareCheckoutActions, request.skipTreeWalk]))
          .toEqual([
            [true, false],
            [false, true],
          ])
        expect(commit).toHaveBeenCalledOnce()
        expect(mockInspectWorktreeRemoval).not.toHaveBeenCalled()
      }
      finally {
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it('warns and refuses when the initial structural target no longer matches', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        const root = view.getAgentTab('agent-a')!
        const commit = vi.fn(async () => committedOutcome())
        harness.onCommit = commit
        mockShowWarnToast.mockClear()

        await expect(ops.closeTabTree([root], {
          workspaceId: root.workspaceId,
          build: () => undefined,
        })).resolves.toBe(false)

        expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
          'The layout changed. Reopen the close action to review its current contents.',
        )
        expect(ops.closeTree()).toBeNull()
        expect(commit).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('reports an unreachable Hub when a stale empty structural close cannot be refreshed', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, layoutStore, harness } = setup()
        const workspaceId = view.getAgentTab('agent-a')!.workspaceId
        const emptyTileId = layoutStore.splitTile('tile-1', 'horizontal')!
        const commit = vi.fn(async (_cmd: LayoutCommand) => ({
          kind: 'rejected' as const,
          reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED }),
        }))
        harness.onCommit = commit
        // The Hub cannot be reached for the refresh.
        mockGetLayoutSnapshot.mockRejectedValue(new Error('Hub unreachable'))
        mockShowWarnToast.mockClear()

        await expect(ops.closeTabTree([], {
          workspaceId,
          build: state => ({
            physicalTabs: [],
            buildCommand: (topology, reparents) => buildCloseTileCommand(state, emptyTileId, {
              close: {
                tabGuards: topology.guards,
                expectedPhysicalTabs: [],
                enforceExpectedPhysicalTabs: true,
                reparents,
              },
            }),
          }),
        })).resolves.toBe(false)

        expect(commit).toHaveBeenCalledOnce()
        expect(mockGetLayoutSnapshot).toHaveBeenCalledOnce()
        expect(ops.closeTree()).toBeNull()
        expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
          'The Hub could not check the current layout. Try the close again.',
        )
      }
      finally {
        mockGetLayoutSnapshot.mockImplementation(() => Promise.resolve({
          snapshot: snapshotFromLayoutState(getLayoutBridge()?.speculativeState()),
        }))
        dispose()
      }
    })
  })

  it('refuses a grouped close when an ordinary member has no workspace', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, harness } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
      // The child sits on a tile that no live node chain places in an existing workspace. The command would
      // close it, but no review and no Worker teardown could reach it.
      publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a', tileId: 'detached-tile' })
      const commit = vi.fn(async (_cmd: LayoutCommand) => committedOutcome())
      harness.onCommit = commit

      await expect(ops.closeTabTree([
        view.getAgentTab('agent-a')!,
      ])).resolves.toBe(false)

      expect(ops.closeTree()).toBeNull()
      expect(commit).not.toHaveBeenCalled()
      expect(mockInspectTabsClose).not.toHaveBeenCalled()
      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
        'One tab in this group has no workspace, so it cannot be reviewed. Nothing was closed.',
      )
      dispose()
    })
  })

  it('refuses a grouped close again when a member loses its workspace before confirmation', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
        mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema))
        const commit = vi.fn(async (_cmd: LayoutCommand) => ({
          kind: 'rejected' as const,
          reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED }),
        }))
        harness.onCommit = commit
        const flow = ops.closeTabTree([
          view.getAgentTab('agent-a')!,
        ])
        await settle()
        const open = ops.closeTree()!
        if (open.kind !== 'close')
          throw new Error('expected close review')
        expect(open.review.tabs.map(tab => tab.id)).toEqual(['agent-a', 'agent-b'])

        // The child moves to a tile that no live node chain places in an existing workspace.
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a', tileId: 'detached-tile' })
        mockShowWarnToast.mockClear()
        await expect(open.confirm(new Set())).resolves.toBeUndefined()

        await expect(flow).resolves.toBe(false)
        expect(ops.closeTree()).toBeNull()
        expect(commit).toHaveBeenCalledOnce()
        expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
          'One tab in this group has no workspace, so it cannot be reviewed. Nothing was closed.',
        )
      }
      finally {
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it('refuses a worktree review when an ordinary member of the checkout has no workspace', () => {
    createRoot((dispose) => {
      const { view, ops } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
      // The child sits on a tile that no live node chain places in an existing workspace.
      publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a', tileId: 'detached-tile' })

      expect(ops.captureWorktreeTabReview([
        view.getAgentTab('agent-a')!,
      ])).toBeUndefined()
      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
        'One tab in this checkout has no workspace, so its tabs cannot be reviewed or closed.',
      )
      dispose()
    })
  })

  it('refuses a worktree close that the dialog never reviewed', async () => {
    await createRoot(async (dispose) => {
      const { ops } = setup()

      await expect(ops.closeReviewedWorktree({ workerId: 'w-1', path: '/reviewed', selectionId: 'selection' })).resolves.toBe(false)
      await expect(ops.closeWorktreeTabsKeeping('w-1', '/reviewed')).resolves.toBe(false)

      expect(mockInspectWorktreeRemoval).not.toHaveBeenCalled()
      expect(mockInspectTabsClose).not.toHaveBeenCalled()
      expect(mockShowWarnToast).toHaveBeenNthCalledWith(1, 'The tabs for this checkout were not reviewed. Open this dialog again to review them.')
      expect(mockShowWarnToast).toHaveBeenNthCalledWith(2, 'The tabs for this checkout were not reviewed. Open this dialog again to review them.')
      expect(mockShowWarnToast).toHaveBeenCalledTimes(2)
      dispose()
    })
  })

  it('refuses a reviewed worktree close when a child of a live tab has no workspace', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        const root = view.getAgentTab('agent-a')!
        const reviewed = ops.captureWorktreeTabReview([root])
        expect(reviewed).toBeDefined()
        // A child that no live node chain places in an existing workspace arrives after the review.
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a', tileId: 'detached-tile' })
        const commit = vi.fn(async () => committedOutcome())
        harness.onCommit = commit
        mockInspectWorktreeRemoval.mockResolvedValue({
          liveTabs: [
            { tabType: TabType.AGENT, tabId: root.id },
          ],
        })
        const refresh = vi.fn()
        mockShowWarnToast.mockClear()

        await expect(ops.closeReviewedWorktree({
          workerId: 'w-1',
          path: '/reviewed',
          selectionId: 'selection',
          reviewed,
          onRefresh: refresh,
        })).resolves.toBe(false)

        expect(refresh).not.toHaveBeenCalled()
        expect(commit).not.toHaveBeenCalled()
        expect(mockInspectTabsClose).not.toHaveBeenCalled()
        expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(
          'One tab in this checkout has no workspace, so its tabs cannot be reviewed or closed.',
        )
      }
      finally {
        mockInspectWorktreeRemoval.mockReset()
        dispose()
      }
    })
  })

  it('requires a new confirmation when a kept checkout changes and closes independent worktrees separately', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
        publisher.publish(TabType.AGENT, 'unplaced', { workerId: 'w-1', nativeRootAgentId: 'agent-a', tileId: 'missing-leaf' })
        expect(view.getAgentTab('unplaced')).toBeUndefined()
        const root = view.getById(TabType.AGENT, 'agent-a')!
        const child = view.getById(TabType.AGENT, 'agent-b')!
        const checkout = (tabId: string, path: string, token: string, dirty = false) => ({
          checkoutPath: path,
          target: LastTabCloseTarget.WORKTREE,
          disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
          tabs: [
            { tabId, tabType: TabType.AGENT },
          ],
          removalSelectionId: token,
          gitState: { hasUncommittedChanges: dirty },
        })
        const initial = create(InspectTabsCloseResponseSchema, {
          checkouts: [
            checkout(root.id, '/slow', 'slow'),
            checkout(child.id, '/independent', 'independent'),
          ],
        })
        const changed = create(InspectTabsCloseResponseSchema, {
          checkouts: [
            checkout(root.id, '/slow', '', true),
            checkout(child.id, '/independent', 'independent'),
          ],
        })
        mockInspectTabsClose.mockResolvedValueOnce(initial).mockResolvedValueOnce(changed).mockResolvedValue(initial)
        mockInspectWorktreeRemoval.mockResolvedValue({ blockedReason: '' })
        // The Worker waits for each listed close, and refuses the removal of a
        // checkout whose tab is still stopping.
        mockRemoveReviewedWorktree.mockImplementation(async (_worker: string, request: { path: string }) => request.path === '/slow'
          ? { outcome: ReviewedWorktreeRemovalOutcome.REFUSED, errorHint: 'a tab that uses this checkout is still stopping' }
          : { outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
        const commit = vi.fn(async () => committedOutcome())
        harness.onCommit = commit
        const flow = ops.closeTabTree([root])
        await settle()
        const firstTree = ops.closeTree()!
        if (firstTree.kind !== 'close')
          throw new Error('expected close review')
        await expect(firstTree.confirm(new Set())).resolves.toContain('checkout review changed')
        expect(commit).not.toHaveBeenCalled()
        const held = deferred<import('~/generated/proto/leapmux/v1/worker_tab_pb').TabCloseOutcome>()
        handleAgentClose.mockReturnValueOnce(held.promise).mockResolvedValueOnce(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))
        const secondTree = ops.closeTree()!
        if (secondTree.kind !== 'close')
          throw new Error('expected close review')
        const keys = secondTree.review.checkouts.map(row => JSON.stringify([row.workerId, row.review.checkoutPath, row.review.branchName]))
        const confirmation = secondTree.confirm(new Set(keys))
        await settle()
        // Both removals leave right after the commit: the Worker, not the
        // browser, waits for the closes.
        expect(mockRemoveReviewedWorktree.mock.calls.map(([, request]) => [request.path, request.removalSelectionId, request.force]).sort())
          .toEqual([
            ['/independent', 'independent', false],
            ['/slow', 'slow', false],
          ])
        held.resolve(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.FAILED }))
        await expect(confirmation).resolves.toBeUndefined()
        await expect(flow).resolves.toBe(true)
        await settle()
        expect(mockShowInfoToast).toHaveBeenCalledWith('The Hub confirmed a close request for 3 tabs.')
        expect(mockShowWarnToast).toHaveBeenCalledWith(expect.stringMatching(/AGENT agent-a.*AGENT agent-b.*AGENT unplaced.*The Worker refused to remove \/slow.*still stopping/s))
        expect(mockShowWarnToast).not.toHaveBeenCalledWith('/slow was kept on disk. Worker cleanup failed.')
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it('sends Keep only for the tabs of the worktrees that the user keeps in closeTabTree', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, harness } = setup()
        const ids = ['agent-kept', 'agent-deleted', 'agent-in-use', 'agent-on-branch', 'agent-in-both']
        for (const id of ids)
          publisher.publish(TabType.AGENT, id, { workerId: 'w-1' })
        const row = (path: string, tabIds: string[], over: { target?: LastTabCloseTarget, disposition?: TabCloseCheckoutDisposition } = {}) => ({
          checkoutPath: path,
          target: LastTabCloseTarget.WORKTREE,
          disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
          tabs: tabIds.map(tabId => ({ tabId, tabType: TabType.AGENT })),
          removalSelectionId: `selection-${path}`,
          ...over,
        })
        mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema, {
          checkouts: [
            row('/kept', ['agent-kept', 'agent-in-both']),
            row('/deleted', ['agent-deleted', 'agent-in-both']),
            row('/in-use', ['agent-in-use'], { disposition: TabCloseCheckoutDisposition.STILL_IN_USE }),
            row('/main', ['agent-on-branch'], { target: LastTabCloseTarget.BRANCH }),
          ],
        }))
        mockInspectWorktreeRemoval.mockResolvedValue({ blockedReason: '' })
        mockRemoveReviewedWorktree.mockResolvedValue({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
        harness.onCommit = vi.fn(async () => committedOutcome())
        handleAgentClose.mockResolvedValue(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))

        const flow = ops.closeTabTree(ids.map(id => view.getById(TabType.AGENT, id)!))
        await settle()
        const tree = ops.closeTree()!
        if (tree.kind !== 'close')
          throw new Error('expected close review')
        const deleted = tree.review.checkouts.find(checkout => checkout.review.checkoutPath === '/deleted')!
        await expect(tree.confirm(new Set([closeCheckoutKey(deleted)]))).resolves.toBeUndefined()
        await expect(flow).resolves.toBe(true)

        const answers = Object.fromEntries(handleAgentClose.mock.calls.map(([id, choice]) => [id, choice]))
        expect(answers).toEqual({
          'agent-kept': KEEP_WORKTREE,
          // The Worker can still refuse the deletion.
          'agent-deleted': NO_WORKTREE_CHOICE,
          'agent-in-both': NO_WORKTREE_CHOICE,
          'agent-in-use': NO_WORKTREE_CHOICE,
          'agent-on-branch': NO_WORKTREE_CHOICE,
        })
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it('forwards force=true only for forceable checkouts in closeTabTree and re-prompts if force reasons change', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
        const root = view.getById(TabType.AGENT, 'agent-a')!
        const child = view.getById(TabType.AGENT, 'agent-b')!
        const makeRow = (tabId: string, path: string, token: string, forceReasons: string[]) => ({
          checkoutPath: path,
          target: LastTabCloseTarget.WORKTREE,
          disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
          tabs: [
            { tabId, tabType: TabType.AGENT },
          ],
          removalSelectionId: token,
          ...(forceReasons.length > 0
            ? {
                worktreeRemovalVerdict: {
                  state: {
                    case: 'forceRequired' as const,
                    value: { reasons: forceReasons },
                  },
                },
              }
            : {}),
        })
        const initial = create(InspectTabsCloseResponseSchema, {
          checkouts: [
            makeRow(root.id, '/clean', 'clean-tok', []),
            makeRow(child.id, '/submod', 'submod-tok', ['Initialized submodule "vendor/lib" (its contents were not inspected)']),
          ],
        })
        // The quick recheck skips the walk, so it does not find the submodule.
        const quick = create(InspectTabsCloseResponseSchema, {
          checkouts: [
            makeRow(root.id, '/clean', '', []),
            makeRow(child.id, '/submod', '', []),
          ],
        })
        mockInspectTabsClose.mockImplementation(async (_worker, request: { skipTreeWalk: boolean }) => request.skipTreeWalk
          ? quick
          : initial)
        const changedReason = 'force deletion is required: The worktree has uncommitted or untracked changes'
        mockInspectWorktreeRemoval.mockResolvedValue({ blockedReason: '' })
        mockInspectWorktreeRemoval.mockResolvedValueOnce({ blockedReason: changedReason })
        mockRemoveReviewedWorktree.mockResolvedValue({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
        handleAgentClose.mockResolvedValue(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))
        const commit = vi.fn(async () => committedOutcome())
        harness.onCommit = commit

        const flow = ops.closeTabTree([root])
        await settle()
        const firstTree = ops.closeTree()!
        if (firstTree.kind !== 'close')
          throw new Error('expected close review')
        const keys = firstTree.review.checkouts.map(row => JSON.stringify([row.workerId, row.review.checkoutPath, row.review.branchName]))
        // Force reasons changed before confirm -> must refuse and refresh review without committing.
        await expect(firstTree.confirm(new Set(keys))).resolves.toBe(changedReason)
        expect(commit).not.toHaveBeenCalled()

        const secondTree = ops.closeTree()!
        if (secondTree.kind !== 'close')
          throw new Error('expected refreshed close review')
        await expect(secondTree.confirm(new Set(keys))).resolves.toBeUndefined()
        await expect(flow).resolves.toBe(true)
        await settle()

        // Each of the two confirmations proves both removals.
        expect(mockInspectWorktreeRemoval.mock.calls.map(([, req]) => [req.path, req.removalSelectionId, req.force]).sort())
          .toEqual([
            ['/clean', 'clean-tok', false],
            ['/clean', 'clean-tok', false],
            ['/submod', 'submod-tok', true],
            ['/submod', 'submod-tok', true],
          ])
        expect(mockRemoveReviewedWorktree.mock.calls.map(([, req]) => [req.path, req.removalSelectionId, req.force]).sort())
          .toEqual([
            ['/clean', 'clean-tok', false],
            ['/submod', 'submod-tok', true],
          ])
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it('releases the tree close once the commit lands, while the reviewed removal still runs', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
        publisher.publish(TabType.AGENT, 'agent-c', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-d', { workerId: 'w-1', parentTabId: 'agent-c' })
        const root = view.getById(TabType.AGENT, 'agent-a')!
        const otherRoot = view.getById(TabType.AGENT, 'agent-c')!
        const prepared = makeReviewedCheckout(root.id)
        prepared.checkouts[0]!.removalSelectionId = 'remove-token'
        mockInspectTabsClose.mockResolvedValue(prepared)
        mockInspectWorktreeRemoval.mockResolvedValue({ blockedReason: '' })
        const removal = deferred<unknown>()
        mockRemoveReviewedWorktree.mockReturnValue(removal.promise)
        handleAgentClose.mockResolvedValue(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))
        harness.onCommit = vi.fn(async () => committedOutcome())

        let settled: boolean | undefined
        void ops.closeTabTree([root]).then((value) => {
          settled = value
        })
        await settle()
        const tree = ops.closeTree()!
        if (tree.kind !== 'close')
          throw new Error('expected close review')
        const row = tree.review.checkouts[0]!
        await expect(tree.confirm(new Set([
          JSON.stringify([row.workerId, row.review.checkoutPath, row.review.branchName]),
        ]))).resolves.toBeUndefined()
        await settle()

        expect(settled, 'the tree close returns while the removal reply is held').toBe(true)
        expect(mockRemoveReviewedWorktree).toHaveBeenCalledOnce()
        // The guard that serializes tree closes is free again.
        const second = ops.closeTabTree([otherRoot])
        await settle()
        expect(ops.closeTree()?.kind).toBe('close')
        ops.closeTree()!.cancel()
        await expect(second).resolves.toBe(false)

        removal.resolve({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
        await settle()
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it('offers layout-only recovery for a missing Worker and keeps live grandchildren attached', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, handleTerminalClose, harness } = setup(DEFAULT_SCROLL_STATE, () => undefined)
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'missing' })
      publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'live', parentTabId: 'agent-a' })
      publisher.publish(TabType.TERMINAL, 'grandchild', { workerId: 'live', parentTabId: 'agent-b' })
      mockGetWorker.mockRejectedValueOnce(new ConnectError('worker not found', Code.NotFound))
      const commit = vi.fn(async () => committedOutcome())
      harness.onCommit = commit
      const flow = ops.handleTabClose(view.getAgentTab('agent-a')!)
      await settle()
      const recovery = ops.closeTree()!
      expect(recovery.kind).toBe('lost-worker-recovery')
      if (recovery.kind !== 'lost-worker-recovery')
        throw new Error('expected lost-worker-recovery')
      expect(recovery.hints.at(-1)).toContain('will move to the top level')
      expect(commit).not.toHaveBeenCalled()
      await expect(recovery.confirm()).resolves.toBeUndefined()
      await expect(flow).resolves.toBe(true)
      const request = (commit.mock.calls as unknown[][])[0]?.[0]
      expect(request).toMatchObject({
        kind: {
          case: 'closeTabs',
          value: {
            guards: [],
            tabs: [
              { tabId: 'agent-a' },
            ],
            reparents: [
              {
                tab: { tabId: 'agent-b' },
                parentTabId: '',
              },
            ],
          },
        },
      })
      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(handleTerminalClose).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('refreshes a stale leaf from the Hub and reviews a newly observed child before submitting again', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, harness } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
      const root = view.getAgentTab('agent-a')!
      const commit = vi.fn().mockImplementationOnce(async () => {
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: root.id })
        return {
          kind: 'rejected' as const,
          reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED }),
        }
      }).mockResolvedValue(committedOutcome())
      harness.onCommit = commit
      mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema))
      const flow = ops.handleTabClose(root)
      await settle()
      const refreshed = ops.closeTree()!
      if (refreshed.kind !== 'close')
        throw new Error('expected close review')
      expect(refreshed.review.tabs.map(tab => tab.id)).toEqual(['agent-a', 'agent-b'])
      expect(commit).toHaveBeenCalledOnce()
      expect(handleAgentClose).not.toHaveBeenCalled()
      await expect(refreshed.confirm(new Set())).resolves.toBeUndefined()
      await expect(flow).resolves.toBe(true)
      expect(commit).toHaveBeenCalledTimes(2)
      mockInspectTabsClose.mockReset()
      dispose()
    })
  })

  it.each([true, false])('blocks pre-close even when force is %s and the second proof would succeed', async (force) => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        const root = view.getAgentTab('agent-a')!
        const commit = vi.fn(async () => committedOutcome())
        harness.onCommit = commit
        mockInspectTabsClose.mockResolvedValue(makeReviewedCheckout(root.id))
        mockInspectWorktreeRemoval.mockResolvedValueOnce({
          liveTabs: [
            { tabType: root.type, tabId: root.id },
          ],
          blockedReason: 'additional directory',
        })
          .mockResolvedValue({ blockedReason: '' })
        const reviewed = ops.captureWorktreeTabReview([root])
        expect(await ops.closeReviewedWorktree({
          workerId: 'w-1',
          path: '/reviewed',
          selectionId: 'proof',
          reviewed,
          force,
        })).toBe(false)
        expect(commit).not.toHaveBeenCalled()
        expect(mockShowWarnToast).toHaveBeenCalledWith('additional directory')
      }
      finally {
        mockInspectWorktreeRemoval.mockReset()
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it.each(['refused', 'disconnected'])('keeps reviewed tabs open when the final selection check is %s', async (failure) => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, harness } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
      const root = view.getAgentTab('agent-a')!
      const reviewed = ops.captureWorktreeTabReview([root])
      const dependencies = deferred<ReturnType<typeof makeReviewedCheckout>>()
      const refresh = vi.fn()
      const commit = vi.fn(async () => committedOutcome())
      harness.onCommit = commit
      mockInspectTabsClose.mockImplementationOnce(() => dependencies.promise)
      mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean }) => {
        if (request.includeLiveTabs) {
          return Promise.resolve({
            liveTabs: [
              { tabType: TabType.AGENT, tabId: root.id },
            ],
          })
        }
        if (failure === 'disconnected')
          return Promise.reject(new Error('Worker disconnected'))
        return Promise.resolve({ blockedReason: 'The reviewed checkout selection expired.' })
      })
      try {
        const result = ops.closeReviewedWorktree({
          workerId: 'w-1',
          path: '/reviewed',
          selectionId: 'original-selection',
          reviewed,
          onRefresh: refresh,
        })
        await settle()
        expect(mockInspectTabsClose).toHaveBeenCalledOnce()
        expect(mockInspectWorktreeRemoval).not.toHaveBeenCalledWith('w-1', expect.objectContaining({ removalSelectionId: 'original-selection' }))
        expect(commit).not.toHaveBeenCalled()
        dependencies.resolve(makeReviewedCheckout(root.id))
        await expect(result).resolves.toBe(false)
        expect(selectionProofs()).toEqual([
          [
            'w-1',
            { path: '/reviewed', removalSelectionId: 'original-selection', force: false },
          ],
        ])
        expect(commit).not.toHaveBeenCalled()
        expect(handleAgentClose).not.toHaveBeenCalled()
        expect(mockRemoveReviewedWorktree).not.toHaveBeenCalled()
        if (failure === 'refused') {
          expect(refresh).toHaveBeenCalledOnce()
          expect(mockShowWarnToast).toHaveBeenCalledWith('The reviewed checkout selection expired.')
        }
        else {
          expect(refresh).not.toHaveBeenCalled()
          expect(mockShowWarnToast).toHaveBeenCalledWith('The Worker could not verify the reviewed checkout.')
        }
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it('proves a reviewed selection once, before it commits and removes the checkout', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        const root = view.getById(TabType.AGENT, 'agent-a')!
        const order: string[] = []
        const commit = vi.fn(async () => {
          order.push('commit')
          return committedOutcome()
        })
        harness.onCommit = commit
        mockInspectTabsClose.mockResolvedValue(makeReviewedCheckout(root.id))
        mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean, removalSelectionId?: string }) => {
          if (request.includeLiveTabs) {
            return Promise.resolve({
              liveTabs: [
                { tabType: TabType.AGENT, tabId: root.id },
              ],
            })
          }
          order.push('proof')
          return Promise.resolve({ blockedReason: '' })
        })
        handleAgentClose.mockResolvedValue(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))
        mockRemoveReviewedWorktree.mockImplementation(async () => {
          order.push('remove')
          return { outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED }
        })

        await expect(ops.closeReviewedWorktree({
          workerId: 'w-1',
          path: '/reviewed',
          selectionId: 'original-selection',
          reviewed: ops.captureWorktreeTabReview([root]),
        }))
          .resolves
          .toBe(true)

        expect(order).toEqual(['proof', 'commit', 'remove'])
        expect(selectionProofs()).toEqual([
          [
            'w-1',
            { path: '/reviewed', removalSelectionId: 'original-selection', force: false },
          ],
        ])
        expect(handleAgentClose).toHaveBeenCalledExactlyOnceWith(root.id, NO_WORKTREE_CHOICE, 'w-1')
        expect(mockRemoveReviewedWorktree).toHaveBeenCalledExactlyOnceWith('w-1', {
          path: '/reviewed',
          removalSelectionId: 'original-selection',
          closingTabs: [
            expect.objectContaining({ tabType: TabType.AGENT, tabId: root.id }),
          ],
          force: false,
        }, { waitWhileConnected: true, retryUnavailable: false })
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it('sends the reviewed removal right after the commit, and returns while the close and the removal still run', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        const root = view.getById(TabType.AGENT, 'agent-a')!
        harness.onCommit = vi.fn(async () => committedOutcome())
        mockInspectTabsClose.mockResolvedValue(makeReviewedCheckout(root.id))
        mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean }) => Promise.resolve(request.includeLiveTabs
          ? {
              liveTabs: [
                { tabType: TabType.AGENT, tabId: root.id },
              ],
            }
          : { blockedReason: '' }))
        const close = deferred<import('~/generated/proto/leapmux/v1/worker_tab_pb').TabCloseOutcome>()
        handleAgentClose.mockReturnValue(close.promise)
        const removal = deferred<unknown>()
        mockRemoveReviewedWorktree.mockReturnValue(removal.promise)

        let settled: boolean | undefined
        void ops.closeReviewedWorktree({
          workerId: 'w-1',
          path: '/reviewed',
          selectionId: 'original-selection',
          reviewed: ops.captureWorktreeTabReview([root]),
        })
          .then((value) => { settled = value })
        await settle()

        expect(settled, 'the flow returns after the commit').toBe(true)
        expect(mockRemoveReviewedWorktree).toHaveBeenCalledExactlyOnceWith('w-1', {
          path: '/reviewed',
          removalSelectionId: 'original-selection',
          closingTabs: [
            expect.objectContaining({ tabType: TabType.AGENT, tabId: root.id }),
          ],
          force: false,
        }, { waitWhileConnected: true, retryUnavailable: false })

        close.resolve(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))
        removal.resolve({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
        await settle()
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it.each([
    {
      label: 'a deleted branch',
      reply: () => Promise.resolve({
        outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED,
        branchCleanup: { branchName: 'feature/login', keptReason: '' },
      }),
      info: 'Deleted worktree /reviewed and branch feature/login.',
      warn: undefined,
    },
    {
      label: 'a deleted branch with its commit',
      reply: () => Promise.resolve({
        outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED,
        branchCleanup: { branchName: 'feature/login', keptReason: '', deletedCommit: REVIEWED_HEAD },
      }),
      info: `Deleted worktree /reviewed and branch feature/login. The branch pointed at commit ${REVIEWED_HEAD}.`,
      copiesCommit: true,
      warn: undefined,
    },
    {
      label: 'a kept branch',
      reply: () => Promise.resolve({
        outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED,
        branchCleanup: { branchName: 'feature/login', keptReason: 'Another worktree has this branch checked out.' },
      }),
      info: 'Deleted worktree /reviewed.',
      warn: 'Kept branch feature/login. Another worktree has this branch checked out.',
    },
    {
      label: 'no branch step',
      reply: () => Promise.resolve({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED }),
      info: 'Deleted worktree /reviewed.',
      warn: undefined,
    },
    {
      label: 'a tracking cleanup that failed',
      reply: () => Promise.resolve({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED, cleanupWarning: 'the tracking row changed before cleanup' }),
      info: 'Deleted worktree /reviewed.',
      warn: 'the tracking row changed before cleanup',
    },
    {
      label: 'a refusal',
      reply: () => Promise.resolve({ outcome: ReviewedWorktreeRemovalOutcome.REFUSED, errorHint: 'a tab that uses this checkout is still stopping' }),
      info: undefined,
      warn: 'The Worker refused to remove /reviewed. a tab that uses this checkout is still stopping',
    },
    {
      label: 'an uncertain removal',
      reply: () => Promise.resolve({ outcome: ReviewedWorktreeRemovalOutcome.UNCERTAIN, errorHint: 'git worktree remove: exit 128' }),
      info: undefined,
      warn: 'The Worker could not confirm removal of /reviewed. git worktree remove: exit 128',
    },
    {
      label: 'a lost reply',
      // A fresh promise: a spy marks the promise that it returns as handled,
      // which would hide an unhandled rejection of the detached removal.
      reply: () => Promise.reject(new Error('the channel closed')).then(response => response),
      info: undefined,
      warn: 'The Worker could not confirm removal of /reviewed.',
    },
  ])('reports the reviewed removal of $label after the flow returned', async ({ reply, info, copiesCommit, warn }) => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        const root = view.getById(TabType.AGENT, 'agent-a')!
        harness.onCommit = vi.fn(async () => committedOutcome())
        mockInspectTabsClose.mockResolvedValue(makeReviewedCheckout(root.id))
        mockInspectWorktreeRemoval.mockImplementation((_worker: string, request: { includeLiveTabs?: boolean }) => Promise.resolve(request.includeLiveTabs
          ? {
              liveTabs: [
                { tabType: TabType.AGENT, tabId: root.id },
              ],
            }
          : { blockedReason: '' }))
        handleAgentClose.mockResolvedValue(create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }))
        const removal = deferred<void>()
        mockRemoveReviewedWorktree.mockImplementation(async () => {
          await removal.promise
          return reply()
        })

        await expect(ops.closeReviewedWorktree({
          workerId: 'w-1',
          path: '/reviewed',
          selectionId: 'original-selection',
          reviewed: ops.captureWorktreeTabReview([root]),
        }))
          .resolves
          .toBe(true)
        mockShowInfoToast.mockClear()
        mockShowWarnToast.mockClear()
        removal.resolve()
        await settle()

        if (info && copiesCommit) {
          expect(mockShowInfoToast).toHaveBeenCalledExactlyOnceWith(info, {
            label: 'Copy Commit ID',
            run: expect.any(Function),
          })
        }
        else if (info) {
          expect(mockShowInfoToast).toHaveBeenCalledExactlyOnceWith(info)
        }
        else {
          expect(mockShowInfoToast).not.toHaveBeenCalled()
        }
        if (warn)
          expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining(warn))
        else
          expect(mockShowWarnToast).not.toHaveBeenCalled()
      }
      finally {
        mockInspectTabsClose.mockReset()
        mockInspectWorktreeRemoval.mockReset()
        mockRemoveReviewedWorktree.mockReset()
        dispose()
      }
    })
  })

  it('reports an unverified checkout error once and keeps every other item error', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, addAgent } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1' })
        addAgent('agent-d')
        publisher.publish(TabType.AGENT, 'agent-d', { workerId: 'w-1' })
        publisher.publish(TabType.AGENT, 'agent-c', { workerId: 'w-2' })
        const hinted = view.getById(TabType.AGENT, 'agent-a')!
        const unread = view.getById(TabType.AGENT, 'agent-b')!
        const elsewhere = view.getById(TabType.AGENT, 'agent-c')!
        const outside = view.getById(TabType.AGENT, 'agent-d')!
        const verification = 'The Worker could not verify the linked checkout.'
        const reading = 'The Worker could not read the tab.'
        // The first Worker echoes its unverified row onto hinted, reports an
        // independent error for unread, and the row's text for a tab that the
        // row does not hold. The second Worker reports the same text too.
        mockInspectTabsClose.mockImplementation((workerId: string) => Promise.resolve(create(InspectTabsCloseResponseSchema, workerId === 'w-1'
          ? {
              items: [
                {
                  tab: { tabType: TabType.AGENT, tabId: hinted.id },
                  errorHint: verification,
                },
                {
                  tab: { tabType: TabType.AGENT, tabId: unread.id },
                  errorHint: reading,
                },
                {
                  tab: { tabType: TabType.AGENT, tabId: outside.id },
                  errorHint: verification,
                },
              ],
              checkouts: [
                {
                  checkoutPath: '/reviewed',
                  disposition: TabCloseCheckoutDisposition.UNVERIFIED,
                  errorHint: verification,
                  tabs: [
                    { tabType: TabType.AGENT, tabId: hinted.id },
                  ],
                },
              ],
            }
          : {
              items: [
                {
                  tab: { tabType: TabType.AGENT, tabId: elsewhere.id },
                  errorHint: verification,
                },
              ],
            })))
        const flow = ops.closeTabTree([hinted, unread, outside, elsewhere])
        await settle()
        const tree = ops.closeTree()!
        if (tree.kind !== 'close')
          throw new Error('expected close review')

        // Only the echo of the row is omitted.
        expect(tree.review.hints).toEqual([reading, verification, verification])
        expect(tree.review.checkouts.map(row => [row.workerId, row.review.checkoutPath, row.review.errorHint]))
          .toEqual([
            ['w-1', '/reviewed', verification],
          ])

        tree.cancel()
        await expect(flow).resolves.toBe(false)
      }
      finally {
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it('prepares a push on request, and refuses one without a token before any push or refresh', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, harness } = setup()
        publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
        const root = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema, {
          checkouts: [
            {
              checkoutPath: '/reviewed',
              target: LastTabCloseTarget.BRANCH,
              disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
              tabs: [
                { tabType: TabType.AGENT, tabId: root.id },
              ],
              branchName: 'main',
              headSha: 'abcdef1234567890',
              pushWorkingDir: '/reviewed/packages',
            },
          ],
        }))
        const commit = vi.fn(async () => committedOutcome())
        harness.onCommit = commit
        const flow = ops.closeTabTree([root])
        await settle()
        const tree = ops.closeTree()!
        if (tree.kind !== 'close')
          throw new Error('expected close review')
        const row = tree.review.checkouts[0]!
        const reads = mockGetLayoutSnapshot.mock.calls.length

        expect(mockPrepareReviewedPush, 'the review must not wait for the remote').not.toHaveBeenCalled()
        mockPrepareReviewedPush.mockResolvedValueOnce({ push: { selectionId: 'token' }, unavailableReason: '' })
        await expect(tree.preparePush(row)).resolves.toEqual({ push: { selectionId: 'token' } })
        expect(mockPrepareReviewedPush).toHaveBeenCalledExactlyOnceWith('w-1', {
          workingDir: '/reviewed/packages',
          checkoutPath: '/reviewed',
          branchName: 'main',
          headSha: 'abcdef1234567890',
        }, { waitWhileConnected: true, retryUnavailable: false })
        mockPrepareReviewedPush.mockResolvedValueOnce({ unavailableReason: 'no access' })
        await expect(tree.preparePush(row)).resolves.toEqual({ unavailableReason: 'no access' })
        mockPrepareReviewedPush.mockRejectedValueOnce(new Error('disconnected'))
        await expect(tree.preparePush(row)).resolves.toHaveProperty('unavailableReason')

        await expect(tree.push(row, create(TabCloseReviewedPushSchema))).resolves.toBe('The reviewed push selection is unavailable.')

        expect(mockPushBranch).not.toHaveBeenCalled()
        expect(mockInspectTabsClose).toHaveBeenCalledOnce()
        expect(mockGetLayoutSnapshot).toHaveBeenCalledTimes(reads)
        expect(commit).not.toHaveBeenCalled()
        tree.cancel()
        await expect(flow).resolves.toBe(false)
      }
      finally {
        mockInspectTabsClose.mockReset()
        dispose()
      }
    })
  })

  it('includes a new independent root and its descendants in the refreshed worktree review', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, harness } = setup()
      publisher.publish(TabType.AGENT, 'initial-root', { workerId: 'w-1' })
      const initial = view.getAgentTab('initial-root')!
      const reviewed = ops.captureWorktreeTabReview([initial])
      publisher.publish(TabType.AGENT, 'new-root', { workerId: 'w-1' })
      publisher.publish(TabType.AGENT, 'new-child', { workerId: 'another-worker', parentTabId: 'new-root' })
      const commit = vi.fn(async () => committedOutcome())
      harness.onCommit = commit
      const refresh = vi.fn<NonNullable<Parameters<typeof ops.closeReviewedWorktree>[0]['onRefresh']>>()
      mockInspectWorktreeRemoval.mockResolvedValue({
        liveTabs: [
          { tabType: TabType.AGENT, tabId: initial.id },
          { tabType: TabType.AGENT, tabId: 'new-root' },
        ],
      })
      try {
        const result = await ops.closeReviewedWorktree({
          workerId: 'w-1',
          path: '/reviewed',
          selectionId: 'selection',
          reviewed,
          onRefresh: refresh,
        })
        expect(result).toBe(false)
        expect(commit).not.toHaveBeenCalled()
        expect(handleAgentClose).not.toHaveBeenCalled()
        expect(refresh).toHaveBeenCalledOnce()
        const replacement = refresh.mock.calls[0]![0]
        expect(replacement.tabs.map(tab => tab.id)).toEqual([initial.id, 'new-root', 'new-child'])
        await expect(ops.closeWorktreeTabsKeeping('w-1', '/reviewed', replacement)).resolves.toBe(true)
        expect(handleAgentClose.mock.calls).toEqual([
          [initial.id, KEEP_WORKTREE, 'w-1'],
          ['new-root', KEEP_WORKTREE, 'w-1'],
          ['new-child', NO_WORKTREE_CHOICE, 'another-worker'],
        ])
        expect(mockRemoveReviewedWorktree).not.toHaveBeenCalled()
      }
      finally {
        mockInspectWorktreeRemoval.mockReset()
        dispose()
      }
    })
  })

  it('waits for the Hub to commit the reviewed subtree before keeping the worktree', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, harness } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1', position: 'a' })
      publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', position: 'b', parentTabId: 'agent-a' })
      const root = view.getById(TabType.AGENT, 'agent-a')!
      const child = view.getById(TabType.AGENT, 'agent-b')!
      const ack = deferred<LayoutCommandOutcome>()
      const commit = vi.fn(() => ack.promise)
      harness.onCommit = commit

      mockInspectWorktreeRemoval.mockResolvedValueOnce({
        liveTabs: [
          { tabType: TabType.AGENT, tabId: root.id },
        ],
      })
      const result = ops.closeWorktreeTabsKeeping('w-1', '/reviewed', ops.captureWorktreeTabReview([root]))
      await settle()
      expect(commit).toHaveBeenCalledWith(expect.objectContaining({
        kind: {
          case: 'closeTabs',
          value: expect.objectContaining({
            tabs: expect.arrayContaining([
              expect.objectContaining({ tabId: child.id }),
            ]),
            guards: expect.arrayContaining([
              expect.objectContaining({
                tab: expect.objectContaining({ tabId: child.id }),
                expectedParentTabId: root.id,
              }),
            ]),
          }),
        },
      }), undefined)
      expect(handleAgentClose).not.toHaveBeenCalled()

      ack.resolve(committedOutcome())
      await expect(result).resolves.toBe(true)
      expect(handleAgentClose.mock.calls).toEqual([
        [root.id, KEEP_WORKTREE, 'w-1'],
        [child.id, NO_WORKTREE_CHOICE, 'w-1'],
      ])
      expect(mockShowInfoToast).toHaveBeenCalledWith('Tabs closed. Worktree kept on disk.')
      dispose()
    })
  })

  it('keeps the reviewed close unresolved after the Hub cannot acknowledge it', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, harness } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
      const root = view.getById(TabType.AGENT, 'agent-a')!
      harness.onCommit = vi.fn(async () => ({ kind: 'unknown' as const, idempotencyKey: 'k' }))

      mockInspectWorktreeRemoval.mockResolvedValueOnce({
        liveTabs: [
          { tabType: TabType.AGENT, tabId: root.id },
        ],
      })
      await expect(ops.closeWorktreeTabsKeeping('w-1', '/reviewed', ops.captureWorktreeTabReview([root]))).resolves.toBe(false)
      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(mockShowInfoToast).not.toHaveBeenCalled()
      expect(mockShowWarnToast).toHaveBeenCalledWith('The Hub could not confirm this close. Check the current workspace tabs.')
      dispose()
    })
  })

  it('requires another worktree review after an attach and detach change the edge revision', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, harness } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
      publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: 'agent-a' })
      const root = view.getById(TabType.AGENT, 'agent-a')!
      const reviewed = ops.captureWorktreeTabReview([root])
      publisher.presentation(TabType.AGENT, 'agent-b', { parentTabId: '' })
      publisher.presentation(TabType.AGENT, 'agent-b', { parentTabId: 'agent-a' })
      const commit = vi.fn(async () => committedOutcome())
      harness.onCommit = commit

      mockInspectWorktreeRemoval.mockResolvedValueOnce({
        liveTabs: [
          { tabType: TabType.AGENT, tabId: root.id },
        ],
      })
      await expect(ops.closeWorktreeTabsKeeping('w-1', '/reviewed', reviewed)).resolves.toBe(false)
      expect(commit).not.toHaveBeenCalled()
      expect(handleAgentClose).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('refuses a worktree keep when a child joined after the review', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, harness } = setup()
      publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
      const root = view.getById(TabType.AGENT, 'agent-a')!
      const reviewed = ops.captureWorktreeTabReview([root])
      publisher.publish(TabType.AGENT, 'agent-b', { workerId: 'w-1', parentTabId: root.id })
      const commit = vi.fn(async () => committedOutcome())
      harness.onCommit = commit

      mockInspectWorktreeRemoval.mockResolvedValueOnce({
        liveTabs: [
          { tabType: TabType.AGENT, tabId: root.id },
        ],
      })
      await expect(ops.closeWorktreeTabsKeeping('w-1', '/reviewed', reviewed)).resolves.toBe(false)
      expect(commit).not.toHaveBeenCalled()
      expect(handleAgentClose).not.toHaveBeenCalled()
      dispose()
    })
  })

  /**
   * `closeTabWithAction` skips the inspect+confirm prompt (the delete-branch
   * flow already asked once for the whole group), but takes the same
   * cross-workspace branch as `handleTabClose`: the RPC is addressed to the
   * tab's own worker and workspace rather than the active one's.
   *
   * DeleteBranchDialog opened against another workspace's branch row is how
   * this is reached. Before the projection unified them, the tab existed only
   * in that workspace's registry snapshot, `agentOps.handleAgentClose`
   * resolved its worker from the ACTIVE store, found nothing, and the agent
   * survived the "delete branch" it was supposed to be closed by.
   */
  function setupCross(type: TabType, id: string, meta: Record<string, unknown> = {}) {
    const harness = installTestLayoutBridge({ workspaceId: 'ws-other', rootTileId: 'tile-cross' })
    const stores = createTestTabStores('ws-other')
    const chatStore = createChatStore()
    const handleAgentClose = vi.fn()
    const handleTerminalClose = vi.fn()

    addTestTab({
      type,
      id,
      tileId: harness.rootTileId,
      position: 'a',
      workerId: 'w-cross',
    })
    if (Object.keys(meta).length > 0)
      stores.metadata.patch(id, meta)

    const ops = useTabOperations({
      diffView: () => 'unified',
      openBrowserDraft: vi.fn(),
      openComputerDraft: vi.fn(),
      view: stores.view,
      metadata: stores.metadata,
      selection: stores.selection,
      visibleKeyForTile: tileId => stores.selection.activeKeyForTile(tileId),
      chatStore,
      layoutStore: stores.layoutStore,
      agentOps: { handleAgentClose } as never,
      termOps: { handleTerminalClose } as never,
      activeTab: () => stores.selection.activeTabForWorkspace('ws-active'),
      getCurrentTabContext: () => ({
        workerId: 'w-active',
        workingDir: '/tmp',
        homeDir: '/home/test',
        gitToplevel: '',
      }),
      focusEditor: vi.fn(),
      getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
      getActiveWorkspaceId: () => 'ws-active',
      busyProbe: {
        probe: async () => null,
        checkMany: async () => ({ busyTabs: [], errors: [] }),
      },
      workerOnlineState: () => true,
      creation: createTestTabCreation(stores),
    })
    return {
      ...stores,
      ops,
      tab: stores.view.getById(type, id)!,
      handleAgentClose,
      handleTerminalClose,
    }
  }

  it('cross-workspace AGENT: routes through the shared handler and tombstones the tab', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleAgentClose } = setupCross(TabType.AGENT, 'agent-cross')

      void ops.closeTabWithAction(tab, KEEP_WORKTREE)

      expect(handleAgentClose).toHaveBeenCalledWith('agent-cross', KEEP_WORKTREE)
      expect(mockCloseTab).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('cross-workspace TERMINAL: routes through the shared handler', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleTerminalClose } = setupCross(TabType.TERMINAL, 'term-cross')

      void ops.closeTabWithAction(tab, REMOVE_REVIEWED)

      expect(handleTerminalClose).toHaveBeenCalledWith('term-cross', REMOVE_REVIEWED)
      expect(mockCloseTab).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('cross-workspace FILE: revokes the path and skips the agent/terminal handlers', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, view, handleAgentClose, handleTerminalClose }
        = setupCross(TabType.FILE, 'file-cross', { filePath: '/repo/x.md' })

      void ops.closeTabWithAction(tab, KEEP_WORKTREE)

      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(handleTerminalClose).not.toHaveBeenCalled()
      expect(mockCloseTab).toHaveBeenCalledTimes(1)
      expect(mockCloseTab.mock.calls[0]?.[0]).toBe('w-cross')
      expect(mockCloseTab.mock.calls[0]?.[1]).toMatchObject({
        tab: { tabType: TabType.FILE, tabId: 'file-cross' },
        worktreeAction: WorktreeAction.KEEP,
      })
      expect(view.getById(TabType.FILE, 'file-cross')).toBeUndefined()
      dispose()
    })
  })
})

// Variant of setup() that exposes the layoutStore so focus-migration
// behavior is directly assertable. The shared setup() seeds two AGENT
// tabs on tile-1 the same way; this variant adds a tile-other tab so
// migrateFocusAfterTabClose has somewhere to move focus to.
function setupForFocusMigration() {
  installTestLayoutBridge({ rootTileId: 'root-leaf' })
  const stores = createTestTabStores('ws-test')
  const { view, metadata, selection, layoutStore } = stores
  const chatStore = createChatStore()

  // Two real leaves. A tab parked on an id absent from the projected tree
  // never resolves into the view, so the focus target has to actually exist.
  const otherTileId = layoutStore.splitTile('root-leaf', 'horizontal')!
  const [tileA, tileB] = layoutStore.getAllTileIds()
  // The split produced exactly two leaves; the throw is the type-level guard alone.
  if (tileA === undefined || tileB === undefined)
    throw new Error('expected two tiles after split')
  const homeTileId = tileB === otherTileId
    ? tileA
    : tileB
  layoutStore.setFocusedTile(homeTileId)

  addAgent(stores, 'agent-a', homeTileId)
  addAgent(stores, 'agent-other', otherTileId)
  selection.setActiveById(TabType.AGENT, 'agent-a')

  const handleAgentClose = vi.fn()
  const handleTerminalClose = vi.fn()
  const ops = useTabOperations({
    diffView: () => 'unified',
    openBrowserDraft: vi.fn(),
    openComputerDraft: vi.fn(),
    view,
    metadata,
    selection,
    visibleKeyForTile: tileId => selection.activeKeyForTile(tileId),
    chatStore,
    layoutStore,
    agentOps: { handleAgentClose } as never,
    termOps: { handleTerminalClose } as never,
    activeTab: () => selection.activeTabForWorkspace('ws-test'),
    getCurrentTabContext: () => ({
      workerId: 'w-1',
      workingDir: '/tmp',
      homeDir: '/home/test',
      gitToplevel: '',
    }),
    focusEditor: vi.fn(),
    getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
    getActiveWorkspaceId: () => 'ws-test',
    busyProbe: {
      probe: async () => null,
      checkMany: async () => ({ busyTabs: [], errors: [] }),
    },
    workerOnlineState: () => true,
    creation: createTestTabCreation(stores),
  })
  return {
    ...stores,
    ops,
    homeTileId,
    otherTileId,
    handleAgentClose,
    handleTerminalClose,
  }
}

// "A tab rename is open" is what stops every automatic focus in the shell from
// blurring the inline rename input -- a blur COMMITS it, so a stolen focus ends
// the rename and the next keystrokes land somewhere else.
//
// It is registered PER TILE because every tile renders its own `TabBar`. A
// single accessor answered for whichever tile registered last, so in a split
// layout a rename in any other tile read as "not editing" and every guard
// waved it through.
describe('useTabOperations tab-rename state', () => {
  it('reports no rename when nothing is registered', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      expect(ops.isTabEditing()).toBe(false)
      dispose()
    })
  })

  it('sees a rename in ANY tile, not just the one that registered last', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      const [editingLeft, setEditingLeft] = createSignal(false)
      const [editingRight, setEditingRight] = createSignal(false)
      // Two tiles, registered in order. Under one shared accessor the second
      // would erase the first and this case would fail on the left tile.
      ops.setIsTabEditing(() => editingLeft())
      ops.setIsTabEditing(() => editingRight())

      expect(ops.isTabEditing()).toBe(false)
      setEditingLeft(true)
      expect(ops.isTabEditing(), 'a rename in the FIRST-registered tile').toBe(true)
      setEditingLeft(false)
      setEditingRight(true)
      expect(ops.isTabEditing(), 'a rename in the last-registered tile').toBe(true)
      dispose()
    })
  })

  it('forgets a tile that deregistered, so a closed tile cannot report forever', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      const deregister = ops.setIsTabEditing(() => true)
      expect(ops.isTabEditing()).toBe(true)

      // What `TabBar`'s onCleanup calls. Without it a tile closed mid-rename
      // leaves an accessor over a disposed signal that keeps answering true,
      // and every automatic focus stays suppressed for the page's life.
      deregister()
      expect(ops.isTabEditing()).toBe(false)
      dispose()
    })
  })

  // A deregister removes only the registration it belongs to. A remount
  // registers before the outgoing bar cleans up, so a delete keyed on the tile
  // alone would drop the LIVE accessor and leave every automatic focus
  // unguarded -- the exact state this map exists to detect. Today that ordering
  // cannot occur, because Solid disposes a computation before it runs the
  // replacement; the point is that the map no longer depends on it.
  it('ignores a deregister from a registration a remount already replaced', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      const staleDeregister = ops.setIsTabEditing(() => false)
      ops.setIsTabEditing(() => true)

      staleDeregister()

      expect(ops.isTabEditing()).toBe(true)
      dispose()
    })
  })
})
describe('useTabOperations handleFileOpen navigation targets', () => {
  afterEach(() => {
    mockRegisterTabPayload.mockReset()
    mockRegisterTabPayload.mockImplementation(() => Promise.resolve({}))
    mockShowWarnToast.mockReset()
  })

  it('reuses an existing FILE tab across #foo -> #bar -> #foo with monotonic nonces and switches diff mode to working', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, metadata, addFile, harness } = setup()
        addFile('file-nav-1', '/repo/a.md')
        publisher.presentation(TabType.FILE, 'file-nav-1', { fileViewMode: TabFileViewMode.UNIFIED_DIFF })

        void ops.handleFileOpen('/repo/a.md', undefined, { workerId: 'w-1', workingDir: '/repo' }, { fragment: 'foo' })
        expect(mockRegisterTabPayload).not.toHaveBeenCalled()
        expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)).toHaveLength(1)
        const first = metadata.get('file-nav-1')?.fileTarget
        expect(first).toEqual({ fragment: 'foo', nonce: 1 })
        expect(view.getFileTab('file-nav-1')?.fileViewMode).toBe('working')
        expect(harness.submittedCommands).toContainEqual(expect.objectContaining({
          kind: {
            case: 'setTabPresentation',
            value: expect.objectContaining({
              tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'file-nav-1' }),
              fileViewMode: TabFileViewMode.WORKING,
            }),
          },
        }))

        void ops.handleFileOpen('/repo/a.md', undefined, { workerId: 'w-1', workingDir: '/repo' }, { fragment: 'bar' })
        expect(metadata.get('file-nav-1')?.fileTarget).toEqual({ fragment: 'bar', nonce: 2 })

        void ops.handleFileOpen('/repo/a.md', undefined, { workerId: 'w-1', workingDir: '/repo' }, { fragment: 'foo' })
        expect(metadata.get('file-nav-1')?.fileTarget).toEqual({ fragment: 'foo', nonce: 3 })
        expect(mockRegisterTabPayload).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('deduplicates in-flight opens before onCommitted and switches a diff open joined by a fragment to working', async () => {
    await createRoot(async (dispose) => {
      const persisted = deferred<object>()
      try {
        const { ops, view, metadata } = setup()
        mockRegisterTabPayload.mockReturnValueOnce(persisted.promise)

        void ops.handleFileOpen('/repo/a.md', 'changed')
        void ops.handleFileOpen('/repo/a.md', undefined, undefined, { fragment: 'bar' })
        await Promise.resolve()
        expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)

        persisted.resolve({})
        await settle()

        const files = view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)
        expect(files).toHaveLength(1)
        expect(metadata.get(files[0]!.id)?.fileTarget).toEqual({ fragment: 'bar', nonce: 1 })
        expect(view.getFileTab(files[0]!.id)?.fileViewMode).toBe('working')
      }
      finally {
        persisted.resolve({})
        await settle()
        dispose()
      }
    })
  })

  it('patches a newer target arriving between onCommitted and completion when isCurrent() holds', async () => {
    await createRoot(async (dispose) => {
      const completionGate = deferred<boolean>()
      try {
        let capturedOnCommitted: ((pub: { tab?: { tabId?: string } }, isCurrent: () => boolean) => void) | undefined
        const creation = {
          registerPayload: vi.fn((arg: { onCommitted?: (pub: { tab?: { tabId?: string } }, isCurrent: () => boolean) => void }) => {
            capturedOnCommitted = arg.onCommitted
            return completionGate.promise
          }),
        } as unknown as TabCreationCoordinator
        const { ops, metadata } = setup(DEFAULT_SCROLL_STATE, () => true, { creation })

        let current = true
        void ops.handleFileOpen('/repo/b.md', undefined, undefined, { fragment: 'first' })
        capturedOnCommitted?.({
          tab: { tabId: 'tab-b' },
        }, () => current)
        expect(metadata.get('tab-b')?.fileTarget).toEqual({ fragment: 'first', nonce: 1 })

        // Second click arrives after onCommitted but before Hub CRDT completion settles.
        void ops.handleFileOpen('/repo/b.md', undefined, undefined, { fragment: 'second' })
        expect(creation.registerPayload).toHaveBeenCalledTimes(1)
        expect(metadata.get('tab-b')?.fileTarget).toEqual({ fragment: 'second', nonce: 2 })

        // Once isCurrent() flips false (e.g. account/lifetime change), a later click must NOT patch the stale tab.
        current = false
        void ops.handleFileOpen('/repo/b.md', undefined, undefined, { fragment: 'stale' })
        expect(creation.registerPayload).toHaveBeenCalledTimes(1)
        expect(metadata.get('tab-b')?.fileTarget).toEqual({ fragment: 'second', nonce: 2 })

        completionGate.resolve(true)
        await settle()
      }
      finally {
        completionGate.resolve(true)
        await settle()
        dispose()
      }
    })
  })

  it('commits the newest fragment when retrying after a non-definitive transport error', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, metadata } = setup()
        mockRegisterTabPayload.mockRejectedValueOnce(new ChannelError('transport', 'channel temporarily closed'))

        void ops.handleFileOpen('/repo/retry-frag.md', undefined, undefined, { fragment: 'first' })
        await settle()
        expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)).toHaveLength(0)

        void ops.handleFileOpen('/repo/retry-frag.md', undefined, undefined, { fragment: 'second' })
        await settle()

        const files = view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)
        expect(files).toHaveLength(1)
        expect(metadata.get(files[0]!.id)?.fileTarget).toEqual({ fragment: 'second', nonce: 2 })
      }
      finally {
        dispose()
      }
    })
  })

  it('clears retained fileTarget when a subsequent targetless open follows a non-definitive transport error', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, metadata } = setup()
        mockRegisterTabPayload.mockRejectedValueOnce(new ChannelError('transport', 'temporary drop'))

        void ops.handleFileOpen('/repo/plain-after-fail.md', undefined, undefined, { fragment: 'stale' })
        await settle()
        expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)).toHaveLength(0)

        void ops.handleFileOpen('/repo/plain-after-fail.md')
        await settle()

        const files = view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)
        expect(files).toHaveLength(1)
        expect(metadata.get(files[0]!.id)?.fileTarget).toBeUndefined()
      }
      finally {
        dispose()
      }
    })
  })
})

describe('useTabOperations artifacts library tab', () => {
  afterEach(() => {
    mockRegisterTabPayload.mockReset()
    mockRegisterTabPayload.mockImplementation(() => Promise.resolve({}))
    mockUpdateArtifactTabRevision.mockReset()
    mockUpdateArtifactTabRevision.mockImplementation(defaultUpdateArtifactTabRevision)
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(answerCloseTab())
    mockShowWarnToast.mockReset()
    mockShowInfoToast.mockReset()
  })

  it('opens an Artifacts Library tab once, deduplicates repeat opens, and closes it via workerTab.closeTab without git inspection', async () => {
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        void (async () => {
          try {
            const { ops, view } = setup()
            mockRegisterTabPayload.mockClear()
            mockCloseTab.mockClear()
            mockInspectLastTabClose.mockClear()

            await ops.handleOpenArtifactsLibrary('w-1', {
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            }, '/repo')
            await settle()

            const tabs = view.forWorkspace('ws-test').filter(t => t.type === TabType.ARTIFACTS)
            expect(tabs).toHaveLength(1)
            expect(mockRegisterTabPayload).toHaveBeenCalledOnce()

            // Repeat open for the same workspace (even from another worker) focuses the single existing tab.
            await ops.handleOpenArtifactsLibrary('w-1', {
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            }, '/repo')
            await ops.handleOpenArtifactsLibrary('w-2', {
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            }, '/repo-2')
            await settle()
            expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.ARTIFACTS)).toHaveLength(1)
            expect(mockRegisterTabPayload).toHaveBeenCalledOnce()

            // Closing the Artifacts Library tab routes directly to workerTab.closeTab without inspectLastTabClose.
            await ops.handleTabClose(tabs[0]!)
            await settle()
            expect(mockInspectLastTabClose).not.toHaveBeenCalled()
            expect(mockCloseTab).toHaveBeenCalledWith('w-1', expect.objectContaining({
              tab: expect.objectContaining({ tabType: TabType.ARTIFACTS, tabId: tabs[0]!.id }),
            }))
            resolve()
          }
          catch (err) {
            reject(err)
          }
          finally {
            dispose()
          }
        })()
      })
    })
  })

  it('keeps one Memory and Overview per workspace and honors cancellation before closing an editor', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, metadata } = setup(undefined, undefined, { closeGuard: () => async () => false })
        const selection = { scope: 'current', interval: 'last', openedAt: 10, lastVisit: 2 } as const
        await Promise.all([ops.openMemoryTab({ entryId: 'old' }), ops.openMemoryTab({ entryId: 'new' })])
        await ops.openOverviewTab(selection)
        await settle()
        await ops.openOverviewTab({ ...selection, scope: 'all' })
        const tabs = view.forWorkspace('ws-test')
        const memories = tabs.filter(tab => tab.type === TabType.MEMORY)
        expect(memories).toHaveLength(1)
        const memory = memories[0]!
        expect(metadata.get(memory.id)?.memoryTarget?.entryId).toBe('new')
        const overviews = tabs.filter(tab => tab.type === TabType.OVERVIEW)
        expect(overviews).toHaveLength(1)
        expect(metadata.get(overviews[0]!.id)?.overviewTarget?.scope).toBe('all')
        expect(await ops.handleTabClose(memory)).toBe(false)
        expect(view.getById(memory.type, memory.id)).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('opens saved Automations and attempts by Worker and object ID without touching their agents', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, metadata, handleAgentClose } = setup()
        const ref = { automationId: 'job', workerId: 'w-1', workspaceId: 'ws-test', name: 'Job' }
        await ops.openAutomationTab(ref, 'runs')
        await settle()
        await ops.openAutomationTab(ref, 'edit')
        for (const agentId of ['first', 'second', 'first']) {
          await ops.openPreviousAttempt({ workerId: 'w-2', agentId })
          await settle()
        }
        const tabs = view.forWorkspace('ws-test')
        const jobs = tabs.filter(tab => tab.type === TabType.AUTOMATION)
        expect(jobs).toHaveLength(1)
        expect(metadata.get(jobs[0]!.id)?.automationTarget?.view).toBe('edit')
        const attempts = tabs.filter(tab => tab.type === TabType.PREVIOUS_ATTEMPT)
        expect(attempts.map(t => t.attemptAgentId).sort()).toEqual(['first', 'second'])
        expect(attempts.every(t => t.workerId === 'w-2' && t.id !== t.attemptAgentId)).toBe(true)
        expect(await ops.handleTabClose(attempts[0]!)).toBe(true)
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('does not register utility tabs in an archive', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops } = setup(undefined, undefined, { isWorkspaceArchived: () => true })
        mockRegisterTabPayload.mockClear()
        expect(await ops.openMemoryTab({})).toBe(false)
        expect(await ops.openPreviousAttempt({ workerId: 'w-1', agentId: 'first' })).toBe(false)
        expect(await ops.openAutomationTab({ automationId: 'job', workerId: 'w-1', workspaceId: 'ws-test', name: 'Job' }, 'runs')).toBe(false)
        expect(mockRegisterTabPayload).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('opens one Side Chats tab, passes each target to it, and closes it without git inspection', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, metadata } = setup()
        mockRegisterTabPayload.mockClear()
        mockCloseTab.mockClear()
        mockInspectLastTabClose.mockClear()

        await expect(ops.handleOpenSideChatsTab({ workerId: 'w-2', chatId: 'chat-1' })).resolves.toBe(true)
        await settle()
        const sideChats = () => view.forWorkspace('ws-test').filter(t => t.type === TabType.SIDE_CHATS)
        expect(sideChats()).toHaveLength(1)
        const tab = sideChats()[0]!
        const target = () => metadata.get(tab.id)?.sideChatTarget
        expect(target()).toMatchObject({ workerId: 'w-2', chatId: 'chat-1' })
        const firstNonce = target()!.nonce

        // The same target again is a new request, so the tab applies it again.
        await ops.handleOpenSideChatsTab({ workerId: 'w-2', chatId: 'chat-1' })
        await settle()
        expect(target()!.nonce).toBeGreaterThan(firstNonce)
        metadata.patch(tab.id, { sideChatTarget: null })
        await ops.handleOpenSideChatsTab()
        await settle()
        expect(target()).toBeNull()
        expect(sideChats()).toHaveLength(1)
        expect(mockRegisterTabPayload).toHaveBeenCalledOnce()

        await ops.handleTabClose(tab)
        await settle()
        expect(mockInspectLastTabClose).not.toHaveBeenCalled()
        expect(mockCloseTab).toHaveBeenCalledOnce()
      }
      finally {
        dispose()
      }
    })
  })

  it('registers an explicit child artifact tab with parentTabId without colliding with top-level dedup', async () => {
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        void (async () => {
          try {
            const { ops, view } = setup()
            mockRegisterTabPayload.mockClear()

            const address = create(ArtifactAddressSchema, {
              ref: { artifactId: 'art-1', revisionId: 'rev-1' },
              source: {
                reference: { case: 'library', value: true },
              },
            })
            await ops.handleArtifactOpen(address, {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            })
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)

            // Explicit child open under parent 'agent-1' registers a separate child viewer with parentTabId.
            await ops.handleArtifactOpen(address, {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              parentTabId: 'agent-1',
            })
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            const artifactTabs = view.forWorkspace('ws-test').filter(t => t.type === TabType.ARTIFACT)
            expect(artifactTabs).toHaveLength(2)
            expect(artifactTabs.map(t => t.parentTabId || '').toSorted()).toEqual(['', 'agent-1'])
            resolve()
          }
          catch (err) {
            reject(err)
          }
          finally {
            dispose()
          }
        })()
      })
    })
  })

  it('routes unopened files, chat images, and artifacts to archived preview dialogs while focusing already-open tabs', async () => {
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        void (async () => {
          try {
            const onArchivedPreview = vi.fn()
            const { ops, addFile, selection, metadata } = setup(undefined, undefined, {
              isWorkspaceArchived: wsId => wsId === 'ws-test',
              onArchivedPreview,
            })
            mockRegisterTabPayload.mockClear()

            // Unopened file -> archived file preview dialog (zero registerTabPayload calls).
            await ops.handleFileOpen('/repo/README.md', 'changed', { workerId: 'w-1', workingDir: '/repo' })
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(onArchivedPreview).toHaveBeenLastCalledWith(expect.objectContaining({
              kind: 'file',
              workerId: 'w-1',
              workspaceId: 'ws-test',
              filePath: '/repo/README.md',
              openSource: 'changed',
            }))

            // Already-open file -> focuses existing tab instead of opening preview dialog.
            addFile('open-file-1', '/repo/open.ts')
            onArchivedPreview.mockClear()
            await ops.handleFileOpen('/repo/open.ts', undefined, { workerId: 'w-1', workingDir: '/repo' })
            expect(onArchivedPreview).not.toHaveBeenCalled()
            expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('open-file-1')

            // Unopened transcript image -> archived image preview dialog; absolute filePath routes to file preview.
            ops.handleChatImageOpen({
              agentId: 'agent-a',
              seq: 9n,
              index: 0,
              title: 'Mockup',
              workerId: 'w-1',
              workingDir: '/repo',
            })
            expect(onArchivedPreview).toHaveBeenLastCalledWith({
              kind: 'image',
              workerId: 'w-1',
              workspaceId: 'ws-test',
              agentId: 'agent-a',
              seq: 9n,
              imageIndex: 0,
              title: 'Mockup',
            })
            ops.handleChatImageOpen({
              agentId: 'agent-a',
              seq: 10n,
              index: 0,
              filePath: '/repo/screenshot.png',
              title: 'Disk screenshot',
              workerId: 'w-1',
              workingDir: '/repo',
            })
            expect(onArchivedPreview).toHaveBeenLastCalledWith(expect.objectContaining({
              kind: 'file',
              filePath: '/repo/screenshot.png',
            }))

            // Unopened artifact -> archived artifact preview dialog; already-open artifact focuses its tab.
            const address = create(ArtifactAddressSchema, {
              ref: { artifactId: 'art-arch', revisionId: 'rev-arch' },
              source: {
                reference: { case: 'library', value: true },
              },
            })
            await ops.handleArtifactOpen(address, { workerId: 'w-1', workspaceId: 'ws-test', tileId: 'tile-1' }, 'source')
            expect(onArchivedPreview).toHaveBeenLastCalledWith({
              kind: 'artifact',
              workerId: 'w-1',
              workspaceId: 'ws-test',
              address,
              mode: 'source',
            })

            // Child-origin artifact & file opens in an archived workspace still route to preview dialogs,
            // and artifact opens without tileId focus existing tabs or open archived previews cleanly.
            const childRev = create(ArtifactAddressSchema, {
              ref: { artifactId: 'art-arch', revisionId: 'rev-arch-2' },
              source: {
                reference: { case: 'library', value: true },
              },
            })
            onArchivedPreview.mockClear()
            await ops.handleArtifactOpen(childRev, {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              parentTabId: 'agent-1',
              title: 'Child v2',
            })
            expect(onArchivedPreview).toHaveBeenLastCalledWith({
              kind: 'artifact',
              workerId: 'w-1',
              workspaceId: 'ws-test',
              address: childRev,
              mode: undefined,
              title: 'Child v2',
            })
            onArchivedPreview.mockClear()
            await ops.handleFileOpen('/repo/child.ts', undefined, {
              workerId: 'w-1',
              workingDir: '/repo',
              workspaceId: 'ws-test',
              parentTabId: 'agent-1',
            })
            expect(onArchivedPreview).toHaveBeenLastCalledWith(expect.objectContaining({
              kind: 'file',
              filePath: '/repo/child.ts',
            }))

            addTestTab({
              type: TabType.ARTIFACT,
              id: 'open-art-1',
              tileId: 'tile-1',
              position: 'z',
              workerId: 'w-1',
            })
            metadata.patch('open-art-1', { artifactAddress: address })
            onArchivedPreview.mockClear()
            await ops.handleArtifactOpen(address, { workerId: 'w-1', workspaceId: 'ws-test' })
            expect(onArchivedPreview).not.toHaveBeenCalled()
            expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('open-art-1')
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()

            // Opening a new Artifacts Library tab in an archived workspace is refused without CRDT writes.
            await expect(ops.handleOpenArtifactsLibrary('w-1', { workspaceId: 'ws-test', tileId: 'tile-1' })).resolves.toBe(false)
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            resolve()
          }
          catch (err) {
            reject(err)
          }
          finally {
            dispose()
          }
        })()
      })
    })
  })

  it.each([
    ['ARTIFACTS', TabType.ARTIFACTS, 'artifacts-lib-1'],
    ['IMAGE', TabType.IMAGE, 'image-tab-1'],
  ] as const)('commits Hub retirement before calling Worker CloseTab for %s tabs', async (_label, tabType, tabId) => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, harness } = setup()
        mockCloseTab.mockClear()
        mockInspectLastTabClose.mockClear()
        publisher.publish(tabType, tabId, { workerId: 'w-1' })
        const tab = view.getById(tabType, tabId)!
        expect(tab).toBeDefined()

        const held = deferred<LayoutCommandOutcome>()
        const commit = vi.fn(() => held.promise)
        harness.onCommit = commit

        const closing = ops.handleTabClose(tab)
        await settle()

        expect(commit).toHaveBeenCalledOnce()
        expect(mockInspectLastTabClose).not.toHaveBeenCalled()
        expect(mockCloseTab).not.toHaveBeenCalled()
        expect(ops.closingTabKeys().has(`${tabType}:${tabId}`)).toBe(true)

        held.resolve(committedOutcome())
        await expect(closing).resolves.toBe(true)
        await settle()

        expect(ops.closingTabKeys().has(`${tabType}:${tabId}`)).toBe(false)
        expect(mockCloseTab).toHaveBeenCalledExactlyOnceWith('w-1', expect.objectContaining({
          tab: { tabType, tabId },
        }))
      }
      finally {
        dispose()
      }
    })
  })

  it('aborts closing an ARTIFACTS tab and warns when Hub rejects retirement', async () => {
    await createRoot(async (dispose) => {
      try {
        const { ops, view, harness } = setup()
        mockCloseTab.mockClear()
        mockShowWarnToast.mockClear()
        publisher.publish(TabType.ARTIFACTS, 'artifacts-lib-reject', { workerId: 'w-1' })
        const tab = view.getById(TabType.ARTIFACTS, 'artifacts-lib-reject')!

        harness.onCommit = vi.fn(async () => ({
          kind: 'rejected' as const,
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.INVALID_WORKER_REF,
          }),
        }))

        await expect(ops.handleTabClose(tab)).resolves.toBe(false)
        expect(mockCloseTab).not.toHaveBeenCalled()
        expect(mockShowWarnToast).toHaveBeenCalledOnce()
        expect(ops.closingTabKeys().has(`${TabType.ARTIFACTS}:artifacts-lib-reject`)).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it('activates an existing artifact tab and switches its revision instead of opening a new tab', async () => {
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        void (async () => {
          try {
            const { ops, view, selection, metadata } = setup()
            mockRegisterTabPayload.mockClear()

            const rev1 = create(ArtifactAddressSchema, {
              ref: { artifactId: 'art-same', revisionId: 'rev-1' },
              source: {
                reference: { case: 'tabId', value: 'existing-art-tab' },
              },
            })
            const rev2 = create(ArtifactAddressSchema, {
              ref: { artifactId: 'art-same', revisionId: 'rev-2' },
              source: {
                reference: { case: 'library', value: true },
              },
            })
            addTestTab({
              type: TabType.ARTIFACT,
              id: 'existing-art-tab',
              tileId: 'tile-1',
              position: 'b',
              workerId: 'w-1',
            })
            metadata.patch('existing-art-tab', { artifactAddress: rev1 })

            await ops.handleArtifactOpen(rev2, {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            })
            await settle()

            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            const artifactTabs = view.forWorkspace('ws-test').filter(t => t.type === TabType.ARTIFACT)
            expect(artifactTabs).toHaveLength(1)
            expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('existing-art-tab')
            expect(metadata.get('existing-art-tab')?.artifactAddress?.ref?.revisionId).toBe('rev-2')
            expect(metadata.get('existing-art-tab')?.artifactAddress?.source?.reference).toEqual({
              case: 'tabId',
              value: 'existing-art-tab',
            })
            resolve()
          }
          catch (err) {
            reject(err)
          }
          finally {
            dispose()
          }
        })()
      })
    })
  })

  it('handles out-of-order revision switches, errors, archived local switches, and child-scoped dedup', async () => {
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        void (async () => {
          try {
            const { ops, view, selection, metadata } = setup()
            mockRegisterTabPayload.mockClear()
            mockUpdateArtifactTabRevision.mockClear()
            mockShowWarnToast.mockClear()

            const rev = (revisionId: string, sourceTabId?: string) => create(ArtifactAddressSchema, {
              ref: { artifactId: 'art-multi', revisionId },
              source: sourceTabId
                ? {
                    reference: { case: 'tabId', value: sourceTabId },
                  }
                : {
                    reference: { case: 'library', value: true },
                  },
            })

            addTestTab({
              type: TabType.ARTIFACT,
              id: 'art-top',
              tileId: 'tile-1',
              position: 'b',
              workerId: 'w-1',
            })
            metadata.patch('art-top', {
              artifactAddress: rev('rev-1', 'art-top'),
            })

            // Rapid revision switches serialize per tab and coalesce queued switches so only the latest wins.
            const firstSwitch = deferred<{ address: ArtifactAddress }>()
            const thirdSwitch = deferred<{ address: ArtifactAddress }>()
            mockUpdateArtifactTabRevision
              .mockImplementationOnce(() => firstSwitch.promise)
              .mockImplementationOnce(() => thirdSwitch.promise)

            const p1 = ops.handleArtifactOpen(rev('rev-2'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              targetTabId: 'art-top',
            })
            const p2 = ops.handleArtifactOpen(rev('rev-3'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              targetTabId: 'art-top',
            })
            const p3 = ops.handleArtifactOpen(rev('rev-4'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              targetTabId: 'art-top',
            })
            // While rev-2 is in flight, rev-3 and rev-4 must not fire concurrent RPCs; rev-4 supersedes rev-3.
            expect(mockUpdateArtifactTabRevision).toHaveBeenCalledTimes(1)
            await expect(p2).resolves.toBe(false)

            firstSwitch.resolve({
              address: rev('rev-2', 'art-top'),
            })
            await expect(p1).resolves.toBe(false)
            expect(mockUpdateArtifactTabRevision).toHaveBeenCalledTimes(2)
            expect(mockUpdateArtifactTabRevision.mock.calls[1]?.[1].address?.ref?.revisionId).toBe('rev-4')

            thirdSwitch.resolve({
              address: rev('rev-4', 'art-top'),
            })
            await expect(p3).resolves.toBe(true)
            expect(metadata.get('art-top')?.artifactAddress?.ref?.revisionId).toBe('rev-4')

            // Selecting the currently displayed revision while another switch is in flight queues a switch back.
            const midSwitch = deferred<{ address: ArtifactAddress }>()
            const backSwitch = deferred<{ address: ArtifactAddress }>()
            mockUpdateArtifactTabRevision.mockClear()
            mockUpdateArtifactTabRevision
              .mockImplementationOnce(() => midSwitch.promise)
              .mockImplementationOnce(() => backSwitch.promise)
            const pAway = ops.handleArtifactOpen(rev('rev-5'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              targetTabId: 'art-top',
            })
            const pBack = ops.handleArtifactOpen(rev('rev-4'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            })
            midSwitch.resolve({
              address: rev('rev-5', 'art-top'),
            })
            await expect(pAway).resolves.toBe(false)
            backSwitch.resolve({
              address: rev('rev-4', 'art-top'),
            })
            await expect(pBack).resolves.toBe(true)
            expect(metadata.get('art-top')?.artifactAddress?.ref?.revisionId).toBe('rev-4')

            // Worker error keeps current revision, does not steal focus or mutate view mode, and warns.
            addTestTab({
              type: TabType.TERMINAL,
              id: 'term-stay',
              tileId: 'tile-1',
              position: 'c',
              workerId: 'w-1',
            })
            selection.setActive(view.getTerminalTab('term-stay')!)
            mockUpdateArtifactTabRevision.mockRejectedValueOnce(new Error('revision gone'))
            await expect(ops.handleArtifactOpen(rev('rev-6'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            }, 'source')).resolves.toBe(false)
            expect(metadata.get('art-top')?.artifactAddress?.ref?.revisionId).toBe('rev-4')
            expect(metadata.get('art-top')?.artifactViewMode).toBeUndefined()
            expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('term-stay')
            expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot switch the version of the artifact', expect.any(Error))

            // Stale observer viewIdentity suppresses onObserved after async switch settles.
            let dialogInstance = 1
            const onObserved = vi.fn()
            const staleSwitch = deferred<{ address: ArtifactAddress }>()
            mockUpdateArtifactTabRevision.mockImplementationOnce(() => staleSwitch.promise)
            const pStale = ops.handleArtifactOpen(rev('rev-7'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              targetTabId: 'art-top',
            }, undefined, {
              viewIdentity: () => dialogInstance,
              onObserved,
              onError: vi.fn(),
            })
            dialogInstance = 2
            staleSwitch.resolve({
              address: rev('rev-7', 'art-top'),
            })
            await expect(pStale).resolves.toBe(true)
            expect(onObserved).not.toHaveBeenCalled()
            expect(metadata.get('art-top')?.artifactAddress?.ref?.revisionId).toBe('rev-7')

            // Child-scoped open does not collide with top-level tab; second child open reuses the child tab.
            publisher.publish(TabType.ARTIFACT, 'art-child', {
              workerId: 'w-1',
              parentTabId: 'agent-1',
            })
            metadata.patch('art-child', {
              artifactAddress: rev('rev-1', 'art-child'),
            })
            mockUpdateArtifactTabRevision.mockClear()

            await expect(ops.handleArtifactOpen(rev('rev-2'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              parentTabId: 'agent-1',
            })).resolves.toBe(true)
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(selection.activeTabForWorkspace('ws-test')?.id).toBe('art-child')
            expect(metadata.get('art-child')?.artifactAddress?.ref?.revisionId).toBe('rev-2')
            expect(metadata.get('art-top')?.artifactAddress?.ref?.revisionId).toBe('rev-7')

            // Same revisionId with targetTabId is a no-op with zero RPCs and updates view mode.
            mockUpdateArtifactTabRevision.mockClear()
            await expect(ops.handleArtifactOpen(rev('rev-7'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
              targetTabId: 'art-top',
            }, 'source')).resolves.toBe(true)
            expect(mockUpdateArtifactTabRevision).not.toHaveBeenCalled()
            expect(view.getArtifactTab('art-top')?.artifactViewMode).toBe('source')

            // Three concurrent opens of different revisions of a brand-new artifact create one tab and coalesce to the third revision.
            const firstReg = deferred<Record<string, never>>()
            mockRegisterTabPayload.mockClear()
            mockRegisterTabPayload.mockImplementationOnce(() => firstReg.promise)
            mockUpdateArtifactTabRevision.mockClear()
            const newRev = (revisionId: string) => create(ArtifactAddressSchema, {
              ref: { artifactId: 'art-concurrent', revisionId },
              source: {
                reference: { case: 'library', value: true },
              },
            })
            const openOne = ops.handleArtifactOpen(newRev('r1'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            })
            const openTwo = ops.handleArtifactOpen(newRev('r2'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            })
            const openThree = ops.handleArtifactOpen(newRev('r3'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
              tileId: 'tile-1',
            }, 'source')
            await expect(openTwo).resolves.toBe(false)
            firstReg.resolve({})
            await expect(openOne).resolves.toBe(true)
            await expect(openThree).resolves.toBe(true)
            const createdTab = view.forWorkspace('ws-test').find(
              t => t.type === TabType.ARTIFACT && t.id !== 'art-top' && t.id !== 'art-child',
            )!
            expect(createdTab).toBeDefined()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
            expect(mockUpdateArtifactTabRevision).toHaveBeenCalledTimes(1)
            expect(metadata.get(createdTab.id)?.artifactAddress?.ref?.revisionId).toBe('r3')
            expect(view.getArtifactTab(createdTab.id)?.artifactViewMode).toBe('source')

            // Archived workspace switches an already-open artifact tab locally without Worker RPCs.
            const archived = setup(undefined, undefined, {
              isWorkspaceArchived: wsId => wsId === 'ws-test',
            })
            mockRegisterTabPayload.mockClear()
            mockUpdateArtifactTabRevision.mockClear()
            addTestTab({
              type: TabType.ARTIFACT,
              id: 'art-arch-open',
              tileId: 'tile-1',
              position: 'd',
              workerId: 'w-1',
            })
            archived.metadata.patch('art-arch-open', {
              artifactAddress: rev('rev-1', 'art-arch-open'),
            })
            await expect(archived.ops.handleArtifactOpen(rev('rev-2'), {
              workerId: 'w-1',
              workspaceId: 'ws-test',
            })).resolves.toBe(true)
            expect(mockUpdateArtifactTabRevision).not.toHaveBeenCalled()
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(archived.selection.activeTabForWorkspace('ws-test')?.id).toBe('art-arch-open')
            expect(archived.metadata.get('art-arch-open')?.artifactAddress?.ref?.revisionId).toBe('rev-2')
            resolve()
          }
          catch (err) {
            reject(err)
          }
          finally {
            dispose()
          }
        })()
      })
    })
  })

  describe('closed-tab recording', () => {
    it('records routine single-tab closes (Agent, Terminal, File, Browser, Artifact with artifactViewMode, and Subagent) with showUndoToast true', async () => {
      await createRoot(async (dispose) => {
        try {
          const onTabsClosed = vi.fn()
          const { ops, view, metadata, harness } = setup(undefined, undefined, { onTabsClosed })

          // Non-topology Agent, Terminal, File, Browser, Subagent, and Artifact closes.
          metadata.patch('agent-a', {
            agentProvider: AgentProvider.CLAUDE_CODE,
            workingDir: '/repo',
            title: 'Agent A',
            agentSessionId: 'sess-a',
          })
          addTestTab({
            type: TabType.TERMINAL,
            id: 'term-1',
            tileId: 'tile-1',
            position: 'c',
            workerId: 'w-1',
          })
          metadata.patch('term-1', {
            workingDir: '/repo',
            shell: '/bin/zsh',
            shellStartDir: '/repo',
            title: 'Shell',
          })
          addTestTab({
            type: TabType.FILE,
            id: 'file-1',
            tileId: 'tile-1',
            position: 'd',
            workerId: 'w-1',
          })
          metadata.patch('file-1', { workingDir: '/repo', filePath: '/repo/a.ts', displayMode: 'source' })
          addTestTab({
            type: TabType.BROWSER,
            id: 'browser-1',
            tileId: 'tile-1',
            position: 'e',
            workerId: 'w-1',
          })
          metadata.patch('browser-1', { workingDir: '/repo', browserUrl: 'https://example.com', browserNetworkWorkerId: '' })
          addTestTab({
            type: TabType.AGENT,
            id: 'sub-fallback',
            tileId: 'tile-1',
            position: 'f',
            workerId: 'w-1',
          })
          metadata.patch('sub-fallback', { parentAgentId: 'agent-b', rootAgentId: 'agent-b', title: 'Sub Fallback' })
          addTestTab({
            type: TabType.ARTIFACT,
            id: 'art-1',
            tileId: 'tile-1',
            position: 'g',
            workerId: 'w-1',
          })
          metadata.patch('art-1', {
            title: 'Plan',
            artifactViewMode: 'source',
            artifactAddress: create(ArtifactAddressSchema, {
              ref: { artifactId: 'aid-1', revisionId: 'rev-1' },
              source: {
                reference: { case: 'tabId', value: 'art-1' },
              },
            }),
          })
          harness.onCommit = vi.fn(async (cmd: LayoutCommand) => {
            if (cmd.kind.case === 'closeTabs' && cmd.kind.value.tabs.some(t => t.tabId === 'art-1')) {
              metadata.remove('art-1')
              return {
                kind: 'committed' as const,
                value: create(LayoutCommandCommittedSchema, {
                  closedArtifactPlacements: {
                    'art-1': { workspaceId: 'ws-test', workerId: 'w-1', tileId: 'tile-1' },
                  },
                }),
              }
            }
            return committedOutcome()
          })

          expect(await ops.handleTabClose(view.getAgentTab('agent-a')!)).toBe(true)
          expect(await ops.handleTabClose(view.getTerminalTab('term-1')!)).toBe(true)
          expect(await ops.handleTabClose(view.getFileTab('file-1')!)).toBe(true)
          expect(await ops.handleTabClose(view.getBrowserTab('browser-1')!)).toBe(true)
          expect(await ops.handleTabClose(view.getAgentTab('sub-fallback')!)).toBe(true)
          expect(await ops.handleTabClose(view.getArtifactTab('art-1')!)).toBe(true)

          // Native subagent view closed via closeNativeView (topology path).
          const commit = vi.fn(async () => committedOutcome())
          harness.onCommit = commit
          publisher.publish(TabType.AGENT, 'sub-native', { workerId: 'w-1', nativeRootAgentId: 'agent-b' })
          metadata.patch('sub-native', { parentAgentId: 'agent-b', rootAgentId: 'agent-b', title: 'Sub Native' })
          expect(await ops.handleTabClose(view.getAgentTab('sub-native')!)).toBe(true)

          expect(onTabsClosed).toHaveBeenCalledTimes(7)
          expect(onTabsClosed.mock.calls.map(c => [c[0], c[1][0].kind, c[2]])).toEqual([
            [
              'ws-test',
              'agent',
              { showUndoToast: true },
            ],
            [
              'ws-test',
              'terminal',
              { showUndoToast: true },
            ],
            [
              'ws-test',
              'file',
              { showUndoToast: true },
            ],
            [
              'ws-test',
              'browser',
              { showUndoToast: true },
            ],
            [
              'ws-test',
              'subagent',
              { showUndoToast: true },
            ],
            [
              'ws-test',
              'artifact',
              { showUndoToast: true },
            ],
            [
              'ws-test',
              'subagent',
              { showUndoToast: true },
            ],
          ])
          // Pre-close metadata capture preserved artifactViewMode even though submitConfirmed cleared metadata.
          expect(onTabsClosed.mock.calls[5]![1][0]).toMatchObject({
            kind: 'artifact',
            artifactId: 'aid-1',
            revisionId: 'rev-1',
            artifactViewMode: 'source',
          })
          // Terminal shell preserved.
          expect(onTabsClosed.mock.calls[1]![1][0]).toMatchObject({
            kind: 'terminal',
            shell: '/bin/zsh',
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('sets showUndoToast false for confirmed busy, keep-worktree last-tab, and unreachable-worker closes', async () => {
      await createRoot(async (dispose) => {
        try {
          const onTabsClosed = vi.fn()
          const busyReason: TabBusyReason = {
            kind: 'agent-work',
            activeBackgroundTasks: ['bg-1'],
            activeChildAgents: [],
          }
          const { ops, view, metadata } = setup(undefined, () => false, { onTabsClosed, busyReason })

          metadata.patch('agent-a', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'Busy Agent' })
          metadata.patch('agent-b', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'Last Tab Agent' })
          addTestTab({
            type: TabType.TERMINAL,
            id: 'term-offline',
            tileId: 'tile-1',
            position: 'c',
            workerId: 'w-1',
          })
          metadata.patch('term-offline', { title: 'Offline Term' })

          // 1. Confirmed busy close.
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })
          const busyPromise = ops.handleTabClose(view.getAgentTab('agent-a')!)
          await settle()
          ops.busyTabConfirmDialog.value()!.resolve(true)
          expect(await busyPromise).toBe(true)

          // 2. Keep-worktree last-tab dialog.
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })
          const lastPromise = ops.handleTabClose(view.getAgentTab('agent-b')!)
          await settle()
          ops.lastTabConfirmDialog.value()!.resolve({ kind: 'close-anyway' })
          expect(await lastPromise).toBe(true)

          // 3. Unreachable worker fallback.
          mockInspectLastTabClose.mockRejectedValueOnce(new ChannelError('transport', 'offline'))
          expect(await ops.handleTabClose(view.getTerminalTab('term-offline')!)).toBe(true)

          expect(onTabsClosed).toHaveBeenCalledTimes(3)
          for (const call of onTabsClosed.mock.calls)
            expect(call[2]).toEqual({ showUndoToast: false })
        }
        finally {
          dispose()
        }
      })
    })

    it('excludes collateral native subagent views when closing a root agent', async () => {
      await createRoot(async (dispose) => {
        try {
          const onTabsClosed = vi.fn()
          const { ops, view, metadata, harness } = setup(undefined, undefined, { onTabsClosed })
          harness.onCommit = vi.fn(async () => committedOutcome())
          publisher.publish(TabType.AGENT, 'root-1', { workerId: 'w-1' })
          metadata.patch('root-1', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'Root' })
          publisher.publish(TabType.AGENT, 'sub-collateral', { workerId: 'w-1', nativeRootAgentId: 'root-1' })
          metadata.patch('sub-collateral', { parentAgentId: 'root-1', rootAgentId: 'root-1', title: 'Collateral' })

          expect(await ops.handleTabClose(view.getAgentTab('root-1')!)).toBe(true)
          expect(onTabsClosed).toHaveBeenCalledOnce()
          expect(onTabsClosed.mock.calls[0]![1]).toHaveLength(1)
          expect(onTabsClosed.mock.calls[0]![1][0]).toMatchObject({ kind: 'agent', originalTabId: 'root-1' })
        }
        finally {
          dispose()
        }
      })
    })

    it('skips recording on worktree removal, lost-worker recovery, cancelled dialogs, rejected artifact close, failed commits, and mid-close account switches', async () => {
      await createRoot(async (dispose) => {
        try {
          const onTabsClosed = vi.fn()
          const { ops, view, metadata, harness } = setup(undefined, undefined, { onTabsClosed })
          metadata.patch('agent-a', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'A' })
          metadata.patch('agent-b', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'B' })

          // 1. WorktreeAction.REMOVE via last-tab dialog.
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true, worktreePath: '/wt' })
          const removePromise = ops.handleTabClose(view.getAgentTab('agent-a')!)
          await flush()
          ops.lastTabConfirmDialog.value()!.resolve({
            kind: 'schedule-delete',
            expectedHeadCommit: REVIEWED_HEAD,
            force: false,
            reviewedForceReasons: [],
          })
          expect(await removePromise).toBe(true)

          // 2. Cancelled last-tab dialog.
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })
          const cancelPromise = ops.handleTabClose(view.getAgentTab('agent-b')!)
          await flush()
          ops.lastTabConfirmDialog.value()!.resolve({ kind: 'cancel' })
          expect(await cancelPromise).toBe(false)

          // 3. Rejected closeArtifactTab.
          addTestTab({
            type: TabType.ARTIFACT,
            id: 'art-fail',
            tileId: 'tile-1',
            position: 'c',
            workerId: 'w-1',
          })
          metadata.patch('art-fail', {
            artifactAddress: create(ArtifactAddressSchema, {
              ref: { artifactId: 'aid', revisionId: 'rev' },
              source: {
                reference: { case: 'tabId', value: 'art-fail' },
              },
            }),
          })
          harness.onCommit = vi.fn(async () => {
            throw new Error('denied')
          })
          expect(await ops.handleTabClose(view.getArtifactTab('art-fail')!)).toBe(false)

          // 4. Failed topology commit.
          harness.onCommit = vi.fn(async () => ({
            kind: 'rejected' as const,
            reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.UNSPECIFIED }),
          }))
          publisher.publish(TabType.AGENT, 'agent-reject', { workerId: 'w-1' })
          metadata.patch('agent-reject', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'Reject' })
          expect(await ops.handleTabClose(view.getAgentTab('agent-reject')!)).toBe(false)

          // 5. Account switch mid-close (new bridge commits so isStillCurrentAccount() is the guard exercised).
          const inspectGate = deferred<{ shouldPrompt: boolean }>()
          mockInspectLastTabClose.mockReturnValueOnce(inspectGate.promise)
          harness.onCommit = vi.fn(async () => committedOutcome())
          const switchPromise = ops.handleTabClose(view.getAgentTab('agent-b')!)
          await flush()
          const otherHarness = installTestLayoutBridge({ rootTileId: 'tile-other', userId: 'other-user' })
          otherHarness.onCommit = vi.fn(async () => committedOutcome())
          inspectGate.resolve({ shouldPrompt: false })
          expect(await switchPromise).toBe(true)

          // 6. closeReviewedWorktree does not record.
          const s2 = setup(undefined, undefined, { onTabsClosed })
          s2.metadata.patch('agent-a', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'WT' })
          s2.harness.onCommit = vi.fn(async () => committedOutcome())
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          const review = s2.ops.captureWorktreeTabReview([
            s2.view.getAgentTab('agent-a')!,
          ])!
          mockInspectWorktreeRemoval
            .mockResolvedValueOnce({
              liveTabs: [
                { tabId: 'agent-a', tabType: TabType.AGENT },
              ],
              blockedReason: '',
            })
            .mockResolvedValueOnce({ blockedReason: '' })
          mockInspectTabsClose.mockResolvedValueOnce(makeReviewedCheckout('agent-a'))
          mockRemoveReviewedWorktree.mockResolvedValueOnce({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
          expect(await s2.ops.closeReviewedWorktree({
            workerId: 'w-1',
            path: '/reviewed',
            selectionId: 'sel-1',
            reviewed: review,
          })).toBe(true)

          // 7. reviewLostWorkerTab does not record, skips ack on rejection, and acks live attentionSeq on commit.
          const ack = vi.fn()
          const s3 = setup(undefined, () => false, {
            onTabsClosed,
          })
          useConfirmedAttentionPromotionAck({
            confirmedState: s3.harness.bridge.confirmedState,
            metadata: s3.metadata,
            attentionAck: { ack, pendingAckSeq: () => 0 },
          })
          s3.metadata.patch('agent-a', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'Lost' })
          s3.harness.onCommit = vi.fn(async () => ({
            kind: 'rejected' as const,
            reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE }),
          }))
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          publisher.publish(TabType.AGENT, 'agent-del-child', {
            workerId: 'w-2',
            parentTabId: 'agent-a',
            attentionMode: 2,
          })
          s3.metadata.patch('agent-del-child', { attentionSeq: 9n, ackSeq: 1n })
          mockGetWorker.mockRejectedValueOnce(new ConnectError('gone', Code.NotFound))
          const lostPromise = s3.ops.handleTabClose(s3.view.getAgentTab('agent-a')!)
          await settle()
          const lostDialog = s3.ops.closeTree()!
          expect(lostDialog.kind).toBe('lost-worker-recovery')
          if (lostDialog.kind === 'lost-worker-recovery') {
            expect(await lostDialog.confirm()).toContain('refused')
            expect(ack).not.toHaveBeenCalled()
            s3.harness.onCommit = vi.fn(async () => committedOutcome())
            s3.metadata.patch('agent-del-child', { attentionSeq: 12n })
            await lostDialog.confirm()
          }
          expect(await lostPromise).toBe(true)
          expect(ack).toHaveBeenCalledExactlyOnceWith({ workerId: 'w-2', tabType: 'agent', tabId: 'agent-del-child' }, 12)

          // 8. Cancelled busy-tab dialog does not record.
          const s4 = setup(undefined, undefined, {
            onTabsClosed,
            busyReason: {
              kind: 'agent-work',
              activeBackgroundTasks: ['bg-cancel'],
              activeChildAgents: [],
            },
          })
          s4.metadata.patch('agent-a', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'BusyCancel' })
          s4.harness.onCommit = vi.fn(async () => committedOutcome())
          publisher.publish(TabType.AGENT, 'agent-a', { workerId: 'w-1' })
          const busyCancelPromise = s4.ops.handleTabClose(s4.view.getAgentTab('agent-a')!)
          await flush()
          s4.ops.busyTabConfirmDialog.value()!.resolve(false)
          expect(await busyCancelPromise).toBe(false)

          // 9. Stale topology commit (TAB_SUBTREE_CHANGED) does not record.
          const s5 = setup(undefined, undefined, { onTabsClosed })
          publisher.publish(TabType.AGENT, 'agent-stale', { workerId: 'w-1' })
          s5.metadata.patch('agent-stale', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'Stale' })
          s5.harness.onCommit = vi.fn(async () => ({
            kind: 'rejected' as const,
            reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED }),
          }))
          mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema, { checkouts: [] }))
          const stalePromise = s5.ops.closeTabTree([
            s5.view.getAgentTab('agent-stale')!,
          ])
          await settle()
          const staleDialog = s5.ops.closeTree()!
          expect(staleDialog.kind).toBe('close')
          if (staleDialog.kind === 'close') {
            await staleDialog.confirm(new Set())
            await settle()
            const refreshedDialog = s5.ops.closeTree()!
            expect(refreshedDialog.kind).toBe('close')
            refreshedDialog.cancel()
          }
          expect(await stalePromise).toBe(false)

          // 10. Tree close where all checkouts are removed does not record.
          const s6 = setup(undefined, undefined, { onTabsClosed })
          publisher.publish(TabType.AGENT, 'agent-all-rm', { workerId: 'w-1' })
          s6.metadata.patch('agent-all-rm', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'AllRemoved' })
          s6.harness.onCommit = vi.fn(async () => committedOutcome())
          mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema, {
            checkouts: [
              {
                checkoutPath: '/wt-all-rm',
                disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
                removalSelectionId: 'all-rm-sel',
                tabs: [
                  { tabType: TabType.AGENT, tabId: 'agent-all-rm' },
                ],
              },
            ],
          }))
          mockInspectWorktreeRemoval.mockResolvedValue({ blockedReason: '' })
          mockRemoveReviewedWorktree.mockResolvedValue({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })
          const allRmPromise = s6.ops.closeTabTree([
            s6.view.getAgentTab('agent-all-rm')!,
          ])
          await settle()
          const allRmDialog = s6.ops.closeTree()!
          expect(allRmDialog.kind).toBe('close')
          if (allRmDialog.kind === 'close') {
            const removeRow = allRmDialog.review.checkouts[0]!
            await allRmDialog.confirm(new Set([
              closeCheckoutKey(removeRow),
            ]))
          }
          expect(await allRmPromise).toBe(true)

          expect(onTabsClosed).not.toHaveBeenCalled()
        }
        finally {
          mockInspectTabsClose.mockReset()
          mockInspectWorktreeRemoval.mockReset()
          mockRemoveReviewedWorktree.mockReset()
          mockGetWorker.mockReset()
          dispose()
        }
      })
    })

    it('records kept tabs on closeTabTree (filtering removed checkouts and grouping by workspace) and on closeWorktreeTabsKeeping', async () => {
      await createRoot(async (dispose) => {
        try {
          const onTabsClosed = vi.fn()
          const harness = installTestLayoutBridge({ rootTileId: 'tile-1' })
          seedWorkspace(harness, 'ws-2', 'tile-2')
          publisher = createCanonicalTabPublisher(harness)
          const stores2 = createTestTabStores('ws-test')
          const ops2 = useTabOperations({
            diffView: () => 'unified',
            openBrowserDraft: vi.fn(),
            openComputerDraft: vi.fn(),
            onTabsClosed,
            view: stores2.view,
            metadata: stores2.metadata,
            selection: stores2.selection,
            visibleKeyForTile: tileId => stores2.selection.activeKeyForTile(tileId),
            chatStore: createChatStore(),
            layoutStore: stores2.layoutStore,
            agentOps: {
              handleAgentClose: vi.fn(),
              retireAgentTabLocally: vi.fn(),
            } as never,
            termOps: {
              handleTerminalClose: vi.fn(),
            } as never,
            activeTab: () => undefined,
            getCurrentTabContext: () => ({
              workerId: 'w-1',
              workingDir: '/tmp',
              homeDir: '/home',
              gitToplevel: '',
            }),
            focusEditor: vi.fn(),
            getScrollState: DEFAULT_SCROLL_STATE,
            getActiveWorkspaceId: () => 'ws-test',
            busyProbe: {
              probe: async () => null,
              checkMany: async () => ({ busyTabs: [], errors: [] }),
            },
            workerOnlineState: () => true,
            creation: createTestTabCreation(stores2),
          })
          harness.onCommit = vi.fn(async () => committedOutcome())

          // Cross-workspace tree close: ws-test has removed tab `a-rm` + kept tab `a-keep`, ws-2 has kept tab `t-ws2`.
          publisher.publish(TabType.AGENT, 'a-rm', { workerId: 'w-1', workspaceId: 'ws-test', tileId: 'tile-1' })
          stores2.metadata.patch('a-rm', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'Removed WT' })
          publisher.publish(TabType.TERMINAL, 'a-keep', { workerId: 'w-1', workspaceId: 'ws-test', tileId: 'tile-1' })
          stores2.metadata.patch('a-keep', { title: 'Kept Shell', shell: '/bin/bash' })
          publisher.publish(TabType.TERMINAL, 't-ws2', { workerId: 'w-1', workspaceId: 'ws-2', tileId: 'tile-2' })
          stores2.metadata.patch('t-ws2', { title: 'WS2 Shell', shell: '/bin/zsh' })

          const checkoutReply = create(InspectTabsCloseResponseSchema, {
            checkouts: [
              {
                checkoutPath: '/wt-remove',
                disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
                removalSelectionId: 'rm-sel',
                tabs: [
                  { tabType: TabType.AGENT, tabId: 'a-rm' },
                ],
              },
              {
                checkoutPath: '/wt-keep',
                disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
                removalSelectionId: 'keep-sel',
                tabs: [
                  { tabType: TabType.TERMINAL, tabId: 'a-keep' },
                ],
              },
            ],
          })
          mockInspectTabsClose.mockResolvedValue(checkoutReply)
          mockInspectWorktreeRemoval.mockResolvedValue({ blockedReason: '' })
          mockRemoveReviewedWorktree.mockResolvedValue({ outcome: ReviewedWorktreeRemovalOutcome.CONFIRMED })

          const treeFlow = ops2.closeTabTree([
            stores2.view.getAgentTab('a-rm')!,
            stores2.view.getTerminalTab('a-keep')!,
            stores2.view.getTerminalTab('t-ws2')!,
          ])
          await settle()
          const dlg = ops2.closeTree()!
          expect(dlg.kind).toBe('close')
          if (dlg.kind === 'close') {
            const removeRow = dlg.review.checkouts.find(row => row.review.checkoutPath === '/wt-remove')!
            await dlg.confirm(new Set([
              closeCheckoutKey(removeRow),
            ]))
          }
          expect(await treeFlow).toBe(true)

          expect(onTabsClosed).toHaveBeenCalledTimes(2)
          expect(onTabsClosed).toHaveBeenCalledWith(
            'ws-test',
            [
              expect.objectContaining({ kind: 'terminal', originalTabId: 'a-keep', shell: '/bin/bash' }),
            ],
            { showUndoToast: false },
          )
          expect(onTabsClosed).toHaveBeenCalledWith(
            'ws-2',
            [
              expect.objectContaining({ kind: 'terminal', originalTabId: 't-ws2', shell: '/bin/zsh' }),
            ],
            { showUndoToast: false },
          )

          // closeWorktreeTabsKeeping records kept ordinary tabs with showUndoToast: false.
          onTabsClosed.mockClear()
          publisher.publish(TabType.AGENT, 'wt-keep-agent', { workerId: 'w-1', workspaceId: 'ws-test', tileId: 'tile-1' })
          stores2.metadata.patch('wt-keep-agent', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'WT Keep' })
          const wtReview = ops2.captureWorktreeTabReview([
            stores2.view.getAgentTab('wt-keep-agent')!,
          ])!
          mockInspectWorktreeRemoval.mockResolvedValueOnce({
            liveTabs: [
              { tabId: 'wt-keep-agent', tabType: TabType.AGENT },
            ],
            blockedReason: '',
          })
          expect(await ops2.closeWorktreeTabsKeeping('w-1', '/wt-keep', wtReview)).toBe(true)
          expect(onTabsClosed).toHaveBeenCalledExactlyOnceWith(
            'ws-test',
            [
              expect.objectContaining({ kind: 'agent', originalTabId: 'wt-keep-agent' }),
            ],
            { showUndoToast: false },
          )

          // closeReviewedWorktree records kept ordinary descendant tabs outside checkout.review.tabs.
          onTabsClosed.mockClear()
          publisher.publish(TabType.AGENT, 'wt-rm-root', { workerId: 'w-1', workspaceId: 'ws-test', tileId: 'tile-1' })
          stores2.metadata.patch('wt-rm-root', { agentProvider: AgentProvider.CLAUDE_CODE, title: 'WT Root' })
          publisher.publish(TabType.TERMINAL, 'wt-kept-child', {
            workerId: 'w-1',
            workspaceId: 'ws-test',
            tileId: 'tile-1',
            parentTabId: 'wt-rm-root',
          })
          stores2.metadata.patch('wt-kept-child', { title: 'Kept Child', shell: '/bin/sh' })
          const rmReview = ops2.captureWorktreeTabReview([
            stores2.view.getAgentTab('wt-rm-root')!,
          ])!
          mockInspectWorktreeRemoval.mockResolvedValue({
            liveTabs: [
              { tabId: 'wt-rm-root', tabType: TabType.AGENT },
            ],
            blockedReason: '',
          })
          mockInspectTabsClose.mockResolvedValueOnce(create(InspectTabsCloseResponseSchema, {
            checkouts: [
              {
                checkoutPath: '/wt-remove-only',
                disposition: TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED,
                removalSelectionId: 'rm-only-sel',
                tabs: [
                  { tabType: TabType.AGENT, tabId: 'wt-rm-root' },
                ],
              },
            ],
          }))
          expect(await ops2.closeReviewedWorktree({
            workerId: 'w-1',
            path: '/wt-remove-only',
            selectionId: 'rm-only-sel',
            reviewed: rmReview,
          })).toBe(true)
          expect(onTabsClosed).toHaveBeenCalledExactlyOnceWith(
            'ws-test',
            [
              expect.objectContaining({ kind: 'terminal', originalTabId: 'wt-kept-child' }),
            ],
            { showUndoToast: false },
          )

          // closeTabTree records standalone native subagent tabs whose root stays open.
          onTabsClosed.mockClear()
          publisher.publish(TabType.AGENT, 'live-root', { workerId: 'w-1', workspaceId: 'ws-test', tileId: 'tile-1' })
          publisher.publish(TabType.AGENT, 'popped-sub', {
            workerId: 'w-1',
            workspaceId: 'ws-test',
            tileId: 'tile-1',
            nativeRootAgentId: 'live-root',
          })
          stores2.metadata.patch('popped-sub', { title: 'Popped Sub', parentAgentId: 'live-root', rootAgentId: 'live-root' })
          mockInspectTabsClose.mockResolvedValueOnce(create(InspectTabsCloseResponseSchema, { checkouts: [] }))
          const subTreeFlow = ops2.closeTabTree([
            stores2.view.getAgentTab('popped-sub')!,
          ], undefined, true)
          await settle()
          const subDlg = ops2.closeTree()!
          expect(subDlg.kind).toBe('close')
          if (subDlg.kind === 'close')
            await subDlg.confirm(new Set())
          expect(await subTreeFlow).toBe(true)
          expect(onTabsClosed).toHaveBeenCalledExactlyOnceWith(
            'ws-test',
            [
              expect.objectContaining({ kind: 'subagent', childAgentId: 'popped-sub', rootAgentId: 'live-root' }),
            ],
            { showUndoToast: false },
          )

          // closeNativeView records all closed native views in topology.native (parent + child).
          onTabsClosed.mockClear()
          publisher.publish(TabType.AGENT, 'sub-parent', {
            workerId: 'w-1',
            workspaceId: 'ws-test',
            tileId: 'tile-1',
            nativeRootAgentId: 'live-root',
          })
          stores2.metadata.patch('sub-parent', { title: 'Sub Parent', parentAgentId: 'live-root', rootAgentId: 'live-root' })
          publisher.publish(TabType.AGENT, 'sub-child', {
            workerId: 'w-1',
            workspaceId: 'ws-test',
            tileId: 'tile-1',
            nativeRootAgentId: 'live-root',
          })
          stores2.metadata.patch('sub-child', { title: 'Sub Child', parentAgentId: 'sub-parent', rootAgentId: 'live-root' })
          mockListAgents.mockResolvedValueOnce({
            agents: [
              { id: 'sub-parent', parentAgentId: 'live-root' },
              { id: 'sub-child', parentAgentId: 'sub-parent' },
            ],
          })
          expect(await ops2.handleTabClose(stores2.view.getAgentTab('sub-parent')!)).toBe(true)
          expect(onTabsClosed).toHaveBeenCalledExactlyOnceWith(
            'ws-test',
            [
              expect.objectContaining({ kind: 'subagent', childAgentId: 'sub-parent' }),
              expect.objectContaining({ kind: 'subagent', childAgentId: 'sub-child' }),
            ],
            { showUndoToast: true },
          )
        }
        finally {
          mockInspectTabsClose.mockReset()
          mockInspectWorktreeRemoval.mockReset()
          mockRemoveReviewedWorktree.mockReset()
          dispose()
        }
      })
    })

    it('records non-topology fallback close only when closeTabWithAction succeeds', async () => {
      await createRoot(async (dispose) => {
        try {
          const onTabsClosed = vi.fn()
          const s = setup(undefined, undefined, { onTabsClosed })
          // 1. Failing async closeArtifactTab returns false and does not record.
          addTestTab({
            type: TabType.ARTIFACT,
            id: 'art-fail',
            tileId: 'tile-1',
            position: 'f',
            workerId: 'w-1',
          })
          s.metadata.patch('art-fail', {
            title: 'Failing Artifact',
            artifactAddress: create(ArtifactAddressSchema, {
              ref: { artifactId: 'aid-fail', revisionId: 'rev-fail' },
              source: {
                reference: { case: 'tabId', value: 'art-fail' },
              },
            }),
          })
          s.harness.onCommit = vi.fn(async () => {
            throw new Error('hub rejected artifact close')
          })
          expect(await s.ops.handleTabClose(s.view.getArtifactTab('art-fail')!)).toBe(false)
          expect(onTabsClosed).not.toHaveBeenCalled()

          // 2. Synchronous failure in non-topology closeTabWithAction returns false and does not record.
          const bridge = getLayoutBridge()!
          const origConfirmed = bridge.confirmedState
          const origSpeculative = bridge.speculativeState
          ;(bridge as { confirmedState: () => LayoutState | null }).confirmedState = () => null
          ;(bridge as { speculativeState: () => LayoutState | null }).speculativeState = () => null
          try {
            const termTab = {
              type: TabType.TERMINAL as const,
              id: 'term-fallback-fail',
              workspaceId: 'ws-test',
              workerId: 'w-1',
              parentTabId: '',
            }
            s.metadata.patch('term-fallback-fail', { title: 'Failing Term' })
            s.handleTerminalClose.mockImplementationOnce(() => {
              throw new Error('local store failure')
            })
            expect(await s.ops.handleTabClose(termTab)).toBe(false)
            expect(onTabsClosed).not.toHaveBeenCalled()

            // Succeeding non-topology close records normally.
            expect(await s.ops.handleTabClose(termTab)).toBe(true)
            expect(onTabsClosed).toHaveBeenCalledExactlyOnceWith(
              'ws-test',
              [
                expect.objectContaining({ kind: 'terminal', originalTabId: 'term-fallback-fail' }),
              ],
              { showUndoToast: true },
            )
          }
          finally {
            ;(bridge as { confirmedState: () => LayoutState | null }).confirmedState = origConfirmed
            ;(bridge as { speculativeState: () => LayoutState | null }).speculativeState = origSpeculative
          }
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('tab pinning guards and toggle', () => {
    const closeOfTile1 = (onBuild?: (topology: TabCloseTopology) => void): StructuralClose => ({
      workspaceId: 'ws-test',
      build: state => ({
        physicalTabs: Object.values(state.tabs)
          .filter(t => t.tileId === 'tile-1')
          .map(t => ({ tabType: t.tabType, tabId: t.tabId })),
        buildCommand: (topology) => {
          onBuild?.(topology)
          return create(LayoutCommandSchema, {
            kind: {
              case: 'closeTile',
              value: create(CloseTileCommandSchema, { tileId: 'tile-1' }),
            },
          })
        },
      }),
    })
    const withSetup = (run: (s: ReturnType<typeof setup>) => Promise<void>, ...args: Parameters<typeof setup>) =>
      createRoot(async (dispose) => {
        try {
          await run(setup(...args))
        }
        finally {
          mockGetLayoutSnapshot.mockClear()
          mockInspectTabsClose.mockReset()
          mockListAgents.mockReset()
          mockGetWorker.mockReset()
          dispose()
        }
      })
    const openReview = async (s: ReturnType<typeof setup>) => {
      await vi.waitFor(() => expect(s.ops.closeTree()?.kind).toBe('close'))
      const tree = s.ops.closeTree()!
      if (tree.kind !== 'close')
        throw new Error('expected the close review')
      return tree
    }
    /** Serves only the workspaces that a request selects, as the Hub does. */
    const serveRequestedWorkspaces = () => mockGetLayoutSnapshot.mockImplementation((...args: unknown[]) => {
      const { workspaceIds } = args[0] as { workspaceIds: string[] }
      const snapshot = snapshotFromLayoutState(getLayoutBridge()?.speculativeState())!
      if (workspaceIds.length > 0)
        snapshot.tabs = snapshot.tabs.filter(row => workspaceIds.includes(row.workspaceId))
      return Promise.resolve({ snapshot })
    })
    const serveEveryWorkspace = () => mockGetLayoutSnapshot.mockImplementation(() => Promise.resolve({
      snapshot: snapshotFromLayoutState(getLayoutBridge()?.speculativeState()),
    }))
    const rejection = (reason: LayoutCommandRejectionReason) => ({
      kind: 'rejected' as const,
      reason: create(LayoutCommandRejectedSchema, { reason, message: 'rejected' }),
    })

    // The user unpins a tab and closes it at once. The unpin is still queued, and
    // the Hub runs it before the close.
    describe('an unpin that the Hub did not confirm yet', () => {
      const unpin = (s: ReturnType<typeof setup>, id: string) => {
        s.ops.handleTogglePin(s.view.getById(TabType.AGENT, id)!)
        expect(s.harness.confirmedState.tabs[id]?.pinned).toBe(true)
      }

      it('does not block the close of a parent', () => withSetup(async (s) => {
        addTestTab({ type: TabType.AGENT, id: 'p', tileId: 'tile-1', position: 'c', workerId: 'w-1' })
        addTestTab({ type: TabType.AGENT, id: 'c', tileId: 'tile-1', position: 'd', workerId: 'w-1', parentTabId: 'p', pinned: true })
        unpin(s, 'c')
        const closing = s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'p')!)
        const tree = await openReview(s)
        expect(tree.review.tabs.map(tab => [tab.id, tab.pinned])).toEqual([['p', false], ['c', false]])
        tree.cancel()
        expect(await closing).toBe(false)
      }))

      it('does not block the close of a tile', () => withSetup(async (s) => {
        addTestTab({ type: TabType.AGENT, id: 'p', tileId: 'tile-1', position: 'c', workerId: 'w-1', pinned: true })
        unpin(s, 'p')
        const closing = s.ops.closeTabTree([], closeOfTile1())
        const tree = await openReview(s)
        expect(tree.review.tabs.some(tab => tab.pinned)).toBe(false)
        tree.cancel()
        expect(await closing).toBe(false)
      }, undefined, undefined, { emptyWorkspace: true }))

      it('does not block the close of a native view', () => withSetup(async (s) => {
        addTestTab({ type: TabType.AGENT, id: 'root', tileId: 'tile-1', position: 'c', workerId: 'w-1' })
        addTestTab({ type: TabType.AGENT, id: 'view', tileId: 'tile-1', position: 'd', workerId: 'w-1', nativeRootAgentId: 'root', pinned: true })
        unpin(s, 'view')
        expect(await s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'view')!)).toBe(true)
        expect(mockShowWarnToast).not.toHaveBeenCalled()
        expect(s.harness.submittedCommands.map(cmd => cmd.kind.case)).toEqual(['setTabPinned', 'closeTabs'])
      }))

      it('does not block the close of a worktree', () => withSetup(async (s) => {
        addTestTab({ type: TabType.AGENT, id: 'p', tileId: 'tile-1', position: 'c', workerId: 'w-1', pinned: true })
        unpin(s, 'p')
        const review = s.ops.captureWorktreeTabReview([s.view.getById(TabType.AGENT, 'p')!])
        expect(review?.tabs.map(tab => tab.pinned)).toEqual([false])
      }))
    })

    // The Hub rejects a close that this client planned from an old state. The new
    // review must show what blocks the close, also in another workspace.
    describe('a rejected close that has a pinned view in another workspace', () => {
      const pinView = () => addTestTab({ type: TabType.AGENT, id: 'view', workspaceId: 'ws-other', tileId: 'tile-other', position: 'a', workerId: 'w-1', nativeRootAgentId: 'root', pinned: true })

      it.each([
        ['the tabs changed', LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED],
        ['a tab is pinned', LayoutCommandRejectionReason.TAB_PINNED],
      ])('opens the review of a single tab when %s', (_, reason) => withSetup(async (s) => {
        serveRequestedWorkspaces()
        seedWorkspace(s.harness, 'ws-other', 'tile-other')
        addTestTab({ type: TabType.AGENT, id: 'root', tileId: 'tile-1', position: 'c', workerId: 'w-1' })
        const onCommit = vi.fn(async () => {
          pinView()
          return rejection(reason)
        })
        s.harness.onCommit = onCommit

        const closing = s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'root')!)
        const tree = await openReview(s)

        expect(tree.review.tabs.map(tab => [tab.id, tab.pinned])).toEqual([['root', false], ['view', true]])
        expect(onCommit).toHaveBeenCalledOnce()
        expect(mockShowWarnToast).not.toHaveBeenCalled()
        tree.cancel()
        expect(await closing).toBe(false)
        serveEveryWorkspace()
      }))

      it('opens the review of a tile that was empty', () => withSetup(async (s) => {
        serveRequestedWorkspaces()
        seedWorkspace(s.harness, 'ws-other', 'tile-other')
        s.harness.onCommit = async () => {
          addTestTab({ type: TabType.AGENT, id: 'root', tileId: 'tile-1', position: 'c', workerId: 'w-1' })
          pinView()
          return rejection(LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED)
        }

        const closing = s.ops.closeTabTree([], closeOfTile1())
        const tree = await openReview(s)

        expect(tree.review.tabs.map(tab => tab.id)).toEqual(['root', 'view'])
        tree.cancel()
        expect(await closing).toBe(false)
        serveEveryWorkspace()
      }, undefined, undefined, { emptyWorkspace: true }))
    })

    it('opens the review of a pinned tile without the Worker, and asks the Worker after the unpin', () => withSetup(async (s) => {
      mockInspectTabsClose.mockReturnValue(new Promise(() => {}))
      addTestTab({ type: TabType.AGENT, id: 'p', tileId: 'tile-1', position: 'c', workerId: 'w-1', pinned: true })
      const closing = s.ops.closeTabTree([], closeOfTile1())
      const tree = await openReview(s)
      expect(mockInspectTabsClose).not.toHaveBeenCalled()
      expect(tree.review.checkouts).toEqual([])

      // The dialog enables its button after an unpin. The first confirmation must
      // not close the tabs, because nobody reviewed their checkouts yet.
      mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema, {}))
      s.ops.handleTogglePin(s.view.getById(TabType.AGENT, 'p')!)
      s.harness.ackPending()
      expect(await tree.confirm(new Set())).toBe('The tabs or layout changed. Confirm the new review.')
      expect(mockInspectTabsClose).toHaveBeenCalled()
      expect(s.harness.speculativeState.tabs.p).toBeDefined()

      expect(await (await openReview(s)).confirm(new Set())).toBeUndefined()
      expect(await closing).toBe(true)
    }, undefined, undefined, { emptyWorkspace: true }))

    it('lists an unpinned native view on another tile, which the Worker closes and the command does not', () => withSetup(async (s) => {
      mockInspectTabsClose.mockResolvedValue(create(InspectTabsCloseResponseSchema, {}))
      seedWorkspace(s.harness, 'ws-other', 'tile-other')
      addTestTab({ type: TabType.AGENT, id: 'root', tileId: 'tile-1', position: 'c', workerId: 'w-1' })
      addTestTab({ type: TabType.AGENT, id: 'view', workspaceId: 'ws-other', tileId: 'tile-other', position: 'a', workerId: 'w-1', nativeRootAgentId: 'root' })
      const topologies: TabCloseTopology[] = []
      const closing = s.ops.closeTabTree([], closeOfTile1(topology => topologies.push(topology)))
      const tree = await openReview(s)

      expect(tree.review.tabs.map(tab => tab.id)).toEqual(['root', 'view'])
      expect(await tree.confirm(new Set())).toBeUndefined()
      expect(await closing).toBe(true)
      expect(topologies.at(-1)?.native).toEqual([])
      await flush()
      expect(s.retireAgentTabLocally).not.toHaveBeenCalledWith('view')
    }, undefined, undefined, { emptyWorkspace: true }))

    it('recovers a stale parent whose healthy child has a pinned native view', () => withSetup(async (s) => {
      mockGetWorker.mockRejectedValue(new ConnectError('worker missing', Code.NotFound))
      addTestTab({ type: TabType.AGENT, id: 'dead', tileId: 'tile-1', position: 'c', workerId: 'w-dead' })
      addTestTab({ type: TabType.AGENT, id: 'child', tileId: 'tile-1', position: 'd', workerId: 'w-1', parentTabId: 'dead' })
      addTestTab({ type: TabType.AGENT, id: 'view', tileId: 'tile-1', position: 'e', workerId: 'w-1', nativeRootAgentId: 'child', pinned: true })
      const closing = s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'dead')!)
      await vi.waitFor(() => expect(s.ops.closeTree()?.kind).toBe('lost-worker-recovery'))
      s.ops.closeTree()!.cancel()
      expect(await closing).toBe(false)
    }, undefined, (id: string) => id !== 'w-dead'))

    it('says why the Hub refuses the recovery of a stale tab that got pinned during the review', () => withSetup(async (s) => {
      mockGetWorker.mockRejectedValue(new ConnectError('worker missing', Code.NotFound))
      addTestTab({ type: TabType.AGENT, id: 'dead', tileId: 'tile-1', position: 'c', workerId: 'w-dead' })
      const closing = s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'dead')!)
      await vi.waitFor(() => expect(s.ops.closeTree()?.kind).toBe('lost-worker-recovery'))
      const recovery = s.ops.closeTree()!
      if (recovery.kind !== 'lost-worker-recovery')
        throw new Error('expected the recovery of a lost Worker')
      emitSetTabPinned(TabType.AGENT, 'dead', true)
      s.harness.onCommit = async () => rejection(LayoutCommandRejectionReason.TAB_PINNED)

      expect(await recovery.confirm()).toBe('The Hub refused this layout recovery. Unpin pinned tabs before closing them.')
      expect(s.ops.closeTree()?.kind).toBe('lost-worker-recovery')
      recovery.cancel()
      expect(await closing).toBe(false)
      expect(s.view.getById(TabType.AGENT, 'dead')).toBeDefined()
    }, undefined, (id: string) => id !== 'w-dead'))

    it('refuses the close of a native view that gets pinned while the Worker lists its descendants', () => withSetup(async (s) => {
      const at = { type: TabType.AGENT, tileId: 'tile-1', workerId: 'w-1' } as const
      addTestTab({ ...at, id: 'root', position: 'c' })
      addTestTab({ ...at, id: 'view', position: 'd', nativeRootAgentId: 'root' })
      addTestTab({ ...at, id: 'sibling', position: 'e', nativeRootAgentId: 'root' })
      mockListAgents.mockImplementationOnce(async () => {
        emitSetTabPinned(TabType.AGENT, 'view', true)
        return { agents: [{ id: 'view', parentAgentId: 'root', rootAgentId: 'root' }] }
      })
      const onCommit = vi.fn(async () => rejection(LayoutCommandRejectionReason.TAB_PINNED))
      s.harness.onCommit = onCommit

      expect(await s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'view')!)).toBe(false)
      expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin this tab before closing it.')
      expect(onCommit).not.toHaveBeenCalled()
    }))

    it('refuses a tab that the state holds as pinned, whatever the caller passes', () => withSetup(async (s) => {
      addTestTab({ type: TabType.AGENT, id: 'p', tileId: 'tile-1', position: 'c', workerId: 'w-1' })
      const stale = s.view.getById(TabType.AGENT, 'p')!
      emitSetTabPinned(TabType.AGENT, 'p', true)
      expect(await s.ops.handleTabClose(stale)).toBe(false)
      expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin this tab before closing it.')
    }))

    it('blocks handleTabClose on a pinned tab and on unpinned parents with pinned ordinary or native children with zero Worker RPCs', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = setup()
          addTestTab({ type: TabType.AGENT, id: 'pinned-self', tileId: 'tile-1', position: 'a', workerId: 'w-1', pinned: true })
          addTestTab({ type: TabType.AGENT, id: 'parent-ord', tileId: 'tile-1', position: 'b', workerId: 'w-1', pinned: false })
          addTestTab({ type: TabType.FILE, id: 'child-pinned', tileId: 'tile-1', position: 'c', workerId: 'w-1', parentTabId: 'parent-ord', pinned: true })
          addTestTab({ type: TabType.AGENT, id: 'parent-nat', tileId: 'tile-1', position: 'd', workerId: 'w-1', pinned: false })
          addTestTab({ type: TabType.AGENT, id: 'native-pinned', tileId: 'tile-1', position: 'e', workerId: 'w-1', nativeRootAgentId: 'parent-nat', pinned: true })

          expect(await s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'pinned-self')!)).toBe(false)
          expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin this tab before closing it.')

          expect(await s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'parent-ord')!)).toBe(false)
          expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin pinned child tabs before closing this tab.')

          // The next close shows the same text, so the old call must not count.
          mockShowWarnToast.mockClear()
          expect(await s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'parent-nat')!)).toBe(false)
          expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin pinned child tabs before closing this tab.')

          expect(mockInspectLastTabClose).not.toHaveBeenCalled()
          expect(s.handleAgentClose).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('toggles pinned state in active workspaces and ignores archived workspaces', () => {
      createRoot((dispose) => {
        try {
          let archived = false
          const s = setup(undefined, undefined, { isWorkspaceArchived: () => archived })
          addTestTab({ type: TabType.AGENT, id: 'pin-target', tileId: 'tile-1', position: 'a', workerId: 'w-1', pinned: false })

          const drafts = createDraftTabStore()
          s.layoutStore.drafts = drafts
          const toggle = () => s.ops.handleTogglePin(s.view.getById(TabType.AGENT, 'pin-target')!)

          toggle()
          expect(s.harness.speculativeState.tabs['pin-target']?.pinned).toBe(true)
          // The tab moves to the other end of its strip, so the strip must show it.
          expect(drafts.stripReveal('tile-1')?.key).toBe(tabKey({ type: TabType.AGENT, id: 'pin-target' }))
          const revision = drafts.stripReveal('tile-1')?.revision

          archived = true
          toggle()
          expect(s.harness.speculativeState.tabs['pin-target']?.pinned).toBe(true)
          expect(drafts.stripReveal('tile-1')?.revision).toBe(revision)

          archived = false
          toggle()
          expect(s.harness.speculativeState.tabs['pin-target']?.pinned).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })

    it('allows unpinned lost-worker parent with pinned healthy ordinary child into lost-worker recovery, while refusing pinned stale tab or cross-workspace pinned native child', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = setup(undefined, (id: string) => id !== 'w-dead')
          seedWorkspace(s.harness, 'ws-other', 'tile-other')
          mockGetWorker.mockRejectedValue(new ConnectError('worker missing', Code.NotFound))

          // 1. Unpinned stale parent on lost worker with pinned healthy ordinary child enters lost-worker recovery.
          addTestTab({ type: TabType.AGENT, id: 'dead-parent', tileId: 'tile-1', position: 'a', workerId: 'w-dead', pinned: false })
          addTestTab({ type: TabType.FILE, id: 'healthy-pinned-child', tileId: 'tile-1', position: 'b', workerId: 'w-live', parentTabId: 'dead-parent', pinned: true })

          const pendingRecovery = s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'dead-parent')!)
          await vi.waitFor(() => expect(s.ops.closeTree()?.kind).toBe('lost-worker-recovery'))
          expect(mockGetLayoutSnapshot).toHaveBeenCalledWith({ workspaceIds: [] })
          s.ops.closeTree()!.cancel()
          expect(await pendingRecovery).toBe(false)

          // 2. Unpinned stale root agent with a cross-workspace live pinned native subagent view is blocked before dialog.
          addTestTab({ type: TabType.AGENT, id: 'dead-root', tileId: 'tile-1', position: 'c', workerId: 'w-dead', pinned: false })
          addTestTab({ type: TabType.AGENT, id: 'cross-ws-native-pin', workspaceId: 'ws-other', tileId: 'tile-other', position: 'a', workerId: 'w-dead', nativeRootAgentId: 'dead-root', pinned: true })

          expect(await s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'dead-root')!)).toBe(false)
          expect(s.ops.closeTree()).toBeNull()
          expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin pinned child tabs before closing this tab.')

          // 3. Stale tab concurrently pinned on Hub is refused inside reviewLostWorkerTab.
          addTestTab({ type: TabType.AGENT, id: 'stale-concurrent-pin', tileId: 'tile-1', position: 'd', workerId: 'w-dead', pinned: false })
          const staleLocalTab = s.view.getById(TabType.AGENT, 'stale-concurrent-pin')!
          mockGetLayoutSnapshot.mockImplementationOnce(async () => {
            const snap = snapshotFromLayoutState(getLayoutBridge()?.speculativeState())!
            for (const row of snap.tabs) {
              if (row.tab?.tabId === 'stale-concurrent-pin')
                row.pinned = true
            }
            return { snapshot: snap }
          })
          expect(await s.ops.handleTabClose(staleLocalTab)).toBe(false)
          expect(s.ops.closeTree()).toBeNull()
          expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin this tab before closing it.')
        }
        finally {
          mockGetWorker.mockReset()
          dispose()
        }
      })
    })

    it('blocks closeNativeView when Worker lineage returns a pinned nested native descendant', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = setup()
          addTestTab({ type: TabType.AGENT, id: 'root-a', tileId: 'tile-1', position: 'a', workerId: 'w-1', pinned: false })
          addTestTab({ type: TabType.AGENT, id: 'nat-parent', tileId: 'tile-1', position: 'b', workerId: 'w-1', nativeRootAgentId: 'root-a', pinned: false })
          addTestTab({ type: TabType.AGENT, id: 'nat-grandchild', tileId: 'tile-1', position: 'c', workerId: 'w-1', nativeRootAgentId: 'root-a', pinned: true })

          mockListAgents.mockResolvedValueOnce({
            agents: [
              { id: 'nat-parent', parentAgentId: 'root-a', rootAgentId: 'root-a' },
              { id: 'nat-grandchild', parentAgentId: 'nat-parent', rootAgentId: 'root-a' },
            ],
          })

          expect(await s.ops.handleTabClose(s.view.getById(TabType.AGENT, 'nat-parent')!)).toBe(false)
          expect(mockShowWarnToast).toHaveBeenLastCalledWith('Unpin pinned child tabs before closing this tab.')
          expect(s.harness.speculativeState.tabs['nat-parent']).toBeDefined()
        }
        finally {
          mockListAgents.mockReset()
          dispose()
        }
      })
    })

    it('refreshes CloseTabTreeDialog in place on concurrent TAB_PINNED rejection', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = setup()
          seedWorkspace(s.harness, 'ws-other', 'tile-other')
          addTestTab({ type: TabType.AGENT, id: 'tile-root', tileId: 'tile-1', position: 'a', workerId: 'w-1', pinned: false })
          addTestTab({ type: TabType.AGENT, id: 'tile-child', tileId: 'tile-1', position: 'b', workerId: 'w-1', parentTabId: 'tile-root', pinned: false })

          const pendingClose = s.ops.closeTabTree([], closeOfTile1(), true)
          await vi.waitFor(() => expect(s.ops.closeTree()?.kind).toBe('close'))

          // Case 1: Concurrent cross-workspace pinned native view causes TAB_PINNED rejection -> refreshes in place with undefined error.
          s.harness.onCommit = vi.fn(async () => ({
            kind: 'rejected' as const,
            reason: create(LayoutCommandRejectedSchema, {
              reason: LayoutCommandRejectionReason.TAB_PINNED,
              message: 'cannot close 1 pinned tab',
            }),
          }))
          addTestTab({ type: TabType.AGENT, id: 'cross-ws-nat', workspaceId: 'ws-other', tileId: 'tile-other', position: 'a', workerId: 'w-1', nativeRootAgentId: 'tile-root', pinned: true })

          const tree1 = s.ops.closeTree()!
          if (tree1.kind !== 'close')
            throw new Error('expected close tree')
          const firstMsg = await tree1.confirm(new Set())
          expect(firstMsg).toBeUndefined()
          expect(mockGetLayoutSnapshot).toHaveBeenCalledWith({ workspaceIds: [] })
          const refreshedTree = s.ops.closeTree()
          expect(refreshedTree?.kind).toBe('close')
          if (refreshedTree?.kind === 'close')
            expect(refreshedTree.review.tabs.some(t => t.id === 'cross-ws-nat' && t.pinned)).toBe(true)

          // Case 2: The Hub rejects with TAB_PINNED, but the refresh finds no pinned tab any more.
          s.harness.mutateConfirmed((st) => {
            const nextTabs = { ...st.tabs }
            delete nextTabs['cross-ws-nat']
            return { ...st, tabs: nextTabs }
          })
          const tree2 = s.ops.closeTree()!
          if (tree2.kind !== 'close')
            throw new Error('expected close tree')
          const secondMsg = await tree2.confirm(new Set())
          expect(secondMsg).toBe('The tabs or layout changed. Confirm the new review.')

          s.ops.closeTree()!.cancel()
          expect(await pendingClose).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })

    it.each(['empty', 'reviewed'] as const)('aborts %s closeTabTree if superseded while prepareClose is pending', async (mode) => {
      await createRoot(async (dispose) => {
        try {
          const s = setup()
          const gate = deferred<boolean>()
          if (mode === 'reviewed')
            addTestTab({ type: TabType.AGENT, id: 'tile-root', tileId: 'tile-1', position: 'a', workerId: 'w-1', pinned: false })

          const buildStructural = (prepareClose?: () => Promise<boolean>): StructuralClose => ({
            workspaceId: 'ws-test',
            build: state => ({
              physicalTabs: Object.values(state.tabs)
                .filter(t => t.tileId === 'tile-1')
                .map(t => ({ tabType: t.tabType, tabId: t.tabId })),
              prepareClose,
              buildCommand: () => create(LayoutCommandSchema, {
                kind: {
                  case: 'closeTile',
                  value: create(CloseTileCommandSchema, { tileId: 'tile-1' }),
                },
              }),
            }),
          })

          const firstClose = s.ops.closeTabTree([], buildStructural(() => gate.promise), mode === 'reviewed')
          let confirmPromise: Promise<string | undefined> | undefined
          if (mode === 'reviewed') {
            await vi.waitFor(() => expect(s.ops.closeTree()?.kind).toBe('close'))
            const tree = s.ops.closeTree()!
            if (tree.kind !== 'close')
              throw new Error('expected close tree')
            confirmPromise = tree.confirm(new Set())
            await settle()
          }

          // Switch accounts while prepareClose is pending so isCurrent() becomes false.
          s.harness.mutateConfirmed(st => ({ ...st, userId: 'other-account' as typeof st.userId }))
          gate.resolve(true)
          if (confirmPromise)
            expect(await confirmPromise).toBeUndefined()
          expect(await firstClose).toBe(false)
          expect(s.harness.submittedCommands).toEqual([])
        }
        finally {
          dispose()
        }
      })
    })
  })
})
