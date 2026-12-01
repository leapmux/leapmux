import type { Lang, Theme, ThemedToken } from '@pierre/highlights/core'
import type { Accessor } from 'solid-js'
import { codeToTokens, init, isSupportedLanguage } from '@pierre/highlights/core'
import wasmUrl from '@pierre/highlights/highlights.wasm?url'
import { batch, createSignal, untrack } from 'solid-js'

export type HighlightsStatus = 'loading' | 'ready' | 'failed' | 'unavailable'

/** Minimum delay before UI-mount retries re-fetch WASM after a transient error. */
export const HIGHLIGHTS_RETRY_COOLDOWN_MS = 5_000

/**
 * 31-byte WebAssembly module containing one SIMD v128.const instruction.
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
let wasmInitialized = false
let inFlightPromise: Promise<boolean> | null = null
let lastFailureAt = 0

/**
 * Whether WebAssembly SIMD can compile and instantiate in this runtime.
 * Probes synchronously with a 31-byte SIMD module and memoizes the result.
 */
export function canUseHighlightsWasm(): boolean {
  if (wasmAvailableOverride !== null)
    return wasmAvailableOverride
  probeCache ??= probeWasmSimd()
  return probeCache
}

const initialStatus: HighlightsStatus = canUseHighlightsWasm()
  ? 'loading'
  : 'unavailable'

// Two module-scope signals updated atomically in `setStatus` rather than a
// module-scope `createMemo`: avoids Solid's outside-`createRoot` warning in
// dev mode and stays mutable under `solid-js/dist/server.js` in Vitest's node
// project, while signal equality still suppresses `'loading' -> 'failed'` churn.
const [highlightsStatusSignal, setHighlightsStatusSignal] = createSignal<HighlightsStatus>(initialStatus)
const [highlightsReadySignal, setHighlightsReadySignal] = createSignal<boolean>(false)

function setStatus(next: HighlightsStatus): void {
  batch(() => {
    setHighlightsStatusSignal(next)
    setHighlightsReadySignal(next === 'ready')
  })
}

/** Reactive lifecycle state of the `@pierre/highlights` WebAssembly engine. */
export const highlightsStatus: Accessor<HighlightsStatus> = highlightsStatusSignal

/** Reactive boolean that is `true` only when `@pierre/highlights` WASM is ready. */
export const highlightsReady: Accessor<boolean> = highlightsReadySignal

/**
 * Resolve a language name or alias for `@pierre/highlights`, preserving `'ansi'`
 * and degrading empty, prototype-key, or unknown names to `'text'`.
 */
export function resolveHighlightsLang(lang: string): Lang {
  const key = lang.trim().toLowerCase()
  if (key === '')
    return 'text'
  if (key === 'ansi')
    return 'ansi'
  if (key in Object.prototype)
    return 'text'
  return isSupportedLanguage(key)
    ? (key as Lang)
    : 'text'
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
  if (wasmInitialized && untrack(highlightsStatusSignal) === 'ready')
    return true
  if (!canUseHighlightsWasm() || untrack(highlightsStatusSignal) === 'unavailable')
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
        wasmInitialized = true
        lastFailureAt = 0
        setStatus('ready')
        return true
      }
    }
    catch {
      return false
    }
  }

  if (untrack(highlightsStatusSignal) === 'loading')
    void ensureHighlightsWasm({ respectCooldown: true })
  return false
}

class TransientHighlightsFetchError extends Error {}

async function compileWasmResponse(res: Response): Promise<WebAssembly.Module> {
  if (typeof WebAssembly.compileStreaming === 'function') {
    try {
      const streamRes = typeof res.clone === 'function'
        ? res.clone()
        : res
      return await WebAssembly.compileStreaming(streamRes)
    }
    catch {
      // Fall back to ArrayBuffer compilation (e.g. Tauri `tauri://` MIME type
      // or test stubs where compileStreaming rejects). If compilation itself is
      // blocked by CSP or corrupt bytes, WebAssembly.compile throws the same
      // permanent error below.
    }
  }
  const buffer = await res.arrayBuffer()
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
  if (wasmInitialized && untrack(highlightsStatusSignal) === 'ready')
    return true
  if (!canUseHighlightsWasm() || untrack(highlightsStatusSignal) === 'unavailable')
    return false

  if (isNodeRuntime() && !syncInitDisabledForTest && ensureHighlightsWasmSync())
    return true

  if (
    options?.respectCooldown === true
    && untrack(highlightsStatusSignal) === 'failed'
    && Date.now() - lastFailureAt < HIGHLIGHTS_RETRY_COOLDOWN_MS
  ) {
    return false
  }

  if (inFlightPromise !== null)
    return inFlightPromise

  setStatus('loading')

  const pending = (async (): Promise<boolean> => {
    try {
      const res = await fetch(wasmUrl)
      if (!res.ok)
        throw new TransientHighlightsFetchError(`HTTP ${res.status}`)
      const mod = await compileWasmResponse(res)
      init(mod)
      wasmInitialized = true
      lastFailureAt = 0
      setStatus('ready')
      return true
    }
    catch (err) {
      if (
        !(err instanceof TransientHighlightsFetchError)
        && (err instanceof WebAssembly.CompileError || err instanceof RangeError)
      ) {
        setStatus('unavailable')
      }
      else {
        lastFailureAt = Date.now()
        setStatus('failed')
      }
      return false
    }
    finally {
      inFlightPromise = null
    }
  })()

  inFlightPromise = pending
  return pending
}

/**
 * Tokenize `code` with dual light/dark Zed themes. Returns `null` when WASM is
 * not ready so callers can degrade to plain text without throwing.
 */
export function tokenizeLines(
  code: string,
  lang: string,
  themes: { light: Theme, dark: Theme },
  options?: { cssVariablePrefix?: string, tokenizeMaxLineLength?: number },
): ThemedToken[][] | null {
  if (!wasmInitialized || untrack(highlightsStatusSignal) !== 'ready')
    return null
  const result = codeToTokens(code, {
    lang: resolveHighlightsLang(lang),
    themes,
    defaultColor: false,
    cssVariablePrefix: options?.cssVariablePrefix ?? '--hls-',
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
  lastFailureAt = 0
  syncInitDisabledForTest = false

  if (available === false) {
    wasmInitialized = false
    setStatus('unavailable')
    return
  }

  if (!canUseHighlightsWasm()) {
    wasmInitialized = false
    setStatus('unavailable')
    return
  }

  if (wasmInitialized) {
    setStatus('ready')
    return
  }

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
  lastFailureAt = 0
  wasmInitialized = false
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
