import type { Component } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { Dialog } from '~/components/common/Dialog'
import { CommandStep } from './CommandStep'
import * as styles from './RegisterWorkerDialog.css'
import { RegistrationApproval } from './RegistrationApproval'
import { createWorkerArrivalMessage, WorkerArrivalBanner } from './workerArrival'
import { START_COMMAND } from './workerRegistrationCommands'

interface ApproveWorkerDialogProps {
  /** The code of the link. */
  code: string
  /** The live Workers of the account, or undefined until they are known. */
  workers: readonly Worker[] | undefined
  onClose: () => void
}

/**
 * Opens for the link that `leapmux daemon worker register` printed. The user already ran
 * the command on the machine then, so the dialog offers no other way to add a machine.
 */
export const ApproveWorkerDialog: Component<ApproveWorkerDialogProps> = (props) => {
  const arrivalMessage = createWorkerArrivalMessage(() => props.workers)
  return (
    <Dialog title="Register Worker" class={styles.dialog} onClose={props.onClose}>
      <section class={styles.body}>
        <WorkerArrivalBanner message={arrivalMessage()} />
        <div class={styles.steps}>
          <div class={styles.step}>
            <p class={styles.stepTitle}>Approve the code that your machine shows.</p>
            <RegistrationApproval initialCode={props.code} />
          </div>
          <CommandStep title="Then start the Worker." command={START_COMMAND} copyLabel="Copy the Start Command" testId="start-command" />
        </div>
      </section>
      <footer class={styles.footer}>
        <button type="button" class="outline" onClick={() => props.onClose()}>
          {arrivalMessage()
            ? 'Close'
            : 'Cancel'}
        </button>
      </footer>
    </Dialog>
  )
}
