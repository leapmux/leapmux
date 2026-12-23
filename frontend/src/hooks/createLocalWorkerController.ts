import type { Accessor } from 'solid-js'
import type { LocalWorkerState, LocalWorkerStatus, ReviewedLocalWorkerStop } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createEffect, createMemo, createSignal, getOwner, onCleanup } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { formatErrorMessage } from '~/lib/errors'
import { requestStopLocalWorkerConfirm } from '~/lib/localStopConfirm'

export type LocalWorkerStatusTone = 'connected' | 'warning' | 'disconnected'

export interface LocalWorkerStatusInfo {
  label: string
  tone: LocalWorkerStatusTone
  spinning: boolean
  statusToken: LocalWorkerState | 'loading'
}

export function formatLocalWorkerStatus(status: LocalWorkerStatus | null): LocalWorkerStatusInfo {
  if (!status) {
    return {
      label: 'Checking status…',
      tone: 'warning',
      spinning: true,
      statusToken: 'loading',
    }
  }
  switch (status.state) {
    case 'connected':
      return {
        label: 'Connected',
        tone: 'connected',
        spinning: false,
        statusToken: 'connected',
      }
    case 'starting':
      return {
        label: 'Starting…',
        tone: 'warning',
        spinning: true,
        statusToken: 'starting',
      }
    case 'reconnecting':
      return {
        label: 'Reconnecting…',
        tone: 'warning',
        spinning: false,
        statusToken: 'reconnecting',
      }
    case 'stopping':
      return {
        label: 'Stopping…',
        tone: 'warning',
        spinning: true,
        statusToken: 'stopping',
      }
    case 'error':
      return {
        label: status.errorMessage
          ? `Error: ${status.errorMessage}`
          : 'Error',
        tone: 'disconnected',
        spinning: false,
        statusToken: 'error',
      }
    case 'disabled':
      return {
        label: 'Disabled',
        tone: 'disconnected',
        spinning: false,
        statusToken: 'disabled',
      }
  }
}

export interface LocalWorkerControllerOptions {
  /**
   * Supplies the active account's `WorkerTrustScope`. Preferences passes the
   * reactive `auth.workerTrustScope` accessor; dialogs that also mount in
   * isolated unit tests without `AuthProvider` pass `currentWorkerTrustScope`.
   */
  scope: () => WorkerTrustScope | undefined
  /**
   * When false, skips the mount-time status fetch and keeps actions no-op.
   * Defaults to `() => getCapabilities().localWorker`.
   */
  active?: () => boolean
}

export interface LocalWorkerController {
  available: Accessor<boolean>
  status: Accessor<LocalWorkerStatus | null>
  enabled: Accessor<boolean>
  pending: Accessor<boolean>
  error: Accessor<string | null>
  statusInfo: Accessor<LocalWorkerStatusInfo>
  /** Explicit user opt-in / retry (always calls `setLocalWorkerEnabled(scope, true)`). */
  enable: () => Promise<boolean>
  /** Full enable/disable toggle used by Preferences (guards disable with busy-work confirmation). */
  setEnabled: (nextEnabled: boolean) => Promise<boolean>
  stopReviewed: (target: ReviewedLocalWorkerStop) => Promise<boolean>
  /**
   * Whether the agents and terminals on the user's other Workers can use the local
   * Worker. True, the default, until the first status arrives.
   */
  acceptsWorkerCalls: Accessor<boolean>
  /** Stores the choice. A running local Worker applies it without a restart. */
  setAcceptsWorkerCalls: (accept: boolean) => Promise<boolean>
}

/**
 * Shared state machine for Desktop Distributed mode's opt-in local Worker.
 *
 * Used by `LocalWorkerSettingRow` and `LocalWorkerCallsSettingRow` (Preferences -> Desktop),
 * `WorkerSetupPanel` (zero-Worker onboarding), and `LocalWorkerOffer` (Desktop RegisterWorkerDialog)
 * so opt-in fencing, error sequencing, and busy-work confirmation live in one place.
 */
export function createLocalWorkerController(options: LocalWorkerControllerOptions): LocalWorkerController {
  const available = () => (options.active
    ? options.active()
    : getCapabilities().localWorker)
  const status = () => platformBridge.localWorkerStatus()
  const [pending, setPending] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)

  let disposed = false
  let errorSeq = 0
  if (getOwner()) {
    onCleanup(() => {
      disposed = true
    })
  }

  createEffect(() => {
    if (status() !== null) {
      errorSeq++
      setError(null)
    }
  })

  createEffect(() => {
    if (!available())
      return
    const scope = options.scope()
    if (!scope?.userId || scope.signal.aborted)
      return
    const seq = ++errorSeq
    void platformBridge.getLocalWorkerStatus(scope)
      .then(() => {
        if (disposed || seq !== errorSeq || scope.signal.aborted)
          return
        setError(null)
      })
      .catch((err: unknown) => {
        if (disposed || seq !== errorSeq || scope.signal.aborted)
          return
        setError(formatErrorMessage(err, 'Could not read local Worker status.'))
      })
  })

  const enabled = () => status()?.enabled === true
  const statusInfo = createMemo(() => formatLocalWorkerStatus(status()))

  /**
   * Runs one change of the local Worker, unless another one runs. `action` returns false
   * when the user canceled it. `failure` is the message for an error without a text.
   */
  async function change(action: (scope: WorkerTrustScope) => Promise<boolean>, failure: string): Promise<boolean> {
    if (disposed || !available() || pending())
      return false
    const scope = options.scope()
    if (!scope?.userId || scope.signal.aborted)
      return false
    setPending(true)
    setError(null)
    try {
      return await action(scope) && !disposed && !scope.signal.aborted
    }
    catch (err) {
      if (!disposed && !scope.signal.aborted) {
        setError(formatErrorMessage(err, failure))
      }
      return false
    }
    finally {
      if (!disposed)
        setPending(false)
    }
  }

  const setEnabled = (nextEnabled: boolean) => change(async (scope) => {
    if (!nextEnabled) {
      const confirmed = await requestStopLocalWorkerConfirm()
      if (!confirmed || disposed || scope.signal.aborted)
        return false
    }
    await platformBridge.setLocalWorkerEnabled(scope, nextEnabled)
    return true
  }, nextEnabled
    ? 'Could not start the local Worker.'
    : 'Could not stop the local Worker.')

  return {
    available,
    status,
    enabled,
    pending,
    error,
    statusInfo,
    enable: () => setEnabled(true),
    setEnabled,
    stopReviewed: target => change(async (scope) => {
      await platformBridge.stopReviewedLocalWorker(scope, target)
      return true
    }, 'Could not stop the local Worker.'),
    acceptsWorkerCalls: () => status()?.refuseWorkerCalls !== true,
    setAcceptsWorkerCalls: accept => change(async (scope) => {
      await platformBridge.setLocalWorkerRefuseCalls(scope, !accept)
      return true
    }, 'Could not change this setting.'),
  }
}
