import type { SyntaxThemePair } from '~/lib/syntaxThemes'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { syntaxPairFor } from '~/lib/syntaxThemes'
import { createPairKeyedCache, dualThemeTokenOptions, setSyntaxThemePair, syntaxThemeKey, syntaxThemePair } from '~/lib/syntaxThemeState'

const DEFAULT_PAIR = syntaxPairFor('default')

afterEach(() => {
  setSyntaxThemePair(DEFAULT_PAIR)
})

describe('syntaxThemePair', () => {
  it('starts on the default theme pair', () => {
    expect(syntaxThemePair()).toEqual(DEFAULT_PAIR)
  })

  it('reports whether the pair actually moved', () => {
    expect(setSyntaxThemePair({ light: 'ayu-light', dark: 'ayu-dark' })).toBe(true)
    expect(setSyntaxThemePair({ light: 'ayu-light', dark: 'ayu-dark' })).toBe(false)
    expect(setSyntaxThemePair({ light: 'ayu-light', dark: 'nord' })).toBe(true)
  })

  it('treats a half-change as a change', () => {
    setSyntaxThemePair({ light: 'one-light', dark: 'one-dark-pro' })
    expect(setSyntaxThemePair({ light: 'one-light', dark: 'nord' })).toBe(true)
    expect(setSyntaxThemePair({ light: 'github-light', dark: 'nord' })).toBe(true)
  })
})

describe('syntaxThemeKey', () => {
  it('distinguishes every pair, including one that shares a half', () => {
    const keys = new Set<string>()
    for (const pair of [
      { light: 'github-light', dark: 'github-dark' },
      { light: 'github-light', dark: 'nord' },
      { light: 'nord-light', dark: 'github-dark' },
      { light: 'nord-light', dark: 'nord' },
    ]) {
      setSyntaxThemePair(pair)
      keys.add(syntaxThemeKey())
    }
    expect(keys.size).toBe(4)
  })

  it('follows the current pair rather than the pair at import time', () => {
    const before = syntaxThemeKey()
    setSyntaxThemePair({ light: 'solarized-light', dark: 'solarized-dark' })
    expect(syntaxThemeKey()).not.toBe(before)
    expect(syntaxThemeKey()).toContain('solarized-light')
    expect(syntaxThemeKey()).toContain('solarized-dark')
  })
})

describe('dualThemeTokenOptions', () => {
  it('returns the current pair with defaultColor off and --hls- prefix', () => {
    setSyntaxThemePair({ light: 'catppuccin-latte', dark: 'catppuccin-mocha' })
    expect(dualThemeTokenOptions()).toEqual({
      themes: {
        light: 'catppuccin-latte',
        dark: 'catppuccin-mocha',
      },
      defaultColor: false,
      cssVariablePrefix: '--hls-',
    })
  })

  it('keeps defaultColor off and --hls- prefix under every pair', () => {
    for (const pair of [
      DEFAULT_PAIR,
      { light: 'nord-light', dark: 'nord' },
    ]) {
      setSyntaxThemePair(pair)
      const opts = dualThemeTokenOptions()
      expect(opts.defaultColor).toBe(false)
      expect(opts.cssVariablePrefix).toBe('--hls-')
    }
  })

  it('keys the emitted variables on light/dark, never on the theme names', () => {
    setSyntaxThemePair({ light: 'gruvbox-light-medium', dark: 'gruvbox-dark-medium' })
    expect(Object.keys(dualThemeTokenOptions().themes).sort()).toEqual(['dark', 'light'])
  })
})

describe('createPairKeyedCache', () => {
  const pairA: SyntaxThemePair = { light: 'github-light', dark: 'github-dark' }
  const pairB: SyntaxThemePair = { light: 'nord', dark: 'nord' }

  it('builds once and reuses for the same pair', () => {
    const build = vi.fn(() => ({}))
    const cache = createPairKeyedCache<object>()

    const first = cache(pairA, build)
    expect(cache(pairA, build)).toBe(first)
    expect(build).toHaveBeenCalledTimes(1)
  })

  it('reuses for an equal pair that is a different object', () => {
    const build = vi.fn(() => ({}))
    const cache = createPairKeyedCache<object>()

    const first = cache(pairA, build)
    expect(cache({ ...pairA }, build)).toBe(first)
    expect(build).toHaveBeenCalledTimes(1)
  })

  it('rebuilds when either half of the pair moves', () => {
    const build = vi.fn(() => ({}))
    const cache = createPairKeyedCache<object>()

    const first = cache(pairA, build)
    const second = cache(pairB, build)
    expect(second).not.toBe(first)
    expect(build).toHaveBeenCalledTimes(2)

    cache({ light: pairB.light, dark: 'ayu-dark' }, build)
    expect(build).toHaveBeenCalledTimes(3)
  })

  it('holds one entry, so returning to an earlier pair rebuilds', () => {
    const build = vi.fn(() => ({}))
    const cache = createPairKeyedCache<object>()

    const first = cache(pairA, build)
    cache(pairB, build)
    expect(cache(pairA, build)).not.toBe(first)
    expect(build).toHaveBeenCalledTimes(3)
  })

  it('keeps two caches independent', () => {
    const cacheA = createPairKeyedCache<string>()
    const cacheB = createPairKeyedCache<string>()

    expect(cacheA(pairA, () => 'a')).toBe('a')
    expect(cacheB(pairA, () => 'b')).toBe('b')
    expect(cacheA(pairA, () => 'never')).toBe('a')
  })
})
