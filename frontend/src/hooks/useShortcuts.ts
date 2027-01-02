import type { Accessor } from 'solid-js'
import type { StepTarget } from '~/components/chat/timeline/chatNavigator'
import type { NewTabTarget } from '~/components/shell/AppShellDialogs'
import type { Launcher } from '~/components/shell/useLauncher'
import type { useTabOperations } from '~/components/shell/useTabOperations'
import type { StartWorkspaceArgs } from '~/components/shell/useWorkspaceCreation'
import type { UserKeybindingOverride } from '~/lib/shortcuts/types'
import type { StripItem } from '~/stores/draftStrip'
import type { createLayoutStore, SplitOrientation } from '~/stores/layout.store'
import type { NavigationCause, NavigationTriggerSource } from '~/stores/navigationHistory.types'
import type { QuakeKey } from '~/stores/quakeTerminal.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { createEffect, onCleanup } from 'solid-js'
import { newAutomation } from '~/components/automation/automationShell'
import { openMemory } from '~/components/memory/memoryShell'
import { focusTabBarAfterClose } from '~/components/shell/tileLifecycle'
import { closePreferences, isPreferencesTopmostDialog, openPreferences } from '~/components/shell/UserMenuState'
import { TAB_TYPE_WIRE_TOKEN } from '~/generated/contracts/tab-types'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { dispatchHostHistoryStep } from '~/hooks/historyHostGuard'
import { launchExternalApp, loadExternalApps, resolvePreferredExternalApp } from '~/lib/externalApps'
import { refreshDialogFileTree, refreshFileTree, toggleHiddenFiles } from '~/lib/fileTreeOps'
import { PICKER_COMMANDS, registerCommand } from '~/lib/shortcuts/commands'
import { getContext, registerLazyContext, setContext, unregisterLazyContext } from '~/lib/shortcuts/context'
import { createModifierDoubleTap } from '~/lib/shortcuts/doubleTapShift'
import { activateBindings, bindingsSuspended, slotKeybindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { syncMacMenuAccelerator } from '~/lib/shortcuts/tauriAccelerator'
import { isTypingContext } from '~/lib/textInputBehavior'
import { NO_WORKSPACE_TILE_ID } from '~/stores/draftTabs.store'
import { getEditorRef } from '~/stores/editorRef.store'
import { BROWSER_PANE_ATTRIBUTE, getFocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import { getActiveChatPanel, getFocusedChatPanel } from '~/stores/focusedChatPanel.store'
import { COMPUTER_PANE_ATTRIBUTE, getFocusedComputerPane } from '~/stores/focusedComputerPane.store'
import { quakeKeyForTab } from '~/stores/quakeTerminal.store'
import { tabKey } from '~/stores/tab.helpers'

export interface UseShortcutsProps {
  view: Pick<TabView, 'forTile' | 'forWorkspace'>
  selection: Pick<TabSelectionStore, 'activeKeyForTile' | 'activeKeyForWorkspace'>
  getActiveWorkspaceId: () => string | null
  layoutStore: Pick<ReturnType<typeof createLayoutStore>, 'focusedTileId'>
  tabOps: Pick<ReturnType<typeof useTabOperations>, 'handleTabClose' | 'handleTabSelect' | 'handleTogglePin'>

  launcher?: Launcher
  onToggleOverview?: () => void
  onReopenClosedTab?: () => void | Promise<boolean>
  onOpenUsageTab?: () => void | Promise<boolean>
  onOpenSideChatsTab?: () => void | Promise<boolean>
  openAgentDraft: (target: NewTabTarget) => void
  openTerminalDraft: (target: NewTabTarget) => void
  openBrowserDraft: (target: NewTabTarget) => void
  openComputerDraft: (target: NewTabTarget) => void
  startWorkspace: (args?: StartWorkspaceArgs) => void
  hasActiveWorkspace: Accessor<boolean>
  toggleFloatingTab: () => void
  toggleLeftSidebar: () => void
  toggleRightSidebar: () => void
  onLocateActiveTab?: () => void
  onNextAttentionTab?: () => void
  onOpenCommandPalette?: () => void
  navigationHistory?: {
    goBack: (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent) => boolean
    goForward: (source: NavigationTriggerSource, event?: KeyboardEvent | MouseEvent) => boolean
    requestOpenHistoryPopover: () => void
    withCause: <T>(cause: NavigationCause, fn: () => T) => T
    isNavigationBlocked?: () => boolean
  } | undefined
  onOpenGlobalSearch?: () => void
  onFindInPane?: () => boolean | void
  onSearchNextResult?: () => void
  onSearchPreviousResult?: () => void
  /** Whether two quick taps of Shift open the command palette. */
  doubleTapShift?: Accessor<boolean>
  activeTabType: Accessor<TabType | null>
  resolveFocusedTab: () => Tab | null
  /**
   * Whether the active workspace is archived, for the close shortcut's own
   * guard. The BUTTONS ask `canCloseTab`; without this the keyboard would be
   * the one surface that still closes a tab the buttons refuse.
   */
  isActiveWorkspaceArchived: () => boolean
  splitFocusedTile: (direction: SplitOrientation) => void
  advanceFocusedInputQueue: () => Promise<void>
  scrollFocusedTabPage: (direction: -1 | 1) => void
  stepFocusedChat: (target: StepTarget, direction: -1 | 1) => void
  toggleFocusedChatOutline: () => void
  backFocusedChat: () => void
  writeToFocusedTerminal: (data: string) => void
  /** Directory the local Desktop launcher may open for the active tab. */
  getLocalActiveWorkingDir: () => string | undefined
  customKeybindings: Accessor<UserKeybindingOverride[]>
  /** The pinned external application, read from the REACTIVE preference. */
  preferredExternalAppId: Accessor<string | undefined>
  /**
   * Persist the preferred external application through the REACTIVE
   * preference. The open-in-external-app shortcut can fall back to another
   * application when the pinned one is gone, and that fallback must reach the
   * application menu and the settings row — a raw storage write leaves both
   * showing the old pin for the life of the page.
   */
  setPreferredExternalAppId: (id: string | undefined) => void
  /**
   * Show, hide, or flip the quake terminal panel of the focused tab's working
   * directory.
   *
   * `open` and `toggle` take the TAB, because a cold open needs its workspace
   * for the archived refusal; `close` needs only the key, and is the one of the
   * three that can act on a directory whose tabs this client cannot see.
   */
  quakePanel: {
    open: (tab: Tab) => void
    close: (key: QuakeKey) => void
    toggle: (tab: Tab) => void
  }
}

/**
 * The token the keybinding context keys a tab kind by. GENERATED from
 * contracts/tab-types.json, so it is the same string the tab strip publishes and
 * the CLI accepts. UNSPECIFIED maps to '', which no binding matches.
 */
const TAB_TYPE_LABELS: Partial<Record<TabType, string>> = TAB_TYPE_WIRE_TOKEN

// FFI contract: must match SHOW_PREFERENCES_MENU_ID in desktop/rust/src/main.rs.
const SHOW_PREFERENCES_MENU_ID = 'show-preferences'

/**
 * Root keyboard shortcut hook. Call once in AppShell.
 *
 * Registers all commands, sets up context tracking, and binds keys via tinykeys.
 */
export function useShortcuts(props: UseShortcutsProps): void {
  const {
    view,
    selection,
    getActiveWorkspaceId,
    layoutStore,
    tabOps,
    openAgentDraft,
    openTerminalDraft,
    openBrowserDraft,
    openComputerDraft,
    startWorkspace,
    hasActiveWorkspace,
    toggleFloatingTab,
    toggleLeftSidebar,
    toggleRightSidebar,
    activeTabType,
    resolveFocusedTab,
    splitFocusedTile,
    advanceFocusedInputQueue,
    scrollFocusedTabPage,
    stepFocusedChat,
    toggleFocusedChatOutline,
    backFocusedChat,
    writeToFocusedTerminal,
    customKeybindings,
  } = props

  const cleanups: (() => void)[] = []

  function cmd(id: string, title: string, handler: () => boolean | void | Promise<void>, category?: string) {
    cleanups.push(registerCommand({
      id,
      title,
      handler,
      ...(category !== undefined
        ? { category }
        : {}),
    }))
  }

  const displayedItem = () => {
    const tileId = layoutStore.focusedTileId()
    if (!tileId)
      return undefined
    const tabs = view.forTile(tileId)
    const activeKey = selection.activeKeyForTile(tileId)
    const tab = tabs.find(tab => tabKey(tab) === activeKey)
    return props.launcher?.drafts.displayedItem(tileId, tab, tabs)
      ?? (tab
        ? { kind: 'crdt' as const, tab }
        : undefined)
  }
  const currentDraft = () => {
    const item = displayedItem()
    return item?.kind === 'draft'
      ? item.draft
      : undefined
  }
  const activeDraftIncludingImplicit = () => {
    if (!hasActiveWorkspace()) {
      const drafts = props.launcher?.drafts
      return drafts?.selected(NO_WORKSPACE_TILE_ID)
        ?? drafts?.all().find(d => d.tileId === NO_WORKSPACE_TILE_ID && d.implicit && !d.hidden)
    }
    const explicit = currentDraft()
    if (explicit)
      return explicit
    const tileId = layoutStore.focusedTileId()
    if (!tileId || !props.launcher)
      return undefined
    const tabs = view.forTile(tileId)
    if (tabs.length > 0 || displayedItem() !== undefined)
      return undefined
    const drafts = props.launcher.drafts
    return drafts.all().find(d => drafts.effectiveTileId(d) === tileId && d.implicit && !d.hidden)
  }
  const switchWelcomeMode = (mode: 'agent' | 'terminal' | 'browser' | 'computer') => {
    if (props.launcher)
      props.launcher.changeMode(props.launcher.welcomeDraft(), mode)
  }
  const openOrSwitchDraft = (
    mode: 'agent' | 'terminal' | 'browser' | 'computer',
    openDraft: (target: NewTabTarget) => void,
  ) => {
    if (!hasActiveWorkspace()) {
      switchWelcomeMode(mode)
      return
    }
    const draft = activeDraftIncludingImplicit()
    if (draft)
      props.launcher?.changeMode(draft, mode)
    else
      openDraft({})
  }
  cmd('app.newAgent', 'New Agent', () => openOrSwitchDraft('agent', openAgentDraft), 'App')
  cmd('app.newTerminal', 'New Terminal', () => openOrSwitchDraft('terminal', openTerminalDraft), 'App')
  cmd('app.configureBrowserTab', 'Configure Browser Tab', () => openOrSwitchDraft('browser', openBrowserDraft), 'App')
  cmd('app.toggleOverview', 'Toggle Overview', () => props.onToggleOverview?.(), 'View')
  cmd('app.configureComputerTab', 'Configure Computer Tab', () => {
    if (openComputerDraft)
      openOrSwitchDraft('computer', openComputerDraft)
  }, 'App')
  cmd('app.toggleLauncherFullView', 'Toggle Launcher Full View', () => {
    const draft = activeDraftIncludingImplicit()
    if (!draft || !props.launcher)
      return
    if (props.launcher.isExpanded(draft.id))
      props.launcher.collapse(draft.id)
    else if (props.launcher.canExpand(draft))
      props.launcher.expand(draft.id)
  }, 'View')
  cmd('terminal.find', 'Find in Terminal', () => props.onFindInPane?.() ?? false, 'Search')
  cmd('app.openGlobalSearch', 'Search Everywhere…', () => {
    props.onOpenGlobalSearch?.()
  }, 'Search')
  cmd('app.findInPane', 'Find in Active Pane', () => props.onFindInPane?.() ?? false, 'Search')
  cmd('app.searchNextResult', 'Next Search Result', () => {
    props.onSearchNextResult?.()
  }, 'Search')
  cmd('app.searchPreviousResult', 'Previous Search Result', () => {
    props.onSearchPreviousResult?.()
  }, 'Search')
  cmd('app.newWorkspace', 'New Workspace', () => startWorkspace(), 'App')
  cmd('app.newAutomation', 'New Automation…', () => newAutomation(), 'App')
  // These open the launcher with a scratch folder. Nothing starts before the user submits.
  cmd('app.newScratchAgent', 'New Scratch Agent', () => startWorkspace({ mode: 'agent', scratch: true }), 'App')
  cmd('app.newScratchTerminal', 'New Scratch Terminal', () => startWorkspace({ mode: 'terminal', scratch: true }), 'App')
  cmd('app.openUsage', 'Open Usage', () => {
    void props.onOpenUsageTab?.()
  }, 'App')
  cmd('app.openSideChats', 'Open Side Chats', () => {
    void props.onOpenSideChatsTab?.()
  }, 'App')
  cmd('app.refreshNewTab', 'Refresh New Tab', () => {
    const draft = activeDraftIncludingImplicit()
    if (draft)
      void props.launcher?.refresh(draft.id)
    refreshFileTree()
  }, 'App')
  cmd('app.refreshDirectoryTree', 'Refresh Directory Tree', () => {
    if (getContext('dialogOpen'))
      refreshDialogFileTree()
    else
      refreshFileTree()
  }, 'Files')
  cmd('app.toggleHiddenFiles', 'Toggle Hidden Files', () => toggleHiddenFiles(), 'Files')
  cmd('app.toggleFloatingTab', 'Toggle Floating Tab', toggleFloatingTab, 'Tab')
  cmd('app.togglePinTab', 'Toggle Pin Tab', () => {
    if (currentDraft())
      return
    const tab = resolveFocusedTab()
    if (!tab || props.isActiveWorkspaceArchived())
      return
    tabOps.handleTogglePin(tab)
  }, 'Tab')
  cmd('app.closeActiveTab', 'Close Active Tab', () => {
    if (isPreferencesTopmostDialog()) {
      closePreferences()
      return
    }
    const draft = currentDraft()
    if (draft) {
      props.launcher?.close(draft)
      return
    }
    const tab = resolveFocusedTab()
    // An archived workspace keeps every tab that it held, and no surface shows a
    // Close there, so the shortcut closes nothing either. A pinned tab goes on to
    // `handleTabClose`, which refuses it with a toast that gives the reason.
    if (!tab || props.isActiveWorkspaceArchived())
      return
    void (async () => {
      if (await tabOps.handleTabClose(tab) && document.activeElement === document.body)
        focusTabBarAfterClose(layoutStore.focusedTileId())
    })()
  }, 'Tab')
  cmd('app.reopenClosedTab', 'Reopen Closed Tab', () => {
    void props.onReopenClosedTab?.()
  }, 'Tab')
  cmd('app.toggleLeftSidebar', 'Toggle Left Sidebar', toggleLeftSidebar, 'Layout')
  cmd('app.toggleRightSidebar', 'Toggle Right Sidebar', toggleRightSidebar, 'Layout')
  cmd('app.locateActiveTab', 'Locate Active Tab', () => props.onLocateActiveTab?.(), 'Tab')
  cmd('app.nextAttentionTab', 'Jump to Next Tab Needing Attention', () => props.onNextAttentionTab?.(), 'Tab')
  if (props.navigationHistory) {
    const navHistory = props.navigationHistory
    const menuGuardCallbacks = {
      onBack: () => { navHistory.goBack('menu') },
      onForward: () => { navHistory.goForward('menu') },
      onClosePreferences: closePreferences,
      isPreferencesTopmost: isPreferencesTopmostDialog,
      isNavigationBlocked: () => Boolean(navHistory.isNavigationBlocked?.()),
    }
    const navAvailableInPalette = () => !navHistory.isNavigationBlocked?.()
    const registerHistoryStepCommand = (dir: 'back' | 'forward', id: string, title: string) => {
      cleanups.push(registerCommand({
        id,
        title,
        category: 'Navigation',
        paletteAvailable: navAvailableInPalette,
        handler: (invocation) => {
          if (invocation?.source === 'menu') {
            dispatchHostHistoryStep(dir, undefined, menuGuardCallbacks)
            return
          }
          const step = dir === 'back' ? navHistory.goBack : navHistory.goForward
          if (invocation?.source === 'keyboard')
            step('keyboard', invocation.event)
          else
            step('palette')
        },
      }))
    }
    registerHistoryStepCommand('back', 'app.goBack', 'Go Back')
    registerHistoryStepCommand('forward', 'app.goForward', 'Go Forward')
    cleanups.push(registerCommand({
      id: 'app.showNavigationHistory',
      title: 'Show Navigation History\u2026',
      category: 'Navigation',
      paletteAvailable: navAvailableInPalette,
      handler: () => {
        navHistory.requestOpenHistoryPopover()
      },
    }))
  }
  cmd('app.commandPalette', 'Command Palette', () => props.onOpenCommandPalette?.(), 'App')
  createEffect(() => {
    if (props.doubleTapShift?.()) {
      onCleanup(createModifierDoubleTap(() => {
        // A page in a Browser tab keeps plain Shift presses.
        if (!bindingsSuspended() && !getContext('dialogOpen') && !getContext('browserFocused'))
          props.onOpenCommandPalette?.()
      }))
    }
  })
  function withFocusedTile(fn: (id: string) => void) {
    const id = layoutStore.focusedTileId()
    if (id)
      fn(id)
  }

  cmd('app.splitTileHorizontal', 'Split Tile Horizontally', () => withFocusedTile(() => splitFocusedTile('horizontal')), 'Layout')
  cmd('app.splitTileVertical', 'Split Tile Vertically', () => withFocusedTile(() => splitFocusedTile('vertical')), 'Layout')
  cmd('app.openMemory', 'Open Memory', () => openMemory(), 'App')
  cmd('app.openPreferences', 'Open Preferences', () => {
    openPreferences()
  }, 'App')

  cmd('app.openInExternalApp', 'Open in External App', async () => {
    const dir = props.getLocalActiveWorkingDir()
    if (!dir)
      return
    // Persist any fallback pick through the reactive preference, not
    // straight to storage: the application menu and the settings row both
    // read that signal, and a raw storage write leaves them showing the
    // previous application for the life of the page.
    const target = resolvePreferredExternalApp(
      await loadExternalApps(),
      props.preferredExternalAppId(),
      props.setPreferredExternalAppId,
    )
    if (!target)
      return
    // Through the shared launch, which owns the report of a refusal. This
    // command cannot hold `useExternalApps`, because it runs outside a
    // reactive owner, so the library function is what the two paths share.
    launchExternalApp(target.id, target.displayName, dir)
  }, 'App')

  function getVisibleTabs(): StripItem[] {
    const tile = layoutStore.focusedTileId()
    const tabs = tile
      ? view.forTile(tile)
      : view.forWorkspace(getActiveWorkspaceId() ?? '')
    if (tile && props.launcher)
      return props.launcher.drafts.stripForTile(tile, tabs)
    return tabs.map(tab => ({ kind: 'crdt', tab }))
  }

  function selectItem(target: StripItem | undefined, cause?: NavigationCause) {
    const run = () => {
      if (target?.kind === 'draft') {
        props.launcher?.drafts.selectDraft(target.draft.id)
      }
      else if (target) {
        tabOps.handleTabSelect(target.tab)
      }
    }
    if (cause && props.navigationHistory)
      props.navigationHistory.withCause(cause, run)
    else
      run()
  }

  for (let i = 1; i <= 9; i++)
    cmd(`app.switchToTab${i}`, `Switch to Tab ${i}`, () => selectItem(getVisibleTabs()[i - 1], 'cycle'), 'Tab')

  function navigateTab(direction: -1 | 1) {
    const tabs = getVisibleTabs()
    if (tabs.length < 2)
      return
    const displayed = displayedItem()
    const active = !layoutStore.focusedTileId()
      ? selection.activeKeyForWorkspace(getActiveWorkspaceId() ?? '')
      : displayed?.kind === 'crdt'
        ? tabKey(displayed.tab)
        : undefined
    const idx = tabs.findIndex(t => t.kind === 'draft'
      ? displayed?.kind === 'draft' && t.draft.id === displayed.draft.id
      : tabKey(t.tab) === active)
    const nextIdx = idx === -1
      ? (direction === 1
          ? 0
          : tabs.length - 1)
      : (idx + direction + tabs.length) % tabs.length
    selectItem(tabs[nextIdx], 'cycle')
  }

  cmd('app.previousTab', 'Previous Tab', () => navigateTab(-1), 'Tab')
  cmd('app.nextTab', 'Next Tab', () => navigateTab(1), 'Tab')
  const scrollActiveTabPage = (direction: -1 | 1) => {
    const tabType = activeTabType()
    if (tabType === TabType.AGENT || tabType === TabType.TERMINAL)
      scrollFocusedTabPage(direction)
  }
  cmd('app.scrollActiveTabPageUp', 'Scroll Active Tab Up One Page', () => scrollActiveTabPage(-1), 'View')
  cmd('app.scrollActiveTabPageDown', 'Scroll Active Tab Down One Page', () => scrollActiveTabPage(1), 'View')

  for (const { mode, id, title } of PICKER_COMMANDS) {
    cmd(id, title, () => {
      const draft = activeDraftIncludingImplicit()
      if (draft) {
        if (draft.mode === 'agent' && draft.phase === 'editing')
          props.launcher?.openCharacterPicker(draft.id, mode)
        return
      }
      const tab = resolveFocusedTab()
      if (tab?.type === TabType.AGENT)
        getEditorRef(tab.id)?.openCharacterPicker?.(mode)
    }, 'Chat')
  }

  cmd('chat.sendMessage', 'Send Message', () => {
    void getFocusedChatPanel()?.send()
  }, 'Chat')

  cmd('chat.previousPrompt', 'Go to Previous Prompt', () => {
    stepFocusedChat('prompt', -1)
  }, 'Chat')
  cmd('chat.nextPrompt', 'Go to Next Prompt', () => {
    stepFocusedChat('prompt', 1)
  }, 'Chat')
  cmd('chat.previousAttention', 'Go to Previous Landmark That Needs You', () => {
    stepFocusedChat('attention', -1)
  }, 'Chat')
  cmd('chat.nextAttention', 'Go to Next Landmark That Needs You', () => {
    stepFocusedChat('attention', 1)
  }, 'Chat')
  cmd('chat.nextError', 'Go to Next Error', () => {
    stepFocusedChat('error', 1)
  }, 'Chat')
  cmd('chat.toggleOutline', 'Toggle Chat Outline', () => {
    toggleFocusedChatOutline()
  }, 'Chat')
  cmd('chat.navigateBack', 'Go Back in Chat', () => {
    backFocusedChat()
  }, 'Chat')

  cmd('chat.advanceInputQueue', 'Resume Queue and Steer or Preempt', () => {
    // The capability checks live in `TileRenderer` and the Worker, not in the
    // `when` clause. `queuedInputDispatch`, `canSteer`, `canPreempt` and the
    // pause are per-agent, per-snapshot facts that move in the middle of a
    // turn, and the WORKER computes each one precisely so the browser never
    // re-derives the precondition.
    //
    // The tab guard stays although the default `when` already requires an
    // agent tab: a user override can replace that clause.
    if (resolveFocusedTab()?.type !== TabType.AGENT)
      return
    // RETURNED, not discarded: `executeCommand` attaches a catch to a returned
    // promise. `TileRenderer` guards archive/read-only/in-flight state, opens
    // login recovery when needed, and calls `AdvanceAgentInputQueue`.
    return advanceFocusedInputQueue()
  }, 'Chat')

  /**
   * The tab a quake command acts on, or null if there is not one.
   *
   * ANY tab type qualifies, and that is the invariant this function exists to
   * hold: a quake terminal belongs to a working DIRECTORY, and an agent tab, a
   * terminal tab, a file viewer and an image viewer all carry one. The old
   * `type === AGENT` narrowing here was a restatement of an addressing rule
   * that no longer exists, and it would now hide the panel from three tab kinds
   * whose directory has a perfectly good shell -- often the very shell the
   * agent tab beside them is already showing.
   *
   * The subagent refusal is gone with it: a subagent transcript inherits its
   * root's working directory, so its panel IS the root's panel, which is the
   * right answer rather than a special case.
   *
   * A tab with no worker or no working directory still has no panel, and
   * `quakeKeyForTab` is the one place that decides it.
   *
   * The archived-workspace refusal is deliberately NOT here. It belongs to the
   * OPENING direction alone and lives in the store, which is the one
   * implementation the keyboard and the Control CLI share -- see
   * `isWorkspaceMutatable` there. A refusal at this level also refused the
   * CLOSE half of the toggle, stranding a user whose workspace was archived
   * while the panel was up.
   */
  function focusedQuakeTarget(): { tab: Tab, key: QuakeKey } | null {
    const tab = resolveFocusedTab()
    if (!tab)
      return null
    const key = quakeKeyForTab(tab)
    return key === undefined
      ? null
      : { tab, key }
  }

  /**
   * Run one quake action on the focused tab, or nothing when there is not one.
   *
   * Hands the KEY to the action alongside the tab, because the close command
   * needs it and deriving it a second time there would guard a branch that
   * cannot be false -- the target exists only because the key was defined.
   */
  function withQuakeTarget(act: (target: { tab: Tab, key: QuakeKey }) => void): void {
    const target = focusedQuakeTarget()
    if (target)
      act(target)
  }

  // The pane that holds focus answers; the `browserPaneFocused` clause of the
  // default binding keeps the chord out of every other surface.
  cmd('browser.selectElement', 'Select Element', () => {
    getFocusedBrowserPane()?.toggleElementPicker()
  }, 'Browser')

  cmd('computer.selectElement', 'Point & Ask', () => {
    getFocusedComputerPane()?.toggleElementPicker()
  }, 'Computer')

  cmd('terminal.toggleQuake', 'Toggle Quake Terminal', () => withQuakeTarget(({ tab }) => props.quakePanel.toggle(tab)), 'Terminal')
  // Registered without a default chord, so Preferences lists them with proper
  // titles and a user can bind either one. A caller that wants a key that only
  // ever opens -- or only ever closes -- should not have to write a toggle.
  cmd('terminal.openQuake', 'Open Quake Terminal', () => withQuakeTarget(({ tab }) => props.quakePanel.open(tab)), 'Terminal')
  cmd('terminal.closeQuake', 'Close Quake Terminal', () => withQuakeTarget(({ key }) => props.quakePanel.close(key)), 'Terminal')

  cmd('terminal.sendCtrlK', 'Send Ctrl+K to Terminal', () => writeToFocusedTerminal('\x0B'), 'Terminal')

  // Terminal cursor navigation
  cmd('terminal.lineStart', 'Go to Line Start', () => writeToFocusedTerminal('\x01'), 'Terminal')
  cmd('terminal.lineEnd', 'Go to Line End', () => writeToFocusedTerminal('\x05'), 'Terminal')
  cmd('terminal.wordLeft', 'Go to Previous Word', () => writeToFocusedTerminal('\x1Bb'), 'Terminal')
  cmd('terminal.wordRight', 'Go to Next Word', () => writeToFocusedTerminal('\x1Bf'), 'Terminal')

  const isFocusInside = (selector: string) => () => !!document.activeElement?.closest(selector)

  // Global bindings run during capture. Let the focused editor handle
  // Alt+Left and Alt+Right when its picker offers both shortcuts.
  registerLazyContext('completionPickerOpen', () => {
    const field = document.activeElement
    if (!field?.matches('[role="combobox"][aria-expanded="true"]'))
      return false
    const listId = field.getAttribute('aria-controls')
    return !!listId && !!document.getElementById(listId)?.querySelector('[aria-keyshortcuts~="Alt+ArrowLeft"][aria-keyshortcuts~="Alt+ArrowRight"]')
  })
  registerLazyContext('inputFocused', isTypingContext)
  registerLazyContext('editorFocused', isFocusInside('.ProseMirror'))
  registerLazyContext('chatInputFocused', isFocusInside('[data-chat-input]'))

  // "The current agent tab's composer has nothing to submit."
  //
  // Deliberately does NOT consult focus: the steer action is about the current
  // TAB, so it works from the transcript and from the composer alike. The active
  // panel is the current agent tab's composer -- see the registry's header for
  // why exactly one can be mounted.
  //
  // The explicit `undefined` check is required. `!undefined?.hasPendingInput()`
  // evaluates TRUE, so a missing composer would read as an empty one and the
  // chord would be claimed where there is no chat at all.
  registerLazyContext('chatInputEmpty', () => {
    const panel = getActiveChatPanel()
    return panel !== undefined && !panel.hasPendingInput()
  })

  registerLazyContext('terminalFocused', isFocusInside('.xterm'))
  // A Browser tab's page takes its keys while the pane holds focus, as a
  // terminal does; see the `!browserFocused` clauses in the defaults.
  registerLazyContext('browserFocused', isFocusInside('[data-browser-viewport]'))
  // Anywhere in a Browser tab's pane: its toolbar, its banner, its page. While
  // an agent controls, the page takes no focus, and a press on it focuses
  // Take control in the banner, so the page alone would be too narrow.
  registerLazyContext('browserPaneFocused', isFocusInside(`[${BROWSER_PANE_ATTRIBUTE}]`))
  registerLazyContext('computerPaneFocused', isFocusInside(`[${COMPUTER_PANE_ATTRIBUTE}]`))

  registerLazyContext('dialogOpen', () => document.querySelector('dialog[open]') !== null)
  registerLazyContext('draftTabActive', () => activeDraftIncludingImplicit() !== undefined)
  registerLazyContext('launcherExpandable', () => {
    const draft = activeDraftIncludingImplicit()
    if (!draft || !props.launcher)
      return false
    return props.launcher.isExpanded(draft.id) || props.launcher.canExpand(draft)
  })
  createEffect(() => {
    const type = activeTabType()
    setContext('activeTabType', type !== null
      ? (TAB_TYPE_LABELS[type] ?? '')
      : undefined)
  })

  createEffect(() => {
    const merged = slotKeybindings('workspace', customKeybindings())
    activateBindings(merged, 'workspace')
    syncMacMenuAccelerator(SHOW_PREFERENCES_MENU_ID, 'app.openPreferences', merged)
  })

  onCleanup(() => {
    unbindAll('workspace')
    // Per-command cleanups; resetCommands() would delete the core commands too.
    for (const cleanup of cleanups)
      cleanup()
    unregisterLazyContext('dialogOpen')
    unregisterLazyContext('draftTabActive')
    unregisterLazyContext('launcherExpandable')
    unregisterLazyContext('completionPickerOpen')
    unregisterLazyContext('inputFocused')
    unregisterLazyContext('editorFocused')
    unregisterLazyContext('chatInputFocused')
    unregisterLazyContext('chatInputEmpty')
    unregisterLazyContext('terminalFocused')
    unregisterLazyContext('browserFocused')
    unregisterLazyContext('browserPaneFocused')
    unregisterLazyContext('computerPaneFocused')
  })
}
