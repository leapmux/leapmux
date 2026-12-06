import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabPayloadSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import {
  artifactLibraryTabPayload,
  artifactTabPayload,
  fileTabPayload,
  imageTabPayload,
  tabPayloadTypeForView,
  tabPayloadView,
} from './tabPayload'

describe('tabPayloadView', () => {
  it('decodes the file branch', () => {
    const payload = create(TabPayloadSchema, fileTabPayload('/repo/a.ts', '/repo'))
    expect(tabPayloadView(payload)).toEqual({ kind: 'file', filePath: '/repo/a.ts', workingDir: '/repo' })
  })

  it('decodes the image branch without a workingDir', () => {
    const payload = create(TabPayloadSchema, imageTabPayload({
      agentId: 'a1',
      seq: 42n,
      imageIndex: 1,
      title: 'Read',
    }))
    expect(tabPayloadView(payload)).toEqual({
      kind: 'image',
      agentId: 'a1',
      seq: 42n,
      imageIndex: 1,
      title: 'Read',
      workingDir: '',
    })
  })

  it('decodes library-sourced artifact payloads and artifactLibrary payloads', () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'a1', revisionId: 'r1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const artifactPayload = create(TabPayloadSchema, artifactTabPayload(address))
    expect(tabPayloadView(artifactPayload)).toEqual({
      kind: 'artifact',
      workingDir: '',
      address,
    })

    const falseLibrary = create(TabPayloadSchema, artifactTabPayload(create(ArtifactAddressSchema, {
      ref: { artifactId: 'a1', revisionId: 'r1' },
      source: {
        reference: { case: 'library', value: false },
      },
    })))
    expect(tabPayloadView(falseLibrary)).toBeNull()

    const libraryPayload = create(TabPayloadSchema, artifactLibraryTabPayload('/repo/wt'))
    const decoded = tabPayloadView(libraryPayload)
    expect(decoded).toEqual({ kind: 'artifactLibrary', workingDir: '/repo/wt' })
    expect(tabPayloadTypeForView(decoded!)).toBe(TabType.ARTIFACTS)
  })

  it('returns null for an absent payload', () => {
    expect(tabPayloadView(undefined)).toBeNull()
  })

  it('returns null for a payload stating no kind', () => {
    // A tab kind a newer peer registered. Returning a half-built `file` view
    // would render it as an empty FILE tab, which is worse than saying nothing.
    expect(tabPayloadView(create(TabPayloadSchema, { workingDir: '/repo' }))).toBeNull()
  })
})
