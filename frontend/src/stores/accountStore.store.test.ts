import type { AccountStoreLevel } from '~/generated/proto/leapmux/v1/account_store_pb'
import { create } from '@bufbuild/protobuf'
import { createEffect, createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AccountStoreLevelSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { createAccountStoreStore, NoAccountStoreError } from './accountStore.store'

const { CONNECTING, READY, WAITS_FOR_FIRST_COPY, WAITS_FOR_COPY } = AccountStoreStatus

function level(status: AccountStoreStatus, position = 0): AccountStoreLevel {
  return create(AccountStoreLevelSchema, { status, position: BigInt(position) })
}

function storeWith(levels: Record<string, AccountStoreLevel>) {
  return createRoot((dispose) => {
    const store = createAccountStoreStore()
    for (const [workerId, value] of Object.entries(levels))
      store.applyLevel(workerId, value)
    return { store, dispose }
  })
}

describe('the source of the account store', () => {
  it.each<[string, Record<string, AccountStoreLevel>, string | undefined]>([
    ['nobody is online', {}, undefined],
    ['a machine did not reach the Hub yet', { a: level(CONNECTING, 9) }, undefined],
    ['one ready machine', { a: level(READY) }, 'a'],
    ['the highest position of the ready ones', { a: level(READY, 1), b: level(READY, 3), c: level(READY, 2) }, 'b'],
    ['an equal position: the smaller ID', { b: level(READY, 3), a: level(READY, 3) }, 'a'],
    ['a ready one before a waiting one with a higher position', { a: level(WAITS_FOR_COPY, 9), b: level(READY, 1) }, 'b'],
    ['only waiting ones: the highest position', { a: level(WAITS_FOR_FIRST_COPY), b: level(WAITS_FOR_COPY, 4), c: level(CONNECTING, 9) }, 'b'],
  ])('%s', (_, levels, want) => {
    const { store, dispose } = storeWith(levels)
    expect(store.source()?.workerId).toBe(want)
    dispose()
  })

  it('moves when a machine goes offline and comes back', () => {
    const { store, dispose } = storeWith({ a: level(READY, 2), b: level(READY, 1) })
    store.forgetWorker('a')
    expect(store.source()?.workerId).toBe('b')
    store.forgetWorker('b')
    expect(store.source()).toBeUndefined()
    store.applyLevel('a', level(READY, 5))
    expect(store.source()).toMatchObject({ workerId: 'a', level: { position: 5n } })
    dispose()
  })
})

describe('the levels', () => {
  it('tells no reader about a repeated level or an unknown machine', () => {
    createRoot((dispose) => {
      const store = createAccountStoreStore()
      const seen = vi.fn()
      createEffect(() => seen(store.levels().size))
      store.applyLevel('a', level(READY, 1))
      const levels = store.levels()
      store.applyLevel('a', level(READY, 1))
      store.forgetWorker('unknown')
      expect(store.levels()).toBe(levels)
      store.applyLevel('a', level(READY, 2))
      expect(store.levels()).not.toBe(levels)
      dispose()
    })
  })

  it('leaves with the account', () => {
    const { store, dispose } = storeWith({ a: level(READY) })
    setStorageAccountForTests('another-user')
    expect(store.levels().size).toBe(0)
    dispose()
  })
})

describe('a call', () => {
  it('runs at the source, and returns its answer', async () => {
    const { store, dispose } = storeWith({ a: level(READY, 1), b: level(READY, 2) })
    await expect(store.call(async workerId => `from ${workerId}`)).resolves.toBe('from b')
    await expect(store.call(vi.fn().mockRejectedValue(new Error('refused')))).rejects.toThrow('refused')
    dispose()
  })

  it('fails without a machine, and calls nobody', async () => {
    const { store, dispose } = storeWith({ a: level(CONNECTING) })
    const fn = vi.fn()
    await expect(store.call(fn)).rejects.toThrow(NoAccountStoreError)
    await expect(store.callAt('b', fn)).rejects.toThrow('This machine is offline.')
    expect(fn).not.toHaveBeenCalled()
    dispose()
  })

  it('runs at one machine, whatever the source is', async () => {
    const { store, dispose } = storeWith({ a: level(READY, 5), b: level(WAITS_FOR_COPY, 1) })
    await expect(store.callAt('b', async workerId => workerId)).resolves.toBe('b')
    dispose()
  })
})
