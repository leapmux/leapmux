import type { Accessor, ParentComponent } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { createMemo, useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'

export interface OpenRegisterWorkerOptions {
  /**
   * When true, `RegisterWorkerDialog` was launched from zero-gateway SSH setup
   * and offers an explicit **Continue to SSH** action once an SSH-capable
   * gateway comes online.
   */
  returnToSsh?: boolean
}

export interface WorkerRegistry {
  /** All known Workers (online and offline), identity-stabilized across refetches. */
  workers: () => Worker[]
  /** Online Workers with SSH host management enabled (`sshHostsEnabled === true`). */
  sshGatewayWorkers: () => SshGatewayWorker[]
  /** True once the initial `listAllWorkers` fetch has settled for the current account. */
  loaded: () => boolean
  /** Formatted error from the most recent failed `listAllWorkers`, cleared on success. */
  error: () => string | null
  /** Coalesced awaitable worker-list refresh; resolves after the in-flight or queued fetch finishes. */
  refetch: () => Promise<void>
  openRegisterWorker: (opts?: OpenRegisterWorkerOptions) => void
  openConnectSsh: () => void
}

const WorkerRegistryContext = createStableContext<WorkerRegistry>('context/WorkerRegistryContext')
const MultiWorkerContext = createStableContext<Accessor<boolean>>('context/MultiWorkerContext')

export const WorkerRegistryProvider: ParentComponent<{ registry: WorkerRegistry }> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- registry is a stable handle object, not a reactive primitive
  const registry = props.registry
  // Memoized once at the provider boundary so every entity-reference consumer
  // subscribes to a boolean rather than the raw `workers()` array signal.
  const isMultiWorker = createMemo(() => registry.workers().length > 1)
  return (
    <WorkerRegistryContext.Provider value={registry}>
      <MultiWorkerContext.Provider value={isMultiWorker}>
        {props.children}
      </MultiWorkerContext.Provider>
    </WorkerRegistryContext.Provider>
  )
}

/**
 * Returns the app-level live Worker registry when mounted inside `AppShell`,
 * or `undefined` in isolated component tests.
 */
export function useWorkerRegistry(): WorkerRegistry | undefined {
  return useContext(WorkerRegistryContext)
}

/** True when the user has more than one registered Worker in the live registry. */
export function useIsMultiWorker(): boolean {
  const memo = useContext(MultiWorkerContext)
  if (memo)
    return memo()
  const registry = useWorkerRegistry()
  return (registry?.workers().length ?? 0) > 1
}
