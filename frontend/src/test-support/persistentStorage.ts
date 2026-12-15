import type { StorageAccount } from '~/lib/browserStorage'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, vi } from 'vitest'
import {
  hydrateStorageAccount,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccount,
  setStorageAccountForTests,
  storageAccountFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { TEST_USER_ID } from './testAccount'

/**
 * Give this test file a working IndexedDB, so the ASYNCHRONOUS storage tier can
 * round-trip.
 *
 * `vitest.setup.ts` deliberately installs no `indexedDB` global. The
 * SYNCHRONOUS tier needs none -- it answers from an in-memory mirror, so a
 * write and a read back in the same test never touch a database -- and a global
 * factory would hang any file that installs fake timers, because
 * fake-indexeddb's requests never complete when their timer source is frozen.
 *
 * The asynchronous tier has no mirror, so a value that has been flushed lives
 * only on disk. A test that stores one and reads it back is testing persistence
 * and therefore needs a place to persist to. Call this once at the top level of
 * such a file.
 *
 * FAKE TIMERS NEED CARE, and four files in this repo combine the two
 * successfully. fake-indexeddb schedules its request callbacks on
 * `setImmediate` (falling back to `setTimeout`), so a request only stalls when
 * the fake clock owns that timer AND nothing advances it. Either condition is
 * enough to be safe: leave `setImmediate` real (`vi.useFakeTimers({ toFake:
 * [...] })` without it, as `storageCleanup.test.ts` does), or advance the clock
 * while a request is outstanding (`chatRowHeightPersistence.test.ts`). A bare
 * `vi.useFakeTimers()` plus an `await` on a read, with no advance in between,
 * is the combination that hangs.
 */
export function useTestStorage(): void {
  beforeEach(() => {
    // Runs AFTER the global setup hook, so it is this factory the gateway
    // opens. `resetBrowserStorageForTests` drops the connection the previous
    // test cached, which points into the previous universe.
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    setStorageAccountForTests(TEST_USER_ID)
  })

  afterEach(() => {
    resetBrowserStorageForTests()
    vi.unstubAllGlobals()
  })
}

/**
 * Drop the in-memory storage mirror and re-hydrate `account` from the current
 * fake IndexedDB instance, simulating a fresh browser tab or full page reload.
 * Call inside a test suite that installed {@link useTestStorage}.
 */
export async function hydrateTestStorageAccount(
  userId = 'u-idb',
  beforeSetAccount?: () => void,
): Promise<StorageAccount> {
  const account = storageAccountFor(TEST_HUB, userId)
  await rehydrateTestStorageAccount(account, beforeSetAccount)
  return account
}

/**
 * Drop the in-memory storage mirror and re-hydrate an existing `account` from
 * IndexedDB. Runs `beforeSetAccount` after resetting browser/account state so
 * module-level caches can reset before the hydrated account becomes active.
 */
export async function rehydrateTestStorageAccount(
  account: StorageAccount,
  beforeSetAccount?: () => void,
): Promise<void> {
  resetBrowserStorageForTests()
  resetStorageAccountForTests()
  beforeSetAccount?.()
  await hydrateStorageAccount(account)
  setStorageAccount(account)
}
