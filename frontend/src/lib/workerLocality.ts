import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'

/**
 * Whether a worker runs on THIS machine, so a path it reports specifies a
 * directory the local file manager and the local applications can open.
 *
 * The one place that answers it, because the answer controls two bridge calls
 * that are silently wrong otherwise: `revealInFileManager` and
 * `openInExternalApp` always act locally, and a workspace's repository
 * commonly lives on a remote worker where the same absolute path either does
 * not exist or -- worse -- exists and is a different directory.
 *
 * Either of two runtime facts makes a worker local:
 *
 *  - Desktop Distributed mode with an active opt-in local Worker: `workerId`
 *    matches the reactive `localWorkerId` reported by the Rust shell.
 *  - Desktop Solo mode: `localSolo` is true and the worker is the bundled
 *    `autoRegistered` Worker. A solo desktop can also hold registrations for
 *    remote machines, and those are not local.
 *
 * It lives here rather than in `~/lib/workerLiveness`, whose doc promises it
 * never probes anything beyond the `Worker` proto -- this asks the desktop
 * shell as well, through the caller.
 *
 * The caller supplies the latest capabilities from `useDesktopCapabilities`
 * (or `useLocalSolo`) and the reactive `localWorkerId` from `platformBridge`.
 *
 * The Rust shell supplies `localSolo` and `localWorkerId`. Under
 * `task dev-desktop` the webview points at http://localhost:4328, so its URL
 * cannot determine the mode.
 */
export function isLocalWorker(
  workers: readonly Worker[],
  workerId: string,
  localSolo: boolean,
  localWorkerId?: string,
): boolean {
  if (!workerId)
    return false
  if (localWorkerId && workerId === localWorkerId)
    return true
  if (!localSolo)
    return false
  return workers.find(w => w.id === workerId)?.autoRegistered === true
}
