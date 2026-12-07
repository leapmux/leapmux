import { describe, expect, it } from 'vitest'
import { ArtifactKind, ArtifactKindSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { readArtifactPublication } from './artifactPublication'

function publication(kind: unknown) {
  return {
    artifactPublication: {
      artifactId: 'artifact',
      revisionId: 'revision',
      ordinal: 1,
      kind,
      title: 'Build result',
      summary: '',
      inline: false,
      mediaType: 'application/octet-stream',
      fileName: 'source',
      sourceSize: 8,
    },
  }
}

describe('readArtifactPublication', () => {
  it('accepts the Go envelope token for every declared artifact kind', () => {
    for (const value of ArtifactKindSchema.values) {
      if (value.number === ArtifactKind.UNSPECIFIED)
        continue
      const token = value.name.replace(/^ARTIFACT_KIND_/u, '').toLowerCase()
      expect(readArtifactPublication(publication(token))?.artifactKind).toBe(value.number)
    }
  })

  it.each([
    'unspecified',
    'REPORT',
    'archive',
    'toString',
    ArtifactKind.REPORT,
  ])('rejects an invalid kind token %s', (kind) => {
    expect(readArtifactPublication(publication(kind))).toBeUndefined()
  })

  it('rejects inline true for PDF and accepts inline true for SVG', () => {
    const pdfInline = publication('pdf')
    pdfInline.artifactPublication.inline = true
    expect(readArtifactPublication(pdfInline)).toBeUndefined()

    const svgInline = publication('svg')
    svgInline.artifactPublication.inline = true
    svgInline.artifactPublication.mediaType = 'image/svg+xml'
    expect(readArtifactPublication(svgInline)?.inline).toBe(true)
  })
})
