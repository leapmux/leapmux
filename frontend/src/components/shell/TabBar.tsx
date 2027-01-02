import type { Component, JSX } from 'solid-js'
import type { MobileOverlay } from './MobileLayout'
import type { NavigationControlsProps } from './NavigationControls'
import type { TileActions } from './TileActionsMenu'
import type { Launcher } from './useLauncher'
import type { TabPopAction } from '~/components/common/TabContextMenu'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { StartInlineRenameOptions } from '~/lib/inlineRenameSession'
import type { StripItem } from '~/stores/draftStrip'
import type { Tab, TabItemOps } from '~/stores/tab.types'
import type { WorkerBrowserInfo } from '~/stores/workerBrowserInfo.store'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import GitFork from 'lucide-solid/icons/git-fork'
import Menu from 'lucide-solid/icons/menu'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import PanelLeft from 'lucide-solid/icons/panel-left'
import PanelRight from 'lucide-solid/icons/panel-right'
import Plus from 'lucide-solid/icons/plus'
import Search from 'lucide-solid/icons/search'
import Undo2 from 'lucide-solid/icons/undo-2'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, on, onCleanup, onMount, Show } from 'solid-js'
import { createContextMenuAnchor, DropdownMenu, DropdownMenuCheckableItem, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { TabRefIcons } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { InlineRenameInput } from '~/components/common/InlineRenameInput'
import { browserUnavailableReason, NewTabMenuItems } from '~/components/common/NewTabMenuItems'
import { NotificationDot } from '~/components/common/NotificationDot'
import { PinnedMarker } from '~/components/common/PinnedMarker'
import { tabAttentionModeAttr, TabAttentionModeIndicator } from '~/components/common/TabAttentionModeIndicator'
import { sharedTabMenuActions, TabContextMenu } from '~/components/common/TabContextMenu'
import { TabStatusBadge } from '~/components/common/TabStatusBadge'
import { TabTooltip } from '~/components/common/TabTooltip'
import { Tooltip } from '~/components/common/Tooltip'
import { DraftsTriggerPill } from '~/components/review/DraftsTriggerPill'
import { usePreferences } from '~/context/PreferencesContext'
import { TAB_TYPE_WIRE_TOKEN } from '~/generated/contracts/tab-types'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createInlineRenameSession } from '~/lib/inlineRenameSession'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { optionalProp } from '~/lib/optionalProp'
import { createRowWindow, RowGap } from '~/lib/rowWindow'
import { getPrimaryShortcutHintText, shortcutHint } from '~/lib/shortcuts/display'
import { bindTabRowTapHandlers, createTabTapController, isEmbeddedRowControl } from '~/lib/tabDoubleTap'
import { draftTabLabel, isDraftDirty } from '~/stores/draftTabs.store'
import { canCloseTab, canRenameTab, isTabWorking, tabDetails, tabDisplayLabel, tabKey, terminalDisplayStatus } from '~/stores/tab.helpers'
import { menuSectionHeader } from '~/styles/shared.css'
import { useAgentTabHover } from './agentTabHover'
import { LAUNCH_MODE_ICONS } from './launcherHelpers'
import { NavigationHistoryPopover } from './NavigationHistoryPopover'
import { PendingLaunches } from './PendingLaunches'
import { PanelLeftFilled, PanelRightFilled } from './SidebarIcons'
import * as styles from './TabBar.css'
import { TabSheet } from './TabSheet'
import { terminalStatusClassList } from './terminalStatus'
import { TileActionsMenu } from './TileActionsMenu'
import { focusTabBarAfterClose } from './tileLifecycle'
import { UserMenuItems } from './UserMenuItems'

const TabBarTooltip: Component<{ text: string | undefined, children: JSX.Element }> = tipProps => (
  <Tooltip text={tipProps.text}>
    <span class={styles.tooltipTrigger}>
      {tipProps.children}
    </span>
  </Tooltip>
)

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
  onOpenSideChats?: () => void
  onNewComputer?: () => void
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
  draftCount?: () => number
  onToggleDrafts?: () => void
  onOpenSearch: () => void
}

interface TabBarProps {
  launcher?: Launcher | undefined
  workspaceId: string
  tileId: string
  tabs: Tab[]
  childCount: (tab: Tab) => number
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
  /** Mobile global navigation history controls (app menu items, popover host, and TabSheet arrows). */
  navigation?: NavigationControlsProps | undefined
}

export const TabBar: Component<TabBarProps> = (props) => {
  const prefs = usePreferences()
  const browserDisabledReason = () => browserUnavailableReason(props.newTab.browserInfo)
  const moreMenuLoading = () => Boolean(props.newTab.newShellLoading || props.newTab.newAgentLoadingProvider)

  let tabListRef: HTMLDivElement | undefined
  const tapController = createTabTapController()
  onCleanup(() => tapController.dispose())

  /**
   * Rows keyed on TAB KEYS, not on the `Tab` objects -- see {@link createKeyedRows}.
   *
   * This strip is where that matters most: a row holds the inline rename
   * `<input>`, so remounting it mid-rename destroys the element the user is
   * typing into.
   */
  const { byKey: tabByKey } = createKeyedRows(() => props.tabs, tabKey)

  const realSelection = createMemo(() => {
    const key = props.activeTabKey
    return key ? tabByKey().get(key) : undefined
  })
  const displayed = createMemo(() => props.launcher?.drafts.displayedItem(props.tileId, realSelection(), props.tabs))
  const chipTab = () => {
    const item = displayed()
    return item?.kind === 'draft'
      ? undefined
      : item?.tab ?? realSelection() ?? props.tabs[0]
  }
  const chip = createMemo(() => {
    const tab = props.mobile && chipTab()
    return tab && { tab, details: tabDetails(tab, props.childCount(tab)) }
  })
  const hasPending = () => (props.launcher?.drafts.pending().length ?? 0) > 0

  const renameSession = createInlineRenameSession<Tab>({
    keyOf: tabKey,
    labelOf: tabDisplayLabel,
    lookup: key => tabByKey().get(key),
    canRename: tab => canRenameTab(props.archived, tab),
    onCommit: (tab, value) => props.onRename(tab, value),
    registerEditing: fn => props.isEditingRef?.(fn),
  })
  const startEditing = (tab: Tab, startOpts?: StartInlineRenameOptions) => {
    renameSession.startEditing(tab, startOpts)
  }
  createEffect(() => {
    const mobile = props.mobile
    if (mobile && mobile.overlay() !== 'sheet')
      renameSession.cancelEdit()
  })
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
  const selectedKey = createMemo(() => {
    const item = displayed()
    return item
      ? keyOf(item)
      : props.activeTabKey
  })
  const [sheetScroller, setSheetScroller] = createSignal<HTMLElement>()
  const sheet = createRowWindow({
    keys: () => sheetScroller() ? rows.keys() : [],
    list: () => sheetScroller()?.firstElementChild ?? undefined,
    scroller: sheetScroller,
    rowHeight: styles.sheetRowHeight,
    // Always include the pinned divider so its height stays in the document.
    retain: () => [selectedKey(), roving(), lastPinnedKey(), renameSession.editingKey()],
  })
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
    const list = (event.currentTarget as HTMLElement).closest('[role="tablist"]')
    const target = order[next]!
    setRoving(target)
    const position = props.mobile ? sheet.keys().indexOf(target) : next
    list?.querySelectorAll<HTMLElement>('[role="tab"]')[position]?.focus()
  }

  const handleTabChange = (value: string) => {
    const tab = tabByKey().get(value)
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
    layout: 'strip' | 'sheet'
    rowClass: string
    rowTestId: string
    menuTestId: string
    /** What a click or Enter does: select the tab, and on the sheet close it too. */
    activate: () => void
    /** Activate on primary-button fine-pointer `pointerdown` (desktop strip only). */
    activateOnPointerDown: boolean
    /** Middle-click close on the desktop strip; the sheet has no middle-click. */
    onAuxClick?: (e: MouseEvent) => void
  }

  // `tab` is an ACCESSOR, not a value: the row outlives any single `Tab` object
  // now that the list groups rows by tab key, so every field has to be read through
  // it to stay live. Reading it once here would freeze the row at whatever the
  // tab looked like when it mounted.
  const renderTabIcon = (tab: () => Tab, closing: () => boolean) => (
    <span class={styles.tabIcon}>
      <TabRefIcons
        tab={tab()}
        working={!props.archived && isTabWorking(tab(), props.isWorkerStreamOnline)}
        closing={closing()}
      />
    </span>
  )

  const renderTabRow = (tab: () => Tab, surface: TabRowSurface) => {
    const [keyboardTarget, setKeyboardTarget] = createSignal<HTMLButtonElement>()
    const [rowEl, setRowEl] = createContextMenuAnchor()
    const details = createMemo(() => tabDetails(tab(), props.childCount(tab())))
    const isClosing = () => props.closingTabKeys?.has(tabKey(tab())) ?? false
    const canRename = () => canRenameTab(props.archived, tab())
    const bindHover = useAgentTabHover(tab, details, surface.layout, () =>
      isClosing() || renameSession.editingKey() === tabKey(tab())
      || (surface.layout === 'sheet' && props.mobile?.overlay() !== 'sheet'))
    const tapHandlers = bindTabRowTapHandlers(tapController, {
      key: () => tabKey(tab()),
      canRename,
      activateOnPointerDown: () => surface.activateOnPointerDown && !renameSession.editingKey(),
      activate: surface.activate,
      onDoubleTap: () => startEditing(tab(), { focusSync: true }),
    })
    return (
      <div
        ref={(el) => {
          setRowEl(el)
          bindHover?.(el)
        }}
        data-selected={selectedKey() === tabKey(tab())}
        aria-selected={selectedKey() === tabKey(tab())}
        class={surface.rowClass}
        role="group"
        aria-label={details().title}
        data-testid={surface.rowTestId}
        data-tab-type={tabTypeLabel(tab().type)}
        data-tab-id={tab().id}
        data-attention-mode={tabAttentionModeAttr(tab().attentionMode)}
        data-pinned={tab().pinned
          ? 'true'
          : undefined}
        data-closing={isClosing()
          ? 'true'
          : undefined}
        data-terminal-status={terminalDisplayStatus(tab(), props.isWorkerStreamOnline)}
        onPointerDown={tapHandlers.onPointerDown}
        onPointerMove={tapHandlers.onPointerMove}
        onPointerUp={tapHandlers.onPointerUp}
        onPointerCancel={tapHandlers.onPointerCancel}
        onClick={tapHandlers.onClick}
        onAuxClick={surface.onAuxClick}
        onDblClick={tapHandlers.onDblClick}
      >
        <Show
          when={renameSession.editingKey() === tabKey(tab())}
          fallback={(
            <button
              type="button"
              ref={setKeyboardTarget}
              data-drag-row-body=""
              role="tab"
              class={styles.selectTab}
              tabIndex={tabStop(tabKey(tab()))}
              aria-selected={selectedKey() === tabKey(tab())}
              aria-setsize={sheet.size()}
              aria-posinset={sheet.position(tabKey(tab()))}
              aria-controls={`panel-${tab().id}`}
              aria-label={details().title}
              aria-description={details().description}
              onMouseDown={(e) => {
                // Prevent <button role="tab"> from stealing DOM focus away from
                // xterm.textarea or the composer right after fine-pointer
                // pointerdown activates an Agent or Terminal tab. Keep native
                // focus on every other tab so clicking it moves focus out of
                // sidebar inputs and supports keyboard strip nav.
                const t = tab().type
                if (
                  surface.activateOnPointerDown
                  && e.button === 0
                  && (t === TabType.AGENT || t === TabType.TERMINAL)
                  && !renameSession.editingKey()
                  && !isEmbeddedRowControl(e.target)
                ) {
                  e.preventDefault()
                }
              }}
              onFocus={() => setRoving(tabKey(tab()))}
              onKeyDown={event => moveFocus(event, tabKey(tab()), () => {
                if (canCloseTab(props.archived, tab()) && !isClosing())
                  void closeReal(event.currentTarget, tab())
              })}
            >
              {renderTabIcon(tab, isClosing)}
              <TabAttentionModeIndicator mode={tab().attentionMode} class={styles.attentionModeIndicator} />
              <TabTooltip details={details()} disabled={!!bindHover}>
                <span
                  class={surface.layout === 'strip' ? styles.tabText : styles.sheetRowLabel}
                  classList={terminalStatusClassList(terminalDisplayStatus(tab(), props.isWorkerStreamOnline))}
                >
                  {details().title}
                </span>
              </TabTooltip>
              <Show when={surface.layout === 'sheet'}>
                <Check size={14} class={styles.sheetCheck} aria-hidden="true" />
              </Show>
            </button>
          )}
        >
          <InlineRenameInput session={renameSession} item={tab()} class={styles.tabEditInput} testId="tab-rename-input" />
        </Show>
        <TabStatusBadge details={details()} layout={surface.layout} disableTooltip={!!bindHover} />
        <Show when={tab().hasNotification || tab().pinned || canCloseTab(props.archived, tab())}>
          <span class={styles.tabTrailingSlot}>
            <Show when={tab().hasNotification}>
              <NotificationDot testId="tab-notification" class={styles.tabTrailingResting} />
            </Show>
            <Show when={tab().pinned}>
              <TabBarTooltip text={bindHover ? undefined : 'Pinned'}>
                <PinnedMarker class={styles.tabPin} testId="tab-pin" />
              </TabBarTooltip>
            </Show>
            <Show when={canCloseTab(props.archived, tab())}>
              <IconButton
                icon={X}
                class={styles.tabClose}
                state={isClosing()
                  ? IconButtonState.Disabled
                  : IconButtonState.Enabled}
                data-testid="tab-close"
                title="Close Tab"
                onPointerDown={e => e.stopPropagation()}
                onClick={(e) => {
                  e.stopPropagation()
                  tapController.recordExternalClick('__close__')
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
          contextMenuFor={rowEl}
          contextMenuKeyboardTarget={keyboardTarget}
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
  const renderStripRow = (tab: () => Tab) => renderTabRow(tab, {
    layout: 'strip',
    rowClass: styles.tab,
    rowTestId: 'tab',
    menuTestId: 'tab-bar-tab-menu',
    activate: () => handleTabChange(tabKey(tab())),
    activateOnPointerDown: true,
    onAuxClick: (e: MouseEvent) => {
      if (e.button === 1) {
        e.preventDefault()
        if (!canCloseTab(props.archived, tab()) || props.closingTabKeys?.has(tabKey(tab())))
          return
        void props.onClose(tab())
      }
    },
  })

  /** A row of the mobile tab sheet. */
  const renderSheetRow = (tab: () => Tab) => renderTabRow(tab, {
    layout: 'sheet',
    rowClass: styles.sheetRow,
    rowTestId: 'tab-sheet-row',
    menuTestId: 'tab-sheet-row-menu',
    activate: () => {
      props.mobile?.onCloseSheet()
      handleTabChange(tabKey(tab()))
    },
    activateOnPointerDown: false,
  })

  const renderItem = (item: () => StripItem, axis: 'x' | 'y') => {
    const current = item()
    if (current.kind === 'crdt') {
      const tab = () => (item() as Extract<StripItem, { kind: 'crdt' }>).tab
      const key = keyOf(current)
      return (
        <>
          {axis === 'x'
            ? renderStripRow(tab)
            : renderSheetRow(tab)}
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
        <button
          class={styles.selectTab}
          type="button"
          role="tab"
          aria-setsize={sheet.size()}
          aria-posinset={sheet.position(key)}
          aria-controls={`launcher-${d.id}`}
          aria-selected={selectedKey() === key}
          tabIndex={tabStop(key)}
          onFocus={() => setRoving(key)}
          onKeyDown={event => moveFocus(event, key, () => close(event.currentTarget))}
          onClick={() => {
            tapController.recordExternalClick(key)
            props.mobile?.onCloseSheet()
            props.launcher?.drafts.selectDraft(d.id)
          }}
        >
          <span class={styles.draftTabIcon}><Icon icon={draftIcon()} size="xs" /></span>
          <Show when={isDraftDirty(d) && d.phase === 'editing'}>
            <span class={styles.draftDirtyDot} data-testid="draft-dirty-dot" aria-hidden="true" />
          </Show>
          {axis === 'x'
            ? <span class={styles.tabText}>{draftTabLabel(d)}</span>
            : (
                <>
                  <span class={styles.sheetRowLabel}>{draftTabLabel(d)}</span>
                  <Check size={14} class={styles.sheetCheck} aria-hidden="true" />
                </>
              )}
        </button>
        <IconButton
          icon={X}
          class={styles.tabClose}
          data-testid="tab-close"
          title="Close Local Draft"
          onPointerDown={e => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation()
            tapController.recordExternalClick('__close__')
            close(e.currentTarget)
          }}
        />
      </div>
    )
  }

  const SheetRows = () => (
    <>
      <KeyedFor each={sheet.keys()} lookup={key => rows.byKey().get(key)}>
        {(tab, key) => {
          const row = renderItem(tab, 'y')
          return (
            <>
              <RowGap height={sheet.before(key)} />
              {row}
            </>
          )
        }}
      </KeyedFor>
      <RowGap height={sheet.after()} />
    </>
  )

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
        onNewComputer={() => props.newTab.onNewComputer?.()}
        browserInfo={props.newTab.browserInfo}
      />
      <Show when={props.newTab.onOpenSideChats}>
        <hr />
        <button
          type="button"
          role="menuitem"
          data-testid="menu-open-side-chats"
          onClick={() => props.newTab.onOpenSideChats?.()}
        >
          <Icon icon={MessageCircleQuestionMark} size="sm" />
          <DropdownMenuItemContent
            label="Side Chats"
            {...optionalProp('detail', getPrimaryShortcutHintText('app.openSideChats'))}
          />
        </button>
      </Show>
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
              }}
              class={styles.tabList}
              data-testid="tab-list"
              onDblClick={(e: MouseEvent) => {
                const target = e.target as HTMLElement
                if (target.closest('[data-testid="tab"]'))
                  return
                props.newTab.onNewAgentAdvanced?.()
              }}
            >
              <KeyedFor each={rows.keys()} lookup={key => rows.byKey().get(key)}>
                {tab => renderItem(tab, 'x')}
              </KeyedFor>

            </div>

            <Show when={props.newTab.showAddButton}>
              {/* Full: draft-tab buttons (Agent, Terminal, Browser, Computer) + dropdown menu */}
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
                <IconButton
                  icon={LAUNCH_MODE_ICONS.computer}
                  iconSize="md"
                  size="md"
                  title={shortcutHint('New Computer', 'app.configureComputerTab')}
                  aria-label="New Computer"
                  data-testid="new-computer-button"
                  onClick={() => props.newTab.onNewComputer?.()}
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
          const [historyPopoverOpen, setHistoryPopoverOpen] = createSignal(false)
          const [appMenuTriggerEl, setAppMenuTriggerEl] = createSignal<HTMLElement>()
          createEffect(on(() => props.navigation?.popoverOpenRequest?.(), (count) => {
            if (!count)
              return
            setHistoryPopoverOpen(true)
          }, { defer: true }))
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
                    ref={(el) => {
                      setAppMenuTriggerEl(el)
                      triggerProps.ref(el)
                    }}
                  />
                )}
                data-testid="app-menu"
              >
                <Show when={props.navigation}>
                  {(nav) => {
                    const hasAnyHistory = () => nav().canGoBack() || nav().canGoForward()
                    return (
                      <>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid="mobile-nav-back"
                          disabled={!nav().canGoBack()}
                          onClick={() => {
                            if (nav().canGoBack())
                              nav().onBack()
                          }}
                        >
                          <DropdownMenuItemContent
                            label="Go Back"
                            {...optionalProp('detail', nav().canGoBack() ? nav().backLabel?.() : undefined)}
                          />
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid="mobile-nav-forward"
                          disabled={!nav().canGoForward()}
                          onClick={() => {
                            if (nav().canGoForward())
                              nav().onForward()
                          }}
                        >
                          <DropdownMenuItemContent
                            label="Go Forward"
                            {...optionalProp('detail', nav().canGoForward() ? nav().forwardLabel?.() : undefined)}
                          />
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid="mobile-nav-history"
                          disabled={!hasAnyHistory()}
                          onClick={() => {
                            if (hasAnyHistory())
                              setHistoryPopoverOpen(true)
                          }}
                        >
                          <DropdownMenuItemContent label="Navigation History…" />
                        </button>
                        <hr />
                      </>
                    )
                  }}
                </Show>
                <UserMenuItems />
              </DropdownMenu>
              <Show when={props.navigation}>
                {nav => (
                  <NavigationHistoryPopover
                    open={historyPopoverOpen()}
                    onOpenChange={setHistoryPopoverOpen}
                    anchor={appMenuTriggerEl()}
                    entries={nav().entries}
                    onJumpToVisit={nav().onJumpToVisit}
                  />
                )}
              </Show>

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
                  aria-description={chip()?.details.description}
                  data-closing={(() => {
                    const tab = chip()?.tab
                    return tab && props.closingTabKeys?.has(tabKey(tab))
                      ? 'true'
                      : undefined
                  })()}
                  aria-haspopup="dialog"
                  aria-expanded={isSheetOpen()}
                  onClick={() => mobile().onToggleSheet()}
                >
                  {/* Always truthy here — the chip renders only with tabs — but
                      `<Show>` is still the narrowest way to hand the row a live
                      tab accessor. */}
                  <Show
                    when={chip()}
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
                    {(current) => {
                      const isChipClosing = () => props.closingTabKeys?.has(tabKey(current().tab)) ?? false
                      return (
                        <>
                          {renderTabIcon(() => current().tab, isChipClosing)}
                          <TabTooltip details={current().details}>
                            <span class={styles.mobileClippedLabel}>{current().details.title}</span>
                          </TabTooltip>
                          <TabStatusBadge details={current().details} layout="chip" />
                          <Show when={current().tab.hasNotification}>
                            <NotificationDot testId="tab-notification" />
                          </Show>
                          <Show when={current().tab.pinned}>
                            <PinnedMarker class={styles.tabPin} testId="tab-chip-pin" />
                          </Show>
                        </>
                      )
                    }}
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

              <Show when={mobile().onToggleDrafts}>
                <DraftsTriggerPill
                  compact
                  count={mobile().draftCount?.() ?? 0}
                  open={mobile().overlay() === 'drafts'}
                  onClick={() => mobile().onToggleDrafts?.()}
                  testId="mobile-drafts-trigger-pill"
                />
              </Show>

              <IconButton
                icon={Search}
                iconSize="lg"
                size="xl"
                aria-label="Search"
                data-testid="mobile-search-trigger"
                onClick={() => mobile().onOpenSearch()}
              />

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
            onArrange={chipTab() && props.tabItemOps?.onLocateTab
              ? () => {
                  const tab = chipTab()
                  if (tab) {
                    mobile().onCloseSheet()
                    props.tabItemOps?.onLocateTab?.(tab)
                  }
                }
              : undefined}
            tabCount={() => items().length}
            scrollerRef={setSheetScroller}
            navigation={props.navigation
              ? {
                  canGoBack: props.navigation.canGoBack,
                  canGoForward: props.navigation.canGoForward,
                  onBack: props.navigation.onBack,
                  onForward: props.navigation.onForward,
                }
              : undefined}
            recovery={props.launcher && <PendingLaunches launcher={props.launcher} />}
          >
            <Show
              when={items().length > 0}
              fallback={<div class={styles.sheetEmpty}>No tabs</div>}
            >
              <SheetRows />
            </Show>
          </TabSheet>
        )}
      </Show>
    </div>
  )
}
