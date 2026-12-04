/**
 * Persistent cache for worker system info fetched via E2EE.
 * Survives page reloads so offline workers still show last-known info.
 *
 * Reads are ASYNCHRONOUS: this is an unbounded family (one row per worker the
 * user has ever reached) on the unmirrored storage tier. `workerInfo.store`
 * holds the synchronous view its reactive readers need.
 */

import { localStorageDrop, localStorageLoad, localStorageStore, PREFIX_WORKER_INFO } from './browserStorage'

export interface WorkerInfo {
  name: string
  os: string
  arch: string
  homeDir: string
  version: string
  commitHash: string
  buildTime: string
  sshHostsEnabled?: boolean
  sshAvailable?: boolean
  /**
   * The four facts of `GetWorkerSystemInfoResponse.browser` that the UI reads:
   * whether the Worker can run a browser, whether `--browser-enabled` allows
   * Browser tabs, why it cannot run one, and the command that installs what is
   * missing. Each is absent when the Worker reported no browser section, which
   * reads as unknown, not as unavailable.
   *
   * Flat scalars rather than one nested object, so the shallow comparisons of
   * this record (`fetchWorkerInfo`, `workerProjectionsEqual`) still see a
   * change in any of them.
   */
  browserAvailable?: boolean
  browserEnabled?: boolean
  browserReason?: string
  browserInstallCommand?: string
  updatedAt: number // Date.now()
}

/** The part of a Worker's system info that says whether it can open Browser tabs. */
export type WorkerBrowserInfo = Pick<WorkerInfo, 'browserAvailable' | 'browserEnabled' | 'browserReason' | 'browserInstallCommand'>

export async function getWorkerInfo(workerId: string): Promise<WorkerInfo | null> {
  return (await localStorageLoad<WorkerInfo>(`${PREFIX_WORKER_INFO}${workerId}`)) ?? null
}

export function setWorkerInfo(workerId: string, info: WorkerInfo): void {
  localStorageStore(`${PREFIX_WORKER_INFO}${workerId}`, info)
}

export function clearWorkerInfo(workerId: string): void {
  localStorageDrop(`${PREFIX_WORKER_INFO}${workerId}`)
}
