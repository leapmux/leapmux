import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createSignal } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { describe, expect, it, vi } from 'vitest'
import { sectionClient, workspaceClient } from '~/api/clients'
import { workerAgent, workerPrivate, workerTerminal } from '~/api/workerRpc'
import { draftAttachmentKey, getAttachments, setAttachments } from '~/components/chat/attachments'
import * as toast from '~/components/common/Toast'
import { rememberStickyGitMode } from '~/components/workspace/workspaceStartPoint'
import { AgentStatus, OpenAgentResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ListSectionsResponseSchema } from '~/generated/proto/leapmux/v1/section_pb'
import { OpenTerminalRequestSchema, OpenTerminalResponseSchema, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { CheckoutPinGitDetailsSchema, CheckoutPinState, ResolveCheckoutPinsResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { ListWorkspacesResponseSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { GitMode, initialIntentForMode } from '~/hooks/useGitModeState'
import * as browserStorage from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { getLayoutBridge } from '~/lib/layout'
import * as softKeyboard from '~/lib/softKeyboard'
import { generateId } from '~/lib/sync/id'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createClosedTabStore } from '~/stores/closedTabs.store'
import { createDraftTabStore, isDraftDirty } from '~/stores/draftTabs.store'
import { newMemoryTask } from '~/stores/memoryTask'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createSectionStore } from '~/stores/section.store'
import { createWorkspaceStore } from '~/stores/workspace.store'
import { claudeSettings } from '~/test-support/agentSettings'
import { deferred, settle } from '~/test-support/async'
import { testAttachment } from '~/test-support/attachments'
import { seedWorkspace, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { loadLaunchDirectory, newTabBlockedReason, useLauncher } from './useLauncher'
import { useWorkspaceLoader } from './useWorkspaceLoader'

describe('launcher placement', () => {
  it('holds submission until the original writable workspace has its own tree', () => {
    const ready = (id: string) => id === 'other'
    expect(newTabBlockedReason('', true, ready)).toMatch(/create a workspace first/i)
    expect(newTabBlockedReason('original', false, ready)).toContain('archived')
    expect(newTabBlockedReason('original', true, ready)).toContain('not ready')
    expect(newTabBlockedReason('other', true, ready)).toBeUndefined()
  })
})

type LauncherHarness = ReturnType<typeof setup> & {
  harness: Parameters<typeof seedWorkspace>[0]
  publisher: ReturnType<typeof createCanonicalTabPublisher>
}

function withLauncher(run: (h: LauncherHarness) => Promise<void>) {
  return withTestLayoutBridge(async (harness) => {
    seedWorkspace(harness, 'other', 'tile-b')
    const h = setup(harness.workspaceId, harness.rootTileId)
    try {
      await settle()
      await run({
        ...h,
        harness,
        publisher: createCanonicalTabPublisher(harness),
      })
    }
    finally {
      vi.restoreAllMocks()
    }
  })
}

function setup(first: string, tile: string) {
  const stores = createTestTabStores(first)
  const drafts = createDraftTabStore()
  const sectionStore = createSectionStore()
  const workspaceStore = createWorkspaceStore()
  const initial = create(ListSectionsResponseSchema, {
    items: [
      { workspaceId: first, sectionId: 'live' },
      { workspaceId: 'other', sectionId: 'live' },
    ],
  })
  const list = vi.spyOn(sectionClient, 'listSections').mockResolvedValue(initial)
  vi.spyOn(workspaceClient, 'listWorkspaces').mockResolvedValue(create(ListWorkspacesResponseSchema, {
    workspaces: [
      { id: first },
      { id: 'other' },
    ],
  }))
  const loader = useWorkspaceLoader({
    sectionStore,
    workspaceStore,
    userId: () => 'owner',
  })
  const pins = createCheckoutPinsStore({
    online: () => true,
    visible: () => true,
    repoGit: createRepoGitStore(),
    retryablePinEdits: () => [],
    retryPinEdit: vi.fn(),
  })
  const browser = vi.fn(async () => true)
  const ensureWorkspace = vi.fn(async () => ({ workspaceId: first, tileId: tile }))
  const [activeWorkspace, setActiveWorkspace] = createSignal<string | null>(first)
  const onDraftClosed = vi.fn()
  const closedTabs = createClosedTabStore()
  const onDismissUndoToast = vi.fn()
  const creation = createTestTabCreation(stores)
  const focusTile = vi.fn((tileId: string, workspaceId?: string) => stores.layoutStore.setFocusedTile(tileId, workspaceId))
  const selectWorkspace = vi.fn()
  const openChildFile = vi.fn()
  const launcher = useLauncher({
    metadata: stores.metadata,
    drafts,
    view: stores.view,
    selection: stores.selection,
    layout: stores.layoutStore,
    focusTile,
    creation,
    activeWorkspace,
    writable: id => sectionStore.state.items.some(item => item.workspaceId === id && item.sectionId === 'live'),
    ready: () => sectionStore.state.loaded && !sectionStore.state.loading && !sectionStore.state.error,
    retry: () => void loader.loadSections(),
    pins,
    selectWorkspace,
    selectTab: vi.fn(),
    openChildFile,
    browser,
    computer: vi.fn(async () => true),
    ensureWorkspace,
    onDraftClosed,
    closedTabs,
    onDismissUndoToast,
  })
  const a = drafts.openDraft({
    workspaceId: first,
    tileId: tile,
    workerId: 'host',
    mode: 'browser',
  })
  const b = drafts.openDraft({
    workspaceId: 'other',
    tileId: 'tile-b',
    workerId: 'host',
    mode: 'browser',
  })
  return {
    layout: stores.layoutStore,
    metadata: stores.metadata,
    selection: stores.selection,
    view: stores.view,
    windows: stores.floatingWindowStore,
    first,
    a,
    b,
    pins,
    launcher,
    creation,
    drafts,
    list,
    browser,
    openChildFile,
    ensureWorkspace,
    setActiveWorkspace,
    onDraftClosed,
    closedTabs,
    onDismissUndoToast,
    loader,
    focusTile,
    selectWorkspace,
  }
}

function launchDirectoryWrites(
  write: { mock: { calls: unknown[][] } },
  workerId = 'host',
): Array<[unknown, unknown]> {
  const key = `launch-directory:${workerId}`
  return write.mock.calls.filter(([k]) => k === key).map(([k, v]) => [k, v])
}

describe('launch eligibility', () => {
  it('prepares a skill from the live draft and refuses a submitted draft', () => withLauncher(async ({ a, drafts, launcher }) => {
    launcher.changeMode(a, 'agent')
    drafts.edit(a.id, { prompt: 'billing' })
    const write = vi.fn()
    launcher.registerPromptWriter(a.id, { read: () => 'billing today', write, focus: vi.fn() })
    expect(launcher.prependDraftPrompt(a.id, '/clear')).toBe(true)
    expect(write).toHaveBeenCalledWith('/clear billing today')
    expect(a.forms.agent.prompt).toBe('/clear billing today')
    drafts.update(a.id, { phase: 'sending' })
    expect(launcher.prependDraftPrompt(a.id, '/other ')).toBe(false)
    expect(write).toHaveBeenCalledTimes(1)
  }))

  it('reads the settings of a draft agent only while the draft accepts changes', () => withLauncher(async ({ a, drafts, launcher }) => {
    const settings = claudeSettings({ targetId: `draft:${a.id}` })
    launcher.changeMode(a, 'agent')
    expect(launcher.getDraftSettings(a.id)).toBeUndefined()
    const unregister = launcher.registerPromptWriter(a.id, { settings: () => settings, read: () => '', write: vi.fn(), focus: vi.fn() })
    expect(launcher.getDraftSettings(a.id)).toBe(settings)
    expect(launcher.getDraftSettings('absent')).toBeUndefined()
    drafts.update(a.id, { phase: 'sending' })
    expect(launcher.getDraftSettings(a.id)).toBeUndefined()
    drafts.update(a.id, { phase: 'editing' })
    unregister()
    expect(launcher.getDraftSettings(a.id)).toBeUndefined()
  }))

  it.each(['', 'retained'])('remembers only an ordinary confirmed primary with Scratch ID "%s"', scratchId => withLauncher(async ({ a, drafts, launcher, publisher }) => {
    const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
    vi.spyOn(workerAgent, 'openAgent').mockImplementation(async (workerId, request) => {
      const id = request.creation!.tabId!
      return create(OpenAgentResponseSchema, {
        agent: {
          workerId,
          id,
          workingDir: '/canonical',
          scratchId,
        },
        publication: publisher.publish(TabType.AGENT, id, { workerId }),
      })
    })
    launcher.changeMode(a, 'agent')
    drafts.edit(a.id, { workingDir: '/selected' })
    expect(await launcher.submit(a, {
      workerId: 'host',
      request: { workingDir: '/selected' },
      onError: vi.fn(),
    })).toBe(true)
    expect(launchDirectoryWrites(write)).toEqual(scratchId
      ? []
      : [
          ['launch-directory:host', '/canonical'],
        ])
  }))

  it('remembers the selected directory (not the created worktree path) when launching a new worktree', () => withLauncher(async ({ a, drafts, launcher, publisher }) => {
    const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
    vi.spyOn(workerAgent, 'openAgent').mockImplementation(async (workerId, request) => {
      const id = request.creation!.tabId!
      return create(OpenAgentResponseSchema, {
        agent: {
          workerId,
          id,
          workingDir: '/repo-worktrees/feat-1',
        },
        publication: publisher.publish(TabType.AGENT, id, { workerId }),
      })
    })
    launcher.changeMode(a, 'agent')
    drafts.edit(a.id, {
      workingDir: '/repo',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'feat-1',
        worktreeBranchError: null,
        worktreeBaseBranch: 'refs/heads/main',
      },
    })
    expect(await launcher.submit(a, {
      workerId: 'host',
      request: { workingDir: '/repo' },
      onError: vi.fn(),
    })).toBe(true)
    expect(launchDirectoryWrites(write)).toEqual([
      ['launch-directory:host', '/repo'],
    ])
  }))

  it('keeps the selected base folder in binding.recent after creating a new worktree', () => withLauncher(async ({ a, drafts, launcher, metadata, publisher }) => {
    vi.spyOn(workerAgent, 'openAgent').mockImplementation(async (workerId, request) => {
      const id = request.creation!.tabId!
      return create(OpenAgentResponseSchema, {
        agent: {
          workerId,
          id,
          workingDir: '/home/trustin/Workspaces/leapmux-worktrees/feat-1',
        },
        publication: publisher.publish(TabType.AGENT, id, { workerId }),
      })
    })
    launcher.changeMode(a, 'agent')
    drafts.edit(a.id, {
      workingDir: '/home/trustin/Workspaces/leapmux',
      directoryChoice: 'selected',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'feat-1',
        worktreeBranchError: null,
        worktreeBaseBranch: 'refs/heads/main',
      },
    })
    expect(await launcher.submit(a, {
      workerId: 'host',
      request: { workingDir: '/home/trustin/Workspaces/leapmux' },
      onError: vi.fn(),
    })).toBe(true)

    // Publish additional worktree tabs so workspace MRU holds only worktree dirs.
    for (let i = 1; i <= 5; i++) {
      const id = `wt-tab-${i}`
      publisher.publish(TabType.AGENT, id, { tileId: a.tileId, workerId: 'host' })
      metadata.patch(id, { workingDir: `/home/trustin/Workspaces/leapmux-worktrees/feat-${i}` })
    }
    const nextDraft = launcher.open('agent')!
    const binding = launcher.bind(nextDraft, 'agent')
    expect(binding.recent).toContain('/home/trustin/Workspaces/leapmux')
    expect(binding.recent).toContain('/home/trustin/Workspaces/leapmux-worktrees/feat-5')
    expect(binding.recent[0]).toBe('/home/trustin/Workspaces/leapmux')

    // Welcome drafts (no workspace yet) also surface recently used Worker folders
    // and keep recent folders isolated per Worker.
    const welcome = launcher.welcomeDraft()
    drafts.editForm(welcome.id, 'agent', { workerId: 'host' }, false)
    expect(launcher.bind(welcome, 'agent').recent).toEqual(['/home/trustin/Workspaces/leapmux'])
    drafts.editForm(welcome.id, 'agent', { workerId: 'other' }, false)
    expect(launcher.bind(welcome, 'agent').recent).toEqual([])
  }))

  it('records the base folder in binding.recent for a seeded worktree launch without overwriting launch-directory', () => withLauncher(async ({ a, drafts, launcher, metadata, publisher, selection, view }) => {
    publisher.publish(TabType.AGENT, 'seed-tab', { tileId: a.tileId, workerId: 'host' })
    metadata.patch('seed-tab', { workingDir: '/home/trustin/Workspaces/leapmux' })
    selection.setActive(view.getAgentTab('seed-tab')!)
    drafts.selectReal(a.tileId)

    const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
    const draft = launcher.open('agent')!
    expect(draft.forms.agent.workingDir).toBe('/home/trustin/Workspaces/leapmux')
    drafts.editForm(draft.id, 'agent', {
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'feat-seeded',
        worktreeBranchError: null,
        worktreeBaseBranch: 'refs/heads/main',
      },
    })
    vi.spyOn(workerAgent, 'openAgent').mockImplementation(async (workerId, request) => {
      const id = request.creation!.tabId!
      return create(OpenAgentResponseSchema, {
        agent: {
          workerId,
          id,
          workingDir: '/home/trustin/Workspaces/leapmux-worktrees/feat-seeded',
        },
        publication: publisher.publish(TabType.AGENT, id, { workerId }),
      })
    })
    expect(await launcher.submit(draft, {
      workerId: 'host',
      request: { workingDir: '/home/trustin/Workspaces/leapmux' },
      onError: vi.fn(),
    })).toBe(true)

    expect(launchDirectoryWrites(write)).toEqual([])
    const welcome = launcher.welcomeDraft()
    drafts.editForm(welcome.id, 'agent', { workerId: 'host' }, false)
    expect(launcher.bind(welcome, 'agent').recent).toContain('/home/trustin/Workspaces/leapmux')
  }))

  it.each([
    { status: TerminalStatus.READY, seeded: false, expectedRecent: ['/home/trustin/Workspaces/leapmux'], writesLast: true },
    { status: TerminalStatus.READY, seeded: true, expectedRecent: ['/home/trustin/Workspaces/leapmux'], writesLast: false },
    { status: TerminalStatus.STARTUP_FAILED, seeded: false, expectedRecent: [], writesLast: false },
  ])('handles Terminal worktree launch recent folder ($status, seeded=$seeded)', ({ status, seeded, expectedRecent, writesLast }) => withLauncher(async ({ a, drafts, launcher, metadata, publisher, selection, view }) => {
    if (seeded) {
      publisher.publish(TabType.AGENT, 'seed-tab', { tileId: a.tileId, workerId: 'host' })
      metadata.patch('seed-tab', { workingDir: '/home/trustin/Workspaces/leapmux' })
      selection.setActive(view.getAgentTab('seed-tab')!)
      drafts.selectReal(a.tileId)
    }
    const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
    let terminalId = ''
    vi.spyOn(workerTerminal, 'openTerminal').mockImplementationOnce(async (workerId, request) => {
      const target = create(OpenTerminalRequestSchema, request).target
      if (target.case !== 'creation')
        throw new Error('Expected ordinary Terminal creation.')
      terminalId = target.value.tabId
      return create(OpenTerminalResponseSchema, {
        terminalId,
        publication: publisher.publishCreation(TabType.TERMINAL, workerId, target.value),
      })
    })
    const targetDraft = seeded ? launcher.open('terminal')! : a
    if (!seeded) {
      launcher.changeMode(targetDraft, 'terminal')
      drafts.edit(targetDraft.id, {
        workingDir: '/home/trustin/Workspaces/leapmux',
        directoryChoice: 'selected',
      })
    }
    drafts.editForm(targetDraft.id, 'terminal', {
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'term-wt',
        worktreeBranchError: null,
        worktreeBaseBranch: 'refs/heads/main',
      },
    })
    expect(await launcher.submit(targetDraft, {
      workerId: 'host',
      request: { workingDir: '/home/trustin/Workspaces/leapmux' },
      onError: vi.fn(),
    })).toBe(true)

    const welcome = launcher.welcomeDraft()
    drafts.editForm(welcome.id, 'terminal', { workerId: 'host' }, false)
    expect(launcher.bind(welcome, 'terminal').recent).toEqual([])

    metadata.patch(terminalId, {
      hydrated: true,
      workingDir: '/home/trustin/Workspaces/leapmux-worktrees/term-wt',
      terminalStatus: status,
    })
    await settle()
    expect(launcher.bind(welcome, 'terminal').recent).toEqual(expectedRecent)
    expect(launchDirectoryWrites(write)).toEqual(writesLast
      ? [['launch-directory:host', '/home/trustin/Workspaces/leapmux']]
      : [])
  }))

  async function publishTerminal(
    { launcher, drafts, publisher }: LauncherHarness,
    draft: LauncherHarness['a'],
  ) {
    let terminalId = ''
    vi.spyOn(workerTerminal, 'openTerminal').mockImplementationOnce(async (workerId, request) => {
      const target = create(OpenTerminalRequestSchema, request).target
      if (target.case !== 'creation')
        throw new Error('Expected ordinary Terminal creation.')
      terminalId = target.value.tabId
      return create(OpenTerminalResponseSchema, {
        terminalId,
        publication: publisher.publishCreation(TabType.TERMINAL, workerId, target.value),
      })
    })
    launcher.changeMode(draft, 'terminal')
    drafts.edit(draft.id, { workingDir: '/source' })
    expect(await launcher.submit(draft, {
      workerId: 'host',
      request: { workingDir: '/source', shellStartDir: '/source/folder' },
      onError: vi.fn(),
    })).toBe(true)
    return terminalId
  }

  it('ignores an older Terminal that becomes ready after a newer launch on the same Worker', () => withLauncher(async (h) => {
    const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
    const older = await publishTerminal(h, h.a)
    const newer = await publishTerminal(h, h.b)
    expect(older).not.toBe(newer)
    h.metadata.patch(newer, { hydrated: true, terminalStatus: TerminalStatus.READY, workingDir: '/newer' })
    await settle()
    h.metadata.patch(older, { hydrated: true, terminalStatus: TerminalStatus.READY, workingDir: '/older' })
    await settle()
    expect(launchDirectoryWrites(write)).toEqual([
      ['launch-directory:host', '/newer'],
    ])
  }))

  it.each([
    { status: TerminalStatus.READY, changed: false },
    { status: TerminalStatus.READY, changed: true },
    { status: TerminalStatus.STARTING, changed: false },
    { status: TerminalStatus.STARTUP_FAILED, changed: false },
    { status: TerminalStatus.EXITED, changed: false },
  ])('remembers only the Worker-confirmed Terminal checkout ($status, account change $changed)', ({ changed, status }) => withLauncher(async (h) => {
    const { a, drafts, metadata } = h
    const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
    const terminalId = await publishTerminal(h, a)
    expect(launchDirectoryWrites(write)).toEqual([])
    if (changed)
      drafts.clearAccount()
    if (status === TerminalStatus.READY) {
      metadata.patchLiveStatus(terminalId, { terminalStatus: status })
      await settle()
      expect(launchDirectoryWrites(write)).toEqual([])
    }
    metadata.patch(terminalId, {
      hydrated: true,
      workingDir: '/confirmed',
      shellStartDir: '/other',
      terminalStatus: status,
    })
    await settle()
    const writes = () => launchDirectoryWrites(write)
    if (changed || status !== TerminalStatus.READY)
      expect(writes()).toEqual([])
    metadata.patchLiveStatus(terminalId, { terminalStatus: TerminalStatus.READY })
    await settle()
    if (!changed && (status === TerminalStatus.READY || status === TerminalStatus.STARTING)) {
      expect(writes()).toEqual([
        ['launch-directory:host', '/confirmed'],
      ])
    }
    else {
      expect(writes()).toEqual([])
    }
  }))

  it('targets a focused floating leaf without touching the main grid', () => withLauncher(async ({ a, first, layout, drafts, launcher, windows }) => {
    const { tileId } = windows.addWindow()!
    layout.setFocusedTile(tileId, first)
    expect(layout.focusedLeafIdFor(first)).toBeNull()
    const draft = launcher.open()
    expect(draft?.tileId).toBe(tileId)
    expect(drafts.selected(a.tileId)).toBe(a)
    expect(drafts.selected(tileId)).toBe(draft)
    await settle()
  }))

  it('creates a separate draft after edits and reuses a pristine one', () => withLauncher(async ({ launcher, a, drafts }) => {
    drafts.edit(a.id, { url: 'https://example.org' })
    const created = launcher.open('agent', {}, a.tileId)!
    expect(created.id).not.toBe(a.id)
    expect(launcher.open('agent', {}, a.tileId)?.id).toBe(created.id)
    expect(a.mode).toBe('browser')
    expect(a.forms.browser.url).toBe('https://example.org')
    launcher.changeMode(created, 'terminal')
    expect(drafts.selected(a.tileId)?.mode).toBe('terminal')
    expect(drafts.stripForTile(a.tileId, [])).toHaveLength(2)
    await settle()
  }))

  it('blocks both drafts through a delayed and failed archive refresh and allows only the live one after retry', () => withLauncher(async ({ a, b, launcher, drafts, list, browser, loader }) => {
    const reply = create(ListSectionsResponseSchema, {
      items: [
        { workspaceId: a.workspaceId, sectionId: 'archived' },
        { workspaceId: b.workspaceId, sectionId: 'live' },
      ],
    })
    const held = deferred<typeof reply>()
    list.mockReturnValueOnce(held.promise).mockResolvedValueOnce(reply)
    const refreshing = loader.loadSections()
    for (const draft of [a, b]) {
      drafts.edit(draft.id, { url: `https://example.com/${draft.id}` })
      expect(await launcher.submit(draft)).toBe(false)
    }
    held.reject(new Error('offline'))
    await refreshing
    for (const draft of [a, b]) {
      expect(await launcher.submit(draft)).toBe(false)
      expect(draft.forms.browser.url).toContain(draft.id)
    }
    launcher.retry()
    await settle()
    expect(await launcher.submit(a)).toBe(false)
    expect(browser).not.toHaveBeenCalled()
    expect(await launcher.submit(b)).toBe(true)
    expect(browser).toHaveBeenCalledOnce()
  }))
  it('applies a remembered primary synchronously and preserves user prompt edits', () => withLauncher(async ({ a, drafts, launcher }) => {
    browserStorage.localStorageSet(`${browserStorage.PREFIX_LAUNCH_DIRECTORY}host`, '/remembered')
    launcher.changeMode(a, 'agent')
    drafts.edit(a.id, { prompt: 'Keep this prompt' })
    const binding = launcher.bind(a, 'agent')
    loadLaunchDirectory(binding, 'host', '/home/host')
    expect(binding.form).toMatchObject({ prompt: 'Keep this prompt', workingDir: '/remembered' })
  }))

  it('falls back to the Worker user home directory when no last directory is remembered', () => withLauncher(async ({ a, drafts, launcher }) => {
    launcher.changeMode(a, 'terminal')
    drafts.edit(a.id, { workerId: 'other', title: 'My terminal' })
    const binding = launcher.bind(a, 'terminal')
    loadLaunchDirectory(binding, 'other', '/home/other')
    expect(binding.form.workingDir).toBe('/home/other')
  }))

  describe('folder of a new tab', () => {
    const REMEMBERED = `${browserStorage.PREFIX_LAUNCH_DIRECTORY}host`

    /** Put an agent tab on a tile, on screen, and return a function that shows it again. */
    function showAgent({ publisher, metadata, view, selection, drafts }: LauncherHarness, tileId: string, id: string, workingDir: string) {
      publisher.publish(TabType.AGENT, id, { tileId, workerId: 'host' })
      metadata.patch(id, { workingDir })
      const show = () => {
        selection.setActive(view.getAgentTab(id)!)
        drafts.selectReal(tileId)
      }
      show()
      return show
    }

    it.each(['agent', 'terminal', 'browser'] as const)('starts a %s in the folder of the active tab, not in the remembered one', mode => withLauncher(async (h) => {
      browserStorage.localStorageSet(REMEMBERED, '/remembered')
      const { launcher, a } = h
      const showFirst = showAgent(h, a.tileId, 'agent-1', '/repo-worktrees/feature')
      showAgent(h, a.tileId, 'agent-2', '/other')

      expect(launcher.open(mode)!.forms[mode]).toMatchObject({ workerId: 'host', workingDir: '/other' })
      showFirst()
      const draft = launcher.open(mode)!
      expect(draft.forms[mode]).toMatchObject({ workerId: 'host', workingDir: '/repo-worktrees/feature' })
      if (mode === 'browser')
        return
      loadLaunchDirectory(mode === 'agent'
        ? launcher.bind(draft, 'agent')
        : launcher.bind(draft, 'terminal'), 'host', '/home/host')
      expect(draft.forms[mode]).toMatchObject({
        workingDir: '/repo-worktrees/feature',
        directoryChoice: 'suggested',
        initialGitMode: GitMode.Current,
      })
      expect(draft.forms[mode].git).toBeUndefined()
      expect(isDraftDirty(draft)).toBe(false)
    }))

    it('knows that a starting tab still creates its worktree', () => withLauncher(async (h) => {
      const { launcher, metadata, a } = h
      showAgent(h, a.tileId, 'agent-1', '/repo-worktrees/new')
      metadata.patch('agent-1', { agentStatus: AgentStatus.STARTING })
      const draft = launcher.open()!
      const binding = launcher.bind(draft, 'agent')
      expect(binding.isFolderPending?.()).toBe(true)
      metadata.patch('agent-1', { agentStatus: AgentStatus.ACTIVE })
      expect(binding.isFolderPending?.()).toBe(false)
      metadata.patch('agent-1', { agentStatus: AgentStatus.STARTING })
      binding.edit({ workingDir: '/elsewhere' }, false)
      expect(binding.isFolderPending?.()).toBe(false)
    }))

    it('uses the active tab of a floating window', () => withLauncher(async (h) => {
      const { launcher, layout, windows, first, a } = h
      showAgent(h, a.tileId, 'main', '/main')
      const { tileId } = windows.addWindow()!
      showAgent(h, tileId, 'floating', '/floating')
      layout.setFocusedTile(tileId, first)
      expect(launcher.open()!).toMatchObject({
        tileId,
        forms: {
          agent: { workingDir: '/floating' },
        },
      })
      layout.setFocusedTile(a.tileId, first)
      expect(launcher.open()!).toMatchObject({
        tileId: a.tileId,
        forms: {
          agent: { workingDir: '/main' },
        },
      })
    }))

    it('suggests the remembered folder for an empty tile and for a tab without a folder', () => withLauncher(async (h) => {
      browserStorage.localStorageSet(REMEMBERED, '/remembered')
      const { launcher, layout, windows, first, publisher, view, selection, a } = h
      showAgent(h, a.tileId, 'main', '/main')
      const { tileId } = windows.addWindow()!
      layout.setFocusedTile(tileId, first)
      const empty = launcher.open()!
      expect(empty.forms.agent).toMatchObject({ workerId: '', workingDir: '' })

      publisher.publish(TabType.USAGE, 'usage', { tileId, workerId: 'host' })
      selection.setActive(view.forTile(tileId)[0]!)
      h.drafts.selectReal(tileId)
      const draft = launcher.open()!
      expect(draft.forms.agent).toMatchObject({ workerId: 'host', workingDir: '' })
      loadLaunchDirectory(launcher.bind(draft, 'agent'), 'host', '/home/host')
      expect(draft.forms.agent.workingDir).toBe('/remembered')
    }))

    it('uses the location of a menu object, and the remembered folder of a machine', () => withLauncher(async (h) => {
      const { launcher, a } = h
      showAgent(h, a.tileId, 'agent-1', '/active')
      expect(launcher.open('agent', { workerId: 'host', workingDir: '/repo' })!.forms.agent)
        .toMatchObject({ workerId: 'host', workingDir: '/repo', directoryChoice: 'selected' })
      expect(launcher.open('agent', { workerId: 'host' })!.forms.agent)
        .toMatchObject({ workerId: 'host', workingDir: '', directoryChoice: 'suggested' })
    }))

    it('shows the untouched launcher again, and keeps the folder of a started one', () => withLauncher(async (h) => {
      const { launcher, drafts, a } = h
      showAgent(h, a.tileId, 'agent-1', '/active')
      const draft = launcher.open()!
      expect(launcher.open()).toBe(draft)

      drafts.editForm(draft.id, 'agent', { workingDir: '/picked', directoryChoice: 'selected' })
      const next = launcher.open()!
      expect(next.id).not.toBe(draft.id)
      expect(draft.forms.agent.workingDir).toBe('/picked')
      expect(next.forms.agent.workingDir).toBe('/picked')
      expect(launcher.open('terminal')!.forms.terminal.workingDir).toBe('/picked')
    }))

    it.each([
      {
        name: 'keeps the remembered folder after a start in the folder of the active tab',
        target: {},
        chosen: undefined,
        writes: [],
      },
      {
        name: 'keeps the remembered folder after a start from a menu',
        target: { workerId: 'host', workingDir: '/repo' },
        chosen: undefined,
        writes: [],
      },
      {
        name: 'remembers the folder that the user chose instead',
        target: {},
        chosen: '/chosen',
        writes: [
          ['launch-directory:host', '/chosen'],
        ],
      },
      {
        name: 'remembers the folder that the user chose instead of the one of a menu',
        target: { workerId: 'host', workingDir: '/repo' },
        chosen: '/chosen',
        writes: [
          ['launch-directory:host', '/chosen'],
        ],
      },
    ])('$name', ({ target, chosen, writes }) => withLauncher(async (h) => {
      const { launcher, drafts, publisher, a } = h
      showAgent(h, a.tileId, 'agent-1', '/active')
      const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
      const draft = launcher.open('agent', target)!
      if (chosen)
        drafts.editForm(draft.id, 'agent', { workingDir: chosen, directoryChoice: 'selected' })
      const { workingDir } = draft.forms.agent
      vi.spyOn(workerAgent, 'openAgent').mockImplementation(async (workerId, request) => {
        const id = request.creation!.tabId!
        return create(OpenAgentResponseSchema, {
          agent: { workerId, id, workingDir },
          publication: publisher.publish(TabType.AGENT, id, { workerId }),
        })
      })
      expect(await launcher.submit(draft, {
        workerId: 'host',
        request: { workingDir },
        onError: vi.fn(),
      })).toBe(true)
      expect(launchDirectoryWrites(write)).toEqual(writes)
    }))

    it('keeps the remembered folder after a terminal starts in the folder of the active tab', () => withLauncher(async (h) => {
      const { launcher, metadata, publisher, a } = h
      showAgent(h, a.tileId, 'agent-1', '/active')
      const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
      let terminalId = ''
      vi.spyOn(workerTerminal, 'openTerminal').mockImplementationOnce(async (workerId, request) => {
        const target = create(OpenTerminalRequestSchema, request).target
        if (target.case !== 'creation')
          throw new Error('Expected ordinary Terminal creation.')
        terminalId = target.value.tabId
        return create(OpenTerminalResponseSchema, {
          terminalId,
          publication: publisher.publishCreation(TabType.TERMINAL, workerId, target.value),
        })
      })
      expect(await launcher.submit(launcher.open('terminal')!, {
        workerId: 'host',
        request: { workingDir: '/active' },
        onError: vi.fn(),
      })).toBe(true)
      metadata.patch(terminalId, { hydrated: true, terminalStatus: TerminalStatus.READY, workingDir: '/active' })
      await settle()
      expect(launchDirectoryWrites(write)).toEqual([])
    }))
  })

  it('suggests the selected Worker’s remembered directory after configuration edits', () => withLauncher(async ({ a, drafts, launcher }) => {
    browserStorage.localStorageSet(`${browserStorage.PREFIX_LAUNCH_DIRECTORY}other`, '/other-primary')
    launcher.changeMode(a, 'terminal')
    drafts.edit(a.id, { workerId: 'other', title: 'My terminal' })
    const binding = launcher.bind(a, 'terminal')
    loadLaunchDirectory(binding, 'other', '/home/other')
    expect(binding.form.workingDir).toBe('/other-primary')
  }))

  it('does not replace a deliberately cleared primary with a suggested or home directory', () => withLauncher(async ({ a, drafts, launcher }) => {
    browserStorage.localStorageSet(`${browserStorage.PREFIX_LAUNCH_DIRECTORY}host`, '/remembered')
    launcher.changeMode(a, 'agent')
    const binding = launcher.bind(a, 'agent')
    drafts.edit(a.id, { workingDir: '/chosen', directoryChoice: 'selected' })
    drafts.edit(a.id, { workingDir: '', directoryChoice: 'selected' })
    loadLaunchDirectory(binding, 'host', '/home/host')
    expect(binding.form.workingDir).toBe('')
  }))

  it.each(['worker', 'account', 'deletion'])('discards stale directory and selection results on %s change', change => withLauncher(async ({ a, b, launcher, drafts }) => {
    browserStorage.localStorageSet(`${browserStorage.PREFIX_LAUNCH_DIRECTORY}host`, '/private/old')
    drafts.update(a.id, { mode: 'agent' })
    const old = launcher.bind(a, 'agent')
    const origin = drafts.originFor(b)
    const send = vi.fn()
    if (change === 'worker') {
      drafts.edit(a.id, { workerId: 'other' }, false)
    }
    else if (change === 'account') {
      origin.onPrepared('old', TabType.BROWSER, 'host', send)
      drafts.fail(b.id, 'unknown', false)
      drafts.clearAccount()
      browserStorage.setStorageAccountForTests('next-account')
    }
    else {
      drafts.deleteWorkspace(a.workspaceId)
    }
    loadLaunchDirectory(old, 'host', '/home/host')
    expect(old.form.workingDir).toBe('')
    if (change === 'account') {
      expect(origin.isCurrent()).toBe(false)
      expect(await drafts.recoverAttempt(b.id)).toBe(false)
      expect(send).not.toHaveBeenCalled()
      expect(drafts.pending()).toEqual([])
      expect(drafts.all()).toEqual([])
    }
  }))

  it('auto-creates and adopts a workspace when submitting a welcome draft', () => withLauncher(async ({ first, launcher, drafts, browser, ensureWorkspace }) => {
    const welcome = launcher.welcomeDraft()
    expect(welcome.workspaceId).toBe('')
    expect(launcher.workspaceBlock(welcome)).toBeUndefined()
    expect(launcher.workspaceLabel('')).toBe('New Workspace')

    launcher.changeMode(welcome, 'browser')
    drafts.edit(welcome.id, { url: 'https://example.org' })
    expect(await launcher.submit(welcome)).toBe(true)

    expect(ensureWorkspace).toHaveBeenCalledWith(welcome.id)
    expect(welcome.workspaceId).toBe(first)
    expect(browser).toHaveBeenCalledWith(
      welcome,
      expect.objectContaining({ workspaceId: first }),
    )
  }))

  it.each([
    ['selects the first tab of the workspace that the launch opened', (first: string) => first, true],
    ['leaves the user in the workspace that they opened during the creation', () => 'other', false],
    ['leaves the user in the launcher that they opened during the creation', () => null, false],
  ])('%s', (_label, activeAfter, select) => withLauncher(async ({ first, launcher, drafts, browser, ensureWorkspace, setActiveWorkspace }) => {
    ensureWorkspace.mockImplementationOnce(async () => {
      setActiveWorkspace(activeAfter(first))
      return { workspaceId: first, tileId: 'tile-new' }
    })
    const welcome = launcher.welcomeDraft()
    launcher.changeMode(welcome, 'browser')
    drafts.edit(welcome.id, { url: 'https://example.org' })
    expect(await launcher.submit(welcome)).toBe(true)
    expect(browser).toHaveBeenCalledExactlyOnceWith(welcome, expect.objectContaining({ workspaceId: first, select }))
  }))

  it('restores the welcome draft for retry when auto-creating a workspace fails', () => withLauncher(async ({ launcher, drafts, browser, ensureWorkspace }) => {
    ensureWorkspace.mockRejectedValueOnce(new Error('Hub unavailable'))
    const welcome = launcher.welcomeDraft()
    launcher.changeMode(welcome, 'browser')
    drafts.edit(welcome.id, { url: 'https://example.org' })

    expect(await launcher.submit(welcome)).toBe(false)
    expect(welcome.workspaceId).toBe('')
    expect(welcome.phase).toBe('editing')
    expect(welcome.forms.browser.error).toContain('Hub unavailable')
    expect(browser).not.toHaveBeenCalled()
  }))

  it('opens a retry in the workspace that the first launch created', () => withLauncher(async ({ first, launcher, drafts, browser, ensureWorkspace }) => {
    const welcome = launcher.welcomeDraft()
    browser.mockImplementationOnce(async () => {
      drafts.fail(welcome.id, 'The Worker refused the tab.', true)
      return false
    })
    launcher.changeMode(welcome, 'browser')
    drafts.edit(welcome.id, { url: 'https://example.org' })
    expect(await launcher.submit(welcome)).toBe(false)
    expect(welcome).toMatchObject({ phase: 'editing', workspaceId: first })
    expect(await launcher.submit(welcome)).toBe(true)
    expect(ensureWorkspace).toHaveBeenCalledOnce()
    expect(browser).toHaveBeenCalledTimes(2)
    expect(browser).toHaveBeenLastCalledWith(welcome, expect.objectContaining({ workspaceId: first }))
  }))

  it('expands a draft into center Full view and auto-dismisses when navigation moves away', () => withLauncher(async ({ a, launcher, drafts, layout, windows }) => {
    expect(launcher.canExpand(a)).toBe(false)
    const { tileId: floatingTile } = windows.addWindow()!
    const floatingDraft = drafts.openDraft({
      workspaceId: a.workspaceId,
      tileId: floatingTile,
      workerId: 'host',
      mode: 'agent',
    })
    expect(launcher.canExpand(floatingDraft)).toBe(true)

    layout.setFocusedTile(floatingTile, a.workspaceId)
    launcher.expand(floatingDraft.id)
    await settle()
    expect(launcher.isExpanded(floatingDraft.id)).toBe(true)
    expect(launcher.expandedDraft()?.id).toBe(floatingDraft.id)

    // Navigating focus to another tile auto-dismisses Full view while keeping the draft.
    layout.setFocusedTile(a.tileId, a.workspaceId)
    await settle()
    expect(launcher.isExpanded(floatingDraft.id)).toBe(false)
    expect(launcher.expandedDraft()).toBeUndefined()
    expect(drafts.get(floatingDraft.id)).toBe(floatingDraft)
  }))

  it('forwards input.onError on foreground agent launch failure', () => withLauncher(async ({ a, drafts, launcher }) => {
    vi.spyOn(workerAgent, 'openAgent').mockRejectedValueOnce(new Error('worker boom'))
    launcher.changeMode(a, 'agent')
    drafts.edit(a.id, { workingDir: '/selected' })
    const onError = vi.fn()
    expect(await launcher.submit(a, {
      workerId: 'host',
      request: { workingDir: '/selected' },
      onError,
    })).toBe(false)
    expect(onError).toHaveBeenCalledOnce()
  }))

  // An old page can still offer the launch. Without the refusal, the agent would start by itself
  // when the workspace returns.
  it('shows the refusal of an archived workspace, and the next launch gets a new tab', () => withLauncher(async ({ a, drafts, launcher }) => {
    const refusal = 'the Hub rejected tab creation: The workspace is archived. Unarchive it first.'
    const openAgent = vi.spyOn(workerAgent, 'openAgent').mockRejectedValue(new ChannelError('rpc', refusal, { code: Code.Aborted }))
    launcher.changeMode(a, 'agent')
    drafts.edit(a.id, { workingDir: '/selected', prompt: 'Fix the build' })
    const onError = vi.fn()
    const submit = () => launcher.submit(a, {
      workerId: 'host',
      request: { workingDir: '/selected' },
      onError,
    })
    expect(await submit()).toBe(false)
    expect(a.forms.agent.error).toBe(refusal)
    expect(a.forms.agent.prompt).toBe('Fix the build')
    expect(a.phase).toBe('editing')

    expect(await submit()).toBe(false)
    const tabIds = openAgent.mock.calls.map(([, request]) => request.creation?.tabId)
    expect(tabIds).toHaveLength(2)
    expect(new Set(tabIds).size).toBe(2)
  }))

  it('does not promote an implicit draft when validate fails or when changeMode targets the current mode', () => withLauncher(async ({ first, drafts, launcher, windows }) => {
    const { tileId } = windows.addWindow()!
    const implicit = drafts.empty({ workspaceId: first, tileId, mode: 'agent' })
    expect(implicit.implicit).toBe(true)

    launcher.changeMode(implicit, 'agent')
    expect(implicit.implicit).toBe(true)

    expect(await launcher.submit(implicit, {
      workerId: 'host',
      request: {},
      onError: vi.fn(),
    }, () => 'Pick a folder first')).toBe(false)
    expect(implicit.implicit).toBe(true)
  }))

  it('invokes onDraftClosed only for editing dirty workspace drafts and skips clean, welcome, and non-editing drafts', () => withLauncher(async ({ a, drafts, launcher, onDraftClosed }) => {
    // 1. Clean draft: no callback.
    const clean = launcher.open('agent', {}, a.tileId)!
    launcher.close(clean)
    expect(drafts.get(clean.id)).toBeUndefined()
    expect(onDraftClosed).not.toHaveBeenCalled()

    // 2. Welcome draft (empty workspaceId): even when dirty, no callback.
    const welcome = launcher.welcomeDraft()
    drafts.edit(welcome.id, { prompt: 'Welcome edits' })
    launcher.close(welcome)
    expect(onDraftClosed).not.toHaveBeenCalled()

    // 3. Non-editing (sending) draft: no callback.
    const sending = launcher.open('agent', {}, a.tileId)!
    drafts.edit(sending.id, { prompt: 'In flight' })
    drafts.update(sending.id, { phase: 'sending' })
    launcher.close(sending)
    expect(onDraftClosed).not.toHaveBeenCalled()

    // 4. Editing dirty workspace draft: closed immediately, invokes onDraftClosed.
    const dirty = launcher.open('agent', {}, a.tileId)!
    drafts.edit(dirty.id, { prompt: 'First draft prompt' })
    launcher.close(dirty)
    expect(drafts.get(dirty.id)).toBeUndefined()
    expect(onDraftClosed).toHaveBeenCalledOnce()
    expect(onDraftClosed.mock.calls[0]![0]).toMatchObject({
      id: dirty.id,
      workspaceId: dirty.workspaceId,
      forms: expect.objectContaining({
        agent: expect.objectContaining({ prompt: 'First draft prompt' }),
      }),
    })
    expect(onDraftClosed.mock.calls[0]![1]).toEqual([])
  }))

  it('applies remembered sticky Git mode without marking the draft dirty', () => withLauncher(async ({ a, launcher }) => {
    const stickyKey = 'ws-sticky-key'
    rememberStickyGitMode(stickyKey, GitMode.CreateWorktree)
    const stickyDraft = launcher.open('agent', { stickyKey }, a.tileId)!
    expect(stickyDraft.forms.agent.git?.mode).toBe(GitMode.CreateWorktree)
    expect(stickyDraft.forms.agent.initialGitMode).toBe(GitMode.CreateWorktree)
    expect(isDraftDirty(stickyDraft)).toBe(false)
  }))

  it('clears dirty when setSharedParent reverts back to the origin parentTabId', () => withLauncher(async ({ first, drafts, launcher }) => {
    const d = drafts.openDraft({
      workspaceId: first,
      tileId: 'tile-parent',
      mode: 'agent',
      parentTabId: 'parent-1',
    })
    expect(isDraftDirty(d)).toBe(false)
    launcher.setSharedParent(d, { placement: 'top-level', lastParentTabId: 'parent-1' })
    expect(isDraftDirty(d)).toBe(true)
    launcher.setSharedParent(d, { placement: 'child', status: 'selected', tabId: 'parent-1' })
    expect(isDraftDirty(d)).toBe(false)
  }))

  it('captures binary attachment cache before closeDraft clears it and passes it to onDraftClosed', () => withLauncher(async ({ first, drafts, launcher, onDraftClosed }) => {
    const d = drafts.openDraft({
      workspaceId: first,
      tileId: 'tile-att',
      mode: 'agent',
    })
    const attachment = testAttachment({ filename: 'clip.png', mimeType: 'image/png' })
    setAttachments(draftAttachmentKey(d.id), [attachment])
    drafts.edit(d.id, {
      attachments: [
        {
          id: attachment.id,
          filename: attachment.filename,
          mimeType: attachment.mimeType,
          size: attachment.size,
        },
      ],
    })
    launcher.close(d)
    expect(drafts.get(d.id)).toBeUndefined()
    // Closing evicted the live attachment cache.
    expect(getAttachments(draftAttachmentKey(d.id))).toEqual([])
    expect(onDraftClosed).toHaveBeenCalledOnce()
    const [snapshot, savedAttachments] = onDraftClosed.mock.calls[0]!
    expect(snapshot.forms.agent.attachments).toHaveLength(1)
    expect(savedAttachments.map((att: { filename: string }) => att.filename)).toEqual(['clip.png'])
  }))

  it('primes the keyboard during the original tap and cancels it on a refused promotion', () => withLauncher(async ({ a, drafts, launcher, creation }) => {
    drafts.update(a.id, { mode: 'terminal' })
    const proof = deferred<bigint>()
    vi.spyOn(getLayoutBridge()!, 'awaitPlacement').mockReturnValue(proof.promise)
    const cancel = vi.fn()
    const prime = vi.spyOn(softKeyboard, 'primeSoftKeyboardForFocusTransfer').mockReturnValue(cancel)
    const send = vi.spyOn(creation, 'openTerminal')
    const pending = launcher.submit(a, { workerId: 'host', request: {}, onError: vi.fn() })
    expect.soft(prime).toHaveBeenCalledOnce()
    expect(send).not.toHaveBeenCalled()
    proof.reject(new Error('changed'))
    expect(await pending).toBe(false)
    expect(cancel).toHaveBeenCalledOnce()
    expect(send).not.toHaveBeenCalled()
  }))

  it.each(['agent', 'terminal'] as const)('awaits a promotion once before a background %s launch', mode => withLauncher(async ({ first, drafts, launcher, creation, layout }) => {
    const tileId = layout.firstLeafIdFor(first)!
    const draft = drafts.openDraft({ workspaceId: first, tileId, mode, workerId: 'host', workingDir: '/repo' })
    const proof = deferred<bigint>()
    vi.spyOn(getLayoutBridge()!, 'awaitPlacement').mockReturnValue(proof.promise)
    const send = vi.fn((origin: Parameters<typeof creation.openAgent>[0] | Parameters<typeof creation.openTerminal>[0]) => {
      origin.draftOrigin?.onPrepared('launched', mode === 'agent' ? TabType.AGENT : TabType.TERMINAL, 'host', async () => false)
      return Promise.resolve(true)
    })
    vi.spyOn(creation, 'openAgent').mockImplementation(send)
    vi.spyOn(creation, 'openTerminal').mockImplementation(send)
    const submit = () => launcher.submit(draft, { workerId: 'host', request: {} as never, onError: vi.fn() }, undefined, { background: true })
    const result = submit()
    expect(submit()).toBe(result)
    expect(send).not.toHaveBeenCalled()
    expect(drafts.all().some(item => item.detached)).toBe(false)
    expect(draft.phase).toBe('editing')
    launcher.bind(draft, mode).setScratch(true, false)
    proof.resolve(42n)
    expect(await result).toBe(true)
    expect(send).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ expectedLeafRev: 42n, select: false }))
  }))

  it.each(['commit', 'refuse'])('requests review after a projected destination disappears on %s', outcome => withLauncher(async ({ a, drafts, launcher, creation }) => {
    drafts.update(a.id, { mode: 'terminal' })
    const proof = deferred<bigint>()
    vi.spyOn(getLayoutBridge()!, 'awaitPlacement').mockReturnValue(proof.promise)
    vi.spyOn(drafts, 'effectiveTileId').mockReturnValueOnce('predicted')
    const send = vi.spyOn(creation, 'openTerminal')
    const pending = launcher.submit(a, { workerId: 'host', request: {}, onError: vi.fn() })
    if (outcome === 'commit')
      proof.resolve(10n)
    else
      proof.reject(new Error('promotion refused'))
    expect(await pending).toBe(false)
    expect(a.review).toContain('Review the destination')
    expect(send).not.toHaveBeenCalled()
  }))

  it.each(['commit', 'refuse'])('keeps the new submission when a prior draft version settles with %s', outcome => withLauncher(async ({ a, drafts, launcher, creation }) => {
    drafts.update(a.id, { mode: 'agent' })
    drafts.edit(a.id, { prompt: 'first' })
    const old = deferred<bigint>()
    const current = deferred<bigint>()
    const placement = vi.spyOn(getLayoutBridge()!, 'awaitPlacement').mockReturnValueOnce(old.promise).mockReturnValue(current.promise)
    const send = vi.spyOn(creation, 'openAgent').mockResolvedValue(true)
    const submit = () => launcher.submit(a, { workerId: 'host', request: {} as never, onError: vi.fn() })
    const previous = submit()
    drafts.edit(a.id, { prompt: 'second' })
    const replacement = submit()
    expect(replacement).not.toBe(previous)
    if (outcome === 'commit')
      old.resolve(10n)
    else
      old.reject(new Error('old destination changed'))
    expect(await previous).toBe(false)
    expect(a.review).toBe('')
    expect(submit()).toBe(replacement)
    expect(placement).toHaveBeenCalledTimes(2)
    expect(send).not.toHaveBeenCalled()
    current.resolve(11n)
    expect(await replacement).toBe(true)
    expect(send).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ expectedLeafRev: 11n }))
  }))

  it.each(['edit', 'scratch', 'parent', 'mode', 'account', 'refusal'])('cancels a dependent background launch on %s', scenario => withLauncher(async ({ a, drafts, launcher, creation }) => {
    drafts.update(a.id, { mode: 'agent' })
    drafts.edit(a.id, { prompt: 'hold' })
    const proof = deferred<bigint>()
    vi.spyOn(getLayoutBridge()!, 'awaitPlacement').mockReturnValue(proof.promise)
    const send = vi.spyOn(creation, 'openAgent').mockResolvedValue(false)
    const result = launcher.submit(a, { workerId: 'host', request: {} as never, onError: vi.fn() }, undefined, { background: true })
    if (scenario === 'account')
      drafts.clearAccount()
    if (scenario === 'edit')
      drafts.edit(a.id, { prompt: 'changed' })
    if (scenario === 'scratch')
      launcher.bind(a, 'agent').setScratch(true)
    if (scenario === 'parent')
      launcher.setSharedParent(a, { placement: 'top-level' })
    if (scenario === 'mode') {
      launcher.changeMode(a, 'terminal')
      launcher.changeMode(a, 'agent')
    }
    if (scenario === 'refusal')
      proof.reject(new Error('rejected'))
    else
      proof.resolve(42n)
    expect(await result).toBe(false)
    expect(send).not.toHaveBeenCalled()
    expect(drafts.all().some(item => item.detached)).toBe(false)
    if (scenario !== 'account')
      expect(a.forms.agent.prompt).toBe(scenario === 'edit' ? 'changed' : 'hold')
  }))

  it('runs background launches with select:false, unique retryKey, skip cross-mode confirm, and clean failure routing', () => withLauncher(async ({ first, drafts, launcher, creation, layout }) => {
    using infoToast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    using notifToast = vi.spyOn(toast, 'showWarningNotificationToast').mockImplementation(() => {})
    const tileId = layout.firstLeafIdFor(first)!
    const d = drafts.openDraft({
      workspaceId: first,
      tileId,
      mode: 'agent',
      workerId: 'host',
      workingDir: '/repo',
    })
    drafts.edit(d.id, { prompt: 'Background prompt 1' })
    // Also edit terminal mode to verify cross-mode confirm is skipped in background mode.
    drafts.update(d.id, { mode: 'terminal' })
    drafts.edit(d.id, { shellStartDir: 'sub' })
    drafts.update(d.id, { mode: 'agent' })

    const attachment = testAttachment({ filename: 'shot.png', mimeType: 'image/png' })
    setAttachments(draftAttachmentKey(d.id), [attachment])
    drafts.edit(d.id, {
      attachments: [
        {
          id: attachment.id,
          filename: attachment.filename,
          mimeType: attachment.mimeType,
          size: attachment.size,
        },
      ],
    })

    // 1. Synchronous pre-onPrepared failure rolls back cleanly without detached toast or losing source attachments.
    const onInputError = vi.fn()
    using openAgentSpy = vi.spyOn(creation, 'openAgent').mockImplementationOnce((origin) => {
      origin.onError(new Error('Sync validation failed'))
      return Promise.resolve(false)
    })
    const syncStarted = await launcher.submit(d, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: onInputError,
    }, undefined, { background: true })
    expect(syncStarted).toBe(false)
    expect(onInputError).toHaveBeenCalledOnce()
    expect(d.forms.agent.error).toContain('Sync validation failed')
    expect(d.forms.agent.prompt).toBe('Background prompt 1')
    expect(getAttachments(draftAttachmentKey(d.id))).toHaveLength(1)
    expect(warnToast).not.toHaveBeenCalled()
    expect(notifToast).not.toHaveBeenCalled()
    expect(drafts.all().filter(item => item.detached)).toHaveLength(0)

    // 2. Confirmed background launch resolves immediately without awaiting onObserved, copies attachments, and resets source draft.
    let capturedOrigin: Parameters<typeof creation.openAgent>[0] | undefined
    const bgDeferred = deferred<boolean>()
    openAgentSpy.mockImplementationOnce((origin) => {
      capturedOrigin = origin
      origin.draftOrigin?.onPrepared('tab-bg-1', TabType.AGENT, 'host', async () => false)
      return bgDeferred.promise
    })
    const started = await launcher.submit(d, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: onInputError,
    }, undefined, { background: true })
    expect(started).toBe(true)
    expect(capturedOrigin?.select).toBe(false)
    expect(capturedOrigin?.retryKey).toMatch(/^launcher-bg:/)
    expect(d.forms.agent.prompt).toBe('')
    expect(d.forms.agent.attachments).toEqual([])
    expect(infoToast).toHaveBeenCalledWith('Launching tab in background')
    const detachedId = capturedOrigin!.draftOrigin!.id
    expect(detachedId).not.toBe(d.id)
    expect(getAttachments(draftAttachmentKey(detachedId))).toHaveLength(1)

    // 3. Async onParentInvalid followed immediately by onError deduplicates to ONE notification toast and unhides detached draft with detached: false.
    capturedOrigin!.onParentInvalid?.('parent-gone')
    capturedOrigin!.onError(new Error('Parent gone duplicate'))
    expect(notifToast).toHaveBeenCalledTimes(1)
    expect(warnToast).not.toHaveBeenCalled()
    const recovered = drafts.get(detachedId)
    expect(recovered?.hidden).toBe(false)
    expect(recovered?.detached).toBe(false)
    expect(recovered?.phase).toBe('editing')
    // Clicking the notification toast's "Open draft" selects the recovered draft.
    notifToast.mock.calls[0]?.[0].destination?.run()
    expect(drafts.selected(tileId)?.id).toBe(detachedId)
    bgDeferred.resolve(false)

    // 3b. Retrying the recovered detached:false draft in foreground keeps it visible if it fails definitively.
    let retryOrigin: Parameters<typeof creation.openAgent>[0] | undefined
    openAgentSpy.mockImplementationOnce((origin) => {
      retryOrigin = origin
      origin.draftOrigin?.onPrepared('tab-fg-retry', TabType.AGENT, 'host', async () => false)
      return Promise.resolve(false)
    })
    const retryPromise = launcher.submit(recovered!, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: vi.fn(),
    })
    await retryPromise
    expect(retryOrigin).toBeDefined()
    retryOrigin!.onError(new ChannelError('rpc', 'Still invalid', { code: Code.InvalidArgument }))
    expect(drafts.get(detachedId)).toBeDefined()
    expect(drafts.get(detachedId)?.hidden).toBe(false)
    expect(drafts.get(detachedId)?.phase).toBe('editing')

    // 3c. Transient (non-definitive) async background failure keeps the detached attempt hidden in pending() and emits showWarnToast only.
    drafts.selectDraft(d.id)
    drafts.edit(d.id, { prompt: 'Transient background prompt' })
    let transientOrigin: Parameters<typeof creation.openAgent>[0] | undefined
    openAgentSpy.mockImplementationOnce((origin) => {
      transientOrigin = origin
      origin.draftOrigin?.onPrepared('tab-bg-transient', TabType.AGENT, 'host', async () => false)
      return Promise.resolve(false)
    })
    expect(await launcher.submit(d, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: vi.fn(),
    }, undefined, { background: true })).toBe(true)
    const transientId = transientOrigin!.draftOrigin!.id
    transientOrigin!.onError(new Error('network blip'))
    expect(drafts.get(transientId)?.hidden).toBe(true)
    expect(drafts.get(transientId)?.phase).toBe('pending')
    expect(drafts.pending().some(item => item.id === transientId)).toBe(true)
    expect(warnToast).toHaveBeenCalledTimes(1)
    expect(notifToast).toHaveBeenCalledTimes(1)

    // 4. Async Terminal definitive failure removes detached even if inactive Agent form holds attachments, and calls showWarnToast.
    drafts.edit(d.id, {
      attachments: [
        {
          id: 'a2',
          filename: 'inactive.png',
          mimeType: 'image/png',
          size: 4,
        },
      ],
    })
    setAttachments(draftAttachmentKey(d.id), [testAttachment({ id: 'a2', filename: 'inactive.png', mimeType: 'image/png' })])
    drafts.selectDraft(d.id)
    drafts.update(d.id, { mode: 'terminal' })
    let termOrigin: Parameters<typeof creation.openTerminal>[0] | undefined
    using _openTermSpy = vi.spyOn(creation, 'openTerminal').mockImplementationOnce((origin) => {
      termOrigin = origin
      origin.draftOrigin?.onPrepared('tab-bg-term', TabType.TERMINAL, 'host', async () => false)
      return Promise.resolve(false)
    })
    const termStarted = await launcher.submit(d, {
      workerId: 'host',
      request: { workingDir: '/repo', shell: '/bin/sh' } as never,
      onError: vi.fn(),
    }, undefined, { background: true })
    expect(termStarted).toBe(true)
    const detachedTermId = termOrigin!.draftOrigin!.id
    termOrigin!.onError(new ChannelError('rpc', 'Shell missing', { code: Code.InvalidArgument }))
    expect(drafts.get(detachedTermId)).toBeUndefined()
    expect(warnToast).toHaveBeenCalledTimes(2)
  }))

  it('persists sticky git mode for a non-origin repository when stickyGitKey is supplied', () => withLauncher(async ({ launcher, drafts, first, publisher }) => {
    vi.spyOn(workerAgent, 'openAgent').mockImplementation(async (workerId, request) => {
      const id = request.creation!.tabId!
      return create(OpenAgentResponseSchema, {
        agent: {
          workerId,
          id,
          workingDir: '/other-repo',
          scratchId: '',
        },
        publication: publisher.publish(TabType.AGENT, id, { workerId }),
      })
    })
    const draft = launcher.open('agent', {
      workspaceId: first,
      workerId: 'host',
      workingDir: '/origin-repo',
      stickyKey: 'host:/origin-repo',
    })!
    drafts.edit(draft.id, {
      workingDir: '/other-repo',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'wt-other',
        worktreeBranchError: null,
        worktreeBaseBranch: 'refs/heads/main',
      },
    })
    const stickySet = vi.spyOn(browserStorage, 'localStorageSet')
    expect(await launcher.submit(draft, {
      workerId: 'host',
      request: { workingDir: '/other-repo' },
      onError: vi.fn(),
    }, undefined, { stickyGitKey: 'host:/other-repo' })).toBe(true)
    expect(stickySet).toHaveBeenCalledWith('workspace-git-mode:host:/other-repo', 'create-worktree')
  }))

  it('registers, invokes, and identity-guards draft refresh handlers', () => withLauncher(async ({ launcher, a }) => {
    expect(launcher.refresh('missing-draft')).toBeUndefined()

    const first = vi.fn(async () => {})
    const second = vi.fn(async () => {})
    const unregisterFirst = launcher.registerRefresh(a.id, first)
    await launcher.refresh(a.id)
    expect(first).toHaveBeenCalledOnce()

    const unregisterSecond = launcher.registerRefresh(a.id, second)
    // Stale cleanup from an earlier mount must not delete the newer handler.
    unregisterFirst()
    await launcher.refresh(a.id)
    expect(first).toHaveBeenCalledOnce()
    expect(second).toHaveBeenCalledOnce()

    unregisterSecond()
    expect(launcher.refresh(a.id)).toBeUndefined()
  }))

  it('supports opening drafts without selecting them and closing drafts without Undo toast or sibling selection', () => withLauncher(async ({ launcher, drafts, first, a, onDraftClosed, focusTile, selectWorkspace }) => {
    const tile = a.tileId
    focusTile.mockClear()
    selectWorkspace.mockClear()

    const existing = launcher.open('agent', { workspaceId: first }, tile)!
    expect(drafts.selected(tile)?.id).toBe(existing.id)
    expect(focusTile).toHaveBeenCalledWith(tile, first)
    expect(selectWorkspace).not.toHaveBeenCalled()

    focusTile.mockClear()
    const background = launcher.open('terminal', { workspaceId: first, workerId: 'host', workingDir: '/bg' }, tile, { select: false })!
    expect(background.mode).toBe('terminal')
    expect(drafts.selected(tile)?.id).toBe(existing.id)
    expect(focusTile).not.toHaveBeenCalled()
    expect(selectWorkspace).not.toHaveBeenCalled()

    drafts.editForm(background.id, 'terminal', { title: 'Edited Bg' })
    launcher.close(background, undefined, { showUndoToast: false, selectSibling: false })
    expect(drafts.get(background.id)).toBeUndefined()
    expect(onDraftClosed).toHaveBeenCalledWith(
      expect.objectContaining({ id: background.id }),
      [],
      { showUndoToast: false },
    )
  }))

  it('salvages unused authored modes via onDraftClosed on foreground commit and ignores config-only edits', () => withLauncher(async ({ launcher, drafts, creation, a, onDraftClosed }) => {
    // 1. Config-only edit in Agent mode (options/folder, no prompt): launching Terminal does not salvage.
    const configOnly = launcher.open('agent', { workerId: 'host', workingDir: '/repo' }, a.tileId)!
    drafts.editForm(configOnly.id, 'agent', {
      options: { effort: 'high' },
    })
    launcher.changeMode(configOnly, 'terminal')
    using openTerminalSpy = vi.spyOn(creation, 'openTerminal').mockImplementation(async (origin) => {
      origin.onCommitted?.({} as never, () => true, '/repo')
      origin.onObserved?.()
      return true
    })
    expect(await launcher.submit(configOnly, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: vi.fn(),
    })).toBe(true)
    expect(onDraftClosed).not.toHaveBeenCalled()

    // 2. Authored Agent prompt + attachment: launching Terminal salvages Agent draft with reset Terminal form.
    const authored = launcher.open('agent', { workerId: 'host', workingDir: '/repo' }, a.tileId)!
    const attachment = testAttachment({ filename: 'spec.png', mimeType: 'image/png' })
    setAttachments(draftAttachmentKey(authored.id), [attachment])
    drafts.editForm(authored.id, 'agent', {
      prompt: 'Refactor auth middleware',
      attachments: [
        {
          id: attachment.id,
          filename: attachment.filename,
          mimeType: attachment.mimeType,
          size: attachment.size,
        },
      ],
    })
    launcher.changeMode(authored, 'terminal')
    drafts.editForm(authored.id, 'terminal', { initialCommand: 'git status' })

    // Failed launch before commit must NOT salvage.
    openTerminalSpy.mockImplementationOnce(async () => false)
    expect(await launcher.submit(authored, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: vi.fn(),
    })).toBe(false)
    expect(onDraftClosed).not.toHaveBeenCalled()

    // Committed launch salvages the unused Agent draft with a fresh ID and clean Terminal form.
    expect(await launcher.submit(authored, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: vi.fn(),
    })).toBe(true)
    expect(onDraftClosed).toHaveBeenCalledOnce()
    const [snapshot, savedAttachments, closeOpts] = onDraftClosed.mock.calls[0]!
    expect(snapshot.id).not.toBe(authored.id)
    expect(snapshot.mode).toBe('agent')
    expect(snapshot.forms.agent.prompt).toBe('Refactor auth middleware')
    expect(snapshot.forms.terminal.initialCommand).toBe('')
    expect(savedAttachments.map((att: { filename: string }) => att.filename)).toEqual(['spec.png'])
    expect(closeOpts).toEqual({
      showUndoToast: true,
      toastMessage: 'Saved unused Agent draft: Refactor auth middleware',
      toastActionLabel: 'Restore',
    })
  }))

  it('carries selected Worker and folder between Agent and Terminal when the target mode is untouched', () => withLauncher(async ({ launcher, drafts, a }) => {
    const d = launcher.open('agent', {}, a.tileId)!
    drafts.editForm(d.id, 'agent', {
      workerId: 'w-2',
      workingDir: '/srv/project',
      checkoutPinId: 'pin-2',
      directoryChoice: 'selected',
    })
    launcher.changeMode(d, 'terminal')
    expect(d.forms.terminal).toMatchObject({
      workerId: 'w-2',
      workingDir: '/srv/project',
      checkoutPinId: 'pin-2',
      directoryChoice: 'selected',
    })

    // The scratch choice holds for both modes. The Worker refuses a scratch launch with a
    // folder, so the folder and the Git choice of the other mode disappear.
    const scratchDraft = launcher.open('agent', {}, a.tileId)!
    drafts.editForm(scratchDraft.id, 'agent', { workerId: 'w-2', workingDir: '' })
    drafts.editForm(scratchDraft.id, 'terminal', { git: initialIntentForMode(GitMode.CreateWorktree) })
    drafts.update(scratchDraft.id, { scratch: true })
    launcher.changeMode(scratchDraft, 'terminal')
    expect(scratchDraft.scratch).toBe(true)
    expect(scratchDraft.forms.terminal).toMatchObject({ workerId: 'w-2', workingDir: '', checkoutPinId: '' })
    expect(scratchDraft.forms.terminal.git).toBeUndefined()
    launcher.changeMode(scratchDraft, 'agent')
    expect(scratchDraft.scratch).toBe(true)
    expect(scratchDraft.forms.agent.workingDir).toBe('')

    // A previous scratch folder is not an ordinary folder, so it does not carry into Terminal.
    const retainedDraft = launcher.open('agent', {}, a.tileId)!
    drafts.editForm(retainedDraft.id, 'agent', {
      workerId: 'w-2',
      workingDir: '/scratch/retained-1',
      directoryChoice: 'retained',
    })
    launcher.changeMode(retainedDraft, 'terminal')
    expect(retainedDraft.forms.terminal.workingDir).toBe('')

    // Terminal -> Agent carries location when Agent is untouched, and never overwrites a dirty target.
    const termDraft = launcher.open('terminal', {}, a.tileId)!
    drafts.editForm(termDraft.id, 'terminal', {
      workerId: 'w-3',
      workingDir: '/srv/term-repo',
      checkoutPinId: 'pin-3',
      directoryChoice: 'selected',
    })
    launcher.changeMode(termDraft, 'agent')
    expect(termDraft.forms.agent).toMatchObject({
      workerId: 'w-3',
      workingDir: '/srv/term-repo',
      checkoutPinId: 'pin-3',
      directoryChoice: 'selected',
    })
    drafts.editForm(termDraft.id, 'agent', {
      workerId: 'w-4',
      workingDir: '/srv/agent-override',
      directoryChoice: 'selected',
    })
    launcher.changeMode(termDraft, 'terminal')
    expect(termDraft.forms.terminal.workingDir).toBe('/srv/term-repo')
  }))

  // The Worker refuses a scratch launch that also has one of these fields, and Scratch hides
  // the field of the session, so the user could not see the cause.
  it('clears each field that a scratch launch cannot carry when Scratch crosses a mode switch', () => withLauncher(async ({ launcher, drafts, a }) => {
    const noFolder = { workingDir: '', checkoutPinId: '', directoryChoice: 'suggested', initialGitMode: GitMode.Current } as const
    const folder = {
      workerId: 'w-2',
      workingDir: '/srv/repo',
      checkoutPinId: 'pin-2',
      directoryChoice: 'selected',
      git: initialIntentForMode(GitMode.CreateWorktree),
      initialGitMode: GitMode.CreateWorktree,
    } as const

    // Agent, with a folder, an extra folder, and a session. Then Terminal, Scratch, and Agent again.
    const agentFirst = launcher.open('agent', {}, a.tileId)!
    drafts.editForm(agentFirst.id, 'agent', { ...folder, additionalDirs: ['/srv/lib'], resume: 'session-1', prompt: 'Fix the parser' })
    launcher.changeMode(agentFirst, 'terminal')
    // Nothing leaves the agent form before Scratch reaches it.
    expect(agentFirst.forms.agent).toMatchObject({ additionalDirs: ['/srv/lib'], resume: 'session-1' })
    drafts.editForm(agentFirst.id, 'terminal', { workingDir: '' })
    drafts.update(agentFirst.id, { scratch: true })
    launcher.changeMode(agentFirst, 'agent')
    expect(agentFirst.forms.agent).toMatchObject({ ...noFolder, workerId: 'w-2', additionalDirs: [], resume: '', prompt: 'Fix the parser' })
    expect(agentFirst.forms.agent.git).toBeUndefined()

    // The same from the other side, with the folder in which the shell starts.
    const terminalFirst = launcher.open('terminal', {}, a.tileId)!
    drafts.editForm(terminalFirst.id, 'terminal', { ...folder, shellStartDir: '/srv/repo/sub', initialCommand: 'task test' })
    launcher.changeMode(terminalFirst, 'agent')
    drafts.editForm(terminalFirst.id, 'agent', { workingDir: '' })
    drafts.update(terminalFirst.id, { scratch: true })
    launcher.changeMode(terminalFirst, 'terminal')
    expect(terminalFirst.forms.terminal).toMatchObject({ ...noFolder, workerId: 'w-2', shellStartDir: '', initialCommand: 'task test' })
    expect(terminalFirst.forms.terminal.git).toBeUndefined()
  }))

  // The Browser form has no folder and no scratch choice, but the choice of the draft stays on.
  it('clears the same fields when Scratch reaches a form through the mode Browser', () => withLauncher(async ({ launcher, drafts, a }) => {
    const folder = { workerId: 'w-2', workingDir: '/srv/repo', checkoutPinId: 'pin-2', directoryChoice: 'selected' } as const
    const noFolder = { workerId: 'w-2', workingDir: '', checkoutPinId: '', directoryChoice: 'suggested' } as const

    const agentFirst = launcher.open('agent', {}, a.tileId)!
    drafts.editForm(agentFirst.id, 'agent', { ...folder, additionalDirs: ['/srv/lib'], resume: 'session-1', prompt: 'Fix the parser' })
    launcher.changeMode(agentFirst, 'terminal')
    drafts.update(agentFirst.id, { scratch: true })
    launcher.changeMode(agentFirst, 'browser')
    launcher.changeMode(agentFirst, 'agent')
    expect(agentFirst.forms.agent).toMatchObject({ ...noFolder, additionalDirs: [], resume: '', prompt: 'Fix the parser' })

    const terminalFirst = launcher.open('terminal', {}, a.tileId)!
    drafts.editForm(terminalFirst.id, 'terminal', { ...folder, shellStartDir: '/srv/repo/sub', initialCommand: 'task test' })
    launcher.changeMode(terminalFirst, 'agent')
    drafts.update(terminalFirst.id, { scratch: true })
    launcher.changeMode(terminalFirst, 'browser')
    launcher.changeMode(terminalFirst, 'terminal')
    expect(terminalFirst.forms.terminal).toMatchObject({ ...noFolder, shellStartDir: '', initialCommand: 'task test' })
  }))

  it('salvages multiple unused authored modes and welcome-screen drafts after workspace adoption', () => withLauncher(async ({ launcher, drafts, creation, onDraftClosed, first }) => {
    using _openTerminal = vi.spyOn(creation, 'openTerminal').mockImplementation(async (origin) => {
      origin.onCommitted?.({} as never, () => true, '/repo')
      origin.onObserved?.()
      return true
    })

    // Welcome draft with both Agent prompt and Browser URL launches Terminal after ensureWorkspace adopts first.
    const welcome = launcher.welcomeDraft()
    drafts.editForm(welcome.id, 'agent', { prompt: 'Welcome agent prompt' })
    drafts.editForm(welcome.id, 'browser', { url: 'localhost:8080' })
    drafts.update(welcome.id, { mode: 'terminal' })

    expect(await launcher.submit(welcome, {
      workerId: 'host',
      request: { workingDir: '/repo' } as never,
      onError: vi.fn(),
    })).toBe(true)

    expect(onDraftClosed).toHaveBeenCalledTimes(2)
    const [agentSnap, , agentOpts] = onDraftClosed.mock.calls[0]!
    const [browserSnap, , browserOpts] = onDraftClosed.mock.calls[1]!
    expect(agentSnap.workspaceId).toBe(first)
    expect(agentSnap.mode).toBe('agent')
    expect(agentSnap.forms.agent.prompt).toBe('Welcome agent prompt')
    expect(agentSnap.forms.browser.url).toBe('')
    expect(agentOpts).toMatchObject({ showUndoToast: false })
    expect(browserSnap.workspaceId).toBe(first)
    expect(browserSnap.mode).toBe('browser')
    expect(browserSnap.forms.browser.url).toBe('localhost:8080')
    expect(browserSnap.forms.agent.prompt).toBe('')
    expect(browserOpts).toMatchObject({
      showUndoToast: true,
      toastMessage: 'Saved unused Browser draft: localhost:8080',
      toastActionLabel: 'Restore',
    })
  }))

  it('offers, restores, and dismisses saved closed drafts on empty drafts', () => withLauncher(async ({ launcher, drafts, closedTabs, onDismissUndoToast, first, a }) => {
    const saved = drafts.openDraft({
      workspaceId: first,
      tileId: a.tileId,
      workerId: 'host',
      workingDir: '/saved-repo',
      mode: 'agent',
      exact: true,
    })
    const attachment = testAttachment({ filename: 'note.png', mimeType: 'image/png' })
    drafts.editForm(saved.id, 'agent', {
      prompt: 'Saved prompt to restore',
      attachments: [
        {
          id: attachment.id,
          filename: attachment.filename,
          mimeType: attachment.mimeType,
          size: attachment.size,
        },
      ],
    })
    const savedSnap = structuredClone(unwrap(saved))
    drafts.remove(saved.id)

    // Multi-item closed entries are skipped in favor of single-draft entries.
    closedTabs.push({
      workspaceId: first,
      label: '2 tabs',
      items: [
        { kind: 'draft', label: 'a', draft: savedSnap },
        { kind: 'draft', label: 'b', draft: savedSnap },
      ],
    })
    const entry = closedTabs.push({
      workspaceId: first,
      label: 'Saved prompt to restore',
      items: [
        {
          kind: 'draft',
          label: 'Saved prompt to restore',
          draft: savedSnap,
          attachments: [attachment],
        },
      ],
    })!

    // Fork drafts never show a restore offer.
    const forkDraft = launcher.open('agent', { forkId: 'agent-1', workerId: 'host', workingDir: '/repo' }, a.tileId)!
    expect(launcher.restorableDraft(forkDraft)).toBeUndefined()
    drafts.remove(forkDraft.id)

    // Clean untargeted draft sees the offer, replaces the whole draft, copies attachments, and keeps Full view expanded.
    const fresh = launcher.open('agent', {}, a.tileId)!
    launcher.expand(fresh.id)
    expect(launcher.restorableDraft(fresh)).toEqual({
      entryId: entry.id,
      label: 'Saved prompt to restore',
    })
    expect(launcher.restoreSavedDraft(fresh)).toBe(true)
    expect(onDismissUndoToast).toHaveBeenCalledWith(entry.id)
    const restored = drafts.selected(a.tileId)!
    expect(restored.forms.agent.prompt).toBe('Saved prompt to restore')
    expect(restored.forms.agent.workingDir).toBe('/saved-repo')
    expect(getAttachments(draftAttachmentKey(restored.id))).toHaveLength(1)
    expect(launcher.isExpanded(restored.id)).toBe(true)
    expect(launcher.restorableDraft(restored)).toBeUndefined()

    // Targeted draft preserves its own folder and restores only the authored content and attachments.
    const entry2 = closedTabs.push({
      workspaceId: first,
      label: 'Saved prompt to restore',
      items: [
        {
          kind: 'draft',
          label: 'Saved prompt to restore',
          draft: savedSnap,
          attachments: [attachment],
        },
      ],
    })!
    const targeted = launcher.open('agent', { workerId: 'other', workingDir: '/targeted-repo' }, a.tileId)!
    expect(launcher.restorableDraft(targeted)).toEqual({
      entryId: entry2.id,
      label: 'Saved prompt to restore',
    })
    expect(launcher.restoreSavedDraft(targeted)).toBe(true)
    expect(targeted.forms.agent.prompt).toBe('Saved prompt to restore')
    expect(targeted.forms.agent.workingDir).toBe('/targeted-repo')
    expect(targeted.forms.agent.workerId).toBe('other')
    expect(getAttachments(draftAttachmentKey(targeted.id))).toHaveLength(1)

    // A targeted draft gets the words of the user, and it asks for the task of the shared memory for its own folder.
    const task = { repository: 'acme/app', workerId: 'host', workingDir: '/saved-repo', taskId: 'task-1', text: 'Write facts. --task task-1' }
    const withTask = structuredClone(savedSnap)
    Object.assign(withTask.forms.agent, { prompt: `Be short.\n\n${task.text}`, memoryTask: task, attachments: [] })
    closedTabs.push({ workspaceId: first, label: 'Be short.', items: [{ kind: 'draft', label: 'Be short.', draft: withTask }] })
    const again = launcher.open('agent', { workerId: 'other', workingDir: '/targeted-repo' }, a.tileId)!
    expect(launcher.restoreSavedDraft(again)).toBe(true)
    expect(again.forms.agent).toMatchObject({ prompt: 'Be short.', memoryTask: newMemoryTask('acme/app') })

    // Targeted Browser restore populates only url.
    const savedBrowser = drafts.openDraft({
      workspaceId: first,
      tileId: a.tileId,
      workerId: 'host',
      mode: 'browser',
    }, [], undefined, false)
    drafts.editForm(savedBrowser.id, 'browser', { url: 'localhost:4327' })
    const browserSnap = structuredClone(unwrap(savedBrowser))
    drafts.remove(savedBrowser.id)
    closedTabs.push({
      workspaceId: first,
      label: 'localhost:4327',
      items: [
        { kind: 'draft', label: 'localhost:4327', draft: browserSnap },
      ],
    })
    const targetedBrowser = launcher.open('browser', { workerId: 'other' }, a.tileId)!
    expect(launcher.restoreSavedDraft(targetedBrowser)).toBe(true)
    expect(targetedBrowser.forms.browser.url).toBe('localhost:4327')
    expect(targetedBrowser.forms.browser.workerId).toBe('other')

    // Dismiss removes the entry and dismisses any active Undo toast.
    const entry3 = closedTabs.push({
      workspaceId: first,
      label: 'Saved prompt to restore',
      items: [
        { kind: 'draft', label: 'Saved prompt to restore', draft: savedSnap },
      ],
    })!
    const empty2 = launcher.open('agent', {}, a.tileId)!
    expect(launcher.dismissSavedDraft(empty2)).toBe(true)
    expect(closedTabs.forWorkspace(first).some(e => e.id === entry3.id)).toBe(false)
    expect(onDismissUndoToast).toHaveBeenCalledWith(entry3.id)
  }))

  it('selects and focuses a cross-workspace tile on foreground open, and skips both on background open', () => withLauncher(async ({ launcher, drafts, focusTile, selectWorkspace }) => {
    focusTile.mockClear()
    selectWorkspace.mockClear()

    const bg = launcher.open('agent', { workspaceId: 'other' }, 'tile-b', { select: false })!
    expect(bg.workspaceId).toBe('other')
    expect(selectWorkspace).not.toHaveBeenCalled()
    expect(focusTile).not.toHaveBeenCalled()

    const fg = launcher.open('agent', { workspaceId: 'other' })!
    expect(fg.workspaceId).toBe('other')
    expect(drafts.selected('tile-b')?.id).toBe(fg.id)
    expect(selectWorkspace).toHaveBeenCalledWith('other')
    expect(focusTile).toHaveBeenCalledWith('tile-b', 'other')
  }))

  it('does not record a launch directory write when submitting a scratch draft', () => withLauncher(async ({ a, launcher, drafts, publisher }) => {
    const write = vi.spyOn(browserStorage, 'localStorageSetIfChanged')
    vi.spyOn(workerAgent, 'openAgent').mockImplementation(async (workerId, request) => {
      const id = request.creation!.tabId!
      return create(OpenAgentResponseSchema, {
        agent: { workerId, id, workingDir: '/data/scratch/s-1', scratchId: 's-1' },
        publication: publisher.publish(TabType.AGENT, id, { workerId }),
      })
    })
    launcher.changeMode(a, 'agent')
    drafts.update(a.id, { scratch: true })
    expect(await launcher.submit(a, {
      workerId: 'host',
      request: { scratch: true },
      onError: vi.fn(),
    })).toBe(true)
    expect(launchDirectoryWrites(write)).toEqual([])
  }))

  it('re-verifies an unknown pin when opening a draft, reports checking while in flight, and unblocks on ready', () => withLauncher(async ({ launcher, pins, harness, first, a }) => {
    const workerId = generateId()
    const pinId = generateId()
    const ready = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{
        pinId,
        state: CheckoutPinState.READY,
        path: '/srv/leapmux',
        git: create(CheckoutPinGitDetailsSchema, {
          repoRoot: '/srv/leapmux',
          repoLabel: 'leapmux',
          branchName: 'main',
        }),
      }],
    })
    const recheck = deferred<typeof ready>()
    vi.spyOn(workerPrivate, 'resolveCheckoutPins')
      .mockResolvedValueOnce(ready)
      .mockRejectedValueOnce(new Error('transient reconnect failure'))
      .mockReturnValueOnce(recheck.promise)

    harness.mutateConfirmed(state => ({
      ...state,
      workspaces: {
        ...state.workspaces,
        [first]: {
          ...state.workspaces[first]!,
          pins: [{ pinId, workerId }],
        },
      },
    }))
    await settle()
    expect(pins.ready(pinId)).toBe(true)

    // Simulate a transient verification failure leaving the pin in 'unknown'.
    await pins.retryPin(pinId)
    expect(pins.ready(pinId)).toBe(false)

    // Opening a draft from the pinned folder starts re-verification and shows a checking notice until ready.
    const draft = launcher.open('agent', {
      workspaceId: first,
      workerId,
      workingDir: '/srv/leapmux',
      checkoutPinId: pinId,
    }, a.tileId)!
    expect(launcher.blocked(draft)).toBe('Checking this pinned location…')
    expect(await launcher.submit(draft, { workerId, request: { workingDir: '/srv/leapmux' }, onError: vi.fn() })).toBe(false)

    recheck.resolve(ready)
    await settle()
    expect(launcher.blocked(draft)).toBeUndefined()
  }))

  it('reports unavailable after failed pin verification and retries via launcher.refresh', () => withLauncher(async ({ launcher, harness, first, a }) => {
    const workerId = generateId()
    const pinId = generateId()
    const ready = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{
        pinId,
        state: CheckoutPinState.READY,
        path: '/srv/leapmux',
        git: create(CheckoutPinGitDetailsSchema, {
          repoRoot: '/srv/leapmux',
          repoLabel: 'leapmux',
          branchName: 'main',
        }),
      }],
    })
    const replaced = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{ pinId, state: CheckoutPinState.REPLACED, path: '/srv/leapmux' }],
    })
    vi.spyOn(workerPrivate, 'resolveCheckoutPins')
      .mockResolvedValueOnce(replaced)
      .mockResolvedValueOnce(ready)

    harness.mutateConfirmed(state => ({
      ...state,
      workspaces: {
        ...state.workspaces,
        [first]: {
          ...state.workspaces[first]!,
          pins: [{ pinId, workerId }],
        },
      },
    }))
    await settle()

    const draft = launcher.open('agent', {
      workspaceId: first,
      workerId,
      workingDir: '/srv/leapmux',
      checkoutPinId: pinId,
    }, a.tileId)!
    expect(launcher.blocked(draft)).toBe('This pinned location is unavailable. Choose a folder again.')

    // Clicking refresh retries the pin even without a registered field refresh handler.
    await launcher.refresh(draft.id)
    expect(launcher.blocked(draft)).toBeUndefined()

    // Once ready, refresh without a registered handler returns undefined.
    expect(launcher.refresh(draft.id)).toBeUndefined()

    // When a field handler is registered, refresh runs both the handler and pin retry.
    vi.spyOn(workerPrivate, 'resolveCheckoutPins').mockResolvedValueOnce(ready)
    const fieldRefresh = vi.fn()
    const unregister = launcher.registerRefresh(draft.id, fieldRefresh)
    await launcher.refresh(draft.id)
    expect(fieldRefresh).toHaveBeenCalledOnce()
    unregister()
  }))

  it('re-verifies an unknown pin on changeMode and restoreSavedDraft', () => withLauncher(async ({ launcher, drafts, closedTabs, pins, harness, first, a }) => {
    const workerId = generateId()
    const pinId = generateId()
    const ready = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{
        pinId,
        state: CheckoutPinState.READY,
        path: '/srv/leapmux',
        git: create(CheckoutPinGitDetailsSchema, {
          repoRoot: '/srv/leapmux',
          repoLabel: 'leapmux',
          branchName: 'main',
        }),
      }],
    })
    vi.spyOn(workerPrivate, 'resolveCheckoutPins')
      .mockResolvedValueOnce(ready)
      .mockRejectedValueOnce(new Error('transient 1'))
      .mockResolvedValueOnce(ready)
      .mockRejectedValueOnce(new Error('transient 2'))
      .mockResolvedValueOnce(ready)

    harness.mutateConfirmed(state => ({
      ...state,
      workspaces: {
        ...state.workspaces,
        [first]: {
          ...state.workspaces[first]!,
          pins: [{ pinId, workerId }],
        },
      },
    }))
    await settle()

    // Mode switch carrying a pin in 'unknown' state triggers re-verification.
    const d = launcher.open('agent', {
      workspaceId: first,
      workerId,
      workingDir: '/srv/leapmux',
      checkoutPinId: pinId,
    }, a.tileId)!
    await pins.retryPin(pinId)
    expect(pins.ready(pinId)).toBe(false)
    launcher.changeMode(d, 'terminal')
    await settle()
    expect(pins.ready(pinId)).toBe(true)

    // Restoring a closed draft whose pin is 'unknown' also triggers re-verification.
    const saved = drafts.openDraft({
      workspaceId: first,
      tileId: a.tileId,
      workerId,
      workingDir: '/srv/leapmux',
      checkoutPinId: pinId,
      mode: 'agent',
    }, [], undefined, false)
    drafts.editForm(saved.id, 'agent', { prompt: 'Restore me' })
    const snapshot = structuredClone(unwrap(saved))
    drafts.remove(saved.id)
    closedTabs.push({
      workspaceId: first,
      label: 'Restore me',
      items: [{ kind: 'draft', label: 'Restore me', draft: snapshot }],
    })
    await pins.retryPin(pinId)
    expect(pins.ready(pinId)).toBe(false)
    const empty = launcher.open('agent', {}, a.tileId)!
    expect(launcher.restoreSavedDraft(empty)).toBe(true)
    await settle()
    expect(pins.ready(pinId)).toBe(true)
  }))

  it('prompts for destination review when openFile placement resolves on a changed tile, and ignores stale rejection after edit', () => withLauncher(async ({ first, layout, drafts, launcher, openChildFile }) => {
    const fileDraft = drafts.openDraft({
      workspaceId: first,
      tileId: layout.firstLeafIdFor(first)!,
      workerId: 'host',
      workingDir: '/repo',
      mode: 'agent',
      parentTabId: 'parent-1',
    })
    launcher.setSharedParent(fileDraft, { placement: 'top-level' })
    // 1. Tile changed before proof resolved -> review prompt instead of silent drop.
    const proof1 = deferred<bigint>()
    vi.spyOn(getLayoutBridge()!, 'awaitPlacement').mockReturnValueOnce(proof1.promise)
    vi.spyOn(drafts, 'effectiveTileId').mockReturnValueOnce('predicted-tile')
    expect(launcher.changeMode(fileDraft, 'file')).toBe(false)
    proof1.resolve(12n)
    await Promise.resolve()
    await Promise.resolve()
    expect(openChildFile).not.toHaveBeenCalled()
    expect(fileDraft.review).toContain('Review the destination')

    // 2. Draft edited before proof rejected -> stale rejection must not set review.
    drafts.update(fileDraft.id, { review: '' })
    const proof2 = deferred<bigint>()
    vi.spyOn(getLayoutBridge()!, 'awaitPlacement').mockReturnValueOnce(proof2.promise)
    expect(launcher.changeMode(fileDraft, 'file')).toBe(false)
    drafts.edit(fileDraft.id, { prompt: 'edited after file click' })
    proof2.reject(new Error('old placement rejected'))
    await Promise.resolve()
    await Promise.resolve()
    expect(fileDraft.review).toBe('')
  }))
})
