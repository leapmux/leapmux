import { describe, expect, it } from 'vitest'
import { getPrimaryBindingForCommand, tinykeysToTauriAccelerator } from './tauriAccelerator'

describe('tinykeysToTauriAccelerator', () => {
  it('converts a command-option letter shortcut for macOS', () => {
    expect(tinykeysToTauriAccelerator('$mod+Alt+i')).toBe('CmdOrCtrl+Alt+KeyI')
  })

  it('passes through function keys', () => {
    expect(tinykeysToTauriAccelerator('F12')).toBe('F12')
  })

  it.each([
    ['$mod+1', 'CmdOrCtrl+Digit1'],
    ['$mod+Digit1', 'CmdOrCtrl+Digit1'],
    ['$mod+KeyQ', 'CmdOrCtrl+KeyQ'],
    ['$mod+Numpad0', 'CmdOrCtrl+Numpad0'],
    ['$mod+Minus', 'CmdOrCtrl+Minus'],
    ['Control+grave', 'Ctrl+Backquote'],
  ])('converts %s to %s', (key, accelerator) => {
    expect(tinykeysToTauriAccelerator(key)).toBe(accelerator)
  })

  it('returns undefined for a key that Tauri does not know', () => {
    expect(tinykeysToTauriAccelerator('$mod+IntlRo')).toBeUndefined()
  })

  it('returns undefined for multi-chord shortcuts', () => {
    expect(tinykeysToTauriAccelerator('$mod+k $mod+s')).toBeUndefined()
  })
})

describe('getPrimaryBindingForCommand', () => {
  it('returns the first configured binding for a command', () => {
    expect(getPrimaryBindingForCommand([
      { key: '$mod+Alt+i', command: 'app.openWebInspector' },
      { key: 'F12', command: 'app.openWebInspector' },
    ], 'app.openWebInspector')).toBe('$mod+Alt+i')
  })

  it('skips empty override templates and filters out bindings unsatisfiable on macOS Desktop', () => {
    expect(getPrimaryBindingForCommand([
      { key: '', command: 'app.goBack', when: '!dialogOpen' },
      { key: 'Alt+ArrowLeft', command: 'app.goBack', when: '!dialogOpen && platform != "mac"' },
      { key: '$mod+BracketLeft', command: 'app.goBack', when: '!dialogOpen && platform == "mac"' },
    ], 'app.goBack', { platform: 'mac', isDesktop: true })).toBe('$mod+BracketLeft')
  })
})
