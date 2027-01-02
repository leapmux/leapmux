import type { ClosedTabReopenLauncher, UseClosedTabReopenOpts } from './useClosedTabReopen'
import type { AgentTabCreation, PayloadTabCreation, TerminalTabCreation } from './useTabCreation'
import type { ArtifactGroupTab, ArtifactTab, FileTab, ImageTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearAttachments, draftAttachmentKey, getAttachments } from '~/components/chat/attachments'
import { AgentProvider, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema, ArtifactGroupAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { PublishedTabSchema, TabArtifactViewMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import * as storage from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createClosedTabStore } from '~/stores/closedTabs.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createTabMetadataStore } from '~/stores/tabMetadata.store'
import { testAttachment } from '~/test-support/attachments'
import { installTestLayoutBridge } from '~/test-support/layoutBridge'
import { useClosedTabReopen } from './useClosedTabReopen'

const mockShowInfoToast = vi.fn()
const mockShowWarnToast = vi.fn()
const mockOpenSubagentTab = vi.fn()
const mockOpenAgentRequestOptions = vi.fn()

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: (...args: unknown[]) => mockShowInfoToast(...args),
  showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
}))

vi.mock('./openSubagentTab', () => ({
  openSubagentTab: (...args: unknown[]) => mockOpenSubagentTab(...args),
}))

vi.mock('~/components/chat/providers/registry', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/chat/providers/registry')>()
  return {
    ...actual,
    openAgentRequestOptions: (provider: AgentProvider) => mockOpenAgentRequestOptions(provider),
  }
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((res) => {
    resolve = res
  })
  return { promise, resolve }
}

function createHarness(overrides?: {
  initialTabs?: Tab[]
  liveTiles?: string[]
  floatingTiles?: string[]
  mutatable?: (wsId: string) => boolean
  projected?: (wsId: string) => boolean
  workerOnline?: (workerId: string) => boolean | undefined
  supportsAdditionalDirsOnResume?: (workerId: string, provider: AgentProvider) => boolean
  hasRepositoryRole?: (workerId: string, workingDir: string, roleId: string) => Promise<boolean>
}) {
  const closedTabs = createClosedTabStore()
  const drafts = createDraftTabStore()
  const metadata = createTabMetadataStore()
  const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>('ws-1')
  const wsTabs: Tab[] = [
    ...(overrides?.initialTabs ?? []),
  ]
  const liveTiles = new Set(overrides?.liveTiles ?? ['tile-1'])
  const floatingTiles = new Set(overrides?.floatingTiles ?? [])
  const focusedTiles = new Map<string, string>([
    ['ws-1', overrides?.liveTiles?.[0] ?? 'tile-1'],
  ])
  let endAccountCb: (() => void) | undefined

  const openAgent = vi.fn<(input: AgentTabCreation) => Promise<boolean>>()
  const openTerminal = vi.fn<(input: TerminalTabCreation) => Promise<boolean>>()
  const registerPayload = vi.fn<(input: PayloadTabCreation) => Promise<boolean>>()

  const launcherOpen = vi.fn<ClosedTabReopenLauncher['open']>((mode = 'agent', target = {}, tile, openOpts) => {
    const tileId = tile ?? 'tile-1'
    return drafts.openDraft({
      workspaceId: target.workspaceId ?? 'ws-1',
      tileId,
      mode,
      ...(target.workerId
        ? { workerId: target.workerId }
        : {}),
      ...(target.workingDir !== undefined
        ? { workingDir: target.workingDir }
        : {}),
      ...(target.provider !== undefined
        ? { provider: target.provider }
        : {}),
      ...(target.parentTabId
        ? { parentTabId: target.parentTabId }
        : {}),
    }, [], undefined, openOpts?.select ?? true)
  })

  const setActive = vi.fn()
  const setFocusedTile = vi.fn((tileId: string, wsId?: string) => {
    focusedTiles.set(wsId ?? 'ws-1', tileId)
  })
  const setFloatingFocusedTile = vi.fn()

  const view = {
    forWorkspace: (wsId: string) => wsTabs.filter(t => t.workspaceId === wsId),
    getAgentTab: (id: string) => wsTabs.find(t => t.id === id && t.type === TabType.AGENT),
  } as unknown as UseClosedTabReopenOpts['view']

  const layoutStore = {
    tileOrderFor: (wsId: string) => (wsId === 'ws-1'
      ? [...liveTiles]
      : []),
    focusedTileId: () => focusedTiles.get(activeWorkspaceId() ?? '') ?? null,
    focusedLeafIdFor: (wsId: string) => focusedTiles.get(wsId) ?? null,
    firstLeafIdFor: (wsId: string) => (wsId === 'ws-1'
      ? [...liveTiles][0] ?? null
      : null),
    hasProjectedTreeFor: (wsId: string) => overrides?.projected
      ? overrides.projected(wsId)
      : true,
    setFocusedTile,
  } as unknown as UseClosedTabReopenOpts['layoutStore']

  const floatingWindowStore = {
    getAllTileIdsFor: (wsId: string) => (wsId === 'ws-1'
      ? [...floatingTiles]
      : []),
    getWindowForTile: (tileId: string) => (floatingTiles.has(tileId)
      ? 'win-1'
      : null),
    setFocusedTile: setFloatingFocusedTile,
  } as unknown as NonNullable<UseClosedTabReopenOpts['floatingWindowStore']>

  const selection = {
    setActive,
  } as unknown as UseClosedTabReopenOpts['selection']

  const openSubagentDeps = {
    view,
    layoutStore,
    selection,
    metadata,
    speculativeTabs: () => ({}),
    revealTab: vi.fn(),
  } as unknown as UseClosedTabReopenOpts['openSubagentDeps']

  let reopener!: ReturnType<typeof useClosedTabReopen>
  let dispose!: () => void
  createRoot((d) => {
    dispose = d
    reopener = useClosedTabReopen({
      closedTabs,
      drafts,
      launcher: { open: launcherOpen },
      creation: { openAgent, openTerminal, registerPayload },
      view,
      metadata,
      selection,
      layoutStore,
      floatingWindowStore,
      activeWorkspaceId,
      isWorkspaceMutatable: wsId => (overrides?.mutatable
        ? overrides.mutatable(wsId)
        : true),
      workerOnlineState: workerId => (overrides?.workerOnline
        ? overrides.workerOnline(workerId)
        : true),
      supportsAdditionalDirsOnResume: (w, p) => (overrides?.supportsAdditionalDirsOnResume
        ? overrides.supportsAdditionalDirsOnResume(w, p)
        : false),
      isRoleGone: roleId => roleId === 'gone',
      ...(overrides?.hasRepositoryRole ? { hasRepositoryRole: overrides.hasRepositoryRole } : {}),
      openSubagentDeps,
      onAccountEnd: (fn) => {
        endAccountCb = fn
        return () => {}
      },
    })
  })

  return {
    closedTabs,
    drafts,
    metadata,
    wsTabs,
    liveTiles,
    floatingTiles,
    reopener,
    openAgent,
    openTerminal,
    registerPayload,
    launcherOpen,
    setActive,
    setFocusedTile,
    setActiveWorkspaceId,
    triggerAccountEnd: () => endAccountCb?.(),
    dispose,
  }
}

describe('useClosedTabReopen', () => {
  beforeEach(async () => {
    vi.useFakeTimers()
    await storage.resetBrowserStorageForTests()
    storage.setStorageAccountForTests('user-reopen')
    mockShowInfoToast.mockReset().mockReturnValue(() => {})
    mockShowWarnToast.mockReset()
    mockOpenSubagentTab.mockReset()
    mockOpenAgentRequestOptions.mockReset().mockReturnValue({
      options: { model: 'default-model' },
    })
  })

  afterEach(async () => {
    vi.useRealTimers()
    await storage.resetBrowserStorageForTests()
  })

  it('reopens drafts with attachments, skips welcome drafts, and reopens terminals with shell metadata', async () => {
    const h = createHarness()
    const dismissSpy = vi.fn()
    mockShowInfoToast.mockReturnValue(dismissSpy)

    // Welcome draft (workspaceId: '') is ignored.
    const welcome = h.drafts.openDraft({ workspaceId: '', tileId: 'tile-1', mode: 'agent' })
    h.reopener.recordClosedDraft(structuredClone(unwrap(welcome)), [])
    expect(h.closedTabs.workspaceIds()).toEqual([])

    // Workspace draft with binary attachments and metadata.
    const d = h.drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    const att = testAttachment({ filename: 'att-1.png', mimeType: 'image/png' })
    h.drafts.edit(d.id, {
      prompt: 'Restore me',
      attachments: [
        {
          id: att.id,
          filename: att.filename,
          mimeType: att.mimeType,
          size: att.size,
        },
      ],
    })
    const snapshot = structuredClone(unwrap(h.drafts.get(d.id)!))
    h.drafts.closeDraft(d.id)
    clearAttachments(draftAttachmentKey(d.id))

    h.reopener.recordClosedDraft(snapshot, [att])
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(getAttachments(draftAttachmentKey(d.id))).toEqual([att])
    const restored = h.drafts.get(d.id)
    expect(restored?.forms.agent.prompt).toBe('Restore me')
    expect(restored?.forms.agent.attachments).toHaveLength(1)
    expect(h.drafts.selected('tile-1')?.id).toBe(d.id)
    expect(dismissSpy).toHaveBeenCalled()

    // Terminal with shell and shellStartDir.
    h.openTerminal.mockImplementationOnce(async (input) => {
      input.onObserved?.({
        type: TabType.TERMINAL,
        id: 'term-new',
        workspaceId: 'ws-1',
        parentTabId: '',
      })
      return true
    })
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 'term-old',
        label: 'Build shell',
        workerId: 'w-1',
        workingDir: '/repo',
        shell: '/bin/fish',
        shellStartDir: '/repo/sub',
        title: 'Build shell',
        tileId: 'tile-1',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openTerminal).toHaveBeenCalledWith(expect.objectContaining({
      workerId: 'w-1',
      tileId: 'tile-1',
      select: true,
      request: expect.objectContaining({
        workingDir: '/repo',
        shell: '/bin/fish',
        shellStartDir: '/repo/sub',
        title: 'Build shell',
      }),
    }))
    h.dispose()
  })

  it('resumes agents without scratch flag, restricts additionalDirs on provider capability, and reopens sessionless agents as pre-filled drafts', async () => {
    let allowAdditional = false
    const h = createHarness({
      supportsAdditionalDirsOnResume: () => allowAdditional,
    })
    h.openAgent.mockResolvedValue(true)

    // Retained Scratch agent with empty options and additionalDirs when provider does NOT support additionalDirs on resume.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'agent',
        originalTabId: 'a-1',
        label: 'Scratch Agent',
        workerId: 'w-1',
        workingDir: '/tmp/scratch-1',
        agentProvider: AgentProvider.CLAUDE_CODE,
        title: 'Scratch Agent',
        resumeSessionId: 'sess-1',
        additionalDirs: ['/extra'],
        scratch: true,
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    const call1 = h.openAgent.mock.calls[0]![0]
    expect(call1.request.launch).not.toHaveProperty('scratch')
    expect(call1.request.launch?.workingDir).toBe('/tmp/scratch-1')
    expect(call1.request.sessionSource).toEqual({ case: 'resumeSessionId', value: 'sess-1' })
    expect(call1.request.reopenedAgentId).toBe('a-1')
    expect(call1.request.launch?.options).toEqual({ model: 'default-model' })
    expect(call1.request.launch?.additionalDirs).toBeUndefined()

    // Provider DOES support additionalDirs on resume and explicit options preserved.
    allowAdditional = true
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'agent',
        originalTabId: 'a-2',
        label: 'Codex Agent',
        workerId: 'w-1',
        workingDir: '/repo',
        agentProvider: AgentProvider.CODEX,
        title: 'Codex Agent',
        resumeSessionId: 'sess-2',
        options: { model: 'gpt-5' },
        additionalDirs: ['/extra-1'],
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    const call2 = h.openAgent.mock.calls[1]![0]
    expect(call2.request.launch?.options).toEqual({ model: 'gpt-5' })
    expect(call2.request.launch?.additionalDirs).toEqual(['/extra-1'])
    expect(call2.request.reopenedAgentId).toBe('a-2')

    // Sessionless retained Scratch agent (has workingDir).
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'agent',
        originalTabId: 'a-3',
        label: 'Retained Scratch',
        workerId: 'w-1',
        workingDir: '/tmp/scratch-retained',
        agentProvider: AgentProvider.CLAUDE_CODE,
        title: 'My Title',
        scratch: true,
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    const retainedDraft = h.drafts.all().at(-1)!
    expect(retainedDraft.forms.agent.workingDir).toBe('/tmp/scratch-retained')
    expect(retainedDraft.scratch).toBe(false)
    expect(retainedDraft.forms.agent.directoryChoice).toBe('retained')
    expect(retainedDraft.forms.agent.additionalDirs).toEqual([])
    expect(retainedDraft.forms.agent.lastProvider).toBe(AgentProvider.CLAUDE_CODE)
    expect(retainedDraft.forms.agent.title).toBe('My Title')
    expect(retainedDraft.forms.agent.generatedTitle).toBe(false)

    // Sessionless fresh Scratch agent (no workingDir).
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'agent',
        originalTabId: 'a-4',
        label: 'Fresh Scratch',
        workerId: 'w-1',
        workingDir: '',
        agentProvider: AgentProvider.CODEX,
        title: '',
        scratch: true,
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    const freshDraft = h.drafts.all().at(-1)!
    expect(freshDraft.forms.agent.workingDir).toBe('')
    expect(freshDraft.scratch).toBe(true)
    expect(freshDraft.forms.agent.directoryChoice).toBe('selected')
    expect(freshDraft.forms.agent.lastProvider).toBe(AgentProvider.CODEX)
    h.dispose()
  })

  it('opens an agent again with its role, and without one that somebody deleted', async () => {
    const h = createHarness()
    h.openAgent.mockResolvedValue(true)
    const item = { kind: 'agent', originalTabId: 'a-1', label: 'Agent', workerId: 'w-1', workingDir: '/repo', agentProvider: AgentProvider.CODEX, title: 'Agent' } as const
    h.reopener.recordClosedItems('ws-1', [{ ...item, resumeSessionId: 's1', roleId: 'on-call', withoutWorkspaceMemory: true }], { showUndoToast: false })
    await h.reopener.reopenLast()
    expect(h.openAgent.mock.calls[0]![0].request).toMatchObject({ launch: { roleId: 'on-call', withoutWorkspaceMemory: true }, roleAgent: create(RoleAgentSchema) })
    h.reopener.recordClosedItems('ws-1', [{ ...item, resumeSessionId: 's1', roleId: 'gone' }], { showUndoToast: false })
    await h.reopener.reopenLast()
    expect(h.openAgent.mock.calls[1]![0].request.launch).not.toHaveProperty('roleId')
    expect(h.openAgent.mock.calls[1]![0].request.launch).not.toHaveProperty('withoutWorkspaceMemory')
    // Without a session, the launcher opens with both.
    h.reopener.recordClosedItems('ws-1', [{ ...item, roleId: 'on-call', withoutWorkspaceMemory: true }], { showUndoToast: false })
    await h.reopener.reopenLast()
    expect(h.drafts.all().at(-1)!.forms.agent).toMatchObject({ roleId: 'on-call', withoutWorkspaceMemory: true })
    h.dispose()
  })

  it('checks repository roles against the folder before reopening and sends an empty role_agent', async () => {
    const present = new Set(['repository:Release notes'])
    const h = createHarness({
      hasRepositoryRole: async (_workerId, _workingDir, roleId) => present.has(roleId),
    })
    h.openAgent.mockResolvedValue(true)
    const item = { kind: 'agent', originalTabId: 'a-repo', label: 'Notes', workerId: 'w-1', workingDir: '/repo/payments-api', agentProvider: AgentProvider.CODEX, title: 'Notes', resumeSessionId: 's-repo' } as const

    h.reopener.recordClosedItems('ws-1', [{ ...item, roleId: 'repository:Release notes' }], { showUndoToast: false })
    await h.reopener.reopenLast()
    expect(h.openAgent.mock.calls[0]![0].request).toMatchObject({
      launch: { roleId: 'repository:Release notes' },
      roleAgent: create(RoleAgentSchema),
    })

    present.clear()
    h.reopener.recordClosedItems('ws-1', [{ ...item, originalTabId: 'a-repo-2', roleId: 'repository:Release notes' }], { showUndoToast: false })
    await h.reopener.reopenLast()
    expect(h.openAgent.mock.calls[1]![0].request.launch).not.toHaveProperty('roleId')
    expect(h.openAgent.mock.calls[1]![0].request).not.toHaveProperty('roleAgent')
    h.dispose()
  })

  it('reopens subagent, browser, file, image, artifact, and artifact group tabs and deduplicates open viewers', async () => {
    const existingFile: FileTab = {
      type: TabType.FILE,
      id: 'file-open',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      filePath: '/repo/open.ts',
      tileId: 'tile-1',
    }
    const existingArtifact: ArtifactTab = {
      type: TabType.ARTIFACT,
      id: 'art-open',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      tileId: 'tile-1',
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'aid-open', revisionId: 'rev-open' },
        source: {
          reference: { case: 'tabId', value: 'art-open' },
        },
      }),
    }
    const existingGroup: ArtifactGroupTab = {
      type: TabType.ARTIFACT_GROUP,
      id: 'group-open',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      tileId: 'tile-1',
      artifactGroupAddress: create(ArtifactGroupAddressSchema, {
        ref: { groupId: 'gid-open' },
        source: { reference: { case: 'tabId', value: 'group-open' } },
      }),
    }
    const rootAgent: Tab = {
      type: TabType.AGENT,
      id: 'root-1',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      parentTabId: '',
    }
    const h = createHarness({
      initialTabs: [existingFile, existingArtifact, existingGroup, rootAgent],
    })
    mockOpenSubagentTab.mockResolvedValue('opened')
    h.registerPayload.mockResolvedValue(true)

    // Subagent with live root.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'subagent',
        originalTabId: 'sub-1',
        label: 'Sub',
        childAgentId: 'sub-1',
        parentAgentId: 'root-1',
        rootAgentId: 'root-1',
        title: 'Sub',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(mockOpenSubagentTab).toHaveBeenCalledWith(expect.anything(), {
      childAgentId: 'sub-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      title: 'Sub',
    })

    // Subagent whose parent is closed warns and drops from stack.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'subagent',
        originalTabId: 'sub-dead',
        label: 'Orphan',
        childAgentId: 'sub-dead',
        rootAgentId: 'closed-root',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot reopen subagent tab because its parent agent is closed.')
    expect(h.closedTabs.hasClosedTabs('ws-1')).toBe(false)

    // Browser + Image + File (new with canonical presentation) + File (dedup).
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'browser',
        originalTabId: 'b-1',
        label: 'example.com',
        workerId: 'w-1',
        workingDir: '/repo',
        url: 'https://example.com',
        networkWorkerId: 'w-2',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload.mock.calls.at(-1)![0].request.payload?.kind).toEqual({
      case: 'browser',
      value: { url: 'https://example.com', boundAgentId: '', networkWorkerId: 'w-2' },
    })

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'computer',
        originalTabId: 'c-1',
        label: 'Computer',
        workerId: 'w-1',
        mode: ComputerSessionMode.VIRTUAL,
        displayId: 'display-2',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload.mock.calls.at(-1)![0].request.payload).toEqual({
      kind: {
        case: 'computer',
        value: { workerId: 'w-1', mode: ComputerSessionMode.VIRTUAL, displayId: 'display-2', boundAgentId: '' },
      },
    })

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'image',
        originalTabId: 'i-1',
        label: 'shot.png',
        workerId: 'w-1',
        title: 'shot.png',
        imageAgentId: 'root-1',
        imageSeq: '123',
        imageIndex: 2,
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload.mock.calls.at(-1)![0].request.payload?.kind).toEqual({
      case: 'image',
      value: {
        agentId: 'root-1',
        seq: 123n,
        imageIndex: 2,
        title: 'shot.png',
      },
    })

    // File deduplication focuses existing open tab.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'file',
        originalTabId: 'f-dup',
        label: 'open.ts',
        workerId: 'w-1',
        workingDir: '/repo',
        filePath: '/repo/open.ts',
      },
    ], { showUndoToast: false })
    const registerCountBefore = h.registerPayload.mock.calls.length
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload).toHaveBeenCalledTimes(registerCountBefore)
    expect(h.setActive).toHaveBeenCalledWith(existingFile)

    // New File passes canonical TabPresentation.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'file',
        originalTabId: 'f-new',
        label: 'README.md',
        workerId: 'w-1',
        workingDir: '/repo',
        filePath: '/repo/README.md',
        fileViewMode: 'unified-diff',
        fileDiffBase: 'head-vs-working',
        displayMode: 'split',
        fileOpenSource: 'changed',
        fileBaseRef: 'refs/heads/release/1.4',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload.mock.calls.at(-1)![0]).toMatchObject({
      fileOpenSource: 'changed',
      presentation: {
        fileViewMode: TabFileViewMode.UNIFIED_DIFF,
        fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING,
        displayMode: TabDisplayMode.SPLIT,
      },
      request: {
        payload: {
          workingDir: '/repo',
          kind: { case: 'file', value: { filePath: '/repo/README.md', baseRef: 'refs/heads/release/1.4' } },
        },
      },
    })

    // Existing Artifact focuses and emits SetTabPresentationCommand in active workspaces.
    const harness = installTestLayoutBridge({ workspaceId: 'ws-1', rootTileId: 'tile-1' })
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'artifact',
        originalTabId: 'art-dup',
        label: 'Open Art',
        workerId: 'w-1',
        artifactId: 'aid-open',
        revisionId: 'rev-open',
        artifactViewMode: 'compare',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.setActive).toHaveBeenCalledWith(existingArtifact)
    const artPresCmd = harness.submittedCommands.find(c => c.kind.case === 'setTabPresentation')
    expect(artPresCmd?.kind.case).toBe('setTabPresentation')
    if (artPresCmd?.kind.case === 'setTabPresentation') {
      expect(artPresCmd.kind.value.tab?.tabId).toBe('art-open')
      expect(artPresCmd.kind.value.artifactViewMode).toBe(TabArtifactViewMode.COMPARE)
    }
    expect(h.metadata.get('art-open')?.artifactViewMode).toBeUndefined()
    harness.dispose()

    // New Artifact uses library source and hydrates tabId source in onCommitted without clobbering existing address.
    h.registerPayload.mockImplementationOnce(async (input) => {
      const pub = create(PublishedTabSchema, {
        tab: { tabId: 'art-new-1' },
      })
      input.onCommitted?.(pub, () => true)
      return true
    })
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'artifact',
        originalTabId: 'art-old',
        label: 'Plan',
        workerId: 'w-1',
        artifactId: 'aid-1',
        revisionId: 'rev-1',
        artifactViewMode: 'source',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    const artCall = h.registerPayload.mock.calls.at(-1)![0]
    const artPayload = artCall.request.payload?.kind
    expect(artPayload?.case).toBe('artifact')
    if (artPayload?.case === 'artifact')
      expect(artPayload.value.source?.reference).toEqual({ case: 'library', value: true })
    expect(artCall.presentation?.artifactViewMode).toBe(TabArtifactViewMode.SOURCE)
    expect(h.metadata.get('art-new-1')?.hydrated).toBe(true)
    expect(h.metadata.get('art-new-1')?.artifactAddress?.source?.reference).toEqual({ case: 'tabId', value: 'art-new-1' })

    // Already-hydrated artifactAddress is not clobbered by onCommitted.
    const preHydrated = create(ArtifactAddressSchema, {
      ref: { artifactId: 'aid-2', revisionId: 'rev-2' },
      source: {
        reference: { case: 'tabId', value: 'custom-source' },
      },
    })
    h.metadata.patch('art-new-2', { artifactAddress: preHydrated })
    h.registerPayload.mockImplementationOnce(async (input) => {
      const pub = create(PublishedTabSchema, {
        tab: { tabId: 'art-new-2' },
      })
      input.onCommitted?.(pub, () => true)
      return true
    })
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'artifact',
        originalTabId: 'art-old-2',
        label: 'Plan 2',
        workerId: 'w-1',
        artifactId: 'aid-2',
        revisionId: 'rev-2',
        artifactViewMode: 'data',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload.mock.calls.at(-1)![0].presentation?.artifactViewMode).toBe(TabArtifactViewMode.DATA)
    expect(h.metadata.get('art-new-2')?.artifactAddress?.source?.reference).toEqual({ case: 'tabId', value: 'custom-source' })

    // A group opens from the library, then the open tab answers a second reopen.
    const closedGroup = {
      kind: 'artifactGroup',
      originalTabId: 'group-old',
      label: 'Checkout',
      workerId: 'w-1',
      groupId: 'gid-1',
    } as const
    h.registerPayload.mockImplementationOnce(async (input) => {
      input.onCommitted?.(create(PublishedTabSchema, { tab: { tabId: 'group-new' } }), () => true)
      return true
    })
    h.reopener.recordClosedItems('ws-1', [closedGroup], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload.mock.calls.at(-1)![0].request.payload).toMatchObject({
      kind: { case: 'artifactGroup', value: { ref: { groupId: 'gid-1' }, source: { reference: { case: 'library', value: true } } } },
    })
    expect(h.metadata.get('group-new')?.artifactGroupAddress?.source?.reference).toEqual({ case: 'tabId', value: 'group-new' })

    const registrations = h.registerPayload.mock.calls.length
    h.reopener.recordClosedItems('ws-1', [{ ...closedGroup, groupId: 'gid-open' }], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload).toHaveBeenCalledTimes(registrations)
    expect(h.setActive).toHaveBeenCalledWith(existingGroup)
    h.dispose()
  })

  describe.each([
    ['artifacts', TabType.ARTIFACTS, 'artifactLibrary'],
    ['usage', TabType.USAGE, 'usage'],
    ['sideChats', TabType.SIDE_CHATS, 'sideChats'],
    ['memory', TabType.MEMORY, 'memory'],
    ['overview', TabType.OVERVIEW, 'overview'],
  ] as const)('the tab %s, which exists once in a workspace', (kind, type, payloadCase) => {
    const closed = { kind, originalTabId: 'old', label: 'Old', workerId: 'w-1', workingDir: '/repo' }

    it('opens again without a parent', async () => {
      const h = createHarness()
      h.registerPayload.mockResolvedValue(true)
      h.reopener.recordClosedItems('ws-1', [closed], { showUndoToast: false })
      expect(await h.reopener.reopenLast()).toBe(true)
      expect(h.registerPayload).toHaveBeenCalledOnce()
      const input = h.registerPayload.mock.calls[0]![0]
      expect(input.request.payload?.kind?.case).toBe(payloadCase)
      if (kind === 'memory' || kind === 'overview')
        expect(input.request.payload?.workingDir).toBeUndefined()
      else
        expect(input.request.payload?.workingDir).toBe('/repo')
      expect(input).not.toHaveProperty('parentTabId')
      h.dispose()
    })

    it('shows the open tab instead', async () => {
      const open = { type, id: 'open', workspaceId: 'ws-1', workerId: 'w-1', tileId: 'tile-1' } as Tab
      const h = createHarness({ initialTabs: [open] })
      h.reopener.recordClosedItems('ws-1', [closed], { showUndoToast: false })
      expect(await h.reopener.reopenLast()).toBe(true)
      expect(h.registerPayload).not.toHaveBeenCalled()
      expect(h.setActive).toHaveBeenCalledWith(open)
      h.dispose()
    })
  })

  it('reopens the requested attempt even when another transcript is already open', async () => {
    const open: Tab = { type: TabType.PREVIOUS_ATTEMPT, id: 'viewer', attemptAgentId: 'other', workspaceId: 'ws-1', workerId: 'w-1' }
    const h = createHarness({ initialTabs: [open] })
    h.registerPayload.mockResolvedValue(true)
    const item = { kind: 'previousAttempt' as const, originalTabId: 'old', label: 'Old', targetId: 'first', workerId: 'w-1' }
    h.reopener.recordClosedItems('ws-1', [item], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload.mock.calls[0]![0].request.payload?.kind).toEqual({ case: 'previousAttempt', value: { agentId: 'first' } })
    h.reopener.recordClosedItems('ws-1', [{ ...item, targetId: 'other' }], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload).toHaveBeenCalledOnce()
    expect(h.setActive).toHaveBeenCalledWith(open)
    h.dispose()
  })

  it('remaps parent IDs across subtree restores, selects only the first succeeded tab, and omits invalid parents', async () => {
    const h = createHarness()
    h.openAgent.mockImplementationOnce(async (input) => {
      input.onObserved?.({
        type: TabType.AGENT,
        id: 'agent-new',
        workspaceId: 'ws-1',
        parentTabId: '',
      })
      return true
    })
    h.openTerminal.mockResolvedValue(true)
    h.registerPayload.mockResolvedValue(true)

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'agent',
        originalTabId: 'agent-old',
        label: 'Parent',
        workerId: 'w-1',
        workingDir: '/repo',
        agentProvider: AgentProvider.CLAUDE_CODE,
        title: 'Parent',
        resumeSessionId: 'sess-p',
      },
      {
        kind: 'terminal',
        originalTabId: 'term-old',
        label: 'Child Term',
        workerId: 'w-1',
        workingDir: '/repo',
        shell: '/bin/zsh',
        shellStartDir: '/repo',
        title: 'Child Term',
        parentTabId: 'agent-old',
      },
      {
        kind: 'artifact',
        originalTabId: 'art-old',
        label: 'Child Art',
        workerId: 'w-1',
        artifactId: 'aid',
        revisionId: 'rev',
        parentTabId: 'agent-old',
      },
    ], { showUndoToast: false })

    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openAgent.mock.calls[0]![0].select).toBe(true)
    expect(h.openTerminal.mock.calls[0]![0]).toMatchObject({ parentTabId: 'agent-new', select: false })
    expect(h.registerPayload.mock.calls[0]![0]).toMatchObject({ parentTabId: 'agent-new', select: false })

    // Sessionless parent reopens as a draft (not in remappedIds), so child falls back to top-level.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'agent',
        originalTabId: 'sessionless-parent',
        label: 'Unstarted',
        workerId: 'w-1',
        workingDir: '/repo',
        agentProvider: AgentProvider.CLAUDE_CODE,
        title: 'Unstarted',
      },
      {
        kind: 'terminal',
        originalTabId: 'orphan-child',
        label: 'Child',
        workerId: 'w-1',
        workingDir: '/repo',
        shell: '',
        shellStartDir: '',
        title: 'Child',
        parentTabId: 'sessionless-parent',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openTerminal.mock.calls[1]![0].parentTabId).toBeUndefined()
    h.dispose()
  })

  it('omits deleted tileId for live tabs and relocates drafts with stale tiles', async () => {
    const h = createHarness({
      liveTiles: ['tile-live'],
    })
    h.openTerminal.mockResolvedValue(true)
    h.registerPayload.mockResolvedValue(true)

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-stale',
        label: 'Stale Term',
        workerId: 'w-1',
        workingDir: '/repo',
        shell: '',
        shellStartDir: '',
        title: 'Stale Term',
        tileId: 'tile-deleted',
      },
      {
        kind: 'artifact',
        originalTabId: 'a-stale',
        label: 'Stale Art',
        workerId: 'w-1',
        artifactId: 'aid',
        revisionId: 'rev',
        tileId: 'tile-deleted',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect('tileId' in h.openTerminal.mock.calls[0]![0]).toBe(false)
    expect('tileId' in h.registerPayload.mock.calls[0]![0]).toBe(false)

    // Draft with deleted tileId relocates to live tile and clears leftId/rightId.
    const d = h.drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-deleted', mode: 'agent' })
    const snap = structuredClone(unwrap(d))
    snap.leftId = 'stale-left'
    snap.rightId = 'stale-right'
    h.drafts.closeDraft(d.id)
    h.reopener.recordClosedDraft(snap, [])
    expect(await h.reopener.reopenLast()).toBe(true)
    const restored = h.drafts.get(d.id)!
    expect(restored.tileId).toBe('tile-live')
    expect(restored.leftId).toBeUndefined()
    expect(restored.rightId).toBeUndefined()
    h.dispose()
  })

  it('manages single-slot Undo toast replacement, Undo action, expiry, and lifecycle dismissal', async () => {
    const h = createHarness()
    const dismissA = vi.fn()
    const dismissB = vi.fn()
    mockShowInfoToast
      .mockReturnValueOnce(dismissA)
      .mockReturnValueOnce(dismissB)
    h.openTerminal.mockResolvedValue(true)

    // Empty items or showUndoToast: false show no toast.
    h.reopener.recordClosedItems('ws-1', [], { showUndoToast: true })
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-silent',
        label: 'Silent',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Silent',
      },
    ], { showUndoToast: false })
    expect(mockShowInfoToast).not.toHaveBeenCalled()

    // Close A then B: toast A is dismissed and replaced by toast B.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-a',
        label: 'Tab A',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Tab A',
      },
    ], { showUndoToast: true })
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-b',
        label: 'Tab B',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Tab B',
      },
    ], { showUndoToast: true })
    expect(dismissA).toHaveBeenCalledOnce()
    expect(mockShowInfoToast).toHaveBeenLastCalledWith(
      'Closed Tab B',
      expect.objectContaining({ label: 'Undo' }),
      expect.objectContaining({ durationMs: 5000 }),
    )

    // Clicking Undo on toast B reopens Tab B only and dismisses toast B immediately.
    const toastBAction = mockShowInfoToast.mock.calls[1]![1] as { run: () => void }
    toastBAction.run()
    await Promise.resolve()
    await Promise.resolve()
    expect(dismissB).toHaveBeenCalledOnce()
    expect(h.openTerminal).toHaveBeenCalledOnce()
    expect(h.openTerminal.mock.calls[0]![0].request.title).toBe('Tab B')
    expect(h.closedTabs.peek('ws-1')?.label).toBe('Tab A')

    // Waiting past the 5s Undo toast duration keeps the entry on the stack so it still reopens.
    const dismissExpire = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismissExpire)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-exp',
        label: 'Expiring Tab',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Expiring Tab',
      },
    ], { showUndoToast: true })
    const expireOpts = mockShowInfoToast.mock.calls.at(-1)![2] as { durationMs?: number, onDismiss?: () => void }
    expect(expireOpts.durationMs).toBe(5000)
    await vi.advanceTimersByTimeAsync(5001)
    expect(h.closedTabs.peek('ws-1')?.label).toBe('Expiring Tab')
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openTerminal.mock.calls.at(-1)![0].request.title).toBe('Expiring Tab')

    // Manual close-button dismissal (onDismiss) clears the active toast handle without dropping the entry.
    const dismissManual = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismissManual)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-manual-dismiss',
        label: 'Manual Dismiss Tab',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Manual Dismiss Tab',
      },
    ], { showUndoToast: true })
    const manualOpts = mockShowInfoToast.mock.calls.at(-1)![2] as { onDismiss?: () => void }
    manualOpts.onDismiss?.()
    expect(h.closedTabs.peek('ws-1')?.label).toBe('Manual Dismiss Tab')
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openTerminal.mock.calls.at(-1)![0].request.title).toBe('Manual Dismiss Tab')
    // Already dismissed manually, so reopening does not invoke the stale dismiss handle.
    expect(dismissManual).not.toHaveBeenCalled()

    // Calling reopenLast while an Undo toast is active dismisses the active toast immediately.
    const dismissReopenLast = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismissReopenLast)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-rl',
        label: 'ReopenLast Tab',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'ReopenLast Tab',
      },
    ], { showUndoToast: true })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(dismissReopenLast).toHaveBeenCalledOnce()

    // Lifecycle triggers dismiss active toast (workspace switch, account end, storage account change).
    const dismissC = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismissC)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-c',
        label: 'Tab C',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Tab C',
      },
    ], { showUndoToast: true })
    h.setActiveWorkspaceId('ws-2')
    expect(dismissC).toHaveBeenCalledOnce()

    const dismissD = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismissD)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-d',
        label: 'Tab D',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Tab D',
      },
    ], { showUndoToast: true })
    h.triggerAccountEnd()
    expect(dismissD).toHaveBeenCalledOnce()

    const dismissE = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismissE)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-e',
        label: 'Tab E',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Tab E',
      },
    ], { showUndoToast: true })
    storage.setStorageAccountForTests('user-other')
    expect(dismissE).toHaveBeenCalledOnce()
    h.dispose()
  })

  it('enforces workspace/worker/concurrency guards, pushes back retryable failures with remapped parents, and drops only failing non-retryable items', async () => {
    let mutatable = false
    let projected = true
    let workerOnline: boolean | undefined = true
    const rootTab: Tab = {
      type: TabType.AGENT,
      id: 'root-live',
      workspaceId: 'ws-1',
      workerId: 'w-sub',
      parentTabId: '',
    }
    const h = createHarness({
      initialTabs: [rootTab],
      mutatable: () => mutatable,
      projected: () => projected,
      workerOnline: () => workerOnline,
    })

    // Empty stack returns false without popping.
    mutatable = true
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(h.closedTabs.count('ws-1')).toBe(0)

    mutatable = false
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-1',
        label: 'Shell',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Shell',
      },
    ], { showUndoToast: false })

    // Archived / unprojected guards and missing entryId return false without popping.
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(h.closedTabs.count('ws-1')).toBe(1)

    mutatable = true
    projected = false
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(h.closedTabs.count('ws-1')).toBe(1)

    projected = true
    expect(await h.reopener.reopenEntry('ws-1', 'missing-entry')).toBe(false)
    expect(h.closedTabs.count('ws-1')).toBe(1)

    // Offline Worker warns without popping (including for subagent's parent Worker), while draft still reopens offline.
    projected = true
    workerOnline = false
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot reopen tab while its Worker is offline.')
    expect(h.closedTabs.count('ws-1')).toBe(1)

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'subagent',
        originalTabId: 'sub-1',
        label: 'Sub',
        childAgentId: 'sub-1',
        rootAgentId: 'root-live',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(h.closedTabs.count('ws-1')).toBe(2)

    // Draft still reopens while Worker is offline.
    const d = h.drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    const snap = structuredClone(unwrap(d))
    h.drafts.closeDraft(d.id)
    h.reopener.recordClosedDraft(snap, [])
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.drafts.get(d.id)).toBeDefined()

    // Clear stack and test concurrency lock.
    workerOnline = true
    h.closedTabs.deleteWorkspace('ws-1')
    const gate = deferred<boolean>()
    h.openTerminal.mockReturnValueOnce(gate.promise)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-first',
        label: 'First',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'First',
      },
    ], { showUndoToast: false })
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-second',
        label: 'Second',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Second',
      },
    ], { showUndoToast: false })
    const p1 = h.reopener.reopenLast()
    const p2 = h.reopener.reopenLast()
    expect(await p2).toBe(false)
    gate.resolve(true)
    expect(await p1).toBe(true)
    expect(h.closedTabs.count('ws-1')).toBe(1)

    // Retryable failures push back remaining slice with remapped parentTabId and reuse exact retryKey;
    // retry populates remappedIds via onObserved even if onCommitted belonged to the first attempt.
    h.closedTabs.deleteWorkspace('ws-1')
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'agent',
        originalTabId: 'p-old',
        label: 'Parent',
        workerId: 'w-1',
        workingDir: '/r',
        agentProvider: AgentProvider.CLAUDE_CODE,
        title: 'Parent',
        resumeSessionId: 'sess-p',
      },
      {
        kind: 'terminal',
        originalTabId: 'c-old',
        label: 'Child',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Child',
        parentTabId: 'p-old',
      },
    ], { showUndoToast: false })

    const retryEntryId = h.closedTabs.peek('ws-1')!.id

    // Attempt 1: Parent fails with ConnectError(Code.Unknown) (retryable).
    const retryableErr = new ConnectError('fetch failed', Code.Unknown)
    h.openAgent.mockImplementationOnce(async (input) => {
      input.onError(retryableErr)
      return false
    })
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot reopen tab', retryableErr)
    expect(h.closedTabs.count('ws-1')).toBe(1)
    const firstRetryKey = h.openAgent.mock.calls.at(-1)![0].retryKey
    expect(firstRetryKey).toBe(`reopen:${retryEntryId}:p-old`)

    // Exercise remaining retryable error classifications: transport, client, rpc Internal, ConnectError Unavailable.
    for (const err of [
      new ChannelError('transport', 'socket dropped'),
      new ChannelError('client', 'channel closing'),
      new ChannelError('rpc', 'transient internal', { code: Code.Internal }),
      new ConnectError('unavailable', Code.Unavailable),
    ]) {
      mockShowWarnToast.mockClear()
      h.openAgent.mockImplementationOnce(async (input) => {
        input.onError(err)
        return false
      })
      expect(await h.reopener.reopenLast()).toBe(false)
      expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot reopen tab', err)
      expect(h.closedTabs.count('ws-1')).toBe(1)
      expect(h.openAgent.mock.calls.at(-1)![0].retryKey).toBe(firstRetryKey)
    }

    // Attempt 2: Parent succeeds via onObserved (simulating prepareAttempt keeping stale onCommitted),
    // Child fails retryably with ChannelError(FailedPrecondition without TAB_CREATION_REFUSED).
    const precondRetryErr = new ChannelError('rpc', 'not ready', { code: Code.FailedPrecondition })
    h.openAgent.mockImplementationOnce(async (input) => {
      input.onObserved?.({
        type: TabType.AGENT,
        id: 'p-remapped',
        workspaceId: 'ws-1',
        parentTabId: '',
      })
      return true
    })
    h.openTerminal.mockImplementationOnce(async (input) => {
      input.onError(precondRetryErr)
      return false
    })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openAgent.mock.calls.at(-1)![0].retryKey).toBe(firstRetryKey)
    expect(h.closedTabs.peek('ws-1')?.items).toHaveLength(1)
    expect(h.closedTabs.peek('ws-1')?.items[0]).toMatchObject({
      kind: 'terminal',
      originalTabId: 'c-old',
      parentTabId: 'p-remapped',
    })
    const childRetryKey = h.openTerminal.mock.calls.at(-1)![0].retryKey
    expect(childRetryKey).toBe(`reopen:${retryEntryId}:c-old`)

    // Attempt 3: Child retries with same retryKey and remapped parentTabId (with parent live in workspace).
    h.wsTabs.push({
      type: TabType.AGENT,
      id: 'p-remapped',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      parentTabId: '',
    })
    h.openTerminal.mockResolvedValueOnce(true)
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openTerminal.mock.calls.at(-1)![0].retryKey).toBe(childRetryKey)
    expect(h.openTerminal.mock.calls.at(-1)![0].parentTabId).toBe('p-remapped')
    expect(h.closedTabs.hasClosedTabs('ws-1')).toBe(false)

    // Non-retryable failure (TAB_CREATION_REFUSED or ConnectError(NotFound)) warns, drops failing item,
    // continues restoring remaining healthy items with select: true on the first item that succeeds,
    // and leaves the next stack entry underneath reachable.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-underneath',
        label: 'Underneath',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Underneath',
      },
    ], { showUndoToast: false })
    const refusedErr = new ChannelError('rpc', 'refused', {
      code: Code.FailedPrecondition,
      reason: RpcErrorReason.TAB_CREATION_REFUSED,
    })
    const notFoundErr = new ConnectError('not found', Code.NotFound)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-fail-1',
        label: 'Refused',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Refused',
      },
      {
        kind: 'terminal',
        originalTabId: 't-fail-2',
        label: 'Missing Worker',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Missing Worker',
      },
      {
        kind: 'terminal',
        originalTabId: 't-ok',
        label: 'Healthy',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Healthy',
      },
    ], { showUndoToast: false })
    mockShowWarnToast.mockClear()
    h.openTerminal
      .mockImplementationOnce(async (input) => {
        input.onError(refusedErr)
        return false
      })
      .mockImplementationOnce(async (input) => {
        input.onError(notFoundErr)
        return false
      })
      .mockResolvedValueOnce(true)

    expect(await h.reopener.reopenLast()).toBe(true)
    expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot reopen tab', refusedErr)
    expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot reopen tab', notFoundErr)
    expect(h.openTerminal.mock.calls.at(-1)![0].select).toBe(true)
    expect(h.closedTabs.peek('ws-1')?.label).toBe('Underneath')
    h.openTerminal.mockResolvedValueOnce(true)
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openTerminal.mock.calls.at(-1)![0].request.title).toBe('Underneath')
    expect(h.closedTabs.hasClosedTabs('ws-1')).toBe(false)

    // clearAccount() bumping generation mid-multi-item restore stops cleanly without pushing back.
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-gen-1',
        label: 'Gen 1',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Gen 1',
      },
      {
        kind: 'terminal',
        originalTabId: 't-gen-2',
        label: 'Gen 2',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Gen 2',
      },
    ], { showUndoToast: false })
    const callsBeforeGen = h.openTerminal.mock.calls.length
    h.openTerminal.mockImplementationOnce(async (input) => {
      h.closedTabs.clearAccount()
      input.onError(new ChannelError('transport', 'disconnected'))
      return false
    })
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(h.openTerminal).toHaveBeenCalledTimes(callsBeforeGen + 1)
    expect(h.closedTabs.workspaceIds()).toEqual([])
    h.dispose()
  })

  it('exposes reactive canReopen and imperative dismissUndoToast helpers', () => {
    let mutatable = true
    let projected = true
    const h = createHarness({
      mutatable: () => mutatable,
      projected: () => projected,
    })

    expect(h.reopener.canReopen()).toBe(false)
    const dismissSpy = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismissSpy)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-can',
        label: 'Shell',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Shell',
      },
    ], { showUndoToast: true })

    expect(h.reopener.canReopen()).toBe(true)
    expect(h.reopener.canReopen('ws-2')).toBe(false)
    mutatable = false
    expect(h.reopener.canReopen('ws-1')).toBe(false)
    mutatable = true
    projected = false
    expect(h.reopener.canReopen('ws-1')).toBe(false)
    projected = true
    expect(h.reopener.canReopen('ws-1')).toBe(true)

    h.reopener.dismissUndoToast()
    expect(dismissSpy).toHaveBeenCalledOnce()
    // Repeated dismissal is a no-op once the toast slot is cleared.
    h.reopener.dismissUndoToast()
    expect(dismissSpy).toHaveBeenCalledOnce()
    h.dispose()
  })

  it('does not leak binary attachments when a closed draft has no fallback tile', async () => {
    const h = createHarness({ liveTiles: [] })
    const d = h.drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-gone', mode: 'agent' })
    const att = testAttachment()
    const snapshot = structuredClone(unwrap(h.drafts.get(d.id)!))
    h.drafts.closeDraft(d.id)
    clearAttachments(draftAttachmentKey(d.id))

    h.reopener.recordClosedDraft(snapshot, [att], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(getAttachments(draftAttachmentKey(d.id))).toEqual([])
    expect(h.drafts.get(d.id)).toBeUndefined()
    h.dispose()
  })

  it('pushes back subagent entries on transient error without double-toasting and skips orphaned subagents in mixed entries', async () => {
    const rootTab: Tab = {
      type: TabType.AGENT,
      id: 'root-live',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      parentTabId: '',
    }
    const h = createHarness({
      initialTabs: [rootTab],
    })

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'subagent',
        originalTabId: 'sub-err',
        label: 'Sub Err',
        childAgentId: 'sub-err',
        rootAgentId: 'root-live',
      },
    ], { showUndoToast: false })
    mockShowWarnToast.mockClear()
    mockOpenSubagentTab.mockResolvedValueOnce('error')
    expect(await h.reopener.reopenLast()).toBe(false)
    expect(h.closedTabs.count('ws-1')).toBe(1)
    expect(h.closedTabs.peek('ws-1')?.items[0]).toMatchObject({ kind: 'subagent', childAgentId: 'sub-err' })
    // openSubagentTab already reports the warning; reopener must not double-toast.
    expect(mockShowWarnToast).not.toHaveBeenCalled()

    // Mixed entry: healthy terminal + orphaned subagent skips only the subagent and restores the terminal.
    h.closedTabs.deleteWorkspace('ws-1')
    h.openTerminal.mockResolvedValueOnce(true)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-mix',
        label: 'Mix Term',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Mix Term',
      },
      {
        kind: 'subagent',
        originalTabId: 'sub-orphan',
        label: 'Orphan Sub',
        childAgentId: 'sub-orphan',
        rootAgentId: 'missing-root',
      },
    ], { showUndoToast: false })
    mockShowWarnToast.mockClear()
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.openTerminal).toHaveBeenCalledTimes(1)
    expect(mockShowWarnToast).toHaveBeenCalledWith('Cannot reopen subagent tab because its parent agent is closed.')
    expect(h.closedTabs.count('ws-1')).toBe(0)
    h.dispose()
  })

  it('passes select: false for secondary sessionless agents and scopes reopen concurrency per workspace and account', async () => {
    const h = createHarness()
    h.openTerminal.mockResolvedValueOnce(true)

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-primary',
        label: 'Primary',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'Primary',
      },
      {
        kind: 'agent',
        originalTabId: 'a-secondary',
        label: 'Secondary Agent',
        workerId: 'w-1',
        workingDir: '/r',
        agentProvider: AgentProvider.CLAUDE_CODE,
        title: 'Secondary Agent',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.launcherOpen).toHaveBeenCalledWith(
      'agent',
      expect.objectContaining({ workspaceId: 'ws-1', workerId: 'w-1' }),
      undefined,
      { select: false },
    )
    expect(h.drafts.selected('tile-1')).toBeUndefined()

    // In-flight reopen on ws-1 does not block ws-2, and account end clears the lock.
    const gate = deferred<boolean>()
    h.openTerminal.mockReturnValueOnce(gate.promise).mockResolvedValueOnce(true)
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-ws1',
        label: 'WS1',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'WS1',
      },
    ], { showUndoToast: false })
    h.reopener.recordClosedItems('ws-2', [
      {
        kind: 'terminal',
        originalTabId: 't-ws2',
        label: 'WS2',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'WS2',
      },
    ], { showUndoToast: false })
    const ws1Pending = h.reopener.reopenLast('ws-1')
    expect(await h.reopener.reopenLast('ws-2')).toBe(true)
    // Account end resets reopening lock so a fresh reopen on ws-1 is not wedged.
    h.triggerAccountEnd()
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'terminal',
        originalTabId: 't-after-reset',
        label: 'After Reset',
        workerId: 'w-1',
        workingDir: '/r',
        shell: '',
        shellStartDir: '',
        title: 'After Reset',
      },
    ], { showUndoToast: false })
    h.openTerminal.mockResolvedValueOnce(true)
    expect(await h.reopener.reopenLast('ws-1')).toBe(true)
    gate.resolve(true)
    await ws1Pending
    h.dispose()
  })

  it('deduplicates open image tabs and normalized file paths when reopening', async () => {
    const existingImage: ImageTab = {
      type: TabType.IMAGE,
      id: 'img-open',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      imageAgentId: 'root-1',
      imageSeq: 123n,
      imageIndex: 2,
      tileId: 'tile-1',
      parentTabId: '',
    }
    const existingPosixFile: FileTab = {
      type: TabType.FILE,
      id: 'file-posix',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      filePath: '/repo/open.ts',
      tileId: 'tile-1',
      parentTabId: '',
    }
    const existingWinFile: FileTab = {
      type: TabType.FILE,
      id: 'file-win',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      filePath: 'C:\\Repo\\Win.ts',
      tileId: 'tile-1',
      parentTabId: '',
    }
    const h = createHarness({
      initialTabs: [existingImage, existingPosixFile, existingWinFile],
    })
    h.registerPayload.mockResolvedValue(true)

    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'image',
        originalTabId: 'img-old',
        label: 'shot.png',
        workerId: 'w-1',
        imageAgentId: 'root-1',
        imageSeq: '123',
        imageIndex: 2,
        title: 'shot.png',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload).not.toHaveBeenCalled()
    expect(h.setActive).toHaveBeenCalledWith(existingImage)

    h.setActive.mockClear()
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'file',
        originalTabId: 'f-posix-old',
        label: 'open.ts',
        workerId: 'w-1',
        filePath: '/repo//open.ts',
        workingDir: '/repo',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload).not.toHaveBeenCalled()
    expect(h.setActive).toHaveBeenCalledWith(existingPosixFile)

    h.setActive.mockClear()
    h.reopener.recordClosedItems('ws-1', [
      {
        kind: 'file',
        originalTabId: 'f-win-old',
        label: 'Win.ts',
        workerId: 'w-1',
        filePath: 'c:/repo/win.ts',
        workingDir: 'C:\\Repo',
      },
    ], { showUndoToast: false })
    expect(await h.reopener.reopenLast()).toBe(true)
    expect(h.registerPayload).not.toHaveBeenCalled()
    expect(h.setActive).toHaveBeenCalledWith(existingWinFile)
    h.dispose()
  })

  it('supports custom toast copy on recordClosedDraft and dismissUndoToastForEntry', () => {
    const dismiss = vi.fn()
    mockShowInfoToast.mockReturnValueOnce(dismiss)
    const h = createHarness()
    const draft = h.drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    h.drafts.editForm(draft.id, 'agent', { prompt: 'Unsent agent prompt' })
    h.reopener.recordClosedDraft(structuredClone(unwrap(draft)), [], {
      showUndoToast: true,
      toastMessage: 'Saved unused Agent draft: Unsent agent prompt',
      toastActionLabel: 'Restore',
    })
    expect(mockShowInfoToast).toHaveBeenCalledWith(
      'Saved unused Agent draft: Unsent agent prompt',
      expect.objectContaining({ label: 'Restore' }),
      expect.anything(),
    )
    const entry = h.closedTabs.peek('ws-1')!
    h.reopener.dismissUndoToastForEntry('other-entry')
    expect(dismiss).not.toHaveBeenCalled()
    h.reopener.dismissUndoToastForEntry(entry.id)
    expect(dismiss).toHaveBeenCalledOnce()
    h.dispose()
  })
})
