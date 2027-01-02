/** Hooks into private methods of xterm, for behavior that xterm has no option for. */
import type { Terminal } from '@xterm/xterm'
import { createLogger } from './logger'

const log = createLogger('xtermInternals')

const wrappedPrototypes = new WeakSet<object>()

/**
 * Replace `method` on the prototype of `target` with what `wrap` makes of it,
 * once for each prototype. Return whether this call replaced it.
 */
export function wrapXtermMethod<T extends object, K extends keyof T>(
  target: T | undefined,
  method: K,
  wrap: (original: T[K]) => T[K],
): boolean {
  const prototype = target && Object.getPrototypeOf(target) as T
  if (!prototype || typeof prototype[method] !== 'function') {
    log.warn('xterm_method_unavailable', {
      method: String(method),
    })
    return false
  }
  if (wrappedPrototypes.has(prototype))
    return false
  wrappedPrototypes.add(prototype)
  prototype[method] = wrap(prototype[method])
  return true
}

let warnedAboutSelection = false

/**
 * Makes `onSelectionChange` also report a selection of the same cells again.
 *
 * xterm reports the end of a drag only when its range differs from the last range that it reported, and the end of a
 * selection does not reset that range. Without this, a user who clears a selection and drags over the same cells gets
 * no event. xterm creates the service in `open`, so this reads it when the event fires.
 */
export function reportRepeatedSelections(terminal: Terminal): void {
  const { _core: core } = terminal as unknown as { _core?: { _selectionService?: { _oldSelectionStart?: unknown } } }
  terminal.onSelectionChange(() => {
    if (terminal.hasSelection())
      return
    const service = core?._selectionService
    if (service && '_oldSelectionStart' in service) {
      service._oldSelectionStart = undefined
      return
    }
    if (!warnedAboutSelection)
      log.warn('xterm_selection_range_unavailable')
    warnedAboutSelection = true
  })
}
