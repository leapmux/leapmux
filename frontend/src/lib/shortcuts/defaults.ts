import type { Keybinding } from './types'

// Always-on shortcuts that work outside a workspace (launcher, auth/setup).
// Bound by useCoreShortcuts at the App root.
export const CORE_KEYBINDINGS: readonly Keybinding[] = [
  { key: '$mod+Alt+i', command: 'app.openWebInspector', when: 'isDesktop' },
  { key: 'F12', command: 'app.openWebInspector', when: 'isDesktop' },
  { key: '$mod+-', command: 'app.zoomOutWebview', when: 'isDesktop' },
  { key: '$mod+NumpadSubtract', command: 'app.zoomOutWebview', when: 'isDesktop' },
  { key: '$mod+=', command: 'app.zoomInWebview', when: 'isDesktop' },
  { key: '$mod+NumpadAdd', command: 'app.zoomInWebview', when: 'isDesktop' },
  { key: '$mod+0', command: 'app.resetWebviewZoom', when: 'isDesktop' },
  { key: '$mod+Numpad0', command: 'app.resetWebviewZoom', when: 'isDesktop' },
  { key: '$mod+q', command: 'app.quit', when: 'isDesktop' },
]

// A custom binding needs a platform-neutral condition when its command
// has no default key or uses different keys across platforms or contexts.
export const COMMAND_DEFAULT_WHEN: Readonly<Record<string, string>> = {
  'app.togglePinTab': '!dialogOpen',
  'app.toggleFloatingTab': '!dialogOpen',
  'app.nextAttentionTab': '!dialogOpen',
  'app.goBack': '!dialogOpen',
  'app.goForward': '!dialogOpen',
  'app.showNavigationHistory': '!dialogOpen',
  'chat.sendMessage': 'chatInputFocused',
}

const pickerWhen = '(activeTabType == "agent" || draftTabActive) && !terminalFocused && !browserFocused && !dialogOpen'

// Workspace-scoped shortcuts. Bound by useShortcuts inside AppShell.
export const WORKSPACE_KEYBINDINGS: readonly Keybinding[] = [
  // The first matching workspace binding wins. Handle the palette
  // before the focused editor, terminal or Browser tab takes the key.
  { key: '$mod+k', command: 'app.commandPalette', when: '!dialogOpen' },

  // --- App-level ---
  { key: '$mod+n', command: 'app.newAgent', when: '!dialogOpen' },
  { key: '$mod+t', command: 'app.newTerminal', when: '!dialogOpen' },
  { key: '$mod+w', command: 'app.closeActiveTab', when: '!dialogOpen' },
  { key: '$mod+Shift+t', command: 'app.reopenClosedTab', when: '!dialogOpen' },
  { key: '$mod+Shift+n', command: 'app.reopenClosedTab', when: '!dialogOpen' },
  { key: '$mod+Shift+b', command: 'app.configureBrowserTab', when: '!dialogOpen' },
  { key: '$mod+Shift+o', command: 'app.toggleOverview', when: '!dialogOpen && !browserFocused' },
  { key: '$mod+Shift+f', command: 'terminal.find', when: 'terminalFocused && platform != "mac" && !dialogOpen' },
  { key: '$mod+Shift+u', command: 'app.configureComputerTab', when: '!dialogOpen' },
  { key: '$mod+Shift+f', command: 'app.toggleLauncherFullView', when: 'launcherExpandable && !dialogOpen' },
  { key: '$mod+Shift+f', command: 'app.openGlobalSearch', when: '!launcherExpandable && !dialogOpen && !browserFocused && (!terminalFocused || platform == "mac")' },
  { key: '$mod+f', command: 'app.findInPane', when: '(!terminalFocused || platform == "mac") && !browserFocused && !dialogOpen' },
  { key: 'F4', command: 'app.searchNextResult', when: '!dialogOpen && !terminalFocused && !browserFocused' },
  { key: 'Shift+F4', command: 'app.searchPreviousResult', when: '!dialogOpen && !terminalFocused && !browserFocused' },
  { key: '$mod+Alt+n', command: 'app.newWorkspace', when: '!dialogOpen' },
  { key: '$mod+u', command: 'app.openUsage', when: '!dialogOpen && (!terminalFocused || platform == "mac")' },
  // Refresh New Tab precedes Refresh Directory Tree because `resolve` picks
  // the first matching binding: on a New Tab draft, `$mod+r` / `F5` refreshes
  // the launcher's workers, providers, selected catalog, Git info, shells, and
  // directory tree together. On Linux and Windows, `$mod+r` is `Ctrl+R`, so
  // `!terminalFocused` lets it reach shell reverse-history search; on macOS,
  // `$mod+r` is `Cmd+R`, so keeping it active prevents browser page reloads.
  { key: '$mod+r', command: 'app.refreshNewTab', when: 'draftTabActive && !dialogOpen && (!terminalFocused || platform == "mac") && !browserFocused' },
  { key: 'F5', command: 'app.refreshNewTab', when: 'draftTabActive && !dialogOpen && !terminalFocused && !browserFocused' },
  { key: '$mod+r', command: 'app.refreshDirectoryTree', when: '(!terminalFocused || platform == "mac") && !browserFocused' },
  { key: 'F5', command: 'app.refreshDirectoryTree', when: '!terminalFocused && !browserFocused' },
  { key: '$mod+Shift+h', command: 'app.toggleHiddenFiles', when: '!browserFocused' },

  // Tab switching by index
  { key: '$mod+1', command: 'app.switchToTab1' },
  { key: '$mod+2', command: 'app.switchToTab2' },
  { key: '$mod+3', command: 'app.switchToTab3' },
  { key: '$mod+4', command: 'app.switchToTab4' },
  { key: '$mod+5', command: 'app.switchToTab5' },
  { key: '$mod+6', command: 'app.switchToTab6' },
  { key: '$mod+7', command: 'app.switchToTab7' },
  { key: '$mod+8', command: 'app.switchToTab8' },
  { key: '$mod+9', command: 'app.switchToTab9' },
  // Not on macOS, where Option with a digit types a character, such as ¡ or ™.
  { key: 'Alt+1', command: 'app.switchToTab1', when: 'platform != "mac"' },
  { key: 'Alt+2', command: 'app.switchToTab2', when: 'platform != "mac"' },
  { key: 'Alt+3', command: 'app.switchToTab3', when: 'platform != "mac"' },
  { key: 'Alt+4', command: 'app.switchToTab4', when: 'platform != "mac"' },
  { key: 'Alt+5', command: 'app.switchToTab5', when: 'platform != "mac"' },
  { key: 'Alt+6', command: 'app.switchToTab6', when: 'platform != "mac"' },
  { key: 'Alt+7', command: 'app.switchToTab7', when: 'platform != "mac"' },
  { key: 'Alt+8', command: 'app.switchToTab8', when: 'platform != "mac"' },
  { key: 'Alt+9', command: 'app.switchToTab9', when: 'platform != "mac"' },

  // Tab navigation
  { key: '$mod+Shift+BracketLeft', command: 'app.previousTab' },
  { key: '$mod+Shift+BracketRight', command: 'app.nextTab' },
  { key: '$mod+PageUp', command: 'app.previousTab' },
  { key: '$mod+PageDown', command: 'app.nextTab' },
  { key: 'Control+Shift+Tab', command: 'app.previousTab', when: 'isDesktop' },
  { key: 'Control+Tab', command: 'app.nextTab', when: 'isDesktop' },
  // Leave Ctrl+J (line feed) to the focused shell. Command+J has no
  // such conflict on macOS.
  { key: '$mod+j', command: 'app.nextAttentionTab', when: '!dialogOpen && (!terminalFocused || platform == "mac")' },
  { key: 'Control+Shift+j', command: 'app.nextAttentionTab', when: '!dialogOpen && terminalFocused && platform != "mac"' },

  // Global navigation history
  // User overrides inherit `!dialogOpen` from `COMMAND_DEFAULT_WHEN`.
  // Never restrict on canGoBack/canGoForward: an unresolved chord would skip
  // preventDefault() and let the host browser leave `/`.
  { key: '$mod+BracketLeft', command: 'app.goBack', when: 'platform == "mac" && !dialogOpen' },
  { key: '$mod+ArrowLeft', command: 'app.goBack', when: 'platform == "mac" && !inputFocused && !editorFocused && !terminalFocused && !dialogOpen' },
  { key: 'Control+Minus', command: 'app.goBack', when: 'platform == "mac" && !terminalFocused && !dialogOpen' },
  { key: 'Alt+ArrowLeft', command: 'app.goBack', when: 'platform != "mac" && !terminalFocused && !dialogOpen && !completionPickerOpen' },
  { key: 'BrowserBack', command: 'app.goBack', when: '!dialogOpen && !isFirefoxWeb' },
  { key: '$mod+BracketRight', command: 'app.goForward', when: 'platform == "mac" && !dialogOpen' },
  { key: '$mod+ArrowRight', command: 'app.goForward', when: 'platform == "mac" && !inputFocused && !editorFocused && !terminalFocused && !dialogOpen' },
  { key: 'Control+Shift+Minus', command: 'app.goForward', when: 'platform == "mac" && !terminalFocused && !dialogOpen' },
  { key: 'Alt+ArrowRight', command: 'app.goForward', when: 'platform != "mac" && !terminalFocused && !dialogOpen && !completionPickerOpen' },
  { key: 'BrowserForward', command: 'app.goForward', when: '!dialogOpen && !isFirefoxWeb' },

  // Page scrolling
  { key: 'Alt+PageUp', command: 'app.scrollActiveTabPageUp', when: '!dialogOpen' },
  { key: 'Alt+PageDown', command: 'app.scrollActiveTabPageDown', when: '!dialogOpen' },

  // Chat landmark navigation
  { key: '$mod+Alt+ArrowUp', command: 'chat.previousPrompt', when: 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen' },
  { key: '$mod+Alt+ArrowDown', command: 'chat.nextPrompt', when: 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen' },
  { key: '$mod+Alt+Shift+ArrowUp', command: 'chat.previousAttention', when: 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen' },
  { key: '$mod+Alt+Shift+ArrowDown', command: 'chat.nextAttention', when: 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen' },
  { key: '$mod+Alt+e', command: 'chat.nextError', when: 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen' },
  { key: '$mod+o', command: 'chat.toggleOutline', when: 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen' },
  { key: '$mod+Alt+b', command: 'chat.navigateBack', when: 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen' },

  // Layout
  { key: '$mod+Backslash', command: 'app.splitTileHorizontal' },
  { key: '$mod+Shift+Backslash', command: 'app.splitTileVertical' },
  { key: '$mod+Alt+BracketLeft', command: 'app.toggleLeftSidebar' },
  { key: '$mod+Alt+BracketRight', command: 'app.toggleRightSidebar' },

  // Preferences
  { key: '$mod+Comma', command: 'app.openPreferences' },

  // Escape is reserved and no binding may claim it -- see `RESERVED_KEYS` in
  // ~/lib/shortcuts/keybindings.ts, which drops a user override for it too.
  // Every binding here dispatches from a capture-phase listener on `window`,
  // which is the first handler on the path, so an Escape binding preempts each
  // inner layer that closes on Escape by itself: an open `DropdownMenu`, the
  // Preferences search box, an inline rename. One press then dismissed two
  // layers at once. The platform routes a close request to the innermost open
  // layer instead, and `Dialog` acts on the request it receives.

  // On macOS the palette uses Command, so Ctrl+K still reaches the shell.
  { key: 'Control+Shift+k', command: 'terminal.sendCtrlK', when: 'terminalFocused && platform != "mac" && !dialogOpen' },

  // Terminal cursor navigation (macOS)
  { key: '$mod+ArrowLeft', command: 'terminal.lineStart', when: 'terminalFocused && platform == "mac"' },
  { key: '$mod+ArrowRight', command: 'terminal.lineEnd', when: 'terminalFocused && platform == "mac"' },
  { key: 'Alt+ArrowLeft', command: 'terminal.wordLeft', when: 'terminalFocused && platform == "mac"' },
  { key: 'Alt+ArrowRight', command: 'terminal.wordRight', when: 'terminalFocused && platform == "mac"' },

  // Browser tab and Computer tab: the chord starts or stops the picker of the
  // pane that holds focus (Select element, or Point & Ask). Both bindings come
  // BEFORE the Desktop binding of the same chord, because `resolve` takes the
  // first binding whose `when` holds: in the pane of a Browser or Computer tab
  // the chord picks, and everywhere else it still opens the external app.
  { key: '$mod+Shift+e', command: 'browser.selectElement', when: 'browserPaneFocused && !dialogOpen' },
  { key: '$mod+Shift+e', command: 'computer.selectElement', when: 'computerPaneFocused && !dialogOpen' },

  // Desktop-only
  { key: '$mod+Shift+e', command: 'app.openInExternalApp', when: '!dialogOpen && isDesktop' },

  // Chat input
  { key: '$mod+Shift+Period', command: 'chat.insertEmoji', when: pickerWhen },
  { key: '$mod+Alt+Period', command: 'chat.insertUnicode', when: pickerWhen },
  //
  // On an empty composer this chord steers or preempts the first queued input
  // that offers it, and resumes a paused queue in the same press (see
  // `AdvanceAgentInputQueue` and `advanceFocusedInputQueue`).
  //
  // Every conjunct earns its place. `activeTabType` scopes the action to an
  // agent tab without demanding that focus be in the composer -- the user may be
  // reading the transcript. `chatInputEmpty` is what LEAVES the chord to
  // ProseMirror whenever the composer holds something: `activateBindings` calls
  // preventDefault only for a binding that resolves, so a false `when` is the
  // one thing that lets Send keep working. `!terminalFocused` matters because a
  // quake terminal lives INSIDE an agent tab, and without it the chord typed
  // into that shell would act on the queue instead of reaching the PTY.
  // `!browserFocused` does the same for a Browser tab: while its pane holds
  // focus, the chord goes to the page.
  { key: '$mod+Enter', command: 'chat.advanceInputQueue', when: 'activeTabType == "agent" && chatInputEmpty && !terminalFocused && !browserFocused && !dialogOpen' },

  // `chat.sendMessage` keeps no physical default chord (Enter and Cmd+Enter in
  // the composer already send), and declares its default `chatInputFocused`
  // clause in `COMMAND_DEFAULT_WHEN` so a user rebinding never swallows the
  // chord in terminals or other surfaces.

  // Quake terminal. `Ctrl` and not `$mod`, on every platform, and that is the
  // one place in this table where the difference is deliberate: macOS reserves
  // Command+` for "switch between the windows of the app you're using", so the
  // chord never reaches the page there. VS Code binds its own terminal to
  // Ctrl+` for the same reason. On Windows and Linux `$mod` IS Ctrl, so this
  // is the chord a quake console has everywhere.
  //
  // `grave` is the key under Esc, spelled by INTENT rather than by character:
  // that keycap is `^` on a German layout, `²` on French and `º` on Spanish,
  // and the browsers disagree about its `event.code` on a macOS ISO keyboard.
  // See PHYSICAL_KEY_ALIASES in `./keybindings` for what it expands to.
  //
  // NO `activeTabType` conjunct, deliberately. A quake terminal belongs to a
  // working DIRECTORY, and every tab kind carries one -- so the chord works
  // over a terminal tab, a file viewer and an image viewer as well as over an
  // agent tab, and over a terminal tab it reaches the SAME shell the agent tab
  // beside it shows. Scoping this to `agent` was a restatement of an addressing
  // rule that no longer exists. `focusedQuakeTarget` is the one place that
  // still declines: a tab with no worker or no working directory has no panel.
  { key: 'Control+grave', command: 'terminal.toggleQuake', when: '!dialogOpen' },
]
