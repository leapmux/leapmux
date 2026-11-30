import { describe, expect, it } from 'vitest'
import { formatLandmarkDay, formatLandmarkTime, sameLocalDay } from './landmarkTime'

describe('formatLandmarkTime', () => {
  it('formats same-day times on a 24-hour clock with leading zeros and midnight as 00:00', () => {
    const now = new Date(2026, 10, 26, 18, 0).getTime()
    expect(formatLandmarkTime(new Date(2026, 10, 26, 13, 26).getTime(), now)).toBe('13:26')
    expect(formatLandmarkTime(new Date(2026, 10, 26, 9, 5).getTime(), now)).toBe('09:05')
    expect(formatLandmarkTime(new Date(2026, 10, 26, 0, 0).getTime(), now)).toBe('00:00')
  })

  it('includes the short month and day on another calendar day', () => {
    const now = new Date(2026, 10, 27, 9, 0).getTime()
    expect(formatLandmarkTime(new Date(2026, 10, 26, 13, 26).getTime(), now)).toBe('Nov 26, 13:26')
  })

  it('returns an empty string when atMs is 0', () => {
    expect(formatLandmarkTime(0, new Date(2026, 10, 26, 13, 26).getTime())).toBe('')
  })
})

describe('formatLandmarkDay', () => {
  it('formats the short weekday, month and day', () => {
    expect(formatLandmarkDay(new Date(2026, 10, 26, 13, 26).getTime())).toBe('Thu, Nov 26')
  })
})

describe('sameLocalDay', () => {
  it('distinguishes 23:59 and 00:01 across midnight and matches endpoints of one day', () => {
    const late = new Date(2026, 10, 26, 23, 59).getTime()
    const nextEarly = new Date(2026, 10, 27, 0, 1).getTime()
    const sameEarly = new Date(2026, 10, 26, 0, 1).getTime()
    expect(sameLocalDay(late, nextEarly)).toBe(false)
    expect(sameLocalDay(sameEarly, late)).toBe(true)
  })
})
