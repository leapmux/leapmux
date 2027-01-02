import type { AudioPlayerRuntime } from '~/lib/media/audioPlayer'
import type { MediaDecoderRuntime } from '~/lib/media/mediaDecoderEndpoint'
import type { InProcessMediaDecoderHost } from '~/lib/media/mediaDecoderInProcess'
import { vi } from 'vitest'
import { createInProcessMediaDecoderHost } from '~/lib/media/mediaDecoderInProcess'
import { deferred } from './async'

// ---------------------------------------------------------------------------
// Media test doubles
//
// Deterministic WebCodecs / ImageBitmap / OffscreenCanvas / Web Audio doubles
// that track every allocated handle and assert `.close()` is called so GPU and
// audio buffer leaks fail unit tests immediately.
// ---------------------------------------------------------------------------

export interface DrawCall {
  source: unknown
  dx: number
  dy: number
  dw: number
  dh: number
}

export class FakeVideoFrame {
  readonly timestamp: number
  readonly displayWidth: number
  readonly displayHeight: number
  closed = false

  constructor(opts: { timestamp: number, displayWidth: number, displayHeight: number }) {
    this.timestamp = opts.timestamp
    this.displayWidth = opts.displayWidth
    this.displayHeight = opts.displayHeight
  }

  close(): void {
    this.closed = true
  }
}

export class FakeImageBitmap {
  readonly width: number
  readonly height: number
  closed = false

  constructor(width = 640, height = 360) {
    this.width = width
    this.height = height
  }

  close(): void {
    this.closed = true
  }
}

export class FakeOffscreenCanvasContext {
  readonly drawCalls: DrawCall[] = []
  readonly clearCalls: Array<{ x: number, y: number, w: number, h: number }> = []
  /**
   * True while the user still sees a picture. As in a browser, a canvas with a
   * size of 0 presents no new frame, so a clear of it leaves the old picture
   * on the screen.
   */
  showsPicture = false
  private readonly size: { readonly width: number, readonly height: number }

  constructor(size: { readonly width: number, readonly height: number }) {
    this.size = size
  }

  drawImage(source: unknown, dx: number, dy: number, dw = 0, dh = 0): void {
    this.drawCalls.push({ source, dx, dy, dw, dh })
    if (this.size.width > 0 && this.size.height > 0)
      this.showsPicture = true
  }

  clearRect(x: number, y: number, w: number, h: number): void {
    this.clearCalls.push({ x, y, w, h })
    const { width, height } = this.size
    if (width > 0 && height > 0 && x <= 0 && y <= 0 && x + w >= width && y + h >= height)
      this.showsPicture = false
  }
}

export class FakeOffscreenCanvas {
  width: number
  height: number
  readonly ctx = new FakeOffscreenCanvasContext(this)

  constructor(width = 0, height = 0) {
    this.width = width
    this.height = height
  }

  getContext(type: string): FakeOffscreenCanvasContext | null {
    return type === '2d' ? this.ctx : null
  }
}

function bufferSourceToBytes(src: AllowSharedBufferSource): Uint8Array {
  if (ArrayBuffer.isView(src))
    return new Uint8Array(src.buffer, src.byteOffset, src.byteLength)
  return new Uint8Array(src)
}

export class FakeEncodedVideoChunk {
  readonly type: EncodedVideoChunkType
  readonly timestamp: number
  readonly data: Uint8Array

  constructor(init: EncodedVideoChunkInit) {
    this.type = init.type
    this.timestamp = init.timestamp
    this.data = bufferSourceToBytes(init.data)
  }
}

/** The start codes that open an H.264 or HEVC access unit in Annex B form. */
export const ANNEX_B_START_CODE = Uint8Array.of(0, 0, 0, 1)

function startsWithAnnexBStartCode(data: Uint8Array): boolean {
  const zeros = data.findIndex(byte => byte !== 0)
  return zeros >= 2 && data[zeros] === 1
}

function isAvcOrHevc(codec: string): boolean {
  return /^(?:avc|hvc|hev)\d\./.test(codec)
}

/**
 * Why every browser refuses `config` after `configure` returns, or undefined.
 * A description of H.264 or HEVC is an avcC or hvcC record, whose first byte
 * is the version 1. WebKit refuses each other description also.
 */
function refusedConfig(config: VideoDecoderConfig): string | undefined {
  if (config.description === undefined)
    return undefined
  if (!isAvcOrHevc(config.codec))
    return 'Codec is not supported.'
  return bufferSourceToBytes(config.description)[0] === 1
    ? undefined
    : 'Failed to parse avcC.'
}

export interface FakeMediaRuntimeHarness {
  runtime: MediaDecoderRuntime
  videoFrames: FakeVideoFrame[]
  imageBitmaps: FakeImageBitmap[]
  /** The MIME type of each image that `createImageBitmap` got, also of the ones that are not complete. */
  imageTypes: string[]
  /** The number of `createImageBitmap` calls, with the ones that are not complete. */
  readonly imageDecodes: number
  configuredConfigs: VideoDecoderConfig[]
  decodedChunks: FakeEncodedVideoChunk[]
  readonly closedDecoders: number
  /** Resolve deferred bitmap promises manually when `deferBitmaps` is true. */
  flushPendingBitmaps: () => void
  /** Reject deferred bitmap promises, as a browser does for a damaged image. */
  failPendingBitmaps: () => void
  /** Close the newest decoder with an error, as a browser does for a damaged chunk. */
  failDecoder: (message?: string) => void
  /** Assert every allocated VideoFrame and ImageBitmap had `.close()` called. */
  assertAllClosed: () => void
}

export interface FakeMediaRuntimeOptions {
  bitmapWidth?: number
  bitmapHeight?: number
  deferBitmaps?: boolean
  /** How many pictures a decoder keeps before it gives out the oldest one, as a decoder with reordering does. */
  heldOutputs?: number
  /** Whether a decoder reports an error for a configuration or a chunk that a browser would take. */
  failsCodec?: (codec: string) => boolean
}

/**
 * WebCodecs and `createImageBitmap` for the media decoder endpoint. The
 * decoder refuses what a browser refuses, and it reports each result in a
 * later task: the `dequeue` event, the picture, and the error.
 */
export function createFakeMediaRuntime(opts: FakeMediaRuntimeOptions = {}): FakeMediaRuntimeHarness {
  const videoFrames: FakeVideoFrame[] = []
  const imageBitmaps: FakeImageBitmap[] = []
  const configuredConfigs: VideoDecoderConfig[] = []
  const decodedChunks: FakeEncodedVideoChunk[] = []
  const pendingBitmaps: Array<ReturnType<typeof deferred<void>>> = []
  const heldOutputs = opts.heldOutputs ?? 0
  const decoders: FakeVideoDecoder[] = []
  const imageTypes: string[] = []
  let closedDecoders = 0

  class FakeVideoDecoder extends EventTarget {
    state: CodecState = 'unconfigured'
    decodeQueueSize = 0
    private readonly init: VideoDecoderInit
    private config: VideoDecoderConfig | undefined
    private keyChunkRequired = true
    private readonly held: FakeEncodedVideoChunk[] = []

    constructor(init: VideoDecoderInit) {
      super()
      this.init = init
      decoders.push(this)
    }

    configure(config: VideoDecoderConfig): void {
      this.requireState('unconfigured', 'configured')
      if (config.codedWidth === 0 || config.codedHeight === 0)
        throw new TypeError('Invalid VideoDecoderConfig: the coded size must not be zero.')
      configuredConfigs.push(config)
      this.state = 'configured'
      this.config = config
      this.keyChunkRequired = true
      const refused = refusedConfig(config)
      if (refused !== undefined)
        this.inLaterTask(() => this.fail(refused))
    }

    decode(chunk: EncodedVideoChunk): void {
      this.requireState('configured')
      if (this.keyChunkRequired && chunk.type !== 'key')
        throw new DOMException('A key frame is required after configure() or flush().', 'DataError')
      this.keyChunkRequired = false
      const taken = chunk as unknown as FakeEncodedVideoChunk
      decodedChunks.push(taken)
      this.decodeQueueSize++
      this.inLaterTask(() => {
        this.decodeQueueSize--
        this.inLaterTask(() => this.dispatchEvent(new Event('dequeue')))
        this.take(taken)
      })
    }

    flush(): Promise<void> {
      this.requireState('configured')
      this.keyChunkRequired = true
      return new Promise((resolve, reject) => {
        // Timers of equal delay fire in order, so each earlier chunk is taken by now.
        setTimeout(() => {
          if (this.state === 'closed') {
            reject(new DOMException('Aborted due to close()', 'AbortError'))
            return
          }
          this.giveOut(0)
          resolve()
        }, 0)
      })
    }

    close(): void {
      this.requireState('unconfigured', 'configured')
      this.state = 'closed'
      closedDecoders++
    }

    fail(message: string): void {
      if (this.state === 'closed')
        return
      this.close()
      this.init.error(new DOMException(message, 'EncodingError'))
    }

    private take(chunk: FakeEncodedVideoChunk): void {
      const { codec } = this.config!
      if (opts.failsCodec?.(codec) || (isAvcOrHevc(codec) && !startsWithAnnexBStartCode(chunk.data))) {
        this.fail('Decoding error.')
        return
      }
      this.held.push(chunk)
      this.giveOut(heldOutputs)
    }

    /** Give out the oldest pictures until the decoder keeps at most `kept`. */
    private giveOut(kept: number): void {
      while (this.held.length > kept) {
        const frame = new FakeVideoFrame({
          timestamp: this.held.shift()!.timestamp,
          displayWidth: this.config!.codedWidth ?? 1280,
          displayHeight: this.config!.codedHeight ?? 720,
        })
        videoFrames.push(frame)
        this.init.output(frame as unknown as VideoFrame)
      }
    }

    private requireState(...allowed: CodecState[]): void {
      if (!allowed.includes(this.state))
        throw new DOMException(`Cannot call this method on a decoder that is ${this.state}.`, 'InvalidStateError')
    }

    /** Run `step` in a later task, unless the decoder closes first. */
    private inLaterTask(step: () => void): void {
      setTimeout(() => {
        if (this.state !== 'closed')
          step()
      }, 0)
    }
  }

  return {
    videoFrames,
    imageBitmaps,
    configuredConfigs,
    decodedChunks,
    imageTypes,
    get imageDecodes() {
      return imageTypes.length
    },
    get closedDecoders() {
      return closedDecoders
    },
    runtime: {
      createImageBitmap: async (image) => {
        imageTypes.push(image.type)
        if (opts.deferBitmaps) {
          const pending = deferred<void>()
          pendingBitmaps.push(pending)
          await pending.promise
        }
        const bitmap = new FakeImageBitmap(opts.bitmapWidth ?? 640, opts.bitmapHeight ?? 360)
        imageBitmaps.push(bitmap)
        return bitmap as unknown as ImageBitmap
      },
      EncodedVideoChunk: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk,
      VideoDecoder: FakeVideoDecoder as unknown as typeof VideoDecoder,
    },
    flushPendingBitmaps: () => {
      for (const pending of pendingBitmaps.splice(0))
        pending.resolve()
    },
    failPendingBitmaps: () => {
      for (const pending of pendingBitmaps.splice(0))
        pending.reject(new DOMException('The source image could not be decoded.', 'InvalidStateError'))
    },
    failDecoder: (message = 'Decoding error.') => decoders.at(-1)?.fail(message),
    assertAllClosed: () => {
      const openFrames = videoFrames.filter(f => !f.closed).length
      const openBitmaps = imageBitmaps.filter(b => !b.closed).length
      if (openFrames > 0 || openBitmaps > 0) {
        throw new Error(`unclosed media handles: ${openFrames} VideoFrame(s), ${openBitmaps} ImageBitmap(s)`)
      }
    },
  }
}

export class FakeAudioData {
  readonly numberOfFrames: number
  readonly numberOfChannels: number
  readonly sampleRate: number
  closed = false

  constructor(opts: { numberOfFrames: number, numberOfChannels: number, sampleRate: number }) {
    this.numberOfFrames = opts.numberOfFrames
    this.numberOfChannels = opts.numberOfChannels
    this.sampleRate = opts.sampleRate
  }

  copyTo(dest: Float32Array, { planeIndex }: AudioDataCopyToOptions): void {
    dest.fill((planeIndex + 1) / 4)
  }

  close(): void {
    this.closed = true
  }
}

export class FakeEncodedAudioChunk {
  readonly type: EncodedAudioChunkType
  readonly timestamp: number
  readonly duration: number | undefined
  readonly data: Uint8Array

  constructor(init: EncodedAudioChunkInit) {
    this.type = init.type
    this.timestamp = init.timestamp
    this.duration = init.duration
    this.data = bufferSourceToBytes(init.data)
  }
}

export interface FakeAudioRuntimeHarness {
  runtime: AudioPlayerRuntime
  audioDatas: FakeAudioData[]
  startedSources: Array<{ when: number, duration: number, stopped: boolean, samples: Float32Array[] }>
  contextCount: number
  /** The number of `resume()` calls on every context. */
  resumeCalls: number
  readonly contextState: AudioContextState | undefined
  closedDecoders: number
  /** Put the context in `state`. A context that is not `running` ignores `resume()` until the test sets `running`. */
  setContextState: (state: AudioContextState) => void
  setConfigureError: (err: Error | null) => void
  triggerDecoderError: (decoderIndex: number, err: DOMException) => void
  assertAllClosed: () => void
}

export function createFakeAudioRuntime(): FakeAudioRuntimeHarness {
  const audioDatas: FakeAudioData[] = []
  const startedSources: FakeAudioRuntimeHarness['startedSources'] = []
  const decoderInits: AudioDecoderInit[] = []
  let contextState: AudioContextState = 'running'
  let configureError: Error | null = null
  let activeContext: { state: AudioContextState } | null = null
  const setActiveContext = (ctx: { state: AudioContextState }) => {
    activeContext = ctx
  }

  const harness: FakeAudioRuntimeHarness = {
    audioDatas,
    startedSources,
    contextCount: 0,
    resumeCalls: 0,
    get contextState() {
      return activeContext?.state
    },
    closedDecoders: 0,
    setContextState: (state: AudioContextState) => {
      contextState = state
      if (activeContext)
        activeContext.state = state
    },
    setConfigureError: (err: Error | null) => {
      configureError = err
    },
    triggerDecoderError: (decoderIndex: number, err: DOMException) => {
      decoderInits[decoderIndex]?.error(err)
    },
    runtime: {
      EncodedAudioChunk: FakeEncodedAudioChunk as unknown as typeof EncodedAudioChunk,
      AudioContext: class FakeAudioContext {
        state: AudioContextState = contextState
        currentTime = 1.0
        destination = {} as AudioDestinationNode

        constructor() {
          harness.contextCount++
          setActiveContext(this)
        }

        async suspend(): Promise<void> {
          this.state = 'suspended'
        }

        async resume(): Promise<void> {
          harness.resumeCalls++
          if (contextState === 'running')
            this.state = 'running'
        }

        async close(): Promise<void> {
          this.state = 'closed'
        }

        createGain(): GainNode {
          return {
            gain: { value: 1 },
            connect: () => {},
            disconnect: () => {},
          } as unknown as GainNode
        }

        createBuffer(channels: number, length: number, sampleRate: number): AudioBuffer {
          const planes = Array.from({ length: channels }, () => new Float32Array(length))
          return {
            numberOfChannels: channels,
            length,
            sampleRate,
            duration: length / sampleRate,
            getChannelData: (channel: number) => planes[channel]!,
          } as unknown as AudioBuffer
        }

        createBufferSource(): AudioBufferSourceNode {
          const entry: FakeAudioRuntimeHarness['startedSources'][number] = { when: 0, duration: 0, stopped: false, samples: [] }
          let buf: AudioBuffer | null = null
          return {
            get buffer() { return buf },
            set buffer(v: AudioBuffer | null) {
              buf = v
              entry.duration = v?.duration ?? 0
              entry.samples = v === null ? [] : Array.from({ length: v.numberOfChannels }, (_, channel) => v.getChannelData(channel))
            },
            onended: null,
            connect: () => {},
            disconnect: () => {},
            start: (when = 0) => {
              entry.when = when
              startedSources.push(entry)
            },
            stop: () => {
              entry.stopped = true
            },
          } as unknown as AudioBufferSourceNode
        }
      } as unknown as new () => AudioContext,
      AudioDecoder: class FakeAudioDecoder {
        state: CodecState = 'unconfigured'
        private readonly init: AudioDecoderInit
        private sampleRate = 48_000
        private channels = 2

        constructor(init: AudioDecoderInit) {
          this.init = init
          decoderInits.push(init)
        }

        configure(config: AudioDecoderConfig): void {
          if (configureError)
            throw configureError
          this.state = 'configured'
          this.sampleRate = config.sampleRate
          this.channels = config.numberOfChannels
        }

        decode(): void {
          const data = new FakeAudioData({
            numberOfFrames: 960,
            numberOfChannels: this.channels,
            sampleRate: this.sampleRate,
          })
          audioDatas.push(data)
          this.init.output(data as unknown as AudioData)
        }

        close(): void {
          if (this.state !== 'closed') {
            this.state = 'closed'
            harness.closedDecoders++
          }
        }
      } as unknown as typeof AudioDecoder,
    },
    assertAllClosed: () => {
      const open = audioDatas.filter(d => !d.closed).length
      if (open > 0)
        throw new Error(`unclosed AudioData handles: ${open}`)
    },
  }

  return harness
}

type MediaDecoderClientModule = typeof import('~/lib/media/mediaDecoderClient')

let inProcessDecoder: InProcessMediaDecoderHost | undefined

/**
 * The module of the decoder client for `vi.mock`, whose worker is the decoder
 * of `installOffscreenDecoder`:
 *
 *     vi.mock('~/lib/media/mediaDecoderClient', async importOriginal =>
 *       inProcessDecoderClientModule(await importOriginal()))
 */
export function inProcessDecoderClientModule(original: MediaDecoderClientModule): MediaDecoderClientModule {
  return {
    ...original,
    MediaDecoderClient: class extends original.MediaDecoderClient {
      constructor(opts: ConstructorParameters<MediaDecoderClientModule['MediaDecoderClient']>[0] = {}) {
        super({
          ...opts,
          spawn: () => {
            if (inProcessDecoder === undefined)
              throw new Error('The test requires installOffscreenDecoder().')
            return inProcessDecoder.spawn()
          },
        })
      }
    },
  }
}

/** The handles of `installOffscreenDecoder`. */
export interface OffscreenDecoderFixture {
  media: FakeMediaRuntimeHarness
  /** The worker of the client. It can fail on request. */
  worker: InProcessMediaDecoderHost
  /** The canvas that each `transferControlToOffscreen` call returned, in order. */
  canvases: FakeOffscreenCanvas[]
  /** Put the original `transferControlToOffscreen` back. The caller restores the globals with `vi.unstubAllGlobals()`. */
  restore: () => void
}

/**
 * Give a component test what the decoder worker needs: `Worker`,
 * `OffscreenCanvas`, a `<canvas>` whose control can move to a worker, and a
 * decoder on this thread. As in a browser, the page can then neither resize
 * such a canvas nor draw on it. Use it with `inProcessDecoderClientModule`.
 */
export function installOffscreenDecoder(options: FakeMediaRuntimeOptions = {}): OffscreenDecoderFixture {
  const media = createFakeMediaRuntime(options)
  const worker = createInProcessMediaDecoderHost({ runtime: media.runtime })
  inProcessDecoder = worker
  const canvases: FakeOffscreenCanvas[] = []
  vi.stubGlobal('OffscreenCanvas', class {})
  vi.stubGlobal('Worker', class {})
  const original = Object.getOwnPropertyDescriptor(HTMLCanvasElement.prototype, 'transferControlToOffscreen')
  Object.defineProperty(HTMLCanvasElement.prototype, 'transferControlToOffscreen', {
    configurable: true,
    value(this: HTMLCanvasElement) {
      const canvas = new FakeOffscreenCanvas()
      canvases.push(canvas)
      const refuse = () => {
        throw new DOMException('The control of this canvas moved to an OffscreenCanvas.', 'InvalidStateError')
      }
      Object.defineProperties(this, {
        width: { get: () => canvas.width, set: refuse },
        height: { get: () => canvas.height, set: refuse },
        getContext: { value: refuse },
      })
      return canvas
    },
  })
  return {
    media,
    worker,
    canvases,
    restore: () => {
      inProcessDecoder = undefined
      if (original)
        Object.defineProperty(HTMLCanvasElement.prototype, 'transferControlToOffscreen', original)
      else
        Reflect.deleteProperty(HTMLCanvasElement.prototype, 'transferControlToOffscreen')
    },
  }
}
