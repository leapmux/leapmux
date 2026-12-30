/**
 * The schedule of an Automation as a text, and its way to the controls of the form and back.
 *
 * Only the Worker calculates when a schedule starts a run, and it decides whether the fields of cron are right. The two
 * sides share the texts in `testdata/automation_schedule_conformance.json`.
 */

/** The days in the order of the text, each with its plural. */
const DAY_NAMES = {
  mon: 'Mondays',
  tue: 'Tuesdays',
  wed: 'Wednesdays',
  thu: 'Thursdays',
  fri: 'Fridays',
  sat: 'Saturdays',
  sun: 'Sundays',
} as const

export type Weekday = keyof typeof DAY_NAMES

const EVERY_DAY = Object.keys(DAY_NAMES) as Weekday[]

/** The words that stand for several days, each with its days and its text. */
const DAY_GROUPS = [
  { word: 'daily', days: EVERY_DAY, text: 'Daily' },
  { word: 'weekdays', days: EVERY_DAY.slice(0, 5), text: 'Weekdays' },
]

/** What the controls for a time hold: some days with a time such as "09:00", or the five fields of cron. */
export type ScheduleControls
  = | { kind: 'days', days: readonly Weekday[], time: string }
    | { kind: 'cron', fields: string }

/** The controls for an expression, or `undefined` when it has neither form. It does not check the fields of cron. */
export function readSchedule(expression: string): ScheduleControls | undefined {
  const words = expression.trim().toLowerCase().split(/\s+/)
  if (words.length === 5)
    return { kind: 'cron', fields: words.join(' ') }
  const [names, time, ...more] = words
  if (!names || !time || more.length > 0 || !isTime(time))
    return undefined
  const days = DAY_GROUPS.find(group => group.word === names)?.days ?? names.split(',')
  if (!days.every(isWeekday))
    return undefined
  return { kind: 'days', days: sortDays(days), time }
}

/** The expression for the controls, or `undefined` while a day, the time, or a field of cron is missing. */
export function buildSchedule(controls: ScheduleControls): string | undefined {
  if (controls.kind === 'cron') {
    const read = readSchedule(controls.fields)
    return read?.kind === 'cron' ? read.fields : undefined
  }
  if (controls.days.length === 0 || !isTime(controls.time))
    return undefined
  return `${dayGroup(controls.days)?.word ?? sortDays(controls.days).join(',')} ${controls.time}`
}

/** The text of a schedule, such as "Weekdays at 09:00". An expression with neither form shows as it is. */
export function scheduleText(expression: string): string {
  const controls = readSchedule(expression)
  if (!controls)
    return expression.trim()
  if (controls.kind === 'cron')
    return `Cron: ${controls.fields}`
  const days = dayGroup(controls.days)?.text
    ?? new Intl.ListFormat('en').format(controls.days.map(day => DAY_NAMES[day]))
  return `${days} at ${controls.time}`
}

function isWeekday(name: string): name is Weekday {
  return Object.hasOwn(DAY_NAMES, name)
}

function isTime(text: string): boolean {
  return /^(?:[01]\d|2[0-3]):[0-5]\d$/.test(text)
}

/** The days without a repeated one, in the order of the text. */
function sortDays(days: readonly Weekday[]): Weekday[] {
  return EVERY_DAY.filter(day => days.includes(day))
}

/** The group with exactly these days. */
function dayGroup(days: readonly Weekday[]) {
  const sorted = sortDays(days).join(',')
  return DAY_GROUPS.find(group => group.days.join(',') === sorted)
}

/**
 * When the next run starts, as a part of a sentence: "Monday, December 28, between 09:00 and 09:15". The days and the times
 * are the ones of `zone`. It throws a `RangeError` for a zone that this browser does not know.
 */
export function startRangeText(from: Date, to: Date, zone: string): string {
  const day = new Intl.DateTimeFormat('en-US', { timeZone: zone, weekday: 'long', month: 'long', day: 'numeric' }).format(from)
  const clock = new Intl.DateTimeFormat('en-GB', { timeZone: zone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  const [first, last] = [clock.format(from), clock.format(to)]
  return first === last
    ? `${day}, at ${first}`
    : `${day}, between ${first} and ${last}`
}

/**
 * A next start as a short text for a row, in the zone of this browser: "10:17" today, "Tomorrow, 02:30", "Mon, 09:00" in the
 * next 6 days, and "Jan 11, 09:00" after them.
 */
export function shortStartText(at: Date, now: Date): string {
  const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(at)
  const midnight = (day: Date) => new Date(day.getFullYear(), day.getMonth(), day.getDate()).getTime()
  // Rounded, because a day can have 23 or 25 hours.
  const days = Math.round((midnight(at) - midnight(now)) / 86_400_000)
  if (days === 0)
    return clock
  const day = days === 1
    ? 'Tomorrow'
    : new Intl.DateTimeFormat('en-US', days > 1 && days < 7 ? { weekday: 'short' } : { month: 'short', day: 'numeric' }).format(at)
  return `${day}, ${clock}`
}
