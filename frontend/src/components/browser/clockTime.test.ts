import { describe, expect, it } from 'vitest'
import { formatClockTime } from './clockTime'

/** The time of day in the time zone of the test. */
function at(hours: number, minutes: number, seconds: number): bigint {
  return BigInt(new Date(2026, 0, 2, hours, minutes, seconds).getTime())
}

describe('formatClockTime', () => {
  it('states a time of day on a 24-hour clock, with two digits each', () => {
    expect(formatClockTime(at(10, 42, 3))).toBe('10:42:03')
    expect(formatClockTime(at(0, 5, 9))).toBe('00:05:09')
    expect(formatClockTime(at(23, 59, 59))).toBe('23:59:59')
  })
})
