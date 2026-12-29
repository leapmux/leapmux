import type { Accessor } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createEffect, createMemo, createSignal, onCleanup } from 'solid-js'

/** How long the first scroll of the sidebar waits for the entries above it. */
export const ATTENTION_WAIT_MS = 2000

/**
 * Whether the first entries of Needs Attention are there. They stand above the workspaces, so one that comes after the
 * first scroll to the current tab moves this tab out of view. The entries come from the first state of each online
 * Worker, which has its prompts, and from the first questions about the memory. A slow machine holds the scroll for at
 * most 2 seconds, and without an online machine nothing comes.
 */
export function createAttentionSettled(deps: {
  workers: Accessor<readonly Worker[]>
  workersLoaded: Accessor<boolean>
  /** Whether a Worker sent its first state. */
  hasState: (workerId: string) => boolean
  memoryLoaded: Accessor<boolean>
}): Accessor<boolean> {
  const online = createMemo(() => deps.workers().filter(worker => worker.online).map(worker => worker.id))
  const [waited, setWaited] = createSignal(false)
  // A memo, so that another online Worker starts no second wait.
  const waits = createMemo(() => deps.workersLoaded() && online().length > 0)
  createEffect(() => {
    if (!waits())
      return
    const timer = setTimeout(() => setWaited(true), ATTENTION_WAIT_MS)
    onCleanup(() => clearTimeout(timer))
  })
  return () => waited() || (deps.workersLoaded() && (online().length === 0 || (online().every(deps.hasState) && deps.memoryLoaded())))
}
