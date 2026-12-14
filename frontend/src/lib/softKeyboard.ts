import { isTextEntryElement } from './textInputBehavior'

/**
 * The soft-keyboard facts and focus-transfer helpers, shared by the layout that
 * reacts to the keyboard (`~/hooks/useVisualViewportInset`), the tap recognizer
 * (`~/lib/dismissSoftKeyboardOnTap`), and the terminal open/focus paths.
 *
 * One definition of "the on-screen keyboard comes up for this", because the
 * layout deciding the keyboard is up and the controls deciding to show or
 * release it must never disagree about which elements count.
 */

/**
 * Whether the on-screen keyboard comes up for this element.
 *
 * The same set as `isTextEntryElement`: a SELECT and a non-text INPUT open a
 * picker or a control, not a keyboard.
 */
export function isSoftKeyboardTarget(el: Element | null): boolean {
  return isTextEntryElement(el)
}

/**
 * Whether the primary pointer is coarse (touch phones and tablets).
 *
 * Used only to restrict mobile-only keyboard priming (the focus-transfer bridge)
 * so desktop flows never create a hidden textarea during async tab creation.
 * Never used to decide whether a keyboard is currently covering the screen:
 * a tablet with a hardware keyboard still reports a coarse pointer.
 */
export function isCoarsePointerDevice(): boolean {
  return typeof window !== 'undefined'
    && typeof window.matchMedia === 'function'
    && window.matchMedia('(pointer: coarse)').matches
}

/**
 * Whether an on-screen keyboard is currently covering part of the screen.
 *
 * MEASURED, never inferred from the device. `(pointer: coarse)` says a finger
 * is the primary pointer, which is NOT the same question: a phone or tablet
 * paired with a hardware keyboard reports a coarse pointer and shows no
 * on-screen keyboard at all, and releasing focus there would take the caret
 * away mid-flow and reclaim nothing. Only a viewport that actually lost height
 * proves a keyboard is in the way.
 *
 * `useVisualViewportInset` owns the measurement and publishes it here, because
 * it is the one place that holds the no-keyboard baseline every shrink is
 * measured against. A module-level fact rather than a prop, for the same
 * reason the viewport's size and place go out as CSS custom properties: there
 * is one viewport, and the composer is many layers below the shell that
 * watches it.
 */
let softKeyboardVisible = false

/** Publish the measured keyboard state. Called only by `useVisualViewportInset`. */
export function setSoftKeyboardVisible(visible: boolean): void {
  softKeyboardVisible = visible
}

/** Whether an on-screen keyboard is currently taking screen space. */
export function isSoftKeyboardVisible(): boolean {
  return softKeyboardVisible
}

/**
 * Focus an editable element synchronously inside a touch gesture so the mobile
 * browser raises its on-screen keyboard.
 *
 * When the keyboard is already down while `el` still holds focus (for example,
 * after the user hid the keyboard with the Android system button or after a
 * programmatic focus outside a user gesture), a bare `el.focus()` is a no-op
 * and leaves the keyboard hidden. Blurring first forces a fresh focus
 * transition inside the gesture.
 */
export function focusElementForSoftKeyboard(el: HTMLElement): void {
  if (!isSoftKeyboardVisible() && document.activeElement === el)
    el.blur()
  el.focus({ preventScroll: true })
}

/**
 * Maximum lifetime for an unclaimed focus-transfer bridge.
 *
 * Callers cancel explicitly on failure or non-activation; this cap ensures an
 * abandoned bridge can never linger in the DOM if a caller drops its handle.
 */
const SOFT_KEYBOARD_BRIDGE_TIMEOUT_MS = 10_000

interface ActiveSoftKeyboardBridge {
  textarea: HTMLTextAreaElement
  onBlur: (event: FocusEvent) => void
  expiryTimer: ReturnType<typeof setTimeout>
  blurClearTimer: ReturnType<typeof setTimeout> | undefined
}

let activeBridge: ActiveSoftKeyboardBridge | null = null

function topOpenModalDialog(): HTMLDialogElement | null {
  const dialogs = document.querySelectorAll<HTMLDialogElement>('dialog[open]')
  return dialogs.length > 0
    ? dialogs[dialogs.length - 1] ?? null
    : null
}

function teardownBridge(bridge: ActiveSoftKeyboardBridge, blurIfFocused: boolean): void {
  if (activeBridge === bridge)
    activeBridge = null
  clearTimeout(bridge.expiryTimer)
  if (bridge.blurClearTimer !== undefined) {
    clearTimeout(bridge.blurClearTimer)
    bridge.blurClearTimer = undefined
  }
  bridge.textarea.removeEventListener('blur', bridge.onBlur)
  if (blurIfFocused && document.activeElement === bridge.textarea)
    bridge.textarea.blur()
  bridge.textarea.remove()
}

/** Cancel any pending soft-keyboard focus-transfer bridge. */
export function cancelSoftKeyboardTransfer(): void {
  if (activeBridge)
    teardownBridge(activeBridge, true)
}

/**
 * Whether a coarse-pointer user gesture primed the soft keyboard for an
 * upcoming editable that has not mounted yet.
 */
export function hasPendingSoftKeyboardTransfer(): boolean {
  return activeBridge !== null
}

/**
 * Capture the synchronous user gesture on a coarse-pointer device so mobile
 * browsers (iOS Safari, Android Chrome) raise the on-screen keyboard while an
 * asynchronous terminal open or workspace switch is in flight.
 *
 * Mobile WebKit refuses to raise the keyboard for a `.focus()` called after an
 * `await` or animation frame. Focusing a temporary invisible `<textarea>`
 * synchronously inside the tap or click raises the keyboard immediately; once
 * the target terminal mounts, `claimSoftKeyboardTransfer` moves focus straight
 * from the bridge to xterm's helper textarea so the keyboard stays open.
 *
 * Returns a disposer that cancels this specific bridge if the open fails or is
 * superseded. No-op on fine-pointer devices.
 */
export function primeSoftKeyboardForFocusTransfer(): () => void {
  if (typeof document === 'undefined' || !document.body || !isCoarsePointerDevice())
    return () => {}

  // A new open supersedes any earlier unclaimed bridge.
  cancelSoftKeyboardTransfer()

  const textarea = document.createElement('textarea')
  textarea.dataset.softKeyboardBridge = ''
  textarea.setAttribute('aria-hidden', 'true')
  textarea.tabIndex = -1
  textarea.setAttribute('autocomplete', 'off')
  textarea.setAttribute('autocorrect', 'off')
  textarea.setAttribute('autocapitalize', 'off')
  textarea.spellcheck = false
  // Keep inside the viewport and at 16px so iOS Safari raises the keyboard
  // without auto-zooming or scrolling the page.
  textarea.style.position = 'fixed'
  textarea.style.top = '0'
  textarea.style.left = '0'
  textarea.style.width = '1px'
  textarea.style.height = '1px'
  textarea.style.padding = '0'
  textarea.style.border = '0'
  textarea.style.margin = '0'
  textarea.style.opacity = '0'
  textarea.style.pointerEvents = 'none'
  textarea.style.resize = 'none'
  textarea.style.overflow = 'hidden'
  textarea.style.fontSize = '16px'

  // Mount inside an open modal `<dialog>` when one is active; `showModal()`
  // makes everything outside it inert and would cause `.focus()` to fail.
  const host = topOpenModalDialog() ?? document.body
  host.appendChild(textarea)

  const bridge: ActiveSoftKeyboardBridge = {
    textarea,
    onBlur: (event: FocusEvent) => {
      if (activeBridge !== bridge)
        return
      textarea.removeEventListener('blur', bridge.onBlur)
      textarea.remove()
      // During `blur`, `document.activeElement` is still `document.body`;
      // `relatedTarget` identifies the element taking focus, when there is one.
      const next = event.relatedTarget
      // If focus moved to another real element, the user intentionally moved
      // elsewhere — cancel immediately. If focus fell back to body/document
      // (for example, a modal dialog closing in the same Solid batch that
      // mounts the new terminal), keep the handoff window open until the next
      // macrotask so the sibling mount can still claim it.
      if (next instanceof Element && next !== document.body && next !== document.documentElement && next !== textarea) {
        teardownBridge(bridge, false)
        return
      }
      bridge.blurClearTimer = setTimeout(() => {
        if (activeBridge === bridge)
          teardownBridge(bridge, false)
      }, 0)
    },
    expiryTimer: setTimeout(() => {
      if (activeBridge === bridge)
        teardownBridge(bridge, true)
    }, SOFT_KEYBOARD_BRIDGE_TIMEOUT_MS),
    blurClearTimer: undefined,
  }

  activeBridge = bridge
  textarea.addEventListener('blur', bridge.onBlur)
  textarea.focus({ preventScroll: true })

  return () => {
    if (activeBridge === bridge)
      teardownBridge(bridge, true)
  }
}

/**
 * Transfer focus from an active soft-keyboard bridge into the real editable.
 *
 * Calls `focusTarget()` BEFORE detaching the bridge so focus moves directly
 * between editables without dropping to `document.body` in between. Returns
 * `true` when a pending bridge was claimed.
 */
export function claimSoftKeyboardTransfer(focusTarget: () => void): boolean {
  const bridge = activeBridge
  if (!bridge)
    return false
  // Detach listeners and timers first so `focusTarget()` moving focus away from
  // the bridge does not re-enter `onBlur`, while keeping the bridge element in
  // the DOM until after `focusTarget()` completes.
  activeBridge = null
  clearTimeout(bridge.expiryTimer)
  if (bridge.blurClearTimer !== undefined) {
    clearTimeout(bridge.blurClearTimer)
    bridge.blurClearTimer = undefined
  }
  bridge.textarea.removeEventListener('blur', bridge.onBlur)
  try {
    focusTarget()
  }
  finally {
    bridge.textarea.remove()
  }
  return true
}

/**
 * Put the on-screen keyboard away by releasing whatever editable holds focus.
 *
 * A no-op unless a keyboard is actually covering the screen — with a hardware
 * keyboard, or on a desktop, the caret stays where the user left it. Also a
 * no-op when focus sits anywhere else, so it cannot steal focus from a control
 * the user just moved to.
 */
export function dismissSoftKeyboard(): void {
  if (!isSoftKeyboardVisible())
    return
  cancelSoftKeyboardTransfer()
  const active = document.activeElement
  if (isSoftKeyboardTarget(active))
    (active as HTMLElement).blur()
}
