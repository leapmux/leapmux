import type { Component } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { BuildComparisonResult } from '~/lib/buildComparison'
import { createMemo, createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { Dialog } from '~/components/common/Dialog'
import { compareWorkerBuild } from '~/lib/buildComparison'
import { getBackendBuildInfo } from '~/lib/systemInfo'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { formatSshTargetSummary, sshHostDisplayName } from './sshHostFormat'
import * as workerStyles from './workerSection.css'
import { CopyableCliLine } from './WorkerSetupPanel'

const RESTART_WORKER_CMD = 'leapmux daemon worker restart'

const BuildComparisonGrid: Component<{ comparison: BuildComparisonResult }> = props => (
  <Show when={props.comparison.workerLabel || props.comparison.hubLabel}>
    <div class={workerStyles.mismatchVersions}>
      <span class={workerStyles.mismatchVersionLabel}>Worker</span>
      <span class={workerStyles.mismatchVersionValue}>{props.comparison.workerLabel || 'Unknown'}</span>
      <span class={workerStyles.mismatchVersionLabel}>Hub</span>
      <span class={workerStyles.mismatchVersionValue}>{props.comparison.hubLabel || 'Unknown'}</span>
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
  const comparison = createMemo(() =>
    compareWorkerBuild(
      props.entry.host.workerId
        ? workerInfoStore.workerInfo(props.entry.host.workerId)
        : null,
      getBackendBuildInfo(),
    ),
  )
  const hostName = () => sshHostDisplayName(props.entry.host)

  return (
    <ConfirmDialog
      title={`Update & restart "${hostName()}"?`}
      confirmLabel="Update & restart"
      data-testid="update-ssh-worker-dialog"
      confirmTestId="confirm-update-ssh-worker"
      cancelTestId="cancel-update-ssh-worker"
      onConfirm={() => props.onConfirm({
        refreshBinary: refreshBinary(),
      })}
      onCancel={props.onCancel}
    >
      <BuildComparisonGrid comparison={comparison()} />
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
  onClose: () => void
}

export const WorkerVersionMismatchDialog: Component<WorkerVersionMismatchDialogProps> = (props) => {
  const comparison = createMemo(() =>
    compareWorkerBuild(workerInfoStore.workerInfo(props.workerId), getBackendBuildInfo()),
  )
  const workerName = createMemo(() =>
    workerInfoStore.workerInfo(props.workerId)?.name
    || workerInfoStore.getName(props.workerId)
    || props.workerId,
  )

  return (
    <Dialog
      title="Worker version mismatch"
      data-testid="worker-version-mismatch-dialog"
      onClose={props.onClose}
    >
      <section>
        <p>
          <strong>{workerName()}</strong>
          {' is running a different LeapMux build than this Hub, which can prevent tabs from restoring.'}
        </p>
        <BuildComparisonGrid comparison={comparison()} />
        <p>Update the LeapMux binary on that host, then restart the Worker daemon:</p>
        <CopyableCliLine
          class={workerStyles.mismatchCliRow}
          command={RESTART_WORKER_CMD}
          tooltip="Copy restart command"
          testId="version-mismatch-restart-cmd"
          copyTestId="version-mismatch-copy-cmd"
        />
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
      </footer>
    </Dialog>
  )
}
