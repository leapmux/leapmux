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

export function createWorkerBrowserInfoStore() {
  const [byWorker, setByWorker] = createStore<Record<string, {
    info: WorkerBrowserInfo | undefined
    checkedAt: number
  }>>({})
  const pending = createInflightCache<string, WorkerBrowserInfo | undefined>()
  let accountGeneration = 0
  const unsubscribe = onStorageAccountChange(() => {
    accountGeneration++
    pending.clear()
    setByWorker(reconcile({}))
  })
  if (getOwner())
    onCleanup(unsubscribe)

  async function fetchBrowserInfo(workerId: string, opts?: { force?: boolean }): Promise<WorkerBrowserInfo | undefined> {
    if (!workerId)
      return undefined
    const cached = untrack(() => byWorker[workerId])
    if (!opts?.force && cached && Date.now() - cached.checkedAt < freshForMs)
      return cached.info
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
        // A failed probe keeps the last successful answer.
      }
      if (!isCurrent())
        return undefined
      const previous = untrack(() => byWorker[workerId]?.info)
      setByWorker(workerId, {
        info: info ?? previous,
        checkedAt: Date.now(),
      })
      return info
    })
  }

  function browserInfo(workerId: string): WorkerBrowserInfo | undefined {
    const info = byWorker[workerId]?.info
    untrack(() => {
      void fetchBrowserInfo(workerId)
    })
    return info
  }

  return { browserInfo, fetchBrowserInfo }
}

export const workerBrowserInfoStore = createWorkerBrowserInfoStore()
