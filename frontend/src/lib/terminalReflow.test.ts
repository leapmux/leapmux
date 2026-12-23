// @vitest-environment jsdom
import type { Terminal } from '@xterm/xterm'
import { afterEach, beforeEach, describe, expect, it, onTestFinished } from 'vitest'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { localStorageClearForTests } from './browserStorage'
import { createTerminalInstance } from './terminal'
import { correctReflow } from './terminalReflow'

describe('correctReflow', () => {
  let matchMedia: ReturnType<typeof stubMatchMedia>

  beforeEach(() => {
    localStorageClearForTests()
    matchMedia = stubMatchMedia()
  })

  afterEach(() => {
    matchMedia.restore()
  })

  async function open(cols: number, rows: number, text: string): Promise<Terminal> {
    const { terminal, dispose } = createTerminalInstance({ cols, rows })
    onTestFinished(dispose)
    await new Promise<void>(resolve => terminal.write(text, resolve))
    return terminal
  }

  const print = (terminal: Terminal, text: string) => new Promise<void>(resolve => terminal.write(text, resolve))

  function charAtCursor({ buffer: { active } }: Terminal): string {
    return active.getLine(active.baseY + active.cursorY)!.getCell(active.cursorX)?.getChars() ?? ''
  }

  function text({ buffer: { active } }: Terminal): string {
    return Array.from({ length: active.length }, (_, i) => active.getLine(i)!)
      .map(line => (line.isWrapped
        ? ''
        : '\n') + line.translateToString(true))
      .join('')
      .trim()
  }

  it('moves the cursor along a line that wraps, and back', async () => {
    const terminal = await open(80, 10, `> ${'x'.repeat(40)}|${'y'.repeat(20)}\x1B[21D`)
    expect(charAtCursor(terminal)).toBe('|')
    for (const cols of [30, 80, 17, 100, 42, 43, 44]) {
      terminal.resize(cols, 10)
      expect(charAtCursor(terminal), `${cols} columns`).toBe('|')
    }
  })

  it('stays in its row when only the lines below it wrap', async () => {
    const terminal = await open(80, 10, `first\r\n|cursor\r\n${'x'.repeat(70)}\r\n${'y'.repeat(70)}\x1B[2;1H`)
    for (const cols of [30, 80]) {
      terminal.resize(cols, 10)
      expect(terminal.buffer.active.cursorY, `${cols} columns`).toBe(1)
      expect(charAtCursor(terminal), `${cols} columns`).toBe('|')
    }
  })

  it('keeps the text below the cursor when the terminal gets narrower', async () => {
    // Both the added rows and the lower height take blank rows from the bottom.
    const hint = 'h'.repeat(75)
    const terminal = await open(80, 24, `${'output '.repeat(10)}\r\n> ${'c'.repeat(57)}|\r\n${hint}\x1B[1A\x1B[60G`)
    const before = text(terminal)
    for (const [cols, rows] of [
      [30, 12],
      [80, 24],
      [30, 24],
      [25, 12],
    ] as const) {
      terminal.resize(cols, rows)
      expect(text(terminal), `${cols}x${rows}`).toBe(before)
      expect(charAtCursor(terminal), `${cols}x${rows}`).toBe('|')
    }
  })

  it('goes on at the end of the line after a character in the last column', async () => {
    const terminal = await open(30, 10, 'x'.repeat(30))
    terminal.resize(80, 10)
    await print(terminal, 'y')
    expect(text(terminal)).toBe(`${'x'.repeat(30)}y`)

    terminal.resize(31, 10)
    terminal.resize(10, 10)
    await print(terminal, 'z')
    expect(text(terminal)).toBe(`${'x'.repeat(30)}yz`)
  })

  it('stays behind the text of a line that does not wrap', async () => {
    const terminal = await open(80, 10, 'command\r\n> ')
    terminal.resize(20, 10)
    await print(terminal, 'k')
    expect(text(terminal)).toBe('command\n> k')
  })

  it('keeps the cursor on its character, and the text before it, through random sizes', async () => {
    // A linear congruential generator, so a failure repeats.
    let seed = 20261223
    const random = (limit: number) => {
      seed = (seed * 1103515245 + 12345) % 2 ** 31
      return Math.floor((seed / 2 ** 31) * limit)
    }
    for (let round = 0; round < 60; round++) {
      const lines = Array.from({ length: 1 + random(12) }, () =>
        Array.from({
          length: random(90),
        }, () => (random(5) === 0
          ? '漢'
          : 'x')).join(''))
      const lineOfCursor = random(lines.length)
      const line = lines[lineOfCursor]!
      const column = random(line.length + 1)
      const before = `${line.slice(0, column)}|`
      // The cursor stops on the character. The lines below it were there before.
      const below = lines.slice(lineOfCursor + 1)
      const terminal = await open(20 + random(80), 40, [
        ...lines.slice(0, lineOfCursor),
        before + line.slice(column),
      ].join('\r\n'))
      await print(terminal, below.map(next => `\r\n${next}`).join(''))
      const { active } = terminal.buffer
      const rowOfMark = Array.from({ length: active.length }, (_, i) => active.getLine(i)!.translateToString(true)).findIndex(row => row.includes('|'))
      const cells = active.getLine(rowOfMark)!
      const columnOfMark = Array.from({ length: terminal.cols }, (_, i) => cells.getCell(i)!.getChars()).indexOf('|')
      if (rowOfMark < active.baseY)
        continue
      await print(terminal, `\x1B[${rowOfMark - active.baseY + 1};${columnOfMark + 1}H`)
      expect(charAtCursor(terminal)).toBe('|')

      // A lower terminal drops rows below the cursor before it moves rows into the scrollback.
      const kept = [
        ...lines.slice(0, lineOfCursor),
        before,
      ].join('\n').trim()
      const sizes = Array.from({ length: 6 }, () => [12 + random(100), 20 + random(30)] as const)
      for (const [cols, rows] of sizes) {
        terminal.resize(cols, rows)
        const at = `round ${round}, sizes ${sizes.join(' ')}, at ${cols}x${rows}`
        expect(text(terminal).slice(0, kept.length), at).toBe(kept)
        const viewport = Array.from({ length: rows }, (_, row) => active.getLine(active.baseY + row)?.translateToString(true) ?? '')
        // The lines below the cursor can push its row out of the viewport.
        if (!viewport.some(row => row.includes('|')))
          break
        expect(charAtCursor(terminal), at).toBe('|')
      }
    }
  })

  it('leaves the alternate screen alone', async () => {
    const terminal = await open(80, 10, `\x1B[?1049h${'x'.repeat(80)}y\x1B[2;1H`)
    terminal.resize(40, 10)
    expect([terminal.buffer.active.cursorX, terminal.buffer.active.cursorY]).toEqual([0, 1])
  })

  it('does nothing when xterm hides its internals', () => {
    expect(() => correctReflow({} as Terminal)).not.toThrow()
  })
})
