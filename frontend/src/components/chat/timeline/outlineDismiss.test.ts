import type { OutlineDismissController } from './outlineDismiss'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { pointerEvent } from '~/test-support/pointer'
import { createOutlineDismiss } from './outlineDismiss'

describe('createOutlineDismiss', () => {
  afterEach(() => {
    document.body.replaceChildren()
  })

  function mountFixture(withScrim = false) {
    const section = document.createElement('section')
    section.tabIndex = -1
    const innerBtn = document.createElement('button')
    section.append(innerBtn)

    const outsideBtn = document.createElement('button')
    const scrim = withScrim
      ? document.createElement('div')
      : undefined
    if (scrim)
      document.body.append(scrim)
    document.body.append(section, outsideBtn)

    const onClose = vi.fn()
    let controller!: OutlineDismissController
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      controller = createOutlineDismiss({
        sectionEl: () => section,
        scrimEl: () => scrim,
        onClose,
      })
    })
    return {
      section,
      innerBtn,
      outsideBtn,
      scrim,
      onClose,
      controller,
      dispose,
    }
  }

  it('dismisses on outside pointerdown and focusin while ignoring interior events', () => {
    const { innerBtn, outsideBtn, onClose, dispose } = mountFixture()
    try {
      innerBtn.dispatchEvent(pointerEvent('pointerdown'))
      innerBtn.focus()
      expect(onClose).not.toHaveBeenCalled()

      outsideBtn.dispatchEvent(pointerEvent('pointerdown'))
      expect(onClose).toHaveBeenCalledTimes(1)
      expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

      outsideBtn.focus()
      expect(onClose).toHaveBeenCalledTimes(2)
      expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })
    }
    finally {
      dispose()
    }
  })

  it('absorbs primary scrim presses for onScrimClick while dismissing non-primary presses and drag-off', () => {
    const { scrim, outsideBtn, onClose, controller, dispose } = mountFixture(true)
    try {
      // Primary press stays open until onScrimClick closes with default focus restoration.
      scrim!.dispatchEvent(pointerEvent('pointerdown', { button: 0, isPrimary: true, pointerId: 1 }))
      expect(onClose).not.toHaveBeenCalled()
      controller.onScrimClick()
      expect(onClose).toHaveBeenCalledTimes(1)
      expect(onClose).toHaveBeenLastCalledWith()

      // Secondary button and secondary touch dismiss immediately without restoring focus.
      onClose.mockClear()
      scrim!.dispatchEvent(pointerEvent('pointerdown', { button: 2, isPrimary: true, pointerId: 2 }))
      scrim!.dispatchEvent(pointerEvent('pointerdown', { button: 0, isPrimary: false, pointerId: 3 }))
      expect(onClose).toHaveBeenCalledTimes(2)
      expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

      // Drag-off, pointercancel, contextmenu, and window blur dismiss an active scrim press.
      onClose.mockClear()
      scrim!.dispatchEvent(pointerEvent('pointerdown', { button: 0, isPrimary: true, pointerId: 4 }))
      outsideBtn.dispatchEvent(pointerEvent('pointerup', { pointerId: 4 }))
      expect(onClose).toHaveBeenCalledTimes(1)

      scrim!.dispatchEvent(pointerEvent('pointerdown', { button: 0, isPrimary: true, pointerId: 5 }))
      scrim!.dispatchEvent(pointerEvent('pointercancel', { pointerId: 5 }))
      expect(onClose).toHaveBeenCalledTimes(2)

      scrim!.dispatchEvent(pointerEvent('pointerdown', { button: 0, isPrimary: true, pointerId: 6 }))
      window.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))
      expect(onClose).toHaveBeenCalledTimes(3)

      scrim!.dispatchEvent(pointerEvent('pointerdown', { button: 0, isPrimary: true, pointerId: 7 }))
      window.dispatchEvent(new Event('blur'))
      expect(onClose).toHaveBeenCalledTimes(4)
    }
    finally {
      dispose()
    }
  })

  it('handles Escape, Tab leaving the document, IME guards, and listener cleanup on dispose', () => {
    const { outsideBtn, onClose, controller, dispose } = mountFixture()

    // IME composition keys are ignored.
    controller.onKeyDown(new KeyboardEvent('keydown', { key: 'Escape', isComposing: true }))
    controller.onKeyDown(new KeyboardEvent('keydown', { key: 'Tab', isComposing: true }))
    controller.onFocusOut(new FocusEvent('focusout', { relatedTarget: null }))
    expect(onClose).not.toHaveBeenCalled()

    // Escape closes with default focus restoration and cancels default/propagation.
    const esc = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    const stopSpy = vi.spyOn(esc, 'stopPropagation')
    controller.onKeyDown(esc)
    expect(esc.defaultPrevented).toBe(true)
    expect(stopSpy).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith()

    // Tab followed by focusout to null dismisses outside; focusout to a node does not.
    onClose.mockClear()
    controller.onKeyDown(new KeyboardEvent('keydown', { key: 'Tab' }))
    controller.onFocusOut(new FocusEvent('focusout', { relatedTarget: outsideBtn }))
    expect(onClose).not.toHaveBeenCalled()

    controller.onKeyDown(new KeyboardEvent('keydown', { key: 'Tab' }))
    controller.onFocusOut(new FocusEvent('focusout', { relatedTarget: null }))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Disposal detaches document capture listeners.
    onClose.mockClear()
    dispose()
    outsideBtn.dispatchEvent(pointerEvent('pointerdown'))
    outsideBtn.focus()
    expect(onClose).not.toHaveBeenCalled()
  })
})
