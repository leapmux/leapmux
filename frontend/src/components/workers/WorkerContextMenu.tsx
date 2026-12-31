import type { Component } from 'solid-js'
import type { SshHostActions } from './sshHostActions'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { ContextMenuTargetProps } from '~/components/common/DropdownMenu'
import type { MenuInfoRow } from '~/components/common/MenuInfoRows'
import type { GatewayUnavailableReason, WorkerRetryAction } from '~/components/shell/createWorkerReconnect'
import type { WorkerLifecycleRow } from '~/components/shell/workerLifecycle'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import { createMemo, Show, useContext } from 'solid-js'
import { getCapabilities, isTunnelAvailable } from '~/api/platformBridge'
import { RelativeTimeAgo } from '~/components/chat/RelativeTime'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { MenuInfoButton } from '~/components/common/MenuInfoRows'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { Spinner } from '~/components/common/Spinner'
import { SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { compareWorkerBuild } from '~/lib/buildComparison'
import { prettifyJson } from '~/lib/jsonFormat'
import { formatMentionMarkdown } from '~/lib/mentions/mentionUri'
import { getBackendBuildInfo } from '~/lib/systemInfo'
import { dangerMenuItem } from '~/styles/shared.css'
import { formatSshTargetSummary, isSshAuthRequired, isSshHostKeyError, sshHostDisplayName } from './sshHostFormat'

export interface WorkerContextMenuWorker {
  info: WorkerInfo | null
  // True for the in-process worker the solo launcher auto-registers. The hub
  // refuses to deregister such a worker only while it is connected, because the
  // next start would register a fresh one. A dead-end click stays hidden, and an
  // orphan from a lost solo state file stays removable.
  autoRegistered: boolean
  // The hub's last-known liveness of this worker. See `autoRegistered`.
  online: boolean
  hasTunnels: boolean
  onAddTunnel: () => void
  onDeleteAllTunnels: () => void
  workerLifecycle?: WorkerLifecycleRow | undefined
  onRestartHermesGateway?: (() => void) | undefined
  onEditAppearance?: (() => void) | undefined
  onCheckAgents?: () => void
  onDevtools?: () => void
  onAutomationRuns?: () => void
  onDeregister: () => void
}

export interface WorkerContextMenuProps extends ContextMenuTargetProps {
  /** Linked registered Worker details and actions; omitted for an unlinked SSH host row. */
  worker?: WorkerContextMenuWorker | undefined
  workerId?: string | undefined
  workerMention?: string | undefined
  /** Start inline rename for this Worker or SSH host row when renaming is available. */
  onRename?: (() => void) | undefined
  /** Linked SSH host configuration & status paired with its gateway Worker ID. */
  sshHost?: ManagedSshHost | undefined
  /** Gateway Worker display name shown in info panel and copied JSON when >1 gateway exists. */
  gatewayName?: string | undefined
  /** True when the SSH host belongs to this device's local Desktop gateway Worker. */
  isLocalGateway?: boolean | undefined
  workerAction?: WorkerRetryAction | undefined
  sshAction?: WorkerRetryAction | undefined
  gatewayUnavailableReason?: GatewayUnavailableReason | undefined
  /** Omit SSH lifecycle actions when the current user cannot manage SSH hosts. */
  sshActions?: Pick<SshHostActions, 'onVerifyKey' | 'onConnect' | 'onDisconnect' | 'onEdit' | 'onRemove' | 'onForgetPassword'> | undefined
}

export const WorkerContextMenu: Component<WorkerContextMenuProps> = (props) => {
  // Builds `MenuInfoRow[]` directly. `MenuInfoRow.value` is already a
  // JSX.Element, so the timestamp row carries its own `RelativeTimeAgo` instead
  // of a `kind` discriminator that a second loop had to switch on.
  const infoRows = createMemo((): MenuInfoRow[] => {
    const info = props.worker?.info ?? null
    const ssh = props.sshHost?.host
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
        if (props.gatewayName) {
          rows.push({
            label: 'Gateway:',
            value: props.gatewayName,
          })
        }
      }
      rows.push({ label: 'Version:', value: versionText })
      if (props.worker?.online) {
        const cmp = compareWorkerBuild(info, getBackendBuildInfo())
        if (cmp.status === 'mismatch' && cmp.hubLabel)
          rows.push({ label: 'Hub version:', value: `${cmp.hubLabel} (mismatch)` })
      }
      if (info.buildTime)
        rows.push({ label: 'Built at:', value: <RelativeTimeAgo timestamp={info.buildTime} /> })
      rows.push({ label: 'OS:', value: `${info.os} (${info.arch})` })
      return rows
    }
    if (ssh) {
      const rows: MenuInfoRow[] = [
        {
          label: 'Name:',
          value: sshHostDisplayName(ssh),
        },
        {
          label: 'SSH Target:',
          value: formatSshTargetSummary(ssh),
        },
      ]
      if (props.gatewayName) {
        rows.push({
          label: 'Gateway:',
          value: props.gatewayName,
        })
      }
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

  // Built from `worker.info` (and optional SSH host), never from the displayed rows:
  // the copy carries `homeDir`, which the menu does not show.
  const infoJson = () => {
    const info = props.worker?.info ?? null
    const ssh = props.sshHost?.host
    if (info) {
      return prettifyJson({
        name: ssh?.config?.displayName || info.name,
        ...(ssh
          ? {
              sshTarget: formatSshTargetSummary(ssh),
              ...(props.gatewayName
                ? { gateway: props.gatewayName }
                : {}),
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
        name: sshHostDisplayName(ssh),
        sshTarget: formatSshTargetSummary(ssh),
        ...(props.gatewayName
          ? { gateway: props.gatewayName }
          : {}),
        remoteOs: ssh.status?.remoteOs || undefined,
        remoteArch: ssh.status?.remoteArch || undefined,
      })
    }
    return ''
  }

  const isSshActive = () => {
    const state = props.sshHost?.host.status?.state
    return state === SshHostState.CONNECTED
      || state === SshHostState.CONNECTING
      || state === SshHostState.RECONNECTING
  }

  const canManagePassword = () => Boolean(getCapabilities().sshInteractiveAuth && props.isLocalGateway)
  const canInteractiveSignIn = () => canManagePassword() && !props.sshHost?.host.config?.nonInteractiveOnly
  const sshGatewayDisabledReason = (): string | undefined => {
    switch (props.gatewayUnavailableReason) {
      case 'offline':
        return 'The SSH gateway is offline.'
      case 'refused':
        return 'The connection to the Hub is unavailable.'
      case 'unavailable':
        return 'The SSH gateway is unavailable.'
      default:
        return undefined
    }
  }
  const sshConnectDisabledReason = (): string | undefined =>
    sshGatewayDisabledReason() ?? (props.sshAction?.busy
      ? 'SSH connection is in progress.'
      : undefined)
  const sshBlocked = () => Boolean(sshConnectDisabledReason())
  const sshConnectLabel = () => {
    const host = props.sshHost?.host
    if (!host)
      return ''
    if (isSshHostKeyError(host))
      return 'Verify Key'
    if (isSshAuthRequired(host) && canInteractiveSignIn())
      return 'Sign In via SSH'
    return props.sshAction?.menuLabel ?? (host.status?.state ? 'Reconnect SSH' : 'Connect SSH')
  }
  function connect(entry: ManagedSshHost): void {
    if (sshBlocked())
      return
    if (isSshHostKeyError(entry.host))
      props.sshActions?.onVerifyKey(entry)
    else if (props.sshAction)
      void props.sshAction.run()
    else if (!entry.host.status?.state || isSshAuthRequired(entry.host))
      props.sshActions?.onConnect(entry)
  }

  const canManageSsh = () => Boolean(props.sshHost && props.sshActions)

  const clientAction = () => props.workerAction?.kind === 'refresh' && props.sshAction?.inlineLabel
    ? undefined
    : props.workerAction
  const hasComposer = useContext(ContextSelectionComposer) !== undefined
  const showsMention = () => Boolean(props.workerMention) && hasComposer
  const hasInfo = () => infoRows().length > 0
  const hasPrimaryActions = () => Boolean(
    showsMention()
    || props.onRename
    || props.worker?.onEditAppearance
    || props.worker?.onCheckAgents
    || props.worker?.onDevtools
    || props.worker?.onAutomationRuns
    || props.worker?.onRestartHermesGateway
    || clientAction(),
  )
  const hasTunnelItems = () =>
    Boolean(isTunnelAvailable() && (props.worker?.online || props.worker?.hasTunnels) && props.worker)
  const lifecycle = () => props.worker?.workerLifecycle
  const hasLifecycle = () => Boolean(lifecycle())

  type SectionKey = 'info' | 'primary' | 'lifecycle' | 'ssh' | 'tunnels' | 'destructive'
  const sectionOrder: readonly [SectionKey, () => boolean][] = [
    ['info', hasInfo],
    ['primary', hasPrimaryActions],
    ['lifecycle', hasLifecycle],
    ['ssh', canManageSsh],
    ['tunnels', hasTunnelItems],
  ]
  const hasBefore = (section: SectionKey): boolean => {
    for (const [key, visible] of sectionOrder) {
      if (key === section)
        return false
      if (visible())
        return true
    }
    return false
  }

  return (
    <DropdownMenu
      trigger={rowContextMenuTrigger()}
      onToggle={open => lifecycle()?.observe(open)}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
    >
      <MenuInfoButton
        rows={infoRows()}
        copyText={infoJson}
        toastMessage="Worker info copied to clipboard"
      />
      <Show when={hasPrimaryActions() && hasBefore('primary')}>
        <hr />
      </Show>
      <Show when={props.workerMention}>
        {reference => (
          <MentionInChatMenuItem
            text={() => {
              const label = reference()
              const id = props.workerId || label.replace(/^Worker\s+/i, '').trim() || label
              return formatMentionMarkdown('worker', id, label)
            }}
            testId="worker-mention-button"
          />
        )}
      </Show>
      <Show when={props.onRename}>
        {onRename => (
          <button
            type="button"
            role="menuitem"
            data-testid="worker-menu-rename"
            onClick={() => onRename()()}
          >
            Rename
          </button>
        )}
      </Show>
      <Show when={props.worker?.onEditAppearance && props.worker}>
        {worker => (
          <DisabledReasonMenuItem
            reason={worker().online
              ? undefined
              : 'Reconnect the Worker to change its icon and color.'}
            data-testid="worker-menu-appearance"
            onClick={() => worker().onEditAppearance?.()}
          >
            Change Icon & Color…
          </DisabledReasonMenuItem>
        )}
      </Show>
      <Show when={props.worker?.onCheckAgents && props.worker}>
        {worker => (
          <button
            type="button"
            role="menuitem"
            data-testid="worker-menu-check-agents"
            onClick={() => worker().onCheckAgents?.()}
          >
            Check Agents…
          </button>
        )}
      </Show>
      <Show when={props.worker?.onDevtools && props.worker}>
        {worker => (
          <button
            type="button"
            role="menuitem"
            data-testid="worker-menu-devtools"
            onClick={() => worker().onDevtools?.()}
          >
            Developer Tools…
          </button>
        )}
      </Show>
      <Show when={props.worker?.onAutomationRuns && props.worker}>
        {worker => (
          <DisabledReasonMenuItem
            reason={worker().online ? undefined : 'The Worker is offline.'}
            data-testid="worker-menu-automation-runs"
            onClick={() => worker().onAutomationRuns?.()}
          >
            Automation Runs…
          </DisabledReasonMenuItem>
        )}
      </Show>
      <Show when={props.worker?.onRestartHermesGateway}>
        {restart => (
          <button type="button" role="menuitem" onClick={() => restart()()}>
            Restart Hermes Gateway…
          </button>
        )}
      </Show>
      <Show when={clientAction()}>
        {action => (
          <button
            type="button"
            role="menuitem"
            data-testid="worker-menu-retry"
            disabled={action().busy}
            onClick={() => void action().run()}
          >
            <Show when={action().busy}><Spinner size="xs" /></Show>
            {action().menuLabel}
          </button>
        )}
      </Show>
      <Show when={lifecycle()}>
        {row => (
          <>
            <Show when={hasBefore('lifecycle')}><hr /></Show>
            <DisabledReasonMenuItem
              reason={row().availability().restart || undefined}
              data-testid="worker-menu-restart"
              onClick={() => row().open('restart')}
            >
              Restart Worker…
            </DisabledReasonMenuItem>
            <DisabledReasonMenuItem
              reason={row().availability().stop || undefined}
              class={dangerMenuItem}
              data-testid="worker-menu-stop"
              onClick={() => row().open('stop')}
            >
              Stop Worker…
            </DisabledReasonMenuItem>
            <Show when={row().availability().verifyKey}>
              {verify => (
                <button type="button" role="menuitem" onClick={() => verify()()}>
                  Verify Worker Key…
                </button>
              )}
            </Show>
          </>
        )}
      </Show>
      <Show when={canManageSsh() && props.sshHost}>
        {host => (
          <>
            <Show when={hasBefore('ssh')}>
              <hr />
            </Show>
            <DisabledReasonMenuItem
              reason={sshConnectDisabledReason()}
              data-testid="worker-menu-connect-ssh"
              onClick={() => connect(host())}
            >
              <Show when={props.sshAction?.busy}><Spinner size="xs" /></Show>
              {sshConnectLabel()}
            </DisabledReasonMenuItem>
            <Show when={isSshActive()}>
              <DisabledReasonMenuItem
                reason={sshGatewayDisabledReason()}
                data-testid="worker-menu-disconnect-ssh"
                onClick={() => props.sshActions?.onDisconnect(host())}
              >
                Disconnect SSH
              </DisabledReasonMenuItem>
            </Show>
            <button
              type="button"
              role="menuitem"
              data-testid="worker-menu-edit-ssh"
              onClick={() => props.sshActions?.onEdit(host())}
            >
              Edit SSH Host…
            </button>
            <Show when={canManagePassword() && props.sshActions?.onForgetPassword}>
              <button
                type="button"
                role="menuitem"
                data-testid="worker-menu-forget-ssh-password"
                onClick={() => props.sshActions?.onForgetPassword?.(host())}
              >
                Forget Saved Password
              </button>
            </Show>
          </>
        )}
      </Show>
      <Show when={hasTunnelItems() && props.worker}>
        {worker => (
          <>
            <Show when={hasBefore('tunnels')}>
              <hr />
            </Show>
            <Show when={worker().online}>
              <button type="button" role="menuitem" onClick={() => worker().onAddTunnel()}>
                Add Tunnel…
              </button>
            </Show>
            <Show when={worker().hasTunnels}>
              <button type="button" role="menuitem" class={dangerMenuItem} onClick={() => worker().onDeleteAllTunnels()}>
                Delete All Desktop Tunnels…
              </button>
            </Show>
          </>
        )}
      </Show>
      <Show
        when={canManageSsh() && props.sshHost}
        fallback={(
          <Show when={props.worker && (!props.worker.autoRegistered || !props.worker.online)}>
            <Show when={hasBefore('destructive')}>
              <hr />
            </Show>
            <button type="button" role="menuitem" class={dangerMenuItem} onClick={() => props.worker?.onDeregister()}>
              Deregister…
            </button>
          </Show>
        )}
      >
        {host => (
          <>
            <hr />
            <button
              type="button"
              role="menuitem"
              class={dangerMenuItem}
              data-testid="worker-menu-remove-ssh"
              onClick={() => props.sshActions?.onRemove(host())}
            >
              Remove SSH Host…
            </button>
          </>
        )}
      </Show>
    </DropdownMenu>
  )
}
