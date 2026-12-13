import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { sectionClient, workspaceClient } from '~/api/clients'
import { ListSectionsResponseSchema, SectionType, Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { CreateWorkspaceResponseSchema, ListWorkspacesResponseSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { createSectionStore } from '~/stores/section.store'
import { createWorkspaceStore } from '~/stores/workspace.store'
import { deferred, settle } from '~/test-support/async'
import { useWorkspaceCreation } from './useWorkspaceCreation'
import { useWorkspaceLoader } from './useWorkspaceLoader'

vi.mock('~/api/clients', () => ({
  sectionClient: {
    listSections: vi.fn(),
  },
  workspaceClient: {
    createWorkspace: vi.fn(),
    listWorkspaces: vi.fn(),
    moveWorkspace: vi.fn(),
  },
}))

function workspaceList(ids: string[]) {
  return create(ListWorkspacesResponseSchema, {
    workspaces: ids.map(id => ({ id, title: id })),
  })
}
function sectionList(workspaceId?: string, sectionId = 'progress') {
  return create(ListSectionsResponseSchema, {
    sections: [
      { id: 'progress', sectionType: SectionType.WORKSPACES_IN_PROGRESS, sidebar: Sidebar.LEFT },
      { id: 'target', sectionType: SectionType.WORKSPACES_CUSTOM, sidebar: Sidebar.LEFT },
    ],
    items: workspaceId
      ? [
          { workspaceId, sectionId, position: 'n' },
        ]
      : [],
  })
}

function mount() {
  return createRoot((dispose) => {
    const workspaceStore = createWorkspaceStore()
    const sectionStore = createSectionStore()
    const [userId, setUserId] = createSignal('first')
    const loader = useWorkspaceLoader({ workspaceStore, sectionStore, userId })
    const select = vi.fn()
    const [intent, changeIntent] = createSignal(0)
    const creation = useWorkspaceCreation({
      ...loader,
      sectionStore,
      select,
      selectionIntent: intent,
    })
    return {
      dispose,
      workspaceStore,
      sectionStore,
      creation,
      select,
      setUserId,
      changeIntent,
    }
  })
}

const createRequest = vi.mocked(workspaceClient.createWorkspace)
const success = create(CreateWorkspaceResponseSchema, { workspaceId: 'new' })
function input() {
  return {
    title: 'New',
    targetSectionId: 'target',
    startPoint: {
      kind: 'repo' as const,
      workerId: 'w',
      gitToplevel: '/private',
      isWorktree: true,
    },
    pin: true,
    mode: 'terminal' as const,
  }
}

describe('useWorkspaceCreation', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    createRequest.mockResolvedValue(success)
    vi.mocked(workspaceClient.listWorkspaces).mockResolvedValue(workspaceList(['old', 'new']))
    vi.mocked(sectionClient.listSections).mockResolvedValue(sectionList('new', 'target'))
  })

  it('joins requests, freezes a lost reply and keeps the original private seed', async () => {
    const h = mount()
    const original = input()
    const held = deferred<typeof success>()
    createRequest.mockReturnValueOnce(held.promise)
    const first = h.creation.createWorkspace(original)
    const second = h.creation.createWorkspace(original)
    original.startPoint.workerId = 'other'
    held.reject(new ConnectError('lost', Code.Unavailable))
    expect(await first).toBe(false)
    expect(await second).toBe(false)
    expect(h.creation.uncertain()).toBe(true)
    expect(createRequest).toHaveBeenCalledOnce()
    const request = createRequest.mock.calls[0]![0]
    expect(request).toEqual({
      title: 'New',
      sectionId: 'target',
      requestId: expect.stringMatching(/^[a-z0-9]{48}$/i),
    })
    expect(await h.creation.createWorkspace(original)).toBe(true)
    expect(createRequest.mock.calls[1]![0]).toEqual(request)
    expect(workspaceClient.moveWorkspace).not.toHaveBeenCalled()
    expect(h.select).toHaveBeenCalledExactlyOnceWith('new')
    expect(h.creation.seed()?.startPoint.workerId).toBe('w')
    expect(h.creation.seed()?.mode).toBe('terminal')
    expect(h.creation.pendingPins().get('new')).toEqual({
      workspaceId: 'new',
      workerId: 'w',
      checkout: '/private',
      mode: 'terminal',
    })
    h.dispose()
  })

  it('keeps the sidebar reveal when the launcher consumes its seed', async () => {
    const h = mount()
    await h.creation.createWorkspace(input())
    expect(h.creation.seed()?.workspaceId).toBe('new')
    expect(h.creation.workspaceToReveal()).toBe('new')

    h.creation.clearSeed()
    expect(h.creation.workspaceToReveal()).toBe('new')
    h.creation.clearReveal()
    expect(h.creation.workspaceToReveal()).toBeUndefined()

    await h.creation.createWorkspace(input())
    h.creation.reset()
    expect(h.creation.workspaceToReveal()).toBeUndefined()
    expect(h.creation.seed()).toBeUndefined()
    h.dispose()
  })

  it('keeps each confirmed pin queued while a later workspace owns the launcher seed', async () => {
    const h = mount()
    await h.creation.createWorkspace(input())
    createRequest.mockResolvedValueOnce(create(CreateWorkspaceResponseSchema, { workspaceId: 'next' }))
    await h.creation.createWorkspace({
      ...input(),
      startPoint: {
        ...input().startPoint,
        gitToplevel: '/next',
      },
    })
    expect(h.creation.seed()?.workspaceId).toBe('next')
    h.creation.attachPinDraft('next', 'draft')
    h.creation.clearSeed()
    expect(h.creation.takePendingPin('new')?.checkout).toBe('/private')
    expect(h.creation.takePendingPin('new')).toBeUndefined()
    expect(h.creation.takePendingPin('next')).toEqual({
      workspaceId: 'next',
      workerId: 'w',
      checkout: '/next',
      mode: 'terminal',
      draftId: 'draft',
    })
    await h.creation.createWorkspace(input())
    h.creation.reset()
    expect(h.creation.pendingPins().size).toBe(0)
    h.dispose()
  })

  it('requests the same layout once and never selects the workspace again', async () => {
    const h = mount()
    await h.creation.createWorkspace(input())
    const retry = h.creation.seed()!.layoutRetry
    const held = deferred<typeof success>()
    createRequest.mockReturnValueOnce(held.promise)
    const result = retry.run()
    await retry.run()
    expect(retry.busy()).toBe(true)
    expect(createRequest).toHaveBeenCalledTimes(2)
    expect(createRequest.mock.calls[1]![0]).toEqual(createRequest.mock.calls[0]![0])
    held.reject(new Error('unavailable'))
    await result
    expect(retry.busy()).toBe(false)
    expect(retry.error()).toContain('unavailable')
    createRequest.mockResolvedValueOnce(create(CreateWorkspaceResponseSchema, { workspaceId: 'other' }))
    await retry.run()
    expect(retry.error()).toContain('different workspace')
    await retry.run()
    expect(retry.error()).toBeUndefined()
    expect(h.select).toHaveBeenCalledExactlyOnceWith('new')
    h.creation.clearSeed()
    await retry.run()
    expect(createRequest).toHaveBeenCalledTimes(4)
    h.dispose()
  })

  it('ignores a late layout retry when the account changes', async () => {
    const h = mount()
    await h.creation.createWorkspace(input())
    const retry = h.creation.seed()!.layoutRetry
    const held = deferred<typeof success>()
    createRequest.mockReturnValueOnce(held.promise)
    const result = retry.run()
    h.setUserId('other')
    await settle()
    const reads = vi.mocked(workspaceClient.listWorkspaces).mock.calls.length
    held.resolve(success)
    await result
    await retry.run()
    expect(createRequest).toHaveBeenCalledTimes(2)
    expect(workspaceClient.listWorkspaces).toHaveBeenCalledTimes(reads)
    expect(h.select).toHaveBeenCalledOnce()
    h.dispose()
  })

  it('creates without a Worker and ignores older list results', async () => {
    const old = deferred<ReturnType<typeof workspaceList>>()
    const sections = deferred<ReturnType<typeof sectionList>>()
    vi.mocked(workspaceClient.listWorkspaces).mockReturnValueOnce(old.promise)
    vi.mocked(sectionClient.listSections).mockReturnValueOnce(sections.promise)
    const h = mount()
    expect(await h.creation.createWorkspace({
      ...input(),
      startPoint: { kind: 'directory' },
      targetSectionId: null,
      pin: false,
    })).toBe(true)
    expect(createRequest.mock.calls[0]![0].sectionId).toBe('')
    expect(h.select).toHaveBeenCalledWith('new')
    old.resolve(workspaceList(['old']))
    sections.resolve(sectionList())
    await settle()
    expect(h.sectionStore.getSectionForWorkspace('new')).toBe('target')
    expect(h.workspaceStore.state.workspaces.map(ws => ws.id)).toEqual(['old', 'new'])
    expect(workspaceClient.listWorkspaces).toHaveBeenCalledTimes(2)
    expect(sectionClient.listSections).toHaveBeenCalledTimes(2)
    h.dispose()
  })

  it.each([Code.InvalidArgument, Code.NotFound, Code.FailedPrecondition])('allows correction after a definite refusal with code %s', async (code) => {
    const h = mount()
    createRequest.mockRejectedValueOnce(new ConnectError('refused', code))
    expect(await h.creation.createWorkspace(input())).toBe(false)
    expect(h.creation.uncertain()).toBe(false)
    expect(await h.creation.createWorkspace({
      ...input(),
      title: 'Corrected',
    })).toBe(true)
    expect(createRequest.mock.calls[1]![0].requestId).not.toBe(createRequest.mock.calls[0]![0].requestId)
    h.dispose()
  })

  it('keeps the identity on a missing result until cancellation', async () => {
    const h = mount()
    createRequest.mockResolvedValueOnce(create(CreateWorkspaceResponseSchema))
    expect(await h.creation.createWorkspace(input())).toBe(false)
    expect(h.creation.uncertain()).toBe(true)
    h.creation.cancel()
    expect(await h.creation.createWorkspace(input())).toBe(true)
    expect(createRequest.mock.calls[1]![0].requestId).not.toBe(createRequest.mock.calls[0]![0].requestId)
    h.dispose()
  })

  it.each([
    'selection',
    'account',
    'aba',
    'dispose',
    'cancel',
  ])('ignores a late selection after %s', async (ending) => {
    const h = mount()
    const held = deferred<typeof success>()
    createRequest.mockReturnValueOnce(held.promise)
    const submitting = h.creation.createWorkspace(input())
    if (ending === 'selection') {
      h.changeIntent(1)
    }
    else if (ending === 'dispose') {
      h.dispose()
    }
    else if (ending === 'cancel') {
      h.creation.cancel()
    }
    else {
      h.setUserId('second')
      if (ending === 'aba')
        h.setUserId('first')
    }
    const calls = vi.mocked(sectionClient.listSections).mock.calls.length
    held.resolve(success)
    await submitting
    expect(h.select).not.toHaveBeenCalled()
    expect(h.creation.seed()).toBeUndefined()
    if (ending === 'selection') {
      expect(h.creation.pendingPins().get('new')).toEqual({
        workspaceId: 'new',
        workerId: 'w',
        checkout: '/private',
        mode: 'terminal',
      })
    }
    else {
      expect(h.creation.pendingPins().size).toBe(0)
      expect(sectionClient.listSections).toHaveBeenCalledTimes(calls)
    }
    if (ending !== 'dispose')
      h.dispose()
  })

  it('auto-creates a workspace for a welcome launch with layout retry and no extra draft seed', async () => {
    const h = mount()
    const workspaceId = await h.creation.createWorkspaceForLaunch({
      title: 'Bright Cedar Falcon',
      sectionId: 'target',
      requestId: 'req-auto-1',
    })
    expect(workspaceId).toBe('new')
    expect(createRequest).toHaveBeenCalledWith(
      {
        title: 'Bright Cedar Falcon',
        sectionId: 'target',
        requestId: 'req-auto-1',
      },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )
    expect(h.select).toHaveBeenCalledWith('new')
    expect(h.creation.workspaceToReveal()).toBe('new')
    expect(h.creation.seed()).toMatchObject({
      workspaceId: 'new',
      mode: 'agent',
      startPoint: { kind: 'directory' },
    })
    h.dispose()
  })

  it('rejects welcome auto-creation when the Hub returns no workspace ID', async () => {
    const h = mount()
    createRequest.mockResolvedValueOnce(create(CreateWorkspaceResponseSchema))
    await expect(h.creation.createWorkspaceForLaunch({
      title: 'Empty Reply',
      sectionId: 'target',
      requestId: 'req-empty',
    })).rejects.toThrow('The Hub returned no workspace ID.')
    expect(h.select).not.toHaveBeenCalled()
    expect(h.creation.seed()).toBeUndefined()
    h.dispose()
  })

  it('aborts an in-flight welcome auto-creation on reset and ignores stale account or selection results', async () => {
    const h = mount()
    const heldReset = deferred<typeof success>()
    createRequest.mockReturnValueOnce(heldReset.promise)
    const pendingReset = h.creation.createWorkspaceForLaunch({
      title: 'Reset Me',
      sectionId: 'target',
      requestId: 'req-reset',
    })
    const signal = createRequest.mock.calls[0]![1]!.signal!
    expect(signal.aborted).toBe(false)
    h.creation.reset()
    expect(signal.aborted).toBe(true)
    heldReset.reject(new Error('aborted'))
    await expect(pendingReset).rejects.toThrow('aborted')

    // Selection intent change mid-flight returns the ID without hijacking selection.
    const heldIntent = deferred<typeof success>()
    createRequest.mockReturnValueOnce(heldIntent.promise)
    const pendingIntent = h.creation.createWorkspaceForLaunch({
      title: 'Intent Changed',
      sectionId: 'target',
      requestId: 'req-intent',
    })
    h.changeIntent(1)
    heldIntent.resolve(success)
    expect(await pendingIntent).toBe('new')
    expect(h.select).not.toHaveBeenCalled()
    expect(h.creation.seed()).toBeUndefined()

    // Account switch mid-flight returns undefined without selecting.
    const heldAccount = deferred<typeof success>()
    createRequest.mockReturnValueOnce(heldAccount.promise)
    const pendingAccount = h.creation.createWorkspaceForLaunch({
      title: 'Account Changed',
      sectionId: 'target',
      requestId: 'req-account',
    })
    h.setUserId('second')
    heldAccount.resolve(success)
    expect(await pendingAccount).toBeUndefined()
    expect(h.select).not.toHaveBeenCalled()
    h.dispose()
  })

  it('aborts an in-flight layoutRetry request on reset', async () => {
    const h = mount()
    expect(await h.creation.createWorkspace(input())).toBe(true)
    const retry = h.creation.seed()!.layoutRetry!
    const heldRetry = deferred<typeof success>()
    createRequest.mockReturnValueOnce(heldRetry.promise)
    const running = retry.run()
    const retrySignal = createRequest.mock.calls[1]![1]!.signal!
    expect(retrySignal.aborted).toBe(false)
    h.creation.reset()
    expect(retrySignal.aborted).toBe(true)
    heldRetry.reject(new Error('aborted'))
    await running
    h.dispose()
  })
})
