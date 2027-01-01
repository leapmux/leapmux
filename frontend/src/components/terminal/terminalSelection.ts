import type { Terminal } from '@xterm/xterm'
import type { ToolbarBox } from '~/components/common/selectionToolbarPlacement'

/** One selected row, or the selected part of it, in viewport coordinates. */
export type TerminalSelectionRect = ToolbarBox

/**
 * The selected rows that the terminal shows now. An empty list means that the selection is scrolled out of view.
 *
 * `getSelectionPosition` counts columns and rows from 0, and its end column is exclusive. The typings of xterm
 * say that both count from 1.
 */
export function terminalSelectionRects(terminal: Pick<Terminal, 'getSelectionPosition' | 'buffer' | 'cols' | 'rows' | 'element'>): TerminalSelectionRect[] {
  const range = terminal.getSelectionPosition()
  const screen = terminal.element?.querySelector('.xterm-screen')?.getBoundingClientRect()
  if (!range || !screen || screen.width === 0 || screen.height === 0)
    return []
  const cellWidth = screen.width / terminal.cols
  const cellHeight = screen.height / terminal.rows
  const firstShown = terminal.buffer.active.viewportY
  const rects: TerminalSelectionRect[] = []
  const last = Math.min(range.end.y, firstShown + terminal.rows - 1)
  for (let row = Math.max(range.start.y, firstShown); row <= last; row++) {
    const startColumn = row === range.start.y ? range.start.x : 0
    const endColumn = row === range.end.y ? range.end.x : terminal.cols
    // A selection that ends at the start of a row holds nothing of it.
    if (endColumn <= startColumn)
      continue
    const top = screen.top + (row - firstShown) * cellHeight
    rects.push({
      left: screen.left + startColumn * cellWidth,
      right: screen.left + endColumn * cellWidth,
      top,
      bottom: top + cellHeight,
    })
  }
  return rects
}

/** The number of lines in a selected text, at least 1. */
export function terminalLineCount(text: string): number {
  return text.replace(/\n$/, '').split('\n').length
}
