import type { WatchEventsHandle } from '~/api/workerRpc'
import type { WatchEventsResponse } from '~/generated/proto/leapmux/v1/watch_pb'
import type { OpenWorkerPrivateEventStreamOpts } from '~/lib/workerPrivateEvents'
import { create } from '@bufbuild/protobuf'
import { render, waitFor } from '@solidjs/testing-library'
import { createComponent, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { watchEventsViaChannel, workerTerminal } from '~/api/workerRpc'
import { useWorkerPrivateStreams } from '~/components/shell/useWorkerPrivateStreams'
import { disposeTerminalInstance, getTerminalInstance, TerminalView } from '~/components/terminal/TerminalView'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ListTerminalsResponseSchema, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WatchEventsResponseSchema, WatchRejectionReason } from '~/generated/proto/leapmux/v1/watch_pb'
import { TerminalStateLevelSchema, TerminalStateRemovedSchema, WorkerBootstrapCompleteSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { getLayoutBridge, setLayoutBridge } from '~/lib/layout'
import { openWorkerPrivateEventStream } from '~/lib/workerPrivateEvents'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { createQuakeTerminalStore, quakeKeyId } from '~/stores/quakeTerminal.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { deferred, flush } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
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
const quakeKey = { workerId: 'w', workingDir: '/repo' }
let dispose: () => void
afterEach(() => {
  dispose()
  setLayoutBridge(null)
  vi.restoreAllMocks()
})

async function mount(isQuake = false) {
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
    const [quakeStoreRef, setQuakeStoreRef] = createSignal<ReturnType<typeof createQuakeTerminalStore>>()
    const tabs = createTestTabStores('ws', () => quakeStoreRef()?.detachedTerminals() ?? [])
    const placedId = isQuake ? 'owner' : 't'
    addTestTab({ id: placedId, type: TabType.TERMINAL, tileId: harness.rootTileId, workerId: 'w' })
    tabs.selection.setActiveById(TabType.TERMINAL, placedId)
    if (isQuake)
      tabs.metadata.patch(placedId, { workingDir: quakeKey.workingDir })
    const quakeStore = createQuakeTerminalStore({
      metadata: tabs.metadata,
      tabForKey: key => tabs.view.findTabInWorkingDir(key.workerId, key.workingDir),
      closeDelayMs: () => 0,
      isWorkspaceMutatable: () => true,
    })
    setQuakeStoreRef(() => quakeStore)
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
      visibleKeyForTile: id => visible() && !isQuake ? tabs.selection.activeKeyForTile(id) : null,
      getActiveWorkspaceId: () => visible() ? 'ws' : null,
      getActiveQuakeKeyId: () => isQuake ? quakeKeyId(quakeKey) : null,
      chatStore: createChatStore(),
      agentSessionStore: createAgentSessionStore(),
      agentInputQueueStore: createAgentInputQueueStore(),
      controlStore: createControlStore(),
      agentActivityStore: createAgentActivityStore(),
      repoGitStore: createRepoGitStore(),
      workerOnline: createWorkerOnlineStore(),
      settingsLoading: createLoadingSignal(),
    })
    return { ...tabs, quakeStore }
  })
  if (isQuake) {
    vi.spyOn(workerTerminal, 'listTerminals').mockResolvedValueOnce(create(ListTerminalsResponseSchema, {
      terminals: [{ terminalId: 't', status: TerminalStatus.READY, quake: true, workingDir: quakeKey.workingDir }],
    }))
    await stores.quakeStore.open(stores.view.getTerminalTab('owner')!)
  }
  await flush()
  const level = (status: TerminalStatus, shellInstanceId: string) =>
    privateStream.onTerminalState!(create(TerminalStateLevelSchema, {
      terminalId: 't',
      status,
      shellInstanceId,
      isQuake,
    }), meta)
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
    quakeStore: stores.quakeStore,
    level,
    complete,
    privateStream,
    setVisible,
    writes,
    terminal: () => stores.view.getTerminalTab('t'),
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
    replayExit: (shellInstanceId: string) => emit(create(WatchEventsResponseSchema, {
      event: { case: 'terminalEvent', value: {
        terminalId: 't',
        shellInstanceId,
        event: { case: 'statusChange', value: { status: TerminalStatus.EXITED } },
      } },
    })),
    data: (text: string, options = { isSnapshot: false, replayComplete: true }) => {
      const data = new TextEncoder().encode(text)
      emit(create(WatchEventsResponseSchema, {
        event: { case: 'terminalEvent', value: {
          terminalId: 't',
          event: { case: 'data', value: { data, endOffset: BigInt(data.length), ...options } },
        } },
      }))
    },
  }
}

function renderTerminal(s: Awaited<ReturnType<typeof mount>>) {
  // happy-dom has no canvas renderer. xterm measures each glyph before
  // it writes to the real terminal buffer.
  vi.stubGlobal('OffscreenCanvas', class {
    getContext() {
      return { measureText: () => ({ width: 8 }) }
    }
  })
  onTestFinished(() => {
    vi.unstubAllGlobals()
  })
  const { unmount } = render(() => createComponent(PreferencesProvider, {
    get children() {
      return createComponent(TerminalView, {
        get terminals() {
          const tab = s.terminal()
          return tab ? [tab] : []
        },
        isWorkerStreamOnline: () => true,
        activeTerminalId: 't',
        visible: true,
        tileFocused: false,
        presenceActive: false,
        onInput: vi.fn(),
        onResize: vi.fn(),
        onContentReady: vi.fn(),
      })
    },
  }))
  onTestFinished(() => {
    unmount()
    disposeTerminalInstance('t', { captureScreen: false })
  })
}

describe('terminal watch interest', () => {
  it.each(['opening', 'attached', 'accepted'])('waits for trailing data while %s', async (phase) => {
    const s = await mount()
    renderTerminal(s)
    if (phase !== 'opening')
      await s.attach()
    if (phase === 'accepted')
      s.ack(true)
    s.level(TerminalStatus.EXITED, 'A')
    if (phase === 'opening')
      await s.attach()
    s.data('trailing output')
    await waitFor(() => {
      const buffer = getTerminalInstance('t')?.terminal.buffer.active
      expect(buffer?.getLine(0)?.translateToString(true)).toBe('trailing output')
    })
    expect(s.status()).toBe(TerminalStatus.READY)
    expect(s.writes).not.toHaveBeenCalled()
    s.exit('A')
    s.exit('A')
    expect(s.status()).toBe(TerminalStatus.EXITED)
    expect(s.writes).toHaveBeenCalledTimes(1)
  })

  it.each(['early close', 'private removal', 'both'])('keeps the Quake screen until replay completes after %s', async (kind) => {
    const s = await mount(true)
    renderTerminal(s)
    await s.attach()
    const instance = getTerminalInstance('t')!
    const contents: string[] = []
    const dispose = instance.dispose.bind(instance)
    vi.spyOn(instance, 'dispose').mockImplementation(() => {
      contents.push(instance.terminal.buffer.active.getLine(0)!.translateToString(true))
      dispose()
    })
    if (kind !== 'private removal')
      s.exit('A')
    if (kind !== 'early close')
      s.privateStream.onTerminalRemoved!(create(TerminalStateRemovedSchema, { terminalId: 't', isQuake: true, exitedShellId: 'A' }), meta)
    s.ack(true)
    expect(s.quakeStore.entryForTerminal('t')?.open).toBe(true)
    s.data('last screen', { isSnapshot: true, replayComplete: true })
    if (kind === 'private removal') {
      expect(s.quakeStore.entryForTerminal('t')?.open).toBe(true)
      s.exit('A')
    }
    await waitFor(() => expect(contents).toEqual(['last screen']))
  })

  it.each(['explicit', 'rejected'])('releases a Quake removal on %s close or watch rejection', async (kind) => {
    const s = await mount(true)
    await s.attach()
    s.privateStream.onTerminalRemoved!(create(TerminalStateRemovedSchema, {
      terminalId: 't',
      isQuake: true,
      exitedShellId: kind === 'explicit' ? '' : 'A',
    }), meta)
    if (kind === 'rejected') {
      expect(s.quakeStore.entryForTerminal('t')?.open).toBe(true)
      s.ack(false)
    }
    expect(s.quakeStore.entryForTerminal('t')).toBeUndefined()
  })

  it.each([
    { kind: 'live data and close', isSnapshot: false, replayComplete: false },
    { kind: 'snapshot and replayed exit', isSnapshot: true, replayComplete: true },
  ])('parses $kind before disposing a Quake terminal with reduced motion', async ({ isSnapshot, replayComplete }) => {
    const s = await mount(true)
    renderTerminal(s)
    await s.attach()
    s.ack(true)
    s.level(TerminalStatus.EXITED, 'A')
    expect(s.quakeStore.entryForTerminal('t')?.open).toBe(true)

    const instance = getTerminalInstance('t')!
    const dispose = instance.dispose.bind(instance)
    const contentsAtDisposal: Array<string | undefined> = []
    vi.spyOn(instance, 'dispose').mockImplementation(() => {
      contentsAtDisposal.push(instance.terminal.buffer.active.getLine(0)?.translateToString(true))
      dispose()
    })

    if (!replayComplete)
      s.data('')
    s.data('trailing output', { isSnapshot, replayComplete })
    if (isSnapshot)
      s.replayExit('A')
    else
      s.exit('A')

    await waitFor(() => expect(s.quakeStore.entryForTerminal('t')).toBeUndefined())
    expect(contentsAtDisposal).toEqual(['trailing output'])
    expect(getTerminalInstance('t')).toBeUndefined()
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

  it.each([TerminalStatus.STARTING, TerminalStatus.EXITED])('keeps drain evidence for a replacement while the prior shell has status %s', async (status) => {
    const s = await mount()
    await s.attach()
    s.ack(true)
    if (status === TerminalStatus.EXITED) {
      s.level(TerminalStatus.EXITED, 'A')
      s.exit('A')
    }
    else {
      s.level(TerminalStatus.STARTING, '')
    }
    expect(s.status()).toBe(status)
    s.writes.mockClear()

    s.exit('B')
    expect(s.status()).toBe(status)
    s.level(TerminalStatus.READY, 'B')
    s.level(TerminalStatus.EXITED, 'B')
    expect(s.status()).toBe(TerminalStatus.EXITED)
    expect(s.writes).toHaveBeenCalledTimes(1)
  })

  it('keeps early drain evidence for the shell confirmed by a replacement Worker snapshot', async () => {
    const s = await mount()
    await s.attach()
    s.ack(true)
    s.privateStream.onSubscribed!()
    s.privateStream.onSnapshotStart!(false)
    s.exit('B')
    s.level(TerminalStatus.READY, 'B')
    s.complete('two')
    expect(s.status()).toBe(TerminalStatus.READY)

    s.level(TerminalStatus.EXITED, 'B')
    expect(s.status()).toBe(TerminalStatus.EXITED)
    expect(s.writes).toHaveBeenCalledTimes(1)
  })

  it('consumes early drain evidence for an unknown shell in a full private snapshot', async () => {
    const s = await mount()
    await s.attach()
    s.ack(true)
    s.exit('')
    expect(s.status()).toBe(TerminalStatus.READY)

    s.privateStream.onSubscribed!()
    s.privateStream.onSnapshotStart!(false)
    s.level(TerminalStatus.EXITED, '')
    expect(s.status()).toBe(TerminalStatus.EXITED)
    expect(s.writes).toHaveBeenCalledTimes(1)

    s.complete('one')
    s.setVisible(false)
    expect(s.writes).toHaveBeenCalledTimes(1)
  })

  it('discards early drain evidence for an unknown shell after a Worker boot change', async () => {
    const s = await mount()
    await s.attach()
    s.ack(true)
    s.exit('')
    s.privateStream.onSubscribed!()
    s.privateStream.onSnapshotStart!(false)
    s.level(TerminalStatus.STARTING, '')
    s.complete('two')

    s.level(TerminalStatus.EXITED, '')
    expect(s.status()).toBe(TerminalStatus.STARTING)
    s.exit('')
    expect(s.status()).toBe(TerminalStatus.EXITED)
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
