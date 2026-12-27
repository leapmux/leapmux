import type { Component, JSX } from 'solid-js'
import type { MobileOverlay } from './MobileLayout'
import type { TileActions } from './TileActionsMenu'
import type { Launcher } from './useLauncher'
import type { TabPopAction } from '~/components/common/TabContextMenu'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { DragAxis, GuardedDragRow } from '~/lib/dragRow'
import type { StripItem } from '~/stores/draftStrip'
import type { Tab, TabItemOps, TerminalDisplayStatus } from '~/stores/tab.types'
import type { WorkerBrowserInfo } from '~/stores/workerBrowserInfo.store'
import { createDroppable, SortableProvider } from '@thisbeyond/solid-dnd'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import GitFork from 'lucide-solid/icons/git-fork'
import Menu from 'lucide-solid/icons/menu'
import PanelLeft from 'lucide-solid/icons/panel-left'
import PanelRight from 'lucide-solid/icons/panel-right'
import Plus from 'lucide-solid/icons/plus'
import Undo2 from 'lucide-solid/icons/undo-2'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, ErrorBoundary, onCleanup, onMount, Show, untrack } from 'solid-js'
import { DragHandle } from '~/components/common/DragHandle'
import { createContextMenuAnchor, DropdownMenu, DropdownMenuCheckableItem, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { TabRefIcons } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { browserUnavailableReason, NewTabMenuItems } from '~/components/common/NewTabMenuItems'
import { NotificationDot } from '~/components/common/NotificationDot'
import { PinnedMarker } from '~/components/common/PinnedMarker'
import { tabAttentionModeAttr, TabAttentionModeIndicator } from '~/components/common/TabAttentionModeIndicator'
import { sharedTabMenuActions, TabContextMenu } from '~/components/common/TabContextMenu'
import { TabProgressWash } from '~/components/common/TabProgressWash'
import { TabStatusBadge } from '~/components/common/TabStatusBadge'
import { Tooltip } from '~/components/common/Tooltip'
import { usePreferences } from '~/context/PreferencesContext'
import { TAB_TYPE_WIRE_TOKEN } from '~/generated/contracts/tab-types'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { optionalProp } from '~/lib/optionalProp'
import { getPrimaryShortcutHintText, shortcutHint } from '~/lib/shortcuts/display'
import { draftTabLabel, isDraftDirty } from '~/stores/draftTabs.store'
import { canCloseTab, canRenameTab, isTabWorking, tabDisplayLabel, tabKey, tabProgressView, tabTooltipShowWhen, tabTooltipText, terminalDisplayStatus } from '~/stores/tab.helpers'
import { menuSectionHeader } from '~/styles/shared.css'
import { LAUNCH_MODE_ICONS } from './launcherHelpers'
import { PendingLaunches } from './PendingLaunches'
import { TABBAR_ZONE_PREFIX } from './sectionDragUtils'
import { PanelLeftFilled, PanelRightFilled } from './SidebarIcons'
import * as styles from './TabBar.css'
import { useTabDrag } from './TabDragContext'
import { TabSheet } from './TabSheet'
import { terminalStatusClassList } from './terminalStatus'
import { TileActionsMenu } from './TileActionsMenu'
import { focusTabBarAfterClose } from './tileLifecycle'
import { UserMenuItems } from './UserMenuItems'

const TabBarTooltip: Component<{ text: string, children: JSX.Element }> = tipProps => (
  <Tooltip text={tipProps.text}>
    <span class={styles.tooltipTrigger}>
      {tipProps.children}
    </span>
  </Tooltip>
)

// `status` carries an explicit undefined for the non-terminal kinds — that is
// `terminalDisplayStatus`'s documented answer, not a missing value.
const TabTextWithTooltip: Component<{ label: string, tooltip: string, showWhen: 'always' | 'clipped', status?: TerminalDisplayStatus | undefined }> = (props) => {
  return (
    <Tooltip text={props.tooltip} showWhen={props.showWhen}>
      <span
        class={styles.tabText}
        classList={terminalStatusClassList(props.status)}
      >
        {props.label}
      </span>
    </Tooltip>
  )
}

/**
 * The token this row publishes as `data-tab-type`.
 *
 * GENERATED from contracts/tab-types.json, shared with the Go side that spells
 * the same tokens on the command line. It was a hand-written switch, and a kind
 * missing from it does not fail to compile -- it publishes a token no E2E
 * locator matches, which reads as a mystified selector rather than an error.
 */
function tabTypeLabel(type: TabType): string {
  return TAB_TYPE_WIRE_TOKEN[type] || 'unknown'
}

/** New-tab actions surfaced by the tab bar buttons and overflow menu. */
interface TabBarNewTabProps {
  showAddButton: boolean
  onOpenMenu?: () => void
  onNewAgent: (provider?: AgentProvider) => void
  onNewTerminalWithShell?: (shell: string) => void
  onNewAgentAdvanced?: () => void
  onNewTerminalAdvanced?: () => void
  onNewBrowser?: () => void
  onReopenClosedTab?: () => void
  canReopenClosedTab?: boolean
  /** The browser part of the target Worker's system info; see `NewTabMenuItems`. */
  browserInfo?: WorkerBrowserInfo
  availableProviders?: AgentProvider[]
  availableShells?: string[]
  defaultShell?: string
  newAgentLoadingProvider?: AgentProvider | null
  newShellLoading?: boolean
}

/**
 * Mobile chrome rendered in the tab bar. The presence of the prop bundle
 * itself signals "we're in mobile-layout mode" — pass `undefined` (or omit)
 * on desktop. Every field is required, so a partial bundle is a type error
 * rather than mobile chrome that silently does nothing.
 */
interface TabBarMobileProps {
  /** Which mobile overlay is up — the shell's overlay state owns this. */
  overlay: () => MobileOverlay
  onToggleDrawer: (side: 'left' | 'right') => void
  onToggleSheet: () => void
  onCloseSheet: () => void
}

interface TabBarProps {
  launcher?: Launcher | undefined
  tileId: string
  tabs: Tab[]
  /** Whether this client's watch stream reaches a worker. See `WorkerOnlineStore.isOnline`. */
  isWorkerStreamOnline: (workerId: string) => boolean
  activeTabKey: string | null
  /**
   * The workspace these tabs belong to is archived, so the strip offers no
   * mutation. It offers no close, rename, or middle-click close.
   *
   * Was `readOnly`. Archival is the only thing that blocks mutation, so the two
   * were one concept under two names; the sidebar tree carries the same flag.
   */
  archived?: boolean
  closingTabKeys?: Set<string>
  /**
   * Publish "a rename is open in this tile" to the shell, so an automatic focus
   * elsewhere can stand down. It hands back the DEREGISTER, which this bar calls
   * on cleanup -- that is what stops a closed tile from reporting a rename
   * forever, and what keeps a remount from removing the accessor its
   * replacement just installed.
   */
  isEditingRef?: (fn: () => boolean) => () => void
  onSelect: (tab: Tab) => void
  onClose: (tab: Tab) => void | boolean | Promise<boolean>
  focusedTileId?: () => string | null
  onRename: (tab: Tab, title: string) => void
  /** New-tab plumbing (loading flags, shell list, advanced dialog hooks). */
  newTab: TabBarNewTabProps
  /** Mobile chrome; omit on desktop. */
  mobile?: TabBarMobileProps
  /** Tile-level actions in the overflow menu. */
  tileActions?: TileActions
  /**
   * The pop-out / pop-in affordance for one tab, for that tab's context menu.
   * Built by `TileRenderer` from the same function that builds the tile-level one.
   */
  tabPop?: (tab: Tab) => TabPopAction | undefined
  tabItemOps?: TabItemOps | undefined
}

export const TabBar: Component<TabBarProps> = (props) => {
  const prefs = usePreferences()
  const browserDisabledReason = () => browserUnavailableReason(props.newTab.browserInfo)
  const moreMenuLoading = () => Boolean(props.newTab.newShellLoading || props.newTab.newAgentLoadingProvider)

  const [editingTabKey, setEditingTabKey] = createSignal<string | null>(null)
  const [editingValue, setEditingValue] = createSignal('')
  /**
   * Whether the rename input has held the caret since this rename opened.
   *
   * A FOCUS change counts as the user leaving only after this. The gesture that
   * OPENS a rename moves the focus itself: the Rename item sits in a popover,
   * and closing that popover hands the focus back to the tab. So a guard that
   * armed the moment the rename opened read its own opening gesture as a
   * departure, committed at once, and the input never appeared -- the tab bar's
   * context-menu Rename did nothing at all.
   *
   * A POINTERDOWN carries no such ambiguity, so that half needs no wait.
   * Nothing but the user presses a pointer, and the app never synthesizes one;
   * a focus change is the opposite, which is the whole reason this guard exists
   * instead of a bare `blur` handler.
   */
  const [renameHeldCaret, setRenameHeldCaret] = createSignal(false)

  // Cross-tile drag context (may not be available on mobile single-tile layout)
  let crossTileDrag: ReturnType<typeof useTabDrag> | undefined
  try {
    crossTileDrag = useTabDrag()
  }
  catch { /* not wrapped in provider */ }

  const isDropTarget = () => {
    if (!crossTileDrag)
      return false
    const overTile = crossTileDrag.dragOverTileId()
    const srcTile = crossTileDrag.dragSourceTileId()
    return overTile === props.tileId && srcTile !== props.tileId
  }

  // Expose editing state to parent so it can avoid stealing focus during rename.
  // This is intentionally called once during setup (not reactive).
  // oxlint-disable-next-line solid/reactivity
  const deregisterEditing = props.isEditingRef?.(() => editingTabKey() !== null)
  // Deregister on the way out. Without this a closed tile leaves an accessor
  // over a disposed signal, which keeps answering whatever it last held -- and
  // a tile closed mid-rename would suppress every automatic focus from then on.
  onCleanup(() => deregisterEditing?.())

  let tabListRef: HTMLDivElement | undefined
  // Blink synthesizes `dblclick` on the second click's target whenever two
  // clicks land close in time and viewport coordinates, even if the strip
  // scrolled or resized between them and the first click hit another tab.
  // Track the last two strip click targets so `onDblClick` ignores cross-tab
  // rapid clicks while still allowing direct synthetic `dblclick` events.
  let prevStripClickTarget: string | null = null
  let lastStripClickTarget: string | null = null
  const recordStripClick = (target: string) => {
    prevStripClickTarget = lastStripClickTarget
    lastStripClickTarget = target
  }

  const realSelection = () => props.tabs.find(tab => tabKey(tab) === props.activeTabKey)
  const displayed = createMemo(() => props.launcher?.drafts.displayedItem(props.tileId, realSelection(), props.tabs))
  const chipTab = () => {
    const item = displayed()
    return item?.kind === 'draft'
      ? undefined
      : item?.tab ?? realSelection() ?? props.tabs[0]
  }
  const hasPending = () => (props.launcher?.drafts.pending().length ?? 0) > 0

  const startEditing = (tab: Tab) => {
    setEditingTabKey(tabKey(tab))
    setEditingValue(tabDisplayLabel(tab))
    setRenameHeldCaret(false)
  }

  const commitEdit = (tab: Tab) => {
    if (editingTabKey() !== tabKey(tab))
      return
    setEditingTabKey(null)
    const value = editingValue().trim()
    if (value && value !== tabDisplayLabel(tab)) {
      props.onRename(tab, value)
    }
  }

  const cancelEdit = () => setEditingTabKey(null)

  /**
   * The element the rename is being typed into, while one is open.
   *
   * Held so the document-level listeners below can ask whether a gesture landed
   * inside it. Cleared with the edit, so a stale node can never answer.
   */
  let renameInputEl: HTMLInputElement | undefined

  /**
   * Rows keyed on TAB KEYS, not on the `Tab` objects -- see {@link createKeyedRows}.
   *
   * This strip is where that matters most: a row holds the inline rename
   * `<input>`, so remounting it mid-rename destroys the element the user is
   * typing into, and it holds `createSortable`'s drag handle.
   */
  const { keys: ids, byKey: tabByKey } = createKeyedRows(() => props.tabs, tabKey)
  const items = createMemo<StripItem[]>(() => props.launcher?.drafts.stripForTile(props.tileId, props.tabs) ?? props.tabs.map(tab => ({ kind: 'crdt', tab })))
  const keyOf = (item: StripItem) => item.kind === 'draft'
    ? `draft:${item.draft.id}`
    : tabKey(item.tab)
  const rows = createKeyedRows(items, keyOf)
  const lastPinnedKey = createMemo<string | null>(() => {
    const list = items()
    const lastPinned = list.findLastIndex(item => item.kind === 'crdt' && item.tab.pinned)
    return lastPinned === -1 || lastPinned === list.length - 1
      ? null
      : keyOf(list[lastPinned]!)
  })
  const [roving, setRoving] = createSignal<string>()
  const selectedKey = () => {
    const item = displayed()
    return item
      ? keyOf(item)
      : props.activeTabKey
  }
  // Scroll only this tile. scrollIntoView on a tab can also move the
  // surrounding workspace or floating window.
  createEffect(() => {
    const drafts = props.launcher?.drafts
    const tileId = props.tileId
    const request = drafts?.stripReveal(tileId)
    if (!request || !drafts)
      return
    const { revision, key } = request
    if (props.mobile) {
      drafts.finishStripReveal(tileId, revision)
      return
    }
    const frame = requestAnimationFrame(() => {
      const strip = tabListRef
      const row = strip?.querySelector<HTMLElement>('[data-selected="true"]')
      if (selectedKey() === key && strip && row && strip.clientWidth > 0) {
        const viewport = strip.getBoundingClientRect()
        const tab = row.getBoundingClientRect()
        if (tab.left < viewport.left || tab.right > viewport.right)
          strip.scrollLeft += tab.left - viewport.left - Math.max(0, (viewport.width - tab.width) / 2)
      }
      drafts.finishStripReveal(tileId, revision)
    })
    onCleanup(() => cancelAnimationFrame(frame))
  })

  const tabStop = (key: string) => {
    const focused = roving()
    return (focused && rows.byKey().has(focused)
      ? focused
      : selectedKey() ?? rows.keys()[0]) === key
      ? 0
      : -1
  }
  function moveFocus(event: KeyboardEvent, key: string, close: () => void) {
    if (event.isComposing || event.altKey || event.metaKey || event.ctrlKey)
      return
    const order = rows.keys()
    const index = order.indexOf(key)
    let next: number
    switch (event.key) {
      case 'ArrowLeft':
      case 'ArrowUp':
        next = (index + order.length - 1) % order.length
        break
      case 'ArrowRight':
      case 'ArrowDown':
        next = (index + 1) % order.length
        break
      case 'Home':
        next = 0
        break
      case 'End':
        next = order.length - 1
        break
      case 'Delete':
        event.preventDefault()
        if (!event.repeat)
          close()
        return
      default: return
    }
    event.preventDefault()
    event.stopPropagation()
    setRoving(order[next])
    const list = (event.currentTarget as HTMLElement).closest('[role="tablist"]')
    list?.querySelectorAll<HTMLElement>('[role="tab"]')[next]?.focus()
  }

  /**
   * Commit on a USER GESTURE outside the input, never on a bare blur.
   *
   * A blur says the input lost the keyboard; it does not say the user finished.
   * The shell focuses things on its own -- a terminal after a layout change, the
   * composer after a new agent or a closed dialog, the editor after its draft
   * loads -- and committing on any of those ends the rename mid-typing and sends
   * the next keystrokes somewhere else. Every one of those paths had to learn
   * about renames to avoid it, and the newest of them lives in a component that
   * has no business knowing what a tab is.
   *
   * `relatedTarget` cannot tell the two apart: it names the element RECEIVING
   * focus for a programmatic `focus()` exactly as for a click. So the question
   * is asked of the GESTURE instead. A pointerdown, or a focus change a gesture
   * caused, is the user leaving; a focus the app took leaves the rename open,
   * and the user gets the caret back by clicking it.
   *
   * Capture phase, so a handler that stops propagation cannot swallow it.
   */
  createEffect(() => {
    if (editingTabKey() === null)
      return
    const leaveIfOutside = (event: Event): void => {
      const target = event.target
      if (renameInputEl && target instanceof Node && renameInputEl.contains(target))
        return
      // The rename has not had the caret yet, so this focus change belongs to
      // the gesture that OPENED it -- see `renameHeldCaret`. There is nothing
      // to leave until the input holds the caret.
      if (event.type === 'focusin' && !renameHeldCaret())
        return
      // Resolved at GESTURE time, not at setup: the strip can re-key its rows
      // while the rename is open, and the tab to rename is whichever one the
      // edit still names.
      const tab = untrack(() => {
        const key = editingTabKey()
        return key === null
          ? undefined
          : tabByKey().get(key)
      })
      if (tab)
        commitEdit(tab)
    }
    document.addEventListener('pointerdown', leaveIfOutside, true)
    document.addEventListener('focusin', leaveIfOutside, true)
    onCleanup(() => {
      document.removeEventListener('pointerdown', leaveIfOutside, true)
      document.removeEventListener('focusin', leaveIfOutside, true)
    })
  })

  const handleTabChange = (value: string) => {
    const tab = props.tabs.find(t => tabKey(t) === value)
    if (tab)
      props.onSelect(tab)
  }

  const handleWheel = (e: WheelEvent) => {
    if (!tabListRef || Math.abs(e.deltaY) < Math.abs(e.deltaX))
      return
    const canScrollHorizontally = tabListRef.scrollWidth > tabListRef.clientWidth
    if (!canScrollHorizontally)
      return
    e.preventDefault()
    tabListRef.scrollLeft += e.deltaY
  }

  onMount(() => {
    tabListRef?.addEventListener('wheel', handleWheel, { passive: false })
    onCleanup(() => tabListRef?.removeEventListener('wheel', handleWheel))
  })

  // Zone droppable for cross-tile drops (drop target for the whole tab bar area)
  // May fail if DragDropProvider context isn't available (e.g. during rapid tab creation)
  let zoneDroppable: ReturnType<typeof createDroppable> | undefined
  try {
    // oxlint-disable-next-line solid/reactivity -- stable identifier for createDroppable
    zoneDroppable = createDroppable(`${TABBAR_ZONE_PREFIX}${props.tileId}`)
  }
  catch { /* DragDropProvider context not available */ }

  /** The inline rename input, shared by the strip row and the sheet row. */
  const TabRenameInput: Component<{ tab: () => Tab }> = renameProps => (
    <input
      class={styles.tabEditInput}
      data-testid="tab-rename-input"
      type="text"
      value={editingValue()}
      onInput={e => setEditingValue(e.currentTarget.value)}
      onKeyDown={(e) => {
        e.stopPropagation()
        if (e.key === 'Enter') {
          e.preventDefault()
          commitEdit(renameProps.tab())
        }
        else if (e.key === 'Escape') {
          cancelEdit()
        }
      }}
      onClick={e => e.stopPropagation()}
      // Arms the focus half of the guard above. On the input's OWN focus, so it
      // covers the programmatic focus below and a user who clicks straight into
      // the field.
      onFocus={() => setRenameHeldCaret(true)}
      ref={(el) => {
        renameInputEl = el
        onCleanup(() => {
          if (renameInputEl === el)
            renameInputEl = undefined
        })
        requestAnimationFrame(() => {
          el.focus()
          el.select()
        })
      }}
    />
  )

  /**
   * Per-row DnD wiring, created by `rowSetup` in the FOR-ROW owner — outside
   * the `<Show>` — because the guarded body activators are a `createEffect`
   * and an effect created inside the Show's children evaluation is torn down
   * by a lookup flicker, mid-gesture. (The grip's activators live in the
   * `DragHandle` component, which owns its own scope and is safe.)
   *
   * The drag row itself comes from the guarded factory (`~/lib/dragRow.ts`),
   * which owns the activation-split protocol; the context-menu anchor is
   * created unconditionally so the ErrorBoundary fallbacks keep their menus
   * even when the sortable context is unavailable.
   */
  interface TabRowDnd {
    /** The guarded drag row: node-only ref, split activators, transform style. */
    row: GuardedDragRow
    /** Row-element anchor: the context menu and the guarded body activators. */
    rowEl: () => HTMLElement | undefined
    setRowEl: (el: HTMLElement) => void
  }

  // ONE factory serves two surfaces of different axes: the desktop strip is a
  // row and the mobile sheet is a column, so each passes its own. A row that
  // travelled on both would reach past its container and raise the scrollbar of
  // the other axis.
  const setupTabRowDnd = (axis: DragAxis) => (key: string): TabRowDnd | undefined => {
    if (key.startsWith('draft:'))
      return undefined
    const [rowEl, setRowEl] = createContextMenuAnchor()
    // The key is the row's identity for the whole of its life now, so the
    // sortable id is fixed at creation rather than re-derived from a `Tab`
    // the row no longer owns. Created HERE, in the for-row owner, so it
    // outlives a tick where the lookup misses.
    // `SectionDragContext` reads this data to keep a drag in its own pin group.
    // Getters, because the row stays mounted when the user pins the tab.
    const row = createGuardedSortableRow(key, {
      get tileId() {
        return props.tileId
      },
      get pinned() {
        return Boolean(tabByKey().get(key)?.pinned)
      },
    }, axis)
    // Mouse-only activation on the row body; the grip carries the raw
    // handlers, so touch drags start there and nowhere else.
    attachDragActivators(rowEl, row.bodyActivators, { touch: 'block' })
    return { row, rowEl, setRowEl }
  }

  function restoreFocusAfterClose(trigger: HTMLElement) {
    if (document.activeElement !== trigger)
      return () => {}
    const sourceBar = trigger.closest<HTMLElement>('[data-testid="tab-bar"]')
    const sheet = trigger.closest<HTMLElement>('[data-testid="tab-sheet"]')
    return (closed: void | boolean) => {
      const active = document.activeElement
      if (active !== document.body && active !== trigger)
        return
      if (closed === false) {
        trigger.focus()
        return
      }
      if (trigger.isConnected && active === trigger)
        return
      if (sheet?.isConnected && props.mobile?.overlay() === 'sheet') {
        const target = sheet.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
          ?? sheet.querySelector<HTMLElement>('[role="tab"],button:not(:disabled)')
          ?? sheet
        target.focus()
        return
      }
      focusTabBarAfterClose(props.focusedTileId?.(), sourceBar)
    }
  }

  async function closeReal(trigger: HTMLElement, tab: Tab) {
    const restore = restoreFocusAfterClose(trigger)
    restore(await props.onClose(tab))
  }

  /** How one row differs between the desktop strip and the mobile sheet. */
  interface TabRowSurface {
    rowClass: string
    rowTestId: string
    gripTestId: string
    /** The sheet shows its grip standing; the strip hides it under a fine pointer. */
    gripVisibility: 'auto' | 'always'
    menuTestId: string
    /** The label, with its surface-specific clipping and tooltip. */
    renderLabel: () => JSX.Element
    /** What a click or Enter does: select the tab, and on the sheet close it too. */
    activate: () => void
    /** The strip's mouse conveniences; the sheet has none of them. */
    onAuxClick?: (e: MouseEvent) => void
    onDblClick?: (e: MouseEvent) => void
  }

  // `tab` is an ACCESSOR, not a value: the row outlives any single `Tab` object
  // now that the `<For>` keys on `ids()`, so every field has to be read through
  // it to stay live. Reading it once here would freeze the row at whatever the
  // tab looked like when it mounted.
  const renderTabRow = (tab: () => Tab, dnd: TabRowDnd | undefined, surface: TabRowSurface) => {
    const [keyboardTarget, setKeyboardTarget] = createSignal<HTMLButtonElement>()
    const row = dnd?.row
    const isClosing = () => props.closingTabKeys?.has(tabKey(tab())) ?? false
    const canRename = () => canRenameTab(props.archived, tab())
    // Suppress the click that fires on pointerup after a drag: dropping a row
    // back on itself must not also select it (and on the sheet, close it).
    let wasDragging = false
    createEffect(() => {
      if (row?.isActiveDraggable)
        wasDragging = true
    })
    return (
      <div
        ref={(el) => {
          dnd?.setRowEl(el)
          // Node registration only — activation is on the guarded body and
          // the grip above, never attached wholesale: a touch press on the
          // row must not reach the drag sensor at all.
          row?.ref(el)
        }}
        data-selected={selectedKey() === tabKey(tab())}
        aria-selected={selectedKey() === tabKey(tab())}
        class={surface.rowClass}
        classList={{ [styles.tabDragging]: row?.isActiveDraggable }}
        style={dnd
          ? dnd.row.style()
          : undefined}
        role="group"
        aria-label={tabDisplayLabel(tab())}
        data-testid={surface.rowTestId}
        data-tab-type={tabTypeLabel(tab().type)}
        data-tab-id={tab().id}
        data-attention-mode={tabAttentionModeAttr(tab().attentionMode)}
        data-pinned={tab().pinned
          ? 'true'
          : undefined}
        data-terminal-status={terminalDisplayStatus(tab(), props.isWorkerStreamOnline)}
        onClick={() => {
          if (wasDragging) {
            wasDragging = false
            return
          }
          recordStripClick(tabKey(tab()))
          surface.activate()
        }}
        onAuxClick={surface.onAuxClick}
        onDblClick={surface.onDblClick}
      >
        <DragHandle visibility={surface.gripVisibility} activators={() => row?.gripActivators()} testId={surface.gripTestId} />
        <Show
          when={editingTabKey() === tabKey(tab())}
          fallback={(
            <button
              type="button"
              ref={setKeyboardTarget}
              role="tab"
              data-drag-row-body=""
              class={styles.selectTab}
              tabIndex={tabStop(tabKey(tab()))}
              aria-selected={selectedKey() === tabKey(tab())}
              aria-controls={`panel-${tab().id}`}
              aria-label={tabDisplayLabel(tab())}
              // The marker is outside this button, so the focus alone does not reach it.
              aria-description={tab().pinned ? 'Pinned' : undefined}
              onFocus={() => setRoving(tabKey(tab()))}
              onKeyDown={event => moveFocus(event, tabKey(tab()), () => {
                if (canCloseTab(props.archived, tab()) && !isClosing())
                  void closeReal(event.currentTarget, tab())
              })}
            >
              <span class={styles.tabIcon}>
                <TabRefIcons tab={tab()} working={!props.archived && isTabWorking(tab(), props.isWorkerStreamOnline)} />
              </span>
              {surface.renderLabel()}
            </button>
          )}
        >
          <TabRenameInput tab={tab} />
        </Show>
        <TabAttentionModeIndicator mode={tab().attentionMode} class={styles.attentionModeIndicator} />
        <Show when={tab().tabStatus}>
          {status => <TabStatusBadge status={status()} />}
        </Show>
        <Show when={tabProgressView(tab())}>
          {progress => <TabProgressWash progress={progress()} />}
        </Show>
        <Show when={tab().hasNotification || tab().pinned || canCloseTab(props.archived, tab())}>
          <span class={styles.tabTrailingSlot}>
            <Show when={tab().hasNotification}>
              <NotificationDot testId="tab-notification" class={styles.tabTrailingResting} />
            </Show>
            <Show when={tab().pinned}>
              <TabBarTooltip text="Pinned">
                <PinnedMarker class={styles.tabPin} testId="tab-pin" />
              </TabBarTooltip>
            </Show>
            <Show when={canCloseTab(props.archived, tab())}>
              <IconButton
                icon={X}
                class={styles.tabClose}
                state={isClosing()
                  ? IconButtonState.Loading
                  : IconButtonState.Enabled}
                data-testid="tab-close"
                data-closing={isClosing() || undefined}
                title="Close Tab"
                onPointerDown={e => e.stopPropagation()}
                onClick={(e) => {
                  e.stopPropagation()
                  recordStripClick('__close__')
                  if (isClosing())
                    return
                  void closeReal(e.currentTarget, tab())
                }}
              />
            </Show>
          </span>
        </Show>
        {/* Outside the close block: a tab that cannot be closed can still be
            renamed or popped out. The menu host collapses to `display: contents`,
            so it costs the row no layout either way. The optional props are
            omitted, not undefined: absent is what hides each item. */}
        <TabContextMenu
          {...(dnd?.rowEl !== undefined
            ? { contextMenuFor: dnd.rowEl, contextMenuKeyboardTarget: keyboardTarget }
            : {})}
          data-testid={surface.menuTestId}
          {...(props.tabItemOps?.onLocateTab
            ? {
                onLocate: () => props.tabItemOps?.onLocateTab?.(tab()),
              }
            : {})}
          {...(canRename()
            ? {
                onRename: () => startEditing(tab()),
              }
            : {})}
          {...(!props.archived
            ? {
                onClose: () => props.onClose(tab()),
              }
            : {})}
          {...(!props.archived && props.newTab.onReopenClosedTab
            ? {
                onReopenClosedTab: () => props.newTab.onReopenClosedTab?.(),
                canReopenClosedTab: Boolean(props.newTab.canReopenClosedTab),
              }
            : {})}
          isClosing={isClosing()}
          {...sharedTabMenuActions(tab(), props.tabItemOps, props.archived)}
          {...(() => {
            // Hoisted per evaluation so the spread narrows and stays reactive.
            const pop = props.tabPop?.(tab())
            return pop !== undefined
              ? { pop }
              : {}
          })()}
        />
      </div>
    )
  }

  /** A row of the desktop strip. */
  const renderStripRow = (tab: () => Tab, dnd?: TabRowDnd) => renderTabRow(tab, dnd, {
    rowClass: styles.tab,
    rowTestId: 'tab',
    gripTestId: 'tab-drag-handle',
    gripVisibility: 'auto',
    menuTestId: 'tab-bar-tab-menu',
    renderLabel: () => (
      <TabTextWithTooltip
        label={tabDisplayLabel(tab())}
        tooltip={tabTooltipText(tab())}
        showWhen={tabTooltipShowWhen(tab())}
        status={terminalDisplayStatus(tab(), props.isWorkerStreamOnline)}
      />
    ),
    activate: () => handleTabChange(tabKey(tab())),
    onAuxClick: (e: MouseEvent) => {
      if (e.button === 1) {
        e.preventDefault()
        if (!canCloseTab(props.archived, tab()) || props.closingTabKeys?.has(tabKey(tab())))
          return
        void props.onClose(tab())
      }
    },
    onDblClick: (e: MouseEvent) => {
      e.preventDefault()
      e.stopPropagation()
      const current = tab()
      if (prevStripClickTarget !== null && prevStripClickTarget !== tabKey(current))
        return
      if (canRenameTab(props.archived, current))
        startEditing(current)
    },
  })

  /** A row of the mobile tab sheet. */
  const renderSheetRow = (tab: () => Tab, dnd?: TabRowDnd) => renderTabRow(tab, dnd, {
    rowClass: styles.sheetRow,
    rowTestId: 'tab-sheet-row',
    gripTestId: 'tab-sheet-drag-handle',
    gripVisibility: 'always',
    menuTestId: 'tab-sheet-row-menu',
    renderLabel: () => <span class={styles.sheetRowLabel}>{tabDisplayLabel(tab())}</span>,
    activate: () => {
      handleTabChange(tabKey(tab()))
      props.mobile?.onCloseSheet()
    },
  })

  const renderItem = (item: () => StripItem, axis: DragAxis, dnd?: TabRowDnd) => {
    const current = item()
    if (current.kind === 'crdt') {
      const tab = () => (item() as Extract<StripItem, { kind: 'crdt' }>).tab
      const key = keyOf(current)
      return (
        <>
          {axis === 'x'
            ? renderStripRow(tab, dnd)
            : renderSheetRow(tab, dnd)}
          <Show when={lastPinnedKey() === key}>
            <div
              class={axis === 'x'
                ? styles.pinnedDivider
                : styles.sheetPinnedDivider}
              aria-hidden="true"
              data-testid={axis === 'x'
                ? 'tab-pinned-divider'
                : 'tab-sheet-pinned-divider'}
            />
          </Show>
        </>
      )
    }
    const d = current.draft
    const key = keyOf(current)
    const close = (trigger: HTMLElement) => {
      const restore = restoreFocusAfterClose(trigger)
      props.launcher?.close(d, () => restore(true))
    }
    const draftIcon = () => (d.origin.forkId
      ? GitFork
      : LAUNCH_MODE_ICONS[d.mode])
    return (
      <div
        class={axis === 'x'
          ? styles.tab
          : styles.sheetRow}
        data-testid="draft-tab"
        data-draft-id={d.id}
        data-selected={selectedKey() === key}
        onDblClick={e => e.stopPropagation()}
        onAuxClick={(e) => {
          if (e.button === 1) {
            e.preventDefault()
            e.stopPropagation()
            close(e.currentTarget)
          }
        }}
      >
        <Show when={axis === 'y'}>
          <span class={styles.sheetGripSpacer} aria-hidden="true" />
        </Show>
        <button
          class={styles.selectTab}
          type="button"
          role="tab"
          aria-controls={`launcher-${d.id}`}
          aria-selected={selectedKey() === key}
          tabIndex={tabStop(key)}
          onFocus={() => setRoving(key)}
          onKeyDown={event => moveFocus(event, key, () => close(event.currentTarget))}
          onClick={() => {
            recordStripClick(key)
            props.launcher?.drafts.selectDraft(d.id)
            props.mobile?.onCloseSheet()
          }}
        >
          <span class={styles.draftTabIcon}><Icon icon={draftIcon()} size="xs" /></span>
          <Show when={isDraftDirty(d) && d.phase === 'editing'}>
            <span class={styles.draftDirtyDot} data-testid="draft-dirty-dot" aria-hidden="true" />
          </Show>
          <span class={axis === 'x'
            ? styles.tabText
            : styles.sheetRowLabel}
          >
            {draftTabLabel(d)}
          </span>
        </button>
        <IconButton
          icon={X}
          class={styles.tabClose}
          data-testid="tab-close"
          title="Close Local Draft"
          onPointerDown={e => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation()
            recordStripClick('__close__')
            close(e.currentTarget)
          }}
        />
      </div>
    )
  }

  const onNewTabMenuToggle = (open: boolean) => {
    if (open)
      props.newTab.onOpenMenu?.()
  }

  // Shared menu items for "More options" (used in full, collapsed-new-tab, and collapsed-overflow menus)
  const renderMoreMenuItems = () => (
    <>
      {/* `shortcuts`: these items start in the folder of the active tab, as
          app.newAgent and app.newTerminal do, so the hints are true here. The
          branch context menu renders the same block WITHOUT them, because
          there the items start in the checkout of that branch instead. */}
      <NewTabMenuItems
        shortcuts
        {...(props.newTab.availableProviders !== undefined
          ? { availableProviders: props.newTab.availableProviders }
          : {})}
        {...(props.newTab.availableShells !== undefined
          ? { availableShells: props.newTab.availableShells }
          : {})}
        {...(props.newTab.defaultShell !== undefined
          ? { defaultShell: props.newTab.defaultShell }
          : {})}
        onNewAgent={provider => props.newTab.onNewAgent(provider)}
        onNewAgentAdvanced={() => props.newTab.onNewAgentAdvanced?.()}
        onNewTerminalWithShell={shell => props.newTab.onNewTerminalWithShell?.(shell)}
        onNewTerminalAdvanced={() => props.newTab.onNewTerminalAdvanced?.()}
        onNewBrowser={() => props.newTab.onNewBrowser?.()}
        browserInfo={props.newTab.browserInfo}
      />
      <Show when={props.newTab.onReopenClosedTab}>
        <hr />
        <button
          type="button"
          role="menuitem"
          data-testid="menu-reopen-closed-tab"
          disabled={!props.newTab.canReopenClosedTab}
          onClick={() => {
            if (props.newTab.canReopenClosedTab)
              props.newTab.onReopenClosedTab?.()
          }}
        >
          <Icon icon={Undo2} size="sm" />
          <DropdownMenuItemContent
            label="Reopen Closed Tab"
            {...optionalProp('detail', getPrimaryShortcutHintText('app.reopenClosedTab'))}
          />
        </button>
      </Show>
      <hr />
      <li class={menuSectionHeader}>Advanced</li>
      <DropdownMenuCheckableItem
        kind="checkbox"
        label="Expand Agent Thoughts"
        checked={prefs.expandAgentThoughts()}
        onSelect={() => {
          void prefs.setExpandAgentThoughts(!prefs.expandAgentThoughts())
        }}
      />
      <DropdownMenuCheckableItem
        kind="checkbox"
        label="Show Hidden Messages"
        checked={prefs.showHiddenMessages()}
        onSelect={() => {
          void prefs.setShowHiddenMessages(!prefs.showHiddenMessages())
        }}
      />
    </>
  )

  /**
   * The collapsed "+" new-tab dropdown, shared by the minimal strip variant
   * and the mobile bar — one UI in two visibility regimes, kept in lockstep
   * by one component.
   */
  const AddTab = () => (
    <IconButton
      icon={Plus}
      title={shortcutHint('New Tab', 'app.newAgent')}
      aria-label="New Tab"
      size="md"
      data-testid="new-tab-button"
      onClick={() => props.newTab.onNewAgentAdvanced?.()}
    />
  )
  const CollapsedNewTabMenu: Component<{ wrapperClass: string }> = menuProps => (
    <div class={menuProps.wrapperClass}>
      <AddTab />
      <DropdownMenu
        onToggle={onNewTabMenuToggle}
        trigger={triggerProps => (
          <IconButton
            icon={ChevronDown}
            iconSize="md"
            size="md"
            state={moreMenuLoading()
              ? IconButtonState.Loading
              : IconButtonState.Enabled}
            title="More Tab Options"
            data-testid="collapsed-new-tab-button"
            {...triggerProps}
          />
        )}
      >
        {renderMoreMenuItems()}
      </DropdownMenu>
    </div>
  )

  return (
    <div class={styles.tabBar} data-testid="tab-bar" data-tab-bar-tile-id={props.tileId} tabIndex={-1}>
      <Show
        when={props.mobile}
        fallback={(
          <>
            <div
              role="tablist"
              ref={(el) => {
                tabListRef = el
                zoneDroppable?.(el)
              }}
              class={styles.tabList}
              classList={{
                [styles.tabListDropTarget]: isDropTarget(),
              }}
              data-testid="tab-list"
              onDblClick={(e: MouseEvent) => {
                const target = e.target as HTMLElement
                if (target.closest('[data-testid="tab"]'))
                  return
                props.newTab.onNewAgentAdvanced?.()
              }}
            >
              <ErrorBoundary fallback={(
                // No sortable: this fallback exists to render the strip when the drag
                // machinery is what threw, so it must not touch it. The menu
                // anchor survives — setupTabRowDnd creates it unconditionally.
                <KeyedFor each={rows.keys()} lookup={key => rows.byKey().get(key)} rowSetup={setupTabRowDnd('x')}>
                  {(tab, _key, dnd) => renderItem(tab, 'x', dnd)}
                </KeyedFor>
              )}
              >
                <SortableProvider ids={ids()}>
                  <KeyedFor
                    each={rows.keys()}
                    lookup={key => rows.byKey().get(key)}
                    rowSetup={setupTabRowDnd('x')}
                  >
                    {(tab, _key, dnd) => renderItem(tab, 'x', dnd)}
                  </KeyedFor>
                </SortableProvider>
              </ErrorBoundary>
            </div>

            <Show when={props.newTab.showAddButton}>
              {/* Full: draft-tab buttons (Agent, Terminal, Browser) + dropdown menu */}
              <div class={styles.newTabWrapper}>
                <IconButton
                  icon={LAUNCH_MODE_ICONS.agent}
                  iconSize="md"
                  size="md"
                  title={shortcutHint('New Agent', 'app.newAgent')}
                  aria-label="New Agent"
                  data-testid="new-tab-button"
                  onClick={() => props.newTab.onNewAgentAdvanced?.()}
                />
                <IconButton
                  icon={LAUNCH_MODE_ICONS.terminal}
                  iconSize="md"
                  size="md"
                  title={shortcutHint('New Terminal', 'app.newTerminal')}
                  aria-label="New Terminal"
                  data-testid="new-terminal-button"
                  onClick={() => props.newTab.onNewTerminalAdvanced?.()}
                />
                <IconButton
                  icon={LAUNCH_MODE_ICONS.browser}
                  iconSize="md"
                  size="md"
                  state={browserDisabledReason()
                    ? IconButtonState.Disabled
                    : IconButtonState.Enabled}
                  title={browserDisabledReason() ?? 'New Browser'}
                  aria-label="New Browser"
                  data-testid="new-browser-button"
                  onClick={() => props.newTab.onNewBrowser?.()}
                />
                <DropdownMenu
                  onToggle={onNewTabMenuToggle}
                  trigger={triggerProps => (
                    <TabBarTooltip text="More Options">
                      <IconButton
                        icon={ChevronDown}
                        iconSize="md"
                        size="md"
                        state={moreMenuLoading()
                          ? IconButtonState.Loading
                          : IconButtonState.Enabled}
                        data-testid="tab-more-menu"
                        {...triggerProps}
                      />
                    </TabBarTooltip>
                  )}
                >
                  {renderMoreMenuItems()}
                </DropdownMenu>
              </div>

              {/* Minimal: collapsed "+" button with new-tab + more options */}
              <CollapsedNewTabMenu wrapperClass={styles.collapsedNewTab} />

              {/* Micro: collapsed "..." button with everything including tile actions */}
              <div class={styles.collapsedOverflow}>
                <DropdownMenu
                  onToggle={onNewTabMenuToggle}
                  trigger={triggerProps => (
                    <IconButton
                      icon={Ellipsis}
                      iconSize="md"
                      size="md"
                      state={moreMenuLoading()
                        ? IconButtonState.Loading
                        : IconButtonState.Enabled}
                      data-testid="collapsed-overflow-button"
                      {...triggerProps}
                    />
                  )}
                >
                  {renderMoreMenuItems()}
                  <Show when={props.tileActions}>
                    {actions => (
                      <>
                        <hr />
                        <li class={menuSectionHeader}>Tile</li>
                        <TileActionsMenu
                          actions={actions()}
                          withIcons
                          // Default size 2×2 from the overflow menu — the micro
                          // path doesn't have room for a hover-grid. Power users
                          // can use the full-mode popover.
                          onMakeGridClick={() => actions().onMakeGrid(2, 2)}
                          makeGridLabel="Make a 2×2 Grid"
                        />
                      </>
                    )}
                  </Show>
                </DropdownMenu>
              </div>
            </Show>
          </>
        )}
      >
        {(mobile) => {
          const isSheetOpen = () => mobile().overlay() === 'sheet'
          const isLeftOpen = () => mobile().overlay() === 'left'
          const isRightOpen = () => mobile().overlay() === 'right'
          // Closing the last tab from inside the sheet removes the chip —
          // the sheet's only toggle — so the sheet closes with it instead
          // of staying open over the empty tile state with no bar control
          // left to dismiss it by (the scrim still works, but it should
          // not have to).
          createEffect(() => {
            if (items().length === 0 && !hasPending() && isSheetOpen())
              mobile().onCloseSheet()
          })
          return (
            <>
              {/* Mobile has no CustomTitlebar, so the app menu sits at the far
                  left of the tab bar — always reachable even with no workspace
                  or an archived workspace, matching desktop's hamburger menu. */}
              <DropdownMenu
                trigger={triggerProps => (
                  <IconButton
                    icon={Menu}
                    iconSize="lg"
                    size="xl"
                    aria-label="Menu"
                    data-testid="app-menu-trigger"
                    {...triggerProps}
                  />
                )}
                data-testid="app-menu"
              >
                <UserMenuItems />
              </DropdownMenu>

              <IconButton
                icon={isLeftOpen()
                  ? PanelLeftFilled
                  : PanelLeft}
                iconSize="lg"
                size="xl"
                aria-label="Toggle Workspaces"
                aria-expanded={isLeftOpen()}
                onClick={() => mobile().onToggleDrawer('left')}
              />

              {/* Mobile: the strip collapses to a chip that opens the tab sheet.
                  The chip is hidden while the tile has no tabs — a "0" chip that
                  toggles an empty sheet explains nothing, and the main area's
                  empty-state buttons are the affordance for creating the first
                  tab. Its flex role (filling the middle so the files toggle
                  lands at the right end) is held by a spacer in its absence. */}
              <Show
                when={items().length > 0 || hasPending()}
                fallback={<div class={styles.mobileBarSpacer} data-testid="tab-bar-spacer" aria-hidden="true" />}
              >
                <button
                  type="button"
                  class={styles.tabChip}
                  data-testid="tab-chip"
                  aria-haspopup="dialog"
                  aria-expanded={isSheetOpen()}
                  onClick={() => mobile().onToggleSheet()}
                >
                  {/* Always truthy here — the chip renders only with tabs — but
                      `<Show>` is still the narrowest way to hand the row a live
                      tab accessor. */}
                  <Show
                    when={chipTab()}
                    fallback={(
                      <span>
                        {displayed()?.kind === 'draft'
                          ? draftTabLabel((displayed() as Extract<StripItem, { kind: 'draft' }>).draft)
                          : items().length
                            ? 'New Tab'
                            : 'Pending launches'}
                      </span>
                    )}
                  >
                    {tab => (
                      <>
                        <Show when={tabProgressView(tab())}>
                          {progress => <TabProgressWash progress={progress()} />}
                        </Show>
                        <span class={styles.tabIcon}>
                          <TabRefIcons tab={tab()} working={!props.archived && isTabWorking(tab(), props.isWorkerStreamOnline)} />
                        </span>
                        <span class={styles.mobileClippedLabel}>{tabDisplayLabel(tab())}</span>
                        <Show when={tab().hasNotification}>
                          <NotificationDot testId="tab-notification" />
                        </Show>
                        <Show when={tab().pinned}>
                          <PinnedMarker class={styles.tabPin} testId="tab-chip-pin" />
                        </Show>
                      </>
                    )}
                  </Show>
                  <span class="badge compact" data-variant="secondary" data-testid="tab-chip-count">{items().length}</span>
                  <ChevronDown size={14} class={styles.tabChipChevron} />
                </button>
              </Show>

              {/* Mobile keeps the single "+" new-tab dropdown. The mobile bar
                  has no [data-tile-size] ancestor (it renders outside any Tile),
                  so the tile-size rules that reveal `collapsedNewTab` never
                  apply — this variant is visible on its own. */}
              <Show when={props.newTab.showAddButton}>
                <CollapsedNewTabMenu wrapperClass={styles.mobileNewTab} />
              </Show>

              <IconButton
                icon={isRightOpen()
                  ? PanelRightFilled
                  : PanelRight}
                iconSize="lg"
                size="xl"
                aria-label="Toggle Files"
                aria-expanded={isRightOpen()}
                onClick={() => mobile().onToggleDrawer('right')}
              />
            </>
          )
        }}
      </Show>

      {/* The mobile tab sheet, fixed-positioned within the tab bar's stacking
          context — which itself paints above the drawers — so it covers an
          open drawer. Its open state and mutual exclusion with the drawers
          live in the shell's overlay state, not here. */}
      <Show when={props.mobile}>
        {mobile => (
          <TabSheet
            open={() => mobile().overlay() === 'sheet'}
            onClose={mobile().onCloseSheet}
            tileId={props.tileId}
            tabCount={() => items().length}
            recovery={props.launcher && <PendingLaunches launcher={props.launcher} />}
          >
            <Show
              when={items().length > 0}
              fallback={<div class={styles.sheetEmpty}>No tabs</div>}
            >
              <ErrorBoundary fallback={(
                <KeyedFor each={rows.keys()} lookup={key => rows.byKey().get(key)} rowSetup={setupTabRowDnd('y')}>
                  {(tab, _key, dnd) => renderItem(tab, 'y', dnd)}
                </KeyedFor>
              )}
              >
                <SortableProvider ids={ids()}>
                  <KeyedFor
                    each={rows.keys()}
                    lookup={key => rows.byKey().get(key)}
                    rowSetup={setupTabRowDnd('y')}
                  >
                    {(tab, _key, dnd) => renderItem(tab, 'y', dnd)}
                  </KeyedFor>
                </SortableProvider>
              </ErrorBoundary>
            </Show>
          </TabSheet>
        )}
      </Show>
    </div>
  )
}
