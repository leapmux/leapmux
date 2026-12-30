import type { BrowserProfile } from '~/generated/proto/leapmux/v1/browser_pb'
import { createStore, reconcile } from 'solid-js/store'
import { workerBrowser } from '~/api/workerRpc'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

interface ProfileList {
  profiles: BrowserProfile[]
  error?: string
}

const [byWorker, setByWorker] = createStore<Record<string, ProfileList>>({})
const requests = new Map<string, AbortController>()

function reset(): void {
  for (const request of requests.values()) request.abort()
  requests.clear()
  setByWorker(reconcile({}))
}

onStorageAccountChange(reset)
registerTestResetHook(reset)

export const browserProfilesStore = {
  get: (workerId: string) => byWorker[workerId]?.profiles ?? [],
  error: (workerId: string) => byWorker[workerId]?.error,
  async refresh(workerId: string): Promise<void> {
    if (!workerId)
      return
    requests.get(workerId)?.abort()
    const request = new AbortController()
    requests.set(workerId, request)
    try {
      const reply = await workerBrowser.listBrowserProfiles(workerId, {}, { signal: request.signal })
      if (requests.get(workerId) === request)
        setByWorker(workerId, reconcile({ profiles: reply.profiles }))
    }
    catch (err) {
      if (requests.get(workerId) === request)
        setByWorker(workerId, { profiles: [], error: err instanceof Error ? err.message : 'Could not load browser profiles' })
    }
    finally {
      if (requests.get(workerId) === request)
        requests.delete(workerId)
    }
  },
}
