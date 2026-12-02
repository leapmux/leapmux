import type { Component } from 'solid-js'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createSignal, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { useAuth } from '~/context/AuthContext'
import * as styles from './DesktopResetRecovery.css'

export interface DesktopResetRecoveryProps {
  /** Optional extra class applied to the alert banner container. */
  class?: string
}

/** Recovery for an outgoing desktop session whose tunnel or local Worker reset failed. */
export const DesktopResetRecovery: Component<DesktopResetRecoveryProps> = (props) => {
  const auth = useAuth()
  const [retrying, setRetrying] = createSignal(false)

  const retry = async () => {
    if (retrying())
      return
    setRetrying(true)
    try {
      await auth.retryDesktopReset?.()
    }
    catch {
      // AuthContext retains the actionable error for this surface.
    }
    finally {
      setRetrying(false)
    }
  }

  return (
    <Show when={auth.desktopResetError?.()}>
      {message => (
        <Alert
          variant="warning"
          data-testid="desktop-reset-recovery"
          class={props.class
            ? `${styles.banner} ${props.class}`
            : styles.banner}
        >
          <div class={styles.messageRow}>
            <Icon icon={TriangleExclamationPoint} size="sm" class={styles.icon} />
            <p class={styles.message}>{message()}</p>
          </div>
          <div class={styles.actionRow}>
            <button
              type="button"
              class={`outline ${styles.retryButton}`}
              disabled={retrying()}
              onClick={() => { void retry() }}
            >
              <Show when={retrying()} fallback={<Icon icon={RefreshCw} size="xs" />}>
                <Spinner size="xs" />
              </Show>
              <span>
                {retrying()
                  ? 'Retrying...'
                  : 'Retry desktop cleanup'}
              </span>
            </button>
          </div>
        </Alert>
      )}
    </Show>
  )
}
