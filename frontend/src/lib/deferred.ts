export interface Deferred<T> {
  promise: Promise<T>
  resolve: (value: T | PromiseLike<T>) => void
  reject: (reason: unknown) => void
}

/** Own the completion of a promise outside its constructor. */
export function createDeferred<T>(): Deferred<T> {
  let resolve!: Deferred<T>['resolve']
  let reject!: Deferred<T>['reject']
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

/** Let one observer stop waiting without canceling a shared operation. */
export function waitForResult<T>(pending: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (signal === undefined)
    return pending
  const result = createDeferred<T>()
  const abort = () => result.reject(signal.reason)
  signal.addEventListener('abort', abort, { once: true })
  void pending.then(
    (value) => {
      signal.removeEventListener('abort', abort)
      result.resolve(value)
    },
    (err: unknown) => {
      signal.removeEventListener('abort', abort)
      result.reject(err)
    },
  )
  if (signal.aborted) {
    signal.removeEventListener('abort', abort)
    abort()
  }
  return result.promise
}
