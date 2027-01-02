import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactGroupLeafNode } from './artifactGroupData'
import type { ArtifactProvenanceSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ArtifactKind, ArtifactSummarySchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { leafMetaText } from './ArtifactGroupGalleryCard'

function leaf(provenance?: MessageInitShape<typeof ArtifactProvenanceSchema>): ArtifactGroupLeafNode {
  return {
    entry: {
      case: 'artifact',
      value: create(ArtifactSummarySchema, {
        latest: {
          revision: { kind: ArtifactKind.IMAGE, sourceSize: 2048n, ...(provenance ? { provenance } : {}) },
        },
      }),
    },
  } as ArtifactGroupLeafNode
}

describe('leafMetaText', () => {
  it.each(['browser', 'computer'] as const)('states the image size of a %s capture', (source) => {
    const image = { imageWidth: 1440, imageHeight: 900 }
    expect(leafMetaText(leaf({ source: { case: source, value: image } }), 'shots')).toContain('1440×900')
  })

  it('states no image size without one', () => {
    expect(leafMetaText(leaf(), 'shots')).not.toContain('×')
    expect(leafMetaText(leaf({ source: { case: 'computer', value: { imageWidth: 0, imageHeight: 900 } } }), 'shots')).not.toContain('×')
  })
})
