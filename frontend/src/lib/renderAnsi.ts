import { stripAnsi, stripUnsupportedAnsiControls } from './ansiControls'
import { ensureHighlightsWasmSync, highlightsStatus, tokenizeLines } from './highlightsEngine'
import { getLoadedSyntaxTheme } from './syntaxThemes'
import { syntaxThemePair } from './syntaxThemeState'
import { mergeLineTokens, toCachedTokens } from './tokenLines'

function plainAnsiFallback(sanitized: string): string {
  return `<pre><code>${escapeHtml(stripAnsi(sanitized))}</code></pre>`
}

/**
 * Render text containing ANSI escape sequences to themed HTML using
 * `@pierre/highlights`.
 *
 * Produces `<pre class="highlights"><code>...</code></pre>` with shared
 * `hl-*` classes carrying dual-theme `--hls-*` custom properties. Falls back
 * to `<pre><code>...</code></pre>` when WASM is not ready or the active theme
 * pair is not loaded synchronously yet.
 */
export function renderAnsi(text: string): string {
  const sanitized = stripUnsupportedAnsiControls(text)
  const ready = highlightsStatus() === 'ready' || ensureHighlightsWasmSync()
  if (!ready)
    return plainAnsiFallback(sanitized)

  const pair = syntaxThemePair()
  const light = getLoadedSyntaxTheme(pair.light)
  const dark = getLoadedSyntaxTheme(pair.dark)
  if (!light || !dark)
    return plainAnsiFallback(sanitized)

  try {
    const rawLines = tokenizeLines(sanitized, 'ansi', { light, dark })
    if (!rawLines)
      return plainAnsiFallback(sanitized)
    const cachedLines = toCachedTokens(mergeLineTokens(rawLines))
    const htmlLines = cachedLines.map(line =>
      line.map((token) => {
        const escaped = escapeHtml(token.content)
        return token.className === undefined
          ? escaped
          : `<span class="${token.className}">${escaped}</span>`
      }).join(''),
    )
    return `<pre class="highlights"><code>${htmlLines.join('\n')}</code></pre>`
  }
  catch {
    return plainAnsiFallback(sanitized)
  }
}

const RE_AMP = /&/g
const RE_LT = /</g
const RE_GT = />/g

export function escapeHtml(s: string): string {
  return s.replace(RE_AMP, '&amp;').replace(RE_LT, '&lt;').replace(RE_GT, '&gt;')
}
