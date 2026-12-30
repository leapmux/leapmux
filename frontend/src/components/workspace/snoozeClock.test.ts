import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createSnoozeClock } from './snoozeClock'

const START = Date.parse('2026-12-24T10:00:00Z')

beforeEach(() => {
  vi.useFakeTimers({ now: START })
})
afterEach(() => {
  vi.useRealTimers()
})

function clockOf(initial: readonly number[]) {
  const [deadlines, setDeadlines] = createSignal(initial)
  const { now, dispose } = createRoot(dispose => ({ now: createSnoozeClock(deadlines), dispose }))
  return { now, setDeadlines, dispose }
}

describe('createSnoozeClock', () => {
  it('moves at each deadline, and stays still between them', () => {
    const { now, dispose } = clockOf([START + 5000, START + 1000])
    vi.advanceTimersByTime(999)
    expect(now()).toBe(START)
    vi.advanceTimersByTime(1)
    expect(now()).toBe(START + 1000)
    vi.advanceTimersByTime(3999)
    expect(now()).toBe(START + 1000)
    vi.advanceTimersByTime(1)
    expect(now()).toBe(START + 5000)
    expect(vi.getTimerCount()).toBe(0)
    dispose()
  })

  it('follows an earlier deadline, and needs no timer without one', () => {
    const { now, setDeadlines, dispose } = clockOf([START + 5000])
    setDeadlines([START + 2000])
    vi.advanceTimersByTime(2000)
    expect(now()).toBe(START + 2000)
    setDeadlines([START + 9000])
    setDeadlines([])
    vi.advanceTimersByTime(60_000)
    expect(now()).toBe(START + 2000)
    dispose()
  })

  it('takes a deadline that is already over, as after a sleep of the device', () => {
    const { now, setDeadlines, dispose } = clockOf([])
    vi.setSystemTime(START + 60_000)
    setDeadlines([START + 1000])
    vi.advanceTimersByTime(0)
    expect(now()).toBe(START + 60_000)
    dispose()
    expect(vi.getTimerCount()).toBe(0)
  })
})
