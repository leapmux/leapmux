/// <reference types="vitest/globals" />
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { createRoot, createSignal } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { ChannelError } from '~/lib/channelError'
import { createSectionStore } from '~/stores/section.store'
import { createWorkspaceStore } from '~/stores/workspace.store'
import { useWorkspaceLoader } from './useWorkspaceLoader'

const mockListWorkspaces = vi.fn()
const mockListSections = vi.fn()
vi.mock('~/api/clients', () => ({
  workspaceClient: {
    listWorkspaces: (...args: unknown[]) => mockListWorkspaces(...args),
  },
  sectionClient: {
    listSections: (...args: unknown[]) => mockListSections(...args),
    moveSection: vi.fn(),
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
  return create(WorkspaceSchema, { id, title: id })
}

function mount() {
  return createRoot((dispose) => {
    const workspaceStore = createWorkspaceStore()
    const sectionStore = createSectionStore()
    const loader = useWorkspaceLoader({
      workspaceStore,
      sectionStore,
      userId: () => 'usertest',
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
          title: 'w1',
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
          title: 'w1',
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
          title: 'w1',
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
        error: result === 'failed'
          ? 'offline'
          : null,
        section: result === 'failed'
          ? undefined
          : 'archive',
      })
    }
    finally {
      dispose()
    }
  })

  it('keeps the newer section list when an older load answers last', async () => {
    const first = deferred<{ sections: never[], items: never[] }>()
    const second = deferred<{ sections: never[], items: never[] }>()
    mockListSections.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)

    const { sectionStore, loader } = mount()
    const secondLoad = loader.loadSections()

    second.resolve({
      sections: [],
      items: [
        { sectionId: 's1', workspaceId: 'new' },
      ] as never[],
    })
    await secondLoad
    first.resolve({
      sections: [],
      items: [
        { sectionId: 's1', workspaceId: 'old' },
      ] as never[],
    })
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
