import type { AsyncLocalKey, StorageAccount, SyncLocalKey } from '~/lib/browserStorage'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { batchBrowserPrefWrites, loadBrowserPrefs, updateBrowserPref } from '~/lib/browserPreferences'
import { accountStorageKey, accountStorageKeyPrefix, deleteAccountData, flushStorageWrites, hasStorageAccount, hydrateStorageAccount, installStorageFlushListeners, KEY_BROWSER_PREFS, KEY_CHANNEL_RELAY_SEQ, KEY_EMAIL_CHANGE_DRAFT, KEY_MRU_AGENT_PROVIDERS, LOCAL_KEY_SPECS, localStorageDrop, localStorageDropPrefix, localStorageGet, localStorageHas, localStorageLoad, localStorageRemove, localStorageSet, localStorageStore, localStorageStoreMany, mirrorEntryForTests, onAsyncKeyInvalidated, onBeforeStorageFlush, onStorageAccountChange, parseStoredKey, patchBrowserPreferences, PREFIX_COMPOSER_SCHEDULE_DRAFT, PREFIX_EDITOR_DRAFT, resetBrowserStorageForTests, resetStorageAccountForTests, SESSION_KEY_SPECS, sessionStorageClearForTests, sessionStorageGet, sessionStorageHas, sessionStorageRemove, sessionStorageSet, setStorageAccount, setStorageAccountForTests, storageAccountFor, storageAccountId, storageAccountUserId, storedKeyFor, TEST_HUB } from '~/lib/browserStorage'
import * as browserStorageDb from '~/lib/browserStorageDb'
import { readKvRow, updateKvTransaction } from '~/lib/browserStorageDb'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'

// Restated rather than imported, so an assertion is an INDEPENDENT statement of
// the number the registry holds.
const DAY_MS = 24 * 60 * 60 * 1000
const HOUR_MS = 60 * 60 * 1000
const YEAR_MS = 365 * DAY_MS

// The account `vitest.setup.ts` signs the suite in as. Taken from there rather
// than spelled again, because it is not an expectation of this file's own -- it
// is the identity every read and write here resolves under. The setter takes
// the RAW user id and composes this account; assertions name the account.
const ACCOUNT = TEST_ACCOUNT
const OTHER_USER = 'otheraccount'
const OTHER = storageAccountFor(TEST_HUB, OTHER_USER)

/**
 * The expiration the mirror holds for `name`, or undefined when it holds
 * nothing.
 *
 * The expiration is no longer readable as text: values live in IndexedDB as
 * structured rows, and the synchronous tier answers from an in-memory mirror of
 * them. So a TTL assertion reads the mirror rather than parsing an envelope out
 * of localStorage, which is the same fact one layer up.
 */
function expiryOf(name: string): number | undefined {
  return mirrorEntryForTests(storedKeyFor(name) ?? '')?.e
}

describe('browserStorage', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    // The two-hub case stubs its own `indexedDB`; a leak would give every
    // later test in this file a database it does not expect.
    vi.unstubAllGlobals()
  })

  describe('localStorageSet', () => {
    describe('dynamic keys', () => {
      it('stores the value with an expiration of now + TTL', () => {
        localStorageSet('files-show-hidden:w1:/repo', true)
        expect(localStorageGet('files-show-hidden:w1:/repo')).toBe(true)
        expect(expiryOf('files-show-hidden:w1:/repo')).toBe(Date.now() + 7 * DAY_MS)
      })

      it('uses correct TTL per prefix', () => {
        localStorageSet('workspace-git-mode:w1:/repo', 'worktree')
        expect(expiryOf('workspace-git-mode:w1:/repo')).toBe(Date.now() + 7 * DAY_MS)
      })

      it('uses correct TTL for each dynamic prefix', () => {
        for (const [name, spec] of Object.entries(LOCAL_KEY_SPECS)) {
          if (spec.match !== 'prefix' || spec.access !== 'sync')
            continue
          localStorageSet(`${name}test-id` as SyncLocalKey, 'test')
          expect(expiryOf(`${name}test-id`), name).toBe(Date.now() + spec.ttlMs)
        }
      })
    })

    describe('exact keys', () => {
      it('stores with a 1-year TTL', () => {
        localStorageSet('mru-agent-providers', ['claude', 'codex'])
        expect(localStorageGet('mru-agent-providers')).toEqual(['claude', 'codex'])
        expect(expiryOf('mru-agent-providers')).toBe(Date.now() + YEAR_MS)
      })

      it('uses its registered TTL for every exact key', () => {
        for (const [name, spec] of Object.entries(LOCAL_KEY_SPECS)) {
          if (spec.match !== 'exact' || spec.access !== 'sync')
            continue
          localStorageSet(name as SyncLocalKey, 'test')
          expect(expiryOf(name), name).toBe(Date.now() + spec.ttlMs)
        }
      })
    })

    describe('unrecognized keys', () => {
      it('throws for an unregistered name', () => {
        expect(() => localStorageSet('unknown-key' as SyncLocalKey, 'val')).toThrow(/Unknown localStorage key/)
      })

      // The stored form is this module's to compose. A caller that passes one
      // is stating a layout it does not own, and the name it spells cannot be
      // registered, so it must not quietly resolve to anything.
      it('throws for a name that spells out the stored form', () => {
        expect(() => localStorageSet('leapmux:browser-prefs' as SyncLocalKey, 'val')).toThrow(/Unknown localStorage key/)
      })
    })
  })

  describe('localStorageGet', () => {
    it('returns the stored value', () => {
      localStorageSet('files-show-hidden:w1:/repo', true)
      expect(localStorageGet('files-show-hidden:w1:/repo')).toBe(true)
    })

    it('returns undefined and forgets the value when it has expired', () => {
      localStorageSet('files-show-hidden:w1:/repo', true)
      vi.advanceTimersByTime(8 * DAY_MS)
      expect(localStorageGet('files-show-hidden:w1:/repo')).toBeUndefined()
      expect(expiryOf('files-show-hidden:w1:/repo')).toBeUndefined()
    })

    it('refreshes expiration on read when 3+ hours have passed', () => {
      localStorageSet('files-show-hidden:w1:/repo', true)
      const originalExpiry = expiryOf('files-show-hidden:w1:/repo')!

      vi.advanceTimersByTime(4 * HOUR_MS)

      localStorageGet('files-show-hidden:w1:/repo')
      expect(expiryOf('files-show-hidden:w1:/repo')).toBe(Date.now() + 7 * DAY_MS)
      expect(expiryOf('files-show-hidden:w1:/repo')!).toBeGreaterThan(originalExpiry)
    })

    it('does NOT refresh expiration when < 3 hours have passed', () => {
      localStorageSet('files-show-hidden:w1:/repo', true)
      const originalExpiry = expiryOf('files-show-hidden:w1:/repo')

      vi.advanceTimersByTime(2 * HOUR_MS)

      localStorageGet('files-show-hidden:w1:/repo')
      expect(expiryOf('files-show-hidden:w1:/repo')).toBe(originalExpiry)
    })

    it('returns undefined for missing key', () => {
      expect(localStorageGet('files-show-hidden:nonexistent')).toBeUndefined()
    })

    it('refreshes expiration on read across a long inactivity gap', () => {
      // The 1-year TTL plus refresh-on-read is the "never expires while
      // actively used" contract for preferences/trust state. After a
      // 6-month idle window, the next read should push expiration back
      // out to a year from now.
      localStorageSet('preferred-external-app', 'vscode')
      vi.advanceTimersByTime(180 * DAY_MS)
      localStorageGet('preferred-external-app')
      expect(expiryOf('preferred-external-app')).toBe(Date.now() + YEAR_MS)
    })

    it('throws for an unregistered name', () => {
      expect(() => localStorageGet('unknown' as SyncLocalKey)).toThrow(/Unknown localStorage key/)
    })

    // The tier is enforced at RUNTIME as well as in the types, because a type
    // cannot reach a key composed from a runtime string or a JavaScript caller.
    it('throws when a synchronous accessor is given an asynchronous key', () => {
      expect(() => localStorageGet('editor-draft:abc' as unknown as SyncLocalKey))
        .toThrow(/localStorageLoad/)
    })

    it('throws when an asynchronous accessor is given a synchronous key', async () => {
      await expect(localStorageLoad('mru-agent-providers' as unknown as AsyncLocalKey))
        .rejects
        .toThrow(/localStorageGet/)
    })

    // The pin rows are a family of their own: the gateway that validates and
    // commits them (readKeyPinState / updateKeyPinState) is the only accessor,
    // and the generic tiers refuse the names at compile time and at runtime.
    it('refuses the pin rows in both generic tiers', async () => {
      expect(() => localStorageGet('key-pins' as unknown as SyncLocalKey))
        .toThrow(/key pins/)
      expect(() => localStorageSet('key-pins' as unknown as SyncLocalKey, {}))
        .toThrow(/key pins/)
      await expect(localStorageLoad('key-pins' as unknown as AsyncLocalKey))
        .rejects
        .toThrow(/key pins/)
      await expect(localStorageLoad('key-pins-removal-revision' as unknown as AsyncLocalKey))
        .rejects
        .toThrow(/key pins/)
    })
  })

  describe('localStorageHas', () => {
    it('returns false when absent, true when present without refreshing TTL, and false after expiry', () => {
      expect(localStorageHas('files-show-hidden:w1:/repo')).toBe(false)

      localStorageSet('files-show-hidden:w1:/repo', true)
      const originalExpiry = expiryOf('files-show-hidden:w1:/repo')!

      vi.advanceTimersByTime(4 * HOUR_MS)
      expect(localStorageHas('files-show-hidden:w1:/repo')).toBe(true)
      expect(expiryOf('files-show-hidden:w1:/repo')).toBe(originalExpiry)

      vi.advanceTimersByTime(7 * DAY_MS)
      expect(localStorageHas('files-show-hidden:w1:/repo')).toBe(false)
    })

    it('reflects pending browser preference patches and deletions', () => {
      expect(localStorageHas(KEY_BROWSER_PREFS)).toBe(false)

      patchBrowserPreferences({
        theme: { mode: 'dark' },
      })
      expect(localStorageHas(KEY_BROWSER_PREFS)).toBe(true)

      localStorageRemove(KEY_BROWSER_PREFS)
      expect(localStorageHas(KEY_BROWSER_PREFS)).toBe(false)
    })

    it('throws for unregistered keys, async keys, and when no account is set', () => {
      expect(() => localStorageHas('unknown-key' as SyncLocalKey)).toThrow(/Unknown localStorage key/)
      expect(() => localStorageHas('editor-draft:abc' as unknown as SyncLocalKey)).toThrow(/localStorageLoad/)

      resetStorageAccountForTests()
      try {
        expect(() => localStorageHas(KEY_BROWSER_PREFS)).toThrow(/No storage account is set/)
      }
      finally {
        setStorageAccountForTests(TEST_USER_ID)
      }
    })
  })

  describe('localStorageRemove', () => {
    it('removes the key', () => {
      localStorageSet('preferred-external-app', 'vscode')
      localStorageRemove('preferred-external-app')
      expect(localStorageGet('preferred-external-app')).toBeUndefined()
    })

    it('does not throw for a registered but absent key', () => {
      expect(() => localStorageRemove('preferred-external-app')).not.toThrow()
    })

    // It used to skip validation entirely. It cannot any more: composing the
    // stored key REQUIRES the registration that says which namespace the name
    // lives in, so an unregistered name has no key to remove and a silent
    // no-op would tell the caller it deleted something.
    it('throws for an unregistered name rather than removing nothing', () => {
      expect(() => localStorageRemove('unregistered' as SyncLocalKey)).toThrow(/Unknown localStorage key/)
    })
  })

  describe('the account namespace', () => {
    it('composes an account-scoped key under the signed-in account', () => {
      localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
      expect(mirrorEntryForTests(`leapmux:u:${encodeURIComponent(ACCOUNT)}:browser-prefs`)).toBeDefined()
      expect(storedKeyFor(KEY_BROWSER_PREFS)).toBe(`leapmux:u:${encodeURIComponent(ACCOUNT)}:browser-prefs`)
    })

    it('composes a device-scoped key with no account segment', () => {
      localStorageSet(KEY_CHANNEL_RELAY_SEQ, 7)
      expect(mirrorEntryForTests('leapmux:channel-relay-seq')).toBeDefined()
      expect(storedKeyFor(KEY_CHANNEL_RELAY_SEQ)).toBe('leapmux:channel-relay-seq')
    })

    describe('with no account set', () => {
      beforeEach(() => {
        resetStorageAccountForTests()
      })

      afterEach(() => {
        setStorageAccountForTests(TEST_USER_ID)
      })

      it('reports that no account is available', () => {
        expect(hasStorageAccount()).toBe(false)
      })

      // The whole point: a value written before the identity resolves has no
      // correct owner, so there is no safe fallback to take.
      it('throws from every account-scoped accessor', () => {
        expect(() => localStorageGet(KEY_BROWSER_PREFS)).toThrow(/No storage account is set/)
        expect(() => localStorageHas(KEY_BROWSER_PREFS)).toThrow(/No storage account is set/)
        expect(() => localStorageSet(KEY_BROWSER_PREFS, {})).toThrow(/No storage account is set/)
        expect(() => localStorageRemove(KEY_BROWSER_PREFS)).toThrow(/No storage account is set/)
        expect(() => sessionStorageGet(KEY_EMAIL_CHANGE_DRAFT)).toThrow(/No storage account is set/)
        expect(() => sessionStorageSet(KEY_EMAIL_CHANGE_DRAFT, {})).toThrow(/No storage account is set/)
        expect(() => sessionStorageHas(KEY_EMAIL_CHANGE_DRAFT)).toThrow(/No storage account is set/)
        expect(() => sessionStorageRemove(KEY_EMAIL_CHANGE_DRAFT)).toThrow(/No storage account is set/)
      })

      // The relay marks fence a process-wide sidecar, and the desktop allocates
      // one before anybody signs in. That is the whole reason they are device
      // scoped, so it gets a direct test.
      it('still reads and writes a device-scoped key', () => {
        localStorageSet(KEY_CHANNEL_RELAY_SEQ, 42)
        expect(localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)).toBe(42)
      })

      it('answers null for an account-scoped stored key, matching no event', () => {
        expect(storedKeyFor(KEY_BROWSER_PREFS)).toBeNull()
        expect(storedKeyFor(KEY_CHANNEL_RELAY_SEQ)).toBe('leapmux:channel-relay-seq')
      })
    })

    // `storedKeyFor` answers null for a legitimate state -- no account yet. An
    // unregistered name is a programming error, and it throws like everywhere
    // else in this module. Answering null for both would make a misspelled name
    // indistinguishable from "no account" at the one caller, so cross-tab
    // preference sync would silently stop following the other tab -- which is
    // the exact failure that listener already shipped with once.
    it('throws for an unregistered name rather than answering null', () => {
      expect(() => storedKeyFor('not-registered')).toThrow(/Unknown storage key/)
      // Even with no account, where a null answer would look plausible.
      resetStorageAccountForTests()
      expect(() => storedKeyFor('not-registered')).toThrow(/Unknown storage key/)
      setStorageAccountForTests(TEST_USER_ID)
    })

    it('states one account prefix that a caller can match a whole namespace with', () => {
      expect(accountStorageKeyPrefix(ACCOUNT)).toBe(`leapmux:u:${encodeURIComponent(ACCOUNT)}:`)
      expect(accountStorageKey(ACCOUNT, KEY_BROWSER_PREFS).startsWith(accountStorageKeyPrefix(ACCOUNT))).toBe(true)
    })

    it('gives each account its own sessionStorage namespace', () => {
      sessionStorageSet(KEY_EMAIL_CHANGE_DRAFT, 'alpha@example.com')

      setStorageAccountForTests(OTHER_USER)
      expect(sessionStorageGet(KEY_EMAIL_CHANGE_DRAFT)).toBeUndefined()
      expect(sessionStorageHas(KEY_EMAIL_CHANGE_DRAFT)).toBe(false)
      sessionStorageSet(KEY_EMAIL_CHANGE_DRAFT, 'beta@example.com')

      setStorageAccountForTests(TEST_USER_ID)
      expect(sessionStorageGet(KEY_EMAIL_CHANGE_DRAFT)).toBe('alpha@example.com')
      expect(sessionStorage.getItem(accountStorageKey(OTHER, KEY_EMAIL_CHANGE_DRAFT))).not.toBeNull()
    })

    // The two tables are consulted independently, so a name registered for one
    // store must not resolve against the other's index.
    it('resolves a sessionStorage name against the session table alone', () => {
      expect(storedKeyFor(KEY_EMAIL_CHANGE_DRAFT)).toBe(accountStorageKey(ACCOUNT, KEY_EMAIL_CHANGE_DRAFT))
      expect(() => sessionStorageGet(KEY_BROWSER_PREFS)).toThrow(/Unknown sessionStorage key/)
      expect(() => localStorageGet(KEY_EMAIL_CHANGE_DRAFT as unknown as SyncLocalKey)).toThrow(/Unknown localStorage key/)
    })

    // A cache that mirrors an account-scoped key in memory has to move with the
    // namespace. It subscribes here rather than being invalidated by hand at
    // each site, and the notification is SYNCHRONOUS with the move: a
    // subscriber that read on the next tick could serve the previous account's
    // copy to a render that already saw the new identity.
    describe('onStorageAccountChange', () => {
      it('notifies synchronously, after the namespace has moved', () => {
        const seen: Array<string | null> = []
        const off = onStorageAccountChange(() => seen.push(storedKeyFor(KEY_BROWSER_PREFS)))

        setStorageAccountForTests(OTHER_USER)
        expect(seen).toEqual([
          accountStorageKey(OTHER, KEY_BROWSER_PREFS),
        ])

        off()
        setStorageAccountForTests(TEST_USER_ID)
        expect(seen).toHaveLength(1)
      })

      it('stays quiet for an unchanged id', () => {
        const listener = vi.fn()
        const off = onStorageAccountChange(listener)
        setStorageAccountForTests(TEST_USER_ID)
        expect(listener).not.toHaveBeenCalled()
        off()
      })

      it('notifies the first account, so a subscriber needs no separate seed', () => {
        resetStorageAccountForTests()
        const listener = vi.fn()
        onStorageAccountChange(listener)
        setStorageAccountForTests(TEST_USER_ID)
        expect(listener).toHaveBeenCalledTimes(1)
      })
    })

    it('leaves the previous account untouched when the namespace moves', () => {
      localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })

      setStorageAccountForTests(OTHER_USER)
      expect(localStorageGet(KEY_BROWSER_PREFS)).toBeUndefined()
      localStorageSet(KEY_BROWSER_PREFS, { diffView: 'unified' })

      setStorageAccountForTests(TEST_USER_ID)
      expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({ diffView: 'split' })
      // The other account's value is still there, under its own key, and only
      // its own namespace can identify it.
      expect(mirrorEntryForTests(accountStorageKey(OTHER, KEY_BROWSER_PREFS))?.v)
        .toEqual({ diffView: 'unified' })
    })

    // Two hubs behind one origin can hold the same user id. The account is the
    // (hub, user) pair, so each hub keeps its own namespace: a value stored for
    // one is absent from the other, and nothing that the first wrote reaches
    // the second. `setStorageAccountForTests` composes under the one TEST hub,
    // so accounts of other hubs move through the production seam -- and its
    // re-read needs the write queue to have reached a database.
    it('keeps two hubs that hold the same user id in separate namespaces', async () => {
      vi.useRealTimers()
      vi.stubGlobal('indexedDB', new IDBFactory())
      resetBrowserStorageForTests()
      const hubA = storageAccountFor('https://hub-a.example', 'user-x')
      const hubB = storageAccountFor('https://hub-b.example', 'user-x')

      await hydrateStorageAccount(hubA)
      setStorageAccount(hubA)
      localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
      await flushStorageWrites()

      await hydrateStorageAccount(hubB)
      setStorageAccount(hubB)
      expect(localStorageGet(KEY_BROWSER_PREFS)).toBeUndefined()

      await hydrateStorageAccount(hubA)
      setStorageAccount(hubA)
      expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({ diffView: 'split' })
    })

    it('refuses an empty id, which specifies no account', () => {
      expect(() => setStorageAccountForTests('')).toThrow(/Invalid storage account id/)
    })

    // The setter's parameter is a RAW Hub user id, and the account is composed
    // at this one writer. Only composing at the writer keeps a slash-bearing
    // user id and a `(hub, user)` pair from ever mapping to one account.
    it('composes the account under the test hub', () => {
      setStorageAccountForTests('usertest')
      expect(storageAccountId()).toBe(storageAccountFor(TEST_HUB, 'usertest'))
    })

    // The stored key splits on the first ':' after `u:`, and the id segment is
    // percent-encoded, so an id holding a separator stays unambiguous. Real ids
    // are nanoids over [A-Za-z0-9], which encoding leaves byte-identical -- the
    // encoding is there so the day the hub's format widens is not the day
    // sign-in throws.
    it('carries any id the hub can mint, separators included', () => {
      for (const id of [
        'has:colon',
        'has-hyphen',
        'has%percent',
        '사용자',
      ]) {
        setStorageAccountForTests(id)
        localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
        expect(localStorageGet(KEY_BROWSER_PREFS), id).toEqual({ diffView: 'split' })
        // Exactly one bare separator after `u:`, so the parse back is exact.
        const stored = storedKeyFor(KEY_BROWSER_PREFS)!
        expect(stored.slice('leapmux:u:'.length).split(':'), id).toHaveLength(2)
      }
    })

    it('leaves an alphanumeric id byte-identical in the stored key', () => {
      expect(accountStorageKey('AbC123', KEY_BROWSER_PREFS)).toBe('leapmux:u:AbC123:browser-prefs')
    })

    it('is a no-op for an unchanged id', () => {
      localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
      setStorageAccountForTests(TEST_USER_ID)
      expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({ diffView: 'split' })
    })

    // A batch holds ONE account's document in memory and stores it in a
    // `finally`. Moving the namespace underneath it would write the outgoing
    // account's whole document into the incoming account's key.
    it('refuses to move while a browser-preference batch is open', () => {
      let threw: unknown
      batchBrowserPrefWrites(() => {
        try {
          setStorageAccountForTests(OTHER_USER)
        }
        catch (err) {
          threw = err
        }
      })
      expect(String(threw)).toMatch(/browser-preference batch is open/)
      // The move was refused, so the namespace is unchanged.
      expect(storedKeyFor(KEY_BROWSER_PREFS)).toBe(`leapmux:u:${encodeURIComponent(ACCOUNT)}:browser-prefs`)
    })
  })

  describe('the key registry', () => {
    const every = [
      ...Object.entries(LOCAL_KEY_SPECS),
      ...Object.entries(SESSION_KEY_SPECS),
    ]

    // A regex or a table that matched nothing would make every assertion below
    // pass for the wrong reason.
    it('registers keys in both stores', () => {
      expect(Object.keys(LOCAL_KEY_SPECS).length).toBeGreaterThan(0)
      expect(Object.keys(SESSION_KEY_SPECS).length).toBeGreaterThan(0)
    })

    it('identifies keys logically, never in their stored form', () => {
      for (const [name] of every) {
        expect(name, name).not.toContain('leapmux')
        expect(name.startsWith('u:'), name).toBe(false)
        expect(name, name).not.toBe('')
      }
    })

    it('ends every prefix name with a separator, and no exact name', () => {
      for (const [name, spec] of every)
        expect(name.endsWith(':'), name).toBe(spec.match === 'prefix')
    })

    // The exact/prefix split exists so a singleton cannot inherit a TTL from a
    // prefix that happens to be its leading substring. That only holds while no
    // exact name starts with a prefix name.
    it('keeps no exact name under a prefix name', () => {
      for (const table of [LOCAL_KEY_SPECS, SESSION_KEY_SPECS]) {
        const prefixes = Object.entries(table).filter(([, s]) => s.match === 'prefix').map(([n]) => n)
        for (const [name, spec] of Object.entries(table)) {
          if (spec.match !== 'exact')
            continue
          for (const prefix of prefixes)
            expect(name.startsWith(prefix), `${name} shadowed by ${prefix}`).toBe(false)
        }
      }
    })

    // And no prefix under another prefix, which is the same rule from the other
    // side. `specFor` returns the FIRST prefix that matches, scanning in
    // declaration order, so registering both `foo:` and `foo:bar:` would give
    // `foo:bar:x` whichever TTL AND SCOPE happened to be declared first --
    // silently, and differently again if the two entries were ever reordered.
    it('keeps no prefix name under another prefix name', () => {
      for (const table of [LOCAL_KEY_SPECS, SESSION_KEY_SPECS]) {
        const prefixes = Object.entries(table).filter(([, s]) => s.match === 'prefix').map(([n]) => n)
        for (const name of prefixes) {
          for (const other of prefixes) {
            if (other === name)
              continue
            expect(name.startsWith(other), `${name} shadowed by ${other}`).toBe(false)
          }
        }
      }
    })

    // The continuation must survive sign-in in the same browser tab, the tab identity belongs to
    // the browser tab, and Desktop relay floors survive an IndexedDB reset reload on the origin.
    it('uses device scope only for the three relay marks, the artifact continuation, the browser tab identity, and the relay floors', () => {
      const deviceKeys = (table: typeof LOCAL_KEY_SPECS | typeof SESSION_KEY_SPECS) => Object.entries(table)
        .filter(([, spec]) => spec.scope === 'device')
        .map(([name]) => name)
        .sort()
      expect(deviceKeys(LOCAL_KEY_SPECS)).toEqual(['channel-relay-seq', 'media-relay-seq', 'user-events-relay-seq'])
      expect(deviceKeys(SESSION_KEY_SPECS)).toEqual(['artifact-continuation', 'browser-tab-id', 'relay-seq-floors'])
    })
  })

  // A refused write has nowhere to go -- a draft, a layout snapshot or a key pin
  // cannot be retried anywhere else -- so it stays swallowed. It must not be
  // SILENT: every key is partitioned per account, so the origin quota is the
  // usual cause, and the symptom a user reports is "my preferences stop saving".
  describe('a write the browser refuses', () => {
    afterEach(() => {
      vi.restoreAllMocks()
    })

    // The refresh-on-read write is a best-effort extension of a value that is
    // already read and parsed. Letting it fail the READ would revert every
    // device preference to its default while the document sat intact on disk.
    it('does not discard a value whose TTL refresh was refused', () => {
      localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
      // Past the refresh threshold, so the next read tries to re-stamp it.
      vi.advanceTimersByTime(YEAR_MS - HOUR_MS)
      vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
        throw new DOMException('quota', 'QuotaExceededError')
      })

      expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({ diffView: 'split' })
    })

    // sessionStorage is still the Web Storage API, so a refusal there is still
    // a synchronous throw out of `setItem`.
    it('is logged rather than thrown, for sessionStorage', () => {
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      const setItem = vi.spyOn(window.sessionStorage, 'setItem').mockImplementation(() => {
        throw new DOMException('quota', 'QuotaExceededError')
      })
      try {
        expect(() => sessionStorageSet(KEY_EMAIL_CHANGE_DRAFT, {})).not.toThrow()

        expect(warn).toHaveBeenCalledTimes(1)
        expect(String(warn.mock.calls[0])).toMatch(/sessionStorage write failed for "email-change-draft"/)
      }
      finally {
        setItem.mockRestore()
        warn.mockRestore()
      }
    })

    // The localStorage family writes BEHIND, so a refusal cannot be a throw out
    // of the accessor -- there is nothing to throw from by the time the
    // transaction fails. It surfaces as the write's own durability instead,
    // which is what `persistedSeq` acts on.
    it('reports a refused write through its durability rather than throwing', async () => {
      const write = localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
      // No IndexedDB is installed for this file, so the flush cannot land.
      await expect(write.durable).resolves.toBe(false)
      // The value still reads back: the mirror is not rolled back, exactly as a
      // refused `setItem` used to leave the caller's own copy alone.
      expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({ diffView: 'split' })
    })

    // An absent global is not a refusal. Node has neither store -- server-side
    // rendering, and the E2E harness that drives the channel code outside a
    // browser -- and warning there would put a line on the console for every
    // write, which is how a real refusal stops being noticed.
    it('stays quiet when the environment has no storage at all', () => {
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
        throw new ReferenceError('localStorage is not defined')
      })

      expect(() => localStorageSet(KEY_BROWSER_PREFS, {})).not.toThrow()
      expect(warn).not.toHaveBeenCalled()
    })
  })

  // Both stores forward a wholesale clear, so a fixture never reaches around
  // this module for the half it does not offer.
  describe('the test-only clears', () => {
    it('clears sessionStorage through the module', () => {
      sessionStorageSet(KEY_EMAIL_CHANGE_DRAFT, { a: 1 })
      expect(sessionStorageHas(KEY_EMAIL_CHANGE_DRAFT)).toBe(true)
      sessionStorageClearForTests()
      expect(sessionStorageHas(KEY_EMAIL_CHANGE_DRAFT)).toBe(false)
    })
  })
})

// A synchronous read used to answer from `JSON.parse`, which produced a fresh
// object per call by construction. The mirror holds ONE object, and several
// callers do a read-modify-write in place, so handing out the reference lets
// them mutate the mirror -- and the row queued beside it -- before their own
// write has validated anything.
describe('the synchronous tier hands out private copies', () => {
  it('does not let a caller mutate the mirror through what it read', () => {
    localStorageSet(KEY_MRU_AGENT_PROVIDERS, {
      'w-1': { providerId: 'aa', usedAt: 1 },
    })

    const mru = localStorageGet<Record<string, unknown>>(KEY_MRU_AGENT_PROVIDERS)!
    delete mru['w-1']
    mru['w-2'] = { providerId: 'bb', usedAt: 2 }

    // The store still holds what was written, because the caller mutated a copy.
    expect(localStorageGet(KEY_MRU_AGENT_PROVIDERS)).toEqual({
      'w-1': { providerId: 'aa', usedAt: 1 },
    })
  })

  it('gives each read its own copy', () => {
    localStorageSet(KEY_MRU_AGENT_PROVIDERS, {
      'w-1': { providerId: 'aa', usedAt: 1 },
    })
    expect(localStorageGet(KEY_MRU_AGENT_PROVIDERS)).not.toBe(localStorageGet(KEY_MRU_AGENT_PROVIDERS))
  })

  // The whole point of the batch: one document, stored once at the end. A batch
  // that mutated the mirror in place would let a read inside `body` observe a
  // half-applied document, and would leave the mirror mutated if the trailing
  // write were ever refused.
  it('keeps a preference batch private until it stores', () => {
    localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split', turnEndSound: 'chime' })

    let seenMidBatch: unknown
    batchBrowserPrefWrites(() => {
      updateBrowserPref('diffView', undefined)
      seenMidBatch = loadBrowserPrefs()
    })

    expect(seenMidBatch).toEqual({ diffView: 'split', turnEndSound: 'chime' })
    expect(loadBrowserPrefs()).toEqual({ turnEndSound: 'chime' })
  })
})

describe('browser preference patch persistence', () => {
  useTestStorage()

  it('preserves a different field committed before the peer notification arrives', async () => {
    const key = accountStorageKey(ACCOUNT, KEY_BROWSER_PREFS)
    localStorageSet(KEY_BROWSER_PREFS, { diffView: 'unified', terminalFontSize: 13 })
    await flushStorageWrites()
    await updateKvTransaction(tx => tx.put({
      k: key,
      v: { diffView: 'split', terminalFontSize: 13 },
      e: Date.now() + YEAR_MS,
    }))
    expect(loadBrowserPrefs().diffView).toBe('unified')

    updateBrowserPref('terminalFontSize', 16.75)
    expect(loadBrowserPrefs().terminalFontSize).toBe(16.75)
    await flushStorageWrites()

    expect((await readKvRow(key))?.v).toEqual({ diffView: 'split', terminalFontSize: 16.75 })
    expect(loadBrowserPrefs()).toEqual({ diffView: 'split', terminalFontSize: 16.75 })
  })

  it('refreshes the expiration without replacing a newer peer value', async () => {
    const key = accountStorageKey(ACCOUNT, KEY_BROWSER_PREFS)
    const now = Date.now()
    await updateKvTransaction(tx => tx.put({
      k: key,
      v: { terminalFontSize: 13 },
      e: now + 60_000,
    }))
    await hydrateStorageAccount(OTHER)
    await hydrateStorageAccount(ACCOUNT)
    await updateKvTransaction(tx => tx.put({
      k: key,
      v: { terminalFontSize: 16.75 },
      e: now + 60_000,
    }))

    expect(loadBrowserPrefs().terminalFontSize).toBe(13)
    await flushStorageWrites()
    const row = await readKvRow(key)
    expect(row?.v).toEqual({ terminalFontSize: 16.75 })
    expect(row?.e).toBeGreaterThan(now + 60_000)
    expect(loadBrowserPrefs().terminalFontSize).toBe(16.75)
  })

  it('keeps a peer deletion when applying a batch from a stale mirror', async () => {
    const key = accountStorageKey(ACCOUNT, KEY_BROWSER_PREFS)
    localStorageSet(KEY_BROWSER_PREFS, { diffView: 'unified', terminalFontSize: 17.25 })
    await flushStorageWrites()
    await updateKvTransaction(tx => tx.put({
      k: key,
      v: { diffView: 'unified' },
      e: Date.now() + YEAR_MS,
    }))
    expect(loadBrowserPrefs().terminalFontSize).toBe(17.25)

    batchBrowserPrefWrites(() => {
      updateBrowserPref('diffView', 'split')
      updateBrowserPref('showHiddenMessages', true)
    })
    await flushStorageWrites()

    expect((await readKvRow(key))?.v).toEqual({ diffView: 'split', showHiddenMessages: true })
    expect(loadBrowserPrefs()).toEqual({ diffView: 'split', showHiddenMessages: true })
  })
})

describe('localStorageDropPrefix', () => {
  useTestStorage()

  it('removes matching pending and persisted writes without removing a neighboring prefix', async () => {
    localStorageStore(`${PREFIX_EDITOR_DRAFT}retired-input-1`, 'one')
    await flushStorageWrites()
    localStorageStore(`${PREFIX_EDITOR_DRAFT}retired-input-2`, 'two')
    localStorageStore(`${PREFIX_EDITOR_DRAFT}retired-neighbor`, 'keep')
    await localStorageDropPrefix(`${PREFIX_EDITOR_DRAFT}retired-input-`)
    expect(await localStorageLoad(`${PREFIX_EDITOR_DRAFT}retired-input-1`)).toBeUndefined()
    expect(await localStorageLoad(`${PREFIX_EDITOR_DRAFT}retired-input-2`)).toBeUndefined()
    expect(await localStorageLoad(`${PREFIX_EDITOR_DRAFT}retired-neighbor`)).toBe('keep')
  })

  it('keeps deletion in its captured account when the namespace changes', async () => {
    const key = `${PREFIX_EDITOR_DRAFT}retired-input`
    localStorageStore(key, 'old account')
    const deletion = localStorageDropPrefix(key)
    setStorageAccountForTests(OTHER_USER)
    localStorageStore(key, 'new account')
    await deletion
    expect(await localStorageLoad(key)).toBe('new account')
    setStorageAccountForTests(TEST_USER_ID)
    expect(await localStorageLoad(key)).toBeUndefined()
  })

  it('accepts an empty matching family', async () => {
    await expect(localStorageDropPrefix(`${PREFIX_EDITOR_DRAFT}absent-`)).resolves.toBeUndefined()
  })
})

describe('storageAccountFor', () => {
  // The account joins its two halves with `/`, and the stored key joins the
  // account with `:`. A pair whose parts contain a delimiter must still map to
  // an account of its own: `('a/b', 'c')` and `('a', 'b/c')` must never share
  // one, or one hub's namespace opens onto another's.
  it('separates every pair whose halves contain a delimiter', () => {
    const pairs: Array<[[string, string], [string, string]]> = [
      [
        ['a/b', 'c'],
        ['a', 'b/c'],
      ],
      [
        ['a:b', 'c'],
        ['a', 'b:c'],
      ],
      [
        ['a%b', 'c'],
        ['a', 'b%c'],
      ],
    ]
    for (const [[hub1, user1], [hub2, user2]] of pairs) {
      const account1 = storageAccountFor(hub1, user1)
      const account2 = storageAccountFor(hub2, user2)
      expect(account1, `${hub1}|${user1} vs ${hub2}|${user2}`).not.toBe(account2)

      const key1 = accountStorageKey(account1, KEY_BROWSER_PREFS)
      const key2 = accountStorageKey(account2, KEY_BROWSER_PREFS)
      expect(key1.startsWith(key2), `${key1} vs ${key2}`).toBe(false)
      expect(key2.startsWith(key1), `${key2} vs ${key1}`).toBe(false)
    }
  })
})

describe('storageAccountUserId', () => {
  // The inverse of `storageAccountFor`. The account percent-encodes BOTH
  // halves, so the only `/` left in it is the separator and its tail decodes
  // back to the user id the pair was composed from -- whatever delimiters that
  // id itself carries.
  it('recovers the user id of an account whose halves contain delimiters', () => {
    const pairs: Array<[string, string]> = [
      ['https://hub.example', 'user-x'],
      ['a/b', 'c'],
      ['a', 'b/c'],
      ['a:b', 'c'],
      ['a%b', 'c'],
    ]
    for (const [hub, userId] of pairs) {
      expect(storageAccountUserId(storageAccountFor(hub, userId))).toBe(userId)
    }
  })

  // A bare user id is not a composed account. The writer composes
  // (`setStorageAccountForTests` under `TEST_HUB`), so every account the module
  // holds carries a separator -- and the old fallback, which returned the whole
  // string undecoded, made a slash-bearing bare id indistinguishable from a
  // `(hub, user)` pair. This throws instead of guessing.
  it('throws for a bare user id that carries no separator', () => {
    expect(() => storageAccountUserId('usertest' as StorageAccount)).toThrow(/Invalid storage account id/)
  })

  it('recovers the user id of a composed account', () => {
    expect(storageAccountUserId(storageAccountFor(TEST_HUB, TEST_USER_ID))).toBe(TEST_USER_ID)
  })

  it('identifies no user when there is no account', () => {
    expect(storageAccountUserId(null)).toBeNull()
  })
})

describe('parseStoredKey', () => {
  it('reads the logical name of a device key and of an account key', () => {
    expect(parseStoredKey('leapmux:chat-row-heights:agent-3')).toEqual({ scope: 'device', name: 'chat-row-heights:agent-3' })
    expect(parseStoredKey('leapmux:u:alice:chat-row-heights:agent-1')).toEqual({ scope: 'account', name: 'chat-row-heights:agent-1' })
  })

  it('keeps each colon after the account segment in the name', () => {
    expect(parseStoredKey('leapmux:u:alice:draft:chat-row-heights:agent-1')).toEqual({ scope: 'account', name: 'draft:chat-row-heights:agent-1' })
  })

  it('reads no part of the account id as the name, also for an id that looks like a name', () => {
    expect(parseStoredKey('leapmux:u:chat-row-heights:browser-prefs')).toEqual({ scope: 'account', name: 'browser-prefs' })
    expect(parseStoredKey(accountStorageKey('has:colon', 'browser-prefs'))).toEqual({ scope: 'account', name: 'browser-prefs' })
  })

  it('returns null for a key of another family', () => {
    expect(parseStoredKey('other:chat-row-heights:agent-1')).toBeNull()
  })
})

describe('onBeforeStorageFlush and installStorageFlushListeners', () => {
  afterEach(() => {
    resetBrowserStorageForTests()
    vi.restoreAllMocks()
  })

  it('shares one ref-counted listener pair, runs hooks LIFO with error isolation, and flushes once', () => {
    const addWindow = vi.spyOn(window, 'addEventListener')
    const removeWindow = vi.spyOn(window, 'removeEventListener')
    const flushKv = vi.spyOn(browserStorageDb, 'flushKvWrites')
    const order: string[] = []

    const stopBase = installStorageFlushListeners()
    const stopOuter = onBeforeStorageFlush(() => {
      order.push('outer')
    })
    const stopFailing = onBeforeStorageFlush(() => {
      order.push('failing')
      throw new Error('hook boom')
    })
    const stopInner = onBeforeStorageFlush(() => {
      order.push('inner')
    })

    // Only one pagehide listener should be installed regardless of caller count.
    expect(addWindow.mock.calls.filter(([type]) => type === 'pagehide')).toHaveLength(1)

    window.dispatchEvent(new Event('pagehide'))
    expect(order).toEqual(['inner', 'failing', 'outer'])
    expect(flushKv).toHaveBeenCalledTimes(1)

    // Releasing hooks does not remove the window listener until the last caller releases.
    stopInner()
    stopFailing()
    stopOuter()
    expect(removeWindow.mock.calls.filter(([type]) => type === 'pagehide')).toHaveLength(0)

    stopBase()
    expect(removeWindow.mock.calls.filter(([type]) => type === 'pagehide')).toHaveLength(1)

    // Idempotent release must not underflow the ref count.
    stopBase()
    const stopAfter = onBeforeStorageFlush(() => {
      order.push('after')
    })
    expect(addWindow.mock.calls.filter(([type]) => type === 'pagehide')).toHaveLength(2)
    stopAfter()
    expect(removeWindow.mock.calls.filter(([type]) => type === 'pagehide')).toHaveLength(2)
  })

  it('clears hooks and detaches listeners on resetBrowserStorageForTests', () => {
    const hook = vi.fn()
    onBeforeStorageFlush(hook)
    resetBrowserStorageForTests()

    window.dispatchEvent(new Event('pagehide'))
    expect(hook).not.toHaveBeenCalled()
  })

  it('flushes on visibilitychange only when document becomes hidden', () => {
    const flushKv = vi.spyOn(browserStorageDb, 'flushKvWrites')
    const hook = vi.fn()
    const stop = onBeforeStorageFlush(hook)
    const visibilitySpy = vi.spyOn(document, 'visibilityState', 'get')

    try {
      visibilitySpy.mockReturnValue('visible')
      document.dispatchEvent(new Event('visibilitychange'))
      expect(hook).not.toHaveBeenCalled()
      expect(flushKv).not.toHaveBeenCalled()

      visibilitySpy.mockReturnValue('hidden')
      document.dispatchEvent(new Event('visibilitychange'))
      expect(hook).toHaveBeenCalledTimes(1)
      expect(flushKv).toHaveBeenCalledTimes(1)
    }
    finally {
      stop()
    }
  })
})

describe('async key invalidation broadcasts', () => {
  useTestStorage()

  it('publishes key-only invalidations post-commit for editor and schedule drafts and suppresses refused writes', async () => {
    const publishSpy = vi.spyOn(browserStorageDb, 'publishKvInvalidations')
    const draftKey = `${PREFIX_EDITOR_DRAFT}agent-broadcast` as const
    const scheduleKey = `${PREFIX_COMPOSER_SCHEDULE_DRAFT}agent-broadcast` as const

    const write = localStorageStoreMany([
      { name: draftKey, value: { content: 'secret prose', cursor: 3 } },
      { name: scheduleKey, value: '2030-01-01T12:00' },
    ])
    // Must not publish before durable commit.
    expect(publishSpy).not.toHaveBeenCalled()
    expect(await write.durable).toBe(true)
    expect(publishSpy).toHaveBeenCalledWith([
      accountStorageKey(ACCOUNT, draftKey),
      accountStorageKey(ACCOUNT, scheduleKey),
    ])
    expect(mirrorEntryForTests(accountStorageKey(ACCOUNT, draftKey))).toBeUndefined()
    expect(mirrorEntryForTests(accountStorageKey(ACCOUNT, scheduleKey))).toBeUndefined()

    publishSpy.mockClear()
    const dropWrite = localStorageDrop(draftKey)
    expect(await dropWrite.durable).toBe(true)
    expect(publishSpy).toHaveBeenCalledWith([accountStorageKey(ACCOUNT, draftKey)])

    // Refused writes after deleteAccountData return refused=true and do not broadcast.
    await deleteAccountData(ACCOUNT)
    publishSpy.mockClear()
    const refusedStore = localStorageStore(scheduleKey, '2030-02-02T12:00')
    const refusedMany = localStorageStoreMany([{ name: draftKey, value: { content: 'blocked', cursor: 0 } }])
    const refusedDrop = localStorageDrop(draftKey)
    expect(refusedStore.refused).toBe(true)
    expect(refusedMany.refused).toBe(true)
    expect(refusedDrop.refused).toBe(true)
    expect(await refusedStore.durable).toBe(false)
    expect(await refusedMany.durable).toBe(false)
    expect(await refusedDrop.durable).toBe(false)
    expect(publishSpy).not.toHaveBeenCalled()
  })

  it('publishes post-commit invalidations when localStorageDropPrefix drops invalidating async keys', async () => {
    const publishSpy = vi.spyOn(browserStorageDb, 'publishKvInvalidations')
    try {
      const k1 = `${PREFIX_COMPOSER_SCHEDULE_DRAFT}retired-agent:q1` as const
      const k2 = `${PREFIX_COMPOSER_SCHEDULE_DRAFT}retired-agent:q2` as const
      localStorageStore(k1, '2030-03-03T10:00')
      localStorageStore(k2, '2030-03-04T10:00')
      await flushStorageWrites()
      publishSpy.mockClear()

      await localStorageDropPrefix(`${PREFIX_COMPOSER_SCHEDULE_DRAFT}retired-agent:`)
      expect(publishSpy).toHaveBeenCalledWith(expect.arrayContaining([
        accountStorageKey(ACCOUNT, k1),
        accountStorageKey(ACCOUNT, k2),
      ]))
    }
    finally {
      publishSpy.mockRestore()
    }
  })

  it('delivers onAsyncKeyInvalidated only for the active account with stripped account prefix', async () => {
    const editorHits: string[] = []
    const scheduleHits: string[] = []
    const stopEditor = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, key => editorHits.push(key))
    const stopSchedule = onAsyncKeyInvalidated(PREFIX_COMPOSER_SCHEDULE_DRAFT, key => scheduleHits.push(key))
    const sender = new BroadcastChannel('leapmux:browser-storage')
    try {
      sender.postMessage({
        from: 'peer-tab-async-invalidation',
        changes: [
          { k: accountStorageKey(ACCOUNT, `${PREFIX_EDITOR_DRAFT}a1`), invalidate: true },
          { k: accountStorageKey(OTHER, `${PREFIX_EDITOR_DRAFT}a2`), invalidate: true },
          { k: accountStorageKey(ACCOUNT, `${PREFIX_COMPOSER_SCHEDULE_DRAFT}a1`), invalidate: true },
        ],
      })
      await vi.waitFor(() => {
        expect(editorHits).toEqual([`${PREFIX_EDITOR_DRAFT}a1`])
        expect(scheduleHits).toEqual([`${PREFIX_COMPOSER_SCHEDULE_DRAFT}a1`])
      })
    }
    finally {
      stopEditor()
      stopSchedule()
      sender.close()
    }
  })
})
