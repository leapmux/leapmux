import type { Keybinding, UserKeybindingOverride } from './types'

import { afterEach, describe, expect, it, vi } from 'vitest'
import { registerCommand, resetCommands } from './commands'
import { resetContext, setContext } from './context'
import { activateBindings, getBindingsForCommand, groupBindings, mergeKeybindings, resolve, unbindAll } from './keybindings'

afterEach(() => {
  resetContext()
})

const DEFAULTS: Keybinding[] = [
  { key: '$mod+n', command: 'app.newAgent', when: '!dialogOpen' },
  { key: '$mod+t', command: 'app.newTerminal', when: '!dialogOpen' },
  { key: '$mod+w', command: 'app.closeActiveTab' },
  { key: '$mod+Shift+e', command: 'app.openInExternalApp', when: 'isDesktop' },
  { key: '$mod+Shift+BracketLeft', command: 'app.toggleLeftSidebar' },
]

describe('mergeKeybindings', () => {
  it('returns defaults unchanged when no overrides', () => {
    const result = mergeKeybindings(DEFAULTS, [])
    expect(result).toEqual(DEFAULTS)
  })

  it('overrides key for existing command', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '$mod+Shift+a', command: 'app.newAgent' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    const newAgent = result.find(b => b.command === 'app.newAgent')
    expect(newAgent!.key).toBe('$mod+Shift+a')
    // Preserves original when-clause
    expect(newAgent!.when).toBe('!dialogOpen')
  })

  it('overrides when clause if provided', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '$mod+n', command: 'app.newAgent', when: 'editorFocused' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    const newAgent = result.find(b => b.command === 'app.newAgent')
    expect(newAgent!.when).toBe('editorFocused')
  })

  it('removes binding when override key is empty string', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '', command: 'app.newAgent' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    expect(result.find(b => b.command === 'app.newAgent')).toBeUndefined()
    expect(result).toHaveLength(DEFAULTS.length - 1)
  })

  it('appends new command bindings from overrides', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '$mod+Shift+p', command: 'app.commandPalette' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    expect(result).toHaveLength(DEFAULTS.length + 1)
    const palette = result.find(b => b.command === 'app.commandPalette')
    expect(palette!.key).toBe('$mod+Shift+p')
  })

  it('ignores new command with empty key', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '', command: 'app.commandPalette' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    expect(result).toHaveLength(DEFAULTS.length)
  })

  it('supports multiple overrides for the same command', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '$mod+n', command: 'app.newAgent', when: '!dialogOpen' },
      { key: '$mod+Shift+n', command: 'app.newAgent', when: 'editorFocused' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    const newAgentBindings = result.filter(b => b.command === 'app.newAgent')
    expect(newAgentBindings).toHaveLength(2)
    expect(newAgentBindings[0]?.key).toBe('$mod+n')
    expect(newAgentBindings[0]?.when).toBe('!dialogOpen')
    expect(newAgentBindings[1]?.key).toBe('$mod+Shift+n')
    expect(newAgentBindings[1]?.when).toBe('editorFocused')
  })

  it('inherits default when-clause for multi-override entries without when', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '$mod+Shift+a', command: 'app.newAgent' },
      { key: '$mod+Alt+a', command: 'app.newAgent', when: 'editorFocused' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    const newAgentBindings = result.filter(b => b.command === 'app.newAgent')
    expect(newAgentBindings).toHaveLength(2)
    expect(newAgentBindings[0]?.when).toBe('!dialogOpen') // inherited from default
    expect(newAgentBindings[1]?.when).toBe('editorFocused') // explicit
  })

  it('unbinds default when all overrides have empty key', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '', command: 'app.newAgent' },
      { key: '', command: 'app.newAgent' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    expect(result.filter(b => b.command === 'app.newAgent')).toHaveLength(0)
  })

  it('filters empty keys from mixed multi-overrides', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '', command: 'app.newAgent' },
      { key: '$mod+Shift+n', command: 'app.newAgent', when: 'editorFocused' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    const newAgentBindings = result.filter(b => b.command === 'app.newAgent')
    expect(newAgentBindings).toHaveLength(1)
    expect(newAgentBindings[0]?.key).toBe('$mod+Shift+n')
  })

  it('supports multiple overrides for new commands not in defaults', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: '$mod+Shift+p', command: 'app.commandPalette', when: '!dialogOpen' },
      { key: '$mod+p', command: 'app.commandPalette', when: 'editorFocused' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    const paletteBindings = result.filter(b => b.command === 'app.commandPalette')
    expect(paletteBindings).toHaveLength(2)
  })

  it('replaces all default entries once when overriding a command with multiple defaults', () => {
    const multiDefaults: Keybinding[] = [
      { key: '$mod+Shift+t', command: 'app.reopenClosedTab', when: '!dialogOpen' },
      { key: '$mod+Shift+n', command: 'app.reopenClosedTab', when: '!dialogOpen' },
    ]
    const result = mergeKeybindings(multiDefaults, [
      { key: '$mod+Alt+t', command: 'app.reopenClosedTab' },
    ])
    expect(result).toEqual([
      { key: '$mod+Alt+t', command: 'app.reopenClosedTab', when: '!dialogOpen' },
    ])
  })

  it('does not mutate the defaults array', () => {
    const original = DEFAULTS.map(b => ({ ...b }))
    mergeKeybindings(DEFAULTS, [
      { key: '$mod+Shift+a', command: 'app.newAgent' },
    ])
    expect(DEFAULTS).toEqual(original)
  })

  it('drops an override that binds the reserved Escape key', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: 'Escape', command: 'app.newAgent' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    expect(result.some(b => b.key === 'Escape')).toBe(false)
    // The command keeps its default rather than losing its binding, so one
    // bad line in the hand-edited JSON costs the user that line alone.
    expect(result.find(b => b.command === 'app.newAgent')?.key).toBe('$mod+n')
  })

  it('keeps the other overrides for a command whose Escape entry is dropped', () => {
    const overrides: UserKeybindingOverride[] = [
      { key: 'Escape', command: 'app.newAgent' },
      { key: '$mod+Shift+a', command: 'app.newAgent' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    const newAgent = result.filter(b => b.command === 'app.newAgent')
    expect(newAgent.map(b => b.key)).toEqual(['$mod+Shift+a'])
  })

  it('reserves the bare key only, so a chord that contains Escape survives', () => {
    // Shift+Escape makes no close request, so it displaces no layer.
    const overrides: UserKeybindingOverride[] = [
      { key: 'Shift+Escape', command: 'app.newAgent' },
    ]
    const result = mergeKeybindings(DEFAULTS, overrides)
    expect(result.find(b => b.command === 'app.newAgent')?.key).toBe('Shift+Escape')
  })

  it('still unbinds a command through an empty-key override', () => {
    // The empty key is not reserved: the reserved-key skip must not swallow
    // the one override shape that means "remove this binding".
    const result = mergeKeybindings(DEFAULTS, [
      { key: '', command: 'app.newAgent' },
    ])
    expect(result.some(b => b.command === 'app.newAgent')).toBe(false)
  })
})

describe('groupBindings', () => {
  it('groups bindings by key string', () => {
    const bindings: Keybinding[] = [
      { key: '$mod+n', command: 'a' },
      { key: '$mod+n', command: 'b', when: 'editorFocused' },
      { key: '$mod+t', command: 'c' },
    ]
    const groups = groupBindings(bindings)
    expect(groups).toHaveLength(2)
    const nGroup = groups.find(g => g.key === '$mod+n')!
    expect(nGroup.bindings).toHaveLength(2)
    const tGroup = groups.find(g => g.key === '$mod+t')!
    expect(tGroup.bindings).toHaveLength(1)
  })
})

describe('resolve', () => {
  it('returns first matching command', () => {
    const bindings: Keybinding[] = [
      { key: '$mod+w', command: 'app.closeActiveTab', when: 'dialogOpen' },
      { key: '$mod+w', command: 'app.blur' },
    ]
    setContext('dialogOpen', true)
    expect(resolve(bindings, '$mod+w')).toBe('app.closeActiveTab')
  })

  it('skips bindings with failing when clause', () => {
    const bindings: Keybinding[] = [
      { key: '$mod+w', command: 'app.closeActiveTab', when: 'dialogOpen' },
      { key: '$mod+w', command: 'app.blur' },
    ]
    setContext('dialogOpen', false)
    expect(resolve(bindings, '$mod+w')).toBe('app.blur')
  })

  it('returns null when no binding matches', () => {
    const bindings: Keybinding[] = [
      { key: '$mod+w', command: 'app.closeActiveTab', when: 'dialogOpen' },
    ]
    setContext('dialogOpen', false)
    expect(resolve(bindings, '$mod+w')).toBeNull()
  })

  it('returns command when no when clause is set', () => {
    const bindings: Keybinding[] = [
      { key: '$mod+Shift+BracketLeft', command: 'app.toggleLeftSidebar' },
    ]
    expect(resolve(bindings, '$mod+Shift+BracketLeft')).toBe('app.toggleLeftSidebar')
  })

  it('suppresses plain non-modifier keys when input is focused', () => {
    const bindings: Keybinding[] = [
      { key: 'x', command: 'app.example' },
    ]
    setContext('inputFocused', true)
    expect(resolve(bindings, 'x')).toBeNull()
  })

  it('allows plain function keys when input is focused', () => {
    const bindings: Keybinding[] = [
      { key: 'F5', command: 'app.refreshDirectoryTree' },
    ]
    setContext('inputFocused', true)
    expect(resolve(bindings, 'F5')).toBe('app.refreshDirectoryTree')
  })

  it('still suppresses other plain special keys when input is focused', () => {
    const bindings: Keybinding[] = [
      { key: 'Home', command: 'app.example' },
    ]
    setContext('inputFocused', true)
    expect(resolve(bindings, 'Home')).toBeNull()
    // The same binding fires once the caret leaves the input, so the null
    // above is the suppression and not an absent binding.
    setContext('inputFocused', false)
    expect(resolve(bindings, 'Home')).toBe('app.example')
  })
})

describe('activateBindings (Mac Option dead-key)', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
  })

  // On macOS WebKit, Option+N produces event.key='\u02DC' (dead-key for tilde)
  // even when Command is also pressed. tinykeys matches literal letters against
  // event.key, so a raw 'n' binding misses. Matching via event.code='KeyN'
  // keeps the shortcut working regardless of Option's text transformation or
  // the active input method.
  it('fires an Alt+letter binding when Option transforms event.key', () => {
    const handler = vi.fn()
    resetCommands()
    registerCommand({ id: 'test.deadKey', title: 'Test', handler })

    activateBindings([
      { key: 'Alt+n', command: 'test.deadKey' },
    ], 'workspace')

    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: '\u02DC',
      code: 'KeyN',
      altKey: true,
    }))

    expect(handler).toHaveBeenCalledTimes(1)
  })
})

describe('activateBindings (slots)', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
  })

  it('lets the core and workspace slots fire independently', () => {
    const coreHandler = vi.fn()
    const workspaceHandler = vi.fn()
    registerCommand({ id: 'test.core', title: 'Core', handler: coreHandler })
    registerCommand({ id: 'test.workspace', title: 'Workspace', handler: workspaceHandler })

    activateBindings([
      { key: 'F12', command: 'test.core' },
    ], 'core')
    activateBindings([
      { key: '$mod+w', command: 'test.workspace' },
    ], 'workspace')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F12', code: 'F12' }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'w', code: 'KeyW', ctrlKey: true }))

    expect(coreHandler).toHaveBeenCalledTimes(1)
    expect(workspaceHandler).toHaveBeenCalledTimes(1)
  })

  it('keeps the core slot bound when the workspace slot is unbound', () => {
    const coreHandler = vi.fn()
    registerCommand({ id: 'test.core', title: 'Core', handler: coreHandler })

    activateBindings([
      { key: 'F12', command: 'test.core' },
    ], 'core')
    activateBindings([
      { key: '$mod+w', command: 'noop' },
    ], 'workspace')
    unbindAll('workspace')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F12', code: 'F12' }))
    expect(coreHandler).toHaveBeenCalledTimes(1)
  })

  it('leaves the other slot intact after unbindAll(slot)', () => {
    const coreHandler = vi.fn()
    const wsHandler = vi.fn()
    registerCommand({ id: 'test.core', title: 'Core', handler: coreHandler })
    registerCommand({ id: 'test.ws', title: 'Workspace', handler: wsHandler })

    activateBindings([
      { key: 'F12', command: 'test.core' },
    ], 'core')
    activateBindings([
      { key: '$mod+w', command: 'test.ws' },
    ], 'workspace')
    unbindAll('core')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F12', code: 'F12' }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'w', code: 'KeyW', ctrlKey: true }))

    expect(coreHandler).not.toHaveBeenCalled()
    expect(wsHandler).toHaveBeenCalledTimes(1)
  })

  it('clears every slot when unbindAll() runs with no slot', () => {
    const coreHandler = vi.fn()
    const wsHandler = vi.fn()
    registerCommand({ id: 'test.core', title: 'Core', handler: coreHandler })
    registerCommand({ id: 'test.ws', title: 'Workspace', handler: wsHandler })

    activateBindings([
      { key: 'F12', command: 'test.core' },
    ], 'core')
    activateBindings([
      { key: '$mod+w', command: 'test.ws' },
    ], 'workspace')
    unbindAll()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F12', code: 'F12' }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'w', code: 'KeyW', ctrlKey: true }))

    expect(coreHandler).not.toHaveBeenCalled()
    expect(wsHandler).not.toHaveBeenCalled()
  })

  it('replaces a slot in place without affecting the other', () => {
    const oldCore = vi.fn()
    const newCore = vi.fn()
    const ws = vi.fn()
    registerCommand({ id: 'test.oldCore', title: 'OldCore', handler: oldCore })
    registerCommand({ id: 'test.newCore', title: 'NewCore', handler: newCore })
    registerCommand({ id: 'test.ws', title: 'Workspace', handler: ws })

    activateBindings([
      { key: 'F12', command: 'test.oldCore' },
    ], 'core')
    activateBindings([
      { key: '$mod+w', command: 'test.ws' },
    ], 'workspace')
    activateBindings([
      { key: 'F12', command: 'test.newCore' },
    ], 'core')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F12', code: 'F12' }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'w', code: 'KeyW', ctrlKey: true }))

    expect(oldCore).not.toHaveBeenCalled()
    expect(newCore).toHaveBeenCalledTimes(1)
    expect(ws).toHaveBeenCalledTimes(1)
  })
})

// Whether a keypress reaches the page is the whole mechanism the chat chords
// rest on: `$mod+Enter` must fall through to the editor's own Cmd+Enter
// whenever the composer holds something to send, and it does so by the steer
// binding's `when` evaluating false. Nothing else asserted `defaultPrevented`.
describe('activateBindings (fall-through)', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
    resetContext()
  })

  it('lets a keydown reach the page when every binding for the key is inactive', () => {
    const handler = vi.fn()
    const downstream = vi.fn()
    registerCommand({ id: 'test.steer', title: 'Steer', handler })
    setContext('ctx', false)
    activateBindings([
      { key: '$mod+Enter', command: 'test.steer', when: 'ctx' },
    ], 'workspace')
    document.addEventListener('keydown', downstream)

    const event = new KeyboardEvent('keydown', {
      key: 'Enter',
      code: 'Enter',
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    })
    document.body.dispatchEvent(event)
    document.removeEventListener('keydown', downstream)

    expect(handler).not.toHaveBeenCalled()
    expect(event.defaultPrevented).toBe(false)
    expect(downstream).toHaveBeenCalledTimes(1)
  })

  it('stops a keydown at the window once a binding claims it', () => {
    const handler = vi.fn()
    const downstream = vi.fn()
    registerCommand({ id: 'test.steer', title: 'Steer', handler })
    setContext('ctx', true)
    activateBindings([
      { key: '$mod+Enter', command: 'test.steer', when: 'ctx' },
    ], 'workspace')
    document.addEventListener('keydown', downstream)

    const event = new KeyboardEvent('keydown', {
      key: 'Enter',
      code: 'Enter',
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    })
    document.body.dispatchEvent(event)
    document.removeEventListener('keydown', downstream)

    expect(handler).toHaveBeenCalledTimes(1)
    expect(event.defaultPrevented).toBe(true)
    expect(downstream, 'the capture-phase listener stops propagation').not.toHaveBeenCalled()
  })
})

describe('activateBindings (events from form fields)', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
  })

  // tinykeys 4 added a default `ignore` filter that drops keydown events whose
  // target is an input/select/textarea/contenteditable element. Because we bind
  // at `window`, that filter would swallow nearly every shortcut — the user is
  // almost always focused in the chat input (contenteditable), a terminal
  // (textarea), or a form field. We do our own focus-aware filtering in
  // resolve(), so events from form fields must still reach the handler.
  it('fires a modifier shortcut dispatched from a focused input', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.fromInput', title: 'Test', handler })
    activateBindings([
      { key: '$mod+k', command: 'test.fromInput' },
    ], 'workspace')

    const input = document.createElement('input')
    document.body.appendChild(input)
    input.focus()
    input.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'k',
      code: 'KeyK',
      ctrlKey: true,
      bubbles: true,
    }))
    document.body.removeChild(input)

    expect(handler).toHaveBeenCalledTimes(1)
  })

  it('fires a contenteditable-scoped shortcut from a contenteditable element', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.fromEditable', title: 'Test', handler })
    activateBindings([
      { key: '$mod+j', command: 'test.fromEditable' },
    ], 'workspace')

    const editable = document.createElement('div')
    editable.setAttribute('contenteditable', 'true')
    document.body.appendChild(editable)
    editable.focus()
    editable.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'j',
      code: 'KeyJ',
      ctrlKey: true,
      bubbles: true,
    }))
    document.body.removeChild(editable)

    expect(handler).toHaveBeenCalledTimes(1)
  })
})

// One physical key, several `event.code` values. The key under Esc reports
// `Backquote` in Chrome and Firefox on every layout, and `IntlBackslash` in
// WebKit on a macOS ISO keyboard -- so a binding that accepted only the first
// was dead in the desktop app on every European Mac.
describe('activateBindings (a physical key with several codes)', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
  })

  function pressGrave(code: string, key: string) {
    window.dispatchEvent(new KeyboardEvent('keydown', { key, code, ctrlKey: true }))
  }

  it('fires for the code Chrome and Firefox report', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.grave', title: 'Test', handler })
    activateBindings([
      { key: '$mod+grave', command: 'test.grave' },
    ], 'workspace')

    pressGrave('Backquote', '`')

    expect(handler).toHaveBeenCalledTimes(1)
  })

  it('fires for the code WebKit reports on a macOS ISO keyboard', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.graveIso', title: 'Test', handler })
    activateBindings([
      { key: '$mod+grave', command: 'test.graveIso' },
    ], 'workspace')

    pressGrave('IntlBackslash', '§')

    expect(handler).toHaveBeenCalledTimes(1)
  })

  // The German `^` is a DEAD key: `event.key` is `Dead`, and no character
  // reaches the page. Only the code can carry the binding.
  it('fires when the key produces no character at all', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.graveDead', title: 'Test', handler })
    activateBindings([
      { key: '$mod+grave', command: 'test.graveDead' },
    ], 'workspace')

    pressGrave('Backquote', 'Dead')

    expect(handler).toHaveBeenCalledTimes(1)
  })

  it('fires for no other key', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.graveOther', title: 'Test', handler })
    activateBindings([
      { key: '$mod+grave', command: 'test.graveOther' },
    ], 'workspace')

    pressGrave('Backslash', '\\')
    pressGrave('KeyG', 'g')

    expect(handler).not.toHaveBeenCalled()
  })
})

describe('activateBindings (IME composition)', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
  })

  it('does not invoke the handler while an IME composition is active', () => {
    const handler = vi.fn()
    resetCommands()
    registerCommand({ id: 'test.composing', title: 'Test', handler })

    activateBindings([
      { key: '$mod+j', command: 'test.composing' },
    ], 'workspace')

    // Simulate a keydown that fires during CJK composition (e.g. Korean
    // double-consonant input on macOS where event.isComposing is true).
    const event = new KeyboardEvent('keydown', {
      key: 'j',
      code: 'KeyJ',
      ctrlKey: true,
    })
    Object.defineProperty(event, 'isComposing', {
      get: () => true,
    })
    window.dispatchEvent(event)

    expect(handler).not.toHaveBeenCalled()
  })

  it('still invokes the handler when isComposing is false', () => {
    const handler = vi.fn()
    resetCommands()
    registerCommand({ id: 'test.notComposing', title: 'Test', handler })

    activateBindings([
      { key: '$mod+j', command: 'test.notComposing' },
    ], 'workspace')

    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'j',
      code: 'KeyJ',
      ctrlKey: true,
    }))

    expect(handler).toHaveBeenCalledTimes(1)
  })

  // An empty default key declares a `when` clause for a command that has NO
  // default chord, and it must not become a binding of its own.
  //
  // Without the entry, `mergeKeybindings` falls to its "not in defaults" tail
  // and gives the override `when: undefined`, which resolves everywhere -- and
  // `activateBindings` calls preventDefault for any binding that resolves, so
  // the user's chosen chord is swallowed in the terminal and in every other
  // surface while its handler finds nothing to do.
  it('emits no binding for a default with an empty key', () => {
    const merged = mergeKeybindings(
      [
        { key: '', command: 'chat.sendMessage', when: 'chatInputFocused' },
      ],
      [],
    )
    expect(merged).toEqual([])
  })

  it('hands a rebinding the clause the keyless default declares', () => {
    const merged = mergeKeybindings(
      [
        { key: '', command: 'chat.sendMessage', when: 'chatInputFocused' },
      ],
      [
        { key: '$mod+k', command: 'chat.sendMessage' },
      ],
    )
    expect(merged).toEqual([
      {
        key: '$mod+k',
        command: 'chat.sendMessage',
        when: 'chatInputFocused',
        args: undefined,
      },
    ])
  })
})

describe('getBindingsForCommand', () => {
  afterEach(() => {
    unbindAll()
    resetContext()
  })

  it('filters out bindings incompatible with fixedContext while keeping transient-when bindings', () => {
    activateBindings([
      { key: '$mod+ArrowLeft', command: 'terminal.lineStart', when: 'terminalFocused && platform == "mac"' },
      { key: '$mod+Shift+e', command: 'app.openInExternalApp', when: '!dialogOpen && isDesktop' },
      { key: '$mod+Alt+o', command: 'chat.toggleOutline', when: 'activeTabType == "agent" && !dialogOpen' },
    ], 'workspace')

    expect(getBindingsForCommand('terminal.lineStart', { platform: 'mac', isDesktop: false })).toEqual(['$mod+ArrowLeft'])
    expect(getBindingsForCommand('terminal.lineStart', { platform: 'linux', isDesktop: false })).toEqual([])
    expect(getBindingsForCommand('app.openInExternalApp', { platform: 'mac', isDesktop: true })).toEqual(['$mod+Shift+e'])
    expect(getBindingsForCommand('app.openInExternalApp', { platform: 'mac', isDesktop: false })).toEqual([])
    expect(getBindingsForCommand('chat.toggleOutline', { platform: 'linux', isDesktop: false })).toEqual(['$mod+Alt+o'])
  })
})
