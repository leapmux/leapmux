import { sweepArtifacts } from './renderArtifactStore'
import { syntaxThemePair } from './syntaxThemeState'

// ---------------------------------------------------------------------------
// Idle warm-start for the render pipeline
//
// The render workers and WASM engine initialize lazily, so the FIRST visible
// code block used to pay the whole cold-start bill on the UI's critical path:
// spawning workers, compiling `@pierre/highlights` WASM, and building the
// remark processor. Kicking one trivial job at idle through the Markdown
// worker, highlight worker, main-thread `@pierre/highlights` WASM loader, and
// `@pierre/diffs` worker pool moves that work to a moment nobody waits on. The
// same idle slot runs the persisted-artifact sweep (TTL + entry cap), which
// needs one execution per session.
//
// The other workers stay cold until their first job, which pays their cold
// start: the Markdown worker of the large lane until a body over
// LARGE_MARKDOWN_BODY_CHARS arrives (see markdownWorkerClient), and the diff
// worker until a diff needs it.
//
// Every worker client and highlighter module is imported dynamically inside
// `warmUpNow` — a static import here would pull them onto `entry-client`'s
// eager modulepreload graph and undo the critical-path cut.
// ---------------------------------------------------------------------------

/** Fallback delay when requestIdleCallback is unavailable (Safari). */
export const WARMUP_FALLBACK_DELAY_MS = 1500

/**
 * Delay on a constrained link (Save-Data, 2g/3g, or a phone-width viewport).
 * The warm-up pulls worker chunks and WASM; starting it 1.5-5s after mount on
 * mobile LTE competes with the shell's remaining work. Twenty seconds leaves
 * first paint alone; the first code block still cold-starts if the user
 * reaches one sooner.
 */
export const WARMUP_CONSTRAINED_DELAY_MS = 20_000

/** Upper bound before a pending idle callback is forced to run anyway. */
export const WARMUP_IDLE_TIMEOUT_MS = 5000

const WARMUP_MARKDOWN = '```ts\nconst warm = 1\n```\n'
const WARMUP_CODE_LANG = 'typescript'
const WARMUP_CODE = 'const warm = 1'

let scheduled = false

/** Visible for testing. */
export function _resetWarmupForTest(): void {
  scheduled = false
}

function isLoginPath(): boolean {
  if (typeof window === 'undefined')
    return false
  const path = window.location?.pathname ?? ''
  return path === '/login' || path.startsWith('/login/')
}

/**
 * True when a warm-up download would steal bandwidth from first paint:
 * Save-Data, a slow effectiveType, or a mobile-layout viewport.
 */
export function isConstrainedStartupNetwork(): boolean {
  if (typeof navigator === 'undefined' || typeof window === 'undefined')
    return false
  const conn = (navigator as Navigator & {
    connection?: { saveData?: boolean, effectiveType?: string }
  }).connection
  if (conn?.saveData)
    return true
  const type = conn?.effectiveType
  if (type === 'slow-2g' || type === '2g' || type === '3g')
    return true
  // `md` breakpoint (768): matches useIsMobileLayout without importing Solid.
  if (window.matchMedia('(max-width: 767px)').matches)
    return true
  return false
}

function warmUpNow(): void {
  // Dynamic imports keep the worker bridges and WASM engine off the
  // entry-client modulepreload graph. Results are discarded (markdown) or
  // cached harmlessly (tokens / pool); calls degrade gracefully where Worker
  // or WASM is unavailable.
  void import('./markdownWorkerClient').then(({ renderMarkdownInWorker }) => {
    void renderMarkdownInWorker(WARMUP_MARKDOWN, syntaxThemePair())
  })
  void import('./highlightWorkerClient').then(({ tokenizeAsync }) => {
    void tokenizeAsync(WARMUP_CODE_LANG, WARMUP_CODE)
  })
  void import('./highlightsEngine').then(async ({ ensureHighlightsWasm }) => {
    if (await ensureHighlightsWasm()) {
      const { getPierreWorkerPool } = await import('./pierreWorkerPool')
      void getPierreWorkerPool()?.initialize()
    }
  })
  void sweepArtifacts()
}

/**
 * Schedule the one-shot warm-up at browser idle. Safe to call from any client
 * entry point; repeat calls, `/login`, and environments without a window are
 * no-ops. Where no worker can start, each warm-up job resolves cleanly.
 *
 * On a constrained network the warm-up is delayed rather than idle-forced, so
 * worker and WASM fetches do not compete with shell hydration on LTE.
 */
export function scheduleRenderPipelineWarmup(): void {
  if (scheduled || typeof window === 'undefined' || isLoginPath())
    return
  scheduled = true
  if (isConstrainedStartupNetwork()) {
    setTimeout(warmUpNow, WARMUP_CONSTRAINED_DELAY_MS)
    return
  }
  if (typeof window.requestIdleCallback === 'function')
    window.requestIdleCallback(() => warmUpNow(), { timeout: WARMUP_IDLE_TIMEOUT_MS })
  else
    setTimeout(warmUpNow, WARMUP_FALLBACK_DELAY_MS)
}
