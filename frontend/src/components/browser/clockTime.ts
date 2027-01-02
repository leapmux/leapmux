/** A time of day as `HH:MM:SS`, in this client's time zone, on a 24-hour clock. */
export function formatClockTime(unixMs: bigint): string {
  const time = new Date(Number(unixMs))
  return [
    time.getHours(),
    time.getMinutes(),
    time.getSeconds(),
  ]
    .map(part => String(part).padStart(2, '0'))
    .join(':')
}
