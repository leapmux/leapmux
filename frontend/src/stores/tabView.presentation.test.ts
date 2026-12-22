import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabArtifactViewMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { flush } from '~/test-support/async'
import { withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'

describe('createTabView', () => {
  it('reads canonical initial file preferences without local presentation metadata', () => withTestLayoutBridge(async (harness) => {
    const stores = createTestTabStores(harness.workspaceId)
    const hub = createCanonicalTabPublisher(harness)
    hub.publish(TabType.FILE, 'file')
    hub.presentation(TabType.FILE, 'file', {
      displayMode: TabDisplayMode.SOURCE,
      fileViewMode: TabFileViewMode.UNIFIED_DIFF,
      fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
    })
    await flush()
    expect(stores.view.getById(TabType.FILE, 'file')).toMatchObject({
      displayMode: 'source',
      fileViewMode: 'unified-diff',
      fileDiffBase: 'head-vs-staged',
    })
    expect(stores.metadata.get('file')?.displayMode).toBeUndefined()
    expect(stores.metadata.get('file')?.fileViewMode).toBeUndefined()
    expect(stores.metadata.get('file')?.fileDiffBase).toBeUndefined()
    expect(harness.pendingCommands).toHaveLength(0)
  }))

  it('invalidates the projection cache for each presentation field independently', () => withTestLayoutBridge(async (harness) => {
    const stores = createTestTabStores(harness.workspaceId)
    const hub = createCanonicalTabPublisher(harness)
    hub.publish(TabType.FILE, 'file')
    const original = stores.projection()?.renderedTabs[0]
    hub.presentation(TabType.FILE, 'file', { displayMode: TabDisplayMode.SPLIT })
    expect(stores.projection()?.renderedTabs[0]).not.toBe(original)
    expect(stores.view.getById(TabType.FILE, 'file')).toMatchObject({ displayMode: 'split' })
    const display = stores.projection()?.renderedTabs[0]
    hub.presentation(TabType.FILE, 'file', { fileViewMode: TabFileViewMode.HEAD })
    expect(stores.projection()?.renderedTabs[0]).not.toBe(display)
    expect(stores.view.getById(TabType.FILE, 'file')).toMatchObject({ fileViewMode: 'head' })
    const view = stores.projection()?.renderedTabs[0]
    hub.presentation(TabType.FILE, 'file', { fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING })
    expect(stores.projection()?.renderedTabs[0]).not.toBe(view)
    expect(stores.view.getById(TabType.FILE, 'file')).toMatchObject({ fileDiffBase: 'head-vs-working' })
    await flush()
  }))

  it('reads canonical Hub presentation directly in active workspaces without local metadata shadow', () => withTestLayoutBridge(async (harness) => {
    const stores = createTestTabStores(harness.workspaceId, undefined, () => true)
    const hub = createCanonicalTabPublisher(harness)
    hub.publish(TabType.FILE, 'file')
    stores.metadata.patch('file', { displayMode: 'source', fileViewMode: 'split-diff', fileDiffBase: 'head-vs-staged' })
    hub.presentation(TabType.FILE, 'file', {
      displayMode: TabDisplayMode.RENDER,
      fileViewMode: TabFileViewMode.WORKING,
      fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING,
    })
    await flush()
    expect(stores.view.getById(TabType.FILE, 'file')).toMatchObject({
      displayMode: 'render',
      fileViewMode: 'working',
      fileDiffBase: 'head-vs-working',
    })
    expect(harness.pendingCommands).toHaveLength(0)
  }))

  it('keeps local per-client overrides in archived workspaces when canonical preferences differ', () => withTestLayoutBridge(async (harness) => {
    const stores = createTestTabStores(harness.workspaceId, undefined, () => false)
    const hub = createCanonicalTabPublisher(harness)
    hub.publish(TabType.FILE, 'file')
    hub.publish(TabType.ARTIFACT, 'art')
    stores.metadata.patch('file', { displayMode: 'source', fileViewMode: 'split-diff', fileDiffBase: 'head-vs-staged' })
    stores.metadata.patch('art', { artifactViewMode: 'source' })
    hub.presentation(TabType.FILE, 'file', {
      displayMode: TabDisplayMode.RENDER,
      fileViewMode: TabFileViewMode.WORKING,
      fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING,
    })
    hub.presentation(TabType.ARTIFACT, 'art', { artifactViewMode: TabArtifactViewMode.PREVIEW })
    await flush()
    expect(stores.view.getById(TabType.FILE, 'file')).toMatchObject({
      displayMode: 'source',
      fileViewMode: 'split-diff',
      fileDiffBase: 'head-vs-staged',
    })
    expect(stores.view.getById(TabType.ARTIFACT, 'art')).toMatchObject({
      artifactViewMode: 'source',
    })
    expect(harness.pendingCommands).toHaveLength(0)
  }))

  it('reads canonical artifactViewMode directly in active workspaces', () => withTestLayoutBridge(async (harness) => {
    const stores = createTestTabStores(harness.workspaceId, undefined, () => true)
    const hub = createCanonicalTabPublisher(harness)
    hub.publish(TabType.ARTIFACT, 'art')
    hub.presentation(TabType.ARTIFACT, 'art', { artifactViewMode: TabArtifactViewMode.SOURCE })
    await flush()
    expect(stores.view.getById(TabType.ARTIFACT, 'art')).toMatchObject({
      artifactViewMode: 'source',
    })
  }))

  it('refreshes canonical preferences while holding an unresolved placement', () => withTestLayoutBridge(async (harness) => {
    const stores = createTestTabStores(harness.workspaceId)
    const hub = createCanonicalTabPublisher(harness)
    hub.publish(TabType.FILE, 'file')
    expect(stores.view.getById(TabType.FILE, 'file')?.tileId).toBe(harness.rootTileId)
    harness.mutateConfirmed(state => ({
      ...state,
      tabs: {
        ...state.tabs,
        file: {
          ...state.tabs.file!,
          tileId: 'not-yet-delivered',
        },
      },
    }))
    hub.presentation(TabType.FILE, 'file', {
      displayMode: TabDisplayMode.SPLIT,
      fileViewMode: TabFileViewMode.SPLIT_DIFF,
      fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
    })
    await flush()
    expect(stores.view.getById(TabType.FILE, 'file')).toMatchObject({
      tileId: harness.rootTileId,
      displayMode: 'split',
      fileViewMode: 'split-diff',
      fileDiffBase: 'head-vs-staged',
    })
  }))

  it.each([TabType.AGENT, TabType.TERMINAL, TabType.IMAGE])('ignores file preferences on tab type %s', type => withTestLayoutBridge(async (harness) => {
    const stores = createTestTabStores(harness.workspaceId)
    const hub = createCanonicalTabPublisher(harness)
    hub.publish(type, 'other')
    hub.presentation(type, 'other', {
      displayMode: TabDisplayMode.SPLIT,
      fileViewMode: TabFileViewMode.SPLIT_DIFF,
      fileDiffBase: TabFileDiffBase.HEAD_VS_STAGED,
    })
    await flush()
    const tab = stores.view.getById(type, 'other')
    expect(tab).toBeDefined()
    expect(tab).not.toHaveProperty('displayMode')
    expect(tab).not.toHaveProperty('fileViewMode')
    expect(tab).not.toHaveProperty('fileDiffBase')
  }))
})
