import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { accountStorageKey, KEY_KEY_PINS, KEY_KEY_PINS_REMOVAL_REVISION, parseStoredKey, storageAccountFor } from '../../../src/lib/browserStorage'
import { IDB_NATIVE_SCHEMA_VERSION, IDB_TRUST_DATABASE_NAME } from '../../../src/lib/idb'

/**
 * The browser-storage databases, as an E2E spec reaches them.
 *
 * The `leapmux:` key family lives in IndexedDB (see `~/lib/browserStorage`), so
 * a spec that seeds or asserts one talks to a database rather than to
 * localStorage. The functions here hold the ONLY `page.evaluate` bodies in the
 * suite that open the database of that family, so a change to its layout has
 * one place to land. Another database of the app, the render cache, is not
 * here: `clearStoredRenders` (chatScrollStability.ts) empties it.
 *
 * Key-value reads open the current version and abort creation if the database
 * is absent. A seed can initialize the database at the app's declared native
 * version. `databaseStores` and `countRows` probe other databases as well.
 *
 * The composed key comes from the app's own `accountStorageKey`, never spelled
 * out here: a literal is what went stale the moment the layout changed.
 */

const DB_NAME = 'leapmux-kv'
const TABLE = 'entries'

function databaseForStoredKey(storedKey: string): string {
  const parsed = parseStoredKey(storedKey)
  return parsed?.scope === 'account'
    && (parsed.name === KEY_KEY_PINS || parsed.name === KEY_KEY_PINS_REMOVAL_REVISION)
    ? IDB_TRUST_DATABASE_NAME
    : DB_NAME
}

/** One stored row, as the gateway writes it. */
export interface StoredEntry {
  v: unknown
  /** Expiration, in epoch milliseconds. */
  e: number
}

/** The row at `storedKey`, or null. */
export async function readEntry(page: Page, storedKey: string): Promise<StoredEntry | null> {
  return page.evaluate(([dbName, table, key]) => new Promise<StoredEntry | null>((resolve) => {
    const request = indexedDB.open(dbName)
    request.onerror = () => resolve(null)
    request.onupgradeneeded = () => request.transaction?.abort()
    request.onsuccess = () => {
      const db = request.result
      if (!db.objectStoreNames.contains(table)) {
        db.close()
        resolve(null)
        return
      }
      const get = db.transaction(table, 'readonly').objectStore(table).get(key)
      get.onerror = () => {
        db.close()
        resolve(null)
      }
      get.onsuccess = () => {
        const row = get.result as { v: unknown, e: number } | undefined
        db.close()
        resolve(row === undefined
          ? null
          : { v: row.v, e: row.e })
      }
    }
  }), [
    databaseForStoredKey(storedKey),
    TABLE,
    storedKey,
  ] as const)
}

/**
 * Let the checkpoint read finish before sign-in consumes the synchronous
 * mirror. Both transactions perform their normal reads. If hydration finishes
 * first, defer its completion event until the checkpoint promise can resolve.
 */
export function holdStorageHydrationUntilCheckpointRead(page: Page, checkpointKey: string, hydrationKey: string) {
  return page.addInitScript(({ checkpointKey, hydrationKey }) => {
    const get = IDBObjectStore.prototype.get
    let checkpointReady = false
    let hydration: IDBTransaction | undefined
    IDBObjectStore.prototype.get = function (query) {
      const result = get.call(this, query)
      const transaction = this.transaction
      if (query === checkpointKey) {
        transaction.addEventListener('complete', () => {
          // Let the completion handler and the app's promise chain run before
          // releasing the independent hydration transaction.
          requestAnimationFrame(() => {
            checkpointReady = true
            hydration?.dispatchEvent(new Event('complete'))
          })
        }, { once: true })
      }
      if (query === hydrationKey) {
        transaction.addEventListener('complete', (event) => {
          if (checkpointReady)
            return
          event.stopImmediatePropagation()
          hydration = transaction
        }, { capture: true, once: true })
      }
      return result
    }
  }, { checkpointKey, hydrationKey })
}

/**
 * Replace the row at `storedKey`.
 *
 * Create the declared store when seeding an unopened database. The helper
 * refuses a version change to an existing database.
 */
export async function writeEntry(page: Page, storedKey: string, value: unknown, expiresAt: number): Promise<void> {
  await page.evaluate(([dbName, version, table, key, v, e]) => new Promise<void>((resolve, reject) => {
    const request = indexedDB.open(dbName, version)
    request.onerror = () => reject(request.error ?? new Error(`Could not open ${dbName}.`))
    request.onblocked = () => reject(new Error(`The open of ${dbName} is blocked.`))
    request.onupgradeneeded = (event) => {
      if (event.oldVersion !== 0) {
        request.transaction?.abort()
        return
      }
      request.result.createObjectStore(table, { keyPath: 'k' }).createIndex('e', 'e')
    }
    request.onsuccess = () => {
      const db = request.result
      if (!db.objectStoreNames.contains(table)) {
        db.close()
        reject(new Error(`The database ${dbName} has no object store ${table}.`))
        return
      }
      let tx: IDBTransaction
      try {
        tx = db.transaction(table, 'readwrite')
        tx.objectStore(table).put({ k: key, v, e })
      }
      catch (err) {
        db.close()
        reject(err)
        return
      }
      tx.oncomplete = () => {
        db.close()
        resolve()
      }
      tx.onabort = () => {
        db.close()
        reject(tx.error ?? new Error(`Could not write ${key}.`))
      }
    }
  }), [
    databaseForStoredKey(storedKey),
    IDB_NATIVE_SCHEMA_VERSION,
    TABLE,
    storedKey,
    value,
    expiresAt,
  ] as const)
}

/** Every stored key, sorted. For a spec asserting which keys exist at all. */
export async function storageKeys(page: Page): Promise<string[]> {
  const [ordinary, trust] = await Promise.all([
    storageKeysFromDatabase(page, DB_NAME),
    storageKeysFromDatabase(page, IDB_TRUST_DATABASE_NAME),
  ])
  return [
    ...ordinary,
    ...trust,
  ].sort()
}

async function storageKeysFromDatabase(page: Page, dbName: string): Promise<string[]> {
  return page.evaluate(([name, table]) => new Promise<string[]>((resolve) => {
    const request = indexedDB.open(name)
    request.onerror = () => resolve([])
    request.onupgradeneeded = () => request.transaction?.abort()
    request.onsuccess = () => {
      const db = request.result
      if (!db.objectStoreNames.contains(table)) {
        db.close()
        resolve([])
        return
      }
      const keys = db.transaction(table, 'readonly').objectStore(table).getAllKeys()
      keys.onerror = () => {
        db.close()
        resolve([])
      }
      keys.onsuccess = () => {
        db.close()
        resolve((keys.result as string[]).slice().sort())
      }
    }
  }), [dbName, TABLE] as const)
}

/**
 * Delete the row at each key of `storedKeys` in one transaction, and resolve the number of rows that it deleted. A
 * key that holds no row deletes nothing and does not count.
 *
 * Rejects when the database or its `entries` store is absent. In that case a
 * zero count would hide that the caller never reached the store it meant to clean.
 */
export async function deleteEntries(page: Page, storedKeys: readonly string[]): Promise<number> {
  if (storedKeys.length === 0)
    return deleteEntriesFromDatabase(page, DB_NAME, [])
  const groups = new Map<string, string[]>()
  for (const key of storedKeys) {
    const database = databaseForStoredKey(key)
    const keys = groups.get(database) ?? []
    keys.push(key)
    groups.set(database, keys)
  }
  let deleted = 0
  for (const [database, keys] of groups)
    deleted += await deleteEntriesFromDatabase(page, database, keys)
  return deleted
}

async function deleteEntriesFromDatabase(page: Page, dbName: string, storedKeys: readonly string[]): Promise<number> {
  return page.evaluate(([dbName, table, keys]) => new Promise<number>((resolve, reject) => {
    const request = indexedDB.open(dbName)
    let missingDatabase = false
    const missingStore = () => new Error(`the database ${dbName} has no object store ${table}`)
    request.onerror = () => reject(missingDatabase
      ? missingStore()
      : new Error(`could not open ${dbName}`))
    request.onupgradeneeded = () => {
      missingDatabase = true
      request.transaction?.abort()
    }
    request.onsuccess = () => {
      const db = request.result
      if (!db.objectStoreNames.contains(table)) {
        db.close()
        reject(missingStore())
        return
      }
      let deleted = 0
      const tx = db.transaction(table, 'readwrite')
      const entries = tx.objectStore(table)
      for (const key of keys) {
        // The requests of one transaction run in order, so the count reads the row before the delete removes it.
        const count = entries.count(key)
        count.onsuccess = () => {
          deleted += count.result
        }
        entries.delete(key)
      }
      tx.oncomplete = () => {
        db.close()
        resolve(deleted)
      }
      // A failed request aborts the transaction. So this handler covers a failed request, and also an abort that no
      // request caused.
      tx.onabort = () => {
        db.close()
        reject(new Error(`could not delete from ${table}`))
      }
    }
  }), [dbName, TABLE, storedKeys] as const)
}

/** Delete the whole database, so a spec can prove nothing in it holds a session. */
export async function deleteStorageDatabase(page: Page): Promise<void> {
  for (const database of [DB_NAME, IDB_TRUST_DATABASE_NAME]) {
    await page.evaluate(dbName => new Promise<void>((resolve, reject) => {
      const request = indexedDB.deleteDatabase(dbName)
      request.onsuccess = () => resolve()
      request.onerror = () => reject(request.error ?? new Error(`could not delete ${dbName}`))
      request.onblocked = () => reject(new Error(`deleting ${dbName} is blocked by an open connection`))
    }), database)
  }
}

/**
 * The object stores `dbName` holds, sorted, or null when the database does not
 * exist.
 *
 * Open without a version and abort creation when the database is absent.
 */
export async function databaseStores(page: Page, dbName: string): Promise<string[] | null> {
  return page.evaluate(name => new Promise<string[] | null>((resolve) => {
    const request = indexedDB.open(name)
    request.onerror = () => resolve(null)
    request.onupgradeneeded = () => request.transaction?.abort()
    request.onsuccess = () => {
      const db = request.result
      const stores = Array.from(db.objectStoreNames).sort()
      db.close()
      resolve(stores)
    }
  }), dbName)
}

/**
 * The number of rows in the object store `store` of `dbName`, or null when the database or the store does not exist,
 * or when the read fails.
 *
 * Versionless like `databaseStores`, and it also undoes its own creation of an absent database. A spec polls it,
 * because the app writes these rows off the interaction path.
 */
export async function countRows(page: Page, dbName: string, store: string): Promise<number | null> {
  return page.evaluate(([name, storeName]) => new Promise<number | null>((resolve) => {
    const request = indexedDB.open(name)
    let created = false
    request.onerror = () => resolve(null)
    request.onupgradeneeded = () => {
      created = true
    }
    request.onsuccess = () => {
      const db = request.result
      if (created) {
        db.close()
        // Undo the probe's own creation, so the app still finds no database.
        indexedDB.deleteDatabase(name)
        resolve(null)
        return
      }
      if (!db.objectStoreNames.contains(storeName)) {
        db.close()
        resolve(null)
        return
      }
      const count = db.transaction(storeName, 'readonly').objectStore(storeName).count()
      count.onerror = () => {
        db.close()
        resolve(null)
      }
      count.onsuccess = () => {
        db.close()
        resolve(count.result)
      }
    }
  }), [dbName, store] as const)
}

/**
 * Wait until a stored row whose key starts with `prefix` holds a value that `accept` takes.
 *
 * The app writes a row through a debounce and a write queue, so the row can land after the interaction returns. A
 * fixed sleep cannot account for a busy host, so poll the rows. Build `prefix` with `accountStorageKey` and match
 * with `startsWith`: a regular expression would read the metacharacters of a key.
 */
export async function waitForStoredEntry(
  page: Page,
  prefix: string,
  accept: (value: unknown) => boolean,
  message: string,
): Promise<void> {
  if (prefix === '')
    throw new Error('waitForStoredEntry requires a nonempty key prefix, because every stored key matches an empty one.')
  await expect.poll(async () => {
    for (const key of await storageKeys(page)) {
      if (!key.startsWith(prefix))
        continue
      const row = await readEntry(page, key)
      if (row !== null && accept(row.v))
        return true
    }
    return false
  }, message).toBe(true)
}

/** Every key in one Web Storage area, sorted. */
export async function webStorageKeys(page: Page, area: 'local' | 'session'): Promise<string[]> {
  return page.evaluate((which) => {
    const store = which === 'local'
      ? localStorage
      : sessionStorage
    const keys: string[] = []
    for (let i = 0; i < store.length; i++) {
      const key = store.key(i)
      if (key !== null)
        keys.push(key)
    }
    return keys.sort()
  }, area)
}

// A restricted operation may verify an existing pin only. Wait for ordinary
// Worker discovery to finish its handshake on this device.
export async function waitForWorkerPin(page: Page, hub: { hubUrl: string, adminUserId: string }, workerId: string) {
  const account = storageAccountFor(new URL(hub.hubUrl).origin, hub.adminUserId)
  const key = accountStorageKey(account, KEY_KEY_PINS)
  await expect.poll(async () => {
    const pins = (await readEntry(page, key))?.v
    return !!pins && Object.hasOwn(pins, workerId)
  }, 'ordinary Worker discovery verified the selected key').toBe(true)
}
