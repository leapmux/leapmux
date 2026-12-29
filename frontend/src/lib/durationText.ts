import { pluralize } from '~/lib/plural'

const UNITS = [[3_600_000, 'hour'], [60_000, 'minute'], [1000, 'second'], [1, 'millisecond']] as const

/**
 * A duration as a person reads it, such as "2 hours 30 minutes". It has each part down to a millisecond, so two different
 * durations never have the same text. `DurationText` in Go writes the same words.
 */
export function durationText(ms: number): string {
  let left = ms
  const parts = UNITS.flatMap(([size, name]) => {
    const count = Math.floor(left / size)
    left %= size
    return count === 0 ? [] : [pluralize(count, name)]
  })
  return parts.join(' ') || '0 minutes'
}

/**
 * An elapsed wall-clock duration as a person reads it, without milliseconds: "less than a second" below 1 second,
 * whole seconds below 1 minute ("42 seconds"), and whole minutes at 1 minute or above ("7 minutes", "2 hours 15 minutes").
 */
export function elapsedText(ms: number): string {
  const clamped = Math.max(0, ms)
  if (clamped < 1000)
    return 'less than a second'
  if (clamped < 60_000)
    return pluralize(Math.floor(clamped / 1000), 'second')
  return durationText(Math.floor(clamped / 60_000) * 60_000)
}

/** How long ago something was, in its largest unit: "1 minute ago", "3 hours ago", or "2 days ago". */
export function agoText(ms: number): string {
  const [size, name] = ([[86_400_000, 'day'], [3_600_000, 'hour'], [60_000, 'minute']] as const).find(([size]) => ms >= size) ?? []
  return size === undefined
    ? 'less than a minute ago'
    : `${pluralize(Math.floor(ms / size), name!)} ago`
}
