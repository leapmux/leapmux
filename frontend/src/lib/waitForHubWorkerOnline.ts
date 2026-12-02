import { workerClient } from '~/api/clients'

export const HUB_WORKER_ONLINE_TIMEOUT_MS = 30_000
export const HUB_WORKER_ONLINE_INITIAL_POLL_MS = 250
export const HUB_WORKER_ONLINE_MAX_POLL_MS = 2_000
const HUB_WORKER_ONLINE_BACKOFF_FACTOR = 1.5

export interface HubWorkerLookupOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

export interface WaitForHubWorkerOnlineOptions {
  signal?: AbortSignal
  isKnownOnline?: (workerId: string) => boolean
  getWorker?: (workerId: string, opts?: HubWorkerLookupOptions) => Promise<{ worker?: { online?: boolean } }>
  registerWake?: (wake: () => void) => (() => void) | void
  timeoutMs?: number
  pollIntervalMs?: number
  maxPollIntervalMs?: number
}

function waitAbortable(
  ms: number,
  signal?: AbortSignal,
  registerWake?: (wake: () => void) => (() => void) | void,
): Promise<void> {
  if (ms <= 0 || signal?.aborted)
    return Promise.resolve()
  return new Promise((resolve) => {
    let settled = false
    let unwake: (() => void) | void
    let timer: ReturnType<typeof setTimeout> | undefined
    const finish = () => {
      if (settled)
        return
      settled = true
      if (timer !== undefined)
        clearTimeout(timer)
      signal?.removeEventListener('abort', finish)
      if (typeof unwake === 'function')
        unwake()
      resolve()
    }
    timer = setTimeout(finish, ms)
    signal?.addEventListener('abort', finish, { once: true })
    if (registerWake)
      unwake = registerWake(finish)
  })
}

/**
 * Waits up to `timeoutMs` (default 30s) for `workerId` to report `online: true`
 * on the Hub, checking `isKnownOnline` first and polling `workerClient.getWorker`
 * with exponential backoff. Returns `true` once online, or `false` on abort or
 * timeout.
 */
export async function waitForHubWorkerOnline(
  workerId: string,
  opts: WaitForHubWorkerOnlineOptions = {},
): Promise<boolean> {
  if (!workerId || opts.signal?.aborted)
    return false
  if (opts.isKnownOnline?.(workerId))
    return true

  const getWorker = opts.getWorker ?? ((id: string, callOpts?: HubWorkerLookupOptions) =>
    workerClient.getWorker({ workerId: id }, callOpts))
  const timeoutMs = opts.timeoutMs ?? HUB_WORKER_ONLINE_TIMEOUT_MS
  const initialPollMs = opts.pollIntervalMs ?? HUB_WORKER_ONLINE_INITIAL_POLL_MS
  const maxPollMs = Math.max(initialPollMs, opts.maxPollIntervalMs ?? HUB_WORKER_ONLINE_MAX_POLL_MS)
  const deadline = Date.now() + timeoutMs
  let nextPollMs = initialPollMs

  while (!opts.signal?.aborted) {
    if (opts.isKnownOnline?.(workerId))
      return true
    const remainingBeforeCall = deadline - Date.now()
    if (remainingBeforeCall <= 0)
      return false
    const callOpts: HubWorkerLookupOptions = {
      timeoutMs: Math.max(1, remainingBeforeCall),
      ...(opts.signal !== undefined
        ? { signal: opts.signal }
        : {}),
    }
    try {
      const resp = await getWorker(workerId, callOpts)
      if (opts.signal?.aborted)
        return false
      if (resp.worker?.online)
        return true
    }
    catch {
      // Transient lookup error; keep polling until the deadline expires.
      if (opts.signal?.aborted)
        return false
    }
    const remaining = deadline - Date.now()
    if (remaining <= 0)
      return false
    await waitAbortable(Math.min(nextPollMs, remaining), opts.signal, opts.registerWake)
    nextPollMs = Math.min(maxPollMs, Math.round(nextPollMs * HUB_WORKER_ONLINE_BACKOFF_FACTOR))
  }
  return false
}
