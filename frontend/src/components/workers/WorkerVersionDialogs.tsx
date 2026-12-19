import type { Component } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { BuildComparisonResult } from '~/lib/buildComparison'
import { createMemo, createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { Dialog } from '~/components/common/Dialog'
import { compareWorkerBuild, formatBuildLabel, orderBuilds } from '~/lib/buildComparison'
import { getBackendBuildInfo } from '~/lib/systemInfo'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { formatSshTargetSummary, sshHostDisplayName } from './sshHostFormat'
import * as workerStyles from './workerSection.css'
import { CopyableCliLine } from './WorkerSetupPanel'

const RESTART_WORKER_CMD = 'leapmux daemon worker restart'
const SAFE_CLI_ARG_RE = /^[\w.@:/+-]+$/

function formatCliArg(arg: string): string {
  if (SAFE_CLI_ARG_RE.test(arg))
    return arg
  return `'${arg.replaceAll('\'', '\'\\\'\'')}'`
}

function sshUpdateCommand(sshHost: ManagedSshHost | undefined): string {
  const target = sshHost?.host.config?.target?.trim()
  if (target)
    return `leapmux ssh update ${formatCliArg(target)}`
  const name = sshHost
    ? sshHostDisplayName(sshHost.host).trim()
    : ''
  if (name)
    return `leapmux ssh update ${formatCliArg(name)}`
  return 'leapmux ssh update <host>'
}

const BuildComparisonGrid: Component<{ comparison: BuildComparisonResult, target?: string | undefined }> = props => (
  <Show when={props.comparison.workerLabel || props.comparison.hubLabel}>
    <div class={workerStyles.mismatchVersions}>
      <span class={workerStyles.mismatchVersionLabel}>Worker</span>
      <span class={workerStyles.mismatchVersionValue}>{props.comparison.workerLabel || 'Unknown'}</span>
      <span class={workerStyles.mismatchVersionLabel}>Hub</span>
      <span class={workerStyles.mismatchVersionValue}>{props.comparison.hubLabel || 'Unknown'}</span>
      <Show when={props.target !== undefined}>
        <span class={workerStyles.mismatchVersionLabel}>Target</span>
        <span class={workerStyles.mismatchVersionValue}>{props.target || 'Unknown'}</span>
      </Show>
    </div>
  </Show>
)

export interface UpdateSshWorkerDialogProps {
  entry: ManagedSshHost
  onConfirm: (opts: { refreshBinary: boolean }) => void
  onCancel: () => void
}

export const UpdateSshWorkerDialog: Component<UpdateSshWorkerDialogProps> = (props) => {
  const [refreshBinary, setRefreshBinary] = createSignal(true)
  const worker = () => props.entry.host.workerId
    ? workerInfoStore.workerInfo(props.entry.host.workerId)
    : null
  const comparison = createMemo(() => compareWorkerBuild(worker(), getBackendBuildInfo()))
  const target = () => props.entry.host.status?.refreshBuild
  const action = createMemo(() => {
    if (!refreshBinary())
      return 'Restart'
    switch (orderBuilds(worker(), target())) {
      case 'older':
        return 'Update & restart'
      case 'newer':
        return 'Downgrade & restart'
      default:
        return 'Refresh & restart'
    }
  })
  const hostName = () => sshHostDisplayName(props.entry.host)

  return (
    <ConfirmDialog
      title={`${action()} "${hostName()}"?`}
      confirmLabel={action()}
      data-testid="update-ssh-worker-dialog"
      confirmTestId="confirm-update-ssh-worker"
      cancelTestId="cancel-update-ssh-worker"
      onConfirm={() => props.onConfirm({
        refreshBinary: refreshBinary(),
      })}
      onCancel={props.onCancel}
    >
      <BuildComparisonGrid
        comparison={comparison()}
        target={refreshBinary()
          ? formatBuildLabel(target())
          : undefined}
      />
      <Show when={refreshBinary() && !target()}>
        <p>The gateway cannot identify the target build in advance. Refreshing may install an older build.</p>
      </Show>
      <p>
        {`Restarting "${hostName()}" (${formatSshTargetSummary(props.entry.host)}) stops running agents and shells on this remote host.`}
      </p>
      <div class={workerStyles.sshRemoveOptions}>
        <label class={workerStyles.sshRemoveCheckbox}>
          <input
            type="checkbox"
            data-testid="update-ssh-refresh-binary"
            checked={refreshBinary()}
            onChange={e => setRefreshBinary(e.currentTarget.checked)}
          />
          <span>Refresh remote LeapMux binary before restarting</span>
        </label>
      </div>
    </ConfirmDialog>
  )
}

export interface WorkerVersionMismatchDialogProps {
  workerId: string
  /** Linked SSH host when known from a gateway (even while that gateway is unavailable). */
  sshHost?: ManagedSshHost | undefined
  /** Display name of the gateway Worker managing this SSH host, when known. */
  gatewayName?: string | undefined
  onRefresh?: (() => void) | undefined
  onClose: () => void
}

export const WorkerVersionMismatchDialog: Component<WorkerVersionMismatchDialogProps> = (props) => {
  const info = createMemo(() => workerInfoStore.workerInfo(props.workerId))
  const comparison = createMemo(() =>
    compareWorkerBuild(info(), getBackendBuildInfo()),
  )
  const workerName = createMemo(() =>
    info()?.name
    || workerInfoStore.getName(props.workerId)
    || props.workerId,
  )
  const isSshWorker = createMemo(() =>
    Boolean(props.sshHost || props.gatewayName || info()?.sshManaged),
  )
  const remediationCommand = createMemo(() => (isSshWorker()
    ? sshUpdateCommand(props.sshHost)
    : RESTART_WORKER_CMD))

  return (
    <Dialog
      title={orderBuilds(info(), getBackendBuildInfo()) === 'newer'
        ? 'Newer than Hub'
        : 'Build mismatch'}
      data-testid="worker-version-mismatch-dialog"
      onClose={props.onClose}
    >
      <section>
        <p>
          <strong>{workerName()}</strong>
          {' is running a different LeapMux build than this Hub, which can prevent tabs from restoring.'}
        </p>
        <BuildComparisonGrid
          comparison={comparison()}
          target={props.onRefresh
            ? formatBuildLabel(props.sshHost?.host.status?.refreshBuild)
            : undefined}
        />
        <Show when={!props.onRefresh}>
          <Show when={isSshWorker()} fallback={<p>Install the matching LeapMux build on that host, then restart the Worker daemon.</p>}>
            <p>
              This Worker is managed over SSH
              <Show when={props.gatewayName}>
                {gateway => (
                  <>
                    {' via '}
                    <strong>{gateway()}</strong>
                  </>
                )}
              </Show>
              . Bring the gateway online to review the refresh options, or use the CLI.
            </p>
          </Show>
          <CopyableCliLine
            class={workerStyles.mismatchCliRow}
            command={remediationCommand()}
            tooltip={isSshWorker()
              ? 'Copy update command'
              : 'Copy restart command'}
            testId="version-mismatch-restart-cmd"
            copyTestId="version-mismatch-copy-cmd"
          />
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button
          type="button"
          class="outline"
          data-testid="close-version-mismatch-dialog"
          onClick={() => props.onClose()}
        >
          Close
        </button>
        <Show when={props.onRefresh}>
          {refresh => (
            <button type="button" data-testid="review-ssh-refresh" onClick={() => refresh()()}>
              Refresh &amp; restart…
            </button>
          )}
        </Show>
      </footer>
    </Dialog>
  )
}
