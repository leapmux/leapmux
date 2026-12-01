import type { SyntaxThemePair } from './syntaxThemes'
import type { InternedTokenLines } from './tokenCache'
import { resolveBundledLang } from './bundledLanguage'
import { ensureHighlightsWasm, tokenizeLines } from './highlightsEngine'
import { loadSyntaxPair } from './syntaxThemes'
import { setSyntaxThemePair } from './syntaxThemeState'
import { internTokenLines, mergeLineTokens } from './tokenCache'

export interface TokenizeRequest {
  type: 'tokenize'
  id: number
  lang: string
  code: string
  /**
   * The syntax theme pair to tokenize under, carried per REQUEST rather than
   * set by a handshake.
   *
   * A handshake would leave a window in which a request issued under the old
   * theme is answered under the new one, and the client would cache that answer
   * under the new theme's key. Per-request costs two short strings and removes
   * the race entirely.
   */
  syntax: SyntaxThemePair
}

export interface TokenizeResponse {
  type: 'tokenize-result'
  id: number
  /** Interned wire shape; the client expands it back to CachedToken[][]. */
  tokens: InternedTokenLines | null
}

/**
 * Tokenize one request and return its reply. An unknown language, unavailable
 * WASM, a theme load error, or any tokenize error answers null tokens so the
 * client shows plain text.
 *
 * It does not adopt the request's pair as this isolate's pair: the message
 * handler below does that first (see there). The unit tests run this function on
 * the main thread through a stand-in Worker, where that step would change the
 * pair of the page.
 */
export async function answerTokenizeRequest(msg: TokenizeRequest): Promise<TokenizeResponse> {
  // Single null-tokens responder (plain-text fallback), so the unknown-lang and
  // error paths cannot drift in shape.
  const plain: TokenizeResponse = { type: 'tokenize-result', id: msg.id, tokens: null }
  try {
    const lang = resolveBundledLang(msg.lang)
    // Unknown id (or `ansi`, which is rendered on the main thread via
    // `renderAnsi`): respond null so the renderer shows plain text.
    if (!lang)
      return plain
    if (!(await ensureHighlightsWasm()))
      return plain
    const themes = await loadSyntaxPair(msg.syntax)
    const rawLines = tokenizeLines(msg.code, lang, themes, { cssVariablePrefix: '--hls-' })
    if (!rawLines)
      return plain
    // Merge whitespace-only and same-style neighbors before interning to
    // minimize span count on indented lines (see mergeLineTokens).
    const tokens: InternedTokenLines = internTokenLines(mergeLineTokens(rawLines))
    return { type: 'tokenize-result', id: msg.id, tokens }
  }
  catch {
    return plain
  }
}

globalThis.onmessage = async (e: MessageEvent<TokenizeRequest>) => {
  const msg = e.data
  if (msg.type !== 'tokenize')
    return
  // Adopt the request's pair before answering so the isolate's theme state
  // matches the request being processed.
  setSyntaxThemePair(msg.syntax)
  globalThis.postMessage(await answerTokenizeRequest(msg))
}
