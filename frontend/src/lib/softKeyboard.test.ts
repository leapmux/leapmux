/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  cancelSoftKeyboardTransfer,
  claimSoftKeyboardTransfer,
  dismissSoftKeyboard,
  focusElementForSoftKeyboard,
  hasPendingSoftKeyboardTransfer,
  isSoftKeyboardTarget,
  isSoftKeyboardVisible,
  primeSoftKeyboardForFocusTransfer,
  setSoftKeyboardVisible,
} from './softKeyboard'

function attach<T extends HTMLElement>(el: T): T {
  document.body.appendChild(el)
  return el
}

const originalMatchMedia = window.matchMedia

function setCoarsePointer(coarse: boolean): void {
  window.matchMedia = ((query: string) => ({
    matches: coarse && query === '(pointer: coarse)',
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    onchange: null,
    dispatchEvent: () => false,
  })) as typeof window.matchMedia
}

afterEach(() => {
  // Module-level state: leave it where a fresh page would.
  cancelSoftKeyboardTransfer()
  setSoftKeyboardVisible(false)
  window.matchMedia = originalMatchMedia
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('isSoftKeyboardTarget', () => {
  it('matches the elements the on-screen keyboard comes up for', () => {
    expect(isSoftKeyboardTarget(document.createElement('input'))).toBe(true)
    expect(isSoftKeyboardTarget(document.createElement('textarea'))).toBe(true)
    for (const spelling of ['true', '', 'plaintext-only']) {
      const host = document.createElement('div')
      host.setAttribute('contenteditable', spelling)
      expect(isSoftKeyboardTarget(host), `contenteditable="${spelling}"`).toBe(true)
    }
  })

  it('does not match an element that takes no typing', () => {
    expect(isSoftKeyboardTarget(null)).toBe(false)
    expect(isSoftKeyboardTarget(document.createElement('button'))).toBe(false)
    expect(isSoftKeyboardTarget(document.createElement('div'))).toBe(false)
    const off = document.createElement('div')
    off.setAttribute('contenteditable', 'false')
    expect(isSoftKeyboardTarget(off)).toBe(false)
  })

  it('does not match a select, a checkbox, or a button input', () => {
    expect(isSoftKeyboardTarget(document.createElement('select'))).toBe(false)
    const checkbox = document.createElement('input')
    checkbox.type = 'checkbox'
    expect(isSoftKeyboardTarget(checkbox)).toBe(false)
    const button = document.createElement('input')
    button.type = 'button'
    expect(isSoftKeyboardTarget(button)).toBe(false)
  })
})

describe('isSoftKeyboardVisible', () => {
  it('starts false and follows what the viewport watcher publishes', () => {
    expect(isSoftKeyboardVisible()).toBe(false)
    setSoftKeyboardVisible(true)
    expect(isSoftKeyboardVisible()).toBe(true)
    setSoftKeyboardVisible(false)
    expect(isSoftKeyboardVisible()).toBe(false)
  })
})

describe('dismissSoftKeyboard', () => {
  it('releases a focused editable while a keyboard covers the screen', () => {
    setSoftKeyboardVisible(true)
    const input = attach(document.createElement('input'))
    input.focus()
    expect(document.activeElement).toBe(input)

    dismissSoftKeyboard()

    expect(document.activeElement).not.toBe(input)
  })

  // The hardware-keyboard case, and the desktop one. A coarse pointer does NOT
  // imply an on-screen keyboard: a tablet with a paired keyboard reports one
  // and shows no keyboard, and dropping the caret there reclaims nothing.
  it('keeps the caret when no keyboard is taking screen space', () => {
    setSoftKeyboardVisible(false)
    const input = attach(document.createElement('input'))
    input.focus()

    dismissSoftKeyboard()

    expect(document.activeElement).toBe(input)
  })

  // It must not steal focus from a control the user just moved to.
  it('leaves focus alone when it sits on something that takes no typing', () => {
    setSoftKeyboardVisible(true)
    const button = attach(document.createElement('button'))
    button.focus()

    dismissSoftKeyboard()

    expect(document.activeElement).toBe(button)
  })

  it('does nothing when nothing holds focus', () => {
    setSoftKeyboardVisible(true)
    expect(() => dismissSoftKeyboard()).not.toThrow()
  })

  it('cancels an active soft-keyboard transfer bridge while a keyboard is visible', () => {
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()
    setSoftKeyboardVisible(true)
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)

    dismissSoftKeyboard()

    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
    expect(document.querySelector('[data-soft-keyboard-bridge]')).toBeNull()
  })
})

describe('focusElementForSoftKeyboard', () => {
  it('focuses an unfocused element with preventScroll', () => {
    const textarea = attach(document.createElement('textarea'))
    const focusSpy = vi.spyOn(textarea, 'focus')
    const blurSpy = vi.spyOn(textarea, 'blur')

    focusElementForSoftKeyboard(textarea)

    expect(blurSpy).not.toHaveBeenCalled()
    expect(focusSpy).toHaveBeenCalledWith({ preventScroll: true })
    expect(document.activeElement).toBe(textarea)
  })

  it('blurs before refocusing when the element already holds focus while the keyboard is hidden', () => {
    setSoftKeyboardVisible(false)
    const textarea = attach(document.createElement('textarea'))
    textarea.focus()
    const order: string[] = []
    const origBlur = textarea.blur.bind(textarea)
    const origFocus = textarea.focus.bind(textarea)
    vi.spyOn(textarea, 'blur').mockImplementation(() => {
      order.push('blur')
      origBlur()
    })
    vi.spyOn(textarea, 'focus').mockImplementation((options?: FocusOptions) => {
      order.push(`focus:${String(options?.preventScroll)}`)
      origFocus(options)
    })

    focusElementForSoftKeyboard(textarea)

    expect(order).toEqual(['blur', 'focus:true'])
    expect(document.activeElement).toBe(textarea)
  })

  it('skips blurring when the soft keyboard is already visible', () => {
    setSoftKeyboardVisible(true)
    const textarea = attach(document.createElement('textarea'))
    textarea.focus()
    const blurSpy = vi.spyOn(textarea, 'blur')

    focusElementForSoftKeyboard(textarea)

    expect(blurSpy).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(textarea)
  })
})

describe('primeSoftKeyboardForFocusTransfer', () => {
  it('does nothing on fine-pointer devices', () => {
    setCoarsePointer(false)
    const cancel = primeSoftKeyboardForFocusTransfer()

    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
    expect(document.querySelector('[data-soft-keyboard-bridge]')).toBeNull()
    expect(() => cancel()).not.toThrow()
  })

  it('mounts and focuses an invisible 16px textarea bridge on coarse-pointer devices', () => {
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()

    const bridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')
    expect(bridge).not.toBeNull()
    expect(bridge!.style.fontSize).toBe('16px')
    expect(document.activeElement).toBe(bridge)
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)
  })

  it('mounts inside the topmost open dialog so modal inertness does not block focus', () => {
    setCoarsePointer(true)
    const lowerDialog = attach(document.createElement('dialog'))
    lowerDialog.setAttribute('open', '')
    const topDialog = attach(document.createElement('dialog'))
    topDialog.setAttribute('open', '')

    primeSoftKeyboardForFocusTransfer()

    expect(lowerDialog.querySelector('[data-soft-keyboard-bridge]')).toBeNull()
    const bridge = topDialog.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')
    expect(bridge).not.toBeNull()
    expect(document.activeElement).toBe(bridge)
  })

  it('transfers focus into the target before removing the bridge', () => {
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()
    const bridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!
    const terminalTextarea = attach(document.createElement('textarea'))

    let activeDuringTransfer: Element | null = null
    let bridgeConnectedDuringTransfer = false
    const claimed = claimSoftKeyboardTransfer(() => {
      activeDuringTransfer = document.activeElement
      bridgeConnectedDuringTransfer = bridge.isConnected
      terminalTextarea.focus({ preventScroll: true })
    })

    expect(claimed).toBe(true)
    expect(activeDuringTransfer).toBe(bridge)
    expect(bridgeConnectedDuringTransfer).toBe(true)
    expect(document.activeElement).toBe(terminalTextarea)
    expect(bridge.isConnected).toBe(false)
    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
  })

  it('returns false from claimSoftKeyboardTransfer when no bridge is pending', () => {
    const focusTarget = vi.fn()
    expect(claimSoftKeyboardTransfer(focusTarget)).toBe(false)
    expect(focusTarget).not.toHaveBeenCalled()
  })

  it('cancels and blurs the bridge when the returned disposer runs', () => {
    setCoarsePointer(true)
    const cancel = primeSoftKeyboardForFocusTransfer()
    const bridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!
    expect(document.activeElement).toBe(bridge)

    cancel()

    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
    expect(bridge.isConnected).toBe(false)
    expect(document.activeElement).not.toBe(bridge)
  })

  it('cancels immediately when focus moves to another interactive element', () => {
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()
    const bridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!
    const button = attach(document.createElement('button'))

    bridge.dispatchEvent(new FocusEvent('blur', { relatedTarget: button }))

    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
    expect(bridge.isConnected).toBe(false)
  })

  it('keeps the handoff claimable during the same turn when a closing dialog blurs to null, then expires on the next task', () => {
    vi.useFakeTimers()
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()
    const bridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!

    bridge.dispatchEvent(new FocusEvent('blur', { relatedTarget: null }))
    expect(bridge.isConnected).toBe(false)
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)

    vi.advanceTimersByTime(0)
    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
  })

  it('expires automatically after the safety timeout if never claimed', () => {
    vi.useFakeTimers()
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)

    vi.advanceTimersByTime(10_000)

    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
    expect(document.querySelector('[data-soft-keyboard-bridge]')).toBeNull()
  })

  it('lets a newer prime supersede an older one without the older disposer cancelling the newer bridge', () => {
    setCoarsePointer(true)
    const cancelFirst = primeSoftKeyboardForFocusTransfer()
    const firstBridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!

    const cancelSecond = primeSoftKeyboardForFocusTransfer()
    const secondBridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!
    expect(firstBridge.isConnected).toBe(false)
    expect(secondBridge).not.toBe(firstBridge)

    cancelFirst()
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)
    expect(secondBridge.isConnected).toBe(true)

    cancelSecond()
    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
  })

  it('detaches the bridge and clears pending state even when focusTarget throws', () => {
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()
    const bridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!

    expect(() => claimSoftKeyboardTransfer(() => {
      throw new Error('focus boom')
    })).toThrow('focus boom')

    expect(bridge.isConnected).toBe(false)
    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
  })

  it('allows claiming in the same turn after a null-relatedTarget blur and clears the blur timer cleanly', () => {
    vi.useFakeTimers()
    setCoarsePointer(true)
    primeSoftKeyboardForFocusTransfer()
    const bridge = document.querySelector<HTMLTextAreaElement>('[data-soft-keyboard-bridge]')!
    const target = attach(document.createElement('textarea'))

    bridge.dispatchEvent(new FocusEvent('blur', { relatedTarget: null }))
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)

    const claimed = claimSoftKeyboardTransfer(() => target.focus())
    expect(claimed).toBe(true)
    expect(document.activeElement).toBe(target)
    expect(hasPendingSoftKeyboardTransfer()).toBe(false)

    // Advancing past the deferred blur timer must not affect the claimed target.
    vi.advanceTimersByTime(0)
    expect(document.activeElement).toBe(target)
  })
})
