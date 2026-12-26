import type { WorkerAppearanceValue, WorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { workerMetaSync } from '~/lib/workerMetaSync'
import { workerInfoStore } from '~/stores/workerInfo.store'

export interface SyncRemoteWorkerAppearanceOptions {
  workerId: string
  icon: string
  color: WorkerColor
  online: boolean
  /** Optional `worker-meta` SyncEngine registry (defaults to shared `workerMetaSync`). */
  metaSync?: WorkerMetaSyncRegistry
}

/**
 * Persist a Worker's icon and theme palette color via the per-Worker
 * `worker-meta` `SyncEngine`: `workerInfoStore.getAppearance()` reflects the
 * optimistic edit at 0 ms, stale Option 1b `WorkerIdentityState` echoes stay
 * masked until `ackedClientSeq` catches up, `workerInfoStore` / IndexedDB
 * persists on commit, and rejections roll back automatically.
 */
export async function syncRemoteWorkerAppearance(opts: SyncRemoteWorkerAppearanceOptions): Promise<WorkerAppearanceValue> {
  const icon = opts.icon.trim()
  if (!icon)
    throw new Error('Worker icon cannot be empty')
  if (opts.color === WorkerColor.UNSPECIFIED)
    throw new Error('Worker color is required')
  if (!opts.online)
    throw new Error('Reconnect the Worker to change its icon and color.')

  const account = storageAccountId()
  const stillSameAccount = () => storageAccountId() === account

  const metaSync = opts.metaSync ?? workerMetaSync
  const outcome = await metaSync.commitWorkerAppearance(opts.workerId, {
    icon,
    color: opts.color,
  })
  if (outcome.kind === 'committed') {
    if (stillSameAccount())
      workerInfoStore.applyIdentity(opts.workerId, outcome.value)
    return outcome.value
  }

  throw outcome.reason ?? new Error('Failed to update Worker icon and color')
}
