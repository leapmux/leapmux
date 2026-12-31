import type { Accessor } from 'solid-js'
import type { TabSelectOptions } from './useTabOperations'
import type { SeekOutcome } from '~/components/chat/chatSeek'
import type { FileNavigationRequest } from '~/lib/linkFragments'
import type { ArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { DraftTab, DraftTabStore } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { FocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { BeginStepSpec, NavigationHistoryList, PromotedTabInfo } from '~/stores/navigationHistory.store'
import type {
  ChatHistoryPosition,
  ChatSubLocation,
  FileSubLocation,
  HistoryEntry,
  HistoryTarget,
  NavigationCause,
  NavigationTriggerSource,
  TabSubLocation,
} from '~/stores/navigationHistory.types'
import type { FileTab, Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { GO_BACK_MENU_ID, GO_FORWARD_MENU_ID, isTauriApp, setMenuItemEnabled } from '~/api/platformBridge'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onAccountDataDeleted, onStorageAccountChange } from '~/lib/browserStorage'
import { createLogger } from '~/lib/logger'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { onCommandExecuted } from '~/lib/shortcuts/commands'
import { isMac } from '~/lib/shortcuts/platform'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { focusBrowserPane, getBrowserPaneForElement, getFocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import { endFocusRequest, keepFocusElsewhere, requestPromptFocus } from '~/stores/focusRequest.store'
import { loadNavigationHistory, saveNavigationHistory } from '~/stores/navigationHistory.persistence'
import { createNavigationHistoryStore, isSameHistoryTarget } from '~/stores/navigationHistory.store'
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
  visibleKeyForTile: (tileId: string) => string | null
  hasBlockingPrompt: (tab: Tab) => boolean
  revealTab: (tab: Tab, options?: TabSelectOptions) => void
  showWorkspace: (workspaceId: string) => void
  focusTile: (tileId: string, workspaceId?: string) => void
  focusEditor: () => void
  setLocationStatus: (text: string) => void
  captureChatSubLocation: (agentId: string) => ChatSubLocation | undefined
  seekChatFromHistory: (agentId: string, position: ChatHistoryPosition, signal: AbortSignal) => Promise<SeekOutcome>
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
  hasAnyHistory: Accessor<boolean>
  isNavigationBlocked: Accessor<boolean>
  backDestination: Accessor<ResolvedNavigationHistoryItem | undefined>
  forwardDestination: Accessor<ResolvedNavigationHistoryItem | undefined>
  historyEntries: Accessor<NavigationHistoryList>
  resolvedHistoryEntries: Accessor<ResolvedNavigationHistoryList>
  goBack: (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent) => boolean
  goForward: (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent) => boolean
  jumpToVisit: (visitId: string, source?: NavigationTriggerSource) => boolean
  withCause: <T>(cause: NavigationCause, fn: () => T) => T
  settleProvisional: () => void
  recordSubLocationJump: (tab: Tab, subLocation: TabSubLocation, cause?: 'visit' | 'cycle') => void
  recordFileNavigationTarget: (tab: FileTab, target: FileNavigationRequest) => void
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

  let hydratedBrowserTabId: string | null = null
  let scopedCause: NavigationCause | undefined
  let restoringDepth = 0
  let pendingArrivalSubLocation: { target: HistoryTarget, subLocation: TabSubLocation } | null = null
  let activeAbortController: AbortController | null = null
  let dwellTimer: ReturnType<typeof setTimeout> | null = null
  let autoAckTimer: ReturnType<typeof setTimeout> | null = null
  let autoAckPausedByBlur = false
  let tileHighlightTimer: ReturnType<typeof setTimeout> | null = null
  let saveTimer: ReturnType<typeof setTimeout> | null = null
  let browserFocusRaf: number | null = null
  let disposed = false

  // Safeguard #2: modifier-release focus hold state.
  let modifierHoldActive = false
  let deferredFocusTarget: DeferredFocusTarget = null
  let modifierListenersAttached = false

  const clearDwellTimer = () => {
    if (dwellTimer !== null) {
      clearTimeout(dwellTimer)
      dwellTimer = null
    }
  }

  const clearAutoAckTimer = () => {
    if (autoAckTimer !== null) {
      clearTimeout(autoAckTimer)
      autoAckTimer = null
    }
  }

  const clearTileHighlightTimer = () => {
    if (tileHighlightTimer !== null) {
      clearTimeout(tileHighlightTimer)
      tileHighlightTimer = null
    }
  }

  const clearSaveTimer = () => {
    if (saveTimer !== null) {
      clearTimeout(saveTimer)
      saveTimer = null
    }
  }

  const clearBrowserFocusRaf = () => {
    if (browserFocusRaf !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(browserFocusRaf)
      browserFocusRaf = null
    }
  }

  const armDwellTimer = () => {
    clearDwellTimer()
    dwellTimer = setTimeout(() => {
      dwellTimer = null
      store.settleProvisional()
    }, provisionalDwellMs)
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
    autoAckTimer = setTimeout(() => {
      autoAckTimer = null
      autoAckPausedByBlur = false
      setProvisionalAutoAckBlocked(new Set<string>())
    }, provisionalAutoAckSettleMs)
  }

  const clearAutoAckForActiveTab = () => {
    const item = untrack(opts.displayedItem)
    if (item?.kind !== 'crdt')
      return
    const key = tabKey(item.tab)
    const blocked = untrack(provisionalAutoAckBlocked)
    if (!blocked.has(key))
      return
    const next = new Set(blocked)
    next.delete(key)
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
    tileHighlightTimer = setTimeout(() => {
      tileHighlightTimer = null
      setHighlightedTileId(null)
    }, tileHighlightMs)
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
  const hasAnyHistory = createMemo(() => canGoBack() || canGoForward())

  const backDestination = createMemo(() => {
    const entry = backEntry()
    return entry ? resolveHistoryItem(entry, 'back') : undefined
  })

  const forwardDestination = createMemo(() => {
    const entry = forwardEntry()
    return entry ? resolveHistoryItem(entry, 'forward') : undefined
  })

  const historyEntries = createMemo(() => store.listReachable(isEntryReachable))

  const resolvedHistoryEntries = createMemo<ResolvedNavigationHistoryList>(() => {
    const list = historyEntries()
    return {
      forward: list.forward.map(entry => resolveHistoryItem(entry, 'forward')),
      current: list.current ? resolveHistoryItem(list.current, 'current') : undefined,
      back: list.back.map(entry => resolveHistoryItem(entry, 'back')),
    }
  })

  const captureSubLocationForTarget = (target: HistoryTarget): TabSubLocation | undefined => {
    if (target.kind !== 'tab')
      return undefined
    if (target.tabType === TabType.AGENT)
      return opts.captureChatSubLocation(target.tabId)
    const live = untrack(() => opts.tabView.getById(target.tabType, target.tabId))
    if (!live)
      return undefined
    return opts.captureSurfaceSubLocation(live)
  }

  const captureDeparting = () => {
    if (restoringDepth > 0 || untrack(store.activeTraversal) !== null)
      return
    const current = untrack(store.currentEntry)
    if (!current || current.target.kind !== 'tab')
      return
    const sub = captureSubLocationForTarget(current.target)
    if (sub === undefined)
      return
    // Preserve explicit file link anchors (`lineRange` / `fragment`) when departure
    // only captures scroll offsets (`viewerPosition`), so Back/Forward and reload
    // restore both line selection and scroll position.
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
  }

  const resetAllState = (disableMacMenu: boolean) => {
    clearDwellTimer()
    clearAutoAckTimer()
    clearTileHighlightTimer()
    clearSaveTimer()
    clearBrowserFocusRaf()
    clearModifierHold()
    abortActiveTraversal()
    pendingArrivalSubLocation = null
    autoAckPausedByBlur = false
    hydratedBrowserTabId = null
    setHighlightedTileId(null)
    setProvisionalAutoAckBlocked(new Set<string>())
    store.reset()
    if (disableMacMenu && isDesktopApp() && isMacPlatform()) {
      void syncMenuItemEnabled(GO_BACK_MENU_ID, false)
      void syncMenuItemEnabled(GO_FORWARD_MENU_ID, false)
    }
  }

  const flushSaveNow = () => {
    clearSaveTimer()
    if (disposed)
      return
    const tabId = untrack(opts.browserTabId)
    if (!untrack(opts.isBootstrapped) || !tabId || hydratedBrowserTabId !== tabId)
      return
    saveNavigationHistory(store.exportPersisted(tabId))
  }

  const scheduleSave = () => {
    clearSaveTimer()
    const tabId = untrack(opts.browserTabId)
    if (disposed || !untrack(opts.isBootstrapped) || !tabId || hydratedBrowserTabId !== tabId)
      return
    saveTimer = setTimeout(() => {
      saveTimer = null
      flushSaveNow()
    }, saveDebounceMs)
  }

  // Canonical identity observer + one-time hydration + browserTabId change reset.
  createEffect(() => {
    const bootstrapped = opts.isBootstrapped()
    const tabId = opts.browserTabId()
    const item = opts.displayedItem()
    const wsId = opts.activeWorkspaceId()
    if (!bootstrapped || !tabId)
      return

    if (hydratedBrowserTabId !== tabId) {
      const wasHydratedBefore = hydratedBrowserTabId !== null
      hydratedBrowserTabId = tabId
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
    }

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

    let cause: NavigationCause = scopedCause ?? 'visit'
    if (cause === 'traversal')
      return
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
        : captureSubLocationForTarget(target)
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
    store.entries()
    store.committedIndex()
    if (!bootstrapped || !tabId || hydratedBrowserTabId !== tabId)
      return
    scheduleSave()
  })

  // macOS native Go menu enabled-state sync.
  createEffect(() => {
    const back = canGoBack()
    const forward = canGoForward()
    if (isDesktopApp() && isMacPlatform()) {
      void syncMenuItemEnabled(GO_BACK_MENU_ID, back)
      void syncMenuItemEnabled(GO_FORWARD_MENU_ID, forward)
    }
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
      if (saveTimer !== null)
        flushSaveNow()
    }

    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden' && saveTimer !== null)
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

    const isStaleTraversal = () =>
      signal.aborted || disposed || untrack(store.activeTraversal)?.epoch !== epoch

    const pruneAndAdvance = () => {
      const aborted = store.abortStep(epoch, { prune: true })
      if (aborted && advanceOnPrune && !signal.aborted && !disposed)
        executeStep({ direction }, source, event, true)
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
                return
              }
              liveTab = untrack(() => opts.tabView.getById(target.tabType, target.tabId))
            }
          }
          if (!liveTab && target.tabType === TabType.AGENT && opts.locateReplacement) {
            const replacementId = await opts.locateReplacement(target.tabId, signal)
            if (isStaleTraversal()) {
              store.abortStep(epoch)
              return
            }
            if (replacementId && replacementId !== target.tabId) {
              liveTab = untrack(() => opts.tabView.getById(TabType.AGENT, replacementId))
              if (!liveTab) {
                await opts.archivedWorkspaces.loadWorkspaceOfTab(replacementId)
                if (isStaleTraversal()) {
                  store.abortStep(epoch)
                  return
                }
                liveTab = untrack(() => opts.tabView.getById(TabType.AGENT, replacementId))
              }
              if (liveTab) {
                store.replaceTabId(target.tabId, liveTab.id, liveTab.workspaceId, liveTab.workerId)
                if (isStaleTraversal()) {
                  store.abortStep(epoch)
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

          const prevVisibleKeys = getVisibleTabKeys()
          restoringDepth += 1
          try {
            batch(() => {
              opts.onBeforeReveal?.()
              if (holdModifierFocus) {
                activateModifierHold({ kind: 'tab', tabType: liveTab.type, tabId: liveTab.id })
                opts.revealTab(liveTab, { focusElsewhere: true })
              }
              else {
                clearModifierHold()
                opts.revealTab(liveTab, { focusPrompt: opts.hasBlockingPrompt(liveTab) })
              }
              if (liveTab.tileId && opts.floatingWindowStore) {
                const windowId = opts.floatingWindowStore.getWindowForTile(liveTab.tileId)
                if (windowId !== null)
                  opts.floatingWindowStore.bringToFront(windowId)
              }
              updateProvisionalAutoAckAfterReveal(prevVisibleKeys)
            })
          }
          finally {
            restoringDepth -= 1
          }
          armAutoAckTimer()

          if (!holdModifierFocus && liveTab.type === TabType.BROWSER) {
            clearBrowserFocusRaf()
            focusBrowser(liveTab.id)
            if (typeof requestAnimationFrame === 'function') {
              browserFocusRaf = requestAnimationFrame(() => {
                browserFocusRaf = null
                if (!signal.aborted && !disposed)
                  focusBrowser(liveTab.id)
              })
            }
          }

          if (wasVisibleInOtherTile && liveTab.tileId)
            triggerTileHighlight(liveTab.tileId)

          if (entry.subLocation) {
            if (entry.subLocation.kind === 'chat' && liveTab.type === TabType.AGENT) {
              await opts.seekChatFromHistory(liveTab.id, entry.subLocation.position, signal)
              if (isStaleTraversal()) {
                store.abortStep(epoch)
                return
              }
            }
            else {
              await opts.restoreSurfaceSubLocation(liveTab, entry.subLocation, signal)
              if (isStaleTraversal()) {
                store.abortStep(epoch)
                return
              }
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
            && untrack(() => opts.visibleKeyForTile(draftTileId) !== null)

          const prevVisibleKeys = getVisibleTabKeys()
          restoringDepth += 1
          try {
            batch(() => {
              opts.onBeforeReveal?.()
              if (holdModifierFocus)
                activateModifierHold(null)
              else
                clearModifierHold()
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
              updateProvisionalAutoAckAfterReveal(prevVisibleKeys)
            })
          }
          finally {
            restoringDepth -= 1
          }
          armAutoAckTimer()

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

          const prevVisibleKeys = getVisibleTabKeys()
          restoringDepth += 1
          try {
            batch(() => {
              opts.onBeforeReveal?.()
              if (holdModifierFocus)
                activateModifierHold(null)
              else
                clearModifierHold()
              opts.showWorkspace(target.workspaceId)
              updateProvisionalAutoAckAfterReveal(prevVisibleKeys)
            })
          }
          finally {
            restoringDepth -= 1
          }
          armAutoAckTimer()

          announceDestination(direction, workspaceLabel(target.workspaceId) ?? 'Workspace')
          store.commitStep(epoch)
        }
      }
    }
    catch (err) {
      log.warn('Navigation history restore aborted due to error', err)
      store.abortStep(epoch)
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
    const stepResult = store.beginStep(spec, isEntryReachable)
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
      const pane = hoveredPane ?? getFocusedBrowser()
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
    if (untrack(store.activeTraversal) !== null)
      abortActiveTraversal()
    const target = tabTarget(tab)
    captureDeparting()
    store.arrive({ target, subLocation, cause })
    if (cause === 'cycle')
      armDwellTimer()
    else
      clearDwellTimer()
  }

  const recordFileNavigationTarget = (tab: FileTab, targetReq: FileNavigationRequest) => {
    if (restoringDepth > 0)
      return
    if (!targetReq.lineRange && !targetReq.fragment)
      return
    const sub: FileSubLocation = {
      kind: 'file',
      filePath: tab.filePath,
      ...(targetReq.lineRange ? { lineRange: targetReq.lineRange } : {}),
      ...(targetReq.fragment ? { fragment: targetReq.fragment } : {}),
    }
    const target = tabTarget(tab)
    const current = untrack(store.currentEntry)
    const activeTraversal = untrack(store.activeTraversal)
    if (
      (current && isSameHistoryTarget(current.target, target))
      || (activeTraversal && isSameHistoryTarget(activeTraversal.entry.target, target))
    ) {
      if (activeTraversal)
        abortActiveTraversal()
      captureDeparting()
      store.arrive({ target, subLocation: sub, cause: 'visit' })
      clearDwellTimer()
    }
    else {
      pendingArrivalSubLocation = { target, subLocation: sub }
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
      const tab = untrack(() => opts.tabView.getById(TabType.AGENT, agentId))
      if (!tab)
        return
      const target = tabTarget(tab)
      const afterPos = after !== undefined ? savedScrollToChatHistoryPosition(after) : undefined
      if (afterPos !== undefined && untrack(store.activeTraversal) !== null)
        abortActiveTraversal()
      const beforePos = before !== undefined ? savedScrollToChatHistoryPosition(before) : undefined
      if (beforePos !== undefined && untrack(store.activeTraversal) === null) {
        store.updateCurrentSubLocation(target, {
          kind: 'chat',
          position: beforePos,
        })
      }
      if (afterPos !== undefined) {
        store.arrive({
          target,
          subLocation: {
            kind: 'chat',
            position: afterPos,
          },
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
    hasAnyHistory,
    isNavigationBlocked,
    backDestination,
    forwardDestination,
    historyEntries,
    resolvedHistoryEntries,
    goBack,
    goForward,
    jumpToVisit,
    withCause,
    settleProvisional,
    recordSubLocationJump,
    recordFileNavigationTarget,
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
