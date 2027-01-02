import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserEventSchema, BrowserMediaFrame, BrowserPick, WatchBrowserRequestSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import type { MediaStreamConfigSchema } from '~/generated/proto/leapmux/v1/media_pb'
import type { ChannelStream } from '~/lib/channel'
import type { MediaDecoderFeedback, MediaStreamDecoder } from '~/lib/media/offscreenDecoderHost'
import type { BrowserStore } from '~/stores/browser.store'
import { channelManager } from '~/api/workerRpc'
import { WorkerBrowserService } from '~/generated/proto/leapmux/v1/browser_pb'
import { ChannelClass } from '~/generated/proto/leapmux/v1/channel_pb'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { formatErrorMessage } from '~/lib/errors'
import { fatalCloseMessage } from '~/lib/fatalCloseMessage'
import { createLogger } from '~/lib/logger'
import { probeMediaCodecs } from '~/lib/media/codecProbe'
import { createExponentialBackoff, streamProvedHealthy } from '~/lib/retry'
import { WORKER_STREAM_RECONNECT_BACKOFF } from '~/lib/workerPrivateEvents'
import { browserFrameSeq, browserStore } from '~/stores/browser.store'

const log = createLogger('browserStream')

/** One stream per call, so a single fixed backoff key suffices. */
const RECONNECT_KEY = 'reconnect'

/** Monotonic identifier for each `WatchBrowser` stream attempt in this tab. */
let nextAttemptId = 0

/** The size of the pane that shows the tab, which sizes the screencast. */
export interface BrowserViewSize {
  /** CSS px of the pane. */
  width: number
  height: number
  devicePixelRatio: number
}

export interface BrowserFrameDelivery {
  frame: BrowserMediaFrame
  /** Packet sequence number extracted from the frame's `MediaPacket`. */
  seq: bigint
  /** Monotonic identifier shared by every frame of one stream attempt. */
  attemptId: number
  /** Whether the stream attempt that delivered this frame is still current. */
  isCurrent: () => boolean
  /**
   * Acknowledge this frame on the attempt that delivered it. Not for a frame
   * that the decoder worker took: `sendFeedback` acknowledges that one.
   */
  acknowledge: () => void
}

export interface BrowserStreamHandlers {
  /**
   * A screencast frame of the active page. The pane draws and acknowledges it.
   * When the decoder worker took the image, the frame holds only the metadata,
   * and the pane applies it once the worker drew the image. The store never
   * sees the bytes.
   */
  onFrame: (delivery: BrowserFrameDelivery) => void
  /**
   * The user picked an element with the picker. The Worker sends each new
   * pick on every stream of the tab, once; the pane shows it in a popover.
   * Never stored: a pick is an event, not part of the tab's state.
   */
  onPick?: (pick: BrowserPick) => void
  /**
   * A stream answered again after an earlier one failed or ended: its first
   * event arrived. The input queue sends its failed batch again here.
   */
  onReconnected?: () => void
  /**
   * The decoder of the pane. Its port takes the images from the session worker
   * to the decoder worker without a copy on this thread. Without a decoder or a
   * port, the images arrive in the frames, and the stream carries only JPEG.
   */
  mediaDecoder?: () => MediaStreamDecoder | undefined
}

export interface BrowserStreamHandle {
  /** Tell the Worker the pane's new size, which sizes the screencast. */
  resize: (view: BrowserViewSize) => void
  /**
   * Report what the decoder took, the depth of its queue, and its request for a
   * keyframe, on the attempt that it is about. The round trip is not part of the
   * report: the Worker sees both ends of it, and measures it itself.
   */
  sendFeedback: (feedback: Omit<MediaDecoderFeedback, 'streamEpoch'>, attemptId: number) => void
  /**
   * End the open attempt and start the next one at once, with a new media port.
   * A stream that connects or waits to reconnect takes a new port anyway.
   */
  reopen: () => void
  /** Stop the stream for good; nothing reconnects after this. */
  close: () => void
}

function sameCodecs(a: readonly MediaCodec[], b: readonly MediaCodec[]): boolean {
  return a.length === b.length && a.every((codec, index) => codec === b[index])
}

/**
 * Watch one Browser tab: open `WatchBrowser` on the Worker's dedicated media
 * channel (`CHANNEL_CLASS_MEDIA`), keep it open while the pane wants it, and
 * reconnect after a failure with the backoff that the Worker's private-event
 * stream uses. A connection that the Hub refuses for good ends the loop with the
 * state `refused`, because each new try would fail the same way.
 *
 * State events go to `store` (`browserStore` in the app); frames go to
 * `handlers.onFrame` and picks to `handlers.onPick`, and neither reaches the
 * store. The first request holds the size of the pane and, for a pane with a
 * decoder worker, the configuration of the media. A follow-up holds only what is
 * new: a size, a configuration, or a report of the last frame. The Worker keeps
 * the present value of a field that is absent.
 */
export function openBrowserStream(
  workerId: string,
  tabId: string,
  view: BrowserViewSize,
  handlers: BrowserStreamHandlers,
  store: BrowserStore = browserStore,
): BrowserStreamHandle {
  let stopped = false
  let currentView = view
  // Each attempt starts its frame sequence at 1. Only the current attempt
  // may update this acknowledgement.
  let ackedSeq = 0n
  // The depth of the decoder queue in the last report of the current attempt. Each
  // acknowledgement repeats it: a depth of 0 would tell the Worker that the decoder
  // has room for more frames.
  let decodeQueueDepth = 0
  let attemptId = 0
  // The codecs that this browser decodes; undefined until the probe answers.
  let probedCodecs: readonly MediaCodec[] | undefined
  // The codecs of the last configuration on the current attempt.
  let sentCodecs: readonly MediaCodec[] = []
  let current: ChannelStream<typeof WatchBrowserRequestSchema, typeof BrowserEventSchema> | null = null
  let currentMediaReg: { channelId: string, requestId: number } | null = null
  // Resolvers that let `close` wake the loop at once instead of waiting for an
  // error that a cancelled stream never delivers, or for the backoff.
  let wakeStream: (() => void) | null = null
  let wakeReconnect: (() => void) | null = null
  // The pane ended the attempt with `reopen`, so its end is no failure.
  let reopening = false
  const lease = store.leaseConnection(tabId)
  const backoff = createExponentialBackoff<string>({ ...WORKER_STREAM_RECONNECT_BACKOFF })

  const viewSize = () => ({
    width: Math.max(0, Math.round(currentView.width)),
    height: Math.max(0, Math.round(currentView.height)),
    devicePixelRatio: currentView.devicePixelRatio,
  })

  /** The codecs that the decoder worker takes now. JPEG alone until the probe answers. */
  const acceptedCodecs = (): MediaCodec[] =>
    (probedCodecs ?? [MediaCodec.JPEG]).filter(codec => handlers.mediaDecoder?.()?.acceptsCodec(codec) ?? true)

  const mediaConfig = (): MessageInitShape<typeof MediaStreamConfigSchema> => {
    const supportedCodecs = acceptedCodecs()
    sentCodecs = supportedCodecs
    const { width, height, devicePixelRatio } = viewSize()
    return { supportedCodecs, maxWidth: width, maxHeight: height, devicePixelRatio, maxFps: 30, enableStillPatches: true }
  }

  /** Revise the open stream with `change`; a stream that is gone ends through onError. */
  const sendFollowUp = (change: Pick<MessageInitShape<typeof WatchBrowserRequestSchema>, 'view' | 'config' | 'feedback'>) => {
    try {
      current?.send({ tabId, ...change })
    }
    catch (err) {
      log.debug('a follow-up found no open stream', { tabId, err })
    }
  }

  void probeMediaCodecs().then((probe) => {
    probedCodecs = probe.videoCodecs
    // The probe was slower than the channel, so the first request states JPEG alone.
    if (currentMediaReg !== null && !sameCodecs(sentCodecs, acceptedCodecs()))
      sendFollowUp({ config: mediaConfig() })
  }).catch((err: unknown) => log.debug('a browser codec probe failed', { tabId, err }))

  const detachMediaRegistration = () => {
    const reg = currentMediaReg
    currentMediaReg = null
    if (reg)
      channelManager.unregisterMediaStream(reg.channelId, reg.requestId)
  }

  /** Open the stream of this attempt, with a media port when the pane has a decoder worker. */
  const openStream = (channelId: string) => {
    const port = handlers.mediaDecoder?.()?.openPort(attemptId)
    let handle: NonNullable<typeof current> | undefined
    try {
      handle = channelManager.stream(channelId, WorkerBrowserService.method.watchBrowser, {
        tabId,
        view: viewSize(),
        ...(port !== undefined ? { config: mediaConfig() } : {}),
      })
      if (port !== undefined) {
        channelManager.registerMediaStream(channelId, handle.requestId, 'browser', attemptId, port)
        currentMediaReg = { channelId, requestId: handle.requestId }
      }
    }
    catch (err) {
      port?.close()
      handle?.cancel()
      throw err
    }
    current = handle
    return handle
  }

  const cancelStream = (stream: typeof current) => {
    try {
      stream?.cancel()
    }
    catch (err) {
      log.debug('cancelling the browser stream failed', { tabId, err })
    }
  }

  const run = async () => {
    // Set once an attempt failed or ended, so the next stream that answers
    // reports that it reconnected.
    let failed = false
    // oxlint-disable-next-line no-unmodified-loop-condition
    while (!stopped) {
      let openedAt: number | undefined
      let reason = 'The browser stream ended.'
      lease.set('connecting')
      try {
        const channelId = await channelManager.getOrOpenMediaChannel(workerId)
        // `close` may have run while the channel opened; registering a stream
        // now would feed a pane that is gone.
        if (stopped)
          return
        ackedSeq = 0n
        decodeQueueDepth = 0
        attemptId = ++nextAttemptId
        const streamAttemptId = attemptId
        const handle = openStream(channelId)
        openedAt = Date.now()
        let answered = false
        const isCurrent = () => current === handle
        await new Promise<void>((resolve) => {
          const finish = () => {
            if (isCurrent()) {
              current = null
              detachMediaRegistration()
            }
            resolve()
          }
          wakeStream = finish
          handle.onMessage((evt) => {
            if (!isCurrent())
              return
            if (!answered) {
              answered = true
              lease.set('open')
              if (failed) {
                failed = false
                handlers.onReconnected?.()
              }
            }
            switch (evt.event.case) {
              case 'state':
                store.applyState(tabId, evt.event.value)
                break
              case 'frame': {
                const frame = evt.event.value
                const seq = browserFrameSeq(frame)
                handlers.onFrame({
                  frame,
                  seq,
                  attemptId: streamAttemptId,
                  isCurrent,
                  acknowledge: () => {
                    if (!isCurrent() || seq <= ackedSeq)
                      return
                    ackedSeq = seq
                    sendFollowUp({ feedback: { lastDecodedSeq: seq, decodeQueueDepth } })
                  },
                })
                break
              }
              case 'pick':
                handlers.onPick?.(evt.event.value)
                break
              default:
                // An event that this build does not know: nothing to show.
                break
            }
          })
          handle.onEnd(finish)
          handle.onError((err) => {
            reason = formatErrorMessage(err, reason)
            finish()
          })
        })
      }
      catch (err) {
        reason = formatErrorMessage(err, 'Cannot reach the browser.')
        log.debug('failed to open the browser stream; will retry', { tabId, err })
      }
      detachMediaRegistration()
      current = null
      wakeStream = null
      if (stopped)
        return
      if (reopening) {
        reopening = false
        continue
      }
      failed = true
      const refusal = channelManager.fatalCloseInfo(ChannelClass.MEDIA)
      if (refusal) {
        lease.set('refused', fatalCloseMessage(refusal))
        return
      }
      lease.set('error', reason)
      if (streamProvedHealthy(openedAt))
        backoff.reset(RECONNECT_KEY)
      await new Promise<void>((resolve) => {
        wakeReconnect = resolve
        backoff.schedule(RECONNECT_KEY, resolve)
      })
      wakeReconnect = null
    }
  }

  void run().catch((err: unknown) => log.warn('the browser stream loop failed', { tabId, err }))

  return {
    resize: (next) => {
      if (next.width === currentView.width && next.height === currentView.height && next.devicePixelRatio === currentView.devicePixelRatio)
        return
      currentView = next
      sendFollowUp({ view: viewSize() })
    },
    sendFeedback: (feedback, decodedAttemptId) => {
      if (current === null || decodedAttemptId !== attemptId)
        return
      if (feedback.lastDecodedSeq > ackedSeq)
        ackedSeq = feedback.lastDecodedSeq
      decodeQueueDepth = feedback.decodeQueueDepth
      // The decoder can give up a codec. The keyframe must then come in another one, so the
      // configuration and the request for the keyframe go together.
      const codecsChanged = currentMediaReg !== null && !sameCodecs(sentCodecs, acceptedCodecs())
      sendFollowUp({ feedback, ...(codecsChanged ? { config: mediaConfig() } : {}) })
    },
    reopen: () => {
      const stream = current
      if (stopped || stream === null)
        return
      reopening = true
      wakeStream?.()
      cancelStream(stream)
    },
    close: () => {
      if (stopped)
        return
      stopped = true
      backoff.cancelAll()
      detachMediaRegistration()
      const stream = current
      current = null
      wakeStream?.()
      wakeReconnect?.()
      cancelStream(stream)
      lease.end()
    },
  }
}
