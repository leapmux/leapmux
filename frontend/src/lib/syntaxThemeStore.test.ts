import { afterEach, describe, expect, it, vi } from 'vitest'
import * as syntaxThemes from '~/lib/syntaxThemes'
import { syntaxPairFor } from '~/lib/syntaxThemes'
import { setSyntaxThemePair, syntaxThemePair } from '~/lib/syntaxThemeState'
import {
  _resetSyntaxCodePolarityForTests,
  onSyntaxThemeApplied,
  onSyntaxThemeChange,
  resolveSyntaxPair,
  resolveSyntaxVariant,
  setSyntaxTheme,
  syntaxCodePolarity,
  syntaxThemeGeneration,
} from '~/lib/syntaxThemeStore'
import { themeStore } from '~/lib/themeStore'

const MATCH_BOTH = { name: 'match-ui', mode: 'match-ui' } as const
const DEFAULT_PAIR = syntaxPairFor('default')

afterEach(() => {
  vi.restoreAllMocks()
  setSyntaxThemePair(DEFAULT_PAIR)
  _resetSyntaxCodePolarityForTests()
  themeStore.applyTheme({ name: 'default', mode: 'light' })
})

describe('resolveSyntaxPair', () => {
  it('follows the UI palette under the sentinel', () => {
    expect(resolveSyntaxPair(MATCH_BOTH, { name: 'catppuccin', mode: 'dark' }, 'dark'))
      .toEqual(syntaxPairFor('catppuccin'))
  })

  it('emits both halves while following so CSS switches polarity without re-tokenizing', () => {
    const pair = resolveSyntaxPair(MATCH_BOTH, { name: 'nord', mode: 'light' }, 'dark')
    expect(pair.light).not.toBe(pair.dark)
    expect(pair).toEqual(syntaxPairFor('nord'))
  })

  it('keeps its own palette when one is pinned', () => {
    const pinned = resolveSyntaxPair({ name: 'nord', mode: 'light' }, { name: 'catppuccin', mode: 'light' }, 'light')
    expect(pinned).toEqual({ light: syntaxPairFor('nord').light, dark: syntaxPairFor('nord').light })
  })

  it('falls back to the default pair for an unknown palette', () => {
    expect(resolveSyntaxPair({ name: 'from-the-future', mode: 'dark' }, { name: 'nord', mode: 'dark' }, 'dark'))
      .toEqual({ light: syntaxPairFor('default').dark, dark: syntaxPairFor('default').dark })
  })

  it('collapses both halves when the syntax mode is pinned', () => {
    const pinnedDark = resolveSyntaxPair({ name: 'gruvbox', mode: 'dark' }, { name: 'gruvbox', mode: 'light' }, 'light')
    expect(pinnedDark).toEqual({ light: syntaxPairFor('gruvbox').dark, dark: syntaxPairFor('gruvbox').dark })

    const pinnedLight = resolveSyntaxPair({ name: 'gruvbox', mode: 'light' }, { name: 'gruvbox', mode: 'dark' }, 'dark')
    expect(pinnedLight).toEqual({ light: syntaxPairFor('gruvbox').light, dark: syntaxPairFor('gruvbox').light })
  })

  it('reads the OS through system independently of the app mode', () => {
    const underDarkOs = resolveSyntaxPair({ name: 'ayu', mode: 'system' }, { name: 'ayu', mode: 'light' }, 'dark')
    expect(underDarkOs).toEqual({ light: syntaxPairFor('ayu').dark, dark: syntaxPairFor('ayu').dark })

    const underLightOs = resolveSyntaxPair({ name: 'ayu', mode: 'system' }, { name: 'ayu', mode: 'dark' }, 'light')
    expect(underLightOs).toEqual({ light: syntaxPairFor('ayu').light, dark: syntaxPairFor('ayu').light })
  })

  it('ignores a stray pinned mode beside the sentinel palette', () => {
    expect(resolveSyntaxPair({ name: 'match-ui', mode: 'dark' }, { name: 'ayu', mode: 'light' }, 'light'))
      .toEqual(syntaxPairFor('ayu'))
  })

  it('reads a stray sentinel mode as following the app', () => {
    expect(resolveSyntaxPair({ name: 'one', mode: 'match-ui' }, { name: 'nord', mode: 'dark' }, 'dark'))
      .toEqual(syntaxPairFor('one'))
  })
})

describe('resolveSyntaxVariant', () => {
  it('wears the UI variant under the sentinel', () => {
    expect(resolveSyntaxVariant(MATCH_BOTH, { name: 'catppuccin', mode: 'dark' }, 'light', 'dark').id)
      .toBe('catppuccin-mocha')
    expect(resolveSyntaxVariant(MATCH_BOTH, { name: 'catppuccin', mode: 'light' }, 'dark', 'light').id)
      .toBe('catppuccin-latte')
  })

  it('carries the UI flavour, not just the UI palette', () => {
    expect(resolveSyntaxVariant(
      MATCH_BOTH,
      {
        name: 'catppuccin',
        mode: 'dark',
        variant: { dark: 'catppuccin-macchiato' },
      },
      'dark',
      'dark',
    ).id).toBe('catppuccin-macchiato')
  })

  it('wears the pinned palette at the pinned polarity against the app', () => {
    expect(resolveSyntaxVariant({ name: 'gruvbox', mode: 'dark' }, { name: 'default', mode: 'light' }, 'light', 'light').id)
      .toBe('gruvbox-dark-medium')
    expect(resolveSyntaxVariant({ name: 'gruvbox', mode: 'light' }, { name: 'default', mode: 'dark' }, 'dark', 'dark').id)
      .toBe('gruvbox-light-medium')
  })

  it('honours a pinned contrast level', () => {
    expect(resolveSyntaxVariant(
      {
        name: 'gruvbox',
        mode: 'dark',
        variant: { dark: 'gruvbox-dark-soft' },
      },
      { name: 'default', mode: 'light' },
      'light',
      'light',
    ).id).toBe('gruvbox-dark-soft')
  })

  it('follows the OS on a pinned palette whose mode is system', () => {
    const pref = { name: 'nord', mode: 'system' } as const
    expect(resolveSyntaxVariant(pref, { name: 'default', mode: 'light' }, 'dark', 'light').id).toBe('nord-dark')
    expect(resolveSyntaxVariant(pref, { name: 'default', mode: 'dark' }, 'light', 'dark').id).toBe('nord-light')
  })

  it('reads a stray half-sentinel the same way as resolveSyntaxPair', () => {
    expect(resolveSyntaxVariant(
      { name: 'gruvbox', mode: 'match-ui' },
      { name: 'default', mode: 'dark' },
      'light',
      'dark',
    ).id).toBe('gruvbox-dark-medium')
  })

  it.each([
    [
      'match-ui',
      { name: 'match-ui', mode: 'match-ui' } as const,
    ],
    [
      'a pinned dark palette',
      { name: 'gruvbox', mode: 'dark' } as const,
    ],
    [
      'a pinned light palette',
      { name: 'rose-pine', mode: 'light' } as const,
    ],
    [
      'a pinned palette on system',
      { name: 'nord', mode: 'system' } as const,
    ],
  ])('specifies a syntax theme the pair also tokenizes with, under %s', (_label, pref) => {
    for (const ui of [
      { name: 'catppuccin', mode: 'light' } as const,
      { name: 'default', mode: 'dark' } as const,
    ]) {
      for (const os of ['light', 'dark'] as const) {
        const uiMode = ui.mode === 'light'
          ? 'light'
          : 'dark'
        const pair = resolveSyntaxPair(pref, ui, os)
        const worn = resolveSyntaxVariant(pref, ui, os, uiMode)
        expect([pair.light, pair.dark], `${worn.id} is outside the pair`).toContain(worn.syntax)
      }
    }
  })
})

describe('setSyntaxTheme, syntaxCodePolarity, and onSyntaxThemeApplied', () => {
  it('loads the new pair before switching and populates getLoadedSyntaxTheme', async () => {
    const order: string[] = []
    const origLoad = syntaxThemes.loadSyntaxPair
    vi.spyOn(syntaxThemes, 'loadSyntaxPair').mockImplementation(async (pair) => {
      order.push(`load:${pair.light},${pair.dark}`)
      return origLoad(pair)
    })
    const offChange = onSyntaxThemeChange(() => order.push('invalidated'))
    try {
      await setSyntaxTheme({ light: 'ayu-light', dark: 'ayu-dark' }, 'dark')
      expect(order).toEqual(['load:ayu-light,ayu-dark', 'invalidated'])
      expect(syntaxThemePair()).toEqual({ light: 'ayu-light', dark: 'ayu-dark' })
      expect(syntaxCodePolarity()).toBe('dark')
      expect(syntaxThemes.getLoadedSyntaxTheme('ayu-light')?.id).toBe('ayu-light')
      expect(syntaxThemes.getLoadedSyntaxTheme('ayu-dark')?.id).toBe('ayu-dark')
    }
    finally {
      offChange()
    }
  })

  it('tracks themeStore.resolvedMode() before any explicit polarity is pushed and resets via _resetSyntaxCodePolarityForTests', () => {
    themeStore.applyTheme({ name: 'default', mode: 'dark' })
    expect(syntaxCodePolarity()).toBe('dark')

    themeStore.applyTheme({ name: 'default', mode: 'light' })
    expect(syntaxCodePolarity()).toBe('light')
  })

  it('updates syntaxCodePolarity on a polarity-only flip without reloading or bumping generation', async () => {
    await setSyntaxTheme({ light: 'nord-light', dark: 'nord' }, 'light')
    const generation = syntaxThemeGeneration()
    const invalidate = vi.fn()
    const applied = vi.fn()
    const loadSpy = vi.spyOn(syntaxThemes, 'loadSyntaxPair')
    const offChange = onSyntaxThemeChange(invalidate)
    const offApplied = onSyntaxThemeApplied(applied)

    try {
      await setSyntaxTheme({ light: 'nord-light', dark: 'nord' }, 'dark')
      expect(syntaxCodePolarity()).toBe('dark')
      expect(loadSpy).not.toHaveBeenCalled()
      expect(invalidate).not.toHaveBeenCalled()
      expect(applied).not.toHaveBeenCalled()
      expect(syntaxThemeGeneration()).toBe(generation)
    }
    finally {
      offChange()
      offApplied()
    }

    _resetSyntaxCodePolarityForTests()
    themeStore.applyTheme({ name: 'default', mode: 'light' })
    expect(syntaxCodePolarity()).toBe('light')
  })

  it('bumps generation and clears registered caches when switching pairs', async () => {
    const before = syntaxThemeGeneration()
    const first = vi.fn()
    const second = vi.fn()
    const off1 = onSyntaxThemeChange(first)
    const off2 = onSyntaxThemeChange(second)
    try {
      await setSyntaxTheme({ light: 'solarized-light', dark: 'solarized-dark' })
      expect(syntaxThemeGeneration()).not.toBe(before)
      expect(first).toHaveBeenCalledTimes(1)
      expect(second).toHaveBeenCalledTimes(1)
    }
    finally {
      off1()
      off2()
    }
  })

  it('stops invalidating after unsubscribe', async () => {
    const invalidate = vi.fn()
    const unsubscribe = onSyntaxThemeChange(invalidate)
    unsubscribe()
    await setSyntaxTheme({ light: 'one-light', dark: 'one-dark-pro' })
    expect(invalidate).not.toHaveBeenCalled()
  })

  it('invokes onSyntaxThemeApplied fire-and-forget and isolates sync throws and async rejections', async () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const seen: syntaxThemes.SyntaxThemePair[] = []
    const offThrow = onSyntaxThemeApplied(() => {
      throw new Error('sync listener boom')
    })
    const offReject = onSyntaxThemeApplied(async () => {
      throw new Error('async listener boom')
    })
    const offOk = onSyntaxThemeApplied((pair) => {
      seen.push(pair)
    })

    try {
      const before = syntaxThemeGeneration()
      await expect(setSyntaxTheme({ light: 'everforest-light', dark: 'everforest-dark' }))
        .resolves
        .toBeUndefined()
      expect(syntaxThemeGeneration()).toBe(before + 1)

      // Flush fire-and-forget microtasks.
      await Promise.resolve()
      await Promise.resolve()

      expect(seen).toEqual([
        { light: 'everforest-light', dark: 'everforest-dark' },
      ])
      expect(warnSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      offThrow()
      offReject()
      offOk()
    }
  })

  it('serializes overlapping changes so the last one wins', async () => {
    const a = setSyntaxTheme({ light: 'github-light', dark: 'github-dark' })
    const b = setSyntaxTheme({ light: 'gruvbox-light-medium', dark: 'gruvbox-dark-medium' }, 'dark')
    await Promise.all([a, b])

    expect(syntaxThemePair()).toEqual({ light: 'gruvbox-light-medium', dark: 'gruvbox-dark-medium' })
    expect(syntaxCodePolarity()).toBe('dark')
  })

  it('leaves the old pair live when loadSyntaxPair fails and keeps serving later changes', async () => {
    const before = syntaxThemePair()
    const loadSpy = vi.spyOn(syntaxThemes, 'loadSyntaxPair')
      .mockRejectedValueOnce(new Error('chunk load failed'))

    await expect(setSyntaxTheme({ light: 'rose-pine-dawn', dark: 'rose-pine' }))
      .rejects
      .toThrow('chunk load failed')
    expect(syntaxThemePair()).toEqual(before)

    loadSpy.mockRestore()
    await setSyntaxTheme({ light: 'catppuccin-latte', dark: 'catppuccin-mocha' })
    expect(syntaxThemePair()).toEqual({ light: 'catppuccin-latte', dark: 'catppuccin-mocha' })
  })
})
