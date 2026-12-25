import { describe, expect, it } from 'vitest'
import { PINNED_TEST_TIMEZONE } from '../../../vitest.node'
import { DEFAULT_SNOOZE, DEFAULT_SNOOZE_NAME, SNOOZE_CHOICES } from './snoozeTimes'

function until(label: string, now: Date): Date {
  return SNOOZE_CHOICES.find(choice => choice.label === label)!.until(now)
}

describe('SNOOZE_CHOICES', () => {
  it('offers three times, and the first one is what the button does', () => {
    expect(SNOOZE_CHOICES.map(({ label }) => label)).toEqual(['30 Minutes', '2 Hours', 'Until Tomorrow at 9:00'])
    expect(SNOOZE_CHOICES[0]).toBe(DEFAULT_SNOOZE)
    expect(DEFAULT_SNOOZE_NAME).toBe(`Snooze for ${DEFAULT_SNOOZE.label}`)
  })

  it('adds the time to the present one', () => {
    const now = new Date('2026-12-24T10:15:20.500Z')
    expect(until('30 Minutes', now).toISOString()).toBe('2026-12-24T10:45:20.500Z')
    expect(until('2 Hours', now).toISOString()).toBe('2026-12-24T12:15:20.500Z')
  })

  it('runs in a zone that moves its clock', () => {
    expect(new Intl.DateTimeFormat().resolvedOptions().timeZone).toBe(PINNED_TEST_TIMEZONE)
  })

  // New York moves its clock forward on 2026-03-08 and back on 2026-11-01, both at 2:00.
  it.each([
    ['in the afternoon', '2026-12-24T15:00:00-05:00', '2026-12-25T09:00:00-05:00'],
    ['half an hour after midnight', '2026-12-24T00:30:00-05:00', '2026-12-25T09:00:00-05:00'],
    ['on the last day of the year', '2026-12-31T08:00:00-05:00', '2027-01-01T09:00:00-05:00'],
    ['on the day before the clock moves forward', '2026-03-07T20:00:00-05:00', '2026-03-08T09:00:00-04:00'],
    ['on the day before the clock moves back', '2026-10-31T20:00:00-04:00', '2026-11-01T09:00:00-05:00'],
  ])('means 9:00 of the next calendar day %s', (_, now, expected) => {
    expect(until('Until Tomorrow at 9:00', new Date(now)).getTime()).toBe(Date.parse(expected))
  })
})
