import type { Terminal } from '@xterm/xterm'
import { fireEvent } from '@solidjs/testing-library'
import { vi } from 'vitest'

const CELL_WIDTH_PX = 10
const CELL_HEIGHT_PX = 20
/** xterm measures this number of characters in a row. */
const MEASURED_CHARACTERS = 32

/**
 * Gives each cell of a terminal a size of 10 px by 20 px. jsdom has no layout, and xterm gives a mouse event a cell
 * only after it measured a character. Call it before `open`, and restore the mocks after the test.
 */
export function stubXtermCells(): void {
  const measured = (element: HTMLElement) => element.classList.contains('xterm-char-measure-element')
  vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockImplementation(function (this: HTMLElement) {
    return measured(this) ? CELL_WIDTH_PX * MEASURED_CHARACTERS : 0
  })
  vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (this: HTMLElement) {
    return measured(this) ? CELL_HEIGHT_PX : 0
  })
}

/** Mouse events on the first row of an open terminal whose cells `stubXtermCells` measured. */
export function xtermMouse(terminal: Terminal) {
  const screen = terminal.element!.querySelector<HTMLElement>('.xterm-screen')!
  screen.getBoundingClientRect = () => new DOMRect(0, 0, terminal.cols * CELL_WIDTH_PX, terminal.rows * CELL_HEIGHT_PX)
  screen.style.padding = '0px'
  /** An event in the middle of the first row, at the left edge of a column. */
  const at = (column: number, init: MouseEventInit = {}) =>
    ({ clientX: column * CELL_WIDTH_PX, clientY: CELL_HEIGHT_PX / 2, detail: 1, ...init })
  const press = (column: number, init?: MouseEventInit) => fireEvent.mouseDown(terminal.element!, at(column, init))
  const move = (column: number) => fireEvent.mouseMove(document, at(column))
  const release = (column: number, init?: MouseEventInit) => fireEvent.mouseUp(document, at(column, init))
  return {
    press,
    move,
    release,
    /** Selects the columns from `start` up to `end`. */
    drag(start: number, end: number) {
      press(start)
      move(end)
      release(end)
    },
  }
}
