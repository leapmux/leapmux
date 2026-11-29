import type { Component } from 'solid-js'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { TabTunnelView } from '~/stores/tabTunnel.store'
import Cable from 'lucide-solid/icons/cable'
import { createEffect, createSignal, For, onCleanup, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import * as shared from '~/components/tree/sharedTree.css'
import { sidebarActions } from '~/components/tree/sidebarActions.css'
import * as listStyles from '~/components/workspace/workspaceList.css'
import { useAuth } from '~/context/AuthContext'
import { formatErrorMessage } from '~/lib/errors'
import { errorText } from '~/styles/shared.css'
import { TunnelContextMenu } from './TunnelContextMenu'
import * as styles from './workerSection.css'

export interface TabTunnelRowsProps {
  /** The tab tunnels of one target Worker. */
  tunnels: TabTunnelView[]
  /** The words that identify the tab whose process opened a session. */
  label: (tunnel: TabTunnelView) => string
  /** End a session. A rejection shows in the dialog. */
  onStop: (tunnel: TabTunnelView) => Promise<void>
}

/** The session that the Stop dialog asks about, and the account that asked. */
interface StopTarget {
  sessionId: string
  scope: WorkerTrustScope
}

/**
 * The rows of the tunnels that processes in tabs opened to one Worker, under
 * that Worker in the Workers section. It owns the dialog that stops one.
 */
export const TabTunnelRows: Component<TabTunnelRowsProps> = (props) => {
  const auth = useAuth()
  const [stopTarget, setStopTarget] = createSignal<StopTarget | null>(null)
  const [stopError, setStopError] = createSignal<string | null>(null)
  const [stopping, setStopping] = createSignal(false)
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  function identityIsLive(scope: WorkerTrustScope): boolean {
    return !disposed && auth.workerTrustScope() === scope && !scope.signal.aborted
  }

  function rowLabel(tunnel: TabTunnelView): string {
    return `${props.label(tunnel)} → ${tunnel.targetAddr}:${tunnel.targetPort}`
  }

  /** The session of the dialog, while the list still holds it. */
  function tunnelOf(target: StopTarget): TabTunnelView | undefined {
    return props.tunnels.find(tunnel => tunnel.sessionId === target.sessionId)
  }

  function closeStop(target: StopTarget): void {
    if (stopTarget() !== target)
      return
    setStopTarget(null)
    setStopError(null)
    setStopping(false)
  }

  function openStop(tunnel: TabTunnelView): void {
    const scope = auth.workerTrustScope()
    if (!scope.userId || !identityIsLive(scope) || stopping())
      return
    setStopError(null)
    setStopTarget({ sessionId: tunnel.sessionId, scope })
  }

  // The dialog closes when the account changes, and when the session leaves
  // the list for any reason: its command ended, its tab closed, or another
  // window stopped it.
  createEffect(() => {
    const target = stopTarget()
    if (target && (!identityIsLive(target.scope) || !tunnelOf(target)))
      closeStop(target)
  })

  async function confirmStop(target: StopTarget): Promise<void> {
    const tunnel = tunnelOf(target)
    if (stopTarget() !== target || !identityIsLive(target.scope) || stopping() || !tunnel)
      return
    const isCurrent = () => identityIsLive(target.scope) && stopTarget() === target
    setStopping(true)
    setStopError(null)
    try {
      await props.onStop(tunnel)
      if (isCurrent())
        closeStop(target)
    }
    catch (err) {
      if (isCurrent())
        setStopError(formatErrorMessage(err, 'Could not stop the tunnel. Try again.'))
    }
    finally {
      if (isCurrent())
        setStopping(false)
    }
  }

  return (
    <>
      <For each={props.tunnels}>
        {(tunnel) => {
          const [rowEl, setRowEl] = createContextMenuAnchor()
          return (
            <div ref={setRowEl} class={`${shared.node} ${styles.tunnelItem}`} data-testid="tab-tunnel-row">
              <Cable size={14} class={styles.tunnelIcon} />
              <ClippedText text={rowLabel(tunnel)} class={listStyles.itemTitle} />
              <div class={sidebarActions}>
                <TunnelContextMenu
                  contextMenuFor={rowEl}
                  label="Stop..."
                  onSelect={() => openStop(tunnel)}
                />
              </div>
            </div>
          )
        }}
      </For>

      <Show when={stopTarget()} keyed>
        {target => (
          <ConfirmDialog
            title="Stop tunnel"
            danger
            busy={stopping()}
            confirmLabel="Stop"
            confirmTestId="confirm-stop-tab-tunnel"
            onConfirm={() => void confirmStop(target)}
            onCancel={() => closeStop(target)}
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
            <Show when={stopError()}>
              <p class={errorText} role="alert" data-testid="tab-tunnel-stop-error">{stopError()}</p>
            </Show>
          </ConfirmDialog>
        )}
      </Show>
    </>
  )
}
