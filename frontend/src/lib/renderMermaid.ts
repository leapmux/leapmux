import type { DiagramFontStacks } from '~/lib/diagramFontStore'
import type { MermaidRenderResult } from '~/lib/mermaidProtocol'
import type { WorkerDemand } from '~/lib/workerDemand'
import { diagramFonts, onDiagramFontChange } from '~/lib/diagramFontStore'
import { capMapInsertionOrder, lruGet, lruSet } from '~/lib/mapLru'
import { MERMAID_RENDER_VERSION } from '~/lib/mermaidProtocol'
import { renderMermaidInWorker } from '~/lib/mermaidWorkerClient'
import { createPersistedArtifact } from '~/lib/persistedArtifact'
import { afterLineIndent } from '~/lib/regexp'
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

const DIRECTIVE_STRIP_RE = /%%\{[\s\S]*?(?:\}%%|$)/g
const SINGLE_LINE_COMMENT_RE = afterLineIndent(/%%(?!\{)[^\n]+\n?/g)
const GANTT_HEADER_RE = /^\s*gantt\b/i

function fontKey(fonts: DiagramFontStacks): string {
  return `${fonts.sans}\0${fonts.mono}`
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
  namespaceKey: () => `${MERMAID_RENDER_VERSION}|${fnv1a32Hex(fontKey(diagramFonts()))}`,
  isValid: isPersistedMermaidArtifact,
  decode: stored => ({
    ok: true,
    svg: stored.svg,
    width: stored.w,
    height: stored.h,
    diagramType: stored.t,
  }),
})

const mermaidCache = new Map<string, MermaidRenderResult>()
const inFlight = new Map<string, WorkerDemand>()
const retryCount = new Map<string, number>()
const mermaidVersion = createCoalescedVersion()

function clearRenderState(): void {
  mermaidCache.clear()
  inFlight.clear()
  retryCount.clear()
}

onDiagramFontChange(() => {
  clearRenderState()
  mermaidVersion.bump()
})

/** Visible for testing: drop all cached Mermaid SVGs and in-flight tracking. */
export function _resetMermaidCache(): void {
  clearRenderState()
}

/** Strip leading YAML frontmatter (`---` ... `---`, including uniformly indented markers). */
function stripLeadingFrontmatter(source: string): string {
  let indentEnd = 0
  while (indentEnd < source.length && (source[indentEnd] === ' ' || source[indentEnd] === '\t'))
    indentEnd++
  const indent = source.slice(0, indentEnd)
  if (!source.startsWith('---', indentEnd))
    return source
  let pos = indentEnd + 3
  while (pos < source.length && (source[pos] === ' ' || source[pos] === '\t'))
    pos++
  if (source[pos] === '\r' && source[pos + 1] === '\n')
    pos += 2
  else if (source[pos] === '\n' || source[pos] === '\r')
    pos += 1
  else
    return source

  const closeMarker = `${indent}---`
  let lineStart = pos
  while (lineStart <= source.length) {
    let lineEnd = lineStart
    while (lineEnd < source.length && source[lineEnd] !== '\n' && source[lineEnd] !== '\r')
      lineEnd++
    const line = source.slice(lineStart, lineEnd)
    if (line.startsWith(closeMarker) && /^[ \t]*$/.test(line.slice(closeMarker.length))) {
      let after = lineEnd
      if (source[after] === '\r' && source[after + 1] === '\n')
        after += 2
      else if (after < source.length)
        after += 1
      return source.slice(after)
    }
    if (lineEnd >= source.length)
      break
    lineStart = source[lineEnd] === '\r' && source[lineEnd + 1] === '\n'
      ? lineEnd + 2
      : lineEnd + 1
  }
  return source
}

/**
 * Determine whether `source` is a Gantt chart (after stripping leading YAML
 * frontmatter, `%%{...}%%` directives, and `%%` single-line comments) and
 * derive its deterministic local calendar-day cache suffix and `nowMs`.
 *
 * Non-Gantt diagrams return `{ dayKey: '', nowMs: undefined }` so identical
 * diagrams share cache entries across timestamps.
 */
export function ganttDateContext(source: string, createdAt?: string): { dayKey: string, nowMs: number | undefined } {
  const withoutHeader = stripLeadingFrontmatter(source)
    .replace(DIRECTIVE_STRIP_RE, '')
    .replace(SINGLE_LINE_COMMENT_RE, '')
  if (!GANTT_HEADER_RE.test(withoutHeader))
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

function entryCharLength(key: string, result: MermaidRenderResult): number {
  return key.length + (result.ok ? result.svg.length : result.message.length)
}

function mermaidCacheChars(): number {
  let chars = 0
  for (const [key, value] of mermaidCache)
    chars += entryCharLength(key, value)
  return chars
}

function cacheMermaidResult(key: string, result: MermaidRenderResult): void {
  lruSet(mermaidCache, key, result, CACHE_MAX_ENTRIES)
  let chars = mermaidCacheChars()
  for (const [cachedKey, cachedVal] of mermaidCache) {
    if (chars <= MERMAID_CACHE_MAX_CHARS || cachedKey === key)
      break
    mermaidCache.delete(cachedKey)
    chars -= entryCharLength(cachedKey, cachedVal)
  }
}

/**
 * Read a cached Mermaid render result synchronously without subscribing to
 * invalidations or dispatching a worker render.
 */
export function getCachedMermaidSvg(source: string, createdAt?: string): MermaidRenderResult | undefined {
  const { dayKey } = ganttDateContext(source, createdAt)
  return lruGet(mermaidCache, cacheKeyFor(source, dayKey))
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
  const dispatchFontKey = fontKey(dispatchFonts)
  const dispatchNs = mermaidArtifact.ns(dayKey)

  const complete = (result: MermaidRenderResult): void => {
    if (inFlight.get(cacheKey) !== render)
      return
    inFlight.delete(cacheKey)

    if (fontKey(diagramFonts()) !== dispatchFontKey)
      return

    if (!result.ok && result.retryable && (retryCount.get(cacheKey) ?? 0) < MAX_MERMAID_RENDER_RETRIES) {
      const next = (retryCount.get(cacheKey) ?? 0) + 1
      retryCount.delete(cacheKey)
      retryCount.set(cacheKey, next)
      capMapInsertionOrder(retryCount, CACHE_MAX_ENTRIES)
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
    if (fontKey(diagramFonts()) !== dispatchFontKey)
      return
    mermaidArtifact.write(dispatchNs, source, {
      svg: result.svg,
      w: result.width,
      h: result.height,
      t: result.diagramType,
    })
  }

  const dispatchToWorker = (): void => {
    void new Promise<MermaidRenderResult>(resolve =>
      resolve(renderMermaidInWorker(source, dispatchFonts, nowMs, render.isLow)),
    )
      .then((result) => {
        complete(result)
        persist(result)
      })
      .catch(() => {
        complete({
          ok: false,
          errorCode: 'timeout-or-crash',
          message: 'Diagram render timed out or failed.',
          retryable: false,
        })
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
      complete({
        ok: false,
        errorCode: 'timeout-or-crash',
        message: 'Diagram render timed out or failed.',
        retryable: false,
      })
    })

  return render
}

/**
 * Return the cached Mermaid render result for `source`, or dispatch an async
 * worker render and return `undefined` while it runs. Subscribes reactively
 * to render completions and font-stack changes.
 */
export function requestMermaidSvg(
  source: string,
  opts?: { createdAt?: string | undefined, isLowPriority?: () => boolean },
): MermaidRenderResult | undefined {
  mermaidVersion.read()

  const { dayKey, nowMs } = ganttDateContext(source, opts?.createdAt)
  const cacheKey = cacheKeyFor(source, dayKey)
  const cached = lruGet(mermaidCache, cacheKey)
  if (cached !== undefined)
    return cached

  ensureRender(source, cacheKey, dayKey, nowMs).note(opts?.isLowPriority)
  return undefined
}
