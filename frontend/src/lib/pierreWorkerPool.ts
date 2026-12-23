import type { SyntaxThemePair } from './syntaxThemes'
import { registerCustomTheme } from '@pierre/diffs'
import { WorkerPoolManager } from '@pierre/diffs/worker'
import { onAccountDataDeleted } from './browserStorage'
import { highlightsStatus } from './highlightsEngine'
import { canUsePierreWorkerPool, PIERRE_TOKENIZE_MAX_LINE_LENGTH } from './pierreConstants'
import { _registerPierrePoolResetHookForTests } from './pierreSurfaceLoader'
import { LOADABLE_SYNTAX_THEMES, loadSyntaxTheme } from './syntaxThemes'
import { syntaxThemePair } from './syntaxThemeState'
import { onSyntaxThemeApplied } from './syntaxThemeStore'

let themesRegistered = false
let poolSingleton: WorkerPoolManager | undefined
let unsubscribeThemeApplied: (() => void) | undefined

function ensureThemesRegistered(): void {
  if (themesRegistered)
    return
  themesRegistered = true
  for (const name of LOADABLE_SYNTAX_THEMES)
    registerCustomTheme(name, () => loadSyntaxTheme(name), 'zed')
}

/**
 * Update the active Pierre worker pool's theme pair.
 *
 * No-op before the pool is lazily created; when active, sends
 * `set-render-options` to every worker and clears the pool's AST caches.
 */
async function syncPierreWorkerPoolTheme(pair: SyntaxThemePair): Promise<void> {
  if (poolSingleton === undefined)
    return
  ensureThemesRegistered()
  await poolSingleton.setRenderOptions({
    theme: { light: pair.light, dark: pair.dark },
  })
}

/**
 * Return the lazily initialized `@pierre/diffs` `WorkerPoolManager` singleton,
 * or `undefined` when `@pierre/highlights` WASM is not ready or `Worker` is
 * unavailable.
 *
 * Never constructs `WorkerPoolManager` before `highlightsStatus() === 'ready'`,
 * preventing `@pierre/diffs` from attempting synchronous main-thread WASM
 * compilation when SIMD or CSP blocks WASM.
 */
export function getPierreWorkerPool(): WorkerPoolManager | undefined {
  if (highlightsStatus() !== 'ready' || !canUsePierreWorkerPool())
    return undefined
  if (poolSingleton !== undefined)
    return poolSingleton

  ensureThemesRegistered()
  const pair = syntaxThemePair()
  poolSingleton = new WorkerPoolManager(
    {
      workerFactory: () => new Worker(new URL('./pierreDiffsWorker.ts', import.meta.url), { type: 'module' }),
      ...(import.meta.env.MODE === 'test'
        ? { poolSize: 1 }
        : {}),
    },
    {
      theme: { light: pair.light, dark: pair.dark },
      preferredHighlighter: 'highlights',
      preferredDiffLib: '@pierre/patches',
      lineDiffType: 'word-alt',
      tokenizeMaxLineLength: PIERRE_TOKENIZE_MAX_LINE_LENGTH,
    },
  )
  unsubscribeThemeApplied = onSyntaxThemeApplied(syncPierreWorkerPoolTheme)
  return poolSingleton
}

/** Terminate the workers, and drop the pool with its caches. The next use creates a new pool. */
function terminatePool(): void {
  unsubscribeThemeApplied?.()
  unsubscribeThemeApplied = undefined
  if (poolSingleton !== undefined) {
    poolSingleton.terminate()
    poolSingleton = undefined
  }
}

// The caches hold files of the account.
onAccountDataDeleted(terminatePool)

/** Test hook, so Vitest tests never leak cached ASTs, timers, or rAF callbacks across tests. */
export function resetPierreWorkerPoolForTests(): void {
  terminatePool()
}

_registerPierrePoolResetHookForTests(resetPierreWorkerPoolForTests)
