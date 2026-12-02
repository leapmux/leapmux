import type { Accessor } from 'solid-js'
import { createEffect, createSignal, on, untrack } from 'solid-js'
import {
  ensureHighlightsWasm,
  getHighlightsStatus,
  onHighlightsStatusChange,
} from './highlightsCore'

export {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
  ensureHighlightsWasm,
  ensureHighlightsWasmSync,
  HIGHLIGHTS_RETRY_COOLDOWN_MS,
  resolveHighlightsLang,
  tokenizeLines,
} from './highlightsCore'

// Reactive SolidJS mirror of `highlightsCore`'s status so UI components track
// WASM readiness while Web Workers import `highlightsCore` without `solid-js`.
const [highlightsStatusSignal, setHighlightsStatusSignal] = createSignal(getHighlightsStatus())
onHighlightsStatusChange(setHighlightsStatusSignal)

/** Reactive lifecycle state of the `@pierre/highlights` WebAssembly engine. */
export const highlightsStatus: Accessor<ReturnType<typeof getHighlightsStatus>> = highlightsStatusSignal

/**
 * Trigger async `@pierre/highlights` WASM initialization whenever `needed()`
 * becomes true. Reads `highlightsStatus()` untracked so a `'loading' -> 'failed'`
 * transition never loops inside the effect.
 */
export function useHighlightsWasm(needed: Accessor<boolean>): void {
  createEffect(on(needed, (active) => {
    if (!active)
      return
    const status = untrack(highlightsStatus)
    if (status === 'loading' || status === 'failed')
      void ensureHighlightsWasm({ respectCooldown: true })
  }))
}
