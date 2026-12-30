import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { buildSchedule, readSchedule, scheduleText, shortStartText, startRangeText } from './automationSchedule'

interface ScheduleCorpus {
  cases: { name: string, expression: string, text: string }[]
  refused: { name: string, expression: string }[]
}

// backend/internal/worker/automation/schedule_test.go reads the same cases.
const corpusPath = resolve(import.meta.dirname, '../../../testdata/automation_schedule_conformance.json')
const corpus = JSON.parse(readFileSync(corpusPath, 'utf8')) as ScheduleCorpus

describe('scheduleText', () => {
  it.each(corpus.cases)('writes the shared case: $name', ({ expression, text }) => {
    expect(scheduleText(expression)).toBe(text)
  })

  it('shows an expression with neither form as it is', () => {
    expect(scheduleText(' every 5 Minutes ')).toBe('every 5 Minutes')
    expect(scheduleText('')).toBe('')
  })
})

describe('readSchedule', () => {
  it('gives the days in the order of the text, each one once', () => {
    expect(readSchedule('sun,thu,mon,thu 14:00')).toEqual({ kind: 'days', days: ['mon', 'thu', 'sun'], time: '14:00' })
    expect(readSchedule('weekdays 09:00')).toEqual({ kind: 'days', days: ['mon', 'tue', 'wed', 'thu', 'fri'], time: '09:00' })
  })

  it('keeps the fields of cron', () => {
    expect(readSchedule(' 0  9 * * MON-FRI')).toEqual({ kind: 'cron', fields: '0 9 * * mon-fri' })
  })

  // This function does not check the fields of cron. An expression that the Worker refuses never looks like days and a time.
  it.each(corpus.refused)('reads no days from a refused expression: $name', ({ expression }) => {
    expect(readSchedule(expression)?.kind).not.toBe('days')
  })

  it('takes no name of an object member for a day', () => {
    expect(readSchedule('constructor 09:00')).toBeUndefined()
  })
})

describe('buildSchedule', () => {
  it.each([
    [['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'], 'daily 09:00'],
    [['fri', 'mon', 'tue', 'wed', 'thu'], 'weekdays 09:00'],
    [['thu', 'mon'], 'mon,thu 09:00'],
    [['sun'], 'sun 09:00'],
  ] as const)('joins the days %j', (days, expression) => {
    expect(buildSchedule({ kind: 'days', days, time: '09:00' })).toBe(expression)
  })

  it('gives nothing while the controls miss a value', () => {
    expect(buildSchedule({ kind: 'days', days: [], time: '09:00' })).toBeUndefined()
    expect(buildSchedule({ kind: 'days', days: ['mon'], time: '' })).toBeUndefined()
    expect(buildSchedule({ kind: 'days', days: ['mon'], time: '24:00' })).toBeUndefined()
    expect(buildSchedule({ kind: 'cron', fields: '0 9 * *' })).toBeUndefined()
    // Two words are the other form, which has its own controls.
    expect(buildSchedule({ kind: 'cron', fields: 'daily 09:00' })).toBeUndefined()
  })

  it.each(corpus.cases)('keeps the meaning of the shared case: $name', ({ expression, text }) => {
    const built = buildSchedule(readSchedule(expression)!)
    expect(built).toBeDefined()
    expect(readSchedule(built!)).toEqual(readSchedule(expression))
    expect(scheduleText(built!)).toBe(text)
  })
})

describe('startRangeText', () => {
  const at = (time: string) => new Date(`2026-12-28T${time}Z`)

  it('gives the day and the time in the zone of the schedule', () => {
    expect(startRangeText(at('00:00:00'), at('00:00:00'), 'Asia/Seoul')).toBe('Monday, December 28, at 09:00')
    expect(startRangeText(at('04:30:00'), at('04:30:00'), 'America/New_York')).toBe('Sunday, December 27, at 23:30')
  })

  it('gives the range of a random delay', () => {
    expect(startRangeText(at('00:00:00'), at('00:15:00'), 'Asia/Seoul')).toBe('Monday, December 28, between 09:00 and 09:15')
    expect(startRangeText(at('23:30:00'), new Date('2026-12-29T00:30:00Z'), 'UTC')).toBe('Monday, December 28, between 23:30 and 00:30')
  })

  it('gives one time for a range that ends in the same minute', () => {
    expect(startRangeText(at('01:01:00'), at('01:01:59'), 'UTC')).toBe('Monday, December 28, at 01:01')
  })

  it('refuses a zone that the browser does not know', () => {
    expect(() => startRangeText(at('00:00:00'), at('00:00:00'), 'Mars/Olympus')).toThrow(RangeError)
  })
})

describe('shortStartText', () => {
  const now = new Date(2026, 11, 24, 10, 12)

  it.each([
    ['later today', new Date(2026, 11, 24, 10, 17), '10:17'],
    ['at midnight', new Date(2026, 11, 25, 0, 0), 'Tomorrow, 00:00'],
    ['tomorrow', new Date(2026, 11, 25, 2, 30), 'Tomorrow, 02:30'],
    ['in this week', new Date(2026, 11, 28, 9, 0), 'Mon, 09:00'],
    ['6 days ahead', new Date(2026, 11, 30, 9, 0), 'Wed, 09:00'],
    ['a week ahead, where the day of the week would mean today', new Date(2026, 11, 31, 9, 0), 'Dec 31, 09:00'],
    ['in another year', new Date(2027, 0, 11, 9, 0), 'Jan 11, 09:00'],
    ['yesterday, for a moment that is over', new Date(2026, 11, 23, 9, 0), 'Dec 23, 09:00'],
  ])('writes a start %s', (_, at, text) => {
    expect(shortStartText(at, now)).toBe(text)
  })
})
