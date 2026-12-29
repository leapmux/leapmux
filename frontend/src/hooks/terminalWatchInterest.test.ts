import type { WatchEventsHandle } from '~/api/workerRpc'
import type { WatchEventsResponse } from '~/generated/proto/leapmux/v1/watch_pb'
import type { OpenWorkerPrivateEventStreamOpts } from '~/lib/workerPrivateEvents'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { watchEventsViaChannel } from '~/api/workerRpc'
import { useWorkerPrivateStreams } from '~/components/shell/useWorkerPrivateStreams'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WatchEventsResponseSchema, WatchRejectionReason } from '~/generated/proto/leapmux/v1/watch_pb'
import { TerminalStateLevelSchema, WorkerBootstrapCompleteSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { getLayoutBridge, setLayoutBridge } from '~/lib/layout'
import { openWorkerPrivateEventStream } from '~/lib/workerPrivateEvents'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { deferred, flush } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestQuakeStore, createTestTabStores } from '~/test-support/tabStores'
import { createLoadingSignal } from './createLoadingSignal'
import { useWorkspaceConnection } from './useWorkspaceConnection'

vi.mock('~/api/workerRpc', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/workerRpc')>(),
  watchEventsViaChannel: vi.fn(),
}))
vi.mock('~/lib/workerPrivateEvents', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/workerPrivateEvents')>(),
  openWorkerPrivateEventStream: vi.fn(),
}))

const meta = { rev: 1n, ackedClientSeq: 0n }
let dispose: () => void
afterEach(() => {
  dispose()
  setLayoutBridge(null)
  vi.restoreAllMocks()
})

async function mount() {
  const opening = deferred<WatchEventsHandle>()
  let privateStream!: OpenWorkerPrivateEventStreamOpts
  let emit!: (response: WatchEventsResponse) => void
  let updateId = 0n
  vi.mocked(watchEventsViaChannel).mockImplementation((_worker, request) => {
    updateId = request.updateId!
    return opening.promise
  })
  vi.mocked(openWorkerPrivateEventStream).mockImplementation((opts) => {
    privateStream = opts
    return { close: vi.fn(), reconnectNow: vi.fn() }
  })
  const [visible, setVisible] = createSignal(true)
  const stores = createRoot((cleanup) => {
    dispose = cleanup
    const harness = installTestLayoutBridge({ workspaceId: 'ws' })
    const tabs = createTestTabStores('ws')
    addTestTab({ id: 't', type: TabType.TERMINAL, tileId: harness.rootTileId, workerId: 'w' })
    tabs.selection.setActiveById(TabType.TERMINAL, 't')
    const quakeStore = createTestQuakeStore(tabs.view)
    const streams = useWorkerPrivateStreams({
      state: () => getLayoutBridge()?.speculativeState() ?? null,
      view: tabs.view,
      metadata: tabs.metadata,
      quakeStore,
      tabStatuses: tabs.statuses,
      tabTunnels: tabs.tunnels,
      revealTab: vi.fn(),
      revealWorkspace: vi.fn(),
    })
    useWorkspaceConnection({
      ...tabs,
      quakeStore,
      terminalWatch: streams.terminalWatch,
      visibleKeyForTile: id => visible() ? tabs.selection.activeKeyForTile(id) : null,
      getActiveWorkspaceId: () => visible() ? 'ws' : null,
      getActiveQuakeKeyId: () => null,
      chatStore: createChatStore(),
      agentSessionStore: createAgentSessionStore(),
      agentInputQueueStore: createAgentInputQueueStore(),
      controlStore: createControlStore(),
      agentActivityStore: createAgentActivityStore(),
      repoGitStore: createRepoGitStore(),
      workerOnline: createWorkerOnlineStore(),
      settingsLoading: createLoadingSignal(),
    })
    return tabs
  })
  await flush()
  const level = (status: TerminalStatus, shellInstanceId: string) =>
    privateStream.onTerminalState!(create(TerminalStateLevelSchema, { terminalId: 't', status, shellInstanceId }), meta)
  const complete = (workerBootId: string) => privateStream.onBootstrapComplete!(create(WorkerBootstrapCompleteSchema, { workerBootId }), meta)
  privateStream.onSubscribed!()
  privateStream.onSnapshotStart!(false)
  level(TerminalStatus.READY, 'A')
  complete('one')
  const writes = vi.spyOn(stores.metadata, 'patchLiveStatus')
  const attach = async () => {
    opening.resolve({
      close: vi.fn(),
      update: vi.fn(),
      onEvent: (cb) => { emit = cb },
      onError: vi.fn(),
      onEnd: vi.fn(),
    })
    await flush()
  }
  return {
    opening,
    attach,
    level,
    complete,
    privateStream,
    setVisible,
    writes,
    status: () => stores.view.getTerminalTab('t')?.status,
    ack: (accepted: boolean) => emit(create(WatchEventsResponseSchema, {
      event: { case: 'updateAck', value: {
        updateId,
        terminalIds: accepted ? ['t'] : [],
        rejectedTerminals: accepted ? [] : [{ entityId: 't', reason: WatchRejectionReason.NOT_FOUND }],
      } },
    })),
    exit: (shellInstanceId: string) => emit(create(WatchEventsResponseSchema, {
      event: { case: 'terminalEvent', value: { terminalId: 't', shellInstanceId, event: { case: 'closed', value: {} } } },
    })),
    data: () => emit(create(WatchEventsResponseSchema, {
      event: { case: 'terminalEvent', value: { terminalId: 't', event: { case: 'data', value: { data: new Uint8Array([8]), endOffset: 1n, replayComplete: true } } } },
    })),
  }
}

describe('terminal watch interest', () => {
  it.each(['opening', 'attached', 'accepted'])('waits for trailing data while %s', async (phase) => {
    const s = await mount()
    if (phase !== 'opening')
      await s.attach()
    if (phase === 'accepted')
      s.ack(true)
    s.level(TerminalStatus.EXITED, 'A')
    if (phase === 'opening')
      await s.attach()
    s.data()
    expect(s.status()).toBe(TerminalStatus.READY)
    expect(s.writes).not.toHaveBeenCalled()
    s.exit('A')
    s.exit('A')
    expect(s.status()).toBe(TerminalStatus.EXITED)
    expect(s.writes).toHaveBeenCalledTimes(1)
  })

  it.each(['failure', 'rejection', 'removal'])('releases a deferred exit on %s', async (reason) => {
    const s = await mount()
    s.level(TerminalStatus.EXITED, 'A')
    expect(s.status()).toBe(TerminalStatus.READY)
    if (reason === 'failure') {
      s.opening.reject(new Error('open failed'))
    }
    else {
      await s.attach()
      if (reason === 'rejection')
        s.ack(false)
      else
        s.setVisible(false)
    }
    await flush()
    expect(s.status()).toBe(TerminalStatus.EXITED)
    expect(s.writes).toHaveBeenCalledTimes(1)
  })

  it('keeps a deferred exit when a resumed private snapshot omits the unchanged shell', async () => {
    const s = await mount()
    await s.attach()
    s.ack(true)
    s.level(TerminalStatus.EXITED, 'A')
    s.privateStream.onSubscribed!()
    s.privateStream.onSnapshotStart!(true)
    s.complete('one')
    s.setVisible(false)
    await flush()
    expect(s.status()).toBe(TerminalStatus.EXITED)
  })

  it('keeps the new shell ready after an old exit and retirement', async () => {
    const s = await mount()
    await s.attach()
    s.ack(true)
    s.level(TerminalStatus.EXITED, 'A')
    s.level(TerminalStatus.READY, 'B')
    s.exit('A')
    s.setVisible(false)
    expect(s.status()).toBe(TerminalStatus.READY)
  })

  it.each([false, true])('consumes early drain evidence across a matching READY of %s', async (ready) => {
    const s = await mount()
    await s.attach()
    s.exit('B')
    expect(s.status()).toBe(TerminalStatus.READY)
    if (ready)
      s.level(TerminalStatus.READY, 'B')
    s.level(TerminalStatus.EXITED, 'B')
    expect(s.status()).toBe(TerminalStatus.EXITED)
    expect(s.writes).toHaveBeenCalledTimes(1)
  })

  it('requires an authoritative exit for an unknown shell after restart', async () => {
    const s = await mount()
    await s.attach()
    s.privateStream.onSubscribed!()
    s.privateStream.onSnapshotStart!(false)
    s.level(TerminalStatus.READY, 'B')
    s.complete('two')
    s.exit('')
    expect(s.status()).toBe(TerminalStatus.READY)
    s.level(TerminalStatus.EXITED, '')
    expect(s.status()).toBe(TerminalStatus.EXITED)
  })
})
