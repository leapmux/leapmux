import { createSignal, untrack } from 'solid-js'
import { createStore, reconcile } from 'solid-js/store'

export type WorkerStreamDiagnostic
  = | 'idle'
    | 'connecting'
    | 'ready'
    | 'stalled'
    | 'key_pin_rejected'
    | 'disconnected'

/**
 * Per-Worker private event stream status and monotonic initial-bootstrap state.
 *
 * `useWorkerPrivateStreams` writes each Worker's live diagnostic status here.
 * Consumers that distinguish live stream readiness (`isReady`, which drops to
 * `false` during reconnects) from whether a Worker has completed its first
 * bootstrap in the current account session (`hasBootstrapped`, monotonic until
 * `reset`) read this store instead of lifting raw SolidJS store tuples.
 */
export function createWorkerStreamStatusStore() {
  const [statuses, setStatuses] = createStore<Record<string, WorkerStreamDiagnostic | undefined>>({})
  const [bootstrappedIds, setBootstrappedIds] = createSignal<ReadonlySet<string>>(new Set())

  return {
    /** Current diagnostic status for `workerId`, or `'idle'` when absent. Reactive. */
    status: (workerId: string): WorkerStreamDiagnostic => statuses[workerId] ?? 'idle',
    /** Whether `workerId`'s private stream is currently `'ready'`. Empty id reads ready. Reactive. */
    isReady: (workerId: string): boolean => !workerId || statuses[workerId] === 'ready',
    /**
     * Whether `workerId` has reached `'ready'` at least once during the current
     * account session. Remains `true` across subsequent reconnects until `reset`.
     */
    hasBootstrapped: (workerId: string): boolean => !workerId || bootstrappedIds().has(workerId),
    /** Update `workerId`'s live diagnostic status, recording initial bootstrap on `'ready'`. */
    setStatus: (workerId: string, next: WorkerStreamDiagnostic | undefined): void => {
      if (!workerId)
        return
      if (untrack(() => statuses[workerId]) !== next)
        setStatuses(workerId, next)
      if (next === 'ready' && !untrack(bootstrappedIds).has(workerId)) {
        setBootstrappedIds((prev) => {
          const updated = new Set(prev)
          updated.add(workerId)
          return updated
        })
      }
    },
    /** Clear all per-Worker statuses and bootstrap markers (account switch or teardown). */
    reset: (): void => {
      setStatuses(reconcile({}))
      if (untrack(bootstrappedIds).size > 0)
        setBootstrappedIds(new Set<string>())
    },
  }
}

export type WorkerStreamStatusStore = ReturnType<typeof createWorkerStreamStatusStore>
