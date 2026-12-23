// @vitest-environment jsdom
import type { SendSize, TerminalSize } from './terminalResizer'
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
    let readMark: (data: string) => boolean = () => false
    const terminal = {
      cols: 80,
      rows: 24,
      buffer: {
        active: { type: screen },
      },
      parser: {
        registerOscHandler: (_id: number, handler: (data: string) => boolean) => {
          readMark = handler
        },
      },
      resize(cols: number, rows: number) {
        if (cols === terminal.cols && rows === terminal.rows)
          return
        Object.assign(terminal, { cols, rows })
        log.push(`take ${cols}`)
      },
      write(data: Uint8Array | string, onParsed?: () => void) {
        const text = typeof data === 'string'
          ? data
          : new TextDecoder().decode(data)
        log.push(`write ${JSON.stringify(text)}`)
        onParsed?.()
      },
    }
    const resizer = createTerminalResizer(terminal as never)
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
      mark: (data: string) => readMark(data),
      output: (text: string, cols: number) => resizer.write(bytes(text), { cols, rows: 24 }, () => log.push('parsed')),
      confirmNext: () => confirms.shift()!(),
    }
  }

  const REDRAW = '\r\x1B[A\x1B[J> '
  /** What the log holds for `REDRAW`, when xterm has the size before `cols` and takes `cols` in the middle. */
  const answerOf = (cols: number) => [
    String.raw`write "\r\u001b[A\u001b[J"`,
    String.raw`write "\u001b[J"`,
    `take ${cols}`,
    'write "> "',
    'parsed',
  ]

  it('keeps the former size until the shell erased its prompt, and takes the new one before the prompt', () => {
    const { log, resizer, send, output } = setup()
    resizer.resize(send(60))
    output(REDRAW, 60)
    expect(log).toEqual([
      'send 60',
      ...answerOf(60),
    ])
  })

  it('does not take other output for the answer', () => {
    const { log, resizer, send, output } = setup()
    resizer.resize(send(60))
    // The echo of a key, and a redraw from before the resize.
    output('k', 60)
    output(REDRAW, 80)
    expect(log).not.toContain('take 60')
    output(REDRAW, 60)
    expect(log).toContain('take 60')
  })

  it('takes the new size when no answer comes for a while after the confirmation', async () => {
    const { log, resizer, send, confirmNext } = setup()
    resizer.resize(send(60))
    await vi.advanceTimersByTimeAsync(500)
    confirmNext()
    await vi.advanceTimersByTimeAsync(99)
    expect(log).toEqual(['send 60'])
    await vi.advanceTimersByTimeAsync(1)
    expect(log).toEqual(['send 60', 'take 60'])
  })

  it('goes back to the former size for an answer that comes late', async () => {
    const { log, resizer, send, output, confirmNext } = setup()
    resizer.resize(send(60))
    confirmNext()
    await vi.advanceTimersByTimeAsync(60_000)
    output(REDRAW, 60)
    expect(log).toEqual([
      'send 60',
      'take 60',
      'take 80',
      ...answerOf(60),
    ])
  })

  it('parses a late answer to one size while the next one is on its way', async () => {
    const { log, resizer, send, output, confirmNext } = setup()
    resizer.resize(send(60))
    confirmNext()
    await vi.advanceTimersByTimeAsync(100)
    resizer.resize(send(40))
    log.length = 0
    output(REDRAW, 60)
    expect(log).toEqual([
      'take 80',
      ...answerOf(60),
    ])
    log.length = 0
    output(REDRAW, 40)
    expect(log).toEqual(answerOf(40))
  })

  it('takes one answer for all sizes that the shell got before it', async () => {
    const { log, resizer, send, output, confirmNext } = setup()
    for (const cols of [60, 40]) {
      resizer.resize(send(cols))
      confirmNext()
      await vi.advanceTimersByTimeAsync(100)
    }
    log.length = 0
    output(REDRAW, 40)
    expect(log).toEqual([
      'take 80',
      ...answerOf(40),
    ])
    // Nothing waits for an answer any more.
    log.length = 0
    output(REDRAW, 40)
    expect(log).toEqual([`write ${JSON.stringify(REDRAW)}`, 'parsed'])
  })

  it('expects no answer after the output started a new line', async () => {
    const { log, resizer, send, output, confirmNext } = setup()
    resizer.resize(send(60))
    output('line\r\n', 60)
    await vi.advanceTimersByTimeAsync(0)
    expect(log).toEqual([
      'send 60',
      String.raw`write "line\r\n"`,
      'parsed',
      'take 60',
    ])
    confirmNext()
    log.length = 0
    output(REDRAW, 60)
    expect(log).toEqual([`write ${JSON.stringify(REDRAW)}`, 'parsed'])
  })

  it('takes the size when no confirmation arrives', async () => {
    const { log, resizer, send } = setup()
    resizer.resize(send(60))
    await vi.advanceTimersByTimeAsync(1099)
    expect(log).toEqual(['send 60'])
    await vi.advanceTimersByTimeAsync(1)
    expect(log).toEqual(['send 60', 'take 60'])
  })

  it('takes the size when it could not be sent', async () => {
    const { log, resizer } = setup()
    resizer.resize(() => ({
      cols: 60,
      rows: 24,
      confirmed: Promise.reject(new Error('The Worker is offline.')),
    }))
    await vi.advanceTimersByTimeAsync(100)
    expect(log).toEqual(['take 60'])
  })

  it('sends only the latest waiting size, after the answer to the one before', async () => {
    const { log, resizer, send, output } = setup()
    for (const cols of [60, 50, 40])
      resizer.resize(send(cols))
    expect(log).toEqual(['send 60'])
    output(REDRAW, 60)
    await vi.advanceTimersByTimeAsync(0)
    expect(log).toEqual([
      'send 60',
      ...answerOf(60),
      'send 40',
    ])
  })

  it('does not wait after a size that the shell does not get', () => {
    const { log, resizer, send } = setup()
    resizer.resize(() => undefined)
    resizer.resize(send(50))
    expect(log).toEqual(['send 50'])
  })

  it('gives the alternate screen the size at once, because its program repaints all of it', () => {
    const { log, resizer, send, output } = setup('alternate')
    resizer.resize(send(60))
    output(REDRAW, 60)
    expect(log).toEqual([
      'send 60',
      'take 60',
      `write ${JSON.stringify(REDRAW)}`,
      'parsed',
    ])
  })

  it('takes the size before the answer of a shell that relies on the terminal to rewrap its prompt', () => {
    const { log, resizer, send, output, mark } = setup()
    expect(mark('A;k=i;redraw=0'), 'other handlers still see the mark').toBe(false)
    resizer.resize(send(60))
    // The echo of a key from before the resize.
    output('k', 80)
    expect(log).toEqual(['send 60', 'write "k"', 'parsed'])
    log.length = 0
    output(REDRAW, 60)
    expect(log).toEqual(['take 60', `write ${JSON.stringify(REDRAW)}`, 'parsed'])
  })

  it.each([
    [
      'a command that such a shell starts',
      ['A;redraw=0', 'B', 'C'],
    ],
    [
      'a prompt without that option',
      ['A;redraw=0', 'A;click_events=1'],
    ],
  ])('keeps the former size again for %s', (_name, marks) => {
    const { log, resizer, send, mark } = setup()
    for (const data of marks)
      mark(data)
    resizer.resize(send(60))
    expect(log).toEqual(['send 60'])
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

describe('a real xterm and a shell', () => {
  let matchMedia: ReturnType<typeof stubMatchMedia>

  beforeEach(() => {
    localStorageClearForTests()
    matchMedia = stubMatchMedia()
  })

  afterEach(() => {
    matchMedia.restore()
  })

  const LAG_MS = 40
  const OUTPUT = Array.from({ length: 8 }, (_, i) => `output ${i + 1} ${'='.repeat(40)}`)
  const TWO_LINES = [
    `~/work/${'x'.repeat(40)} on main`,
    '> ',
  ]
  const HALF_TYPED = [
    `> ${'x'.repeat(54)}`,
  ]
  const BOTH = [
    TWO_LINES[0]!,
    HALF_TYPED[0]!,
  ]

  interface Shell {
    /** The time from the new size to the answer. A shell without one answers a key that comes at the end. */
    answerMs: number | undefined
    /** Whether it counts the rows after the terminal rewrapped the prompt, and says so. */
    rewraps?: boolean
    /** Whether it erases only the first line of the prompt before it prints. */
    erasesOneLine?: boolean
  }

  const ZSH: Shell = { answerMs: 0 }
  const SLOW: Shell = { answerMs: 250 }
  const FISH: Shell = { answerMs: undefined, erasesOneLine: true }
  const NUSHELL: Shell = { answerMs: 0, rewraps: true }

  /** Resize a terminal through `sizes`, `gapMs` apart, and return its lines. */
  async function linesAfter(shell: Shell, prompt: string[], sizes: number[], gapMs: number, withResizer: boolean): Promise<string[]> {
    const first = sizes[0]!
    const { terminal, resizer, dispose } = createTerminalInstance({ cols: first, rows: 24 })
    try {
      const mark = shell.rewraps
        ? '\x1B]133;A;redraw=0\x07'
        : ''
      const text = mark + prompt.join('\r\n')
      let ptySize: TerminalSize = { cols: first, rows: 24 }
      let drawnCols = first
      const write = (data: string) => {
        const size = ptySize
        setTimeout(() => {
          if (withResizer)
            resizer.write(bytes(data), size, () => {})
          else
            terminal.write(data)
        }, LAG_MS)
      }
      const redraw = () => {
        const counted = shell.rewraps
          ? ptySize.cols
          : drawnCols
        const rows = prompt.reduce((sum, line) => sum + Math.ceil(line.length / counted), 0)
        drawnCols = ptySize.cols
        write(`\r${'\x1B[A'.repeat(rows - 1)}${shell.erasesOneLine
          ? '\x1B[K'
          : '\x1B[J'}${text}\x1B[J`)
      }
      write(`${OUTPUT.join('\r\n')}\r\n${text}`)
      await vi.advanceTimersByTimeAsync(LAG_MS)

      const tellShell = (cols: number) => new Promise<void>(resolve => setTimeout(() => {
        ptySize = { cols, rows: 24 }
        setTimeout(resolve, LAG_MS)
        if (shell.answerMs !== undefined)
          setTimeout(redraw, shell.answerMs)
      }, LAG_MS))
      for (const cols of sizes.slice(1)) {
        if (withResizer) {
          resizer.resize(() => ({
            cols,
            rows: 24,
            confirmed: tellShell(cols),
          }))
        }
        else {
          terminal.resize(cols, 24)
          void tellShell(cols)
        }
        await vi.advanceTimersByTimeAsync(gapMs)
      }
      await vi.advanceTimersByTimeAsync(3000)
      if (shell.answerMs === undefined) {
        redraw()
        // xterm parses the redraw a moment after it arrives.
        await vi.advanceTimersByTimeAsync(LAG_MS + 100)
      }

      const { active } = terminal.buffer
      const lines: string[] = []
      for (let i = 0; i < active.length; i++) {
        const line = active.getLine(i)!
        if (line.isWrapped)
          lines[lines.length - 1] += line.translateToString(true)
        else
          lines.push(line.translateToString(true))
      }
      return lines.join('\n').trimEnd().split('\n')
    }
    finally {
      dispose()
    }
  }

  const MANY = [80, 45, 30, 50, 24, 70, 90]

  it.each([
    [
      'zsh, in a wider terminal',
      ZSH,
      TWO_LINES,
      [30, 80],
      500,
    ],
    [
      'zsh, in a narrower terminal',
      ZSH,
      TWO_LINES,
      [80, 30],
      500,
    ],
    [
      'zsh, through many sizes',
      ZSH,
      TWO_LINES,
      MANY,
      25,
    ],
    [
      'zsh with a half-typed command, through many sizes',
      ZSH,
      HALF_TYPED,
      MANY,
      25,
    ],
    [
      'a slow shell, in a wider terminal',
      SLOW,
      TWO_LINES,
      [30, 80],
      500,
    ],
    [
      'a slow shell, through many sizes',
      SLOW,
      BOTH,
      [...MANY, 40],
      60,
    ],
    [
      'fish, which answers with the next key, in a narrower terminal',
      FISH,
      TWO_LINES,
      [80, 30],
      500,
    ],
    [
      'fish with a half-typed command, through many sizes',
      FISH,
      BOTH,
      [...MANY, 40],
      60,
    ],
  ])('keeps the output and one prompt: %s', async (_name, shell, prompt, sizes, gapMs) => {
    const want = [
      ...OUTPUT,
      ...prompt.map(line => line.trimEnd()),
    ]
    // The control: with each new size at once, the shell erases too much or too little.
    expect(await linesAfter(shell, prompt, sizes, gapMs, false)).not.toEqual(want)
    expect(await linesAfter(shell, prompt, sizes, gapMs, true)).toEqual(want)
  })

  it.each([
    [
      'wider',
      [30, 80],
    ],
    [
      'narrower',
      [80, 30],
    ],
  ])('keeps the output and one prompt of a shell that relies on rewrapped lines, in a %s terminal', async (_name, sizes) => {
    expect(await linesAfter(NUSHELL, TWO_LINES, sizes, 500, true)).toEqual([...OUTPUT, TWO_LINES[0], '>'])
  })

  it('does not cut the command at the cursor before the shell answers', async () => {
    const { terminal, resizer, dispose } = createTerminalInstance({ cols: 80, rows: 24 })
    try {
      resizer.write(bytes(HALF_TYPED[0]!), { cols: 80, rows: 24 }, () => {})
      resizer.resize(() => ({
        cols: 30,
        rows: 24,
        confirmed: Promise.resolve(),
      }))
      await vi.advanceTimersByTimeAsync(200)
      expect(terminal.cols).toBe(30)
      const { active } = terminal.buffer
      expect(active.getLine(0)!.translateToString(true) + active.getLine(1)!.translateToString(true)).toBe(HALF_TYPED[0])
    }
    finally {
      dispose()
    }
  })
})
