/**
 * Run at most `maximum` tasks at a time, in the order of the calls.
 *
 * Use this for independent callers that share one limit, such as the cards of a
 * gallery. `mapWithConcurrency` fits when one caller holds the whole list.
 *
 * A task whose `signal` aborts while it waits never starts, so a caller that goes
 * away releases its place at once.
 */
export function createConcurrencyLimit(maximum: number): <T>(task: () => Promise<T>, signal?: AbortSignal) => Promise<T> {
  if (!Number.isSafeInteger(maximum) || maximum < 1)
    throw new RangeError('A concurrency limit must be a positive integer.')
  let running = 0
  const waiting = new Set<() => void>()

  const release = () => {
    running--
    const [next] = waiting
    next?.()
  }

  const acquire = (signal: AbortSignal | undefined): Promise<void> => {
    if (running < maximum) {
      running++
      return Promise.resolve()
    }
    return new Promise((resolve, reject) => {
      const abort = () => {
        waiting.delete(start)
        reject(signal!.reason as Error)
      }
      function start() {
        waiting.delete(start)
        signal?.removeEventListener('abort', abort)
        running++
        resolve()
      }
      waiting.add(start)
      signal?.addEventListener('abort', abort, { once: true })
    })
  }

  return async (task, signal) => {
    signal?.throwIfAborted()
    await acquire(signal)
    try {
      signal?.throwIfAborted()
      return await task()
    }
    finally {
      release()
    }
  }
}
