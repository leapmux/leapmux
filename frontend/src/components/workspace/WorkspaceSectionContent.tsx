import type { Accessor, Component } from 'solid-js'
import type { BranchRefActions } from './branchActions'
import type { PlaceActions } from './placeMenus'
import type { ReviewDebt, ReviewDebtActions } from './reviewDebt'
import type { WorkspaceGroupKey, WorkspaceReorderScope, WorkspaceRowDragData } from './workspaceGroups'
import type { WorkspaceRepositories } from './workspaceRepositories'
import type { WorkspaceStartActions } from './workspaceStartActions'
import type { PendingPlaceActions } from './WorkspaceTabTree'
import type { CheckoutPlace, PendingReason } from './workspaceTabTree.model'
import type { AutomationState } from '~/components/automation/automationState'
import type { WorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import type { Automation } from '~/generated/proto/leapmux/v1/automation_pb'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { WorkspaceTitleFn } from '~/lib/workspaceSort'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab, TabItemOps } from '~/stores/tab.types'
import type { WorkspaceAutomation } from '~/stores/workspaceTitles.store'

import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createDroppable, SortableProvider, useDragDropContext } from '@thisbeyond/solid-dnd'
import Check from 'lucide-solid/icons/check'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Dot from 'lucide-solid/icons/dot'
import Zap from 'lucide-solid/icons/zap'
import { createComputed, createEffect, createMemo, createSignal, createUniqueId, For, on, onCleanup, Show, useContext } from 'solid-js'
import { isAutomationDeleting } from '~/components/automation/automationActions'
import { automationClock, automationState, nextStartLine } from '~/components/automation/automationState'
import { ClippedText } from '~/components/common/ClippedText'
import { DragHandle } from '~/components/common/DragHandle'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { shouldShowWorkerIcon, useIsMultiWorker, WorkerDisplayScope } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { InlineRenameInput } from '~/components/common/InlineRenameInput'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { createSidebarDroppable } from '~/components/shell/SectionDragContext'
import { WORKSPACE_DROP_PREFIX } from '~/components/shell/sectionDragUtils'
import { useOptionalTabDrag } from '~/components/shell/TabDragContext'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { createInlineRenameSession } from '~/lib/inlineRenameSession'
import { pluralize } from '~/lib/plural'
import { measureRowWindows, ROW_WINDOW_THRESHOLD } from '~/lib/rowWindow'
import { bindTabRowTapHandlers, createTabTapController } from '~/lib/tabDoubleTap'
import { runTabSwitchTrace } from '~/lib/tabSwitchPerf'
import { searchableWorkspaceTitle, UNAVAILABLE_TITLE_LABEL, workspaceTitleText } from '~/lib/workspaceTitle'
import { automationsStore } from '~/stores/automations.store'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { hasDiffStats } from '~/stores/repoGit'
import { tabKey } from '~/stores/tab.helpers'
import { srOnly } from '~/styles/shared.css'
import { DiffStatsBadge, LabelWithDiffStats } from '../tree/gitStatusUtils'
import * as shared from '../tree/sharedTree.css'
import { sidebarActions, sidebarActionsCluster } from '../tree/sidebarActions.css'
import { pauseText } from './automationAttention'
import { isWorkspaceExpanded, setWorkspacesExpanded, toggleWorkspaceExpanded } from './expandedWorkspaces'
import { createListInUse } from './listInUse'
import { newTabHere, NewTabHereButton, PlaceActionsContext } from './placeMenus'
import { revealCurrentTabOnLoad } from './revealCurrentTabOnLoad'
import { isTabPlacementSettling, revealSidebarTab } from './revealSidebarTab'
import { revealExpandedRows, revealWorkspaceRow } from './revealWorkspaceRow'
import { REVIEW_DEBT_WORKSPACES } from './reviewDebt'
import { ReviewDebtNotice } from './ReviewDebtNotice'
import { TitlePlaceholder } from './TitlePlaceholder'
import { WorkspaceContextMenu } from './WorkspaceContextMenu'
import { groupWorkspaces, isReorderArrow } from './workspaceGroups'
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
import { childDisclosure, sidebarGrip } from './workspaceTabTree.css'
import { checkoutPlaceStats, directoryTooltipText, isPendingCandidateTab, mergedPlace, sumDiffStatsFromTabs, tabBuildKey, workspacePlaceText } from './workspaceTabTree.model'

/** solid-dnd directives are callable but typed as objects; this wraps the unsafe cast. */
function applyDirective(directive: { ref: unknown }, el: HTMLElement) {
  (directive as unknown as (el: HTMLElement) => void)(el)
}

export interface WorkspaceSectionContentProps {
  workspaces: readonly Workspace[]
  /** The list still loads, so an empty one says nothing yet. */
  rowsLoading?: boolean | undefined
  titleOf: WorkspaceTitleFn
  /** The Automation that has a workspace, or undefined for a workspace of the user. */
  automationOf?: ((workspace: Workspace) => WorkspaceAutomation | undefined) | undefined
  /** Why nobody can rename a workspace now, or undefined when the user can. */
  renameBlockedReason?: ((workspace: Workspace) => string | undefined) | undefined
  sectionId: string
  /** The section's display name, for each row menu's info block. */
  sectionName: string
  activeWorkspaceId: string | null
  onSelect: (id: string) => void
  onRename: (workspaceId: string, title: string, seenTitle?: { title: string, changeId: string }) => void | Promise<void>
  onArchive: (workspaceId: string) => void
  onUnarchive: (workspaceId: string) => void
  onDelete: (workspaceId: string) => void
  onSetPinned: (workspaceId: string, pinned: boolean) => void
  /** The unreviewed changes across active workspaces. */
  reviewDebt?: ReviewDebt | undefined
  reviewDebtActions?: ReviewDebtActions | undefined
  isArchived: (workspaceId: string) => boolean
  isWorkspaceLoading: (id: string) => boolean
  getTabsForWorkspace: (workspaceId: string) => Tab[]
  /** Monotonic activation counter lookup for a tab, or undefined when untouched. */
  getTabMru: (tabId: string) => number | undefined
  displayedTabKey: string | null
  onReorderWorkspace?: (id: string, sectionId: string, targetId: string, data: WorkspaceRowDragData) => void
  getWorkspaceTabOrder: (workspaceId: string) => WorkspaceTabOrder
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
  /** The repository groups of active workspaces. The archive has none. */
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

const CurrentMark = () => <Check class={styles.currentCheck} size={14} aria-hidden="true" data-testid="workspace-current" />

/** The deletion of an Automation can take minutes, and the circle alone does not say why. */
const DELETES_AUTOMATION = 'LeapMux deletes this Automation. It waits for its programs.'

function nextLine(level: Automation) {
  automationClock.tick()
  return nextStartLine(level, new Date())
}

/** What the row of an Automation has no room for: its state, its next start, and the number of its events. */
const AutomationTooltipLines: Component<{ notice: AutomationState | undefined, level: Automation | undefined }> = props => (
  <>
    <Show when={props.notice}>{notice => <div>{notice().kind === 'paused' ? pauseText(props.level!) : notice().text}</div>}</Show>
    <Show when={props.level}>
      {level => (
        <>
          <Show when={nextLine(level())}>{line => <div>{line()}</div>}</Show>
          <div>{pluralize(level().events.length, 'event')}</div>
        </>
      )}
    </Show>
  </>
)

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

  const pinnedHeadingId = createUniqueId()
  const isPinned = (w: Workspace) => w.pinned && !props.isArchived(w.id)
  const pinnedIds = () => props.workspaces.filter(isPinned).map(w => w.id)
  const otherIds = () => props.workspaces.filter(w => !isPinned(w)).map(w => w.id)

  const workspaceById = createMemo(() => {
    const map = new Map<string, Workspace>()
    for (const w of props.workspaces) map.set(w.id, w)
    return map
  })

  // The title that the user saw when the editor opened. The Worker refuses the rename when
  // somebody else changed the title since then.
  let seenTitle = { title: '', changeId: '' }
  const renameSession = createInlineRenameSession<Workspace>({
    keyOf: workspace => workspace.id,
    labelOf: workspace => searchableWorkspaceTitle(props.titleOf(workspace)),
    lookup: id => workspaceById().get(id),
    canRename: workspace => !props.isArchived(workspace.id)
      && props.renameBlockedReason?.(workspace) === undefined
      && props.titleOf(workspace).kind === 'known',
    onCommit: (workspace, nextTitle) => {
      void props.onRename(workspace.id, nextTitle, seenTitle)
    },
    registerEditing: isEditing => props.tabItemOps?.registerEditing?.(isEditing),
  })
  const startWorkspaceRename = (workspace: Workspace, opts?: Parameters<typeof renameSession.startEditing>[1]) => {
    const alreadyEditing = renameSession.editingKey() === workspace.id
    const current = props.titleOf(workspace)
    if (current.kind !== 'known')
      return
    if (renameSession.startEditing(workspace, opts) && !alreadyEditing)
      seenTitle = { title: current.title, changeId: current.changeId }
  }

  const [listEl, setListEl] = createSignal<HTMLElement>()
  const dragState = useDragDropContext()?.[0]
  const tabDrag = useOptionalTabDrag()
  const inUse = createListInUse(listEl, () => {
    const editingId = renameSession.editingKey()
    return (editingId !== null && otherIds().includes(editingId)) || dragState?.active.draggable != null
  })

  const repositories = () => props.repositories?.enabled()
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
    return key && isGroupOpen(key) ? groups().find(group => group.key === key)?.workspaceIds : undefined
  }
  const liveGroup = (id: string) => workspaceById().get(id)?.pinned ? undefined : repositories()?.groupOf(id)
  /** Keep group headers and unpinned workspaces in one list so moving a row between groups preserves it. */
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
  const currentRow = () => {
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
      && (props.attentionSettled?.() ?? true)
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

  // A tree can keep its index while taller siblings move above it.
  // Measure all offsets after the keyed rows move, even without a resize.
  createEffect(on(() => [pinnedIds(), rows()] as const, () => {
    const scroller = props.scroller?.()
    if (scroller)
      measureRowWindows(scroller)
  }, { defer: true }))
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
  /** Give the focus to the row of the active workspace, or to the first row. */
  const focusCurrentRow = () => {
    const titles = [...listEl()?.querySelectorAll<HTMLElement>('[data-testid="workspace-title"]') ?? []]
    const current = titles.find(title => title.closest('[data-active="true"]')) ?? titles[0]
    current?.closest('button')?.focus()
  }

  /** `grouped` says whether the row stands below the header of a repository. A pinned row does not. */
  const renderRow = (id: string, grouped: () => boolean = () => false) => {
    const workspace = () => workspaceById().get(id)!

    function captureScope(): WorkspaceReorderScope {
      const pinned = !!workspace().pinned
      const peers = groupRowsOf(id) ?? props.workspaces.filter(row => row.pinned === pinned).map(row => row.id)
      return { pinned, peers, archived: props.isArchived(id), group: groupOfWorkspace().get(id) }
    }
    let pressed: WorkspaceReorderScope | undefined
    function capturePress(event: PointerEvent) {
      if (event.isPrimary && event.button === 0)
        pressed = captureScope()
    }
    const dragData: WorkspaceRowDragData = {
      sectionId: props.sectionId,
      groupRows: () => groupRowsOf(id),
      liveGroup,
      scope: () => pressed,
    }
    const dragRow = createGuardedSortableRow(`ws-${id}`, { ...dragData }, 'y')
    const wsDroppable = createSidebarDroppable(`${WORKSPACE_DROP_PREFIX}${id}`)
    const isActive = () => id === props.activeWorkspaceId
    const isRenaming = () => renameSession.editingKey() === id
    const automation = createMemo(() => props.automationOf?.(workspace()), undefined, {
      equals: (a, b) => a?.automationId === b?.automationId && a?.workerId === b?.workerId,
    })
    const automationLevel = () => {
      const own = automation()
      return own && automationsStore.find(own.automationId)?.automation
    }
    automationClock.subscribe()
    /** What the row says about its Automation. Undefined for a workspace of the user, and before its machine sent something. */
    const ownState = createMemo(() => {
      const own = automation()
      if (!own)
        return undefined
      automationClock.tick()
      return automationState(automationLevel(), props.isWorkerKnownOnline?.(own.workerId) ?? true, new Date())
    })
    const notice = () => {
      const state = ownState()
      return state?.isNotice
        ? state
        : undefined
    }
    /** The deletion of an Automation waits for its programs, and only this browser knows about it. */
    const isDeleting = () => {
      const own = automation()
      return own !== undefined && isAutomationDeleting(own.automationId)
    }
    const isLoading = () => props.isWorkspaceLoading(id) || isDeleting()
    const stateId = createUniqueId()
    // Keep the next time visible beside a long title. The event count can
    // still yield its space to the title and stay available in the tooltip.
    const rowState = () => {
      const state = ownState()
      return state?.isNotice || (state?.kind === 'next' && !isLoading() && !isRenaming())
        ? state
        : undefined
    }
    const eventCount = () => {
      const state = ownState()
      return state?.kind === 'events' ? state.text : undefined
    }
    const title = createMemo(() => props.titleOf(workspace()))
    const unavailable = () => title().kind === 'unavailable'
    const tabs = () => props.getTabsForWorkspace(id)
    const label = () => workspaceLabel(title(), tabs)
    const order = props.getWorkspaceTabOrder(id)
    const tree = order.tree
    // The only place of the workspace, which shares the row of the workspace.
    const merged = createMemo(() => mergedPlace(tree()))
    const mergedCheckout = () => {
      const place = merged()
      return place?.kind === 'checkout'
        ? place
        : undefined
    }
    const mergedOffline = createMemo(() => {
      const place = merged()
      return !!place && place.kind !== 'scratch' && !!place.pinIds?.length && props.isWorkerKnownOnline?.(place.workerId) === false
    })
    // The tabs of a merged checkout can have child tabs in other checkouts, so the sum over the
    // tabs counts more than the place.
    const stats = createMemo(() => {
      const checkout = mergedCheckout()
      return checkout && tabs().length === 0
        ? checkoutPlaceStats(checkout, props.repoGitStore)
        : sumDiffStatsFromTabs(tabs(), props.repoGitStore)
    })
    /** The machine of the row. The one of an Automation never changes, and it shows also without a tab. */
    const rowWorkerId = () => automation()?.workerId ?? merged()?.workerId
    // An Automation says what it does in this place, and each of its runs has a branch of its own.
    const placeText = () => automation()
      ? undefined
      : workspacePlaceText(tree(), workspaceTitleText(title()))
    const mergedFolderText = () => {
      const place = merged()
      return place && place.kind !== 'checkout'
        ? directoryTooltipText(place, useIsMultiWorker())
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
      // A tab of the user is no run, so nobody starts one here.
      get startActions() { return automation() ? undefined : props.startActions },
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
    onCleanup(() => {
      rowEl()?.removeEventListener('pointerdown', capturePress, true)
      workspaceRows.delete(id)
    })
    const expandable = () => {
      const place = merged()
      return place
        ? place.nodes.length > 0
        : hasChildren(id)
    }
    const expanded = () => expandable() && isWorkspaceExpanded(id)
    createEffect(on(() => props.tabItemOps?.sidebarFocusRequest, (request) => {
      if (request?.workspaceId === id && !request.tabKey && !request.placeKey) {
        if (request.rename) {
          startWorkspaceRename(workspace())
          revealWorkspaceRow(rowEl, false, props.tabItemOps?.onSidebarRevealHandled)
        }
        else {
          revealWorkspaceRow(rowEl, request.focus, props.tabItemOps?.onSidebarRevealHandled)
        }
      }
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
      // The state of an Automation says more than the number of its tabs, and only one of them fits beside its name.
      if (automation())
        return eventCount() && count ? String(count) : undefined
      if (count)
        return String(count)
      if (mergedOffline())
        return undefined
      if (!pins?.known(id))
        return undefined
      return hasChildren(id)
        ? 'No tabs'
        : 'Empty'
    })
    const childrenEnd = () => expanded() ? rowEl()?.nextElementSibling?.firstElementChild : undefined
    const toggleExpanded = () => {
      toggleWorkspaceExpanded(id)
      if (expanded())
        revealExpandedRows(props.scroller?.(), rowEl(), childrenEnd)
    }
    const navigate = (e: KeyboardEvent) => {
      if (isReorderArrow(e)) {
        e.preventDefault()
        const scope = captureScope()
        const { peers } = scope
        const index = peers.indexOf(id)
        const target = peers[index + (e.key === 'ArrowUp' ? -1 : 1)]
        if (index >= 0 && target && !isDeleting()) {
          const focused = e.currentTarget
          props.onReorderWorkspace?.(id, props.sectionId, target, { ...dragData, scope: () => scope })
          // Reordering DOM nodes can blur the key target. Keep a later focus change.
          queueMicrotask(() => {
            if (document.activeElement === document.body && focused instanceof HTMLElement && focused.isConnected)
              focused.focus()
          })
        }
      }
      else if (e.key === 'F2') {
        startWorkspaceRename(workspace(), { focusSync: true })
      }
      else if (e.key === ' ' && expandable()) {
        if (!e.repeat)
          toggleExpanded()
      }
      else if (e.shiftKey && e.key === 'F10') {
        rowEl()?.querySelector<HTMLElement>('[data-testid="workspace-row-menu-trigger"]')?.click()
      }
      else if (isTreeArrow(e) && e.key === 'ArrowRight' && expandable()) {
        if (expanded())
          rowEl()?.nextElementSibling?.querySelector<HTMLElement>('[tabindex="0"],button')?.focus()
        else
          toggleExpanded()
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
      onDoubleTap: () => startWorkspaceRename(workspace(), { focusSync: true }),
    })

    return (
      <PlaceActionsContext.Provider value={placeActions}>
        <div
          ref={(el: HTMLElement) => {
            setRowEl(el)
            el.addEventListener('pointerdown', capturePress, true)
            // Node registration only — activation lives on the
            // guarded body and the grip, not the whole row.
            dragRow.ref(el)
            applyDirective(wsDroppable, el)
          }}
          data-drop-label={label()}
          data-place-kind={merged()?.kind}
          class={styles.workspaceItem}
          classList={{
            [styles.itemActive]: isActive(),
            [styles.automationItem]: automation() !== undefined,
            [styles.itemDragging]: dragRow.isActiveDraggable,
            [styles.itemDropTarget]: tabDrag?.workspaceDropId() === id,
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
          // Collapsing only sets `visibility: hidden` on the children
          // wrapper, so the leaves stay in the DOM and counting them
          // cannot tell expanded from collapsed. Expose the bit.
          data-expanded={expanded()
            ? 'true'
            : 'false'}
        >
          <Show
            when={expandable()}
            fallback={(
              <span class={childDisclosure} aria-hidden="true">
                <Icon icon={Dot} size="sm" strokeWidth={4} />
              </span>
            )}
          >
            <button
              type="button"
              class={childDisclosure}
              aria-label={`Toggle ${label()}`}
              aria-expanded={expanded()}
              data-testid={`workspace-chevron-${id}`}
              onKeyDown={navigate}
              // A double click on the row renames the workspace, and one on a button is only two clicks on it.
              onDblClick={e => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation()
                toggleExpanded()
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
            <Tooltip
              content={(
                <>
                  <Show when={unavailable()} fallback={<LabelWithDiffStats label={label()} stats={stats()} />}>
                    <div>Your machines keep this title. Start one of them.</div>
                    <Show when={workspace().createdAt}>
                      {createdAt => <div>{`Created ${formatLocalDateTime(timestampDate(createdAt()))}`}</div>}
                    </Show>
                  </Show>
                  <Show when={automation()}>
                    <AutomationTooltipLines notice={notice()} level={automationLevel()} />
                  </Show>
                  <Show when={mergedCheckout()} fallback={mergedFolderText()}>
                    {checkout => <CheckoutTooltipRows checkout={checkout()} stats={stats()} hideBranch={placeText() === undefined} />}
                  </Show>
                </>
              )}
              showWhen={merged() || unavailable() || automation()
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
                aria-describedby={rowState() ? stateId : undefined}
                class={styles.itemLabel}
                classList={{ [styles.automationLabel]: automation() !== undefined }}
              >
                <Show when={automation()}>
                  <Icon
                    icon={Zap}
                    size="xs"
                    class={(automationLevel()?.workingRuns ?? 0) > 0 ? styles.automationWorks : styles.automationIcon}
                    role="img"
                    aria-label="Automation"
                    data-testid="workspace-automation"
                  />
                </Show>
                {/* The row shows its only place itself, so it also shows the Worker of this place, and its tabs do not
                    repeat it. The icon stands before its label, as in every other row. So this title starts further
                    right than the one of a workspace with several places. */}
                <Show when={shouldShowWorkerIcon(rowWorkerId())}>
                  <WorkerIcon workerId={rowWorkerId()!} size="xs" />
                </Show>
                {/* The E2E suite clicks here to select the workspace. A long title makes the row wider than
                    the sidebar, and the center of such a row lies under the three-dot trigger, which
                    stays pinned to the visible edge. */}
                <Show when={unavailable()}>
                  <span class={srOnly}>{`${UNAVAILABLE_TITLE_LABEL}: `}</span>
                </Show>
                <span class={styles.titleAndPlace}>
                  <span class={styles.titleAndMark}>
                    <span
                      class={styles.itemTitle}
                      classList={{ [styles.unavailableTitle]: unavailable() }}
                      data-testid="workspace-title"
                    >
                      <Show when={title().kind !== 'loading'} fallback={<TitlePlaceholder />}>
                        {label()}
                      </Show>
                    </span>
                    <Show when={automation() && isActive()}><CurrentMark /></Show>
                  </span>
                  <Show when={placeText()}>
                    {text => <span class={styles.placeLabel} data-testid="workspace-place">{` · ${text()}`}</span>}
                  </Show>
                  <Show when={!isLoading() && eventCount()}>
                    {text => <span class={styles.automationEvents} data-testid="workspace-automation-state">{text()}</span>}
                  </Show>
                </span>
                <Show when={!automation() && isActive()}><CurrentMark /></Show>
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
                onDblClick={e => e.stopPropagation()}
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

          <Show when={rowState() || tabSummary() || isLoading() || mergedOffline() || (!isRenaming() && hasDiffStats(stats()))}>
            <div class={shared.rowBadges}>
              <Show when={!isRenaming() && hasDiffStats(stats()) && stats()}>
                {counts => <DiffStatsBadge stats={counts()} />}
              </Show>
              <Show when={rowState()}>
                {state => (
                  <span
                    id={stateId}
                    class={styles.itemHint}
                    classList={{
                      'badge compact': state().kind === 'next' || state().kind === 'blocked',
                      [styles.automationWarning]: state().kind === 'waits',
                    }}
                    data-variant={state().kind === 'blocked'
                      ? 'warning'
                      : state().kind === 'next' ? 'secondary' : undefined}
                    data-testid="workspace-automation-state"
                  >
                    {state().text}
                  </span>
                )}
              </Show>
              <Show when={mergedOffline()}>
                <span class="badge compact" data-variant="secondary">Offline</span>
              </Show>
              <Show when={!notice() && tabSummary()}>
                {summary => (
                  <span
                    class={`badge compact ${styles.itemHint}`}
                    data-variant="secondary"
                    data-tab-count={tabCount()}
                  >
                    {summary()}
                  </span>
                )}
              </Show>
              <Show when={isLoading()}>
                <Show when={isDeleting()} fallback={<Spinner size="xs" />}>
                  <Tooltip text={DELETES_AUTOMATION}>
                    <span class={styles.rowSpinner} role="status" aria-label={DELETES_AUTOMATION} data-testid="workspace-deleting"><Spinner size="xs" /></span>
                  </Tooltip>
                </Show>
              </Show>
            </div>
          </Show>
          <Show when={!isLoading() && !isRenaming()}>
            <div
              class={startHere()
                ? sidebarActionsCluster
                : sidebarActions}
              onDblClick={e => e.stopPropagation()}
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
                getTabMru={props.getTabMru}
                repoGitStore={props.repoGitStore}
                {...(props.workerInfoFn !== undefined
                  ? { workerInfoFn: props.workerInfoFn }
                  : {})}
                {...(props.isWorkerKnownOnline !== undefined
                  ? { isWorkerOnline: props.isWorkerKnownOnline }
                  : {})}
                tree={tree()}
                automation={automation() && { ...automation()!, workspaceId: id, name: label() }}
                isLocalWorkerFn={props.isLocalWorkerFn}
                {...(props.startActions !== undefined
                  ? { startActions: props.startActions }
                  : {})}
                onRename={() => startWorkspaceRename(workspace())}
                renameBlockedReason={props.renameBlockedReason?.(workspace())}
                isPinned={workspace().pinned}
                onSetPinned={pinned => props.onSetPinned(id, pinned)}
                onArchive={() => props.onArchive(id)}
                onUnarchive={() => props.onUnarchive(id)}
                onDelete={() => props.onDelete(id)}
              />
            </div>
          </Show>
          <DragHandle class={sidebarGrip} activators={dragRow.gripActivators} testId="workspace-drag-handle" />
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
            <Show when={expanded() || !largeSection()}>
              <WorkerDisplayScope workerId={rowWorkerId()}>
                <WorkspaceTabTree
                  tree={tree()}
                  order={order}
                  merged={merged() !== undefined}
                  tabs={tabs()}
                  scroller={props.scroller}
                  largeSection={largeSection()}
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
                  {...(props.pendingActions !== undefined
                    ? { pendingActions: props.pendingActions }
                    : {})}
                  isWorkerStreamOnline={props.isWorkerStreamOnline}
                  repoGitStore={props.repoGitStore}
                />
              </WorkerDisplayScope>
            </Show>
          </div>
        </div>
      </PlaceActionsContext.Provider>
    )
  }

  const renderGroup = (key: WorkspaceGroupKey) => {
    const group = createMemo(() => groups().find(row => row.key === key))
    const open = () => isGroupOpen(key)
    const groupEnd = () => {
      const id = group()?.workspaceIds.at(-1)
      return open() && id ? workspaceRows.get(id)?.()?.nextElementSibling : undefined
    }
    const setOpen = (value: boolean) => {
      if (filtering() || value === open())
        return
      setWorkspaceGroupCollapsed(key, !value)
      if (value)
        revealExpandedRows(props.scroller?.(), groupHeaders.get(key), groupEnd)
    }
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
          onClick={() => setOpen(!open())}
          onKeyDown={(e) => {
            if (!isTreeArrow(e) || filtering())
              return
            e.preventDefault()
            e.stopPropagation()
            setOpen(e.key === 'ArrowRight')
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
    const draggable = dragState?.active.draggable
    if (!draggable || !String(draggable.id).startsWith('ws-'))
      return props.workspaces.map(w => w.id)
    const data = draggable.data as WorkspaceRowDragData
    const scope = data?.scope?.()
    if (!scope || data.sectionId !== props.sectionId)
      return []
    const id = String(draggable.id).slice(3)
    if (liveGroup(id) !== scope.group || workspaceById().get(id)?.pinned !== scope.pinned)
      return []
    return (groupRowsOf(id) ?? props.workspaces.map(w => w.id)).filter(peer =>
      liveGroup(peer) === scope.group && workspaceById().get(peer)?.pinned === scope.pinned)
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
        data-testid="workspace-list"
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
          {/* The heading says that these rows are pinned, so a row has no pin. A pin marks a tab or a place, which has no
              heading of its own. */}
          <div class={styles.pinnedGroup} role="group" aria-labelledby={pinnedHeadingId} data-testid="workspace-pinned">
            <div class={styles.pinnedHeading} id={pinnedHeadingId} data-testid="workspace-group-pinned">Pinned</div>
            <For each={pinnedIds()}>{id => renderRow(id)}</For>
          </div>
          <Show when={otherIds().length > 0}>
            <div role="separator" class={styles.pinnedDivider} />
          </Show>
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
