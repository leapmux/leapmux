import type { Accessor } from 'solid-js'
import type { SidebarSectionDef } from './CollapsibleSidebar'
import type {
  Getterized,
  SidebarDerivedTabContextProps,
  SidebarSectionWiringProps,
  SidebarSharedOptionalProps,
  SidebarSharedRequiredProps,
} from './sidebarProps'
import type { WorkspaceOperations } from './useWorkspaceOperations'
import type { ArtifactsSectionHandle } from '~/components/artifacts/ArtifactsSection'
import type { FilesSectionHandle } from '~/components/tree/FilesSection'
import type { Section } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import CheckCheck from 'lucide-solid/icons/check-check'
import LocateFixed from 'lucide-solid/icons/locate-fixed'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import Plus from 'lucide-solid/icons/plus'
import Terminal from 'lucide-solid/icons/terminal'
import { Show } from 'solid-js'
import { ArtifactsSection } from '~/components/artifacts/ArtifactsSection'
import { BackgroundTaskPanel } from '~/components/backgroundtasks/BackgroundTaskPanel'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { RefreshButton } from '~/components/common/RefreshButton'
import { GoalsAndTodos } from '~/components/todo/GoalsAndTodos'
import { FilesSection, FilesSectionHeaderActions } from '~/components/tree/FilesSection'
import { WorkerSectionContent } from '~/components/workers/WorkerSectionContent'
import { setWorkspacesExpanded } from '~/components/workspace/expandedWorkspaces'
import { NeedsAttentionSection } from '~/components/workspace/NeedsAttentionSection'
import { revealWorkspaceRow } from '~/components/workspace/revealWorkspaceRow'
import { emptySection as emptySectionStyle } from '~/components/workspace/workspaceList.css'
import { isSectionFilterShown, toggleSectionFilter } from '~/components/workspace/workspaceListState'
import { WorkspaceSectionContent } from '~/components/workspace/WorkspaceSectionContent'
import { RolledUpNotificationDot } from '~/components/workspace/WorkspaceTabTree'
import { SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { flavorFromOs } from '~/lib/paths'
import { isWorkerKnownOnline } from '~/lib/workerLiveness'
import { isLocalWorker } from '~/lib/workerLocality'
import { todoProgress } from '~/models/todo'
import { countActiveBackgroundTasks } from '~/stores/chatBackgroundTasks'
import { focusedRepoKeyFromTab, gitStatusProbePath } from '~/stores/repoGit'
import * as csStyles from './CollapsibleSidebar.css'
import { getSectionIcon, isWorkspaceSection, sectionTypeTestId } from './sectionUtils'
import { WorkspaceSectionMenu } from './WorkspaceSectionMenu'

/**
 * The share of its sidebar each section takes before the user resizes it.
 *
 * One table for both sidebars, indexed by the section type, so a copy-paste
 * cannot pair one section with another section's weight. A section type that is
 * absent here splits what the declared ones leave -- see
 * `./sectionSizes`.`distributeSectionSizes`, which owns that rule.
 */
export const SECTION_DEFAULT_SIZES: Partial<Record<SectionType, number>> = {
  [SectionType.FILES]: 0.4,
  [SectionType.ARTIFACTS]: 0.25,
  [SectionType.TODOS]: 0.15,
  [SectionType.BACKGROUND_TASKS]: 0.2,
  [SectionType.WORKERS]: 0.15,
  [SectionType.NEEDS_ATTENTION]: 0.25,
}

/**
 * All dependencies needed to build a `SidebarSectionDef` for any section type.
 * Both LeftSidebar and RightSidebar populate this from their props.
 *
 * Optional sidebar fields arrive through always-present reactive getters on
 * `useSidebarCore.createCtx`, so `Getterized<...>` types them as required
 * `T | undefined` to satisfy `exactOptionalPropertyTypes`.
 */
export interface SectionDefContext
  extends SidebarSharedRequiredProps,
  Getterized<SidebarSharedOptionalProps>,
  Getterized<SidebarSectionWiringProps>,
  SidebarDerivedTabContextProps {
  wsOps: WorkspaceOperations
  getWorkspacesForGroup: (sectionId: string) => readonly Workspace[]
  /** Expand a collapsed section, so a revealed row has a box to scroll into. */
  expandSection?: (sectionId: string) => void
  filesSectionHandle: Accessor<FilesSectionHandle | undefined>
  setFilesSectionHandle: (handle: FilesSectionHandle | undefined) => void
  artifactsSectionHandle: Accessor<ArtifactsSectionHandle | undefined>
  setArtifactsSectionHandle: (handle: ArtifactsSectionHandle | undefined) => void
  artifactsCount?: Accessor<number> | undefined
  setArtifactsCount?: ((count: number) => void) | undefined
}

/**
 * Maps a section to a `SidebarSectionDef`.
 *
 * This is the single source of truth for section-type → content mapping.
 * Both sidebars use this function, so adding or changing a section type
 * only requires updating this one place.
 */
export function buildSectionDef(
  section: Section,
  ctx: SectionDefContext,
): SidebarSectionDef {
  const sectionType = section.sectionType
  const sectionId = section.id
  const defaultSize = SECTION_DEFAULT_SIZES[sectionType]

  /**
   * The section as the STORE holds it now, not as this call captured it.
   *
   * `headerActions()` and `content()` run once per section MOUNT, so whatever
   * they close over outlives every later `buildSectionDefs()`. The captured
   * object is a store proxy, so a local patch still reaches it -- but
   * `loadSections` writes through `sectionIdentity.stabilize`, which mints a
   * fresh object for any row whose fields changed, and a locally created
   * section never entered that cache at all. The captured proxy then detaches
   * and keeps the values it had, while the header title beside it updates.
   *
   * Only the fields a mounted node reads go through this. `title`, `railTitle`,
   * `defaultOpen` and `testId` stay on `section`, because `buildSectionDefs()`
   * re-runs and `CollapsibleSidebar` re-reads them from the fresh def.
   */
  const liveSection = () => ctx.sectionStore.state.sections.find(s => s.id === sectionId) ?? section

  /**
   * Run `action` with this section open.
   *
   * Header actions render while a section is COLLAPSED, and a collapsed body is
   * `visibility: hidden` inside a zero-height row -- so anything that reveals a
   * node inside it scrolls a box with no height and the user sees nothing. Any
   * header action that points INTO its own section goes through this.
   */
  const revealing = (action: () => void) => () => {
    ctx.expandSection?.(sectionId)
    action()
  }

  if (isWorkspaceSection(sectionType)) {
    // The workspaces this section holds, for every item that acts on the whole
    // section: the repository list, Collapse/Expand all, and Reveal.
    const workspaceIds = () => ctx.getWorkspacesForGroup(sectionId).map(w => w.id)
    const sectionTabs = () => workspaceIds().flatMap(id => ctx.view?.forWorkspace(id) ?? [])
    // `folded` is constant true: both slots RENDER only while their own
    // container is folded, so the dot's own guard is already satisfied and only
    // the tab walk is left to do.
    const activityBadge = () => <RolledUpNotificationDot folded={() => true} tabs={sectionTabs} />
    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      defaultOpen: sectionType !== SectionType.WORKSPACES_ARCHIVED,
      collapsible: true,
      draggable: true,
      // The last two fold levels of the unseen-activity marker. A workspace row
      // answers for the tabs it hides; these two answer for the workspace rows
      // THEY hide -- a closed section, and a collapsed rail with no tree at all.
      // Without them the marker is missing in the two states that hide the
      // most, which are the states it exists for.
      foldedBadge: activityBadge,
      railBadge: activityBadge,
      // A MENU, not the `+` it replaces. Archived gains a header action it
      // never had: `canAddToSection` refuses it (a workspace created there
      // would be born read-only), so the old `+` was absent and the bulk
      // archive operations and the section CRUD had nowhere to live.
      headerActions: () => (
        <WorkspaceSectionMenu
          section={liveSection()}
          canCreate={ctx.wsOps.canAddToSection(section)}
          getTabs={sectionTabs}
          getWorkspaceIds={workspaceIds}
          repoGitStore={ctx.gitStatusStore}
          workerInfoFn={ctx.workerInfoFn}
          isWorkerOnline={workerId => isWorkerKnownOnline(ctx.workers, workerId)}
          hasActiveWorkspace={() => {
            const active = ctx.activeWorkspaceId
            return active !== null && workspaceIds().includes(active)
          }}
          onRevealActiveWorkspace={revealing(() => {
            const active = ctx.activeWorkspaceId
            if (active)
              revealWorkspaceRow(active)
          })}
          // Only SHOWING the box expands the section; hiding it must not.
          onToggleFilter={() => {
            if (!isSectionFilterShown(sectionId))
              ctx.expandSection?.(sectionId)
            toggleSectionFilter(sectionId)
          }}
          onCollapseAll={() => setWorkspacesExpanded(workspaceIds(), false)}
          onExpandAll={() => setWorkspacesExpanded(workspaceIds(), true)}
          onNewWorkspace={startPoint => ctx.onNewWorkspace(sectionId, startPoint)}
          hasArchivedWorkspaces={() => ctx.wsOps.archivedWorkspaceIds().length > 0}
          onUnarchiveAll={() => void ctx.wsOps.unarchiveAll()}
          onEmptyArchive={() => void ctx.wsOps.emptyArchive()}
          onNewSection={() => ctx.sectionActions.onNew(liveSection().sidebar)}
          onRenameSection={() => ctx.sectionActions.onRename(liveSection())}
          onDeleteSection={() => ctx.sectionActions.onDelete(liveSection())}
        />
      ),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      content: () => (
        <WorkspaceSectionContent
          workspaces={ctx.getWorkspacesForGroup(sectionId)}
          sectionId={sectionId}
          sectionName={liveSection().name}
          activeWorkspaceId={ctx.activeWorkspaceId}
          sections={ctx.sectionStore.state.sections}
          onSelect={ctx.onSelectWorkspace}
          onRename={ctx.wsOps.startRename}
          onMoveTo={ctx.wsOps.moveWorkspace}
          onArchive={ctx.wsOps.archiveWorkspace}
          onUnarchive={ctx.wsOps.unarchiveWorkspace}
          onDelete={ctx.wsOps.deleteWorkspace}
          isArchived={ctx.wsOps.isWorkspaceArchived}
          renamingWorkspaceId={ctx.wsOps.renamingWorkspaceId()}
          renameValue={ctx.wsOps.renameValue()}
          onRenameInput={ctx.wsOps.onRenameInput}
          onRenameCommit={ctx.wsOps.commitRename}
          onRenameCancel={ctx.wsOps.cancelRename}
          isWorkspaceLoading={ctx.wsOps.isWorkspaceLoading}
          getTabsForWorkspace={(wsId: string) => ctx.view?.forWorkspace(wsId) ?? []}
          getActiveTabKeyForWorkspace={(wsId: string) => ctx.selection?.activeKeyForWorkspace(wsId) ?? null}
          getTileOrderForWorkspace={(wsId: string) => ctx.getTileOrderForWorkspace?.(wsId) ?? []}
          onTabClick={ctx.onTabClick ?? (() => {})}
          {...(ctx.tabItemOps !== undefined
            ? { tabItemOps: ctx.tabItemOps }
            : {})}
          workerInfoFn={ctx.workerInfoFn}
          isWorkerKnownOnline={workerId => isWorkerKnownOnline(ctx.workers, workerId)}
          {...(ctx.resolvePendingReason !== undefined
            ? { resolvePendingReason: ctx.resolvePendingReason }
            : {})}
          {...(ctx.pendingActions !== undefined
            ? { pendingActions: ctx.pendingActions }
            : {})}
          // Derived here, beside the liveness predicate and exactly the same
          // way: one line off `ctx.workers` and one flag, rather than a prop
          // threaded down the whole sidebar chain.
          isLocalWorkerFn={workerId => isLocalWorker(ctx.workers, workerId, ctx.localSolo, ctx.localWorkerId)}
          isWorkerStreamOnline={ctx.isWorkerStreamOnline}
          {...(ctx.workspaceStartActions !== undefined
            ? { startActions: ctx.workspaceStartActions }
            : {})}
          {...(ctx.branchActions !== undefined
            ? { branchActions: ctx.branchActions }
            : {})}
          repoGitStore={ctx.gitStatusStore}
        />
      ),
    }
  }

  if (sectionType === SectionType.FILES) {
    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      defaultOpen: true,
      collapsible: true,
      draggable: true,
      ...(defaultSize !== undefined
        ? { defaultSize }
        : {}),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      headerActions: () => (
        <FilesSectionHeaderActions
          handle={ctx.filesSectionHandle}
          onLocateFile={revealing(() => {
            if (ctx.activeFilePath)
              ctx.onFileSelect(ctx.activeFilePath)
          })}
          // Not on the handle: a refresh also re-reads git status, which the
          // section does not own.
          onRefresh={() => {
            const tab = { workerId: ctx.workerId, gitToplevel: ctx.gitToplevel, workingDir: ctx.workingDir }
            const probeCtx = { gitToplevel: ctx.gitToplevel, workingDir: ctx.workingDir }
            const path = gitStatusProbePath(probeCtx)
            const key = focusedRepoKeyFromTab(tab, probeCtx, ctx.gitStatusStore)
            if (ctx.workerId && path) {
              void ctx.gitStatusStore.refresh(ctx.workerId, path, key !== undefined
                ? { repoKey: key }
                : {})
            }
            ctx.filesSectionHandle()?.refresh()
          }}
          hasActiveFileTab={ctx.hasActiveFileTab ?? false}
          gitRefreshing={() => ctx.gitStatusStore.loading()}
        />
      ),
      content: () => (
        <Show
          when={ctx.workerId}
          fallback={<div class={emptySectionStyle}>{ctx.inspectingDraft ? 'Choose a folder' : 'No tab selected'}</div>}
        >
          <FilesSection
            roots={ctx.fileRoots}
            workerId={ctx.workerId}
            workingDir={ctx.workingDir}
            homeDir={ctx.homeDir}
            flavor={flavorFromOs(ctx.workerInfoFn(ctx.workerId)?.os)}
            fileTreePath={ctx.fileTreePath}
            onFileSelect={ctx.onFileSelect}
            {...(ctx.onFileOpen !== undefined
              ? { onFileOpen: ctx.onFileOpen }
              : {})}
            onFileOpenAsChild={ctx.onFileOpenAsChild}
            allowMention={ctx.allowFileMention}
            {...(ctx.onOpenTerminal !== undefined
              ? { onOpenTerminal: ctx.onOpenTerminal }
              : {})}
            gitStatusStore={ctx.gitStatusStore}
            {...(ctx.activeFilePath !== undefined
              ? { activeFilePath: ctx.activeFilePath }
              : {})}
            hasActiveFileTab={ctx.hasActiveFileTab ?? false}
            {...(ctx.turnEndTrigger !== undefined
              ? { turnEndTrigger: ctx.turnEndTrigger }
              : {})}
            enabled={ctx.activeTabReady}
            directoryReveal={ctx.directoryReveal}
            onDirectoryRevealHandled={ctx.onDirectoryRevealHandled}
            ref={ctx.setFilesSectionHandle}
          />
        </Show>
      ),
    }
  }

  if (sectionType === SectionType.ARTIFACTS) {
    const resolvedWorkers = () => {
      if (ctx.artifactWorkers !== undefined)
        return ctx.artifactWorkers
      return ctx.workerId
        ? [
            { workerId: ctx.workerId },
          ]
        : []
    }
    const primaryTarget = () => {
      const list = resolvedWorkers()
      if (list.length === 0)
        return undefined
      return list.find(w => w.workerId === ctx.workerId) ?? list[0]
    }
    const primaryWorkerId = () => primaryTarget()?.workerId ?? ''
    const primaryWorkingDir = () => {
      const target = primaryTarget()
      if (!target)
        return ''
      if (target.workerId === ctx.workerId && ctx.workingDir)
        return ctx.workingDir
      return target.workingDirs?.[0] ?? ''
    }
    const artifactCountBadge = () => {
      const count = ctx.artifactsCount?.() ?? 0
      return (
        <Show when={count > 0}>
          <span class={csStyles.railBadgeText}>{count}</span>
        </Show>
      )
    }
    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      visible: ctx.showArtifacts,
      defaultOpen: true,
      collapsible: true,
      draggable: true,
      ...(defaultSize !== undefined
        ? { defaultSize }
        : {}),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      railBadge: artifactCountBadge,
      foldedBadge: artifactCountBadge,
      headerActions: () => (
        <>
          <Show when={ctx.activeArtifactTarget}>
            {target => (
              <IconButton
                icon={LocateFixed}
                iconSize="sm"
                size="md"
                title="Locate active artifact"
                data-testid="sidebar-artifacts-locate"
                onClick={(e) => {
                  e.stopPropagation()
                  e.preventDefault()
                  const t = target()
                  revealing(() => ctx.artifactsSectionHandle()?.locateArtifact(t.workerId, t.artifactId))()
                }}
              />
            )}
          </Show>
          <IconButton
            icon={Maximize2}
            iconSize="sm"
            size="md"
            title="Expand to tab"
            data-testid="sidebar-artifacts-expand"
            state={!primaryWorkerId() || ctx.workspaceArchived === true
              ? IconButtonState.Disabled
              : IconButtonState.Enabled}
            onClick={(e) => {
              e.stopPropagation()
              e.preventDefault()
              const wId = primaryWorkerId()
              if (wId)
                ctx.onOpenArtifactsLibrary?.(wId, primaryWorkingDir())
            }}
          />
          <RefreshButton
            iconSize="sm"
            size="md"
            title="Refresh artifacts"
            data-testid="sidebar-artifacts-refresh"
            loading={ctx.artifactsSectionHandle?.()?.loading?.() ?? false}
            disabled={resolvedWorkers().length === 0}
            onClick={(e) => {
              e.stopPropagation()
              e.preventDefault()
              ctx.artifactsSectionHandle()?.refresh()
            }}
          />
        </>
      ),
      content: sectionCtx => (
        <Show
          when={resolvedWorkers().length > 0}
          fallback={<div class={emptySectionStyle}>No online Worker</div>}
        >
          <ArtifactsSection
            workers={resolvedWorkers()}
            workspaceId={ctx.activeWorkspaceId ?? ''}
            workspaceArchived={ctx.workspaceArchived}
            visible={sectionCtx
              ? sectionCtx.visible()
              : true}
            openArtifacts={ctx.openArtifacts}
            onOpenArtifact={ctx.onOpenArtifact}
            onOpenArtifactAsChild={ctx.onOpenArtifactAsChild}
            onRevealOrigin={ctx.onRevealArtifactOrigin}
            onCountChange={ctx.setArtifactsCount}
            ref={ctx.setArtifactsSectionHandle}
          />
        </Show>
      ),
    }
  }

  if (sectionType === SectionType.TODOS) {
    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      visible: ctx.showGoalsAndTodos,
      draggable: true,
      ...(defaultSize !== undefined
        ? { defaultSize }
        : {}),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      railBadge: () => {
        const { done, total } = todoProgress(ctx.activeTodos)
        return (
          <Show when={total > 0}>
            <span class={csStyles.railBadgeText}>
              {done}
              /
              {total}
            </span>
          </Show>
        )
      },
      content: () => {
        const localLinkContext = createMarkdownLocalLinkContext({
          workerId: () => ctx.workerId,
          baseDir: () => ctx.workingDir,
          workingDir: () => ctx.workingDir,
          homeDir: () => ctx.homeDir,
          workerOs: workerId => ctx.workerInfoFn(workerId)?.os,
          getOnActivate: () => ctx.onActivateLocalLink,
          canOpenChild: () => Boolean(ctx.activeWorkspaceId && !ctx.wsOps.isWorkspaceArchived(ctx.activeWorkspaceId)),
        })
        return (
          <MarkdownLocalLinkProvider value={localLinkContext}>
            <GoalsAndTodos
              variant="sidebar"
              {...(ctx.activeGoal !== undefined
                ? { goal: ctx.activeGoal }
                : {})}
              todos={ctx.activeTodos}
              announceGoal
            />
          </MarkdownLocalLinkProvider>
        )
      },
    }
  }

  if (sectionType === SectionType.BACKGROUND_TASKS) {
    // Visible whenever the root has ANY rows (past rows keep the section alive
    // -- viewing finished subagents is a first-class use case), and whenever the
    // LOAD FAILED, so a worker that cannot answer says so rather than taking the
    // section off screen.
    //
    // The badge counts active (pending/running) rows.
    const activeCount = countActiveBackgroundTasks(ctx.activeBackgroundTasks)
    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      visible: ctx.showBackgroundTasks,
      draggable: true,
      ...(defaultSize !== undefined
        ? { defaultSize }
        : {}),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      ...(activeCount > 0
        ? {
            railBadge: () => <span class={csStyles.railBadgeText}>{activeCount}</span>,
          }
        : {}),
      content: () => (
        <BackgroundTaskPanel
          variant="sidebar"
          tasks={ctx.activeBackgroundTasks}
          loadFailed={ctx.activeBackgroundTasksFailed}
          {...(ctx.onOpenChildTab !== undefined
            ? { onOpenChildTab: ctx.onOpenChildTab }
            : {})}
          {...(ctx.onOpenBackgroundTask !== undefined
            ? { onOpenSubagent: ctx.onOpenBackgroundTask }
            : {})}
        />
      ),
    }
  }

  if (sectionType === SectionType.NEEDS_ATTENTION) {
    const countBadge = () => (
      <Show when={ctx.attentionItems.length > 0}>
        <span class={csStyles.railBadgeText}>{ctx.attentionItems.length}</span>
      </Show>
    )
    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      visible: ctx.showNeedsAttention,
      defaultOpen: true,
      collapsible: true,
      draggable: true,
      ...(defaultSize !== undefined
        ? { defaultSize }
        : {}),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      railBadge: countBadge,
      foldedBadge: countBadge,
      // `<Show>` lives inside the returned JSX because CollapsibleSidebar calls
      // `headerActions()` once per section mount.
      headerActions: () => (
        <Show when={ctx.attentionItems.some(item => item.dismissable)}>
          <IconButton
            icon={CheckCheck}
            iconSize="sm"
            size="md"
            title="Clear done"
            data-testid="needs-attention-clear-done"
            onClick={(e) => {
              e.stopPropagation()
              e.preventDefault()
              ctx.onClearDismissableAttention?.()
            }}
          />
        </Show>
      ),
      content: () => (
        <NeedsAttentionSection
          items={ctx.attentionItems}
          onSelect={item => ctx.onSelectAttentionItem?.(item)}
          onDismiss={item => ctx.onDismissAttentionItem?.(item)}
        />
      ),
    }
  }

  if (sectionType === SectionType.WORKERS) {
    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      defaultOpen: true,
      collapsible: true,
      draggable: true,
      ...(defaultSize !== undefined
        ? { defaultSize }
        : {}),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      headerActions: () => (
        <>
          <IconButton
            icon={Terminal}
            iconSize="sm"
            size="md"
            title="Connect SSH host"
            data-testid="sidebar-connect-ssh"
            onClick={(e) => {
              e.stopPropagation()
              e.preventDefault()
              ctx.sshHostActions.onOpenConnect()
            }}
          />
          <IconButton
            icon={Plus}
            iconSize="sm"
            size="md"
            title="Register worker"
            data-testid="sidebar-register-worker"
            onClick={(e) => {
              e.stopPropagation()
              e.preventDefault()
              ctx.onRegisterWorker()
            }}
          />
        </>
      ),
      content: () => (
        <WorkerSectionContent
          workers={ctx.workers}
          sshHosts={ctx.sshHosts}
          workerInfo={ctx.workerInfoFn}
          workerName={ctx.workerNameFn}
          onAddTunnel={ctx.onAddTunnel}
          onDeregister={ctx.onDeregisterWorker}
          {...(ctx.onRenameWorker !== undefined
            ? { onRename: ctx.onRenameWorker }
            : {})}
          {...(ctx.onOpenVersionMismatch !== undefined
            ? { onOpenVersionMismatch: ctx.onOpenVersionMismatch }
            : {})}
          onRegisterWorker={ctx.onRegisterWorker}
          workerReconnect={ctx.workerReconnect}
          sshHostActions={ctx.sshHostActions}
        />
      ),
    }
  }

  // Unknown section type — empty fallback
  return {
    id: sectionId,
    title: section.name,
    railIcon: getSectionIcon(section),
    railTitle: section.name,
    collapsible: true,
    draggable: true,
    testId: `section-header-${sectionTypeTestId(sectionType)}`,
    content: () => <></>,
  }
}
