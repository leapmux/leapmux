import type { UserKeybindingOverride } from '~/lib/shortcuts/types'
import { cleanup, renderHook } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { resetContext } from '~/lib/shortcuts/context'
import { getShortcutHintsText } from '~/lib/shortcuts/display'
import { activateBindings, slotKeybindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { useCoreShortcutOverrides, useCoreShortcuts } from './useCoreShortcuts'

const bridge = vi.hoisted(() => ({
  isTauriApp: () => true,
  openWebInspector: vi.fn(),
  quitApp: vi.fn(),
  resetWebviewZoom: vi.fn(),
  setMenuItemAccelerator: vi.fn(),
  zoomInWebview: vi.fn(),
  zoomOutWebview: vi.fn(),
}))

vi.mock('~/api/platformBridge', () => bridge)

await vi.hoisted(async () => {
  const { stubKeyboardPlatform } = await import('~/test-support/keyboardPlatform')
  stubKeyboardPlatform('mac')
})

function press(init: KeyboardEventInit): void {
  window.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }))
}

/** The accelerator that the native menu shows now for one item. */
function accelerator(itemId: string): unknown {
  return bridge.setMenuItemAccelerator.mock.calls.findLast(([id]) => id === itemId)?.[1]
}

afterEach(() => {
  cleanup()
  unbindAll()
  resetContext()
  vi.clearAllMocks()
})

describe('useCoreShortcuts', () => {
  it('binds the default keys and shows them in the native menu', () => {
    renderHook(() => useCoreShortcuts())
    press({ key: 'q', code: 'KeyQ', metaKey: true })
    press({ key: 'F12', code: 'F12' })
    expect(bridge.quitApp).toHaveBeenCalledTimes(1)
    expect(bridge.openWebInspector).toHaveBeenCalledTimes(1)
    expect(accelerator('quit-app')).toBe('CmdOrCtrl+KeyQ')
    expect(accelerator('open-web-inspector')).toBe('CmdOrCtrl+Alt+KeyI')
  })
})

describe('useCoreShortcutOverrides', () => {
  function mount(initial: UserKeybindingOverride[] = []) {
    const [overrides, setOverrides] = createSignal(initial)
    renderHook(() => useCoreShortcuts())
    const preferences = renderHook(() => useCoreShortcutOverrides(overrides))
    return { setOverrides, unmountPreferences: preferences.cleanup }
  }

  it('replaces the default key of a command, also in the hints and the native menu', () => {
    const { setOverrides } = mount()
    setOverrides([
      { key: '$mod+Shift+q', command: 'app.quit' },
    ])

    press({ key: 'q', code: 'KeyQ', metaKey: true })
    expect(bridge.quitApp).not.toHaveBeenCalled()
    press({
      key: 'Q',
      code: 'KeyQ',
      metaKey: true,
      shiftKey: true,
    })
    expect(bridge.quitApp).toHaveBeenCalledTimes(1)
    expect(getShortcutHintsText('app.quit')).toBe('⇧⌘Q')
    expect(accelerator('quit-app')).toBe('CmdOrCtrl+Shift+KeyQ')
  })

  it('takes away one default key and keeps the other one', () => {
    mount([
      { key: 'F12', command: 'app.openWebInspector', when: 'isDesktop' },
    ])
    press({
      key: 'i',
      code: 'KeyI',
      metaKey: true,
      altKey: true,
    })
    expect(bridge.openWebInspector).not.toHaveBeenCalled()
    press({ key: 'F12', code: 'F12' })
    expect(bridge.openWebInspector).toHaveBeenCalledTimes(1)
    expect(accelerator('open-web-inspector')).toBe('F12')
  })

  it('takes the accelerator from the native menu when a command has no key', () => {
    mount([
      { key: '', command: 'app.quit' },
    ])
    press({ key: 'q', code: 'KeyQ', metaKey: true })
    expect(bridge.quitApp).not.toHaveBeenCalled()
    expect(accelerator('quit-app')).toBeUndefined()
    expect(getShortcutHintsText('app.quit')).toBeUndefined()
  })

  it('binds an override of a core command only once', () => {
    const overrides = [
      { key: 'F9', command: 'app.zoomInWebview' },
    ]
    mount(overrides)
    activateBindings(slotKeybindings('workspace', overrides), 'workspace')
    press({ key: 'F9', code: 'F9' })
    expect(bridge.zoomInWebview).toHaveBeenCalledTimes(1)
  })

  it('brings the default keys back when the preferences unmount', () => {
    const { unmountPreferences } = mount([
      { key: '', command: 'app.quit' },
    ])
    unmountPreferences()
    press({ key: 'q', code: 'KeyQ', metaKey: true })
    expect(bridge.quitApp).toHaveBeenCalledTimes(1)
    expect(accelerator('quit-app')).toBe('CmdOrCtrl+KeyQ')
  })
})
