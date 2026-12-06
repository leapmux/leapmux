import type { SectionDefContext } from './buildSectionDef'
import type { SidebarSectionDef } from './CollapsibleSidebar'
import type { LocalLinkActivationSource } from './localLinkActivation'
import type { SectionActions } from './sectionUtils'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { DirectoryRevealRequest } from '~/components/tree/directoryReveal'
import type { FilesSectionHandle } from '~/components/tree/FilesSection'
import type { AddTunnelTarget } from '~/components/workers/AddTunnelDialog'
import type { SshHostActions } from '~/components/workers/sshHostActions'
import type { AttentionItem } from '~/components/workspace/attentionQueue'
import type { BranchRefActions } from '~/components/workspace/branchActions'
import type { WorkspaceStartActions } from '~/components/workspace/workspaceStartActions'
import type { WorkspaceStartPoint } from '~/components/workspace/workspaceStartPoint'
import type { Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { TodoItem } from '~/models/todo'
import type { BackgroundTaskDisplayItem, BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import type { GoalSurface } from '~/stores/chatGoal'
import type { createRepoGitStore, GitFilterTab } from '~/stores/repoGit.store'
import type { createSectionStore } from '~/stores/section.store'
import type { TabItemOps } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'

import { createEffect, createMemo, createSignal, onCleanup } from 'solid-js'
import { registerSidebarFileTreeOps } from '~/lib/fileTreeOps'
import { focusedRepoKeyFromTab, gitStatusProbePath } from '~/stores/repoGit'
import { buildSectionDef } from './buildSectionDef'
import { useWorkspaceOperations } from './useWorkspaceOperations'

// ---------------------------------------------------------------------------
// Shared sidebar props
// ---------------------------------------------------------------------------

/**
 * Props shared by both LeftSidebar and RightSidebar.
 * Each sidebar extends this with its own extras.
 */
export interface SidebarCommonProps {
  // Section store
  sectionStore: ReturnType<typeof createSectionStore>

  // Workspace operations
  workspaces: Workspace[]
  activeWorkspaceId: string | null
  loadSections: () => Promise<void>
  onSelectWorkspace: (id: string) => void
  /** Open the New workspace dialog, into `sectionId` and from `startPoint`. */
  onNewWorkspace: (sectionId: string | null, startPoint: WorkspaceStartPoint) => void
  onRefreshWorkspaces: () => void | Promise<void>
  onDeleteWorkspace: (deletedId: string, nextWorkspaceId: string | null) => void
  onConfirmDelete?: (workspaceId: string) => Promise<boolean>
  onConfirmArchive?: (workspaceId: string) => Promise<boolean>
  onConfirmEmptyArchive?: (count: number) => Promise<boolean>
  onPostArchiveWorkspace?: (workspaceId: string) => void

  // Sections
  sectionActions: SectionActions

  // Display
  isCollapsed: boolean
  onExpand: () => void
  initialOpenSections?: Record<string, boolean>
  initialSectionSizes?: Record<string, number>
  onSectionStateChange?: (openSections: Record<string, boolean>, sectionSizes: Record<string, number>) => void

  // Content
  workerId: string
  workingDir: string
  gitToplevel: string
  homeDir: string
  fileTreePath: string
  onFileSelect: (path: string) => void
  onFileOpen?: (path: string, openSource?: GitFilterTab) => void
  onFileOpenAsChild?: ((path: string, openSource?: GitFilterTab) => void) | undefined
  // Required-with-undefined rather than optional: both arrive through the
  // always-present reactive getters that `buildCommonSidebarProps` mints, whose
  // undefined case (an archived workspace exposes no mention/terminal
  // affordance) cannot be expressed as an omitted key.
  allowFileMention: boolean
  onOpenTerminal: ((dirPath: string) => void) | undefined
  gitStatusStore: ReturnType<typeof createRepoGitStore>
  /** Always provided via a reactive getter; undefined when no file tab is active. */
  activeFilePath: string | undefined
  hasActiveFileTab?: boolean
  showGoalsAndTodos: boolean
  activeTodos: TodoItem[]
  /** Absent when the active provider has no session-goal feature. */
  activeGoal: GoalSurface | undefined
  showBackgroundTasks: boolean
  activeBackgroundTasks: BackgroundTaskDisplayItem[]
  /** The worker could not answer for this root's registry. */
  activeBackgroundTasksFailed: boolean
  onOpenChildTab?: (tabId: string) => void
  onOpenBackgroundTask?: (item: BackgroundTaskItem) => void
  showNeedsAttention: boolean
  attentionItems: readonly AttentionItem[]
  onSelectAttentionItem?: (item: AttentionItem) => void
  onDismissAttentionItem?: (item: AttentionItem) => void
  onClearDismissableAttention?: () => void
  /** Signal bumped on agent turn-end; drives directory tree refresh. */
  turnEndTrigger?: number
  /**
   * Whether the active tab's working dir is on disk and safe to query.
   * Forwarded to the Files section so its directory tree and git status
   * fetches don't fire while a worktree-creating agent is still in
   * STARTING. See isTabReadyForGitStatus for the rationale.
   */
  activeTabReady: boolean

  // Tabs
  view?: TabView
  selection?: TabSelectionStore
  onTabClick?: (type: number, id: string) => void
  tabItemOps?: TabItemOps
  /** Tile ids in top-left-first traversal order for `workspaceId`. */
  getTileOrderForWorkspace?: (workspaceId: string) => readonly string[]
  /** Branch-menu callbacks, unbound. Each branch row binds them to its own ref. */
  branchActions?: BranchRefActions
  /** Open a new agent / terminal at one of a workspace's checkouts. */
  workspaceStartActions?: WorkspaceStartActions

  // Workers
  workers: Worker[]
  sshHosts: ManagedSshHost[]
  /**
   * Whether the desktop shell runs its own bundled sidecar. Half of the
   * "is this worker local" test. See `~/lib/workerLocality`.
   */
  localSolo: boolean
  /**
   * Reactive ID of Desktop Distributed mode's running local Worker, or empty.
   * See `~/lib/workerLocality`.
   */
  localWorkerId: string
  workerInfoFn: (id: string) => WorkerInfo | null
  /** See `WorkspaceTabTreeProps.isWorkerStreamOnline`. */
  isWorkerStreamOnline: (workerId: string) => boolean
  onAddTunnel: (target: AddTunnelTarget) => void
  onDeregisterWorker: (worker: Worker) => void
  /** Open the "register a new worker" dialog from the Workers section header. */
  onRegisterWorker: () => void
  sshHostActions: SshHostActions

  // Local Markdown links and directory reveal
  directoryReveal?: DirectoryRevealRequest | undefined
  onDirectoryRevealHandled?: ((nonce: number) => void) | undefined
  onExpandSectionRef?: ((side: Sidebar, fn: (sectionId: string) => void) => (() => void) | void) | undefined
  onActivateLocalLink?: ((rawHref: string, source: LocalLinkActivationSource) => void) | undefined
}

// ---------------------------------------------------------------------------
// Hook
// ---------------------------------------------------------------------------

/**
 * Shared setup for both sidebars: workspace operations, section grouping,
 * and section definition context.
 */
export function useSidebarCore(props: SidebarCommonProps, side: Sidebar) {
  const store = props.sectionStore

  // Captured from CollapsibleSidebar's expandSectionRef callback.
  let expandSection: ((sectionId: string) => void) | undefined
  let unregisterExpandSection: (() => void) | undefined
  onCleanup(() => {
    unregisterExpandSection?.()
    unregisterExpandSection = undefined
  })

  // Handle for the FilesSection imperative API (e.g., collapseAll).
  // Declared as a signal so reactive reads (e.g., isFiltered in header
  // actions) re-evaluate when the handle is assigned after FilesSection mounts.
  const [filesSectionHandle, setFilesSectionHandle] = createSignal<FilesSectionHandle | undefined>()

  createEffect(() => {
    const handle = filesSectionHandle()
    if (!handle)
      return

    const unregister = registerSidebarFileTreeOps({
      refresh: () => {
        const tab = { workerId: props.workerId, gitToplevel: props.gitToplevel, workingDir: props.workingDir }
        const probeCtx = { gitToplevel: props.gitToplevel, workingDir: props.workingDir }
        const path = gitStatusProbePath(probeCtx)
        const key = focusedRepoKeyFromTab(tab, probeCtx, props.gitStatusStore)
        if (props.workerId && path) {
          void props.gitStatusStore.refresh(props.workerId, path, key !== undefined
            ? { repoKey: key }
            : {})
        }
        handle.refresh()
      },
      toggleHiddenFiles: () => handle.toggleShowHiddenFiles(),
    })

    onCleanup(unregister)
  })

  const wsOps = useWorkspaceOperations({
    workspaces: () => props.workspaces,
    activeWorkspaceId: () => props.activeWorkspaceId,
    sectionStore: store,
    loadSections: props.loadSections,
    onSelectWorkspace: props.onSelectWorkspace,
    onRefreshWorkspaces: props.onRefreshWorkspaces,
    onDeleteWorkspace: props.onDeleteWorkspace,
    ...(props.onConfirmDelete !== undefined
      ? { onConfirmDelete: props.onConfirmDelete }
      : {}),
    ...(props.onConfirmArchive !== undefined
      ? { onConfirmArchive: props.onConfirmArchive }
      : {}),
    ...(props.onConfirmEmptyArchive !== undefined
      ? { onConfirmEmptyArchive: props.onConfirmEmptyArchive }
      : {}),
    // The `recent` sort ranks a workspace by its most recently activated tab.
    getTabsForWorkspace: (wsId: string) => props.view?.forWorkspace(wsId) ?? [],
    onPostArchiveWorkspace: (workspaceId) => {
      const archivedSection = store.getArchivedSection()
      if (archivedSection && expandSection)
        expandSection(archivedSection.id)
      props.onPostArchiveWorkspace?.(workspaceId)
    },
  })

  const sections = createMemo(() =>
    store.getSectionsForSidebar(side),
  )

  const sectionGroups = createMemo(() =>
    wsOps.buildSectionGroups(sections()),
  )

  /**
   * Each section's rows in the order they are drawn: the model order from
   * `buildSectionGroups`, narrowed by that section's filter and put in the
   * global sort order.
   *
   * ONE memo for the whole sidebar, keyed by section id. Every consumer reads
   * the same array per tick -- the rows, the header menu's Collapse all, its
   * repository list and its enabled state. Producing it per read instead cost a
   * fresh filter pass, a fresh sort and two array copies six to eight times per
   * section on every tick of a GLOBAL signal.
   *
   * A map rather than a memo per section: a `createMemo` minted inside an
   * arbitrary render read belongs to that computation and dies with it, and an
   * id-keyed cache of them would leak one per deleted section.
   */
  const workspacesBySection = createMemo(() => {
    const groups = sectionGroups()
    const bySection = new Map<string, readonly Workspace[]>()
    for (const group of groups)
      bySection.set(group.section.id, wsOps.getWorkspacesForGroup(group.section.id, groups))
    return bySection
  })

  /**
   * Creates a `SectionDefContext` from the SolidJS component props, using
   * property getters to preserve reactivity through the SolidJS proxy chain.
   */
  const createCtx = (): SectionDefContext => ({
    sectionStore: store,
    wsOps,
    getWorkspacesForGroup: sectionId => workspacesBySection().get(sectionId) ?? [],
    get activeWorkspaceId() { return props.activeWorkspaceId },
    onNewWorkspace: props.onNewWorkspace,
    onSelectWorkspace: props.onSelectWorkspace,
    // Captured from CollapsibleSidebar's ref callback, so a section menu can
    // open its own section before revealing a row inside it.
    expandSection: (sectionId: string) => expandSection?.(sectionId),
    get sectionActions() { return props.sectionActions },
    get view() { return props.view },
    get selection() { return props.selection },
    get onTabClick() { return props.onTabClick },
    get tabItemOps() { return props.tabItemOps },
    get getTileOrderForWorkspace() { return props.getTileOrderForWorkspace },
    get branchActions() { return props.branchActions },
    get workspaceStartActions() { return props.workspaceStartActions },
    get workerId() { return props.workerId },
    get workingDir() { return props.workingDir },
    get gitToplevel() { return props.gitToplevel },
    get homeDir() { return props.homeDir },
    get fileTreePath() { return props.fileTreePath },
    onFileSelect: props.onFileSelect,
    get onFileOpen() { return props.onFileOpen },
    get onFileOpenAsChild() { return props.onFileOpenAsChild },
    get allowFileMention() { return props.allowFileMention },
    get onOpenTerminal() { return props.onOpenTerminal },
    get gitStatusStore() { return props.gitStatusStore },
    get activeFilePath() { return props.activeFilePath },
    get hasActiveFileTab() { return props.hasActiveFileTab },
    get turnEndTrigger() { return props.turnEndTrigger },
    get activeTabReady() { return props.activeTabReady },
    filesSectionHandle,
    setFilesSectionHandle,
    get showGoalsAndTodos() { return props.showGoalsAndTodos },
    get activeTodos() { return props.activeTodos },
    // Getters, never plain values: an eager read freezes the card at the
    // value from sidebar construction.
    get activeGoal() { return props.activeGoal },
    get showBackgroundTasks() { return props.showBackgroundTasks },
    get activeBackgroundTasks() { return props.activeBackgroundTasks },
    get activeBackgroundTasksFailed() { return props.activeBackgroundTasksFailed },
    get onOpenChildTab() { return props.onOpenChildTab },
    get onOpenBackgroundTask() { return props.onOpenBackgroundTask },
    get showNeedsAttention() { return props.showNeedsAttention },
    get attentionItems() { return props.attentionItems },
    get onSelectAttentionItem() { return props.onSelectAttentionItem },
    get onDismissAttentionItem() { return props.onDismissAttentionItem },
    get onClearDismissableAttention() { return props.onClearDismissableAttention },
    get workers() { return props.workers },
    get sshHosts() { return props.sshHosts },
    get localSolo() { return props.localSolo },
    get localWorkerId() { return props.localWorkerId },
    workerInfoFn: props.workerInfoFn,
    isWorkerStreamOnline: props.isWorkerStreamOnline,
    onAddTunnel: props.onAddTunnel,
    onDeregisterWorker: props.onDeregisterWorker,
    onRegisterWorker: props.onRegisterWorker,
    sshHostActions: props.sshHostActions,
    get directoryReveal() { return props.directoryReveal },
    get onDirectoryRevealHandled() { return props.onDirectoryRevealHandled },
    get onActivateLocalLink() { return props.onActivateLocalLink },
  })

  /** Build `SidebarSectionDef[]` from the current section groups. */
  const buildSectionDefs = (): SidebarSectionDef[] => {
    const ctx = createCtx()
    return sectionGroups().map(group =>
      buildSectionDef(group.section, ctx),
    )
  }

  return {
    store,
    wsOps,
    sections,
    sectionGroups,
    buildSectionDefs,
    expandSectionRef: (fn: (sectionId: string) => void) => {
      expandSection = fn
      unregisterExpandSection?.()
      unregisterExpandSection = props.onExpandSectionRef?.(side, fn) ?? undefined
    },
  }
}
