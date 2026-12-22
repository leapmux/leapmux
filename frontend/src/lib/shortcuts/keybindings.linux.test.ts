// @vitest-environment jsdom
// jsdom, because happy-dom answers `getModifierState('AltGraph')` with `altKey`.
import { describe, expect, it, vi } from 'vitest'
import { withDefaultShortcuts } from '~/test-support/defaultShortcuts'

await vi.hoisted(async () => {
  const { stubKeyboardPlatform } = await import('~/test-support/keyboardPlatform')
  stubKeyboardPlatform('linux')
})

const press = withDefaultShortcuts('linux')

// Chromium, Firefox, and WebKitGTK report AltGr as AltGraph alone on Linux.
// tinykeys reads AltGraph as Alt there.
describe('activateBindings on Linux', () => {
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
