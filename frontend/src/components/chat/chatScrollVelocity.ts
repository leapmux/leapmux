/**
 * How long (ms) after the last scroll sample the speed reads as 0: the scroll stopped.
 * The scroll hook also clears its fast-scroll flag after this long.
 */
export const VELOCITY_IDLE_MS = 150

/**
 * Scroll-speed tracker for the scroll hook. The speed sizes the render-ahead lead of a
 * fast scroll (the rows it is about to reach mount ahead of it) and raises the fast-scroll
 * flag that mounts entering rows as skeletons. `now` is injected so the unit is
 * deterministically testable.
 */
export function createScrollVelocity(deps: {
  now: () => number
  idleMs: number
}) {
  let lastTime: number | undefined
  let lastWriteTime: number | undefined
  let pendingDelta = 0
  let velocity = 0

  return {
    /** Only delivered reader movement contributes to speed. */
    sampleDelta(deltaPx: number): void {
      const time = deps.now()
      if (lastTime !== undefined) {
        const elapsed = time - Math.max(lastTime, lastWriteTime ?? lastTime)
        // Preserve signed travel through same-tick events, including reversals.
        if (elapsed <= 0) {
          pendingDelta += deltaPx
          return
        }
        velocity = Math.abs(pendingDelta + deltaPx) / elapsed
      }
      pendingDelta = 0
      lastTime = time
      lastWriteTime = undefined
    },

    /** A programmatic write restarts the interval without extending reader activity. */
    noteWrite(): void {
      if (lastTime !== undefined) {
        pendingDelta = 0
        lastWriteTime = deps.now()
      }
    },

    speed(): number {
      if (lastTime === undefined || deps.now() - lastTime > deps.idleMs)
        return 0
      return Number.isFinite(velocity)
        ? velocity
        : 0
    },
  }
}
