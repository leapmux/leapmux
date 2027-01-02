import type { Keybinding, UserKeybindingOverride } from './types'

import { afterEach, describe, expect, it, vi } from 'vitest'
import { registerCommand, resetCommands } from './commands'
import { resetContext, setContext } from './context'
import { WORKSPACE_KEYBINDINGS } from './defaults'
import { activateBindings, bindingsSuspended, getBindingsForCommand, groupBindings, isCommandAvailable, keyPressMatches, mergeKeybindings, resolve, slotKeybindings, suspendBindings, unbindAll, withCommandKeys } from './keybindings'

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
  it.each(['chat.insertEmoji', 'chat.insertUnicode'])('keeps the composer condition on a custom binding for %s', (command) => {
    const bindings = mergeKeybindings(WORKSPACE_KEYBINDINGS, [{ command, key: '$mod+Shift+y' }]).filter(b => b.command === command)
    expect(resolve(bindings, '$mod+Shift+y')).toBeNull()
    setContext('activeTabType', 'agent')
    expect(resolve(bindings, '$mod+Shift+y')).toBe(command)
    setContext('activeTabType', 'file')
    setContext('draftTabActive', true)
    expect(resolve(bindings, '$mod+Shift+y')).toBe(command)
    for (const key of ['dialogOpen', 'terminalFocused', 'browserFocused']) {
      setContext(key, true)
      expect(resolve(bindings, '$mod+Shift+y')).toBeNull()
      setContext(key, false)
    }
  })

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

describe('slotKeybindings', () => {
  const overrides: UserKeybindingOverride[] = [
    { key: 'F8', command: 'app.quit' },
    { key: 'F9', command: 'app.newAgent' },
    { key: 'F10', command: 'app.locateActiveTab' },
  ]

  it('gives an override of a core command to the core slot only', () => {
    const core = slotKeybindings('core', overrides)
    expect(core.filter(b => b.command === 'app.quit').map(b => b.key)).toEqual(['F8'])
    expect(core.some(b => b.command === 'app.newAgent' || b.command === 'app.locateActiveTab')).toBe(false)
  })

  it('gives every other override to the workspace slot', () => {
    const workspace = slotKeybindings('workspace', overrides)
    expect(workspace.filter(b => b.command === 'app.newAgent').map(b => b.key)).toEqual(['F9'])
    expect(workspace.filter(b => b.command === 'app.locateActiveTab').map(b => b.key)).toEqual(['F10'])
    expect(workspace.some(b => b.command === 'app.quit')).toBe(false)
  })
})

describe('withCommandKeys', () => {
  const other: UserKeybindingOverride = { key: 'F7', command: 'app.newTerminal' }

  it('turns one default key off by listing the keys that stay', () => {
    const next = withCommandKeys([other], 'app.reopenClosedTab', [
      { key: '$mod+Shift+n', when: '!dialogOpen' },
    ])
    expect(next).toEqual([
      other,
      { key: '$mod+Shift+n', command: 'app.reopenClosedTab', when: '!dialogOpen' },
    ])
    expect(slotKeybindings('workspace', next).filter(b => b.command === 'app.reopenClosedTab').map(b => b.key)).toEqual(['$mod+Shift+n'])
  })

  it('turns every default key off with one empty key', () => {
    const next = withCommandKeys([other], 'app.reopenClosedTab', [])
    expect(next).toEqual([
      other,
      { key: '', command: 'app.reopenClosedTab' },
    ])
    expect(slotKeybindings('workspace', next).some(b => b.command === 'app.reopenClosedTab')).toBe(false)
  })

  it('stores nothing for the default keys, for a core command also', () => {
    expect(withCommandKeys([
      other,
      { key: 'F9', command: 'app.newAgent' },
    ], 'app.newAgent', [
      { key: '$mod+n', when: '!dialogOpen' },
    ])).toEqual([other])
    expect(withCommandKeys([
      { key: 'F9', command: 'app.quit' },
    ], 'app.quit', [
      { key: '$mod+q', when: 'isDesktop' },
    ])).toEqual([])
  })

  it('stores nothing for no key on a command without a default key', () => {
    const stored = [
      { key: 'F9', command: 'app.locateActiveTab' },
      { key: 'F8', command: 'chat.sendMessage' },
    ]
    expect(withCommandKeys(stored, 'app.locateActiveTab', [])).toEqual([stored[1]])
    expect(withCommandKeys(stored, 'chat.sendMessage', [])).toEqual([stored[0]])
  })

  it('stores a default key that has another condition', () => {
    expect(withCommandKeys([], 'app.newAgent', [
      { key: '$mod+n', when: 'editorFocused' },
    ])).toEqual([
      { key: '$mod+n', command: 'app.newAgent', when: 'editorFocused' },
    ])
  })
})

describe('keyPressMatches', () => {
  it('matches a key by each of its names', () => {
    const minus = new KeyboardEvent('keydown', { key: '-', code: 'Minus', ctrlKey: true })
    expect(keyPressMatches(minus, '$mod+-')).toBe(true)
    expect(keyPressMatches(minus, '$mod+Minus')).toBe(true)
    expect(keyPressMatches(minus, '-')).toBe(false)
  })

  it('matches no sequence, because one press does not complete it', () => {
    const k = new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', ctrlKey: true })
    expect(keyPressMatches(k, '$mod+k')).toBe(true)
    expect(keyPressMatches(k, '$mod+k $mod+k')).toBe(false)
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

  it('runs one command when both slots have the key', () => {
    const coreHandler = vi.fn()
    const wsHandler = vi.fn()
    registerCommand({ id: 'test.core', title: 'Core', handler: coreHandler })
    registerCommand({ id: 'test.ws', title: 'Workspace', handler: wsHandler })
    activateBindings([
      { key: 'F9', command: 'test.core', when: 'ctx' },
    ], 'core')
    activateBindings([
      { key: 'F9', command: 'test.ws' },
    ], 'workspace')
    const pressF9 = () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F9', code: 'F9', cancelable: true }))

    setContext('ctx', true)
    pressF9()
    expect(coreHandler).toHaveBeenCalledTimes(1)
    expect(wsHandler).not.toHaveBeenCalled()

    setContext('ctx', false)
    pressF9()
    expect(coreHandler).toHaveBeenCalledTimes(1)
    expect(wsHandler).toHaveBeenCalledTimes(1)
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

describe('activateBindings (two names of one key)', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
  })

  // The recorder stored `$mod+Digit1` on a keyboard that types a digit only
  // with Shift, and `$mod+1` on every other keyboard. Both stay valid.
  it('keeps each binding when one names the character and the other names the code', () => {
    const first = vi.fn()
    const second = vi.fn()
    registerCommand({ id: 'test.first', title: 'First', handler: first })
    registerCommand({ id: 'test.second', title: 'Second', handler: second })
    activateBindings([
      { key: '$mod+1', command: 'test.first', when: 'ctx' },
      { key: '$mod+Digit1', command: 'test.second' },
    ], 'workspace')
    const pressOne = () => window.dispatchEvent(new KeyboardEvent('keydown', {
      key: '1',
      code: 'Digit1',
      ctrlKey: true,
      cancelable: true,
    }))

    setContext('ctx', true)
    pressOne()
    expect(first).toHaveBeenCalledTimes(1)
    expect(second).not.toHaveBeenCalled()

    setContext('ctx', false)
    pressOne()
    expect(second).toHaveBeenCalledTimes(1)
  })

  it('runs a digit shortcut with Shift', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.shift', title: 'Shift', handler })
    activateBindings([
      { key: '$mod+Shift+5', command: 'test.shift' },
    ], 'workspace')
    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: '%',
      code: 'Digit5',
      ctrlKey: true,
      shiftKey: true,
    }))
    expect(handler).toHaveBeenCalledTimes(1)
  })
})

describe('suspendBindings', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
  })

  it('stops every shortcut until each suspension ends', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.suspended', title: 'Test', handler })
    activateBindings([
      { key: 'F9', command: 'test.suspended' },
    ], 'workspace')
    const pressF9 = () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F9', code: 'F9' }))

    const resumeFirst = suspendBindings()
    const resumeSecond = suspendBindings()
    pressF9()
    resumeFirst()
    // A second call of one function must not end the other suspension.
    resumeFirst()
    pressF9()
    expect(handler).not.toHaveBeenCalled()

    resumeSecond()
    pressF9()
    expect(handler).toHaveBeenCalledTimes(1)
  })

  it('suspends only while the condition of the suspension holds', () => {
    const handler = vi.fn()
    registerCommand({ id: 'test.suspended', title: 'Test', handler })
    activateBindings([
      { key: 'F9', command: 'test.suspended' },
    ], 'workspace')
    const pressF9 = () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F9', code: 'F9' }))
    let capturing = true
    const resume = suspendBindings(() => capturing)
    expect(bindingsSuspended()).toBe(true)
    pressF9()
    expect(handler).not.toHaveBeenCalled()

    capturing = false
    expect(bindingsSuspended()).toBe(false)
    pressF9()
    expect(handler).toHaveBeenCalledTimes(1)

    capturing = true
    resume()
    expect(bindingsSuspended()).toBe(false)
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

  it('applies defaultWhen to rebindings of commands without a physical default and prefers defaultWhen over platform-scoped defaults', () => {
    const unbound = mergeKeybindings(
      [],
      [{ key: '$mod+k', command: 'chat.sendMessage' }],
      { 'chat.sendMessage': 'chatInputFocused' },
    )
    expect(unbound).toEqual([
      {
        key: '$mod+k',
        command: 'chat.sendMessage',
        when: 'chatInputFocused',
      },
    ])

    const split = mergeKeybindings(
      [{ key: '$mod+BracketLeft', command: 'app.goBack', when: 'platform == "mac" && !dialogOpen' }],
      [{ key: 'F7', command: 'app.goBack' }],
      { 'app.goBack': '!dialogOpen' },
    )
    expect(split).toEqual([
      {
        key: 'F7',
        command: 'app.goBack',
        when: '!dialogOpen',
        args: undefined,
      },
    ])
  })
})

describe('isCommandAvailable', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
    resetContext()
  })

  it('asks the condition of each key, and accepts a command without a key', () => {
    activateBindings([
      { key: '$mod+k', command: 'a', when: 'terminalFocused' },
      { key: '$mod+j', command: 'a', when: 'dialogOpen' },
      { key: '$mod+l', command: 'b' },
    ], 'workspace')
    expect(isCommandAvailable('a')).toBe(false)
    setContext('dialogOpen', true)
    expect(isCommandAvailable('a')).toBe(true)
    expect(isCommandAvailable('b')).toBe(true)
    expect(isCommandAvailable('without a key')).toBe(true)
  })

  it('honors paletteAvailable even when all keyboard bindings are blocked by terminalFocused', () => {
    registerCommand({
      id: 'app.goBack',
      title: 'Go Back',
      paletteAvailable: () => true,
      handler: () => {},
    })
    activateBindings([
      { key: 'Alt+ArrowLeft', command: 'app.goBack', when: '!dialogOpen && !terminalFocused' },
    ], 'workspace')
    setContext('terminalFocused', true)
    expect(isCommandAvailable('app.goBack')).toBe(true)
  })
})

describe('getBindingsForCommand', () => {
  afterEach(() => {
    unbindAll()
    resetCommands()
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

  it('filters BrowserBack by isFirefoxWeb', () => {
    activateBindings([
      { key: 'Alt+ArrowLeft', command: 'app.goBack', when: '!dialogOpen && platform != "mac"' },
      { key: 'BrowserBack', command: 'app.goBack', when: '!dialogOpen && !isFirefoxWeb' },
    ], 'workspace')

    expect(getBindingsForCommand('app.goBack', { platform: 'linux', isDesktop: false, isFirefoxWeb: false })).toEqual(['Alt+ArrowLeft', 'BrowserBack'])
    expect(getBindingsForCommand('app.goBack', { platform: 'linux', isDesktop: false, isFirefoxWeb: true })).toEqual(['Alt+ArrowLeft'])
  })

  it('dispatches BrowserBack inside form inputs with keyboard CommandInvocation unless isFirefoxWeb', () => {
    const handler = vi.fn()
    registerCommand({ id: 'app.goBack', title: 'Go Back', handler })
    activateBindings([
      { key: 'BrowserBack', command: 'app.goBack', when: '!dialogOpen && !isFirefoxWeb' },
    ], 'workspace')

    const input = document.createElement('input')
    document.body.appendChild(input)
    input.focus()

    setContext('inputFocused', true)
    setContext('isFirefoxWeb', false)
    const ev = new KeyboardEvent('keydown', { key: 'BrowserBack', code: 'BrowserBack', bubbles: true, cancelable: true })
    input.dispatchEvent(ev)
    expect(handler).toHaveBeenCalledWith({ source: 'keyboard', event: ev })

    handler.mockClear()
    setContext('isFirefoxWeb', true)
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'BrowserBack', code: 'BrowserBack', bubbles: true, cancelable: true }))
    expect(handler).not.toHaveBeenCalled()

    input.remove()
  })
})
