import type { TabCreationCoordinator } from './useTabCreation'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { artifactGroupAddress } from '~/components/artifacts/artifactGroupData'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'
import { TabArtifactViewMode, TabFileDiffBase, TabFileViewMode, TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { browserTabPayload } from '~/lib/tabPayload'
import { deferred } from '~/test-support/async'
import { addTestTab, withTestLayoutBridge } from '~/test-support/layoutBridge'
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

    const registerPayload = vi.fn(async (registration: Parameters<TabCreationCoordinator['registerPayload']>[0]) => {
      registration.onCommitted?.({ tab: { tabId: 'file-2' } } as never, () => true)
      return true
    })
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
    }, { lineRange: { startLine: 4, endLine: 7 } })
    expect(existingOk).toBe(true)
    expect(harness.submittedCommands.at(-1)?.kind).toEqual({
      case: 'setTabPresentation',
      value: expect.objectContaining({
        fileViewMode: TabFileViewMode.UNIFIED_DIFF,
        fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
      }),
    })
    expect(stores.metadata.get('file-1')?.fileTarget).toMatchObject({ lineRange: { startLine: 4, endLine: 7 } })

    const newOk = await payload.handleFileOpen('/repo/other.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'split-diff', fileDiffBase: 'merge-base-vs-working' },
    }, { lineRange: { startLine: 10, endLine: 14 } })
    expect(newOk).toBe(true)
    expect(registerPayload).toHaveBeenCalledWith(expect.objectContaining({
      presentation: {
        fileViewMode: TabFileViewMode.SPLIT_DIFF,
        fileDiffBase: TabFileDiffBase.MERGE_BASE_VS_WORKING,
      },
    }))
    expect(stores.metadata.get('file-2')?.fileTarget).toMatchObject({ lineRange: { startLine: 10, endLine: 14 } })
  }))

  it('preserves forceModes with a line target when merging into an in-flight pending open, with or without a target', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const stores = createTestTabStores(workspaceId)
    const opens: Array<{ registration: Parameters<TabCreationCoordinator['registerPayload']>[0], result: ReturnType<typeof deferred<boolean>> }> = []
    const registerPayload = vi.fn((registration: Parameters<TabCreationCoordinator['registerPayload']>[0]) => {
      const result = deferred<boolean>()
      opens.push({ registration, result })
      return result.promise
    })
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

    // Case 1: targetless forceModes merge into a pending Working open (pre-commit + post-commit/pre-completion).
    const first = payload.handleFileOpen('/repo/targetless.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
    })
    const second = payload.handleFileOpen('/repo/targetless.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'unified-diff', fileDiffBase: 'merge-base-vs-working' },
    })
    expect(second).toBe(first)
    expect(registerPayload).toHaveBeenCalledTimes(1)

    opens[0]!.registration.onCommitted?.({ tab: { tabId: 'pending-1' } } as never, () => true)
    expect(harness.submittedCommands).toHaveLength(1)
    expect(harness.submittedCommands[0]?.kind).toEqual({
      case: 'setTabPresentation',
      value: expect.objectContaining({
        tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'pending-1' }),
        fileViewMode: TabFileViewMode.UNIFIED_DIFF,
        fileDiffBase: TabFileDiffBase.MERGE_BASE_VS_WORKING,
      }),
    })

    // Post-commit, pre-completion targetless forceModes merge emits immediately.
    void payload.handleFileOpen('/repo/targetless.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'split-diff', fileDiffBase: 'head-vs-staged' },
    })
    expect(harness.submittedCommands).toHaveLength(2)
    expect(harness.submittedCommands[1]?.kind).toEqual({
      case: 'setTabPresentation',
      value: expect.objectContaining({
        tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'pending-1' }),
        fileViewMode: TabFileViewMode.SPLIT_DIFF,
        fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
      }),
    })
    opens[0]!.result.resolve(true)
    await expect(first).resolves.toBe(true)

    // Case 2: forceModes + line target merge into a pending Working open (and overrides an earlier non-forced switchToWorkingView).
    const third = payload.handleFileOpen('/repo/with-target.ts', 'branch', {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
    })
    // A non-forced target jump schedules switchToWorkingView.
    void payload.handleFileOpen('/repo/with-target.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
    }, { lineRange: { startLine: 2, endLine: 2 } })
    // A subsequent forced diff jump with a line range clears switchToWorkingView and records forcedModes.
    void payload.handleFileOpen('/repo/with-target.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'unified-diff', fileDiffBase: 'head-vs-working' },
    }, { lineRange: { startLine: 12, endLine: 18 } })
    expect(registerPayload).toHaveBeenCalledTimes(2)

    opens[1]!.registration.onCommitted?.({ tab: { tabId: 'pending-2' } } as never, () => true)
    expect(harness.submittedCommands).toHaveLength(3)
    expect(harness.submittedCommands[2]?.kind).toEqual({
      case: 'setTabPresentation',
      value: expect.objectContaining({
        tab: expect.objectContaining({ tabType: TabType.FILE, tabId: 'pending-2' }),
        fileViewMode: TabFileViewMode.UNIFIED_DIFF,
        fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING,
      }),
    })
    expect(stores.metadata.get('pending-2')?.fileTarget).toMatchObject({ lineRange: { startLine: 12, endLine: 18 } })
    opens[1]!.result.resolve(true)
    await expect(third).resolves.toBe(true)
  }))

  it('forwards forceModes to archived file previews and preserves forceModes with line targets on existing archived tabs', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const publisher = createCanonicalTabPublisher(harness)
    const stores = createTestTabStores(workspaceId, undefined, () => false)
    publisher.publish(TabType.FILE, 'arch-file-1', {
      workspaceId,
      tileId: rootTileId,
      workerId: 'w-1',
      presentation: create(TabPresentationSchema, { fileViewMode: TabFileViewMode.WORKING }),
    })
    stores.metadata.patch('arch-file-1', { filePath: '/repo/existing.ts', workingDir: '/repo' })

    const onArchivedPreview = vi.fn()
    const registerPayload = vi.fn()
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
      isWorkspaceArchived: () => true,
      onArchivedPreview,
    })

    // Existing archived tab with forceModes + target updates local metadata without CRDT mutation.
    const existingOk = await payload.handleFileOpen('/repo/existing.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'unified-diff', fileDiffBase: 'merge-base-vs-working' },
    }, { lineRange: { startLine: 5, endLine: 9 } })
    expect(existingOk).toBe(true)
    expect(harness.submittedCommands).toHaveLength(0)
    expect(stores.metadata.get('arch-file-1')?.fileViewMode).toBe('unified-diff')
    expect(stores.metadata.get('arch-file-1')?.fileDiffBase).toBe('merge-base-vs-working')
    expect(stores.metadata.get('arch-file-1')?.fileTarget).toMatchObject({ lineRange: { startLine: 5, endLine: 9 } })

    // Unopened file in an archived workspace forwards forceModes + navigationTarget to onArchivedPreview.
    const previewOk = await payload.handleFileOpen('/repo/unopened.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'split-diff', fileDiffBase: 'head-vs-staged' },
    }, { lineRange: { startLine: 20, endLine: 24 } })
    expect(previewOk).toBe(true)
    expect(registerPayload).not.toHaveBeenCalled()
    expect(onArchivedPreview).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      kind: 'file',
      workerId: 'w-1',
      workspaceId,
      filePath: '/repo/unopened.ts',
      workingDir: '/repo',
      forceModes: { fileViewMode: 'split-diff', fileDiffBase: 'head-vs-staged' },
      navigationTarget: expect.objectContaining({ lineRange: { startLine: 20, endLine: 24 } }),
    }))

    // Pending archived open without onArchivedPreview still merges forceModes into local metadata on commit.
    const archivedOpens: Array<{ registration: Parameters<TabCreationCoordinator['registerPayload']>[0], result: ReturnType<typeof deferred<boolean>> }> = []
    const registerArchivedPayload = vi.fn((registration: Parameters<TabCreationCoordinator['registerPayload']>[0]) => {
      const result = deferred<boolean>()
      archivedOpens.push({ registration, result })
      return result.promise
    })
    const archivedWithoutPreview = usePayloadTabOpen({
      ...stores,
      creation: { registerPayload: registerArchivedPayload } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: () => ({
        workerId: 'w-1',
        workingDir: '/repo',
        homeDir: '/home/test',
        gitToplevel: '/repo',
      }),
      diffView: () => 'unified',
      isWorkspaceArchived: () => true,
    })
    const pendingArchived = archivedWithoutPreview.handleFileOpen('/repo/pending-arch.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
    })
    void archivedWithoutPreview.handleFileOpen('/repo/pending-arch.ts', undefined, {
      workerId: 'w-1',
      workingDir: '/repo',
      workspaceId,
      forceModes: { fileViewMode: 'unified-diff', fileDiffBase: 'head-vs-working' },
    })
    archivedOpens[0]!.registration.onCommitted?.({ tab: { tabId: 'arch-pending-1' } } as never, () => true)
    expect(harness.submittedCommands).toHaveLength(0)
    expect(stores.metadata.get('arch-pending-1')?.fileViewMode).toBe('unified-diff')
    expect(stores.metadata.get('arch-pending-1')?.fileDiffBase).toBe('head-vs-working')
    archivedOpens[0]!.result.resolve(true)
    await expect(pendingArchived).resolves.toBe(true)
  }))

  it('notifies onFileNavigationTarget when reopening an existing file tab with a line range or fragment', () => withTestLayoutBridge(async ({ workspaceId, rootTileId }) => {
    const stores = createTestTabStores(workspaceId)
    addTestTab({
      id: 'file-tab-1',
      type: TabType.FILE,
      workerId: 'w-1',
      tileId: rootTileId,
      workspaceId,
    })
    stores.metadata.patch('file-tab-1', {
      filePath: '/repo/auth.go',
      workingDir: '/repo',
      fileViewMode: 'working',
    })
    const onFileNavigationTarget = vi.fn((_tab, _target, runReveal?: () => void) => {
      runReveal?.()
    })
    const payload = usePayloadTabOpen({
      ...stores,
      creation: { registerPayload: vi.fn() } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: () => ({ workerId: 'w-1', workingDir: '/repo', homeDir: '/home', gitToplevel: '/repo' }),
      diffView: () => 'unified',
      onFileNavigationTarget,
    })

    await payload.handleFileOpen(
      '/repo/auth.go',
      undefined,
      { workerId: 'w-1', workingDir: '/repo' },
      { lineRange: { startLine: 42, endLine: 45 } },
    )

    expect(onFileNavigationTarget).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'file-tab-1' }),
      expect.objectContaining({ lineRange: { startLine: 42, endLine: 45 } }),
      expect.any(Function),
    )
  }))

  it('notifies onFileNavigationTarget when opening a new child file tab via explicitFile with a line range', () => withTestLayoutBridge(async ({ workspaceId, rootTileId }) => {
    const stores = createTestTabStores(workspaceId)
    const gitInfoSpy = vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue({
      checkoutDiscovery: GitCheckoutDiscovery.WORKTREE_FOUND,
      checkoutRoot: '/repo',
    } as never)
    const onFileNavigationTarget = vi.fn((_tab, _target, runReveal?: () => void) => {
      runReveal?.()
    })
    const observerOnObserved = vi.fn()
    let registeredOnObserved: ((tab?: unknown) => void) | undefined
    const registerPayload = vi.fn((arg: { onObserved?: (tab?: unknown) => void }) => {
      registeredOnObserved = arg.onObserved
      return Promise.resolve(true)
    })

    try {
      const payload = usePayloadTabOpen({
        ...stores,
        creation: { registerPayload } as unknown as TabCreationCoordinator,
        getActiveWorkspaceId: () => workspaceId,
        getCurrentTabContext: () => ({ workerId: 'w-1', workingDir: '/repo', homeDir: '/home', gitToplevel: '/repo' }),
        diffView: () => 'unified',
        onFileNavigationTarget,
      })

      const ok = await payload.handleFileOpen(
        '/repo/sample.ts',
        undefined,
        { workerId: 'w-1', workingDir: '/repo', parentTabId: 'agent-1', workspaceId, tileId: rootTileId },
        { lineRange: { startLine: 32, endLine: 35 } },
        { onObserved: observerOnObserved, onError: vi.fn() },
      )
      expect(ok).toBe(true)
      expect(registerPayload).toHaveBeenCalledOnce()

      const createdFileTab = {
        id: 'file-child-1',
        type: TabType.FILE,
        workerId: 'w-1',
        tileId: rootTileId,
        workspaceId,
        filePath: '/repo/sample.ts',
        workingDir: '/repo',
        parentTabId: 'agent-1',
      }
      registeredOnObserved?.(createdFileTab)

      expect(observerOnObserved).toHaveBeenCalledWith(createdFileTab)
      expect(onFileNavigationTarget).toHaveBeenCalledWith(
        createdFileTab,
        expect.objectContaining({ lineRange: { startLine: 32, endLine: 35 } }),
      )
    }
    finally {
      gitInfoSpy.mockRestore()
    }
  }))

  it('preserves forceModes on draft comment jumps without clobbering fileTarget and notifies onFileNavigationTarget before selection activates', () => withTestLayoutBridge(async ({ workspaceId, rootTileId }) => {
    const stores = createTestTabStores(workspaceId)
    addTestTab({
      id: 'file-diff-1',
      type: TabType.FILE,
      workerId: 'w-1',
      tileId: rootTileId,
      workspaceId,
    })
    stores.metadata.patch('file-diff-1', {
      filePath: '/repo/auth.go',
      workingDir: '/repo',
      fileViewMode: 'working',
    })

    const callOrder: string[] = []
    const origSetActive = stores.selection.setActive
    const setActiveSpy = vi.spyOn(stores.selection, 'setActive').mockImplementation((...args) => {
      callOrder.push('setActive')
      return origSetActive(...args)
    })
    const onFileNavigationTarget = vi.fn((_tab, _target, runReveal?: () => void) => {
      callOrder.push('onFileNavigationTarget')
      runReveal?.()
    })

    const payload = usePayloadTabOpen({
      ...stores,
      creation: { registerPayload: vi.fn() } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: () => ({ workerId: 'w-1', workingDir: '/repo', homeDir: '/home', gitToplevel: '/repo' }),
      diffView: () => 'unified',
      onFileNavigationTarget,
    })

    // 1. DraftCommentsDrawer jump passes forceModes without a FileNavigationRequest target:
    // preserves forced diff mode and neither sets fileTarget nor triggers onFileNavigationTarget.
    await payload.handleFileOpen(
      '/repo/auth.go',
      undefined,
      {
        workerId: 'w-1',
        workingDir: '/repo',
        workspaceId,
        forceModes: { fileViewMode: 'unified-diff', fileDiffBase: 'merge-base-vs-working' },
      },
    )
    expect(stores.metadata.get('file-diff-1')?.fileTarget).toBeUndefined()
    expect(onFileNavigationTarget).not.toHaveBeenCalled()
    expect(callOrder).toEqual(['setActive'])

    // 2. Reopening with both forceModes and a target notifies onFileNavigationTarget BEFORE setActive
    // so global history attaches the target to the arrival entry instead of pushing a duplicate entry.
    callOrder.length = 0
    await payload.handleFileOpen(
      '/repo/auth.go',
      undefined,
      {
        workerId: 'w-1',
        workingDir: '/repo',
        workspaceId,
        forceModes: { fileViewMode: 'head' },
      },
      { lineRange: { startLine: 18, endLine: 20 } },
    )
    expect(callOrder).toEqual(['onFileNavigationTarget', 'setActive'])
    expect(stores.metadata.get('file-diff-1')?.fileTarget).toEqual(
      expect.objectContaining({ lineRange: { startLine: 18, endLine: 20 } }),
    )

    setActiveSpy.mockRestore()
  }))
})
