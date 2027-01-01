import { onStorageAccountChange, storageAccountId } from '~/lib/browserStorage'

/**
 * Coordinates an in-memory cache with the active storage account so switching
 * accounts clears cached entries immediately and synchronous reads/writes
 * before listener dispatch still observe a clean cache.
 */
export function createAccountScopedCache(reset: () => void): {
  sync: () => void
  clear: () => void
} {
  let cachedAccount = storageAccountId()
  const clear = () => {
    reset()
    cachedAccount = storageAccountId()
  }
  const sync = () => {
    const current = storageAccountId()
    if (current !== cachedAccount)
      clear()
  }
  onStorageAccountChange(clear)
  return { sync, clear }
}
