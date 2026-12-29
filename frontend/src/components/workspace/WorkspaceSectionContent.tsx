import type { Accessor, Component } from 'solid-js'
import type { BranchRefActions } from './branchActions'
import type { WorkspaceStartActions } from './workspaceStartActions'
import type { PendingPlaceActions } from './WorkspaceTabTree'
import type { PendingReason } from './workspaceTabTree.model'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab, TabItemOps } from '~/stores/tab.types'

import { createDroppable, SortableProvider } from '@thisbeyond/solid-dnd'
import Check from 'lucide-solid/icons/check'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { createComputed, createEffect, createMemo, createSignal, For, on, onCleanup, Show, useContext } from 'solid-js'
import { DragHandle } from '~/components/common/DragHandle'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { InlineRenameInput } from '~/components/common/InlineRenameInput'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { WORKSPACE_DROP_PREFIX } from '~/components/shell/TabDragContext'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { createInlineRenameSession } from '~/lib/inlineRenameSession'
import { createStableKeys } from '~/lib/keyedRows'
import { measureRowWindows, ROW_WINDOW_THRESHOLD } from '~/lib/rowWindow'
import { bindTabRowTapHandlers, createTabTapController } from '~/lib/tabDoubleTap'
import { runTabSwitchTrace } from '~/lib/tabSwitchPerf'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { tabKey } from '~/stores/tab.helpers'
import { DiffStatsBadge, LabelWithDiffStats } from '../tree/gitStatusUtils'
import * as shared from '../tree/sharedTree.css'
import { sidebarActions } from '../tree/sidebarActions.css'
import { isWorkspaceExpanded, setWorkspacesExpanded, toggleWorkspaceExpanded } from './expandedWorkspaces'
import { revealCurrentTabOnLoad } from './revealCurrentTabOnLoad'
import { isTabPlacementSettling, revealSidebarTab } from './revealSidebarTab'
import { revealWorkspaceRow } from './revealWorkspaceRow'
import { WorkspaceContextMenu } from './WorkspaceContextMenu'
import * as styles from './workspaceList.css'
import {
  canReorderWithinSection,
  isSectionFilterShown,
  sectionFilterQuery,
  setSectionFilterQuery,
  toggleSectionFilter,
} from './workspaceListState'
import { isTreeArrow, RolledUpNotificationDot, WorkspaceTabTree } from './WorkspaceTabTree'
import { isPendingCandidateTab, sumDiffStatsFromTabs, tabBuildKey } from './workspaceTabTree.model'

/** solid-dnd directives are callable but typed as objects; this wraps the unsafe cast. */
function applyDirective(directive: { ref: unknown }, el: HTMLElement) {
  (directive as unknown as (el: HTMLElement) => void)(el)
}

export interface WorkspaceSectionContentProps {
  workspaces: readonly Workspace[]
  sectionId: string
  /** The section's display name, for each row menu's info block. */
  sectionName: string
  activeWorkspaceId: string | null
  onSelect: (id: string) => void
  onRename: (workspaceId: string, title: string) => void | Promise<void>
  onArchive: (workspaceId: string) => void
  onUnarchive: (workspaceId: string) => void
  onDelete: (workspaceId: string) => void
  isArchived: (workspaceId: string) => boolean
  isWorkspaceLoading: (id: string) => boolean
  getTabsForWorkspace: (workspaceId: string) => Tab[]
  /** Monotonic activation counter lookup for a tab, or undefined when untouched. */
  getTabMru: (tabId: string) => number | undefined
  displayedTabKey: string | null
  /**
   * Tile ids in their top-left-first traversal order for the given
   * workspace. Drives the in-tree leaf ordering so it tracks the live
   * tiling layout. Returns `[]` when no layout is projected yet (the layout
   * bootstrap hasn't landed); the tree then sorts by pinned state, and then by
   * position.
   */
  getTileOrderForWorkspace: (workspaceId: string) => readonly string[]
  onTabClick: (type: TabType, id: string) => void
  tabItemOps?: TabItemOps
  // No `readOnly` prop: this component derives it per workspace from
  // `isArchived` below, so no caller can hand one row a value that disagrees
  // with its own archived state. The prop it used to forward had no caller at
  // all -- a leftover from workspace sharing, when a workspace could be
  // read-only without being archived.
  /**
   * Reactive lookup for worker display info. Forwarded to
   * {@link WorkspaceTabTree} to disambiguate same-name branches that
   * collide across distinct workers or working directories.
   */
  workerInfoFn?: (id: string) => WorkerInfo | null
  isWorkerKnownOnline?: (workerId: string) => boolean
  resolvePendingReason?: (workerId: string) => PendingReason
  pendingActions?: PendingPlaceActions
  /**
   * Whether a worker runs on THIS machine, so the row menu may offer the two
   * actions that open the LOCAL Finder and the LOCAL editor. See
   * `~/lib/workerLocality`.
   */
  isLocalWorkerFn: (workerId: string) => boolean
  /** See `WorkspaceTabTreeProps.isWorkerStreamOnline`. */
  isWorkerStreamOnline: (workerId: string) => boolean
  /** Open a new agent / terminal at one of a workspace's checkouts. */
  startActions?: WorkspaceStartActions
  /** Branch-menu callbacks, unbound. Each branch row binds them to its own ref. */
  branchActions?: BranchRefActions
  repoGitStore: ReturnType<typeof createRepoGitStore>
  /** The box that scrolls this section. Without it, a page load does not scroll to the current tab. */
  scroller?: Accessor<HTMLElement | undefined> | undefined
  /** Whether the tabs and the layout come from the Hub, and not only from the local checkpoint. */
  isSynced?: boolean
}

export const WorkspaceSectionContent: Component<WorkspaceSectionContentProps> = (props) => {
  const pins = useContext(CheckoutPinsContext)
  const hasChildren = (id: string) => props.getTabsForWorkspace(id).length > 0 || !!pins?.forWorkspace(id).length
  /* oxlint-disable solid/reactivity -- stable identifier for createDroppable */
  const droppable = createDroppable(`section-${props.sectionId}`, {
    sectionId: props.sectionId,
  })
  /* oxlint-enable solid/reactivity */

  // ---------------------------------------------------------------------------
  // Stable ID-based iteration for workspace items.
  //
  // Workspace objects may be new references on every reactive update.  By
  // iterating over workspace ID strings (which are value-stable), the <For>
  // callbacks persist across updates and createSortable is called only once per
  // workspace — preventing orphaned DnD primitives and "nonexistent
  // transformer" warnings.
  // ---------------------------------------------------------------------------

  // Which rows are expanded is APP state, not this instance's: one sidebar
  // can contain Workspaces while the other contains Archived.
  // `~/components/workspace/expandedWorkspaces` owns the signal and the
  // IndexedDB write for all of them -- a per-instance signal wrote the
  // whole set back with no merge and erased every other instance's rows.

  // The active workspace when it has a tab or a pin, and null otherwise. A memo, so the
  // effect below runs only when this VALUE changes: another workspace becomes
  // active, or the active one gains its first child. `getTabsForWorkspace` reads
  // one tab projection for every workspace, and it returns a new list whenever
  // any tab changes -- an agent that reports its startup, a title, a git
  // state. An effect that read the list directly expanded the active row again
  // on each such change, and so undid the user's own collapse ("Collapse All",
  // the chevron) a moment after it.
  const activeWorkspaceWithChildren = createMemo((): string | null => {
    const activeId = props.activeWorkspaceId
    if (!activeId)
      return null
    return hasChildren(activeId)
      ? activeId
      : null
  })

  // Expand on the first child or a switch to a workspace with children.
  createEffect(() => {
    const activeId = activeWorkspaceWithChildren()
    if (activeId)
      setWorkspacesExpanded([activeId], true)
  })

  const [listEl, setListEl] = createSignal<HTMLElement>()
  const workspaceRows = new Map<string, Accessor<HTMLElement | undefined>>()
  const currentRow = () => {
    const id = props.activeWorkspaceId
    const row = id
      ? workspaceRows.get(id)?.()
      : undefined
    if (!id || !row || !isWorkspaceExpanded(id))
      return row
    // A collapsed group hides its tabs, and its own row then contains the current one.
    return row.nextElementSibling?.querySelector<HTMLElement>('[data-tab-key][aria-current="true"], [data-contains-current]')
      ?? row
  }
  // A Worker that still connects has not reported the folders of its tabs, so
  // these rows can still move to another group. An offline Worker reports none.
  const rowsLoading = (id: string) =>
    props.getTabsForWorkspace(id).some(tab => tab.workerId
      && isPendingCandidateTab(tab)
      && props.resolvePendingReason?.(tab.workerId) === 'loading')
    || pins?.forWorkspace(id).some(pin => pin.state === 'loading')
  revealCurrentTabOnLoad({
    scroller: () => props.scroller?.(),
    list: listEl,
    currentRow,
    currentTabKey: () => props.displayedTabKey,
    loaded: () => (props.isSynced ?? true)
      && props.activeWorkspaceId !== null
      && !props.workspaces.some(w => isWorkspaceExpanded(w.id) && rowsLoading(w.id)),
  })

  const largeSection = createMemo(() => {
    let count = 0
    for (const workspace of props.workspaces) {
      count += props.getTabsForWorkspace(workspace.id).length + (pins?.forWorkspace(workspace.id).length ?? 0)
      if (count > ROW_WINDOW_THRESHOLD)
        return true
    }
    return false
  })

  const workspaceIds = createStableKeys(() => props.workspaces, w => w.id)
  // A tree can keep its index while taller siblings move above it.
  // Measure all offsets after the keyed rows move, even without a resize.
  createEffect(on(workspaceIds, () => {
    const scroller = props.scroller?.()
    if (scroller)
      measureRowWindows(scroller)
  }, { defer: true }))

  const workspaceById = createMemo(() => {
    const map = new Map<string, Workspace>()
    for (const w of props.workspaces) map.set(w.id, w)
    return map
  })

  revealSidebarTab({
    scroller: () => props.scroller?.(),
    list: listEl,
    request: () => props.tabItemOps?.sidebarTabReveal,
    onHandled: revision => props.tabItemOps?.onSidebarTabRevealHandled?.(revision),
    hasWorkspace: id => workspaceById().has(id),
    currentRow,
    isCurrent: req => props.activeWorkspaceId === req.workspaceId && props.displayedTabKey === req.tabKey,
    placement: (req) => {
      const tab = props.getTabsForWorkspace(req.workspaceId).find(t => tabKey(t) === req.tabKey)
      if (!tab)
        return { key: '', settling: false }
      return {
        key: tabBuildKey(tab, props.repoGitStore),
        settling: isTabPlacementSettling(tab, props.repoGitStore, props.resolvePendingReason, req.expectedWorktreeBranch),
      }
    },
  })

  const renameSession = createInlineRenameSession<Workspace>({
    keyOf: workspace => workspace.id,
    labelOf: workspace => workspace.title || 'Untitled',
    lookup: id => workspaceById().get(id),
    canRename: workspace => !props.isArchived(workspace.id),
    onCommit: (workspace, nextTitle) => {
      void props.onRename(workspace.id, nextTitle)
    },
    registerEditing: isEditing => props.tabItemOps?.registerEditing?.(isEditing),
  })

  const tapController = createTabTapController()
  onCleanup(() => tapController.dispose())
  createEffect(on(() => Boolean(props.tabItemOps?.mobileDrawerOpen), (open, prevOpen) => {
    if (prevOpen && !open)
      renameSession.cancelEdit()
  }))

  /**
   * Whether this section's rows may be dragged to a new position within it.
   *
   * False while a non-manual sort or a live filter makes the view order differ
   * from the model order -- the state in which "insert here" has no meaning.
   * See `canReorderWithin`.
   */
  const canReorder = () => canReorderWithinSection(props.sectionId)

  return (
    // An EMPTY id list is what suppresses the reorder, and it is enough: with
    // no id registered, `initialIndex()` and `currentIndex()` are both -1, so
    // every sortable reports the identity transform and no row shifts to open a
    // gap. The rows stay SORTABLE either way.
    //
    // Swapping each row to a plain draggable instead looked equivalent and was
    // not. `createSortable` registers a droppable under the same id, and that
    // droppable is the only thing `handleWorkspaceDragEnd` can resolve a ROW
    // target from -- so dropping a workspace onto a row of another section fell
    // through to the nearest section BODY centre, which for sections of unequal
    // height is not always the section the user aimed at.
    <SortableProvider ids={canReorder()
      ? props.workspaces.map(w => `ws-${w.id}`)
      : []}
    >
      <div
        ref={(el) => {
          setListEl(el)
          droppable(el)
        }}
        class={styles.sectionItems}
        classList={{
          [styles.sectionHeaderDropTarget]: droppable.isActiveDroppable,
        }}
      >
        {/* In the section BODY, not in the header menu's popover: that keeps
            the menu a plain `menu` (a `div` popover would force a per-item
            close) and leaves the box usable while the menu is shut. */}
        <Show when={isSectionFilterShown(props.sectionId)}>
          <div class={styles.filterRow}>
            <input
              type="text"
              class={styles.filterInput}
              aria-label={`Filter ${props.sectionName}`}
              data-testid={`workspace-filter-${props.sectionId}`}
              placeholder="Filter workspaces"
              value={sectionFilterQuery(props.sectionId) ?? ''}
              onInput={e => setSectionFilterQuery(props.sectionId, e.currentTarget.value)}
              onKeyDown={(e) => {
                // Escape closes the box rather than reaching the sidebar, which
                // would leave a narrowed list with no visible reason for it.
                if (e.key === 'Escape') {
                  e.stopPropagation()
                  toggleSectionFilter(props.sectionId)
                }
              }}
              ref={(el) => {
                requestAnimationFrame(() => el.focus())
              }}
            />
          </div>
        </Show>
        <Show
          when={props.workspaces.length > 0}
          fallback={(
            <div class={styles.emptySection}>
              {isSectionFilterShown(props.sectionId) && (sectionFilterQuery(props.sectionId) ?? '') !== ''
                ? 'No matching workspaces'
                : 'No workspaces'}
            </div>
          )}
        >
          <For each={workspaceIds()}>
            {(id) => {
              const workspace = () => workspaceById().get(id)!

              // The sidebar belongs to every workspace. Only drop targets inside
              // a workspace layer carry workspaceId for the visibility check.
              const dragRow = createGuardedSortableRow(`ws-${id}`, { sectionId: props.sectionId }, 'y')
              const wsDroppable = createDroppable(`${WORKSPACE_DROP_PREFIX}${id}`)
              const isActive = () => id === props.activeWorkspaceId
              const isRenaming = () => renameSession.editingKey() === id
              const isLoading = () => props.isWorkspaceLoading(id)
              const title = () => workspace().title || 'Untitled'
              const tabs = () => props.getTabsForWorkspace(id)
              const stats = createMemo(() => sumDiffStatsFromTabs(tabs(), props.repoGitStore))

              // Track whether the item was dragged so we can suppress the click
              // that fires on mouseup after a drag-and-drop operation.
              let wasDragging = false
              createEffect(() => {
                if (dragRow.isActiveDraggable)
                  wasDragging = true
              })

              // The row element, for the right-click / long-press menu below.
              const [rowEl, setRowEl] = createContextMenuAnchor()
              workspaceRows.set(id, rowEl)
              onCleanup(() => workspaceRows.delete(id))
              const expandable = () => hasChildren(id)
              const expanded = () => expandable() && isWorkspaceExpanded(id)
              createEffect(on(() => props.tabItemOps?.sidebarFocusRequest, (request) => {
                if (request?.workspaceId === id && !request.tabKey)
                  revealWorkspaceRow(rowEl, request.focus, props.tabItemOps?.onSidebarRevealHandled)
              }))
              // Restore focus before a collapsed workspace drops its tree.
              createComputed(on(expanded, (open) => {
                const row = rowEl()
                if (!open && row?.nextElementSibling?.contains(document.activeElement))
                  row.querySelector<HTMLElement>('[aria-expanded]')?.focus()
              }))
              const tabCount = () => tabs().length || undefined
              const tabSummary = createMemo(() => {
                const count = tabCount()
                if (count)
                  return String(count)
                if (!pins?.known(id))
                  return undefined
                return expandable()
                  ? 'No tabs'
                  : 'Empty'
              })
              const navigate = (e: KeyboardEvent) => {
                if (e.key === 'F2') {
                  renameSession.startEditing(workspace(), { focusSync: true })
                }
                else if (e.key === ' ' && expandable()) {
                  if (!e.repeat)
                    toggleWorkspaceExpanded(id)
                }
                else if (e.shiftKey && e.key === 'F10') {
                  rowEl()?.querySelector<HTMLElement>('[data-testid="workspace-row-menu-trigger"]')?.click()
                }
                else if (isTreeArrow(e) && e.key === 'ArrowRight' && expandable()) {
                  if (expanded())
                    rowEl()?.nextElementSibling?.querySelector<HTMLElement>('[tabindex="0"],button')?.focus()
                  else
                    setWorkspacesExpanded([id], true)
                }
                else if (isTreeArrow(e) && e.key === 'ArrowLeft' && expanded()) {
                  setWorkspacesExpanded([id], false)
                }
                else {
                  return
                }
                e.preventDefault()
                e.stopPropagation()
              }

              // Mouse-only activation on the row body; the grip carries the
              // raw handlers, so touch drags start there and nowhere else.
              attachDragActivators(() => rowEl(), dragRow.bodyActivators, { touch: 'block' })

              const tapHandlers = bindTabRowTapHandlers(tapController, {
                key: () => id,
                canRename: () => renameSession.canRename(workspace()),
                shouldSuppressClick: () => {
                  if (!wasDragging)
                    return false
                  wasDragging = false
                  return true
                },
                activate: () => props.onSelect(id),
                onDoubleTap: () => renameSession.startEditing(workspace(), { focusSync: true }),
              })

              return (
                <>
                  <div
                    ref={(el: HTMLElement) => {
                      setRowEl(el)
                      // Node registration only — activation lives on the
                      // guarded body and the grip, not the whole row.
                      dragRow.ref(el)
                      applyDirective(wsDroppable, el)
                    }}
                    class={styles.item}
                    classList={{
                      [styles.itemActive]: isActive(),
                      [styles.itemDragging]: dragRow.isActiveDraggable,
                      [styles.itemDropTarget]: wsDroppable.isActiveDroppable,
                    }}
                    style={dragRow.style()}
                    {...tapHandlers}
                    data-testid={`workspace-item-${id}`}
                    // Which workspace is active is no longer in the URL, so this
                    // row is the only place it is observable from outside. E2E
                    // asserts a switch landed on it; the styling still comes
                    // from `itemActive` above.
                    data-active={isActive()
                      ? 'true'
                      : 'false'}
                    // A small tree stays mounted through the collapse animation.
                    data-expanded={expanded()
                      ? 'true'
                      : 'false'}
                  >
                    <Show when={expandable()} fallback={<span class={styles.disclosureSpace} />}>
                      <button
                        type="button"
                        class={styles.disclosure}
                        aria-label={`Toggle ${title()}`}
                        aria-expanded={expanded()}
                        data-testid={`workspace-chevron-${id}`}
                        onKeyDown={navigate}
                        onClick={(e) => {
                          e.stopPropagation()
                          toggleWorkspaceExpanded(id)
                        }}
                      >
                        <ChevronRight
                          size={14}
                          class={`${shared.chevron} ${expanded()
                            ? shared.chevronExpanded
                            : ''}`}
                        />
                      </button>
                    </Show>
                    <Show
                      when={!isRenaming()}
                      fallback={(
                        <InlineRenameInput
                          session={renameSession}
                          item={workspace()}
                          class={styles.itemRenameInput}
                        />
                      )}
                    >
                      <Tooltip content={<LabelWithDiffStats label={title()} stats={stats()} />} showWhen="clipped">
                        <button
                          type="button"
                          data-drag-row-body=""
                          onKeyDown={navigate}
                          aria-current={isActive()
                            ? 'page'
                            : undefined}
                          class={styles.itemLabel}
                        >
                          {/* The E2E suite clicks here to select the workspace. A long title makes the row wider than
                              the sidebar, and the center of such a row lies under the three-dot trigger, which
                              stays pinned to the visible edge. */}
                          <span class={styles.itemTitle} data-testid="workspace-title">{title()}</span>
                          <Show when={isActive()}>
                            <Check class={styles.currentCheck} size={14} aria-hidden="true" data-testid="workspace-current" />
                          </Show>
                          <DiffStatsBadge stats={stats()} />
                        </button>
                      </Tooltip>
                    </Show>
                    <RolledUpNotificationDot
                      folded={() => !isWorkspaceExpanded(id)}
                      tabs={tabs}
                    />
                    <Show when={pins?.pendingAddition(id)}>
                      <span class={styles.itemHint} role="status">Pin pending</span>
                    </Show>
                    <For each={pins?.retryablePinEdits().filter(edit => edit.workspaceId === id)}>
                      {edit => (
                        <button
                          type="button"
                          class={`outline ${styles.retryPinButton}`}
                          disabled={props.isArchived(id)}
                          onClick={(e) => {
                            e.stopPropagation()
                            if (!pins)
                              return
                            const accountCurrent = pins.captureAccount()
                            void pins.retryPinEdit(edit.idempotencyKey).then((outcome) => {
                              if (accountCurrent() && outcome.kind !== 'committed')
                                showWarnToast('The Hub did not confirm this pin change.')
                            })
                          }}
                        >
                          Retry Pin Change
                        </button>
                      )}
                    </For>
                    <DragHandle activators={dragRow.gripActivators} testId="workspace-drag-handle" />

                    <Show when={tabSummary() || isLoading()}>
                      <div class={styles.trailingMeta}>
                        <Show when={tabSummary()}>
                          {summary => (
                            <span
                              class={styles.itemHint}
                              classList={{ 'badge compact': !!tabCount() }}
                              data-variant={tabCount()
                                ? 'secondary'
                                : undefined}
                              data-tab-count={tabCount()}
                            >
                              {summary()}
                            </span>
                          )}
                        </Show>
                        <Show when={isLoading()}>
                          <Spinner size="xs" />
                        </Show>
                      </div>
                    </Show>
                    <Show when={!isLoading() && !isRenaming()}>
                      <div class={sidebarActions}>
                        <WorkspaceContextMenu
                          contextMenuFor={rowEl}
                          workspaceId={id}
                          workspaceTitle={title()}
                          sectionName={props.sectionName}
                          isArchived={props.isArchived(id)}
                          getTabs={tabs}
                          getTabMru={props.getTabMru}
                          repoGitStore={props.repoGitStore}
                          {...(props.workerInfoFn !== undefined
                            ? { workerInfoFn: props.workerInfoFn }
                            : {})}
                          {...(props.isWorkerKnownOnline !== undefined
                            ? { isWorkerOnline: props.isWorkerKnownOnline }
                            : {})}
                          {...(props.resolvePendingReason !== undefined
                            ? { resolvePendingReason: props.resolvePendingReason }
                            : {})}
                          isLocalWorkerFn={props.isLocalWorkerFn}
                          {...(props.startActions !== undefined
                            ? { startActions: props.startActions }
                            : {})}
                          onRename={() => renameSession.startEditing(workspace())}
                          onArchive={() => props.onArchive(id)}
                          onUnarchive={() => props.onUnarchive(id)}
                          onDelete={() => props.onDelete(id)}
                        />
                      </div>
                    </Show>
                  </div>
                  <div
                    onKeyDown={(e) => {
                      if (isTreeArrow(e) && e.key === 'ArrowLeft' && e.target instanceof HTMLElement && e.target.matches('[data-disclosure], [data-place]')) {
                        e.preventDefault()
                        rowEl()?.querySelector<HTMLElement>('[data-testid="workspace-title"]')?.closest('button')?.focus()
                      }
                    }}
                    class={`${shared.childrenWrapper} ${expanded()
                      ? shared.childrenWrapperExpanded
                      : ''}`}
                    data-testid={`workspace-children-${id}`}
                  >
                    <div class={shared.childrenInner}>
                      <Show when={expanded() || !largeSection()}>
                        <WorkspaceTabTree
                          tabs={tabs()}
                          scroller={props.scroller}
                          largeSection={largeSection()}
                          tileOrder={props.getTileOrderForWorkspace(id)}
                          activeTabKey={isActive() && expanded()
                            ? props.displayedTabKey
                            : null}
                          onTabClick={(type, tabId) => {
                            // Batch selection and cross-workspace switch under one outer
                            // trace so reactive subscribers reconcile once and inner traces
                            // do not report `batchEnd` before the outer batch flushes.
                            const onTabClick = props.onTabClick
                            const onSelect = props.onSelect
                            const switchWorkspace = id !== props.activeWorkspaceId
                            runTabSwitchTrace('reveal', tabId, () => {
                              onTabClick(type, tabId)
                              if (switchWorkspace)
                                onSelect(id)
                            })
                          }}
                          {...(props.tabItemOps !== undefined
                            ? { tabItemOps: props.tabItemOps }
                            : {})}
                          // Per WORKSPACE, not per sidebar: this section lists
                          // several, and only some of them are archived. The tab
                          // bar derives its own copy the same way, from
                          // `isActiveWorkspaceArchived`, and these are the same
                          // tabs it renders.
                          archived={props.isArchived(id)}
                          workspaceId={id}
                          {...(props.workerInfoFn !== undefined
                            ? { workerInfoFn: props.workerInfoFn }
                            : {})}
                          {...(props.isWorkerKnownOnline !== undefined
                            ? { isWorkerKnownOnline: props.isWorkerKnownOnline }
                            : {})}
                          {...(props.resolvePendingReason !== undefined
                            ? { resolvePendingReason: props.resolvePendingReason }
                            : {})}
                          {...(props.pendingActions !== undefined
                            ? { pendingActions: props.pendingActions }
                            : {})}
                          isLocalWorkerFn={props.isLocalWorkerFn}
                          isWorkerStreamOnline={props.isWorkerStreamOnline}
                          {...(props.branchActions !== undefined
                            ? { branchActions: props.branchActions }
                            : {})}
                          {...(props.startActions !== undefined
                            ? { startActions: props.startActions }
                            : {})}
                          repoGitStore={props.repoGitStore}
                        />
                      </Show>
                    </div>
                  </div>
                </>
              )
            }}
          </For>
        </Show>
      </div>
    </SortableProvider>
  )
}
