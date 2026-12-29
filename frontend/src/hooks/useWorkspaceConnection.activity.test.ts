import type { MessageInitShape } from '@bufbuild/protobuf'
import type { WatchEventsResponse } from '~/generated/proto/leapmux/v1/watch_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { MESSAGE_METADATA_FIELD } from '~/generated/contracts/worker-vocab'
import { AgentChatMessageSchema, AgentProvider, AgentStatus, AvailableOptionGroupSchema, ContentCompression, ControlResponseState, LandmarkKind, MessageSource, PermissionPresetKind, PermissionPresetSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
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
      listAgentLandmarks: vi.fn().mockResolvedValue({ landmarks: [] }),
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

const WS = 'ws-full-dispatch'
const WORKER = 'w-1'

const deliverWatchEvent = testWatchStreams.deliverFor(WORKER)

function mountConnection(initialStatus: AgentStatus = AgentStatus.ACTIVE) {
  const harness = installTestLayoutBridge({ workspaceId: WS })
  const { view, metadata, selection } = createTestTabStores(WS)
  const activity = createAgentActivityStore()
  const controlStore = createControlStore()
  const settingsLoading = createLoadingSignal()

  addTestTab({
    type: TabType.AGENT,
    id: 'a1',
    tileId: harness.rootTileId,
    position: 'p1',
    workerId: WORKER,
  })
  metadata.patch('a1', { agentStatus: initialStatus, agentProvider: AgentProvider.CLAUDE_CODE })
  selection.setActiveById(TabType.AGENT, 'a1')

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
      controlStore,
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore: activity,
      repoGitStore: createRepoGitStore(),
      quakeStore: createTestQuakeStore(),
      getActiveQuakeKeyId: () => null,
      settingsLoading,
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
    view,
    metadata,
    activity,
    controlStore,
    settingsLoading,
  }
}

function agentEvent(agentId: string, event: NonNullable<MessageInitShape<typeof AgentEventSchema>['event']>, replay = false): WatchEventsResponse {
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'agentEvent',
      value: create(AgentEventSchema, {
        agentId,
        event,
        ...(replay
          ? {
              replay: { replayId: 1n, agentId },
            }
          : {}),
      }),
    },
  })
}

function controlResponseMessage(requestId: string, claimToken: string, seq: bigint) {
  const supplemental = JSON.stringify({
    metadata: {
      [MESSAGE_METADATA_FIELD.ControlRequestID]: requestId,
      [MESSAGE_METADATA_FIELD.ControlRequestClaimToken]: claimToken,
    },
    provider: { tool_name: 'Bash' },
  })
  return create(AgentChatMessageSchema, {
    id: `msg-${seq}`,
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'control_response',
      response: { request_id: requestId },
    })),
    contentCompression: ContentCompression.NONE,
    supplementalContent: new TextEncoder().encode(supplemental),
    supplementalContentCompression: ContentCompression.NONE,
    agentProvider: AgentProvider.CLAUDE_CODE,
    landmarkKind: LandmarkKind.CONTROL_RESPONSE,
    seq,
  })
}

describe('useWorkspaceConnection FULL WatchEvents dispatch', () => {
  it('applies optionGroupsChanged on FULL WatchEvents without modifying agentStatus', () => {
    const { dispose, view, metadata } = mountConnection(AgentStatus.INACTIVE)

    deliverWatchEvent(agentEvent('a1', {
      case: 'optionGroupsChanged',
      value: {
        optionGroups: [
          create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'claude-opus-4-6' }),
        ],
        permissionPresets: [
          create(PermissionPresetSchema, {
            kind: PermissionPresetKind.BYPASS,
            options: { permissionMode: 'bypassPermissions' },
          }),
        ],
        pendingPermissionPreset: PermissionPresetKind.BYPASS,
      },
    }))

    expect(view.getAgentTab('a1')?.optionValues?.model).toBe('claude-opus-4-6')
    expect(view.getAgentTab('a1')?.permissionPresets).toHaveLength(1)
    expect(metadata.get('a1')?.pendingPermissionPreset).toBe(PermissionPresetKind.BYPASS)
    expect(view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
    dispose()
  })

  it('does not infer INACTIVE -> ACTIVE status from live agent messages', () => {
    const { dispose, view, metadata } = mountConnection(AgentStatus.INACTIVE)
    const epochBefore = metadata.liveStatusEpoch('a1')

    deliverWatchEvent(agentEvent('a1', {
      case: 'agentMessage',
      value: create(AgentChatMessageSchema, {
        id: 'm1',
        source: MessageSource.AGENT,
        content: new TextEncoder().encode(JSON.stringify({
          type: 'assistant',
          message: {
            content: [
              { type: 'text', text: 'hi' },
            ],
          },
        })),
        contentCompression: ContentCompression.NONE,
        agentProvider: AgentProvider.CLAUDE_CODE,
        seq: 1n,
      }),
    }))

    expect(view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
    expect(metadata.liveStatusEpoch('a1')).toBe(epochBefore)
    dispose()
  })

  it('retires a matching DELIVERED control card when LANDMARK_KIND_CONTROL_RESPONSE arrives', () => {
    const { dispose, controlStore } = mountConnection()
    controlStore.addRequest('a1', {
      requestId: 'req-1',
      agentId: 'a1',
      prompt: {
        kind: 'permission',
        permission: { options: [] },
      },
      editorRole: 'none',
      payload: { tool_name: 'Bash' },
      claimToken: 'claim-1',
      responseState: ControlResponseState.DELIVERED,
    })
    controlStore.addRequest('a1', {
      requestId: 'req-2',
      agentId: 'a1',
      prompt: {
        kind: 'permission',
        permission: { options: [] },
      },
      editorRole: 'none',
      payload: { tool_name: 'Edit' },
      claimToken: 'claim-2',
      responseState: ControlResponseState.READY,
    })

    // Non-DELIVERED request is left alone.
    deliverWatchEvent(agentEvent('a1', {
      case: 'agentMessage',
      value: controlResponseMessage('req-2', 'claim-2', 1n),
    }))
    expect(controlStore.getRequests('a1').map(r => r.requestId)).toEqual(['req-1', 'req-2'])

    // Matching DELIVERED request is retired.
    deliverWatchEvent(agentEvent('a1', {
      case: 'agentMessage',
      value: controlResponseMessage('req-1', 'claim-1', 2n),
    }))
    expect(controlStore.getRequests('a1').map(r => r.requestId)).toEqual(['req-2'])
    dispose()
  })

  it('delegates control-response retirement to controlStore.retireDeliveredRequest', () => {
    const { dispose, controlStore } = mountConnection()
    const retire = vi.spyOn(controlStore, 'retireDeliveredRequest')

    deliverWatchEvent(agentEvent('a1', {
      case: 'agentMessage',
      value: controlResponseMessage('req-9', 'claim-9', 5n),
    }))

    expect(retire).toHaveBeenCalledExactlyOnceWith('a1', 'req-9', 'claim-9')
    dispose()
  })
})
