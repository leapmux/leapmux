const TIME_FORMAT = new Intl.DateTimeFormat('en-US', {
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
})

const MONTH_DAY_FORMAT = new Intl.DateTimeFormat('en-US', {
  month: 'short',
  day: 'numeric',
})

const DAY_FORMAT = new Intl.DateTimeFormat('en-US', {
  weekday: 'short',
  month: 'short',
  day: 'numeric',
})

/** True when both millisecond timestamps fall on the same local calendar day. */
export function sameLocalDay(aMs: number, bMs: number): boolean {
  const a = new Date(aMs)
  const b = new Date(bMs)
  return a.getFullYear() === b.getFullYear()
    && a.getMonth() === b.getMonth()
    && a.getDate() === b.getDate()
}

/**
 * Format a landmark timestamp relative to `nowMs`: "13:26" on the same local calendar day,
 * "Nov 26, 13:26" otherwise, and '' when `atMs` is 0.
 */
export function formatLandmarkTime(atMs: number, nowMs: number): string {
  if (atMs === 0)
    return ''
  const date = new Date(atMs)
  const time = TIME_FORMAT.format(date)
  if (sameLocalDay(atMs, nowMs))
    return time
  return `${MONTH_DAY_FORMAT.format(date)}, ${time}`
}

/** Format the local calendar day of a landmark timestamp ("Thu, Nov 26"). */
export function formatLandmarkDay(atMs: number): string {
  return DAY_FORMAT.format(new Date(atMs))
}

/** Format the "New since ..." label for a read-position timestamp, falling back when `atMs` is 0. */
export function formatNewSinceLabel(atMs: number, nowMs: number): string {
  const time = formatLandmarkTime(atMs, nowMs)
  return time
    ? `New since ${time}`
    : 'New messages'
}

/** Annotate each item with a local-calendar day header whenever the day changes from the previous dated item. */
export function withDayHeaders<T>(
  items: readonly T[],
  timestampOf: (item: T) => number,
): { item: T, dayHeader: string | undefined }[] {
  let lastDayMs = 0
  return items.map((item) => {
    let dayHeader: string | undefined
    const atMs = timestampOf(item)
    if (atMs > 0) {
      if (lastDayMs > 0 && !sameLocalDay(lastDayMs, atMs))
        dayHeader = formatLandmarkDay(atMs)
      lastDayMs = atMs
    }
    return { item, dayHeader }
  })
}
