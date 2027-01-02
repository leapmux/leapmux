import type { ShellDisplayedItem, UseNavigationHistoryOpts } from './useNavigationHistory'
import type { TabSelectOptions } from './useTabOperations'
import type { DraftTab } from '~/stores/draftTabs.store'
import type { BrowserHistoryStepOutcome, FocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import type { FileTab, Tab } from '~/stores/tab.types'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { GO_BACK_MENU_ID, GO_FORWARD_MENU_ID } from '~/api/platformBridge'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  deleteAccountData,
  resetStorageAccountForTests,
  sessionStorageClearForTests,
  setStorageAccountForTests,
  storageAccountId,
} from '~/lib/browserStorage'
import { executeCommand, registerCommand, resetCommands } from '~/lib/shortcuts/commands'
import { COMPUTER_PANE_ATTRIBUTE, getFocusedComputerPane, registerComputerPane } from '~/stores/focusedComputerPane.store'
import { endFocusRequest, keepsFocusElsewhere, wantsPromptFocus } from '~/stores/focusRequest.store'
import { loadNavigationHistory, saveNavigationHistory } from '~/stores/navigationHistory.persistence'
import { PROVISIONAL_AUTO_ACK_SETTLE_MS } from '~/stores/navigationHistory.types'
import { createMobileOverlayState } from './MobileLayout'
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

function makeFileTab(id: string, filePath: string, workspaceId = 'ws-1', tileId = 'tile-1'): FileTab {
  return {
    ...makeTab(id, TabType.FILE, workspaceId, tileId),
    filePath,
  } as unknown as FileTab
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

interface HarnessOptions {
  initialBrowserTabId?: string
  initialWorkspaceId?: string | null
  stores?: Partial<UseNavigationHistoryOpts['stores']>
  state?: Partial<UseNavigationHistoryOpts['state']>
  actions?: Partial<UseNavigationHistoryOpts['actions']>
  surfaces?: Partial<UseNavigationHistoryOpts['surfaces']>
  lifecycle?: Partial<NonNullable<UseNavigationHistoryOpts['lifecycle']>>
  overrides?: Partial<NonNullable<UseNavigationHistoryOpts['overrides']>>
}

const activeDisposers = new Set<() => void>()

function createHarness(options: HarnessOptions = {}) {
  const {
    initialBrowserTabId = 'bt-1',
    initialWorkspaceId = 'ws-1',
    stores: storeOverrides,
    state: stateOverrides,
    actions: actionOverrides,
    surfaces: surfaceOverrides,
    lifecycle: lifecycleOverrides,
    overrides: platformOverrides,
  } = options
  const [browserTabId, setBrowserTabId] = createSignal(initialBrowserTabId)
  const [isBootstrapped, setIsBootstrapped] = createSignal(true)
  const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>(initialWorkspaceId)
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
  const visibleDraftIds = new Set<string>()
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
  const focusTabPane = vi.fn()
  const bringToFront = vi.fn()
  const setLocationStatus = vi.fn()
  const syncMenuItemEnabled = vi.fn(async () => {})
  const loadWorkspaceOfTab = vi.fn(async (_tabId: string): Promise<string | undefined> => undefined)
  const loadWorkspace = vi.fn(async () => {})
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
  const rawDispose = createRoot((d) => {
    controller = useNavigationHistory({
      stores: {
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
        ...storeOverrides,
      },
      state: {
        browserTabId,
        isBootstrapped,
        displayedItem,
        activeWorkspaceId,
        isTabVisible: tab => visibleTabs.has(`${tab.type}:${tab.id}`),
        isDraftVisible: draft => visibleDraftIds.has(draft.id),
        hasBlockingPrompt: tab => blockingPromptIds.has(tab.id),
        ...stateOverrides,
      },
      actions: {
        revealTab,
        showWorkspace,
        focusTile,
        focusEditor,
        focusTerminal,
        focusTabPane,
        setLocationStatus,
        ...actionOverrides,
      },
      surfaces: {
        captureSubLocation: captureSurfaceSubLocation,
        restoreSubLocation: restoreSurfaceSubLocation,
        ...surfaceOverrides,
      },
      lifecycle: {
        onAccountEnd: (cb) => {
          accountEndListeners.add(cb)
          return () => accountEndListeners.delete(cb)
        },
        ...lifecycleOverrides,
      },
      overrides: {
        isReducedMotion: () => false,
        isDesktopApp: () => true,
        isMacPlatform: () => true,
        syncMenuItemEnabled,
        ...platformOverrides,
      },
    })
    return d
  })
  const dispose = () => {
    activeDisposers.delete(dispose)
    rawDispose()
  }
  activeDisposers.add(dispose)

  return {
    controller,
    dispose,
    browserTabId,
    setBrowserTabId,
    setIsBootstrapped,
    activeWorkspaceId,
    setActiveWorkspaceId,
    setFocusedTileId,
    displayedItem,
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
    archivedIds,
    setArchivedIds,
    setArchivedLayouts,
    visibleTabs,
    visibleDraftIds,
    blockingPromptIds,
    floatingByTile,
    revealTab,
    showWorkspace,
    focusTile,
    focusEditor,
    focusTerminal,
    focusTabPane,
    bringToFront,
    setLocationStatus,
    syncMenuItemEnabled,
    loadWorkspaceOfTab,
    loadWorkspace,
    restoreSurfaceSubLocation,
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
    for (const dispose of [...activeDisposers])
      dispose()
    activeDisposers.clear()
    endFocusRequest()
    resetCommands()
    document.body.innerHTML = ''
    sessionStorageClearForTests()
    resetStorageAccountForTests()
    vi.useRealTimers()
  })

  it('focuses the pane of a Computer tab, at once and after the modifier of a keyboard step lifts', () => {
    const toggleElementPicker = vi.fn()
    const pane = document.createElement('div')
    pane.setAttribute(COMPUTER_PANE_ATTRIBUTE, '')
    pane.tabIndex = -1
    document.body.append(pane)
    onTestFinished(registerComputerPane(pane, {
      toggleElementPicker,
      focusPane: () => {
        pane.focus()
        return true
      },
    }, 'computer-1'))
    const h = createHarness({ actions: { focusTabPane: undefined } })
    const computer = makeTab('computer-1', TabType.COMPUTER)
    const agent = makeTab('agent-1', TabType.AGENT)
    h.addTab(computer)
    h.addTab(agent)
    h.setDisplayedItem({ kind: 'crdt', tab: computer })
    h.setDisplayedItem({ kind: 'crdt', tab: agent })

    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(document.activeElement).toBe(pane)
    getFocusedComputerPane()?.toggleElementPicker()
    expect(toggleElementPicker).toHaveBeenCalledOnce()

    expect(h.controller.goForward('titlebar')).toBe(true)
    pane.blur()
    expect(h.controller.goBack('keyboard', new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true }))).toBe(true)
    expect(document.activeElement).not.toBe(pane)
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', altKey: false }))
    expect(document.activeElement).toBe(pane)
    h.dispose()
  })

  it('defers auto-ack atomically in batch for multi-tile split workspaces, retains still-visible keys, prunes hidden ones, and pauses on blur', () => {
    const splitA1 = makeTab('split-a1', TabType.AGENT, 'ws-1', 'tile-1')
    const splitA2 = makeTab('split-a2', TabType.AGENT, 'ws-1', 'tile-1')
    const splitB1 = makeTab('split-b1', TabType.AGENT, 'ws-1', 'tile-2')
    const otherC1 = makeTab('other-c1', TabType.AGENT, 'ws-2', 'tile-3')

    const activeByTile = new Map<string, Tab>([
      ['tile-1', splitA1],
      ['tile-2', splitB1],
      ['tile-3', otherC1],
    ])
    const tileIdsByWorkspace = new Map<string, string[]>([
      ['ws-1', ['tile-1', 'tile-2']],
      ['ws-2', ['tile-3']],
    ])

    let h!: ReturnType<typeof createHarness>
    const syncVisibilityForWorkspace = (wsId: string) => {
      h.visibleTabs.clear()
      for (const tileId of tileIdsByWorkspace.get(wsId) ?? []) {
        const shown = activeByTile.get(tileId)
        if (shown)
          h.visibleTabs.add(`${shown.type}:${shown.id}`)
      }
    }

    h = createHarness({
      actions: {
        revealTab: vi.fn((tab: Tab) => {
          if (tab.tileId)
            activeByTile.set(tab.tileId, tab)
          h.setActiveWorkspaceId(tab.workspaceId)
          if (tab.tileId)
            h.setFocusedTileId(tab.tileId)
          syncVisibilityForWorkspace(tab.workspaceId)
          h.setDisplayedItem({ kind: 'crdt', tab })
        }),
      },
    })

    h.addTab(splitA1)
    h.addTab(splitA2)
    h.addTab(splitB1)
    h.addTab(otherC1)

    // Visit splitA1 -> splitA2 (in ws-1 with splitB1 alongside) -> otherC1 (in ws-2).
    activeByTile.set('tile-1', splitA1)
    h.setActiveWorkspaceId('ws-1')
    syncVisibilityForWorkspace('ws-1')
    h.setDisplayedItem({ kind: 'crdt', tab: splitA1 })

    activeByTile.set('tile-1', splitA2)
    syncVisibilityForWorkspace('ws-1')
    h.setDisplayedItem({ kind: 'crdt', tab: splitA2 })

    h.setActiveWorkspaceId('ws-2')
    syncVisibilityForWorkspace('ws-2')
    h.setDisplayedItem({ kind: 'crdt', tab: otherC1 })

    // Reactive observer mirroring useVisibleFocusedAttentionAutoAck: must NEVER observe
    // a newly revealed tab with `isAutoAckDeferred === false` between revealTab and batch end.
    const observations: Array<{ tabId: string, tabDeferred: boolean, siblingDeferred: boolean }> = []
    const disposeObserver = createRoot((d) => {
      createEffect(() => {
        const item = h.displayedItem()
        if (item?.kind !== 'crdt')
          return
        observations.push({
          tabId: item.tab.id,
          tabDeferred: h.controller.isAutoAckDeferred(item.tab),
          siblingDeferred: h.controller.isAutoAckDeferred(splitB1),
        })
      })
      return d
    })
    observations.length = 0

    // Back #1: ws-2 (otherC1) -> ws-1 (splitA2 + unread splitB1). Both newly visible tabs are blocked atomically.
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(observations).toEqual([
      { tabId: 'split-a2', tabDeferred: true, siblingDeferred: true },
    ])
    expect(h.controller.isAutoAckDeferred(splitA2)).toBe(true)
    expect(h.controller.isAutoAckDeferred(splitB1)).toBe(true)

    observations.length = 0
    // Back #2: splitA2 -> splitA1 within ws-1. splitB1 stays visible (retained), splitA2 leaves screen (pruned),
    // and splitA1 becomes visible (blocked atomically inside batch).
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(observations).toEqual([
      { tabId: 'split-a1', tabDeferred: true, siblingDeferred: true },
    ])
    expect(h.controller.isAutoAckDeferred(splitA1)).toBe(true)
    expect(h.controller.isAutoAckDeferred(splitB1)).toBe(true)
    expect(h.controller.isAutoAckDeferred(splitA2)).toBe(false)

    // Window blur pauses settle timer; advancing past settle delay keeps both blocked.
    window.dispatchEvent(new Event('blur'))
    vi.advanceTimersByTime(PROVISIONAL_AUTO_ACK_SETTLE_MS + 200)
    expect(h.controller.isAutoAckDeferred(splitA1)).toBe(true)
    expect(h.controller.isAutoAckDeferred(splitB1)).toBe(true)

    // Window focus re-arms settle timer and clears both once settled.
    window.dispatchEvent(new Event('focus'))
    vi.advanceTimersByTime(PROVISIONAL_AUTO_ACK_SETTLE_MS)
    expect(h.controller.isAutoAckDeferred(splitA1)).toBe(false)
    expect(h.controller.isAutoAckDeferred(splitB1)).toBe(false)

    disposeObserver()
    h.dispose()
  })

  it('holds modifier focus across rapid multi-step Alt+ArrowLeft bursts until all modifiers lift and cancels on blur', () => {
    const h = createHarness()
    const agent = makeTab('agent-1', TabType.AGENT)
    const term = makeTab('term-1', TabType.TERMINAL)
    const browser = makeTab('browser-1', TabType.BROWSER)
    h.addTab(agent)
    h.addTab(term)
    h.addTab(browser)
    h.blockingPromptIds.add(agent.id)

    // Trail: agent (blocking prompt) -> browser -> term.
    h.setDisplayedItem({ kind: 'crdt', tab: agent })
    h.setDisplayedItem({ kind: 'crdt', tab: browser })
    h.setDisplayedItem({ kind: 'crdt', tab: term })

    // Step 1: Alt+ArrowLeft lands on browser with focusElsewhere held.
    expect(h.controller.goBack('keyboard', new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true }))).toBe(true)
    expect(h.revealTab).toHaveBeenLastCalledWith(browser, { focusElsewhere: true })
    expect(keepsFocusElsewhere(browser.id)).toBe(true)
    expect(h.focusTabPane).not.toHaveBeenCalled()

    // Releasing ArrowLeft while Alt stays held keeps the modifier hold armed.
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'ArrowLeft', altKey: true }))
    expect(h.focusTabPane).not.toHaveBeenCalled()
    expect(keepsFocusElsewhere(browser.id)).toBe(true)

    // Step 2 (while Alt is STILL held): second Alt+ArrowLeft lands on blocking-prompt agent.
    expect(h.controller.goBack('keyboard', new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true }))).toBe(true)
    expect(h.revealTab).toHaveBeenLastCalledWith(agent, { focusElsewhere: true })
    expect(keepsFocusElsewhere(agent.id)).toBe(true)
    expect(wantsPromptFocus(agent.id)).toBe(false)
    expect(h.focusEditor).not.toHaveBeenCalled()

    // Releasing ArrowLeft before Alt still does not release the hold.
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'ArrowLeft', altKey: true }))
    expect(wantsPromptFocus(agent.id)).toBe(false)

    // Lifting Alt finally ends focusElsewhere and requests prompt focus (never editor focus).
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', altKey: false }))
    expect(wantsPromptFocus(agent.id)).toBe(true)
    expect(h.focusEditor).not.toHaveBeenCalled()

    // Rapid multi-step Alt+ArrowRight -> Alt+ArrowRight onto terminal, lifting Alt after ArrowRight.
    expect(h.controller.goForward('keyboard', new KeyboardEvent('keydown', { key: 'ArrowRight', altKey: true }))).toBe(true)
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'ArrowRight', altKey: true }))
    expect(h.focusTabPane).not.toHaveBeenCalled()

    expect(h.controller.goForward('keyboard', new KeyboardEvent('keydown', { key: 'ArrowRight', altKey: true }))).toBe(true)
    expect(h.revealTab).toHaveBeenLastCalledWith(term, { focusElsewhere: true })
    expect(keepsFocusElsewhere(term.id)).toBe(true)
    expect(h.focusTerminal).not.toHaveBeenCalled()

    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'ArrowRight', altKey: true }))
    expect(h.focusTerminal).not.toHaveBeenCalled()

    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', altKey: false }))
    expect(h.focusTerminal).toHaveBeenCalledWith(term.id)

    // Window blur during modifier hold clears hold without stealing focus back to the pane.
    expect(h.controller.goBack('keyboard', new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true }))).toBe(true)
    expect(keepsFocusElsewhere(browser.id)).toBe(true)
    window.dispatchEvent(new Event('blur'))
    expect(keepsFocusElsewhere(browser.id)).toBe(false)
    expect(h.focusTabPane).not.toHaveBeenCalled()

    // Non-modifier traversal onto BROWSER calls focusTabPane immediately.
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(h.controller.goForward('titlebar')).toBe(true)
    expect(h.focusTabPane).toHaveBeenCalledWith(TabType.BROWSER, browser.id)

    h.dispose()
  })

  it('settles provisional entries immediately on non-cycling command execution while cycling commands keep them provisional', () => {
    const h = createHarness()
    const a = makeTab('a', TabType.AGENT)
    const b = makeTab('b', TabType.AGENT)
    const c = makeTab('c', TabType.AGENT)
    h.addTab(a)
    h.addTab(b)
    h.addTab(c)

    registerCommand({ id: 'app.nextTab', title: 'Next Tab', handler: () => {} })
    registerCommand({ id: 'app.toggleSidebar', title: 'Toggle Sidebar', handler: () => {} })

    // Establish settled trail [a, b], step back to a (Forward = [b]).
    h.setDisplayedItem({ kind: 'crdt', tab: a })
    h.setDisplayedItem({ kind: 'crdt', tab: b })
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(h.controller.forwardDestination()?.tab?.id).toBe('b')

    // Cycle to provisional c; executing app.nextTab must NOT settle c.
    h.controller.withCause('cycle', () => {
      h.setDisplayedItem({ kind: 'crdt', tab: c })
    })
    executeCommand('app.nextTab')

    // Cycling back to origin a discards provisional c and restores Forward = [b].
    h.controller.withCause('cycle', () => {
      h.setDisplayedItem({ kind: 'crdt', tab: a })
    })
    expect(h.controller.canGoForward()).toBe(true)
    expect(h.controller.forwardDestination()?.tab?.id).toBe('b')

    // Cycle to provisional c again; executing a non-cycling command settles c immediately.
    h.controller.withCause('cycle', () => {
      h.setDisplayedItem({ kind: 'crdt', tab: c })
    })
    executeCommand('app.toggleSidebar', { source: 'palette' })

    // Because c settled, cycling back to a now pushes provisional a after settled c (no Forward [b]).
    h.controller.withCause('cycle', () => {
      h.setDisplayedItem({ kind: 'crdt', tab: a })
    })
    expect(h.controller.canGoForward()).toBe(false)
    expect(h.controller.backDestination()?.tab?.id).toBe('c')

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

  it('handles archived workspace read-only load without unarchiving, rejection abort, missing-tab prune fallback, and rapid chat abort', async () => {
    let resolveChat!: () => void
    const chatSignals: AbortSignal[] = []
    const h = createHarness({
      surfaces: {
        restoreSubLocation: vi.fn((_tab, sub, signal) => {
          if (sub.kind === 'chat') {
            chatSignals.push(signal)
            return new Promise<void>(r => (resolveChat = r))
          }
          return undefined
        }),
      },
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

    // Archive ws-arch and unload its layout: archivedTab is absent from liveTabs but reachable via unloaded archive.
    h.removeTab(archivedTab)
    h.setArchivedIds(new Set(['ws-arch']))

    // 1. Successful archived workspace read-only load lands on archivedTab without unarchiving ws-arch.
    h.loadWorkspaceOfTab.mockImplementationOnce(async () => {
      h.addTab(archivedTab)
      h.setArchivedLayouts(new Map([['ws-arch', { loaded: true }]]))
      return 'ws-arch'
    })
    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(h.loadWorkspaceOfTab).toHaveBeenCalledWith('arch-tab')
    expect(h.revealTab).toHaveBeenLastCalledWith(archivedTab, { focusPrompt: false })
    expect(h.archivedIds().has('ws-arch')).toBe(true)
    expect(h.controller.resolvedHistoryEntries().current?.tab?.id).toBe('arch-tab')
    expect(h.controller.backDestination()?.tab?.id).toBe('live-a')
    expect(h.controller.forwardDestination()?.tab?.id).toBe('live-b')

    // Return to liveB and unload archivedTab again to test failure & missing-tab fallback paths.
    expect(h.controller.goForward('titlebar')).toBe(true)
    h.removeTab(archivedTab)
    h.setArchivedLayouts(new Map())

    // 2. Rejected archived load aborts cleanly without throwing unhandled rejection or stranding activeTraversal.
    h.revealTab.mockClear()
    h.loadWorkspaceOfTab.mockRejectedValueOnce(new Error('offline'))
    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(h.loadWorkspaceOfTab).toHaveBeenCalledTimes(2)
    expect(h.loadWorkspaceOfTab).toHaveBeenLastCalledWith('arch-tab')
    expect(h.revealTab).not.toHaveBeenCalled()
    expect(h.controller.resolvedHistoryEntries().current?.tab?.id).toBe('live-b')

    // 3. Resolved load that still lacks the deleted tab retries arch-tab, prunes it, and advances to liveA.
    h.loadWorkspaceOfTab.mockResolvedValueOnce(undefined)
    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(h.loadWorkspaceOfTab).toHaveBeenCalledTimes(3)
    expect(h.revealTab).toHaveBeenLastCalledWith(liveA, { focusPrompt: false })
    expect(h.controller.forwardDestination()?.tab?.id).toBe('live-b')

    // 4. Rapid async chat seek aborts prior signal when a second step starts.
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

  it('aborts in-flight archive load, chat seek, and surface restore when a non-traversal navigation arrives', async () => {
    let resolveArchive!: (workspaceId: string | undefined) => void
    let resolveChat!: () => void
    let resolveSurface!: () => void
    const chatSignals: AbortSignal[] = []
    const surfaceSignals: AbortSignal[] = []
    const h = createHarness({
      surfaces: {
        restoreSubLocation: vi.fn((_tab, sub, signal) => {
          if (sub.kind === 'chat') {
            chatSignals.push(signal)
            return new Promise<void>(r => (resolveChat = r))
          }
          surfaceSignals.push(signal)
          return new Promise<void>(r => (resolveSurface = r))
        }),
      },
    })
    const liveA = makeTab('live-a', TabType.AGENT, 'ws-1')
    const archivedTab = makeTab('arch-tab', TabType.AGENT, 'ws-arch')
    const liveB = makeTab('live-b', TabType.AGENT, 'ws-1')
    const liveC = makeTab('live-c', TabType.AGENT, 'ws-1')
    const fileTab = makeFileTab('file-1', 'src/app.ts', 'ws-1')
    h.addTab(liveA)
    h.addTab(archivedTab)
    h.addTab(liveB)
    h.addTab(liveC)
    h.addTab(fileTab)

    h.setDisplayedItem({ kind: 'crdt', tab: liveA })
    h.setDisplayedItem({ kind: 'crdt', tab: archivedTab })
    h.setDisplayedItem({ kind: 'crdt', tab: liveB })

    // 1. Back begins loading an unloaded archived tab; user clicks live tab C while load is pending.
    h.removeTab(archivedTab)
    h.setArchivedIds(new Set(['ws-arch']))
    h.loadWorkspaceOfTab.mockImplementationOnce(() => new Promise<string | undefined>(r => (resolveArchive = r)))
    h.revealTab.mockClear()
    h.setLocationStatus.mockClear()

    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(h.loadWorkspaceOfTab).toHaveBeenCalledWith('arch-tab')

    // User switches to liveC before archive load resolves.
    h.setDisplayedItem({ kind: 'crdt', tab: liveC })

    // Archive load now completes and populates the archived tab.
    h.addTab(archivedTab)
    h.setArchivedLayouts(new Map([['ws-arch', { loaded: true }]]))
    resolveArchive('ws-arch')
    await Promise.resolve()
    await Promise.resolve()

    expect(h.revealTab).not.toHaveBeenCalled()
    expect(h.setLocationStatus).not.toHaveBeenCalled()
    expect(h.controller.resolvedHistoryEntries().current?.tab?.id).toBe('live-c')

    // 2. Back starts an async chat seek on liveA; user switches away to liveC while seek is pending.
    h.setDisplayedItem({ kind: 'crdt', tab: liveA })
    h.controller.chatOriginBridge.onChatJumpCommitted(
      'live-a',
      { atBottom: true, hasMoreNewer: false },
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm-10', seq: 10n, offsetWithinRow: 0 } },
      'visit',
    )
    h.setDisplayedItem({ kind: 'crdt', tab: liveB })
    h.setLocationStatus.mockClear()

    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(chatSignals).toHaveLength(1)
    expect(chatSignals[0]!.aborted).toBe(false)

    h.setDisplayedItem({ kind: 'crdt', tab: liveC })
    expect(chatSignals[0]!.aborted).toBe(true)

    resolveChat()
    await Promise.resolve()
    await Promise.resolve()
    expect(h.setLocationStatus).not.toHaveBeenCalled()
    expect(h.controller.resolvedHistoryEntries().current?.tab?.id).toBe('live-c')

    // 3. In-flight surface restore is aborted when a sub-location jump arrives on the same file tab.
    h.setDisplayedItem({ kind: 'crdt', tab: fileTab })
    h.controller.recordSubLocationJump(fileTab, {
      kind: 'file',
      filePath: 'src/app.ts',
      lineRange: { startLine: 10, endLine: 10 },
    })
    h.setDisplayedItem({ kind: 'crdt', tab: liveB })
    h.setLocationStatus.mockClear()

    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(surfaceSignals).toHaveLength(1)
    expect(surfaceSignals[0]!.aborted).toBe(false)

    h.controller.recordSubLocationJump(fileTab, {
      kind: 'file',
      filePath: fileTab.filePath,
      lineRange: { startLine: 80, endLine: 80 },
    }, 'visit')
    expect(surfaceSignals[0]!.aborted).toBe(true)

    resolveSurface()
    await Promise.resolve()
    await Promise.resolve()
    expect(h.setLocationStatus).not.toHaveBeenCalled()

    h.dispose()
  })

  it('chains BrowserPane page history, syncs macOS Go menu items, and hydrates asynchronously on browserTabId transitions', () => {
    const a = makeTab('a', TabType.AGENT)
    const b = makeTab('b', TabType.AGENT)

    // Pre-populate persisted trail for browser tab 'bt-1' before controller hydrates.
    saveNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 1,
      entries: [
        {
          visitId: 'v-1',
          recordedAt: 1000,
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'a', workerId: 'w-1', workspaceHintId: 'ws-1' },
        },
        {
          visitId: 'v-2',
          recordedAt: 2000,
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'b', workerId: 'w-1', workspaceHintId: 'ws-1' },
        },
      ],
    })

    const paneStep = vi.fn((): BrowserHistoryStepOutcome => 'stepped')
    const fakePane = { tryStepHistory: paneStep } as unknown as FocusedBrowserPane
    const h = createHarness({
      initialBrowserTabId: '',
      overrides: {
        getFocusedBrowser: () => fakePane,
      },
    })
    h.addTab(a)
    h.addTab(b)
    h.setDisplayedItem({ kind: 'crdt', tab: b })

    // While browserTabId is still '', hydration and recording stay deferred.
    expect(h.controller.canGoBack()).toBe(false)
    expect(h.controller.resolvedHistoryEntries().current).toBeUndefined()

    // Async browserTabId resolution to 'bt-1' hydrates persisted [a, b] from sessionStorage.
    h.setBrowserTabId('bt-1')
    expect(h.controller.canGoBack()).toBe(true)
    expect(h.controller.backDestination()?.tab?.id).toBe('a')
    expect(h.controller.resolvedHistoryEntries().current?.tab?.id).toBe('b')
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

    // Subsequent browserTabId change (duplicated tab) resets inherited history.
    h.setBrowserTabId('bt-duplicated')
    expect(h.controller.canGoBack()).toBe(false)
    expect(h.controller.canGoForward()).toBe(false)

    h.dispose()
  })

  function setupActiveTrailForTeardown() {
    const chatSignals: AbortSignal[] = []
    const h = createHarness({
      surfaces: {
        restoreSubLocation: vi.fn((_tab, sub, signal) => {
          if (sub.kind === 'chat') {
            chatSignals.push(signal)
            return new Promise<void>(() => {})
          }
          return undefined
        }),
      },
    })
    const a = makeTab('a', TabType.AGENT)
    const b = makeTab('b', TabType.AGENT)
    h.addTab(a)
    h.addTab(b)
    h.setDisplayedItem({ kind: 'crdt', tab: a })
    h.controller.chatOriginBridge.onChatJumpCommitted(
      'a',
      { atBottom: true, hasMoreNewer: false },
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm-1', seq: 1n, offsetWithinRow: 0 } },
      'visit',
    )
    h.setDisplayedItem({ kind: 'crdt', tab: b })

    // Start an async Back traversal so an AbortSignal, auto-ack timer, and debounced save timer are all live.
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(chatSignals).toHaveLength(1)
    expect(chatSignals[0]!.aborted).toBe(false)
    expect(h.controller.isAutoAckDeferred(a)).toBe(true)
    expect(vi.getTimerCount()).toBeGreaterThan(0)
    h.syncMenuItemEnabled.mockClear()

    return { h, a, activeSignal: chatSignals[0]! }
  }

  it('clears entries, aborts in-flight signals, cancels timers, and disables macOS Go menu on onAccountEnd', () => {
    const { h, a, activeSignal } = setupActiveTrailForTeardown()

    h.triggerAccountEnd()

    expect(h.controller.canGoBack()).toBe(false)
    expect(h.controller.canGoForward()).toBe(false)
    expect(h.controller.resolvedHistoryEntries().current).toBeUndefined()
    expect(activeSignal.aborted).toBe(true)
    expect(h.controller.isAutoAckDeferred(a)).toBe(false)
    expect(vi.getTimerCount()).toBe(0)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_BACK_MENU_ID, false)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_FORWARD_MENU_ID, false)

    vi.advanceTimersByTime(5000)
    expect(loadNavigationHistory('bt-1')).toBeNull()

    h.dispose()
  })

  it('clears entries, aborts in-flight signals, cancels timers, and disables macOS Go menu on onStorageAccountChange', () => {
    const { h, a, activeSignal } = setupActiveTrailForTeardown()

    setStorageAccountForTests('user-b')

    expect(h.controller.canGoBack()).toBe(false)
    expect(h.controller.canGoForward()).toBe(false)
    expect(h.controller.resolvedHistoryEntries().current).toBeUndefined()
    expect(activeSignal.aborted).toBe(true)
    expect(h.controller.isAutoAckDeferred(a)).toBe(false)
    expect(vi.getTimerCount()).toBe(0)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_BACK_MENU_ID, false)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_FORWARD_MENU_ID, false)

    vi.advanceTimersByTime(5000)
    expect(loadNavigationHistory('bt-1')).toBeNull()

    h.dispose()
  })

  it('clears entries, aborts in-flight signals, cancels timers, and disables macOS Go menu on onAccountDataDeleted', async () => {
    const { h, a, activeSignal } = setupActiveTrailForTeardown()

    const deletion = deleteAccountData(storageAccountId()!)

    expect(h.controller.canGoBack()).toBe(false)
    expect(h.controller.canGoForward()).toBe(false)
    expect(h.controller.resolvedHistoryEntries().current).toBeUndefined()
    expect(activeSignal.aborted).toBe(true)
    expect(h.controller.isAutoAckDeferred(a)).toBe(false)
    expect(vi.getTimerCount()).toBe(0)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_BACK_MENU_ID, false)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_FORWARD_MENU_ID, false)

    vi.advanceTimersByTime(5000)
    expect(loadNavigationHistory('bt-1')).toBeNull()

    vi.useRealTimers()
    await deletion
    h.dispose()
  })

  it('preserves semantic file lineRange and fragment anchors when captureDeparting records viewerPosition', async () => {
    const fileTab = {
      ...makeTab('file-1', TabType.FILE),
      filePath: '/repo/sample.ts',
    } as unknown as FileTab
    const otherTab = makeTab('agent-1', TabType.AGENT)
    const captureSurfaceSubLocation = vi.fn(() => ({
      kind: 'file' as const,
      filePath: '/repo/sample.ts',
      viewerPosition: { outer: { top: 420, left: 0 } },
    }))
    const restoreSurfaceSubLocation = vi.fn()
    const h = createHarness({
      surfaces: {
        captureSubLocation: captureSurfaceSubLocation,
        restoreSubLocation: restoreSurfaceSubLocation,
      },
    })
    h.addTab(fileTab)
    h.addTab(otherTab)

    h.setDisplayedItem({ kind: 'crdt', tab: otherTab })
    h.controller.withArrivalSubLocation(fileTab, {
      kind: 'file',
      filePath: fileTab.filePath,
      lineRange: { startLine: 32, endLine: 35 },
      fragment: 'L32-L35',
    }, () => {
      h.setDisplayedItem({ kind: 'crdt', tab: fileTab })
    })

    // Departing the file tab records scroll position while retaining lineRange and fragment.
    h.controller.captureDeparting()
    h.setDisplayedItem({ kind: 'crdt', tab: otherTab })

    expect(h.controller.backDestination()?.detail).toBe('Lines 32\u201335')
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(restoreSurfaceSubLocation).toHaveBeenCalledWith(
      fileTab,
      expect.objectContaining({
        kind: 'file',
        filePath: '/repo/sample.ts',
        lineRange: { startLine: 32, endLine: 35 },
        fragment: 'L32-L35',
        viewerPosition: { outer: { top: 420, left: 0 } },
      }),
      expect.any(AbortSignal),
    )

    // Allow the async restore to commit so currentEntry is fileTab, then depart with a different filePath:
    // stale lineRange/fragment from '/repo/sample.ts' must NOT be carried over onto '/repo/other.ts'.
    await Promise.resolve()
    await Promise.resolve()
    captureSurfaceSubLocation.mockReturnValueOnce({
      kind: 'file' as const,
      filePath: '/repo/other.ts',
      viewerPosition: { outer: { top: 50, left: 0 } },
    })
    h.controller.captureDeparting()
    h.setDisplayedItem({ kind: 'crdt', tab: otherTab })
    expect(h.controller.backDestination()?.detail).toBeUndefined()

    h.dispose()
  })

  it('rewrites retired agent tabs via replaceTabId and falls back to locateReplacement during async restore', async () => {
    let resolveLocate!: (id: string | undefined) => void
    const locateReplacement = vi.fn((_retiredId: string, _signal: AbortSignal) =>
      new Promise<string | undefined>((resolve) => {
        resolveLocate = resolve
      }),
    )
    const h = createHarness({ actions: { locateReplacement } })
    const retired = makeTab('agent-old', TabType.AGENT, 'ws-arch')
    const successor = makeTab('agent-new', TabType.AGENT, 'ws-1')
    const other = makeTab('term-1', TabType.TERMINAL, 'ws-1')
    h.addTab(retired)
    h.addTab(other)

    h.setDisplayedItem({ kind: 'crdt', tab: retired })
    h.setDisplayedItem({ kind: 'crdt', tab: other })

    // Live replacement via replaceTabId updates history seamlessly without losing Back.
    h.addTab(successor)
    h.controller.replaceTabId('agent-old', 'agent-new', 'ws-1', 'w-1')
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(h.revealTab).toHaveBeenLastCalledWith(successor, { focusPrompt: false })

    // Async fallback: archived agent retired while offline -> loadWorkspaceOfTab misses -> locateReplacement finds live successor.
    const retired2 = makeTab('agent-old-2', TabType.AGENT, 'ws-arch-2')
    const successor2 = makeTab('agent-new-2', TabType.AGENT, 'ws-1')
    h.addTab(retired2)
    h.setDisplayedItem({ kind: 'crdt', tab: retired2 })
    h.setDisplayedItem({ kind: 'crdt', tab: other })
    h.removeTab(retired2)
    h.setArchivedIds(new Set(['ws-arch-2']))
    h.addTab(successor2)

    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(h.loadWorkspaceOfTab).toHaveBeenCalledWith('agent-old-2')
    expect(locateReplacement).toHaveBeenCalledWith('agent-old-2', expect.any(AbortSignal))

    resolveLocate('agent-new-2')
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    expect(h.revealTab).toHaveBeenLastCalledWith(successor2, { focusPrompt: false })

    // Stale traversal abort during locateReplacement must not reveal or commit.
    const retired3 = makeTab('agent-old-3', TabType.AGENT, 'ws-arch-3')
    const successor3 = makeTab('agent-new-3', TabType.AGENT, 'ws-1')
    h.addTab(retired3)
    h.setDisplayedItem({ kind: 'crdt', tab: retired3 })
    h.setDisplayedItem({ kind: 'crdt', tab: other })
    h.removeTab(retired3)
    h.setArchivedIds(new Set(['ws-arch-3']))
    h.addTab(successor3)
    h.revealTab.mockClear()

    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    h.setDisplayedItem({ kind: 'crdt', tab: successor })
    resolveLocate('agent-new-3')
    await Promise.resolve()
    await Promise.resolve()
    expect(h.revealTab).not.toHaveBeenCalledWith(successor3, expect.anything())

    // Archived successor: locateReplacement returns a successor that requires loadWorkspaceOfTab before reveal.
    const retired4 = makeTab('agent-old-4', TabType.AGENT, 'ws-arch-4')
    const archivedSuccessor = makeTab('agent-arch-succ', TabType.AGENT, 'ws-arch-5')
    h.addTab(retired4)
    h.setDisplayedItem({ kind: 'crdt', tab: retired4 })
    h.setDisplayedItem({ kind: 'crdt', tab: other })
    h.removeTab(retired4)
    h.setArchivedIds(new Set(['ws-arch-4', 'ws-arch-5']))
    h.loadWorkspaceOfTab.mockImplementation(async (id: string) => {
      if (id === 'agent-arch-succ')
        h.addTab(archivedSuccessor)
    })

    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    resolveLocate('agent-arch-succ')
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    expect(h.loadWorkspaceOfTab).toHaveBeenCalledWith('agent-arch-succ')
    expect(h.revealTab).toHaveBeenLastCalledWith(archivedSuccessor, { focusPrompt: false })

    // No replacement found: locateReplacement resolves undefined -> prunes retired entry and advances to earlier reachable tab.
    const retired5 = makeTab('agent-old-5', TabType.AGENT, 'ws-arch-6')
    h.addTab(retired5)
    h.setDisplayedItem({ kind: 'crdt', tab: successor })
    h.setDisplayedItem({ kind: 'crdt', tab: retired5 })
    h.setDisplayedItem({ kind: 'crdt', tab: other })
    h.removeTab(retired5)
    h.setArchivedIds(new Set(['ws-arch-6']))
    h.loadWorkspaceOfTab.mockResolvedValue(undefined)

    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    resolveLocate(undefined)
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    expect(h.revealTab).toHaveBeenLastCalledWith(successor, { focusPrompt: false })

    h.dispose()
  })

  it('disables Back/Forward, menu sync, and popover while OverviewOverlay blocks navigation and preserves departing sub-location on Overview jump', async () => {
    const [overviewOpen, setOverviewOpen] = createSignal(false)
    let scrollTop = 240
    const captureSurfaceSubLocation = vi.fn(() => ({
      kind: 'file' as const,
      filePath: '/repo/app.ts',
      viewerPosition: { outer: { top: scrollTop, left: 0 } },
    }))
    const restoreSurfaceSubLocation = vi.fn()
    const h = createHarness({
      state: {
        isNavigationBlocked: overviewOpen,
      },
      surfaces: {
        captureSubLocation: captureSurfaceSubLocation,
        restoreSubLocation: restoreSurfaceSubLocation,
      },
    })
    const fileTab = makeTab('file-1', TabType.FILE, 'ws-1')
    const agentTab = makeTab('agent-2', TabType.AGENT, 'ws-2')
    h.addTab(fileTab)
    h.addTab(agentTab)

    h.setDisplayedItem({ kind: 'crdt', tab: fileTab })
    h.setDisplayedItem({ kind: 'crdt', tab: agentTab })
    expect(h.controller.canGoBack()).toBe(true)

    // Opening Overview disables navigation controls, macOS Go menu items (skipping unchanged directions), and blocks all step triggers.
    h.syncMenuItemEnabled.mockClear()
    setOverviewOpen(true)
    expect(h.controller.canGoBack()).toBe(false)
    expect(h.controller.canGoForward()).toBe(false)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledExactlyOnceWith(GO_BACK_MENU_ID, false)

    h.revealTab.mockClear()
    expect(h.controller.goBack('keyboard')).toBe(false)
    expect(h.controller.goBack('titlebar')).toBe(false)
    expect(h.controller.goBack('menu')).toBe(false)
    expect(h.controller.goBack('palette')).toBe(false)
    const backVisitId = h.controller.resolvedHistoryEntries().back[0]!.visitId
    expect(h.controller.jumpToVisit(backVisitId, 'popover')).toBe(false)
    const prevPopoverSignal = h.controller.openHistoryPopoverSignal()
    h.controller.requestOpenHistoryPopover()
    expect(h.controller.openHistoryPopoverSignal()).toBe(prevPopoverSignal)
    expect(h.revealTab).not.toHaveBeenCalled()

    // Closing Overview restores canGoBack and macOS Go menu enabled state.
    h.syncMenuItemEnabled.mockClear()
    setOverviewOpen(false)
    expect(h.controller.canGoBack()).toBe(true)
    expect(h.syncMenuItemEnabled).toHaveBeenCalledWith(GO_BACK_MENU_ID, true)

    // Return to fileTab, scroll to 640, open Overview, and simulate Overview "Jump to Tab"
    // (captureDeparting -> close Overview -> switch tab): Back restores fileTab at scroll 640.
    expect(h.controller.goBack('titlebar')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    scrollTop = 640
    setOverviewOpen(true)
    h.controller.captureDeparting()
    setOverviewOpen(false)
    h.setDisplayedItem({ kind: 'crdt', tab: agentTab })

    restoreSurfaceSubLocation.mockClear()
    expect(h.controller.goBack('titlebar')).toBe(true)
    expect(restoreSurfaceSubLocation).toHaveBeenCalledWith(
      fileTab,
      expect.objectContaining({
        kind: 'file',
        viewerPosition: { outer: { top: 640, left: 0 } },
      }),
      expect.any(AbortSignal),
    )

    h.dispose()
  })

  it('captures departing chat scroll on same-tab draft comment jumps and dismisses the mobile drafts overlay on history traversal', async () => {
    const mobileOverlay = createMobileOverlayState()
    const restoreSurfaceSubLocation = vi.fn(async () => {})
    let chatPos: { kind: 'anchor', seq: string, offsetWithinRow: number } = {
      kind: 'anchor',
      seq: '10',
      offsetWithinRow: 12,
    }
    const captureSurfaceSubLocation = vi.fn((tab: Tab) => (
      tab.type === TabType.AGENT
        ? { kind: 'chat' as const, position: chatPos }
        : undefined
    ))
    const h = createHarness({
      actions: {
        onBeforeReveal: () => mobileOverlay.closeAll(),
      },
      surfaces: {
        captureSubLocation: captureSurfaceSubLocation,
        restoreSubLocation: restoreSurfaceSubLocation,
      },
    })

    const agent = makeTab('agent-1', TabType.AGENT, 'ws-1')
    const draft = makeDraft('draft-1', 'ws-1', 'tile-1', false)
    h.addTab(agent)
    h.addDraft(draft)

    // Visit agent at seq 10, then perform a same-tab chatMessage draft comment jump to seq 42.
    h.setDisplayedItem({ kind: 'crdt', tab: agent })
    h.controller.captureDeparting()
    h.controller.recordSubLocationJump(agent, {
      kind: 'chat',
      position: { kind: 'message', seq: '42', messageId: 'msg-42' },
    }, 'visit')
    chatPos = { kind: 'anchor', seq: '42', offsetWithinRow: 0 }

    // Open mobile Drafts overlay, then step Back: overlay dismisses to 'none' and chat seeks back to departing seq 10.
    mobileOverlay.openDrafts()
    expect(mobileOverlay.overlay()).toBe('drafts')
    expect(h.controller.goBack('mobile')).toBe(true)
    expect(mobileOverlay.overlay()).toBe('none')
    expect(restoreSurfaceSubLocation).toHaveBeenLastCalledWith(
      agent,
      { kind: 'chat', position: { kind: 'anchor', seq: '10', offsetWithinRow: 12 } },
      expect.any(AbortSignal),
    )
    await Promise.resolve()
    await Promise.resolve()
    chatPos = { kind: 'anchor', seq: '10', offsetWithinRow: 12 }

    // Forward returns to jumped message seq 42.
    expect(h.controller.goForward('mobile')).toBe(true)
    expect(restoreSurfaceSubLocation).toHaveBeenLastCalledWith(
      agent,
      { kind: 'chat', position: { kind: 'anchor', seq: '42', offsetWithinRow: 0 } },
      expect.any(AbortSignal),
    )
    await Promise.resolve()
    await Promise.resolve()

    // Restoring a same-workspace draft target while mobile Drafts overlay is open also dismisses it to 'none'.
    h.setDisplayedItem({ kind: 'draft', draft })
    h.setDisplayedItem({ kind: 'crdt', tab: agent })
    mobileOverlay.openDrafts()
    expect(mobileOverlay.overlay()).toBe('drafts')
    expect(h.controller.goBack('mobile')).toBe(true)
    expect(mobileOverlay.overlay()).toBe('none')
    expect(h.selectDraft).toHaveBeenCalledWith('draft-1')

    h.dispose()
  })

  it('hydrates persisted history before appending a startup /?tab=<id> deep link without recording transient default tabs', () => {
    // Seed persisted session history for browserTabId 'bt-deeplink': [tabA, tabB] at tabB.
    saveNavigationHistory({
      version: 1,
      browserTabId: 'bt-deeplink',
      committedIndex: 1,
      entries: [
        {
          visitId: 'v-1',
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'tab-a', workerId: 'w-1', workspaceHintId: 'ws-1' },
          recordedAt: 1000,
        },
        {
          visitId: 'v-2',
          target: { kind: 'tab', tabType: TabType.TERMINAL, tabId: 'tab-b', workerId: 'w-1', workspaceHintId: 'ws-1' },
          recordedAt: 2000,
        },
      ],
    })

    // Case 1: Deep link is pending while bootstrap mounts a transient default tab (tabX), then resolves to tabD.
    const [deepLinkPending, setDeepLinkPending] = createSignal(true)
    const h1 = createHarness({ state: { isDeepLinkPending: deepLinkPending } })
    h1.setIsBootstrapped(false)
    const tabA = makeTab('tab-a', TabType.AGENT, 'ws-1')
    const tabB = makeTab('tab-b', TabType.TERMINAL, 'ws-1')
    const tabX = makeTab('tab-x', TabType.AGENT, 'ws-1')
    const tabD = makeTab('tab-d', TabType.AGENT, 'ws-2')
    h1.addTab(tabA)
    h1.addTab(tabB)
    h1.addTab(tabX)
    h1.addTab(tabD)

    // Bootstrap completes with transient tabX visible while deep link is still resolving.
    h1.setBrowserTabId('bt-deeplink')
    h1.setDisplayedItem({ kind: 'crdt', tab: tabX })
    h1.setIsBootstrapped(true)

    // Persisted history hydrated ([tabA, tabB]) and transient tabX was NOT pushed onto the trail.
    expect(h1.controller.resolvedHistoryEntries().current?.tab?.id).toBe('tab-b')
    expect(h1.controller.backDestination()?.tab?.id).toBe('tab-a')

    // Deep link resolves to tabD and clears the pending param atomically.
    h1.setDisplayedItem({ kind: 'crdt', tab: tabD })
    setDeepLinkPending(false)

    // tabD appends cleanly on top of restored [tabA, tabB]; Back returns directly to tabB (not transient tabX).
    expect(h1.controller.resolvedHistoryEntries().current?.tab?.id).toBe('tab-d')
    expect(h1.controller.backDestination()?.tab?.id).toBe('tab-b')
    expect(h1.controller.goBack('titlebar')).toBe(true)
    expect(h1.revealTab).toHaveBeenLastCalledWith(tabB, { focusPrompt: false })
    h1.dispose()

    // Case 2: Deep link resolves synchronously BEFORE browserTabId finishes resolving.
    saveNavigationHistory({
      version: 1,
      browserTabId: 'bt-deeplink-sync',
      committedIndex: 1,
      entries: [
        {
          visitId: 'v-1',
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'tab-a', workerId: 'w-1', workspaceHintId: 'ws-1' },
          recordedAt: 1000,
        },
        {
          visitId: 'v-2',
          target: { kind: 'tab', tabType: TabType.TERMINAL, tabId: 'tab-b', workerId: 'w-1', workspaceHintId: 'ws-1' },
          recordedAt: 2000,
        },
      ],
    })
    const h2 = createHarness({ state: { isDeepLinkPending: () => false } })
    h2.setBrowserTabId('')
    h2.addTab(tabA)
    h2.addTab(tabB)
    h2.addTab(tabD)
    // Deep link already revealed tabD before browserTabId hydrated.
    h2.setDisplayedItem({ kind: 'crdt', tab: tabD })
    h2.setBrowserTabId('bt-deeplink-sync')

    expect(h2.controller.resolvedHistoryEntries().current?.tab?.id).toBe('tab-d')
    expect(h2.controller.backDestination()?.tab?.id).toBe('tab-b')
    expect(h2.controller.goBack('titlebar')).toBe(true)
    expect(h2.revealTab).toHaveBeenLastCalledWith(tabB, { focusPrompt: false })
    h2.dispose()

    // Case 3: Exhausted deep link clears pending gate without changing displayed tab -> default tab records cleanly.
    saveNavigationHistory({
      version: 1,
      browserTabId: 'bt-deeplink-miss',
      committedIndex: 1,
      entries: [
        {
          visitId: 'v-1',
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'tab-a', workerId: 'w-1', workspaceHintId: 'ws-1' },
          recordedAt: 1000,
        },
        {
          visitId: 'v-2',
          target: { kind: 'tab', tabType: TabType.TERMINAL, tabId: 'tab-b', workerId: 'w-1', workspaceHintId: 'ws-1' },
          recordedAt: 2000,
        },
      ],
    })
    const [missPending, setMissPending] = createSignal(true)
    const h3 = createHarness({ state: { isDeepLinkPending: missPending } })
    h3.setIsBootstrapped(false)
    h3.addTab(tabA)
    h3.addTab(tabB)
    h3.addTab(tabX)
    h3.setBrowserTabId('bt-deeplink-miss')
    h3.setDisplayedItem({ kind: 'crdt', tab: tabX })
    h3.setIsBootstrapped(true)
    expect(h3.controller.resolvedHistoryEntries().current?.tab?.id).toBe('tab-b')

    setMissPending(false)
    expect(h3.controller.resolvedHistoryEntries().current?.tab?.id).toBe('tab-x')
    expect(h3.controller.backDestination()?.tab?.id).toBe('tab-b')
    h3.dispose()
  })

  it('handles live failover fallback, post-account-switch persistence, mouse hover scoping, modifier release during await, unfocused chat jump capture, paneFocusRaf guard, chat cycling non-settling, draft tile highlight, restore echo, and cross-tab chat dedup', async () => {
    // 1. SCAN-2: retired live-workspace Agent tab still reaches locateReplacement on Back.
    const locateReplacement = vi.fn(async () => 'agent-live-succ')
    const h2 = createHarness({ actions: { locateReplacement } })
    const liveRetired = makeTab('agent-live-old', TabType.AGENT, 'ws-1')
    const liveSucc = makeTab('agent-live-succ', TabType.AGENT, 'ws-1')
    const liveOther = makeTab('term-live', TabType.TERMINAL, 'ws-1')
    h2.addTab(liveRetired)
    h2.addTab(liveOther)
    h2.setDisplayedItem({ kind: 'crdt', tab: liveRetired })
    h2.setDisplayedItem({ kind: 'crdt', tab: liveOther })
    h2.removeTab(liveRetired)
    h2.addTab(liveSucc)
    expect(h2.controller.goBack('keyboard')).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    expect(locateReplacement).toHaveBeenCalledWith('agent-live-old', expect.any(AbortSignal))
    expect(h2.revealTab).toHaveBeenLastCalledWith(liveSucc, { focusPrompt: false })
    h2.dispose()

    // 2. SCAN-11: persistence resumes after onStorageAccountChange on same-tab sub-location jump without a tab switch.
    const h11 = createHarness()
    const tab11 = makeTab('agent-11', TabType.AGENT, 'ws-1')
    h11.addTab(tab11)
    h11.setDisplayedItem({ kind: 'crdt', tab: tab11 })
    setStorageAccountForTests('user-b')
    h11.controller.recordSubLocationJump(tab11, {
      kind: 'chat',
      position: { kind: 'anchor', seq: '5', offsetWithinRow: 0 },
    }, 'visit')
    vi.advanceTimersByTime(500)
    expect(loadNavigationHistory('bt-1')?.entries).toHaveLength(1)
    h11.dispose()

    // 3. SCAN-12: mouse Back over non-Browser tile must not fall back to getFocusedBrowser.
    const paneStep = vi.fn((): BrowserHistoryStepOutcome => 'stepped')
    const fakePane = { tryStepHistory: paneStep } as unknown as FocusedBrowserPane
    const h12 = createHarness({
      overrides: {
        getFocusedBrowser: () => fakePane,
        getBrowserPaneForTarget: () => undefined,
      },
    })
    const t12a = makeTab('a12', TabType.AGENT, 'ws-1')
    const t12b = makeTab('b12', TabType.AGENT, 'ws-1')
    h12.addTab(t12a)
    h12.addTab(t12b)
    h12.setDisplayedItem({ kind: 'crdt', tab: t12a })
    h12.setDisplayedItem({ kind: 'crdt', tab: t12b })
    const nonBrowserEl = document.createElement('div')
    const mouseEv = new MouseEvent('mouseup', { button: 3 })
    Object.defineProperty(mouseEv, 'target', { value: nonBrowserEl })
    expect(h12.controller.goBack('mouse', mouseEv)).toBe(true)
    expect(paneStep).not.toHaveBeenCalled()
    expect(h12.revealTab).toHaveBeenLastCalledWith(t12a, { focusPrompt: false })
    h12.dispose()

    // 4. TRAPS-1: releasing Alt during async loadWorkspaceOfTab does not strand keepsFocusElsewhere.
    const archTab = makeTab('arch-t1', TabType.AGENT, 'ws-arch')
    const liveT1 = makeTab('live-t1', TabType.AGENT, 'ws-1')
    let resolveArch!: () => void
    const hT1 = createHarness({
      stores: {
        archivedWorkspaces: {
          archivedIds: () => new Set(['ws-arch']),
          layout: () => undefined as never,
          loadWorkspace: vi.fn(async () => {}),
          loadWorkspaceOfTab: vi.fn(() => new Promise<string | undefined>((r) => {
            resolveArch = () => {
              hT1.addTab(archTab)
              r('ws-arch')
            }
          })),
        },
      },
    })
    hT1.addTab(archTab)
    hT1.addTab(liveT1)
    hT1.setDisplayedItem({ kind: 'crdt', tab: archTab })
    hT1.setDisplayedItem({ kind: 'crdt', tab: liveT1 })
    hT1.removeTab(archTab)
    const keyEv = new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true })
    expect(hT1.controller.goBack('keyboard', keyEv)).toBe(true)
    // User releases Alt BEFORE loadWorkspaceOfTab resolves.
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', altKey: false }))
    resolveArch()
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    expect(keepsFocusElsewhere(archTab.id)).toBe(false)
    hT1.dispose()

    // 5. WRAPPERS-2: unfocused split chat jump captures departing file tab before arriving.
    const fileW2 = makeTab('file-w2', TabType.FILE, 'ws-1', 'tile-1')
    const agentW2 = makeTab('agent-w2', TabType.AGENT, 'ws-1', 'tile-2')
    const captureW2 = vi.fn((tab: Tab) => (
      tab.id === 'file-w2'
        ? { kind: 'file' as const, filePath: '/repo/a.ts', viewerPosition: { outer: { top: 300, left: 0 } } }
        : undefined
    ))
    const restoreW2 = vi.fn()
    const hW2 = createHarness({
      surfaces: {
        captureSubLocation: captureW2,
        restoreSubLocation: restoreW2,
      },
    })
    hW2.addTab(fileW2)
    hW2.addTab(agentW2)
    hW2.setDisplayedItem({ kind: 'crdt', tab: fileW2 })
    hW2.controller.chatOriginBridge.onChatJumpCommitted(
      'agent-w2',
      { atBottom: true, hasMoreNewer: false },
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm5', seq: 5n, offsetWithinRow: 0 } },
      'visit',
    )
    expect(hW2.controller.goBack('titlebar')).toBe(true)
    expect(restoreW2).toHaveBeenLastCalledWith(
      fileW2,
      expect.objectContaining({ kind: 'file', viewerPosition: { outer: { top: 300, left: 0 } } }),
      expect.any(AbortSignal),
    )
    hW2.dispose()

    // 6. HANDOFF-11: chat.nextPrompt command does not prematurely settle provisional cycle entry.
    registerCommand({ id: 'chat.nextPrompt', title: 'Next Prompt', handler: () => {} })
    const h11cmd = createHarness()
    const agentCmd = makeTab('agent-cmd', TabType.AGENT, 'ws-1')
    h11cmd.addTab(agentCmd)
    h11cmd.setDisplayedItem({ kind: 'crdt', tab: agentCmd })
    h11cmd.controller.chatOriginBridge.onChatJumpCommitted(
      'agent-cmd',
      { atBottom: true, hasMoreNewer: false },
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm5', seq: 5n, offsetWithinRow: 0 } },
      'cycle',
    )
    void executeCommand('chat.nextPrompt')
    h11cmd.controller.chatOriginBridge.onChatJumpCommitted(
      'agent-cmd',
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm5', seq: 5n, offsetWithinRow: 0 } },
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm10', seq: 10n, offsetWithinRow: 0 } },
      'cycle',
    )
    // Coalesced: back destination stays at origin (tail), not intermediate m5.
    expect(h11cmd.controller.backDestination()?.entry.subLocation).toEqual({
      kind: 'chat',
      position: { kind: 'tail' },
    })
    expect(
      h11cmd.controller.resolvedHistoryEntries().back.filter(item => item.tab?.id === 'agent-cmd'),
    ).toHaveLength(1)
    h11cmd.dispose()

    // 7. SCAN-1: highlights split tile only when the draft itself is visible on another tile.
    const hDraft = createHarness()
    const draft1 = makeDraft('draft-vis', 'ws-1', 'tile-2', false)
    const tab1 = makeTab('tab-tile-1', TabType.AGENT, 'ws-1', 'tile-1')
    hDraft.addDraft(draft1)
    hDraft.addTab(tab1)
    hDraft.setDisplayedItem({ kind: 'draft', draft: draft1 })
    hDraft.setDisplayedItem({ kind: 'crdt', tab: tab1 })
    hDraft.setFocusedTileId('tile-1')
    // Draft is NOT visible -> no highlight.
    expect(hDraft.controller.goBack('titlebar')).toBe(true)
    expect(hDraft.controller.highlightedTileId()).toBeNull()
    // Draft IS visible on tile-2 while tile-1 is focused -> highlight fires.
    hDraft.setFocusedTileId('tile-1')
    hDraft.setDisplayedItem({ kind: 'crdt', tab: tab1 })
    hDraft.visibleDraftIds.add('draft-vis')
    expect(hDraft.controller.goBack('titlebar')).toBe(true)
    expect(hDraft.controller.highlightedTileId()).toBe('tile-2')
    hDraft.dispose()

    // 8. SCAN-5 + SCAN-13: sync abortActiveTraversal lets departing capture run, while matching restore echo is ignored.
    let resolveEcho!: () => void
    const echoSignals: AbortSignal[] = []
    const hEcho = createHarness({
      surfaces: {
        restoreSubLocation: vi.fn((_tab, _sub, sig) => {
          echoSignals.push(sig)
          return new Promise<void>(r => (resolveEcho = r))
        }),
      },
    })
    const fEcho = makeFileTab('file-echo', '/repo/echo.ts', 'ws-1')
    const aEcho = makeTab('agent-echo', TabType.AGENT, 'ws-1')
    hEcho.addTab(fEcho)
    hEcho.addTab(aEcho)
    hEcho.setDisplayedItem({ kind: 'crdt', tab: fEcho })
    const echoSub = { kind: 'file' as const, filePath: '/repo/echo.ts', lineRange: { startLine: 10, endLine: 10 } }
    hEcho.controller.recordSubLocationJump(fEcho, echoSub, 'visit')
    hEcho.setDisplayedItem({ kind: 'crdt', tab: aEcho })
    expect(hEcho.controller.goBack('titlebar')).toBe(true)
    expect(echoSignals).toHaveLength(1)
    // Matching echo during in-flight restore does NOT abort the traversal.
    hEcho.controller.recordSubLocationJump(fEcho, echoSub, 'visit')
    expect(echoSignals[0]!.aborted).toBe(false)
    resolveEcho()
    await Promise.resolve()
    await Promise.resolve()
    hEcho.dispose()

    // 9. SCAN-9 + ALTITUDE-5: scoped withArrivalSubLocation records a single cross-tab entry,
    // clears on unconsumed reveal, and recordSubLocationJump({ skipDepartingCapture: true })
    // preserves pre-jump scroll captured before an async same-tab jump.
    const h9 = createHarness()
    const file9 = makeTab('file-9', TabType.FILE, 'ws-1')
    const agent9 = makeTab('agent-9', TabType.AGENT, 'ws-1')
    h9.addTab(file9)
    h9.addTab(agent9)
    h9.setDisplayedItem({ kind: 'crdt', tab: file9 })
    h9.controller.captureDeparting()
    h9.controller.withArrivalSubLocation(agent9, {
      kind: 'chat',
      position: { kind: 'message', seq: '42', messageId: 'm-42' },
    }, () => {
      h9.setDisplayedItem({ kind: 'crdt', tab: agent9 })
    })
    // Subsequent chat landing callback at seq 42 must not overwrite with old scroll or push a second entry.
    h9.controller.chatOriginBridge.onChatJumpCommitted(
      'agent-9',
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm-1', seq: 1n, offsetWithinRow: 0 } },
      { atBottom: false, hasMoreNewer: false, anchor: { id: 'm-42', seq: 42n, offsetWithinRow: 0 } },
      'visit',
    )
    expect(h9.controller.resolvedHistoryEntries().back.filter(item => item.kind === 'tab')).toHaveLength(1)
    expect(h9.controller.backDestination()?.tab?.id).toBe('file-9')

    // Same-tab async jump: captureDeparting before scroll + skipDepartingCapture after scroll keeps pre-jump position.
    let liveSeq = '10'
    const hSame = createHarness({
      surfaces: {
        captureSubLocation: () => ({ kind: 'chat', position: { kind: 'anchor', seq: liveSeq, offsetWithinRow: 0 } }),
      },
    })
    const agentSame = makeTab('agent-same', TabType.AGENT, 'ws-1')
    hSame.addTab(agentSame)
    hSame.setDisplayedItem({ kind: 'crdt', tab: agentSame })
    hSame.controller.captureDeparting()
    // Simulate async jump scrolling viewport to seq 88 before recording destination.
    liveSeq = '88'
    hSame.controller.recordSubLocationJump(
      agentSame,
      { kind: 'chat', position: { kind: 'message', seq: '88', messageId: 'm-88' } },
      'visit',
      { skipDepartingCapture: true },
    )
    expect(hSame.controller.goBack('titlebar')).toBe(true)
    expect(hSame.restoreSurfaceSubLocation).toHaveBeenLastCalledWith(
      agentSame,
      {
        kind: 'chat',
        position: { kind: 'anchor', seq: '10', offsetWithinRow: 0 },
      },
      expect.any(AbortSignal),
    )
    hSame.dispose()

    // Unconsumed withArrivalSubLocation cleans up on exit without leaking to a later unrelated reveal.
    h9.controller.withArrivalSubLocation(file9, {
      kind: 'file',
      filePath: '/repo/leaked.ts',
      lineRange: { startLine: 99, endLine: 99 },
    }, () => {
      // Reveal declined; file9 never became displayed.
    })
    h9.setDisplayedItem({ kind: 'crdt', tab: file9 })
    expect(h9.controller.resolvedHistoryEntries().current?.entry.subLocation).toBeUndefined()
    h9.dispose()

    // 10. WRAPPERS-3: deferred paneFocusRaf skips focusing if another tab or overlay took over on the same frame.
    const rafCallbacks: FrameRequestCallback[] = []
    const origRaf = globalThis.requestAnimationFrame
    const origCancelRaf = globalThis.cancelAnimationFrame
    globalThis.requestAnimationFrame = vi.fn((cb: FrameRequestCallback) => {
      rafCallbacks.push(cb)
      return rafCallbacks.length
    })
    globalThis.cancelAnimationFrame = vi.fn()
    try {
      const [blocked, setBlocked] = createSignal(false)
      const hRaf = createHarness({ state: { isNavigationBlocked: blocked } })
      const browserTab = makeTab('browser-1', TabType.BROWSER, 'ws-1')
      const agentTab = makeTab('agent-raf', TabType.AGENT, 'ws-1')
      hRaf.addTab(browserTab)
      hRaf.addTab(agentTab)
      hRaf.setDisplayedItem({ kind: 'crdt', tab: browserTab })
      hRaf.setDisplayedItem({ kind: 'crdt', tab: agentTab })
      expect(hRaf.controller.goBack('titlebar')).toBe(true)
      expect(hRaf.focusTabPane).toHaveBeenCalledTimes(1)
      // Opening Overview or switching away before rAF runs prevents the second focusTabPane call.
      setBlocked(true)
      for (const cb of rafCallbacks)
        cb(0)
      expect(hRaf.focusTabPane).toHaveBeenCalledTimes(1)
      hRaf.dispose()
    }
    finally {
      globalThis.requestAnimationFrame = origRaf
      globalThis.cancelAnimationFrame = origCancelRaf
    }
  })

  it('coalesces F4/Shift+F4 search stepping via cycle cause, keeps search step commands non-settling, and gates/dismisses mobile Search', async () => {
    const { registerCommand, executeCommand, resetCommands } = await import('~/lib/shortcuts/commands')
    const { createSearchStore } = await import('~/stores/search.store')
    resetCommands()
    const searchStore = createSearchStore({ debounceMs: 0 })
    const h = createHarness({
      state: {
        isNavigationBlocked: () => searchStore.mobileOpen(),
      },
      actions: {
        onBeforeReveal: () => {
          searchStore.closeMobile()
        },
      },
    })
    try {
      const originTab = makeTab('agent-origin', TabType.AGENT, 'ws-1')
      const hitFile1 = makeTab('file-hit-1', TabType.FILE, 'ws-1')
      const hitFile2 = makeTab('file-hit-2', TabType.FILE, 'ws-1')
      h.addTab(originTab)
      h.addTab(hitFile1)
      h.addTab(hitFile2)
      h.setDisplayedItem({ kind: 'crdt', tab: originTab })

      registerCommand({ id: 'app.searchNextResult', title: 'Next Search Result', handler: () => {} })
      registerCommand({ id: 'app.searchPreviousResult', title: 'Previous Search Result', handler: () => {} })

      // Step 1 (F4): cycle to hitFile1:10.
      h.controller.withCause('cycle', () => {
        h.controller.withArrivalSubLocation(hitFile1, {
          kind: 'file',
          filePath: '/repo/a.ts',
          lineRange: { startLine: 10, endLine: 10 },
        }, () => {
          h.setDisplayedItem({ kind: 'crdt', tab: hitFile1 })
        })
      })
      // Executing app.searchNextResult / app.searchPreviousResult must NOT settle the provisional entry.
      executeCommand('app.searchNextResult')
      executeCommand('app.searchPreviousResult')

      // Step 2 (F4): cycle to hitFile2:42 replaces the provisional entry rather than flooding Back.
      h.controller.withCause('cycle', () => {
        h.controller.withArrivalSubLocation(hitFile2, {
          kind: 'file',
          filePath: '/repo/b.ts',
          lineRange: { startLine: 42, endLine: 42 },
        }, () => {
          h.setDisplayedItem({ kind: 'crdt', tab: hitFile2 })
        })
      })
      // Step 3 (F4): cycle to another line in the same file also coalesces.
      h.controller.withCause('cycle', () => {
        h.controller.withArrivalSubLocation(hitFile2, {
          kind: 'file',
          filePath: '/repo/b.ts',
          lineRange: { startLine: 90, endLine: 90 },
        }, () => {
          h.setDisplayedItem({ kind: 'crdt', tab: hitFile2 })
        })
      })

      // Opening mobile Search blocks Back/Forward underneath it.
      searchStore.openMobile('retryDelay')
      expect(h.controller.isNavigationBlocked()).toBe(true)
      expect(h.controller.goBack('keyboard')).toBe(false)

      // Closing mobile Search unblocks Back, and a single Back returns directly to originTab (all 3 F4 steps coalesced into 1 entry).
      const backBeforeReturn = h.controller.resolvedHistoryEntries().back
      expect(backBeforeReturn[0]?.entry.target).toEqual(expect.objectContaining({ kind: 'tab', tabId: originTab.id }))
      expect(backBeforeReturn.some(item => item.entry.target.kind === 'tab' && item.entry.target.tabId === hitFile1.id)).toBe(false)
      searchStore.closeMobile()
      expect(h.controller.goBack('keyboard')).toBe(true)
      expect(h.revealTab).toHaveBeenLastCalledWith(originTab, expect.anything())

      // Forward returns directly to the coalesced final search hit (hitFile2:90) and onBeforeReveal dismisses mobile Search.
      expect(h.controller.resolvedHistoryEntries().forward).toHaveLength(1)
      expect(h.controller.resolvedHistoryEntries().forward[0]?.entry.subLocation).toEqual({
        kind: 'file',
        filePath: '/repo/b.ts',
        lineRange: { startLine: 90, endLine: 90 },
      })
      expect(h.controller.goForward('keyboard')).toBe(true)
      expect(searchStore.mobileOpen()).toBe(false)
    }
    finally {
      resetCommands()
      h.dispose()
    }
  })
})
