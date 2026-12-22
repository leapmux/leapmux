import type { TabCreationCoordinator } from './useTabCreation'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabArtifactViewMode, TabFileViewMode, TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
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
