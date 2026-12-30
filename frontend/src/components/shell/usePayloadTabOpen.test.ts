import type { TabCreationCoordinator } from './useTabCreation'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { artifactGroupAddress } from '~/components/artifacts/artifactGroupData'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabArtifactViewMode, TabFileDiffBase, TabFileViewMode, TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { browserTabPayload } from '~/lib/tabPayload'
import { deferred } from '~/test-support/async'
import { withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { usePayloadTabOpen } from './usePayloadTabOpen'

describe('Browser launch identity', () => {
  it('joins only repeated clicks on the same draft and preserves its private pin', () => withTestLayoutBridge(async ({ workspaceId, rootTileId }) => {
    const held = deferred<boolean>()
    const registerPayload = vi.fn(() => held.promise)
    const payload = usePayloadTabOpen({
      diffView: () => 'unified',
      ...createTestTabStores(workspaceId),
      creation: { registerPayload } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: vi.fn(),
    })
    const open = (id: string) => payload.persistPayloadTab({
      key: 'same',
      workerId: 'worker',
      label: 'Browser',
      checkoutPinId: 'pin',
      draftOrigin: {
        id,
        tileId: rootTileId,
        isCurrent: () => true,
        onPrepared: vi.fn(),
      },
      payload: browserTabPayload({
        url: 'about:blank',
        workingDir: '/repo',
        networkWorkerId: '',
        boundAgentId: '',
      }),
    })
    const first = open('a')
    expect(open('a')).toBe(first)
    const second = open('b')
    expect(registerPayload).toHaveBeenCalledTimes(2)
    expect(registerPayload).toHaveBeenCalledWith(expect.objectContaining({
      request: expect.objectContaining({ checkoutPinId: 'pin' }),
    }))
    held.resolve(true)
    await Promise.all([first, second])
  }))
})

describe('tab presentation sync on payload open', () => {
  it('emits SetTabPresentationCommand(WORKING) when jumping to a file line in Diff mode in an active workspace', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores(workspaceId)
    publisher.publish(TabType.FILE, 'file-1', {
      workspaceId,
      tileId: rootTileId,
      workerId: 'w-1',
      presentation: create(TabPresentationSchema, { fileViewMode: TabFileViewMode.UNIFIED_DIFF }),
    })
    stores.metadata.patch('file-1', { filePath: '/repo/app.ts' })

    const payload = usePayloadTabOpen({
      diffView: () => 'unified',
      ...stores,
      creation: {
        registerPayload: vi.fn(),
      } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: () => ({
        workerId: 'w-1',
        workingDir: '/repo',
        homeDir: '/home/test',
        gitToplevel: '',
      }),
    })

    const ok = await payload.handleFileOpen('/repo/app.ts', undefined, undefined, { fragment: 'L42' })
    expect(ok).toBe(true)
    expect(harness.submittedCommands).toHaveLength(1)
    expect(harness.submittedCommands[0]?.kind).toEqual({
      case: 'setTabPresentation',
      value: expect.objectContaining({
        tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'file-1' }),
        fileViewMode: TabFileViewMode.WORKING,
      }),
    })
    expect(stores.metadata.get('file-1')?.fileViewMode).toBeUndefined()
    expect(stores.metadata.get('file-1')?.fileTarget).toMatchObject({ fragment: 'L42' })
    expect(stores.view.getFileTab('file-1')?.fileViewMode).toBe('working')
  }))

  it('patches local metadata instead of emitting SetTabPresentationCommand when jumping to a file line in an archived workspace', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores(workspaceId, undefined, () => false)
    publisher.publish(TabType.FILE, 'file-1', {
      workspaceId,
      tileId: rootTileId,
      workerId: 'w-1',
      presentation: create(TabPresentationSchema, { fileViewMode: TabFileViewMode.UNIFIED_DIFF }),
    })
    stores.metadata.patch('file-1', { filePath: '/repo/app.ts' })

    const payload = usePayloadTabOpen({
      diffView: () => 'unified',
      ...stores,
      creation: {
        registerPayload: vi.fn(),
      } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: () => ({
        workerId: 'w-1',
        workingDir: '/repo',
        homeDir: '/home/test',
        gitToplevel: '',
      }),
      isWorkspaceArchived: () => true,
    })

    const ok = await payload.handleFileOpen('/repo/app.ts', undefined, undefined, { fragment: 'L42' })
    expect(ok).toBe(true)
    expect(harness.submittedCommands).toHaveLength(0)
    expect(stores.metadata.get('file-1')?.fileViewMode).toBe('working')
    expect(stores.metadata.get('file-1')?.fileTarget).toMatchObject({ fragment: 'L42' })
    expect(stores.view.getFileTab('file-1')?.fileViewMode).toBe('working')
  }))

  it('passes presentation.artifactViewMode on RegisterTabPayload for explicit-mode new artifact opens', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const registerPayload = vi.fn(async () => true)
    const stores = createTestTabStores(workspaceId)
    const payload = usePayloadTabOpen({
      diffView: () => 'unified',
      ...stores,
      creation: { registerPayload } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: vi.fn(),
    })

    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-1', revisionId: 'rev-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const ok = await payload.handleArtifactOpen(
      address,
      { workerId: 'w-1', workspaceId, tileId: rootTileId },
      'source',
    )
    expect(ok).toBe(true)
    expect(registerPayload).toHaveBeenCalledWith(expect.objectContaining({
      presentation: { artifactViewMode: TabArtifactViewMode.SOURCE },
    }))
  }))

  it('emits SetTabPresentationCommand when focusing an existing artifact tab with an explicit mode in an active workspace', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores(workspaceId)
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-1', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'art-tab-1' },
      },
    })
    publisher.publish(TabType.ARTIFACT, 'art-tab-1', {
      workspaceId,
      tileId: rootTileId,
      workerId: 'w-1',
      presentation: create(TabPresentationSchema, { artifactViewMode: TabArtifactViewMode.PREVIEW }),
    })
    stores.metadata.patch('art-tab-1', { artifactAddress: address, hydrated: true })

    const payload = usePayloadTabOpen({
      diffView: () => 'unified',
      ...stores,
      creation: {
        registerPayload: vi.fn(),
      } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: vi.fn(),
    })

    const ok = await payload.handleArtifactOpen(
      address,
      { workerId: 'w-1', workspaceId, tileId: rootTileId },
      'source',
    )
    expect(ok).toBe(true)
    expect(harness.submittedCommands).toHaveLength(1)
    expect(harness.submittedCommands[0]?.kind).toEqual({
      case: 'setTabPresentation',
      value: expect.objectContaining({
        tab: expect.objectContaining({ tabType: TabType.ARTIFACT, tabId: 'art-tab-1' }),
        artifactViewMode: TabArtifactViewMode.SOURCE,
      }),
    })
    expect(stores.metadata.get('art-tab-1')?.artifactViewMode).toBeUndefined()
    expect(stores.view.getArtifactTab('art-tab-1')?.artifactViewMode).toBe('source')
  }))

  it('patches local metadata instead of emitting SetTabPresentationCommand when focusing an existing artifact tab in an archived workspace', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores(workspaceId, undefined, () => false)
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-1', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'art-tab-1' },
      },
    })
    publisher.publish(TabType.ARTIFACT, 'art-tab-1', {
      workspaceId,
      tileId: rootTileId,
      workerId: 'w-1',
      presentation: create(TabPresentationSchema, { artifactViewMode: TabArtifactViewMode.PREVIEW }),
    })
    stores.metadata.patch('art-tab-1', { artifactAddress: address, hydrated: true })

    const payload = usePayloadTabOpen({
      diffView: () => 'unified',
      ...stores,
      creation: {
        registerPayload: vi.fn(),
      } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: vi.fn(),
      isWorkspaceArchived: () => true,
    })

    const ok = await payload.handleArtifactOpen(
      address,
      { workerId: 'w-1', workspaceId, tileId: rootTileId },
      'source',
    )
    expect(ok).toBe(true)
    expect(harness.submittedCommands).toHaveLength(0)
    expect(stores.metadata.get('art-tab-1')?.artifactViewMode).toBe('source')
    expect(stores.view.getArtifactTab('art-tab-1')?.artifactViewMode).toBe('source')
  }))
})

describe('handleArtifactGroupOpen', () => {
  type Registration = Parameters<TabCreationCoordinator['registerPayload']>[0]
  const address = artifactGroupAddress('g1', { case: 'messageId', value: 'm1' })
  const first = { artifactId: 'a1', revisionId: 'r1', relativePath: 'desktop/a.png' }
  const second = { artifactId: 'a2', revisionId: 'r2', relativePath: 'desktop/b.png' }

  function setup(harness: Parameters<Parameters<typeof withTestLayoutBridge>[0]>[0], archived = false) {
    const { workspaceId, rootTileId } = harness
    const stores = createTestTabStores(workspaceId)
    const opens: { registration: Registration, result: ReturnType<typeof deferred<boolean>> }[] = []
    const registerPayload = vi.fn((registration: Registration) => {
      const result = deferred<boolean>()
      opens.push({ registration, result })
      return result.promise
    })
    const onArchivedPreview = vi.fn()
    const payload = usePayloadTabOpen({
      diffView: () => 'unified',
      ...stores,
      creation: { registerPayload } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: vi.fn(),
      isWorkspaceArchived: () => archived,
      onArchivedPreview,
    })
    const at = { workerId: 'w-1', workspaceId, tileId: rootTileId }
    const commit = (index: number, tabId: string) =>
      opens[index]!.registration.onCommitted?.({ tab: { tabId } } as never, () => true)
    const publisher = createCanonicalTabPublisher(harness)
    const publish = (tabId: string, parentTabId?: string) => {
      publisher.publish(TabType.ARTIFACT_GROUP, tabId, { workspaceId, tileId: rootTileId, workerId: 'w-1', ...(parentTabId ? { parentTabId } : {}) })
      stores.metadata.patch(tabId, { artifactGroupAddress: artifactGroupAddress('g1', { case: 'tabId', value: tabId }), hydrated: true })
    }
    return { payload, stores, opens, registerPayload, onArchivedPreview, at, commit, publish }
  }
  const selected = (stores: ReturnType<typeof createTestTabStores>, tabId: string) =>
    stores.metadata.get(tabId)?.artifactGroupLeafTarget?.selection

  it('hands the selection to the new tab, and keeps it out of the payload', () => withTestLayoutBridge(async (harness) => {
    const { payload, opens, stores, at, commit } = setup(harness)
    const opened = payload.handleArtifactGroupOpen(address, at, first)
    expect(opens[0]!.registration.request.payload).toEqual({ kind: { case: 'artifactGroup', value: address } })
    commit(0, 'new-1')
    expect(selected(stores, 'new-1')).toEqual(first)
    // The new tab reads the group through its own pin from now on.
    expect(stores.metadata.get('new-1')?.artifactGroupAddress?.source?.reference).toEqual({ case: 'tabId', value: 'new-1' })
    opens[0]!.result.resolve(true)
    await expect(opened).resolves.toBe(true)
  }))

  it('joins repeated opens, and the last one decides about the selection', () => withTestLayoutBridge(async (harness) => {
    const { payload, stores, registerPayload, at, commit } = setup(harness)
    void payload.handleArtifactGroupOpen(address, at, first)
    void payload.handleArtifactGroupOpen(address, at, second)
    expect(registerPayload).toHaveBeenCalledOnce()
    commit(0, 'new-2')
    expect(selected(stores, 'new-2')).toEqual(second)

    // The tab is committed while its open still runs.
    void payload.handleArtifactGroupOpen(address, at, first)
    expect(selected(stores, 'new-2')).toEqual(first)
    void payload.handleArtifactGroupOpen(address, at)
    expect(selected(stores, 'new-2')).toBeUndefined()
    expect(registerPayload).toHaveBeenCalledOnce()
  }))

  it('shows the overview when a later open has no selection', () => withTestLayoutBridge(async (harness) => {
    const { payload, stores, at, commit } = setup(harness)
    void payload.handleArtifactGroupOpen(address, at, first)
    void payload.handleArtifactGroupOpen(address, at)
    commit(0, 'new-3')
    expect(selected(stores, 'new-3')).toBeUndefined()
  }))

  it('serves a retry whose commit arrives through the callbacks of the first attempt', () => withTestLayoutBridge(async (harness) => {
    const { payload, stores, opens, at, commit } = setup(harness)
    const failed = payload.handleArtifactGroupOpen(address, at, first)
    opens[0]!.registration.onError?.(new Error('offline'))
    opens[0]!.result.resolve(false)
    await failed
    void payload.handleArtifactGroupOpen(address, at, second)
    commit(0, 'new-4')
    expect(selected(stores, 'new-4')).toEqual(second)
    void payload.handleArtifactGroupOpen(address, at, first)
    expect(selected(stores, 'new-4')).toEqual(first)
  }))

  it.each([
    ['keeps the selection for a retry after a temporary error', new Error('offline'), first],
    ['forgets the selection after a final refusal', new ChannelError('rpc', 'the group is gone', { code: Code.NotFound }), undefined],
  ])('%s', (_, error, expected) => withTestLayoutBridge(async (harness) => {
    const { payload, stores, opens, at, commit } = setup(harness)
    const failed = payload.handleArtifactGroupOpen(address, at, first)
    opens[0]!.registration.onError?.(error)
    opens[0]!.result.resolve(false)
    await failed
    commit(0, 'new-6')
    expect(selected(stores, 'new-6')).toEqual(expected)
  }))

  it('forgets a pending selection when the account changes', () => withTestLayoutBridge(async (harness) => {
    const { payload, stores, at, commit } = setup(harness)
    void payload.handleArtifactGroupOpen(address, at, first)
    setStorageAccountForTests('another-account')
    commit(0, 'new-5')
    expect(selected(stores, 'new-5')).toBeUndefined()
    setStorageAccountForTests('test-account-default')
  }))

  it('focuses the open tab of the same group and the same parent', () => withTestLayoutBridge(async (harness) => {
    const { payload, stores, registerPayload, at, publish } = setup(harness)
    publish('open-1')
    const observer = { onObserved: vi.fn(), onError: vi.fn() }
    await expect(payload.handleArtifactGroupOpen(address, at, first, observer)).resolves.toBe(true)
    expect(registerPayload).not.toHaveBeenCalled()
    expect(stores.selection.activeTabForWorkspace(at.workspaceId)?.id).toBe('open-1')
    expect(selected(stores, 'open-1')).toEqual(first)
    expect(observer.onObserved).toHaveBeenCalledOnce()

    await payload.handleArtifactGroupOpen(address, at)
    expect(selected(stores, 'open-1')).toBeUndefined()

    void payload.handleArtifactGroupOpen(address, { ...at, parentTabId: 'agent-1' })
    void payload.handleArtifactGroupOpen(artifactGroupAddress('g2', { case: 'library', value: true }), at)
    void payload.handleArtifactGroupOpen(address, { ...at, workerId: 'w-2' })
    expect(registerPayload).toHaveBeenCalledTimes(3)
  }))

  it('previews a group of an archived workspace without a new tab', () => withTestLayoutBridge(async (harness) => {
    const { payload, registerPayload, onArchivedPreview, at } = setup(harness, true)
    await expect(payload.handleArtifactGroupOpen(address, { ...at, title: 'Checkout' }, first)).resolves.toBe(true)
    expect(onArchivedPreview).toHaveBeenCalledExactlyOnceWith({
      kind: 'artifactGroup',
      workerId: 'w-1',
      workspaceId: at.workspaceId,
      address,
      title: 'Checkout',
      initialSelection: first,
    })
    expect(registerPayload).not.toHaveBeenCalled()
  }))

  it('refuses an incomplete address or place', () => withTestLayoutBridge(async (harness) => {
    const { payload, registerPayload, at } = setup(harness)
    await expect(payload.handleArtifactGroupOpen(artifactGroupAddress('', { case: 'library', value: true }), at)).resolves.toBe(false)
    await expect(payload.handleArtifactGroupOpen(address, { ...at, workerId: '' })).resolves.toBe(false)
    await expect(payload.handleArtifactGroupOpen(address, { ...at, tileId: undefined })).resolves.toBe(false)
    expect(registerPayload).not.toHaveBeenCalled()
  }))
})

describe('handleFileOpen', () => {
  it('cancels a pending explicit lookup on account change', () => withTestLayoutBridge(async ({ workspaceId }) => {
    const lookup = vi.spyOn(workerGit, 'getGitInfo').mockImplementation(async (_, __, opts) => new Promise((_, reject) => {
      opts?.signal?.addEventListener('abort', () => reject(opts.signal?.reason))
    }))
    try {
      const registerPayload = vi.fn()
      const payload = usePayloadTabOpen({
        ...createTestTabStores(workspaceId),
        creation: { registerPayload } as unknown as TabCreationCoordinator,
        getActiveWorkspaceId: () => workspaceId,
        getCurrentTabContext: vi.fn(),
        diffView: () => 'unified',
      })
      const result = payload.handleFileOpen('/repo/file', 'all', { workerId: 'w', workingDir: '/repo', parentTabId: 'parent' })
      setStorageAccountForTests('another-account')
      expect(lookup.mock.calls[0]?.[2]?.signal?.aborted).toBe(true)
      await expect(result).resolves.toBe(false)
      expect(registerPayload).not.toHaveBeenCalled()
    }
    finally {
      setStorageAccountForTests('test-account-default')
      lookup.mockRestore()
    }
  }))

  it('preserves forceModes diff view on already-open Working tabs and newly opened tabs without coercing to working', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores(workspaceId)
    publisher.publish(TabType.FILE, 'file-1', {
      workspaceId,
      tileId: rootTileId,
      workerId: 'w-1',
      position: 'a',
    })
    stores.metadata.patch('file-1', {
      filePath: '/repo/app.ts',
      workingDir: '/repo',
      fileViewMode: 'working',
    })

    const registerPayload = vi.fn(async () => true)
    const payload = usePayloadTabOpen({
      ...stores,
      creation: { registerPayload } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: () => ({
        workerId: 'w-1',
        workingDir: '/repo',
        homeDir: '/home/test',
        gitToplevel: '/repo',
      }),
      diffView: () => 'unified',
    })

    const existingOk = await payload.handleFileOpen('/repo/app.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'unified-diff', fileDiffBase: 'head-vs-staged' },
    })
    expect(existingOk).toBe(true)
    expect(harness.submittedCommands.at(-1)?.kind).toEqual({
      case: 'setTabPresentation',
      value: expect.objectContaining({
        fileViewMode: TabFileViewMode.UNIFIED_DIFF,
        fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
      }),
    })

    const newOk = await payload.handleFileOpen('/repo/other.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'split-diff', fileDiffBase: 'merge-base-vs-working' },
    })
    expect(newOk).toBe(true)
    expect(registerPayload).toHaveBeenCalledWith(expect.objectContaining({
      presentation: expect.objectContaining({
        fileViewMode: expect.any(Number),
        fileDiffBase: expect.any(Number),
      }),
    }))
  }))
})
