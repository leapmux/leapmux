import type { CachedToken } from './tokenLines'
import { onAccountDataDeleted } from './browserStorage'
import { lruGet, lruSet } from './mapLru'
import { onSyntaxThemeChange } from './syntaxThemeStore'

export {
  type CachedToken,
  expandInternedTokenLines,
  type InternedTokenLines,
  internTokenLines,
  mergeLineTokens,
  type RawToken,
  toCachedTokens,
} from './tokenLines'

// Sized above a few viewports' worth of distinct inline code surfaces
// (Bash/JSON tool bodies and highlight worker requests share this cache; Read
// views and diffs use `@pierre/diffs`'s worker pool cache) so a normal
// scrollback session keeps serving the synchronous seed on re-mount instead of
// re-dispatching the worker and re-flashing plain. Smaller than the markdown
// cache's 1024 because a token array (thousands of objects for a large body) is
// heavier per entry than a markdown HTML string.
const CACHE_MAX_SIZE = 256

const cache = new Map<string, CachedToken[][]>()

/**
 * The token identity key `${lang}\0${code}`. Single-sourced here and reused by the
 * in-flight coalescer (highlightWorkerClient) and the shared token hook (useAsyncCodeTokens)
 * so the cache lookup, the dispatch dedup, and the hook's applied-key all key on the
 * SAME string -- a divergence would silently double-tokenize or miss the cache. The NUL
 * separator cannot appear in a language id, so `(lang, code)` maps to the key
 * unambiguously.
 */
export function makeKey(lang: string, code: string): string {
  return `${lang}\0${code}`
}

export function getCachedTokens(lang: string, code: string): CachedToken[][] | undefined {
  // lruGet re-fronts the entry on a hit (shared touch-on-read; see mapLru).
  return lruGet(cache, makeKey(lang, code))
}

export function setCachedTokens(lang: string, code: string, tokens: CachedToken[][]): void {
  // Shared delete+set+cap (see mapLru.lruSet): overwriting an existing key at capacity
  // re-fronts it rather than dropping an unrelated live entry, and the eviction limit
  // stays identical to the markdown / fragment / diff caches'.
  lruSet(cache, makeKey(lang, code), tokens, CACHE_MAX_SIZE)
}

// Cached tokens carry baked syntax colours, and the key is `(lang, code)` with
// no theme in it -- so a syntax theme change makes every entry wrong rather than
// merely stale. The persisted copies need no clearing: `tokenArtifactNs()` folds
// the theme in, so they are orphaned by namespace.
onSyntaxThemeChange(() => {
  cache.clear()
})

// The keys hold code of the account.
onAccountDataDeleted(() => cache.clear())

/** Visible for testing: the capacity limit, and a hook to clear the shared cache. */
export const _TOKEN_CACHE_MAX_SIZE = CACHE_MAX_SIZE
export function _resetTokenCache(): void {
  cache.clear()
}
