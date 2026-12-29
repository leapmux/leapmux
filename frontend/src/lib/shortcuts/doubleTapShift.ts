/** The longest press that still counts as a tap. */
export const TAP_MS = 200
/** The longest pause between the two taps. */
export const TAP_GAP_MS = 320

interface Tap {
  code: string
  down: number
  /** Unset while the key is down. */
  up?: number
}

/**
 * Call `onDoubleTap` when the user taps the same `Shift` key twice. It returns the function that
 * stops it.
 *
 * People hold `Shift` for a capital letter, for a selection, and for a click, so anything else
 * between the taps ends the attempt: another key, a pointer, the wheel, a held key, the text input
 * of an IME, and a window that loses the focus. The call comes with the release of the second tap,
 * because a press alone can still start a chord.
 *
 * It only watches. It prevents no event, so `Shift` keeps its meaning for the focused element.
 */
export function createModifierDoubleTap(onDoubleTap: () => void): () => void {
  const controller = new AbortController()
  const options = { capture: true, passive: true, signal: controller.signal }
  let first: Tap | undefined
  let current: Tap | undefined

  const reset = () => {
    first = undefined
    current = undefined
  }

  window.addEventListener('keydown', (event) => {
    if (event.key !== 'Shift' || event.repeat || event.isComposing || event.ctrlKey || event.altKey || event.metaKey || current) {
      reset()
      return
    }
    const now = event.timeStamp
    if (first?.code !== event.code || now - first.up! > TAP_GAP_MS)
      first = undefined
    current = { code: event.code, down: now }
  }, options)

  window.addEventListener('keyup', (event) => {
    const tap = current
    current = undefined
    if (!tap || tap.code !== event.code || event.isComposing || event.timeStamp - tap.down > TAP_MS) {
      reset()
      return
    }
    if (first) {
      reset()
      onDoubleTap()
      return
    }
    first = { ...tap, up: event.timeStamp }
  }, options)

  for (const type of ['pointerdown', 'wheel', 'compositionstart', 'blur'] as const)
    window.addEventListener(type, reset, options)
  return () => controller.abort()
}
