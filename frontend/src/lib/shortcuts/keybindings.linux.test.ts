// @vitest-environment jsdom
// jsdom, because happy-dom answers `getModifierState('AltGraph')` with `altKey`.
import { describe, expect, it, vi } from 'vitest'
import { withDefaultShortcuts } from '~/test-support/defaultShortcuts'
import { setContext } from './context'

await vi.hoisted(async () => {
  const { stubKeyboardPlatform } = await import('~/test-support/keyboardPlatform')
  stubKeyboardPlatform('linux')
})

const press = withDefaultShortcuts('linux')

// Chromium, Firefox, and WebKitGTK report AltGr as AltGraph alone on Linux.
// tinykeys reads AltGraph as Alt there.
describe('activateBindings on Linux', () => {
  it('uses Ctrl+J for attention and adds Shift only inside a terminal', () => {
    const key = { key: 'j', code: 'KeyJ', ctrlKey: true }
    const shifted = { ...key, key: 'J', shiftKey: true }
    expect(press(key).ran).toEqual(['app.nextAttentionTab'])
    expect(press(shifted).prevented).toBe(false)
    setContext('terminalFocused', true)
    expect(press(key)).toEqual({ ran: [], prevented: false })
    expect(press(shifted).ran).toEqual(['app.nextAttentionTab'])
    setContext('dialogOpen', true)
    expect(press(shifted).prevented).toBe(false)
  })

  it('distinguishes Outline from Overview and releases the previous shortcuts', () => {
    const key = { key: 'o', code: 'KeyO', ctrlKey: true }
    expect(press(key).ran).toEqual(['chat.toggleOutline'])
    expect(press({ ...key, shiftKey: true }).ran).toEqual(['app.toggleOverview'])
    expect(press({ ...key, altKey: true }).prevented).toBe(false)
    expect(press({ key: 'M', code: 'KeyM', ctrlKey: true, shiftKey: true }).prevented).toBe(false)
    setContext('terminalFocused', true)
    expect(press(key).prevented).toBe(false)
    expect(press({ ...key, shiftKey: true }).ran).toEqual(['app.toggleOverview'])
  })

  it('leaves AltGr with a page key to the page', () => {
    expect(press({ key: 'PageUp', code: 'PageUp', modifierAltGraph: true })).toEqual({ ran: [], prevented: false })
  })

  it('leaves Ctrl with AltGr and a letter to the page', () => {
    expect(press({
      key: '€',
      code: 'KeyE',
      ctrlKey: true,
      modifierAltGraph: true,
    })).toEqual({ ran: [], prevented: false })
  })

  it('runs an Alt shortcut and a Ctrl+Alt shortcut', () => {
    expect(press({ key: 'PageUp', code: 'PageUp', altKey: true }).ran).toEqual(['app.scrollActiveTabPageUp'])
    expect(press({
      key: 'e',
      code: 'KeyE',
      ctrlKey: true,
      altKey: true,
    }).ran).toEqual(['chat.nextError'])
  })
})
