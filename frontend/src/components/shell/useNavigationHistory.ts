import type { Accessor } from 'solid-js'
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
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { GO_BACK_MENU_ID, GO_FORWARD_MENU_ID, isTauriApp, setMenuItemEnabled } from '~/api/platformBridge'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onAccountDataDeleted, onStorageAccountChange } from '~/lib/browserStorage'
import { setWithout } from '~/lib/immutableCollections'
import { createLogger } from '~/lib/logger'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { onCommandExecuted } from '~/lib/shortcuts/commands'
import { isMac } from '~/lib/shortcuts/platform'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { focusBrowserPane, getBrowserPaneForElement, getFocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import { endFocusRequest, keepFocusElsewhere, requestPromptFocus } from '~/stores/focusRequest.store'
import { loadNavigationHistory, saveNavigationHistory } from '~/stores/navigationHistory.persistence'
import { createNavigationHistoryStore, isSameHistoryTarget, isSameSubLocation } from '~/stores/navigationHistory.store'
import {
  chatHistoryPositionToSavedScroll,
  PROVISIONAL_AUTO_ACK_SETTLE_MS,
  PROVISIONAL_DWELL_MS,
  savedScrollToChatHistoryPosition,
} from '~/stores/navigationHistory.types'
import { tabDisplayLabel, tabKey } from '~/stores/tab.helpers'

const log = createLogger('navigation-history')
const DEFAULT_TILE_HIGHLIGHT_MS = 250
const DEFAULT_SAVE_DEBOUNCE_MS = 250
const MODIFIER_HOLD_FOCUS_KEY = '__nav-history-hold__'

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
  'chat.previousPrompt',
  'chat.nextPrompt',
  'chat.previousAttention',
  'chat.nextAttention',
  'chat.nextError',
])

export type ShellDisplayedItem
  = | { kind: 'crdt', tab: Tab }
    | { kind: 'draft', draft: DraftTab }

export interface ResolvedNavigationHistoryItem {
  visitId: string
  entry: HistoryEntry
  title: string
  detail?: string | undefined
  workspaceName?: string | undefined
  tabType?: TabType | undefined
  tab?: Tab | undefined
  kind: HistoryTarget['kind']
  section: 'forward' | 'current' | 'back'
}

export interface ResolvedNavigationHistoryList {
  forward: ResolvedNavigationHistoryItem[]
  current: ResolvedNavigationHistoryItem | undefined
  back: ResolvedNavigationHistoryItem[]
}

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
  browserTabId: Accessor<string>
  isBootstrapped: Accessor<boolean>
  displayedItem: Accessor<ShellDisplayedItem | undefined>
  activeWorkspaceId: Accessor<string | null | undefined>
  tabView: Pick<TabView, 'getById' | 'forWorkspace'>
  drafts: Pick<DraftTabStore, 'get' | 'all' | 'effectiveTileId' | 'selectDraft'>
  layoutStore: Pick<ReturnType<typeof createLayoutStore>, 'focusedTileId'>
  floatingWindowStore?: Pick<ReturnType<typeof createFloatingWindowStore>, 'getWindowForTile' | 'bringToFront'> | undefined
  workspaceStore: { state: { workspaces: readonly { id: string, name?: string | undefined }[] } }
  workspaceTitle?: (workspaceId: string) => string | undefined
  archivedWorkspaces: Pick<ArchivedWorkspacesStore, 'archivedIds' | 'layout' | 'loadWorkspace' | 'loadWorkspaceOfTab'>
  locateReplacement?: (retiredTabId: string, signal: AbortSignal) => Promise<string | undefined>
  isTabVisible: (tab: Tab) => boolean
  isDraftVisible?: (draft: DraftTab) => boolean
  hasBlockingPrompt: (tab: Tab) => boolean
  revealTab: (tab: Tab, options?: TabSelectOptions) => void
  showWorkspace: (workspaceId: string) => void
  focusTile: (tileId: string, workspaceId?: string) => void
  focusEditor: () => void
  setLocationStatus: (text: string) => void
  captureSurfaceSubLocation: (tab: Tab) => TabSubLocation | undefined
  restoreSurfaceSubLocation: (tab: Tab, subLocation: TabSubLocation, signal: AbortSignal) => void | Promise<void>
  onAccountEnd?: (cb: () => void) => () => void
  /** Optional hook invoked right before revealing a history destination (e.g. closing mobile overlays including `'drafts'`). */
  onBeforeReveal?: () => void
  /** True while a `/?tab=<id>` startup deep link is still resolving so transient default tabs are not pushed ahead of it. */
  isDeepLinkPending?: Accessor<boolean>
  /** Optional full-workspace overlay gate (for example `OverviewOverlay`) that blocks Back/Forward underneath it. */
  isNavigationBlocked?: Accessor<boolean>

  // Optional test/platform overrides.
  now?: () => number
  focusTerminal?: (tabId: string) => void
  focusBrowser?: (tabId: string) => void
  getBrowserPaneForTarget?: (el: Element | null | undefined) => FocusedBrowserPane | undefined
  getFocusedBrowser?: () => FocusedBrowserPane | undefined
  isReducedMotion?: () => boolean
  isDesktopApp?: () => boolean
  isMacPlatform?: () => boolean
  syncMenuItemEnabled?: (itemId: string, enabled: boolean) => void | Promise<void>
  provisionalDwellMs?: number
  provisionalAutoAckSettleMs?: number
  tileHighlightMs?: number
  saveDebounceMs?: number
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
  recordSubLocationJump: (tab: Tab, subLocation: TabSubLocation, cause?: 'visit' | 'cycle') => void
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

export function formatHistoryItemDetail(
  item: Pick<ResolvedNavigationHistoryItem, 'workspaceName' | 'detail'>,
): string | undefined {
  const parts = [item.workspaceName, item.detail].filter((part): part is string => Boolean(part))
  return parts.length > 0
    ? parts.join(' \u00B7 ')
    : undefined
}

export function formatHistorySubLocationDetail(sub: TabSubLocation | undefined): string | undefined {
  if (!sub)
    return undefined
  switch (sub.kind) {
    case 'chat':
      return undefined
    case 'file': {
      if (sub.lineRange) {
        return sub.lineRange.startLine === sub.lineRange.endLine
          ? `Line ${sub.lineRange.startLine}`
          : `Lines ${sub.lineRange.startLine}\u2013${sub.lineRange.endLine}`
      }
      if (sub.fragment)
        return `#${sub.fragment}`
      return undefined
    }
    case 'artifact-group': {
      if (sub.headingId)
        return `#${sub.headingId}`
      if (sub.selection.kind === 'folder')
        return sub.selection.relativePath || 'Gallery'
      return undefined
    }
    case 'usage': {
      if (sub.mode === 'overview')
        return 'Overview'
      if (sub.mode === 'limits')
        return 'Limits'
      return 'Sessions'
    }
  }
}

type DeferredFocusTarget = { kind: 'tab', tabType: TabType, tabId: string } | null

/**
 * Shell controller for strictly local, per-window global navigation history.
 *
 * Coordinates hybrid navigation recording, provisional cycling coalescing,
 * attention auto-ack deferral, modifier-release focus holds, focus/hover-scoped
 * BrowserPane page-first chaining, archived workspace read-only loading,
 * account-scoped persistence, and macOS Go menu state sync.
 */
export function useNavigationHistory(opts: UseNavigationHistoryOpts): NavigationHistoryController {
  const store = createNavigationHistoryStore({
    ...(opts.now ? { now: opts.now } : {}),
  })

  const focusTerminal = opts.focusTerminal ?? (() => {})
  const focusBrowser = opts.focusBrowser ?? focusBrowserPane
  const getBrowserPaneForTarget = opts.getBrowserPaneForTarget ?? getBrowserPaneForElement
  const getFocusedBrowser = opts.getFocusedBrowser ?? getFocusedBrowserPane
  const isReducedMotion = opts.isReducedMotion ?? prefersReducedMotion
  const isDesktopApp = opts.isDesktopApp ?? isTauriApp
  const isMacPlatform = opts.isMacPlatform ?? isMac
  const syncMenuItemEnabled = opts.syncMenuItemEnabled ?? setMenuItemEnabled
  const provisionalDwellMs = opts.provisionalDwellMs ?? PROVISIONAL_DWELL_MS
  const provisionalAutoAckSettleMs = opts.provisionalAutoAckSettleMs ?? PROVISIONAL_AUTO_ACK_SETTLE_MS
  const tileHighlightMs = opts.tileHighlightMs ?? DEFAULT_TILE_HIGHLIGHT_MS
  const saveDebounceMs = opts.saveDebounceMs ?? DEFAULT_SAVE_DEBOUNCE_MS

  const [provisionalAutoAckBlocked, setProvisionalAutoAckBlocked] = createSignal<ReadonlySet<string>>(new Set())
  const [highlightedTileId, setHighlightedTileId] = createSignal<string | null>(null)
  const [openHistoryPopoverSignal, setOpenHistoryPopoverSignal] = createSignal(0)
  const [hydratedBrowserTabId, setHydratedBrowserTabId] = createSignal<string | null>(null)

  const timers = createOwnedTimers()
  let scopedCause: NavigationCause | undefined
  let restoringDepth = 0
  let pendingArrivalSubLocation: { target: HistoryTarget, subLocation: TabSubLocation } | null = null
  let activeAbortController: AbortController | null = null
  let cancelDwell: (() => void) | null = null
  let cancelAutoAck: (() => void) | null = null
  let autoAckPausedByBlur = false
  let cancelTileHighlight: (() => void) | null = null
  let cancelSave: (() => void) | null = null
  let browserFocusRaf: number | null = null
  let syncedBackEnabled: boolean | undefined
  let syncedForwardEnabled: boolean | undefined
  let disposed = false

  // Safeguard #2: modifier-release focus hold state.
  let modifierHoldActive = false
  let deferredFocusTarget: DeferredFocusTarget = null
  let modifierListenersAttached = false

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

  const clearSaveTimer = () => {
    cancelSave?.()
    cancelSave = null
  }

  const clearBrowserFocusRaf = () => {
    if (browserFocusRaf !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(browserFocusRaf)
      browserFocusRaf = null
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
    const item = untrack(opts.displayedItem)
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

  const detachModifierListeners = () => {
    if (!modifierListenersAttached || typeof window === 'undefined')
      return
    window.removeEventListener('keyup', handleModifierKeyUp, true)
    window.removeEventListener('blur', handleModifierWindowBlur)
    modifierListenersAttached = false
  }

  const applySafeFocusToTarget = (target: DeferredFocusTarget) => {
    if (!target)
      return
    const live = untrack(() => opts.tabView.getById(target.tabType, target.tabId))
    if (!live)
      return
    const currentItem = untrack(opts.displayedItem)
    if (currentItem?.kind !== 'crdt' || currentItem.tab.type !== live.type || currentItem.tab.id !== live.id)
      return
    if (live.type === TabType.AGENT) {
      if (opts.hasBlockingPrompt(live))
        requestPromptFocus(live.id)
      else
        opts.focusEditor()
    }
    else if (live.type === TabType.TERMINAL) {
      focusTerminal(live.id)
    }
    else if (live.type === TabType.BROWSER) {
      focusBrowser(live.id)
    }
  }

  function handleModifierKeyUp(e: KeyboardEvent) {
    if (!modifierHoldActive)
      return
    // Stay held while any navigation modifier remains pressed so rapid
    // Alt+← ← ← bursts never focus intermediate terminals or composers.
    if (e.altKey || e.metaKey || e.ctrlKey)
      return
    const target = deferredFocusTarget
    modifierHoldActive = false
    deferredFocusTarget = null
    detachModifierListeners()
    endFocusRequest()
    applySafeFocusToTarget(target)
  }

  function handleModifierWindowBlur() {
    if (!modifierHoldActive)
      return
    // Never steal OS window focus back when the user switches windows mid-chord.
    modifierHoldActive = false
    deferredFocusTarget = null
    detachModifierListeners()
    endFocusRequest()
  }

  const activateModifierHold = (target: DeferredFocusTarget) => {
    modifierHoldActive = true
    deferredFocusTarget = target
    keepFocusElsewhere(target ? target.tabId : MODIFIER_HOLD_FOCUS_KEY)
    if (!modifierListenersAttached && typeof window !== 'undefined') {
      // Persistent listener (never `{ once: true }`) so releasing ArrowLeft
      // before releasing Alt keeps the hold armed until all modifiers lift.
      window.addEventListener('keyup', handleModifierKeyUp, true)
      window.addEventListener('blur', handleModifierWindowBlur)
      modifierListenersAttached = true
    }
  }

  const clearModifierHold = () => {
    if (!modifierHoldActive)
      return
    modifierHoldActive = false
    deferredFocusTarget = null
    detachModifierListeners()
    endFocusRequest()
  }

  const workspaceLabel = (workspaceId: string): string | undefined => {
    const titled = opts.workspaceTitle?.(workspaceId)?.trim()
    if (titled)
      return titled
    const row = opts.workspaceStore.state.workspaces.find(w => w.id === workspaceId)
    return row?.name?.trim() || undefined
  }

  const isEntryReachable = (entry: HistoryEntry): boolean => {
    const target = entry.target
    switch (target.kind) {
      case 'tab': {
        if (opts.tabView.getById(target.tabType, target.tabId))
          return true
        // An unloaded archived workspace may still contain this tab until
        // read-only layout loading resolves; an already-loaded layout lacking
        // the tab is immediately unreachable.
        return Boolean(
          opts.archivedWorkspaces.archivedIds()?.has(target.workspaceHintId)
          && !opts.archivedWorkspaces.layout(target.workspaceHintId),
        )
      }
      case 'draft': {
        const draft = opts.drafts.get(target.draftId)
        return Boolean(draft && !draft.implicit)
      }
      case 'workspace': {
        return opts.workspaceStore.state.workspaces.some(w => w.id === target.workspaceId)
          || Boolean(opts.archivedWorkspaces.archivedIds()?.has(target.workspaceId))
      }
    }
  }

  const isStepCandidate = (entry: HistoryEntry): boolean =>
    isEntryReachable(entry)
    || (
      Boolean(opts.locateReplacement)
      && entry.target.kind === 'tab'
      && entry.target.tabType === TabType.AGENT
    )

  const resolveHistoryItem = (
    entry: HistoryEntry,
    section: 'forward' | 'current' | 'back',
  ): ResolvedNavigationHistoryItem => {
    const target = entry.target
    const detail = formatHistorySubLocationDetail(entry.subLocation)
    switch (target.kind) {
      case 'tab': {
        const live = opts.tabView.getById(target.tabType, target.tabId)
        return {
          visitId: entry.visitId,
          entry,
          title: live ? tabDisplayLabel(live) : 'Archived Tab',
          detail,
          workspaceName: workspaceLabel(live?.workspaceId ?? target.workspaceHintId),
          tabType: target.tabType,
          ...(live ? { tab: live } : {}),
          kind: 'tab',
          section,
        }
      }
      case 'draft': {
        const draft = opts.drafts.get(target.draftId)
        return {
          visitId: entry.visitId,
          entry,
          title: draft ? draftTabLabel(draft) : 'New Tab',
          detail,
          workspaceName: workspaceLabel(draft?.workspaceId ?? target.workspaceHintId),
          kind: 'draft',
          section,
        }
      }
      case 'workspace': {
        return {
          visitId: entry.visitId,
          entry,
          title: workspaceLabel(target.workspaceId) ?? 'Workspace',
          detail,
          workspaceName: undefined,
          kind: 'workspace',
          section,
        }
      }
    }
  }

  const isNavigationBlocked = () => Boolean(opts.isNavigationBlocked?.())
  const backEntry = createMemo(() => store.peekReachable(-1, isEntryReachable))
  const forwardEntry = createMemo(() => store.peekReachable(1, isEntryReachable))
  const canGoBack = createMemo(() => !isNavigationBlocked() && backEntry() !== undefined)
  const canGoForward = createMemo(() => !isNavigationBlocked() && forwardEntry() !== undefined)

  const backDestination = createMemo(() => {
    const entry = backEntry()
    return entry ? resolveHistoryItem(entry, 'back') : undefined
  })

  const forwardDestination = createMemo(() => {
    const entry = forwardEntry()
    return entry ? resolveHistoryItem(entry, 'forward') : undefined
  })

  const resolvedHistoryEntries = createMemo<ResolvedNavigationHistoryList>(() => {
    const list = store.listReachable(isEntryReachable)
    return {
      forward: list.forward.map(entry => resolveHistoryItem(entry, 'forward')),
      current: list.current ? resolveHistoryItem(list.current, 'current') : undefined,
      back: list.back.map(entry => resolveHistoryItem(entry, 'back')),
    }
  })

  const currentVisitId = (): string | undefined =>
    untrack(store.currentEntry)?.visitId

  const captureSubLocationForTarget = (target: HistoryTarget): TabSubLocation | undefined => {
    if (target.kind !== 'tab')
      return undefined
    const live = untrack(() => opts.tabView.getById(target.tabType, target.tabId))
    if (!live)
      return undefined
    return opts.captureSurfaceSubLocation(live)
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
    const wsId = untrack(opts.activeWorkspaceId)
    const keys = new Set<string>()
    if (!wsId)
      return keys
    for (const tab of untrack(() => opts.tabView.forWorkspace(wsId))) {
      if (untrack(() => opts.isTabVisible(tab)))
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

  const abortActiveTraversal = () => {
    if (activeAbortController) {
      activeAbortController.abort()
      activeAbortController = null
    }
    const active = untrack(store.activeTraversal)
    if (active !== null)
      store.abortStep(active.epoch)
  }

  const resetAllState = (disableMacMenu: boolean) => {
    timers.clear()
    cancelDwell = null
    cancelAutoAck = null
    cancelTileHighlight = null
    cancelSave = null
    clearBrowserFocusRaf()
    clearModifierHold()
    abortActiveTraversal()
    pendingArrivalSubLocation = null
    autoAckPausedByBlur = false
    setHydratedBrowserTabId(null)
    setHighlightedTileId(null)
    setProvisionalAutoAckBlocked(new Set<string>())
    store.reset()
    if (disableMacMenu && isDesktopApp() && isMacPlatform()) {
      syncedBackEnabled = false
      syncedForwardEnabled = false
      void syncMenuItemEnabled(GO_BACK_MENU_ID, false)
      void syncMenuItemEnabled(GO_FORWARD_MENU_ID, false)
    }
  }

  const flushSaveNow = () => {
    clearSaveTimer()
    if (disposed)
      return
    const tabId = untrack(opts.browserTabId)
    if (!untrack(opts.isBootstrapped) || !tabId || untrack(hydratedBrowserTabId) !== tabId)
      return
    saveNavigationHistory(store.exportPersisted(tabId))
  }

  const scheduleSave = () => {
    clearSaveTimer()
    const tabId = untrack(opts.browserTabId)
    if (disposed || !untrack(opts.isBootstrapped) || !tabId || untrack(hydratedBrowserTabId) !== tabId)
      return
    cancelSave = timers.after(saveDebounceMs, () => {
      cancelSave = null
      flushSaveNow()
    })
  }

  const ensureHydrated = (tabId: string): boolean => {
    if (disposed || !untrack(opts.isBootstrapped) || !tabId)
      return false
    const currentHydrated = untrack(hydratedBrowserTabId)
    if (currentHydrated === tabId)
      return true
    const wasHydratedBefore = currentHydrated !== null
    setHydratedBrowserTabId(tabId)
    if (wasHydratedBefore) {
      // Duplicated browser tab regenerated its identity after initial load:
      // drop the inherited trail rather than overwriting the original tab's key.
      clearDwellTimer()
      clearSaveTimer()
      abortActiveTraversal()
      store.reset()
    }
    const loaded = loadNavigationHistory(tabId)
    if (loaded)
      store.hydratePersisted(loaded, tabId)
    return true
  }

  // Canonical identity observer + one-time hydration + browserTabId change reset.
  createEffect(() => {
    const bootstrapped = opts.isBootstrapped()
    const tabId = opts.browserTabId()
    const item = opts.displayedItem()
    const wsId = opts.activeWorkspaceId()
    if (disposed || !bootstrapped || !tabId)
      return

    ensureHydrated(tabId)

    if (opts.isDeepLinkPending?.())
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
      const hasTabs = untrack(() => opts.tabView.forWorkspace(wsId).length > 0)
      const hasNonImplicitDraft = untrack(() =>
        opts.drafts.all().some(d => d.workspaceId === wsId && !d.implicit && !d.hidden),
      )
      if (!hasTabs && !hasNonImplicitDraft)
        target = { kind: 'workspace', workspaceId: wsId }
    }

    if (!target)
      return

    const pendingSub = pendingArrivalSubLocation && isSameHistoryTarget(pendingArrivalSubLocation.target, target)
      ? pendingArrivalSubLocation.subLocation
      : undefined
    if (pendingSub)
      pendingArrivalSubLocation = null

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

  // Debounced persistence effect.
  createEffect(() => {
    const bootstrapped = opts.isBootstrapped()
    const tabId = opts.browserTabId()
    const hydratedId = hydratedBrowserTabId()
    store.entries()
    store.committedIndex()
    if (!bootstrapped || !tabId || hydratedId !== tabId)
      return
    scheduleSave()
  })

  // Clear pending deferred browser focus if an overlay blocks navigation before the animation frame fires.
  createEffect(() => {
    if (isNavigationBlocked())
      clearBrowserFocusRaf()
  })

  // macOS native Go menu enabled-state sync (independent per direction to skip redundant IPC calls).
  createEffect(() => {
    const back = canGoBack()
    if (!isDesktopApp() || !isMacPlatform() || syncedBackEnabled === back)
      return
    syncedBackEnabled = back
    void syncMenuItemEnabled(GO_BACK_MENU_ID, back)
  })
  createEffect(() => {
    const forward = canGoForward()
    if (!isDesktopApp() || !isMacPlatform() || syncedForwardEnabled === forward)
      return
    syncedForwardEnabled = forward
    void syncMenuItemEnabled(GO_FORWARD_MENU_ID, forward)
  })

  // Window & document listeners for provisional dwell settle, auto-ack blur/focus, and pagehide flush.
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

    const handlePageHide = () => {
      if (cancelSave !== null)
        flushSaveNow()
    }

    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden' && cancelSave !== null)
        flushSaveNow()
    }

    document.addEventListener('keydown', handleKeyDown, true)
    document.addEventListener('pointerdown', handlePointerDown, true)
    window.addEventListener('blur', handleWindowBlur)
    window.addEventListener('focus', handleWindowFocus)
    window.addEventListener('pagehide', handlePageHide)
    document.addEventListener('visibilitychange', handleVisibilityChange)

    onCleanup(() => {
      document.removeEventListener('keydown', handleKeyDown, true)
      document.removeEventListener('pointerdown', handlePointerDown, true)
      window.removeEventListener('blur', handleWindowBlur)
      window.removeEventListener('focus', handleWindowFocus)
      window.removeEventListener('pagehide', handlePageHide)
      document.removeEventListener('visibilitychange', handleVisibilityChange)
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
  if (opts.onAccountEnd)
    onCleanup(opts.onAccountEnd(() => resetAllState(true)))
  onCleanup(onStorageAccountChange(() => resetAllState(true)))
  onCleanup(onAccountDataDeleted(() => resetAllState(true)))
  onCleanup(() => {
    disposed = true
    resetAllState(true)
  })

  const announceDestination = (direction: -1 | 1, label: string) => {
    opts.setLocationStatus(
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
      activateModifierHold(null)
    else
      clearModifierHold()

    const isStaleTraversal = () =>
      signal.aborted || disposed || untrack(store.activeTraversal)?.epoch !== epoch

    const releaseUnclaimedHold = () => {
      if (!signal.aborted && modifierHoldActive && deferredFocusTarget === null)
        clearModifierHold()
    }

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
      const shouldHoldFocus = holdModifierFocus && modifierHoldActive
      const prevVisibleKeys = getVisibleTabKeys()
      clearBrowserFocusRaf()
      restoringDepth += 1
      try {
        batch(() => {
          opts.onBeforeReveal?.()
          if (shouldHoldFocus)
            activateModifierHold(focusTarget)
          else
            clearModifierHold()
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
          let liveTab = untrack(() => opts.tabView.getById(target.tabType, target.tabId))
          if (!liveTab) {
            const shouldLoadArchive = untrack(() =>
              Boolean(
                opts.archivedWorkspaces.archivedIds()?.has(target.workspaceHintId)
                && !opts.archivedWorkspaces.layout(target.workspaceHintId),
              ),
            )
            if (shouldLoadArchive) {
              await opts.archivedWorkspaces.loadWorkspaceOfTab(target.tabId)
              if (isStaleTraversal()) {
                store.abortStep(epoch)
                releaseUnclaimedHold()
                return
              }
              liveTab = untrack(() => opts.tabView.getById(target.tabType, target.tabId))
            }
          }
          if (!liveTab && target.tabType === TabType.AGENT && opts.locateReplacement) {
            const replacementId = await opts.locateReplacement(target.tabId, signal)
            if (isStaleTraversal()) {
              store.abortStep(epoch)
              releaseUnclaimedHold()
              return
            }
            if (replacementId && replacementId !== target.tabId) {
              liveTab = untrack(() => opts.tabView.getById(TabType.AGENT, replacementId))
              if (!liveTab) {
                await opts.archivedWorkspaces.loadWorkspaceOfTab(replacementId)
                if (isStaleTraversal()) {
                  store.abortStep(epoch)
                  releaseUnclaimedHold()
                  return
                }
                liveTab = untrack(() => opts.tabView.getById(TabType.AGENT, replacementId))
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

          const sameWorkspace = liveTab.workspaceId === untrack(opts.activeWorkspaceId)
          const prevFocusedTile = untrack(opts.layoutStore.focusedTileId)
          const wasVisibleInOtherTile = sameWorkspace
            && Boolean(liveTab.tileId)
            && liveTab.tileId !== prevFocusedTile
            && untrack(() => opts.isTabVisible(liveTab))

          const shouldHoldFocus = revealDestination(
            { kind: 'tab', tabType: liveTab.type, tabId: liveTab.id },
            (held) => {
              if (held)
                opts.revealTab(liveTab, { focusElsewhere: true })
              else
                opts.revealTab(liveTab, { focusPrompt: opts.hasBlockingPrompt(liveTab) })
              if (liveTab.tileId && opts.floatingWindowStore) {
                const windowId = opts.floatingWindowStore.getWindowForTile(liveTab.tileId)
                if (windowId !== null)
                  opts.floatingWindowStore.bringToFront(windowId)
              }
            },
          )

          if (!shouldHoldFocus && liveTab.type === TabType.BROWSER) {
            focusBrowser(liveTab.id)
            if (typeof requestAnimationFrame === 'function') {
              const expectedTabId = liveTab.id
              browserFocusRaf = requestAnimationFrame(() => {
                browserFocusRaf = null
                if (signal.aborted || disposed || untrack(isNavigationBlocked))
                  return
                const current = untrack(opts.displayedItem)
                if (current?.kind !== 'crdt' || current.tab.type !== TabType.BROWSER || current.tab.id !== expectedTabId)
                  return
                focusBrowser(expectedTabId)
              })
            }
          }

          if (wasVisibleInOtherTile && liveTab.tileId)
            triggerTileHighlight(liveTab.tileId)

          if (entry.subLocation) {
            await opts.restoreSurfaceSubLocation(liveTab, entry.subLocation, signal)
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
          const draft = untrack(() => opts.drafts.get(target.draftId))
          if (!draft || draft.implicit) {
            pruneAndAdvance()
            return
          }

          const draftTileId = untrack(() => opts.drafts.effectiveTileId(draft))
          const sameWorkspace = draft.workspaceId === untrack(opts.activeWorkspaceId)
          const prevFocusedTile = untrack(opts.layoutStore.focusedTileId)
          const wasVisibleInOtherTile = sameWorkspace
            && Boolean(draftTileId)
            && draftTileId !== prevFocusedTile
            && untrack(() => Boolean(opts.isDraftVisible?.(draft)))

          revealDestination(null, () => {
            if (draft.workspaceId && draft.workspaceId !== untrack(opts.activeWorkspaceId))
              opts.showWorkspace(draft.workspaceId)
            if (draftTileId) {
              opts.focusTile(draftTileId, draft.workspaceId)
              if (opts.floatingWindowStore) {
                const windowId = opts.floatingWindowStore.getWindowForTile(draftTileId)
                if (windowId !== null)
                  opts.floatingWindowStore.bringToFront(windowId)
              }
            }
            opts.drafts.selectDraft(draft.id)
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
              opts.archivedWorkspaces.archivedIds()?.has(target.workspaceId)
              && !opts.archivedWorkspaces.layout(target.workspaceId),
            ),
          )
          if (needsArchiveLoad) {
            await opts.archivedWorkspaces.loadWorkspace(target.workspaceId)
            if (isStaleTraversal()) {
              store.abortStep(epoch)
              releaseUnclaimedHold()
              return
            }
          }
          const exists = untrack(() =>
            opts.workspaceStore.state.workspaces.some(w => w.id === target.workspaceId)
            || Boolean(opts.archivedWorkspaces.archivedIds()?.has(target.workspaceId)),
          )
          if (!exists) {
            pruneAndAdvance()
            return
          }

          revealDestination(null, () => {
            opts.showWorkspace(target.workspaceId)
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
    cause: 'visit' | 'cycle' = 'visit',
  ) => {
    if (restoringDepth > 0)
      return
    const tabId = untrack(opts.browserTabId)
    if (tabId)
      ensureHydrated(tabId)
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
      // Queue for the upcoming tab arrival when the target tab is not displayed yet;
      // if already displayed (for example right after account data deletion), record directly.
      const displayed = untrack(opts.displayedItem)
      const isDisplayedTarget = displayed?.kind === 'crdt'
        && displayed.tab.type === tab.type
        && displayed.tab.id === tab.id
      if (!isDisplayedTarget) {
        pendingArrivalSubLocation = { target, subLocation }
        return
      }
    }
    if (activeTraversal !== null)
      abortActiveTraversal()
    captureDeparting()
    store.arrive({ target, subLocation, cause })
    if (cause === 'cycle')
      armDwellTimer()
    else
      clearDwellTimer()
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
      const tab = untrack(() => opts.tabView.getById(TabType.AGENT, agentId))
      if (!tab)
        return
      const tabId = untrack(opts.browserTabId)
      if (tabId)
        ensureHydrated(tabId)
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
