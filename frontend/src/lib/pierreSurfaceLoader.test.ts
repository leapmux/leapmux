import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { _resetHighlightsWasmForTest, _setHighlightsWasmAvailableForTest } from './highlightsEngine'
import * as realPierreSurface from './pierreSurface'
import {
  _registerPierrePoolResetHookForTests,
  _resetPierreSurfaceLoaderForTests,
  _setDefaultPierreSurfaceModuleForTests,
  _setPierreSurfaceImporterForTests,
  _setPierreSurfaceModuleForTests,
  ensurePierreSurfaceLoaded,
  PIERRE_SURFACE_RETRY_COOLDOWN_MS,
  pierreSurfaceLoadStatus,
  pierreSurfaceModule,
  usePierreRuntime,
} from './pierreSurfaceLoader'

describe('pierreSurfaceLoader', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    _setHighlightsWasmAvailableForTest(null)
    _resetHighlightsWasmForTest()
    _setPierreSurfaceImporterForTests(null)
    _setPierreSurfaceModuleForTests(realPierreSurface)
  })

  it('deduplicates concurrent imports and settles to ready', async () => {
    _setPierreSurfaceModuleForTests(undefined)
    let resolveMod!: (mod: typeof realPierreSurface) => void
    const importer = vi.fn(() => new Promise<typeof realPierreSurface>((resolve) => {
      resolveMod = resolve
    }))
    _setPierreSurfaceImporterForTests(importer)

    const p1 = ensurePierreSurfaceLoaded()
    const p2 = ensurePierreSurfaceLoaded()
    expect(p1).toBe(p2)
    expect(importer).toHaveBeenCalledTimes(1)
    expect(pierreSurfaceLoadStatus()).toBe('loading')
    expect(pierreSurfaceModule()).toBeUndefined()

    resolveMod(realPierreSurface)
    const [m1, m2] = await Promise.all([p1, p2])
    expect(m1).toBe(realPierreSurface)
    expect(m2).toBe(realPierreSurface)
    expect(pierreSurfaceLoadStatus()).toBe('ready')
    expect(pierreSurfaceModule()).toBe(realPierreSurface)
  })

  it('skips loading when Worker is absent or highlights WASM is permanently unavailable', async () => {
    _setPierreSurfaceModuleForTests(undefined)
    const importer = vi.fn(async () => realPierreSurface)
    _setPierreSurfaceImporterForTests(importer)

    _setHighlightsWasmAvailableForTest(false)
    expect(await ensurePierreSurfaceLoaded()).toBeUndefined()
    expect(importer).not.toHaveBeenCalled()

    _setHighlightsWasmAvailableForTest(null)
    vi.stubGlobal('Worker', undefined)
    expect(await ensurePierreSurfaceLoaded()).toBeUndefined()
    expect(importer).not.toHaveBeenCalled()
  })

  it('enforces retry cooldown after chunk failure and recovers once cooldown passes', async () => {
    vi.useFakeTimers()
    _setPierreSurfaceModuleForTests(undefined)
    const importer = vi.fn()
      .mockRejectedValueOnce(new Error('chunk fetch failed'))
      .mockResolvedValueOnce(realPierreSurface)
    _setPierreSurfaceImporterForTests(importer)

    expect(await ensurePierreSurfaceLoaded({ respectCooldown: true })).toBeUndefined()
    expect(pierreSurfaceLoadStatus()).toBe('failed')
    expect(importer).toHaveBeenCalledTimes(1)

    // Suppressed inside cooldown.
    expect(await ensurePierreSurfaceLoaded({ respectCooldown: true })).toBeUndefined()
    expect(importer).toHaveBeenCalledTimes(1)

    vi.advanceTimersByTime(PIERRE_SURFACE_RETRY_COOLDOWN_MS)
    expect(await ensurePierreSurfaceLoaded({ respectCooldown: true })).toBe(realPierreSurface)
    expect(pierreSurfaceLoadStatus()).toBe('ready')
    expect(importer).toHaveBeenCalledTimes(2)
  })

  it('triggers chunk loading through usePierreRuntime only when needed becomes true', async () => {
    _setPierreSurfaceModuleForTests(undefined)
    const importer = vi.fn(async () => realPierreSurface)
    _setPierreSurfaceImporterForTests(importer)

    const [needed, setNeeded] = createSignal(false)
    const dispose = createRoot((d) => {
      usePierreRuntime(needed)
      return d
    })
    expect(importer).not.toHaveBeenCalled()

    setNeeded(true)
    await vi.waitFor(() => {
      expect(pierreSurfaceModule()).toBe(realPierreSurface)
    })
    expect(importer).toHaveBeenCalledTimes(1)
    dispose()
  })

  it('recovers when the importer throws synchronously instead of wedging inFlight', async () => {
    _setPierreSurfaceModuleForTests(undefined)
    let callCount = 0
    _setPierreSurfaceImporterForTests(() => {
      callCount += 1
      if (callCount === 1)
        throw new Error('sync loader failure')
      return Promise.resolve(realPierreSurface)
    })

    expect(await ensurePierreSurfaceLoaded()).toBeUndefined()
    expect(pierreSurfaceLoadStatus()).toBe('failed')
    expect(pierreSurfaceModule()).toBeUndefined()

    expect(await ensurePierreSurfaceLoaded()).toBe(realPierreSurface)
    expect(pierreSurfaceLoadStatus()).toBe('ready')
    expect(callCount).toBe(2)
  })

  it('ignores stale in-flight completions after _setPierreSurfaceModuleForTests resets state', async () => {
    _setPierreSurfaceModuleForTests(undefined)
    let resolveStale!: (mod: typeof realPierreSurface) => void
    let resolveFresh!: (mod: typeof realPierreSurface) => void
    let callCount = 0
    _setPierreSurfaceImporterForTests(() => {
      callCount += 1
      return new Promise<typeof realPierreSurface>((resolve) => {
        if (callCount === 1)
          resolveStale = resolve
        else
          resolveFresh = resolve
      })
    })

    const stale = ensurePierreSurfaceLoaded()
    _setPierreSurfaceModuleForTests(undefined)
    const fresh = ensurePierreSurfaceLoaded()
    expect(fresh).not.toBe(stale)

    resolveStale(realPierreSurface)
    await stale
    expect(pierreSurfaceLoadStatus()).toBe('loading')
    expect(pierreSurfaceModule()).toBeUndefined()
    expect(ensurePierreSurfaceLoaded()).toBe(fresh)

    resolveFresh(realPierreSurface)
    expect(await fresh).toBe(realPierreSurface)
    expect(pierreSurfaceLoadStatus()).toBe('ready')
  })

  it('restores the file default module and invokes pool reset hooks on loader reset', () => {
    const resetPool = vi.fn()
    _registerPierrePoolResetHookForTests(resetPool)
    _setDefaultPierreSurfaceModuleForTests(realPierreSurface)
    try {
      _setPierreSurfaceModuleForTests(undefined)
      expect(pierreSurfaceLoadStatus()).toBe('idle')
      _resetPierreSurfaceLoaderForTests()
      expect(resetPool).toHaveBeenCalledTimes(1)
      expect(pierreSurfaceLoadStatus()).toBe('ready')
      expect(pierreSurfaceModule()).toBe(realPierreSurface)
    }
    finally {
      _setDefaultPierreSurfaceModuleForTests(undefined)
    }
  })
})
