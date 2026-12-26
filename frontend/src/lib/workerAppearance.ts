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
  const engine = metaSync.engineFor(opts.workerId)
  const outcome = await engine.commit({
    kind: 'updateWorkerAppearance',
    icon,
    color: opts.color,
  })
  if (outcome.kind === 'committed') {
    const val = outcome.value && typeof outcome.value === 'object'
      ? outcome.value
      : { icon, color: opts.color }
    const finalAppearance: WorkerAppearanceValue = {
      icon: val.icon || icon,
      color: val.color || opts.color,
    }
    if (stillSameAccount())
      workerInfoStore.applyIdentity(opts.workerId, finalAppearance)
    return finalAppearance
  }

  throw outcome.reason ?? new Error('Failed to update Worker icon and color')
}
