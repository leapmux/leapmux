import { createMemo, createRoot } from 'solid-js'
import { beforeEach, describe, expect, it } from 'vitest'
import {
  accountStorageKey,
  flushStorageWrites,
  localStorageGet,
  localStorageSet,
  PREFIX_LAUNCH_DIRECTORY,
  PREFIX_RECENT_LAUNCH_DIRECTORIES,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccountForTests,
} from '~/lib/browserStorage'
import { readKvRow } from '~/lib/browserStorageDb'
import {
  MAX_RECENT_WORKER_DIRECTORIES,
  readLastWorkerDirectory,
  readRecentWorkerDirectories,
  rememberLastWorkerDirectory,
  rememberRecentWorkerDirectory,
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

  it('tracks recent directories per Worker in MRU order, deduplicates, caps length, and falls back to last directory', () => {
    // Legacy stored launch-directory still surfaces in recent even before recent list exists.
    localStorageSet(`${PREFIX_LAUNCH_DIRECTORY}w-legacy`, '/work/legacy')
    expect(readRecentWorkerDirectories('w-legacy')).toEqual(['/work/legacy'])

    rememberRecentWorkerDirectory('w-1', '/work/a')
    rememberRecentWorkerDirectory('w-1', '/work/b')
    rememberRecentWorkerDirectory('w-1', '/work/a')
    expect(readRecentWorkerDirectories('w-1')).toEqual(['/work/a', '/work/b'])

    // rememberLastWorkerDirectory also promotes the directory to the front of recent.
    rememberLastWorkerDirectory('w-1', '/work/c')
    expect(readRecentWorkerDirectories('w-1')).toEqual(['/work/c', '/work/a', '/work/b'])

    for (let i = 0; i < MAX_RECENT_WORKER_DIRECTORIES + 2; i++)
      rememberRecentWorkerDirectory('w-cap', `/work/dir-${i}`)
    expect(readRecentWorkerDirectories('w-cap')).toHaveLength(MAX_RECENT_WORKER_DIRECTORIES)
    expect(readRecentWorkerDirectories('w-cap')[0]).toBe(`/work/dir-${MAX_RECENT_WORKER_DIRECTORIES + 1}`)

    // Ignores malformed entries and empty inputs, and isolates by account.
    localStorageSet(`${PREFIX_RECENT_LAUNCH_DIRECTORIES}w-bad`, ['ok', '', 42, 'ok', null])
    expect(readRecentWorkerDirectories('w-bad')).toEqual(['ok'])
    expect(readRecentWorkerDirectories('')).toEqual([])
    rememberRecentWorkerDirectory('', '/work/ignored')
    rememberRecentWorkerDirectory('w-1', '')

    setStorageAccountForTests('u-2')
    expect(readRecentWorkerDirectories('w-1')).toEqual([])
  })

  it('notifies reactive readers when recent directories change or the account switches', () => {
    createRoot((dispose) => {
      try {
        const recent = createMemo(() => readRecentWorkerDirectories('w-reactive'))
        expect(recent()).toEqual([])

        rememberRecentWorkerDirectory('w-reactive', '/work/first')
        expect(recent()).toEqual(['/work/first'])

        rememberLastWorkerDirectory('w-reactive', '/work/second')
        expect(recent()).toEqual(['/work/second', '/work/first'])

        setStorageAccountForTests('u-2')
        expect(recent()).toEqual([])

        setStorageAccountForTests('u-1')
        expect(recent()).toEqual(['/work/second', '/work/first'])
      }
      finally {
        dispose()
      }
    })
  })

  describe('IndexedDB persistence', () => {
    useTestStorage()

    it('persists under the account key in IndexedDB and restores after hydration', async () => {
      const account = await hydrateTestStorageAccount('u-idb')

      rememberLastWorkerDirectory('w-1', '/work/repo')
      rememberRecentWorkerDirectory('w-1', '/work/main-copy')
      await flushStorageWrites()

      const row = await readKvRow(accountStorageKey(account, `${PREFIX_LAUNCH_DIRECTORY}w-1`))
      expect(row?.v).toBe('/work/repo')
      const recentRow = await readKvRow(accountStorageKey(account, `${PREFIX_RECENT_LAUNCH_DIRECTORIES}w-1`))
      expect(recentRow?.v).toEqual(['/work/main-copy', '/work/repo'])

      await rehydrateTestStorageAccount(account)

      expect(readLastWorkerDirectory('w-1')).toBe('/work/repo')
      expect(readRecentWorkerDirectories('w-1')).toEqual(['/work/main-copy', '/work/repo'])
    })
  })
})
