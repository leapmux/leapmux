import { expect } from 'vitest'

/**
 * The reason that a disabled control carries, read the way a screen reader
 * gets it, with no hover.
 *
 * `<Tooltip>` leaves an offscreen description in `aria-describedby` for as long
 * as the control is disabled. It is NOT `title`: a reason long enough to be
 * worth reading becomes the control's accessible name on `title`, which is why
 * `title` on a DOM element is a lint error. A control with no description fails
 * the assertion.
 */
export function reasonOf(el: Element): string {
  const describedBy = el.getAttribute('aria-describedby')
  expect(describedBy).toBeTruthy()
  return document.getElementById(describedBy!)?.textContent ?? ''
}
