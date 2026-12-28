import type { Accessor } from 'solid-js'
import { createSignal, onCleanup, onMount } from 'solid-js'

export interface SharedTicker {
  /**
   * Subscribe the calling component to the ticker for its lifetime. Call it in
   * the component body; it registers its own `onMount` / `onCleanup`.
   */
  subscribe: () => void
  /**
   * Acquire one ticker lease and return an idempotent release function. Pair
   * with `createEffect` + `onCleanup` when dormant instances stay mounted (such
   * as finished tool cards) so the interval runs only while active.
   */
  acquire: () => () => void
  /** Read inside a tracking scope to re-run on each tick. */
  tick: Accessor<number>
}

/**
 * ONE interval shared by every subscriber, instead of one timer each.
 *
 * Components that re-render on a cadence — a relative timestamp, an elapsed
 * counter — all recompute the same way at the same moment, so a timer apiece
 * only multiplies the callbacks. A chat view renders a timestamp per message,
 * and the file tree keeps a three-dot menu mounted per row.
 *
 * The interval runs only while at least one subscriber or lease is active.
 *
 * Each ticker owns an independent counter and timer, so two cadences never
 * share state.
 */
export function createSharedTicker(intervalMs: number): SharedTicker {
  const [tick, setTick] = createSignal(0)
  let timer: ReturnType<typeof setInterval> | undefined
  let subscribers = 0

  const increment = (): void => {
    subscribers++
    if (subscribers === 1)
      timer = setInterval(() => setTick(t => t + 1), intervalMs)
  }

  const decrement = (): void => {
    subscribers--
    if (subscribers === 0 && timer !== undefined) {
      clearInterval(timer)
      timer = undefined
    }
  }

  const acquire = (): () => void => {
    increment()
    let released = false
    return () => {
      if (released)
        return
      released = true
      decrement()
    }
  }

  const subscribe = (): void => {
    // `release` pairs the decrement to its own increment. Solid runs
    // `onCleanup` whenever it disposes the owner — including before the effect
    // queue ever flushes `onMount` — and an unpaired decrement would drive this
    // counter negative, after which `=== 1` never matches again and no
    // subscriber gets a timer for the rest of the session.
    let release: (() => void) | undefined
    onMount(() => {
      release = acquire()
    })
    onCleanup(() => {
      release?.()
      release = undefined
    })
  }

  return { subscribe, acquire, tick }
}
