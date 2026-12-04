import { describe, expect, it, vi } from 'vitest'
import { containsAnsi, stripAnsi, stripAnsiPrefix, stripUnsupportedAnsiControls } from './ansiControls'

const ESC = '\x1B'
const RED = `${ESC}[31m`
const GREEN = `${ESC}[32m`
const RESET = `${ESC}[0m`
describe('containsAnsi', () => {
  it('detects a foreground color escape', () => {
    expect(containsAnsi(`${RED}hello${RESET}`)).toBe(true)
  })

  it('detects a bare style escape with no parameters', () => {
    expect(containsAnsi(`${ESC}[m`)).toBe(true)
  })

  it('detects a lone reset SGR escape', () => {
    expect(containsAnsi(`${ESC}[0m`)).toBe(true)
  })

  it('detects a multi-parameter SGR escape (e.g. bold + bright red)', () => {
    expect(containsAnsi(`${ESC}[1;91mhello${RESET}`)).toBe(true)
  })

  it('detects a 256-color SGR escape', () => {
    expect(containsAnsi(`${ESC}[38;5;196mred${RESET}`)).toBe(true)
  })

  it('detects a truecolor (24-bit) SGR escape', () => {
    expect(containsAnsi(`${ESC}[38;2;255;0;0mred${RESET}`)).toBe(true)
  })

  it('detects a lone bold SGR escape', () => {
    expect(containsAnsi(`${ESC}[1mbold${RESET}`)).toBe(true)
  })

  it('detects a lone underline SGR escape', () => {
    expect(containsAnsi(`${ESC}[4munderline${RESET}`)).toBe(true)
  })

  it('returns false for plain text', () => {
    expect(containsAnsi('hello world')).toBe(false)
  })

  it('returns false for an empty string', () => {
    expect(containsAnsi('')).toBe(false)
  })

  it('detects non-SGR CSI control escapes that the stripper removes', () => {
    expect(containsAnsi(`${ESC}[A`)).toBe(true)
    expect(containsAnsi(`${ESC}[2K`)).toBe(true)
  })

  it('detects OSC control escapes that the stripper removes', () => {
    expect(containsAnsi(`${ESC}]8;;https://example.com${ESC}\\link${ESC}]8;;${ESC}\\`)).toBe(true)
  })
})

describe('stripAnsi', () => {
  it('strips CSI controls beyond SGR while preserving printable text', () => {
    expect(stripAnsi(`${GREEN}ok${RESET}${ESC}[2K\rnext${ESC}[A`)).toBe('ok\rnext')
  })

  it('strips OSC controls while preserving surrounding text', () => {
    expect(stripAnsi(`before${ESC}]8;;https://example.com${ESC}\\link${ESC}]8;;${ESC}\\after`)).toBe('beforelinkafter')
  })

  it('strips BEL-terminated OSC and single-char escapes while preserving bare ESC', () => {
    expect(stripAnsi(`a${ESC}]0;title\x07b${ESC}Dc${ESC}x`)).toBe(`abc${ESC}x`)
  })
})

describe('ansi control string parsing', () => {
  it.each(['P', 'X', '^', '_'])('removes the payload of a %s control string through its terminator', (introducer) => {
    const control = `${ESC + introducer}device data${ESC}\\`
    expect(stripUnsupportedAnsiControls(`a${control}b`)).toBe('ab')
    expect(stripAnsi(`a${control}b`)).toBe('ab')
    expect(stripAnsiPrefix(`a${control}bc`, 2)).toBe('ab')
    expect(stripAnsi(`a${ESC}${introducer}unfinished`)).toBe('a')
  })
})

describe('stripAnsiPrefix', () => {
  it('limits its search for escapes after a short visible prefix', () => {
    const run = 'x'.repeat(50_000)
    const lengths: number[] = []
    const original = String.prototype.indexOf
    const search = vi.spyOn(String.prototype, 'indexOf').mockImplementation(function (this: string, pattern: string, start?: number) {
      const index = original.call(this, pattern, start)
      if (pattern === ESC) {
        lengths.push((index < 0
          ? this.length
          : index) - (start ?? 0))
      }
      return index
    })
    let prefix: string
    try {
      prefix = stripAnsiPrefix(RED + run + RESET, 8)
    }
    finally {
      search.mockRestore()
    }
    expect(prefix).toBe('xxxxxxxx')
    expect(lengths.every(length => length <= 8)).toBe(true)
  })

  it('returns empty string for empty input and non-positive or NaN limits', () => {
    expect(stripAnsiPrefix('', 10)).toBe('')
    expect(stripAnsiPrefix('plain', 0)).toBe('')
    expect(stripAnsiPrefix('plain', -3)).toBe('')
    expect(stripAnsiPrefix('plain', Number.NaN)).toBe('')
    expect(stripAnsiPrefix(`${RED}colored${RESET}`, 0)).toBe('')
    expect(stripAnsiPrefix(`${RED}colored${RESET}`, -3)).toBe('')
    expect(stripAnsiPrefix(`${RED}colored${RESET}`, Number.NaN)).toBe('')
  })

  it('handles no-ESC text under, at, and over maxLength', () => {
    expect(stripAnsiPrefix('abcdef', 10)).toBe('abcdef')
    expect(stripAnsiPrefix('abcdef', 6)).toBe('abcdef')
    expect(stripAnsiPrefix('abcdef', 3)).toBe('abc')
  })

  it('strips CSI, BEL/ST OSC, and single-char escapes while stopping at maxLength visible code units', () => {
    const input = `ab${RED}cd${RESET}${ESC}]0;title\x07ef${ESC}]8;;https://example.com${ESC}\\gh${ESC}Dij`
    expect(stripAnsiPrefix(input, 2)).toBe('ab')
    expect(stripAnsiPrefix(input, 4)).toBe('abcd')
    expect(stripAnsiPrefix(input, 7)).toBe('abcdefg')
    expect(stripAnsiPrefix(input, 100)).toBe('abcdefghij')
    expect(stripAnsiPrefix(input, Number.POSITIVE_INFINITY)).toBe('abcdefghij')
  })

  it('preserves bare unrecognized ESC sequences and slices oversized ANSI lines cleanly', () => {
    expect(stripAnsiPrefix(`a${ESC}xb${RED}cd${RESET}`, 4)).toBe(`a${ESC}xb`)
    expect(stripAnsiPrefix(`${ESC}[31m`, 5)).toBe('')
    expect(stripAnsiPrefix(`${ESC}[31`, 5)).toBe('')
    expect(stripAnsiPrefix(`${ESC}]0;unterminated`, 5)).toBe('')
    const huge = `${RED}${'x'.repeat(20)}${RESET}`.repeat(10_000)
    expect(stripAnsiPrefix(huge, 25)).toBe('x'.repeat(25))
  })
})
