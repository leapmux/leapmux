import type { Component } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import Check from 'lucide-solid/icons/check'
import { createMemo, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { onlineBanner } from './WorkerSetupPanel.css'

/**
 * The message that a new Worker came online, or null.
 *
 * `workers` returns undefined until the Workers of the account are known. The first list
 * after that is the baseline, so a Worker that it holds changes nothing, also when it
 * reconnects. A link can open a dialog before the list arrives.
 */
export function createWorkerArrivalMessage(workers: () => readonly Worker[] | undefined): () => string | null {
  const baseline = createMemo<ReadonlySet<string> | undefined>((previous) => {
    const list = workers()
    return list && (previous ?? new Set(list.map(w => w.id)))
  })
  return createMemo(() => {
    const known = baseline()
    const arrived = known && workers()?.find(w => w.online && !known.has(w.id))
    if (!arrived)
      return null
    const name = workerInfoStore.getName(arrived.id)
    return name
      ? `${name} is online.`
      : 'A new Worker is online.'
  })
}

/** Shows that a Worker came online. It stays until the user closes the dialog. */
export const WorkerArrivalBanner: Component<{ message: string | null }> = props => (
  <Show when={props.message}>
    {msg => (
      <div class={onlineBanner} role="status" data-testid="register-worker-online-banner">
        <Icon icon={Check} size="xs" />
        <span>{msg()}</span>
      </div>
    )}
  </Show>
)
