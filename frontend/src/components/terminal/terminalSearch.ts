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

interface BufferLineLike {
  readonly length: number
  translateToString: (trimRight?: boolean) => string
  getCell?: (x: number) => { getChars: () => string, getWidth: () => number } | undefined
}

/**
 * Build a UTF-16 character index -> xterm cell column map for a buffer line.
 * Wide CJK/emoji cells occupy 2 columns (with a width-0 continuation cell),
 * while combining marks occupy 1 cell with >1 UTF-16 code units.
 */
function buildUtf16ToCellMap(line: BufferLineLike, textLen: number): number[] | null {
  if (typeof line.getCell !== 'function' || typeof line.length !== 'number')
    return null
  const colAtUtf16 = Array.from<number>({ length: textLen + 1 })
  let strPos = 0
  let lastCol = 0
  for (let col = 0; col < line.length && strPos < textLen; col++) {
    const cell = line.getCell(col)
    if (!cell)
      break
    const width = cell.getWidth()
    if (width === 0)
      continue
    const chars = cell.getChars()
    const step = chars.length > 0 ? chars.length : 1
    for (let k = 0; k < step && strPos < textLen; k++) {
      colAtUtf16[strPos++] = col
    }
    lastCol = col + width
  }
  while (strPos <= textLen) {
    colAtUtf16[strPos++] = lastCol
  }
  return colAtUtf16
}

/**
 * Scan `terminal.buffer.active` lines and return every match in buffer order
 * with xterm cell column coordinates and cell widths.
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
    const line = buf.getLine(y) as BufferLineLike | undefined
    if (!line)
      continue
    const text = line.translateToString(true)
    if (!text)
      continue
    const hits = matcher(text)
    if (hits.length === 0)
      continue
    const colMap = buildUtf16ToCellMap(line, text.length)
    for (const hit of hits) {
      if (colMap) {
        const startCol = colMap[hit.start] ?? hit.start
        const endCol = colMap[hit.end] ?? (startCol + (hit.end - hit.start))
        matches.push({
          line: y,
          col: startCol,
          length: Math.max(1, endCol - startCol),
        })
      }
      else {
        matches.push({
          line: y,
          col: hit.start,
          length: hit.end - hit.start,
        })
      }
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
