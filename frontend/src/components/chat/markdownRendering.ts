import type { MarkdownRenderContext } from './renderContext'
import type { MarkdownRenderOptions } from '~/lib/markdownProcessor'
import type { RenderedMarkdown } from '~/lib/markdownSegments'
import { renderedMarkdownCharLength } from '~/lib/markdownSegments'
import { getCachedMarkdownDocument, requestMarkdownDocument } from '~/lib/renderMarkdown'
import { syntaxThemeGeneration } from '~/lib/syntaxThemeStore'
import { getCachedRenderValueForString, setCachedRenderValueForString } from './messageRenderCache'
import { isDisplayHeld } from './renderContext'

/**
 * The longest rendered document, in characters, that the row cache keeps for one
 * body. A longer render stays only in the shared cache, which limits the
 * characters that it holds in total (see MARKDOWN_CACHE_MAX_CHARS in
 * ~/lib/renderMarkdown). The row cache keeps a row's entries for as long as the
 * row stays among the recent ones, so a large render there would outlive the
 * shared cache's eviction and defeat that limit. A remount of such a body after
 * an eviction renders it again. The limit matches the largest HTML that the
 * parsed-fragment cache keeps.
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
  return setCachedRenderValueForString(
    context,
    markdownCacheNamespace(context),
    text,
    doc,
  )
}

/** Return the per-row cache namespace for the current syntax theme. */
export function markdownCacheNamespace(options?: MarkdownRenderOptions): string {
  return `markdown-html:${syntaxThemeGeneration()}${options?.artifactBlocks ? '-reviewable' : ''}${options?.sourceLines ? '-source-lines' : ''}`
}

/**
 * Return the rendered document of `text` under the current theme from the row
 * cache, or undefined when the row holds none.
 *
 * The lookup hashes the whole text (see stringCacheKey), so a body reads it in a
 * memo of its own. That memo re-runs only when the text, the theme or the row
 * changes. The memo that calls {@link markdownDocumentForContext} re-runs at each
 * completion of ANY body while this body waits for the worker, and a lookup there
 * hashed the text again at each one.
 */
export function rowCachedMarkdownDocument(
  text: string,
  context: MarkdownRenderContext | undefined,
): RenderedMarkdown | undefined {
  return getCachedRenderValueForString<RenderedMarkdown>(
    context,
    markdownCacheNamespace(context),
    text,
  )
}

/** What a body already holds for its text, for {@link markdownDocumentForContext}. */
export interface MarkdownBodyDocument {
  /** The rendered document that the body shows now for the exact same text, if any. */
  displayed: RenderedMarkdown | undefined
  /**
   * Optional previous document kept on screen while the worker renders
   * replacement text (streaming prefix extensions or in-place artifact
   * revision switches), so mounted blocks stay visible instead of flashing a
   * skeleton. Never held by `isDisplayHeld` and paired with
   * `useReplacingReadiness` in `MarkdownText`.
   */
  replacingFallback?: RenderedMarkdown | undefined
  /** The row cache's document of the same text under the current theme: {@link rowCachedMarkdownDocument}. */
  rowCached: RenderedMarkdown | undefined
}

/**
 * Return the rendered document that a chat body shows for `text`, or undefined
 * while the worker renders it. The main thread never parses Markdown here (see
 * requestMarkdownDocument).
 *
 * The body keeps the document that it displays for the same text in two cases:
 * - While the reader selects text or the view scrolls, so the DOM under the
 *   selection or the scroll anchor does not change.
 * - While a theme change renders the new document, so the body keeps its old
 *   colours instead of disappearing. A theme changes colours only, never geometry.
 *
 * When a caller supplies `replacingFallback` (for streaming prefix extensions
 * or in-place artifact revision switches), the worker render still dispatches
 * even when display is held, returning the previous document until the new
 * render lands so mounted blocks survive without losing readiness tracking.
 *
 * A body that shows nothing yet dispatches its render in every case, the hidden
 * premeasure pass included: premeasure is where a row completes its Markdown, and
 * the row stays hidden until it has.
 */
export function markdownDocumentForContext(
  text: string,
  context: MarkdownRenderContext | undefined,
  { displayed, replacingFallback, rowCached }: MarkdownBodyDocument,
): RenderedMarkdown | undefined {
  if (displayed !== undefined && isDisplayHeld(context))
    return displayed
  if (rowCached !== undefined)
    return rowCached
  const shared = getCachedMarkdownDocument(text, context)
  if (shared !== undefined)
    return rowCacheMarkdownDocument(context, text, shared)
  const requested = requestMarkdownDocument(text, context?.rowOffscreen, context)
  if (requested !== undefined)
    return rowCacheMarkdownDocument(context, text, requested)
  return displayed ?? replacingFallback
}
