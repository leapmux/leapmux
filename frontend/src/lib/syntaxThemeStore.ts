import type { Accessor } from 'solid-js'
import type { SyntaxThemePair } from './syntaxThemes'
import type { ResolvedThemeMode, TerminalThemeValue, ThemeValue, ThemeVariant } from '~/styles/themes'
import { createRoot, createSignal } from 'solid-js'
import { MATCH_UI, resolveThemeSelection, resolveVariant } from '~/styles/themes'
import { loadSyntaxPair } from './syntaxThemes'
import { sameSyntaxPair, setSyntaxThemePair, syntaxThemePair } from './syntaxThemeState'
import { themeStore } from './themeStore'

/**
 * Switching the live syntax theme and code polarity, and notifying subscribers
 * when highlighted surfaces must re-render.
 *
 * Apply order:
 *   1. Load both halves via `loadSyntaxPair(pair)` so synchronous main-thread
 *      callers (`renderAnsi`) find them in `getLoadedSyntaxTheme()`.
 *   2. Update `setSyntaxThemePair(pair)` and `explicitCodePolarity`.
 *   3. Run synchronous cache invalidators, bump `generation`, and notify
 *      `appliedListeners` fire-and-forget.
 */

type Invalidator = () => void
type AppliedListener = (pair: SyntaxThemePair) => void | Promise<void>

const invalidators = new Set<Invalidator>()
const appliedListeners = new Set<AppliedListener>()

/**
 * Register a cache to be cleared synchronously when the syntax theme changes.
 */
export function onSyntaxThemeChange(invalidate: Invalidator): () => void {
  invalidators.add(invalidate)
  return () => invalidators.delete(invalidate)
}

/**
 * Register a post-apply hook notified after a syntax theme switch commits.
 *
 * Used by `pierreWorkerPool.ts` so `syntaxThemeStore.ts` never imports
 * `@pierre/diffs/worker`. Invoked fire-and-forget so synchronous throws and
 * async rejections never block `setSyntaxTheme` or `app.tsx` DOM updates.
 */
export function onSyntaxThemeApplied(listener: AppliedListener): () => void {
  appliedListeners.add(listener)
  return () => appliedListeners.delete(listener)
}

function createSyntaxThemeStore() {
  const [generation, setGeneration] = createSignal(0)
  const [explicitCodePolarity, setExplicitCodePolarity] = createSignal<ResolvedThemeMode | null>(null)

  const syntaxCodePolarity: Accessor<ResolvedThemeMode> = () =>
    explicitCodePolarity() ?? themeStore.resolvedMode()

  let inFlight: Promise<void> = Promise.resolve()

  async function apply(pair: SyntaxThemePair, polarity?: ResolvedThemeMode): Promise<void> {
    if (sameSyntaxPair(syntaxThemePair(), pair)) {
      if (polarity !== undefined)
        setExplicitCodePolarity(polarity)
      return
    }
    await loadSyntaxPair(pair)
    if (!setSyntaxThemePair(pair)) {
      if (polarity !== undefined)
        setExplicitCodePolarity(polarity)
      return
    }
    if (polarity !== undefined)
      setExplicitCodePolarity(polarity)
    for (const invalidate of invalidators)
      invalidate()
    setGeneration(n => n + 1)
    for (const listener of appliedListeners) {
      void Promise.resolve()
        .then(() => listener(pair))
        .catch((err: unknown) => {
          console.warn('[syntaxThemeStore] onSyntaxThemeApplied listener failed:', err)
        })
    }
  }

  return {
    generation,
    syntaxCodePolarity,
    setSyntaxTheme(pair: SyntaxThemePair, polarity?: ResolvedThemeMode): Promise<void> {
      const applied = inFlight.then(() => apply(pair, polarity))
      inFlight = applied.catch(() => {})
      return applied
    },
    _resetSyntaxCodePolarityForTests(): void {
      setExplicitCodePolarity(null)
    },
  }
}

export const syntaxThemeStore = createRoot(createSyntaxThemeStore)

export const {
  generation: syntaxThemeGeneration,
  syntaxCodePolarity,
  setSyntaxTheme,
  _resetSyntaxCodePolarityForTests,
} = syntaxThemeStore

/**
 * Resolve the syntax preference against the UI theme to the pair to tokenize
 * with.
 */
export function resolveSyntaxPair(
  pref: TerminalThemeValue,
  ui: ThemeValue,
  systemMode: ResolvedThemeMode,
): SyntaxThemePair {
  const { following, theme, chosen } = resolveThemeSelection(pref, ui)
  const pairOf = (): SyntaxThemePair => ({
    light: resolveVariant(theme, chosen?.light, 'light').syntax,
    dark: resolveVariant(theme, chosen?.dark, 'dark').syntax,
  })
  if (following)
    return pairOf()
  const pair = pairOf()
  if (pref.mode === MATCH_UI)
    return pair
  const mode = pref.mode === 'system'
    ? systemMode
    : pref.mode
  const pinned = mode === 'dark'
    ? pair.dark
    : pair.light
  return { light: pinned, dark: pinned }
}

/**
 * The single variant a code surface wears — its palette, matching the active
 * polarity of the resolved syntax pair.
 */
export function resolveSyntaxVariant(
  pref: TerminalThemeValue,
  ui: ThemeValue,
  systemMode: ResolvedThemeMode,
  uiMode: ResolvedThemeMode,
): ThemeVariant {
  const { following, theme, chosen } = resolveThemeSelection(pref, ui)
  const mode = following || pref.mode === MATCH_UI
    ? uiMode
    : pref.mode === 'system'
      ? systemMode
      : pref.mode
  return resolveVariant(theme, chosen?.[mode], mode)
}
