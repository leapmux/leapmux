import type { HistoryHostGuardCallbacks } from './historyHostGuard'
import { onCleanup } from 'solid-js'
import { dispatchHostHistoryStep } from './historyHostGuard'

/**
 * Capture-phase window handler for hardware mouse Back (`button === 3`) and
 * Forward (`button === 4`) buttons.
 *
 * Prevents default and stops propagation on BOTH `mousedown` and `mouseup` (plus
 * `auxclick`) so Chromium, Firefox, and `wry` never call `window.history.back()`.
 * Deliberately accepts synthetic (`!e.isTrusted`) events because `wry 0.58.2`
 * dispatches synthetic MouseEvents on macOS/Linux Desktop and navigates if
 * `mouseup` is left uncanceled.
 */
export function useHistoryMouseButtons(opts: HistoryHostGuardCallbacks<MouseEvent>): void {
  if (typeof window === 'undefined')
    return

  let activeButton: 3 | 4 | null = null

  const onMouseDown = (e: MouseEvent) => {
    if (e.button !== 3 && e.button !== 4)
      return
    e.preventDefault()
    e.stopPropagation()
    activeButton = e.button
    dispatchHostHistoryStep(e.button === 3 ? 'back' : 'forward', e, opts)
  }

  const onMouseUp = (e: MouseEvent) => {
    if (e.button !== 3 && e.button !== 4)
      return
    e.preventDefault()
    e.stopPropagation()
    if (activeButton === e.button)
      activeButton = null
  }

  const onAuxClick = (e: MouseEvent) => {
    if (e.button !== 3 && e.button !== 4)
      return
    e.preventDefault()
    e.stopPropagation()
  }

  const onBlur = () => {
    activeButton = null
  }

  window.addEventListener('mousedown', onMouseDown, true)
  window.addEventListener('mouseup', onMouseUp, true)
  window.addEventListener('auxclick', onAuxClick, true)
  window.addEventListener('blur', onBlur)

  onCleanup(() => {
    window.removeEventListener('mousedown', onMouseDown, true)
    window.removeEventListener('mouseup', onMouseUp, true)
    window.removeEventListener('auxclick', onAuxClick, true)
    window.removeEventListener('blur', onBlur)
  })
}
