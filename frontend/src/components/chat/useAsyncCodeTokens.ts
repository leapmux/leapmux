import type { Accessor } from 'solid-js'
import type { CachedToken } from '~/lib/tokenCache'
import { createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
import { tokenizeAsync } from '~/lib/highlightWorkerClient'
import { syntaxThemeGeneration } from '~/lib/syntaxThemeStore'
import { getCachedTokens, makeKey } from '~/lib/tokenCache'

/** Reactive gate controlling whether and when tokens may be (re)computed/applied. */
export interface TokenGate {
  /** Hidden premeasurement: skip tokenization entirely (keep plain geometry). */
  premeasure: boolean
  /**
   * Keep already-applied tokens but DEFER applying any newly-computed ones --
   * visible scroll-pause or an active text selection, where replacing text nodes
   * would clear the selection / start syntax jobs on the scroll-critical path.
   */
  hold: boolean
}

export interface AsyncCodeTokensOptions {
  /** Resolved syntax language id, or undefined to render plain. Reactive. */
  lang: () => string | undefined
  /** The code text to tokenize. Reactive. */
  code: () => string
  /**
   * Whether the current (reactive) lang/code is eligible for highlighting (size
   * caps, line limits). Resolved from the consumer's own reactive state -- the hook
   * already owns the lang/code being keyed, so this takes no args.
   */
  eligible: () => boolean
  /** Reactive premeasure/hold gate (see {@link TokenGate}). */
  gate: () => TokenGate
  /**
   * Whether this surface's row currently sits outside the near-viewport band —
   * passed to the tokenize worker gate as the low-priority thunk, so viewport
   * code surfaces upgrade first (see MarkdownRenderContext.rowOffscreen).
   */
  rowOffscreen?: () => boolean
}

/** Tokens that the hook applied, with the key of the code that they tokenize. */
interface KeyedTokens {
  key: string
  tokens: CachedToken[][]
}

/**
 * Shared reactive token state machine for inline chat code surfaces (Bash and
 * JSON tool bodies). Returns a signal of the tokenized lines (or null = render
 * plain), recomputing when (lang, code) change, serving the synchronous token
 * cache to avoid a flash on re-expand, dispatching cache misses to the
 * highlight worker, and holding currently applied tokens steady while scrolling
 * is paused or a text selection is active.
 */
export function useAsyncCodeTokens(opts: AsyncCodeTokensOptions): Accessor<CachedToken[][] | null> {
  // The key whose tokens are currently APPLIED (an unchanged key never re-dispatches),
  // and tokens computed-but-not-yet-applied because the hold gate was up when they landed.
  let appliedKey: string | undefined
  let pending: KeyedTokens | undefined
  // The key of the single in-flight worker dispatch, tracked at the hook level (not per
  // effect-run): a re-run triggered purely by a gate/hold toggle must NOT cancel the
  // dispatch nor start a duplicate -- the same (lang, code) work is still valid, it just
  // gets deferred (stashed) if the hold is still up when it lands.
  let inFlightKey: string | undefined
  // Set once the hook's reactive scope is disposed (component unmount); a worker result
  // that lands afterwards must not write the dead signal.
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  // The (lang, code) identity key, or undefined when the body is ineligible (no lang,
  // empty, or over a size cap) and should render plain. Single-sources the key that both
  // effects and the returned tokens compare against.
  const currentKey = createMemo((): string | undefined => {
    const lang = opts.lang()
    const code = opts.code()
    // The syntax theme generation is part of the key, not a separate effect:
    // tokens carry theme-specific CSS variables, so a theme change makes applied
    // tokens stale in the same way a code or language change does.
    const generation = syntaxThemeGeneration()
    return lang && code.length > 0 && opts.eligible()
      ? `${generation}\0${makeKey(lang, code)}`
      : undefined
  })

  // Seed the signal synchronously from the token cache at hook-creation time so
  // a warm re-mount paints highlighted on its first frame instead of flashing
  // plain text. Seeds through `hold` (initial paint has no prior nodes to swap);
  // only `premeasure` blocks it.
  const seedFromCache = (): KeyedTokens | null => {
    if (opts.gate().premeasure)
      return null
    const key = currentKey()
    if (!key)
      return null
    const cached = getCachedTokens(opts.lang()!, opts.code())
    if (!cached)
      return null
    appliedKey = key
    return { key, tokens: cached }
  }

  // The tokens that the effects below applied last, with their key.
  const [applied, setApplied] = createSignal<KeyedTokens | null>(seedFromCache())

  // Drop to plain text and forget any applied/pending tokens. Used wherever the body
  // becomes ineligible or its key changes out from under a not-yet-applied result.
  const resetToPlain = (): void => {
    appliedKey = undefined
    pending = undefined
    setApplied(null)
  }

  // Apply a freshly-computed result for `key`, or stash it when the hold gate is up.
  const applyOrStash = (key: string, next: CachedToken[][]): void => {
    appliedKey = key
    if (untrack(() => opts.gate().hold))
      pending = { key, tokens: next }
    else
      setApplied({ key, tokens: next })
  }

  // When the hold gate lifts, apply the tokens that landed while it was up.
  createEffect(() => {
    const gate = opts.gate()
    if (gate.premeasure || gate.hold)
      return
    const key = currentKey()
    if (!key || pending?.key !== key)
      return
    appliedKey = key
    setApplied(pending)
    pending = undefined
  })

  createEffect(on(
    () => {
      const gate = opts.gate()
      return [
        currentKey(),
        gate.premeasure,
        gate.hold,
      ] as const
    },
    ([key, premeasure]) => {
      if (premeasure || !key) {
        resetToPlain()
        return
      }

      if (untrack(() => opts.gate().hold)) {
        if (appliedKey !== key)
          resetToPlain()
        return
      }

      if (appliedKey === key)
        return

      resetToPlain()

      const resolvedLang = opts.lang()!
      const code = opts.code()

      const cached = getCachedTokens(resolvedLang, code)
      if (cached) {
        appliedKey = key
        setApplied({ key, tokens: cached })
        return
      }

      if (inFlightKey === key)
        return
      inFlightKey = key
      void tokenizeAsync(resolvedLang, code, opts.rowOffscreen).then((next) => {
        if (inFlightKey === key)
          inFlightKey = undefined
        if (disposed || currentKey() !== key)
          return
        if (!next) {
          setApplied(null)
          return
        }
        applyOrStash(key, next)
      })
    },
  ))

  return createMemo(() => {
    const current = applied()
    return current !== null && current.key === currentKey()
      ? current.tokens
      : null
  })
}
