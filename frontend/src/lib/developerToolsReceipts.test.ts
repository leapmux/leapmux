import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { addSetupBatch, listSetupBatches, resetBrowserStorageForTests, resetStorageAccountForTests, setStorageAccountForTests, storageAccountId } from './browserStorage'
import { setupSession, validateSetupBatch } from './developerToolsReceipts'
import { setWorkerTrustScopeReader } from './workerTrustScope'

let detach: () => void
let generation = 1
let abort: AbortController
function adopt() {
  const previous = abort
  previous?.abort()
  abort = new AbortController()
  const scope = {
    generation: generation++,
    userId: 'one',
    storageAccount: storageAccountId(),
    signal: abort.signal,
  }
  detach = setWorkerTrustScopeReader(() => scope)
}
const member = { workerId: 'w', destinationId: 'one', operationId: '936c64dc-b90c-4a83-a2fd-35f1ecea07bc' }

beforeEach(() => {
  vi.stubGlobal('indexedDB', new IDBFactory())
  resetBrowserStorageForTests()
  setStorageAccountForTests('one')
  adopt()
})
afterEach(() => {
  detach()
  resetBrowserStorageForTests()
  resetStorageAccountForTests()
  vi.unstubAllGlobals()
})

describe('setupSession', () => {
  it('prevents dispatch after a new login by the same account while storage commits', async () => {
    const old = setupSession()
    const before = old.remember([member], [])
    adopt()
    expect(old.signal.reason).toMatchObject({ name: 'AbortError' })
    await expect(before).rejects.toBe(old.signal.reason)
    expect(() => old.check()).toThrow(expect.objectContaining({ name: 'AbortError' }))
    const stored = await listSetupBatches(storageAccountId()!)
    expect(stored).toHaveLength(1)
    expect(stored[0]?.destinations).toEqual([member])
  })

  it('requires UUID strings even when an array converts to the same string', () => {
    const valid = {
      batchId: member.operationId,
      destinations: [member],
    }
    expect(() => validateSetupBatch(valid)).not.toThrow()
    expect(() => validateSetupBatch({
      ...valid,
      batchId: [valid.batchId] as unknown as string,
    })).toThrow(/invalid batch/)
    expect(() => validateSetupBatch({
      ...valid,
      destinations: [
        {
          ...member,
          operationId: [member.operationId] as unknown as string,
        },
      ],
    })).toThrow(/invalid destination/)
  })

  it('retains malformed records and returns the valid records for read-only use', async () => {
    const session = setupSession()
    const valid = await session.remember([member], [])
    const malformed = {
      batchId: member.operationId,
      destinations: [
        { ...member, destinationId: '' },
      ],
    }
    await addSetupBatch(storageAccountId()!, malformed, [valid])
    await expect(session.readHistory()).resolves.toEqual({
      batches: [valid],
      invalidBatchIds: [malformed.batchId],
    })
    await expect(session.history()).rejects.toThrow(/invalid destination/)
    expect(await listSetupBatches(storageAccountId()!)).toContainEqual(malformed)
  })

  it('preserves malformed outgoing records and refuses to treat them as empty history', () => {
    const invalidBatch = 'Stored setup history contains an invalid batch.'
    const invalidDestination = 'Stored setup history contains an invalid destination.'
    expect(() => validateSetupBatch({
      batchId: 'bad',
      destinations: [member],
    })).toThrow(invalidBatch)
    expect(() => validateSetupBatch({ batchId: member.operationId, destinations: [] })).toThrow(invalidBatch)
    expect(() => validateSetupBatch({
      batchId: member.operationId,
      destinations: [member, member],
    })).toThrow(invalidDestination)
    expect(() => validateSetupBatch({
      batchId: member.operationId,
      destinations: [
        { ...member, destinationId: '' },
      ],
    })).toThrow(invalidDestination)
  })
})
