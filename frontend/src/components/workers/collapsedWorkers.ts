import { createAccountScopedStringSet } from '~/lib/accountScopedSignal'
import { KEY_COLLAPSED_WORKERS } from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

/**
 * Which Worker rows have their tunnel subtree collapsed, for the whole app.
 *
 * Workers default to expanded, so the persisted set stores collapsed Worker IDs
 * under `KEY_COLLAPSED_WORKERS` (IndexedDB, account-scoped). Using one
 * account-scoped signal keeps collapse state across sidebar remounts, page
 * reloads, new browser tabs, and Desktop restarts without leaking across
 * accounts.
 */

const collapsed = createAccountScopedStringSet(KEY_COLLAPSED_WORKERS)

/** Whether `workerId`'s tunnel subtree is collapsed. Reactive. */
export function isWorkerCollapsed(workerId: string): boolean {
  return collapsed.has(workerId)
}

/** Flip `workerId` between collapsed and expanded. */
export function toggleWorkerCollapsed(workerId: string): void {
  collapsed.toggle(workerId)
}

/**
 * Drop the in-memory mirror. FOR TESTS ONLY.
 *
 * A suite that swaps the storage account, or that seeds IndexedDB after this
 * module already read it, needs the next access to read again.
 */
export function resetCollapsedWorkersForTests(): void {
  collapsed.reset()
}

registerTestResetHook(resetCollapsedWorkersForTests, 'afterStorageAccount')
