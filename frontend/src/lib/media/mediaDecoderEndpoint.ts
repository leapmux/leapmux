import type { VideoDecoderCodec } from './codecs'
import type { MediaPacket, MediaStillPatch, MediaVideoFrame } from '~/generated/proto/leapmux/v1/media_pb'
import { fromBinary } from '@bufbuild/protobuf'
import { MediaCodec, MediaPacketSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { assertNever } from '../assertNever'
import { formatErrorMessage } from '../errors'
import { stillMimeType, usesVideoDecoder, videoDecoderConfig } from './codecs'

// ---------------------------------------------------------------------------
// Media decoder protocol & endpoint
//
// Runs inside MediaDecoderWorker in production (mediaDecoderWorker.ts) and
// behind a real MessageChannel pair in Vitest (mediaDecoderInProcess.ts).
// Receives decrypted MediaPacket payloads and ordered clearFrame fences over
// a dedicated MessagePort from channelSessionWorker, decodes via WebCodecs
// VideoDecoder or createImageBitmap, and composites onto an OffscreenCanvas.
//
// Flow control: the sender keeps only a few frames without an acknowledgement.
// The endpoint therefore releases each packet of the current stream exactly
// once, drawn or not, and reports it with `consumed`. A decoder may hold a
// picture back for many frames, so a drawn picture (`stats`) is not the signal.
// ---------------------------------------------------------------------------

/** Messages sent from channelSessionWorker -> MediaDecoderWorker over a stream port. */
export type MediaPortMessage
  = | { type: 'packet', streamEpoch: number, packetBytes: Uint8Array }
    /** `minGeneration` clears an open stream. `minStreamEpoch` reports the end of the stream of this port. */
    | { type: 'clearFrame', minGeneration?: bigint, minStreamEpoch?: number }

/** Commands sent from the main thread -> MediaDecoderWorker. */
export type MediaDecoderCommand
  = | { type: 'attachCanvas', canvas: OffscreenCanvas }
    | {
      type: 'attachMediaPort'
      port: MessagePort
      /** Keep the last picture when the stream ends, for a viewport that shows it as a preview. */
      keepPictureAtEnd?: boolean
    }
    | { type: 'clearFrame', minGeneration?: bigint, minStreamEpoch?: number }
    /**
     * Remove the picture of the current stream up to `seq`, and keep a newer one.
     * The frames come over another port than the commands, so a newer picture can
     * be on the canvas before the clear arrives.
     */
    | { type: 'clearThrough', seq: bigint }
    | { type: 'shutdown' }

/** Events sent from MediaDecoderWorker -> main thread. */
export type MediaDecoderEvent
  = | {
    /** A picture is on the canvas. */
    type: 'stats'
    /** The sequence of the drawn picture. */
    lastDecodedSeq: bigint
    /**
     * The video frame that the canvas shows: the drawn one, or the one that the drawn
     * still patch refines. The decoder may never draw the latter itself, because a
     * patch of the whole picture does not wait for it.
     */
    videoSeq: bigint
    decodeQueueDepth: number
    codec: MediaCodec
    /** The picture is a still patch, and `codec` is the codec of the video around it. */
    still: boolean
    width: number
    height: number
    sessionGeneration: bigint
    streamEpoch: number
  }
  | {
    /** The decoder took or dropped each packet up to `lastDecodedSeq`, so the sender can send later frames. */
    type: 'consumed'
    lastDecodedSeq: bigint
    decodeQueueDepth: number
    streamEpoch: number
  }
  /** A picture that later pictures depend on is lost. Posted once until a keyframe arrives. */
  | { type: 'needKeyframe', streamEpoch: number }
  | { type: 'frameCleared', minGeneration: bigint, minStreamEpoch: number }
  | {
    type: 'error'
    message: string
    /** False when the worker can never decode `codec`. */
    recoverable: boolean
    /** The video codec whose decoder failed, which then needs a keyframe. Absent for an image, which depends on nothing. */
    codec?: MediaCodec
    streamEpoch: number
  }

export interface MediaDecoderEndpointDeps {
  post: (event: MediaDecoderEvent, transfer?: Transferable[]) => void
  closeSelf: () => void
}

/** Injectable browser media primitives so unit tests can assert `.close()` on every handle. */
export interface MediaDecoderRuntime {
  createImageBitmap: (blob: Blob) => Promise<ImageBitmap>
  VideoDecoder?: typeof VideoDecoder
  EncodedVideoChunk?: typeof EncodedVideoChunk
}

export interface MediaDecoderEndpointOptions {
  runtime?: MediaDecoderRuntime
}

export interface MediaDecoderEndpoint {
  handleCommand: (command: MediaDecoderCommand) => void
  dispose: () => void
}

function defaultRuntime(): MediaDecoderRuntime {
  return {
    createImageBitmap: blob => globalThis.createImageBitmap(blob),
    ...(typeof globalThis.VideoDecoder === 'function' ? { VideoDecoder: globalThis.VideoDecoder } : {}),
    ...(typeof globalThis.EncodedVideoChunk === 'function' ? { EncodedVideoChunk: globalThis.EncodedVideoChunk } : {}),
  }
}

/** One packet of the current stream, from its arrival to the return of its credit. */
interface ReceivedPacket {
  seq: bigint
  released: boolean
}

/** What a picture carries from its packet to the canvas, so a clear or a newer picture can reject it. */
interface PendingPicture {
  seq: bigint
  /** The video frame that this picture shows: itself, or the base of a still patch. */
  videoSeq: bigint
  codec: MediaCodec
  still: boolean
  sessionGeneration: bigint
  streamEpoch: number
  clearToken: number
}

/** A JPEG frame or a still patch that waits for `createImageBitmap`. */
interface PendingImage extends PendingPicture {
  packet: ReceivedPacket
  bytes: Uint8Array
  mimeType: string
  /** The place of a still patch in its picture; undefined for a complete JPEG frame. */
  patch?: Pick<MediaStillPatch, 'x' | 'y' | 'width' | 'height' | 'frameWidth' | 'frameHeight' | 'baseVideoSeq'>
}

export function createMediaDecoderEndpoint(
  deps: MediaDecoderEndpointDeps,
  options: MediaDecoderEndpointOptions = {},
): MediaDecoderEndpoint {
  const runtime = options.runtime ?? defaultRuntime()

  let disposed = false
  let canvas: OffscreenCanvas | null = null
  let ctx: OffscreenCanvasRenderingContext2D | null = null
  let mediaPort: MessagePort | null = null
  let keepPictureAtEnd = false

  let minGeneration = 0n
  let minStreamEpoch = 0
  let activeStreamEpoch = 0
  let clearToken = 0

  // The packets of the current stream whose credit did not return yet, in the
  // order of their sequences.
  let received: ReceivedPacket[] = []

  let decoder: VideoDecoder | null = null
  let configuredCodec: MediaCodec | null = null
  let waitingForKeyframe = true
  let keyframeRequested = false
  // The packets that wait in the queue of `decoder`, oldest first.
  const submitted: ReceivedPacket[] = []
  // The pictures that `decoder` did not give out yet, by the timestamp of
  // their chunk in microseconds.
  const pendingPictures = new Map<number, PendingPicture>()
  let nextTimestampUs = 1

  let waitingImages: PendingImage[] = []
  let decodingImage: PendingImage | null = null

  // The newest picture that the canvas showed or that a clear removed. No older
  // one may draw.
  let lastDrawnSeq = 0n

  function post(event: MediaDecoderEvent): void {
    if (disposed)
      return
    deps.post(event)
  }

  // A picture that the decoder holds back is not part of the queue: the sender
  // lowers its frame rate for a deep queue, and such a decoder is not slow.
  function currentQueueDepth(): number {
    return (decoder?.decodeQueueSize ?? 0) + waitingImages.length + (decodingImage === null ? 0 : 1)
  }

  function receive(seq: bigint): ReceivedPacket {
    const packet = { seq, released: false }
    received.push(packet)
    return packet
  }

  /**
   * Return the credit of `packets`. An acknowledgement covers every earlier
   * sequence also, so the report waits until all earlier packets are released.
   */
  function release(packets: readonly ReceivedPacket[]): void {
    for (const packet of packets)
      packet.released = true
    const firstHeld = received.findIndex(packet => !packet.released)
    const done = received.splice(0, firstHeld < 0 ? received.length : firstHeld)
    const newest = done.at(-1)
    if (newest === undefined)
      return
    post({
      type: 'consumed',
      lastDecodedSeq: newest.seq,
      decodeQueueDepth: currentQueueDepth(),
      streamEpoch: activeStreamEpoch,
    })
  }

  function closeVideoDecoder(): void {
    const closing = decoder
    decoder = null
    configuredCodec = null
    waitingForKeyframe = true
    pendingPictures.clear()
    if (closing !== null && closing.state !== 'closed')
      closing.close()
    release(submitted.splice(0))
  }

  /** Ask for a keyframe, once until one arrives. */
  function requestKeyframe(): void {
    if (keyframeRequested)
      return
    keyframeRequested = true
    post({ type: 'needKeyframe', streamEpoch: activeStreamEpoch })
  }

  /** Forget each frame that is not on the canvas, and return its credit. */
  function dropPendingFrames(): void {
    clearToken++
    waitingImages = []
    decodingImage = null
    keyframeRequested = false
    closeVideoDecoder()
    release(received)
  }

  /** Forget the stream before the one that starts. Nobody waits for its credit. */
  function beginStream(): void {
    received = []
    dropPendingFrames()
    lastDrawnSeq = 0n
  }

  function clearCanvas(): void {
    if (ctx === null || canvas === null)
      return
    // A size of 1x1 frees the pixels. A size of 0x0 is impossible here: a
    // transferred canvas without pixels presents no new frame, so the browser
    // keeps the old picture on the screen.
    canvas.width = 1
    canvas.height = 1
    ctx.clearRect(0, 0, 1, 1)
  }

  function raiseFence(nextMinGeneration?: bigint, nextMinStreamEpoch?: number): void {
    if (nextMinGeneration !== undefined && nextMinGeneration > minGeneration)
      minGeneration = nextMinGeneration
    if (nextMinStreamEpoch !== undefined && nextMinStreamEpoch > minStreamEpoch)
      minStreamEpoch = nextMinStreamEpoch
    if (activeStreamEpoch < minStreamEpoch)
      received = []
    dropPendingFrames()
  }

  function handleClearFrame(nextMinGeneration?: bigint, nextMinStreamEpoch?: number): void {
    raiseFence(nextMinGeneration, nextMinStreamEpoch)
    clearCanvas()
    post({
      type: 'frameCleared',
      minGeneration,
      minStreamEpoch,
    })
  }

  /**
   * Remove the picture unless it is newer than `seq`. The decoder stays open,
   * because the later frames can depend on the ones that no longer draw.
   */
  function clearThrough(seq: bigint): void {
    if (lastDrawnSeq > seq)
      return
    lastDrawnSeq = seq
    clearCanvas()
  }

  function ensureCanvasSize(width: number, height: number): void {
    if (canvas === null || width <= 0 || height <= 0)
      return
    if (canvas.width !== width || canvas.height !== height) {
      canvas.width = width
      canvas.height = height
    }
  }

  function isObsolete(picture: PendingPicture): boolean {
    return disposed
      || picture.clearToken !== clearToken
      || picture.streamEpoch < minStreamEpoch
      || picture.sessionGeneration < minGeneration
      || picture.seq <= lastDrawnSeq
  }

  function reportDrawn(picture: PendingPicture, width: number, height: number): void {
    lastDrawnSeq = picture.seq
    post({
      type: 'stats',
      lastDecodedSeq: picture.seq,
      videoSeq: picture.videoSeq,
      decodeQueueDepth: currentQueueDepth(),
      codec: picture.codec,
      still: picture.still,
      width,
      height,
      sessionGeneration: picture.sessionGeneration,
      streamEpoch: picture.streamEpoch,
    })
  }

  /** Draw a complete picture, which gives the canvas its size. */
  function drawPicture(source: CanvasImageSource, picture: PendingPicture, width: number, height: number): void {
    if (ctx === null || !(width > 0 && height > 0))
      return
    ensureCanvasSize(width, height)
    ctx.drawImage(source, 0, 0, width, height)
    reportDrawn(picture, width, height)
  }

  /** Draw a still patch over the picture that it belongs to. */
  function drawPatch(bitmap: ImageBitmap, image: PendingImage, patch: NonNullable<PendingImage['patch']>): void {
    const width = patch.width || bitmap.width
    const height = patch.height || bitmap.height
    const frameWidth = patch.frameWidth || width
    const frameHeight = patch.frameHeight || height
    if (patch.x === 0 && patch.y === 0 && width >= frameWidth && height >= frameHeight) {
      drawPicture(bitmap, image, frameWidth, frameHeight)
      return
    }
    // The rest of the picture must be on the canvas already. A canvas of
    // another size, or one without the base, would show the patch alone.
    if (ctx === null || canvas === null || canvas.width !== frameWidth || canvas.height !== frameHeight || patch.baseVideoSeq > lastDrawnSeq)
      return
    ctx.drawImage(bitmap, patch.x, patch.y, width, height)
    reportDrawn(image, frameWidth, frameHeight)
  }

  /** The decoder of `codec`, which stays open for a new picture size: a keyframe carries the size in its parameter sets. */
  function ensureVideoDecoder(Decoder: typeof VideoDecoder, codec: VideoDecoderCodec, width: number, height: number): VideoDecoder {
    if (decoder !== null && decoder.state === 'configured' && configuredCodec === codec)
      return decoder

    closeVideoDecoder()
    const created = new Decoder({
      output: (frame: VideoFrame) => {
        try {
          const picture = pendingPictures.get(frame.timestamp)
          pendingPictures.delete(frame.timestamp)
          if (picture !== undefined && !isObsolete(picture))
            drawPicture(frame, picture, frame.displayWidth || width, frame.displayHeight || height)
        }
        finally {
          frame.close()
        }
      },
      error: (err: DOMException) => {
        if (decoder === created)
          failVideo(codec, `video decode failed: ${formatErrorMessage(err)}`)
      },
    })
    created.addEventListener('dequeue', () => {
      if (decoder === created)
        release(submitted.splice(0, submitted.length - created.decodeQueueSize))
    })
    // `decoder` before `configure`, so that a failure closes it.
    decoder = created
    configuredCodec = codec
    // No `description`: with one, WebCodecs reads the chunks in the avcC or
    // hvcC form. The stream carries Annex B data, and AV1 needs none.
    created.configure({
      ...videoDecoderConfig(codec),
      ...(width > 0 && height > 0 ? { codedWidth: width, codedHeight: height } : {}),
    })
    return created
  }

  /** Give up the decoder after a failure. The report asks for the keyframe that decoding continues from. */
  function failVideo(codec: MediaCodec, message: string, recoverable = true): void {
    closeVideoDecoder()
    keyframeRequested = true
    post({ type: 'error', message, recoverable, codec, streamEpoch: activeStreamEpoch })
  }

  /** Decode a frame that later frames depend on. */
  function handleDependentVideo(video: MediaVideoFrame, packet: ReceivedPacket): void {
    const { codec } = video
    const needsKeyframe = waitingForKeyframe || configuredCodec !== codec
    if (!usesVideoDecoder(codec) || video.data.byteLength === 0 || (needsKeyframe && !video.keyframe)) {
      waitingForKeyframe = true
      release([packet])
      requestKeyframe()
      return
    }
    const { VideoDecoder: Decoder, EncodedVideoChunk: Chunk } = runtime
    if (!Decoder || !Chunk) {
      release([packet])
      failVideo(codec, 'this browser cannot decode video in a worker', false)
      return
    }
    try {
      const target = ensureVideoDecoder(Decoder, codec, video.encodedWidth, video.encodedHeight)
      const timestamp = nextTimestampUs++
      target.decode(new Chunk({
        type: video.keyframe ? 'key' : 'delta',
        timestamp,
        data: video.data,
      }))
      submitted.push(packet)
      pendingPictures.set(timestamp, {
        seq: video.seq,
        videoSeq: video.seq,
        codec,
        still: false,
        sessionGeneration: video.sessionGeneration,
        streamEpoch: activeStreamEpoch,
        clearToken,
      })
      waitingForKeyframe = false
      keyframeRequested = false
    }
    catch (err) {
      release([packet])
      failVideo(codec, `video chunk decode failed: ${formatErrorMessage(err)}`)
    }
  }

  function decodeNextImage(): void {
    if (decodingImage !== null)
      return
    const image = waitingImages.shift()
    if (image === undefined)
      return
    decodingImage = image
    void runtime.createImageBitmap(new Blob([image.bytes as BlobPart], { type: image.mimeType })).then((bitmap) => {
      try {
        if (isObsolete(image))
          return
        if (image.patch === undefined)
          drawPicture(bitmap, image, bitmap.width, bitmap.height)
        else
          drawPatch(bitmap, image, image.patch)
      }
      finally {
        bitmap.close()
      }
    }).catch((err: unknown) => {
      if (!isObsolete(image))
        post({ type: 'error', message: `image decode failed: ${formatErrorMessage(err)}`, recoverable: true, streamEpoch: image.streamEpoch })
    }).finally(() => {
      // A clear gives up this decode, and the next image does not wait for it.
      if (decodingImage !== image)
        return
      decodingImage = null
      release([image.packet])
      decodeNextImage()
    })
  }

  /** Decode one image at a time. A complete frame replaces each image that still waits. */
  function enqueueImage(image: PendingImage): void {
    if (image.patch === undefined)
      release(waitingImages.splice(0).map(({ packet }) => packet))
    waitingImages.push(image)
    decodeNextImage()
  }

  function handleMediaPacket(streamEpoch: number, packetBytes: Uint8Array): void {
    if (streamEpoch < minStreamEpoch || streamEpoch < activeStreamEpoch)
      return
    if (streamEpoch > activeStreamEpoch) {
      activeStreamEpoch = streamEpoch
      beginStream()
    }
    let packet: MediaPacket
    try {
      packet = fromBinary(MediaPacketSchema, packetBytes)
    }
    catch (err) {
      post({
        type: 'error',
        message: `decode MediaPacket failed: ${formatErrorMessage(err)}`,
        recoverable: true,
        streamEpoch,
      })
      // The lost packet can hold a picture that the next ones depend on.
      waitingForKeyframe = true
      return
    }

    switch (packet.packet.case) {
      case 'cursor':
      case 'audio':
      case undefined:
        // The main thread takes these packets.
        return
      case 'video': {
        const video = packet.packet.value
        const arrived = receive(video.seq)
        if (video.sessionGeneration < minGeneration || (video.codec === MediaCodec.JPEG && video.data.byteLength === 0)) {
          release([arrived])
          return
        }
        if (video.codec !== MediaCodec.JPEG) {
          handleDependentVideo(video, arrived)
          return
        }
        enqueueImage({
          packet: arrived,
          bytes: video.data,
          mimeType: 'image/jpeg',
          seq: video.seq,
          videoSeq: video.seq,
          codec: MediaCodec.JPEG,
          still: false,
          sessionGeneration: video.sessionGeneration,
          streamEpoch,
          clearToken,
        })
        return
      }
      case 'stillPatch': {
        const patch = packet.packet.value
        const arrived = receive(patch.seq)
        if (patch.sessionGeneration < minGeneration || patch.image.byteLength === 0) {
          release([arrived])
          return
        }
        enqueueImage({
          packet: arrived,
          bytes: patch.image,
          mimeType: stillMimeType(patch.format),
          patch,
          seq: patch.seq,
          videoSeq: patch.baseVideoSeq,
          codec: configuredCodec ?? MediaCodec.JPEG,
          still: true,
          sessionGeneration: patch.sessionGeneration,
          streamEpoch,
          clearToken,
        })
      }
    }
  }

  function handlePortMessage(message: MediaPortMessage): void {
    if (disposed)
      return
    switch (message.type) {
      case 'packet':
        handleMediaPacket(message.streamEpoch, message.packetBytes)
        return
      case 'clearFrame':
        if (keepPictureAtEnd && message.minStreamEpoch !== undefined)
          raiseFence(message.minGeneration, message.minStreamEpoch)
        else
          handleClearFrame(message.minGeneration, message.minStreamEpoch)
        return
      default:
        assertNever(message)
    }
  }

  function attachMediaPort(port: MessagePort, keepPicture: boolean): void {
    if (mediaPort !== null) {
      mediaPort.onmessage = null
      mediaPort.close()
    }
    mediaPort = port
    keepPictureAtEnd = keepPicture
    // A generation is comparable only within one stream: a Worker that starts
    // again counts from 1. The Worker sends only the present generation on a
    // new stream, and `minStreamEpoch` still rejects each frame of the old one.
    minGeneration = 0n
    beginStream()
    port.onmessage = (event: MessageEvent<MediaPortMessage>) => {
      handlePortMessage(event.data)
    }
  }

  function dispose(): void {
    if (disposed)
      return
    disposed = true
    dropPendingFrames()
    if (mediaPort !== null) {
      mediaPort.onmessage = null
      mediaPort.close()
      mediaPort = null
    }
    canvas = null
    ctx = null
  }

  return {
    handleCommand(command: MediaDecoderCommand): void {
      if (disposed)
        return
      switch (command.type) {
        case 'attachCanvas':
          canvas = command.canvas
          ctx = canvas.getContext('2d')
          return
        case 'attachMediaPort':
          attachMediaPort(command.port, command.keepPictureAtEnd === true)
          return
        case 'clearFrame':
          handleClearFrame(command.minGeneration, command.minStreamEpoch)
          return
        case 'clearThrough':
          clearThrough(command.seq)
          return
        case 'shutdown':
          dispose()
          deps.closeSelf()
          return
        default:
          assertNever(command)
      }
    },
    dispose,
  }
}
