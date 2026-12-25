import type { AccountKeyringRow } from './browserStorage'
import { IDBObjectStore } from 'fake-indexeddb'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { rehydrateTestStorageAccount, useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT, TEST_HUB } from '~/test-support/testAccount'
import { AccountDataDeletedError, accountStorageKey, CorruptAccountKeyringError, deleteAccountData, readAccountKeyring, runCleanup, storageAccountFor, updateAccountKeyring } from './browserStorage'
import { updateKvTransaction } from './browserStorageDb'

function key(epoch: number, fill: number) {
  return { epoch, material: new Uint8Array(32).fill(fill) }
}

function add(...keys: AccountKeyringRow['keys']) {
  return (row: AccountKeyringRow): AccountKeyringRow => ({ ...row, keys: [...row.keys, ...keys] })
}

useTestStorage()

afterEach(() => {
  vi.restoreAllMocks()
})

describe('the account keyring row', () => {
  it('is empty before the first write, and belongs to one account', async () => {
    expect(await readAccountKeyring(TEST_ACCOUNT)).toEqual({ keys: [] })
    expect(await updateAccountKeyring(TEST_ACCOUNT, add(key(1, 7)))).toEqual({ keys: [key(1, 7)] })
    expect(await readAccountKeyring(TEST_ACCOUNT)).toEqual({ keys: [key(1, 7)] })
    expect(await readAccountKeyring(storageAccountFor(TEST_HUB, 'other'))).toEqual({ keys: [] })
  })

  it('loses no key of two changes at once', async () => {
    await Promise.all([1, 2, 3, 4].map(epoch => updateAccountKeyring(TEST_ACCOUNT, add(key(epoch, epoch)))))
    expect((await readAccountKeyring(TEST_ACCOUNT)).keys.map(({ epoch }) => epoch).sort()).toEqual([1, 2, 3, 4])
  })

  it('writes nothing when the change returns the row that it received', async () => {
    await updateAccountKeyring(TEST_ACCOUNT, add(key(1, 7)))
    const put = vi.spyOn(IDBObjectStore.prototype, 'put')
    expect(await updateAccountKeyring(TEST_ACCOUNT, row => row)).toEqual({ keys: [key(1, 7)] })
    expect(put).not.toHaveBeenCalled()
  })

  it('never expires', async () => {
    await updateAccountKeyring(TEST_ACCOUNT, add(key(1, 7)))
    vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 100 * 365 * 24 * 3600 * 1000)
    await runCleanup()
    expect((await readAccountKeyring(TEST_ACCOUNT)).keys).toHaveLength(1)
  })

  it.each([
    ['no list', {}],
    ['a short key', { keys: [{ epoch: 1, material: new Uint8Array(31) }] }],
    ['an epoch of zero', { keys: [key(0, 1)] }],
    ['a text key', { keys: [{ epoch: 1, material: 'secret' }] }],
    ['a wrong fingerprint', { keys: [], downloadedFingerprint: 1 }],
  ])('refuses a damaged row with %s, and does not overwrite it', async (_name, value) => {
    const stored = accountStorageKey(TEST_ACCOUNT, 'account-keyring')
    await updateKvTransaction(tx => tx.put({ k: stored, v: value, e: Number.POSITIVE_INFINITY }))
    await expect(readAccountKeyring(TEST_ACCOUNT)).rejects.toThrow(CorruptAccountKeyringError)
    await expect(updateAccountKeyring(TEST_ACCOUNT, add(key(1, 7)))).rejects.toThrow(CorruptAccountKeyringError)
    expect(await updateKvTransaction(tx => tx.get(stored))).toMatchObject({ v: value })
  })

  it('is gone after the data of the account was deleted, and takes no late write', async () => {
    await rehydrateTestStorageAccount(TEST_ACCOUNT)
    await updateAccountKeyring(TEST_ACCOUNT, add(key(1, 7)))
    expect(await deleteAccountData(TEST_ACCOUNT)).toBe(true)
    expect(await readAccountKeyring(TEST_ACCOUNT)).toEqual({ keys: [] })
    await expect(updateAccountKeyring(TEST_ACCOUNT, add(key(2, 8)))).rejects.toThrow(AccountDataDeletedError)
    await rehydrateTestStorageAccount(TEST_ACCOUNT)
    expect(await readAccountKeyring(TEST_ACCOUNT)).toEqual({ keys: [] })
    await updateAccountKeyring(TEST_ACCOUNT, add(key(3, 9)))
    expect((await readAccountKeyring(TEST_ACCOUNT)).keys).toEqual([key(3, 9)])
  })
})
