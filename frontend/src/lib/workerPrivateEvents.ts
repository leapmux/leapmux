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
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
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
} from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { SyncCommandEnvelope, SyncDispatchOutcome, SyncEngine } from '~/lib/sync/syncEngine'
import type { TabPayloadView } from '~/lib/tabPayload'
import type { TabStatusView } from '~/lib/tabStatus'
import { Code, ConnectError } from '@connectrpc/connect'
import { channelManager } from '~/api/workerRpc'
import { WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { ChannelError } from '~/lib/channelError'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff, streamProvedHealthy } from '~/lib/retry'
import { laneClientId } from '~/lib/sync/clientId'
import { createSyncEngine } from '~/lib/sync/syncEngine'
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

export interface WorkerMetaState {
  readonly workerName: string | undefined
  readonly agentTitles: Readonly<Record<string, string>>
  readonly terminalTitles: Readonly<Record<string, string>>
}

export type WorkerMetaCmd
  = | { kind: 'renameWorker', name: string }
    | { kind: 'renameAgent', agentId: string, title: string }
    | { kind: 'renameTerminal', terminalId: string, title: string }

export interface WorkerMetaAuthoritativePatch {
  workerName?: string
  agentTitle?: { agentId: string, title: string }
  agentRemoved?: string
  terminalTitle?: { terminalId: string, title: string }
  terminalRemoved?: string
  reconcile?: {
    seenAgentIds: ReadonlySet<string>
    seenTerminalIds: ReadonlySet<string>
  }
}

export type WorkerMetaSender = (
  workerId: string,
  entries: readonly SyncCommandEnvelope<WorkerMetaCmd>[],
  opts: { unload: boolean },
) => Promise<readonly SyncDispatchOutcome<string>[]>

function emptyWorkerMetaState(): WorkerMetaState {
  return {
    workerName: undefined,
    agentTitles: {},
    terminalTitles: {},
  }
}

function reduceWorkerMetaState(state: WorkerMetaState, cmd: WorkerMetaCmd): WorkerMetaState {
  switch (cmd.kind) {
    case 'renameWorker':
      return {
        ...state,
        workerName: cmd.name,
      }
    case 'renameAgent':
      return {
        ...state,
        agentTitles: {
          ...state.agentTitles,
          [cmd.agentId]: cmd.title,
        },
      }
    case 'renameTerminal':
      return {
        ...state,
        terminalTitles: {
          ...state.terminalTitles,
          [cmd.terminalId]: cmd.title,
        },
      }
  }
}

function classifyWorkerMetaError(err: unknown): 'rejected' | 'unknown' {
  const code = err instanceof ChannelError
    ? err.code
    : (err instanceof ConnectError
        ? err.code
        : undefined)
  if (
    code === Code.InvalidArgument
    || code === Code.PermissionDenied
    || code === Code.FailedPrecondition
    || code === Code.NotFound
    || code === Code.AlreadyExists
    || code === Code.Unauthenticated
  ) {
    return 'rejected'
  }
  return 'unknown'
}

async function defaultSendWorkerMeta(
  workerId: string,
  entries: readonly SyncCommandEnvelope<WorkerMetaCmd>[],
): Promise<readonly SyncDispatchOutcome<string>[]> {
  const rpc = await import('~/api/workerRpc')
  const outcomes: SyncDispatchOutcome<string>[] = []
  for (const entry of entries) {
    const clientSeq = BigInt(entry.clientSeq)
    try {
      switch (entry.cmd.kind) {
        case 'renameWorker': {
          const resp = await rpc.workerSystem.renameWorker(workerId, {
            name: entry.cmd.name,
            clientId: entry.clientId,
            clientSeq,
          })
          outcomes.push({ kind: 'committed', value: resp.name || entry.cmd.name })
          break
        }
        case 'renameAgent': {
          const resp = await rpc.workerAgent.renameAgent(workerId, {
            agentId: entry.cmd.agentId,
            title: entry.cmd.title,
            clientId: entry.clientId,
            clientSeq,
          })
          outcomes.push({ kind: 'committed', value: resp.title || entry.cmd.title })
          break
        }
        case 'renameTerminal': {
          const resp = await rpc.workerTerminal.renameTerminal(workerId, {
            terminalId: entry.cmd.terminalId,
            title: entry.cmd.title,
            clientId: entry.clientId,
            clientSeq,
          })
          outcomes.push({ kind: 'committed', value: resp.title || entry.cmd.title })
          break
        }
      }
    }
    catch (err) {
      const kind = classifyWorkerMetaError(err)
      outcomes.push(
        kind === 'rejected'
          ? { kind: 'rejected', reason: err }
          : { kind: 'unknown', reason: err },
      )
    }
  }
  return outcomes
}

/**
 * Per-Worker `worker-meta` `SyncEngine` registry shared between
 * `useWorkerPrivateStreams` (which feeds `ackedClientSeq` and `workerBootId`)
 * and rename callers (`renameTab` / `workerRename`).
 */
export function createWorkerMetaSyncRegistry(opts?: {
  send?: WorkerMetaSender
  coalesceMs?: number
}) {
  const sendFn = opts?.send ?? defaultSendWorkerMeta
  const engines = new Map<string, SyncEngine<WorkerMetaState, WorkerMetaCmd, string>>()

  const engineFor = (workerId: string): SyncEngine<WorkerMetaState, WorkerMetaCmd, string> => {
    let engine = engines.get(workerId)
    if (!engine) {
      engine = createSyncEngine<WorkerMetaState, WorkerMetaCmd, string>({
        lane: 'worker-meta',
        initialState: emptyWorkerMetaState(),
        reducer: reduceWorkerMetaState,
        classifyError: classifyWorkerMetaError,
        coalesceMs: opts?.coalesceMs ?? 0,
        send: (entries, sendOpts) => sendFn(workerId, entries, sendOpts),
      })
      engines.set(workerId, engine)
    }
    return engine
  }

  const applyAuthoritative = (
    workerId: string,
    patch: WorkerMetaAuthoritativePatch,
    ackedClientSeq: bigint,
    applyOpts?: { bootId?: string },
  ): WorkerMetaState => {
    const engine = engineFor(workerId)
    const prev = engine.confirmed()
    let workerName = prev.workerName
    let agentTitles = prev.agentTitles
    let terminalTitles = prev.terminalTitles

    if (patch.workerName !== undefined)
      workerName = patch.workerName

    if (patch.agentTitle !== undefined) {
      if (agentTitles[patch.agentTitle.agentId] !== patch.agentTitle.title) {
        agentTitles = {
          ...agentTitles,
          [patch.agentTitle.agentId]: patch.agentTitle.title,
        }
      }
    }

    if (patch.agentRemoved !== undefined && patch.agentRemoved in agentTitles) {
      const next = { ...agentTitles }
      delete next[patch.agentRemoved]
      agentTitles = next
    }

    if (patch.terminalTitle !== undefined) {
      if (terminalTitles[patch.terminalTitle.terminalId] !== patch.terminalTitle.title) {
        terminalTitles = {
          ...terminalTitles,
          [patch.terminalTitle.terminalId]: patch.terminalTitle.title,
        }
      }
    }

    if (patch.terminalRemoved !== undefined && patch.terminalRemoved in terminalTitles) {
      const next = { ...terminalTitles }
      delete next[patch.terminalRemoved]
      terminalTitles = next
    }

    if (patch.reconcile !== undefined) {
      const { seenAgentIds, seenTerminalIds } = patch.reconcile
      let prunedAgents = false
      for (const id of Object.keys(agentTitles)) {
        if (!seenAgentIds.has(id)) {
          prunedAgents = true
          break
        }
      }
      if (prunedAgents) {
        const next: Record<string, string> = {}
        for (const [id, title] of Object.entries(agentTitles)) {
          if (seenAgentIds.has(id))
            next[id] = title
        }
        agentTitles = next
      }

      let prunedTerminals = false
      for (const id of Object.keys(terminalTitles)) {
        if (!seenTerminalIds.has(id)) {
          prunedTerminals = true
          break
        }
      }
      if (prunedTerminals) {
        const next: Record<string, string> = {}
        for (const [id, title] of Object.entries(terminalTitles)) {
          if (seenTerminalIds.has(id))
            next[id] = title
        }
        terminalTitles = next
      }
    }

    const nextConfirmed: WorkerMetaState = (
      workerName === prev.workerName
      && agentTitles === prev.agentTitles
      && terminalTitles === prev.terminalTitles
    )
      ? prev
      : { workerName, agentTitles, terminalTitles }

    engine.applyAuthoritative(nextConfirmed, Number(ackedClientSeq), applyOpts)
    return engine.speculative()
  }

  const advanceAck = (workerId: string, ackedClientSeq: bigint, applyOpts?: { bootId?: string }): void => {
    const engine = engines.get(workerId)
    if (!engine)
      return
    const seqNum = Number(ackedClientSeq)
    if (applyOpts?.bootId || seqNum > engine.ackedClientSeq())
      engine.applyAuthoritative(engine.confirmed(), seqNum, applyOpts)
  }

  const resetWorker = (workerId: string): void => {
    const engine = engines.get(workerId)
    if (!engine)
      return
    engine.reset(emptyWorkerMetaState())
    engine.dispose()
    engines.delete(workerId)
  }

  const resetAll = (): void => {
    for (const engine of engines.values()) {
      engine.reset(emptyWorkerMetaState())
      engine.dispose()
    }
    engines.clear()
  }

  return {
    engineFor,
    getEngine: (workerId: string) => engines.get(workerId),
    applyAuthoritative,
    advanceAck,
    speculativeWorkerName: (workerId: string): string | undefined => engines.get(workerId)?.speculative().workerName,
    speculativeAgentTitle: (workerId: string, agentId: string): string | undefined => engines.get(workerId)?.speculative().agentTitles[agentId],
    speculativeTerminalTitle: (workerId: string, terminalId: string): string | undefined => engines.get(workerId)?.speculative().terminalTitles[terminalId],
    resetWorker,
    resetAll,
  }
}

export type WorkerMetaSyncRegistry = ReturnType<typeof createWorkerMetaSyncRegistry>

/** Shared per-Worker `worker-meta` `SyncEngine` registry. */
export const workerMetaSync: WorkerMetaSyncRegistry = createWorkerMetaSyncRegistry()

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
  onArtifactHistoryChanged?: (artifactId?: string, meta?: WorkerPrivateEventMeta) => void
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
        const handle = channelManager.stream(channelId, WorkerPrivateService.method.watchWorkerPrivateEvents, {
          clientId: opts.clientId ?? laneClientId('worker-meta'),
        })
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
                      const payload = tabPayloadView(r.payload)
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
                      const artifactId = c.value.artifactId
                      if (artifactId)
                        opts.onArtifactHistoryChanged?.(artifactId, meta)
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
                  }
                  break
                }
              }
              opts.onEventMeta?.(meta)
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
        if (!stopped && openedAt === undefined) {
          try {
            opts.onConnectError?.(err)
          }
          catch (cbErr) {
            log.warn('the connect-error callback threw', { workerId: opts.workerId, err: cbErr })
          }
        }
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
