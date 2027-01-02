import type { NotificationToastContent } from '~/components/common/Toast'
import type { AgentControlRequest } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { NotificationDestination, TabAttentionState, TerminalSignalEvent } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { AgentSettledEventDetail } from '~/lib/agentSettledEvent'
import type { LayoutState } from '~/lib/layout'
import type { WorkerMetaAuthoritativePatch, WorkerMetaState, WorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import type { AccountStoreStore } from '~/stores/accountStore.store'
import type { AgentActivityStore } from '~/stores/agentActivity.store'
import type { createAgentSessionStore } from '~/stores/agentSession.store'
import type { AutomationsStore } from '~/stores/automations.store'
import type { createChatStore } from '~/stores/chat.store'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { createControlStore } from '~/stores/control.store'
import type { DraftCommentsStore } from '~/stores/draftComments.store'
import type { QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { ReviewMarksStore } from '~/stores/reviewMarks.store'
import type { SshHostsStore } from '~/stores/sshHosts.store'
import type { Tab } from '~/stores/tab.types'
import type { ConfirmedAttentionSeq } from '~/stores/tabAttentionAck.store'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabStatusStore } from '~/stores/tabStatus.store'
import type { TabTunnelStore } from '~/stores/tabTunnel.store'
import type { TabView } from '~/stores/tabView'
import type { UsageStore } from '~/stores/usage.store'
import type { WorkerOnlineStore } from '~/stores/workerOnline.store'
import type { WorkerStreamDiagnostic, WorkerStreamStatusStore } from '~/stores/workerStreamStatus.store'
import { batch, createComputed, createEffect, createMemo, createRoot, createSignal, onCleanup, untrack } from 'solid-js'
import { createStore, reconcile } from 'solid-js/store'
import { invalidateArtifactHistory } from '~/components/artifacts/artifactHistory'
import { dismissNotificationToast } from '~/components/common/Toast'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType as TabTypeEnum } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { QuakePanelAction, TabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { clearPerTurnLiveState } from '~/hooks/agentEvents'
import { createTerminalWatchInterest } from '~/hooks/terminalEvents'
import { AGENT_SETTLED_EVENT } from '~/lib/agentSettledEvent'
import { storageAccountUserId } from '~/lib/browserStorage'
import { isKeyPinRejectedError } from '~/lib/channelError'
import { createLogger } from '~/lib/logger'
import { sameKeys } from '~/lib/sameKeys'
import { deliverTabCloseOutcome, pendingTabCloseWorkers } from '~/lib/tabCloseOutcomes'
import { tabPayloadTypeForView } from '~/lib/tabPayload'
import { showUserNotification } from '~/lib/userNotification'
import { onlineWorkerIdSet } from '~/lib/workerLiveness'
import { workerMetaSync } from '~/lib/workerMetaSync'
import { openWorkerPrivateEventStream } from '~/lib/workerPrivateEvents'
import { createWorkerRetryWaits } from '~/lib/workerRetryWaits'
import { accountStore } from '~/stores/accountStore.store'
import { automationsStore, newFailedRunTab } from '~/stores/automations.store'
import { browserProfilesStore } from '~/stores/browserProfiles.store'
import { notificationChannelsStore } from '~/stores/notificationChannels.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { attentionStorageTabKey, attentionTabKindFromProto } from '~/stores/tabAttentionAck.store'
import { tabAttentionKey, tabPayloadMetadata } from '~/stores/tabMetadata.store'
import { usageStore } from '~/stores/usage.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createWorkerStreamStatusStore } from '~/stores/workerStreamStatus.store'

type ControlStoreLike = Pick<ReturnType<typeof createControlStore>, 'reconcileAgentControls'> & Partial<Pick<ReturnType<typeof createControlStore>, 'clearProviderRequests'>>
type ChatStoreLike = ReturnType<typeof createChatStore>
type AgentSessionStoreLike = ReturnType<typeof createAgentSessionStore>

const MAX_RETIRED_TAB_IDS = 2048
/** How long an opening waits for a tab or a workspace that this client does not hold yet. */
const OPENING_LIMIT_MS = 5_000

function settledActivityState(level: { publishedActivityState: AgentActivityState, lastSettleCause: AgentSettleCause }): AgentActivityState {
  if (level.publishedActivityState === AgentActivityState.WAITING_FOR_USER)
    return AgentActivityState.WAITING_FOR_USER
  if (level.publishedActivityState === AgentActivityState.IDLE)
    return AgentActivityState.IDLE
  return level.lastSettleCause === AgentSettleCause.INPUT_REQUIRED
    ? AgentActivityState.WAITING_FOR_USER
    : AgentActivityState.IDLE
}

/**
 * Open one persistent Option 1b `WatchWorkerPrivateEvents` subscription per
 * online Worker — plus any offline/reconnecting Worker that still hosts a
 * placed tab, checkout pin, SSH gateway, or pending tab-close waiter.
 *
 * The Worker sends a full snapshot or a patch against retained levels.
 * `WorkerBootstrapComplete` ends both forms. The Worker then streams
 * live level-triggered state updates (`WorkerStateUpdate`) and ephemeral
 * commands (`WorkerLiveCommand`).
 *
 * ONE STREAM PER WORKER, account-wide. The fan-out is subscriptions, not
 * sockets: `openWorkerPrivateEventStream` multiplexes over the one E2EE
 * channel per Worker (`getOrOpenChannel`).
 *
 * This hook is the authority for `workerOnline`, `workerInfoStore` identity
 * names, Option 1b `tabMetadata` levels (`AgentStateLevel`,
 * `TerminalStateLevel`, `TabAttentionState`, `AgentInputQueueRevisionLevel`),
 * `agentActivityStore`, `controlStore`, `repoGitStore`, `tabStatuses`,
 * `tabTunnels`, `sshHosts`, `automationsStore`, and cross-device notifications.
 */
export interface UseWorkerPrivateStreamsOpts {
  activeTab?: () => Tab | null
  /** All Workers reported by the Hub (`workerSection.workers()`). Every online Worker gets a persistent stream. */
  workers?: () => readonly Worker[]
  pins?: Pick<CheckoutPinsStore, 'workerIds' | 'disconnectWorker' | 'reconnectWorker'>
  state: () => LayoutState | null
  view: TabView
  metadata: TabMetadataStore
  quakeStore: QuakeTerminalStore
  tabStatuses: TabStatusStore
  tabTunnels: TabTunnelStore
  /** Chat store receiving live goal updates and INACTIVE turn cleanup. */
  chatStore?: ChatStoreLike
  /** Agent session store receiving live goal-clear claims and retry/turn cleanup. */
  agentSessionStore?: AgentSessionStoreLike
  /** Client-local online/offline state for each Worker's private stream. */
  workerOnline?: WorkerOnlineStore
  /**
   * Optional shared per-Worker stream status store so earlier consumers (such
   * as `useDelegatedFailOpen` in `AppShell.tsx`) observe the exact same
   * readiness and initial-bootstrap state.
   */
  workerStreamStatus?: WorkerStreamStatusStore
  /** Repo-keyed git store receiving pushed `GitRepoStateLevel` updates and reconnect pin releases. */
  repoGit?: Pick<RepoGitStore, 'applyWorkerGitRepo' | 'releaseBranchPinsForWorker'>
  /** The reviews of the followed checkouts. A bootstrap reads them again, because it replays no signal. */
  reviewMarks?: Pick<ReviewMarksStore, 'refresh'>
  /** Unified workspace draft comments store refreshed on bootstrap and ReviewChanged events. */
  draftComments?: Pick<DraftCommentsStore, 'refresh'>
  /**
   * A side chat of a Worker changed. A bootstrap reports it too, because it replays no signal, and then without a
   * workspace, because any chat of the Worker can differ.
   */
  onSideChatsChanged?: (workerId: string, workspaceId?: string) => void
  /** Published agent activity store updated from `AgentStateLevel.publishedActivityState`. */
  agentActivityStore?: AgentActivityStore
  /** Control request store reconciled from `AgentControlsState`. */
  controlStore?: ControlStoreLike
  /** Optional custom `worker-meta` SyncEngine registry (defaults to shared `workerMetaSync`). */
  metaSync?: WorkerMetaSyncRegistry
  /** Online Workers with `sshHostsEnabled === true` whose SSH hosts this client watches. */
  sshGatewayWorkerIds?: () => ReadonlySet<string>
  /** Multi-gateway SSH hosts store updated from `SshHostsChanged` events. */
  sshHosts?: Pick<SshHostsStore, 'setGatewayHosts' | 'removeGateway'>
  /** Optional Usage store receiving pushed quota/live-activity updates and offline transitions (defaults to shared `usageStore`). */
  usageStore?: Pick<UsageStore, 'applyQuotaState' | 'applyLiveActivity' | 'markWorkerOffline'>
  /** Where the account store of each online Worker stands (defaults to the shared `accountStore`). */
  accountStore?: Pick<AccountStoreStore, 'applyLevel' | 'forgetWorker'>
  /** The Automations of each Worker (defaults to the shared `automationsStore`). */
  automations?: AutomationsStore
  /** Active optimistic settings axes per agent so incoming AgentStateLevel does not overwrite in-flight edits. */
  settingsPendingAxes?: (agentId: string) => ReadonlySet<string>
  /** Triggered on post-bootstrap `AgentStateLevel` when `next.settleSeq > prev.settleSeq`. */
  onAgentSettled?: (agentId: string, cause: AgentSettleCause, numToolUses?: number) => void
  /**
   * Triggered on a level of an Automation with a run that failed or reached its time limit just now. The attention mode of
   * its tab does not matter. The first state of a stream triggers nothing.
   */
  onAutomationRunFailed?: (tabId: string) => void
  /** A successful terminal run with Tell Me. Only live, new attention plays a sound. */
  onTerminalRunFinished?: (tabId: string) => void
  /** Triggered on live `AgentTurnEndEvent` (wired to active-workspace `turnEndRefresh`). */
  onAgentTurnEnd?: (workerId: string, agentId: string) => void
  /** Triggered on live `AgentInputReplyEvent`. */
  onAgentInputReplyChanged?: (workerId: string, agentId: string) => void
  /** Triggered on `AgentInputQueueRevisionLevel`. */
  onAgentInputQueueRevision?: (workerId: string, agentId: string, revision: bigint) => void
  /** Triggered on `AgentCommandsRevisionLevel` (`agentId === ''` for worker-wide invalidation). */
  onAgentCommandsRevision?: (workerId: string, agentId: string, revision: bigint) => void
  /** Optional override hook for `AgentControlsState` snapshots. */
  onAgentControls?: (workerId: string, agentId: string, requests: readonly AgentControlRequest[]) => void
  /** Triggered on live `TerminalSignalEvent` (after the `isQuake` guard). */
  onTerminalSignal?: (workerId: string, evt: TerminalSignalEvent) => void
  /** Triggered when a Worker transitions between offline and online in `workerOnline`. */
  onWorkerOnlineChange?: (workerId: string, online: boolean) => void
  /** Triggered on every accepted `TabAttentionState` update (bootstrap or live). */
  onTabAttention?: (workerId: string, attention: TabAttentionState) => void
  /** Triggered when an agent or terminal tab is removed on the Worker. */
  onTabRemoved?: (workerId: string, tabType: 'agent' | 'terminal', tabId: string) => void
  /** Triggered after `WorkerBootstrapComplete` reconciliation finishes for a Worker. */
  onWorkerBootstrapComplete?: (
    workerId: string,
    workerBootId: string,
    attentionSnapshot: WorkerBootstrapAttentionSnapshot,
  ) => void
  /**
   * Show one tab: switch to its workspace, and activate its tile and the tab,
   * as a click on the tab in the sidebar does.
   */
  revealTab: (tab: Tab) => void
  /** Reveal triggered by an external CLI/control `TabRevealCommand` (recorded with `'external'` cause). */
  onExternalTabReveal?: ((tab: Tab) => void) | undefined
  revealWorkspace: (workspaceId: string) => void
  /**
   * Load an archived workspace, because the Hub sends none to this client. It does nothing for a
   * workspace that is not in the archive.
   */
  loadArchivedWorkspace?: (workspaceId: string) => Promise<void>
  /** The same for the archived workspace that holds a tab. */
  loadArchivedWorkspaceOfTab?: (tabId: string) => Promise<void>
}

export interface WorkerBootstrapAttentionSnapshot {
  openTabKeys: ReadonlySet<string>
  confirmedAttention: ReadonlyMap<string, ConfirmedAttentionSeq>
}

export type { WorkerStreamDiagnostic }

/**
 * The placed tab `tabId` that `workerId` hosts, or undefined when this client
 * does not know it.
 *
 * A notification's source and a reveal give a tab id alone, with no type, so
 * this scans the joined tabs rather than asking `getById` once per type. It
 * runs once per notification or reveal, which a person or a script sends by
 * hand. A tab on ANOTHER worker with the same id is not the one the event
 * means: a FILE tab id is unique only within a user.
 */
function placedTabOnWorker(view: TabView, workerId: string, tabId: string): Tab | undefined {
  return view.all().find(tab => tab.id === tabId && tab.workerId === workerId)
}

interface PrivateStreamEntry {
  reconnectNow: () => void
  close: () => void
  /**
   * Latest `SshHostsChanged` snapshot received on this open stream before
   * `sshGatewayWorkerIds` confirmed this Worker (startup hydration lag or
   * post-reconnect bootstrap arriving before the Hub refreshes worker lists).
   */
  bufferedSshHosts: readonly SshHost[] | undefined
  /**
   * True when this Worker left `sshGatewayWorkerIds` while the stream remained
   * open and has not since re-subscribed (`onSubscribed`). Stale frames are
   * dropped while true, and re-entry reopens the stream for a fresh bootstrap.
   */
  departedWhileOpen: boolean
  /** True from subscribe until `WorkerBootstrapComplete` arrives. */
  bootstrapping: boolean
  /** True only when `onSubscribed` explicitly began a bootstrap replay. */
  inSubscribedBootstrap: boolean
  /** Latest `worker_boot_id` reported by `WorkerBootstrapComplete`. */
  workerBootId: string | undefined
  /** True after a disconnect, connect error, or bootstrap timeout so recovery refreshes cached BuildInfo. */
  needsInfoRefresh: boolean
  /** Consecutive disconnects or connect errors before `WorkerBootstrapComplete`. */
  preBootstrapFailures: number
  lostState: boolean
  seenAgentIds: Set<string>
  seenTerminalIds: Set<string>
  bootstrapAgentTitles: Map<string, string>
  bootstrapTerminalTitles: Map<string, string>
  seenAttentionKeys: Set<string>
  seenAttentionByStorageKey: Map<string, ConfirmedAttentionSeq>
  seenControlAgentIds: Set<string>
  settleSeqByAgent: Map<string, bigint>
}

const log = createLogger('useWorkerPrivateStreams')

const PRE_BOOTSTRAP_DISCONNECT_THRESHOLD = 2

export function useWorkerPrivateStreams(opts: UseWorkerPrivateStreamsOpts) {
  const { isWaiting, setWaiting } = createWorkerRetryWaits()
  const metaSync = opts.metaSync ?? workerMetaSync
  const usage = opts.usageStore ?? usageStore
  const accounts = opts.accountStore ?? accountStore
  const automations = opts.automations ?? automationsStore

  const terminalWatch = createTerminalWatchInterest(opts)
  const privateStreams = new Map<string, PrivateStreamEntry>()
  const controlOwners = new Map<string, string>()
  const lastKnownBootIdByWorker = new Map<string, string>()
  const streamStatusStore = opts.workerStreamStatus ?? createWorkerStreamStatusStore()
  const [persistentDisconnects, setPersistentDisconnects] = createStore<Record<string, boolean | undefined>>({})
  const [reopenVersion, setReopenVersion] = createSignal(0)

  const setWorkerStreamStatus = (workerId: string, next: WorkerStreamDiagnostic | undefined) => {
    streamStatusStore.setStatus(workerId, next)
  }

  const setPersistentDisconnect = (workerId: string, next: boolean | undefined) => {
    if (untrack(() => persistentDisconnects[workerId]) === next)
      return
    setPersistentDisconnects(workerId, next)
  }

  const readWorkerStreamStatus = (workerId: string): WorkerStreamDiagnostic =>
    streamStatusStore.status(workerId)

  const isWorkerStreamPersistentlyDisconnected = (workerId: string): boolean =>
    Boolean(persistentDisconnects[workerId])

  let streamOwner: string | null = null
  let streamGeneration = -1
  let prevGatewayWorkerIds = new Set<string>()
  let prevTabs: LayoutState['tabs'] | undefined
  let prevOwnerTenant: string | undefined
  const retiredTabIds = new Set<string>()
  /** Ends the wait of the newest reveal command or opened notification, over every Worker. */
  let stopOpening: (() => void) | undefined

  /**
   * Open a tab or a workspace that this client holds. `find` returns it. A command can beat the
   * CRDT operation that adds its tab, so the opening waits for a short time. A workspace of the
   * archive arrives only when the client asks for it, so `load` does that, and the time counts
   * from its end. A later opening wins over one that still waits.
   */
  function openOrLoad<T>(isCurrent: () => boolean, find: () => T | undefined, open: (found: T) => void, load: () => Promise<void> | undefined) {
    stopOpening?.()
    const held = find()
    if (held !== undefined) {
      open(held)
      return
    }
    createRoot((dispose) => {
      stopOpening = dispose
      let ended = false
      let limit: ReturnType<typeof setTimeout> | undefined
      onCleanup(() => {
        ended = true
        clearTimeout(limit)
      })
      createEffect(() => {
        if (!isCurrent()) {
          dispose()
          return
        }
        if (find() === undefined)
          return
        // Open it outside of this effect. The shell sets the cause of the history entry only during
        // the call, and Solid delays the effect of the history until this one ends.
        queueMicrotask(() => {
          if (ended)
            return
          dispose()
          const arrived = find()
          if (isCurrent() && arrived !== undefined)
            open(arrived)
        })
      })
      void Promise.resolve(load())
        .catch((err: unknown) => log.warn('Failed to load an archived workspace to open', { err }))
        .then(() => {
          if (!ended)
            limit = setTimeout(dispose, OPENING_LIMIT_MS)
        })
    })
  }

  function publishControls(workerId: string, agentId: string, requests: readonly AgentControlRequest[]) {
    if (opts.onAgentControls)
      opts.onAgentControls(workerId, agentId, requests)
    else
      opts.controlStore?.reconcileAgentControls(agentId, requests)
  }

  function invalidateMembership(workerId: string) {
    const entry = privateStreams.get(workerId)
    if (entry)
      entry.lostState = true
  }

  const markTabRetired = (id: string) => {
    retiredTabIds.delete(id)
    retiredTabIds.add(id)
    while (retiredTabIds.size > MAX_RETIRED_TAB_IDS) {
      const oldest = retiredTabIds.values().next().value
      if (oldest === undefined)
        break
      retiredTabIds.delete(oldest)
    }
  }

  createComputed(() => {
    const state = opts.state()
    const owner = opts.metadata.state.userId
    const ownerTenant = storageAccountUserId(owner)
    if (!state || !owner || state.userId !== ownerTenant) {
      prevTabs = undefined
      prevOwnerTenant = undefined
      retiredTabIds.clear()
      return
    }
    if (prevTabs === state.tabs && prevOwnerTenant === ownerTenant)
      return
    const previous = prevTabs
    prevTabs = state.tabs
    prevOwnerTenant = ownerTenant
    if (!previous)
      return
    for (const [id, record] of Object.entries(previous)) {
      // A subagent outlives its tab, and the same id can return to the layout.
      // Its Worker state must stay current while no tab shows it.
      const placement = state.tabs[id]
      if (!placement && !record.nativeRootAgentId) {
        markTabRetired(id)
        invalidateMembership(record.workerId)
      }
      if (placement && (placement.workerId !== record.workerId || placement.tabType !== record.tabType)) {
        // The destination stream may already have omitted this ID because
        // the previous layout still assigned it to the other Worker.
        invalidateMembership(record.workerId)
        invalidateMembership(placement.workerId)
        opts.tabStatuses.apply(record.workerId, id, undefined)
        if (controlOwners.get(id) === record.workerId) {
          controlOwners.delete(id)
          publishControls(record.workerId, id, [])
        }
      }
    }
    for (const id of retiredTabIds) {
      const restored = state.tabs[id]
      if (restored) {
        retiredTabIds.delete(id)
        invalidateMembership(restored.workerId)
      }
    }
  })

  // Drop the two parts with state that one worker's stream reported: the tab
  // statuses and the tab tunnel sessions. Deliberately excludes `sshHosts` and
  // `repoGit`. Dropping SSH hosts
  // or git entries there would cause sidebar flicker or strip branch labels
  // while a Worker is offline.
  const forgetWorkerState = (workerId: string) => {
    opts.tabStatuses.forgetWorker(workerId)
    opts.tabTunnels.forgetWorker(workerId)
  }

  const markWorkerOnline = (workerId: string, online: boolean) => {
    const changed = opts.workerOnline?.setOnline(workerId, online) ?? false
    if (changed && online)
      opts.repoGit?.releaseBranchPinsForWorker(workerId)
    if (changed)
      opts.onWorkerOnlineChange?.(workerId, online)
  }

  /** Nobody can ask this Worker now, and nothing that it said before is certain any more. */
  const markLevelsOffline = (workerId: string) => {
    usage.markWorkerOffline(workerId)
    accounts.forgetWorker(workerId)
    automations.markOffline(workerId)
  }

  const closeAllStreams = () => {
    for (const [workerId, entry] of privateStreams) {
      entry.close()
      accounts.forgetWorker(workerId)
      automations.markOffline(workerId)
    }
    privateStreams.clear()
    controlOwners.clear()
    terminalWatch.clear()
    lastKnownBootIdByWorker.clear()
    streamStatusStore.reset()
    setPersistentDisconnects(reconcile({}))
    metaSync.resetAll()
    opts.metadata.flushCachedTitles?.()
  }

  const clearTrackedGateways = () => {
    for (const gatewayId of prevGatewayWorkerIds)
      opts.sshHosts?.removeGateway(gatewayId)
    prevGatewayWorkerIds = new Set()
  }

  // Tear down on owner-component dispose (HMR, route teardown). Without
  // this the WebSocket streams outlive the AppShell that created them.
  onCleanup(() => {
    stopOpening?.()
    closeAllStreams()
    clearTrackedGateways()
  })

  const gatewaySnapshot = createMemo<Set<string>>(() => {
    const ids = opts.sshGatewayWorkerIds?.()
    return ids
      ? new Set(ids)
      : new Set()
  }, new Set(), { equals: sameKeys })

  const onlineHubWorkers = createMemo<Set<string>>(() => {
    const list = opts.workers?.()
    return list
      ? new Set(onlineWorkerIdSet(list))
      : new Set()
  }, new Set(), { equals: sameKeys })

  // The list has every Worker of the account, also one that is offline.
  createEffect(() => automations.keepWorkers(new Set((opts.workers?.() ?? []).map(({ id }) => id))))

  // Compared on the Set's members, not on a sorted joined string: the join paid
  // an O(n log n) sort plus a string allocation per tick, and a separator that
  // appears in a worker id would make two different sets compare equal.
  // `sameKeys` reads a Set's members directly.
  //
  // Every online Worker gets a persistent Option 1b stream even with zero tabs
  // so Worker identity renames, git updates, and late-arriving tabs sync live.
  // Offline/reconnecting Workers with placed tabs, pins, gateways, or pending
  // close waiters keep their stream so reconnect and close outcomes still run.
  const pendingCloseWorkers = pendingTabCloseWorkers()
  const workerSnapshot = createMemo<Set<string>>(() => {
    const workers = new Set<string>(onlineHubWorkers())
    for (const id of gatewaySnapshot())
      workers.add(id)
    for (const id of opts.pins?.workerIds() ?? [])
      workers.add(id)
    for (const tab of opts.view.all()) {
      if (!tab.workerId || !tab.tileId)
        continue
      workers.add(tab.workerId)
    }
    for (const workerId of pendingCloseWorkers())
      workers.add(workerId)
    return workers
  }, new Set(), { equals: sameKeys })

  createEffect(() => {
    reopenVersion()
    const workers = workerSnapshot()
    const gateways = gatewaySnapshot()
    const owner = opts.metadata.state.userId
    // The layout state identifies its tenant by the raw Hub user ID, while `owner` is the
    // composed STORAGE account the metadata rows live under. The two must be
    // narrowed to one domain before they can be compared: `owner` stays the
    // account identity for "has the metadata account moved?", `ownerTenant` is
    // the tenant identity for "does the layout state belong to these rows?".
    const ownerTenant = storageAccountUserId(owner)
    const generation = opts.metadata.state.accountGeneration
    const canonicalOwner = opts.state()?.userId
    if (owner !== streamOwner || generation !== streamGeneration || canonicalOwner !== ownerTenant) {
      closeAllStreams()
      clearTrackedGateways()
      streamOwner = owner
      streamGeneration = generation
    }
    if (!owner || canonicalOwner !== ownerTenant)
      return

    // Diff gateway membership BEFORE the `workers.size === 0` early return so
    // the last zero-tab gateway going offline still removes its hosts.
    //
    // A healthy tab stream opened before `sshGatewayWorkerIds` hydrates (or
    // re-subscribed via `onSubscribed`) buffers its bootstrap `SshHostsChanged`
    // and flushes it on hydration without tearing down the stream or wiping
    // tab statuses and tunnels. Only a departed gateway that stayed open without
    // re-subscribing reopens its stream on re-entry.
    const departedGateways: string[] = []
    for (const prevId of prevGatewayWorkerIds) {
      if (!gateways.has(prevId)) {
        departedGateways.push(prevId)
        const existing = privateStreams.get(prevId)
        if (existing) {
          existing.bufferedSshHosts = undefined
          existing.departedWhileOpen = true
        }
      }
    }
    const reenteredGateways: string[] = []
    const hydratedSnapshots: Array<readonly [string, readonly SshHost[]]> = []
    for (const id of gateways) {
      if (prevGatewayWorkerIds.has(id))
        continue
      const existing = privateStreams.get(id)
      if (!existing)
        continue
      if (existing.departedWhileOpen) {
        reenteredGateways.push(id)
      }
      else if (existing.bufferedSshHosts !== undefined) {
        hydratedSnapshots.push([id, existing.bufferedSshHosts])
        existing.bufferedSshHosts = undefined
      }
    }
    prevGatewayWorkerIds = new Set(gateways)
    for (const departedId of departedGateways)
      opts.sshHosts?.removeGateway(departedId)
    for (const [id, hosts] of hydratedSnapshots)
      opts.sshHosts?.setGatewayHosts(id, hosts)

    // No workers at all means no online Worker, tab, or SSH gateway anywhere is
    // active -- logout, or an empty account.
    if (workers.size === 0) {
      closeAllStreams()
      return
    }

    for (const workerId of reenteredGateways) {
      opts.pins?.disconnectWorker(workerId)
      privateStreams.get(workerId)?.close()
      privateStreams.delete(workerId)
    }

    for (const [workerId, entry] of privateStreams.entries()) {
      if (!workers.has(workerId)) {
        entry.close()
        privateStreams.delete(workerId)
        lastKnownBootIdByWorker.delete(workerId)
        setWorkerStreamStatus(workerId, undefined)
        setPersistentDisconnect(workerId, undefined)
        metaSync.resetWorker(workerId)
        markLevelsOffline(workerId)
      }
    }

    for (const workerId of workers) {
      if (privateStreams.has(workerId))
        continue
      let active = true
      const isCurrent = () => active && opts.metadata.state.userId === owner
        && opts.metadata.state.accountGeneration === generation && opts.state()?.userId === ownerTenant
      let subscription: ReturnType<typeof openWorkerPrivateEventStream> | undefined
      const streamEntry: PrivateStreamEntry = {
        reconnectNow: () => {
          if (isCurrent() && (untrack(() => isWaiting(workerId)) || untrack(() => readWorkerStreamStatus(workerId)) === 'stalled'))
            subscription?.reconnectNow()
        },
        close: () => {
          active = false
          terminalWatch.resetWorker(workerId)
          setWaiting(workerId, false)
          subscription?.close()
          // Nothing reports this Worker's statuses or tunnel sessions any more.
          // An account switch closes every stream through this same path.
          forgetWorkerState(workerId)
        },
        bufferedSshHosts: undefined,
        departedWhileOpen: false,
        bootstrapping: true,
        inSubscribedBootstrap: false,
        workerBootId: undefined,
        needsInfoRefresh: false,
        preBootstrapFailures: 0,
        lostState: false,
        seenAgentIds: new Set(),
        seenTerminalIds: new Set(),
        bootstrapAgentTitles: new Map(),
        bootstrapTerminalTitles: new Map(),
        seenAttentionKeys: new Set(),
        seenAttentionByStorageKey: new Map(),
        seenControlAgentIds: new Set(),
        settleSeqByAgent: new Map(),
      }
      // Option 1b Worker-owned state (agents, terminals, tab_attention, and
      // tab payloads) may arrive before Hub layout placement and must never be
      // discarded for absent layout records unless the tab was already seen
      // live and retired. A closed subagent view does not retire its agent. If
      // the layout has a record for `tabId`, require matching type and Worker.
      const acceptsWorkerTabState = (tabId: string, type: TabType) => {
        if (!isCurrent())
          return false
        const record = opts.state()?.tabs[tabId]
        if (!record)
          return !retiredTabIds.has(tabId)
        return record.tabType === type && record.workerId === workerId
      }
      // A status of a tab that this worker hosts, or of one this client does
      // not know yet: a script that opens a tab and sets its status at once can
      // beat the layout delta that adds the tab. Retired tabs and tabs of
      // another worker (or cleared hosting) take none.
      const acceptsStatus = (tabId: string) => {
        if (!isCurrent())
          return false
        const record = opts.state()!.tabs[tabId]
        if (!record)
          return !retiredTabIds.has(tabId)
        return record.workerId === workerId
      }
      const notificationAction = (destination: NotificationDestination | undefined, source: Tab | undefined): NotificationToastContent['destination'] => {
        const target = destination?.target
        if (target?.case === 'workspaceId') {
          return {
            label: 'Open Workspace',
            run: () => {
              if (!isCurrent())
                return
              openOrLoad(
                isCurrent,
                () => opts.state()?.workspaces[target.value],
                () => opts.revealWorkspace(target.value),
                () => opts.loadArchivedWorkspace?.(target.value),
              )
            },
          }
        }
        // An explicit destination wins. Otherwise the Worker identified the sending tab.
        const address = target?.case === 'tab'
          ? target.value
          : source && { tabType: source.type, tabId: source.id }
        if (!address)
          return undefined
        const { tabType, tabId } = address
        const findTab = () => {
          const tab = opts.view.getById(tabType, tabId)
          return tab?.workerId === workerId ? tab : undefined
        }
        const tab = findTab()
        return {
          label: tab ? `Open ${tabDisplayLabel(tab)}` : 'Open Tab',
          run: () => {
            if (!isCurrent())
              return
            openOrLoad(isCurrent, findTab, opts.revealTab, () => opts.loadArchivedWorkspaceOfTab?.(tabId))
          },
        }
      }
      const dispatchControls = (agentId: string, requests: readonly AgentControlRequest[]) => {
        // A stream can stay open for other agents after this one moves.
        // Until placement arrives, only the current owner can clear its list.
        const placement = opts.state()?.tabs[agentId]
        if (placement
          ? placement.workerId !== workerId || placement.tabType !== TabTypeEnum.AGENT
          : controlOwners.has(agentId) && controlOwners.get(agentId) !== workerId) {
          return
        }
        if (requests.length)
          controlOwners.set(agentId, workerId)
        else
          controlOwners.delete(agentId)
        publishControls(workerId, agentId, requests)
      }
      // Register streamEntry and initial status before calling
      // openWorkerPrivateEventStream so a synchronous onFatalExit (when
      // fatalCloseInfo() is already latched) can clean up the entry cleanly.
      privateStreams.set(workerId, streamEntry)
      setWorkerStreamStatus(workerId, 'connecting')
      let identity: Pick<WorkerMetaAuthoritativePatch, 'workerName' | 'workerAppearance'> = {}
      function displayIdentity(spec: WorkerMetaState) {
        const name = spec.pendingWorkerName === undefined ? identity.workerName : undefined
        const appearance = spec.pendingWorkerAppearance === undefined ? identity.workerAppearance : undefined
        if (name || appearance)
          workerInfoStore.applyIdentity(workerId, { ...(name ? { name } : {}), ...appearance })
      }
      const seenPayloads = new Set<string>()
      let fullSnapshot = false
      let stateGeneration = opts.metadata.privateStateGeneration(workerId)
      subscription = openWorkerPrivateEventStream({
        canResume: () => isCurrent() && !streamEntry.lostState
          && stateGeneration === opts.metadata.privateStateGeneration(workerId),
        onSnapshotStart: (resumed) => {
          if (!isCurrent())
            return
          fullSnapshot = !resumed
          if (resumed)
            return
          stateGeneration = opts.metadata.privateStateGeneration(workerId)
          terminalWatch.replacePrivateSnapshot(workerId)
          streamEntry.lostState = false
          seenPayloads.clear()
          streamEntry.seenAgentIds.clear()
          streamEntry.seenTerminalIds.clear()
          streamEntry.seenAttentionKeys.clear()
          streamEntry.seenAttentionByStorageKey.clear()
          opts.tabStatuses.forgetWorker(workerId)
        },
        priorityTabId: () => untrack(() => {
          const tab = opts.activeTab?.()
          return tab?.workerId === workerId ? tab.id : ''
        }),
        onRetryWaitChange: (waiting) => {
          if (isCurrent())
            setWaiting(workerId, waiting)
        },
        workerId,
        onEventMeta: (meta) => {
          if (!isCurrent())
            return
          markWorkerOnline(workerId, true)
          if (!streamEntry.inSubscribedBootstrap)
            metaSync.advanceAck(workerId, meta.ackedClientSeq)
        },
        onBootstrapComplete: (evt, meta) => {
          if (!isCurrent())
            return
          const prevBootId = lastKnownBootIdByWorker.get(workerId)
          const bootChanged = Boolean(evt.workerBootId && prevBootId && prevBootId !== evt.workerBootId)
          if (bootChanged)
            terminalWatch.onWorkerBootChanged(workerId)
          if (evt.workerBootId)
            lastKnownBootIdByWorker.set(workerId, evt.workerBootId)
          streamEntry.workerBootId = evt.workerBootId
          streamEntry.preBootstrapFailures = 0
          if (streamEntry.needsInfoRefresh || bootChanged) {
            streamEntry.needsInfoRefresh = false
            void workerInfoStore.fetchWorkerInfo(workerId, { force: true })
          }

          const spec = metaSync.applyAuthoritative(
            workerId,
            {
              ...identity,
              ...(streamEntry.bootstrapAgentTitles.size > 0
                ? { agentTitles: streamEntry.bootstrapAgentTitles }
                : {}),
              ...(streamEntry.bootstrapTerminalTitles.size > 0
                ? { terminalTitles: streamEntry.bootstrapTerminalTitles }
                : {}),
              reconcile: {
                seenAgentIds: streamEntry.seenAgentIds,
                seenTerminalIds: streamEntry.seenTerminalIds,
              },
            },
            meta.ackedClientSeq,
            evt.workerBootId
              ? { bootId: evt.workerBootId }
              : undefined,
          )
          displayIdentity(spec)
          streamEntry.bootstrapAgentTitles.clear()
          streamEntry.bootstrapTerminalTitles.clear()

          batch(() => {
            setPersistentDisconnect(workerId, false)
            markWorkerOnline(workerId, true)
            automations.completeList(workerId)

            if (fullSnapshot && !evt.payloadsIncomplete)
              opts.metadata.reconcilePayloads(workerId, seenPayloads, opts.state()!.tabs)
            const { removedAgentIds } = opts.metadata.reconcileWorkerSnapshot(
              workerId,
              streamEntry.seenAgentIds,
              streamEntry.seenTerminalIds,
              streamEntry.seenAttentionKeys,
            )
            for (const removedAgentId of removedAgentIds) {
              streamEntry.settleSeqByAgent.delete(removedAgentId)
              opts.agentActivityStore?.forget(removedAgentId)
              dispatchControls(removedAgentId, [])
            }
            for (const [agentId, owner] of controlOwners) {
              if (owner === workerId && !streamEntry.seenControlAgentIds.has(agentId))
                dispatchControls(agentId, [])
            }
          })
          const openTabKeys = new Set<string>()
          for (const agentId of streamEntry.seenAgentIds) {
            openTabKeys.add(attentionStorageTabKey('agent', agentId))
            // Disconnect clears live indicators. The retained metadata still
            // holds the last published level for agents omitted on resume.
            if (!fullSnapshot && opts.agentActivityStore?.publishedStateIfKnown(agentId) === undefined) {
              const activity = opts.metadata.get(agentId)?.publishedActivityState
              if (activity !== undefined)
                opts.agentActivityStore?.seedPublished(agentId, activity)
            }
          }
          for (const terminalId of streamEntry.seenTerminalIds)
            openTabKeys.add(attentionStorageTabKey('terminal', terminalId))
          opts.reviewMarks?.refresh(workerId)
          opts.draftComments?.refresh(workerId)
          opts.onSideChatsChanged?.(workerId)
          opts.onWorkerBootstrapComplete?.(workerId, evt.workerBootId, {
            openTabKeys,
            confirmedAttention: new Map(streamEntry.seenAttentionByStorageKey),
          })
          if (!isCurrent())
            return
          streamEntry.bootstrapping = false
          streamEntry.inSubscribedBootstrap = false
          setWorkerStreamStatus(workerId, 'ready')
          if (import.meta.env.LEAPMUX_TEST_HOOKS)
            window.dispatchEvent(new Event('leapmux:worker-private-reconciled'))
        },
        onWorkerIdentity: (evt, meta) => {
          if (!isCurrent())
            return
          const workerAppearance = evt.icon && evt.color
            ? { icon: evt.icon, color: evt.color }
            : undefined
          identity = {
            ...(evt.name ? { workerName: evt.name } : {}),
            ...(workerAppearance ? { workerAppearance } : {}),
          }
          const spec = streamEntry.inSubscribedBootstrap
            ? metaSync.engineFor(workerId).speculative()
            : metaSync.applyAuthoritative(workerId, identity, meta.ackedClientSeq)
          displayIdentity(spec)
        },
        onAgentState: (level, meta) => {
          if (!acceptsWorkerTabState(level.agentId, TabTypeEnum.AGENT))
            return
          streamEntry.seenAgentIds.add(level.agentId)
          const prevMeta = opts.metadata.get(level.agentId)
          const prevSessionId = prevMeta?.agentSessionId
          const prevStatus = prevMeta?.agentStatus
          if (streamEntry.inSubscribedBootstrap) {
            streamEntry.bootstrapAgentTitles.set(level.agentId, level.title)
          }
          else {
            metaSync.applyAuthoritative(
              workerId,
              {
                agentTitle: { agentId: level.agentId, title: level.title },
              },
              meta.ackedClientSeq,
            )
          }
          const pendingAxes = opts.settingsPendingAxes?.(level.agentId)
          opts.metadata.applyAgentStateLevel(
            workerId,
            level,
            {
              ...(streamEntry.inSubscribedBootstrap
                ? { deferTitlePersist: true }
                : {}),
              ...(pendingAxes && pendingAxes.size > 0
                ? { pendingAxes }
                : {}),
            },
          )
          opts.agentActivityStore?.seedPublished(level.agentId, level.publishedActivityState)

          if (level.goal !== undefined && opts.chatStore) {
            const outcome = opts.chatStore.goal.replace(
              level.agentId,
              level.goal.goal,
              level.goal.supportedActions,
              level.goal.goalUpdatedAt,
            )
            if (!streamEntry.bootstrapping && outcome === 'progress-cleared')
              opts.agentSessionStore?.claimGoalProgressClear(level.agentId, { phase: 'live' })
          }

          if (!streamEntry.bootstrapping) {
            if (
              level.status !== AgentStatus.UNSPECIFIED
              && level.status !== AgentStatus.INACTIVE
              && level.agentSessionId
              && prevSessionId
              && prevSessionId !== level.agentSessionId
            ) {
              opts.agentSessionStore?.clearModelAPIRetry(level.agentId, { phase: 'live' })
            }
            if (level.status === AgentStatus.INACTIVE && prevStatus !== AgentStatus.INACTIVE) {
              opts.controlStore?.clearProviderRequests?.(level.agentId)
              opts.chatStore?.clearLiveCompaction(level.agentId)
              opts.agentSessionStore?.clearModelAPIRetry(level.agentId, { phase: 'live' })
              if (opts.chatStore && opts.agentSessionStore) {
                clearPerTurnLiveState(level.agentId, {
                  chatStore: opts.chatStore,
                  agentSessionStore: opts.agentSessionStore,
                })
              }
            }
          }

          const prevSettleSeq = streamEntry.settleSeqByAgent.get(level.agentId)
          streamEntry.settleSeqByAgent.set(level.agentId, level.settleSeq)
          if (!streamEntry.bootstrapping) {
            const baseline = prevSettleSeq ?? 0n
            if (level.settleSeq > baseline) {
              opts.onAgentSettled?.(level.agentId, level.lastSettleCause, level.lastSettleToolUses)
              if (typeof window !== 'undefined') {
                const detail: AgentSettledEventDetail = {
                  agentId: level.agentId,
                  state: settledActivityState(level),
                  ...(level.lastSettleToolUses === undefined
                    ? {}
                    : { numToolUses: level.lastSettleToolUses }),
                }
                window.dispatchEvent(new CustomEvent(AGENT_SETTLED_EVENT, { detail }))
              }
            }
          }
        },
        onAgentRemoved: (evt, meta) => {
          if (!isCurrent())
            return
          streamEntry.seenAgentIds.delete(evt.agentId)
          streamEntry.seenAttentionKeys.delete(tabAttentionKey(TabTypeEnum.AGENT, evt.agentId))
          streamEntry.seenAttentionByStorageKey.delete(attentionStorageTabKey('agent', evt.agentId))
          streamEntry.settleSeqByAgent.delete(evt.agentId)
          streamEntry.seenControlAgentIds.delete(evt.agentId)
          if (streamEntry.inSubscribedBootstrap)
            streamEntry.bootstrapAgentTitles.delete(evt.agentId)
          else
            metaSync.applyAuthoritative(workerId, { agentRemoved: evt.agentId }, meta.ackedClientSeq)
          opts.metadata.removeAgentState(workerId, evt.agentId)
          opts.onTabRemoved?.(workerId, 'agent', evt.agentId)
          opts.agentActivityStore?.forget(evt.agentId)
          dispatchControls(evt.agentId, [])
        },
        onTerminalState: (level, meta) => {
          if (!isCurrent())
            return
          // A known Quake shell belongs to its Worker. A level can resolve
          // a shell ID only for a panel opening on this Worker and directory.
          if (level.isQuake) {
            const entry = opts.quakeStore.entryForTerminal(level.terminalId)
            const ownsTerminal = entry
              ? entry.workerId === workerId
              : opts.quakeStore.adoptOpeningTerminal(workerId, level.workingDir, level.terminalId)
            if (!ownsTerminal)
              return
          }
          if (!level.isQuake && !acceptsWorkerTabState(level.terminalId, TabTypeEnum.TERMINAL))
            return
          streamEntry.seenTerminalIds.add(level.terminalId)
          if (streamEntry.inSubscribedBootstrap) {
            streamEntry.bootstrapTerminalTitles.set(level.terminalId, level.title)
          }
          else {
            metaSync.applyAuthoritative(
              workerId,
              {
                terminalTitle: { terminalId: level.terminalId, title: level.title },
              },
              meta.ackedClientSeq,
            )
          }
          const deferExitToFullStream = terminalWatch.deferPrivateExit(workerId, level)
          opts.metadata.applyTerminalStateLevel(workerId, level, {
            ...(deferExitToFullStream
              ? { skipStatus: true }
              : {}),
            ...(streamEntry.inSubscribedBootstrap
              ? { deferTitlePersist: true }
              : {}),
          })
          if (!deferExitToFullStream && level.isQuake && level.status === TerminalStatus.EXITED)
            opts.quakeStore.handleShellExit(level.terminalId)
        },
        onTerminalRemoved: (evt, meta) => {
          if (!isCurrent())
            return
          if (evt.isQuake && opts.quakeStore.entryForTerminal(evt.terminalId)?.workerId !== workerId)
            return
          const draining = evt.isQuake && terminalWatch.deferQuakeRemoval(workerId, evt.terminalId, evt.exitedShellId)
          if (!draining)
            terminalWatch.resetTerminal(workerId, evt.terminalId)
          streamEntry.seenTerminalIds.delete(evt.terminalId)
          streamEntry.seenAttentionKeys.delete(tabAttentionKey(TabTypeEnum.TERMINAL, evt.terminalId))
          streamEntry.seenAttentionByStorageKey.delete(attentionStorageTabKey('terminal', evt.terminalId))
          if (streamEntry.inSubscribedBootstrap)
            streamEntry.bootstrapTerminalTitles.delete(evt.terminalId)
          else
            metaSync.applyAuthoritative(workerId, { terminalRemoved: evt.terminalId }, meta.ackedClientSeq)
          // The panel owns the output cursor until its last write drains.
          if (!draining)
            opts.metadata.removeTerminalState(workerId, evt.terminalId)
          opts.onTabRemoved?.(workerId, 'terminal', evt.terminalId)
          if (evt.isQuake && !draining)
            opts.quakeStore.handleShellExit(evt.terminalId)
        },
        onAgentControls: (evt) => {
          if (!acceptsWorkerTabState(evt.agentId, TabTypeEnum.AGENT))
            return
          streamEntry.seenControlAgentIds.add(evt.agentId)
          dispatchControls(evt.agentId, evt.requests)
        },
        onTabAttention: (evt) => {
          if (!evt.tab?.tabId)
            return
          if (!acceptsWorkerTabState(evt.tab.tabId, evt.tab.tabType))
            return
          streamEntry.seenAttentionKeys.add(tabAttentionKey(evt.tab.tabType, evt.tab.tabId))
          const storageKind = attentionTabKindFromProto(evt.tab.tabType)
          if (storageKind) {
            streamEntry.seenAttentionByStorageKey.set(
              attentionStorageTabKey(storageKind, evt.tab.tabId),
              { attentionSeq: evt.attentionSeq, ackSeq: evt.ackSeq },
            )
          }
          if (!streamEntry.bootstrapping && evt.tab.tabType === TabTypeEnum.TERMINAL
            && evt.kind === TabAttentionKind.EXIT && evt.exitCode === 0 && evt.attentionSeq > evt.ackSeq) {
            const tabId = evt.tab.tabId
            const before = untrack(() => opts.metadata.get(tabId))
            if (before?.automationRunStartedAt && evt.attentionSeq > (before.attentionSeq ?? 0n))
              opts.onTerminalRunFinished?.(tabId)
          }
          opts.metadata.applyTabAttentionState(workerId, evt)
          opts.onTabAttention?.(workerId, evt)
        },
        onGitRepo: (evt) => {
          if (!isCurrent())
            return
          opts.repoGit?.applyWorkerGitRepo(workerId, evt.toplevel, evt.status)
        },
        onReviewChanged: (evt) => {
          if (isCurrent()) {
            opts.reviewMarks?.refresh(workerId, evt)
            opts.draftComments?.refresh(workerId, evt)
          }
        },
        onSideChatChanged: (evt) => {
          if (isCurrent())
            opts.onSideChatsChanged?.(workerId, evt.workspaceId)
        },
        onAgentInputQueueRevision: (evt) => {
          if (!acceptsWorkerTabState(evt.agentId, TabTypeEnum.AGENT))
            return
          opts.metadata.applyAgentInputQueueRevision(workerId, evt.agentId, evt.revision)
          opts.onAgentInputQueueRevision?.(workerId, evt.agentId, evt.revision)
        },
        onAgentCommandsRevision: (evt) => {
          if (evt.agentId === '') {
            if (isCurrent())
              opts.onAgentCommandsRevision?.(workerId, '', evt.revision)
            return
          }
          if (!acceptsWorkerTabState(evt.agentId, TabTypeEnum.AGENT))
            return
          opts.onAgentCommandsRevision?.(workerId, evt.agentId, evt.revision)
        },
        onUsageQuota: (evt) => {
          if (isCurrent())
            usage.applyQuotaState(workerId, evt)
        },
        onUsageLiveActivity: (evt) => {
          if (isCurrent())
            usage.applyLiveActivity(workerId, evt)
        },
        onAccountStore: (evt) => {
          if (isCurrent())
            accounts.applyLevel(workerId, evt)
        },
        onAutomation: (evt) => {
          if (!isCurrent())
            return
          const before = untrack(() => automations.find(evt.automationId))
          automations.applyLevel(workerId, evt)
          const tabId = streamEntry.bootstrapping
            ? undefined
            : newFailedRunTab(before?.automation, evt)
          if (tabId !== undefined)
            opts.onAutomationRunFailed?.(tabId)
        },
        onAutomationRemoved: (automationId) => {
          if (isCurrent())
            automations.remove(workerId, automationId)
        },
        onAutomationRunsChanged: (automationId) => {
          if (isCurrent())
            automations.runsChanged(workerId, automationId)
        },
        onBrowserProfilesChanged: () => {
          if (isCurrent())
            void browserProfilesStore.refresh(workerId)
        },
        onNotificationChannelsChanged: () => {
          if (isCurrent())
            void notificationChannelsStore.refreshWorker(workerId)
        },
        onAgentTurnEnd: (evt) => {
          if (!isCurrent())
            return
          opts.onAgentTurnEnd?.(workerId, evt.agentId)
        },
        onAgentInputReplyChanged: (evt) => {
          if (!isCurrent())
            return
          opts.onAgentInputReplyChanged?.(workerId, evt.agentId)
        },
        onTerminalSignal: (evt) => {
          if (!isCurrent())
            return
          if (evt.isQuake && opts.quakeStore.entryForTerminal(evt.terminalId)?.workerId !== workerId)
            return
          opts.onTerminalSignal?.(workerId, evt)
        },
        onTabCloseFinished: (evt) => {
          if (isCurrent())
            deliverTabCloseOutcome(workerId, evt.closeId, evt.outcome)
        },
        onSubscribed: () => {
          if (isCurrent()) {
            streamEntry.bufferedSshHosts = undefined
            streamEntry.departedWhileOpen = false
            streamEntry.bootstrapping = true
            identity = {}
            streamEntry.inSubscribedBootstrap = true
            streamEntry.bootstrapAgentTitles.clear()
            streamEntry.bootstrapTerminalTitles.clear()
            streamEntry.seenControlAgentIds.clear()
            opts.tabTunnels.forgetWorker(workerId)
            automations.beginList(workerId)
            opts.pins?.reconnectWorker(workerId)
            if (untrack(() => readWorkerStreamStatus(workerId)) !== 'stalled')
              setWorkerStreamStatus(workerId, 'connecting')
            markWorkerOnline(workerId, true)
          }
        },
        onBootstrapTimeout: () => {
          if (isCurrent()) {
            streamEntry.needsInfoRefresh = true
            setWorkerStreamStatus(workerId, 'stalled')
          }
        },
        onDisconnected: () => {
          if (isCurrent()) {
            const wasBootstrapping = streamEntry.bootstrapping
            streamEntry.bootstrapping = true
            if (wasBootstrapping) {
              streamEntry.preBootstrapFailures += 1
              if (streamEntry.preBootstrapFailures >= PRE_BOOTSTRAP_DISCONNECT_THRESHOLD)
                setPersistentDisconnect(workerId, true)
            }
            const cur = untrack(() => readWorkerStreamStatus(workerId))
            if (cur !== 'stalled' && cur !== 'key_pin_rejected')
              setWorkerStreamStatus(workerId, 'disconnected')
            opts.pins?.disconnectWorker(workerId)
            markWorkerOnline(workerId, false)
            markLevelsOffline(workerId)
          }
        },
        onConnectError: (err) => {
          if (isCurrent()) {
            if (isKeyPinRejectedError(err)) {
              setWorkerStreamStatus(workerId, 'key_pin_rejected')
            }
            else {
              if (streamEntry.bootstrapping) {
                streamEntry.preBootstrapFailures += 1
                if (streamEntry.preBootstrapFailures >= PRE_BOOTSTRAP_DISCONNECT_THRESHOLD)
                  setPersistentDisconnect(workerId, true)
              }
              if (untrack(() => readWorkerStreamStatus(workerId)) !== 'stalled') {
                setWorkerStreamStatus(workerId, 'disconnected')
              }
            }
            markWorkerOnline(workerId, false)
            markLevelsOffline(workerId)
          }
        },
        onFatalExit: () => {
          if (privateStreams.get(workerId) !== streamEntry)
            return
          active = false
          terminalWatch.resetWorker(workerId)
          streamEntry.preBootstrapFailures = 0
          setPersistentDisconnect(workerId, false)
          setWaiting(workerId, false)
          privateStreams.delete(workerId)
          forgetWorkerState(workerId)
          setWorkerStreamStatus(workerId, 'disconnected')
          markLevelsOffline(workerId)
        },
        onTabTunnelsChanged: (sessions) => {
          // The stream's Worker is the host of each session. The event does
          // not state it.
          if (isCurrent())
            opts.tabTunnels.apply(workerId, sessions)
        },
        onSshHostsChanged: (hosts) => {
          if (!isCurrent())
            return
          if (prevGatewayWorkerIds.has(workerId)) {
            opts.sshHosts?.setGatewayHosts(workerId, hosts)
          }
          else if (!streamEntry.departedWhileOpen) {
            streamEntry.bufferedSshHosts = hosts
          }
        },
        onTabStatusChanged: (evt) => {
          // The status store accepts a clear only from the reporting Worker.
          if (evt.status === undefined) {
            if (isCurrent())
              opts.tabStatuses.apply(workerId, evt.tabId, undefined)
            return
          }
          if (acceptsStatus(evt.tabId))
            opts.tabStatuses.apply(workerId, evt.tabId, evt.status)
        },
        onUserNotification: (evt) => {
          if (!isCurrent())
            return
          // A source that this client does not know yet still shows the
          // notification, without the tab's title.
          const source = evt.sourceTabId
            ? placedTabOnWorker(opts.view, workerId, evt.sourceTabId)
            : undefined
          if (source !== undefined && !opts.view.attentionPolicyFor(source).allowUserNotification)
            return
          showUserNotification({
            workerId,
            id: evt.id,
            title: evt.title,
            body: evt.body,
            destination: notificationAction(evt.destination, source),
            sourceTabTitle: source === undefined
              ? undefined
              : tabDisplayLabel(source),
          })
        },
        onUserNotificationCleared: (id) => {
          if (isCurrent())
            dismissNotificationToast(id)
        },
        onTabRevealCommand: (evt) => {
          if (!isCurrent())
            return
          // A tab this client does not know is not an error: the command
          // reaches every window of the account, and this one may not have
          // received the tab yet.
          openOrLoad(
            isCurrent,
            () => placedTabOnWorker(opts.view, workerId, evt.tabId),
            opts.onExternalTabReveal ?? opts.revealTab,
            () => opts.loadArchivedWorkspaceOfTab?.(evt.tabId),
          )
        },
        onTabPayloadRevoked: (evt) => {
          if (!isCurrent())
            return
          seenPayloads.delete(evt.tabId)
          opts.metadata.revokePayload(workerId, evt.tabId, evt.tabType, opts.state()!.tabs[evt.tabId], streamEntry.inSubscribedBootstrap)
        },
        onQuakePanelCommand: (evt) => {
          if (!isCurrent())
            return
          // The event carries a DIRECTORY, and the stream identifies the worker,
          // so together they are the whole address.
          //
          // A directory this client has no tab in is not an error: the command
          // reaches every frontend of the account, and another one may be on a
          // workspace this one does not display.
          const key = { workerId, workingDir: evt.workingDir }
          // CLOSE is answered BEFORE the tab lookup, because it needs only the
          // key. It is the one of the three that can act on a directory whose
          // tabs this client cannot see, and refusing it there left a panel
          // that covers the whole centre area with no way to dismiss it -- on a
          // phone there is no chord, and the CLI is the only other route.
          if (evt.action === QuakePanelAction.CLOSE) {
            opts.quakeStore.close(key)
            return
          }
          // OPEN and TOGGLE do need one: a cold open is refused in the tab's
          // workspace, and both take a tab for exactly that.
          const tab = opts.view.findTabInWorkingDir(workerId, evt.workingDir)
          if (!tab)
            return
          switch (evt.action) {
            case QuakePanelAction.OPEN:
              void opts.quakeStore.open(tab)
              break
            case QuakePanelAction.TOGGLE:
              opts.quakeStore.toggle(tab)
              break
            default:
              // An action a newer CLI knows and this build does not. Doing
              // nothing is the only honest answer -- guessing between show and
              // hide would be worse than ignoring it.
              break
          }
        },
        onArtifactHistoryChanged: (target) => {
          if (isCurrent())
            invalidateArtifactHistory(workerId, target)
        },
        onTabPayloadRegistered: (evt) => {
          const type = tabPayloadTypeForView(evt.payload)
          if (!acceptsWorkerTabState(evt.tabId, type))
            return
          seenPayloads.add(evt.tabId)
          // Mirror onto the joined tab so file/image/artifact/browser rendering
          // and branch grouping see what arrived on the private-event stream —
          // including when another client opened the tab and `TabPayloadRegistered`
          // arrives ahead of the Hub layout delta. `WatchWorkerPrivateEvents` is
          // the sole payload source since `useTabHydrators` issues no `GetTabPayload`;
          // `onTabPayloadRevoked` reclaims any unpublished payload that is cancelled.
          opts.metadata.patchPayload(evt.tabId, tabPayloadMetadata(evt.payload), {
            source: { workerId, type },
            deferTitlePersist: streamEntry.inSubscribedBootstrap,
          })
        },
      })
    }
  })

  return {
    terminalWatch,
    reconnectNow: (workerId: string) => {
      const entry = privateStreams.get(workerId)
      if (entry) {
        entry.reconnectNow()
        return
      }
      if (untrack(() => workerSnapshot().has(workerId)))
        setReopenVersion(v => v + 1)
    },
    isWaiting,
    workerBootId: (workerId: string) => privateStreams.get(workerId)?.workerBootId,
    workerStreamStatus: readWorkerStreamStatus,
    isWorkerStreamPersistentlyDisconnected,
  }
}
