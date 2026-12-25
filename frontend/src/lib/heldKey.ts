/**
 * Ignore the repeats of a pressed key, until the user releases it.
 *
 * A held `Enter` clicks the focused button again and again. Call this for a press that removes its
 * button and moves the focus, so that the same press does not also use the next control.
 */
export function ignoreRepeatsUntilRelease(press: Pick<KeyboardEvent, 'key'>): void {
  const controller = new AbortController()
  const { signal } = controller
  const stop = () => controller.abort()
  window.addEventListener('keydown', (event) => {
    if (event.key !== press.key)
      return
    // A new press means that the release went to another window.
    if (!event.repeat) {
      stop()
      return
    }
    event.preventDefault()
    event.stopImmediatePropagation()
  }, { capture: true, signal })
  window.addEventListener('keyup', (event) => {
    if (event.key === press.key)
      stop()
  }, { capture: true, signal })
  window.addEventListener('blur', stop, { signal })
}
