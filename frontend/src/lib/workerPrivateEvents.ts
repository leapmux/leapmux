// Per-worker subscriber for the worker's E2EE-only Option 1b
// `WatchWorkerPrivateEvents` stream. Each decoded event carries a monotonic
// per-boot `rev`, the caller's `ackedClientSeq` watermark for the
// `<tabInstanceId>:worker-meta` lane, and either a level-triggered
// `WorkerStateUpdate` or an ephemeral `WorkerLiveCommand`.
//
// On subscribe, the worker emits a complete bootstrap snapshot across every
// authorized domain terminated by `WorkerBootstrapComplete{workerBootId}`,
// followed by live state updates and live commands; reconnect happens
// transparently.

import type { Message } from '@bufbuild/protobuf'
import type { ArtifactHistoryTarget } from '~/components/artifacts/artifactHistory'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { UsageLiveActivityLevel, UsageQuotaStateLevel } from '~/generated/proto/leapmux/v1/usage_pb'
import type {
  AgentControlsState,
  AgentInputQueueRevisionLevel,
  AgentInputReplyEvent,
  AgentStateLevel,
  AgentStateRemoved,
  AgentTurnEndEvent,
  GitRepoStateLevel,
  NotificationDestination,
  QuakePanelAction,
  TabAttentionState,
  TabTunnelInfo,
  TerminalSignalEvent,
  TerminalStateLevel,
  TerminalStateRemoved,
  WorkerBootstrapComplete,
  WorkerIdentityState,
  WorkerPrivateEvent,
} from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { TabPayloadView } from '~/lib/tabPayload'
import type { TabStatusView } from '~/lib/tabStatus'
import { batch } from 'solid-js'
import { channelManager } from '~/api/workerRpc'
import { WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { WorkerSystemService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff, streamProvedHealthy } from '~/lib/retry'
import { procedureOf } from '~/lib/rpcProcedure'
import { laneClientId } from '~/lib/sync/clientId'
import { tabPayloadView } from '~/lib/tabPayload'
import { tabStatusView } from '~/lib/tabStatus'

const log = createLogger('workerPrivateEvents')

/**
 * Enclosing revision and caller ack watermark carried by every
 * `WorkerPrivateEvent` frame for the `<tabInstanceId>:worker-meta` lane.
 */
export interface WorkerPrivateEventMeta {
  readonly rev: bigint
  readonly ackedClientSeq: bigint
}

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

/**
 * Maximum time to wait for `WorkerBootstrapComplete` after opening a private
 * event stream before treating the stream as stalled and reconnecting.
 */
export const WORKER_BOOTSTRAP_TIMEOUT_MS = 15_000

/**
 * Timeout for the `WorkerSystemService.Ping` health probe run after a
 * bootstrap timeout to decide whether the shared E2EE channel is wedged.
 */
export const WORKER_BOOTSTRAP_PING_TIMEOUT_MS = 3_000

export interface OpenWorkerPrivateEventStreamOpts {
  onRetryWaitChange?: (waiting: boolean) => void
  workerId: string
  /** Optional override for `WatchWorkerPrivateEventsRequest.client_id`; defaults to `laneClientId('worker-meta')`. */
  clientId?: string
  /** Called for every decoded event after its payload handler runs. */
  onEventMeta?: (meta: WorkerPrivateEventMeta) => void
  /** End-of-bootstrap barrier carrying the Worker's current `worker_boot_id`. */
  onBootstrapComplete?: (evt: WorkerBootstrapComplete, meta: WorkerPrivateEventMeta) => void
  /** Authoritative Worker display name (bootstrap and live updates). */
  onWorkerIdentity?: (evt: WorkerIdentityState, meta: WorkerPrivateEventMeta) => void
  /** Complete Option 1b agent metadata level (bootstrap and live updates). */
  onAgentState?: (evt: AgentStateLevel, meta: WorkerPrivateEventMeta) => void
  /** Agent removed on the Worker. */
  onAgentRemoved?: (evt: AgentStateRemoved, meta: WorkerPrivateEventMeta) => void
  /** Complete Option 1b terminal metadata level (bootstrap and live updates). */
  onTerminalState?: (evt: TerminalStateLevel, meta: WorkerPrivateEventMeta) => void
  /** Terminal removed on the Worker. */
  onTerminalRemoved?: (evt: TerminalStateRemoved, meta: WorkerPrivateEventMeta) => void
  /** Complete active control set for one agent. */
  onAgentControls?: (evt: AgentControlsState, meta: WorkerPrivateEventMeta) => void
  /** Worker-authoritative cross-device attention state for one tab. */
  onTabAttention?: (evt: TabAttentionState, meta: WorkerPrivateEventMeta) => void
  /** Authoritative Git repository metadata level for one toplevel. */
  onGitRepo?: (evt: GitRepoStateLevel, meta: WorkerPrivateEventMeta) => void
  /** Authoritative input queue revision for one agent. */
  onAgentInputQueueRevision?: (evt: AgentInputQueueRevisionLevel, meta: WorkerPrivateEventMeta) => void
  /** Authoritative usage quota snapshots and accounts for this Worker (bootstrap and live updates). */
  onUsageQuota?: (evt: UsageQuotaStateLevel, meta: WorkerPrivateEventMeta) => void
  /** Authoritative live burning tabs and scheduled usage-limit retries for this Worker. */
  onUsageLiveActivity?: (evt: UsageLiveActivityLevel, meta: WorkerPrivateEventMeta) => void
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
  onTabPayloadRegistered?: (evt: { tabId: string, payload: TabPayloadView }, meta: WorkerPrivateEventMeta) => void
  /**
   * Optional callback for `TabPayloadRevoked` events, which the worker emits
   * when a payload-backed tab closes anywhere.
   *
   * Pending creation can be revoked before canonical publication. The shell
   * reclaims that private metadata here. Canonical live tabs keep their metadata
   * until projection retirement, including tabs reassigned to another Worker.
   */
  onTabPayloadRevoked?: (evt: { tabId: string, tabType: TabType }, meta: WorkerPrivateEventMeta) => void
  /**
   * Artifacts or a group changed. An undefined target means that events can be
   * missing, so every reader of the Worker refreshes.
   */
  onArtifactHistoryChanged?: (target?: ArtifactHistoryTarget, meta?: WorkerPrivateEventMeta) => void
  /**
   * The Control CLI asked this account's frontends to show or hide one working
   * DIRECTORY's quake panel on this worker.
   *
   * A COMMAND, not a fact: it carries no state, the worker stores none, and it
   * is excluded from the subscribe-time replay -- so nothing here has to guard
   * against a reconnect reopening a panel the user closed.
   */
  onQuakePanelCommand?: (evt: { workingDir: string, action: QuakePanelAction }, meta: WorkerPrivateEventMeta) => void
  /**
   * A process asked through `leapmux control notify` to show a notification.
   * `sourceTabId` is the tab that the Worker stamped from the caller's control
   * token, or '' for a caller in no tab.
   *
   * A reconnect never replays the toast.
   */
  onUserNotification?: (evt: WorkerNotification, meta: WorkerPrivateEventMeta) => void
  onUserNotificationCleared?: (id: string, meta: WorkerPrivateEventMeta) => void
  /**
   * The Control CLI asked to show one tab that this worker hosts. A COMMAND,
   * like `onQuakePanelCommand`.
   */
  onTabRevealCommand?: (evt: { tabId: string }, meta: WorkerPrivateEventMeta) => void
  /**
   * The status of one tab changed: a status to show, or undefined when it was
   * cleared. Fires during the bootstrap replay, once per tab whose status is
   * set, and for each live change.
   */
  onTabStatusChanged?: (evt: { tabId: string, status: TabStatusView | undefined }, meta: WorkerPrivateEventMeta) => void
  /**
   * The tunnel sessions that the processes of this worker's tabs hold open.
   * Each event states the whole list, never one change. Fires during the
   * bootstrap replay when the list is not empty, and for each live change.
   */
  onTabTunnelsChanged?: (sessions: WorkerTabTunnel[], meta: WorkerPrivateEventMeta) => void
  /**
   * The full list of SSH hosts supervised by this gateway Worker. Fires during
   * the bootstrap replay when SSH supervision is enabled, and on every live
   * CRUD or status change.
   */
  onSshHostsChanged?: (hosts: SshHost[], meta: WorkerPrivateEventMeta) => void
  /**
   * A close that a client requested with a close_id ended. Fires for each live
   * outcome, and during the bootstrap replay for every outcome that the Worker
   * still keeps, including the outcomes of other clients' closes. The receiver
   * matches `closeId` and drops every other outcome.
   */
  onTabCloseFinished?: (evt: { tabId: string, tabType: TabType, closeId: string, outcome: TabCloseOutcome }, meta: WorkerPrivateEventMeta) => void
  /** Ephemeral turn-end notification for an agent (live-only). */
  onAgentTurnEnd?: (evt: AgentTurnEndEvent, meta: WorkerPrivateEventMeta) => void
  /** Ephemeral notification that an agent's queued input reply changed (live-only). */
  onAgentInputReplyChanged?: (evt: AgentInputReplyEvent, meta: WorkerPrivateEventMeta) => void
  /** Ephemeral bell or OSC notification signal for a terminal (live-only). */
  onTerminalSignal?: (evt: TerminalSignalEvent, meta: WorkerPrivateEventMeta) => void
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
  /** Opening the channel or stream failed before subscription started. */
  onConnectError?: (err: unknown) => void
  /**
   * Maximum time in milliseconds to wait for `WorkerBootstrapComplete` before
   * cancelling the stalled stream and reconnecting. Defaults to
   * {@link WORKER_BOOTSTRAP_TIMEOUT_MS}. Set `<= 0` to disable.
   */
  bootstrapTimeoutMs?: number
  /**
   * Maximum time in milliseconds to wait for the `WorkerSystemService.Ping`
   * probe after a bootstrap timeout before closing the shared E2EE channel.
   * Defaults to {@link WORKER_BOOTSTRAP_PING_TIMEOUT_MS}. Set `<= 0` to skip
   * probing.
   */
  bootstrapPingTimeoutMs?: number
  /** Fired when a stream fails to deliver `WorkerBootstrapComplete` within `bootstrapTimeoutMs`. */
  onBootstrapTimeout?: () => void
  /** Fired when the subscription loop exits permanently because `channelManager.fatalCloseInfo()` is set. */
  onFatalExit?: () => void
}

/**
 * Open a per-Worker subscription. Only close tears down a live stream.
 * A manual retry consumes an existing delay in the same subscription loop.
 */
export function openWorkerPrivateEventStream(opts: OpenWorkerPrivateEventStreamOpts) {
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
  let bootstrapTimer: ReturnType<typeof setTimeout> | null = null
  let retryWaitVisible = false

  function clearBootstrapTimer(): void {
    if (bootstrapTimer !== null) {
      clearTimeout(bootstrapTimer)
      bootstrapTimer = null
    }
  }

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

  let hasTimedOutBootstrap = false
  let activeStalledCancel: (() => void) | null = null
  let activeProbeAbort: AbortController | null = null
  let retryImmediately = false

  async function probeAndCloseIfUnhealthy(channelId: string): Promise<void> {
    const pingTimeoutMs = opts.bootstrapPingTimeoutMs ?? WORKER_BOOTSTRAP_PING_TIMEOUT_MS
    if (stopped || channelManager.fatalCloseInfo() || pingTimeoutMs <= 0)
      return
    const abort = new AbortController()
    activeProbeAbort = abort
    let timedOut = false
    const timer = setTimeout(() => {
      timedOut = true
      abort.abort()
    }, pingTimeoutMs)
    try {
      await channelManager.call(
        channelId,
        procedureOf(WorkerSystemService.method.ping),
        new Uint8Array(),
        undefined,
        abort.signal,
      )
    }
    catch (err) {
      // Close the shared channel only when ping actually failed or timed out —
      // never when teardown or a manual reconnectNow aborted the probe.
      if (!stopped && !channelManager.fatalCloseInfo() && (timedOut || !abort.signal.aborted)) {
        log.warn('private event stream bootstrap ping probe failed; closing E2EE channel', {
          workerId: opts.workerId,
          channelId,
          timedOut,
          err,
        })
        await channelManager.closeChannel(channelId).catch(() => {})
      }
    }
    finally {
      clearTimeout(timer)
      if (activeProbeAbort === abort)
        activeProbeAbort = null
    }
  }

  function invokeCallback(label: string, fn: (() => void) | undefined): void {
    if (!fn)
      return
    try {
      fn()
    }
    catch (err) {
      log.warn(`the ${label} callback threw`, { workerId: opts.workerId, err })
    }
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

  function stopResources(): void {
    stopped = true
    clearBootstrapTimer()
    activeProbeAbort?.abort()
    activeProbeAbort = null
    unsubscribeFatalClose()
    reconnectBackoff.cancelAll()
  }

  const start = async () => {
    // oxlint-disable-next-line no-unmodified-loop-condition
    while (!stopped && !channelManager.fatalCloseInfo()) {
      // Set once this attempt holds a stream. See `streamProvedHealthy`.
      let activeChannelId: string | undefined
      let openedAt: number | undefined
      let bootstrapCompleted = false
      let bootstrapTimedOut = false
      try {
        const channelId = await channelManager.getOrOpenChannel(opts.workerId)
        activeChannelId = channelId
        // Teardown may have run while we were awaiting the (genuinely async,
        // E2EE) channel open. At that instant currentClose was still null, so
        // the returned cleanup closed nothing -- bail before registering the
        // stream listener, or it would stay subscribed and keep firing the
        // opts.on* callbacks into a torn-down caller (mirrors useUserEvents'
        // attemptDisposed guard).
        if (stopped)
          return
        const handle = channelManager.stream(channelId, WorkerPrivateService.method.watchWorkerPrivateEvents, {
          clientId: opts.clientId ?? laneClientId('worker-meta'),
        })
        currentClose = () => handle.cancel()
        openedAt = Date.now()
        const timeoutMs = opts.bootstrapTimeoutMs ?? WORKER_BOOTSTRAP_TIMEOUT_MS

        await new Promise<void>((resolve) => {
          let settled = false
          // The Worker sends one state update per tab. Rebuilding the UI after
          // each message makes a snapshot quadratic. Keep the stream order and
          // publish partial results even when the snapshot or the page stalls.
          let pending: WorkerPrivateEvent[] = []
          let timer: ReturnType<typeof setTimeout> | undefined
          const flush = () => {
            clearTimeout(timer)
            timer = undefined
            const events = pending
            pending = []
            if (events.length && !stopped)
              invokeCallback('bootstrap batch', () => batch(() => events.forEach(dispatch)))
          }
          const finish = () => {
            if (settled)
              return
            settled = true
            flush()
            activeStalledCancel = null
            clearBootstrapTimer()
            resolve()
          }
          const cancelActiveHandle = () => {
            try {
              handle.cancel()
            }
            catch { /* ignore */ }
            finish()
          }
          if (hasTimedOutBootstrap)
            activeStalledCancel = cancelActiveHandle
          wakeStream = finish
          function dispatch(evt: WorkerPrivateEvent) {
            if (stopped || wakeStream !== finish)
              return
            // A frame that does not decode reaches onError below, so this try
            // holds for a throw from a callback alone. The stream stays healthy
            // then, and one bad callback costs no reconnect.
            const meta: WorkerPrivateEventMeta = {
              rev: evt.rev,
              ackedClientSeq: evt.ackedClientSeq,
            }
            try {
              switch (evt.payload.case) {
                case 'stateUpdate': {
                  const u = evt.payload.value.update
                  switch (u.case) {
                    case 'bootstrapComplete':
                      bootstrapCompleted = true
                      hasTimedOutBootstrap = false
                      activeStalledCancel = null
                      clearBootstrapTimer()
                      opts.onBootstrapComplete?.(u.value, meta)
                      break
                    case 'workerIdentity':
                      opts.onWorkerIdentity?.(u.value, meta)
                      break
                    case 'agentState':
                      opts.onAgentState?.(u.value, meta)
                      break
                    case 'agentRemoved':
                      opts.onAgentRemoved?.(u.value, meta)
                      break
                    case 'terminalState':
                      opts.onTerminalState?.(u.value, meta)
                      break
                    case 'terminalRemoved':
                      opts.onTerminalRemoved?.(u.value, meta)
                      break
                    case 'agentControls':
                      opts.onAgentControls?.(u.value, meta)
                      break
                    case 'tabAttention':
                      opts.onTabAttention?.(u.value, meta)
                      break
                    case 'gitRepo':
                      opts.onGitRepo?.(u.value, meta)
                      break
                    case 'tabPayloadRegistered': {
                      const r = u.value
                      // A payload this client cannot read -- a tab kind a newer
                      // peer registered -- is dropped rather than half-applied:
                      // patching a partial shape would leave a tab claiming to be
                      // a FILE with no path.
                      const payload = tabPayloadView(r.payload, r.artifactDetails, r.artifactGroupDetails)
                      if (payload)
                        opts.onTabPayloadRegistered?.({ tabId: r.tabId, payload }, meta)
                      break
                    }
                    case 'tabPayloadRevoked': {
                      const r = u.value
                      opts.onTabPayloadRevoked?.({ tabId: r.tabId, tabType: r.tabType }, meta)
                      break
                    }
                    case 'tabStatusChanged': {
                      const r = u.value
                      opts.onTabStatusChanged?.({
                        tabId: r.tabId,
                        status: tabStatusView(r.status),
                      }, meta)
                      break
                    }
                    case 'tabTunnelsChanged': {
                      opts.onTabTunnelsChanged?.(u.value.sessions.map(session => ({
                        sessionId: session.sessionId,
                        tabId: session.tabId,
                        tabType: session.tabType,
                        targetWorkerId: session.targetWorkerId,
                        targetAddr: session.targetAddr,
                        targetPort: session.targetPort,
                      })), meta)
                      break
                    }
                    case 'sshHostsChanged':
                      opts.onSshHostsChanged?.(u.value.hosts, meta)
                      break
                    case 'userNotificationCleared':
                      opts.onUserNotificationCleared?.(u.value.id, meta)
                      break
                    case 'tabCloseFinished': {
                      const r = u.value
                      if (r.tab && r.outcome) {
                        opts.onTabCloseFinished?.({
                          tabId: r.tab.tabId,
                          tabType: r.tab.tabType,
                          closeId: r.closeId,
                          outcome: r.outcome,
                        }, meta)
                      }
                      break
                    }
                    case 'artifactRevisionSubscriptionReady':
                      opts.onArtifactHistoryChanged?.(undefined, meta)
                      break
                    case 'agentInputQueueRevision':
                      opts.onAgentInputQueueRevision?.(u.value, meta)
                      break
                    case 'usageQuota':
                      opts.onUsageQuota?.(u.value, meta)
                      break
                    case 'usageLiveActivity':
                      opts.onUsageLiveActivity?.(u.value, meta)
                      break
                    case undefined:
                      break
                  }
                  break
                }
                case 'command': {
                  const c = evt.payload.value.command
                  switch (c.case) {
                    case 'quakePanelCommand': {
                      const r = c.value
                      opts.onQuakePanelCommand?.({ workingDir: r.workingDir, action: r.action }, meta)
                      break
                    }
                    case 'userNotification': {
                      const r = c.value
                      opts.onUserNotification?.({
                        id: r.id,
                        title: r.title,
                        body: r.body,
                        sourceTabId: r.sourceTabId,
                        destination: r.destination,
                      }, meta)
                      break
                    }
                    case 'tabRevealCommand': {
                      const r = c.value
                      opts.onTabRevealCommand?.({ tabId: r.tabId }, meta)
                      break
                    }
                    case 'artifactRevisionsChanged': {
                      // An empty event says nothing. It must not turn into the
                      // undefined target, which refreshes every artifact.
                      const { artifactIds, groupId } = c.value
                      if (artifactIds.length > 0 || groupId)
                        opts.onArtifactHistoryChanged?.({ artifactIds, groupId }, meta)
                      break
                    }
                    case 'agentTurnEnd':
                      opts.onAgentTurnEnd?.(c.value, meta)
                      break
                    case 'agentInputReplyChanged':
                      opts.onAgentInputReplyChanged?.(c.value, meta)
                      break
                    case 'terminalSignal':
                      opts.onTerminalSignal?.(c.value, meta)
                      break
                    case undefined:
                      break
                  }
                  break
                }
                case undefined:
                  break
              }
              opts.onEventMeta?.(meta)
            }
            catch (err) {
              log.warn('a private event callback threw', { workerId: opts.workerId, err })
            }
          }
          handle.onMessage((evt) => {
            if (stopped || settled)
              return
            if (bootstrapCompleted) {
              dispatch(evt)
              return
            }
            if (evt.payload.case !== 'stateUpdate') {
              flush()
              dispatch(evt)
              return
            }
            pending.push(evt)
            if (evt.payload.value.update.case === 'bootstrapComplete')
              flush()
            else
              timer ??= setTimeout(flush, 32)
          })
          handle.onEnd(() => finish())
          handle.onError((err) => {
            log.debug('private event stream error', { workerId: opts.workerId, err })
            finish()
          })
          if (timeoutMs > 0) {
            bootstrapTimer = setTimeout(() => {
              bootstrapTimer = null
              if (stopped || settled || bootstrapCompleted)
                return
              bootstrapTimedOut = true
              hasTimedOutBootstrap = true
              log.warn('private event stream bootstrap timed out; reconnecting', {
                workerId: opts.workerId,
                timeoutMs,
              })
              invokeCallback('bootstrap-timeout', opts.onBootstrapTimeout)
              cancelActiveHandle()
            }, timeoutMs)
          }
          // Attach handle listeners before notifying the caller so any
          // synchronous close or error settles this attempt cleanly while still
          // resetting caller state before async bootstrap frames arrive.
          invokeCallback('subscribe', opts.onSubscribed)
        })
      }
      catch (err) {
        log.debug('failed to open private event stream; will retry', { workerId: opts.workerId, err })
        if (!stopped && openedAt === undefined) {
          invokeCallback('connect-error', opts.onConnectError
            ? () => opts.onConnectError?.(err)
            : undefined)
        }
      }
      clearBootstrapTimer()
      activeStalledCancel = null
      wakeStream = null
      currentClose = null
      if (!stopped && openedAt !== undefined)
        invokeCallback('disconnect', opts.onDisconnected)
      if (stopped || channelManager.fatalCloseInfo())
        break
      if (bootstrapTimedOut && activeChannelId && !retryImmediately) {
        await probeAndCloseIfUnhealthy(activeChannelId)
        if (stopped || channelManager.fatalCloseInfo())
          break
      }
      if (retryImmediately) {
        retryImmediately = false
        continue
      }
      // A stream that timed out waiting for WorkerBootstrapComplete never
      // became healthy even when timeoutMs >= STREAM_HEALTHY_AFTER_MS.
      if (!bootstrapTimedOut && streamProvedHealthy(openedAt))
        reconnectBackoff.reset(RECONNECT_KEY)
      await new Promise<void>((resolve) => {
        wakeReconnect = resolve
        reconnectBackoff.schedule(RECONNECT_KEY, finishReconnectWait)
        setRetryWaitVisible(true)
      })
    }
    if (!stopped && channelManager.fatalCloseInfo()) {
      stopResources()
      invokeCallback('fatal-exit', opts.onFatalExit)
    }
  }

  start().catch((err: unknown) => log.warn('The private stream stopped.', { workerId: opts.workerId, err }))

  return {
    reconnectNow() {
      if (stopped || channelManager.fatalCloseInfo())
        return
      if (wakeReconnect) {
        reconnectBackoff.reset(RECONNECT_KEY)
        finishReconnectWait()
        return
      }
      if (activeProbeAbort) {
        reconnectBackoff.reset(RECONNECT_KEY)
        retryImmediately = true
        const probe = activeProbeAbort
        activeProbeAbort = null
        probe.abort()
        return
      }
      if (hasTimedOutBootstrap && activeStalledCancel) {
        reconnectBackoff.reset(RECONNECT_KEY)
        retryImmediately = true
        const cancelStalled = activeStalledCancel
        activeStalledCancel = null
        cancelStalled()
      }
    },
    close() {
      if (stopped)
        return
      stopResources()
      activeStalledCancel = null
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
