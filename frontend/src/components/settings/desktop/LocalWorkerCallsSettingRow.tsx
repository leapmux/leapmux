import type { Component } from 'solid-js'
import { onCleanup, Show } from 'solid-js'
import { useAuth } from '~/context/AuthContext'
import { createLocalWorkerController } from '~/hooks/createLocalWorkerController'
import { errorText } from '~/styles/shared.css'
import * as styles from './LocalWorkerSettingRow.css'

/**
 * Custom Preferences -> Desktop row that decides whether the agents and terminals on the
 * user's other Workers can use the local Worker of Desktop Distributed mode.
 *
 * Hidden unless `getCapabilities().localWorker` is true, like `LocalWorkerSettingRow`.
 * A running local Worker applies a change without a restart, so no confirmation is
 * necessary. While the local Worker is off, the row stores the choice for its next start.
 */
export const LocalWorkerCallsSettingRow: Component = () => {
  const auth = useAuth()
  const localWorker = createLocalWorkerController({
    scope: auth.workerTrustScope,
  })

  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  return (
    <Show when={localWorker.available()}>
      <div class={styles.container} data-testid="local-worker-calls-setting">
        <div class={styles.controlRow}>
          <input
            type="checkbox"
            role="switch"
            aria-label="Let agents on your other machines use this computer"
            data-testid="local-worker-calls-toggle"
            checked={localWorker.acceptsWorkerCalls()}
            disabled={localWorker.pending() || localWorker.status() === null}
            onChange={(e) => {
              const input = e.currentTarget
              void localWorker.setAcceptsWorkerCalls(input.checked).finally(() => {
                if (!disposed)
                  input.checked = localWorker.acceptsWorkerCalls()
              })
            }}
          />
        </div>

        <Show when={localWorker.error()}>
          {msg => <div class={errorText} role="alert" data-testid="local-worker-calls-error">{msg()}</div>}
        </Show>
      </div>
    </Show>
  )
}
