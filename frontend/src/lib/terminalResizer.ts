/**
 * Moves a terminal to a new size together with its shell.
 *
 * A shell answers a new size: it moves the cursor up to the start of its prompt,
 * clears everything below, and prints the prompt again. It calculates the way up
 * from the rows that the prompt took at the size BEFORE. xterm joins and splits
 * wrapped lines when it takes a new size, so with the new size already in place
 * the way is wrong: the shell erases output above the prompt, or it leaves a part
 * of the old prompt.
 *
 * So xterm takes the size in the middle of the answer, after the erasure and
 * before the first printed character. When no answer comes, as from a program
 * that ignores its size, xterm takes it shortly after the Worker confirmed it.
 *
 * Only one size is on its way at a time, because the answers to two sizes can
 * overlap. The sizes that arrive meanwhile are skipped, except the latest one.
 */
import type { Terminal } from '@xterm/xterm'
import { createPrintedByteFinder } from './printedByte'
import { sleep } from './sleep'

export interface TerminalSize {
  cols: number
  rows: number
}

/** A size that is on its way to the shell. */
export interface SentSize extends TerminalSize {
  /** Settles when the Worker confirms the size, or when it could not be sent. */
  confirmed: Promise<void>
}

/** Send the size of the moment. Return nothing when the shell gets no new size. */
export type SendSize = () => SentSize | undefined

export interface TerminalResizer {
  /** Send a size now, or after the shell answered the one before. */
  resize: (send: SendSize) => void
  /**
   * Write live output. `geometry` identifies the size that the PTY had when the
   * Worker read the output, so it changes with the first output after a resize.
   */
  write: (data: Uint8Array, geometry: string, onParsed: () => void) => void
  dispose: () => void
}

/** How long the shell can take to redraw: to start after the confirmation, and to finish after its first character. */
const REDRAW_MS = 50

/** The longest wait for a confirmation, so a Worker that hangs cannot hold the size of the terminal. */
const MAX_CONFIRM_MS = 1000

export function createTerminalResizer(terminal: Pick<Terminal, 'buffer' | 'resize' | 'write'>): TerminalResizer {
  let sending = false
  let latest: SendSize | undefined
  /** The geometry of the last live output. */
  let geometry: string | undefined
  /** The size that xterm takes with the answer of the shell. */
  let arriving: {
    size: TerminalSize
    geometryBefore: string | undefined
    findPrintedByte: (chunk: Uint8Array) => number
    onAnswer: () => void
  } | undefined

  const takeSize = ({ cols, rows }: TerminalSize) => {
    arriving = undefined
    terminal.resize(cols, rows)
  }

  const deliver = async (size: SentSize): Promise<void> => {
    // The alternate screen joins no lines, and its program repaints all of it.
    if (terminal.buffer.active.type === 'alternate')
      terminal.resize(size.cols, size.rows)

    const answer = new Promise<void>((resolve) => {
      arriving = {
        size,
        geometryBefore: geometry,
        findPrintedByte: createPrintedByteFinder(),
        onAnswer: resolve,
      }
    })
    // A size that did not reach the Worker gets no answer. The caller sends it again.
    const confirmed = Promise.race([
      size.confirmed,
      sleep(MAX_CONFIRM_MS),
    ]).catch(() => {})
    await Promise.race([
      answer,
      confirmed.then(() => sleep(REDRAW_MS)),
    ])
    if (arriving)
      takeSize(arriving.size)
    else
      await sleep(REDRAW_MS)
  }

  const sendLatest = async (): Promise<void> => {
    sending = true
    try {
      while (latest) {
        const send = latest
        latest = undefined
        const size = send()
        if (size)
          await deliver(size)
      }
    }
    finally {
      sending = false
    }
  }

  return {
    resize(send) {
      latest = send
      if (!sending)
        void sendLatest()
    },
    write(data, outputGeometry, onParsed) {
      geometry = outputGeometry
      let rest = data
      if (arriving && outputGeometry !== arriving.geometryBefore) {
        const { size, findPrintedByte, onAnswer } = arriving
        const printed = findPrintedByte(data)
        if (printed >= 0) {
          terminal.write(data.subarray(0, printed))
          // xterm parses what it holds before it takes a size.
          takeSize(size)
          onAnswer()
          rest = data.subarray(printed)
        }
      }
      terminal.write(rest, onParsed)
    },
    dispose() {
      latest = undefined
      arriving = undefined
    },
  }
}
