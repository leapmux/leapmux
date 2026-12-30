import { createEffect, createSignal, on, onCleanup } from 'solid-js'

/** Longer than the time between the two clicks of a double click, and than a click that was on its way. */
export const SETTLE_MS = 500

/**
 * True for a moment at the start, and after each change of `shown`. A click in this moment can mean what stood there
 * before, so a button must not act on it.
 */
export function createSettling(shown: () => unknown): () => boolean {
  const [settling, setSettling] = createSignal(true)
  createEffect(on(shown, () => {
    setSettling(true)
    const timer = setTimeout(() => setSettling(false), SETTLE_MS)
    onCleanup(() => clearTimeout(timer))
  }))
  return settling
}
