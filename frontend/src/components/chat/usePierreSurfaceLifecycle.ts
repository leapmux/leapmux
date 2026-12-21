import type { Accessor } from 'solid-js'
import type { MarkdownRenderContext } from './renderContext'
import { batch, createEffect, createMemo, createRenderEffect, createSignal, untrack } from 'solid-js'
import { highlightsStatus } from '~/lib/highlightsEngine'
import { canUsePierreWorkerPool, PIERRE_DIFFS_TAG_NAME } from '~/lib/pierreConstants'
import { pierreSurfaceLoadStatus, pierreSurfaceModule, usePierreRuntime } from '~/lib/pierreSurfaceLoader'
import { pierrePrePaintHost } from './pierrePlainStyles.css'
import { isDisplayHeld } from './renderContext'

/**
 * Create a `<diffs-container>` host element that sits off-flow and hidden from
 * assistive tech while `prePaint()` is true, unmasking in place once Pierre
 * finishes its initial paint. Uses `createRenderEffect` so DOM unmasking
 * completes before downstream `createEffect` readiness subscribers run.
 */
export function createPierrePrePaintHost(prePaint: Accessor<boolean>): HTMLElement {
  const host = document.createElement(PIERRE_DIFFS_TAG_NAME)
  createRenderEffect(() => {
    if (prePaint()) {
      host.className = pierrePrePaintHost
      host.setAttribute('aria-hidden', 'true')
    }
    else {
      host.className = ''
      host.removeAttribute('aria-hidden')
    }
  })
  return host
}

export interface PierreSurfaceLifecycleOptions {
  /** Whether the surface currently has lines to display. */
  hasContent: Accessor<boolean>
  /** Render context carrying premeasure, scroll-pause, and selection flags. */
  context: Accessor<MarkdownRenderContext | undefined>
  /** Whether initial reveal must wait for `data-pierre-highlighted="true"` (e.g. ANSI with ESC bytes). */
  needsHighlightBeforeReveal: Accessor<boolean>
}

export interface PierreSurfaceLifecycle {
  isPremeasure: Accessor<boolean>
  isHeld: Accessor<boolean>
  unavailable: Accessor<boolean>
  active: Accessor<boolean>
  revealed: Accessor<boolean>
  paintedKey: Accessor<string | undefined>
  showPlain: Accessor<boolean>
  markPainted: (renderedCacheKey: string | undefined, highlighted: boolean) => void
  markFailed: () => void
  markInitialRenderSettled: () => void
}

/**
 * Shared plain-to-Pierre entrance, pre-paint fallback, hold-lift unmasking,
 * and ANSI highlight reveal state machine for `ReadResultView` and `DiffView`.
 */
export function usePierreSurfaceLifecycle(options: PierreSurfaceLifecycleOptions): PierreSurfaceLifecycle {
  const isPremeasure = (): boolean => options.context()?.premeasureMode === true
  const isHeld = (): boolean => isDisplayHeld(options.context())
  const unavailable = (): boolean =>
    !isPremeasure()
    && (
      !canUsePierreWorkerPool()
      || highlightsStatus() === 'unavailable'
      || highlightsStatus() === 'failed'
      || pierreSurfaceLoadStatus() === 'failed'
    )

  usePierreRuntime(() => !isPremeasure() && options.hasContent())

  const canEnterPierre = (): boolean =>
    !isPremeasure()
    && options.hasContent()
    && highlightsStatus() === 'ready'
    && canUsePierreWorkerPool()
    && pierreSurfaceModule() !== undefined
    && !isHeld()

  const [hasEnteredPierre, setHasEnteredPierre] = createSignal(untrack(canEnterPierre))

  createEffect(() => {
    if (!options.hasContent()) {
      setHasEnteredPierre(false)
      return
    }
    if (!hasEnteredPierre() && canEnterPierre())
      setHasEnteredPierre(true)
  })

  const active = createMemo(() =>
    hasEnteredPierre()
    && !isPremeasure()
    && options.hasContent()
    && highlightsStatus() === 'ready'
    && canUsePierreWorkerPool()
    && pierreSurfaceModule() !== undefined,
  )

  const [paintedKey, setPaintedKey] = createSignal<string | undefined>(undefined)
  const [revealed, setRevealed] = createSignal(false)
  const [needsPrePaintFallback, setNeedsPrePaintFallback] = createSignal(!untrack(active))

  const showFallback = () => {
    batch(() => {
      setPaintedKey(undefined)
      setRevealed(false)
      setNeedsPrePaintFallback(true)
    })
  }

  createEffect(() => {
    if (!options.hasContent()) {
      batch(() => {
        setPaintedKey(undefined)
        setRevealed(false)
        setNeedsPrePaintFallback(false)
      })
      return
    }
    if (!active())
      showFallback()
  })

  // Unmask an already-painted Pierre host as soon as pause/selection holds lift.
  createEffect(() => {
    if (paintedKey() !== undefined && !revealed() && !isHeld())
      setRevealed(true)
  })

  const showPlain = (): boolean =>
    options.hasContent() && (!active() || (!revealed() && needsPrePaintFallback()))

  const markPainted = (renderedCacheKey: string | undefined, highlighted: boolean): void => {
    if (renderedCacheKey === undefined)
      return
    if (!revealed() && options.needsHighlightBeforeReveal() && !highlighted)
      return
    batch(() => {
      setPaintedKey(renderedCacheKey)
      if (!revealed() && !isHeld())
        setRevealed(true)
    })
  }

  const markInitialRenderSettled = (): void => {
    if (!untrack(revealed))
      setNeedsPrePaintFallback(true)
  }

  return {
    isPremeasure,
    isHeld,
    unavailable,
    active,
    revealed,
    paintedKey,
    showPlain,
    markPainted,
    markFailed: showFallback,
    markInitialRenderSettled,
  }
}
