import type { MediaDecoderStats } from './mediaDecoderClient'
import type { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { createLogger } from '../logger'
import { MediaDecoderClient } from './mediaDecoderClient'

// ---------------------------------------------------------------------------
// Offscreen decoder host
//
// What a live viewport needs to draw its stream in MediaDecoderWorker: the
// feature check, the transfer of the canvas, the media port of each stream,
// and the recovery from a frame that does not decode. A failure never ends the
// stream, because the end of a stream discards typed input in a Browser tab
// and ends Private Entry in a Computer tab.
// ---------------------------------------------------------------------------

const log = createLogger('offscreenDecoder')

/**
 * How many times in a row a codec may fail before the pane gives it up. The
 * first failure can be one damaged frame or a reset of the GPU, which a
 * keyframe repairs.
 */
const MAX_CODEC_FAILURES = 2

/** What the viewport reports to the sender of a stream, in the terms of `MediaFeedback`. */
export interface MediaDecoderFeedback {
  /** The stream that the report is about. */
  streamEpoch: number
  /**
   * The newest sequence that the decoder took or dropped. It acknowledges every
   * earlier one also. 0 in a request for a keyframe, which acknowledges
   * nothing: a sequence that the sender no longer knows would lose the request.
   */
  lastDecodedSeq: bigint
  decodeQueueDepth: number
  /**
   * The decoder needs a keyframe to continue. The host sets it once for each
   * failure. After a repeated failure `acceptsCodec` also returns false for the
   * codec, so the report must carry the revised list of codecs.
   */
  requestKeyframe: boolean
}

/** The part of the host that the stream uses. */
export interface MediaStreamDecoder {
  /**
   * Open the media port of a stream, or return undefined when the page must
   * decode the stream itself. The page can then show only JPEG. The first port
   * starts the worker and moves the canvas to it.
   */
  openPort: (streamEpoch: number) => MessagePort | undefined
  /** False for a codec that failed repeatedly in this pane. */
  acceptsCodec: (codec: MediaCodec) => boolean
}

export interface OffscreenDecoderHostOptions {
  /** Keep the last picture when a stream ends, for a pane that shows it as a preview. */
  keepPictureAtEnd?: boolean
  /** Send `feedback` on the open stream. */
  onFeedback: (feedback: MediaDecoderFeedback) => void
  /** A picture of the current stream is on the canvas. */
  onDrawn: (stats: MediaDecoderStats) => void
  /** The worker removed the picture from the canvas. */
  onCleared?: () => void
  /**
   * The worker failed, and the picture and the media port are lost with it.
   * Mount a new `<canvas>` for `canvasKey`, then open the stream again.
   */
  onRestart: (canvasKey: number) => void
}

export interface OffscreenDecoderHost extends MediaStreamDecoder {
  /** Take the `<canvas>` element that the viewport mounted. */
  mountCanvas: (canvas: HTMLCanvasElement) => void
  /** True when the worker owns the mounted canvas. The page then cannot draw on it, resize it, or clear it. */
  ownsCanvas: () => boolean
  /** True for the stream whose frames go to the worker. */
  decodesStream: (streamEpoch: number) => boolean
  /** Remove the picture, and reject each frame that is older than the given limits. */
  clearFrame: (opts?: { minGeneration?: bigint, minStreamEpoch?: number }) => void
  /**
   * Remove the picture of the current stream up to `seq`, and keep a newer one
   * that the worker drew already. The stream goes on.
   */
  clearThrough: (seq: bigint) => void
  dispose: () => void
}

function supportsOffscreenDecoding(): boolean {
  return typeof OffscreenCanvas !== 'undefined'
    && typeof HTMLCanvasElement !== 'undefined'
    && typeof HTMLCanvasElement.prototype.transferControlToOffscreen === 'function'
    && typeof MessageChannel !== 'undefined'
    && typeof Worker !== 'undefined'
}

export function createOffscreenDecoderHost(options: OffscreenDecoderHostOptions): OffscreenDecoderHost {
  let disposed = false
  let canvas: HTMLCanvasElement | undefined
  let canvasOwned = false
  let streamEpoch: number | undefined
  let decodeQueueDepth = 0
  // The failures of each video codec since it last drew a picture.
  const codecFailures = new Map<MediaCodec, number>()
  const failedCodecs = new Set<MediaCodec>()

  const isCurrent = (event: { streamEpoch: number }) => !disposed && event.streamEpoch === streamEpoch

  const requestKeyframe = (epoch: number) => {
    options.onFeedback({ streamEpoch: epoch, lastDecodedSeq: 0n, decodeQueueDepth, requestKeyframe: true })
  }

  const client = new MediaDecoderClient({
    onStats: (stats) => {
      if (!isCurrent(stats))
        return
      if (!stats.still)
        codecFailures.delete(stats.codec)
      options.onDrawn(stats)
    },
    onConsumed: (event) => {
      if (!isCurrent(event))
        return
      decodeQueueDepth = event.decodeQueueDepth
      options.onFeedback({ streamEpoch: event.streamEpoch, lastDecodedSeq: event.lastDecodedSeq, decodeQueueDepth, requestKeyframe: false })
    },
    onNeedKeyframe: (event) => {
      if (isCurrent(event))
        requestKeyframe(event.streamEpoch)
    },
    onFrameCleared: () => {
      if (!disposed)
        options.onCleared?.()
    },
    onError: (error) => {
      if (!isCurrent(error))
        return
      if (error.codec === undefined) {
        log.debug('a frame did not decode', { error: error.message })
        return
      }
      const failures = (codecFailures.get(error.codec) ?? 0) + 1
      codecFailures.set(error.codec, failures)
      if (!error.recoverable || failures >= MAX_CODEC_FAILURES)
        failedCodecs.add(error.codec)
      log.warn('the video decoder failed', { codec: error.codec, failures, codecGivenUp: failedCodecs.has(error.codec), error: error.message })
      requestKeyframe(error.streamEpoch)
    },
    onRespawn: (canvasKey) => {
      if (disposed)
        return
      canvas = undefined
      canvasOwned = false
      streamEpoch = undefined
      options.onRestart(canvasKey)
    },
  })

  /** Move the canvas to the worker, once for each element. */
  const transferCanvas = (): boolean => {
    if (canvasOwned)
      return true
    if (canvas === undefined || !supportsOffscreenDecoding())
      return false
    try {
      canvasOwned = client.attachCanvas(canvas)
    }
    catch (err) {
      log.debug('the canvas stays with the page', { err })
    }
    return canvasOwned
  }

  return {
    mountCanvas: (element) => {
      canvas = element
      canvasOwned = false
    },
    ownsCanvas: () => canvasOwned,
    decodesStream: epoch => epoch === streamEpoch,
    openPort: (epoch) => {
      if (disposed || !transferCanvas())
        return undefined
      const channel = new MessageChannel()
      if (!client.attachMediaPort(channel.port2, { keepPictureAtEnd: options.keepPictureAtEnd === true })) {
        channel.port1.close()
        channel.port2.close()
        return undefined
      }
      streamEpoch = epoch
      decodeQueueDepth = 0
      return channel.port1
    },
    acceptsCodec: codec => !failedCodecs.has(codec),
    clearFrame: (opts) => {
      if (canvasOwned)
        client.clearFrame(opts)
    },
    clearThrough: (seq) => {
      if (canvasOwned)
        client.clearThrough(seq)
    },
    dispose: () => {
      if (disposed)
        return
      disposed = true
      client.clearFrame()
      client.dispose()
    },
  }
}
