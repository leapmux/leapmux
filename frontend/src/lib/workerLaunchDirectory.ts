import {
  hasStorageAccount,
  localStorageGet,
  localStorageSetIfChanged,
  PREFIX_LAUNCH_DIRECTORY,
} from '~/lib/browserStorage'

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
 * Persist the last directory the signed-in account launched on `workerId` in
 * account-scoped IndexedDB (`PREFIX_LAUNCH_DIRECTORY`).
 */
export function rememberLastWorkerDirectory(workerId: string, directory: string): void {
  if (!workerId || !directory || !hasStorageAccount())
    return
  localStorageSetIfChanged(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`, directory)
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
