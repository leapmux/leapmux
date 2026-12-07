import type { ArtifactLink } from './artifactLinks'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createOriginalArtifactViewers } from './originalArtifactViewers'

function linkFor(id: string): ArtifactLink {
  return {
    workspaceId: 'workspace',
    workerId: 'worker',
    artifactId: id,
    revisionId: `${id}-revision`,
    sourceKind: 'tab',
    sourceId: `${id}-original`,
  }
}

function replacementFor(link: ArtifactLink) {
  return {
    id: `${link.artifactId}-replacement`,
    workspaceId: link.workspaceId,
    workerId: link.workerId,
    artifactAddress: create(ArtifactAddressSchema, {
      ref: { artifactId: link.artifactId, revisionId: link.revisionId },
    }),
  }
}

describe('createOriginalArtifactViewers', () => {
  it('keeps both exact close actions when two replacement tabs are open', async () => {
    const close = vi.fn().mockResolvedValue(undefined)
    const originals = createOriginalArtifactViewers(() => 'owner', close)
    const first = linkFor('first')
    const second = linkFor('second')
    originals.remember(first, 'owner')
    const closeFirst = originals.closeFor(replacementFor(first))!
    originals.remember(second, 'owner')

    expect(originals.closeFor(replacementFor(first))).toBeDefined()
    await expect(closeFirst()).resolves.toBe(true)
    expect(originals.closeFor(replacementFor(first))).toBeUndefined()
    await expect(originals.closeFor(replacementFor(second))!()).resolves.toBe(true)
    expect(close.mock.calls).toEqual([
      [first.workerId, first.sourceId],
      [second.workerId, second.sourceId],
    ])
  })

  it('keeps separate original pins for a shared revision and clears them on account change', async () => {
    const close = vi.fn().mockResolvedValue(undefined)
    const originals = createOriginalArtifactViewers(() => 'owner', close)
    const first = linkFor('shared')
    const second: ArtifactLink = { ...first, sourceKind: 'tab', sourceId: 'second-original' }
    const tab = replacementFor(first)
    originals.remember(first, 'owner')
    originals.remember(second, 'owner')
    originals.remember(second, 'owner')

    await expect(originals.closeFor(tab)!()).resolves.toBe(true)
    expect(close).toHaveBeenCalledExactlyOnceWith(second.workerId, second.sourceId)
    const closeFirst = originals.closeFor(tab)!
    originals.clear()
    await expect(closeFirst()).resolves.toBe(false)
    expect(originals.closeFor(tab)).toBeUndefined()
    expect(close).toHaveBeenCalledTimes(1)
  })
})
