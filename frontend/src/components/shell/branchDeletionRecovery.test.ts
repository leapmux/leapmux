/// <reference types="vitest/globals" />
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { GetBranchDeletionStatusResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { ChannelError } from '~/lib/channelError'
import { deferred } from '~/test-support/async'
import { createBranchDeletionRecovery } from './branchDeletionRecovery'

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    getBranchDeletionStatus: vi.fn(),
    deleteBranch: vi.fn(),
  },
}))
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
}))

const query = vi.mocked(workerGit.getBranchDeletionStatus)
const repo = { workerId: 'worker', gitToplevel: '/repo' }
const COMMIT = '4f0c2a7b9d1e6f3a5c8b0d2e4f6a8c1b3d5e7f90'
const completed = create(GetBranchDeletionStatusResponseSchema, {
  outcome: {
    case: 'result',
    value: { checkedOutBranch: 'keep', deletedCommit: COMMIT },
  },
})

function setup(online = true) {
  const [connected, setConnected] = createSignal(online)
  const refresh = vi.fn(async () => 'updated')
  return createRoot((dispose) => {
    const recover = createBranchDeletionRecovery(connected, refresh)
    return {
      recover,
      setConnected,
      dispose,
      refresh,
    }
  })
}

describe('branch deletion recovery', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.resetAllMocks()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('waits for reconnect and refreshes the checkout once after a pending deletion settles', async () => {
    const { recover, setConnected, dispose, refresh } = setup(false)
    query.mockResolvedValueOnce(create(GetBranchDeletionStatusResponseSchema, {
      outcome: { case: 'pending', value: true },
    })).mockResolvedValueOnce(completed)
    recover(repo, 'id')
    recover(repo, 'id')
    expect(query).not.toHaveBeenCalled()
    setConnected(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(query).toHaveBeenCalledExactlyOnceWith('worker', { operationId: 'id' }, expect.objectContaining({
      signal: expect.any(AbortSignal),
    }))
    expect(refresh).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(5000)
    expect(refresh).toHaveBeenCalledExactlyOnceWith('worker', '/repo')
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith(
      `Branch deleted in /repo. The branch pointed at commit ${COMMIT}.`,
      {
        label: 'Copy Commit ID',
        run: expect.any(Function),
      },
    )
    setConnected(false)
    setConnected(true)
    expect(query).toHaveBeenCalledTimes(2)
    expect(workerGit.deleteBranch).not.toHaveBeenCalled()
    dispose()
  })

  it.each([
    create(GetBranchDeletionStatusResponseSchema),
    create(GetBranchDeletionStatusResponseSchema, {
      outcome: { case: 'refusal', value: 'checkout refused' },
    }),
    create(GetBranchDeletionStatusResponseSchema, {
      outcome: {
        case: 'result',
        value: { deletionError: 'branch locked' },
      },
    }),
  ])('reports an uncertain or unsuccessful deletion after another disconnect with %j', async (response) => {
    const { recover, setConnected, dispose, refresh } = setup()
    query.mockRejectedValueOnce(new ChannelError('transport', 'offline')).mockResolvedValueOnce(response)
    recover(repo, 'lost')
    await vi.advanceTimersByTimeAsync(0)
    setConnected(false)
    await vi.advanceTimersByTimeAsync(5000)
    expect(query).toHaveBeenCalledOnce()
    setConnected(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(refresh).toHaveBeenCalledOnce()
    expect(showInfoToast).not.toHaveBeenCalled()
    expect(showWarnToast).toHaveBeenCalledOnce()
    expect(workerGit.deleteBranch).not.toHaveBeenCalled()
    dispose()
  })

  it('stops after a permanent client rejection', async () => {
    const { recover, dispose, refresh } = setup()
    query.mockRejectedValue(new ChannelError('client', 'access revoked'))
    recover(repo, 'refused')
    await vi.advanceTimersByTimeAsync(10000)
    expect(query).toHaveBeenCalledOnce()
    expect(refresh).toHaveBeenCalledOnce()
    expect(showWarnToast).toHaveBeenCalledOnce()
    dispose()
  })

  it('discards a late status reply after the shell is disposed', async () => {
    const pending = deferred<typeof completed>()
    query.mockReturnValueOnce(pending.promise)
    const { recover, dispose, refresh } = setup()
    recover(repo, 'late')
    expect(query).toHaveBeenCalledOnce()
    dispose()
    expect(query.mock.calls[0]?.[2]?.signal?.aborted).toBe(true)
    pending.resolve(completed)
    await vi.advanceTimersByTimeAsync(10000)
    expect(refresh).not.toHaveBeenCalled()
    expect(showInfoToast).not.toHaveBeenCalled()
  })
})
