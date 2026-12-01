import type { Component } from 'solid-js'
import type { ContextMenuTargetProps } from '~/components/common/DropdownMenu'
import type { MenuInfoRow } from '~/components/common/MenuInfoRows'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import { createMemo, Show } from 'solid-js'
import { isTunnelAvailable } from '~/api/platformBridge'
import { RelativeTimeAgo } from '~/components/chat/RelativeTime'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { MenuInfoButton } from '~/components/common/MenuInfoRows'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { prettifyJson } from '~/lib/jsonFormat'
import { dangerMenuItem } from '~/styles/shared.css'

export interface WorkerContextMenuProps extends ContextMenuTargetProps {
  workerInfo: WorkerInfo | null
  // True for the in-process worker the solo launcher auto-registers. The hub
  // refuses to deregister such a worker only while it is connected, because the
  // next start would register a fresh one. A dead-end click stays hidden, and an
  // orphan from a lost solo state file stays removable.
  autoRegistered: boolean
  // The hub's last-known liveness of this worker. See `autoRegistered`.
  online: boolean
  hasTunnels: boolean
  /** False for an SSH host row that has no registered Worker yet. Defaults to true. */
  hasWorker?: boolean
  /** Linked SSH host configuration & status when this row is backed by SSH. */
  sshHost?: SshHost | undefined
  onAddTunnel: () => void
  onDeleteAllTunnels: () => void
  onDeregister: () => void
  onConnectSshHost?: (host: SshHost) => void
  onDisconnectSshHost?: (host: SshHost) => void
  onEditSshHost?: (host: SshHost) => void
  onRemoveSshHost?: (host: SshHost) => void
}

export function formatSshTargetSummary(host: SshHost): string {
  const cfg = host.config
  if (!cfg)
    return host.id
  let target = cfg.target
  if (cfg.user && !target.includes('@') && !target.startsWith('ssh://'))
    target = `${cfg.user}@${target}`
  if (cfg.port > 0 && !target.includes(':'))
    target = `${target}:${cfg.port}`
  return target
}

export const WorkerContextMenu: Component<WorkerContextMenuProps> = (props) => {
  // Builds `MenuInfoRow[]` directly. `MenuInfoRow.value` is already a
  // JSX.Element, so the timestamp row carries its own `RelativeTimeAgo` instead
  // of a `kind` discriminator that a second loop had to switch on.
  const infoRows = createMemo((): MenuInfoRow[] => {
    const info = props.workerInfo
    const ssh = props.sshHost
    if (info) {
      let versionText = info.version
      if (info.commitHash)
        versionText += ` (${info.commitHash})`
      const rows: MenuInfoRow[] = [
        { label: 'Name:', value: ssh?.config?.displayName || info.name },
      ]
      if (ssh) {
        rows.push({
          label: 'SSH Target:',
          value: formatSshTargetSummary(ssh),
        })
      }
      rows.push({ label: 'Version:', value: versionText })
      if (info.buildTime)
        rows.push({ label: 'Built at:', value: <RelativeTimeAgo timestamp={info.buildTime} /> })
      rows.push({ label: 'OS:', value: `${info.os} (${info.arch})` })
      return rows
    }
    if (ssh) {
      const rows: MenuInfoRow[] = [
        { label: 'Name:', value: ssh.config?.displayName || ssh.config?.target || ssh.id },
        {
          label: 'SSH Target:',
          value: formatSshTargetSummary(ssh),
        },
      ]
      if (ssh.status?.remoteWorkerVersion)
        rows.push({ label: 'Version:', value: ssh.status.remoteWorkerVersion })
      if (ssh.status?.remoteOs) {
        const osLabel = ssh.status.remoteArch
          ? `${ssh.status.remoteOs} (${ssh.status.remoteArch})`
          : ssh.status.remoteOs
        rows.push({ label: 'OS:', value: osLabel })
      }
      return rows
    }
    return []
  })

  // Built from `workerInfo` (and optional SSH host), never from the displayed rows:
  // the copy carries `homeDir`, which the menu does not show.
  const infoJson = () => {
    const info = props.workerInfo
    const ssh = props.sshHost
    if (info) {
      return prettifyJson({
        name: ssh?.config?.displayName || info.name,
        ...(ssh
          ? {
              sshTarget: formatSshTargetSummary(ssh),
            }
          : {}),
        version: info.version,
        commitHash: info.commitHash || undefined,
        buildTime: info.buildTime || undefined,
        os: info.os,
        arch: info.arch,
        homeDir: info.homeDir,
      })
    }
    if (ssh) {
      return prettifyJson({
        name: ssh.config?.displayName || ssh.config?.target || ssh.id,
        sshTarget: formatSshTargetSummary(ssh),
        remoteOs: ssh.status?.remoteOs || undefined,
        remoteArch: ssh.status?.remoteArch || undefined,
      })
    }
    return ''
  }

  const isSshActive = () => {
    const state = props.sshHost?.status?.state
    return state === SshHostState.CONNECTED
      || state === SshHostState.CONNECTING
      || state === SshHostState.RECONNECTING
  }

  const sshConnectLabel = () => (props.sshHost?.status?.state === SshHostState.ERROR
    ? 'Reconnect SSH'
    : 'Connect SSH')

  const hasWorker = () => props.hasWorker !== false

  return (
    <DropdownMenu
      trigger={rowContextMenuTrigger()}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
    >
      <MenuInfoButton
        rows={infoRows()}
        copyText={infoJson}
        toastMessage="Worker info copied to clipboard"
      />
      <Show when={props.sshHost}>
        {host => (
          <>
            <hr />
            <Show
              when={isSshActive()}
              fallback={(
                <button
                  role="menuitem"
                  data-testid="worker-menu-connect-ssh"
                  onClick={() => props.onConnectSshHost?.(host())}
                >
                  {sshConnectLabel()}
                </button>
              )}
            >
              <button
                role="menuitem"
                data-testid="worker-menu-disconnect-ssh"
                onClick={() => props.onDisconnectSshHost?.(host())}
              >
                Disconnect SSH
              </button>
            </Show>
            <button
              role="menuitem"
              data-testid="worker-menu-edit-ssh"
              onClick={() => props.onEditSshHost?.(host())}
            >
              Edit SSH host...
            </button>
          </>
        )}
      </Show>
      <Show when={isTunnelAvailable() && hasWorker()}>
        <Show when={props.sshHost}>
          <hr />
        </Show>
        <button role="menuitem" onClick={() => props.onAddTunnel()}>
          Add tunnel...
        </button>
        <Show when={props.hasTunnels}>
          <button role="menuitem" class={dangerMenuItem} onClick={() => props.onDeleteAllTunnels()}>
            Delete all desktop tunnels...
          </button>
        </Show>
      </Show>
      <Show
        when={props.sshHost}
        fallback={(
          <Show when={!props.autoRegistered || !props.online}>
            <hr />
            <button role="menuitem" class={dangerMenuItem} onClick={() => props.onDeregister()}>
              Deregister...
            </button>
          </Show>
        )}
      >
        {host => (
          <>
            <hr />
            <button
              role="menuitem"
              class={dangerMenuItem}
              data-testid="worker-menu-remove-ssh"
              onClick={() => props.onRemoveSshHost?.(host())}
            >
              Remove SSH host...
            </button>
          </>
        )}
      </Show>
    </DropdownMenu>
  )
}
