/// <reference types="vitest/globals" />
import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GitRepoStatus } from '~/generated/proto/leapmux/v1/common_pb'
import type { HubUserId } from '~/lib/browserStorage'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentProvider, AgentStatus, AgentStatusChangeSchema, AvailableOptionGroupSchema, AvailableOptionSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { GitRepoStatusSchema, TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'
import { TerminalStatus, TerminalStatusChangeSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import { handleActivityChanged, handleAgentStatusChange } from '~/hooks/agentEvents'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { applyTerminalStatusChange, markTerminalExited } from '~/hooks/terminalEvents'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { setCRDTBridge, setTabWorkerId } from '~/lib/crdt'
import { getCachedSettingsLabel } from '~/lib/settingsLabelCache'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { isFileTab, isImageTab } from '~/stores/tab.types'
import { emitAddTab, emitRemoveTab } from '~/stores/tabOps'
import { settle } from '~/test-support/async'
import { installTestBridge, seedWorkspace, TEST_USER_ID } from '~/test-support/crdtBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { useTabHydrators } from './useTabHydrators'

const mockListAgents = vi.fn()
const mockListTerminals = vi.fn()
const mockGetTabPayload = vi.fn()
const mockGetGitInfo = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    getGitInfo: (...args: unknown[]) => mockGetGitInfo(...args),
  },
  workerAgent: {
    listAgents: (...a: unknown[]) => mockListAgents(...a),
  },
  workerTerminal: {
    listTerminals: (...a: unknown[]) => mockListTerminals(...a),
  },
  workerPrivate: {
    getTabPayload: (...a: unknown[]) => mockGetTabPayload(...a),
  },
}))

beforeEach(() => {
  mockListAgents.mockReset()
  mockListAgents.mockResolvedValue({ agents: [], verdicts: [] })
  mockListTerminals.mockReset()
  mockListTerminals.mockResolvedValue({ terminals: [], verdicts: [] })
  mockGetGitInfo.mockReset()
  mockGetGitInfo.mockResolvedValue({ isGitRepo: false, checkoutDiscovery: GitCheckoutDiscovery.NO_WORKTREE })
  mockGetTabPayload.mockReset()
  mockGetTabPayload.mockResolvedValue({
    payload: {
      workingDir: '/repo',
      kind: {
        case: 'file',
        value: { filePath: '/repo/nested/x.ts' },
      },
    },
  })
})

afterEach(() => setCRDTBridge(null))

const flush = () => new Promise<void>(queueMicrotask)

function agentInfo(id: string, over: Record<string, unknown> = {}) {
  return {
    id,
    workerId: 'w1',
    title: 'Agent Olivia',
    workingDir: '/repo',
    additionalDirs: [],
    scratchId: '',
    agentProvider: 1,
    status: AgentStatus.ACTIVE,
    agentSessionId: '',
    optionGroups: [],
    createdAt: '',
    startupError: '',
    startupMessage: '',
    gitStatus: undefined,
    activityState: AgentActivityState.IDLE,
    publishedActivityState: AgentActivityState.IDLE,
    activeBackgroundTasks: 0,
    ...over,
  }
}

function terminalInfo(id: string, over: Record<string, unknown> = {}) {
  return {
    terminalId: id,
    title: '',
    workingDir: '/repo',
    shellStartDir: '/repo',
    screen: new Uint8Array(),
    screenEndOffset: 0n,
    cols: 80,
    rows: 24,
    status: TerminalStatus.READY,
    gitBranch: '',
    gitOriginUrl: '',
    gitToplevel: '',
    gitIsWorktree: false,
    startupError: '',
    startupMessage: '',
    ...over,
  }
}

/**
 * A reply that the test settles by hand, so a live event can land while the
 * `ListAgents` call is pending.
 */
function heldReply() {
  let settle!: (reply: unknown) => void
  const promise = new Promise<unknown>((resolve) => {
    settle = resolve
  })
  return { promise, settle }
}

/**
 * A model group with one current choice, as the worker states it in a status event.
 * `currentValue` is the field that the tab mapper reads into `optionValues`.
 */
function modelGroup(current: string, choices: string[]): AvailableOptionGroup {
  return create(AvailableOptionGroupSchema, {
    id: 'model',
    label: 'Model',
    currentValue: current,
    options: choices.map(id => create(AvailableOptionSchema, { id, name: id })),
  })
}

/**
 * A live status event for `agentId`, applied through the production handler:
 * the same function that the WatchEvents stream feeds.
 */
function applyLiveStatus(
  s: Pick<ReturnType<typeof createTestTabStores>, 'view' | 'metadata' | 'selection'> & { repoGitStore: ReturnType<typeof createRepoGitStore> },
  agentId: string,
  event: { status: AgentStatus, gitStatus?: GitRepoStatus, optionGroups?: AvailableOptionGroup[] },
) {
  handleAgentStatusChange(
    agentId,
    create(AgentStatusChangeSchema, {
      agentProvider: AgentProvider.CLAUDE_CODE,
      status: event.status,
      ...(event.gitStatus !== undefined
        ? { gitStatus: event.gitStatus }
        : {}),
      ...(event.optionGroups !== undefined
        ? { optionGroups: event.optionGroups }
        : {}),
    }),
    'live',
    {
      agentSessionStore: createAgentSessionStore(),
      chatStore: createChatStore(),
      view: s.view,
      metadata: s.metadata,
      selection: s.selection,
      getActiveWorkspaceId: () => 'ws-test',
      controlStore: createControlStore(),
      repoGitStore: s.repoGitStore,
    },
    createLoadingSignal(),
    () => {},
  )
}

/**
 * A live terminal status event for `terminalId`, applied through the production
 * handler: the same function that the WatchEvents stream feeds. It reads the tab
 * as the stream does, at the moment the event arrives.
 */
function applyLiveTerminalStatus(
  s: Pick<ReturnType<typeof createTestTabStores>, 'view' | 'metadata'> & { repoGitStore: ReturnType<typeof createRepoGitStore> },
  terminalId: string,
  event: { status: TerminalStatus, startupError?: string, startupMessage?: string, gitStatus?: GitRepoStatus },
) {
  applyTerminalStatusChange(
    s.metadata,
    s.repoGitStore,
    s.view.getTerminalTab(terminalId),
    terminalId,
    create(TerminalStatusChangeSchema, { ...event }),
    // The hook's exit transition for a terminal tab. These tests hold no quake
    // terminal.
    exitedId => markTerminalExited(s.metadata, exitedId),
    'w1',
  )
}

/**
 * The single hydration path.
 *
 * Everything a tab needs beyond `tile_id` / `position` / `worker_id` comes from
 * the worker — titles, agent status, terminal dimensions, file paths — and the
 * hub strips all of it from the userevents stream because it lives behind E2EE.
 * A tab that arrived purely via the CRDT projection (opened by another browser,
 * another device, or the CLI) is a bare row until this fetches the rest.
 *
 * There used to be a second, per-workspace path alongside it. That one had no
 * in-flight dedupe and no backoff, so a worker still handshaking got re-asked on
 * every reactive tick until it closed the channel. This module already had both
 * guards, so it is now the only path — and it had no tests, which is how a
 * predicate that could never go false shipped in it.
 */
/** `setup`, plus one COMPANION terminal in the detached family. */
function setupWithCompanion(terminalId: string, workspaceId = 'ws-test') {
  return setup(workspaceId, () => [
    { id: terminalId, workerId: 'w1', workspaceId },
  ])
}

function setup(workspaceId = 'ws-test', detachedTerminals?: () => readonly { id: string, workerId: string, workspaceId: string }[]) {
  const harness = installTestBridge({ workspaceId })
  const stores = createTestTabStores(workspaceId, detachedTerminals)
  const repoGitStore = createRepoGitStore()
  const agentActivityStore = createAgentActivityStore()
  let seq = 0
  return {
    ...stores,
    repoGitStore,
    agentActivityStore,
    harness,
    mount: (
      onlineWorkerIds?: () => ReadonlySet<string>,
      settingsPendingAxes?: (agentId: string) => ReadonlySet<string>,
      hubUserId: () => HubUserId | undefined = () => 'usertest' as HubUserId,
    ) =>
      useTabHydrators({
        ...{ hubUserId },
        view: stores.view,
        metadata: stores.metadata,
        repoGitStore,
        agentActivityStore,
        // The optional hooks stay omitted when the harness passed none.
        ...(onlineWorkerIds !== undefined
          ? { onlineWorkerIds }
          : {}),
        ...(settingsPendingAxes !== undefined
          ? { settingsPendingAxes }
          : {}),
      }),
    add(type: TabType, id: string, workerId = 'w1', tileId = harness.rootTileId) {
      seq += 1
      emitAddTab({
        type,
        id,
        tileId,
        position: `p${seq}`,
        workerId,
      })
    },
  }
}

describe('useTabHydrators', () => {
  describe('agent', () => {
    it('fetches the agent record for a tab that arrived with no metadata', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockListAgents).toHaveBeenCalledTimes(1)
      expect(mockListAgents.mock.calls[0]?.[0]).toBe('w1')
      expect(mockListAgents.mock.calls[0]?.[1]).toEqual({
        tabIds: ['a1'],
      })
      d()
    })

    it('hydrates when the metadata account is composed around the mount\'s raw Hub user id', async () => {
      // The metadata store tracks the STORAGE account -- `hub/user` -- while
      // `UseTabHydratorsOpts.userId` is the raw Hub user id. `isCurrent`
      // compares the metadata account against it to decide the rows are still
      // this account's, so it must take the user id the account identifies: the two
      // values themselves never match, and no tab is ever hydrated.
      setStorageAccountForTests(TEST_USER_ID)
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        // The raw Hub user id the composed account above is built around, so
        // the mount's identity and the metadata account name one user.
        s.mount(undefined, undefined, () => TEST_USER_ID)
        return dispose
      })
      await flush()
      await flush()

      expect(mockListAgents).toHaveBeenCalledTimes(1)
      d()
    })

    it('hydrates Scratch and ordered roots across early status and clears stale roots on reconnect', async () => {
      const read = heldReply()
      mockListAgents.mockReturnValueOnce(read.promise).mockResolvedValue({
        agents: [
          agentInfo('multi-root'),
          agentInfo('scratch', { workingDir: '/scratch/retained', scratchId: 'scratch-key' }),
        ],
        verdicts: [],
      })
      const s = setup()
      const [online, setOnline] = createSignal(new Set(['w1']))
      const dispose = createRoot((dispose) => {
        s.add(TabType.AGENT, 'multi-root')
        s.add(TabType.AGENT, 'scratch')
        s.mount(online)
        return dispose
      })
      await flush()
      expect(mockListAgents).toHaveBeenCalledOnce()
      applyLiveStatus(s, 'multi-root', { status: AgentStatus.STARTING })
      const roots = ['/checkout/z', '/checkout/a']
      read.settle({
        agents: [
          agentInfo('multi-root', { additionalDirs: roots }),
          agentInfo('scratch', { workingDir: '/scratch/retained', scratchId: 'scratch-key' }),
        ],
        verdicts: [],
      })
      await settle()

      expect(s.view.getAgentTab('scratch')).toMatchObject({
        workingDir: '/scratch/retained',
        scratchId: 'scratch-key',
        additionalDirs: [],
      })
      expect(s.view.getAgentTab('multi-root')).toMatchObject({
        additionalDirs: roots,
        scratchId: '',
        title: 'Agent Olivia',
        agentStatus: AgentStatus.STARTING,
      })
      applyLiveStatus(s, 'multi-root', { status: AgentStatus.ACTIVE })
      expect(s.view.getAgentTab('multi-root')?.additionalDirs).toEqual(roots)

      setOnline(new Set<string>())
      await settle()
      setOnline(new Set(['w1']))
      await settle()
      expect(mockListAgents).toHaveBeenCalledTimes(2)
      expect(s.view.getAgentTab('multi-root')?.additionalDirs).toEqual([])
      expect(s.view.getAgentTab('scratch')?.scratchId).toBe('scratch-key')
      dispose()
    })

    // The hydration path of the activity state. It is the ONLY path that
    // reaches a tab watching in NOTIFY mode, which gets no catch-up replay at
    // all -- without it a background tab shows no spinner until its agent's
    // next transition.
    it('seeds the worker-derived busy state from the reply', async () => {
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1', {
            activityState: AgentActivityState.WORKING,
            publishedActivityState: AgentActivityState.WORKING,
          }),
          agentInfo('a2', {
            activityState: AgentActivityState.IDLE,
            publishedActivityState: AgentActivityState.IDLE,
          }),
        ],
        verdicts: [],
      })
      const s = setup()
      // a2 starts BUSY in the store. An unseen agent already reads idle, so
      // asserting `false` on a fresh store passes whether or not the reply is
      // ever applied -- and clearing a stale flag is exactly what this path owes
      // a tab whose agent stopped while the previous connection was down.
      s.agentActivityStore.apply('a2', AgentActivityState.WORKING)
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        s.add(TabType.AGENT, 'a2')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(s.agentActivityStore.isBusy('a1')).toBe(true)
      expect(s.agentActivityStore.isBusy('a2')).toBe(false)
      d()
    })

    // The DISPLAY reads what the Worker last broadcast, not what is exactly
    // true. The two differ for as long as a settle waits out its debounce
    // window, and seeding the exact value there drops the spinner early.
    // If the work then resumes, the Worker derives a state equal to what
    // it already published and broadcasts nothing, so the tab shows no
    // spinner for the rest of the turn. The exact value belongs to the close guard.
    it('seeds the published state, not the exact one', async () => {
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1', {
          // A settle is waiting: the derivation says idle, the client was told
          // working, and the client must keep holding working.
            activityState: AgentActivityState.IDLE,
            publishedActivityState: AgentActivityState.WORKING,
          }),
        ],
        verdicts: [],
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(s.agentActivityStore.isBusy('a1'), 'the spinner matches the live event stream').toBe(true)
      expect(
        s.agentActivityStore.apply('a1', AgentActivityState.IDLE),
        'and the settle the Worker still holds still rings when it lands',
      ).toBe(true)
      d()
    })

    // The reason this module exists at all: a tab in a workspace the user has
    // never opened is just as bare as one in the active workspace, and the
    // sidebar renders it either way.
    it('hydrates tabs in a workspace that is not the active one', async () => {
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('elsewhere'),
        ],
        verdicts: [],
      })
      const s = setup('ws-active')
      const d = createRoot((dispose) => {
        seedWorkspace(s.harness, 'ws-other', 'tile-other')
        emitAddTab({
          type: TabType.AGENT,
          id: 'elsewhere',
          tileId: 'tile-other',
          position: 'a',
          workerId: 'w1',
        })
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockListAgents).toHaveBeenCalledTimes(1)
      expect(s.view.getAgentTab('elsewhere')?.title).toBe('Agent Olivia')
      d()
    })

    it('batches same-worker agents into one call', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        s.add(TabType.AGENT, 'a2')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockListAgents).toHaveBeenCalledTimes(1)
      expect(mockListAgents.mock.calls[0]?.[1].tabIds.sort()).toEqual(['a1', 'a2'])
      d()
    })

    it('splits calls per worker', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1', 'w1')
        s.add(TabType.AGENT, 'a2', 'w2')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockListAgents.mock.calls.map(c => c[0]).sort()).toEqual(['w1', 'w2'])
      d()
    })

    // Once hydrated the predicate goes false, so a later unrelated tab change
    // must not re-ask. Without that the hydrator re-fetches forever.
    it('does not re-fetch a tab that already has its record', async () => {
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1'),
        ],
        verdicts: [],
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()
      expect(mockListAgents).toHaveBeenCalledTimes(1)

      s.metadata.patch('a1', {
        attentionEvent: { kind: 'completed', at: 1 },
      })
      await flush()
      await flush()

      expect(mockListAgents).toHaveBeenCalledTimes(1)
      d()
    })

    it('skips a tab with no worker to ask', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1', '')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockListAgents).not.toHaveBeenCalled()
      d()
    })
  })

  // The worker reads the status of an agent when it builds the reply, and the
  // reply then travels behind the events that the worker broadcast meanwhile. A
  // client that watches the agent applies those events first. The reply holds an
  // older answer than they do, so it must not move the status back: nothing sends
  // the status again, and a tab that a stale STARTING reply reached shows "Starting"
  // and holds the file tree back for as long as the page lives.
  describe('agent status that a live event set while the reply was pending', () => {
    async function mountWithHeldReply(tabIds: string[], reply: ReturnType<typeof heldReply>) {
      mockListAgents.mockReturnValue(reply.promise)
      const s = setup()
      const dispose = createRoot((d) => {
        for (const id of tabIds)
          s.add(TabType.AGENT, id)
        s.mount()
        return d
      })
      await flush()
      await flush()
      expect(mockListAgents, 'the call is pending').toHaveBeenCalledTimes(1)
      return { s, dispose }
    }

    it('keeps the ACTIVE status that a live event set over a STARTING reply', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['a1'], reply)

      applyLiveStatus(s, 'a1', { status: AgentStatus.ACTIVE })
      expect(s.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)

      reply.settle({
        agents: [
          agentInfo('a1', { status: AgentStatus.STARTING, startupMessage: 'Starting Claude Code…' }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      const tab = s.view.getAgentTab('a1')
      expect(tab?.agentStatus, 'the older reply must not move the tab back to STARTING').toBe(AgentStatus.ACTIVE)
      expect(tab?.startupMessage, 'the phase label of the older answer must not return').toBeFalsy()
      expect(s.metadata.get('a1')?.hydrated, 'the reply still answers for the tab').toBe(true)
      dispose()
    })

    it('still writes what the status event does not own', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['a1'], reply)

      applyLiveStatus(s, 'a1', { status: AgentStatus.ACTIVE })
      reply.settle({
        agents: [
          agentInfo('a1', { status: AgentStatus.STARTING, title: 'Agent Liz', workingDir: '/repo' }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      const tab = s.view.getAgentTab('a1')
      expect(tab?.title).toBe('Agent Liz')
      expect(tab?.workingDir).toBe('/repo')
      dispose()
    })

    it('keeps the INACTIVE status that a live event set over an ACTIVE reply', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['a1'], reply)

      applyLiveStatus(s, 'a1', { status: AgentStatus.INACTIVE })
      reply.settle({
        agents: [
          agentInfo('a1', { status: AgentStatus.ACTIVE }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
      dispose()
    })

    it('applies the reply status when the live event came before the call', async () => {
      // The worker read the status after that event, so the reply is the newer answer.
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1', { status: AgentStatus.INACTIVE }),
        ],
        verdicts: [],
      })
      const s = setup()
      const dispose = createRoot((d) => {
        s.add(TabType.AGENT, 'a1')
        applyLiveStatus(s, 'a1', { status: AgentStatus.ACTIVE })
        s.mount()
        return d
      })
      await flush()
      await flush()

      expect(s.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
      dispose()
    })

    it('applies the reply status when the live event carried no status', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['a1'], reply)

      // A git-only push has no status to take the reply's place.
      applyLiveStatus(s, 'a1', {
        status: AgentStatus.UNSPECIFIED,
        gitStatus: create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'main' }),
      })
      reply.settle({
        agents: [
          agentInfo('a1', { status: AgentStatus.ACTIVE }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
      dispose()
    })

    it('holds back only the tab that the live event reached', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['a1', 'a2'], reply)

      applyLiveStatus(s, 'a1', { status: AgentStatus.ACTIVE })
      reply.settle({
        agents: [
          agentInfo('a1', { status: AgentStatus.STARTING }),
          agentInfo('a2', { status: AgentStatus.STARTING }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
      expect(s.view.getAgentTab('a2')?.agentStatus, 'a tab with no live event takes its reply').toBe(AgentStatus.STARTING)
      dispose()
    })

    // The worker states the option catalog in the reply, and in each status event
    // that carries one: the ACTIVE event of a startup, and a refresh that has no
    // status. The live CLI report wins over the static fallback, so an event that
    // landed during the call holds a newer catalog than the reply. Nothing sends the
    // catalog again until the next settings change, and the model menu shows the
    // older choices until then.
    describe('a catalog that a live event wrote', () => {
      const FALLBACK = {
        id: 'model',
        label: 'Model',
        currentValue: 'sonnet',
        options: [
          { id: 'sonnet', label: 'sonnet' },
        ],
      }

      it('keeps the catalog of an ACTIVE event over the catalog of a STARTING reply', async () => {
        const reply = heldReply()
        const { s, dispose } = await mountWithHeldReply(['a1'], reply)

        applyLiveStatus(s, 'a1', {
          status: AgentStatus.ACTIVE,
          optionGroups: [
            modelGroup('opus', ['opus', 'sonnet']),
          ],
        })
        reply.settle({
          agents: [
            agentInfo('a1', {
              status: AgentStatus.STARTING,
              optionGroups: [FALLBACK],
            }),
          ],
          verdicts: [],
        })
        await flush()
        await flush()

        const tab = s.view.getAgentTab('a1')
        expect(tab?.optionGroups?.[0]?.options.map(option => option.id), 'the live choices').toEqual(['opus', 'sonnet'])
        expect(tab?.optionValues?.model, 'the live selection').toBe('opus')
        expect(tab?.agentStatus).toBe(AgentStatus.ACTIVE)
        dispose()
      })

      it('keeps the catalog of an event that has no status, and still takes the reply status', async () => {
        const reply = heldReply()
        const { s, dispose } = await mountWithHeldReply(['a1'], reply)

        // A settings refresh: no status, so it says nothing about the lifecycle.
        applyLiveStatus(s, 'a1', {
          status: AgentStatus.UNSPECIFIED,
          optionGroups: [
            modelGroup('opus', ['opus', 'sonnet']),
          ],
        })
        reply.settle({
          agents: [
            agentInfo('a1', {
              status: AgentStatus.ACTIVE,
              optionGroups: [FALLBACK],
            }),
          ],
          verdicts: [],
        })
        await flush()
        await flush()

        const tab = s.view.getAgentTab('a1')
        expect(tab?.optionGroups?.[0]?.options.map(option => option.id)).toEqual(['opus', 'sonnet'])
        expect(tab?.optionValues?.model).toBe('opus')
        expect(tab?.agentStatus, 'no status event came, so the reply status applies').toBe(AgentStatus.ACTIVE)
        dispose()
      })

      // A STARTING event carries no catalog, and the tab holds none yet. Only the
      // reply can supply one, so it must not be dropped.
      it('applies the reply catalog when the live event carried no catalog', async () => {
        const reply = heldReply()
        const { s, dispose } = await mountWithHeldReply(['a1'], reply)

        applyLiveStatus(s, 'a1', { status: AgentStatus.STARTING })
        reply.settle({
          agents: [
            agentInfo('a1', {
              status: AgentStatus.STARTING,
              optionGroups: [FALLBACK],
            }),
          ],
          verdicts: [],
        })
        await flush()
        await flush()

        const tab = s.view.getAgentTab('a1')
        expect(tab?.optionGroups?.[0]?.options.map(option => option.id)).toEqual(['sonnet'])
        expect(tab?.optionValues?.model).toBe('sonnet')
        dispose()
      })

      it('applies the reply catalog when no event came during the call', async () => {
        const reply = heldReply()
        const { s, dispose } = await mountWithHeldReply(['a1'], reply)

        reply.settle({
          agents: [
            agentInfo('a1', {
              optionGroups: [FALLBACK],
            }),
          ],
          verdicts: [],
        })
        await flush()
        await flush()

        expect(s.view.getAgentTab('a1')?.optionValues?.model).toBe('sonnet')
        dispose()
      })

      it('applies the reply catalog when the live event came before the call', async () => {
        // The worker read the catalog after that event, so the reply is the newer answer.
        mockListAgents.mockResolvedValue({
          agents: [
            agentInfo('a1', {
              optionGroups: [
                modelGroup('sonnet', ['opus', 'sonnet']),
              ],
            }),
          ],
          verdicts: [],
        })
        const s = setup()
        const dispose = createRoot((d) => {
          s.add(TabType.AGENT, 'a1')
          applyLiveStatus(s, 'a1', {
            status: AgentStatus.ACTIVE,
            optionGroups: [
              modelGroup('opus', ['opus']),
            ],
          })
          s.mount()
          return d
        })
        await flush()
        await flush()

        const tab = s.view.getAgentTab('a1')
        expect(tab?.optionGroups?.[0]?.options.map(option => option.id)).toEqual(['opus', 'sonnet'])
        expect(tab?.optionValues?.model).toBe('sonnet')
        dispose()
      })

      it('holds back only the tab that the live event reached', async () => {
        const reply = heldReply()
        const { s, dispose } = await mountWithHeldReply(['a1', 'a2'], reply)

        applyLiveStatus(s, 'a1', {
          status: AgentStatus.UNSPECIFIED,
          optionGroups: [
            modelGroup('opus', ['opus']),
          ],
        })
        reply.settle({
          agents: [
            agentInfo('a1', {
              optionGroups: [FALLBACK],
            }),
            agentInfo('a2', {
              optionGroups: [FALLBACK],
            }),
          ],
          verdicts: [],
        })
        await flush()
        await flush()

        expect(s.view.getAgentTab('a1')?.optionValues?.model).toBe('opus')
        expect(s.view.getAgentTab('a2')?.optionValues?.model, 'a tab with no live catalog takes its reply').toBe('sonnet')
        dispose()
      })

      it('still writes what the catalog event does not own', async () => {
        const reply = heldReply()
        const { s, dispose } = await mountWithHeldReply(['a1'], reply)

        applyLiveStatus(s, 'a1', {
          status: AgentStatus.UNSPECIFIED,
          optionGroups: [
            modelGroup('opus', ['opus']),
          ],
        })
        reply.settle({
          agents: [
            agentInfo('a1', {
              title: 'Agent Liz',
              workingDir: '/repo',
              optionGroups: [FALLBACK],
            }),
          ],
          verdicts: [],
        })
        await flush()
        await flush()

        const tab = s.view.getAgentTab('a1')
        expect(tab?.title).toBe('Agent Liz')
        expect(s.metadata.get('a1')?.hydrated, 'the reply still answers for the tab').toBe(true)
        dispose()
      })
    })

    it('holds back a re-ask reply that a live event overtook', async () => {
      const s = setup()
      const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set(['w1']))
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1', { status: AgentStatus.ACTIVE }),
        ],
        verdicts: [],
      })
      const dispose = createRoot((d) => {
        s.add(TabType.AGENT, 'a1')
        s.mount(() => online())
        return d
      })
      await flush()
      await flush()
      expect(s.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)

      // The link drops and returns, and the re-ask reply is held.
      const reply = heldReply()
      mockListAgents.mockReturnValue(reply.promise)
      setOnline(new Set<string>())
      await flush()
      setOnline(new Set(['w1']))
      await flush()
      await flush()

      // The worker restarts the agent and the stream reports each end of it.
      applyLiveStatus(s, 'a1', { status: AgentStatus.INACTIVE })
      reply.settle({
        agents: [
          agentInfo('a1', { status: AgentStatus.ACTIVE }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getAgentTab('a1')?.agentStatus).toBe(AgentStatus.INACTIVE)
      dispose()
    })
  })

  describe('terminal', () => {
    // The predicate is the `hydrated` flag, not `!title`. A shell that emits no
    // OSC title leaves `title` empty for its whole life, so a title-keyed check
    // never goes false and the hydrator re-asks the worker on every tick until
    // the channel closes.
    it('stops asking once the worker has answered, even with no title', async () => {
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1', { title: '' }),
        ],
        verdicts: [],
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()
      expect(mockListTerminals).toHaveBeenCalledTimes(1)
      expect(s.view.getTerminalTab('t1')?.title, 'the shell reported no title').toBeUndefined()

      // Any later change re-evaluates the candidate set. It must come up empty.
      s.metadata.patch('t1', {
        attentionEvent: { kind: 'activity', at: 1 },
      })
      await flush()
      await flush()

      expect(mockListTerminals).toHaveBeenCalledTimes(1)
      d()
    })

    it('writes the fetched terminal fields onto the tab', async () => {
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1', { title: 'zsh' }),
        ],
        verdicts: [],
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(s.view.getTerminalTab('t1')?.title).toBe('zsh')
      expect(s.view.getTerminalTab('t1')?.cols).toBe(80)
      d()
    })
  })

  // The worker replays a status only for a terminal in FULL mode, so a background
  // tab learns nothing of an outage from the watch stream. The connection hook
  // calls `reaskWorkerTerminals` when the worker is reachable again.
  describe('reaskWorkerTerminals', () => {
    it('asks again for every terminal of the worker, the hydrated ones included', async () => {
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.READY }),
          terminalInfo('q1', { status: TerminalStatus.READY }),
        ],
        verdicts: [],
      })
      const s = setupWithCompanion('q1')
      let hydrators!: ReturnType<typeof s.mount>
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        s.add(TabType.TERMINAL, 't-other', 'w2')
        s.add(TabType.AGENT, 'a1')
        s.metadata.patch('t1', { hydrated: true, terminalStatus: TerminalStatus.EXITED })
        s.metadata.patch('q1', { hydrated: true, terminalStatus: TerminalStatus.EXITED })
        s.metadata.patch('t-other', { hydrated: true, terminalStatus: TerminalStatus.EXITED })
        s.metadata.patch('a1', { hydrated: true })
        hydrators = s.mount()
        return dispose
      })
      await flush()
      await flush()
      expect(mockListTerminals, 'every terminal is hydrated, so nothing asks on its own').not.toHaveBeenCalled()

      hydrators.reaskWorkerTerminals('w1')
      await flush()
      await flush()

      expect(mockListTerminals).toHaveBeenCalledOnce()
      expect(mockListTerminals.mock.calls[0]?.[0]).toBe('w1')
      expect([...mockListTerminals.mock.calls[0]?.[1]?.tabIds].sort(), 'the quake terminal too, and no agent').toEqual(['q1', 't1'])
      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.READY)
      expect(s.view.getTerminalTab('t-other')?.status, 'another worker keeps its answer').toBe(TerminalStatus.EXITED)
      d()
    })

    it('asks once, so a second change of the tab asks nothing more', async () => {
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.EXITED }),
        ],
        verdicts: [],
      })
      const s = setup()
      let hydrators!: ReturnType<typeof s.mount>
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        s.metadata.patch('t1', { hydrated: true, terminalStatus: TerminalStatus.EXITED })
        hydrators = s.mount()
        return dispose
      })
      hydrators.reaskWorkerTerminals('w1')
      await flush()
      await flush()
      expect(mockListTerminals).toHaveBeenCalledOnce()

      s.metadata.patch('t1', {
        attentionEvent: { kind: 'activity', at: 1 },
      })
      await flush()
      await flush()

      expect(mockListTerminals, 'the answer clears the mark').toHaveBeenCalledOnce()
      d()
    })

    // A failed ask keeps the mark, so the batch retry asks again once the
    // worker answers.
    it('asks again after a failed re-ask', async () => {
      vi.useFakeTimers()
      try {
        mockListTerminals.mockRejectedValueOnce(new Error('worker unreachable'))
        mockListTerminals.mockResolvedValue({
          terminals: [
            terminalInfo('t1', { status: TerminalStatus.READY }),
          ],
          verdicts: [],
        })
        const s = setup()
        let hydrators!: ReturnType<typeof s.mount>
        const d = createRoot((dispose) => {
          s.add(TabType.TERMINAL, 't1')
          s.metadata.patch('t1', { hydrated: true, terminalStatus: TerminalStatus.EXITED })
          hydrators = s.mount()
          return dispose
        })
        hydrators.reaskWorkerTerminals('w1')
        await vi.advanceTimersByTimeAsync(0)
        expect(mockListTerminals).toHaveBeenCalledOnce()
        expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.EXITED)

        await vi.advanceTimersByTimeAsync(10_000)

        expect(mockListTerminals).toHaveBeenCalledTimes(2)
        expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.READY)
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })

    /** Mount a hydrated terminal with `meta`, and answer a re-ask of its worker with `reply`. */
    async function reask(meta: Record<string, unknown>, reply: Record<string, unknown>) {
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1', reply),
        ],
        verdicts: [],
      })
      const s = setup()
      let hydrators!: ReturnType<typeof s.mount>
      const dispose = createRoot((d) => {
        s.add(TabType.TERMINAL, 't1')
        s.metadata.patch('t1', { hydrated: true, ...meta })
        hydrators = s.mount()
        return d
      })
      hydrators.reaskWorkerTerminals('w1')
      await flush()
      await flush()
      expect(mockListTerminals).toHaveBeenCalledOnce()
      return { s, dispose }
    }

    // A mounted xterm never paints a second screen, so a reply that moved the
    // cursor forward made the replayed delta look already applied, and the
    // output never reached the view.
    it('keeps the cursor of a terminal when the reply ends ahead of it', async () => {
      const held = new Uint8Array([1, 2, 3, 4])
      const { s, dispose } = await reask(
        { terminalStatus: TerminalStatus.READY, screen: held, lastOffset: 4 },
        {
          screen: new Uint8Array([1, 2, 3, 4, 5, 6]),
          screenEndOffset: 6n,
        },
      )

      expect(s.metadata.get('t1')?.lastOffset).toBe(4)
      expect(s.view.getTerminalTab('t1')?.screen, 'the screen pairs with the cursor').toBe(held)
      dispose()
    })

    // Live output can land while the request is pending, and a cursor moved
    // backward replays bytes that the xterm already drew.
    it('keeps the cursor of a terminal when the reply ends behind it', async () => {
      const { s, dispose } = await reask(
        { terminalStatus: TerminalStatus.READY, lastOffset: 9000 },
        {
          screen: new Uint8Array([1, 2]),
          screenEndOffset: 2n,
        },
      )

      expect(s.metadata.get('t1')?.lastOffset).toBe(9000)
      expect(s.view.getTerminalTab('t1')?.screen, 'a screen with no cursor of its own stays out').toBeUndefined()
      dispose()
    })

    it('keeps a cursor of zero', async () => {
      const { s, dispose } = await reask(
        { terminalStatus: TerminalStatus.READY, lastOffset: 0 },
        {
          screen: new Uint8Array([1, 2]),
          screenEndOffset: 2n,
        },
      )

      expect(s.metadata.get('t1')?.lastOffset).toBe(0)
      dispose()
    })

    // A later restart sends the size that this tab holds, so a size from before
    // the outage would start the new shell at the old size.
    it('keeps the size that the client measured for an exited terminal', async () => {
      const { s, dispose } = await reask(
        { terminalStatus: TerminalStatus.EXITED, cols: 132, rows: 40 },
        { status: TerminalStatus.EXITED, cols: 80, rows: 24 },
      )

      expect(s.view.getTerminalTab('t1')).toMatchObject({ cols: 132, rows: 40 })
      dispose()
    })

    it('still heals the status of a terminal that holds a cursor and a size', async () => {
      const { s, dispose } = await reask(
        {
          terminalStatus: TerminalStatus.EXITED,
          lastOffset: 4,
          cols: 132,
          rows: 40,
        },
        {
          status: TerminalStatus.READY,
          title: 'zsh',
          screen: new Uint8Array([1]),
          screenEndOffset: 1n,
        },
      )

      const tab = s.view.getTerminalTab('t1')
      expect(tab?.status).toBe(TerminalStatus.READY)
      expect(tab?.title, 'the worker owns the title').toBe('zsh')
      expect(s.metadata.get('t1')?.lastOffset).toBe(4)
      dispose()
    })

    it('fills a cursor, a screen and a size that the client does not hold', async () => {
      const screen = new Uint8Array([104, 105])
      const { s, dispose } = await reask(
        { terminalStatus: TerminalStatus.READY },
        {
          screen,
          screenEndOffset: 2n,
          cols: 100,
          rows: 30,
        },
      )

      expect(s.metadata.get('t1')?.lastOffset).toBe(2)
      expect(s.view.getTerminalTab('t1')).toMatchObject({ screen, cols: 100, rows: 30 })
      dispose()
    })

    it('asks nothing for an empty worker id or a worker with no terminal', async () => {
      const s = setup()
      let hydrators!: ReturnType<typeof s.mount>
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        s.metadata.patch('t1', { hydrated: true, terminalStatus: TerminalStatus.EXITED })
        hydrators = s.mount()
        return dispose
      })
      hydrators.reaskWorkerTerminals('')
      hydrators.reaskWorkerTerminals('w-without-terminals')
      await flush()
      await flush()

      expect(mockListTerminals).not.toHaveBeenCalled()
      d()
    })
  })

  // The worker reads the state of a terminal when it builds the reply, and the
  // reply then travels behind the events that the worker broadcast meanwhile. A
  // client that watches the terminal applies those events first. A reply that
  // holds an older answer must not move the status back: nothing sends the
  // status again, and a tab that a stale STARTING reply reached drops every
  // keystroke, because `handleTerminalInput` sends input to a READY tab only.
  describe('terminal status that a live event set while the reply was pending', () => {
    async function mountWithHeldReply(tabIds: string[], reply: ReturnType<typeof heldReply>, prepare?: (s: ReturnType<typeof setup>) => void) {
      mockListTerminals.mockReturnValue(reply.promise)
      const s = setup()
      const dispose = createRoot((d) => {
        for (const id of tabIds)
          s.add(TabType.TERMINAL, id)
        prepare?.(s)
        s.mount()
        return d
      })
      await flush()
      await flush()
      expect(mockListTerminals, 'the call is pending').toHaveBeenCalledTimes(1)
      return { s, dispose }
    }

    /** Mount a hydrated terminal, and hold the reply of the re-ask after its worker came back. */
    async function mountWithReaskHeld(tabId: string, reply: ReturnType<typeof heldReply>, status: TerminalStatus) {
      mockListTerminals.mockReturnValue(reply.promise)
      const s = setup()
      let hydrators!: ReturnType<typeof s.mount>
      const dispose = createRoot((d) => {
        s.add(TabType.TERMINAL, tabId)
        s.metadata.patch(tabId, { hydrated: true, terminalStatus: status })
        hydrators = s.mount()
        return d
      })
      await flush()
      await flush()
      expect(mockListTerminals, 'a hydrated tab asks for nothing on its own').not.toHaveBeenCalled()

      hydrators.reaskWorkerTerminals('w1')
      await flush()
      await flush()
      expect(mockListTerminals, 'the call is pending').toHaveBeenCalledTimes(1)
      return { s, dispose }
    }

    it('keeps the READY status that a live event set over a STARTING reply', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1'], reply)

      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.READY })
      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.READY)

      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      const tab = s.view.getTerminalTab('t1')
      expect(tab?.status, 'the older reply must not move the tab back to STARTING').toBe(TerminalStatus.READY)
      expect(tab?.startupMessage, 'the phase label of the older answer must not return').toBeFalsy()
      expect(s.metadata.get('t1')?.hydrated, 'the reply still answers for the tab').toBe(true)
      dispose()
    })

    it('still writes what the status event does not own', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1'], reply)

      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.READY })
      reply.settle({
        terminals: [
          terminalInfo('t1', {
            status: TerminalStatus.STARTING,
            title: 'zsh',
            cols: 132,
            rows: 40,
            screen: new Uint8Array([104, 105]),
            screenEndOffset: 2n,
          }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      const tab = s.view.getTerminalTab('t1')
      expect(tab?.title).toBe('zsh')
      expect(tab?.cols).toBe(132)
      expect(tab?.rows).toBe(40)
      expect(tab?.screen).toEqual(new Uint8Array([104, 105]))
      expect(s.metadata.get('t1')?.lastOffset).toBe(2)
      dispose()
    })

    // The first reply follows one rule with every later one: the xterm can apply
    // live output and measure its size before the reply lands.
    it('keeps a cursor and a size that the client wrote while the first reply was pending', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1'], reply)

      s.metadata.patch('t1', { lastOffset: 700, cols: 132, rows: 40 })
      reply.settle({
        terminals: [
          terminalInfo('t1', {
            title: 'zsh',
            cols: 80,
            rows: 24,
            screen: new Uint8Array([104, 105]),
            screenEndOffset: 2n,
          }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      const tab = s.view.getTerminalTab('t1')
      expect(s.metadata.get('t1')?.lastOffset).toBe(700)
      expect(tab?.screen).toBeUndefined()
      expect(tab).toMatchObject({ cols: 132, rows: 40, title: 'zsh' })
      expect(s.metadata.get('t1')?.hydrated).toBe(true)
      dispose()
    })

    it('keeps the STARTUP_FAILED status and its error over a STARTING reply', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1'], reply)

      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.STARTUP_FAILED, startupError: 'no such shell' })
      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      const tab = s.view.getTerminalTab('t1')
      expect(tab?.status).toBe(TerminalStatus.STARTUP_FAILED)
      expect(tab?.startupError).toBe('no such shell')
      expect(tab?.startupMessage).toBeFalsy()
      dispose()
    })

    it('keeps the EXITED status that the close of the shell set over a READY reply', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1'], reply)

      markTerminalExited(s.metadata, 't1')
      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.READY }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.EXITED)
      dispose()
    })

    it('keeps the newer phase label that a live event set', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1'], reply, (st) => {
        st.metadata.patch('t1', { terminalStatus: TerminalStatus.STARTING, startupMessage: 'Creating worktree…' })
      })

      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })
      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.STARTING, startupMessage: 'Creating worktree…' }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getTerminalTab('t1')?.startupMessage).toBe('Starting zsh…')
      dispose()
    })

    // The worker read the exit, and the restart reached the tab first. The reply
    // holds the older answer, and nothing sends the status again, so a reply that
    // won here would show a dead shell over one that runs.
    it('keeps the READY of a restart over an older EXITED reply', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithReaskHeld('t1', reply, TerminalStatus.EXITED)

      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })
      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.READY })
      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.EXITED }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.READY)
      dispose()
    })

    // The other way that a READY can land beside an EXITED reply: the READY is the
    // older one. The status queue of the worker sends `closed` behind it, so the
    // tab reaches EXITED without the reply.
    it('reaches EXITED through the close that follows a READY older than the reply', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1'], reply)

      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.READY })
      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.EXITED }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()
      markTerminalExited(s.metadata, 't1')

      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.EXITED)
      dispose()
    })

    it('applies the reply status when the live event came before the call', async () => {
      // The worker read the state after that event, so the reply is the newer answer.
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.STARTUP_FAILED, startupError: 'no such shell' }),
        ],
        verdicts: [],
      })
      const s = setup()
      const dispose = createRoot((d) => {
        s.add(TabType.TERMINAL, 't1')
        applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.READY })
        s.mount()
        return d
      })
      await flush()
      await flush()

      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.STARTUP_FAILED)
      dispose()
    })

    it('holds back only the tab that the live event reached', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithHeldReply(['t1', 't2'], reply)

      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.READY })
      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.STARTING }),
          terminalInfo('t2', { status: TerminalStatus.STARTING }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.READY)
      expect(s.view.getTerminalTab('t2')?.status, 'a tab with no live event takes its reply').toBe(TerminalStatus.STARTING)
      dispose()
    })

    it('holds back a re-ask reply that a live event overtook', async () => {
      const reply = heldReply()
      const { s, dispose } = await mountWithReaskHeld('t1', reply, TerminalStatus.EXITED)

      // The restart of the shell reaches the tab while the reply is pending.
      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' })
      expect(s.view.getTerminalTab('t1')?.status, 'a STARTING event moves an EXITED tab').toBe(TerminalStatus.STARTING)
      applyLiveTerminalStatus(s, 't1', { status: TerminalStatus.READY })
      reply.settle({
        terminals: [
          terminalInfo('t1', { status: TerminalStatus.STARTING, startupMessage: 'Starting zsh…' }),
        ],
        verdicts: [],
      })
      await flush()
      await flush()

      expect(s.view.getTerminalTab('t1')?.status).toBe(TerminalStatus.READY)
      dispose()
    })
  })

  describe('file', () => {
    it('fetches the path and working dir for a file tab that has none', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.FILE, 'f1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockGetTabPayload).toHaveBeenCalledTimes(1)
      const f1 = s.view.getById(TabType.FILE, 'f1')
      expect(f1 && isFileTab(f1) && f1.filePath).toBe('/repo/nested/x.ts')
      // The working dir comes back with the path because it is what puts the
      // tab in a branch group: a hydrated tab without one matches git status
      // by the file's own path instead, which is a different repo whenever the
      // file was opened from another checkout.
      expect(f1?.workingDir).toBe('/repo')
      d()
    })

    it('hydrates the working checkout from a file supplied by the private event stream', async () => {
      const s = setup()
      mockGetGitInfo.mockResolvedValue({
        isGitRepo: true,
        checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
        repoRoot: '/main',
        checkoutRoot: '/linked',
      })
      const dispose = createRoot((dispose) => {
        s.add(TabType.FILE, 'f1')
        s.metadata.patch('f1', { hydrated: true, workingDir: '/linked/src', filePath: '/different-repo/file.ts' })
        s.mount()
        return dispose
      })

      await settle()

      expect(mockGetTabPayload).not.toHaveBeenCalled()
      expect(mockGetGitInfo).toHaveBeenCalledExactlyOnceWith('w1', { path: '/linked/src' })
      expect(s.view.getFileTab('f1')).toMatchObject({
        workingDir: '/linked/src',
        filePath: '/different-repo/file.ts',
        gitToplevel: '/linked',
      })
      dispose()
    })

    it('fetches the message reference for an image tab, so it can resolve at all', async () => {
      // Without the payload an IMAGE tab knows no agent, no seq and no index,
      // so it can show nothing whatsoever -- it needs this at least as much as
      // a FILE tab does.
      mockGetTabPayload.mockResolvedValueOnce({
        payload: {
          workingDir: '/repo',
          kind: {
            case: 'image',
            value: {
              agentId: 'a1',
              seq: 42n,
              imageIndex: 1,
              title: 'Read',
            },
          },
        },
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.IMAGE, 'i1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockGetTabPayload).toHaveBeenCalledTimes(1)
      const i1 = s.view.getById(TabType.IMAGE, 'i1')
      expect(i1 && isImageTab(i1) && i1.imageAgentId).toBe('a1')
      expect(i1 && isImageTab(i1) && i1.imageSeq).toBe(42n)
      expect(i1 && isImageTab(i1) && i1.imageIndex).toBe(1)
      expect(i1?.title).toBe('Read')
      expect(i1?.workingDir).toBeUndefined()
      d()
    })

    // A Browser tab is payload-backed too: without the payload its pane knows
    // no URL, no owner and no binding, so the label and the banner stay blank.
    it('fetches the URL and the two roles for a browser tab', async () => {
      mockGetTabPayload.mockResolvedValueOnce({
        payload: {
          workingDir: '/repo',
          kind: {
            case: 'browser',
            value: {
              url: 'http://localhost:5173/settings',
              ownerTabId: 'agent-1',
              boundAgentId: '',
              networkWorkerId: '',
              profile: '',
            },
          },
        },
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.BROWSER, 'b1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockGetTabPayload).toHaveBeenCalledTimes(1)
      expect(mockGetTabPayload.mock.calls[0]?.[0]).toBe('w1')
      expect(s.view.getBrowserTab('b1')).toMatchObject({
        url: 'http://localhost:5173/settings',
        ownerTabId: 'agent-1',
        boundAgentId: '',
        workingDir: '/repo',
      })
      expect(s.metadata.get('b1')?.hydrated).toBe(true)
      d()
    })

    it('hydrates the working checkout for a browser tab in a Git repository', async () => {
      mockGetTabPayload.mockResolvedValueOnce({
        payload: {
          workingDir: '/linked/app',
          kind: {
            case: 'browser',
            value: {
              url: 'http://localhost:5173',
              ownerTabId: '',
              boundAgentId: '',
              networkWorkerId: 'w1',
              profile: '',
            },
          },
        },
      })
      mockGetGitInfo.mockResolvedValue({
        isGitRepo: true,
        checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
        repoRoot: '/main',
        checkoutRoot: '/linked',
      })
      const s = setup()
      const dispose = createRoot((dispose) => {
        s.add(TabType.BROWSER, 'b1')
        s.mount()
        return dispose
      })

      await settle()

      expect(mockGetGitInfo).toHaveBeenCalledExactlyOnceWith('w1', { path: '/linked/app' })
      expect(s.view.getBrowserTab('b1')).toMatchObject({
        workingDir: '/linked/app',
        gitToplevel: '/linked',
      })
      dispose()
    })

    /**
     * A tab the private-event stream already answered for is not fetched at
     * all. `TabPayloadRegistered` carries the same `(file_path, working_dir)`
     * this RPC returns, so the stream marks the tab `hydrated` and the
     * predicate goes false.
     *
     * That flag is deliberately the ONLY record of "the worker has answered".
     * A companion path cache used to hold it, and being keyed by tab id but
     * swept on a different schedule than the metadata row, it could outlive the
     * row -- leaving the hydrator permanently convinced it had already asked
     * about a tab whose path had been discarded.
     */
    it('skips a tab the private-event stream already answered for', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.FILE, 'f1')
        // What `onTabPayloadRegistered` writes.
        s.metadata.patch('f1', { filePath: '/repo/nested/x.ts', workingDir: '/repo', hydrated: true })
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockGetTabPayload).not.toHaveBeenCalled()
      d()
    })

    it('does not re-fetch once the path is known', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.FILE, 'f1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()
      expect(mockGetTabPayload).toHaveBeenCalledTimes(1)

      s.metadata.patch('f1', {
        attentionEvent: { kind: 'activity', at: 1 },
      })
      await flush()
      await flush()

      expect(mockGetTabPayload).toHaveBeenCalledTimes(1)
      d()
    })
  })

  // A failure must not spin. The per-worker backoff owns the retry; the
  // in-flight set stops a second request going out while one is outstanding.
  it('does not pile on requests while one is in flight', async () => {
    let resolveIt: (v: unknown) => void = () => {}
    mockListAgents.mockReturnValue(new Promise((r) => {
      resolveIt = r
    }))
    const s = setup()
    const d = createRoot((dispose) => {
      s.add(TabType.AGENT, 'a1')
      s.mount()
      return dispose
    })
    await flush()

    // A second tab on the same worker arrives mid-flight.
    s.add(TabType.AGENT, 'a2')
    await flush()
    await flush()

    // a1 is in flight, so only a2 may go out — never a1 again. Assert the
    // second batch POSITIVELY: `slice(1)` is empty when no second call was
    // made, so a regression that drops the mid-flight tab entirely would
    // satisfy a "not.toContain" loop by never running its body.
    expect(mockListAgents.mock.calls.length, 'a2 must have gone out').toBe(2)
    expect(mockListAgents.mock.calls[1]?.[1].tabIds).toEqual(['a2'])

    resolveIt({ agents: [], verdicts: [] })
    d()
  })

  /**
   * "Hydrated" is a flag with exactly one writer, not a sniffed payload field.
   *
   * Both earlier predicates were forgeable. `!title` never went false for a
   * shell that emits no OSC title; `cols === undefined` goes false the moment
   * `handleTerminalResize` patches dimensions locally — within a frame of
   * mount — which retires the tab from the candidate set before the worker has
   * answered, permanently, because the candidate-set hash then stops changing.
   */
  describe('hydration is tracked explicitly', () => {
    it('does not re-fetch a tab the worker has already answered for', async () => {
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1'),
        ],
        verdicts: [],
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        s.mount()
        return dispose
      })
      await flush()
      await flush()
      expect(mockListTerminals).toHaveBeenCalledTimes(1)
      expect(s.metadata.get('t1')?.hydrated).toBe(true)

      // Another tab appears, changing the candidate set and re-running the
      // dispatch effect. The hydrated tab must not be re-requested.
      s.add(TabType.TERMINAL, 't2')
      await flush()
      await flush()

      for (const call of mockListTerminals.mock.calls.slice(1))
        expect(call[1].tabIds).not.toContain('t1')
      d()
    })

    // The local open paths hold the worker's own OpenAgent/OpenTerminal
    // response, so they record the hydration themselves. Without that a tab
    // this client just opened is re-asked immediately, and the reply is applied
    // with none of the live handlers' guards.
    it('does not re-ask for a tab the local open path already recorded', async () => {
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        // What `useAgentOperations` writes on an OpenAgent response.
        s.metadata.patch('a1', { agentStatus: AgentStatus.INACTIVE, hydrated: true })
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockListAgents, 'the open response already answered').not.toHaveBeenCalled()
      d()
    })

    // The regression: a local resize writes `cols`, so a `cols`-keyed predicate
    // would drop this tab and it would never receive its title or status.
    it('still hydrates a terminal whose dimensions were set locally first', async () => {
      mockListTerminals.mockResolvedValue({
        terminals: [
          terminalInfo('t1', { title: 'zsh' }),
        ],
        verdicts: [],
      })
      const s = setup()
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        // xterm's fit observer fires on mount, before any worker reply.
        s.metadata.patch('t1', { cols: 120, rows: 40 })
        s.mount()
        return dispose
      })
      await flush()
      await flush()

      expect(mockListTerminals).toHaveBeenCalledTimes(1)
      expect(s.metadata.get('t1')?.title, 'the worker reply still lands').toBe('zsh')
      d()
    })

    // A batch RPC can succeed while omitting tabs: the reply reflects the
    // channel's accessible set at REQUEST time, which the hub grows
    // asynchronously. Treating a fulfilled promise as "all hydrated" cleared
    // the backoff and stranded those tabs.
    it('retries a tab the worker omitted from an otherwise successful reply', async () => {
      vi.useFakeTimers()
      try {
        // t1 answered for, t2 silently missing.
        mockListTerminals.mockResolvedValue({
          terminals: [
            terminalInfo('t1'),
          ],
          verdicts: [],
        })
        const s = setup()
        const d = createRoot((dispose) => {
          s.add(TabType.TERMINAL, 't1')
          s.add(TabType.TERMINAL, 't2')
          s.mount()
          return dispose
        })
        await vi.advanceTimersByTimeAsync(0)
        expect(mockListTerminals).toHaveBeenCalledTimes(1)
        expect(s.metadata.get('t1')?.hydrated).toBe(true)
        expect(s.metadata.get('t2')?.hydrated, 'omitted tab is not marked').toBeUndefined()

        // The backoff must still be armed for the omitted tab.
        await vi.advanceTimersByTimeAsync(1000)
        const retried = mockListTerminals.mock.calls.slice(1)
        expect(retried.length, 'a retry went out').toBeGreaterThan(0)
        expect(retried[0]?.[1].tabIds).toEqual(['t2'])
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })
  })
  /**
   * A reply that omits a tab used to be ambiguous, so the client had to assume
   * transient and retry forever -- one 10s timer per unanswerable tab, for the
   * life of the page. The worker now says WHY, and only "not accessible yet"
   * (the hub grows a channel's accessible set asynchronously) is worth asking
   * about again.
   */
  describe('per-tab hydration verdicts', () => {
    it('stops retrying a tab the worker has no record for', async () => {
      vi.useFakeTimers()
      try {
        mockListTerminals.mockResolvedValue({
          terminals: [
            terminalInfo('t1'),
          ],
          verdicts: [
            { tabId: 't1', status: TabHydrationStatus.FOUND },
            { tabId: 't2', status: TabHydrationStatus.ABSENT },
          ],
        })
        const s = setup()
        const d = createRoot((dispose) => {
          s.add(TabType.TERMINAL, 't1')
          s.add(TabType.TERMINAL, 't2')
          s.mount()
          return dispose
        })
        await vi.advanceTimersByTimeAsync(0)
        expect(mockListTerminals).toHaveBeenCalledTimes(1)

        // Well past the 10s ceiling: nothing more goes out.
        await vi.advanceTimersByTimeAsync(60_000)
        expect(mockListTerminals, 'ABSENT is permanent -- no retry').toHaveBeenCalledTimes(1)
        expect(s.metadata.get('t2')?.hydrated, 'and it is not marked hydrated').toBeUndefined()
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })

    /**
     * The attempt cap is per EPISODE, not per page.
     *
     * `maxAttempts` stops a permanently-unreachable worker holding a timer
     * forever, and the reset that ends an episode used to live only inside the
     * retry callback — which `schedule` stops arming the moment the budget is
     * spent, so it could never run. A worker that was down long enough to
     * exhaust its budget was then stranded: opening another tab on it fired one
     * more request, and when that failed nothing re-armed. Every tab on that
     * worker showed "Agent not found." for the life of the page, with no
     * spinner and no toast (`isExhausted` has no production consumer).
     */
    /**
     * A worker coming back is the other way an episode ends.
     *
     * Nothing about a reconnect touches the candidate set -- the same tabs are
     * still waiting on the same worker -- so the membership-gated effect cannot
     * see it. Without a liveness signal the tabs stay bare until the user
     * happens to open another one on that worker, which is not a thing a user
     * would think to do.
     */
    it('re-arms an exhausted worker when it comes back online', async () => {
      vi.useFakeTimers()
      try {
        mockListTerminals.mockRejectedValue(new Error('worker unreachable'))
        const s = setup()
        const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set())
        const d = createRoot((dispose) => {
          s.add(TabType.TERMINAL, 't1')
          s.mount(() => online())
          return dispose
        })
        await vi.advanceTimersByTimeAsync(120_000)
        const exhausted = mockListTerminals.mock.calls.length
        await vi.advanceTimersByTimeAsync(120_000)
        expect(mockListTerminals, 'the budget really is spent').toHaveBeenCalledTimes(exhausted)

        // The hub reports it back. The tab set has not changed.
        mockListTerminals.mockResolvedValue({
          terminals: [
            terminalInfo('t1', { title: 'zsh' }),
          ],
          verdicts: [],
        })
        setOnline(new Set(['w1']))
        await vi.advanceTimersByTimeAsync(0)

        expect(mockListTerminals.mock.calls.length, 'coming back is worth one more ask')
          .toBeGreaterThan(exhausted)
        expect(s.view.getTerminalTab('t1')?.title, 'and the tab finally hydrates').toBe('zsh')
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })

    it('resets exhausted per-tab hydrator budgets on worker reconnect so subsequent retries still fire', async () => {
      vi.useFakeTimers()
      try {
        mockGetTabPayload.mockRejectedValue(new Error('worker unreachable'))
        const s = setup()
        const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set())
        const d = createRoot((dispose) => {
          s.add(TabType.BROWSER, 'b1')
          s.mount(() => online())
          return dispose
        })
        await vi.advanceTimersByTimeAsync(120_000)
        const exhausted = mockGetTabPayload.mock.calls.length
        await vi.advanceTimersByTimeAsync(120_000)
        expect(mockGetTabPayload, 'the per-tab budget really is spent').toHaveBeenCalledTimes(exhausted)

        // Worker reconnects: first ask fails transiently, second ask succeeds.
        // Without resetting `hydrationKey(tab)`, the exhausted budget suppresses
        // the second ask and the tab stays unhydrated forever.
        mockGetTabPayload
          .mockRejectedValueOnce(new Error('still booting'))
          .mockResolvedValueOnce({
            payload: {
              workingDir: '/repo',
              kind: {
                case: 'browser',
                value: {
                  url: 'http://localhost:5173/',
                  ownerTabId: '',
                  boundAgentId: '',
                  networkWorkerId: '',
                  profile: '',
                },
              },
            },
          })
        setOnline(new Set(['w1']))
        await vi.advanceTimersByTimeAsync(2_000)

        expect(mockGetTabPayload.mock.calls.length).toBeGreaterThanOrEqual(exhausted + 2)
        expect(s.metadata.get('b1')?.hydrated).toBe(true)
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })

    // A worker that was online through every worker-list read has nothing to
    // retry; only the OFF -> ON edge does.
    it('does not re-dispatch for a worker that was already online', async () => {
      const s = setup()
      const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set(['w1']))
      const d = createRoot((dispose) => {
        s.add(TabType.TERMINAL, 't1')
        s.mount(() => online())
        return dispose
      })
      await flush()
      await flush()
      const initial = mockListTerminals.mock.calls.length

      // A fresh Set with the same membership, as `listWorkers` produces.
      setOnline(new Set(['w1']))
      await flush()
      await flush()

      expect(mockListTerminals).toHaveBeenCalledTimes(initial)
      d()
    })

    /**
     * An agent tab has no re-arm of its own. Without this one, its title, status
     * and option catalogs freeze at whatever was true before the link dropped,
     * for the life of the page.
     */
    it('re-asks for an already hydrated agent when its worker comes back', async () => {
      const s = setup()
      const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set(['w1']))
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1', { title: 'Before' }),
        ],
        verdicts: [],
      })
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        s.mount(() => online())
        return dispose
      })
      await flush()
      await flush()
      expect(s.view.getAgentTab('a1')?.title).toBe('Before')
      const hydrated = mockListAgents.mock.calls.length

      // The link drops and returns. The tab set never changed, and the tab is
      // still `hydrated`.
      setOnline(new Set<string>())
      await flush()
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1', { title: 'After' }),
        ],
        verdicts: [],
      })
      setOnline(new Set(['w1']))
      await flush()
      await flush()

      expect(mockListAgents.mock.calls.length, 'coming back is worth one more ask')
        .toBeGreaterThan(hydrated)
      expect(s.view.getAgentTab('a1')?.title, 'the tab catches up on what it missed').toBe('After')
      d()
    })

    /**
     * The re-ask is what makes this reachable: the batch can now run for a tab
     * that has an in-flight settings edit. The live status handler already
     * routes every catalog through `resolveSettingsTabFields`, and this batch
     * must too, or the worker's older answer lands over what the user just
     * chose.
     */
    it('keeps an in-flight settings edit when a re-ask reply lands', async () => {
      const s = setup()
      const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set(['w1']))
      // `currentValue` is the field the mapper reads. With any other name the
      // reply carries no `optionValues` at all, and the test cannot fail.
      const groups = [
        {
          id: 'model',
          label: 'Model',
          currentValue: 'sonnet',
          options: [
            { id: 'sonnet', label: 'Sonnet' },
            { id: 'opus', label: 'Opus' },
          ],
        },
      ]
      mockListAgents.mockResolvedValue({
        agents: [
          agentInfo('a1', { optionGroups: groups }),
        ],
        verdicts: [],
      })
      const d = createRoot((dispose) => {
        s.add(TabType.AGENT, 'a1')
        // The user is changing the model right now.
        s.mount(() => online(), () => new Set(['model']))
        return dispose
      })
      await flush()
      await flush()

      // The optimistic edit the user made while the reply was on its way.
      s.metadata.patch('a1', {
        optionValues: { model: 'opus' },
      })
      setOnline(new Set<string>())
      await flush()
      setOnline(new Set(['w1']))
      await flush()
      await flush()

      expect(
        s.view.getAgentTab('a1')?.optionValues?.model,
        'the worker\'s older answer must not land over the pending axis',
      ).toBe('opus')
      d()
    })

    it('restores the attempt budget when a worker gets another tab', async () => {
      vi.useFakeTimers()
      try {
        mockListTerminals.mockRejectedValue(new Error('worker unreachable'))
        const s = setup()
        const d = createRoot((dispose) => {
          s.add(TabType.TERMINAL, 't1')
          s.mount()
          return dispose
        })
        // Burn the whole budget: 500+1000+2000+4000+8000+10000x3 ≈ 45.5s.
        await vi.advanceTimersByTimeAsync(120_000)
        // One dispatch from the candidate-set effect, then `maxAttempts` retries.
        const exhausted = mockListTerminals.mock.calls.length
        expect(exhausted, 'the cap really is a cap').toBeLessThanOrEqual(9)

        await vi.advanceTimersByTimeAsync(120_000)
        expect(mockListTerminals, 'and nothing re-arms on its own').toHaveBeenCalledTimes(exhausted)

        // The worker's candidate set changes — a peer or the CLI opened one
        // more tab on it. That is new information, so the episode restarts.
        s.add(TabType.TERMINAL, 't2')
        await vi.advanceTimersByTimeAsync(0)
        expect(mockListTerminals, 'the change dispatches immediately').toHaveBeenCalledTimes(exhausted + 1)

        // The point of the reset: the retry after that dispatch must re-arm.
        await vi.advanceTimersByTimeAsync(120_000)
        expect(
          mockListTerminals.mock.calls.length,
          'a restored budget keeps asking, so a worker that comes back is picked up',
        ).toBeGreaterThan(exhausted + 1)
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })

    it('keeps retrying a tab the worker answered for with no verdict', async () => {
      vi.useFakeTimers()
      try {
        mockListTerminals.mockResolvedValue({
          terminals: [
            terminalInfo('t1'),
          ],
          verdicts: [
            { tabId: 't1', status: TabHydrationStatus.FOUND },
            { tabId: 't2', status: TabHydrationStatus.UNSPECIFIED },
          ],
        })
        const s = setup()
        const d = createRoot((dispose) => {
          s.add(TabType.TERMINAL, 't1')
          s.add(TabType.TERMINAL, 't2')
          s.mount()
          return dispose
        })
        await vi.advanceTimersByTimeAsync(0)
        expect(mockListTerminals).toHaveBeenCalledTimes(1)

        await vi.advanceTimersByTimeAsync(1_000)
        const retried = mockListTerminals.mock.calls.slice(1)
        expect(retried.length, 'transient omissions must be re-asked').toBeGreaterThan(0)
        expect(retried[0]?.[1].tabIds, 'and only the unresolved one').toEqual(['t2'])
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })

    it('treats an unrecognised verdict as retryable', async () => {
      // An older worker sends no verdicts at all. Degrading to the pre-verdict
      // behaviour is the safe default: never silently retire a live tab.
      vi.useFakeTimers()
      try {
        mockListTerminals.mockResolvedValue({
          terminals: [
            terminalInfo('t1'),
          ],
          verdicts: [],
        })
        const s = setup()
        const d = createRoot((dispose) => {
          s.add(TabType.TERMINAL, 't1')
          s.add(TabType.TERMINAL, 't2')
          s.mount()
          return dispose
        })
        await vi.advanceTimersByTimeAsync(0)
        await vi.advanceTimersByTimeAsync(1_000)
        expect(mockListTerminals.mock.calls.length).toBeGreaterThan(1)
        d()
      }
      finally {
        vi.useRealTimers()
      }
    })
  })
})

describe('useTabHydrators lifetime', () => {
  for (const kind of ['agent', 'terminal', 'file'] as const) {
    it.each(['account', 'dispose', 'close'] as const)(`ignores a late ${kind} reply after %s`, async (change) => {
      const held = heldReply()
      const mock = kind === 'agent'
        ? mockListAgents
        : kind === 'terminal'
          ? mockListTerminals
          : mockGetTabPayload
      mock.mockReturnValueOnce(held.promise)
      const [userId, setUserId] = createSignal<HubUserId | undefined>('usertest' as HubUserId)
      const { s, dispose } = createRoot((dispose) => {
        const s = setup()
        s.add(kind === 'agent'
          ? TabType.AGENT
          : kind === 'terminal'
            ? TabType.TERMINAL
            : TabType.FILE, 'late')
        s.mount(undefined, undefined, userId)
        return { s, dispose }
      })
      try {
        await flush()
        expect(mock).toHaveBeenCalledOnce()
        if (change === 'account')
          setUserId('other-account' as HubUserId)
        if (change === 'dispose')
          dispose()
        if (change === 'close') {
          emitRemoveTab(kind === 'agent'
            ? TabType.AGENT
            : kind === 'terminal'
              ? TabType.TERMINAL
              : TabType.FILE, 'late')
        }
        s.metadata.remove('late')
        held.settle(kind === 'agent'
          ? {
              agents: [
                agentInfo('late'),
              ],
              verdicts: [],
            }
          : kind === 'terminal'
            ? {
                terminals: [
                  terminalInfo('late'),
                ],
                verdicts: [],
              }
            : {
                payload: {
                  workingDir: '/secret',
                  kind: {
                    case: 'file',
                    value: { filePath: '/secret/a' },
                  },
                },
              })
        await flush()
        await flush()
        expect(s.metadata.get('late')).toBeUndefined()
        expect(s.repoGitStore.repos()).toEqual({})
      }
      finally { dispose() }
    })
  }
})

describe('useTabHydrators snapshot freshness', () => {
  it.each([AgentStatus.UNSPECIFIED, AgentStatus.ACTIVE])('keeps live Git identity and catalog caches over an old agent snapshot with status %s', async (status) => {
    const held = heldReply()
    mockListAgents.mockReturnValueOnce(held.promise)
    const { s, dispose } = createRoot((dispose) => {
      const s = setup()
      s.add(TabType.AGENT, 'fresh')
      s.mount()
      return { s, dispose }
    })
    try {
      await settle()
      const groups = [
        modelGroup('model-x', ['model-x']),
      ]
      groups[0]!.options[0]!.name = 'Current model label'
      applyLiveStatus(s, 'fresh', {
        status,
        gitStatus: create(GitRepoStatusSchema, { toplevel: '/new', branch: 'new' }),
        optionGroups: groups,
      })
      const oldGroups = [
        modelGroup('model-x', ['model-x']),
      ]
      oldGroups[0]!.options[0]!.name = 'Obsolete model label'
      held.settle({
        agents: [
          agentInfo('fresh', {
            gitStatus: create(GitRepoStatusSchema, { toplevel: '/old', branch: 'old' }),
            optionGroups: oldGroups,
          }),
        ],
        verdicts: [],
      })
      await settle()
      expect.soft(s.view.getAgentTab('fresh')?.gitToplevel).toBe('/new')
      expect.soft(s.repoGitStore.get(repoKey('w1', '/old'))).toBeUndefined()
      expect.soft(getCachedSettingsLabel(AgentProvider.CLAUDE_CODE, 'model', 'model-x')).toBe('Current model label')
    }
    finally { dispose() }
  })

  it.each([TerminalStatus.UNSPECIFIED, TerminalStatus.READY])('keeps live Git identity over an old terminal snapshot with status %s', async (status) => {
    const held = heldReply()
    mockListTerminals.mockReturnValueOnce(held.promise)
    const { s, dispose } = createRoot((dispose) => {
      const s = setup()
      s.add(TabType.TERMINAL, 'fresh')
      s.mount()
      return { s, dispose }
    })
    try {
      await settle()
      applyLiveTerminalStatus(s, 'fresh', {
        status,
        gitStatus: create(GitRepoStatusSchema, { toplevel: '/new', branch: 'new' }),
      })
      held.settle({
        terminals: [
          terminalInfo('fresh', {
            gitStatus: create(GitRepoStatusSchema, { toplevel: '/old', branch: 'old' }),
          }),
        ],
        verdicts: [],
      })
      await settle()
      expect.soft(s.view.getTerminalTab('fresh')?.gitToplevel).toBe('/new')
      expect.soft(s.repoGitStore.get(repoKey('w1', '/old'))).toBeUndefined()
    }
    finally { dispose() }
  })
})

describe('useTabHydrators Worker reassignment', () => {
  it.each(['agent', 'terminal', 'file'] as const)('starts a new %s request before its former Worker answers', async (kind) => {
    const old = heldReply()
    const fresh = heldReply()
    const mock = kind === 'agent'
      ? mockListAgents
      : kind === 'terminal'
        ? mockListTerminals
        : mockGetTabPayload
    mock.mockImplementation((workerId: string) => workerId === 'w1'
      ? old.promise
      : fresh.promise)
    const type = kind === 'agent'
      ? TabType.AGENT
      : kind === 'terminal'
        ? TabType.TERMINAL
        : TabType.FILE
    const { s, publisher, dispose } = createRoot((dispose) => {
      const s = setup()
      const publisher = createCanonicalTabPublisher(s.harness)
      publisher.publish(type, 'reassigned', { workerId: 'w1' })
      s.mount()
      return { s, publisher, dispose }
    })
    try {
      await settle()
      publisher.deliver([
        setTabWorkerId(publisher.context, type, 'reassigned', 'w2'),
      ])
      await settle()
      expect(s.view.getById(type, 'reassigned')?.workerId).toBe('w2')
      expect(mock).toHaveBeenCalledTimes(2)
      expect(mock.mock.calls[1]?.[0]).toBe('w2')
      old.settle(kind === 'agent'
        ? {
            agents: [
              agentInfo('reassigned', { title: 'Old' }),
            ],
            verdicts: [],
          }
        : kind === 'terminal'
          ? {
              terminals: [
                terminalInfo('reassigned', { title: 'Old' }),
              ],
              verdicts: [],
            }
          : {
              payload: {
                workingDir: '/old',
                kind: {
                  case: 'file',
                  value: { filePath: '/old/a' },
                },
              },
            })
      await settle()
      expect(s.metadata.get('reassigned')).toBeUndefined()
      fresh.settle(kind === 'agent'
        ? {
            agents: [
              agentInfo('reassigned', { title: 'Fresh', workerId: 'w2' }),
            ],
            verdicts: [],
          }
        : kind === 'terminal'
          ? {
              terminals: [
                terminalInfo('reassigned', { title: 'Fresh' }),
              ],
              verdicts: [],
            }
          : {
              payload: {
                workingDir: '/new',
                kind: {
                  case: 'file',
                  value: { filePath: '/new/a' },
                },
              },
            })
      await settle()
      expect(s.metadata.get('reassigned')).toMatchObject(kind === 'file'
        ? { filePath: '/new/a', hydrated: true }
        : { title: 'Fresh', hydrated: true })
      expect(mock).toHaveBeenCalledTimes(2)
    }
    finally { dispose() }
  })
})

describe('useTabHydrators newer private metadata', () => {
  it.each(['agent', 'terminal', 'image'] as const)('preserves a title written while its %s snapshot waits', async (kind) => {
    const held = heldReply()
    const mock = kind === 'agent'
      ? mockListAgents
      : kind === 'terminal'
        ? mockListTerminals
        : mockGetTabPayload
    mock.mockReturnValueOnce(held.promise)
    const { s, dispose } = createRoot((dispose) => {
      const s = setup()
      s.add(kind === 'agent'
        ? TabType.AGENT
        : kind === 'terminal'
          ? TabType.TERMINAL
          : TabType.IMAGE, 'renamed')
      s.mount()
      return { s, dispose }
    })
    try {
      await settle()
      s.metadata.patch('renamed', { title: 'Current private title' })
      held.settle(kind === 'agent'
        ? {
            agents: [
              agentInfo('renamed', { title: 'Obsolete title' }),
            ],
            verdicts: [],
          }
        : kind === 'terminal'
          ? {
              terminals: [
                terminalInfo('renamed', { title: 'Obsolete title' }),
              ],
              verdicts: [],
            }
          : {
              payload: {
                workingDir: '/repo',
                kind: {
                  case: 'image',
                  value: {
                    agentId: 'a',
                    seq: 1n,
                    imageIndex: 0,
                    title: 'Obsolete title',
                  },
                },
              },
            })
      await settle()
      expect(s.metadata.get('renamed')?.title).toBe('Current private title')
      expect(s.metadata.get('renamed')?.hydrated).toBe(true)
    }
    finally { dispose() }
  })

  it('preserves a newer live activity level over the list baseline', async () => {
    const held = heldReply()
    mockListAgents.mockReturnValueOnce(held.promise)
    const { s, dispose } = createRoot((dispose) => {
      const s = setup()
      s.add(TabType.AGENT, 'working')
      s.mount()
      return { s, dispose }
    })
    try {
      await settle()
      handleActivityChanged('working', { state: AgentActivityState.WORKING }, {
        view: s.view,
        metadata: s.metadata,
        selection: s.selection,
        agentActivityStore: s.agentActivityStore,
        getActiveWorkspaceId: () => 'ws-test',
      })
      held.settle({
        agents: [
          agentInfo('working', { publishedActivityState: AgentActivityState.IDLE }),
        ],
        verdicts: [],
      })
      await settle()
      expect(s.agentActivityStore.isBusy('working')).toBe(true)
      expect(s.metadata.get('working')?.hydrated).toBe(true)
    }
    finally { dispose() }
  })

  it('ignores a late getTabPayload reply after an artifact tab is already hydrated by a live revision switch', async () => {
    const held = heldReply()
    mockGetTabPayload.mockReturnValueOnce(held.promise)
    const { s, dispose } = createRoot((dispose) => {
      const s = setup()
      s.add(TabType.ARTIFACT, 'art-race')
      s.mount()
      return { s, dispose }
    })
    try {
      await settle()
      expect(mockGetTabPayload).toHaveBeenCalledTimes(1)

      // In-place revision switch hydrates the tab to rev-2 while getTabPayload(rev-1) is still in flight.
      s.metadata.patch('art-race', {
        hydrated: true,
        artifactAddress: create(ArtifactAddressSchema, {
          ref: { artifactId: 'a1', revisionId: 'rev-2' },
          source: {
            reference: { case: 'tabId', value: 'art-race' },
          },
        }),
      })

      held.settle({
        payload: {
          kind: {
            case: 'artifact',
            value: create(ArtifactAddressSchema, {
              ref: { artifactId: 'a1', revisionId: 'rev-1' },
              source: {
                reference: { case: 'tabId', value: 'art-race' },
              },
            }),
          },
        },
      })
      await settle()
      expect(s.metadata.get('art-race')?.artifactAddress?.ref?.revisionId).toBe('rev-2')
    }
    finally { dispose() }
  })
})
