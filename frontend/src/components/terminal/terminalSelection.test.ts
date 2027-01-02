// @vitest-environment jsdom
import { Terminal } from '@xterm/xterm'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { scrollBufferToTop } from '~/test-support/xtermScroll'
import { terminalLineCount, terminalSelectionRects } from './terminalSelection'

// Ten columns of 8 px and four rows of 20 px, at (100, 50).
const SCREEN = new DOMRect(100, 50, 80, 80)

describe('terminalSelectionRects', () => {
  let terminal: Terminal

  beforeEach(async () => {
    stubMatchMedia()
    const container = document.createElement('div')
    document.body.appendChild(container)
    terminal = new Terminal({ cols: 10, rows: 4, scrollback: 100 })
    terminal.open(container)
    terminal.element!.querySelector<HTMLElement>('.xterm-screen')!.getBoundingClientRect = () => SCREEN
    await new Promise<void>(resolve => terminal.write('first\r\nsecond\r\nabcdefghijklmno', resolve))
  })
  afterEach(() => {
    terminal.dispose()
    document.body.replaceChildren()
  })

  it('gives the selected part of one row', () => {
    terminal.select(1, 0, 3)
    expect(terminal.getSelection()).toBe('irs')
    expect(terminalSelectionRects(terminal)).toEqual([{ left: 108, right: 132, top: 50, bottom: 70 }])
  })

  it('gives one rectangle for each row of a wrapped line', () => {
    terminal.select(8, 2, 5)
    expect(terminal.getSelection()).toBe('ijklm')
    expect(terminalSelectionRects(terminal)).toEqual([
      { left: 164, right: 180, top: 90, bottom: 110 },
      { left: 100, right: 124, top: 110, bottom: 130 },
    ])
  })

  it('reaches the edge for a selection up to the last column', () => {
    terminal.select(7, 2, 3)
    expect(terminal.getSelection()).toBe('hij')
    const rects = terminalSelectionRects(terminal)
    expect(rects[0]).toEqual({ left: 156, right: 180, top: 90, bottom: 110 })
    expect(rects).toHaveLength(1)
  })

  it('gives nothing without a selection, and for rows that are scrolled out of view', async () => {
    expect(terminalSelectionRects(terminal)).toEqual([])
    terminal.select(0, 0, 5)
    await new Promise<void>(resolve => terminal.write('\r\n'.repeat(10), resolve))
    expect(terminal.getSelection()).toBe('first')
    expect(terminalSelectionRects(terminal)).toEqual([])
    scrollBufferToTop(terminal)
    expect(terminalSelectionRects(terminal)).toHaveLength(1)
  })
})

describe('terminalLineCount', () => {
  it.each([['one', 1], ['one\ntwo', 2], ['one\ntwo\n', 2], ['', 1]])('counts %j as %i', (text, count) => {
    expect(terminalLineCount(text)).toBe(count)
  })
})
