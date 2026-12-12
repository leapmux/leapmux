import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { sectionClient, workspaceClient } from '~/api/clients'
import { workerAgent } from '~/api/workerRpc'
import { OpenAgentResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ListSectionsResponseSchema } from '~/generated/proto/leapmux/v1/section_pb'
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
    expect(resolveLaunchSeed({ workerId: 'other' }, current).workingDir).toBe('')
    expect(resolveLaunchSeed({ workerId: 'other', workingDir: '/repo ', checkoutPinId: 'pin' }, current)).toMatchObject({ workerId: 'other', workingDir: '/repo ', checkoutPinId: 'pin' })
  })
})

function withLauncher(run: (h: ReturnType<typeof setup> & { publisher: ReturnType<typeof createCanonicalTabPublisher> }) => Promise<void>) {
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
  const launcher = useLauncher({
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
    windows: stores.floatingWindowStore,
    first,
    a,
    b,
    launcher,
    drafts,
    list,
    browser,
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
})
