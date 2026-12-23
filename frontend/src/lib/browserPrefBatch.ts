import type { BrowserPreferences } from './browserPreferences'

/**
 * The open batch of browser-preference changes.
 *
 * A LEAF MODULE, because two modules need this state and one of them imports the other.
 * `~/lib/browserPreferences` fills the batch and writes through `~/lib/browserStorage`, and
 * `setStorageAccount` of `~/lib/browserStorage` must refuse an account move while a batch is
 * open. That guard is a direct call, not a registration that `browserPreferences` performs
 * on load: only leaf consumers import `browserPreferences`, so a registry could leave
 * the guard silently absent.
 */

/** The fields to commit when the outermost batch closes. */
let changes: BrowserPreferences | null = null

/** The changes of the open batch, or null when no batch is open. */
export function openBrowserPrefBatch(): BrowserPreferences | null {
  return changes
}

/** Whether a preference batch is open, for the storage account switch guard. */
export function browserPrefBatchOpen(): boolean {
  return changes !== null
}

/** Run `body` with a batch open, then pass the collected changes to `commit`, also when `body` throws. */
export function collectBrowserPrefChanges(body: () => void, commit: (collected: BrowserPreferences) => void): void {
  const collected: BrowserPreferences = {}
  changes = collected
  try {
    body()
  }
  finally {
    changes = null
    commit(collected)
  }
}
