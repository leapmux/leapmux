import type { Accessor } from 'solid-js'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { createDeadlineScheduler } from '~/lib/deadlineScheduler'

const WALL_CLOCK = {
  now: () => Date.now(),
  setTimeout: (handler: () => void, delayMs: number) => setTimeout(handler, delayMs),
  clearTimeout: (handle: ReturnType<typeof setTimeout>) => clearTimeout(handle),
}

/**
 * The time that decides which snoozed entries are back. It moves at each deadline, so an entry
 * returns at its time also while the Worker, which ends the snooze, is out of reach.
 */
export function createSnoozeClock(deadlines: Accessor<readonly number[]>): Accessor<number> {
  const [now, setNow] = createSignal(Date.now())
  const scheduler = createDeadlineScheduler(() => setNow(Date.now()), WALL_CLOCK)
  createEffect(() => {
    const next = Math.min(...deadlines().filter(deadline => deadline > now()))
    if (Number.isFinite(next))
      scheduler.scheduleAt(next)
    else
      scheduler.cancel()
  })
  onCleanup(scheduler.cancel)
  return now
}
