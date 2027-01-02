// @vitest-environment jsdom
// jsdom, because happy-dom answers `getModifierState('AltGraph')` with `altKey`.
import { afterEach, describe, expect, it, vi } from 'vitest'
import { withDefaultShortcuts } from '~/test-support/defaultShortcuts'
import { setContext } from './context'
import { CORE_KEYBINDINGS } from './defaults'
import { activateBindings } from './keybindings'

await vi.hoisted(async () => {
  const { stubKeyboardPlatform } = await import('~/test-support/keyboardPlatform')
  stubKeyboardPlatform('windows')
})

const press = withDefaultShortcuts('windows')

function release(init: KeyboardEventInit): void {
  document.body.dispatchEvent(new KeyboardEvent('keyup', { bubbles: true, ...init }))
}

/** AltGr with a key, as Chromium and Firefox report it on Windows: neither Ctrl nor Alt. */
const ALT_GR = { modifierAltGraph: true } as const
const CTRL_ALT = { ctrlKey: true, altKey: true } as const

afterEach(() => {
  window.dispatchEvent(new Event('blur'))
})

describe('activateBindings on Windows with AltGr', () => {
  it('sends Ctrl+J to the terminal and jumps with Ctrl+Shift+J while it has focus', () => {
    setContext('terminalFocused', true)
    const j = { key: 'j', code: 'KeyJ', ctrlKey: true }
    expect(press(j).prevented).toBe(false)
    expect(press({ ...j, shiftKey: true }).ran).toEqual(['app.nextAttentionTab'])
  })

  it('opens the palette before the shell and sends Ctrl+K with Ctrl+Shift+K only in a terminal', () => {
    const key = { key: 'k', code: 'KeyK', ctrlKey: true }
    const shifted = { ...key, key: 'K', shiftKey: true }
    expect(press(shifted)).toEqual({ ran: [], prevented: false })
    setContext('terminalFocused', true)
    expect(press(key)).toEqual({ ran: ['app.commandPalette'], prevented: true })
    expect(press(shifted)).toEqual({ ran: ['terminal.sendCtrlK'], prevented: true })
    setContext('dialogOpen', true)
    expect(press(shifted)).toEqual({ ran: [], prevented: false })
  })

  it.each([
    [
      'the euro sign of a German keyboard',
      { key: '€', code: 'KeyE' },
    ],
    [
      'a Polish letter',
      { key: 'ń', code: 'KeyN' },
    ],
    [
      'a letter key that types nothing',
      { key: 'o', code: 'KeyO' },
    ],
    [
      'the B key',
      { key: 'b', code: 'KeyB' },
    ],
    [
      'the I key',
      { key: 'i', code: 'KeyI' },
    ],
    [
      'an arrow',
      { key: 'ArrowUp', code: 'ArrowUp' },
    ],
  ])('leaves %s to the page', (_name, key) => {
    expect(press({
      ...key,
      ...ALT_GR,
    })).toEqual({ ran: [], prevented: false })
  })

  it('leaves AltGr with Shift and an arrow to the page', () => {
    expect(press({
      key: 'ArrowUp',
      code: 'ArrowUp',
      shiftKey: true,
      ...ALT_GR,
    })).toEqual({ ran: [], prevented: false })
  })
})

describe('activateBindings on Windows with Ctrl and the left Alt', () => {
  it('runs a shortcut whose key types no character with AltGr', () => {
    expect(press({ key: 'b', code: 'KeyB', ...CTRL_ALT }).ran).toEqual(['chat.navigateBack'])
    expect(press({ key: 'ArrowUp', code: 'ArrowUp', ...CTRL_ALT }).ran).toEqual(['chat.previousPrompt'])
  })

  // Windows types the AltGr character for Ctrl+Alt also, and Chromium and Firefox
  // then report AltGraph in place of Ctrl and Alt. Only the left Alt key that is
  // still down tells this press from AltGr.
  it('runs a shortcut whose key types a character with AltGr', () => {
    press({ key: 'Control', code: 'ControlLeft', ctrlKey: true })
    press({ key: 'Alt', code: 'AltLeft', ...CTRL_ALT })
    expect(press({ key: '€', code: 'KeyE', ...ALT_GR })).toEqual({
      ran: ['chat.nextError'],
      prevented: true,
    })
  })

  it('reads AltGr again after the left Alt key goes up', () => {
    press({ key: 'Alt', code: 'AltLeft', ...CTRL_ALT })
    release({ key: 'Alt', code: 'AltLeft' })
    expect(press({ key: '€', code: 'KeyE', ...ALT_GR }).ran).toEqual([])
  })

  it('forgets the left Alt key when the window loses the focus before the key goes up', () => {
    press({ key: 'Alt', code: 'AltLeft', altKey: true })
    window.dispatchEvent(new Event('blur'))
    expect(press({ key: '€', code: 'KeyE', ...ALT_GR }).ran).toEqual([])
  })

  it('forgets the left Alt key when a later key press reports no Alt', () => {
    press({ key: 'Alt', code: 'AltLeft', altKey: true })
    press({ key: 'x', code: 'KeyX' })
    expect(press({ key: '€', code: 'KeyE', ...ALT_GR }).ran).toEqual([])
  })
})

describe('activateBindings on Windows with digits', () => {
  it.each([
    ['a US keyboard', '1'],
    ['a French keyboard, which types a digit only with Shift', '&'],
  ])('switches the tab with Ctrl and the digit key of %s', (_name, key) => {
    expect(press({ key, code: 'Digit1', ctrlKey: true }).ran).toEqual(['app.switchToTab1'])
    expect(press({ key, code: 'Digit1', altKey: true }).ran).toEqual(['app.switchToTab1'])
  })

  it('resets the zoom with Ctrl and the 0 key of a French keyboard', () => {
    expect(press({ key: 'à', code: 'Digit0', ctrlKey: true }).ran).toEqual(['app.resetWebviewZoom'])
  })

  it('runs no digit shortcut without Shift when Shift is down', () => {
    expect(press({
      key: '1',
      code: 'Digit1',
      ctrlKey: true,
      shiftKey: true,
    }).ran).toEqual([])
    expect(press({
      key: '!',
      code: 'Digit1',
      altKey: true,
      shiftKey: true,
    }).ran).toEqual([])
  })

  it('leaves the numpad digits to their own bindings', () => {
    expect(press({ key: '1', code: 'Numpad1', ctrlKey: true }).ran).toEqual([])
    // Alt with numpad digits types a character by its code on Windows.
    expect(press({ key: '1', code: 'Numpad1', altKey: true })).toEqual({ ran: [], prevented: false })
    expect(press({ key: '0', code: 'Numpad0', ctrlKey: true }).ran).toEqual(['app.resetWebviewZoom'])
  })

  it('separates the 0 of the digit row from the 0 of the numpad', () => {
    activateBindings(CORE_KEYBINDINGS.filter(b => b.key !== '$mod+Numpad0'), 'core')
    expect(press({ key: '0', code: 'Numpad0', ctrlKey: true }).ran).toEqual([])
    expect(press({ key: '0', code: 'Digit0', ctrlKey: true }).ran).toEqual(['app.resetWebviewZoom'])
  })
})
