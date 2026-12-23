import type { Theme, ThemeStyle, ThemeSyntaxSettings } from '@pierre/highlights/core'
import type { AnsiPalette } from '~/styles/themes'
import githubDark from '@pierre/highlights/themes/github-dark'
import githubLight from '@pierre/highlights/themes/github-light'
import { paletteColorToHex } from '~/styles/colorMath'
import { ALL_VARIANTS, DEFAULT_THEME_ID, resolveVariant, themeById } from '~/styles/themes'

/**
 * Loading and harmonizing the Zed themes the catalogue specifies.
 *
 * Which theme each look highlights with lives on the variant itself
 * (`ThemeVariant.syntax`), so the palette and the highlighting cannot drift.
 * This module loads each Zed theme document by name on demand, because a
 * theme is a lazily imported chunk and `~/styles/themes/` stays plain data
 * that `scripts/generate-notice.mjs` reads under bun.
 *
 * Nine of the eleven themes load both halves from `@pierre/highlights/themes/*`.
 * Nord and Tokyo Night take their dark half from `@pierre/highlights/themes/*`
 * and their light halves from `./syntaxThemes/*.json` (Zed-format conversions
 * of the vendored Nord Light and Tokyo Night Day themes).
 */

/**
 * A light/dark pair of Zed theme IDs, built from the two variants a preference
 * resolves to.
 *
 * `@pierre/highlights` dual-theme output carries both halves in every token
 * (`--hls-light` and `--hls-dark`), and CSS picks between them by `data-theme`.
 * `~/lib/syntaxThemeStore` builds and applies this pair.
 */
export interface SyntaxThemePair {
  light: string
  dark: string
}

const ANSI_SLOT_MAP: readonly [keyof AnsiPalette, string][] = [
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

const LOADERS: Record<string, () => Promise<{ default: Theme }>> = {
  // Vendored Zed JSONs in this repo.
  'nord-light': () => import('./syntaxThemes/nord-light.json') as Promise<{ default: Theme }>,
  'nord-light-brighter': () => import('./syntaxThemes/nord-light-brighter.json') as Promise<{ default: Theme }>,
  'tokyo-night-day': () => import('./syntaxThemes/tokyo-night-day.json') as Promise<{ default: Theme }>,
  // Upstream Zed themes via @pierre/highlights/themes/*.
  'ayu-light': () => import('@pierre/highlights/themes/ayu-light'),
  'ayu-dark': () => import('@pierre/highlights/themes/ayu-dark'),
  'ayu-mirage': () => import('@pierre/highlights/themes/ayu-mirage'),
  'catppuccin-latte': () => import('@pierre/highlights/themes/catppuccin-latte'),
  'catppuccin-frappe': () => import('@pierre/highlights/themes/catppuccin-frappe'),
  'catppuccin-macchiato': () => import('@pierre/highlights/themes/catppuccin-macchiato'),
  'catppuccin-mocha': () => import('@pierre/highlights/themes/catppuccin-mocha'),
  'everforest-light': () => import('@pierre/highlights/themes/everforest-light'),
  'everforest-dark': () => import('@pierre/highlights/themes/everforest-dark'),
  // Already statically imported above for synchronous first-paint ANSI seeding;
  // resolving directly avoids a self-referencing dynamic import in worker chunks.
  'github-light': () => Promise.resolve({ default: githubLight }),
  'github-dark': () => Promise.resolve({ default: githubDark }),
  'gruvbox-light-hard': () => import('@pierre/highlights/themes/gruvbox-light-hard'),
  'gruvbox-light-medium': () => import('@pierre/highlights/themes/gruvbox-light-medium'),
  'gruvbox-light-soft': () => import('@pierre/highlights/themes/gruvbox-light-soft'),
  'gruvbox-dark-hard': () => import('@pierre/highlights/themes/gruvbox-dark-hard'),
  'gruvbox-dark-medium': () => import('@pierre/highlights/themes/gruvbox-dark-medium'),
  'gruvbox-dark-soft': () => import('@pierre/highlights/themes/gruvbox-dark-soft'),
  'nord': () => import('@pierre/highlights/themes/nord'),
  'one-light': () => import('@pierre/highlights/themes/one-light'),
  'one-dark-pro': () => import('@pierre/highlights/themes/one-dark-pro'),
  'rose-pine-dawn': () => import('@pierre/highlights/themes/rose-pine-dawn'),
  'rose-pine-moon': () => import('@pierre/highlights/themes/rose-pine-moon'),
  'rose-pine': () => import('@pierre/highlights/themes/rose-pine'),
  'solarized-light': () => import('@pierre/highlights/themes/solarized-light'),
  'solarized-dark': () => import('@pierre/highlights/themes/solarized-dark'),
  'tokyo-night': () => import('@pierre/highlights/themes/tokyo-night'),
}

/** Every Zed syntax theme ID this build can load. */
export function isSyntaxThemeName(name: string): boolean {
  return Object.hasOwn(LOADERS, name)
}

/**
 * All 29 loadable syntax theme IDs.
 *
 * Exported for `syntaxThemes.test.ts`, which pins this list against the set of
 * `ThemeVariant.syntax` values in `ALL_VARIANTS`.
 */
export const LOADABLE_SYNTAX_THEMES: readonly string[] = Object.keys(LOADERS)

/**
 * The syntax pair a UI theme ID highlights with, taking each half from that
 * theme's default variant of the matching polarity.
 */
export function syntaxPairFor(themeId: string): SyntaxThemePair {
  const theme = themeById(themeId)
  return {
    light: resolveVariant(theme, undefined, 'light').syntax,
    dark: resolveVariant(theme, undefined, 'dark').syntax,
  }
}

function liftCommentColor(
  entry: string | ThemeSyntaxSettings | undefined,
  color: string,
): ThemeSyntaxSettings {
  if (typeof entry === 'object' && entry !== null) {
    return {
      ...entry,
      color,
      font_style: entry.font_style ?? 'italic',
    }
  }
  return { color, font_style: 'italic' }
}

/**
 * Align a Zed `Theme` with LeapMux's owning `ThemeVariant`:
 * - Stamps `id: name` so unknown fallbacks register under the requested ID.
 * - Matches the owning variant via `v.id === name ?? v.syntax === name` so
 *   `github-light` / `github-dark` harmonize from `github` rather than `default`.
 * - Overlays background/foreground as `#rrggbb` hex colors via `paletteColorToHex`.
 * - Overrides all 16 `terminal.ansi.*` slots from `variant.terminal` so ANSI
 *   output matches xterm and fixes unreadable upstream slots (`everforest-light`,
 *   `ayu-*`).
 * - Lifts `nord` comments from `#4c566a` to `#616e88` for readable contrast.
 */
export function harmonizeZedTheme(raw: Theme, name: string, variantName: string = name): Theme {
  const style: ThemeStyle = { ...raw.style }
  const variant = ALL_VARIANTS.find(v => v.id === variantName)
    ?? ALL_VARIANTS.find(v => v.syntax === variantName)

  if (variant) {
    const bgRaw = variant.palette['--background']
    const fgRaw = variant.palette['--foreground']
    if (bgRaw) {
      const bg = paletteColorToHex(bgRaw)
      style.background = bg
      style['editor.background'] = bg
    }
    if (fgRaw) {
      const fg = paletteColorToHex(fgRaw)
      style.text = fg
      style['editor.foreground'] = fg
    }
    for (const [ansiKey, zedKey] of ANSI_SLOT_MAP)
      style[zedKey] = paletteColorToHex(variant.terminal[ansiKey])
  }

  if (variantName === 'nord' && style.syntax) {
    style.syntax = {
      ...style.syntax,
      'comment': liftCommentColor(style.syntax.comment, '#616e88'),
      'comment.doc': liftCommentColor(style.syntax['comment.doc'], '#616e88'),
    }
  }

  return {
    ...raw,
    id: name,
    style,
  }
}

const loadedSync = new Map<string, Theme>()
const loaded = new Map<string, Promise<Theme>>()

function seedSyncTheme(name: string, raw: Theme): void {
  const harmonized = harmonizeZedTheme(raw, name)
  loadedSync.set(name, harmonized)
  loaded.set(name, Promise.resolve(harmonized))
}

// Pre-populate the default GitHub pair synchronously so first-paint ANSI
// rendering works before any lazy theme chunk resolves.
seedSyncTheme('github-light', githubLight)
seedSyncTheme('github-dark', githubDark)

/** Return an already-loaded harmonized Zed `Theme` synchronously, if cached. */
export function getLoadedSyntaxTheme(name: string): Theme | undefined {
  return loadedSync.get(name)
}

/**
 * Load and harmonize one Zed `Theme` by name.
 *
 * Memoized by name. Unknown or `Object.prototype` names fall back to the
 * default theme's dark half. Rejected loads evict themselves so retries recover.
 */
export function loadSyntaxTheme(name: string): Promise<Theme> {
  const cached = loaded.get(name)
  if (cached)
    return cached

  const resolvedName = isSyntaxThemeName(name)
    ? name
    : syntaxPairFor(DEFAULT_THEME_ID).dark
  const loader = LOADERS[resolvedName]!

  const promise: Promise<Theme> = loader()
    .then((mod) => {
      const raw = (mod as { default?: Theme }).default ?? (mod as unknown as Theme)
      const theme = harmonizeZedTheme(raw, name, resolvedName)
      loadedSync.set(name, theme)
      return theme
    })
    .catch((err: unknown) => {
      // Evict rejected loads before rethrowing so an immediate retry recovers.
      if (loaded.get(name) === promise)
        loaded.delete(name)
      throw err
    })

  loaded.set(name, promise)
  return promise
}

/** Load both halves of a syntax theme pair, deduplicating when pinned to one theme. */
export async function loadSyntaxPair(pair: SyntaxThemePair): Promise<{ light: Theme, dark: Theme }> {
  if (pair.light === pair.dark) {
    const theme = await loadSyntaxTheme(pair.light)
    return { light: theme, dark: theme }
  }
  const [light, dark] = await Promise.all([
    loadSyntaxTheme(pair.light),
    loadSyntaxTheme(pair.dark),
  ])
  return { light, dark }
}
