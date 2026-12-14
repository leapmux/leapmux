import { createEffect, createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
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
  const disposers: Array<() => void> = []

  function track<T>(signal: ReturnType<typeof createAccountScopedSignal<T>>) {
    disposers.push(() => signal.dispose())
    return signal
  }

  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
  })

  afterEach(() => {
    while (disposers.length > 0)
      disposers.pop()?.()
  })

  it('writes only on explicit changing mutations and skips Object.is-equal writes', () => {
    const encode = vi.fn((value: string) => [value])
    const signal = track(createAccountScopedSignal('initial', {
      storageKey: KEY_EXPANDED_WORKSPACES,
      decode: raw => (Array.isArray(raw) && typeof raw[0] === 'string'
        ? raw[0]
        : 'initial'),
      encode,
    }))

    expect(signal.get()).toBe('initial')
    expect(encode).not.toHaveBeenCalled()
    expect(localStorageGet(KEY_EXPANDED_WORKSPACES)).toBeUndefined()

    signal.set('initial')
    expect(encode).not.toHaveBeenCalled()

    signal.set('changed')
    expect(signal.get()).toBe('changed')
    expect(encode).toHaveBeenCalledTimes(1)
    expect(encode).toHaveBeenCalledWith('changed')
    expect(localStorageGet(KEY_EXPANDED_WORKSPACES)).toEqual(['changed'])

    signal.set(prev => prev)
    expect(encode).toHaveBeenCalledTimes(1)

    setStorageAccountForTests('u-2')
    expect(signal.get()).toBe('initial')
    expect(encode).toHaveBeenCalledTimes(1)
    expect(localStorageGet(KEY_EXPANDED_WORKSPACES)).toBeUndefined()
  })

  it('re-reads on matching or full peer storage changes and ignores unrelated keys or unseeded signals', () => {
    const decode = vi.fn((raw: unknown) => (Array.isArray(raw) && typeof raw[0] === 'string'
      ? raw[0]
      : 'default'))
    const signal = track(createAccountScopedSignal('default', {
      storageKey: KEY_EXPANDED_WORKSPACES,
      decode,
      encode: value => [value],
    }))

    // Before first read/seed, peer notifications do not read eagerly.
    localStorageSet(KEY_EXPANDED_WORKSPACES, ['before-seed'])
    const expandedKey = storedKeyFor(KEY_EXPANDED_WORKSPACES)!
    deliverStorageChangeForTests(new Set([expandedKey]))
    expect(decode).not.toHaveBeenCalled()

    // First access seeds from storage.
    expect(signal.get()).toBe('before-seed')
    expect(decode).toHaveBeenCalledTimes(1)

    // Unrelated key notification does not trigger a re-read.
    localStorageSet(KEY_COLLAPSED_WORKERS, ['w-1'])
    const workersKey = storedKeyFor(KEY_COLLAPSED_WORKERS)!
    deliverStorageChangeForTests(new Set([workersKey]))
    expect(decode).toHaveBeenCalledTimes(1)

    // Matching key notification re-reads.
    localStorageSet(KEY_EXPANDED_WORKSPACES, ['from-peer'])
    deliverStorageChangeForTests(new Set([expandedKey]))
    expect(signal.get()).toBe('from-peer')
    expect(decode).toHaveBeenCalledTimes(2)

    // Full invalidation (`null`) also re-reads.
    localStorageSet(KEY_EXPANDED_WORKSPACES, ['after-clear'])
    deliverStorageChangeForTests(null)
    expect(signal.get()).toBe('after-clear')
    expect(decode).toHaveBeenCalledTimes(3)

    // Without an active storage account, peer notifications are ignored.
    resetStorageAccountForTests()
    deliverStorageChangeForTests(null)
    expect(decode).toHaveBeenCalledTimes(3)
  })

  it('persists before notifying synchronous observers so re-entrant writes keep the final value', () => {
    const observedStored: Array<string | undefined> = []
    const signal = track(createAccountScopedSignal('initial', {
      storageKey: KEY_EXPANDED_WORKSPACES,
      decode: raw => (Array.isArray(raw) && typeof raw[0] === 'string'
        ? raw[0]
        : 'initial'),
      encode: value => [value],
    }))

    const disposeRoot = createRoot((dispose) => {
      createEffect(() => {
        const current = signal.get()
        if (current === 'outer') {
          observedStored.push(localStorageGet<string[]>(KEY_EXPANDED_WORKSPACES)?.[0])
          signal.set('inner')
        }
      })
      return dispose
    })

    signal.set('outer')
    disposeRoot()

    expect(observedStored).toEqual(['outer'])
    expect(signal.get()).toBe('inner')
    expect(localStorageGet<string[]>(KEY_EXPANDED_WORKSPACES)).toEqual(['inner'])
  })

  it('detaches account and peer-storage listeners on dispose', () => {
    const decode = vi.fn((raw: unknown) => (Array.isArray(raw) && typeof raw[0] === 'string'
      ? raw[0]
      : 'default'))
    const signal = createAccountScopedSignal('default', {
      storageKey: KEY_EXPANDED_WORKSPACES,
      decode,
      encode: value => [value],
    })

    expect(signal.get()).toBe('default')
    expect(decode).toHaveBeenCalledTimes(1)

    signal.dispose()

    localStorageSet(KEY_EXPANDED_WORKSPACES, ['after-dispose'])
    deliverStorageChangeForTests(new Set([
      storedKeyFor(KEY_EXPANDED_WORKSPACES)!,
    ]))
    setStorageAccountForTests('u-2')
    expect(decode).toHaveBeenCalledTimes(1)
  })
})
