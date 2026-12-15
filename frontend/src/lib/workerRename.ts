import type { WorkerMetaSyncRegistry } from '~/lib/workerPrivateEvents'
import { untrack } from 'solid-js'
import { storageAccountId } from '~/lib/browserStorage'
import { cleanName } from '~/lib/validate'
import { workerMetaSync } from '~/lib/workerPrivateEvents'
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
 * online: applies a 0 ms optimistic rename to `workerInfoStore`, suppresses
 * stale Option 1b `WorkerIdentityState` echoes until `ackedClientSeq` catches
 * up, and rolls back automatically on rejection or transport failure.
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
      workerInfoStore.applyRenamed(opts.workerId, cleaned)
    return cleaned
  }

  const metaSync = opts.metaSync ?? workerMetaSync
  const engine = metaSync.engineFor(opts.workerId)
  const previousName = untrack(() => workerInfoStore.getName(opts.workerId))
  const appliedOptimistically = stillLive()

  const commitPromise = engine.commit({ kind: 'renameWorker', name: cleaned })
  if (appliedOptimistically)
    workerInfoStore.applyRenamed(opts.workerId, cleaned)

  const outcome = await commitPromise
  if (outcome.kind === 'committed') {
    const finalName = outcome.value || cleaned
    if (stillLive() && finalName !== cleaned && metaSync.speculativeWorkerName(opts.workerId) === cleaned)
      workerInfoStore.applyRenamed(opts.workerId, finalName)
    return finalName
  }

  if (appliedOptimistically && stillSameAccount()) {
    const rollbackName = metaSync.speculativeWorkerName(opts.workerId) ?? previousName
    if (rollbackName)
      workerInfoStore.applyRenamed(opts.workerId, rollbackName)
    else
      workerInfoStore.removeName(opts.workerId)
  }
  throw outcome.reason ?? new Error('Failed to rename worker')
}
