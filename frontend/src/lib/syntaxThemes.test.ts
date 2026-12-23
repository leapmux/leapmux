import type { Theme } from '@pierre/highlights/core'
import type { AnsiPalette } from '~/styles/themes'
import { describe, expect, it, vi } from 'vitest'
import {
  getLoadedSyntaxTheme,
  harmonizeZedTheme,
  isSyntaxThemeName,
  LOADABLE_SYNTAX_THEMES,
  loadSyntaxPair,
  loadSyntaxTheme,
  syntaxPairFor,
} from '~/lib/syntaxThemes'
import nordLightBrighter from '~/lib/syntaxThemes/nord-light-brighter.json'
import nordLight from '~/lib/syntaxThemes/nord-light.json'
import tokyoNightDay from '~/lib/syntaxThemes/tokyo-night-day.json'
import { paletteColorToHex } from '~/styles/colorMath'
import { ALL_VARIANTS, DEFAULT_THEME_ID, themeById, THEMES } from '~/styles/themes'

const ANSI_SLOTS: readonly [keyof AnsiPalette, string][] = [
  ['black', 'terminal.ansi.black'],
  ['red', 'terminal.ansi.red'],
  ['green', 'terminal.ansi.green'],
  ['yellow', 'terminal.ansi.yellow'],
  ['blue', 'terminal.ansi.blue'],
  ['magenta', 'terminal.ansi.magenta'],
  ['cyan', 'terminal.ansi.cyan'],
  ['white', 'terminal.ansi.white'],
  ['brightBlack', 'terminal.ansi.bright_black'],
  ['brightRed', 'terminal.ansi.bright_red'],
  ['brightGreen', 'terminal.ansi.bright_green'],
  ['brightYellow', 'terminal.ansi.bright_yellow'],
  ['brightBlue', 'terminal.ansi.bright_blue'],
  ['brightMagenta', 'terminal.ansi.bright_magenta'],
  ['brightCyan', 'terminal.ansi.bright_cyan'],
  ['brightWhite', 'terminal.ansi.bright_white'],
]

const HEX_COLOR_RE = /^#[0-9a-f]{6}(?:[0-9a-f]{2})?$/i

describe('syntax theme catalogue', () => {
  it('gives every variant a loadable syntax theme', () => {
    for (const v of ALL_VARIANTS)
      expect(isSyntaxThemeName(v.syntax), `${v.id} -> ${v.syntax}`).toBe(true)
  })

  it('carries a loader for every unique syntax theme (29 total) and no unreachable loaders', () => {
    const unique = new Set(ALL_VARIANTS.map(v => v.syntax))
    expect(unique.size).toBe(29)
    for (const name of LOADABLE_SYNTAX_THEMES)
      expect(unique.has(name), `${name} is loadable but unreachable`).toBe(true)
    expect(LOADABLE_SYNTAX_THEMES).toHaveLength(unique.size)
  })

  it('pairs a distinct light and dark half for every theme', () => {
    for (const theme of THEMES) {
      const pair = syntaxPairFor(theme.id)
      expect(pair.light, `${theme.id} uses one theme for both polarities`).not.toBe(pair.dark)
    }
  })

  it('falls back to the default pair for an unknown theme id', () => {
    expect(syntaxPairFor('from-the-future')).toEqual(syntaxPairFor(DEFAULT_THEME_ID))
    expect(syntaxPairFor('')).toEqual(syntaxPairFor(DEFAULT_THEME_ID))
  })

  it('highlights the Default theme with GitHub', () => {
    expect(syntaxPairFor('default')).toEqual({ light: 'github-light', dark: 'github-dark' })
    expect(syntaxPairFor('default')).toEqual(syntaxPairFor('github'))
  })

  it('specifies the borrowed pair in the picker so GitHub stays findable', () => {
    expect(themeById(DEFAULT_THEME_ID).syntaxLabel).toBe('Default (GitHub)')
  })

  it('gives each Catppuccin flavour its own syntax theme', () => {
    const names = themeById('catppuccin').variants.map(v => v.syntax)
    expect(new Set(names).size).toBe(names.length)
    expect(names).toContain('catppuccin-frappe')
    expect(names).toContain('catppuccin-macchiato')
  })

  it('gives each Gruvbox dark contrast variant its own syntax theme', () => {
    const dark = themeById('gruvbox').variants.filter(v => v.polarity === 'dark')
    expect(dark).toHaveLength(3)
    expect(new Set(dark.map(v => v.syntax)).size).toBe(3)
  })
})

describe('loadSyntaxTheme', () => {
  it('pre-populates github-light and github-dark synchronously in getLoadedSyntaxTheme', () => {
    const light = getLoadedSyntaxTheme('github-light')
    const dark = getLoadedSyntaxTheme('github-dark')
    expect(light?.id).toBe('github-light')
    expect(dark?.id).toBe('github-dark')
    // Harmonized from GitHub variants, not Default's rgb(...) palette.
    const ghLight = ALL_VARIANTS.find(v => v.id === 'github-light')!
    const ghDark = ALL_VARIANTS.find(v => v.id === 'github-dark')!
    expect(light?.style['editor.background']).toBe(paletteColorToHex(ghLight.palette['--background']!))
    expect(dark?.style['editor.background']).toBe(paletteColorToHex(ghDark.palette['--background']!))
  })

  it('memoizes by name and populates getLoadedSyntaxTheme after loading', async () => {
    const a = loadSyntaxTheme('nord')
    const b = loadSyntaxTheme('nord')
    expect(a).toBe(b)
    const theme = await a
    expect(theme.id).toBe('nord')
    expect(Object.keys(theme.style.syntax ?? {}).length).toBeGreaterThan(10)
    expect(getLoadedSyntaxTheme('nord')).toBe(theme)
  })

  it('loads and harmonizes all 29 Zed themes with valid hex colors and terminal ANSI parity', async () => {
    for (const name of LOADABLE_SYNTAX_THEMES) {
      const theme = await loadSyntaxTheme(name)
      const owner = ALL_VARIANTS.find(v => v.id === name) ?? ALL_VARIANTS.find(v => v.syntax === name)!
      expect(theme.id).toBe(name)
      expect(theme.style['editor.background'], `${name} bg`).toMatch(HEX_COLOR_RE)
      expect(theme.style['editor.foreground'], `${name} fg`).toMatch(HEX_COLOR_RE)
      expect(theme.style['editor.background']).toBe(paletteColorToHex(owner.palette['--background']!))
      expect(theme.style['editor.foreground']).toBe(paletteColorToHex(owner.palette['--foreground']!))
      for (const [ansiKey, zedKey] of ANSI_SLOTS) {
        const value = String(theme.style[zedKey] ?? '')
        expect(value, `${name} ${zedKey}`).toMatch(HEX_COLOR_RE)
        expect(value.toLowerCase(), `${name} ${zedKey}`).toBe(paletteColorToHex(owner.terminal[ansiKey]).toLowerCase())
      }
    }
  })

  it('fixes upstream everforest-light black, ayu magenta, and nord comment contrast', async () => {
    const everforestLight = await loadSyntaxTheme('everforest-light')
    expect(String(everforestLight.style['terminal.ansi.black']).toLowerCase()).not.toBe('#efebd4')

    const ayuDark = await loadSyntaxTheme('ayu-dark')
    const ayuDarkVariant = ALL_VARIANTS.find(v => v.id === 'ayu-dark')!
    expect(String(ayuDark.style['terminal.ansi.magenta']).toLowerCase())
      .toBe(ayuDarkVariant.terminal.magenta.toLowerCase())

    const nord = await loadSyntaxTheme('nord')
    const comment = nord.style.syntax?.comment
    const commentDoc = nord.style.syntax?.['comment.doc']
    expect(typeof comment === 'object'
      ? comment.color
      : comment).toBe('#616e88')
    expect(typeof commentDoc === 'object'
      ? commentDoc.color
      : commentDoc).toBe('#616e88')
    expect(typeof comment === 'object'
      ? comment.font_style
      : undefined).toBe('italic')
  })

  it('falls back to a real theme for unknown and Object.prototype names', async () => {
    const known = await loadSyntaxTheme(syntaxPairFor(DEFAULT_THEME_ID).dark)
    const fallback = await loadSyntaxTheme('from-the-future')
    expect(fallback.id).toBe('from-the-future')
    expect(Object.keys(fallback.style.syntax ?? {})).toHaveLength(Object.keys(known.style.syntax ?? {}).length)
    expect(fallback.style['editor.background']).toBe(known.style['editor.background'])
    expect(fallback.style['editor.foreground']).toBe(known.style['editor.foreground'])
    for (const [, zedKey] of ANSI_SLOTS)
      expect(fallback.style[zedKey]).toBe(known.style[zedKey])

    for (const name of [
      'constructor',
      'toString',
      'valueOf',
      'hasOwnProperty',
    ]) {
      const theme = await loadSyntaxTheme(name)
      expect(theme.id).toBe(name)
      expect(Object.keys(theme.style.syntax ?? {})).toHaveLength(Object.keys(known.style.syntax ?? {}).length)
      expect(theme.style['editor.background']).toBe(known.style['editor.background'])
    }
  })

  it('deduplicates pinned pairs in loadSyntaxPair', async () => {
    const pair = await loadSyntaxPair({ light: 'nord', dark: 'nord' })
    expect(pair.light).toBe(pair.dark)
    expect(pair.light.id).toBe('nord')
  })

  it('evicts rejected theme loads so a subsequent call retries and recovers', async () => {
    vi.resetModules()
    let failNext = true
    const recovered: Theme = {
      id: 'rose-pine',
      name: 'Rose Pine',
      appearance: 'dark',
      style: {
        'editor.background': '#191724',
        'editor.foreground': '#e0def4',
        'syntax': {
          keyword: { color: '#31748f' },
        },
      },
    }
    vi.doMock('@pierre/highlights/themes/rose-pine', () => ({
      get default() {
        if (failNext) {
          failNext = false
          throw new Error('chunk 404')
        }
        return recovered
      },
    }))

    try {
      const mod = await import('~/lib/syntaxThemes')
      await expect(mod.loadSyntaxTheme('rose-pine')).rejects.toThrow('chunk 404')
      const loaded = await mod.loadSyntaxTheme('rose-pine')
      expect(loaded.id).toBe('rose-pine')
      expect(mod.getLoadedSyntaxTheme('rose-pine')).toBe(loaded)
    }
    finally {
      vi.doUnmock('@pierre/highlights/themes/rose-pine')
      vi.resetModules()
    }
  })

  it('converts rgb(...) palettes to #rrggbb hex in harmonizeZedTheme', () => {
    const raw: Theme = {
      name: 'GitHub Light',
      appearance: 'light',
      style: {
        'editor.background': '#ffffff',
        'editor.foreground': '#24292e',
        'syntax': {
          keyword: { color: '#d73a49' },
        },
      },
    }
    const harmonized = harmonizeZedTheme(raw, 'default-light')
    expect(harmonized.style['editor.background']).toMatch(HEX_COLOR_RE)
    expect(harmonized.style['editor.foreground']).toMatch(HEX_COLOR_RE)
  })
})

describe('the syntax themes this repo vendors', () => {
  const VENDORED = [
    ['nord-light', nordLight as unknown as Theme],
    ['nord-light-brighter', nordLightBrighter as unknown as Theme],
    ['tokyo-night-day', tokyoNightDay as unknown as Theme],
  ] as const

  it.each(VENDORED)('%s declares light appearance and matching id', (name, theme) => {
    expect(theme.id).toBe(name)
    expect(theme.appearance).toBe('light')
  })

  it.each(VENDORED)('%s carries complete Zed syntax keys with valid hex colors', (name, theme) => {
    const syntax = theme.style.syntax ?? {}
    for (const key of [
      'comment',
      'comment.doc',
      'string',
      'keyword',
      'function',
      'number',
      'variable',
      'type',
      'operator',
      'tag',
    ]) {
      expect(syntax[key], `${name} missing syntax.${key}`).toBeDefined()
    }
    for (const [scope, entry] of Object.entries(syntax)) {
      const color = typeof entry === 'string'
        ? entry
        : entry.color
      if (color !== undefined)
        expect(color, `${name} syntax.${scope}`).toMatch(HEX_COLOR_RE)
    }
  })

  it.each(VENDORED)('%s declares all 16 ANSI colors matching its owning variant', (name, theme) => {
    const variant = ALL_VARIANTS.find(v => v.id === name)!
    expect(variant).toBeDefined()
    for (const [ansiKey, zedKey] of ANSI_SLOTS) {
      const value = String(theme.style[zedKey] ?? '')
      expect(value, `${name} ${zedKey}`).toMatch(HEX_COLOR_RE)
      expect(value.toLowerCase()).toBe(variant.terminal[ansiKey].toLowerCase())
    }
  })

  it('keeps nord-light and nord-light-brighter distinct', () => {
    expect(syntaxPairFor('nord').light).toBe('nord-light')
    const brighter = ALL_VARIANTS.find(v => v.id === 'nord-light-brighter')!
    expect(brighter.syntax).toBe('nord-light-brighter')
    expect((nordLight as unknown as Theme).style['editor.background'])
      .not
      .toBe((nordLightBrighter as unknown as Theme).style['editor.background'])
    expect((nordLight as unknown as Theme).style.syntax?.keyword)
      .not
      .toEqual((nordLightBrighter as unknown as Theme).style.syntax?.keyword)
  })
})
