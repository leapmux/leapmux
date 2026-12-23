/**
 * Gives a terminal one size at a time.
 *
 * A shell answers a new size: it moves the cursor up to the start of its prompt,
 * clears everything below, and prints the prompt again. It counts the rows of
 * the prompt at the size that it knows. The answer needs a round trip to the
 * Worker, so without a pause it can arrive when xterm already has the next
 * size. The prompt then takes another number of rows, the shell moves up too
 * far, and it erases output. A prompt or a half-typed command that wraps is
 * enough for that, when several panels of the window change at once.
 *
 * So xterm keeps a size until the shell had time to answer it. The sizes that
 * arrive meanwhile are skipped, except the latest one.
 */
import { sleep } from './sleep'

/**
 * Fit the terminal, and send the new size to the shell. The promise settles when
 * the Worker confirms the size. A resize that the shell never sees returns
 * nothing, and the next one need not wait for it.
 */
export type Resize = () => void | Promise<void>

/** How long the redraw of the shell can arrive after the confirmation of the Worker. */
const REDRAW_MS = 50

/** The longest wait for a confirmation, so a Worker that hangs cannot hold the size of the terminal. */
const MAX_CONFIRM_MS = 1000

async function shellAnswered(confirmed: Promise<void>): Promise<void> {
  // A size that did not reach the Worker gets no answer. The caller sends it again.
  await Promise.race([
    confirmed.catch(() => {}),
    sleep(MAX_CONFIRM_MS),
  ])
  await sleep(REDRAW_MS)
}

/** Return a function that runs a resize now, or after the shell answered the one before. */
export function createTerminalResizePacer(): (resize: Resize) => void {
  let waiting = false
  let latest: Resize | undefined

  const run = (resize: Resize): void => {
    const confirmed = resize()
    if (confirmed === undefined)
      return
    waiting = true
    void shellAnswered(confirmed).then(() => {
      waiting = false
      const next = latest
      latest = undefined
      if (next)
        run(next)
    })
  }

  return (resize) => {
    if (waiting)
      latest = resize
    else
      run(resize)
  }
}
