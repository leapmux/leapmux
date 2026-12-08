import { getOwner, onCleanup, untrack } from 'solid-js'
import { createStore, reconcile } from 'solid-js/store'
import { workerSystem } from '~/api/workerRpc'
import { onStorageAccountChange, storageAccountId } from '~/lib/browserStorage'
import { createInflightCache } from '~/lib/inflightCache'

export interface WorkerBrowserInfo {
  browserAvailable?: boolean
  browserEnabled?: boolean
  browserReason?: string
  browserInstallCommand?: string
}

const freshForMs = 60_000

function browserInfoEqual(a: WorkerBrowserInfo | undefined, b: WorkerBrowserInfo): boolean {
  if (!a)
    return false
  return a.browserAvailable === b.browserAvailable
    && a.browserEnabled === b.browserEnabled
    && a.browserReason === b.browserReason
    && a.browserInstallCommand === b.browserInstallCommand
}

export function createWorkerBrowserInfoStore() {
  const [byWorker, setByWorker] = createStore<Record<string, WorkerBrowserInfo | undefined>>({})
  // Latest confirmed fetch timestamp (monotonic ms) per worker, kept outside
  // Solid's reactive proxy so equal TTL refreshes update freshness without
  // notifying readers.
  const checkedAtByWorker = new Map<string, number>()
  const pending = createInflightCache<string, WorkerBrowserInfo | undefined>()
  let accountGeneration = 0
  const unsubscribe = onStorageAccountChange(() => {
    accountGeneration++
    checkedAtByWorker.clear()
    pending.clear()
    setByWorker(reconcile({}))
  })
  if (getOwner())
    onCleanup(unsubscribe)

  async function fetchBrowserInfo(workerId: string, opts?: { force?: boolean }): Promise<WorkerBrowserInfo | undefined> {
    if (!workerId)
      return undefined
    const cached = untrack(() => byWorker[workerId])
    const checkedAt = checkedAtByWorker.get(workerId)
    if (!opts?.force && cached !== undefined && checkedAt !== undefined && performance.now() - checkedAt < freshForMs)
      return cached
    const account = storageAccountId()
    const generation = accountGeneration
    const isCurrent = () => generation === accountGeneration && account === storageAccountId()
    if (opts?.force) {
      const earlier = pending.get(workerId)
      if (earlier)
        await earlier
    }
    if (!isCurrent())
      return undefined
    return pending.run(workerId, async () => {
      let info: WorkerBrowserInfo | undefined
      try {
        const response = await workerSystem.getBrowserAvailability(workerId)
        info = {
          browserAvailable: response.available,
          browserEnabled: response.enabled,
          browserReason: response.reason,
          browserInstallCommand: response.installCommand,
        }
      }
      catch {
        // A failed probe keeps the last successful answer and does not stamp
        // freshness, so transient errors retry on the next check.
      }
      if (!isCurrent())
        return undefined
      const previous = untrack(() => byWorker[workerId])
      if (info === undefined)
        return previous
      checkedAtByWorker.set(workerId, performance.now())
      if (!browserInfoEqual(previous, info))
        setByWorker(workerId, info)
      return info
    })
  }

  function browserInfo(workerId: string): WorkerBrowserInfo | undefined {
    const info = byWorker[workerId]
    untrack(() => {
      void fetchBrowserInfo(workerId)
    })
    return info
  }

  return { browserInfo, fetchBrowserInfo }
}

export const workerBrowserInfoStore = createWorkerBrowserInfoStore()
