import type { MermaidRenderResult } from '~/lib/mermaidProtocol'
import type { WorkerDemand } from '~/lib/workerDemand'
import { onAccountDataDeleted } from '~/lib/browserStorage'
import {
  _registerDiagramFontResetHookForTests,
  diagramFonts,
  diagramFontsKey,
  diagramFontsStillCurrent,
  onDiagramFontChange,
} from '~/lib/diagramFontStore'
import { createBudgetedLru, lruSet } from '~/lib/mapLru'
import { findMermaidFrontmatterRange, MERMAID_TIMEOUT_OR_CRASH_FAILURE } from '~/lib/mermaidProtocol'
import { renderMermaidInWorker } from '~/lib/mermaidWorkerClient'
import { createPersistedArtifact } from '~/lib/persistedArtifact'
import { fnv1a32Hex } from '~/lib/stringDigest'
import { createCoalescedVersion, createWorkerDemand } from '~/lib/workerDemand'

// ---------------------------------------------------------------------------
// Main-thread Mermaid SVG render cache & IndexedDB warm-start
//
// Coordinates lazy worker dispatch (`mermaidWorkerClient.ts`), in-memory LRU
// caching, in-flight deduplication, Gantt date scoping, font-change
// invalidation (never UI/syntax theme switches), and IndexedDB persistence for
// clean rendered SVGs.
// ---------------------------------------------------------------------------

const CACHE_MAX_ENTRIES = 256
export const MERMAID_CACHE_MAX_CHARS = 8 * 1024 * 1024

const PERSIST_MAX_SOURCE_LENGTH = 50_000
const PERSIST_MAX_SVG_LENGTH = 256 * 1024
const MAX_MERMAID_RENDER_RETRIES = 3

interface PersistedMermaidArtifact {
  svg: string
  w: number
  h: number
  t: string
}

function isPersistedMermaidArtifact(value: unknown): value is PersistedMermaidArtifact {
  if (value === null || typeof value !== 'object' || Array.isArray(value))
    return false
  const rec = value as Record<string, unknown>
  return typeof rec.svg === 'string'
    && rec.svg.length > 0
    && rec.svg.length <= PERSIST_MAX_SVG_LENGTH
    && typeof rec.w === 'number'
    && Number.isFinite(rec.w)
    && rec.w > 0
    && typeof rec.h === 'number'
    && Number.isFinite(rec.h)
    && rec.h > 0
    && typeof rec.t === 'string'
    && rec.t.length > 0
}

const mermaidArtifact = createPersistedArtifact<PersistedMermaidArtifact, MermaidRenderResult>({
  prefix: 'mmd',
  maxSourceLength: PERSIST_MAX_SOURCE_LENGTH,
  namespaceKey: () => fnv1a32Hex(diagramFontsKey(diagramFonts())),
  isValid: isPersistedMermaidArtifact,
  decode: stored => ({
    ok: true,
    svg: stored.svg,
    width: stored.w,
    height: stored.h,
    diagramType: stored.t,
  }),
})

const mermaidCache = createBudgetedLru<string, MermaidRenderResult>({
  maxEntries: CACHE_MAX_ENTRIES,
  maxCost: MERMAID_CACHE_MAX_CHARS,
  cost: (key, result) => key.length + (result.ok ? result.svg.length : result.message.length),
})
const inFlight = new Map<string, WorkerDemand>()
const retryCount = new Map<string, number>()
// Separate font-change invalidation from worker-completion invalidation so
// already-rendered diagrams stay subscribed only to font changes and do not
// re-run `ganttDateContext` whenever an unrelated diagram finishes rendering.
const fontVersion = createCoalescedVersion()
const mermaidVersion = createCoalescedVersion()

function clearRenderState(): void {
  mermaidCache.clear()
  inFlight.clear()
  retryCount.clear()
}

onDiagramFontChange(() => {
  clearRenderState()
  fontVersion.bump()
  mermaidVersion.bump()
})

// The keys hold text of the account.
onAccountDataDeleted(clearRenderState)

_registerDiagramFontResetHookForTests(clearRenderState)

/** Visible for testing: drop all cached Mermaid SVGs and in-flight tracking. */
export function _resetMermaidCache(): void {
  clearRenderState()
}

/**
 * Scan past leading YAML frontmatter, whitespace, `%%{...}%%` directives, and
 * `%%` single-line comments without copying `source`, returning true when the
 * first non-comment token is the `gantt` diagram header.
 */
function hasGanttDiagramHeader(source: string): boolean {
  const fm = findMermaidFrontmatterRange(source)
  let pos = fm
    ? fm.afterEnd
    : 0
  const len = source.length

  while (pos < len) {
    // Skip leading whitespace (including blank lines).
    while (pos < len && /\s/.test(source[pos]!))
      pos++
    if (pos >= len)
      return false

    // Skip `%%{...}%%` directive (including unclosed EOF directive).
    if (source.startsWith('%%{', pos)) {
      const close = source.indexOf('}%%', pos + 3)
      if (close === -1)
        return false
      pos = close + 3
      continue
    }

    // Skip `%%` single-line comment with at least one character after `%%`
    // (matching Pele's `^\s*%%(?!{)[^\n]+\n?` comment stripper).
    if (source.startsWith('%%', pos)) {
      const next = source[pos + 2]
      if (next === undefined || next === '\n' || next === '\r')
        return false
      pos += 3
      while (pos < len && source[pos] !== '\n' && source[pos] !== '\r')
        pos++
      continue
    }

    break
  }

  if (pos + 5 > len)
    return false
  if (source.slice(pos, pos + 5).toLowerCase() !== 'gantt')
    return false
  const boundary = source[pos + 5]
  return boundary === undefined || !/\w/.test(boundary)
}

/**
 * Determine whether `source` is a Gantt chart (after skipping leading YAML
 * frontmatter, `%%{...}%%` directives, and `%%` single-line comments) and
 * derive its deterministic local calendar-day cache suffix and `nowMs`.
 *
 * Non-Gantt diagrams return `{ dayKey: '', nowMs: undefined }` so identical
 * diagrams share cache entries across timestamps.
 */
export function ganttDateContext(source: string, createdAt?: string): { dayKey: string, nowMs: number | undefined } {
  if (!hasGanttDiagramHeader(source))
    return { dayKey: '', nowMs: undefined }

  const parsedMs = createdAt
    ? Date.parse(createdAt)
    : Number.NaN
  const date = Number.isNaN(parsedMs)
    ? new Date()
    : new Date(parsedMs)
  const year = String(date.getFullYear()).padStart(4, '0')
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  const tzOffsetMin = date.getTimezoneOffset()
  const dayStartMs = new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime()
  return {
    dayKey: `${year}-${month}-${day}|${tzOffsetMin}`,
    nowMs: dayStartMs,
  }
}

function cacheKeyFor(source: string, dayKey: string): string {
  return dayKey
    ? `${dayKey}\0${source}`
    : source
}

function cacheMermaidResult(key: string, result: MermaidRenderResult): void {
  mermaidCache.set(key, result)
}

/**
 * Read a cached Mermaid render result synchronously without subscribing to
 * invalidations or dispatching a worker render.
 */
export function getCachedMermaidSvg(source: string, createdAt?: string): MermaidRenderResult | undefined {
  const { dayKey } = ganttDateContext(source, createdAt)
  return mermaidCache.get(cacheKeyFor(source, dayKey))
}

function ensureRender(
  source: string,
  cacheKey: string,
  dayKey: string,
  nowMs: number | undefined,
): WorkerDemand {
  const existing = inFlight.get(cacheKey)
  if (existing !== undefined)
    return existing

  const render = createWorkerDemand()
  inFlight.set(cacheKey, render)

  const dispatchFonts = diagramFonts()
  const dispatchNs = mermaidArtifact.ns(dayKey)

  const complete = (result: MermaidRenderResult): void => {
    if (inFlight.get(cacheKey) !== render)
      return
    inFlight.delete(cacheKey)

    if (!diagramFontsStillCurrent(dispatchFonts))
      return

    if (!result.ok && result.retryable && (retryCount.get(cacheKey) ?? 0) < MAX_MERMAID_RENDER_RETRIES) {
      const next = (retryCount.get(cacheKey) ?? 0) + 1
      lruSet(retryCount, cacheKey, next, CACHE_MAX_ENTRIES)
      mermaidVersion.bump()
      return
    }

    retryCount.delete(cacheKey)
    cacheMermaidResult(cacheKey, result)
    mermaidVersion.bump()
  }

  const persist = (result: MermaidRenderResult): void => {
    if (!result.ok || result.svg.length > PERSIST_MAX_SVG_LENGTH || source.length > PERSIST_MAX_SOURCE_LENGTH)
      return
    if (!diagramFontsStillCurrent(dispatchFonts))
      return
    mermaidArtifact.write(dispatchNs, source, {
      svg: result.svg,
      w: result.width,
      h: result.height,
      t: result.diagramType,
    })
  }

  const dispatchToWorker = (): void => {
    if (inFlight.get(cacheKey) !== render || !diagramFontsStillCurrent(dispatchFonts))
      return
    void new Promise<MermaidRenderResult>(resolve =>
      resolve(renderMermaidInWorker(source, dispatchFonts, nowMs, render.isLow)),
    )
      .then((result) => {
        complete(result)
        persist(result)
      })
      .catch(() => {
        complete(MERMAID_TIMEOUT_OR_CRASH_FAILURE)
      })
  }

  const persisted = mermaidArtifact.read(source, dayKey)
  if (persisted === undefined) {
    dispatchToWorker()
    return render
  }

  void persisted
    .then(
      (hit) => {
        if (hit === undefined)
          dispatchToWorker()
        else
          complete(hit)
      },
      () => dispatchToWorker(),
    )
    .catch(() => {
      complete(MERMAID_TIMEOUT_OR_CRASH_FAILURE)
    })

  return render
}

/**
 * Return the cached Mermaid render result for `source`, or dispatch an async
 * worker render and return `undefined` while it runs. Subscribes reactively
 * to font-stack changes on cache hits and to render completions on misses.
 */
export function requestMermaidSvg(
  source: string,
  opts?: { createdAt?: string | undefined, isLowPriority?: () => boolean },
): MermaidRenderResult | undefined {
  fontVersion.read()

  const { dayKey, nowMs } = ganttDateContext(source, opts?.createdAt)
  const cacheKey = cacheKeyFor(source, dayKey)
  const cached = mermaidCache.get(cacheKey)
  if (cached !== undefined)
    return cached

  mermaidVersion.read()
  const cachedAfterVersion = mermaidCache.get(cacheKey)
  if (cachedAfterVersion !== undefined)
    return cachedAfterVersion

  ensureRender(source, cacheKey, dayKey, nowMs).note(opts?.isLowPriority)
  return undefined
}
