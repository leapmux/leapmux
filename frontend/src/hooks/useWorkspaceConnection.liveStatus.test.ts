import type { MessageInitShape } from '@bufbuild/protobuf'
import type { TerminalEventSchema, WatchEventsResponse } from '~/generated/proto/leapmux/v1/watch_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentChatMessageSchema, AgentProvider, AgentStatus, AvailableOptionGroupSchema, ContentCompression, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { AgentEventSchema, WatchAgentEntrySchema, WatchEventsResponseSchema, WatchReplayMode } from '~/generated/proto/leapmux/v1/watch_pb'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { useWorkspaceConnection } from '~/hooks/useWorkspaceConnection'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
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

beforeEach(() => {
  testWatchStreams.reset()
})

const WS = 'ws-live-status'
const WORKER = 'w-1'

const deliverWatchEvent = testWatchStreams.deliverFor(WORKER)

function mountConnection(initial: AgentStatus) {
  const harness = installTestLayoutBridge({ workspaceId: WS })
  const { view, metadata, selection } = createTestTabStores(WS)
  addTestTab({
    type: TabType.AGENT,
    id: 'a1',
    tileId: harness.rootTileId,
    position: 'p1',
    workerId: WORKER,
  })
  metadata.patch('a1', { agentStatus: initial })

  let dispose!: () => void
  createRoot((d) => {
    dispose = d
    useWorkspaceConnection({
      workerOnline: createWorkerOnlineStore(),
      chatStore: createChatStore(),
      agentInputQueueStore: createAgentInputQueueStore(),
      view,
      metadata,
      visibleKeyForTile: (tileId: string) => selection.activeKeyForTile(tileId),
      controlStore: createControlStore(),
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore: createAgentActivityStore(),
      repoGitStore: createRepoGitStore(),
      quakeStore: createTestQuakeStore(),
      getActiveQuakeKeyId: () => null,
      settingsLoading: createLoadingSignal(),
      getActiveWorkspaceId: () => WS,
    })
  })
  testWatchStreams.getOptions().onReplayRequested?.(WORKER, 1n, [
    create(WatchAgentEntrySchema, {
      agentId: 'a1',
      replay: WatchReplayMode.LATEST,
      cursorSeq: 0n,
      replayId: 1n,
    }),
  ], new Map([
    ['a1', 'a1'],
  ]), new Map([['a1', new AbortController().signal]]))
  return {
    dispose,
    status: () => view.getAgentTab('a1')?.agentStatus,
    epoch: () => metadata.liveStatusEpoch('a1'),
    catalogEpoch: () => metadata.liveCatalogEpoch('a1'),
  }
}

function agentEvent(event: NonNullable<MessageInitShape<typeof AgentEventSchema>['event']>, replay = false): WatchEventsResponse {
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'agentEvent',
      value: create(AgentEventSchema, {
        agentId: 'a1',
        event,
        ...(replay
          ? {
              replay: { replayId: 1n, agentId: 'a1' },
            }
          : {}),
      }),
    },
  })
}

describe('useWorkspaceConnection live catalog writers', () => {
  const catalog = () => [
    create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'opus' }),
  ]

  it('counts an optionGroupsChanged event as a catalog write and not a status write', () => {
    const { dispose, status, epoch, catalogEpoch } = mountConnection(AgentStatus.ACTIVE)

    deliverWatchEvent(agentEvent({
      case: 'optionGroupsChanged',
      value: {
        optionGroups: catalog(),
      },
    }))

    expect(status()).toBe(AgentStatus.ACTIVE)
    expect(epoch()).toBe(0)
    expect(catalogEpoch()).toBe(1)
    dispose()
  })

  it('does not count an empty optionGroupsChanged event', () => {
    const { dispose, epoch, catalogEpoch } = mountConnection(AgentStatus.ACTIVE)

    deliverWatchEvent(agentEvent({
      case: 'optionGroupsChanged',
      value: {
        optionGroups: [],
      },
    }))

    expect(epoch()).toBe(0)
    expect(catalogEpoch()).toBe(0)
    dispose()
  })

  it('does not revive an INACTIVE agent tab on a live agentMessage', () => {
    const { dispose, status, epoch } = mountConnection(AgentStatus.INACTIVE)

    deliverWatchEvent(agentEvent({
      case: 'agentMessage',
      value: create(AgentChatMessageSchema, {
        id: 'm1',
        source: MessageSource.AGENT,
        content: new TextEncoder().encode(JSON.stringify({
          type: 'assistant',
          message: { content: [] },
        })),
        contentCompression: ContentCompression.NONE,
        agentProvider: AgentProvider.CLAUDE_CODE,
        seq: 1n,
      }),
    }))

    expect(status()).toBe(AgentStatus.INACTIVE)
    expect(epoch()).toBe(0)
    dispose()
  })
})

function mountTerminalConnection(initial: TerminalStatus | undefined) {
  const harness = installTestLayoutBridge({ workspaceId: WS })
  const { view, metadata, selection } = createTestTabStores(WS)
  addTestTab({
    type: TabType.TERMINAL,
    id: 't1',
    tileId: harness.rootTileId,
    position: 'p1',
    workerId: WORKER,
  })
  if (initial !== undefined)
    metadata.patch('t1', { terminalStatus: initial })

  let dispose!: () => void
  createRoot((d) => {
    dispose = d
    useWorkspaceConnection({
      workerOnline: createWorkerOnlineStore(),
      chatStore: createChatStore(),
      agentInputQueueStore: createAgentInputQueueStore(),
      view,
      metadata,
      visibleKeyForTile: (tileId: string) => selection.activeKeyForTile(tileId),
      controlStore: createControlStore(),
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore: createAgentActivityStore(),
      repoGitStore: createRepoGitStore(),
      quakeStore: createTestQuakeStore(),
      getActiveQuakeKeyId: () => null,
      settingsLoading: createLoadingSignal(),
      getActiveWorkspaceId: () => WS,
    })
  })
  return {
    dispose,
    status: () => view.getTerminalTab('t1')?.status,
    epoch: () => metadata.liveStatusEpoch('t1'),
  }
}

function terminalEvent(event: NonNullable<MessageInitShape<typeof TerminalEventSchema>['event']>): WatchEventsResponse {
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'terminalEvent',
      value: { terminalId: 't1', event },
    },
  })
}

describe('useWorkspaceConnection live terminal status writers', () => {
  it('counts a statusChange event', () => {
    const { dispose, status, epoch } = mountTerminalConnection(TerminalStatus.STARTING)

    deliverWatchEvent(terminalEvent({
      case: 'statusChange',
      value: { status: TerminalStatus.READY },
    }))

    expect(status()).toBe(TerminalStatus.READY)
    expect(epoch()).toBe(1)
    dispose()
  })

  it('counts the close of a shell', () => {
    const { dispose, status, epoch } = mountTerminalConnection(TerminalStatus.READY)

    deliverWatchEvent(terminalEvent({
      case: 'closed',
      value: { exitCode: 0 },
    }))

    expect(status()).toBe(TerminalStatus.EXITED)
    expect(epoch()).toBe(1)
    dispose()
  })

  it('does not count a statusChange event that the tab refuses', () => {
    const { dispose, status, epoch } = mountTerminalConnection(TerminalStatus.READY)

    deliverWatchEvent(terminalEvent({
      case: 'statusChange',
      value: { status: TerminalStatus.STARTING },
    }))

    expect(status()).toBe(TerminalStatus.READY)
    expect(epoch()).toBe(0)
    dispose()
  })

  it('does not count a data frame', () => {
    const { dispose, epoch } = mountTerminalConnection(TerminalStatus.READY)

    deliverWatchEvent(terminalEvent({
      case: 'data',
      value: {
        data: new Uint8Array([65]),
        isSnapshot: false,
        endOffset: 1n,
      },
    }))

    expect(epoch()).toBe(0)
    dispose()
  })
})
