import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabArtifactViewMode, TabAttentionMode, TabCreationSchema, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { addTestTab, withTestLayoutBridge } from './layoutBridge'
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

  it('normalizes UNSPECIFIED attentionMode to NORMAL and resets DELEGATED on detach', () => {
    withTestLayoutBridge((harness) => {
      const publisher = createCanonicalTabPublisher(harness)
      const pub = publisher.publish(TabType.AGENT, 'unspec-tab', {
        attentionMode: TabAttentionMode.UNSPECIFIED,
      })
      expect(pub.attentionMode).toBe(TabAttentionMode.NORMAL)
      expect(harness.confirmedState.tabs['unspec-tab']?.attentionMode).toBe(TabAttentionMode.NORMAL)

      addTestTab({
        type: TabType.AGENT,
        id: 'bridge-unspec',
        tileId: harness.rootTileId,
        attentionMode: TabAttentionMode.UNSPECIFIED,
      })
      expect(harness.confirmedState.tabs['bridge-unspec']?.attentionMode).toBe(TabAttentionMode.NORMAL)

      publisher.publish(TabType.AGENT, 'del-child', {
        parentTabId: 'unspec-tab',
        attentionMode: TabAttentionMode.DELEGATED,
      })
      publisher.publish(TabType.AGENT, 'mut-child', {
        parentTabId: 'unspec-tab',
        attentionMode: TabAttentionMode.MUTED,
      })
      publisher.presentation(TabType.AGENT, 'del-child', { parentTabId: '' })
      publisher.presentation(TabType.AGENT, 'mut-child', { parentTabId: '' })
      expect(harness.confirmedState.tabs['del-child']?.attentionMode).toBe(TabAttentionMode.NORMAL)
      expect(harness.confirmedState.tabs['mut-child']?.attentionMode).toBe(TabAttentionMode.MUTED)
    })
  })
})
