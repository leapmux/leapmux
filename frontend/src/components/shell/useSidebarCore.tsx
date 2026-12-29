import type { SectionDefContext } from './buildSectionDef'
import type { SidebarSectionDef } from './CollapsibleSidebar'
import type {
  SidebarDerivedTabContextProps,
  SidebarSectionWiringProps,
  SidebarSharedOptionalProps,
  SidebarSharedRequiredProps,
  SidebarWorkspaceConfirmProps,
  SidebarWorkspaceListProps,
} from './sidebarProps'
import type { ArtifactsSectionHandle } from '~/components/artifacts/ArtifactsSection'
import type { FilesSectionHandle } from '~/components/tree/FilesSection'
import type { Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'

import { createEffect, createMemo, createSignal, onCleanup } from 'solid-js'
import { provideAutomationWorkspaceActions } from '~/components/automation/automationShell'
import { registerSidebarFileTreeOps } from '~/lib/fileTreeOps'
import { isWorkerKnownOnline } from '~/lib/workerLiveness'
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
export interface SidebarCommonProps
  extends SidebarSharedRequiredProps,
  SidebarSharedOptionalProps,
  Partial<SidebarSectionWiringProps>,
  SidebarDerivedTabContextProps,
  SidebarWorkspaceListProps,
  Partial<SidebarWorkspaceConfirmProps> {
  // Display
  isCollapsed: boolean
  onExpand: () => void
  initialOpenSections?: Record<string, boolean>
  initialSectionSizes?: Record<string, number>
  onSectionStateChange?: (openSections: Record<string, boolean>, sectionSizes: Record<string, number>) => void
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
  const [artifactsSectionHandle, setArtifactsSectionHandle] = createSignal<ArtifactsSectionHandle | undefined>()
  const [artifactsCount, setArtifactsCount] = createSignal(0)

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
    titles: props.workspaceTitles,
    isWorkerOnline: id => isWorkerKnownOnline(props.workers, id),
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
    ...(props.onConfirmArchiveCheckout !== undefined
      ? { onConfirmArchiveCheckout: props.onConfirmArchiveCheckout }
      : {}),
    ...(props.moveCheckout !== undefined
      ? { moveCheckout: props.moveCheckout }
      : {}),
    // The `recent` sort ranks a workspace by its most recently activated tab.
    getTabsForWorkspace: (wsId: string) => props.view?.forWorkspace(wsId) ?? [],
    getTabMru: (tabId: string) => props.view?.getMru(tabId),
    getMruVersion: () => props.view?.mruVersion() ?? 0,
    searchableNames: id => props.workspaceRepositories.searchableNames(id),
    ...(props.onPostArchiveWorkspace !== undefined
      ? { onPostArchiveWorkspace: props.onPostArchiveWorkspace }
      : {}),
    ...(props.onPendingWorkspaceMove !== undefined
      ? { onPendingWorkspaceMove: props.onPendingWorkspaceMove }
      : {}),
    ...(props.onDropPendingWorkspaceMove !== undefined
      ? { onDropPendingWorkspaceMove: props.onDropPendingWorkspaceMove }
      : {}),
    ...(props.isSyncConnected !== undefined
      ? { isSyncConnected: props.isSyncConnected }
      : {}),
  })

  provideAutomationWorkspaceActions({
    setWorkspacePinned: (id, pinned) => void wsOps.setWorkspacePinned(id, pinned),
    archiveWorkspace: id => void wsOps.archiveWorkspace(id),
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
   * the same array per tick -- the rows, the header menu's Collapse All, its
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
  }, undefined, {
    equals: (prev, next) => {
      if (prev.size !== next.size)
        return false
      for (const [id, nextList] of next) {
        const prevList = prev.get(id)
        if (!prevList || prevList.length !== nextList.length)
          return false
        for (let i = 0; i < nextList.length; i++) {
          if (prevList[i] !== nextList[i])
            return false
        }
      }
      return true
    },
  })

  /**
   * Creates a `SectionDefContext` from the SolidJS component props, using
   * property getters to preserve reactivity through the SolidJS proxy chain.
   */
  const createCtx = (): SectionDefContext => ({
    sectionStore: store,
    wsOps,
    workspaceTitles: props.workspaceTitles,
    archive: props.archive,
    getWorkspacesForGroup: sectionId => workspacesBySection().get(sectionId) ?? [],
    get activeWorkspaceId() { return props.activeWorkspaceId },
    onStartWorkspace: props.onStartWorkspace,
    onSelectWorkspace: props.onSelectWorkspace,
    // Captured from CollapsibleSidebar's ref callback, so a section menu can
    // open its own section before revealing a row inside it.
    expandSection: (sectionId: string) => expandSection?.(sectionId),
    get view() { return props.view },
    get displayedTabKey() { return props.displayedTabKey },
    get onTabClick() { return props.onTabClick },
    get onOpenUsageTab() { return props.onOpenUsageTab },
    get tabItemOps() { return props.tabItemOps },
    get getTileOrderForWorkspace() { return props.getTileOrderForWorkspace },
    get branchActions() { return props.branchActions },
    get workspaceStartActions() { return props.workspaceStartActions },
    get workerId() { return props.workerId },
    get workingDir() { return props.workingDir },
    get fileRoots() { return props.fileRoots },
    get inspectingDraft() { return props.inspectingDraft },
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
    get showArtifacts() { return props.showArtifacts },
    get showUsage() { return props.showUsage },
    get artifactWorkers() { return props.artifactWorkers },
    get openArtifacts() { return props.openArtifacts },
    get activeArtifactTarget() { return props.activeArtifactTarget },
    get workspaceArchived() { return props.workspaceArchived },
    artifactsSectionHandle,
    setArtifactsSectionHandle,
    artifactsCount,
    setArtifactsCount,
    get onOpenArtifact() { return props.onOpenArtifact },
    get onOpenArtifactAsChild() { return props.onOpenArtifactAsChild },
    get onOpenArtifactGroup() { return props.onOpenArtifactGroup },
    get onOpenArtifactGroupAsChild() { return props.onOpenArtifactGroupAsChild },
    get onOpenArtifactsLibrary() { return props.onOpenArtifactsLibrary },
    get onRevealArtifactOrigin() { return props.onRevealArtifactOrigin },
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
    get attentionItems() { return props.attentionItems },
    attentionActions: props.attentionActions,
    reviewDebt: props.reviewDebt,
    workspaceRepositories: props.workspaceRepositories,
    attentionSettled: props.attentionSettled,
    get onSelectAttentionItem() { return props.onSelectAttentionItem },
    get onDismissAttentionItem() { return props.onDismissAttentionItem },
    get workers() { return props.workers },
    get sshHosts() { return props.sshHosts },
    get localSolo() { return props.localSolo },
    get localWorkerId() { return props.localWorkerId },
    workerInfoFn: props.workerInfoFn,
    get workerNameFn() { return props.workerNameFn },
    isWorkerStreamOnline: props.isWorkerStreamOnline,
    onAddTunnel: props.onAddTunnel,
    onDeregisterWorker: props.onDeregisterWorker,
    get workerLifecycle() { return props.workerLifecycle },
    get onRestartHermesGateway() { return props.onRestartHermesGateway },
    get onRenameWorker() { return props.onRenameWorker },
    get onEditWorkerAppearance() { return props.onEditWorkerAppearance },
    get onOpenVersionMismatch() { return props.onOpenVersionMismatch },
    get resolvePendingReason() { return props.resolvePendingReason },
    isSyncConnected: props.isSyncConnected,
    get pendingActions() { return props.pendingActions },
    onRegisterWorker: props.onRegisterWorker,
    workerReconnect: props.workerReconnect,
    sshHostActions: props.sshHostActions,
    reviewDebtActions: props.reviewDebtActions,
    get branchReview() { return props.branchReview },
    onBranchReviewHandled: props.onBranchReviewHandled,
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
