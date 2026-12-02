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

/** Maximum carousel nesting depth; a carousel fence inside a slide stays a plain code block. */
export const CAROUSEL_MAX_DEPTH = 1

export interface MarkdownMermaidSegment {
  kind: 'mermaid'
  source: string
  sourceHtml: string
  open: boolean
}

export type MarkdownRichSlot = MarkdownMermaidSegment | MarkdownCarouselSegment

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
}

export type MarkdownSegment
  = | MarkdownHtmlSegment
    | MarkdownMermaidSegment
    | MarkdownCarouselSegment

export type RenderedMarkdown
  = | { kind: 'html', html: string }
    | { kind: 'rich', segments: readonly MarkdownSegment[] }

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
  if (segment.kind === 'mermaid')
    return segment.source.length + segment.sourceHtml.length
  let total = 0
  for (const slide of segment.slides) {
    for (const child of slide.segments)
      total += segmentCharLength(child)
  }
  return total
}

/** Total character count (UTF-16 code units) across all strings stored in `doc`. */
export function renderedMarkdownCharLength(doc: RenderedMarkdown): number {
  if (doc.kind === 'html')
    return doc.html.length
  let total = 0
  for (const segment of doc.segments)
    total += segmentCharLength(segment)
  return total
}

function collectSegmentHtml(segment: MarkdownSegment, out: string[]): void {
  if (segment.kind === 'html') {
    if (segment.html)
      out.push(segment.html)
    if (segment.nestedSlots) {
      for (const nested of Object.values(segment.nestedSlots))
        collectSegmentHtml(nested, out)
    }
    return
  }
  if (segment.kind === 'mermaid') {
    if (segment.sourceHtml)
      out.push(segment.sourceHtml)
    return
  }
  for (const slide of segment.slides) {
    for (const child of slide.segments)
      collectSegmentHtml(child, out)
  }
}

/**
 * Collect every HTML fragment inside `doc` (including HTML segments, Mermaid
 * `sourceHtml`, `nestedSlots`, and carousel slides) so Shiki style collection
 * captures every syntax-highlighted class used anywhere in the document.
 */
export function collectRenderedMarkdownHtml(doc: RenderedMarkdown): string[] {
  if (doc.kind === 'html') {
    return doc.html
      ? [doc.html]
      : []
  }
  const out: string[] = []
  for (const segment of doc.segments)
    collectSegmentHtml(segment, out)
  return out
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

interface ValidationState {
  chars: number
  maxChars: number
}

function isValidMermaidSegment(value: unknown, state: ValidationState): value is MarkdownMermaidSegment {
  if (!isPlainRecord(value) || value.kind !== 'mermaid')
    return false
  if (typeof value.source !== 'string' || typeof value.sourceHtml !== 'string' || typeof value.open !== 'boolean')
    return false
  state.chars += value.source.length + value.sourceHtml.length
  return state.chars <= state.maxChars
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
  if (value.kind === 'html')
    return typeof value.html === 'string' && value.html.length <= maxChars
  if (value.kind === 'rich') {
    if (!Array.isArray(value.segments))
      return false
    const state: ValidationState = { chars: 0, maxChars }
    for (const segment of value.segments) {
      if (!isValidSegment(segment, 0, state))
        return false
    }
    return true
  }
  return false
}
