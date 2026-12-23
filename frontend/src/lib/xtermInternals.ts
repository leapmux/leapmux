/** Hooks into private methods of xterm, for behavior that xterm has no option for. */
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
