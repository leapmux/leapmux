import { beforeEach, describe, expect, it } from 'vitest'
import {
  accountStorageKey,
  flushStorageWrites,
  localStorageGet,
  localStorageSet,
  PREFIX_LAUNCH_DIRECTORY,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccountForTests,
} from '~/lib/browserStorage'
import { readKvRow } from '~/lib/browserStorageDb'
import {
  readLastWorkerDirectory,
  rememberLastWorkerDirectory,
  resolveDefaultWorkerDirectory,
} from '~/lib/workerLaunchDirectory'
import {
  hydrateTestStorageAccount,
  rehydrateTestStorageAccount,
  useTestStorage,
} from '~/test-support/persistentStorage'

describe('workerLaunchDirectory', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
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
    expect(resolveDefaultWorkerDirectory('w-1', '/home/alice')).toBe('/home/alice/app')
    expect(resolveDefaultWorkerDirectory('w-unseen', '/home/alice')).toBe('/home/alice')
    expect(resolveDefaultWorkerDirectory('w-unseen')).toBe('')
    expect(resolveDefaultWorkerDirectory('', '/home/alice')).toBe('')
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

  describe('IndexedDB persistence', () => {
    useTestStorage()

    it('persists under the account key in IndexedDB and restores after hydration', async () => {
      const account = await hydrateTestStorageAccount('u-idb')

      rememberLastWorkerDirectory('w-1', '/work/repo')
      await flushStorageWrites()

      const row = await readKvRow(accountStorageKey(account, `${PREFIX_LAUNCH_DIRECTORY}w-1`))
      expect(row?.v).toBe('/work/repo')

      await rehydrateTestStorageAccount(account)

      expect(readLastWorkerDirectory('w-1')).toBe('/work/repo')
    })
  })
})
