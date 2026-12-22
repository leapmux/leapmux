import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabArtifactViewMode, TabCreationSchema, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { withTestLayoutBridge } from './layoutBridge'
import { createCanonicalTabPublisher } from './tabPublication'

afterEach(() => vi.restoreAllMocks())

describe('createCanonicalTabPublisher', () => {
  it('supplies a rank from the canonical lowercase alphabet', () => {
    withTestLayoutBridge((harness) => {
      const publisher = createCanonicalTabPublisher(harness)
      const publication = publisher.publish(TabType.FILE, 'published-file')
      expect(publication.position).toMatch(/^[a-z]+$/)
      expect(harness.speculativeState.tabs['published-file']?.position).toBe(publication.position)
    })
  })

  it('delivers placement and initial presentation atomically', () => {
    withTestLayoutBridge((harness) => {
      const publisher = createCanonicalTabPublisher(harness)
      const mutate = vi.spyOn(harness, 'mutateConfirmed')
      publisher.publishCreation(TabType.FILE, 'worker', create(TabCreationSchema, {
        tabId: 'published-file',
        placement: {
          workspaceId: harness.workspaceId,
          destination: { case: 'tileId', value: harness.rootTileId },
        },
        presentation: {
          displayMode: TabDisplayMode.RENDER,
          fileViewMode: TabFileViewMode.UNIFIED_DIFF,
          fileDiffBase: TabFileDiffBase.HEAD_VS_WORKING,
          artifactViewMode: TabArtifactViewMode.SOURCE,
        },
      }))
      expect(mutate).toHaveBeenCalledOnce()
      const tab = harness.speculativeState.tabs['published-file']!
      expect(tab.tileId).toBe(harness.rootTileId)
      expect(tab.displayMode).toBe(TabDisplayMode.RENDER)
      expect(tab.fileViewMode).toBe(TabFileViewMode.UNIFIED_DIFF)
      expect(tab.fileDiffBase).toBe(TabFileDiffBase.HEAD_VS_WORKING)
      expect(tab.artifactViewMode).toBe(TabArtifactViewMode.SOURCE)
    })
  })

  it('preserves explicitly supplied unspecified presentation fields', () => {
    withTestLayoutBridge((harness) => {
      const publisher = createCanonicalTabPublisher(harness)
      publisher.publishCreation(TabType.FILE, 'worker', create(TabCreationSchema, {
        tabId: 'published-file',
        placement: {
          workspaceId: harness.workspaceId,
          destination: { case: 'tileId', value: harness.rootTileId },
        },
        presentation: {
          displayMode: 0,
          fileViewMode: 0,
          fileDiffBase: 0,
          artifactViewMode: 0,
        },
      }))
      const tab = harness.speculativeState.tabs['published-file']!
      expect(tab.displayMode).toBe(0)
      expect(tab.fileViewMode).toBe(0)
      expect(tab.fileDiffBase).toBe(0)
      expect(tab.artifactViewMode).toBe(0)
    })
  })
})
