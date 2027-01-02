import type { TabCreationOrigin } from './useTabCreation'
import type { OpenAgentRequest } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabCreation } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { OpenTerminalRequest } from '~/generated/proto/leapmux/v1/terminal_pb'
import type { LayoutCommandOutcome } from '~/lib/layout'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentInfoSchema, AgentProvider, AgentStatus, AvailableOptionGroupSchema, OpenAgentRequestSchema, OpenAgentResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { GitRepoStatusSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitSetupSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutNodeRecordSchema, LayoutStateSnapshotSchema, NodeKind, WorkspaceLayoutSummarySchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabInsertion } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { getLayoutBridge } from '~/lib/layout'
import { getCachedSettingsLabel } from '~/lib/settingsLabelCache'
import { cancelSoftKeyboardTransfer, hasPendingSoftKeyboardTransfer } from '~/lib/softKeyboard'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { deferred, settle } from '~/test-support/async'
import { installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createManualFrames } from '~/test-support/manualFrames'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { LaunchFolderGoneError } from './launchFolder'
import { agentRequestKey, isDefinitiveTabCreationError, useTabCreation } from './useTabCreation'

const mockOpenAgent = vi.fn()
const mockOpenTerminal = vi.fn()
const mockRegisterPayload = vi.fn()
const mockGetLayoutSnapshot = vi.fn()
vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    openAgent: (...args: unknown[]) => mockOpenAgent(...args),
  },
  workerTerminal: {
    openTerminal: (...args: unknown[]) => mockOpenTerminal(...args),
  },
  workerPrivate: {
    registerTabPayload: (...args: unknown[]) => mockRegisterPayload(...args),
  },
}))
vi.mock('~/api/clients', () => ({
  layoutClient: {
    getLayoutSnapshot: (...args: unknown[]) => mockGetLayoutSnapshot(...args),
  },
}))

const disposers: Array<() => void> = []
beforeEach(() => {
  mockOpenAgent.mockReset()
  mockOpenTerminal.mockReset()
  mockRegisterPayload.mockReset()
  mockGetLayoutSnapshot.mockReset()
})
afterEach(() => {
  for (const dispose of disposers.splice(0))
    dispose()
  vi.restoreAllMocks()
})

function reassignTabWorker(harness: ReturnType<typeof installTestLayoutBridge>, tabId: string, workerId: string) {
  harness.mutateConfirmed((state) => {
    const existing = state.tabs[tabId]
    if (!existing)
      return state
    return {
      ...state,
      tabs: {
        ...state.tabs,
        [tabId]: { ...existing, workerId },
      },
    }
  })
}

function setup(
  pendingAxes: () => ReadonlySet<string> = () => new Set(),
  interactionRevision?: () => number,
  onTabActivated?: (tab: import('~/stores/tab.types').Tab, expectedWorktreeBranch: string | undefined) => void,
) {
  return createRoot((dispose) => {
    disposers.push(dispose)
    const harness = installTestLayoutBridge({ workspaceId: 'ws' })
    // The publisher needs a projected destination before the first open.
    seedWorkspace(harness, 'ws-new', 'new-root')
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores('ws')
    const repoGitStore = createRepoGitStore()
    const [userId, setUserId] = createSignal<string | undefined>(harness.userId)
    const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | undefined>('ws')
    const focusEditor = vi.fn()
    const coordinator = useTabCreation({
      ...stores,
      userId,
      state: () => getLayoutBridge()?.speculativeState() ?? null,
      activeWorkspaceId,
      ...(interactionRevision
        ? { interactionRevision }
        : {}),
      repoGitStore,
      settingsPendingAxes: pendingAxes,
      selectWorkspace: setActiveWorkspaceId,
      focusEditor,
      ...(onTabActivated
        ? { onTabActivated }
        : {}),
    })
    const onError = vi.fn()
    const origin = {
      workerId: 'worker',
      workspaceId: 'ws',
      retryKey: 'test-action',
      onError,
    }
    const request = { launch: { workingDir: '/repo', agentProvider: AgentProvider.CLAUDE_CODE } }
    function agentReply(req: OpenAgentRequest, publish = false) {
      const id = req.creation!.tabId
      const placement = req.creation!.placement!
      const at = {
        workerId: 'worker',
        workspaceId: placement.workspaceId,
        tileId: placement.destination.case === 'tileId'
          ? placement.destination.value
          : 'new-root',
      }
      return create(OpenAgentResponseSchema, {
        agent: create(AgentInfoSchema, {
          id,
          workerId: 'worker',
          // A copy of the settings has no launch.
          workingDir: req.launch?.workingDir ?? '/repo',
          agentProvider: req.launch?.agentProvider ?? AgentProvider.CLAUDE_CODE,
        }),
        publication: publish
          ? publisher.publish(TabType.AGENT, id, at)
          : publisher.receipt(TabType.AGENT, id, at),
      })
    }
    return {
      ...stores,
      dispose,
      coordinator,
      harness,
      publisher,
      repoGitStore,
      origin,
      request,
      agentReply,
      setUserId,
      setActiveWorkspaceId,
      focusEditor,
      onError,
    }
  })
}

function sentAgent(index = 0): OpenAgentRequest {
  return mockOpenAgent.mock.calls[index]![1] as OpenAgentRequest
}

const ID_FORMAT = /^[A-Z0-9]{48}$/i

function holdAgentRetry(failure: 'transport' | 'definitive') {
  const held = deferred<unknown>()
  const requests: Array<{ tabId: string, bytes: Uint8Array }> = []
  mockOpenAgent.mockImplementation((_worker, request: OpenAgentRequest) => {
    requests.push({
      tabId: request.creation!.tabId,
      bytes: toBinary(OpenAgentRequestSchema, request),
    })
    if (requests.length === 1) {
      return Promise.reject(failure === 'transport'
        ? new ChannelError('transport', 'unknown outcome')
        : new ChannelError('rpc', 'rejected creation', { code: Code.Aborted }))
    }
    return held.promise
  })
  return {
    held,
    expectRetryIdentity() {
      expect(mockOpenAgent).toHaveBeenCalledTimes(2)
      const [first, second] = requests
      expect(first!.tabId).toMatch(ID_FORMAT)
      expect(second!.tabId).toMatch(ID_FORMAT)
      if (failure === 'transport') {
        expect(second!.tabId).toBe(first!.tabId)
        expect(second!.bytes).toEqual(first!.bytes)
      }
      else {
        expect(second!.tabId).not.toBe(first!.tabId)
      }
    },
  }
}

describe('useTabCreation', () => {
  it('allocates a new identity when canonical state ends an uncertain attempt', async () => {
    const s = setup()
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('transport', 'lost response'))
    expect(await s.coordinator.openAgent({ ...s.origin, request: s.request })).toBe(false)
    const first = sentAgent()
    s.publisher.publish(TabType.AGENT, first.creation!.tabId, { workerId: 'worker' })
    s.publisher.remove(first.creation!.tabId)
    await settle()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const second = s.coordinator.openAgent({ ...s.origin, request: s.request })
    await settle()
    const next = sentAgent(1)
    expect(next.creation!.tabId).not.toBe(first.creation!.tabId)
    held.resolve(s.agentReply(next, true))
    expect(await second).toBe(true)
  })

  it('joins a committed agent attempt while canonical delivery is pending', async () => {
    const s = setup()
    mockOpenAgent.mockImplementation((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request)))
    const input = { ...s.origin, workspaceId: 'ws-new', request: s.request }
    const first = s.coordinator.openAgent(input)
    await settle()
    const second = s.coordinator.openAgent(input)
    await settle()
    expect(mockOpenAgent).toHaveBeenCalledOnce()
    const request = sentAgent()
    expect(request.creation?.placement?.destination).toMatchObject({ case: 'tileId', value: 'new-root' })
    s.publisher.publish(TabType.AGENT, request.creation!.tabId, { workerId: 'worker', workspaceId: 'ws-new', tileId: 'new-root' })
    expect(await first).toBe(true)
    expect(await second).toBe(true)
  })

  it('captures the source tab before awaiting agent publication', async () => {
    const s = setup()
    for (const [id, workerId, branch] of [
      ['source-a', 'worker-a', 'original'],
      ['source-b', 'worker-b', 'changed'],
    ]) {
      s.publisher.publish(TabType.AGENT, id!, { workerId: workerId! })
      s.metadata.patch(id!, { workingDir: '/repo', gitToplevel: '/repo' })
      s.repoGitStore.upsert(repoKey(workerId!, '/repo'), { workerId: workerId!, toplevel: '/repo', branch: branch! })
    }
    s.selection.setActive(s.view.getAgentTab('source-a')!)
    mockOpenAgent.mockReturnValue(new Promise(() => {}))
    void s.coordinator.openAgent({ ...s.origin, workspaceId: 'ws-new', request: s.request })
    await settle()
    s.selection.setActive(s.view.getAgentTab('source-b')!)
    await settle()
    expect(mockOpenAgent).toHaveBeenCalledOnce()
    expect(s.repoGitStore.get(repoKey('worker', '/repo'))?.branch).toBe('original')
  })

  it('waits for beforeSend before it sends the request', async () => {
    const s = setup()
    const check = deferred<void>()
    mockOpenAgent.mockImplementation((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    const opened = s.coordinator.openAgent({
      ...s.origin,
      beforeSend: () => check.promise,
      request: s.request,
    })
    await settle()
    expect(mockOpenAgent).not.toHaveBeenCalled()
    check.resolve()
    expect(await opened).toBe(true)
    expect(mockOpenAgent).toHaveBeenCalledOnce()
  })

  it('ends a creation whose folder is gone, so that the next one starts anew', async () => {
    const s = setup()
    const gone = new LaunchFolderGoneError('/repo')
    const onError = vi.fn()
    const beforeSend = vi.fn(async () => {
      throw gone
    })
    const input = {
      ...s.origin,
      onError,
      beforeSend,
      request: s.request,
    }
    expect(await s.coordinator.openAgent(input)).toBe(false)
    expect(onError).toHaveBeenCalledExactlyOnceWith(gone)
    expect(await s.coordinator.openAgent(input)).toBe(false)
    expect(beforeSend).toHaveBeenCalledTimes(2)
    expect(mockOpenAgent).not.toHaveBeenCalled()
  })

  it('forwards explicit tileId on openAgent and openTerminal and seeds shell metadata', async () => {
    const s = setup()
    mockOpenAgent.mockReturnValueOnce(new Promise(() => {}))
    mockOpenTerminal.mockReturnValueOnce(new Promise(() => {}))

    void s.coordinator.openAgent({
      ...s.origin,
      tileId: 'tile-2',
      request: s.request,
    })
    void s.coordinator.openTerminal({
      ...s.origin,
      tileId: 'tile-2',
      request: {
        workingDir: '/repo',
        shell: '/bin/bash',
        cols: 80,
        rows: 24,
      },
    })
    await settle()

    expect(sentAgent().creation?.placement?.destination).toMatchObject({ case: 'tileId', value: 'tile-2' })
    const termCreation = sentCreation('terminal')
    expect(termCreation.placement?.destination).toMatchObject({ case: 'tileId', value: 'tile-2' })
    expect(s.metadata.get(termCreation.tabId)?.shell).toBe('/bin/bash')
  })
})

describe('useTabCreation Git snapshot freshness', () => {
  it('keeps Git-only live data over an older creation reply', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const result = s.coordinator.openAgent({ ...s.origin, request: s.request })
    await settle()
    const request = sentAgent()
    const id = request.creation!.tabId
    s.publisher.publish(TabType.AGENT, id, { workerId: 'worker' })
    s.metadata.patchLive(id, { gitToplevel: '/current' }, ['git'])
    s.repoGitStore.applyWorkerGitRepo('worker', '/current', create(GitRepoStatusSchema, { toplevel: '/current', branch: 'current' }))
    const reply = s.agentReply(request)
    reply.agent!.gitStatus = create(GitRepoStatusSchema, { toplevel: '/obsolete', branch: 'obsolete' })
    held.resolve(reply)
    expect(await result).toBe(true)
    expect.soft(s.metadata.get(id)?.gitToplevel).toBe('/current')
    expect.soft(s.repoGitStore.get(repoKey('worker', '/obsolete'))).toBeUndefined()
  })
})

type CreationKind = 'agent' | 'terminal' | 'file' | 'image' | 'browser'
function mockFor(kind: CreationKind) {
  return kind === 'agent'
    ? mockOpenAgent
    : kind === 'terminal'
      ? mockOpenTerminal
      : mockRegisterPayload
}
// A `Record`, so a new creation kind without its tab type fails to compile.
const TAB_TYPE_OF_KIND: Record<CreationKind, TabType> = {
  agent: TabType.AGENT,
  terminal: TabType.TERMINAL,
  file: TabType.FILE,
  image: TabType.IMAGE,
  browser: TabType.BROWSER,
}
function typeFor(kind: CreationKind) {
  return TAB_TYPE_OF_KIND[kind]
}
function sentCreation(kind: CreationKind, index = 0): TabCreation {
  const request = mockFor(kind).mock.calls[index]![1]
  return kind === 'terminal'
    ? request.target.value
    : request.creation
}
function openKind(s: ReturnType<typeof setup>, kind: CreationKind, callbacks: Partial<TabCreationOrigin> = {}) {
  const origin = {
    ...s.origin,
    ...callbacks,
  }
  switch (kind) {
    case 'agent': return s.coordinator.openAgent({ ...origin, request: s.request })
    case 'terminal': return s.coordinator.openTerminal({
      ...origin,
      request: { workingDir: '/repo', cols: 80, rows: 24 },
    })
    case 'file': return s.coordinator.registerPayload({
      ...origin,
      request: {
        payload: {
          workingDir: '/repo',
          kind: {
            case: 'file',
            value: { filePath: '/repo/a.md' },
          },
        },
      },
    })
    case 'image': return s.coordinator.registerPayload({
      ...origin,
      request: {
        payload: {
          workingDir: '/repo',
          kind: {
            case: 'image',
            value: {
              agentId: 'source',
              seq: 1n,
              imageIndex: 0,
              title: 'Image',
            },
          },
        },
      },
    })
    case 'browser': return s.coordinator.registerPayload({
      ...origin,
      request: {
        payload: {
          workingDir: '/repo',
          kind: {
            case: 'browser',
            value: {
              url: 'http://localhost:5173/',
              ownerTabId: '',
              boundAgentId: '',
              networkWorkerId: '',
            },
          },
        },
      },
    })
  }
}
function replyFor(s: ReturnType<typeof setup>, kind: CreationKind, index = 0) {
  const creation = sentCreation(kind, index)
  const publication = s.publisher.receipt(typeFor(kind), creation.tabId)
  return kind === 'agent'
    ? s.agentReply(sentAgent(index))
    : kind === 'terminal'
      ? { terminalId: creation.tabId, title: 'Shell', publication }
      : { publication }
}

describe('useTabCreation canonical ordering', () => {
  // `browser` rides here as well: its payload decides the tab type that the
  // observer waits for, so a wrong type would never see its tab arrive.
  for (const kind of [
    'agent',
    'terminal',
    'file',
    'image',
    'browser',
  ] as const) {
    it.each(['event-first', 'reply-first'] as const)(`waits for both ${kind} outcomes when %s`, async (order) => {
      const s = setup()
      const held = deferred<unknown>()
      mockFor(kind).mockReturnValueOnce(held.promise)
      const observed = vi.fn()
      const enqueue = vi.spyOn(getLayoutBridge()!, 'enqueue')
      let finished = false
      const result = openKind(s, kind, { onObserved: observed }).then((value) => {
        finished = true
        return value
      })
      await settle()
      const creation = sentCreation(kind)
      expect(creation.tabId).toMatch(/^[a-z0-9]{48}$/i)
      const publish = () => s.publisher.publish(typeFor(kind), creation.tabId, { workerId: 'worker' })
      if (order === 'event-first')
        publish()
      else
        held.resolve(replyFor(s, kind))
      await settle()
      expect(finished).toBe(false)
      expect(observed).not.toHaveBeenCalled()
      expect(s.selection.state.activeByWorkspace.ws).toBeUndefined()
      if (order === 'event-first')
        held.resolve(replyFor(s, kind))
      else
        publish()
      expect(await result).toBe(true)
      expect(observed).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        id: creation.tabId,
        type: typeFor(kind),
      }))
      expect(s.selection.activeTabForWorkspace('ws')?.id).toBe(creation.tabId)
      expect(enqueue).not.toHaveBeenCalled()
    })

    // A Browser tab's To: menu opens an agent for its picks; the new tab must
    // not take the Browser tab's place on screen.
    it(`adds a ${kind} tab beside the tab on screen when the origin does not select it`, async () => {
      const s = setup()
      s.publisher.publish(TabType.AGENT, 'on-screen', { workerId: 'worker', position: 'a' })
      const onScreen = s.view.getAgentTab('on-screen')!
      s.selection.setActive(onScreen)
      const held = deferred<unknown>()
      mockFor(kind).mockReturnValueOnce(held.promise)
      const observed = vi.fn()
      const result = openKind(s, kind, { onObserved: observed, select: false })
      await settle()
      const creation = sentCreation(kind)
      held.resolve(replyFor(s, kind))
      s.publisher.publish(typeFor(kind), creation.tabId, { workerId: 'worker' })
      expect(await result).toBe(true)
      expect(observed).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: creation.tabId }))
      expect(s.view.getById(typeFor(kind), creation.tabId)?.tileId).toBe(onScreen.tileId)
      expect(s.selection.activeTabForWorkspace('ws')?.id).toBe('on-screen')
      expect(s.selection.activeTabForTile(onScreen.tileId!)?.id).toBe('on-screen')
      await new Promise(resolve => requestAnimationFrame(() => resolve(undefined)))
      expect(s.focusEditor).not.toHaveBeenCalled()
    })

    it(`ignores a late ${kind} reply after account replacement`, async () => {
      const s = setup()
      const held = deferred<unknown>()
      mockFor(kind).mockReturnValueOnce(held.promise)
      const observed = vi.fn()
      const committed = vi.fn()
      const result = openKind(s, kind, { onObserved: observed, onCommitted: committed })
      await settle()
      const creation = sentCreation(kind)
      const reply = replyFor(s, kind)
      setStorageAccountForTests('different-account')
      s.setUserId('different-account')
      held.resolve(reply)
      expect(await result).toBe(false)
      await settle()
      expect(s.metadata.get(creation.tabId)).toBeUndefined()
      expect(observed).not.toHaveBeenCalled()
      expect(committed).not.toHaveBeenCalled()
      expect(s.onError).not.toHaveBeenCalled()
      expect(s.focusEditor).not.toHaveBeenCalled()
    })
  }
})

describe('useTabCreation browser payloads', () => {
  // The pane reads the URL and the two roles from the tab, so the tab carries
  // them from its first frame on, before the private stream publishes the
  // payload again.
  it('seeds the browser fields of the new tab from its payload, and no title', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockRegisterPayload.mockReturnValueOnce(held.promise)
    const result = openKind(s, 'browser')
    await settle()
    const creation = sentCreation('browser')
    held.resolve(replyFor(s, 'browser'))
    s.publisher.publish(TabType.BROWSER, creation.tabId, { workerId: 'worker' })
    expect(await result).toBe(true)
    expect(s.view.getBrowserTab(creation.tabId)).toMatchObject({
      url: 'http://localhost:5173/',
      ownerTabId: '',
      boundAgentId: '',
      workingDir: '/repo',
    })
    // The page names a Browser tab; only a FILE payload seeds a title.
    expect(s.metadata.get(creation.tabId)?.title).toBeUndefined()
  })
})

describe('useTabCreation retry identity', () => {
  it.each(['transport', 'definitive'] as const)('preserves a synchronous retry observer after %s failure', async (failure) => {
    const s = setup()
    const transport = holdAgentRetry(failure)
    let retry: Promise<boolean> | undefined
    let retryFinished = false
    const input = { ...s.origin, request: s.request }
    const onError = vi.fn(() => {
      if (onError.mock.calls.length === 1) {
        retry = s.coordinator.openAgent(input).then((value) => {
          retryFinished = true
          return value
        })
      }
    })
    input.onError = onError
    expect(await s.coordinator.openAgent(input)).toBe(false)
    await settle()
    expect(onError).toHaveBeenCalledOnce()
    transport.expectRetryIdentity()
    expect(retryFinished).toBe(false)
    transport.held.resolve(s.agentReply(sentAgent(1), true))
    expect(await retry).toBe(true)
  })

  it.each(['transport', 'definitive'] as const)('retains only uncertain attempts after %s failure', async (failure) => {
    const s = setup()
    mockOpenAgent.mockRejectedValueOnce(failure === 'transport'
      ? new ChannelError('transport', 'lost response')
      : new ChannelError('rpc', 'rejected creation', { code: Code.Aborted }))
    const input = {
      ...s.origin,
      request: {
        ...s.request,
        launch: { ...s.request.launch, options: { z: 'last', a: 'first' } },
      },
    }
    expect(await s.coordinator.openAgent(input)).toBe(false)
    const first = sentAgent()
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({
      ...input,
      request: {
        ...input.request,
        launch: { ...input.request.launch, options: { a: 'first', z: 'last' } },
      },
    })).toBe(true)
    const second = sentAgent(1)
    expect(first.creation!.tabId).toMatch(/^[a-z0-9]{48}$/i)
    expect(second.creation!.tabId).toMatch(/^[a-z0-9]{48}$/i)
    if (failure === 'transport')
      expect(second).toEqual(first)
    else
      expect(second.creation!.tabId).not.toBe(first.creation!.tabId)
  })

  it('captures request values and allocates another identity for different configuration', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const input = {
      ...s.origin,
      request: {
        ...s.request,
        launch: { ...s.request.launch, options: { model: 'original' } },
      },
    }
    const result = s.coordinator.openAgent(input)
    input.request.launch.options.model = 'changed'
    await settle()
    expect(sentAgent().launch?.options.model).toBe('original')
    held.reject(new ChannelError('transport', 'unknown outcome'))
    expect(await result).toBe(false)
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent(input)).toBe(true)
    expect(sentAgent(1).creation!.tabId).not.toBe(sentAgent().creation!.tabId)
  })

  it('reuses the workspace and tab identities after an unknown agent result', async () => {
    const s = setup()
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('transport', 'unknown outcome'))
    const input = { ...s.origin, workspaceId: 'ws-new', request: s.request }
    expect(await s.coordinator.openAgent(input)).toBe(false)
    const original = sentAgent()
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent(input)).toBe(true)
    expect(sentAgent(1)).toEqual(original)
  })
})

describe('useTabCreation tab ID format', () => {
  for (const kind of ['agent', 'terminal', 'file', 'image'] as const) {
    it(`mints a 48-character alphanumeric ${kind} creation tab ID`, async () => {
      const s = setup()
      mockFor(kind).mockReturnValue(new Promise(() => {}))
      void openKind(s, kind)
      await settle()
      const creation = sentCreation(kind)
      expect(creation.tabId).toMatch(ID_FORMAT)
    })
  }

  it('shares the prepared request and tab ID across a concurrent join', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const first = s.coordinator.openAgent({ ...s.origin, request: s.request })
    await settle()
    const second = s.coordinator.openAgent({ ...s.origin, request: s.request })
    await settle()
    expect(mockOpenAgent).toHaveBeenCalledOnce()
    const id = sentCreation('agent').tabId
    expect(id).toMatch(ID_FORMAT)
    s.publisher.publish(TabType.AGENT, id, { workerId: 'worker' })
    held.resolve(s.agentReply(sentAgent(), true))
    expect(await first).toBe(true)
    expect(await second).toBe(true)
    expect(sentCreation('agent').tabId).toBe(id)
  })
})

describe('useTabCreation local completion', () => {
  for (const kind of ['agent', 'terminal', 'file', 'image'] as const) {
    it.each([
      'close',
      'reassignment',
      'account',
      'aba',
      'disposal',
      'view',
    ] as const)(`rechecks a detached ${kind} observer after a preceding callback changes %s`, async (change) => {
      const s = setup()
      const held = deferred<unknown>()
      mockFor(kind).mockReturnValueOnce(held.promise)
      const [view, setView] = createSignal<unknown>({})
      const secondObserved = vi.fn()
      const firstObserved = vi.fn(() => {
        const id = sentCreation(kind).tabId
        switch (change) {
          case 'close':
            s.publisher.remove(id)
            break
          case 'reassignment':
            reassignTabWorker(s.harness, id, 'replacement')
            break
          case 'account':
          case 'aba':
            setStorageAccountForTests('replacement-account')
            s.setUserId('replacement-account')
            if (change === 'aba') {
              setStorageAccountForTests(s.harness.userId)
              s.setUserId(s.harness.userId)
            }
            break
          case 'disposal':
            s.dispose()
            break
          case 'view':
            setView({})
            break
        }
      })
      const first = openKind(s, kind, { viewIdentity: view, onObserved: firstObserved })
      const second = openKind(s, kind, { viewIdentity: view, onObserved: secondObserved })
      await settle()
      expect(mockFor(kind)).toHaveBeenCalledOnce()
      s.publisher.publish(typeFor(kind), sentCreation(kind).tabId, { workerId: 'worker' })
      held.resolve(replyFor(s, kind))
      expect(await first).toBe(true)
      expect(await second).toBe(false)
      expect(firstObserved).toHaveBeenCalledOnce()
      expect(secondObserved).not.toHaveBeenCalled()
      expect(s.onError).not.toHaveBeenCalled()
    })
  }

  for (const kind of ['agent', 'terminal', 'file', 'image'] as const) {
    it.each(['event-first', 'reply-first'] as const)(`starts a fresh ${kind} creation when completion resubmits after %s`, async (order) => {
      const s = setup()
      const firstReply = deferred<unknown>()
      const secondReply = deferred<unknown>()
      mockFor(kind).mockReturnValueOnce(firstReply.promise).mockReturnValueOnce(secondReply.promise)
      const secondObserved = vi.fn()
      let second: Promise<boolean> | undefined
      let secondFinished = false
      const firstObserved = vi.fn(() => {
        second = openKind(s, kind, { onObserved: secondObserved }).then((value) => {
          secondFinished = true
          return value
        })
      })
      const first = openKind(s, kind, { onObserved: firstObserved })
      await settle()
      const firstCreation = sentCreation(kind)
      const firstResponse = replyFor(s, kind)
      const publishFirst = () => s.publisher.publish(typeFor(kind), firstCreation.tabId, { workerId: 'worker' })
      if (order === 'event-first')
        publishFirst()
      else
        firstReply.resolve(firstResponse)
      await settle()
      expect(firstObserved).not.toHaveBeenCalled()
      if (order === 'event-first')
        firstReply.resolve(firstResponse)
      else
        publishFirst()
      expect(await first).toBe(true)
      await settle()
      expect(firstObserved).toHaveBeenCalledOnce()
      expect(mockFor(kind)).toHaveBeenCalledTimes(2)
      const secondCreation = sentCreation(kind, 1)
      expect(secondCreation.tabId).not.toBe(firstCreation.tabId)
      expect(secondFinished).toBe(false)
      expect(secondObserved).not.toHaveBeenCalled()
      secondReply.resolve(replyFor(s, kind, 1))
      await settle()
      expect(secondFinished).toBe(false)
      expect(secondObserved).not.toHaveBeenCalled()
      s.publisher.publish(typeFor(kind), secondCreation.tabId, { workerId: 'worker' })
      expect(await second).toBe(true)
      expect(secondObserved).toHaveBeenCalledOnce()
    })
  }

  it('selects the current canonical location after a move', async () => {
    const s = setup()
    seedWorkspace(s.harness, 'other', 'other-root')
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const result = openKind(s, 'agent')
    await settle()
    const creation = sentCreation('agent')
    s.publisher.publish(TabType.AGENT, creation.tabId, { workerId: 'worker', workspaceId: 'other', tileId: 'other-root' })
    held.resolve(replyFor(s, 'agent'))
    expect(await result).toBe(true)
    expect(s.selection.activeTabForWorkspace('other')?.id).toBe(creation.tabId)
    expect(s.layoutStore.focusedTileIdFor('other')).toBe('other-root')
  })

  it('preserves a newer user selection when creation completes', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const result = openKind(s, 'agent')
    await settle()
    s.publisher.publish(TabType.AGENT, 'peer', { workerId: 'worker' })
    s.selection.setActive(s.view.getAgentTab('peer')!)
    s.publisher.publish(TabType.AGENT, sentCreation('agent').tabId, { workerId: 'worker' })
    held.resolve(replyFor(s, 'agent'))
    expect(await result).toBe(true)
    expect(s.selection.activeTabForWorkspace('ws')?.id).toBe('peer')
    await settle()
    expect(s.focusEditor).not.toHaveBeenCalled()
  })

  it('activates an artifact when the source tile records its existing focus during publication', async () => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'source-agent', { workerId: 'worker' })
    const tileId = s.harness.rootTileId
    s.selection.setActive(s.view.getAgentTab('source-agent')!)
    expect(s.selection.activeTabForTile(tileId)?.id).toBe('source-agent')
    expect(s.layoutStore.focusedTileIdFor('ws')).toBeNull()
    const held = deferred<unknown>()
    mockRegisterPayload.mockReturnValueOnce(held.promise)
    const result = s.coordinator.registerPayload({
      ...s.origin,
      tileId,
      request: {
        payload: {
          kind: {
            case: 'artifact',
            value: {
              ref: { artifactId: 'diagram', revisionId: 'version-1' },
              source: {
                reference: { case: 'messageId', value: 'source-message' },
              },
            },
          },
        },
      },
    })
    await settle()
    const creation = sentCreation('file')
    expect(s.metadata.get(creation.tabId)?.artifactAddress).toBeUndefined()
    expect(s.metadata.get(creation.tabId)?.hydrated).not.toBe(true)
    s.layoutStore.setFocusedTile(tileId, 'ws')
    const publication = s.publisher.publish(TabType.ARTIFACT, creation.tabId, { workerId: 'worker' })
    held.resolve({ publication })
    await expect(result).resolves.toBe(true)
    expect(s.selection.activeTabForTile(tileId)?.id).toBe(creation.tabId)
  })

  it('does not recreate metadata or call completion after canonical close', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const observed = vi.fn()
    const committed = vi.fn()
    const result = openKind(s, 'agent', { onObserved: observed, onCommitted: committed })
    await settle()
    const id = sentCreation('agent').tabId
    s.publisher.publish(TabType.AGENT, id, { workerId: 'worker' })
    s.publisher.remove(id)
    s.metadata.remove(id)
    held.resolve(replyFor(s, 'agent'))
    expect(await result).toBe(false)
    await settle()
    expect(s.metadata.get(id)).toBeUndefined()
    expect(observed).not.toHaveBeenCalled()
    expect(committed).not.toHaveBeenCalled()
  })

  it('does not close a replacement dialog when an old reply arrives', async () => {
    const s = setup()
    const [viewIdentity, setViewIdentity] = createSignal<unknown>({ instance: 'old' })
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const observed = vi.fn()
    const result = openKind(s, 'agent', { viewIdentity, onObserved: observed })
    await settle()
    setViewIdentity({ instance: 'replacement' })
    s.publisher.publish(TabType.AGENT, sentCreation('agent').tabId, { workerId: 'worker' })
    held.resolve(replyFor(s, 'agent'))
    expect(await result).toBe(false)
    expect(observed).not.toHaveBeenCalled()
    expect(s.selection.state.activeByWorkspace.ws).toBeUndefined()
  })
})

describe('useTabCreation reply freshness', () => {
  it('preserves fully hydrated metadata and skips stale mapper side effects', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const result = openKind(s, 'agent')
    await settle()
    const id = sentCreation('agent').tabId
    s.publisher.publish(TabType.AGENT, id, { workerId: 'worker' })
    s.metadata.patch(id, {
      hydrated: true,
      title: 'Current title',
      workingDir: '/current',
      gitToplevel: '/current',
    })
    const reply = s.agentReply(sentAgent())
    reply.agent!.gitStatus = create(GitRepoStatusSchema, { toplevel: '/obsolete', branch: 'obsolete' })
    held.resolve(reply)
    expect(await result).toBe(true)
    expect(s.metadata.get(id)).toMatchObject({
      hydrated: true,
      title: 'Current title',
      workingDir: '/current',
      gitToplevel: '/current',
    })
    expect(s.repoGitStore.get(repoKey('worker', '/obsolete'))).toBeUndefined()
  })

  it('keeps live lifecycle, private title, and catalog labels over an older reply', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const result = openKind(s, 'agent')
    await settle()
    const id = sentCreation('agent').tabId
    s.publisher.publish(TabType.AGENT, id, { workerId: 'worker' })
    const group = create(AvailableOptionGroupSchema, {
      id: 'model',
      currentValue: 'current',
      options: [
        { id: 'current', name: 'Current label' },
      ],
    })
    s.metadata.patchLive(id, {
      agentStatus: AgentStatus.ACTIVE,
      title: 'Private title',
      optionGroups: [group],
    }, ['status', 'catalog'])
    const reply = s.agentReply(sentAgent())
    reply.agent!.status = AgentStatus.STARTING
    reply.agent!.title = 'Old title'
    reply.agent!.optionGroups = [
      create(AvailableOptionGroupSchema, {
        id: 'model',
        options: [
          { id: 'old', name: 'Old label' },
        ],
      }),
    ]
    held.resolve(reply)
    expect(await result).toBe(true)
    expect(s.metadata.get(id)).toMatchObject({
      agentStatus: AgentStatus.ACTIVE,
      title: 'Private title',
      optionGroups: [group],
    })
    expect(getCachedSettingsLabel(AgentProvider.CLAUDE_CODE, 'model', 'current')).toBe('Current label')
  })

  it('keeps an optimistic settings axis while applying the full creation snapshot', async () => {
    const s = setup(() => new Set(['model']))
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const result = openKind(s, 'agent')
    await settle()
    const id = sentCreation('agent').tabId
    s.publisher.publish(TabType.AGENT, id, { workerId: 'worker' })
    s.metadata.patch(id, {
      optionValues: { model: 'local-choice' },
    })
    const reply = s.agentReply(sentAgent())
    reply.agent!.optionGroups = [
      create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'old-choice' }),
    ]
    held.resolve(reply)
    expect(await result).toBe(true)
    expect(s.metadata.get(id)?.optionValues?.model).toBe('local-choice')
    expect(s.metadata.get(id)?.hydrated).toBe(true)
  })

  it('keeps terminal hydration incomplete and preserves a newer title', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenTerminal.mockReturnValueOnce(held.promise)
    const result = openKind(s, 'terminal')
    await settle()
    const id = sentCreation('terminal').tabId
    s.metadata.patch(id, { title: 'Renamed shell' })
    s.publisher.publish(TabType.TERMINAL, id, { workerId: 'worker' })
    held.resolve(replyFor(s, 'terminal'))
    expect(await result).toBe(true)
    expect(s.metadata.get(id)?.title).toBe('Renamed shell')
    expect(s.metadata.get(id)?.hydrated).toBeUndefined()
    expect(s.metadata.get(id)?.terminalStatus).toBeUndefined()
    expect(s.metadata.get(id)?.shellStartDir).toBeUndefined()
  })
})

describe('useTabCreation disposed observers', () => {
  for (const kind of ['agent', 'terminal', 'file', 'image'] as const) {
    it.each(['resolve', 'reject'] as const)(`ignores a late ${kind} request that will %s after disposal`, async (outcome) => {
      const s = setup()
      const held = deferred<unknown>()
      mockFor(kind).mockReturnValueOnce(held.promise)
      const observed = vi.fn()
      const committed = vi.fn()
      const result = openKind(s, kind, { onObserved: observed, onCommitted: committed })
      await settle()
      const id = sentCreation(kind).tabId
      const reply = replyFor(s, kind)
      s.dispose()
      s.metadata.remove(id)
      if (outcome === 'resolve')
        held.resolve(reply)
      else
        held.reject(new Error('late failure'))
      expect(await result).toBe(false)
      await settle()
      expect(mockFor(kind).mock.calls[0]?.[2].signal.aborted).toBe(true)
      expect(s.metadata.get(id)).toBeUndefined()
      expect(observed).not.toHaveBeenCalled()
      expect(committed).not.toHaveBeenCalled()
      expect(s.onError).not.toHaveBeenCalled()
      expect(s.focusEditor).not.toHaveBeenCalled()
    })

    it(`ignores an already fulfilled ${kind} reply across account replacement`, async () => {
      const s = setup()
      const held = deferred<unknown>()
      mockFor(kind).mockReturnValueOnce(held.promise)
      const committed = vi.fn()
      const result = openKind(s, kind, { onCommitted: committed })
      await settle()
      const id = sentCreation(kind).tabId
      held.resolve(replyFor(s, kind))
      setStorageAccountForTests('replacement-account')
      s.setUserId('replacement-account')
      expect(await result).toBe(false)
      await settle()
      expect(s.metadata.get(id)).toBeUndefined()
      expect(committed).not.toHaveBeenCalled()
    })
  }
})

describe('useTabCreation fallback selection', () => {
  it.each((['file', 'image'] as const).flatMap(kind => [
    {
      kind,
      changed: false,
      vanished: false,
      selected: 'the visible fallback',
    },
    {
      kind,
      changed: true,
      vanished: false,
      selected: 'another tab',
    },
    {
      kind,
      changed: true,
      vanished: true,
      selected: 'another tab that closes',
    },
  ]))('respects $selected while completing the $kind creation', async ({ kind, changed, vanished }) => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'visible-source', { workerId: 'worker', position: 'a' })
    s.publisher.publish(TabType.AGENT, 'another-tab', { workerId: 'worker', position: 'z' })
    const source = s.view.getAgentTab('visible-source')
    expect(source).toBeDefined()
    if (!source)
      throw new Error('The source tab is absent.')
    expect(s.selection.state.activeByWorkspace.ws).toBeUndefined()
    expect(s.selection.activeTabForWorkspace('ws')?.id).toBe(source.id)
    const registered = deferred<{ publication: ReturnType<typeof s.publisher.receipt> }>()
    let creation: TabCreation | undefined
    mockRegisterPayload.mockImplementationOnce((_worker: string, request: { creation?: TabCreation }) => {
      creation = request.creation
      return registered.promise
    })
    const opened = openKind(s, kind)
    await settle()
    if (!creation)
      throw new Error('The payload request contains no creation intent.')
    // Tile's click handler records the tab that the reader already sees.
    s.selection.setActive(changed
      ? s.view.getAgentTab('another-tab')!
      : source)
    if (vanished)
      s.publisher.remove('another-tab')
    registered.resolve({
      publication: s.publisher.publishCreation(kind === 'file'
        ? TabType.FILE
        : TabType.IMAGE, 'worker', creation),
    })
    expect(await opened).toBe(true)
    expect(s.selection.activeTabForWorkspace('ws')?.id).toBe(vanished
      ? source.id
      : changed ? 'another-tab' : creation.tabId)
  })
})

describe('useTabCreation scheduled focus', () => {
  it.each([
    'current',
    'selection',
    'tile',
    'workspace',
    'dialog',
    'account',
    'dispose',
  ] as const)('rechecks the initiating context when %s changes before the frame', async (change) => {
    const s = setup()
    let otherTile: string | null = null
    if (change === 'tile') {
      otherTile = s.layoutStore.splitTile(s.harness.rootTileId, 'horizontal')
      s.layoutStore.setFocusedTile(s.layoutStore.firstLeafIdFor('ws'), 'ws')
    }
    const frames: FrameRequestCallback[] = []
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      frames.push(callback)
      return frames.length
    })
    const [viewIdentity, setViewIdentity] = createSignal<unknown>({ instance: 'original' })
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await openKind(s, 'agent', {
      viewIdentity,
      onObserved: () => setViewIdentity(null),
    })).toBe(true)
    await settle()
    expect(frames.length).toBeGreaterThan(0)
    switch (change) {
      case 'selection':
        s.publisher.publish(TabType.AGENT, 'other-selection', { workerId: 'worker' })
        s.selection.setActive(s.view.getAgentTab('other-selection')!)
        break
      case 'tile': {
        expect(otherTile).toBeTruthy()
        const selected = s.selection.state.activeByWorkspace.ws
        s.layoutStore.setFocusedTile(otherTile, 'ws')
        expect(s.selection.state.activeByWorkspace.ws).toBe(selected)
        break
      }
      case 'workspace':
        s.setActiveWorkspaceId('other')
        break
      case 'dialog':
        setViewIdentity({ instance: 'replacement' })
        break
      case 'account':
        setStorageAccountForTests('replacement-account')
        s.setUserId('replacement-account')
        break
      case 'dispose':
        s.dispose()
        break
      case 'current': break
    }
    for (const frame of frames)
      frame(0)
    expect(s.focusEditor).toHaveBeenCalledTimes(change === 'current'
      ? 1
      : 0)
  })
})

describe('useTabCreation receipt validation', () => {
  it.each([
    'tab',
    'kind',
    'workspace',
    'tile',
    'position',
    'agent-id',
    'agent-worker',
  ] as const)('retains an uncertain attempt after an invalid %s receipt field', async (field) => {
    const s = setup()
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => {
      const reply = s.agentReply(request)
      switch (field) {
        case 'tab':
          reply.publication!.tab!.tabId = 'different'
          break
        case 'kind':
          reply.publication!.tab!.tabType = TabType.FILE
          break
        case 'workspace':
          reply.publication!.workspaceId = 'different'
          break
        case 'tile':
          reply.publication!.tileId = ''
          break
        case 'position':
          reply.publication!.position = ''
          break
        case 'agent-id':
          reply.agent!.id = 'different'
          break
        case 'agent-worker':
          reply.agent!.workerId = 'different'
          break
      }
      return Promise.resolve(reply)
    })
    expect(await openKind(s, 'agent')).toBe(false)
    const id = sentCreation('agent').tabId
    expect(s.metadata.get(id)?.hydrated).toBeUndefined()
    expect(s.onError).toHaveBeenCalledOnce()
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await openKind(s, 'agent')).toBe(true)
    expect(sentCreation('agent', 1).tabId).toBe(id)
  })
})

describe('useTabCreation terminal identity', () => {
  it('retains the exact attempt after a mismatched terminal identity', async () => {
    const s = setup()
    mockOpenTerminal.mockImplementationOnce(() => ({
      ...replyFor(s, 'terminal'),
      terminalId: 'different',
    }))
    const observed = vi.fn()
    expect(await openKind(s, 'terminal', { onObserved: observed })).toBe(false)
    const first = mockOpenTerminal.mock.calls[0]![1]
    const id = sentCreation('terminal').tabId
    expect(s.metadata.get(id)?.title).toBeUndefined()
    expect(s.metadata.get(id)?.hydrated).toBeUndefined()
    expect(observed).not.toHaveBeenCalled()
    mockOpenTerminal.mockImplementationOnce(() => {
      s.publisher.publish(TabType.TERMINAL, id, { workerId: 'worker' })
      return replyFor(s, 'terminal')
    })
    expect(await openKind(s, 'terminal', { onObserved: observed })).toBe(true)
    expect(mockOpenTerminal.mock.calls[1]![1]).toEqual(first)
    expect(observed).toHaveBeenCalledOnce()
  })
})

describe('useTabCreation captured origin', () => {
  it('keeps the initiating callback and destination when the caller changes its object', async () => {
    const s = setup()
    seedWorkspace(s.harness, 'different', 'different-root')
    s.layoutStore.setFocusedTile('different-root', 'different')
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const original = vi.fn()
    const replacement = vi.fn()
    const input = { ...s.origin, request: s.request, onObserved: original }
    const result = s.coordinator.openAgent(input)
    await settle()
    input.workspaceId = 'different'
    input.onObserved = replacement
    held.resolve(s.agentReply(sentAgent(), true))
    expect(await result).toBe(true)
    expect(original).toHaveBeenCalledOnce()
    expect(replacement).not.toHaveBeenCalled()
    expect(s.selection.state.activeByWorkspace.ws).toBeDefined()
  })
})

describe('useTabCreation captured placement', () => {
  // A definitive input refusal ends its attempt. The same dialog then sends the
  // corrected request under a new tab identity instead of replaying the refusal.
  it.each([
    { target: 'existing', code: Code.InvalidArgument, refusal: 'an invalid branch' },
    { target: 'existing', code: Code.NotFound, refusal: 'a missing worktree' },
  ] as const)('uses corrected Agent inputs after $refusal is refused (workspace $target)', async ({ code, refusal }) => {
    const s = setup()
    const dialog = {}
    const viewIdentity = () => dialog
    const open = (name: string) => {
      const request = {
        launch: {
          ...s.request.launch,
          gitSetup: create(GitSetupSchema, {
            mode: {
              case: 'createBranch',
              value: { name },
            },
          }),
        },
      }
      const input = { ...s.origin, request, viewIdentity }
      return s.coordinator.openAgent(input)
    }

    mockOpenAgent.mockRejectedValueOnce(new ChannelError('rpc', refusal, { code }))
    expect(await open('taken')).toBe(false)
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await open('available')).toBe(true)

    expect(sentAgent(1).creation?.tabId).not.toBe(sentAgent(0).creation?.tabId)
    expect(sentAgent(1).launch?.gitSetup?.mode).toMatchObject({
      case: 'createBranch',
      value: { name: 'available' },
    })
    expect(sentAgent(1).creation?.placement?.workspaceId).toBe(sentAgent(0).creation?.placement?.workspaceId)
    // A refused input says nothing about the parent, so the Hub is not asked to recheck it.
    expect(mockGetLayoutSnapshot).not.toHaveBeenCalled()
  })

  it('uses corrected Terminal inputs after a definitive refusal', async () => {
    const s = setup()
    // One dialog keeps its view identity across both submissions.
    const dialog = {}
    const viewIdentity = () => dialog
    const open = (name: string) => s.coordinator.openTerminal({
      ...s.origin,
      viewIdentity,
      request: {
        workingDir: '/repo',
        cols: 80,
        rows: 24,
        gitSetup: create(GitSetupSchema, {
          mode: {
            case: 'createBranch',
            value: { name },
          },
        }),
      },
    })

    mockOpenTerminal.mockRejectedValueOnce(new ChannelError('rpc', 'Branch already exists.', { code: Code.InvalidArgument }))
    expect(await open('taken')).toBe(false)
    mockOpenTerminal.mockImplementationOnce(() => {
      s.publisher.publish(TabType.TERMINAL, sentCreation('terminal', 1).tabId, { workerId: 'worker' })
      return replyFor(s, 'terminal', 1)
    })
    expect(await open('available')).toBe(true)

    const second = mockOpenTerminal.mock.calls[1]![1] as OpenTerminalRequest
    expect(sentCreation('terminal', 1).tabId).not.toBe(sentCreation('terminal').tabId)
    expect(second.gitSetup?.mode).toMatchObject({
      case: 'createBranch',
      value: { name: 'available' },
    })
    expect(mockGetLayoutSnapshot).not.toHaveBeenCalled()
  })

  it('replays the original dialog launch when the draft parent changes after a lost response', async () => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'first', { workerId: 'worker' })
    s.publisher.publish(TabType.AGENT, 'second', { workerId: 'worker' })
    const dialog = {}
    const viewIdentity = () => dialog
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('transport', 'lost response'))
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('rpc', 'rejected creation', { code: Code.Aborted }))

    expect(await openKind(s, 'agent', { parentTabId: 'first', viewIdentity })).toBe(false)
    const original = sentAgent()
    expect(original.creation?.placement?.parentTabId).toBe('first')

    expect(await openKind(s, 'agent', { parentTabId: 'second', viewIdentity })).toBe(false)
    expect(mockOpenAgent).toHaveBeenCalledTimes(2)
    expect(toBinary(OpenAgentRequestSchema, sentAgent(1))).toEqual(toBinary(OpenAgentRequestSchema, original))
    s.dispose()
  })

  it.each([false, true])('rechecks a refused parent against the canonical workspace (refresh fails %s)', async (refreshFails) => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'parent', { workerId: 'worker' })
    const local = getLayoutBridge()!.speculativeState()!
    const snapshot = create(LayoutStateSnapshotSchema, {
      userId: s.harness.userId,
      rev: 1n,
      workspaces: [
        create(WorkspaceLayoutSummarySchema, { workspaceId: 'ws', rootNodeId: s.harness.rootTileId }),
      ],
      nodes: [
        create(LayoutNodeRecordSchema, { nodeId: s.harness.rootTileId, workspaceId: 'ws', kind: NodeKind.LEAF }),
      ],
      tabs: [],
    })
    const refused = new ChannelError('rpc', 'The Worker refused this tab placement.', { code: Code.Aborted })
    mockOpenAgent.mockRejectedValueOnce(refused)
    if (refreshFails)
      mockGetLayoutSnapshot.mockRejectedValueOnce(new Error('network unavailable'))
    else
      mockGetLayoutSnapshot.mockResolvedValueOnce({ snapshot })
    const onParentInvalid = vi.fn()
    expect(await openKind(s, 'agent', { parentTabId: 'parent', onParentInvalid })).toBe(false)
    expect(mockGetLayoutSnapshot).toHaveBeenCalledOnce()
    expect(mockGetLayoutSnapshot).toHaveBeenCalledWith({
      workspaceIds: ['ws'],
    })
    expect(local.tabs.parent).toBeDefined()
    if (refreshFails) {
      expect(onParentInvalid).not.toHaveBeenCalled()
      expect(s.onError).toHaveBeenCalledWith(new Error(`${refused.message} The current parent could not be checked.`))
    }
    else {
      expect(onParentInvalid).toHaveBeenCalledExactlyOnceWith('parent')
      expect(s.onError).toHaveBeenCalledExactlyOnceWith(refused)
    }
  })

  it('captures the selected reference and preserves it across an uncertain retry', async () => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'first', { workerId: 'worker', position: 'a' })
    s.publisher.publish(TabType.AGENT, 'last', { workerId: 'worker', position: 'z' })
    s.metadata.patch('first', { workingDir: '/repo' })
    s.selection.setActive(s.view.getAgentTab('first')!)
    const enqueue = vi.spyOn(getLayoutBridge()!, 'enqueue')
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const initial = openKind(s, 'agent')
    await settle()
    const request = sentAgent()
    expect(request.creation?.placement).toMatchObject({
      workspaceId: 'ws',
      destination: { case: 'tileId', value: s.harness.rootTileId },
      insertion: TabInsertion.AFTER,
      relativeTabId: 'first',
    })
    s.selection.setActive(s.view.getAgentTab('last')!)
    held.reject(new ChannelError('transport', 'unknown outcome'))
    expect(await initial).toBe(false)
    mockOpenAgent.mockImplementationOnce((_worker, retry: OpenAgentRequest) => Promise.resolve(s.agentReply(retry, true)))
    expect(await openKind(s, 'agent')).toBe(true)
    expect(sentAgent(1).creation).toEqual(request.creation)
    expect(s.view.forTile(s.harness.rootTileId).map(tab => tab.id)).toEqual(['first', request.creation!.tabId, 'last'])
    expect(enqueue).not.toHaveBeenCalled()
  })

  it('inserts after the requested source even when another tab is active', async () => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'source', { workerId: 'worker', position: 'a' })
    s.publisher.publish(TabType.AGENT, 'active', { workerId: 'other', position: 'z' })
    s.metadata.patch('active', { workingDir: '/repo', gitToplevel: '/wrong' })
    s.metadata.patch('source', { workingDir: '/repo', gitToplevel: '/correct' })
    s.selection.setActive(s.view.getAgentTab('active')!)
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({
      ...s.origin,
      afterTabId: 'source',
      request: {
        sessionSource: { case: 'settingsSourceAgentId', value: 'source' },
      },
    })).toBe(true)
    expect(s.metadata.get(sentAgent().creation!.tabId)?.gitToplevel).toBe('/correct')
    expect(sentAgent().sessionSource).toEqual({ case: 'settingsSourceAgentId', value: 'source' })
    expect(sentAgent().creation?.placement).toMatchObject({ insertion: TabInsertion.AFTER, relativeTabId: 'source' })
  })

  it.each(['agent', 'terminal'] as const)('uses the known checkout when launching %s with Git setup', async (kind) => {
    for (const mode of [
      { case: 'createBranch', value: { name: 'topic' } },
      { case: 'checkoutBranch', value: 'topic' },
      { case: 'useWorktree', value: { selector: { case: 'path', value: '/repo' } } },
    ] as const) {
      const s = setup()
      s.publisher.publish(TabType.AGENT, 'source', { workerId: 'worker' })
      s.metadata.patch('source', { workingDir: '/repo' })
      s.selection.setActive(s.view.getAgentTab('source')!)
      const gitSetup = create(GitSetupSchema, { mode })
      const workingDir = mode.case === 'useWorktree' ? '/main' : '/repo'
      mockFor(kind).mockClear().mockRejectedValueOnce(new ConnectError('refused', Code.InvalidArgument))
      if (kind === 'agent')
        await s.coordinator.openAgent({ ...s.origin, request: { launch: { ...s.request.launch, workingDir, gitSetup } } })
      else
        await s.coordinator.openTerminal({ ...s.origin, request: { workingDir, gitSetup } })
      expect.soft(sentCreation(kind).placement).toMatchObject({ insertion: TabInsertion.AFTER, relativeTabId: 'source', preferRelativeTab: true })
    }
  })

  it('keeps a new worktree launch with a role unanchored on retry', async () => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'source', { workerId: 'worker' })
    s.metadata.patch('source', { workingDir: '/repo' })
    s.selection.setActive(s.view.getAgentTab('source')!)
    const gitSetup = create(GitSetupSchema, { mode: { case: 'createWorktree', value: { branch: 'new' } } })
    const input = { ...s.origin, request: { launch: { ...s.request.launch, gitSetup, roleId: 'reviewer' } } }
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('transport', 'unknown outcome'))
    expect(await s.coordinator.openAgent(input)).toBe(false)
    expect(sentAgent().creation?.placement).toMatchObject({ insertion: TabInsertion.LAST, relativeTabId: '', preferRelativeTab: false })
    mockOpenAgent.mockImplementationOnce((_worker, req) => Promise.resolve(s.agentReply(req, true)))
    expect(await s.coordinator.openAgent(input)).toBe(true)
    expect(sentAgent(1).creation).toEqual(sentAgent().creation)
  })

  it.each([false, true])('places a directory-less browser beside a known viewer only (hydrated %s)', async (hydrated) => {
    const s = setup()
    s.publisher.publish(TabType.BROWSER, 'source', { workerId: 'worker' })
    if (hydrated)
      s.metadata.patch('source', { browserUrl: 'about:blank', hydrated: true })
    s.selection.setActive(s.view.getBrowserTab('source')!)
    mockRegisterPayload.mockRejectedValueOnce(new ConnectError('refused', Code.InvalidArgument))
    await s.coordinator.registerPayload({
      ...s.origin,
      request: { payload: { kind: { case: 'browser', value: { url: 'about:blank' } } } },
    })
    expect(sentCreation('browser').placement).toMatchObject({
      insertion: hydrated ? TabInsertion.AFTER : TabInsertion.LAST,
      relativeTabId: hydrated ? 'source' : '',
      preferRelativeTab: hydrated,
    })
  })

  it.each(['agent', 'terminal', 'file'] as const)('waits for the producer before preparing %s', async (kind) => {
    const s = setup()
    const proof = deferred<bigint>()
    vi.spyOn(s.harness.bridge, 'awaitPlacement').mockReturnValueOnce(proof.promise)
    const onPrepared = vi.fn()
    const draftOrigin = { id: 'draft', tileId: s.harness.rootTileId, isCurrent: () => true, onPrepared }
    const opening = openKind(s, kind, { draftOrigin })
    expect.soft(onPrepared).not.toHaveBeenCalled()
    proof.reject(new Error('The destination tile changed.'))
    expect(await opening).toBe(false)
    expect.soft(onPrepared).not.toHaveBeenCalled()
    expect(mockFor(kind)).not.toHaveBeenCalled()
    expect(s.onError).toHaveBeenCalledOnce()
    mockFor(kind).mockRejectedValueOnce(new ConnectError('refused', Code.InvalidArgument))
    await openKind(s, kind, { draftOrigin })
    expect(mockFor(kind)).toHaveBeenCalledOnce()
    expect(onPrepared).toHaveBeenCalledOnce()
  })

  it('keeps concurrent terminal launches separate by source and joins a repeat from the same tab', async () => {
    const s = setup()
    const first = deferred<unknown>()
    const second = deferred<unknown>()
    mockOpenTerminal.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    for (const id of ['left', 'right']) {
      s.publisher.publish(TabType.TERMINAL, id, { workerId: 'worker' })
      s.metadata.patch(id, { workingDir: '/repo' })
    }
    const open = (afterTabId: string) => openKind(s, 'terminal', { afterTabId })
    const launches = [
      open('left'),
      open('right'),
      open('left'),
    ]
    await settle()
    expect(mockOpenTerminal).toHaveBeenCalledTimes(2)
    const left = sentCreation('terminal')
    const right = sentCreation('terminal', 1)
    expect(left.placement?.relativeTabId).toBe('left')
    expect(right.placement?.relativeTabId).toBe('right')
    expect(left.tabId).not.toBe(right.tabId)

    second.reject(new ChannelError('rpc', 'Rejected', { code: Code.InvalidArgument }))
    s.publisher.publish(TabType.TERMINAL, left.tabId, { workerId: 'worker' })
    first.resolve(replyFor(s, 'terminal'))
    expect(await Promise.all(launches)).toEqual([true, false, true])
  })

  it('requests last insertion without a reference in an empty tile', async () => {
    const s = setup()
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await openKind(s, 'agent')).toBe(true)
    expect(sentCreation('agent').placement).toMatchObject({ insertion: TabInsertion.LAST, relativeTabId: '' })
  })
})

describe('useTabCreation operation transitions', () => {
  it('retains the known workspace after definitive resource rejection', async () => {
    const s = setup()
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('rpc', 'rejected creation', { code: Code.Aborted }))
    const input = { ...s.origin, workspaceId: 'ws-new', request: s.request }
    expect(await s.coordinator.openAgent(input)).toBe(false)
    const first = sentAgent()
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent(input)).toBe(true)
    expect(sentAgent(1).creation!.tabId).not.toBe(first.creation!.tabId)
    expect(sentAgent(1).creation!.placement!.workspaceId).toBe('ws-new')
  })

  it.each(['account', 'aba', 'disposal'] as const)('keeps committed bookkeeping valid after cache retirement until %s', async (ending) => {
    const s = setup()
    let isCurrent: (() => boolean) | undefined
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({
      ...s.origin,
      request: s.request,
      onCommitted: (_publication, current) => { isCurrent = current },
    })).toBe(true)
    await settle()
    expect(isCurrent?.()).toBe(true)
    if (ending === 'disposal') {
      s.dispose()
    }
    else {
      setStorageAccountForTests('other')
      s.setUserId('other')
      if (ending === 'aba') {
        setStorageAccountForTests(s.harness.userId)
        s.setUserId(s.harness.userId)
      }
    }
    expect(isCurrent?.()).toBe(false)
  })
})

describe('useTabCreation operation isolation', () => {
  for (const kind of ['agent', 'terminal', 'file', 'image'] as const) {
    it.each(['close', 'reassignment'] as const)(`ignores a late ${kind} reply after canonical %s`, async (ending) => {
      const s = setup()
      const held = deferred<unknown>()
      const observed = vi.fn()
      const committed = vi.fn()
      mockFor(kind).mockReturnValueOnce(held.promise)
      const result = openKind(s, kind, { onObserved: observed, onCommitted: committed })
      await settle()
      const creation = sentCreation(kind)
      const reply = replyFor(s, kind)
      s.publisher.publish(typeFor(kind), creation.tabId, { workerId: 'worker' })
      if (ending === 'close')
        s.publisher.remove(creation.tabId)
      else
        reassignTabWorker(s.harness, creation.tabId, 'replacement')
      expect(await result).toBe(false)
      s.metadata.patch(creation.tabId, { title: 'Newer title' })
      held.resolve(reply)
      await settle()
      expect(s.metadata.get(creation.tabId)?.title).toBe('Newer title')
      expect(observed).not.toHaveBeenCalled()
      expect(committed).not.toHaveBeenCalled()
    })
  }

  it.each(['transport', 'definitive'] as const)('keeps a synchronous workspace retry after %s failure', async (failure) => {
    const s = setup()
    const transport = holdAgentRetry(failure)
    let retry: Promise<boolean> | undefined
    let retryFinished = false
    const committed = vi.fn()
    const input = { ...s.origin, workspaceId: 'ws-new', request: s.request }
    const onError = vi.fn(() => {
      if (onError.mock.calls.length === 1) {
        retry = s.coordinator.openAgent({ ...input, onError, onCommitted: committed }).then((value) => {
          retryFinished = true
          return value
        })
      }
    })
    expect(await s.coordinator.openAgent({ ...input, onError })).toBe(false)
    await settle()
    expect(onError).toHaveBeenCalledOnce()
    transport.expectRetryIdentity()
    expect(retryFinished).toBe(false)
    transport.held.resolve(s.agentReply(sentAgent(1), true))
    expect(await retry).toBe(true)
    if (failure === 'definitive')
      expect(committed).toHaveBeenCalledOnce()
    else
      expect(committed).not.toHaveBeenCalled()
  })

  it('refuses a missing destination before dispatch and admits a later valid destination', async () => {
    const s = setup()
    const input = { ...s.origin, workspaceId: 'missing', request: s.request }
    expect(await s.coordinator.openAgent(input)).toBe(false)
    expect(mockOpenAgent).not.toHaveBeenCalled()
    expect(s.onError).toHaveBeenCalledOnce()
    seedWorkspace(s.harness, 'missing', 'missing-root')
    s.publisher.publish(TabType.AGENT, 'existing', { workerId: 'worker', workspaceId: 'missing', tileId: 'missing-root' })
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent(input)).toBe(true)
  })

  it('primes the soft-keyboard focus bridge on coarse-pointer terminal opens and cancels it on failure', async () => {
    const originalMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: query === '(pointer: coarse)',
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      onchange: null,
      dispatchEvent: () => false,
    })) as typeof window.matchMedia
    try {
      const s = setup()
      const rpc = deferred<ReturnType<typeof replyFor>>()
      mockOpenTerminal.mockReturnValueOnce(rpc.promise)

      const pending = s.coordinator.openTerminal({
        ...s.origin,
        request: { workingDir: '/repo', cols: 80, rows: 24 },
      })

      // Primed synchronously inside the open gesture while the RPC is still in flight.
      expect(hasPendingSoftKeyboardTransfer()).toBe(true)

      rpc.reject(new ChannelError('rpc', 'failed', { code: Code.InvalidArgument }))
      expect(await pending).toBe(false)
      expect(hasPendingSoftKeyboardTransfer()).toBe(false)

      // Background opens (`select: false`) must not raise the soft keyboard.
      const backgroundRpc = deferred<ReturnType<typeof replyFor>>()
      mockOpenTerminal.mockReturnValueOnce(backgroundRpc.promise)
      const bgPending = s.coordinator.openTerminal({
        ...s.origin,
        select: false,
        request: { workingDir: '/repo', cols: 80, rows: 24 },
      })
      expect(hasPendingSoftKeyboardTransfer()).toBe(false)
      backgroundRpc.reject(new ChannelError('rpc', 'failed', { code: Code.InvalidArgument }))
      expect(await bgPending).toBe(false)

      // Happy path: stays claimable through observation, then releases on the next frame if unclaimed.
      const frames = createManualFrames()
      vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
      vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
      try {
        mockOpenTerminal.mockImplementationOnce(() => {
          s.publisher.publish(TabType.TERMINAL, sentCreation('terminal', 2).tabId, { workerId: 'worker' })
          return replyFor(s, 'terminal', 2)
        })
        expect(await s.coordinator.openTerminal({
          ...s.origin,
          request: { workingDir: '/repo', cols: 80, rows: 24 },
        })).toBe(true)
        expect(hasPendingSoftKeyboardTransfer()).toBe(true)

        frames.runFrames()
        expect(hasPendingSoftKeyboardTransfer()).toBe(false)
      }
      finally {
        vi.unstubAllGlobals()
      }
    }
    finally {
      cancelSoftKeyboardTransfer()
      window.matchMedia = originalMatchMedia
    }
  })
})

describe('draft creation', () => {
  it('releases only a proven refusal, even when both waits end with the same message', () => {
    const code = Code.FailedPrecondition
    expect(isDefinitiveTabCreationError(new ChannelError('rpc', 'stopped', { code }))).toBe(false)
    expect(isDefinitiveTabCreationError(new ChannelError('rpc', 'stopped', { code, reason: RpcErrorReason.TAB_CREATION_REFUSED }))).toBe(true)
    expect(isDefinitiveTabCreationError(new ChannelError('rpc', 'denied', { code: Code.PermissionDenied }))).toBe(true)
    expect(isDefinitiveTabCreationError(new ChannelError('rpc', 'unimplemented', { code: Code.Unimplemented }))).toBe(true)
    expect(isDefinitiveTabCreationError(new ConnectError('not found', Code.NotFound))).toBe(true)
    expect(isDefinitiveTabCreationError(new ConnectError('denied', Code.PermissionDenied))).toBe(true)
    expect(isDefinitiveTabCreationError(new ConnectError('unavailable', Code.Unavailable))).toBe(false)
  })

  it('syncs floatingWindowStore focus when a created tab activates on a floating tile', async () => {
    const setFloatingFocusedTile = vi.fn()
    const harness = installTestLayoutBridge({ workspaceId: 'ws' })
    const floatingTileId = harness.rootTileId
    const floatingWindowStore = {
      getWindowForTile: (tileId: string) => (tileId === floatingTileId
        ? 'win-1'
        : null),
      setFocusedTile: setFloatingFocusedTile,
    }
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores('ws')
    const repoGitStore = createRepoGitStore()
    const [userId] = createSignal<string | undefined>(harness.userId)
    const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | undefined>('ws')
    let coordinator!: ReturnType<typeof useTabCreation>
    createRoot((dispose) => {
      disposers.push(dispose)
      coordinator = useTabCreation({
        ...stores,
        userId,
        state: () => getLayoutBridge()?.speculativeState() ?? null,
        activeWorkspaceId,
        floatingWindowStore: floatingWindowStore as never,
        repoGitStore,
        settingsPendingAxes: () => new Set(),
        selectWorkspace: setActiveWorkspaceId,
        focusEditor: vi.fn(),
      })
    })
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => {
      const id = request.creation!.tabId
      const publication = publisher.publish(TabType.AGENT, id, { workerId: 'worker', workspaceId: 'ws', tileId: floatingTileId })
      return Promise.resolve(create(OpenAgentResponseSchema, {
        agent: create(AgentInfoSchema, {
          id,
          workerId: 'worker',
          workingDir: request.launch!.workingDir,
          agentProvider: request.launch!.agentProvider,
        }),
        publication,
      }))
    })
    expect(await coordinator.openAgent({
      workerId: 'worker',
      workspaceId: 'ws',
      tileId: floatingTileId,
      retryKey: 'float-focus-test',
      onError: vi.fn(),
      request: { launch: { workingDir: '/repo', agentProvider: AgentProvider.CLAUDE_CODE } },
    })).toBe(true)
    expect(setFloatingFocusedTile).toHaveBeenCalledWith('win-1', floatingTileId)
  })

  it('separates equal prompts and retries only the original immutable launch', async () => {
    const s = setup()
    const onPrepared = vi.fn()
    const draft = (id: string) => ({
      ...s.origin,
      request: {
        ...s.request,
        launch: { ...s.request.launch, additionalDirs: ['/second'] },
        initialMessage: 'first',
      },
      draftOrigin: {
        id,
        tileId: s.harness.rootTileId,
        isCurrent: () => true,
        onPrepared,
      },
    })
    mockOpenAgent.mockRejectedValue(new ChannelError('transport', 'lost reply'))
    const first = draft('a')
    const one = s.coordinator.openAgent(first)
    const joined = s.coordinator.openAgent(first)
    const two = s.coordinator.openAgent(draft('b'))
    await Promise.all([one, joined, two])
    expect(mockOpenAgent).toHaveBeenCalledTimes(2)
    expect(onPrepared).toHaveBeenCalledTimes(2)
    expect(sentAgent().initialMessageId).toMatch(ID_FORMAT)
    expect(sentAgent().initialMessageId).not.toBe(sentAgent(1).initialMessageId)
    expect(sentAgent().creation?.tabId).not.toBe(sentAgent(1).creation?.tabId)
    first.request.launch.additionalDirs.push('/changed')
    await onPrepared.mock.calls[0]![3]()
    expect(sentAgent(2)).toEqual(sentAgent())
    expect(sentAgent(2).launch?.additionalDirs).toEqual(['/second'])
  })

  it('ignores an old draft receipt after account replacement in the same coordinator', async () => {
    const s = setup()
    const drafts = createDraftTabStore()
    const draft = drafts.openDraft({ workspaceId: 'ws', tileId: s.harness.rootTileId })
    const held = deferred<unknown>()
    const onCommitted = vi.fn()
    const onObserved = vi.fn()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const completion = s.coordinator.openAgent({
      ...s.origin,
      request: { ...s.request, initialMessage: 'Private account draft' },
      draftOrigin: drafts.originFor(draft),
      onCommitted,
      onObserved,
    })
    await settle()
    const request = sentAgent()
    const response = s.agentReply(request, true)
    expect(draft.preparedTabId).toBe(request.creation?.tabId)
    setStorageAccountForTests('other-account')
    s.setUserId('other-account')
    drafts.clearAccount()
    held.resolve(response)

    expect(await completion).toBe(false)
    await settle()
    expect(drafts.pending()).toEqual([])
    expect(drafts.all()).toEqual([])
    expect(onCommitted).not.toHaveBeenCalled()
    expect(onObserved).not.toHaveBeenCalled()
    expect(s.focusEditor).not.toHaveBeenCalled()
  })

  it.each([true, false])('tracks same-tile focus changes only for a draft launch (%s)', async (isDraft) => {
    let interactionRevision = 0
    const s = setup(undefined, () => interactionRevision)
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const draftOrigin = isDraft
      ? {
          id: 'a',
          tileId: s.harness.rootTileId,
          isCurrent: () => true,
          onPrepared: vi.fn(),
        }
      : undefined
    const completion = s.coordinator.openAgent({
      ...s.origin,
      request: s.request,
      draftOrigin,
    })
    await settle()
    interactionRevision++
    const tabId = sentAgent().creation!.tabId
    held.resolve(s.agentReply(sentAgent(), true))
    expect(await completion).toBe(true)
    expect(s.selection.state.activeByTile[s.harness.rootTileId]).toBe(
      isDraft
        ? undefined
        : `${TabType.AGENT}:${tabId}`,
    )
  })

  it('does not select a late draft launch after leaving and returning to its workspace', async () => {
    const s = setup()
    const held = deferred<unknown>()
    mockOpenAgent.mockReturnValueOnce(held.promise)
    const completion = s.coordinator.openAgent({
      ...s.origin,
      request: s.request,
      draftOrigin: {
        id: 'a',
        tileId: s.harness.rootTileId,
        isCurrent: () => true,
        onPrepared: vi.fn(),
      },
    })
    await settle()
    s.setActiveWorkspaceId('ws-new')
    s.setActiveWorkspaceId('ws')
    held.resolve(s.agentReply(sentAgent(), true))
    expect(await completion).toBe(true)
    expect(s.selection.state.activeByTile[s.harness.rootTileId]).toBeUndefined()
    expect(s.focusEditor).not.toHaveBeenCalled()
  })

  it('anchors before a surviving right neighbor and never focuses a hidden draft', async () => {
    const s = setup()
    s.publisher.publish(TabType.AGENT, 'right', { workerId: 'worker', workspaceId: 'ws', tileId: s.harness.rootTileId })
    s.metadata.patch('right', { workingDir: '/repo' })
    const onObserved = vi.fn()
    mockOpenAgent.mockImplementationOnce((_w, req) => s.agentReply(req, true))
    await s.coordinator.openAgent({
      ...s.origin,
      request: s.request,
      onObserved,
      draftOrigin: {
        id: 'a',
        tileId: s.harness.rootTileId,
        leftId: 'removed',
        rightId: 'right',
        isCurrent: () => false,
        onPrepared: vi.fn(),
      },
    })
    expect(sentAgent().creation?.placement).toMatchObject({ insertion: TabInsertion.BEFORE, relativeTabId: 'right' })
    expect(onObserved).toHaveBeenCalledOnce()
    expect(s.selection.state.activeByTile[s.harness.rootTileId]).toBeUndefined()
    expect(s.focusEditor).not.toHaveBeenCalled()
  })

  it('generates initialMessageId for attachment-only launches, reuses retry identity for identical bytes, distinguishes differing bytes, and keeps requestKey compact on 1 MiB attachments', async () => {
    const s = setup()
    const oneMiBA = new Uint8Array(1024 * 1024)
    oneMiBA[0] = 0x89
    oneMiBA[oneMiBA.length - 1] = 0x01
    const oneMiBB = new Uint8Array(1024 * 1024)
    oneMiBB[0] = 0x89
    oneMiBB[oneMiBB.length - 1] = 0x02

    const reqA = create(OpenAgentRequestSchema, {
      ...s.request,
      initialMessage: '',
      initialAttachments: [
        { filename: 'shot.png', mimeType: 'image/png', data: oneMiBA },
      ],
    })
    const reqB = create(OpenAgentRequestSchema, {
      ...s.request,
      initialMessage: '',
      initialAttachments: [
        { filename: 'shot.png', mimeType: 'image/png', data: oneMiBB },
      ],
    })
    const keyA = agentRequestKey(reqA)
    const keyB = agentRequestKey(reqB)
    expect(keyA.length).toBeLessThan(512)
    expect(keyA).not.toBe(keyB)

    // Fail first attempt with a transport ChannelError so the operation stays in `operations`.
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('transport', 'disconnected'))
    const ok1 = await s.coordinator.openAgent({
      ...s.origin,
      request: {
        ...s.request,
        initialAttachments: [
          { filename: 'shot.png', mimeType: 'image/png', data: oneMiBA },
        ],
      },
    })
    expect(ok1).toBe(false)
    expect(sentAgent(0).initialMessageId).toBeTruthy()
    expect(sentAgent(0).initialAttachments).toHaveLength(1)

    // Retrying with identical bytes reuses the same creation.tabId and initialMessageId.
    mockOpenAgent.mockRejectedValueOnce(new ChannelError('transport', 'disconnected'))
    await s.coordinator.openAgent({
      ...s.origin,
      request: {
        ...s.request,
        initialAttachments: [
          { filename: 'shot.png', mimeType: 'image/png', data: oneMiBA },
        ],
      },
    })
    expect(sentAgent(1).creation?.tabId).toBe(sentAgent(0).creation?.tabId)
    expect(sentAgent(1).initialMessageId).toBe(sentAgent(0).initialMessageId)

    // Retrying with different bytes (same filename/mime/size) allocates a distinct creation.tabId and initialMessageId.
    mockOpenAgent.mockImplementationOnce((_w, req) => s.agentReply(req, true))
    await s.coordinator.openAgent({
      ...s.origin,
      request: {
        ...s.request,
        initialAttachments: [
          { filename: 'shot.png', mimeType: 'image/png', data: oneMiBB },
        ],
      },
    })
    expect(sentAgent(2).creation?.tabId).not.toBe(sentAgent(0).creation?.tabId)
    expect(sentAgent(2).initialMessageId).not.toBe(sentAgent(0).initialMessageId)
  })
})

describe('useTabCreation Worker Open* tile barrier', () => {
  it.each(['agent', 'terminal', 'file'] as const)('awaits bridge.awaitPlacement before dispatching %s RPC', async (kind) => {
    const s = setup()
    const pendingSplit = deferred<LayoutCommandOutcome>()
    s.harness.onCommit = () => pendingSplit.promise
    const newTileId = s.layoutStore.splitTile(s.harness.rootTileId, 'horizontal')!
    expect(s.harness.pendingCommands).toHaveLength(1)

    const barrier = deferred<void>()
    const awaitedTiles: string[] = []
    let expectedRev = 0n
    s.harness.onAwaitPlacement = async (_wsId, tileId, seq) => {
      awaitedTiles.push(tileId)
      expectedRev = BigInt(seq)
      await barrier.promise
      s.harness.ackPending(seq)
      return expectedRev
    }

    const rpcReply = deferred<unknown>()
    mockFor(kind).mockReturnValueOnce(rpcReply.promise)

    const opening = openKind(s, kind, { tileId: newTileId })
    await settle()

    expect(awaitedTiles).toEqual([newTileId])
    expect(mockFor(kind)).not.toHaveBeenCalled()

    barrier.resolve()
    await settle()

    expect(mockFor(kind)).toHaveBeenCalledOnce()
    const creation = sentCreation(kind)
    expect(creation.placement?.destination).toMatchObject({ case: 'tileId', value: newTileId })
    expect(creation.placement?.expectedLeafRev).toBe(expectedRev)
    if (kind === 'agent') {
      rpcReply.resolve(s.agentReply(sentAgent(), true))
    }
    else {
      const publication = s.publisher.publishCreation(typeFor(kind), 'worker', creation)
      rpcReply.resolve(kind === 'terminal'
        ? { terminalId: creation.tabId, title: 'Shell', publication }
        : { publication })
    }
    expect(await opening).toBe(true)
  })

  it('skips awaitPlacement when the target tile is already confirmed', async () => {
    const s = setup()
    const onAwaitPlacement = vi.fn(async () => 1n)
    s.harness.onAwaitPlacement = onAwaitPlacement
    expect(s.harness.bridge.awaitPlacement(s.harness.workspaceId, s.harness.rootTileId)).toBeUndefined()

    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await openKind(s, 'agent')).toBe(true)
    expect(onAwaitPlacement).not.toHaveBeenCalled()
    expect(sentCreation('agent').placement?.expectedLeafRev).toBeUndefined()
    expect(mockOpenAgent).toHaveBeenCalledOnce()
  })

  it('retires the attempt cleanly when awaitPlacement rejects', async () => {
    const s = setup()
    const pendingSplit = deferred<LayoutCommandOutcome>()
    s.harness.onCommit = () => pendingSplit.promise
    const newTileId = s.layoutStore.splitTile(s.harness.rootTileId, 'horizontal')!
    expect(s.harness.pendingCommands).toHaveLength(1)

    const placementError = new Error('The destination tile changed. Review it before launching.')
    s.harness.onAwaitPlacement = async () => {
      throw placementError
    }

    const dialog = {}
    const viewIdentity = () => dialog
    expect(await s.coordinator.openAgent({
      ...s.origin,
      tileId: newTileId,
      viewIdentity,
      request: { ...s.request, title: 'first-attempt' },
    })).toBe(false)
    expect(mockOpenAgent).not.toHaveBeenCalled()
    expect(s.onError).toHaveBeenCalledExactlyOnceWith(placementError)

    // Because placement failure retires the attempt, retrying in the same dialog
    // allocates a fresh attempt and sends the updated request rather than
    // replaying the rejected one.
    s.harness.onAwaitPlacement = undefined
    s.harness.ackPending()
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({
      ...s.origin,
      tileId: newTileId,
      viewIdentity,
      request: { ...s.request, title: 'second-attempt' },
    })).toBe(true)
    expect(mockOpenAgent).toHaveBeenCalledOnce()
    expect(sentAgent().title).toBe('second-attempt')
  })

  it('requests a checkout reveal for a newly created worktree', async () => {
    const onTabActivated = vi.fn()
    const s = setup(undefined, undefined, onTabActivated)
    const gitSetup = create(GitSetupSchema, {
      mode: { case: 'createWorktree', value: { branch: 'feat' } },
    })
    mockOpenTerminal.mockImplementationOnce(() => {
      s.publisher.publish(TabType.TERMINAL, sentCreation('terminal').tabId, { workerId: 'worker' })
      return replyFor(s, 'terminal')
    })
    expect(await s.coordinator.openTerminal({
      ...s.origin,
      request: { workingDir: '/repo', cols: 80, rows: 24, gitSetup },
    })).toBe(true)
    expect(onTabActivated).toHaveBeenCalledWith(expect.objectContaining({ type: TabType.TERMINAL }), 'feat')

    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({ ...s.origin, request: { ...s.request, launch: { ...s.request.launch, gitSetup } } })).toBe(true)
    expect(onTabActivated).toHaveBeenCalledWith(expect.objectContaining({ type: TabType.AGENT }), 'feat')
  })

  it('notifies onTabActivated only when a newly created tab activates', async () => {
    const onTabActivated = vi.fn()
    const s = setup(undefined, undefined, onTabActivated)

    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({ ...s.origin, request: { ...s.request, title: 'active-tab' } })).toBe(true)
    expect(onTabActivated).toHaveBeenCalledTimes(1)
    expect(onTabActivated.mock.calls[0]![0]).toMatchObject({ workspaceId: 'ws', title: 'active-tab' })

    expect(onTabActivated.mock.calls[0]![1]).toBeUndefined()

    // Background opens (select: false) do not activate or request a reveal.
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({ ...s.origin, select: false, request: { ...s.request, title: 'bg-tab' } })).toBe(true)
    expect(onTabActivated).toHaveBeenCalledTimes(1)
  })

  it('activates a newly created tab through selection.setActive and skips it when select is false', async () => {
    const s = setup()
    const setActiveSpy = vi.spyOn(s.selection, 'setActive')

    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({ ...s.origin, request: { ...s.request, title: 'active-tab' } })).toBe(true)
    expect(setActiveSpy).toHaveBeenCalledTimes(1)

    // Background opens (select: false) do not call selection.setActive.
    mockOpenAgent.mockImplementationOnce((_worker, request: OpenAgentRequest) => Promise.resolve(s.agentReply(request, true)))
    expect(await s.coordinator.openAgent({ ...s.origin, select: false, request: { ...s.request, title: 'bg-tab' } })).toBe(true)
    expect(setActiveSpy).toHaveBeenCalledTimes(1)
  })

  it('activates a tab in an empty destination tile when persistence records it before the Worker replies', async () => {
    const s = setup()
    let floatingWindowStore!: ReturnType<typeof createFloatingWindowStore>
    createRoot((dispose) => {
      disposers.push(dispose)
      floatingWindowStore = createFloatingWindowStore({
        placement: s.layoutStore.placement,
        getWorkspaceId: () => 'ws',
        projection: s.projection,
      })
    })
    const existing = s.publisher.publish(TabType.COMPUTER, 'comp-1', { workerId: 'worker', workspaceId: 'ws', tileId: s.harness.rootTileId })
    const compTab = s.view.getById(TabType.COMPUTER, existing.tab!.tabId)!
    s.selection.setActive(compTab)
    s.layoutStore.setFocusedTile(s.harness.rootTileId, 'ws')

    const createdWindow = floatingWindowStore.addWindow({ x: 0.4, y: 0.5, width: 0.5, height: 0.4 })!
    const emptyTileId = createdWindow.tileId

    mockOpenTerminal.mockImplementationOnce(() => {
      const tabId = sentCreation('terminal').tabId
      s.publisher.publish(TabType.TERMINAL, tabId, { workerId: 'worker', workspaceId: 'ws', tileId: emptyTileId })
      // Mirror useTabPersistence backfilling activeByTile when the Hub layout arrives ahead of the RPC reply.
      s.selection.restore('ws', null, { [emptyTileId]: tabKey({ type: TabType.TERMINAL, id: tabId }) })
      return replyFor(s, 'terminal')
    })

    expect(await s.coordinator.openTerminal({
      ...s.origin,
      tileId: emptyTileId,
      request: { title: 'Computer Setup', cols: 80, rows: 24 },
    })).toBe(true)
    expect(s.layoutStore.focusedTileIdFor('ws')).toBe(emptyTileId)
    expect(s.selection.activeKeyForWorkspace('ws')).toBe(tabKey({ type: TabType.TERMINAL, id: sentCreation('terminal').tabId }))
  })
})
