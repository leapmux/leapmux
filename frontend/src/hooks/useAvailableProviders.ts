import type { Accessor } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, on, onCleanup, untrack, useContext } from 'solid-js'
import { createStore } from 'solid-js/store'
import { workerAgent } from '~/api/workerRpc'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showWarnToastUnlessDisconnected } from '~/components/common/Toast'
import { createStableContext } from '~/lib/createStableContext'

interface WorkerProviders {
  records: AvailableAgentProvider[] | undefined
  request: AbortController | undefined
}

function catalogRefreshKey(workerId: string, provider: AgentProvider): string {
  return `${workerId}:${provider}`
}

/** Share the latest successful answer and the current request for each worker. */
export function createAvailableProvidersStore() {
  const [workers, setWorkers] = createStore<Record<string, WorkerProviders | undefined>>({})
  const [refreshingCatalogs, setRefreshingCatalogs] = createStore<Record<string, boolean | undefined>>({})
  const catalogControllers = new Map<string, AbortController>()
  const observers = new Map<string, number>()
  let disposed = false

  onCleanup(() => {
    disposed = true
    for (const worker of Object.values(workers))
      worker?.request?.abort()
    for (const controller of catalogControllers.values())
      controller.abort()
    catalogControllers.clear()
    observers.clear()
  })

  const scan = async (workerId: string, refresh: boolean): Promise<void> => {
    if (!workerId || disposed)
      return

    const previous = untrack(() => workers[workerId])
    const records = previous?.records
    if (previous?.request) {
      if (!refresh)
        return
      previous.request.abort()
    }
    const request = new AbortController()
    setWorkers(workerId, { records, request })

    let discovered: AvailableAgentProvider[]
    try {
      const response = await workerAgent.listAvailableProviders(workerId, {}, { signal: request.signal })
      discovered = response.providers
    }
    catch (error) {
      if (!request.signal.aborted) {
        setWorkers(workerId, { records, request: undefined })
        showWarnToastUnlessDisconnected('Failed to load available agent providers', error)
      }
      return
    }

    if (!request.signal.aborted)
      setWorkers(workerId, { records: discovered, request: undefined })
  }

  const refreshProviderCatalog = async (workerId: string, provider: AgentProvider): Promise<void> => {
    if (!workerId || disposed)
      return
    const key = catalogRefreshKey(workerId, provider)
    if (catalogControllers.has(key))
      return

    const controller = new AbortController()
    catalogControllers.set(key, controller)
    setRefreshingCatalogs(key, true)

    try {
      const response = await workerAgent.refreshProviderOptionCatalog(
        workerId,
        { provider },
        { signal: controller.signal, waitWhileConnected: true, retryUnavailable: false },
      )
      const updated = response.provider
      if (controller.signal.aborted || disposed || !updated)
        return
      const current = untrack(() => workers[workerId])
      const existing = current?.records ?? []
      const idx = existing.findIndex(item => item.provider === updated.provider)
      const nextRecords = idx >= 0
        ? existing.map((item, i) => (i === idx
            ? updated
            : item))
        : [...existing, updated]
      setWorkers(workerId, { records: nextRecords, request: current?.request })
    }
    catch (error) {
      if (!controller.signal.aborted && !disposed) {
        showWarnToastUnlessDisconnected(
          `Failed to refresh ${agentProviderLabel(provider)} models`,
          error,
        )
      }
    }
    finally {
      if (catalogControllers.get(key) === controller)
        catalogControllers.delete(key)
      if (!disposed)
        setRefreshingCatalogs(key, undefined)
    }
  }

  const observe = (workerId: string): (() => void) => {
    if (!workerId || disposed)
      return () => {}
    const count = observers.get(workerId) ?? 0
    observers.set(workerId, count + 1)
    // Revalidate when a worker gains its first consumer. Every other
    // consumer shares the request and keeps the last successful list visible.
    if (count === 0)
      void scan(workerId, false)

    return () => {
      if (disposed)
        return
      const remaining = (observers.get(workerId) ?? 1) - 1
      if (remaining > 0) {
        observers.set(workerId, remaining)
        return
      }
      observers.delete(workerId)
      const entry = untrack(() => workers[workerId])
      if (entry?.request) {
        entry.request.abort()
        setWorkers(workerId, { records: entry.records, request: undefined })
      }
    }
  }

  return {
    records: (workerId: string) => workers[workerId]?.records,
    providers: (workerId: string) => workers[workerId]?.records?.map(item => item.provider),
    loading: (workerId: string) => workers[workerId]?.request !== undefined,
    refreshingProvider: (workerId: string, provider: AgentProvider) =>
      Boolean(workerId && refreshingCatalogs[catalogRefreshKey(workerId, provider)]),
    observe,
    refresh: (workerId: string) => scan(workerId, true),
    refreshProviderCatalog,
  }
}

export const AvailableProvidersContext = createStableContext<ReturnType<typeof createAvailableProvidersStore>>('hooks/useAvailableProviders')

/** Read and refresh the list for the worker this surface targets. */
export function useAvailableProviders(
  workerId: Accessor<string>,
  enabled: Accessor<boolean> = () => true,
  providerStore?: ReturnType<typeof createAvailableProvidersStore>,
) {
  const store = providerStore ?? useContext(AvailableProvidersContext) ?? createAvailableProvidersStore()
  const selectedWorkerId = createMemo(workerId)
  const shouldLoad = createMemo(enabled)
  createEffect(on([selectedWorkerId, shouldLoad], ([id, open]) => {
    if (open && id)
      onCleanup(store.observe(id))
  }))

  return {
    records: () => store.records(selectedWorkerId()),
    providers: createMemo(() => store.providers(selectedWorkerId())),
    loading: () => store.loading(selectedWorkerId()),
    refresh: () => store.refresh(selectedWorkerId()),
    refreshingProvider: (provider: AgentProvider) => store.refreshingProvider(selectedWorkerId(), provider),
    refreshProviderCatalog: (provider: AgentProvider) => store.refreshProviderCatalog(selectedWorkerId(), provider),
  }
}
