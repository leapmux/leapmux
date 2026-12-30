import type { SectionItem } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { LayoutState } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { layoutClient, workspaceClient } from '~/api/clients'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GetLayoutSnapshotResponseSchema, NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { SectionItemSchema, SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { GetWorkspaceResponseSchema, ListArchivedWorkspacesResponseSchema, LocateTabResponseSchema, WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { emptyLayoutState, layoutStateFromSnapshot, withArchivedLayouts } from '~/lib/layout'
import { createSectionStore } from '~/stores/section.store'
import { deferred, settle } from '~/test-support/async'
import { createArchivedWorkspacesStore } from './archivedWorkspaces.store'

vi.mock('~/api/clients', () => ({
  layoutClient: { getLayoutSnapshot: vi.fn() },
  workspaceClient: { listArchivedWorkspaces: vi.fn(), getWorkspace: vi.fn(), locateTab: vi.fn() },
}))

const listPage = vi.mocked(workspaceClient.listArchivedWorkspaces)
const getWorkspace = vi.mocked(workspaceClient.getWorkspace)
const getLayout = vi.mocked(layoutClient.getLayoutSnapshot)
const locateTab = vi.mocked(workspaceClient.locateTab)

function row(id: string, pinned = false): Workspace {
  return create(WorkspaceSchema, { id, pinned })
}

function page(ids: readonly string[], nextCursor = '') {
  return create(ListArchivedWorkspacesResponseSchema, { workspaces: ids.map(id => row(id)), page: { nextCursor } })
}

function workspaceReply(id: string) {
  return create(GetWorkspaceResponseSchema, { workspace: row(id) })
}

function snapshot(ids: readonly string[]) {
  return create(GetLayoutSnapshotResponseSchema, {
    snapshot: {
      userId: 'user',
      rev: 1n,
      workspaces: ids.map(id => ({ workspaceId: id, rootNodeId: `root-${id}` })),
      nodes: ids.map(id => ({ nodeId: `root-${id}`, workspaceId: id, kind: NodeKind.LEAF })),
      tabs: ids.map(id => ({ tab: { tabType: TabType.AGENT, tabId: `tab-${id}` }, workspaceId: id, tileId: `root-${id}`, position: 'n' })),
    },
  })
}

function layoutOf(ids: readonly string[]): LayoutState {
  return ids.length === 0
    ? emptyLayoutState('user')
    : layoutStateFromSnapshot(snapshot(ids).snapshot!)
}

/** The Hub as this browser sees it. `active` and `archived` are the members of the two sections. */
interface HubView {
  active: readonly string[]
  archived: readonly string[]
  /** The workspaces of the live state, when a delta does not match the sections. */
  live?: readonly string[]
}

function setup(initial: HubView, open: string | null = null) {
  return createRoot((dispose) => {
    const [userId, setUserId] = createSignal<string | null>('user')
    const [activeId, setActiveId] = createSignal(open)
    const [liveRows, setLiveRows] = createSignal<Workspace[]>([])
    const [liveLayout, setLiveLayout] = createSignal<LayoutState | null>(null)
    const sectionStore = createSectionStore()
    sectionStore.setSections([
      create(SectionSchema, { id: 'live', sectionType: SectionType.WORKSPACES_IN_PROGRESS }),
      create(SectionSchema, { id: 'archive', sectionType: SectionType.WORKSPACES_ARCHIVED }),
    ])
    const items = (view: HubView): SectionItem[] => [
      ...view.active.map(id => create(SectionItemSchema, { workspaceId: id, sectionId: 'live', position: id })),
      ...view.archived.map(id => create(SectionItemSchema, { workspaceId: id, sectionId: 'archive', position: id })),
    ]
    /** One delta of the Hub, which changes everything at once. */
    const deliver = (view: HubView) => batch(() => {
      const live = view.live ?? view.active
      setLiveRows(live.map(id => liveRows().find(known => known.id === id) ?? row(id)))
      setLiveLayout(layoutOf(live))
      sectionStore.setItems(items(view))
      sectionStore.markLoaded()
    })
    deliver(initial)
    const archive = createArchivedWorkspacesStore({
      userId,
      sectionStore,
      liveWorkspaces: liveRows,
      liveLayout,
      activeWorkspaceId: activeId,
    })
    const rows = () => archive.rows().map(r => r.id).sort()
    const layouts = () => archive.layouts().flatMap(layout => Object.keys(layout.workspaces)).sort()
    return { dispose, archive, sectionStore, deliver, rows, layouts, setUserId, setActiveId, setLiveRows, setLiveLayout }
  })
}

beforeEach(() => {
  vi.resetAllMocks()
  listPage.mockResolvedValue(page([]))
  getWorkspace.mockRejectedValue(new Error('unexpected GetWorkspace'))
  getLayout.mockImplementation(async req => snapshot(req.workspaceIds!))
  locateTab.mockRejectedValue(new Error('unexpected LocateTab'))
})

describe('loading the archive', () => {
  it('asks nothing before the user opens the section', async () => {
    const h = setup({ active: ['a'], archived: ['x', 'y'] })
    await settle()
    expect(listPage).not.toHaveBeenCalled()
    expect(h.rows()).toEqual([])
    expect(h.archive.loading()).toBe(false)
    h.dispose()
  })

  it('shows each page when it arrives, and asks each page once', async () => {
    const second = deferred<ReturnType<typeof page>>()
    listPage.mockResolvedValueOnce(page(['x'], 'next')).mockReturnValueOnce(second.promise)
    const h = setup({ active: ['a'], archived: ['x', 'y'] })
    const loading = h.archive.load()
    void h.archive.load()
    await settle()
    expect(h.rows()).toEqual(['x'])
    expect(h.archive.loading()).toBe(true)
    second.resolve(page(['y']))
    await loading
    expect(h.rows()).toEqual(['x', 'y'])
    expect(h.archive.loaded()).toBe(true)
    expect(listPage.mock.calls.map(call => call[0].page?.cursor)).toEqual(['', 'next'])
    await h.archive.load()
    expect(listPage).toHaveBeenCalledTimes(2)
    h.dispose()
  })

  it('keeps the loaded pages after a failure, and starts again on a retry', async () => {
    listPage.mockResolvedValueOnce(page(['x'], 'next')).mockRejectedValueOnce(new Error('unavailable'))
    const h = setup({ active: [], archived: ['x', 'y'] })
    await h.archive.load()
    expect(h.archive.error()).toContain('unavailable')
    expect(h.archive.loading()).toBe(false)
    expect(h.rows()).toEqual(['x'])
    listPage.mockResolvedValueOnce(page(['x', 'y']))
    await h.archive.load()
    expect(h.archive.error()).toBeUndefined()
    expect(h.rows()).toEqual(['x', 'y'])
    h.dispose()
  })

  it('asks for no workspace that a later page delivers', async () => {
    const second = deferred<ReturnType<typeof page>>()
    listPage.mockResolvedValueOnce(page(['x'], 'next')).mockReturnValueOnce(second.promise)
    const h = setup({ active: ['a'], archived: ['x', 'y'] })
    const loading = h.archive.load()
    await settle()
    h.deliver({ active: ['a', 'b'], archived: ['x', 'y'] })
    await settle()
    expect(getWorkspace).not.toHaveBeenCalled()
    second.resolve(page(['y']))
    await loading
    expect(h.rows()).toEqual(['x', 'y'])
    h.dispose()
  })

  it('forgets everything when the account changes, also an answer that arrives later', async () => {
    const late = deferred<ReturnType<typeof page>>()
    listPage.mockReturnValueOnce(late.promise)
    const h = setup({ active: [], archived: ['x'] })
    const loading = h.archive.load()
    h.setUserId('other')
    expect(h.archive.loading()).toBe(false)
    late.resolve(page(['x']))
    await loading
    expect(h.rows()).toEqual([])
    expect(h.archive.error()).toBeUndefined()
    // The new account loads its own archive.
    listPage.mockResolvedValueOnce(page(['x']))
    await h.archive.load()
    expect(h.rows()).toEqual(['x'])
    h.dispose()
  })
})

describe('a workspace that enters the archive', () => {
  it.each([
    ['while the first page is in flight', false],
    ['after the pages loaded', true],
  ])('appears with its last live data %s', async (_label, loaded) => {
    const first = deferred<ReturnType<typeof page>>()
    listPage.mockReturnValueOnce(first.promise)
    const h = setup({ active: ['a', 'b'], archived: ['x'] })
    const loading = h.archive.load()
    if (loaded) {
      first.resolve(page(['x']))
      await loading
    }
    h.deliver({ active: ['a'], archived: ['x', 'b'] })
    expect(h.rows()).toContain('b')
    first.resolve(page(['x']))
    await loading
    expect(h.rows()).toEqual(['b', 'x'])
    expect(getWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it('appears also when the delta of the workspaces arrives before the one of the sections', async () => {
    const h = setup({ active: ['a', 'b'], archived: [] })
    await h.archive.load()
    h.setLiveRows([row('a')])
    h.setLiveLayout(layoutOf(['a']))
    expect(h.rows()).toEqual([])
    h.deliver({ active: ['a'], archived: ['b'] })
    expect(h.rows()).toEqual(['b'])
    h.dispose()
  })

  it('comes from the Hub when this browser never held it', async () => {
    getWorkspace.mockResolvedValue(workspaceReply('n'))
    const h = setup({ active: ['a'], archived: [] })
    await h.archive.load()
    h.deliver({ active: ['a'], archived: ['n'] })
    h.deliver({ active: ['a'], archived: ['n'] })
    await settle()
    expect(getWorkspace).toHaveBeenCalledExactlyOnceWith({ workspaceId: 'n' })
    expect(h.rows()).toEqual(['n'])
    h.dispose()
  })

  it('is asked for again at the next change after a failure', async () => {
    getWorkspace.mockRejectedValueOnce(new ConnectError('unavailable', Code.Unavailable))
    const h = setup({ active: ['a'], archived: [] })
    await h.archive.load()
    h.deliver({ active: ['a'], archived: ['n'] })
    await settle()
    getWorkspace.mockResolvedValueOnce(workspaceReply('n'))
    h.deliver({ active: ['a', 'b'], archived: ['n'] })
    await settle()
    expect(h.rows()).toEqual(['n'])
    expect(getWorkspace).toHaveBeenCalledTimes(2)
    h.dispose()
  })

  it('keeps the last live row when an older page arrives after it', async () => {
    const first = deferred<ReturnType<typeof page>>()
    listPage.mockReturnValueOnce(first.promise)
    const h = setup({ active: ['b'], archived: [] })
    h.setLiveRows([row('b', true)])
    const loading = h.archive.load()
    h.deliver({ active: [], archived: ['b'] })
    first.resolve(page(['b']))
    await loading
    expect(h.archive.rows()[0]!.pinned).toBe(true)
    h.dispose()
  })
})

describe('a workspace that leaves the archive', () => {
  async function openArchive(open: string | null = null) {
    listPage.mockResolvedValueOnce(page(['x', 'y']))
    const h = setup({ active: ['a'], archived: ['x', 'y'] }, open)
    await h.archive.load()
    await settle()
    return h
  }

  it('ends with its deletion on another device', async () => {
    const h = await openArchive()
    h.deliver({ active: ['a'], archived: ['y'] })
    expect(h.rows()).toEqual(['y'])
    h.dispose()
  })

  it('stays until the live state holds it after an Unarchive on another device', async () => {
    const h = await openArchive('x')
    h.deliver({ active: ['a', 'x'], live: ['a'], archived: ['y'] })
    expect(h.rows()).toEqual(['x', 'y'])
    expect(h.layouts()).toEqual(['x'])
    h.deliver({ active: ['a', 'x'], archived: ['y'] })
    expect(h.rows()).toEqual(['y'])
    expect(h.layouts()).toEqual([])
    h.dispose()
  })

  it('does not return with a page that arrives after its deletion', async () => {
    const late = deferred<ReturnType<typeof page>>()
    listPage.mockReturnValueOnce(late.promise)
    const h = setup({ active: [], archived: ['x', 'y'] })
    const loading = h.archive.load()
    h.deliver({ active: [], archived: ['y'] })
    late.resolve(page(['x', 'y']))
    await loading
    expect(h.rows()).toEqual(['y'])
    h.dispose()
  })

  it('does not return with an answer of GetWorkspace that arrives after its deletion', async () => {
    const late = deferred<ReturnType<typeof create<typeof GetWorkspaceResponseSchema>>>()
    getWorkspace.mockReturnValueOnce(late.promise)
    const h = setup({ active: [], archived: [] })
    await h.archive.load()
    h.deliver({ active: [], archived: ['n'] })
    await settle()
    h.deliver({ active: [], archived: [] })
    late.resolve(workspaceReply('n'))
    await settle()
    expect(h.rows()).toEqual([])
    h.dispose()
  })
})

describe('the open workspace', () => {
  it.each([
    ['in one delta', false],
    ['with the layout before the sections', true],
  ])('keeps its row and its layout when somebody archives it %s', (_label, split) => {
    const h = setup({ active: ['a', 'b'], archived: [] }, 'b')
    if (split) {
      h.setLiveLayout(layoutOf(['a']))
      expect(h.layouts()).toEqual(['b'])
    }
    h.deliver({ active: ['a'], archived: ['b'] })
    // The user never opened the archive.
    expect(h.rows()).toEqual(['b'])
    expect(h.layouts()).toEqual(['b'])
    expect(Object.keys(h.archive.layouts()[0]!.tabs)).toEqual(['tab-b'])
    expect(getLayout).not.toHaveBeenCalled()
    h.dispose()
  })

  it('stays with its tabs when another delta arrives', () => {
    const h = setup({ active: ['a', 'b'], archived: [] }, 'b')
    h.deliver({ active: ['a'], archived: ['b'] })
    const layouts = h.archive.layouts()
    h.deliver({ active: ['a', 'c'], archived: ['b'] })
    expect(h.rows()).toEqual(['b'])
    // The same list, so nothing that reads it renders again.
    expect(h.archive.layouts()).toBe(layouts)
    h.dispose()
  })

  it('ends when somebody deletes it', () => {
    const h = setup({ active: ['a', 'b'], archived: [] }, 'b')
    h.deliver({ active: ['a'], archived: [] })
    expect(h.rows()).toEqual([])
    expect(h.layouts()).toEqual([])
    h.dispose()
  })

  it('gets its layout from the Hub when the user opens an archived workspace', async () => {
    listPage.mockResolvedValueOnce(page(['x']))
    const h = setup({ active: ['a'], archived: ['x'] }, 'a')
    await h.archive.load()
    expect(getLayout).not.toHaveBeenCalled()
    h.setActiveId('x')
    await settle()
    expect(getLayout).toHaveBeenCalledExactlyOnceWith({ workspaceIds: ['x'] })
    expect(h.layouts()).toEqual(['x'])
    // It stays for the next time.
    h.setActiveId('a')
    h.setActiveId('x')
    await settle()
    expect(getLayout).toHaveBeenCalledOnce()
    h.dispose()
  })

  it('asks for the layout again at the next change after a failure', async () => {
    listPage.mockResolvedValueOnce(page(['x']))
    getLayout.mockRejectedValueOnce(new ConnectError('unavailable', Code.Unavailable))
    const h = setup({ active: ['a'], archived: ['x'] })
    await h.archive.load()
    h.setActiveId('x')
    await settle()
    expect(h.layouts()).toEqual([])
    h.deliver({ active: ['a'], archived: ['x'] })
    await settle()
    expect(h.layouts()).toEqual(['x'])
    h.dispose()
  })
})

describe('loadLayout', () => {
  it.each([true, false])('protects a loaded archive from a buffered active graph with read first %s', async (readFirst) => {
    const h = setup({ active: ['live'], archived: ['x', 'cold'] })
    listPage.mockResolvedValueOnce(page(['x', 'cold']))
    await h.archive.load()
    await h.archive.loadLayout('x')
    const held = deferred<ReturnType<typeof snapshot>>()
    getLayout.mockReturnValueOnce(held.promise)
    const next = snapshot(['x', 'foreign'])
    next.snapshot!.rev = 13n
    next.snapshot!.tabs[0]!.position = 'z'
    h.sectionStore.setItems(['x', 'cold'].map(workspaceId =>
      create(SectionItemSchema, { workspaceId, sectionId: 'archive', archivedLayoutRev: 13n })))
    await settle()
    expect(getLayout).toHaveBeenCalledTimes(2)
    expect(getLayout).toHaveBeenLastCalledWith({ workspaceIds: ['x'] })
    if (readFirst) {
      held.resolve(next)
      await settle()
    }
    const stale = { ...layoutOf(['x', 'live']), rev: 12n }
    h.setLiveRows([row('x'), row('live')])
    h.setLiveLayout(stale)
    expect(h.layouts()).toEqual(['x'])
    expect(h.rows()).toEqual(['cold', 'x'])
    if (!readFirst) {
      held.resolve(next)
      await settle()
    }
    const combined = withArchivedLayouts(stale, h.archive.layouts(), h.archive.archivedIds())
    expect(combined?.tabs['tab-x']?.position).toBe('z')
    expect(stale.tabs['tab-x']?.position).toBe('n')
    expect(combined?.workspaces.foreign).toBeUndefined()
    h.setLiveLayout({ ...layoutOf(['live']), rev: 13n })
    expect(h.layouts()).toEqual(['x'])
    expect(getLayout).toHaveBeenCalledTimes(2)
    h.dispose()
  })

  it.each(['restore', 'account reset'])('discards the earlier scoped requirement after %s', async (scope) => {
    const h = setup({ active: [], archived: ['x'] })
    const stale = deferred<ReturnType<typeof snapshot>>()
    getLayout.mockReturnValueOnce(stale.promise)
    const pending = h.archive.refreshLayout('x', 10n)
    await settle()
    if (scope === 'restore') {
      h.deliver({ active: ['x'], archived: [] })
      h.deliver({ active: [], archived: ['x'] })
    }
    else {
      h.setUserId(null)
      h.setUserId('user')
    }
    const current = h.archive.refreshLayout('x')
    stale.reject(new Error('the earlier read failed'))
    await expect(pending).resolves.toBeUndefined()
    await current
    expect(h.layouts()).toEqual(['x'])
    expect(h.archive.error()).toBeUndefined()
    expect(getLayout).toHaveBeenCalledTimes(2)
    h.dispose()
  })

  it('waits for the highest revision requested by callers of one scoped read', async () => {
    const h = setup({ active: [], archived: ['x'] })
    const stale = deferred<ReturnType<typeof snapshot>>()
    const latest = deferred<ReturnType<typeof snapshot>>()
    getLayout.mockReturnValueOnce(stale.promise).mockReturnValueOnce(latest.promise)
    const initial = h.archive.refreshLayout('x', 1n)
    await settle()
    expect(h.archive.refreshLayout('x', 4n)).toBe(initial)
    expect(h.archive.refreshLayout('x', 2n)).toBe(initial)
    const intermediate = snapshot(['x'])
    intermediate.snapshot!.rev = 2n
    stale.resolve(intermediate)
    await settle()
    expect(h.archive.layout('x')).toBeUndefined()
    expect(getLayout).toHaveBeenCalledTimes(2)
    const covering = snapshot(['x'])
    covering.snapshot!.rev = 4n
    latest.resolve(covering)
    await initial
    expect(h.archive.layout('x')?.rev).toBe(4n)
    h.dispose()
  })

  it('retries an uncovered receipt when reopening a cached workspace', async () => {
    const h = setup({ active: [], archived: ['x'] })
    await h.archive.loadLayout('x')
    getLayout.mockRejectedValueOnce(new Error('unavailable'))
    await expect(h.archive.refreshLayout('x', 4n)).rejects.toThrow('unavailable')
    expect(h.archive.layout('x')?.rev).toBe(1n)
    const covering = snapshot(['x'])
    covering.snapshot!.rev = 4n
    getLayout.mockResolvedValueOnce(covering)
    await h.archive.loadLayout('x')
    expect(getLayout).toHaveBeenCalledTimes(3)
    expect(h.archive.layout('x')?.rev).toBe(4n)
    h.dispose()
  })

  it('shares one request, and asks nothing for a layout that is there', async () => {
    listPage.mockResolvedValueOnce(page(['x']))
    const h = setup({ active: ['a'], archived: ['x'] })
    await h.archive.load()
    await Promise.all([h.archive.loadLayout('x'), h.archive.loadLayout('x')])
    await h.archive.loadLayout('x')
    await h.archive.loadLayout('a')
    expect(getLayout).toHaveBeenCalledOnce()
    expect(h.layouts()).toEqual(['x'])
    h.dispose()
  })

  it('rejects when the Hub does not answer', async () => {
    getLayout.mockRejectedValueOnce(new Error('unavailable'))
    const h = setup({ active: [], archived: ['x'] })
    await expect(h.archive.loadLayout('x')).rejects.toThrow('unavailable')
    h.dispose()
  })
})

describe('loadWorkspace', () => {
  it.each(['success', 'failure'])('discards row read %s from an earlier archive lifetime', async (result) => {
    const h = setup({ active: [], archived: ['x'] })
    const stale = deferred<ReturnType<typeof workspaceReply>>()
    const latest = deferred<ReturnType<typeof workspaceReply>>()
    getWorkspace.mockReturnValueOnce(stale.promise).mockReturnValueOnce(latest.promise)
    const first = h.archive.loadWorkspace('x')
    const firstResult = first.then(() => undefined, (err: unknown) => err)
    h.deliver({ active: ['x'], archived: [], live: [] })
    h.deliver({ active: [], archived: ['x'] })
    const current = h.archive.loadWorkspace('x')
    if (result === 'success')
      stale.resolve(create(GetWorkspaceResponseSchema, { workspace: row('x', true) }))
    else
      stale.reject(new Error('the earlier read failed'))
    latest.resolve(workspaceReply('x'))
    expect(await firstResult).toBeUndefined()
    expect(getWorkspace).toHaveBeenCalledTimes(2)
    await current
    expect(h.archive.rows()).toEqual([row('x')])
    expect(getLayout).toHaveBeenCalledOnce()
    h.dispose()
  })

  it('loads one workspace of a closed archive, and nothing else of the archive', async () => {
    getWorkspace.mockImplementation(async req => workspaceReply(req.workspaceId!))
    const h = setup({ active: ['a'], archived: ['x', 'y'] })
    await Promise.all([h.archive.loadWorkspace('x'), h.archive.loadWorkspace('x')])
    expect(h.rows()).toEqual(['x'])
    expect(h.layouts()).toEqual(['x'])
    await h.archive.loadWorkspace('x')
    expect(getWorkspace).toHaveBeenCalledExactlyOnceWith({ workspaceId: 'x' })
    expect(getLayout).toHaveBeenCalledExactlyOnceWith({ workspaceIds: ['x'] })
    expect(listPage).not.toHaveBeenCalled()

    // The user can still open the archive, and then gets the others also.
    listPage.mockResolvedValueOnce(page(['x', 'y']))
    await h.archive.load()
    expect(h.rows()).toEqual(['x', 'y'])
    h.dispose()
  })

  it.each([
    ['active', 'a'],
    ['gone', 'deleted'],
  ])('asks nothing for a workspace that is %s', async (_label, id) => {
    const h = setup({ active: ['a'], archived: ['x'] })
    await h.archive.loadWorkspace(id)
    expect(getWorkspace).not.toHaveBeenCalled()
    expect(getLayout).not.toHaveBeenCalled()
    h.dispose()
  })

  it('loads the layout alone when the archive holds the row', async () => {
    listPage.mockResolvedValueOnce(page(['x']))
    const h = setup({ active: ['a'], archived: ['x'] })
    await h.archive.load()
    await h.archive.loadWorkspace('x')
    expect(getWorkspace).not.toHaveBeenCalled()
    expect(h.layouts()).toEqual(['x'])
    h.dispose()
  })

  it('holds no layout without its row when the Hub does not answer, and loads both on the next call', async () => {
    getWorkspace.mockRejectedValueOnce(new ConnectError('unavailable', Code.Unavailable))
    const h = setup({ active: ['a'], archived: ['x'] })
    await expect(h.archive.loadWorkspace('x')).rejects.toThrow('unavailable')
    expect(h.layouts()).toEqual([])
    getWorkspace.mockResolvedValueOnce(workspaceReply('x'))
    await h.archive.loadWorkspace('x')
    expect(h.rows()).toEqual(['x'])
    expect(h.layouts()).toEqual(['x'])
    h.dispose()
  })

  it.each([
    ['a deletion on another device', (h: ReturnType<typeof setup>) => h.deliver({ active: ['a'], archived: [] })],
    ['a change of the account', (h: ReturnType<typeof setup>) => h.setUserId('other')],
  ])('ends after %s during the load', async (_label, change) => {
    const late = deferred<ReturnType<typeof workspaceReply>>()
    getWorkspace.mockReturnValueOnce(late.promise)
    const h = setup({ active: ['a'], archived: ['x'] })
    const loading = h.archive.loadWorkspace('x')
    change(h)
    late.resolve(workspaceReply('x'))
    await loading
    expect(h.rows()).toEqual([])
    expect(h.layouts()).toEqual([])
    h.dispose()
  })
})

describe('loadWorkspaceOfTab', () => {
  const placeTab = (workspaceId: string) => locateTab.mockResolvedValue(create(LocateTabResponseSchema, { tab: { tab: { tabId: 't' }, workspaceId } }))

  it('loads the archived workspace that holds the tab', async () => {
    placeTab('x')
    getWorkspace.mockResolvedValueOnce(workspaceReply('x'))
    const h = setup({ active: ['a'], archived: ['x', 'y'] })
    await h.archive.loadWorkspaceOfTab('t')
    expect(locateTab).toHaveBeenCalledExactlyOnceWith({ tabId: 't' })
    expect(h.rows()).toEqual(['x'])
    expect(h.layouts()).toEqual(['x'])
    expect(listPage).not.toHaveBeenCalled()
    h.dispose()
  })

  it('does nothing for a tab of an active workspace, and for a tab that is gone', async () => {
    const h = setup({ active: ['a'], archived: ['x'] })
    placeTab('a')
    await h.archive.loadWorkspaceOfTab('t')
    locateTab.mockRejectedValueOnce(new ConnectError('tab not found', Code.NotFound))
    await h.archive.loadWorkspaceOfTab('t')
    expect(getWorkspace).not.toHaveBeenCalled()
    expect(getLayout).not.toHaveBeenCalled()
    h.dispose()
  })

  it('does not ask the Hub while no archived workspace lacks its layout', async () => {
    const h = setup({ active: ['a'], archived: [] })
    await h.archive.loadWorkspaceOfTab('t')
    getWorkspace.mockResolvedValueOnce(workspaceReply('x'))
    h.deliver({ active: ['a'], archived: ['x'] })
    await h.archive.loadWorkspace('x')
    await h.archive.loadWorkspaceOfTab('t')
    expect(locateTab).not.toHaveBeenCalled()
    h.dispose()
  })

  it('rejects when the Hub does not answer', async () => {
    locateTab.mockRejectedValueOnce(new ConnectError('unavailable', Code.Unavailable))
    const h = setup({ active: ['a'], archived: ['x'] })
    await expect(h.archive.loadWorkspaceOfTab('t')).rejects.toThrow('unavailable')
    h.dispose()
  })
})
