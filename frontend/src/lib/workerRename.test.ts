import { Code } from '@connectrpc/connect'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { KEY_WORKER_NAMES, localStorageGet, resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { laneClientId, resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { workerMetaSync } from '~/lib/workerMetaSync'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred, settle } from '~/test-support/async'
import { syncRemoteWorkerName } from './workerRename'

const mockRenameWorker = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    renameAgent: vi.fn(),
  },
  workerTerminal: {
    renameTerminal: vi.fn(),
  },
  workerSystem: {
    renameWorker: (...args: unknown[]) => mockRenameWorker(...args),
  },
}))

describe('syncRemoteWorkerName', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetTabInstanceIdForTest()
    workerMetaSync.resetAll()
    resetStorageAccountForTests()
    setStorageAccountForTests('user-1')
    workerInfoStore.removeName('w1')
  })

  afterEach(() => {
    workerMetaSync.resetAll()
    workerInfoStore.removeName('w1')
    resetStorageAccountForTests()
  })

  it('applies a 0 ms optimistic rename in workerInfoStore and forwards worker-meta clientId and clientSeq', async () => {
    workerInfoStore.applyIdentity('w1', 'Old Box')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'Old Box' }, 0n)
    const rpc = deferred<{ name: string }>()
    mockRenameWorker.mockReturnValueOnce(rpc.promise)

    const promise = syncRemoteWorkerName({
      workerId: 'w1',
      name: '  Build   Box  ',
      online: true,
    })

    // 0 ms optimistic state before the RPC resolves without persisting unconfirmed name.
    expect(workerInfoStore.getName('w1')).toBe('Build Box')
    expect(workerMetaSync.pendingWorkerName('w1')).toBe('Build Box')
    expect(workerMetaSync.speculativeWorkerName('w1')).toBe('Build Box')
    expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)?.w1).toBe('Old Box')

    await settle()
    expect(mockRenameWorker).toHaveBeenCalledExactlyOnceWith('w1', {
      name: 'Build Box',
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })

    rpc.resolve({ name: 'Build Box' })
    await expect(promise).resolves.toBe('Build Box')
    expect(workerInfoStore.getName('w1')).toBe('Build Box')
    expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)?.w1).toBe('Build Box')
  })

  it('returns an empty string without calling RenameWorker when cleaning empties the name', async () => {
    workerInfoStore.applyIdentity('w1', 'Keep Me')
    const result = await syncRemoteWorkerName({
      workerId: 'w1',
      name: '  \u0000\u200B  ',
      online: true,
    })

    expect(result).toBe('')
    expect(mockRenameWorker).not.toHaveBeenCalled()
    expect(workerInfoStore.getName('w1')).toBe('Keep Me')
  })

  it('updates workerInfoStore locally without calling RenameWorker when offline', async () => {
    const result = await syncRemoteWorkerName({
      workerId: 'w1',
      name: 'Offline Box',
      online: false,
    })

    expect(result).toBe('Offline Box')
    expect(mockRenameWorker).not.toHaveBeenCalled()
    expect(workerInfoStore.getName('w1')).toBe('Offline Box')
  })

  it('rolls back workerInfoStore to the authoritative name when the server rejects RenameWorker', async () => {
    workerInfoStore.applyIdentity('w1', 'Original Name')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'Original Name' }, 0n)
    const err = new ChannelError('rpc', 'permission denied', { code: Code.PermissionDenied })
    mockRenameWorker.mockRejectedValueOnce(err)

    const promise = syncRemoteWorkerName({
      workerId: 'w1',
      name: 'Forbidden Name',
      online: true,
    })

    expect(workerInfoStore.getName('w1')).toBe('Forbidden Name')
    await expect(promise).rejects.toBe(err)
    expect(workerInfoStore.getName('w1')).toBe('Original Name')
    expect(workerMetaSync.pendingWorkerName('w1')).toBeUndefined()
    expect(workerMetaSync.speculativeWorkerName('w1')).toBe('Original Name')
    expect(localStorageGet<Record<string, string>>(KEY_WORKER_NAMES)?.w1).toBe('Original Name')
  })

  it('clears an unseeded optimistic name when RenameWorker fails on a cold workerInfoStore', async () => {
    const err = new Error('network down')
    mockRenameWorker.mockRejectedValueOnce(err)

    const promise = syncRemoteWorkerName({
      workerId: 'w1',
      name: 'Optimistic Only',
      online: true,
    })

    expect(workerInfoStore.getName('w1')).toBe('Optimistic Only')
    await expect(promise).rejects.toBe(err)
    expect(workerInfoStore.getName('w1')).toBe('')
  })

  it('suppresses stale WorkerIdentityState echoes until ackedClientSeq catches up (zero echo flicker)', async () => {
    workerInfoStore.applyIdentity('w1', 'Old Name')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'Old Name' }, 0n)
    const rpc = deferred<{ name: string }>()
    mockRenameWorker.mockReturnValueOnce(rpc.promise)

    const promise = syncRemoteWorkerName({
      workerId: 'w1',
      name: 'New Name',
      online: true,
    })

    // Stale Option 1b push while in flight (ackedClientSeq=0 < clientSeq=1):
    // even if authoritative storage receives 'Old Name', workerInfoStore overlays 'New Name'.
    const staleInFlight = workerMetaSync.applyAuthoritative('w1', { workerName: 'Old Name' }, 0n)
    expect(staleInFlight.workerName).toBe('New Name')
    workerInfoStore.applyIdentity('w1', 'Old Name')
    expect(workerInfoStore.getName('w1')).toBe('New Name')

    // RPC commits, still awaiting stream ack (ackedClientSeq=0 < clientSeq=1).
    rpc.resolve({ name: 'New Name' })
    await expect(promise).resolves.toBe('New Name')
    const staleAfterCommit = workerMetaSync.applyAuthoritative('w1', { workerName: 'Old Name' }, 0n)
    expect(staleAfterCommit.workerName).toBe('New Name')
    expect(workerMetaSync.engineFor('w1').pendingCount()).toBe(1)

    // Authoritative push catches up with ackedClientSeq=1: pending clears without flicker.
    const acked = workerMetaSync.applyAuthoritative('w1', { workerName: 'New Name' }, 1n)
    expect(acked.workerName).toBe('New Name')
    expect(workerMetaSync.engineFor('w1').pendingCount()).toBe(0)
    workerInfoStore.applyIdentity('w1', acked.workerName ?? '')
    expect(workerInfoStore.getName('w1')).toBe('New Name')
  })

  it('preserves a newer queued rename when an earlier rename fails, and sends monotonic clientSeqs', async () => {
    workerInfoStore.applyIdentity('w1', 'Start')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'Start' }, 0n)
    const firstRpc = deferred<{ name: string }>()
    const secondRpc = deferred<{ name: string }>()
    mockRenameWorker
      .mockReturnValueOnce(firstRpc.promise)
      .mockReturnValueOnce(secondRpc.promise)

    const p1 = syncRemoteWorkerName({ workerId: 'w1', name: 'First', online: true })
    const p2 = syncRemoteWorkerName({ workerId: 'w1', name: 'Second', online: true })
    expect(workerInfoStore.getName('w1')).toBe('Second')

    const rejection = new ChannelError('rpc', 'invalid', { code: Code.InvalidArgument })
    firstRpc.reject(rejection)
    await expect(p1).rejects.toBe(rejection)
    // Rollback of p1 must keep p2's newer speculative rename intact.
    expect(workerInfoStore.getName('w1')).toBe('Second')
    expect(workerMetaSync.speculativeWorkerName('w1')).toBe('Second')

    await settle()
    expect(mockRenameWorker).toHaveBeenNthCalledWith(2, 'w1', {
      name: 'Second',
      clientId: laneClientId('worker-meta'),
      clientSeq: 2n,
    })

    secondRpc.resolve({ name: 'Second' })
    await expect(p2).resolves.toBe('Second')
    expect(workerInfoStore.getName('w1')).toBe('Second')
  })

  it('rolls back workerInfoStore even if caller unmounted on the same account, but not across an account switch', async () => {
    workerInfoStore.applyIdentity('w1', 'Before')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'Before' }, 0n)
    let mounted = true
    const rpc1 = deferred<{ name: string }>()
    mockRenameWorker.mockReturnValueOnce(rpc1.promise)

    const p1 = syncRemoteWorkerName({
      workerId: 'w1',
      name: 'After',
      online: true,
      isCurrent: () => mounted,
    })
    expect(workerInfoStore.getName('w1')).toBe('After')

    mounted = false
    const err1 = new Error('rejected')
    rpc1.reject(err1)
    await expect(p1).rejects.toBe(err1)
    expect(workerInfoStore.getName('w1')).toBe('Before')

    // Now switch accounts while a rename is in flight: new account must remain untouched.
    const rpc2 = deferred<{ name: string }>()
    mockRenameWorker.mockReturnValueOnce(rpc2.promise)
    const p2 = syncRemoteWorkerName({
      workerId: 'w1',
      name: 'User1 Rename',
      online: true,
    })
    expect(workerInfoStore.getName('w1')).toBe('User1 Rename')

    setStorageAccountForTests('user-2')
    expect(workerMetaSync.pendingWorkerName('w1')).toBeUndefined()
    workerInfoStore.applyIdentity('w1', 'User2 Box')
    const err2 = new Error('rejected')
    rpc2.reject(err2)
    await expect(p2).rejects.toThrow('SyncEngine reset')
    expect(workerInfoStore.getName('w1')).toBe('User2 Box')
  })

  it('keeps clientSeq monotonic across transient workerMetaSync.resetWorker on the same tabInstanceId', async () => {
    workerInfoStore.applyIdentity('w1', 'Old Name')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'Old Name' }, 0n, { bootId: 'boot-1' })

    const rpc1 = deferred<{ name: string }>()
    mockRenameWorker.mockReturnValueOnce(rpc1.promise)
    const p1 = syncRemoteWorkerName({ workerId: 'w1', name: 'First Name', online: true })
    await settle()
    const seq1 = (mockRenameWorker.mock.calls[0]?.[1] as { clientSeq: bigint }).clientSeq
    rpc1.resolve({ name: 'First Name' })
    await expect(p1).resolves.toBe('First Name')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'First Name' }, seq1, { bootId: 'boot-1' })

    // Transient disconnect resets the per-Worker SyncEngine on the same page load,
    // while the Worker stays alive (same boot-1, clientAcks still holds seq1).
    workerMetaSync.resetWorker('w1')
    workerMetaSync.applyAuthoritative('w1', { workerName: 'First Name' }, seq1, { bootId: 'boot-1' })

    const rpc2 = deferred<{ name: string }>()
    mockRenameWorker.mockReturnValueOnce(rpc2.promise)
    const p2 = syncRemoteWorkerName({ workerId: 'w1', name: 'Second Name', online: true })
    await settle()
    const seq2 = (mockRenameWorker.mock.calls[1]?.[1] as { clientSeq: bigint }).clientSeq
    expect(seq2).toBeGreaterThan(seq1)

    // Stale stream echo carrying the previous ackedClientSeq (seq1) must NOT evict the new optimistic rename.
    workerMetaSync.applyAuthoritative('w1', { workerName: 'First Name' }, seq1, { bootId: 'boot-1' })
    expect(workerMetaSync.speculativeWorkerName('w1')).toBe('Second Name')

    rpc2.resolve({ name: 'Second Name' })
    await expect(p2).resolves.toBe('Second Name')
  })
})
