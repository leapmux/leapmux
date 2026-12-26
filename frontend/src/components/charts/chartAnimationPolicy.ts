// Session-scoped entrance animation policy for virtualized chat and inline
// artifact charts.
//
// Each chart key animates once on its first visible appearance per session,
// skips entrance replay on scroll remount, never consumes its key during hidden
// premeasurement, and clears automatically on account switch or account data
// deletion.

import { onStorageAccountChange } from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

const MAX_SEEN_ENTRIES = 1024

const seen = new Set<string>()

function clearSeen(): void {
  seen.clear()
}

// Single subscription: `onStorageAccountChange` fires on both account switch
// (`'adopted'`) and account data deletion (`'deleted'`).
onStorageAccountChange(clearSeen)

// `vitest.setup.ts` calls `resetStorageAccountForTests()` between tests, which
// clears `accountListeners`; re-registering the stable `clearSeen` callback
// after storage account reset keeps the listener active without duplicates.
registerTestResetHook(() => {
  clearSeen()
  onStorageAccountChange(clearSeen)
}, 'afterStorageAccount')

/**
 * Claim the one-time entrance animation for `sessionKey`.
 *
 * - Returns `false` in `premeasureMode` without consuming `sessionKey`.
 * - Returns `true` unconditionally when `sessionKey` is `undefined` (standalone views).
 * - Otherwise returns `true` the first time `sessionKey` is seen (evicting the
 *   oldest entry past 1024 keys) and `false` on every subsequent remount.
 */
export function claimChartEntrance(
  sessionKey: string | undefined,
  opts?: { premeasureMode?: boolean | undefined },
): boolean {
  if (opts?.premeasureMode === true)
    return false
  if (sessionKey === undefined)
    return true
  if (seen.has(sessionKey)) {
    seen.delete(sessionKey)
    seen.add(sessionKey)
    return false
  }
  if (seen.size >= MAX_SEEN_ENTRIES) {
    const oldest = seen.values().next().value
    if (oldest !== undefined)
      seen.delete(oldest)
  }
  seen.add(sessionKey)
  return true
}

/** Clear all claimed entrance keys. For tests only. */
export function _resetChartEntranceHistoryForTest(): void {
  seen.clear()
}
