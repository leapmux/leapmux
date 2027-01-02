import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor, Component } from 'solid-js'
import type { AgentRestart } from './agentRestart'
import type { NewTabTarget } from './AppShellDialogs'
import type { LocalLinkActivationSource } from './localLinkActivation'
import type { createMobileOverlayState } from './MobileLayout'
import type { mruAgentEditorDeps } from './mruAgentEditorDeps'
import type { NavigationControlsProps } from './NavigationControls'
import type { ArtifactSearchQueryRequest, FileSearchWindowRequest } from './searchHitTargets'
import type { TileActions, TilePopAction } from './TileActionsMenu'
import type { useAgentOperations } from './useAgentOperations'
import type { Launcher } from './useLauncher'
import type { PayloadOpenOrigin } from './useTabCreation'
import type { BrowserOpen, StructuralClose } from './useTabOperations'
import type { useTerminalOperations } from './useTerminalOperations'
import type { ArtifactCatalogWorkerTarget, OpenArtifactTabInfo } from '~/components/artifacts/artifactCatalog'
import type { ArtifactGroupLeafSelection } from '~/components/artifacts/artifactGroupData'
import type { ArtifactRevisionMeta, ArtifactViewerHandlers } from '~/components/artifacts/ArtifactTabView'
import type { LibraryFocus } from '~/components/artifacts/libraryPosition'
import type { SystemBrowserTarget } from '~/components/browser/openInSystemBrowser'
import type { AgentComposerActionStateStore } from '~/components/chat/agentComposerActionState'
import type { FileDropMode } from '~/components/chat/ChatDropZone'
import type { AgentLifecycleProps, ChatScrollApi, ChatTimelineProps } from '~/components/chat/ChatView'
import type { EditorFocusRequest } from '~/components/chat/markdownEditor/MarkdownEditor'
import type { MarkdownLocalLinkContextValue } from '~/components/chat/markdownLocalLinks'
import type { StepTarget } from '~/components/chat/timeline/chatNavigator'
import type { LabelRequest, LandmarkLabelCache } from '~/components/chat/timeline/landmarkLabels'
import type { StoredReadPosition } from '~/components/chat/timeline/readPosition'
import type { ReviewJump } from '~/components/review/reviewJump'
import type { BranchMenuActions, BranchRefActions } from '~/components/workspace/branchActions'
import type { WorkspaceStartActions } from '~/components/workspace/workspaceStartActions'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ArtifactAddress, ArtifactAddressSchema, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { createLoadingSignal } from '~/hooks/createLoadingSignal'
import type { StorageAccount } from '~/lib/browserStorage'
import type { ImperativeRef } from '~/lib/imperativeRef'
import type { PathFlavor } from '~/lib/paths'
import type { TerminalPresence } from '~/lib/presence/terminalPresence'
import type { AgentActivityStore } from '~/stores/agentActivity.store'
import type { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import type { createAgentSessionStore } from '~/stores/agentSession.store'
import type { createChatStore } from '~/stores/chat.store'
import type { BackgroundTaskItem, TabTaskScope } from '~/stores/chatBackgroundTasks'
import type { GoalAction, GoalSurface } from '~/stores/chatGoal'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { createControlStore } from '~/stores/control.store'
import type { DraftCommentsStore, WorkspaceDraftComment } from '~/stores/draftComments.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore, SplitOrientation, TilePredicates } from '~/stores/layout.store'
import type { LayoutOwner } from '~/stores/layoutOwner'
import type {
  ArtifactGroupHistoryHandle,
  FileHistoryHandle,
  SideChatsHistoryHandle,
  TabSubLocation,
  UsageHistoryHandle,
} from '~/stores/navigationHistory.types'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { ReviewMarksStore } from '~/stores/reviewMarks.store'
import type { AgentTab, ArtifactGroupTab, ArtifactTab, ArtifactViewMode, BrowserTab, ComputerTab, FileDisplayMode, StartupCloseAction, Tab, TabItemOps, TerminalTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import type { UsageWorkerTarget } from '~/stores/usage.store'
import type { WorkerOnlineStore } from '~/stores/workerOnline.store'
import { batch, createComputed, createEffect, createMemo, createSignal, For, mapArray, on, onCleanup, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { workerAgent } from '~/api/workerRpc'
import { createOpenArtifactTabsIndex, createWorkspaceArtifactWorkers, libraryArtifactAddress } from '~/components/artifacts/artifactCatalog'
import { ArtifactGroupTabView } from '~/components/artifacts/ArtifactGroupTabView'
import { ArtifactsLibraryTabView } from '~/components/artifacts/ArtifactsLibraryTabView'
import { ArtifactTabView } from '~/components/artifacts/ArtifactTabView'
import { focusedLibraryAction } from '~/components/artifacts/libraryPosition'
import { BrowserPane } from '~/components/browser/BrowserPane'
import { publishBrowserCaptureArtifact } from '~/components/browser/publishBrowserCaptureArtifact'
import { AgentEditorPanel } from '~/components/chat/AgentEditorPanel'
import { queueAdvanceAction, requiresLoginRecovery } from '~/components/chat/agentInputQueuePolicy'
import { AgentRestartDialog } from '~/components/chat/AgentRestartDialog'
import { AgentStartupPromptDialog } from '~/components/chat/AgentStartupPromptDialog'
import { ChatImageViewer } from '~/components/chat/ChatImageViewer'
import { ChatView } from '~/components/chat/ChatView'
import { controlAcceptsComposerText, savedControlCurrentPage } from '~/components/chat/controls/controlResponseState'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { createMessageContextResolver } from '~/components/chat/messageContextResolver'
import { readWorkerImage, readWorkerImageSize } from '~/components/chat/readWorkerImage'
import { createLandmarkLabelCache } from '~/components/chat/timeline/landmarkLabels'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Dialog } from '~/components/common/Dialog'
import { dismissPopoversInSubtree } from '~/components/common/dismissPopovers'
import { resolveBrowserMenuInfo } from '~/components/common/NewTabMenuItems'
import { showWarnToast } from '~/components/common/Toast'
import { createViewerActions } from '~/components/common/viewerActions'
import { ViewerHeader } from '~/components/common/ViewerHeader'
import { ComputerPane } from '~/components/computer/ComputerPane'
import { createFileReview } from '~/components/fileviewer/fileReview'
import { FileViewer } from '~/components/fileviewer/FileViewer'
import { commentJumpToAgent, commentJumpToArtifact, endReviewJump, reviewJumpToFile } from '~/components/review/reviewJump'
import { SideChatsTabView } from '~/components/sidechat/SideChatsTabView'
import { focusedTerminalId, openTerminalFind, pageScrollFocusedTerminal, TerminalView } from '~/components/terminal/TerminalView'
import { UsageTabView } from '~/components/usage/UsageTabView'
import { bindBranchActions, focusedBranchAction } from '~/components/workspace/branchActions'
import { tabGitToplevelForKey } from '~/components/workspace/branchKeys'
import { bindNewTabActions } from '~/components/workspace/workspaceStartActions'
import { tabChildCounts } from '~/components/workspace/workspaceTabTree.model'
import { usePreferences } from '~/context/PreferencesContext'
import { AgentInputQueuePauseReason, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { GitFileStatusCode, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { resolveDisplayedTileItem } from '~/hooks/watchPlan'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { sameResolvedFilePath } from '~/lib/draftCommentFileAnchor'
import { createImperativeRef } from '~/lib/imperativeRef'
import { optionalProp } from '~/lib/optionalProp'
import { basename, detectFlavor, parentDirectory, relativeUnder } from '~/lib/paths'
import { canSeeThroughWindow, holdPageSeeThrough } from '~/lib/seeThroughWindow'
import { shallowEqual } from '~/lib/shallowEqual'
import { isReservedOfflineDocumentHost } from '~/lib/url'
import { validRecovery } from '~/models/agentInputRecovery'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { getEditorRef } from '~/stores/editorRef.store'
import { contentYieldsFocus } from '~/stores/focusRequest.store'
import { buildTilePredicateMap, CLOSE_MODE_NONE, hasMultipleLeaves } from '~/stores/layout.store'
import { savedScrollToChatHistoryPosition } from '~/stores/navigationHistory.types'
import { repoKeyFromTab } from '~/stores/repoGit'
import { fileTabBaseOf, reviewBaseOf } from '~/stores/reviewBases'
import { fileInCheckout } from '~/stores/reviewMarks.store'
import { agentTabSupportsInterrupt, agentTabToInfo, canCloseTab, isSteerableAgentTab, isSubagentTab, tabDetails, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isUtilityTabType } from '~/stores/tab.types'
import { emitSetTabPresentation } from '~/stores/tabOps'
import { workerBrowserInfoStore } from '~/stores/workerBrowserInfo.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createAgentInputQueueOperations } from './agentInputQueueOperations'
import { sameRecoverySnapshot } from './agentInputRecoveryOperations'
import * as styles from './AppShell.css'
import { createBrowserAgentDirectory } from './browserAgentDirectory'
import { DraftLauncherSlot } from './DraftLauncherLayer'
import { EmptyTilePlaceholder } from './EmptyTilePlaceholder'
import { goalSurfaceOf } from './goalSurface'
import { renameTab } from './renameTab'
import { createReviewedTileClose } from './reviewedTileClose'
import { createSelectionDestinationResolver } from './selectionDestination'
import { TabBar } from './TabBar'
import { TabLauncher } from './TabLauncher'
import { Tile } from './Tile'
import { focusTile as focusTileShared } from './tileLifecycle'
import { createTilePanePool } from './tilePanePool'

/**
 * Why a non-steerable subagent's composer is dead. The composer states it as the
 * box's own placeholder, on the `[+]` menu's attach item, and on every settings
 * submenu, so the input never claims a lost connection for a transcript that was
 * never writable in the first place.
 */
const SUBAGENT_NO_MESSAGES_HINT = 'This subagent doesn\'t accept messages.'

/**
 * Whether `rawUrl` targets one of the Worker's reserved synthetic offline
 * document hosts (`.doc.leapmux.invalid` / `.doc.leapmux.internal`), which an
 * online Browser tab unconditionally refuses with HTTP 403.
 */
function isSyntheticOfflineDocumentUrl(rawUrl: string): boolean {
  if (!rawUrl)
    return false
  try {
    return isReservedOfflineDocumentHost(new URL(rawUrl).hostname)
  }
  catch {
    return false
  }
}

/**
 * Options for {@link createTileRenderer}. Grouped by concern so a single
 * factory call is readable; flat aliases at the top of the function body
 * keep the implementation working against familiar names.
 */
interface TileRendererOpts {
  visibleAgentIds: Accessor<ReadonlySet<string>>
  storageAccount: Accessor<StorageAccount | null>
  agentComposerActionStates: AgentComposerActionStateStore
  /** Reactive shell stores; stable for the renderer's lifetime. */
  stores: {
    view: TabView
    metadata: TabMetadataStore
    selection: TabSelectionStore
    chatStore: ReturnType<typeof createChatStore>
    agentInputQueueStore: ReturnType<typeof createAgentInputQueueStore>
    controlStore: ReturnType<typeof createControlStore>
    layoutStore: ReturnType<typeof createLayoutStore>
    agentSessionStore: ReturnType<typeof createAgentSessionStore>
    agentActivityStore: AgentActivityStore
    repoGitStore: ReturnType<typeof createRepoGitStore>
    reviewMarks: ReviewMarksStore
    draftComments?: DraftCommentsStore | undefined
    workerOnline: WorkerOnlineStore
  }
  /**
   * "This tab's registry rows", built ONCE by the shell and shared with the
   * close guard. The chip and the prompt that lists what a close interrupts must
   * not scope the same question differently, and two constructions of the same
   * helper are two places a later change can update only one of.
   */
  taskScope: TabTaskScope
  /** Tab/agent/terminal lifecycle hooks. */
  ops: {
    agentOps: ReturnType<typeof useAgentOperations>
    termOps: ReturnType<typeof useTerminalOperations>
  }
  /** Optional direct-input hook forwarded to `createAgentInputQueueOperations` for composer/queue auto-promotion. */
  onDirectInput?: (tab: AgentTab) => void
  /** The identity that owns this browser tab's queue edit locks. It must survive a reload. */
  queueClientId: () => string
  /** Workspace state and tab-context accessors. */
  workspace: {
    activeWorkspace: () => { id: string } | null
    attachUtilityPane?: (key: string, slot: HTMLElement) => void
    /** Desktop warm workspace LRU IDs kept mounted simultaneously. Defaults to `[activeWorkspace.id]`. */
    warmWorkspaceIds?: () => readonly string[]
    /** Per-workspace archived predicate for multi-workspace warm mounting. */
    isWorkspaceArchived: (workspaceId: string) => boolean
    /** Per-workspace mutability predicate for multi-workspace warm mounting. */
    isWorkspaceMutatable: (workspaceId: string) => boolean
  }
  /** Workspace recency and tab activation for selection actions. */
  mruEditorDeps: ReturnType<typeof mruAgentEditorDeps>
  /** Per-tab handlers + in-flight close set. */
  tab: {
    handleTabSelect: (tab: Tab) => void
    handleTabClose: (tab: Tab, opts?: { skipBusyConfirm?: boolean }) => Promise<boolean>
    closeTabTree: (tabs: readonly Tab[], structure: StructuralClose) => Promise<boolean>
    setIsTabEditing: (fn: () => boolean) => () => void
    isTabEditing: () => boolean
    closingTabKeys: () => Set<string>
    restart: AgentRestart
    tabItemOps?: TabItemOps
  }
  /** New-tab loading flags + dialog handles. */
  newTab: {
    launcher?: Launcher
    newAgentLoadingProvider: () => AgentProvider | null
    newShellLoading: () => boolean
    openAgentDraft: (target: NewTabTarget) => void
    openTerminalDraft: (target: NewTabTarget) => void
    /**
     * Open the Browser launcher. An empty target follows the current tab
     * context, as the Agent and Terminal launchers do.
     */
    openBrowser: (target?: NewTabTarget) => void
    openSideChats?: () => void
    /** Open the Computer launcher, with the same rule for an empty target. */
    openComputer: (target?: NewTabTarget) => void
    onReopenClosedTab?: () => void
    canReopenClosedTab?: () => boolean
    /** Online Workers to check for an available browser host. */
    onlineWorkerIds?: () => readonly string[]
  }
  /** Shell chrome state and the mobile overlay owner. */
  chrome: {
    isMobileLayout: () => boolean
    /** The one owner of which mobile overlay (drawers, tab sheet) is up. */
    mobileOverlay: ReturnType<typeof createMobileOverlayState>
    onOpenDraftsDrawer?: (() => void) | undefined
    draftsDrawerOpen?: (() => boolean) | undefined
  }
  /** Active jump to a draft comment or to a side chat, routed from the workspace Review Drawer or from the side chat. */
  reviewJump?: {
    active: () => ReviewJump | undefined
    onConsumed: (nonce: number) => void
    /** Starts a jump to a comment, from the footer of a file that hides it in the shown version. */
    onShowComment: (comment: WorkspaceDraftComment) => void
  } | undefined
  /** Pending file byte-window / line jump routed from Global Search. */
  fileSearchWindow?: {
    active: () => FileSearchWindowRequest | undefined
    onConsumed: (nonce: number) => void
  } | undefined
  /** Pending artifact search query routed from Global Search. */
  artifactSearchQuery?: {
    active: () => ArtifactSearchQueryRequest | undefined
    onConsumed: (nonce: number) => void
  } | undefined
  /** Cross-component refs the renderer threads to its tab content. */
  refs: {
    focusEditorRef: ImperativeRef<EditorFocusRequest>
    getScrollStateRef: ImperativeRef<() => SavedViewportScroll | undefined>
    forceScrollToBottomRef: ImperativeRef<() => void>
  }
  /** Floating-window plumbing. Omit to disable detach/attach support. */
  floatingWindow?: {
    store: ReturnType<typeof createFloatingWindowStore>
    onDetachTab?: (tab: Tab) => void
    onAttachTab?: (tab: Tab) => void
  }
  /** Settings-loading signal used by the empty-tile placeholder. */
  settingsLoading: ReturnType<typeof createLoadingSignal>
  /** User-wide presence state governing when visible terminals claim PTY dimensions. */
  terminalPresence?: TerminalPresence
  /**
   * Open a subagent tab from a background-task row (shared by the sidebar
   * section and the ThinkingIndicator chip popover). Omit to keep rows/chips
   * non-clickable.
   */
  onOpenBackgroundTask?: (item: { childAgentId?: string, parentAgentId?: string, title?: string }, rootAgentId: string) => void
  onGoalAction?: (agentId: string, action: GoalAction) => void
  onOpenArtifact?: (address: ArtifactAddress, origin: { workerId: string, tileId: string, workspaceId: string, parentTabId?: string | undefined, title?: string | undefined, targetTabId?: string | undefined }, mode?: ArtifactViewMode) => void
  onOpenArtifactAsChild?: (address: ArtifactAddress, origin: { workerId: string, tileId: string, workspaceId: string }, title?: string, mode?: ArtifactViewMode) => void
  onOpenArtifactGroup?: (address: ArtifactGroupAddress, origin: { workerId: string, tileId: string, workspaceId: string, title?: string | undefined }, initialSelection?: ArtifactGroupLeafSelection) => void
  onOpenArtifactGroupAsChild?: (address: ArtifactGroupAddress, origin: { workerId: string, tileId: string, workspaceId: string }, title?: string) => void
  onOpenBrowserTab?: (open: BrowserOpen, origin?: PayloadOpenOrigin) => void
  originalViewerCloseFor?: (tab: ArtifactTab | undefined) => (() => Promise<boolean>) | undefined
  onRevealArtifactOrigin?: (tab: Tab) => void
  artifacts?: {
    workers: Accessor<readonly ArtifactCatalogWorkerTarget[]>
    openArtifacts: Accessor<ReadonlyMap<string, OpenArtifactTabInfo>>
  } | undefined
  /**
   * Open an image an agent returned in its own tab. Receives the agent the row
   * belongs to plus the message identity the bubble stamped; the shell resolves
   * it to either a FILE tab (when the provider named a file) or an IMAGE tab.
   */
  onOpenChatImage?: (image: {
    agentId: string
    seq: bigint
    index: number
    filePath?: string
    title: string
    /** The agent's own Worker and checkout, not the focused tile's. */
    workerId: string
    workingDir: string
  }) => void
  /**
   * Branch-menu callbacks for the composer's branch chip. Each receives a
   * fully-built `BranchRef` (the focused agent's repo + the tabs on its
   * branch); the shell opens the dialogs and the new tabs from it. Omit to
   * keep the chip non-interactive.
   */
  branch?: {
    actions?: BranchRefActions
    startActions?: WorkspaceStartActions
    /**
     * Whether the branch's Worker is reachable. Every branch action runs on the
     * machine the repository is on, so the composer's branch chip disables
     * them when it is not — the same guard the sidebar's branch row applies.
     */
    isWorkerKnownOnline?: (workerId: string) => boolean
  }
  /** Activate a local Markdown link or standalone local image clicked inside a tab pane. */
  onActivateLocalLink?: (rawHref: string, source: LocalLinkActivationSource) => void
  /**
   * Open a Browser tab's page in the system's browser. The Desktop app
   * supplies it; omit it in the web client, whose Browser tabs then offer no
   * Open in system browser.
   */
  openInSystemBrowser?: ((target: SystemBrowserTarget) => void) | undefined
  /** Known Workers (online and offline) rendered by `UsageTabView`. */
  usageWorkers?: Accessor<readonly UsageWorkerTarget[]> | undefined
  /** Open the mobile Global Search sheet from the mobile header trigger. */
  onOpenMobileSearch?: (() => void) | undefined
  /**
   * Shared landmark-label cache instantiated by the shell alongside `chatStore`
   * so store invalidations and rail/outline reads observe the same cache.
   * Defaults to an isolated per-renderer cache when omitted in standalone tests.
   */
  landmarkLabels?: LandmarkLabelCache
  /** Global history hooks for chat origin backing and local in-tab sub-location jumps. */
  navigationHistory?: {
    getChatOrigin?: (agentId: string) => SavedViewportScroll | undefined
    setChatOrigin?: (agentId: string, origin: SavedViewportScroll | undefined) => void
    onChatJumpCommitted?: (agentId: string, before: SavedViewportScroll | undefined, after: SavedViewportScroll | undefined, cause: 'visit' | 'cycle') => void
    jumpToChatOrigin?: (agentId: string) => boolean
    onSubLocationChange?: (tab: Tab, subLocation: TabSubLocation, cause: 'visit' | 'cycle') => void
    withArrivalSubLocation?: <T>(tab: Tab, subLocation: TabSubLocation, fn: () => T) => T
    withCause?: <T>(cause: 'visit' | 'cycle', fn: () => T) => T
    captureDeparting?: () => void
    highlightedTileId?: Accessor<string | null>
    tabBarNavigation?: NavigationControlsProps
  } | undefined
}

export function createSurfaceHandleRegistry<H>() {
  const handles = new Map<string, H>()
  const waiters = new Map<string, Set<(handle: H | undefined) => void>>()
  let disposed = false

  const register = (tabId: string, handle: H): (() => boolean) => {
    handles.set(tabId, handle)
    const set = waiters.get(tabId)
    if (set) {
      waiters.delete(tabId)
      for (const resolve of set)
        resolve(handle)
    }
    return () => {
      if (handles.get(tabId) !== handle)
        return false
      handles.delete(tabId)
      return true
    }
  }

  const waitFor = (tabId: string, signal: AbortSignal): Promise<H | undefined> => {
    const existing = handles.get(tabId)
    if (existing)
      return Promise.resolve(existing)
    if (disposed || signal.aborted)
      return Promise.resolve(undefined)
    return new Promise<H | undefined>((resolve) => {
      let settled = false
      let onAbort = () => {}
      const finish = (handle: H | undefined) => {
        if (settled)
          return
        settled = true
        signal.removeEventListener('abort', onAbort)
        const set = waiters.get(tabId)
        if (set) {
          set.delete(finish)
          if (set.size === 0)
            waiters.delete(tabId)
        }
        resolve(handle)
      }
      onAbort = () => finish(undefined)
      let set = waiters.get(tabId)
      if (!set) {
        set = new Set()
        waiters.set(tabId, set)
      }
      set.add(finish)
      signal.addEventListener('abort', onAbort, { once: true })
    })
  }

  const dispose = (): void => {
    disposed = true
    for (const set of waiters.values()) {
      for (const resolve of set)
        resolve(undefined)
    }
    waiters.clear()
  }

  return {
    get: (tabId: string) => handles.get(tabId),
    values: () => handles.values(),
    register,
    waitFor,
    dispose,
  }
}

export function createTileRenderer(opts: TileRendererOpts) {
  const landmarkLabels = opts.landmarkLabels ?? createLandmarkLabelCache()
  const preferences = usePreferences()
  const {
    view,
    metadata,
    selection,
    chatStore,
    agentInputQueueStore,
    controlStore,
    layoutStore,
    agentSessionStore,
    agentActivityStore,
    repoGitStore,
    reviewMarks,
    draftComments,
    workerOnline,
  } = opts.stores
  const drafts = layoutStore.drafts
  const launcher = opts.newTab.launcher
  const { agentOps, termOps } = opts.ops
  const mruEditorDeps = opts.mruEditorDeps
  const openBrowserPage = opts.openInSystemBrowser
  const openBrowserTab = opts.onOpenBrowserTab
  const openOfflineArtifactTab = (
    hostWorkerId: string,
    workingDir: string,
    address: MessageInitShape<typeof ArtifactAddressSchema>,
    title?: string,
  ) => {
    openBrowserTab?.({
      hostWorkerId,
      workingDir,
      offline: true,
      initialDocument: {
        source: { case: 'address', value: address },
        ...(title
          ? { title }
          : {}),
      },
    })
  }

  // The title of an agent tab in any workspace, by its id. A message from
  // another agent states its sender by it, in the transcript and in the queue.
  const agentTabTitle = (tabId: string): string | undefined => view.getAgentTab(tabId)?.title

  // A child tab whose provider rejects direct input is a read-only transcript.
  // Roots and writable children stay interactive. isSteerableAgentTab resolves
  // acceptsMessages with a supportsSubagentSend fallback before hydration.
  //
  // This tab capability controls composer writes and file drops.
  const isSubagentReadOnly = (agentId: string): boolean => {
    const t = view.getAgentTab(agentId)
    // Absent tab -> not read-only: nothing is mounted to refuse, and the write
    // path (insertIntoAgentEditor, the composer gate) answers for itself. isSteerableAgentTab
    // already returns true for a root, so this needs no parentAgentId test of its
    // own -- a second copy of that rule is how the two answers drift apart.
    return t !== undefined && !isSteerableAgentTab(t)
  }
  const { activeWorkspace } = opts.workspace
  const warmWorkspaceIds = createMemo<readonly string[]>(() => {
    if (opts.workspace.warmWorkspaceIds)
      return opts.workspace.warmWorkspaceIds()
    const activeId = activeWorkspace()?.id
    return activeId
      ? [activeId]
      : []
  })
  const isWorkspaceArchived = (workspaceId: string): boolean =>
    opts.workspace.isWorkspaceArchived(workspaceId)
  const isWorkspaceMutatable = (workspaceId: string): boolean =>
    opts.workspace.isWorkspaceMutatable(workspaceId)
  const isActiveWorkspaceArchived = (): boolean => {
    const id = activeWorkspace()?.id
    return id
      ? isWorkspaceArchived(id)
      : false
  }
  const isActiveWorkspaceMutatable = (): boolean => {
    const id = activeWorkspace()?.id
    return id
      ? isWorkspaceMutatable(id)
      : false
  }
  const isWorkspaceOnScreen = (workspaceId: string): boolean =>
    Boolean(workspaceId && activeWorkspace()?.id === workspaceId)
  const actionableStartupPrompt = (tab: AgentTab | undefined) => {
    if (
      tab === undefined
      || isWorkspaceArchived(tab.workspaceId)
      || tab.agentStatus !== AgentStatus.STARTING
      || tab.startupPrompt == null
      || !workerOnline.isOnline(tab.workerId ?? '')
    ) {
      return undefined
    }
    return tab.startupPrompt
  }
  const { handleTabSelect, handleTabClose, setIsTabEditing, isTabEditing, closingTabKeys } = opts.tab
  const startupCloseAction = (tab: Tab | undefined): StartupCloseAction | undefined =>
    tab && canCloseTab(isWorkspaceArchived(tab.workspaceId), tab)
      ? { disabled: closingTabKeys().has(tabKey(tab)), run: () => void handleTabClose(tab) }
      : undefined
  const revealTab = (tab: Tab) => (opts.onRevealArtifactOrigin ?? handleTabSelect)(tab)
  const {
    newAgentLoadingProvider,
    newShellLoading,
    openAgentDraft,
    openTerminalDraft,
    openBrowser,
    openComputer,
  } = opts.newTab
  const { isMobileLayout, mobileOverlay } = opts.chrome
  const isMobileOverlayOpen = () => isMobileLayout() && mobileOverlay.overlay() !== 'none'
  const { focusEditorRef, getScrollStateRef, forceScrollToBottomRef } = opts.refs
  const branchCallbacks = opts.branch
  const { settingsLoading } = opts
  const floatingWindowStore = opts.floatingWindow?.store
  const onDetachTab = opts.floatingWindow?.onDetachTab
  const onAttachTab = opts.floatingWindow?.onAttachTab

  const chatHandlers = createSurfaceHandleRegistry<{ tileId: string, api: ChatScrollApi, isVisible: () => boolean }>()
  const fileHistoryHandles = createSurfaceHandleRegistry<FileHistoryHandle>()
  const artifactGroupHistoryHandles = createSurfaceHandleRegistry<ArtifactGroupHistoryHandle>()
  const usageHistoryHandles = createSurfaceHandleRegistry<UsageHistoryHandle>()
  const sideChatsHistoryHandles = createSurfaceHandleRegistry<SideChatsHistoryHandle>()
  const paneFindHandlers = new Map<string, (initialQuery?: string) => void>()
  const registerPaneFindHandler = (tabId: string, openFind: (initialQuery?: string) => void): (() => void) => {
    paneFindHandlers.set(tabId, openFind)
    return () => {
      if (paneFindHandlers.get(tabId) === openFind)
        paneFindHandlers.delete(tabId)
    }
  }
  onCleanup(() => {
    chatHandlers.dispose()
    fileHistoryHandles.dispose()
    artifactGroupHistoryHandles.dispose()
    usageHistoryHandles.dispose()
    sideChatsHistoryHandles.dispose()
  })
  const [scrollApiVersion, setScrollApiVersion] = createSignal(0)
  const displayedItemForTile = (tileId: string) => resolveDisplayedTileItem(tileId, { selection, drafts, view })
  const getActiveTabForTile = (tileId: string): Tab | null => {
    const item = displayedItemForTile(tileId)
    return item?.kind === 'crdt'
      ? item.tab
      : null
  }
  const focusedTab = () => getActiveTabForTile(layoutStore.focusedTileId()) ?? undefined
  // The shell replaces the entire tile tree at the mobile breakpoint.
  // Only the same library mounted in this update may take the old focus.
  let pendingFocus: { tabId: string, workspaceId: string, focus: LibraryFocus } | undefined
  createComputed(on(isMobileLayout, () => {
    pendingFocus = undefined
    const tab = focusedTab()
    if (tab?.type !== TabType.ARTIFACTS)
      return
    const focus = focusedLibraryAction(document.getElementById(`panel-${tab.id}`))
    if (focus) {
      pendingFocus = { tabId: tab.id, workspaceId: tab.workspaceId, focus }
      queueMicrotask(() => {
        pendingFocus = undefined
      })
    }
  }, { defer: true }))

  // Only the focused tile owns the shell callbacks. A background chat can
  // finish mounting after the focused chat registers.
  createEffect(() => {
    scrollApiVersion()
    const tab = focusedTab()
    const registered = tab?.type === TabType.AGENT
      ? chatHandlers.get(tab.id)
      : undefined
    const api = registered?.tileId === layoutStore.focusedTileId()
      ? registered?.api
      : undefined
    getScrollStateRef.set(api?.getScrollState)
    forceScrollToBottomRef.set(api?.forceScrollToBottom)
  })
  const navigation = createMemo(() => {
    const tab = focusedTab()
    return JSON.stringify([
      activeWorkspace()?.id,
      layoutStore.focusedTileId(),
      tab?.type,
      tab?.id,
    ])
  })
  let navigationVersion = 0
  let lastNavigation = untrack(navigation)
  let activeArtifactSeek: { navigation: string, controller: AbortController } | undefined

  function cancelArtifactOriginSeek() {
    activeArtifactSeek?.controller.abort()
    activeArtifactSeek = undefined
  }
  onCleanup(cancelArtifactOriginSeek)

  createEffect(() => {
    const currentNavigation = navigation()
    if (currentNavigation !== lastNavigation) {
      lastNavigation = currentNavigation
      navigationVersion++
      if (activeArtifactSeek && currentNavigation !== activeArtifactSeek.navigation)
        cancelArtifactOriginSeek()
    }
  })

  const revealChatTarget = async (target: {
    viewerId?: string | undefined
    workerId: string
    agentId: string
    seq: bigint
    messageId: string
    partId?: string | undefined
    partField?: string | undefined
    query?: string | undefined
    signal?: AbortSignal | undefined
    notifyOnUnavailable?: boolean | undefined
    recordHistory?: boolean | undefined
    navigationCause?: 'visit' | 'cycle' | undefined
  }): Promise<boolean> => {
    const {
      viewerId = '',
      workerId,
      agentId,
      seq,
      messageId,
      partId,
      partField,
      query,
      signal,
      notifyOnUnavailable = false,
      recordHistory = true,
      navigationCause = 'visit',
    } = target
    const fail = () => {
      if (notifyOnUnavailable && !signal?.aborted)
        showWarnToast('The source message is unavailable.')
      return false
    }
    const origin = view.getAgentTab(agentId)
    const reveal = opts.onRevealArtifactOrigin
    if (!origin || origin.workerId !== workerId || !messageId || !reveal)
      return fail()
    const startedAt = navigationVersion
    try {
      if (!await chatStore.jumpToMessagesAroundSeq(workerId, agentId, seq, signal, messageId))
        return fail()
    }
    catch {
      return fail()
    }
    const agent = view.getAgentTab(agentId)
    if (!agent || agent.workerId !== workerId || signal?.aborted || navigationVersion !== startedAt)
      return fail()
    if (!chatStore.getMessages(agentId).some(message => message.id === messageId && message.seq === seq))
      return fail()
    cancelArtifactOriginSeek()
    const wasSameTab = focusedTab()?.id === agentId && activeWorkspace()?.id === agent.workspaceId
    const messageSub: TabSubLocation = {
      kind: 'chat',
      position: { kind: 'message', seq: String(seq), messageId },
    }
    const ownsArrivalHistory = !wasSameTab && opts.navigationHistory?.withArrivalSubLocation !== undefined
    if (!wasSameTab)
      opts.navigationHistory?.captureDeparting?.()
    const runReveal = () => {
      if (ownsArrivalHistory)
        opts.navigationHistory!.withArrivalSubLocation!(agent, messageSub, () => reveal(agent))
      else
        reveal(agent)
    }
    if (navigationCause === 'cycle' && opts.navigationHistory?.withCause)
      opts.navigationHistory.withCause('cycle', runReveal)
    else
      runReveal()
    if (focusedTab()?.id !== agentId || activeWorkspace()?.id !== agent.workspaceId)
      return fail()
    const sourceNavigation = untrack(navigation)
    const seekController = new AbortController()
    activeArtifactSeek = { navigation: sourceNavigation, controller: seekController }
    try {
      const api = (await chatHandlers.waitFor(agentId, seekController.signal))?.api
      const useReveal = (query !== undefined || partId !== undefined || partField !== undefined) && api?.revealSearchMatch !== undefined
      if ((!useReveal && !api?.jumpToMessage) || seekController.signal.aborted || untrack(navigation) !== sourceNavigation)
        return false
      const jumpOpts: { recordHistory?: boolean, cause?: 'visit' | 'cycle' } | undefined = (ownsArrivalHistory || !recordHistory)
        ? { recordHistory: false }
        : (navigationCause === 'cycle' ? { cause: 'cycle' } : undefined)
      const outcome = useReveal
        ? (jumpOpts
            ? await api!.revealSearchMatch!(seq, messageId, partId, query, partField, jumpOpts)
            : await api!.revealSearchMatch!(seq, messageId, partId, query, partField))
        : (jumpOpts
            ? await api!.jumpToMessage!(seq, messageId, jumpOpts)
            : await api!.jumpToMessage!(seq, messageId))
      const stillCurrent = !seekController.signal.aborted && untrack(navigation) === sourceNavigation
      if (stillCurrent && outcome === 'missing') {
        const viewer = viewerId
          ? (view.getArtifactTab(viewerId) ?? view.getArtifactGroupTab(viewerId) ?? view.getArtifactsTab(viewerId))
          : undefined
        if (viewer && opts.onRevealArtifactOrigin)
          opts.onRevealArtifactOrigin(viewer)
        showWarnToast('The source message is unavailable. The saved version is still here.')
      }
      return stillCurrent && outcome === 'found'
    }
    catch {
      return false
    }
    finally {
      if (activeArtifactSeek?.controller === seekController)
        activeArtifactSeek = undefined
    }
  }

  const backToArtifactMessage = async (
    viewerId: string,
    workerId: string,
    agentId: string,
    seq: bigint,
    messageId: string,
    signal: AbortSignal,
    notifyOnUnavailable = false,
    recordHistory = true,
  ) => revealChatTarget({
    viewerId,
    workerId,
    agentId,
    seq,
    messageId,
    signal,
    notifyOnUnavailable,
    recordHistory,
  })

  // Track the single in-flight reveal from the sidebar or Artifacts Library so
  // repeated clicks or renderer disposal cancel stale history lookups.
  let activeRevealController: AbortController | undefined
  onCleanup(() => {
    activeRevealController?.abort()
    activeRevealController = undefined
  })

  const runManagedArtifactReveal = (
    libraryTabId: string,
    workerId: string,
    agentId: string,
    messageSeq: bigint,
    messageId: string,
    callerSignal?: AbortSignal,
    recordHistory = true,
  ): Promise<boolean> => {
    if (callerSignal?.aborted)
      return Promise.resolve(false)
    activeRevealController?.abort()
    const controller = new AbortController()
    activeRevealController = controller
    const onCallerAbort = () => controller.abort()
    callerSignal?.addEventListener('abort', onCallerAbort, { once: true })
    return backToArtifactMessage(libraryTabId, workerId, agentId, messageSeq, messageId, controller.signal, true, recordHistory)
      .finally(() => {
        callerSignal?.removeEventListener('abort', onCallerAbort)
        if (activeRevealController === controller)
          activeRevealController = undefined
      })
  }
  const selectionTabs = createMemo(mruEditorDeps.mruTabs)
  const resolveSelectionDestination = createSelectionDestinationResolver({
    ...mruEditorDeps,
    mruTabs: selectionTabs,
    isArchived: isActiveWorkspaceArchived,
    acceptsComposerText: (agentId) => {
      const request = controlStore.shownRequest(agentId)
      const group = controlStore.shownQuestionGroup(agentId)
      const currentPage = getEditorRef(agentId)
        ? undefined
        : savedControlCurrentPage(request, group)
      return controlAcceptsComposerText(request, group, currentPage)
    },
    visibleAgentIds: opts.visibleAgentIds,
    checkout: source => tabGitToplevelForKey(source, repoGitStore),
    homeDir: workerInfoStore.getHomeDir,
  })

  const getWindowIdForTile = (tileId: string) => floatingWindowStore?.getWindowForTile(tileId) ?? null

  const focusTile = (tileId: string) => {
    focusTileShared(layoutStore, floatingWindowStore, tileId)
  }

  const activateTile = (tileId: string) => {
    focusTile(tileId)
    const tab = getActiveTabForTile(tileId)
    if (tab)
      selection.setActive(tab)
  }

  /**
   * Build a stable object with reactive getters for `MarkdownLocalLinkProvider`
   * so tab metadata updates propagate without remounting keyed `<For>` panes.
   */
  const buildLocalLinkContext = (spec: {
    workerId: () => string
    baseDir: (flavor: PathFlavor) => string
    workingDir: () => string
    homeDir: () => string
    activateSource?: () => void
  }): MarkdownLocalLinkContextValue | undefined => {
    const onActivateLocalLink = opts.onActivateLocalLink
    if (!onActivateLocalLink)
      return undefined
    return createMarkdownLocalLinkContext({
      workerId: spec.workerId,
      baseDir: spec.baseDir,
      workingDir: spec.workingDir,
      homeDir: spec.homeDir,
      workerOs: workerId => workerInfoStore.getOs(workerId),
      getOnActivate: () => onActivateLocalLink,
      canOpenChild: isActiveWorkspaceMutatable,
      ...(spec.activateSource
        ? { activateSource: spec.activateSource }
        : {}),
    })
  }

  // Pick the owner (main layout vs. one floating window) for a tile and
  // dispatch through the LayoutOwner interface so we don't repeat the
  // windowId branch at every call site.
  const ownerOf = (tileId: string): LayoutOwner => {
    const windowId = getWindowIdForTile(tileId)
    return windowId
      ? floatingWindowStore!.owner(windowId)
      : layoutStore.owner()
  }

  const {
    draftClose,
    requestCloseTile,
    requestCloseGrid,
    requestCloseFloatingWindow,
  } = createReviewedTileClose({
    view,
    selection,
    layoutStore,
    ...(floatingWindowStore ? { floatingWindowStore } : {}),
    ...(drafts ? { drafts } : {}),
    ...(launcher ? { launcher } : {}),
    closeTabTree: opts.tab.closeTabTree,
    isWorkspaceOnScreen,
    isWorkspaceMutatable,
    getWindowIdForTile,
    collectGridTileIds: (gridId, ownerTileId) => ownerOf(ownerTileId).collectTileIdsInGrid(gridId),
  })

  const panePool = createTilePanePool()
  const [panePoolVersion, setPanePoolVersion] = createSignal(0)
  onCleanup(onStorageAccountChange(() => {
    panePool.reset()
    setPanePoolVersion(v => v + 1)
  }))

  // Per-root predicate memos: one batched DFS per mounted layout root (one per
  // warm workspace plus one per floating window). Each root has its own memo so
  // mutating one (e.g. dragging window A or editing workspace B) doesn't
  // re-walk the others.
  const warmMainPredicateEntries = mapArray(
    warmWorkspaceIds,
    (wsId) => {
      const memo = createMemo(() => {
        const root = layoutStore.rootForWorkspace(wsId)
        return root
          ? buildTilePredicateMap(root, 'main')
          : new Map<string, TilePredicates>()
      })
      return [wsId, memo] as const
    },
  )
  const warmMainPredicatesById = createMemo(() => new Map(warmMainPredicateEntries()))
  // `mapArray` reuses entries by reference, so each per-window memo is
  // created exactly once per window instance and torn down on removal.
  // Emit `[id, memo]` tuples here so the consolidated index below can
  // build a `Map` directly without a second indexing walk.
  const windowPredicateEntries = mapArray(
    () => floatingWindowStore?.state.windows ?? [],
    (w) => {
      const memo = createMemo(() => buildTilePredicateMap(w.layoutRoot, 'floating'))
      return [w.id, memo] as const
    },
  )
  // Map<windowId, perWindowPredicateMemo> built in one pass; rebuilt only
  // when the window list reshapes (insert/remove/reorder).
  const windowPredicatesById = createMemo(() => new Map(windowPredicateEntries()))
  const lookupPredicates = (tileId: string, workspaceId: string): TilePredicates | undefined => {
    const windowId = getWindowIdForTile(tileId)
    if (windowId === null) {
      const warmEntry = warmMainPredicatesById().get(workspaceId)
      if (warmEntry)
        return warmEntry().get(tileId)
      return buildTilePredicateMap(layoutStore.state.root, 'main').get(tileId)
    }
    return windowPredicatesById().get(windowId)?.().get(tileId)
  }

  const splitTile = (tileId: string, direction: SplitOrientation) => {
    ownerOf(tileId).splitTile(tileId, direction)
  }

  const makeGrid = (tileId: string, rows: number, cols: number) => {
    ownerOf(tileId).makeGrid(tileId, rows, cols)
  }

  const handleTileClose = (tileId: string, workspaceId: string) => {
    const p = lookupPredicates(tileId, workspaceId)
    if (p?.closeMode.kind === 'grid')
      requestCloseGrid(p.closeMode.gridId, tileId)
    else
      requestCloseTile(tileId)
  }

  // Build the shared TileActions bag. Tile and the tile-level overflow menu
  // in TabBar both consume the same shape (TileActionsMenu's TileActions);
  // construct once per tile so the two surfaces stay in sync. Reads
  // predicates once per call instead of three times.
  const buildTileActions = (tileId: string, workspaceId: string): TileActions => {
    const p = lookupPredicates(tileId, workspaceId)
    return {
      closeMode: p?.closeMode ?? CLOSE_MODE_NONE,
      canSplit: p?.canSplit ?? false,
      canMakeGrid: p?.canMakeGrid ?? false,
      onSplit: (direction) => {
        splitTile(tileId, direction)
      },
      onMakeGrid: (rows, cols) => {
        makeGrid(tileId, rows, cols)
      },
      onClose: () => handleTileClose(tileId, workspaceId),
    }
  }

  const resolveFocusedTab = (): Tab | null => {
    const tileId = layoutStore.focusedTileId()
    return tileId
      ? getActiveTabForTile(tileId)
      : null
  }

  // Background-task registry helpers. The registry is keyed by ROOT owner id,
  // so resolve up to the root for a child tab. Only roots key a registry, so a
  // child ChatView correctly shows no chip (empty).
  // One definition of "this tab's registry rows", and one INSTANCE of it: the
  // shell builds it and hands the same object to the close guard.
  const taskScope = opts.taskScope
  const bgRootFor = taskScope.rootFor
  const bgTasksFor = taskScope.rootTasksFor
  const contextKey = (workerId: string, agentId: string) => JSON.stringify([workerId, agentId])
  const contextKeys = createMemo(() => {
    const keys = new Set<string>()
    for (const wsId of warmWorkspaceIds()) {
      for (const tab of view.forWorkspace(wsId)) {
        if (tab.type === TabType.AGENT)
          keys.add(contextKey(tab.workerId ?? '', tab.id))
        else if (tab.type === TabType.IMAGE && tab.imageAgentId)
          keys.add(contextKey(tab.workerId ?? '', tab.imageAgentId))
      }
    }
    return [...keys]
  })
  const contexts = createMemo(mapArray(contextKeys, (key) => {
    const [workerId, agentId] = JSON.parse(key) as [string, string]
    const backgroundRows = createMemo(() => new Map(bgTasksFor(agentId).map(row => [row.rowKey, row])))
    const resolver = createMessageContextResolver({
      scopeKey: key,
      messages: () => chatStore.getMessages(agentId),
      messageVersion: () => chatStore.getMessageVersion(agentId),
      contentVersion: chatStore.getMessageContentVersion,
      spanMessage: (identity, side) => chatStore.getSpanMessage(agentId, identity, side),
      messageBySeq: seq => chatStore.getLoadedMessageBySeq(agentId, seq),
      fetchSpan: async (identity, signal) => {
        if (!workerId)
          throw new Error('The Worker is unavailable')
        return (await workerAgent.getAgentSpanMessages(workerId, { agentId, ...identity }, { signal })).messages
      },
      fetchMessage: async (seq, signal) => {
        if (!workerId)
          throw new Error('The Worker is unavailable')
        const response = await workerAgent.getAgentMessages(
          workerId,
          {
            agentId,
            lookups: [
              { seq, precedingRows: 0 },
            ],
          },
          { signal },
        )
        if (response.servedLookups === 0)
          throw new Error('The message is too large to fetch')
        return response.messages.find(msg => msg.seq === seq)
      },
      fetchFileImage: (path, signal) => readWorkerImage(workerId, path, view.getAgentTab(agentId)?.workingDir, signal),
      fetchFileImageSize: (path, signal) => readWorkerImageSize(workerId, path, view.getAgentTab(agentId)?.workingDir, signal),
      subscribe: observer => chatStore.subscribeMessages(agentId, observer),
      subscribeWindowChanges: observer => chatStore.subscribeWindowChanges(agentId, observer),
      retainContentVersion: id => chatStore.retainMessageContentVersion(agentId, id),
      backgroundTask: rowKey => backgroundRows().get(rowKey),
      progress: identity => chatStore.getToolProgress(agentId, identity),
      holdsOldest: () => !chatStore.hasOlderMessages(agentId),
      holdsNewest: () => !chatStore.hasNewerMessages(agentId),
    })
    return [key, resolver] as const
  }))
  const contextIndex = createMemo(() => new Map(contexts()))
  const messageContext = (workerId: string, agentId: string) => contextIndex().get(contextKey(workerId, agentId))
  // The session goal is ROOT state, like the registry: a child tab shows its
  // root's, because a subagent has no goal of its own.
  const goalFor = (agentId: string) => chatStore.goal.get(bgRootFor(agentId))
  const goalProgressFor = (agentId: string) => chatStore.goal.progress(bgRootFor(agentId))
  const goalActionsFor = (agentId: string) => chatStore.goal.supportedActions(bgRootFor(agentId))
  // Scoped in the store beside the other registry-scoping rules; see
  // chipTasksFor for why a child tab must not show its parent's count.
  // "This tab is a subagent's own transcript." One definition, because the
  // parent link is what four separate call sites were each re-deriving.
  const chipTasksForTab = taskScope.tasksForTab
  // What the THINKING INDICATOR and the Interrupt button read: the Worker's
  // answer, pushed on change and seeded on hydration.
  //
  // A store read, and it must stay one. The browser owns none of the inputs --
  // the provider's turn bookkeeping, the background-task registry, the pending
  // control requests, the process state -- so any answer assembled here is a
  // guess that disagrees with the Worker's, and a wrong answer hides the
  // Interrupt button on a runaway agent. The root/child rule lives in the
  // Worker's derivation too: a subagent's registry row IS its run.
  const agentThinking = (agentId: string) => agentActivityStore.isBusy(agentId)
  // Todos are owned by the root agent (the child has no independent todo list).
  // Resolve to the root so a child tab shows the root's todos, mirroring
  // background tasks. The root entry in the watch plan delivers the live updates.
  const todosFor = (agentId: string) => chatStore.todos.get(bgRootFor(agentId))
  const onOpenBackgroundTask = opts.onOpenBackgroundTask
  const onGoalAction = opts.onGoalAction
  const onOpenChatImage = opts.onOpenChatImage

  /**
   * The pop-out / pop-in affordance for ONE tab of a tile.
   *
   * Whether a tile is floating is a property of the TILE, not of a tab
   * (`getWindowIdForTile`), so every tab in it shares the predicate and the label;
   * only the handler's argument differs. Both the tile-level menu (through the
   * tile's active tab) and each tab's own context menu read this one function.
   */
  const tabPopFor = (tileId: string, tab: Tab): TilePopAction | undefined => {
    const inMain = getWindowIdForTile(tileId) === null
    const handler = inMain ? onDetachTab : onAttachTab
    if (!handler)
      return undefined
    return {
      label: inMain ? 'Pop Out to Floating Window' : 'Pop In to Main Window',
      testId: inMain ? 'pop-out-button' : 'pop-in-button',
      onClick: () => handler(tab),
    }
  }

  /**
   * The tab bar's new-tab config, rebuilt per read so the loaded lists stay
   * reactive. The optional fields are omitted while their loads answer
   * undefined: TabBar's prop types take no explicit undefined.
   */
  const buildNewTabProps = (tileId: string, workerId: string, workspaceId: string) => {
    const providers = agentOps.providerStore.providers(workerId)
    const shells = termOps.availableShells()
    const defaultShell = termOps.defaultShell()
    const loadingProvider = newAgentLoadingProvider()
    const mutatable = isWorkspaceMutatable(workspaceId)
    return {
      showAddButton: mutatable,
      onOpenMenu: () => activateTile(tileId),
      onNewAgent: (provider?: AgentProvider) => {
        activateTile(tileId)
        return agentOps.handleOpenAgent(provider)
      },
      onNewTerminalWithShell: (shell: string) => {
        activateTile(tileId)
        return termOps.handleOpenTerminalWithShell(shell)
      },
      // An empty target: the launcher starts in the folder of the active tab,
      // as the direct starts above do. See `resolveLaunchContext`.
      onNewAgentAdvanced: () => {
        activateTile(tileId)
        openAgentDraft({})
      },
      onNewTerminalAdvanced: () => {
        activateTile(tileId)
        openTerminalDraft({})
      },
      onNewBrowser: () => {
        activateTile(tileId)
        openBrowser()
      },
      ...(opts.newTab.openSideChats
        ? {
            onOpenSideChats: () => {
              activateTile(tileId)
              opts.newTab.openSideChats?.()
            },
          }
        : {}),
      onNewComputer: () => {
        activateTile(tileId)
        openComputer()
      },
      ...(opts.newTab.onReopenClosedTab
        ? {
            onReopenClosedTab: opts.newTab.onReopenClosedTab,
            canReopenClosedTab: opts.newTab.canReopenClosedTab?.() ?? false,
          }
        : {}),
      ...optionalProp(
        'browserInfo',
        mutatable && workerId && workerOnline.isOnline(workerId)
          ? resolveBrowserMenuInfo(
              workerId,
              (opts.newTab.onlineWorkerIds?.() ?? []).filter(id => workerOnline.isOnline(id)),
              id => workerBrowserInfoStore.browserInfo(id),
            )
          : undefined,
      ),
      ...(providers !== undefined
        ? { availableProviders: providers }
        : {}),
      ...(shells !== undefined
        ? { availableShells: shells }
        : {}),
      ...(defaultShell !== undefined
        ? { defaultShell }
        : {}),
      ...(loadingProvider !== undefined
        ? { newAgentLoadingProvider: loadingProvider }
        : {}),
      newShellLoading: newShellLoading(),
    }
  }

  // A child can live in another tile or a floating window. Share each
  // workspace's counts across all strips and the mobile sheet so background
  // warm workspaces keep accurate counts without re-reading on switch.
  const childCountEntries = mapArray(
    warmWorkspaceIds,
    (wsId) => {
      const memo = createMemo(
        () => tabChildCounts(view.forWorkspace(wsId)),
        {},
        { equals: shallowEqual },
      )
      return [wsId, memo] as const
    },
  )
  const childCountsByWorkspace = createMemo(() => new Map(childCountEntries()))
  const childCountForWorkspace = (workspaceId: string, tab: Tab): number => {
    const counts = childCountsByWorkspace().get(workspaceId)
    if (counts)
      return counts()[tabKey(tab)] ?? 0
    return tabChildCounts(view.forWorkspace(workspaceId))[tabKey(tab)] ?? 0
  }

  const createTabBarForTile = (tileId: string, workspaceId: string, actions?: () => TileActions) => {
    // Reactive accessor either way: callers from `renderTile` pass their
    // own memo (so predicate updates propagate to surviving leaves); the
    // fallback path (mobile layout's focused-tile bar) creates one here
    // so it re-fires when `warmMainPredicatesById` updates without tileId
    // changing.
    const workerId = () => getActiveTabForTile(tileId)?.workerId ?? ''
    const newTabProps = createMemo(() => buildNewTabProps(tileId, workerId(), workspaceId))
    let liveActions: () => TileActions
    if (actions) {
      liveActions = actions
    }
    else {
      const fallbackActions = createMemo(() => buildTileActions(tileId, workspaceId))
      liveActions = fallbackActions
    }
    return (
      <TabBar
        workspaceId={workspaceId}
        tileId={tileId}
        launcher={launcher}
        tabs={view.forTile(tileId)}
        childCount={tab => childCountForWorkspace(workspaceId, tab)}
        isWorkerStreamOnline={workerOnline.isOnline}
        activeTabKey={selection.activeKeyForTile(tileId)}
        archived={isWorkspaceArchived(workspaceId)}
        closingTabKeys={closingTabKeys()}
        isEditingRef={setIsTabEditing}
        onSelect={handleTabSelect}
        onClose={handleTabClose}
        focusedTileId={layoutStore.focusedTileId}
        onRename={(tab, title) => renameTab({ view, metadata }, tab, title)}
        newTab={newTabProps()}
        {...(isMobileLayout()
          ? {
              mobile: {
                overlay: mobileOverlay.overlay,
                onToggleDrawer: mobileOverlay.toggleDrawer,
                onToggleSheet: mobileOverlay.toggleSheet,
                onCloseSheet: mobileOverlay.closeSheet,
                draftCount: () => draftComments?.draftCount() ?? 0,
                onToggleDrafts: mobileOverlay.toggleDrafts,
                onOpenSearch: () => {
                  mobileOverlay.closeAll()
                  opts.onOpenMobileSearch?.()
                },
              },
            }
          : {})}
        tileActions={liveActions()}
        tabPop={tab => tabPopFor(tileId, tab)}
        tabItemOps={opts.tab.tabItemOps}
        navigation={isMobileLayout() ? opts.navigationHistory?.tabBarNavigation : undefined}
      />
    )
  }

  const tabBarElement = () => createTabBarForTile(layoutStore.focusedTileId(), activeWorkspace()?.id ?? '')

  const TileTerminalPane: Component<{
    terminals: TerminalTab[]
    activeTerminalId: string | null
    visible: boolean
    tileFocused: boolean
  }> = (props) => {
    return (
      <div
        class={styles.tilePane}
        classList={{ [styles.tilePaneHidden]: !props.visible }}
      >
        <TerminalView
          terminals={props.terminals}
          isWorkerStreamOnline={workerOnline.isOnline}
          getLastOffset={id => metadata.get(id)?.lastOffset}
          activeTerminalId={props.activeTerminalId}
          visible={props.visible}
          tileFocused={props.tileFocused}
          tabEditing={() => isTabEditing() || isMobileOverlayOpen()}
          onInput={termOps.handleTerminalInput}
          onResize={termOps.handleTerminalResize}
          onContentReady={id => metadata.patch(id, { contentReady: true })}
          onRestart={isWorkspaceArchived(activeWorkspace()?.id ?? '')
            ? undefined
            : termOps.restartTerminal}
          startupCloseAction={id => startupCloseAction(props.terminals.find(tab => tab.id === id))}
          presenceActive={opts.terminalPresence?.active() ?? true}
          presenceEpoch={opts.terminalPresence?.epoch() ?? 0}
          workspaceArchived={isActiveWorkspaceArchived()}
        />
      </div>
    )
  }

  const isWorkerReachable = (workerId: string) =>
    workerOnline.isOnline(workerId) && (opts.branch?.isWorkerKnownOnline?.(workerId) ?? true)

  const renderTileContent = (tileId: string, workspaceId: string) => {
    const workspaceOnScreen = () => isWorkspaceOnScreen(workspaceId)
    const workspaceArchived = () => isWorkspaceArchived(workspaceId)
    const displayed = createMemo(() => displayedItemForTile(tileId))
    const workspaceFocusedTileId = () =>
      layoutStore.focusedTileIdFor(workspaceId)
      ?? layoutStore.firstLeafIdFor(workspaceId)
      ?? ''
    const isSoleMainTileForWorkspace = () => {
      if (floatingWindowStore?.getWindowForTile(tileId))
        return false
      const root = layoutStore.rootForWorkspace(workspaceId)
      return root
        ? !hasMultipleLeaves(root)
        : !layoutStore.hasMultipleTiles()
    }
    // A selected draft takes precedence over the implicit launcher.
    const emptyContent = createMemo(() => {
      if (!workspaceId || !drafts || !launcher)
        return undefined
      const item = displayed()
      if (item)
        return item.kind === 'draft' ? item : undefined
      if (workspaceArchived() || (!isSoleMainTileForWorkspace() && workspaceFocusedTileId() !== tileId) || view.forTile(tileId).length || !layoutStore.hasProjectedTreeFor(workspaceId))
        return undefined
      return { kind: 'draft' as const, draft: untrack(() => drafts.empty({ workspaceId, tileId })) }
    })
    const draft = () => {
      const content = emptyContent()
      return content?.kind === 'draft' ? content.draft : undefined
    }
    // Memoised so the per-tile JSX bindings below can read `tab()` (and the
    // discriminated wrappers) many times per render without re-resolving the
    // tile's active tab through the projection on each access.
    const tab = createMemo(() => {
      const item = displayed()
      return item?.kind === 'crdt'
        ? item.tab
        : null
    })
    const utilityKey = createMemo(() => {
      const active = tab()
      return workspaceOnScreen() && active && isUtilityTabType(active.type) ? tabKey(active) : undefined
    })
    const isPaneOnScreen = (type: TabType, id: string) => {
      if (!workspaceOnScreen())
        return false
      const current = tab()
      return current?.type === type && current.id === id
    }
    const agentTab = () => {
      const t = tab()
      return t?.type === TabType.AGENT
        ? t
        : null
    }
    const activateTabSource = (current: Tab | null | undefined) => {
      activateTile(tileId)
      if (current)
        selection.setActive(current)
    }
    const openTileArtifact = (
      workerId: string,
      workspaceId: string,
      address: ArtifactAddress,
      extra?: { parentTabId?: string | undefined, title?: string | undefined, targetTabId?: string | undefined },
    ) => {
      opts.onOpenArtifact?.(address, {
        workerId,
        workspaceId,
        tileId,
        ...(extra?.parentTabId
          ? { parentTabId: extra.parentTabId }
          : {}),
        ...(extra?.title
          ? { title: extra.title }
          : {}),
        ...(extra?.targetTabId
          ? { targetTabId: extra.targetTabId }
          : {}),
      })
    }
    const openTileArtifactGroup = (workerId: string, workspaceId: string, address: ArtifactGroupAddress, title?: string) =>
      opts.onOpenArtifactGroup?.(address, { workerId, workspaceId, tileId, title })
    /**
     * What an artifact viewer needs from its tab. A tab of one artifact and a tab of a
     * group share it, because both show one artifact version at a time.
     */
    const createArtifactViewerHost = (viewerTabId: string, viewerTab: () => ArtifactTab | ArtifactGroupTab | undefined) => {
      const [meta, setMeta] = createSignal<ArtifactRevisionMeta>()
      const workingDir = () => {
        const shown = meta()
        // The version knows its own directory. The directories after it are guesses
        // for a version that has none, or whose source this caller may not see.
        if (shown?.workingDir)
          return shown.workingDir
        const originDir = shown?.originAgentId
          ? view.getAgentTab(shown.originAgentId)?.workingDir
          : undefined
        if (originDir)
          return originDir
        const current = viewerTab()
        if (current?.workingDir)
          return current.workingDir
        if (current?.workspaceId && current.workerId) {
          return view.forWorkspace(current.workspaceId).find(
            candidate => candidate.workerId === current.workerId && candidate.workingDir,
          )?.workingDir ?? ''
        }
        return ''
      }
      const localLinkContext = buildLocalLinkContext({
        workerId: () => viewerTab()?.workerId ?? '',
        baseDir: workingDir,
        workingDir,
        homeDir: () => workerInfoStore.getHomeDir(viewerTab()?.workerId ?? ''),
        activateSource: () => activateTabSource(viewerTab()),
      })
      const viewer: ArtifactViewerHandlers = {
        backToMessage: (...source) => backToArtifactMessage(viewerTabId, ...source),
        onOpenProvenanceInBrowser: (prov) => {
          const existing = prov.tabId
            ? view.getBrowserTab(prov.tabId)
            : undefined
          if (existing) {
            revealTab(existing)
            return
          }
          if (isSyntheticOfflineDocumentUrl(prov.sanitizedUrl)) {
            showWarnToast('Cannot reopen offline preview. The originating offline preview tab is closed.')
            return
          }
          const current = viewerTab()
          if (current?.workerId) {
            openBrowserTab?.({
              hostWorkerId: current.workerId,
              workingDir: workingDir(),
              ...(prov.sanitizedUrl
                ? { url: prov.sanitizedUrl }
                : {}),
            })
          }
        },
        onOpenInOfflineBrowserTab: (info) => {
          const current = viewerTab()
          if (current?.workerId)
            openOfflineArtifactTab(current.workerId, workingDir(), info.address, info.title)
        },
        selectionDestination: (agentId) => {
          const source = viewerTab()
          const dir = workingDir()
          return source?.workerId
            ? resolveSelectionDestination({
                workerId: source.workerId,
                ...(agentId
                  ? { agentId }
                  : {}),
                ...(dir
                  ? { workingDir: dir }
                  : {}),
              })
            : undefined
        },
      }
      return { localLinkContext, viewer, onRevisionMeta: setMeta }
    }
    const terminalTab = () => {
      const t = tab()
      return t?.type === TabType.TERMINAL
        ? t
        : null
    }
    const terminalLocalLinkContext = buildLocalLinkContext({
      workerId: () => terminalTab()?.workerId ?? '',
      baseDir: () => terminalTab()?.workingDir ?? '',
      workingDir: () => terminalTab()?.workingDir ?? '',
      homeDir: () => workerInfoStore.getHomeDir(terminalTab()?.workerId ?? ''),
      activateSource: () => activateTabSource(terminalTab()),
    })
    const fileTab = () => {
      const t = tab()
      return t?.type === TabType.FILE
        ? t
        : null
    }
    const imageTab = () => {
      const t = tab()
      return t?.type === TabType.IMAGE
        ? t
        : null
    }
    const browserTab = () => {
      const t = tab()
      return t?.type === TabType.BROWSER
        ? t
        : null
    }
    const computerTab = () => {
      const t = tab()
      return t?.type === TabType.COMPUTER
        ? t
        : null
    }
    // Lazy-mount panes with a per-tile warm LRU pool (cap 6), preserving mount
    // insertion order so `<For>` never moves DOM nodes (keeping scroll position
    // and focus intact when tabs reorder or new tabs open beside them).
    onCleanup(() => {
      panePool.deleteTile(tileId)
    })
    const sameStringArray = (a: readonly string[], b: readonly string[]): boolean =>
      a.length === b.length && a.every((v, i) => v === b[i])
    const tileTabKeys = createMemo(
      () => view.forTile(tileId).map(tabKey),
      undefined,
      { equals: sameStringArray },
    )
    const liveKeys = createMemo(() => new Set(tileTabKeys()))
    // A draft may cover the selected tab or resolve to a newly published tab.
    // Keep both panes warm. Every tab in this list belongs to this tile, so
    // resolving its selection once also avoids an MRU scan per tab on reload.
    const selectedPaneKey = createMemo(() => selection.activeKeyForTile(tileId))
    const activePaneKey = createMemo(() => {
      const current = tab()
      return current
        ? tabKey(current)
        : null
    })
    const mountedPaneKeys = createMemo(
      () => {
        panePoolVersion()
        const selected = selectedPaneKey()
        return panePool.mountedIdsForTile(tileId, liveKeys(), activePaneKey(), selected ? [selected] : [])
      },
      undefined,
      { equals: sameStringArray },
    )
    // One pass over the LRU-capped `mountedPaneKeys` produces per-type ID
    // buckets for the `<For>` loops below. Keying on `mountedPaneKeys` keeps
    // title, badge, and status updates from re-running pool eviction or
    // re-bucketing the tile's panes.
    const tabsByType = createMemo(() => {
      const agent: string[] = []
      const file: string[] = []
      const image: string[] = []
      const artifact: string[] = []
      const artifactGroup: string[] = []
      const artifacts: string[] = []
      const terminal: string[] = []
      const browser: string[] = []
      const computer: string[] = []
      const usage: string[] = []
      const sideChats: string[] = []
      for (const key of mountedPaneKeys()) {
        const t = untrack(() => view.get(key))
        if (!t)
          continue
        if (t.type === TabType.AGENT)
          agent.push(t.id)
        else if (t.type === TabType.FILE)
          file.push(t.id)
        else if (t.type === TabType.IMAGE)
          image.push(t.id)
        else if (t.type === TabType.ARTIFACT)
          artifact.push(t.id)
        else if (t.type === TabType.ARTIFACT_GROUP)
          artifactGroup.push(t.id)
        else if (t.type === TabType.ARTIFACTS)
          artifacts.push(t.id)
        else if (t.type === TabType.TERMINAL)
          terminal.push(t.id)
        else if (t.type === TabType.BROWSER)
          browser.push(t.id)
        else if (t.type === TabType.COMPUTER)
          computer.push(t.id)
        else if (t.type === TabType.USAGE)
          usage.push(t.id)
        else if (t.type === TabType.SIDE_CHATS)
          sideChats.push(t.id)
      }
      return {
        agent,
        file,
        image,
        artifact,
        artifactGroup,
        artifacts,
        terminal,
        browser,
        computer,
        usage,
        sideChats,
      }
    })
    // The panes below key their `<For>`s on TAB IDs, not on the `Tab` objects.
    //
    // A `Tab` is a JOIN result (see tabView), rebuilt whenever ANY field it derives
    // from `tabMetadata` changes -- a title rename, a git badge refresh, an agent
    // status flip, or a notification badge. `<For>` keys by item IDENTITY, so
    // keying a pane on the object tore the whole pane down and rebuilt it on any
    // such update, discarding the user's in-progress text selection, lifted
    // per-message expand/collapse choices, and reading position.
    //
    // A pane's identity is its tab id and nothing else. Ids are strings, so the
    // array equality guard means each `<For>` sees a change only when a tab is
    // actually added, removed, or evicted from the tile pool; every other field
    // is read reactively INSIDE the row, which is where a change should land.
    const tileAgentTabIds = createMemo(() => tabsByType().agent, undefined, { equals: sameStringArray })
    const tileFileTabIds = createMemo(() => tabsByType().file, undefined, { equals: sameStringArray })
    const tileImageTabIds = createMemo(() => tabsByType().image, undefined, { equals: sameStringArray })
    const tileArtifactTabIds = createMemo(() => tabsByType().artifact, undefined, { equals: sameStringArray })
    const tileArtifactGroupTabIds = createMemo(() => tabsByType().artifactGroup, undefined, { equals: sameStringArray })
    const tileArtifactsTabIds = createMemo(() => tabsByType().artifacts, undefined, { equals: sameStringArray })
    const tileBrowserTabIds = createMemo(() => tabsByType().browser, undefined, { equals: sameStringArray })
    const tileComputerTabIds = createMemo(() => tabsByType().computer, undefined, { equals: sameStringArray })
    /** The parts of a Browser or Computer pane that connect it to the shell. Each function reads the present tab. */
    const createLivePaneWiring = (tabType: TabType, tabId: string, current: () => BrowserTab | ComputerTab | undefined) => {
      const onScreen = () => isPaneOnScreen(tabType, tabId) && current()?.workspaceId === workspaceId
      return {
        onScreen,
        agents: createBrowserAgentDirectory({
          view,
          repoGitStore,
          agentActivityStore,
          // The tile of the live tab takes the new agent, and its tab context
          // fills a target that the tab leaves open. The live tab stays on
          // screen, so its pick popover stays too.
          openAgent: (target) => {
            activateTile(tileId)
            return agentOps.handleOpenAgent(undefined, target, { select: false })
          },
        }, current),
        resolveTab: (id: string) => view.getAgentTab(id) ?? view.getTerminalTab(id),
        onShowAgent: (agentId: string) => {
          const agent = view.getAgentTab(agentId)
          if (agent && onScreen())
            revealTab(agent)
        },
        onOpenArtifact: (workerId: string, address: ArtifactAddress, title?: string) => {
          const workspace = current()?.workspaceId
          if (workspace && workerId)
            openTileArtifact(workerId, workspace, address, { title })
        },
      }
    }
    const tileUsageTabIds = createMemo(() => tabsByType().usage, undefined, { equals: sameStringArray })
    const tileSideChatsTabIds = createMemo(() => tabsByType().sideChats, undefined, { equals: sameStringArray })
    const tileTerminalTabIds = createMemo(() => tabsByType().terminal, undefined, { equals: sameStringArray })
    const tileTerminals = createMemo<TerminalTab[]>(() => {
      const ids = tileTerminalTabIds()
      if (ids.length === 0)
        return []
      const result: TerminalTab[] = []
      for (const id of ids) {
        const entry = view.getTerminalTab(id)
        if (entry)
          result.push(entry)
      }
      return result
    })
    const hasTerminals = () => tileTerminalTabIds().length > 0
    const inactiveDrafts = () => drafts?.stripForTile(tileId, view.forTile(tileId)).flatMap(item =>
      item.kind === 'draft' && item.draft.id !== draft()?.id
        ? [item.draft]
        : [],
    ) ?? []

    let realPanelsEl: HTMLDivElement | undefined
    // The key becomes null when a draft replaces the pane. Metadata updates
    // rebuild displayed() for the same pane and must leave its menus open.
    createEffect(on(activePaneKey, () => {
      dismissPopoversInSubtree(realPanelsEl)
    }, { defer: true }))

    return (
      <>
        <div ref={realPanelsEl} class={styles.realPanels} hidden={displayed()?.kind === 'draft'} inert={displayed()?.kind === 'draft'}>
          <For each={tileAgentTabIds()}>
            {(agentId) => {
              // A trailing read report can run while Solid disposes the tab.
              // Reading the stale agent memo then can re-enter that disposal.
              let readPositionWorkerId: string | undefined
              const agent = createMemo(() => {
                const tab = view.getAgentTab(agentId)
                readPositionWorkerId = tab?.workerId
                return tab
              })
              const requireWorkerId = (id: string | undefined): string => {
                if (!id)
                  throw new Error('The Worker is unavailable')
                return id
              }
              // Memoize the per-agent resolver lookup so sibling-tab metadata
              // patches that rebuild `contextIndex` do not re-notify ChatView
              // when this agent keeps the same resolver instance.
              const messages = createMemo(() => messageContext(agent()?.workerId ?? '', agentId))
              const timelineLabelFor = (seq: bigint) =>
                landmarkLabels.get(agentId, seq, chatStore.getLoadedMessageRevision(agentId, seq))
              let pendingLabelRequests: LabelRequest[] = []
              const runWarmLabels = (requests: readonly LabelRequest[]): Promise<void> => {
                const resolver = messages()
                const workerId = agent()?.workerId ?? ''
                if (resolver === undefined || !workerId) {
                  pendingLabelRequests = [
                    ...pendingLabelRequests,
                    ...requests,
                  ]
                  return Promise.resolve()
                }
                return landmarkLabels.warm(agentId, requests, {
                  peek: seq => resolver.peek(seq),
                  loadedEndingAt: (seq, count) => chatStore.getLoadedMessagesEndingAt(agentId, seq, count),
                  fetchMessages: async (lookups) => {
                    const resp = await workerAgent.getAgentMessages(requireWorkerId(agent()?.workerId), { agentId, lookups })
                    return { messages: resp.messages, servedLookups: resp.servedLookups }
                  },
                })
              }
              const flushPendingLabels = () => {
                const resolver = messages()
                const workerId = agent()?.workerId ?? ''
                if (resolver === undefined || !workerId || pendingLabelRequests.length === 0)
                  return
                const batch = pendingLabelRequests
                pendingLabelRequests = []
                untrack(() => {
                  void runWarmLabels(batch)
                })
              }
              createEffect(flushPendingLabels)
              // One evaluation per change, and one stable array identity.
              //
              // `agentLifecycle` below is a plain object literal, so Solid treats
              // it as ONE reactive unit: every read re-evaluates every field,
              // including the live progress counters. Without the memo, every
              // progress update walked the parent chain and
              // re-filtered the whole registry, and each fresh array identity
              // defeated BackgroundTaskList's own sort-and-group memo.
              const chipTasks = createMemo(() => chipTasksForTab(agentId))
              // The ROOT registry, unfiltered. `chipTasks` above is chip-scoped --
              // a child tab sees only the rows IT spawned -- so a SendMessage card
              // in a subagent transcript could not resolve a sibling or the parent.
              // Memoized because bgRootFor walks the parent chain on every call.
              /**
               * The ROOT's goal surface, or nothing.
               *
               * Memoized for the reason its two neighbours are: `agentLifecycle`
               * below is one reactive unit, so every read re-ran all four store
               * lookups and three parent-chain walks and minted a fresh object.
               * `ThinkingIndicator` reads this prop three times in one expression.
               *
               * The worker's goal state and supported actions determine visibility.
               */
              const goalSurface = createMemo<GoalSurface | undefined>(() => {
                const rootId = bgRootFor(agentId)
                return goalSurfaceOf(rootId, view.getAgentTab(rootId), {
                  current: goalFor(agentId),
                  progress: goalProgressFor(agentId),
                  actions: goalActionsFor(agentId),
                  onAction: onGoalAction && ((action: GoalAction) => onGoalAction(rootId, action)),
                })
              })

              // Control approval with a memoized boolean and reuse one callback so
              // routine `agent()` patches (such as readSeq updates) do not
              // allocate a fresh closure on every tick.
              const canApproveAutoReviewDenial = createMemo(() => {
                const current = agent()
                return current !== undefined && !isSubagentTab(current) && current.agentStatus === AgentStatus.ACTIVE
              })
              const approveAutoReviewDenial = (messageId: string, reviewId: string) =>
                agentOps.handleApproveAutoReviewDenial(agentId, messageId, reviewId)
              const savePickCrop = async (tabId: string, pickId: string) => {
                const existing = view.getBrowserTab(tabId)
                const targetWorkerId = existing?.workerId
                if (!existing || !targetWorkerId) {
                  showWarnToast('Cannot save element crop. The originating browser tab is no longer open.')
                  return
                }
                const cropWorkspaceId = agent()?.workspaceId ?? (workspaceId || existing.workspaceId || '')
                await publishBrowserCaptureArtifact({
                  workerId: targetWorkerId,
                  tabId,
                  pageId: '',
                  workingDir: existing.workingDir ?? '',
                  capture: { case: 'pickId', value: pickId },
                  toastMessage: 'Saved element crop to Artifacts',
                  errorTitle: 'Cannot save element crop',
                  onOpenArtifact: opts.onOpenArtifact
                    ? (address, title) => openTileArtifact(targetWorkerId, cropWorkspaceId, address, { title })
                    : undefined,
                })
              }

              // A named const with GETTERS, not an inline object literal in the
              // JSX. Solid compiles a literal passed as a prop into ONE getter for
              // the whole object, so any reader that touches one field inside a
              // tracking scope subscribes to every field, including the live
              // progress and activity fields. A
              // bare identifier compiles to a STATIC prop instead, so each getter
              // below is its own reactive read. `renderContext` in MessageBubble is
              // the same pattern for the same reason.
              const agentLifecycle: AgentLifecycleProps = {
                get liveCompaction() { return chatStore.getLiveCompaction(agentId) },
                get liveModelAPIRetry() { return agentSessionStore.getModelAPIRetry(agentId) },
                get agentWorking() { return agentThinking(agentId) },
                get progress() { return agentSessionStore.getProgress(agentId) },
                get agentStatus() { return agent()?.agentStatus },
                get restartAction() {
                  const tab = agent()
                  return tab && opts.tab.tabItemOps?.restartAction?.(tab)
                },
                get closeAction() { return startupCloseAction(agent()) },
                get startupError() { return agent()?.startupError },
                get startupMessage() { return agent()?.startupMessage },
                get onOpenStartupPrompt() {
                  return actionableStartupPrompt(agent()) !== undefined
                    ? () => activateTile(tileId)
                    : undefined
                },
                get providerLabel() { return agentProviderLabel(agent()?.agentProvider) },
                get backgroundTasks() { return chipTasks() },
                // A getter keeps the goal reactive. Absence means that the
                // provider has no session-goal feature, or that the card could
                // hold nothing -- the same rule the sidebar applies, through the
                // same helper. See goalSurface above for why it is a memo.
                get goal() { return goalSurface() },
                // Both callbacks stay omitted when the shell wired none: the
                // prop types take no explicit undefined.
                ...(onOpenBackgroundTask !== undefined
                  ? {
                      onOpenSubagent: (item: BackgroundTaskItem) => onOpenBackgroundTask(item, bgRootFor(agentId)),
                    }
                  : {}),
                // The WORKER travels with the agent, from the tab that owns this
                // transcript. Reading it from the focused tile instead would take
                // it from a different tab: a click lands on this button before the
                // tile's own `onFocus` runs, because that handler sits on the tile
                // and fires on the bubble. The image would then be registered
                // against a worker that has no such agent.
                ...(onOpenChatImage !== undefined
                  ? {
                      onOpenImage: (image: { seq: bigint, index: number, filePath?: string, title: string }) => {
                        activateTile(tileId)
                        onOpenChatImage({
                          ...image,
                          agentId,
                          workerId: agent()?.workerId ?? '',
                          workingDir: agent()?.workingDir ?? '',
                        })
                      },
                    }
                  : {}),
                get todos() { return todosFor(agentId) },
                // A getter, so the control follows the agent. Only a running root agent
                // takes the approval: a stopped agent has no process to record it, and
                // Codex refuses it for a Multi-Agent V2 subagent.
                get onApproveAutoReviewDenial() {
                  return canApproveAutoReviewDenial()
                    ? approveAutoReviewDenial
                    : undefined
                },
              }

              let highestReadSeq = 0n
              let highestReadAtMs: number | undefined
              let hasSyncedReadPosition = false

              const syncedReadPosition = createMemo<StoredReadPosition | undefined>(() => {
                const current = agent()
                const remoteSeq = current?.readSeq
                const remoteAtRaw = current?.readAtMs
                const remoteAtMs = remoteAtRaw !== undefined && remoteAtRaw > 0n
                  ? Number(remoteAtRaw)
                  : undefined
                if (remoteSeq !== undefined || remoteAtRaw !== undefined) {
                  hasSyncedReadPosition = true
                  if (remoteSeq !== undefined && remoteSeq > highestReadSeq) {
                    highestReadSeq = remoteSeq
                    highestReadAtMs = remoteAtMs
                  }
                  else if (
                    (remoteSeq === undefined || remoteSeq === highestReadSeq)
                    && remoteAtMs !== undefined
                    && (highestReadAtMs === undefined || remoteAtMs > highestReadAtMs)
                  ) {
                    highestReadAtMs = remoteAtMs
                  }
                }
                if (!hasSyncedReadPosition)
                  return undefined
                return { seq: highestReadSeq, readAtMs: highestReadAtMs }
              }, undefined, {
                equals: (a, b) => a?.seq === b?.seq && a?.readAtMs === b?.readAtMs,
              })

              const readPositionGet = async (): Promise<StoredReadPosition> => {
                const synced = untrack(syncedReadPosition)
                if (synced !== undefined) {
                  return {
                    seq: highestReadSeq > synced.seq
                      ? highestReadSeq
                      : synced.seq,
                    readAtMs: highestReadSeq > synced.seq
                      ? highestReadAtMs
                      : synced.readAtMs,
                  }
                }
                const resp = await workerAgent.getAgentReadPosition(requireWorkerId(agent()?.workerId), { agentId })
                const parsed = resp.readAt
                  ? Date.parse(resp.readAt)
                  : Number.NaN
                const readAtMs = Number.isFinite(parsed)
                  ? parsed
                  : undefined
                if (resp.seq > highestReadSeq) {
                  highestReadSeq = resp.seq
                  highestReadAtMs = readAtMs
                }
                else if (resp.seq === highestReadSeq && readAtMs !== undefined && (highestReadAtMs === undefined || readAtMs > highestReadAtMs)) {
                  highestReadAtMs = readAtMs
                }
                return {
                  seq: highestReadSeq > resp.seq
                    ? highestReadSeq
                    : resp.seq,
                  readAtMs: highestReadSeq > resp.seq
                    ? highestReadAtMs
                    : readAtMs,
                }
              }
              const readPositionAdvance = async (seq: bigint) => {
                if (seq > highestReadSeq)
                  highestReadSeq = seq
                await workerAgent.advanceAgentReadPosition(requireWorkerId(readPositionWorkerId), { agentId, seq })
              }
              const timelineReadPosition = createMemo(() => ({
                get: readPositionGet,
                advance: readPositionAdvance,
                enabled: !workspaceArchived(),
                synced: syncedReadPosition(),
              }))
              const timelineProps = createMemo<ChatTimelineProps>(() => ({
                ...chatStore.getTimelineData(agentId),
                labelFor: timelineLabelFor,
                warmLabels: runWarmLabels,
                readPosition: timelineReadPosition(),
              }))
              const selectionDestination = createMemo(() => {
                const source = agent()
                return source && resolveSelectionDestination({ ...source, agentId })
              })
              const agentLocalLinkContext = buildLocalLinkContext({
                workerId: () => agent()?.workerId ?? '',
                baseDir: () => agent()?.workingDir ?? '',
                workingDir: () => agent()?.workingDir ?? '',
                homeDir: () => workerInfoStore.getHomeDir(agent()?.workerId ?? ''),
                activateSource: () => activateTabSource(agent()),
              })
              let releaseViewportReader: (() => void) | undefined
              let unregisterChatHandler: (() => boolean) | undefined
              onCleanup(() => {
                releaseViewportReader?.()
                if (unregisterChatHandler?.())
                  setScrollApiVersion(value => value + 1)
                unregisterChatHandler = undefined
              })
              return (
                <div role="tabpanel" id={`panel-${agentId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: agentTab()?.id !== agentId }}>
                  <Show
                    when={agent()}
                    fallback={<div class={styles.placeholder}>Agent not found.</div>}
                  >
                    <MarkdownLocalLinkProvider value={agentLocalLinkContext}>
                      <ChatView
                        agentId={agentId}
                        artifactWorkerId={agent()?.workerId}
                        sourceWorkerId={agent()?.workerId}
                        artifactWorkspaceId={agent()?.workspaceId}
                        artifactWorkspaceArchived={workspaceArchived()}
                        onOpenArtifact={(address, mode) => {
                          const origin = agent()
                          if (origin?.workerId)
                            opts.onOpenArtifact?.(address, { workerId: origin.workerId, workspaceId: origin.workspaceId, tileId }, mode)
                        }}
                        onOpenArtifactAsChild={!workspaceArchived() && opts.onOpenArtifactAsChild
                          ? (address, title, mode) => {
                              const origin = agent()
                              if (origin?.workerId)
                                opts.onOpenArtifactAsChild?.(address, { workerId: origin.workerId, workspaceId: origin.workspaceId, tileId }, title, mode)
                            }
                          : undefined}
                        onOpenArtifactGroup={(address, initialSelection) => {
                          const origin = agent()
                          if (origin?.workerId)
                            opts.onOpenArtifactGroup?.(address, { workerId: origin.workerId, workspaceId: origin.workspaceId, tileId }, initialSelection)
                        }}
                        onOpenArtifactGroupAsChild={!workspaceArchived() && opts.onOpenArtifactGroupAsChild
                          ? (address, title) => {
                              const origin = agent()
                              if (origin?.workerId)
                                opts.onOpenArtifactGroupAsChild?.(address, { workerId: origin.workerId, workspaceId: origin.workspaceId, tileId }, title)
                            }
                          : undefined}
                        isChildTranscript={isSubagentTab(agent())}
                        messages={chatStore.getMessages(agentId)}
                        messageVersion={chatStore.getMessageVersion(agentId)}
                        tabActive={isPaneOnScreen(TabType.AGENT, agentId)}
                        focusedDraftCommentId={commentJumpToAgent(opts.reviewJump?.active(), agentId)}
                        onFocusedDraftCommentHandled={() => endReviewJump(opts.reviewJump?.active(), opts.reviewJump?.onConsumed)}
                        workingDir={agent()?.workingDir}
                        homeDir={workerInfoStore.getHomeDir(agent()?.workerId ?? '')}
                        pagination={{
                          hasOlderMessages: chatStore.hasOlderMessages(agentId),
                          fetchingOlder: chatStore.isFetchingOlder(agentId),
                          onLoadOlderMessages: purpose => chatStore.loadOlderMessages(agent()?.workerId ?? '', agentId, purpose),
                          onTrimOldMessages: minKeep => chatStore.trimOldestToViewport(agentId, minKeep),
                          hasNewerMessages: chatStore.hasNewerMessages(agentId),
                          fetchingNewer: chatStore.isFetchingNewer(agentId),
                          onSetLandingRefillPages: pages => chatStore.landingRefillPages.set(agentId, pages),
                          atWindowCeiling: chatStore.atWindowCeiling(agentId),
                          onLoadNewerMessages: purpose => chatStore.loadNewerPage(agent()?.workerId ?? '', agentId, purpose),
                          onJumpToLatest: signal => chatStore.jumpToLatestMessages(agent()?.workerId ?? '', agentId, signal),
                          onJumpToOldest: signal => chatStore.jumpToOldestMessages(agent()?.workerId ?? '', agentId, signal),
                          onJumpToSeq: (seq, signal) => chatStore.jumpToMessagesAroundSeq(agent()?.workerId ?? '', agentId, seq, signal),
                        }}
                        landingRefillPages={chatStore.landingRefillPages.get(agentId)}
                        timeline={timelineProps()}
                        savedViewportScroll={chatStore.viewportScroll.get(agentId)}
                        onClearSavedViewportScroll={() => chatStore.viewportScroll.clear(agentId)}
                        // Unmount save (tile split/merge, workspace switch): keep the
                        // reading position for the remount's restoreOnMount. The store gates
                        // the write on the agent's chat window still being live, so an
                        // agent-close unmount (which reaps the store first) can't leak an
                        // entry back for a dead agent, while a workspace switch-away (which
                        // only scopes the tab out) still saves. See saveViewportScrollForRemount.
                        onSaveViewportScroll={state => chatStore.saveViewportScrollForRemount(agentId, state)}
                        onViewportChange={(height, followRequested) => chatStore.reportViewport(agentId, height, followRequested)}
                        onScrollApiReady={(api) => {
                          releaseViewportReader?.()
                          releaseViewportReader = chatStore.registerViewportReader(agentId, api.readHistoryIntent)
                          unregisterChatHandler?.()
                          unregisterChatHandler = chatHandlers.register(agentId, { tileId, api, isVisible: () => isPaneOnScreen(TabType.AGENT, agentId) })
                          setScrollApiVersion(value => value + 1)
                        }}
                        globalHistory={opts.navigationHistory
                          ? {
                              ...(opts.navigationHistory.getChatOrigin && opts.navigationHistory.setChatOrigin
                                ? {
                                    externalOrigin: {
                                      get: () => opts.navigationHistory?.getChatOrigin?.(agentId),
                                      set: origin => opts.navigationHistory?.setChatOrigin?.(agentId, origin),
                                    },
                                  }
                                : {}),
                              onJumpCommitted: (before, after, cause) => opts.navigationHistory?.onChatJumpCommitted?.(agentId, before, after, cause),
                              jumpToExternalOrigin: () => opts.navigationHistory?.jumpToChatOrigin?.(agentId) ?? false,
                            }
                          : undefined}
                        messageContext={messages()}
                        tabTitle={agentTabTitle}
                        onFocusBrowserTab={(tabId) => {
                          const existing = view.getBrowserTab(tabId)
                          if (!existing) {
                            showWarnToast('The originating browser tab is no longer open.')
                            return
                          }
                          revealTab(existing)
                        }}
                        onSavePickCrop={workspaceArchived()
                          ? undefined
                          : savePickCrop}
                        selectionDestination={selectionDestination()}
                        agentLifecycle={agentLifecycle}
                      />
                    </MarkdownLocalLinkProvider>
                  </Show>
                </div>
              )
            }}
          </For>

          <Show when={hasTerminals()}>
            <MarkdownLocalLinkProvider value={terminalLocalLinkContext}>
              <div
                role="tabpanel"
                id={terminalTab()
                  ? `panel-${terminalTab()!.id}`
                  : undefined}
                aria-label={terminalTab()
                  ? tabDisplayLabel(terminalTab()!)
                  : undefined}
                class={styles.realPanels}
              >
                <TileTerminalPane
                  terminals={tileTerminals()}
                  activeTerminalId={terminalTab()?.id ?? null}
                  visible={workspaceOnScreen() && !!terminalTab()}
                  tileFocused={workspaceOnScreen() && layoutStore.focusedTileId() === tileId}
                />
              </div>
            </MarkdownLocalLinkProvider>
          </Show>

          {/* The sheet can list unvisited terminals before the pane pool loads them. */}
          <For each={view.forTile(tileId).filter(tab => tab.type === TabType.TERMINAL)}>
            {terminal => (
              <Show when={terminalTab()?.id !== terminal.id}>
                <div role="tabpanel" id={`panel-${terminal.id}`} aria-label={tabDisplayLabel(terminal)} hidden />
              </Show>
            )}
          </For>

          <For each={tileFileTabIds()}>
            {(fileTabId) => {
            // Resolved reactively from the id (see tileFileTabIds): the row must
            // survive a metadata change instead of remounting the viewer on one.
              const ft = createMemo(() => view.getFileTab(fileTabId))
              const filePath = () => ft()?.filePath ?? ''
              // Copy relative path uses the file tab's working directory.
              // The parent covers file tabs whose metadata is still loading.
              const fileRootPath = () => ft()?.workingDir || parentDirectory(filePath())
              const selectionSource = createMemo(() => {
                const source = ft()
                if (!source)
                  return undefined
                const workingDir = parentDirectory(filePath())
                const location = { workerId: source.workerId, workingDir }
                const checkoutAtFile = tabGitToplevelForKey(location, repoGitStore)
                const tabCheckout = source.gitToplevel
                const gitToplevel = checkoutAtFile || (tabCheckout && relativeUnder(workingDir, tabCheckout, detectFlavor(tabCheckout)) !== null
                  ? tabCheckout
                  : undefined)
                return { ...location, gitToplevel }
              })
              const selectionDestination = createMemo(() => {
                const source = selectionSource()
                return source && resolveSelectionDestination(source)
              })
              const fileCheckout = createMemo(() => repoKeyFromTab(selectionSource() ?? {}))
              // Somebody can delete the base that the tab was opened with. The default base replaces it. A deleted
              // choice of this browser is the task of `branchChanges`, because every view of the checkout has it.
              const [goneBase, setGoneBase] = createSignal('')
              const fileBaseRef = createMemo(() => {
                const openedWith = ft()?.fileBaseRef
                return fileTabBaseOf(fileCheckout(), openedWith === goneBase()
                  ? undefined
                  : openedWith)
              })
              const fileReview = createFileReview({
                marks: reviewMarks,
                branches: repoGitStore.branches,
                checkout: fileCheckout,
                filePath,
              })
              const fileHomeDir = () => workerInfoStore.getHomeDir(ft()?.workerId ?? '')
              const fileLocalLinkContext = buildLocalLinkContext({
                workerId: () => ft()?.workerId ?? '',
                baseDir: flavor => parentDirectory(filePath(), flavor),
                workingDir: fileRootPath,
                homeDir: fileHomeDir,
                activateSource: () => activateTabSource(ft()),
              })
              // The status of the file in its own checkout, whichever checkout has the focus: null
              // for a file without an uncommitted change, and undefined while nobody knows it.
              // `gitFileStatus` and `hasStagedAndUnstaged` read this one memo cell instead of
              // searching the changed files on every reactive tick.
              const gitEntry = createMemo(() => {
                const key = fileCheckout()
                const file = key && fileInCheckout(key, filePath())
                const git = key && repoGitStore.get(key)
                return file && git?.filesSeen
                  ? git.files.find(({ path }) => path === file) ?? null
                  : undefined
              })
              const hasStagedAndUnstaged = createMemo(() => {
                const entry = gitEntry()
                if (!entry)
                  return false
                return entry.stagedStatus !== GitFileStatusCode.UNSPECIFIED
                  && entry.unstagedStatus !== GitFileStatusCode.UNSPECIFIED
              })
              const shown = () => fileTab()?.id === fileTabId
              const fileWorkerOnline = createMemo(() => isWorkerReachable(ft()?.workerId ?? ''))
              // The app loads only the status of the checkout with the focus. Without these requests, one
              // now and one after each Git event, the base of a diff would change when the user moves the
              // focus to this tile.
              createEffect(() => {
                const key = fileCheckout()
                if (key && shown() && fileWorkerOnline() && repoGitStore.focusedKey() !== key)
                  repoGitStore.ensureFiles(key)
              })
              return (
                <div
                  role="tabpanel"
                  id={`panel-${fileTabId}`}
                  // The Files drawer of the phone gives the focus here when it closes over an opened file.
                  tabIndex={-1}
                  aria-label={basename(filePath())}
                  class={styles.tilePane}
                  classList={{ [styles.tilePaneHidden]: !shown() }}
                >
                  <MarkdownLocalLinkProvider value={fileLocalLinkContext}>
                    <FileViewer
                      onRegisterFind={fn => registerPaneFindHandler(fileTabId, fn)}
                      tabId={fileTabId}
                      workerOnline={fileWorkerOnline()}
                      workerId={ft()?.workerId ?? ''}
                      filePath={filePath()}
                      visible={isPaneOnScreen(TabType.FILE, fileTabId)}
                      rootPath={fileRootPath()}
                      homeDir={fileHomeDir()}
                      workspaceId={ft()?.workspaceId ?? ''}
                      tileId={tileId}
                      workspaceArchived={workspaceArchived()}
                      onOpenInOfflineBrowserTab={openBrowserTab && (content => openBrowserTab({
                        hostWorkerId: ft()?.workerId ?? '',
                        workingDir: fileRootPath(),
                        offline: true,
                        initialDocument: {
                          source: {
                            case: 'inline',
                            value: { content, mediaType: 'text/html' },
                          },
                          title: basename(filePath()),
                        },
                      }))}
                      onOpenArtifact={(address) => {
                        const current = ft()
                        if (current?.workerId)
                          openTileArtifact(current.workerId, current.workspaceId, address, { parentTabId: current.parentTabId || undefined })
                      }}
                      {...optionalProp('displayMode', ft()?.displayMode)}
                      onDisplayModeChange={(mode) => {
                        const nextMode = mode as FileDisplayMode
                        if (workspaceArchived())
                          metadata.patch(fileTabId, { displayMode: nextMode })
                        else
                          emitSetTabPresentation(TabType.FILE, fileTabId, { displayMode: nextMode })
                      }}
                      selectionDestination={selectionDestination()}
                      selectionCheckout={selectionSource()?.gitToplevel}
                      allowMention={!workspaceArchived()}
                      {...optionalProp('fileViewMode', ft()?.fileViewMode)}
                      {...optionalProp('fileDiffBase', ft()?.fileDiffBase)}
                      {...optionalProp('gitFileStatus', gitEntry())}
                      baseRef={fileBaseRef()}
                      onBaseGone={(base) => {
                        setGoneBase(base)
                        const checkout = fileCheckout()
                        if (checkout && reviewBaseOf(checkout) === base)
                          void repoGitStore.branches.load(checkout)
                      }}
                      review={isActiveWorkspaceArchived()
                        ? undefined
                        : fileReview()}
                      navigationTarget={metadata.get(fileTabId)?.fileTarget ?? undefined}
                      onNavigationConsumed={(nonce) => {
                        if (metadata.get(fileTabId)?.fileTarget?.nonce === nonce)
                          metadata.patch(fileTabId, { fileTarget: null })
                      }}
                      onSubLocationJump={(sub) => {
                        const current = ft()
                        if (current)
                          opts.navigationHistory?.onSubLocationChange?.(current, sub, 'visit')
                      }}
                      onRegisterHistoryHandle={handle => fileHistoryHandles.register(fileTabId, handle)}
                      hasStagedAndUnstaged={hasStagedAndUnstaged()}
                      onFileViewModeChange={(mode) => {
                        if (workspaceArchived())
                          metadata.patch(fileTabId, { fileViewMode: mode })
                        else
                          emitSetTabPresentation(TabType.FILE, fileTabId, { fileViewMode: mode })
                      }}
                      onFileDiffBaseChange={(base) => {
                        if (workspaceArchived())
                          metadata.patch(fileTabId, { fileDiffBase: base })
                        else
                          emitSetTabPresentation(TabType.FILE, fileTabId, { fileDiffBase: base })
                      }}
                      reviewJump={reviewJumpToFile(opts.reviewJump?.active(), ft()?.workerId ?? '', filePath())}
                      searchWindowRequest={(() => {
                        const req = opts.fileSearchWindow?.active()
                        if (!req || req.workerId !== (ft()?.workerId ?? ''))
                          return undefined
                        if (!sameResolvedFilePath(req.filePath, filePath()))
                          return undefined
                        return {
                          aroundByteOffset: req.aroundByteOffset,
                          ...(req.matchEndByteOffset !== undefined ? { matchEndByteOffset: req.matchEndByteOffset } : {}),
                          targetLine: req.targetLine,
                          ...(req.query !== undefined ? { query: req.query } : {}),
                          nonce: req.nonce,
                        }
                      })()}
                      onSearchWindowConsumed={nonce => opts.fileSearchWindow?.onConsumed(nonce)}
                      onReviewJumpConsumed={nonce => opts.reviewJump?.onConsumed(nonce)}
                      onOpenDraftsDrawer={opts.chrome.onOpenDraftsDrawer}
                      onShowDraftComment={opts.reviewJump && (comment => opts.reviewJump?.onShowComment({ workerId: ft()?.workerId ?? '', comment }))}
                      draftsDrawerOpen={opts.chrome.draftsDrawerOpen?.()}
                    />
                  </MarkdownLocalLinkProvider>
                </div>
              )
            }}
          </For>

          <For each={tileImageTabIds()}>
            {(imageTabId) => {
            // Resolved reactively from the id, for the same reason the FILE
            // pane above is: the row must survive a metadata change instead of
            // remounting the viewer -- and remounting here would re-fetch the
            // message and reset the zoom.
              const it = createMemo(() => view.getImageTab(imageTabId))
              const imageActions = createViewerActions()
              const imageWorkingDir = () => view.getAgentTab(it()?.imageAgentId ?? '')?.workingDir ?? ''
              const imageLocalLinks = buildLocalLinkContext({
                workerId: () => it()?.workerId ?? '',
                baseDir: imageWorkingDir,
                workingDir: imageWorkingDir,
                homeDir: () => workerInfoStore.getHomeDir(it()?.workerId ?? ''),
                activateSource: () => activateTabSource(it()),
              })
              return (
                <div role="tabpanel" id={`panel-${imageTabId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: imageTab()?.id !== imageTabId }}>
                  <ViewerHeader title={it()?.title || 'Image'} testId="image-tab-header">
                    {imageActions.actions()}
                  </ViewerHeader>
                  {/* A fallback, because every other pane kind states something
                    while it waits. `ChatImageViewer` owns the right sentence
                    already, but the payload has to arrive before it can mount:
                    the reference IS its input. Without this the pane is an empty
                    rectangle for as long as the tab's worker is unreachable. */}
                  <Show
                    when={it()?.imageAgentId && it()?.imageSeq !== undefined}
                    fallback={<div class={styles.placeholder}>Loading image…</div>}
                  >
                    <MarkdownLocalLinkProvider value={imageLocalLinks}>
                      <imageActions.Provider>
                        <ChatImageViewer
                          workerId={it()?.workerId ?? ''}
                          agentId={it()?.imageAgentId ?? ''}
                          seq={it()?.imageSeq ?? 0n}
                          imageIndex={it()?.imageIndex ?? 0}
                          {...optionalProp('title', it()?.title)}
                          messages={messageContext(it()?.workerId ?? '', it()?.imageAgentId ?? '')}
                        />
                      </imageActions.Provider>
                    </MarkdownLocalLinkProvider>
                  </Show>
                </div>
              )
            }}
          </For>

          <For each={tileArtifactTabIds()}>
            {(artifactTabId) => {
              const artifact = () => view.getArtifactTab(artifactTabId)
              const selectedInTile = () => tab()?.type === TabType.ARTIFACT && tab()?.id === artifactTabId
              const visible = () => isPaneOnScreen(TabType.ARTIFACT, artifactTabId)
              const host = createArtifactViewerHost(artifactTabId, artifact)
              return (
                <div role="tabpanel" id={`panel-${artifactTabId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: !selectedInTile() }}>
                  <Show
                    when={artifact()?.artifactAddress}
                    fallback={(
                      <div class={styles.placeholder}>
                        {metadata.get(artifactTabId)?.hydrated
                          ? 'The saved artifact reference is unavailable.'
                          : 'Loading version…'}
                      </div>
                    )}
                  >
                    {(address) => {
                      const matchedArtifactSearch = () => {
                        const req = opts.artifactSearchQuery?.active()
                        if (!req || req.workerId !== (artifact()?.workerId ?? ''))
                          return undefined
                        if (req.artifactId !== address().ref?.artifactId)
                          return undefined
                        if (req.revisionId && address().ref?.revisionId && req.revisionId !== address().ref?.revisionId)
                          return undefined
                        return req
                      }
                      return (
                        <MarkdownLocalLinkProvider value={host.localLinkContext}>
                          <ArtifactTabView
                            tabId={artifactTabId}
                            onRegisterFind={fn => registerPaneFindHandler(artifactTabId, fn)}
                            workerId={artifact()?.workerId ?? ''}
                            workspaceId={artifact()?.workspaceId ?? ''}
                            workspaceArchived={workspaceArchived()}
                            address={address()}
                            visible={visible()}
                            focused={layoutStore.focusedTileId() === tileId}
                            viewMode={artifact()?.artifactViewMode}
                            onViewModeChange={(artifactViewMode) => {
                              if (workspaceArchived())
                                metadata.patch(artifactTabId, { artifactViewMode })
                              else
                                emitSetTabPresentation(TabType.ARTIFACT, artifactTabId, { artifactViewMode })
                            }}
                            onRevisionMeta={(meta) => {
                              host.onRevisionMeta(meta)
                              metadata.patchPayload(artifactTabId, {
                                title: meta.title,
                                artifactOriginAgentId: meta.originAgentId,
                                ...(meta.ordinal > 0n
                                  ? { artifactRevisionOrdinal: meta.ordinal }
                                  : {}),
                              })
                            }}
                            onRevision={(next) => {
                              const origin = artifact()
                              if (!origin?.workerId)
                                return
                              openTileArtifact(origin.workerId, origin.workspaceId, next, {
                                parentTabId: origin.parentTabId || undefined,
                                targetTabId: origin.id,
                              })
                            }}
                            {...host.viewer}
                            closeOriginalViewer={opts.originalViewerCloseFor?.(artifact())}
                            focusedDraftCommentId={commentJumpToArtifact(opts.reviewJump?.active(), artifact()?.workerId ?? '', address().ref)}
                            onFocusedDraftCommentHandled={() => endReviewJump(opts.reviewJump?.active(), opts.reviewJump?.onConsumed)}
                            searchQuery={matchedArtifactSearch()?.query}
                            searchMatchedInSource={matchedArtifactSearch()?.matchedInSource}
                            searchQueryNonce={matchedArtifactSearch()?.nonce}
                            onSearchQueryConsumed={nonce => opts.artifactSearchQuery?.onConsumed(nonce)}
                          />
                        </MarkdownLocalLinkProvider>
                      )
                    }}
                  </Show>
                </div>
              )
            }}
          </For>

          <For each={tileArtifactGroupTabIds()}>
            {(groupTabId) => {
              const groupTab = () => view.getArtifactGroupTab(groupTabId)
              const selectedInTile = () => tab()?.type === TabType.ARTIFACT_GROUP && tab()?.id === groupTabId
              const visible = () => isPaneOnScreen(TabType.ARTIFACT_GROUP, groupTabId)
              const host = createArtifactViewerHost(groupTabId, groupTab)
              return (
                <div role="tabpanel" id={`panel-${groupTabId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: !selectedInTile() }}>
                  <Show
                    when={groupTab()?.artifactGroupAddress}
                    fallback={(
                      <div class={styles.placeholder}>
                        {metadata.get(groupTabId)?.hydrated
                          ? 'The saved artifact group reference is unavailable.'
                          : 'Loading artifact group…'}
                      </div>
                    )}
                  >
                    {address => (
                      <MarkdownLocalLinkProvider value={host.localLinkContext}>
                        <ArtifactGroupTabView
                          tabId={groupTabId}
                          workerId={groupTab()?.workerId ?? ''}
                          workspaceId={groupTab()?.workspaceId ?? ''}
                          workspaceArchived={workspaceArchived()}
                          address={address()}
                          visible={visible()}
                          leafTarget={metadata.get(groupTabId)?.artifactGroupLeafTarget}
                          onLeafTargetConsumed={(nonce) => {
                            if (metadata.get(groupTabId)?.artifactGroupLeafTarget?.nonce === nonce)
                              metadata.patch(groupTabId, { artifactGroupLeafTarget: null })
                          }}
                          onGroupMeta={meta => metadata.patch(groupTabId, {
                            title: meta.title,
                            artifactOriginAgentId: meta.originAgentId,
                          })}
                          onRevisionMeta={host.onRevisionMeta}
                          onOpenGroupInTab={(next, title) => {
                            const current = groupTab()
                            if (current?.workerId)
                              openTileArtifactGroup(current.workerId, current.workspaceId, next, title)
                          }}
                          onOpenStandaloneTab={(next, title) => {
                            const current = groupTab()
                            if (current?.workerId)
                              openTileArtifact(current.workerId, current.workspaceId, next, { title })
                          }}
                          onSubLocationChange={(sub, cause) => {
                            const current = groupTab()
                            if (current)
                              opts.navigationHistory?.onSubLocationChange?.(current, sub, cause)
                          }}
                          onRegisterHistoryHandle={handle => artifactGroupHistoryHandles.register(groupTabId, handle)}
                          {...host.viewer}
                        />
                      </MarkdownLocalLinkProvider>
                    )}
                  </Show>
                </div>
              )
            }}
          </For>

          <For each={tileArtifactsTabIds()}>
            {(libraryTabId) => {
              const libraryTab = () => view.getArtifactsTab(libraryTabId)
              const selectedInTile = () => tab()?.type === TabType.ARTIFACTS && tab()?.id === libraryTabId
              const visible = () => isPaneOnScreen(TabType.ARTIFACTS, libraryTabId)
              const usesSharedArtifacts = () => opts.artifacts !== undefined && libraryTab()?.workspaceId === activeWorkspace()?.id
              const libraryWorkspaceTabs = () => {
                if (usesSharedArtifacts())
                  return []
                const wsId = libraryTab()?.workspaceId
                return wsId
                  ? view.forWorkspace(wsId)
                  : []
              }
              const fallbackWorkers = createWorkspaceArtifactWorkers({
                tabs: libraryWorkspaceTabs,
                fallbackWorkerId: () => libraryTab()?.workerId,
                fallbackWorkingDir: () => libraryTab()?.workingDir,
                isWorkerOnline: opts.branch?.isWorkerKnownOnline,
                workerNameFn: wId => workerInfoStore.getName(wId) || undefined,
              })
              const fallbackOpenArtifacts = createOpenArtifactTabsIndex(
                libraryWorkspaceTabs,
                () => {
                  if (usesSharedArtifacts())
                    return null
                  const wsId = libraryTab()?.workspaceId
                  const active = wsId
                    ? selection.activeTabForWorkspace(wsId)
                    : undefined
                  return active
                    ? tabKey(active)
                    : null
                },
              )
              const libraryWorkers = () => usesSharedArtifacts()
                ? opts.artifacts!.workers()
                : fallbackWorkers()
              const libraryOpenArtifacts = () => usesSharedArtifacts()
                ? opts.artifacts!.openArtifacts()
                : fallbackOpenArtifacts()
              return (
                <div role="tabpanel" id={`panel-${libraryTabId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: !selectedInTile() }}>
                  <ArtifactsLibraryTabView
                    takeFocus={() => {
                      if (pendingFocus?.tabId !== libraryTabId || pendingFocus.workspaceId !== libraryTab()?.workspaceId)
                        return undefined
                      const { focus } = pendingFocus
                      pendingFocus = undefined
                      return focus
                    }}
                    workers={libraryWorkers()}
                    workspaceId={libraryTab()?.workspaceId ?? ''}
                    workspaceArchived={workspaceArchived()}
                    visible={visible()}
                    openArtifacts={libraryOpenArtifacts()}
                    onOpenArtifact={(workerId, address, title) => {
                      const current = libraryTab()
                      if (current?.workspaceId && workerId)
                        openTileArtifact(workerId, current.workspaceId, address, { title })
                    }}
                    onOpenArtifactAsChild={!workspaceArchived() && opts.onOpenArtifactAsChild
                      ? (workerId, address, title) => {
                          const current = libraryTab()
                          if (current?.workspaceId && workerId)
                            opts.onOpenArtifactAsChild?.(address, { workerId, workspaceId: current.workspaceId, tileId }, title)
                        }
                      : undefined}
                    onOpenArtifactGroup={(workerId, address, title) => {
                      const current = libraryTab()
                      if (current?.workspaceId && workerId)
                        openTileArtifactGroup(workerId, current.workspaceId, address, title)
                    }}
                    onOpenArtifactGroupAsChild={!workspaceArchived() && opts.onOpenArtifactGroupAsChild
                      ? (workerId, address, title) => {
                          const current = libraryTab()
                          if (current?.workspaceId && workerId)
                            opts.onOpenArtifactGroupAsChild?.(address, { workerId, workspaceId: current.workspaceId, tileId }, title)
                        }
                      : undefined}
                    onRevealOrigin={(wId, agentId, messageSeq, messageId) =>
                      runManagedArtifactReveal(libraryTabId, wId, agentId, messageSeq, messageId)}
                  />
                </div>
              )
            }}
          </For>

          <For each={tileBrowserTabIds()}>
            {(browserTabId) => {
            // Resolved reactively from the id, for the reason the FILE pane
            // gives: the pane must survive a metadata change -- a new page
            // URL, a binding -- instead of remounting, which would drop its
            // stream and its drawn frame.
              const bt = createMemo(() => view.getBrowserTab(browserTabId))
              const networkWorkerId = () => bt()?.networkWorkerId || bt()?.workerId || ''
              const live = createLivePaneWiring(TabType.BROWSER, browserTabId, bt)
              return (
                <div role="tabpanel" id={`panel-${browserTabId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: browserTab()?.id !== browserTabId }}>
                  <BrowserPane
                    tabId={browserTabId}
                    workspaceId={bt()?.workspaceId ?? ''}
                    workingDir={bt()?.workingDir}
                    workerId={bt()?.workerId ?? ''}
                    networkWorkerId={networkWorkerId()}
                    ownerTabId={bt()?.ownerTabId ?? ''}
                    boundAgentId={bt()?.boundAgentId ?? ''}
                    profileId={bt()?.profileId}
                    onScreen={live.onScreen()}
                    archived={workspaceArchived()}
                    offline={bt()?.offline ?? false}
                    resolveTab={live.resolveTab}
                    agents={live.agents}
                    onShowAgent={live.onShowAgent}
                    onOpenOfflineArtifact={(summary) => {
                      const current = bt()
                      const rev = summary.latest?.revision
                      const ref = rev?.ref
                      if (current?.workerId && ref?.artifactId && ref.revisionId) {
                        openOfflineArtifactTab(
                          current.workerId,
                          current.workingDir ?? '',
                          libraryArtifactAddress(ref.artifactId, ref.revisionId),
                          rev?.title,
                        )
                      }
                    }}
                    onOpenArtifact={live.onOpenArtifact}
                    onOpenInSystemBrowser={openBrowserPage === undefined
                      ? undefined
                      : page => openBrowserPage({
                        workerId: networkWorkerId(),
                        ...page,
                      })}
                  />
                </div>
              )
            }}
          </For>

          <For each={tileComputerTabIds()}>
            {(computerTabId) => {
              const ct = () => view.getComputerTab(computerTabId)
              const live = createLivePaneWiring(TabType.COMPUTER, computerTabId, ct)
              return (
                <div role="tabpanel" id={`panel-${computerTabId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: computerTab()?.id !== computerTabId }}>
                  <ComputerPane
                    tabId={computerTabId}
                    workspaceId={ct()?.workspaceId ?? ''}
                    workerId={ct()?.workerId ?? ''}
                    ownerTabId={ct()?.ownerTabId ?? ''}
                    boundAgentId={ct()?.boundAgentId ?? ''}
                    mode={ct()?.mode}
                    displayId={ct()?.displayId}
                    onScreen={live.onScreen()}
                    archived={workspaceArchived()}
                    resolveTab={live.resolveTab}
                    agents={live.agents}
                    onShowAgent={live.onShowAgent}
                    onOpenArtifact={live.onOpenArtifact}
                  />
                </div>
              )
            }}
          </For>

          <For each={tileUsageTabIds()}>
            {(usageTabId) => {
              const selectedInTile = () => tab()?.type === TabType.USAGE && tab()?.id === usageTabId
              const visible = () => isPaneOnScreen(TabType.USAGE, usageTabId)
              return (
                <div role="tabpanel" id={`panel-${usageTabId}`} class={styles.tilePane} classList={{ [styles.tilePaneHidden]: !selectedInTile() }}>
                  <UsageTabView
                    tabId={usageTabId}
                    visible={visible()}
                    workers={opts.usageWorkers?.()}
                    tabMetadata={metadata}
                    onFocusTab={(targetTabId) => {
                      const target = view.getAgentTab(targetTabId)
                        ?? view.getTerminalTab(targetTabId)
                        ?? view.getFileTab(targetTabId)
                        ?? view.getBrowserTab(targetTabId)
                      if (target)
                        revealTab(target)
                    }}
                    onInterruptAgent={(workerId, agentId) =>
                      workerAgent.interruptAgent(workerId, { agentId }).then(() => undefined)}
                    onJumpToAgentTurn={(agentId) => {
                      const target = view.getAgentTab(agentId)
                      if (target)
                        revealTab(target)
                    }}
                    onModeChange={(mode) => {
                      const current = view.getUsageTab(usageTabId)
                      if (current)
                        opts.navigationHistory?.onSubLocationChange?.(current, { kind: 'usage', mode }, 'visit')
                    }}
                    onRegisterHistoryHandle={handle => usageHistoryHandles.register(usageTabId, handle)}
                  />
                </div>
              )
            }}
          </For>

          <Show when={utilityKey()} keyed>
            {key => <div class={styles.tilePane} ref={slot => opts.workspace.attachUtilityPane?.(key, slot)} />}
          </Show>
          <For each={tileSideChatsTabIds()}>
            {sideChatsTabId => (
              <div
                role="tabpanel"
                id={`panel-${sideChatsTabId}`}
                class={styles.tilePane}
                classList={{ [styles.tilePaneHidden]: !(tab()?.type === TabType.SIDE_CHATS && tab()?.id === sideChatsTabId) }}
              >
                <SideChatsTabView
                  tabId={sideChatsTabId}
                  workspaceId={workspaceId}
                  visible={isPaneOnScreen(TabType.SIDE_CHATS, sideChatsTabId)}
                  target={metadata.get(sideChatsTabId)?.sideChatTarget}
                  onTargetConsumed={(nonce) => {
                    if (metadata.get(sideChatsTabId)?.sideChatTarget?.nonce === nonce)
                      metadata.patch(sideChatsTabId, { sideChatTarget: null })
                  }}
                  onSelectionChange={(chat) => {
                    const current = view.getSideChatsTab(sideChatsTabId)
                    if (current)
                      opts.navigationHistory?.onSubLocationChange?.(current, { kind: 'side-chats', chat }, 'visit')
                  }}
                  onRegisterHistoryHandle={handle => sideChatsHistoryHandles.register(sideChatsTabId, handle)}
                />
              </div>
            )}
          </For>
        </div>
        <For each={inactiveDrafts()}>
          {item => <div role="tabpanel" id={`launcher-${item.id}`} aria-label={draftTabLabel(item)} hidden />}
        </For>
        <Show when={!tab() && Boolean(workspaceId)}>
          <EmptyTilePlaceholder archived={workspaceArchived() && displayed()?.kind !== 'draft'} showActions={!!draft() || isSoleMainTileForWorkspace() || workspaceFocusedTileId() === tileId}>
            <Show when={draft()} keyed>
              {item => (
                <DraftLauncherSlot
                  draft={item}
                  tileId={tileId}
                  activate={() => activateTile(tileId)}
                  render={slot => (
                    <TabLauncher
                      draft={item}
                      slot={slot}
                      launcher={launcher!}
                      repoGitStore={repoGitStore}
                      view={view}
                      activity={id => agentActivityStore.publishedStateIfKnown(id)}
                    />
                  )}
                />
              )}
            </Show>
          </EmptyTilePlaceholder>
        </Show>
      </>
    )
  }

  const focusedAgentId = createMemo(() => {
    const tileId = layoutStore.focusedTileId()
    const tab = getActiveTabForTile(tileId)
    if (!tab || tab.type !== TabType.AGENT)
      return null
    return tab.id
  })

  /**
   * The focused tab, whatever its type, for the quake panel.
   *
   * Deliberately NOT `focusedAgentId`. A quake terminal belongs to a working
   * DIRECTORY, and every tab type carries one -- so the panel is available over
   * a terminal tab, a file viewer and an image viewer exactly as it is over an
   * agent tab. Narrowing this to agents would put the shortcut's availability
   * back on the tab TYPE, which is the thing that stopped addressing the panel.
   *
   * The memo OF `resolveFocusedTab` (which is a plain function, for callers
   * that read it inside an event handler): the panel and the watch plan both
   * track it, and both must re-render when the focus moves. Wrapping the same
   * function rather than restating its body is what stops the two answering
   * differently.
   */
  const focusedQuakeTab = createMemo<Tab | null>(resolveFocusedTab)

  const focusedStartupPrompt = createMemo<{ agentId: string, prompt: NonNullable<AgentTab['startupPrompt']> } | undefined>(
    () => {
      const agentId = focusedAgentId()
      if (!agentId)
        return undefined
      const prompt = actionableStartupPrompt(view.getAgentTab(agentId))
      return prompt !== undefined
        ? { agentId, prompt }
        : undefined
    },
    undefined,
    {
      // Keep the same object reference across unrelated tab metadata patches
      // while (agentId, promptId) stays unchanged so <Show keyed> does not
      // remount the open dialog.
      equals: (prev, next) =>
        prev?.agentId === next?.agentId && prev?.prompt.promptId === next?.prompt.promptId,
    },
  )

  // The composer delegates queue requests and snapshot updates to agentInputQueueOperations.
  const queueOps = createAgentInputQueueOperations({
    view,
    store: agentInputQueueStore,
    chatStore,
    clientId: opts.queueClientId,
    focusedAgentId,
    forceScrollToBottom: () => forceScrollToBottomRef()?.(),
    onDirectInput: opts.onDirectInput,
  })
  const requestInputRecovery = opts.tab.restart.requestLoginRecovery

  // The drop handler of the mounted composer, for a drop beside its editor (`ChatDropZone`).
  const dropFilesRef = createImperativeRef<(dataTransfer: DataTransfer, shiftKey: boolean) => Promise<void>>()

  const handleFileDrop = async (dataTransfer: DataTransfer, shiftKey: boolean) => {
    if (!focusedAgentId() || isActiveWorkspaceArchived())
      return
    await dropFilesRef()?.(dataTransfer, shiftKey)
  }

  // The mounted composer states what a drop does. No composer is active for a tab that is
  // no agent, or for an archived workspace, and then nothing accepts a file.
  const [fileDropMode, setFileDropMode] = createSignal<FileDropMode>('refuse')

  const MountedAgentEditorPanel: Component<{ containerHeight: number, active: () => boolean, agentId: () => string }> = (props) => {
    onCleanup(() => {
      dropFilesRef.set(undefined)
      setFileDropMode('refuse')
    })
    const agentId = () => props.agentId()
    const subagentReadOnly = () => isSubagentReadOnly(agentId())
    const focusedAgentTab = () => (props.active()
      ? view.getAgentTab(agentId())
      : undefined)
    // The composer's WorkingTreeChip: one call answers both "can these actions
    // run?" and "what ref do the dialogs get?", so an enabled menu item can
    // never resolve to nothing. `buildRef` is lazy — the guard is read on
    // every reactive tick, and building the ref walks the whole workspace.
    // Short-circuit while inactive so a hidden retained panel stops reacting to
    // background store updates and never pairs a retained agent with another
    // workspace's tab list.
    const branchAction = createMemo(() => {
      if (!props.active())
        return { workerId: undefined, disabledReason: undefined, buildRef: undefined }
      const tab = focusedAgentTab()
      const wsId = tab?.workspaceId ?? ''
      return focusedBranchAction({
        tab,
        workspaceId: wsId,
        workspaceTabs: () => view.forWorkspace(wsId),
        repoGitStore,
        ...(branchCallbacks?.isWorkerKnownOnline !== undefined
          ? { isWorkerKnownOnline: branchCallbacks.isWorkerKnownOnline }
          : {}),
      })
    })
    const branchDisabledReason = () => branchAction().disabledReason
    // The menu takes its actions already bound to this branch. `buildRef` is
    // the lazy half of `branchAction`, so binding costs nothing until an item
    // is clicked, and it is read INSIDE the bound closure so a guard that
    // refuses later is honoured at click time rather than at bind time.
    // `undefined` only when the shell wired no handlers at all — the chip then
    // has no menu to open.
    const branchMenuActions = (): BranchMenuActions | undefined => {
      const actions = branchCallbacks?.actions
      const startActions = branchCallbacks?.startActions
      if (!actions || !startActions)
        return undefined
      const buildRef = () => branchAction().buildRef?.()
      return {
        ...bindBranchActions(actions, buildRef),
        // oxlint-disable-next-line solid/reactivity -- the click must read the current ref
        ...bindNewTabActions(startActions, () => {
          const ref = buildRef()
          return ref
            ? { workspaceId: ref.workspaceId, workerId: ref.workerId, workingDir: ref.gitToplevel }
            : undefined
        }),
      }
    }
    const editorLocalLinkContext = buildLocalLinkContext({
      workerId: () => focusedAgentTab()?.workerId ?? '',
      baseDir: () => focusedAgentTab()?.workingDir ?? '',
      workingDir: () => focusedAgentTab()?.workingDir ?? '',
      homeDir: () => workerInfoStore.getHomeDir(focusedAgentTab()?.workerId ?? ''),
    })
    // The panel's optional props take no explicit undefined, so each
    // maybe-undefined value omits its key instead.
    const editorOptionalProps = createMemo(() => {
      if (!props.active())
        return {}
      const tab = focusedAgentTab()
      const queue = agentInputQueueStore.get(agentId())
      const control = controlStore.getRequests(agentId())
      const sessionInfo = agentSessionStore.getInfo(agentId())
      const activity = agentActivityStore.publishedState(agentId())
      return {
        ...optionalProp('agent', agentTabToInfo(tab)),
        ...optionalProp('workspaceId', tab?.workspaceId),
        ...optionalProp('inputQueue', queue),
        ...optionalProp('gitTab', tab),
        ...optionalProp('controlRequests', control),
        ...optionalProp('questionsOpen', controlStore.questionsOpen(agentId())),
        ...optionalProp('agentSessionInfo', sessionInfo),
        ...optionalProp('tabDetails', tab?.tabStatus ? tabDetails(tab, childCountForWorkspace(tab.workspaceId, tab)) : undefined),
        ...optionalProp('agentActivity', activity),
        ...optionalProp('turnRetryOffer', chatStore.getTurnRetryOffer(agentId())),
        ...optionalProp('promptSuggestion', chatStore.getPromptSuggestion(agentId())),
        ...optionalProp('branchActions', branchMenuActions()),
        ...(subagentReadOnly()
          ? { disabledReason: SUBAGENT_NO_MESSAGES_HINT }
          : {}),
      }
    })
    const withActive = <Args extends unknown[], Result>(
      handler: (...args: Args) => Result,
    ): ((...args: Args) => Result) => (...args: Args) => {
      if (!props.active())
        return undefined as Result
      return handler(...args)
    }
    const withReaderInput = <Args extends unknown[], Result>(
      handler: (...args: Args) => Result,
    ): ((...args: Args) => Result) => (...args: Args) => {
      if (!props.active())
        return undefined as Result
      chatHandlers.get(agentId())?.api.noteReaderInput()
      return handler(...args)
    }
    return (
      <MarkdownLocalLinkProvider value={editorLocalLinkContext}>
        <AgentEditorPanel
          failedTurnSeq={focusedAgentTab()?.failedTurnSeq}
          failedTurnSummary={focusedAgentTab()?.failedTurnSummary}
          onFailover={(() => {
            const tab = focusedAgentTab()
            return tab && !isSubagentTab(tab) && !isWorkspaceArchived(tab.workspaceId) && opts.tab.tabItemOps?.onFailover
              ? () => opts.tab.tabItemOps?.onFailover?.(tab)
              : undefined
          })()}
          restartAction={focusedAgentTab() && opts.tab.tabItemOps?.restartAction?.(focusedAgentTab()!)}
          suppressAutoFocus={() =>
            !props.active()
            || isTabEditing()
            || isMobileOverlayOpen()
            || contentYieldsFocus(agentId())
            || chatHandlers.get(agentId())?.api.isOutlineOpen() === true}
          onLayoutChange={() => {
            for (const entry of chatHandlers.values()) {
              if (entry.isVisible())
                entry.api.noteScrollRange()
            }
          }}
          agentId={agentId()}
          inputQueueRevealTime={inputId => agentInputQueueStore.revealTime(agentId(), inputId)}
          actionStateStore={opts.agentComposerActionStates}
          {...editorOptionalProps()}
          queueClientId={opts.queueClientId()}
          tabTitle={agentTabTitle}
          repoGitStore={repoGitStore}
          onSendMessage={withReaderInput(queueOps.sendMessage)}
          onSendMessageNow={withReaderInput(queueOps.sendMessageNow)}
          onRetryPendingSend={withReaderInput(queueOps.retryPendingMessage)}
          onBeginQueueEdit={withActive(queueOps.beginQueueEdit)}
          onUpdateQueueItem={withActive(queueOps.updateQueueItem)}
          onCancelQueueEdit={withActive(queueOps.cancelQueueEdit)}
          onDeleteQueueItem={withActive(queueOps.deleteQueueItem)}
          onMoveQueueItem={withActive(queueOps.moveQueueItem)}
          onRetryQueueItem={withReaderInput(queueOps.retryQueueItem)}
          onSteerQueueItem={withReaderInput(queueOps.steerQueueItem)}
          onPreemptQueueItem={withReaderInput(queueOps.preemptQueueItem)}
          onSetQueuePaused={withActive(queueOps.setQueuePaused)}
          onRecoverInputProcess={withActive(recovery => requestInputRecovery(agentId(), recovery))}
          dropFilesRef={(fn) => { dropFilesRef.set(fn) }}
          onFileDropModeChange={setFileDropMode}
          focusRef={(fn) => { focusEditorRef.set(fn) }}
          onControlAnswer={withReaderInput(agentOps.handleControlAnswer)}
          onControlAnswerGroup={withReaderInput(agentOps.handleControlAnswerGroup)}
          onQuestionsOpenChange={withActive(open => controlStore.setQuestionsOpen(agentId(), open))}
          onSettingChange={withActive(change => agentOps.handleAgentSettingChange(agentId(), change))}
          onInterrupt={withActive(() => agentOps.handleInterrupt(agentId()))}
          onRetryTurn={withReaderInput((turnId: string, model: string) => agentOps.handleRetryTurn(agentId(), turnId, model))}
          onDismissPromptSuggestion={withActive(() => chatStore.clearPromptSuggestion(agentId()))}
          canInterrupt={agentTabSupportsInterrupt(focusedAgentTab())}
          settingsLoading={settingsLoading.loading()}
          branchWorkerId={branchAction().workerId ?? ''}
          {...optionalProp('branchDisabledReason', branchDisabledReason())}
          active={props.active()}
          containerHeight={props.containerHeight}
        />
      </MarkdownLocalLinkProvider>
    )
  }

  const FocusedAgentEditorPanel: Component<{ containerHeight: number }> = (props) => {
    const [mountedEditorKey, setMountedEditorKey] = createSignal<string | null>(null)
    const [editorAccountEpoch, setEditorAccountEpoch] = createSignal(0)
    const [retainedAgentId, setRetainedAgentId] = createSignal('')
    let deleted = false

    const handleDeleted = () => {
      deleted = true
      setRetainedAgentId('')
      setMountedEditorKey(null)
    }

    // `onStorageAccountChange` also delivers `'deleted'` events; registering
    // `onAccountDataDeleted` alongside it would invoke `handleDeleted` twice.
    onCleanup(onStorageAccountChange((change) => {
      if (change === 'adopted') {
        deleted = false
        batch(() => {
          setRetainedAgentId('')
          setMountedEditorKey(null)
          setEditorAccountEpoch(value => value + 1)
        })
      }
      else {
        handleDeleted()
      }
    }))

    const editorActive = () => Boolean(focusedAgentId()) && !isActiveWorkspaceArchived()

    createComputed(() => {
      const account = opts.storageAccount()
      const epoch = editorAccountEpoch()
      const focused = focusedAgentId()
      const archived = isActiveWorkspaceArchived()
      if (deleted || !account) {
        setRetainedAgentId('')
        setMountedEditorKey(null)
        return
      }
      const nextKey = `${account}:${epoch}`
      if (focused && !archived) {
        setRetainedAgentId(focused)
        if (untrack(mountedEditorKey) !== nextKey)
          setMountedEditorKey(nextKey)
      }
      else {
        const currentKey = untrack(mountedEditorKey)
        const retained = untrack(retainedAgentId)
        if ((currentKey !== null && currentKey !== nextKey) || (retained && !view.getAgentTab(retained))) {
          setRetainedAgentId('')
          setMountedEditorKey(null)
        }
      }
    })

    return (
      <Show when={mountedEditorKey()} keyed>
        <MountedAgentEditorPanel
          containerHeight={props.containerHeight}
          active={editorActive}
          agentId={() => (editorActive()
            ? focusedAgentId()
            : undefined) ?? retainedAgentId()}
        />
      </Show>
    )
  }

  const renderTile = (tileId: string, workspaceId: string) => {
    // Memoise the action bag so predicate updates after structural
    // mutations (e.g. a sibling closes, flipping closeMode for surviving
    // leaves) propagate without requiring renderTile to re-run. <Tile>
    // and the TabBar overflow menu read the bag through reactive prop
    // getters, so passing `actions()` here keeps both surfaces in sync.
    const actions = createMemo(() => buildTileActions(tileId, workspaceId))
    // Memoise the per-tile lookup so each prop re-evaluation reuses one cached
    // projection per tile.
    const activeTab = createMemo(() => getActiveTabForTile(tileId))
    // A terminal in a floating window shows the workspace behind that window.
    // One in the main area shows what is behind the whole app, so the page
    // background must open with the tile. Restrict to `isWorkspaceOnScreen` so
    // terminals in hidden warm workspaces never keep the window transparent.
    const showsTerminal = createMemo(() => activeTab()?.type === TabType.TERMINAL)
    const seesThroughWindow = createMemo(() => isWorkspaceOnScreen(workspaceId)
      && showsTerminal()
      && getWindowIdForTile(tileId) === null
      && canSeeThroughWindow()
      && preferences.terminalSeeThrough())
    createEffect(() => {
      if (seesThroughWindow())
        onCleanup(holdPageSeeThrough())
    })
    // The tile-level affordance IS the per-tab one applied to the active tab, so
    // the two surfaces cannot drift.
    const pop = createMemo<TilePopAction | undefined>(() => {
      const tab = activeTab()
      return tab
        ? tabPopFor(tileId, tab)
        : undefined
    })
    // Built ONCE, and held in a plain variable so the JSX below passes it as a
    // static prop. `tabBar` is a DOM SUBTREE, not a value. A prop whose getter
    // CONSTRUCTS that subtree makes `Tile`'s insert effect track every signal
    // the construction touches, and any one of them then replaces the whole tab
    // bar -- which discards an open menu popover, the focused element, a
    // half-typed rename and the tab strip's scroll offset. A click inside the
    // tile calls `onFocus` below, so the menu a user just opened was detached
    // in the same click that opened it: the popover closes with NO `toggle`
    // event, because removal from the document hides it with `fireEvents`
    // false, so `isOpen` and `aria-expanded` stayed false as well.
    //
    // `TabBar`'s OWN props stay reactive: every one of them compiles to a
    // getter, and the conditional mobile spread compiles to a thunk that
    // `mergeProps` calls on each read.
    const tabBar = createTabBarForTile(tileId, workspaceId, actions)
    return (
      <Tile
        tileId={tileId}
        isFocused={isWorkspaceOnScreen(workspaceId) && layoutStore.focusedTileId() === tileId}
        actions={actions()}
        tabBar={tabBar}
        onFocus={() => activateTile(tileId)}
        pop={pop()}
        transparentContent={seesThroughWindow() || (showsTerminal() && getWindowIdForTile(tileId) !== null)}
        navFocusCue={opts.navigationHistory?.highlightedTileId?.() === tileId}
      >
        {renderTileContent(tileId, workspaceId)}
      </Tile>
    )
  }

  const advanceFocusedInputQueue = async (): Promise<void> => {
    if (isActiveWorkspaceArchived())
      return
    const agentId = focusedAgentId()
    if (!agentId || isSubagentReadOnly(agentId))
      return
    const snapshot = agentInputQueueStore.get(agentId)
    if (!snapshot)
      return
    const state = opts.agentComposerActionStates.forAgent(agentId)
    if (state.advanceInFlight() || state.pauseInFlight())
      return
    const offered = snapshot.pauseReason !== AgentInputQueuePauseReason.PROCESS_RECOVERY
      && queueAdvanceAction(view.getAgentTab(agentId)?.queuedInputDispatch, snapshot.items)
    if (!offered && requiresLoginRecovery(snapshot)) {
      if (validRecovery(snapshot.processRecovery)) {
        chatHandlers.get(agentId)?.api.noteReaderInput()
        requestInputRecovery(agentId, snapshot.processRecovery)
      }
      return
    }
    if (!offered && snapshot.pauseReason === AgentInputQueuePauseReason.UNSPECIFIED)
      return
    const openRecovery = opts.tab.restart.captureLoginRecovery(agentId)
    chatHandlers.get(agentId)?.api.noteReaderInput()
    state.setAdvanceInFlight(true)
    let updated
    try {
      updated = await queueOps.advanceInputQueue(agentId)
    }
    catch {
      // The queue command already showed the warning.
      return
    }
    finally {
      state.setAdvanceInFlight(false)
    }
    if (updated && validRecovery(updated.processRecovery) && sameRecoverySnapshot(agentInputQueueStore.get(agentId), updated)
      && !isActiveWorkspaceArchived() && focusedAgentId() === agentId && !isSubagentReadOnly(agentId)
      && !state.pauseInFlight() && !state.advanceInFlight()) {
      openRecovery?.(updated.processRecovery)
    }
  }

  const focusedChatHandler = () => {
    const tab = resolveFocusedTab()
    return tab?.type === TabType.AGENT
      ? chatHandlers.get(tab.id)?.api
      : undefined
  }

  const captureSurfaceSubLocation = (tab: Tab): TabSubLocation | undefined => {
    switch (tab.type) {
      case TabType.AGENT: {
        const entry = chatHandlers.get(tab.id)
        if (!entry || !entry.isVisible())
          return undefined
        const position = savedScrollToChatHistoryPosition(entry.api.getScrollState())
        return position ? { kind: 'chat', position } : undefined
      }
      case TabType.FILE:
        return fileHistoryHandles.get(tab.id)?.capture()
      case TabType.ARTIFACT_GROUP:
        return artifactGroupHistoryHandles.get(tab.id)?.capture()
      case TabType.USAGE:
        return usageHistoryHandles.get(tab.id)?.capture()
      case TabType.SIDE_CHATS:
        return sideChatsHistoryHandles.get(tab.id)?.capture()
      default:
        return undefined
    }
  }

  const restoreSurfaceSubLocation = async (
    tab: Tab,
    subLocation: TabSubLocation,
    signal: AbortSignal,
  ): Promise<void> => {
    if (signal.aborted)
      return
    switch (subLocation.kind) {
      case 'chat':
        if (tab.type === TabType.AGENT) {
          const api = (await chatHandlers.waitFor(tab.id, signal))?.api
          if (api?.seekFromHistory && !signal.aborted)
            await api.seekFromHistory(subLocation.position, signal)
        }
        return
      case 'file':
        if (tab.type === TabType.FILE) {
          const handle = await fileHistoryHandles.waitFor(tab.id, signal)
          if (handle && !signal.aborted)
            handle.restore(subLocation)
        }
        return
      case 'artifact-group':
        if (tab.type === TabType.ARTIFACT_GROUP) {
          const handle = await artifactGroupHistoryHandles.waitFor(tab.id, signal)
          if (handle && !signal.aborted)
            handle.restore(subLocation)
        }
        return
      case 'usage':
        if (tab.type === TabType.USAGE) {
          const handle = await usageHistoryHandles.waitFor(tab.id, signal)
          if (handle && !signal.aborted)
            handle.restore(subLocation)
        }
        return
      case 'side-chats':
        if (tab.type === TabType.SIDE_CHATS) {
          const handle = await sideChatsHistoryHandles.waitFor(tab.id, signal)
          if (handle && !signal.aborted)
            handle.restore(subLocation)
        }
    }
  }

  return {
    getActiveTabForTile,
    resolveFocusedTab,
    resolveSelectionDestination,
    createTabBarForTile,
    tabBarElement,
    renderTileContent,
    focusedAgentId,
    focusedQuakeTab,
    captureSurfaceSubLocation,
    restoreSurfaceSubLocation,
    startupBannerVisible(agentId: string) {
      scrollApiVersion()
      const chat = chatHandlers.get(agentId)
      if (!chat || !chat.isVisible())
        return false
      return chat.api.startupBannerVisible()
    },
    advanceFocusedInputQueue,
    splitFocusedTile(direction: SplitOrientation) {
      const tileId = layoutStore.focusedTileId()
      if (tileId)
        splitTile(tileId, direction)
    },
    /**
     * Page-scroll whatever holds the caret.
     *
     * A focused TERMINAL answers first, and from the DOM: `pageScrollFocusedTerminal`
     * reaches every mounted terminal, including a quake terminal, which has no
     * tab for the tile-shaped lookup below to walk. Only when no terminal holds
     * focus does this fall through to the focused tile's tab, which is what a
     * chat transcript needs -- it has no terminal of its own.
     */
    scrollFocusedTabPage(direction: -1 | 1) {
      if (pageScrollFocusedTerminal(direction))
        return
      focusedChatHandler()?.pageScroll(direction)
    },
    stepFocusedChat(target: StepTarget, direction: -1 | 1) {
      focusedChatHandler()?.step(target, direction)
    },
    toggleFocusedChatOutline() {
      focusedChatHandler()?.toggleOutline()
    },
    isFocusedChatOutlineOpen() {
      return focusedChatHandler()?.isOutlineOpen() === true
    },
    backFocusedChat() {
      focusedChatHandler()?.navigateBack()
    },
    openFocusedPaneFind(initialQuery?: string): boolean {
      const termId = focusedTerminalId()
      if (termId && openTerminalFind(termId, initialQuery)) {
        return true
      }
      const tab = focusedTab()
      if (!tab)
        return false
      if (tab.type === TabType.TERMINAL) {
        return openTerminalFind(tab.id, initialQuery)
      }
      const chatApi = chatHandlers.get(tab.id)?.api
      if (chatApi?.openFind) {
        chatApi.openFind(initialQuery)
        return true
      }
      const paneOpen = paneFindHandlers.get(tab.id)
      if (paneOpen) {
        paneOpen(initialQuery)
        return true
      }
      return false
    },
    registerPaneFindHandler,
    revealChatTarget,
    FocusedAgentEditorPanel,
    // Reinserting a native modal removes it from the browser's top layer.
    // Keep its DOM outside responsive shell updates while retaining shell state.
    RecoveryDialog: () => (
      <Portal>
        <Show when={draftClose()} keyed>
          {review => (
            <Dialog title="Edited drafts in this layout" onClose={review.cancel}>
              <section>
                <p>
                  {review.count}
                  {' '}
                  edited drafts will lose their tile. Pending launches stay available for recovery.
                </p>
              </section>
              <footer class={actionsFooter}>
                <button type="button" class="outline" onClick={review.cancel}>Cancel</button>
                <button type="button" class="outline" data-variant="danger" onClick={() => review.choose(true)}>Discard Edited Drafts</button>
                <button type="button" onClick={() => review.choose(false)}>Move Drafts to Surviving Tile</button>
              </footer>
            </Dialog>
          )}
        </Show>
        <Show when={opts.tab.restart.review()} keyed>
          {review => <AgentRestartDialog review={review} />}
        </Show>
      </Portal>
    ),
    StartupPromptDialog: () => (
      <Portal>
        <Show when={focusedStartupPrompt()} keyed>
          {entry => (
            <AgentStartupPromptDialog
              prompt={entry.prompt}
              onRespond={proceed => agentOps.handleRespondAgentStartupPrompt(entry.agentId, entry.prompt.promptId, proceed)}
            />
          )}
        </Show>
      </Portal>
    ),
    renderTile,
    messageContext,
    revealArtifactOrigin: (workerId: string, agentId: string, seq: bigint, messageId: string, signal?: AbortSignal) =>
      runManagedArtifactReveal('', workerId, agentId, seq, messageId, signal),
    jumpToAgentMessage: async (
      agentId: string,
      seq: bigint,
      messageId: string,
      workerId?: string,
      options?: { recordHistory?: boolean },
    ) => {
      const api = chatHandlers.get(agentId)?.api
      if (api?.jumpToMessage) {
        const direct = options !== undefined
          ? await api.jumpToMessage(seq, messageId, options)
          : await api.jumpToMessage(seq, messageId)
        if (direct === 'found' || direct === 'interrupted')
          return direct
      }
      const resolvedWorkerId = workerId || view.getAgentTab(agentId)?.workerId
      if (!resolvedWorkerId)
        return 'missing' as const
      const revealed = await runManagedArtifactReveal('', resolvedWorkerId, agentId, seq, messageId, undefined, options?.recordHistory)
      return revealed ? ('found' as const) : ('missing' as const)
    },
    handleFileDrop,
    fileDropMode,
    requestCloseFloatingWindow,
  }
}
