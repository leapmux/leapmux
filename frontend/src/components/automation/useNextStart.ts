import type { Accessor } from 'solid-js'
import type { AutomationSchedule, PreviewAutomationTimeResponse } from '~/generated/proto/leapmux/v1/automation_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createEffect, createMemo, createSignal, on, onCleanup } from 'solid-js'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { startRangeText } from '~/lib/automationSchedule'
import { createSharedTicker } from '~/lib/createSharedTicker'
import { faultSentence } from './automationForm'

/** How long the user makes no change before the machine calculates. */
const PAUSE_MS = 300

/** The next run moves on when its time is over, so the form reads the clock again. */
const clock = createSharedTicker(30_000)

export type AskedTime = Pick<AutomationSchedule, 'expression' | 'randomDelaySeconds' | 'timeZone'>
export type PreviewTime = (time: AskedTime, signal: AbortSignal) => Promise<PreviewAutomationTimeResponse>

/** What a machine says about the next run of a schedule. */
interface NextStart {
  /** Such as "Monday, December 28, at 09:00". Empty until the first answer. Undefined when the machine gave none. */
  text?: string
  /** Why the schedule is wrong. */
  fault?: string
  /** When this answer is over. */
  until?: number
}

/**
 * The next run of a schedule that is not saved yet. Only the Worker calculates it, so the form and the engine never
 * disagree. The last answer stays while the next call works. `time` is undefined while a value is missing.
 */
export function useNextStart(time: Accessor<AskedTime | undefined>, workerId: Accessor<string>, preview: PreviewTime): Accessor<NextStart> {
  const [answer, setAnswer] = createSignal<NextStart>({ text: '' })
  const { run } = createGuardedFetch<AskedTime, NextStart>({
    fetch: async (asked, signal) => {
      const { plannedAt, latestAt, fault } = await preview(asked, signal)
      if (!plannedAt || !latestAt)
        return { fault: faultSentence(fault) }
      const [from, to] = [timestampDate(plannedAt), timestampDate(latestAt)]
      return { text: startRangeText(from, to, asked.timeZone), until: to.getTime() }
    },
    applySuccess: setAnswer,
    onError: () => setAnswer({}),
  })

  const [overs, setOvers] = createSignal(0)
  clock.subscribe()
  createEffect(on(clock.tick, () => {
    const { until } = answer()
    if (until !== undefined && until <= Date.now())
      setOvers(n => n + 1)
  }, { defer: true }))

  const asked = createMemo(() => ({ time: time(), workerId: workerId() }), undefined, {
    equals: (a, b) => a.workerId === b.workerId && a.time?.expression === b.time?.expression && a.time?.timeZone === b.time?.timeZone && a.time?.randomDelaySeconds === b.time?.randomDelaySeconds,
  })
  createEffect(on([asked, overs], ([{ time, workerId }]) => {
    void run(null)
    if (!time || !workerId)
      return
    const timer = setTimeout(() => void run(time), PAUSE_MS)
    onCleanup(() => clearTimeout(timer))
  }))
  return answer
}
