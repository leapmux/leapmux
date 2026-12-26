import type { Accessor, Component } from 'solid-js'
import type { BranchRefActions } from './branchActions'
import type { PlaceActions } from './placeMenus'
import type { ReviewDebt, ReviewDebtActions } from './reviewDebt'
import type { WorkspaceGroupKey, WorkspaceRowDragData } from './workspaceGroups'
import type { WorkspaceRepositories } from './workspaceRepositories'
import type { WorkspaceStartActions } from './workspaceStartActions'
import type { PendingPlaceActions } from './WorkspaceTabTree'
import type { CheckoutPlace, PendingReason } from './workspaceTabTree.model'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { WorkspaceTitleFn } from '~/lib/workspaceSort'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab, TabItemOps } from '~/stores/tab.types'

import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createDroppable, SortableProvider, useDragDropContext } from '@thisbeyond/solid-dnd'
import Box from 'lucide-solid/icons/box'
import Check from 'lucide-solid/icons/check'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Pin from 'lucide-solid/icons/pin'
import Plus from 'lucide-solid/icons/plus'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, useContext } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { DragHandle } from '~/components/common/DragHandle'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { WORKSPACE_DROP_PREFIX } from '~/components/shell/sectionDragUtils'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { UNAVAILABLE_TITLE_LABEL, workspaceTitleText } from '~/lib/workspaceTitle'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { srOnly } from '~/styles/shared.css'
import { DiffStatsBadge, LabelWithDiffStats } from '../tree/gitStatusUtils'
import * as shared from '../tree/sharedTree.css'
import { sidebarActions, sidebarActionsCluster } from '../tree/sidebarActions.css'
import { isWorkspaceExpanded, setWorkspacesExpanded, toggleWorkspaceExpanded } from './expandedWorkspaces'
import { createListInUse } from './listInUse'
import { newTabHere, NewTabHereButton, PlaceActionsContext } from './placeMenus'
import { revealCurrentTabOnLoad } from './revealCurrentTabOnLoad'
import { revealWorkspaceRow } from './revealWorkspaceRow'
import { REVIEW_DEBT_WORKSPACES } from './reviewDebt'
import { ReviewDebtNotice } from './ReviewDebtNotice'
import { TitlePlaceholder } from './TitlePlaceholder'
import { WorkspaceContextMenu } from './WorkspaceContextMenu'
import { groupWorkspaces } from './workspaceGroups'
import { workspaceLabel } from './workspaceLabel'
import * as styles from './workspaceList.css'
import {
  canReorderWithinSection,
  isSectionFilterShown,
  sectionFilterQuery,
  setSectionFilterQuery,
  toggleSectionFilter,
} from './workspaceListState'
import { isWorkspaceGroupCollapsed, setWorkspaceGroupCollapsed } from './workspaceRepositories'
import { CheckoutTooltipRows, isTreeArrow, RolledUpNotificationDot, WorkspaceTabTree } from './WorkspaceTabTree'
import { childDisclosure } from './workspaceTabTree.css'
import { checkoutPlaceStats, isPendingCandidateTab, mergedPlace, sumDiffStatsFromTabs, workspacePlaceText } from './workspaceTabTree.model'
import { createWorkspaceTree } from './workspaceTree'

/** solid-dnd directives are callable but typed as objects; this wraps the unsafe cast. */
function applyDirective(directive: { ref: unknown }, el: HTMLElement) {
  (directive as unknown as (el: HTMLElement) => void)(el)
}

export interface NewWorkspaceActions {
  onNewScratch: () => void
  onNewWorkspace: () => void
}

export interface WorkspaceSectionContentProps {
  workspaces: readonly Workspace[]
  /** The list still loads, so an empty one says nothing yet. */
  rowsLoading?: boolean | undefined
  titleOf: WorkspaceTitleFn
  /** Why nobody can rename a workspace now, or undefined when the user can. */
  renameBlockedReason?: ((workspace: Workspace) => string | undefined) | undefined
  sectionId: string
  /** The section's display name, for each row menu's info block. */
  sectionName: string
  activeWorkspaceId: string | null
  onSelect: (id: string) => void
  onRename: (workspace: Workspace) => void
  onArchive: (workspaceId: string) => void
  onUnarchive: (workspaceId: string) => void
  onDelete: (workspaceId: string) => void
  onSetPinned: (workspaceId: string, pinned: boolean) => void
  /** What the buttons beside **In Progress** do. Absent in the archive, which has no groups. */
  newWorkspaceActions?: NewWorkspaceActions | undefined
  /** Shows a notice below the header of **In Progress**, when it is large enough. */
  reviewDebt?: ReviewDebt | undefined
  reviewDebtActions?: ReviewDebtActions | undefined
  isArchived: (workspaceId: string) => boolean
  renamingWorkspaceId: string | null
  renameValue: string
  onRenameInput: (value: string) => void
  onRenameCommit: () => void
  onRenameCancel: () => void
  isWorkspaceLoading: (id: string) => boolean
  getTabsForWorkspace: (workspaceId: string) => Tab[]
  displayedTabKey: string | null
  /**
   * Tile ids in their top-left-first traversal order for the given
   * workspace. Drives the in-tree leaf ordering so it tracks the live
   * tiling layout. Returns `[]` when no layout is projected yet (the CRDT
   * bootstrap hasn't landed); the tree falls back to position-only order in
   * that case.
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
  /** What a checkout beside other places of its workspace can do with all of its tabs. */
  checkoutTabActions?: {
    onMoveToNewWorkspace: (workspaceId: string, place: CheckoutPlace) => void
    onArchiveTabs: (workspaceId: string, place: CheckoutPlace) => void
  } | undefined
  /** Branch-menu callbacks, unbound. Each branch row binds them to its own ref. */
  branchActions?: BranchRefActions
  repoGitStore: ReturnType<typeof createRepoGitStore>
  /** The box that scrolls this section. Without it, a page load does not scroll to the current tab. */
  scroller?: Accessor<HTMLElement | undefined> | undefined
  /** Whether the tabs and the layout come from the Hub, and not only from the local checkpoint. */
  isSynced?: boolean
  /** Whether the first entries of Needs Attention are there, which stand above the list and push it down. */
  attentionSettled?: (() => boolean) | undefined
  /** The repositories of the workspaces, for the groups of **In Progress**. */
  repositories?: WorkspaceRepositories | undefined
}

const GROUP_ROW = 'group:'
const NO_GROUPS: ReadonlyMap<string, WorkspaceGroupKey> = new Map()

/** The group of a header row, or undefined for a row that is the ID of a workspace. */
function groupOfRow(row: string): WorkspaceGroupKey | undefined {
  return row.startsWith(GROUP_ROW)
    ? row.slice(GROUP_ROW.length) as WorkspaceGroupKey
    : undefined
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

  // Only the section of the active workspaces has groups, and only it passes the actions.
  const isPinned = (w: Workspace) => w.pinned && props.newWorkspaceActions !== undefined
  const pinnedIds = () => props.workspaces.filter(isPinned).map(w => w.id)
  const otherIds = () => props.workspaces.filter(w => !isPinned(w)).map(w => w.id)

  const [listEl, setListEl] = createSignal<HTMLElement>()
  const dragState = useDragDropContext()?.[0]
  const inUse = createListInUse(listEl, () => (props.renamingWorkspaceId !== null && otherIds().includes(props.renamingWorkspaceId)) || dragState?.active.draggable != null)

  const repositories = () => props.newWorkspaceActions !== undefined && props.repositories?.enabled()
    ? props.repositories
    : undefined
  /** The group of each row. No row moves to another group below the pointer of the user. */
  const groupOfWorkspace = createMemo<ReadonlyMap<string, WorkspaceGroupKey>>((shown) => {
    const source = repositories()
    if (!source)
      return NO_GROUPS
    const held = inUse()
    const next = new Map(otherIds().map(id => [id, (held && shown.get(id)) || source.groupOf(id)]))
    return next.size === shown.size && [...next].every(([id, key]) => shown.get(id) === key)
      ? shown
      : next
  }, NO_GROUPS)
  const groups = createMemo(() => {
    const source = repositories()
    const byId = groupOfWorkspace()
    return source
      ? groupWorkspaces(otherIds().filter(id => byId.has(id)), id => byId.get(id)!, source.nameOf)
      : []
  })
  /** A filter shows each hit, so it opens every group that has one. */
  const filtering = () => (sectionFilterQuery(props.sectionId) ?? '').trim() !== ''
  const isGroupOpen = (key: WorkspaceGroupKey) => filtering() || !isWorkspaceGroupCollapsed(key)
  const groupRowsOf = (id: string) => {
    const key = groupOfWorkspace().get(id)
    return groups().find(group => group.key === key)?.workspaceIds
  }
  /** The headers and the workspaces below **In Progress**, as one list, so that a move to another group mounts no row again. */
  const rows = createMemo(() => repositories()
    ? groups().flatMap(group => [
        `${GROUP_ROW}${group.key}`,
        ...(isGroupOpen(group.key) ? group.workspaceIds : []),
      ])
    : otherIds())
  const groupHeaders = new Map<WorkspaceGroupKey, HTMLElement>()

  // The user looks at the current workspace, so it does not disappear in a closed group.
  createEffect(on(() => {
    const id = props.activeWorkspaceId
    const key = id === null ? undefined : groupOfWorkspace().get(id)
    return key === undefined ? undefined : { id, key }
  }, (now, before) => {
    if (now && before?.id === now.id && before.key !== now.key && before.key !== 'unknown')
      setWorkspaceGroupCollapsed(now.key, false)
  }))
  // **Locate** and a jump to a tab. It runs before the row mounts, and the row then shows itself.
  createEffect(on(() => props.tabItemOps?.sidebarFocusRequest, (request) => {
    const key = request && groupOfWorkspace().get(request.workspaceId)
    if (key)
      setWorkspaceGroupCollapsed(key, false)
  }))

  const workspaceRows = new Map<string, Accessor<HTMLElement | undefined>>()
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
    currentRow: () => {
      const id = props.activeWorkspaceId
      const group = id
        ? groupOfWorkspace().get(id)
        : undefined
      if (group && !isGroupOpen(group))
        return groupHeaders.get(group)
      const row = id
        ? workspaceRows.get(id)?.()
        : undefined
      if (!id || !row || !isWorkspaceExpanded(id))
        return row
      // A collapsed group hides its tabs, and its own row then contains the current one.
      return row.nextElementSibling?.querySelector<HTMLElement>('[data-tab-key][aria-current="true"], [data-contains-current]')
        ?? row
    },
    currentTabKey: () => props.displayedTabKey,
    loaded: () => (props.isSynced ?? true)
      && (props.attentionSettled?.() ?? true)
      && props.activeWorkspaceId !== null
      && !props.workspaces.some(w => isWorkspaceExpanded(w.id) && rowsLoading(w.id)),
  })

  const workspaceById = createMemo(() => {
    const map = new Map<string, Workspace>()
    for (const w of props.workspaces) map.set(w.id, w)
    return map
  })

  /**
   * Whether this section's rows may be dragged to a new position within it.
   *
   * False while a non-manual sort or a live filter makes the view order differ
   * from the model order -- the state in which "insert here" has no meaning.
   * See `canReorderWithin`.
   */
  const canReorder = () => canReorderWithinSection(props.sectionId)
  /** Give the focus to the row of the active workspace, or to the first row. */
  const focusCurrentRow = () => {
    const titles = [...listEl()?.querySelectorAll<HTMLElement>('[data-testid="workspace-title"]') ?? []]
    const current = titles.find(title => title.closest('[data-active="true"]')) ?? titles[0]
    current?.closest('button')?.focus()
  }

  /** `grouped` says whether the row stands below the header of a repository. A pinned row does not. */
  const renderRow = (id: string, grouped: () => boolean = () => false) => {
    const workspace = () => workspaceById().get(id)!

    const dragRow = createGuardedSortableRow(`ws-${id}`, {
      sectionId: props.sectionId,
      workspaceId: id,
      groupRows: () => groupRowsOf(id),
    } satisfies WorkspaceRowDragData, 'y')
    const wsDroppable = createDroppable(`${WORKSPACE_DROP_PREFIX}${id}`)
    const isActive = () => id === props.activeWorkspaceId
    const isRenaming = () => props.renamingWorkspaceId === id
    const isLoading = () => props.isWorkspaceLoading(id)
    const title = createMemo(() => props.titleOf(workspace()))
    const unavailable = () => title().kind === 'unavailable'
    const tabs = () => props.getTabsForWorkspace(id)
    const label = () => workspaceLabel(title(), tabs)
    const tree = createWorkspaceTree({
      workspaceId: id,
      repoGitStore: props.repoGitStore,
      get tabs() { return tabs() },
      get tileOrder() { return props.getTileOrderForWorkspace(id) },
      get workerInfoFn() { return props.workerInfoFn },
      get isWorkerKnownOnline() { return props.isWorkerKnownOnline },
      get resolvePendingReason() { return props.resolvePendingReason },
    })
    // The only place of the workspace, which shares the row of the workspace.
    const merged = createMemo(() => mergedPlace(tree()))
    const mergedCheckout = () => {
      const place = merged()
      return place?.kind === 'checkout'
        ? place
        : undefined
    }
    // The tabs of a merged checkout can have child tabs in other checkouts, so the sum over the
    // tabs counts more than the place.
    const stats = createMemo(() => {
      const checkout = mergedCheckout()
      return checkout && tabs().length === 0
        ? checkoutPlaceStats(checkout, props.repoGitStore)
        : sumDiffStatsFromTabs(tabs(), props.repoGitStore)
    })
    const placeText = () => workspacePlaceText(tree(), workspaceTitleText(title()))
    const mergedFolderPath = () => {
      const place = merged()
      return place && place.kind !== 'checkout'
        ? place.dir
        : undefined
    }
    const placeActions: PlaceActions = {
      workspaceId: () => id,
      archived: () => props.isArchived(id),
      tabs,
      repoGitStore: props.repoGitStore,
      isLocalWorker: workerId => props.isLocalWorkerFn(workerId),
      get isWorkerKnownOnline() { return props.isWorkerKnownOnline },
      get branchActions() { return props.branchActions },
      get startActions() { return props.startActions },
      checkoutTabActions: (place) => {
        const actions = props.checkoutTabActions
        if (!actions || tree().places.length < 2 || place.nodes.length === 0)
          return undefined
        return {
          onMoveToNewWorkspace: () => actions.onMoveToNewWorkspace(id, place),
          onArchiveTabs: () => actions.onArchiveTabs(id, place),
        }
      },
    }

    const startHere = () => {
      const place = merged()
      return place && newTabHere(placeActions, place)
    }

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
    const expandable = () => {
      const place = merged()
      return place
        ? place.nodes.length > 0
        : hasChildren(id)
    }
    const expanded = () => expandable() && isWorkspaceExpanded(id)
    createEffect(on(() => props.tabItemOps?.sidebarFocusRequest, (request) => {
      if (request?.workspaceId === id && !request.tabKey)
        revealWorkspaceRow(rowEl, request.focus, props.tabItemOps?.onSidebarRevealHandled)
    }))
    createEffect(on(expanded, (open) => {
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
      return hasChildren(id)
        ? 'No tabs'
        : 'Empty'
    })
    const navigate = (e: KeyboardEvent) => {
      if (e.key === 'F2') {
        props.onRename(workspace())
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
      else if (isTreeArrow(e) && e.key === 'ArrowLeft' && groupOfWorkspace().has(id)) {
        groupHeaders.get(groupOfWorkspace().get(id)!)?.querySelector('button')?.focus()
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

    return (
      <PlaceActionsContext.Provider value={placeActions}>
        <div
          ref={(el: HTMLElement) => {
            setRowEl(el)
            // Node registration only — activation lives on the
            // guarded body and the grip, not the whole row.
            dragRow.ref(el)
            applyDirective(wsDroppable, el)
          }}
          data-place-kind={merged()?.kind}
          class={styles.workspaceItem}
          classList={{
            [styles.itemActive]: isActive(),
            [styles.itemDragging]: dragRow.isActiveDraggable,
            [styles.itemDropTarget]: wsDroppable.isActiveDroppable,
          }}
          style={dragRow.style()}
          onClick={() => {
            if (wasDragging) {
              wasDragging = false
              return
            }
            props.onSelect(id)
          }}
          onDblClick={() => props.onRename(workspace())}
          data-testid={`workspace-item-${id}`}
          // Which workspace is active is no longer in the URL, so this
          // row is the only place it is observable from outside. E2E
          // asserts a switch landed on it; the styling still comes
          // from `itemActive` above.
          data-active={isActive()
            ? 'true'
            : 'false'}
          // Collapsing only sets `visibility: hidden` on the children
          // wrapper, so the leaves stay in the DOM and counting them
          // cannot tell expanded from collapsed. Expose the bit.
          data-expanded={expanded()
            ? 'true'
            : 'false'}
        >
          <Show when={expandable()}>
            <button
              type="button"
              class={childDisclosure}
              aria-label={`Toggle ${label()}`}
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
              <input
                class={styles.itemRenameInput}
                value={props.renameValue}
                onInput={e => props.onRenameInput(e.currentTarget.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    props.onRenameCommit()
                  }
                  if (e.key === 'Escape')
                    props.onRenameCancel()
                }}
                onBlur={() => props.onRenameCommit()}
                onClick={e => e.stopPropagation()}
                ref={(el) => {
                  requestAnimationFrame(() => {
                    el.focus()
                    el.select()
                  })
                }}
              />
            )}
          >
            <Tooltip
              content={(
                <>
                  <Show when={unavailable()} fallback={<LabelWithDiffStats label={label()} stats={stats()} />}>
                    <div>Your machines keep this title. Start one of them.</div>
                    <Show when={workspace().createdAt}>
                      {createdAt => <div>{`Created ${formatLocalDateTime(timestampDate(createdAt()))}`}</div>}
                    </Show>
                  </Show>
                  <Show when={mergedCheckout()} fallback={mergedFolderPath()}>
                    {checkout => <CheckoutTooltipRows checkout={checkout()} stats={stats()} hideBranch={placeText() === undefined} />}
                  </Show>
                </>
              )}
              showWhen={merged() || unavailable()
                ? 'always'
                : 'clipped'}
            >
              <button
                type="button"
                data-drag-row-body=""
                onKeyDown={navigate}
                aria-current={isActive()
                  ? 'page'
                  : undefined}
                class={styles.itemLabel}
              >
                <Show when={isPinned(workspace())}>
                  <Pin class={styles.pinnedIcon} size={14} aria-label="Pinned" data-testid="workspace-pinned" />
                </Show>
                {/* The E2E suite clicks here to select the workspace. A long title makes the row wider than
                    the sidebar, and the center of such a row lies under the three-dot trigger, which
                    stays pinned to the visible edge. */}
                <Show when={unavailable()}>
                  <span class={srOnly}>{`${UNAVAILABLE_TITLE_LABEL}: `}</span>
                </Show>
                <span class={styles.titleAndPlace}>
                  <span
                    class={styles.itemTitle}
                    classList={{ [styles.unavailableTitle]: unavailable() }}
                    data-testid="workspace-title"
                  >
                    <Show when={title().kind !== 'loading'} fallback={<TitlePlaceholder />}>
                      {label()}
                    </Show>
                  </span>
                  <Show when={placeText()}>
                    {text => <span class={styles.placeLabel} data-testid="workspace-place">{` · ${text()}`}</span>}
                  </Show>
                </span>
                <Show when={isActive()}>
                  <Check class={styles.currentCheck} size={14} aria-hidden="true" data-testid="workspace-current" />
                </Show>
                <Show when={stats()}>
                  {counts => <DiffStatsBadge stats={counts()} />}
                </Show>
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
            <div class={startHere()
              ? sidebarActionsCluster
              : sidebarActions}
            >
              <Show when={startHere()}>
                {start => <NewTabHereButton start={start()} />}
              </Show>
              <WorkspaceContextMenu
                contextMenuFor={rowEl}
                workspaceId={id}
                workspaceTitle={label()}
                sectionName={props.sectionName}
                isArchived={props.isArchived(id)}
                getTabs={tabs}
                repoGitStore={props.repoGitStore}
                {...(props.workerInfoFn !== undefined
                  ? { workerInfoFn: props.workerInfoFn }
                  : {})}
                {...(props.isWorkerKnownOnline !== undefined
                  ? { isWorkerOnline: props.isWorkerKnownOnline }
                  : {})}
                tree={tree()}
                isLocalWorkerFn={props.isLocalWorkerFn}
                {...(props.startActions !== undefined
                  ? { startActions: props.startActions }
                  : {})}
                onRename={() => props.onRename(workspace())}
                renameBlockedReason={props.renameBlockedReason?.(workspace())}
                isPinned={workspace().pinned}
                onSetPinned={pinned => props.onSetPinned(id, pinned)}
                onArchive={() => props.onArchive(id)}
                onUnarchive={() => props.onUnarchive(id)}
                onDelete={() => props.onDelete(id)}
              />
            </div>
          </Show>
        </div>
        <div
          onKeyDown={(e) => {
            if (isTreeArrow(e) && e.key === 'ArrowLeft' && e.target instanceof HTMLElement && e.target.matches(merged()
              ? '[data-tab-key]'
              : '[data-disclosure], [data-place]')) {
              e.preventDefault()
              rowEl()?.querySelector<HTMLElement>('[data-testid="workspace-title"]')?.closest('button')?.focus()
            }
          }}
          class={`${shared.childrenWrapper} ${expanded()
            ? shared.childrenWrapperExpanded
            : ''} ${grouped()
            ? styles.inRepositoryGroup
            : ''}`}
          data-testid={`workspace-children-${id}`}
        >
          <div class={shared.childrenInner}>
            <WorkspaceTabTree
              tree={tree()}
              merged={merged() !== undefined}
              tabs={tabs()}
              activeTabKey={isActive() && expanded()
                ? props.displayedTabKey
                : null}
              onTabClick={(type, tabId) => {
                // Select first, then switch. Both orders work now —
                // every workspace's tabs are in the projection, so the
                // clicked tab is selectable before its workspace is on
                // screen. This used to hand the choice off through
                // sessionStorage for the restore path to pick up,
                // because the tab did not exist in any live store
                // until the switch had finished loading it.
                props.onTabClick(type, tabId)
                if (id !== props.activeWorkspaceId)
                  props.onSelect(id)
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
              {...(props.pendingActions !== undefined
                ? { pendingActions: props.pendingActions }
                : {})}
              isWorkerStreamOnline={props.isWorkerStreamOnline}
              repoGitStore={props.repoGitStore}
            />
          </div>
        </div>
      </PlaceActionsContext.Provider>
    )
  }

  const renderGroup = (key: WorkspaceGroupKey) => {
    const group = createMemo(() => groups().find(row => row.key === key))
    const open = () => isGroupOpen(key)
    const holdsCurrent = () => props.activeWorkspaceId !== null && (group()?.workspaceIds.includes(props.activeWorkspaceId) ?? false)
    onCleanup(() => groupHeaders.delete(key))
    return (
      <div
        ref={(el) => { groupHeaders.set(key, el) }}
        class={styles.repositoryGroup}
        classList={{ [styles.repositoryGroupCurrent]: !open() && holdsCurrent() }}
        data-testid="workspace-repository-group"
        data-group={key}
        data-contains-current={!open() && holdsCurrent() ? '' : undefined}
      >
        <button
          type="button"
          class={styles.repositoryGroupToggle}
          aria-expanded={open()}
          onClick={() => {
            // A filter shows the group in any case, so the click could change nothing that the user sees.
            if (!filtering())
              setWorkspaceGroupCollapsed(key, open())
          }}
          onKeyDown={(e) => {
            if (!isTreeArrow(e) || filtering())
              return
            e.preventDefault()
            e.stopPropagation()
            setWorkspaceGroupCollapsed(key, e.key === 'ArrowLeft')
          }}
        >
          <ChevronRight size={14} class={`${shared.chevron} ${open() ? shared.chevronExpanded : ''}`} />
          <ClippedText class={styles.repositoryGroupName} text={group()?.name ?? ''} />
        </button>
        <RolledUpNotificationDot folded={() => !open()} tabs={() => group()?.workspaceIds.flatMap(id => props.getTabsForWorkspace(id)) ?? []} />
        <span class={`badge compact ${styles.itemHint}`} data-variant="secondary" data-testid="workspace-repository-group-count">{group()?.workspaceIds.length}</span>
      </div>
    )
  }

  /** The rows that can take the place of the dragged one. A row in a group moves only inside of it. */
  const reorderIds = (): readonly string[] => {
    const dragged = dragState?.active.draggable?.id
    const group = typeof dragged === 'string' && dragged.startsWith('ws-')
      ? groupRowsOf(dragged.slice(3))
      : undefined
    return group ?? props.workspaces.map(w => w.id)
  }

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
      ? reorderIds().map(id => `ws-${id}`)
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
        <Show when={pinnedIds().length > 0}>
          <div class={styles.groupHeader} data-testid="workspace-group-pinned">Pinned</div>
          <For each={pinnedIds()}>{id => renderRow(id)}</For>
        </Show>
        <Show when={props.newWorkspaceActions}>
          {actions => (
            <div class={styles.groupHeader} data-testid="workspace-group-in-progress">
              <span class={styles.groupTitle}>In Progress</span>
              <Tooltip text="New Scratch Agent" ariaLabel="New Scratch Agent">
                <button
                  type="button"
                  class={`outline ${styles.groupButton}`}
                  data-testid="workspace-group-new-scratch"
                  onClick={() => actions().onNewScratch()}
                >
                  <Icon icon={Box} size="xs" class={styles.groupButtonNarrow} />
                  <Icon icon={Plus} size="xs" class={styles.groupButtonWide} />
                  <span class={styles.groupButtonWide}>Scratch</span>
                </button>
              </Tooltip>
              <Tooltip text="New Workspace" ariaLabel="New Workspace">
                <button
                  type="button"
                  class={`outline ${styles.groupButton}`}
                  data-testid="workspace-group-new-workspace"
                  onClick={() => actions().onNewWorkspace()}
                >
                  <Icon icon={Plus} size="xs" />
                  <span class={styles.groupButtonWide}>New Workspace</span>
                </button>
              </Tooltip>
            </div>
          )}
        </Show>
        <Show when={(props.reviewDebt?.workspaces.length ?? 0) >= REVIEW_DEBT_WORKSPACES
          ? props.reviewDebt
          : undefined}
        >
          {debt => (
            <ReviewDebtNotice
              debt={debt()}
              titleOf={props.titleOf}
              order={props.workspaces.map(({ id }) => id)}
              onChoose={review => props.reviewDebtActions?.open(review)}
              canChoose={review => props.reviewDebtActions?.canOpen(review) ?? false}
              onFocusAfterEnd={focusCurrentRow}
            />
          )}
        </Show>
        <Show
          when={props.workspaces.length > 0 || props.rowsLoading}
          fallback={(
            <div class={styles.emptySection}>
              {isSectionFilterShown(props.sectionId) && (sectionFilterQuery(props.sectionId) ?? '') !== ''
                ? 'No matching workspaces'
                : 'No workspaces'}
            </div>
          )}
        >
          <For each={rows()}>
            {(row) => {
              const group = groupOfRow(row)
              return group === undefined
                ? renderRow(row, () => repositories() !== undefined)
                : renderGroup(group)
            }}
          </For>
        </Show>
      </div>
    </SortableProvider>
  )
}
