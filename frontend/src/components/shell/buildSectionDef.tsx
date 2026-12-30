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
import type { ArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import type { UsageWorkerTarget } from '~/stores/usage.store'
import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import Bell from 'lucide-solid/icons/bell'
import BellOff from 'lucide-solid/icons/bell-off'
import Box from 'lucide-solid/icons/box'
import LocateFixed from 'lucide-solid/icons/locate-fixed'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import Plus from 'lucide-solid/icons/plus'
import Terminal from 'lucide-solid/icons/terminal'
import { createSignal, Show } from 'solid-js'
import { ArtifactsSection } from '~/components/artifacts/ArtifactsSection'
import { BackgroundTaskPanel } from '~/components/backgroundtasks/BackgroundTaskPanel'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { RefreshButton } from '~/components/common/RefreshButton'
import { GoalsAndTodos } from '~/components/todo/GoalsAndTodos'
import { FilesSection, FilesSectionHeaderActions } from '~/components/tree/FilesSection'
import { UsageRefreshButton } from '~/components/usage/UsageRefreshButton'
import { UsageSidebarFooter, UsageSidebarRailTrigger } from '~/components/usage/UsageSidebarFooter'
import { WorkerSectionContent } from '~/components/workers/WorkerSectionContent'
import { ArchiveStatus } from '~/components/workspace/ArchiveStatus'
import { setWorkspacesExpanded } from '~/components/workspace/expandedWorkspaces'
import { NeedsAttentionPanel } from '~/components/workspace/NeedsAttentionSection'
import { bell } from '~/components/workspace/needsAttentionSection.css'
import { TitlesOfflineNotice } from '~/components/workspace/TitlesOfflineNotice'
import { createButton, createButtonLabel, emptySection as emptySectionStyle } from '~/components/workspace/workspaceList.css'
import { isSectionFilterShown, toggleSectionFilter } from '~/components/workspace/workspaceListState'
import { WorkspaceSectionContent } from '~/components/workspace/WorkspaceSectionContent'
import { RolledUpNotificationDot } from '~/components/workspace/WorkspaceTabTree'
import { usePreferences } from '~/context/PreferencesContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { flavorFromOs } from '~/lib/paths'
import { isWorkerKnownOnline } from '~/lib/workerLiveness'
import { isLocalWorker } from '~/lib/workerLocality'
import { todoProgress } from '~/models/todo'
import { countActiveBackgroundTasks } from '~/stores/chatBackgroundTasks'
import { focusedRepoKeyFromTab, gitStatusProbePath } from '~/stores/repoGit'
import { tabKey } from '~/stores/tab.helpers'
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
  [SectionType.USAGE]: 0.15,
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
  archive: ArchivedWorkspacesStore
  workspaceTitles: WorkspaceTitlesStore
  /** See `SidebarWorkspaceListProps.isSyncConnected`. */
  isSyncConnected?: (() => boolean) | undefined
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

function AttentionToggle(props: { count: number, expanded: boolean, onChange: (visible: boolean) => void }) {
  const preferences = usePreferences()
  const muted = () => preferences.turnEndSound() === 'none' || preferences.turnEndSoundVolume() === 0
  const action = () => props.expanded ? 'Hide Updates' : 'Show Updates'
  const soundLabel = () => muted()
    ? ' · Sound muted'
    : ''

  return (
    <IconButton
      class={bell}
      icon={muted()
        ? BellOff
        : Bell}
      state={props.expanded ? IconButtonState.Active : IconButtonState.Enabled}
      title={action() + soundLabel()}
      aria-label={`${action()} (${props.count})${soundLabel()}`}
      aria-expanded={props.expanded}
      data-testid="needs-attention-toggle"
      onClick={() => props.onChange(!props.expanded)}
    >
      <span class="badge compact" data-variant="secondary">{props.count}</span>
    </IconButton>
  )
}

function createQueueVisibility() {
  const [visible, setVisible] = createSignal(true)
  return { visible, setVisible }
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
   * node inside it scrolls a box with no height. Workspace location also
   * opens the owning sidebar when invoked from outside the section.
   */
  const revealing = (action: () => void) => () => {
    ctx.expandSection?.(sectionId)
    action()
  }

  if (isWorkspaceSection(sectionType)) {
    // The repository list and bulk view actions follow the visible rows.
    const workspaceIds = () => ctx.getWorkspacesForGroup(sectionId).map(w => w.id)
    const sectionTabs = () => workspaceIds().flatMap(id => ctx.view?.forWorkspace(id) ?? [])
    const getTabMru = (tabId: string) => ctx.view?.getMru(tabId)
    const archived = sectionType === SectionType.WORKSPACES_ARCHIVED
    // Membership must not depend on a filter that can hide the destination.
    const ownsActive = () => Boolean(ctx.activeWorkspaceId && ctx.wsOps.isWorkspaceArchived(ctx.activeWorkspaceId) === archived)
    const locate = () => ctx.tabItemOps?.onLocateTab?.()
    const count = () => archived ? 0 : ctx.attentionItems.length
    const activityBadge = () => (
      <RolledUpNotificationDot
        folded={() => true}
        tabs={() => {
          if (!count())
            return sectionTabs()
          const queued = new Set(ctx.attentionItems.map(item => item.key))
          return sectionTabs().filter(tab => !queued.has(tabKey(tab)))
        }}
      />
    )
    // Only the mounted definition needs a signal. Its header and body
    // survive subsequent rebuilds of the section list.
    let visibility: ReturnType<typeof createQueueVisibility> | undefined
    const queue = () => visibility ??= createQueueVisibility()
    let menuTrigger: HTMLElement | undefined
    return {
      id: sectionId,
      // The archive starts closed, so its header says how many workspaces it holds. A getter, because
      // a change of the number must not build the section again.
      get title() {
        const size = archived ? ctx.wsOps.archivedWorkspaceIds().length : 0
        return size > 0
          ? `${section.name} (${size})`
          : section.name
      },
      railIcon: getSectionIcon(section),
      railTitle: section.name,
      defaultOpen: !archived,
      collapsible: true,
      draggable: true,
      // The last two fold levels of the unseen-activity marker. A workspace row
      // answers for the tabs it hides; these two answer for the workspace rows
      // THEY hide -- a closed section, and a collapsed rail with no tree at all.
      // Without them the marker is missing in the two states that hide the
      // most, which are the states it exists for.
      foldedBadge: activityBadge,
      railBadge: () => (
        <>
          <Show when={count()}>
            <span class={`badge compact ${csStyles.railBadgeText}`} data-variant="secondary">{count()}</span>
          </Show>
          {activityBadge()}
        </>
      ),
      headerActions: pane => (
        <>
          <Show when={count() > 0}>
            <AttentionToggle
              count={count()}
              expanded={queue().visible() && (pane?.open() ?? true)}
              onChange={(visible) => {
                if (visible)
                  ctx.expandSection?.(sectionId)
                queue().setVisible(visible)
              }}
            />
          </Show>
          <Show when={ownsActive()}>
            <IconButton
              icon={LocateFixed}
              size="md"
              title={ctx.displayedTabKey ? 'Locate Active Tab' : 'Locate Active Workspace'}
              data-testid="workspace-locate"
              onClick={locate}
            />
          </Show>
          <Show when={!archived}>
            <IconButton
              icon={Box}
              class={createButton}
              title="New Scratch Agent"
              data-testid="workspace-new-scratch"
              onClick={() => ctx.onStartWorkspace({ sectionId, mode: 'agent', scratch: true })}
            >
              <span class={createButtonLabel}>Scratch</span>
            </IconButton>
            <IconButton
              icon={Plus}
              class={createButton}
              title="New Workspace"
              data-testid="workspace-new-workspace"
              onClick={() => ctx.onStartWorkspace({ sectionId })}
            >
              <span class={createButtonLabel}>New Workspace</span>
            </IconButton>
          </Show>
          <WorkspaceSectionMenu
            triggerRef={el => menuTrigger = el}
            section={liveSection()}
            canCreate={ctx.wsOps.canAddToSection(section)}
            getTabs={sectionTabs}
            getTabMru={getTabMru}
            getWorkspaceIds={workspaceIds}
            repoGitStore={ctx.gitStatusStore}
            workerInfoFn={ctx.workerInfoFn}
            isWorkerOnline={workerId => isWorkerKnownOnline(ctx.workers, workerId)}
            hasActiveWorkspace={ownsActive}
            hasActiveTab={Boolean(ctx.displayedTabKey)}
            onLocate={locate}
            onToggleFilter={() => {
              if (!isSectionFilterShown(sectionId))
                ctx.expandSection?.(sectionId)
              toggleSectionFilter(sectionId)
            }}
            onCollapseAll={() => setWorkspacesExpanded(workspaceIds(), false)}
            onExpandAll={() => setWorkspacesExpanded(workspaceIds(), true)}
            onStartWorkspace={args => ctx.onStartWorkspace({ sectionId, ...args })}
            hasArchivedWorkspaces={() => ctx.wsOps.archivedWorkspaceIds().length > 0}
            onUnarchiveAll={() => void ctx.wsOps.unarchiveAll()}
            onEmptyArchive={() => void ctx.wsOps.emptyArchive()}
          />
        </>
      ),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      pinnedContent: () => archived
        ? null
        : (
            <NeedsAttentionPanel
              items={queue().visible()
                ? ctx.attentionItems
                : []}
              onFocusAfterEmpty={() => menuTrigger?.focus()}
              onSelect={item => ctx.onSelectAttentionItem?.(item)}
              onDismiss={item => ctx.onDismissAttentionItem?.(item)}
              actions={ctx.attentionActions}
            />
          ),
      content: pane => (
        <>
          <Show when={archived}>
            <ArchiveStatus archive={ctx.archive} visible={() => pane?.visible() ?? true} />
          </Show>
          {/* Once, in the section that every user has, because it speaks of every workspace. */}
          <Show when={sectionType === SectionType.WORKSPACES_IN_PROGRESS && ctx.workspaceTitles.noneAvailable()}>
            {missing => <TitlesOfflineNotice missing={missing()} />}
          </Show>
          <WorkspaceSectionContent
            scroller={pane?.scroller}
            isSynced={ctx.isSyncConnected?.() ?? true}
            attentionSettled={ctx.attentionSettled}
            repositories={archived ? undefined : ctx.workspaceRepositories}
            workspaces={ctx.getWorkspacesForGroup(sectionId)}
            // Once, in the section that every user has, because it counts every workspace.
            reviewDebt={sectionType === SectionType.WORKSPACES_IN_PROGRESS
              ? ctx.reviewDebt()
              : undefined}
            reviewDebtActions={ctx.reviewDebtActions}
            rowsLoading={archived && (ctx.archive.loading() || ctx.archive.error() !== undefined)}
            titleOf={ctx.workspaceTitles.titleOf}
            automationOf={ctx.workspaceTitles.automationOf}
            renameBlockedReason={ctx.wsOps.renameBlockedReason}
            sectionId={sectionId}
            sectionName={liveSection().name}
            activeWorkspaceId={ctx.activeWorkspaceId}
            onSelect={ctx.onSelectWorkspace}
            onRename={ctx.wsOps.renameWorkspace}
            onArchive={ctx.wsOps.archiveWorkspace}
            onUnarchive={ctx.wsOps.unarchiveWorkspace}
            onDelete={ctx.wsOps.deleteWorkspace}
            onSetPinned={(id, pinned) => void ctx.wsOps.setWorkspacePinned(id, pinned)}
            checkoutTabActions={{
              onMoveToNewWorkspace: (id, place) => void ctx.wsOps.moveCheckoutTabs(id, place),
              onArchiveTabs: (id, place) => void ctx.wsOps.archiveCheckoutTabs(id, place),
            }}
            isArchived={ctx.wsOps.isWorkspaceArchived}
            isWorkspaceLoading={ctx.wsOps.isWorkspaceLoading}
            getTabsForWorkspace={(wsId: string) => ctx.view?.forWorkspace(wsId) ?? []}
            getTabMru={getTabMru}
            displayedTabKey={ctx.displayedTabKey ?? null}
            onReorderWorkspace={ctx.wsOps.reorderWorkspace}
            getWorkspaceTabOrder={ctx.getWorkspaceTabOrder!}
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
        </>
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
            branchReview={ctx.branchReview}
            onBranchReviewHandled={ctx.onBranchReviewHandled}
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
      const list = resolvedWorkers().filter(worker => !worker.offline)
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
          <span class={`badge compact ${csStyles.railBadgeText}`} data-variant="secondary">{count}</span>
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
                title="Locate Active Artifact"
                data-testid="sidebar-artifacts-locate"
                onClick={(e) => {
                  e.stopPropagation()
                  e.preventDefault()
                  const t = target()
                  revealing(() => {
                    const handle = ctx.artifactsSectionHandle()
                    if (!handle)
                      return
                    if (t.kind !== undefined)
                      handle.locateArtifact(t.workerId, t.artifactId, t.kind)
                    else
                      handle.locateArtifact(t.workerId, t.artifactId)
                  })()
                }}
              />
            )}
          </Show>
          <IconButton
            icon={Maximize2}
            iconSize="sm"
            size="md"
            title="Expand to Tab"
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
            title="Refresh Artifacts"
            data-testid="sidebar-artifacts-refresh"
            loading={ctx.artifactsSectionHandle?.()?.loading?.() ?? false}
            disabled={!primaryWorkerId()}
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
            onOpenArtifactGroup={ctx.onOpenArtifactGroup}
            onOpenArtifactGroupAsChild={ctx.onOpenArtifactGroupAsChild}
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
            <span class={`badge compact ${csStyles.railBadgeText}`} data-variant="secondary">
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
            railBadge: () => <span class={`badge compact ${csStyles.railBadgeText}`} data-variant="secondary">{activeCount}</span>,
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
            title="Connect SSH Host"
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
            title="Register Worker"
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
          isWorkerStreamOnline={ctx.isWorkerStreamOnline}
          workerLifecycle={ctx.workerLifecycle}
          onRestartHermesGateway={ctx.onRestartHermesGateway}
          onDeregister={ctx.onDeregisterWorker}
          {...(ctx.onRenameWorker !== undefined
            ? { onRename: ctx.onRenameWorker }
            : {})}
          {...(ctx.onEditWorkerAppearance !== undefined
            ? { onEditAppearance: ctx.onEditWorkerAppearance }
            : {})}
          {...(ctx.onOpenVersionMismatch !== undefined
            ? { onOpenVersionMismatch: ctx.onOpenVersionMismatch }
            : {})}
          onRegisterWorker={ctx.onRegisterWorker}
          workerReconnect={ctx.workerReconnect}
          sshHostActions={ctx.sshHostActions}
          registerEditing={ctx.tabItemOps?.registerEditing}
          mobileDrawerOpen={ctx.tabItemOps?.mobileDrawerOpen}
        />
      ),
    }
  }

  if (sectionType === SectionType.USAGE) {
    const usageWorkers = (): UsageWorkerTarget[] =>
      ctx.workers.map(w => ({
        id: w.id,
        name: ctx.workerNameFn?.(w.id) || w.id,
        online: w.online,
      }))
    const hasExistingUsageTab = () => {
      const wsId = ctx.activeWorkspaceId
      if (!wsId || !ctx.view)
        return false
      return ctx.view.forWorkspace(wsId).some(t => t.type === TabType.USAGE)
    }
    const handleFocusUsageAgentTab = (tabId: string) => {
      ctx.onTabClick?.(TabType.AGENT, tabId)
    }

    return {
      id: sectionId,
      title: section.name,
      railIcon: getSectionIcon(section),
      railTitle: 'Usage Limits',
      defaultOpen: true,
      collapsible: true,
      draggable: true,
      visible: ctx.showUsage,
      ...(defaultSize !== undefined
        ? { defaultSize }
        : {}),
      testId: `section-header-${sectionTypeTestId(sectionType)}`,
      headerActions: () => (
        <>
          <UsageRefreshButton workers={usageWorkers()} testId="sidebar-refresh-usage" />
          <Show when={ctx.onOpenUsageTab}>
            <IconButton
              icon={Maximize2}
              iconSize="sm"
              size="md"
              title="Open Usage Tab"
              data-testid="sidebar-open-usage-tab"
              onClick={(e) => {
                e.stopPropagation()
                e.preventDefault()
                ctx.onOpenUsageTab?.('overview')
              }}
            />
          </Show>
        </>
      ),
      content: () => (
        <UsageSidebarFooter
          workers={usageWorkers()}
          hasExistingUsageTab={hasExistingUsageTab()}
          onOpenUsageTab={ctx.onOpenUsageTab}
          onFocusTab={ctx.onTabClick ? handleFocusUsageAgentTab : undefined}
          inSection
        />
      ),
      railElement: () => (
        <UsageSidebarRailTrigger
          workers={usageWorkers()}
          hasExistingUsageTab={hasExistingUsageTab()}
          onOpenUsageTab={ctx.onOpenUsageTab}
          onFocusTab={ctx.onTabClick ? handleFocusUsageAgentTab : undefined}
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
