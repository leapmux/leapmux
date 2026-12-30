import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { LayoutRecordsSchema, LayoutSyncSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import * as storage from '~/lib/browserStorage'
import { orderedLayoutRecords } from '~/test-support/orderedLayoutRecords'
import { rehydrateTestStorageAccount, useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import { createLayoutCheckpointStream, handOffLayoutCheckpoint, loadLayoutCheckpoint, saveLayoutCheckpoint } from './layoutCheckpoint'
import { applyLayoutRecords } from './layoutSync'

useTestStorage()

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  handOffLayoutCheckpoint()
})

function graph(letter = 'T', position = 'n') {
  const records = create(LayoutRecordsSchema, {
    workspaces: [{ workspaceId: 'w', rootNodeId: 't', locationsArranged: true, locationRanks: letter === 'B' ? [] : [{ workerId: 'worker', locationId: new Uint8Array(32).fill(7) }], pins: [{ pinId: 'p', workerId: 'worker' }] }],
    nodes: [{ nodeId: 't', workspaceId: 'w', kind: NodeKind.LEAF }],
    groups: [{
      workspaceId: 'w',
      tileId: 't',
      workerId: 'worker',
      sharedPrefixLengths: [0, 1],
      tabs: ['a', 'b'].map((tabId, i) => ({
        tab: { tabId, tabType: TabType.FILE },
        position: i ? 'b' : position,
        createdRev: 9007199254740993n + BigInt(i),
        displayMode: 0,
      })),
    }],
  })
  const sync = create(LayoutSyncSchema, {
    userId: TEST_USER_ID,
    rev: 42n,
    snapshotId: letter.repeat(48),
    body: { case: 'records', value: records },
  })
  return applyLayoutRecords(sync, records, TEST_USER_ID)
}

describe('layout checkpoints', () => {
  it('keeps an exact graph with its ID across replacement in another tab and takes it once', async () => {
    await rehydrateTestStorageAccount(TEST_ACCOUNT)
    const initial = graph()
    saveLayoutCheckpoint(TEST_ACCOUNT, initial)
    await storage.flushStorageWrites()
    const candidate = await loadLayoutCheckpoint(TEST_ACCOUNT)
    expect(candidate?.baseline).toEqual(initial)
    handOffLayoutCheckpoint(candidate)
    saveLayoutCheckpoint(TEST_ACCOUNT, graph('B', 'x'))
    await storage.flushStorageWrites()
    const stream = createLayoutCheckpointStream()
    expect(stream.beginAttempt(TEST_ACCOUNT).baseline).toEqual(initial)
    stream.reset()
    expect(stream.beginAttempt(TEST_ACCOUNT).baseline).toBeUndefined()
    stream.dispose()
    expect((await loadLayoutCheckpoint(TEST_ACCOUNT))?.baseline).toEqual(graph('B', 'x'))
    saveLayoutCheckpoint(TEST_ACCOUNT, graph('D', 'n'.repeat(2 * 1024 * 1024)))
    await storage.flushStorageWrites()
    expect(await loadLayoutCheckpoint(TEST_ACCOUNT)).toBeUndefined()
  })

  it.each([[3, 1, 2], []].map(order => ({ order })))('resumes a stored workspace with location order $order', async ({ order }) => {
    await rehydrateTestStorageAccount(TEST_ACCOUNT)
    const first = create(LayoutSyncSchema, { userId: TEST_USER_ID, rev: 11n, snapshotId: 'A'.repeat(48) })
    const initial = applyLayoutRecords(first, orderedLayoutRecords(order), TEST_USER_ID)
    saveLayoutCheckpoint(TEST_ACCOUNT, initial)
    await storage.flushStorageWrites()
    const candidate = await loadLayoutCheckpoint(TEST_ACCOUNT)
    expect(candidate?.baseline).toEqual(initial)
    handOffLayoutCheckpoint(candidate)
    const stream = createLayoutCheckpointStream()
    try {
      const baseline = stream.beginAttempt(TEST_ACCOUNT).baseline!
      const next = create(LayoutSyncSchema, { ...first, rev: 12n, baseId: first.snapshotId, snapshotId: 'B'.repeat(48) })
      const records = orderedLayoutRecords(order, true)
      const patch = create(LayoutRecordsSchema, { groups: [records.groups[1]!] })
      const resumed = applyLayoutRecords(next, patch, TEST_USER_ID, baseline)
      expect(resumed).toEqual(applyLayoutRecords({ ...next, baseId: '' }, records, TEST_USER_ID))
      expect(resumed.state.workspaces.workspace).toMatchObject({
        locationsArranged: true,
        locationRanks: records.workspaces[0]!.locationRanks.map(rank => ({ workerId: rank.workerId, locationId: rank.locationId })),
      })
      expect(() => applyLayoutRecords({ ...next, baseId: 'C'.repeat(48) }, patch, TEST_USER_ID, baseline)).toThrow('Invalid layout update')
    }
    finally {
      stream.dispose()
    }
  })

  it('drops an unconfirmed candidate if a failed dial retries at its expiry', async () => {
    await rehydrateTestStorageAccount(TEST_ACCOUNT)
    const initial = graph()
    saveLayoutCheckpoint(TEST_ACCOUNT, initial)
    await storage.flushStorageWrites()
    const candidate = await loadLayoutCheckpoint(TEST_ACCOUNT)
    handOffLayoutCheckpoint(candidate)
    const stream = createLayoutCheckpointStream()
    try {
      expect(stream.beginAttempt(TEST_ACCOUNT).baseline).toEqual(initial)
      vi.spyOn(Date, 'now').mockReturnValue(candidate!.expiresAt)
      expect(stream.beginAttempt(TEST_ACCOUNT).baseline).toBeUndefined()
    }
    finally {
      stream.dispose()
    }
  })

  it('ignores damaged, foreign, oversized and expired candidates', async () => {
    const saved = create(LayoutSyncSchema, { userId: TEST_USER_ID, snapshotId: 'A'.repeat(48), body: { case: 'records', value: {} } })
    const bytes = toBinary(LayoutSyncSchema, saved)
    for (const value of [
      bytes.slice(0, -1),
      new Uint8Array(2 * 1024 * 1024 + 1),
      toBinary(LayoutSyncSchema, { ...saved, userId: 'other' }),
      toBinary(LayoutSyncSchema, { ...saved, baseId: 'C'.repeat(48) }),
      'not a layout',
    ]) {
      await storage.localStorageStore(storage.KEY_LAYOUT_CHECKPOINT, value).durable
      expect(await loadLayoutCheckpoint(TEST_ACCOUNT)).toBeUndefined()
    }
    await storage.localStorageStore(storage.KEY_LAYOUT_CHECKPOINT, bytes).durable
    const result = await storage.readPreparedLayoutCheckpoint(TEST_ACCOUNT)
    vi.spyOn(Date, 'now').mockReturnValue(result!.expiresAt)
    expect(await loadLayoutCheckpoint(TEST_ACCOUNT)).toBeUndefined()
  })

  it('coalesces edits, skips revision-only changes and cancels pending writes on account changes and disposal', () => {
    vi.useFakeTimers()
    const store = vi.spyOn(storage, 'localStorageStore').mockReturnValue({ durable: Promise.resolve(false), refused: true })
    const stream = createLayoutCheckpointStream()
    stream.accept(graph())
    expect(store).not.toHaveBeenCalled()
    vi.advanceTimersByTime(50)
    expect(store).toHaveBeenCalledTimes(1)
    stream.accept(graph('A'))
    const attempt = stream.beginAttempt(TEST_ACCOUNT)
    const last = graph('B', 'x')
    stream.accept(last)
    vi.advanceTimersByTime(4900)
    expect(store).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(100)
    expect(store).toHaveBeenCalledTimes(2)
    const [key, bytes] = store.mock.calls[1]!
    expect(key).toBe(storage.KEY_LAYOUT_CHECKPOINT)
    if (!(bytes instanceof Uint8Array))
      throw new Error('Expected a serialized layout checkpoint')
    const saved = fromBinary(LayoutSyncSchema, bytes)
    if (saved.body.case !== 'records')
      throw new Error('Expected a complete layout')
    expect(saved.baseId).toBe('')
    expect(applyLayoutRecords(saved, saved.body.value, TEST_USER_ID)).toEqual(last)
    expect(attempt.baseline).toBe(last)
    stream.accept({ ...last, id: 'C'.repeat(48), state: { ...last.state, rev: 43n } })
    vi.advanceTimersByTime(6000)
    expect(store).toHaveBeenCalledTimes(2)
    stream.accept(graph('D'))
    storage.setStorageAccountForTests('other')
    vi.advanceTimersByTime(6000)
    expect(attempt.baseline).toBeUndefined()
    expect(stream.beginAttempt(null).baseline).toBeUndefined()
    storage.setStorageAccountForTests(TEST_USER_ID)
    stream.accept(graph('E'))
    stream.dispose()
    vi.runAllTimers()
    expect(store).toHaveBeenCalledTimes(2)
  })
})
