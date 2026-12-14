// Per-worker subscriber for the worker's E2EE-only
// `WatchWorkerPrivateEvents` stream. Each decoded event -- a tab fact
// (`TabRenamed`, `TabPayloadRegistered`, `TabPayloadRevoked`,
// `TabStatusChanged`, `TabTunnelsChanged`), gateway SSH host snapshot
// (`SshHostsChanged`), the outcome of a tab close (`TabCloseFinished`), or a
// command to the frontends (`QuakePanelCommand`, `UserNotification`,
// `TabRevealCommand`) -- is surfaced to the caller;
// reconnect happens transparently. The worker emits a one-shot bootstrap reply
// at subscribe time (one `TabPayloadRegistered` per `worker_tab_payloads` row
// the caller owns, one `TabStatusChanged` per tab whose status is set, one
// `TabTunnelsChanged` when a tab tunnel session is open, and one
// `SshHostsChanged` when SSH supervision is enabled) so a late-joining client
// receives the full state before any live events.

import type { Message } from '@bufbuild/protobuf'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { NotificationDestination, QuakePanelAction, TabTunnelInfo } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { TabPayloadView } from '~/lib/tabPayload'
import type { TabStatusView } from '~/lib/tabStatus'
import { channelManager } from '~/api/workerRpc'
import { WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff, streamProvedHealthy } from '~/lib/retry'
import { tabPayloadView } from '~/lib/tabPayload'
import { tabStatusView } from '~/lib/tabStatus'

const log = createLogger('workerPrivateEvents')

/**
 * One tunnel session that a process of a tab holds open, as the Worker that
 * hosts the tab reports it. The Worker of the stream is that host.
 *
 * The fields of the proto `TabTunnelInfo`, which documents each one, without
 * the message metadata. A scalar or enum field that the proto gains then fails
 * to compile in the `tabTunnelsChanged` mapping below until the mapping copies
 * it.
 */
export type WorkerTabTunnel = Omit<TabTunnelInfo, keyof Message>

export interface WorkerNotification {
  id: string
  title: string
  body: string
  sourceTabId: string
  destination: NotificationDestination | undefined
}

// One stream per call, so a single fixed backoff key suffices.
const RECONNECT_KEY = 'reconnect'

/**
 * The reconnect backoff of a per-Worker E2EE stream that the shell or a pane
 * keeps open: this module's private events, and a Browser tab's live view
 * (`openBrowserStream`). One value, so the two streams that share a channel
 * cannot drift apart in how hard they redial it.
 */
export const WORKER_STREAM_RECONNECT_BACKOFF = {
  initialMs: 250,
  maxMs: 8000,
} as const

interface OpenStreamOpts {
  onRetryWaitChange?: (waiting: boolean) => void
  workerId: string
  onTabRenamed: (evt: { tabId: string, tabType: TabType, title: string, originClientId: string }) => void
  /**
   * Optional callback for `TabPayloadRegistered` events — fires both
   * during the bootstrap replay and on live updates. Idempotent on the
   * receiver side: it patches `tabMetadata`, which drops a write equal to
   * what is stored.
   *
   * `payload.workingDir` is the tab's git context as the WORKER resolved it
   * (see the RPC's proto doc), so a client that learns of the tab here groups
   * it exactly where the client that opened it did.
   */
  onTabPayloadRegistered?: (evt: { tabId: string, payload: TabPayloadView }) => void
  /**
   * Optional callback for `TabPayloadRevoked` events, which the worker emits
   * when a payload-backed tab closes anywhere.
   *
   * Pending creation can be revoked before canonical publication. The shell
   * reclaims that private metadata here. Canonical live tabs keep their metadata
   * until projection retirement, including tabs reassigned to another Worker.
   */
  onTabPayloadRevoked?: (evt: { tabId: string, tabType: TabType }) => void
  onArtifactHistoryChanged?: (artifactId?: string) => void
  /**
   * The Control CLI asked this account's frontends to show or hide one working
   * DIRECTORY's quake panel on this worker.
   *
   * A COMMAND, not a fact: it carries no state, the worker stores none, and it
   * is excluded from the subscribe-time replay -- so nothing here has to guard
   * against a reconnect reopening a panel the user closed.
   */
  onQuakePanelCommand?: (evt: { workingDir: string, action: QuakePanelAction }) => void
  /**
   * A process asked through `leapmux control notify` to show a notification.
   * `sourceTabId` is the tab that the Worker stamped from the caller's control
   * token, or '' for a caller in no tab.
   *
   * A reconnect never replays the toast.
   */
  onUserNotification?: (evt: WorkerNotification) => void
  onUserNotificationCleared?: (id: string) => void
  /**
   * The Control CLI asked to show one tab that this worker hosts. A COMMAND,
   * like `onQuakePanelCommand`.
   */
  onTabRevealCommand?: (evt: { tabId: string }) => void
  /**
   * The status of one tab changed: a status to show, or undefined when it was
   * cleared. Fires during the bootstrap replay, once per tab whose status is
   * set, and for each live change.
   */
  onTabStatusChanged?: (evt: { tabId: string, status: TabStatusView | undefined }) => void
  /**
   * The tunnel sessions that the processes of this worker's tabs hold open.
   * Each event states the whole list, never one change. Fires during the
   * bootstrap replay when the list is not empty, and for each live change.
   */
  onTabTunnelsChanged?: (sessions: WorkerTabTunnel[]) => void
  /**
   * The full list of SSH hosts supervised by this gateway Worker. Fires during
   * the bootstrap replay when SSH supervision is enabled, and on every live
   * CRUD or status change.
   */
  onSshHostsChanged?: (hosts: SshHost[]) => void
  /** The Worker's display name changed via `RenameWorker`. Live-only. */
  onWorkerRenamed?: (evt: { name: string }) => void
  /**
   * A close that a client requested with a close_id ended. Fires for each live
   * outcome, and during the bootstrap replay for every outcome that the Worker
   * still keeps, including the outcomes of other clients' closes. The receiver
   * matches `closeId` and drops every other outcome.
   */
  onTabCloseFinished?: (evt: { tabId: string, tabType: TabType, closeId: string, outcome: TabCloseOutcome }) => void
  /**
   * A new stream opened, before any of its events. The worker's bootstrap then
   * replays every status that is set and the tab tunnel list when it is not
   * empty, so a caller that keeps either one drops this worker's old state
   * here: a status cleared, or a tunnel session ended, while no stream ran
   * would otherwise stay on screen.
   */
  onSubscribed?: () => void
  /** An open stream ended or failed. Fires before the next reconnect attempt. */
  onDisconnected?: () => void
}

/**
 * Open a per-Worker subscription. Only close tears down a live stream.
 * A manual retry consumes an existing delay in the same subscription loop.
 */
export function openWorkerPrivateEventStream(opts: OpenStreamOpts) {
  let stopped = false
  let currentClose: (() => void) | null = null
  // Resolver for an active stream wait, so teardown can wake the loop immediately
  // instead of waiting for a transport-level error that may never fire —
  // handle.cancel() detaches the listener synchronously, so onEnd/onError never
  // resolve the stream-wait Promise on a clean teardown with a live channel.
  let wakeStream: (() => void) | null = null
  // Resolver for a pending reconnect wait, so teardown can wake the loop
  // immediately instead of letting it sit out the full backoff delay.
  let wakeReconnect: (() => void) | null = null
  let retryWaitVisible = false

  function setRetryWaitVisible(visible: boolean): void {
    if (retryWaitVisible === visible)
      return
    retryWaitVisible = visible
    opts.onRetryWaitChange?.(visible)
  }

  function finishReconnectWait(): void {
    const wake = wakeReconnect
    wakeReconnect = null
    wake?.()
    setRetryWaitVisible(false)
  }

  // Shared jittered backoff (matching useUserEvents / useWorkspaceConnection)
  // in place of the previous hand-rolled, jitter-free doubling closure.
  const reconnectBackoff = createExponentialBackoff<string>({ ...WORKER_STREAM_RECONNECT_BACKOFF })

  // Login creates new subscriptions. Until then the relay rejects every
  // open, even for a stream already waiting when another channel closed.
  const unsubscribeFatalClose = channelManager.onFatalClose(() => {
    reconnectBackoff.cancelAll()
    finishReconnectWait()
  })

  const start = async () => {
    // eslint-disable-next-line no-unmodified-loop-condition
    while (!stopped && !channelManager.fatalCloseInfo()) {
      // Set once this attempt holds a stream. See `streamProvedHealthy`.
      let openedAt: number | undefined
      try {
        const channelId = await channelManager.getOrOpenChannel(opts.workerId)
        // Teardown may have run while we were awaiting the (genuinely async,
        // E2EE) channel open. At that instant currentClose was still null, so
        // the returned cleanup closed nothing -- bail before registering the
        // stream listener, or it would stay subscribed and keep firing the
        // opts.on* callbacks into a torn-down caller (mirrors useUserEvents'
        // attemptDisposed guard).
        if (stopped)
          return
        const handle = channelManager.stream(channelId, WorkerPrivateService.method.watchWorkerPrivateEvents, {})
        currentClose = () => handle.cancel()
        openedAt = Date.now()
        // Before the message listener: the bootstrap's first frame must find
        // the caller's state already reset.
        try {
          opts.onSubscribed?.()
        }
        catch (err) {
          log.warn('the subscribe callback threw', { workerId: opts.workerId, err })
        }

        await new Promise<void>((resolve) => {
          wakeStream = resolve
          handle.onMessage((evt) => {
            if (stopped || wakeStream !== resolve)
              return
            // A frame that does not decode reaches onError below, so this try
            // holds for a throw from a callback alone. The stream stays healthy
            // then, and one bad callback costs no reconnect.
            try {
              switch (evt.event.case) {
                case 'tabRenamed': {
                  const r = evt.event.value
                  opts.onTabRenamed({
                    tabId: r.tabId,
                    tabType: r.tabType,
                    title: r.title,
                    originClientId: r.originClientId,
                  })
                  break
                }
                case 'tabPayloadRegistered': {
                  const r = evt.event.value
                  // A payload this client cannot read -- a tab kind a newer
                  // peer registered -- is dropped rather than half-applied:
                  // patching a partial shape would leave a tab claiming to be
                  // a FILE with no path.
                  const payload = tabPayloadView(r.payload)
                  if (payload)
                    opts.onTabPayloadRegistered?.({ tabId: r.tabId, payload })
                  break
                }
                case 'tabPayloadRevoked': {
                  const r = evt.event.value
                  opts.onTabPayloadRevoked?.({ tabId: r.tabId, tabType: r.tabType })
                  break
                }
                case 'artifactRevisionsChanged': {
                  const artifactId = evt.event.value.artifactId
                  if (artifactId)
                    opts.onArtifactHistoryChanged?.(artifactId)
                  break
                }
                case 'artifactRevisionSubscriptionReady': {
                  opts.onArtifactHistoryChanged?.()
                  break
                }
                case 'quakePanelCommand': {
                  const r = evt.event.value
                  opts.onQuakePanelCommand?.({ workingDir: r.workingDir, action: r.action })
                  break
                }
                case 'userNotification': {
                  const r = evt.event.value
                  opts.onUserNotification?.({
                    id: r.id,
                    title: r.title,
                    body: r.body,
                    sourceTabId: r.sourceTabId,
                    destination: r.destination,
                  })
                  break
                }
                case 'userNotificationCleared': {
                  opts.onUserNotificationCleared?.(evt.event.value.id)
                  break
                }
                case 'tabRevealCommand': {
                  const r = evt.event.value
                  opts.onTabRevealCommand?.({ tabId: r.tabId })
                  break
                }
                case 'tabStatusChanged': {
                  const r = evt.event.value
                  opts.onTabStatusChanged?.({
                    tabId: r.tabId,
                    status: tabStatusView(r.status),
                  })
                  break
                }
                case 'tabTunnelsChanged': {
                  opts.onTabTunnelsChanged?.(evt.event.value.sessions.map(session => ({
                    sessionId: session.sessionId,
                    tabId: session.tabId,
                    tabType: session.tabType,
                    targetWorkerId: session.targetWorkerId,
                    targetAddr: session.targetAddr,
                    targetPort: session.targetPort,
                  })))
                  break
                }
                case 'sshHostsChanged': {
                  opts.onSshHostsChanged?.(evt.event.value.hosts)
                  break
                }
                case 'workerRenamed': {
                  opts.onWorkerRenamed?.({ name: evt.event.value.name })
                  break
                }
                case 'tabCloseFinished': {
                  const r = evt.event.value
                  if (r.tab && r.outcome) {
                    opts.onTabCloseFinished?.({
                      tabId: r.tab.tabId,
                      tabType: r.tab.tabType,
                      closeId: r.closeId,
                      outcome: r.outcome,
                    })
                  }
                  break
                }
              }
            }
            catch (err) {
              log.warn('a private event callback threw', { workerId: opts.workerId, err })
            }
          })
          handle.onEnd(() => resolve())
          handle.onError((err) => {
            log.debug('private event stream error', { workerId: opts.workerId, err })
            resolve()
          })
        })
      }
      catch (err) {
        log.debug('failed to open private event stream; will retry', { workerId: opts.workerId, err })
      }
      wakeStream = null
      currentClose = null
      if (!stopped && openedAt !== undefined) {
        try {
          opts.onDisconnected?.()
        }
        catch (err) {
          log.warn('the disconnect callback threw', { workerId: opts.workerId, err })
        }
      }
      if (stopped || channelManager.fatalCloseInfo())
        return
      if (streamProvedHealthy(openedAt))
        reconnectBackoff.reset(RECONNECT_KEY)
      await new Promise<void>((resolve) => {
        wakeReconnect = resolve
        reconnectBackoff.schedule(RECONNECT_KEY, finishReconnectWait)
        setRetryWaitVisible(true)
      })
    }
  }

  start().catch(err => log.warn('The private stream stopped.', { workerId: opts.workerId, err }))

  return {
    reconnectNow() {
      if (stopped || !wakeReconnect || channelManager.fatalCloseInfo())
        return
      reconnectBackoff.reset(RECONNECT_KEY)
      finishReconnectWait()
    },
    close() {
      if (stopped)
        return
      stopped = true
      unsubscribeFatalClose()
      reconnectBackoff.cancelAll()
      wakeStream?.()
      wakeStream = null
      finishReconnectWait()
      try {
        currentClose?.()
      }
      catch { /* ignore */ }
    },
  }
}
