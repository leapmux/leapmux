import type { TimeDraft } from './automationForm'
import type { AskedTime, PreviewTime } from './useNextStart'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PreviewAutomationTimeResponseSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { deferred } from '~/test-support/async'
import { nextRun } from '~/test-support/automationForm'
import { menuOptionLabels, menuTriggerText, openMenu, pickMenuValue } from '~/test-support/menu'
import { expressionOf, readControls } from './automationForm'
import { completeTime, TimeEventFields } from './TimeEventFields'

/** Answers with Monday at 09:00 in Seoul, and with the end of the random delay. */
const seoulAt9 = async ({ randomDelaySeconds }: AskedTime) => nextRun('2026-12-28T00:00:00Z', new Date(Date.UTC(2026, 11, 28) + randomDelaySeconds * 1000).toISOString())

function open(patch: Partial<TimeDraft> = {}, faults: Record<string, string> = {}, preview: PreviewTime = seoulAt9) {
  const [value, setValue] = createSignal<TimeDraft>({ kind: 'time', controls: readControls('weekdays 09:00'), zone: 'Asia/Seoul', randomDelaySeconds: 0, runAfterAbsence: true, ...patch })
  const [workerId, setWorkerId] = createSignal('w-1')
  const onPreview = vi.fn(preview)
  render(() => <TimeEventFields value={value()} faultAt={key => faults[key]} onChange={change => setValue(prev => ({ ...prev, ...change }))} workerId={workerId()} onPreview={onPreview} />)
  return { value, expression: () => expressionOf(value().controls), onPreview, setWorkerId, change: (next: Partial<TimeDraft>) => setValue(prev => ({ ...prev, ...next })) }
}
const next = () => screen.queryByTestId('automation-next-run')?.textContent
/** The pause of the user is over, and an answer that is ready arrives. */
const pause = () => vi.advanceTimersByTimeAsync(300)
function setTime(text: string) {
  const field = screen.getByLabelText('Time')
  fireEvent.input(field, { target: { value: text } })
  fireEvent.change(field, { target: { value: text } })
}

beforeEach(() => {
  vi.useFakeTimers({ now: new Date('2026-12-27T12:00:00Z') })
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

describe('TimeEventFields', () => {
  it('offers each start, and a stored one of 7 minutes among them', () => {
    open({ randomDelaySeconds: 420 })
    expect(menuTriggerText('automation-time-start')).toBe('Up to 7 Minutes Later')
    expect(menuOptionLabels('automation-time-start')).toEqual(['Exactly on Time', 'Up to 5 Minutes Later', 'Up to 7 Minutes Later', 'Up to 15 Minutes Later', 'Up to 30 Minutes Later', 'Up to 1 Hour Later'])
  })

  it('writes the expression of each choice for the days', () => {
    const { expression } = open()
    pickMenuValue('automation-time-days', 'daily')
    expect(expression()).toBe('daily 09:00')
    pickMenuValue('automation-time-days', 'thu')
    expect(expression()).toBe('thu 09:00')
    pickMenuValue('automation-time-days', 'cron')
    expect(expression()).toBe('0 9 * * mon-fri')
    fireEvent.input(screen.getByLabelText('Cron'), { target: { value: '30 2 1 * *' } })
    expect(expression()).toBe('30 2 1 * *')
    pickMenuValue('automation-time-days', 'weekdays')
    expect(expression(), 'the time is still there').toBe('weekdays 09:00')
  })

  it('selects several days with a button for each one', () => {
    const { expression } = open()
    pickMenuValue('automation-time-days', 'mon')
    pickMenuValue('automation-time-days', 'several')
    const days = screen.getByRole('group', { name: 'Days of the week' })
    expect(within(days).getAllByRole('button').filter(day => day.getAttribute('aria-pressed') === 'true').map(day => day.textContent)).toEqual(['Mon'])
    fireEvent.click(within(days).getByRole('button', { name: 'Thursday' }))
    expect(expression()).toBe('mon,thu 09:00')
    fireEvent.click(within(days).getByRole('button', { name: 'Monday' }))
    fireEvent.click(within(days).getByRole('button', { name: 'Thursday' }))
    expect(expression()).toBe('')
    expect(screen.getByRole('alert')).toHaveTextContent('Select at least one day.')
  })

  it('completes a short time, and says when a text is none', () => {
    const { expression } = open()
    setTime('7:5')
    expect(expression()).toBe('weekdays 07:05')
    setTime('25:00')
    expect(expression()).toBe('')
    const field = screen.getByLabelText('Time')
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(document.getElementById(field.getAttribute('aria-describedby')!)).toHaveTextContent('Use a time such as 09:00.')
  })

  it('asks for the five fields of cron', () => {
    const { expression } = open({ controls: readControls('0 9 * *') })
    expect(expression()).toBe('')
    expect(screen.getByRole('alert')).toHaveTextContent('Use the five fields of cron, such as 0 9 * * mon-fri.')
  })

  it('changes the zone and what happens after an absence', () => {
    const { value } = open()
    openMenu('automation-time-zone')
    // The list is longer than what a menu draws, so the user types a part of the name.
    fireEvent.input(within(screen.getByTestId('automation-time-zone')).getByTestId('loading-menu-filter'), { target: { value: 'berlin' } })
    pickMenuValue('automation-time-zone', 'Europe/Berlin')
    fireEvent.click(screen.getByRole('checkbox', { name: 'When the machine was off, run once after it returns' }))
    expect(value()).toMatchObject({ zone: 'Europe/Berlin', runAfterAbsence: false })
  })

  it('shows a stored zone that the browser does not list', () => {
    open({ zone: 'UTC' })
    expect(menuTriggerText('automation-time-zone')).toBe('UTC')
  })

  it('shows each fault of the last save below its control', () => {
    open({}, { time: 'The time is wrong.', zone: 'The zone is wrong.', random_delay: 'The delay is wrong.' })
    for (const text of ['The time is wrong.', 'The zone is wrong.', 'The delay is wrong.'])
      expect(screen.getByText(text)).toBeVisible()
    expect(next()).toBeUndefined()
  })
})

describe('the line about the next run', () => {
  it('shows what the machine calculates, exactly on time or with its range', async () => {
    const { value, onPreview } = open()
    expect(menuTriggerText('automation-time-start')).toBe('Exactly on Time')
    expect(next(), 'the line keeps its place before the first answer').toBe('')
    await pause()
    expect(next()).toBe('Next run: Monday, December 28, at 09:00')
    expect(onPreview.mock.calls[0]![0]).toEqual({ expression: 'weekdays 09:00', timeZone: 'Asia/Seoul', randomDelaySeconds: 0 })
    pickMenuValue('automation-time-start', '900')
    expect(value().randomDelaySeconds).toBe(900)
    await pause()
    expect(next()).toBe('Next run: Monday, December 28, between 09:00 and 09:15')
  })

  it('asks once after several quick changes, 300 ms after the last one', async () => {
    const { onPreview } = open()
    await pause()
    onPreview.mockClear()
    for (const text of ['10:00', '11:00', '12:00']) {
      setTime(text)
      await vi.advanceTimersByTimeAsync(299)
    }
    expect(onPreview).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(onPreview).toHaveBeenCalledExactlyOnceWith({ expression: 'weekdays 12:00', timeZone: 'Asia/Seoul', randomDelaySeconds: 0 }, expect.any(AbortSignal))
  })

  it('does not ask again for a value that changes nothing about the time', async () => {
    const { onPreview, change } = open()
    await pause()
    change({ runAfterAbsence: false })
    setTime('09:00')
    await pause()
    expect(onPreview).toHaveBeenCalledOnce()
  })

  it('keeps the old line while a call works, and ignores an answer that comes too late', async () => {
    const answers = [deferred<ReturnType<typeof nextRun>>(), deferred<ReturnType<typeof nextRun>>()]
    const { onPreview } = open({}, {}, vi.fn<PreviewTime>().mockImplementationOnce(seoulAt9).mockReturnValueOnce(answers[0]!.promise).mockReturnValueOnce(answers[1]!.promise))
    await pause()
    setTime('10:00')
    await pause()
    expect(next()).toBe('Next run: Monday, December 28, at 09:00')
    setTime('11:00')
    expect(onPreview.mock.calls[1]![1].aborted, 'nobody needs the answer for 10:00 any more').toBe(true)
    await pause()
    answers[1]!.resolve(nextRun('2026-12-28T02:00:00Z'))
    await pause()
    answers[0]!.resolve(nextRun('2026-12-28T01:00:00Z'))
    await pause()
    expect(next()).toBe('Next run: Monday, December 28, at 11:00')
  })

  it('goes when the call fails, and comes back with the next answer', async () => {
    const { change } = open({}, {}, vi.fn<PreviewTime>().mockImplementation(seoulAt9).mockRejectedValueOnce(new Error('offline')))
    await pause()
    expect(next()).toBeUndefined()
    expect(screen.queryByRole('alert'), 'the user can still save').toBeNull()
    change({ randomDelaySeconds: 300 })
    await pause()
    expect(next()).toBe('Next run: Monday, December 28, between 09:00 and 09:05')
  })

  it('goes for a zone that this browser does not know', async () => {
    open({ zone: 'Mars/Olympus' })
    await pause()
    expect(next()).toBeUndefined()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows what the machine says about a wrong schedule below its field', async () => {
    const fault = async () => create(PreviewAutomationTimeResponseSchema, { fault: 'no month of this schedule has this day of the month' })
    open({ controls: readControls('0 0 30 2 *') }, {}, vi.fn<PreviewTime>().mockImplementation(seoulAt9).mockImplementationOnce(fault))
    await pause()
    expect(next()).toBeUndefined()
    const field = screen.getByLabelText('Cron')
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(document.getElementById(field.getAttribute('aria-describedby')!)).toHaveTextContent('No month of this schedule has this day of the month.')
    fireEvent.input(field, { target: { value: '0 0 28 2 *' } })
    await pause()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(next()).toBe('Next run: Monday, December 28, at 09:00')
  })

  it('asks for no schedule that misses a value', async () => {
    const { onPreview } = open()
    setTime('9:')
    await pause()
    expect(onPreview).not.toHaveBeenCalled()
    expect(screen.getByRole('alert')).toHaveTextContent('Use a time such as 09:00.')
  })

  it('asks the machine that the user selects, and none without a machine', async () => {
    const { onPreview, setWorkerId } = open()
    setWorkerId('')
    await pause()
    expect(onPreview).not.toHaveBeenCalled()
    setWorkerId('w-2')
    await pause()
    expect(onPreview).toHaveBeenCalledOnce()
    setWorkerId('w-1')
    await pause()
    expect(onPreview).toHaveBeenCalledTimes(2)
  })

  it('moves on when the time of the line is over', async () => {
    const { onPreview } = open({}, {}, vi.fn<PreviewTime>().mockImplementationOnce(seoulAt9).mockResolvedValue(nextRun('2026-12-29T00:00:00Z')))
    await pause()
    await vi.advanceTimersByTimeAsync(11 * 3_600_000)
    expect(onPreview).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(3_600_000 + 60_000)
    expect(next()).toBe('Next run: Tuesday, December 29, at 09:00')
    expect(onPreview, 'the new answer is not over yet').toHaveBeenCalledTimes(2)
  })
})

describe('completeTime', () => {
  it.each([['9:00', '09:00'], [' 9:5 ', '09:05'], ['09:00', '09:00'], ['25:00', '25:00'], ['nine', 'nine'], ['', '']])('writes %j as %j', (text, time) => {
    expect(completeTime(text)).toBe(time)
  })
})
