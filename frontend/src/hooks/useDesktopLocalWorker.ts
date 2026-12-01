import type { Accessor } from 'solid-js'
import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { getCapabilities, isTauriApp, platformBridge } from '~/api/platformBridge'
import { useAuth } from '~/context/AuthContext'
import { createLogger } from '~/lib/logger'

const log = createLogger('desktopLocalWorker')

/**
 * Reconciles Desktop Distributed mode's opt-in local Worker after the user's
 * account identity is adopted, and mirrors live sidecar status events into a
 * reactive signal.
 *
 * Never calls `setLocalWorkerEnabled` so an explicit user opt-out is never
 * overwritten. Aborts stale in-flight reconciliations whenever
 * `WorkerTrustScope.signal` aborts or the owner disposes.
 */
export function useDesktopLocalWorker(): { status: Accessor<LocalWorkerStatus | null> } {
  const [status, setStatus] = createSignal<LocalWorkerStatus | null>(null)

  if (!isTauriApp() || !getCapabilities().localWorker)
    return { status }

  const auth = useAuth()
  let disposed = false
  let unlisten: (() => void) | undefined

  void platformBridge.onLocalWorkerStatusChanged((next) => {
    if (!disposed)
      setStatus(next)
  }).then((stop) => {
    if (disposed)
      stop()
    else
      unlisten = stop
  }).catch((err: unknown) => {
    if (!disposed)
      log.warn('Failed to listen for Desktop local Worker status changes', err)
  })

  onCleanup(() => {
    disposed = true
    unlisten?.()
  })

  let lastReconciledScope: WorkerTrustScope | null = null

  createEffect(() => {
    if (auth.loading() || auth.user() === null)
      return
    const scope = auth.workerTrustScope()
    if (!scope.userId || scope.signal.aborted)
      return
    if (scope === lastReconciledScope)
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
      .then((next) => {
        if (disposed || canceled || scope.signal.aborted)
          return
        setStatus(next)
      })
      .catch((err: unknown) => {
        if (disposed || canceled || scope.signal.aborted)
          return
        log.warn('Failed to reconcile Desktop local Worker', err)
      })
  })

  return { status }
}
