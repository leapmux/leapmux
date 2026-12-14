import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  accountStorageKey,
  flushStorageWrites,
  hydrateStorageAccount,
  localStorageGet,
  localStorageSet,
  PREFIX_LAUNCH_DIRECTORY,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccount,
  setStorageAccountForTests,
  storageAccountFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { readKvRow } from '~/lib/browserStorageDb'
import { readLastWorkerDirectory, rememberLastWorkerDirectory } from '~/lib/workerLaunchDirectory'

describe('workerLaunchDirectory', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('persists and reads per-Worker directories isolated by account', () => {
    rememberLastWorkerDirectory('w-1', '/home/alice/app')
    rememberLastWorkerDirectory('w-2', '/srv/project')

    expect(readLastWorkerDirectory('w-1')).toBe('/home/alice/app')
    expect(readLastWorkerDirectory('w-2')).toBe('/srv/project')
    expect(readLastWorkerDirectory('w-3')).toBeUndefined()

    setStorageAccountForTests('u-2')
    expect(readLastWorkerDirectory('w-1')).toBeUndefined()
    rememberLastWorkerDirectory('w-1', '/home/bob/repo')
    expect(readLastWorkerDirectory('w-1')).toBe('/home/bob/repo')

    setStorageAccountForTests('u-1')
    expect(readLastWorkerDirectory('w-1')).toBe('/home/alice/app')
  })

  it('ignores empty inputs, missing storage accounts, and malformed stored values', () => {
    rememberLastWorkerDirectory('', '/home/alice/app')
    rememberLastWorkerDirectory('w-1', '')
    expect(readLastWorkerDirectory('')).toBeUndefined()
    expect(readLastWorkerDirectory('w-1')).toBeUndefined()

    localStorageSet(`${PREFIX_LAUNCH_DIRECTORY}w-bad`, { dir: '/not-a-string' })
    expect(readLastWorkerDirectory('w-bad')).toBeUndefined()

    localStorageSet(`${PREFIX_LAUNCH_DIRECTORY}w-empty`, '')
    expect(readLastWorkerDirectory('w-empty')).toBeUndefined()

    resetStorageAccountForTests()
    rememberLastWorkerDirectory('w-1', '/home/alice/app')
    expect(readLastWorkerDirectory('w-1')).toBeUndefined()

    setStorageAccountForTests('u-1')
    expect(localStorageGet(`${PREFIX_LAUNCH_DIRECTORY}w-1`)).toBeUndefined()
  })

  it('persists under the account key in IndexedDB and restores after hydration', async () => {
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    resetStorageAccountForTests()
    const account = storageAccountFor(TEST_HUB, 'u-idb')
    await hydrateStorageAccount(account)
    setStorageAccount(account)

    rememberLastWorkerDirectory('w-1', '/work/repo')
    await flushStorageWrites()

    const row = await readKvRow(accountStorageKey(account, `${PREFIX_LAUNCH_DIRECTORY}w-1`))
    expect(row?.v).toBe('/work/repo')

    resetBrowserStorageForTests()
    resetStorageAccountForTests()
    await hydrateStorageAccount(account)
    setStorageAccount(account)

    expect(readLastWorkerDirectory('w-1')).toBe('/work/repo')
  })
})
