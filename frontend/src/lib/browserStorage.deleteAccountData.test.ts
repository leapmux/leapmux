import type { StorageAccount } from '~/lib/browserStorage'
import { IDBDatabase, IDBFactory, IDBObjectStore } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { sessionStorageClearForTests, storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'

// The deletion of everything that a browser stores for one account, across tabs.
//
// Each tab is a module instance of its own over one database and one
// BroadcastChannel, which is what two browser tabs share. The tabs also share
// `sessionStorage` here, which two real tabs do not.

type Storage = typeof import('~/lib/browserStorage')
type StorageDb = typeof import('~/lib/browserStorageDb')

const ACCOUNT = TEST_ACCOUNT
const OTHER_USER = storageAccountFor(TEST_HUB, 'otheraccount')
const OTHER_HUB = storageAccountFor('https://other.example.com', 'usertest')

/** What a deletion leaves, by logical name. A new entry here needs a reason in the registry. */
const SURVIVORS = [
  'browser-prefs',
  'data-generation',
  'deleted-data-generation:',
  'key-pins',
  'key-pins-removal-revision',
  'location-sort',
  'pending-pin-commands',
  'preferred-external-app',
  'search-ui-prefs',
  'tab-sort',
  'workspace-sort',
]

let openTabs: Storage[] = []

interface Tab extends Storage {
  db: StorageDb
}

/** Open a tab that is signed in as `account`. */
async function openTab(account: StorageAccount = ACCOUNT): Promise<Tab> {
  vi.resetModules()
  const storage = await import('~/lib/browserStorage')
  const db = await import('~/lib/browserStorageDb')
  openTabs.push(storage)
  await storage.hydrateStorageAccount(account)
  storage.setStorageAccount(account)
  return { ...storage, db }
}

/** Sign in again in a tab, as `AuthContext` does it. */
async function signIn(tab: Tab, account: StorageAccount = ACCOUNT): Promise<void> {
  await tab.hydrateStorageAccount(account)
  tab.setStorageAccount(account, { newSession: true })
}

async function storedKeys(tab: Tab): Promise<string[]> {
  return tab.db.updateKvTransaction(async tx => (await tx.keysWithPrefix('leapmux:')).sort())
}

/** The logical names that the database holds for `account`. */
async function storedNames(tab: Tab, account: StorageAccount = ACCOUNT): Promise<string[]> {
  const prefix = tab.accountStorageKeyPrefix(account)
  return (await storedKeys(tab)).filter(key => key.startsWith(prefix)).map(key => key.slice(prefix.length))
}

async function until(what: string, ready: () => boolean): Promise<void> {
  for (let i = 0; i < 400 && !ready(); i++)
    await new Promise(resolve => setTimeout(resolve, 5))
  if (!ready())
    throw new Error(`timed out waiting for ${what}`)
}

beforeEach(() => {
  vi.stubGlobal('indexedDB', new IDBFactory())
  sessionStorageClearForTests()
})

afterEach(() => {
  vi.restoreAllMocks()
  for (const tab of openTabs)
    tab.resetBrowserStorageForTests()
  openTabs = []
  sessionStorageClearForTests()
  vi.unstubAllGlobals()
})

describe('deleteAccountData', () => {
  it('deletes the row of every key except the ones that may stay, and touches no other account', async () => {
    const tab = await openTab()
    const names = Object.entries(tab.LOCAL_KEY_SPECS)
      .filter(([, spec]) => spec.scope === 'account')
      .map(([name, spec]) => spec.match === 'prefix'
        ? `${name}one`
        : name)
    await tab.db.updateKvTransaction(async (tx) => {
      for (const account of [ACCOUNT, OTHER_USER, OTHER_HUB]) {
        for (const name of names) {
          await tx.put({
            k: tab.accountStorageKey(account, name),
            v: 1,
            e: Date.now() + 60_000,
          })
        }
      }
      // A row that an earlier build wrote, and that no registration covers.
      await tx.put({
        k: tab.accountStorageKey(ACCOUNT, 'retired-key'),
        v: 1,
        e: Date.now() + 60_000,
      })
    })

    await expect(tab.deleteAccountData(ACCOUNT)).resolves.toBe(true)

    const left = await storedNames(tab)
    expect(left.filter(name => name !== 'deleted-data-generation:1').sort())
      .toEqual(SURVIVORS.map(name => name.endsWith(':')
        ? `${name}one`
        : name))
    expect(await storedNames(tab, OTHER_USER)).toEqual([...names].sort())
    expect(await storedNames(tab, OTHER_HUB)).toEqual([...names].sort())
  })

  it('deletes the copy in memory and in the session storage of this tab, and keeps the settings', async () => {
    const tab = await openTab()
    tab.localStorageSet(tab.KEY_TAB_TITLES, { t1: 'Secret plan' })
    tab.patchBrowserPreferences({ enterKeyMode: 'enter-sends' })
    tab.sessionStorageSet(`${tab.PREFIX_DIRECTORY_TREE}w1`, ['src'])
    tab.sessionStorageSet(tab.KEY_BROWSER_TAB_ID, 'tab-1')
    sessionStorage.setItem(tab.accountStorageKey(OTHER_USER, `${tab.PREFIX_DIRECTORY_TREE}w1`), 'other')
    const changes: string[] = []
    tab.onStorageAccountChange((change) => {
      changes.push(`${change}:${JSON.stringify(tab.localStorageGet(tab.KEY_TAB_TITLES) ?? null)}`)
    })

    const deletion = tab.deleteAccountData(ACCOUNT)

    // At once, before the database answers: a mirror must not outlive the call.
    expect(changes).toEqual(['deleted:null'])
    expect(tab.localStorageGet(tab.KEY_TAB_TITLES)).toBeUndefined()
    expect(tab.sessionStorageGet(`${tab.PREFIX_DIRECTORY_TREE}w1`)).toBeUndefined()
    expect(tab.sessionStorageGet(tab.KEY_BROWSER_TAB_ID)).toBe('tab-1')
    expect(sessionStorage.getItem(tab.accountStorageKey(OTHER_USER, `${tab.PREFIX_DIRECTORY_TREE}w1`))).toBe('other')
    await deletion
    expect(tab.localStorageGet(tab.KEY_BROWSER_PREFS)).toEqual({ enterKeyMode: 'enter-sends' })
    expect(await storedNames(tab)).toEqual(['browser-prefs', 'data-generation', 'deleted-data-generation:0'])
  })

  it('deletes a draft whose write is still queued or already runs', async () => {
    const tab = await openTab()
    tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}running`, { content: 'saved by the unmount' })
    void tab.flushStorageWrites()
    const queued = tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}queued`, { content: 'saved last' })

    await expect(tab.deleteAccountData(ACCOUNT)).resolves.toBe(true)

    await expect(queued.durable).resolves.toBe(false)
    expect(await storedNames(tab)).toEqual(['data-generation', 'deleted-data-generation:0'])
  })

  it('deletes a draft whose write still waits for the database to open', async () => {
    vi.resetModules()
    const storage = await import('~/lib/browserStorage')
    openTabs.push(storage)
    storage.setStorageAccountForTests(TEST_USER_ID)
    const write = storage.localStorageStore(`${storage.PREFIX_EDITOR_DRAFT}a1`, { content: 'saved by the unmount' })
    void storage.flushStorageWrites()

    await expect(storage.deleteAccountData(ACCOUNT)).resolves.toBe(true)

    await write.durable
    expect(await storedNames(await openTab())).toEqual(['data-generation', 'deleted-data-generation:0'])
  })

  it('refuses a late write of the page, in every tier, and keeps accepting a setting', async () => {
    const tab = await openTab()
    const deletion = tab.deleteAccountData(ACCOUNT)

    const late = [
      tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}a1`, { content: 'late' }),
      tab.localStorageStoreMany([
        {
          name: `${tab.PREFIX_EDITOR_DRAFT}a2`,
          value: { content: 'late' },
        },
      ]),
      tab.localStorageSet(tab.KEY_TAB_TITLES, { t1: 'late' }),
    ]
    tab.sessionStorageSet(tab.KEY_EMAIL_CHANGE_DRAFT, 'late@example.com')
    const setting = tab.patchBrowserPreferences({ enterKeyMode: 'enter-sends' })

    await deletion
    expect(await Promise.all(late.map(write => write.durable))).toEqual([false, false, false])
    await expect(setting.durable).resolves.toBe(true)
    expect(tab.localStorageGet(tab.KEY_TAB_TITLES)).toBeUndefined()
    expect(tab.sessionStorageHas(tab.KEY_EMAIL_CHANGE_DRAFT)).toBe(false)
    await tab.flushStorageWrites()
    expect(await storedNames(tab)).toEqual(['browser-prefs', 'data-generation', 'deleted-data-generation:0'])
  })

  it('does not let a read that was running bring the row back with its new expiration', async () => {
    const tab = await openTab()
    const name = `${tab.PREFIX_EDITOR_DRAFT}a1` as const
    // Old enough that a read moves the expiration, which writes the row again.
    await tab.db.updateKvTransaction(tx => tx.put({
      k: tab.accountStorageKey(ACCOUNT, name),
      v: { content: 'old' },
      e: Date.now() + 60_000,
    }))

    const read = tab.localStorageLoad(name)
    const deletion = tab.deleteAccountData(ACCOUNT)

    await expect(read).resolves.toBeUndefined()
    await deletion
    await tab.flushStorageWrites()
    expect(await storedNames(tab)).toEqual(['data-generation', 'deleted-data-generation:0'])
  })

  it('stores data again after the next sign-in of the same account, also a second time', async () => {
    const tab = await openTab()
    for (const generation of [0, 1]) {
      await tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}a1`, { content: `draft ${generation}` }).durable
      const deletion = tab.deleteAccountData(ACCOUNT)
      // The sign-in starts while the deletion still runs.
      await signIn(tab)
      await expect(deletion).resolves.toBe(true)

      await expect(tab.localStorageLoad(`${tab.PREFIX_EDITOR_DRAFT}a1`)).resolves.toBeUndefined()
      const write = tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}new`, { content: 'new' })
      await expect(write.durable).resolves.toBe(true)
      expect(await storedNames(tab)).toContain('editor-draft:new')
    }
  })

  it('keeps the data of an account that signs in after the deletion started', async () => {
    const other = await openTab(OTHER_USER)
    await other.localStorageStore(`${other.PREFIX_EDITOR_DRAFT}a1`, { content: 'mine' }).durable
    const tab = await openTab()
    await tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}a1`, { content: 'theirs' }).durable

    const deletion = tab.deleteAccountData(ACCOUNT)
    await signIn(tab, OTHER_USER)
    const write = tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}a2`, { content: 'mine too' })
    await deletion

    await expect(write.durable).resolves.toBe(true)
    await expect(tab.localStorageLoad(`${tab.PREFIX_EDITOR_DRAFT}a1`)).resolves.toEqual({ content: 'mine' })
    expect(await storedNames(tab)).toEqual(['data-generation', 'deleted-data-generation:0'])
  })

  describe('in a second tab', () => {
    it('ends the account, forgets its data, and refuses the drafts that the unmount saves', async () => {
      const first = await openTab()
      await first.localStorageSet(first.KEY_TAB_TITLES, { t1: 'Secret plan' }).durable
      const second = await openTab()
      expect(second.localStorageGet(second.KEY_TAB_TITLES)).toEqual({ t1: 'Secret plan' })
      const events: string[] = []
      second.onAccountDataDeletedElsewhere((account) => {
        events.push(`ended:${account}`)
        second.localStorageStore(`${second.PREFIX_EDITOR_DRAFT}a1`, { content: 'saved by the unmount' })
      })
      second.onStorageAccountChange(change => events.push(change))

      const deletion = first.deleteAccountData(ACCOUNT)
      second.sessionStorageSet(`${second.PREFIX_DIRECTORY_TREE}w1`, ['src'])
      await deletion
      await until('the second tab to notice', () => events.length === 2)

      expect(events).toEqual([`ended:${ACCOUNT}`, 'deleted'])
      expect(second.localStorageGet(second.KEY_TAB_TITLES)).toBeUndefined()
      expect(second.sessionStorageHas(`${second.PREFIX_DIRECTORY_TREE}w1`)).toBe(false)
      await second.flushStorageWrites()
      expect(await storedNames(first)).toEqual(['data-generation', 'deleted-data-generation:0'])
    })

    it('does not take a value that a third tab published before the deletion', async () => {
      const tab = await openTab()
      await tab.deleteAccountData(ACCOUNT)
      const changed = vi.fn()
      tab.onStorageChanged(changed)

      const third = new BroadcastChannel('leapmux:browser-storage')
      const key = (name: string) => tab.accountStorageKey(ACCOUNT, name)
      third.postMessage({
        from: 'third',
        changes: [
          {
            k: key(tab.KEY_TAB_TITLES),
            v: { t1: 'Secret plan' },
            e: Date.now() + 60_000,
          },
          {
            k: key(tab.KEY_LOCATION_SORT),
            v: { key: 'worker', direction: 'asc' },
            e: Date.now() + 60_000,
          },
          {
            k: key(tab.KEY_TAB_SORT),
            v: { key: 'created', direction: 'desc' },
            e: Date.now() + 60_000,
          },
          {
            k: key(tab.KEY_WORKSPACE_SORT),
            v: 'name',
            e: Date.now() + 60_000,
          },
        ],
      })
      await until('the message', () => changed.mock.calls.length > 0)
      third.close()

      expect(changed).toHaveBeenCalledExactlyOnceWith(new Set([
        key(tab.KEY_LOCATION_SORT),
        key(tab.KEY_TAB_SORT),
        key(tab.KEY_WORKSPACE_SORT),
      ]))
      expect(tab.localStorageGet(tab.KEY_TAB_TITLES)).toBeUndefined()
    })

    it('cannot commit a write when the message did not reach it, and notices by that', async () => {
      const second = await openTab()
      const ended = vi.fn()
      second.onAccountDataDeletedElsewhere(ended)
      // The second tab hears nothing, as a frozen tab does.
      vi.spyOn(BroadcastChannel.prototype, 'postMessage').mockImplementation(() => {})
      const first = await openTab()
      await first.deleteAccountData(ACCOUNT)

      const late = second.localStorageStore(`${second.PREFIX_EDITOR_DRAFT}a1`, { content: 'late' })

      await expect(late.durable).resolves.toBe(false)
      await until('the second tab to notice', () => ended.mock.calls.length > 0)
      expect(ended).toHaveBeenCalledExactlyOnceWith(ACCOUNT)
      expect(await storedNames(first)).toEqual(['data-generation', 'deleted-data-generation:0'])
    })

    it('keeps the new data when it notices only after somebody signed in again', async () => {
      const second = await openTab()
      vi.spyOn(BroadcastChannel.prototype, 'postMessage').mockImplementation(() => {})
      const first = await openTab()
      await first.deleteAccountData(ACCOUNT)
      await signIn(first)
      await first.localStorageStore(`${first.PREFIX_EDITOR_DRAFT}a1`, { content: 'new' }).durable

      await second.localStorageStore(`${second.PREFIX_EDITOR_DRAFT}a1`, { content: 'stale' }).durable

      await expect(first.localStorageLoad(`${first.PREFIX_EDITOR_DRAFT}a1`)).resolves.toEqual({ content: 'new' })
    })

    it('rejects a checkpoint deleted while its account is inactive even after an older hydration commits', async () => {
      const first = await openTab()
      await first.localStorageStore(first.KEY_LAYOUT_CHECKPOINT, new Uint8Array([1])).durable
      const second = await openTab(OTHER_USER)
      const incoming = await second.readPreparedLayoutCheckpoint(ACCOUNT)
      const prepared = await second.prepareStorageAccount(ACCOUNT)
      expect(second.storageAccountId()).toBe(OTHER_USER)
      const channel = new BroadcastChannel('leapmux:browser-storage')
      const heard = new Promise(resolve => channel.onmessage = resolve)
      await first.deleteAccountData(ACCOUNT)
      await heard
      channel.close()
      expect(prepared.commit()).toBe(true)
      second.setStorageAccount(ACCOUNT)
      expect(incoming?.generation).toBe(0)
      expect(second.canAdoptLayoutCheckpoint(ACCOUNT, incoming!.generation, incoming!.expiresAt)).toBe(false)
      expect(await second.readPreparedLayoutCheckpoint(ACCOUNT)).toBeUndefined()
    })

    it('ignores the message about a generation that is older than its own', async () => {
      const second = await openTab()
      const ended = vi.fn()
      const sent = vi.spyOn(BroadcastChannel.prototype, 'postMessage').mockImplementation(() => {})
      const first = await openTab()
      await first.deleteAccountData(ACCOUNT)
      const message = sent.mock.lastCall![0]
      await second.localStorageStore(`${second.PREFIX_EDITOR_DRAFT}a1`, { content: 'stale' }).durable
      await signIn(second)
      second.onAccountDataDeletedElsewhere(ended)
      sent.mockRestore()

      const channel = new BroadcastChannel('leapmux:browser-storage')
      const heard = new Promise((resolve) => {
        channel.onmessage = resolve
      })
      const late = new BroadcastChannel('leapmux:browser-storage')
      late.postMessage(message)
      await heard
      channel.close()
      late.close()
      await new Promise(resolve => setTimeout(resolve, 0))

      expect(ended).not.toHaveBeenCalled()
      await expect(second.localStorageStore(`${second.PREFIX_EDITOR_DRAFT}a1`, { content: 'new' }).durable).resolves.toBe(true)
    })

    it('reads again when the data is deleted while it loads the account', async () => {
      const first = await openTab()
      await first.localStorageSet(first.KEY_TAB_TITLES, { t1: 'Secret plan' }).durable
      vi.resetModules()
      const answer = deferred<void>()
      const reads = vi.fn()
      vi.doMock('~/lib/browserStorageDb', async (importOriginal) => {
        const actual = await importOriginal<StorageDb>()
        return {
          ...actual,
          readKvKeysAndPrefixes: async (...args: Parameters<StorageDb['readKvKeysAndPrefixes']>) => {
            const rows = await actual.readKvKeysAndPrefixes(...args)
            reads(rows?.map(row => row.v))
            await answer.promise
            return rows
          },
        }
      })
      const second = await import('~/lib/browserStorage')
      vi.doUnmock('~/lib/browserStorageDb')
      openTabs.push(second)
      const channel = new BroadcastChannel('leapmux:browser-storage')
      const heard = new Promise((resolve) => {
        channel.onmessage = resolve
      })

      const hydration = second.hydrateStorageAccount(ACCOUNT)
      await until('the first read', () => reads.mock.calls.length === 1)
      await first.deleteAccountData(ACCOUNT)
      await heard
      channel.close()
      answer.resolve()
      await hydration
      second.setStorageAccount(ACCOUNT)

      expect(reads.mock.calls).toEqual([
        [
          [
            { t1: 'Secret plan' },
          ],
        ],
        [
          [1],
        ],
      ])
      expect(second.localStorageGet(second.KEY_TAB_TITLES)).toBeUndefined()
      await expect(second.localStorageSet(second.KEY_TAB_TITLES, { t2: 'New' }).durable).resolves.toBe(true)
    })
  })

  describe('when the database fails', () => {
    it('resolves false, keeps the rows, and still forgets them in memory', async () => {
      const tab = await openTab()
      await tab.localStorageSet(tab.KEY_TAB_TITLES, { t1: 'Secret plan' }).durable
      const broken = vi.spyOn(IDBObjectStore.prototype, 'delete').mockImplementation(() => {
        throw new DOMException('disk is broken', 'UnknownError')
      })

      await expect(tab.deleteAccountData(ACCOUNT)).resolves.toBe(false)

      broken.mockRestore()
      expect(tab.localStorageGet(tab.KEY_TAB_TITLES)).toBeUndefined()
      // Nothing is half done: the generation did not move either.
      expect(await storedNames(tab)).toEqual(['tab-titles'])
      await signIn(tab)
      expect(tab.localStorageGet(tab.KEY_TAB_TITLES)).toEqual({ t1: 'Secret plan' })
    })

    it('resolves false when the database does not answer in time', async () => {
      const tab = await openTab()
      await tab.localStorageSet(tab.KEY_TAB_TITLES, { t1: 'Secret plan' }).durable
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      try {
        const real = IDBDatabase.prototype.transaction
        const hung = vi.spyOn(IDBDatabase.prototype, 'transaction').mockImplementation(function (this: IDBDatabase, ...args) {
          const tx = real.apply(this, args)
          Object.defineProperty(tx, 'oncomplete', {
            get: () => null,
            set() {},
          })
          return tx
        })
        tab.localStorageStore(`${tab.PREFIX_EDITOR_DRAFT}a1`, { content: 'the batch that hangs' })
        void tab.flushStorageWrites()
        const deletion = tab.deleteAccountData(ACCOUNT)
        await vi.advanceTimersByTimeAsync(tab.STORAGE_DELETION_TIMEOUT_MS)
        await expect(deletion).resolves.toBe(false)
        hung.mockRestore()
      }
      finally {
        vi.useRealTimers()
      }
    })

    it('has nothing to delete in a browser without IndexedDB', async () => {
      vi.stubGlobal('indexedDB', undefined)
      const tab = await openTab()
      await expect(tab.deleteAccountData(ACCOUNT)).resolves.toBe(true)
    })
  })
})
