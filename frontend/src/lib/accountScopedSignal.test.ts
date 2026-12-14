import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createAccountScopedSignal } from '~/lib/accountScopedSignal'
import {
  deliverStorageChangeForTests,
  KEY_COLLAPSED_WORKERS,
  KEY_EXPANDED_WORKSPACES,
  localStorageGet,
  localStorageSet,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccountForTests,
  storedKeyFor,
} from '~/lib/browserStorage'

describe('createAccountScopedSignal', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
  })

  it('writes only on explicit changing mutations and skips Object.is-equal writes', () => {
    const write = vi.fn((value: string) => localStorageSet(KEY_EXPANDED_WORKSPACES, [value]))
    const signal = createAccountScopedSignal('initial', {
      storageKey: KEY_EXPANDED_WORKSPACES,
      read: () => localStorageGet<string[]>(KEY_EXPANDED_WORKSPACES)?.[0] ?? 'initial',
      write,
    })

    expect(signal.get()).toBe('initial')
    expect(write).not.toHaveBeenCalled()

    signal.set('initial')
    expect(write).not.toHaveBeenCalled()

    signal.set('changed')
    expect(signal.get()).toBe('changed')
    expect(write).toHaveBeenCalledTimes(1)
    expect(write).toHaveBeenCalledWith('changed')

    signal.set(prev => prev)
    expect(write).toHaveBeenCalledTimes(1)

    setStorageAccountForTests('u-2')
    expect(signal.get()).toBe('initial')
    expect(write).toHaveBeenCalledTimes(1)
  })

  it('re-reads on matching or full peer storage changes and ignores unrelated keys or unseeded signals', () => {
    const read = vi.fn(() => localStorageGet<string[]>(KEY_EXPANDED_WORKSPACES)?.[0] ?? 'default')
    const signal = createAccountScopedSignal('default', {
      storageKey: KEY_EXPANDED_WORKSPACES,
      read,
      write: value => localStorageSet(KEY_EXPANDED_WORKSPACES, [value]),
    })

    // Before first read/seed, peer notifications do not read eagerly.
    localStorageSet(KEY_EXPANDED_WORKSPACES, ['before-seed'])
    const expandedKey = storedKeyFor(KEY_EXPANDED_WORKSPACES)!
    deliverStorageChangeForTests(new Set([expandedKey]))
    expect(read).not.toHaveBeenCalled()

    // First access seeds from storage.
    expect(signal.get()).toBe('before-seed')
    expect(read).toHaveBeenCalledTimes(1)

    // Unrelated key notification does not trigger a re-read.
    localStorageSet(KEY_COLLAPSED_WORKERS, ['w-1'])
    const workersKey = storedKeyFor(KEY_COLLAPSED_WORKERS)!
    deliverStorageChangeForTests(new Set([workersKey]))
    expect(read).toHaveBeenCalledTimes(1)

    // Matching key notification re-reads.
    localStorageSet(KEY_EXPANDED_WORKSPACES, ['from-peer'])
    deliverStorageChangeForTests(new Set([expandedKey]))
    expect(signal.get()).toBe('from-peer')
    expect(read).toHaveBeenCalledTimes(2)

    // Full invalidation (`null`) also re-reads.
    localStorageSet(KEY_EXPANDED_WORKSPACES, ['after-clear'])
    deliverStorageChangeForTests(null)
    expect(signal.get()).toBe('after-clear')
    expect(read).toHaveBeenCalledTimes(3)

    // Without an active storage account, peer notifications are ignored.
    resetStorageAccountForTests()
    deliverStorageChangeForTests(null)
    expect(read).toHaveBeenCalledTimes(3)
  })
})
