import type { MarkdownRenderContext } from './renderContext'
import type { RenderedMarkdown } from '~/lib/markdownSegments'
import { renderedMarkdownCharLength } from '~/lib/markdownSegments'
import { getCachedMarkdownDocument, requestMarkdownDocument } from '~/lib/renderMarkdown'
import { syntaxThemeGeneration } from '~/lib/syntaxThemeStore'
import { getCachedRenderValueForString, setCachedRenderValueForString } from './messageRenderCache'
import { isDisplayHeld } from './renderContext'

/**
 * The longest rendered document, in characters, that the row cache keeps for one
 * body. A longer render stays only in the shared cache, which limits total chars
 * (see MARKDOWN_CACHE_MAX_CHARS in ~/lib/renderMarkdown).
 */
export const MAX_ROW_CACHED_MARKDOWN_HTML_CHARS = 256 * 1024

/** Store `doc` in the row cache unless it is too large to keep there, and return it. */
function rowCacheMarkdownDocument(
  context: MarkdownRenderContext | undefined,
  text: string,
  doc: RenderedMarkdown,
): RenderedMarkdown {
  if (renderedMarkdownCharLength(doc) > MAX_ROW_CACHED_MARKDOWN_HTML_CHARS)
    return doc
  return setCachedRenderValueForString(context, markdownCacheNamespace(), text, doc)
}

/** Return the per-row cache namespace for the current syntax theme. */
export function markdownCacheNamespace(): string {
  return `markdown-html:${syntaxThemeGeneration()}`
}

/**
 * Return the rendered document of `text` under the current theme from the row
 * cache, or undefined when the row holds none.
 */
export function rowCachedMarkdownDocument(
  text: string,
  context: MarkdownRenderContext | undefined,
): RenderedMarkdown | undefined {
  return getCachedRenderValueForString<RenderedMarkdown>(context, markdownCacheNamespace(), text)
}

/** What a body already holds for its text, for {@link markdownDocumentForContext}. */
export interface MarkdownBodyDocument {
  /** The rendered document that the body shows now for the same text, if any. */
  displayed: RenderedMarkdown | undefined
  /** The row cache's document of the same text under the current theme: {@link rowCachedMarkdownDocument}. */
  rowCached: RenderedMarkdown | undefined
}

/**
 * Return the rendered document that a chat body shows for `text`, or undefined
 * while the worker renders it. The main thread never parses Markdown here (see
 * requestMarkdownDocument).
 */
export function markdownDocumentForContext(
  text: string,
  context: MarkdownRenderContext | undefined,
  { displayed, rowCached }: MarkdownBodyDocument,
): RenderedMarkdown | undefined {
  if (displayed !== undefined && isDisplayHeld(context))
    return displayed
  if (rowCached !== undefined)
    return rowCached
  const shared = getCachedMarkdownDocument(text)
  if (shared !== undefined)
    return rowCacheMarkdownDocument(context, text, shared)
  const requested = requestMarkdownDocument(text, context?.rowOffscreen)
  if (requested !== undefined)
    return rowCacheMarkdownDocument(context, text, requested)
  return displayed
}
