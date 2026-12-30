import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ListAvailableProvidersResponse } from '~/generated/proto/leapmux/v1/agent_pb'
import type { CloseTabRequestSchema, CloseTabResponse } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { ControlRequest } from '~/stores/control.store'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'

import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workspaceBootstrapTimeoutMs } from '~/api/transport'
import { workerAgent, workerFile } from '~/api/workerRpc'
import { clearScheduleDraft, getScheduleDraft, setScheduleDraft } from '~/components/chat/composer/scheduleDrafts'
import { approvePlanDecision, permissionDecision } from '~/components/chat/controls/controlDecision'
import { KEEP_WORKTREE } from '~/components/shell/closeTabOnWorker'
import { useAgentOperations } from '~/components/shell/useAgentOperations'
import { AccountStoreLevelSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { ControlDecisionSchema } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { AgentActivityState, AgentInfoSchema, AgentProvider, AnswerControlGroupResponseSchema, AnswerControlResponseSchema, ControlResponseState, DefaultPermission, LaunchDefaultSchema, LaunchDefaultsSchema, RecordControlResponseResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { GitRepoStatusSchema, TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { AgentStateLevelSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { KEY_MRU_AGENT_PROVIDERS, localStorageClearForTests, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { ChannelError, channelNotOpenError } from '~/lib/channelError'
import { getTabInstanceId } from '~/lib/sync/clientId'
import { accountStore } from '~/stores/accountStore.store'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createControlStore } from '~/stores/control.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { protoToAgentTabFields } from '~/stores/tab.helpers'
import { deferred, flush } from '~/test-support/async'
import { testControlRequest } from '~/test-support/controlRequests'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { answerCloseTab, holdCloseTab } from '~/test-support/tabCloseOutcomes'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { availableProvidersResponse } from '~/test-support/workerRpcMocks'
import { REMOVE_REVIEWED, REVIEWED_HEAD } from '~/test-support/worktreeCloseChoices'
import { queueEditDraftKey } from '../chat/composer/draftIdentity'

let publisher: ReturnType<typeof createCanonicalTabPublisher>

const mockCloseTab = vi.fn<(workerId: string, req: MessageInitShape<typeof CloseTabRequestSchema>) => Promise<CloseTabResponse>>()
const mockOpenAgent = vi.fn()
const mockInterruptAgent = vi.fn()
const mockUpdateAgentSettings = vi.fn()
const mockListAvailableProviders = vi.fn<typeof workerAgent.listAvailableProviders>().mockResolvedValue(availableProvidersResponse([]))
const mockShowWarnToast = vi.fn()
const mockShowInfoToast = vi.fn()
const mockUpdateAgentGoal = vi.fn()
const mockApproveAutoReviewDenial = vi.fn()
const mockRespondAgentStartupPrompt = vi.fn()
const mockRetryAgentTurn = vi.fn()

vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  return {
    ...actual,
    workerTab: {
      ...actual.workerTab,
      closeTab: (...args: unknown[]) => mockCloseTab(...args as [string, MessageInitShape<typeof CloseTabRequestSchema>]),
    },
    workerAgent: {
      ...actual.workerAgent,
      openAgent: async (...args: unknown[]) => {
        const activePublisher = publisher
        const response = await mockOpenAgent(...args)
        const [workerId, request] = args as [string, { creation: import('~/generated/proto/leapmux/v1/tab_creation_pb').TabCreation }]
        return {
          ...response,
          agent: { ...response.agent, id: request.creation.tabId, workerId },
          publication: activePublisher.publishCreation(TabType.AGENT, workerId, request.creation),
        }
      },
      interruptAgent: (...args: unknown[]) => mockInterruptAgent(...args),
      recordControlResponse: vi.fn(),
      answerControl: vi.fn(),
      answerControlGroup: vi.fn(),
      updateAgentSettings: (...args: unknown[]) => mockUpdateAgentSettings(...args),
      updateAgentGoal: (...args: unknown[]) => mockUpdateAgentGoal(...args),
      approveAutoReviewDenial: (...args: unknown[]) => mockApproveAutoReviewDenial(...args),
      respondAgentStartupPrompt: (...args: unknown[]) => mockRespondAgentStartupPrompt(...args),
      retryAgentTurn: (...args: unknown[]) => mockRetryAgentTurn(...args),
      listAvailableProviders: (...args: Parameters<typeof workerAgent.listAvailableProviders>) => mockListAvailableProviders(...args),
    },
  }
})

vi.mock('~/api/clients', () => ({
  workspaceClient: {
    addTab: vi.fn().mockResolvedValue({}),
    removeTab: vi.fn().mockResolvedValue({}),
  },
}))

vi.mock('~/components/common/Toast', async () => {
  // The disconnect-aware helper keeps its REAL rule and reports through the same
  // spy: what these tests care about is whether the user was told, and a stub
  // that always forwarded would pass whether the rule held or not.
  const { isDisconnectError } = await import('~/api/workerErrors')
  return {
    showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
    showInfoToast: (...args: unknown[]) => mockShowInfoToast(...args),
    showWarnToastUnlessDisconnected: (message: string, err: unknown) => {
      if (!isDisconnectError(err))
        mockShowWarnToast(message, err)
    },
  }
})

// A throwaway store for the fixture mapper. `protoToAgentTabFields` writes the
// repo entry that matches the `gitToplevel` it returns, so it takes one; these
// fixtures only want the row fields.
const fixtureStore = createRepoGitStore()

let nextPosition = 0

/**
 * Place an agent tab: placement via the op path, everything else into
 * metadata. `protoToAgentTabFields` returns a mix of both, so it is split at
 * the call boundary here rather than in each test.
 */
function addAgent(
  stores: ReturnType<typeof createTestTabStores>,
  tileId: string,
  fields: { id: string } & Record<string, unknown>,
) {
  const { id, type: _type, tileId: _tileId, position: _position, workerId, ...meta } = fields as Record<string, any>
  nextPosition += 1
  addTestTab({
    type: TabType.AGENT,
    id,
    tileId,
    position: `p${nextPosition}`,
    workerId: workerId ?? '',
  })
  stores.metadata.patch(id, meta)
  // The old `tabStore.addTab` activated by default, and several tests here
  // depend on the newest tab being the active one (quick-create reads the
  // active agent's provider).
  stores.selection.setActiveById(TabType.AGENT, id)
}

/**
 * `storeWorkspaceId` keys the stores the shell answers for. The bridge
 * always delivers ws-1's tree, so a DIFFERENT id produces the
 * never-bootstrapped wedge (no projected tree for the active workspace).
 */
function setup(
  storeWorkspaceId: string = 'ws-1',
  getWorkerId: () => string = () => 'w-1',
  onDirectInput?: Parameters<typeof useAgentOperations>[0]['onDirectInput'],
) {
  const agentSessionStore = createAgentSessionStore()
  const controlStore = createControlStore()
  const harness = installTestLayoutBridge({ workspaceId: 'ws-1' })
  publisher = createCanonicalTabPublisher(harness)
  const stores = createTestTabStores(storeWorkspaceId)

  const chatStore = {
    getMessages: vi.fn().mockReturnValue([]),
    forgetAgent: vi.fn(),
    clearToolProgress: vi.fn(),
  } as any

  const repoGitStore = createRepoGitStore()
  const agentInputQueueStore = {
    clearAgent: vi.fn(),
  } as any
  const agentActivityStore = createAgentActivityStore()
  const releaseAgentComposerActionState = vi.fn()
  const forceScrollToBottom = vi.fn()
  const ops = useAgentOperations({
    agentSessionStore,
    agentInputQueueStore,
    agentActivityStore,
    chatStore,
    controlStore,
    view: stores.view,
    metadata: stores.metadata,
    selection: stores.selection,
    getActiveWorkspaceId: () => storeWorkspaceId,
    creation: createTestTabCreation(stores, repoGitStore),
    settingsLoading: {
      start: vi.fn(),
      stop: vi.fn(),
    },
    isActiveWorkspaceMutatable: () => true,
    activeWorkspace: () => ({ id: storeWorkspaceId } as Workspace),
    getCurrentTabContext: () => ({
      workerId: getWorkerId(),
      workingDir: '/tmp',
    }),
    isWorkerAvailableForLaunch: () => true,
    openAgentDraft: vi.fn(),
    setNewAgentLoadingProvider: vi.fn(),
    forceScrollToBottom,
    releaseAgentComposerActionState,
    onDirectInput,
  })

  return {
    ...stores,
    harness,
    agentSessionStore,
    controlStore,
    chatStore,
    agentInputQueueStore,
    agentActivityStore,
    releaseAgentComposerActionState,
    forceScrollToBottom,
    repoGitStore,
    ops,
    /** Place an agent on the seeded root tile — the only tile that exists. */
    add: (fields: { id: string } & Record<string, unknown>) =>
      addAgent(stores, harness.rootTileId, fields),
    /** Same, for a TERMINAL tab (the non-agent active-tab path). */
    addTerminal: (id: string, meta: Record<string, unknown> = {}) => {
      nextPosition += 1
      addTestTab({
        type: TabType.TERMINAL,
        id,
        tileId: harness.rootTileId,
        position: `p${nextPosition}`,
        workerId: (meta.workerId as string | undefined) ?? '',
      })
      stores.metadata.patch(id, meta)
      stores.selection.setActiveById(TabType.TERMINAL, id)
    },
  }
}

describe('useAgentOperations', () => {
  beforeEach(() => {
    vi.mocked(workerAgent.recordControlResponse).mockResolvedValue(create(RecordControlResponseResponseSchema, { state: ControlResponseState.COMPLETED }))
    vi.mocked(workerAgent.answerControl).mockResolvedValue(create(AnswerControlResponseSchema, { state: ControlResponseState.COMPLETED }))
    mockOpenAgent.mockReset()
    mockListAvailableProviders.mockReset()
    mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([]))
    localStorageClearForTests()
  })

  describe('handleOpenAgent', () => {
    it('uses the active agent tab provider for quick create', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, {
              id: 'new-agent',
              workerId: 'w-1',
              workingDir: '/tmp',
              agentProvider: AgentProvider.CODEX,
            }),
          })
          localStorageSet(KEY_MRU_AGENT_PROVIDERS, [AgentProvider.CLAUDE_CODE])

          const { ops, add } = setup()
          add({
            id: 'active-agent',
            workerId: 'w-1',
            workingDir: '/tmp',
            agentProvider: AgentProvider.CODEX,
          })

          await flush()
          await ops.handleOpenAgent()

          expect(mockOpenAgent).toHaveBeenCalledWith('w-1', expect.objectContaining({
            launch: expect.objectContaining({
              agentProvider: AgentProvider.CODEX,
              workingDir: '/tmp',
            }),
          }), expect.objectContaining({
            signal: expect.any(AbortSignal),
          }))
        }
        finally {
          dispose()
        }
      })
    })

    // The branch context menu states WHERE the agent runs. Without the
    // override, an agent started from a branch row on another machine would
    // open on whichever worker the focused tab happens to sit on.
    it('opens on the target\'s worker and directory when one is given', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, { id: 'new-agent', workerId: 'w-2', workingDir: '/other/worktree' }),
          })

          const { ops } = setup()
          await flush()
          // The fixture's tab context is w-1 at /tmp, so a leak from it would
          // be visible in either field.
          await ops.handleOpenAgent(AgentProvider.CLAUDE_CODE, { workerId: 'w-2', workingDir: '/other/worktree' })

          expect(mockOpenAgent).toHaveBeenCalledWith('w-2', expect.objectContaining({
            launch: expect.objectContaining({
              workingDir: '/other/worktree',
            }),
          }), expect.objectContaining({
            signal: expect.any(AbortSignal),
          }))
        }
        finally {
          dispose()
        }
      })
    })

    it('chooses a provider from the target worker for quick open', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, { id: 'new-agent', workerId: 'w-2' }),
          })
          const { ops } = setup()
          await flush()

          mockListAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CODEX]))
          await ops.providerStore.refresh('w-2')
          await ops.handleOpenAgent(undefined, { workerId: 'w-2', workingDir: '/other/repo' })

          expect(mockOpenAgent).toHaveBeenCalledWith('w-2', expect.objectContaining({
            launch: expect.objectContaining({
              agentProvider: AgentProvider.CODEX,
            }),
          }), expect.anything())
        }
        finally {
          dispose()
        }
      })
    })

    it('falls back to the current tab context when no target is given', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, { id: 'new-agent', workerId: 'w-1', workingDir: '/tmp' }),
          })

          const { ops } = setup()
          await flush()
          await ops.handleOpenAgent(AgentProvider.CLAUDE_CODE)

          expect(mockOpenAgent).toHaveBeenCalledWith('w-1', expect.objectContaining({ launch: expect.objectContaining({ workingDir: '/tmp' }) }), expect.objectContaining({
            signal: expect.any(AbortSignal),
          }))
        }
        finally {
          dispose()
        }
      })
    })

    /**
     * What a freshly opened agent really shows in the sidebar.
     *
     * The OpenAgent response carries NO git status -- the worker computes it in
     * startup phase 1 and sends it on the STARTING broadcast, so the
     * `git status` shell-out does not block the RPC
     * (`TestOpenAgent_ResponseHasNilGitStatus`). The row therefore gets no
     * `gitToplevel` from the response, and the optimistic seed is the tab's
     * only repo identity until the broadcast lands.
     *
     * That seed comes from the ACTIVE tab, which can be on a DIFFERENT worker:
     * `resolveOptimisticGitInfo` compares working directories, never worker
     * ids. So the new tab shows the other machine's branch for the length of
     * the agent's startup. This test states that, so a change to it is a
     * decision and not an accident.
     */
    it('shows the active tab\'s branch until the worker reports, even across workers', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, {
              id: 'new-agent',
              workerId: 'w-1',
              // Matched to the active tab's dir on purpose: `resolveOptimisticGitInfo`
              // compares the RESPONSE's working dir against the active tab's, and
              // refuses to copy anything when they differ.
              workingDir: '/repo',
              agentProvider: AgentProvider.CLAUDE_CODE,
              // No gitStatus: the shape the worker really sends.
            }),
          })

          const { ops, view, add, repoGitStore } = setup()
          add({
            id: 'active',
            workerId: 'w-other',
            workingDir: '/repo',
            gitToplevel: '/repo',
          })
          repoGitStore.upsert(repoKey('w-other', '/repo'), {
            workerId: 'w-other',
            toplevel: '/repo',
            branch: 'on-another-machine',
            gitStatusSeen: true,
          })

          await flush()
          await ops.handleOpenAgent()
          await flush()

          const tab = view.getAgentTab(mockOpenAgent.mock.calls[0]?.[1].creation.tabId)
          expect(tab?.gitToplevel, 'the row identity comes from the seed, not the response').toBe('/repo')
          expect(
            repoGitStore.get(repoKey('w-1', '/repo'))?.branch,
            'the guess stands in until the STARTING broadcast replaces it',
          ).toBe('on-another-machine')
        }
        finally {
          dispose()
        }
      })
    })

    /**
     * The row and the store must key the tab to the SAME repo.
     *
     * `seed` is spread BEFORE `agentFields` so the worker's own answer wins on
     * the row, exactly as it wins in the store. Reverse the two and a response
     * that resolves a different toplevel than the active tab's guess leaves the
     * row pointing at one key while the authoritative entry sits under another,
     * which is the divergence that shows a tab under the wrong repo group.
     */
    it('prefers the response\'s own toplevel over the active tab\'s guess on the row', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, {
              id: 'new-agent',
              workerId: 'w-1',
              workingDir: '/repo',
              agentProvider: AgentProvider.CLAUDE_CODE,
              // A linked worktree: the same working dir resolves to a DEEPER
              // toplevel here than the active tab recorded for its own worker.
              gitStatus: create(GitRepoStatusSchema, { toplevel: '/repo/wt' }),
            }),
          })

          const { ops, view, add } = setup()
          add({
            id: 'active',
            workerId: 'w-other',
            workingDir: '/repo',
            gitToplevel: '/repo',
          })

          await flush()
          await ops.handleOpenAgent()
          await flush()

          expect(
            view.getAgentTab(mockOpenAgent.mock.calls[0]?.[1].creation.tabId)?.gitToplevel,
            'the worker that owns this agent answered; the guess must not outrank it',
          ).toBe('/repo/wt')
        }
        finally {
          dispose()
        }
      })
    })

    it('falls back to the MRU provider when the active tab is not an agent tab', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, {
              id: 'new-agent',
              workerId: 'w-1',
              workingDir: '/tmp',
              agentProvider: AgentProvider.CODEX,
            }),
          })
          localStorageSet(KEY_MRU_AGENT_PROVIDERS, [AgentProvider.CODEX, AgentProvider.CLAUDE_CODE])

          const { ops, addTerminal } = setup()
          addTerminal('terminal-1', { workerId: 'w-1', workingDir: '/tmp' })

          await flush()
          await ops.handleOpenAgent()

          expect(mockOpenAgent).toHaveBeenCalledWith('w-1', expect.objectContaining({
            launch: expect.objectContaining({
              agentProvider: AgentProvider.CODEX,
            }),
          }), expect.objectContaining({
            signal: expect.any(AbortSignal),
          }))
        }
        finally {
          dispose()
        }
      })
    })

    /**
     * `useAgentOperations` over a tab context the caller states, with a spy for
     * the dialog. `setup()` above pins its context at w-1 / /tmp, and both
     * dialog cases below need one that resolves no complete pair.
     */
    function opsWithContext(ctx: { workerId: string, workingDir: string }, online = true) {
      const newAgentDialog = {
        open: vi.fn(),
        close: vi.fn(),
        value: () => null,
      }
      installTestLayoutBridge({ workspaceId: 'ws-1' })
      const stores = createTestTabStores('ws-1')
      const chatStore = {
        getMessages: vi.fn().mockReturnValue([]),
        forgetAgent: vi.fn(),
      } as any

      const ops = useAgentOperations({
        agentSessionStore: createAgentSessionStore(),
        agentInputQueueStore: {
          clearAgent: vi.fn(),
        } as any,
        agentActivityStore: createAgentActivityStore(),
        chatStore,
        controlStore: createControlStore(),
        view: stores.view,
        metadata: stores.metadata,
        selection: stores.selection,
        getActiveWorkspaceId: () => 'ws-1',
        creation: createTestTabCreation(stores),
        settingsLoading: {
          start: vi.fn(),
          stop: vi.fn(),
        },
        isActiveWorkspaceMutatable: () => true,
        activeWorkspace: () => ({ id: 'ws-1' } as Workspace),
        getCurrentTabContext: () => ctx,
        isWorkerAvailableForLaunch: () => online,
        openAgentDraft: newAgentDialog.open,
        setNewAgentLoadingProvider: vi.fn(),
        releaseAgentComposerActionState: vi.fn(),
      })
      return { ops, newAgentDialog }
    }

    it('leaves the location of an offline active tab to the launcher and refuses a nonselecting open', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, newAgentDialog } = opsWithContext({ workerId: 'offline', workingDir: '/saved/checkout' }, false)
          const provider = AgentProvider.CODEX
          await expect(ops.handleOpenAgent(provider, undefined, { select: false })).resolves.toBeUndefined()
          expect(newAgentDialog.open).not.toHaveBeenCalled()

          await expect(ops.handleOpenAgent(provider)).resolves.toBeUndefined()
          expect(newAgentDialog.open).toHaveBeenCalledExactlyOnceWith({ provider })
          expect(mockOpenAgent).not.toHaveBeenCalled()
        }
        finally { dispose() }
      })
    })

    it('preserves an offline checkout that a menu gave', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, newAgentDialog } = opsWithContext({ workerId: 'w-1', workingDir: '/tmp' }, false)
          const checkout = { workerId: 'offline', workingDir: '/saved/checkout' }
          await ops.handleOpenAgent(AgentProvider.CODEX, checkout)
          expect(newAgentDialog.open).toHaveBeenCalledExactlyOnceWith({ ...checkout, provider: AgentProvider.CODEX })
        }
        finally { dispose() }
      })
    })

    it('opens the launcher without an error when the folder of the active tab is gone', async () => {
      await createRoot(async (dispose) => {
        using statFile = vi.spyOn(workerFile, 'statFile')
          .mockRejectedValue(new ChannelError('rpc', 'file not found', { code: Code.NotFound }))
        try {
          const { ops, newAgentDialog } = opsWithContext({ workerId: 'w-1', workingDir: '/repo-worktrees/deleted' })
          await expect(ops.handleOpenAgent(AgentProvider.CODEX)).resolves.toBeUndefined()
          expect(statFile).toHaveBeenCalledWith('w-1', { path: '/repo-worktrees/deleted' }, undefined)
          expect(newAgentDialog.open).toHaveBeenCalledExactlyOnceWith({ provider: AgentProvider.CODEX })
          expect(mockOpenAgent).not.toHaveBeenCalled()
          expect(mockShowWarnToast).not.toHaveBeenCalled()
        }
        finally { dispose() }
      })
    })

    it('reports the error of the Worker when the folder of a menu is gone', async () => {
      await createRoot(async (dispose) => {
        using statFile = vi.spyOn(workerFile, 'statFile')
        const refused = new ChannelError('rpc', 'no such file or directory', { code: Code.InvalidArgument })
        mockOpenAgent.mockRejectedValueOnce(refused)
        try {
          const { ops, newAgentDialog } = opsWithContext({ workerId: 'w-1', workingDir: '/tmp' })
          await ops.handleOpenAgent(AgentProvider.CODEX, { workerId: 'w-1', workingDir: '/repo-worktrees/deleted' })
          expect(statFile).not.toHaveBeenCalled()
          expect(newAgentDialog.open).not.toHaveBeenCalled()
          expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to open agent', refused)
        }
        finally { dispose() }
      })
    })

    it('never opens on another Worker with the directory from the current tab', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, newAgentDialog } = opsWithContext({ workerId: 'original', workingDir: '/private/current' })
          await ops.handleOpenAgent(AgentProvider.CODEX, { workerId: 'second' })
          expect(mockOpenAgent).not.toHaveBeenCalled()
          expect(newAgentDialog.open).toHaveBeenCalledExactlyOnceWith({ workerId: 'second', provider: AgentProvider.CODEX })
        }
        finally { dispose() }
      })
    })

    it('opens the dialog when the working directory is unknown', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, newAgentDialog } = opsWithContext({ workerId: 'w-1', workingDir: '' })

          // The dialog opens the agent, if any, so this call knows no id.
          await expect(ops.handleOpenAgent()).resolves.toBeUndefined()

          expect(newAgentDialog.open).toHaveBeenCalled()
          expect(mockOpenAgent).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    // The dialog is the fallback when neither the target nor the context
    // resolves a whole (worker, directory) pair -- and it has to open ON the
    // target. An `open({})` here would drop what the caller did know and ask
    // the user for a Worker and a path the branch row already stated.
    it('opens the dialog on the target when the pair is incomplete', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, newAgentDialog } = opsWithContext({ workerId: '', workingDir: '' })

          await expect(ops.handleOpenAgent(undefined, { workingDir: '/other/worktree' })).resolves.toBeUndefined()

          expect(mockOpenAgent).not.toHaveBeenCalled()
          expect(newAgentDialog.open).toHaveBeenCalledTimes(1)
          expect(newAgentDialog.open.mock.calls[0]?.[0]).toEqual({ workingDir: '/other/worktree' })
        }
        finally {
          dispose()
        }
      })
    })

    // The worker RPC is the step that cannot be taken back: a placement
    // refusal AFTER it strands an orphaned agent on the worker with no tab
    // to reach it by. When the workspace's tree never arrived, the open
    // must refuse BEFORE the RPC.
    it('refuses before the worker RPC when the workspace has no projected tree', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          // The bridge delivers ws-1's tree; the shell answers for a
          // workspace the bootstrap never delivered, so placement has no
          // projected tile to resolve to.
          const { ops } = setup('ws-never-bootstrapped')

          await flush()
          // No agent opened, so a caller that binds the agent gets no id.
          await expect(ops.handleOpenAgent()).resolves.toBeUndefined()

          expect(mockOpenAgent).not.toHaveBeenCalled()
          expect(mockShowWarnToast).toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    // A Browser tab's To: menu binds the agent that it opened, so the id of
    // the new tab must come back through the call.
    it('resolves with the id of the agent tab that it opened', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, { workerId: 'w-1', workingDir: '/tmp' }),
          })
          const { ops, view } = setup()
          await flush()

          const opened = await ops.handleOpenAgent(AgentProvider.CLAUDE_CODE)

          const request = mockOpenAgent.mock.calls[0]?.[1] as { creation: { tabId: string } }
          expect(opened).toBe(request.creation.tabId)
          expect(view.getAgentTab(request.creation.tabId)).toBeDefined()
        }
        finally {
          dispose()
        }
      })
    })

    it('resolves with no id when the Worker refuses the open', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockRejectedValue(new ConnectError('no such directory', Code.NotFound))
          const { ops } = setup()
          await flush()

          await expect(ops.handleOpenAgent(AgentProvider.CLAUDE_CODE)).resolves.toBeUndefined()

          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to open agent', expect.anything())
        }
        finally {
          dispose()
        }
      })
    })

    it('adds the agent beside the tab on screen when the caller does not select it', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          mockOpenAgent.mockResolvedValue({
            agent: create(AgentInfoSchema, { workerId: 'w-1', workingDir: '/tmp' }),
          })
          const { ops, add, view, selection } = setup()
          add({ id: 'on-screen', workerId: 'w-1', workingDir: '/tmp' })
          await flush()

          const opened = await ops.handleOpenAgent(AgentProvider.CLAUDE_CODE, undefined, { select: false })

          expect(opened).toBeDefined()
          expect(view.getAgentTab(opened!)?.tileId).toBe(view.getAgentTab('on-screen')?.tileId)
          expect(selection.activeTabForWorkspace('ws-1')?.id).toBe('on-screen')
        }
        finally {
          dispose()
        }
      })
    })

    // A refused open is not a use: recording it would promote a provider
    // the user never successfully opened, and the next quick-create pick
    // (MRU order) would follow a phantom.
    it('does not record an MRU provider use when the open is refused', async () => {
      await createRoot(async (dispose) => {
        try {
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
          const { ops } = setup('ws-never-bootstrapped')

          await flush()
          await ops.handleOpenAgent(AgentProvider.CODEX)

          expect(mockOpenAgent).not.toHaveBeenCalled()
          expect(localStorageGet(KEY_MRU_AGENT_PROVIDERS), 'a refused open is not a use').toBeUndefined()
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('openAgentInWorkspace', () => {
    it('sends a requested session ID in sessionSource.resumeSessionId', async () => {
      await createRoot(async (dispose) => {
        try {
          mockOpenAgent.mockReset()
          mockOpenAgent.mockResolvedValueOnce({
            agent: create(AgentInfoSchema, {
              id: 'unused',
              workerId: 'w-1',
              workingDir: '/tmp',
              agentProvider: AgentProvider.CODEX,
            }),
          })
          const { ops } = setup()

          const opened = await ops.openAgentInWorkspace({
            workspaceId: 'ws-1',
            workerId: 'w-1',
            workingDir: '/tmp',
            sessionId: 'sess-42',
            agentProvider: AgentProvider.CODEX,
          })

          expect(mockOpenAgent).toHaveBeenCalledOnce()
          expect(opened).toBe(mockOpenAgent.mock.calls[0]?.[1].creation.tabId)
          expect(mockOpenAgent.mock.calls[0]?.[1]).toMatchObject({
            launch: { agentProvider: AgentProvider.CODEX, workingDir: '/tmp' },
            sessionSource: {
              case: 'resumeSessionId',
              value: 'sess-42',
            },
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('leaves sessionSource unset when no session ID is requested', async () => {
      await createRoot(async (dispose) => {
        try {
          mockOpenAgent.mockReset()
          mockOpenAgent.mockResolvedValueOnce({
            agent: create(AgentInfoSchema, {
              id: 'unused',
              workerId: 'w-1',
              workingDir: '/tmp',
              agentProvider: AgentProvider.CODEX,
            }),
          })
          const { ops } = setup()

          const opened = await ops.openAgentInWorkspace({
            workspaceId: 'ws-1',
            workerId: 'w-1',
            workingDir: '/tmp',
            agentProvider: AgentProvider.CODEX,
          })

          expect(mockOpenAgent).toHaveBeenCalledOnce()
          expect(opened).toBe(mockOpenAgent.mock.calls[0]?.[1].creation.tabId)
          expect(mockOpenAgent.mock.calls[0]?.[1].sessionSource).toEqual({ case: undefined })
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('handleInterrupt', () => {
    it('leaves live state to the authoritative completion event', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add, agentSessionStore, chatStore } = setup()
          const agent = create(AgentInfoSchema, {
            id: 'codex-1',
            workerId: 'w-1',
            agentProvider: AgentProvider.CODEX,
            agentSessionId: 'thread-1',
          })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          mockInterruptAgent.mockResolvedValue({})
          agentSessionStore.applyProgress('codex-1', { revision: 1, thinkingTokens: 100 })

          await ops.handleInterrupt('codex-1')

          expect(mockInterruptAgent).toHaveBeenCalledWith('w-1', {
            agentId: 'codex-1',
          })
          expect(agentSessionStore.getProgress('codex-1').thinkingTokens).toBe(100)
          expect(chatStore.clearToolProgress).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('keeps live state when the worker rejects the interrupt', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add, agentSessionStore, chatStore } = setup()
          const agent = create(AgentInfoSchema, {
            id: 'codex-1',
            workerId: 'w-1',
            agentProvider: AgentProvider.CODEX,
            agentSessionId: 'thread-1',
          })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          mockInterruptAgent.mockRejectedValue(new Error('interrupt failed'))
          agentSessionStore.applyProgress('codex-1', { revision: 1, thinkingTokens: 100 })

          await ops.handleInterrupt('codex-1')

          expect(agentSessionStore.getProgress('codex-1').thinkingTokens).toBe(100)
          expect(chatStore.clearToolProgress).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('handleAgentRoleChange', () => {
    it('sends only the role, and says when the agent gets it', () => createRoot(async (dispose) => {
      const { ops, add } = setup()
      add({ id: 'a-1', workerId: 'w-1', title: 'Token rotation' })
      mockUpdateAgentSettings.mockReset()
      await ops.handleAgentRoleChange('a-1', 'on-call')
      expect(mockUpdateAgentSettings).toHaveBeenLastCalledWith('w-1', { agentId: 'a-1', settings: { roleId: 'on-call' } })
      expect(mockShowInfoToast).toHaveBeenLastCalledWith('Token rotation gets the role with its next input.')
      await ops.handleAgentRoleChange('a-1', '')
      expect(mockUpdateAgentSettings).toHaveBeenLastCalledWith('w-1', { agentId: 'a-1', settings: { roleId: '' } })
      expect(mockShowInfoToast).toHaveBeenLastCalledWith('Token rotation works without a role from its next input on.')
      mockUpdateAgentSettings.mockRejectedValueOnce(new Error('This role does not exist.'))
      await ops.handleAgentRoleChange('a-1', 'gone')
      expect(mockShowWarnToast).toHaveBeenLastCalledWith('Failed to change the role', expect.any(Error))
      await ops.handleAgentRoleChange('unknown', 'on-call')
      expect(mockUpdateAgentSettings).toHaveBeenCalledTimes(3)
      dispose()
    }))
  })

  describe('handleAgentSettingChange', () => {
    it('rolls back to the prior current value and labels the toast from the option group', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          // The current value of an axis lives on its option group's
          // `currentValue`; the tab derives `optionValues.opencode_mode` from it.
          const agent = create(AgentInfoSchema, {
            id: 'a-1',
            workerId: 'w-1',
            optionGroups: [
              {
                id: 'opencode_mode',
                label: 'Execution Mode',
                currentValue: 'safe',
                defaultValue: 'safe',
                options: [
                  { id: 'safe', name: 'Safe' },
                  { id: 'fast', name: 'Fast' },
                ],
              },
            ],
          })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          mockUpdateAgentSettings.mockRejectedValueOnce(new Error('boom'))

          await ops.handleAgentSettingChange('a-1', {
            sets: { opencode_mode: 'fast' },
          })

          // One RPC carrying the uniform `{ options: { [groupKey]: value } }` payload.
          expect(mockUpdateAgentSettings).toHaveBeenCalledWith(
            'w-1',
            {
              agentId: 'a-1',
              settings: {
                options: { opencode_mode: 'fast' },
              },
            },
            {
              timeoutMs: workspaceBootstrapTimeoutMs(),
            },
          )
          // The failed change rolls back to the prior current value ('safe').
          expect(view.getAgentTab('a-1')?.optionValues?.opencode_mode).toBe('safe')
          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to change Execution Mode', expect.any(Error))
        }
        finally {
          dispose()
        }
      })
    })

    it('rollback re-reads current state to avoid clobbering concurrent changes', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          const agent = create(AgentInfoSchema, {
            id: 'a-concurrent',
            workerId: 'w-1',
            optionGroups: [
              {
                id: 'permission_profile',
                label: 'Permissions',
                currentValue: ':workspace',
                defaultValue: ':workspace',
                options: [
                  { id: ':workspace', name: 'Workspace' },
                  { id: ':danger-full-access', name: 'Full Access' },
                ],
              },
              {
                id: 'service_tier',
                label: 'Fast Mode',
                currentValue: 'default',
                defaultValue: 'default',
                options: [
                  { id: 'fast', name: 'On' },
                  { id: 'default', name: 'Off' },
                ],
              },
            ],
          })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })

          // First call will fail; second succeeds.
          let rejectFirst!: (err: Error) => void
          mockUpdateAgentSettings.mockImplementationOnce(() => new Promise((_resolve, reject) => {
            rejectFirst = reject
          }))
          mockUpdateAgentSettings.mockResolvedValueOnce({})

          // Launch both changes concurrently.
          const p1 = ops.handleAgentSettingChange('a-concurrent', {
            sets: { permission_profile: ':danger-full-access' },
          })
          const p2 = ops.handleAgentSettingChange('a-concurrent', {
            sets: { service_tier: 'fast' },
          })

          // Both optimistic updates should be applied.
          const mid = view.getAgentTab('a-concurrent')
          expect(mid?.optionValues?.permission_profile).toBe(':danger-full-access')
          expect(mid?.optionValues?.service_tier).toBe('fast')

          // Fail the first RPC. Its rollback reverts permission_profile only and
          // keeps service_tier.
          rejectFirst(new Error('profile fail'))
          await p1
          await p2

          const final = view.getAgentTab('a-concurrent')
          expect(final?.optionValues?.permission_profile).toBe(':workspace')
          expect(final?.optionValues?.service_tier).toBe('fast')
        }
        finally {
          dispose()
        }
      })
    })

    it('rolls back to unset when the group had no prior current value', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          // No `currentValue` on the group, so the tab carries no prior value for
          // the axis; a failed change reverts by DELETING the key (not writing ''),
          // so agentTabOptionGroups falls through to the catalog's confirmed value
          // instead of blanking the group with a spurious empty override.
          const agent = create(AgentInfoSchema, {
            id: 'a-2',
            workerId: 'w-1',
            optionGroups: [
              {
                id: 'opencode_mode',
                label: 'Execution Mode',
                options: [
                  { id: 'safe', name: 'Safe' },
                  { id: 'fast', name: 'Fast' },
                ],
              },
            ],
          })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          mockUpdateAgentSettings.mockRejectedValueOnce(new Error('boom'))

          await ops.handleAgentSettingChange('a-2', {
            sets: { opencode_mode: 'fast' },
          })

          const values = view.getAgentTab('a-2')?.optionValues
          expect(values && 'opencode_mode' in values).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('handleAgentClose', () => {
    it('removes agent/tab synchronously BEFORE the close RPC resolves', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, chatStore, agentInputQueueStore, releaseAgentComposerActionState, ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-1', workerId: 'w-1' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          add({
            id: 'a-1',
            title: 'Agent Olivia',
            workerId: 'w-1',
            workingDir: '/tmp',
          })

          // Never-resolving RPC to prove the UI mutation is synchronous.
          mockCloseTab.mockReturnValueOnce(new Promise(() => {}))

          void ops.handleAgentClose('a-1')

          // Store mutations happened synchronously.
          expect(view.getAgentTab('a-1')).toBeUndefined()
          // Per-agent state is reclaimed synchronously too.
          expect(chatStore.forgetAgent).toHaveBeenCalledWith('a-1')
          expect(agentInputQueueStore.clearAgent).toHaveBeenCalledWith('a-1')
          expect(releaseAgentComposerActionState).toHaveBeenCalledWith('a-1')
          // Without a choice, the RPC says that nobody asked the user.
          expect(mockCloseTab).toHaveBeenCalledWith('w-1', {
            tab: { tabType: TabType.AGENT, tabId: 'a-1' },
            worktreeAction: WorktreeAction.UNSPECIFIED,
            closeId: expect.any(String),
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('forgets the schedule drafts of the closed agent and keeps every other agent\'s', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-sched', workerId: 'w-1' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          setScheduleDraft('a-sched', '2030-01-01T18:45')
          setScheduleDraft(queueEditDraftKey('a-sched', 'input-1'), '')
          setScheduleDraft('a-other', '2030-01-02T18:45')
          mockCloseTab.mockReturnValueOnce(new Promise(() => {}))

          void ops.handleAgentClose('a-sched')

          expect(getScheduleDraft('a-sched')).toBeUndefined()
          expect(getScheduleDraft(queueEditDraftKey('a-sched', 'input-1'))).toBeUndefined()
          expect(getScheduleDraft('a-other')).toBe('2030-01-02T18:45')
          clearScheduleDraft('a-other')
        }
        finally {
          dispose()
        }
      })
    })

    it('forgets the worker-derived busy flag when the tab retires', async () => {
      await createRoot(async (dispose) => {
        try {
          const { agentActivityStore, ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-busy', workerId: 'w-1' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          agentActivityStore.apply('a-busy', AgentActivityState.WORKING)
          mockCloseTab.mockReturnValueOnce(new Promise(() => {}))

          void ops.handleAgentClose('a-busy')

          // A subagent close is UI-only, so its run continues and the flag stays
          // true. Reviving that tab -- the same agent id -- would otherwise paint
          // a spinner and an Interrupt button before any hydration reply, on a
          // run that may already have ended. The map also grew one entry per
          // agent ever opened, for the life of the page.
          expect(agentActivityStore.isBusy('a-busy')).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })

    it('passes through the worktreeAction argument', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-remove', workerId: 'w-1' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          add({
            id: 'a-remove',
            title: 'Agent Remove',
            workerId: 'w-1',
            workingDir: '/tmp',
          })

          mockCloseTab.mockImplementationOnce(answerCloseTab({
            worktreePath: '',
            worktreeId: '',
            failureMessage: '',
            failureDetail: '',
          }))

          void ops.handleAgentClose('a-remove', REMOVE_REVIEWED)
          await flush()

          expect(mockCloseTab).toHaveBeenCalledWith('w-1', {
            tab: { tabType: TabType.AGENT, tabId: 'a-remove' },
            worktreeAction: WorktreeAction.REMOVE,
            closeId: expect.any(String),
            expectedHeadCommit: REVIEWED_HEAD,
            forceWorktreeRemoval: false,
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('passes through forced worktree removal and reviewed force reasons', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-force-remove', workerId: 'w-1' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })

          mockCloseTab.mockImplementationOnce(answerCloseTab({
            worktreePath: '',
            worktreeId: '',
            failureMessage: '',
            failureDetail: '',
          }))

          void ops.handleAgentClose('a-force-remove', {
            action: WorktreeAction.REMOVE,
            expectedHeadCommit: REVIEWED_HEAD,
            force: true,
            reviewedForceReasons: ['The worktree has uncommitted or untracked changes'],
          })
          await flush()

          expect(mockCloseTab).toHaveBeenCalledWith('w-1', {
            tab: { tabType: TabType.AGENT, tabId: 'a-force-remove' },
            worktreeAction: WorktreeAction.REMOVE,
            closeId: expect.any(String),
            expectedHeadCommit: REVIEWED_HEAD,
            forceWorktreeRemoval: true,
            reviewedForceReasons: ['The worktree has uncommitted or untracked changes'],
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('surfaces failure_message + failure_detail via toast when the RPC reports a partial failure', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-fail', workerId: 'w-1' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          add({
            id: 'a-fail',
            title: 'Agent Fail',
            workerId: 'w-1',
            workingDir: '/tmp',
          })

          mockCloseTab.mockImplementationOnce(answerCloseTab({
            worktreeId: 'wt-1',
            worktreePath: '/some/wt',
            failureMessage: 'Failed to remove worktree',
            failureDetail: 'git worktree remove /some/wt: exit 128',
          }))

          void ops.handleAgentClose('a-fail', REMOVE_REVIEWED)
          await flush()

          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to remove worktree: git worktree remove /some/wt: exit 128')
          // Tab was removed synchronously — failure doesn't roll back UI.
          expect(view.getAgentTab('a-fail')).toBeUndefined()
        }
        finally {
          dispose()
        }
      })
    })

    it('surfaces a generic toast when the RPC rejects', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-reject', workerId: 'w-1' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          add({
            id: 'a-reject',
            title: 'Agent Reject',
            workerId: 'w-1',
            workingDir: '/tmp',
          })

          const err = new Error('network down')
          mockCloseTab.mockRejectedValueOnce(err)

          void ops.handleAgentClose('a-reject')
          await flush()

          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to close agent', err)
          expect(view.getAgentTab('a-reject')).toBeUndefined()
        }
        finally {
          dispose()
        }
      })
    })

    it('skips RPC and still removes tab when workerId is missing', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          const agent = create(AgentInfoSchema, { id: 'a-2', workerId: '' })
          add({
            id: agent.id,
            ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
          })
          add({
            id: 'a-2',
            title: 'Agent Liam',
            workerId: '',
            workingDir: '',
          })

          mockCloseTab.mockClear()

          void ops.handleAgentClose('a-2')

          expect(mockCloseTab).not.toHaveBeenCalled()
          expect(view.getAgentTab('a-2')).toBeUndefined()
          expect(view.getAgentTab('a-2')).toBeUndefined()
        }
        finally {
          dispose()
        }
      })
    })

    it('skips RPC when agent is not found in store', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()

          mockCloseTab.mockClear()

          void ops.handleAgentClose('nonexistent')

          expect(mockCloseTab).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    /**
     * The worker holds the parent chain, so its `descendant_agent_ids` is the
     * authoritative list of subagent tabs that go with this one.
     *
     * `handleTabClose` sweeps them optimistically from this client's own tabs,
     * which is what updates the strip on the click. It cannot see a subagent
     * tab opened moments ago, though: `openSubagentTab` leaves `parentAgentId`
     * to `listAgents` hydration, so until that lands the tab looks parentless
     * and would outlive the agent that fed it.
     */
    it('retires the subagent tabs the worker reports under the closed agent', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          for (const id of ['a-root', 'a-child', 'a-grandchild']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          // No parentAgentId on either child: the hydration that would set one
          // has not landed, which is exactly when the local sweep is blind.
          expect(view.getAgentTab('a-child')).toBeDefined()

          mockCloseTab.mockImplementationOnce(answerCloseTab({
            worktreePath: '',
            worktreeId: '',
            failureMessage: '',
            failureDetail: '',
            descendantAgentIds: ['a-grandchild', 'a-child'],
          }))

          void ops.handleAgentClose('a-root')
          // The parent goes synchronously; the children wait on the worker.
          expect(view.getAgentTab('a-root')).toBeUndefined()
          expect(view.getAgentTab('a-child')).toBeDefined()

          await flush()
          expect(view.getAgentTab('a-child')).toBeUndefined()
          expect(view.getAgentTab('a-grandchild')).toBeUndefined()
        }
        finally {
          dispose()
        }
      })
    })

    /**
     * The worker answers from the `agents` table, where a row exists for every
     * subagent the provider ever spawned -- `EnsureChildAgent` creates one on
     * first sight of a spawn, whether or not anyone opened that transcript.
     *
     * The hub resolves a tombstone's workspace THROUGH the tab record, so an id
     * it has no record for is rejected as UNKNOWN_WORKSPACE, and that rejection
     * is fatal for the whole batch. Passing the worker's list through unfiltered
     * therefore does not merely waste an op: it takes the real tombstones with
     * it, and every genuine subagent tab stays open.
     */
    it('retires only the reported ids it holds a live tab for', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add, harness } = setup()
          for (const id of ['a-root3', 'a-real']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }

          mockCloseTab.mockImplementationOnce(answerCloseTab({
            worktreePath: '',
            worktreeId: '',
            failureMessage: '',
            failureDetail: '',
            // `a-never-opened` ran as a subagent but nobody opened its tab.
            descendantAgentIds: ['a-never-opened', 'a-real'],
          }))

          void ops.handleAgentClose('a-root3')
          await flush()

          expect(view.getAgentTab('a-real'), 'the tab that exists is retired').toBeUndefined()
          expect(harness.speculativeState.tabs['a-never-opened']).toBeUndefined()
          const closedTabIds = harness.submittedCommands.flatMap(cmd =>
            cmd.kind.case === 'closeTabs'
              ? cmd.kind.value.tabs.map(t => t.tabId)
              : [],
          )
          expect(
            closedTabIds,
            'no closeTabs command is emitted for an id with no tab record',
          ).not.toContain('a-never-opened')
        }
        finally {
          dispose()
        }
      })
    })

    /**
     * A descendant the optimistic sweep could not see never goes through
     * `handleTabClose`, so this pass is what retires it here. Its chat-store
     * entry (loaded window, live tail, command streams, span index, and to-dos),
     * its input queue snapshot, its control-store entry, and its attachments go
     * at once, and do not wait for the metadata sweep.
     */
    it('reclaims per-agent store state for each subagent it retires', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add, chatStore, agentInputQueueStore, controlStore, releaseAgentComposerActionState } = setup()
          for (const id of ['a-root4', 'a-kid']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          const clearAgent = vi.spyOn(controlStore, 'clearAgent')

          mockCloseTab.mockImplementationOnce(answerCloseTab({
            worktreePath: '',
            worktreeId: '',
            failureMessage: '',
            failureDetail: '',
            descendantAgentIds: ['a-kid'],
          }))

          void ops.handleAgentClose('a-root4')
          await flush()

          expect(chatStore.forgetAgent).toHaveBeenCalledWith('a-kid')
          expect(agentInputQueueStore.clearAgent).toHaveBeenCalledWith('a-kid')
          expect(clearAgent).toHaveBeenCalledWith('a-kid')
          expect(releaseAgentComposerActionState).toHaveBeenCalledWith('a-kid')
        }
        finally {
          dispose()
        }
      })
    })

    // The same ID can return to the layout, and the Worker sends the prompts and
    // the activity of an agent only when they change.
    it('keeps the activity and the prompts of a subagent whose tab closes', () => {
      createRoot((dispose) => {
        try {
          const { ops, metadata, agentActivityStore, controlStore, chatStore } = setup()
          metadata.applyAgentStateLevel('w-1', create(AgentStateLevelSchema, { agentId: 'child', parentAgentId: 'root', title: 'Review' }))
          agentActivityStore.seedPublished('child', AgentActivityState.WORKING)
          controlStore.addRequest('child', testControlRequest({ requestId: 'r-1', agentId: 'child' }))

          ops.retireAgentTabLocally('child')

          expect(agentActivityStore.publishedState('child')).toBe(AgentActivityState.WORKING)
          expect(controlStore.getRequests('child').map(request => request.requestId)).toEqual(['r-1'])
          expect(chatStore.forgetAgent, 'the state of the view goes').toHaveBeenCalledWith('child')

          // The Worker ends the subagent, so its state goes with the next close.
          metadata.removeAgentState('w-1', 'child')
          ops.retireAgentTabLocally('child')

          expect(agentActivityStore.publishedStateIfKnown('child')).toBeUndefined()
          expect(controlStore.getRequests('child')).toEqual([])
        }
        finally {
          dispose()
        }
      })
    })

    // A rejected close reports nothing, and the tab sweep must not throw on the
    // way past -- `closeTabOnWorker` owns the user-facing error.
    it('retires no subagent tab when the close RPC rejects', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, add } = setup()
          for (const id of ['a-root2', 'a-child2']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          mockCloseTab.mockRejectedValueOnce(new Error('worker unreachable'))

          void ops.handleAgentClose('a-root2')
          await flush()

          expect(view.getAgentTab('a-child2'), 'nothing said this tab should go').toBeDefined()
        }
        finally {
          dispose()
        }
      })
    })

    /**
     * An ordinary close that the Hub already acknowledged owns no second
     * tombstone: the Worker's canonical native sweep retires a late view
     * through its own layout event. That event can land before or after the
     * Worker's reply, and the view's per-agent stores must go either way.
     */
    it.each(['reply', 'event'] as const)('reclaims a late native view when the %s arrives first', async (first) => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add, view, harness, chatStore, agentInputQueueStore, controlStore, releaseAgentComposerActionState } = setup()
          for (const id of ['a-root', 'a-late']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          const clearAgent = vi.spyOn(controlStore, 'clearAgent')
          const commands = harness.submittedCommands.length
          const reply = holdCloseTab()
          mockCloseTab.mockImplementationOnce(reply.implementation)
          // The Hub removes the native tab that the Worker's sweep retired.
          const sweep = () => publisher.remove('a-late')

          const closing = ops.handleAgentClose('a-root', KEEP_WORKTREE, 'w-1')
          if (first === 'event') {
            sweep()
            expect(view.getAgentTab('a-late')).toBeUndefined()
          }
          reply.deliver({
            teardownState: TabTeardownState.CONFIRMED,
            descendantAgentIds: ['a-late'],
          })
          await closing
          await flush()

          expect(chatStore.forgetAgent).toHaveBeenCalledWith('a-late')
          expect(agentInputQueueStore.clearAgent).toHaveBeenCalledWith('a-late')
          expect(clearAgent).toHaveBeenCalledWith('a-late')
          expect(releaseAgentComposerActionState).toHaveBeenCalledWith('a-late')
          // The client published nothing: the view leaves through the Hub event alone.
          expect(harness.submittedCommands).toHaveLength(commands)
          if (first === 'reply') {
            expect(view.getAgentTab('a-late')).toBeDefined()
            sweep()
          }
          expect(view.getAgentTab('a-late')).toBeUndefined()
        }
        finally {
          dispose()
        }
      })
    })

    it.each([TabTeardownState.PENDING, TabTeardownState.FAILED])('keeps a late native view when the committed teardown is %s', async (teardownState) => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add, view, harness, chatStore } = setup()
          for (const id of ['a-root', 'a-late']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          const commands = harness.submittedCommands.length
          mockCloseTab.mockImplementationOnce(answerCloseTab({
            teardownState,
            descendantAgentIds: ['a-late'],
          }))

          await ops.handleAgentClose('a-root', KEEP_WORKTREE, 'w-1')
          await flush()

          expect(view.getAgentTab('a-late')).toBeDefined()
          expect(chatStore.forgetAgent).not.toHaveBeenCalledWith('a-late')
          expect(harness.submittedCommands).toHaveLength(commands)
        }
        finally {
          dispose()
        }
      })
    })

    it('surfaces a rejected committed close without touching the late native view', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add, view, harness, chatStore } = setup()
          for (const id of ['a-root', 'a-late']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          const commands = harness.submittedCommands.length
          const err = new Error('network down')
          mockShowWarnToast.mockClear()
          mockCloseTab.mockRejectedValueOnce(err)

          await ops.handleAgentClose('a-root', KEEP_WORKTREE, 'w-1')
          await flush()

          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to close agent', err)
          expect(view.getAgentTab('a-late')).toBeDefined()
          expect(chatStore.forgetAgent).not.toHaveBeenCalledWith('a-late')
          expect(harness.submittedCommands).toHaveLength(commands)
        }
        finally {
          dispose()
        }
      })
    })

    it('ignores a committed reply that arrives after the account changed', async () => {
      await createRoot(async (dispose) => {
        let other: ReturnType<typeof installTestLayoutBridge> | undefined
        try {
          const { ops, add, harness, chatStore, releaseAgentComposerActionState } = setup()
          for (const id of ['a-root', 'a-late']) {
            const agent = create(AgentInfoSchema, { id, workerId: 'w-1' })
            add({
              id,
              ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
            })
            add({
              id,
              title: id,
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          const commands = harness.submittedCommands.length
          const reply = holdCloseTab()
          mockCloseTab.mockImplementationOnce(reply.implementation)

          const closing = ops.handleAgentClose('a-root', KEEP_WORKTREE, 'w-1')
          await flush()
          // A sign-in under another account installs another bridge.
          other = installTestLayoutBridge({ workspaceId: 'ws-1' })
          reply.deliver({
            teardownState: TabTeardownState.CONFIRMED,
            descendantAgentIds: ['a-late'],
          })
          await closing
          await flush()

          expect(chatStore.forgetAgent).not.toHaveBeenCalledWith('a-late')
          expect(releaseAgentComposerActionState).not.toHaveBeenCalledWith('a-late')
          expect(harness.submittedCommands).toHaveLength(commands)
        }
        finally {
          other?.dispose()
          dispose()
        }
      })
    })
  })

  describe('handleControlAnswer', () => {
    const allow = {
      kind: 'decision',
      decision: permissionDecision('allow'),
    } as const
    const record = { kind: 'record' } as const

    const request = (requestId: string, claimToken?: string): ControlRequest =>
      testControlRequest({
        requestId,
        agentId: 'a1',
        payload: {
          request: { tool_name: 'Bash' },
        },
        ...(claimToken !== undefined
          ? { claimToken }
          : {}),
      })

    it('sends a decision through AnswerControl with the plan settings inside it', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          vi.mocked(workerAgent.recordControlResponse).mockClear()
          const decision = approvePlanDecision({ permissionMode: '', clearContext: false })
          await expect(ops.handleControlAnswer(request('plan', 'claim'), { kind: 'decision', decision })).resolves.toBe('answered')
          expect(workerAgent.answerControl).toHaveBeenCalledWith(expect.any(String), {
            agentId: 'a1',
            requestId: 'plan',
            claimToken: 'claim',
            decision,
            clientId: getTabInstanceId(),
          })
          expect(vi.mocked(workerAgent.answerControl).mock.calls[0]?.[1]).not.toHaveProperty('clientSeq')
          expect(workerAgent.recordControlResponse).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('scrolls the open chat for its own answer, and leaves it alone for one from the sidebar', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore, forceScrollToBottom } = setup()
          const pending = request('r1', 'claim')
          controlStore.addRequest('a1', pending)
          await expect(ops.handleControlAnswer(pending, allow, { scrollActiveChat: false })).resolves.toBe('answered')
          expect(controlStore.getRequests('a1')).toEqual([])
          expect(forceScrollToBottom).not.toHaveBeenCalled()
          await ops.handleControlAnswer(request('r2'), allow)
          expect(forceScrollToBottom).toHaveBeenCalledOnce()
        }
        finally {
          dispose()
        }
      })
    })

    it('keeps a delivered request until its recording-only retry completes', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const pending = request('r1', 'claim')
          controlStore.addRequest('a1', pending)
          vi.mocked(workerAgent.answerControl).mockResolvedValueOnce(create(AnswerControlResponseSchema, {
            state: ControlResponseState.DELIVERED,
            error: 'storage unavailable',
          }))
          await expect(ops.handleControlAnswer(pending, allow)).rejects.toThrow('Could not save the answer: storage unavailable')
          expect(controlStore.getRequests('a1')[0]?.responseState).toBe(ControlResponseState.DELIVERED)
          await expect(ops.handleControlAnswer(pending, record)).resolves.toBe('answered')
          expect(workerAgent.recordControlResponse).toHaveBeenLastCalledWith(expect.any(String), {
            agentId: 'a1',
            requestId: 'r1',
            claimToken: 'claim',
          })
          expect(controlStore.getRequests('a1')).toEqual([])
        }
        finally {
          dispose()
        }
      })
    })

    it('retains a request when a status check finds no previous response', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const pending = request('r1', 'claim')
          controlStore.addRequest('a1', pending)
          vi.mocked(workerAgent.recordControlResponse).mockResolvedValueOnce(create(RecordControlResponseResponseSchema, { state: ControlResponseState.READY }))
          await expect(ops.handleControlAnswer(pending, record)).resolves.toBe('failed')
          expect(controlStore.getRequests('a1')[0]?.responseState).toBe(ControlResponseState.READY)
        }
        finally {
          dispose()
        }
      })
    })

    it('removes a request whose answer the Worker reports canceled', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const pending = request('r1', 'claim')
          controlStore.addRequest('a1', pending)
          vi.mocked(workerAgent.answerControl).mockResolvedValueOnce(create(AnswerControlResponseSchema, { state: ControlResponseState.CANCELED }))
          await expect(ops.handleControlAnswer(pending, allow)).resolves.toBe('answered-before')
          expect(controlStore.getRequests('a1')).toEqual([])
        }
        finally {
          dispose()
        }
      })
    })

    // The state alone does not say whose answer it is: the Worker completes the request with the
    // answer of the other device, which can be a denial.
    it.each([
      [ControlResponseState.COMPLETED, 'answered-before', 0],
      // The other answer can still fail, and the reader can then answer.
      [ControlResponseState.PENDING, 'failed', 1],
      [ControlResponseState.UNCERTAIN, 'failed', 1],
    ] as const)('does not take the answer of somebody else in the state %s for its own', async (state, result, open) => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const pending = request('r1', 'claim')
          controlStore.addRequest('a1', pending)
          vi.mocked(workerAgent.answerControl).mockResolvedValueOnce(create(AnswerControlResponseSchema, { state, answeredBefore: true }))
          await expect(ops.handleControlAnswer(pending, allow)).resolves.toBe(result)
          expect(controlStore.getRequests('a1')).toHaveLength(open)
        }
        finally {
          dispose()
        }
      })
    })

    // The agent can replace a request with another instance under the same id while
    // the reader answers it. The Worker then reports the answered instance canceled with
    // no error, so the answer fails nothing: its card goes, and the replacement's card
    // stays for the reader to answer.
    it('removes only the answered instance when the agent replaced it, and keeps the replacement', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const replaced = request('r1', 'claim-1')
          controlStore.addRequest('a1', replaced)
          controlStore.addRequest('a1', request('r1', 'claim-2'))
          vi.mocked(workerAgent.answerControl).mockResolvedValueOnce(create(AnswerControlResponseSchema, { state: ControlResponseState.CANCELED }))
          await expect(ops.handleControlAnswer(replaced, allow)).resolves.toBe('answered-before')
          expect(controlStore.getRequests('a1').map(r => r.claimToken)).toEqual(['claim-2'])
        }
        finally {
          dispose()
        }
      })
    })

    it('echoes the answered instance\'s per-instance claimToken so the worker dedups per instance', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          vi.mocked(workerAgent.answerControl).mockClear()

          await ops.handleControlAnswer(request('r1', 'instance-token-1'), allow)

          expect(workerAgent.answerControl).toHaveBeenCalledWith(
            expect.any(String),
            expect.objectContaining({ agentId: 'a1', claimToken: 'instance-token-1' }),
          )
        }
        finally {
          dispose()
        }
      })
    })

    it('echoes an empty claimToken for a request that carries none (degrades to id-only dedup)', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          vi.mocked(workerAgent.answerControl).mockClear()

          await ops.handleControlAnswer(request('r-missing'), allow)

          expect(workerAgent.answerControl).toHaveBeenCalledWith(
            expect.any(String),
            expect.objectContaining({ agentId: 'a1', claimToken: '' }),
          )
        }
        finally {
          dispose()
        }
      })
    })

    it('answers as the captured instance after the request left the store', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          vi.mocked(workerAgent.answerControl).mockClear()

          // A prior answer or cancel already removed this request. The caller holds the
          // instance, so the answer still claims on it rather than on an empty-token key,
          // which could double-win or drop the answer.
          await ops.handleControlAnswer(request('r-gone', 'captured-token-9'), allow)

          expect(workerAgent.answerControl).toHaveBeenCalledWith(
            expect.any(String),
            expect.objectContaining({ agentId: 'a1', claimToken: 'captured-token-9' }),
          )
        }
        finally {
          dispose()
        }
      })
    })

    // A reused request_id can hold a SECOND instance in the store. The answer must
    // never read a token back from there: that instance's token would claim the
    // wrong answer, and the worker would dedup the two against each other.
    it('ignores a same-id sibling in the store and answers with the captured token', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          vi.mocked(workerAgent.answerControl).mockClear()
          controlStore.addRequest('a1', request('r1', 'other-instance-token'))

          await ops.handleControlAnswer(request('r1'), allow)

          expect(workerAgent.answerControl).toHaveBeenCalledWith(
            expect.any(String),
            expect.objectContaining({ agentId: 'a1', claimToken: '' }),
          )
        }
        finally {
          dispose()
        }
      })
    })

    it.each([
      ['a decision', allow, 'answerControl'],
      ['a recording', record, 'recordControlResponse'],
    ] as const)('passes a transport failure of %s to the request UI without a duplicate toast, and clears its state', async (_what, answer, method) => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const pending = request('r1', 'claim')
          controlStore.addRequest('a1', { ...pending, responseState: ControlResponseState.READY })
          const failure = new Error('send failed')
          vi.mocked(workerAgent[method]).mockRejectedValueOnce(failure)
          const toastCount = mockShowWarnToast.mock.calls.length
          await expect(ops.handleControlAnswer(pending, answer)).rejects.toBe(failure)
          expect(mockShowWarnToast).toHaveBeenCalledTimes(toastCount)
          expect(controlStore.getRequests('a1')[0]?.responseState).toBe(ControlResponseState.UNSPECIFIED)
        }
        finally {
          dispose()
        }
      })
    })

    // The Worker checks an answer before it stores or sends anything. The request still
    // waits, so the user can remove a file or shorten the text, and answer again.
    it('keeps the request answerable when the Worker refuses the answer as invalid', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const pending = request('r1', 'claim')
          controlStore.addRequest('a1', { ...pending, responseState: ControlResponseState.READY })
          const refusal = new ChannelError('rpc', 'question 1 takes at most 500 characters', { code: Code.InvalidArgument })
          vi.mocked(workerAgent.answerControl).mockRejectedValueOnce(refusal)
          await expect(ops.handleControlAnswer(pending, allow)).rejects.toBe(refusal)
          expect(controlStore.getRequests('a1')[0]?.responseState).toBe(ControlResponseState.READY)
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('handleControlAnswerGroup', () => {
    const decision = create(ControlDecisionSchema, {
      kind: {
        case: 'question',
        value: {
          answers: [
            {
              selected: ['Red'],
              customText: '',
            },
          ],
        },
      },
    })
    const pendingQuestion = (requestId: string, claimToken: string): ControlRequest => testControlRequest({
      requestId,
      agentId: 'a1',
      claimToken,
      nonBlocking: true,
      prompt: {
        kind: 'question',
        questions: [
          {
            question: `Q ${requestId}`,
            options: [
              { label: 'Red' },
            ],
          },
        ],
      },
    })

    it('sends one AnswerControlGroup RPC and removes every answered request on completion', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const q1 = pendingQuestion('q1', 'tok-1')
          const q2 = pendingQuestion('q2', 'tok-2')
          controlStore.addRequest('a1', q1)
          controlStore.addRequest('a1', q2)
          vi.mocked(workerAgent.answerControlGroup).mockResolvedValueOnce({
            state: ControlResponseState.COMPLETED,
            error: '',
          } as never)

          await expect(ops.handleControlAnswerGroup([
            { request: q1, decision },
            { request: q2, decision },
          ])).resolves.toBe('answered')

          expect(workerAgent.answerControlGroup).toHaveBeenCalledWith(
            expect.any(String),
            expect.objectContaining({
              agentId: 'a1',
              items: [
                { requestId: 'q1', claimToken: 'tok-1', decision },
                { requestId: 'q2', claimToken: 'tok-2', decision },
              ],
            }),
          )
          expect(controlStore.getRequests('a1')).toEqual([])
        }
        finally {
          dispose()
        }
      })
    })

    it.each([
      {
        label: 'keeps every question answerable when the Worker refuses the answers as invalid',
        failure: new ChannelError('rpc', 'the files of one answer are too large', { code: Code.InvalidArgument }),
        state: ControlResponseState.READY,
      },
      {
        label: 'clears the state of every question when the connection fails',
        failure: new ChannelError('transport', 'disconnected'),
        state: ControlResponseState.UNSPECIFIED,
      },
      {
        label: 'clears the state of every question when the Worker fails for another reason',
        failure: new ChannelError('rpc', 'the database is locked', { code: Code.Internal }),
        state: ControlResponseState.UNSPECIFIED,
      },
    ])('$label', async ({ failure, state }) => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const questions = [pendingQuestion('q1', 'tok-1'), pendingQuestion('q2', 'tok-2')]
          for (const question of questions)
            controlStore.addRequest('a1', { ...question, responseState: ControlResponseState.READY })
          vi.mocked(workerAgent.answerControlGroup).mockRejectedValueOnce(failure)
          await expect(ops.handleControlAnswerGroup(questions.map(question => ({ request: question, decision })))).rejects.toBe(failure)
          expect(controlStore.getRequests('a1').map(item => item.responseState)).toEqual([state, state])
        }
        finally {
          dispose()
        }
      })
    })

    it('removes a group that somebody else answered, and does not take the answer for its own', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, controlStore } = setup()
          const questions = [pendingQuestion('q1', 'tok-1'), pendingQuestion('q2', 'tok-2')]
          for (const question of questions)
            controlStore.addRequest('a1', question)
          vi.mocked(workerAgent.answerControlGroup).mockResolvedValueOnce(create(AnswerControlGroupResponseSchema, {
            state: ControlResponseState.COMPLETED,
            answeredBefore: true,
          }))
          await expect(ops.handleControlAnswerGroup(questions.map(request => ({ request, decision })))).resolves.toBe('answered-before')
          expect(controlStore.getRequests('a1')).toEqual([])
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('a session goal the provider refuses', () => {
    // A provider states its own reason for a refusal -- ZCode answers "Cannot manage
    // goals while a prompt is running". The reader has to read it, and where they read
    // it depends on which surface asked: the Set dialog stays open and has a slot for a
    // refusal, while a verb from the card's menu has no dialog to land in. See RL-004.
    it('propagates the refusal to the caller, so the Set dialog can state it', async () => {
      await createRoot(async (dispose) => {
        const { ops } = setup()
        mockUpdateAgentGoal.mockRejectedValueOnce(new Error('Cannot manage goals while a prompt is running'))
        await expect(ops.updateGoal('a1', 'set', 'Keep NOTES.md accurate')).rejects.toThrow('Cannot manage goals while a prompt is running')
        dispose()
      })
    })

    it('reports a refused menu verb, which has no dialog to state it', async () => {
      await createRoot(async (dispose) => {
        const { ops } = setup()
        mockUpdateAgentGoal.mockRejectedValueOnce(new Error('Cannot manage goals while a prompt is running'))
        await expect(ops.handleGoalAction('a1', 'pause')).resolves.toBe(false)
        expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to update the session goal', expect.any(Error))
        dispose()
      })
    })

    it('reports success for a verb the provider accepts', async () => {
      await createRoot(async (dispose) => {
        const { ops } = setup()
        // The toast spy is shared by the whole file and never reset, so this reads only
        // what THIS verb reported.
        mockShowWarnToast.mockClear()
        mockUpdateAgentGoal.mockResolvedValueOnce({})
        await expect(ops.handleGoalAction('a1', 'clear')).resolves.toBe(true)
        expect(mockShowWarnToast).not.toHaveBeenCalledWith('Failed to update the session goal', expect.anything())
        dispose()
      })
    })
  })

  describe('handleApproveAutoReviewDenial', () => {
    it('sends the agent, the row and the review to the agent\'s worker', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add } = setup()
          add({ id: 'a1', workerId: 'w-7', agentProvider: AgentProvider.CODEX })
          mockShowWarnToast.mockClear()
          mockApproveAutoReviewDenial.mockReset()
          mockApproveAutoReviewDenial.mockResolvedValueOnce({})
          await expect(ops.handleApproveAutoReviewDenial('a1', 'm1', 'r1')).resolves.toBeUndefined()
          expect(mockApproveAutoReviewDenial).toHaveBeenCalledWith('w-7', { agentId: 'a1', messageId: 'm1', reviewId: 'r1' })
          expect(mockShowWarnToast).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('reports a refusal and passes it to the caller, so the button can enable itself again', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add } = setup()
          add({ id: 'a1', workerId: 'w-7', agentProvider: AgentProvider.CODEX })
          mockShowWarnToast.mockClear()
          const refusal = new Error('Codex accepts this approval only in the main thread')
          mockApproveAutoReviewDenial.mockReset()
          mockApproveAutoReviewDenial.mockRejectedValueOnce(refusal)
          await expect(ops.handleApproveAutoReviewDenial('a1', 'm1', 'r1')).rejects.toBe(refusal)
          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to approve the action', refusal)
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('handleRespondAgentStartupPrompt', () => {
    it('sends the prompt decision to the agent\'s worker', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add } = setup()
          add({ id: 'a1', workerId: 'w-7', agentProvider: AgentProvider.ZCODE })
          mockShowWarnToast.mockClear()
          mockRespondAgentStartupPrompt.mockReset()
          mockRespondAgentStartupPrompt.mockResolvedValueOnce({})
          await expect(ops.handleRespondAgentStartupPrompt('a1', 'prompt-1', true)).resolves.toBeUndefined()
          expect(mockRespondAgentStartupPrompt).toHaveBeenCalledWith('w-7', { agentId: 'a1', promptId: 'prompt-1', proceed: true })
          expect(mockShowWarnToast).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('shows a warning toast and re-throws when the confirmation RPC fails', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, add } = setup()
          add({ id: 'a1', workerId: 'w-7', agentProvider: AgentProvider.ZCODE })
          mockShowWarnToast.mockClear()
          const failure = new Error('prompt expired')
          mockRespondAgentStartupPrompt.mockReset()
          mockRespondAgentStartupPrompt.mockRejectedValueOnce(failure)
          await expect(ops.handleRespondAgentStartupPrompt('a1', 'prompt-1', false)).rejects.toBe(failure)
          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to send startup confirmation', failure)
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('handleRetryTurn', () => {
    /** Place a Codex agent on worker w-1, so the retry resolves its worker. */
    function setupCodexAgent() {
      const ctx = setup()
      const agent = create(AgentInfoSchema, {
        id: 'codex-1',
        workerId: 'w-1',
        agentProvider: AgentProvider.CODEX,
        agentSessionId: 'thread-1',
      })
      ctx.add({
        id: agent.id,
        ...protoToAgentTabFields(fixtureStore, agent.workerId, agent),
      })
      return ctx
    }

    it('sends the offered turn and model to the worker of the agent', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setupCodexAgent()
          // The toast spy is shared by the whole file and never reset, so this
          // reads only what THIS retry reported.
          mockShowWarnToast.mockClear()
          mockRetryAgentTurn.mockReset()
          mockRetryAgentTurn.mockResolvedValueOnce({})

          await expect(ops.handleRetryTurn('codex-1', 'turn-1', 'gpt-6-luna')).resolves.toBe(true)

          expect(mockRetryAgentTurn).toHaveBeenCalledOnce()
          expect(mockRetryAgentTurn).toHaveBeenCalledWith('w-1', { agentId: 'codex-1', turnId: 'turn-1', model: 'gpt-6-luna' })
          expect(mockShowWarnToast).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    // The banner has no slot for a refusal, so the toast is the only place
    // where the user reads it. The call resolves false, so the banner can let
    // the user try again while the offer stands.
    it('reports a refused retry through a toast and resolves false', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setupCodexAgent()
          mockShowWarnToast.mockClear()
          mockRetryAgentTurn.mockReset()
          const refusal = new ConnectError('the agent no longer offers this retry', Code.FailedPrecondition)
          mockRetryAgentTurn.mockRejectedValueOnce(refusal)

          await expect(ops.handleRetryTurn('codex-1', 'turn-1', 'gpt-6-luna')).resolves.toBe(false)

          expect(mockShowWarnToast).toHaveBeenCalledOnce()
          expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to retry on a faster model', refusal)
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('provider discovery', () => {
    it('applies the list it receives', async () => {
      await createRoot(async (dispose) => {
        try {
          mockShowWarnToast.mockClear()
          mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          const { ops } = setup()
          await flush()
          expect(ops.providerStore.providers('w-1')).toEqual([AgentProvider.CLAUDE_CODE])
          expect(mockShowWarnToast).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('ignores a reply that arrives after its scope is disposed', async () => {
      mockShowWarnToast.mockClear()
      let resolveList: (value: ListAvailableProvidersResponse) => void = () => {}
      mockListAvailableProviders.mockImplementation(() => new Promise((r) => {
        resolveList = r
      }))

      let ops!: ReturnType<typeof setup>['ops']
      let dispose!: () => void
      await createRoot(async (d) => {
        dispose = d
        ops = setup().ops
        await flush()
      })
      expect(mockListAvailableProviders).toHaveBeenCalledTimes(1)

      dispose()
      resolveList(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
      await flush()
      expect(ops.providerStore.providers('w-1')).toBeUndefined()
      expect(mockShowWarnToast).not.toHaveBeenCalled()
    })

    // A newer scan supersedes the older one, so the list cannot be written
    // twice for one worker with the stale answer landing last.
    it('aborts the previous scan when a newer one starts', async () => {
      await createRoot(async (dispose) => {
        try {
          const first = deferred<ListAvailableProvidersResponse>()
          mockListAvailableProviders.mockReturnValueOnce(first.promise)
          const { ops } = setup()
          await flush()

          mockListAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CODEX]))
          void ops.providerStore.refresh('w-1')
          await flush()
          expect(ops.providerStore.providers('w-1')).toEqual([AgentProvider.CODEX])

          const signal = mockListAvailableProviders.mock.calls[0]?.[2]?.signal
          expect(signal?.aborted).toBe(true)

          first.resolve(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
          await flush()
          expect(ops.providerStore.providers('w-1')).toEqual([AgentProvider.CODEX])
        }
        finally {
          dispose()
        }
      })
    })

    // A settled failure still reaches the user. The retry budget is spent
    // inside callWorker, so what arrives here is the final answer.
    it('toasts an initial scan failure and leaves availability unknown', async () => {
      await createRoot(async (dispose) => {
        try {
          mockShowWarnToast.mockClear()
          const unavailable = new ChannelError('rpc', 'provider scan did not finish; retry', { code: Code.Unavailable })
          mockListAvailableProviders.mockRejectedValue(unavailable)
          const { ops } = setup()
          await flush()
          expect(ops.providerStore.providers('w-1')).toBeUndefined()
          expect(mockShowWarnToast).toHaveBeenCalledWith('Could not load the available agents', unavailable)
        }
        finally {
          dispose()
        }
      })
    })

    // The scan runs from an effect, so a dropped link fails it alongside every
    // other background load. Each one that spoke turned a single outage into a
    // row of toasts, all of them reading as our own plumbing.
    it('stays silent when a dropped link is what failed the scan', async () => {
      await createRoot(async (dispose) => {
        try {
          mockShowWarnToast.mockClear()
          mockListAvailableProviders.mockRejectedValue(channelNotOpenError())
          const { ops } = setup()
          await flush()
          expect(ops.providerStore.providers('w-1')).toBeUndefined()
          expect(mockShowWarnToast).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('onDirectInput direct-input auto-promotion hook', () => {
    it('invokes onDirectInput with the explicit target AgentTab for control answers, startup prompts, auto-review denial approvals, and turn retries', async () => {
      await createRoot(async (dispose) => {
        try {
          const onDirectInput = vi.fn()
          const { ops, add } = setup('ws-1', () => 'w-1', onDirectInput)
          add({ id: 'agent-target', workerId: 'w-1' })
          // Make a different tab active so tests prove explicit agentId targeting instead of active-tab lookup.
          add({ id: 'agent-focused', workerId: 'w-1' })

          mockApproveAutoReviewDenial.mockResolvedValue({})
          mockRespondAgentStartupPrompt.mockResolvedValue({})
          mockRetryAgentTurn.mockResolvedValue({})
          mockInterruptAgent.mockResolvedValue({})
          vi.mocked(workerAgent.answerControlGroup).mockResolvedValue(create(AnswerControlGroupResponseSchema, { state: ControlResponseState.COMPLETED }))

          await ops.handleControlAnswer(
            testControlRequest({ agentId: 'agent-target', requestId: 'req-1' }),
            { kind: 'decision', decision: permissionDecision('allow') },
          )
          expect(onDirectInput).toHaveBeenCalledTimes(1)
          expect(onDirectInput.mock.calls[0]?.[0]?.id).toBe('agent-target')

          // Empty group is a no-op and must not invoke onDirectInput.
          expect(await ops.handleControlAnswerGroup([])).toBe('failed')
          expect(onDirectInput).toHaveBeenCalledTimes(1)

          // Single-entry group delegates to handleControlAnswer once (no double notification).
          await ops.handleControlAnswerGroup([
            {
              request: testControlRequest({ agentId: 'agent-target', requestId: 'req-2' }),
              decision: permissionDecision('allow'),
            },
          ])
          expect(onDirectInput).toHaveBeenCalledTimes(2)
          expect(onDirectInput.mock.calls[1]?.[0]?.id).toBe('agent-target')

          // Multi-entry group notifies once for the group's agentId.
          await ops.handleControlAnswerGroup([
            {
              request: testControlRequest({ agentId: 'agent-target', requestId: 'req-3' }),
              decision: create(ControlDecisionSchema),
            },
            {
              request: testControlRequest({ agentId: 'agent-target', requestId: 'req-4' }),
              decision: create(ControlDecisionSchema),
            },
          ])
          expect(onDirectInput).toHaveBeenCalledTimes(3)
          expect(onDirectInput.mock.calls[2]?.[0]?.id).toBe('agent-target')

          await ops.handleApproveAutoReviewDenial('agent-target', 'msg-1', 'rev-1')
          expect(onDirectInput).toHaveBeenCalledTimes(4)
          expect(onDirectInput.mock.calls[3]?.[0]?.id).toBe('agent-target')

          await ops.handleRespondAgentStartupPrompt('agent-target', 'prompt-1', true)
          expect(onDirectInput).toHaveBeenCalledTimes(5)
          expect(onDirectInput.mock.calls[4]?.[0]?.id).toBe('agent-target')

          await ops.handleRetryTurn('agent-target', 'turn-1', 'fast-model')
          expect(onDirectInput).toHaveBeenCalledTimes(6)
          expect(onDirectInput.mock.calls[5]?.[0]?.id).toBe('agent-target')

          // Non-direct-input actions do not fire onDirectInput.
          await ops.handleInterrupt('agent-target')
          expect(onDirectInput).toHaveBeenCalledTimes(6)
        }
        finally {
          dispose()
        }
      })
    })
  })

  describe('quick-launch provider resolution with account launch defaults', () => {
    it('prefers installed new_tabs.provider over active tab and MRU, and falls back when absent', async () => {
      accountStore.clear()
      mockListAvailableProviders.mockResolvedValue(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
      mockOpenAgent.mockResolvedValue({ agent: create(AgentInfoSchema, { id: 'a-new' }) })
      localStorageSet(KEY_MRU_AGENT_PROVIDERS, [AgentProvider.CLAUDE_CODE])

      accountStore.applyLevel('w-1', create(AccountStoreLevelSchema, {
        status: AccountStoreStatus.READY,
        position: 1n,
        launchDefaults: create(LaunchDefaultsSchema, {
          newTabs: create(LaunchDefaultSchema, {
            provider: AgentProvider.CODEX,
            permission: DefaultPermission.SMART,
          }),
        }),
      }))

      await createRoot(async (dispose) => {
        try {
          const ctx = setup('ws-1')
          addAgent(ctx, 'tile-1', { id: 'active-agent', workerId: 'w-1', workingDir: '/repo', agentProvider: AgentProvider.CLAUDE_CODE })
          await flush()

          await ctx.ops.handleOpenAgent()
          expect(mockOpenAgent).toHaveBeenCalledWith('w-1', expect.objectContaining({
            launch: expect.objectContaining({ agentProvider: AgentProvider.CODEX }),
          }), expect.anything())

          // When default provider is not installed, falls back to active tab / MRU.
          ctx.selection.setActiveById(TabType.AGENT, 'active-agent')
          localStorageSet(KEY_MRU_AGENT_PROVIDERS, [AgentProvider.CLAUDE_CODE])
          accountStore.applyLevel('w-1', create(AccountStoreLevelSchema, {
            status: AccountStoreStatus.READY,
            position: 2n,
            launchDefaults: create(LaunchDefaultsSchema, {
              newTabs: create(LaunchDefaultSchema, {
                provider: AgentProvider.OPENCODE,
                permission: DefaultPermission.SMART,
              }),
            }),
          }))
          await ctx.ops.handleOpenAgent()
          expect(mockOpenAgent).toHaveBeenLastCalledWith('w-1', expect.objectContaining({
            launch: expect.objectContaining({ agentProvider: AgentProvider.CLAUDE_CODE }),
          }), expect.anything())
        }
        finally {
          accountStore.clear()
          dispose()
        }
      })
    })
  })
})
