import type { HubUserId } from '~/lib/browserStorage'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'

export { TEST_HUB }

/**
 * The identity the whole unit suite runs as, for both the layout bridge and the
 * storage namespace (`vitest.setup.ts` signs in as this, and passes no `userId`
 * to `installTestLayoutBridge` so that both halves take this one value).
 *
 * The RAW Hub user id. The stored account is the composed pair around it
 * (`TEST_ACCOUNT`), because `setStorageAccountForTests` composes at the writer:
 * one value cannot stand for both domains any more.
 *
 * Alphanumeric on purpose, so that it reads in a stored key exactly as a real
 * hub id does: ids are 48-character nanoids over `[A-Za-z0-9]`
 * (`internal/util/id`), which `accountStorageKey`'s percent-encoding leaves
 * byte-identical.
 */
export const TEST_USER_ID = 'usertest' as HubUserId

/**
 * The composed storage account the suite's keys resolve under:
 * `storageAccountFor(TEST_HUB, TEST_USER_ID)`, what `setStorageAccountForTests`
 * composes from `TEST_USER_ID`. Use this value for tests that need the storage namespace.
 * Use `TEST_USER_ID` for tests that need the raw Hub identity.
 */
export const TEST_ACCOUNT = storageAccountFor(TEST_HUB, TEST_USER_ID)
