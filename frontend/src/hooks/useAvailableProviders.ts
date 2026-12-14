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

interface CatalogRefreshRequest {
  controller: AbortController
  promise: Promise<void>
}

interface CatalogOverlay {
  seq: number
  record: AvailableAgentProvider
}

function catalogRefreshKey(workerId: string, provider: AgentProvider): string {
  return `${workerId}:${provider}`
}

function mergeProviderRecord(
  records: readonly AvailableAgentProvider[],
  updated: AvailableAgentProvider,
): AvailableAgentProvider[] {
  const idx = records.findIndex(item => item.provider === updated.provider)
  if (idx >= 0) {
    return records.map((item, i) => (i === idx
      ? updated
      : item))
  }
  return [...records, updated]
}

/** Share the latest successful answer and the current request for each worker. */
export function createAvailableProvidersStore() {
  const [workers, setWorkers] = createStore<Record<string, WorkerProviders | undefined>>({})
  const [refreshingCatalogs, setRefreshingCatalogs] = createStore<Record<string, boolean | undefined>>({})
  const catalogRequests = new Map<string, CatalogRefreshRequest>()
  const catalogOverlays = new Map<string, Map<AgentProvider, CatalogOverlay>>()
  const observers = new Map<string, number>()
  let seq = 0
  let disposed = false

  onCleanup(() => {
    disposed = true
    for (const worker of Object.values(workers))
      worker?.request?.abort()
    for (const entry of catalogRequests.values())
      entry.controller.abort()
    catalogRequests.clear()
    catalogOverlays.clear()
    observers.clear()
  })

  const scan = async (workerId: string, refresh: boolean): Promise<void> => {
    if (!workerId || disposed)
      return

    const previous = untrack(() => workers[workerId])
    if (previous?.request) {
      if (!refresh)
        return
      previous.request.abort()
    }
    const scanSeq = ++seq
    const request = new AbortController()
    setWorkers(workerId, { records: previous?.records, request })

    let discovered: AvailableAgentProvider[]
    try {
      const response = await workerAgent.listAvailableProviders(workerId, {}, { signal: request.signal })
      discovered = response.providers
    }
    catch (error) {
      if (!request.signal.aborted && !disposed) {
        // Clear only the in-flight request handle so concurrent catalog
        // refreshes that completed while `scan` was running are preserved.
        setWorkers(workerId, 'request', undefined)
        showWarnToastUnlessDisconnected('Failed to load available agent providers', error)
      }
      return
    }

    if (request.signal.aborted || disposed)
      return

    // Overlay any per-provider catalog refresh that finished after this scan
    // started, and prune older overlays now superseded by this scan.
    let merged = discovered
    const overlays = catalogOverlays.get(workerId)
    if (overlays) {
      for (const [provider, overlay] of overlays) {
        if (overlay.seq > scanSeq)
          merged = mergeProviderRecord(merged, overlay.record)
        else
          overlays.delete(provider)
      }
      if (overlays.size === 0)
        catalogOverlays.delete(workerId)
    }
    setWorkers(workerId, { records: merged, request: undefined })
  }

  const refreshProviderCatalog = (workerId: string, provider: AgentProvider): Promise<void> => {
    if (!workerId || disposed)
      return Promise.resolve()
    const key = catalogRefreshKey(workerId, provider)
    const inFlight = catalogRequests.get(key)
    if (inFlight)
      return inFlight.promise

    const controller = new AbortController()
    const promise = (async () => {
      try {
        const response = await workerAgent.refreshProviderOptionCatalog(
          workerId,
          { provider },
          { signal: controller.signal, waitWhileConnected: true, retryUnavailable: false },
        )
        const updated = response.provider
        if (controller.signal.aborted || disposed || !updated)
          return
        const overlaySeq = ++seq
        let overlays = catalogOverlays.get(workerId)
        if (!overlays) {
          overlays = new Map()
          catalogOverlays.set(workerId, overlays)
        }
        overlays.set(updated.provider, { seq: overlaySeq, record: updated })

        const current = untrack(() => workers[workerId])
        if (current?.records !== undefined) {
          setWorkers(workerId, 'records', mergeProviderRecord(current.records, updated))
        }
        else if (!current?.request) {
          // Avoid publishing a 1-element list before the full worker scan loads.
          void scan(workerId, false)
        }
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
        if (catalogRequests.get(key)?.controller === controller)
          catalogRequests.delete(key)
        if (!disposed)
          setRefreshingCatalogs(key, undefined)
      }
    })()

    catalogRequests.set(key, { controller, promise })
    setRefreshingCatalogs(key, true)
    return promise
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
