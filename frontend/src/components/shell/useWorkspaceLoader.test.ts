/// <reference types="vitest/globals" />
import type { Section, SectionItem } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { createRoot, createSignal } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SectionItemSchema, SectionSchema, SectionType, Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { ChannelError } from '~/lib/channelError'
import { laneClientId, resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { createSectionStore } from '~/stores/section.store'
import { createWorkspaceStore } from '~/stores/workspace.store'
import { useWorkspaceLoader } from './useWorkspaceLoader'

const mockListWorkspaces = vi.fn()
const mockListSections = vi.fn()
const mockMoveWorkspace = vi.fn()
const mockMoveSection = vi.fn()
vi.mock('~/api/clients', () => ({
  workspaceClient: {
    moveWorkspace: (request: unknown) => mockMoveWorkspace(request),
    listWorkspaces: (...args: unknown[]) => mockListWorkspaces(...args),
  },
  sectionClient: {
    listSections: async (...args: unknown[]) => ({ rev: 0n, ...await mockListSections(...args) }),
    moveSection: (...args: unknown[]) => mockMoveSection(...args),
  },
}))

const mockShowWarnToast = vi.fn()
vi.mock('~/components/common/Toast', async () => {
  const { isDisconnectError } = await import('~/api/workerErrors')
  return {
    showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
    showWarnToastUnlessDisconnected: (message: string, err: unknown) => {
      if (!isDisconnectError(err))
        mockShowWarnToast(message, err)
    },
  }
})

interface Deferred<T> {
  promise: Promise<T>
  resolve: (value: T) => void
  reject: (err: unknown) => void
}

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function ws(id: string): Workspace {
  return create(WorkspaceSchema, { id })
}

function mount(announceReorder?: () => void) {
  return createRoot((dispose) => {
    const workspaceStore = createWorkspaceStore()
    const sectionStore = createSectionStore()
    const loader = useWorkspaceLoader({
      workspaceStore,
      sectionStore,
      userId: () => 'usertest',
      ...(announceReorder && { announceReorder }),
    })
    return {
      workspaceStore,
      sectionStore,
      loader,
      dispose,
    }
  })
}

// Let every already-scheduled microtask (the hook's own `await` continuations)
// run before asserting.
async function settle() {
  await Promise.resolve()
  await Promise.resolve()
  await Promise.resolve()
}

describe('useWorkspaceLoader', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockListWorkspaces.mockResolvedValue({ workspaces: [] })
    mockListSections.mockResolvedValue({ sections: [], items: [] })
    mockMoveSection.mockResolvedValue({})
  })

  // A failed load used to write `workspaceStore.state.error` and stop -- state
  // nothing reads. The user saw an empty sidebar, or worse, a "this workspace
  // doesn't exist or you don't have access" page for a workspace they own.
  it('surfaces a failed workspace load as a warning toast', async () => {
    mockListWorkspaces.mockRejectedValue(new Error('hub unavailable'))

    const { workspaceStore } = mount()
    await settle()

    expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to load workspaces', expect.any(Error))
    expect(workspaceStore.state.error).toBe('hub unavailable')
  })

  it('surfaces a failed section load as a warning toast', async () => {
    mockListSections.mockRejectedValue(new Error('hub unavailable'))

    const { sectionStore } = mount()
    await settle()

    expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to load sections', expect.any(Error))
    expect(sectionStore.state.error).toBe('hub unavailable')
    // Both outcomes mark loaded: AppShell's boot overlay waits on it.
    expect(sectionStore.state.loaded).toBe(true)
  })

  it('marks sections loaded after a successful mount load', async () => {
    const { sectionStore } = mount()
    await settle()
    expect(sectionStore.state.loaded).toBe(true)
  })

  it('does not toast a workspace load that failed because the link dropped', async () => {
    mockListWorkspaces.mockRejectedValue(new ChannelError('transport', 'channel disconnected'))

    const { workspaceStore } = mount()
    await settle()

    expect(mockShowWarnToast).not.toHaveBeenCalled()
    expect(workspaceStore.state.error).toBe('channel disconnected')
  })

  it('clears a recorded workspace error once a load succeeds', async () => {
    mockListWorkspaces.mockRejectedValueOnce(new Error('hub unavailable'))
    const { workspaceStore, loader } = mount()
    await settle()
    expect(workspaceStore.state.error).toBe('hub unavailable')

    mockListWorkspaces.mockResolvedValueOnce({
      workspaces: [
        ws('w1'),
      ],
    })
    await loader.loadWorkspaces()

    expect(workspaceStore.state.error).toBeNull()
    expect(workspaceStore.state.workspaces.map(w => w.id)).toEqual(['w1'])
  })

  // Each reply decodes a FRESH created time, a nested Timestamp message. A
  // cache that compared it by reference replaced every workspace object on
  // every reload, and with it every sidebar row that reads one.
  it('keeps the object of a workspace whose reload carries the same created time', async () => {
    mockListWorkspaces.mockImplementation(async () => ({
      workspaces: [
        create(WorkspaceSchema, {
          id: 'w1',
          createdAt: timestampFromMs(1_700_000_000_000),
        }),
      ],
    }))
    const { workspaceStore, loader } = mount()
    await settle()
    const first = unwrap(workspaceStore.state.workspaces[0])
    expect(first?.createdAt, 'the reply carries a created time').toBeDefined()

    await loader.loadWorkspaces()

    expect(mockListWorkspaces).toHaveBeenCalledTimes(2)
    expect(unwrap(workspaceStore.state.workspaces[0])).toBe(first)
  })

  it('replaces the object of a workspace whose created time changed', async () => {
    mockListWorkspaces.mockResolvedValueOnce({
      workspaces: [
        create(WorkspaceSchema, {
          id: 'w1',
          createdAt: timestampFromMs(1_700_000_000_000),
        }),
      ],
    })
    const { workspaceStore, loader } = mount()
    await settle()
    const first = unwrap(workspaceStore.state.workspaces[0])

    mockListWorkspaces.mockResolvedValueOnce({
      workspaces: [
        create(WorkspaceSchema, {
          id: 'w1',
          createdAt: timestampFromMs(1_700_000_001_000),
        }),
      ],
    })
    await loader.loadWorkspaces()

    const second = unwrap(workspaceStore.state.workspaces[0])
    expect(second).not.toBe(first)
    expect(second?.createdAt?.seconds).toBe(1_700_000_001n)
  })

  // loadWorkspaces is fired from at least four places (mount, the workspace
  // lifecycle stream, the create/delete dialogs, useWorkspaceOperations), so
  // two are routinely in flight at once. Whichever answers LAST used to win,
  // regardless of which was asked last -- resurrecting a just-deleted
  // workspace or dropping a just-created one until the next lifecycle event.
  it('keeps the newer list when an older load answers last', async () => {
    const first = deferred<{ workspaces: Workspace[] }>()
    const second = deferred<{ workspaces: Workspace[] }>()
    mockListWorkspaces.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)

    const { workspaceStore, loader } = mount()
    const secondLoad = loader.loadWorkspaces()

    second.resolve({
      workspaces: [
        ws('new'),
      ],
    })
    await secondLoad
    first.resolve({
      workspaces: [
        ws('old'),
      ],
    })
    await settle()

    expect(workspaceStore.state.workspaces.map(w => w.id)).toEqual(['new'])
  })

  it('keeps loading true while a newer load is still in flight', async () => {
    const first = deferred<{ workspaces: Workspace[] }>()
    const second = deferred<{ workspaces: Workspace[] }>()
    mockListWorkspaces.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)

    const { workspaceStore, loader } = mount()
    const secondLoad = loader.loadWorkspaces()

    first.resolve({
      workspaces: [
        ws('old'),
      ],
    })
    await settle()
    expect(workspaceStore.state.loading).toBe(true)

    second.resolve({
      workspaces: [
        ws('new'),
      ],
    })
    await secondLoad
    expect(workspaceStore.state.loading).toBe(false)
    expect(workspaceStore.state.workspaces.map(w => w.id)).toEqual(['new'])
  })

  it('retains the latest section failure until a successful retry', async () => {
    const old = deferred<{ sections: never[], items: never[] }>()
    mockListSections.mockReturnValueOnce(old.promise).mockRejectedValueOnce(new Error('offline'))
    const { loader, sectionStore, dispose } = mount()
    await loader.loadSections()
    old.resolve({ sections: [], items: [] })
    await settle()
    expect(sectionStore.state.error).toContain('offline')
    await loader.loadSections()
    expect(sectionStore.state.error).toBeNull()
    dispose()
  })

  it.each(['archived', 'failed'])('waits for the refresh that supersedes an archive read when it ends %s', async (result) => {
    const { sectionStore, loader, dispose } = mount()
    try {
      await settle()
      const old = deferred<{ sections: never[], items: never[] }>()
      const latest = deferred<{ sections: never[], items: { workspaceId: string, sectionId: string }[] }>()
      mockListSections.mockReturnValueOnce(old.promise).mockReturnValueOnce(latest.promise)
      const observe = vi.fn(() => ({
        loading: sectionStore.state.loading,
        error: sectionStore.state.error,
        section: sectionStore.getSectionForWorkspace('ws'),
      }))
      const archive = loader.loadSections().then(observe)
      const event = loader.loadSections()
      old.resolve({ sections: [], items: [] })
      await settle()
      expect(observe).not.toHaveBeenCalled()
      if (result === 'failed') {
        latest.reject(new Error('offline'))
      }
      else {
        latest.resolve({
          sections: [],
          items: [
            { workspaceId: 'ws', sectionId: 'archive' },
          ],
        })
      }
      await event
      expect(await archive).toEqual({
        loading: false,
        error: null,
        section: result === 'failed'
          ? undefined
          : 'archive',
      })
    }
    finally {
      dispose()
    }
  })

  it('keeps the order from a full read when an older bootstrap arrives later', async () => {
    const items = (ids: string[]) => ids.map((workspaceId, index) =>
      create(SectionItemSchema, { workspaceId, sectionId: 'active', position: index ? 'y' : 'b' }))
    mockListSections.mockResolvedValueOnce({ sections: [], items: items(['B', 'A']), rev: 12n })
    const { sectionStore, loader, dispose } = mount()
    try {
      await settle()
      const order = () => sectionStore.state.items.map(item => item.workspaceId)
      expect(order()).toEqual(['B', 'A'])
      loader.applySectionsDelta([], items(['A', 'B']), 11n)
      expect(order()).toEqual(['B', 'A'])
    }
    finally {
      dispose()
    }
  })

  it.each([true, false])('ignores a later failure after an earlier read supplies fresher data (push: %s)', async (push) => {
    const { sectionStore, loader, dispose } = mount()
    try {
      await settle()
      const held = deferred<{ rev: bigint, sections: Section[], items: SectionItem[] }>()
      const failure = deferred<never>()
      mockListSections.mockReturnValueOnce(held.promise).mockReturnValueOnce(failure.promise)
      const first = loader.loadSections()
      const second = loader.loadSections()
      const item = (archivedLayoutRev: bigint) => create(SectionItemSchema, { workspaceId: 'a', sectionId: 'archive', position: 'd', archivedLayoutRev })
      if (push) {
        loader.applySectionsDelta([], [item(11n)], 11n)
        expect(sectionStore.state.items[0]?.archivedLayoutRev).toBe(11n)
      }
      held.resolve({ rev: 12n, sections: [], items: [item(12n)] })
      await settle()
      expect(sectionStore.state.items[0]?.archivedLayoutRev).toBe(12n)
      expect(sectionStore.state.loading).toBe(true)
      failure.reject(new Error('lost'))
      await Promise.all([first, second])
      expect(mockShowWarnToast).not.toHaveBeenCalled()
      expect(sectionStore.state.error).toBeNull()
      expect(sectionStore.state.loading).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('keeps the newer section list when an older load answers last', async () => {
    const first = deferred<{ rev: bigint, sections: never[], items: never[] }>()
    const second = deferred<{ rev: bigint, sections: never[], items: never[] }>()
    mockListSections.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)

    const { sectionStore, loader } = mount()
    const secondLoad = loader.loadSections()

    second.resolve({ rev: 12n, sections: [], items: [
      { sectionId: 's1', workspaceId: 'new' },
    ] as never[] })
    await secondLoad
    first.resolve({ rev: 11n, sections: [], items: [
      { sectionId: 's1', workspaceId: 'old' },
    ] as never[] })
    await settle()

    expect(sectionStore.state.items.map(i => i.workspaceId)).toEqual(['new'])
  })
})

describe('useWorkspaceLoader lifetime', () => {
  it.each(['account', 'dispose'] as const)('ignores list results after %s', async (change) => {
    const workspaces = deferred<{ workspaces: Workspace[] }>()
    const sections = deferred<{ sections: never[], items: never[] }>()
    mockListWorkspaces.mockReturnValueOnce(workspaces.promise)
    mockListSections.mockReturnValueOnce(sections.promise)
    const [userId, setUserId] = createSignal<string | undefined>('account-a')
    const h = createRoot((dispose) => {
      const workspaceStore = createWorkspaceStore()
      const sectionStore = createSectionStore()
      const deps = { workspaceStore, sectionStore, userId }
      useWorkspaceLoader(deps)
      return { dispose, workspaceStore, sectionStore }
    })
    await settle()
    const writeWorkspace = vi.spyOn(h.workspaceStore, 'setWorkspaces')
    const writeSection = vi.spyOn(h.sectionStore, 'setSections')
    const loaded = vi.spyOn(h.workspaceStore, 'markLoaded')
    if (change === 'account')
      setUserId('account-b')
    else
      h.dispose()
    await settle()
    writeWorkspace.mockClear()
    writeSection.mockClear()
    loaded.mockClear()
    workspaces.resolve({
      workspaces: [
        ws('private-a'),
      ],
    })
    sections.resolve({ sections: [], items: [] })
    await settle()
    expect(writeWorkspace).not.toHaveBeenCalled()
    expect(writeSection).not.toHaveBeenCalled()
    expect(loaded).not.toHaveBeenCalled()
    h.dispose()
  })
})

describe('useWorkspaceLoader account replacement', () => {
  it('clears outgoing account data and starts incoming loads without waiting for a CRDT bootstrap', async () => {
    mockListWorkspaces.mockReset().mockResolvedValueOnce({
      workspaces: [
        ws('private-a'),
      ],
    })
    mockListSections.mockReset().mockResolvedValueOnce({
      sections: [
        { id: 'section-a' },
      ],
      items: [],
    })
    const incoming = deferred<{ workspaces: Workspace[] }>()
    const incomingSections = deferred<{ sections: never[], items: never[] }>()
    mockListWorkspaces.mockReturnValueOnce(incoming.promise)
    mockListSections.mockReturnValueOnce(incomingSections.promise)
    const [userId, setUserId] = createSignal<string | undefined>('account-a')
    const h = createRoot((dispose) => {
      const workspaceStore = createWorkspaceStore()
      const sectionStore = createSectionStore()
      useWorkspaceLoader({ workspaceStore, sectionStore, userId })
      return { dispose, workspaceStore, sectionStore }
    })
    try {
      await settle()
      expect(h.workspaceStore.state.workspaces).toHaveLength(1)
      setUserId('account-b')
      await settle()
      expect(h.workspaceStore.state.workspaces).toEqual([])
      expect(h.sectionStore.state.sections).toEqual([])
      expect(h.workspaceStore.state.loading).toBe(true)
      expect(h.workspaceStore.state.loaded).toBe(false)
      expect(mockListWorkspaces).toHaveBeenCalledTimes(2)
      incoming.resolve({
        workspaces: [
          ws('private-b'),
        ],
      })
      incomingSections.resolve({ sections: [], items: [] })
      await settle()
      expect(h.workspaceStore.state.workspaces.map(w => w.id)).toEqual(['private-b'])
      expect(h.workspaceStore.state.loaded).toBe(true)
      expect(h.workspaceStore.state.loading).toBe(false)
    }
    finally { h.dispose() }
  })
})

describe('useWorkspaceLoader sections lane clientSeq', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockListWorkspaces.mockResolvedValue({ workspaces: [] })
    mockListSections.mockResolvedValue({ sections: [], items: [] })
  })

  it('keeps the latest pending section move across an earlier acknowledgment', async () => {
    resetTabInstanceIdForTest('tab-sections-shared')
    const expectedClientId = laneClientId('sections')
    const sec1 = create(SectionSchema, {
      id: 'sec-1',
      name: 'Workspaces',
      sidebar: Sidebar.LEFT,
      position: 'a',
      sectionType: SectionType.WORKSPACES_IN_PROGRESS,
    })
    const sec2 = create(SectionSchema, {
      id: 'sec-2',
      name: 'Workers',
      sidebar: Sidebar.LEFT,
      position: 'b',
      sectionType: SectionType.WORKERS,
    })
    const moveReply = deferred<Record<string, never>>()
    mockMoveSection.mockResolvedValueOnce({}).mockReturnValueOnce(moveReply.promise)

    const { sectionStore, loader, dispose } = mount()
    try {
      await settle()
      sectionStore.setSections([sec1, sec2])
      loader.handleMoveSection('sec-2', Sidebar.LEFT, 'c')
      loader.handleMoveSectionServer('sec-2', Sidebar.LEFT, 'c')
      loader.handleMoveSection('sec-1', Sidebar.RIGHT, 'z')
      loader.handleMoveSectionServer('sec-1', Sidebar.RIGHT, 'z')

      await settle()
      const first = mockMoveSection.mock.calls[0]![0]
      const moveReq = mockMoveSection.mock.calls[1]![0]
      expect(first.clientId).toBe(expectedClientId)
      expect(moveReq.clientId).toBe(expectedClientId)
      expect(moveReq.clientSeq).toBeGreaterThan(first.clientSeq)

      const makeSec1AtLeft = () => create(SectionSchema, {
        id: 'sec-1',
        name: 'Workspaces',
        sidebar: Sidebar.LEFT,
        position: 'a',
        sectionType: SectionType.WORKSPACES_IN_PROGRESS,
      })
      const makeSec2 = () => create(SectionSchema, {
        id: 'sec-2',
        name: 'Workers',
        sidebar: Sidebar.LEFT,
        position: 'b',
        sectionType: SectionType.WORKERS,
      })
      const baseSections: Section[] = [
        makeSec1AtLeft(),
        makeSec2(),
      ]
      const emptyItems: SectionItem[] = []
      loader.applySectionsDelta(baseSections, emptyItems, 20n, Number(first.clientSeq))
      const overlaySec = sectionStore.state.sections.find(s => s.id === 'sec-1')
      expect(overlaySec?.sidebar).toBe(Sidebar.RIGHT)
      expect(overlaySec?.position).toBe('z')

      // Once a delta acknowledges the moveSection clientSeq, the pending move
      // is pruned and authoritative server state is adopted cleanly.
      moveReply.resolve({})
      await settle()
      const movedSec1 = create(SectionSchema, {
        id: 'sec-1',
        name: 'Workspaces',
        sidebar: Sidebar.RIGHT,
        position: 'z',
        sectionType: SectionType.WORKSPACES_IN_PROGRESS,
      })
      loader.applySectionsDelta([
        movedSec1,
        makeSec2(),
      ], emptyItems, 20n, Number(moveReq.clientSeq!))
      expect(sectionStore.state.sections.find(s => s.id === 'sec-1')?.sidebar).toBe(Sidebar.RIGHT)

      // Verify pendingSectionMoves is empty after pruning: a later peer delta
      // moving sec-1 back to LEFT is not overridden by the old move.
      loader.applySectionsDelta([
        makeSec1AtLeft(),
        makeSec2(),
      ], emptyItems, 20n, Number(moveReq.clientSeq!))
      expect(sectionStore.state.sections.find(s => s.id === 'sec-1')?.sidebar).toBe(Sidebar.LEFT)
    }
    finally {
      dispose()
    }
  })

  it.each(['success', 'unknown', 'refused'])('protects later workspace intent through %s and stale responses', async (result) => {
    mockMoveWorkspace.mockReset()
    const first = deferred<void>()
    const second = deferred<void>()
    mockMoveWorkspace.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const { loader, sectionStore, dispose } = mount()
    try {
      await settle()
      const items = (ids: string) => [...ids].map((workspaceId, i) => create(SectionItemSchema, {
        workspaceId,
        sectionId: 'live',
        position: 'dhlt'[i]!,
      }))
      const order = () => sectionStore.getItemsForSection('live').map(row => row.workspaceId).join('')
      loader.applySectionsDelta([], items('abcd'), 10n)
      const move = (workspaceId: string, anchorWorkspaceId: string) => loader.recordPendingWorkspaceMove({
        workspaceId,
        sectionId: 'live',
        anchorWorkspaceId,
        afterAnchor: false,
        archived: false,
        expectedPinned: false,
        eligible: () => true,
        connected: () => false,
      })
      move('d', 'a')
      move('c', 'b')
      expect(order()).toBe('dacb')
      expect(mockMoveWorkspace).toHaveBeenCalledOnce()
      loader.applyWorkspacesDelta([ws('a'), ws('d')])
      const held = deferred<{ sections: Section[], items: SectionItem[], rev: bigint }>()
      mockListSections.mockReturnValueOnce(held.promise)
      if (result === 'success')
        first.resolve()
      else
        first.reject(result === 'unknown' ? new Error('timeout') : new ChannelError('rpc', 'refused', { code: 9 }))
      await settle()
      expect(mockMoveWorkspace).toHaveBeenCalledTimes(2)
      expect(mockMoveWorkspace.mock.calls[0]![0].clientId).toBe(laneClientId('workspace-order'))
      expect(order()).toBe(result === 'refused' ? 'acbd' : 'dacb')
      loader.applySectionsDelta([], items('abcd'), 11n, 0, 0n)
      expect(order()).toBe(result === 'success' ? 'dacb' : 'acbd')
      held.resolve({ sections: [], items: items('abdc'), rev: 12n })
      await settle()
      expect(order()).toBe('acbd')
      loader.applySectionsDelta([], items('dabc'), 11n, 0, 100n)
      expect(order()).toBe('acbd')
      mockListSections.mockResolvedValueOnce({ sections: [], items: items('bacd'), rev: 13n })
      second.resolve()
      await settle()
      expect(order()).toBe('bacd')
    }
    finally {
      dispose()
    }
  })

  it('keeps uncertain workspace order through a failed read and a reconnect without sections', async () => {
    const timeout = deferred<void>()
    const lateReply = deferred<void>()
    const first = Promise.race([timeout.promise, lateReply.promise])
    const opposite = deferred<void>()
    const pending = deferred<void>()
    mockMoveWorkspace.mockReset().mockReturnValueOnce(first).mockReturnValueOnce(opposite.promise).mockReturnValueOnce(pending.promise)
    const announce = vi.fn()
    const { loader, sectionStore, dispose } = mount(announce)
    try {
      await settle()
      const items = (ids: string) => [...ids].map((workspaceId, i) => create(SectionItemSchema, {
        workspaceId,
        sectionId: 'live',
        position: 'dhlt'[i]!,
      }))
      const order = () => sectionStore.getItemsForSection('live').map(row => row.workspaceId).join('')
      const move = (workspaceId: string, anchorWorkspaceId: string, afterAnchor: boolean) => loader.recordPendingWorkspaceMove({
        workspaceId,
        sectionId: 'live',
        anchorWorkspaceId,
        afterAnchor,
        archived: false,
        expectedPinned: false,
        eligible: () => true,
        connected: () => false,
      })
      loader.applySectionsDelta([], items('abcd'), 10n)
      move('a', 'b', true)
      expect(order()).toBe('bacd')
      mockListSections.mockRejectedValueOnce(new Error('refresh offline'))
      timeout.reject(new Error('timeout'))
      await settle()
      expect(sectionStore.state.error).toContain('refresh offline')
      expect(order()).toBe('bacd')
      expect(announce).not.toHaveBeenCalled()
      loader.applyWorkspacesDelta([...('abcd')].map(ws))
      expect(order()).toBe('bacd')

      move('a', 'b', false)
      move('d', 'c', false)
      expect(order()).toBe('abdc')
      const covering = deferred<{ sections: Section[], items: SectionItem[], rev: bigint }>()
      mockListSections.mockReturnValueOnce(covering.promise)
      opposite.resolve()
      await settle()
      const [firstWire, oppositeWire, pendingWire] = mockMoveWorkspace.mock.calls.map(call => call[0])
      expect(firstWire).toMatchObject({ workspaceId: 'a', anchorWorkspaceId: 'b', afterAnchor: true })
      expect(oppositeWire).toMatchObject({ workspaceId: 'a', anchorWorkspaceId: 'b', afterAnchor: false })
      expect(oppositeWire.clientSeq).toBeGreaterThan(firstWire.clientSeq)
      expect(pendingWire.clientSeq).toBeGreaterThan(oppositeWire.clientSeq)
      expect(announce).toHaveBeenCalledOnce()
      loader.applyWorkspacesDelta([...('abcd')].map(ws))
      expect(order()).toBe('abdc')
      covering.resolve({ sections: [], items: items('abcd'), rev: 12n })
      await settle()
      expect(sectionStore.state.error).toBeNull()
      expect(order()).toBe('abdc')
      loader.applySectionsDelta([], items('bacd'), 11n, 0, firstWire.clientSeq)
      expect(order()).toBe('abdc')
      // The Hub refuses the old delivery after the opposite move committed.
      // Its original caller already observed a timeout.
      lateReply.reject(new ChannelError('rpc', 'sequence already processed', { code: 9 }))
      await settle()
      loader.applySectionsDelta([], items('abcd'), 13n, 0, oppositeWire.clientSeq)
      expect(order()).toBe('abdc')
      expect(mockMoveWorkspace).toHaveBeenCalledTimes(3)
      expect(announce).toHaveBeenCalledOnce()
      mockListSections.mockResolvedValueOnce({ sections: [], items: items('abcd'), rev: 14n })
      pending.reject(new ChannelError('rpc', 'refused', { code: 9 }))
      await settle()
      expect(order()).toBe('abcd')
      expect(announce).toHaveBeenCalledOnce()
    }
    finally {
      dispose()
    }
  })

  it.each(['archive first', 'reorder first'])('keeps an independent archive and a confirmed reorder when %s', async (delivery) => {
    const reorder = deferred<void>()
    mockMoveWorkspace.mockReset().mockReturnValueOnce(reorder.promise)
    const announce = vi.fn()
    const { loader, sectionStore, dispose } = mount(announce)
    try {
      await settle()
      const sections = [
        create(SectionSchema, { id: 'live', sectionType: SectionType.WORKSPACES_IN_PROGRESS }),
        create(SectionSchema, { id: 'archive', sectionType: SectionType.WORKSPACES_ARCHIVED }),
      ]
      const items = (ids: string, archived = false) => [...ids].map((workspaceId, i) => create(SectionItemSchema, {
        workspaceId,
        sectionId: archived && workspaceId === 'c' ? 'archive' : 'live',
        position: 'dhl'[i]!,
      }))
      const order = () => sectionStore.getItemsForSection('live').map(row => row.workspaceId).join('')
      loader.applySectionsDelta(sections, items('abc'), 10n)
      loader.recordPendingWorkspaceMove({
        workspaceId: 'a',
        sectionId: 'live',
        anchorWorkspaceId: 'b',
        afterAnchor: true,
        expectedPinned: false,
        archived: false,
        eligible: () => true,
        connected: () => true,
      })
      expect(order()).toBe('bac')
      const seq = mockMoveWorkspace.mock.calls[0]![0].clientSeq as bigint
      if (delivery === 'archive first') {
        loader.applySectionsDelta(sections, items('abc', true), 11n)
        expect(order()).toBe('ba')
        expect(announce).not.toHaveBeenCalled()
        reorder.resolve()
        await settle()
        expect(order()).toBe('ba')
      }
      else {
        loader.applySectionsDelta(sections, items('bac'), 11n, 0, seq)
        expect(order()).toBe('bac')
        expect(announce).not.toHaveBeenCalled()
        reorder.resolve()
        await settle()
        expect(order()).toBe('bac')
      }
      loader.applySectionsDelta(sections, items('bac', true), 12n, 0, seq)
      expect(order()).toBe('ba')
      expect(sectionStore.getSectionForWorkspace('c')).toBe('archive')
      expect(announce).toHaveBeenCalledOnce()
    }
    finally {
      dispose()
    }
  })
})
