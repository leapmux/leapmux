import type { SyntaxThemePair } from './syntaxThemes'
import { ensureHighlightsWasm, highlightsStatus } from './highlightsEngine'
import { createMarkdownProcessor, renderPlainOrSource, renderWithPlainFallback } from './markdownProcessor'
import { collectNewSyntaxStyles } from './syntaxStyleClass'
import { loadSyntaxPair } from './syntaxThemes'
import { createPairKeyedCache, setSyntaxThemePair } from './syntaxThemeState'

// ---------------------------------------------------------------------------
// Markdown render worker
//
// Runs the full remark+rehype+`@pierre/highlights` pipeline off the main
// thread so large code-heavy messages never drop frames. The main thread never
// parses Markdown: the result drops straight into the shared markdown cache
// (see renderMarkdown).
//
// All 190 built-in languages are compiled into the single `@pierre/highlights`
// WASM module, so no per-fence grammar pre-scan or lazy grammar loading is
// required. The async part is the one-time WASM init plus lazy Zed theme loads.
// ---------------------------------------------------------------------------

export interface MarkdownRenderRequest {
  type: 'render'
  id: number
  text: string
  /** The syntax theme pair to render under; see TokenizeRequest for why per-request. */
  syntax: SyntaxThemePair
}

export interface MarkdownRenderResponse {
  type: 'render-result'
  id: number
  html: string
  /**
   * True when this render degraded because WASM fetch or a theme chunk load
   * failed transiently -- NOT when WASM is permanently unavailable (no SIMD or
   * CSP block) or a fence uses an unknown language. The client must not cache a
   * retryable render as permanent; a later re-dispatch may highlight it once
   * the load recovers.
   *
   * Always false when the parser failed and `html` shows the escaped source:
   * every processor shares that parser, so a re-dispatch would fail the same way.
   */
  retryable: boolean
  /**
   * className -> CSS declaration for each shared token-style class this worker
   * has minted SINCE ITS LAST RESPONSE (see collectNewSyntaxStyles). The worker
   * has no document to inject rules into, so the main thread must
   * (ensureSyntaxStyleRules) before the HTML renders, and also when it discards
   * the HTML, because no later response carries these declarations again.
   *
   * A DELTA, not the dictionary of `html`. `html` can use a class that an
   * earlier render of this worker minted, and this omits it. It can also hold a
   * class that `html` does not use, from a render that fell back to plain
   * Markdown after the highlighter minted it. Usually it is empty, because the
   * declarations of a theme saturate after the first few code blocks. A caller
   * that needs the dictionary of `html` builds it on the main thread (see
   * syntaxStylesUsedBy).
   */
  styles: Record<string, string>
}

/**
 * The processor for `pair`, rebuilt when the pair moves.
 *
 * Keyed because `createMarkdownProcessor` closes over the resolved theme pair.
 * See `createPairKeyedCache`, which also explains why this runs at the point
 * of use after async awaits.
 */
const processorFor = createPairKeyedCache<ReturnType<typeof createMarkdownProcessor>>()

/**
 * Render one request and return its reply. Every render failure still answers.
 *
 * It does not adopt the request's pair as this isolate's pair: the message
 * handler below does that first (see there). The unit tests run this function on
 * the main thread through a stand-in Worker, where that step would change the
 * pair of the page.
 */
export async function answerMarkdownRequest(msg: MarkdownRenderRequest): Promise<MarkdownRenderResponse> {
  let html: string
  let retryable = false
  try {
    // Keep WASM init inside the try so an unexpected throw still answers with a
    // plain render instead of stranding the request until the client's budget
    // expires. Pass no cooldown here: `renderMarkdown.ts` caps retries at
    // `MAX_MARKDOWN_RENDER_RETRIES = 3`, so a transient fetch hiccup recovers
    // immediately on the next attempt.
    const ready = await ensureHighlightsWasm()
    if (!ready) {
      const output = renderPlainOrSource(msg.text)
      html = output.html
      // Permanent WASM unavailability (no SIMD or CSP rejection) never recovers,
      // so return `retryable: false` to prevent retry storms. Transient fetch
      // failure (`'failed'`) stays retryable when the body parsed.
      retryable = highlightsStatus() === 'unavailable'
        ? false
        : output.parsed
    }
    else {
      const themes = await loadSyntaxPair(msg.syntax)
      const output = renderWithPlainFallback(
        processorFor(msg.syntax, () => createMarkdownProcessor(themes)),
        msg.text,
      )
      html = output.html
    }
  }
  catch {
    // Theme chunk load or WASM init threw transiently -- the plain processor
    // needs neither, so render plain and mark retryable when the body parsed.
    // A body that shows its source because the parser failed is not retryable:
    // the highlighted processor shares that parser.
    const output = renderPlainOrSource(msg.text)
    html = output.html
    retryable = output.parsed
  }
  return {
    type: 'render-result',
    id: msg.id,
    html,
    retryable,
    styles: collectNewSyntaxStyles(),
  }
}

/**
 * Render one request and post its reply.
 *
 * Adopt the request's pair BEFORE answering so the isolate's theme state
 * matches the request being processed.
 */
async function renderAndReply(msg: MarkdownRenderRequest): Promise<void> {
  setSyntaxThemePair(msg.syntax)
  globalThis.postMessage(await answerMarkdownRequest(msg))
}

/**
 * Settles once the request that arrived last is finished, whether its reply was
 * posted or not. Each request starts only then, so this worker renders one
 * request at a time and answers in arrival order.
 *
 * The client depends on that order. It charges its time budget to the request at
 * the front of its queue (see `createWorkerClient`), so a request must not wait
 * for a theme or WASM load while a later one parses. If it did, the later parse
 * would use up the budget of the earlier request, and the client would fail the
 * earlier request in its place.
 */
let previousReply: Promise<void> = Promise.resolve()

globalThis.onmessage = (e: MessageEvent<MarkdownRenderRequest>): Promise<void> | undefined => {
  const msg = e.data
  if (msg.type !== 'render')
    return undefined
  const reply = previousReply.then(() => renderAndReply(msg))
  // A rejection leaves this request without a reply, but must not stop the
  // requests behind it.
  previousReply = reply.catch((error: unknown) => {
    console.error('[markdownWorker] a render failed before its reply was posted:', error)
  })
  return reply
}
