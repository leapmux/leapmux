import type { Component } from 'solid-js'
import type { LocalWorkerStatusTone } from '~/hooks/createLocalWorkerController'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createSignal, onCleanup, onMount, Show } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { useAuth } from '~/context/AuthContext'
import { createLocalWorkerController } from '~/hooks/createLocalWorkerController'
import { errorText } from '~/styles/shared.css'
import * as styles from './LocalWorkerSettingRow.css'

function dotClassForTone(tone: LocalWorkerStatusTone): string {
  switch (tone) {
    case 'connected':
      return styles.statusConnected
    case 'warning':
      return styles.statusWarning
    case 'disconnected':
      return styles.statusDisconnected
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
  const localWorker = createLocalWorkerController({
    scope: auth.workerTrustScope,
  })
  const [fdaGranted, setFdaGranted] = createSignal<boolean | null>(null)
  const [fdaGrantedAfterOpen, setFdaGrantedAfterOpen] = createSignal(false)

  let disposed = false

  function refreshFdaStatus(): void {
    if (!getCapabilities().localWorker || !getCapabilities().systemPermissions)
      return
    void platformBridge.checkFullDiskAccess()
      .then((granted) => {
        if (disposed)
          return
        if (granted && fdaGranted() === false)
          setFdaGrantedAfterOpen(true)
        else if (!granted)
          setFdaGrantedAfterOpen(false)
        setFdaGranted(granted)
      })
      .catch(() => {
        if (!disposed)
          setFdaGranted(true)
      })
  }

  onMount(() => {
    if (!getCapabilities().localWorker)
      return
    refreshFdaStatus()
    // Re-check when returning from macOS System Settings so the warning
    // reflects a newly granted permission without reopening Preferences.
    window.addEventListener('focus', refreshFdaStatus)
  })

  onCleanup(() => {
    disposed = true
    window.removeEventListener('focus', refreshFdaStatus)
  })

  const status = localWorker.status
  const enabled = localWorker.enabled
  const statusInfo = localWorker.statusInfo

  return (
    <Show when={localWorker.available()}>
      <div class={styles.container} data-testid="local-worker-setting">
        <div class={styles.controlRow}>
          <input
            type="checkbox"
            role="switch"
            aria-label="Run local Worker on this device"
            data-testid="local-worker-toggle"
            checked={enabled()}
            disabled={localWorker.pending() || status() === null}
            onChange={(e) => {
              const input = e.currentTarget
              const nextEnabled = input.checked
              void localWorker.setEnabled(nextEnabled).finally(() => {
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
                  class={dotClassForTone(statusInfo().tone)}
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
                <span>
                  macOS Full Disk Access not granted. To browse protected folders, follow the
                  {' '}
                  <a href="https://leapmux.dev/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos" target="_blank" rel="noopener noreferrer">
                    Full Disk Access instructions
                  </a>
                  . Then quit and reopen LeapMux Desktop.
                </span>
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

        <Show when={fdaGrantedAfterOpen()}>
          <Alert variant="warning" data-testid="local-worker-fda-restart-notice">
            <div class={styles.fdaNoticeRow}>
              <span class={styles.fdaNoticeText}>
                <Icon icon={ShieldAlert} size="sm" aria-hidden="true" />
                <span>Full Disk Access granted. Quit and reopen LeapMux to apply it to the local Worker.</span>
              </span>
            </div>
          </Alert>
        </Show>

        <Show when={localWorker.error()}>
          {msg => <div class={errorText} role="alert" data-testid="local-worker-error">{msg()}</div>}
        </Show>
      </div>
    </Show>
  )
}
