import type { Keybinding, UserKeybindingOverride } from '~/lib/shortcuts/types'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { registerCommand, resetCommands } from '~/lib/shortcuts/commands'
import { COMMAND_DEFAULT_WHEN, WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { formatShortcut } from '~/lib/shortcuts/display'
import { activateBindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { getPlatform } from '~/lib/shortcuts/platform'
import { deferred, settle } from '~/test-support/async'

import { buildCommandRows, chordFromEvent, KeybindingsControl, MAX_KEYBINDING_OVERRIDES } from './KeybindingsControl'

const listUserSettings = vi.hoisted(() => vi.fn().mockResolvedValue({ descriptors: [], values: [] }))
const updateUserSetting = vi.hoisted(() => vi.fn().mockResolvedValue({}))
const resetUserSetting = vi.hoisted(() => vi.fn().mockResolvedValue({}))

vi.mock('~/api/clients', () => ({
  userClient: { listUserSettings, updateUserSetting, resetUserSetting },
  authClient: {},
}))

function keydown(init: KeyboardEventInit): void {
  fireEvent(window, new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }))
}

function keysOf(row: ReturnType<typeof buildCommandRows>[number] | undefined): string[] | undefined {
  return row?.keys.map(k => k.key)
}

describe('buildCommandRows', () => {
  it('merges registered commands with defaults and marks overrides Custom', () => {
    const rows = buildCommandRows(
      WORKSPACE_KEYBINDINGS,
      [
        { key: 'F9', command: 'app.newAgent' },
      ],
      [
        { id: 'app.newAgent', title: 'New Agent', category: 'App' },
      ],
    )
    const newAgent = rows.find(r => r.command === 'app.newAgent')
    expect(newAgent?.customized).toBe(true)
    expect(keysOf(newAgent)).toEqual(['F9'])
    const prefs = rows.find(r => r.command === 'app.openPreferences')
    expect(prefs?.customized).toBe(false)
    expect(keysOf(prefs)).toEqual(['$mod+Comma'])
  })

  it('includes default-bound commands that are not registered, titled by id', () => {
    const rows = buildCommandRows(WORKSPACE_KEYBINDINGS, [], [], 'linux', { isDesktop: false, isFirefoxWeb: false })
    const prev = rows.find(r => r.command === 'app.previousTab')
    expect(prev?.title).toBe('app.previousTab')
    expect(keysOf(prev)).toEqual(['$mod+Shift+BracketLeft', '$mod+PageUp'])
  })

  it('hides Desktop-only Control+Tab on Web and BrowserBack on Firefox Web', () => {
    const webLinux = buildCommandRows(WORKSPACE_KEYBINDINGS, [], [], 'linux', { isDesktop: false, isFirefoxWeb: false })
    const desktopLinux = buildCommandRows(WORKSPACE_KEYBINDINGS, [], [], 'linux', { isDesktop: true, isFirefoxWeb: false })
    const firefoxWeb = buildCommandRows(WORKSPACE_KEYBINDINGS, [], [], 'linux', { isDesktop: false, isFirefoxWeb: true })

    expect(keysOf(webLinux.find(r => r.command === 'app.nextTab'))).toEqual(['$mod+Shift+BracketRight', '$mod+PageDown'])
    expect(keysOf(desktopLinux.find(r => r.command === 'app.nextTab'))).toEqual(['$mod+Shift+BracketRight', '$mod+PageDown', 'Control+Tab'])
    expect(keysOf(webLinux.find(r => r.command === 'app.goBack'))).toEqual(['Alt+ArrowLeft', 'BrowserBack'])
    expect(keysOf(firefoxWeb.find(r => r.command === 'app.goBack'))).toEqual(['Alt+ArrowLeft'])
  })

  /**
   * A row carries its default `when`, and an override the user records inherits
   * it. That matters most for the queue chord: rebound with no clause, `$mod+
   * Enter` would resolve everywhere -- and because `activateBindings` calls
   * preventDefault on a command that resolves, it would swallow the composer's
   * own send rather than fall through to it.
   */
  it('carries the queue chord\'s when-clause onto its row', () => {
    const rows = buildCommandRows(WORKSPACE_KEYBINDINGS, [], [
      { id: 'chat.advanceInputQueue', title: 'Resume Queue and Steer or Preempt', category: 'Chat' },
    ])
    const advance = rows.find(r => r.command === 'chat.advanceInputQueue')
    expect(keysOf(advance)).toEqual(['$mod+Enter'])
    expect(advance?.when).toBe('activeTabType == "agent" && chatInputEmpty && !terminalFocused && !browserFocused && !dialogOpen')
  })

  // `chat.sendMessage` gave up $mod+j and kept no default chord, but it stays
  // registered and rebindable -- so Preferences must still list it, with its
  // real title and an empty binding for the user to fill in.
  it('lists a registered command that has no default binding at all and attaches COMMAND_DEFAULT_WHEN', () => {
    const rows = buildCommandRows(WORKSPACE_KEYBINDINGS, [], [
      { id: 'chat.sendMessage', title: 'Send Message', category: 'Chat' },
    ], 'linux', undefined, COMMAND_DEFAULT_WHEN)
    const send = rows.find(r => r.command === 'chat.sendMessage')
    expect(send?.title).toBe('Send Message')
    expect(keysOf(send)).toEqual([])
    expect(send?.customized).toBe(false)
    expect(send?.when).toBe('chatInputFocused')
    expect(rows.find(r => r.command === 'app.goBack')?.when).toBe('!dialogOpen')
  })

  it('lists the Alt key of a tab on Windows and Linux, and not on macOS', () => {
    const tab = (platform: 'mac' | 'windows' | 'linux') =>
      buildCommandRows(WORKSPACE_KEYBINDINGS, [], [], platform).find(r => r.command === 'app.switchToTab1')
    expect(keysOf(tab('windows'))).toEqual(['$mod+1', 'Alt+1'])
    expect(keysOf(tab('linux'))).toEqual(['$mod+1', 'Alt+1'])
    expect(keysOf(tab('mac'))).toEqual(['$mod+1'])
    // The row still carries the key, so an edit on macOS keeps it for the other platforms.
    expect(tab('mac')?.bindings.map(b => b.key)).toEqual(['$mod+1', 'Alt+1'])
  })

  it('leaves out a command whose keys all belong to another platform', () => {
    const has = (platform: 'mac' | 'windows', overrides: UserKeybindingOverride[] = []) =>
      buildCommandRows(WORKSPACE_KEYBINDINGS, overrides, [], platform).some(r => r.command === 'terminal.lineStart')
    expect(has('mac')).toBe(true)
    expect(has('windows')).toBe(false)
    expect(has('windows', [
      { key: 'Home', command: 'terminal.lineStart', when: 'terminalFocused' },
    ])).toBe(true)
  })

  it('gives a new key the condition of the default that runs on the platform', () => {
    const defaults: Keybinding[] = [
      { key: 'F1', command: 'test.both', when: 'a && platform == "mac"' },
      { key: 'F2', command: 'test.both', when: 'a && platform != "mac"' },
    ]
    expect(buildCommandRows(defaults, [], [], 'mac')[0]?.when).toBe('a && platform == "mac"')
    expect(buildCommandRows(defaults, [], [], 'linux')[0]?.when).toBe('a && platform != "mac"')
  })
})

describe('chordFromEvent', () => {
  it('maps letters, modifiers, and named keys to the tinykeys convention', () => {
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: 'n' }))).toBe('n')
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: 'N', shiftKey: true }))).toBe('Shift+n')
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: 'F9' }))).toBe('F9')
    // Bare modifier presses are still composing, not a chord.
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: 'Meta' }))).toBeNull()
  })

  // One physical key, several codes. A chord captured in the browser must fire
  // in the desktop app on the same machine, and the two report the key under
  // Esc differently on a macOS ISO keyboard -- so the capture records the
  // INTENT (`grave`) rather than whichever code arrived.
  it('records the intent for a key whose code differs by engine and layout', () => {
    const mac = getPlatform() === 'mac'
    const mod = mac ? 'Control' : '$mod'
    const press = (key: string, code: string) =>
      chordFromEvent(new KeyboardEvent('keydown', { key, code, ctrlKey: true }))

    expect(press('`', 'Backquote')).toBe(`${mod}+grave`)
    expect(press('§', 'IntlBackslash')).toBe(`${mod}+grave`)
    // A dead key produces no character at all, and still records the same.
    expect(press('Dead', 'Backquote')).toBe(`${mod}+grave`)
    // Every other punctuation key keeps its own code.
    expect(press(',', 'Comma')).toBe(`${mod}+Comma`)
  })

  // The matcher reads a letter and a digit by position, so the recorder must
  // too. A character would record a key that a person then finds elsewhere.
  it.each([
    [
      'the key that types `a` on a French keyboard',
      { key: 'a', code: 'KeyQ' },
      'q',
    ],
    [
      'the 1 key of a French keyboard',
      { key: '&', code: 'Digit1' },
      '1',
    ],
    [
      'a letter that Option changes on macOS',
      { key: '˜', code: 'KeyN' },
      'n',
    ],
    [
      'a letter of a Cyrillic layout',
      { key: 'у', code: 'KeyE' },
      'e',
    ],
  ])('records %s by its position', (_name, key, name) => {
    expect(chordFromEvent(new KeyboardEvent('keydown', { ...key, altKey: true }))).toBe(`Alt+${name}`)
  })

  it('records a numpad digit as a key of its own', () => {
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: '5', code: 'Numpad5', altKey: true }))).toBe('Alt+Numpad5')
  })

  it('uses $mod for the platform modifier and event.code for punctuation', () => {
    const mac = getPlatform() === 'mac'
    const chord = chordFromEvent(new KeyboardEvent('keydown', { key: ',', code: 'Comma', [mac ? 'metaKey' : 'ctrlKey']: true }))
    expect(chord).toBe('$mod+Comma')
  })
})

describe('KeybindingsControl', () => {
  beforeEach(() => {
    resetCommands()
    registerCommand({
      id: 'app.newAgent',
      title: 'New Agent',
      category: 'App',
      handler: () => {},
    })
    registerCommand({
      id: 'app.openPreferences',
      title: 'Open Preferences',
      category: 'App',
      handler: () => {},
    })
    listUserSettings.mockResolvedValue({ descriptors: [], values: [] })
    updateUserSetting.mockReset()
    updateUserSetting.mockResolvedValue({})
  })

  afterEach(() => {
    cleanup()
    resetCommands()
  })

  /** The platform modifier in the form of a `KeyboardEvent`. */
  const MOD = getPlatform() === 'mac'
    ? { metaKey: true }
    : { ctrlKey: true }

  /** The list of overrides in the newest write. */
  function lastWrite(): unknown {
    const call = updateUserSetting.mock.lastCall?.[0] as { key: string, partialJson: string } | undefined
    return call && JSON.parse(call.partialJson)
  }

  function storedOverrides(overrides: UserKeybindingOverride[]): void {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        {
          key: 'keybindings',
          valueJson: JSON.stringify(overrides),
          effectiveJson: JSON.stringify(overrides),
          customized: true,
          secretSet: {},
        },
      ],
    })
  }

  function renderControl() {
    return render(() => (
      <PreferencesProvider>
        <KeybindingsControl />
      </PreferencesProvider>
    ))
  }

  it('lists commands with their effective bindings and source badges', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    expect(screen.getAllByText('Default').length).toBeGreaterThan(0)
    expect(screen.queryAllByText('Custom')).toHaveLength(0)
  })

  it('captures a clicked binding and writes the override', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-app.newAgent'))
    await waitFor(() => expect(screen.getByTestId('keybinding-capture-app.newAgent')).toBeTruthy())

    keydown({ key: 'F9' })
    await waitFor(() => expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      key: 'keybindings',
      partialJson: JSON.stringify([
        { key: 'F9', command: 'app.newAgent', when: '!dialogOpen' },
      ]),
    })))
    await waitFor(() => expect(screen.getAllByText('Custom').length).toBeGreaterThan(0))
  })

  it('refuses a chord already bound in the same when-context, naming the conflict', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-app.openPreferences'))
    await waitFor(() => expect(screen.getByTestId('keybinding-capture-app.openPreferences')).toBeTruthy())

    // app.openPreferences has no when-clause; so does app.previousTab, the
    // default holder of $mod+Shift+BracketLeft — a genuine same-context conflict.
    const mac = getPlatform() === 'mac'
    keydown({ key: '{', code: 'BracketLeft', shiftKey: true, [mac ? 'metaKey' : 'ctrlKey']: true })
    await waitFor(() => expect(screen.getByTestId('keybinding-error').textContent).toContain('app.previousTab'))
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('refuses a key that a default spells with another name', async () => {
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    onTestFinished(() => {
      delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    })
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    // Every zoom key has the condition `isDesktop`, so record it for Quit, which has it also.
    fireEvent.click(screen.getByTestId('keybinding-app.quit'))
    keydown({ key: '-', code: 'Minus', ...MOD })
    await waitFor(() => expect(screen.getByTestId('keybinding-error').textContent).toContain('app.zoomOutWebview'))
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('refuses a key that the command already has', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getAllByTestId('keybinding-app.previousTab')[0]!)
    keydown({ key: 'PageUp', code: 'PageUp', ...MOD })
    await waitFor(() => expect(screen.getByTestId('keybinding-error').textContent).toContain('app.previousTab'))
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('refuses a hidden host-scoped key that the same command already holds', async () => {
    // On Web (isDesktop: false), app.nextTab hides its Control+Tab chip,
    // yet Control+Tab remains in row.bindings for Desktop sync.
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-add-app.nextTab'))
    keydown({ key: 'Tab', code: 'Tab', ctrlKey: true })
    await waitFor(() => expect(screen.getByTestId('keybinding-error').textContent).toContain('app.nextTab'))
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('shows each key of a command, and replaces only the clicked one', async () => {
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    onTestFinished(() => {
      delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    })
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    const keys = () => screen.getAllByTestId('keybinding-app.openWebInspector')
    expect(keys().map(k => k.textContent)).toEqual([
      formatShortcut('$mod+Alt+i'),
      'F12',
    ])

    fireEvent.click(keys()[1]!)
    expect(screen.getByTestId('keybinding-capture-app.openWebInspector')).toHaveTextContent('Press Keys…')
    keydown({ key: 'F9', code: 'F9' })

    await waitFor(() => expect(lastWrite()).toEqual([
      { key: '$mod+Alt+i', command: 'app.openWebInspector', when: 'isDesktop' },
      { key: 'F9', command: 'app.openWebInspector', when: 'isDesktop' },
    ]))
    expect(keys().map(k => k.textContent)).toEqual([
      formatShortcut('$mod+Alt+i'),
      'F9',
    ])
  })

  it('writes nothing when the person records the key that is already there', async () => {
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    onTestFinished(() => {
      delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    })
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getAllByTestId('keybinding-app.openWebInspector')[1]!)
    keydown({ key: 'F12', code: 'F12' })
    expect(screen.queryByTestId('keybinding-capture-app.openWebInspector')).not.toBeInTheDocument()
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('ends the capture when the button loses the focus', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-app.newAgent'))
    fireEvent.blur(screen.getByTestId('keybinding-capture-app.newAgent'))
    keydown({ key: 'F9' })
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('runs no command while it records a key', async () => {
    const quit = vi.fn()
    registerCommand({
      id: 'app.quit',
      title: 'Quit Application',
      category: 'App',
      handler: quit,
    })
    // One listener before the recorder and one after it, because a write activates the bindings again.
    activateBindings([
      { key: '$mod+q', command: 'app.quit' },
    ], 'core')
    onTestFinished(() => unbindAll())
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    activateBindings([
      { key: '$mod+q', command: 'app.quit' },
    ], 'workspace')

    fireEvent.click(screen.getByTestId('keybinding-app.newAgent'))
    keydown({ key: 'q', code: 'KeyQ', ...MOD })
    await waitFor(() => expect(updateUserSetting).toHaveBeenCalledTimes(1))
    expect(quit).not.toHaveBeenCalled()

    // The held key repeats, and the command waits for its release.
    keydown({
      key: 'q',
      code: 'KeyQ',
      repeat: true,
      ...MOD,
    })
    expect(quit).not.toHaveBeenCalled()
    fireEvent(window, new KeyboardEvent('keyup', { key: 'q', code: 'KeyQ' }))

    keydown({ key: 'q', code: 'KeyQ', ...MOD })
    expect(quit).toHaveBeenCalledTimes(1)
  })

  it('removes one of two default keys and keeps the condition of the other one', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    const remove = screen.getAllByTestId('keybinding-remove-app.refreshDirectoryTree')
    expect(remove.map(b => b.getAttribute('aria-label'))).toEqual([`Remove ${formatShortcut('$mod+r')}`, 'Remove F5'])

    fireEvent.click(remove[0]!)

    await waitFor(() => expect(lastWrite()).toEqual([
      { key: 'F5', command: 'app.refreshDirectoryTree', when: '!terminalFocused && !browserFocused' },
    ]))
    expect(screen.getByTestId('keybinding-app.refreshDirectoryTree')).toHaveTextContent('F5')
    expect(screen.getByTestId('keybinding-app.refreshDirectoryTree')).toHaveFocus()
  })

  it('removes the only default key, and Reset brings it back', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-remove-app.newAgent'))
    await waitFor(() => expect(lastWrite()).toEqual([
      { key: '', command: 'app.newAgent' },
    ]))
    expect(screen.getByTestId('keybinding-app.newAgent')).toHaveTextContent('Unbound')
    expect(screen.queryByTestId('keybinding-remove-app.newAgent')).not.toBeInTheDocument()

    fireEvent.click(screen.getByTestId('keybinding-reset-app.newAgent'))
    await waitFor(() => expect(lastWrite()).toEqual([]))
    expect(screen.getByTestId('keybinding-app.newAgent')).toHaveTextContent(formatShortcut('$mod+n'))
  })

  it('records a key for a command without one', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-remove-app.newAgent'))
    fireEvent.click(screen.getByTestId('keybinding-app.newAgent'))
    keydown({ key: 'F9' })
    await waitFor(() => expect(lastWrite()).toEqual([
      { key: 'F9', command: 'app.newAgent', when: '!dialogOpen' },
    ]))
  })

  it('adds a second key to a command and keeps the first one', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    const add = screen.getByTestId('keybinding-add-app.newAgent')
    expect(add).toHaveAccessibleName('Add Key')

    fireEvent.click(add)
    const capture = screen.getByTestId('keybinding-capture-app.newAgent')
    expect(capture).toHaveAccessibleName('Press Keys…')
    expect(capture).toHaveFocus()
    expect(screen.getByTestId('keybinding-app.newAgent')).toHaveTextContent(formatShortcut('$mod+n'))
    keydown({ key: 'F9', code: 'F9' })

    await waitFor(() => expect(lastWrite()).toEqual([
      { key: '$mod+n', command: 'app.newAgent', when: '!dialogOpen' },
      { key: 'F9', command: 'app.newAgent', when: '!dialogOpen' },
    ]))
    expect(screen.getAllByTestId('keybinding-app.newAgent').map(k => k.textContent)).toEqual([
      formatShortcut('$mod+n'),
      'F9',
    ])
    // The same button adds the next key.
    expect(screen.getByTestId('keybinding-add-app.newAgent')).toHaveFocus()
    expect(screen.getByTestId('keybinding-add-app.newAgent')).toHaveAccessibleName('Add Key')
  })

  it('adds nothing for a canceled capture or a key that is taken', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    const add = () => screen.getByTestId('keybinding-add-app.newAgent')

    fireEvent.click(add())
    keydown({ key: 'Escape' })
    expect(add()).toBeInTheDocument()

    fireEvent.click(add())
    fireEvent.blur(screen.getByTestId('keybinding-capture-app.newAgent'))
    keydown({ key: 'F9' })
    expect(add()).toBeInTheDocument()

    // The command itself holds this key.
    fireEvent.click(add())
    keydown({ key: 'n', code: 'KeyN', ...MOD })
    expect(screen.getByTestId('keybinding-error').textContent).toContain('already bound to New Agent')
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  // "Unbound" is the button that gives such a command its first key.
  it('shows no second button to add a key for a command without one', async () => {
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-remove-app.newAgent'))
    await waitFor(() => expect(screen.getByTestId('keybinding-app.newAgent')).toHaveTextContent('Unbound'))
    expect(screen.queryByTestId('keybinding-add-app.newAgent')).not.toBeInTheDocument()
  })

  // A command that has no default key needs no override to have no key.
  it('stores nothing when it removes a custom key of a command without a default key', async () => {
    registerCommand({
      id: 'app.locateActiveTab',
      title: 'Locate Active Tab',
      category: 'Tab',
      handler: () => {},
    })
    storedOverrides([
      { key: 'F9', command: 'app.locateActiveTab' },
    ])
    renderControl()
    await waitFor(() => expect(screen.getByTestId('keybinding-app.locateActiveTab')).toHaveTextContent('F9'))
    fireEvent.click(screen.getByTestId('keybinding-remove-app.locateActiveTab'))
    await waitFor(() => expect(lastWrite()).toEqual([]))
    expect(screen.queryByTestId('keybinding-reset-app.locateActiveTab')).not.toBeInTheDocument()
  })

  it('removes one of two custom keys and leaves the overrides of the other commands', async () => {
    storedOverrides([
      { key: 'F7', command: 'app.newAgent' },
      { key: 'F8', command: 'app.openPreferences' },
      { key: 'F9', command: 'app.newAgent', when: 'editorFocused' },
    ])
    renderControl()
    await waitFor(() => expect(screen.getAllByTestId('keybinding-app.newAgent')).toHaveLength(2))
    fireEvent.click(screen.getAllByTestId('keybinding-remove-app.newAgent')[0]!)
    await waitFor(() => expect(lastWrite()).toEqual([
      { key: 'F8', command: 'app.openPreferences' },
      { key: 'F9', command: 'app.newAgent', when: 'editorFocused' },
    ]))
  })

  it('refuses an edit that needs more overrides than the Hub stores', async () => {
    registerCommand({
      id: 'test.command0',
      title: 'Test',
      category: 'App',
      handler: () => {},
    })
    storedOverrides(Array.from({ length: MAX_KEYBINDING_OVERRIDES }, (_, i) => ({ key: 'F9', command: `test.command${i}` })))
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    await waitFor(() => expect(screen.getByTestId('keybinding-remove-test.command0')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-remove-app.newAgent'))
    expect(screen.getByTestId('keybinding-error').textContent).toContain(`max ${MAX_KEYBINDING_OVERRIDES}`)
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('keeps the newer successful edit free of an older refusal', async () => {
    const first = deferred<never>()
    updateUserSetting.mockReturnValueOnce(first.promise)
    renderControl()
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())

    const binding = () => screen.getByTestId('keybinding-app.newAgent')
    fireEvent.click(binding())
    keydown({ key: 'F9' })
    fireEvent.click(binding())
    keydown({ key: 'F10' })
    first.reject(new Error('Older edit refused'))
    await waitFor(() => expect(updateUserSetting).toHaveBeenCalledTimes(2))
    await settle()

    expect(binding()).toHaveTextContent('F10')
    expect(screen.queryByTestId('keybinding-error')).not.toBeInTheDocument()
  })

  it('resets a customized row', async () => {
    storedOverrides([
      { key: 'F9', command: 'app.newAgent', when: '!dialogOpen' },
    ])
    renderControl()
    await waitFor(() => expect(screen.getByTestId('keybinding-reset-app.newAgent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-reset-app.newAgent'))
    await waitFor(() => expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      key: 'keybindings',
      partialJson: '[]',
    })))
  })
})
