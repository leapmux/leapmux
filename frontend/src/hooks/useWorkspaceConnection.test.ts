import type { MessageInitShape } from '@bufbuild/protobuf'
import type { WatchEventsHandle } from '~/api/workerRpc'
import type { AgentChatMessage, AgentStatusChange, AvailableOptionGroup, ReconcileAgentMessagesResponse } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TerminalStatusChange } from '~/generated/proto/leapmux/v1/terminal_pb'
import type {
  AgentEvent,
  WatchEventsRequest,
  WatchEventsResponse,
} from '~/generated/proto/leapmux/v1/watch_pb'
import type { CatalogFallbackReceipt, PendingTerminalDataFrame } from '~/hooks/useWorkspaceConnection'
import type { AgentTab, FileTab, Tab, TerminalTab } from '~/stores/tab.types'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { watchEventsViaChannel, workerAgent, workerAgentInput } from '~/api/workerRpc'
import { useTabHydrators } from '~/components/shell/useTabHydrators'
import { CATCH_UP_GAP_LIMIT, LIVE_TAIL_MESSAGE_LIMIT, RETAINED_MESSAGE_LIMIT } from '~/generated/contracts/chat-history'
import { AgentActivityState, AgentBackgroundTaskSnapshotSchema, AgentChatMessageSchema, AgentInputKind, AgentInputQueuePauseReason, AgentInputQueueSnapshotSchema, AgentInputState, AgentProvider, AgentStartupPromptSchema, AgentStatus, AgentTodoSnapshotSchema, BackgroundTaskItemSchema, BackgroundTaskKind, BackgroundTaskStatus, ContentCompression, ControlResponseState, LandmarkKind, LandmarkSchema, ListAgentInputQueueResponseSchema, ListAgentMessagesResponseSchema, ListAgentsResponseSchema, ListLandmarksResponseSchema, MessageCompletion, MessagePageAnchor, MessageSource, ReconcileAgentMessagesResponseSchema, TodoItemSchema, TodoStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus, TerminalStatusChangeSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import {
  AgentEventSchema,
  ReplayFailure_Part,
  ReplayFailureReason,
  WatchEventsRequestSchema,
  WatchEventsResponseSchema,
  WatchRejectionReason,
  WatchReplayMode,
} from '~/generated/proto/leapmux/v1/watch_pb'
import { applyNotificationMetadata, applyPendingAxisSuppression, handleAgentInactive, handleAgentMessage, handleAgentSessionInfo, handleResultDivider, resolveSettingsTabFields, wireRateLimitUpdateFromSessionInfo, wireSessionInfoToUpdates } from '~/hooks/agentEvents'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { applyTerminalStatusChange, markTerminalExited } from '~/hooks/terminalEvents'
import { clearOfflineAgentState, collectOfflineAgents, enqueuePendingTerminalData, MAX_PENDING_TERMINAL_FRAMES, reconcileLaggingTails, useWorkspaceConnection } from '~/hooks/useWorkspaceConnection'
import { createVisibleTileSelection, isTabOnScreen } from '~/hooks/watchPlan'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError, channelNotOpenError } from '~/lib/channelError'
import { parseMessageContent } from '~/lib/messageParser'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore, MAX_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { TERMINAL_LIVE_STATUS_FIELDS } from '~/stores/tab.helpers'
import { createTabMetadataStore } from '~/stores/tabMetadata.store'
import { emitRemoveTab } from '~/stores/tabOps'
import { deferred } from '~/test-support/async'
import { testControlRequest } from '~/test-support/controlRequests'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestQuakeStore, createTestTabStores } from '~/test-support/tabStores'
import { TEST_USER_ID } from '~/test-support/testAccount'

const recoveryBudget = vi.hoisted(() => ({ bytes: undefined as number | undefined }))
vi.mock('~/generated/contracts/wire', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/generated/contracts/wire')>()
  return {
    ...actual,
    get MAX_CONFIGURABLE_MESSAGE_SIZE() { return recoveryBudget.bytes ?? actual.MAX_CONFIGURABLE_MESSAGE_SIZE },
  }
})

vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  return {
    ...actual,
    watchEventsViaChannel: vi.fn(),
    workerAgentInput: { listAgentInputQueue: vi.fn() },
    workerAgent: {
      ...actual.workerAgent,
      // The active agent triggers a history request. Stub that request so each test controls its
      // failure without opening a real channel.

      listAgentMessages: vi.fn(),
      reconcileAgentMessages: vi.fn(),
    },
    // Keep handshake and relay refusal under test control.
    channelManager: {
      getOrOpenChannel: vi.fn().mockResolvedValue('ch-1'),
      hasOpenChannelForWorker: vi.fn().mockReturnValue(true),
      // useWatchEventsStreams checks the relay before it schedules a reconnect. Return null unless a
      // test supplies a fatal refusal.

      fatalCloseInfo: vi.fn(() => null),
      onFatalClose: vi.fn(() => () => {}),
    },
  }
})

/** Retain every user notification, regardless of the helper that supplies it. */
const mockShowWarnToast = vi.fn()
const mockToastHost = vi.fn((element: HTMLElement) => {
  const mounted = element.cloneNode(true) as HTMLElement
  document.body.appendChild(mounted)
  return mounted
})
let previousToastHost: Window['ot'] | undefined

vi.mock('~/components/common/Toast', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/common/Toast')>()
  return {
    ...actual,
    showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
    showInfoToast: vi.fn(),
    showWarnToastUnlessDisconnected: (message: string, err: unknown) => {
      const previousCalls = mockToastHost.mock.calls.length
      actual.showWarnToastUnlessDisconnected(message, err)
      if (mockToastHost.mock.calls.length > previousCalls)
        mockShowWarnToast(message, err)
    },
  }
})

beforeEach(() => {
  vi.mocked(workerAgent.reconcileAgentMessages).mockReset().mockImplementation(async (_workerId, request) =>
    create(ReconcileAgentMessagesResponseSchema, { checkedMessages: request.retained?.length ?? 0 }))
  previousToastHost = window.ot
  mockToastHost.mockClear()
  window.ot = {
    toast: Object.assign(() => {}, {
      el: mockToastHost,
      clear: () => {},
    }),
  }
})

afterEach(() => {
  if (previousToastHost === undefined)
    Reflect.deleteProperty(window, 'ot')
  else
    window.ot = previousToastHost
  for (const result of mockToastHost.mock.results) {
    if (result.type === 'return')
      result.value.remove()
  }
})

const WS = 'ws-test'

/** The tool-progress tests address two tool_use rows from one provider session. */
const TOOL_A = { spanId: 'toolu_A', agentSessionId: 'sess-1' }
const TOOL_B = { spanId: 'toolu_B', agentSessionId: 'sess-1' }

let nextPosition = 0

/**
 * A joined tab requires placement and metadata. addAgent creates its placement and writes its
 * metadata. The tests read the joined view and update worker fields through metadata.
 */
function makeTabStores(workspaceId = WS) {
  const harness = installTestLayoutBridge({ workspaceId })
  const publisher = createCanonicalTabPublisher(harness)
  const stores = createTestTabStores(workspaceId)
  return {
    ...stores,
    rootTileId: harness.rootTileId,
    seedWorkspace(workspaceId: string, rootTileId: string) {
      return seedWorkspace(harness, workspaceId, rootTileId)
    },
    /** Place an agent and write its metadata. Select its tab unless activate is false. */
    addAgent(id: string, meta: Record<string, unknown> = {}, opts: { tileId?: string, activate?: boolean } = {}) {
      nextPosition += 1
      const nativeRootAgentId = meta.rootAgentId ?? meta.parentAgentId
      publisher.publish(TabType.AGENT, id, {
        tileId: opts.tileId ?? harness.rootTileId,
        position: `p${nextPosition}`,
        workerId: (meta.workerId as string | undefined) ?? '',
        ...(typeof nativeRootAgentId === 'string' && typeof meta.parentAgentId === 'string' && { nativeRootAgentId }),
      })
      if (Object.keys(meta).length > 0)
        stores.metadata.patch(id, meta)
      if (opts.activate !== false)
        stores.selection.setActiveById(TabType.AGENT, id)
    },
    /** Place a terminal and write its metadata. Select its tab. */
    addTerminal(id: string, meta: Record<string, unknown> = {}) {
      nextPosition += 1
      addTestTab({
        type: TabType.TERMINAL,
        id,
        tileId: harness.rootTileId,
        position: `p${nextPosition}`,
        workerId: '',
      })
      if (Object.keys(meta).length > 0)
        stores.metadata.patch(id, meta)
    },
  }
}

type TabStores = ReturnType<typeof makeTabStores>

/** Supply actual stores to each direct event handler. */
function handlerStores(tabs: TabStores, agentSessionStore = createAgentSessionStore()) {
  return {
    ...tabs,
    visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
    agentSessionStore,
    chatStore: createChatStore(),
    controlStore: createControlStore(),
    repoGitStore: createRepoGitStore(),
    getActiveWorkspaceId: () => WS,
  }
}

/**
 * The exit transition for a status test that sends no EXITED. It fails the
 * test, because only an EXITED status may reach the exit transition.
 */
function failOnExit(terminalId: string): never {
  throw new Error(`a status other than EXITED reached the exit transition of ${terminalId}`)
}

describe('background agent history trimming', () => {
  /**
   * Exercise the actual message handler. A tile can have a selected key that belongs to another
   * tab. Compare the exact agent key so background history still receives its size limit.
   */
  function makeTrimStores() {
    const tabs = makeTabStores()
    return {
      stores: {
        controlStore: createControlStore(),
        quakeStore: createTestQuakeStore(),
        getActiveQuakeKeyId: () => null,
        agentSessionStore: createAgentSessionStore(),
        agentActivityStore: createAgentActivityStore(),
        chatStore: createChatStore(),
        view: tabs.view,
        metadata: tabs.metadata,
        visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
        getActiveWorkspaceId: () => WS,
      },
      tabs,
    }
  }

  function makeUserMessage(id: string, seq: bigint) {
    return {
      id,
      source: MessageSource.USER,
      content: new TextEncoder().encode(JSON.stringify({ type: 'user', content: 'test' })),
      contentCompression: ContentCompression.NONE,
      seq,
      agentProvider: AgentProvider.CLAUDE_CODE,
    } as Parameters<ReturnType<typeof createChatStore>['addMessage']>[1]
  }

  /**
   * Fill the history to its limit. Deliver one additional row through the actual handler so it
   * decides whether to trim.
   */
  function overflowThroughHandler(
    stores: ReturnType<typeof makeTrimStores>['stores'],
    agentId: string,
    cap: number,
  ) {
    stores.chatStore.setMessages(agentId, Array.from({ length: cap }, (_, i) =>
      makeUserMessage(`m${i + 1}`, BigInt(i + 1))))
    handleAgentMessage(agentId, makeUserMessage(`m${cap + 1}`, BigInt(cap + 1)) as never, stores as never, 'live')
  }

  it('trims the selected agent when the phone hides its tile', () => {
    createRoot((dispose) => {
      const { stores, tabs } = makeTrimStores()
      tabs.addAgent('covered')
      overflowThroughHandler({ ...stores, visibleKeyForTile: () => null }, 'covered', MAX_BACKGROUND_CHAT_MESSAGES)
      expect(stores.chatStore.getMessages('covered')).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES)
      dispose()
    })
  })

  it('trims an agent the user is not looking at', () => {
    createRoot((dispose) => {
      const { stores, tabs } = makeTrimStores()
      tabs.addAgent('active-agent')
      tabs.addAgent('background-agent', {}, { activate: false })
      // The user selects active-agent. Both agents share the root tile.
      tabs.selection.setActiveById(TabType.AGENT, 'active-agent')

      overflowThroughHandler(stores, 'background-agent', MAX_BACKGROUND_CHAT_MESSAGES)

      const messages = stores.chatStore.getMessages('background-agent')
      expect(messages, 'the cap must actually bound the backlog').toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES)
      expect(messages[0]?.seq).toBe(2n)
      expect(messages.at(-1)?.seq).toBe(BigInt(MAX_BACKGROUND_CHAT_MESSAGES + 1))
      expect(stores.chatStore.hasOlderMessages('background-agent')).toBe(true)
      dispose()
    })
  })

  it('does not trim the agent that is active on its own tile', () => {
    createRoot((dispose) => {
      const { stores, tabs } = makeTrimStores()
      tabs.addAgent('active-agent')
      tabs.selection.setActiveById(TabType.AGENT, 'active-agent')

      overflowThroughHandler(stores, 'active-agent', MAX_BACKGROUND_CHAT_MESSAGES)

      const messages = stores.chatStore.getMessages('active-agent')
      expect(messages).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES + 1)
      expect(messages[0]?.seq).toBe(1n)
      dispose()
    })
  })

  it('does not trim a tab that is tile-active while another tab is workspace-active', () => {
    createRoot((dispose) => {
      const { stores, tabs } = makeTrimStores()
      // Use a second tile. Its selected tab must differ from the workspace's focused tab.

      const secondTile = tabs.layoutStore.splitTile(tabs.rootTileId, 'horizontal')!
      tabs.addAgent('active-agent')
      tabs.addAgent('visible-agent', {}, { tileId: secondTile, activate: false })
      tabs.selection.setActiveById(TabType.AGENT, 'visible-agent')
      tabs.selection.setActiveById(TabType.AGENT, 'active-agent')

      overflowThroughHandler(stores, 'visible-agent', MAX_BACKGROUND_CHAT_MESSAGES)

      const messages = stores.chatStore.getMessages('visible-agent')
      expect(messages).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES + 1)
      expect(messages[0]?.seq).toBe(1n)
      dispose()
    })
  })
})

describe('context usage refresh on compaction boundary', () => {
  // Call the real notification handler. A completed compaction replaces stale token components
  // and retains the known context window.

  function applyCompaction(
    sessionStore: ReturnType<typeof createAgentSessionStore>,
    agentId: string,
    content: unknown,
  ) {
    const tabs = makeTabStores()
    const msg = create(AgentChatMessageSchema, {
      id: 'compact-1',
      source: MessageSource.AGENT,
      content: new TextEncoder().encode(JSON.stringify(content)),
      contentCompression: ContentCompression.NONE,
      seq: 1n,
      agentProvider: AgentProvider.CLAUDE_CODE,
    })
    applyNotificationMetadata(agentId, msg, parseMessageContent(msg), handlerStores(tabs, sessionStore), 'live')
  }

  const compactBoundary = (meta: Record<string, unknown>) => ({ type: 'system', subtype: 'compact_boundary', compact_metadata: meta })

  // Use a separate agent ID for each case because the store persists through browser storage.
  // A shared ID could carry one case's contextWindow into the next case.
  it('drops the grid to the post-compaction size and preserves the context window', () => {
    createRoot((dispose) => {
      const store = createAgentSessionStore()
      // Seed the input and cache usage from the previous turn.
      store.updateInfo('compact-drop', {
        contextUsage: {
          inputTokens: 50000,
          cacheCreationInputTokens: 40000,
          cacheReadInputTokens: 60000,
          contextWindow: 200000,
        },
      })

      applyCompaction(store, 'compact-drop', compactBoundary({ trigger: 'auto', pre_tokens: 150000, post_tokens: 12000 }))

      expect(store.getInfo('compact-drop').contextUsage).toEqual({
        inputTokens: 0,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
        contextTokens: 12000,
        contextWindow: 200000,
      })
      dispose()
    })
  })

  it('derives the post size from pre minus tokens_saved when post_tokens is absent', () => {
    createRoot((dispose) => {
      const store = createAgentSessionStore()
      store.updateInfo('compact-derive', {
        contextUsage: {
          inputTokens: 100000,
          cacheCreationInputTokens: 0,
          cacheReadInputTokens: 0,
          contextWindow: 200000,
        },
      })

      applyCompaction(store, 'compact-derive', compactBoundary({ pre_tokens: 100000, tokens_saved: 70000 }))

      expect(store.getInfo('compact-derive').contextUsage?.contextTokens).toBe(30000)
      dispose()
    })
  })

  it('leaves the existing usage untouched when the boundary carries no resolvable post', () => {
    createRoot((dispose) => {
      const store = createAgentSessionStore()
      const before = {
        inputTokens: 50000,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
        contextWindow: 200000,
      }
      store.updateInfo('compact-noop', {
        contextUsage: { ...before },
      })

      // pre_tokens alone supplies no post-compaction count.
      applyCompaction(store, 'compact-noop', compactBoundary({ trigger: 'auto', pre_tokens: 150000 }))

      expect(store.getInfo('compact-noop').contextUsage).toEqual(before)
      dispose()
    })
  })

  it('sets contextTokens even when no prior context window is known', () => {
    createRoot((dispose) => {
      const store = createAgentSessionStore()
      applyCompaction(store, 'compact-nowindow', compactBoundary({ pre_tokens: 100000, post_tokens: 8000 }))

      expect(store.getInfo('compact-nowindow').contextUsage).toEqual({
        inputTokens: 0,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
        contextTokens: 8000,
      })
      dispose()
    })
  })
})

describe('applyNotificationMetadata usage folding', () => {
  // The neutral extractor reads cost and normalized usage. The provider's session hook reads its
  // native usage shape.

  function stores() {
    const { view, metadata, selection } = makeTabStores()
    return {
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore: createAgentActivityStore(),
      chatStore: createChatStore(),
      view,
      metadata,
      visibleKeyForTile: (tileId: string) => selection.activeKeyForTile(tileId),
      getActiveWorkspaceId: () => WS,
    }
  }
  function msgOf(content: unknown, agentProvider: AgentProvider) {
    return {
      id: 'm1',
      source: MessageSource.AGENT,
      content: new TextEncoder().encode(JSON.stringify(content)),
      contentCompression: ContentCompression.NONE,
      seq: 1n,
      agentProvider,
    } as Parameters<ReturnType<typeof createChatStore>['addMessage']>[1]
  }

  // Use a separate agent ID for each case because the session store persists through browser storage.
  // A shared ID could carry one case's usage into the next case.

  it('applies a plan auto-title from a LIVE plan_updated', () => {
    createRoot((dispose) => {
      const s = stores()
      s.metadata.patch('u-plan-live', { title: 'Agent' })
      const msg = msgOf({ type: 'plan_updated', plan_title: 'Dummy plan', update_agent_title: true }, AgentProvider.CLAUDE_CODE)
      applyNotificationMetadata('u-plan-live', msg, parseMessageContent(msg), s, 'live')
      expect(s.metadata.get('u-plan-live')?.title).toBe('Dummy plan')
      dispose()
    })
  })

  it('does NOT re-apply a plan auto-title while catching up', () => {
    createRoot((dispose) => {
      const s = stores()
      // Replay restores planFilePath through its metadata receipt. Replay preserves a manual tab
      // title and omits live notification effects.

      s.metadata.patch('u-plan-catchup', { title: 'My Custom Name' })
      const msg = msgOf({ type: 'plan_updated', plan_title: 'Dummy plan', update_agent_title: true }, AgentProvider.CLAUDE_CODE)
      applyNotificationMetadata('u-plan-catchup', msg, parseMessageContent(msg), s, 'catchingUp')
      expect(s.metadata.get('u-plan-catchup')?.title).toBe('My Custom Name')
      dispose()
    })
  })

  it('still restores planFilePath while catching up', () => {
    createRoot((dispose) => {
      const s = stores()
      const msg = msgOf({
        type: 'plan_updated',
        plan_file_path: '/repo/PLAN.md',
        plan_title: 'Dummy plan',
        update_agent_title: true,
      }, AgentProvider.CLAUDE_CODE)
      applyNotificationMetadata('u-plan-path', msg, parseMessageContent(msg), s, 'catchingUp')
      expect(s.agentSessionStore.getInfo('u-plan-path').planFilePath).toBe('/repo/PLAN.md')
      dispose()
    })
  })

  it('drops the plan file when the agent has no current plan, and takes the next one', () => {
    createRoot((dispose) => {
      const s = stores()
      const apply = (planTitle: string, planFilePath: string) => {
        const msg = msgOf({ type: 'plan_updated', plan_title: planTitle, plan_file_path: planFilePath }, AgentProvider.QODER)
        applyNotificationMetadata('u-plan-dropped', msg, parseMessageContent(msg), s, 'live')
        return s.agentSessionStore.getInfo('u-plan-dropped').planFilePath
      }
      expect(apply('Older plan', '/repo/older-plan.md')).toBe('/repo/older-plan.md')
      expect(apply('', '')).toBe('')
      expect(apply('Next plan', '/repo/next-plan.md')).toBe('/repo/next-plan.md')
      dispose()
    })
  })

  it('keeps the plan file when an update states no path', () => {
    createRoot((dispose) => {
      const s = stores()
      s.agentSessionStore.updateInfo('u-plan-kept', { planFilePath: '/repo/plan.md' })
      const msg = msgOf({ type: 'plan_updated', plan_title: 'Plan' }, AgentProvider.QODER)
      applyNotificationMetadata('u-plan-kept', msg, parseMessageContent(msg), s, 'live')
      expect(s.agentSessionStore.getInfo('u-plan-kept').planFilePath).toBe('/repo/plan.md')
      dispose()
    })
  })

  it('folds a Claude assistant message.usage + cost into session info', () => {
    createRoot((dispose) => {
      const s = stores()
      const msg = msgOf({
        type: 'assistant',
        total_cost_usd: 0.05,
        message: {
          usage: { input_tokens: 1000, cache_read_input_tokens: 200 },
        },
      }, AgentProvider.CLAUDE_CODE)
      applyNotificationMetadata('u-claude', msg, parseMessageContent(msg), s, 'live')
      expect(s.agentSessionStore.getInfo('u-claude').contextUsage).toEqual({ inputTokens: 1000, cacheCreationInputTokens: 0, cacheReadInputTokens: 200 })
      expect(s.agentSessionStore.getInfo('u-claude').totalCostUsd).toBe(0.05)
      dispose()
    })
  })

  it('folds a Codex thread/tokenUsage/updated notification into session info', () => {
    createRoot((dispose) => {
      const s = stores()
      const msg = msgOf({
        method: 'thread/tokenUsage/updated',
        params: {
          tokenUsage: {
            last: { inputTokens: 10, cachedInputTokens: 5 },
            modelContextWindow: 4096,
          },
        },
      }, AgentProvider.CODEX)
      applyNotificationMetadata('u-codex', msg, parseMessageContent(msg), s, 'live')
      expect(s.agentSessionStore.getInfo('u-codex').contextUsage).toEqual({
        inputTokens: 5,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 5,
        contextWindow: 4096,
      })
      dispose()
    })
  })

  it('folds a Pi message_end message.usage into session info', () => {
    createRoot((dispose) => {
      const s = stores()
      const msg = msgOf({
        type: 'message_end',
        message: {
          usage: {
            input: 100,
            output: 10,
            cacheRead: 20,
            cacheWrite: 5,
            totalTokens: 130,
          },
        },
      }, AgentProvider.PI)
      applyNotificationMetadata('u-pi', msg, parseMessageContent(msg), s, 'live')
      expect(s.agentSessionStore.getInfo('u-pi').contextUsage).toEqual({
        inputTokens: 100,
        cacheCreationInputTokens: 5,
        cacheReadInputTokens: 20,
        outputTokens: 10,
        contextTokens: 130,
      })
      dispose()
    })
  })

  it('does NOT fold a subagent message (parent_tool_use_id) — the neutral skip guard survives the moved call site', () => {
    createRoot((dispose) => {
      const s = stores()
      const msg = msgOf({
        type: 'assistant',
        parent_tool_use_id: 'toolu_x',
        total_cost_usd: 0.03,
        message: {
          usage: { input_tokens: 500 },
        },
      }, AgentProvider.CLAUDE_CODE)
      applyNotificationMetadata('u-subagent', msg, parseMessageContent(msg), s, 'live')
      expect(s.agentSessionStore.getInfo('u-subagent').contextUsage).toBeUndefined()
      expect(s.agentSessionStore.getInfo('u-subagent').totalCostUsd).toBeUndefined()
      dispose()
    })
  })

  it('prefers a backend-normalized context_usage over the raw message.usage fallback', () => {
    createRoot((dispose) => {
      const s = stores()
      // Supply normalized context usage and native usage together. The neutral extractor must use
      // the normalized value without calling the provider hook.

      const msg = msgOf({
        type: 'message_end',
        context_usage: { input_tokens: 100, cache_read_input_tokens: 20 },
        message: {
          usage: { input: 999 },
        },
      }, AgentProvider.PI)
      applyNotificationMetadata('u-normalized', msg, parseMessageContent(msg), s, 'live')
      expect(s.agentSessionStore.getInfo('u-normalized').contextUsage).toEqual({ inputTokens: 100, cacheCreationInputTokens: 0, cacheReadInputTokens: 20 })
      dispose()
    })
  })

  it('does NOT fold usage/cost from a non-AGENT (LEAPMUX) row — the source gate survives the moved call site', () => {
    // This branch requires AGENT source. A USER or LEAPMUX row with similar usage fields must not
    // change agent usage.

    createRoot((dispose) => {
      const s = stores()
      const msg = {
        ...msgOf({
          type: 'assistant',
          total_cost_usd: 0.05,
          context_usage: { input_tokens: 100 },
          message: {
            usage: { input_tokens: 1000 },
          },
        }, AgentProvider.CLAUDE_CODE),
        source: MessageSource.LEAPMUX,
      }
      applyNotificationMetadata('u-leapmux', msg, parseMessageContent(msg), s, 'live')
      expect(s.agentSessionStore.getInfo('u-leapmux').contextUsage).toBeUndefined()
      expect(s.agentSessionStore.getInfo('u-leapmux').totalCostUsd).toBeUndefined()
      dispose()
    })
  })
})

describe('per-axis optimistic suppression in agent statusChange', () => {
  // Call the actual pending-axis helper with createLoadingSignal. Retain each pending optimistic
  // value. A pending absent key represents a local clear and must stay absent.

  it('keeps the pending axis optimistic while applying a server change to an unrelated axis', () => {
    createRoot((dispose) => {
      const s = createLoadingSignal()
      // The tab already holds the user's optimistic model value.
      s.start('agent-1', ['model'])
      const prev = { model: 'opus', permissionMode: 'default' }
      // The server still reports the old model. It also reports a new permission mode.

      const serverValues = { model: 'sonnet', permissionMode: 'plan' }

      const merged = applyPendingAxisSuppression(serverValues, prev, s.pendingAxes('agent-1'))
      expect(merged.model).toBe('opus') // Retain the pending model value. Apply the unrelated permission-mode value.
      expect(merged.permissionMode).toBe('plan')
      dispose()
    })
  })

  it('keeps a pending CLEARED axis absent rather than re-absorbing the server value', () => {
    createRoot((dispose) => {
      const s = createLoadingSignal()
      // The local clear removes permissionMode before the axis becomes pending. The previous values
      // therefore contain no permissionMode key.

      s.start('agent-1', ['permissionMode'])
      const prev = { model: 'opus' }
      // The server still reports permissionMode from before the local clear.
      const serverValues = { model: 'opus', permissionMode: 'plan' }

      const merged = applyPendingAxisSuppression(serverValues, prev, s.pendingAxes('agent-1'))
      // Preserve the pending clear and the unrelated axis.
      expect('permissionMode' in merged).toBe(false)
      expect(merged.model).toBe('opus')
      dispose()
    })
  })

  it('applies all server values once the pending change settles', () => {
    createRoot((dispose) => {
      const s = createLoadingSignal()
      s.start('agent-1', ['model'])
      s.stop('agent-1', ['model']) // The RPC completed.
      const prev = { model: 'opus', permissionMode: 'default' }
      const serverValues = { model: 'sonnet', permissionMode: 'plan' }

      const merged = applyPendingAxisSuppression(serverValues, prev, s.pendingAxes('agent-1'))
      // The server value applies after the pending change ends.
      expect(merged.model).toBe('sonnet')
      expect(merged.permissionMode).toBe('plan')
      dispose()
    })
  })

  it('returns the server values unchanged (same reference) when nothing is pending', () => {
    const serverValues = { model: 'sonnet', permissionMode: 'plan' }
    // With no pending axis, return the server object unchanged. The write boundary can then reuse
    // its existing value.

    expect(applyPendingAxisSuppression(serverValues, { model: 'opus' }, new Set())).toBe(serverValues)
  })
})

describe('resolveSettingsTabFields', () => {
  // deriveOptionGroupTabFields reads only id and currentValue from these option groups.
  const group = (id: string, currentValue: string): AvailableOptionGroup =>
    ({
      id,
      label: id,
      currentValue,
      options: [],
    }) as unknown as AvailableOptionGroup

  it('returns {} for an empty option-group push, leaving the previously-derived fields untouched', () => {
    expect(resolveSettingsTabFields(undefined, [], new Set())).toEqual({})
  })

  /**
   * The metadata write boundary suppresses unchanged option values. Test that boundary so every
   * producer receives the same rule. The producer still returns its derived record.
   */
  it('lets the write point drop a re-broadcast that changes no current value', () => {
    const metadata = createTabMetadataStore()
    metadata.patch('a1', {
      optionValues: { model: 'opus' },
    })
    const stored = metadata.get('a1')!.optionValues

    const prev: AgentTab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      optionValues: { model: 'opus' },
    }
    const fields = resolveSettingsTabFields(prev, [
      group('model', 'opus'),
    ], new Set())
    metadata.patch('a1', fields)

    // Equal content preserves the stored reference.
    // For then retains its rows instead of disposing and creating them again.
    expect(metadata.get('a1')!.optionValues).toBe(stored)
  })

  it('keeps the optimistic value for a pending axis while applying the server value elsewhere', () => {
    const prev: AgentTab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      optionValues: { model: 'opus', permissionMode: 'default' },
    }
    const fields = resolveSettingsTabFields(
      prev,
      [
        group('model', 'sonnet'),
        group('permissionMode', 'plan'),
      ],
      new Set(['model']),
    )
    expect(fields.optionValues).toEqual({ model: 'opus', permissionMode: 'plan' })
  })
})

describe('handleAgentInactive', () => {
  it('retains a confirmed response that still needs recording', () => {
    createRoot((dispose) => {
      const stores = makeStores()
      stores.controlStore.addRequest('agent-1', testControlRequest({
        requestId: 'record',
        agentId: 'agent-1',
        claimToken: 'record-claim',
        responseState: ControlResponseState.DELIVERED,
      }))
      handleAgentInactive('agent-1', {} as AgentStatusChange, 'live', stores)
      expect(stores.controlStore.getRequests('agent-1').map(request => request.requestId)).toEqual(['record'])
      dispose()
    })
  })

  function makeStores() {
    const tabs = makeTabStores()
    tabs.addAgent('agent-1', { agentStatus: AgentStatus.INACTIVE })
    const controlStore = createControlStore()
    controlStore.addRequest('agent-1', testControlRequest({
      requestId: 'r1',
      agentId: 'agent-1',
      claimToken: 'tok-r1',
    }))
    return {
      controlStore,
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore: createAgentActivityStore(),
      chatStore: createChatStore(),
      view: tabs.view,
      metadata: tabs.metadata,
      visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
      getActiveWorkspaceId: () => WS,
      tabs,
    }
  }

  it('clears control requests when an agent goes INACTIVE', () => {
    createRoot((dispose) => {
      const stores = makeStores()
      handleAgentInactive('agent-1', { agentSessionId: 'sess-1' } as unknown as AgentStatusChange, 'live', stores)
      expect(stores.controlStore.getRequests('agent-1')).toHaveLength(0)
      dispose()
    })
  })

  it('clears control requests during catch-up too', () => {
    createRoot((dispose) => {
      const stores = makeStores()
      handleAgentInactive('agent-1', { agentSessionId: 'sess-1' } as unknown as AgentStatusChange, 'catchingUp', stores)
      expect(stores.controlStore.getRequests('agent-1')).toHaveLength(0)
      dispose()
    })
  })

  // The worker's activity transition owns the alert after a process exit.
  // An additional alert from INACTIVE status would notify twice.
  // The handleAgentSettled tests check the activity alert.
})

// shell phase so the frontend displays the correct startup label.

describe('startupMessage handling in terminal statusChange', () => {
  // Call the real terminal status handler. A STARTING event writes the phase label, including a
  // changed label during the same startup.

  function applyStarting(
    tabs: TabStores,
    terminalId: string,
    msg: string | undefined,
  ) {
    applyTerminalStatusChange(
      tabs.metadata,
      createRepoGitStore(),
      tabs.view.getTerminalTab(terminalId),
      terminalId,
      create(TerminalStatusChangeSchema, { status: TerminalStatus.STARTING, startupMessage: msg ?? '' }),
      failOnExit,
    )
  }

  it('stores startupMessage on the initial STARTING event so the overlay renders the backend phase label', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      tabs.addTerminal('term-1')

      applyStarting(tabs, 'term-1', 'Starting zsh…')

      const tab = tabs.view.getTerminalTab('term-1')
      expect(tab?.status).toBe(TerminalStatus.STARTING)
      expect(tab?.startupMessage).toBe('Starting zsh…')
      dispose()
    })
  })

  it('updates startupMessage on a same-status STARTING event so later phase broadcasts refresh the overlay label', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

      applyStarting(tabs, 'term-1', 'Starting fish…')

      const tab = tabs.view.getTerminalTab('term-1')
      expect(tab?.startupMessage).toBe('Starting fish…')
      dispose()
    })
  })

  // The worker sends the worktree phase as another STARTING status. A rollback supplies its own
  // label before STARTUP_FAILED. Apply both labels.

  it('applies the "Creating worktree" phase-0 label to the tab', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

      applyStarting(tabs, 'term-1', 'Creating worktree "feature/x"…')

      const tab = tabs.view.getTerminalTab('term-1')
      expect(tab?.startupMessage).toBe('Creating worktree "feature/x"…')
      dispose()
    })
  })

  it('applies a following "Rolling back worktree" label on same-status STARTING', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING, startupMessage: 'Creating worktree "feature/x"…' })

      applyStarting(tabs, 'term-1', 'Rolling back worktree "feature/x"…')

      const tab = tabs.view.getTerminalTab('term-1')
      expect(tab?.startupMessage).toBe('Rolling back worktree "feature/x"…')
      dispose()
    })
  })
})

describe('applyTerminalStatusChange', () => {
  function statusChange(fields: Partial<TerminalStatusChange>): TerminalStatusChange {
    return {
      status: TerminalStatus.READY,
      gitStatus: undefined,
      startupError: '',
      startupMessage: '',
      ...fields,
    } as TerminalStatusChange
  }

  it('clears a starting terminal to READY', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      const repoGitStore = createRepoGitStore()
      tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

      applyTerminalStatusChange(
        tabs.metadata,
        repoGitStore,
        tabs.view.getTerminalTab('term-1'),
        'term-1',
        statusChange({ status: TerminalStatus.READY }),
        failOnExit,
      )

      const tab = tabs.view.getTerminalTab('term-1')
      expect(tab?.status).toBe(TerminalStatus.READY)
      expect(tab?.startupMessage, 'the spinner label must go with it').toBe('')
      dispose()
    })
  })

  it('records STARTUP_FAILED with its error', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      const repoGitStore = createRepoGitStore()
      tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING })

      applyTerminalStatusChange(
        tabs.metadata,
        repoGitStore,
        tabs.view.getTerminalTab('term-1'),
        'term-1',
        statusChange({ status: TerminalStatus.STARTUP_FAILED, startupError: 'no such shell' }),
        failOnExit,
      )

      const tab = tabs.view.getTerminalTab('term-1')
      expect(tab?.status).toBe(TerminalStatus.STARTUP_FAILED)
      expect(tab?.startupError).toBe('no such shell')
      dispose()
    })
  })

  // The worker replays EXITED for a shell that exited before the watch began,
  // so a page that loads cold learns it from the replay. The tab then offers a
  // restart, and Enter restarts the shell instead of typing into a dead one.
  // The status reaches the caller's exit transition, which is the hook's
  // `applyShellExit` and calls `markTerminalExited` for a terminal tab.
  for (const [label, before] of [
    ['an unhydrated', undefined],
    ['a READY', TerminalStatus.READY],
  ] as const) {
    it(`records EXITED for ${label} terminal`, () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        const repoGitStore = createRepoGitStore()
        tabs.addTerminal('term-1', before === undefined
          ? {}
          : { terminalStatus: before })
        const onExited = vi.fn((terminalId: string) => markTerminalExited(tabs.metadata, terminalId))

        applyTerminalStatusChange(
          tabs.metadata,
          repoGitStore,
          tabs.view.getTerminalTab('term-1'),
          'term-1',
          statusChange({ status: TerminalStatus.EXITED }),
          onExited,
        )

        expect(onExited).toHaveBeenCalledExactlyOnceWith('term-1')
        const tab = tabs.view.getTerminalTab('term-1')
        expect(tab?.status).toBe(TerminalStatus.EXITED)
        expect(tab?.startupMessage).toBe('')
        expect(tab?.contentReady, 'an exited terminal shows its last screen').toBe(true)
        dispose()
      })
    })
  }

  // One exit transition: a quake terminal must retract its panel on a replayed
  // EXITED as on a live close, and only the caller holds the quake store.
  it('leaves an EXITED status to the exit transition and writes no status itself', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.READY })
      const onExited = vi.fn()

      applyTerminalStatusChange(
        tabs.metadata,
        createRepoGitStore(),
        tabs.view.getTerminalTab('term-1'),
        'term-1',
        statusChange({ status: TerminalStatus.EXITED }),
        onExited,
      )

      expect(onExited).toHaveBeenCalledExactlyOnceWith('term-1')
      expect(tabs.view.getTerminalTab('term-1')?.status).toBe(TerminalStatus.READY)
      expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(0)
      dispose()
    })
  })

  // A pending ListTerminals reply compares the live status epoch. Count an applied lifecycle
  // write. A refused event must not suppress the snapshot that can restore the tab.

  describe('liveStatusEpoch', () => {
    function applyEvent(tabs: ReturnType<typeof makeTabStores>, fields: Partial<TerminalStatusChange>) {
      applyTerminalStatusChange(
        tabs.metadata,
        createRepoGitStore(),
        tabs.view.getTerminalTab('term-1'),
        'term-1',
        statusChange(fields),
        failOnExit,
      )
    }

    it('counts the STARTING event that moves a tab to STARTING', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1')

        applyEvent(tabs, { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

        expect(tabs.view.getTerminalTab('term-1')?.status).toBe(TerminalStatus.STARTING)
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(1)
        dispose()
      })
    })

    it('counts the READY event that ends a startup', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING })

        applyEvent(tabs, { status: TerminalStatus.READY })

        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(1)
        dispose()
      })
    })

    it('counts the READY event that reaches a tab with no status yet', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1')

        applyEvent(tabs, { status: TerminalStatus.READY })

        expect(tabs.view.getTerminalTab('term-1')?.status).toBe(TerminalStatus.READY)
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(1)
        dispose()
      })
    })

    it('counts a STARTUP_FAILED event', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING })

        applyEvent(tabs, { status: TerminalStatus.STARTUP_FAILED, startupError: 'no such shell' })

        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(1)
        dispose()
      })
    })

    it('counts a new phase label of a startup', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING, startupMessage: 'Creating worktree…' })

        applyEvent(tabs, { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

        expect(tabs.view.getTerminalTab('term-1')?.startupMessage).toBe('Starting zsh…')
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(1)
        dispose()
      })
    })

    it.each([
      ['EXITED', TerminalStatus.EXITED],
      ['STARTUP_FAILED', TerminalStatus.STARTUP_FAILED],
    ])('applies and counts a READY event on a tab that reads %s', (_label, status) => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: status, startupError: 'no such shell' })

        applyEvent(tabs, { status: TerminalStatus.READY })

        const tab = tabs.view.getTerminalTab('term-1')
        expect(tab?.status).toBe(TerminalStatus.READY)
        expect(tab?.startupError, 'a running shell carries no startup error').toBeFalsy()
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(1)
        dispose()
      })
    })

    // A replay repeats the status of every watched terminal. A count for an event
    // that wrote nothing would hold back the reply of a pending request.
    it('does not count a READY event that repeats the status of the tab', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.READY })

        applyEvent(tabs, { status: TerminalStatus.READY })

        expect(tabs.view.getTerminalTab('term-1')?.status).toBe(TerminalStatus.READY)
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(0)
        dispose()
      })
    })

    it('does not count a STARTING event that a READY tab refuses', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.READY })

        applyEvent(tabs, { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

        expect(tabs.view.getTerminalTab('term-1')?.status).toBe(TerminalStatus.READY)
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(0)
        dispose()
      })
    })

    it('does not count a STARTING event that repeats the label of the tab', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

        applyEvent(tabs, { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })

        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(0)
        dispose()
      })
    })

    it('does not count an event that carries a git status and no lifecycle', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.STARTING })

        applyEvent(tabs, {
          status: TerminalStatus.UNSPECIFIED,
          gitStatus: {
            branch: 'main',
            toplevel: '/repo',
            originUrl: '',
            isWorktree: false,
          } as never,
        })

        expect(tabs.metadata.get('term-1')?.gitToplevel).toBe('/repo')
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(0)
        dispose()
      })
    })

    it('counts the exit of a shell', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        tabs.addTerminal('term-1', { terminalStatus: TerminalStatus.READY })

        markTerminalExited(tabs.metadata, 'term-1')

        expect(tabs.view.getTerminalTab('term-1')?.status).toBe(TerminalStatus.EXITED)
        expect(tabs.metadata.liveStatusEpoch('term-1')).toBe(1)
        dispose()
      })
    })

    // ListTerminals never restores contentReady to false, so an older reply cannot clear it.
    // Check contentReady separately from TERMINAL_LIVE_STATUS_FIELDS.
    // Every other field that a live status event writes must belong to that protected list.
    // Otherwise, an older ListTerminals reply could replace the live field.
    it('writes exactly the fields in TERMINAL_LIVE_STATUS_FIELDS, and contentReady, through patchLiveStatus', () => {
      createRoot((dispose) => {
        const tabs = makeTabStores()
        const written = new Set<string>()
        const original = tabs.metadata.patchLiveStatus
        tabs.metadata.patchLiveStatus = (tabId, fields) => {
          for (const key of Object.keys(fields))
            written.add(key)
          original(tabId, fields)
        }

        tabs.addTerminal('term-1')
        applyEvent(tabs, { status: TerminalStatus.STARTING, startupMessage: 'Creating worktree…' })
        applyEvent(tabs, { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })
        applyEvent(tabs, { status: TerminalStatus.READY })
        markTerminalExited(tabs.metadata, 'term-1')
        tabs.addTerminal('term-2', { terminalStatus: TerminalStatus.STARTING })
        applyTerminalStatusChange(
          tabs.metadata,
          createRepoGitStore(),
          tabs.view.getTerminalTab('term-2'),
          'term-2',
          statusChange({ status: TerminalStatus.STARTUP_FAILED, startupError: 'no such shell' }),
          failOnExit,
        )

        expect([...written].sort()).toEqual([...TERMINAL_LIVE_STATUS_FIELDS, 'contentReady'].sort())
        dispose()
      })
    })
  })

  it('writes repo identity for a terminal that has no joined tab yet', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      const repoGitStore = createRepoGitStore()
      expect(tabs.view.getTerminalTab('term-unjoined'), 'precondition: not joined').toBeUndefined()

      applyTerminalStatusChange(
        tabs.metadata,
        repoGitStore,
        undefined,
        'term-unjoined',
        statusChange({
          status: TerminalStatus.STARTING,
          gitStatus: {
            branch: 'feature',
            toplevel: '/repo',
            originUrl: 'git@example.com:org/repo.git',
            isWorktree: true,
          } as never,
        }),
        failOnExit,
        'wkr-1',
      )

      const row = tabs.metadata.get('term-unjoined')
      expect(row?.gitToplevel).toBe('/repo')
      expect(repoGitStore.get(repoKey('wkr-1', '/repo'))?.branch).toBe('feature')
      expect(repoGitStore.get(repoKey('wkr-1', '/repo'))?.isWorktree).toBe(true)
      dispose()
    })
  })
})

/**
 * Call the real session-info handler. It translates recognized snake_case fields and skips an
 * empty scalar update.
 */
describe('agent_session_info snake_case wire normalization', () => {
  function applyAgentSessionInfo(
    sessionStore: ReturnType<typeof createAgentSessionStore>,
    agentId: string,
    info: Record<string, unknown> | undefined,
  ) {
    const msg = create(AgentChatMessageSchema, {
      source: MessageSource.LEAPMUX,
      seq: -1n,
      contentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify({ type: 'agent_session_info', info })),
    })
    handleAgentSessionInfo(agentId, parseMessageContent(msg), {
      agentSessionStore: sessionStore,
      chatStore: createChatStore(),
    })
  }

  it('writes totalCostUsd from a snake_case payload', () => {
    createRoot((dispose) => {
      const store = createAgentSessionStore()
      applyAgentSessionInfo(store, 'cc-1', { total_cost_usd: 0.42 })
      expect(store.getInfo('cc-1').totalCostUsd).toBe(0.42)
      dispose()
    })
  })

  it('ignores a camelCase-only payload (legacy wire format removed)', () => {
    createRoot((dispose) => {
      const store = createAgentSessionStore()
      applyAgentSessionInfo(store, 'cc-2', { totalCostUsd: 0.42 })
      expect(store.getInfo('cc-2').totalCostUsd).toBeUndefined()
      dispose()
    })
  })

  it('skips updateInfo for an empty info payload', () => {
    createRoot((dispose) => {
      const store = createAgentSessionStore()
      applyAgentSessionInfo(store, 'cc-3', {})
      expect(Object.keys(store.getInfo('cc-3'))).toHaveLength(0)
      dispose()
    })
  })
})

describe('agentMessage sub-handlers', () => {
  function agentMessage(content: unknown, agentProvider = AgentProvider.CLAUDE_CODE) {
    return {
      id: 'm1',
      source: MessageSource.AGENT,
      content: new TextEncoder().encode(JSON.stringify(content)),
      contentCompression: ContentCompression.NONE,
      seq: 1n,
      agentProvider,
    } as Parameters<ReturnType<typeof createChatStore>['addMessage']>[1]
  }

  /** The two stores handleAgentSessionInfo writes to. */
  function sessionInfoStores() {
    return {
      agentSessionStore: createAgentSessionStore(),
      agentActivityStore: createAgentActivityStore(),
      chatStore: createChatStore(),
    }
  }

  it('consumes an agent_session_info message and applies its updates in handleAgentSessionInfo', () => {
    createRoot((dispose) => {
      const stores = sessionInfoStores()
      const msg = agentMessage({
        type: 'agent_session_info',
        info: { total_cost_usd: 1.5 },
      })
      const handled = handleAgentSessionInfo('a1', parseMessageContent(msg), stores)
      // A true return tells the caller to skip transcript storage for this ephemeral message.
      expect(handled).toBe(true)
      expect(stores.agentSessionStore.getInfo('a1').totalCostUsd).toBe(1.5)
      dispose()
    })
  })

  it('replaces a full rate-limit snapshot in handleAgentSessionInfo', () => {
    createRoot((dispose) => {
      const stores = sessionInfoStores()
      const first = agentMessage({
        type: 'agent_session_info',
        info: {
          rate_limits: {
            mode: 'replace',
            values: {
              five_hour: { status: 'allowed_warning' },
              seven_day: { status: 'allowed' },
            },
          },
        },
      })
      const second = agentMessage({
        type: 'agent_session_info',
        info: {
          rate_limits: {
            mode: 'replace',
            values: {
              seven_day: { status: 'allowed' },
            },
          },
        },
      })

      handleAgentSessionInfo('a1', parseMessageContent(first), stores)
      handleAgentSessionInfo('a1', parseMessageContent(second), stores)

      expect(stores.agentSessionStore.getInfo('a1').rateLimits).toEqual({
        seven_day: { status: 'allowed' },
      })
      dispose()
    })
  })

  it('returns false from handleAgentSessionInfo for a persisted message (caller keeps processing it)', () => {
    createRoot((dispose) => {
      const msg = agentMessage({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: 'hi' },
          ],
        },
      })
      expect(handleAgentSessionInfo('a1', parseMessageContent(msg), sessionInfoStores())).toBe(false)
      dispose()
    })
  })

  it('clears a stale thinking-token estimate on a 0 in handleAgentSessionInfo (per-phase reset)', () => {
    createRoot((dispose) => {
      const stores = sessionInfoStores()
      stores.agentSessionStore.applyProgress('a1', { revision: 1, thinkingTokens: 500 })
      const msg = agentMessage({
        type: 'agent_session_info',
        info: { generation_progress_revision: 2, thinking_tokens: 0, output_bytes: 0 },
      })
      handleAgentSessionInfo('a1', parseMessageContent(msg), stores)
      expect(stores.agentSessionStore.getProgress('a1').thinkingTokens).toBeUndefined()
      dispose()
    })
  })

  it('routes running_tool to the chat store, not the session store, in handleAgentSessionInfo', () => {
    createRoot((dispose) => {
      const stores = sessionInfoStores()
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const msg = agentMessage({
          type: 'agent_session_info',
          info: {
            running_tool: {
              span_id: 'toolu_A',
              agent_session_id: 'sess-1',
              tool_name: 'Bash',
              elapsed_ms: 30_000,
            },
          },
        })
        expect(handleAgentSessionInfo('a1', parseMessageContent(msg), stores)).toBe(true)
        expect(stores.chatStore.getToolProgress('a1', TOOL_A)).toEqual({ startedAtMs: now - 30_000 })
      }
      finally {
        vi.restoreAllMocks()
      }
      // Tool progress is separate from AgentSessionInfo. Its updates create no stored session-info
      // field.

      expect(stores.agentSessionStore.getInfo('a1')).toEqual({})
      dispose()
    })
  })

  it('rehydrates cost without alerting in handleResultDivider — the settle edge owns the alert', () => {
    createRoot((dispose) => {
      const tabs = makeTabStores()
      const stores = {
        agentSessionStore: createAgentSessionStore(),
        agentActivityStore: createAgentActivityStore(),
        chatStore: createChatStore(),
        view: tabs.view,
        metadata: tabs.metadata,
        visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
        getActiveWorkspaceId: () => WS,
      }
      const msg = agentMessage({ type: 'result', subtype: 'success', total_cost_usd: 0.25 })
      const parsed = parseMessageContent(msg)

      handleResultDivider('a1', msg, parsed, stores, 'live')

      // The divider restores scalar metadata through its delivery receipt. It supplies no activity alert.
      // handleActivityChanged supplies the sound and badge after a transition out of WORKING.
      expect(stores.agentSessionStore.getInfo('a1').totalCostUsd).toBe(0.25)
      dispose()
    })
  })
})

describe('reconcileLaggingTails', () => {
  function run(overrides: {
    agentTabs: Array<{ id: string, workerId: string }>
    hasNewerMessages?: (id: string) => boolean
    caughtUpToLiveTail?: (id: string) => boolean
    isTailFillDeferred?: (id: string) => boolean
    getLastSeq?: (id: string) => bigint
    getLiveTailSeq?: (id: string) => bigint
    isFetchingNewer?: (id: string) => boolean
    isReplaying?: (id: string) => boolean
    keepsReadingPosition?: (id: string) => boolean
  }) {
    const catchUp: Array<{ workerId: string, agentId: string, afterSeq: bigint }> = []
    const resume: Array<{ workerId: string, agentId: string }> = []
    const jumps: Array<{ workerId: string, agentId: string }> = []
    const kept: string[] = []
    reconcileLaggingTails({
      agentTabs: () => overrides.agentTabs,
      hasNewerMessages: overrides.hasNewerMessages ?? (() => false),
      caughtUpToLiveTail: overrides.caughtUpToLiveTail ?? (() => true),
      isTailFillDeferred: overrides.isTailFillDeferred ?? (() => false),
      // Default to a loaded window with sequence 1n. The separate empty-window case supplies 0n.
      getLastSeq: overrides.getLastSeq ?? (() => 1n),
      getLiveTailSeq: overrides.getLiveTailSeq ?? (() => 1n),
      isFetchingNewer: overrides.isFetchingNewer ?? (() => false),
      isFetchingOlder: () => false,
      isReplaying: overrides.isReplaying ?? (() => false),
      keepsReadingPosition: overrides.keepsReadingPosition ?? (() => false),
      keepHistoryWindow: id => kept.push(id),
      catchUpToTail: (workerId, agentId, afterSeq) => catchUp.push({ workerId, agentId, afterSeq }),
      resumeDeferredTailFill: (workerId, agentId) => resume.push({ workerId, agentId }),
      jumpToLatest: (workerId, agentId) => jumps.push({ workerId, agentId }),
    })
    return { catchUp, resume, jumps, kept }
  }

  it('forward-fills ONLY an agent that lags its live tail while AT the tail', () => {
    const { catchUp, resume } = run({
      agentTabs: [
        // Fill only the agent that remains behind the live tail.
        { id: 'lagging', workerId: 'w1' },
        { id: 'caught-up', workerId: 'w1' },
        // Preserve this history window because tail fill is not deferred.
        { id: 'scrolled-away', workerId: 'w1' },
      ],
      hasNewerMessages: id => id === 'scrolled-away',
      caughtUpToLiveTail: id => id === 'caught-up',
      // lagging is at the tail. scrolled-away has a nonempty loaded window.
      getLastSeq: id => (id === 'lagging'
        ? 42n
        : id === 'scrolled-away'
          ? 30n
          : 0n),
    })
    expect(catchUp).toEqual([
      { workerId: 'w1', agentId: 'lagging', afterSeq: 42n },
    ])
    // Preserve the history window when the user scrolls away without deferred tail fill.
    expect(resume).toEqual([])
  })

  it('skips a tab with no workerId (a non-active-workspace agent)', () => {
    const { catchUp } = run({
      agentTabs: [
        { id: 'lagging', workerId: '' },
      ],
      caughtUpToLiveTail: () => false, // The agent needs tail fill but has no worker that can supply it.
    })
    expect(catchUp).toEqual([])
  })

  it('forward-fills every lagging agent from its own loaded tail', () => {
    const { catchUp } = run({
      agentTabs: [
        { id: 'a', workerId: 'w1' },
        { id: 'b', workerId: 'w2' },
      ],
      caughtUpToLiveTail: () => false,
      getLastSeq: id => (id === 'a'
        ? 10n
        : 20n),
    })
    expect(catchUp).toEqual([
      { workerId: 'w1', agentId: 'a', afterSeq: 10n },
      { workerId: 'w2', agentId: 'b', afterSeq: 20n },
    ])
  })

  it('lets watch replay supply a short gap before fetching the remainder', () => {
    const agentTabs = [
      { id: 'a', workerId: 'w1' },
    ]
    const options = {
      agentTabs,
      caughtUpToLiveTail: () => false,
      getLiveTailSeq: () => 30n,
    }
    expect(run({
      ...options,
      isReplaying: () => true,
    }).catchUp).toEqual([])
    expect(run(options).catchUp).toEqual([
      { workerId: 'w1', agentId: 'a', afterSeq: 1n },
    ])
  })

  it('keeps a scrolled-up window when the worker skips a large gap', () => {
    const { kept, jumps, catchUp } = run({
      agentTabs: [
        { id: 'a', workerId: 'w1' },
      ],
      keepsReadingPosition: () => true,
      caughtUpToLiveTail: () => false,
      getLiveTailSeq: () => CATCH_UP_GAP_LIMIT + 2n,
    })
    expect(kept).toEqual(['a'])
    expect(jumps).toEqual([])
    expect(catchUp).toEqual([])
  })

  it('resumes an exhaustion-forced deferred fill, but not a plain scrolled-away wall', () => {
    const { catchUp, resume } = run({
      agentTabs: [
        // Resume deferred tail fill when the loaded history stays behind the live tail.
        { id: 'deferred', workerId: 'w1' },
        // Preserve this history window because tail fill is not deferred.
        { id: 'scrolled-away', workerId: 'w1' },
      ],
      // Both agents are away from the loaded tail, and both remain behind the live tail.
      hasNewerMessages: () => true,
      caughtUpToLiveTail: () => false,
      isTailFillDeferred: id => id === 'deferred',
    })
    expect(resume).toEqual([
      { workerId: 'w1', agentId: 'deferred' },
    ])
    // Resumption merges the deferred page through resumeDeferredTailFill instead of catchUpToTail.
    expect(catchUp).toEqual([])
  })

  it('prefers catchUpToTail at the tail over a deferred resume, and skips a caught-up agent', () => {
    const { catchUp, resume } = run({
      agentTabs: [
        // Use catchUpToTail when the agent remains behind and has no newer history page.
        { id: 'at-tail', workerId: 'w1' },
        // An agent at the live tail requires no fill, even when deferred.
        { id: 'caught-up-deferred', workerId: 'w1' },
      ],
      hasNewerMessages: () => false,
      caughtUpToLiveTail: id => id === 'caught-up-deferred',
      isTailFillDeferred: () => true,
      getLastSeq: () => 7n,
    })
    expect(catchUp).toEqual([
      { workerId: 'w1', agentId: 'at-tail', afterSeq: 7n },
    ])
    expect(resume).toEqual([])
  })

  it('re-anchors an EMPTY window (a full phantom reap) on the latest page instead of forward-filling', () => {
    const { catchUp, resume, jumps } = run({
      agentTabs: [
        { id: 'emptied', workerId: 'w1' },
      ],
      // The server retains content, but reconciliation removed every loaded row, so getLastSeq returns 0n.
      // No loaded row supplies a forward-paging cursor. Load the latest page instead.
      caughtUpToLiveTail: () => false,
      getLastSeq: () => 0n,
    })
    expect(jumps).toEqual([
      { workerId: 'w1', agentId: 'emptied' },
    ])
    // An empty window cannot use forward paging.
    expect(catchUp).toEqual([])
    expect(resume).toEqual([])
  })

  it('does NOT re-issue the empty-window re-anchor while a newer fetch is already in flight', () => {
    const { jumps } = run({
      agentTabs: [
        { id: 'emptied', workerId: 'w1' },
      ],
      caughtUpToLiveTail: () => false,
      getLastSeq: () => 0n,
      // The existing jumpToLatest fetch still owns this empty window.
      isFetchingNewer: () => true,
    })
    // Retain the current fetch. The reconcile effect must not cancel and restart it.
    expect(jumps).toEqual([])
  })

  it('re-anchors on the latest page when the live-tail gap exceeds the limit', () => {
    const { catchUp, resume, jumps } = run({
      agentTabs: [
        { id: 'lagging', workerId: 'w1' },
      ],
      caughtUpToLiveTail: () => false,
      getLastSeq: () => 10n,
      getLiveTailSeq: () => 10n + CATCH_UP_GAP_LIMIT + 1n,
    })
    expect(jumps).toEqual([
      { workerId: 'w1', agentId: 'lagging' },
    ])
    expect(catchUp).toEqual([])
    expect(resume).toEqual([])
  })

  it('drains a live-tail gap at the inclusive limit', () => {
    const { catchUp, jumps } = run({
      agentTabs: [
        { id: 'lagging', workerId: 'w1' },
      ],
      caughtUpToLiveTail: () => false,
      getLastSeq: () => 10n,
      getLiveTailSeq: () => 10n + CATCH_UP_GAP_LIMIT,
    })
    expect(catchUp).toEqual([
      { workerId: 'w1', agentId: 'lagging', afterSeq: 10n },
    ])
    expect(jumps).toEqual([])
  })

  it('does nothing for an over-limit gap while a newer fetch runs', () => {
    const { catchUp, resume, jumps } = run({
      agentTabs: [
        { id: 'lagging', workerId: 'w1' },
      ],
      caughtUpToLiveTail: () => false,
      getLastSeq: () => 10n,
      getLiveTailSeq: () => 10n + CATCH_UP_GAP_LIMIT + 1n,
      isFetchingNewer: () => true,
    })
    expect(jumps).toEqual([])
    expect(catchUp).toEqual([])
    expect(resume).toEqual([])
  })

  it('re-anchors an over-limit deferred gap instead of resuming the fill', () => {
    const { catchUp, resume, jumps } = run({
      agentTabs: [
        { id: 'deferred', workerId: 'w1' },
      ],
      hasNewerMessages: () => true,
      caughtUpToLiveTail: () => false,
      isTailFillDeferred: () => true,
      getLastSeq: () => 10n,
      getLiveTailSeq: () => 10n + CATCH_UP_GAP_LIMIT + 1n,
    })
    expect(jumps).toEqual([
      { workerId: 'w1', agentId: 'deferred' },
    ])
    expect(catchUp).toEqual([])
    expect(resume).toEqual([])
  })

  it('does nothing for an over-limit gap on a plain scrolled-away wall', () => {
    // The user chose this history window. An excessive live-tail gap must preserve it. Normal
    // forward paging lets the user return to the tail.

    const { catchUp, resume, jumps } = run({
      agentTabs: [
        { id: 'scrolled-away', workerId: 'w1' },
      ],
      hasNewerMessages: () => true,
      caughtUpToLiveTail: () => false,
      isTailFillDeferred: () => false,
      getLastSeq: () => 10n,
      getLiveTailSeq: () => 10n + CATCH_UP_GAP_LIMIT + 1n,
    })
    expect(jumps).toEqual([])
    expect(catchUp).toEqual([])
    expect(resume).toEqual([])
  })

  it('does nothing for a caught-up tab', () => {
    const { catchUp, resume, jumps } = run({
      agentTabs: [
        { id: 'caught-up', workerId: 'w1' },
      ],
      caughtUpToLiveTail: () => true,
      getLastSeq: () => 10n,
      getLiveTailSeq: () => 10n,
    })
    expect(jumps).toEqual([])
    expect(catchUp).toEqual([])
    expect(resume).toEqual([])
  })
})

// Call the production handlers that handleAgentEvent selects, with actual stores.
// The separate replay-ownership cases exercise the dispatcher through registered transport listeners.
describe('enqueuePendingTerminalData', () => {
  it('buffers deltas and lets a snapshot clear prior frames', () => {
    const pending = new Map<string, PendingTerminalDataFrame[]>()
    enqueuePendingTerminalData(pending, 't1', {
      data: new Uint8Array([1]),
      isSnapshot: false,
      endOffset: 1n,
      replayComplete: false,
      ptySize: { cols: 80, rows: 24 },
    })
    enqueuePendingTerminalData(pending, 't1', {
      data: new Uint8Array([2]),
      isSnapshot: false,
      endOffset: 2n,
      replayComplete: false,
      ptySize: { cols: 80, rows: 24 },
    })
    enqueuePendingTerminalData(pending, 't1', {
      data: new Uint8Array([9]),
      isSnapshot: true,
      endOffset: 9n,
      replayComplete: true,
      ptySize: { cols: 80, rows: 24 },
    })
    expect(pending.get('t1')).toHaveLength(1)
    expect(pending.get('t1')![0]?.endOffset).toBe(9n)
  })

  it('caps the queue so a never-mounting terminal cannot grow it without bound', () => {
    const pending = new Map<string, PendingTerminalDataFrame[]>()
    // Exceed the frame limit. Retain only the newest MAX_PENDING_TERMINAL_FRAMES frames.
    let evicted = false
    for (let i = 0; i < MAX_PENDING_TERMINAL_FRAMES + 50; i++) {
      evicted = enqueuePendingTerminalData(pending, 't1', {
        data: new Uint8Array([i]),
        isSnapshot: false,
        endOffset: BigInt(i),
        replayComplete: false,
        ptySize: { cols: 80, rows: 24 },
      }) || evicted
    }
    expect(pending.get('t1')).toHaveLength(MAX_PENDING_TERMINAL_FRAMES)
    // The queue removes its oldest frames and retains its newest frame.
    expect(pending.get('t1')!.at(-1)!.endOffset).toBe(BigInt(MAX_PENDING_TERMINAL_FRAMES + 49))
    // The queue reports each eviction. The caller must request a full snapshot because incremental
    // output cannot restore the removed bytes.

    expect(evicted).toBe(true)
  })

  it('reports no eviction while the queue stays under the cap', () => {
    const pending = new Map<string, PendingTerminalDataFrame[]>()
    for (let i = 0; i < 3; i++) {
      expect(enqueuePendingTerminalData(pending, 't1', {
        data: new Uint8Array([i]),
        isSnapshot: false,
        endOffset: BigInt(i),
        replayComplete: false,
        ptySize: { cols: 80, rows: 24 },
      })).toBe(false)
    }
  })
})

describe('wireSessionInfoToUpdates', () => {
  it('preserves explicit zero token usage from the Worker', () => {
    expect(wireSessionInfoToUpdates({
      context_usage: {
        input_tokens: 0,
        cache_creation_input_tokens: 0,
        cache_read_input_tokens: 0,
        output_tokens: 0,
        context_tokens: 0,
      },
    }).contextUsage).toEqual({
      inputTokens: 0,
      cacheCreationInputTokens: 0,
      cacheReadInputTokens: 0,
      outputTokens: 0,
      contextTokens: 0,
    })
  })

  it.each([
    {
      title: 'the window and the threshold',
      wire: { window: 400_000, threshold: 367_000 },
      update: { window: 400_000, threshold: 367_000 },
    },
    {
      title: 'a window without a threshold',
      wire: { window: 1_000_000 },
      update: { window: 1_000_000 },
    },
    { title: 'an empty object, which withdraws the limits', wire: {}, update: {} },
    {
      title: 'no value that is not a positive count',
      wire: { window: 0, threshold: -1 },
      update: {},
    },
    {
      title: 'no value of another type',
      wire: { window: '400000', threshold: null },
      update: {},
    },
  ])('reads $title from auto_compact', ({ wire, update }) => {
    expect(wireSessionInfoToUpdates({ auto_compact: wire })).toEqual({ autoCompact: update })
  })

  it.each([null, 400_000, 'off', []])('ignores an unreadable auto_compact value: %j', (value) => {
    expect(wireSessionInfoToUpdates({ auto_compact: value })).toEqual({})
  })

  it('returns an empty object for undefined or empty payloads', () => {
    expect(wireSessionInfoToUpdates(undefined)).toEqual({})
    expect(wireSessionInfoToUpdates({})).toEqual({})
  })

  it('maps snake_case wire keys to the camelCase store shape', () => {
    const updates = wireSessionInfoToUpdates({
      total_cost_usd: 1.5,
      context_usage: { input_tokens: 100 },
    })
    expect(updates.totalCostUsd).toBe(1.5)
    expect(updates.contextUsage).toMatchObject({ inputTokens: 100 })
  })

  it('deep-maps rate_limits tiers', () => {
    const update = wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'merge',
        values: {
          five_hour: { status: 'allowed', utilization: 0.5 },
        },
      },
    })
    expect(update).toEqual({
      mode: 'merge',
      values: {
        five_hour: { status: 'allowed', utilization: 0.5 },
      },
    })
  })

  it('translates the amounts of a spend window and drops an amount of another type', () => {
    expect(wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'replace',
        values: {
          budget: {
            label: 'Monthly Budget',
            amount_used: 12.4,
            amount_limit: 50,
            amount_currency: 'USD',
          },
          malformed: { amount_used: '12.4', amount_limit: 50, amount_currency: 7 },
        },
      },
    })).toEqual({
      mode: 'replace',
      values: {
        budget: {
          label: 'Monthly Budget',
          amountUsed: 12.4,
          amountLimit: 50,
          amountCurrency: 'USD',
        },
        malformed: { amountLimit: 50 },
      },
    })
  })

  it('rejects a rate-limit update without a valid operation and values map', () => {
    expect(wireRateLimitUpdateFromSessionInfo(undefined)).toBeUndefined()
    expect(wireRateLimitUpdateFromSessionInfo({ rate_limits: [] })).toBeUndefined()
    expect(wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'append',
        values: {
          five_hour: { status: 'allowed' },
        },
      },
    })).toBeUndefined()
    expect(wireRateLimitUpdateFromSessionInfo({
      rate_limits: { mode: 'merge', values: [] },
    })).toBeUndefined()
  })

  // Check all eight tier fields so an omitted translation fails before a rate-limit popover displays an empty cell.
  it('translates every rate_limits tier field to its camelCase name', () => {
    const update = wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'replace',
        values: {
          five_hour: {
            rate_limit_type: 'five_hour',
            status: 'allowed_warning',
            utilization: 0.87,
            resets_at: 1_700_000_000,
            surpassed_threshold: 0.8,
            overage_status: 'allowed',
            overage_resets_at: 1_700_003_600,
            is_using_overage: true,
          },
        },
      },
    })
    expect(update).toEqual({
      mode: 'replace',
      values: {
        five_hour: {
          rateLimitType: 'five_hour',
          status: 'allowed_warning',
          utilization: 0.87,
          resetsAt: 1_700_000_000,
          surpassedThreshold: 0.8,
          overageStatus: 'allowed',
          overageResetsAt: 1_700_003_600,
          isUsingOverage: true,
        },
      },
    })
  })

  /**
   * Omit absent rate-limit fields. shallowEqual compares key counts, while toEqual ignores
   * undefined-valued keys. An explicit undefined field would therefore cause another store write
   * after serialization. Assert Object.keys also.
   */
  it('omits a tier field the payload does not carry, rather than setting it undefined', () => {
    const update = wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'merge',
        values: {
          five_hour: { status: 'allowed', is_using_overage: false },
        },
      },
    })
    const tier = update?.values.five_hour as Record<string, unknown> | undefined
    if (tier === undefined)
      throw new Error('expected the five_hour tier to be present')
    expect(Object.keys(tier).sort()).toEqual(['isUsingOverage', 'status'])
    // Preserve false. Omit only an absent or invalid field.
    expect(tier.isUsingOverage).toBe(false)

    const sparse = wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'merge',
        values: {
          five_hour: { status: 'allowed' },
        },
      },
    })
    const sparseTier = sparse?.values.five_hour
    if (sparseTier === undefined)
      throw new Error('expected the five_hour tier to be present')
    expect(Object.keys(sparseTier)).toEqual(['status'])
  })

  it('drops a tier field whose wire value is the wrong type', () => {
    const update = wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'merge',
        values: {
          five_hour: {
            status: 'allowed',
            utilization: '0.5',
            resets_at: '1700000000',
            is_using_overage: 'true',
            surpassed_threshold: null,
          },
        },
      },
    })
    expect(Object.keys(update?.values.five_hour ?? {})).toEqual(['status'])
  })

  it('skips a tier that is not an object at all', () => {
    const update = wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'merge',
        values: {
          five_hour: { status: 'allowed' },
          weekly: 'nonsense',
          monthly: null,
        },
      },
    })
    expect(update?.values).toEqual({
      five_hour: { status: 'allowed' },
    })
  })

  it('skips keys that are absent or fail their type guard', () => {
    // Kiro reports the context percentage through session info without a token count.
    expect(wireSessionInfoToUpdates({ total_cost_usd: 'free', context_usage: {} })).toEqual({})
  })

  // Kiro reports context percentage without a token count through this session-info path.
  // That update arrives independently of a transcript message.
  it('maps a context_usage that states the fill alone', () => {
    expect(wireSessionInfoToUpdates({
      context_usage: { usage_percent: 42.5 },
    })).toEqual({
      contextUsage: {
        inputTokens: 0,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
        usagePercent: 42.5,
      },
    })
  })

  it('maps a stated zero fill, and skips a fill that is no reading', () => {
    expect(wireSessionInfoToUpdates({
      context_usage: { usage_percent: 0 },
    }).contextUsage).toMatchObject({ usagePercent: 0 })
    expect(wireSessionInfoToUpdates({
      context_usage: { usage_percent: -3 },
    })).toEqual({})
    expect(wireSessionInfoToUpdates({
      context_usage: { usage_percent: '42' },
    })).toEqual({})
  })
})

/**
 * The offline sweep reads tabs from every account workspace. Filter them by worker ID so a
 * healthy worker retains its agents.
 */
describe('collectOfflineAgents', () => {
  // An explicit undefined override clears a default. An absent override retains it.
  // The partial type for each tab variant retains its fields, including terminal status.
  const tab = (over: Partial<AgentTab> | Partial<TerminalTab> | Partial<FileTab>): Tab => ({
    type: TabType.AGENT,
    id: 'a1',
    workspaceId: 'ws-1',
    workerId: 'w1',
    ...over,
  } as Tab)

  it('leaves agents on OTHER workers alone', () => {
    const agents = collectOfflineAgents([
      tab({ id: 'mine', workerId: 'w1' }),
      tab({ id: 'other-worker', workerId: 'w2' }),
      tab({ id: 'other-ws', workspaceId: 'ws-2', workerId: 'w2' }),
    ], new Set(['w1']))

    expect(agents.map(a => a.id), 'only the offline worker loses its stream').toEqual(['mine'])
  })

  it('collects the agents of every offline worker in one pass', () => {
    const agents = collectOfflineAgents([
      tab({ id: 'first', workerId: 'w1' }),
      tab({ id: 'second', workerId: 'w2' }),
      tab({ id: 'online', workerId: 'w3' }),
    ], new Set(['w1', 'w2']))

    expect(agents.map(a => a.id)).toEqual(['first', 'second'])
  })

  it('ignores every other tab kind', () => {
    const agents = collectOfflineAgents([
      tab({ type: TabType.TERMINAL, id: 'terminal', status: TerminalStatus.READY }),
      tab({ type: TabType.FILE, id: 'file' }),
    ], new Set(['w1']))

    expect(agents).toEqual([])
  })

  it('ignores tabs with no worker at all', () => {
    const agents = collectOfflineAgents([
      tab({ id: 'unhosted', workerId: undefined }),
    ], new Set(['w1']))

    expect(agents).toEqual([])
  })

  it('returns nothing when no worker is offline', () => {
    expect(collectOfflineAgents([
      tab({ workerId: 'w1' }),
    ], new Set())).toEqual([])
  })
})

/**
 * A lost connection can omit the events that clear live indicators. Clear those indicators
 * locally so they do not remain throughout the outage.
 */
describe('clearOfflineAgentState', () => {
  function seededStores() {
    const chatStore = createChatStore()
    const agentSessionStore = createAgentSessionStore()
    const agentActivityStore = createAgentActivityStore()
    chatStore.applyToolProgress('a1', { ...TOOL_A, elapsedMs: 30_000 })
    chatStore.applyToolProgress('a1', { ...TOOL_B, elapsedMs: 90_000 })
    agentSessionStore.applyProgress('a1', {
      revision: 1,
      thinkingTokens: 500,
      output: { bytes: 4096, minimum: true },
    })
    agentActivityStore.apply('a1', AgentActivityState.WORKING)
    return { chatStore, agentSessionStore, agentActivityStore }
  }

  it('drops every live indicator the outage would otherwise freeze', () => {
    createRoot((dispose) => {
      const s = seededStores()
      clearOfflineAgentState('a1', s)

      // These two tool badges must disappear during the outage.
      // Otherwise, their old duration labels remain for the entire outage.
      expect(s.chatStore.getToolProgress('a1', TOOL_A)).toBeUndefined()
      expect(s.chatStore.getToolProgress('a1', TOOL_B)).toBeUndefined()
      expect(s.agentSessionStore.getProgress('a1').thinkingTokens).toBeUndefined()
      expect(s.agentSessionStore.getProgress('a1').output).toBeUndefined()
      expect(s.agentSessionStore.getProgress('a1').revision).toBe(0)
      // The disconnected worker cannot report a settle. Remove the stored activity level.
      // The view then removes its spinner and unavailable Interrupt control.

      expect(s.agentActivityStore.isBusy('a1')).toBe(false)
      dispose()
    })
  })

  it('leaves another agent on a healthy worker untouched', () => {
    createRoot((dispose) => {
      const s = seededStores()
      s.chatStore.applyToolProgress('a2', { ...TOOL_A, elapsedMs: 60_000 })
      s.agentSessionStore.applyProgress('a2', { revision: 1, thinkingTokens: 700 })
      s.agentActivityStore.apply('a2', AgentActivityState.WORKING)

      clearOfflineAgentState('a1', s)

      expect(s.chatStore.getToolProgress('a2', TOOL_A)?.startedAtMs).toBeTypeOf('number')
      expect(s.agentSessionStore.getProgress('a2').thinkingTokens).toBe(700)
      expect(s.agentActivityStore.isBusy('a2')).toBe(true)
      dispose()
    })
  })

  it('is safe for an agent that has nothing live', () => {
    createRoot((dispose) => {
      const s = {
        chatStore: createChatStore(),
        agentSessionStore: createAgentSessionStore(),
        agentActivityStore: createAgentActivityStore(),
      }
      expect(() => clearOfflineAgentState('never-ran', s)).not.toThrow()
      dispose()
    })
  })
})

describe('useWorkspaceConnection offline worker cleanup', () => {
  it('clears startupPrompt on tabs hosted by a worker that goes offline while keeping online tabs intact', () => {
    const prompt = create(AgentStartupPromptSchema, {
      promptId: 'prompt-offline',
      title: 'Allow macOS Keychain access',
    })
    const tabs = makeTabStores()
    const { workerOnline } = tabs
    tabs.addAgent('offline-agent', {
      workerId: 'w-offline',
      agentStatus: AgentStatus.STARTING,
      startupPrompt: prompt,
    })
    tabs.addAgent('online-agent', {
      workerId: 'w-online',
      agentStatus: AgentStatus.STARTING,
      startupPrompt: prompt,
    }, { activate: false })

    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      useWorkspaceConnection({
        workerOnline,
        chatStore: createChatStore(),
        agentInputQueueStore: createAgentInputQueueStore(),
        view: tabs.view,
        metadata: tabs.metadata,
        visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
        controlStore: createControlStore(),
        quakeStore: createTestQuakeStore(),
        getActiveQuakeKeyId: () => null,
        agentSessionStore: createAgentSessionStore(),
        agentActivityStore: createAgentActivityStore(),
        repoGitStore: createRepoGitStore(),
        settingsLoading: createLoadingSignal(),
        getActiveWorkspaceId: () => WS,
      })
    })

    try {
      workerOnline.setOnline('w-offline', false)
      expect(tabs.view.getAgentTab('offline-agent')?.startupPrompt).toBeNull()
      expect(tabs.view.getAgentTab('online-agent')?.startupPrompt).toEqual(prompt)
      workerOnline.setOnline('w-offline', true)
      expect(tabs.view.getAgentTab('offline-agent')?.startupPrompt).toEqual(prompt)
    }
    finally {
      dispose()
    }
  })
})

/**
 * Suppress history-load toasts for a lost connection. Report a worker RPC refusal. Exercise
 * the real hook and actual Toast rule.
 */
describe('useWorkspaceConnection chat history load', () => {
  /**
   * A failed watch opening leaves the active agent with one unary recovery read.
   */
  function mountWithActiveAgent(listAgentMessagesRejectsWith: unknown) {
    vi.mocked(watchEventsViaChannel).mockRejectedValueOnce(channelNotOpenError())
    vi.mocked(workerAgent.listAgentMessages).mockReset().mockRejectedValue(listAgentMessagesRejectsWith)
    const tabs = makeTabStores()
    tabs.addAgent('a1', { workerId: 'w1' })
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      useWorkspaceConnection({
        workerOnline: tabs.workerOnline,
        chatStore: createChatStore(),
        agentInputQueueStore: createAgentInputQueueStore(),
        view: tabs.view,
        metadata: tabs.metadata,
        visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
        controlStore: createControlStore(),
        quakeStore: createTestQuakeStore(),
        getActiveQuakeKeyId: () => null,
        agentSessionStore: createAgentSessionStore(),
        agentActivityStore: createAgentActivityStore(),
        repoGitStore: createRepoGitStore(),
        settingsLoading: createLoadingSignal(),
        getActiveWorkspaceId: () => WS,
      })
    })
    return dispose
  }

  /** Let the load's promise chain settle. */
  async function settle() {
    for (let i = 0; i < 20; i++)
      await Promise.resolve()
  }

  it('stays silent when a dropped link is what failed the load', async () => {
    mockShowWarnToast.mockClear()
    const dispose = mountWithActiveAgent(channelNotOpenError())
    try {
      await settle()
      expect(workerAgent.listAgentMessages, 'the load has to have been attempted').toHaveBeenCalled()
      expect(mockShowWarnToast).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  it('stays silent when the drained channel is what failed the load', async () => {
    mockShowWarnToast.mockClear()
    const dispose = mountWithActiveAgent(new ChannelError('transport', 'channel disconnected'))
    try {
      await settle()
      expect(mockShowWarnToast).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  it('still announces a failure the worker itself reported', async () => {
    mockShowWarnToast.mockClear()
    const refusal = new ChannelError('rpc', 'agent not found', { code: 5 })
    const dispose = mountWithActiveAgent(refusal)
    try {
      await settle()
      expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to load chat history', refusal)
      expect(document.querySelector('.toast-message')).toHaveTextContent('agent not found')
    }
    finally {
      dispose()
    }
  })

  it('announces a failed reconcile-driven re-anchor instead of leaving it unhandled', async () => {
    // The loaded window remains behind the live tail by more than the catch-up limit.
    // The reconcile effect calls jumpToLatestMessages, whose LATEST request rejects.
    // The caller must catch the rejection and show the same toast.
    // Otherwise, each later recovery attempt produces an unhandled rejection.
    mockShowWarnToast.mockClear()
    const refusal = new ChannelError('rpc', 'agent not found', { code: 5 })
    vi.mocked(workerAgent.listAgentMessages).mockRejectedValue(refusal)
    const tabs = makeTabStores()
    tabs.addAgent('a1', { workerId: 'w1' })
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      const chatStore = createChatStore()
      chatStore.setMessages('a1', [
        { seq: 10n, id: 'm10', source: MessageSource.AGENT } as AgentChatMessage,
      ])
      chatStore.liveTail.bump('a1', 10n + CATCH_UP_GAP_LIMIT + 1n)
      useWorkspaceConnection({
        workerOnline: tabs.workerOnline,
        chatStore,
        agentInputQueueStore: createAgentInputQueueStore(),
        view: tabs.view,
        metadata: tabs.metadata,
        visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
        controlStore: createControlStore(),
        quakeStore: createTestQuakeStore(),
        getActiveQuakeKeyId: () => null,
        agentSessionStore: createAgentSessionStore(),
        agentActivityStore: createAgentActivityStore(),
        repoGitStore: createRepoGitStore(),
        settingsLoading: createLoadingSignal(),
        getActiveWorkspaceId: () => WS,
      })
    })
    try {
      await settle()
      expect(workerAgent.listAgentMessages, 'the re-anchor has to have been attempted').toHaveBeenCalled()
      expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to load chat history', refusal)
    }
    finally {
      dispose()
    }
  })
})

describe('useWorkspaceConnection replay ownership', () => {
  let dispose: (() => void) | undefined
  let restoreMarks: (() => void) | undefined

  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
    vi.mocked(watchEventsViaChannel).mockReset()
    vi.mocked(workerAgentInput.listAgentInputQueue).mockReset().mockResolvedValue(create(ListAgentInputQueueResponseSchema))
    vi.mocked(workerAgent.listAgentMessages).mockReset().mockResolvedValue(create(ListAgentMessagesResponseSchema))
    restoreMarks = vi.spyOn(workerAgent, 'listLandmarks').mockResolvedValue(create(ListLandmarksResponseSchema, { minSeq: 0n, maxSeq: 0n })).mockRestore
  })

  afterEach(() => {
    dispose?.()
    dispose = undefined
    restoreMarks?.()
    vi.mocked(watchEventsViaChannel).mockReset()
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  async function flushStream() {
    for (let i = 0; i < 10; i++)
      await Promise.resolve()
  }

  function mountReplay(initial: {
    mobile?: () => boolean
    cold?: boolean
    hydrateCatalog?: boolean
    viewportHeight?: number
    observedTail?: bigint
    cost?: number
    seq?: bigint
    status?: AgentStatus
    agentId?: string
    parentAgentId?: string
    rootAgentId?: string
    hydrated?: boolean
    workerId?: string
    relatedAgents?: Array<{ id: string, parentAgentId?: string, rootAgentId?: string, workerId?: string, workspaceId?: string, visible?: boolean, hydrated?: boolean }>
  } = {}) {
    const agentId = initial.agentId ?? 'a1'
    const catalog = vi.fn()
    const handles: Array<{ workerId: string, handle: WatchEventsHandle, emit: (event: AgentEvent) => void, end: () => void, requestId: () => bigint }> = []
    const transmitted: WatchEventsRequest[] = []
    const requests: Array<{ workerId: string, request: WatchEventsRequest }> = []
    const ownershipAtTransport: boolean[] = []
    const settled = vi.fn<(agentId: string, numToolUses?: number) => void>()
    let messageId = 0
    const stores = createRoot((close) => {
      dispose = close
      const tabs = makeTabStores()
      tabs.addAgent(agentId, {
        workerId: initial.workerId ?? 'w1',
        agentStatus: initial.status ?? AgentStatus.ACTIVE,
        hydrated: initial.hydrated ?? initial.rootAgentId !== undefined,
        ...(initial.parentAgentId === undefined
          ? {}
          : { parentAgentId: initial.parentAgentId }),
        ...(initial.rootAgentId === undefined
          ? {}
          : { rootAgentId: initial.rootAgentId }),
      })
      const primaryTile = () => {
        const tileId = tabs.view.getAgentTab(agentId)?.tileId
        if (!tileId)
          throw new Error('The primary agent requires its current placed leaf.')
        return tileId
      }
      for (const related of initial.relatedAgents ?? []) {
        let tileId: string | null
        if (related.workspaceId && related.workspaceId !== WS) {
          tileId = tabs.seedWorkspace(related.workspaceId, `${related.workspaceId}-root-tile`)
        }
        else {
          tileId = related.visible
            ? tabs.layoutStore.splitTile(primaryTile(), 'horizontal')
            : primaryTile()
        }
        if (!tileId)
          throw new Error('A visible related agent requires its own tile.')
        tabs.addAgent(related.id, {
          workerId: related.workerId ?? 'w1',
          agentStatus: AgentStatus.ACTIVE,
          hydrated: related.hydrated ?? related.rootAgentId !== undefined,
          ...(related.parentAgentId === undefined
            ? {}
            : { parentAgentId: related.parentAgentId }),
          ...(related.rootAgentId === undefined
            ? {}
            : { rootAgentId: related.rootAgentId }),
        }, { tileId, activate: related.visible ?? false })
      }
      tabs.selection.setActiveById(TabType.AGENT, agentId)
      const agentSessionStore = createAgentSessionStore()
      const chatStore = createChatStore()
      if (initial.viewportHeight !== undefined)
        chatStore.reportViewport(agentId, initial.viewportHeight, true)
      if (!initial.cold) {
        chatStore.setMessages(agentId, initial.seq === undefined
          ? []
          : [
              create(AgentChatMessageSchema, { id: 'initial', seq: initial.seq, source: MessageSource.USER }),
            ])
      }
      if (initial.observedTail !== undefined)
        chatStore.liveTail.bump(agentId, initial.observedTail)
      if (initial.cost !== undefined)
        agentSessionStore.updateInfo(agentId, { totalCostUsd: initial.cost })
      const agentActivityStore = createAgentActivityStore()
      const controlStore = createControlStore()
      const agentInputQueueStore = createAgentInputQueueStore()
      vi.mocked(watchEventsViaChannel).mockImplementation(async (workerId, request) => {
        const opening = fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, request)))
        transmitted.push(opening)
        requests.push({ workerId, request: opening })
        let requestId = request.updateId ?? 0n
        ownershipAtTransport.push(agentSessionStore.acceptsReplay(agentId, requestId))
        let listener: ((response: WatchEventsResponse) => void) | undefined
        let ended: (() => void) | undefined
        const handle: WatchEventsHandle = {
          update: vi.fn((next) => {
            requestId = next.updateId ?? 0n
            const update = fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, next)))
            transmitted.push(update)
            requests.push({ workerId, request: update })
          }),
          close: vi.fn(),
          onEvent: vi.fn((callback) => { listener = callback }),
          onEnd: (callback) => { ended = callback },
          onError: vi.fn(),
        }
        handles.push({
          workerId,
          handle,
          emit: event => listener?.(create(WatchEventsResponseSchema, {
            event: { case: 'agentEvent', value: event },
          })),
          end: () => ended?.(),
          requestId: () => requestId,
        })
        return handle
      })
      const { workerOnline } = tabs
      const { visibleKeyForTile } = createVisibleTileSelection({
        ...tabs,
        isMobileLayout: initial.mobile ?? (() => false),
        floatingTileIds: () => [],
      })
      const [missingCatalogs, setMissingCatalogs] = createStore<Record<string, CatalogFallbackReceipt | undefined>>({})
      if (initial.hydrateCatalog) {
        useTabHydrators({
          hubUserId: () => TEST_USER_ID,
          catalogFallbackReplayId: (id, workerId) => {
            const receipt = missingCatalogs[id]
            return receipt?.workerId === workerId ? receipt.replayId : undefined
          },
          view: tabs.view,
          metadata: tabs.metadata,
          needsOptionCatalog: tab => isTabOnScreen(tab, WS, visibleKeyForTile),
        })
      }
      useWorkspaceConnection({
        workerOnline,
        chatStore,
        agentInputQueueStore,
        view: tabs.view,
        metadata: tabs.metadata,
        setCatalogFallback: initial.hydrateCatalog ? setMissingCatalogs : catalog,
        visibleKeyForTile,
        controlStore,
        quakeStore: createTestQuakeStore(),
        getActiveQuakeKeyId: () => null,
        agentSessionStore,
        agentActivityStore,
        repoGitStore: createRepoGitStore(),
        settingsLoading: createLoadingSignal(),
        getActiveWorkspaceId: () => WS,
      })
      return {
        ...tabs,
        addAgent(id: string, meta: Record<string, unknown> = {}, opts: { tileId?: string, activate?: boolean } = {}) {
          tabs.addAgent(id, meta, { ...opts, tileId: opts.tileId ?? primaryTile() })
        },
        agentId,
        agentSessionStore,
        agentActivityStore,
        agentInputQueueStore,
        chatStore,
        controlStore,
      }
    })
    const emitMessage = (content: unknown, options: { seq?: bigint, replay?: boolean, replayId?: bigint, transcriptOnly?: boolean, origin?: string, previousSeq?: bigint } = {}) => {
      const current = handles.at(-1)
      if (!current)
        throw new Error('The test requires an open watch stream.')
      const replayId = options.replay
        ? options.replayId ?? transmitted.at(-1)?.agents.find(entry => entry.agentId === agentId)?.replayId
        : 0n
      if (replayId === undefined)
        throw new Error('A replay frame requires its actual transmitted identity.')
      messageId++
      const frame = receivedEvent({
        agentId,
        replay: options.replay ?? false,
        replayId,
        event: {
          case: 'agentMessage',
          value: create(AgentChatMessageSchema, {
            id: `wire-message-${messageId}`,
            seq: options.seq ?? BigInt(messageId),
            source: MessageSource.AGENT,
            agentProvider: AgentProvider.CLAUDE_CODE,
            content: new TextEncoder().encode(JSON.stringify(content)),
            contentCompression: ContentCompression.NONE,
            transcriptOnly: options.transcriptOnly ?? false,
          }),
        },
      }, options.origin ?? (options.replay ? agentId : ''))
      if (frame.replay && options.previousSeq !== undefined)
        frame.replay.previousSeq = options.previousSeq
      current.emit(frame)
      if (frame.event.case !== 'agentMessage')
        throw new Error('The fixture requires a message frame.')
      return frame.event.value
    }
    return {
      ...stores,
      handles,
      catalog,
      transmitted,
      requests,
      ownershipAtTransport,
      emitMessage,
      settled,
    }
  }

  /**
   * A frame as the fixtures state it: a replay flag and its identity, which
   * the wire carries as one ReplayOrigin together with the origin agent.
   */
  interface FrameInit {
    agentId?: string
    event?: MessageInitShape<typeof AgentEventSchema>['event']
    replay?: boolean
    replayId?: bigint
  }

  function receivedEvent(frame: FrameInit, origin = frame.replay
    ? frame.agentId ?? ''
    : '') {
    return create(AgentEventSchema, {
      ...(frame.agentId !== undefined
        ? { agentId: frame.agentId }
        : {}),
      ...(frame.event !== undefined
        ? { event: frame.event }
        : {}),
      ...(frame.replay
        ? {
            replay: { replayId: frame.replayId ?? 0n, agentId: origin },
          }
        : {}),
    })
  }

  function emitCatchUpStart(
    state: ReturnType<typeof mountReplay>,
    latestSeq: bigint,
    paging?: { replayPageLimit: number, messageReplaySkipped: boolean },
  ): void {
    const handle = state.handles.at(-1)!
    handle.emit(receivedEvent({
      agentId: state.agentId,
      replay: true,
      replayId: handle.requestId(),
      event: {
        case: 'catchUpStart',
        value: { latestSeq, ...paging },
      },
    }))
  }

  function acknowledgeReplay(state: ReturnType<typeof mountReplay>): void {
    const handle = state.handles.at(-1)!
    const listener = vi.mocked(handle.handle.onEvent).mock.calls[0]![0]
    const request = state.transmitted.at(-1)!
    listener(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: handle.requestId(),
          agentStates: request.agents.map(entry => ({ agentId: entry.agentId, replayId: entry.replayId })),
        },
      },
    }))
  }

  it.each([
    { intent: 'tail', retained: LIVE_TAIL_MESSAGE_LIMIT, missed: 0 },
    { intent: 'history', retained: RETAINED_MESSAGE_LIMIT, missed: 300 },
  ] as const)('keeps the $intent window without downloading its unchanged messages', async ({ intent, retained, missed }) => {
    const state = mountReplay({
      seq: BigInt(retained),
      viewportHeight: 384,
    })
    const { agentId, chatStore } = state
    const latestSeq = BigInt(retained + missed)
    const serverRows = Array.from({ length: retained + missed }, (_, index) => create(AgentChatMessageSchema, {
      id: `row-${index + 1}`,
      seq: BigInt(index + 1),
      source: MessageSource.USER,
    }))
    chatStore.setMessages(agentId, serverRows.slice(0, retained))
    chatStore.registerViewportReader(agentId, () => intent)
    await flushStream()
    acknowledgeReplay(state)
    state.handles[0]!.end()
    await vi.advanceTimersByTimeAsync(1000)
    await flushStream()
    acknowledgeReplay(state)
    const entry = state.transmitted.at(-1)?.agents.find(agent => agent.agentId === agentId)
    expect(state.handles).toHaveLength(2)
    expect(entry?.replayPageLimit).toBe(8)

    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockImplementation(async (_worker, request) => {
      const start = Number(request.cursorSeq)
      const end = start + request.limit!
      return create(ListAgentMessagesResponseSchema, {
        messages: serverRows.slice(start, end),
        hasMore: end < serverRows.length,
        latestSeq,
      })
    })

    emitCatchUpStart(state, latestSeq, { replayPageLimit: 8, messageReplaySkipped: missed > 16 })
    await vi.advanceTimersByTimeAsync(0)

    expect(listMessages).not.toHaveBeenCalled()
    expect(workerAgent.reconcileAgentMessages).toHaveBeenCalledExactlyOnceWith('w1', {
      agentId,
      retained: serverRows.slice(0, retained).map(({ seq, supplementalRevision }) => ({ seq, supplementalRevision })),
    }, {
      signal: expect.any(AbortSignal),
    })
    expect(chatStore.getLastSeq(agentId)).toBe(BigInt(retained))
    expect(chatStore.hasNewerMessages(agentId)).toBe(missed > 0)
  })

  it('reconciles the unchecked suffix and keeps a newer live revision', async () => {
    const state = mountReplay({ seq: 9n })
    const { agentId, chatStore } = state
    const rows = [7n, 8n, 9n].map(seq => create(AgentChatMessageSchema, {
      id: `row-${seq}`,
      seq,
      source: MessageSource.USER,
    }))
    chatStore.setMessages(agentId, rows)
    await flushStream()
    acknowledgeReplay(state)
    const revised = { ...rows[1]!, supplementalRevision: 1n, completion: MessageCompletion.INTERRUPTED }
    const live = { ...rows[2]!, supplementalRevision: 2n, completion: MessageCompletion.COMPLETE }
    const second = deferred<ReconcileAgentMessagesResponse>()
    const reconcile = vi.mocked(workerAgent.reconcileAgentMessages)
    reconcile.mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
      checkedMessages: 1,
      retractedSeqs: [7n],
    }))
      .mockReturnValueOnce(second.promise)

    emitCatchUpStart(state, 9n)
    await flushStream()
    expect(chatStore.getMessages(agentId).map(message => message.seq)).toEqual([8n, 9n])
    expect(reconcile.mock.calls.map(([, request]) => request.retained?.map(row => row.seq))).toEqual([
      [7n, 8n, 9n],
      [8n, 9n],
    ])
    chatStore.addMessage(agentId, live)
    second.resolve(create(ReconcileAgentMessagesResponseSchema, {
      checkedMessages: 2,
      revisedMessages: [
        revised,
        { ...rows[2]!, supplementalRevision: 1n, completion: MessageCompletion.ERROR },
      ],
    }))
    await flushStream()

    expect(chatStore.getMessages(agentId)).toEqual([revised, live])
  })

  it('discards a retained revision response after its watch closes', async () => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    acknowledgeReplay(state)
    const pending = deferred<ReconcileAgentMessagesResponse>()
    const reconcile = vi.mocked(workerAgent.reconcileAgentMessages).mockReturnValueOnce(pending.promise)
    emitCatchUpStart(state, 7n)
    await flushStream()
    const signal = reconcile.mock.calls[0]![2]?.signal

    state.handles[0]!.end()
    expect(signal?.aborted).toBe(true)
    pending.resolve(create(ReconcileAgentMessagesResponseSchema, {
      checkedMessages: 1,
      retractedSeqs: [7n],
    }))
    await flushStream()

    expect(state.chatStore.getLastSeq(state.agentId)).toBe(7n)
    expect(reconcile).toHaveBeenCalledTimes(1)
  })

  it('re-anchors with the effective replay size when a small-pane gap exceeds two pages', async () => {
    const state = mountReplay({ seq: 7n, viewportHeight: 384 })
    await flushStream()
    const entry = state.transmitted.at(-1)!.agents.find(agent => agent.agentId === state.agentId)
    expect(entry?.replayPageLimit).toBe(8)
    state.chatStore.reportViewport(state.agentId, 1400, true)
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockResolvedValue(pageReply(24n))

    emitCatchUpStart(state, 24n, { replayPageLimit: 8, messageReplaySkipped: true })
    await flushStream()

    expect(listMessages).toHaveBeenCalledExactlyOnceWith(
      'w1',
      { agentId: state.agentId, anchor: MessagePageAnchor.LATEST, limit: 8 },
      {
        signal: expect.any(AbortSignal),
      },
    )
    expect(state.chatStore.getLastSeq(state.agentId)).toBe(24n)
    expect(workerAgent.reconcileAgentMessages).not.toHaveBeenCalled()
  })

  it('preserves live to-dos and tasks while recovering a large gap', async () => {
    const s = mountReplay({ agentId: 'root-1', seq: 7n, viewportHeight: 384 })
    await flushStream()
    acknowledgeReplay(s)
    const pending = deferred<ReturnType<typeof pageReply>>()
    vi.mocked(workerAgent.listAgentMessages).mockReturnValueOnce(pending.promise)

    emitCatchUpStart(s, 24n, { replayPageLimit: 8, messageReplaySkipped: true })
    expect(workerAgent.listAgentMessages).toHaveBeenCalledOnce()
    const h = s.handles[0]!
    h.emit(rootTodosPublication(s.agentId, 'live'))
    h.emit(rootTasksPublication({ replay: false, value: 'live' }))
    pending.resolve(create(ListAgentMessagesResponseSchema, {
      messages: pageReply(24n).messages,
      latestSeq: 24n,
      todos: { todos: [create(TodoItemSchema, { id: 'stale', content: 'stale', status: TodoStatus.PENDING })] },
      backgroundTasks: { tasks: [create(BackgroundTaskItemSchema, { id: 'stale-task', status: BackgroundTaskStatus.RUNNING, kind: BackgroundTaskKind.SHELL })] },
    }))
    await flushStream()

    expect(s.chatStore.getLastSeq(s.agentId)).toBe(24n)
    expect(s.chatStore.todos.get(s.agentId).map(todo => todo.id)).toEqual(['live'])
    expect(s.chatStore.backgroundTasks.get(s.agentId).map(task => task.rowKey)).toEqual(['live-task'])
  })

  it('keeps a committed latest page when its forward fill fails', async () => {
    const state = mountReplay({ seq: 7n, viewportHeight: 384 })
    await flushStream()
    acknowledgeReplay(state)
    const latest = deferred<ReturnType<typeof pageReply>>()
    const refusal = new Error('Forward history is unavailable.')
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValueOnce(latest.promise).mockRejectedValueOnce(refusal)
    mockShowWarnToast.mockClear()

    emitCatchUpStart(state, 24n, { replayPageLimit: 8, messageReplaySkipped: true })
    const handle = state.handles.at(-1)!
    handle.emit(receivedEvent({
      agentId: state.agentId,
      replay: true,
      replayId: handle.requestId(),
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 25n, startTailSeq: 24n },
      },
    }))
    latest.resolve(pageReply(24n))
    await vi.advanceTimersByTimeAsync(0)

    expect(listMessages.mock.calls.map(([, request]) => [request.anchor, request.cursorSeq])).toEqual([
      [MessagePageAnchor.LATEST, undefined],
      [MessagePageAnchor.AFTER, 24n],
    ])
    expect(state.chatStore.getLastSeq(state.agentId)).toBe(24n)
    expect(state.chatStore.hasNewerMessages(state.agentId)).toBe(true)
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to load chat history', refusal)
    expect(workerAgent.reconcileAgentMessages).not.toHaveBeenCalled()
  })

  it('samples the loaded sequence again when a resized pane reconnects', async () => {
    const state = mountReplay({ seq: 7n, viewportHeight: 384 })
    await flushStream()
    const opening = state.transmitted.at(-1)!.agents.find(agent => agent.agentId === state.agentId)
    expect(opening?.cursorSeq).toBe(7n)
    expect(opening?.replayPageLimit).toBe(8)
    state.emitMessage({ type: 'assistant' }, { seq: 8n })
    state.emitMessage({ type: 'assistant' }, { seq: 9n })
    state.chatStore.reportViewport(state.agentId, 576, true)
    state.handles[0]!.end()
    await vi.advanceTimersByTimeAsync(1000)
    await flushStream()

    const reopened = state.transmitted.at(-1)!.agents.find(agent => agent.agentId === state.agentId)
    expect(reopened?.replayId).not.toBe(opening?.replayId)
    expect(reopened?.cursorSeq).toBe(9n)
    expect(reopened?.windowTailSeq).toBe(9n)
    expect(reopened?.replayPageLimit).toBe(12)
  })

  it('requests contiguous replay from the loaded tail when the observed tail is ahead', async () => {
    vi.mocked(workerAgent.listAgentMessages).mockImplementation(() => new Promise(() => {}))
    const state = mountReplay({ seq: 7n, observedTail: 14n, viewportHeight: 384 })
    await flushStream()

    expect(state.chatStore.liveTail.get(state.agentId)).toBe(14n)
    const entry = state.transmitted.at(-1)!.agents.find(agent => agent.agentId === state.agentId)
    expect(entry?.cursorSeq).toBe(7n)
    expect(entry?.windowTailSeq).toBe(7n)
    expect(entry?.replayPageLimit).toBe(8)
  })

  it('aborts the previous replay’s pending re-anchor when root hydration replaces its receipt', async () => {
    const state = mountReplay({ agentId: 'child-1', seq: 7n, viewportHeight: 384 })
    await flushStream()
    acknowledgeReplay(state)
    const latest = deferred<ReturnType<typeof pageReply>>()
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValue(latest.promise)
    emitCatchUpStart(state, 24n, { replayPageLimit: 8, messageReplaySkipped: true })
    const signal = listMessages.mock.calls[0]![2]!.signal!
    expect(signal.aborted).toBe(false)
    state.addAgent('root-1', { workerId: 'w1' }, { activate: false })
    state.metadata.patch('child-1', { rootAgentId: 'root-1', parentAgentId: 'root-1', hydrated: true })
    await flushStream()

    expect(signal.aborted).toBe(true)
    latest.resolve(pageReply(24n))
    await flushStream()
    expect(state.chatStore.getLastSeq(state.agentId)).toBe(7n)
  })

  it.each([10n, 11n])('checks the queried predecessor %s before jumping a sequence gap', async (previousSeq) => {
    const s = mountReplay({ seq: 10n })
    await flushStream()
    acknowledgeReplay(s)
    const entry = requestedEntry(s)
    const replay = { agentId: s.agentId, replayId: entry.replayId, previousSeq }
    s.handles[0]!.emit(create(AgentEventSchema, {
      agentId: s.agentId,
      replay,
      event: { case: 'agentMessage', value: { id: '12', seq: 12n, source: MessageSource.USER } },
    }))
    expect(s.chatStore.getLastSeq(s.agentId)).toBe(previousSeq === 10n ? 12n : 10n)
  })

  it('extends contiguous replay with one negotiated page at the gap limit', async () => {
    const state = mountReplay({ seq: 7n, viewportHeight: 384 })
    await flushStream()
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockResolvedValue(create(ListAgentMessagesResponseSchema, {
      messages: [
        ...state.chatStore.getMessages(state.agentId),
      ],
      latestSeq: 23n,
    }))
    emitCatchUpStart(state, 23n, { replayPageLimit: 8, messageReplaySkipped: false })
    await flushStream()
    listMessages.mockClear().mockResolvedValue(create(ListAgentMessagesResponseSchema, {
      messages: Array.from({ length: 8 }, (_, index) => ({
        id: `forward-${index}`,
        seq: BigInt(index + 16),
        source: MessageSource.USER,
      })),
      latestSeq: 23n,
    }))
    for (let seq = 8n; seq <= 15n; seq++)
      state.emitMessage({ type: 'assistant' }, { seq, replay: true })
    const handle = state.handles.at(-1)!
    handle.emit(receivedEvent({
      agentId: state.agentId,
      replay: true,
      replayId: handle.requestId(),
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 23n, startTailSeq: 23n },
      },
    }))
    await flushStream()

    expect(listMessages).toHaveBeenCalledExactlyOnceWith(
      'w1',
      {
        agentId: state.agentId,
        anchor: MessagePageAnchor.AFTER,
        cursorSeq: 15n,
        limit: 8,
      },
      {
        signal: expect.any(AbortSignal),
      },
    )
    expect(state.chatStore.getMessages(state.agentId).map(row => row.seq)).toEqual(
      Array.from({ length: 17 }, (_, index) => BigInt(index + 7)),
    )
  })

  function replayFrame(s: ReturnType<typeof mountReplay>, event: NonNullable<FrameInit['event']>, agentId = s.agentId, replayId = requestedEntry(s, agentId).replayId) {
    s.handles.at(-1)!.emit(receivedEvent({ agentId, replay: true, replayId, event }))
  }

  it('lands a single page across selection and acknowledgment', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    expect(requestedEntry(s).replay).toBe(WatchReplayMode.INITIAL_PAGE)
    acknowledgeReplay(s)
    emitCatchUpStart(s, 1n)
    replayFrame(s, { case: 'initialPage', value: pageReply(1n) })
    replayFrame(s, { case: 'initialPage', value: pageReply(99n) })
    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 1n } })
    await flushStream()
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
    expect(s.chatStore.getLastSeq(s.agentId)).toBe(1n)
    expect(s.transmitted).toHaveLength(1)
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  it('reads another page when retraction invalidates every initial row', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    vi.mocked(workerAgent.listAgentMessages).mockResolvedValue(pageReply(6n))
    retractReplayRows(s, 7n)
    replayFrame(s, { case: 'initialPage', value: pageReply(7n) })
    await flushStream()
    expect(s.chatStore.getMessages(s.agentId).map(row => row.seq)).toEqual([6n])
    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(true)
    expect(workerAgent.listAgentMessages).toHaveBeenCalledOnce()
  })

  it.each(['initialReplayFailed', 'catchUpComplete'] as const)('waits for a usable page at %s before seeding landmarks', async (kind) => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const pending = deferred<ReturnType<typeof pageReply>>()
    vi.mocked(workerAgent.listAgentMessages).mockReturnValueOnce(pending.promise)
    retractReplayRows(s, 7n)
    replayFrame(s, { case: 'initialPage', value: pageReply(7n) })
    replayFrame(s, { case: kind, value: {} })
    await flushStream()

    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(false)
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()

    pending.resolve(initialPageWithCost(6n, 2))
    await flushStream()

    expect(s.chatStore.getMessages(s.agentId).map(row => row.seq)).toEqual([6n])
    expect(s.agentSessionStore.getInfo(s.agentId).totalCostUsd).toBe(2)
    expect(workerAgent.listAgentMessages).toHaveBeenCalledOnce()
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  it('releases a failed landing retry without seeding landmarks or accepting late history', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const failure = new Error('History read failed')
    vi.mocked(workerAgent.listAgentMessages).mockRejectedValueOnce(failure)
    retractReplayRows(s, 7n)
    replayFrame(s, { case: 'initialPage', value: pageReply(7n) })
    replayFrame(s, { case: 'initialReplayFailed', value: {} })
    await flushStream()
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to load chat history', failure)
    expect(s.chatStore.isFetchingOlder(s.agentId)).toBe(false)
    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(false)
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()
    replayFrame(s, { case: 'initialPage', value: initialPageWithCost(6n, 4) })
    expect(s.agentSessionStore.getInfo(s.agentId).totalCostUsd).toBeUndefined()
    expect(s.chatStore.getMessages(s.agentId)).toEqual([])
  })

  it('seeds landmarks at catchUpComplete when a history viewport jump already fulfilled initial load', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    // Simulate seekFromHistory loading messages around an older landmark before initialPage arrives.
    s.chatStore.setMessages(s.agentId, [create(AgentChatMessageSchema, {
      id: 'row-1',
      seq: 1n,
      source: MessageSource.USER,
    })])
    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(true)

    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 1n } })
    await flushStream()

    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  it('seeds landmarks once an in-flight history viewport jump completes after catchUpComplete', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    let intent: 'jumping' | 'history' = 'jumping'
    s.chatStore.registerViewportReader(s.agentId, () => intent)

    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 1n } })
    await flushStream()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()

    intent = 'history'
    s.chatStore.setMessages(s.agentId, [create(AgentChatMessageSchema, {
      id: 'row-1',
      seq: 1n,
      source: MessageSource.USER,
    })])
    await flushStream()

    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  it('seeds landmarks when an initial replay stream closes while a history viewport jump is pending', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    let intent: 'jumping' | 'history' = 'jumping'
    s.chatStore.registerViewportReader(s.agentId, () => intent)

    // Stream closes before initialPage lands while a history viewport jump is in flight.
    s.handles[0]!.end()
    await flushStream()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()

    intent = 'history'
    s.chatStore.setMessages(s.agentId, [create(AgentChatMessageSchema, {
      id: 'row-1',
      seq: 1n,
      source: MessageSource.USER,
    })])
    await flushStream()

    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  it('drops deferred landmark seeding when a pending history viewport jump aborts without completing initial load', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const [intent, setIntent] = createSignal<'jumping' | 'history'>('jumping')
    s.chatStore.registerViewportReader(s.agentId, intent)

    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 1n } })
    await flushStream()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()

    // Jump aborts back to history without marking initial load complete.
    setIntent('history')
    await flushStream()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()

    // A later message arrival must not trigger stale deferred landmark seeding.
    s.chatStore.setMessages(s.agentId, [create(AgentChatMessageSchema, {
      id: 'row-1',
      seq: 1n,
      source: MessageSource.USER,
    })])
    await flushStream()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()
  })

  it('seeds landmarks when a history viewport jump supersedes an in-flight recoverInitial load', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const pendingRecovery = deferred<ReturnType<typeof pageReply>>()
    vi.mocked(workerAgent.listAgentMessages).mockReturnValueOnce(pendingRecovery.promise)

    // catchUpComplete without initialPage starts unary recoverInitial.
    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 5n } })
    await flushStream()
    expect(workerAgent.listAgentMessages).toHaveBeenCalledOnce()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()

    // A history viewport jump starts and supersedes the in-flight recovery load.
    const [intent, setIntent] = createSignal<'jumping' | 'history'>('jumping')
    s.chatStore.registerViewportReader(s.agentId, intent)
    pendingRecovery.reject(new DOMException('superseded', 'AbortError'))
    await flushStream()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()

    // Once the jump delivers its messages and settles back to history, the unified coordinator seeds landmarks.
    s.chatStore.setMessages(s.agentId, [create(AgentChatMessageSchema, {
      id: 'row-5',
      seq: 5n,
      source: MessageSource.USER,
    })])
    setIntent('history')
    await flushStream()
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  function taskPart(event: AgentEvent, more: boolean) {
    if (event.event.case !== 'backgroundTasksChanged' || !event.replay)
      throw new Error('Expected a replayed task list')
    return create(AgentEventSchema, {
      agentId: event.agentId,
      replay: { ...event.replay, recoveryReason: ReplayFailureReason.DELIVERY_REJECTED, listContinues: more },
      event: { case: 'backgroundTasksPart', value: toBinary(AgentBackgroundTaskSnapshotSchema, event.event.value) },
    })
  }

  it.each([0, 1])('counts the recovered list once with %i bytes over the cap', async (excess) => {
    const s = mountReplay({ cold: true, agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    acknowledgeReplay(s)
    const replayId = requestedEntry(s).replayId
    const parts = ['alpha', 'beta'].map(value => rootTasksPublication({ replayId, value }))
    const tasks = parts.flatMap(part => part.event.case === 'backgroundTasksChanged' ? part.event.value.tasks : [])
    const whole = toBinary(AgentBackgroundTaskSnapshotSchema, create(AgentBackgroundTaskSnapshotSchema, { tasks }))
    recoveryBudget.bytes = whole.length - excess
    onTestFinished(() => {
      recoveryBudget.bytes = undefined
    })
    for (const [index, part] of parts.entries())
      s.handles[0]!.emit(taskPart(part, index === 0))
    expect(s.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(excess ? [] : ['alpha-task', 'beta-task'])
  })

  it.each(['complete', 'live', 'failed'] as const)('applies a recovered root list atomically on the child receipt (%s)', async (mode) => {
    const s = mountReplay({ cold: true, agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    acknowledgeReplay(s)
    replayFrame(s, { case: 'initialPage', value: pageReply(1n) })
    const h = s.handles[0]!
    const replayId = requestedEntry(s).replayId
    const tasks = () => s.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)
    const part = (value: string, more: boolean) => h.emit(taskPart(rootTasksPublication({ replayId, value }), more))
    part('a', true)
    expect(tasks()).toEqual([])
    if (mode === 'live')
      h.emit(rootTasksPublication({ replay: false, value: 'new' }))
    if (mode !== 'failed')
      part('b', false)
    replayFrame(s, { case: mode === 'failed' ? 'initialReplayFailed' : 'catchUpComplete', value: { latestSeq: 1n } })
    await flushStream()
    expect(tasks()).toEqual(mode === 'failed' ? [] : mode === 'live' ? ['new-task'] : ['a-task', 'b-task'])
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
    part('late', false)
    expect(tasks()).not.toContain('late-task')
  })

  it.each([false, true])('reports an unresolved root task read unless a live list arrived (%s)', async (live) => {
    const s = mountReplay({ cold: true, agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    acknowledgeReplay(s)
    replayFrame(s, { case: 'initialPage', value: pageReply(1n) })
    if (live)
      s.handles[0]!.emit(rootTasksPublication({ replay: false, value: 'live' }))
    replayFrame(s, {
      case: 'initialReplayFailed',
      value: {
        latestSeq: 1n,
        failedParts: [
          { ownerId: 'root-1', part: ReplayFailure_Part.BACKGROUND_TASKS, reason: ReplayFailureReason.READ_FAILED },
          { ownerId: 'unrelated', part: ReplayFailure_Part.BACKGROUND_TASKS, reason: ReplayFailureReason.READ_FAILED },
        ],
      },
    })
    await flushStream()
    expect(Boolean(s.chatStore.backgroundTasks.loadFailed('root-1'))).toBe(!live)
    expect(s.chatStore.backgroundTasks.loadFailed('unrelated')).toBeFalsy()
    expect(s.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(live ? ['live-task'] : [])
    expect(workerAgentInput.listAgentInputQueue).not.toHaveBeenCalled()
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
  })

  it('keeps a malformed task part from publishing a suffix or discarding recovered to-dos', async () => {
    const s = mountReplay({ cold: true, agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    acknowledgeReplay(s)
    const h = s.handles[0]!
    const replayId = requestedEntry(s).replayId
    const part = taskPart(rootTasksPublication({ replayId }), true)
    part.event = { case: 'backgroundTasksPart', value: new Uint8Array([0x0A, 0xFF]) }
    h.emit(part)
    h.emit(taskPart(rootTasksPublication({ replayId }), false))
    const replay = { agentId: s.agentId, replayId, recoveryReason: ReplayFailureReason.DELIVERY_REJECTED }
    for (const id of ['a', 'b']) {
      const value = toBinary(AgentTodoSnapshotSchema, create(AgentTodoSnapshotSchema, { todos: [{ id, content: id }] }))
      h.emit(create(AgentEventSchema, {
        agentId: 'root-1',
        replay: { ...replay, listContinues: id === 'a' },
        event: { case: 'todosPart', value },
      }))
    }
    expect(s.chatStore.backgroundTasks.get('root-1')).toEqual([])
    expect(s.chatStore.todos.get('root-1').map(todo => todo.id)).toEqual(['a', 'b'])
  })

  it('keeps newer live tool fields while restoring missing session fields for a cold replay', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    replayFrame(s, { case: 'initialPage', value: pageReply(1n) })
    const identity = { agentSessionId: 'session', spanId: 'one' }
    const progress = (fields: Record<string, unknown>, replay: boolean) =>
      s.emitMessage({
        type: 'agent_session_info',
        info: { running_tool: { agent_session_id: 'session', span_id: 'one', ...fields } },
      }, { seq: -1n, replay })
    progress({ output_tail: 'new', permission_check: null }, false)
    progress({ output_tail: 'old', permission_check: true, elapsed_ms: 10 }, true)
    const tool = s.chatStore.getToolProgress(s.agentId, identity)
    expect(tool?.outputTail).toBe('new')
    expect(tool?.permissionCheck).toBeUndefined()
    expect(tool?.startedAtMs).toBeDefined()
    s.emitMessage({ type: 'agent_session_info', info: { running_tool: null } }, { seq: -1n })
    progress({ permission_check: true }, true)
    expect(s.chatStore.getToolProgress(s.agentId, identity)).toBeUndefined()
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
  })

  it('restores session metadata from the unary page after scoped replay failure', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    vi.mocked(workerAgent.listAgentMessages).mockResolvedValueOnce(initialPageWithCost(1n, 2))

    replayFrame(s, { case: 'initialReplayFailed', value: { latestSeq: 1n } })
    await flushStream()

    expect(s.chatStore.getMessages(s.agentId).map(row => row.seq)).toEqual([1n])
    expect(s.agentSessionStore.getInfo(s.agentId).totalCostUsd).toBe(2)
    expect(s.agentSessionStore.acceptsReplay(s.agentId, requestedEntry(s).replayId)).toBe(false)
    expect(workerAgent.listAgentMessages).toHaveBeenCalledOnce()
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  it('preserves session metadata from a live row during unary page recovery', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const pending = deferred<ReturnType<typeof pageReply>>()
    vi.mocked(workerAgent.listAgentMessages).mockReturnValueOnce(pending.promise)

    replayFrame(s, { case: 'initialReplayFailed', value: { latestSeq: 1n } })
    s.emitMessage({ type: 'result', subtype: 'success', total_cost_usd: 7 }, { seq: 2n })
    pending.resolve(initialPageWithCost(1n, 2))
    await flushStream()

    expect(s.chatStore.getMessages(s.agentId).map(row => row.seq)).toEqual([1n, 2n])
    expect(s.agentSessionStore.getInfo(s.agentId).totalCostUsd).toBe(7)
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
  })

  function initialPageWithCost(seq: bigint, cost: number) {
    const page = pageReply(seq)
    return create(ListAgentMessagesResponseSchema, {
      ...page,
      messages: [create(AgentChatMessageSchema, {
        ...page.messages[0]!,
        source: MessageSource.AGENT,
        agentProvider: AgentProvider.CLAUDE_CODE,
        content: new TextEncoder().encode(JSON.stringify({ type: 'result', subtype: 'success', total_cost_usd: cost })),
        contentCompression: ContentCompression.NONE,
      })],
    })
  }

  it.each(['initialReplayFailed', 'catchUpComplete'] as const)('recovers a missing page once at %s', async (kind) => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    vi.mocked(workerAgent.listAgentMessages).mockResolvedValue(pageReply(1n))
    const failedParts = kind === 'initialReplayFailed'
      ? [
          { ownerId: s.agentId, part: ReplayFailure_Part.PAGE, reason: ReplayFailureReason.READ_FAILED },
          { ownerId: s.agentId, part: ReplayFailure_Part.INPUT_QUEUE, reason: ReplayFailureReason.READ_FAILED },
        ]
      : []
    replayFrame(s, { case: kind, value: { latestSeq: 1n, failedParts } })
    replayFrame(s, { case: kind, value: { latestSeq: 1n, failedParts } })
    await flushStream()
    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(true)
    expect(workerAgent.listAgentMessages).toHaveBeenCalledOnce()
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
    expect(s.catalog).toHaveBeenLastCalledWith(s.agentId, { workerId: 'w1', replayId: requestedEntry(s).replayId })
    expect(workerAgentInput.listAgentInputQueue).toHaveBeenCalledTimes(kind === 'initialReplayFailed' ? 1 : 0)
  })

  it.each([0n, undefined])('keeps a landed page and queue on metadata refusal with end %s', async (latestSeq) => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    emitCatchUpStart(s, 3n)
    replayFrame(s, { case: 'initialPage', value: pageReply(3n) })
    s.emitMessage({ type: 'assistant' }, { seq: 4n })
    replayFrame(s, { case: 'inputQueueChanged', value: { snapshot: { revision: 3n, items: [{ id: 'pending' }] } } })
    replayFrame(s, { case: 'initialReplayFailed', value: { startTailSeq: 3n, ...(latestSeq === undefined ? {} : { latestSeq }) } })
    await flushStream()
    expect(s.chatStore.getMessages(s.agentId).map(row => row.seq)).toEqual(latestSeq === undefined ? [3n, 4n] : [4n])
    expect(workerAgentInput.listAgentInputQueue).not.toHaveBeenCalled()
    expect(s.agentInputQueueStore.get(s.agentId)?.items[0]?.id).toBe('pending')
    expect(s.catalog).toHaveBeenLastCalledWith(s.agentId, { workerId: 'w1', replayId: requestedEntry(s).replayId })
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
    expect(vi.mocked(workerAgent.listAgentMessages).mock.calls.filter(([, req]) => req.anchor === MessagePageAnchor.LATEST)).toHaveLength(0)
  })

  it.each(['empty', 'missing'] as const)('reads options only when the replay catalog is missing (%s)', async (catalog) => {
    const agentId = 'a1'
    const listAgents = vi.spyOn(workerAgent, 'listAgents').mockResolvedValue(create(ListAgentsResponseSchema, {
      agents: [{ id: agentId, optionGroups: [{
        id: 'model',
        currentValue: 'fallback-model',
        options: [{ id: 'fallback-model', name: 'Fallback Model' }],
      }] }],
    }))
    const s = mountReplay({ agentId, cold: true, hydrateCatalog: true })
    await flushStream()
    acknowledgeReplay(s)
    replayFrame(s, { case: 'initialPage', value: {} })
    if (catalog === 'empty')
      replayFrame(s, { case: 'optionGroupsChanged', value: {} })
    await flushStream()
    expect(listAgents).not.toHaveBeenCalled()

    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 0n } })
    await flushStream()
    expect(s.chatStore.isInitialLoadComplete(agentId)).toBe(true)
    if (catalog === 'empty') {
      expect(listAgents).not.toHaveBeenCalled()
    }
    else {
      expect(listAgents).toHaveBeenCalledExactlyOnceWith('w1', { tabIds: [agentId] })
      expect(s.metadata.get(agentId)?.optionValues?.model).toBe('fallback-model')
    }
  })

  it('does not recover a cold replay when the page unloads', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    expect(s.agentSessionStore.acceptsReplay(s.agentId, requestedEntry(s).replayId)).toBe(true)
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()

    window.dispatchEvent(new Event('beforeunload'))
    await flushStream()

    expect(s.handles[0]!.handle.close).toHaveBeenCalledOnce()
    expect(s.agentSessionStore.acceptsReplay(s.agentId, requestedEntry(s).replayId)).toBe(false)
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
    expect(s.catalog.mock.calls.every(([, receipt]) => receipt === undefined)).toBe(true)
  })

  it('aborts an in-flight recovery when the page unloads', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const pending = deferred<ReturnType<typeof pageReply>>()
    const listMessages = vi.mocked(workerAgent.listAgentMessages).mockReturnValueOnce(pending.promise)
    replayFrame(s, { case: 'initialReplayFailed', value: { latestSeq: 1n } })
    await flushStream()
    expect(listMessages).toHaveBeenCalledOnce()
    const signal = listMessages.mock.calls[0]![2]?.signal
    expect(signal?.aborted).toBe(false)

    window.dispatchEvent(new Event('beforeunload'))
    expect(signal?.aborted).toBe(true)
    pending.resolve(pageReply(1n))
    await flushStream()

    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(false)
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()
  })

  it('ignores a late queue recovery after a new lifetime and accepts an empty option catalog', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const held = deferred<ReturnType<typeof create<typeof ListAgentInputQueueResponseSchema>>>()
    vi.mocked(workerAgentInput.listAgentInputQueue).mockReturnValueOnce(held.promise)
    replayFrame(s, { case: 'initialPage', value: {} })
    replayFrame(s, { case: 'optionGroupsChanged', value: {} })
    replayFrame(s, {
      case: 'initialReplayFailed',
      value: {
        latestSeq: 0n,
        failedParts: [{ ownerId: s.agentId, part: ReplayFailure_Part.INPUT_QUEUE, reason: ReplayFailureReason.DELIVERY_REJECTED }],
      },
    })
    expect(s.catalog.mock.calls.every(([, receipt]) => receipt === undefined)).toBe(true)
    expect(workerAgentInput.listAgentInputQueue).toHaveBeenCalledExactlyOnceWith('w1', { agentId: s.agentId }, { retryUnavailable: false, signal: expect.any(AbortSignal) })
    s.handles[0]!.end()
    await vi.advanceTimersByTimeAsync(1000)
    held.resolve(create(ListAgentInputQueueResponseSchema, { snapshot: { revision: 5n } }))
    await flushStream()
    expect(s.agentInputQueueStore.get(s.agentId)).toBeUndefined()
  })

  it.each([WatchRejectionReason.LOOKUP_FAILED, WatchRejectionReason.FORBIDDEN, WatchRejectionReason.NOT_FOUND])('does not bypass watch rejection %s', async (reason) => {
    const s = mountReplay({ cold: true })
    await flushStream()
    const h = s.handles[0]!
    vi.mocked(h.handle.onEvent).mock.calls[0]![0](create(WatchEventsResponseSchema, { event: { case: 'updateAck', value: {
      updateId: h.requestId(),
      rejectedAgents: [{ entityId: s.agentId, reason }],
    } } }))
    await flushStream()
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
    expect(s.catalog.mock.calls.every(([, receipt]) => receipt === undefined)).toBe(true)
    expect(s.chatStore.isFetchingOlder(s.agentId)).toBe(false)
  })

  it('refreshes landmarks once when a warm replay finishes', async () => {
    const state = mountReplay({ seq: 1n })
    await flushStream()
    const listLandmarks = vi.mocked(workerAgent.listLandmarks)
    listLandmarks.mockClear()
    acknowledgeReplay(state)
    const handle = state.handles.at(-1)!
    handle.emit(receivedEvent({
      agentId: state.agentId,
      replay: true,
      replayId: handle.requestId(),
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 1n, startTailSeq: 1n },
      },
    }))
    await flushStream()

    expect(listLandmarks).toHaveBeenCalledTimes(1)
  })

  it('keeps an explicit oldest request during large-gap reconciliation', async () => {
    const state = mountReplay({ seq: 100n })
    await flushStream()
    const oldest = deferred<ReturnType<typeof pageReply>>()
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockImplementation((_worker, request) => request.anchor === MessagePageAnchor.OLDEST
      ? oldest.promise
      : Promise.resolve(pageReply(1n)))

    const home = state.chatStore.jumpToOldestMessages('w1', state.agentId)
    emitCatchUpStart(state, 100n + CATCH_UP_GAP_LIMIT + 1n)

    expect(listMessages.mock.calls.some(([, req]) => req.anchor === MessagePageAnchor.LATEST)).toBe(false)
    expect(listMessages.mock.calls[0]![2]?.signal?.aborted).toBe(false)
    oldest.resolve(pageReply(1n))
    await expect(home).resolves.toBe(true)
  })

  it('keeps an explicit oldest request when retraction empties the loaded window', async () => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    acknowledgeReplay(state)
    const oldest = deferred<ReturnType<typeof pageReply>>()
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValue(oldest.promise)

    const home = state.chatStore.jumpToOldestMessages('w1', state.agentId)
    state.handles.at(-1)!.emit(receivedEvent({
      agentId: state.agentId,
      event: {
        case: 'messagesRetracted',
        value: {
          seqs: [7n],
        },
      },
    }))
    expect(state.chatStore.getMessages(state.agentId)).toEqual([])
    expect(listMessages.mock.calls[0]![2]?.signal?.aborted).toBe(false)

    oldest.resolve(pageReply(1n))
    await expect(home).resolves.toBe(true)
    await flushStream()

    expect(listMessages.mock.calls.map(([, request]) => request.anchor)).toEqual([MessagePageAnchor.OLDEST])
    expect(state.chatStore.getMessages(state.agentId).map(row => row.seq)).toEqual([1n])
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(false)
  })

  function retractReplayRows(state: ReturnType<typeof mountReplay>, ...seqs: bigint[]): void {
    state.handles.at(-1)!.emit(receivedEvent({
      agentId: state.agentId,
      event: {
        case: 'messagesRetracted',
        value: { seqs },
      },
    }))
  }

  it('recovers an empty retracted window after a transient latest request failure', async () => {
    const state = mountReplay({ seq: 7n, viewportHeight: 384 })
    await flushStream()
    acknowledgeReplay(state)
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear()
      .mockRejectedValueOnce(new Error('The history request failed.'))
      .mockResolvedValue(pageReply(6n))

    retractReplayRows(state, 7n)
    await vi.advanceTimersByTimeAsync(1000)
    await flushStream()

    expect(listMessages.mock.calls.map(([, request]) => [request.anchor, request.limit])).toEqual([
      [MessagePageAnchor.LATEST, 8],
      [MessagePageAnchor.LATEST, 8],
    ])
    expect(state.chatStore.getMessages(state.agentId).map(row => row.seq)).toEqual([6n])
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(false)
  })

  it('stops retrying a failed deletion recovery while retaining the pending anchor', async () => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    acknowledgeReplay(state)
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockRejectedValue(new Error('The history request failed.'))

    retractReplayRows(state, 7n)
    await vi.advanceTimersByTimeAsync(1000)
    await flushStream()

    expect(listMessages).toHaveBeenCalledTimes(2)
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(true)
  })

  it('does not let retained refresh start a third deletion recovery request', async () => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    acknowledgeReplay(state)
    const latest = deferred<ReturnType<typeof pageReply>>()
    const refusal = new Error('Latest history is unavailable.')
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValueOnce(latest.promise).mockRejectedValue(refusal)

    retractReplayRows(state, 7n)
    expect(listMessages).toHaveBeenCalledTimes(1)
    emitCatchUpStart(state, 6n)
    await flushStream()
    latest.reject(refusal)
    await vi.advanceTimersByTimeAsync(0)

    expect(listMessages.mock.calls.map(([, request]) => request.anchor)).toEqual([
      MessagePageAnchor.LATEST,
      MessagePageAnchor.LATEST,
    ])
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(true)
    expect(state.chatStore.getMessages(state.agentId)).toEqual([])

    listMessages.mockClear().mockResolvedValue(pageReply(6n))
    const openWatch = vi.mocked(watchEventsViaChannel).getMockImplementation()
    if (!openWatch)
      throw new Error('The reconnect fixture needs a watch implementation.')
    vi.mocked(watchEventsViaChannel).mockImplementationOnce(async (workerId, request) => {
      const reopened = await openWatch(workerId, request)
      const buffered: WatchEventsHandle = {
        ...reopened,
        onEvent(listener) {
          reopened.onEvent(listener)
          acknowledgeReplay(state)
        },
      }
      return buffered
    })
    state.handles.at(-1)!.end()
    expect(listMessages).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1000)
    await flushStream()
    expect(state.handles).toHaveLength(2)

    expect(listMessages.mock.calls.map(([, request]) => request.anchor)).toEqual([MessagePageAnchor.LATEST])
    expect(state.chatStore.getLastSeq(state.agentId)).toBe(6n)
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(false)
  })

  it('recovers a window emptied by retained refresh and preserves a concurrent live row', async () => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    acknowledgeReplay(state)
    const latest = deferred<ReturnType<typeof pageReply>>()
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValueOnce(latest.promise)
    vi.mocked(workerAgent.reconcileAgentMessages).mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
      checkedMessages: 1,
      retractedSeqs: [7n],
    }))

    emitCatchUpStart(state, 7n)
    await flushStream()
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(true)
    expect(listMessages.mock.calls.map(([, request]) => request.anchor)).toEqual([MessagePageAnchor.LATEST])
    state.emitMessage({ type: 'assistant' }, { seq: 8n })
    latest.resolve(pageReply(6n))
    await vi.advanceTimersByTimeAsync(0)

    expect(state.chatStore.getMessages(state.agentId).map(row => row.seq)).toEqual([6n, 8n])
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(false)
    expect(listMessages).toHaveBeenCalledTimes(1)
  })

  it('keeps recovering when retraction removes the entire latest reply', async () => {
    const state = mountReplay({ seq: 8n })
    await flushStream()
    acknowledgeReplay(state)
    const stale = deferred<ReturnType<typeof pageReply>>()
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValueOnce(stale.promise).mockResolvedValue(pageReply(6n))

    retractReplayRows(state, 8n)
    expect(listMessages).toHaveBeenCalledTimes(1)
    retractReplayRows(state, 7n)
    stale.resolve(pageReply(7n))
    await flushStream()

    expect(state.chatStore.getMessages(state.agentId).map(row => row.seq)).toEqual([6n])
    expect(state.chatStore.hasPendingLatestAnchor(state.agentId)).toBe(false)
  })

  it('preserves live todos when a deletion recovery returns older metadata', async () => {
    const state = mountReplay({ seq: 8n })
    await flushStream()
    acknowledgeReplay(state)
    const latest = deferred<ReturnType<typeof pageReply>>()
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValue(latest.promise)

    retractReplayRows(state, 8n)
    expect(listMessages).toHaveBeenCalledTimes(1)
    state.handles.at(-1)!.emit(receivedEvent({
      agentId: state.agentId,
      event: {
        case: 'todosChanged',
        value: {
          todos: [
            { id: 'current-task', content: 'Current task', status: TodoStatus.IN_PROGRESS },
          ],
        },
      },
    }))
    latest.resolve(create(ListAgentMessagesResponseSchema, {
      ...pageReply(7n),
      todos: create(AgentTodoSnapshotSchema, {
        todos: [
          { id: 'old-task', content: 'Old task', status: TodoStatus.PENDING },
        ],
      }),
    }))
    await flushStream()

    expect(state.chatStore.getMessages(state.agentId).map(row => row.seq)).toEqual([7n])
    expect(state.chatStore.todos.get(state.agentId).map(todo => todo.content)).toEqual(['Current task'])
  })

  function pageReply(seq: bigint) {
    return create(ListAgentMessagesResponseSchema, {
      messages: [
        create(AgentChatMessageSchema, { id: `page-${seq}`, seq, source: MessageSource.USER }),
      ],
      hasMore: true,
      latestSeq: seq,
    })
  }

  it('refreshes retained rows when the reader leaves the tail during re-anchoring', async () => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    const latest = deferred<ReturnType<typeof pageReply>>()
    const original = state.chatStore.getMessages(state.agentId)[0]!
    const revised = { ...original, supplementalRevision: 1n }
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockReturnValueOnce(latest.promise)
    vi.mocked(workerAgent.reconcileAgentMessages).mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
      checkedMessages: 1,
      revisedMessages: [revised],
    }))

    const liveSeq = 7n + CATCH_UP_GAP_LIMIT + 1n
    emitCatchUpStart(state, liveSeq)
    expect(listMessages).toHaveBeenCalledTimes(1)
    state.chatStore.reportViewport(state.agentId, 500, false)
    latest.resolve(pageReply(liveSeq))
    await flushStream()

    expect(state.chatStore.getMessages(state.agentId)).toEqual([revised])
    expect(state.chatStore.hasNewerMessages(state.agentId)).toBe(true)
    expect(listMessages).toHaveBeenCalledTimes(1)
    expect(workerAgent.reconcileAgentMessages).toHaveBeenCalledTimes(1)
  })

  it('accepts a deleted sequence hole in the current ordered replay only', async () => {
    const state = mountReplay({ seq: 1n })
    await flushStream()
    emitCatchUpStart(state, 3n)
    state.emitMessage({ type: 'assistant' }, { seq: 3n })
    expect(state.chatStore.getLastSeq(state.agentId)).toBe(1n)

    state.emitMessage({ type: 'assistant' }, { seq: 3n, replay: true, previousSeq: 1n })

    expect(state.chatStore.getMessages(state.agentId).map(row => row.seq)).toEqual([1n, 3n])
  })

  it.each([
    { topology: 'child-only' },
    { topology: 'root-and-child' },
    { topology: 'nested-child' },
  ] as const)('restores the root tasks from the actual $topology replay lifetime', async ({ topology }) => {
    const nested = topology === 'nested-child'
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: nested ? 'middle-1' : 'root-1',
      ...(nested
        ? {
            relatedAgents: [
              { id: 'root-1' },
              { id: 'middle-1', parentAgentId: 'root-1' },
            ],
          }
        : { rootAgentId: 'root-1' }),
    })
    await flushStream()
    const childEntry = state.transmitted[0]?.agents.find(entry => entry.agentId === 'child-1')
    if (!childEntry)
      throw new Error('The actual child watch must include the child entry.')
    // Off-screen root is NOT injected into the FULL-only watch plan.
    expect(state.transmitted[0]?.agents.find(entry => entry.agentId === 'root-1')).toBeUndefined()
    expect(state.agentSessionStore.acceptsReplay('child-1', childEntry.replayId)).toBe(true)
    if (nested) {
      expect(state.view.getAgentTab('child-1')?.rootAgentId).toBeUndefined()
      expect(state.view.getAgentTab('child-1')?.parentAgentId).toBe('middle-1')
      expect(state.view.getAgentTab('middle-1')?.parentAgentId).toBe('root-1')
      expect(state.view.getAgentTab('root-1')?.parentAgentId).toBeUndefined()
    }
    if (topology === 'root-and-child') {
      const secondTile = state.layoutStore.splitTile(state.rootTileId, 'horizontal')
      if (!secondTile)
        throw new Error('The root and child require separate visible tiles.')
      state.addAgent('root-1', { workerId: 'w1', agentStatus: AgentStatus.ACTIVE }, { tileId: secondTile })
      await flushStream()
      const currentRoot = state.transmitted.at(-1)?.agents.find(entry => entry.agentId === 'root-1')
      expect(currentRoot?.replayId).toBeGreaterThan(0n)
      expect(currentRoot?.replayId).not.toBe(childEntry.replayId)
    }
    const projection = receivedEvent({
      agentId: 'root-1',
      replay: true,
      replayId: childEntry.replayId,
      event: {
        case: 'backgroundTasksChanged',
        value: {
          tasks: [
            create(BackgroundTaskItemSchema, {
              id: 'replayed-root-task',
              kind: BackgroundTaskKind.SUBAGENT,
              status: BackgroundTaskStatus.RUNNING,
              childAgentId: 'child-1',
              parentAgentId: 'root-1',
              title: 'Restore the root task',
            }),
          ],
        },
      },
    }, 'child-1')
    state.handles[0]!.emit(projection)
    expect(state.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['replayed-root-task'])
    state.handles[0]!.emit(receivedEvent({
      agentId: 'root-1',
      replay: true,
      replayId: childEntry.replayId,
      event: {
        case: 'todosChanged',
        value: {
          todos: [
            create(TodoItemSchema, { id: 'root-todo', content: 'Root todo', status: TodoStatus.IN_PROGRESS }),
          ],
        },
      },
    }, 'child-1'))
    expect(state.chatStore.todos.get('root-1').map(todo => todo.id)).toEqual(['root-todo'])
  })

  function requestedEntry(state: ReturnType<typeof mountReplay>, origin = state.agentId, workerId = 'w1') {
    const entry = state.requests.findLast(record => record.workerId === workerId)?.request.agents.find(candidate => candidate.agentId === origin)
    if (!entry || entry.replayId === 0n)
      throw new Error('The frame requires its actual current FULL watch entry.')
    return entry
  }

  function rootTasksPublication(options: {
    origin?: string
    destination?: string
    replayId?: bigint
    replay?: boolean
    value?: string
    empty?: boolean
  } = {}) {
    const destination = options.destination ?? 'root-1'
    const value = options.value ?? 'replayed'
    const replay = options.replay ?? true
    return receivedEvent({
      agentId: destination,
      replay,
      replayId: replay
        ? options.replayId ?? 0n
        : 0n,
      event: {
        case: 'backgroundTasksChanged',
        value: {
          tasks: options.empty
            ? []
            : [
                create(BackgroundTaskItemSchema, {
                  id: `${value}-task`,
                  title: `${value} task`,
                  kind: BackgroundTaskKind.SUBAGENT,
                  status: BackgroundTaskStatus.RUNNING,
                  childAgentId: 'child-1',
                  parentAgentId: destination,
                }),
              ],
        },
      },
    }, replay
      ? options.origin ?? 'child-1'
      : '')
  }

  function rootTodosPublication(destination: string, value: string, origin = '', replayId = 0n) {
    return receivedEvent({
      agentId: destination,
      replay: replayId !== 0n,
      replayId,
      event: {
        case: 'todosChanged',
        value: { todos: [{ id: value, content: value, status: TodoStatus.PENDING }] },
      },
    }, origin)
  }

  it.each([
    { destination: 'child-1', kind: 'todos' },
    { destination: 'child-1', kind: 'tasks' },
    { destination: 'root-1', kind: 'todos' },
    { destination: 'root-1', kind: 'tasks' },
  ] as const)('preserves live $kind for $destination after scoped replay refusal', async ({ destination, kind }) => {
    const s = mountReplay({
      agentId: 'child-1',
      cold: true,
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
    })
    await flushStream()
    const h = s.handles[0]!
    const replayId = requestedEntry(s).replayId
    const live = kind === 'todos'
      ? rootTodosPublication(destination, 'live')
      : rootTasksPublication({ destination, replay: false, value: 'live' })
    const replay = (value: string, id: bigint) => kind === 'todos'
      ? rootTodosPublication(destination, value, s.agentId, id)
      : rootTasksPublication({ destination, origin: s.agentId, replayId: id, value })
    const otherProjection = kind === 'todos'
      ? rootTasksPublication({ destination, replayId, value: 'other' })
      : rootTodosPublication(destination, 'other', s.agentId, replayId)
    const projection = () => kind === 'todos'
      ? s.chatStore.todos.get(destination).map(todo => todo.id)
      : s.chatStore.backgroundTasks.get(destination).map(task => task.rowKey)

    h.emit(live)
    if (destination !== s.agentId)
      expect(projection()).toEqual([])
    acknowledgeReplay(s)
    replayFrame(s, { case: 'initialPage', value: pageReply(1n) })
    h.emit(replay('stale', replayId))
    h.emit(otherProjection)
    replayFrame(s, { case: 'initialReplayFailed', value: { latestSeq: 1n } })
    await flushStream()

    expect(projection()).toEqual([kind === 'todos' ? 'live' : 'live-task'])
    if (kind === 'todos')
      expect(s.chatStore.backgroundTasks.get(destination).map(task => task.rowKey)).toEqual(['other-task'])
    else
      expect(s.chatStore.todos.get(destination).map(todo => todo.id)).toEqual(['other'])
    expect(s.handles).toHaveLength(1)
    expect(h.handle.close).not.toHaveBeenCalled()
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()

    h.end()
    await vi.advanceTimersByTimeAsync(1_000)
    await flushStream()
    const next = requestedEntry(s)
    expect(next.replayId).not.toBe(replayId)
    s.handles.at(-1)!.emit(replay('fresh', next.replayId))
    expect(projection()).toEqual([kind === 'todos' ? 'fresh' : 'fresh-task'])
  })

  it('stages live tasks of an unplaced root until the child registration is confirmed', async () => {
    const s = mountReplay({ agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    const h = s.handles[0]!
    h.emit(rootTasksPublication({ replay: false, value: 'early' }))
    h.emit(rootTasksPublication({ replay: false, value: 'latest' }))
    expect(s.chatStore.backgroundTasks.get('root-1')).toEqual([])
    acknowledgeReplay(s)
    h.emit(rootTasksPublication({ replayId: requestedEntry(s).replayId }))
    expect(s.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['latest-task'])
  })

  it.each(['retained', 'rejected', 'reassigned', 'disconnected'])('checks staged unplaced root lists against the latest ack when %s', async (mode) => {
    const s = mountReplay({ agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    const h = s.handles[0]!
    const original = requestedEntry(s)
    const listener = vi.mocked(h.handle.onEvent).mock.calls[0]![0]
    h.emit(rootTasksPublication({ replay: false, value: 'first' }))
    h.emit(rootTasksPublication({ replay: false, value: 'last' }))
    replayFrame(s, { case: 'catchUpComplete', value: {} })
    const tileId = s.layoutStore.splitTile(s.view.getAgentTab(s.agentId)!.tileId!, 'horizontal')!
    s.addAgent('peer', { workerId: 'w1' }, { tileId })
    await flushStream()
    const ack = (updateId: bigint, accepted: boolean) => listener(create(WatchEventsResponseSchema, {
      event: { case: 'updateAck', value: {
        updateId,
        agentStates: accepted ? [{ agentId: original.agentId, replayId: original.replayId }] : [],
        rejectedAgents: accepted ? [] : [{ entityId: s.agentId, reason: WatchRejectionReason.FORBIDDEN }],
      } },
    }))
    ack(original.replayId, true)
    expect(s.chatStore.backgroundTasks.get('root-1')).toEqual([])
    if (mode === 'reassigned')
      s.addAgent('root-1', { workerId: 'w2' }, { activate: false })
    if (mode === 'disconnected')
      h.end()
    ack(h.requestId(), mode !== 'rejected')
    expect(s.chatStore.backgroundTasks.get('root-1').map(t => t.rowKey)).toEqual(mode === 'retained' ? ['last-task'] : [])
  })

  it('protects live root lists across overlapping cursor and child replays', async () => {
    const s = mountReplay({
      agentId: 'root-1',
      seq: 3n,
      relatedAgents: [{ id: 'child-1', rootAgentId: 'root-1', parentAgentId: 'root-1', visible: true }],
    })
    await flushStream()
    acknowledgeReplay(s)
    const h = s.handles[0]!
    h.emit(rootTasksPublication({ replay: false, value: 'live' }))
    for (const origin of ['root-1', 'child-1']) {
      h.emit(rootTasksPublication({ origin, replayId: requestedEntry(s, origin).replayId }))
    }
    expect(s.chatStore.backgroundTasks.get('root-1').map(t => t.rowKey)).toEqual(['live-task'])
    h.end()
    await vi.advanceTimersByTimeAsync(1000)
    const next = s.handles.at(-1)!
    next.emit(rootTasksPublication({ origin: 'root-1', replayId: requestedEntry(s).replayId, value: 'fresh' }))
    expect(s.chatStore.backgroundTasks.get('root-1').map(t => t.rowKey)).toEqual(['fresh-task'])
  })

  it('protects a live to-do list independently from embedded task metadata', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    const todo = (id: string) => ({ id, content: id, status: TodoStatus.PENDING })
    s.handles[0]!.emit(receivedEvent({ agentId: s.agentId, event: { case: 'todosChanged', value: { todos: [todo('live')] } } }))
    replayFrame(s, { case: 'initialPage', value: {
      todos: { todos: [todo('old')] },
      backgroundTasks: { tasks: [{ id: 'other', status: BackgroundTaskStatus.RUNNING, kind: BackgroundTaskKind.SHELL }] },
    } })
    replayFrame(s, { case: 'todosChanged', value: { todos: [todo('older')] } })
    expect(s.chatStore.todos.get(s.agentId).map(t => t.id)).toEqual(['live'])
    expect(s.chatStore.backgroundTasks.get(s.agentId).map(t => t.rowKey)).toEqual(['other'])
  })

  it('ignores late writes from the previous Worker without suppressing the current replay', async () => {
    const s = mountReplay({ agentId: 'root-1', relatedAgents: [{ id: 'peer', visible: true }] })
    await flushStream()
    const old = s.handles[0]!
    s.addAgent('root-1', { workerId: 'w2' }, { tileId: s.view.getAgentTab('root-1')!.tileId! })
    await flushStream()
    old.emit(rootTasksPublication({ replay: false, value: 'stale' }))
    expect(s.chatStore.backgroundTasks.get('root-1')).toEqual([])
    const entry = requestedEntry(s, 'root-1', 'w2')
    s.handles.find(h => h.workerId === 'w2')!.emit(rootTasksPublication({ origin: 'root-1', replayId: entry.replayId }))
    expect(s.chatStore.backgroundTasks.get('root-1').map(t => t.rowKey)).toEqual(['replayed-task'])
  })

  it('keeps a live list ahead of an older replay copy', async () => {
    const s = mountReplay({ agentId: 'root-1', seq: 1n })
    await flushStream()
    acknowledgeReplay(s)
    const h = s.handles[0]!
    h.emit(rootTasksPublication({ replay: false, value: 'latest' }))
    h.emit(rootTasksPublication({ origin: 'root-1', replayId: requestedEntry(s).replayId }))
    expect(s.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['latest-task'])
  })

  it('requests a cold initial page without starting a competing read', async () => {
    vi.mocked(workerAgent.listAgentMessages).mockClear()
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
  })

  it('retains the explicit origin through the generated response wrapper', () => {
    const frame = receivedEvent({ agentId: 'root-1', replay: true, replayId: 1n }, 'child-1')
    const response = create(WatchEventsResponseSchema, {
      event: { case: 'agentEvent', value: frame },
    })
    expect(response.event.value).toBe(frame)
    if (response.event.case !== 'agentEvent')
      throw new Error('The wrapper must keep the agent event.')
    expect(response.event.value.replay?.agentId).toBe('child-1')
  })

  it('uses exact sibling origins when their FULL task lifetimes share one numeric ID', async () => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      relatedAgents: [
        {
          id: 'child-2',
          parentAgentId: 'root-1',
          rootAgentId: 'root-1',
          visible: true,
        },
      ],
    })
    await flushStream()
    const first = requestedEntry(state, 'child-1')
    const sibling = requestedEntry(state, 'child-2')
    expect(first.replayId).toBe(sibling.replayId)
    state.handles[0]!.emit(rootTasksPublication({ origin: 'child-1', replayId: first.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toMatchObject([
      { rowKey: 'replayed-task' },
    ])
    state.handles[0]!.emit(rootTasksPublication({ origin: 'child-2', replayId: sibling.replayId, value: 'sibling' }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toMatchObject([
      { rowKey: 'sibling-task' },
    ])
  })

  it('refuses every invalid origin and destination for root tasks snapshots', async () => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      relatedAgents: [
        { id: 'root-1' },
        { id: 'unrelated-root' },
        { id: 'child-2', parentAgentId: 'root-1', rootAgentId: 'root-1' },
        { id: 'foreign-root', workerId: 'w2', visible: true },
      ],
    })
    await flushStream()
    const entry = requestedEntry(state)
    const frames = [
      { origin: '' },
      { origin: 'unsent-child' },
      { origin: 'child-2' },
      { replayId: 0n },
      { replayId: entry.replayId + 1n },
      { replayId: 9007199254740993n },
      { replayId: (1n << 64n) - 1n },
      { destination: 'unrelated-root' },
      { destination: 'child-2' },
      { destination: 'foreign-root' },
    ]
    for (const invalid of frames) {
      state.handles.find(handle => handle.workerId === 'w1')!.emit(rootTasksPublication({ replayId: entry.replayId, ...invalid }))
      expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])
      expect(state.chatStore.backgroundTasks.get('unrelated-root')).toEqual([])
      expect(state.chatStore.backgroundTasks.get('child-2')).toEqual([])
    }
    state.handles.find(handle => handle.workerId === 'w2')!.emit(rootTasksPublication({ replayId: entry.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])
    state.handles.find(handle => handle.workerId === 'w1')!.emit(rootTasksPublication({ replayId: entry.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toMatchObject([
      { rowKey: 'replayed-task' },
    ])
  })

  it.each([
    { relationship: 'missing parent', relatedAgents: [] },
    {
      relationship: 'incomplete parent chain',
      relatedAgents: [
        { id: 'middle-1', parentAgentId: 'missing-root' },
      ],
    },
    {
      relationship: 'cyclic parent chain',
      relatedAgents: [
        { id: 'middle-1', parentAgentId: 'child-1' },
      ],
    },
  ])('refuses projection with a $relationship', async ({ relatedAgents }) => {
    const state = mountReplay({ agentId: 'child-1', parentAgentId: 'middle-1', relatedAgents })
    await flushStream()
    const entry = requestedEntry(state)
    state.handles[0]!.emit(rootTasksPublication({ destination: 'middle-1', replayId: entry.replayId }))
    expect(state.chatStore.backgroundTasks.get('middle-1')).toEqual([])
  })

  it('restores the authoritative root before the hydrator sets its completion marker', async () => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'missing-parent',
      rootAgentId: 'root-1',
      hydrated: false,
    })
    await flushStream()
    const entry = requestedEntry(state)
    state.handles[0]!.emit(rootTasksPublication({ replayId: entry.replayId }))
    expect(state.metadata.get('child-1')?.hydrated).toBe(false)
    expect(state.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['replayed-task'])
  })

  it.each([
    { relationship: 'absent child linkage', parentAgentId: undefined },
    { relationship: 'an incomplete parent chain', parentAgentId: 'missing-parent' },
  ])('restores a child failed queue when hydration resolves $relationship during replay', async ({ parentAgentId }) => {
    const state = mountReplay({
      agentId: 'child-1',
      hydrated: false,
      ...(parentAgentId === undefined
        ? {}
        : { parentAgentId }),
      relatedAgents: [
        { id: 'root-1' },
      ],
    })
    await flushStream()
    const entry = requestedEntry(state)
    const stream = state.handles[0]!
    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: entry.replayId,
      event: {
        case: 'catchUpStart',
        value: { latestSeq: 0n },
      },
    }, 'child-1'))
    expect(state.chatStore.state.catchingUp['child-1']).toBe(true)

    state.metadata.patch('child-1', { parentAgentId: 'root-1', rootAgentId: 'root-1', hydrated: true })
    expect(state.view.getAgentTab('child-1')?.rootAgentId).toBe('root-1')
    expect(state.agentSessionStore.acceptsReplay('child-1', entry.replayId)).toBe(true)

    const snapshot = create(AgentInputQueueSnapshotSchema, {
      revision: 7n,
      pauseReason: AgentInputQueuePauseReason.DELIVERY_FAILED,
      activeTurn: false,
      items: [
        {
          id: 'failed-child-input',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.FAILED,
          text: 'Keep this refused child instruction.',
          error: 'subagent_state_ineligible',
        },
      ],
    })
    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: entry.replayId,
      event: {
        case: 'inputQueueChanged',
        value: { snapshot },
      },
    }, 'child-1'))
    expect(state.agentInputQueueStore.get('child-1')).toEqual(snapshot)
    expect(state.agentInputQueueStore.get('root-1')).toBeUndefined()

    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: entry.replayId,
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 0n, startTailSeq: 0n },
      },
    }, 'child-1'))
    expect(state.chatStore.state.catchingUp['child-1']).toBe(false)
    expect(state.agentSessionStore.acceptsReplay('child-1', entry.replayId)).toBe(false)
  })

  it.each([
    { placement: 'an absent parent tab', rootWorkspace: undefined },
    { placement: 'a parent in another workspace', rootWorkspace: 'ws-root' },
  ])('renews the child replay after root hydration with $placement', async ({ rootWorkspace }) => {
    const state = mountReplay({
      agentId: 'child-1',
      hydrated: false,
      ...(rootWorkspace === undefined
        ? {}
        : {
            relatedAgents: [
              {
                id: 'root-1',
                rootAgentId: 'root-1',
                workspaceId: rootWorkspace,
                hydrated: true,
              },
            ],
          }),
    })
    await flushStream()
    const initial = requestedEntry(state)
    const stream = state.handles[0]!
    if (rootWorkspace === undefined)
      expect(state.view.getAgentTab('root-1')).toBeUndefined()
    else
      expect(state.view.getAgentTab('root-1')?.workspaceId).toBe(rootWorkspace)
    expect(state.view.getAgentTab('child-1')?.workspaceId).toBe(WS)

    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: initial.replayId,
      event: {
        case: 'catchUpStart',
        value: { latestSeq: 0n },
      },
    }, 'child-1'))
    const snapshot = create(AgentInputQueueSnapshotSchema, {
      revision: 7n,
      pauseReason: AgentInputQueuePauseReason.DELIVERY_FAILED,
      activeTurn: false,
      items: [
        {
          id: 'retained-child-input',
          kind: AgentInputKind.USER_MESSAGE,
          state: AgentInputState.FAILED,
          text: 'Keep this refused child instruction across replay replacement.',
          error: 'subagent_state_ineligible',
        },
      ],
    })
    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: initial.replayId,
      event: {
        case: 'inputQueueChanged',
        value: { snapshot },
      },
    }, 'child-1'))
    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: initial.replayId,
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 0n, startTailSeq: 0n },
      },
    }, 'child-1'))
    expect(state.agentInputQueueStore.get('child-1')).toEqual(snapshot)
    expect(state.chatStore.state.catchingUp['child-1']).toBe(false)
    expect(state.agentSessionStore.acceptsReplay('child-1', initial.replayId)).toBe(false)
    expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])

    state.metadata.patch('child-1', {
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      hydrated: true,
    })
    await flushStream()
    const replacement = requestedEntry(state)
    expect(replacement.replayId).not.toBe(initial.replayId)
    expect(replacement.replayId).toBeGreaterThan(initial.replayId)
    expect(state.requests.at(-1)?.request.agents.find(entry => entry.agentId === 'root-1')).toBeUndefined()
    expect(state.agentSessionStore.acceptsReplay('child-1', replacement.replayId)).toBe(true)
    expect(state.agentInputQueueStore.get('child-1')).toEqual(snapshot)

    stream.emit(rootTasksPublication({
      replayId: initial.replayId,
      value: 'stale',
    }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])

    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: replacement.replayId,
      event: {
        case: 'catchUpStart',
        value: { latestSeq: 0n },
      },
    }, 'child-1'))
    stream.emit(rootTasksPublication({
      replayId: replacement.replayId,
      value: 'restored',
    }))
    expect(state.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['restored-task'])
    expect(state.agentInputQueueStore.get('child-1')).toEqual(snapshot)

    stream.emit(receivedEvent({
      agentId: 'child-1',
      replay: true,
      replayId: replacement.replayId,
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 0n, startTailSeq: 0n },
      },
    }, 'child-1'))
    expect(state.chatStore.state.catchingUp['child-1']).toBe(false)
    expect(state.agentSessionStore.acceptsReplay('child-1', replacement.replayId)).toBe(false)
    expect(state.agentInputQueueStore.get('child-1')).toEqual(snapshot)

    await flushStream()
    const requestCount = state.requests.length
    state.metadata.patch('child-1', {
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      hydrated: true,
    })
    await flushStream()
    expect(state.requests).toHaveLength(requestCount)
    expect(requestedEntry(state).replayId).toBe(replacement.replayId)
  })

  it('captures the final root of coalesced hydration changes in its replacement receipt', async () => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'root-before',
      rootAgentId: 'root-before',
    })
    await flushStream()
    const initial = requestedEntry(state)
    state.metadata.patch('child-1', { rootAgentId: 'root-intermediate' })
    state.metadata.patch('child-1', { rootAgentId: 'root-after' })
    await flushStream()
    const replacement = requestedEntry(state)
    expect(replacement.replayId).not.toBe(initial.replayId)
    expect(state.requests.flatMap(record => record.request.agents).some(entry => entry.agentId === 'root-intermediate')).toBe(false)
    const stream = state.handles[0]!
    stream.emit(rootTasksPublication({
      destination: 'root-intermediate',
      replayId: replacement.replayId,
    }))
    expect(state.chatStore.backgroundTasks.get('root-intermediate')).toEqual([])
    stream.emit(rootTasksPublication({
      destination: 'root-after',
      replayId: replacement.replayId,
    }))
    expect(state.chatStore.backgroundTasks.get('root-after').map(task => task.rowKey)).toEqual(['replayed-task'])
  })

  it.each(['origin worker', 'destination worker', 'root relationship'] as const)('refuses a replay after its %s changes', async (change) => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      relatedAgents: [
        { id: 'root-1' },
      ],
    })
    await flushStream()
    const entry = requestedEntry(state)
    if (change === 'origin worker') {
      state.addAgent('child-1', { workerId: 'w2' }, { activate: false })
      expect(state.view.getAgentTab('child-1')?.workerId).toBe('w2')
    }
    else if (change === 'destination worker') {
      state.addAgent('root-1', { workerId: 'w2' }, { activate: false })
      expect(state.view.getAgentTab('root-1')?.workerId).toBe('w2')
    }
    else {
      state.metadata.patch('child-1', { rootAgentId: 'different-root' })
    }
    state.handles[0]!.emit(rootTasksPublication({ replayId: entry.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])
  })

  it('refuses a nested root projection through a parent on another worker', async () => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'middle-1',
      relatedAgents: [
        { id: 'root-1' },
        { id: 'middle-1', parentAgentId: 'root-1', workerId: 'w2' },
      ],
    })
    await flushStream()
    const entry = requestedEntry(state)
    state.handles.find(handle => handle.workerId === 'w1')!.emit(rootTasksPublication({ replayId: entry.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])
  })

  it.each([
    'hidden',
    'removed',
    'replaced',
    'completed',
  ] as const)('refuses a %s child receipt beside an active sibling with the same original ID', async (change) => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      relatedAgents: [
        {
          id: 'child-2',
          parentAgentId: 'root-1',
          rootAgentId: 'root-1',
          visible: true,
        },
      ],
    })
    await flushStream()
    const entry = requestedEntry(state)
    const sibling = requestedEntry(state, 'child-2')
    expect(entry.replayId).toBe(sibling.replayId)
    if (change === 'completed') {
      state.handles[0]!.emit(receivedEvent({
        agentId: 'child-1',
        replay: true,
        replayId: entry.replayId,
        event: {
          case: 'catchUpComplete',
          value: { latestSeq: 0n },
        },
      }))
    }
    else if (change === 'removed') {
      emitRemoveTab(TabType.AGENT, 'child-1')
    }
    else {
      state.addAgent('replacement-1', { workerId: 'w1' })
    }
    await flushStream()
    if (change === 'replaced') {
      state.selection.setActiveById(TabType.AGENT, 'child-1')
      await flushStream()
      expect(requestedEntry(state).replayId).not.toBe(entry.replayId)
    }
    state.handles[0]!.emit(rootTasksPublication({ replayId: entry.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])
    expect(state.agentSessionStore.acceptsReplay('child-2', sibling.replayId)).toBe(true)
    state.handles[0]!.emit(rootTasksPublication({ origin: 'child-2', replayId: sibling.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['replayed-task'])
  })

  it('refuses a closed stream listener after a replacement stream opens', async () => {
    const state = mountReplay({ agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    const old = state.handles[0]!
    const oldEntry = requestedEntry(state)
    old.end()
    await vi.advanceTimersByTimeAsync(1000)
    await flushStream()
    const current = requestedEntry(state)
    expect(current.replayId).not.toBe(oldEntry.replayId)
    old.emit(rootTasksPublication({ replayId: current.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1')).toEqual([])
    state.handles[1]!.emit(rootTasksPublication({ replayId: current.replayId }))
    expect(state.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['replayed-task'])
  })

  it('accepts the transmitted FULL lifetime before its desired removal sends', async () => {
    const state = mountReplay({ agentId: 'child-1', parentAgentId: 'root-1', rootAgentId: 'root-1' })
    await flushStream()
    const entry = requestedEntry(state)
    state.addAgent('replacement-1', { workerId: 'w1' })
    state.handles[0]!.emit(rootTasksPublication({ replayId: entry.replayId }))
    expect(state.agentSessionStore.acceptsReplay('child-1', entry.replayId)).toBe(true)
    expect(state.chatStore.backgroundTasks.get('root-1').map(task => task.rowKey)).toEqual(['replayed-task'])
  })

  it.each([
    'catchUpStart',
    'catchUpComplete',
    'inputQueueChanged',
  ] as const)('refuses a projected %s event', async (kind) => {
    const state = mountReplay({
      agentId: 'child-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      relatedAgents: [
        { id: 'root-1' },
      ],
    })
    await flushStream()
    const entry = requestedEntry(state)
    const events: Record<typeof kind, AgentEvent['event']> = {
      catchUpStart: create(AgentEventSchema, {
        event: {
          case: 'catchUpStart',
          value: { latestSeq: 99n },
        },
      }).event,
      catchUpComplete: create(AgentEventSchema, {
        event: {
          case: 'catchUpComplete',
          value: { latestSeq: 99n },
        },
      }).event,
      inputQueueChanged: create(AgentEventSchema, {
        event: {
          case: 'inputQueueChanged',
          value: {
            snapshot: { revision: 99n },
          },
        },
      }).event,
    }
    const reconcile = vi.spyOn(state.chatStore, 'reconcileAuthoritativeTail')
    state.handles[0]!.emit(receivedEvent({
      agentId: 'root-1',
      replay: true,
      replayId: entry.replayId,
      event: events[kind],
    }, 'child-1'))
    expect(reconcile).not.toHaveBeenCalled()
    expect(state.agentInputQueueStore.get('root-1')).toBeUndefined()
    expect(state.agentSessionStore.acceptsReplay('child-1', entry.replayId)).toBe(true)
  })

  // A payload no longer states its agent; the AgentEvent that carries it does.
  // Each live payload lands under the carrier's agent and under no other.
  it('files each live payload under the agent of its carrier', async () => {
    const state = mountReplay({
      relatedAgents: [
        { id: 'a2' },
      ],
    })
    await flushStream()
    const emitLive = (agentId: string, event: AgentEvent['event']) => state.handles[0]!.emit(receivedEvent({ agentId, event }))

    emitLive('a1', create(AgentEventSchema, {
      event: {
        case: 'inputQueueChanged',
        value: {
          snapshot: { revision: 3n },
        },
      },
    }).event)
    emitLive('a1', create(AgentEventSchema, {
      event: {
        case: 'todosChanged',
        value: {
          todos: [
            create(TodoItemSchema, { id: 'live-todo', content: 'Live todo', status: TodoStatus.IN_PROGRESS }),
          ],
        },
      },
    }).event)

    expect(state.agentInputQueueStore.get('a1')?.revision).toBe(3n)
    expect(state.chatStore.todos.get('a1')).toHaveLength(1)
    expect(state.agentInputQueueStore.get('a2')).toBeUndefined()
    expect(state.chatStore.todos.get('a2')).toEqual([])
  })

  it.each([
    { label: 'empty origin', origin: '', wrongId: false },
    { label: 'another origin', origin: 'unsent-agent', wrongId: false },
    { label: 'unsent lifetime', origin: 'a1', wrongId: true },
  ])('retains replay transcript bytes but refuses effects for $label', async ({ origin, wrongId }) => {
    const state = mountReplay({ cost: 1 })
    await flushStream()
    const entry = requestedEntry(state)
    state.agentSessionStore.applyProgress('a1', { revision: 10, thinkingTokens: 17 })
    state.chatStore.applyToolProgress('a1', { ...TOOL_A, outputTail: 'current output' })
    const row = state.emitMessage({ type: 'result', total_cost_usd: 9 }, {
      replay: true,
      replayId: wrongId
        ? entry.replayId + 1n
        : entry.replayId,
      origin,
    })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(1)
    expect(state.agentSessionStore.getProgress('a1').thinkingTokens).toBe(17)
    expect(state.chatStore.getToolProgress('a1', TOOL_A)?.outputTail).toBe('current output')
    expect(state.chatStore.getMessages('a1')[0]?.id).toBe(row.id)
    expect(new TextDecoder().decode(row.content)).toBe('{"type":"result","total_cost_usd":9}')
    expect(row.transcriptOnly).toBe(false)
  })

  it.each([9007199254740993n, (1n << 64n) - 1n])('refuses unsent receipt %s even when a direct store caller opens it', async (unsentId) => {
    const state = mountReplay({ cost: 1 })
    await flushStream()
    state.agentSessionStore.beginReplay('a1', unsentId)
    const row = state.emitMessage({ type: 'result', total_cost_usd: 9 }, { replay: true, replayId: unsentId })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(1)
    expect(state.chatStore.getMessages('a1')[0]?.id).toBe(row.id)
    expect(row.transcriptOnly).toBe(false)
  })

  async function replaceReplay(state: ReturnType<typeof mountReplay>) {
    state.addAgent('lifetime-replacement', { workerId: 'w1' })
    await flushStream()
    state.selection.setActiveById(TabType.AGENT, state.agentId)
    await flushStream()
    return requestedEntry(state).replayId
  }

  it('fences retracted messages from a demoted replay on the same handle', async () => {
    const state = mountReplay({ seq: 1n })
    await flushStream()
    const entry = requestedEntry(state)
    const handle = state.handles[0]!
    const removed = state.emitMessage({ type: 'assistant' }, { seq: 2n, replay: true })
    expect(state.chatStore.getMessages('a1').map(message => message.seq)).toEqual([1n, 2n])

    handle.emit(receivedEvent({
      agentId: 'a1',
      event: {
        case: 'messagesRetracted',
        value: {
          seqs: [2n, 2n, 0n, -1n],
        },
      },
    }))
    expect(state.chatStore.getMessages('a1').map(message => message.seq)).toEqual([1n])

    state.addAgent('other', { workerId: 'w1' })
    await flushStream()
    expect(state.agentSessionStore.acceptsReplay('a1', entry.replayId)).toBe(false)
    expect(state.handles).toHaveLength(1)
    handle.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId: entry.replayId,
      event: { case: 'agentMessage', value: removed },
    }))
    expect(state.chatStore.getMessages('a1').map(message => message.seq)).toEqual([1n])
    expect(state.chatStore.isMessageRetracted('a1', 2n, handle.handle)).toBe(true)

    acknowledgeReplay(state)
    expect(state.chatStore.isMessageRetracted('a1', 2n, handle.handle)).toBe(false)
    expect(state.handles).toHaveLength(1)
  })

  it('opens metadata ownership before the actual transport call', async () => {
    const state = mountReplay({ cost: 1 })
    await flushStream()
    expect(state.ownershipAtTransport).toEqual([true])
    state.emitMessage({ type: 'result', total_cost_usd: 2 }, { replay: true })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(2)
  })

  it('passes exact replay IDs while retaining superseded transcript rows', async () => {
    const state = mountReplay()
    await flushStream()
    const earlierId = requestedEntry(state).replayId
    const currentId = await replaceReplay(state)
    expect(currentId).not.toBe(earlierId)
    state.emitMessage({ type: 'result', total_cost_usd: 9 }, { replay: true, replayId: earlierId })
    state.emitMessage({ type: 'result', total_cost_usd: 2 }, { replay: true, replayId: currentId })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(2)
    expect(state.chatStore.getMessages('a1').map(message => message.id)).toEqual(['wire-message-1', 'wire-message-2'])
  })

  it('drops a missed retry clear on promotion and still restores the current retry', async () => {
    const state = mountReplay()
    await flushStream()
    const emitRetry = (attempt: number, replayId?: bigint) => {
      const frame = {
        type: 'agent_session_info',
        info: {
          model_api_retry: { phase: 'running', attempt },
        },
      }
      state.emitMessage(frame, replayId === undefined
        ? { seq: -1n }
        : { seq: -1n, replay: true, replayId })
    }

    emitRetry(2)
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toEqual({ phase: 'running', attempt: 2 })
    const replayId = await replaceReplay(state)
    // An idle replacement can omit the retry key from its replay.
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toBeUndefined()

    emitRetry(3, replayId)
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toEqual({ phase: 'running', attempt: 3 })
    emitRetry(4)
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toEqual({ phase: 'running', attempt: 4 })
  })

  it('clears retry state when a hidden agent leaves a shared watch', async () => {
    const state = mountReplay()
    await flushStream()
    acknowledgeReplay(state)
    const retry = { phase: 'running', attempt: 2 }
    const frame = {
      type: 'agent_session_info',
      info: { model_api_retry: retry },
    }
    state.emitMessage(frame, { seq: -1n })
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toEqual(retry)

    state.addAgent('other', { workerId: 'w1' })
    await flushStream()
    acknowledgeReplay(state)
    expect(state.handles).toHaveLength(1)
    expect(state.transmitted.at(-1)?.agents.find(entry => entry.agentId === state.agentId)).toBeUndefined()
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toEqual(retry)

    state.agentSessionStore.setModelAPIRetry('other', { phase: 'running', attempt: 3 })
    emitRemoveTab(TabType.AGENT, state.agentId)
    await flushStream()
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toBeUndefined()
    expect(state.agentSessionStore.acceptsReplay(state.agentId, 0n)).toBe(true)
    state.emitMessage(frame, { seq: -1n })
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toBeUndefined()
    expect(state.agentSessionStore.getModelAPIRetry('other')).toEqual({ phase: 'running', attempt: 3 })
    expect(state.handles).toHaveLength(1)
  })

  it('applies a delayed retry clear while leaving the agent inactive', async () => {
    const state = mountReplay({ status: AgentStatus.INACTIVE })
    await flushStream()
    state.emitMessage({
      type: 'agent_session_info',
      info: {
        model_api_retry: { phase: 'running', attempt: 2 },
      },
    }, { seq: -1n })
    expect(state.view.getAgentTab(state.agentId)?.agentStatus).toBe(AgentStatus.INACTIVE)
    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)?.attempt).toBe(2)

    state.emitMessage({
      type: 'agent_session_info',
      info: { model_api_retry: null },
    }, { seq: -1n })

    expect(state.agentSessionStore.getModelAPIRetry(state.agentId)).toBeUndefined()
    expect(state.view.getAgentTab(state.agentId)?.agentStatus).toBe(AgentStatus.INACTIVE)
  })

  it('compares stored history with live sequences on the same request', async () => {
    const state = mountReplay()
    await flushStream()
    state.agentSessionStore.beginReplay('a1', state.handles[0]!.requestId())
    state.emitMessage({ type: 'assistant', total_cost_usd: 3 }, { seq: 30n })
    state.emitMessage({ type: 'result', total_cost_usd: 2 }, { seq: 20n, replay: true })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(3)
    state.emitMessage({ type: 'result', total_cost_usd: 4 }, { seq: 40n, replay: true })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(4)
  })

  it('keeps ephemeral usage when replay starts after that live update', async () => {
    const state = mountReplay()
    await flushStream()
    const requestId = state.handles[0]!.requestId()
    state.agentSessionStore.beginReplay('a1', requestId)
    state.emitMessage({
      type: 'agent_session_info',
      info: {
        total_cost_usd: 0,
        context_usage: { input_tokens: 50 },
      },
    }, { seq: -1n })
    state.handles[0]!.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId: requestId,
      event: {
        case: 'catchUpStart',
        value: { latestSeq: 0n },
      },
    }))
    state.emitMessage({
      type: 'result',
      total_cost_usd: 8,
      context_usage: { input_tokens: 10 },
    }, { seq: 40n, replay: true })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(0)
    expect(state.agentSessionStore.getInfo('a1').contextUsage?.inputTokens).toBe(50)
  })

  it('closes only the replay that the completion frame identifies', async () => {
    const state = mountReplay()
    await flushStream()
    const currentId = await replaceReplay(state)
    state.agentSessionStore.beginReplay('a1', currentId)
    state.chatStore.setCatchingUp('a1', true)
    const complete = (replayId: bigint) => state.handles[0]!.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId,
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 0n },
      },
    }))
    complete(currentId - 1n)
    expect(state.chatStore.state.catchingUp.a1).toBe(true)
    expect(state.agentSessionStore.acceptsReplay('a1', currentId)).toBe(true)
    complete(currentId)
    expect(state.chatStore.state.catchingUp.a1).toBe(false)
    expect(state.agentSessionStore.acceptsReplay('a1', currentId)).toBe(false)
    state.emitMessage({ type: 'result', total_cost_usd: 9 }, { replay: true, replayId: currentId })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBeUndefined()
    expect(state.chatStore.getMessages('a1').some(message => message.id === 'wire-message-1')).toBe(true)
  })

  it('ignores an old catch-up session snapshot', async () => {
    const state = mountReplay()
    await flushStream()
    const currentId = await replaceReplay(state)
    state.agentSessionStore.beginReplay('a1', currentId)
    state.agentActivityStore.seedPublished('a1', AgentActivityState.WORKING)
    state.agentSessionStore.applyProgress('a1', { revision: 2, thinkingTokens: 30 })
    state.chatStore.applyToolProgress('a1', { ...TOOL_A, outputTail: 'current output' })
    state.handles[0]!.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId: currentId - 1n,
      event: {
        case: 'catchUpStart',
        value: { latestSeq: 0n },
      },
    }))
    state.emitMessage({
      type: 'agent_session_info',
      info: {
        generation_progress_revision: 3,
        thinking_tokens: 0,
        running_tool: { span_id: TOOL_A.spanId, agent_session_id: TOOL_A.agentSessionId, output_tail: 'old output' },
      },
    }, { seq: -1n, replay: true, replayId: currentId - 1n })
    expect(state.agentActivityStore.isBusy('a1')).toBe(true)
    expect(state.agentSessionStore.getProgress('a1').thinkingTokens).toBe(30)
    expect(state.chatStore.getToolProgress('a1', TOOL_A)?.outputTail).toBe('current output')
  })

  it('keeps a transcript-only live row from reviving an inactive tab', async () => {
    const state = mountReplay({ status: AgentStatus.INACTIVE })
    await flushStream()
    state.emitMessage({ type: 'assistant', total_cost_usd: 9 }, { transcriptOnly: true })
    expect(state.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
    expect(state.metadata.liveStatusEpoch('a1')).toBe(0)
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBeUndefined()
    expect(state.chatStore.getMessages('a1')).toHaveLength(1)
  })

  it('retains divider cleanup without inferring ACTIVE status from live messages', async () => {
    const state = mountReplay({ status: AgentStatus.INACTIVE })
    await flushStream()
    state.agentSessionStore.applyProgress('a1', {
      revision: 2,
      thinkingTokens: 30,
      output: { bytes: 8, minimum: false },
    })
    state.chatStore.applyToolProgress('a1', { ...TOOL_A, outputTail: 'current output' })
    state.emitMessage({ type: 'result', subtype: 'success', total_cost_usd: 2 })
    expect(state.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
    expect(state.metadata.liveStatusEpoch('a1')).toBe(0)
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(2)
    expect(state.agentSessionStore.getProgress('a1').thinkingTokens).toBeUndefined()
    expect(state.agentSessionStore.getProgress('a1').output).toEqual({ bytes: 8, minimum: false })
    expect(state.chatStore.getToolProgress('a1', TOOL_A)?.outputTail).toBe('current output')
    state.emitMessage({ type: 'result', subtype: 'cancelled' })
    expect(state.agentSessionStore.getProgress('a1').output).toEqual({ bytes: 8, minimum: false })
    expect(state.chatStore.getToolProgress('a1', TOOL_A)?.outputTail).toBe('current output')
    state.emitMessage({
      type: 'agent_session_info',
      info: {
        generation_progress_revision: 3,
        thinking_tokens: 0,
        output_bytes: 0,
        running_tool: null,
      },
    })
    expect(state.agentSessionStore.getProgress('a1').output).toBeUndefined()
    expect(state.chatStore.getToolProgress('a1', TOOL_A)).toBeUndefined()
  })

  it.each([
    { gap: 0n },
    { gap: CATCH_UP_GAP_LIMIT + 1n },
  ])('reads the needed history when its watch returns with a sequence gap of $gap', async ({ gap }) => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    state.chatStore.reportViewport('a1', 1152, true)
    state.chatStore.reportViewport('a1', 0, false)
    const original = state.chatStore.getMessages('a1')[0]!
    const latestSeq = 7n + gap
    const returned = gap === 0n
      ? { ...original, completion: MessageCompletion.INTERRUPTED, supplementalRevision: 1n }
      : create(AgentChatMessageSchema, { id: 'newest', seq: latestSeq, source: MessageSource.USER })
    const listMessages = vi.mocked(workerAgent.listAgentMessages)
    listMessages.mockClear().mockResolvedValue(create(ListAgentMessagesResponseSchema, {
      messages: [returned],
      hasMore: false,
      latestSeq,
    }))
    vi.mocked(workerAgent.reconcileAgentMessages).mockResolvedValueOnce(create(ReconcileAgentMessagesResponseSchema, {
      checkedMessages: 1,
      revisedMessages: [returned],
    }))
    const handle = state.handles[0]!
    const emitResponse = vi.mocked(handle.handle.onEvent).mock.calls[0]?.[0]
    const transmitted = state.transmitted.at(-1)!
    emitResponse?.(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: handle.requestId(),
          agentStates: transmitted.agents.map(entry => ({ agentId: entry.agentId, replayId: entry.replayId })),
        },
      },
    }))
    handle.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId: handle.requestId(),
      event: {
        case: 'catchUpStart',
        value: { latestSeq },
      },
    }))
    await flushStream()
    if (gap === 0n) {
      expect(listMessages).not.toHaveBeenCalled()
      expect(workerAgent.reconcileAgentMessages).toHaveBeenCalledTimes(1)
    }
    else {
      expect(listMessages).toHaveBeenCalledExactlyOnceWith('w1', {
        agentId: 'a1',
        anchor: MessagePageAnchor.LATEST,
        limit: 24,
      }, {
        signal: expect.any(AbortSignal),
      })
      expect(workerAgent.reconcileAgentMessages).not.toHaveBeenCalled()
    }
    expect(state.chatStore.getMessages('a1')).toEqual([returned])
    expect(state.chatStore.landingRefillPages.get('a1')).toBe(gap > 0n
      ? 1
      : undefined)
  })

  it('retains the transmitted cursor when live rows precede the ACK', async () => {
    const state = mountReplay({ seq: 7n })
    await flushStream()
    const reconcile = vi.spyOn(state.chatStore, 'reconcileAuthoritativeTail')
    state.emitMessage({ type: 'assistant' }, { seq: 8n })
    // The acknowledgement can arrive after the live row. The transmitted cursor still remains seven.
    const handle = state.handles[0]!
    const emitResponse = vi.mocked(handle.handle.onEvent).mock.calls[0]?.[0]
    // Deliver through the actual registered transport handler.
    expect(emitResponse).toBeDefined()
    const transmitted = state.transmitted.at(-1)
    if (!transmitted)
      throw new Error('The acknowledgment requires the actual transmitted request.')
    emitResponse?.(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: handle.requestId(),
          agentStates: transmitted.agents.map(entry => ({ agentId: entry.agentId, replayId: entry.replayId })),
        },
      },
    }))
    handle.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId: handle.requestId(),
      event: {
        case: 'catchUpStart',
        value: { latestSeq: 7n },
      },
    }))
    expect(reconcile).toHaveBeenLastCalledWith('a1', 7n, 7n, false, state.handles[0]?.handle)
    expect(state.chatStore.getMessages('a1').some(message => message.seq === 8n)).toBe(true)
  })

  it('keeps a completed replay closed when a coalesced FULL request receives its ACK', async () => {
    const state = mountReplay()
    await flushStream()
    const handle = state.handles[0]!
    const replayId = handle.requestId()
    state.agentSessionStore.beginReplay('a1', replayId)
    state.chatStore.setCatchingUp('a1', true)
    const secondTile = state.layoutStore.splitTile(state.rootTileId, 'horizontal')!
    state.addAgent('a2', { workerId: 'w1' }, { tileId: secondTile, activate: true })
    await flushStream()
    const acknowledgedId = handle.requestId()
    expect(acknowledgedId).not.toBe(replayId)
    handle.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId,
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 0n },
      },
    }))
    expect(state.chatStore.state.catchingUp.a1).toBe(false)
    const listener = vi.mocked(handle.handle.onEvent).mock.calls[0]?.[0]
    const transmitted = state.transmitted.at(-1)
    if (!transmitted)
      throw new Error('The acknowledgment requires the actual transmitted request.')
    listener?.(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: acknowledgedId,
          agentStates: transmitted.agents.map(entry => ({ agentId: entry.agentId, replayId: entry.replayId })),
        },
      },
    }))
    expect(state.chatStore.state.catchingUp.a1).toBe(false)
  })

  it('restores metadata from the coalesced transmitted lifetime without clearing live progress', async () => {
    const state = mountReplay({ cost: 1, seq: 7n })
    await flushStream()
    const first = state.transmitted[0]
    if (!first)
      throw new Error('The test requires the transmitted opening request.')
    state.emitMessage({ type: 'assistant' }, { seq: 8n })
    state.agentSessionStore.applyProgress('a1', { revision: 2, thinkingTokens: 30 })
    state.chatStore.applyToolProgress('a1', { ...TOOL_A, outputTail: 'current output' })
    const secondTile = state.layoutStore.splitTile(state.rootTileId, 'horizontal')!
    state.addAgent('a2', { workerId: 'w1' }, { tileId: secondTile, activate: true })
    await flushStream()
    const accepted = state.transmitted.at(-1)
    const entry = accepted?.agents.find(candidate => candidate.agentId === 'a1')
    if (!accepted || !entry)
      throw new Error('The coalesced request must contain the root agent.')
    expect(accepted.updateId).not.toBe(first.updateId)
    expect(entry.replayId).toBe(first.updateId)
    expect(entry.cursorSeq).toBe(7n)
    expect(entry.windowTailSeq).toBe(7n)
    const handle = state.handles[0]!
    handle.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId: entry.replayId,
      event: {
        case: 'catchUpStart',
        value: { latestSeq: 9n },
      },
    }))
    state.emitMessage({ type: 'result', total_cost_usd: 2 }, { seq: 9n, replay: true, replayId: entry.replayId })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(2)
    expect(state.agentSessionStore.getProgress('a1').thinkingTokens).toBe(30)
    expect(state.chatStore.getToolProgress('a1', TOOL_A)?.outputTail).toBe('current output')
    expect(state.chatStore.getMessages('a1').some(message => message.seq === 8n)).toBe(true)
  })

  it('uses the new transmitted lifetime after a skipped removal and ignores the earlier replay metadata', async () => {
    const state = mountReplay({ cost: 1, seq: 7n })
    await flushStream()
    const first = state.transmitted[0]
    if (!first)
      throw new Error('The test requires the transmitted opening request.')
    state.handles[0]!.emit(receivedEvent({
      agentId: 'a1',
      replay: true,
      replayId: first.updateId,
      event: {
        case: 'catchUpComplete',
        value: { latestSeq: 7n },
      },
    }))
    state.addAgent('a2', { workerId: 'w1' })
    await flushStream()
    expect(state.transmitted.at(-1)?.agents.find(entry => entry.agentId === 'a1')).toBeUndefined()
    state.selection.setActiveById(TabType.AGENT, 'a1')
    await flushStream()
    const resumed = state.transmitted.at(-1)
    const entry = resumed?.agents.find(candidate => candidate.agentId === 'a1')
    if (!resumed || !entry)
      throw new Error('The resumed request must contain the root agent.')
    expect(entry.replayId).toBe(resumed.updateId)
    expect(entry.replayId).not.toBe(first.updateId)
    state.agentSessionStore.applyProgress('a1', { revision: 2, thinkingTokens: 30 })
    state.emitMessage({ type: 'result', total_cost_usd: 2 }, { seq: 8n, replay: true, replayId: entry.replayId })
    state.emitMessage({ type: 'result', total_cost_usd: 99 }, { seq: 9n, replay: true, replayId: first.updateId })
    state.emitMessage({ type: 'result', total_cost_usd: 99 }, { seq: 99n, replay: true, replayId: first.updateId })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(2)
    expect(state.agentSessionStore.getProgress('a1').thinkingTokens).toBe(30)
    expect(state.chatStore.getMessages('a1').some(message => message.seq === 9n)).toBe(true)
    // The window guard keeps a non-contiguous frame outside the loaded window.
    expect(state.chatStore.getMessages('a1').some(message => message.seq === 99n)).toBe(false)
    expect(state.chatStore.liveTail.get('a1')).toBe(99n)
  })

  it('clears catch-up ownership when a coalesced opening never reaches registration', async () => {
    const state = mountReplay()
    await flushStream()
    const openingId = state.handles[0]!.requestId()
    const secondTile = state.layoutStore.splitTile(state.rootTileId, 'horizontal')!
    state.addAgent('a2', { workerId: 'w1' }, { tileId: secondTile, activate: true })
    await flushStream()
    const handle = state.handles[0]!
    expect(handle.requestId()).not.toBe(openingId)
    const listener = vi.mocked(handle.handle.onEvent).mock.calls[0]?.[0]
    if (!listener)
      throw new Error('The test requires the actual registered response handler.')
    listener(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: handle.requestId(),
          rejectedAgents: ['a1', 'a2'].map(entityId => ({ entityId, reason: WatchRejectionReason.LOOKUP_FAILED })),
          agentStates: [],
        },
      },
    }))
    expect(state.agentSessionStore.acceptsReplay('a1', openingId)).toBe(false)
    expect(state.chatStore.state.catchingUp.a1).toBe(false)
    await vi.advanceTimersByTimeAsync(500)
    await flushStream()
    const retried = state.transmitted.at(-1)
    const entry = retried?.agents.find(candidate => candidate.agentId === 'a1')
    if (!retried || !entry)
      throw new Error('The retry must contain the root agent.')
    expect(entry.replayId).not.toBe(openingId)
    expect(state.agentSessionStore.acceptsReplay('a1', entry.replayId)).toBe(true)
  })

  it('opens a fresh receipt after reconnect restores missed history', async () => {
    const state = mountReplay({ cost: 1 })
    await flushStream()
    const old = state.handles[0]!
    old.end()
    await vi.advanceTimersByTimeAsync(1000)
    await flushStream()
    const current = state.handles[1]!
    expect(current.requestId()).not.toBe(old.requestId())
    expect(state.agentSessionStore.acceptsReplay('a1', old.requestId())).toBe(false)
    expect(state.agentSessionStore.acceptsReplay('a1', current.requestId())).toBe(true)
    state.emitMessage({ type: 'result', total_cost_usd: 2 }, { replay: true })
    expect(state.agentSessionStore.getInfo('a1').totalCostUsd).toBe(2)
  })

  it('revises one stream on phone focus changes and desktop resize during replay', async () => {
    const [mobile, setMobile] = createSignal(true)
    const state = mountReplay({ mobile, relatedAgents: [{ id: 'other', visible: true }] })
    const focus = (id: string) => state.layoutStore.setFocusedTile(state.view.getAgentTab(id)!.tileId!)
    focus('a1')
    await flushStream()
    expect(state.transmitted[0]?.agents.map(a => a.agentId)).toEqual(['a1'])
    focus('other')
    await flushStream()
    expect(state.transmitted[1]?.agents.map(a => a.agentId)).toEqual(['other'])
    const lifetime = state.transmitted[1]?.agents[0]?.replayId
    setMobile(false)
    await flushStream()
    expect(state.transmitted[2]?.agents.map(a => a.agentId).sort()).toEqual(['a1', 'other'])
    expect(state.transmitted[2]?.agents.find(a => a.agentId === 'other')?.replayId).toBe(lifetime)
    focus('a1')
    await flushStream()
    expect(state.transmitted).toHaveLength(3)
    expect(state.handles).toHaveLength(1)
  })

  it('preserves a cold sibling and discards superseded split pages across rapid switches', async () => {
    const s = mountReplay({ cold: true, relatedAgents: [{ id: 'second', visible: true }] })
    await flushStream()
    const first = requestedEntry(s)
    const second = requestedEntry(s, 'second')
    const tileId = s.view.getAgentTab('second')!.tileId!
    s.addAgent('third', { workerId: 'w1' }, { tileId })
    await flushStream()
    expect(s.chatStore.isFetchingOlder('second')).toBe(false)
    expect(s.chatStore.isFetchingOlder(s.agentId)).toBe(true)
    s.selection.setActiveById(TabType.AGENT, 'second')
    await flushStream()
    expect(requestedEntry(s).replayId).toBe(first.replayId)
    expect(requestedEntry(s, 'second').replayId).not.toBe(second.replayId)
    acknowledgeReplay(s)
    replayFrame(s, { case: 'initialPage', value: pageReply(99n) }, 'second', second.replayId)
    expect(s.chatStore.isInitialLoadComplete('second')).toBe(false)
    for (const id of [s.agentId, 'second']) {
      replayFrame(s, { case: 'initialPage', value: pageReply(1n) }, id)
      replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 1n } }, id)
      expect(s.chatStore.getLastSeq(id)).toBe(1n)
    }
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
  })

  it('keeps one landmark seed alive after landing until selection changes', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    const held = deferred<ReturnType<typeof create<typeof ListLandmarksResponseSchema>>>()
    vi.mocked(workerAgent.listLandmarks).mockReturnValueOnce(held.promise)
    replayFrame(s, { case: 'initialPage', value: pageReply(1n) })
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()
    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 1n } })
    const signal = vi.mocked(workerAgent.listLandmarks).mock.calls[0]![2]?.signal
    expect(signal?.aborted).toBe(false)
    held.resolve(create(ListLandmarksResponseSchema, {
      landmarks: [create(LandmarkSchema, { seq: 1n, kind: LandmarkKind.USER_MESSAGE })],
      minSeq: 1n,
      maxSeq: 1n,
    }))
    await flushStream()
    expect(s.chatStore.getTimelineData(s.agentId).loaded).toBe(true)
    expect(s.chatStore.getTimelineData(s.agentId).landmarks.map(mark => mark.seq)).toEqual([1n])
    s.addAgent('third', { workerId: 'w1' })
    await flushStream()
    expect(signal?.aborted).toBe(true)
  })

  it('aborts standalone recovery on account switch and discards its eventual reply', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    const held = deferred<ReturnType<typeof pageReply>>()
    vi.mocked(workerAgent.listAgentMessages).mockReturnValueOnce(held.promise)
    s.handles[0]!.end()
    await flushStream()
    const signal = vi.mocked(workerAgent.listAgentMessages).mock.calls[0]![2]?.signal
    expect(signal?.aborted).toBe(false)
    try {
      setStorageAccountForTests('other-account')
      expect(signal?.aborted).toBe(true)
      held.resolve(pageReply(2n))
      await flushStream()
      expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(false)
    }
    finally {
      setStorageAccountForTests(TEST_USER_ID)
    }
  })

  it('does not repeat a failed recovery on unrelated updates or start a seed without a page', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    vi.mocked(workerAgent.listAgentMessages).mockRejectedValue(new Error('backend unavailable'))
    replayFrame(s, { case: 'catchUpComplete', value: {} })
    await flushStream()
    s.addAgent('inactive', { workerId: 'w1' }, { activate: false })
    await flushStream()
    expect(workerAgent.listAgentMessages).toHaveBeenCalledOnce()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()
  })

  it.each(['page', 'failure'])('handles an initial %s during a private stream outage', async (kind) => {
    const s = mountReplay({ cold: true })
    await flushStream()
    acknowledgeReplay(s)
    s.workerOnline.setOnline('w1', false)
    await flushStream()
    vi.mocked(workerAgent.listAgentMessages).mockResolvedValueOnce(pageReply(7n))
    if (kind === 'page') {
      replayFrame(s, { case: 'initialPage', value: pageReply(7n) })
      replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 7n } })
    }
    else {
      replayFrame(s, { case: 'initialReplayFailed', value: { latestSeq: 7n } })
    }
    s.workerOnline.setOnline('w1', true)
    await flushStream()
    expect(s.chatStore.getLastSeq(s.agentId)).toBe(7n)
    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(true)
    expect(workerAgent.listAgentMessages).toHaveBeenCalledTimes(kind === 'page' ? 0 : 1)
    expect(s.transmitted).toHaveLength(1)
  })

  it('avoids recovery while offline and accepts the new page when the Worker returns', async () => {
    const s = mountReplay({ cold: true })
    await flushStream()
    s.workerOnline.setOnline('w1', false)
    s.handles[0]!.end()
    await flushStream()
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
    expect(workerAgent.listLandmarks).not.toHaveBeenCalled()
    s.workerOnline.setOnline('w1', true)
    await vi.advanceTimersByTimeAsync(1000)
    acknowledgeReplay(s)
    replayFrame(s, { case: 'initialPage', value: {} })
    replayFrame(s, { case: 'catchUpComplete', value: { latestSeq: 0n } })
    expect(workerAgent.listAgentMessages).not.toHaveBeenCalled()
    expect(workerAgent.listLandmarks).toHaveBeenCalledOnce()
    expect(s.chatStore.isInitialLoadComplete(s.agentId)).toBe(true)
  })
})

describe('visible draft publication', () => {
  it('watches the published agent only after its Worker and ID match the covering draft', () => {
    createRoot((dispose) => {
      const active = { id: 'old', type: TabType.AGENT as const, tileId: 'tile', workspaceId: 'ws', workerId: 'w' }
      const drafts = createDraftTabStore()
      const [tabs, setTabs] = createSignal<Tab[]>([active])
      const { visibleKeyForTile: visible } = createVisibleTileSelection({
        drafts,
        selection: { activeTabForTile: () => active },
        view: { forTile: tabs },
        isMobileLayout: () => true,
        layoutStore: { focusedTileId: () => 'tile', getAllTileIds: () => ['tile'] },
        floatingTileIds: () => [],
      })
      expect(visible('tile')).toBe('1:old')
      const draft = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile' }, tabs(), active.id)
      expect(visible('tile')).toBeNull()
      drafts.originFor(draft).onPrepared('new', TabType.AGENT, 'w', vi.fn())
      setTabs([active, { ...active, id: 'new', workerId: 'other' }])
      expect(visible('tile')).toBeNull()
      setTabs([active, { ...active, id: 'new' }])
      expect(visible('tile')).toBe('1:new')
      dispose()
    })
  })
})
