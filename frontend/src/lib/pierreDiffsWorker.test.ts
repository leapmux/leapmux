import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'

const ensureHighlightsWasmMock = vi.hoisted(() => vi.fn<() => Promise<boolean>>())
const workerScriptLoadedMock = vi.hoisted(() => vi.fn())
const workerReceivedMessages = vi.hoisted(() => [] as unknown[])

vi.mock('./highlightsCore', () => ({
  ensureHighlightsWasm: ensureHighlightsWasmMock,
}))

vi.mock('@pierre/diffs/worker/worker.js', () => {
  workerScriptLoadedMock()
  globalThis.addEventListener('message', (event: Event) => {
    workerReceivedMessages.push((event as MessageEvent).data)
  })
  return {}
})

const registeredMessageListeners: EventListenerOrEventListenerObject[] = []
const realAddEventListener = globalThis.addEventListener.bind(globalThis)

beforeEach(() => {
  vi.spyOn(globalThis, 'addEventListener').mockImplementation((
    type: string,
    listener: EventListenerOrEventListenerObject,
    options?: boolean | AddEventListenerOptions,
  ) => {
    if (type === 'message')
      registeredMessageListeners.push(listener)
    realAddEventListener(type, listener, options)
  })
})

afterEach(() => {
  for (const listener of registeredMessageListeners.splice(0))
    globalThis.removeEventListener('message', listener)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  ensureHighlightsWasmMock.mockReset()
  workerScriptLoadedMock.mockReset()
  workerReceivedMessages.length = 0
})

describe('pierreDiffsWorker', () => {
  it('buffers incoming messages until highlights WASM initializes and replays them to Pierre handlers in order', async () => {
    const wasmGate = deferred<boolean>()
    ensureHighlightsWasmMock.mockReturnValueOnce(wasmGate.promise)

    vi.resetModules()
    await import('./pierreDiffsWorker')

    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'initialize', id: 'req_1' },
    }))
    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'diff', id: 'req_2' },
    }))
    expect(workerScriptLoadedMock).not.toHaveBeenCalled()
    expect(workerReceivedMessages).toEqual([])

    wasmGate.resolve(true)
    await vi.waitFor(() => {
      expect(workerReceivedMessages).toHaveLength(2)
    })

    expect(workerScriptLoadedMock).toHaveBeenCalledTimes(1)
    expect(workerReceivedMessages).toEqual([
      { type: 'initialize', id: 'req_1' },
      { type: 'diff', id: 'req_2' },
    ])
  })

  it('replies with an error for buffered and subsequent requests with string ids when WASM returns false', async () => {
    const posted: unknown[] = []
    vi.stubGlobal('postMessage', (payload: unknown) => {
      posted.push(payload)
    })
    const wasmGate = deferred<boolean>()
    ensureHighlightsWasmMock.mockReturnValueOnce(wasmGate.promise)

    vi.resetModules()
    await import('./pierreDiffsWorker')

    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'initialize', id: 'req_1' },
    }))
    // Non-object and non-string-id messages are ignored without throwing.
    globalThis.dispatchEvent(new MessageEvent('message', { data: null }))
    globalThis.dispatchEvent(new MessageEvent('message', { data: 'raw-string' }))
    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'initialize', id: 42 },
    }))

    wasmGate.resolve(false)
    await vi.waitFor(() => {
      expect(posted).toHaveLength(1)
    })
    expect(posted).toEqual([
      {
        type: 'error',
        id: 'req_1',
        error: 'Failed to initialize @pierre/highlights WebAssembly in diffs worker',
      },
    ])
    expect(workerScriptLoadedMock).not.toHaveBeenCalled()

    // Subsequent requests also receive the same initialization failure reply.
    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'diff', id: 'req_2' },
    }))
    expect(posted).toHaveLength(2)
    expect(posted[1]).toEqual({
      type: 'error',
      id: 'req_2',
      error: 'Failed to initialize @pierre/highlights WebAssembly in diffs worker',
    })
  })

  it('stringifies non-Error rejections from WASM initialization into error replies', async () => {
    const posted: unknown[] = []
    vi.stubGlobal('postMessage', (payload: unknown) => {
      posted.push(payload)
    })
    ensureHighlightsWasmMock.mockRejectedValueOnce('network offline')

    vi.resetModules()
    await import('./pierreDiffsWorker')

    globalThis.dispatchEvent(new MessageEvent('message', {
      data: { type: 'initialize', id: 'req_err' },
    }))

    await vi.waitFor(() => {
      expect(posted).toHaveLength(1)
    })
    expect(posted).toEqual([
      {
        type: 'error',
        id: 'req_err',
        error: 'network offline',
      },
    ])
  })
})
