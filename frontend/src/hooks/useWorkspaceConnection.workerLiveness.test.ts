import type { MessageInitShape } from '@bufbuild/protobuf'
import type { TerminalEventSchema, WatchEventsResponse } from '~/generated/proto/leapmux/v1/watch_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WatchEventsResponseSchema } from '~/generated/proto/leapmux/v1/watch_pb'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { useWorkspaceConnection } from '~/hooks/useWorkspaceConnection'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { terminalDisplayStatus } from '~/stores/tab.helpers'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestQuakeStore, createTestTabStores } from '~/test-support/tabStores'
import { testWatchStreams } from '~/test-support/watchEvents'

vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  return {
    ...actual,
    workerAgent: {
      ...actual.workerAgent,
      listAgentMessages: vi.fn().mockResolvedValue({ messages: [], hasMore: false }),
    },
    channelManager: {
      getOrOpenChannel: vi.fn().mockResolvedValue('ch-1'),
      hasOpenChannelForWorker: vi.fn().mockReturnValue(true),
      fatalCloseInfo: vi.fn(() => null),
    },
  }
})

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
  showInfoToast: vi.fn(),
  showWarnToastUnlessDisconnected: vi.fn(),
}))

vi.mock('~/hooks/useWatchEventsStreams', async () => {
  const { testWatchStreams } = await import('~/test-support/watchEvents')
  return { useWatchEventsStreams: testWatchStreams.useWatchEventsStreams }
})

const terminalView = vi.hoisted(() => ({
  instances: new Map<string, object>(),
}))

vi.mock('~/components/terminal/TerminalView', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/terminal/TerminalView')>()
  return {
    ...actual,
    getTerminalInstance: (id: string) => terminalView.instances.get(id),
  }
})

beforeEach(() => {
  testWatchStreams.reset()
  terminalView.instances.clear()
})

const WS = 'ws-worker-liveness'
const WORKER = 'w-1'
const OTHER_WORKER = 'w-2'

const deliverWatchEvent = testWatchStreams.deliverFor(WORKER)

function mount(place: { type: TabType, id: string, workerId: string, meta: Record<string, unknown> }[]) {
  const harness = installTestLayoutBridge({ workspaceId: WS })
  const stores = createTestTabStores(WS)
  const agentActivityStore = createAgentActivityStore()
  const forget = vi.spyOn(agentActivityStore, 'forget')
  const { workerOnline } = stores
  let position = 0
  for (const tab of place) {
    position += 1
    addTestTab({
      type: tab.type,
      id: tab.id,
      tileId: harness.rootTileId,
      position: `p${position}`,
      workerId: tab.workerId,
    })
    stores.metadata.patch(tab.id, tab.meta)
  }
  let dispose!: () => void
  const connection = createRoot((d) => {
    dispose = d
    const repoGitStore = createRepoGitStore()
    return useWorkspaceConnection({
      workerOnline,
      chatStore: createChatStore(),
      agentInputQueueStore: createAgentInputQueueStore(),
      view: stores.view,
      metadata: stores.metadata,
      visibleKeyForTile: (tileId: string) => stores.selection.activeKeyForTile(tileId),
      controlStore: createControlStore(),
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore,
      repoGitStore,
      quakeStore: createTestQuakeStore(),
      getActiveQuakeKeyId: () => null,
      settingsLoading: createLoadingSignal(),
      getActiveWorkspaceId: () => WS,
    })
  })
  return {
    ...stores,
    connection,
    dispose,
    forget,
    shown: (id: string) => terminalDisplayStatus(stores.view.getTerminalTab(id)!, workerOnline.isOnline),
  }
}

function terminalEvent(terminalId: string, event: NonNullable<MessageInitShape<typeof TerminalEventSchema>['event']>): WatchEventsResponse {
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'terminalEvent',
      value: { terminalId, event },
    },
  })
}

describe('useWorkspaceConnection worker liveness', () => {
  it('forwards reconnectNow to useWatchEventsStreams', () => {
    const s = mount([])
    try {
      s.connection.reconnectNow(WORKER)
      expect(testWatchStreams.reconnectNow).toHaveBeenCalledExactlyOnceWith(WORKER)
    }
    finally {
      s.dispose()
    }
  })

  it('does not run the offline sweep again for a workerOnline report that changes nothing', () => {
    const s = mount([
      {
        type: TabType.AGENT,
        id: 'a-offline',
        workerId: OTHER_WORKER,
        meta: { agentStatus: AgentStatus.ACTIVE },
      },
    ])
    s.workerOnline.setOnline(OTHER_WORKER, false)
    expect(s.forget, 'the sweep clears the agent of the offline worker').toHaveBeenCalledExactlyOnceWith('a-offline')

    s.workerOnline.setOnline(WORKER, true)
    s.workerOnline.setOnline(OTHER_WORKER, false)

    expect(s.forget, 'neither report changed which workers are offline').toHaveBeenCalledOnce()
    s.dispose()
  })

  it('restores unchanged agent status on reconnect without another level', () => {
    const s = mount([{ type: TabType.AGENT, id: 'active', workerId: WORKER, meta: { agentStatus: AgentStatus.ACTIVE } }])
    try {
      s.workerOnline.setOnline(WORKER, false)
      expect(s.view.getAgentTab('active')?.agentStatus).toBe(AgentStatus.INACTIVE)
      s.workerOnline.setOnline(WORKER, true)
      expect(s.view.getAgentTab('active')?.agentStatus).toBe(AgentStatus.ACTIVE)
    }
    finally {
      s.dispose()
    }
  })

  it('runs the offline sweep for a second worker that goes offline', () => {
    const s = mount([
      {
        type: TabType.AGENT,
        id: 'a-1',
        workerId: WORKER,
        meta: { agentStatus: AgentStatus.ACTIVE },
      },
      {
        type: TabType.AGENT,
        id: 'a-2',
        workerId: OTHER_WORKER,
        meta: { agentStatus: AgentStatus.ACTIVE },
      },
    ])
    s.workerOnline.setOnline(OTHER_WORKER, false)
    s.workerOnline.setOnline(WORKER, false)

    expect(s.view.getAgentTab('a-1')?.agentStatus).toBe(AgentStatus.INACTIVE)
    expect(s.view.getAgentTab('a-2')?.agentStatus).toBe(AgentStatus.INACTIVE)
    s.dispose()
  })

  it('shows DISCONNECTED for READY terminals while offline and READY again when workerOnline recovers', () => {
    const s = mount([
      {
        type: TabType.TERMINAL,
        id: 't-ready',
        workerId: WORKER,
        meta: { hydrated: true, terminalStatus: TerminalStatus.READY },
      },
      {
        type: TabType.TERMINAL,
        id: 't-exited',
        workerId: WORKER,
        meta: { hydrated: true, terminalStatus: TerminalStatus.EXITED },
      },
    ])
    s.workerOnline.setOnline(WORKER, false)
    expect(s.shown('t-ready')).toBe(TERMINAL_DISCONNECTED)
    expect(s.shown('t-exited')).toBe(TerminalStatus.EXITED)

    s.workerOnline.setOnline(WORKER, true)
    expect(s.shown('t-ready')).toBe(TerminalStatus.READY)
    expect(s.shown('t-exited')).toBe(TerminalStatus.EXITED)
    s.dispose()
  })

  it('shows READY for a READY after EXITED on FULL WatchEvents, and a following closed moves the tab to EXITED', () => {
    const s = mount([
      {
        type: TabType.TERMINAL,
        id: 't-exited',
        workerId: WORKER,
        meta: { hydrated: true, terminalStatus: TerminalStatus.EXITED },
      },
    ])

    deliverWatchEvent(terminalEvent('t-exited', {
      case: 'statusChange',
      value: { status: TerminalStatus.READY },
    }))
    expect(s.shown('t-exited')).toBe(TerminalStatus.READY)

    deliverWatchEvent(terminalEvent('t-exited', {
      case: 'closed',
      value: { exitCode: 0 },
    }))
    expect(s.shown('t-exited')).toBe(TerminalStatus.EXITED)
    s.dispose()
  })
})
