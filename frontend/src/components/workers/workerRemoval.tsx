import type { Accessor, Component } from 'solid-js'
import { createEffect, createMemo, createSignal, on, Show } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { createLogger } from '~/lib/logger'
import { rpcErrorReason } from '~/lib/rpcErrorReason'
import { accountStore } from '~/stores/accountStore.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { warningBanner } from '~/styles/shared.css'
import * as styles from './workerRemoval.css'
import { removalCheckbox } from './workerSection.css'

const log = createLogger('workerRemoval')

export interface WorkerRemoval {
  readonly workerId: Accessor<string | undefined>
  /** The Hub refuses this removal without a confirmation, because no other machine has a copy. */
  readonly onlyCopy: Accessor<boolean>
  readonly accepted: Accessor<boolean>
  readonly setAccepted: (accepted: boolean) => void
  /** How many changes the machine did not send yet. 0 for an offline machine, which nobody can ask. */
  readonly unsentChanges: Accessor<number>
  /** The button of the dialog is off until the user confirms the loss. */
  readonly blocked: Accessor<boolean>
  /**
   * Whether an error of the removal is the refusal of the only copy. The dialog then shows the
   * warning in place of the error, because no machine that is online could say this before.
   */
  readonly isRefusal: (err: unknown) => boolean
}

/**
 * What the removal of a Worker loses. Both dialogs that deregister a Worker use it. The Hub
 * decides whether a machine has the only copy, so no rule stands here.
 */
export function createWorkerRemoval(selected: Accessor<string | undefined>): WorkerRemoval {
  // A memo, because each update of the machines gives a new object of the same one, and the effect drops the confirmation.
  const workerId = createMemo(selected)
  const [onlyCopy, setOnlyCopy] = createSignal(false)
  const [accepted, setAccepted] = createSignal(false)

  createEffect(on(workerId, (id) => {
    setOnlyCopy(false)
    setAccepted(false)
    if (!id || !accountStore.source())
      return
    // The Hub tells no machine that another one got its copy, so the last answer of the source can be old. The source
    // waits for the Hub for at most two seconds.
    accountStore.call(source => workerPrivate.getAccountStore(source, { refresh: true })).then((resp) => {
      if (workerId() === id && resp.machines.some(machine => machine.workerId === id && machine.onlyCopy))
        setOnlyCopy(true)
    }).catch((err: unknown) => log.debug('nobody could say whether the machine has the only copy', err))
  }))

  return {
    workerId,
    onlyCopy,
    accepted,
    setAccepted,
    unsentChanges: () => accountStore.levels().get(workerId() ?? '')?.waitingChanges ?? 0,
    blocked: () => onlyCopy() && !accepted(),
    isRefusal: (err) => {
      if (rpcErrorReason(err) !== RpcErrorReason.LAST_ACCOUNT_COPY)
        return false
      setOnlyCopy(true)
      setAccepted(false)
      return true
    },
  }
}

function unsentChangesText(count: number): string {
  return count === 1
    ? '1 change on this machine did not reach your other machines. It is lost for them.'
    : `${count} changes on this machine did not reach your other machines. They are lost for them.`
}

/** The warnings of a removal, and the checkbox that accepts the loss of the only copy. */
export const WorkerRemovalWarnings: Component<{ removal: WorkerRemoval, busy: boolean }> = (props) => {
  const name = () => workerInfoStore.getName(props.removal.workerId() ?? '') || 'this machine'
  return (
    <Show when={props.removal.unsentChanges() > 0 || props.removal.onlyCopy()}>
      <div class={styles.warnings}>
        <Show when={props.removal.unsentChanges() > 0}>
          <p class={warningBanner} role="status" data-testid="removal-unsent-changes">
            {unsentChangesText(props.removal.unsentChanges())}
          </p>
        </Show>
        <Show when={props.removal.onlyCopy()}>
          <p class={warningBanner} role="status" data-testid="removal-only-copy">
            {`Only ${name()} keeps the titles of your workspaces and the shared memory. After the removal, they come back only when you register ${name()} again. To keep them, add another machine first, and wait until it has its copy.`}
          </p>
          <label class={removalCheckbox}>
            <input
              type="checkbox"
              data-testid="removal-accept-only-copy"
              checked={props.removal.accepted()}
              disabled={props.busy}
              onChange={e => props.removal.setAccepted(e.currentTarget.checked)}
            />
            <span>Remove the only copy</span>
          </label>
        </Show>
      </div>
    </Show>
  )
}
