// @vitest-environment jsdom
// jsdom, because happy-dom answers `getModifierState('AltGraph')` with `altKey`.
import { describe, expect, it, vi } from 'vitest'
import { withDefaultShortcuts } from '~/test-support/defaultShortcuts'
import { setContext } from './context'
import { activateBindings, getBindingsForCommand, slotKeybindings } from './keybindings'

await vi.hoisted(async () => {
  const { stubKeyboardPlatform } = await import('~/test-support/keyboardPlatform')
  stubKeyboardPlatform('mac')
})

const press = withDefaultShortcuts('mac')

describe('activateBindings on macOS', () => {
  it('jumps with Command+J even in a terminal and leaves Control+J to the shell', () => {
    const key = { key: 'j', code: 'KeyJ' }
    expect(press({ ...key, metaKey: true }).ran).toEqual(['app.nextAttentionTab'])
    setContext('terminalFocused', true)
    expect(press({ ...key, metaKey: true }).ran).toEqual(['app.nextAttentionTab'])
    expect(press({ ...key, ctrlKey: true })).toEqual({ ran: [], prevented: false })
    expect(press({ key: 'o', code: 'KeyO', metaKey: true }).prevented).toBe(false)
  })

  it('gives Command+K to the palette and leaves Control+K to the shell', () => {
    setContext('terminalFocused', true)
    const key = { key: 'k', code: 'KeyK' }
    expect(press({ ...key, metaKey: true })).toEqual({ ran: ['app.commandPalette'], prevented: true })
    expect(press({ ...key, ctrlKey: true })).toEqual({ ran: [], prevented: false })
  })

  it('opens the palette ahead of another workspace command assigned Command+K', () => {
    activateBindings(slotKeybindings('workspace', [{ key: '$mod+k', command: 'app.newAgent' }]), 'workspace')
    expect(press({ key: 'k', code: 'KeyK', metaKey: true }).ran).toEqual(['app.commandPalette'])
  })

  it('leaves Option with a digit to the page, because it types a character', () => {
    expect(press({ key: '¡', code: 'Digit1', altKey: true })).toEqual({ ran: [], prevented: false })
    expect(press({ key: '™', code: 'Digit2', altKey: true })).toEqual({ ran: [], prevented: false })
  })

  it.each([
    ['a US keyboard', '1'],
    ['a French keyboard, which types a digit only with Shift', '&'],
  ])('switches the tab with Command and the digit key of %s', (_name, key) => {
    expect(press({ key, code: 'Digit1', metaKey: true }).ran).toEqual(['app.switchToTab1'])
  })

  // Firefox reports the Option key as AltGraph beside Alt.
  it('runs an Option shortcut that a browser reports with AltGraph', () => {
    expect(press({
      key: '´',
      code: 'KeyE',
      metaKey: true,
      altKey: true,
      modifierAltGraph: true,
    }).ran).toEqual(['chat.nextError'])
  })
})

describe('getBindingsForCommand on macOS', () => {
  it('lists no Option key for a tab', () => {
    expect(getBindingsForCommand('app.switchToTab1')).toEqual(['$mod+1'])
  })

  it('lists no Option key for a tab whose Command key the user removed', () => {
    activateBindings(slotKeybindings('workspace', [
      { key: 'Alt+1', command: 'app.switchToTab1', when: 'platform != "mac"' },
    ]), 'workspace')
    expect(getBindingsForCommand('app.switchToTab1')).toEqual([])
  })
})
