import type { Component } from 'solid-js'
import type { PillOptions } from '~/components/common/pillOptions'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js'
import { workerSystem } from '~/api/workerRpc'
import { PillGroup } from '~/components/common/PillGroup'
import { Spinner } from '~/components/common/Spinner'
import { WorkerBrowserAgentPolicy } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './WorkerBrowserPolicyControl.css'

/** The choices of the policy, from the most restrictive. */
const POLICY_OPTIONS: PillOptions<WorkerBrowserAgentPolicy> = [
  { key: WorkerBrowserAgentPolicy.OFF, label: 'Off' },
  { key: WorkerBrowserAgentPolicy.ASK, label: 'Ask' },
  { key: WorkerBrowserAgentPolicy.ON, label: 'On' },
]

/** The name of a Worker as this client knows it, else its id. */
function workerName(worker: Worker): string {
  return workerInfoStore.getName(worker.id) || worker.id
}

/** One Worker and its policy. */
const WorkerPolicyRow: Component<{ worker: Worker }> = (props) => {
  // Undefined until the Worker answers.
  const [policy, setPolicy] = createSignal<WorkerBrowserAgentPolicy>()
  // The choice on its way to the Worker: the group shows it, and takes no
  // other until the Worker answers.
  const [pending, setPending] = createSignal<WorkerBrowserAgentPolicy>()
  const [error, setError] = createSignal<string>()
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  onMount(() => {
    if (!props.worker.online)
      return
    workerSystem.getWorkerBrowserPolicy(props.worker.id)
      .then((response) => {
        if (!disposed)
          setPolicy(response.agentPolicy)
      })
      .catch((err) => {
        if (!disposed)
          setError(`Cannot read the policy of this Worker: ${formatErrorMessage(err)}`)
      })
  })

  const select = (next: WorkerBrowserAgentPolicy) => {
    if (pending() !== undefined || next === policy())
      return
    setPending(next)
    setError(undefined)
    workerSystem.updateWorkerBrowserPolicy(props.worker.id, { agentPolicy: next })
      .then((response) => {
        if (!disposed)
          setPolicy(response.agentPolicy)
      })
      .catch((err) => {
        if (!disposed)
          setError(`Cannot change the policy of this Worker: ${formatErrorMessage(err)}`)
      })
      .finally(() => {
        if (!disposed)
          setPending(undefined)
      })
  }

  return (
    <div
      class={styles.row}
      data-testid="worker-browser-policy-row"
      data-worker-id={props.worker.id}
      data-online={props.worker.online
        ? 'true'
        : 'false'}
    >
      <span class={styles.name}>
        <span
          class={props.worker.online
            ? styles.dotOnline
            : styles.dotOffline}
          aria-hidden="true"
        />
        {props.worker.online
          ? workerName(props.worker)
          : `${workerName(props.worker)} (offline)`}
      </span>
      <Show
        when={props.worker.online}
        fallback={<span class={styles.note} data-testid="worker-browser-policy-unavailable">unavailable</span>}
      >
        <Show
          when={policy() !== undefined}
          fallback={(
            <Show when={!error()}>
              <Spinner size="sm" data-testid="worker-browser-policy-loading" />
            </Show>
          )}
        >
          <PillGroup
            label={`Agents may use browsers on ${workerName(props.worker)}`}
            options={POLICY_OPTIONS}
            selectedKey={pending() ?? policy()!}
            onSelect={select}
            disabled={pending() !== undefined}
            small
          />
        </Show>
      </Show>
      <Show when={error()}>
        {message => <p class={`${errorText} ${styles.rowError}`} role="alert">{message()}</p>}
      </Show>
    </div>
  )
}

/**
 * Whether agents may open and drive browser tabs, for each Worker of the
 * account, in Preferences: **Off**, **Ask**, or **On**, as a `PillGroup` per
 * online Worker. The policy lives on each Worker
 * (`Get/UpdateWorkerBrowserPolicy`), so an offline Worker shows
 * "unavailable" and no control.
 */
export const WorkerBrowserPolicyControl: Component = () => {
  // Undefined until the Hub lists them.
  const [workers, setWorkers] = createSignal<readonly Worker[]>()
  const [error, setError] = createSignal<string>()
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  onMount(() => {
    listAllWorkers()
      .then((list) => {
        if (disposed)
          return
        for (const worker of list) {
          if (worker.online)
            void workerInfoStore.fetchWorkerInfo(worker.id)
        }
        setWorkers(list)
      })
      .catch((err) => {
        if (!disposed)
          setError(`Cannot list the Workers: ${formatErrorMessage(err)}`)
      })
  })

  // The online Workers first, each group in the Hub's order.
  const ordered = createMemo(() => {
    const list = workers() ?? []
    return [
      ...list.filter(worker => worker.online),
      ...list.filter(worker => !worker.online),
    ]
  })

  return (
    <div class={styles.list} data-testid="worker-browser-policy-control">
      <Show when={error()}>
        {message => <p class={`${errorText} ${styles.rowError}`} role="alert">{message()}</p>}
      </Show>
      <Show when={workers()?.length === 0}>
        <span class={styles.note} data-testid="worker-browser-policy-no-worker">Connect a Worker to choose whether agents may use browsers on it.</span>
      </Show>
      <For each={ordered()}>
        {worker => <WorkerPolicyRow worker={worker} />}
      </For>
    </div>
  )
}
