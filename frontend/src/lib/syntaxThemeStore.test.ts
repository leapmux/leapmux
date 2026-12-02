import { afterEach, describe, expect, it, vi } from 'vitest'
import * as syntaxThemes from '~/lib/syntaxThemes'
import { syntaxPairFor } from '~/lib/syntaxThemes'
import { setSyntaxThemePair, syntaxThemePair } from '~/lib/syntaxThemeState'
import {
  _resetSyntaxThemeForTests,
  onSyntaxThemeApplied,
  onSyntaxThemeChange,
  resolveSyntaxSelection,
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
  _resetSyntaxThemeForTests()
  themeStore.applyTheme({ name: 'default', mode: 'light' })
})

describe('resolveSyntaxSelection', () => {
  it('follows the UI palette and variant under the sentinel', () => {
    const dark = resolveSyntaxSelection(MATCH_BOTH, { name: 'catppuccin', mode: 'dark' }, 'light', 'dark')
    expect(dark.pair).toEqual(syntaxPairFor('catppuccin'))
    expect(dark.variant.id).toBe('catppuccin-mocha')

    const light = resolveSyntaxSelection(MATCH_BOTH, { name: 'catppuccin', mode: 'light' }, 'dark', 'light')
    expect(light.pair).toEqual(syntaxPairFor('catppuccin'))
    expect(light.variant.id).toBe('catppuccin-latte')
  })

  it('emits both halves while following so CSS switches polarity without re-tokenizing', () => {
    const { pair } = resolveSyntaxSelection(MATCH_BOTH, { name: 'nord', mode: 'light' }, 'dark', 'light')
    expect(pair.light).not.toBe(pair.dark)
    expect(pair).toEqual(syntaxPairFor('nord'))
  })

  it('carries the UI flavour, not just the UI palette', () => {
    expect(resolveSyntaxSelection(
      MATCH_BOTH,
      {
        name: 'catppuccin',
        mode: 'dark',
        variant: { dark: 'catppuccin-macchiato' },
      },
      'dark',
      'dark',
    ).variant.id).toBe('catppuccin-macchiato')
  })

  it('keeps its own palette and pinned polarity against the app', () => {
    const pinned = resolveSyntaxSelection({ name: 'nord', mode: 'light' }, { name: 'catppuccin', mode: 'light' }, 'light', 'light')
    expect(pinned.pair).toEqual({ light: syntaxPairFor('nord').light, dark: syntaxPairFor('nord').light })
    expect(pinned.variant.id).toBe('nord-light')

    const pinnedDark = resolveSyntaxSelection({ name: 'gruvbox', mode: 'dark' }, { name: 'default', mode: 'light' }, 'light', 'light')
    expect(pinnedDark.pair).toEqual({ light: syntaxPairFor('gruvbox').dark, dark: syntaxPairFor('gruvbox').dark })
    expect(pinnedDark.variant.id).toBe('gruvbox-dark-medium')

    const pinnedLight = resolveSyntaxSelection({ name: 'gruvbox', mode: 'light' }, { name: 'default', mode: 'dark' }, 'dark', 'dark')
    expect(pinnedLight.pair).toEqual({ light: syntaxPairFor('gruvbox').light, dark: syntaxPairFor('gruvbox').light })
    expect(pinnedLight.variant.id).toBe('gruvbox-light-medium')
  })

  it('falls back to the default pair for an unknown palette', () => {
    expect(resolveSyntaxSelection({ name: 'from-the-future', mode: 'dark' }, { name: 'nord', mode: 'dark' }, 'dark', 'dark').pair)
      .toEqual({ light: syntaxPairFor('default').dark, dark: syntaxPairFor('default').dark })
  })

  it('honours a pinned contrast level', () => {
    expect(resolveSyntaxSelection(
      {
        name: 'gruvbox',
        mode: 'dark',
        variant: { dark: 'gruvbox-dark-soft' },
      },
      { name: 'default', mode: 'light' },
      'light',
      'light',
    ).variant.id).toBe('gruvbox-dark-soft')
  })

  it('follows the OS on a pinned palette whose mode is system', () => {
    const pref = { name: 'ayu', mode: 'system' } as const
    const underDarkOs = resolveSyntaxSelection(pref, { name: 'ayu', mode: 'light' }, 'dark', 'light')
    expect(underDarkOs.pair).toEqual({ light: syntaxPairFor('ayu').dark, dark: syntaxPairFor('ayu').dark })
    expect(underDarkOs.variant.id).toBe('ayu-dark')

    const underLightOs = resolveSyntaxSelection(pref, { name: 'ayu', mode: 'dark' }, 'light', 'dark')
    expect(underLightOs.pair).toEqual({ light: syntaxPairFor('ayu').light, dark: syntaxPairFor('ayu').light })
    expect(underLightOs.variant.id).toBe('ayu-light')

    const nordPref = { name: 'nord', mode: 'system' } as const
    expect(resolveSyntaxSelection(nordPref, { name: 'default', mode: 'light' }, 'dark', 'light').variant.id).toBe('nord-dark')
    expect(resolveSyntaxSelection(nordPref, { name: 'default', mode: 'dark' }, 'light', 'dark').variant.id).toBe('nord-light')
  })

  it('ignores a stray pinned mode beside the sentinel palette and reads a stray sentinel mode as following the app', () => {
    expect(resolveSyntaxSelection({ name: 'match-ui', mode: 'dark' }, { name: 'ayu', mode: 'light' }, 'light', 'light').pair)
      .toEqual(syntaxPairFor('ayu'))

    const halfSentinel = resolveSyntaxSelection(
      { name: 'gruvbox', mode: 'match-ui' },
      { name: 'default', mode: 'dark' },
      'light',
      'dark',
    )
    expect(halfSentinel.pair).toEqual(syntaxPairFor('gruvbox'))
    expect(halfSentinel.variant.id).toBe('gruvbox-dark-medium')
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
        const { pair, variant } = resolveSyntaxSelection(pref, ui, os, uiMode)
        expect([pair.light, pair.dark], `${variant.id} is outside the pair`).toContain(variant.syntax)
      }
    }
  })
})

describe('setSyntaxTheme, syntaxCodePolarity, and onSyntaxThemeApplied', () => {
  it('loads the new pair before switching, writes DOM attributes atomically, and populates getLoadedSyntaxTheme', async () => {
    const order: string[] = []
    const origLoad = syntaxThemes.loadSyntaxPair
    vi.spyOn(syntaxThemes, 'loadSyntaxPair').mockImplementation(async (pair) => {
      order.push(`load:${pair.light},${pair.dark}`)
      return origLoad(pair)
    })
    const offChange = onSyntaxThemeChange(() => {
      order.push(`invalidated:${document.documentElement.getAttribute('data-code-variant')}`)
    })
    try {
      await setSyntaxTheme({
        pair: { light: 'ayu-light', dark: 'ayu-dark' },
        variant: { id: 'ayu-dark', polarity: 'dark' },
      })
      expect(order).toEqual(['load:ayu-light,ayu-dark', 'invalidated:ayu-dark'])
      expect(syntaxThemePair()).toEqual({ light: 'ayu-light', dark: 'ayu-dark' })
      expect(syntaxCodePolarity()).toBe('dark')
      expect(document.documentElement.getAttribute('data-code-variant')).toBe('ayu-dark')
      expect(document.documentElement.getAttribute('data-code-polarity')).toBe('dark')
      expect(syntaxThemes.getLoadedSyntaxTheme('ayu-light')?.id).toBe('ayu-light')
      expect(syntaxThemes.getLoadedSyntaxTheme('ayu-dark')?.id).toBe('ayu-dark')
    }
    finally {
      offChange()
    }
  })

  it('tracks themeStore.resolvedMode() before any explicit polarity is pushed and resets via _resetSyntaxThemeForTests', () => {
    themeStore.applyTheme({ name: 'default', mode: 'dark' })
    expect(syntaxCodePolarity()).toBe('dark')

    themeStore.applyTheme({ name: 'default', mode: 'light' })
    expect(syntaxCodePolarity()).toBe('light')
  })

  it('updates syntaxCodePolarity and DOM attributes on a polarity-only flip without reloading or bumping generation', async () => {
    await setSyntaxTheme({
      pair: { light: 'nord-light', dark: 'nord' },
      variant: { id: 'nord-light', polarity: 'light' },
    })
    const generation = syntaxThemeGeneration()
    const invalidate = vi.fn()
    const applied = vi.fn()
    const loadSpy = vi.spyOn(syntaxThemes, 'loadSyntaxPair')
    const offChange = onSyntaxThemeChange(invalidate)
    const offApplied = onSyntaxThemeApplied(applied)

    try {
      await setSyntaxTheme({
        pair: { light: 'nord-light', dark: 'nord' },
        variant: { id: 'nord-dark', polarity: 'dark' },
      })
      expect(syntaxCodePolarity()).toBe('dark')
      expect(document.documentElement.getAttribute('data-code-variant')).toBe('nord-dark')
      expect(document.documentElement.getAttribute('data-code-polarity')).toBe('dark')
      expect(loadSpy).not.toHaveBeenCalled()
      expect(invalidate).not.toHaveBeenCalled()
      expect(applied).not.toHaveBeenCalled()
      expect(syntaxThemeGeneration()).toBe(generation)
    }
    finally {
      offChange()
      offApplied()
    }

    _resetSyntaxThemeForTests()
    themeStore.applyTheme({ name: 'default', mode: 'light' })
    expect(syntaxCodePolarity()).toBe('light')
    expect(document.documentElement.getAttribute('data-code-variant')).toBeNull()
    expect(document.documentElement.getAttribute('data-code-polarity')).toBeNull()
  })

  it('bumps generation and clears registered caches when switching pairs', async () => {
    const before = syntaxThemeGeneration()
    const first = vi.fn()
    const second = vi.fn()
    const off1 = onSyntaxThemeChange(first)
    const off2 = onSyntaxThemeChange(second)
    try {
      await setSyntaxTheme({
        pair: { light: 'solarized-light', dark: 'solarized-dark' },
        variant: { id: 'solarized-light', polarity: 'light' },
      })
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
    await setSyntaxTheme({
      pair: { light: 'one-light', dark: 'one-dark-pro' },
      variant: { id: 'one-light', polarity: 'light' },
    })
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
      await expect(setSyntaxTheme({
        pair: { light: 'everforest-light', dark: 'everforest-dark' },
        variant: { id: 'everforest-light', polarity: 'light' },
      }))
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
    const a = setSyntaxTheme({
      pair: { light: 'github-light', dark: 'github-dark' },
      variant: { id: 'default-light', polarity: 'light' },
    })
    const b = setSyntaxTheme({
      pair: { light: 'gruvbox-light-medium', dark: 'gruvbox-dark-medium' },
      variant: { id: 'gruvbox-dark-medium', polarity: 'dark' },
    })
    await Promise.all([a, b])

    expect(syntaxThemePair()).toEqual({ light: 'gruvbox-light-medium', dark: 'gruvbox-dark-medium' })
    expect(syntaxCodePolarity()).toBe('dark')
    expect(document.documentElement.getAttribute('data-code-variant')).toBe('gruvbox-dark-medium')
    expect(document.documentElement.getAttribute('data-code-polarity')).toBe('dark')
  })

  it('keeps committed pair and DOM attributes consistent when a queued load fails', async () => {
    const origLoad = syntaxThemes.loadSyntaxPair
    vi.spyOn(syntaxThemes, 'loadSyntaxPair').mockImplementation(async (pair) => {
      if (pair.light === 'rose-pine-dawn')
        throw new Error('chunk load failed')
      return origLoad(pair)
    })

    const first = setSyntaxTheme({
      pair: { light: 'nord-light', dark: 'nord' },
      variant: { id: 'nord-dark', polarity: 'dark' },
    })
    const second = setSyntaxTheme({
      pair: { light: 'rose-pine-dawn', dark: 'rose-pine' },
      variant: { id: 'rose-pine-dawn', polarity: 'light' },
    })

    await expect(first).resolves.toBeUndefined()
    await expect(second).rejects.toThrow('chunk load failed')

    expect(syntaxThemePair()).toEqual({ light: 'nord-light', dark: 'nord' })
    expect(syntaxCodePolarity()).toBe('dark')
    expect(document.documentElement.getAttribute('data-code-variant')).toBe('nord-dark')
    expect(document.documentElement.getAttribute('data-code-polarity')).toBe('dark')

    vi.restoreAllMocks()
    await setSyntaxTheme({
      pair: { light: 'catppuccin-latte', dark: 'catppuccin-mocha' },
      variant: { id: 'catppuccin-mocha', polarity: 'dark' },
    })
    expect(syntaxThemePair()).toEqual({ light: 'catppuccin-latte', dark: 'catppuccin-mocha' })
    expect(document.documentElement.getAttribute('data-code-variant')).toBe('catppuccin-mocha')
  })
})
