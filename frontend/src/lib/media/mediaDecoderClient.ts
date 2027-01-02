import type { MediaDecoderCommand, MediaDecoderEvent } from './mediaDecoderEndpoint'
import { assertNever } from '../assertNever'
import { formatErrorMessage } from '../errors'
import { createLogger } from '../logger'

// ---------------------------------------------------------------------------
// MediaDecoderClient
//
// Main-thread facade over MediaDecoderWorker. Supports an injectable worker
// factory so Vitest uses createInProcessMediaDecoderHost(). Tracks a monotonic
// `canvasKey` incremented whenever the worker fails so the UI recreates its
// <canvas> element before calling `transferControlToOffscreen()` once per element.
// ---------------------------------------------------------------------------

const log = createLogger('mediaDecoder')

/**
 * How many workers in a row may fail before one of them draws a picture. A
 * worker script that does not load, as after an upgrade of the Hub, fails at
 * once each time.
 */
const MAX_WORKER_FAILURES = 3

export interface MediaDecoderWorkerHandlers {
  message: (event: MediaDecoderEvent) => void
  failure: (message: string) => void
}

export interface MediaDecoderWorkerPort {
  postMessage: (command: MediaDecoderCommand, transfer: Transferable[]) => void
  connect: (handlers: MediaDecoderWorkerHandlers) => void
  terminate: () => void
}

export function spawnMediaDecoderWorker(): MediaDecoderWorkerPort {
  const worker = new Worker(new URL('./mediaDecoderWorker.ts', import.meta.url), { type: 'module' })
  return {
    postMessage: (command, transfer) => worker.postMessage(command, transfer),
    connect: (handlers) => {
      worker.onmessage = (event: MessageEvent<MediaDecoderEvent>) => handlers.message(event.data)
      worker.onerror = (event: ErrorEvent) => handlers.failure(event.message || 'media decoder worker failed')
      worker.onmessageerror = () => handlers.failure('media decoder worker message could not be read')
    },
    terminate: () => worker.terminate(),
  }
}

export type MediaDecoderStats = Extract<MediaDecoderEvent, { type: 'stats' }>
export type MediaDecoderConsumed = Extract<MediaDecoderEvent, { type: 'consumed' }>
export type MediaDecoderNeedKeyframe = Extract<MediaDecoderEvent, { type: 'needKeyframe' }>
export type MediaDecoderFrameCleared = Extract<MediaDecoderEvent, { type: 'frameCleared' }>
export type MediaDecoderError = Extract<MediaDecoderEvent, { type: 'error' }>

export interface MediaDecoderClientOptions {
  spawn?: () => MediaDecoderWorkerPort
  /** A picture is on the canvas. */
  onStats?: (stats: MediaDecoderStats) => void
  /** The worker took or dropped each frame up to a sequence, so the sender can send later frames. */
  onConsumed?: (event: MediaDecoderConsumed) => void
  /** The worker draws no more video until a keyframe arrives. */
  onNeedKeyframe?: (event: MediaDecoderNeedKeyframe) => void
  onFrameCleared?: (event: MediaDecoderFrameCleared) => void
  /** A frame did not decode. An error with a `codec` also needs a keyframe. */
  onError?: (error: MediaDecoderError) => void
  /**
   * The worker failed, and with it the canvas and the media port that it
   * owned. Mount a new `<canvas>` for `canvasKey`, attach it, and open the
   * stream again. After too many failures `attachCanvas` returns false, and
   * the page draws on that canvas itself.
   */
  onRespawn?: (canvasKey: number) => void
}

export class MediaDecoderClient {
  private readonly spawn: () => MediaDecoderWorkerPort
  private readonly opts: MediaDecoderClientOptions
  private port: MediaDecoderWorkerPort | null = null
  private disposed = false
  private canvasKey = 1
  private failuresSincePicture = 0
  private transferredCanvases = new WeakSet<HTMLCanvasElement>()

  constructor(opts: MediaDecoderClientOptions = {}) {
    this.spawn = opts.spawn ?? spawnMediaDecoderWorker
    this.opts = opts
  }

  /** Transfer control of `canvas` once to the live decoder worker. False leaves the canvas to the page. */
  attachCanvas(canvas: HTMLCanvasElement): boolean {
    if (this.disposed)
      return false
    if (this.transferredCanvases.has(canvas)) {
      throw new Error('transferControlToOffscreen was already called on this canvas element')
    }
    // First the worker: a canvas that moved out of the page never returns.
    this.ensureWorker()
    const offscreen = canvas.transferControlToOffscreen()
    this.transferredCanvases.add(canvas)
    return this.attachOffscreenCanvas(offscreen)
  }

  /** Attach a pre-created OffscreenCanvas (also used by unit tests). */
  attachOffscreenCanvas(canvas: OffscreenCanvas): boolean {
    if (this.disposed)
      return false
    const worker = this.ensureWorker()
    const transfer: Transferable[] = typeof OffscreenCanvas !== 'undefined' && canvas instanceof OffscreenCanvas
      ? [canvas]
      : []
    return this.post(worker, { type: 'attachCanvas', canvas }, transfer)
  }

  /**
   * Attach the MessagePort receiving packets and clearFrame fences from
   * channelSessionWorker, in place of the port of the stream before it.
   * `keepPictureAtEnd` keeps the last picture when the stream ends.
   */
  attachMediaPort(port: MessagePort, opts: { keepPictureAtEnd?: boolean } = {}): boolean {
    if (this.disposed) {
      port.close()
      return false
    }
    const worker = this.ensureWorker()
    return this.post(worker, {
      type: 'attachMediaPort',
      port,
      ...(opts.keepPictureAtEnd ? { keepPictureAtEnd: true } : {}),
    }, [port])
  }

  /** Remove the picture, and reject each frame that is older than the given limits. */
  clearFrame(opts: { minGeneration?: bigint, minStreamEpoch?: number } = {}): void {
    if (this.disposed || this.port === null)
      return
    this.post(this.port, {
      type: 'clearFrame',
      ...(opts.minGeneration !== undefined ? { minGeneration: opts.minGeneration } : {}),
      ...(opts.minStreamEpoch !== undefined ? { minStreamEpoch: opts.minStreamEpoch } : {}),
    }, [])
  }

  /** Remove the picture unless it is newer than `seq`, and draw no frame of the current stream up to `seq`. */
  clearThrough(seq: bigint): void {
    if (this.disposed || this.port === null)
      return
    this.post(this.port, { type: 'clearThrough', seq }, [])
  }

  /** Shutdown the live worker and release resources. */
  dispose(): void {
    if (this.disposed)
      return
    this.disposed = true
    const current = this.port
    this.port = null
    if (current !== null) {
      try {
        current.postMessage({ type: 'shutdown' }, [])
      }
      catch {
        // Fallback to terminate below.
      }
      try {
        current.terminate()
      }
      catch {
        // Best-effort cleanup.
      }
    }
  }

  private ensureWorker(): MediaDecoderWorkerPort {
    if (this.port !== null)
      return this.port
    const spawned = this.spawn()
    this.port = spawned
    spawned.connect({
      message: (event) => {
        if (this.disposed || this.port !== spawned)
          return
        switch (event.type) {
          case 'stats':
            this.failuresSincePicture = 0
            this.opts.onStats?.(event)
            return
          case 'consumed':
            this.opts.onConsumed?.(event)
            return
          case 'needKeyframe':
            this.opts.onNeedKeyframe?.(event)
            return
          case 'frameCleared':
            this.opts.onFrameCleared?.(event)
            return
          case 'error':
            this.opts.onError?.(event)
            return
          default:
            assertNever(event)
        }
      },
      failure: (message) => {
        this.handleWorkerFailure(spawned, message)
      },
    })
    return spawned
  }

  private post(worker: MediaDecoderWorkerPort, command: MediaDecoderCommand, transfer: Transferable[]): boolean {
    try {
      worker.postMessage(command, transfer)
      return true
    }
    catch (err) {
      // Later, as every other failure of a worker arrives: the caller is still
      // attaching the canvas or the port that the failure replaces.
      queueMicrotask(() => this.handleWorkerFailure(worker, formatErrorMessage(err)))
      return false
    }
  }

  private handleWorkerFailure(failed: MediaDecoderWorkerPort, message: string): void {
    if (this.disposed || this.port !== failed)
      return
    this.port = null
    try {
      failed.terminate()
    }
    catch {
      // Best-effort termination.
    }
    this.failuresSincePicture++
    if (this.failuresSincePicture < MAX_WORKER_FAILURES) {
      log.warn('the media decoder worker failed; a new one takes its place', { error: message })
    }
    else {
      log.warn('the media decoder worker fails each time; the page draws the images itself', { error: message })
      this.dispose()
    }
    this.canvasKey++
    this.opts.onRespawn?.(this.canvasKey)
  }
}
