import { createStore, reconcile } from 'solid-js/store'
import { workerGit } from '~/api/workerRpc'
import { MAX_CHECKOUT_ROOT_PATHS } from '~/generated/contracts/wire'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'
import { waitWithAbort } from '~/lib/waitWithAbort'

/** Return an empty root only after the Worker verifies the directory is outside Git. */
export async function readFileCheckoutRoot(workerId: string, workingDir: string, signal: AbortSignal): Promise<string> {
  const git = await workerGit.getGitInfo(workerId, { path: workingDir }, { signal })
  if (git.checkoutDiscovery === GitCheckoutDiscovery.NO_WORKTREE)
    return ''
  if (git.checkoutDiscovery !== GitCheckoutDiscovery.WORKTREE_FOUND)
    throw new Error(git.errorHint || 'The Worker could not verify the Git checkout for this directory.')
  if (!git.checkoutRoot)
    throw new Error('The Worker did not report the Git checkout for this directory.')
  return git.checkoutRoot
}

// Omit only unresolved directories. An empty root is a verified plain folder.
export async function readCheckoutRoots(workerId: string, paths: Iterable<string>, signal: AbortSignal): Promise<Map<string, string>> {
  const dirs = [...new Set(paths)]
  const roots = new Map<string, string>()
  for (let i = 0; i < dirs.length; i += MAX_CHECKOUT_ROOT_PATHS) {
    signal.throwIfAborted()
    const workingDirs = dirs.slice(i, i + MAX_CHECKOUT_ROOT_PATHS)
    const pending = new Set(workingDirs)
    try {
      const { results } = await workerGit.resolveCheckoutRoots(workerId, { workingDirs }, { signal, timeoutMs: 45_000 })
      signal.throwIfAborted()
      if (results.length !== workingDirs.length || !results.every(row =>
        pending.delete(row.workingDir) && (
          row.discovery === GitCheckoutDiscovery.WORKTREE_FOUND
            ? row.checkoutRoot.length > 0
            : (row.discovery === GitCheckoutDiscovery.NO_WORKTREE || row.discovery === GitCheckoutDiscovery.INDETERMINATE) && row.checkoutRoot === ''
        ))) {
        continue
      }
      for (const row of results) {
        if (row.discovery !== GitCheckoutDiscovery.INDETERMINATE)
          roots.set(row.workingDir, row.checkoutRoot)
      }
    }
    catch {
      // One failed chunk disqualifies only its own candidates.
      signal.throwIfAborted()
    }
  }
  return roots
}

interface PendingCheckoutRead {
  started: boolean
  promise: Promise<string | undefined>
  resolve: (root: string | undefined) => void
}

interface WorkerCheckoutReads {
  controller: AbortController
  scheduled: boolean
  paths: Map<string, PendingCheckoutRead>
}

/** Share in-flight Worker directory reads without caching past a classification. */
export function createCheckoutDiscovery() {
  const workers = new Map<string, WorkerCheckoutReads>()
  const [generations, setGenerations] = createStore<Record<string, number | undefined>>({})

  async function flush(workerId: string, worker: WorkerCheckoutReads) {
    worker.scheduled = false
    const requests = [...worker.paths].filter(([, request]) => !request.started)
    for (const [, request] of requests)
      request.started = true
    const signal = worker.controller.signal
    const roots = await readCheckoutRoots(workerId, requests.map(([path]) => path), signal).catch(() => undefined)
    for (const [path, request] of requests) {
      worker.paths.delete(path)
      request.resolve(signal.aborted ? undefined : roots?.get(path))
    }
    if (!worker.paths.size && workers.get(workerId) === worker)
      workers.delete(workerId)
  }

  async function read(workerId: string, paths: Iterable<string>, signal: AbortSignal, fresh = false): Promise<Map<string, string>> {
    signal.throwIfAborted()
    const dirs = [...new Set(paths)]
    if (!dirs.length)
      return new Map()
    let worker = workers.get(workerId)
    if (!worker) {
      worker = { controller: new AbortController(), scheduled: false, paths: new Map() }
      workers.set(workerId, worker)
    }
    const current = worker
    const scopedSignal = AbortSignal.any([signal, current.controller.signal])
    const roots = await waitWithAbort(Promise.all(dirs.map(async (path) => {
      let request = current.paths.get(path)
      // An absence check starts after observing the saved inventory. It can
      // join another request queued in this turn, or run after an older read.
      if (fresh && request?.started) {
        await waitWithAbort(request.promise, scopedSignal)
        return (await read(workerId, [path], scopedSignal)).get(path)
      }
      if (!request) {
        let resolve!: PendingCheckoutRead['resolve']
        const promise = new Promise<string | undefined>((finish) => {
          resolve = finish
        })
        request = { started: false, promise, resolve }
        current.paths.set(path, request)
        if (!current.scheduled) {
          current.scheduled = true
          queueMicrotask(() => {
            void flush(workerId, current)
          })
        }
      }
      return request.promise
    })), scopedSignal)
    return new Map(dirs.flatMap((path, i) => roots[i] === undefined ? [] : [[path, roots[i]!]]))
  }

  function invalidate(workerId: string) {
    const previous = workers.get(workerId)
    workers.delete(workerId)
    previous?.controller.abort()
    setGenerations(workerId, current => (current ?? 0) + 1)
  }

  function clear() {
    workers.forEach(worker => worker.controller.abort())
    workers.clear()
    setGenerations(reconcile({}))
  }

  return { read, invalidate, generation: (workerId: string) => generations[workerId] ?? 0, clear }
}
