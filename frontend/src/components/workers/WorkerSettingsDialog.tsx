import type { Component } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { Show } from 'solid-js'
import { workerClient } from '~/api/clients'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { Spinner } from '~/components/common/Spinner'
import { useDialogSubmit } from '~/hooks/useDialogSubmit'
import { formatErrorMessage } from '~/lib/errors'
import { errorText } from '~/styles/shared.css'
import { createWorkerRemoval, WorkerRemovalWarnings } from './workerRemoval'
import * as styles from './WorkerSettingsDialog.css'

interface WorkerSettingsDialogProps {
  worker: Worker
  onClose: () => void
  onDeregistered: () => void
}

export const WorkerSettingsDialog: Component<WorkerSettingsDialogProps> = (props) => {
  const removal = createWorkerRemoval(() => props.worker.id)
  const { submitting, error: deregisterError, setError, run } = useDialogSubmit({
    onError: (err) => {
      if (!removal.isRefusal(err))
        setError(formatErrorMessage(err, 'Failed to deregister the Worker'))
    },
  })

  const handleDeregister = () => {
    void run(async () => {
      await workerClient.deregisterWorker({ workerId: props.worker.id, acceptLastCopy: removal.accepted() })
      props.onDeregistered()
    })
  }

  return (
    <Dialog title="Deregister Worker" busy={submitting.loading()} data-testid="worker-settings-dialog" onClose={() => props.onClose()}>
      <section>
        <div class={styles.description}>
          Are you sure you want to deregister this Worker?
        </div>
        <div class={styles.warning} data-testid="deregister-warning">
          This stops every agent and terminal on this Worker. This action cannot be undone.
        </div>
        <WorkerRemovalWarnings removal={removal} busy={submitting.loading()} />
        <Show when={deregisterError()}>
          <div class={errorText}>{deregisterError()}</div>
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={submitting.loading()} onClick={() => props.onClose()} data-testid="deregister-cancel">
          Cancel
        </button>
        <button type="button" data-variant="danger" onClick={() => handleDeregister()} disabled={submitting.loading() || removal.blocked()} data-testid="deregister-confirm">
          <Show when={submitting.loading()}><Spinner /></Show>
          {submitting.loading()
            ? 'Deregistering…'
            : 'Deregister'}
        </button>
      </footer>
    </Dialog>
  )
}
