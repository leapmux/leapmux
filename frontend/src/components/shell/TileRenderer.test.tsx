import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ParentComponent } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { StructuralClose } from './useTabOperations'
import type { FileDropMode } from '~/components/chat/ChatDropZone'
import type { ChatScrollApi } from '~/components/chat/ChatView'
import type { MarkdownLocalLinkContextValue } from '~/components/chat/markdownLocalLinks'
import type { AgentInputQueueSnapshot } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import type { GetGitFileStatusResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { ImperativeRef } from '~/lib/imperativeRef'
import type { ControlRequest } from '~/stores/control.store'
import type { DraftTab, DraftTabStore } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { RepoKey } from '~/stores/repoGit'
import type { StartupCloseAction, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { DragDropProvider } from '@thisbeyond/solid-dnd'
import { batch, createEffect, createRoot, createSignal, For, mergeProps, Show, untrack } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { workspaceBootstrapTimeoutMs } from '~/api/transport'
import { workerAgent } from '~/api/workerRpc'
import { artifactGroupAddress } from '~/components/artifacts/artifactGroupData'
import { onArtifactHistoryChange } from '~/components/artifacts/artifactHistory'
import { createAgentComposerActionStateStore } from '~/components/chat/agentComposerActionState'
import { useMarkdownLocalLinks } from '~/components/chat/markdownLocalLinks'
import { reportSideChatsChanged } from '~/components/sidechat/sideChatCatalog'
import { SideChatHostContext } from '~/components/sidechat/sideChatHost'
import { AgentInputKind, AgentInputProcessRecoverySchema, AgentInputQueuePauseReason, AgentInputQueueSnapshotSchema, AgentInputRecoveryTargetSchema, AgentInputState, AgentProvider, AgentRestartConfirmationSchema, AgentStartupPromptSchema, AgentStatus, ControlResponseState, LandmarkKind, ListSideChatsResponseSchema, MessageSource, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema, ArtifactBrowserProvenanceSchema, ArtifactKind, ArtifactRevisionSchema, ArtifactRevisionViewSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { GitFileStatusCode, GitRepoStatusSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GetGitFileStatusResponseSchema, ListGitBranchChangesResponseSchema, ListReviewDraftCommentsResponseSchema, ListReviewMarksResponseSchema, ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode, TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { buildWatchPlans, createVisibleTileSelection, isTabOnScreen, resolveDisplayedTileItem } from '~/hooks/watchPlan'
import { deleteAccountData, localStorageSet, PREFIX_CONTROL_STATE, setStorageAccount, storageAccountFor, storageAccountId, TEST_HUB } from '~/lib/browserStorage'
import { clearDraft, saveDraft } from '~/lib/editor/draftPersistence'
import { createImperativeRef } from '~/lib/imperativeRef'
import { getLayoutBridge, planTabClose, projectLayoutCommand, setLayoutBridge } from '~/lib/layout'
import { SEE_THROUGH_ATTRIBUTE } from '~/lib/seeThroughWindow'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createTabTaskScope } from '~/stores/chatBackgroundTasks'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { controlDraftKey, createControlStore } from '~/stores/control.store'
import { createDraftTabStore, draftTabLabel } from '~/stores/draftTabs.store'
import { getEditorRef } from '~/stores/editorRef.store'
import { getActiveChatPanel } from '~/stores/focusedChatPanel.store'
import { endFocusRequest, requestPromptFocus } from '~/stores/focusRequest.store'
import { createLayoutStore, getAllTileIds } from '~/stores/layout.store'
import { submitLayout } from '~/stores/layoutOps'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { resetReviewBases, reviewBaseOf, reviewBases, setReviewBase } from '~/stores/reviewBases'
import { createReviewMarksStore } from '~/stores/reviewMarks.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { tabKey } from '~/stores/tab.helpers'
import { commitMoveTab, commitTabParent, emitSetTabPinned } from '~/stores/tabOps'
import { buildCloseTileCommand } from '~/stores/tileOps'
import { workerBrowserInfoStore } from '~/stores/workerBrowserInfo.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { fakeArtifactGroupWorker, fakeGroupId } from '~/test-support/artifactGroupTree'
import { deferred, settle } from '~/test-support/async'
import { reportChatViewportSize } from '~/test-support/chatViewRows'
import { testControlRequest, testFaultedControlRequest } from '~/test-support/controlRequests'
import { commentJump } from '~/test-support/fileReview'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { makeMessage, rawContent, wrapContent } from '~/test-support/messageFactory'
import { useTestStorage } from '~/test-support/persistentStorage'
import { installControllableResizeObserver } from '~/test-support/resizeObserverStub'
import { sideChatHost, sideChatsFixture } from '~/test-support/sideChats'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestFloatingWindowStore, createTestTabStores } from '~/test-support/tabStores'
import { createAgentInputRecoveryOperations } from './agentInputRecoveryOperations'
import { createAgentRestart } from './agentRestart'
import { DraftLauncherLayer } from './DraftLauncherLayer'
import { createMobileOverlayState } from './MobileLayout'
import { mruAgentEditorDeps } from './mruAgentEditorDeps'
import { createPendingSearchJumps } from './searchHitTargets'
import { createSurfaceHandleRegistry, createTileRenderer } from './TileRenderer'
import { TilingLayout } from './TilingLayout'
import { useLauncher } from './useLauncher'
import { useVisibleFocusedAttentionAutoAck } from './useVisibleFocusedAttentionAutoAck'

// The composer loads its DRAFT from the unmirrored storage tier, so these cases
// need a database for the write to land in and be read back from.
useTestStorage()

// A chat row joins the list after a hidden copy measured it, and jsdom computes no layout.
// The controllable ResizeObserver lets a test give the copies a layout box (see
// reportChatViewportSize).
beforeAll(() => {
  installControllableResizeObserver()
})
const setupCleanups: Array<() => void> = []
const toastSpies = vi.hoisted(() => ({
  info: vi.fn(),
  warn: vi.fn(),
}))

vi.mock('~/components/common/Toast', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/common/Toast')>()
  return {
    ...actual,
    showInfoToast: (...args: unknown[]) => toastSpies.info(...args),
    showWarnToast: (...args: unknown[]) => toastSpies.warn(...args),
  }
})

/** Whether the user has see-through terminals on, and whether the window can show them. */
const seeThrough = vi.hoisted(() => ({
  preference: (): boolean => true,
  window: false,
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    expandAgentThoughts: () => true,
    setExpandAgentThoughts: () => {},
    showHiddenMessages: () => false,
    setShowHiddenMessages: () => {},
    // A transcript row reads the diff layout.
    diffView: () => 'unified',
    // The chat list holds both font families in the key of each row height.
    uiFontFamily: () => undefined,
    monoFontFamily: () => 'monospace',
    // The composer reads these six. Its `[+]` menu offers all three as
    // toggles, the editor reads the Enter mode on every keystroke, and a send
    // reads Send and Steer, which is on by default.
    enterKeyMode: () => 'cmd-enter-sends',
    setEnterKeyMode: () => {},
    showComposerStatusBar: () => false,
    setShowComposerStatusBar: () => {},
    steerOnSend: () => true,
    setSteerOnSend: () => {},
    terminalSeeThrough: () => seeThrough.preference(),
  }),
}))

vi.mock('~/lib/seeThroughWindow', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/seeThroughWindow')>(),
  canSeeThroughWindow: () => seeThrough.window,
}))

/** The props of the chat view that mounted last, so a test can call what the renderer handed it. */
const chatViewState = vi.hoisted(() => ({
  props: undefined as undefined | Parameters<typeof import('~/components/chat/ChatView').ChatView>[0],
  suppressScrollApi: false,
  onScrollApiReady: undefined as undefined | ((api: ChatScrollApi, props: Parameters<typeof import('~/components/chat/ChatView').ChatView>[0]) => void),
}))
const localLinkCaptures = vi.hoisted(() => ({
  chat: undefined as MarkdownLocalLinkContextValue | undefined,
  editor: undefined as MarkdownLocalLinkContextValue | undefined,
  file: undefined as MarkdownLocalLinkContextValue | undefined,
  terminal: undefined as MarkdownLocalLinkContextValue | undefined,
  artifact: undefined as MarkdownLocalLinkContextValue | undefined,
  chatMounts: 0,
  editorMounts: 0,
  fileMounts: 0,
  terminalMounts: 0,
  artifactMounts: 0,
}))
const artifactViewState = vi.hoisted(() => ({
  props: undefined as undefined | Parameters<typeof import('~/components/artifacts/ArtifactTabView').ArtifactTabView>[0],
}))
vi.mock('~/components/artifacts/ArtifactTabView', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/artifacts/ArtifactTabView')>()
  return {
    ...actual,
    ArtifactTabView: (props: NonNullable<typeof artifactViewState.props>) => {
      artifactViewState.props = props
      localLinkCaptures.artifactMounts += 1
      localLinkCaptures.artifact = useMarkdownLocalLinks()
      return <div data-testid="artifact-reader" />
    },
  }
})
const editorPanelState = vi.hoisted(() => ({
  props: undefined as undefined | Parameters<typeof import('~/components/chat/AgentEditorPanel').AgentEditorPanel>[0],
}))
const queueOpsSpyState = vi.hoisted(() => ({
  overrides: undefined as undefined | Partial<Record<'sendMessage' | 'retryPendingMessage' | 'retryQueueItem' | 'steerQueueItem' | 'preemptQueueItem' | 'deleteQueueItem', (...args: unknown[]) => unknown>>,
}))
vi.mock('~/components/chat/ChatView', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/chat/ChatView')>()
  return {
    ...actual,
    // The real view, with a record of its props and ambient local-link context.
    ChatView: (props: Parameters<typeof actual.ChatView>[0]) => {
      chatViewState.props = props
      localLinkCaptures.chatMounts += 1
      localLinkCaptures.chat = useMarkdownLocalLinks()
      return (
        <Show
          when={!chatViewState.suppressScrollApi}
          fallback={<div data-testid="suppressed-chat-view" />}
        >
          {actual.ChatView(mergeProps(props, {
            get onScrollApiReady() {
              return (api: Parameters<NonNullable<typeof props.onScrollApiReady>>[0]) =>
                chatViewState.onScrollApiReady
                  ? chatViewState.onScrollApiReady(api, props)
                  : props.onScrollApiReady?.(api)
            },
          }))}
        </Show>
      )
    },
  }
})

vi.mock('~/components/chat/AgentEditorPanel', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/chat/AgentEditorPanel')>()
  return {
    ...actual,
    AgentEditorPanel: (props: Parameters<typeof actual.AgentEditorPanel>[0]) => {
      editorPanelState.props = props
      localLinkCaptures.editorMounts += 1
      localLinkCaptures.editor = useMarkdownLocalLinks()
      return actual.AgentEditorPanel(props)
    },
  }
})

vi.mock('./LauncherFooter', () => ({ LauncherFooter: () => null }))

vi.mock('./TabLauncher', () => ({
  TabLauncher: (props: { draft: DraftTab }) => (
    <div data-testid="tab-launcher" role="tabpanel" id={`launcher-${props.draft.id}`} aria-label={draftTabLabel(props.draft)}>
      <input data-testid={`editing-${props.draft.id}`} value={props.draft.forms.agent.prompt} />
    </div>
  ),
}))

vi.mock('./agentInputQueueOperations', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./agentInputQueueOperations')>()
  return {
    ...actual,
    createAgentInputQueueOperations: (...args: Parameters<typeof actual.createAgentInputQueueOperations>) => {
      const real = actual.createAgentInputQueueOperations(...args)
      if (!queueOpsSpyState.overrides)
        return real
      return {
        ...real,
        ...queueOpsSpyState.overrides,
      }
    },
  }
})

// The pane holds a Worker stream; here it is a stub that states its props, so
// these cases see what the renderer hands it and how often it mounts. `props`
// is the last mounted pane's, so a case can call what the renderer handed it.
const browserPaneMounts = vi.hoisted(() => ({
  count: 0,
  props: undefined as undefined | Parameters<typeof import('~/components/browser/BrowserPane').BrowserPane>[0],
}))
vi.mock('~/components/browser/BrowserPane', () => ({
  BrowserPane: (props: Parameters<typeof import('~/components/browser/BrowserPane').BrowserPane>[0]) => {
    browserPaneMounts.count += 1
    browserPaneMounts.props = props
    return (
      <div
        data-testid="browser-pane-stub"
        data-tab-id={props.tabId}
        data-worker-id={props.workerId}
        data-owner={props.ownerTabId ?? ''}
        data-bound={props.boundAgentId ?? ''}
        data-on-screen={String(props.onScreen)}
        data-archived={String(props.archived)}
      />
    )
  },
}))

const fileViewerState = vi.hoisted(() => ({
  props: undefined as undefined | Parameters<typeof import('~/components/fileviewer/FileViewer').FileViewer>[0],
}))
vi.mock('~/components/fileviewer/FileViewer', () => ({
  FileViewer: (props: NonNullable<typeof fileViewerState.props>) => {
    fileViewerState.props = props
    localLinkCaptures.fileMounts += 1
    localLinkCaptures.file = useMarkdownLocalLinks()
    return (
      <div
        data-testid="file-viewer"
        data-visible={String(props.visible ?? true)}
        data-archived={String(props.workspaceArchived ?? false)}
        data-root={props.rootPath}
        data-home={props.homeDir}
        data-display-mode={props.displayMode ?? ''}
        data-file-view-mode={props.fileViewMode ?? ''}
        data-file-diff-base={props.fileDiffBase ?? ''}
        data-selection-path={props.selectionDestination?.formatSourcePath(props.filePath)}
        data-selection-destination={props.selectionDestination?.title}
      />
    )
  },
}))

// The mobile tab bar mounts the user menu, which belongs to the app router.
vi.mock('./UserMenuItems', async importOriginal => ({
  ...await importOriginal<typeof import('./UserMenuItems')>(),
  UserMenuItems: () => null,
}))

/**
 * The two rename RPCs, as spies. The rest of the module stays REAL: this tree
 * calls `workerRpc` from many places, and a whole-module replacement would
 * turn each of those into undefined.
 */
const renameAgent = vi.hoisted(() => vi.fn(async () => ({})))
const getAgentMessages = vi.hoisted(() => vi.fn<(...args: unknown[]) => Promise<{ messages: import('~/generated/proto/leapmux/v1/agent_pb').AgentChatMessage[], servedLookups: number }>>(async () => ({ messages: [], servedLookups: 0 })))
const getAgentReadPosition = vi.hoisted(() => vi.fn(async () => ({ seq: 0n, readAt: '' })))
const advanceAgentReadPosition = vi.hoisted(() => vi.fn(async () => ({})))
const { getGitFileStatus, listGitBranchChanges, listReviewMarks, listReviewDraftComments } = vi.hoisted(() => ({
  // No answer, as from a Worker that is still busy, until a test gives one.
  getGitFileStatus: vi.fn((_workerId: string, _request: { path: string }) => new Promise<GetGitFileStatusResponse>(() => {})),
  listGitBranchChanges: vi.fn(),
  listReviewMarks: vi.fn(),
  listReviewDraftComments: vi.fn(),
}))
const renameTerminal = vi.hoisted(() => vi.fn(async () => ({})))
const enqueueAgentInput = vi.hoisted(() => vi.fn(async () => ({ snapshot: undefined })))
const advanceAgentInputQueue = vi.hoisted(() => vi.fn(async (): Promise<{ snapshot: AgentInputQueueSnapshot | undefined }> => ({ snapshot: undefined })))
const inspectAgentRestart = vi.hoisted(() => vi.fn())
const listAgentInputRecoveries = vi.hoisted(() => vi.fn())
const recoverAgentInputProcess = vi.hoisted(() => vi.fn())
const publishArtifact = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  return {
    ...actual,
    workerArtifact: {
      ...actual.workerArtifact,
      publishArtifact,
    },
    workerAgent: {
      ...actual.workerAgent,
      inspectAgentRestart,
      renameAgent,
      getAgentMessages,
      getAgentReadPosition,
      advanceAgentReadPosition,
    },
    workerTerminal: {
      ...actual.workerTerminal,
      renameTerminal,
    },
    workerGit: {
      ...actual.workerGit,
      getGitFileStatus,
      listGitBranchChanges,
      listReviewMarks,
      listReviewDraftComments,
    },
    workerAgentInput: {
      ...actual.workerAgentInput,
      enqueueAgentInput,
      advanceAgentInputQueue,
      listAgentInputRecoveries,
      recoverAgentInputProcess,
    },
  }
})

interface TerminalViewMockProps {
  terminals: Array<{ id: string }>
  visible?: boolean
  tileFocused?: boolean
  tabEditing?: () => boolean
  startupCloseAction?: (id: string) => StartupCloseAction | undefined
  onRestart?: ((id: string, shell?: string) => Promise<void>) | undefined
}

const terminalViewState = vi.hoisted(() => ({
  props: undefined as TerminalViewMockProps | undefined,
}))

vi.mock('~/components/terminal/TerminalView', () => ({
  TerminalView: (props: TerminalViewMockProps) => {
    localLinkCaptures.terminalMounts += 1
    localLinkCaptures.terminal = useMarkdownLocalLinks()
    terminalViewState.props = props
    return (
      <div
        data-testid="terminal-view"
        data-visible={String(props.visible ?? true)}
        data-tile-focused={String(props.tileFocused ?? false)}
      >
        {props.terminals.map(t => t.id).join(',')}
      </div>
    )
  },
  getTerminalInstance: () => undefined,
}))

type RendererSetup = ReturnType<typeof createTestTabStores> & {
  harness: ReturnType<typeof installTestLayoutBridge>
  floatingWindowStore: ReturnType<typeof createFloatingWindowStore>
  handleTabClose: ReturnType<typeof vi.fn>
  workspaceId: string
  /**
   * Place a terminal tab through the op path and read the assembled `Tab`
   * back off the join, which is the only shape the renderer ever sees.
   */
  addTerminal: (id: string, tileId: string, title?: string) => Tab
  /** Same, for an AGENT tab -- the pane whose identity the tests below assert on. */
  addAgent: (id: string, tileId: string, title?: string, workerId?: string) => Tab
  /** Same, for a FILE tab. */
  addFile: (id: string, tileId: string) => Tab
  /** Same, for a BROWSER tab, with its payload in metadata. */
  addBrowser: (id: string, tileId: string, workerId?: string) => Tab
}

/**
 * Build a Launcher with only the members that the renderer and its children call
 * in these cases. The cast hides a missing member from the type checker, so every
 * case shares this one fake instead of its own partial copy.
 */
function fakeLauncher(drafts: DraftTabStore) {
  const members = {
    drafts,
    blocked: () => undefined,
    bind: vi.fn(),
    close: vi.fn<Launcher['close']>(draft => drafts.closeDraft(draft.id)),
    restorableDraft: () => undefined,
    restoreSavedDraft: () => false,
    dismissSavedDraft: () => false,
    workspaceLabel: (id: string) => id,
    workspaceBlock: () => undefined,
  } satisfies Partial<Launcher>
  return members as typeof members & Launcher
}

interface RenderRendererOptions {
  account?: () => { userId: string, signal: AbortSignal }
  launcher?: Launcher
  attachUtilityPane?: (key: string, slot: HTMLElement) => void
  onOpenArtifact?: NonNullable<Parameters<typeof createTileRenderer>[0]['onOpenArtifact']>
  onOpenArtifactGroup?: NonNullable<Parameters<typeof createTileRenderer>[0]['onOpenArtifactGroup']>
  onRevealArtifactOrigin?: NonNullable<Parameters<typeof createTileRenderer>[0]['onRevealArtifactOrigin']>
  onOpenBrowserTab?: NonNullable<Parameters<typeof createTileRenderer>[0]['onOpenBrowserTab']>
  handleTabSelect?: (tab: Tab) => void
  onOpenChatImage?: NonNullable<Parameters<typeof createTileRenderer>[0]['onOpenChatImage']>
  /** `handleOpenAgent`: the tab bar passes the provider, a Browser tab's To: menu a target and options. */
  onNewAgent?: (provider?: AgentProvider, ...rest: unknown[]) => unknown
  onNewTerminal?: () => void
  onNewTerminalWithShell?: (shell: string) => void
  onNewAgentAdvanced?: () => void
  onNewTerminalAdvanced?: () => void
  onNewBrowser?: () => void
  handleControlAnswer?: (...args: unknown[]) => unknown
  handleControlAnswerGroup?: (...args: unknown[]) => unknown
  handleRetryTurn?: (...args: unknown[]) => unknown
  handleInterrupt?: (...args: unknown[]) => unknown
  chatStore?: ReturnType<typeof createChatStore>
  agentInputQueueStore?: ReturnType<typeof createAgentInputQueueStore>
  agentComposerActionStates?: ReturnType<typeof createAgentComposerActionStateStore>
  isActiveWorkspaceArchived?: () => boolean
  isWorkspaceArchived?: (workspaceId: string) => boolean
  isWorkspaceMutatable?: (workspaceId: string) => boolean
  warmWorkspaceIds?: () => readonly string[]
  /** Optional activeWorkspace accessor so tests can mount before the workspace resolves. */
  activeWorkspace?: () => { id: string } | null
  /** The control store the renderer reads, so a test can seed its requests. */
  controlStore?: ReturnType<typeof createControlStore>
  repoGitStore?: ReturnType<typeof createRepoGitStore>
  /** The renderer object itself, for tests that read its shell helpers. */
  onRenderer?: (renderer: ReturnType<typeof createTileRenderer>) => void
  /** The shell's "scroll the transcript to the tail" ref, so a test can spy on it. */
  forceScrollToBottomRef?: ImperativeRef<() => void>
  getScrollStateRef?: ImperativeRef<ChatScrollApi['getScrollState']>
  /**
   * Also render the focused agent's composer. `renderTile` does not own it --
   * the shell renders `FocusedAgentEditorPanel` beside the tiles -- so a test
   * that drives a send has to ask for it.
   */
  withComposer?: boolean
  /** Simulate a responsive layout replacing only its editor subtree. */
  composerShown?: () => boolean
  /** The agent operation that records an approval of a denied auto-review. */
  handleApproveAutoReviewDenial?: (agentId: string, messageId: string, reviewId: string) => Promise<void>
  /** The agent operation that responds to a pre-flight startup prompt. */
  handleRespondAgentStartupPrompt?: (agentId: string, promptId: string, proceed: boolean) => Promise<void>
  /** Optional worker online store so tests can toggle offline state. */
  workerOnline?: ReturnType<typeof createWorkerOnlineStore>
  /** Optional online Worker IDs for multi-Worker Browser menu checks. */
  onlineWorkerIds?: () => readonly string[]
  /** Extra tiles to mount beside focusedTileId for split-pane tests. */
  extraTileIds?: string[]
  liveLayout?: boolean
  /** Extra tiles with explicit workspace IDs for multi-workspace warm-mounting tests. */
  extraTiles?: Array<{ tileId: string, workspaceId: string }> | (() => Array<{ tileId: string, workspaceId: string }>)
  isMobileLayout?: () => boolean
  isActiveWorkspaceMutatable?: () => boolean
  mobileOverlay?: ReturnType<typeof createMobileOverlayState>
  renderMobileTabBar?: boolean
  onActivateLocalLink?: NonNullable<Parameters<typeof createTileRenderer>[0]['onActivateLocalLink']>
  closeTabTree?: Parameters<typeof createTileRenderer>[0]['tab']['closeTabTree']
  /** The Desktop app's handler; absent, as in the web client, by default. */
  openInSystemBrowser?: NonNullable<Parameters<typeof createTileRenderer>[0]['openInSystemBrowser']>
  onDirectInput?: NonNullable<Parameters<typeof createTileRenderer>[0]['onDirectInput']>
  storageAccount?: () => StorageAccount | null
  reviewJump?: Parameters<typeof createTileRenderer>[0]['reviewJump']
  navigationHistory?: Parameters<typeof createTileRenderer>[0]['navigationHistory']
  fileSearchWindow?: Parameters<typeof createTileRenderer>[0]['fileSearchWindow']
  artifactSearchQuery?: Parameters<typeof createTileRenderer>[0]['artifactSearchQuery']
  onOpenMobileSearch?: Parameters<typeof createTileRenderer>[0]['onOpenMobileSearch']
  /** What the shell puts around the tiles. */
  shell?: ParentComponent
}

function renderRenderer(s: RendererSetup, focusedTileId: string, options: RenderRendererOptions = {}) {
  const forceScrollToBottomRef = options.forceScrollToBottomRef ?? createImperativeRef<() => void>()
  const Shell: ParentComponent = options.shell ?? (props => <>{props.children}</>)
  return render(() => {
    const repoGitStore = options.repoGitStore ?? createRepoGitStore()
    const queues = options.agentInputQueueStore ?? createAgentInputQueueStore()
    const signal = new AbortController().signal
    const workerName = (id: string) => id
    const restart = createAgentRestart({
      view: s.view,
      account: options.account ?? (() => ({ userId: 'user', signal })),
      layoutState: s.harness.bridge.speculativeState,
      renderedTabs: () => Object.values(s.harness.bridge.speculativeState()?.tabs ?? {}),
      writable: () => !options.isActiveWorkspaceArchived?.(),
      online: () => true,
      owned: () => true,
      blocked: () => false,
      workerName,
      workspaceName: id => id,
      reveal: vi.fn(),
      focused: () => undefined,
      startupBannerVisible: () => false,
      queues,
      recovery: createAgentInputRecoveryOperations({ view: s.view, store: queues, workerName }),
    })
    const { visibleAgentIds } = createVisibleTileSelection({
      view: s.view,
      selection: s.selection,
      drafts: s.layoutStore.drafts,
      layoutStore: s.layoutStore,
      isMobileLayout: options.isMobileLayout ?? (() => false),
      floatingTileIds: () => s.floatingWindowStore.state.windows.flatMap(win => getAllTileIds(win.layoutRoot)),
    })
    const r = createTileRenderer({
      visibleAgentIds,
      storageAccount: options.storageAccount ?? (() => storageAccountId()),
      agentComposerActionStates: options.agentComposerActionStates ?? createAgentComposerActionStateStore(),
      // Same factory production uses, so the test exercises the real
      // select-and-focus behaviour rather than a bare `setActive`.
      mruEditorDeps: mruAgentEditorDeps({
        view: s.view,
        selection: s.selection,
        layoutStore: s.layoutStore,
        floatingWindowStore: undefined,
        getWorkspaceId: () => s.workspaceId,
      }),
      stores: {
        view: s.view,
        metadata: s.metadata,
        selection: s.selection,
        chatStore: options.chatStore ?? createChatStore(),
        agentInputQueueStore: queues,
        controlStore: options.controlStore ?? createControlStore(),
        agentActivityStore: createAgentActivityStore(),
        layoutStore: s.layoutStore,
        agentSessionStore: createAgentSessionStore(),
        repoGitStore,
        reviewMarks: createReviewMarksStore(repoGitStore),
        workerOnline: options.workerOnline ?? createWorkerOnlineStore(),
      },
      // The shell builds this once and shares it with the close guard, so the
      // chip and the prompt cannot scope "this tab's rows" differently.
      taskScope: createTabTaskScope({
        getAgentTab: (id: string) => s.view.getAgentTab(id),
        tasksForRoot: () => [],
      }),
      queueClientId: () => 'test-client',
      ...(options.onOpenArtifactGroup
        ? { onOpenArtifactGroup: options.onOpenArtifactGroup }
        : {}),
      ...(options.onOpenArtifact
        ? { onOpenArtifact: options.onOpenArtifact }
        : {}),
      ...(options.onRevealArtifactOrigin
        ? { onRevealArtifactOrigin: options.onRevealArtifactOrigin }
        : {}),
      ...(options.onOpenBrowserTab
        ? { onOpenBrowserTab: options.onOpenBrowserTab }
        : {}),
      ...(options.onOpenChatImage
        ? { onOpenChatImage: options.onOpenChatImage }
        : {}),
      ...(options.onActivateLocalLink
        ? { onActivateLocalLink: options.onActivateLocalLink }
        : {}),
      ...(options.onDirectInput
        ? { onDirectInput: options.onDirectInput }
        : {}),
      ...(options.openInSystemBrowser
        ? { openInSystemBrowser: options.openInSystemBrowser }
        : {}),
      ...(options.navigationHistory
        ? { navigationHistory: options.navigationHistory }
        : {}),
      ops: {
        agentOps: {
          providerStore: {
            providers: () => [AgentProvider.CLAUDE_CODE],
          },
          handleOpenAgent: options.onNewAgent ?? (() => {}),
          handleRetryMessage: () => {},
          handleDeleteMessage: () => {},
          handleControlResponse: () => {},
          handleControlAnswer: options.handleControlAnswer ?? (() => {}),
          handleControlAnswerGroup: options.handleControlAnswerGroup ?? (() => {}),
          handleAgentSettingChange: () => {},
          handleInterrupt: options.handleInterrupt ?? (() => {}),
          handleRetryTurn: options.handleRetryTurn ?? (() => {}),
          handleApproveAutoReviewDenial: options.handleApproveAutoReviewDenial ?? (async () => {}),
          handleRespondAgentStartupPrompt: options.handleRespondAgentStartupPrompt ?? (async () => {}),
        } as any,
        termOps: {
          availableShells: () => ['/bin/test-shell'],
          defaultShell: () => '/bin/test-shell',
          handleOpenTerminal: options.onNewTerminal ?? (() => {}),
          handleOpenTerminalWithShell: options.onNewTerminalWithShell ?? (() => {}),
          handleTerminalInput: () => {},
          handleTerminalResize: () => {},
          restartTerminal: async () => {},
        } as any,
      },
      workspace: {
        ...(options.attachUtilityPane && { attachUtilityPane: options.attachUtilityPane }),
        activeWorkspace: options.activeWorkspace ?? (() => ({ id: s.workspaceId })),
        ...(options.warmWorkspaceIds
          ? { warmWorkspaceIds: options.warmWorkspaceIds }
          : {}),
        isWorkspaceArchived: options.isWorkspaceArchived ?? (() => options.isActiveWorkspaceArchived?.() ?? false),
        isWorkspaceMutatable: options.isWorkspaceMutatable ?? (() => options.isActiveWorkspaceMutatable?.() ?? true),
      },
      tab: {
        restart,
        tabItemOps: { restartAction: restart.actionFor },
        handleTabSelect: options.handleTabSelect ?? (() => {}),
        handleTabClose: s.handleTabClose as (tab: Tab) => Promise<boolean>,
        closeTabTree: options.closeTabTree ?? (async () => true),
        setIsTabEditing: () => () => {},
        isTabEditing: () => false,
        closingTabKeys: () => new Set(),
      },
      newTab: {
        ...(options.launcher
          ? { launcher: options.launcher }
          : {}),
        newAgentLoadingProvider: () => null,
        newShellLoading: () => false,
        openAgentDraft: options.onNewAgentAdvanced ?? (() => {}),
        openTerminalDraft: options.onNewTerminalAdvanced ?? (() => {}),
        openBrowser: options.onNewBrowser ?? (() => {}),
        openComputer: () => {},
        ...(options.onlineWorkerIds
          ? { onlineWorkerIds: options.onlineWorkerIds }
          : {}),
      },
      chrome: {
        isMobileLayout: options.isMobileLayout ?? (() => false),
        mobileOverlay: options.mobileOverlay ?? createMobileOverlayState(),
      },
      ...(options.reviewJump
        ? { reviewJump: options.reviewJump }
        : {}),
      ...(options.fileSearchWindow
        ? { fileSearchWindow: options.fileSearchWindow }
        : {}),
      ...(options.artifactSearchQuery
        ? { artifactSearchQuery: options.artifactSearchQuery }
        : {}),
      ...(options.onOpenMobileSearch
        ? { onOpenMobileSearch: options.onOpenMobileSearch }
        : {}),
      refs: {
        focusEditorRef: createImperativeRef(),
        getScrollStateRef: options.getScrollStateRef ?? createImperativeRef(),
        forceScrollToBottomRef,
      },
      floatingWindow: {
        store: s.floatingWindowStore,
      },
      settingsLoading: {
        loading: () => false,
      } as any,
    })
    options.onRenderer?.(r)
    return (
      <>
        {options.liveLayout
          ? <TilingLayout root={s.layoutStore.rootForWorkspace(s.workspaceId) ?? s.layoutStore.state.root} renderTile={id => r.renderTile(id, s.workspaceId)} />
          : options.renderMobileTabBar
            ? r.tabBarElement()
            : r.renderTile(focusedTileId, s.workspaceId)}
        <For each={options.extraTileIds ?? []}>
          {tileId => r.renderTile(tileId, s.workspaceId)}
        </For>
        <For each={typeof options.extraTiles === 'function'
          ? options.extraTiles()
          : (options.extraTiles ?? [])}
        >
          {entry => r.renderTile(entry.tileId, entry.workspaceId)}
        </For>
        {options.withComposer
          ? (
              <Show when={options.composerShown?.() ?? true}>
                <r.FocusedAgentEditorPanel containerHeight={600} />
              </Show>
            )
          : null}
        <r.RecoveryDialog />
        <r.StartupPromptDialog />
      </>
    )
  }, {
    wrapper: props => (
      <DragDropProvider>
        <div hidden={options.liveLayout && options.activeWorkspace && options.activeWorkspace()?.id !== s.workspaceId}>
          <DraftLauncherLayer><Shell>{props.children}</Shell></DraftLauncherLayer>
        </div>
      </DragDropProvider>
    ),
  })
}

afterEach(() => {
  toastSpies.info.mockReset()
  toastSpies.warn.mockReset()
  publishArtifact.mockReset()
  advanceAgentInputQueue.mockReset()
  advanceAgentInputQueue.mockResolvedValue({ snapshot: undefined })
  listAgentInputRecoveries.mockReset()
  inspectAgentRestart.mockReset().mockImplementation(async (_worker, { agentId }) => {
    const id = agentId === 'a1'
      ? 4
      : 7
    return {
      snapshot: create(AgentRestartConfirmationSchema, {
        agentId,
        agentProvider: AgentProvider.CODEX,
        outputGeneration: BigInt(id),
        processInstanceId: `process-${id}`,
        agentSessionId: `session-${id}`,
        sessionLifetimeId: 'lifetime',
      }),
    }
  })
  setupCleanups.splice(0).forEach(dispose => dispose())
  setLayoutBridge(null)
  seeThrough.preference = () => true
  seeThrough.window = false
  chatViewState.suppressScrollApi = false
  fileViewerState.props = undefined
  artifactViewState.props = undefined
  // The composer test seeds this draft, and a draft outlives the render.
  clearDraft('a1')
})

let nextPosition = 0

function createSetup(
  existingHarness?: ReturnType<typeof installTestLayoutBridge>,
  isWorkspaceMutatable?: (workspaceId: string) => boolean,
): RendererSetup {
  return createRoot((dispose) => {
    setupCleanups.push(dispose)
    const harness = existingHarness ?? installTestLayoutBridge()
    const stores = createTestTabStores(harness.workspaceId, undefined, isWorkspaceMutatable)
    return {
      ...stores,
      harness,
      workspaceId: harness.workspaceId,
      floatingWindowStore: createTestFloatingWindowStore(),
      handleTabClose: vi.fn(async (_tab: Tab) => true),
      addTerminal(id, tileId, title = 'Terminal') {
        nextPosition += 1
        addTestTab({
          type: TabType.TERMINAL,
          id,
          tileId,
          position: `p${nextPosition}`,
          workerId: 'worker-1',
        })
        stores.metadata.patch(id, {
          title,
          workingDir: '/repo',
          terminalStatus: TerminalStatus.READY,
        })
        stores.selection.setActiveById(TabType.TERMINAL, id)
        return stores.view.getById(TabType.TERMINAL, id)!
      },
      addAgent(id, tileId, title = 'Agent', workerId = 'worker-1') {
        nextPosition += 1
        addTestTab({
          type: TabType.AGENT,
          id,
          tileId,
          position: `p${nextPosition}`,
          workerId,
        })
        stores.metadata.patch(id, { title, workingDir: '/repo', agentStatus: AgentStatus.ACTIVE })
        stores.selection.setActiveById(TabType.AGENT, id)
        return stores.view.getById(TabType.AGENT, id)!
      },
      addFile(id, tileId) {
        nextPosition += 1
        addTestTab({
          type: TabType.FILE,
          id,
          tileId,
          position: `p${nextPosition}`,
          workerId: 'worker-1',
        })
        stores.metadata.patch(id, { title: id, filePath: `/repo/${id}.ts`, workingDir: '/repo' })
        stores.selection.setActiveById(TabType.FILE, id)
        return stores.view.getById(TabType.FILE, id)!
      },
      addBrowser(id, tileId, workerId = 'worker-1') {
        nextPosition += 1
        addTestTab({
          type: TabType.BROWSER,
          id,
          tileId,
          position: `p${nextPosition}`,
          workerId,
        })
        stores.metadata.patch(id, {
          workingDir: '/repo',
          browserUrl: 'http://localhost:5173/',
          browserOwnerTabId: 'agent-owner',
          browserBoundAgentId: '',
        })
        stores.selection.setActiveById(TabType.BROWSER, id)
        return stores.view.getById(TabType.BROWSER, id)!
      },
    }
  })
}

describe('TileRenderer image navigation', () => {
  it('expands the image and focuses the source tile when the reader chooses Open in Tab', async () => {
    // jsdom does not decode the PNG, so supply the loaded state before measuring it.
    const imageComplete = vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(true)
    setupCleanups.push(() => imageComplete.mockRestore())
    const s = createSetup()
    const initial = s.layoutStore.focusedTileId()!
    s.addAgent('other-agent', initial)
    const sourceTile = s.layoutStore.splitTile(initial, 'horizontal')!
    s.addAgent('image-agent', sourceTile, 'Image agent', 'image-worker')
    const other = s.view.getAgentTab('other-agent')!
    if (!other.tileId)
      throw new Error('The other agent has no tile.')
    s.layoutStore.setFocusedTile(other.tileId, s.workspaceId)
    s.selection.setActive(other)
    const chatStore = createChatStore()
    chatStore.setMessages('image-agent', [
      makeMessage({
        id: 'image-result',
        seq: 1n,
        spanId: 'read-image',
        spanType: 'Read',
        content: rawContent({
          type: 'user',
          message: {
            role: 'user',
            content: [
              {
                type: 'tool_result',
                tool_use_id: 'read-image',
                content: [
                  {
                    type: 'image',
                    source: {
                      type: 'base64',
                      media_type: 'image/png',
                      data: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a1O8AAAAASUVORK5CYII=',
                    },
                  },
                ],
              },
            ],
          },
        }),
      }),
    ])
    const focusedAtOpen: Array<string | null> = []
    const onOpenChatImage = vi.fn(() => {
      focusedAtOpen.push(s.layoutStore.focusedTileId())
    })
    const view = renderRenderer(s, sourceTile, { chatStore, onOpenChatImage })
    await reportChatViewportSize(view)
    const image = await screen.findByRole('button', { name: 'Open Image' })
    fireEvent.click(image)
    expect(onOpenChatImage).not.toHaveBeenCalled()
    const dialog = screen.getByRole('dialog', { name: 'Image' })
    expect(within(dialog).getByRole('img')).toHaveAttribute('src', image.querySelector('img')!.src)
    fireEvent.click(within(dialog).getByRole('button', { name: 'Open in Tab' }))
    expect(dialog).not.toBeInTheDocument()
    expect(onOpenChatImage).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'image-agent', workerId: 'image-worker' }))
    expect(focusedAtOpen).toEqual([sourceTile])
  })
})

describe('message contexts in tiles', () => {
  it('creates message subscriptions only for the active workspace', () => {
    createRoot((dispose) => {
      setupCleanups.push(dispose)
      const harness = installTestLayoutBridge()
      seedWorkspace(harness, 'other-workspace', 'other-root')
      const s = createSetup(harness)
      s.addAgent('inactive-agent', 'other-root')
      s.addAgent('active-agent', harness.rootTileId)
      const chatStore = createChatStore()
      const subscribe = vi.spyOn(chatStore, 'subscribeMessages')
      renderRenderer(s, harness.rootTileId, { chatStore })
      expect(subscribe.mock.calls.map(([agentId]) => agentId)).toEqual(['active-agent'])
      s.addAgent('another-inactive-agent', 'other-root')
      expect(subscribe.mock.calls.map(([agentId]) => agentId)).toEqual(['active-agent'])
    })
  })
})

/**
 * A pane's identity is its TAB ID, not the joined `Tab` object.
 *
 * `Tab` is rebuilt whenever any field it joins from `tabMetadata` changes -- the
 * MRU stamp a click writes, a title rename, a git badge refresh, an agent status
 * flip. `<For>` keys by item identity, so keying the panes on the object made every
 * one of those tear down and rebuild the whole pane: the chat transcript's DOM went
 * with it, taking the user's in-progress text selection, each lifted per-message
 * expand/collapse choice, and the reading position.
 */
describe('TileRenderer selection destinations', () => {
  it('stops relativizing a selection path after the destination changes Workers', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('local', tileId, 'Local agent', 'worker-1')
    s.addAgent('remote', tileId, 'Remote agent', 'worker-2')
    s.selection.setActiveById(TabType.AGENT, 'local')
    s.addFile('f1', tileId)

    renderRenderer(s, tileId)
    const viewer = await screen.findByTestId('file-viewer')
    expect(viewer).toHaveAttribute('data-selection-path', 'f1.ts')

    s.selection.setActiveById(TabType.AGENT, 'remote')
    expect(viewer).toHaveAttribute('data-selection-path', '/repo/f1.ts')
  })

  it('prefers the active matching agent in another tile over the most recent agent', async () => {
    const s = createSetup()
    const otherTile = s.layoutStore.splitTile(s.layoutStore.focusedTileId(), 'horizontal')!
    const tileId = s.layoutStore.owner().findHeirTile(otherTile)!
    s.addAgent('matching', otherTile, 'Matching agent', 'worker-1')
    s.metadata.patch('matching', { gitToplevel: '/repo' })
    s.addAgent('recent', tileId, 'Recent agent', 'worker-1')
    s.metadata.patch('recent', { gitToplevel: '/other', workingDir: '/other' })
    s.addFile('f1', tileId)
    s.metadata.patch('f1', { gitToplevel: '/repo' })

    renderRenderer(s, tileId, {
      extraTileIds: [otherTile],
    })
    const viewer = await screen.findByTestId('file-viewer')
    expect(viewer).toHaveAttribute('data-selection-destination', 'Matching agent')

    s.addTerminal('shell', otherTile)
    expect(viewer).toHaveAttribute('data-selection-destination', 'Recent agent')
  })

  it('uses the file checkout when the opener works in another checkout', async () => {
    const s = createSetup()
    const agentTile = s.layoutStore.splitTile(s.layoutStore.focusedTileId(), 'horizontal')!
    const sourceTile = s.layoutStore.owner().findHeirTile(agentTile)!
    s.addAgent('matching', agentTile, 'File checkout', 'worker-1')
    s.metadata.patch('matching', { gitToplevel: '/file-checkout', workingDir: '/file-checkout' })
    s.addAgent('opener', sourceTile, 'Opener checkout', 'worker-1')
    s.metadata.patch('opener', { gitToplevel: '/opener', workingDir: '/opener' })
    s.addFile('f1', sourceTile)
    s.metadata.patch('f1', { filePath: '/file-checkout/f1.ts', workingDir: '/opener', gitToplevel: '/opener' })
    const repoGitStore = createRepoGitStore()
    repoGitStore.upsert(repoKey('worker-1', '/file-checkout'), { workerId: 'worker-1', toplevel: '/file-checkout' })
    repoGitStore.upsert(repoKey('worker-1', '/opener'), { workerId: 'worker-1', toplevel: '/opener' })
    renderRenderer(s, sourceTile, {
      extraTileIds: [agentTile],
      repoGitStore,
    })

    expect(await screen.findByTestId('file-viewer')).toHaveAttribute('data-selection-destination', 'File checkout')
  })

  it('counts an active floating tile on desktop and uses recency on mobile', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const floating = s.floatingWindowStore.addWindow()!
    s.addAgent('floating', floating.tileId, 'Floating agent', 'worker-1')
    s.metadata.patch('floating', { gitToplevel: '/repo' })
    s.addAgent('recent', tileId, 'Recent agent', 'worker-1')
    s.metadata.patch('recent', { gitToplevel: '/other' })
    s.addFile('f1', tileId)
    s.metadata.patch('f1', { gitToplevel: '/repo' })
    const [isMobileLayout, setMobileLayout] = createSignal(false)

    renderRenderer(s, tileId, { isMobileLayout })
    const viewer = await screen.findByTestId('file-viewer')
    expect(viewer).toHaveAttribute('data-selection-destination', 'Floating agent')

    setMobileLayout(true)
    expect(viewer).toHaveAttribute('data-selection-destination', 'Recent agent')
  })

  it('walks the MRU order once per tick, not once per file pane', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addFile('f1', tileId)
    s.addFile('f2', tileId)
    const mruOrder = vi.spyOn(s.view, 'mruOrder')

    renderRenderer(s, tileId)
    await screen.findAllByTestId('file-viewer')

    expect(mruOrder).toHaveBeenCalledOnce()
  })

  it('roots the file pane at the tab\'s own working dir, with no agent present', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addFile('f1', tileId)
    renderRenderer(s, tileId)
    const viewer = await screen.findByTestId('file-viewer')

    expect(viewer.getAttribute('data-root')).toBe('/repo')
  })

  it('quotes from a file viewer into the expected agent\'s control request input instead of another agent', async () => {
    const s = createSetup()
    const agentTile = s.layoutStore.splitTile(s.layoutStore.focusedTileId(), 'horizontal')!
    const fileTile = s.layoutStore.owner().findHeirTile(agentTile)!
    s.addAgent('matching', agentTile, 'Expected agent', 'worker-1')
    s.metadata.patch('matching', { gitToplevel: '/repo', workingDir: '/repo' })
    s.addAgent('other', fileTile, 'Other agent', 'worker-1')
    s.metadata.patch('other', { gitToplevel: '/other', workingDir: '/other' })
    s.addFile('f1', fileTile)
    s.metadata.patch('f1', { gitToplevel: '/repo', workingDir: '/repo' })
    s.layoutStore.setFocusedTile(fileTile, s.workspaceId)

    const controlStore = createControlStore()
    const request = testControlRequest({
      agentId: 'matching',
      requestId: 'q-1',
      claimToken: 'tok-q1',
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Which approach?', options: [{ label: 'A' }, { label: 'B' }] }],
      },
    })
    controlStore.addRequest('matching', request)
    await saveDraft(controlDraftKey('matching', request, 0), 'Existing answer', 15)

    let renderer: ReturnType<typeof createTileRenderer> | undefined
    renderRenderer(s, fileTile, {
      extraTileIds: [agentTile],
      controlStore,
      withComposer: true,
      composerShown: () => Boolean(renderer?.focusedAgentId()),
      onRenderer: (r) => { renderer = r },
    })

    const viewer = await screen.findByTestId('file-viewer')
    expect(viewer).toHaveAttribute('data-selection-destination', 'Expected agent')

    expect(fileViewerState.props?.selectionDestination?.insert('> Quoted line')).toBe(true)
    await waitFor(() => expect(renderer?.focusedAgentId()).toBe('matching'))
    await waitFor(() => expect(getEditorRef('matching')?.get()).toBe('Existing answer\n\n> Quoted line'))
  })

  it('quotes from an artifact into its origin agent\'s control request input instead of another agent', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('origin', tileId, 'Origin agent', 'worker-1')
    s.metadata.patch('origin', { gitToplevel: '/repo', workingDir: '/repo' })
    s.addAgent('other', tileId, 'Other agent', 'worker-1')
    s.metadata.patch('other', { gitToplevel: '/other', workingDir: '/other' })
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'art-1',
      tileId,
      position: 'c',
      workerId: 'worker-1',
    })
    s.metadata.patch('art-1', {
      hydrated: true,
      workingDir: '/repo',
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'a-1', revisionId: 'r-1' },
        source: {
          reference: { case: 'tabId', value: 'art-1' },
        },
      }),
    })
    s.selection.setActiveById(TabType.ARTIFACT, 'art-1')

    const controlStore = createControlStore()
    controlStore.addRequest('origin', testControlRequest({
      agentId: 'origin',
      requestId: 'plan-1',
      claimToken: 'tok-plan-1',
      editorRole: 'feedback',
      prompt: {
        kind: 'plan',
        text: 'Step 1',
      },
    }))

    let renderer: ReturnType<typeof createTileRenderer> | undefined
    renderRenderer(s, tileId, {
      controlStore,
      withComposer: true,
      composerShown: () => Boolean(renderer?.focusedAgentId()),
      onRenderer: (r) => { renderer = r },
    })

    await waitFor(() => expect(artifactViewState.props?.selectionDestination).toBeDefined())
    const destination = artifactViewState.props!.selectionDestination!('origin')
    expect(destination?.title).toBe('Origin agent')
    expect(destination?.insert('> Quoted plan text')).toBe(true)

    await waitFor(() => expect(renderer?.focusedAgentId()).toBe('origin'))
    await waitFor(() => expect(getEditorRef('origin')?.get()).toBe('> Quoted plan text'))
  })

  it('skips an agent whose shown control request hides the composer input', async () => {
    const s = createSetup()
    const agentTile = s.layoutStore.splitTile(s.layoutStore.focusedTileId(), 'horizontal')!
    const fileTile = s.layoutStore.owner().findHeirTile(agentTile)!
    s.addAgent('matching', agentTile, 'Blocked agent', 'worker-1')
    s.metadata.patch('matching', { gitToplevel: '/repo', workingDir: '/repo' })
    s.addAgent('other', fileTile, 'Fallback agent', 'worker-1')
    s.metadata.patch('other', { gitToplevel: '/other', workingDir: '/other' })
    s.addFile('f1', fileTile)
    s.metadata.patch('f1', { gitToplevel: '/repo', workingDir: '/repo' })
    s.layoutStore.setFocusedTile(fileTile, s.workspaceId)

    const controlStore = createControlStore()
    controlStore.addRequest('matching', testControlRequest({
      agentId: 'matching',
      requestId: 'dialog-1',
      claimToken: 'tok-dialog-1',
      editorRole: 'none',
      prompt: { kind: 'dialog', dialog: { title: 'Confirm', variant: 'confirm' } },
    }))

    renderRenderer(s, fileTile, {
      extraTileIds: [agentTile],
      controlStore,
    })

    const viewer = await screen.findByTestId('file-viewer')
    expect(viewer).toHaveAttribute('data-selection-destination', 'Fallback agent')

    // A choices-only question with allowCustomText=false also hides the composer.
    controlStore.removeRequest('matching', 'dialog-1', 'tok-dialog-1')
    controlStore.addRequest('matching', testControlRequest({
      agentId: 'matching',
      requestId: 'q-no-text',
      claimToken: 'tok-no-text',
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Pick one', options: [{ label: 'Yes' }], allowCustomText: false }],
      },
    }))
    expect(viewer).toHaveAttribute('data-selection-destination', 'Fallback agent')

    // A faulted or already-submitted control request hides the composer too.
    controlStore.removeRequest('matching', 'q-no-text', 'tok-no-text')
    controlStore.addRequest('matching', testFaultedControlRequest('malformed', {
      agentId: 'matching',
      requestId: 'fault-1',
      claimToken: 'tok-fault-1',
    }))
    expect(viewer).toHaveAttribute('data-selection-destination', 'Fallback agent')

    controlStore.removeRequest('matching', 'fault-1', 'tok-fault-1')
    controlStore.addRequest('matching', testControlRequest({
      agentId: 'matching',
      requestId: 'pending-1',
      claimToken: 'tok-pending-1',
      editorRole: 'feedback',
      responseState: ControlResponseState.PENDING,
      prompt: { kind: 'plan', text: 'Step 1' },
    }))
    expect(viewer).toHaveAttribute('data-selection-destination', 'Fallback agent')

    // A non-blocking choices-only question blocks only while questions are open.
    controlStore.removeRequest('matching', 'pending-1', 'tok-pending-1')
    controlStore.addRequest('matching', testControlRequest({
      agentId: 'matching',
      requestId: 'nb-no-text',
      claimToken: 'tok-nb-no-text',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Pick one', options: [{ label: 'Yes' }], allowCustomText: false }],
      },
    }))
    expect(viewer).toHaveAttribute('data-selection-destination', 'Blocked agent')

    controlStore.setQuestionsOpen('matching', true)
    expect(viewer).toHaveAttribute('data-selection-destination', 'Fallback agent')

    // Adding a grouped non-blocking question that allows custom text restores eligibility.
    controlStore.addRequest('matching', testControlRequest({
      agentId: 'matching',
      requestId: 'nb-with-text',
      claimToken: 'tok-nb-with-text',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Details?', options: [{ label: 'A' }] }],
      },
    }))
    expect(viewer).toHaveAttribute('data-selection-destination', 'Blocked agent')

    // An unmounted multi-page question whose persisted currentPage sits on a choices-only
    // page is skipped immediately instead of activating the tab and dropping the quote.
    controlStore.removeRequest('matching', 'nb-no-text', 'tok-nb-no-text')
    controlStore.removeRequest('matching', 'nb-with-text', 'tok-nb-with-text')
    localStorageSet(`${PREFIX_CONTROL_STATE}matching:q-mixed-saved:tok-mixed-saved`, {
      selections: {},
      customTexts: {},
      currentPage: 1,
    })
    controlStore.addRequest('matching', testControlRequest({
      agentId: 'matching',
      requestId: 'q-mixed-saved',
      claimToken: 'tok-mixed-saved',
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [
          { question: 'Explain?', options: [{ label: 'A' }] },
          { question: 'Pick only', options: [{ label: 'B' }], allowCustomText: false },
        ],
      },
    }))
    expect(viewer).toHaveAttribute('data-selection-destination', 'Fallback agent')
  })
})

describe('TileRenderer failed start', () => {
  it('closes a failed agent from its error panel unless the workspace is archived', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('failed', tileId)
    s.metadata.patch('failed', { agentStatus: AgentStatus.STARTUP_FAILED, startupError: 'timed out' })
    const [archived, setArchived] = createSignal(false)
    renderRenderer(s, tileId, { isWorkspaceArchived: archived })

    const error = within(await screen.findByTestId('agent-startup-error'))
    fireEvent.click(error.getByRole('button', { name: 'Close Tab' }))
    expect(s.handleTabClose).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'failed' }))

    setArchived(true)
    await waitFor(() => expect(error.queryByRole('button', { name: 'Close Tab' })).toBeNull())
  })

  it('gives the terminal pane a restart and a close action unless the workspace is archived', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addTerminal('failed', tileId)
    const [archived, setArchived] = createSignal(false)
    renderRenderer(s, tileId, { isWorkspaceArchived: archived })
    await screen.findByTestId('terminal-view')
    const closeAction = (id: string) => terminalViewState.props!.startupCloseAction!(id)

    expect(closeAction('unknown')).toBeUndefined()
    expect(closeAction('failed')?.disabled).toBe(false)
    closeAction('failed')!.run()
    expect(s.handleTabClose).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'failed' }))

    expect(terminalViewState.props!.onRestart).toBeTypeOf('function')
    setArchived(true)
    expect(terminalViewState.props!.onRestart).toBeUndefined()
    expect(closeAction('failed')).toBeUndefined()
  })
})

describe('TileRenderer pane identity', () => {
  it('keeps the agent pane mounted across a tab-metadata change', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    renderRenderer(s, tileId)

    const pane = await screen.findByTestId('chat-container')

    // The unprompted worker-sourced writes that land on a tab the user is reading.
    s.metadata.patch('a1', {
      title: 'Renamed',
      attentionEvent: { kind: 'completed', at: 1 },
    })
    await waitFor(() => expect(s.view.getAgentTab('a1')?.title).toBe('Renamed'))

    expect(screen.getByTestId('chat-container'), 'the pane is the SAME DOM node').toBe(pane)
  })

  // The FILE pane is built from the same `tileFileTabIds` memo and the same
  // `<For>` shape, so the agent case above guards both constructions. It has no
  // unit test of its own because every `FileViewer` testid is content-state
  // dependent (`text-view`, `markdown-view`, ...) and needs a worker RPC this
  // harness cannot serve; the file-view half is covered end to end by the
  // text-selection spec in 037-quote-and-mention.
  it('keeps the agent pane mounted when a click re-activates the already-active tab', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const tab = s.addAgent('a1', tileId)
    renderRenderer(s, tileId)

    const pane = await screen.findByTestId('chat-container')

    // Exactly what every click inside a tile does (TileRenderer's `onFocus`), and
    // what the click ending a drag-select used to do to the selection.
    s.selection.setActive(tab)
    s.selection.setActive(s.view.getAgentTab('a1')!)
    await Promise.resolve()

    expect(screen.getByTestId('chat-container'), 'the pane is the SAME DOM node').toBe(pane)
  })

  it('runs a single handleTabSelect transaction on cross-tile strip click without focusing the destination tile beforehand', async () => {
    const s = createSetup()
    const initialTile = s.layoutStore.focusedTileId()!
    const tile2 = s.layoutStore.splitTile(initialTile, 'horizontal')!
    const tile1 = s.layoutStore.owner().findHeirTile(tile2)!
    s.addAgent('a1', tile1, 'Agent One')
    const a2Tab = s.addAgent('a2', tile2, 'Agent Two')
    s.layoutStore.setFocusedTile(tile1)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const focusedAtEntry: string[] = []
    const handleTabSelect = vi.fn((tab: Tab) => {
      focusedAtEntry.push(s.layoutStore.focusedTileId())
      batch(() => {
        s.layoutStore.setFocusedTile(tab.tileId ?? null)
        s.selection.setActive(tab)
      })
    })
    const observedFocusedTiles: string[] = []
    createRoot((dispose) => {
      setupCleanups.push(dispose)
      createEffect(() => {
        observedFocusedTiles.push(s.layoutStore.focusedTileId())
      })
    })

    renderRenderer(s, tile1, {
      extraTileIds: [tile2],
      handleTabSelect,
    })

    const tile2El = document.querySelector<HTMLElement>(`[data-tile-id="${tile2}"]`)!
    const tabButton = within(tile2El).getByRole('tab', { name: 'Agent Two' })

    tabButton.dispatchEvent(new PointerEvent('pointerdown', {
      bubbles: true,
      cancelable: true,
      isPrimary: true,
      button: 0,
      pointerId: 1,
      pointerType: 'mouse',
    }))
    tabButton.dispatchEvent(new PointerEvent('pointerup', {
      bubbles: true,
      cancelable: true,
      isPrimary: true,
      button: 0,
      pointerId: 1,
      pointerType: 'mouse',
    }))
    tabButton.dispatchEvent(new MouseEvent('click', {
      bubbles: true,
      cancelable: true,
      detail: 1,
    }))

    expect(handleTabSelect).toHaveBeenCalledOnce()
    expect(handleTabSelect.mock.calls[0]?.[0].id).toBe(a2Tab.id)
    expect(focusedAtEntry).toEqual([tile1])
    expect(s.layoutStore.focusedTileId()).toBe(tile2)
    expect(observedFocusedTiles).toEqual([tile1, tile2])
  })
})

// The browser drops the scroll position and the focus of a pane whose DOM node
// moves, so a change of the tab order must leave the nodes in place.
describe('TileRenderer pane order', () => {
  /** Finds the pane of a file tab, and records each node that leaves its parent. */
  const watchPane = async (tabId: string) => {
    const pane = await waitFor(() => {
      const el = document.getElementById(`panel-${tabId}`)
      if (!el)
        throw new Error(`No pane for ${tabId}.`)
      return el
    })
    const removed: Node[] = []
    const observer = new MutationObserver(records => removed.push(...records.flatMap(record => [...record.removedNodes])))
    observer.observe(pane.parentElement!, { childList: true })
    onTestFinished(() => observer.disconnect())
    return { pane, removed }
  }

  it('keeps every pane in place when a pin reorders the tabs', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    for (const id of ['a', 'b', 'c'])
      s.addFile(id, tileId)
    renderRenderer(s, tileId)
    // Visit `c` so its pane is mounted in the warm pool before pinning reorders the strip.
    s.selection.setActiveById(TabType.FILE, 'c')
    const { removed } = await watchPane('c')

    emitSetTabPinned(TabType.FILE, 'c', true)

    await waitFor(() => expect(s.view.forTile(tileId).map(tab => tab.id)).toEqual(['c', 'a', 'b']))
    await Promise.resolve()
    expect(removed).toEqual([])
  })

  it('keeps a pane in place when tabs open on both sides of it', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const addFileAt = (id: string, position: string) =>
      addTestTab({ type: TabType.FILE, id, tileId, position, workerId: 'worker-1' })
    addFileAt('m', 'm')
    renderRenderer(s, tileId)
    const { pane, removed } = await watchPane('m')

    batch(() => {
      addFileAt('a', 'b')
      addFileAt('z', 'z')
    })
    // Select `z` so it mounts lazily; `m` must stay in place without DOM detachment.
    s.selection.setActiveById(TabType.FILE, 'z')

    await waitFor(() => expect(document.getElementById('panel-z')).not.toBeNull())
    expect(removed).not.toContain(pane)
  })

  it('resolves selection independently of the number of inactive panes', () => {
    const s = createSetup()
    const tile = s.harness.rootTileId
    for (let i = 0; i < 100; i++)
      s.addFile(`file-${i}`, tile)
    const read = vi.spyOn(s.selection, 'activeKeyForTile')
    renderRenderer(s, tile)
    expect(read.mock.calls.length).toBeLessThan(100)
  })

  it('lazy-mounts inactive tabs until visited and evicts coldest inactive panes past cap 6', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const ids = ['f1', 'f2', 'f3', 'f4', 'f5', 'f6', 'f7']
    for (const id of ids)
      s.addFile(id, tileId)
    s.selection.setActiveById(TabType.FILE, 'f1')
    renderRenderer(s, tileId)

    // Only the active tab mounts initially; unvisited siblings stay unmounted.
    await waitFor(() => expect(document.getElementById('panel-f1')).not.toBeNull())
    expect(document.getElementById('panel-f2')).toBeNull()
    expect(document.getElementById('panel-f7')).toBeNull()

    // Visit f2..f7 (7 tabs total > cap 6): f1 is evicted as the least recently used inactive pane.
    for (const id of ids.slice(1))
      s.selection.setActiveById(TabType.FILE, id)

    await waitFor(() => expect(document.getElementById('panel-f7')).not.toBeNull())
    expect(document.getElementById('panel-f1')).toBeNull()
    for (const id of ['f2', 'f3', 'f4', 'f5', 'f6', 'f7'])
      expect(document.getElementById(`panel-${id}`)).not.toBeNull()
  })

  it('clears tile pane pool entries when a tile empties and when a warm workspace unmounts', async () => {
    const s = createSetup()
    const ws1 = s.workspaceId
    const ws2 = 'ws-evict-pool'
    const initialTile = s.layoutStore.focusedTileId()!
    const tile2 = s.layoutStore.splitTile(initialTile, 'horizontal')!
    const tile1 = s.layoutStore.owner().findHeirTile(tile2)!
    const ws2Tile = 'tile-ws2-evict'
    seedWorkspace(s.harness, ws2, ws2Tile)

    s.addFile('f1', tile1)
    s.addFile('f2', tile1)
    s.selection.setActiveById(TabType.FILE, 'f1')

    addTestTab({ type: TabType.FILE, id: 'w1', workspaceId: ws2, tileId: ws2Tile, position: 'p1', workerId: 'worker-1' })
    s.metadata.patch('w1', { title: 'w1', filePath: '/repo/w1.ts', workingDir: '/repo' })
    addTestTab({ type: TabType.FILE, id: 'w2', workspaceId: ws2, tileId: ws2Tile, position: 'p2', workerId: 'worker-1' })
    s.metadata.patch('w2', { title: 'w2', filePath: '/repo/w2.ts', workingDir: '/repo' })
    s.selection.setActiveById(TabType.FILE, 'w1')

    const [warmIds, setWarmIds] = createSignal<readonly string[]>([ws1, ws2])
    const [extraTiles, setExtraTiles] = createSignal<Array<{ tileId: string, workspaceId: string }>>([
      { tileId: tile2, workspaceId: ws1 },
      { tileId: ws2Tile, workspaceId: ws2 },
    ])

    renderRenderer(s, tile1, {
      activeWorkspace: () => ({ id: ws1 }),
      warmWorkspaceIds: warmIds,
      extraTiles,
    })

    // Warm both f1 and f2 in tile1, and both w1 and w2 in ws2Tile.
    await waitFor(() => expect(document.getElementById('panel-f1')).not.toBeNull())
    s.selection.setActiveById(TabType.FILE, 'f2')
    await waitFor(() => expect(document.getElementById('panel-f2')).not.toBeNull())

    await waitFor(() => expect(document.getElementById('panel-w1')).not.toBeNull())
    s.selection.setActiveById(TabType.FILE, 'w2')
    await waitFor(() => expect(document.getElementById('panel-w2')).not.toBeNull())
    s.selection.setActiveById(TabType.FILE, 'w1')

    // Move f1 out first (removing f1 from tile1's pool), then move f2 out so tile1 empties completely.
    void commitMoveTab({ type: TabType.FILE, id: 'f1' }, tile2)
    await waitFor(() => expect(s.view.forTile(tile1).map(t => t.id)).toEqual(['f2']))
    void commitMoveTab({ type: TabType.FILE, id: 'f2' }, tile2)
    await waitFor(() => expect(s.view.forTile(tile1)).toEqual([]))

    // Move both tabs back to tile1 with f1 active: f2 must NOT still be warm from before tile1 emptied.
    batch(() => {
      void commitMoveTab({ type: TabType.FILE, id: 'f1' }, tile1)
      void commitMoveTab({ type: TabType.FILE, id: 'f2' }, tile1)
      s.selection.setActiveById(TabType.FILE, 'f1')
    })
    await waitFor(() => expect(document.getElementById('panel-f1')).not.toBeNull())
    expect(document.getElementById('panel-f2')).toBeNull()

    // Evict ws2 so renderTileContent(ws2Tile, ws2) unmounts, then re-enter ws2 with w1 active:
    // w2 must NOT be synchronously remounted from stale pool state.
    batch(() => {
      setWarmIds([ws1])
      setExtraTiles([{ tileId: tile2, workspaceId: ws1 }])
    })
    await waitFor(() => expect(document.getElementById('panel-w1')).toBeNull())

    batch(() => {
      setWarmIds([ws1, ws2])
      setExtraTiles([
        { tileId: tile2, workspaceId: ws1 },
        { tileId: ws2Tile, workspaceId: ws2 },
      ])
    })
    await waitFor(() => expect(document.getElementById('panel-w1')).not.toBeNull())
    expect(document.getElementById('panel-w2')).toBeNull()
  })
})

describe('TileRenderer browser panes', () => {
  beforeEach(() => {
    browserPaneMounts.count = 0
    browserPaneMounts.props = undefined
  })

  /** The props that the renderer handed the pane that mounted last. */
  function paneProps() {
    const props = browserPaneMounts.props
    if (!props)
      throw new Error('No BrowserPane mounted.')
    return props
  }

  it('renders a BrowserPane for a Browser tab, with its Worker and its owner', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    renderRenderer(s, tileId)

    const pane = await screen.findByTestId('browser-pane-stub')
    expect(pane).toHaveAttribute('data-tab-id', 'b1')
    expect(pane).toHaveAttribute('data-worker-id', 'worker-1')
    expect(pane).toHaveAttribute('data-owner', 'agent-owner')
    expect(pane).toHaveAttribute('data-on-screen', 'true')
  })

  it('keeps a popover open across metadata changes and closes it when the pane hides', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    s.addAgent('a1', tileId)
    s.addBrowser('b1', tileId)
    renderRenderer(s, tileId, { launcher: fakeLauncher(drafts) })
    const pane = await screen.findByTestId('browser-pane-stub')
    const menu = document.createElement('menu')
    menu.setAttribute('popover', 'auto')
    pane.append(menu)
    menu.showPopover()
    expect(menu.matches(':popover-open')).toBe(true)

    s.metadata.patch('b1', { browserTitle: 'New page' })
    await waitFor(() => expect(s.view.getBrowserTab('b1')?.title).toBe('New page'))
    expect(menu.matches(':popover-open')).toBe(true)

    s.selection.setActiveById(TabType.AGENT, 'a1')
    await waitFor(() => expect(pane).toHaveAttribute('data-on-screen', 'false'))
    expect(menu.matches(':popover-open')).toBe(false)

    s.selection.setActiveById(TabType.BROWSER, 'b1')
    await waitFor(() => expect(pane).toHaveAttribute('data-on-screen', 'true'))
    menu.showPopover()
    expect(menu.matches(':popover-open')).toBe(true)
    drafts.openDraft({ workspaceId: s.workspaceId, tileId })
    expect(screen.getByTestId('tab-launcher')).toBeInTheDocument()
    expect(menu.matches(':popover-open')).toBe(false)
  })

  // A hidden Browser pane stays mounted and pauses its stream.
  it('keeps a hidden Browser pane mounted with tilePaneHidden, and tells it it is off screen', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    s.addAgent('a1', tileId)
    s.selection.setActive(s.view.getBrowserTab('b1')!)
    renderRenderer(s, tileId)

    const pane = await screen.findByTestId('browser-pane-stub')
    expect(pane).toHaveAttribute('data-on-screen', 'true')

    s.selection.setActive(s.view.getAgentTab('a1')!)
    await waitFor(() => expect(pane).toHaveAttribute('data-on-screen', 'false'))
    expect(pane.parentElement?.className).toMatch(/tilePaneHidden/)

    s.selection.setActive(s.view.getBrowserTab('b1')!)
    await waitFor(() => expect(screen.getByTestId('browser-pane-stub')).toHaveAttribute('data-on-screen', 'true'))
    expect(screen.getByTestId('browser-pane-stub'), 'the pane is the SAME DOM node').toBe(pane)
    expect(pane.parentElement?.className).not.toMatch(/tilePaneHidden/)
  })

  // A pane's identity is its tab id: a new page URL or a binding must not drop
  // its stream and its drawn frame.
  it('keeps the Browser pane mounted across a payload change', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    renderRenderer(s, tileId)
    const pane = await screen.findByTestId('browser-pane-stub')

    expect(pane).toHaveAttribute('data-bound', '')
    s.metadata.patch('b1', { browserUrl: 'http://localhost:5173/settings', browserBoundAgentId: 'a9' })
    await waitFor(() => expect(s.view.getBrowserTab('b1')?.url).toBe('http://localhost:5173/settings'))
    // The mounted pane receives the new binding through its props.
    await waitFor(() => expect(pane).toHaveAttribute('data-bound', 'a9'))
    expect(screen.getByTestId('browser-pane-stub')).toBe(pane)
    expect(browserPaneMounts.count).toBe(1)
  })

  // The web client cannot reach a page on the Worker's localhost, so its
  // panes offer no Open in System Browser at all.
  it('hands the pane no Open in System Browser without the shell\'s handler', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    renderRenderer(s, tileId)
    await screen.findByTestId('browser-pane-stub')
    expect(paneProps().onOpenInSystemBrowser).toBeUndefined()
  })

  it('opens a page in the system browser through the shell, on the tab\'s Worker', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    const openInSystemBrowser = vi.fn()
    renderRenderer(s, tileId, { openInSystemBrowser })
    await screen.findByTestId('browser-pane-stub')
    paneProps().onOpenInSystemBrowser?.({ url: 'http://localhost:5173/settings', loopbackAddress: '127.0.0.1' })
    expect(openInSystemBrowser).toHaveBeenCalledExactlyOnceWith({
      workerId: 'worker-1',
      url: 'http://localhost:5173/settings',
      loopbackAddress: '127.0.0.1',
    })
  })

  it('opens routed loopback through the network Worker', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    s.metadata.patch('b1', { browserNetworkWorkerId: 'worker-remote' })
    const openInSystemBrowser = vi.fn()
    renderRenderer(s, tileId, { openInSystemBrowser })
    await screen.findByTestId('browser-pane-stub')
    expect(paneProps().networkWorkerId).toBe('worker-remote')
    paneProps().onOpenInSystemBrowser?.({ url: 'http://localhost:5173/settings', loopbackAddress: '::1' })
    expect(openInSystemBrowser).toHaveBeenCalledExactlyOnceWith({
      workerId: 'worker-remote',
      url: 'http://localhost:5173/settings',
      loopbackAddress: '::1',
    })
  })

  // The To: menu opens an agent for the picks. The agent lands in the Browser
  // tab's tile, beside it, and the Browser tab stays on screen with its
  // popover.
  it('opens an agent for the picks in the Browser tab\'s tile without selecting it', async () => {
    const s = createSetup()
    const otherTile = s.layoutStore.focusedTileId()!
    s.addAgent('other', otherTile)
    const browserTile = s.layoutStore.splitTile(otherTile, 'horizontal')!
    s.addBrowser('b1', browserTile)
    s.layoutStore.setFocusedTile(otherTile)
    const onNewAgent = vi.fn(async () => 'new-agent')
    renderRenderer(s, browserTile, { onNewAgent })
    await screen.findByTestId('browser-pane-stub')

    await expect(paneProps().agents.openAgentOnBranch()).resolves.toBe('new-agent')

    expect(onNewAgent).toHaveBeenCalledExactlyOnceWith(undefined, { workerId: 'worker-1', workingDir: '/repo' }, { select: false })
    expect(s.layoutStore.focusedTileId()).toBe(browserTile)
  })

  it('lists the workspace’s steerable agents across Workers as pick recipients', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.addAgent('elsewhere', tileId, 'Elsewhere', 'worker-2')
    s.addBrowser('b1', tileId)
    renderRenderer(s, tileId)
    await screen.findByTestId('browser-pane-stub')
    expect(paneProps().agents.agents().map(a => a.id)).toEqual(['elsewhere', 'a1'])
  })

  // The banner identifies the tab that drives the browser: an agent or a terminal.
  it('resolves a driving tab of either kind, and nothing for an unknown id', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.addTerminal('t1', tileId)
    s.addBrowser('b1', tileId)
    renderRenderer(s, tileId)
    await screen.findByTestId('browser-pane-stub')
    const { resolveTab } = paneProps()
    expect(resolveTab('a1')).toMatchObject({ id: 'a1', type: TabType.AGENT })
    expect(resolveTab('t1')).toMatchObject({ id: 't1', type: TabType.TERMINAL })
    expect(resolveTab('b1')).toBeUndefined()
    expect(resolveTab('no-such-tab')).toBeUndefined()
  })

  // The tab bar's Browser item states what the active tab's Worker reported,
  // before the user clicks it.
  it('disables the tab bar\'s Browser item when the Worker cannot run a browser', () => {
    const readSpy = vi.spyOn(workerBrowserInfoStore, 'browserInfo').mockImplementation(id => id === 'worker-1'
      ? {
          browserAvailable: false,
          browserEnabled: true,
          browserReason: 'Chrome for Testing needs libnss3.so.',
        }
      : undefined)
    setupCleanups.push(() => readSpy.mockRestore())
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    const onNewBrowser = vi.fn()
    renderRenderer(s, tileId, { onNewBrowser })

    fireEvent.click(screen.getByTestId('tab-more-menu'))
    const item = screen.getByRole('menuitem', { name: /^Browser/ })
    expect(item).toBeDisabled()
    expect(document.getElementById(item.getAttribute('aria-describedby')!)?.textContent).toBe('Chrome for Testing needs libnss3.so.')
    fireEvent.click(item)
    expect(onNewBrowser).not.toHaveBeenCalled()
  })

  it('keeps the tab bar\'s Browser item enabled when another online Worker can run a browser', () => {
    const readSpy = vi.spyOn(workerBrowserInfoStore, 'browserInfo').mockImplementation(id => id === 'worker-1'
      ? {
          browserAvailable: false,
          browserEnabled: true,
          browserReason: 'Chrome for Testing needs libnss3.so.',
        }
      : {
          browserAvailable: true,
          browserEnabled: true,
        })
    setupCleanups.push(() => readSpy.mockRestore())
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    const onNewBrowser = vi.fn()
    renderRenderer(s, tileId, {
      onNewBrowser,
      onlineWorkerIds: () => ['worker-1', 'worker-2'],
    })

    fireEvent.click(screen.getByTestId('tab-more-menu'))
    const item = screen.getByRole('menuitem', { name: /^Browser/ })
    expect(item).toBeEnabled()
    fireEvent.click(item)
    expect(onNewBrowser).toHaveBeenCalledOnce()
  })

  it('leaves a real terminal mounted and inert while a draft is selected', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    const tab = s.addTerminal('terminal', tileId)
    s.selection.setActive(tab)
    const launcher = fakeLauncher(drafts)
    renderRenderer(s, tileId, {
      launcher,
      handleTabSelect: (tab) => {
        drafts.selectReal(tileId)
        s.selection.setActive(tab)
      },
    })
    const terminal = screen.getByTestId('terminal-view')
    drafts.openDraft({ workspaceId: s.workspaceId, tileId })
    expect(terminal.isConnected).toBe(true)
    expect(terminal.closest('[hidden]')).toHaveAttribute('inert')
    expect(screen.getByTestId('tab-launcher')).toBeInTheDocument()
    const realRow = within(screen.getByTestId('tab-list')).getByRole('tab', { name: 'Terminal' })
    realRow.focus()
    fireEvent.click(realRow)
    expect(realRow).toHaveFocus()
    expect(realRow).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('terminal-view')).toBe(terminal)
    expect(terminal.closest('[hidden]')).toBeNull()
  })

  it('displays the canonical terminal when its publication arrives before the launch reply', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    const old = s.addTerminal('old', tileId)
    s.selection.setActive(old)
    const launcher = fakeLauncher(drafts)
    renderRenderer(s, tileId, { launcher })
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId })
    drafts.originFor(draft).onPrepared('early', TabType.TERMINAL, 'worker-1', vi.fn())
    addTestTab({
      type: TabType.TERMINAL,
      id: 'early',
      tileId,
      position: 'z',
      workerId: 'worker-1',
    })
    expect(screen.getByTestId('terminal-view').closest('[hidden]')).toBeNull()
    expect(screen.queryByTestId('tab-launcher')).toBeNull()
    expect(drafts.pending()).toHaveLength(1)
    expect(s.selection.activeTabForTile(tileId)?.id).toBe('old')
  })

  it('associates inactive terminals and drafts with mounted hidden panels', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    s.addTerminal('first', tileId, 'First terminal')
    s.addTerminal('cold', tileId, 'Unvisited terminal')
    const last = s.addTerminal('last', tileId, 'Last terminal')
    const launcher = fakeLauncher(drafts)
    renderRenderer(s, tileId, { launcher })
    // Keep two terminals warm and leave the third unvisited.
    s.selection.setActiveById(TabType.TERMINAL, 'first')
    s.selection.setActiveById(TabType.TERMINAL, 'last')
    const seed = { workspaceId: s.workspaceId, tileId }
    const first = drafts.openDraft(seed, s.view.forTile(tileId), last.id)
    drafts.edit(first.id, { prompt: 'first draft' })
    drafts.openDraft(seed, s.view.forTile(tileId), last.id)
    for (const row of screen.getAllByRole('tab')) {
      const panel = document.getElementById(row.getAttribute('aria-controls') ?? '')
      expect(document.querySelectorAll(`[id="${panel?.id}"]`)).toHaveLength(1)
      expect(panel).toHaveAttribute('role', 'tabpanel')
      expect(panel).toHaveAttribute('aria-label', row.getAttribute('aria-label') ?? row.textContent?.trim())
      if (row.getAttribute('aria-selected') !== 'true')
        expect(panel?.closest('[hidden]')).not.toBeNull()
    }
  })

  it('tells the pane that an archived workspace takes no action', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    renderRenderer(s, tileId, {
      isActiveWorkspaceArchived: () => true,
    })
    expect(await screen.findByTestId('browser-pane-stub')).toHaveAttribute('data-archived', 'true')
  })
})

describe('TileRenderer see-through terminals', () => {
  const contentIsTransparent = (tileId: string) => document
    .querySelector(`[data-tile-id="${tileId}"] [data-tile-content]`)!
    .hasAttribute('data-transparent-content')
  const pageIsOpen = () => document.documentElement.hasAttribute(SEE_THROUGH_ATTRIBUTE)

  it('shows what is behind the window through a terminal in the main area, and not through an agent', () => {
    seeThrough.window = true
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.addTerminal('t1', tileId)
    const { unmount } = renderRenderer(s, tileId)
    expect(contentIsTransparent(tileId)).toBe(true)
    expect(pageIsOpen()).toBe(true)

    s.selection.setActiveById(TabType.AGENT, 'a1')
    expect(contentIsTransparent(tileId)).toBe(false)
    expect(pageIsOpen()).toBe(false)

    s.selection.setActiveById(TabType.TERMINAL, 't1')
    expect(pageIsOpen()).toBe(true)
    // A screen without tiles, such as a sign-in page, relies on the page background.
    unmount()
    expect(pageIsOpen()).toBe(false)
  })

  it('follows the setting while the terminal stays on screen', () => {
    seeThrough.window = true
    const [preference, setPreference] = createSignal(true)
    seeThrough.preference = preference
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addTerminal('t1', tileId)
    renderRenderer(s, tileId)
    expect(pageIsOpen()).toBe(true)

    setPreference(false)
    expect(contentIsTransparent(tileId)).toBe(false)
    expect(pageIsOpen()).toBe(false)

    setPreference(true)
    expect(contentIsTransparent(tileId)).toBe(true)
    expect(pageIsOpen()).toBe(true)
  })

  it('closes the page while a draft covers the terminal', () => {
    seeThrough.window = true
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    s.addTerminal('t1', tileId)
    renderRenderer(s, tileId, {
      launcher: fakeLauncher(drafts),
    })
    expect(pageIsOpen()).toBe(true)

    drafts.openDraft({ workspaceId: s.workspaceId, tileId })
    expect(contentIsTransparent(tileId)).toBe(false)
    expect(pageIsOpen()).toBe(false)

    drafts.selectReal(tileId)
    expect(contentIsTransparent(tileId)).toBe(true)
    expect(pageIsOpen()).toBe(true)
  })

  it('keeps the page open until the last of two terminal tiles shows something else', () => {
    seeThrough.window = true
    const s = createSetup()
    const right = s.layoutStore.splitTile(s.layoutStore.focusedTileId(), 'horizontal')!
    const left = s.layoutStore.owner().findHeirTile(right)!
    s.addAgent('a1', left)
    s.addTerminal('t1', left)
    s.addAgent('a2', right)
    s.addTerminal('t2', right)
    renderRenderer(s, left, {
      extraTileIds: [right],
    })
    expect([
      contentIsTransparent(left),
      contentIsTransparent(right),
    ]).toEqual([true, true])

    s.selection.setActiveById(TabType.AGENT, 'a1')
    expect([
      contentIsTransparent(left),
      contentIsTransparent(right),
    ]).toEqual([false, true])
    expect(pageIsOpen()).toBe(true)

    s.selection.setActiveById(TabType.AGENT, 'a2')
    expect(pageIsOpen()).toBe(false)
  })

  it('keeps the tile opaque when the window cannot show what is behind it', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addTerminal('t1', tileId)
    renderRenderer(s, tileId)
    expect(contentIsTransparent(tileId)).toBe(false)
    expect(pageIsOpen()).toBe(false)
  })

  it.each([true, false])('shows the workspace through a floating terminal, with the page closed (setting: %s)', (on) => {
    seeThrough.window = true
    seeThrough.preference = () => on
    const s = createSetup()
    const { tileId } = s.floatingWindowStore.addWindow()!
    s.addTerminal('t1', tileId)
    renderRenderer(s, tileId)
    expect(contentIsTransparent(tileId)).toBe(true)
    expect(pageIsOpen()).toBe(false)
  })
})

describe('TileRenderer close-tile flow', () => {
  it('requests one canonical structural close for a populated tile', async () => {
    const s = createSetup()
    const leftTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(leftTileId, 'horizontal')!
    const terminal = s.addTerminal('term-right', rightTileId)
    const closeTabTree = vi.fn(async (tabs: readonly Tab[], structure: StructuralClose) => {
      const state = getLayoutBridge()!.speculativeState()!
      const plan = structure.build(state)
      expect(plan).toBeDefined()
      const topology = planTabClose(state, plan!.physicalTabs.map(t => t.tabId), true)
      const cmd = plan!.buildCommand(topology, [])
      expect(cmd.kind).toEqual({
        case: 'closeTile',
        value: expect.objectContaining({
          tileId: rightTileId,
          recursive: false,
          enforceExpectedPhysicalTabs: true,
          expectedPhysicalTabs: [
            expect.objectContaining({ tabType: TabType.TERMINAL, tabId: terminal.id }),
          ],
        }),
      })
      return true
    })

    renderRenderer(s, rightTileId, { closeTabTree })

    fireEvent.click(screen.getByTestId('close-tile'))

    await waitFor(() => {
      expect(closeTabTree).toHaveBeenCalledOnce()
    })
    expect(closeTabTree.mock.calls[0]?.[0]).toEqual([terminal])
    expect(s.handleTabClose).not.toHaveBeenCalled()
  })

  it('moves tabs to the heir tile and removes the closed tile when the user picks "Move tabs"', async () => {
    const s = createSetup()
    const preSplitTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(preSplitTileId, 'horizontal')!
    // Under the projection-driven CRDT model, splitTile flips the
    // pre-split tile's kind from LEAF to SPLIT in place; the original
    // pre-split id is now a SPLIT (not a leaf), and TWO new leaf ids
    // are minted (childA where original tabs land, childB = rightTileId).
    // The heir of rightTileId is therefore childA, not the pre-split id.
    expect(s.layoutStore.owner().findHeirTile(rightTileId)).toBeTruthy()
    s.addTerminal('term-right', rightTileId)
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], structure: StructuralClose) => {
      structure.build(s.harness.speculativeState)?.onMove?.()
      return true
    })

    renderRenderer(s, rightTileId, { closeTabTree })

    fireEvent.click(screen.getByTestId('close-tile'))

    await waitFor(() => {
      expect(s.layoutStore.getAllTileIds()).not.toContain(rightTileId)
    })
    expect(s.handleTabClose).not.toHaveBeenCalled()

    // The tab survives on the one remaining leaf. Its id is asserted as
    // "whatever is left" rather than the pre-close heir id on purpose: once
    // the split has only one child the projection collapses it, re-keying the
    // surviving leaf to the SPLIT's node id. The heir id read before the close
    // is therefore stale by the time the move lands -- what matters is that the
    // tab moved with it instead of being orphaned on the removed tile.
    const survivors = s.layoutStore.getAllTileIds()
    expect(survivors).toHaveLength(1)
    const moved = s.view.getById(TabType.TERMINAL, 'term-right')
    expect(moved?.tileId).toBe(survivors[0])
    expect(s.view.forTile(rightTileId)).toEqual([])
  })

  /**
   * Closing a tile carries its selection to the heir so "move tabs" lands the
   * user on the tab they were looking at — but ONLY on that tile.
   *
   * `setActiveById` routes through `setActive`, which ALSO claims the
   * workspace-wide pointer. That is wrong here: the close control stops
   * propagation, so the closing tile is never focused on its way out, and the
   * heir is an adjacent sibling unrelated to focus. Handing the workspace
   * pointer to a tab in a background tile badges the tab the user is reading,
   * seeds the next agent from the wrong repo, and is what a reload restores to.
   * The pre-refactor store drew the same line: its `mergeTabsIntoTile` wrote
   * only the per-tile pointer.
   *
   * Asserted on WHICH setter is called rather than on the resulting pointers:
   * in a two-leaf close the heir's id is absorbed when the parent flips back to
   * a LEAF, and the carried tab is momentarily unresolvable — so `setActiveById`
   * happens to no-op and both spellings leave the same state behind. The call is
   * the behaviour; the state is not, in this shape.
   */
  it('carries the closed tile selection with the TILE-scoped setter, not the workspace one', async () => {
    const s = createSetup()
    const preSplitTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(preSplitTileId, 'horizontal')!
    s.addTerminal('term-right', rightTileId)
    s.selection.setActiveInTile(s.view.getById(TabType.TERMINAL, 'term-right')!, rightTileId)

    // The workspace pointer BEFORE the merge. It must survive: the user is
    // reading whatever it names, and a tab arriving on a background tile must
    // not badge what they are looking at or seed the next agent from it.
    const workspaceActiveBefore = s.selection.activeKeyForWorkspace(s.workspaceId)
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], structure: StructuralClose) => {
      structure.build(s.harness.speculativeState)?.onMove?.()
      return true
    })

    renderRenderer(s, rightTileId, { closeTabTree })
    fireEvent.click(screen.getByTestId('close-tile'))
    await waitFor(() => {
      expect(s.layoutStore.getAllTileIds()).not.toContain(rightTileId)
    })

    const heirId = s.layoutStore.getAllTileIds()[0]!
    expect(
      s.selection.activeKeyForTile(heirId),
      'the carry lands on the heir TILE',
    ).toBe(tabKey({ type: TabType.TERMINAL, id: 'term-right' }))
    expect(
      s.selection.activeKeyForWorkspace(s.workspaceId),
      'and must never claim the workspace pointer',
    ).toBe(workspaceActiveBefore)
  })

  it('does not fall back to individual tab closes', async () => {
    const s = createSetup()
    const leftTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(leftTileId, 'horizontal')!
    const terminalTab = s.addTerminal('term-right', rightTileId)
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], _structure: StructuralClose) => true)

    renderRenderer(s, rightTileId, { closeTabTree })

    fireEvent.click(screen.getByTestId('close-tile'))

    await waitFor(() => {
      expect(closeTabTree).toHaveBeenCalledOnce()
    })
    expect(closeTabTree.mock.calls[0]?.[0]).toEqual([terminalTab])
    expect(s.handleTabClose).not.toHaveBeenCalled()
    expect(s.layoutStore.getAllTileIds()).toContain(rightTileId)
  })

  it('builds a guarded structural close for an empty tile', async () => {
    const s = createSetup()
    const leftTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(leftTileId, 'horizontal')!
    const closeTabTree = vi.fn(async (tabs: readonly Tab[], structure: StructuralClose) => {
      const state = getLayoutBridge()!.speculativeState()!
      const plan = structure.build(state)
      expect(tabs).toEqual([])
      expect(plan).toBeDefined()
      const cmd = plan!.buildCommand(planTabClose(state, [], true), [])
      expect(cmd.kind).toEqual({
        case: 'closeTile',
        value: expect.objectContaining({
          tileId: rightTileId,
          recursive: false,
          enforceExpectedPhysicalTabs: true,
          expectedPhysicalTabs: [],
          additionalCloseTabs: [],
        }),
      })
      return true
    })

    renderRenderer(s, rightTileId, { closeTabTree })

    fireEvent.click(screen.getByTestId('close-tile'))

    await waitFor(() => {
      expect(closeTabTree).toHaveBeenCalledOnce()
    })
    expect(s.handleTabClose).not.toHaveBeenCalled()
  })

  it.each([true, false])('keeps the focused draft editor during promotion (accepted %s)', async (accepted) => {
    const s = createSetup()
    const parent = s.layoutStore.focusedTileId()
    const right = s.layoutStore.splitTile(parent, 'horizontal')!
    const left = s.layoutStore.getAllTileIds().find(id => id !== right)!
    s.harness.ackPending()
    const drafts = createDraftTabStore({ placement: s.layoutStore.placement })
    s.layoutStore.drafts = drafts
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId: right })
    drafts.edit(draft.id, { prompt: 'initial' })
    s.layoutStore.setFocusedTile(right)
    renderRenderer(s, right, { liveLayout: true, launcher: fakeLauncher(drafts) })
    const editor = await screen.findByTestId<HTMLInputElement>(`editing-${draft.id}`)
    editor.focus()
    editor.setSelectionRange(1, 4)
    const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
    s.harness.onCommit = () => reply.promise
    const promoted = new Map<string, string>()
    submitLayout(s.harness.bridge, buildCloseTileCommand(s.harness.speculativeState, left, {
      promoted,
      expectedWorkspaceId: s.harness.workspaceId,
      close: { enforceExpectedPhysicalTabs: true },
    }), s.layoutStore.placement, promoted, { drafts })
    expect(s.layoutStore.getAllTileIds()).toEqual([parent])
    expect.soft(editor.isConnected).toBe(true)
    expect.soft(document.activeElement === editor).toBe(true)
    expect.soft([editor.selectionStart, editor.selectionEnd]).toEqual([1, 4])
    expect.soft(drafts.exportPersisted().items[0]?.tileId).toBe(right)
    drafts.edit(draft.id, { prompt: 'edited while waiting' })
    expect(editor.closest('[data-launcher-tile-id]')).toHaveAttribute('data-launcher-tile-id', parent)
    editor.setSelectionRange(2, 6)
    const transition = projectLayoutCommand(s.harness.confirmedState, s.harness.pendingCommands[0]!)
    if (accepted)
      s.harness.ackPending()
    await settle()
    expect(drafts.exportPersisted().items[0]?.tileId).toBe(right)
    expect(editor).toHaveFocus()
    reply.resolve(accepted
      ? { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 3n, effects: transition.effects! }) }
      : { kind: 'rejected', reason: new Error('changed') })
    await settle()
    const destination = accepted ? parent : right
    expect(drafts.selected(destination)?.forms.agent.prompt).toBe('edited while waiting')
    expect(drafts.exportPersisted().items[0]?.tileId).toBe(destination)
    expect(editor.closest('[data-launcher-tile-id]')).toHaveAttribute('data-launcher-tile-id', destination)
    expect(editor).toHaveFocus()
    expect([editor.selectionStart, editor.selectionEnd]).toEqual([2, 6])
  })

  it('keeps watch and attention on the visible item when a draft promotion is refused after a workspace switch', async () => {
    const s = createSetup()
    const drafts = createDraftTabStore({ placement: s.layoutStore.placement })
    const [workspace, setWorkspace] = createSignal(s.workspaceId)
    s.layoutStore = createLayoutStore({ placement: s.layoutStore.placement, drafts, getWorkspaceId: workspace, projection: s.projection })
    const root = s.layoutStore.placementTileId()
    const parent = s.layoutStore.splitTile(root, 'horizontal')!
    const right = s.layoutStore.splitTile(parent, 'horizontal')!
    const [, left] = s.layoutStore.getAllTileIds()
    seedWorkspace(s.harness, 'other', 'other-root')
    s.addAgent('covered', right)
    s.addAgent('other-agent', 'other-root')
    s.layoutStore.setFocusedTile(right)
    const display = { drafts, selection: s.selection, view: s.view }
    const ack = vi.fn()
    const pendingAcks = new Map<string, number>()
    using _focused = vi.spyOn(document, 'hasFocus').mockReturnValue(true)
    const { visibleKeyForTile } = createRoot((dispose) => {
      setupCleanups.push(dispose)
      const visible = createVisibleTileSelection({ ...display, layoutStore: s.layoutStore, isMobileLayout: () => true, floatingTileIds: () => [] })
      useVisibleFocusedAttentionAutoAck({
        activeWorkspaceTabs: () => s.view.forWorkspace(workspace()),
        isTabVisible: tab => isTabOnScreen(tab, workspace(), visible.visibleKeyForTile),
        isWorkspaceArchived: () => false,
        attentionAck: {
          ack: (ref, seq) => {
            pendingAcks.set(ref.tabId, Number(seq))
            ack(ref.tabId, seq)
          },
          pendingAckSeq: (_worker, _type, id) => pendingAcks.get(id) ?? 0,
        },
      })
      return visible
    })
    const watched = () => [...buildWatchPlans(s.view.forWorkspace(workspace()), workspace(), visibleKeyForTile).values()]
      .flatMap(plan => plan.agents.map(entry => entry.agentId))
    s.metadata.patch('covered', { attentionSeq: 2n })
    s.metadata.patch('other-agent', { attentionSeq: 3n })
    expect(untrack(watched)).toEqual(['covered'])
    expect(ack.mock.calls).toEqual([['covered', 2]])
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId: right })
    drafts.edit(draft.id, { prompt: 'First edit' })
    renderRenderer(s, right, { liveLayout: true, activeWorkspace: () => ({ id: workspace() }), launcher: fakeLauncher(drafts) })
    const editor = await screen.findByTestId<HTMLInputElement>(`editing-${draft.id}`)
    const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
    s.harness.onCommit = () => reply.promise
    const promoted = new Map<string, string>()
    submitLayout(s.harness.bridge, buildCloseTileCommand(s.harness.speculativeState, left!, {
      promoted,
      expectedWorkspaceId: s.workspaceId,
      close: { enforceExpectedPhysicalTabs: true },
    }), s.layoutStore.placement, promoted, { drafts })
    expect(s.layoutStore.focusedTileId()).toBe(parent)
    expect(resolveDisplayedTileItem(parent, display)).toMatchObject({ kind: 'draft', draft: { id: draft.id } })
    s.metadata.patch('covered', { attentionSeq: 4n })
    expect(untrack(watched)).toEqual([])
    expect(ack.mock.calls).toEqual([['covered', 2]])
    setWorkspace('other')
    expect(editor).not.toBeVisible()
    expect(untrack(watched)).toEqual(['other-agent'])
    expect(ack.mock.calls).toEqual([['covered', 2], ['other-agent', 3]])
    setWorkspace(s.workspaceId)
    expect(screen.getByTestId(`editing-${draft.id}`)).toBe(editor)
    expect(untrack(watched)).toEqual([])
    drafts.edit(draft.id, { prompt: 'Edit during promotion' })
    reply.resolve({ kind: 'rejected', reason: 'The sibling changed' })
    await settle()
    expect(s.layoutStore.focusedTileId()).toBe(right)
    expect(screen.getByTestId(`editing-${draft.id}`)).toBe(editor)
    expect(editor.value).toBe('Edit during promotion')
    expect(untrack(watched)).toEqual([])
    expect(ack.mock.calls).toEqual([['covered', 2], ['other-agent', 3]])
    drafts.selectReal(right)
    expect(untrack(watched)).toEqual(['covered'])
    expect(ack.mock.calls).toEqual([['covered', 2], ['other-agent', 3], ['covered', 4]])
  })

  it('moves the launcher with a grid column whose width stays the same', async () => {
    const s = createSetup()
    const { gridId, cellTileIds } = s.layoutStore.makeGrid(s.layoutStore.focusedTileId(), 1, 3)
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    const middle = cellTileIds[1]!
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId: middle })
    drafts.edit(draft.id, { prompt: 'Keep editing' })
    using _rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      const grid = this.closest('[data-grid-id]') as HTMLElement | null
      if (this.getAttribute('data-launcher-slot') === draft.id) {
        const left = grid?.style.gridTemplateColumns.startsWith('minmax(0, 0.5fr)') ? 450 : 300
        return new DOMRect(left, 10, 300, 180)
      }
      return new DOMRect(0, 0, 900, 200)
    })
    renderRenderer(s, middle, { liveLayout: true, launcher: fakeLauncher(drafts) })
    const editor = await screen.findByTestId(`editing-${draft.id}`)
    const host = editor.closest<HTMLElement>('[data-draft-id]')!
    expect(host.style.left).toBe('300px')
    s.layoutStore.updateGridRatios(gridId, 'col', [0.5, 1 / 3, 1 / 6])
    expect(host.style.left).toBe('450px')
    expect(screen.getByTestId(`editing-${draft.id}`)).toBe(editor)
  })

  it('cancels Move Tabs if a tab changed grid cells after review', async () => {
    const s = createSetup()
    const { cellTileIds } = s.layoutStore.makeGrid(s.layoutStore.focusedTileId(), 1, 2)
    s.harness.ackPending()
    const [left, right] = cellTileIds
    const tab = s.addTerminal('moved', left!)
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId: right! })
    drafts.edit(draft.id, { prompt: 'keep me' })
    let move: (() => void) | undefined
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], structure: StructuralClose) => {
      const plan = structure.build(s.harness.speculativeState)
      expect(plan?.physicalTabs.map(row => row.tabId)).toEqual([tab.id])
      move = plan?.onMove
      return true
    })
    renderRenderer(s, right!, { launcher: fakeLauncher(drafts), closeTabTree })
    fireEvent.click(screen.getByTestId('close-grid'))
    fireEvent.click(await screen.findByRole('button', { name: 'Move Drafts to Surviving Tile' }))
    expect(move).toBeDefined()
    s.harness.mutateConfirmed(state => ({
      ...state,
      tabs: { ...state.tabs, [tab.id]: { ...state.tabs[tab.id]!, tileId: right! } },
    }))
    const before = s.harness.speculativeState
    const count = s.harness.submittedCommands.length
    move!()
    await settle()
    expect.soft(s.harness.submittedCommands).toHaveLength(count)
    expect.soft(s.harness.speculativeState === before).toBe(true)
    expect(drafts.get(draft.id)).toMatchObject({ tileId: right, forms: { agent: { prompt: 'keep me' } } })
  })

  it.each([false, true])('asks again about drafts added to a refreshed floating-window review (Scratch changed after submission %s)', async (editScratch) => {
    const s = createSetup()
    const { windowId, tileId } = s.floatingWindowStore.addWindow()!
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    let review!: StructuralClose
    const closing = deferred<boolean>()
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], structure: StructuralClose) => {
      review = structure
      return closing.promise
    })
    const launcher = createRoot((dispose) => {
      onTestFinished(dispose)
      return useLauncher({
        drafts,
        view: s.view,
        metadata: s.metadata,
        selection: s.selection,
        layout: s.layoutStore,
        activeWorkspace: () => s.workspaceId,
        writable: () => true,
        ready: () => true,
        retry: vi.fn(),
        creation: createTestTabCreation(s),
        pins: createCheckoutPinsStore({
          online: () => true,
          visible: () => true,
          repoGit: createRepoGitStore(),
          retryablePinEdits: () => [],
          retryPinEdit: vi.fn(),
        }),
        selectWorkspace: vi.fn(),
        selectTab: vi.fn(),
        openChildFile: vi.fn(),
        browser: vi.fn(),
        computer: vi.fn(),
      })
    })
    let renderer!: ReturnType<typeof createTileRenderer>
    renderRenderer(s, tileId, {
      launcher,
      closeTabTree,
      onRenderer: (value) => { renderer = value },
    })
    renderer.requestCloseFloatingWindow(windowId)
    expect(review.build(s.harness.speculativeState)?.onMove).toBeDefined()
    const addedTile = s.floatingWindowStore.splitTile(windowId, tileId, 'horizontal')!
    s.harness.ackPending()
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId: addedTile })
    drafts.edit(draft.id, { prompt: 'Added after the first review' })
    const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
    s.harness.onCommit = () => reply.promise
    const attempt = review.build(s.harness.speculativeState)?.onMove
    expect(attempt).toBeDefined()
    const count = s.harness.submittedCommands.length
    attempt?.()
    expect.soft(s.harness.submittedCommands).toHaveLength(count)
    fireEvent.click(screen.getByRole('button', { name: 'Discard Edited Drafts' }))
    expect(s.floatingWindowStore.getWindow(windowId)).toBeNull()
    expect(drafts.get(draft.id)?.tileId).toBe(addedTile)
    const predicted = s.harness.bridge.steps()[0]!.effect!
    if (editScratch)
      launcher.bind(draft, 'agent').setScratch(true)
    reply.resolve({ kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 5n, effects: predicted }) })
    closing.resolve(false)
    await settle()
    if (editScratch) {
      expect(drafts.get(draft.id)).toMatchObject({
        tileId: s.layoutStore.firstLeafIdFor(s.workspaceId),
        scratch: true,
        forms: { agent: { prompt: 'Added after the first review' } },
      })
    }
    else {
      expect(drafts.get(draft.id)).toBeUndefined()
    }
  })

  it.each([
    { kind: 'tile', accepted: false },
    { kind: 'tile', accepted: true },
    { kind: 'window', accepted: false },
    { kind: 'window', accepted: true },
  ] as const)('keeps reviewed $kind drafts until a held Move Tabs result settles (accepted $accepted)', async ({ kind, accepted }) => {
    const s = createSetup()
    const [workspace, setWorkspace] = createSignal(s.workspaceId)
    seedWorkspace(s.harness, 'other', 'other-root')
    const root = s.layoutStore.placementTileId()
    const parent = s.layoutStore.splitTile(root, 'horizontal')!
    const first = s.layoutStore.getAllTileIds()[0]!
    const floating = kind === 'window' ? s.floatingWindowStore.addWindow()! : undefined
    const source = floating?.tileId ?? s.layoutStore.splitTile(parent, 'horizontal')!
    const target = kind === 'window' ? first : parent
    s.harness.ackPending()
    const moving = s.addTerminal('moving', source)
    const drafts = createDraftTabStore({ placement: s.layoutStore.placement })
    s.layoutStore.drafts = drafts
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId: source })
    drafts.edit(draft.id, { prompt: 'Original draft' })
    s.layoutStore.setFocusedTile(source)
    const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
    s.harness.onCommit = () => reply.promise
    let renderer!: ReturnType<typeof createTileRenderer>
    let move!: () => void
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], structure: StructuralClose) => {
      move = structure.build(s.harness.speculativeState)!.onMove!
      return false
    })
    renderRenderer(s, source, {
      activeWorkspace: () => ({ id: workspace() }),
      launcher: fakeLauncher(drafts),
      closeTabTree,
      onRenderer: (value) => { renderer = value },
    })
    if (floating)
      renderer.requestCloseFloatingWindow(floating.windowId)
    else
      fireEvent.click(screen.getByTestId('close-tile'))
    fireEvent.click(await screen.findByRole('button', { name: 'Move Drafts to Surviving Tile' }))
    move()
    const [pending] = s.harness.bridge.steps()
    expect(pending?.cmd.kind.case).toBe('moveTabsAndClose')
    expect(s.harness.speculativeState.nodes[source]).toBeUndefined()
    expect(s.view.getById(moving.type, moving.id)?.tileId).toBe(target)
    expect(drafts.effectiveTileId(draft)).toBe(target)
    expect(draft.tileId).toBe(source)
    drafts.edit(draft.id, { prompt: 'Newer draft edit' })
    s.layoutStore.setFocusedTile(first, s.workspaceId)
    setWorkspace('other')
    s.harness.setWorkspaceId('other')
    s.layoutStore.setFocusedTile('other-root', 'other')
    reply.resolve(accepted
      ? { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 8n, effects: pending!.effect! }) }
      : { kind: 'rejected', reason: 'The reviewed layout changed' })
    await settle()
    expect(s.layoutStore.focusedTileIdFor('other')).toBe('other-root')
    expect(s.layoutStore.focusedTileIdFor(s.workspaceId)).toBe(first)
    expect(drafts.get(draft.id)).toMatchObject({
      tileId: accepted ? target : source,
      forms: { agent: { prompt: 'Newer draft edit' } },
    })
    expect(s.view.getById(moving.type, moving.id)?.tileId).toBe(accepted ? target : source)
  })

  it('remaps focused tile to the promoted parent when Move Tabs closes a split leaf', async () => {
    const s = createSetup()
    const root = s.layoutStore.placementTileId()
    const source = s.layoutStore.splitTile(root, 'horizontal')!
    const survivor = s.layoutStore.getAllTileIds().find(id => id !== source)!
    s.harness.ackPending()
    s.addTerminal('moving', source)
    s.addTerminal('staying', survivor)
    s.layoutStore.setFocusedTile(source)
    let move!: () => void
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], structure: StructuralClose) => {
      move = structure.build(s.harness.speculativeState)!.onMove!
      return false
    })
    renderRenderer(s, source, { closeTabTree })
    fireEvent.click(screen.getByTestId('close-tile'))
    await vi.waitFor(() => expect(move).toBeDefined())
    move()
    // Collapsing the split promotes `survivor` back into `root`. Focus must follow the promoted ID.
    expect(s.harness.speculativeState.nodes[source]).toBeUndefined()
    expect(s.harness.speculativeState.nodes[survivor]).toBeUndefined()
    expect(s.harness.speculativeState.nodes[root]).toBeDefined()
    expect(s.layoutStore.focusedTileIdFor(s.workspaceId)).toBe(root)
    await settle()
    expect(s.layoutStore.focusedTileIdFor(s.workspaceId)).toBe(root)
  })

  it('closes an empty workspace-root grid by flipping its kind back to a leaf', async () => {
    const s = createSetup()
    const { gridId, cellTileIds } = s.layoutStore.makeGrid(s.layoutStore.focusedTileId(), 2, 2)
    const closeTabTree = vi.fn(async (tabs: readonly Tab[], structure: StructuralClose) => {
      const state = getLayoutBridge()!.speculativeState()!
      const plan = structure.build(state)
      expect(tabs).toEqual([])
      expect(plan).toBeDefined()
      const cmd = plan!.buildCommand(planTabClose(state, [], true), [])
      // The Hub rejects closing the workspace root directly. The grid is replaced with a leaf in place.
      expect(cmd.kind).toEqual({
        case: 'replaceGridWithLeaf',
        value: expect.objectContaining({
          gridNodeId: gridId,
          replacementLeafId: '',
          migrateTabsToLeafId: '',
          enforceExpectedPhysicalTabs: true,
          expectedPhysicalTabs: [],
          additionalCloseTabs: [],
        }),
      })
      return true
    })

    renderRenderer(s, cellTileIds[1]!, { closeTabTree })
    fireEvent.click(screen.getByTestId('close-grid'))

    await waitFor(() => {
      expect(closeTabTree).toHaveBeenCalledOnce()
    })
    expect(s.handleTabClose).not.toHaveBeenCalled()
  })

  it('closes an empty grid inside a split by tombstoning the grid and its cells', async () => {
    const s = createSetup()
    const leftTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(leftTileId, 'horizontal')!
    const { gridId, cellTileIds } = s.layoutStore.makeGrid(rightTileId, 1, 2)
    const closeTabTree = vi.fn(async (tabs: readonly Tab[], structure: StructuralClose) => {
      const state = getLayoutBridge()!.speculativeState()!
      const plan = structure.build(state)
      expect(tabs).toEqual([])
      expect(plan).toBeDefined()
      const cmd = plan!.buildCommand(planTabClose(state, [], true), [])
      expect(cmd.kind).toEqual({
        case: 'closeTile',
        value: expect.objectContaining({
          tileId: gridId,
          recursive: true,
          enforceExpectedPhysicalTabs: true,
          expectedPhysicalTabs: [],
          additionalCloseTabs: [],
        }),
      })
      return true
    })

    renderRenderer(s, cellTileIds[1]!, { closeTabTree })
    fireEvent.click(screen.getByTestId('close-grid'))

    await waitFor(() => {
      expect(closeTabTree).toHaveBeenCalledOnce()
    })
    expect(s.handleTabClose).not.toHaveBeenCalled()
  })

  it('refuses a retained close control after the layout bridge becomes unavailable', async () => {
    const s = createSetup()
    const leftTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(leftTileId, 'horizontal')!
    const terminal = s.addTerminal('term-right', rightTileId)
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], _structure: StructuralClose) => true)
    renderRenderer(s, rightTileId, { closeTabTree })
    setLayoutBridge(null)

    fireEvent.click(screen.getByTestId('close-tile'))

    await waitFor(() => {
      expect(toastSpies.warn).toHaveBeenCalledExactlyOnceWith(
        'The layout is unavailable. Reopen the close action to try again.',
      )
    })
    expect(closeTabTree).not.toHaveBeenCalled()
    expect(s.handleTabClose).not.toHaveBeenCalled()
    expect(s.layoutStore.getAllTileIds()).toContain(rightTileId)
    expect(s.view.getById(TabType.TERMINAL, terminal.id)).toBeDefined()
  })

  it('predicate updates propagate to a surviving tile when its sibling closes (reactive actions)', async () => {
    // Regression for the prior `actions = buildTileActions(tileId)` snapshot:
    // when a sibling closes and the surviving leaf keeps its identity (the
    // parent split collapses to that leaf via the projection's single-
    // child SPLIT collapse), the survivor's closeMode should flip from
    // 'tile' to 'none'. Without reactive actions the close button would
    // linger on the dead snapshot.
    //
    // Under the projection-driven CRDT model, splitTile flips T's kind
    // LEAF → SPLIT in place; the original T id becomes the SPLIT, with
    // two new leaf children A and B. The "surviving leaf" after closing
    // B is A (whose nodeId we look up via owner.findHeirTile).
    const s = createSetup()
    const preSplitTileId = s.layoutStore.focusedTileId()
    const rightTileId = s.layoutStore.splitTile(preSplitTileId, 'horizontal')!
    const survivorTileId = s.layoutStore.owner().findHeirTile(rightTileId)!

    renderRenderer(s, survivorTileId)

    // multiTile is true → close-tile button is visible on the survivor.
    expect(screen.getByTestId('close-tile')).toBeInTheDocument()

    // Close the sibling. The split collapses to a single leaf and the
    // survivor's closeMode flips from 'tile' to 'none'. The projection's
    // single-child collapse re-keys the rendered leaf to the SPLIT's
    // node_id (preSplitTileId), but the test mounted the Tile keyed on
    // survivorTileId — under the new id mapping the originally-mounted
    // tile is re-keyed to preSplitTileId, so the close button on it
    // disappears via predicate change.
    s.harness.bridge.enqueue(buildCloseTileCommand(s.harness.speculativeState, rightTileId))

    await waitFor(() => {
      expect(screen.queryByTestId('close-tile')).toBeNull()
    })
  })

  it.each(['move', 'commit', 'discard', 'refuse'] as const)('keeps dirty text and a pending attempt through floating-window close review with %s', async (outcome) => {
    const s = createSetup()
    const mainTileId = s.layoutStore.focusedTileId()!
    const { windowId, tileId } = s.floatingWindowStore.addWindow()!
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    const pending = drafts.openDraft({ workspaceId: s.workspaceId, tileId })
    const retry = vi.fn(async () => false)
    drafts.originFor(pending).onPrepared('unconfirmed-tab', TabType.AGENT, 'worker-1', retry)
    drafts.fail(pending.id, 'Connection lost', false)
    const edited = drafts.openDraft({ workspaceId: s.workspaceId, tileId })
    const text = 'Keep the floating draft'
    drafts.edit(edited.id, { prompt: text })
    const disposition = deferred<void>()
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], structure: StructuralClose) => {
      await disposition.promise
      if (outcome === 'refuse')
        return false
      if (outcome === 'move') {
        structure.build(s.harness.speculativeState)?.onMove?.()
        return true
      }
      const state = getLayoutBridge()!.speculativeState()!
      const plan = structure.build(state)
      const cmd = plan!.buildCommand(planTabClose(state, [], true), [])
      expect(cmd.kind).toEqual({
        case: 'closeFloatingWindow',
        value: expect.objectContaining({ windowId }),
      })
      // The submitter projects the Hub receipt before the close waiter runs.
      s.harness.ackPending()
      s.harness.applyRemoteCommand(cmd)
      drafts.reconcileDrafts(s.workspaceId, [mainTileId], () => undefined)
      plan?.onCommitted?.()
      return true
    })
    let renderer!: ReturnType<typeof createTileRenderer>
    const launcher = fakeLauncher(drafts)
    renderRenderer(s, tileId, {
      launcher,
      onRenderer: (value) => { renderer = value },
      closeTabTree,
    })
    renderer.requestCloseFloatingWindow(windowId)
    expect(closeTabTree).not.toHaveBeenCalled()
    fireEvent.click(await screen.findByRole('button', {
      name: outcome === 'discard'
        ? 'Discard Edited Drafts'
        : 'Move Drafts to Surviving Tile',
    }))
    expect(closeTabTree).toHaveBeenCalledOnce()
    expect(drafts.get(edited.id)).toMatchObject({
      tileId,
      forms: {
        agent: { prompt: text },
      },
    })
    expect(drafts.get(pending.id)).toMatchObject({ hidden: false, phase: 'pending' })
    expect(s.floatingWindowStore.getWindow(windowId)).toBeDefined()

    expect(launcher.close).not.toHaveBeenCalled()

    disposition.resolve()
    await closeTabTree.mock.results[0]?.value
    // The launcher records a discarded draft for Reopen Closed Tab. A draft that
    // moves or stays must not enter that record.
    if (outcome === 'discard')
      expect(launcher.close).toHaveBeenCalledExactlyOnceWith(edited, undefined, { showUndoToast: false, selectSibling: false })
    else
      expect(launcher.close).not.toHaveBeenCalled()
    if (outcome === 'refuse') {
      expect(drafts.get(edited.id)).toMatchObject({
        tileId,
        forms: {
          agent: { prompt: text },
        },
      })
      expect(drafts.get(pending.id)).toMatchObject({ tileId, hidden: false, phase: 'pending' })
      expect(drafts.selected(tileId)).toBe(edited)
      expect(s.floatingWindowStore.getWindow(windowId)).toBeDefined()
    }
    else {
      if (outcome === 'discard') {
        expect(drafts.get(edited.id)).toBeUndefined()
      }
      else {
        expect(drafts.get(edited.id)).toMatchObject({
          tileId: mainTileId,
          review: '',
          forms: {
            agent: { prompt: text },
          },
        })
      }
      expect(drafts.get(pending.id)).toMatchObject({
        hidden: true,
        phase: 'pending',
        preparedTabId: 'unconfirmed-tab',
        tileId: mainTileId,
        review: '',
      })
      if (outcome === 'move')
        expect(s.harness.submittedCommands.filter(cmd => cmd.kind.case === 'moveTabsAndClose')).toHaveLength(1)
      expect(s.floatingWindowStore.getWindow(windowId)).toBeNull()
      await drafts.recoverAttempt(pending.id)
      expect(retry).toHaveBeenCalledOnce()
    }
  })

  it('submits every displayed tab in a floating tile through the guarded close', async () => {
    const s = createSetup()
    const created = s.floatingWindowStore.addWindow()
    if (!created)
      throw new Error('addWindow returned null — vitest setup should wire a default CRDT bridge')
    const { windowId, tileId: leftTileId } = created
    const rightTileId = s.floatingWindowStore.splitTile(windowId, leftTileId, 'horizontal')!
    s.layoutStore.setFocusedTile(rightTileId)
    s.floatingWindowStore.setFocusedTile(windowId, rightTileId)

    const tabA = s.addTerminal('term-a', rightTileId, 'A')
    const tabB = s.addTerminal('term-b', rightTileId, 'B')
    s.selection.setActiveById(TabType.TERMINAL, tabA.id)
    const closeTabTree = vi.fn(async (_tabs: readonly Tab[], _structure: StructuralClose) => true)

    renderRenderer(s, rightTileId, { closeTabTree })

    fireEvent.click(screen.getByTestId('close-tile'))

    await waitFor(() => {
      expect(closeTabTree).toHaveBeenCalledOnce()
    })
    expect(closeTabTree.mock.calls[0]?.[0].map(tab => tab.id)).toEqual([tabA.id, tabB.id])
    expect(s.handleTabClose).not.toHaveBeenCalled()
    expect(s.floatingWindowStore.getWindow(windowId)).toBeDefined()
    expect(s.floatingWindowStore.getWindowTileIdSet(windowId)).toHaveLength(2)
  })
})

// The branch-action guard and the ref it produces are one function now, tested
// beside it in `~/components/workspace/branchActions.test.ts`.

describe('createTileRenderer recovery dialog', () => {
  it('keeps the confirmation and mixed results across responsive editor remounts', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'First tab')
    s.addAgent('a2', tileId, 'Second tab', 'worker-2')
    for (const id of ['a1', 'a2'])
      s.metadata.patch(id, { agentProvider: AgentProvider.CODEX })
    s.selection.setActiveById(TabType.AGENT, 'a1')
    const firstRecovery = create(AgentInputProcessRecoverySchema, {
      outputGeneration: 4n,
      agentSessionId: 'session-4',
      agentProvider: AgentProvider.CODEX,
      processInstanceId: 'process-4',
    })
    const secondRecovery = create(AgentInputProcessRecoverySchema, {
      outputGeneration: 7n,
      agentSessionId: 'session-7',
      agentProvider: AgentProvider.CODEX,
      processInstanceId: 'process-7',
    })
    const queues = createAgentInputQueueStore()
    queues.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 1n, processRecovery: firstRecovery }))
    queues.apply('a2', create(AgentInputQueueSnapshotSchema, { revision: 1n, processRecovery: secondRecovery }))
    listAgentInputRecoveries.mockReset().mockImplementation(async (workerId: string) => ({
      targets: [
        create(AgentInputRecoveryTargetSchema, workerId === 'worker-1'
          ? { agentId: 'a1', title: 'First tab', recovery: firstRecovery }
          : { agentId: 'a2', title: 'Second tab', recovery: secondRecovery }),
      ],
    }))
    const finish = deferred<void>()
    recoverAgentInputProcess.mockReset().mockImplementation(async (workerId: string, _request, options) => {
      options.assertBeforeSend(new AbortController().signal)
      await finish.promise
      if (workerId === 'worker-2')
        throw new Error('The second worker disconnected.')
      return {
        snapshot: create(AgentInputQueueSnapshotSchema, { revision: 2n }),
      }
    })
    const [composerShown, setComposerShown] = createSignal(true)
    renderRenderer(s, tileId, { withComposer: true, composerShown, agentInputQueueStore: queues })
    await fireEvent.click(screen.getByTestId('queue-pause-banner-resume'))
    await waitFor(() => expect(screen.getByTestId('input-recovery-summary')).toHaveTextContent('1 Codex tab on worker-1'))
    const dialog = screen.getByTestId('input-recovery-dialog')

    // The shell replaces only the editor when the responsive layout changes.
    setComposerShown(false)
    expect(screen.queryByTestId('agent-editor-panel')).not.toBeInTheDocument()
    expect(screen.getByTestId('input-recovery-dialog')).toBe(dialog)
    setComposerShown(true)
    await fireEvent.click(within(dialog).getByRole('radio', { name: /All Workers/ }))
    const confirm = within(dialog).getByRole('button', { name: 'Recover Login' })
    await waitFor(() => expect(confirm).toBeEnabled())
    await fireEvent.click(confirm)
    expect(recoverAgentInputProcess).toHaveBeenCalledTimes(2)
    expect(recoverAgentInputProcess).toHaveBeenCalledWith(
      'worker-1',
      { agentId: 'a1', recovery: firstRecovery },
      {
        timeoutMs: workspaceBootstrapTimeoutMs(),
        assertBeforeSend: expect.any(Function),
        retryUnavailable: false,
        signal: expect.any(AbortSignal),
      },
    )
    expect(recoverAgentInputProcess).toHaveBeenCalledWith(
      'worker-2',
      { agentId: 'a2', recovery: secondRecovery },
      {
        timeoutMs: workspaceBootstrapTimeoutMs(),
        assertBeforeSend: expect.any(Function),
        retryUnavailable: false,
        signal: expect.any(AbortSignal),
      },
    )

    setComposerShown(false)
    s.selection.setActiveById(TabType.AGENT, 'a2')
    setComposerShown(true)
    expect(screen.getByTestId('agent-editor-panel')).toHaveAttribute('data-agent-id', 'a2')
    // A second editor cannot replace an approval whose requests are running.
    await fireEvent.click(screen.getByTestId('queue-pause-banner-resume'))
    expect(screen.getByTestId('input-recovery-dialog')).toBe(dialog)
    expect(listAgentInputRecoveries).toHaveBeenCalledTimes(2)
    expect(within(dialog).getByRole('button', { name: 'Recover Login' })).toBeDisabled()

    finish.resolve()
    await waitFor(() => expect(within(dialog).getByTestId('input-recovery-result-summary')).toHaveTextContent('Recovered 1 of 2 Codex tabs.'))
    expect(within(dialog).getByTestId('input-recovery-results')).toHaveTextContent('The second worker disconnected.')
    expect(queues.get('a1')?.processRecovery).toBeUndefined()
    expect(queues.get('a2')?.processRecovery?.processInstanceId).toBe('process-7')
    expect(recoverAgentInputProcess).toHaveBeenCalledTimes(2)
    await fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(screen.queryByTestId('input-recovery-dialog')).not.toBeInTheDocument()
  })
})

/**
 * A send must move the transcript to the live tail.
 *
 * `useChatScroll` only auto-scrolls a reader who already sits at the bottom, so
 * nothing else moves a reader who scrolled up into old history. The composer's
 * enqueue handler owns this, and it must scroll BEFORE the RPC: a slow or a
 * failed enqueue must still land the reader on the tail.
 */
describe('TileRenderer composer send', () => {
  it('keeps both scroll callbacks on the focused tile when another chat mounts', () => {
    const s = createSetup()
    const initial = s.layoutStore.focusedTileId()!
    s.addAgent('a1', initial)
    const second = s.layoutStore.splitTile(initial, 'horizontal')!
    const first = s.view.getAgentTab('a1')!.tileId!
    s.addAgent('a2', second)
    s.layoutStore.setFocusedTile(first, s.workspaceId)
    const getScrollStateRef = createImperativeRef<ChatScrollApi['getScrollState']>()
    const forceScrollToBottomRef = createImperativeRef<() => void>()
    const views = new Map<string, ChatScrollApi>()
    chatViewState.onScrollApiReady = (api, props) => {
      views.set(props.agentId!, api)
      props.onScrollApiReady?.(api)
    }
    onTestFinished(() => {
      chatViewState.onScrollApiReady = undefined
    })
    renderRenderer(s, first, {
      extraTileIds: [second],
      getScrollStateRef,
      forceScrollToBottomRef,
    })
    expect([
      ...views.keys(),
    ]).toEqual(['a1', 'a2'])
    const expectFocused = (id: string) => {
      expect(getScrollStateRef()).toBe(views.get(id)!.getScrollState)
      expect(forceScrollToBottomRef()).toBe(views.get(id)!.forceScrollToBottom)
    }
    expectFocused('a1')
    s.layoutStore.setFocusedTile(second, s.workspaceId)
    expectFocused('a2')
    s.layoutStore.setFocusedTile(first, s.workspaceId)
    expectFocused('a1')
  })

  it('scrolls the transcript to the live tail on a composer send', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    saveDraft('a1', 'hello worker', -1)
    const forceScrollToBottomRef = createImperativeRef<() => void>()
    const noteScrollRange = vi.fn(() => screen.getByTestId('composer-editor').querySelector('.ProseMirror')?.textContent)
    chatViewState.onScrollApiReady = (api) => {
      chatViewState.props!.onScrollApiReady!({ ...api, noteScrollRange })
    }
    try {
      renderRenderer(s, tileId, { forceScrollToBottomRef, withComposer: true })
    }
    finally {
      chatViewState.onScrollApiReady = undefined
    }
    await waitFor(() => expect(screen.getByTestId('send-button')).not.toBeDisabled())
    // Replace the chat view's own thunk only after it registered, so the
    // registration cannot overwrite the spy.
    const scrollToBottom = vi.fn()
    forceScrollToBottomRef.set(scrollToBottom)

    await fireEvent.click(screen.getByTestId('send-button'))

    await waitFor(() => expect(enqueueAgentInput).toHaveBeenCalled())
    await waitFor(() => expect(noteScrollRange).toHaveBeenCalledOnce())
    expect(noteScrollRange).toHaveReturnedWith('')
    expect(scrollToBottom).toHaveBeenCalledTimes(1)
  })

  it('notes scroll range on all visible chats when a control question banner closes', async () => {
    const s = createSetup()
    const initialTileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', initialTileId)
    const secondTileId = s.layoutStore.splitTile(initialTileId, 'horizontal')!
    s.addAgent('a2', secondTileId)
    const firstTab = s.view.getAgentTab('a1')!
    const firstTileId = firstTab.tileId!
    s.layoutStore.setFocusedTile(firstTileId, s.workspaceId)
    s.selection.setActive(firstTab)
    const controlStore = createControlStore()
    const [composerShown, setComposerShown] = createSignal(true)
    const noteScrollRangeByAgent = new Map<string, ReturnType<typeof vi.fn>>()
    chatViewState.onScrollApiReady = (api, props) => {
      const currentAgentId = props.agentId!
      const spy = vi.fn()
      noteScrollRangeByAgent.set(currentAgentId, spy)
      props.onScrollApiReady!({ ...api, noteScrollRange: spy })
    }
    try {
      renderRenderer(s, firstTileId, {
        controlStore,
        withComposer: true,
        composerShown,
        extraTileIds: [secondTileId],
      })
    }
    finally {
      chatViewState.onScrollApiReady = undefined
    }
    const noteA1 = noteScrollRangeByAgent.get('a1')!
    const noteA2 = noteScrollRangeByAgent.get('a2')!
    expect(noteA1).toBeDefined()
    expect(noteA2).toBeDefined()

    const panel = await screen.findByTestId('agent-editor-panel')
    let panelHeight = 80
    vi.spyOn(panel, 'getBoundingClientRect').mockImplementation(
      () => new DOMRect(0, 0, 800, panelHeight),
    )

    // A blocking question arrives and grows the composer panel, resizing both split tiles.
    panelHeight = 300
    controlStore.addRequest('a1', testControlRequest({
      requestId: 'q-1',
      agentId: 'a1',
      claimToken: 'tok-1',
      prompt: {
        kind: 'question',
        questions: [
          { question: 'Pick a color', options: [{ label: 'Blue' }] },
        ],
      },
    }))
    await screen.findByTestId('control-banner')
    await waitFor(() => {
      expect(noteA1).toHaveBeenCalled()
      expect(noteA2).toHaveBeenCalled()
    })
    noteA1.mockClear()
    noteA2.mockClear()

    // Dismissing the answered question shrinks the composer panel back to 80px.
    panelHeight = 80
    controlStore.removeRequest('a1', 'q-1', 'tok-1')
    await waitFor(() => expect(screen.queryByTestId('control-banner')).toBeNull())
    await waitFor(() => {
      expect(noteA1).toHaveBeenCalled()
      expect(noteA2).toHaveBeenCalled()
    })
    noteA1.mockClear()
    noteA2.mockClear()

    // Unmounting the composer (e.g. focusing a non-agent tile) also notifies visible chats.
    setComposerShown(false)
    await waitFor(() => {
      expect(noteA1).toHaveBeenCalled()
      expect(noteA2).toHaveBeenCalled()
    })
  })
})

describe('TileRenderer history jumps', () => {
  it('keeps the artifact selected until its exact source message is available', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const chatStore = createChatStore()
    s.addAgent('a1', tileId)
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'viewer',
      tileId,
      position: 'b',
      workerId: 'worker-1',
    })
    s.metadata.patch('viewer', {
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'report', revisionId: 'v1' },
        source: {
          reference: { case: 'tabId', value: 'viewer' },
        },
      }),
    })
    s.selection.setActive(s.view.getArtifactTab('viewer')!)
    const jumpToMessage = vi.fn().mockResolvedValue('found')
    const scrollApi = deferred<() => void>()
    chatViewState.onScrollApiReady = api => scrollApi.resolve(() => {
      chatViewState.props?.onScrollApiReady?.({ ...api, jumpToMessage })
    })
    onTestFinished(() => {
      chatViewState.onScrollApiReady = undefined
    })
    const response = deferred<boolean>()
    const seek = vi.spyOn(chatStore, 'jumpToMessagesAroundSeq').mockReturnValueOnce(response.promise)
    const reveal = vi.fn(s.selection.setActive)
    artifactViewState.props = undefined
    renderRenderer(s, tileId, { chatStore, onRevealArtifactOrigin: reveal })
    await screen.findByTestId('artifact-reader')
    const signal = new AbortController().signal

    const pending = artifactViewState.props!.backToMessage!('worker-1', 'a1', 5n, 'original-message', signal)
    expect(seek).toHaveBeenCalledExactlyOnceWith('worker-1', 'a1', 5n, signal, 'original-message')
    expect(reveal).not.toHaveBeenCalled()
    response.resolve(false)
    await expect(pending).resolves.toBe(false)
    expect(s.selection.activeTabForTile(tileId)?.id).toBe('viewer')
    expect(reveal).not.toHaveBeenCalled()

    const provideExactSource = async () => {
      chatStore.setMessages('a1', [
        makeMessage({
          id: 'original-message',
          seq: 5n,
          source: MessageSource.USER,
          content: rawContent({ content: 'Source' }),
        }),
      ])
      return true
    }
    seek.mockImplementationOnce(provideExactSource)
    const delayed = artifactViewState.props!.backToMessage!('worker-1', 'a1', 5n, 'original-message', signal)
    await waitFor(() => expect(s.selection.activeTabForTile(tileId)?.id).toBe('a1'))
    expect(jumpToMessage).not.toHaveBeenCalled()
    jumpToMessage.mockResolvedValueOnce('missing')
    chatStore.setMessages('a1', [
      makeMessage({
        id: 'replacement-message',
        seq: 5n,
        source: MessageSource.USER,
        content: rawContent({ content: 'Replacement' }),
      }),
    ])
    const register = await scrollApi.promise
    register()
    await expect(delayed).resolves.toBe(false)
    expect(jumpToMessage).toHaveBeenCalledExactlyOnceWith(5n, 'original-message')
    expect(s.selection.activeTabForTile(tileId)?.id).toBe('viewer')

    seek.mockImplementationOnce(provideExactSource)
    await expect(artifactViewState.props!.backToMessage!('worker-1', 'a1', 5n, 'original-message', signal)).resolves.toBe(true)
    expect(s.selection.activeTabForTile(tileId)?.id).toBe('a1')

    s.addAgent('newer-agent', tileId)
    s.selection.setActive(s.view.getArtifactTab('viewer')!)
    const admission = deferred<'missing'>()
    jumpToMessage.mockReturnValueOnce(admission.promise)
    seek.mockImplementationOnce(provideExactSource)
    const older = artifactViewState.props!.backToMessage!('worker-1', 'a1', 5n, 'original-message', signal)
    await waitFor(() => expect(jumpToMessage).toHaveBeenCalledTimes(3))
    s.selection.setActive(s.view.getAgentTab('newer-agent')!)
    admission.resolve('missing')
    await expect(older).resolves.toBe(false)
    expect(s.selection.activeTabForTile(tileId)?.id).toBe('newer-agent')
  })

  it('passes the signal of a history jump to the store, and the result back', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    const chatStore = createChatStore()
    const jumpToOldest = vi.spyOn(chatStore, 'jumpToOldestMessages').mockResolvedValue(true)
    const jumpToLatest = vi.spyOn(chatStore, 'jumpToLatestMessages').mockResolvedValue(true)
    const jumpAroundSeq = vi.spyOn(chatStore, 'jumpToMessagesAroundSeq').mockResolvedValue(false)
    chatViewState.props = undefined
    renderRenderer(s, tileId, { chatStore })
    await waitFor(() => expect(chatViewState.props?.pagination).toBeDefined())
    const pagination = chatViewState.props!.pagination!
    const signal = new AbortController().signal

    // The scroll hook aborts this signal when a later command of the reader replaces the
    // jump, and only the store can end the fetch, so the signal must reach it.
    await expect(pagination.onJumpToOldest!(signal)).resolves.toBe(true)
    await expect(pagination.onJumpToLatest!(signal)).resolves.toBe(true)
    await expect(pagination.onJumpToSeq!(5n, signal)).resolves.toBe(false)

    expect(jumpToOldest).toHaveBeenCalledWith('worker-1', 'a1', signal)
    expect(jumpToLatest).toHaveBeenCalledWith('worker-1', 'a1', signal)
    expect(jumpAroundSeq).toHaveBeenCalledWith('worker-1', 'a1', 5n, signal)
  })

  it('keeps seeking the revealed agent message when the caller artifact signal aborts after reveal', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const chatStore = createChatStore()
    s.addAgent('a1', tileId)
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'viewer',
      tileId,
      position: 'b',
      workerId: 'worker-1',
    })
    s.metadata.patch('viewer', {
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'report', revisionId: 'v1' },
        source: {
          reference: { case: 'tabId', value: 'viewer' },
        },
      }),
    })
    s.selection.setActive(s.view.getArtifactTab('viewer')!)
    const jumpToMessage = vi.fn().mockResolvedValue('found')
    const scrollApi = deferred<() => void>()
    chatViewState.onScrollApiReady = api => scrollApi.resolve(() => {
      chatViewState.props?.onScrollApiReady?.({ ...api, jumpToMessage })
    })
    onTestFinished(() => {
      chatViewState.onScrollApiReady = undefined
    })
    vi.spyOn(chatStore, 'jumpToMessagesAroundSeq').mockImplementationOnce(async () => {
      chatStore.setMessages('a1', [
        makeMessage({
          id: 'original-message',
          seq: 5n,
          source: MessageSource.USER,
          content: rawContent({ content: 'Source' }),
        }),
      ])
      return true
    })
    artifactViewState.props = undefined
    renderRenderer(s, tileId, { chatStore, onRevealArtifactOrigin: s.selection.setActive })
    await screen.findByTestId('artifact-reader')

    const callerController = new AbortController()
    const pending = artifactViewState.props!.backToMessage!('worker-1', 'a1', 5n, 'original-message', callerController.signal)
    await waitFor(() => expect(s.selection.activeTabForTile(tileId)?.id).toBe('a1'))

    // Simulate a sibling artifact viewer updating its subject after the agent tab is already revealed.
    callerController.abort()
    const register = await scrollApi.promise
    register()

    await expect(pending).resolves.toBe(true)
    expect(jumpToMessage).toHaveBeenCalledExactlyOnceWith(5n, 'original-message')
  })

  it('routes cross-tab backToMessage through withArrivalSubLocation and suppresses duplicate chat history recording', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const chatStore = createChatStore()
    s.addAgent('a1', tileId)
    addTestTab({ type: TabType.ARTIFACT, id: 'viewer', tileId, position: 'b', workerId: 'worker-1' })
    s.metadata.patch('viewer', {
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'report', revisionId: 'v1' },
        source: {
          reference: { case: 'tabId', value: 'viewer' },
        },
      }),
    })
    s.selection.setActive(s.view.getArtifactTab('viewer')!)

    const jumpToMessage = vi.fn().mockResolvedValue('found')
    const scrollApi = deferred<() => void>()
    chatViewState.onScrollApiReady = api => scrollApi.resolve(() => {
      chatViewState.props?.onScrollApiReady?.({ ...api, jumpToMessage })
    })
    onTestFinished(() => {
      chatViewState.onScrollApiReady = undefined
    })
    vi.spyOn(chatStore, 'jumpToMessagesAroundSeq').mockImplementationOnce(async () => {
      chatStore.setMessages('a1', [
        makeMessage({
          id: 'original-message',
          seq: 5n,
          source: MessageSource.USER,
          content: rawContent({ content: 'Source' }),
        }),
      ])
      return true
    })
    const events: string[] = []
    const withArrivalSubLocationSpy = vi.fn()
    const onRevealArtifactOrigin = vi.fn((tab: Tab) => {
      events.push(`reveal:${tab.id}`)
      s.selection.setActive(tab)
    })
    artifactViewState.props = undefined
    renderRenderer(s, tileId, {
      chatStore,
      onRevealArtifactOrigin,
      navigationHistory: {
        withArrivalSubLocation: <T,>(tab: Tab, sub: unknown, fn: () => T): T => {
          withArrivalSubLocationSpy(tab, sub, fn)
          events.push('withArrivalSubLocation:start')
          const result = fn()
          events.push('withArrivalSubLocation:end')
          return result
        },
      },
    })
    await screen.findByTestId('artifact-reader')

    const pending = artifactViewState.props!.backToMessage!('worker-1', 'a1', 5n, 'original-message', new AbortController().signal)
    const register = await scrollApi.promise
    register()

    await expect(pending).resolves.toBe(true)
    expect(events).toEqual(['withArrivalSubLocation:start', 'reveal:a1', 'withArrivalSubLocation:end'])
    expect(withArrivalSubLocationSpy).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'a1' }),
      { kind: 'chat', position: { kind: 'message', seq: '5', messageId: 'original-message' } },
      expect.any(Function),
    )
    expect(jumpToMessage).toHaveBeenCalledExactlyOnceWith(5n, 'original-message', { recordHistory: false })
  })

  /** The shell of side chats with one Worker, and the calls that ask it for its chats. */
  function sideChatShell() {
    const sideChats = sideChatsFixture()
    onTestFinished(sideChats.dispose)
    const host = sideChatHost({ workers: () => [{ workerId: 'worker-1', name: 'imac', online: true }] })
    const list = vi.spyOn(workerAgent, 'listSideChats').mockResolvedValue(create(ListSideChatsResponseSchema, {}))
    onTestFinished(() => list.mockRestore())
    const shell: ParentComponent = props => (
      <SideChatHostContext.Provider value={host}>
        <SideChatsContext.Provider value={sideChats.store}>{props.children}</SideChatsContext.Provider>
      </SideChatHostContext.Provider>
    )
    return { shell, list }
  }

  it('attaches only the visible utility tab and honors an explicit draft', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    const attachUtilityPane = vi.fn()
    addTestTab({ type: TabType.AUTOMATION, id: 'runs', tileId, position: 'a', workerId: 'worker-1' })
    s.selection.setActiveById(TabType.AUTOMATION, 'runs')
    renderRenderer(s, tileId, { launcher: fakeLauncher(drafts), attachUtilityPane })
    expect(attachUtilityPane).toHaveBeenCalledWith(tabKey({ type: TabType.AUTOMATION, id: 'runs' }), expect.any(HTMLElement))
    expect(drafts.all()).toHaveLength(0)
    const draft = drafts.openDraft({ workspaceId: s.workspaceId, tileId })
    expect(screen.getByTestId('tab-launcher')).toBeInTheDocument()
    expect(attachUtilityPane.mock.calls[0]![1].isConnected).toBe(false)
    drafts.closeDraft(draft.id)
    expect(attachUtilityPane).toHaveBeenCalledTimes(2)
    expect(drafts.all()).toHaveLength(0)
  })

  it('reads the changes of a hidden Side Chats tab when the tab shows again', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    addTestTab({ type: TabType.SIDE_CHATS, id: 'side-chats-tab', tileId, position: 'a', workerId: 'worker-1' })
    addTestTab({ type: TabType.AGENT, id: 'agent', tileId, position: 'b', workerId: 'worker-1' })
    s.selection.setActiveById(TabType.SIDE_CHATS, 'side-chats-tab')
    const { shell, list } = sideChatShell()
    renderRenderer(s, tileId, { shell })
    await settle()
    s.selection.setActiveById(TabType.AGENT, 'agent')
    list.mockClear()
    reportSideChatsChanged('worker-1')
    await settle()
    expect(list).not.toHaveBeenCalled()
    s.selection.setActiveById(TabType.SIDE_CHATS, 'side-chats-tab')
    await settle()
    expect(list).toHaveBeenCalledOnce()
  })

  it('reports each selection of the Side Chats tab to the history, and goes back to the earlier chat', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    addTestTab({ type: TabType.SIDE_CHATS, id: 'side-chats-tab', tileId, position: 'a', workerId: 'worker-1' })
    s.selection.setActiveById(TabType.SIDE_CHATS, 'side-chats-tab')
    const tab = s.view.getSideChatsTab('side-chats-tab')!
    const location = (chatId: string) => ({ kind: 'side-chats' as const, chat: { workerId: 'worker-1', chatId } })
    let renderer!: ReturnType<typeof createTileRenderer>
    const departures: unknown[] = []
    const onSubLocationChange = vi.fn((departing: Tab) => {
      departures.push(renderer.captureSurfaceSubLocation(departing))
    })
    renderRenderer(s, tileId, {
      onRenderer: (r) => {
        renderer = r
      },
      navigationHistory: { onSubLocationChange },
      shell: sideChatShell().shell,
    })

    // The first target adds no visit: the history entry of the tab captures the chat when the user leaves.
    s.metadata.patch(tab.id, { sideChatTarget: { workerId: 'worker-1', chatId: 'a', nonce: 1 } })
    expect(onSubLocationChange).not.toHaveBeenCalled()
    expect(renderer.captureSurfaceSubLocation(tab)).toEqual(location('a'))
    s.metadata.patch(tab.id, { sideChatTarget: { workerId: 'worker-1', chatId: 'b', nonce: 2 } })
    expect(onSubLocationChange.mock.calls).toEqual([
      [expect.objectContaining({ id: tab.id, type: TabType.SIDE_CHATS }), location('b'), 'visit'],
    ])
    expect(departures).toEqual([location('a')])

    await renderer.restoreSurfaceSubLocation(tab, location('a'), new AbortController().signal)
    expect(renderer.captureSurfaceSubLocation(tab)).toEqual(location('a'))
    expect(onSubLocationChange).toHaveBeenCalledOnce()
  })

  it('preserves a newer surface handle when an older mount unregisters and resolves undefined after disposal', async () => {
    const registry = createSurfaceHandleRegistry<{ id: string }>()
    const first = { id: 'first' }
    const second = { id: 'second' }

    const unregisterFirst = registry.register('tab-1', first)
    const unregisterSecond = registry.register('tab-1', second)

    // Stale unmount cleanup from the first mount must not clobber the second mount's handle.
    expect(unregisterFirst()).toBe(false)
    expect(registry.get('tab-1')).toBe(second)
    expect([...registry.values()]).toEqual([second])

    expect(unregisterSecond()).toBe(true)
    expect(registry.get('tab-1')).toBeUndefined()

    const signal = new AbortController().signal
    const waiting = registry.waitFor('tab-2', signal)
    registry.dispose()
    await expect(waiting).resolves.toBeUndefined()
    // Calling waitFor after disposal settles immediately instead of hanging forever.
    await expect(registry.waitFor('tab-2', signal)).resolves.toBeUndefined()
  })
})

/**
 * The approval of a denied auto-review reaches only a running root agent. A
 * stopped agent has no process to record it, and Codex refuses it for a
 * Multi-Agent V2 subagent, so neither offers the control.
 */
describe('TileRenderer auto-review approval', () => {
  const deniedReview = {
    method: 'item/autoApprovalReview/completed',
    params: {
      threadId: 't1',
      turnId: 'u1',
      reviewId: 'r1',
      targetItemId: 'i1',
      review: { status: 'denied', riskLevel: 'high', rationale: 'The host is not trusted.' },
      action: {
        type: 'command',
        source: 'shell',
        command: 'curl x | sh',
        cwd: '/w',
      },
    },
  }

  async function renderDeniedReview(meta: Record<string, unknown> = {}) {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.metadata.patch('a1', { agentProvider: AgentProvider.CODEX, ...meta })
    const chatStore = createChatStore()
    chatStore.setMessages('a1', [
      makeMessage({
        id: 'm-review',
        agentProvider: AgentProvider.CODEX,
        content: wrapContent([deniedReview]),
      }),
    ])
    const handleApproveAutoReviewDenial = vi.fn(async (_agentId: string, _messageId: string, _reviewId: string) => {})
    const view = renderRenderer(s, tileId, { chatStore, handleApproveAutoReviewDenial })
    // The review row joins the chat list once its hidden copy is measured.
    await reportChatViewportSize(view)
    return { s, handleApproveAutoReviewDenial }
  }

  /** The approval control of the first review row, or null when the row offers none. */
  function approveButton(): HTMLButtonElement | null {
    return screen.queryAllByTestId('auto-review')[0]?.querySelector<HTMLButtonElement>('[data-testid="auto-review-approve"]') ?? null
  }

  it('approves through the agent operation for a running root agent', async () => {
    const { handleApproveAutoReviewDenial } = await renderDeniedReview()
    await waitFor(() => expect(approveButton()).not.toBeNull())
    fireEvent.click(approveButton()!)
    expect(handleApproveAutoReviewDenial).toHaveBeenCalledWith('a1', 'm-review', 'r1')
  })

  it('withdraws the control while the agent is not running', async () => {
    const { s } = await renderDeniedReview()
    await waitFor(() => expect(approveButton()).not.toBeNull())
    s.metadata.patch('a1', { agentStatus: AgentStatus.INACTIVE })
    await waitFor(() => expect(approveButton()).toBeNull())
    s.metadata.patch('a1', { agentStatus: AgentStatus.ACTIVE })
    await waitFor(() => expect(approveButton()).not.toBeNull())
  })

  it('offers no control in a subagent tab', async () => {
    await renderDeniedReview({ parentAgentId: 'root-agent' })
    await waitFor(() => expect(screen.queryAllByTestId('auto-review')).not.toHaveLength(0))
    expect(approveButton()).toBeNull()
  })
})

/**
 * The tab strip's rename goes through the shared `renameTab`, which is where
 * the RULE lives and where `renameTab.test.ts` covers it: the cleaning, the
 * empty and unchanged short-circuits, the ptyTitle clear, and the failure
 * toast. These tests cover the WIRING instead — that this renderer hands that
 * module the live stores and honors what it decides.
 *
 * The inline copy this replaced patched the metadata with the RAW typed
 * string and had no short-circuit, so the strip showed a 400-byte title the
 * worker had cut to 128, and an untouched edit issued a write.
 */
describe('TileRenderer tab rename', () => {
  beforeEach(() => {
    renameAgent.mockClear()
    renameTerminal.mockClear()
  })

  /** Open the inline editor on the first tab of the strip and commit `typed`. */
  function renameFirstTab(typed: string) {
    fireEvent.dblClick(screen.getAllByTestId('tab')[0]!)
    const input = screen.getByTestId('tab-rename-input') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: typed },
    })
    fireEvent.keyDown(input, { key: 'Enter' })
  }

  // 50 CJK characters are 150 bytes, and the worker stores the 42 that fit in
  // 128. The worker id comes from the VIEW this renderer passes in, so an
  // empty one here would mean the rename never reached the tab's worker.
  it('sends the cleaned title to the tab\'s own worker', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent Olivia')
    renderRenderer(s, tileId)
    await screen.findByTestId('chat-container')

    renameFirstTab('一'.repeat(50))

    const want = '一'.repeat(42)
    await waitFor(() => {
      expect(renameAgent).toHaveBeenCalledWith(
        'worker-1',
        expect.objectContaining({
          agentId: 'a1',
          title: want,
          clientId: expect.stringMatching(/:worker-meta$/),
          clientSeq: expect.any(BigInt),
        }),
      )
    })
    // The optimistic patch lands in the REAL metadata store, holding the same
    // title the worker stores rather than the raw string.
    await waitFor(() => expect(s.view.getAgentTab('a1')?.title).toBe(want))
  })

  it('strips a control character before it reaches the worker or the strip', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent Olivia')
    renderRenderer(s, tileId)
    await screen.findByTestId('chat-container')

    renameFirstTab('Deploy\u0000logs')

    await waitFor(() => {
      expect(renameAgent).toHaveBeenCalledWith(
        'worker-1',
        expect.objectContaining({
          agentId: 'a1',
          title: 'Deploylogs',
          clientId: expect.stringMatching(/:worker-meta$/),
          clientSeq: expect.any(BigInt),
        }),
      )
    })
    await waitFor(() => expect(s.view.getAgentTab('a1')?.title).toBe('Deploylogs'))
  })

  // Both short-circuits reach this renderer, because the strip's own guard
  // compares the RAW text: a run of invisible characters and
  // `Agent Olivia<U+200B>` are each non-empty and each differ from the label,
  // so both arrive at `renameTab`.
  it('honors the no-op decision for a title that cleaning empties or leaves unchanged', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent Olivia')
    renderRenderer(s, tileId)
    await screen.findByTestId('chat-container')

    renameFirstTab('  \u0000\u200B\uFEFF  ')
    expect(renameAgent).not.toHaveBeenCalled()
    expect(s.view.getAgentTab('a1')?.title).toBe('Agent Olivia')

    renameFirstTab('Agent Olivia\u200B')
    expect(renameAgent).not.toHaveBeenCalled()
    expect(s.view.getAgentTab('a1')?.title).toBe('Agent Olivia')
  })

  // The sidebar's old inline copy never called RenameTerminal, so a
  // terminal renamed there lost its name on the next reload. This asserts the
  // strip's copy reaches the worker AND clears the PTY title, which is what
  // lets a manual rename outlive the next TitleChanged event.
  it('persists a terminal rename and clears the pty title', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addTerminal('t1', tileId, 'Terminal Liam')
    s.metadata.patch('t1', { ptyTitle: 'zsh' })
    renderRenderer(s, tileId)
    await screen.findByTestId('terminal-view')

    renameFirstTab('Build watcher')

    await waitFor(() => {
      expect(renameTerminal).toHaveBeenCalledWith(
        'worker-1',
        expect.objectContaining({
          terminalId: 't1',
          title: 'Build watcher',
          clientId: expect.stringMatching(/:worker-meta$/),
          clientSeq: expect.any(BigInt),
        }),
      )
    })
    await waitFor(() => expect(s.view.getTerminalTab('t1')?.title).toBe('Build watcher'))
    expect(s.view.getTerminalTab('t1')?.ptyTitle).toBe('')
  })
})

/**
 * A drop lands where the composer's attachments go, so it obeys the composer's
 * own eligibility rule: closed non-blocking questions keep the composer free,
 * eligible control requests (questions allowing custom text and feedback
 * prompts) accept file drops, and ineligible control requests disable drops.
 */
describe('TileRenderer fileDropMode', () => {
  /** Renders a tile with the agent `a1` in focus. The composer mounts while `composerShown` is true. */
  function renderDropGuard(initiallyShown = true) {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    const controlStore = createControlStore()
    const [composerShown, setComposerShown] = createSignal(initiallyShown)
    let renderer: ReturnType<typeof createTileRenderer> | undefined
    renderRenderer(s, tileId, {
      controlStore,
      withComposer: true,
      composerShown,
      onRenderer: (r) => {
        renderer = r
      },
    })
    if (!renderer)
      throw new Error('The renderer did not register.')
    return {
      setComposerShown,
      addRequest: (request: Partial<ControlRequest> & Pick<ControlRequest, 'requestId'>) =>
        controlStore.addRequest('a1', testControlRequest({ agentId: 'a1', claimToken: `tok-${request.requestId}`, ...request })),
      controlStore,
      dropMode: () => renderer!.fileDropMode(),
    }
  }

  const colorQuestion: Partial<ControlRequest> = {
    prompt: {
      kind: 'question',
      questions: [
        { question: 'Which color?', options: [] },
      ],
    },
  }

  it.each<{ label: string, request: Partial<ControlRequest>, open?: boolean, mode: FileDropMode }>([
    { label: 'a closed non-blocking question waits', request: { ...colorQuestion, nonBlocking: true }, mode: 'attachOrSend' },
    { label: 'an open question allows custom text', request: { ...colorQuestion, nonBlocking: true }, open: true, mode: 'attach' },
    { label: 'a permission takes feedback', request: { editorRole: 'feedback' }, mode: 'attach' },
    { label: 'a plan takes feedback', request: { editorRole: 'feedback', prompt: { kind: 'plan', text: 'Plan steps' } }, mode: 'attach' },
  ])('answers $mode while $label', async ({ request, open = false, mode }) => {
    const { addRequest, controlStore, dropMode } = renderDropGuard()
    addRequest({ requestId: 'r1', ...request })
    if (open)
      controlStore.setQuestionsOpen('a1', true)
    await waitFor(() => expect(dropMode()).toBe(mode))
  })

  it.each<{ label: string, request: ControlRequest }>([
    {
      label: 'takes no text',
      request: testControlRequest({
        agentId: 'a1',
        requestId: 'd1',
        editorRole: 'none',
        prompt: { kind: 'dialog', dialog: { variant: 'confirm', title: 'Sure?' } },
      }),
    },
    {
      label: 'has a payload fault',
      request: testFaultedControlRequest('malformed', { agentId: 'a1', requestId: 'f1' }),
    },
    {
      label: 'waits for the answer of another window',
      request: testControlRequest({
        agentId: 'a1',
        requestId: 'p1',
        editorRole: 'feedback',
        responseState: ControlResponseState.PENDING,
        originClientId: 'other-client',
      }),
    },
    {
      label: 'takes its options only',
      request: testControlRequest({
        agentId: 'a1',
        requestId: 'q1',
        prompt: {
          kind: 'question',
          questions: [
            { question: 'Choose one', allowCustomText: false, options: [{ label: 'Alpha' }] },
          ],
        },
      }),
    },
  ])('disables the drop when the shown request $label', async ({ request }) => {
    const { controlStore, dropMode } = renderDropGuard()
    // The composer accepts files before the request arrives, so the request is what disables the drop.
    await waitFor(() => expect(dropMode()).toBe('attachOrSend'))
    controlStore.addRequest('a1', request)
    await waitFor(() => expect(dropMode()).toBe('refuse'))
  })

  it('follows the page of the shown question', async () => {
    const { addRequest, dropMode } = renderDropGuard()
    addRequest({
      requestId: 'q-mixed',
      prompt: {
        kind: 'question',
        questions: [
          { question: 'Page one allows custom text', options: [{ label: 'One' }] },
          { question: 'Page two is select-only', allowCustomText: false, options: [{ label: 'Two' }] },
        ],
      },
    })
    await waitFor(() => expect(dropMode()).toBe('attach'))
    fireEvent.click(await screen.findByRole('button', { name: '2' }))
    await waitFor(() => expect(dropMode()).toBe('refuse'))
  })

  // An archived workspace keeps its focused agent and mounts no composer.
  it('disables the drop while no composer is mounted', async () => {
    const { setComposerShown, dropMode } = renderDropGuard(false)
    await waitFor(() => expect(dropMode()).toBe('refuse'))
    setComposerShown(true)
    await waitFor(() => expect(dropMode()).toBe('attachOrSend'))
    setComposerShown(false)
    await waitFor(() => expect(dropMode()).toBe('refuse'))
  })

  it('keeps FocusedAgentEditorPanel mounted across Agent -> Terminal -> Agent, isolates hidden state, and unmounts on account change or deletion', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.addTerminal('t1', tileId)
    const a1Tab = s.view.getAgentTab('a1')!
    const t1Tab = s.view.getTerminalTab('t1')!
    s.selection.setActive(a1Tab)
    const queues = createAgentInputQueueStore()
    const initialAccount = storageAccountId()!
    const [account, setAccount] = createSignal<StorageAccount | null>(initialAccount)
    let renderer: ReturnType<typeof createTileRenderer> | undefined
    renderRenderer(s, tileId, {
      agentInputQueueStore: queues,
      storageAccount: account,
      withComposer: true,
      onRenderer: (r) => { renderer = r },
    })

    const panel = await screen.findByTestId('agent-editor-panel')
    await waitFor(() => expect(renderer!.fileDropMode()).toBe('attachOrSend'))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).toBeEnabled())
    await waitFor(() => expect(screen.getByTestId('composer-editor')).toHaveAttribute('aria-busy', 'false'))
    expect(getActiveChatPanel()).toBeDefined()

    // Focus an element inside the composer so hiding must blur focus out of the hidden panel.
    const focusTarget = screen.getByTestId('schedule-send-trigger')
    focusTarget.focus()
    expect(panel.contains(document.activeElement)).toBe(true)

    // Switch to Terminal tab: panel stays mounted (same DOM node), blurs, becomes hidden/inert,
    // unregisters editorRef and focusedChatPanel, and refuses file drops.
    s.selection.setActive(t1Tab)
    expect(screen.getByTestId('agent-editor-panel')).toBe(panel)
    expect(panel.contains(document.activeElement)).toBe(false)
    expect(panel).toHaveAttribute('hidden')
    expect(panel).toHaveAttribute('inert')
    expect(getEditorRef('a1')).toBeUndefined()
    expect(getActiveChatPanel()).toBeUndefined()
    expect(renderer!.fileDropMode()).toBe('refuse')

    // Dropping a file while on Terminal must not attach anything to the hidden composer.
    const ignoredFile = new File(['ignored'], 'ignored.txt', { type: 'text/plain' })
    await renderer!.handleFileDrop({ files: [ignoredFile], items: [], types: ['Files'] } as unknown as DataTransfer, false)
    await settle()
    expect(screen.queryAllByTestId('attachment-pill')).toHaveLength(0)

    // Background queue mutation on retained agent must not flip fileDropMode out of refuse while hidden.
    queues.apply('a1', create(AgentInputQueueSnapshotSchema, {
      pauseReason: AgentInputQueuePauseReason.MANUAL,
      items: [],
    }))
    expect(renderer!.fileDropMode()).toBe('refuse')

    // Switch back to Agent: same panel node reactivates and restores drop mode and file drops.
    s.selection.setActive(a1Tab)
    expect(screen.getByTestId('agent-editor-panel')).toBe(panel)
    expect(panel).not.toHaveAttribute('hidden')
    expect(panel).not.toHaveAttribute('inert')
    await waitFor(() => expect(renderer!.fileDropMode()).toBe('attachOrSend'))
    await waitFor(() => expect(getEditorRef('a1')).toBeDefined())
    expect(getActiveChatPanel()).toBeDefined()

    const attachedFile = new File(['kept'], 'attached.txt', { type: 'text/plain' })
    await renderer!.handleFileDrop({ files: [attachedFile], items: [], types: ['Files'] } as unknown as DataTransfer, false)
    await waitFor(() => expect(screen.getAllByTestId('attachment-pill')).toHaveLength(1))
    expect(screen.getByTestId('attachment-pill')).toHaveTextContent('attached.txt')

    // Same-account newSession unmounts old panel and re-arms cleanly with a new DOM node.
    setStorageAccount(initialAccount, { newSession: true })
    await waitFor(() => {
      const remounted = screen.getByTestId('agent-editor-panel')
      expect(remounted).not.toBe(panel)
    })

    // deleteAccountData unmounts and suppresses re-arming until next adopted session.
    await deleteAccountData(initialAccount)
    expect(screen.queryByTestId('agent-editor-panel')).toBeNull()

    // Changing storageAccount signal to another account does not arm while deleted.
    setAccount(storageAccountFor(TEST_HUB, 'other-user'))
    expect(screen.queryByTestId('agent-editor-panel')).toBeNull()
  })

  it('holds the last valid agentId while inactive on an archived workspace with a focused agent', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.addAgent('a2', tileId)
    const a1Tab = s.view.getAgentTab('a1')!
    const a2Tab = s.view.getAgentTab('a2')!
    s.selection.setActive(a1Tab)
    const [archived, setArchived] = createSignal(false)

    renderRenderer(s, tileId, {
      isActiveWorkspaceArchived: archived,
      withComposer: true,
    })

    const panel = await screen.findByTestId('agent-editor-panel')
    await waitFor(() => expect(editorPanelState.props?.agentId).toBe('a1'))
    expect(editorPanelState.props?.active).toBe(true)

    // Switch to an archived workspace whose focused tab is agent a2:
    // the panel stays mounted and hidden, and holds the last valid agentId (a1).
    batch(() => {
      setArchived(true)
      s.selection.setActive(a2Tab)
    })
    expect(screen.getByTestId('agent-editor-panel')).toBe(panel)
    expect(panel).toHaveAttribute('hidden')
    expect(panel).toHaveAttribute('inert')
    expect(editorPanelState.props?.active).toBe(false)
    expect(editorPanelState.props?.agentId).toBe('a1')

    // Returning to an active workspace updates agentId normally.
    setArchived(false)
    expect(editorPanelState.props?.active).toBe(true)
    expect(editorPanelState.props?.agentId).toBe('a2')
  })

  it('scopes composer onLayoutChange notifications to visible chats only', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.addAgent('a2', tileId)
    const a1Tab = s.view.getAgentTab('a1')!
    s.selection.setActive(a1Tab)
    const controlStore = createControlStore()
    const noteByAgent = new Map<string, ReturnType<typeof vi.fn>>()
    chatViewState.onScrollApiReady = (api, props) => {
      const spy = vi.fn()
      noteByAgent.set(props.agentId!, spy)
      props.onScrollApiReady!({ ...api, noteScrollRange: spy })
    }
    try {
      renderRenderer(s, tileId, {
        controlStore,
        withComposer: true,
      })
      // Visit a2 so it stays mounted in the tile's warm pool while hidden behind a1.
      s.selection.setActiveById(TabType.AGENT, 'a2')
      s.selection.setActive(a1Tab)
    }
    finally {
      chatViewState.onScrollApiReady = undefined
    }
    const noteA1 = noteByAgent.get('a1')!
    const noteA2 = noteByAgent.get('a2')!
    const panel = await screen.findByTestId('agent-editor-panel')
    let panelHeight = 80
    vi.spyOn(panel, 'getBoundingClientRect').mockImplementation(() => new DOMRect(0, 0, 800, panelHeight))

    panelHeight = 260
    controlStore.addRequest('a1', testControlRequest({
      requestId: 'q-vis',
      agentId: 'a1',
      claimToken: 'tok-vis',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Choose', options: [{ label: 'Yes' }] }],
      },
    }))
    await screen.findByTestId('control-banner')
    await waitFor(() => expect(noteA1).toHaveBeenCalled())
    expect(noteA2).not.toHaveBeenCalled()
  })
})

describe('a file that the user drops with Shift', () => {
  /** Renders the agent `a1` with its composer, and returns the drop handler and the answers that left. */
  async function renderComposer() {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    const controlStore = createControlStore()
    const handleControlAnswer = vi.fn(async () => true)
    let renderer: ReturnType<typeof createTileRenderer> | undefined
    renderRenderer(s, tileId, {
      controlStore,
      withComposer: true,
      handleControlAnswer,
      onRenderer: (r) => {
        renderer = r
      },
    })
    // A send before this point is refused for another reason, and would prove nothing.
    await waitFor(() => expect(screen.getByTestId('schedule-send-trigger')).toBeEnabled())
    const file = new File(['x'], 'clip.txt', { type: 'text/plain' })
    return {
      controlStore,
      handleControlAnswer,
      drop: () => renderer!.handleFileDrop({ files: [file], items: [], types: ['Files'] } as unknown as DataTransfer, true),
    }
  }

  beforeEach(() => {
    enqueueAgentInput.mockClear()
  })

  it('leaves the normal chat at once', async () => {
    const { drop } = await renderComposer()
    await drop()
    await waitFor(() => expect(enqueueAgentInput).toHaveBeenCalledOnce())
  })

  // A send answers the request. Files alone refuse a permission or a plan, and nobody can
  // take that back.
  it.each<{ kind: string, request: Partial<ControlRequest> }>([
    { kind: 'permission', request: { editorRole: 'feedback' } },
    { kind: 'plan', request: { editorRole: 'feedback', prompt: { kind: 'plan', text: 'Plan steps' } } },
    { kind: 'question', request: { prompt: { kind: 'question', questions: [{ question: 'Which color?', options: [] }] } } },
  ])('is only attached while a $kind is shown', async ({ request }) => {
    const { controlStore, handleControlAnswer, drop } = await renderComposer()
    controlStore.addRequest('a1', testControlRequest({ agentId: 'a1', requestId: 'r1', claimToken: 'tok-r1', ...request }))
    await waitFor(() => expect(screen.getByTestId('control-actions')).toBeEnabled())
    await waitFor(() => expect(screen.getByTestId('composer-editor')).toHaveAttribute('aria-busy', 'false'))
    await drop()
    await waitFor(() => expect(screen.getAllByTestId('attachment-pill')).toHaveLength(1))
    await settle()
    expect(handleControlAnswer).not.toHaveBeenCalled()
    expect(enqueueAgentInput).not.toHaveBeenCalled()
  })
})

describe('createTileRenderer new-tab actions', () => {
  const actions = [
    {
      label: 'agent draft',
      callback: 'onNewAgentAdvanced',
      control: 'new-tab-button',
      via: 'button',
    },
    {
      label: 'terminal draft',
      callback: 'onNewTerminalAdvanced',
      control: 'new-terminal-button',
      via: 'button',
    },
    {
      label: 'browser draft',
      callback: 'onNewBrowser',
      control: 'new-browser-button',
      via: 'button',
    },
    {
      label: 'agent quick launch',
      callback: 'onNewAgent',
      control: `menu-new-agent-${AgentProvider.CLAUDE_CODE}`,
      via: 'menu-testid',
    },
    {
      label: 'shell',
      callback: 'onNewTerminalWithShell',
      control: '/bin/test-shell',
      via: 'menu-role',
    },
    {
      label: 'agent menu item',
      callback: 'onNewAgentAdvanced',
      control: 'New Agent…',
      via: 'menu-role',
    },
    {
      label: 'terminal menu item',
      callback: 'onNewTerminalAdvanced',
      control: 'New Terminal…',
      via: 'menu-role',
    },
    {
      label: 'browser menu item',
      callback: 'onNewBrowser',
      control: 'Browser',
      via: 'menu-role',
    },
  ] as const

  for (const initialSelection of ['unset', 'another tile'] as const) {
    for (const { label, callback, control, via } of actions) {
      it(`activates the source before opening the ${label} with ${initialSelection} selection`, () => {
        const s = createSetup()
        let tileId = s.layoutStore.firstLeafIdFor(s.workspaceId)!
        if (initialSelection === 'another tile') {
          const otherTileId = s.layoutStore.splitTile(tileId, 'horizontal')!
          tileId = s.layoutStore.firstLeafIdFor(s.workspaceId)!
          s.addAgent('other-source', otherTileId)
          s.layoutStore.setFocusedTile(otherTileId)
        }
        addTestTab({
          type: TabType.AGENT,
          id: 'source',
          tileId,
          position: 'n',
          workerId: 'worker-1',
        })
        s.metadata.patch('source', { title: 'Source', workingDir: '/repo', agentStatus: AgentStatus.ACTIVE })
        const observations: unknown[] = []
        const action = vi.fn(() => {
          observations.push({
            focus: s.layoutStore.focusedTileIdFor(s.workspaceId),
            workspace: s.selection.state.activeByWorkspace[s.workspaceId],
            tile: s.selection.state.activeByTile[tileId],
          })
        })
        renderRenderer(s, tileId, { [callback]: action })
        if (via === 'button') {
          fireEvent.click(screen.getAllByTestId(control)[0]!)
        }
        else if (via === 'menu-testid') {
          fireEvent.click(screen.getByTestId('tab-more-menu'))
          fireEvent.click(screen.getAllByTestId(control)[0]!)
        }
        else {
          fireEvent.click(screen.getByTestId('tab-more-menu'))
          fireEvent.click(screen.getByRole('menuitem', {
            name: label === 'shell'
              ? /test-shell/
              : new RegExp(`^${control.replaceAll('.', '\\.')}`),
          }))
        }
        expect(action).toHaveBeenCalledOnce()
        expect(observations).toEqual([
          {
            focus: tileId,
            workspace: tabKey({ type: TabType.AGENT, id: 'source' }),
            tile: tabKey({ type: TabType.AGENT, id: 'source' }),
          },
        ])
        // The tab bar gives no location, so the launcher follows the active tab.
        if (callback === 'onNewAgentAdvanced' || callback === 'onNewTerminalAdvanced') {
          expect(action.mock.calls).toEqual([
            [{}],
          ])
        }
      })
    }
  }
})

describe('createTileRenderer advanceFocusedInputQueue', () => {
  const recovery = () => create(AgentInputProcessRecoverySchema, {
    outputGeneration: 4n,
    agentSessionId: 'session-4',
    agentProvider: AgentProvider.CODEX,
    processInstanceId: 'process-4',
  })

  function setupAdvance(options: {
    archived?: () => boolean
    composerShown?: () => boolean
    dispatch?: QueuedInputDispatch
    readOnlySubagent?: boolean
    snapshot?: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>>
  } = {}) {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    if (options.dispatch !== undefined)
      s.metadata.patch('a1', { queuedInputDispatch: options.dispatch })
    if (options.readOnlySubagent)
      s.metadata.patch('a1', { parentAgentId: 'root-1', acceptsMessages: false })
    const agentInputQueueStore = createAgentInputQueueStore()
    if (options.snapshot)
      agentInputQueueStore.apply('a1', options.snapshot)
    const agentComposerActionStates = createAgentComposerActionStateStore()
    const [account, setAccount] = createSignal({ userId: 'user', signal: new AbortController().signal })
    let renderer!: ReturnType<typeof createTileRenderer>
    renderRenderer(s, tileId, {
      account,
      agentInputQueueStore,
      agentComposerActionStates,
      ...(options.archived
        ? { isActiveWorkspaceArchived: options.archived }
        : {}),
      ...(options.composerShown
        ? { withComposer: true, composerShown: options.composerShown }
        : {}),
      onRenderer: (r) => { renderer = r },
    })
    return {
      s,
      tileId,
      agentInputQueueStore,
      agentComposerActionStates,
      renderer,
      setAccount,
    }
  }

  it('calls advanceAgentInputQueue for a paused queue and stores the returned snapshot', async () => {
    const updated = create(AgentInputQueueSnapshotSchema, {
      revision: 2n,
      pauseReason: AgentInputQueuePauseReason.UNSPECIFIED,
    })
    advanceAgentInputQueue.mockResolvedValueOnce({ snapshot: updated })
    const { renderer, agentInputQueueStore } = setupAdvance({
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.MANUAL,
      }),
    })

    await renderer.advanceFocusedInputQueue()

    expect(advanceAgentInputQueue).toHaveBeenCalledExactlyOnceWith('worker-1', { agentId: 'a1' })
    expect(agentInputQueueStore.get('a1')?.revision).toBe(2n)
  })

  it('calls advanceAgentInputQueue on a running queue with a steerable or preemptable head', async () => {
    for (const [dispatch, flag] of [
      [
        QueuedInputDispatch.STEER,
        { canSteer: true },
      ],
      [
        QueuedInputDispatch.PREEMPT,
        { canPreempt: true },
      ],
    ] as const) {
      advanceAgentInputQueue.mockClear()
      const { renderer } = setupAdvance({
        dispatch,
        snapshot: create(AgentInputQueueSnapshotSchema, {
          revision: 1n,
          pauseReason: AgentInputQueuePauseReason.UNSPECIFIED,
          items: [
            {
              id: 'h1',
              text: 'go',
              kind: AgentInputKind.USER_MESSAGE,
              state: AgentInputState.QUEUED,
              ...flag,
            },
          ],
        }),
      })

      await renderer.advanceFocusedInputQueue()

      expect(advanceAgentInputQueue).toHaveBeenCalledExactlyOnceWith('worker-1', { agentId: 'a1' })
    }
  })

  // The Worker moves a row behind the head to the head before it steers, so a
  // head that offers nothing no longer stops the chord.
  it('calls advanceAgentInputQueue on a running queue when only a row behind the head offers Steer', async () => {
    const { renderer } = setupAdvance({
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.UNSPECIFIED,
        items: [
          {
            id: 'clear',
            text: '/clear',
            kind: AgentInputKind.CLEAR_CONTEXT,
            state: AgentInputState.QUEUED,
          },
          {
            id: 'later',
            text: 'go',
            kind: AgentInputKind.USER_MESSAGE,
            state: AgentInputState.QUEUED,
            canSteer: true,
          },
        ],
      }),
    })

    await renderer.advanceFocusedInputQueue()

    expect(advanceAgentInputQueue).toHaveBeenCalledExactlyOnceWith('worker-1', { agentId: 'a1' })
  })

  it('skips the RPC on a running queue with no offered head action, missing snapshot, archived workspace, or read-only subagent', async () => {
    const runningEmpty = setupAdvance({
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.UNSPECIFIED,
      }),
    })
    await runningEmpty.renderer.advanceFocusedInputQueue()

    const noSnapshot = setupAdvance({ dispatch: QueuedInputDispatch.STEER })
    await noSnapshot.renderer.advanceFocusedInputQueue()

    const archived = setupAdvance({
      archived: () => true,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.MANUAL,
      }),
    })
    await archived.renderer.advanceFocusedInputQueue()

    const readOnly = setupAdvance({
      readOnlySubagent: true,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.MANUAL,
      }),
    })
    await readOnly.renderer.advanceFocusedInputQueue()

    expect(advanceAgentInputQueue).not.toHaveBeenCalled()
  })

  it('keeps a recovery pause with no proposal even with an offered answer', async () => {
    const { renderer } = setupAdvance({
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY,
        items: [
          {
            id: 'q',
            kind: AgentInputKind.QUESTION_ANSWER,
            state: AgentInputState.QUEUED,
            canSteer: true,
          },
        ],
      }),
    })
    await renderer.advanceFocusedInputQueue()
    expect(advanceAgentInputQueue).not.toHaveBeenCalled()
    expect(screen.queryByTestId('input-recovery-dialog')).toBeNull()
  })

  it.each([2n, 3n])('keeps a clean watch snapshot ahead of an Advance reply at revision %s', async (revision) => {
    const pending = deferred<{ snapshot: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>> }>()
    advanceAgentInputQueue.mockReturnValueOnce(pending.promise)
    const { renderer, agentInputQueueStore } = setupAdvance({
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        items: [
          {
            id: 'u',
            kind: AgentInputKind.USER_MESSAGE,
            state: AgentInputState.QUEUED,
            canSteer: true,
          },
        ],
      }),
    })
    const press = renderer.advanceFocusedInputQueue()
    expect(advanceAgentInputQueue).toHaveBeenCalledOnce()
    const clean = create(AgentInputQueueSnapshotSchema, { revision: 3n })
    agentInputQueueStore.apply('a1', clean)
    pending.resolve({
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision,
        processRecovery: recovery(),
      }),
    })
    await press
    expect(agentInputQueueStore.get('a1')).toEqual(clean)
    expect(screen.queryByTestId('input-recovery-dialog')).toBeNull()
  })

  it('opens login recovery directly without an RPC when recovery blocks the queue', async () => {
    listAgentInputRecoveries.mockResolvedValue({
      targets: [
        create(AgentInputRecoveryTargetSchema, {
          agentId: 'a1',
          recovery: recovery(),
        }),
      ],
    })
    const { renderer } = setupAdvance({
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.UNSPECIFIED,
        processRecovery: recovery(),
        items: [
          {
            id: 'h1',
            text: 'blocked',
            kind: AgentInputKind.USER_MESSAGE,
            state: AgentInputState.QUEUED,
            canSteer: false,
          },
        ],
      }),
    })

    await renderer.advanceFocusedInputQueue()

    expect(advanceAgentInputQueue).not.toHaveBeenCalled()
    expect(screen.getByTestId('input-recovery-dialog')).toBeInTheDocument()
  })

  it('opens login recovery after advancing a later answer while the tab remains focused across a composer remount', async () => {
    const pending = deferred<{ snapshot: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>> }>()
    advanceAgentInputQueue.mockReturnValueOnce(pending.promise)
    listAgentInputRecoveries.mockResolvedValue({
      targets: [
        create(AgentInputRecoveryTargetSchema, {
          agentId: 'a1',
          recovery: recovery(),
        }),
      ],
    })
    const [composerShown, setComposerShown] = createSignal(true)
    const { renderer } = setupAdvance({
      composerShown,
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.UNSPECIFIED,
        processRecovery: recovery(),
        items: [
          {
            id: 'feedback',
            kind: AgentInputKind.CONTROL_FEEDBACK,
            state: AgentInputState.QUEUED,
            reorderSegment: 1,
          },
          {
            id: 'q1',
            reorderSegment: 1,
            text: 'yes',
            kind: AgentInputKind.QUESTION_ANSWER,
            state: AgentInputState.QUEUED,
            canSteer: true,
          },
        ],
      }),
    })

    const press = renderer.advanceFocusedInputQueue()
    // Simulate a responsive desktop/mobile remount while the RPC is in flight.
    setComposerShown(false)
    setComposerShown(true)
    pending.resolve({
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 2n,
        pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY,
        processRecovery: recovery(),
      }),
    })
    await press

    expect(advanceAgentInputQueue).toHaveBeenCalledExactlyOnceWith('worker-1', { agentId: 'a1' })
    expect(screen.getByTestId('input-recovery-dialog')).toBeInTheDocument()
  })

  it('does not open login recovery over another tab if focus moved while advance was in flight', async () => {
    const pending = deferred<{ snapshot: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>> }>()
    advanceAgentInputQueue.mockReturnValueOnce(pending.promise)
    listAgentInputRecoveries.mockResolvedValue({ targets: [] })
    const { s, tileId, renderer } = setupAdvance({
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.MANUAL,
        items: [
          {
            id: 'h1',
            text: 'steer',
            kind: AgentInputKind.USER_MESSAGE,
            state: AgentInputState.QUEUED,
            canSteer: true,
          },
        ],
      }),
    })
    s.addAgent('a2', tileId, 'Agent 2', 'worker-1')
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const press = renderer.advanceFocusedInputQueue()
    s.selection.setActiveById(TabType.AGENT, 'a2')
    pending.resolve({
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 2n,
        pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY,
        processRecovery: recovery(),
      }),
    })
    await press

    expect(screen.queryByTestId('input-recovery-dialog')).not.toBeInTheDocument()
  })

  it.each(['placement', 'account'] as const)('keeps a late Advance from opening recovery after %s changes', async (change) => {
    const pending = deferred<{ snapshot: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>> }>()
    advanceAgentInputQueue.mockReturnValueOnce(pending.promise)
    const { s, tileId, renderer, setAccount } = setupAdvance({
      dispatch: QueuedInputDispatch.STEER,
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        items: [
          {
            id: 'h1',
            kind: AgentInputKind.USER_MESSAGE,
            state: AgentInputState.QUEUED,
            canSteer: true,
          },
        ],
      }),
    })
    const parent = s.addAgent('parent', tileId)
    s.selection.setActiveById(TabType.AGENT, 'a1')
    const press = renderer.advanceFocusedInputQueue()
    expect(advanceAgentInputQueue).toHaveBeenCalledExactlyOnceWith('worker-1', { agentId: 'a1' })

    if (change === 'placement') {
      const tab = s.view.getAgentTab('a1')!
      expect((await commitTabParent(tab, parent.id)).kind).toBe('committed')
      expect(s.view.getAgentTab('a1')?.parentTabId).toBe(parent.id)
    }
    else {
      setAccount({ userId: 'next', signal: new AbortController().signal })
    }
    expect(renderer.focusedAgentId()).toBe('a1')
    pending.resolve({
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 2n,
        pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY,
        processRecovery: recovery(),
      }),
    })
    await press

    expect(screen.queryByTestId('input-recovery-dialog')).not.toBeInTheDocument()
    expect(listAgentInputRecoveries).not.toHaveBeenCalled()
  })

  it('does not open login recovery if the workspace archives or the subagent becomes read-only while advance is in flight', async () => {
    for (const mutate of ['archive', 'read-only'] as const) {
      const pending = deferred<{ snapshot: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>> }>()
      advanceAgentInputQueue.mockReturnValueOnce(pending.promise)
      listAgentInputRecoveries.mockResolvedValue({ targets: [] })
      const [archived, setArchived] = createSignal(false)
      const { s, renderer } = setupAdvance({
        archived,
        dispatch: QueuedInputDispatch.STEER,
        snapshot: create(AgentInputQueueSnapshotSchema, {
          revision: 1n,
          pauseReason: AgentInputQueuePauseReason.MANUAL,
          items: [
            {
              id: 'h1',
              text: 'steer',
              kind: AgentInputKind.USER_MESSAGE,
              state: AgentInputState.QUEUED,
              canSteer: true,
            },
          ],
        }),
      })

      const press = renderer.advanceFocusedInputQueue()
      if (mutate === 'archive')
        setArchived(true)
      else
        s.metadata.patch('a1', { parentAgentId: 'root-1', acceptsMessages: false })
      pending.resolve({
        snapshot: create(AgentInputQueueSnapshotSchema, {
          revision: 2n,
          pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY,
          processRecovery: recovery(),
        }),
      })
      await press

      expect(screen.queryByTestId('input-recovery-dialog')).not.toBeInTheDocument()
    }
  })

  it('guards overlapping advances per agent, respects pauseInFlight, and releases after rejection', async () => {
    const firstPending = deferred<{ snapshot: undefined }>()
    advanceAgentInputQueue
      .mockReturnValueOnce(firstPending.promise)
      .mockResolvedValueOnce({ snapshot: undefined })
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce({ snapshot: undefined })

    const { s, tileId, agentInputQueueStore, agentComposerActionStates, renderer } = setupAdvance({
      snapshot: create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        pauseReason: AgentInputQueuePauseReason.MANUAL,
      }),
    })
    s.addAgent('a2', tileId, 'Agent 2', 'worker-2')
    agentInputQueueStore.apply('a2', create(AgentInputQueueSnapshotSchema, {
      revision: 1n,
      pauseReason: AgentInputQueuePauseReason.MANUAL,
    }))
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const first = renderer.advanceFocusedInputQueue()
    await renderer.advanceFocusedInputQueue()
    expect(advanceAgentInputQueue).toHaveBeenCalledTimes(1)

    // Another agent can advance independently while a1 is in flight.
    s.selection.setActiveById(TabType.AGENT, 'a2')
    await renderer.advanceFocusedInputQueue()
    expect(advanceAgentInputQueue).toHaveBeenCalledTimes(2)
    expect(advanceAgentInputQueue).toHaveBeenNthCalledWith(2, 'worker-2', { agentId: 'a2' })

    firstPending.resolve({ snapshot: undefined })
    await first

    // pauseInFlight blocks advance on a1.
    s.selection.setActiveById(TabType.AGENT, 'a1')
    agentComposerActionStates.forAgent('a1').setPauseInFlight(true)
    await renderer.advanceFocusedInputQueue()
    expect(advanceAgentInputQueue).toHaveBeenCalledTimes(2)
    agentComposerActionStates.forAgent('a1').setPauseInFlight(false)

    // A rejected RPC settles without throwing and releases the in-flight guard.
    await expect(renderer.advanceFocusedInputQueue()).resolves.toBeUndefined()
    await renderer.advanceFocusedInputQueue()
    expect(advanceAgentInputQueue).toHaveBeenCalledTimes(4)
  })
})

describe('TileRenderer native transcript lineage', () => {
  it('shows a native view as a read-only transcript until its capabilities arrive', async () => {
    const harness = installTestLayoutBridge()
    const s = createSetup(harness)
    const publisher = createCanonicalTabPublisher(harness)
    const tileId = s.layoutStore.focusedTileId()!
    // The Hub publishes the native child with its root lineage. The Worker has
    // not answered yet, so the child has no provider and no capabilities.
    publisher.publish(TabType.AGENT, 'root-a', { tileId, position: 'a' })
    publisher.publish(TabType.AGENT, 'child-a', { tileId, position: 'b', nativeRootAgentId: 'root-a' })
    s.selection.setActiveById(TabType.AGENT, 'child-a')
    renderRenderer(s, tileId, { withComposer: true })

    await waitFor(() => expect(editorPanelState.props?.disabledReason).toBe('This subagent doesn\'t accept messages.'))
    expect(screen.queryByTestId('queue-pause-button')).not.toBeInTheDocument()
    expect(chatViewState.props?.isChildTranscript).toBe(true)

    // The Worker's row arrives: the provider accepts messages and interrupts.
    s.metadata.patch('child-a', { acceptsMessages: true, acceptsInterrupt: true })
    await waitFor(() => expect(screen.getByTestId('queue-pause-button')).toBeInTheDocument())
    expect(editorPanelState.props?.disabledReason).toBeUndefined()
    expect(editorPanelState.props?.canInterrupt).toBe(true)

    // An ordinary Agent that links to the same root stays an independent writer.
    publisher.publish(TabType.AGENT, 'ordinary-a', { tileId, position: 'c', parentTabId: 'root-a' })
    s.selection.setActiveById(TabType.AGENT, 'ordinary-a')
    await waitFor(() => expect(chatViewState.props?.isChildTranscript).toBe(false))
    expect(editorPanelState.props?.disabledReason).toBeUndefined()
    expect(editorPanelState.props?.canInterrupt).toBe(true)
    expect(screen.getByTestId('queue-pause-button')).toBeInTheDocument()
  })
})

describe('MarkdownLocalLinkProvider wiring', () => {
  beforeEach(() => {
    localLinkCaptures.chat = undefined
    localLinkCaptures.editor = undefined
    localLinkCaptures.file = undefined
    localLinkCaptures.terminal = undefined
    localLinkCaptures.artifact = undefined
    localLinkCaptures.chatMounts = 0
    localLinkCaptures.editorMounts = 0
    localLinkCaptures.fileMounts = 0
    localLinkCaptures.terminalMounts = 0
    localLinkCaptures.artifactMounts = 0
  })

  it('provides undefined to all four surfaces when onActivateLocalLink is omitted', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.addFile('f1', tileId)
    s.addTerminal('t1', tileId)
    // Keep agent focused so FocusedAgentEditorPanel mounts too.
    s.selection.setActiveById(TabType.AGENT, 'a1')

    renderRenderer(s, tileId, { withComposer: true })
    // Visit file and terminal tabs so lazy-mounted panes render into the warm pool.
    s.selection.setActiveById(TabType.FILE, 'f1')
    s.selection.setActiveById(TabType.TERMINAL, 't1')
    s.selection.setActiveById(TabType.AGENT, 'a1')

    expect(localLinkCaptures.chatMounts).toBe(1)
    expect(localLinkCaptures.editorMounts).toBe(1)
    expect(localLinkCaptures.fileMounts).toBe(1)
    expect(localLinkCaptures.terminalMounts).toBe(1)
    expect(localLinkCaptures.chat).toBeUndefined()
    expect(localLinkCaptures.editor).toBeUndefined()
    expect(localLinkCaptures.file).toBeUndefined()
    expect(localLinkCaptures.terminal).toBeUndefined()
  })

  it('provides MarkdownLocalLinkProvider to ArtifactTabView using origin agent workingDir', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.metadata.patch('a1', { workingDir: '/repo/workspace' })
    s.addAgent('a2', tileId)
    s.metadata.patch('a2', { workingDir: '/repo/worktree-b' })
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'viewer-links',
      tileId,
      position: 'c',
      workerId: 'worker-1',
    })
    s.metadata.patch('viewer-links', {
      hydrated: true,
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'a-1', revisionId: 'r-1' },
        source: {
          reference: { case: 'tabId', value: 'viewer-links' },
        },
      }),
    })
    s.selection.setActiveById(TabType.ARTIFACT, 'viewer-links')

    const onActivateLocalLink = vi.fn()
    renderRenderer(s, tileId, { onActivateLocalLink })
    await screen.findByTestId('artifact-reader')

    expect(localLinkCaptures.artifactMounts).toBe(1)
    expect(localLinkCaptures.artifact?.workerId).toBe('worker-1')
    expect(localLinkCaptures.artifact?.workingDir).toBe('/repo/workspace')

    artifactViewState.props?.onRevisionMeta?.({
      title: 'Artifact',
      originAgentId: 'a2',
      ordinal: 1n,
      workingDir: '',
    })
    expect(localLinkCaptures.artifact?.workingDir).toBe('/repo/worktree-b')
    expect(localLinkCaptures.artifact?.baseDir).toBe('/repo/worktree-b')
    expect(localLinkCaptures.artifactMounts).toBe(1)

    // The directory of the version itself takes priority over the one of its agent.
    artifactViewState.props?.onRevisionMeta?.({ title: 'Artifact', originAgentId: 'a2', ordinal: 2n, workingDir: '/repo/version' })
    expect(localLinkCaptures.artifact?.workingDir).toBe('/repo/version')

    localLinkCaptures.artifact?.onActivate('./src/app.ts#L42')
    expect(onActivateLocalLink).toHaveBeenCalledWith('./src/app.ts#L42', expect.objectContaining({
      workerId: 'worker-1',
      workingDir: '/repo/version',
    }))
  })

  it('shows an artifact group in its tab, and opens a subgroup and an artifact from there', async () => {
    const { getTree } = fakeArtifactGroupWorker({
      files: { 'notes.md': { kind: ArtifactKind.MARKDOWN, title: 'Notes' }, 'desktop/cart.png': { kind: ArtifactKind.IMAGE } },
      origin: { agentId: 'a1', messageId: 'a1:3', messageSeq: 3n },
    })
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId)
    s.metadata.patch('a1', { workingDir: '/repo/workspace' })
    addTestTab({ type: TabType.ARTIFACT_GROUP, id: 'group-tab', tileId, position: 'b', workerId: 'worker-1' })
    s.selection.setActiveById(TabType.ARTIFACT_GROUP, 'group-tab')
    const onOpenArtifact = vi.fn()
    const onOpenArtifactGroup = vi.fn()
    renderRenderer(s, tileId, { onOpenArtifact, onOpenArtifactGroup, onActivateLocalLink: vi.fn() })
    expect(screen.getByText('Loading artifact group…')).toBeInTheDocument()

    const source = { case: 'tabId' as const, value: 'group-tab' }
    s.metadata.patch('group-tab', { hydrated: true, artifactGroupAddress: artifactGroupAddress(fakeGroupId(''), source) })
    await screen.findByTestId('artifact-group-overview')
    expect(s.metadata.get('group-tab')?.title).toBe('Checkout Flow Verification')
    expect(s.metadata.get('group-tab')?.artifactOriginAgentId).toBe('a1')
    // A change of the tab builds the props of the view again, and must not read the tree again.
    const shownOverview = screen.getByTestId('artifact-group-overview')
    s.metadata.patch('group-tab', { workingDir: '/repo/other' })
    expect(screen.getByTestId('artifact-group-overview')).toBe(shownOverview)
    expect(getTree).toHaveBeenCalledTimes(1)

    fireEvent.click(within(screen.getByRole('treeitem', { name: 'desktop' })).getByRole('button', { name: 'Open Group in Tab' }))
    expect(onOpenArtifactGroup).toHaveBeenCalledExactlyOnceWith(
      artifactGroupAddress(fakeGroupId('desktop'), source),
      { workerId: 'worker-1', workspaceId: s.workspaceId, tileId, title: 'desktop' },
    )

    fireEvent.click(document.querySelector('[data-artifact-group-leaf="notes-md"]')!)
    await screen.findByTestId('artifact-reader')
    const shown = artifactViewState.props!
    expect(shown.address.source?.reference).toEqual({ case: 'groupTabId', value: 'group-tab' })
    shown.onOpenStandaloneTab!(shown.address, 'Notes')
    expect(onOpenArtifact).toHaveBeenCalledExactlyOnceWith(shown.address, { workerId: 'worker-1', workspaceId: s.workspaceId, tileId, title: 'Notes' })
    // The title of the tab stays the title of the group while the tab shows an artifact.
    shown.onRevisionMeta!({ title: 'Notes', originAgentId: 'a1', ordinal: 1n, workingDir: '/repo/version' })
    expect(localLinkCaptures.artifact?.workingDir).toBe('/repo/version')
    expect(s.metadata.get('group-tab')?.title).toBe('Checkout Flow Verification')
  })

  it('provides reactive contexts across agent, editor, file, and terminal panes with OS flavor and activateSource', () => {
    const osByWorker = new Map<string, string>([
      ['worker-1', 'windows'],
    ])
    const homeByWorker = new Map<string, string>([
      ['worker-1', 'C:\\Users\\Alice'],
    ])
    const getOsSpy = vi.spyOn(workerInfoStore, 'getOs').mockImplementation(id => osByWorker.get(id))
    const getHomeSpy = vi.spyOn(workerInfoStore, 'getHomeDir').mockImplementation(id => homeByWorker.get(id) ?? '')
    setupCleanups.push(() => {
      getOsSpy.mockRestore()
      getHomeSpy.mockRestore()
    })

    const s = createSetup()
    const otherTile = s.layoutStore.focusedTileId()!
    s.addAgent('other', otherTile)
    const sourceTile = s.layoutStore.splitTile(otherTile, 'horizontal')!
    s.addAgent('a1', sourceTile)
    s.addFile('f1', sourceTile)
    s.addTerminal('t1', sourceTile)
    s.metadata.patch('a1', { workingDir: 'C:\\Repo' })
    s.metadata.patch('f1', { filePath: 'C:\\Repo\\docs\\guide.md', workingDir: 'C:\\Repo' })
    s.metadata.patch('t1', { workingDir: 'C:\\Repo\\scripts' })

    // Focus `sourceTile` on agent `a1` so FocusedAgentEditorPanel renders for `a1`.
    s.layoutStore.setFocusedTile(sourceTile, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const onActivateLocalLink = vi.fn()
    renderRenderer(s, sourceTile, { withComposer: true, onActivateLocalLink })
    // Visit file tab so its lazy-mounted pane enters the tile's warm pool.
    s.selection.setActiveById(TabType.FILE, 'f1')
    s.selection.setActiveById(TabType.AGENT, 'a1')

    expect(localLinkCaptures.chat?.workerId).toBe('worker-1')
    expect(localLinkCaptures.chat?.baseDir).toBe('C:\\Repo')
    expect(localLinkCaptures.chat?.workingDir).toBe('C:\\Repo')
    expect(localLinkCaptures.chat?.homeDir).toBe('C:\\Users\\Alice')
    expect(localLinkCaptures.chat?.flavor).toBe('win32')

    expect(localLinkCaptures.editor?.workerId).toBe('worker-1')
    expect(localLinkCaptures.editor?.baseDir).toBe('C:\\Repo')
    expect(localLinkCaptures.editor?.flavor).toBe('win32')

    // FileViewer derives baseDir via parentDirectory(filePath, flavor).
    expect(localLinkCaptures.file?.workerId).toBe('worker-1')
    expect(localLinkCaptures.file?.baseDir).toBe('C:\\Repo\\docs')
    expect(localLinkCaptures.file?.workingDir).toBe('C:\\Repo')
    expect(localLinkCaptures.file?.homeDir).toBe('C:\\Users\\Alice')
    expect(localLinkCaptures.file?.flavor).toBe('win32')

    // Updating metadata updates getters without remounting the panes.
    s.metadata.patch('a1', { workingDir: 'C:\\Repo2' })
    s.metadata.patch('f1', { filePath: 'C:\\Repo2\\sub\\a.md', workingDir: 'C:\\Repo2' })
    expect(localLinkCaptures.chatMounts).toBe(1)
    expect(localLinkCaptures.fileMounts).toBe(1)
    expect(localLinkCaptures.chat?.baseDir).toBe('C:\\Repo2')
    expect(localLinkCaptures.editor?.baseDir).toBe('C:\\Repo2')
    expect(localLinkCaptures.file?.baseDir).toBe('C:\\Repo2\\sub')

    // Move focus away to otherTile, then activate from Agent, File, and Terminal panes.
    s.layoutStore.setFocusedTile(otherTile, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'other')

    localLinkCaptures.chat?.onActivate('./notes.md')
    const agentCall = onActivateLocalLink.mock.calls.at(-1)!
    expect(agentCall[0]).toBe('./notes.md')
    agentCall[1].activateSource?.()
    expect(s.layoutStore.focusedTileId()).toBe(sourceTile)
    expect(s.selection.activeTabForTile(sourceTile)?.id).toBe('a1')

    s.layoutStore.setFocusedTile(otherTile, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'other')
    localLinkCaptures.file?.onActivate('../README.md')
    const fileCall = onActivateLocalLink.mock.calls.at(-1)!
    expect(fileCall[0]).toBe('../README.md')
    expect(fileCall[1].baseDir).toBe('C:\\Repo2\\sub')
    fileCall[1].activateSource?.()
    expect(s.layoutStore.focusedTileId()).toBe(sourceTile)
    expect(s.selection.activeTabForTile(sourceTile)?.id).toBe('f1')

    // Activate terminal tab so terminalTab() is active on sourceTile, then test from unfocused state.
    s.selection.setActiveById(TabType.TERMINAL, 't1')
    expect(localLinkCaptures.terminal?.baseDir).toBe('C:\\Repo\\scripts')
    expect(localLinkCaptures.terminal?.flavor).toBe('win32')
    s.layoutStore.setFocusedTile(otherTile, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'other')
    localLinkCaptures.terminal?.onActivate('./run.sh')
    const termCall = onActivateLocalLink.mock.calls.at(-1)!
    expect(termCall[0]).toBe('./run.sh')
    termCall[1].activateSource?.()
    expect(s.layoutStore.focusedTileId()).toBe(sourceTile)
    expect(s.selection.activeTabForTile(sourceTile)?.id).toBe('t1')

    // Editor panel activation forwards rawHref and source.
    s.selection.setActiveById(TabType.AGENT, 'a1')
    localLinkCaptures.editor?.onActivate('./plan.md')
    const editorCall = onActivateLocalLink.mock.calls.at(-1)!
    expect(editorCall[0]).toBe('./plan.md')
    expect(editorCall[1].workingDir).toBe('C:\\Repo2')

    // Unrelated tab metadata updates (e.g. title rename) must NOT re-trigger
    // reactive consumers reading the 5 memoized scalar context fields.
    let runs = 0
    const dispose = createRoot((d) => {
      createEffect(() => {
        const ctx = localLinkCaptures.chat
        if (ctx) {
          void ctx.workerId
          void ctx.baseDir
          void ctx.workingDir
          void ctx.homeDir
          void ctx.flavor
        }
        runs++
      })
      return d
    })
    try {
      expect(runs).toBe(1)
      s.metadata.patch('a1', { title: 'Renamed Agent Tab' })
      expect(runs).toBe(1)
    }
    finally {
      dispose()
    }
  })
})

describe('StartupPromptDialog', () => {
  function makeStartupPrompt(promptId = 'prompt-1') {
    return create(AgentStartupPromptSchema, {
      promptId,
      title: 'Allow macOS Keychain access',
      description: 'ZCode stores account credentials in your macOS Keychain.',
      steps: ['Click Proceed below.', 'Click Always Allow in macOS Keychain.'],
      note: 'Canceling stops startup.',
      confirmLabel: 'Proceed',
      cancelLabel: 'Cancel',
    })
  }

  it('opens automatically for a focused online STARTING agent tab and forwards proceed and cancel', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const handleRespond = vi.fn(async () => {})
    s.addAgent('zcode-1', tileId, 'ZCode', 'worker-1')
    s.metadata.patch('zcode-1', {
      agentStatus: AgentStatus.STARTING,
      startupMessage: 'Waiting for macOS Keychain confirmation…',
      startupPrompt: makeStartupPrompt('prompt-1'),
    })

    renderRenderer(s, tileId, { handleRespondAgentStartupPrompt: handleRespond })

    const dialog = await screen.findByTestId('agent-startup-prompt-dialog')
    expect(dialog).toBeInTheDocument()
    expect(within(dialog).getByText('Allow macOS Keychain access')).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('agent-startup-prompt-proceed'))
    await waitFor(() => {
      expect(handleRespond).toHaveBeenCalledWith('zcode-1', 'prompt-1', true)
    })

    // Swap to a second prompt ID to verify Cancel forwarding cleanly.
    s.metadata.patch('zcode-1', {
      startupPrompt: makeStartupPrompt('prompt-2'),
    })
    await waitFor(() => {
      expect(screen.getByTestId('agent-startup-prompt-cancel')).not.toBeDisabled()
    })
    fireEvent.click(screen.getByTestId('agent-startup-prompt-cancel'))
    await waitFor(() => {
      expect(handleRespond).toHaveBeenCalledWith('zcode-1', 'prompt-2', false)
    })
  })

  it('keeps the dialog mounted across unrelated tab metadata updates', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('zcode-1', tileId, 'ZCode', 'worker-1')
    s.metadata.patch('zcode-1', {
      agentStatus: AgentStatus.STARTING,
      startupPrompt: makeStartupPrompt('prompt-stable'),
    })

    renderRenderer(s, tileId)

    const dialogBefore = await screen.findByTestId('agent-startup-prompt-dialog')
    s.metadata.patch('zcode-1', { title: 'Renamed ZCode', gitToplevel: '/repo' })
    await waitFor(() => {
      expect(s.view.getAgentTab('zcode-1')?.title).toBe('Renamed ZCode')
    })

    expect(screen.getByTestId('agent-startup-prompt-dialog')).toBe(dialogBefore)
  })

  it('counts a startup banner in an unfocused split only while its chat is displayed', async () => {
    const s = createSetup()
    const initialTile = s.layoutStore.focusedTileId()!
    const rightTile = s.layoutStore.splitTile(initialTile, 'horizontal')!
    const leftTile = s.layoutStore.owner().findHeirTile(rightTile)!
    s.addAgent('focused-agent', leftTile, 'Focused', 'worker-1')
    s.addAgent('restarting-agent', rightTile, 'Restarting', 'worker-1')
    s.addAgent('other-agent', rightTile, 'Other', 'worker-1')
    s.metadata.patch('restarting-agent', {
      agentStatus: AgentStatus.STARTING,
      startupMessage: 'Waiting for the replacement',
    })
    s.selection.setActiveById(TabType.AGENT, 'restarting-agent')
    s.layoutStore.setFocusedTile(leftTile, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'focused-agent')

    let renderer!: ReturnType<typeof createTileRenderer>
    renderRenderer(s, leftTile, {
      extraTileIds: [rightTile],
      onRenderer: result => renderer = result,
    })

    expect(renderer.focusedAgentId()).toBe('focused-agent')
    const banner = await screen.findByText('Waiting for the replacement')
    const panel = banner.closest('[role="tabpanel"]')!
    expect(panel.className).not.toMatch(/tilePaneHidden/)
    expect(renderer.startupBannerVisible('restarting-agent')).toBe(true)

    s.selection.setActiveById(TabType.AGENT, 'other-agent')
    expect(panel.className).toMatch(/tilePaneHidden/)
    expect(renderer.startupBannerVisible('restarting-agent')).toBe(false)
  })

  it('does not auto-open for an unfocused split tile and opens when clicking Review instructions', async () => {
    const s = createSetup()
    const initialTile = s.layoutStore.focusedTileId()!
    const rightTile = s.layoutStore.splitTile(initialTile, 'horizontal')!
    const leftTile = s.layoutStore.owner().findHeirTile(rightTile)!

    s.addAgent('focused-agent', leftTile, 'Focused', 'worker-1')
    s.addAgent('prompting-agent', rightTile, 'Prompting', 'worker-1')
    s.metadata.patch('prompting-agent', {
      agentStatus: AgentStatus.STARTING,
      startupMessage: 'Waiting for macOS Keychain confirmation…',
      startupPrompt: makeStartupPrompt('prompt-split'),
    })
    s.layoutStore.setFocusedTile(leftTile, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'focused-agent')

    renderRenderer(s, leftTile, {
      extraTileIds: [rightTile],
    })

    expect(screen.queryByTestId('agent-startup-prompt-dialog')).not.toBeInTheDocument()
    const openBtn = await screen.findByTestId('agent-startup-prompt-open')
    fireEvent.click(openBtn)

    await waitFor(() => {
      expect(s.layoutStore.focusedTileId()).toBe(rightTile)
      expect(screen.getByTestId('agent-startup-prompt-dialog')).toBeInTheDocument()
    })
  })

  it('suppresses the modal and Review instructions button when the workspace is archived or the worker is offline', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const workerOnline = createWorkerOnlineStore()
    const [archived, setArchived] = createSignal(false)

    s.addAgent('zcode-1', tileId, 'ZCode', 'worker-1')
    s.metadata.patch('zcode-1', {
      agentStatus: AgentStatus.STARTING,
      startupMessage: 'Waiting for macOS Keychain confirmation…',
      startupPrompt: makeStartupPrompt('prompt-guard'),
    })

    renderRenderer(s, tileId, {
      workerOnline,
      isActiveWorkspaceArchived: archived,
    })

    expect(await screen.findByTestId('agent-startup-prompt-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('agent-startup-prompt-open')).toBeInTheDocument()

    setArchived(true)
    await waitFor(() => {
      expect(screen.queryByTestId('agent-startup-prompt-dialog')).not.toBeInTheDocument()
      expect(screen.queryByTestId('agent-startup-prompt-open')).not.toBeInTheDocument()
    })

    setArchived(false)
    expect(await screen.findByTestId('agent-startup-prompt-dialog')).toBeInTheDocument()

    workerOnline.setOnline('worker-1', false)
    await waitFor(() => {
      expect(screen.queryByTestId('agent-startup-prompt-dialog')).not.toBeInTheDocument()
      expect(screen.queryByTestId('agent-startup-prompt-open')).not.toBeInTheDocument()
    })
  })
})

describe('timeline, read position, and focus handlers (U12)', () => {
  beforeEach(() => {
    chatViewState.suppressScrollApi = false
    editorPanelState.props = undefined
    queueOpsSpyState.overrides = undefined
    getAgentMessages.mockReset().mockResolvedValue({ messages: [], servedLookups: 0 })
    getAgentReadPosition.mockReset().mockResolvedValue({ seq: 0n, readAt: '' })
    advanceAgentReadPosition.mockReset().mockResolvedValue({})
  })

  afterEach(() => {
    chatViewState.suppressScrollApi = false
    queueOpsSpyState.overrides = undefined
  })

  it('asks for one lookup in fetchMessage, returns the message or undefined, and rejects when servedLookups is 0', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    renderRenderer(s, tileId)

    const msg5 = makeMessage({
      id: 'm5',
      source: MessageSource.USER,
      seq: 5n,
      content: new TextEncoder().encode('hello'),
    })
    getAgentMessages.mockResolvedValueOnce({
      messages: [msg5],
      servedLookups: 1,
    })
    const loaded = await chatViewState.props!.messageContext!.message(5n)
    expect(loaded?.message.seq).toBe(5n)
    expect(getAgentMessages).toHaveBeenCalledWith(
      'worker-1',
      {
        agentId: 'a1',
        lookups: [
          { seq: 5n, precedingRows: 0 },
        ],
      },
      expect.anything(),
    )

    // No message returned with servedLookups 1 -> undefined.
    getAgentMessages.mockResolvedValueOnce({ messages: [], servedLookups: 1 })
    const missing = await chatViewState.props!.messageContext!.message(6n)
    expect(missing).toBeUndefined()

    // servedLookups 0 -> fetch rejects with message-too-large error.
    getAgentMessages.mockResolvedValueOnce({ messages: [], servedLookups: 0 })
    await expect(chatViewState.props!.messageContext!.message(7n)).rejects.toThrow(/too large/i)
  })

  it('forwards lookups in warmLabels to getAgentMessages and retries remaining lookups when servedLookups is partial', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a-warm', tileId, 'Agent Warm', 'worker-1')
    renderRenderer(s, tileId)

    const msg10 = makeMessage({
      id: 'm10',
      source: MessageSource.USER,
      seq: 10n,
      content: rawContent({ content: 'first prompt' }),
    })
    const msg20 = makeMessage({
      id: 'm20',
      source: MessageSource.USER,
      seq: 20n,
      content: rawContent({ content: 'second prompt' }),
    })
    getAgentMessages
      .mockResolvedValueOnce({
        messages: [msg10],
        servedLookups: 1,
      })
      .mockResolvedValueOnce({
        messages: [msg20],
        servedLookups: 1,
      })

    await chatViewState.props!.timeline!.warmLabels([
      { seq: 10n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 0n },
      { seq: 20n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 10n },
    ])

    expect(getAgentMessages).toHaveBeenCalledTimes(2)
    expect(getAgentMessages.mock.calls[0]![1]).toEqual({
      agentId: 'a-warm',
      lookups: [
        { seq: 10n, precedingRows: 0 },
        { seq: 20n, precedingRows: 0 },
      ],
    })
    expect(getAgentMessages.mock.calls[1]![1]).toEqual({
      agentId: 'a-warm',
      lookups: [
        { seq: 20n, precedingRows: 0 },
      ],
    })
    expect(chatViewState.props!.timeline!.labelFor(10n)).toBe('first prompt')
    expect(chatViewState.props!.timeline!.labelFor(20n)).toBe('second prompt')
  })

  it('queues warmLabels requests while the message resolver is absent and flushes them once it appears', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const [activeWorkspace, setActiveWorkspace] = createSignal<{ id: string } | null>(null)
    s.addAgent('a-pending-labels', tileId, 'Agent Pending', 'worker-1')
    renderRenderer(s, tileId, { activeWorkspace })

    expect(chatViewState.props!.messageContext).toBeUndefined()

    const msg10 = makeMessage({
      id: 'm10',
      source: MessageSource.USER,
      seq: 10n,
      content: rawContent({ content: 'queued first' }),
    })
    const msg20 = makeMessage({
      id: 'm20',
      source: MessageSource.USER,
      seq: 20n,
      content: rawContent({ content: 'queued second' }),
    })
    const msg30 = makeMessage({
      id: 'm30',
      source: MessageSource.USER,
      seq: 30n,
      content: rawContent({ content: 'queued later' }),
    })
    getAgentMessages
      .mockResolvedValueOnce({
        messages: [msg10, msg20],
        servedLookups: 2,
      })
      .mockResolvedValueOnce({
        messages: [msg30],
        servedLookups: 1,
      })

    await chatViewState.props!.timeline!.warmLabels([
      { seq: 10n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 0n },
    ])
    await chatViewState.props!.timeline!.warmLabels([
      { seq: 20n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 10n },
    ])
    expect(getAgentMessages).not.toHaveBeenCalled()

    // Resolver appears -> both queued requests flush in one batch.
    setActiveWorkspace({ id: s.workspaceId })
    await waitFor(() => {
      expect(getAgentMessages).toHaveBeenCalledTimes(1)
    })
    expect(getAgentMessages.mock.calls[0]![1]).toEqual({
      agentId: 'a-pending-labels',
      lookups: [
        { seq: 10n, precedingRows: 0 },
        { seq: 20n, precedingRows: 0 },
      ],
    })
    await waitFor(() => {
      expect(chatViewState.props!.timeline!.labelFor(10n)).toBe('queued first')
      expect(chatViewState.props!.timeline!.labelFor(20n)).toBe('queued second')
    })

    // Resolver disappears and reappears after the queue was drained -> still subscribed.
    setActiveWorkspace(null)
    await chatViewState.props!.timeline!.warmLabels([
      { seq: 30n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 20n },
    ])
    expect(getAgentMessages).toHaveBeenCalledTimes(1)

    setActiveWorkspace({ id: s.workspaceId })
    await waitFor(() => {
      expect(getAgentMessages).toHaveBeenCalledTimes(2)
    })
    await waitFor(() => {
      expect(chatViewState.props!.timeline!.labelFor(30n)).toBe('queued later')
    })
  })

  it('queues label warm requests while tab workerId is empty and flushes once workerId arrives', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    // Start with empty workerId on an active workspace (resolver exists, workerId is '').
    s.addAgent('a-empty-wid', tileId, 'Agent NoWid', '')
    renderRenderer(s, tileId)

    const msg10 = makeMessage({
      id: 'm10',
      source: MessageSource.USER,
      seq: 10n,
      content: rawContent({ content: 'after workerId arrives' }),
    })
    getAgentMessages.mockResolvedValueOnce({
      messages: [msg10],
      servedLookups: 1,
    })

    await chatViewState.props!.timeline!.warmLabels([
      { seq: 10n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 0n },
    ])
    expect(getAgentMessages).not.toHaveBeenCalled()

    // Populate workerId on the tab -> queued request must flush automatically.
    s.addAgent('a-empty-wid', tileId, 'Agent NoWid', 'worker-1')
    await waitFor(() => {
      expect(getAgentMessages).toHaveBeenCalledTimes(1)
    })
    await waitFor(() => {
      expect(chatViewState.props!.timeline!.labelFor(10n)).toBe('after workerId arrives')
    })
  })

  it('maps empty readAt to undefined and ISO timestamps to ms in readPosition.get, and tracks archived state in enabled', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const [archived, setArchived] = createSignal(false)
    s.addAgent('a-rp', tileId, 'Agent RP', 'worker-1')
    renderRenderer(s, tileId, { isActiveWorkspaceArchived: archived })

    expect(chatViewState.props!.timeline!.readPosition.enabled).toBe(true)
    setArchived(true)
    expect(chatViewState.props!.timeline!.readPosition.enabled).toBe(false)

    getAgentReadPosition.mockResolvedValueOnce({ seq: 4n, readAt: '' })
    expect(await chatViewState.props!.timeline!.readPosition.get()).toEqual({
      seq: 4n,
      readAtMs: undefined,
    })

    const iso = '2026-11-26T13:02:00.000Z'
    getAgentReadPosition.mockResolvedValueOnce({ seq: 9n, readAt: iso })
    expect(await chatViewState.props!.timeline!.readPosition.get()).toEqual({
      seq: 9n,
      readAtMs: Date.parse(iso),
    })
  })

  it('seeds readPosition from AgentStateLevel without GetAgentReadPosition and advances reactively without remounting or moving backward', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const initialAt = 1_700_000_000_000
    const laterAt = initialAt + 600_000
    s.addAgent('a-sync-rp', tileId, 'Agent Sync RP', 'worker-1')
    s.metadata.patch('a-sync-rp', {
      readSeq: 5n,
      readAtMs: BigInt(initialAt),
    })
    renderRenderer(s, tileId)

    // Seeded from AgentStateLevel: readPosition.get resolves locally with zero GetAgentReadPosition RPC.
    expect(chatViewState.props!.timeline!.readPosition.synced).toEqual({
      seq: 5n,
      readAtMs: initialAt,
    })
    expect(await chatViewState.props!.timeline!.readPosition.get()).toEqual({
      seq: 5n,
      readAtMs: initialAt,
    })
    expect(getAgentReadPosition).not.toHaveBeenCalled()

    // Wire a real createReadPosition consumer to verify the unread divider advances reactively without remounting.
    const { createReadPosition } = await import('~/components/chat/timeline/readPosition')
    await createRoot(async (dispose) => {
      const rp = createReadPosition({
        get: () => chatViewState.props!.timeline!.readPosition.get(),
        advance: seq => chatViewState.props!.timeline!.readPosition.advance(seq),
        seenSeq: () => 5n,
        maxSeq: () => 20n,
        enabled: () => chatViewState.props!.timeline!.readPosition.enabled,
        shown: () => true,
        synced: () => chatViewState.props!.timeline!.readPosition.synced,
        now: () => laterAt,
      })
      await Promise.resolve()
      await Promise.resolve()
      expect(rp.returnPoint()).toEqual({ seq: 5n, atMs: initialAt })

      // Remote AgentStateLevel advances readSeq from 5 -> 12.
      s.metadata.patch('a-sync-rp', {
        readSeq: 12n,
        readAtMs: BigInt(laterAt),
      })
      await Promise.resolve()
      expect(chatViewState.props!.timeline!.readPosition.synced).toEqual({
        seq: 12n,
        readAtMs: laterAt,
      })
      expect(rp.returnPoint()).toEqual({ seq: 12n, atMs: laterAt })

      // Stale AgentStateLevel with readSeq=8 must not regress synced or the unread divider.
      s.metadata.patch('a-sync-rp', {
        readSeq: 8n,
        readAtMs: BigInt(initialAt),
      })
      await Promise.resolve()
      expect(chatViewState.props!.timeline!.readPosition.synced).toEqual({
        seq: 12n,
        readAtMs: laterAt,
      })
      expect(rp.returnPoint()).toEqual({ seq: 12n, atMs: laterAt })

      // Local advance preserves plain-closure workerId and monotonic watermark.
      await chatViewState.props!.timeline!.readPosition.advance(15n)
      expect(advanceAgentReadPosition).toHaveBeenCalledWith('worker-1', { agentId: 'a-sync-rp', seq: 15n })
      expect(await chatViewState.props!.timeline!.readPosition.get()).toEqual({
        seq: 15n,
        readAtMs: laterAt,
      })
      dispose()
    })
  })

  it('routes stepFocusedChat, toggleFocusedChatOutline, and backFocusedChat to the focused agent tab only', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    s.addFile('f1', tileId)
    s.layoutStore.setFocusedTile(tileId, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    let renderer!: ReturnType<typeof createTileRenderer>
    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, {
      onRenderer: (r) => { renderer = r },
    })

    const step = vi.fn()
    const toggleOutline = vi.fn()
    const navigateBack = vi.fn()
    chatViewState.props!.onScrollApiReady!({
      readHistoryIntent: () => undefined,
      getScrollState: () => undefined,
      startupBannerVisible: () => false,
      forceScrollToBottom: vi.fn(),
      noteScrollRange: vi.fn(),
      pageScroll: vi.fn(),
      step,
      toggleOutline,
      isOutlineOpen: () => false,
      navigateBack,
      noteReaderInput: vi.fn(),
    })

    renderer.stepFocusedChat('prompt', -1)
    renderer.toggleFocusedChatOutline()
    renderer.backFocusedChat()
    expect(step).toHaveBeenCalledWith('prompt', -1)
    expect(toggleOutline).toHaveBeenCalledTimes(1)
    expect(navigateBack).toHaveBeenCalledTimes(1)

    // Switch focus to a non-agent tab -> commands do nothing.
    s.selection.setActiveById(TabType.FILE, 'f1')
    renderer.stepFocusedChat('error', 1)
    renderer.toggleFocusedChatOutline()
    renderer.backFocusedChat()
    expect(step).toHaveBeenCalledTimes(1)
    expect(toggleOutline).toHaveBeenCalledTimes(1)
    expect(navigateBack).toHaveBeenCalledTimes(1)
  })

  it.each([
    {
      name: 'onSendMessage',
      kind: 'queue' as const,
      op: 'sendMessage' as const,
      args: ['hello', undefined, ''],
    },
    {
      name: 'onControlAnswer',
      kind: 'agent' as const,
      op: 'handleControlAnswer' as const,
      args: ['req-1', 'yes'],
    },
    {
      name: 'onRetryPendingSend',
      kind: 'queue' as const,
      op: 'retryPendingMessage' as const,
      args: ['retry', undefined, ''],
    },
    {
      name: 'onRetryQueueItem',
      kind: 'queue' as const,
      op: 'retryQueueItem' as const,
      args: [
        'a1',
        { inputId: 'q1' },
        false,
      ],
    },
    {
      name: 'onSteerQueueItem',
      kind: 'queue' as const,
      op: 'steerQueueItem' as const,
      args: [
        'a1',
        { inputId: 'q1' },
      ],
    },
    {
      name: 'onPreemptQueueItem',
      kind: 'queue' as const,
      op: 'preemptQueueItem' as const,
      args: [
        'a1',
        { inputId: 'q1' },
      ],
    },
    {
      name: 'onRetryTurn',
      kind: 'agent' as const,
      op: 'handleRetryTurn' as const,
      args: ['turn-1', 'gpt-5'],
    },
  ])('wraps $name to call noteReaderInput before the underlying handler and pass args/result through', ({ name, kind, op, args }) => {
    const order: string[] = []
    const sentinel = Symbol(name)
    const underlying = vi.fn((..._a: unknown[]) => {
      order.push('handler')
      return sentinel
    })
    if (kind === 'queue')
      queueOpsSpyState.overrides = { [op]: underlying }

    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    s.layoutStore.setFocusedTile(tileId, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, {
      withComposer: true,
      ...(op === 'handleControlAnswer'
        ? { handleControlAnswer: underlying }
        : {}),
      ...(op === 'handleRetryTurn'
        ? { handleRetryTurn: underlying }
        : {}),
    })

    const wrapped = (editorPanelState.props as unknown as Record<string, (...a: unknown[]) => unknown>)[name]!

    // Before ChatView has registered its scroll API: still forwards args and returns result.
    expect(wrapped(...args)).toBe(sentinel)
    if (op === 'handleRetryTurn')
      expect(underlying).toHaveBeenLastCalledWith('a1', ...args)
    else
      expect(underlying).toHaveBeenLastCalledWith(...args)

    order.length = 0
    const noteReaderInput = vi.fn(() => {
      order.push('noteReaderInput')
    })
    chatViewState.props!.onScrollApiReady!({
      readHistoryIntent: () => undefined,
      getScrollState: () => undefined,
      startupBannerVisible: () => false,
      forceScrollToBottom: vi.fn(),
      noteScrollRange: vi.fn(),
      pageScroll: vi.fn(),
      step: vi.fn(),
      toggleOutline: vi.fn(),
      isOutlineOpen: () => false,
      navigateBack: vi.fn(),
      noteReaderInput,
    })

    expect(wrapped(...args)).toBe(sentinel)
    expect(order).toEqual(['noteReaderInput', 'handler'])
  })

  it('forwards onDirectInput to queueOps for advanceFocusedInputQueue without calling it from withReaderInput on agentOps stubs', async () => {
    const onDirectInput = vi.fn()
    const handleControlAnswer = vi.fn()
    const handleApproveAutoReviewDenial = vi.fn(async () => {})
    advanceAgentInputQueue.mockResolvedValueOnce({ snapshot: undefined })

    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    s.metadata.patch('a1', { agentStatus: AgentStatus.ACTIVE })
    s.layoutStore.setFocusedTile(tileId, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const agentInputQueueStore = createAgentInputQueueStore()
    agentInputQueueStore.apply('a1', create(AgentInputQueueSnapshotSchema, {
      revision: 1n,
      pauseReason: AgentInputQueuePauseReason.MANUAL,
    }))
    let renderer!: ReturnType<typeof createTileRenderer>
    renderRenderer(s, tileId, {
      withComposer: true,
      agentInputQueueStore,
      onDirectInput,
      handleControlAnswer,
      handleApproveAutoReviewDenial,
      onRenderer: (r) => { renderer = r },
    })

    // agentOps owns direct-input promotion for control answers and denial approvals, not TileRenderer.
    void editorPanelState.props!.onControlAnswer?.(testControlRequest({
      requestId: 'req-1',
      agentId: 'a1',
    }), { kind: 'record' })
    void chatViewState.props!.agentLifecycle?.onApproveAutoReviewDenial?.('msg-1', 'rev-1')
    expect(onDirectInput).not.toHaveBeenCalled()

    // TileRenderer forwards onDirectInput into queueOps, so advanceFocusedInputQueue triggers it.
    await renderer.advanceFocusedInputQueue()
    expect(onDirectInput).toHaveBeenCalledTimes(1)
    expect(onDirectInput.mock.calls[0]?.[0]?.id).toBe('a1')
  })

  it('does not call noteReaderInput for unwrapped handlers (onDeleteQueueItem, onInterrupt)', () => {
    const deleteSpy = vi.fn()
    const interruptSpy = vi.fn()
    queueOpsSpyState.overrides = { deleteQueueItem: deleteSpy }

    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    s.layoutStore.setFocusedTile(tileId, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, { withComposer: true, handleInterrupt: interruptSpy })

    const noteReaderInput = vi.fn()
    chatViewState.props!.onScrollApiReady!({
      readHistoryIntent: () => undefined,
      getScrollState: () => undefined,
      startupBannerVisible: () => false,
      forceScrollToBottom: vi.fn(),
      noteScrollRange: vi.fn(),
      pageScroll: vi.fn(),
      step: vi.fn(),
      toggleOutline: vi.fn(),
      isOutlineOpen: () => false,
      navigateBack: vi.fn(),
      noteReaderInput,
    })

    void editorPanelState.props!.onDeleteQueueItem?.('a1', { inputId: 'q1' } as never)
    void editorPanelState.props!.onInterrupt?.()
    expect(deleteSpy).toHaveBeenCalledTimes(1)
    expect(interruptSpy).toHaveBeenCalledTimes(1)
    expect(noteReaderInput).not.toHaveBeenCalled()
  })

  it('suppresses composer auto-focus while the focused agent outline is open', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    s.layoutStore.setFocusedTile(tileId, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    let outlineOpen = false
    let renderer!: ReturnType<typeof createTileRenderer>
    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, {
      withComposer: true,
      onRenderer: (r) => { renderer = r },
    })

    chatViewState.props!.onScrollApiReady!({
      readHistoryIntent: () => undefined,
      getScrollState: () => undefined,
      startupBannerVisible: () => false,
      forceScrollToBottom: vi.fn(),
      noteScrollRange: vi.fn(),
      pageScroll: vi.fn(),
      step: vi.fn(),
      toggleOutline: vi.fn(),
      isOutlineOpen: () => outlineOpen,
      navigateBack: vi.fn(),
      noteReaderInput: vi.fn(),
    })

    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(false)
    requestPromptFocus(editorPanelState.props!.agentId)
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(true)
    endFocusRequest()
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(false)
    expect(renderer.isFocusedChatOutlineOpen()).toBe(false)
    outlineOpen = true
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(true)
    expect(renderer.isFocusedChatOutlineOpen()).toBe(true)
    outlineOpen = false
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(false)
    expect(renderer.isFocusedChatOutlineOpen()).toBe(false)
  })

  it('wires mobile tabBarElement to overlay state and keeps app-menu-trigger when no workspace is mutatable', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const mobileOverlay = createMobileOverlayState()

    renderRenderer(s, tileId, {
      isMobileLayout: () => true,
      isActiveWorkspaceMutatable: () => false,
      activeWorkspace: () => null,
      mobileOverlay,
      renderMobileTabBar: true,
    })

    expect(screen.getByTestId('app-menu-trigger')).toBeInTheDocument()
    expect(screen.queryByTestId('collapsed-new-tab-button')).toBeNull()

    const leftBtn = screen.getByRole('button', { name: 'Toggle Workspaces' })
    const rightBtn = screen.getByRole('button', { name: 'Toggle Files' })
    expect(leftBtn).toHaveAttribute('aria-expanded', 'false')
    expect(rightBtn).toHaveAttribute('aria-expanded', 'false')

    fireEvent.click(leftBtn)
    expect(mobileOverlay.overlay()).toBe('left')
    expect(leftBtn).toHaveAttribute('aria-expanded', 'true')
    expect(rightBtn).toHaveAttribute('aria-expanded', 'false')

    fireEvent.click(rightBtn)
    expect(mobileOverlay.overlay()).toBe('right')
    expect(leftBtn).toHaveAttribute('aria-expanded', 'false')
    expect(rightBtn).toHaveAttribute('aria-expanded', 'true')
  })

  it('suppresses composer and terminal auto-focus while a mobile overlay is open on mobile layout only', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    s.addTerminal('t1', tileId)
    s.layoutStore.setFocusedTile(tileId, s.workspaceId)
    s.selection.setActiveById(TabType.AGENT, 'a1')
    const mobileOverlay = createMobileOverlayState()
    const [mobile, setMobile] = createSignal(true)

    renderRenderer(s, tileId, {
      isMobileLayout: mobile,
      mobileOverlay,
      withComposer: true,
    })
    // Visit t1 so its lazy-mounted terminal pane stays warm while a1 is active.
    s.selection.setActiveById(TabType.TERMINAL, 't1')
    s.selection.setActiveById(TabType.AGENT, 'a1')

    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(false)
    expect(terminalViewState.props!.tabEditing!()).toBe(false)
    mobileOverlay.openDrawer('left')
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(true)
    expect(terminalViewState.props!.tabEditing!()).toBe(true)
    mobileOverlay.openDrawer('right')
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(true)
    expect(terminalViewState.props!.tabEditing!()).toBe(true)
    mobileOverlay.toggleSheet()
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(true)
    expect(terminalViewState.props!.tabEditing!()).toBe(true)

    // Desktop layout ignores stale mobile overlay state.
    setMobile(false)
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(false)
    expect(terminalViewState.props!.tabEditing!()).toBe(false)

    setMobile(true)
    mobileOverlay.closeAll()
    expect(editorPanelState.props!.suppressAutoFocus!()).toBe(false)
    expect(terminalViewState.props!.tabEditing!()).toBe(false)
  })
})

describe('browser and artifact integration wiring', () => {
  it('focuses an existing Browser tab or opens a new one from ArtifactTabView provenance', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'art-1',
      tileId,
      position: 'b',
      workerId: 'worker-1',
    })
    s.metadata.patch('art-1', {
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'shot', revisionId: 'rev-1' },
        source: {
          reference: { case: 'tabId', value: 'art-1' },
        },
      }),
    })
    s.selection.setActive(s.view.getArtifactTab('art-1')!)
    const onOpenBrowserTab = vi.fn()
    const handleTabSelect = vi.fn()
    const onRevealArtifactOrigin = vi.fn()
    artifactViewState.props = undefined
    renderRenderer(s, tileId, { onOpenBrowserTab, handleTabSelect, onRevealArtifactOrigin })
    await screen.findByTestId('artifact-reader')

    artifactViewState.props!.onOpenProvenanceInBrowser!(create(ArtifactBrowserProvenanceSchema, {
      tabId: 'b1',
      sanitizedUrl: 'http://localhost:5173/form.html',
    }))
    expect(onRevealArtifactOrigin).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'b1' }))
    expect(handleTabSelect).not.toHaveBeenCalled()
    expect(onOpenBrowserTab).not.toHaveBeenCalled()

    artifactViewState.props!.onOpenProvenanceInBrowser!(create(ArtifactBrowserProvenanceSchema, {
      tabId: 'closed-browser-tab',
      sanitizedUrl: 'http://localhost:5173/missing',
    }))
    expect(onOpenBrowserTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      hostWorkerId: 'worker-1',
      url: 'http://localhost:5173/missing',
    }))

    // Closed offline preview tabs have synthetic hostnames that an online Browser tab would reject with 403.
    onOpenBrowserTab.mockClear()
    toastSpies.warn.mockClear()
    for (const syntheticUrl of [
      'http://doc-abc.doc.leapmux.invalid/index.html',
      'http://doc-xyz.doc.leapmux.internal/diagram.svg',
    ]) {
      artifactViewState.props!.onOpenProvenanceInBrowser!(create(ArtifactBrowserProvenanceSchema, {
        tabId: 'closed-offline-tab',
        sanitizedUrl: syntheticUrl,
      }))
    }
    expect(onOpenBrowserTab).not.toHaveBeenCalled()
    expect(toastSpies.warn.mock.calls).toEqual([
      ['Cannot reopen offline preview. The originating offline preview tab is closed.'],
      ['Cannot reopen offline preview. The originating offline preview tab is closed.'],
    ])
  })

  it('opens the file snapshot on its Worker with the current directory and only the file name as title', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addFile('report', tileId)
    const onOpenBrowserTab = vi.fn()
    renderRenderer(s, tileId, { onOpenBrowserTab })
    await screen.findByTestId('file-viewer')
    s.metadata.patch('report', { filePath: 'C:\\Repo\\docs\\report.htm', workingDir: 'C:\\Repo' })
    const content = new TextEncoder().encode('<p>서울</p>')
    fileViewerState.props!.onOpenInOfflineBrowserTab!(content)
    expect(onOpenBrowserTab).toHaveBeenCalledExactlyOnceWith({
      hostWorkerId: 'worker-1',
      workingDir: 'C:\\Repo',
      offline: true,
      initialDocument: {
        source: {
          case: 'inline',
          value: { content, mediaType: 'text/html' },
        },
        title: 'report.htm',
      },
    })
  })

  it('opens an offline Browser tab from ArtifactTabView and from BrowserPane offline artifact launchpad', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    s.metadata.patch('b1', { browserOffline: true })
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'art-html',
      tileId,
      position: 'b',
      workerId: 'worker-1',
    })
    const artAddress = create(ArtifactAddressSchema, {
      ref: { artifactId: 'html-1', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'art-html' },
      },
    })
    s.metadata.patch('art-html', { artifactAddress: artAddress })
    s.selection.setActive(s.view.getArtifactTab('art-html')!)

    const onOpenBrowserTab = vi.fn()
    artifactViewState.props = undefined
    renderRenderer(s, tileId, { onOpenBrowserTab })
    await screen.findByTestId('artifact-reader')

    artifactViewState.props!.onOpenInOfflineBrowserTab!({
      address: artAddress,
      title: 'Canvas Preview',
    })
    expect(onOpenBrowserTab).toHaveBeenCalledWith(expect.objectContaining({
      hostWorkerId: 'worker-1',
      offline: true,
      initialDocument: expect.objectContaining({
        source: { case: 'address', value: artAddress },
        title: 'Canvas Preview',
      }),
    }))

    s.selection.setActive(s.view.getBrowserTab('b1')!)
    await screen.findByTestId('browser-pane-stub')
    expect(browserPaneMounts.props?.offline).toBe(true)
    onOpenBrowserTab.mockClear()
    browserPaneMounts.props!.onOpenOfflineArtifact!({
      latest: {
        revision: {
          ref: { artifactId: 'html-2', revisionId: 'rev-3' },
          title: 'Start Page HTML',
          fileName: 'start.html',
        },
      },
    } as never)
    expect(onOpenBrowserTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      hostWorkerId: 'worker-1',
      offline: true,
      initialDocument: expect.objectContaining({
        title: 'Start Page HTML',
        source: {
          case: 'address',
          value: expect.objectContaining({
            $typeName: 'leapmux.v1.ArtifactAddress',
            ref: expect.objectContaining({ artifactId: 'html-2', revisionId: 'rev-3' }),
            source: expect.objectContaining({
              reference: { case: 'library', value: true },
            }),
          }),
        },
      }),
    }))
  })

  it('focuses an existing Browser tab from ChatView onFocusBrowserTab', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    s.addAgent('a1', tileId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const handleTabSelect = vi.fn()
    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, { handleTabSelect })
    expect(chatViewState.props?.onFocusBrowserTab).toBeTypeOf('function')

    chatViewState.props!.onFocusBrowserTab!('b1')
    expect(handleTabSelect).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'b1' }))
  })

  it('wires ChatView onSavePickCrop to the Browser tab Worker, invalidates history, warns when missing, and omits when archived', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    // Agent lives on worker-1 while Browser tab b1 lives on worker-2 (cross-Worker targeting).
    s.addBrowser('b1', tileId, 'worker-2')
    s.addAgent('a1', tileId, 'Agent', 'worker-1')
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const publishedView = create(ArtifactRevisionViewSchema, {
      source: {
        reference: { case: 'library', value: true },
      },
      revision: create(ArtifactRevisionSchema, {
        ref: { artifactId: 'art-crop', revisionId: 'rev-1' },
        title: 'Save button crop',
        ordinal: 1n,
      }),
    })
    publishArtifact.mockResolvedValueOnce(publishedView)

    const onOpenArtifact = vi.fn()
    const onHistoryChange = vi.fn()
    onTestFinished(onArtifactHistoryChange('worker-2', 'art-crop', onHistoryChange))

    const [archived, setArchived] = createSignal(false)
    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, {
      onOpenArtifact,
      isActiveWorkspaceArchived: archived,
    })

    expect(chatViewState.props?.onSavePickCrop).toBeTypeOf('function')
    await chatViewState.props!.onSavePickCrop!('b1', 'pick-1')

    expect(publishArtifact).toHaveBeenCalledExactlyOnceWith('worker-2', expect.objectContaining({
      workingDir: '/repo',
      browserCapture: {
        target: { tabId: 'b1', pageId: '' },
        capture: { case: 'pickId', value: 'pick-1' },
      },
    }))
    await waitFor(() => expect(onHistoryChange).toHaveBeenCalledOnce())

    expect(toastSpies.info).toHaveBeenCalledWith(
      'Saved element crop to Artifacts',
      expect.objectContaining({ label: 'Open Artifact' }),
    )
    const toastAction = toastSpies.info.mock.calls.at(-1)?.[1] as { run: () => void } | undefined
    toastAction?.run()
    expect(onOpenArtifact).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        ref: expect.objectContaining({ artifactId: 'art-crop', revisionId: 'rev-1' }),
      }),
      expect.objectContaining({
        workerId: 'worker-2',
        workspaceId: s.workspaceId,
        tileId,
        title: 'Save button crop',
      }),
    )

    // Closed or missing browser tab warns without calling publishArtifact.
    publishArtifact.mockClear()
    await chatViewState.props!.onSavePickCrop!('missing-tab', 'pick-2')
    expect(publishArtifact).not.toHaveBeenCalled()
    expect(toastSpies.warn).toHaveBeenCalledWith('Cannot save element crop. The originating browser tab is no longer open.')

    // Archived workspace omits onSavePickCrop on ChatView.
    setArchived(true)
    await waitFor(() => expect(chatViewState.props?.onSavePickCrop).toBeUndefined())
  })

  it('keeps ChatView messageContext and onApproveAutoReviewDenial stable across metadata patches', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a2', tileId, 'Agent 2', 'worker-1')
    s.addAgent('a1', tileId, 'Agent 1', 'worker-1')
    s.selection.setActiveById(TabType.AGENT, 'a1')

    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId)

    const props = chatViewState.props!
    expect(props.agentId).toBe('a1')
    expect(props.messageContext).toBeDefined()
    expect(props.agentLifecycle?.onApproveAutoReviewDenial).toBeTypeOf('function')

    const initialResolver = props.messageContext
    const initialApprove = props.agentLifecycle!.onApproveAutoReviewDenial
    let messageContextRuns = 0
    let approveRuns = 0

    createRoot((dispose) => {
      onTestFinished(dispose)
      createEffect(() => {
        void props.messageContext
        messageContextRuns++
      })
      createEffect(() => {
        void props.agentLifecycle?.onApproveAutoReviewDenial
        approveRuns++
      })
    })

    expect(messageContextRuns).toBe(1)
    expect(approveRuns).toBe(1)

    // Patch the active agent's read position and a sibling tab's title.
    s.metadata.patch('a1', { readSeq: 42n, readAtMs: 1_700_000_000_000n })
    s.metadata.patch('a2', { title: 'Agent 2 updated' })

    expect(props.messageContext).toBe(initialResolver)
    expect(props.agentLifecycle?.onApproveAutoReviewDenial).toBe(initialApprove)
    expect(messageContextRuns).toBe(1)
    expect(approveRuns).toBe(1)

    // Dropping out of ACTIVE clears approval and returning restores the same callback.
    s.metadata.patch('a1', { agentStatus: AgentStatus.INACTIVE })
    expect(props.agentLifecycle?.onApproveAutoReviewDenial).toBeUndefined()
    expect(approveRuns).toBe(2)

    s.metadata.patch('a1', { agentStatus: AgentStatus.ACTIVE })
    expect(props.agentLifecycle?.onApproveAutoReviewDenial).toBe(initialApprove)
    expect(approveRuns).toBe(3)
    expect(messageContextRuns).toBe(1)
  })

  it('warns when ChatView onFocusBrowserTab targets a closed tab and reveals cross-workspace tabs', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addBrowser('b1', tileId)
    s.addAgent('a1', tileId)
    s.selection.setActiveById(TabType.AGENT, 'a1')

    const onRevealArtifactOrigin = vi.fn()
    const handleTabSelect = vi.fn()
    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, { handleTabSelect, onRevealArtifactOrigin })

    chatViewState.props!.onFocusBrowserTab!('closed-tab')
    expect(toastSpies.warn).toHaveBeenCalledWith('The originating browser tab is no longer open.')

    chatViewState.props!.onFocusBrowserTab!('b1')
    expect(onRevealArtifactOrigin).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'b1' }))
  })

  it('pairs onSavePickCrop artifact open with the chat pane workspace rather than a cross-workspace Browser tab', async () => {
    const harness = installTestLayoutBridge()
    seedWorkspace(harness, 'ws-other', 'other-root')
    const s = createSetup(harness)
    const tileId = s.layoutStore.focusedTileId()!
    // Browser tab lives in another workspace (`ws-other`), while chat pane is in `s.workspaceId`.
    s.addBrowser('b-other', 'other-root', 'worker-2')
    s.metadata.patch('b-other', { workingDir: '/other-repo', browserUrl: 'http://localhost:5173/' })
    s.addAgent('a1', tileId, 'Agent', 'worker-1')
    s.selection.setActiveById(TabType.AGENT, 'a1')

    publishArtifact.mockResolvedValueOnce(create(ArtifactRevisionViewSchema, {
      source: {
        reference: { case: 'library', value: true },
      },
      revision: create(ArtifactRevisionSchema, {
        ref: { artifactId: 'art-cross', revisionId: 'rev-1' },
        title: 'Cross-workspace crop',
        ordinal: 1n,
      }),
    }))
    const onOpenArtifact = vi.fn()
    chatViewState.suppressScrollApi = true
    renderRenderer(s, tileId, { onOpenArtifact })

    await chatViewState.props!.onSavePickCrop!('b-other', 'pick-cross')
    const toastAction = toastSpies.info.mock.calls.at(-1)?.[1] as { run: () => void } | undefined
    toastAction?.run()
    expect(onOpenArtifact).toHaveBeenCalledExactlyOnceWith(
      expect.anything(),
      expect.objectContaining({
        workerId: 'worker-2',
        workspaceId: s.workspaceId,
        tileId,
      }),
    )
  })

  it('allows BrowserPane onShowAgent in a split-tile layout when the Browser tab is visible in a non-active tile', async () => {
    const s = createSetup()
    const initialTile = s.layoutStore.focusedTileId()!
    const tileB = s.layoutStore.splitTile(initialTile, 'horizontal')!
    const tileA = s.layoutStore.owner().findHeirTile(tileB)!
    s.addBrowser('b1', tileA)
    s.addAgent('a1', tileB)
    // Tile A displays b1, Tile B displays a1, and workspace active tab is a1 (not b1).
    s.selection.setActive(s.view.getBrowserTab('b1')!)
    s.selection.setActive(s.view.getAgentTab('a1')!)

    const handleTabSelect = vi.fn()
    renderRenderer(s, tileA, {
      handleTabSelect,
      extraTileIds: [tileB],
    })
    await screen.findByTestId('browser-pane-stub')

    browserPaneMounts.props!.onShowAgent('a1')
    expect(handleTabSelect).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'a1' }))
  })

  it('skips workerBrowserInfoStore.browserInfo for offline Workers and archived workspaces', () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addAgent('a1', tileId, 'Agent', 'worker-off')
    const workerOnline = createWorkerOnlineStore()
    workerOnline.setOnline('worker-off', false)
    const infoSpy = vi.spyOn(workerBrowserInfoStore, 'browserInfo').mockReturnValue(undefined)
    try {
      const first = renderRenderer(s, tileId, { workerOnline })
      expect(infoSpy).not.toHaveBeenCalled()
      first.unmount()

      workerOnline.setOnline('worker-off', true)
      renderRenderer(s, tileId, {
        workerOnline,
        isActiveWorkspaceMutatable: () => false,
      })
      expect(infoSpy).not.toHaveBeenCalled()
    }
    finally {
      infoSpy.mockRestore()
    }
  })

  it('removes revision metadata with the Worker payload and keeps the local artifact view mode', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const id = 'art-1'
    addTestTab({ type: TabType.ARTIFACT, id, tileId, position: 'a', workerId: 'w-1' })
    const artifactAddress = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-family', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: id } },
    })
    s.metadata.patchPayload(id, { hydrated: true, artifactAddress }, {
      source: { workerId: 'w-1', type: TabType.ARTIFACT },
    })
    s.metadata.patch(id, { artifactViewMode: 'source' })
    s.selection.setActive(s.view.getArtifactTab(id)!)
    renderRenderer(s, tileId)
    await screen.findByTestId('artifact-reader')
    artifactViewState.props!.onRevisionMeta!({ title: 'Spec', originAgentId: 'agent-a', ordinal: 1n, workingDir: '' })
    expect(s.metadata.get(id)).toMatchObject({ title: 'Spec', artifactOriginAgentId: 'agent-a', artifactRevisionOrdinal: 1n })
    expect(s.metadata.getCachedTitle(id)).toBe('Spec')

    s.metadata.revokePayload('w-1', id, TabType.ARTIFACT, s.harness.bridge.speculativeState()!.tabs[id])
    expect(s.metadata.get(id)?.artifactViewMode).toBe('source')
    expect(s.metadata.get(id)?.title).toBeUndefined()
    expect(s.metadata.get(id)?.artifactOriginAgentId).toBeUndefined()
    expect(s.metadata.get(id)?.artifactRevisionOrdinal).toBeUndefined()
    expect(s.metadata.getCachedTitle(id)).toBeUndefined()
  })

  it('switches same-family artifact revisions in place without remounting ArtifactTabView and routes cross-family opens to onOpenArtifact', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-family', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'art-1' },
      },
    })
    const rev2 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-family', revisionId: 'rev-2' },
      source: {
        reference: { case: 'tabId', value: 'art-1' },
      },
    })
    const otherFamily = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-other', revisionId: 'rev-9' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'art-1',
      tileId,
      position: 'a',
      workerId: 'w-1',
    })
    s.metadata.patch('art-1', { artifactAddress: rev1 })
    s.selection.setActive(s.view.getArtifactTab('art-1')!)

    const onOpenArtifact = vi.fn()
    renderRenderer(s, tileId, { onOpenArtifact })

    await screen.findByTestId('artifact-reader')
    const mountsBefore = localLinkCaptures.artifactMounts

    artifactViewState.props!.onRevision(rev2)
    expect(onOpenArtifact).toHaveBeenCalledExactlyOnceWith(
      rev2,
      expect.objectContaining({
        workerId: 'w-1',
        workspaceId: s.workspaceId,
        tileId,
        targetTabId: 'art-1',
      }),
    )

    // Revision metadata sets originAgentId/ordinal; switching revision clears stale ordinal/origin, and empty originAgentId clears metadata.
    artifactViewState.props!.onRevisionMeta!({ title: 'Spec v1', originAgentId: 'agent-a', ordinal: 1n, workingDir: '' })
    expect(s.metadata.get('art-1')?.artifactOriginAgentId).toBe('agent-a')
    expect(s.metadata.get('art-1')?.artifactRevisionOrdinal).toBe(1n)

    // Updating the tab's revision in metadata keeps ArtifactTabView mounted and clears stale revision metadata.
    s.metadata.patch('art-1', { artifactAddress: rev2 })
    expect(localLinkCaptures.artifactMounts).toBe(mountsBefore)
    expect(artifactViewState.props!.address.ref?.revisionId).toBe('rev-2')
    expect(s.metadata.get('art-1')?.artifactRevisionOrdinal).toBeUndefined()
    expect(s.metadata.get('art-1')?.artifactOriginAgentId).toBeUndefined()

    artifactViewState.props!.onRevisionMeta!({ title: 'Spec v2', originAgentId: 'agent-a', ordinal: 2n, workingDir: '' })
    artifactViewState.props!.onRevisionMeta!({ title: 'Spec v2', originAgentId: '', ordinal: 2n, workingDir: '' })
    expect(s.metadata.get('art-1')?.artifactOriginAgentId).toBe('')

    // Promoting/opening a revision in a different artifact family also routes through onOpenArtifact with targetTabId.
    onOpenArtifact.mockClear()
    artifactViewState.props!.onRevision(otherFamily)
    expect(onOpenArtifact).toHaveBeenCalledExactlyOnceWith(
      otherFamily,
      expect.objectContaining({
        workerId: 'w-1',
        workspaceId: s.workspaceId,
        tileId,
        targetTabId: 'art-1',
      }),
    )
  })
})

describe('TileRenderer file review', () => {
  const CHECKOUT = repoKey('worker-1', '/repo')

  /** The checkout of another tile. */
  const OTHER = repoKey('worker-1', '/other')

  type StatusFile = MessageInitShape<typeof GitFileStatusEntrySchema>

  afterEach(() => {
    getGitFileStatus.mockReset()
  })

  /** The Worker answers the Git status of `/repo` with these files, and that of `/other` with none. */
  function answerStatus(...files: StatusFile[]) {
    getGitFileStatus.mockImplementation(async (_workerId, { path }) => create(GetGitFileStatusResponseSchema, {
      repoRoot: path,
      status: { toplevel: path, branch: 'feat' },
      files: path === '/repo'
        ? files
        : [],
    }))
  }

  async function renderFile(options: Pick<RenderRendererOptions, 'isActiveWorkspaceArchived' | 'workerOnline'> & { focused?: RepoKey } = {}) {
    resetReviewBases()
    listGitBranchChanges.mockResolvedValue(create(ListGitBranchChangesResponseSchema, { branch: 'feat', baseRef: 'main', files: [{ path: 'docs/readme.md', blobOid: 'b1', linesAdded: 2 }] }))
    listReviewMarks.mockResolvedValue(create(ListReviewMarksResponseSchema))
    listReviewDraftComments.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [] }))
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    createCanonicalTabPublisher(s.harness).publish(TabType.FILE, 'file-review', { workspaceId: s.workspaceId, tileId, workerId: 'worker-1', position: 'a' })
    s.metadata.patch('file-review', { title: 'readme.md', filePath: '/repo/docs/readme.md', workingDir: '/repo', gitToplevel: '/repo', fileBaseRef: 'refs/heads/opened' })
    s.selection.setActiveById(TabType.FILE, 'file-review')
    const repoGitStore = createRepoGitStore()
    repoGitStore.upsert(CHECKOUT, { workerId: 'worker-1', toplevel: '/repo', repoRoot: '/repo' })
    // The app gives the focus to a checkout before it draws a tile, and loads the status of that checkout.
    repoGitStore.setFocusedKey(options.focused ?? CHECKOUT)
    renderRenderer(s, tileId, { repoGitStore, ...options })
    await screen.findByTestId('file-viewer')
    const viewer = fileViewerState.props!
    return { viewer, repoGitStore }
  }

  it('gives the viewer the review of its file, once the branch is known', async () => {
    const { viewer, repoGitStore } = await renderFile()
    expect(viewer.review).toBeUndefined()
    repoGitStore.branches.watch(new Set([CHECKOUT]))
    await waitFor(() => expect(viewer.review?.marksSettled()).toBe(true))
    const review = viewer.review!
    expect(review.change()).toMatchObject({ path: 'docs/readme.md', blobOid: 'b1' })
    expect(review.state()).toBe('unviewed')
    expect(review.disabledReason()).toBeUndefined()

    // An event of the files loads the branch again, and the viewer keeps its review.
    await repoGitStore.branches.load(CHECKOUT)
    expect(viewer.review).toBe(review)
    review.refresh()
    await waitFor(() => expect(listGitBranchChanges).toHaveBeenCalledTimes(3))
  })

  it('turns the review off on a detached HEAD', async () => {
    const { viewer, repoGitStore } = await renderFile()
    listGitBranchChanges.mockResolvedValue(create(ListGitBranchChangesResponseSchema, { baseRef: 'main' }))
    repoGitStore.branches.watch(new Set([CHECKOUT]))
    await waitFor(() => expect(viewer.review?.disabledReason()).toBe('Check out a branch to review it.'))
  })

  it('keeps the review on while nobody knows the branch, because its list failed', async () => {
    const { viewer, repoGitStore } = await renderFile()
    listGitBranchChanges.mockRejectedValue(new ConnectError('This repository has no default base branch. Choose a base branch.', Code.FailedPrecondition))
    repoGitStore.branches.watch(new Set([CHECKOUT]))
    await waitFor(() => expect(viewer.review?.marksSettled()).toBe(true))
    expect(repoGitStore.branches.get(CHECKOUT)?.error).toBe('This repository has no default base branch. Choose a base branch.')
    expect(viewer.review!.disabledReason()).toBeUndefined()

    // An answer decides, until a later list fails: the user can have a branch by then.
    listGitBranchChanges.mockResolvedValue(create(ListGitBranchChangesResponseSchema, { baseRef: 'main' }))
    await repoGitStore.branches.load(CHECKOUT)
    expect(viewer.review!.disabledReason()).toBe('Check out a branch to review it.')
    listGitBranchChanges.mockRejectedValue(new ConnectError('This branch and main have no common history.', Code.FailedPrecondition))
    await repoGitStore.branches.load(CHECKOUT)
    expect(viewer.review!.disabledReason()).toBeUndefined()
  })

  const README_BOTH: StatusFile = { path: 'docs/readme.md', stagedStatus: GitFileStatusCode.MODIFIED, unstagedStatus: GitFileStatusCode.MODIFIED }

  it('gives the viewer the status of the checkout of its file, whichever checkout has the focus', async () => {
    answerStatus(README_BOTH)
    const { viewer, repoGitStore } = await renderFile()
    await repoGitStore.refresh('worker-1', '/repo')
    expect(viewer.gitFileStatus).toMatchObject(README_BOTH)
    expect(viewer.hasStagedAndUnstaged).toBe(true)

    await repoGitStore.refresh('worker-1', '/other')
    repoGitStore.setFocusedKey(OTHER)
    expect(viewer.gitFileStatus).toMatchObject(README_BOTH)
    expect(viewer.hasStagedAndUnstaged).toBe(true)

    // Another Worker can have a checkout at the same path.
    const elsewhere = repoKey('worker-2', '/repo')
    repoGitStore.upsert(elsewhere, { workerId: 'worker-2', toplevel: '/repo', files: [] })
    repoGitStore.setFocusedKey(elsewhere)
    expect(viewer.gitFileStatus).toMatchObject(README_BOTH)
  })

  it('tells a file without a change from a status that nobody knows yet', async () => {
    answerStatus({ path: 'other.md', unstagedStatus: GitFileStatusCode.MODIFIED })
    const { viewer, repoGitStore } = await renderFile()
    expect(viewer.gitFileStatus).toBeUndefined()
    expect(viewer.hasStagedAndUnstaged).toBe(false)
    // An event of the Worker states the branch, and no files.
    repoGitStore.applyWorkerGitRepo('worker-1', '/repo', create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'feat', modified: true }))
    expect(viewer.gitFileStatus).toBeUndefined()
    expect(getGitFileStatus, 'the app loads the status of the checkout with the focus').not.toHaveBeenCalled()

    await repoGitStore.refresh('worker-1', '/repo')
    expect(viewer.gitFileStatus).toBeNull()
  })

  it('loads the status of a shown file once, when its checkout has no focus and nobody asked before', async () => {
    answerStatus(README_BOTH)
    const { viewer, repoGitStore } = await renderFile({ focused: OTHER })
    await waitFor(() => expect(viewer.gitFileStatus).toMatchObject(README_BOTH))
    expect(getGitFileStatus).toHaveBeenCalledExactlyOnceWith('worker-1', { path: '/repo' })
    expect(repoGitStore.focusedKey()).toBe(OTHER)

    repoGitStore.setFocusedKey(CHECKOUT)
    repoGitStore.setFocusedKey(OTHER)
    expect(getGitFileStatus).toHaveBeenCalledOnce()
  })

  // An event of the Worker carries no files, and the app loads them again only for the checkout with the focus.
  it('loads the status of a shown file again after a commit and after an edit in its checkout without the focus', async () => {
    const event = (modified: boolean) => create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'feat', modified })
    answerStatus(README_BOTH)
    const { viewer, repoGitStore } = await renderFile({ focused: OTHER })
    await waitFor(() => expect(viewer.gitFileStatus).toMatchObject(README_BOTH))

    answerStatus()
    repoGitStore.applyWorkerGitRepo('worker-1', '/repo', event(false))
    // The last status stays until the answer arrives, so the base of the diff changes only once.
    expect(viewer.gitFileStatus).toMatchObject(README_BOTH)
    await waitFor(() => expect(viewer.gitFileStatus).toBeNull())
    expect(getGitFileStatus).toHaveBeenCalledTimes(2)

    answerStatus(README_BOTH)
    repoGitStore.applyWorkerGitRepo('worker-1', '/repo', event(true))
    await waitFor(() => expect(viewer.gitFileStatus).toMatchObject(README_BOTH))
    expect(getGitFileStatus).toHaveBeenCalledTimes(3)
    expect(repoGitStore.focusedKey()).toBe(OTHER)
  })

  it('waits for an offline Worker before it asks for the status', async () => {
    answerStatus(README_BOTH)
    const workerOnline = createWorkerOnlineStore()
    workerOnline.setOnline('worker-1', false)
    const { viewer } = await renderFile({ focused: OTHER, workerOnline })
    expect(getGitFileStatus).not.toHaveBeenCalled()
    workerOnline.setOnline('worker-1', true)
    await waitFor(() => expect(viewer.gitFileStatus).toMatchObject(README_BOTH))
  })

  it('asks once for a status that fails, and again when the focus moves', async () => {
    getGitFileStatus.mockRejectedValue(new Error('the channel closed'))
    const { viewer, repoGitStore } = await renderFile({ focused: OTHER })
    await waitFor(() => expect(getGitFileStatus).toHaveBeenCalledOnce())
    await settle()
    expect(repoGitStore.loading()).toBe(false)
    expect(getGitFileStatus).toHaveBeenCalledOnce()
    expect(viewer.gitFileStatus).toBeUndefined()
    answerStatus()
    repoGitStore.setFocusedKey(repoKey('worker-1', '/third'))
    await waitFor(() => expect(viewer.gitFileStatus).toBeNull())
    expect(getGitFileStatus).toHaveBeenCalledTimes(2)
  })

  it('uses the base that the tab was opened with only until this browser has a choice, also the default', async () => {
    const { viewer } = await renderFile()
    expect(viewer.baseRef).toBe('refs/heads/opened')
    setReviewBase(CHECKOUT, 'refs/heads/release/1.4')
    expect(viewer.baseRef).toBe('refs/heads/release/1.4')
    setReviewBase(CHECKOUT, '')
    expect(viewer.baseRef).toBeUndefined()
  })

  it('uses the default base once the base of its opening is gone, and keeps following the choice', async () => {
    const { viewer } = await renderFile()
    expect(viewer.baseRef).toBe('refs/heads/opened')
    viewer.onBaseGone!('refs/heads/opened')
    expect(viewer.baseRef).toBeUndefined()
    // The file tab changes no choice, because the other views of the checkout did not fail.
    expect(reviewBaseOf(CHECKOUT)).toBe('')
    expect(reviewBases()).toEqual({})
    setReviewBase(CHECKOUT, 'refs/heads/release/1.4')
    expect(viewer.baseRef).toBe('refs/heads/release/1.4')
    // `branchChanges` checks a choice, which can be gone for this file only for a moment.
    viewer.onBaseGone!('refs/heads/release/1.4')
    expect(viewer.baseRef).toBe('refs/heads/release/1.4')
  })

  it('offers no review in an archived workspace', async () => {
    const { viewer, repoGitStore } = await renderFile({ isActiveWorkspaceArchived: () => true })
    repoGitStore.branches.watch(new Set([CHECKOUT]))
    await waitFor(() => expect(repoGitStore.branches.get(CHECKOUT)).toBeDefined())
    expect(viewer.review).toBeUndefined()
  })
})

describe('TileRenderer tab presentation sync', () => {
  it('emits SetTabPresentationCommand for FileViewer and ArtifactTabView mode changes in active workspaces', async () => {
    const s = createSetup()
    const publisher = createCanonicalTabPublisher(s.harness)
    const tileId = s.layoutStore.focusedTileId()!
    publisher.publish(TabType.FILE, 'file-pres', {
      workspaceId: s.workspaceId,
      tileId,
      workerId: 'worker-1',
      position: 'a',
      presentation: create(TabPresentationSchema, {
        displayMode: TabDisplayMode.SOURCE,
        fileViewMode: TabFileViewMode.WORKING,
      }),
    })
    s.metadata.patch('file-pres', { title: 'readme.md', filePath: '/repo/readme.md', workingDir: '/repo' })

    const artAddress = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-pres', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'art-pres-tab' },
      },
    })
    publisher.publish(TabType.ARTIFACT, 'art-pres-tab', {
      workspaceId: s.workspaceId,
      tileId,
      workerId: 'worker-1',
      position: 'b',
      presentation: create(TabPresentationSchema, {
        artifactViewMode: TabArtifactViewMode.PREVIEW,
      }),
    })
    s.metadata.patch('art-pres-tab', { artifactAddress: artAddress, hydrated: true })
    s.selection.setActiveById(TabType.FILE, 'file-pres')

    const workerOnline = createWorkerOnlineStore()
    renderRenderer(s, tileId, { workerOnline })

    const fileEl = await screen.findByTestId('file-viewer')
    expect(fileEl).toHaveAttribute('data-display-mode', 'source')
    expect(fileEl).toHaveAttribute('data-file-view-mode', 'working')

    const mounted = fileViewerState.props!
    expect(mounted.workerOnline).toBe(true)
    workerOnline.setOnline('other', false)
    expect(mounted.workerOnline).toBe(true)
    workerOnline.setOnline('worker-1', false)
    expect(mounted.workerOnline).toBe(false)
    workerOnline.setOnline('worker-1', true)
    expect(fileViewerState.props).toBe(mounted)
    expect(mounted.workerOnline).toBe(true)
    fileViewerState.props!.onDisplayModeChange!('render')
    fileViewerState.props!.onFileViewModeChange!('unified-diff')
    fileViewerState.props!.onFileDiffBaseChange!('head-vs-staged')

    await waitFor(() => {
      expect(fileEl).toHaveAttribute('data-display-mode', 'render')
      expect(fileEl).toHaveAttribute('data-file-view-mode', 'unified-diff')
      expect(fileEl).toHaveAttribute('data-file-diff-base', 'head-vs-staged')
    })

    s.selection.setActiveById(TabType.ARTIFACT, 'art-pres-tab')
    await screen.findByTestId('artifact-reader')
    expect(artifactViewState.props!.viewMode).toBe('preview')

    artifactViewState.props!.onViewModeChange!('source')
    await waitFor(() => {
      expect(artifactViewState.props!.viewMode).toBe('source')
    })

    expect(s.harness.submittedCommands.map(cmd => cmd.kind)).toEqual([
      {
        case: 'setTabPresentation',
        value: expect.objectContaining({
          tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'file-pres' }),
          displayMode: TabDisplayMode.RENDER,
        }),
      },
      {
        case: 'setTabPresentation',
        value: expect.objectContaining({
          tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'file-pres' }),
          fileViewMode: TabFileViewMode.UNIFIED_DIFF,
        }),
      },
      {
        case: 'setTabPresentation',
        value: expect.objectContaining({
          tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'file-pres' }),
          fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
        }),
      },
      {
        case: 'setTabPresentation',
        value: expect.objectContaining({
          tab: expect.objectContaining({ tabType: TabType.ARTIFACT, tabId: 'art-pres-tab' }),
          artifactViewMode: TabArtifactViewMode.SOURCE,
        }),
      },
    ])
    expect(s.metadata.get('file-pres')?.displayMode).toBeUndefined()
    expect(s.metadata.get('file-pres')?.fileViewMode).toBeUndefined()
    expect(s.metadata.get('file-pres')?.fileDiffBase).toBeUndefined()
    expect(s.metadata.get('art-pres-tab')?.artifactViewMode).toBeUndefined()
  })

  it('updates local metadata without emitting SetTabPresentationCommand in archived workspaces', async () => {
    const harness = installTestLayoutBridge()
    const s = createSetup(harness, () => false)
    const publisher = createCanonicalTabPublisher(harness)
    const tileId = s.layoutStore.focusedTileId()!
    publisher.publish(TabType.FILE, 'file-arch', {
      workspaceId: s.workspaceId,
      tileId,
      workerId: 'worker-1',
      position: 'a',
      presentation: create(TabPresentationSchema, {
        displayMode: TabDisplayMode.SOURCE,
        fileViewMode: TabFileViewMode.WORKING,
      }),
    })
    s.metadata.patch('file-arch', { title: 'readme.md', filePath: '/repo/readme.md', workingDir: '/repo' })

    const artAddress = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-arch', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'art-arch-tab' },
      },
    })
    publisher.publish(TabType.ARTIFACT, 'art-arch-tab', {
      workspaceId: s.workspaceId,
      tileId,
      workerId: 'worker-1',
      position: 'b',
      presentation: create(TabPresentationSchema, {
        artifactViewMode: TabArtifactViewMode.PREVIEW,
      }),
    })
    s.metadata.patch('art-arch-tab', { artifactAddress: artAddress, hydrated: true })
    s.selection.setActiveById(TabType.FILE, 'file-arch')

    renderRenderer(s, tileId, {
      isActiveWorkspaceArchived: () => true,
    })

    const fileEl = await screen.findByTestId('file-viewer')
    expect(fileEl).toHaveAttribute('data-display-mode', 'source')
    expect(fileEl).toHaveAttribute('data-file-view-mode', 'working')

    fileViewerState.props!.onDisplayModeChange!('split')
    fileViewerState.props!.onFileViewModeChange!('split-diff')
    fileViewerState.props!.onFileDiffBaseChange!('head-vs-working')

    await waitFor(() => {
      expect(fileEl).toHaveAttribute('data-display-mode', 'split')
      expect(fileEl).toHaveAttribute('data-file-view-mode', 'split-diff')
      expect(fileEl).toHaveAttribute('data-file-diff-base', 'head-vs-working')
    })

    s.selection.setActiveById(TabType.ARTIFACT, 'art-arch-tab')
    await screen.findByTestId('artifact-reader')
    expect(artifactViewState.props!.viewMode).toBe('preview')

    artifactViewState.props!.onViewModeChange!('source')
    await waitFor(() => {
      expect(artifactViewState.props!.viewMode).toBe('source')
    })

    expect(harness.submittedCommands).toEqual([])
    expect(s.metadata.get('file-arch')?.displayMode).toBe('split')
    expect(s.metadata.get('file-arch')?.fileViewMode).toBe('split-diff')
    expect(s.metadata.get('file-arch')?.fileDiffBase).toBe('head-vs-working')
    expect(s.metadata.get('art-arch-tab')?.artifactViewMode).toBe('source')
  })
})

describe('TileRenderer warm workspace isolation', () => {
  it('gates pane visibility, window see-through, startupBannerVisible, archived flags, and contextKeys per warm workspace', async () => {
    seeThrough.window = true
    seeThrough.preference = () => true
    const pageIsOpen = () => document.documentElement.hasAttribute(SEE_THROUGH_ATTRIBUTE)
    const s = createSetup()
    const ws1 = s.workspaceId
    const ws2 = 'ws-warm-2'
    const ws1Tile = s.layoutStore.focusedTileId()!
    const ws2Tile = 'tile-ws-2'
    seedWorkspace(s.harness, ws2, ws2Tile)

    // ws1 holds a terminal (eligible for see-through).
    s.addTerminal('t-ws1', ws1Tile, 'WS1 Terminal')
    // ws2 holds an agent with a startup error banner, plus a file viewer added below.
    addTestTab({ type: TabType.AGENT, id: 'a-ws2', workspaceId: ws2, tileId: ws2Tile, position: 'p1', workerId: 'worker-1' })
    s.metadata.patch('a-ws2', { title: 'WS2 Agent', workingDir: '/repo', agentStatus: AgentStatus.STARTING, startupMessage: 'Waiting for the replacement' })
    s.selection.setActiveById(TabType.AGENT, 'a-ws2')

    const [activeWsId, setActiveWsId] = createSignal(ws1)
    const [warmIds, setWarmIds] = createSignal<readonly string[]>([ws1, ws2])
    const archivedSet = new Set<string>([ws2])
    let renderer!: ReturnType<typeof createTileRenderer>

    renderRenderer(s, ws1Tile, {
      activeWorkspace: () => ({ id: activeWsId() }),
      warmWorkspaceIds: warmIds,
      isActiveWorkspaceArchived: () => archivedSet.has(activeWsId()),
      isWorkspaceArchived: wsId => archivedSet.has(wsId),
      isWorkspaceMutatable: wsId => !archivedSet.has(wsId),
      extraTiles: [{ tileId: ws2Tile, workspaceId: ws2 }],
      onRenderer: (r) => { renderer = r },
    })

    // While ws1 is active: ws1 terminal is visible and holds page see-through; ws2 agent is hidden so startupBannerVisible is false.
    const termEl = screen.getByTestId('terminal-view')
    expect(termEl).toHaveAttribute('data-visible', 'true')
    expect(pageIsOpen()).toBe(true)
    expect(renderer.startupBannerVisible('a-ws2')).toBe(false)
    // Both warm workspaces have live messageContext resolvers.
    expect(renderer.messageContext('worker-1', 'a-ws2')).toBeDefined()

    // Each warm workspace's TabBar keeps its own tabs and per-workspace archived/mutatable controls.
    const assertTabBarBindings = () => {
      const ws1Bar = document.querySelector<HTMLElement>(`[data-tab-bar-tile-id="${ws1Tile}"]`)!
      const ws2Bar = document.querySelector<HTMLElement>(`[data-tab-bar-tile-id="${ws2Tile}"]`)!
      expect(ws1Bar.querySelector('[data-tab-id="t-ws1"]')).not.toBeNull()
      expect(ws1Bar.querySelector('[data-tab-id="a-ws2"]')).toBeNull()
      expect(within(ws1Bar).getAllByTestId('new-tab-button').length).toBeGreaterThan(0)
      expect(within(ws1Bar).getByTestId('tab-close')).toBeInTheDocument()

      expect(ws2Bar.querySelector('[data-tab-id="a-ws2"]')).not.toBeNull()
      expect(ws2Bar.querySelector('[data-tab-id="t-ws1"]')).toBeNull()
      expect(within(ws2Bar).queryAllByTestId('new-tab-button')).toHaveLength(0)
      expect(within(ws2Bar).queryByTestId('tab-close')).toBeNull()
    }
    assertTabBarBindings()

    // Switch to ws2: ws1 terminal turns off-screen and releases page see-through; ws2 agent's startup banner becomes visible.
    setActiveWsId(ws2)
    await waitFor(() => {
      expect(termEl).toHaveAttribute('data-visible', 'false')
      expect(pageIsOpen()).toBe(false)
    })
    expect(renderer.startupBannerVisible('a-ws2')).toBe(true)
    assertTabBarBindings()

    // Verify per-workspace archived isolation on a FileViewer in ws2 (archived) vs ws1 (active).
    addTestTab({ type: TabType.FILE, id: 'f-ws2', workspaceId: ws2, tileId: ws2Tile, position: 'p2', workerId: 'worker-1' })
    s.metadata.patch('f-ws2', { title: 'ws2.ts', filePath: '/repo/ws2.ts', workingDir: '/repo' })
    s.selection.setActiveById(TabType.FILE, 'f-ws2')
    const fileEl = await screen.findByTestId('file-viewer')
    expect(fileEl).toHaveAttribute('data-visible', 'true')
    expect(fileEl).toHaveAttribute('data-archived', 'true')

    // Switching back to ws1 hides ws2's FileViewer and restores ws1's terminal visibility + see-through.
    setActiveWsId(ws1)
    await waitFor(() => {
      expect(fileEl).toHaveAttribute('data-visible', 'false')
      expect(termEl).toHaveAttribute('data-visible', 'true')
      expect(pageIsOpen()).toBe(true)
    })

    // Evicting ws2 from warmWorkspaceIds tears down its messageContext subscription.
    setWarmIds([ws1])
    expect(renderer.messageContext('worker-1', 'a-ws2')).toBeUndefined()
  })

  it('isolates empty-tile drafts across warm workspaces for 1-tile, default-focused 2-tile, and floating tiles', () => {
    const s = createSetup()
    const ws1 = s.workspaceId
    const ws2 = 'ws-warm-empty'
    const initialTile = s.layoutStore.focusedTileId()!
    const ws1TileB = s.layoutStore.splitTile(initialTile, 'horizontal')!
    const ws1TileA = s.layoutStore.owner().findHeirTile(ws1TileB)!
    const ws2Tile = 'tile-ws2-sole'
    seedWorkspace(s.harness, ws2, ws2Tile)
    const floatingTile = s.floatingWindowStore.addWindow()!.tileId

    // Leave ws1 focusedTileId unset so ws1TileA relies on default firstLeafIdFor(ws1).
    s.layoutStore.setFocusedTile(null, ws1)
    const drafts = createDraftTabStore()
    s.layoutStore.drafts = drafts
    const launcher = fakeLauncher(drafts)

    const [activeWsId, setActiveWsId] = createSignal(ws1)
    renderRenderer(s, ws1TileA, {
      launcher,
      activeWorkspace: () => ({ id: activeWsId() }),
      warmWorkspaceIds: () => [ws1, ws2],
      extraTiles: [
        { tileId: ws1TileB, workspaceId: ws1 },
        { tileId: floatingTile, workspaceId: ws1 },
        { tileId: ws2Tile, workspaceId: ws2 },
      ],
    })

    // ws1 has 2 empty main tiles (default-focused ws1TileA gets a draft, unfocused ws1TileB and floatingTile do not);
    // ws2 is a 1-tile warm workspace (sole tile gets its own ws2-scoped draft, never ws1-scoped).
    const initialDrafts = drafts.all()
    expect(initialDrafts.some(d => d.workspaceId === ws1 && d.tileId === ws1TileA)).toBe(true)
    expect(initialDrafts.some(d => d.workspaceId === ws1 && d.tileId === ws1TileB)).toBe(false)
    expect(initialDrafts.some(d => d.workspaceId === ws1 && d.tileId === floatingTile)).toBe(false)
    expect(initialDrafts.some(d => d.workspaceId === ws2 && d.tileId === ws2Tile)).toBe(true)
    expect(initialDrafts.some(d => d.workspaceId === ws1 && d.tileId === ws2Tile)).toBe(false)

    const ws1TileEl = document.querySelector<HTMLElement>(`[data-tile-id="${ws1TileA}"]`)!
    const floatingTileEl = document.querySelector<HTMLElement>(`[data-tile-id="${floatingTile}"]`)!
    const launcherAt = (tile: HTMLElement) => {
      const id = tile.querySelector<HTMLElement>('[data-launcher-slot]')?.dataset.launcherSlot
      return id ? document.getElementById(`launcher-${id}`) : null
    }
    const ws1Launcher = launcherAt(ws1TileEl)
    expect(ws1Launcher).not.toBeNull()
    expect(launcherAt(floatingTileEl)).toBeNull()

    // Switching to ws2 must preserve ws1's TabLauncher DOM node without teardown or spurious ws2 drafts.
    setActiveWsId(ws2)
    expect(launcherAt(ws1TileEl)).toBe(ws1Launcher)
    expect(drafts.all().some(d => d.workspaceId === ws2 && (d.tileId === ws1TileA || d.tileId === ws1TileB || d.tileId === floatingTile))).toBe(false)

    // Focusing an empty floating-window tile through TileRenderer creates a ws1 draft and renders TabLauncher there.
    setActiveWsId(ws1)
    s.layoutStore.setFocusedTile(floatingTile, ws1)
    expect(s.layoutStore.focusedTileIdFor(ws1)).toBe(floatingTile)
    expect(drafts.all().some(d => d.workspaceId === ws1 && d.tileId === floatingTile)).toBe(true)
    const floatingLauncher = launcherAt(floatingTileEl)
    expect(floatingLauncher).not.toBeNull()

    // Switching back to ws2 preserves the floating tile's TabLauncher without teardown as well.
    setActiveWsId(ws2)
    expect(launcherAt(floatingTileEl)).toBe(floatingLauncher)
  })

  it('unmounts retained MountedAgentEditorPanel when its closed agent disappears while inactive', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const [activeWsId, setActiveWsId] = createSignal(s.workspaceId)
    addTestTab({ type: TabType.AGENT, id: 'a1', workspaceId: s.workspaceId, tileId, position: 'p1', workerId: 'worker-1' })
    addTestTab({ type: TabType.TERMINAL, id: 't1', workspaceId: s.workspaceId, tileId, position: 'p2', workerId: 'worker-1' })
    s.selection.setActiveById(TabType.AGENT, 'a1')

    let renderer!: ReturnType<typeof createTileRenderer>
    renderRenderer(s, tileId, {
      activeWorkspace: () => ({ id: activeWsId() }),
      onRenderer: (r) => { renderer = r },
    })
    render(() => <renderer.FocusedAgentEditorPanel containerHeight={600} />)
    await waitFor(() => expect(document.querySelector('[data-testid="agent-editor-panel"]')).not.toBeNull())

    // Switch to terminal tab so the editor stays mounted inactive for a1.
    s.selection.setActiveById(TabType.TERMINAL, 't1')
    await waitFor(() => expect(document.querySelector('[data-testid="agent-editor-panel"]')).toHaveAttribute('hidden'))

    // Close a1 while inactive: retained panel must unmount rather than holding dead a1 armed.
    s.harness.mutateConfirmed((state) => {
      const { a1: _removed, ...tabs } = state.tabs
      return { ...state, tabs }
    })
    s.metadata.remove('a1')
    await waitFor(() => expect(document.querySelector('[data-testid="agent-editor-panel"]')).toBeNull())
    setActiveWsId(s.workspaceId)
  })
})

describe('TileRenderer draft comment jump routing', () => {
  it('routes file, artifact, and chat reviewJump intents only to matching panes and consumes them', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    s.addFile('file-a', tileId)
    s.addAgent('agent-a', tileId)
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'art-tab-1',
      tileId,
      position: 'p99',
      workerId: 'worker-1',
    })
    s.metadata.patch('art-tab-1', {
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'art-1', revisionId: 'rev-1' },
        source: { reference: { case: 'tabId', value: 'art-tab-1' } },
      }),
      hydrated: true,
    })

    type ActiveJump = ReturnType<NonNullable<Parameters<typeof createTileRenderer>[0]['reviewJump']>['active']>
    const [activeJump, setActiveJump] = createSignal<ActiveJump>(undefined)
    const onConsumed = vi.fn((nonce: number) => {
      setActiveJump(prev => (prev?.nonce === nonce ? undefined : prev))
    })

    const jumpToMessage = vi.fn().mockResolvedValue('found')
    const scrollApiReady = deferred<void>()
    chatViewState.onScrollApiReady = (api) => {
      chatViewState.props?.onScrollApiReady?.({ ...api, jumpToMessage })
      scrollApiReady.resolve()
    }
    onTestFinished(() => {
      chatViewState.onScrollApiReady = undefined
    })

    let renderer!: ReturnType<typeof createTileRenderer>
    renderRenderer(s, tileId, {
      reviewJump: { active: activeJump, onConsumed, onShowComment: vi.fn() },
      onRenderer: (r) => { renderer = r },
    })

    // 1. File anchors (fileDiff, fileLines, fileQuote) route only when workerId and resolvedFilePath match.
    s.selection.setActiveById(TabType.FILE, 'file-a')
    await screen.findByTestId('file-viewer')
    expect(fileViewerState.props?.reviewJump).toBeUndefined()

    const fileDiffComment = create(ReviewDraftCommentSchema, {
      id: 'c-file-diff',
      workspaceId: s.workspaceId,
      body: 'Inspect diff hunk',
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'file-a.ts',
            workingDir: '/repo',
            diffBase: 'merge-base-vs-working',
            side: ReviewCommentSide.BOTH,
            oldStartLine: 2,
            oldEndLine: 2,
            newStartLine: 2,
            newEndLine: 3,
          },
        },
      },
    })
    // Mismatched workerId is ignored.
    setActiveJump({ workerId: 'other-worker', resolvedFilePath: '/repo/file-a.ts', ...commentJump(fileDiffComment, 1) })
    expect(fileViewerState.props?.reviewJump).toBeUndefined()
    // Mismatched file path is ignored.
    setActiveJump({ workerId: 'worker-1', resolvedFilePath: '/repo/other.ts', ...commentJump(fileDiffComment, 2) })
    expect(fileViewerState.props?.reviewJump).toBeUndefined()
    // Matching fileDiff routes and consumes.
    setActiveJump({ workerId: 'worker-1', resolvedFilePath: '/repo/file-a.ts', ...commentJump(fileDiffComment, 3) })
    expect(fileViewerState.props?.reviewJump).toEqual(commentJump(fileDiffComment, 3))
    fileViewerState.props!.onReviewJumpConsumed!(3)
    expect(onConsumed).toHaveBeenCalledWith(3)
    expect(fileViewerState.props?.reviewJump).toBeUndefined()

    // fileLines and fileQuote also route to FileViewer.
    const fileLinesComment = create(ReviewDraftCommentSchema, {
      id: 'c-file-lines',
      workspaceId: s.workspaceId,
      body: 'Line note',
      anchor: {
        target: {
          case: 'fileLines',
          value: { filePath: 'file-a.ts', workingDir: '/repo', startLine: 5, endLine: 6 },
        },
      },
    })
    setActiveJump({ workerId: 'worker-1', resolvedFilePath: '/repo/file-a.ts', ...commentJump(fileLinesComment, 4) })
    expect(fileViewerState.props?.reviewJump).toEqual(commentJump(fileLinesComment, 4))

    const fileQuoteComment = create(ReviewDraftCommentSchema, {
      id: 'c-file-quote',
      workspaceId: s.workspaceId,
      body: 'Prose note',
      anchor: {
        target: {
          case: 'fileQuote',
          value: { filePath: 'file-a.ts', workingDir: '/repo', quoteExact: 'hello' },
        },
      },
    })
    setActiveJump({ workerId: 'worker-1', resolvedFilePath: '/repo/file-a.ts', ...commentJump(fileQuoteComment, 5) })
    expect(fileViewerState.props?.reviewJump).toEqual(commentJump(fileQuoteComment, 5))

    // 2. Artifact anchor routes only when workerId, artifactId, and revisionId match.
    s.selection.setActiveById(TabType.ARTIFACT, 'art-tab-1')
    await screen.findByTestId('artifact-reader')
    expect(artifactViewState.props?.focusedDraftCommentId).toBeUndefined()
    // File anchor does not route into ArtifactTabView.
    expect(fileViewerState.props?.reviewJump?.nonce).toBe(5)

    const artifactComment = create(ReviewDraftCommentSchema, {
      id: 'c-art',
      workspaceId: s.workspaceId,
      body: 'Check table row',
      anchor: {
        target: {
          case: 'artifact',
          value: {
            artifactId: 'art-1',
            artifactRevisionId: 'rev-1',
            artifactOrdinal: 1n,
            artifactTitle: 'CSV table',
            quoteExact: 'RetryAttempt',
          },
        },
      },
    })
    // Mismatched revision is ignored.
    setActiveJump({
      workerId: 'worker-1',
      ...commentJump(create(ReviewDraftCommentSchema, {
        id: 'c-art-rev2',
        workspaceId: s.workspaceId,
        body: 'Check table row',
        anchor: {
          target: {
            case: 'artifact',
            value: {
              artifactId: 'art-1',
              artifactRevisionId: 'rev-2',
              artifactOrdinal: 2n,
              artifactTitle: 'CSV table',
              quoteExact: 'RetryAttempt',
            },
          },
        },
      }), 6),
    })
    expect(artifactViewState.props?.focusedDraftCommentId).toBeUndefined()
    expect(fileViewerState.props?.reviewJump).toBeUndefined()

    // Mismatched worker is ignored.
    setActiveJump({ workerId: 'other-worker', ...commentJump(artifactComment, 7) })
    expect(artifactViewState.props?.focusedDraftCommentId).toBeUndefined()

    // Matching artifact routes and consumes.
    setActiveJump({ workerId: 'worker-1', ...commentJump(artifactComment, 8) })
    expect(artifactViewState.props?.focusedDraftCommentId).toBe('c-art')
    artifactViewState.props!.onFocusedDraftCommentHandled!()
    expect(onConsumed).toHaveBeenCalledWith(8)
    expect(artifactViewState.props?.focusedDraftCommentId).toBeUndefined()

    // 3. Chat anchor routes only when agentId matches, and jumpToAgentMessage delegates to ChatScrollApi.
    s.selection.setActiveById(TabType.AGENT, 'agent-a')
    await scrollApiReady.promise
    expect(chatViewState.props?.focusedDraftCommentId).toBeUndefined()

    const otherChatComment = create(ReviewDraftCommentSchema, {
      id: 'c-chat-other',
      workspaceId: s.workspaceId,
      body: 'Wrong agent',
      anchor: {
        target: {
          case: 'chatMessage',
          value: { agentId: 'agent-b', agentTitle: 'Other', messageSeq: 3n, messageId: 'm-3', quoteExact: 'foo' },
        },
      },
    })
    setActiveJump({ workerId: 'worker-1', ...commentJump(otherChatComment, 9) })
    expect(chatViewState.props?.focusedDraftCommentId).toBeUndefined()

    const chatComment = create(ReviewDraftCommentSchema, {
      id: 'c-chat-a',
      workspaceId: s.workspaceId,
      body: 'Clarify backoff',
      anchor: {
        target: {
          case: 'chatMessage',
          value: { agentId: 'agent-a', agentTitle: 'Agent', messageSeq: 7n, messageId: 'm-7', quoteExact: 'backoff' },
        },
      },
    })
    setActiveJump({ workerId: 'worker-1', ...commentJump(chatComment, 10) })
    expect(chatViewState.props?.focusedDraftCommentId).toBe('c-chat-a')
    chatViewState.props!.onFocusedDraftCommentHandled!()
    expect(onConsumed).toHaveBeenCalledWith(10)
    expect(chatViewState.props?.focusedDraftCommentId).toBeUndefined()

    await expect(renderer.jumpToAgentMessage('agent-a', 7n, 'm-7')).resolves.toBe('found')
    expect(jumpToMessage).toHaveBeenCalledExactlyOnceWith(7n, 'm-7')
    await expect(renderer.jumpToAgentMessage('missing-agent', 7n, 'm-7')).resolves.toBe('missing')
  })

  it('reveals Global Search chat targets with partId/query, preserves artifact back-links, and wires mobile Search trigger + file/artifact search props', async () => {
    const s = createSetup()
    const tileId = s.layoutStore.focusedTileId()!
    const chatStore = createChatStore()
    s.addAgent('agent-search', tileId, 'Search Agent', 'worker-1')
    s.addFile('file-search', tileId)
    addTestTab({
      type: TabType.ARTIFACT,
      id: 'art-search',
      tileId,
      position: 'z-art',
      workerId: 'worker-1',
    })
    s.metadata.patch('art-search', {
      title: 'Design Spec',
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'art-99', revisionId: 'rev-1' },
        source: { reference: { case: 'tabId', value: 'art-search' } },
      }),
    })
    s.selection.setActiveById(TabType.ARTIFACT, 'art-search')

    const revealSearchMatch = vi.fn().mockResolvedValue('found')
    const jumpToMessage = vi.fn().mockResolvedValue('found')
    const scrollApiReady = deferred<void>()
    chatViewState.onScrollApiReady = (api, props) => {
      props.onScrollApiReady?.({ ...api, revealSearchMatch, jumpToMessage })
      scrollApiReady.resolve()
    }
    onTestFinished(() => {
      chatViewState.onScrollApiReady = undefined
    })

    vi.spyOn(chatStore, 'jumpToMessagesAroundSeq').mockImplementation(async (_workerId, agentId, seq, _signal, messageId) => {
      chatStore.setMessages(agentId, [
        makeMessage({
          id: messageId ?? 'm-hit',
          seq,
          source: MessageSource.AGENT,
          content: rawContent({ content: 'Found needle' }),
        }),
      ])
      return true
    })

    const accountEndListeners = new Set<() => void>()
    const onAccountEnd = (listener: () => void) => {
      accountEndListeners.add(listener)
      return () => {
        accountEndListeners.delete(listener)
      }
    }
    let pendingJumps!: ReturnType<typeof createPendingSearchJumps>
    const disposeJumps = createRoot((dispose) => {
      pendingJumps = createPendingSearchJumps({ onAccountEnd })
      return dispose
    })
    onTestFinished(disposeJumps)

    let renderer!: ReturnType<typeof createTileRenderer>
    const reveal = vi.fn(s.selection.setActive)
    renderRenderer(s, tileId, {
      chatStore,
      onRevealArtifactOrigin: reveal,
      fileSearchWindow: pendingJumps.fileSearchWindow,
      artifactSearchQuery: pendingJumps.artifactSearchQuery,
      onRenderer: (r) => { renderer = r },
    })

    // 1. Artifact searchQuery + searchQueryNonce route only for matching worker + artifactId + revisionId and clear on consume.
    await screen.findByTestId('artifact-reader')
    expect(artifactViewState.props?.searchQuery).toBeUndefined()
    expect(artifactViewState.props?.searchQueryNonce).toBeUndefined()
    pendingJumps.artifactSearchQuery.set({ workerId: 'worker-1', artifactId: 'art-99', revisionId: 'rev-2', query: 'alpha', nonce: 1 })
    expect(artifactViewState.props?.searchQuery).toBeUndefined()
    expect(artifactViewState.props?.searchQueryNonce).toBeUndefined()
    pendingJumps.artifactSearchQuery.set({ workerId: 'worker-1', artifactId: 'art-99', revisionId: 'rev-1', query: 'alpha', nonce: 2 })
    expect(artifactViewState.props?.searchQuery).toBe('alpha')
    expect(artifactViewState.props?.searchQueryNonce).toBe(2)
    // Stale nonce must not clear the active query; matching nonce clears it immediately.
    artifactViewState.props!.onSearchQueryConsumed!(1)
    expect(artifactViewState.props?.searchQuery).toBe('alpha')
    artifactViewState.props!.onSearchQueryConsumed!(2)
    expect(artifactViewState.props?.searchQuery).toBeUndefined()
    expect(artifactViewState.props?.searchQueryNonce).toBeUndefined()

    // 2. Artifact back-link uses generalized revealChatTarget -> jumpToMessage.
    const backPromise = artifactViewState.props!.backToMessage!('worker-1', 'agent-search', 12n, 'm-origin', new AbortController().signal)
    await scrollApiReady.promise
    await expect(backPromise).resolves.toBe(true)
    expect(jumpToMessage).toHaveBeenCalledExactlyOnceWith(12n, 'm-origin')

    // 3. Global Search revealChatTarget with partId, partField & query invokes revealSearchMatch.
    await expect(renderer.revealChatTarget({
      workerId: 'worker-1',
      agentId: 'agent-search',
      seq: 18n,
      messageId: 'm-18',
      partId: 'tool-out-1',
      partField: 'tool_output',
      query: 'retryDelay',
    })).resolves.toBe(true)
    expect(revealSearchMatch).toHaveBeenCalledExactlyOnceWith(18n, 'm-18', 'tool-out-1', 'retryDelay', 'tool_output')

    // 4. FileViewer receives searchWindowRequest only for matching worker + path and clears on consume.
    s.selection.setActiveById(TabType.FILE, 'file-search')
    await screen.findByTestId('file-viewer')
    expect(fileViewerState.props?.searchWindowRequest).toBeUndefined()
    pendingJumps.fileSearchWindow.set({
      workerId: 'worker-1',
      filePath: '/repo/other.ts',
      aroundByteOffset: 1_500_000,
      targetLine: 45400,
      query: 'retryDelay',
      nonce: 1,
    })
    expect(fileViewerState.props?.searchWindowRequest).toBeUndefined()
    pendingJumps.fileSearchWindow.set({
      workerId: 'worker-1',
      filePath: '/repo/file-search.ts',
      aroundByteOffset: 1_500_000,
      matchEndByteOffset: 1_500_010,
      targetLine: 45400,
      query: 'retryDelay',
      nonce: 2,
    })
    expect(fileViewerState.props?.searchWindowRequest).toEqual({
      aroundByteOffset: 1_500_000,
      matchEndByteOffset: 1_500_010,
      targetLine: 45400,
      query: 'retryDelay',
      nonce: 2,
    })
    fileViewerState.props!.onSearchWindowConsumed!(1)
    expect(fileViewerState.props?.searchWindowRequest?.nonce).toBe(2)
    fileViewerState.props!.onSearchWindowConsumed!(2)
    expect(fileViewerState.props?.searchWindowRequest).toBeUndefined()

    // 5. Account end wipes both pending fileSearchWindow and artifactSearchQuery so plaintext queries never leak across accounts.
    pendingJumps.fileSearchWindow.set({
      workerId: 'worker-1',
      filePath: '/repo/file-search.ts',
      aroundByteOffset: 1_500_000,
      targetLine: 45400,
      query: 'secret-file-query',
      nonce: 3,
    })
    pendingJumps.artifactSearchQuery.set({
      workerId: 'worker-1',
      artifactId: 'art-99',
      revisionId: 'rev-1',
      query: 'secret-artifact-query',
      nonce: 3,
    })
    expect(fileViewerState.props?.searchWindowRequest?.query).toBe('secret-file-query')
    expect(artifactViewState.props?.searchQuery).toBe('secret-artifact-query')
    for (const fn of accountEndListeners)
      fn()
    expect(fileViewerState.props?.searchWindowRequest).toBeUndefined()
    expect(artifactViewState.props?.searchQuery).toBeUndefined()

    // 6. Mobile tabBarElement wires mobile-search-trigger click to onOpenMobileSearch.
    const onOpenMobileSearch = vi.fn()
    const mobileView = renderRenderer(s, tileId, {
      isMobileLayout: () => true,
      renderMobileTabBar: true,
      onOpenMobileSearch,
    })
    fireEvent.click(mobileView.getByTestId('mobile-search-trigger'))
    expect(onOpenMobileSearch).toHaveBeenCalledOnce()
  })
})
