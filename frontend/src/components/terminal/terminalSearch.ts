import type { IDisposable, Terminal } from '@xterm/xterm'
import type { FindMatcherOptions } from '~/lib/search/documentHighlights'
import { buildFindMatcher } from '~/lib/search/documentHighlights'

export interface TerminalBufferMatch {
  /** 0-based line index in `terminal.buffer.active`. */
  readonly line: number
  /** 0-based column index on that line. */
  readonly col: number
  /** Character length of the match. */
  readonly length: number
}

/**
 * Scan `terminal.buffer.active` lines and return every match in buffer order.
 */
export function searchTerminalBuffer(
  terminal: Pick<Terminal, 'buffer'>,
  query: string,
  options: FindMatcherOptions = {},
): TerminalBufferMatch[] {
  const matcher = buildFindMatcher(query, options)
  if (!matcher)
    return []
  const buf = terminal.buffer.active
  const totalLines = buf.length
  const matches: TerminalBufferMatch[] = []

  for (let y = 0; y < totalLines; y++) {
    const line = buf.getLine(y)
    if (!line)
      continue
    const text = line.translateToString(true)
    if (!text)
      continue
    const hits = matcher(text)
    for (const hit of hits) {
      matches.push({
        line: y,
        col: hit.start,
        length: hit.end - hit.start,
      })
    }
  }
  return matches
}

/**
 * Scroll `terminal` to `activeMatch`, select its span, and register xterm
 * decorations for the active match (and nearby matches). Returns a disposer
 * that cleans up all registered decorations.
 */
export function highlightTerminalMatch(
  terminal: Pick<Terminal, 'select' | 'scrollToLine' | 'registerMarker' | 'registerDecoration' | 'buffer'>,
  activeMatch: TerminalBufferMatch | undefined,
  allMatches: readonly TerminalBufferMatch[] = [],
): () => void {
  const disposables: IDisposable[] = []
  if (!activeMatch)
    return () => {}

  terminal.scrollToLine(activeMatch.line)
  terminal.select(activeMatch.col, activeMatch.line, activeMatch.length)

  if (typeof terminal.registerMarker === 'function' && typeof terminal.registerDecoration === 'function') {
    const baseY = terminal.buffer.active.baseY + terminal.buffer.active.cursorY
    const decorate = (m: TerminalBufferMatch, isActive: boolean): void => {
      const marker = terminal.registerMarker(m.line - baseY)
      if (!marker)
        return
      const deco = terminal.registerDecoration({
        marker,
        x: m.col,
        width: Math.max(1, m.length),
        backgroundColor: isActive ? '#e59f24' : '#7a5c1d',
        overviewRulerOptions: {
          color: isActive ? '#e59f24' : '#b8892c',
        },
      })
      if (deco)
        disposables.push(deco)
      disposables.push(marker)
    }

    const capped = allMatches.slice(0, 200)
    for (const m of capped) {
      if (m.line === activeMatch.line && m.col === activeMatch.col)
        continue
      decorate(m, false)
    }
    decorate(activeMatch, true)
  }

  return () => {
    for (const d of disposables) {
      try {
        d.dispose()
      }
      catch {
        // Ignore already-disposed markers/decorations.
      }
    }
  }
}
