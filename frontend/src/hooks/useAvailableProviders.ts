import type { Accessor } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, on, onCleanup, untrack, useContext } from 'solid-js'
import { createStore } from 'solid-js/store'
import { isDisconnectError } from '~/api/workerErrors'
import { workerAgent } from '~/api/workerRpc'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showWarnToastUnlessDisconnected, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { createStableContext } from '~/lib/createStableContext'

interface WorkerProviders {
  records: AvailableAgentProvider[] | undefined
  request: AbortController | undefined
}

interface CatalogRefreshFailure {
  provider: AgentProvider
  error: unknown
}

interface CatalogRefreshRequest {
  controller: AbortController
  /** Never rejects. Undefined when the refresh succeeded or was canceled. */
  outcome: Promise<CatalogRefreshFailure | undefined>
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

  /** Resolves to the new list, or to undefined when this scan failed, was canceled, or did not run. */
  const scan = async (workerId: string, refresh: boolean): Promise<AvailableAgentProvider[] | undefined> => {
    if (!workerId || disposed)
      return undefined

    const previous = untrack(() => workers[workerId])
    if (previous?.request) {
      if (!refresh)
        return undefined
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
        showWarnToastUnlessDisconnected('Could not load the available agents', error)
      }
      return undefined
    }

    if (request.signal.aborted || disposed)
      return undefined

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
    return merged
  }

  /**
   * Refresh one catalog, or join the refresh of it that is in flight. Only the
   * call that started the request receives its failure, so that two callers
   * never report the same failure twice.
   */
  const requestCatalog = (workerId: string, provider: AgentProvider): Promise<CatalogRefreshFailure | undefined> => {
    if (!workerId || disposed)
      return Promise.resolve(undefined)
    const key = catalogRefreshKey(workerId, provider)
    const inFlight = catalogRequests.get(key)
    if (inFlight)
      return inFlight.outcome.then(() => undefined)

    const controller = new AbortController()
    const outcome = (async (): Promise<CatalogRefreshFailure | undefined> => {
      try {
        const response = await workerAgent.refreshProviderOptionCatalog(
          workerId,
          { provider },
          { signal: controller.signal, waitWhileConnected: true, retryUnavailable: false },
        )
        const updated = response.provider
        if (controller.signal.aborted || disposed || !updated)
          return undefined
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
        return undefined
      }
      catch (error) {
        return controller.signal.aborted || disposed
          ? undefined
          : { provider, error }
      }
      finally {
        if (catalogRequests.get(key)?.controller === controller)
          catalogRequests.delete(key)
        if (!disposed)
          setRefreshingCatalogs(key, undefined)
      }
    })()

    catalogRequests.set(key, { controller, outcome })
    setRefreshingCatalogs(key, true)
    return outcome
  }

  const refreshProviderCatalog = async (workerId: string, provider: AgentProvider): Promise<void> => {
    const failure = await requestCatalog(workerId, provider)
    if (failure)
      showWarnToastUnlessDisconnected(`Failed to refresh ${agentProviderLabel(provider)} models`, failure.error)
  }

  /**
   * Scan the worker for its providers, then refresh the catalog of each one
   * that has a live catalog. The scan comes first, so that the refresh covers a
   * new provider and skips a removed one. All requests start together, because
   * the Worker limits how many catalogs it probes at once.
   */
  const refreshWithCatalogs = async (workerId: string): Promise<void> => {
    const discovered = await scan(workerId, true)
    if (!discovered)
      return
    const outcomes = await Promise.all(discovered
      .filter(record => record.supportsCatalogRefresh)
      .map(record => requestCatalog(workerId, record.provider)))
    const failures = outcomes.flatMap(failure => failure && !isDisconnectError(failure.error)
      ? [failure]
      : [])
    if (failures.length === 0)
      return
    // One toast for all of them: an agent that is not signed in fails on every
    // refresh, and a toast for each such agent would bury the others.
    const labels = failures.map(failure => agentProviderLabel(failure.provider))
    showWarnToastWithLoggedCause(`Could not refresh the models of ${new Intl.ListFormat('en').format(labels)}`, failures)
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
    refreshWithCatalogs,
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
    refreshWithCatalogs: () => store.refreshWithCatalogs(selectedWorkerId()),
  }
}
