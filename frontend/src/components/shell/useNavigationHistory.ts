import type { Accessor } from 'solid-js'
import type { DeferredFocusTarget } from './navigationHistoryModifierHold'
import type { ResolvedNavigationHistoryItem, ResolvedNavigationHistoryList } from './navigationHistoryResolution'
import type { TabSelectOptions } from './useTabOperations'
import type { ArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { DraftTab, DraftTabStore } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { FocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { BeginStepSpec, PromotedTabInfo } from '~/stores/navigationHistory.store'
import type {
  HistoryEntry,
  HistoryTarget,
  NavigationCause,
  NavigationTriggerSource,
  TabSubLocation,
} from '~/stores/navigationHistory.types'
import type { Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { batch, createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { isTauriApp, setMenuItemEnabled } from '~/api/platformBridge'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onAccountDataDeleted, onStorageAccountChange } from '~/lib/browserStorage'
import { setWithout } from '~/lib/immutableCollections'
import { createLogger } from '~/lib/logger'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { onCommandExecuted } from '~/lib/shortcuts/commands'
import { isMac } from '~/lib/shortcuts/platform'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { getBrowserPaneForElement, getFocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import { focusTabPane, hasFocusablePane } from '~/stores/focusTabPane'
import { createNavigationHistoryStore, isSameHistoryTarget, isSameSubLocation } from '~/stores/navigationHistory.store'
import {
  chatHistoryPositionToSavedScroll,
  PROVISIONAL_AUTO_ACK_SETTLE_MS,
  PROVISIONAL_DWELL_MS,
  savedScrollToChatHistoryPosition,
} from '~/stores/navigationHistory.types'
import { tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { createModifierFocusHold } from './navigationHistoryModifierHold'
import { createNavigationHistoryPersistence } from './navigationHistoryPersistence'
import { createNavigationHistoryResolution } from './navigationHistoryResolution'

export {
  formatHistoryItemDetail,
  formatHistorySubLocationDetail,
  type ResolvedNavigationHistoryItem,
  type ResolvedNavigationHistoryList,
} from './navigationHistoryResolution'

const log = createLogger('navigation-history')
const DEFAULT_TILE_HIGHLIGHT_MS = 250
const DEFAULT_SAVE_DEBOUNCE_MS = 250

const PURE_MODIFIER_KEYS = new Set(['Alt', 'Meta', 'Control', 'Shift', 'AltGraph'])

const NON_SETTLING_COMMANDS = new Set([
  'app.previousTab',
  'app.nextTab',
  'app.switchToTab1',
  'app.switchToTab2',
  'app.switchToTab3',
  'app.switchToTab4',
  'app.switchToTab5',
  'app.switchToTab6',
  'app.switchToTab7',
  'app.switchToTab8',
  'app.switchToTab9',
  'app.nextAttentionTab',
  'app.goBack',
  'app.goForward',
  'app.searchNextResult',
  'app.searchPreviousResult',
  'chat.previousPrompt',
  'chat.nextPrompt',
  'chat.previousAttention',
  'chat.nextAttention',
  'chat.nextError',
])

export type ShellDisplayedItem
  = | { kind: 'crdt', tab: Tab }
    | { kind: 'draft', draft: DraftTab }

export interface ChatOriginBridge {
  getChatOrigin: (agentId: string) => SavedViewportScroll | undefined
  setChatOrigin: (agentId: string, origin: SavedViewportScroll | undefined) => void
  onChatJumpCommitted: (
    agentId: string,
    before: SavedViewportScroll | undefined,
    after: SavedViewportScroll | undefined,
    cause: 'visit' | 'cycle',
  ) => void
  jumpToChatOrigin: (agentId: string) => boolean
}

export interface UseNavigationHistoryOpts {
  stores: {
    tabView: Pick<TabView, 'getById' | 'forWorkspace'>
    drafts: Pick<DraftTabStore, 'get' | 'all' | 'effectiveTileId' | 'selectDraft'>
    layoutStore: Pick<ReturnType<typeof createLayoutStore>, 'focusedTileId'>
    floatingWindowStore?: Pick<ReturnType<typeof createFloatingWindowStore>, 'getWindowForTile' | 'bringToFront'> | undefined
    workspaceStore: { state: { workspaces: readonly { id: string, name?: string | undefined }[] } }
    workspaceTitle?: ((workspaceId: string) => string | undefined) | undefined
    archivedWorkspaces: Pick<ArchivedWorkspacesStore, 'archivedIds' | 'layout' | 'loadWorkspace' | 'loadWorkspaceOfTab'>
  }
  state: {
    browserTabId: Accessor<string>
    isBootstrapped: Accessor<boolean>
    displayedItem: Accessor<ShellDisplayedItem | undefined>
    activeWorkspaceId: Accessor<string | null | undefined>
    isTabVisible: (tab: Tab) => boolean
    isDraftVisible?: ((draft: DraftTab) => boolean) | undefined
    hasBlockingPrompt: (tab: Tab) => boolean
    /** True while a `/?tab=<id>` startup deep link is still resolving so transient default tabs are not pushed ahead of it. */
    isDeepLinkPending?: Accessor<boolean> | undefined
    /** Optional full-workspace overlay guard (for example `OverviewOverlay`) that blocks Back/Forward underneath it. */
    isNavigationBlocked?: Accessor<boolean> | undefined
  }
  actions: {
    revealTab: (tab: Tab, options?: TabSelectOptions) => void
    showWorkspace: (workspaceId: string) => void
    focusTile: (tileId: string, workspaceId?: string) => void
    focusEditor: () => void
    focusTerminal?: ((tabId: string) => void) | undefined
    /** Focus the root of the pane of a Browser or Computer tab. */
    focusTabPane?: ((type: TabType, tabId: string) => void) | undefined
    setLocationStatus: (text: string) => void
    locateReplacement?: ((retiredTabId: string, signal: AbortSignal) => Promise<string | undefined>) | undefined
    /** Optional hook invoked right before revealing a history destination (e.g. closing mobile overlays including `'drafts'`). */
    onBeforeReveal?: (() => void) | undefined
  }
  surfaces: {
    captureSubLocation: (tab: Tab) => TabSubLocation | undefined
    restoreSubLocation: (tab: Tab, subLocation: TabSubLocation, signal: AbortSignal) => void | Promise<void>
  }
  lifecycle?: {
    onAccountEnd?: ((cb: () => void) => () => void) | undefined
  } | undefined
  overrides?: {
    now?: (() => number) | undefined
    getBrowserPaneForTarget?: ((el: Element | null | undefined) => FocusedBrowserPane | undefined) | undefined
    getFocusedBrowser?: (() => FocusedBrowserPane | undefined) | undefined
    isReducedMotion?: (() => boolean) | undefined
    isDesktopApp?: (() => boolean) | undefined
    isMacPlatform?: (() => boolean) | undefined
    syncMenuItemEnabled?: ((itemId: string, enabled: boolean) => void | Promise<void>) | undefined
    provisionalDwellMs?: number | undefined
    provisionalAutoAckSettleMs?: number | undefined
    tileHighlightMs?: number | undefined
    saveDebounceMs?: number | undefined
  } | undefined
}

export interface NavigationHistoryController {
  canGoBack: Accessor<boolean>
  canGoForward: Accessor<boolean>
  isNavigationBlocked: Accessor<boolean>
  backDestination: Accessor<ResolvedNavigationHistoryItem | undefined>
  forwardDestination: Accessor<ResolvedNavigationHistoryItem | undefined>
  resolvedHistoryEntries: Accessor<ResolvedNavigationHistoryList>
  currentVisitId: () => string | undefined
  goBack: (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent) => boolean
  goForward: (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent) => boolean
  jumpToVisit: (visitId: string, source?: NavigationTriggerSource) => boolean
  withCause: <T>(cause: NavigationCause, fn: () => T) => T
  withArrivalSubLocation: <T>(tab: Tab, subLocation: TabSubLocation, fn: () => T) => T
  recordSubLocationJump: (
    tab: Tab,
    subLocation: TabSubLocation,
    cause?: 'visit' | 'cycle',
    options?: { skipDepartingCapture?: boolean },
  ) => void
  captureDeparting: () => void
  promoteDraftToTab: (draftId: string, tab: PromotedTabInfo) => void
  replaceTabId: (retiredTabId: string, replacementTabId: string, workspaceId: string, workerId?: string) => void
  isAutoAckDeferred: (tab: Tab) => boolean
  highlightedTileId: Accessor<string | null>
  chatOriginBridge: ChatOriginBridge
  openHistoryPopoverSignal: Accessor<number>
  requestOpenHistoryPopover: () => void
}

function tabTarget(tab: Pick<Tab, 'type' | 'id' | 'workerId' | 'workspaceId'>): HistoryTarget {
  return {
    kind: 'tab',
    tabType: tab.type,
    tabId: tab.id,
    ...(tab.workerId
      ? { workerId: tab.workerId }
      : {}),
    workspaceHintId: tab.workspaceId,
  }
}

/**
 * Shell controller for strictly local, per-window global navigation history.
 *
 * Coordinates hybrid navigation recording, provisional cycling coalescing,
 * attention auto-ack deferral, modifier-release focus holds, focus/hover-scoped
 * BrowserPane page-first chaining, archived workspace read-only loading,
 * account-scoped persistence, and macOS Go menu state sync.
 */
export function useNavigationHistory(opts: UseNavigationHistoryOpts): NavigationHistoryController {
  const { stores, state, actions, surfaces, lifecycle, overrides } = opts
  const store = createNavigationHistoryStore({
    ...(overrides?.now ? { now: overrides.now } : {}),
  })

  const focusTerminal = actions.focusTerminal ?? (() => {})
  const focusPane = actions.focusTabPane ?? focusTabPane
  const getBrowserPaneForTarget = overrides?.getBrowserPaneForTarget ?? getBrowserPaneForElement
  const getFocusedBrowser = overrides?.getFocusedBrowser ?? getFocusedBrowserPane
  const isReducedMotion = overrides?.isReducedMotion ?? prefersReducedMotion
  const isDesktopApp = overrides?.isDesktopApp ?? isTauriApp
  const isMacPlatform = overrides?.isMacPlatform ?? isMac
  const syncMenuItemEnabled = overrides?.syncMenuItemEnabled ?? setMenuItemEnabled
  const provisionalDwellMs = overrides?.provisionalDwellMs ?? PROVISIONAL_DWELL_MS
  const provisionalAutoAckSettleMs = overrides?.provisionalAutoAckSettleMs ?? PROVISIONAL_AUTO_ACK_SETTLE_MS
  const tileHighlightMs = overrides?.tileHighlightMs ?? DEFAULT_TILE_HIGHLIGHT_MS
  const saveDebounceMs = overrides?.saveDebounceMs ?? DEFAULT_SAVE_DEBOUNCE_MS

  const [provisionalAutoAckBlocked, setProvisionalAutoAckBlocked] = createSignal<ReadonlySet<string>>(new Set())
  const [highlightedTileId, setHighlightedTileId] = createSignal<string | null>(null)
  const [openHistoryPopoverSignal, setOpenHistoryPopoverSignal] = createSignal(0)

  const timers = createOwnedTimers()
  let scopedCause: NavigationCause | undefined
  let restoringDepth = 0
  let scopedArrival: { target: HistoryTarget, subLocation: TabSubLocation, consumed: boolean } | null = null
  let activeAbortController: AbortController | null = null
  let cancelDwell: (() => void) | null = null
  let cancelAutoAck: (() => void) | null = null
  let autoAckPausedByBlur = false
  let cancelTileHighlight: (() => void) | null = null
  let paneFocusRaf: number | null = null
  let disposed = false

  const clearDwellTimer = () => {
    cancelDwell?.()
    cancelDwell = null
  }

  const clearAutoAckTimer = () => {
    cancelAutoAck?.()
    cancelAutoAck = null
  }

  const clearTileHighlightTimer = () => {
    cancelTileHighlight?.()
    cancelTileHighlight = null
  }

  const clearBrowserFocusRaf = () => {
    if (paneFocusRaf !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(paneFocusRaf)
      paneFocusRaf = null
    }
  }

  const armDwellTimer = () => {
    clearDwellTimer()
    cancelDwell = timers.after(provisionalDwellMs, () => {
      cancelDwell = null
      store.settleProvisional()
    })
  }

  const settleProvisional = () => {
    clearDwellTimer()
    store.settleProvisional()
  }

  const armAutoAckTimer = () => {
    clearAutoAckTimer()
    autoAckPausedByBlur = false
    if (untrack(provisionalAutoAckBlocked).size === 0)
      return
    cancelAutoAck = timers.after(provisionalAutoAckSettleMs, () => {
      cancelAutoAck = null
      autoAckPausedByBlur = false
      setProvisionalAutoAckBlocked(new Set<string>())
    })
  }

  const clearAutoAckForActiveTab = () => {
    const item = untrack(state.displayedItem)
    if (item?.kind !== 'crdt')
      return
    const key = tabKey(item.tab)
    const blocked = untrack(provisionalAutoAckBlocked)
    if (!blocked.has(key))
      return
    const next = setWithout(blocked, key)
    setProvisionalAutoAckBlocked(next)
    if (next.size === 0) {
      clearAutoAckTimer()
      autoAckPausedByBlur = false
    }
  }

  const triggerTileHighlight = (tileId: string) => {
    if (isReducedMotion())
      return
    clearTileHighlightTimer()
    setHighlightedTileId(null)
    setHighlightedTileId(tileId)
    cancelTileHighlight = timers.after(tileHighlightMs, () => {
      cancelTileHighlight = null
      setHighlightedTileId(null)
    })
  }

  const modifierHold = createModifierFocusHold({
    tabView: stores.tabView,
    displayedItem: state.displayedItem,
    hasBlockingPrompt: state.hasBlockingPrompt,
    focusEditor: actions.focusEditor,
    focusTerminal,
    focusTabPane: focusPane,
  })

  const resolution = createNavigationHistoryResolution({
    store,
    tabView: stores.tabView,
    drafts: stores.drafts,
    workspaceStore: stores.workspaceStore,
    workspaceTitle: stores.workspaceTitle,
    archivedWorkspaces: stores.archivedWorkspaces,
    hasReplacementLocator: Boolean(actions.locateReplacement),
    isNavigationBlocked: state.isNavigationBlocked,
  })

  const {
    workspaceLabel,
    isEntryReachable,
    isStepCandidate,
    isNavigationBlocked,
    canGoBack,
    canGoForward,
    backDestination,
    forwardDestination,
    resolvedHistoryEntries,
  } = resolution

  const currentVisitId = (): string | undefined =>
    untrack(store.currentEntry)?.visitId

  const abortActiveTraversal = () => {
    if (activeAbortController) {
      activeAbortController.abort()
      activeAbortController = null
    }
    const active = untrack(store.activeTraversal)
    if (active !== null)
      store.abortStep(active.epoch)
  }

  const persistence = createNavigationHistoryPersistence({
    store,
    timers,
    browserTabId: state.browserTabId,
    isBootstrapped: state.isBootstrapped,
    isDisposed: () => disposed,
    saveDebounceMs,
    onBrowserTabIdentityChanged: () => {
      clearDwellTimer()
      abortActiveTraversal()
      store.reset()
    },
    canGoBack,
    canGoForward,
    isDesktopApp,
    isMacPlatform,
    syncMenuItemEnabled,
  })

  const captureSubLocationForTarget = (target: HistoryTarget): TabSubLocation | undefined => {
    if (target.kind !== 'tab')
      return undefined
    const live = untrack(() => stores.tabView.getById(target.tabType, target.tabId))
    if (!live)
      return undefined
    return surfaces.captureSubLocation(live)
  }

  const captureDeparting = () => {
    clearBrowserFocusRaf()
    if (restoringDepth > 0 || untrack(store.activeTraversal) !== null)
      return
    const current = untrack(store.currentEntry)
    if (!current || current.target.kind !== 'tab')
      return
    const sub = captureSubLocationForTarget(current.target)
    if (sub === undefined)
      return
    // Preserve explicit file link anchors (`lineRange` / `fragment`) when departure
    // captures scroll offsets (`viewerPosition`), so Back/Forward and reload keep
    // the semantic anchor in working mode while retaining `viewerPosition` as fallback.
    const merged: TabSubLocation = sub.kind === 'file'
      && current.subLocation?.kind === 'file'
      && current.subLocation.filePath === sub.filePath
      ? {
          ...sub,
          ...(sub.lineRange === undefined && current.subLocation.lineRange !== undefined
            ? { lineRange: current.subLocation.lineRange }
            : {}),
          ...(sub.fragment === undefined && current.subLocation.fragment !== undefined
            ? { fragment: current.subLocation.fragment }
            : {}),
        }
      : sub
    store.updateCurrentSubLocation(current.target, merged)
  }

  const getVisibleTabKeys = (): Set<string> => {
    const wsId = untrack(state.activeWorkspaceId)
    const keys = new Set<string>()
    if (!wsId)
      return keys
    for (const tab of untrack(() => stores.tabView.forWorkspace(wsId))) {
      if (untrack(() => state.isTabVisible(tab)))
        keys.add(tabKey(tab))
    }
    return keys
  }

  const updateProvisionalAutoAckAfterReveal = (prevVisibleKeys: ReadonlySet<string>) => {
    const nextVisibleKeys = getVisibleTabKeys()
    const prevBlocked = untrack(provisionalAutoAckBlocked)
    const nextBlocked = new Set<string>()
    for (const key of prevBlocked) {
      if (nextVisibleKeys.has(key))
        nextBlocked.add(key)
    }
    for (const key of nextVisibleKeys) {
      if (!prevVisibleKeys.has(key))
        nextBlocked.add(key)
    }
    setProvisionalAutoAckBlocked(nextBlocked)
  }

  const resetAllState = (disableMacMenu: boolean) => {
    timers.clear()
    cancelDwell = null
    cancelAutoAck = null
    cancelTileHighlight = null
    clearBrowserFocusRaf()
    modifierHold.clear()
    abortActiveTraversal()
    scopedArrival = null
    autoAckPausedByBlur = false
    setHighlightedTileId(null)
    setProvisionalAutoAckBlocked(new Set<string>())
    store.reset()
    persistence.reset(disableMacMenu)
  }

  // Canonical identity observer + one-time hydration + browserTabId change reset.
  createEffect(() => {
    const bootstrapped = state.isBootstrapped()
    const tabId = state.browserTabId()
    const item = state.displayedItem()
    const wsId = state.activeWorkspaceId()
    if (disposed || !bootstrapped || !tabId)
      return

    persistence.ensureHydrated(tabId)

    if (state.isDeepLinkPending?.())
      return

    if (restoringDepth > 0)
      return

    let target: HistoryTarget | null = null
    if (item?.kind === 'crdt') {
      target = tabTarget(item.tab)
    }
    else if (item?.kind === 'draft' && !item.draft.implicit) {
      target = {
        kind: 'draft',
        draftId: item.draft.id,
        workspaceHintId: item.draft.workspaceId,
      }
    }
    else if (wsId) {
      const hasTabs = untrack(() => stores.tabView.forWorkspace(wsId).length > 0)
      const hasNonImplicitDraft = untrack(() =>
        stores.drafts.all().some(d => d.workspaceId === wsId && !d.implicit && !d.hidden),
      )
      if (!hasTabs && !hasNonImplicitDraft)
        target = { kind: 'workspace', workspaceId: wsId }
    }

    if (!target)
      return

    const pendingSub = scopedArrival && isSameHistoryTarget(scopedArrival.target, target)
      ? scopedArrival.subLocation
      : undefined
    if (pendingSub && scopedArrival)
      scopedArrival.consumed = true

    const prev = untrack(store.currentEntry)
    const activeTraversal = untrack(store.activeTraversal)
    if (activeTraversal && isSameHistoryTarget(activeTraversal.entry.target, target) && pendingSub === undefined)
      return

    clearBrowserFocusRaf()
    let cause: NavigationCause = scopedCause ?? 'visit'
    if (activeTraversal)
      abortActiveTraversal()
    if (
      cause === 'visit'
      && prev
      && !isSameHistoryTarget(prev.target, target)
      && !untrack(() => isEntryReachable(prev))
    ) {
      // Active tab/draft closed while sibling tab took focus: repair in place
      // so the Forward stack remains intact.
      cause = 'repair'
    }

    const initialSub = pendingSub ?? (
      prev && isSameHistoryTarget(prev.target, target)
        ? prev.subLocation
        : untrack(() => captureSubLocationForTarget(target))
    )

    store.arrive({
      target,
      ...(initialSub !== undefined ? { subLocation: initialSub } : {}),
      cause,
    })

    if (cause === 'cycle' || cause === 'attention-cycle')
      armDwellTimer()
    else
      clearDwellTimer()
  })

  // Clear pending deferred browser focus if an overlay blocks navigation before the animation frame fires.
  createEffect(() => {
    if (isNavigationBlocked())
      clearBrowserFocusRaf()
  })

  // Window & document listeners for provisional dwell settle and auto-ack blur/focus.
  if (typeof window !== 'undefined' && typeof document !== 'undefined') {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (PURE_MODIFIER_KEYS.has(e.key))
        return
      if (e.altKey || e.metaKey || e.ctrlKey)
        return
      if (untrack(store.provisional) !== null)
        settleProvisional()
      clearAutoAckForActiveTab()
    }

    const handlePointerDown = (e: PointerEvent) => {
      if (e.target instanceof Element && e.target.closest('[data-tile-content]') !== null) {
        if (untrack(store.provisional) !== null)
          settleProvisional()
        clearAutoAckForActiveTab()
      }
    }

    const handleWindowBlur = () => {
      if (untrack(provisionalAutoAckBlocked).size > 0) {
        clearAutoAckTimer()
        autoAckPausedByBlur = true
      }
    }

    const handleWindowFocus = () => {
      if (autoAckPausedByBlur && untrack(provisionalAutoAckBlocked).size > 0)
        armAutoAckTimer()
    }

    document.addEventListener('keydown', handleKeyDown, true)
    document.addEventListener('pointerdown', handlePointerDown, true)
    window.addEventListener('blur', handleWindowBlur)
    window.addEventListener('focus', handleWindowFocus)

    onCleanup(() => {
      document.removeEventListener('keydown', handleKeyDown, true)
      document.removeEventListener('pointerdown', handlePointerDown, true)
      window.removeEventListener('blur', handleWindowBlur)
      window.removeEventListener('focus', handleWindowFocus)
    })
  }

  // Executing any non-cycling, non-traversal command settles provisional entries immediately.
  onCleanup(onCommandExecuted((id) => {
    if (NON_SETTLING_COMMANDS.has(id))
      return
    if (untrack(store.provisional) !== null)
      settleProvisional()
  }))

  // Account lifecycle teardown.
  if (lifecycle?.onAccountEnd)
    onCleanup(lifecycle.onAccountEnd(() => resetAllState(true)))
  onCleanup(onStorageAccountChange(() => resetAllState(true)))
  onCleanup(onAccountDataDeleted(() => resetAllState(true)))
  onCleanup(() => {
    disposed = true
    resetAllState(true)
  })

  const announceDestination = (direction: -1 | 1, label: string) => {
    actions.setLocationStatus(
      direction < 0
        ? `Returned to ${label}`
        : `Moved forward to ${label}`,
    )
  }

  const runRestore = async (
    stepResult: { epoch: number, entry: HistoryEntry, direction: -1 | 1 },
    signal: AbortSignal,
    source: NavigationTriggerSource,
    event: KeyboardEvent | MouseEvent | undefined,
    advanceOnPrune: boolean,
  ): Promise<void> => {
    const { epoch, entry, direction } = stepResult
    const holdModifierFocus = source === 'keyboard' && Boolean(event && (event.altKey || event.metaKey || event.ctrlKey))
    if (holdModifierFocus)
      modifierHold.activate(null)
    else
      modifierHold.clear()

    const isStaleTraversal = () =>
      signal.aborted || disposed || untrack(store.activeTraversal)?.epoch !== epoch

    const releaseUnclaimedHold = () => modifierHold.releaseIfUnclaimed(signal.aborted)

    const pruneAndAdvance = () => {
      const aborted = store.abortStep(epoch, { prune: true })
      if (aborted && advanceOnPrune && !signal.aborted && !disposed) {
        if (!executeStep({ direction }, source, event, true))
          releaseUnclaimedHold()
        return
      }
      releaseUnclaimedHold()
    }

    const revealDestination = (
      focusTarget: DeferredFocusTarget,
      reveal: (shouldHoldFocus: boolean) => void,
    ): boolean => {
      const shouldHoldFocus = holdModifierFocus && modifierHold.isActive()
      const prevVisibleKeys = getVisibleTabKeys()
      clearBrowserFocusRaf()
      restoringDepth += 1
      try {
        batch(() => {
          actions.onBeforeReveal?.()
          if (shouldHoldFocus)
            modifierHold.activate(focusTarget)
          else
            modifierHold.clear()
          reveal(shouldHoldFocus)
          updateProvisionalAutoAckAfterReveal(prevVisibleKeys)
        })
      }
      finally {
        restoringDepth -= 1
      }
      armAutoAckTimer()
      return shouldHoldFocus
    }

    try {
      const target = entry.target
      switch (target.kind) {
        case 'tab': {
          let liveTab = untrack(() => stores.tabView.getById(target.tabType, target.tabId))
          if (!liveTab) {
            const shouldLoadArchive = untrack(() =>
              Boolean(
                stores.archivedWorkspaces.archivedIds()?.has(target.workspaceHintId)
                && !stores.archivedWorkspaces.layout(target.workspaceHintId),
              ),
            )
            if (shouldLoadArchive) {
              await stores.archivedWorkspaces.loadWorkspaceOfTab(target.tabId)
              if (isStaleTraversal()) {
                store.abortStep(epoch)
                releaseUnclaimedHold()
                return
              }
              liveTab = untrack(() => stores.tabView.getById(target.tabType, target.tabId))
            }
          }
          if (!liveTab && target.tabType === TabType.AGENT && actions.locateReplacement) {
            const replacementId = await actions.locateReplacement(target.tabId, signal)
            if (isStaleTraversal()) {
              store.abortStep(epoch)
              releaseUnclaimedHold()
              return
            }
            if (replacementId && replacementId !== target.tabId) {
              liveTab = untrack(() => stores.tabView.getById(TabType.AGENT, replacementId))
              if (!liveTab) {
                await stores.archivedWorkspaces.loadWorkspaceOfTab(replacementId)
                if (isStaleTraversal()) {
                  store.abortStep(epoch)
                  releaseUnclaimedHold()
                  return
                }
                liveTab = untrack(() => stores.tabView.getById(TabType.AGENT, replacementId))
              }
              if (liveTab) {
                store.replaceTabId(target.tabId, liveTab.id, liveTab.workspaceId, liveTab.workerId)
                if (isStaleTraversal()) {
                  store.abortStep(epoch)
                  releaseUnclaimedHold()
                  return
                }
              }
            }
          }
          if (!liveTab) {
            pruneAndAdvance()
            return
          }

          const sameWorkspace = liveTab.workspaceId === untrack(state.activeWorkspaceId)
          const prevFocusedTile = untrack(stores.layoutStore.focusedTileId)
          const wasVisibleInOtherTile = sameWorkspace
            && Boolean(liveTab.tileId)
            && liveTab.tileId !== prevFocusedTile
            && untrack(() => state.isTabVisible(liveTab))

          const shouldHoldFocus = revealDestination(
            { kind: 'tab', tabType: liveTab.type, tabId: liveTab.id },
            (held) => {
              if (held)
                actions.revealTab(liveTab, { focusElsewhere: true })
              else
                actions.revealTab(liveTab, { focusPrompt: state.hasBlockingPrompt(liveTab) })
              if (liveTab.tileId && stores.floatingWindowStore) {
                const windowId = stores.floatingWindowStore.getWindowForTile(liveTab.tileId)
                if (windowId !== null)
                  stores.floatingWindowStore.bringToFront(windowId)
              }
            },
          )

          if (!shouldHoldFocus && hasFocusablePane(liveTab.type)) {
            focusPane(liveTab.type, liveTab.id)
            if (typeof requestAnimationFrame === 'function') {
              const { type: expectedType, id: expectedTabId } = liveTab
              paneFocusRaf = requestAnimationFrame(() => {
                paneFocusRaf = null
                if (signal.aborted || disposed || untrack(isNavigationBlocked))
                  return
                const current = untrack(state.displayedItem)
                if (current?.kind !== 'crdt' || current.tab.type !== expectedType || current.tab.id !== expectedTabId)
                  return
                focusPane(expectedType, expectedTabId)
              })
            }
          }

          if (wasVisibleInOtherTile && liveTab.tileId)
            triggerTileHighlight(liveTab.tileId)

          if (entry.subLocation) {
            await surfaces.restoreSubLocation(liveTab, entry.subLocation, signal)
            if (isStaleTraversal()) {
              store.abortStep(epoch)
              return
            }
          }

          announceDestination(direction, tabDisplayLabel(liveTab))
          store.commitStep(epoch)
          return
        }

        case 'draft': {
          const draft = untrack(() => stores.drafts.get(target.draftId))
          if (!draft || draft.implicit) {
            pruneAndAdvance()
            return
          }

          const draftTileId = untrack(() => stores.drafts.effectiveTileId(draft))
          const sameWorkspace = draft.workspaceId === untrack(state.activeWorkspaceId)
          const prevFocusedTile = untrack(stores.layoutStore.focusedTileId)
          const wasVisibleInOtherTile = sameWorkspace
            && Boolean(draftTileId)
            && draftTileId !== prevFocusedTile
            && untrack(() => Boolean(state.isDraftVisible?.(draft)))

          revealDestination(null, () => {
            if (draft.workspaceId && draft.workspaceId !== untrack(state.activeWorkspaceId))
              actions.showWorkspace(draft.workspaceId)
            if (draftTileId) {
              actions.focusTile(draftTileId, draft.workspaceId)
              if (stores.floatingWindowStore) {
                const windowId = stores.floatingWindowStore.getWindowForTile(draftTileId)
                if (windowId !== null)
                  stores.floatingWindowStore.bringToFront(windowId)
              }
            }
            stores.drafts.selectDraft(draft.id)
          })

          if (wasVisibleInOtherTile && draftTileId)
            triggerTileHighlight(draftTileId)

          announceDestination(direction, draftTabLabel(draft))
          store.commitStep(epoch)
          return
        }

        case 'workspace': {
          const needsArchiveLoad = untrack(() =>
            Boolean(
              stores.archivedWorkspaces.archivedIds()?.has(target.workspaceId)
              && !stores.archivedWorkspaces.layout(target.workspaceId),
            ),
          )
          if (needsArchiveLoad) {
            await stores.archivedWorkspaces.loadWorkspace(target.workspaceId)
            if (isStaleTraversal()) {
              store.abortStep(epoch)
              releaseUnclaimedHold()
              return
            }
          }
          const exists = untrack(() =>
            stores.workspaceStore.state.workspaces.some(w => w.id === target.workspaceId)
            || Boolean(stores.archivedWorkspaces.archivedIds()?.has(target.workspaceId)),
          )
          if (!exists) {
            pruneAndAdvance()
            return
          }

          revealDestination(null, () => {
            actions.showWorkspace(target.workspaceId)
          })

          announceDestination(direction, workspaceLabel(target.workspaceId) ?? 'Workspace')
          store.commitStep(epoch)
        }
      }
    }
    catch (err) {
      log.warn('Navigation history restore aborted due to error', err)
      store.abortStep(epoch)
      releaseUnclaimedHold()
    }
    finally {
      if (activeAbortController?.signal === signal)
        activeAbortController = null
    }
  }

  function executeStep(
    spec: BeginStepSpec,
    source: NavigationTriggerSource,
    event: KeyboardEvent | MouseEvent | undefined,
    advanceOnPrune: boolean,
  ): boolean {
    clearDwellTimer()
    const stepResult = store.beginStep(spec, isStepCandidate)
    if (!stepResult)
      return false
    if (activeAbortController)
      activeAbortController.abort()
    const controller = new AbortController()
    activeAbortController = controller
    void runRestore(stepResult, controller.signal, source, event, advanceOnPrune)
    return true
  }

  const stepDirection = (
    direction: -1 | 1,
    source: NavigationTriggerSource,
    event?: KeyboardEvent | MouseEvent,
  ): boolean => {
    if (untrack(isNavigationBlocked))
      return false
    if (source === 'keyboard' || source === 'mouse') {
      const hoveredPane = event?.target instanceof Element
        ? getBrowserPaneForTarget(event.target)
        : undefined
      const pane = source === 'mouse'
        ? hoveredPane
        : (hoveredPane ?? getFocusedBrowser())
      if (pane?.tryStepHistory) {
        const outcome = pane.tryStepHistory(direction)
        if (outcome === 'stepped' || outcome === 'in-flight')
          return true
      }
    }
    captureDeparting()
    return executeStep({ direction }, source, event, true)
  }

  const goBack = (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent): boolean =>
    stepDirection(-1, source, event)

  const goForward = (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent): boolean =>
    stepDirection(1, source, event)

  const jumpToVisit = (visitId: string, source: NavigationTriggerSource = 'popover'): boolean => {
    if (untrack(isNavigationBlocked))
      return false
    captureDeparting()
    return executeStep({ visitId }, source, undefined, false)
  }

  function withCause<T>(cause: NavigationCause, fn: () => T): T {
    const prev = scopedCause
    scopedCause = cause
    try {
      return fn()
    }
    finally {
      scopedCause = prev
    }
  }

  const recordSubLocationJump = (
    tab: Tab,
    subLocation: TabSubLocation,
    cause?: 'visit' | 'cycle',
    options?: { skipDepartingCapture?: boolean },
  ) => {
    const resolvedCause: 'visit' | 'cycle' = cause ?? (scopedCause === 'cycle' ? 'cycle' : 'visit')
    if (restoringDepth > 0)
      return
    const tabId = untrack(state.browserTabId)
    if (tabId)
      persistence.ensureHydrated(tabId)
    const target = tabTarget(tab)
    const activeTraversal = untrack(store.activeTraversal)
    if (
      activeTraversal
      && isSameHistoryTarget(activeTraversal.entry.target, target)
      && isSameSubLocation(activeTraversal.entry.subLocation, subLocation)
    ) {
      return
    }
    const current = untrack(store.currentEntry)
    const isTargetCurrent = current !== undefined && isSameHistoryTarget(current.target, target)
    const isTargetActiveTraversal = activeTraversal !== null && isSameHistoryTarget(activeTraversal.entry.target, target)
    if (!isTargetCurrent && !isTargetActiveTraversal) {
      const displayed = untrack(state.displayedItem)
      const isDisplayedTarget = displayed?.kind === 'crdt'
        && displayed.tab.type === tab.type
        && displayed.tab.id === tab.id
      if (!isDisplayedTarget)
        return
    }
    if (activeTraversal !== null)
      abortActiveTraversal()
    if (!options?.skipDepartingCapture)
      captureDeparting()
    store.arrive({ target, subLocation, cause: resolvedCause })
    if (resolvedCause === 'cycle')
      armDwellTimer()
    else
      clearDwellTimer()
  }

  const withArrivalSubLocation = <T>(
    tab: Tab,
    subLocation: TabSubLocation,
    fn: () => T,
  ): T => {
    const prev = scopedArrival
    const target = tabTarget(tab)
    if (prev && isSameHistoryTarget(prev.target, target) && isSameSubLocation(prev.subLocation, subLocation))
      return fn()
    const next = { target, subLocation, consumed: false }
    scopedArrival = next
    try {
      return fn()
    }
    finally {
      if (scopedArrival === next)
        scopedArrival = prev
      if (!next.consumed) {
        const displayed = untrack(state.displayedItem)
        const isDisplayedTarget = displayed?.kind === 'crdt'
          && displayed.tab.type === tab.type
          && displayed.tab.id === tab.id
        if (isDisplayedTarget)
          recordSubLocationJump(tab, subLocation, scopedCause === 'cycle' ? 'cycle' : 'visit')
      }
    }
  }

  const promoteDraftToTab = (draftId: string, tab: PromotedTabInfo) => {
    store.promoteDraftToTab(draftId, tab)
  }

  const replaceTabId = (
    retiredTabId: string,
    replacementTabId: string,
    workspaceId: string,
    workerId?: string,
  ) => {
    store.replaceTabId(retiredTabId, replacementTabId, workspaceId, workerId)
  }

  const isAutoAckDeferred = (tab: Tab): boolean =>
    provisionalAutoAckBlocked().has(tabKey(tab))

  const chatOriginBridge: ChatOriginBridge = {
    getChatOrigin: (agentId) => {
      const origin = store.getChatOrigin(agentId)
      return origin ? chatHistoryPositionToSavedScroll(origin.fallbackPosition) : undefined
    },
    setChatOrigin: (agentId, origin) => {
      if (!origin) {
        store.clearChatOrigin(agentId)
        return
      }
      const fallbackPosition = savedScrollToChatHistoryPosition(origin)
      if (!fallbackPosition) {
        store.clearChatOrigin(agentId)
        return
      }
      const current = untrack(store.currentEntry)
      const originVisitId = current?.target.kind === 'tab'
        && current.target.tabType === TabType.AGENT
        && current.target.tabId === agentId
        ? current.visitId
        : undefined
      if (originVisitId && current) {
        store.updateCurrentSubLocation(current.target, {
          kind: 'chat',
          position: fallbackPosition,
        })
      }
      store.recordChatOrigin(agentId, {
        ...(originVisitId !== undefined ? { originVisitId } : {}),
        fallbackPosition,
      })
    },
    onChatJumpCommitted: (agentId, before, after, cause) => {
      if (restoringDepth > 0)
        return
      const tab = untrack(() => stores.tabView.getById(TabType.AGENT, agentId))
      if (!tab)
        return
      const tabId = untrack(state.browserTabId)
      if (tabId)
        persistence.ensureHydrated(tabId)
      const target = tabTarget(tab)
      const afterPos = after !== undefined ? savedScrollToChatHistoryPosition(after) : undefined
      const afterSub = afterPos !== undefined
        ? { kind: 'chat' as const, position: afterPos }
        : undefined
      if (afterSub !== undefined && untrack(store.activeTraversal) !== null)
        abortActiveTraversal()
      const current = untrack(store.currentEntry)
      if (
        afterSub !== undefined
        && current
        && isSameHistoryTarget(current.target, target)
        && isSameSubLocation(current.subLocation, afterSub)
      ) {
        return
      }
      if (current && !isSameHistoryTarget(current.target, target))
        captureDeparting()
      const beforePos = before !== undefined ? savedScrollToChatHistoryPosition(before) : undefined
      if (beforePos !== undefined && untrack(store.activeTraversal) === null) {
        store.updateCurrentSubLocation(target, {
          kind: 'chat',
          position: beforePos,
        })
      }
      if (afterSub !== undefined) {
        store.arrive({
          target,
          subLocation: afterSub,
          cause,
        })
        if (cause === 'cycle')
          armDwellTimer()
        else
          clearDwellTimer()
      }
    },
    jumpToChatOrigin: (agentId) => {
      const origin = store.getChatOrigin(agentId)
      if (!origin?.originVisitId || !store.hasVisit(origin.originVisitId))
        return false
      store.clearChatOrigin(agentId)
      return jumpToVisit(origin.originVisitId, 'chat-origin')
    },
  }

  const requestOpenHistoryPopover = () => {
    if (untrack(isNavigationBlocked))
      return
    setOpenHistoryPopoverSignal(n => n + 1)
  }

  return {
    canGoBack,
    canGoForward,
    isNavigationBlocked,
    backDestination,
    forwardDestination,
    resolvedHistoryEntries,
    currentVisitId,
    goBack,
    goForward,
    jumpToVisit,
    withCause,
    withArrivalSubLocation,
    recordSubLocationJump,
    captureDeparting,
    promoteDraftToTab,
    replaceTabId,
    isAutoAckDeferred,
    highlightedTileId,
    chatOriginBridge,
    openHistoryPopoverSignal,
    requestOpenHistoryPopover,
  }
}
