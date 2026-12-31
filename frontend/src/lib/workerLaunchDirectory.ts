import { createSignal } from 'solid-js'
import {
  hasStorageAccount,
  localStorageGet,
  localStorageSetIfChanged,
  onStorageAccountChange,
  PREFIX_LAUNCH_DIRECTORY,
  PREFIX_RECENT_LAUNCH_DIRECTORIES,
} from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

/** Maximum number of recently launched directories retained per Worker. */
export const MAX_RECENT_WORKER_DIRECTORIES = 5

const [recentRevision, setRecentRevision] = createSignal(0)
const bumpRecentRevision = () => setRecentRevision(n => n + 1)

// `onStorageAccountChange` also delivers `'deleted'` events, so one listener
// covers both account switches and account data deletion. Re-register on a
// stable function reference in reads and test resets because
// `resetStorageAccountForTests()` clears `accountListeners`.
onStorageAccountChange(bumpRecentRevision)
registerTestResetHook(() => {
  onStorageAccountChange(bumpRecentRevision)
  bumpRecentRevision()
})

/**
 * Read the last directory the signed-in account launched on `workerId`, or
 * `undefined` when none is stored or no storage account is active.
 */
export function readLastWorkerDirectory(workerId: string): string | undefined {
  if (!workerId || !hasStorageAccount())
    return undefined
  const stored = localStorageGet<unknown>(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`)
  return typeof stored === 'string' && stored.length > 0
    ? stored
    : undefined
}

/**
 * Read the recently chosen launch directories for `workerId` (most recent
 * first), falling back to the remembered last directory when it is not yet in
 * the list.
 */
export function readRecentWorkerDirectories(workerId: string): string[] {
  onStorageAccountChange(bumpRecentRevision)
  recentRevision()
  if (!workerId || !hasStorageAccount())
    return []
  const stored = localStorageGet<unknown>(`${PREFIX_RECENT_LAUNCH_DIRECTORIES}${workerId}`)
  const result: string[] = []
  const seen = new Set<string>()
  if (Array.isArray(stored)) {
    for (const item of stored) {
      if (typeof item === 'string' && item.length > 0 && !seen.has(item)) {
        seen.add(item)
        result.push(item)
        if (result.length >= MAX_RECENT_WORKER_DIRECTORIES)
          return result
      }
    }
  }
  const last = readLastWorkerDirectory(workerId)
  if (last && !seen.has(last) && result.length < MAX_RECENT_WORKER_DIRECTORIES)
    result.push(last)
  return result
}

/**
 * Record `directory` at the front of the per-Worker recent launch directories
 * list in account-scoped IndexedDB (`PREFIX_RECENT_LAUNCH_DIRECTORIES`).
 */
export function rememberRecentWorkerDirectory(workerId: string, directory: string): void {
  if (!workerId || !directory || !hasStorageAccount())
    return
  const next = [
    directory,
    ...readRecentWorkerDirectories(workerId).filter(dir => dir !== directory),
  ].slice(0, MAX_RECENT_WORKER_DIRECTORIES)
  localStorageSetIfChanged(`${PREFIX_RECENT_LAUNCH_DIRECTORIES}${workerId}`, next)
  bumpRecentRevision()
}

/**
 * Persist the last directory the signed-in account launched on `workerId` in
 * account-scoped IndexedDB (`PREFIX_LAUNCH_DIRECTORY`) and promote it in the
 * Worker's recent launch directories list.
 */
export function rememberLastWorkerDirectory(workerId: string, directory: string): void {
  if (!workerId || !directory || !hasStorageAccount())
    return
  localStorageSetIfChanged(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`, directory)
  rememberRecentWorkerDirectory(workerId, directory)
}

/**
 * Resolve the default directory for `workerId`: prefer the Worker's remembered
 * last launch directory, falling back to `homeDir` when none is stored.
 */
export function resolveDefaultWorkerDirectory(workerId: string, homeDir?: string): string {
  if (!workerId)
    return ''
  return readLastWorkerDirectory(workerId) ?? (homeDir || '')
}
