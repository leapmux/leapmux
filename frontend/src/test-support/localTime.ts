/** Build a local-timezone epoch timestamp in milliseconds using a 1-based month (`1` = January). */
export function localMs(year: number, month: number, day: number, hour: number, minute: number): number {
  return new Date(year, month - 1, day, hour, minute, 0, 0).getTime()
}
