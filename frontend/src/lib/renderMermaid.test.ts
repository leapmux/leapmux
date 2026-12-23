import type { MermaidRenderResult } from '~/lib/mermaidProtocol'
import type { ArtifactNamespace } from '~/lib/renderArtifactStore'
import { createEffect, createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import {
  _registerDiagramFontResetHookForTests,
  _resetDiagramFontsForTests,
  diagramFonts,
  diagramFontsKey,
  diagramFontsStillCurrent,
  onDiagramFontChange,
  resolveUiFontStack,
  setDiagramFonts,
} from '~/lib/diagramFontStore'
import { DEFAULT_MONO_FONT_FAMILY } from '~/lib/fontStack'
import { applyTheme } from '~/lib/themeStore'
import { deferred } from '~/test-support/async'

let storeAvailable = true
const artifactStore = new Map<string, unknown>()
/** The key of an entry in `artifactStore`. */
function artifactMapKey(ns: ArtifactNamespace, source: string): string {
  return `${ns.account}\0${ns.name}\0${source}`
}
let getArtifactImpl: (ns: ArtifactNamespace, source: string) => Promise<unknown> = (ns, source) =>
  Promise.resolve(artifactStore.get(artifactMapKey(ns, source)))

const workerCalls: Array<{ source: string, fonts: { sans: string, mono: string }, nowMs: number | undefined }> = []
let workerImpl: (source: string, fonts: { sans: string, mono: string }, nowMs: number | undefined) => Promise<MermaidRenderResult>

vi.mock('~/lib/mermaidWorkerClient', () => ({
  renderMermaidInWorker: (
    source: string,
    fonts: { sans: string, mono: string },
    nowMs: number | undefined,
  ) => {
    workerCalls.push({ source, fonts, nowMs })
    return workerImpl(source, fonts, nowMs)
  },
}))

vi.mock('~/lib/renderArtifactStore', () => ({
  RENDER_ARTIFACT_CACHE_VERSION: 6,
  isArtifactStoreAvailable: () => storeAvailable,
  getArtifact: (ns: ArtifactNamespace, source: string) => getArtifactImpl(ns, source),
  putArtifact: (ns: ArtifactNamespace, source: string, value: unknown) => {
    artifactStore.set(artifactMapKey(ns, source), value)
    return Promise.resolve()
  },
}))

function okResult(svg = '<svg/>', diagramType = 'flowchart'): MermaidRenderResult {
  return {
    ok: true,
    svg,
    width: 200,
    height: 100,
    diagramType,
  }
}

async function flushMicrotasks(rounds = 6): Promise<void> {
  for (let i = 0; i < rounds; i++)
    await Promise.resolve()
}

describe('diagramFontStore', () => {
  afterEach(() => {
    setDiagramFonts(undefined, DEFAULT_MONO_FONT_FAMILY)
  })

  it('defaults to design-token sans and default mono stacks, combines custom UI fonts, skips no-ops, and supports unsubscribe', () => {
    expect(diagramFonts().sans).toBe(DESIGN_TOKENS.typography.sansStack)
    expect(diagramFonts().mono).toBe(DEFAULT_MONO_FONT_FAMILY)
    expect(resolveUiFontStack(undefined)).toBeUndefined()
    expect(resolveUiFontStack('   ')).toBeUndefined()
    expect(resolveUiFontStack('"Inter"')).toBe(`"Inter", ${DESIGN_TOKENS.typography.sansStack}`)
    const initial = diagramFonts()
    expect(diagramFontsStillCurrent(initial)).toBe(true)

    const listener = vi.fn()
    const unsub = onDiagramFontChange(listener)

    setDiagramFonts(undefined, DEFAULT_MONO_FONT_FAMILY)
    expect(listener).not.toHaveBeenCalled()

    setDiagramFonts('"Inter"', DEFAULT_MONO_FONT_FAMILY)
    expect(listener).toHaveBeenCalledTimes(1)
    expect(diagramFonts().sans).toBe(`"Inter", ${DESIGN_TOKENS.typography.sansStack}`)
    expect(diagramFontsStillCurrent(initial)).toBe(false)
    expect(diagramFontsStillCurrent(diagramFonts())).toBe(true)
    expect(diagramFontsKey(diagramFonts())).not.toBe(diagramFontsKey(initial))

    setDiagramFonts('"Inter"', DEFAULT_MONO_FONT_FAMILY)
    expect(listener).toHaveBeenCalledTimes(1)

    unsub()
    setDiagramFonts('"IBM Plex Sans"', '"Fira Code"')
    expect(listener).toHaveBeenCalledTimes(1)
    expect(diagramFonts().mono).toBe('"Fira Code"')

    const resetHook = vi.fn()
    const unregisterResetHook = _registerDiagramFontResetHookForTests(resetHook)
    const changeSpy = vi.fn()
    const unsubChange = onDiagramFontChange(changeSpy)
    try {
      _resetDiagramFontsForTests()
      expect(diagramFonts().sans).toBe(DESIGN_TOKENS.typography.sansStack)
      expect(diagramFonts().mono).toBe(DEFAULT_MONO_FONT_FAMILY)
      expect(resetHook).toHaveBeenCalledTimes(1)
      expect(changeSpy).not.toHaveBeenCalled()
    }
    finally {
      unregisterResetHook()
      unsubChange()
    }
    // After teardown, subsequent resets must not invoke the unregistered hook.
    _resetDiagramFontsForTests()
    expect(resetHook).toHaveBeenCalledTimes(1)
  })
})

describe('renderMermaid', () => {
  let mod: typeof import('~/lib/renderMermaid')

  beforeEach(async () => {
    workerCalls.length = 0
    artifactStore.clear()
    storeAvailable = true
    setDiagramFonts(undefined, DEFAULT_MONO_FONT_FAMILY)
    workerImpl = async source => okResult(`<svg>${source.slice(0, 12)}</svg>`)
    mod = await import('~/lib/renderMermaid')
    mod._resetMermaidCache()
  })

  afterEach(() => {
    mod._resetMermaidCache()
    setDiagramFonts(undefined, DEFAULT_MONO_FONT_FAMILY)
    getArtifactImpl = (ns, source) => Promise.resolve(artifactStore.get(artifactMapKey(ns, source)))
  })

  it('detects Gantt charts after YAML frontmatter, init directives, and %% single-line comments, and falls back when createdAt is absent or invalid', () => {
    const flow = mod.ganttDateContext('flowchart LR\n  A --> B', '2026-01-15T10:00:00Z')
    expect(flow).toEqual({ dayKey: '', nowMs: undefined })

    const ganttWithHeader = [
      '---',
      'title: Roadmap',
      '---',
      '%%{init: {"gantt": {"barHeight": 20}}}%%',
      '%% single-line comment before gantt',
      'gantt',
      '  Task A :5d',
    ].join('\n')

    const localDay1 = new Date(2026, 0, 15, 12, 0, 0)
    const localDay2 = new Date(2026, 0, 16, 12, 0, 0)
    const d1 = mod.ganttDateContext(ganttWithHeader, localDay1.toISOString())
    const d2 = mod.ganttDateContext(ganttWithHeader, localDay2.toISOString())
    expect(d1.dayKey).toBe(`2026-01-15|${localDay1.getTimezoneOffset()}`)
    expect(d2.dayKey).toBe(`2026-01-16|${localDay2.getTimezoneOffset()}`)
    expect(d1.dayKey).not.toBe(d2.dayKey)
    expect(d1.nowMs).toBe(new Date(2026, 0, 15).getTime())

    const emptyOpenGantt = '---\n---\ntitle: Roadmap\n---\ngantt\n  Task A :5d'
    expect(mod.ganttDateContext(emptyOpenGantt, localDay1.toISOString()).dayKey).toBe(d1.dayKey)

    const nbspFrontmatterGantt = '---\u00A0\ntitle: Roadmap\n---\u00A0\ngantt\n  Task A :5d'
    expect(mod.ganttDateContext(nbspFrontmatterGantt, localDay1.toISOString()).dayKey).toBe(d1.dayKey)

    const fixedNow = new Date(2026, 4, 15, 14, 30, 0)
    vi.useFakeTimers()
    try {
      vi.setSystemTime(fixedNow)
      const expectedFallback = {
        dayKey: `2026-05-15|${fixedNow.getTimezoneOffset()}`,
        nowMs: new Date(2026, 4, 15).getTime(),
      }

      expect(mod.ganttDateContext('gantt\n  Task A :5d')).toEqual(expectedFallback)
      expect(mod.ganttDateContext('gantt\n  Task A :5d', undefined)).toEqual(expectedFallback)
      expect(mod.ganttDateContext('gantt\n  Task A :5d', 'not-a-date')).toEqual(expectedFallback)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('deduplicates in-flight renders, shares non-Gantt cache across timestamps, and scopes Gantt across memory and IndexedDB by dayKey', async () => {
    const flowSrc = 'flowchart LR\n  A --> B'
    expect(mod.requestMermaidSvg(flowSrc, { createdAt: '2026-01-10T01:00:00Z' })).toBeUndefined()
    expect(mod.requestMermaidSvg(flowSrc, { createdAt: '2026-01-20T01:00:00Z' })).toBeUndefined()
    await flushMicrotasks()

    expect(workerCalls).toHaveLength(1)
    expect(workerCalls[0]?.nowMs).toBeUndefined()
    const flowCached = mod.getCachedMermaidSvg(flowSrc, '2026-02-01T00:00:00Z')
    expect(flowCached).toMatchObject({ ok: true })

    // Gantt with two different calendar days produces distinct cache AND IndexedDB entries.
    const ganttSrc = '%% comment\ngantt\n  Task A :5d'
    workerImpl = async (_src, _fonts, nowMs) => okResult(`<svg data-now="${nowMs}"/>`, 'gantt')

    expect(mod.requestMermaidSvg(ganttSrc, { createdAt: '2026-01-10T12:00:00Z' })).toBeUndefined()
    expect(mod.requestMermaidSvg(ganttSrc, { createdAt: '2026-01-11T12:00:00Z' })).toBeUndefined()
    await flushMicrotasks()

    expect(workerCalls).toHaveLength(3)
    const day1 = mod.getCachedMermaidSvg(ganttSrc, '2026-01-10T12:00:00Z')
    const day2 = mod.getCachedMermaidSvg(ganttSrc, '2026-01-11T12:00:00Z')
    expect(day1?.ok && day1.svg).not.toBe(day2?.ok && day2.svg)
    // One shared flowchart entry plus two Gantt day entries in IndexedDB.
    expect(artifactStore.size).toBe(3)

    // Clear in-memory cache and confirm IndexedDB warm-start serves the shared flowchart entry across
    // timestamps and distinct per-day Gantt entries with zero worker dispatches.
    mod._resetMermaidCache()
    workerCalls.length = 0

    expect(mod.requestMermaidSvg(flowSrc, { createdAt: '2026-02-01T00:00:00Z' })).toBeUndefined()
    expect(mod.requestMermaidSvg(ganttSrc, { createdAt: '2026-01-10T12:00:00Z' })).toBeUndefined()
    expect(mod.requestMermaidSvg(ganttSrc, { createdAt: '2026-01-11T12:00:00Z' })).toBeUndefined()
    await flushMicrotasks()

    expect(workerCalls).toHaveLength(0)
    expect(mod.getCachedMermaidSvg(flowSrc, '2026-02-01T00:00:00Z')).toEqual(flowCached)
    expect(mod.getCachedMermaidSvg(ganttSrc, '2026-01-10T12:00:00Z')).toEqual(day1)
    expect(mod.getCachedMermaidSvg(ganttSrc, '2026-01-11T12:00:00Z')).toEqual(day2)
  })

  it('invalidates cache and drops stale in-flight completions when diagram fonts change', async () => {
    // Cache one completed diagram before changing fonts so we prove onDiagramFontChange clears mermaidCache.
    const cachedSrc = 'flowchart TD\n  CachedA --> CachedB'
    workerImpl = async () => okResult('<svg>cached-old-fonts</svg>')
    expect(mod.requestMermaidSvg(cachedSrc)).toBeUndefined()
    await flushMicrotasks()
    expect(mod.getCachedMermaidSvg(cachedSrc)).toMatchObject({ ok: true, svg: '<svg>cached-old-fonts</svg>' })

    const staleRender = deferred<MermaidRenderResult>()
    workerImpl = () => staleRender.promise

    const src = 'flowchart LR\n  A --> B'
    expect(mod.requestMermaidSvg(src)).toBeUndefined()
    await flushMicrotasks()
    expect(workerCalls).toHaveLength(2)

    // Subscribe reactively to `cachedSrc` so we prove `onDiagramFontChange` bumps the version signal.
    const observedCached: Array<MermaidRenderResult | undefined> = []
    let disposeEffect!: () => void
    createRoot((dispose) => {
      disposeEffect = dispose
      createEffect(() => {
        observedCached.push(mod.requestMermaidSvg(cachedSrc))
      })
    })
    try {
      expect(observedCached).toHaveLength(1)
      expect(observedCached[0]).toMatchObject({ ok: true, svg: '<svg>cached-old-fonts</svg>' })

      // Change fonts while `cachedSrc` is cached and `src` is still in flight.
      workerImpl = async () => okResult('<svg>new-fonts</svg>')
      setDiagramFonts('"Inter"', DEFAULT_MONO_FONT_FAMILY)
      expect(mod.getCachedMermaidSvg(cachedSrc)).toBeUndefined()
      await flushMicrotasks()

      // Reactive consumer re-ran from the version bump and re-cached `cachedSrc` under the new font.
      expect(observedCached.length).toBeGreaterThanOrEqual(2)
      expect(observedCached[observedCached.length - 1]).toMatchObject({ ok: true, svg: '<svg>new-fonts</svg>' })
    }
    finally {
      disposeEffect()
    }

    // Because `inFlight` was cleared on font change, `src` dispatches immediately under the new font
    // without waiting for the stale render to settle.
    const callsBeforeSrc = workerCalls.length
    expect(mod.requestMermaidSvg(src)).toBeUndefined()
    await flushMicrotasks()
    expect(workerCalls).toHaveLength(callsBeforeSrc + 1)
    expect(mod.getCachedMermaidSvg(src)).toMatchObject({ ok: true, svg: '<svg>new-fonts</svg>' })

    // Resolving the stale pre-font-change reply afterward must neither cache nor overwrite the new-font entry.
    staleRender.resolve(okResult('<svg>stale-fonts</svg>'))
    await flushMicrotasks()
    expect(mod.getCachedMermaidSvg(src)).toMatchObject({ ok: true, svg: '<svg>new-fonts</svg>' })

    // UI theme switches must leave cached diagram SVGs intact (zero re-render).
    applyTheme({ name: 'nord', mode: 'dark' })
    applyTheme({ name: 'default', mode: 'light' })
    expect(mod.getCachedMermaidSvg(src)).toMatchObject({ ok: true, svg: '<svg>new-fonts</svg>' })
  })

  it('does not dispatch a stale-font worker render when a pending IndexedDB lookup misses after a font change', async () => {
    const idbGate = deferred<unknown>()
    getArtifactImpl = () => idbGate.promise

    const src = 'flowchart LR\n  IDB --> Miss'
    expect(mod.requestMermaidSvg(src)).toBeUndefined()
    expect(workerCalls).toHaveLength(0)

    // Change fonts while the IndexedDB lookup is still pending.
    setDiagramFonts('"Inter"', DEFAULT_MONO_FONT_FAMILY)
    idbGate.resolve(undefined)
    await flushMicrotasks()

    expect(workerCalls).toHaveLength(0)
  })

  it('caches non-retryable errors in memory without IndexedDB and retries worker-internal retryable errors up to 3 times', async () => {
    // Deterministic syntax error caches immediately without re-dispatch and never persists to IndexedDB.
    workerImpl = async () => ({
      ok: false,
      errorCode: 'syntax',
      message: 'Parse error',
      retryable: false,
    })
    const badSrc = 'flowchart\n  -->'
    expect(mod.requestMermaidSvg(badSrc)).toBeUndefined()
    await flushMicrotasks()
    expect(workerCalls).toHaveLength(1)
    expect(mod.requestMermaidSvg(badSrc)).toMatchObject({ ok: false, errorCode: 'syntax', retryable: false })
    expect(workerCalls).toHaveLength(1)
    expect(artifactStore.size).toBe(0)

    // timeout-or-crash (retryable: false) also caches immediately without re-dispatching and skips IndexedDB.
    workerImpl = async () => ({
      ok: false,
      errorCode: 'timeout-or-crash',
      message: 'Diagram render timed out or failed.',
      retryable: false,
    })
    const timeoutSrc = 'flowchart LR\n  T1 --> T2'
    expect(mod.requestMermaidSvg(timeoutSrc)).toBeUndefined()
    await flushMicrotasks()
    expect(mod.requestMermaidSvg(timeoutSrc)).toMatchObject({ ok: false, errorCode: 'timeout-or-crash' })
    expect(workerCalls).toHaveLength(2)
    expect(artifactStore.size).toBe(0)

    // Transient retryable error succeeds on retry 2.
    let attempts = 0
    workerImpl = async () => {
      attempts++
      if (attempts < 2) {
        return {
          ok: false,
          errorCode: 'unknown',
          message: 'Chunk fetch failed',
          retryable: true,
        }
      }
      return okResult('<svg>recovered</svg>')
    }
    const transientSrc = 'flowchart LR\n  R1 --> R2'
    expect(mod.requestMermaidSvg(transientSrc)).toBeUndefined()
    await flushMicrotasks()
    expect(mod.getCachedMermaidSvg(transientSrc)).toBeUndefined()
    expect(mod.requestMermaidSvg(transientSrc)).toBeUndefined()
    await flushMicrotasks()
    expect(mod.getCachedMermaidSvg(transientSrc)).toMatchObject({ ok: true, svg: '<svg>recovered</svg>' })

    // Permanent transient-error loop stops retrying after 3 retries and caches the final error.
    workerImpl = async () => ({
      ok: false,
      errorCode: 'unknown',
      message: 'Still failing',
      retryable: true,
    })
    const alwaysFailSrc = 'flowchart LR\n  F1 --> F2'
    for (let i = 0; i < 4; i++) {
      expect(mod.requestMermaidSvg(alwaysFailSrc)).toBeUndefined()
      await flushMicrotasks()
    }
    expect(mod.getCachedMermaidSvg(alwaysFailSrc)).toMatchObject({
      ok: false,
      errorCode: 'unknown',
      message: 'Still failing',
    })
  })

  it('enforces IndexedDB size limits, misses on corrupted IndexedDB records, handles unavailable store, and evicts LRU entries past maxEntries/maxChars', async () => {
    // Oversized SVG (>256 KB) caches in memory but skips IndexedDB.
    workerImpl = async () => okResult(`<svg>${'x'.repeat(256 * 1024)}</svg>`)
    const bigSvgSrc = 'flowchart LR\n  Big --> Out'
    expect(mod.requestMermaidSvg(bigSvgSrc)).toBeUndefined()
    await flushMicrotasks()
    expect(mod.getCachedMermaidSvg(bigSvgSrc)?.ok).toBe(true)
    expect(artifactStore.size).toBe(0)

    // Corrupted IndexedDB entry falls through to worker render.
    const corruptSrc = 'flowchart LR\n  C1 --> C2'
    workerImpl = async () => okResult('<svg>fresh-after-corrupt</svg>')
    // Seed an invalid object at every namespace by first writing a good one, corrupting it, and resetting memory cache.
    expect(mod.requestMermaidSvg(corruptSrc)).toBeUndefined()
    await flushMicrotasks()
    for (const key of artifactStore.keys())
      artifactStore.set(key, { svg: 123, broken: true })
    mod._resetMermaidCache()
    workerCalls.length = 0
    expect(mod.requestMermaidSvg(corruptSrc)).toBeUndefined()
    await flushMicrotasks()
    expect(workerCalls).toHaveLength(1)
    expect(mod.getCachedMermaidSvg(corruptSrc)).toMatchObject({ ok: true, svg: '<svg>fresh-after-corrupt</svg>' })

    // Unavailable store dispatches directly to worker without throwing.
    storeAvailable = false
    mod._resetMermaidCache()
    workerCalls.length = 0
    expect(mod.requestMermaidSvg('flowchart LR\n  NoIdb --> Ok')).toBeUndefined()
    await flushMicrotasks()
    expect(workerCalls).toHaveLength(1)

    // Oversized source (>50,000 chars) caches in memory but skips IndexedDB even when store is available.
    storeAvailable = true
    artifactStore.clear()
    workerImpl = async () => okResult('<svg>big-source-ok</svg>')
    const hugeSource = `flowchart LR\n  A["${'y'.repeat(50_001)}"]`
    expect(mod.requestMermaidSvg(hugeSource)).toBeUndefined()
    await flushMicrotasks()
    expect(mod.getCachedMermaidSvg(hugeSource)?.ok).toBe(true)
    expect(artifactStore.size).toBe(0)

    // maxEntries = 256 LRU eviction drops the oldest entry once 257 distinct entries are cached.
    mod._resetMermaidCache()
    workerImpl = async src => okResult(`<svg>${src}</svg>`)
    for (let i = 0; i < 257; i++) {
      expect(mod.requestMermaidSvg(`graph-entry-${i}`)).toBeUndefined()
      await flushMicrotasks()
    }
    expect(mod.getCachedMermaidSvg('graph-entry-0')).toBeUndefined()
    expect(mod.getCachedMermaidSvg('graph-entry-256')?.ok).toBe(true)

    // LRU char cap evicts oldest entries when total cached chars exceed MERMAID_CACHE_MAX_CHARS.
    mod._resetMermaidCache()
    const hugeChunk = 'z'.repeat(Math.floor(mod.MERMAID_CACHE_MAX_CHARS / 2) + 1024)
    workerImpl = async src => okResult(`<svg>${src}${hugeChunk}</svg>`)
    expect(mod.requestMermaidSvg('flowchart LR\n  E1 --> X')).toBeUndefined()
    await flushMicrotasks()
    expect(mod.requestMermaidSvg('flowchart LR\n  E2 --> X')).toBeUndefined()
    await flushMicrotasks()
    expect(mod.getCachedMermaidSvg('flowchart LR\n  E1 --> X')).toBeUndefined()
    expect(mod.getCachedMermaidSvg('flowchart LR\n  E2 --> X')?.ok).toBe(true)
  })
})
