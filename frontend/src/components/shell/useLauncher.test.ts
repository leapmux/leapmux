import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { sectionClient, workspaceClient } from '~/api/clients'
import { workerAgent, workerTerminal } from '~/api/workerRpc'
import { OpenAgentResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ListSectionsResponseSchema } from '~/generated/proto/leapmux/v1/section_pb'
import { OpenTerminalRequestSchema, OpenTerminalResponseSchema, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { ListWorkspacesResponseSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import * as browserStorage from '~/lib/browserStorage'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'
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
  const launcher = useLauncher({
    metadata: stores.metadata,
    drafts,
    view: stores.view,
    selection: stores.selection,
    layout: stores.layoutStore,
    creation: createTestTabCreation(stores),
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
    windows: stores.floatingWindowStore,
    first,
    a,
    b,
    launcher,
    drafts,
    list,
    browser,
    ensureWorkspace,
    loader,
  }
}

describe('launch eligibility', () => {
  it.each(['', 'retained'])('remembers only an ordinary confirmed primary with Scratch ID "%s"', scratchId => withLauncher(async ({ a, drafts, launcher, publisher }) => {
    const write = vi.spyOn(browserStorage, 'localStorageStore')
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
    const writes = write.mock.calls.filter(([key]) => key === 'launch-directory:host')
    expect(writes).toEqual(scratchId
      ? []
      : [
          ['launch-directory:host', '/canonical'],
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
    const write = vi.spyOn(browserStorage, 'localStorageStore')
    const older = await publishTerminal(h, h.a)
    const newer = await publishTerminal(h, h.b)
    expect(older).not.toBe(newer)
    h.metadata.patch(newer, { hydrated: true, terminalStatus: TerminalStatus.READY, workingDir: '/newer' })
    await settle()
    h.metadata.patch(older, { hydrated: true, terminalStatus: TerminalStatus.READY, workingDir: '/older' })
    await settle()
    expect(write.mock.calls.filter(([key]) => key === 'launch-directory:host')).toEqual([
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
    const write = vi.spyOn(browserStorage, 'localStorageStore')
    const terminalId = await publishTerminal(h, a)
    expect(write.mock.calls.filter(([key]) => key === 'launch-directory:host')).toEqual([])
    if (changed)
      drafts.clearAccount()
    if (status === TerminalStatus.READY) {
      metadata.patchLiveStatus(terminalId, { terminalStatus: status })
      await settle()
      expect(write.mock.calls.filter(([key]) => key === 'launch-directory:host')).toEqual([])
    }
    metadata.patch(terminalId, {
      hydrated: true,
      workingDir: '/confirmed',
      shellStartDir: '/other',
      terminalStatus: status,
    })
    await settle()
    const writes = () => write.mock.calls.filter(([key]) => key === 'launch-directory:host')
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
  it('applies a remembered primary after the user types while the lookup is pending', () => withLauncher(async ({ a, drafts, launcher }) => {
    const read = deferred<string>()
    vi.spyOn(browserStorage, 'localStorageLoad').mockReturnValueOnce(read.promise)
    launcher.changeMode(a, 'agent')
    const binding = launcher.bind(a, 'agent')
    const lookup = loadLaunchDirectory(binding, 'host')
    drafts.edit(a.id, { prompt: 'Keep this prompt' })
    read.resolve('/remembered')
    await lookup
    expect(binding.form).toMatchObject({ prompt: 'Keep this prompt', workingDir: '/remembered' })
  }))

  it('suggests the selected Worker’s directory after configuration edits', () => withLauncher(async ({ a, drafts, launcher }) => {
    launcher.changeMode(a, 'terminal')
    drafts.edit(a.id, { workerId: 'other', title: 'My terminal' })
    const read = vi.spyOn(browserStorage, 'localStorageLoad').mockResolvedValue('/other-primary')
    const binding = launcher.bind(a, 'terminal')
    await loadLaunchDirectory(binding, 'other')
    expect(read).toHaveBeenCalledWith('launch-directory:other')
    expect(binding.form.workingDir).toBe('/other-primary')
  }))

  it('does not replace a deliberately cleared primary with a delayed suggestion', () => withLauncher(async ({ a, drafts, launcher }) => {
    const read = deferred<string>()
    vi.spyOn(browserStorage, 'localStorageLoad').mockReturnValueOnce(read.promise)
    launcher.changeMode(a, 'agent')
    const binding = launcher.bind(a, 'agent')
    const lookup = loadLaunchDirectory(binding, 'host')
    drafts.edit(a.id, { workingDir: '/chosen', directoryChoice: 'selected' })
    drafts.edit(a.id, { workingDir: '', directoryChoice: 'selected' })
    read.resolve('/remembered')
    await lookup
    expect(binding.form.workingDir).toBe('')
  }))

  it.each(['worker', 'account', 'deletion'])('discards stale directory and selection results on %s change', change => withLauncher(async ({ a, b, launcher, drafts }) => {
    const read = deferred<string>()
    vi.spyOn(browserStorage, 'localStorageLoad').mockReturnValueOnce(read.promise)
    const old = launcher.bind(a, 'browser')
    const lookup = loadLaunchDirectory(old, 'host')
    const origin = drafts.originFor(b)
    const send = vi.fn()
    if (change === 'worker') {
      drafts.edit(a.id, { workerId: 'other' }, false)
    }
    else if (change === 'account') {
      origin.onPrepared('old', TabType.BROWSER, 'host', send)
      drafts.fail(b.id, 'unknown', false)
      drafts.clearAccount()
    }
    else {
      drafts.deleteWorkspace(a.workspaceId)
    }
    read.resolve('/private/old')
    await lookup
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
})
