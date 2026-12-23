/**
 * Corrects two faults of xterm when a new width rewraps the lines:
 *
 * - It only estimates the new place of the cursor. It moves the cursor by every
 *   row that it adds or removes, also below the cursor, and it does not move the
 *   cursor along its line at all. A shell then draws the next key in the wrong
 *   place, or starts its redraw in the wrong row.
 * - While nothing is in the scrollback, it removes a row at the bottom for each
 *   row that it adds. It takes that row for a blank one, but it can hold text.
 *
 * xterm has no option for this, so the hook wraps the private method that gives a
 * buffer its size. When an xterm upgrade moves the method, the faults are back,
 * and `terminalReflow.test.ts` fails.
 */
import type { Terminal } from '@xterm/xterm'
import { wrapXtermMethod } from './xtermInternals'

interface XtermBufferLine {
  isWrapped: boolean
  getWidth: (column: number) => number
  hasContent: (column: number) => number
}

interface XtermBufferLines {
  length: number
  get: (row: number) => XtermBufferLine | undefined
}

/** The part of xterm's `Buffer` that holds the lines and the cursor. */
interface XtermBuffer {
  /** The column of the cursor. It equals the number of columns after a character in the last one, until the next wraps. */
  x: number
  /** The row of the cursor in the viewport. */
  y: number
  /** The row of the buffer where the viewport starts. */
  ybase: number
  lines: XtermBufferLines
  _cols: number
  /** Whether a new width rewraps the lines. The alternate screen keeps them. */
  _isReflowEnabled: boolean
  resize: (cols: number, rows: number) => void
}

/** A place in a line that does not depend on how the line wraps. */
interface CursorPlace {
  /** The first row of the line. xterm keeps this object when it rewraps the line. */
  line: XtermBufferLine
  /** The number of cells between the start of the line and the cursor. */
  offset: number
}

/** The number of cells of a line in a row that the next row continues. */
function fullRowLength(lines: XtermBufferLines, row: number, cols: number): number {
  // A wide character that does not fit leaves the last cell of the row empty.
  const last = lines.get(row)!
  const isLastCellEmpty = !last.hasContent(cols - 1) && last.getWidth(cols - 1) === 1
  return isLastCellEmpty && lines.get(row + 1)!.getWidth(0) === 2
    ? cols - 1
    : cols
}

function readPlace({ lines, x, y, ybase, _cols: cols }: XtermBuffer): CursorPlace | undefined {
  let row = ybase + y
  let offset = x
  while (row > 0 && lines.get(row)?.isWrapped) {
    row--
    offset += fullRowLength(lines, row, cols)
  }
  const line = lines.get(row)
  return line && { line, offset }
}

function moveToPlace(buffer: XtermBuffer, { line, offset }: CursorPlace, rows: number): void {
  const { lines, ybase, _cols: cols } = buffer
  // The line is near the end, because the cursor is in the viewport.
  let row = lines.length - 1
  while (row >= 0 && lines.get(row) !== line)
    row--
  // The start of a long line can leave the scrollback. Then the estimate of xterm stays.
  if (row < 0)
    return

  let x = offset
  while (lines.get(row + 1)?.isWrapped) {
    const length = fullRowLength(lines, row, cols)
    if (x < length)
      break
    x -= length
    row++
  }
  // Right after a character in the last column, or in the last column when the
  // cursor stood behind the text.
  buffer.x = x > cols
    ? cols - 1
    : x
  buffer.y = Math.min(Math.max(row - ybase, 0), rows - 1)
}

/** Correct the reflow of every xterm terminal. One call is enough for all of them. */
export function correctReflow(terminal: Terminal): void {
  const { _core: core } = terminal as unknown as { _core?: { buffers?: { normal?: XtermBuffer } } }
  wrapXtermMethod(core?.buffers?.normal, 'resize', original => function (this: XtermBuffer, cols, rows) {
    if (!this._isReflowEnabled || cols === this._cols) {
      original.call(this, cols, rows)
      return
    }
    const place = readPlace(this)
    if (this.ybase === 0 && cols < this._cols) {
      // Add enough blank rows at the bottom first. The last call removes the rest of them.
      const { length } = this.lines
      const enough = Math.max(rows, length) + length * Math.ceil(this._cols / cols)
      original.call(this, this._cols, enough)
      original.call(this, cols, enough)
      // The last call keeps the rows above the cursor, so it must know the cursor.
      if (place)
        moveToPlace(this, place, enough)
    }
    original.call(this, cols, rows)
    if (place)
      moveToPlace(this, place, rows)
  })
}
