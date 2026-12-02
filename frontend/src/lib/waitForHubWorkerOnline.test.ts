import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerClient } from '~/api/clients'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { waitForHubWorkerOnline } from './waitForHubWorkerOnline'

describe('waitForHubWorkerOnline', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('returns true immediately when the worker is already known online', async () => {
    const getWorker = vi.fn()
    const online = await waitForHubWorkerOnline('w-1', {
      isKnownOnline: id => id === 'w-1',
      getWorker,
    })
    expect(online).toBe(true)
    expect(getWorker).not.toHaveBeenCalled()
  })

  it('polls getWorker until online becomes true and respects timeout and abort', async () => {
    vi.useFakeTimers()
    try {
      const getWorker = vi.fn()
        .mockResolvedValueOnce({
          worker: { online: false },
        })
        .mockResolvedValueOnce({
          worker: { online: true },
        })

      const promise = waitForHubWorkerOnline('w-2', {
        getWorker,
        timeoutMs: 5_000,
        pollIntervalMs: 500,
      })
      await vi.advanceTimersByTimeAsync(500)
      await expect(promise).resolves.toBe(true)
      expect(getWorker).toHaveBeenCalledTimes(2)

      // Abort cancels immediately.
      const abort = new AbortController()
      const slowGet = vi.fn().mockResolvedValue({
        worker: { online: false },
      })
      const abortedPromise = waitForHubWorkerOnline('w-3', {
        signal: abort.signal,
        getWorker: slowGet,
        timeoutMs: 30_000,
        pollIntervalMs: 500,
      })
      await Promise.resolve()
      abort.abort()
      await expect(abortedPromise).resolves.toBe(false)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('forwards signal and clamped remaining timeoutMs to workerClient.getWorker', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T00:00:00Z'))
    try {
      const abort = new AbortController()
      const getWorkerSpy = vi.spyOn(workerClient, 'getWorker')
        .mockResolvedValueOnce({
          worker: create(WorkerSchema, { id: 'w-rpc', online: false }),
        } as never)
        .mockResolvedValueOnce({
          worker: create(WorkerSchema, { id: 'w-rpc', online: true }),
        } as never)

      const promise = waitForHubWorkerOnline('w-rpc', {
        signal: abort.signal,
        timeoutMs: 1_000,
        pollIntervalMs: 250,
      })
      await vi.advanceTimersByTimeAsync(250)
      await expect(promise).resolves.toBe(true)

      expect(getWorkerSpy).toHaveBeenCalledTimes(2)
      expect(getWorkerSpy).toHaveBeenNthCalledWith(
        1,
        { workerId: 'w-rpc' },
        { signal: abort.signal, timeoutMs: 1_000 },
      )
      expect(getWorkerSpy).toHaveBeenNthCalledWith(
        2,
        { workerId: 'w-rpc' },
        { signal: abort.signal, timeoutMs: 750 },
      )
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('backs off exponentially from 250ms up to 2000ms clamped to remaining deadline', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T00:00:00Z'))
    try {
      const callTimes: number[] = []
      const start = Date.now()
      const getWorker = vi.fn(async () => {
        callTimes.push(Date.now() - start)
        return {
          worker: { online: false },
        }
      })

      const promise = waitForHubWorkerOnline('w-backoff', {
        getWorker,
        timeoutMs: 10_000,
      })

      await vi.advanceTimersByTimeAsync(10_000)
      await expect(promise).resolves.toBe(false)

      // Intervals: 250, 375, 563, 845, 1268, 1902, 2000, 2000 (then clamped to deadline at 10_000).
      expect(callTimes).toEqual([
        0,
        250,
        625,
        1188,
        2033,
        3301,
        5203,
        7203,
        9203,
      ])
    }
    finally {
      vi.useRealTimers()
    }
  })
})
