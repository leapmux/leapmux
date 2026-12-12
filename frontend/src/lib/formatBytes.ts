const BYTE_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB'] as const

/** Select the binary unit before rounding. Keep large file sizes exact. */
export function formatBytes(bytes: number | bigint): string {
  if (bytes < 0 || (typeof bytes === 'number' && !Number.isFinite(bytes)))
    return '0 B'
  const count = typeof bytes === 'bigint'
    ? bytes
    : BigInt(Math.trunc(bytes))
  let divisor = 1n
  let unit = 0
  while (unit < BYTE_UNITS.length - 1 && count >= divisor * 1024n) {
    divisor *= 1024n
    unit++
  }
  if (unit === 0)
    return `${count} ${BYTE_UNITS[0]}`
  const tenths = (count * 10n + divisor / 2n) / divisor
  return `${tenths / 10n}.${tenths % 10n} ${BYTE_UNITS[unit]}`
}
