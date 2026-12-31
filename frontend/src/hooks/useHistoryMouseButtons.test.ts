import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { useHistoryMouseButtons } from './useHistoryMouseButtons'

function dispatchMouse(type: 'mousedown' | 'mouseup' | 'auxclick', button: number, target: EventTarget = window): MouseEvent {
  const event = new MouseEvent(type, { button, bubbles: true, cancelable: true })
  target.dispatchEvent(event)
  return event
}

describe('useHistoryMouseButtons', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('prevents default and stops propagation on both mousedown and mouseup for buttons 3 and 4 including synthetic events', () => {
    const onBack = vi.fn()
    const onForward = vi.fn()
    const onClosePreferences = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryMouseButtons({
        onBack,
        onForward,
        onClosePreferences,
        isPreferencesTopmost: () => false,
      })
      return d
    })
    onTestFinished(dispose)

    const child = document.createElement('div')
    document.body.appendChild(child)
    const childListener = vi.fn()
    child.addEventListener('mousedown', childListener)

    const down3 = dispatchMouse('mousedown', 3, child)
    const up3 = dispatchMouse('mouseup', 3, child)
    const aux3 = dispatchMouse('auxclick', 3, child)

    expect(down3.isTrusted).toBeFalsy()
    expect(down3.defaultPrevented).toBe(true)
    expect(up3.defaultPrevented).toBe(true)
    expect(aux3.defaultPrevented).toBe(true)
    expect(childListener).not.toHaveBeenCalled()
    expect(onBack).toHaveBeenCalledTimes(1)
    expect(onForward).not.toHaveBeenCalled()

    const down4 = dispatchMouse('mousedown', 4, child)
    const up4 = dispatchMouse('mouseup', 4, child)
    expect(down4.defaultPrevented).toBe(true)
    expect(up4.defaultPrevented).toBe(true)
    expect(onForward).toHaveBeenCalledTimes(1)

    dispose()
  })

  it('ignores buttons 0, 1, and 2', () => {
    const onBack = vi.fn()
    const onForward = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryMouseButtons({
        onBack,
        onForward,
        onClosePreferences: vi.fn(),
        isPreferencesTopmost: () => false,
      })
      return d
    })
    onTestFinished(dispose)

    for (const button of [0, 1, 2]) {
      const ev = dispatchMouse('mousedown', button)
      expect(ev.defaultPrevented).toBe(false)
    }
    expect(onBack).not.toHaveBeenCalled()
    expect(onForward).not.toHaveBeenCalled()
    dispose()
  })

  it('closes topmost Preferences on Back unless a menu popover is open, and consumes silently on other dialogs', () => {
    let prefsTopmost = true
    const onBack = vi.fn()
    const onForward = vi.fn()
    const onClosePreferences = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryMouseButtons({
        onBack,
        onForward,
        onClosePreferences,
        isPreferencesTopmost: () => prefsTopmost,
      })
      return d
    })
    onTestFinished(dispose)

    // Open menu popover over Preferences: consumes silently without closing Preferences.
    const menu = document.createElement('menu')
    menu.setAttribute('popover', 'auto')
    document.body.appendChild(menu)
    menu.showPopover()

    const downOverPopover = dispatchMouse('mousedown', 3)
    dispatchMouse('mouseup', 3)
    expect(downOverPopover.defaultPrevented).toBe(true)
    expect(onClosePreferences).not.toHaveBeenCalled()
    expect(onBack).not.toHaveBeenCalled()

    menu.remove()

    // Preferences topmost without popover: closes Preferences on Back.
    dispatchMouse('mousedown', 3)
    dispatchMouse('mouseup', 3)
    expect(onClosePreferences).toHaveBeenCalledTimes(1)
    expect(onBack).not.toHaveBeenCalled()

    // Another open modal dialog (<dialog open> or [role="dialog"]): consumes silently.
    prefsTopmost = false
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    document.body.appendChild(dialog)
    const downOnDialog = dispatchMouse('mousedown', 3)
    dispatchMouse('mouseup', 3)
    expect(downOnDialog.defaultPrevented).toBe(true)
    expect(onBack).not.toHaveBeenCalled()
    expect(onClosePreferences).toHaveBeenCalledTimes(1)

    dispose()
  })

  it('blocks navigation when a full-workspace overlay such as OverviewOverlay is open while still preventing browser escape', () => {
    let blocked = true
    let prefsTopmost = false
    const onBack = vi.fn()
    const onForward = vi.fn()
    const onClosePreferences = vi.fn()
    const dispose = createRoot((d) => {
      useHistoryMouseButtons({
        onBack,
        onForward,
        onClosePreferences,
        isPreferencesTopmost: () => prefsTopmost,
        isNavigationBlocked: () => blocked,
      })
      return d
    })
    onTestFinished(dispose)

    const down3 = dispatchMouse('mousedown', 3)
    const up3 = dispatchMouse('mouseup', 3)
    expect(down3.defaultPrevented).toBe(true)
    expect(up3.defaultPrevented).toBe(true)
    expect(onBack).not.toHaveBeenCalled()

    const down4 = dispatchMouse('mousedown', 4)
    dispatchMouse('mouseup', 4)
    expect(down4.defaultPrevented).toBe(true)
    expect(onForward).not.toHaveBeenCalled()

    // Preferences opened on top of Overview still closes on Back.
    prefsTopmost = true
    dispatchMouse('mousedown', 3)
    dispatchMouse('mouseup', 3)
    expect(onClosePreferences).toHaveBeenCalledTimes(1)
    expect(onBack).not.toHaveBeenCalled()

    // Closing Overview restores normal Back navigation.
    prefsTopmost = false
    blocked = false
    dispatchMouse('mousedown', 3)
    dispatchMouse('mouseup', 3)
    expect(onBack).toHaveBeenCalledTimes(1)
  })
})
