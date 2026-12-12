import { describe, expect, it } from 'vitest'
import { formatBytes } from './formatBytes'

describe('formatBytes', () => {
  it.each([
    [0, '0 B'],
    [1, '1 B'],
    [1023, '1023 B'],
    [1024, '1.0 KiB'],
    [1025, '1.0 KiB'],
    [1280, '1.3 KiB'],
    [1536, '1.5 KiB'],
    [1024 ** 2 - 1, '1024.0 KiB'],
    [1024 ** 2, '1.0 MiB'],
    [1024 ** 2 + 1, '1.0 MiB'],
    [1024 ** 3 - 1, '1024.0 MiB'],
    [1024 ** 3, '1.0 GiB'],
    [1024 ** 3 + 1, '1.0 GiB'],
    [1024 ** 4 - 1, '1024.0 GiB'],
    [1024 ** 4, '1.0 TiB'],
    [1024 ** 4 + 1, '1.0 TiB'],
    [1024 ** 5, '1024.0 TiB'],
  ] as const)('formats %i whole bytes with the unit selected before rounding', (bytes, label) => {
    expect.soft(formatBytes(bytes)).toBe(label)
    expect(formatBytes(BigInt(bytes))).toBe(label)
  })

  it.each([
    -1,
    -1n,
    Number.NaN,
    Number.POSITIVE_INFINITY,
    Number.NEGATIVE_INFINITY,
  ])('displays invalid count %s as zero', (bytes) => {
    expect(formatBytes(bytes)).toBe('0 B')
  })

  it('truncates fractional bytes', () => {
    expect(formatBytes(1.9)).toBe('1 B')
    expect(formatBytes(1023.9)).toBe('1023 B')
    expect(formatBytes(1279.9)).toBe('1.2 KiB')
  })

  it('rounds large byte counts without losing precision', () => {
    const tib = 1024n ** 4n
    expect.soft(formatBytes((1n << 64n) + 3n * tib / 4n - 1n)).toBe('16777216.7 TiB')
    expect.soft(formatBytes((1n << 64n) - 1n)).toBe('16777216.0 TiB')
    expect(formatBytes(10n ** 400n * tib)).toBe(`1${'0'.repeat(400)}.0 TiB`)
  })
})
