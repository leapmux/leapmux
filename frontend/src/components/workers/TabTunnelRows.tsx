import type { Component } from 'solid-js'
import type { TabTunnelView } from '~/stores/tabTunnel.store'
import Cable from 'lucide-solid/icons/cable'
import { For, Show } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { createTrustScopedConfirm } from '~/hooks/createTrustScopedConfirm'
import { formatHostPort } from '~/lib/ipAddress'
import { errorText } from '~/styles/shared.css'
import { TunnelRow } from './TunnelRow'
import * as styles from './workerSection.css'

export interface TabTunnelRowsProps {
  /** The tab tunnels of one target Worker. */
  tunnels: TabTunnelView[]
  /** The words that identify the tab whose process opened a session. */
  label: (tunnel: TabTunnelView) => string
  /** End a session. A rejection shows in the dialog. */
  onStop: (tunnel: TabTunnelView) => Promise<void>
}

/**
 * The rows of the tunnels that processes in tabs opened to one Worker, under
 * that Worker in the Workers section. It owns the dialog that stops one.
 */
export const TabTunnelRows: Component<TabTunnelRowsProps> = (props) => {
  function rowLabel(tunnel: TabTunnelView): string {
    return `${props.label(tunnel)} → ${formatHostPort(tunnel.targetAddr, tunnel.targetPort)}`
  }

  /** The session of the dialog, while the list still holds it. */
  function tunnelOf(target: { sessionId: string }): TabTunnelView | undefined {
    return props.tunnels.find(tunnel => tunnel.sessionId === target.sessionId)
  }

  // The dialog closes when the account changes, and when the session leaves
  // the list for any reason: its command ended, its tab closed, or another
  // window stopped it.
  const stop = createTrustScopedConfirm<{ sessionId: string }>({
    run: async (target) => {
      const tunnel = tunnelOf(target)
      if (tunnel)
        await props.onStop(tunnel)
    },
    errorFallback: 'Could not stop the tunnel. Try again.',
    stillValid: target => tunnelOf(target) !== undefined,
  })

  return (
    <>
      <For each={props.tunnels}>
        {tunnel => (
          <TunnelRow
            icon={<Cable size={14} class={styles.tunnelIcon} />}
            label={rowLabel(tunnel)}
            menuLabel="Stop..."
            onSelect={() => stop.open({ sessionId: tunnel.sessionId })}
            testId="tab-tunnel-row"
          />
        )}
      </For>

      <Show when={stop.target()} keyed>
        {target => (
          <ConfirmDialog
            title="Stop tunnel"
            danger
            busy={stop.busy()}
            confirmLabel="Stop"
            confirmTestId="confirm-stop-tab-tunnel"
            onConfirm={() => void stop.confirm(target)}
            onCancel={() => stop.close(target)}
          >
            <p>
              Stop the tunnel
              {' '}
              <strong>
                <Show when={tunnelOf(target)}>
                  {tunnel => rowLabel(tunnel())}
                </Show>
              </strong>
              ?
            </p>
            <p>The command that opened it ends.</p>
            <Show when={stop.error()}>
              <p class={errorText} role="alert" data-testid="tab-tunnel-stop-error">{stop.error()}</p>
            </Show>
          </ConfirmDialog>
        )}
      </Show>
    </>
  )
}
