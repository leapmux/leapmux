import { describe, expect, it } from 'vitest'
import { agoText, durationText, elapsedText } from './durationText'

const MINUTE = 60_000

describe('durationText', () => {
  // TestDurationText in Go has the same cases.
  it.each([
    [0, '0 minutes'],
    [MINUTE, '1 minute'],
    [5 * MINUTE, '5 minutes'],
    [60 * MINUTE, '1 hour'],
    [120 * MINUTE, '2 hours'],
    [61 * MINUTE, '1 hour 1 minute'],
    [150 * MINUTE, '2 hours 30 minutes'],
    [1440 * MINUTE, '24 hours'],
    [90_000, '1 minute 30 seconds'],
    [7_200_001, '2 hours 1 millisecond'],
  ])('writes %i milliseconds as %j', (ms, text) => {
    expect(durationText(ms)).toBe(text)
  })
})

describe('elapsedText', () => {
  it.each([
    [-10, 'less than a second'],
    [0, 'less than a second'],
    [999, 'less than a second'],
    [1000, '1 second'],
    [42_850, '42 seconds'],
    [59_999, '59 seconds'],
    [MINUTE, '1 minute'],
    [7 * MINUTE + 12_072, '7 minutes'],
    [45 * MINUTE + 8, '45 minutes'],
    [135 * MINUTE + 59_999, '2 hours 15 minutes'],
  ])('writes elapsed %i milliseconds as %j', (ms, text) => {
    expect(elapsedText(ms)).toBe(text)
  })
})

describe('agoText', () => {
  it.each([
    [-5, 'less than a minute ago'],
    [0, 'less than a minute ago'],
    [MINUTE - 1, 'less than a minute ago'],
    [MINUTE, '1 minute ago'],
    [59 * MINUTE, '59 minutes ago'],
    [60 * MINUTE, '1 hour ago'],
    [47 * 60 * MINUTE, '1 day ago'],
    [48 * 60 * MINUTE, '2 days ago'],
  ])('writes an age of %i milliseconds as %j', (ms, text) => {
    expect(agoText(ms)).toBe(text)
  })
})
