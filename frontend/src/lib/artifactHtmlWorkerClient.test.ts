import type { PreviewRequest } from './artifactHtmlProtocol'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { HTML_PREVIEW_LIMITS } from './artifactHtmlProtocol'
import { createArtifactHtmlWorkerClient } from './artifactHtmlWorkerClient'

afterEach(() => vi.useRealTimers())

describe('createArtifactHtmlWorkerClient', () => {
  it.each([
    'prepare',
    'start',
    'input',
    'timer',
    'motion',
  ] as const)('enforces the Worker deadline for a stalled %s request', async (stalled) => {
    vi.useFakeTimers()
    const identity = { previewId: 'p1', runGeneration: 1, requestId: 0 }
    const requests: PreviewRequest[] = []
    let workerPort!: MessagePort
    let receiveRequest: (request: PreviewRequest) => void
    const nextRequest = () => new Promise<PreviewRequest>((resolve) => {
      receiveRequest = resolve
    })
    const terminate = vi.fn()
    const worker = {
      postMessage: vi.fn((_message: unknown, [port]: MessagePort[]) => {
        workerPort = port!
        workerPort.onmessage = (message: MessageEvent<PreviewRequest>) => {
          requests.push(message.data)
          receiveRequest(message.data)
        }
        workerPort.postMessage({ ...identity, type: 'ready' })
      }),
      terminate,
    } as unknown as Worker
    let indicateReady!: () => void
    const ready = new Promise<void>((resolve) => {
      indicateReady = resolve
    })
    let indicateStarted!: () => void
    const started = new Promise<void>((resolve) => {
      indicateStarted = resolve
    })
    const onFailure = vi.fn()
    const client = createArtifactHtmlWorkerClient('p1', 1, '<button>Run</button>', false, {
      onTree: vi.fn(),
      onStarted: indicateStarted,
      onReady: indicateReady,
      onLog: vi.fn(),
      onPatches: vi.fn(),
      onFailure,
    }, () => worker)
    try {
      const init = await nextRequest()
      expect(init.type).toBe('init')
      workerPort.postMessage({
        ...identity,
        requestId: init.requestId,
        type: 'tree',
        nodes: [
          {
            id: 'n0',
            parentId: null,
            tag: 'button',
            attributes: [],
            declarations: [],
          },
        ],
        style: [],
        keyframes: [],
        scripts: true,
      })
      workerPort.postMessage({ ...identity, requestId: init.requestId, type: 'done' })
      await ready
      expect(requests).toHaveLength(1)
      const preparing = nextRequest()
      client.start([])
      await vi.advanceTimersByTimeAsync(1000 / HTML_PREVIEW_LIMITS.rate + 1)
      expect(await preparing).toEqual({ ...identity, type: 'prepare', controls: [] })

      const scriptTimeout = 1000 + HTML_PREVIEW_LIMITS.requestTimeoutMs
      const elapsed = scriptTimeout + 1
      await vi.advanceTimersByTimeAsync(elapsed)
      expect(onFailure).not.toHaveBeenCalled()
      expect(requests).toHaveLength(2)
      if (stalled === 'prepare') {
        await vi.advanceTimersByTimeAsync(HTML_PREVIEW_LIMITS.startupTimeoutMs - elapsed)
        expect(terminate).toHaveBeenCalledOnce()
        expect(onFailure).toHaveBeenCalledWith({ reason: 'The isolated preview interpreter could not be loaded.' })
        expect(requests).toHaveLength(2)
        return
      }
      const running = nextRequest()
      workerPort.postMessage({ ...identity, type: 'prepared' })
      const start = await running
      expect(start).toEqual({ ...identity, requestId: init.requestId + 1, type: 'start' })

      await vi.advanceTimersByTimeAsync(scriptTimeout - 1)
      expect(terminate).not.toHaveBeenCalled()
      if (stalled !== 'start') {
        const pending = nextRequest()
        if (stalled === 'timer') {
          workerPort.postMessage({
            ...start,
            type: 'timerScheduled',
            timerId: '1',
            delayMs: 1,
            frame: false,
          })
        }
        workerPort.postMessage({ ...start, type: 'done' })
        await started
        if (stalled === 'input')
          client.input('n0', 'click')
        else if (stalled === 'motion')
          client.motion(true)
        else
          await vi.advanceTimersByTimeAsync(1)
        expect(await pending).toMatchObject({ type: stalled, requestId: start.requestId + 1 })
        const timeout = stalled === 'motion'
          ? HTML_PREVIEW_LIMITS.requestTimeoutMs
          : scriptTimeout
        await vi.advanceTimersByTimeAsync(timeout - 1)
        expect(terminate).not.toHaveBeenCalled()
      }
      await vi.advanceTimersByTimeAsync(1)
      expect(terminate).toHaveBeenCalledOnce()
      expect(onFailure).toHaveBeenCalledWith({ reason: 'The preview stopped responding.' })
    }
    finally {
      client.dispose()
      workerPort?.close()
    }
  })

  it('terminates the Worker when the initial request receives no completion', async () => {
    vi.useFakeTimers()
    const terminate = vi.fn()
    const onFailure = vi.fn()
    let receivedInit!: () => void
    const init = new Promise<void>((resolve) => {
      receivedInit = resolve
    })
    let workerPort: MessagePort | undefined
    const worker = {
      postMessage: vi.fn((_message: unknown, ports: MessagePort[]) => {
        workerPort = ports[0]!
        workerPort.onmessage = () => receivedInit()
        workerPort.postMessage({
          type: 'ready',
          previewId: 'p1',
          runGeneration: 1,
          requestId: 0,
        })
      }),
      terminate,
    } as unknown as Worker
    const client = createArtifactHtmlWorkerClient('p1', 1, '<p>still rendering</p>', false, {
      onTree: vi.fn(),
      onStarted: vi.fn(),
      onReady: vi.fn(),
      onLog: vi.fn(),
      onPatches: vi.fn(),
      onFailure,
    }, () => worker)
    try {
      await init
      await vi.advanceTimersByTimeAsync(HTML_PREVIEW_LIMITS.requestTimeoutMs - 1)
      expect(terminate).not.toHaveBeenCalled()
      await vi.advanceTimersByTimeAsync(1)
      expect(terminate).toHaveBeenCalledOnce()
      expect(onFailure).toHaveBeenCalledWith({ reason: 'The preview stopped responding.' })
    }
    finally {
      client.dispose()
      workerPort?.close()
    }
  })
})
