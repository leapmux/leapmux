import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentInfo, AvailableOptionGroup, ListAgentsResponse } from '~/generated/proto/leapmux/v1/agent_pb'
import type { HubUserId } from '~/lib/browserStorage'
import type { TabView } from '~/stores/tabView'
import { create } from '@bufbuild/protobuf'
import { batch, createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { takesPermissionPreset } from '~/components/workspace/permissionAnswers'
import { AgentInfoSchema, AgentProvider, AgentStatus, AvailableOptionGroupSchema, ListAgentsResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { AgentOptionGroupsChangedSchema } from '~/generated/proto/leapmux/v1/watch_pb'
import { handleAgentOptionGroupsChanged } from '~/hooks/agentEvents'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { clearSettingsLabelCache, getCachedSettingsLabel } from '~/lib/settingsLabelCache'
import { createControlStore } from '~/stores/control.store'
import { deferred, settle } from '~/test-support/async'
import { ALLOW_DENY_OPTIONS } from '~/test-support/controlRequests'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'

const mockListAgents = vi.fn()
const mockListTerminals = vi.fn()
const mockGetTabPayload = vi.fn()
const mockReadCheckoutRoots = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAgents: (...args: unknown[]) => mockListAgents(...args),
  },
  workerTerminal: {
    listTerminals: (...args: unknown[]) => mockListTerminals(...args),
  },
  workerPrivate: {
    getTabPayload: (...args: unknown[]) => mockGetTabPayload(...args),
  },
}))

vi.mock('~/lib/checkoutDiscovery', () => ({
  readCheckoutRoots: (...args: unknown[]) => mockReadCheckoutRoots(...args),
}))

const { useTabHydrators } = await import('./useTabHydrators')

const WS = 'ws-hydrators'
const USER = 'user-hydrators' as HubUserId

function optionGroups(model = 'claude-sonnet-4-6', label = 'Sonnet 4.6', effort = 'high'): AvailableOptionGroup[] {
  return [
    create(AvailableOptionGroupSchema, {
      id: 'model',
      label: 'Model',
      currentValue: model,
      options: [
        { id: model, name: label },
      ],
    }),
    create(AvailableOptionGroupSchema, {
      id: 'effort',
      label: 'Effort',
      currentValue: effort,
      options: [
        { id: effort, name: effort },
      ],
    }),
  ]
}

function agentInfo(id: string, overrides: MessageInitShape<typeof AgentInfoSchema> = {}): AgentInfo {
  return create(AgentInfoSchema, {
    id,
    title: 'Server Title',
    agentProvider: AgentProvider.CLAUDE_CODE,
    status: AgentStatus.ACTIVE,
    optionGroups: optionGroups(),
    ...overrides,
  })
}

function listAgentsResp(
  agents: AgentInfo[],
  verdicts: Array<{ tabId: string, status: TabHydrationStatus }> = [],
): ListAgentsResponse {
  return create(ListAgentsResponseSchema, { agents, verdicts })
}

let disposeRoot: (() => void) | undefined

beforeEach(() => {
  clearSettingsLabelCache()
  mockListAgents.mockReset()
  mockListTerminals.mockReset()
  mockGetTabPayload.mockReset()
  mockReadCheckoutRoots.mockReset()
  mockListAgents.mockResolvedValue(listAgentsResp([]))
  mockReadCheckoutRoots.mockImplementation(async (_, paths: Set<string>) => new Map([...paths].map(path => [path, '/repo'])))
})

afterEach(() => {
  disposeRoot?.()
  disposeRoot = undefined
  vi.useRealTimers()
})

interface MountOpts {
  selectedId?: string
  catalogFallbackReplayId?: () => bigint | undefined
  onlineWorkerIds?: () => ReadonlySet<string>
  needsOptionCatalog?: (tab: { id: string }) => boolean
  needsPermissionPresets?: (tab: { id: string }) => boolean
  settingsPendingAxes?: (agentId: string) => ReadonlySet<string>
}

function mount(opts: MountOpts = {}) {
  return createRoot((dispose) => {
    disposeRoot = dispose
    setStorageAccountForTests(USER)
    const harness = installTestLayoutBridge({ workspaceId: WS, userId: USER })
    const stores = createTestTabStores(WS)
    const [hubUserId, setHubUserId] = createSignal<HubUserId | undefined>(USER)
    useTabHydrators({
      hubUserId,
      catalogFallbackReplayId: opts.catalogFallbackReplayId ?? (() => 0n),
      activeTab: () => stores.view.getFileTab(opts.selectedId ?? '') ?? null,
      view: stores.view as TabView,
      metadata: stores.metadata,
      ...(opts.onlineWorkerIds
        ? { onlineWorkerIds: opts.onlineWorkerIds }
        : {}),
      ...(opts.needsOptionCatalog
        ? { needsOptionCatalog: opts.needsOptionCatalog }
        : {}),
      ...(opts.needsPermissionPresets
        ? { needsPermissionPresets: opts.needsPermissionPresets }
        : {}),
      ...(opts.settingsPendingAxes
        ? { settingsPendingAxes: opts.settingsPendingAxes }
        : {}),
    })
    return {
      harness,
      stores,
      setHubUserId,
      dispose,
    }
  })
}

describe('useTabHydrators', () => {
  describe('no redundant Option 1b hydration loops', () => {
    it('never calls ListTerminals or GetTabPayload for terminal, file, image, artifact, or browser tabs', async () => {
      const { harness } = mount({
        needsOptionCatalog: () => false,
      })
      addTestTab({
        type: TabType.TERMINAL,
        id: 't1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.FILE,
        id: 'f1',
        tileId: harness.rootTileId,
        position: '2',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.IMAGE,
        id: 'img1',
        tileId: harness.rootTileId,
        position: '3',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.ARTIFACT,
        id: 'art1',
        tileId: harness.rootTileId,
        position: '4',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.BROWSER,
        id: 'b1',
        tileId: harness.rootTileId,
        position: '5',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'a-hidden',
        tileId: harness.rootTileId,
        position: '6',
        workerId: 'w1',
      })
      await settle()

      expect(mockListTerminals).not.toHaveBeenCalled()
      expect(mockGetTabPayload).not.toHaveBeenCalled()
      expect(mockListAgents).not.toHaveBeenCalled()
      expect(mockReadCheckoutRoots).not.toHaveBeenCalled()
    })
  })

  describe('lazy agent optionGroups hydration', () => {
    it('waits for a missing catalog and skips a superseded fallback', async () => {
      const [catalogFallbackReplayId, setMissing] = createSignal<bigint>()
      const { harness } = mount({ catalogFallbackReplayId })
      addTestTab({ type: TabType.AGENT, id: 'a1', workerId: 'w1', tileId: harness.rootTileId })
      await settle()
      expect(mockListAgents).not.toHaveBeenCalled()
      batch(() => {
        setMissing(1n)
        setMissing(undefined)
      })
      await settle()
      expect(mockListAgents).not.toHaveBeenCalled()
      setMissing(2n)
      await settle()
      expect(mockListAgents).toHaveBeenCalledExactlyOnceWith('w1', { tabIds: ['a1'] })
    })

    it.each(['catalog', 'absent'] as const)('discards a superseded fallback with a late %s', async (response) => {
      const [catalogFallbackReplayId, setMissing] = createSignal<bigint | undefined>(1n)
      const pending = deferred<ListAgentsResponse>()
      mockListAgents.mockReturnValueOnce(pending.promise)
      const { harness, stores } = mount({ catalogFallbackReplayId })
      addTestTab({ type: TabType.AGENT, id: 'a1', workerId: 'w1', tileId: harness.rootTileId })
      await settle()
      expect(mockListAgents).toHaveBeenCalledOnce()

      setMissing(undefined)
      await settle()
      pending.resolve(response === 'catalog'
        ? listAgentsResp([agentInfo('a1', { optionGroups: optionGroups('stale-model', 'Stale Model') })])
        : listAgentsResp([], [{ tabId: 'a1', status: TabHydrationStatus.ABSENT }]))
      await settle()

      expect(stores.metadata.get('a1')?.optionGroups).toBeUndefined()
      expect(getCachedSettingsLabel(AgentProvider.CLAUDE_CODE, 'model', 'stale-model')).toBeUndefined()
      mockListAgents.mockResolvedValueOnce(listAgentsResp([
        agentInfo('a1', { optionGroups: optionGroups('current-model', 'Current Model') }),
      ]))
      setMissing(2n)
      await settle()

      expect(mockListAgents).toHaveBeenCalledTimes(2)
      expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('current-model')
    })

    it('checks the replay receipt when a successor on the same Worker is already ready', async () => {
      const [catalogFallbackReplayId, setReplayId] = createSignal(1n)
      const stale = deferred<ListAgentsResponse>()
      const current = deferred<ListAgentsResponse>()
      mockListAgents.mockReturnValueOnce(stale.promise).mockReturnValueOnce(current.promise)
      const { harness, stores } = mount({ catalogFallbackReplayId })
      addTestTab({ type: TabType.AGENT, id: 'a1', workerId: 'w1', tileId: harness.rootTileId })
      await settle()
      expect(mockListAgents).toHaveBeenCalledOnce()

      setReplayId(2n)
      await settle()
      expect(mockListAgents).toHaveBeenCalledTimes(2)
      stale.resolve(listAgentsResp([agentInfo('a1', { optionGroups: optionGroups('stale-model', 'Stale Model') })]))
      await settle()
      expect(stores.metadata.get('a1')?.optionGroups).toBeUndefined()

      current.resolve(listAgentsResp([agentInfo('a1', { optionGroups: optionGroups('current-model', 'Current Model') })]))
      await settle()
      expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('current-model')
    })

    it('loads optionGroups only when an agent tab becomes visible and primes settingsLabelCache', async () => {
      const [visibleId, setVisibleId] = createSignal<string | null>(null)
      const { harness, stores } = mount({
        needsOptionCatalog: tab => tab.id === visibleId(),
      })
      mockListAgents.mockResolvedValueOnce(listAgentsResp([
        agentInfo('a1', {
          title: 'Must Not Overwrite Title',
          status: AgentStatus.STARTUP_FAILED,
          optionGroups: optionGroups('claude-opus-4-6', 'Opus 4.6', 'max'),
        }),
      ]))
      stores.metadata.patch('a1', {
        hydrated: true,
        title: 'Authoritative Title',
        agentStatus: AgentStatus.ACTIVE,
        agentProvider: AgentProvider.CLAUDE_CODE,
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()
      expect(mockListAgents).not.toHaveBeenCalled()

      setVisibleId('a1')
      await settle()

      expect(mockListAgents).toHaveBeenCalledExactlyOnceWith('w1', {
        tabIds: ['a1'],
      })
      const tab = stores.view.getAgentTab('a1')
      expect(tab?.optionGroups).toHaveLength(2)
      expect(tab?.optionValues).toEqual({ model: 'claude-opus-4-6', effort: 'max' })
      // Option 1b fields remain untouched.
      expect(tab?.title).toBe('Authoritative Title')
      expect(tab?.agentStatus).toBe(AgentStatus.ACTIVE)
      expect(getCachedSettingsLabel(AgentProvider.CLAUDE_CODE, 'model', 'claude-opus-4-6')).toBe('Opus 4.6')
    })

    it('loads the catalog of an agent whose permission prompt waits in the sidebar, without a visible composer', async () => {
      const controlStore = createControlStore()
      const { harness, stores } = mount({
        catalogFallbackReplayId: () => undefined,
        needsOptionCatalog: () => false,
        needsPermissionPresets: tab => controlStore.getRequests(tab.id).some(takesPermissionPreset),
      })
      for (const [index, id] of ['a-prompt', 'a-independent', 'a-quiet'].entries())
        addTestTab({ type: TabType.AGENT, id, tileId: harness.rootTileId, position: String(index), workerId: 'w1' })
      await settle()
      expect(mockListAgents).not.toHaveBeenCalled()

      mockListAgents.mockResolvedValueOnce(listAgentsResp([agentInfo('a-prompt')]))
      const prompt = (agentId: string, independentOptions: boolean) => controlStore.addRequest(agentId, {
        requestId: 'r1',
        agentId,
        claimToken: `${agentId}-token`,
        prompt: { kind: 'permission', permission: { options: [...ALLOW_DENY_OPTIONS], independentOptions } },
        editorRole: 'none',
        payload: {},
      })
      prompt('a-independent', true)
      prompt('a-prompt', false)
      await settle()
      expect(mockListAgents).toHaveBeenCalledExactlyOnceWith('w1', { tabIds: ['a-prompt'] })
      expect(stores.view.getAgentTab('a-prompt')?.optionGroups).toHaveLength(2)
      expect(stores.view.getAgentTab('a-quiet')?.optionGroups).toBeUndefined()
    })

    it('ignores a late sidebar catalog after the agent becomes visible', async () => {
      const [visible, setVisible] = createSignal(false)
      const { harness, stores } = mount({
        catalogFallbackReplayId: () => undefined,
        needsOptionCatalog: visible,
        needsPermissionPresets: () => true,
      })
      const pending = deferred<ListAgentsResponse>()
      mockListAgents.mockReturnValueOnce(pending.promise)
      addTestTab({ type: TabType.AGENT, id: 'background', workerId: 'w1', tileId: harness.rootTileId })
      await settle()
      expect(mockListAgents).toHaveBeenCalledOnce()
      setVisible(true)
      pending.resolve(listAgentsResp([agentInfo('background')]))
      await settle()
      expect(stores.metadata.get('background')?.optionGroups).toBeUndefined()
      expect(mockListAgents).toHaveBeenCalledOnce()
    })

    it('hydrates when metadata account is composed around the raw Hub user ID', async () => {
      const { harness, stores } = mount()
      expect(stores.metadata.state.userId).toContain('/')
      mockListAgents.mockResolvedValueOnce(listAgentsResp([
        agentInfo('a1'),
      ]))
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()
      expect(mockListAgents).toHaveBeenCalledExactlyOnceWith('w1', {
        tabIds: ['a1'],
      })
      expect(stores.view.getAgentTab('a1')?.optionGroups).toHaveLength(2)
    })

    it('skips an agent whose optionGroups were already populated (e.g. by OptionGroupsChanged)', async () => {
      const { harness, stores } = mount()
      stores.metadata.patch('a1', {
        optionGroups: optionGroups(),
      })
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()
      expect(mockListAgents).not.toHaveBeenCalled()
    })

    it('skips an agent with no workerId', async () => {
      const { harness } = mount()
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: '',
      })
      await settle()
      expect(mockListAgents).not.toHaveBeenCalled()
    })

    it('batches same-worker visible agents into one ListAgents call and splits across workers', async () => {
      const { harness } = mount()
      mockListAgents
        .mockResolvedValueOnce(listAgentsResp([
          agentInfo('a1'),
          agentInfo('a2'),
        ]))
        .mockResolvedValueOnce(listAgentsResp([
          agentInfo('a3'),
        ]))
      batch(() => {
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: '1',
          workerId: 'w1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a2',
          tileId: harness.rootTileId,
          position: '2',
          workerId: 'w1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a3',
          tileId: harness.rootTileId,
          position: '3',
          workerId: 'w2',
        })
      })
      await settle()

      expect(mockListAgents).toHaveBeenCalledTimes(2)
      expect(mockListAgents).toHaveBeenCalledWith('w1', {
        tabIds: ['a1', 'a2'],
      })
      expect(mockListAgents).toHaveBeenCalledWith('w2', {
        tabIds: ['a3'],
      })
    })

    it('keeps a live OptionGroupsChanged catalog that landed while ListAgents was in flight', async () => {
      const { harness, stores } = mount()
      const pending = deferred<ListAgentsResponse>()
      mockListAgents.mockReturnValueOnce(pending.promise)
      stores.metadata.patch('a1', { agentProvider: AgentProvider.CLAUDE_CODE })
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()

      handleAgentOptionGroupsChanged(
        'a1',
        create(AgentOptionGroupsChangedSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          optionGroups: optionGroups('live-model', 'Live Model', 'low'),
        }),
        { view: stores.view, metadata: stores.metadata },
        createLoadingSignal(),
      )

      pending.resolve(listAgentsResp([
        agentInfo('a1', {
          optionGroups: optionGroups('stale-model', 'Stale', 'high'),
        }),
      ]))
      await settle()

      expect(stores.view.getAgentTab('a1')?.optionValues).toEqual({ model: 'live-model', effort: 'low' })
    })

    it('preserves pending settings axes when ListAgents lands', async () => {
      const pendingAxes = new Set(['model'])
      const { harness, stores } = mount({
        settingsPendingAxes: id => (id === 'a1'
          ? pendingAxes
          : new Set()),
      })
      stores.metadata.patch('a1', {
        optionValues: { model: 'optimistic-model', effort: 'low' },
      })
      mockListAgents.mockResolvedValueOnce(listAgentsResp([
        agentInfo('a1', {
          optionGroups: optionGroups('server-model', 'Server', 'high'),
        }),
      ]))
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()

      expect(stores.view.getAgentTab('a1')?.optionValues).toEqual({ model: 'optimistic-model', effort: 'high' })
    })

    it('stops asking when the worker returns empty optionGroups or an ABSENT verdict', async () => {
      vi.useFakeTimers()
      const { harness } = mount()
      mockListAgents.mockResolvedValueOnce(listAgentsResp(
        [
          agentInfo('a-empty', { optionGroups: [] }),
        ],
        [
          { tabId: 'a-absent', status: TabHydrationStatus.ABSENT },
        ],
      ))
      batch(() => {
        addTestTab({
          type: TabType.AGENT,
          id: 'a-empty',
          tileId: harness.rootTileId,
          position: '1',
          workerId: 'w1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a-absent',
          tileId: harness.rootTileId,
          position: '2',
          workerId: 'w1',
        })
      })
      await vi.advanceTimersByTimeAsync(60_000)

      expect(mockListAgents).toHaveBeenCalledTimes(1)
    })

    it('retries failed ListAgents up to the attempt budget and re-arms when the worker returns online', async () => {
      vi.useFakeTimers()
      const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set())
      const { harness, stores } = mount({ onlineWorkerIds: online })
      mockListAgents.mockRejectedValue(new Error('offline'))
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await vi.advanceTimersByTimeAsync(120_000)
      // 1 initial attempt + 8 retries = 9 calls.
      expect(mockListAgents).toHaveBeenCalledTimes(9)

      mockListAgents.mockResolvedValueOnce(listAgentsResp([
        agentInfo('a1'),
      ]))
      setOnline(new Set(['w1']))
      await vi.advanceTimersByTimeAsync(0)
      expect(mockListAgents).toHaveBeenCalledTimes(10)
      expect(stores.view.getAgentTab('a1')?.optionGroups).toHaveLength(2)

      // Already-online worker does not re-dispatch.
      setOnline(new Set(['w1', 'w2']))
      await vi.advanceTimersByTimeAsync(0)
      expect(mockListAgents).toHaveBeenCalledTimes(10)
    })

    it('fetches again if an agent tab is reassigned to a different worker', async () => {
      const { harness, stores } = mount()
      mockListAgents
        .mockResolvedValueOnce(listAgentsResp([
          agentInfo('a1', { optionGroups: [] }),
        ]))
        .mockResolvedValueOnce(listAgentsResp([
          agentInfo('a1', {
            optionGroups: optionGroups('w2-model', 'W2'),
          }),
        ]))
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()
      expect(mockListAgents).toHaveBeenCalledExactlyOnceWith('w1', {
        tabIds: ['a1'],
      })

      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w2',
      })
      await settle()
      expect(mockListAgents).toHaveBeenCalledWith('w2', {
        tabIds: ['a1'],
      })
      expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('w2-model')
    })

    it('ignores a late ListAgents reply after an account switch', async () => {
      const { harness, stores, setHubUserId } = mount()
      const pending = deferred<ListAgentsResponse>()
      mockListAgents.mockReturnValueOnce(pending.promise)
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()

      setHubUserId('other-user' as HubUserId)
      pending.resolve(listAgentsResp([
        agentInfo('a1'),
      ]))
      await settle()

      expect(stores.metadata.get('a1')?.optionGroups).toBeUndefined()
    })
  })

  describe('file and browser checkoutRoot hydration', () => {
    it('resolves 64 distinct directories in one request and one projection', async () => {
      const { harness, stores } = mount({ selectedId: '33' })
      batch(() => {
        for (let i = 0; i < 64; i++) {
          const id = String(i)
          stores.metadata.patch(id, { hydrated: true, workingDir: `/repo/${i}` })
          addTestTab({ type: TabType.FILE, id, tileId: harness.rootTileId, workerId: 'w1' })
        }
      })
      const counts: number[] = []
      const dispose = createRoot((dispose) => {
        createMemo(() => counts.push(stores.view.all().filter(tab => tab.gitToplevel === '/repo').length))
        return dispose
      })
      await settle()
      dispose()
      expect(mockReadCheckoutRoots).toHaveBeenCalledTimes(1)
      expect([...mockReadCheckoutRoots.mock.calls[0]![1]][0]).toBe('/repo/33')
      expect(counts).toEqual([0, 64])
    })

    it.each([TabType.FILE, TabType.BROWSER] as const)('resolves checkoutRoot once a %s tab is hydrated with a workingDir', async (type) => {
      const { harness, stores } = mount()
      mockReadCheckoutRoots.mockResolvedValueOnce(new Map([['/workspace/repo/sub', '/workspace/repo']]))
      addTestTab({
        type,
        id: 'tab-1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await settle()
      expect(mockReadCheckoutRoots).not.toHaveBeenCalled()

      stores.metadata.patch('tab-1', { hydrated: true, workingDir: '/workspace/repo/sub' })
      await settle()

      expect(mockReadCheckoutRoots).toHaveBeenCalledExactlyOnceWith('w1', new Set(['/workspace/repo/sub']), expect.any(AbortSignal))
      expect(stores.metadata.get('tab-1')?.checkoutRoot).toBe('/workspace/repo')
    })

    it('coalesces concurrent checkoutRoot lookups sharing (workerId, workingDir)', async () => {
      const { harness, stores } = mount()
      const pending = deferred<Map<string, string>>()
      mockReadCheckoutRoots.mockReturnValueOnce(pending.promise)
      stores.metadata.patch('f1', { hydrated: true, workingDir: '/repo/dir' })
      stores.metadata.patch('f2', { hydrated: true, workingDir: '/repo/dir' })
      addTestTab({
        type: TabType.FILE,
        id: 'f1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      addTestTab({
        type: TabType.FILE,
        id: 'f2',
        tileId: harness.rootTileId,
        position: '2',
        workerId: 'w1',
      })
      await settle()

      expect(mockReadCheckoutRoots).toHaveBeenCalledTimes(1)
      const counts: number[] = []
      const dispose = createRoot((dispose) => {
        createMemo(() => counts.push(stores.view.all().filter(tab => tab.gitToplevel === '/repo').length))
        return dispose
      })
      pending.resolve(new Map([['/repo/dir', '/repo']]))
      await settle()
      dispose()
      expect(counts).toEqual([0, 2])

      expect(stores.metadata.get('f1')?.checkoutRoot).toBe('/repo')
      expect(stores.metadata.get('f2')?.checkoutRoot).toBe('/repo')
    })

    it('joins late arrivals and excludes reassigned tabs from the previous Worker', async () => {
      const { harness, stores } = mount()
      const pending = deferred<Map<string, string>>()
      mockReadCheckoutRoots.mockReturnValueOnce(pending.promise)
      function place(id: string, workerId: string) {
        stores.metadata.patch(id, { hydrated: true, workingDir: '/same' })
        addTestTab({ type: TabType.FILE, id, tileId: harness.rootTileId, workerId })
      }
      place('a', 'w1')
      await settle()
      place('b', 'w1')
      place('a', 'w2')
      await settle()
      pending.resolve(new Map([['/same', '/w1']]))
      await settle()
      expect(mockReadCheckoutRoots).toHaveBeenCalledTimes(2)
      expect(stores.metadata.get('a')?.checkoutRoot).toBe('/repo')
      expect(stores.metadata.get('b')?.checkoutRoot).toBe('/w1')
    })

    it('retries only indeterminate directories from a mixed result', async () => {
      vi.useFakeTimers()
      const { harness, stores } = mount()
      mockReadCheckoutRoots.mockResolvedValueOnce(new Map([['/plain', '']]))
      batch(() => {
        for (const id of ['plain', 'unknown']) {
          stores.metadata.patch(id, { hydrated: true, workingDir: `/${id}` })
          addTestTab({ type: TabType.FILE, id, tileId: harness.rootTileId, workerId: 'w' })
        }
      })
      await vi.advanceTimersByTimeAsync(1000)
      expect(mockReadCheckoutRoots).toHaveBeenCalledTimes(2)
      expect([...mockReadCheckoutRoots.mock.calls[1]![1]]).toEqual(['/unknown'])
      expect(stores.metadata.get('plain')?.checkoutRoot).toBe('')
    })

    it('discards a shared checkout result after the account changes', async () => {
      const { harness, stores, setHubUserId } = mount()
      const pending = deferred<Map<string, string>>()
      mockReadCheckoutRoots.mockReturnValueOnce(pending.promise)
      for (const id of ['f1', 'f2']) {
        stores.metadata.patch(id, { hydrated: true, workingDir: '/repo/dir' })
        addTestTab({ type: TabType.FILE, id, tileId: harness.rootTileId, workerId: 'w1' })
      }
      await settle()
      expect(mockReadCheckoutRoots).toHaveBeenCalledTimes(1)
      setHubUserId(undefined)
      pending.resolve(new Map([['/repo/dir', '/repo']]))
      await settle()
      expect(stores.metadata.get('f1')?.checkoutRoot).toBeUndefined()
      expect(stores.metadata.get('f2')?.checkoutRoot).toBeUndefined()
    })

    it('re-arms an exhausted checkoutRoot retry when its worker comes back online', async () => {
      vi.useFakeTimers()
      const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set())
      const { harness, stores } = mount({ onlineWorkerIds: online })
      mockReadCheckoutRoots.mockResolvedValue(new Map())
      stores.metadata.patch('f1', { hydrated: true, workingDir: '/repo/dir' })
      addTestTab({
        type: TabType.FILE,
        id: 'f1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      await vi.advanceTimersByTimeAsync(120_000)
      expect(mockReadCheckoutRoots).toHaveBeenCalledTimes(9)

      mockReadCheckoutRoots.mockResolvedValueOnce(new Map([['/repo/dir', '/repo']]))
      setOnline(new Set(['w1']))
      await vi.advanceTimersByTimeAsync(0)
      expect(mockReadCheckoutRoots).toHaveBeenCalledTimes(10)
      expect(stores.metadata.get('f1')?.checkoutRoot).toBe('/repo')
    })
  })
})
