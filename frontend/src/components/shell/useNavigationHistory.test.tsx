import type { ShellDisplayedItem, UseNavigationHistoryOpts } from './useNavigationHistory'
import type { TabSelectOptions } from './useTabOperations'
import type { DraftTab } from '~/stores/draftTabs.store'
import type { BrowserHistoryStepOutcome, FocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import type { Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { GO_BACK_MENU_ID, GO_FORWARD_MENU_ID } from '~/api/platformBridge'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { dispatchHostHistoryStep } from '~/hooks/historyHostGuard'
import {
  deleteAccountData,
  resetStorageAccountForTests,
  sessionStorageClearForTests,
  setStorageAccountForTests,
  storageAccountId,
} from '~/lib/browserStorage'
import { executeCommand, registerCommand, resetCommands } from '~/lib/shortcuts/commands'
import { endFocusRequest, keepsFocusElsewhere } from '~/stores/focusRequest.store'
import { PROVISIONAL_AUTO_ACK_SETTLE_MS } from '~/stores/navigationHistory.types'
import { useNavigationHistory } from './useNavigationHistory'

function makeTab(id: string, type: TabType, workspaceId = 'ws-1', tileId = 'tile-1'): Tab {
  return {
    id,
    type,
    workspaceId,
    tileId,
    workerId: 'w-1',
    title: id,
    position: 0,
    pinned: false,
  } as unknown as Tab
}

function makeDraft(id: string, workspaceId = 'ws-1', tileId = 'tile-1', implicit = false): DraftTab {
  return {
    id,
    workspaceId,
    tileId,
    mode: 'agent',
    implicit,
    hidden: false,
    generation: 1,
    origin: {},
    forms: {
      agent: { title: `Draft ${id}` },
      terminal: { title: `Draft ${id}` },
      browser: { title: `Draft ${id}` },
    },
  } as unknown as DraftTab
}

function createHarness(overrides: Partial<UseNavigationHistoryOpts> = {}) {
  const [browserTabId, setBrowserTabId] = createSignal('bt-1')
  const [isBootstrapped, setIsBootstrapped] = createSignal(true)
  const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>('ws-1')
  const [focusedTileId, setFocusedTileId] = createSignal<string | null>('tile-1')
  const [displayedItem, setDisplayedItem] = createSignal<ShellDisplayedItem | undefined>(undefined)

  const liveTabs = new Map<string, Tab>()
  const [tabsVersion, setTabsVersion] = createSignal(0)
  const liveDrafts = new Map<string, DraftTab>()
  const [draftsVersion, setDraftsVersion] = createSignal(0)
  const [workspaces, setWorkspaces] = createSignal<Array<{ id: string, name: string }>>([
    { id: 'ws-1', name: 'Storefront' },
    { id: 'ws-2', name: 'Billing' },
  ])
  const [archivedIds, setArchivedIds] = createSignal<Set<string>>(new Set())
  const [archivedLayouts, setArchivedLayouts] = createSignal<Map<string, unknown>>(new Map())

  const visibleTabs = new Set<string>()
  const blockingPromptIds = new Set<string>()
  const floatingByTile = new Map<string, string>()

  const revealTab = vi.fn((tab: Tab, _opts?: TabSelectOptions) => {
    setActiveWorkspaceId(tab.workspaceId)
    if (tab.tileId)
      setFocusedTileId(tab.tileId)
    visibleTabs.clear()
    visibleTabs.add(`${tab.type}:${tab.id}`)
    setDisplayedItem({ kind: 'crdt', tab })
  })
  const showWorkspace = vi.fn((wsId: string) => {
    setActiveWorkspaceId(wsId)
    setDisplayedItem(undefined)
  })
  const focusTile = vi.fn((tileId: string) => setFocusedTileId(tileId))
  const focusEditor = vi.fn()
  const focusTerminal = vi.fn()
  const focusBrowser = vi.fn()
  const bringToFront = vi.fn()
  const setLocationStatus = vi.fn()
  const syncMenuItemEnabled = vi.fn(async () => {})
  const loadWorkspaceOfTab = vi.fn(async () => {})
  const loadWorkspace = vi.fn(async () => {})
  const seekChatFromHistory = vi.fn(async () => 'moved' as const)
  const captureSurfaceSubLocation = vi.fn(() => undefined)
  const restoreSurfaceSubLocation = vi.fn()
  const selectDraft = vi.fn((id: string) => {
    const d = liveDrafts.get(id)
    if (d)
      setDisplayedItem({ kind: 'draft', draft: d })
  })

  const accountEndListeners = new Set<() => void>()
  const triggerAccountEnd = () => {
    for (const cb of accountEndListeners)
      cb()
  }

  let controller!: ReturnType<typeof useNavigationHistory>
  const dispose = createRoot((d) => {
    controller = useNavigationHistory({
      browserTabId,
      isBootstrapped,
      displayedItem,
      activeWorkspaceId,
      tabView: {
        getById: (type, id) => {
          tabsVersion()
          return liveTabs.get(`${type}:${id}`)
        },
        forWorkspace: (wsId) => {
          tabsVersion()
          return [...liveTabs.values()].filter(t => t.workspaceId === wsId)
        },
      },
      drafts: {
        get: (id) => {
          draftsVersion()
          return id ? liveDrafts.get(id) : undefined
        },
        all: () => {
          draftsVersion()
          return [...liveDrafts.values()]
        },
        effectiveTileId: d => d.tileId ?? '',
        selectDraft,
      },
      layoutStore: { focusedTileId: () => focusedTileId() ?? '' },
      floatingWindowStore: {
        getWindowForTile: tileId => floatingByTile.get(tileId) ?? null,
        bringToFront,
      },
      workspaceStore: {
        state: {
          get workspaces() {
            return workspaces()
          },
        },
      },
      archivedWorkspaces: {
        archivedIds,
        layout: id => archivedLayouts().get(id) as never,
        loadWorkspace,
        loadWorkspaceOfTab,
      },
      isTabVisible: tab => visibleTabs.has(`${tab.type}:${tab.id}`),
      visibleKeyForTile: () => 'visible',
      hasBlockingPrompt: tab => blockingPromptIds.has(tab.id),
      revealTab,
      showWorkspace,
      focusTile,
      focusEditor,
      setLocationStatus,
      captureChatSubLocation: () => undefined,
      seekChatFromHistory,
      captureSurfaceSubLocation,
      restoreSurfaceSubLocation,
      onAccountEnd: (cb) => {
        accountEndListeners.add(cb)
        return () => accountEndListeners.delete(cb)
      },
      focusTerminal,
      focusBrowser,
      isReducedMotion: () => false,
      isDesktopApp: () => true,
      isMacPlatform: () => true,
      syncMenuItemEnabled,
      ...overrides,
    })
    return d
  })

  return {
    controller,
    dispose,
    setBrowserTabId,
    setIsBootstrapped,
    setActiveWorkspaceId,
    setFocusedTileId,
    setDisplayedItem,
    addTab(tab: Tab) {
      liveTabs.set(`${tab.type}:${tab.id}`, tab)
      setTabsVersion(v => v + 1)
    },
    removeTab(tab: Tab) {
      liveTabs.delete(`${tab.type}:${tab.id}`)
      setTabsVersion(v => v + 1)
    },
    addDraft(draft: DraftTab) {
      liveDrafts.set(draft.id, draft)
      setDraftsVersion(v => v + 1)
    },
    setWorkspaces,
    setArchivedIds,
    setArchivedLayouts,
    visibleTabs,
    blockingPromptIds,
    floatingByTile,
    revealTab,
    showWorkspace,
    focusTile,
    focusEditor,
    focusTerminal,
    focusBrowser,
    bringToFront,
    setLocationStatus,
    syncMenuItemEnabled,
    loadWorkspaceOfTab,
    loadWorkspace,
    seekChatFromHistory,
    selectDraft,
    triggerAccountEnd,
  }
}

describe('useNavigationHistory', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    sessionStorageClearForTests()
    resetStorageAccountForTests()
    setStorageAccountForTests('user-a')
    endFocusRequest()
    resetCommands()
  })

  afterEach(() => {
    endFocusRequest()
    resetCommands()
    document.body.innerHTML = ''
    sessionStorageClearForTests()
    resetStorageAccountForTests()
    vi.useRealTimers()
  })

  it('defers auto-ack in batch with blur/focus pause and holds modifier focus until all modifiers lift', () => {
    const h = createHarness()
    const agent = makeTab('agent-1', TabType.AGENT)
    const term = makeTab('term-1', TabType.TERMINAL)
    const browser = makeTab('browser-1', TabType.BROWSER)
    h.addTab(agent)
    h.addTab(term)
    h.addTab(browser)
    h.blockingPromptIds.add(agent.id)

    h.setDisplayedItem({ kind: 'crdt', tab: agent })
    h.setDisplayedItem({ kind: 'crdt', tab: browser })
    h.setDisplayedItem({ kind: 'crdt', tab: term })

    // Press Alt+ArrowLeft: reveals browser with focusElsewhere, defers auto-ack immediately.
    const ev1 = new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true })
    expect(h.controller.goBack('keyboard', ev1)).toBe(true)
    expect(h.revealTab).toHaveBeenLastCalledWith(browser, { focusElsewhere: true })
    expect(h.controller.isAutoAckDeferred(browser)).toBe(true)
    expect(keepsFocusElsewhere(browser.id)).toBe(true)
    expect(h.focusBrowser).not.toHaveBeenCalled()

    // Releasing ArrowLeft while Alt is STILL held keeps focus held (persistent keyup, not { once: true }).
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'ArrowLeft', altKey: true }))
    expect(h.focusBrowser).not.toHaveBeenCalled()

    // Window blur pauses auto-ack settle timer AND cancels modifier focus hold without stealing focus.
    window.dispatchEvent(new Event('blur'))
    vi.advanceTimersByTime(PROVISIONAL_AUTO_ACK_SETTLE_MS + 200)
    expect(h.controller.isAutoAckDeferred(browser)).toBe(true)
    expect(h.focusBrowser).not.toHaveBeenCalled()

    // Window focus re-arms auto-ack settle timer.
    window.dispatchEvent(new Event('focus'))
    vi.advanceTimersByTime(PROVISIONAL_AUTO_ACK_SETTLE_MS)
    expect(h.controller.isAutoAckDeferred(browser)).toBe(false)

    // Press Alt+ArrowLeft again onto blocking-prompt agent, then lift Alt -> requests prompt focus (not editor).
    const ev2 = new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true })
    expect(h.controller.goBack('keyboard', ev2)).toBe(true)
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', altKey: false }))
    expect(h.focusEditor).not.toHaveBeenCalled()

    // Non-modifier forward onto BROWSER calls focusBrowserPane immediately.
    expect(h.controller.goForward('titlebar')).toBe(true)
    expect(h.focusBrowser).toHaveBeenCalledWith(browser.id)

    h.dispose()
  })

  it('classifies sibling-tab active close as repair preserving Forward and brings floating windows to front', () => {
    const h = createHarness()
    const a = makeTab('a', TabType.AGENT, 'ws-1', 'tile-1')
    const b = makeTab('b', TabType.AGENT, 'ws-1', 'tile-float')
    const sibling = makeTab('sibling', TabType.AGENT, 'ws-1', 'tile-1')
    h.addTab(a)
    h.addTab(b)
    h.addTab(sibling)
    h.floatingByTile.set('tile-float', 'win-9')

    h.setDisplayedItem({ kind: 'crdt', tab: a })
    h.setDisplayedItem({ kind: 'crdt', tab: b })
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(h.controller.canGoForward()).toBe(true)

    // Close active tab `a` while sibling takes focus -> automatic repair preserves Forward (`b`).
    h.removeTab(a)
    h.setDisplayedItem({ kind: 'crdt', tab: sibling })
    expect(h.controller.canGoForward()).toBe(true)

    // Stepping forward onto floating tile `b` calls floatingWindowStore.bringToFront('win-9').
    expect(h.controller.goForward('titlebar')).toBe(true)
    expect(h.bringToFront).toHaveBeenCalledWith('win-9')

    h.dispose()
  })

  it('restores drafts and empty workspaces, and guards empty workspaces that hold drafts', () => {
    const h = createHarness()
    const a = makeTab('a', TabType.AGENT, 'ws-1')
    const d1 = makeDraft('d1', 'ws-1', 'tile-1', false)
    h.addTab(a)
    h.addDraft(d1)

    h.setDisplayedItem({ kind: 'crdt', tab: a })
    h.setDisplayedItem({ kind: 'draft', draft: d1 })

    // Switch to truly empty workspace ws-2 -> recorded as workspace target.
    h.setActiveWorkspaceId('ws-2')
    h.setDisplayedItem(undefined)

    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(h.selectDraft).toHaveBeenCalledWith('d1')
    expect(h.controller.goForward('titlebar')).toBe(true)
    expect(h.showWorkspace).toHaveBeenCalledWith('ws-2')

    // A workspace that still holds a non-implicit draft must not record an empty workspace entry
    // when displayedItem transiently becomes undefined.
    const countBefore = h.controller.resolvedHistoryEntries().back.length
    h.setActiveWorkspaceId('ws-1')
    h.setDisplayedItem(undefined)
    expect(h.controller.resolvedHistoryEntries().back).toHaveLength(countBefore)

    h.dispose()
  })

  it('handles archived workspace read-only load, rejection abort, missing-tab prune fallback, and async chat abort', async () => {
    let resolveChat!: () => void
    const chatSignals: AbortSignal[] = []
    const h = createHarness({
      seekChatFromHistory: vi.fn((_id, _pos, signal) => {
        chatSignals.push(signal)
        return new Promise<'moved'>(r => (resolveChat = () => r('moved')))
      }),
    })
    const liveA = makeTab('live-a', TabType.AGENT, 'ws-1')
    const archivedTab = makeTab('arch-tab', TabType.AGENT, 'ws-arch')
    const liveB = makeTab('live-b', TabType.AGENT, 'ws-1')
    h.addTab(liveA)
    h.addTab(archivedTab)
    h.addTab(liveB)

    h.setDisplayedItem({ kind: 'crdt', tab: liveA })
    h.setDisplayedItem({ kind: 'crdt', tab: archivedTab })
    h.setDisplayedItem({ kind: 'crdt', tab: liveB })

    // Archive ws-arch and unload its layout: archivedTab is absent from liveTabs but still reachable via unloaded archive.
    h.removeTab(archivedTab)
    h.setArchivedIds(new Set(['ws-arch']))

    // 1. Rejected archived load aborts cleanly without throwing unhandled rejection.
    h.loadWorkspaceOfTab.mockRejectedValueOnce(new Error('offline'))
    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(h.loadWorkspaceOfTab).toHaveBeenCalledWith('arch-tab')

    // 2. Resolved load that still lacks the deleted tab prunes it and advances to liveA.
    h.loadWorkspaceOfTab.mockResolvedValueOnce(undefined)
    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(h.revealTab).toHaveBeenLastCalledWith(liveA, { focusPrompt: false })

    // 3. Rapid async chat seek aborts prior signal when a second step starts.
    h.controller.chatOriginBridge.onChatJumpCommitted(
      'live-a',
      { atBottom: true, hasMoreNewer: false },
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm-10', seq: 10n, offsetWithinRow: 0 } },
      'visit',
    )
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(chatSignals).toHaveLength(1)
    expect(chatSignals[0]!.aborted).toBe(false)

    expect(h.controller.goForward('titlebar')).toBe(true)
    expect(chatSignals[0]!.aborted).toBe(true)
    resolveChat()

    h.dispose()
  })

  it('routes menu invocation through host guard, syncs macOS Go menu items, re-keys on browserTabId change, and resets on account teardown', async () => {
    const paneStep = vi.fn((): BrowserHistoryStepOutcome => 'stepped')
    const fakePane = { tryStepHistory: paneStep } as unknown as FocusedBrowserPane
    const h = createHarness({
      getFocusedBrowser: () => fakePane,
    })
    const a = makeTab('a', TabType.AGENT)
    const b = makeTab('b', TabType.AGENT)
    h.addTab(a)
    h.addTab(b)
    h.setDisplayedItem({ kind: 'crdt', tab: a })
    h.setDisplayedItem({ kind: 'crdt', tab: b })

    // macOS Go menu sync enabled Back after visiting A -> B.
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_BACK_MENU_ID, true)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_FORWARD_MENU_ID, false)

    // Keyboard step with focused BrowserPane chains into page history first:
    // 'stepped' and 'in-flight' consume the step; 'boundary' falls through to global history.
    expect(h.controller.goBack('keyboard')).toBe(true)
    expect(paneStep).toHaveBeenCalledWith(-1)
    expect(h.revealTab).not.toHaveBeenCalled()

    paneStep.mockReturnValueOnce('in-flight')
    expect(h.controller.goBack('keyboard')).toBe(true)
    expect(h.revealTab).not.toHaveBeenCalled()

    paneStep.mockReturnValueOnce('boundary')
    expect(h.controller.goBack('keyboard')).toBe(true)
    expect(h.revealTab).toHaveBeenCalledWith(a, { focusPrompt: false })
    expect(h.controller.goForward('titlebar')).toBe(true)
    h.revealTab.mockClear()

    // Menu invocation routed through dispatchHostHistoryStep respects open dialogs, popovers, & Preferences.
    let prefsTopmost = false
    const closePreferences = vi.fn()
    registerCommand({
      id: 'app.goBack',
      title: 'Go Back',
      handler: (inv) => {
        if (inv?.source === 'menu') {
          dispatchHostHistoryStep('back', undefined, {
            onBack: () => { h.controller.goBack('menu') },
            onForward: () => { h.controller.goForward('menu') },
            onClosePreferences: closePreferences,
            isPreferencesTopmost: () => prefsTopmost,
          })
        }
      },
    })

    const dialog = document.createElement('dialog')
    dialog.setAttribute('open', '')
    document.body.appendChild(dialog)
    executeCommand('app.goBack', { source: 'menu' })
    expect(h.revealTab).not.toHaveBeenCalled()
    dialog.remove()

    // Open menu popover over topmost Preferences consumes silently without closing Preferences.
    prefsTopmost = true
    const menuPopover = document.createElement('menu')
    menuPopover.setAttribute('popover', 'auto')
    document.body.appendChild(menuPopover)
    menuPopover.showPopover()
    executeCommand('app.goBack', { source: 'menu' })
    expect(closePreferences).not.toHaveBeenCalled()
    expect(h.revealTab).not.toHaveBeenCalled()
    menuPopover.remove()

    executeCommand('app.goBack', { source: 'menu' })
    expect(closePreferences).toHaveBeenCalledTimes(1)
    prefsTopmost = false

    // Duplicated tab changing browserTabId resets inherited trail.
    h.setBrowserTabId('bt-duplicated')
    expect(h.controller.canGoBack()).toBe(false)

    // Re-add history, then trigger account end and deleteAccountData -> clears trail & disables macOS menu.
    h.setDisplayedItem({ kind: 'crdt', tab: a })
    h.setDisplayedItem({ kind: 'crdt', tab: b })
    expect(h.controller.canGoBack()).toBe(true)
    h.syncMenuItemEnabled.mockClear()
    h.triggerAccountEnd()
    expect(h.controller.canGoBack()).toBe(false)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_BACK_MENU_ID, false)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_FORWARD_MENU_ID, false)

    vi.useRealTimers()
    await deleteAccountData(storageAccountId()!)
    h.dispose()
  })
})
