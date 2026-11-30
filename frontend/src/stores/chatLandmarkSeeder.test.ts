import type { workerAgent } from '~/api/workerRpc'
import type { SeedAttempt } from '~/stores/chatLandmarks'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import {
  LandmarkKind,
  LandmarkSchema,
  ListLandmarksResponseSchema,
  MessageCompletion,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { createLandmarksStore } from '~/stores/chatLandmarks'
import { createLandmarkSeeder, MAX_LANDMARK_SEED_RESCHEDULES } from '~/stores/chatLandmarkSeeder'

function landmarksResponse(seqs: bigint[], minSeq: bigint | undefined, maxSeq: bigint | undefined) {
  return create(ListLandmarksResponseSchema, {
    landmarks: seqs.map(seq => create(LandmarkSchema, {
      seq,
      kind: LandmarkKind.USER_MESSAGE,
      completion: MessageCompletion.UNSPECIFIED,
      createdAt: '2026-11-25T01:53:41.146Z',
    })),
    minSeq,
    maxSeq,
  })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function harness() {
  const rpc = vi.fn<typeof workerAgent.listLandmarks>()
  const landmarks = createLandmarksStore()
  const seeder = createLandmarkSeeder({ listLandmarks: rpc, landmarks })
  return { rpc, landmarks, seeder }
}

describe('createLandmarkSeeder', () => {
  it('retries a first seed whose range stays indeterminate, then gives up after the bounded reschedules', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const { rpc, landmarks, seeder } = harness()
      rpc.mockResolvedValue(landmarksResponse([3n], undefined, undefined))

      await seeder.load('w1', 'a1')
      expect(rpc).toHaveBeenCalledTimes(1)
      expect(landmarks.get('a1').loaded).toBe(false)
      expect(warn).toHaveBeenCalledWith('landmarks seed retry scheduled', {
        agentId: 'a1',
        reason: 'first seed range indeterminate',
        rescheduleDepth: 0,
      })

      for (let i = 0; i < 20; i++) {
        await vi.runOnlyPendingTimersAsync()
        await Promise.resolve()
      }

      expect(rpc).toHaveBeenCalledTimes(MAX_LANDMARK_SEED_RESCHEDULES)
      expect(landmarks.get('a1').loaded).toBe(false)
      expect(warn).toHaveBeenCalledWith('landmarks seed gave up after retries', expect.objectContaining({
        agentId: 'a1',
        reason: 'first seed range indeterminate',
      }))
      expect(vi.getTimerCount()).toBe(0)
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('re-fetches when a live landmark change races the in-flight seed instead of seeding the stale snapshot', async () => {
    const { rpc, landmarks, seeder } = harness()
    const inflight = deferred<Awaited<ReturnType<typeof workerAgent.listLandmarks>>>()
    rpc
      .mockReturnValueOnce(inflight.promise)
      .mockResolvedValueOnce(landmarksResponse([2n], 2n, 2n))

    const load = seeder.load('w1', 'a1')
    landmarks.note('a1', {
      seq: 2n,
      kind: LandmarkKind.USER_MESSAGE,
      completion: MessageCompletion.UNSPECIFIED,
      atMs: 1000,
    })
    inflight.resolve(landmarksResponse([], 0n, 0n))
    await load

    expect(rpc).toHaveBeenCalledTimes(2)
    const data = landmarks.get('a1')
    expect(data.loaded).toBe(true)
    expect(data.landmarks.map(m => m.seq)).toEqual([2n])
  })

  it('discards an in-flight seed after deleting a sequence with no cached landmark', async () => {
    const { rpc, landmarks, seeder } = harness()
    const inflight = deferred<Awaited<ReturnType<typeof workerAgent.listLandmarks>>>()
    rpc
      .mockReturnValueOnce(inflight.promise)
      .mockResolvedValueOnce(landmarksResponse([1n], 1n, 1n))

    const load = seeder.load('w1', 'a1')
    landmarks.remove('a1', 2n)
    inflight.resolve(landmarksResponse([1n, 2n], 1n, 2n))
    await load

    expect(rpc).toHaveBeenCalledTimes(2)
    expect(landmarks.get('a1').landmarks.map(m => m.seq)).toEqual([1n])
  })

  it('stops the retry chain when the watch signal is aborted after a retry was scheduled', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const { rpc, landmarks, seeder } = harness()
      const controller = new AbortController()
      rpc.mockResolvedValue(landmarksResponse([3n], undefined, undefined))

      await seeder.load('w1', 'a1', controller.signal)
      expect(rpc).toHaveBeenCalledTimes(1)
      expect(vi.getTimerCount()).toBe(1)

      controller.abort()
      await vi.runOnlyPendingTimersAsync()

      expect(rpc).toHaveBeenCalledTimes(1)
      expect(vi.getTimerCount()).toBe(0)
      expect(landmarks.get('a1').loaded).toBe(false)
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('stops the pending retry chain on a reseed with an empty workerId', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const { rpc, seeder } = harness()
      rpc.mockResolvedValue(landmarksResponse([3n], undefined, undefined))
      await seeder.load('w1', 'a1')
      expect(rpc).toHaveBeenCalledTimes(1)
      expect(vi.getTimerCount()).toBe(1)

      await seeder.load('', 'a1')
      expect(vi.getTimerCount()).toBe(0)
      await vi.runOnlyPendingTimersAsync()
      expect(rpc).toHaveBeenCalledTimes(1)
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('cancels a pending retry timer when the agent is forgotten', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    try {
      const { rpc, landmarks, seeder } = harness()
      rpc.mockResolvedValue(landmarksResponse([3n], undefined, undefined))

      await seeder.load('w1', 'a1')
      expect(rpc).toHaveBeenCalledTimes(1)
      expect(vi.getTimerCount()).toBe(1)

      seeder.forget('a1')
      expect(vi.getTimerCount()).toBe(0)

      await vi.runOnlyPendingTimersAsync()
      expect(rpc).toHaveBeenCalledTimes(1)
      expect(landmarks.get('a1').loaded).toBe(false)
    }
    finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('seeds a landmark of the kind FAILED_ROW with its completion and parsed atMs', async () => {
    const { rpc, landmarks, seeder } = harness()
    const createdAt = '2026-11-25T01:53:41.146Z'
    rpc.mockResolvedValue(create(ListLandmarksResponseSchema, {
      landmarks: [
        create(LandmarkSchema, {
          seq: 7n,
          kind: LandmarkKind.FAILED_ROW,
          completion: MessageCompletion.ERROR,
          createdAt,
        }),
      ],
      minSeq: 1n,
      maxSeq: 10n,
    }))

    await seeder.load('w1', 'a1')
    expect(landmarks.get('a1').landmarks).toEqual([
      {
        seq: 7n,
        kind: LandmarkKind.FAILED_ROW,
        completion: MessageCompletion.ERROR,
        atMs: Date.parse(createdAt),
      },
    ])
  })

  it('seeds at the first attempt while 20 row updates with no landmark arrive during the request', async () => {
    const { rpc, landmarks, seeder } = harness()
    const inflight = deferred<Awaited<ReturnType<typeof workerAgent.listLandmarks>>>()
    rpc.mockReturnValueOnce(inflight.promise)

    const load = seeder.load('w1', 'a1')
    for (let seq = 1n; seq <= 20n; seq++)
      landmarks.clear('a1', seq)
    inflight.resolve(landmarksResponse([25n], 1n, 25n))
    await load

    expect(rpc).toHaveBeenCalledTimes(1)
    expect(landmarks.get('a1').loaded).toBe(true)
    expect(landmarks.get('a1').landmarks.map(m => m.seq)).toEqual([25n])
  })

  it('ends its attempt when the request rejects and when the seed is aborted', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    const { rpc, landmarks, seeder } = harness()
    const captured: Array<{ attempt: SeedAttempt, end: ReturnType<typeof vi.spyOn> }> = []
    const originalBeginSeed = landmarks.beginSeed
    vi.spyOn(landmarks, 'beginSeed').mockImplementation((agentId) => {
      const attempt = originalBeginSeed(agentId)
      const end = vi.spyOn(attempt, 'end')
      captured.push({ attempt, end })
      return attempt
    })
    try {
      rpc.mockRejectedValueOnce(new Error('network'))
      await seeder.load('w1', 'a1')
      expect(captured).toHaveLength(1)
      const rejected = captured[0]!
      expect(rejected.end).toHaveBeenCalledTimes(1)
      // An ended attempt must not remember a later clear.
      landmarks.clear('a1', 9n)
      landmarks.seed('a1', [
        {
          seq: 9n,
          kind: LandmarkKind.USER_MESSAGE,
          completion: MessageCompletion.UNSPECIFIED,
          atMs: 1000,
        },
      ], 1n, 10n, rejected.attempt)
      expect(landmarks.get('a1').landmarks.map(m => m.seq)).toEqual([9n])

      const controller = new AbortController()
      const inflight = deferred<Awaited<ReturnType<typeof workerAgent.listLandmarks>>>()
      rpc.mockReturnValueOnce(inflight.promise)
      const abortedLoad = seeder.load('w1', 'a1', controller.signal)
      controller.abort()
      inflight.resolve(landmarksResponse([9n], 1n, 10n))
      await abortedLoad

      expect(captured).toHaveLength(2)
      const aborted = captured[1]!
      expect(aborted.end).toHaveBeenCalledTimes(1)
      landmarks.clear('a1', 12n)
      landmarks.seed('a1', [
        {
          seq: 12n,
          kind: LandmarkKind.USER_MESSAGE,
          completion: MessageCompletion.UNSPECIFIED,
          atMs: 1000,
        },
      ], 1n, 12n, aborted.attempt)
      expect(landmarks.get('a1').landmarks.map(m => m.seq)).toEqual([12n])
    }
    finally {
      seeder.forget('a1')
      warn.mockRestore()
    }
  })
})
