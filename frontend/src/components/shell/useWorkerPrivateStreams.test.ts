/// <reference types="vitest/globals" />
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { TabPayloadView } from '~/lib/tabPayload'
import type { TabStatusView } from '~/lib/tabStatus'
import type { UserNotificationContent } from '~/lib/userNotification'
import type { WorkerNotification, WorkerTabTunnel } from '~/lib/workerPrivateEvents'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit, workerPrivate } from '~/api/workerRpc'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GetGitInfoResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { SshHostConfigSchema, SshHostSchema, SshHostState, SshHostStatusSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { CheckoutPinSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { CheckoutPinState, NotificationDestinationSchema, QuakePanelAction, ResolveCheckoutPinsResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabCloseOutcomeSchema, TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { getCRDTBridge, setCRDTBridge, setTabWorkerId, tombstoneTab } from '~/lib/crdt'
import { generateId } from '~/lib/crdt/ops'
import { awaitTabCloseOutcome } from '~/lib/tabCloseOutcomes'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createSshHostsStore } from '~/stores/sshHosts.store'
import { useMetadataSweep } from '~/stores/tabMetadata.store'
import { emitAddTab, emitRemoveTab } from '~/stores/tabOps'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred, settle } from '~/test-support/async'
import { installTestBridge, seedWorkspace, TEST_USER_ID } from '~/test-support/crdtBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestQuakeStore, createTestTabStores } from '~/test-support/tabStores'
import { useWorkerPrivateStreams } from './useWorkerPrivateStreams'

interface OpenedStream {
  onRetryWaitChange: (waiting: boolean) => void
  reconnectNow: ReturnType<typeof vi.fn>
  workerId: string
  onTabRenamed: (evt: { tabId: string, tabType: TabType, title: string }) => void
  onTabPayloadRegistered: (evt: { tabId: string, payload: TabPayloadView }) => void
  onTabPayloadRevoked: (evt: { tabId: string }) => void
  onQuakePanelCommand: (evt: { workingDir: string, action: QuakePanelAction }) => void
  onUserNotification: (evt: WorkerNotification) => void
  onUserNotificationCleared: (id: string) => void
  onTabRevealCommand: (evt: { tabId: string }) => void
  onTabStatusChanged: (evt: { tabId: string, status: TabStatusView | undefined }) => void
  onTabTunnelsChanged: (sessions: WorkerTabTunnel[]) => void
  onSshHostsChanged: (hosts: SshHost[]) => void
  onTabCloseFinished: (evt: { tabId: string, tabType: TabType, closeId: string, outcome: TabCloseOutcome }) => void
  onWorkerRenamed?: ((evt: { name: string }) => void) | undefined
  onSubscribed: () => void
  onDisconnected?: (() => void) | undefined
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

const mockOpen = vi.fn((o: Record<string, unknown>) => {
  const rec: OpenedStream = {
    onRetryWaitChange: o.onRetryWaitChange as OpenedStream['onRetryWaitChange'],
    reconnectNow: vi.fn(() => rec.onRetryWaitChange(false)),
    workerId: o.workerId as string,
    onTabRenamed: o.onTabRenamed as OpenedStream['onTabRenamed'],
    onTabPayloadRegistered: o.onTabPayloadRegistered as OpenedStream['onTabPayloadRegistered'],
    onTabPayloadRevoked: o.onTabPayloadRevoked as OpenedStream['onTabPayloadRevoked'],
    onQuakePanelCommand: o.onQuakePanelCommand as OpenedStream['onQuakePanelCommand'],
    onUserNotification: o.onUserNotification as OpenedStream['onUserNotification'],
    onUserNotificationCleared: o.onUserNotificationCleared as OpenedStream['onUserNotificationCleared'],
    onTabRevealCommand: o.onTabRevealCommand as OpenedStream['onTabRevealCommand'],
    onTabStatusChanged: o.onTabStatusChanged as OpenedStream['onTabStatusChanged'],
    onTabTunnelsChanged: o.onTabTunnelsChanged as OpenedStream['onTabTunnelsChanged'],
    onSshHostsChanged: o.onSshHostsChanged as OpenedStream['onSshHostsChanged'],
    onTabCloseFinished: o.onTabCloseFinished as OpenedStream['onTabCloseFinished'],
    onWorkerRenamed: o.onWorkerRenamed as OpenedStream['onWorkerRenamed'],
    onSubscribed: o.onSubscribed as OpenedStream['onSubscribed'],
    onDisconnected: o.onDisconnected as OpenedStream['onDisconnected'],
    closed: false,
  }
  opened.push(rec)
  return {
    close: () => { rec.closed = true },
    reconnectNow: rec.reconnectNow,
  }
})

vi.mock('~/lib/workerPrivateEvents', () => ({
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
afterEach(() => setCRDTBridge(null))

const WS = 'ws-active'
// The directory the quake panel commands address. A quake terminal belongs to
// one, so a tab without it addresses no panel at all.
const QUAKE_DIR = '/repo'

const flush = () => new Promise<void>(queueMicrotask)

/**
 * These streams carry the only `TabRenamed` this client ever sees, and they
 * write into `tabMetadata` — one flat map spanning every workspace. Scoping the
 * subscriptions to the ACTIVE workspace therefore left a peer's rename
 * invisible for every workspace off screen, permanently: `useTabHydrators` will
 * not re-ask (`hydrated` is write-once) and the stream bootstrap carries file
 * paths, not titles.
 */
describe('useWorkerPrivateStreams', () => {
  function mount(acceptsEarlyMetadata = (_id: string, _type: TabType, _worker: string) => false) {
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    const quakeStore = createTestQuakeStore(stores.view)
    const revealTab = vi.fn<(tab: Tab) => void>()
    return {
      harness,
      ...stores,
      quakeStore,
      revealTab,
      run: (pins?: NonNullable<Parameters<typeof useWorkerPrivateStreams>[0]['pins']>) => useWorkerPrivateStreams({
        ...(pins
          ? { pins }
          : {}),
        acceptsEarlyMetadata,
        state: () => getCRDTBridge()?.speculativeState() ?? null,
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
    const getGitInfo = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema, { isGitRepo: true }))
    await createRoot(async (dispose) => {
      try {
        const s = mount()
        getCRDTBridge()!.confirmedState = () => s.harness.pending.state.confirmedState
        s.harness.pending.state.confirmedState.workspaces[WS]!.pins[pinId] = create(CheckoutPinSchema, { workerId })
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
        expect(pins.forWorkspace(WS)).toEqual([
          {
            pinId,
            workerId,
            path,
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
        expect(pins.forWorkspace(WS)).toEqual([
          {
            pinId,
            workerId,
            path,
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
        getGitInfo.mockRestore()
        dispose()
      }
    })
  })

  it('opens a stream for a worker hosting tabs in a NON-active workspace', async () => {
    await createRoot(async (dispose) => {
      const s = mount()
      seedWorkspace(s.harness, 'ws-other', 'other-root')
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      emitAddTab({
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
      emitAddTab({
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
        emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
      stream!.onTabRenamed({ tabId: 'a2', tabType: TabType.AGENT, title: 'Renamed elsewhere' })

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
      emitAddTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: s.harness.rootTileId,
        position: 'a',
        workerId: 'w1',
      })
      emitAddTab({
        type: TabType.AGENT,
        id: 'a2',
        tileId: s.harness.rootTileId,
        position: 'b',
        workerId: 'w1',
      })
      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
      const s = mount((id, type, worker) => id === 'f-early' && type === TabType.FILE && worker === 'w1')
      // A worker to subscribe to, but no `f-early` row yet.
      emitAddTab({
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

      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
      emitAddTab({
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
        emitAddTab({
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
      emitAddTab({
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
  it.each(['payload', 'rename'] as const)('ignores a delayed %s event after canonical retirement', async (kind) => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'sibling', { workerId: 'w1' })
        publisher.publish(TabType.FILE, 'closed-file', { workerId: 'w1' })
        stores.metadata.patch('closed-file', { filePath: '/repo/a', hydrated: true })
        useMetadataSweep(() => getCRDTBridge()?.speculativeState() ?? null, stores.metadata, {
          isBootstrapped: () => true,
        })
        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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
        publisher.deliver([
          tombstoneTab(publisher.context, TabType.FILE, 'closed-file'),
        ])
        await flush()
        expect(stream.closed).toBe(false)
        expect(stores.metadata.get('closed-file')).toBeUndefined()
        if (kind === 'payload') {
          stream.onTabPayloadRegistered({
            tabId: 'closed-file',
            payload: { kind: 'file', filePath: '/repo/a', workingDir: '/repo' },
          })
        }
        else {
          stream.onTabRenamed({ tabId: 'closed-file', tabType: TabType.FILE, title: 'Late rename' })
        }
        expect(stores.metadata.get('closed-file')).toBeUndefined()
      }
      finally { dispose() }
    })
  })
})

describe('useWorkerPrivateStreams cleared Worker register', () => {
  it.each(['payload', 'rename'] as const)('ignores an old Worker %s event after hosting is explicitly cleared', async (kind) => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'sibling', { workerId: 'w1' })
        publisher.publish(TabType.FILE, 'unhosted', { workerId: 'w1' })
        stores.metadata.patch('unhosted', { title: 'Current title', filePath: '/current' })
        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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
        publisher.deliver([
          setTabWorkerId(publisher.context, TabType.FILE, 'unhosted', ''),
        ])
        await flush()
        expect(harness.pending.state.speculativeState.tabs.unhosted?.workerId?.value).toBe('')
        expect(stream.closed).toBe(false)
        const patch = vi.spyOn(stores.metadata, 'patch')
        if (kind === 'payload') {
          stream.onTabPayloadRegistered({
            tabId: 'unhosted',
            payload: { kind: 'file', filePath: '/obsolete', workingDir: '/repo' },
          })
        }
        else {
          stream.onTabRenamed({ tabId: 'unhosted', tabType: TabType.FILE, title: 'Obsolete title' })
        }
        expect(patch).not.toHaveBeenCalled()
        expect(stores.metadata.get('unhosted')).toMatchObject({ title: 'Current title', filePath: '/current' })
      }
      finally { dispose() }
    })
  })
})

describe('useWorkerPrivateStreams creation ownership', () => {
  it.each(['payload', 'rename'] as const)('ignores an unknown %s event without allocating private metadata', async (kind) => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'sibling', { workerId: 'w1' })
        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore: createTestQuakeStore(stores.view),
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()
        if (kind === 'payload') {
          firstOpened().onTabPayloadRegistered({
            tabId: 'unknown',
            payload: { kind: 'file', filePath: '/private', workingDir: '/repo' },
          })
        }
        else {
          firstOpened().onTabRenamed({ tabId: 'unknown', tabType: TabType.AGENT, title: 'Private title' })
        }
        expect(stores.metadata.get('unknown')).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('ignores callbacks retained after stream disposal', async () => {
    await createRoot(async (dispose) => {
      const harness = installTestBridge({ workspaceId: WS })
      const stores = createTestTabStores(WS)
      createCanonicalTabPublisher(harness).publish(TabType.FILE, 'file', { workerId: 'w1' })
      stores.metadata.patch('file', { title: 'Current', filePath: '/current' })
      useWorkerPrivateStreams({
        acceptsEarlyMetadata: () => false,
        state: () => getCRDTBridge()?.speculativeState() ?? null,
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
      stream.onTabRenamed({ tabId: 'file', tabType: TabType.FILE, title: 'Late title' })
      stream.onTabPayloadRegistered({
        tabId: 'file',
        payload: { kind: 'file', filePath: '/late', workingDir: '/repo' },
      })
      expect(stores.metadata.get('file')).toMatchObject({ title: 'Current', filePath: '/current' })
    })
  })

  it('reclaims a revoked unpublished payload while preserving every canonical live tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.FILE, 'live', { workerId: 'w1' })
        publisher.publish(TabType.FILE, 'reassigned', { workerId: 'w2' })
        for (const id of ['unpublished', 'live', 'reassigned'])
          stores.metadata.patch(id, { filePath: '/private', hydrated: true })
        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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
        for (const id of ['unpublished', 'live', 'reassigned'])
          stream.onTabPayloadRevoked({ tabId: id })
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
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.FILE, 'file', { workerId: 'w1' })
        const subscriptions = useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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
          const replacement = installTestBridge({ userId: account, workspaceId: WS })
          createCanonicalTabPublisher(replacement).publish(TabType.FILE, 'file', { workerId: 'w1' })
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
          current.onTabRenamed({ tabId: 'file', tabType: TabType.FILE, title: account })
          original.onTabRenamed({ tabId: 'file', tabType: TabType.FILE, title: 'Obsolete' })
          original.onTabPayloadRevoked({ tabId: 'file' })
          expect(stores.metadata.get('file')?.title).toBe(account)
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
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'a1', { workerId: 'w1' })
        const revealTab = vi.fn<(tab: Tab) => void>()
        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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

        const replacement = installTestBridge({ userId: 'account-b', workspaceId: WS })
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
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        createCanonicalTabPublisher(harness).publish(TabType.AGENT, 'a1', { workerId: 'w1' })
        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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

        const replacement = installTestBridge({ userId: 'account-b', workspaceId: WS })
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
  function mountTwoWorkers() {
    const harness = installTestBridge({ workspaceId: WS })
    const stores = createTestTabStores(WS)
    const publisher = createCanonicalTabPublisher(harness)
    publisher.publish(TabType.AGENT, 'a1', { workerId: 'w1' })
    publisher.publish(TabType.AGENT, 'a2', { workerId: 'w2' })
    stores.metadata.patch('a1', { title: 'Builder' })
    const revealTab = vi.fn<(tab: Tab) => void>()
    useWorkerPrivateStreams({
      acceptsEarlyMetadata: () => false,
      state: () => getCRDTBridge()?.speculativeState() ?? null,
      view: stores.view,
      metadata: stores.metadata,
      quakeStore: createTestQuakeStore(stores.view),
      tabStatuses: stores.statuses,
      tabTunnels: stores.tunnels,
      revealTab,
      revealWorkspace: () => {},
    })
    const streamOf = (workerId: string) => {
      const stream = opened.find(o => o.workerId === workerId && !o.closed)
      if (!stream)
        throw new Error(`expected an open stream for ${workerId}`)
      return stream
    }
    return {
      harness,
      stores,
      publisher,
      revealTab,
      streamOf,
    }
  }

  it('shows a notification with the title of the tab that sent it', async () => {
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
          id: 'notice',
          title: 'Tests passed',
          body: 'All 42',
          sourceTabTitle: 'Builder',
          destination: undefined,
        })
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
        expect(content?.destination?.label).toBe('Open Builder')
        content?.destination?.run()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'a1' }))
        s.publisher.deliver([
          tombstoneTab(s.publisher.context, TabType.AGENT, 'a1'),
        ])
        await flush()
        content?.destination?.run()
        expect(s.revealTab).toHaveBeenCalledOnce()
      }
      finally { dispose() }
    })
  })

  // The Worker gives a browser handoff notification the tab as its
  // destination, and clears the notification when the handoff ends.
  it('reveals the browser tab of a handoff notification, and dismisses the notification that the worker clears', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        s.publisher.publish(TabType.BROWSER, 'b1', { workerId: 'w1' })
        await flush()
        s.streamOf('w1').onUserNotification({
          id: 'browser-handoff-b1-handoff-1',
          title: 'Claude Code handed you a browser tab',
          body: 'Sign in, then hand the tab back.',
          sourceTabId: 'a1',
          destination: create(NotificationDestinationSchema, {
            target: {
              case: 'tab',
              value: { tabId: 'b1', tabType: TabType.BROWSER },
            },
          }),
        })
        const content = showUserNotification.mock.calls[0]?.[0] as UserNotificationContent | undefined
        expect(content?.destination?.label).toBe('Open Browser')
        content?.destination?.run()
        expect(s.revealTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'b1', type: TabType.BROWSER, workerId: 'w1' }))

        s.streamOf('w1').onUserNotificationCleared('browser-handoff-b1-handoff-1')
        expect(dismissNotificationToast).toHaveBeenCalledExactlyOnceWith('browser-handoff-b1-handoff-1')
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
        expect(content?.destination?.label).toBe('Open tab')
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
          id: 'notice',
          title: 'Tests passed',
          body: '',
          sourceTabTitle: 'Agent',
          destination: undefined,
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
        s.publisher.deliver([
          tombstoneTab(s.publisher.context, TabType.AGENT, 'closed'),
        ])
        await flush()
        s.streamOf('w1').onTabStatusChanged({ tabId, status: running })
        expect(s.stores.statuses.get(tabId)).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  // A set from w1 for a2 is refused above, but a clear is not: dropping a
  // status is never wrong.
  it('applies a clear to a tab that would take no status from that worker', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountTwoWorkers()
        await flush()
        s.streamOf('w2').onTabStatusChanged({ tabId: 'a2', status: running })
        s.streamOf('w1').onTabStatusChanged({ tabId: 'a2', status: undefined })
        expect(s.stores.statuses.get('a2')).toBeUndefined()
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
        s.publisher.deliver([
          tombstoneTab(s.publisher.context, TabType.AGENT, 'a2'),
        ])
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
        s.publisher.deliver([
          tombstoneTab(s.publisher.context, TabType.AGENT, 'a2'),
        ])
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
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set(['gw-zero']))

        const subscriptions = useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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
        publisher.deliver([
          tombstoneTab(publisher.context, TabType.AGENT, 'a1'),
        ])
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
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set(['w-both']))

        const publisher = createCanonicalTabPublisher(harness)
        // w-both hosts a tab AND is an SSH gateway; w-tab-only hosts a tab only (--ssh-enabled=false).
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-both' })
        publisher.publish(TabType.AGENT, 'a2', { workerId: 'w-tab-only' })

        const subscriptions = useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        // Startup lag: tab streams open before workers()/workerInfoStore populate sshGatewayWorkerIds.
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set())

        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-early' })
        publisher.publish(TabType.AGENT, 'a2', { workerId: 'w-late' })

        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)
        const sshHosts = createSshHostsStore()
        const [gateways, setGateways] = createSignal<ReadonlySet<string>>(new Set(['w-flap']))

        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-flap' })

        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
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

  it('updates workerInfoStore when WorkerRenamed arrives on the private stream', async () => {
    await createRoot(async (dispose) => {
      try {
        setStorageAccountForTests(TEST_USER_ID)
        workerInfoStore.removeName('w-rename')
        const harness = installTestBridge({ workspaceId: WS })
        const stores = createTestTabStores(WS)
        const quakeStore = createTestQuakeStore(stores.view)

        const publisher = createCanonicalTabPublisher(harness)
        publisher.publish(TabType.AGENT, 'a1', { workerId: 'w-rename' })

        useWorkerPrivateStreams({
          acceptsEarlyMetadata: () => false,
          state: () => getCRDTBridge()?.speculativeState() ?? null,
          view: stores.view,
          metadata: stores.metadata,
          quakeStore,
          tabStatuses: stores.statuses,
          tabTunnels: stores.tunnels,
          revealTab: () => {},
          revealWorkspace: () => {},
        })
        await flush()

        firstOpened().onWorkerRenamed?.({ name: 'Renamed Box' })
        expect(workerInfoStore.getName('w-rename')).toBe('Renamed Box')
      }
      finally {
        workerInfoStore.removeName('w-rename')
        dispose()
      }
    })
  })
})
