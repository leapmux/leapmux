// @vitest-environment jsdom
import type { Theme } from '@pierre/highlights/core'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import githubDark from '@pierre/highlights/themes/github-dark'
import githubLight from '@pierre/highlights/themes/github-light'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
  ensureHighlightsWasm,
  ensureHighlightsWasmSync,
  HIGHLIGHTS_RETRY_COOLDOWN_MS,
  highlightsStatus,
  resolveHighlightsLang,
  tokenizeLines,
} from './highlightsEngine'

const require = createRequire(import.meta.url)
const WASM_BYTES = readFileSync(require.resolve('@pierre/highlights/highlights.wasm'))
const THEMES: { light: Theme, dark: Theme } = {
  light: githubLight,
  dark: githubDark,
}

function makeWasmResponse(): Response {
  return new Response(WASM_BYTES, {
    status: 200,
    headers: { 'content-type': 'application/wasm' },
  })
}

describe('highlightsEngine', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    vi.useRealTimers()
    _setHighlightsWasmAvailableForTest(null)
    _resetHighlightsWasmForTest()
  })

  it('initializes synchronously in Node/Vitest and tokenizes dual-theme --hls-* tokens', () => {
    expect(highlightsStatus()).toBe('ready')

    const lines = tokenizeLines('const x = 1', 'typescript', THEMES)
    expect(lines).not.toBeNull()
    expect(lines!).toHaveLength(1)
    const styles = lines![0]!.map(t => t.htmlStyle).filter(Boolean)
    expect(styles.some(s => s?.['--hls-light'] && s?.['--hls-dark'])).toBe(true)
  })

  it('tokenizes ANSI escape sequences cleanly', () => {
    const lines = tokenizeLines('\x1B[31merror\x1B[0m plain', 'ansi', THEMES)
    expect(lines).not.toBeNull()
    expect(lines![0]!.map(t => t.content).join('')).toBe('error plain')
    expect(lines![0]![0]!.htmlStyle?.['--hls-light']).toBeTruthy()
    expect(lines![0]![0]!.htmlStyle?.['--hls-dark']).toBeTruthy()
  })

  it('resolves language names and degrades empty, unknown, and prototype keys to text', () => {
    expect(resolveHighlightsLang('TS')).toBe('ts')
    expect(resolveHighlightsLang('typescript')).toBe('typescript')
    expect(resolveHighlightsLang('ansi')).toBe('ansi')
    expect(resolveHighlightsLang('ANSI')).toBe('ansi')
    expect(resolveHighlightsLang('')).toBe('text')
    expect(resolveHighlightsLang('   ')).toBe('text')
    expect(resolveHighlightsLang('constructor')).toBe('text')
    expect(resolveHighlightsLang('__proto__')).toBe('text')
    expect(resolveHighlightsLang('toString')).toBe('text')
    expect(resolveHighlightsLang('totally-made-up-lang')).toBe('text')
  })

  it('collapses overlong lines to one plain token when tokenizeMaxLineLength is exceeded', () => {
    const longLine = `const ${'a'.repeat(200)} = 1`
    const lines = tokenizeLines(longLine, 'typescript', THEMES, { tokenizeMaxLineLength: 50 })
    expect(lines).not.toBeNull()
    expect(lines![0]).toHaveLength(1)
    expect(lines![0]![0]!.content).toBe(longLine)
    // Collapses to a single default-foreground token instead of keyword/identifier tokens.
    const plain = tokenizeLines('plain', 'text', THEMES)
    expect(lines![0]![0]!.htmlStyle).toEqual(plain![0]![0]!.htmlStyle)
  })

  it('degrades cleanly to null when WASM is forced unavailable and restores Node readiness on reset', () => {
    _setHighlightsWasmAvailableForTest(false)
    expect(highlightsStatus()).toBe('unavailable')
    expect(ensureHighlightsWasmSync()).toBe(false)
    expect(tokenizeLines('const x = 1', 'ts', THEMES)).toBeNull()

    _setHighlightsWasmAvailableForTest(null)
    expect(highlightsStatus()).toBe('ready')
    expect(tokenizeLines('const x = 1', 'ts', THEMES)).not.toBeNull()
  })

  it('skips sync disk load when skipSyncInit is enabled and shares one in-flight fetch across concurrent calls', async () => {
    _resetHighlightsWasmForTest({ skipSyncInit: true })
    expect(highlightsStatus()).toBe('loading')

    let resolveFetch!: (res: Response) => void
    const fetchMock = vi.fn(() => new Promise<Response>((resolve) => {
      resolveFetch = resolve
    }))
    vi.stubGlobal('fetch', fetchMock)

    const modSpy = vi.spyOn(WebAssembly, 'Module')
    expect(ensureHighlightsWasmSync()).toBe(false)
    expect(modSpy).not.toHaveBeenCalled()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    const p1 = ensureHighlightsWasm()
    const p2 = ensureHighlightsWasm()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    resolveFetch(makeWasmResponse())
    expect(await Promise.all([p1, p2])).toEqual([true, true])
    expect(highlightsStatus()).toBe('ready')
  })

  it('clones Response before compileStreaming so ArrayBuffer fallback succeeds when streaming fails', async () => {
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    const response = makeWasmResponse()
    const cloneSpy = vi.spyOn(response, 'clone')
    vi.stubGlobal('fetch', vi.fn(async () => response))

    vi.spyOn(WebAssembly, 'compileStreaming').mockRejectedValueOnce(new TypeError('Incorrect response MIME type'))
    const compileSpy = vi.spyOn(WebAssembly, 'compile')

    const ok = await ensureHighlightsWasm()
    expect(ok).toBe(true)
    expect(cloneSpy).toHaveBeenCalledTimes(1)
    expect(compileSpy).toHaveBeenCalledTimes(1)
    expect(highlightsStatus()).toBe('ready')
  })

  it('marks HTTP 503 as transient failed, enforces opt-in cooldown, allows immediate worker retry, and recovers after cooldown', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-01T00:00:00Z'))
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    const fetchMock = vi.fn()
      .mockResolvedValueOnce(new Response('<html>503</html>', { status: 503 }))
      .mockResolvedValueOnce(new Response('<html>503 again</html>', { status: 503 }))
      .mockResolvedValueOnce(makeWasmResponse())
    vi.stubGlobal('fetch', fetchMock)

    // First attempt fails with HTTP 503 -> transient 'failed' (never 'unavailable').
    expect(await ensureHighlightsWasm({ respectCooldown: true })).toBe(false)
    expect(highlightsStatus()).toBe('failed')
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Inside cooldown, UI calls with respectCooldown: true are suppressed.
    expect(await ensureHighlightsWasm({ respectCooldown: true })).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Worker calls omit respectCooldown and retry immediately.
    expect(await ensureHighlightsWasm()).toBe(false)
    expect(highlightsStatus()).toBe('failed')
    expect(fetchMock).toHaveBeenCalledTimes(2)

    // Still inside cooldown after second failure.
    vi.advanceTimersByTime(HIGHLIGHTS_RETRY_COOLDOWN_MS - 1)
    expect(await ensureHighlightsWasm({ respectCooldown: true })).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(2)

    // Past cooldown, UI call retries and recovers to 'ready'.
    vi.advanceTimersByTime(1)
    expect(await ensureHighlightsWasm({ respectCooldown: true })).toBe(true)
    expect(highlightsStatus()).toBe('ready')
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('marks permanent WebAssembly.CompileError on 200 response as unavailable without retrying', async () => {
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    const fetchMock = vi.fn(async () => makeWasmResponse())
    vi.stubGlobal('fetch', fetchMock)
    vi.spyOn(WebAssembly, 'compileStreaming').mockRejectedValue(new WebAssembly.CompileError('CSP blocked'))
    vi.spyOn(WebAssembly, 'compile').mockRejectedValue(new WebAssembly.CompileError('CSP blocked'))

    expect(await ensureHighlightsWasm()).toBe(false)
    expect(highlightsStatus()).toBe('unavailable')

    // Subsequent calls return false without fetching again.
    expect(await ensureHighlightsWasm()).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('treats 200 HTML or truncated WASM responses as retryable failures rather than permanent unavailable', async () => {
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    const fetchMock = vi.fn()
      .mockResolvedValueOnce(
        new Response('<!DOCTYPE html><html>captive portal</html>', {
          status: 200,
          headers: { 'content-type': 'text/html' },
        }),
      )
      .mockResolvedValueOnce(
        new Response(WASM_BYTES.subarray(0, 16), {
          status: 200,
          headers: {
            'content-type': 'application/wasm',
            'content-length': String(WASM_BYTES.byteLength),
          },
        }),
      )
      .mockResolvedValueOnce(makeWasmResponse())
    vi.stubGlobal('fetch', fetchMock)

    expect(await ensureHighlightsWasm()).toBe(false)
    expect(highlightsStatus()).toBe('failed')

    expect(await ensureHighlightsWasm()).toBe(false)
    expect(highlightsStatus()).toBe('failed')

    expect(await ensureHighlightsWasm()).toBe(true)
    expect(highlightsStatus()).toBe('ready')
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('does not wedge inFlightPromise when fetch throws synchronously and ignores stale finally after reset', async () => {
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    const syncThrowFetch = vi.fn()
      .mockImplementationOnce(() => {
        throw new Error('sync fetch failure')
      })
      .mockResolvedValueOnce(makeWasmResponse())
    vi.stubGlobal('fetch', syncThrowFetch)

    expect(await ensureHighlightsWasm()).toBe(false)
    expect(highlightsStatus()).toBe('failed')
    expect(await ensureHighlightsWasm()).toBe(true)
    expect(highlightsStatus()).toBe('ready')
    expect(syncThrowFetch).toHaveBeenCalledTimes(2)

    // A stale fetch settling after _resetHighlightsWasmForTest must not clear
    // a newer in-flight promise.
    _resetHighlightsWasmForTest({ skipSyncInit: true })
    let rejectFirst!: (err: Error) => void
    let resolveSecond!: (res: Response) => void
    const sequencedFetch = vi.fn()
      .mockImplementationOnce(() => new Promise<Response>((_res, rej) => {
        rejectFirst = rej
      }))
      .mockImplementationOnce(() => new Promise<Response>((res) => {
        resolveSecond = res
      }))
    vi.stubGlobal('fetch', sequencedFetch)

    const stale = ensureHighlightsWasm()
    _resetHighlightsWasmForTest({ skipSyncInit: true })
    const freshA = ensureHighlightsWasm()
    rejectFirst(new Error('stale failed'))
    await stale

    const freshB = ensureHighlightsWasm()
    expect(sequencedFetch).toHaveBeenCalledTimes(2)
    resolveSecond(makeWasmResponse())
    expect(await Promise.all([freshA, freshB])).toEqual([true, true])
  })

  it('measures retry cooldown monotonically even when wall-clock Date.now steps backward', async () => {
    vi.useFakeTimers()
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    let wallNow = 1_000_000
    vi.spyOn(Date, 'now').mockImplementation(() => wallNow)
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(new Response('503', { status: 503 }))
      .mockResolvedValueOnce(makeWasmResponse())
    vi.stubGlobal('fetch', fetchMock)

    expect(await ensureHighlightsWasm({ respectCooldown: true })).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Wall clock jumps backward by one hour while monotonic time advances past cooldown.
    wallNow -= 3_600_000
    vi.advanceTimersByTime(HIGHLIGHTS_RETRY_COOLDOWN_MS)

    expect(await ensureHighlightsWasm({ respectCooldown: true })).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('cancels the unread cloned response body when WebAssembly.compileStreaming succeeds', async () => {
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    const response = makeWasmResponse()
    const cancelSpy = vi.spyOn(ReadableStream.prototype, 'cancel')
    vi.stubGlobal('fetch', vi.fn(async () => response))

    expect(await ensureHighlightsWasm()).toBe(true)
    expect(cancelSpy).toHaveBeenCalledTimes(1)
  })
})
