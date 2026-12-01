import type { SyntaxThemePair } from './syntaxThemes'
import { syntaxPairFor } from './syntaxThemes'

/**
 * The syntax theme pair every highlighter in this isolate uses, and the
 * `codeToTokens` options every call site shares.
 *
 * Mutable by design: a tokenized span carries resolved theme colors, so a
 * syntax theme switch re-tokenizes under the new pair, and every cache that
 * holds tokenized output folds `syntaxThemeKey()` into its key so a change
 * orphans old entries instead of serving them under the new theme.
 *
 * Imported by both Web Workers and the main thread; each isolate holds its own
 * copy. Every worker request carries the pair it wants, and the receiving
 * isolate applies it before rendering.
 *
 * The CSS contract does not change with the theme. `@pierre/highlights` emits
 * `--hls-light` / `--hls-dark` variables from the keys of `themes`, so
 * `syntaxTokenColors.css.ts` needs no per-theme rule.
 */

let currentPair: SyntaxThemePair = syntaxPairFor('default')

/** The pair this isolate currently tokenizes with. */
export function syntaxThemePair(): SyntaxThemePair {
  return currentPair
}

/**
 * Point this isolate at `pair`. Returns whether it actually changed, so callers
 * can skip cache invalidation and re-render when it did not.
 */
export function setSyntaxThemePair(pair: SyntaxThemePair): boolean {
  if (sameSyntaxPair(currentPair, pair))
    return false
  currentPair = pair
  return true
}

/** Whether two pairs specify the same light and dark themes. */
export function sameSyntaxPair(a: SyntaxThemePair, b: SyntaxThemePair): boolean {
  return a.light === b.light && a.dark === b.dark
}

/**
 * A one-slot cache whose entry is valid only for the pair it was built under.
 *
 * Call at the point of use with no `await` between the lookup and the work, so
 * a concurrent request on another pair cannot replace the slot mid-render.
 */
export function createPairKeyedCache<T>(): (pair: SyntaxThemePair, build: () => T) => T {
  let value: T | null = null
  let builtFor: SyntaxThemePair | null = null
  return (pair, build) => {
    if (value === null || builtFor === null || !sameSyntaxPair(builtFor, pair)) {
      value = build()
      builtFor = pair
    }
    return value
  }
}

/** Whether `pair` is still the pair this isolate tokenizes with. */
export function themeStillCurrent(pair: SyntaxThemePair): boolean {
  return sameSyntaxPair(currentPair, pair)
}

/** A stable string for the current pair, for cache keys and artifact namespaces. */
export function syntaxThemeKey(): string {
  return `${currentPair.light},${currentPair.dark}`
}

/**
 * The dual-theme `codeToTokens` options every `@pierre/highlights` call site
 * shares: the current pair with `defaultColor: false` and `cssVariablePrefix:
 * '--hls-'`, so tokens carry per-theme `--hls-light` / `--hls-dark` variables.
 */
export function dualThemeTokenOptions(pair: SyntaxThemePair = currentPair): {
  themes: { light: string, dark: string }
  defaultColor: false
  cssVariablePrefix: '--hls-'
} {
  return {
    themes: { light: pair.light, dark: pair.dark },
    defaultColor: false,
    cssVariablePrefix: '--hls-',
  }
}
