import type { ParentComponent } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'

export interface OpenRegisterWorkerOptions {
  /**
   * When true, `RegisterWorkerDialog` was launched from zero-gateway SSH setup
   * and offers an explicit **Continue to SSH** action once an SSH-capable
   * gateway comes online.
   */
  returnToSsh?: boolean
  /** The code of the link that `leapmux daemon worker register` printed. */
  approvalCode?: string | undefined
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

export const WorkerRegistryProvider: ParentComponent<{ registry: WorkerRegistry }> = (props) => {
  // eslint-disable-next-line solid/reactivity -- registry is a stable handle object, not a reactive primitive
  const registry = props.registry
  return (
    <WorkerRegistryContext.Provider value={registry}>
      {props.children}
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
