import type { Accessor } from 'solid-js'
import type { SyntaxThemePair } from './syntaxThemes'
import type { ResolvedThemeMode, TerminalThemeValue, ThemeValue, ThemeVariant } from '~/styles/themes'
import { createRoot, createSignal } from 'solid-js'
import { MATCH_UI, resolveThemeSelection, resolveVariant } from '~/styles/themes'
import { loadSyntaxPair } from './syntaxThemes'
import { sameSyntaxPair, setSyntaxThemePair, syntaxThemePair } from './syntaxThemeState'
import { registerTestResetHook } from './testResetHooks'
import { themeStore } from './themeStore'

/**
 * Switching the live syntax theme and code polarity, and notifying subscribers
 * when highlighted surfaces must re-render.
 *
 * Apply order:
 *   1. Load both halves via `loadSyntaxPair(pair)` so synchronous main-thread
 *      callers (`renderAnsi`) find them in `getLoadedSyntaxTheme()`.
 *   2. Update `setSyntaxThemePair(pair)`, `explicitCodePolarity`, and the
 *      `data-code-variant` / `data-code-polarity` attributes on `<html>`
 *      atomically so CSS surfaces and syntax tokens never disagree.
 *   3. Run synchronous cache invalidators, bump `generation`, and notify
 *      `appliedListeners` fire-and-forget.
 */

export interface SyntaxThemeSelection {
  pair: SyntaxThemePair
  variant: Pick<ThemeVariant, 'id' | 'polarity'>
}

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
 * async rejections never block `setSyntaxTheme` or DOM attribute updates.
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

  async function apply(selection: SyntaxThemeSelection): Promise<void> {
    const { pair, variant } = selection
    let pairChanged = false
    if (!sameSyntaxPair(syntaxThemePair(), pair)) {
      await loadSyntaxPair(pair)
      pairChanged = setSyntaxThemePair(pair)
    }
    setExplicitCodePolarity(variant.polarity)
    if (typeof document !== 'undefined') {
      document.documentElement.setAttribute('data-code-variant', variant.id)
      // Write polarity beside the variant so CSS surfaces and highlighted
      // tokens never describe different themes for a frame.
      document.documentElement.setAttribute('data-code-polarity', variant.polarity)
    }
    if (!pairChanged)
      return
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
    setSyntaxTheme(selection: SyntaxThemeSelection): Promise<void> {
      const applied = inFlight.then(() => apply(selection))
      inFlight = applied.catch(() => {})
      return applied
    },
    _resetSyntaxThemeForTests(): void {
      setExplicitCodePolarity(null)
      if (typeof document !== 'undefined') {
        document.documentElement.removeAttribute('data-code-variant')
        document.documentElement.removeAttribute('data-code-polarity')
      }
    },
  }
}

export const syntaxThemeStore = createRoot(createSyntaxThemeStore)

export const {
  generation: syntaxThemeGeneration,
  syntaxCodePolarity,
  setSyntaxTheme,
  _resetSyntaxThemeForTests,
} = syntaxThemeStore

registerTestResetHook(_resetSyntaxThemeForTests)

/**
 * Resolve the syntax preference against the UI theme to both the dual-theme
 * pair used for tokenization and the single variant worn by code surfaces.
 */
export function resolveSyntaxSelection(
  pref: TerminalThemeValue,
  ui: ThemeValue,
  systemMode: ResolvedThemeMode,
  uiMode: ResolvedThemeMode,
): { pair: SyntaxThemePair, variant: ThemeVariant } {
  const { following, theme, chosen } = resolveThemeSelection(pref, ui)
  const lightVariant = resolveVariant(theme, chosen?.light, 'light')
  const darkVariant = resolveVariant(theme, chosen?.dark, 'dark')
  const followsUiMode = following || pref.mode === MATCH_UI
  const activeMode = followsUiMode
    ? uiMode
    : pref.mode === 'system'
      ? systemMode
      : pref.mode
  const variant = activeMode === 'dark'
    ? darkVariant
    : lightVariant
  const pair: SyntaxThemePair = followsUiMode
    ? { light: lightVariant.syntax, dark: darkVariant.syntax }
    : { light: variant.syntax, dark: variant.syntax }
  return { pair, variant }
}
