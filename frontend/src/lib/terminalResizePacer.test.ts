// @vitest-environment jsdom
import type { Resize } from './terminalResizePacer'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { localStorageClearForTests } from './browserStorage'
import { createTerminalInstance } from './terminal'
import { createTerminalResizePacer } from './terminalResizePacer'

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('createTerminalResizePacer', () => {
  /** Resizes that record their size, and that confirm it when the test says so. */
  function recorder() {
    const applied: number[] = []
    const confirms: Array<() => void> = []
    const resize = (size: number): Resize => () => {
      applied.push(size)
      return new Promise<void>(resolve => confirms.push(resolve))
    }
    return {
      applied,
      resize,
      confirmNext: () => confirms.shift()!(),
    }
  }

  it('applies the first size at once, and then only the latest one after the shell had time to answer', async () => {
    const { applied, resize, confirmNext } = recorder()
    const pace = createTerminalResizePacer()
    pace(resize(60))
    pace(resize(50))
    pace(resize(40))
    expect(applied).toEqual([60])

    // The confirmation alone is too early: the redraw of the shell follows it.
    confirmNext()
    await vi.advanceTimersByTimeAsync(49)
    expect(applied).toEqual([60])
    await vi.advanceTimersByTimeAsync(1)
    expect(applied).toEqual([60, 40])
  })

  it('holds each round that follows, and not only the first one', async () => {
    const { applied, resize, confirmNext } = recorder()
    const pace = createTerminalResizePacer()
    pace(resize(60))
    pace(resize(50))
    confirmNext()
    await vi.advanceTimersByTimeAsync(50)
    pace(resize(40))
    pace(resize(30))
    expect(applied).toEqual([60, 50])
    confirmNext()
    await vi.advanceTimersByTimeAsync(50)
    expect(applied).toEqual([60, 50, 30])
    // Nothing waits after the last round.
    confirmNext()
    await vi.advanceTimersByTimeAsync(5000)
    expect(applied).toEqual([60, 50, 30])
  })

  it('applies a later size at once when nothing is on its way', async () => {
    const { applied, resize, confirmNext } = recorder()
    const pace = createTerminalResizePacer()
    pace(resize(60))
    confirmNext()
    await vi.advanceTimersByTimeAsync(50)
    pace(resize(50))
    expect(applied).toEqual([60, 50])
  })

  it('waits for nothing after a resize that the shell never sees', () => {
    const applied: number[] = []
    const pace = createTerminalResizePacer()
    for (const size of [60, 50, 40])
      pace(() => void applied.push(size))
    expect(applied).toEqual([60, 50, 40])
  })

  it('goes on when the size could not be sent', async () => {
    const { applied, resize } = recorder()
    const pace = createTerminalResizePacer()
    pace(() => Promise.reject(new Error('The Worker is offline.')))
    pace(resize(50))
    await vi.advanceTimersByTimeAsync(50)
    expect(applied).toEqual([50])
  })

  it('goes on when no confirmation arrives', async () => {
    const { applied, resize } = recorder()
    const pace = createTerminalResizePacer()
    pace(resize(60))
    pace(resize(50))
    await vi.advanceTimersByTimeAsync(1000)
    expect(applied).toEqual([60])
    await vi.advanceTimersByTimeAsync(50)
    expect(applied).toEqual([60, 50])
  })
})

describe('a shell that redraws late', () => {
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
  const COMMAND = `> ${'x'.repeat(54)}`

  /**
   * Resize a terminal through `sizes`, 25 ms apart, and return its text.
   *
   * The shell holds a half-typed command that wraps. For each size it redraws
   * the command as zsh and bash do: it moves up by the rows that the command
   * took at the size before, clears everything below, and prints the command.
   */
  async function textAfter(sizes: number[], paced: boolean): Promise<string> {
    const { terminal, dispose } = createTerminalInstance({ cols: 66, rows: 20 })
    try {
      terminal.write(`${OUTPUT.join('\r\n')}\r\n${COMMAND}`)
      let shellCols = 66
      const tellShell = (cols: number) => new Promise<void>(resolve => setTimeout(() => {
        const up = Math.ceil(COMMAND.length / shellCols) - 1
        shellCols = cols
        setTimeout(() => {
          resolve()
          terminal.write(`\r${up > 0
            ? `\x1B[${up}A`
            : ''}\x1B[J${COMMAND}`)
        }, LAG_MS)
      }, LAG_MS))
      const pacer = createTerminalResizePacer()
      const pace = paced
        ? pacer
        : (resize: Resize) => void resize()
      for (const cols of sizes) {
        pace(() => {
          terminal.resize(cols, 20)
          return tellShell(cols)
        })
        await vi.advanceTimersByTimeAsync(25)
      }
      await vi.advanceTimersByTimeAsync(2000)
      const { active } = terminal.buffer
      return Array.from({ length: active.length }, (_, i) => active.getLine(i)!.translateToString(true)).join('\n')
    }
    finally {
      dispose()
    }
  }

  const SIZES = [24, 60, 30, 66]

  it('erases output when each size reaches the terminal at once', async () => {
    // The control of the next test: without the pacer, the bug is there.
    const text = await textAfter(SIZES, false)
    expect(OUTPUT.filter(line => !text.includes(line))).not.toEqual([])
  })

  it('erases no output when the sizes are paced', async () => {
    const text = await textAfter(SIZES, true)
    expect(OUTPUT.filter(line => !text.includes(line))).toEqual([])
    expect(text).toContain(COMMAND)
  })
})
