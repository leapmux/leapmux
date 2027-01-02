import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AccountStoreLevel } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { Automation } from '~/generated/proto/leapmux/v1/automation_pb'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { AgentCommandsRevisionLevel, AgentControlsState, AgentInputQueueRevisionLevel, AgentInputReplyEvent, AgentStateLevel, AgentStateRemoved, AgentTurnEndEvent, GitRepoStateLevel, ReviewChanged, SideChatChanged, TabAttentionState, TerminalSignalEvent, TerminalStateLevel, TerminalStateRemoved, WorkerBootstrapComplete, WorkerIdentityState } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { TabPayloadView } from '~/lib/tabPayload'
import type { TabStatusView } from '~/lib/tabStatus'
import type { UserNotificationContent } from '~/lib/userNotification'
import type { WorkerNotification, WorkerPrivateEventMeta, WorkerTabTunnel } from '~/lib/workerPrivateEvents'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createRoot, createSignal, on } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit, workerPrivate } from '~/api/workerRpc'
import { AccountStoreLevelSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { AgentActivityState, AgentControlRequestSchema, AgentGoalAction, AgentGoalSchema, AgentGoalSnapshotSchema, AgentProvider, AgentStatus, ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { AutomationRunAlertKind, AutomationSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { GitRepoStatusSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCheckoutDiscovery, ResolveCheckoutRootsResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { SshHostConfigSchema, SshHostSchema, SshHostState, SshHostStatusSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { TerminalBellSchema, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import {
  AgentCommandsRevisionLevelSchema,
  AgentControlsStateSchema,
  AgentInputQueueRevisionLevelSchema,
  AgentInputReplyEventSchema,
  AgentStateLevelSchema,
  AgentStateRemovedSchema,
  AgentTurnEndEventSchema,
  ArtifactTabDetailsSchema,
  CheckoutPinState,
  GitRepoStateLevelSchema,
  NotificationDestinationSchema,
  TabAttentionKind as ProtoTabAttentionKind,
  QuakePanelAction,
  ResolveCheckoutPinsResponseSchema,
  TabAttentionStateSchema,
  TerminalSignalEventSchema,
  TerminalStateLevelSchema,
  TerminalStateRemovedSchema,
  WorkerBootstrapCompleteSchema,
  WorkerIdentityStateSchema,
} from '~/generated/proto/leapmux/v1/worker_private_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { TabCloseOutcomeSchema, TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { AGENT_SETTLED_EVENT } from '~/lib/agentSettledEvent'
import { KEY_TAB_TITLES, localStorageGet, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { KeyPinRejectedError } from '~/lib/keyPinStore'
import { getLayoutBridge, setLayoutBridge } from '~/lib/layout'
import { generateId } from '~/lib/sync/id'
import { awaitTabCloseOutcome } from '~/lib/tabCloseOutcomes'
import { createWorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createAutomationsStore } from '~/stores/automations.store'
import { createChatStore } from '~/stores/chat.store'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createControlStore } from '~/stores/control.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createSshHostsStore } from '~/stores/sshHosts.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { useMetadataSweep } from '~/stores/tabMetadata.store'
import { emitRemoveTab } from '~/stores/tabOps'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { createWorkerStreamStatusStore } from '~/stores/workerStreamStatus.store'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge, seedWorkspace, TEST_USER_ID } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestQuakeStore, createTestTabStores } from '~/test-support/tabStores'
import { useWorkerPrivateStreams } from './useWorkerPrivateStreams'

const ZERO_META: WorkerPrivateEventMeta = { rev: 0n, ackedClientSeq: 0n }

interface OpenedStream {
  onRetryWaitChange: (waiting: boolean) => void
  reconnectNow: ReturnType<typeof vi.fn>
  workerId: string
  onEventMeta: (meta: WorkerPrivateEventMeta) => void
  onBootstrapComplete: (evt: WorkerBootstrapComplete, meta?: WorkerPrivateEventMeta) => void
  onWorkerIdentity: (evt: WorkerIdentityState, meta?: WorkerPrivateEventMeta) => void
  onAgentState: (evt: AgentStateLevel, meta?: WorkerPrivateEventMeta) => void
  onAgentRemoved: (evt: AgentStateRemoved, meta?: WorkerPrivateEventMeta) => void
  onTerminalState: (evt: TerminalStateLevel, meta?: WorkerPrivateEventMeta) => void
  onTerminalRemoved: (evt: TerminalStateRemoved, meta?: WorkerPrivateEventMeta) => void
  onAgentControls: (evt: AgentControlsState, meta?: WorkerPrivateEventMeta) => void
  onTabAttention: (evt: TabAttentionState, meta?: WorkerPrivateEventMeta) => void
  onGitRepo: (evt: GitRepoStateLevel, meta?: WorkerPrivateEventMeta) => void
  onReviewChanged: (evt: Pick<ReviewChanged, 'repoRoot' | 'branch'>, meta?: WorkerPrivateEventMeta) => void
  onSideChatChanged: (evt: Pick<SideChatChanged, 'chatId' | 'workspaceId'>, meta?: WorkerPrivateEventMeta) => void
  onAgentInputQueueRevision: (evt: AgentInputQueueRevisionLevel, meta?: WorkerPrivateEventMeta) => void
  onAgentCommandsRevision: (evt: AgentCommandsRevisionLevel, meta?: WorkerPrivateEventMeta) => void
  onAgentTurnEnd: (evt: AgentTurnEndEvent, meta?: WorkerPrivateEventMeta) => void
  onAgentInputReplyChanged: (evt: AgentInputReplyEvent, meta?: WorkerPrivateEventMeta) => void
  onTerminalSignal: (evt: TerminalSignalEvent, meta?: WorkerPrivateEventMeta) => void
  onTabPayloadRegistered: (evt: { tabId: string, payload: TabPayloadView }, meta?: WorkerPrivateEventMeta) => void
  onTabPayloadRevoked: (evt: { tabId: string, tabType: TabType }, meta?: WorkerPrivateEventMeta) => void
  onQuakePanelCommand: (evt: { workingDir: string, action: QuakePanelAction }, meta?: WorkerPrivateEventMeta) => void
  onUserNotification: (evt: WorkerNotification, meta?: WorkerPrivateEventMeta) => void
  onUserNotificationCleared: (id: string, meta?: WorkerPrivateEventMeta) => void
  onTabRevealCommand: (evt: { tabId: string }, meta?: WorkerPrivateEventMeta) => void
  onTabStatusChanged: (evt: { tabId: string, status: TabStatusView | undefined }, meta?: WorkerPrivateEventMeta) => void
  onTabTunnelsChanged: (sessions: WorkerTabTunnel[], meta?: WorkerPrivateEventMeta) => void
  onSshHostsChanged: (hosts: SshHost[], meta?: WorkerPrivateEventMeta) => void
  onAccountStore: (evt: AccountStoreLevel, meta?: WorkerPrivateEventMeta) => void
  onAutomation: (evt: Automation, meta?: WorkerPrivateEventMeta) => void
  onAutomationRemoved: (automationId: string, meta?: WorkerPrivateEventMeta) => void
  onAutomationRunsChanged: (automationId: string, meta?: WorkerPrivateEventMeta) => void
  onTabCloseFinished: (evt: { tabId: string, tabType: TabType, closeId: string, outcome: TabCloseOutcome }, meta?: WorkerPrivateEventMeta) => void
  onSubscribed: (resumed?: boolean) => void
  canResume: () => boolean
  onDisconnected?: (() => void) | undefined
  onConnectError?: ((err: unknown) => void) | undefined
  onBootstrapTimeout?: (() => void) | undefined
  onFatalExit?: (() => void) | undefined
  closed: boolean
}

const opened: OpenedStream[] = []

/**
 * The stream a test drives. The mock push happens during `run()`, and a run
 * that opened nothing must fail loudly here rather than pass silently, so
 * the throw doubles as the type-level guard.
 */
function firstOpened(): OpenedStream {
  const stream = opened[0]
  if (stream === undefined)
    throw new Error('expected a worker private stream to be opened')
  return stream
}

function wrapMeta<T>(fn: unknown): (evt: T, meta?: WorkerPrivateEventMeta) => void {
  const cb = fn as ((evt: T, meta: WorkerPrivateEventMeta) => void) | undefined
  return (evt: T, meta = ZERO_META) => {
    cb?.(evt, meta)
  }
}

const mockOpen = vi.fn((o: Record<string, unknown>) => {
  const rec: OpenedStream = {
    onRetryWaitChange: o.onRetryWaitChange as OpenedStream['onRetryWaitChange'],
    reconnectNow: vi.fn(() => rec.onRetryWaitChange(false)),
    workerId: o.workerId as string,
    onEventMeta: o.onEventMeta as OpenedStream['onEventMeta'],
    onBootstrapComplete: wrapMeta<WorkerBootstrapComplete>(o.onBootstrapComplete),
    onWorkerIdentity: wrapMeta<WorkerIdentityState>(o.onWorkerIdentity),
    onAgentState: wrapMeta<AgentStateLevel>(o.onAgentState),
    onAgentRemoved: wrapMeta<AgentStateRemoved>(o.onAgentRemoved),
    onTerminalState: wrapMeta<TerminalStateLevel>(o.onTerminalState),
    onTerminalRemoved: wrapMeta<TerminalStateRemoved>(o.onTerminalRemoved),
    onAgentControls: wrapMeta<AgentControlsState>(o.onAgentControls),
    onTabAttention: wrapMeta<TabAttentionState>(o.onTabAttention),
    onGitRepo: wrapMeta<GitRepoStateLevel>(o.onGitRepo),
    onReviewChanged: wrapMeta<Pick<ReviewChanged, 'repoRoot' | 'branch'>>(o.onReviewChanged),
    onSideChatChanged: wrapMeta<Pick<SideChatChanged, 'chatId' | 'workspaceId'>>(o.onSideChatChanged),
    onAgentInputQueueRevision: wrapMeta<AgentInputQueueRevisionLevel>(o.onAgentInputQueueRevision),
    onAgentCommandsRevision: wrapMeta<AgentCommandsRevisionLevel>(o.onAgentCommandsRevision),
    onAgentTurnEnd: wrapMeta<AgentTurnEndEvent>(o.onAgentTurnEnd),
    onAgentInputReplyChanged: wrapMeta<AgentInputReplyEvent>(o.onAgentInputReplyChanged),
    onTerminalSignal: wrapMeta<TerminalSignalEvent>(o.onTerminalSignal),
    onTabPayloadRegistered: wrapMeta<{ tabId: string, payload: TabPayloadView }>(o.onTabPayloadRegistered),
    onTabPayloadRevoked: wrapMeta<{ tabId: string, tabType: TabType }>(o.onTabPayloadRevoked),
    onQuakePanelCommand: wrapMeta<{ workingDir: string, action: QuakePanelAction }>(o.onQuakePanelCommand),
    onUserNotification: wrapMeta<WorkerNotification>(o.onUserNotification),
    onUserNotificationCleared: wrapMeta<string>(o.onUserNotificationCleared),
    onTabRevealCommand: wrapMeta<{ tabId: string }>(o.onTabRevealCommand),
    onTabStatusChanged: wrapMeta<{ tabId: string, status: TabStatusView | undefined }>(o.onTabStatusChanged),
    onTabTunnelsChanged: wrapMeta<WorkerTabTunnel[]>(o.onTabTunnelsChanged),
    onSshHostsChanged: wrapMeta<SshHost[]>(o.onSshHostsChanged),
    onAccountStore: wrapMeta<AccountStoreLevel>(o.onAccountStore),
    onAutomation: wrapMeta<Automation>(o.onAutomation),
    onAutomationRemoved: wrapMeta<string>(o.onAutomationRemoved),
    onAutomationRunsChanged: wrapMeta<string>(o.onAutomationRunsChanged),
    onTabCloseFinished: wrapMeta<{ tabId: string, tabType: TabType, closeId: string, outcome: TabCloseOutcome }>(o.onTabCloseFinished),
    canResume: o.canResume as OpenedStream['canResume'],
    onSubscribed: (resumed = false) => {
      ;(o.onSubscribed as () => void)()
      ;(o.onSnapshotStart as (resumed: boolean) => void)(resumed)
    },
    onDisconnected: o.onDisconnected as OpenedStream['onDisconnected'],
    onConnectError: o.onConnectError as OpenedStream['onConnectError'],
    onBootstrapTimeout: o.onBootstrapTimeout as OpenedStream['onBootstrapTimeout'],
    onFatalExit: o.onFatalExit as OpenedStream['onFatalExit'],
    closed: false,
  }
  opened.push(rec)
  return {
    close: () => { rec.closed = true },
    reconnectNow: rec.reconnectNow,
  }
})

vi.mock('~/lib/workerPrivateEvents', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/workerPrivateEvents')>(),
  openWorkerPrivateEventStream: (o: Record<string, unknown>) => mockOpen(o),
}))

// The toast and the desktop notification have their own tests; these assert
// what the stream hands them.
const showUserNotification = vi.hoisted(() => vi.fn())
vi.mock('~/lib/userNotification', () => ({ showUserNotification }))
const dismissNotificationToast = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', async importOriginal => ({
  ...await importOriginal<typeof import('~/components/common/Toast')>(),
  dismissNotificationToast,
}))

beforeEach(() => {
  opened.length = 0
  mockOpen.mockClear()
  showUserNotification.mockClear()
  dismissNotificationToast.mockClear()
})
afterEach(() => setLayoutBridge(null))

const WS = 'ws-active'
// The directory the quake panel commands address. A quake terminal belongs to
// one, so a tab without it addresses no panel at all.
const QUAKE_DIR = '/repo'

const flush = () => new Promise<void>(queueMicrotask)

/**
 * These streams are the only source of tab titles, and they write into
 * `tabMetadata` — one flat map spanning every workspace. Scoping the
 * subscriptions to the ACTIVE workspace therefore left a peer's rename
 * invisible for every workspace off screen, permanently: no other path asks the
 * Worker for a title.
 */
describe('useWorkerPrivateStreams', () => {
  function mount() {
    const harness = installTestLayoutBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    const quakeStore = createTestQuakeStore(stores.view)
    const revealTab = vi.fn<(tab: Tab) => void>()
    const reviewMarks = { refresh: vi.fn() }
    const onSideChatsChanged = vi.fn()
    return {
      harness,
      ...stores,
      quakeStore,
      revealTab,
      reviewMarks,
      onSideChatsChanged,
      run: (pins?: NonNullable<Parameters<typeof useWorkerPrivateStreams>[0]['pins']>) => useWorkerPrivateStreams({
        ...(pins
          ? { pins }
          : {}),
        reviewMarks,
        onSideChatsChanged,
        state: () => getLayoutBridge()?.speculativeState() ?? null,
        view: stores.view,
        metadata: stores.metadata,
        quakeStore,
        tabStatuses: stores.statuses,
        tabTunnels: stores.tunnels,
        revealTab,
        revealWorkspace: () => {},
      }),
    }
  }

  it('keeps where the account store of each machine stands, and only while the machine is online', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const [workers, setWorkers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
          create(WorkerSchema, { id: 'w2', online: true }),
        ])
        const accountStore = createAccountStoreStore()
        useWorkerPrivateStreams({
          workers,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          accountStore,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const [first, second] = opened
        const ready = (position: bigint) => create(AccountStoreLevelSchema, { status: AccountStoreStatus.READY, position })
        first!.onAccountStore(ready(2n))
        second!.onAccountStore(ready(1n))
        expect(accountStore.source()?.workerId).toBe('w1')

        first!.onDisconnected?.()
        expect([...accountStore.levels().keys()]).toEqual(['w2'])
        first!.onAccountStore(ready(2n))
        expect(accountStore.source()?.workerId, 'the machine is back').toBe('w1')

        setWorkers([create(WorkerSchema, { id: 'w2', online: true })])
        await flush()
        expect([...accountStore.levels().keys()]).toEqual(['w2'])
        first!.onAccountStore(ready(9n))
        expect(accountStore.levels().has('w1'), 'a closed stream says nothing any more').toBe(false)

        setWorkers([])
        await flush()
        expect(accountStore.levels().size, 'the last machine went offline').toBe(0)
      }
      finally { dispose() }
    })
  })

  describe('the Automations of each machine', () => {
    const complete = () => create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot' })
    const level = (automationId: string, init: MessageInitShape<typeof AutomationSchema> = {}) => create(AutomationSchema, { automationId, ...init })
    const failed = (runId: string, kind = AutomationRunAlertKind.FAILED) => ({ runAlerts: [{ runId, kind, agentIds: [`agent of ${runId}`] }] })

    async function withStreams(body: (view: {
      setWorkers: (ids: readonly string[]) => void
      automations: ReturnType<typeof createAutomationsStore>
      onAutomationRunFailed: ReturnType<typeof vi.fn>
      onTerminalRunFinished: ReturnType<typeof vi.fn>
      shown: () => string[]
    }) => Promise<void> | void): Promise<void> {
      await createRoot(async (dispose) => {
        try {
          installTestLayoutBridge({ workspaceId: WS })
          const stores = createTestTabStores(WS)
          const of = (ids: readonly string[]) => ids.map(id => create(WorkerSchema, { id, online: true }))
          const [workers, setWorkers] = createSignal(of(['w1', 'w2']))
          const automations = createAutomationsStore()
          const onAutomationRunFailed = vi.fn()
          const onTerminalRunFinished = vi.fn()
          useWorkerPrivateStreams({
            workers,
            state: () => getLayoutBridge()?.speculativeState() ?? null,
            view: stores.view,
            metadata: stores.metadata,
            quakeStore: createTestQuakeStore(stores.view),
            tabStatuses: stores.statuses,
            tabTunnels: stores.tunnels,
            automations,
            onAutomationRunFailed,
            onTerminalRunFinished,
            revealTab: () => {},
            revealWorkspace: () => {},
          })
          await flush()
          await body({
            setWorkers: ids => setWorkers(of(ids)),
            automations,
            onAutomationRunFailed,
            onTerminalRunFinished,
            shown: () => automations.all().map(({ workerId, online, automation }) => `${workerId} ${automation.automationId}${online ? '' : ' (offline)'}`),
          })
        }
        finally { dispose() }
      })
    }

    it('replaces the list of one machine at each new stream, and keeps it while the machine is offline', async () => {
      await withStreams(async ({ setWorkers, shown }) => {
        const [first, second] = opened
        for (const stream of [first!, second!])
          stream.onSubscribed()
        first!.onAutomation(level('a'))
        first!.onAutomation(level('b'))
        second!.onAutomation(level('c'))
        expect(shown(), 'no half list').toEqual([])
        first!.onBootstrapComplete(complete())
        second!.onBootstrapComplete(complete())
        expect(shown()).toEqual(['w1 a', 'w1 b', 'w2 c'])
        first!.onAutomation(level('d'))
        first!.onAutomationRemoved('b')
        expect(shown()).toEqual(['w1 a', 'w1 d', 'w2 c'])

        first!.onDisconnected?.()
        expect(shown()).toEqual(['w1 a (offline)', 'w1 d (offline)', 'w2 c'])
        first!.onSubscribed()
        first!.onAutomation(level('a'))
        first!.onConnectError?.(new Error('the machine went away again'))
        expect(shown(), 'the list did not arrive completely').toEqual(['w1 a (offline)', 'w1 d (offline)', 'w2 c'])
        first!.onSubscribed()
        first!.onAutomation(level('a'))
        first!.onBootstrapComplete(complete())
        expect(shown()).toEqual(['w1 a', 'w2 c'])

        setWorkers(['w1'])
        await flush()
        expect(shown(), 'the user removed the other machine').toEqual(['w1 a'])
      })
    })

    it('passes the signal about the runs on', async () => {
      await withStreams(({ automations }) => {
        const before = automations.runsVersion('w1', 'a')
        opened[0]!.onAutomationRunsChanged('a')
        expect(automations.runsVersion('w1', 'a')).not.toBe(before)
      })
    })

    it('rings once for a live successful terminal run with attention and never for its replay', async () => {
      await withStreams(({ onTerminalRunFinished }) => {
        const stream = opened[0]!
        stream.onSubscribed()
        const exit = (attentionSeq: bigint, exitCode = 0) => stream.onTabAttention(create(TabAttentionStateSchema, {
          tab: { tabId: 'term', tabType: TabType.TERMINAL },
          kind: ProtoTabAttentionKind.EXIT,
          attentionSeq,
          exitCode,
        }))
        stream.onTerminalState(create(TerminalStateLevelSchema, { terminalId: 'term', automationRunStartedAt: '2026-12-28T08:00:00Z' }))
        exit(1n)
        stream.onBootstrapComplete(complete())
        exit(1n)
        exit(2n, 17)
        expect(onTerminalRunFinished).not.toHaveBeenCalled()
        exit(3n)
        exit(3n)
        expect(onTerminalRunFinished).toHaveBeenCalledExactlyOnceWith('term')
      })
    })

    it('tells about a run that failed or reached its limit once, and never about the first state of a stream', async () => {
      await withStreams(({ onAutomationRunFailed }) => {
        const [stream] = opened
        stream!.onSubscribed()
        stream!.onAutomation(level('a', failed('r1')))
        stream!.onBootstrapComplete(complete())
        stream!.onAutomation(level('a', { ...failed('r1'), revision: 2n }))
        expect(onAutomationRunFailed).not.toHaveBeenCalled()
        stream!.onAutomation(level('a', failed('r2', AutomationRunAlertKind.WAITS_FOR_USER)))
        stream!.onAutomation(level('a', failed('r2', AutomationRunAlertKind.BLOCKS)))
        expect(onAutomationRunFailed, 'the tab of the agent tells about a question').not.toHaveBeenCalled()
        stream!.onAutomation(level('a', failed('r2', AutomationRunAlertKind.TIME_LIMIT)))
        expect(onAutomationRunFailed).toHaveBeenCalledExactlyOnceWith('agent of r2')
        stream!.onAutomation(level('a', failed('r3')))
        expect(onAutomationRunFailed).toHaveBeenLastCalledWith('agent of r3')
      })
    })
  })

  it('reports changed side chats after each signal and after each bootstrap', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        const { onSideChatsChanged } = s
        s.run({ workerIds: () => new Set(['w1']), reconnectWorker: vi.fn(), disconnectWorker: vi.fn() })
        await flush()
        const stream = firstOpened()
        stream.onSubscribed()
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(onSideChatsChanged.mock.calls).toEqual([['w1']])
        stream.onSideChatChanged({ chatId: 'chat-1', workspaceId: 'ws-1' })
        expect(onSideChatsChanged.mock.calls).toEqual([['w1'], ['w1', 'ws-1']])
      }
      finally {
        dispose()
      }
    })
  })

  it('reads a review again after each signal, and after each bootstrap, which replays none', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        s.run({ workerIds: () => new Set(['w1']), reconnectWorker: vi.fn(), disconnectWorker: vi.fn() })
        await flush()
        const stream = firstOpened()
        const { refresh } = s.reviewMarks
        stream.onSubscribed()
        expect(refresh).not.toHaveBeenCalled()
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(refresh.mock.calls).toEqual([['w1']])
        const changed = { repoRoot: '/repo', branch: 'feat' }
        stream.onReviewChanged(changed)
        expect(refresh).toHaveBeenLastCalledWith('w1', changed)

        // The app missed what happened while the connection was lost.
        stream.onDisconnected?.()
        stream.onSubscribed()
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(refresh.mock.calls.slice(2)).toEqual([['w1']])
      }
      finally {
        dispose()
      }
    })
  })

  it('revalidates pin-only Workers on reconnect without opening any tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        const reconnectWorker = vi.fn()
        const disconnectWorker = vi.fn()
        const [workerIds, setWorkerIds] = createSignal<ReadonlySet<string>>(new Set(['pinned']))
        s.run({ workerIds, reconnectWorker, disconnectWorker })
        await flush()
        const stream = firstOpened()
        stream.onSubscribed()
        stream.onSubscribed()
        expect(reconnectWorker.mock.calls).toEqual([
          ['pinned'],
          ['pinned'],
        ])
        expect(s.view.all()).toHaveLength(0)
        setWorkerIds(new Set<string>())
        await flush()
        expect(stream.closed).toBe(true)
        stream.onSubscribed()
        stream.onDisconnected?.()
        expect(reconnectWorker).toHaveBeenCalledTimes(2)
        expect(disconnectWorker).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('disables pins during private stream loss even while the Worker remains online', async () => {
    const path = '/checkout'
    const workerId = 'pinned'
    const pinId = generateId()
    const response = create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId, path, state: CheckoutPinState.READY },
      ],
    })
    const reconnect = deferred<typeof response>()
    const resolve = vi.spyOn(workerPrivate, 'resolveCheckoutPins').mockResolvedValue(response)
    const roots = vi.spyOn(workerGit, 'resolveCheckoutRoots').mockResolvedValue(create(ResolveCheckoutRootsResponseSchema, {
      results: [{ workingDir: path, checkoutRoot: path, discovery: GitCheckoutDiscovery.WORKTREE_FOUND }],
    }))
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        s.harness.mutateConfirmed(state => ({
          ...state,
          workspaces: {
            ...state.workspaces,
            [WS]: {
              ...state.workspaces[WS]!,
              pins: [
                { pinId, workerId },
              ],
            },
          },
        }))
        const pins = createCheckoutPinsStore({
          online: () => true,
          visible: () => true,
          repoGit: createRepoGitStore(),
          retryablePinEdits: () => [],
          retryPinEdit: vi.fn(),
        })
        s.run(pins)
        await settle()
        const stream = firstOpened()
        stream.onSubscribed()
        await settle()
        expect(pins.ready(pinId)).toBe(true)

        stream.onDisconnected?.()
        expect(pins.forWorkspace(WS)).toMatchObject([
          {
            pinId,
            workerId,
            path,
            gitToplevel: path,
            state: 'offline',
          },
        ])
        expect(pins.ready(pinId)).toBe(false)
        const calls = resolve.mock.calls.length
        await pins.retryPin(pinId)
        expect(resolve).toHaveBeenCalledTimes(calls)
        pins.inspectPin(WS, pinId)
        expect(pins.inspected()).toBeUndefined()

        resolve.mockReturnValueOnce(reconnect.promise)
        stream.onSubscribed()
        expect(pins.forWorkspace(WS)).toMatchObject([
          {
            pinId,
            workerId,
            path,
            gitToplevel: path,
            state: 'loading',
          },
        ])
        reconnect.resolve(response)
        await settle()
        expect(resolve).toHaveBeenCalledTimes(calls + 1)
        expect(pins.ready(pinId)).toBe(true)
        expect(s.view.all()).toEqual([])
      }
      finally {
        resolve.mockRestore()
        roots.mockRestore()
        dispose()
      }
    })
  })

  it('opens a stream for a worker hosting tabs in a NON-active workspace', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      seedWorkspace(s.harness, 'ws-other', 'other-root')
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'a2',
        tileId: 'other-root',
        position: 'a',
        workerId: 'w2',
      })
      s.run()
      await flush()

      expect(opened.map(o => o.workerId).sort()).toEqual(['w1', 'w2'])
      dispose()
    })
  })

  it('opens a stream when the metadata account is composed around the state\'s raw Hub user id', async () => {
    // The metadata store tracks the STORAGE account -- `hub/user` -- while
    // `UserCrdtState.userId` keeps the raw Hub user id `bootstrap` copies off
    // `UserMaterialized`. The open gate compares the state's id against the
    // metadata account to decide the CRDT state is these rows' account, so it
    // must take the user ID the account identifies: the two values themselves never
    // match, and no stream ever opens.
    setStorageAccountForTests(TEST_USER_ID)
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()

      expect(opened.map(o => o.workerId)).toEqual(['w1'])
      dispose()
    })
  })

  // The close of a Worker's last tab takes the last reason for its stream, but
  // that stream must deliver the outcome of the close.
  it('keeps the stream of a worker that holds a close waiter until the outcome arrives', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: s.harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        const subscriptions = s.run()
        await flush()
        const stream = firstOpened()
        const waiter = awaitTabCloseOutcome('w1')

        emitRemoveTab(TabType.AGENT, 'a1')
        await flush()
        expect(stream.closed, 'the waiter keeps the stream').toBe(false)
        stream.onRetryWaitChange(true)
        subscriptions.reconnectNow('w1')
        expect(stream.reconnectNow).toHaveBeenCalledOnce()
        stream.onRetryWaitChange(true)
        expect(subscriptions.isWaiting('w1')).toBe(true)

        stream.onTabCloseFinished({
          tabId: 'a1',
          tabType: TabType.AGENT,
          closeId: waiter.closeId,
          outcome: create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED }),
        })
        expect((await waiter.outcome)?.teardownState).toBe(TabTeardownState.CONFIRMED)
        await flush()
        expect(stream.closed, 'the stream closes once no waiter needs it').toBe(true)
        expect(subscriptions.isWaiting('w1')).toBe(false)
        stream.onRetryWaitChange(true)
        subscriptions.reconnectNow('w1')
        expect(subscriptions.isWaiting('w1')).toBe(false)
        expect(stream.reconnectNow).toHaveBeenCalledOnce()
      }
      finally {
        dispose()
      }
    })
  })

  it('clears a private stream retry wait on disposal and ignores subsequent callbacks', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      const subscriptions = s.run()
      await flush()
      const stream = firstOpened()
      stream.onRetryWaitChange(true)
      expect(subscriptions.isWaiting('w1')).toBe(true)

      dispose()
      expect(stream.closed).toBe(true)
      expect(subscriptions.isWaiting('w1')).toBe(false)
      stream.onRetryWaitChange(true)
      subscriptions.reconnectNow('w1')
      expect(subscriptions.isWaiting('w1')).toBe(false)
      expect(stream.reconnectNow).not.toHaveBeenCalled()
    })
  })

  it('delivers a rename for an off-screen workspace into metadata', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      seedWorkspace(s.harness, 'ws-other', 'other-root')
      addTestTab({
        type: TabType.AGENT,
        id: 'a2',
        tileId: 'other-root',
        position: 'a',
        workerId: 'w2',
      })
      s.run()
      await flush()

      const stream = opened.find(o => o.workerId === 'w2')
      expect(stream, 'the off-screen workspace must have a stream at all').toBeDefined()
      stream!.onAgentState(create(AgentStateLevelSchema, { agentId: 'a2', title: 'Renamed elsewhere' }))

      expect(s.metadata.get('a2')?.title).toBe('Renamed elsewhere')
      dispose()
    })
  })

  /**
   * ONE stream per worker, whatever the workspace spread. The pair-keyed shape
   * this replaced opened N of them for the same channel and — worse — derived
   * the pair set from tabs that already existed, so a workspace with no tabs
   * yet had no subscription at all.
   */
  it('opens one stream per worker regardless of how many workspaces it hosts tabs in', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      seedWorkspace(s.harness, 'ws-other', 'other-root')
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'a2',
        tileId: s.harness.rootTileId,
        position: 'b',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'a3',
        tileId: 'other-root',
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()

      expect(opened).toHaveLength(1)
      expect(firstOpened().workerId).toBe('w1')
      dispose()
    })
  })

  /**
   * The subscription must not depend on the workspace already holding a tab.
   * A worker that hosts a tab ANYWHERE is subscribed, so the first tab opened
   * in a brand-new (or so-far empty) workspace — by the `leapmux control` CLI,
   * by another session — is delivered on the stream that is already up.
   */
  it('keeps the worker stream up for a workspace that holds no tabs yet', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      // An empty second workspace: nothing in it, so a (workspace, worker) key
      // would have produced no stream for it at all.
      seedWorkspace(s.harness, 'ws-empty', 'empty-root')
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()

      expect(opened).toHaveLength(1)
      const before = opened.length

      // The first tab lands in the empty workspace on the SAME worker. No new
      // stream is needed, and none is opened — the live one already covers it.
      addTestTab({
        type: TabType.FILE,
        id: 'f1',
        tileId: 'empty-root',
        position: 'a',
        workerId: 'w1',
      })
      await flush()

      expect(opened).toHaveLength(before)
      firstOpened().onTabPayloadRegistered({
        tabId: 'f1',
        payload: { kind: 'file', filePath: '/repo/nested/new.ts', workingDir: '/repo' },
      })
      expect(s.metadata.get('f1')?.hydrated, 'the event is a worker answer, so the hydrator has nothing left to ask').toBe(true)
      dispose()
    })
  })

  it('retains unreadable rows until a complete payload snapshot clears only stream metadata', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        addTestTab({ type: TabType.FILE, id: 'f1', tileId: s.harness.rootTileId, position: 'a', workerId: 'w1' })
        s.run()
        await flush()
        const stream = firstOpened()
        stream.onSubscribed()
        for (const tabId of ['f1', 'remote']) {
          stream.onTabPayloadRegistered({ tabId, payload: { kind: 'file', filePath: '/repo/a', workingDir: '/repo' } })
        }
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema))
        s.metadata.patchPayload('draft', { filePath: '/local/draft' })
        s.metadata.patch('f1', { title: 'unrelated', checkoutRoot: '/repo' })
        s.metadata.patchPayload('owned', { filePath: '/one' }, { source: { workerId: 'w1', type: TabType.FILE } })
        s.metadata.patchPayload('owned', { filePath: '/two' }, { source: { workerId: 'w2', type: TabType.FILE } })
        for (const payloadsIncomplete of [true, false]) {
          stream.onSubscribed()
          stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { payloadsIncomplete }))
          expect(s.metadata.get('owned')?.filePath).toBe('/two')
          expect(s.metadata.get('f1')?.title).toBe('unrelated')
          expect(s.metadata.get('f1')?.checkoutRoot).toBe(payloadsIncomplete ? '/repo' : undefined)
          expect(s.metadata.getCachedTitle('f1')).toBe('unrelated')
          expect(s.metadata.get('draft')?.filePath).toBe('/local/draft')
          expect(s.metadata.get('f1')?.filePath).toBe(payloadsIncomplete ? '/repo/a' : undefined)
          expect(s.metadata.get('remote')?.filePath).toBe(payloadsIncomplete ? '/repo/a' : undefined)
        }
      }
      finally {
        dispose()
      }
    })
  })

  it('persists the file titles together after the Worker snapshot and immediately on live changes', async () => {
    setStorageAccountForTests(TEST_USER_ID)
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        addTestTab({ type: TabType.FILE, id: 'f1', tileId: s.harness.rootTileId, position: 'a', workerId: 'w1' })
        s.run()
        await flush()
        const stream = firstOpened()
        stream.onSubscribed()
        const publish = (filePath: string) => stream.onTabPayloadRegistered({
          tabId: 'f1',
          payload: { kind: 'file', filePath, workingDir: '/repo' },
        })
        publish('/repo/new.ts')
        expect(s.metadata.getCachedTitle('f1')).toBe('new.ts')
        expect(localStorageGet(KEY_TAB_TITLES)).toBeUndefined()
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema))
        expect(localStorageGet(KEY_TAB_TITLES)).toEqual({ f1: 'new.ts' })
        publish('/repo/updated.ts')
        expect(localStorageGet(KEY_TAB_TITLES)).toEqual({ f1: 'updated.ts' })
      }
      finally { dispose() }
    })
  })

  /**
   * A tab this client learns about from the stream — a peer opened it, or this
   * client joined afterwards — has to land in the same branch group as it did
   * for the client that opened it. That grouping keys on `workingDir`, so the
   * event's copy is mirrored onto the tab alongside the path; deriving one from
   * the file's own directory would answer for a different repo whenever the
   * file was opened from another checkout.
   */
  it('mirrors an unfilled tab\'s path AND working dir from the stream', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.FILE,
        id: 'f1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()

      firstOpened().onTabPayloadRegistered({
        tabId: 'f1',
        payload: { kind: 'file', filePath: '/repo/nested/new.ts', workingDir: '/repo' },
      })

      expect(s.metadata.get('f1')).toMatchObject({
        filePath: '/repo/nested/new.ts',
        workingDir: '/repo',
      })
      dispose()
    })
  })

  /**
   * The event and the CRDT row that describes it travel different routes --
   * worker->client and worker->hub->client -- so the event can win. Dropping the
   * payload when the row has not landed used to be permanent: a second cache
   * still recorded the path, which is exactly what the FILE hydrator treats as
   * "already answered", so nothing asked again and the tab kept an empty path
   * for the life of the page.
   */
  it('mirrors a path that arrives BEFORE the tab\'s CRDT row', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      // A worker to subscribe to, but no `f-early` row yet.
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()

      firstOpened().onTabPayloadRegistered({
        tabId: 'f-early',
        payload: { kind: 'file', filePath: '/repo/early.ts', workingDir: '/repo' },
      })

      addTestTab({
        type: TabType.FILE,
        id: 'f-early',
        tileId: s.harness.rootTileId,
        position: 'b',
        workerId: 'w1',
      })
      await flush()

      expect(s.metadata.get('f-early'), 'the row must pick up what arrived before it').toMatchObject({
        filePath: '/repo/early.ts',
        workingDir: '/repo',
      })
      dispose()
    })
  })

  /**
   * The local open path seeds `workingDir` from `getCurrentTabContext()`, which
   * is empty until worker hydration lands, and then marks the tab hydrated -- so
   * the worker's echo is the only thing left that can supply it. Riding on
   * `!filePath` meant a tab that got its path locally could never get its dir,
   * and it stayed ungrouped in the sidebar while the worker answered its
   * close/push questions from a directory the client did not know.
   */
  it('fills a missing working dir on a tab that already has its path', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.FILE,
        id: 'f2',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()
      // What `handleFileOpen` writes when the context has not hydrated yet.
      s.metadata.patch('f2', { filePath: '/repo/nested/new.ts', workingDir: '' })

      firstOpened().onTabPayloadRegistered({
        tabId: 'f2',
        payload: { kind: 'file', filePath: '/repo/nested/new.ts', workingDir: '/repo' },
      })

      expect(s.metadata.get('f2')).toMatchObject({
        filePath: '/repo/nested/new.ts',
        workingDir: '/repo',
      })
      dispose()
    })
  })

  /**
   * The worker is the resolver, so its answer REPLACES a local guess rather
   * than deferring to it. The local open path seeds `workingDir` from
   * `getCurrentTabContext()` and marks the tab hydrated, so nothing else will
   * ever revisit it -- a gate that wrote only missing fields could by
   * construction never correct a value that was present but wrong, and that
   * value is what every branch-context operation resolves the tab through.
   */
  it('replaces a local guess with the worker-resolved values', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.FILE,
        id: 'f3',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()
      s.metadata.patch('f3', { filePath: '/guess/a.ts', workingDir: '/guess' })

      firstOpened().onTabPayloadRegistered({
        tabId: 'f3',
        payload: { kind: 'file', filePath: '/repo/a.ts', workingDir: '/repo/wt' },
      })

      expect(s.metadata.get('f3')).toMatchObject({
        filePath: '/repo/a.ts',
        workingDir: '/repo/wt',
      })
      dispose()
    })
  })

  /**
   * Replacing is not the same as clearing. These fields arrive as proto3
   * strings, so "the worker sent nothing" and "the worker sent empty" are the
   * same bytes -- and `mergeDefined` treats a real `''` as a clearing write.
   * An event that carries no working dir must leave the one already there.
   */
  it('does not let an empty event field clear a known value', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.FILE,
        id: 'f4',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()
      s.metadata.patch('f4', { filePath: '/repo/a.ts', workingDir: '/repo' })

      firstOpened().onTabPayloadRegistered({
        tabId: 'f4',
        payload: { kind: 'file', filePath: '', workingDir: '' },
      })

      expect(s.metadata.get('f4')).toMatchObject({
        filePath: '/repo/a.ts',
        workingDir: '/repo',
      })
      dispose()
    })
  })

  // The worker publishes a browser payload again each time its page navigates
  // or the user binds an agent. A second registration of the same tab must
  // update that tab in place, never add a second one.
  it('replaces a browser tab\'s payload in place when the worker registers it again', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.BROWSER,
        id: 'b1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()

      firstOpened().onTabPayloadRegistered({
        tabId: 'b1',
        payload: {
          kind: 'browser',
          workingDir: '/repo',
          url: 'http://localhost:5173/',
          title: '',
          ownerTabId: 'agent-1',
          boundAgentId: 'agent-1',
          networkWorkerId: 'worker-remote',
        },
      })
      firstOpened().onTabPayloadRegistered({
        tabId: 'b1',
        payload: {
          kind: 'browser',
          workingDir: '/repo',
          url: 'http://localhost:5173/settings',
          title: '',
          ownerTabId: 'agent-1',
          boundAgentId: '',
          networkWorkerId: '',
        },
      })

      const browsers = s.view.all().filter(tab => tab.type === TabType.BROWSER)
      expect(browsers.map(tab => tab.id)).toEqual(['b1'])
      expect(s.view.getBrowserTab('b1')).toMatchObject({
        url: 'http://localhost:5173/settings',
        ownerTabId: 'agent-1',
        boundAgentId: '',
        networkWorkerId: '',
        workingDir: '/repo',
      })
      dispose()
    })
  })

  // A browser payload for a tab that the CRDT holds as another kind is not
  // this tab's answer: its kind decides which tab may take it.
  it('ignores a browser payload for a tab of another kind', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.FILE,
        id: 'f9',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()

      firstOpened().onTabPayloadRegistered({
        tabId: 'f9',
        payload: {
          kind: 'browser',
          workingDir: '/repo',
          url: 'http://localhost:5173/',
          title: '',
          ownerTabId: '',
          boundAgentId: '',
          networkWorkerId: '',
        },
      })

      expect(s.metadata.get('f9')?.browserUrl).toBeUndefined()
      dispose()
    })
  })

  it('skips a tab with no worker to subscribe to', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
      })
      s.run()
      await flush()

      expect(opened).toHaveLength(0)
      dispose()
    })
  })

  // The Control CLI's only route into the UI. It stores nothing, so a client
  // that does not run simply never hears it -- which is the right outcome for
  // what is effectively a remote keystroke.
  describe('the quake panel command', () => {
    // The command addresses a DIRECTORY, so the tab needs one: the hook resolves
    // it back to a tab, which is what supplies the workspace a cold open is
    // refused in.
    async function withCommand(fn: (s: ReturnType<typeof mount>) => void) {
      await createRoot(async (dispose) => {
        const s = mount()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: s.harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        s.metadata.patch('a1', { workingDir: QUAKE_DIR })
        s.run()
        await flush()
        fn(s)
        dispose()
      })
    }

    it('opens the panel of the directory it gives', async () => {
      await withCommand((s) => {
        const open = vi.spyOn(s.quakeStore, 'open')
        firstOpened().onQuakePanelCommand({ workingDir: QUAKE_DIR, action: QuakePanelAction.OPEN })
        expect(open).toHaveBeenCalledWith(expect.objectContaining({ id: 'a1' }))
      })
    })

    it('closes the panel of the directory it gives', async () => {
      await withCommand((s) => {
        const close = vi.spyOn(s.quakeStore, 'close')
        firstOpened().onQuakePanelCommand({ workingDir: QUAKE_DIR, action: QuakePanelAction.CLOSE })
        expect(close).toHaveBeenCalledWith({ workerId: 'w1', workingDir: QUAKE_DIR })
      })
    })

    it('toggles the panel of the directory it gives', async () => {
      await withCommand((s) => {
        const toggle = vi.spyOn(s.quakeStore, 'toggle')
        firstOpened().onQuakePanelCommand({ workingDir: QUAKE_DIR, action: QuakePanelAction.TOGGLE })
        expect(toggle).toHaveBeenCalledWith(expect.objectContaining({ id: 'a1' }))
      })
    })

    // The command reaches every frontend of the account, and another one may be
    // looking at a workspace this client is not.
    it('ignores a directory this client has no tab in', async () => {
      await withCommand((s) => {
        const toggle = vi.spyOn(s.quakeStore, 'toggle')
        firstOpened().onQuakePanelCommand({ workingDir: '/somewhere-else', action: QuakePanelAction.TOGGLE })
        expect(toggle).not.toHaveBeenCalled()
      })
    })

    // CLOSE is the one of the three that needs only the KEY, so it must not be
    // refused for want of a tab. It is also the only route to dismissing a
    // panel on a phone, where there is no chord -- and the panel covers the
    // whole centre area, so a refused close strands the user until a reload.
    it('closes the panel of a directory this client has no tab in', async () => {
      await withCommand((s) => {
        const close = vi.spyOn(s.quakeStore, 'close')
        firstOpened().onQuakePanelCommand({ workingDir: '/somewhere-else', action: QuakePanelAction.CLOSE })
        expect(close).toHaveBeenCalledWith({ workerId: 'w1', workingDir: '/somewhere-else' })
      })
    })

    // An action a newer CLI knows and this build does not. Guessing between
    // show and hide would be worse than doing nothing.
    it('ignores an action it does not recognise', async () => {
      await withCommand((s) => {
        const toggle = vi.spyOn(s.quakeStore, 'toggle')
        const open = vi.spyOn(s.quakeStore, 'open')
        const close = vi.spyOn(s.quakeStore, 'close')
        firstOpened().onQuakePanelCommand({ workingDir: QUAKE_DIR, action: QuakePanelAction.UNSPECIFIED })
        expect(toggle).not.toHaveBeenCalled()
        expect(open).not.toHaveBeenCalled()
        expect(close).not.toHaveBeenCalled()
      })
    })
  })

  it('closes every stream when the owner disposes', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      s.run()
      await flush()
      expect(opened).toHaveLength(1)
      dispose()
      expect(firstOpened().closed, 'streams must not outlive the AppShell that opened them').toBe(true)
    })
  })
})

describe('useWorkerPrivateStreams retired tabs', () => {
  it.each(['payload', 'agentState'] as const)('ignores a delayed %s event after canonical retirement', async (kind) => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'sibling', { workerId: 'w1' })
        const tabType = kind === 'payload'
          ? TabType.FILE
          : TabType.AGENT
        publisher.publish(tabType, 'closed-tab', { workerId: 'w1' })
        stores.metadata.patch('closed-tab', { filePath: '/repo/a', title: 'Old', hydrated: true })
        useMetadataSweep(() => getLayoutBridge()?.speculativeState() ?? null, stores.metadata, {
          isBootstrapped: () => true,
        })
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()
        publisher.remove('closed-tab')
        await flush()
        expect(stream.closed).toBe(false)
        expect(stores.metadata.get('closed-tab')).toBeUndefined()
        if (kind === 'payload') {
          stream.onTabPayloadRegistered({
            tabId: 'closed-tab',
            payload: { kind: 'file', filePath: '/repo/a', workingDir: '/repo' },
          })
        }
        else {
          stream.onAgentState(create(AgentStateLevelSchema, { agentId: 'closed-tab', title: 'Late rename' }))
        }
        expect(stores.metadata.get('closed-tab')).toBeUndefined()
      }
      finally { dispose() }
    })
  })
})

// A subagent has no process of its own, and its tab id is its agent id. Closing
// the tab closes only the view, so the same id can return to the layout, from
// this client, another client, or the CLI. The Worker sends the state of an
// agent when it changes, not when a tab shows it, so a finished subagent sends
// nothing when its view returns.
describe('useWorkerPrivateStreams subagent views', () => {
  function mountSubagent() {
    const harness = installTestLayoutBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    const publisher = createCanonicalTabPublisher(harness)
    const publishView = () => publisher.publish(TabType.AGENT, 'child', { workerId: 'w1', nativeRootAgentId: 'root' })
    publisher.publish(TabType.AGENT, 'root', { workerId: 'w1' })
    publishView()
    useMetadataSweep(() => getLayoutBridge()?.speculativeState() ?? null, stores.metadata, {
      isBootstrapped: () => true,
      // As the shell wires it.
      onRetire: (_retired, ended) => stores.statuses.dropTabs(ended),
    })
    useWorkerPrivateStreams({
      state: () => getLayoutBridge()?.speculativeState() ?? null,
      view: stores.view,
      metadata: stores.metadata,
      quakeStore: createTestQuakeStore(stores.view),
      tabStatuses: stores.statuses,
      tabTunnels: stores.tunnels,
      revealTab: () => {},
      revealWorkspace: () => {},
    })
    const label = () => {
      const tab = stores.view.getAgentTab('child')
      return tab && tabDisplayLabel(tab)
    }
    return {
      ...stores,
      publisher,
      publishView,
      label,
    }
  }

  const childState = (title: string) => create(AgentStateLevelSchema, {
    agentId: 'child',
    parentAgentId: 'root',
    rootAgentId: 'root',
    title,
  })

  it('keeps the title when the view closes and returns', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSubagent()
        await flush()
        firstOpened().onAgentState(childState('Review the parser'))
        expect(s.label()).toBe('Review the parser')

        s.publisher.remove('child')
        await flush()
        expect(s.label()).toBeUndefined()

        s.publishView()
        await flush()
        expect(s.label()).toBe('Review the parser')
      }
      finally { dispose() }
    })
  })

  it('applies a title that arrives while the view is closed', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSubagent()
        await flush()
        firstOpened().onAgentState(childState('Review the parser'))
        s.publisher.remove('child')
        await flush()

        firstOpened().onAgentState(childState('Review the lexer'))
        s.publishView()
        await flush()
        expect(s.label()).toBe('Review the lexer')
      }
      finally { dispose() }
    })
  })

  it('reads the title from a reconnect that lands while the view is closed', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSubagent()
        await flush()
        s.publisher.remove('child')
        await flush()

        const stream = firstOpened()
        stream.onSubscribed()
        stream.onAgentState(childState('Review the parser'))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot' }))
        s.publishView()
        await flush()
        expect(s.label()).toBe('Review the parser')
      }
      finally { dispose() }
    })
  })

  const status = (text: string): TabStatusView => ({ text, progressPercent: undefined, tone: 'neutral' })

  it('keeps the status when the view closes and returns, and follows a change in between', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSubagent()
        await flush()
        const stream = firstOpened()
        stream.onAgentState(childState('Review the parser'))
        stream.onTabStatusChanged({
          tabId: 'child',
          status: status('Reading'),
        })

        s.publisher.remove('child')
        await flush()
        s.publishView()
        await flush()
        expect(s.view.getAgentTab('child')?.tabStatus?.text).toBe('Reading')

        s.publisher.remove('child')
        await flush()
        stream.onTabStatusChanged({
          tabId: 'child',
          status: status('Writing'),
        })
        s.publishView()
        await flush()
        expect(s.view.getAgentTab('child')?.tabStatus?.text).toBe('Writing')

        s.publisher.remove('child')
        await flush()
        stream.onTabStatusChanged({ tabId: 'child', status: undefined })
        s.publishView()
        await flush()
        expect(s.view.getAgentTab('child')?.tabStatus).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('drops the status of an ordinary agent with its tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSubagent()
        await flush()
        const stream = firstOpened()
        stream.onAgentState(create(AgentStateLevelSchema, { agentId: 'root', title: 'Root' }))
        stream.onTabStatusChanged({
          tabId: 'root',
          status: status('Reading'),
        })
        expect(s.statuses.get('root')?.text).toBe('Reading')

        s.publisher.remove('root')
        await flush()
        expect(s.statuses.get('root')).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it.each(['removal', 'reconnect'] as const)('drops the state of a closed view when a %s ends the agent', async (kind) => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSubagent()
        await flush()
        const stream = firstOpened()
        stream.onAgentState(childState('Review the parser'))
        s.publisher.remove('child')
        await flush()
        expect(s.metadata.get('child')?.title).toBe('Review the parser')

        if (kind === 'removal') {
          stream.onAgentRemoved(create(AgentStateRemovedSchema, { agentId: 'child' }))
        }
        else {
          stream.onSubscribed()
          stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot' }))
        }
        expect(s.metadata.get('child')).toBeUndefined()
        expect(s.metadata.getCachedTitle('child')).toBeUndefined()
      }
      finally { dispose() }
    })
  })
})

// No view is mounted here, so nothing but the private stream can title a tab.
// This is the state of a tab that this client never showed: another client, the
// CLI, or an undo that reopened several tabs opened it.
describe('useWorkerPrivateStreams titles of tabs that no view has shown', () => {
  const address = (revisionId: string) => create(ArtifactAddressSchema, {
    ref: { artifactId: 'artifact', revisionId },
    source: {
      reference: { case: 'tabId', value: 'tab' },
    },
  })
  const artifact = (revisionId: string, title: string, ordinal: bigint): TabPayloadView => ({
    kind: 'artifact',
    workingDir: '',
    address: address(revisionId),
    details: create(ArtifactTabDetailsSchema, { title, ordinal, originAgentId: 'author' }),
  })

  async function withTab(type: TabType, run: (s: {
    stream: OpenedStream
    metadata: ReturnType<typeof createTestTabStores>['metadata']
    label: () => string | undefined
  }) => void) {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(type, 'tab', { workerId: 'w1' })
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        run({
          stream: firstOpened(),
          metadata: stores.metadata,
          label: () => {
            const tab = stores.view.getById(type, 'tab')
            return tab && tabDisplayLabel(tab)
          },
        })
      }
      finally { dispose() }
    })
  }

  it.each<{ kind: string, type: TabType, generic: string, want: string, send: (stream: OpenedStream) => void }>([
    {
      kind: 'agent',
      type: TabType.AGENT,
      generic: 'Agent',
      want: 'Fix the parser',
      send: s => s.onAgentState(create(AgentStateLevelSchema, { agentId: 'tab', title: 'Fix the parser' })),
    },
    {
      kind: 'terminal',
      type: TabType.TERMINAL,
      generic: 'Terminal',
      want: 'Build shell',
      send: s => s.onTerminalState(create(TerminalStateLevelSchema, { terminalId: 'tab', title: 'Build shell' })),
    },
    {
      kind: 'file',
      type: TabType.FILE,
      generic: 'File',
      want: 'main.go',
      send: s => s.onTabPayloadRegistered({
        tabId: 'tab',
        payload: { kind: 'file', workingDir: '/repo', filePath: '/repo/main.go' },
      }),
    },
    {
      kind: 'image',
      type: TabType.IMAGE,
      generic: 'Image',
      want: 'Screenshot',
      send: s => s.onTabPayloadRegistered({
        tabId: 'tab',
        payload: {
          kind: 'image',
          workingDir: '',
          agentId: 'author',
          seq: 1n,
          imageIndex: 0,
          title: 'Screenshot',
        },
      }),
    },
    {
      kind: 'browser',
      type: TabType.BROWSER,
      generic: 'Browser',
      want: 'Dashboard',
      send: s => s.onTabPayloadRegistered({
        tabId: 'tab',
        payload: {
          kind: 'browser',
          workingDir: '',
          url: 'http://localhost:5173/',
          title: 'Dashboard',
          ownerTabId: '',
          boundAgentId: '',
          networkWorkerId: '',
        },
      }),
    },
    {
      kind: 'artifact',
      type: TabType.ARTIFACT,
      generic: 'Artifact',
      want: 'Rollout plan',
      send: s => s.onTabPayloadRegistered({
        tabId: 'tab',
        payload: artifact('r1', 'Rollout plan', 1n),
      }),
    },
  ])('titles $kind tabs from the private stream alone', async ({ type, generic, want, send }) => {
    await withTab(type, ({ stream, label }) => {
      expect(label()).toBe(generic)
      send(stream)
      expect(label()).toBe(want)
    })
  })

  it('follows a version switch that another client made', async () => {
    await withTab(TabType.ARTIFACT, ({ stream, metadata, label }) => {
      stream.onTabPayloadRegistered({
        tabId: 'tab',
        payload: artifact('r1', 'Draft', 1n),
      })
      expect(metadata.get('tab')).toMatchObject({ artifactRevisionOrdinal: 1n, artifactOriginAgentId: 'author' })

      stream.onTabPayloadRegistered({
        tabId: 'tab',
        payload: artifact('r2', 'Final', 2n),
      })
      expect(label()).toBe('Final')
      expect(metadata.get('tab')).toMatchObject({ artifactRevisionOrdinal: 2n, artifactOriginAgentId: 'author' })
      expect(metadata.getCachedTitle('tab')).toBe('Final')
    })
  })
})

describe('useWorkerPrivateStreams cleared Worker register', () => {
  it.each(['payload', 'agentState'] as const)('ignores an old Worker %s event after hosting is explicitly cleared', async (kind) => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'sibling', { workerId: 'w1' })
        const tabType = kind === 'payload'
          ? TabType.FILE
          : TabType.AGENT
        publisher.publish(tabType, 'unhosted', { workerId: 'w1' })
        stores.metadata.patch('unhosted', { title: 'Current title', filePath: '/current' })
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()
        harness.mutateConfirmed(state => ({
          ...state,
          tabs: {
            ...state.tabs,
            unhosted: {
              ...state.tabs.unhosted!,
              workerId: '',
            },
          },
        }))
        await flush()
        expect(harness.speculativeState.tabs.unhosted?.workerId).toBe('')
        expect(stream.closed).toBe(false)
        const patch = vi.spyOn(stores.metadata, 'patch')
        if (kind === 'payload') {
          stream.onTabPayloadRegistered({
            tabId: 'unhosted',
            payload: { kind: 'file', filePath: '/obsolete', workingDir: '/repo' },
          })
        }
        else {
          stream.onAgentState(create(AgentStateLevelSchema, { agentId: 'unhosted', title: 'Obsolete title' }))
        }
        expect(patch).not.toHaveBeenCalled()
        expect(stores.metadata.get('unhosted')).toMatchObject({ title: 'Current title', filePath: '/current' })
      }
      finally { dispose() }
    })
  })
})

describe('useWorkerPrivateStreams creation ownership', () => {
  it('retains Option 1b payload and agent state arriving before Hub layout placement', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'sibling', { workerId: 'w1' })
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        firstOpened().onTabPayloadRegistered({
          tabId: 'peer-early-file',
          payload: { kind: 'file', filePath: '/private', workingDir: '/repo' },
        })
        expect(stores.metadata.get('peer-early-file')).toMatchObject({
          filePath: '/private',
          workingDir: '/repo',
          hydrated: true,
        })

        // Option 1b Worker-owned AgentStateLevel arriving before Hub layout placement is retained.
        firstOpened().onAgentState(create(AgentStateLevelSchema, { agentId: 'early-agent', title: 'Arrived Early' }))
        expect(stores.metadata.get('early-agent')?.title).toBe('Arrived Early')
        expect(stores.metadata.get('early-agent')?.title).toBe('Arrived Early')
      }
      finally { dispose() }
    })
  })

  it('ignores callbacks retained after stream disposal', async () => {
    await createRoot(async (dispose) => {
      const harness = installTestLayoutBridge({ workspaceId: WS })
      const stores = createTestTabStores(WS)
      createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'a1', { workerId: 'w1' })
      createCanonicalTabPublisher(harness).publish(TabType.FILE, 'file', { workerId: 'w1' })
      stores.metadata.patch('a1', { title: 'Current' })
      stores.metadata.patch('file', { title: 'Current', filePath: '/current' })
      useWorkerPrivateStreams({
        state: () => getLayoutBridge()?.speculativeState() ?? null,
        view: stores.view,
        metadata: stores.metadata,
        quakeStore: createTestQuakeStore(stores.view),
        tabStatuses: stores.statuses,
        tabTunnels: stores.tunnels,
        revealTab: () => {},
        revealWorkspace: () => {},
      })
      await flush()
      const stream = firstOpened()
      dispose()
      stream.onAgentState(create(AgentStateLevelSchema, { agentId: 'a1', title: 'Late title' }))
      stream.onTabPayloadRegistered({
        tabId: 'file',
        payload: { kind: 'file', filePath: '/late', workingDir: '/repo' },
      })
      expect(stores.metadata.get('a1')).toMatchObject({ title: 'Current' })
      expect(stores.metadata.get('file')).toMatchObject({ title: 'Current', filePath: '/current' })
    })
  })

  it('reclaims a revoked unpublished payload while preserving every canonical live tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.FILE, 'live', { workerId: 'w1' })
        publisher.publish(TabType.FILE, 'reassigned', { workerId: 'w2' })
        for (const id of ['unpublished', 'live', 'reassigned'])
          stores.metadata.patch(id, { filePath: '/private', hydrated: true })
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = opened.find(stream => stream.workerId === 'w1')!
        stream.onTabPayloadRegistered({ tabId: 'unpublished', payload: { kind: 'file', workingDir: '/', filePath: '/private' } })
        for (const id of ['unpublished', 'live', 'reassigned'])
          stream.onTabPayloadRevoked({ tabId: id, tabType: TabType.FILE })
        expect(stores.metadata.get('unpublished')).toBeUndefined()
        expect(stores.metadata.get('live')).toMatchObject({ filePath: '/private' })
        expect(stores.metadata.get('reassigned')).toMatchObject({ filePath: '/private' })
      }
      finally { dispose() }
    })
  })
})

describe('useWorkerPrivateStreams account generation', () => {
  it('reopens the same Worker stream and rejects prior callbacks after switching away and back', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'agent', { workerId: 'w1' })
        const subscriptions = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const original = firstOpened()
        let previous = original
        for (const account of ['account-b', TEST_USER_ID]) {
          const replacement = installTestLayoutBridge({ userId: account, workspaceId: WS })
          createCanonicalTabPublisher(replacement).publish(TabType.AGENT, 'agent', { workerId: 'w1' })
          setStorageAccountForTests(account)
          await flush()
          const current = opened.at(-1)!
          expect(previous.closed).toBe(true)
          expect(current).not.toBe(previous)
          previous.onRetryWaitChange(true)
          expect(subscriptions.isWaiting('w1')).toBe(false)
          current.onRetryWaitChange(true)
          previous.onRetryWaitChange(false)
          subscriptions.reconnectNow('w1')
          expect(current.reconnectNow).toHaveBeenCalledOnce()
          previous = current
          current.onAgentState(create(AgentStateLevelSchema, { agentId: 'agent', title: account }))
          original.onAgentState(create(AgentStateLevelSchema, { agentId: 'agent', title: 'Obsolete' }))
          original.onTabPayloadRevoked({ tabId: 'agent', tabType: TabType.FILE })
          expect(stores.metadata.get('agent')?.title).toBe(account)
        }
        expect(opened.filter(stream => !stream.closed)).toHaveLength(1)
      }
      finally {
        dispose()
        setStorageAccountForTests(TEST_USER_ID)
      }
    })
  })

  // The replaced stream and its replacement address the same worker, so a
  // late subscribe or clear from the old one would reach the new one's
  // statuses through the shared worker id.
  it('keeps the statuses of the new stream from the callbacks of the stream it replaced', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'a1', { workerId: 'w1' })
        const revealTab = vi.fn<(tab: Tab) => void>()
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab,
          revealWorkspace: () => {},
        })
        await flush()
        const original = firstOpened()

        const replacement = installTestLayoutBridge({ userId: 'account-b', workspaceId: WS })
        createCanonicalTabPublisher(replacement).publish(TabType.AGENT, 'a1', { workerId: 'w1' })
        setStorageAccountForTests('account-b')
        await flush()
        const current = opened.at(-1)!
        expect(original.closed).toBe(true)
        expect(current).not.toBe(original)
        expect(current.workerId).toBe('w1')

        const running: TabStatusView = { text: 'Running the tests', progressPercent: 40, tone: 'warning' }
        current.onSubscribed()
        current.onTabStatusChanged({ tabId: 'a1', status: running })
        expect(stores.statuses.get('a1')).toEqual(running)

        original.onSubscribed()
        original.onTabStatusChanged({ tabId: 'a1', status: undefined })
        original.onTabStatusChanged({
          tabId: 'a1',
          status: { text: 'Obsolete', progressPercent: undefined, tone: 'error' },
        })
        original.onUserNotification({
          id: 'notice',
          title: 'Obsolete',
          body: '',
          sourceTabId: 'a1',
          destination: undefined,
        })
        original.onTabRevealCommand({ tabId: 'a1' })
        expect(stores.statuses.get('a1')).toEqual(running)
        expect(showUserNotification).not.toHaveBeenCalled()
        expect(revealTab).not.toHaveBeenCalled()
      }
      finally {
        dispose()
        setStorageAccountForTests(TEST_USER_ID)
      }
    })
  })

  // A list of the account that the user left states that account's tunnels.
  it('ignores a tab tunnel list after the account changed', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'a1', { workerId: 'w1' })
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const original = firstOpened()

        const replacement = installTestLayoutBridge({ userId: 'account-b', workspaceId: WS })
        createCanonicalTabPublisher(replacement).publish(TabType.AGENT, 'a1', { workerId: 'w1' })
        setStorageAccountForTests('account-b')
        await flush()
        expect(original.closed).toBe(true)

        original.onTabTunnelsChanged([
          {
            sessionId: 's1',
            tabId: 'a1',
            tabType: TabType.AGENT,
            targetWorkerId: 'w1',
            targetAddr: '10.0.0.5',
            targetPort: 5432,
          },
        ])
        expect(stores.tunnels.sessionsForTarget('w1')).toEqual([])

        // The stream of the new account still applies its own list.
        opened.at(-1)!.onTabTunnelsChanged([
          {
            sessionId: 's2',
            tabId: 'a1',
            tabType: TabType.AGENT,
            targetWorkerId: 'w1',
            targetAddr: '10.0.0.5',
            targetPort: 5432,
          },
        ])
        expect(stores.tunnels.sessionsForTarget('w1').map(t => t.sessionId)).toEqual(['s2'])
      }
      finally {
        dispose()
        setStorageAccountForTests(TEST_USER_ID)
      }
    })
  })
})

describe('useWorkerPrivateStreams commands and statuses', () => {
  const running: TabStatusView = { text: 'Running the tests', progressPercent: 40, tone: 'warning' }

  /** Mount with an agent tab a1 on w1 and an agent tab a2 on w2. */
  function mountTwoWorkers(
    opts?: ReturnType<typeof createAgentActivityStore>
      | Pick<Parameters<typeof useWorkerPrivateStreams>[0], 'loadArchivedWorkspace' | 'loadArchivedWorkspaceOfTab'>,
  ) {
    const isActivity = opts !== undefined && 'publishedState' in opts
    const agentActivityStore = isActivity ? opts : createAgentActivityStore()
    const archive = isActivity || !opts ? {} : opts
    const harness = installTestLayoutBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    const publisher = createCanonicalTabPublisher(harness)
    publisher.publish(TabType.AGENT, 'a1', { workerId: 'w1' })
    publisher.publish(TabType.AGENT, 'a2', { workerId: 'w2' })
    stores.metadata.patch('a1', { title: 'Builder' })
    const revealTab = vi.fn<(tab: Tab) => void>()
    const controls = createControlStore()
    const revealWorkspace = vi.fn<(workspaceId: string) => void>()
    useWorkerPrivateStreams({
      agentActivityStore,
      controlStore: controls,
      state: () => getLayoutBridge()?.speculativeState() ?? null,
      view: stores.view,
      metadata: stores.metadata,
      quakeStore: createTestQuakeStore(stores.view),
      tabStatuses: stores.statuses,
      tabTunnels: stores.tunnels,
      revealTab,
      revealWorkspace,
      ...archive,
    })
    const streamOf = (workerId: string) => {
      const stream = opened.find(o => o.workerId === workerId && !o.closed)
      if (!stream)
        throw new Error(`expected an open stream for ${workerId}`)
      return stream
    }
    return {
      harness,
      controls,
      stores,
      publisher,
      revealTab,
      revealWorkspace,
      streamOf,
    }
  }

  it.each(['replace', 'clear', 'remove', 'reconcile'])('ignores an old Worker attempting to %s reassigned controls', async (action) => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        const old = s.streamOf('w1')
        s.publisher.publish(TabType.AGENT, 'keep-w1', { workerId: 'w1' })
        const current = s.streamOf('w2')
        const controls = (requestId?: string) => create(AgentControlsStateSchema, {
          agentId: 'a1',
          requests: requestId ? [{ requestId, claimToken: requestId, payload: new TextEncoder().encode('{}') }] : [],
        })
        old.onAgentControls(controls('first'))
        expect(s.controls.getRequests('a1')).toHaveLength(1)
        addTestTab({ type: TabType.AGENT, id: 'a1', tileId: s.harness.rootTileId, workerId: 'w2' })
        await flush()
        current.onAgentControls(controls('current'))
        expect(old.closed).toBe(false)
        if (action === 'reconcile') {
          old.onSubscribed()
          old.onBootstrapComplete(create(WorkerBootstrapCompleteSchema))
        }
        else if (action === 'remove') {
          old.onAgentRemoved(create(AgentStateRemovedSchema, { agentId: 'a1' }))
        }
        else {
          old.onAgentControls(controls(action === 'replace' ? 'stale' : undefined))
        }
        expect(s.controls.getRequests('a1').map(r => r.requestId)).toEqual(['current'])
        current.onAgentControls(controls())
        expect(s.controls.getRequests('a1')).toEqual([])
      }
      finally { dispose() }
    })
  })

  it('clears controls and status from the old Worker when the new owner omits both', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        s.publisher.publish(TabType.AGENT, 'keep-w1', { workerId: 'w1' })
        await flush()
        const old = s.streamOf('w1')
        const current = s.streamOf('w2')
        const controls = create(AgentControlsStateSchema, {
          agentId: 'a1',
          requests: [{ requestId: 'pending', payload: new TextEncoder().encode('{}') }],
        })
        old.onAgentControls(controls)
        old.onTabStatusChanged({ tabId: 'a1', status: running })
        expect(s.controls.getRequests('a1')).toHaveLength(1)
        expect(s.stores.view.getAgentTab('a1')?.tabStatus).toEqual(running)
        addTestTab({ type: TabType.AGENT, id: 'a1', tileId: s.harness.rootTileId, workerId: 'w2' })
        await flush()
        expect(old.closed).toBe(false)
        current.onSubscribed()
        current.onBootstrapComplete(create(WorkerBootstrapCompleteSchema))
        old.onAgentControls(controls)
        old.onTabStatusChanged({ tabId: 'a1', status: running })
        expect.soft(s.controls.getRequests('a1')).toEqual([])
        expect(s.stores.view.getAgentTab('a1')?.tabStatus).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('restores unchanged published activity after the offline sweep', async () => {
    await createRoot(async (dispose) => {
      try {
        const activity = createAgentActivityStore()
        const s = mountTwoWorkers(activity)
        await flush()
        const stream = s.streamOf('w1')
        const complete = () => stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'one' }))
        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, { agentId: 'a1', publishedActivityState: AgentActivityState.WORKING }))
        complete()
        stream.onDisconnected!()
        activity.forget('a1')
        expect(activity.isBusy('a1')).toBe(false)
        stream.onSubscribed(true)
        complete()
        expect(activity.isBusy('a1')).toBe(true)
      }
      finally { dispose() }
    })
  })

  it('matches a fresh private snapshot after resuming changed and removed levels', async () => {
    async function observe(resume: boolean) {
      return createRoot(async (dispose) => {
        try {
          const s = mountTwoWorkers()
          await flush()
          const stream = s.streamOf('w1')
          const complete = () => stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'one' }))
          const agent = (agentId: string, title: string) => stream.onAgentState(create(AgentStateLevelSchema, { agentId, title }))
          const file = (tabId: string) => stream.onTabPayloadRegistered({ tabId, payload: { kind: 'file', filePath: '/repo/a', workingDir: '/repo' } })
          stream.onSubscribed()
          agent('unchanged', 'Kept')
          file('retained')
          stream.onTabAttention(create(TabAttentionStateSchema, {
            tab: { tabType: TabType.AGENT, tabId: 'a1' },
            attentionSeq: 3n,
            ackSeq: 2n,
          }))
          if (resume) {
            agent('a1', 'Old title')
            stream.onTabStatusChanged({ tabId: 'a1', status: running })
            complete()
            file('temporary')
            agent('gone', 'Removed')
            stream.onSubscribed(true)
            stream.onAgentRemoved(create(AgentStateRemovedSchema, { agentId: 'gone' }))
            stream.onTabPayloadRevoked({ tabId: 'temporary', tabType: TabType.FILE })
          }
          agent('a1', 'New title')
          stream.onTabStatusChanged({ tabId: 'a1', status: { text: 'Done', tone: 'success', progressPercent: 100 } })
          complete()
          const { metadata, statuses } = s.stores
          return {
            titles: ['a1', 'unchanged', 'gone'].map(id => metadata.get(id)?.title),
            files: ['retained', 'temporary'].map(id => metadata.get(id)?.filePath),
            attention: metadata.get('a1')?.attentionSeq,
            status: statuses.get('a1')?.text,
          }
        }
        finally { dispose() }
      })
    }
    const fresh = await observe(false)
    expect(fresh).toEqual({
      titles: ['New title', 'Kept', undefined],
      files: ['/repo/a', undefined],
      attention: 3n,
      status: 'Done',
    })
    expect(await observe(true)).toEqual(fresh)
  })

  it('cannot resume an omitted level after the layout assigns the tab to the new Worker', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        const before = s.streamOf('w1')
        const after = s.streamOf('w2')
        after.onSubscribed()
        after.onAgentState(create(AgentStateLevelSchema, { agentId: 'a1', title: 'Worker two' }))
        after.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot' }))
        expect(s.stores.metadata.get('a1')?.title).toBe('Builder')
        addTestTab({ type: TabType.AGENT, id: 'a1', tileId: s.harness.rootTileId, workerId: 'w2' })
        await flush()
        expect(s.stores.view.getAgentTab('a1')?.workerId).toBe('w2')
        expect(before.canResume()).toBe(false)
        expect(after.canResume()).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it('opens the sending agent at its current placement when there is no explicit destination', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onUserNotification({
          id: 'notice',
          title: 'Tests passed',
          body: 'All 42',
          sourceTabId: 'a1',
          destination: undefined,
        })
        expect(showUserNotification).toHaveBeenCalledExactlyOnceWith({
          workerId: 'w1',
          id: 'notice',
          title: 'Tests passed',
          body: 'All 42',
          sourceTabTitle: 'Builder',
          destination: { label: 'Open Builder', run: expect.any(Function) },
        })
        const content = showUserNotification.mock.calls[0]![0] as UserNotificationContent
        s.stores.metadata.patch('a1', { title: 'Renamed' })
        content.destination!.run()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'a1', title: 'Renamed' }))
        s.publisher.remove('a1')
        await flush()
        content.destination!.run()
        expect(s.revealTab).toHaveBeenCalledOnce()
      }
      finally { dispose() }
    })
  })

  it('suppresses leapmux control notify for MUTED source tabs while allowing DELEGATED source tabs', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        s.publisher.publish(TabType.AGENT, 'a-muted', { workerId: 'w1', attentionMode: 3 })
        s.publisher.publish(TabType.AGENT, 'a-delegated', { workerId: 'w1', parentTabId: 'a1', attentionMode: 2 })
        s.stores.metadata.patch('a-muted', { title: 'Muted Worker' })
        s.stores.metadata.patch('a-delegated', { title: 'Delegated Worker' })
        await flush()

        s.streamOf('w1').onUserNotification({
          id: 'notice-muted',
          title: 'Should not appear',
          body: 'Muted source',
          sourceTabId: 'a-muted',
          destination: undefined,
        })
        expect(showUserNotification).not.toHaveBeenCalled()

        s.streamOf('w1').onUserNotification({
          id: 'notice-delegated',
          title: 'Explicit alert',
          body: 'Delegated source still notifies',
          sourceTabId: 'a-delegated',
          destination: undefined,
        })
        expect(showUserNotification).toHaveBeenCalledExactlyOnceWith({
          workerId: 'w1',
          id: 'notice-delegated',
          title: 'Explicit alert',
          body: 'Delegated source still notifies',
          sourceTabTitle: 'Delegated Worker',
          destination: { label: 'Open Delegated Worker', run: expect.any(Function) },
        })
      }
      finally { dispose() }
    })
  })

  it('keeps an explicit workspace destination when the sending tab is known', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onUserNotification({
          id: 'notice',
          title: 'Ready',
          body: '',
          sourceTabId: 'a1',
          destination: create(NotificationDestinationSchema, { target: { case: 'workspaceId', value: WS } }),
        })
        const content = showUserNotification.mock.calls[0]![0] as UserNotificationContent
        expect(content.sourceTabTitle).toBe('Builder')
        content.destination!.run()
        expect(s.revealWorkspace).toHaveBeenCalledExactlyOnceWith(WS)
        expect(s.revealTab).not.toHaveBeenCalled()
      }
      finally { dispose() }
    })
  })

  it('resolves the notification destination again when it is opened', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onUserNotification({
          id: 'notice',
          title: 'Build ready',
          body: '',
          sourceTabId: '',
          destination: create(NotificationDestinationSchema, {
            target: {
              case: 'tab',
              value: { tabId: 'a1', tabType: TabType.AGENT },
            },
          }),
        })
        const content = showUserNotification.mock.calls[0]?.[0] as UserNotificationContent | undefined
        expect(content?.workerId).toBe('w1')
        expect(content?.destination?.label).toBe('Open Builder')
        content?.destination?.run()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'a1' }))
        s.publisher.remove('a1')
        await flush()
        content?.destination?.run()
        expect(s.revealTab).toHaveBeenCalledOnce()
      }
      finally { dispose() }
    })
  })

  // The Hub sends no archived workspace to a client, so a click on the notification loads it.
  describe('a notification that opens something in the archive', () => {
    const ARCHIVED = 'ws-archived'

    function mountWithArchive() {
      const loaded = deferred<void>()
      const loadArchivedWorkspace = vi.fn((_workspaceId: string) => loaded.promise)
      const loadArchivedWorkspaceOfTab = vi.fn((_tabId: string) => loaded.promise)
      const s = mountTwoWorkers({ loadArchivedWorkspace, loadArchivedWorkspaceOfTab })
      const open = (target: NonNullable<MessageInitShape<typeof NotificationDestinationSchema>['target']>) => {
        showUserNotification.mockClear()
        s.streamOf('w1').onUserNotification({
          id: 'notice',
          title: 'Done',
          body: '',
          sourceTabId: '',
          destination: create(NotificationDestinationSchema, { target }),
        })
        const content = showUserNotification.mock.calls[0]?.[0] as UserNotificationContent | undefined
        content?.destination?.run()
      }
      const arrive = async () => {
        s.harness.mutateConfirmed(state => ({ ...state, workspaces: { ...state.workspaces, [ARCHIVED]: { ...state.workspaces[WS]!, workspaceId: ARCHIVED } } }))
        s.publisher.publish(TabType.AGENT, 'late', { workerId: 'w1' })
        loaded.resolve()
        await flush()
      }
      return { ...s, loadArchivedWorkspace, loadArchivedWorkspaceOfTab, open, arrive }
    }

    it('asks for nothing when this client holds the workspace', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = mountWithArchive()
          await flush()
          s.open({ case: 'workspaceId', value: WS })
          expect(s.revealWorkspace).toHaveBeenCalledExactlyOnceWith(WS)
          expect(s.loadArchivedWorkspace).not.toHaveBeenCalled()
        }
        finally { dispose() }
      })
    })

    it('loads the workspace, and then opens it', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = mountWithArchive()
          await flush()
          s.open({ case: 'workspaceId', value: ARCHIVED })
          expect(s.loadArchivedWorkspace).toHaveBeenCalledExactlyOnceWith(ARCHIVED)
          expect(s.revealWorkspace).not.toHaveBeenCalled()
          await s.arrive()
          expect(s.revealWorkspace).toHaveBeenCalledExactlyOnceWith(ARCHIVED)
        }
        finally { dispose() }
      })
    })

    it('opens nothing for an account that the user left while the workspace loaded', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = mountWithArchive()
          await flush()
          s.open({ case: 'workspaceId', value: ARCHIVED })
          s.open({ case: 'tab', value: { tabId: 'late', tabType: TabType.AGENT } })
          setStorageAccountForTests('account-b')
          await s.arrive()
          expect(s.revealTab).not.toHaveBeenCalled()
          expect(s.revealWorkspace).not.toHaveBeenCalled()
        }
        finally {
          dispose()
          setStorageAccountForTests(TEST_USER_ID)
        }
      })
    })

    it('opens only the tab of a later click', async () => {
      await createRoot(async (dispose) => {
        try {
          const s = mountWithArchive()
          await flush()
          s.open({ case: 'workspaceId', value: ARCHIVED })
          s.open({ case: 'tab', value: { tabId: 'late', tabType: TabType.AGENT } })
          expect(s.loadArchivedWorkspaceOfTab).toHaveBeenCalledExactlyOnceWith('late')
          await s.arrive()
          expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'late' }))
          expect(s.revealWorkspace).not.toHaveBeenCalled()
        }
        finally { dispose() }
      })
    })
  })

  // A handoff opens the desktop or page, even when the sender is a known agent.
  it.each([
    [TabType.BROWSER, 'Browser'],
    [TabType.COMPUTER, 'Computer'],
  ] as const)('reveals the explicit tab of a %i handoff and clears the %s notification', async (type, label) => {
    const noticeId = `${label}-handoff-b1-handoff-1`
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        s.publisher.publish(type, 'b1', { workerId: 'w1' })
        await flush()
        s.streamOf('w1').onUserNotification({
          id: noticeId,
          title: `Claude Code handed you a ${label} tab`,
          body: 'Sign in, then hand the tab back.',
          sourceTabId: 'a1',
          destination: create(NotificationDestinationSchema, {
            target: {
              case: 'tab',
              value: { tabId: 'b1', tabType: type },
            },
          }),
        })
        const content = showUserNotification.mock.calls[0]?.[0] as UserNotificationContent | undefined
        expect(content?.destination?.label).toBe(`Open ${label}`)
        content?.destination?.run()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'b1', type, workerId: 'w1' }))

        s.streamOf('w1').onUserNotificationCleared(noticeId)
        expect(dismissNotificationToast).toHaveBeenCalledExactlyOnceWith(noticeId)
      }
      finally { dispose() }
    })
  })

  it.each([
    // a1 is an agent tab, so a terminal destination with its id is not a1.
    ['a tab of another type', 'a1', TabType.TERMINAL],
    // a2 lives on w2, so a w1 event cannot mean it.
    ['a tab on another worker', 'a2', TabType.AGENT],
  ])('opens nothing for a destination that states %s', async (_name, tabId, tabType) => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onUserNotification({
          id: 'notice',
          title: 'Build ready',
          body: '',
          sourceTabId: '',
          destination: create(NotificationDestinationSchema, {
            target: {
              case: 'tab',
              value: { tabId, tabType },
            },
          }),
        })
        const content = showUserNotification.mock.calls[0]?.[0] as UserNotificationContent | undefined
        expect(content?.destination?.label).toBe('Open Tab')
        content?.destination?.run()
        expect(s.revealTab).not.toHaveBeenCalled()
      }
      finally { dispose() }
    })
  })

  it.each([
    ['no source', ''],
    ['a source this client does not know', 'unknown'],
    // a2 lives on w2, so a w1 event cannot mean it: a FILE id is unique only
    // within a user.
    ['a source on another worker', 'a2'],
  ])('shows a notification with %s, without a tab title', async (_name, sourceTabId) => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onUserNotification({
          id: 'notice',
          title: 'Deploy started',
          body: '',
          sourceTabId,
          destination: undefined,
        })
        expect(showUserNotification).toHaveBeenCalledExactlyOnceWith({
          workerId: 'w1',
          id: 'notice',
          title: 'Deploy started',
          body: '',
          sourceTabTitle: undefined,
          destination: undefined,
        })
      }
      finally { dispose() }
    })
  })

  // The words come from the same label the tab strip draws, so an untitled tab
  // still names itself.
  it('states the display label of a known source tab that has no title', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w2').onUserNotification({
          id: 'notice',
          title: 'Tests passed',
          body: '',
          sourceTabId: 'a2',
          destination: undefined,
        })
        expect(showUserNotification).toHaveBeenCalledExactlyOnceWith({
          workerId: 'w2',
          id: 'notice',
          title: 'Tests passed',
          body: '',
          sourceTabTitle: 'Agent',
          destination: { label: 'Open Agent', run: expect.any(Function) },
        })
      }
      finally { dispose() }
    })
  })

  it('reveals a tab that this client knows on that worker', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w2').onTabRevealCommand({ tabId: 'a2' })
        expect(s.revealTab).toHaveBeenCalledOnce()
        expect(s.revealTab.mock.calls[0]![0]).toMatchObject({ id: 'a2', workerId: 'w2', workspaceId: WS })
      }
      finally { dispose() }
    })
  })

  it.each([
    ['an unknown tab', 'unknown'],
    ['a tab of another worker', 'a2'],
  ])('ignores a reveal of %s', async (_name, tabId) => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onTabRevealCommand({ tabId })
        expect(s.revealTab).not.toHaveBeenCalled()
      }
      finally { dispose() }
    })
  })

  // `leapmux computer open --focus` reveals the tab directly after its creation, which can beat the
  // CRDT operation that adds the tab.
  it('reveals a tab that arrives after the command, once', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        // The shell sets the cause of a history entry during the call of `revealTab`, and an effect of the
        // history reads it. So the call must not run inside another effect, which delays that one.
        const [active, setActive] = createSignal('')
        let cause = 'visit'
        const causes: string[] = []
        createEffect(on(active, id => causes.push(`${id}:${cause}`), { defer: true }))
        s.revealTab.mockImplementation((tab) => {
          cause = 'external'
          setActive(tab.id)
          cause = 'visit'
        })
        await flush()
        s.streamOf('w1').onTabRevealCommand({ tabId: 'later' })
        expect(s.revealTab).not.toHaveBeenCalled()
        s.publisher.publish(TabType.TERMINAL, 'later', { workerId: 'w1' })
        await flush()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'later', workerId: 'w1' }))
        expect(causes).toEqual(['later:external'])
        s.publisher.publish(TabType.TERMINAL, 'other', { workerId: 'w1' })
        await flush()
        expect(s.revealTab).toHaveBeenCalledOnce()
      }
      finally { dispose() }
    })
  })

  it('reveals a late tab also when the load of the archive failed before', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers({ loadArchivedWorkspaceOfTab: () => Promise.reject(new Error('unavailable')) })
        await flush()
        s.streamOf('w1').onTabRevealCommand({ tabId: 'later' })
        await flush()
        s.publisher.publish(TabType.TERMINAL, 'later', { workerId: 'w1' })
        await flush()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'later' }))
      }
      finally { dispose() }
    })
  })

  it('reveals no late tab after a newer reveal, after the time limit, or after the end of the shell', async () => {
    vi.useFakeTimers()
    try {
      await createRoot(async (dispose) => {
        const s = mountTwoWorkers()
        await vi.advanceTimersByTimeAsync(0)
        s.streamOf('w1').onTabRevealCommand({ tabId: 'replaced' })
        s.streamOf('w2').onTabRevealCommand({ tabId: 'a2' })
        s.publisher.publish(TabType.TERMINAL, 'replaced', { workerId: 'w1' })
        await vi.advanceTimersByTimeAsync(0)
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'a2' }))

        s.streamOf('w1').onTabRevealCommand({ tabId: 'expired' })
        await vi.advanceTimersByTimeAsync(5_000)
        s.publisher.publish(TabType.TERMINAL, 'expired', { workerId: 'w1' })
        await vi.advanceTimersByTimeAsync(0)
        expect(s.revealTab).toHaveBeenCalledOnce()

        s.streamOf('w1').onTabRevealCommand({ tabId: 'orphan' })
        await vi.advanceTimersByTimeAsync(0)
        dispose()
        expect(vi.getTimerCount()).toBe(0)
        expect(s.revealTab).toHaveBeenCalledOnce()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  // The Hub sends no archived workspace to a client, so the tab arrives only after a load.
  it('loads the archived workspace of an unknown tab, and then reveals the tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const loaded = deferred<void>()
        const load = vi.fn((_tabId: string) => loaded.promise)
        const s = mountTwoWorkers({ loadArchivedWorkspaceOfTab: load })
        await flush()
        s.streamOf('w1').onTabRevealCommand({ tabId: 'archived' })
        expect(load).toHaveBeenCalledExactlyOnceWith('archived')
        expect(s.revealTab).not.toHaveBeenCalled()
        s.publisher.publish(TabType.TERMINAL, 'archived', { workerId: 'w1' })
        loaded.resolve()
        await flush()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'archived', workerId: 'w1' }))

        // A known tab needs no load.
        s.streamOf('w1').onTabRevealCommand({ tabId: 'archived' })
        expect(load).toHaveBeenCalledOnce()
        expect(s.revealTab).toHaveBeenCalledTimes(2)
      }
      finally { dispose() }
    })
  })

  it('leaves the tab of a later reveal on screen when the load of an earlier one ends', async () => {
    await createRoot(async (dispose) => {
      try {
        const loaded = deferred<void>()
        const s = mountTwoWorkers({ loadArchivedWorkspaceOfTab: () => loaded.promise })
        await flush()
        s.streamOf('w1').onTabRevealCommand({ tabId: 'archived' })
        s.streamOf('w2').onTabRevealCommand({ tabId: 'a2' })
        s.publisher.publish(TabType.TERMINAL, 'archived', { workerId: 'w1' })
        loaded.resolve()
        await flush()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'a2' }))
      }
      finally { dispose() }
    })
  })

  it('reveals nothing when the load of the archived workspace fails or finds no tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const load = vi.fn((_tabId: string) => Promise.resolve())
        const s = mountTwoWorkers({ loadArchivedWorkspaceOfTab: load })
        await flush()
        s.streamOf('w1').onTabRevealCommand({ tabId: 'unknown' })
        await flush()
        load.mockImplementationOnce(() => Promise.reject(new Error('unavailable')))
        s.streamOf('w1').onTabRevealCommand({ tabId: 'unknown' })
        await flush()
        expect(load).toHaveBeenCalledTimes(2)
        expect(s.revealTab).not.toHaveBeenCalled()
      }
      finally { dispose() }
    })
  })

  it('applies, replaces and clears a status, and the joined tab shows it', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        const stream = s.streamOf('w1')
        stream.onTabStatusChanged({ tabId: 'a1', status: running })
        expect(s.stores.view.getAgentTab('a1')?.tabStatus).toEqual(running)

        const done: TabStatusView = { text: 'Done', progressPercent: undefined, tone: 'success' }
        stream.onTabStatusChanged({ tabId: 'a1', status: done })
        expect(s.stores.view.getAgentTab('a1')?.tabStatus).toEqual(done)

        stream.onTabStatusChanged({ tabId: 'a1', status: undefined })
        expect(s.stores.statuses.get('a1')).toBeUndefined()
        expect(s.stores.view.getAgentTab('a1')?.tabStatus).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  // A script that opens a tab and sets its status at once can beat the CRDT
  // operation that adds the tab.
  it('keeps a status that arrives before its tab, and the tab shows it when it arrives', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onTabStatusChanged({ tabId: 'later', status: running })
        expect(s.stores.statuses.get('later')).toEqual(running)

        s.publisher.publish(TabType.TERMINAL, 'later', { workerId: 'w1' })
        await flush()
        expect(s.stores.view.getTerminalTab('later')?.tabStatus).toEqual(running)
      }
      finally { dispose() }
    })
  })

  it.each([
    ['a closed tab', 'closed'],
    ['a tab of another worker', 'a2'],
  ])('ignores a status of %s', async (_name, tabId) => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        s.publisher.publish(TabType.AGENT, 'closed', { workerId: 'w1' })
        await flush()
        s.publisher.remove('closed')
        await flush()
        s.streamOf('w1').onTabStatusChanged({ tabId, status: running })
        expect(s.stores.statuses.get(tabId)).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('preserves a status when another Worker clears the same ID', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w2').onTabStatusChanged({ tabId: 'a2', status: running })
        s.streamOf('w1').onTabStatusChanged({ tabId: 'a2', status: undefined })
        expect(s.stores.statuses.get('a2')).toEqual(running)
      }
      finally { dispose() }
    })
  })

  // The bootstrap of the new stream replays every status that is still set, so
  // one cleared while no stream ran must not survive the reconnect.
  it('drops a worker\'s statuses when its stream subscribes again, and keeps the other worker\'s', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onTabStatusChanged({ tabId: 'a1', status: running })
        s.streamOf('w2').onTabStatusChanged({ tabId: 'a2', status: running })

        s.streamOf('w1').onSubscribed(true)
        expect(s.stores.statuses.get('a1')).toEqual(running)
        s.streamOf('w1').onSubscribed()
        expect(s.stores.statuses.get('a1')).toBeUndefined()
        expect(s.stores.statuses.get('a2')).toEqual(running)
      }
      finally { dispose() }
    })
  })

  it('drops a worker\'s statuses when its stream closes', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        const w2 = s.streamOf('w2')
        w2.onTabStatusChanged({ tabId: 'a2', status: running })
        s.streamOf('w1').onTabStatusChanged({ tabId: 'a1', status: running })

        // a2 was the last tab on w2, so its stream closes.
        s.publisher.remove('a2')
        await flush()
        expect(w2.closed).toBe(true)
        expect(s.stores.statuses.get('a2')).toBeUndefined()
        expect(s.stores.statuses.get('a1')).toEqual(running)
      }
      finally { dispose() }
    })
  })

  const tunnelToW2: WorkerTabTunnel = {
    sessionId: 's1',
    tabId: 'a1',
    tabType: TabType.AGENT,
    targetWorkerId: 'w2',
    targetAddr: '10.0.0.5',
    targetPort: 5432,
  }

  // The event does not state its host. The Worker of the stream is the host.
  it('applies a tab tunnel list to its host worker', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onTabTunnelsChanged([tunnelToW2])

        expect(s.stores.tunnels.sessionsForTarget('w2')).toEqual([
          { ...tunnelToW2, hostWorkerId: 'w1' },
        ])
        expect(s.stores.tunnels.sessionsForTarget('w1')).toEqual([])
      }
      finally { dispose() }
    })
  })

  // The bootstrap of the new stream replays the list only when it is not
  // empty, so a session that ended while no stream ran must not survive the
  // reconnect.
  it('drops a worker\'s tab tunnels when its stream opens again', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w1').onTabTunnelsChanged([tunnelToW2])
        s.streamOf('w2').onTabTunnelsChanged([
          { ...tunnelToW2, sessionId: 's2', tabId: 'a2' },
        ])

        s.streamOf('w1').onSubscribed()
        expect(s.stores.tunnels.sessionsForTarget('w2').map(t => t.hostWorkerId)).toEqual(['w2'])
      }
      finally { dispose() }
    })
  })

  it('drops a worker\'s tab tunnels when its stream closes', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        const w2 = s.streamOf('w2')
        w2.onTabTunnelsChanged([
          {
            ...tunnelToW2,
            sessionId: 's2',
            tabId: 'a2',
            targetWorkerId: 'w1',
          },
        ])
        s.streamOf('w1').onTabTunnelsChanged([tunnelToW2])

        // a2 was the last tab on w2, so its stream closes.
        s.publisher.remove('a2')
        await flush()
        expect(w2.closed).toBe(true)
        expect(s.stores.tunnels.sessionsForTarget('w1')).toEqual([])
        expect(s.stores.tunnels.sessionsForTarget('w2').map(t => t.hostWorkerId)).toEqual(['w1'])
      }
      finally { dispose() }
    })
  })

  it('ignores commands and statuses retained after stream disposal', async () => {
    await createRoot(async (dispose) => {
      const s = mountTwoWorkers()
      await flush()
      const stream = s.streamOf('w1')
      dispose()
      stream.onTabStatusChanged({ tabId: 'a1', status: running })
      stream.onUserNotification({
        id: 'notice',
        title: 'Late',
        body: '',
        sourceTabId: '',
        destination: undefined,
      })
      stream.onTabRevealCommand({ tabId: 'a1' })
      expect(s.stores.statuses.get('a1')).toBeUndefined()
      expect(showUserNotification).not.toHaveBeenCalled()
      expect(s.revealTab).not.toHaveBeenCalled()
    })
  })
})

describe('useWorkerPrivateStreams SSH gateway subscriptions', () => {
  function sampleHost(id: string) {
    return create(SshHostSchema, {
      id,
      workerId: `wrk-${id}`,
      config: create(SshHostConfigSchema, { target: `${id}.example` }),
      status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED, generation: 1n }),
    })
  }

  it('subscribes to zero-tab SSH gateways, deduplicates overlapping tab workers, and clears last zero-tab gateway before early return', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set(['gw-zero']))

        const subscriptions = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          sshGatewayWorkerIds: gateways,
          sshHosts,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        firstOpened().onRetryWaitChange(true)
        subscriptions.reconnectNow('gw-zero')
        expect(firstOpened().reconnectNow).toHaveBeenCalledOnce()
        // Zero-tab gateway opens a stream immediately and populates sshHostsStore.
        expect(opened.map(s => s.workerId)).toEqual(['gw-zero'])
        opened[0]!.onSshHostsChanged([
          sampleHost('h1'),
        ])
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['gw-zero:h1'])

        // Reconnect (onSubscribed) does NOT clear sshHostsStore (zero flicker).
        opened[0]!.onSubscribed()
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['gw-zero:h1'])

        // Adding a tab on the same gateway opens NO duplicate stream.
        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'gw-zero' })
        await flush()
        expect(opened).toHaveLength(1)

        // Removing the tab leaves gw-zero subscribed while still a gateway.
        publisher.remove('a1')
        await flush()
        expect(opened[0]!.closed).toBe(false)

        // Last zero-tab gateway goes offline (workers.size becomes 0): removeGateway MUST still run.
        setGateways(new Set<string>())
        await flush()
        expect(opened[0]!.closed).toBe(true)
        expect(sshHosts.hosts()).toEqual([])
      }
      finally { dispose() }
    })
  })

  it('removes gateway hosts when a tab-hosting worker leaves sshGatewayWorkerIds, ignores non-gateway frames, and reopens on re-entry', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set(['w-both']))

        const publisher = createCanonicalTabPublisher(harness)
        // w-both hosts a tab AND is an SSH gateway; w-tab-only hosts a tab only (--ssh-enabled=false).
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-both' })
        publisher.publish(TabType.AGENT, 'a2', { workerId: 'w-tab-only' })

        const subscriptions = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          sshGatewayWorkerIds: gateways,
          sshHosts,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        const bothStream1 = opened.find(s => s.workerId === 'w-both')!
        const tabOnlyStream = opened.find(s => s.workerId === 'w-tab-only')!
        bothStream1.onSshHostsChanged([
          sampleHost('h-both'),
        ])
        // Non-gateway worker emitting sshHostsChanged is ignored.
        tabOnlyStream.onSshHostsChanged([
          sampleHost('h-ignored'),
        ])
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['w-both:h-both'])

        // w-both leaves sshGatewayWorkerIds while keeping its tab open.
        setGateways(new Set<string>())
        await flush()
        expect(bothStream1.closed).toBe(false)
        expect(sshHosts.hosts()).toEqual([])
        // Stale frames arriving while excluded are ignored.
        bothStream1.onSshHostsChanged([
          sampleHost('h-stale'),
        ])
        expect(sshHosts.hosts()).toEqual([])

        // w-both re-enters sshGatewayWorkerIds: stream MUST close and reopen for a fresh bootstrap snapshot.
        bothStream1.onRetryWaitChange(true)
        expect(subscriptions.isWaiting('w-both')).toBe(true)
        setGateways(new Set(['w-both']))
        await flush()
        expect(bothStream1.closed).toBe(true)
        expect(subscriptions.isWaiting('w-both')).toBe(false)
        bothStream1.onRetryWaitChange(true)
        tabOnlyStream.onRetryWaitChange(true)
        subscriptions.reconnectNow('w-both')
        expect(bothStream1.reconnectNow).not.toHaveBeenCalled()
        expect(subscriptions.isWaiting('w-both')).toBe(false)
        expect(subscriptions.isWaiting('w-tab-only')).toBe(true)
        subscriptions.reconnectNow('w-tab-only')
        subscriptions.reconnectNow('w-tab-only')
        expect(tabOnlyStream.reconnectNow).toHaveBeenCalledOnce()
        const bothStreams = opened.filter(s => s.workerId === 'w-both')
        expect(bothStreams).toHaveLength(2)
        expect(bothStreams[1]!.closed).toBe(false)
        bothStreams[1]!.onRetryWaitChange(true)
        bothStream1.onRetryWaitChange(false)
        expect(subscriptions.isWaiting('w-both')).toBe(true)
        subscriptions.reconnectNow('w-both')
        expect(bothStream1.reconnectNow).not.toHaveBeenCalled()
        expect(bothStreams[1]!.reconnectNow).toHaveBeenCalledOnce()
        bothStreams[1]!.onSshHostsChanged([
          sampleHost('h-reborn'),
        ])
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['w-both:h-reborn'])
      }
      finally { dispose() }
    })
  })

  it('keeps the healthy stream and tab state across startup gateway hydration when SshHostsChanged arrives before or after hydration', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        // Startup lag: tab streams open before workers()/workerInfoStore populate sshGatewayWorkerIds.
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set())

        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-early' })
        publisher.publish(TabType.AGENT, 'a2', { workerId: 'w-late' })

        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          sshGatewayWorkerIds: gateways,
          sshHosts,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        const earlyStream = opened.find(s => s.workerId === 'w-early')!
        const lateStream = opened.find(s => s.workerId === 'w-late')!

        // Both streams already delivered tab state before gateway hydration finishes.
        const running: TabStatusView = { text: 'Running tests', progressPercent: 50, tone: 'warning' }
        earlyStream.onTabStatusChanged({ tabId: 'a1', status: running })
        earlyStream.onTabTunnelsChanged([
          {
            sessionId: 'tun-1',
            tabId: 'a1',
            tabType: TabType.AGENT,
            targetWorkerId: 'w-early',
            targetAddr: '10.0.0.5',
            targetPort: 5432,
          },
        ])
        lateStream.onTabStatusChanged({ tabId: 'a2', status: running })

        // w-early emits its bootstrap SshHostsChanged BEFORE sshGatewayWorkerIds hydrates.
        earlyStream.onSshHostsChanged([
          sampleHost('h-early'),
        ])
        expect(sshHosts.hosts()).toEqual([])

        // workerInfoStore hydrates both gateways.
        setGateways(new Set(['w-early', 'w-late']))
        await flush()

        // Neither healthy stream was torn down or reopened, and tab statuses/tunnels stayed intact.
        expect(earlyStream.closed).toBe(false)
        expect(lateStream.closed).toBe(false)
        expect(opened).toHaveLength(2)
        expect(stores.statuses.get('a1')).toEqual(running)
        expect(stores.statuses.get('a2')).toEqual(running)
        expect(stores.tunnels.sessionsForTarget('w-early').map(t => t.sessionId)).toEqual(['tun-1'])

        // w-early's buffered bootstrap snapshot applied immediately upon hydration.
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['w-early:h-early'])

        // w-late's bootstrap snapshot lands on the original stream after hydration.
        lateStream.onSshHostsChanged([
          sampleHost('h-late'),
        ])
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual([
          'w-early:h-early',
          'w-late:h-late',
        ])
      }
      finally { dispose() }
    })
  })

  it('avoids reopening a departed gateway stream when onSubscribed already delivered a fresh bootstrap before re-entry', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set(['w-flap']))

        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-flap' })

        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          sshGatewayWorkerIds: gateways,
          sshHosts,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        const stream = opened[0]!
        stream.onSshHostsChanged([
          sampleHost('h-old'),
        ])
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['w-flap:h-old'])

        // Gateway leaves sshGatewayWorkerIds (e.g. offline flap).
        setGateways(new Set<string>())
        await flush()
        expect(sshHosts.hosts()).toEqual([])

        // E2EE reconnects and delivers a fresh bootstrap before Hub refreshes sshGatewayWorkerIds.
        stream.onSubscribed()
        stream.onSshHostsChanged([
          sampleHost('h-reconnected'),
        ])
        expect(sshHosts.hosts()).toEqual([])

        // Hub refreshes sshGatewayWorkerIds -> flushes fresh snapshot without reopening stream.
        setGateways(new Set(['w-flap']))
        await flush()
        expect(stream.closed).toBe(false)
        expect(opened).toHaveLength(1)
        expect(sshHosts.hosts().map(e => `${e.gatewayWorkerId}:${e.host.id}`)).toEqual(['w-flap:h-reconnected'])
      }
      finally { dispose() }
    })
  })

  it('updates workerInfoStore when WorkerIdentityState arrives on the private stream', async () => {
    await createRoot(async (dispose) => {
      try {
        setStorageAccountForTests(TEST_USER_ID)
        workerInfoStore.removeName('w-rename')
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)

        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-rename' })

        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        firstOpened().onWorkerIdentity(create(WorkerIdentityStateSchema, { name: 'Renamed Box' }))
        expect(workerInfoStore.getName('w-rename')).toBe('Renamed Box')
      }
      finally {
        workerInfoStore.removeName('w-rename')
        dispose()
      }
    })
  })
})

describe('useWorkerPrivateStreams Option 1b state sync', () => {
  it('subscribes to every online Worker including zero-tab Workers and delivers live WorkerIdentityState updates', async () => {
    await createRoot(async (dispose) => {
      try {
        setStorageAccountForTests(TEST_USER_ID)
        workerInfoStore.removeName('w-zero')
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const [workers, setWorkers] = createSignal([
          create(WorkerSchema, { id: 'w-zero', online: true }),
          create(WorkerSchema, { id: 'w-offline', online: false }),
        ])

        useWorkerPrivateStreams({
          workers,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        expect(opened.map(s => s.workerId)).toEqual(['w-zero'])
        firstOpened().onWorkerIdentity(create(WorkerIdentityStateSchema, { name: 'Zero Tab Box' }))
        expect(workerInfoStore.getName('w-zero')).toBe('Zero Tab Box')

        // Going offline closes the zero-tab Worker stream cleanly.
        setWorkers([
          create(WorkerSchema, { id: 'w-zero', online: false }),
        ])
        await flush()
        expect(firstOpened().closed).toBe(true)
      }
      finally {
        workerInfoStore.removeName('w-zero')
        dispose()
      }
    })
  })

  it('drives workerOnline, releases branch pins on reconnect, and retains repoGitStore entries on disconnect', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const workerOnline = createWorkerOnlineStore()
        const repoGit = createRepoGitStore()
        const onWorkerOnlineChange = vi.fn()
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          workerOnline,
          repoGit,
          onWorkerOnlineChange,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        stream.onSubscribed()
        stream.onGitRepo(create(GitRepoStateLevelSchema, {
          toplevel: '/repo',
          status: create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'main' }),
        }))
        repoGit.upsert(repoKey('w1', '/repo'), { branch: 'feat/pin', branchPinnedUntilRefresh: true })
        expect(workerOnline.isOnline('w1')).toBe(true)

        // Disconnect marks Worker offline while retaining repoGitStore entries.
        stream.onDisconnected?.()
        expect(workerOnline.isOnline('w1')).toBe(false)
        expect(onWorkerOnlineChange).toHaveBeenLastCalledWith('w1', false)
        expect(repoGit.get(repoKey('w1', '/repo'))?.branch).toBe('feat/pin')

        // Reconnect marks Worker online and releases optimistic branch pins.
        stream.onSubscribed()
        expect(workerOnline.isOnline('w1')).toBe(true)
        expect(onWorkerOnlineChange).toHaveBeenLastCalledWith('w1', true)
        expect(repoGit.get(repoKey('w1', '/repo'))?.branchPinnedUntilRefresh).toBe(false)
        expect(repoGit.get(repoKey('w1', '/repo'))?.branch).toBe('feat/pin')

        // Connect error also marks Worker offline.
        stream.onConnectError?.(new Error('offline'))
        expect(workerOnline.isOnline('w1')).toBe(false)
      }
      finally { dispose() }
    })
  })

  it('seeds settleSeq silently during bootstrap and triggers turn-end alerts on live settleSeq increments', async () => {
    await createRoot(async (dispose) => {
      const settledEvents: unknown[] = []
      const onSettledDom = (e: Event) => settledEvents.push((e as CustomEvent).detail)
      window.addEventListener(AGENT_SETTLED_EVENT, onSettledDom)
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const agentActivityStore = createAgentActivityStore()
        const onAgentSettled = vi.fn()
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          agentActivityStore,
          onAgentSettled,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        // Bootstrap seeds settleSeq=3n silently without firing turn-end alert.
        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          provider: AgentProvider.CLAUDE_CODE,
          status: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.IDLE,
          settleSeq: 3n,
          lastSettleToolUses: 2,
          title: 'Agent 1',
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(onAgentSettled).not.toHaveBeenCalled()
        expect(settledEvents).toHaveLength(0)

        // Coalesced fast turn IDLE -> WORKING -> IDLE increments settleSeq 3n -> 4n -> fires alert!
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          provider: AgentProvider.CLAUDE_CODE,
          status: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.IDLE,
          settleSeq: 4n,
          lastSettleCause: AgentSettleCause.TURN_ENDED,
          lastSettleToolUses: 5,
          title: 'Agent 1',
        }))
        expect(onAgentSettled).toHaveBeenCalledExactlyOnceWith('a1', AgentSettleCause.TURN_ENDED, 5)
        expect(settledEvents).toEqual([
          { agentId: 'a1', state: AgentActivityState.IDLE, numToolUses: 5 },
        ])

        // Unchanged settleSeq=4n (e.g. title rename) does not re-trigger alert.
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          provider: AgentProvider.CLAUDE_CODE,
          status: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.IDLE,
          settleSeq: 4n,
          lastSettleToolUses: 5,
          title: 'Agent 1 Renamed',
        }))
        expect(onAgentSettled).toHaveBeenCalledOnce()

        // Reconnect re-seeds silently during bootstrap even if settleSeq jumped while offline.
        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          provider: AgentProvider.CLAUDE_CODE,
          status: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.IDLE,
          settleSeq: 9n,
          title: 'Agent 1 Renamed',
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-2' }))
        expect(onAgentSettled).toHaveBeenCalledOnce()
      }
      finally {
        window.removeEventListener(AGENT_SETTLED_EVENT, onSettledDom)
        dispose()
      }
    })
  })

  it('reconciles removed agents, terminals, stale controls, and cleared tab_attention on WorkerBootstrapComplete', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const agentActivityStore = createAgentActivityStore()
        const controlStore = createControlStore()
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        const onTabAttention = vi.fn()
        const onTabRemoved = vi.fn()
        const onWorkerBootstrapComplete = vi.fn()
        const streams = useWorkerPrivateStreams({
          workers,
          agentActivityStore,
          controlStore,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          onTabAttention,
          onTabRemoved,
          onWorkerBootstrapComplete,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        // First bootstrap populates a1, a2, t1, controls on a1, and attention on a1.
        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          publishedActivityState: AgentActivityState.WORKING,
          title: 'Keep',
        }))
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a2',
          publishedActivityState: AgentActivityState.WORKING,
          title: 'Remove',
        }))
        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 't1',
          isQuake: false,
          status: TerminalStatus.READY,
          title: 'Remove Term',
        }))
        stream.onAgentControls(create(AgentControlsStateSchema, {
          agentId: 'a1',
          requests: [
            create(AgentControlRequestSchema, {
              requestId: 'req-1',
              claimToken: 'tok-1',
              responseState: ControlResponseState.UNSPECIFIED,
              payload: new TextEncoder().encode('{}'),
            }),
          ],
        }))
        stream.onTabAttention(create(TabAttentionStateSchema, {
          tab: { tabType: TabType.AGENT, tabId: 'a1' },
          attentionSeq: 2n,
          ackSeq: 0n,
          kind: ProtoTabAttentionKind.COMPLETED,
          occurredAtMs: 1000n,
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-A' }))

        expect(streams.workerBootId('w1')).toBe('boot-A')
        expect(agentActivityStore.isBusy('a2')).toBe(true)
        expect(controlStore.getRequests('a1')).toHaveLength(1)
        expect(stores.metadata.get('a1')?.attentionSeq).toBe(2n)
        expect(onTabAttention).toHaveBeenCalledTimes(1)
        expect(onWorkerBootstrapComplete).toHaveBeenLastCalledWith(
          'w1',
          'boot-A',
          {
            openTabKeys: new Set(['agent:a1', 'agent:a2', 'terminal:t1']),
            confirmedAttention: new Map([
              [
                'agent:a1',
                { attentionSeq: 2n, ackSeq: 0n },
              ],
            ]),
          },
        )

        // A resume omits unchanged levels and replays all pending controls.
        stream.onSubscribed(true)
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-A' }))
        expect(controlStore.getRequests('a1')).toHaveLength(0)
        expect(stores.metadata.get('a1')?.title).toBe('Keep')
        expect(stores.metadata.get('a2')?.title).toBe('Remove')
        expect(stores.metadata.get('t1')?.title).toBe('Remove Term')
        expect(stores.metadata.get('a1')?.attentionSeq).toBe(2n)
        expect(onWorkerBootstrapComplete.mock.calls[1]?.[2]).toEqual(onWorkerBootstrapComplete.mock.calls[0]?.[2])
        expect(stream.canResume()).toBe(true)

        // A full replacement omits a2, t1, controls on a1, and attention on a1.
        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          publishedActivityState: AgentActivityState.IDLE,
          title: 'Keep',
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-B' }))

        expect(streams.workerBootId('w1')).toBe('boot-B')
        expect(stores.metadata.get('a2')).toBeUndefined()
        expect(stores.metadata.get('t1')).toBeUndefined()
        expect(agentActivityStore.isBusy('a2')).toBe(false)
        expect(controlStore.getRequests('a1')).toHaveLength(0)
        expect(stores.metadata.get('a1')?.attentionSeq).toBe(0n)
        expect(stores.metadata.get('a1')?.title).toBe('Keep')
        expect(onWorkerBootstrapComplete).toHaveBeenLastCalledWith(
          'w1',
          'boot-B',
          {
            openTabKeys: new Set(['agent:a1']),
            confirmedAttention: new Map(),
          },
        )
        stream.onAgentRemoved(create(AgentStateRemovedSchema, { agentId: 'a1' }))
        expect(onTabRemoved).toHaveBeenCalledWith('w1', 'agent', 'a1')
      }
      finally { dispose() }
    })
  })

  it('enforces isQuake guard on TerminalStateLevel, TerminalStateRemoved, and TerminalSignalEvent', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        vi.spyOn(quakeStore, 'entryForTerminal').mockImplementation(id => id === 'q-owned'
          ? { keyId: 'w1\u0000/repo', workerId: 'w1', workingDir: '/repo', workspaceId: WS, terminalId: id, open: true }
          : undefined)
        const handleShellExit = vi.spyOn(quakeStore, 'handleShellExit').mockImplementation(() => {})
        const onTerminalSignal = vi.fn()
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          onTerminalSignal,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        // Unowned quake terminal is completely ignored across state, signal, and removal.
        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 'q-foreign',
          isQuake: true,
          status: TerminalStatus.READY,
          title: 'Foreign Quake',
        }))
        stream.onTerminalSignal(create(TerminalSignalEventSchema, {
          terminalId: 'q-foreign',
          isQuake: true,
          signal: {
            case: 'bell',
            value: create(TerminalBellSchema),
          },
        }))
        stream.onTerminalRemoved(create(TerminalStateRemovedSchema, {
          terminalId: 'q-foreign',
          isQuake: true,
        }))
        expect(stores.metadata.get('q-foreign')).toBeUndefined()
        expect(onTerminalSignal).not.toHaveBeenCalled()
        expect(handleShellExit).not.toHaveBeenCalled()

        // Owned quake terminal is accepted.
        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 'q-owned',
          isQuake: true,
          status: TerminalStatus.READY,
          title: 'My Quake',
        }))
        expect(stores.metadata.get('q-owned')?.title).toBe('My Quake')
        stream.onTerminalSignal(create(TerminalSignalEventSchema, {
          terminalId: 'q-owned',
          isQuake: true,
          signal: {
            case: 'bell',
            value: create(TerminalBellSchema),
          },
        }))
        expect(onTerminalSignal).toHaveBeenCalledOnce()
        stream.onTerminalRemoved(create(TerminalStateRemovedSchema, {
          terminalId: 'q-owned',
          isQuake: true,
        }))
        expect(stores.metadata.get('q-owned')).toBeUndefined()
        expect(handleShellExit).toHaveBeenCalledWith('q-owned')
      }
      finally { dispose() }
    })
  })

  it('applies an immediate Quake exit only from the Worker that owns the shell', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const entry = {
          keyId: 'w2\u0000/repo',
          workerId: 'w2',
          workingDir: '/repo',
          workspaceId: WS,
          terminalId: 'q-owned',
          open: true,
        }
        vi.spyOn(quakeStore, 'entryForTerminal').mockImplementation(id => id === entry.terminalId ? entry : undefined)
        const handleShellExit = vi.spyOn(quakeStore, 'handleShellExit')
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
          create(WorkerSchema, { id: 'w2', online: true }),
        ])
        useWorkerPrivateStreams({
          workers,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const foreign = opened.find(stream => stream.workerId === 'w1')!
        const owner = opened.find(stream => stream.workerId === 'w2')!
        const exit = create(TerminalStateLevelSchema, {
          terminalId: entry.terminalId,
          isQuake: true,
          status: TerminalStatus.EXITED,
        })

        foreign.onTerminalState(exit)
        expect(handleShellExit).not.toHaveBeenCalled()
        expect(stores.metadata.get(entry.terminalId)).toBeUndefined()

        owner.onTerminalState(exit)
        expect(handleShellExit).toHaveBeenCalledExactlyOnceWith(entry.terminalId)
        expect(stores.metadata.get(entry.terminalId)?.terminalStatus).toBe(TerminalStatus.EXITED)
      }
      finally { dispose() }
    })
  })

  it('defers EXITED status for FULL-watched terminals while applying EXITED immediately for background terminals', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        const { terminalWatch } = useWorkerPrivateStreams({
          workers,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 't-full',
          status: TerminalStatus.READY,
          title: 'Visible',
        }))
        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 't-bg',
          status: TerminalStatus.READY,
          title: 'Background',
        }))

        terminalWatch.onTerminalInterestChanged('w1', new Set(['t-full']))
        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 't-full',
          status: TerminalStatus.EXITED,
          exitCode: 1,
          title: 'Visible Done',
        }))
        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 't-bg',
          status: TerminalStatus.EXITED,
          exitCode: 0,
          title: 'Background Done',
        }))

        expect(stores.metadata.get('t-full')?.terminalStatus).toBe(TerminalStatus.READY)
        expect(stores.metadata.get('t-full')?.title).toBe('Visible Done')
        expect(stores.metadata.get('t-bg')?.terminalStatus).toBe(TerminalStatus.EXITED)
        expect(stores.metadata.get('t-bg')?.contentReady).toBe(true)
      }
      finally { dispose() }
    })
  })

  it('routes AgentTurnEndEvent, AgentInputReplyEvent, AgentInputQueueRevisionLevel, AgentStateRemoved, and workerMetaSync echo suppression', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          workerId: 'w1',
        })
        const agentActivityStore = createAgentActivityStore()
        const onAgentTurnEnd = vi.fn()
        const onAgentInputReplyChanged = vi.fn()
        const onAgentInputQueueRevision = vi.fn()
        const metaSync = createWorkerMetaSyncRegistry({
          send: () => new Promise(() => {}),
        })
        const stores = createTestTabStores(WS, undefined, undefined, metaSync)
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          agentActivityStore,
          metaSync,
          onAgentTurnEnd,
          onAgentInputReplyChanged,
          onAgentInputQueueRevision,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        // Optimistic rename pending at clientSeq=1 suppresses stale echo in tabView while keeping metadata authoritative.
        void metaSync.engineFor('w1').commit({ kind: 'renameAgent', agentId: 'a1', title: 'Optimistic' })
        stream.onAgentState(
          create(AgentStateLevelSchema, { agentId: 'a1', title: 'Stale Old' }),
          { rev: 1n, ackedClientSeq: 0n },
        )
        expect(stores.metadata.get('a1')?.title).toBe('Stale Old')
        expect(stores.view.getAgentTab('a1')?.title).toBe('Optimistic')

        stream.onSubscribed()
        const bootstrapMeta = { rev: 2n, ackedClientSeq: 1n }
        stream.onEventMeta(bootstrapMeta)
        stream.onDisconnected?.()
        expect(stores.view.getAgentTab('a1')?.title).toBe('Optimistic')
        stream.onSubscribed()
        stream.onEventMeta(bootstrapMeta)
        // Settle the rename only when the attempt delivers its complete membership.
        stream.onAgentState(
          create(AgentStateLevelSchema, { agentId: 'a1', title: 'Confirmed' }),
          { rev: 2n, ackedClientSeq: 1n },
        )
        expect(stores.view.getAgentTab('a1')?.title).toBe('Optimistic')
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot' }), bootstrapMeta)
        expect(stores.metadata.get('a1')?.title).toBe('Confirmed')
        expect(stores.view.getAgentTab('a1')?.title).toBe('Confirmed')

        stream.onAgentInputQueueRevision(create(AgentInputQueueRevisionLevelSchema, { agentId: 'a1', revision: 7n }))
        expect(stores.metadata.get('a1')?.inputQueueRevision).toBe(7n)
        expect(onAgentInputQueueRevision).toHaveBeenCalledWith('w1', 'a1', 7n)

        stream.onAgentTurnEnd(create(AgentTurnEndEventSchema, { agentId: 'a1' }))
        expect(onAgentTurnEnd).toHaveBeenCalledWith('w1', 'a1')

        stream.onAgentInputReplyChanged(create(AgentInputReplyEventSchema, { agentId: 'a1' }))
        expect(onAgentInputReplyChanged).toHaveBeenCalledWith('w1', 'a1')

        stream.onAgentRemoved(create(AgentStateRemovedSchema, { agentId: 'a1' }))
        expect(stores.metadata.get('a1')).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('replaces chatStore.goal and claims goal progress clear on AgentStateLevel goal updates', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const chatStore = createChatStore()
        const agentSessionStore = createAgentSessionStore()
        const claimSpy = vi.spyOn(agentSessionStore, 'claimGoalProgressClear')
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          chatStore,
          agentSessionStore,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          goal: create(AgentGoalSnapshotSchema, {
            goal: create(AgentGoalSchema, { objective: 'Ship sync' }),
            supportedActions: [AgentGoalAction.SET, AgentGoalAction.CLEAR],
            goalUpdatedAt: '2026-12-15T10:00:00Z',
          }),
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(chatStore.goal.get('a1')?.objective).toBe('Ship sync')
        expect(chatStore.goal.supportedActions('a1')).toEqual(['set', 'clear'])

        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          goal: create(AgentGoalSnapshotSchema, {
            goal: create(AgentGoalSchema, { objective: 'Ship sync v2' }),
            supportedActions: [AgentGoalAction.SET],
            goalUpdatedAt: '2026-12-15T10:01:00Z',
          }),
        }))
        expect(claimSpy).toHaveBeenCalledWith('a1', { phase: 'live' })
      }
      finally { dispose() }
    })
  })

  it('clears live turn state on live INACTIVE transition and clears model API retry on session change', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const chatStore = createChatStore()
        const agentSessionStore = createAgentSessionStore()
        const controlStore = createControlStore()
        const clearProviderSpy = vi.spyOn(controlStore, 'clearProviderRequests')
        const clearCompactionSpy = vi.spyOn(chatStore, 'clearLiveCompaction')
        const clearRetrySpy = vi.spyOn(agentSessionStore, 'clearModelAPIRetry')
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          chatStore,
          agentSessionStore,
          controlStore,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          status: AgentStatus.ACTIVE,
          agentSessionId: 'sess-1',
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(clearRetrySpy).not.toHaveBeenCalled()

        // Session ID change clears model API retry.
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          status: AgentStatus.ACTIVE,
          agentSessionId: 'sess-2',
        }))
        expect(clearRetrySpy).toHaveBeenCalledWith('a1', { phase: 'live' })

        // Live INACTIVE transition clears provider prompts, live compaction, and retry state.
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          status: AgentStatus.INACTIVE,
          agentSessionId: 'sess-2',
        }))
        expect(clearProviderSpy).toHaveBeenCalledWith('a1')
        expect(clearCompactionSpy).toHaveBeenCalledWith('a1')
        expect(clearRetrySpy).toHaveBeenCalledTimes(2)
      }
      finally { dispose() }
    })
  })

  it('stores quietTurnEnd before it reports the settle of the same level', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const settles: unknown[] = []
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])
        useWorkerPrivateStreams({
          workers,
          onAgentSettled: (agentId, cause) => settles.push([cause, stores.metadata.get(agentId)?.quietTurnEnd]),
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()
        const settle = (settleSeq: bigint, lastSettleCause: AgentSettleCause, quietTurnEnd: boolean) =>
          stream.onAgentState(create(AgentStateLevelSchema, {
            agentId: 'a1',
            status: AgentStatus.ACTIVE,
            publishedActivityState: AgentActivityState.IDLE,
            settleSeq,
            lastSettleCause,
            quietTurnEnd,
          }))
        stream.onSubscribed()
        settle(1n, AgentSettleCause.TURN_ENDED, false)
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))

        settle(2n, AgentSettleCause.TURN_ENDED, true)
        settle(3n, AgentSettleCause.PROCESS_EXIT, false)
        expect(settles).toEqual([
          [AgentSettleCause.TURN_ENDED, true],
          [AgentSettleCause.PROCESS_EXIT, false],
        ])
      }
      finally {
        dispose()
      }
    })
  })

  it('never emits WORKING in AGENT_SETTLED_EVENT after a coalesced settle burst', async () => {
    await createRoot(async (dispose) => {
      const settledEvents: Array<{ agentId: string, state: AgentActivityState, numToolUses?: number }> = []
      const onSettledDom = (e: Event) => settledEvents.push((e as CustomEvent).detail)
      window.addEventListener(AGENT_SETTLED_EVENT, onSettledDom)
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          publishedActivityState: AgentActivityState.IDLE,
          settleSeq: 1n,
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))

        // Coalesced WORKING -> IDLE -> WORKING burst: settleSeq increments while current state is WORKING.
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          publishedActivityState: AgentActivityState.WORKING,
          settleSeq: 2n,
          lastSettleCause: AgentSettleCause.TURN_ENDED,
          lastSettleToolUses: 3,
        }))
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          publishedActivityState: AgentActivityState.WORKING,
          settleSeq: 3n,
          lastSettleCause: AgentSettleCause.INPUT_REQUIRED,
        }))

        expect(settledEvents).toEqual([
          { agentId: 'a1', state: AgentActivityState.IDLE, numToolUses: 3 },
          { agentId: 'a1', state: AgentActivityState.WAITING_FOR_USER },
        ])
      }
      finally {
        window.removeEventListener(AGENT_SETTLED_EVENT, onSettledDom)
        dispose()
      }
    })
  })

  it('adopts early Quake terminal state and signals while openTerminal is still in flight', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const adopted = new Set<string>()
        vi.spyOn(quakeStore, 'entryForTerminal').mockImplementation(id => adopted.has(id)
          ? { keyId: 'w1\u0000/repo', workerId: 'w1', workingDir: '/repo', workspaceId: WS, terminalId: id, open: true }
          : undefined)
        vi.spyOn(quakeStore, 'adoptOpeningTerminal').mockImplementation((wId, dir, termId) => {
          if (wId === 'w1' && dir === '/repo') {
            adopted.add(termId)
            return true
          }
          return false
        })
        const onTerminalSignal = vi.fn()
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          onTerminalSignal,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        stream.onTerminalState(create(TerminalStateLevelSchema, {
          terminalId: 'q-opening',
          isQuake: true,
          workingDir: '/repo',
          status: TerminalStatus.READY,
          title: 'Early Quake',
        }))
        expect(stores.metadata.get('q-opening')?.title).toBe('Early Quake')

        stream.onTerminalSignal(create(TerminalSignalEventSchema, {
          terminalId: 'q-opening',
          isQuake: true,
          signal: {
            case: 'bell',
            value: create(TerminalBellSchema),
          },
        }))
        expect(onTerminalSignal).toHaveBeenCalledOnce()
      }
      finally { dispose() }
    })
  })

  it('tracks stalled and key-pin-rejected diagnostics and forces workerInfo refresh on reconnect recovery', async () => {
    const fetchSpy = vi.spyOn(workerInfoStore, 'fetchWorkerInfo').mockResolvedValue(null)
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        const result = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        expect(result.workerStreamStatus('w1')).toBe('connecting')

        // Stalled bootstrap persists across retry subscribes and transient connect errors until bootstrap completes.
        stream.onBootstrapTimeout?.()
        expect(result.workerStreamStatus('w1')).toBe('stalled')
        stream.onDisconnected?.()
        expect(result.workerStreamStatus('w1')).toBe('stalled')
        stream.onConnectError?.(new Error('transient open error'))
        expect(result.workerStreamStatus('w1')).toBe('stalled')
        stream.onSubscribed()
        expect(result.workerStreamStatus('w1')).toBe('stalled')

        // Key-pin rejection surfaces distinctly even when wrapped as a client ChannelError.
        stream.onConnectError?.(new ChannelError('client', 'key mismatch', { keyPinRejected: true }))
        expect(result.workerStreamStatus('w1')).toBe('key_pin_rejected')
        stream.onConnectError?.(new KeyPinRejectedError('key mismatch'))
        expect(result.workerStreamStatus('w1')).toBe('key_pin_rejected')

        // Bootstrap completion recovers to ready and force-refreshes workerInfo after bootstrap timeout.
        stream.onSubscribed()
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-2' }))
        expect(result.workerStreamStatus('w1')).toBe('ready')
        expect(fetchSpy).toHaveBeenCalledWith('w1', { force: true })
      }
      finally {
        fetchSpy.mockRestore()
        dispose()
      }
    })
  })

  it('removes dead stream entry on fatal exit so reconnectNow recreates the stream', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        const result = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        expect(opened).toHaveLength(1)

        opened[0]!.onFatalExit?.()
        result.reconnectNow('w1')
        await flush()
        expect(opened).toHaveLength(2)
      }
      finally {
        dispose()
      }
    })
  })

  it('cleans up entry when onFatalExit fires synchronously during openWorkerPrivateEventStream', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        mockOpen.mockImplementationOnce((o: Record<string, unknown>) => {
          ;(o.onFatalExit as (() => void) | undefined)?.()
          return {
            close: vi.fn(),
            reconnectNow: vi.fn(),
          }
        })
        const result = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        expect(result.workerStreamStatus('w1')).toBe('disconnected')
        expect(opened).toHaveLength(0)

        // After the fatal close clears, reconnectNow must recreate the stream.
        result.reconnectNow('w1')
        await flush()
        expect(opened).toHaveLength(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('isolates workerStreamStatus reactive updates per worker', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a2',
          tileId: harness.rootTileId,
          position: 'b',
          workerId: 'w2',
        })
        const result = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        let w1Reads = 0
        const w1Status = createMemo(() => {
          w1Reads++
          return result.workerStreamStatus('w1')
        })
        expect(w1Status()).toBe('connecting')
        const readsBefore = w1Reads

        const w2Stream = opened.find(s => s.workerId === 'w2')!
        w2Stream.onBootstrapTimeout?.()
        w2Stream.onDisconnected?.()
        expect(w1Status()).toBe('connecting')
        expect(w1Reads).toBe(readsBefore)
      }
      finally {
        dispose()
      }
    })
  })

  it('marks a worker persistently disconnected only after two consecutive pre-bootstrap failures and clears on bootstrap or fatal exit', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        const result = useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        // Single pre-bootstrap disconnect does not trip persistent disconnect (no flicker).
        stream.onSubscribed()
        stream.onDisconnected?.()
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(false)

        // Second consecutive pre-bootstrap failure trips persistent disconnect and stays true across retry onSubscribed.
        stream.onSubscribed()
        stream.onDisconnected?.()
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(true)
        stream.onSubscribed()
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(true)

        // Completing bootstrap clears the persistent disconnect flag.
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(false)

        // Post-bootstrap disconnect followed by two pre-bootstrap connect errors trips again, then fatal exit clears it.
        stream.onDisconnected?.()
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(false)
        stream.onConnectError?.(new Error('first reconnect error'))
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(false)
        stream.onConnectError?.(new Error('second reconnect error'))
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(true)
        stream.onFatalExit?.()
        expect(result.isWorkerStreamPersistentlyDisconnected('w1')).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it('keeps committed local appearance when a pre-ack WorkerIdentityState frame arrives with stale icon and color', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        let committedSeq = 0n
        const metaSync = createWorkerMetaSyncRegistry({
          send: async (_workerId, entries) => entries.map((e) => {
            committedSeq = BigInt(e.clientSeq)
            if (e.cmd.kind === 'updateWorkerAppearance')
              return { kind: 'committed' as const, value: { icon: e.cmd.icon, color: e.cmd.color } }
            return { kind: 'committed' as const, value: '' }
          }),
        })
        const stores = createTestTabStores(WS, undefined, undefined, metaSync)
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])

        useWorkerPrivateStreams({
          workers,
          metaSync,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()

        // Seed authoritative initial identity.
        stream.onWorkerIdentity(
          create(WorkerIdentityStateSchema, {
            name: 'Old Name',
            icon: 'os:linux',
            color: WorkerColor.RED,
          }),
          { rev: 1n, ackedClientSeq: 0n },
        )
        expect(workerInfoStore.getAppearance('w1')).toEqual({ icon: 'os:linux', color: WorkerColor.RED })

        // Commit a new appearance (enters committed_awaiting_ack) and persist locally.
        const outcome = await metaSync.commitWorkerAppearance('w1', {
          icon: 'lucide:rocket',
          color: WorkerColor.BLUE,
        })
        expect(outcome.kind).toBe('committed')
        expect(committedSeq).toBeGreaterThan(0n)
        workerInfoStore.applyIdentity('w1', { icon: 'lucide:rocket', color: WorkerColor.BLUE })

        // A pre-ack frame (ackedClientSeq < committedSeq) arrives carrying a fresh name from another
        // client alongside the stale pre-commit appearance.
        stream.onWorkerIdentity(
          create(WorkerIdentityStateSchema, {
            name: 'Renamed Remotely',
            icon: 'os:linux',
            color: WorkerColor.RED,
          }),
          { rev: 2n, ackedClientSeq: committedSeq - 1n },
        )
        // Fresh name is adopted while committed appearance is NOT overwritten.
        expect(workerInfoStore.getName('w1')).toBe('Renamed Remotely')
        expect(workerInfoStore.getAppearance('w1')).toEqual({ icon: 'lucide:rocket', color: WorkerColor.BLUE })

        // Once the acked frame arrives, pending settles and the confirmed appearance holds.
        stream.onWorkerIdentity(
          create(WorkerIdentityStateSchema, {
            name: 'Renamed Remotely',
            icon: 'lucide:rocket',
            color: WorkerColor.BLUE,
          }),
          { rev: 3n, ackedClientSeq: committedSeq },
        )
        expect(metaSync.pendingWorkerAppearance('w1')).toBeUndefined()
        expect(workerInfoStore.getAppearance('w1')).toEqual({ icon: 'lucide:rocket', color: WorkerColor.BLUE })
        metaSync.resetAll()
      }
      finally {
        dispose()
      }
    })
  })

  it('tracks lifted streamStatuses transitions and resets them on closeAllStreams for empty worker sets and account switches', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const [workers, setWorkers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
          create(WorkerSchema, { id: 'w2', online: true }),
        ])
        const workerStreamStatus = createWorkerStreamStatusStore()

        const result = useWorkerPrivateStreams({
          workers,
          workerStreamStatus,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        // Connecting -> ready -> disconnected -> connecting -> ready on the shared store.
        expect(workerStreamStatus.status('w1')).toBe('connecting')
        expect(workerStreamStatus.status('w2')).toBe('connecting')
        expect(workerStreamStatus.hasBootstrapped('w1')).toBe(false)
        expect(result.workerStreamStatus('w1')).toBe('connecting')

        const w1Stream = opened.find(s => s.workerId === 'w1' && !s.closed)!
        const w2Stream = opened.find(s => s.workerId === 'w2' && !s.closed)!
        w1Stream.onSubscribed()
        w1Stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        w2Stream.onSubscribed()
        w2Stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-2' }))
        expect(workerStreamStatus.status('w1')).toBe('ready')
        expect(workerStreamStatus.status('w2')).toBe('ready')
        expect(workerStreamStatus.isReady('w1')).toBe(true)
        expect(workerStreamStatus.hasBootstrapped('w1')).toBe(true)
        expect(result.workerStreamStatus('w1')).toBe('ready')

        w1Stream.onDisconnected?.()
        expect(workerStreamStatus.status('w1')).toBe('disconnected')
        expect(workerStreamStatus.isReady('w1')).toBe(false)
        expect(workerStreamStatus.hasBootstrapped('w1')).toBe(true)
        expect(result.workerStreamStatus('w1')).toBe('disconnected')

        w1Stream.onSubscribed()
        expect(workerStreamStatus.status('w1')).toBe('connecting')
        expect(workerStreamStatus.hasBootstrapped('w1')).toBe(true)
        w1Stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-3' }))
        expect(workerStreamStatus.status('w1')).toBe('ready')

        // Bulk reset via closeAllStreams() when workers.size === 0.
        setWorkers([])
        await flush()
        expect(w1Stream.closed).toBe(true)
        expect(w2Stream.closed).toBe(true)
        expect(workerStreamStatus.status('w1')).toBe('idle')
        expect(workerStreamStatus.status('w2')).toBe('idle')
        expect(workerStreamStatus.hasBootstrapped('w1')).toBe(false)
        expect(result.workerStreamStatus('w1')).toBe('idle')

        // Repopulate and reach ready again, then verify account switch resets workerStreamStatus via closeAllStreams().
        setWorkers([
          create(WorkerSchema, { id: 'w1', online: true }),
          create(WorkerSchema, { id: 'w2', online: true }),
        ])
        await flush()
        const reopenedW1 = opened.find(s => s.workerId === 'w1' && !s.closed)!
        const reopenedW2 = opened.find(s => s.workerId === 'w2' && !s.closed)!
        reopenedW1.onSubscribed()
        reopenedW1.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-4' }))
        reopenedW2.onSubscribed()
        reopenedW2.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-5' }))
        expect(workerStreamStatus.status('w1')).toBe('ready')
        expect(workerStreamStatus.status('w2')).toBe('ready')

        // Switching storage account triggers the account-change closeAllStreams() branch before the new layout matches.
        setStorageAccountForTests('account-b')
        await flush()
        expect(reopenedW1.closed).toBe(true)
        expect(reopenedW2.closed).toBe(true)
        expect(workerStreamStatus.status('w1')).toBe('idle')
        expect(workerStreamStatus.status('w2')).toBe('idle')
        expect(workerStreamStatus.hasBootstrapped('w1')).toBe(false)
      }
      finally {
        dispose()
        setStorageAccountForTests(TEST_USER_ID)
      }
    })
  })

  it('reconciles stale controlStore requests and removed agents before exposing ready on lifted streamStatuses', async () => {
    await createRoot(async (dispose) => {
      try {
        installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const agentActivityStore = createAgentActivityStore()
        const controlStore = createControlStore()
        const [workers] = createSignal([
          create(WorkerSchema, { id: 'w1', online: true }),
        ])
        const workerStreamStatus = createWorkerStreamStatusStore()

        let recording = false
        const readyObservations: Array<{
          a1Requests: number
          removedRequests: number
          removedMetaPresent: boolean
          removedActivity: AgentActivityState | undefined
        }> = []

        useWorkerPrivateStreams({
          workers,
          workerStreamStatus,
          agentActivityStore,
          controlStore,
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })

        // Reactive observer mirroring useDelegatedFailOpen: must never see 'ready' alongside stale controls or removed agents.
        createEffect(() => {
          if (!workerStreamStatus.isReady('w1'))
            return
          const snapshot = {
            a1Requests: controlStore.getRequests('a1').length,
            removedRequests: controlStore.getRequests('a-removed').length,
            removedMetaPresent: stores.metadata.get('a-removed') !== undefined,
            removedActivity: agentActivityStore.publishedStateIfKnown('a-removed'),
          }
          if (recording)
            readyObservations.push(snapshot)
        })

        await flush()
        const stream = firstOpened()

        // Initial bootstrap populates a1 and a-removed with pending control requests and activity.
        stream.onSubscribed()
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          status: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.WORKING,
          title: 'Kept',
        }))
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a-removed',
          status: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.WORKING,
          title: 'Removed',
        }))
        stream.onAgentControls(create(AgentControlsStateSchema, {
          agentId: 'a1',
          requests: [
            create(AgentControlRequestSchema, {
              requestId: 'req-a1',
              claimToken: 'tok-a1',
              responseState: ControlResponseState.UNSPECIFIED,
              payload: new TextEncoder().encode('{}'),
            }),
          ],
        }))
        stream.onAgentControls(create(AgentControlsStateSchema, {
          agentId: 'a-removed',
          requests: [
            create(AgentControlRequestSchema, {
              requestId: 'req-removed',
              claimToken: 'tok-removed',
              responseState: ControlResponseState.UNSPECIFIED,
              payload: new TextEncoder().encode('{}'),
            }),
          ],
        }))
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-1' }))
        expect(workerStreamStatus.status('w1')).toBe('ready')
        expect(controlStore.getRequests('a1')).toHaveLength(1)
        expect(controlStore.getRequests('a-removed')).toHaveLength(1)
        expect(stores.metadata.get('a-removed')).toBeDefined()
        expect(agentActivityStore.publishedStateIfKnown('a-removed')).toBe(AgentActivityState.WORKING)

        // Disconnect and reconnect: a1's controls cleared and a-removed disappeared while disconnected.
        stream.onDisconnected?.()
        expect(workerStreamStatus.status('w1')).toBe('disconnected')
        // Pre-disconnect stale controls are still in controlStore until bootstrap reconciliation runs.
        expect(controlStore.getRequests('a1')).toHaveLength(1)
        expect(controlStore.getRequests('a-removed')).toHaveLength(1)

        stream.onSubscribed()
        expect(workerStreamStatus.status('w1')).toBe('connecting')
        stream.onAgentState(create(AgentStateLevelSchema, {
          agentId: 'a1',
          status: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.IDLE,
          title: 'Kept',
        }))

        recording = true
        stream.onBootstrapComplete(create(WorkerBootstrapCompleteSchema, { workerBootId: 'boot-2' }))
        await flush()

        expect(workerStreamStatus.status('w1')).toBe('ready')
        expect(readyObservations).toEqual([
          {
            a1Requests: 0,
            removedRequests: 0,
            removedMetaPresent: false,
            removedActivity: undefined,
          },
        ])
      }
      finally {
        dispose()
      }
    })
  })

  it('forwards agent-scoped and worker-wide agentCommandsRevision updates', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'w1',
        })
        const onAgentCommandsRevision = vi.fn()
        useWorkerPrivateStreams({
          state: () => getLayoutBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          onAgentCommandsRevision,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        const stream = firstOpened()
        stream.onAgentCommandsRevision(create(AgentCommandsRevisionLevelSchema, { agentId: 'a1', revision: 2n }))
        stream.onAgentCommandsRevision(create(AgentCommandsRevisionLevelSchema, { agentId: '', revision: 3n }))
        expect(onAgentCommandsRevision.mock.calls).toEqual([
          ['w1', 'a1', 2n],
          ['w1', '', 3n],
        ])
      }
      finally {
        dispose()
      }
    })
  })
})
