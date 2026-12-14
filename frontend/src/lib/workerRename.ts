import { workerSystem } from '~/api/workerRpc'
import { storageAccountId } from '~/lib/browserStorage'
import { cleanName } from '~/lib/validate'
import { workerInfoStore } from '~/stores/workerInfo.store'

export interface SyncRemoteWorkerNameOptions {
  workerId: string
  name: string
  online: boolean
  /** Returns false when the caller unmounted, was superseded, or switched accounts. */
  isCurrent?: () => boolean
}

/**
 * Persist a Worker rename via `WorkerSystemService.RenameWorker` when online,
 * then update `workerInfoStore` if the same storage account and caller scope
 * are still active.
 */
export async function syncRemoteWorkerName(opts: SyncRemoteWorkerNameOptions): Promise<string> {
  const cleaned = cleanName(opts.name)
  if (!cleaned)
    return ''
  const account = storageAccountId()
  const stillLive = () => storageAccountId() === account && (opts.isCurrent?.() ?? true)

  if (!opts.online) {
    if (stillLive())
      workerInfoStore.applyRenamed(opts.workerId, cleaned)
    return cleaned
  }
  const resp = await workerSystem.renameWorker(opts.workerId, { name: cleaned })
  const finalName = resp.name || cleaned
  if (stillLive())
    workerInfoStore.applyRenamed(opts.workerId, finalName)
  return finalName
}
