const MINUTE_MS = 60_000

export interface SnoozeChoice {
  label: string
  /** When the entry returns, on the clock of this device. */
  until: (now: Date) => Date
}

function after(minutes: number): SnoozeChoice['until'] {
  return now => new Date(now.getTime() + minutes * MINUTE_MS)
}

/** What a click on the alarm clock itself does. */
export const DEFAULT_SNOOZE: SnoozeChoice = { label: '30 Minutes', until: after(30) }
/** The name of the alarm clock. The pages of the site quote it, so it is one literal text. */
export const DEFAULT_SNOOZE_NAME = 'Snooze for 30 Minutes'

export const SNOOZE_CHOICES: readonly SnoozeChoice[] = [
  DEFAULT_SNOOZE,
  { label: '2 Hours', until: after(120) },
  {
    label: 'Until Tomorrow at 9:00',
    // The parts of a local date, and not 24 hours: a day with a change of the clock is longer or shorter.
    until: now => new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1, 9),
  },
]
