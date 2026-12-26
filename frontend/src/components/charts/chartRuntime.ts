// Signal-backed dynamic import loader for the interactive charting bundle.
//
// Uses `import type` only for `./chartRuntimeBundle` so consumers importing
// `useChartRuntime` pull zero `@tanstack/charts` code into the main chunk, and
// uses no Solid `lazy()` / `Suspense` (obeying `leapmux/no-suspending-import`).

import type { Accessor } from 'solid-js'
import { createSignal } from 'solid-js'

export type ChartRuntime = typeof import('./chartRuntimeBundle')

const defaultLoader = (): Promise<ChartRuntime> => import('./chartRuntimeBundle')

let activeLoader: () => Promise<ChartRuntime> = defaultLoader
let cachedRuntime: ChartRuntime | undefined
let inFlightLoad: Promise<ChartRuntime> | undefined
let generation = 0

const [runtime, setRuntime] = createSignal<ChartRuntime | undefined>(undefined)
const [failed, setFailed] = createSignal(false)

/**
 * Load and cache the interactive chart runtime chunk.
 *
 * Transient chunk failures clear `inFlightLoad` and mark `failed(true)` without
 * poisoning the session, so `retry()` or a later mount can recover.
 */
export function loadChartRuntime(): Promise<ChartRuntime> {
  if (cachedRuntime !== undefined)
    return Promise.resolve(cachedRuntime)
  if (inFlightLoad !== undefined)
    return inFlightLoad

  const myGeneration = generation
  setFailed(false)

  const pending = activeLoader().then(
    (mod) => {
      if (myGeneration !== generation)
        return mod
      cachedRuntime = mod
      inFlightLoad = undefined
      setRuntime(() => mod)
      setFailed(false)
      return mod
    },
    (err: unknown) => {
      if (myGeneration === generation) {
        inFlightLoad = undefined
        setFailed(true)
      }
      throw err
    },
  )

  inFlightLoad = pending
  return pending
}

export interface UseChartRuntimeResult {
  runtime: Accessor<ChartRuntime | undefined>
  failed: Accessor<boolean>
  retry: () => void
}

/**
 * Solid hook backed by shared module-level signals so every mounted chart
 * transitions together when the lazy chunk resolves or recovers via `retry()`.
 */
export function useChartRuntime(): UseChartRuntimeResult {
  if (cachedRuntime === undefined && inFlightLoad === undefined) {
    void loadChartRuntime().catch(() => {})
  }

  const retry = () => {
    if (cachedRuntime !== undefined)
      return
    setFailed(false)
    void loadChartRuntime().catch(() => {})
  }

  return { runtime, failed, retry }
}

/** Preload the real chart runtime chunk so component tests render synchronously. */
export function preloadChartRuntimeForTest(): Promise<ChartRuntime> {
  return loadChartRuntime()
}

/**
 * Reset cached runtime state and optionally install a controlled loader seam.
 * Call only in isolated `dom` tests (never in `DOM_SHARED_TEST_FILES`), and
 * restore with `_resetChartRuntimeForTest()` in `afterEach`.
 */
export function _resetChartRuntimeForTest(loader?: () => Promise<ChartRuntime>): void {
  generation += 1
  cachedRuntime = undefined
  inFlightLoad = undefined
  activeLoader = loader ?? defaultLoader
  setRuntime(undefined)
  setFailed(false)
}
