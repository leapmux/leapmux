// @vitest-environment jsdom
import type { SendSize } from './terminalResizer'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { localStorageClearForTests } from './browserStorage'
import { createTerminalInstance } from './terminal'
import { createTerminalResizer } from './terminalResizer'

const bytes = (text: string) => new TextEncoder().encode(text)

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('createTerminalResizer', () => {
  /** A resizer with a log of each size that is sent, each size that xterm takes, and each write. */
  function setup(screen: 'normal' | 'alternate' = 'normal') {
    const log: string[] = []
    const confirms: Array<() => void> = []
    const resizer = createTerminalResizer({
      buffer: {
        active: { type: screen },
      },
      resize: (cols: number) => log.push(`take ${cols}`),
      write: (data: Uint8Array, onParsed?: () => void) => {
        log.push(`write ${JSON.stringify(new TextDecoder().decode(data))}`)
        onParsed?.()
      },
    } as never)
    const send = (cols: number): SendSize => () => {
      log.push(`send ${cols}`)
      return {
        cols,
        rows: 24,
        confirmed: new Promise<void>(resolve => confirms.push(resolve)),
      }
    }
    return {
      log,
      resizer,
      send,
      output: (text: string, geometry: string) => resizer.write(bytes(text), geometry, () => log.push('parsed')),
      confirmNext: () => confirms.shift()!(),
    }
  }

  it('gives xterm the size after the erasure of the shell and before its first character', () => {
    const { log, resizer, send, output } = setup()
    output('> ', 'a:1')
    resizer.resize(send(60))
    output('\r\x1B[A\x1B[J> ', 'a:2')
    expect(log).toEqual([
      'write "> "',
      'parsed',
      'send 60',
      String.raw`write "\r\u001b[A\u001b[J"`,
      'take 60',
      'write "> "',
      'parsed',
    ])
  })

  it('waits for a character when the erasure arrives alone', () => {
    const { log, resizer, send, output } = setup()
    resizer.resize(send(60))
    output('\r\x1B[A', 'a:2')
    output('\x1B[J', 'a:2')
    expect(log).not.toContain('take 60')
    output('> ', 'a:2')
    expect(log.slice(-3)).toEqual(['take 60', 'write "> "', 'parsed'])
  })

  it('does not take output from before the resize for the answer', () => {
    const { log, resizer, send, output } = setup()
    output('line 1', 'a:1')
    resizer.resize(send(60))
    output('line 2', 'a:1')
    expect(log).not.toContain('take 60')
    output('> ', 'a:2')
    expect(log).toContain('take 60')
  })

  it('gives xterm the size without an answer, shortly after the confirmation', async () => {
    const { log, resizer, send, confirmNext } = setup()
    resizer.resize(send(60))
    await vi.advanceTimersByTimeAsync(500)
    expect(log).toEqual(['send 60'])
    confirmNext()
    await vi.advanceTimersByTimeAsync(49)
    expect(log).toEqual(['send 60'])
    await vi.advanceTimersByTimeAsync(1)
    expect(log).toEqual(['send 60', 'take 60'])
  })

  it('gives xterm the size when no confirmation arrives', async () => {
    const { log, resizer, send } = setup()
    resizer.resize(send(60))
    await vi.advanceTimersByTimeAsync(1049)
    expect(log).toEqual(['send 60'])
    await vi.advanceTimersByTimeAsync(1)
    expect(log).toEqual(['send 60', 'take 60'])
  })

  it('gives xterm the size when it could not be sent', async () => {
    const { log, resizer } = setup()
    resizer.resize(() => ({
      cols: 60,
      rows: 24,
      confirmed: Promise.reject(new Error('The Worker is offline.')),
    }))
    await vi.advanceTimersByTimeAsync(50)
    expect(log).toEqual(['take 60'])
  })

  it('sends only the latest waiting size, after the shell had time to finish its answer', async () => {
    const { log, resizer, send, output } = setup()
    for (const cols of [60, 50, 40])
      resizer.resize(send(cols))
    output('> ', 'a:2')
    await vi.advanceTimersByTimeAsync(49)
    expect(log).toEqual([
      'send 60',
      'write ""',
      'take 60',
      'write "> "',
      'parsed',
    ])
    await vi.advanceTimersByTimeAsync(1)
    expect(log.slice(5)).toEqual(['send 40'])
    output('> ', 'a:3')
    await vi.advanceTimersByTimeAsync(5000)
    expect(log.slice(6)).toEqual([
      'write ""',
      'take 40',
      'write "> "',
      'parsed',
    ])
  })

  it('does not wait after a size that the shell does not get', () => {
    const { log, resizer, send } = setup()
    resizer.resize(() => undefined)
    resizer.resize(send(50))
    expect(log).toEqual(['send 50'])
  })

  it('gives the alternate screen the size at once, because its program repaints all of it', () => {
    const { log, resizer, send } = setup('alternate')
    resizer.resize(send(60))
    expect(log).toEqual(['send 60', 'take 60'])
  })

  it('does nothing more after its terminal is gone', async () => {
    const { log, resizer, send } = setup()
    resizer.resize(send(60))
    resizer.resize(send(50))
    resizer.dispose()
    await vi.advanceTimersByTimeAsync(5000)
    expect(log).toEqual(['send 60'])
  })
})

describe('a real xterm and a shell that redraws its prompt', () => {
  let matchMedia: ReturnType<typeof stubMatchMedia>

  beforeEach(() => {
    localStorageClearForTests()
    matchMedia = stubMatchMedia()
  })

  afterEach(() => {
    matchMedia.restore()
  })

  const LAG_MS = 40
  const OUTPUT = Array.from({ length: 8 }, (_, i) => `output ${i + 1}`)
  const TWO_LINES = [
    `~/work/${'x'.repeat(40)} on main`,
    '> ',
  ]
  const HALF_TYPED = [
    `> ${'x'.repeat(54)}`,
  ]

  /**
   * Resize a terminal through `sizes`, `gapMs` apart, and return its lines.
   *
   * The shell redraws its prompt for each size as zsh does: it moves up by the
   * rows that the prompt took at the size before, clears everything below, and
   * prints the prompt.
   */
  async function linesAfter(prompt: string[], sizes: number[], gapMs: number, withShell: boolean): Promise<string[]> {
    const first = sizes[0]!
    const { terminal, resizer, dispose } = createTerminalInstance({ cols: first, rows: 20 })
    try {
      const text = prompt.join('\r\n')
      resizer.write(bytes(`${OUTPUT.join('\r\n')}\r\n${text}`), 'screen:0', () => {})
      let shellCols = first
      let revision = 0
      const tellShell = (cols: number) => new Promise<void>(resolve => setTimeout(() => {
        const rows = prompt.reduce((sum, line) => sum + Math.ceil(line.length / shellCols), 0)
        shellCols = cols
        const geometry = `screen:${++revision}`
        setTimeout(() => {
          resolve()
          resizer.write(bytes(`\r${'\x1B[A'.repeat(rows - 1)}\x1B[J${text}`), geometry, () => {})
        }, LAG_MS)
      }, LAG_MS))
      for (const cols of sizes.slice(1)) {
        if (withShell) {
          resizer.resize(() => ({
            cols,
            rows: 20,
            confirmed: tellShell(cols),
          }))
        }
        else {
          terminal.resize(cols, 20)
          void tellShell(cols)
        }
        await vi.advanceTimersByTimeAsync(gapMs)
      }
      await vi.advanceTimersByTimeAsync(2000)
      const { active } = terminal.buffer
      const lines: string[] = []
      for (let i = 0; i < active.length; i++) {
        const line = active.getLine(i)!
        const lineText = line.translateToString(true)
        if (line.isWrapped)
          lines[lines.length - 1] += lineText
        else
          lines.push(lineText)
      }
      return lines.join('\n').trimEnd().split('\n')
    }
    finally {
      dispose()
    }
  }

  it.each([
    [
      'a two-line prompt that wrapped, in a wider terminal',
      TWO_LINES,
      [30, 80],
      500,
    ],
    [
      'a two-line prompt that starts to wrap, in a narrower terminal',
      TWO_LINES,
      [80, 30],
      500,
    ],
    [
      'a two-line prompt, through many sizes',
      TWO_LINES,
      [80, 45, 30, 50, 24, 70, 90],
      25,
    ],
    [
      'a half-typed command, through many sizes',
      HALF_TYPED,
      [66, 24, 60, 30, 66],
      25,
    ],
  ])('keeps the output and one prompt: %s', async (_name, prompt, sizes, gapMs) => {
    const want = [
      ...OUTPUT,
      ...prompt.map(line => line.trimEnd()),
    ]
    // The control: with the new size at once, the shell erases too much or too little.
    expect(await linesAfter(prompt, sizes, gapMs, false)).not.toEqual(want)
    expect(await linesAfter(prompt, sizes, gapMs, true)).toEqual(want)
  })
})
