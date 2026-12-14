import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { describe, expect, it, vi } from 'vitest'
import { sectionClient, workspaceClient } from '~/api/clients'
import { workerAgent, workerTerminal } from '~/api/workerRpc'
import { draftAttachmentKey, getAttachments, setAttachments } from '~/components/chat/attachments'
import * as toast from '~/components/common/Toast'
import { rememberStickyGitMode } from '~/components/workspace/workspaceStartPoint'
import { OpenAgentResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ListSectionsResponseSchema } from '~/generated/proto/leapmux/v1/section_pb'
import { OpenTerminalRequestSchema, OpenTerminalResponseSchema, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { ListWorkspacesResponseSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { GitMode } from '~/hooks/useGitModeState'
import * as browserStorage from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createDraftTabStore, isDraftDirty } from '~/stores/draftTabs.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createSectionStore } from '~/stores/section.store'
import { createWorkspaceStore } from '~/stores/workspace.store'
import { deferred, settle } from '~/test-support/async'
import { seedWorkspace, withTestBridge } from '~/test-support/crdtBridge'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { loadLaunchDirectory, newTabBlockedReason, resolveLaunchSeed, useLauncher } from './useLauncher'
import { useWorkspaceLoader } from './useWorkspaceLoader'

describe('launcher placement', () => {
  it('holds submission until the original writable workspace has its own tree', () => {
    const ready = (id: string) => id === 'other'
    expect(newTabBlockedReason('', true, ready)).toMatch(/create a workspace first/i)
    expect(newTabBlockedReason('original', false, ready)).toContain('archived')
    expect(newTabBlockedReason('original', true, ready)).toContain('not ready')
    expect(newTabBlockedReason('other', true, ready)).toBeUndefined()
  })
  it('keeps an explicit Worker and never takes a directory from the other host', () => {
    const current = { workerId: 'w', workingDir: '/src' }
    expect(resolveLaunchSeed({}, current)).toMatchObject(current)
    const file = { workerId: 'w', workingDir: '', filePath: '/repo/file.txt' }
    expect(resolveLaunchSeed({}, file)).toMatchObject({ workerId: 'w', workingDir: '/repo', exact: false })
    expect(resolveLaunchSeed({ workerId: 'other' }, current).workingDir).toBe('')
    expect(resolveLaunchSeed({ workerId: 'other', workingDir: '/repo ', checkoutPinId: 'pin' }, current)).toMatchObject({ workerId: 'other', workingDir: '/repo ', checkoutPinId: 'pin' })
  })

  it('does not inherit the active tab workingDir for untargeted launcher opens, while honoring explicit targets', () => {
    const current = { workerId: 'w', workingDir: '/repo-worktrees/feature' }
    expect(resolveLaunchSeed({}, current, { inheritWorkingDir: false })).toMatchObject({
      workerId: 'w',
      workingDir: '',
      exact: false,
    })
    expect(resolveLaunchSeed({ workerId: 'other' }, current, { inheritWorkingDir: false })).toMatchObject({
      workerId: 'other',
      workingDir: '',
      exact: true,
    })
    expect(resolveLaunchSeed({ workerId: 'w', workingDir: '/repo-worktrees/feature' }, current, { inheritWorkingDir: false })).toMatchObject({
      workerId: 'w',
      workingDir: '/repo-worktrees/feature',
      exact: true,
    })
  })
})

type LauncherHarness = ReturnType<typeof setup> & { publisher: ReturnType<typeof createCanonicalTabPublisher> }

function withLauncher(run: (h: LauncherHarness) => Promise<void>) {
  return withTestBridge(async (harness) => {
    seedWorkspace(harness, 'other', 'tile-b')
    const h = setup(harness.workspaceId, harness.rootTileId)
    try {
      await settle()
      await run({
        ...h,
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
  const creation = createTestTabCreation(stores)
  const launcher = useLauncher({
    metadata: stores.metadata,
    drafts,
    view: stores.view,
    selection: stores.selection,
    layout: stores.layoutStore,
    creation,
    activeWorkspace: () => first,
    writable: id => sectionStore.state.items.some(item => item.workspaceId === id && item.sectionId === 'live'),
    ready: () => sectionStore.state.loaded && !sectionStore.state.loading && !sectionStore.state.error,
    retry: () => void loader.loadSections(),
    pins,
    selectWorkspace: vi.fn(),
    selectTab: vi.fn(),
    openChildFile: vi.fn(),
    browser,
    ensureWorkspace,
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
    launcher,
    creation,
    drafts,
    list,
    browser,
    ensureWorkspace,
    loader,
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

  it('inherits the active tab workingDir for untargeted browser drafts while leaving agent/terminal drafts blank', () => withLauncher(async ({ a, drafts, metadata, selection, view, launcher, publisher }) => {
    publisher.publish(TabType.AGENT, 'agent-1', { tileId: a.tileId, workerId: 'host' })
    metadata.patch('agent-1', { workingDir: '/repo/checkout' })
    const tab = view.forTile(a.tileId).find(t => t.id === 'agent-1')!
    selection.setActive(tab)
    drafts.selectReal(a.tileId)

    const browserDraft = launcher.open('browser', {}, a.tileId)
    expect(browserDraft?.forms.browser.workingDir).toBe('/repo/checkout')

    drafts.selectReal(a.tileId)
    const agentDraft = launcher.open('agent', {}, a.tileId)
    expect(agentDraft?.forms.agent.workingDir).toBe('')
    expect(agentDraft?.forms.browser.workingDir).toBe('/repo/checkout')
  }))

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
    expect(launcher.workspaceLabel('')).toBe('New workspace')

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

  it('closes a dirty draft immediately with a 5s Undo toast and protects slot B from fading toast A close clicks', () => withLauncher(async ({ a, drafts, launcher }) => {
    const mountedToasts: HTMLElement[] = []
    vi.stubGlobal('ot', {
      toast: {
        el: (el: HTMLElement) => {
          const clone = el.cloneNode(true) as HTMLElement
          document.body.appendChild(clone)
          mountedToasts.push(clone)
          return clone
        },
      },
    })
    try {
      launcher.changeMode(a, 'agent')
      drafts.edit(a.id, { prompt: 'First draft prompt' })
      launcher.close(a)

      // Closed immediately with zero confirm modal.
      expect(launcher.confirmation()).toBeUndefined()
      expect(drafts.get(a.id)).toBeUndefined()
      expect(launcher.hasUndoableDiscard()).toBe(true)
      expect(mountedToasts).toHaveLength(1)

      // Open and close a second dirty draft -> toast A is dismissed (fading), slot holds B.
      const second = launcher.open('agent', {}, a.tileId)!
      drafts.edit(second.id, { prompt: 'Second draft prompt' })
      launcher.close(second)
      expect(mountedToasts).toHaveLength(2)
      expect(mountedToasts[0]).toHaveAttribute('data-exiting')

      // Clicking the fading toast A's close button must NOT clear slot B.
      mountedToasts[0]!.querySelector<HTMLButtonElement>('[data-close]')!.click()
      expect(launcher.hasUndoableDiscard()).toBe(true)

      // Undo restores draft B cleanly.
      expect(launcher.undoLastDiscard()).toBe(true)
      expect(drafts.get(second.id)?.forms.agent.prompt).toBe('Second draft prompt')
      expect(launcher.hasUndoableDiscard()).toBe(false)

      // Account clear evicts any pending undo slot.
      launcher.close(drafts.get(second.id)!)
      expect(launcher.hasUndoableDiscard()).toBe(true)
      drafts.clearAccount()
      await settle()
      expect(launcher.hasUndoableDiscard()).toBe(false)
    }
    finally {
      for (const el of mountedToasts)
        el.remove()
      vi.unstubAllGlobals()
    }
  }))

  it('expires the Undo slot after 5s and applies remembered sticky Git mode without marking the draft dirty', () => withLauncher(async ({ a, drafts, launcher }) => {
    vi.useFakeTimers()
    const mountedToasts: HTMLElement[] = []
    vi.stubGlobal('ot', {
      toast: {
        el: (el: HTMLElement) => {
          const clone = el.cloneNode(true) as HTMLElement
          document.body.appendChild(clone)
          mountedToasts.push(clone)
          return clone
        },
      },
    })
    try {
      launcher.changeMode(a, 'agent')
      drafts.edit(a.id, { prompt: 'Expiring draft' })
      launcher.close(a)
      expect(launcher.hasUndoableDiscard()).toBe(true)

      vi.advanceTimersByTime(5_000)
      expect(launcher.hasUndoableDiscard()).toBe(false)
      expect(launcher.undoLastDiscard()).toBe(false)
      expect(mountedToasts[0]).toHaveAttribute('data-exiting')

      const stickyKey = 'ws-sticky-key'
      rememberStickyGitMode(stickyKey, GitMode.CreateWorktree)
      const stickyDraft = launcher.open('agent', { stickyKey }, a.tileId)!
      expect(stickyDraft.forms.agent.git?.mode).toBe(GitMode.CreateWorktree)
      expect(stickyDraft.forms.agent.initialGitMode).toBe(GitMode.CreateWorktree)
      expect(isDraftDirty(stickyDraft)).toBe(false)
    }
    finally {
      vi.useRealTimers()
      for (const el of mountedToasts)
        el.remove()
      vi.unstubAllGlobals()
    }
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

  it('captures and restores binary attachment cache before restoreDraft on Undo', () => withLauncher(async ({ first, drafts, launcher }) => {
    const d = drafts.openDraft({
      workspaceId: first,
      tileId: 'tile-att',
      mode: 'agent',
    })
    const bytes = new Uint8Array([1, 2, 3, 4])
    const file = new File([bytes], 'clip.png', { type: 'image/png' })
    setAttachments(draftAttachmentKey(d.id), [
      {
        id: 'att-1',
        file,
        filename: 'clip.png',
        mimeType: 'image/png',
        data: bytes,
        size: bytes.byteLength,
      },
    ])
    drafts.edit(d.id, {
      attachments: [
        {
          id: 'att-1',
          filename: 'clip.png',
          mimeType: 'image/png',
          size: bytes.byteLength,
        },
      ],
    })
    launcher.close(d)
    expect(drafts.get(d.id)).toBeUndefined()
    // Closing evicted the live attachment cache.
    expect(getAttachments(draftAttachmentKey(d.id))).toEqual([])

    expect(launcher.undoLastDiscard()).toBe(true)
    expect(drafts.get(d.id)?.forms.agent.attachments).toHaveLength(1)
    expect(getAttachments(draftAttachmentKey(d.id)).map(a => a.filename)).toEqual(['clip.png'])
  }))

  it('runs background launches with select:false, unique retryKey, skip cross-mode confirm, and clean failure routing', () => withLauncher(async ({ first, drafts, launcher, creation, layout }) => {
    using infoToast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    using warnToast = vi.spyOn(toast, 'showWarnToast').mockImplementation(() => {})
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

    const bytes = new Uint8Array([9, 8, 7])
    const file = new File([bytes], 'shot.png', { type: 'image/png' })
    setAttachments(draftAttachmentKey(d.id), [
      {
        id: 'att-bg',
        file,
        filename: 'shot.png',
        mimeType: 'image/png',
        data: bytes,
        size: bytes.byteLength,
      },
    ])
    drafts.edit(d.id, {
      attachments: [
        {
          id: 'att-bg',
          filename: 'shot.png',
          mimeType: 'image/png',
          size: bytes.byteLength,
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
    expect(launcher.confirmation()).toBeUndefined()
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
    // Recovered draft inherited the edited Terminal form, so foreground submit asks for cross-mode confirmation.
    launcher.answer(true)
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
    const inactiveBytes = new Uint8Array([1, 2, 3, 4])
    setAttachments(draftAttachmentKey(d.id), [
      {
        id: 'a2',
        filename: 'inactive.png',
        mimeType: 'image/png',
        size: 4,
        file: new File([inactiveBytes], 'inactive.png', { type: 'image/png' }),
        data: inactiveBytes,
      },
    ])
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
})
