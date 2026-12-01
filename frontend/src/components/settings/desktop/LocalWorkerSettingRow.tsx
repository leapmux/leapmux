import type { Component } from 'solid-js'
import type { LocalWorkerState, LocalWorkerStatus } from '~/api/platformBridge'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createEffect, createMemo, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { useAuth } from '~/context/AuthContext'
import { formatErrorMessage } from '~/lib/errors'
import { requestStopLocalWorkerConfirm } from '~/lib/soloStopConfirm'
import { errorText } from '~/styles/shared.css'
import * as styles from './LocalWorkerSettingRow.css'

function formatStatusLabel(status: LocalWorkerStatus | null): {
  label: string
  dotClass: string
  spinning: boolean
  statusToken: LocalWorkerState | 'loading'
} {
  if (!status) {
    return {
      label: 'Checking status...',
      dotClass: styles.statusWarning,
      spinning: true,
      statusToken: 'loading',
    }
  }
  switch (status.state) {
    case 'connected':
      return {
        label: 'Connected',
        dotClass: styles.statusConnected,
        spinning: false,
        statusToken: 'connected',
      }
    case 'starting':
      return {
        label: 'Starting...',
        dotClass: styles.statusWarning,
        spinning: true,
        statusToken: 'starting',
      }
    case 'reconnecting':
      return {
        label: 'Reconnecting...',
        dotClass: styles.statusWarning,
        spinning: false,
        statusToken: 'reconnecting',
      }
    case 'stopping':
      return {
        label: 'Stopping...',
        dotClass: styles.statusWarning,
        spinning: true,
        statusToken: 'stopping',
      }
    case 'error':
      return {
        label: status.errorMessage
          ? `Error: ${status.errorMessage}`
          : 'Error',
        dotClass: styles.statusDisconnected,
        spinning: false,
        statusToken: 'error',
      }
    case 'disabled':
      return {
        label: 'Disabled',
        dotClass: styles.statusDisconnected,
        spinning: false,
        statusToken: 'disabled',
      }
  }
}

/**
 * Custom Preferences -> Desktop row for enabling and monitoring Desktop
 * Distributed mode's opt-in local Worker.
 *
 * Hidden unless `getCapabilities().localWorker` is true. Disabling checks
 * `requestStopLocalWorkerConfirm()` so active agents or terminal processes
 * require two-click confirmation before stopping.
 */
export const LocalWorkerSettingRow: Component = () => {
  const auth = useAuth()
  const [status, setStatus] = createSignal<LocalWorkerStatus | null>(null)
  const [toggling, setToggling] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)
  const [fdaGranted, setFdaGranted] = createSignal<boolean | null>(null)

  let disposed = false
  let statusSeq = 0
  let unlisten: (() => void) | undefined

  onMount(() => {
    if (!getCapabilities().localWorker)
      return
    void platformBridge.onLocalWorkerStatusChanged((next) => {
      if (!disposed) {
        statusSeq++
        setStatus(next)
        setError(null)
      }
    }).then((stop) => {
      if (disposed)
        stop()
      else
        unlisten = stop
    }).catch(() => {})

    void platformBridge.checkFullDiskAccess()
      .then((granted) => {
        if (!disposed)
          setFdaGranted(granted)
      })
      .catch(() => {
        if (!disposed)
          setFdaGranted(true)
      })
  })

  onCleanup(() => {
    disposed = true
    unlisten?.()
  })

  createEffect(() => {
    if (!getCapabilities().localWorker)
      return
    const scope = auth.workerTrustScope()
    if (!scope.userId || scope.signal.aborted)
      return
    const seq = ++statusSeq
    void platformBridge.getLocalWorkerStatus(scope)
      .then((next) => {
        if (disposed || seq !== statusSeq || scope.signal.aborted)
          return
        setStatus(next)
        setError(null)
      })
      .catch((err: unknown) => {
        if (disposed || seq !== statusSeq || scope.signal.aborted)
          return
        setError(formatErrorMessage(err, 'Could not read local Worker status.'))
      })
  })

  const enabled = () => status()?.enabled === true
  const statusInfo = createMemo(() => formatStatusLabel(status()))

  async function handleToggle(nextEnabled: boolean): Promise<void> {
    if (toggling())
      return
    const scope = auth.workerTrustScope()
    if (!scope.userId || scope.signal.aborted)
      return
    setToggling(true)
    setError(null)
    try {
      if (!nextEnabled) {
        const confirmed = await requestStopLocalWorkerConfirm()
        if (!confirmed || disposed || scope.signal.aborted)
          return
      }
      const seq = ++statusSeq
      const next = await platformBridge.setLocalWorkerEnabled(scope, nextEnabled)
      if (!disposed && seq === statusSeq && !scope.signal.aborted)
        setStatus(next)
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
    }
    finally {
      if (!disposed)
        setToggling(false)
    }
  }

  return (
    <Show when={getCapabilities().localWorker}>
      <div class={styles.container} data-testid="local-worker-setting">
        <div class={styles.controlRow}>
          <input
            type="checkbox"
            role="switch"
            aria-label="Run local Worker on this device"
            data-testid="local-worker-toggle"
            checked={enabled()}
            disabled={toggling() || status() === null}
            onChange={(e) => {
              const input = e.currentTarget
              const nextEnabled = input.checked
              void handleToggle(nextEnabled).finally(() => {
                if (!disposed)
                  input.checked = enabled()
              })
            }}
          />
          <span class={styles.statusLine} data-testid="local-worker-status" data-status={statusInfo().statusToken}>
            <span>Status:</span>
            <Show
              when={statusInfo().spinning}
              fallback={(
                <StatusDot
                  class={statusInfo().dotClass}
                  label={statusInfo().label}
                  status={statusInfo().statusToken}
                />
              )}
            >
              <Spinner size="xs" />
            </Show>
            <span>{statusInfo().label}</span>
            <Show when={status()?.workerId && (status()?.state === 'connected' || status()?.state === 'reconnecting')}>
              <code class={styles.workerIdCode} data-testid="local-worker-id">
                {`(${status()!.workerId})`}
              </code>
            </Show>
          </span>
        </div>

        <Show when={fdaGranted() === false}>
          <Alert variant="warning" data-testid="local-worker-fda-notice">
            <div class={styles.fdaNoticeRow}>
              <span class={styles.fdaNoticeText}>
                <Icon icon={ShieldAlert} size="sm" aria-hidden="true" />
                <span>macOS Full Disk Access not granted</span>
              </span>
              <button
                type="button"
                class="outline"
                data-testid="local-worker-open-fda"
                onClick={() => void platformBridge.openFullDiskAccessSettings()}
              >
                Open Settings
              </button>
            </div>
          </Alert>
        </Show>

        <Show when={error()}>
          {msg => <div class={errorText} role="alert" data-testid="local-worker-error">{msg()}</div>}
        </Show>
      </div>
    </Show>
  )
}
