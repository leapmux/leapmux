import type { Accessor } from 'solid-js'
import type { LocalWorkerState, LocalWorkerStatus, ReviewedLocalWorkerStop } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createEffect, createMemo, createSignal, getOwner, onCleanup } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { promptForElevation } from '~/lib/elevationPrompt'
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
}

/**
 * Shared state machine for Desktop Distributed mode's opt-in local Worker.
 *
 * Used by `LocalWorkerSettingRow` (Preferences -> Desktop), `WorkerSetupPanel`
 * (zero-Worker onboarding), and `LocalWorkerOffer` (Desktop RegisterWorkerDialog)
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

  async function mutate(nextEnabled: boolean, target?: ReviewedLocalWorkerStop): Promise<boolean> {
    if (disposed || !available() || pending())
      return false
    const scope = options.scope()
    if (!scope?.userId || scope.signal.aborted)
      return false
    setPending(true)
    setError(null)
    try {
      if (!nextEnabled && !target) {
        const confirmed = await requestStopLocalWorkerConfirm()
        if (!confirmed || disposed || scope.signal.aborted)
          return false
      }
      if (target) {
        await platformBridge.stopReviewedLocalWorker(scope, target)
      }
      else {
        let answer = await platformBridge.setLocalWorkerEnabled(scope, nextEnabled)
        // The app outside the webview registers the Worker, so the transport of the
        // webview, which opens the prompt for its own requests, never sees this refusal.
        if (answer.elevationRequired && await promptForElevation() && !disposed && !scope.signal.aborted)
          answer = await platformBridge.setLocalWorkerEnabled(scope, nextEnabled)
        if (answer.elevationRequired)
          throw new Error('Verify your identity to use this computer as a Worker.')
      }
      return !disposed && !scope.signal.aborted
    }
    catch (err) {
      if (!disposed && !scope.signal.aborted) {
        setError(formatErrorMessage(
          err,
          nextEnabled
            ? 'Could not start the local Worker.'
            : 'Could not stop the local Worker.',
        ))
      }
      return false
    }
    finally {
      if (!disposed)
        setPending(false)
    }
  }

  return {
    available,
    status,
    enabled,
    pending,
    error,
    statusInfo,
    enable: () => mutate(true),
    setEnabled: enabled => mutate(enabled),
    stopReviewed: target => mutate(false, target),
  }
}
