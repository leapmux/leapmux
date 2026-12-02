import type { WorkerTrustScope } from '~/context/AuthContext'
import { createEffect, createMemo, onCleanup } from 'solid-js'
import { getCapabilities, isTauriApp, platformBridge } from '~/api/platformBridge'
import { useAuth } from '~/context/AuthContext'
import { createLogger } from '~/lib/logger'

const log = createLogger('desktopLocalWorker')

/**
 * Reconciles Desktop Distributed mode's opt-in local Worker after the user's
 * account identity is adopted.
 *
 * Never calls `setLocalWorkerEnabled` so an explicit user opt-out is never
 * overwritten. Aborts stale in-flight reconciliations whenever
 * `WorkerTrustScope.signal` aborts or the owner disposes.
 */
export function useDesktopLocalWorker(): void {
  if (!isTauriApp() || !getCapabilities().localWorker)
    return

  const auth = useAuth()
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const readyScope = createMemo<WorkerTrustScope | null>(() => {
    if (auth.loading() || auth.user() === null)
      return null
    const scope = auth.workerTrustScope()
    if (!scope.userId || scope.signal.aborted)
      return null
    return scope
  })

  let lastReconciledScope: WorkerTrustScope | null = null

  createEffect(() => {
    const scope = readyScope()
    if (!scope || scope === lastReconciledScope)
      return
    lastReconciledScope = scope

    let canceled = false
    const onAbort = () => {
      canceled = true
    }
    scope.signal.addEventListener('abort', onAbort, { once: true })
    onCleanup(() => {
      canceled = true
      scope.signal.removeEventListener('abort', onAbort)
    })

    void platformBridge.reconcileLocalWorker(scope)
      .catch((err: unknown) => {
        if (disposed || canceled || scope.signal.aborted)
          return
        log.warn('Failed to reconcile Desktop local Worker', err)
      })
  })
}
