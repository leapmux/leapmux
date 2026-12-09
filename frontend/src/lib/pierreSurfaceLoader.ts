import type { Accessor } from 'solid-js'
import { createEffect, createSignal, on, untrack } from 'solid-js'
import { ensureHighlightsWasm, highlightsStatus } from './highlightsEngine'
import { monotonicNow } from './monotonicNow'
import { canUsePierreWorkerPool } from './pierreConstants'
import { registerTestResetHook } from './testResetHooks'

export type PierreSurfaceModule = typeof import('./pierreSurface')
export type PierreSurfaceLoadStatus = 'idle' | 'loading' | 'ready' | 'failed'

/** Cooldown between UI-triggered retries after a Pierre chunk load failure. */
export const PIERRE_SURFACE_RETRY_COOLDOWN_MS = 30_000

const defaultImporter = (): Promise<PierreSurfaceModule> => import('./pierreSurface')
let importer: () => Promise<PierreSurfaceModule> = defaultImporter
let defaultTestModule: PierreSurfaceModule | undefined
const poolResetHooks = new Set<() => void>()

const [surfaceModule, setSurfaceModule] = createSignal<PierreSurfaceModule | undefined>(undefined)
const [loadStatus, setLoadStatus] = createSignal<PierreSurfaceLoadStatus>('idle')
let inFlight: Promise<PierreSurfaceModule | undefined> | null = null
let lastFailureAt = -Infinity
let loadEpoch = 0

/** Reactive handle to the lazily loaded `pierreSurface` module, or `undefined` until loaded. */
export const pierreSurfaceModule: Accessor<PierreSurfaceModule | undefined> = surfaceModule

/** Reactive lifecycle state of the lazy `pierreSurface` chunk fetch. */
export const pierreSurfaceLoadStatus: Accessor<PierreSurfaceLoadStatus> = loadStatus

/**
 * Dynamically load `pierreSurface.ts` (and its `@pierre/diffs` / `@pierre/patches`
 * / `pierreWorkerPool` graph) once, sharing one in-flight promise across callers.
 *
 * Skips loading when `Worker` is absent or `@pierre/highlights` WASM is
 * permanently unavailable. Transient chunk-load failures settle to `'failed'`
 * so later callers can retry after the cooldown.
 */
export function ensurePierreSurfaceLoaded(
  options?: { respectCooldown?: boolean },
): Promise<PierreSurfaceModule | undefined> {
  const existing = untrack(surfaceModule)
  if (existing !== undefined)
    return Promise.resolve(existing)
  if (!canUsePierreWorkerPool() || untrack(highlightsStatus) === 'unavailable')
    return Promise.resolve(undefined)
  if (
    options?.respectCooldown === true
    && untrack(loadStatus) === 'failed'
    && monotonicNow() - lastFailureAt < PIERRE_SURFACE_RETRY_COOLDOWN_MS
  ) {
    return Promise.resolve(undefined)
  }
  if (inFlight !== null)
    return inFlight

  setLoadStatus('loading')
  const epoch = loadEpoch
  let settled = false
  const slot: { promise: Promise<PierreSurfaceModule | undefined> | null } = { promise: null }
  const pending = (async (): Promise<PierreSurfaceModule | undefined> => {
    try {
      const mod = await importer()
      if (epoch !== loadEpoch)
        return undefined
      lastFailureAt = -Infinity
      setSurfaceModule(() => mod)
      setLoadStatus('ready')
      return mod
    }
    catch {
      if (epoch !== loadEpoch)
        return undefined
      lastFailureAt = monotonicNow()
      setLoadStatus('failed')
      return undefined
    }
    finally {
      settled = true
      if (slot.promise !== null && inFlight === slot.promise)
        inFlight = null
    }
  })()
  slot.promise = pending
  if (!settled)
    inFlight = pending
  return pending
}

/**
 * Trigger `@pierre/highlights` WASM initialization and the lazy `pierreSurface`
 * chunk import in parallel whenever `needed()` becomes true so the two fetches
 * overlap instead of forming a serial waterfall.
 */
export function usePierreRuntime(needed: Accessor<boolean>): void {
  createEffect(on(needed, (active) => {
    if (!active)
      return
    const wasm = untrack(highlightsStatus)
    if (wasm === 'loading' || wasm === 'failed')
      void ensureHighlightsWasm({ respectCooldown: true })
    if (wasm !== 'unavailable' && canUsePierreWorkerPool() && untrack(surfaceModule) === undefined)
      void ensurePierreSurfaceLoaded({ respectCooldown: true })
  }))
}

/** Test hook: register a cleanup callback (such as terminating the worker pool) to run between tests. */
export function _registerPierrePoolResetHookForTests(reset: () => void): void {
  poolResetHooks.add(reset)
}

/** Test hook: preload `pierreSurface` as the default state restored between tests in the current file. */
export function _setDefaultPierreSurfaceModuleForTests(mod: PierreSurfaceModule | undefined): void {
  defaultTestModule = mod
  _setPierreSurfaceModuleForTests(mod)
}

/** Test hook: reset pool listeners, custom importer, and cached module back to the file default. */
export function _resetPierreSurfaceLoaderForTests(): void {
  for (const reset of poolResetHooks)
    reset()
  importer = defaultImporter
  _setPierreSurfaceModuleForTests(defaultTestModule)
}

registerTestResetHook(_resetPierreSurfaceLoaderForTests, 'beforeWorkers')

/** Test hook: preload or clear the cached `pierreSurface` module. */
export function _setPierreSurfaceModuleForTests(mod: PierreSurfaceModule | undefined): void {
  loadEpoch += 1
  inFlight = null
  lastFailureAt = -Infinity
  setSurfaceModule(() => mod)
  setLoadStatus(mod !== undefined
    ? 'ready'
    : 'idle')
}

/** Test hook: inject a custom dynamic importer for chunk-loading tests. */
export function _setPierreSurfaceImporterForTests(
  customImporter: (() => Promise<PierreSurfaceModule>) | null,
): void {
  importer = customImporter ?? defaultImporter
}
