/**
 * Moves a terminal to a new size together with its shell.
 *
 * A shell answers a new size: it moves the cursor up to the start of its prompt,
 * clears everything below, and prints the prompt again. It counts the rows on the
 * way up at the size for which it drew the prompt last. xterm joins and splits
 * wrapped lines when it takes another size, so the count is then wrong: the shell
 * erases output above the prompt, or it leaves a part of the old prompt.
 *
 * So xterm parses the first part of the answer, up to the erasure, at that former
 * size, and takes the size of the PTY before the first printed character:
 *
 * - Usually it keeps the former size until the answer arrives.
 * - When no answer comes for a while, it takes the new size. A shell can still
 *   answer later: a slow one, or fish, which answers with the next key. xterm then
 *   goes back to the former size for the first part. The cursor did not leave the
 *   prompt since, so nothing else changed, and nobody sees the step.
 *
 * Two kinds of programs do not count rows of the former size:
 *
 * - A shell can rely on the terminal to rewrap its prompt before the answer. Such
 *   a shell, like nushell, says so with `redraw=0` in its prompt mark. xterm then
 *   takes the new size before the first byte of the answer.
 * - A program on the alternate screen repaints all of it, so xterm takes the new
 *   size at once.
 *
 * Only one size is on its way at a time. The sizes that arrive meanwhile are
 * skipped, except the latest one.
 */
import type { Terminal } from '@xterm/xterm'
import { createRedrawFinder } from './shellRedraw'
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
  /** Write live output. `ptySize` is the size that the PTY had when the Worker read the output. */
  write: (data: Uint8Array, ptySize: TerminalSize, onParsed: () => void) => void
  dispose: () => void
}

/** How long xterm keeps the former size for the answer of the shell, after the Worker confirmed the new one. */
const ANSWER_MS = 100

/** How long a shell that relies on rewrapped lines can take to finish its answer. */
const FINISH_MS = 50

/** The longest wait for a confirmation, so a Worker that hangs cannot hold the size of the terminal. */
const MAX_CONFIRM_MS = 1000

/** Erases from the cursor to the end of the screen. */
const ERASE_BELOW = '\x1B[J'

/** OSC 133, by which a shell marks its prompt (`A`) and the start of a command (`C`). */
const PROMPT_MARK_OSC = 133

function sizeOf({ cols, rows }: TerminalSize): TerminalSize {
  return { cols, rows }
}

function isSameSize(a: TerminalSize, b: TerminalSize): boolean {
  return a.cols === b.cols && a.rows === b.rows
}

/** Wait until the Worker confirmed the size, or until it is clear that no confirmation comes. */
async function confirmedOrLate(confirmed: Promise<void>): Promise<void> {
  try {
    await Promise.race([
      confirmed,
      sleep(MAX_CONFIRM_MS),
    ])
  }
  catch {
    // A size that did not reach the Worker gets no answer. The caller sends it again.
  }
}

export function createTerminalResizer(
  terminal: Pick<Terminal, 'buffer' | 'cols' | 'parser' | 'resize' | 'rows' | 'write'>,
): TerminalResizer {
  let sending = false
  let latest: SendSize | undefined
  let disposed = false

  /** The size for which the shell drew its prompt last. */
  let drawnAt = sizeOf(terminal)
  /** The sizes that the shell got since then, oldest first. One redraw can answer several. */
  let unanswered: TerminalSize[] = []
  let findRedraw = createRedrawFinder()
  /** Ends the wait for the answer to the last size. Set while xterm keeps the former size. */
  let stopWaiting: (() => void) | undefined

  /** Whether the shell counts the rows of its prompt after the terminal joined and split its lines. */
  let promptRewraps = false
  terminal.parser.registerOscHandler(PROMPT_MARK_OSC, (data) => {
    const [kind, ...options] = data.split(';')
    if (kind === 'A')
      promptRewraps = options.includes('redraw=0')
    else if (kind === 'C')
      promptRewraps = false
    return false
  })

  const setSize = ({ cols, rows }: TerminalSize) => {
    terminal.resize(cols, rows)
  }

  const forgetUnanswered = () => {
    unanswered = []
    stopWaiting?.()
  }

  const deliver = async (sent: SentSize): Promise<void> => {
    const size = sizeOf(sent)
    if (terminal.buffer.active.type === 'alternate') {
      forgetUnanswered()
      setSize(size)
      await confirmedOrLate(sent.confirmed)
      return
    }

    if (unanswered.length === 0) {
      drawnAt = sizeOf(terminal)
      findRedraw = createRedrawFinder()
    }
    unanswered.push(size)
    const answered = new Promise<void>((resolve) => {
      stopWaiting = resolve
    })
    await Promise.race([
      answered,
      confirmedOrLate(sent.confirmed).then(() => sleep(ANSWER_MS)),
    ])
    stopWaiting = undefined
    if (!disposed)
      setSize(size)
    // The end of such an answer looks like the answer to the next size.
    if (promptRewraps)
      await sleep(FINISH_MS)
    if (promptRewraps)
      await sleep(50)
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

  /**
   * Write the answer to the size at `index`. The shell erases its former prompt in
   * the first `erasure` bytes. xterm parses what it holds before it takes a size.
   */
  const writeAnswer = (data: Uint8Array, erasure: number, index: number, onParsed: () => void) => {
    const shown = sizeOf(terminal)
    const ptySize = unanswered[index]!
    if (erasure > 0) {
      setSize(drawnAt)
      terminal.write(data.subarray(0, erasure))
      // Some shells erase only the first line now, and the rest while they print.
      // xterm moves the cursor when it joins lines below it, so erase them too.
      terminal.write(ERASE_BELOW)
    }
    setSize(ptySize)
    terminal.write(data.subarray(erasure), onParsed)

    drawnAt = ptySize
    findRedraw = createRedrawFinder()
    unanswered = unanswered.slice(index + 1)
    if (unanswered.length === 0)
      stopWaiting?.()
    else
      setSize(shown)
  }

  return {
    resize(send) {
      latest = send
      if (!sending)
        void sendLatest()
    },
    write(data, ptySize, onParsed) {
      // Output from before the oldest of these sizes cannot be the answer.
      const index = unanswered.findIndex(size => isSameSize(size, ptySize))
      if (index >= 0 && promptRewraps) {
        writeAnswer(data, 0, index, onParsed)
        return
      }
      const sign = index < 0
        ? undefined
        : findRedraw(data)
      if (typeof sign === 'number') {
        writeAnswer(data, sign, index, onParsed)
        return
      }
      if (sign === 'new-line')
        forgetUnanswered()
      terminal.write(data, onParsed)
    },
    dispose() {
      disposed = true
      latest = undefined
      forgetUnanswered()
    },
  }
}
