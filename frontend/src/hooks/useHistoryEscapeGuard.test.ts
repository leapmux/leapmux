import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { deleteContext, setContext } from '~/lib/shortcuts/context'
import { useHistoryEscapeGuard } from './useHistoryEscapeGuard'

function keydown(
  init: KeyboardEventInit & { keyCode?: number },
  target: EventTarget = document.body,
  modifierState?: Record<string, boolean>,
): KeyboardEvent {
  const event = new KeyboardEvent('keydown', {
    bubbles: true,
    cancelable: true,
    ...init,
  })
  if (modifierState) {
    Object.defineProperty(event, 'getModifierState', {
      value: (key: string) => Boolean(modifierState[key]),
    })
  }
  target.dispatchEvent(event)
  return event
}

describe('useHistoryEscapeGuard', () => {
  afterEach(() => {
    deleteContext('platform')
    document.body.innerHTML = ''
  })

  it('prevents default on unhandled host history chords and skips IME events', () => {
    const onBack = vi.fn()
    const onForward = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryEscapeGuard({
        onBack,
        onForward,
        onClosePreferences: vi.fn(),
        isPreferencesTopmost: () => false,
      })
      return d
    })
    onTestFinished(dispose)

    const altLeft = keydown({ key: 'ArrowLeft', altKey: true })
    expect(altLeft.defaultPrevented).toBe(true)
    expect(onBack).not.toHaveBeenCalled()

    const altRight = keydown({ key: 'ArrowRight', altKey: true })
    expect(altRight.defaultPrevented).toBe(true)
    expect(onForward).not.toHaveBeenCalled()

    const browserBack = keydown({ key: 'BrowserBack' })
    expect(browserBack.defaultPrevented).toBe(true)

    const browserForward = keydown({ key: 'BrowserForward' })
    expect(browserForward.defaultPrevented).toBe(true)

    // Alt+ArrowLeft inside an xterm terminal yields to the terminal on non-macOS.
    const termHost = document.createElement('div')
    termHost.className = 'xterm'
    document.body.appendChild(termHost)
    const termAltLeft = keydown({ key: 'ArrowLeft', altKey: true }, termHost)
    expect(termAltLeft.defaultPrevented).toBe(false)
    termHost.remove()

    // IME composing events are untouched.
    const ime = keydown({ key: 'ArrowLeft', altKey: true, isComposing: true })
    expect(ime.defaultPrevented).toBe(false)

    const imeKeyCode = keydown({ key: 'ArrowLeft', altKey: true, keyCode: 229 })
    expect(imeKeyCode.defaultPrevented).toBe(false)
  })

  it('fires navigation for unshifted AltGr+ArrowLeft/Right outside inputs and skips unfocused typing targets', () => {
    const onBack = vi.fn()
    const onForward = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryEscapeGuard({
        onBack,
        onForward,
        onClosePreferences: vi.fn(),
        isPreferencesTopmost: () => false,
      })
      return d
    })
    onTestFinished(dispose)

    // Real AltGr keydown reports `AltGraph` with `altKey: false` and `ctrlKey: false`.
    const backEv = keydown(
      { key: 'ArrowLeft' },
      document.body,
      { AltGraph: true },
    )
    expect(backEv.defaultPrevented).toBe(true)
    expect(onBack).toHaveBeenCalledTimes(1)

    const forwardEv = keydown(
      { key: 'ArrowRight' },
      document.body,
      { AltGraph: true },
    )
    expect(forwardEv.defaultPrevented).toBe(true)
    expect(onForward).toHaveBeenCalledTimes(1)

    // Dispatched on an unfocused input target: prevents browser escape without navigating.
    const input = document.createElement('input')
    document.body.appendChild(input)
    const inputEv = keydown(
      { key: 'ArrowLeft' },
      input,
      { AltGraph: true },
    )
    expect(inputEv.defaultPrevented).toBe(true)
    expect(onBack).toHaveBeenCalledTimes(1)

    // Shifted AltGr+ArrowLeft must not fire navigation.
    const shiftedAltGr = keydown(
      { key: 'ArrowLeft', shiftKey: true },
      document.body,
      { AltGraph: true },
    )
    expect(shiftedAltGr.defaultPrevented).toBe(false)
    expect(onBack).toHaveBeenCalledTimes(1)

    // AltGr+ArrowLeft inside an xterm terminal must not navigate.
    const xterm = document.createElement('div')
    xterm.className = 'xterm'
    document.body.appendChild(xterm)
    keydown({ key: 'ArrowLeft' }, xterm, { AltGraph: true })
    expect(onBack).toHaveBeenCalledTimes(1)
  })

  it('closes topmost Preferences on unhandled Back unless a menu popover is open', () => {
    const onClosePreferences = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryEscapeGuard({
        onBack: vi.fn(),
        onForward: vi.fn(),
        onClosePreferences,
        isPreferencesTopmost: () => true,
      })
      return d
    })
    onTestFinished(dispose)

    // Open menu popover over Preferences consumes silently.
    const menu = document.createElement('menu')
    menu.setAttribute('popover', 'auto')
    document.body.appendChild(menu)
    menu.showPopover()

    const overPopover = keydown({ key: 'ArrowLeft', altKey: true })
    expect(overPopover.defaultPrevented).toBe(true)
    expect(onClosePreferences).not.toHaveBeenCalled()

    menu.remove()

    // Without popover, closes topmost Preferences on Back.
    const closePrefs = keydown({ key: 'ArrowLeft', altKey: true })
    expect(closePrefs.defaultPrevented).toBe(true)
    expect(onClosePreferences).toHaveBeenCalledTimes(1)
  })

  it('prevents default on macOS Meta+BracketLeft/Right chords, closes topmost Preferences on Back, and ignores non-macOS Alt/AltGr chords', () => {
    setContext('platform', 'mac')
    const onBack = vi.fn()
    const onForward = vi.fn()
    const onClosePreferences = vi.fn()
    let preferencesTopmost = false

    const dispose = createRoot((d) => {
      useHistoryEscapeGuard({
        onBack,
        onForward,
        onClosePreferences,
        isPreferencesTopmost: () => preferencesTopmost,
      })
      return d
    })
    onTestFinished(dispose)

    // Without Preferences open, Meta+BracketLeft/Right prevent default and consume silently.
    const metaBracketLeft = keydown({ key: '[', code: 'BracketLeft', metaKey: true })
    expect(metaBracketLeft.defaultPrevented).toBe(true)
    expect(onBack).not.toHaveBeenCalled()
    expect(onClosePreferences).not.toHaveBeenCalled()

    const metaBracketRight = keydown({ key: ']', code: 'BracketRight', metaKey: true })
    expect(metaBracketRight.defaultPrevented).toBe(true)
    expect(onForward).not.toHaveBeenCalled()

    // With Preferences topmost, Meta+BracketLeft closes Preferences without calling onBack;
    // Meta+BracketRight prevents default without closing Preferences.
    preferencesTopmost = true
    const closeViaMetaBracketLeft = keydown({ key: '[', code: 'BracketLeft', metaKey: true })
    expect(closeViaMetaBracketLeft.defaultPrevented).toBe(true)
    expect(onClosePreferences).toHaveBeenCalledTimes(1)
    expect(onBack).not.toHaveBeenCalled()

    const forwardOverPrefs = keydown({ key: ']', code: 'BracketRight', metaKey: true })
    expect(forwardOverPrefs.defaultPrevented).toBe(true)
    expect(onClosePreferences).toHaveBeenCalledTimes(1)
    expect(onForward).not.toHaveBeenCalled()

    // Non-macOS Alt+ArrowLeft and AltGr+ArrowLeft are untouched on macOS.
    preferencesTopmost = false
    const altLeft = keydown({ key: 'ArrowLeft', altKey: true })
    expect(altLeft.defaultPrevented).toBe(false)

    const altGrLeft = keydown({ key: 'ArrowLeft' }, document.body, { AltGraph: true })
    expect(altGrLeft.defaultPrevented).toBe(false)
    expect(onBack).not.toHaveBeenCalled()
  })

  it('prevents host browser escape without navigating while OverviewOverlay blocks navigation', () => {
    let blocked = true
    const onBack = vi.fn()
    const onForward = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryEscapeGuard({
        onBack,
        onForward,
        onClosePreferences: vi.fn(),
        isPreferencesTopmost: () => false,
        isNavigationBlocked: () => blocked,
      })
      return d
    })
    onTestFinished(dispose)

    const altGrBack = keydown({ key: 'ArrowLeft' }, document.body, { AltGraph: true })
    expect(altGrBack.defaultPrevented).toBe(true)
    expect(onBack).not.toHaveBeenCalled()

    const altLeft = keydown({ key: 'ArrowLeft', altKey: true })
    expect(altLeft.defaultPrevented).toBe(true)
    expect(onBack).not.toHaveBeenCalled()

    blocked = false
    const unblockedAltGr = keydown({ key: 'ArrowRight' }, document.body, { AltGraph: true })
    expect(unblockedAltGr.defaultPrevented).toBe(true)
    expect(onForward).toHaveBeenCalledTimes(1)
  })

  it('respects getContext(isFirefoxWeb) when deciding whether to intercept BrowserBack', () => {
    setContext('platform', 'linux')
    setContext('isFirefoxWeb', true)
    const dispose = createRoot((d) => {
      useHistoryEscapeGuard({
        onBack: vi.fn(),
        onForward: vi.fn(),
        onClosePreferences: vi.fn(),
        isPreferencesTopmost: () => false,
      })
      return d
    })
    onTestFinished(dispose)

    const browserBack = keydown({ key: 'BrowserBack' })
    expect(browserBack.defaultPrevented).toBe(false)
  })
})
