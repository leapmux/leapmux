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
    'report',
    'REPORT',
    'archive',
    'toString',
    ArtifactKind.HTML,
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

  it('parses valid browser provenance and rejects forged or malformed provenance', () => {
    const valid = {
      artifactPublication: {
        ...publication('image').artifactPublication,
        provenance: {
          kind: 'browser',
          captureKind: 'screenshot',
          tabId: 'b-tab-1',
          pageId: 'p1',
          sanitizedUrl: 'http://localhost:5173/settings',
          pageTitle: 'Settings',
          viewportWidth: 1440,
          viewportHeight: 900,
          elementLabel: '',
          capturedAtUnixMs: 1765110000000,
        },
      },
    }
    expect(readArtifactPublication(valid)?.provenance).toEqual({
      kind: 'browser',
      captureKind: 'screenshot',
      tabId: 'b-tab-1',
      pageId: 'p1',
      sanitizedUrl: 'http://localhost:5173/settings',
      pageTitle: 'Settings',
      viewportWidth: 1440,
      viewportHeight: 900,
      elementLabel: '',
      capturedAtUnixMs: 1765110000000,
    })

    for (const bad of [
      { kind: 'other', captureKind: 'screenshot' },
      { kind: 'browser', captureKind: 'unknown' },
      { kind: 'browser', captureKind: 'screenshot', sanitizedUrl: 'http://localhost:5173/?token=secret' },
      { kind: 'browser', captureKind: 'screenshot', sanitizedUrl: 'javascript:alert(1)' },
      { kind: 'browser', captureKind: 'screenshot', sanitizedUrl: 'data:text/html,hi' },
      { kind: 'browser', captureKind: 'screenshot', sanitizedUrl: 'file:///etc/passwd' },
      { kind: 'browser', captureKind: 'screenshot', viewportWidth: -1 },
      {
        kind: 'browser',
        captureKind: 'screenshot',
        tabId: 'x'.repeat(129),
      },
    ]) {
      expect(readArtifactPublication({
        artifactPublication: {
          ...publication('image').artifactPublication,
          provenance: bad,
        },
      })).toBeUndefined()
    }
  })
})
