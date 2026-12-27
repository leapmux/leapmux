import { describe, expect, it } from 'vitest'
import {
  MAX_ARTIFACT_GROUP_ITEMS,
  MAX_ARTIFACT_GROUP_PATH_CHARS,
  MAX_ARTIFACT_GROUP_PREVIEW_ITEMS,
  MAX_ARTIFACT_GROUP_THUMBNAIL_STRIP,
  MAX_ARTIFACT_TITLE_CHARS,
} from '~/generated/contracts/artifacts'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { readArtifactGroupPublication } from './artifactGroupPublication'

const image = { relativePath: 'desktop/cart.png', title: 'Cart', kind: 'image', isGroup: false, artifactId: 'a1', revisionId: 'r1', ordinal: 2 }
const subgroup = { relativePath: 'desktop', title: 'Desktop', isGroup: true, groupId: 'g2', itemCount: 3 }

function publication(overrides: Record<string, unknown> = {}) {
  return {
    artifactGroupPublication: {
      groupId: 'g1',
      title: 'Checkout',
      summary: 'All steps',
      itemCount: 4,
      subgroupCount: 1,
      totalSize: 2048,
      kindCounts: [{ kind: 'image', count: 3 }, { kind: 'markdown', count: 1 }],
      previewItems: [image, subgroup],
      mediaPreviews: [image],
      ...overrides,
    },
  }
}

describe('readArtifactGroupPublication', () => {
  it('reads the envelope of the Worker', () => {
    expect(readArtifactGroupPublication(publication())).toEqual({
      kind: 'artifactGroupPublication',
      groupId: 'g1',
      title: 'Checkout',
      summary: 'All steps',
      itemCount: 4,
      subgroupCount: 1,
      totalSize: 2048,
      kindCounts: [{ kind: ArtifactKind.IMAGE, count: 3 }, { kind: ArtifactKind.MARKDOWN, count: 1 }],
      previewItems: [
        { isGroup: false, relativePath: 'desktop/cart.png', title: 'Cart', artifactKind: ArtifactKind.IMAGE, artifactId: 'a1', revisionId: 'r1', ordinal: 2 },
        { isGroup: true, relativePath: 'desktop', title: 'Desktop', groupId: 'g2', itemCount: 3 },
      ],
      mediaPreviews: [
        { isGroup: false, relativePath: 'desktop/cart.png', title: 'Cart', artifactKind: ArtifactKind.IMAGE, artifactId: 'a1', revisionId: 'r1', ordinal: 2 },
      ],
    })
  })

  it('reads an empty group, whose subgroups state no item count', () => {
    const row = readArtifactGroupPublication(publication({
      summary: '',
      itemCount: 0,
      totalSize: 0,
      kindCounts: [],
      previewItems: [{ relativePath: 'later', title: 'Later', isGroup: true, groupId: 'g3' }],
      mediaPreviews: [],
    }))
    expect(row?.previewItems).toEqual([{ isGroup: true, relativePath: 'later', title: 'Later', groupId: 'g3', itemCount: 0 }])
  })

  it.each([
    ['another envelope', { artifactPublication: {} }],
    ['no object', null],
    ['a group without a body', { artifactGroupPublication: 'x' }],
    ['a missing ID', publication({ groupId: undefined })],
    ['an invalid ID', publication({ groupId: 'a b' })],
    ['a blank title', publication({ title: ' ' })],
    ['a long title', publication({ title: 'x'.repeat(MAX_ARTIFACT_TITLE_CHARS + 1) })],
    ['a missing summary', publication({ summary: undefined })],
    ['a negative count', publication({ itemCount: -1 })],
    ['a fractional count', publication({ subgroupCount: 0.5 })],
    ['a count above the limit', publication({ itemCount: MAX_ARTIFACT_GROUP_ITEMS + 1 })],
    ['a missing size', publication({ totalSize: undefined })],
    ['missing kind counts', publication({ kindCounts: undefined })],
    ['an unknown kind', publication({ kindCounts: [{ kind: 'video', count: 1 }] })],
    ['a missing preview list', publication({ previewItems: null })],
    ['too many preview items', publication({ previewItems: Array.from({ length: MAX_ARTIFACT_GROUP_PREVIEW_ITEMS + 1 }, () => image) })],
    ['too many thumbnails', publication({ mediaPreviews: Array.from({ length: MAX_ARTIFACT_GROUP_THUMBNAIL_STRIP + 1 }, () => image) })],
    ['a subgroup as a thumbnail', publication({ mediaPreviews: [subgroup] })],
    ['an artifact without a version', publication({ previewItems: [{ ...image, revisionId: '' }] })],
    ['an artifact with the ordinal 0', publication({ previewItems: [{ ...image, ordinal: 0 }] })],
    ['an entry without a type', publication({ previewItems: [{ ...image, isGroup: undefined }] })],
    ['an absolute path', publication({ previewItems: [{ ...image, relativePath: '/cart.png' }] })],
    ['a long path', publication({ previewItems: [{ ...image, relativePath: 'x'.repeat(MAX_ARTIFACT_GROUP_PATH_CHARS + 1) }] })],
  ])('refuses %s', (_, value) => {
    expect(readArtifactGroupPublication(value)).toBeUndefined()
  })
})
