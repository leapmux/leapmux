import type { WorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import { storageAccountId } from '~/lib/browserStorage'
import { cleanName } from '~/lib/validate'
import { workerMetaSync } from '~/lib/workerMetaSync'
import { workerInfoStore } from '~/stores/workerInfo.store'

export interface SyncRemoteWorkerNameOptions {
  workerId: string
  name: string
  online: boolean
  /** Returns false when the caller unmounted, was superseded, or switched accounts. */
  isCurrent?: () => boolean
  /** Optional `worker-meta` SyncEngine registry (defaults to shared `workerMetaSync`). */
  metaSync?: WorkerMetaSyncRegistry
}

/**
 * Persist a Worker rename via the per-Worker `worker-meta` `SyncEngine` when
 * online: `workerInfoStore` overlays the pending name at 0 ms, stale Option 1b
 * `WorkerIdentityState` echoes stay masked until `ackedClientSeq` catches up,
 * `workerInfoStore` / IndexedDB persists on commit, and rejections drop the
 * overlay automatically with no manual rollback.
 */
export async function syncRemoteWorkerName(opts: SyncRemoteWorkerNameOptions): Promise<string> {
  const cleaned = cleanName(opts.name)
  if (!cleaned)
    return ''
  const account = storageAccountId()
  const stillSameAccount = () => storageAccountId() === account
  const stillLive = () => stillSameAccount() && (opts.isCurrent?.() ?? true)

  if (!opts.online) {
    if (stillLive())
      workerInfoStore.applyIdentity(opts.workerId, cleaned)
    return cleaned
  }

  const metaSync = opts.metaSync ?? workerMetaSync
  const engine = metaSync.engineFor(opts.workerId)
  const outcome = await engine.commit({ kind: 'renameWorker', name: cleaned })
  if (outcome.kind === 'committed') {
    const finalName = typeof outcome.value === 'string' && outcome.value
      ? outcome.value
      : cleaned
    if (stillSameAccount())
      workerInfoStore.applyIdentity(opts.workerId, finalName)
    return finalName
  }

  throw outcome.reason ?? new Error('Failed to rename the Worker')
}
