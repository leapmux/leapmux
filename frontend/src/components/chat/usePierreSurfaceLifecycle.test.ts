import type { MarkdownRenderContext } from './renderContext'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { _resetHighlightsWasmForTest, _setHighlightsWasmAvailableForTest } from '~/lib/highlightsEngine'
import { PIERRE_DIFFS_TAG_NAME } from '~/lib/pierreConstants'
import {
  _setPierreSurfaceImporterForTests,
  _setPierreSurfaceModuleForTests,
  ensurePierreSurfaceLoaded,
} from '~/lib/pierreSurfaceLoader'
import { pierrePrePaintHost } from './pierrePlainStyles.css'
import { createPierrePrePaintHost, usePierreSurfaceLifecycle } from './usePierreSurfaceLifecycle'
import '~/test-support/preloadPierreSurface'

afterEach(() => {
  vi.unstubAllGlobals()
  _setHighlightsWasmAvailableForTest(null)
  _resetHighlightsWasmForTest()
  _setPierreSurfaceImporterForTests(null)
})

describe('createPierrePrePaintHost', () => {
  it('toggles pre-paint off-flow styling and aria-hidden reactively on a diffs-container host', () => {
    const [prePaint, setPrePaint] = createSignal(true)
    let dispose!: () => void
    const host = createRoot((d) => {
      dispose = d
      return createPierrePrePaintHost(prePaint)
    })
    try {
      expect(host.tagName.toLowerCase()).toBe(PIERRE_DIFFS_TAG_NAME)
      expect(host.className).toBe(pierrePrePaintHost)
      expect(host.getAttribute('aria-hidden')).toBe('true')

      setPrePaint(false)
      expect(host.className).toBe('')
      expect(host.hasAttribute('aria-hidden')).toBe(false)

      setPrePaint(true)
      expect(host.className).toBe(pierrePrePaintHost)
      expect(host.getAttribute('aria-hidden')).toBe('true')
    }
    finally {
      dispose()
    }
  })
})

describe('usePierreSurfaceLifecycle', () => {
  it('skips plain fallback on synchronous warm paint and enables it when initial render settles unrevealed', () => {
    createRoot((dispose) => {
      const warm = usePierreSurfaceLifecycle({
        hasContent: () => true,
        context: () => undefined,
        needsHighlightBeforeReveal: () => false,
      })
      expect(warm.active()).toBe(true)
      expect(warm.showPlain()).toBe(false)

      warm.markPainted('key-1', false)
      warm.markInitialRenderSettled()
      expect(warm.revealed()).toBe(true)
      expect(warm.paintedKey()).toBe('key-1')
      expect(warm.showPlain()).toBe(false)

      const cold = usePierreSurfaceLifecycle({
        hasContent: () => true,
        context: () => undefined,
        needsHighlightBeforeReveal: () => false,
      })
      expect(cold.active()).toBe(true)
      expect(cold.showPlain()).toBe(false)

      // Failed initial paint (`undefined` key) leaves host unrevealed.
      cold.markPainted(undefined, true)
      cold.markInitialRenderSettled()
      expect(cold.revealed()).toBe(false)
      expect(cold.paintedKey()).toBeUndefined()
      expect(cold.showPlain()).toBe(true)

      cold.markPainted('key-2', false)
      expect(cold.revealed()).toBe(true)
      expect(cold.showPlain()).toBe(false)
      dispose()
    })
  })

  it('waits for highlight completion when needsHighlightBeforeReveal is true and defers unmask while held', async () => {
    let dispose!: () => void
    const [paused, setPaused] = createSignal(false)
    const [selecting, setSelecting] = createSignal(false)
    const [needsHighlight, setNeedsHighlight] = createSignal(true)
    const [hasContent, setHasContent] = createSignal(true)

    const lifecycle = createRoot((d) => {
      dispose = d
      const ctx: MarkdownRenderContext = {
        syntaxHighlightingPaused: paused,
        textSelectionActive: selecting,
      }
      return usePierreSurfaceLifecycle({
        hasContent,
        context: () => ctx,
        needsHighlightBeforeReveal: needsHighlight,
      })
    })
    try {
      // Plain-AST paint (`highlighted === false`) does not reveal while ANSI highlight is required.
      lifecycle.markPainted('ansi-1', false)
      lifecycle.markInitialRenderSettled()
      expect(lifecycle.revealed()).toBe(false)
      expect(lifecycle.paintedKey()).toBeUndefined()
      expect(lifecycle.showPlain()).toBe(true)

      // Selection starts before highlighted paint lands -> stores paintedKey but keeps plain visible.
      setSelecting(true)
      lifecycle.markPainted('ansi-1', true)
      expect(lifecycle.paintedKey()).toBe('ansi-1')
      expect(lifecycle.revealed()).toBe(false)
      expect(lifecycle.showPlain()).toBe(true)

      // Lifting selection reveals the already-painted host.
      setSelecting(false)
      await Promise.resolve()
      expect(lifecycle.revealed()).toBe(true)
      expect(lifecycle.showPlain()).toBe(false)

      // Clearing content resets entrance so repopulating while paused stays on plain fallback.
      setNeedsHighlight(false)
      setHasContent(false)
      await Promise.resolve()
      expect(lifecycle.active()).toBe(false)
      expect(lifecycle.revealed()).toBe(false)
      expect(lifecycle.paintedKey()).toBeUndefined()
      expect(lifecycle.showPlain()).toBe(false)

      setPaused(true)
      setHasContent(true)
      await Promise.resolve()
      expect(lifecycle.active()).toBe(false)
      expect(lifecycle.showPlain()).toBe(true)

      setPaused(false)
      await Promise.resolve()
      expect(lifecycle.active()).toBe(true)
    }
    finally {
      dispose()
    }
  })

  it('reports unavailable on missing Worker, unavailable WASM, or failed chunk load, except in premeasureMode', async () => {
    let dispose!: () => void
    const [premeasure, setPremeasure] = createSignal(false)
    const lifecycle = createRoot((d) => {
      dispose = d
      return usePierreSurfaceLifecycle({
        hasContent: () => true,
        context: () => ({
          premeasureMode: premeasure(),
        }),
        needsHighlightBeforeReveal: () => false,
      })
    })
    try {
      expect(lifecycle.unavailable()).toBe(false)

      _setHighlightsWasmAvailableForTest(false)
      expect(lifecycle.unavailable()).toBe(true)
      setPremeasure(true)
      expect(lifecycle.unavailable()).toBe(false)
      setPremeasure(false)

      _setHighlightsWasmAvailableForTest(null)
      _resetHighlightsWasmForTest()
      expect(lifecycle.unavailable()).toBe(false)

      _setPierreSurfaceModuleForTests(undefined)
      _setPierreSurfaceImporterForTests(() => Promise.reject(new Error('offline')))
      await ensurePierreSurfaceLoaded()
      expect(lifecycle.unavailable()).toBe(true)

      vi.stubGlobal('Worker', undefined)
      expect(lifecycle.unavailable()).toBe(true)
      setPremeasure(true)
      expect(lifecycle.unavailable()).toBe(false)
    }
    finally {
      dispose()
    }
  })
})
