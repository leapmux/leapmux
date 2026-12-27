import { describe, expect, it } from 'vitest'
import { formatMachineOS } from './machineOs'

describe('formatMachineOS', () => {
  it('formats known operating systems case-insensitively and preserves unknown values', () => {
    expect(formatMachineOS('darwin')).toBe('macOS')
    expect(formatMachineOS('DARWIN')).toBe('macOS')
    expect(formatMachineOS('linux')).toBe('Linux')
    expect(formatMachineOS('windows')).toBe('Windows')
    expect(formatMachineOS('Windows')).toBe('Windows')
    expect(formatMachineOS('freebsd')).toBe('freebsd')
    expect(formatMachineOS('')).toBe('')
  })
})
