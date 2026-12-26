import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { workerMetaSync } from '~/lib/workerMetaSync'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { syncRemoteWorkerAppearance } from './workerAppearance'

const mockUpdateWorkerAppearance = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerSystem: {
    renameWorker: vi.fn(),
    updateWorkerAppearance: (...args: unknown[]) => mockUpdateWorkerAppearance(...args),
  },
  workerAgent: { renameAgent: vi.fn() },
  workerTerminal: { renameTerminal: vi.fn() },
}))

describe('syncRemoteWorkerAppearance', () => {
  beforeEach(() => {
    resetStorageAccountForTests()
    setStorageAccountForTests('user-1')
    workerMetaSync.resetAll()
    mockUpdateWorkerAppearance.mockReset()
  })

  afterEach(() => {
    workerMetaSync.resetAll()
    resetStorageAccountForTests()
  })

  it('overlays pending appearance at 0 ms, sends clientId/clientSeq, and persists on commit', async () => {
    workerInfoStore.applyIdentity('w1', { name: 'Box', icon: 'os:linux', color: WorkerColor.ORANGE })
    workerMetaSync.applyAuthoritative('w1', {
      workerName: 'Box',
      workerAppearance: { icon: 'os:linux', color: WorkerColor.ORANGE },
    }, 0n)

    let resolveRpc!: (val: { icon: string, color: WorkerColor }) => void
    mockUpdateWorkerAppearance.mockImplementationOnce(() => new Promise((resolve) => {
      resolveRpc = resolve
    }))

    const promise = syncRemoteWorkerAppearance({
      workerId: 'w1',
      icon: 'lucide:rocket',
      color: WorkerColor.BLUE,
      online: true,
    })

    // Optimistic at 0 ms before RPC finishes.
    expect(workerMetaSync.pendingWorkerAppearance('w1')).toEqual({
      icon: 'lucide:rocket',
      color: WorkerColor.BLUE,
    })
    expect(workerInfoStore.getAppearance('w1')).toEqual({
      icon: 'lucide:rocket',
      color: WorkerColor.BLUE,
    })

    // Stale echo with ackedClientSeq=0 must stay masked.
    const stale = workerMetaSync.applyAuthoritative('w1', {
      workerAppearance: { icon: 'os:linux', color: WorkerColor.ORANGE },
    }, 0n)
    expect(stale.workerAppearance).toEqual({ icon: 'lucide:rocket', color: WorkerColor.BLUE })

    resolveRpc({ icon: 'lucide:rocket', color: WorkerColor.BLUE })
    const result = await promise
    expect(result).toEqual({ icon: 'lucide:rocket', color: WorkerColor.BLUE })
    expect(mockUpdateWorkerAppearance).toHaveBeenCalledWith('w1', expect.objectContaining({
      icon: 'lucide:rocket',
      color: WorkerColor.BLUE,
      clientSeq: 1n,
    }))

    // Acked echo settles pending state.
    workerMetaSync.applyAuthoritative('w1', {
      workerAppearance: { icon: 'lucide:rocket', color: WorkerColor.BLUE },
    }, 1n)
    expect(workerMetaSync.pendingWorkerAppearance('w1')).toBeUndefined()
    expect(workerInfoStore.getAppearance('w1')).toEqual({
      icon: 'lucide:rocket',
      color: WorkerColor.BLUE,
    })
  })

  it('rolls back optimistic appearance automatically when the RPC rejects', async () => {
    workerInfoStore.applyIdentity('w1', { icon: 'os:macos', color: WorkerColor.TEAL })
    workerMetaSync.applyAuthoritative('w1', {
      workerAppearance: { icon: 'os:macos', color: WorkerColor.TEAL },
    }, 0n)

    mockUpdateWorkerAppearance.mockRejectedValueOnce(new Error('invalid icon'))

    await expect(syncRemoteWorkerAppearance({
      workerId: 'w1',
      icon: 'lucide:rocket',
      color: WorkerColor.RED,
      online: true,
    })).rejects.toThrow('invalid icon')

    expect(workerMetaSync.pendingWorkerAppearance('w1')).toBeUndefined()
    expect(workerInfoStore.getAppearance('w1')).toEqual({
      icon: 'os:macos',
      color: WorkerColor.TEAL,
    })
  })

  it('refuses offline updates without issuing an RPC', async () => {
    await expect(syncRemoteWorkerAppearance({
      workerId: 'w1',
      icon: 'lucide:rocket',
      color: WorkerColor.RED,
      online: false,
    })).rejects.toThrow('Reconnect the Worker')
    expect(mockUpdateWorkerAppearance).not.toHaveBeenCalled()
  })
})
