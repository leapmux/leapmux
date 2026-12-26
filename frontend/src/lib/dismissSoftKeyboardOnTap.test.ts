/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { motion } from '~/styles/tokens'
import { inputOrEditableHosts, popoverHost } from '~/test-support/embeddedUi'
import { pointerEvent } from '~/test-support/pointer'
import { attachDismissSoftKeyboardOnTap } from './dismissSoftKeyboardOnTap'
import { setSoftKeyboardVisible } from './softKeyboard'

function attach<T extends HTMLElement>(el: T): T {
  document.body.appendChild(el)
  return el
}

function focusedEditor(): HTMLTextAreaElement {
  setSoftKeyboardVisible(true)
  const editor = attach(document.createElement('textarea'))
  editor.focus()
  expect(document.activeElement).toBe(editor)
  return editor
}

function tap(
  target: EventTarget,
  opts: { x?: number, y?: number, pointerId?: number, isPrimary?: boolean, pointerType?: string } = {},
) {
  // Omit unset optional fields rather than passing undefined (exactOptionalPropertyTypes).
  const down = {
    x: opts.x ?? 40,
    y: opts.y ?? 40,
    pointerType: opts.pointerType ?? 'touch',
    ...(opts.pointerId !== undefined
      ? { pointerId: opts.pointerId }
      : {}),
    ...(opts.isPrimary !== undefined
      ? { isPrimary: opts.isPrimary }
      : {}),
  }
  target.dispatchEvent(pointerEvent('pointerdown', down))
  target.dispatchEvent(pointerEvent('pointerup', down))
}

function attachTerminal(opts: { active?: boolean, readOnly?: boolean, disabled?: boolean } = {}) {
  const wrapper = attach(document.createElement('div'))
  wrapper.dataset.terminalId = 'term-1'
  wrapper.dataset.active = opts.active === false
    ? 'false'
    : 'true'
  const xterm = document.createElement('div')
  xterm.className = 'xterm'
  const screen = document.createElement('div')
  screen.className = 'xterm-screen'
  const helpers = document.createElement('div')
  helpers.className = 'xterm-helpers'
  const textarea = document.createElement('textarea')
  textarea.className = 'xterm-helper-textarea'
  if (opts.readOnly)
    textarea.readOnly = true
  if (opts.disabled)
    textarea.disabled = true
  helpers.appendChild(textarea)
  screen.appendChild(helpers)
  xterm.appendChild(screen)
  wrapper.appendChild(xterm)
  return { wrapper, screen, textarea }
}

let stop: (() => void) | undefined

afterEach(() => {
  stop?.()
  stop = undefined
  vi.useRealTimers()
  setSoftKeyboardVisible(false)
  document.body.innerHTML = ''
})

describe('attachDismissSoftKeyboardOnTap', () => {
  it('releases a focused editor on a short still tap on a plain surface', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)

    expect(document.activeElement).not.toBe(editor)
  })

  it('keeps the caret when no keyboard is taking screen space', () => {
    setSoftKeyboardVisible(false)
    const editor = attach(document.createElement('textarea'))
    editor.focus()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)

    expect(document.activeElement).toBe(editor)
  })

  it('keeps the caret when the tap lands inside every text-entry host', () => {
    const editor = focusedEditor()
    stop = attachDismissSoftKeyboardOnTap()

    for (const { label, host, target } of inputOrEditableHosts()) {
      attach(host)
      tap(target)
      expect(document.activeElement, label).toBe(editor)
    }
  })

  it('keeps the caret when the tap lands on a control this gesture owns', () => {
    const editor = focusedEditor()
    stop = attachDismissSoftKeyboardOnTap()

    const own: { label: string, host: HTMLElement, target: Element }[] = []
    for (const tag of ['a', 'button', 'select'] as const) {
      const host = document.createElement(tag)
      own.push({ label: `<${tag}>`, host, target: host })
    }
    const roleButton = document.createElement('div')
    roleButton.setAttribute('role', 'button')
    own.push({ label: '[role="button"]', host: roleButton, target: roleButton })
    const labeled = document.createElement('button')
    const label = document.createElement('span')
    labeled.appendChild(label)
    own.push({ label: 'span inside <button>', host: labeled, target: label })
    own.push(popoverHost())

    for (const { label, host, target } of own) {
      attach(host)
      tap(target)
      expect(document.activeElement, label).toBe(editor)
    }
  })

  it('ignores a press that travelled past the hold slop', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    surface.dispatchEvent(pointerEvent('pointerdown', { x: 40, y: 40, pointerType: 'touch' }))
    surface.dispatchEvent(pointerEvent('pointerup', { x: 40, y: 40 + PRESS_SLOP_PX + 1, pointerType: 'touch' }))

    expect(document.activeElement).toBe(editor)
  })

  it('still dismisses a press that travelled exactly the hold slop', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    surface.dispatchEvent(pointerEvent('pointerdown', { x: 40, y: 40, pointerType: 'touch' }))
    surface.dispatchEvent(pointerEvent('pointerup', { x: 40, y: 40 + PRESS_SLOP_PX, pointerType: 'touch' }))

    expect(document.activeElement).not.toBe(editor)
  })

  it('ignores a press that lasted as long as a long press', () => {
    vi.useFakeTimers({
      toFake: ['performance', 'Date'],
    })
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    surface.dispatchEvent(pointerEvent('pointerdown', { x: 40, y: 40, pointerType: 'touch' }))
    vi.advanceTimersByTime(motion.longPress)
    surface.dispatchEvent(pointerEvent('pointerup', { x: 40, y: 40, pointerType: 'touch' }))

    expect(document.activeElement).toBe(editor)
  })

  it('ignores a secondary finger', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface, { isPrimary: false, pointerId: 2 })

    expect(document.activeElement).toBe(editor)
  })

  it('ignores a pointerup that does not match the press', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    surface.dispatchEvent(pointerEvent('pointerdown', {
      x: 40,
      y: 40,
      pointerId: 1,
      pointerType: 'touch',
    }))
    surface.dispatchEvent(pointerEvent('pointerup', {
      x: 40,
      y: 40,
      pointerId: 2,
      pointerType: 'touch',
    }))

    expect(document.activeElement).toBe(editor)
  })

  it('drops a cancelled press so a later lift does not dismiss', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    stop = attachDismissSoftKeyboardOnTap()

    surface.dispatchEvent(pointerEvent('pointerdown', { x: 40, y: 40, pointerType: 'touch' }))
    surface.dispatchEvent(pointerEvent('pointercancel', { x: 40, y: 40, pointerType: 'touch' }))
    surface.dispatchEvent(pointerEvent('pointerup', { x: 40, y: 40, pointerType: 'touch' }))

    expect(document.activeElement).toBe(editor)
  })

  it('treats a tap on a text node as a tap on its parent', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    const text = document.createTextNode('hello')
    surface.appendChild(text)
    stop = attachDismissSoftKeyboardOnTap()

    tap(text)

    expect(document.activeElement).not.toBe(editor)
  })

  it('stops dismissing after the disposer runs', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    const dispose = attachDismissSoftKeyboardOnTap()
    dispose()

    tap(surface)

    expect(document.activeElement).toBe(editor)
  })

  // A surface can focus an editor from a compatibility `mousedown` or `click`
  // that, on touch, arrives after our `pointerup` dismiss. Swallow that focus
  // so a dismiss tap hides the keyboard instead of hiding it and showing it
  // again.
  it('releases an editor that the same tap focuses after the dismiss', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    const terminalInput = attach(document.createElement('textarea'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)
    expect(document.activeElement).not.toBe(editor)

    terminalInput.focus()
    expect(document.activeElement).not.toBe(terminalInput)
  })

  it('lets an editor take focus on a tap while the keyboard is already down', () => {
    setSoftKeyboardVisible(false)
    const surface = attach(document.createElement('div'))
    const terminalInput = attach(document.createElement('textarea'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)
    terminalInput.focus()

    expect(document.activeElement).toBe(terminalInput)
  })

  it('lets an editor take focus on the next tap after a dismiss', () => {
    const editor = focusedEditor()
    const surface = attach(document.createElement('div'))
    const terminalInput = attach(document.createElement('textarea'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)
    expect(document.activeElement).not.toBe(editor)

    setSoftKeyboardVisible(false)
    tap(surface)
    terminalInput.focus()

    expect(document.activeElement).toBe(terminalInput)
  })

  it('does not swallow later focus after a tap on a control', () => {
    const editor = focusedEditor()
    const button = attach(document.createElement('button'))
    const terminalInput = attach(document.createElement('textarea'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(button)
    expect(document.activeElement).toBe(editor)

    terminalInput.focus()
    expect(document.activeElement).toBe(terminalInput)
  })

  it('does not blur a control that takes focus during the swallow', () => {
    focusedEditor()
    const surface = attach(document.createElement('div'))
    const button = attach(document.createElement('button'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)
    button.focus()

    expect(document.activeElement).toBe(button)
  })

  it('keeps swallowing when a secondary finger lands', () => {
    focusedEditor()
    const surface = attach(document.createElement('div'))
    const terminalInput = attach(document.createElement('textarea'))
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)
    surface.dispatchEvent(pointerEvent('pointerdown', { isPrimary: false, pointerId: 2, pointerType: 'touch' }))
    terminalInput.focus()

    expect(document.activeElement).not.toBe(terminalInput)
  })

  it('stops swallowing focus after the disposer runs', () => {
    focusedEditor()
    const surface = attach(document.createElement('div'))
    const terminalInput = attach(document.createElement('textarea'))
    const dispose = attachDismissSoftKeyboardOnTap()

    tap(surface)
    dispose()
    terminalInput.focus()

    expect(document.activeElement).toBe(terminalInput)
  })

  it('keeps the caret when the tap lands on a [role="button"] control inside an open ShadowRoot', () => {
    const editor = focusedEditor()
    const host = attach(document.createElement('diffs-container'))
    const shadow = host.shadowRoot ?? host.attachShadow({ mode: 'open' })
    const expandBtn = document.createElement('div')
    expandBtn.setAttribute('role', 'button')
    expandBtn.setAttribute('data-expand-button', '')
    const icon = document.createElement('span')
    expandBtn.appendChild(icon)
    shadow.appendChild(expandBtn)
    stop = attachDismissSoftKeyboardOnTap()

    const init: PointerEventInit = {
      pointerType: 'touch',
      pointerId: 1,
      isPrimary: true,
      clientX: 40,
      clientY: 40,
      bubbles: true,
      composed: true,
    }
    icon.dispatchEvent(new PointerEvent('pointerdown', init))
    icon.dispatchEvent(new PointerEvent('pointerup', init))

    expect(document.activeElement).toBe(editor)
  })

  it('keeps terminal focus on repeated touch taps while the keyboard is up and focuses when down', () => {
    const { screen, textarea } = attachTerminal()
    const otherEditor = attach(document.createElement('textarea'))
    stop = attachDismissSoftKeyboardOnTap()

    // Starts with keyboard down: first tap focuses the terminal helper.
    setSoftKeyboardVisible(false)
    tap(screen)
    expect(document.activeElement).toBe(textarea)

    // Keyboard is now up: tapping terminal content keeps the helper focused
    // without blurring or arming focus swallowing.
    setSoftKeyboardVisible(true)
    const events: string[] = []
    textarea.addEventListener('blur', () => events.push('blur'))
    textarea.addEventListener('focus', () => events.push('focus'))
    tap(screen)
    expect(events).toEqual([])
    expect(document.activeElement).toBe(textarea)

    // Focus swallowing was not armed by the terminal tap.
    otherEditor.focus()
    expect(document.activeElement).toBe(otherEditor)
  })

  it('re-triggers focus on touch tap when the terminal textarea stayed focused after OS keyboard dismissal', () => {
    const { screen, textarea } = attachTerminal()
    textarea.focus()
    setSoftKeyboardVisible(false)
    stop = attachDismissSoftKeyboardOnTap()

    const events: string[] = []
    textarea.addEventListener('blur', () => events.push('blur'))
    textarea.addEventListener('focus', () => events.push('focus'))

    tap(screen)

    expect(events).toEqual(['blur', 'focus'])
    expect(document.activeElement).toBe(textarea)
  })

  it('keeps focus when tapping directly on xterm helper textarea while keyboard is up and raises it when down', () => {
    const { textarea } = attachTerminal()
    stop = attachDismissSoftKeyboardOnTap()

    setSoftKeyboardVisible(true)
    textarea.focus()
    tap(textarea)
    expect(document.activeElement).toBe(textarea)

    textarea.blur()
    setSoftKeyboardVisible(false)
    tap(textarea)
    expect(document.activeElement).toBe(textarea)
  })

  it('keeps terminal focus when tapping non-button chrome inside the terminal key bar', () => {
    const { textarea } = attachTerminal()
    const keyBar = attach(document.createElement('div'))
    keyBar.setAttribute('data-terminal-key-bar', '')
    const strip = document.createElement('div')
    const trailing = document.createElement('div')
    keyBar.append(strip, trailing)
    const otherEditor = attach(document.createElement('textarea'))

    setSoftKeyboardVisible(true)
    textarea.focus()
    stop = attachDismissSoftKeyboardOnTap()

    for (const target of [keyBar, strip, trailing]) {
      tap(target)
      expect(document.activeElement).toBe(textarea)
    }

    // Confirm focus swallowing was never armed.
    otherEditor.focus()
    expect(document.activeElement).toBe(otherEditor)
  })

  it('moves focus to a tapped terminal while the keyboard is up and another editor held focus', () => {
    const chatInput = focusedEditor()
    const { screen, textarea } = attachTerminal()
    stop = attachDismissSoftKeyboardOnTap()

    tap(screen)

    expect(document.activeElement).toBe(textarea)
    expect(document.activeElement).not.toBe(chatInput)
  })

  it('still dismisses a focused terminal when tapping a non-terminal surface while the keyboard is up', () => {
    const { textarea } = attachTerminal()
    const surface = attach(document.createElement('div'))
    setSoftKeyboardVisible(true)
    textarea.focus()
    stop = attachDismissSoftKeyboardOnTap()

    tap(surface)
    expect(document.activeElement).not.toBe(textarea)

    // Follow-up focus synthesized on the same tap is swallowed.
    textarea.focus()
    expect(document.activeElement).not.toBe(textarea)
  })

  it('does not intercept mouse clicks on terminal content when the soft keyboard is up or down', () => {
    const { screen, textarea } = attachTerminal()
    stop = attachDismissSoftKeyboardOnTap()

    setSoftKeyboardVisible(false)
    tap(screen, { pointerType: 'mouse' })
    expect(document.activeElement).not.toBe(textarea)

    setSoftKeyboardVisible(true)
    textarea.focus()
    tap(screen, { pointerType: 'mouse' })
    expect(document.activeElement).toBe(textarea)
  })

  it('does not focus a terminal on a touch drag or long press', () => {
    vi.useFakeTimers({
      toFake: ['performance', 'Date'],
    })
    const { screen, textarea } = attachTerminal()
    setSoftKeyboardVisible(false)
    stop = attachDismissSoftKeyboardOnTap()

    // Drag past slop
    screen.dispatchEvent(pointerEvent('pointerdown', { x: 40, y: 40, pointerType: 'touch' }))
    screen.dispatchEvent(pointerEvent('pointerup', { x: 40, y: 40 + PRESS_SLOP_PX + 1, pointerType: 'touch' }))
    expect(document.activeElement).not.toBe(textarea)

    // Long press
    screen.dispatchEvent(pointerEvent('pointerdown', { x: 40, y: 40, pointerType: 'touch' }))
    vi.advanceTimersByTime(motion.longPress)
    screen.dispatchEvent(pointerEvent('pointerup', { x: 40, y: 40, pointerType: 'touch' }))
    expect(document.activeElement).not.toBe(textarea)
  })

  it('cancels an in-flight tap when a second finger lands', () => {
    const { screen, textarea } = attachTerminal()
    setSoftKeyboardVisible(false)
    stop = attachDismissSoftKeyboardOnTap()

    screen.dispatchEvent(pointerEvent('pointerdown', {
      x: 40,
      y: 40,
      pointerId: 1,
      isPrimary: true,
      pointerType: 'touch',
    }))
    screen.dispatchEvent(pointerEvent('pointerdown', {
      x: 80,
      y: 80,
      pointerId: 2,
      isPrimary: false,
      pointerType: 'touch',
    }))
    screen.dispatchEvent(pointerEvent('pointerup', {
      x: 40,
      y: 40,
      pointerId: 1,
      isPrimary: true,
      pointerType: 'touch',
    }))

    expect(document.activeElement).not.toBe(textarea)
  })

  it('does not focus an inactive, disabled, or read-only terminal on touch tap', () => {
    setSoftKeyboardVisible(false)
    stop = attachDismissSoftKeyboardOnTap()

    for (const opts of [
      { active: false },
      { disabled: true },
      { readOnly: true },
    ]) {
      const { screen, textarea } = attachTerminal(opts)
      tap(screen)
      expect(document.activeElement).not.toBe(textarea)
    }
  })

  it('does not focus the terminal when a touch tap lands on a control inside a terminal wrapper', () => {
    const { wrapper, textarea } = attachTerminal()
    const button = document.createElement('button')
    wrapper.appendChild(button)
    const { host: popover, target: popoverTarget } = popoverHost()
    wrapper.appendChild(popover)
    setSoftKeyboardVisible(false)
    stop = attachDismissSoftKeyboardOnTap()

    tap(button)
    expect(document.activeElement).not.toBe(textarea)

    tap(popoverTarget)
    expect(document.activeElement).not.toBe(textarea)
  })

  it('focuses the terminal helper when a touch tap lands on a text node inside terminal content', () => {
    const { screen, textarea } = attachTerminal()
    const text = document.createTextNode('prompt$ ')
    screen.appendChild(text)
    setSoftKeyboardVisible(false)
    stop = attachDismissSoftKeyboardOnTap()

    tap(text)

    expect(document.activeElement).toBe(textarea)
  })

  it('brings focus back to a tapped terminal while the keyboard viewport is still recovering from blur', () => {
    const { screen, textarea } = attachTerminal()
    setSoftKeyboardVisible(true)
    expect(document.activeElement).toBe(document.body)
    stop = attachDismissSoftKeyboardOnTap()

    tap(screen)

    expect(document.activeElement).toBe(textarea)
  })

  it('moves focus to a tapped terminal on stylus (pen) taps while another editor holds focus', () => {
    const chatInput = focusedEditor()
    const { screen, textarea } = attachTerminal()
    stop = attachDismissSoftKeyboardOnTap()

    tap(screen, { pointerType: 'pen' })

    expect(document.activeElement).toBe(textarea)
    expect(document.activeElement).not.toBe(chatInput)
  })

  it('ignores an inert terminal wrapper on touch tap and still dismisses another focused editor', () => {
    const chatInput = focusedEditor()
    const { wrapper, screen, textarea } = attachTerminal()
    wrapper.setAttribute('inert', '')
    stop = attachDismissSoftKeyboardOnTap()

    tap(screen)

    expect(document.activeElement).not.toBe(textarea)
    expect(document.activeElement).not.toBe(chatInput)
  })

  it('skips composedPath traversal on desktop mouse clicks when no soft keyboard is visible', () => {
    const surface = attach(document.createElement('div'))
    setSoftKeyboardVisible(false)
    stop = attachDismissSoftKeyboardOnTap()

    const down = pointerEvent('pointerdown', { pointerType: 'mouse' })
    const up = pointerEvent('pointerup', { pointerType: 'mouse' })
    const composedPathSpy = vi.spyOn(up, 'composedPath')
    surface.dispatchEvent(down)
    surface.dispatchEvent(up)

    expect(composedPathSpy).not.toHaveBeenCalled()
  })

  it('keeps focus without blur-refocus when tapping a terminal that already holds focus with the keyboard up', () => {
    const { screen, textarea } = attachTerminal()
    setSoftKeyboardVisible(true)
    textarea.focus()
    const blurSpy = vi.spyOn(textarea, 'blur')
    const focusSpy = vi.spyOn(textarea, 'focus')
    stop = attachDismissSoftKeyboardOnTap()

    tap(screen)

    expect(blurSpy).not.toHaveBeenCalled()
    expect(focusSpy).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(textarea)
  })
})
