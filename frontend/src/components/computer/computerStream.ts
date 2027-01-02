import type { MessageInitShape } from '@bufbuild/protobuf'
import type {
  ComputerBlockedReason,
  ComputerEventSchema,
  ComputerKeycapEvent,
  ComputerState,
  WatchComputerRequestSchema,
} from '~/generated/proto/leapmux/v1/computer_pb'
import type { MediaFeedbackSchema, MediaPacket, MediaStreamConfigSchema } from '~/generated/proto/leapmux/v1/media_pb'
import type { ChannelStream } from '~/lib/channel'
import type { MediaStreamDecoder } from '~/lib/media/offscreenDecoderHost'
import type { ComputerStore } from '~/stores/computer.store'
import { Code } from '@connectrpc/connect'
import { channelManager, workerComputer } from '~/api/workerRpc'
import { ChannelClass, RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { ComputerBlockedReason as BlockedReasonEnum, WorkerComputerService } from '~/generated/proto/leapmux/v1/computer_pb'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { ChannelError } from '~/lib/channelError'
import { isClearedComputerStatus } from '~/lib/computerStatus'
import { formatErrorMessage } from '~/lib/errors'
import { fatalCloseMessage } from '~/lib/fatalCloseMessage'
import { createLogger } from '~/lib/logger'
import { probeMediaCodecs } from '~/lib/media/codecProbe'
import { createExponentialBackoff, streamProvedHealthy } from '~/lib/retry'
import { WORKER_STREAM_RECONNECT_BACKOFF } from '~/lib/workerPrivateEvents'
import { computerStore } from '~/stores/computer.store'

const log = createLogger('computerStream')

const RECONNECT_KEY = 'reconnect'

/** Monotonic identifier for each `WatchComputer` stream attempt in this client. */
let nextStreamEpoch = 0

export interface ComputerViewSize {
  width: number
  height: number
  devicePixelRatio: number
}

export interface ComputerClearNotice {
  sessionGeneration: bigint
  reason: ComputerBlockedReason
  message: string
  /** True when the stream ended, failed, or closed (advancing `minStreamEpoch`). */
  streamEnded: boolean
  /** Set when `streamEnded` is true so callers can fence stale frames across reconnects. */
  nextMinStreamEpoch?: number | undefined
}

export interface ComputerMediaDelivery {
  packet: MediaPacket
  streamEpoch: number
  isCurrent: () => boolean
}

export interface ComputerStreamHandlers {
  onMediaPacket: (delivery: ComputerMediaDelivery) => void
  onKeycap?: (keycap: ComputerKeycapEvent) => void
  onClearFrame?: (notice: ComputerClearNotice) => void
  onState?: (state: ComputerState) => void
  /** The Worker refused the stream, because the host or the policy does not permit the session now. */
  onPreconditionFailed?: () => void
  /**
   * The decoder of the pane. Its port takes the images from the session worker to
   * the decoder worker without a copy on this thread. Without a decoder or a port,
   * the images arrive in the packets, and the stream carries only JPEG.
   */
  mediaDecoder?: () => MediaStreamDecoder | undefined
}

export interface ComputerStreamHandle {
  /** Revise the size of the view or the audio preference. */
  update: (patch: {
    view?: ComputerViewSize | undefined
    enableAudio?: boolean | undefined
  }) => void
  /**
   * Show another display. This changes the display of the session, so every viewer
   * sees it. The next state gives the display that the Worker shows.
   */
  selectDisplay: (displayId: string) => void
  /**
   * Report what the decoder took, the depth of its queue, and its request for a
   * keyframe. The round trip is not part of the report: the Worker sees both ends of
   * it, and measures it itself.
   */
  sendFeedback: (feedback: MessageInitShape<typeof MediaFeedbackSchema>, streamEpoch?: number) => void
  /** Stop the stream permanently; nothing reconnects after this. */
  close: () => void
}

function sameCodecs(a: readonly MediaCodec[], b: readonly MediaCodec[]): boolean {
  return a.length === b.length && a.every((codec, index) => codec === b[index])
}

/**
 * Watch one Computer tab over the Worker's dedicated media channel
 * (`CHANNEL_CLASS_MEDIA`), preserving generation-fenced clearing on pauses,
 * disconnects, and `RPC_ERROR_REASON_COMPUTER_GENERATION_STALE`.
 *
 * - This stream is the only writer of the session state in `store`. The Worker
 *   sends each change of the state here before it answers the request that made the
 *   change, so a reply never holds a newer state, and a late reply would restore an
 *   older one.
 * - Passes the pane's stable `viewerId` on every `WatchComputer` request so
 *   `SetComputerControl(private_entry=true)` binds to this exact stream.
 * - Uses a monotonic `streamEpoch` per `WatchComputer` attempt.
 * - Each revision of an open stream carries only what changed. An acknowledgement
 *   that repeated the display would undo the choice of another viewer.
 * - On in-band `ComputerClearFrameEvent` or a status that clears the frame
 *   (`AWAITING_HANDBACK`, `OFFLINE`), reports a clear that raises `minGeneration` without
 *   bumping `minStreamEpoch`, because the stream stays open. `channelSessionWorker` already
 *   posted the same clear to the decoder, in order with the frames. The pane clears the
 *   decoder a second time on another port, so it asks for a keyframe after that.
 * - On stream end, error, or close, advances `minStreamEpoch = streamEpoch + 1`
 *   and flushes audio/canvas immediately.
 * - On `RPC_ERROR_REASON_COMPUTER_GENERATION_STALE`, refreshes session state via
 *   `ListComputerSessions` so explicit handback always gets the live
 *   `session_generation`.
 * - When the Hub refuses the media connection for good, ends the loop with the state
 *   `refused`, because each new try would fail the same way.
 */
export function openComputerStream(
  workerId: string,
  tabId: string,
  opts: {
    viewerId: string
    view: ComputerViewSize
    enableAudio: boolean
  },
  handlers: ComputerStreamHandlers,
  store: ComputerStore = computerStore,
): ComputerStreamHandle {
  let stopped = false
  let streamEpoch = 0
  let currentView = opts.view
  let currentEnableAudio = opts.enableAudio
  // A display that the user selected and that no request carried yet.
  let selectedDisplayId: string | undefined

  let current: ChannelStream<typeof WatchComputerRequestSchema, typeof ComputerEventSchema> | null = null
  let currentMediaReg: { channelId: string, requestId: number } | null = null
  let wakeStream: (() => void) | null = null
  let wakeReconnect: (() => void) | null = null
  const lease = store.leaseConnection(tabId)
  const backoff = createExponentialBackoff<string>({ ...WORKER_STREAM_RECONNECT_BACKOFF })
  let pendingFeedback: MessageInitShape<typeof MediaFeedbackSchema> | undefined

  // The codecs that this browser decodes; undefined until the probe answers.
  let probedCodecs: readonly MediaCodec[] | undefined
  // The codecs of the last configuration on the open stream.
  let sentCodecs: readonly MediaCodec[] = []

  /** The codecs that this viewer accepts now. Without a media port, the page decodes the images itself. */
  const acceptedCodecs = (hasPort: boolean): MediaCodec[] => {
    if (!hasPort || !probedCodecs)
      return [MediaCodec.JPEG]
    const decoder = handlers.mediaDecoder?.()
    return probedCodecs.filter(codec => codec === MediaCodec.JPEG || decoder?.acceptsCodec(codec) !== false)
  }

  const buildConfig = (hasPort: boolean): MessageInitShape<typeof MediaStreamConfigSchema> => {
    const supportedCodecs = acceptedCodecs(hasPort)
    sentCodecs = supportedCodecs
    return {
      supportedCodecs,
      maxWidth: Math.max(0, Math.round(currentView.width)),
      maxHeight: Math.max(0, Math.round(currentView.height)),
      devicePixelRatio: currentView.devicePixelRatio,
      maxFps: 30,
      enableStillPatches: true,
      separateCursor: true,
      enableAudio: currentEnableAudio,
    }
  }

  const takeSelectedDisplay = () => {
    const displayId = selectedDisplayId
    selectedDisplayId = undefined
    return displayId === undefined ? {} : { displayId }
  }

  /** Revise the open stream with `change` alone; a stream that is gone ends through onError. */
  const revise = (change: Pick<MessageInitShape<typeof WatchComputerRequestSchema>, 'config' | 'displayId' | 'feedback'>) => {
    try {
      current?.send({ tabId, viewerId: opts.viewerId, ...change })
    }
    catch (err) {
      log.debug('a computer stream follow-up found no open stream', { tabId, err })
    }
  }

  const reviseConfig = () => {
    if (current !== null)
      revise({ config: buildConfig(currentMediaReg !== null) })
  }

  void probeMediaCodecs().then((probe) => {
    probedCodecs = probe.videoCodecs
    // The probe was slower than the channel, so the open request stated JPEG alone.
    if (currentMediaReg !== null && !sameCodecs(sentCodecs, acceptedCodecs(true)))
      reviseConfig()
  }).catch((err: unknown) => log.debug('a computer codec probe failed', { tabId, err }))

  const detachMediaRegistration = () => {
    const reg = currentMediaReg
    currentMediaReg = null
    if (reg)
      channelManager.unregisterMediaStream(reg.channelId, reg.requestId)
  }

  /** Open the stream of this attempt, with a media port when the pane has a decoder worker. */
  const openStream = (channelId: string) => {
    const port = handlers.mediaDecoder?.()?.openPort(streamEpoch)
    const feedback = pendingFeedback
    pendingFeedback = undefined
    let handle: NonNullable<typeof current>
    try {
      handle = channelManager.stream(channelId, WorkerComputerService.method.watchComputer, {
        tabId,
        viewerId: opts.viewerId,
        config: buildConfig(port !== undefined),
        ...takeSelectedDisplay(),
        ...(feedback !== undefined ? { feedback } : {}),
      })
    }
    catch (err) {
      port?.close()
      throw err
    }
    if (port !== undefined) {
      try {
        channelManager.registerMediaStream(channelId, handle.requestId, 'computer', streamEpoch, port)
      }
      catch (err) {
        port.close()
        handle.cancel()
        throw err
      }
      currentMediaReg = { channelId, requestId: handle.requestId }
    }
    current = handle
    return handle
  }

  const refreshStateFromSessions = async () => {
    try {
      const resp = await workerComputer.listComputerSessions(workerId, {})
      if (stopped)
        return
      const matched = resp.sessions.find(s => s.tabId === tabId)
      if (matched) {
        store.applyState(tabId, matched)
        handlers.onState?.(matched)
        if (isClearedComputerStatus(matched.status)) {
          handlers.onClearFrame?.({
            sessionGeneration: matched.sessionGeneration,
            reason: matched.blockedReason,
            message: matched.blockedMessage,
            streamEnded: false,
          })
        }
      }
    }
    catch (err) {
      log.debug('listComputerSessions refresh after stale generation failed', { tabId, err })
    }
  }

  const clearEndedStream = (message: string, endReason?: RpcErrorReason) => {
    handlers.onClearFrame?.({
      sessionGeneration: 0n,
      reason: endReason === RpcErrorReason.COMPUTER_POLICY_DISABLED ? BlockedReasonEnum.POLICY_DISABLED : BlockedReasonEnum.COMPANION_DISCONNECTED,
      message,
      streamEnded: true,
      nextMinStreamEpoch: streamEpoch + 1,
    })
  }

  const run = async () => {
    // oxlint-disable-next-line no-unmodified-loop-condition -- `close` sets `stopped` from outside the loop
    while (!stopped) {
      let openedAt: number | undefined
      let message = 'The computer stream ended.'
      let failure: ChannelError | undefined
      const noteFailure = (err: unknown) => {
        failure = err instanceof ChannelError ? err : undefined
        message = formatErrorMessage(err, message)
      }
      streamEpoch = ++nextStreamEpoch
      lease.set('connecting')

      try {
        const channelId = await channelManager.getOrOpenMediaChannel(workerId)
        if (stopped)
          return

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
            }
            switch (evt.event.case) {
              case 'state': {
                const st = evt.event.value
                store.applyState(tabId, st)
                handlers.onState?.(st)
                if (isClearedComputerStatus(st.status)) {
                  handlers.onClearFrame?.({
                    sessionGeneration: st.sessionGeneration,
                    reason: st.blockedReason,
                    message: st.blockedMessage,
                    streamEnded: false,
                  })
                }
                break
              }
              case 'media': {
                handlers.onMediaPacket({
                  packet: evt.event.value,
                  streamEpoch,
                  isCurrent,
                })
                break
              }
              case 'keycap':
                handlers.onKeycap?.(evt.event.value)
                break
              case 'clearFrame': {
                const cf = evt.event.value
                handlers.onClearFrame?.({
                  sessionGeneration: cf.sessionGeneration,
                  reason: cf.reason,
                  message: cf.message,
                  streamEnded: false,
                })
                break
              }
              default:
                break
            }
          })

          handle.onEnd(finish)
          handle.onError((err) => {
            noteFailure(err)
            finish()
          })
        })
      }
      catch (err) {
        noteFailure(err)
        log.debug('failed to open the computer stream; will retry', { tabId, err })
      }

      detachMediaRegistration()
      current = null
      wakeStream = null

      if (stopped)
        return

      clearEndedStream(message, failure?.reason)
      const refusal = channelManager.fatalCloseInfo(ChannelClass.MEDIA)
      if (refusal) {
        lease.set('refused', fatalCloseMessage(refusal))
        return
      }
      lease.set('error', message)
      if (failure?.code === Code.FailedPrecondition)
        handlers.onPreconditionFailed?.()

      const staleGeneration = failure?.reason === RpcErrorReason.COMPUTER_GENERATION_STALE
      if (staleGeneration) {
        // Take the present session_generation from the Worker, so that an explicit
        // handback can use it at once.
        await refreshStateFromSessions()
        if (stopped)
          return
      }

      if (streamProvedHealthy(openedAt) || staleGeneration)
        backoff.reset(RECONNECT_KEY)

      await new Promise<void>((resolve) => {
        wakeReconnect = resolve
        backoff.schedule(RECONNECT_KEY, resolve)
      })
      wakeReconnect = null
    }
  }

  void run().catch((err: unknown) => log.warn('the computer stream loop failed', { tabId, err }))

  return {
    update: (patch) => {
      let changed = false
      if (
        patch.view !== undefined
        && (patch.view.width !== currentView.width
          || patch.view.height !== currentView.height
          || patch.view.devicePixelRatio !== currentView.devicePixelRatio)
      ) {
        currentView = patch.view
        changed = true
      }
      if (patch.enableAudio !== undefined && patch.enableAudio !== currentEnableAudio) {
        currentEnableAudio = patch.enableAudio
        changed = true
      }
      if (changed)
        reviseConfig()
    },

    selectDisplay: (displayId) => {
      selectedDisplayId = displayId
      if (current !== null)
        revise(takeSelectedDisplay())
    },

    sendFeedback: (feedback, decodedStreamEpoch) => {
      if (stopped || (decodedStreamEpoch !== undefined && (current === null || decodedStreamEpoch !== streamEpoch)))
        return
      if (current === null) {
        pendingFeedback = feedback
        return
      }
      // The decoder gave up a codec, so the keyframe must come in another one.
      const codecsChanged = feedback.requestKeyframe === true
        && !sameCodecs(sentCodecs, acceptedCodecs(currentMediaReg !== null))
      revise({
        feedback,
        ...(codecsChanged ? { config: buildConfig(currentMediaReg !== null) } : {}),
      })
    },

    close: () => {
      if (stopped)
        return
      stopped = true
      clearEndedStream('The computer stream closed.')
      backoff.cancelAll()
      detachMediaRegistration()
      const stream = current
      current = null
      wakeStream?.()
      wakeReconnect?.()
      try {
        stream?.cancel()
      }
      catch (err) {
        log.debug('cancelling the computer stream failed', { tabId, err })
      }
      lease.end()
    },
  }
}
