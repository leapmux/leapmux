// Shared typed representation of rendered Markdown documents.
//
// Plain Markdown bodies (the fast path) use `{ kind: 'html', html }` with zero
// extra structure. Bodies containing `mermaid` or `carousel` fences use
// `{ kind: 'rich', segments }` so top-level rich blocks remain mounted across
// streaming updates while nested blocks inside `<li>` / `<blockquote>` mount
// via keyed `nestedSlots` placeholders.
//
// Kept as a zero-dependency leaf module safe for both the main thread and
// `markdownWorker.ts`.

/** Attribute marking a worker-emitted nested rich-block portal placeholder `<div>`. */
export const RICH_SLOT_ATTRIBUTE = 'data-md-rich-slot'

/** Attribute stamping a document-scoped 0-based index onto worker-emitted `<details>` elements. */
export const MARKDOWN_DETAILS_ATTRIBUTE = 'data-md-details'

/** Maximum carousel nesting depth; a carousel fence inside a slide stays a plain code block. */
export const CAROUSEL_MAX_DEPTH = 1

/** The saved source in one normalized assistant Markdown segment. */
export interface MarkdownArtifactCandidate {
  kind: 'mermaid' | 'carousel' | 'table' | 'csv' | 'tsv'
  startByte: number
  endByte: number
  source: string
  markdownPreview?: string
}

export interface MarkdownTableSegment {
  kind: 'table'
  sourceHtml: string
  artifact: MarkdownArtifactCandidate
  lineStart?: number
  lineEnd?: number
}

export interface MarkdownMermaidSegment {
  kind: 'mermaid'
  source: string
  sourceHtml: string
  open: boolean
  artifact?: MarkdownArtifactCandidate
  lineStart?: number
  lineEnd?: number
}

export type MarkdownRichSlot = MarkdownMermaidSegment | MarkdownCarouselSegment | MarkdownTableSegment

export interface MarkdownHtmlSegment<TSlot extends MarkdownRichSlot = MarkdownRichSlot> {
  kind: 'html'
  html: string
  /** Present only when a mermaid/carousel block sits inside a non-root container (e.g. listItem, blockquote). */
  nestedSlots?: Readonly<Record<string, TSlot>>
}

/** Segments permitted inside a carousel slide (nested carousels are excluded at compile time). */
export type MarkdownSlideSegment
  = | MarkdownHtmlSegment<MarkdownMermaidSegment>
    | MarkdownMermaidSegment

export interface MarkdownCarouselSlide {
  segments: readonly MarkdownSlideSegment[]
}

export interface MarkdownCarouselSegment {
  kind: 'carousel'
  slides: readonly MarkdownCarouselSlide[]
  open: boolean
  artifact?: MarkdownArtifactCandidate
  lineStart?: number
  lineEnd?: number
}

export type MarkdownSegment
  = | MarkdownHtmlSegment
    | MarkdownMermaidSegment
    | MarkdownCarouselSegment
    | MarkdownTableSegment

export type RenderedMarkdown
  = | { kind: 'html', html: string, anchors?: Readonly<Record<string, number>> }
    | { kind: 'rich', segments: readonly MarkdownSegment[], anchors?: Readonly<Record<string, number>> }

function visitSegments(segments: readonly MarkdownSegment[], visit: (segment: MarkdownSegment) => void): void {
  function walk(segment: MarkdownSegment) {
    visit(segment)
    if (segment.kind === 'html' && segment.nestedSlots) {
      Object.values(segment.nestedSlots).forEach(walk)
    }
    else if (segment.kind === 'carousel') {
      for (const slide of segment.slides)
        slide.segments.forEach(walk)
    }
  }
  segments.forEach(walk)
}

/** The source order that Image tabs use, including nested blocks and offscreen slides. */
export function mermaidDiagrams(segments: readonly MarkdownSegment[]): MarkdownMermaidSegment[] {
  const diagrams: MarkdownMermaidSegment[] = []
  visitSegments(segments, (segment) => {
    if (segment.kind === 'mermaid')
      diagrams.push(segment)
  })
  return diagrams
}

const FORBIDDEN_SLOT_KEYS = new Set(['__proto__', 'constructor', 'prototype'])

/** Wrap a plain flat HTML string into the fast-path `RenderedMarkdown` union variant. */
export function plainRenderedMarkdown(html: string): RenderedMarkdown {
  return { kind: 'html', html }
}

function segmentCharLength(segment: MarkdownSegment): number {
  if (segment.kind === 'html') {
    let total = segment.html.length
    if (segment.nestedSlots) {
      for (const [key, nested] of Object.entries(segment.nestedSlots))
        total += key.length + segmentCharLength(nested)
    }
    return total
  }
  const artifactLength = (segment.artifact?.source.length ?? 0) + (segment.artifact?.markdownPreview?.length ?? 0)
  if (segment.kind === 'table')
    return segment.sourceHtml.length + artifactLength
  if (segment.kind === 'mermaid')
    return segment.source.length + segment.sourceHtml.length + artifactLength
  let total = artifactLength
  for (const slide of segment.slides) {
    for (const child of slide.segments)
      total += segmentCharLength(child)
  }
  return total
}

function anchorsCharLength(anchors: Readonly<Record<string, number>> | undefined): number {
  if (!anchors)
    return 0
  let total = 0
  for (const key of Object.keys(anchors))
    total += key.length
  return total
}

/** Total character count (UTF-16 code units) across all strings stored in `doc`. */
export function renderedMarkdownCharLength(doc: RenderedMarkdown): number {
  const anchorChars = anchorsCharLength(doc.anchors)
  if (doc.kind === 'html')
    return doc.html.length + anchorChars
  let total = anchorChars
  for (const segment of doc.segments)
    total += segmentCharLength(segment)
  return total
}

/**
 * Collect every HTML fragment inside `doc` (including HTML segments, Mermaid
 * `sourceHtml`, `nestedSlots`, and carousel slides) so syntax-highlight style
 * collection captures every token class used anywhere in the document.
 */
export function collectRenderedMarkdownHtml(doc: RenderedMarkdown): string[] {
  if (doc.kind === 'html') {
    return doc.html
      ? [doc.html]
      : []
  }
  const out: string[] = []
  visitSegments(doc.segments, (segment) => {
    if (segment.kind === 'carousel')
      return
    const html = segment.kind === 'html' ? segment.html : segment.sourceHtml
    if (html)
      out.push(html)
  })
  return out
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

interface ValidationState {
  chars: number
  maxChars: number
}

function isValidCandidate(value: unknown, state: ValidationState): value is MarkdownArtifactCandidate {
  if (!isPlainRecord(value) || typeof value.kind !== 'string'
    || ![
      'mermaid',
      'carousel',
      'table',
      'csv',
      'tsv',
    ].includes(value.kind)
    || (value.markdownPreview !== undefined && typeof value.markdownPreview !== 'string')
    || typeof value.source !== 'string' || typeof value.startByte !== 'number' || typeof value.endByte !== 'number'
    || !Number.isSafeInteger(value.startByte) || !Number.isSafeInteger(value.endByte)
    || value.startByte < 0 || value.endByte <= value.startByte) {
    return false
  }
  state.chars += value.source.length + (typeof value.markdownPreview === 'string'
    ? value.markdownPreview.length
    : 0)
  return state.chars <= state.maxChars
}

function isValidOptionalLineRange(value: Record<string, unknown>): boolean {
  if (value.lineStart === undefined && value.lineEnd === undefined)
    return true
  return typeof value.lineStart === 'number'
    && typeof value.lineEnd === 'number'
    && Number.isSafeInteger(value.lineStart)
    && Number.isSafeInteger(value.lineEnd)
    && value.lineStart >= 1
    && value.lineEnd >= value.lineStart
}

function isValidOptionalAnchors(value: unknown, state: ValidationState): boolean {
  if (value === undefined)
    return true
  if (!isPlainRecord(value))
    return false
  for (const [key, line] of Object.entries(value)) {
    if (key === '__proto__')
      return false
    if (typeof line !== 'number' || !Number.isSafeInteger(line) || line < 1)
      return false
    state.chars += key.length
    if (state.chars > state.maxChars)
      return false
  }
  return true
}

function isValidTableSegment(value: unknown, state: ValidationState): value is MarkdownTableSegment {
  if (!isPlainRecord(value) || value.kind !== 'table' || typeof value.sourceHtml !== 'string')
    return false
  if (!isValidOptionalLineRange(value))
    return false
  state.chars += value.sourceHtml.length
  return isValidCandidate(value.artifact, state)
}

function isValidMermaidSegment(value: unknown, state: ValidationState): value is MarkdownMermaidSegment {
  if (!isPlainRecord(value) || value.kind !== 'mermaid')
    return false
  if (typeof value.source !== 'string' || typeof value.sourceHtml !== 'string' || typeof value.open !== 'boolean')
    return false
  if (!isValidOptionalLineRange(value))
    return false
  state.chars += value.source.length + value.sourceHtml.length
  return state.chars <= state.maxChars && (value.artifact === undefined || isValidCandidate(value.artifact, state))
}

function isValidCarouselSegment(
  value: unknown,
  carouselDepth: number,
  state: ValidationState,
): value is MarkdownCarouselSegment {
  if (!isPlainRecord(value) || value.kind !== 'carousel')
    return false
  if (carouselDepth >= CAROUSEL_MAX_DEPTH)
    return false
  if (typeof value.open !== 'boolean' || !Array.isArray(value.slides))
    return false
  if (!isValidOptionalLineRange(value))
    return false
  if (value.artifact !== undefined && !isValidCandidate(value.artifact, state))
    return false
  for (const slide of value.slides) {
    if (!isPlainRecord(slide) || !Array.isArray(slide.segments))
      return false
    for (const child of slide.segments) {
      if (!isValidSegment(child, carouselDepth + 1, state))
        return false
    }
  }
  return true
}

function isValidHtmlSegment(
  value: unknown,
  carouselDepth: number,
  state: ValidationState,
): value is MarkdownHtmlSegment {
  if (!isPlainRecord(value) || value.kind !== 'html')
    return false
  if (typeof value.html !== 'string')
    return false
  state.chars += value.html.length
  if (state.chars > state.maxChars)
    return false
  if (value.nestedSlots !== undefined) {
    if (!isPlainRecord(value.nestedSlots))
      return false
    for (const [key, nested] of Object.entries(value.nestedSlots)) {
      if (FORBIDDEN_SLOT_KEYS.has(key))
        return false
      state.chars += key.length
      if (state.chars > state.maxChars)
        return false
      if (!isPlainRecord(nested))
        return false
      if (nested.kind === 'mermaid') {
        if (!isValidMermaidSegment(nested, state))
          return false
      }
      else if (nested.kind === 'carousel') {
        if (!isValidCarouselSegment(nested, carouselDepth, state))
          return false
      }
      else if (nested.kind === 'table' && carouselDepth === 0) {
        if (!isValidTableSegment(nested, state))
          return false
      }
      else {
        return false
      }
    }
  }
  return true
}

function isValidSegment(
  value: unknown,
  carouselDepth: number,
  state: ValidationState,
): value is MarkdownSegment {
  if (!isPlainRecord(value))
    return false
  if (value.kind === 'html')
    return isValidHtmlSegment(value, carouselDepth, state)
  if (value.kind === 'mermaid')
    return isValidMermaidSegment(value, state)
  if (value.kind === 'carousel')
    return isValidCarouselSegment(value, carouselDepth, state)
  if (value.kind === 'table')
    return carouselDepth === 0 && isValidTableSegment(value, state)
  return false
}

/**
 * Runtime validator for persisted `RenderedMarkdown` values read from IndexedDB.
 * Enforces discriminated tags, carousel nesting depth `<= 1`, and total char
 * length `<= maxChars`.
 */
export function isValidRenderedMarkdown(value: unknown, maxChars: number): value is RenderedMarkdown {
  if (!isPlainRecord(value) || maxChars < 0)
    return false
  if (value.kind === 'html') {
    if (typeof value.html !== 'string' || value.html.length > maxChars)
      return false
    const state: ValidationState = { chars: value.html.length, maxChars }
    return isValidOptionalAnchors(value.anchors, state)
  }
  if (value.kind === 'rich') {
    if (!Array.isArray(value.segments))
      return false
    const state: ValidationState = { chars: 0, maxChars }
    for (const segment of value.segments) {
      if (!isValidSegment(segment, 0, state))
        return false
    }
    return isValidOptionalAnchors(value.anchors, state)
  }
  return false
}
