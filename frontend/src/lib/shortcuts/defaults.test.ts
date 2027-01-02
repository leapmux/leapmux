import { describe, expect, it } from 'vitest'
import { canSatisfyWhen } from './context'
import { COMMAND_DEFAULT_WHEN, CORE_KEYBINDINGS, WORKSPACE_KEYBINDINGS } from './defaults'
import { mergeKeybindings } from './keybindings'

const ALL_DEFAULTS = [
  ...CORE_KEYBINDINGS,
  ...WORKSPACE_KEYBINDINGS,
]

describe('default keybindings', () => {
  it('leaves Escape unbound, so the innermost layer keeps it', () => {
    // The user's half of this rule is enforced, not tested: `RESERVED_KEYS` in
    // ~/lib/shortcuts/keybindings.ts drops an override that claims Escape.
    // These defaults pass through no such filter, so the rule needs a case.
    //
    // `activateBindings` dispatches from a capture-phase listener on `window`,
    // which runs before every handler on the propagation path. An Escape
    // binding therefore preempts each layer that dismisses itself on Escape --
    // an open `DropdownMenu`, the Preferences search box, an inline rename --
    // and one press dismissed the layer AND the dialog under it. The platform
    // aims a close request at the topmost layer instead; `Dialog` acts on the
    // request it receives.
    const escapeBindings = ALL_DEFAULTS.filter(b => b.key === 'Escape')
    expect(escapeBindings).toEqual([])
  })

  it.each([['$mod+Shift+Period', 'chat.insertEmoji'], ['$mod+Alt+Period', 'chat.insertUnicode']])('binds %s to %s for composers', (key, command) => {
    expect(ALL_DEFAULTS.filter(b => b.key === key)).toEqual([{
      key,
      command,
      when: '(activeTabType == "agent" || draftTabActive) && !terminalFocused && !browserFocused && !dialogOpen',
    }])
  })

  // The chord the composer's own Cmd+Enter also answers. The `when` is the whole
  // contract: `activateBindings` calls preventDefault ONLY for a binding that
  // resolves, so every conjunct here is what lets a keypress fall through to
  // ProseMirror while the composer holds something to send. Pinned whole rather
  // than by key, because dropping one conjunct would silently swallow messages.
  it('gives the queue chord $mod+Enter only while the composer is empty', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.key === '$mod+Enter')).toEqual([
      {
        key: '$mod+Enter',
        command: 'chat.advanceInputQueue',
        when: 'activeTabType == "agent" && chatInputEmpty && !terminalFocused && !browserFocused && !dialogOpen',
      },
    ])
  })

  // `Control` and not `$mod`: macOS reserves Command+` for its window cycler,
  // so the chord would never reach the page there.
  //
  // And no `activeTabType` conjunct, which is the part worth pinning: a quake
  // terminal belongs to a working DIRECTORY, and every tab kind carries one, so
  // the chord works over a terminal tab, a file viewer and an image viewer too.
  // Scoping it back to `agent` would take the panel away from three tab kinds
  // whose directory has a perfectly good shell.
  it('gives Control+grave to the quake terminal in every tab kind', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'terminal.toggleQuake')).toEqual([
      {
        key: 'Control+grave',
        command: 'terminal.toggleQuake',
        when: '!dialogOpen',
      },
    ])
  })

  // Enter and Cmd+Enter in the composer already send, so the command keeps no
  // physical default chord, and declares its default clause in
  // `COMMAND_DEFAULT_WHEN` so a user rebinding inherits `chatInputFocused`.
  it('leaves send message with no chord and keeps the clause a rebinding inherits in COMMAND_DEFAULT_WHEN', () => {
    expect(ALL_DEFAULTS.filter(b => b.command === 'chat.sendMessage')).toEqual([])
    expect(COMMAND_DEFAULT_WHEN['chat.sendMessage']).toBe('chatInputFocused')
  })

  it('registers app.togglePinTab unbound by default with !dialogOpen in COMMAND_DEFAULT_WHEN', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.togglePinTab')).toEqual([])
    expect(COMMAND_DEFAULT_WHEN['app.togglePinTab']).toBe('!dialogOpen')
  })

  it('gives keys to the new workspace, the next tab that needs attention, and the palette', () => {
    const commands = ['app.newWorkspace', 'app.nextAttentionTab', 'app.commandPalette']
    expect(commands.map(command => ALL_DEFAULTS.filter(b => b.command === command))).toEqual([
      [{ key: '$mod+Alt+n', command: 'app.newWorkspace', when: '!dialogOpen' }],
      [
        { key: '$mod+j', command: 'app.nextAttentionTab', when: '!dialogOpen && (!terminalFocused || platform == "mac")' },
        { key: 'Control+Shift+j', command: 'app.nextAttentionTab', when: '!dialogOpen && terminalFocused && platform != "mac"' },
      ],
      [{ key: '$mod+k', command: 'app.commandPalette', when: '!dialogOpen' }],
    ])
    // The two commands for scratch work have no key. The menu of the section and the palette have them.
    expect(ALL_DEFAULTS.filter(b => b.command.startsWith('app.newScratch'))).toEqual([])
  })

  it('leaves Toggle Floating Tab unbound and preserves its dialog guard on rebinding', () => {
    expect(WORKSPACE_KEYBINDINGS.some(b => b.command === 'app.toggleFloatingTab')).toBe(false)
    expect(COMMAND_DEFAULT_WHEN['app.toggleFloatingTab']).toBe('!dialogOpen')
    expect(COMMAND_DEFAULT_WHEN['app.nextAttentionTab']).toBe('!dialogOpen')
  })

  it('pins the seven chat landmark navigation bindings whole', () => {
    const when = 'activeTabType == "agent" && !terminalFocused && !browserFocused && !dialogOpen'
    const ids = new Set([
      'chat.previousPrompt',
      'chat.nextPrompt',
      'chat.previousAttention',
      'chat.nextAttention',
      'chat.nextError',
      'chat.toggleOutline',
      'chat.navigateBack',
    ])
    expect(WORKSPACE_KEYBINDINGS.filter(b => ids.has(b.command))).toEqual([
      { key: '$mod+Alt+ArrowUp', command: 'chat.previousPrompt', when },
      { key: '$mod+Alt+ArrowDown', command: 'chat.nextPrompt', when },
      { key: '$mod+Alt+Shift+ArrowUp', command: 'chat.previousAttention', when },
      { key: '$mod+Alt+Shift+ArrowDown', command: 'chat.nextAttention', when },
      { key: '$mod+Alt+e', command: 'chat.nextError', when },
      { key: '$mod+o', command: 'chat.toggleOutline', when },
      { key: '$mod+Alt+b', command: 'chat.navigateBack', when },
    ])
  })

  // `resolve` takes the first binding whose `when` holds, so the ORDER is the
  // contract: Select Element (Browser and Computer) must come first, or on
  // Desktop the chord would open the external app from inside the pane.
  it('gives $mod+Shift+e to Select Element in Browser and Computer panes, before the Desktop binding', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.key === '$mod+Shift+e')).toEqual([
      { key: '$mod+Shift+e', command: 'browser.selectElement', when: 'browserPaneFocused && !dialogOpen' },
      { key: '$mod+Shift+e', command: 'computer.selectElement', when: 'computerPaneFocused && !dialogOpen' },
      { key: '$mod+Shift+e', command: 'app.openInExternalApp', when: '!dialogOpen && isDesktop' },
    ])
  })

  it('binds $mod+Shift+u to app.configureComputerTab when !dialogOpen', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.configureComputerTab')).toEqual([
      { key: '$mod+Shift+u', command: 'app.configureComputerTab', when: '!dialogOpen' },
    ])
  })

  it('gives $mod+r and F5 to Refresh New Tab on draft tabs before Refresh Directory Tree, keeping Cmd+R active in macOS terminals while yielding Ctrl+R on non-macOS', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.key === '$mod+r' || b.key === 'F5' || b.key === '$mod+Shift+h')).toEqual([
      { key: '$mod+r', command: 'app.refreshNewTab', when: 'draftTabActive && !dialogOpen && (!terminalFocused || platform == "mac") && !browserFocused' },
      { key: 'F5', command: 'app.refreshNewTab', when: 'draftTabActive && !dialogOpen && !terminalFocused && !browserFocused' },
      { key: '$mod+r', command: 'app.refreshDirectoryTree', when: '(!terminalFocused || platform == "mac") && !browserFocused' },
      { key: 'F5', command: 'app.refreshDirectoryTree', when: '!terminalFocused && !browserFocused' },
      { key: '$mod+Shift+h', command: 'app.toggleHiddenFiles', when: '!browserFocused' },
    ])
  })

  it('maps $mod+Shift+t and $mod+Shift+n to app.reopenClosedTab when !dialogOpen and removes app.undoDraftDiscard', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.reopenClosedTab')).toEqual([
      { key: '$mod+Shift+t', command: 'app.reopenClosedTab', when: '!dialogOpen' },
      { key: '$mod+Shift+n', command: 'app.reopenClosedTab', when: '!dialogOpen' },
    ])
    expect(ALL_DEFAULTS.filter(b => b.command === 'app.undoDraftDiscard')).toEqual([])
  })

  // Option with a digit types a character on macOS, such as ¡ with ⌥1.
  it('binds Alt with a digit on Windows and Linux only', () => {
    const digits = ALL_DEFAULTS.filter(b => /^Alt\+\d$/.test(b.key))
    expect(digits.map(b => b.key)).toEqual(Array.from({ length: 9 }, (_, i) => `Alt+${i + 1}`))
    for (const { when } of digits) {
      expect(canSatisfyWhen(when, { platform: 'mac' })).toBe(false)
      expect(canSatisfyWhen(when, { platform: 'windows' })).toBe(true)
      expect(canSatisfyWhen(when, { platform: 'linux' })).toBe(true)
    }
  })

  // An override without a condition takes the condition of the first default of
  // its command. The shortcut editor stores a default that stays as an override,
  // so a later default without a condition would take one that is not its own.
  it('gives a command no default without a condition after one with a condition', () => {
    const firstWhen = new Map<string, string | undefined>()
    for (const b of ALL_DEFAULTS) {
      if (!firstWhen.has(b.command))
        firstWhen.set(b.command, b.when)
      if (b.when === undefined)
        expect(firstWhen.get(b.command), `${b.key} of ${b.command}`).toBeUndefined()
    }
  })

  it('stores only non-empty physical chords in ALL_DEFAULTS and binds no key twice in the same when-context', () => {
    expect(ALL_DEFAULTS.every(b => b.key !== '')).toBe(true)
    const seen = new Map<string, string>()
    for (const b of ALL_DEFAULTS) {
      const slot = JSON.stringify([b.key, b.when ?? ''])
      const holder = seen.get(slot)
      expect(holder, `${b.key} is bound to both ${holder} and ${b.command}`).toBeUndefined()
      seen.set(slot, b.command)
    }
  })
  it('realigns tab switching, sidebars, and global navigation history defaults with COMMAND_DEFAULT_WHEN', () => {
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.previousTab')).toEqual([
      { key: '$mod+Shift+BracketLeft', command: 'app.previousTab' },
      { key: '$mod+PageUp', command: 'app.previousTab' },
      { key: 'Control+Shift+Tab', command: 'app.previousTab', when: 'isDesktop' },
    ])
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.nextTab')).toEqual([
      { key: '$mod+Shift+BracketRight', command: 'app.nextTab' },
      { key: '$mod+PageDown', command: 'app.nextTab' },
      { key: 'Control+Tab', command: 'app.nextTab', when: 'isDesktop' },
    ])
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.toggleLeftSidebar')).toEqual([
      { key: '$mod+Alt+BracketLeft', command: 'app.toggleLeftSidebar' },
    ])
    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.toggleRightSidebar')).toEqual([
      { key: '$mod+Alt+BracketRight', command: 'app.toggleRightSidebar' },
    ])

    const backBindings = WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.goBack')
    expect(COMMAND_DEFAULT_WHEN['app.goBack']).toBe('!dialogOpen')
    expect(backBindings.map(b => b.key)).toEqual([
      '$mod+BracketLeft',
      '$mod+ArrowLeft',
      'Control+Minus',
      'Alt+ArrowLeft',
      'BrowserBack',
    ])

    const forwardBindings = WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.goForward')
    expect(COMMAND_DEFAULT_WHEN['app.goForward']).toBe('!dialogOpen')
    expect(forwardBindings.map(b => b.key)).toEqual([
      '$mod+BracketRight',
      '$mod+ArrowRight',
      'Control+Shift+Minus',
      'Alt+ArrowRight',
      'BrowserForward',
    ])

    expect(WORKSPACE_KEYBINDINGS.filter(b => b.command === 'app.showNavigationHistory')).toEqual([])
    expect(COMMAND_DEFAULT_WHEN['app.showNavigationHistory']).toBe('!dialogOpen')
  })

  it('orders $mod+Shift+f precedence cleanly across non-mac terminal.find, launcher, and Global Search, and preserves app.findInPane across user rebinding', () => {
    const shiftF = WORKSPACE_KEYBINDINGS.filter(b => b.key === '$mod+Shift+f')
    expect(shiftF.map(b => b.command)).toEqual([
      'terminal.find',
      'app.toggleLauncherFullView',
      'app.openGlobalSearch',
    ])

    const termFind = shiftF[0]!
    const globalSearch = shiftF[2]!
    expect(canSatisfyWhen(termFind.when, { terminalFocused: true, platform: 'linux', dialogOpen: false })).toBe(true)
    expect(canSatisfyWhen(termFind.when, { terminalFocused: true, platform: 'mac', dialogOpen: false })).toBe(false)
    expect(canSatisfyWhen(globalSearch.when, { launcherExpandable: false, dialogOpen: false, browserFocused: false, terminalFocused: true, platform: 'mac' })).toBe(true)
    expect(canSatisfyWhen(globalSearch.when, { launcherExpandable: false, dialogOpen: false, browserFocused: false, terminalFocused: true, platform: 'linux' })).toBe(false)

    // Rebinding app.findInPane must not drop terminal.find (distinct command IDs).
    const merged = mergeKeybindings(WORKSPACE_KEYBINDINGS, [{ command: 'app.findInPane', key: '$mod+Alt+f' }])
    expect(merged.some(b => b.command === 'terminal.find' && b.key === '$mod+Shift+f')).toBe(true)
    expect(merged.some(b => b.command === 'app.findInPane' && b.key === '$mod+Alt+f')).toBe(true)
  })
})
