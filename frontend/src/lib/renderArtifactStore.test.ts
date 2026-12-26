import type { ArtifactNamespace } from './renderArtifactStore'
import { IDBFactory, IDBIndex, IDBObjectStore } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { storageAccountFor } from './browserStorage'
import {
  _resetArtifactStoreForTest,
  ARTIFACT_TTL_MS,
  getArtifact,
  isArtifactStoreAvailable,
  putArtifact,
  resumeRenderArtifactStoreAfterReset,
  setArtifactOwner,
  suspendRenderArtifactStoreForReset,
  sweepArtifacts,
} from './renderArtifactStore'

// Mirrors the store's internal schema — used to tamper with records the way a
// digest collision or on-disk corruption would, and to count the records without
// the owner check of the store.
const DB_NAME = 'leapmux-render-cache'
const STORE_NAME = 'artifacts'

const alice = storageAccountFor('https://hub.example.com', 'alice')
const bob = storageAccountFor('https://hub.example.com', 'bob')

/** The namespace that every test without an account of its own reads and writes. */
const ns: ArtifactNamespace = { account: alice, name: 'ns' }

function openRaw(): Promise<IDBDatabase> {
  return new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open(DB_NAME)
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error)
  })
}

/** How many artifacts are on disk, whoever owns them. */
async function countArtifacts(): Promise<number> {
  const db = await openRaw()
  const count = await new Promise<number>((resolve, reject) => {
    const req = db.transaction(STORE_NAME).objectStore(STORE_NAME).count()
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error)
  })
  db.close()
  return count
}

async function tamperAllSources(newSource: string): Promise<void> {
  const db = await openRaw()
  await new Promise<void>((resolve, reject) => {
    const store = db.transaction(STORE_NAME, 'readwrite').objectStore(STORE_NAME)
    const cursorReq = store.openCursor()
    cursorReq.onsuccess = () => {
      const cursor = cursorReq.result
      if (!cursor) {
        resolve()
        return
      }
      cursor.update({ ...(cursor.value as Record<string, unknown>), source: newSource })
      cursor.continue()
    }
    cursorReq.onerror = () => reject(cursorReq.error)
  })
  db.close()
}

describe('renderArtifactStore', () => {
  beforeEach(async () => {
    // A FRESH IndexedDB universe per test; the store must re-open against it.
    vi.stubGlobal('indexedDB', new IDBFactory())
    _resetArtifactStoreForTest()
    await setArtifactOwner(alice)
  })

  afterEach(() => {
    _resetArtifactStoreForTest()
    vi.unstubAllGlobals()
  })

  it('stores and reads a render artifact and misses on unknown sources', async () => {
    await putArtifact(ns, 'source-text', '<p>html</p>')
    await expect(getArtifact(ns, 'source-text')).resolves.toBe('<p>html</p>')
    await expect(getArtifact(ns, 'other-text')).resolves.toBeUndefined()
  })

  it('separates namespaces for the same source', async () => {
    await putArtifact({ account: alice, name: 'md@1' }, 'shared', 'markdown-value')
    await putArtifact({ account: alice, name: 'tok@1' }, 'shared', { styles: [], lines: [] })
    await expect(getArtifact({ account: alice, name: 'md@1' }, 'shared')).resolves.toBe('markdown-value')
    await expect(getArtifact({ account: alice, name: 'tok@1' }, 'shared')).resolves.toEqual({ styles: [], lines: [] })
    await expect(getArtifact({ account: alice, name: 'md@2' }, 'shared')).resolves.toBeUndefined() // fingerprint bump orphans
  })

  it('refuses a record whose stored source does not match (digest collision / corruption)', async () => {
    await putArtifact(ns, 'the-real-source', 'value')
    await tamperAllSources('some-other-source')
    await expect(getArtifact(ns, 'the-real-source')).resolves.toBeUndefined()
  })

  describe('owner', () => {
    it('keeps the artifacts when the same account is the owner again', async () => {
      await putArtifact(ns, 'text', 'value')
      await setArtifactOwner(alice)
      await expect(getArtifact(ns, 'text')).resolves.toBe('value')
    })

    it('deletes every artifact when the owner is nobody', async () => {
      await putArtifact({ account: alice, name: 'md@1' }, 'text', 'a')
      await putArtifact({ account: alice, name: 'tok@1' }, 'code', 'b')
      await setArtifactOwner(null)
      expect(await countArtifacts()).toBe(0)
    })

    it('deletes every artifact when another account becomes the owner', async () => {
      await putArtifact(ns, 'text', 'value')
      await setArtifactOwner(bob)
      expect(await countArtifacts()).toBe(0)
      const bobNs = { account: bob, name: 'ns' }
      await putArtifact(bobNs, 'text', 'of bob')
      await expect(getArtifact(bobNs, 'text')).resolves.toBe('of bob')
      await expect(getArtifact(ns, 'text')).resolves.toBeUndefined()
    })

    it('stores again after the same account signs in again', async () => {
      await setArtifactOwner(null)
      await setArtifactOwner(alice)
      await putArtifact(ns, 'text', 'value')
      await expect(getArtifact(ns, 'text')).resolves.toBe('value')
    })

    it('refuses a write while nobody owns the store', async () => {
      await setArtifactOwner(null)
      await putArtifact(ns, 'late', 'value')
      expect(await countArtifacts()).toBe(0)
    })

    it('refuses a late write of the previous account after another account signed in', async () => {
      await setArtifactOwner(bob)
      await putArtifact(ns, 'late', 'value')
      expect(await countArtifacts()).toBe(0)
    })

    // Nothing waits between the calls, so one write starts before the delete and one
    // after it. Neither may leave a record.
    it.each([null, bob])('leaves nothing of a write that overlaps the change of the owner to %s', async (next) => {
      await Promise.all([
        putArtifact(ns, 'before', 'value'),
        setArtifactOwner(next),
        putArtifact(ns, 'after', 'value'),
      ])
      expect(await countArtifacts()).toBe(0)
    })

    it('does not bring a deleted record back with a stale recency touch', async () => {
      await putArtifact(ns, 's', 'v', 1000)
      const read = getArtifact(ns, 's', 1000 + 7_200_000)
      await Promise.all([
        read,
        setArtifactOwner(null),
      ])
      expect(await countArtifacts()).toBe(0)
    })

    it('keeps the previous owner and its artifacts when the change of the owner fails', async () => {
      await putArtifact(ns, 'text', 'value')
      const clear = vi.spyOn(IDBObjectStore.prototype, 'clear').mockImplementation(() => {
        throw new Error('UnknownError')
      })
      try {
        await expect(setArtifactOwner(bob)).resolves.toBe(false)
      }
      finally {
        clear.mockRestore()
      }
      await expect(getArtifact(ns, 'text')).resolves.toBe('value')
      await expect(getArtifact({ account: bob, name: 'ns' }, 'text')).resolves.toBeUndefined()
      // The next answer about the identity applies the rule again.
      await setArtifactOwner(bob)
      expect(await countArtifacts()).toBe(0)
    })

    it('refuses the writes of a second tab that did not notice the sign-out', async () => {
      await putArtifact(ns, 's', 'v', 1000)
      // A second module instance on the same database is a second tab.
      vi.resetModules()
      const secondTab = await import('./renderArtifactStore')
      await expect(secondTab.getArtifact(ns, 's', 1000)).resolves.toBe('v')

      const staleRead = secondTab.getArtifact(ns, 's', 1000 + 7_200_000)
      await setArtifactOwner(null)
      await staleRead
      await secondTab.putArtifact(ns, 'late', 'value')

      expect(await countArtifacts()).toBe(0)
      await expect(secondTab.getArtifact(ns, 's')).resolves.toBeUndefined()
      secondTab._resetArtifactStoreForTest()
    })
  })

  it('sweeps entries past the TTL and keeps fresh ones', async () => {
    const t0 = 1_000_000
    await putArtifact(ns, 'old', 'old-value', t0)
    await putArtifact(ns, 'fresh', 'fresh-value', t0 + ARTIFACT_TTL_MS)
    const deleted = await sweepArtifacts({ now: t0 + ARTIFACT_TTL_MS })
    expect(deleted).toBe(1)
    await expect(getArtifact(ns, 'old')).resolves.toBeUndefined()
    await expect(getArtifact(ns, 'fresh')).resolves.toBe('fresh-value')
  })

  // The sweep decides what to DELETE, so it must not materialize what it is
  // deciding about: an artifact's value is a whole rendered payload, and a
  // value cursor would deserialize every cached render just to read a
  // timestamp off the index. `eachKey` is what keeps the walk key-only, and a
  // stray `.filter()` or `.and()` on the chain sets Dexie's isMatch flag and
  // silently switches it back -- with no other symptom than a slower sweep.
  //
  // The sibling store on the same scaffold pins this for both of its walks;
  // this is the same hazard on the store where the payloads are largest.
  it('decides what to sweep without ever opening a value cursor', async () => {
    await putArtifact(ns, 'old', 'old-value', 1000)
    await putArtifact(ns, 'fresh', 'fresh-value', 2000)
    const valueCursor = vi.spyOn(IDBIndex.prototype, 'openCursor')
    const keyCursor = vi.spyOn(IDBIndex.prototype, 'openKeyCursor')

    await sweepArtifacts({ now: 3000, ttlMs: 500 })

    expect(keyCursor).toHaveBeenCalled()
    expect(valueCursor).not.toHaveBeenCalled()
    valueCursor.mockRestore()
    keyCursor.mockRestore()
  })

  it('sweeps the oldest-used entries past the cap', async () => {
    for (let i = 0; i < 5; i++)
      await putArtifact(ns, `s-${i}`, i, 1000 + i)
    const deleted = await sweepArtifacts({ maxEntries: 3, now: 2000 })
    expect(deleted).toBe(2)
    await expect(getArtifact(ns, 's-0')).resolves.toBeUndefined()
    await expect(getArtifact(ns, 's-1')).resolves.toBeUndefined()
    await expect(getArtifact(ns, 's-2')).resolves.toBe(2)
    await expect(getArtifact(ns, 's-4')).resolves.toBe(4)
  })

  it('a read refreshes recency, so a hot entry outlives the cap sweep', async () => {
    await putArtifact(ns, 'first', 'a', 1000)
    await putArtifact(ns, 'second', 'b', 2000)
    // Touch 'first' AFTER 'second' was written: it becomes the most recent.
    // touchIntervalMs 0 forces the touch regardless of how recent the stamp is.
    await expect(getArtifact(ns, 'first', 3000, 0)).resolves.toBe('a')
    const deleted = await sweepArtifacts({ maxEntries: 1, now: 3000 })
    expect(deleted).toBe(1)
    await expect(getArtifact(ns, 'first')).resolves.toBe('a')
    await expect(getArtifact(ns, 'second')).resolves.toBeUndefined()
  })

  it('skips the recency touch-write while the stored stamp is still fresh', async () => {
    await putArtifact(ns, 's', 'v', 1000)
    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put')
    try {
      // Read within touchIntervalMs of the stamp: the payload must NOT be
      // re-serialized/re-written just to bump `at` by a hair.
      await expect(getArtifact(ns, 's', 1000 + 60_000, 3_600_000)).resolves.toBe('v')
      expect(putSpy).not.toHaveBeenCalled()
      // Read past the interval: the stamp is refreshed with one write.
      await expect(getArtifact(ns, 's', 1000 + 4_000_000, 3_600_000)).resolves.toBe('v')
      expect(putSpy).toHaveBeenCalledTimes(1)
    }
    finally {
      putSpy.mockRestore()
    }
  })

  it('still serves a valid hit when the recency-touch write fails', async () => {
    await putArtifact(ns, 'source-text', '<p>html</p>', 1000)
    // A failing recency refresh (quota / blocked write) must NOT turn a valid
    // read into a miss: the artifact was already read before the touch runs.
    // touchIntervalMs 0 forces the touch so the failing write is exercised.
    const putSpy = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(() => {
      throw new Error('QuotaExceededError')
    })
    try {
      await expect(getArtifact(ns, 'source-text', 5000, 0)).resolves.toBe('<p>html</p>')
    }
    finally {
      putSpy.mockRestore()
    }
    // The store is intact and still serves the value after the failed touch.
    await expect(getArtifact(ns, 'source-text')).resolves.toBe('<p>html</p>')
  })

  it('degrades to no-ops without indexedDB', async () => {
    vi.stubGlobal('indexedDB', undefined)
    _resetArtifactStoreForTest()
    expect(isArtifactStoreAvailable()).toBe(false)
    await expect(setArtifactOwner(alice)).resolves.toBe(true)
    await expect(putArtifact(ns, 's', 'v')).resolves.toBeUndefined()
    await expect(getArtifact(ns, 's')).resolves.toBeUndefined()
    await expect(sweepArtifacts()).resolves.toBe(0)
  })

  it('suspends reads, writes, owner changes, and sweeps during storage reset and resumes afterwards', async () => {
    await putArtifact(ns, 'existing', 'cached-value', 1000)

    await suspendRenderArtifactStoreForReset()
    await expect(setArtifactOwner(bob)).resolves.toBe(false)
    await expect(getArtifact(ns, 'existing')).resolves.toBeUndefined()
    await expect(putArtifact(ns, 'ignored', 'v')).resolves.toBeUndefined()
    await expect(sweepArtifacts({ now: 100_000, ttlMs: 1 })).resolves.toBe(0)

    resumeRenderArtifactStoreAfterReset()
    await expect(getArtifact(ns, 'existing')).resolves.toBe('cached-value')
    await expect(getArtifact(ns, 'ignored')).resolves.toBeUndefined()
  })
})
