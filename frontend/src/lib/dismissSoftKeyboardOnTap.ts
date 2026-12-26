import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { motion } from '~/styles/tokens'
import { monotonicNow } from './monotonicNow'
import { dismissSoftKeyboard, focusElementForSoftKeyboard, isSoftKeyboardTarget, isSoftKeyboardVisible } from './softKeyboard'
import { isInteractiveTerminalWrapper, TERMINAL_HOST_SELECTOR, TERMINAL_KEY_BAR_SELECTOR } from './terminalKeyBar'
import { INPUT_OR_EDITABLE_SELECTOR } from './textInputBehavior'

/**
 * A TAP outside an editor puts the on-screen keyboard away — while a touch or
 * stylus tap on terminal content raises the keyboard when down and keeps it
 * open when up.
 *
 * The keyboard covers half the screen, and reaching for a file or the
 * transcript is the user saying they want to read that surface. WebKit does
 * not blur an editing host for a tap on a plain region, and nothing in this
 * app's path can be blamed for that -- gesture listeners are passive and call
 * no `preventDefault`. So the app states the behaviour itself.
 *
 * MEASURED FROM POINTER EVENTS, not from a `click` handler, which took two
 * taps to fire. Solid delegates `click` to the document, so a container
 * carries no listener of its own, and WebKit's "is this element clickable"
 * heuristic then treats the first tap as a hover and withholds the click
 * until the second. Pointer events have no such rule and fire on the first
 * tap.
 *
 * A tap is short and still. The movement limit is the same slop the
 * long-press on chat rows uses, so a press that cancels the hold cannot still
 * count as a keyboard-dismiss tap. The duration limit keeps a long press
 * out: that gesture belongs to text selection and the quote popover, and the
 * composer it would quote INTO must stay in view.
 *
 * Document-level so every surface shares one recognizer. `dismissSoftKeyboard`
 * is already a no-op when no keyboard is covering the screen, so a desktop
 * click keeps the caret where it was.
 *
 * Terminal taps:
 * - Tapping terminal content never dismisses the soft keyboard; users dismiss
 *   it explicitly with the Hide Keyboard button in `[data-terminal-key-bar]`.
 * - On touch or stylus (`pen`), if the soft keyboard is down or another
 *   element holds focus, focus xterm's helper textarea synchronously inside
 *   `pointerup`. xterm's touch `Gesture` calls `preventDefault()` on
 *   `touchstart` and `touchend` inside `.xterm-screen`, which suppresses the
 *   compatibility `mousedown` that xterm relies on to focus its textarea.
 */

/**
 * Presses that belong to a control or an editor, not to "tap the empty
 * surface".
 *
 * `INPUT_OR_EDITABLE_SELECTOR` is the text-entry group. Tapping inside one of
 * those elements IS typing -- the composer's ProseMirror host, file search --
 * and blurring them would steal the caret the tap just claimed.
 *
 * xterm's invisible cursor-tracking `textarea.xterm-helper-textarea` is
 * exempted below: it sits over the cursor cell inside `.xterm-helpers`, so a
 * finger landing on that cell is tapping terminal content, not a visible
 * editor control.
 *
 * The rest are this gesture's own: a link, a button, a popover, a select, and
 * the mobile terminal key bar (`[data-terminal-key-bar]`). Blurring before
 * their click runs would jump the layout under the finger and miss the action.
 * Do NOT push those into the shared fragment: the other pointer guards each
 * have a different extra set, and a merge would change what they decline.
 */
const OWNED_PRESS_SELECTOR = `a, button, [role="button"], [popover], select, ${TERMINAL_KEY_BAR_SELECTOR}, ${INPUT_OR_EDITABLE_SELECTOR}`
const TERMINAL_HELPER_SELECTOR = 'textarea.xterm-helper-textarea'

function eventElement(event: Event): Element | null {
  const path = typeof event.composedPath === 'function'
    ? event.composedPath()
    : []
  const target = path[0] ?? event.target
  if (target instanceof Element)
    return target
  return target instanceof Node
    ? target.parentElement
    : null
}

/**
 * Resolve every `Element` ancestor along `event`'s propagation path once so
 * both owned-press and terminal-host checks walk the same Shadow-DOM and
 * fallback chain without calling `composedPath()` twice.
 */
function eventPathElements(event: Event): Element[] {
  const path = typeof event.composedPath === 'function'
    ? event.composedPath()
    : []
  if (path.length > 0) {
    const elements: Element[] = []
    for (const node of path) {
      if (node instanceof Element)
        elements.push(node)
    }
    return elements
  }
  const elements: Element[] = []
  for (let el = eventElement(event); el; el = el.parentElement)
    elements.push(el)
  return elements
}

function isOwnedPressElement(el: Element): boolean {
  if (el.matches(TERMINAL_HELPER_SELECTOR))
    return false
  return el.matches(OWNED_PRESS_SELECTOR)
}

function terminalTextareaFromPath(elements: readonly Element[]): HTMLTextAreaElement | null {
  let wrapper: HTMLElement | null = null
  for (const el of elements) {
    if (el instanceof HTMLElement && el.matches(TERMINAL_HOST_SELECTOR)) {
      wrapper = el
      break
    }
  }
  if (!isInteractiveTerminalWrapper(wrapper))
    return null
  const textarea = wrapper.querySelector<HTMLTextAreaElement>(TERMINAL_HELPER_SELECTOR)
  if (!textarea || textarea.disabled || textarea.readOnly)
    return null
  return textarea
}

/**
 * Listen for a short still tap to dismiss the soft keyboard outside editors,
 * while keeping or raising it on touch and stylus taps over terminal content.
 *
 * Returns the disposer. The default root is `document`, which is what the
 * shell attaches; tests pass a smaller root. A dismiss also swallows editor
 * focus until the next primary press, so a surface that focuses an editor on
 * the same tap cannot bring the keyboard straight back.
 */
export function attachDismissSoftKeyboardOnTap(root: EventTarget = document): () => void {
  let tapStart: { pointerId: number, x: number, y: number, at: number, wasEditorFocused: boolean } | null = null
  // Set on a dismiss tap; cleared on the next primary press. While it is
  // set, a focus that the same tap synthesizes after `pointerup` is released
  // so the keyboard stays down.
  let swallowEditorFocus = false

  const onPointerDown = (event: Event) => {
    if (!(event instanceof PointerEvent))
      return
    if (!event.isPrimary) {
      // A second finger turns an in-flight press into a pinch; cancel the tap
      // candidate without clearing any active post-dismiss focus swallow.
      tapStart = null
      return
    }
    swallowEditorFocus = false
    tapStart = {
      pointerId: event.pointerId,
      x: event.clientX,
      y: event.clientY,
      at: monotonicNow(),
      wasEditorFocused: isSoftKeyboardTarget(document.activeElement),
    }
  }

  const onPointerUp = (event: Event) => {
    const start = tapStart
    tapStart = null
    if (!(event instanceof PointerEvent) || !start || event.pointerId !== start.pointerId)
      return
    const movedFar = Math.hypot(event.clientX - start.x, event.clientY - start.y) > PRESS_SLOP_PX
    if (movedFar || monotonicNow() - start.at >= motion.longPress)
      return
    const canFocusTerminal = event.pointerType === 'touch' || event.pointerType === 'pen'
    const canDismissKeyboard = isSoftKeyboardVisible() && start.wasEditorFocused
    if (!canFocusTerminal && !canDismissKeyboard)
      return

    const pathElements = eventPathElements(event)
    if (pathElements.some(isOwnedPressElement))
      return
    const terminalTextarea = terminalTextareaFromPath(pathElements)
    if (terminalTextarea !== null) {
      if (canFocusTerminal && (!isSoftKeyboardVisible() || document.activeElement !== terminalTextarea))
        focusElementForSoftKeyboard(terminalTextarea)
      return
    }
    if (canDismissKeyboard) {
      dismissSoftKeyboard()
      swallowEditorFocus = true
    }
  }

  const onPointerCancel = (event: Event) => {
    if (!(event instanceof PointerEvent))
      return
    if (tapStart && event.pointerId === tapStart.pointerId)
      tapStart = null
  }

  const onFocusIn = (event: Event) => {
    if (!swallowEditorFocus)
      return
    const el = eventElement(event)
    if (!(el instanceof HTMLElement) || !isSoftKeyboardTarget(el))
      return
    el.blur()
  }

  root.addEventListener('pointerdown', onPointerDown)
  root.addEventListener('pointerup', onPointerUp)
  root.addEventListener('pointercancel', onPointerCancel)
  root.addEventListener('focusin', onFocusIn, true)
  return () => {
    root.removeEventListener('pointerdown', onPointerDown)
    root.removeEventListener('pointerup', onPointerUp)
    root.removeEventListener('pointercancel', onPointerCancel)
    root.removeEventListener('focusin', onFocusIn, true)
  }
}
