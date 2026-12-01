import type { Theme } from '@pierre/highlights/core'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import githubDark from '@pierre/highlights/themes/github-dark'
import githubLight from '@pierre/highlights/themes/github-light'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
  canUseHighlightsWasm,
  ensureHighlightsWasm,
  ensureHighlightsWasmSync,
  HIGHLIGHTS_RETRY_COOLDOWN_MS,
  highlightsReady,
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
    vi.restoreAllMocks()
    vi.useRealTimers()
    _setHighlightsWasmAvailableForTest(null)
    _resetHighlightsWasmForTest()
  })

  it('initializes synchronously in Node/Vitest and tokenizes dual-theme --hls-* tokens', () => {
    expect(canUseHighlightsWasm()).toBe(true)
    expect(highlightsStatus()).toBe('ready')
    expect(highlightsReady()).toBe(true)

    const lines = tokenizeLines('const x = 1', 'typescript', THEMES)
    expect(lines).not.toBeNull()
    expect(lines!.length).toBe(1)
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
    expect(canUseHighlightsWasm()).toBe(false)
    expect(highlightsStatus()).toBe('unavailable')
    expect(highlightsReady()).toBe(false)
    expect(ensureHighlightsWasmSync()).toBe(false)
    expect(tokenizeLines('const x = 1', 'ts', THEMES)).toBeNull()

    _setHighlightsWasmAvailableForTest(null)
    expect(canUseHighlightsWasm()).toBe(true)
    expect(highlightsStatus()).toBe('ready')
    expect(highlightsReady()).toBe(true)
    expect(tokenizeLines('const x = 1', 'ts', THEMES)).not.toBeNull()
  })

  it('skips sync disk load when skipSyncInit is enabled and shares one in-flight fetch across concurrent calls', async () => {
    _resetHighlightsWasmForTest({ skipSyncInit: true })
    expect(highlightsStatus()).toBe('loading')
    expect(highlightsReady()).toBe(false)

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
    expect(highlightsReady()).toBe(true)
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
    expect(highlightsReady()).toBe(true)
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
    expect(highlightsReady()).toBe(false)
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
    expect(highlightsReady()).toBe(true)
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
    expect(highlightsReady()).toBe(false)

    // Subsequent calls return false without fetching again.
    expect(await ensureHighlightsWasm()).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})
