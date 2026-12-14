import { IDBFactory } from 'fake-indexeddb'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  accountStorageKey,
  deliverStorageChangeForTests,
  flushStorageWrites,
  hydrateStorageAccount,
  KEY_COLLAPSED_WORKERS,
  localStorageGet,
  localStorageSet,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccount,
  setStorageAccountForTests,
  storageAccountFor,
  storedKeyFor,
  TEST_HUB,
} from '~/lib/browserStorage'
import { readKvRow } from '~/lib/browserStorageDb'
import {
  isWorkerCollapsed,
  resetCollapsedWorkersForTests,
  toggleWorkerCollapsed,
} from './collapsedWorkers'

function storedIds(): string[] {
  return [
    ...(localStorageGet<string[]>(KEY_COLLAPSED_WORKERS) ?? []),
  ].sort()
}

function reader() {
  return createRoot(dispose => ({
    dispose,
    sees: (id: string) => isWorkerCollapsed(id),
    toggle: (id: string) => toggleWorkerCollapsed(id),
  }))
}

describe('collapsedWorkers', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
    resetCollapsedWorkersForTests()
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('defaults workers to expanded and persists collapsed IDs in IndexedDB', () => {
    expect(isWorkerCollapsed('w-1')).toBe(false)

    toggleWorkerCollapsed('w-1')
    expect(isWorkerCollapsed('w-1')).toBe(true)
    expect(isWorkerCollapsed('w-2')).toBe(false)
    expect(storedIds()).toEqual(['w-1'])

    toggleWorkerCollapsed('w-2')
    expect(storedIds()).toEqual(['w-1', 'w-2'])

    toggleWorkerCollapsed('w-1')
    expect(isWorkerCollapsed('w-1')).toBe(false)
    expect(storedIds()).toEqual(['w-2'])
  })

  it('restores persisted collapsed worker IDs on first access and ignores malformed entries', () => {
    localStorageSet(KEY_COLLAPSED_WORKERS, ['w-a', 123, 'w-b'])
    resetCollapsedWorkersForTests()

    expect(isWorkerCollapsed('w-a')).toBe(true)
    expect(isWorkerCollapsed('w-b')).toBe(true)
    expect(isWorkerCollapsed('w-c')).toBe(false)
  })

  it('falls back to empty when stored value is not an array', () => {
    localStorageSet(KEY_COLLAPSED_WORKERS, { invalid: true })
    resetCollapsedWorkersForTests()

    expect(isWorkerCollapsed('w-a')).toBe(false)
  })

  it('isolates collapsed workers per account and re-reads on account switch', () => {
    setStorageAccountForTests('u-2')
    localStorageSet(KEY_COLLAPSED_WORKERS, ['w-for-2'])
    setStorageAccountForTests('u-1')
    localStorageSet(KEY_COLLAPSED_WORKERS, ['w-for-1'])
    resetCollapsedWorkersForTests()

    const r = reader()
    expect(r.sees('w-for-1')).toBe(true)
    expect(r.sees('w-for-2')).toBe(false)

    setStorageAccountForTests('u-2')
    expect(r.sees('w-for-1')).toBe(false)
    expect(r.sees('w-for-2')).toBe(true)

    setStorageAccountForTests('u-3')
    expect(r.sees('w-for-2')).toBe(false)
    expect(localStorageGet(KEY_COLLAPSED_WORKERS)).toBeUndefined()
    r.dispose()
  })

  it('syncs collapsed worker IDs on peer storage notifications and survives IndexedDB re-hydration', async () => {
    const r = reader()
    r.toggle('w-local')
    localStorageSet(KEY_COLLAPSED_WORKERS, ['w-local', 'w-peer'])
    const key = storedKeyFor(KEY_COLLAPSED_WORKERS)!
    deliverStorageChangeForTests(new Set([key]))
    expect(r.sees('w-peer')).toBe(true)
    r.dispose()

    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    resetStorageAccountForTests()
    const account = storageAccountFor(TEST_HUB, 'u-idb')
    await hydrateStorageAccount(account)
    setStorageAccount(account)
    resetCollapsedWorkersForTests()

    toggleWorkerCollapsed('w-persist')
    await flushStorageWrites()

    const row = await readKvRow(accountStorageKey(account, KEY_COLLAPSED_WORKERS))
    expect(row?.v).toEqual(['w-persist'])

    resetBrowserStorageForTests()
    resetStorageAccountForTests()
    resetCollapsedWorkersForTests()
    await hydrateStorageAccount(account)
    setStorageAccount(account)

    expect(isWorkerCollapsed('w-persist')).toBe(true)
  })
})
