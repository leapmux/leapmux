import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { installSerializedWorkerHandler } from './workerMessageQueue'

interface TestReq {
  type: 'work' | 'other'
  id: number
}

interface TestRes {
  id: number
  value: string
}

describe('installSerializedWorkerHandler', () => {
  let originalOnMessage: typeof globalThis.onmessage
  let originalPostMessage: typeof globalThis.postMessage

  beforeEach(() => {
    originalOnMessage = globalThis.onmessage
    originalPostMessage = globalThis.postMessage
  })

  afterEach(() => {
    globalThis.onmessage = originalOnMessage
    globalThis.postMessage = originalPostMessage
    vi.restoreAllMocks()
  })

  it('ignores non-matching message types and preserves strict arrival order across overlapping requests', async () => {
    const posted: TestRes[] = []
    globalThis.postMessage = ((msg: TestRes) => {
      posted.push(msg)
    }) as typeof globalThis.postMessage

    const first = deferred<TestRes>()
    const started: number[] = []
    installSerializedWorkerHandler<TestReq, TestRes>('work', 'testWorker', async (msg) => {
      started.push(msg.id)
      if (msg.id === 1)
        return first.promise
      return { id: msg.id, value: `done-${msg.id}` }
    })

    const handler = globalThis.onmessage as unknown as (e: MessageEvent<TestReq>) => Promise<void> | undefined
    expect(handler({
      data: { type: 'other', id: 0 },
    } as MessageEvent<TestReq>)).toBeUndefined()
    expect(handler({ data: null as unknown as TestReq } as MessageEvent<TestReq>)).toBeUndefined()

    const p1 = handler({
      data: { type: 'work', id: 1 },
    } as MessageEvent<TestReq>)
    const p2 = handler({
      data: { type: 'work', id: 2 },
    } as MessageEvent<TestReq>)
    await Promise.resolve()
    // Request 2 must not begin executing until Request 1 finishes and posts.
    expect(started).toEqual([1])
    expect(posted).toEqual([])

    first.resolve({ id: 1, value: 'done-1' })
    await Promise.all([p1, p2])

    expect(started).toEqual([1, 2])
    expect(posted).toEqual([
      { id: 1, value: 'done-1' },
      { id: 2, value: 'done-2' },
    ])
  })

  it('logs a rejecting request without posting for it or stalling queued requests behind it', async () => {
    const posted: TestRes[] = []
    globalThis.postMessage = ((msg: TestRes) => {
      posted.push(msg)
    }) as typeof globalThis.postMessage
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})

    installSerializedWorkerHandler<TestReq, TestRes>('work', 'testWorker', async (msg) => {
      if (msg.id === 1)
        throw new Error('boom')
      return { id: msg.id, value: 'recovered' }
    })

    const handler = globalThis.onmessage as unknown as (e: MessageEvent<TestReq>) => Promise<void> | undefined
    const p1 = handler({
      data: { type: 'work', id: 1 },
    } as MessageEvent<TestReq>)
    const p2 = handler({
      data: { type: 'work', id: 2 },
    } as MessageEvent<TestReq>)

    await expect(p1).rejects.toThrow('boom')
    await p2

    expect(errorSpy).toHaveBeenCalledTimes(1)
    expect(errorSpy.mock.calls[0]?.[0]).toContain('[testWorker]')
    expect(posted).toEqual([
      { id: 2, value: 'recovered' },
    ])
  })
})
