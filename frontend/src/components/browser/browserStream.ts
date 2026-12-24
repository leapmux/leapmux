import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserEventSchema, BrowserFrame, BrowserPick, WatchBrowserRequestSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import type { ChannelStream } from '~/lib/channel'
import type { BrowserStore } from '~/stores/browser.store'
import { channelManager } from '~/api/workerRpc'
import { WorkerBrowserService } from '~/generated/proto/leapmux/v1/browser_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff, streamProvedHealthy } from '~/lib/retry'
import { WORKER_STREAM_RECONNECT_BACKOFF } from '~/lib/workerPrivateEvents'
import { browserStore } from '~/stores/browser.store'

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
  frame: BrowserFrame
  /** Monotonic identifier shared by every frame of one stream attempt. */
  attemptId: number
  /** Whether the stream attempt that delivered this frame is still current. */
  isCurrent: () => boolean
  /** Acknowledge this frame on the attempt that delivered it. */
  acknowledge: () => void
}

export interface BrowserStreamHandlers {
  /**
   * A screencast frame of the active page. The pane draws it, records its
   * metadata in the store, and acknowledges the delivery. The store never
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
}

export interface BrowserStreamHandle {
  /** Tell the Worker the pane's new size, which sizes the screencast. */
  resize: (view: BrowserViewSize) => void
  /** Stop the stream for good; nothing reconnects after this. */
  close: () => void
}

/**
 * Watch one Browser tab: open `WatchBrowser` on the Worker's channel, keep it
 * open while the pane wants it, and reconnect after a failure with the backoff
 * that the Worker's private-event stream uses.
 *
 * State events go to `store` (`browserStore` in the app); frames go to
 * `handlers.onFrame` and picks to `handlers.onPick`, and neither reaches the
 * store. Every follow-up -- an
 * acknowledgement or a new size -- carries the whole request again with the
 * same `tab_id`: the current size and the newest acknowledgement, so the
 * Worker never reads a missing size as a pane of 0x0.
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
  let current: ChannelStream<typeof WatchBrowserRequestSchema, typeof BrowserEventSchema> | null = null
  // Resolvers that let `close` wake the loop at once instead of waiting for an
  // error that a cancelled stream never delivers, or for the backoff.
  let wakeStream: (() => void) | null = null
  let wakeReconnect: (() => void) | null = null
  const lease = store.leaseConnection(tabId)
  const backoff = createExponentialBackoff<string>({ ...WORKER_STREAM_RECONNECT_BACKOFF })

  const request = (): MessageInitShape<typeof WatchBrowserRequestSchema> => ({
    tabId,
    view: {
      width: Math.max(0, Math.round(currentView.width)),
      height: Math.max(0, Math.round(currentView.height)),
      devicePixelRatio: currentView.devicePixelRatio,
    },
    ackFrameSeq: ackedSeq,
  })

  /** Revise the open stream; a stream that is gone ends through onError. */
  const sendFollowUp = () => {
    try {
      current?.send(request())
    }
    catch (err) {
      log.debug('a follow-up found no open stream', { tabId, err })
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
        const channelId = await channelManager.getOrOpenChannel(workerId)
        // `close` may have run while the channel opened; registering a stream
        // now would feed a pane that is gone.
        if (stopped)
          return
        ackedSeq = 0n
        const handle = channelManager.stream(channelId, WorkerBrowserService.method.watchBrowser, request())
        current = handle
        openedAt = Date.now()
        let answered = false
        const attemptId = ++nextAttemptId
        const isCurrent = () => current === handle
        await new Promise<void>((resolve) => {
          const finish = () => {
            if (isCurrent())
              current = null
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
                const seq = frame.seq
                handlers.onFrame({
                  frame,
                  attemptId,
                  isCurrent,
                  acknowledge: () => {
                    if (!isCurrent() || seq <= ackedSeq)
                      return
                    ackedSeq = seq
                    sendFollowUp()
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
      current = null
      wakeStream = null
      if (stopped)
        return
      failed = true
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
      sendFollowUp()
    },
    close: () => {
      if (stopped)
        return
      stopped = true
      backoff.cancelAll()
      const stream = current
      current = null
      wakeStream?.()
      wakeReconnect?.()
      try {
        stream?.cancel()
      }
      catch (err) {
        log.debug('cancelling the browser stream failed', { tabId, err })
      }
      lease.end()
    },
  }
}
