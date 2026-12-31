import type { Terminal } from '@xterm/xterm'
import { describe, expect, it, vi } from 'vitest'
import { highlightTerminalMatch, searchTerminalBuffer } from './terminalSearch'

function makeFakeTerminal(lines: string[]) {
  const scrollToLine = vi.fn()
  const select = vi.fn()
  const disposed: string[] = []
  const registerMarker = vi.fn((offset: number) => ({
    line: offset,
    dispose: () => { disposed.push('marker') },
  }))
  const registerDecoration = vi.fn(() => ({
    dispose: () => { disposed.push('deco') },
  }))
  const terminal = {
    buffer: {
      active: {
        length: lines.length,
        baseY: 0,
        cursorY: 0,
        getLine: (y: number) => (lines[y] !== undefined
          ? { translateToString: () => lines[y]! }
          : undefined),
      },
    },
    scrollToLine,
    select,
    registerMarker,
    registerDecoration,
  } as unknown as Terminal
  return { terminal, scrollToLine, select, registerMarker, registerDecoration, disposed }
}

describe('terminalSearch', () => {
  it('finds case-insensitive, case-sensitive, whole-word, and regex matches across scrollback lines', () => {
    const { terminal } = makeFakeTerminal([
      'Starting worker retry loop',
      'RETRY_COUNT=3 retrying',
      'Connection established',
    ])

    const insensitive = searchTerminalBuffer(terminal, 'retry')
    expect(insensitive).toEqual([
      { line: 0, col: 16, length: 5 },
      { line: 1, col: 0, length: 5 },
      { line: 1, col: 14, length: 5 },
    ])

    const sensitive = searchTerminalBuffer(terminal, 'RETRY', { caseSensitive: true })
    expect(sensitive).toEqual([{ line: 1, col: 0, length: 5 }])

    const whole = searchTerminalBuffer(terminal, 'retry', { wholeWord: true })
    expect(whole).toEqual([{ line: 0, col: 16, length: 5 }])

    const regex = searchTerminalBuffer(terminal, 'RETRY_[A-Z]+=[0-9]+', { regex: true })
    expect(regex).toEqual([{ line: 1, col: 0, length: 13 }])
  })

  it('scrolls, selects, registers decorations, and disposes cleanly', () => {
    const { terminal, scrollToLine, select, registerDecoration, disposed } = makeFakeTerminal([
      'first error',
      'second error',
    ])
    const matches = searchTerminalBuffer(terminal, 'error')
    expect(matches).toHaveLength(2)

    const cleanup = highlightTerminalMatch(terminal, matches[1], matches)
    expect(scrollToLine).toHaveBeenCalledWith(1)
    expect(select).toHaveBeenCalledWith(7, 1, 5)
    expect(registerDecoration).toHaveBeenCalledTimes(2)

    cleanup()
    expect(disposed.filter(d => d === 'deco')).toHaveLength(2)
  })

  it('handles empty queries, invalid regex, and zero-length regex safely without looping', () => {
    const { terminal } = makeFakeTerminal(['hello world'])
    expect(searchTerminalBuffer(terminal, '')).toEqual([])
    expect(searchTerminalBuffer(terminal, '[unclosed', { regex: true })).toEqual([])
    expect(searchTerminalBuffer(terminal, '^', { regex: true })).toEqual([])
  })
})
