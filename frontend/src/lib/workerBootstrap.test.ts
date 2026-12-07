import { afterEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { bootstrapModuleWorker } from './workerBootstrap'

afterEach(() => {
  globalThis.onmessage = null
})

describe('bootstrapModuleWorker', () => {
  it('buffers incoming messages until load resolves and replays them in arrival order with transferred ports', async () => {
    const target = new EventTarget()
    const gate = deferred<void>()
    const received: Array<{ data: unknown, portCount: number, firstPort: MessagePort | undefined }> = []

    const ready = bootstrapModuleWorker(async () => {
      await gate.promise
      target.addEventListener('message', (rawEvent: Event) => {
        const event = rawEvent as MessageEvent
        received.push({
          data: event.data,
          portCount: event.ports.length,
          firstPort: event.ports[0],
        })
      })
    }, { target })

    const channel = new MessageChannel()
    try {
      target.dispatchEvent(new MessageEvent('message', {
        data: { seq: 1 },
        ports: [channel.port2],
      }))
      target.dispatchEvent(new MessageEvent('message', {
        data: { seq: 2 },
      }))
      expect(received).toEqual([])

      gate.resolve()
      expect(await ready).toBe(true)

      expect(received).toEqual([
        {
          data: { seq: 1 },
          portCount: 1,
          firstPort: channel.port2,
        },
        {
          data: { seq: 2 },
          portCount: 0,
          firstPort: undefined,
        },
      ])

      // Subsequent messages bypass the buffer and reach the loaded listener directly.
      target.dispatchEvent(new MessageEvent('message', {
        data: { seq: 3 },
      }))
      expect(received).toHaveLength(3)
      expect(received[2]).toEqual({
        data: { seq: 3 },
        portCount: 0,
        firstPort: undefined,
      })
    }
    finally {
      channel.port1.close()
      channel.port2.close()
    }
  })

  it('prevents a listener registered mid-load from seeing live messages before buffered messages replay', async () => {
    const target = new EventTarget()
    const registered = deferred<void>()
    const finish = deferred<void>()
    const order: number[] = []

    const ready = bootstrapModuleWorker(async () => {
      target.addEventListener('message', (rawEvent: Event) => {
        const event = rawEvent as MessageEvent<{ seq: number }>
        order.push(event.data.seq)
      })
      registered.resolve()
      await finish.promise
    }, { target })

    target.dispatchEvent(new MessageEvent('message', {
      data: { seq: 1 },
    }))
    await registered.promise
    target.dispatchEvent(new MessageEvent('message', {
      data: { seq: 2 },
    }))
    expect(order).toEqual([])

    finish.resolve()
    expect(await ready).toBe(true)
    expect(order).toEqual([1, 2])
  })

  it('replays buffered messages to globalThis.onmessage handlers', async () => {
    const gate = deferred<void>()
    const received: unknown[] = []

    const ready = bootstrapModuleWorker(async () => {
      await gate.promise
      globalThis.onmessage = (event: MessageEvent) => {
        received.push(event.data)
      }
    })

    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'first' },
    }))
    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'second' },
    }))
    expect(received).toEqual([])

    gate.resolve()
    expect(await ready).toBe(true)
    expect(received).toEqual([
      { type: 'first' },
      { type: 'second' },
    ])
  })

  it('delivers buffered and subsequent messages to onLoadFailure when load rejects', async () => {
    const target = new EventTarget()
    const gate = deferred<void>()
    const failure = new Error('wasm init failed')
    const failed: Array<{ data: unknown, error: unknown }> = []

    const ready = bootstrapModuleWorker(
      () => gate.promise,
      {
        target,
        onLoadFailure: (event, error) => {
          failed.push({ data: event.data, error })
        },
      },
    )

    target.dispatchEvent(new MessageEvent('message', {
      data: { id: 'req_1' },
    }))
    target.dispatchEvent(new MessageEvent('message', {
      data: { id: 'req_2' },
    }))
    expect(failed).toEqual([])

    gate.reject(failure)
    expect(await ready).toBe(false)
    expect(failed).toEqual([
      {
        data: { id: 'req_1' },
        error: failure,
      },
      {
        data: { id: 'req_2' },
        error: failure,
      },
    ])

    target.dispatchEvent(new MessageEvent('message', {
      data: { id: 'req_3' },
    }))
    expect(failed).toHaveLength(3)
    expect(failed[2]).toEqual({
      data: { id: 'req_3' },
      error: failure,
    })
  })

  it('handles synchronous throws from load through onLoadFailure', async () => {
    const target = new EventTarget()
    const failure = new Error('sync boom')
    const onLoadFailure = vi.fn()

    const ready = bootstrapModuleWorker(
      () => {
        throw failure
      },
      { target, onLoadFailure },
    )

    target.dispatchEvent(new MessageEvent('message', {
      data: { id: 'req_sync' },
    }))
    expect(await ready).toBe(false)
    expect(onLoadFailure).toHaveBeenCalledTimes(1)
    expect(onLoadFailure.mock.calls[0]?.[0]).toBeInstanceOf(MessageEvent)
    expect((onLoadFailure.mock.calls[0]?.[0] as MessageEvent).data).toEqual({ id: 'req_sync' })
    expect(onLoadFailure.mock.calls[0]?.[1]).toBe(failure)
  })

  it('surfaces uncaught load failures via reportUncaughtError when onLoadFailure is omitted', async () => {
    const target = new EventTarget()
    const failure = new Error('chunk fetch failed')
    const reportUncaughtError = vi.fn()

    const ready = bootstrapModuleWorker(
      () => Promise.reject(failure),
      { target, reportUncaughtError },
    )

    target.dispatchEvent(new MessageEvent('message', {
      data: { id: 'dropped' },
    }))
    expect(await ready).toBe(false)
    expect(reportUncaughtError).toHaveBeenCalledTimes(1)
    expect(reportUncaughtError).toHaveBeenCalledWith(failure)

    // After failure without onLoadFailure, the buffer listener is removed and
    // later messages do not trigger duplicate error reports.
    target.dispatchEvent(new MessageEvent('message', {
      data: { id: 'later' },
    }))
    expect(reportUncaughtError).toHaveBeenCalledTimes(1)
  })

  it('completes cleanly when zero messages arrive before load resolves', async () => {
    const target = new EventTarget()
    const received: unknown[] = []

    const ready = bootstrapModuleWorker(async () => {
      target.addEventListener('message', (rawEvent: Event) => {
        received.push((rawEvent as MessageEvent).data)
      })
    }, { target })

    expect(await ready).toBe(true)
    expect(received).toEqual([])

    target.dispatchEvent(new MessageEvent('message', {
      data: 'after-load',
    }))
    expect(received).toEqual(['after-load'])
  })

  it('replays synthetic message events even when ports is absent', async () => {
    const target = new EventTarget()
    const gate = deferred<void>()
    const received: Array<{ data: unknown, portsLength: number }> = []

    const ready = bootstrapModuleWorker(async () => {
      await gate.promise
      target.addEventListener('message', (rawEvent: Event) => {
        const event = rawEvent as MessageEvent
        received.push({
          data: event.data,
          portsLength: event.ports.length,
        })
      })
    }, { target })

    const synthetic = Object.assign(new Event('message'), {
      data: { ok: true },
    })
    target.dispatchEvent(synthetic)
    gate.resolve()
    expect(await ready).toBe(true)

    expect(received).toEqual([
      {
        data: { ok: true },
        portsLength: 0,
      },
    ])
  })
})
