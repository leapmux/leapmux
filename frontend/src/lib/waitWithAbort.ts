/** Stop waiting when the caller cancels. Other callers can still await the underlying operation. */
export function waitWithAbort<T>(pending: Promise<T>, signal: AbortSignal, abortReason = () => signal.reason): Promise<T> {
  return new Promise((resolve, reject) => {
    const abort = () => reject(abortReason())
    signal.addEventListener('abort', abort, { once: true })
    void pending.then(
      (value) => {
        signal.removeEventListener('abort', abort)
        resolve(value)
      },
      (err: unknown) => {
        signal.removeEventListener('abort', abort)
        reject(err)
      },
    )
    if (signal.aborted) {
      signal.removeEventListener('abort', abort)
      abort()
    }
  })
}
