import type { MediaDecoderWorkerHandlers, MediaDecoderWorkerPort } from './mediaDecoderClient'
import type {
  MediaDecoderCommand,
  MediaDecoderEndpointOptions,
  MediaDecoderEvent,
} from './mediaDecoderEndpoint'
import { formatErrorMessage } from '../errors'
import { createMediaDecoderEndpoint } from './mediaDecoderEndpoint'

// ---------------------------------------------------------------------------
// In-process media decoder host
//
// Hosts the media decoder endpoint on this thread behind a real MessageChannel
// pair for Vitest tests (where Worker + OffscreenCanvas/MessagePort transfers
// are unavailable or rejected by AnsweringWorker).
// ---------------------------------------------------------------------------

export interface InProcessMediaDecoderHost {
  spawn: () => MediaDecoderWorkerPort
  inFlight: () => number
  simulateCrash: (message?: string) => void
}

interface InProcessSpawn {
  inFlight: number
  closed: boolean
  fail?: (message: string) => void
}

export function createInProcessMediaDecoderHost(
  options: MediaDecoderEndpointOptions = {},
): InProcessMediaDecoderHost {
  const live = new Set<InProcessSpawn>()
  let latestSpawn: InProcessSpawn | undefined

  function spawn(): MediaDecoderWorkerPort {
    const { port1, port2 } = new MessageChannel()
    const record: InProcessSpawn = { inFlight: 0, closed: false }
    live.add(record)
    latestSpawn = record
    let handlers: MediaDecoderWorkerHandlers | undefined

    const close = (): void => {
      if (record.closed)
        return
      record.closed = true
      record.inFlight = 0
      live.delete(record)
      port1.close()
      port2.close()
    }

    const taken = (): void => {
      if (!record.closed)
        record.inFlight = Math.max(0, record.inFlight - 1)
    }

    const endpoint = createMediaDecoderEndpoint({
      post: (event, transfer) => {
        if (record.closed)
          return
        record.inFlight++
        port2.postMessage(event, transfer ?? [])
      },
      closeSelf: close,
    }, options)

    const sidebandCanvases = new Map<number, OffscreenCanvas>()
    let nextCanvasToken = 1
    const PortCtor = port1.constructor

    port2.onmessage = (event: MessageEvent<MediaDecoderCommand & { __canvasToken?: number }>) => {
      try {
        const data = event.data
        if (data.type === 'attachCanvas' && data.__canvasToken !== undefined) {
          const restored = sidebandCanvases.get(data.__canvasToken)
          sidebandCanvases.delete(data.__canvasToken)
          if (restored !== undefined) {
            endpoint.handleCommand({ type: 'attachCanvas', canvas: restored })
            return
          }
        }
        endpoint.handleCommand(data)
      }
      catch (err) {
        handlers?.failure(formatErrorMessage(err))
      }
      finally {
        taken()
      }
    }

    return {
      postMessage: (command, transfer) => {
        if (record.closed)
          return
        record.inFlight++
        const isNativeOffscreen = typeof OffscreenCanvas !== 'undefined'
          && command.type === 'attachCanvas'
          && command.canvas instanceof OffscreenCanvas
        if (command.type === 'attachCanvas' && !isNativeOffscreen) {
          const token = nextCanvasToken++
          sidebandCanvases.set(token, command.canvas)
          port1.postMessage({ type: 'attachCanvas', canvas: null, __canvasToken: token }, [])
          return
        }
        const filteredTransfer = transfer.filter(
          item => item instanceof ArrayBuffer
            || item instanceof PortCtor
            || (typeof OffscreenCanvas !== 'undefined' && item instanceof OffscreenCanvas),
        )
        port1.postMessage(command, filteredTransfer)
      },
      connect: (connected) => {
        handlers = connected
        record.fail = connected.failure
        port1.onmessage = (event: MessageEvent<MediaDecoderEvent>) => {
          try {
            connected.message(event.data)
          }
          finally {
            taken()
          }
        }
      },
      terminate: () => {
        endpoint.dispose()
        close()
      },
    }
  }

  return {
    spawn,
    inFlight: () => {
      let total = 0
      for (const record of live)
        total += record.inFlight
      return total
    },
    simulateCrash: (message = 'simulated media decoder crash') => {
      latestSpawn?.fail?.(message)
    },
  }
}
