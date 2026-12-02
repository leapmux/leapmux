import type { Lang, Theme, ThemedToken } from '@pierre/highlights/core'
import { codeToTokens, init } from '@pierre/highlights/core'
import wasmUrl from '@pierre/highlights/highlights.wasm?url'
import { resolveBundledLang } from './bundledLanguage'
import { monotonicNow } from './monotonicNow'

/**
 * Pure, Solid-free `@pierre/highlights` WebAssembly lifecycle and tokenizer.
 *
 * Web Workers (`markdownWorker.ts`, `highlightWorker.ts`, `pierreDiffsWorker.ts`)
 * import this module directly so worker bundles never pull in `solid-js` or UI
 * theme stores. Main-thread components consume the reactive SolidJS mirror in
 * `highlightsEngine.ts`.
 */

export type HighlightsStatus = 'loading' | 'ready' | 'failed' | 'unavailable'

/** Minimum delay before UI-mount retries re-fetch WASM after a transient error. */
export const HIGHLIGHTS_RETRY_COOLDOWN_MS = 5_000

/**
 * 31-byte WebAssembly module containing `i32.const 0; i8x16.splat; i8x16.popcnt; end`.
 * Matches `@pierre/diffs`'s `canUseWASM()` probe: under Chromium's 4 KB
 * synchronous compilation limit, while verifying both SIMD support and CSP
 * `'wasm-unsafe-eval'` permission.
 */
const SIMD_PROBE_BYTES = new Uint8Array([
  0,
  97,
  115,
  109,
  1,
  0,
  0,
  0,
  1,
  5,
  1,
  96,
  0,
  1,
  123,
  3,
  2,
  1,
  0,
  10,
  10,
  1,
  8,
  0,
  65,
  0,
  253,
  15,
  253,
  98,
  11,
])

interface NodeFsLike {
  readFileSync: (path: string) => Uint8Array
}

interface NodeModuleLike {
  createRequire: (url: string) => { resolve: (specifier: string) => string }
}

interface NodeProcessLike {
  versions?: { node?: string }
  getBuiltinModule?: (id: string) => unknown
}

function getNodeProcess(): NodeProcessLike | undefined {
  const proc: unknown = Reflect.get(globalThis, 'process')
  return typeof proc === 'object' && proc !== null
    ? (proc as NodeProcessLike)
    : undefined
}

function isNodeRuntime(): boolean {
  return Boolean(getNodeProcess()?.versions?.node)
}

function probeWasmSimd(): boolean {
  try {
    if (typeof WebAssembly !== 'object')
      return false
    const mod = new WebAssembly.Module(SIMD_PROBE_BYTES)
    void new WebAssembly.Instance(mod)
    return true
  }
  catch {
    return false
  }
}

let probeCache: boolean | null = null
let wasmAvailableOverride: boolean | null = null
let syncInitDisabledForTest = false
let inFlightPromise: Promise<boolean> | null = null
let lastFailureAt = -Infinity

/**
 * Whether WebAssembly SIMD can compile and instantiate in this runtime.
 * Probes synchronously with a 31-byte SIMD module and memoizes the result.
 */
function canUseHighlightsWasm(): boolean {
  if (wasmAvailableOverride !== null)
    return wasmAvailableOverride
  probeCache ??= probeWasmSimd()
  return probeCache
}

let status: HighlightsStatus = canUseHighlightsWasm()
  ? 'loading'
  : 'unavailable'

type StatusListener = (next: HighlightsStatus) => void
const statusListeners = new Set<StatusListener>()

function setStatus(next: HighlightsStatus): void {
  if (status === next)
    return
  status = next
  for (const listener of statusListeners)
    listener(next)
}

/** Non-reactive lifecycle state of the `@pierre/highlights` WebAssembly engine. */
export function getHighlightsStatus(): HighlightsStatus {
  return status
}

/** Subscribe to lifecycle state transitions (used by `highlightsEngine.ts`). */
export function onHighlightsStatusChange(listener: StatusListener): () => void {
  statusListeners.add(listener)
  return () => statusListeners.delete(listener)
}

/**
 * Resolve a language name or alias for `@pierre/highlights`, preserving `'ansi'`
 * and degrading empty, prototype-key, or unknown names to `'text'`.
 */
export function resolveHighlightsLang(lang: string): Lang {
  const key = lang.trim().toLowerCase()
  if (key === 'ansi')
    return 'ansi'
  return resolveBundledLang(key) ?? 'text'
}

/**
 * Initialize `@pierre/highlights` synchronously when running in Node/Vitest.
 *
 * In browsers (main thread or Web Workers) or when sync init is disabled in
 * tests, never invokes synchronous `new WebAssembly.Module` on the 397 KB WASM
 * binary; kicks off async `ensureHighlightsWasm` only from `'loading'` and
 * returns `false`.
 */
export function ensureHighlightsWasmSync(): boolean {
  if (status === 'ready')
    return true
  if (!canUseHighlightsWasm() || status === 'unavailable')
    return false

  if (isNodeRuntime() && !syncInitDisabledForTest) {
    try {
      const proc = getNodeProcess()
      const fsMod = proc?.getBuiltinModule?.('node:fs') as NodeFsLike | undefined
      const moduleMod = proc?.getBuiltinModule?.('node:module') as NodeModuleLike | undefined
      if (fsMod && moduleMod) {
        const require = moduleMod.createRequire(import.meta.url)
        const wasmPath = require.resolve('@pierre/highlights/highlights.wasm')
        const bytes = fsMod.readFileSync(wasmPath)
        const mod = new WebAssembly.Module(bytes as BufferSource)
        init(mod)
        lastFailureAt = -Infinity
        setStatus('ready')
        return true
      }
    }
    catch {
      return false
    }
  }

  if (status === 'loading')
    void ensureHighlightsWasm({ respectCooldown: true })
  return false
}

async function compileWasmResponse(res: Response): Promise<WebAssembly.Module> {
  if (typeof WebAssembly.compileStreaming === 'function') {
    const streamRes = typeof res.clone === 'function'
      ? res.clone()
      : res
    try {
      const mod = await WebAssembly.compileStreaming(streamRes)
      if (streamRes !== res)
        void res.body?.cancel()?.catch(() => {})
      return mod
    }
    catch {
      // Fall back to ArrayBuffer compilation (e.g. Tauri `tauri://` MIME type
      // or test stubs where compileStreaming rejects). Non-WASM or truncated
      // payloads throw a retryable Error (`'failed'`), while compile or CSP
      // failures on valid WASM bytes still settle to `'unavailable'`.
    }
  }
  const buffer = await res.arrayBuffer()
  const bytes = new Uint8Array(buffer)
  if (
    bytes.byteLength < 8
    || bytes[0] !== 0x00
    || bytes[1] !== 0x61
    || bytes[2] !== 0x73
    || bytes[3] !== 0x6D
  ) {
    throw new Error('Fetched highlights WASM payload is missing the \\0asm magic header')
  }
  const contentEncoding = res.headers?.get('content-encoding')
  const contentLength = res.headers?.get('content-length')
  if (!contentEncoding && contentLength !== null) {
    const expected = Number(contentLength)
    if (Number.isInteger(expected) && expected > 0 && bytes.byteLength < expected)
      throw new Error(`Fetched highlights WASM payload truncated (${bytes.byteLength} of ${expected} bytes)`)
  }
  return WebAssembly.compile(buffer)
}

/**
 * Fetch and compile `@pierre/highlights` WASM asynchronously.
 *
 * Shares one in-flight promise across concurrent callers. Permanent compile or
 * CSP failures settle to `'unavailable'`; transient fetch or HTTP failures
 * settle to `'failed'` so later calls can retry. Pass `{ respectCooldown: true }`
 * from UI mount triggers to suppress retry storms during outages; omit it from
 * workers whose callers already cap retries.
 */
export async function ensureHighlightsWasm(
  options?: { respectCooldown?: boolean },
): Promise<boolean> {
  if (status === 'ready')
    return true
  if (!canUseHighlightsWasm() || status === 'unavailable')
    return false

  if (isNodeRuntime() && !syncInitDisabledForTest && ensureHighlightsWasmSync())
    return true

  if (
    options?.respectCooldown === true
    && status === 'failed'
    && monotonicNow() - lastFailureAt < HIGHLIGHTS_RETRY_COOLDOWN_MS
  ) {
    return false
  }

  if (inFlightPromise !== null)
    return inFlightPromise

  setStatus('loading')

  let settled = false
  const slot: { promise: Promise<boolean> | null } = { promise: null }
  const pending = (async (): Promise<boolean> => {
    try {
      const res = await fetch(wasmUrl)
      if (!res.ok) {
        lastFailureAt = monotonicNow()
        setStatus('failed')
        return false
      }
      const mod = await compileWasmResponse(res)
      init(mod)
      lastFailureAt = -Infinity
      setStatus('ready')
      return true
    }
    catch (err) {
      if (err instanceof WebAssembly.CompileError || err instanceof RangeError) {
        setStatus('unavailable')
      }
      else {
        lastFailureAt = monotonicNow()
        setStatus('failed')
      }
      return false
    }
    finally {
      settled = true
      if (slot.promise !== null && inFlightPromise === slot.promise)
        inFlightPromise = null
    }
  })()
  slot.promise = pending

  if (!settled)
    inFlightPromise = pending
  return pending
}

/**
 * Tokenize `code` with dual light/dark Zed themes using the `--hls-` CSS
 * variable prefix. Returns `null` when WASM is not ready so callers degrade to
 * plain text without throwing.
 */
export function tokenizeLines(
  code: string,
  lang: string,
  themes: { light: Theme, dark: Theme },
  options?: { tokenizeMaxLineLength?: number },
): ThemedToken[][] | null {
  if (status !== 'ready')
    return null
  const result = codeToTokens(code, {
    lang: resolveHighlightsLang(lang),
    themes,
    defaultColor: false,
    cssVariablePrefix: '--hls-',
    ...(options?.tokenizeMaxLineLength !== undefined
      ? { tokenizeMaxLineLength: options.tokenizeMaxLineLength }
      : {}),
  })
  return result.tokens
}

/**
 * Test hook: force WebAssembly availability on or off (`null` restores real
 * runtime detection and synchronous Node/Vitest readiness).
 */
export function _setHighlightsWasmAvailableForTest(available: boolean | null): void {
  wasmAvailableOverride = available
  probeCache = null
  inFlightPromise = null
  lastFailureAt = -Infinity
  syncInitDisabledForTest = false

  if (!canUseHighlightsWasm()) {
    setStatus('unavailable')
    return
  }

  if (status === 'ready')
    return

  if (isNodeRuntime()) {
    setStatus('loading')
    ensureHighlightsWasmSync()
    return
  }

  setStatus('loading')
}

/**
 * Test hook: clear cached WASM state, in-flight promise, and retry cooldown.
 * Pass `{ skipSyncInit: true }` to keep `ensureHighlightsWasmSync()` on the
 * browser non-sync path so tests can exercise `'loading'`, `'failed'`, and
 * async `fetch()` compilation in Node/Vitest.
 */
export function _resetHighlightsWasmForTest(options?: { skipSyncInit?: boolean }): void {
  wasmAvailableOverride = null
  probeCache = null
  inFlightPromise = null
  lastFailureAt = -Infinity
  syncInitDisabledForTest = options?.skipSyncInit === true

  if (!canUseHighlightsWasm()) {
    setStatus('unavailable')
    return
  }

  setStatus('loading')
  if (isNodeRuntime() && !syncInitDisabledForTest)
    ensureHighlightsWasmSync()
}

// Initialize synchronously at module load in Node/Vitest so unit tests start
// ready without hitting `installNetworkGuard()`.
if (isNodeRuntime() && canUseHighlightsWasm())
  ensureHighlightsWasmSync()
