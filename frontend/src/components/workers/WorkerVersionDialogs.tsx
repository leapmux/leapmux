import type { Component } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { GetWorkerSystemInfoResponse } from '~/generated/proto/leapmux/v1/worker_system_pb'
import type { BuildComparisonResult } from '~/lib/buildComparison'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { Dialog } from '~/components/common/Dialog'
import { WorkerRef } from '~/components/common/EntityRef'
import { SshBinarySource } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerLifecycleAction as Action, WorkerLaunchKind as Kind } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { compareWorkerBuild, formatBuildLabel, orderBuilds } from '~/lib/buildComparison'
import { getBackendBuildInfo } from '~/lib/systemInfo'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { sshHostDisplayName } from './sshHostFormat'
import * as workerStyles from './workerSection.css'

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

export const BuildComparisonGrid: Component<{ comparison: BuildComparisonResult, target?: string | undefined }> = props => (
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

export interface WorkerVersionMismatchDialogProps {
  inspectLaunch?: ((id: string, signal: AbortSignal) => Promise<GetWorkerSystemInfoResponse>) | undefined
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
  const [launch, setLaunch] = createSignal<GetWorkerSystemInfoResponse>()
  const refreshAction = () => launch()?.reviewableLifecycleActions.includes(Action.REFRESH_AND_RESTART)
    ? props.onRefresh
    : undefined
  createEffect(() => {
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    setLaunch(undefined)
    void props.inspectLaunch?.(props.workerId, controller.signal).catch(() => undefined).then((next) => {
      if (!controller.signal.aborted)
        setLaunch(next)
    })
  })
  const guidance = () => {
    if (props.sshHost?.host.config?.binarySource === SshBinarySource.EXISTING)
      return 'Update LeapMux on the SSH host, then run the SSH update command to replace any previously promoted build.'
    if (isSshWorker() || !props.inspectLaunch)
      return ''
    switch (launch()?.launchKind) {
      case Kind.DESKTOP: return 'This Worker is part of LeapMux Desktop. Update LeapMux Desktop, and start it again.'
      case Kind.CONTAINER: return 'Use the container manager to install the new image and recreate the Worker container.'
      case Kind.COMBINED: return 'Update and restart the combined instance on its host.'
      case Kind.FOREGROUND: return 'Install the matching build and rerun the original Worker command.'
      case Kind.LOGIN:
      case Kind.BOOT: return ''
      default: return 'Check how the Worker was started on its host before updating it.'
    }
  }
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
          <strong><WorkerRef workerId={props.workerId} label={workerName()} size="xs" /></strong>
          {' is running a different LeapMux build than this Hub, which can prevent tabs from restoring.'}
        </p>
        <BuildComparisonGrid
          comparison={comparison()}
          target={refreshAction()
            ? formatBuildLabel(props.sshHost?.host.status?.refreshBuild)
            : undefined}
        />
        <Show when={!refreshAction()}>
          <Show when={guidance()}>{text => <p>{text()}</p>}</Show>
          <Show when={!guidance() || isSshWorker()}>
            <Show when={!isSshWorker()}>
              <p>Install the matching LeapMux build on that host, then restart the Worker daemon.</p>
            </Show>
            <Show when={isSshWorker() && !guidance()}>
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
                .
                {props.onRefresh
                  ? ' You cannot update this Worker from here. Use the CLI to update it.'
                  : ' Bring the gateway online to review the refresh options, or use the CLI.'}
              </p>
            </Show>
            <CommandSnippet
              class={workerStyles.mismatchCliRow}
              command={remediationCommand()}
              tooltip={isSshWorker()
                ? 'Copy Update Command'
                : 'Copy Restart Command'}
              testId="version-mismatch-restart-cmd"
              copyTestId="version-mismatch-copy-cmd"
            />
          </Show>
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
        <Show when={refreshAction()}>
          {refresh => (
            <button type="button" data-testid="review-ssh-refresh" onClick={() => refresh()()}>
              Refresh &amp; Restart…
            </button>
          )}
        </Show>
      </footer>
    </Dialog>
  )
}
