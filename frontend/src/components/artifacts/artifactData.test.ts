import { clone, create } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import {
  ArtifactKind,
  ArtifactRepresentation,
  ArtifactRevisionSchema,
  GetArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { deferred } from '~/test-support/async'
import { readArtifactBody } from './artifactData'

const source = Uint8Array.of(0x00, 0xFF, 0x09, 0x80)
const revision = create(ArtifactRevisionSchema, {
  address: {
    ref: { artifactId: 'artifact-1', revisionId: 'revision-1' },
    source: {
      reference: { case: 'messageId', value: 'message-1' },
    },
  },
  kind: ArtifactKind.BINARY,
  ordinal: 1n,
  schemaVersion: 1,
  sourceSize: BigInt(source.byteLength),
  sha256: sha256(source),
  mediaType: 'application/octet-stream',
  title: 'Exact source',
})

const address = revision.address!

function page(chunk: Uint8Array, currentRevision = revision, bytes = source) {
  return create(GetArtifactResponseSchema, {
    revision: currentRevision,
    totalSize: BigInt(bytes.byteLength),
    representationSha256: sha256(bytes),
    chunk,
  })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('readArtifactBody', () => {
  it('uses advancing offsets and returns exact bytes for a separate table representation', async () => {
    const table = Uint8Array.of(0x12, 0x20, 0x21, 0x10, 0x40)
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(page(table.slice(0, 2), revision, table))
      .mockResolvedValueOnce(page(table.slice(2), revision, table))

    const result = await readArtifactBody('worker-1', address, ArtifactRepresentation.DELIMITED_TABLE, new AbortController().signal)

    expect(result.bytes).toEqual(table)
    expect(result.revision).toEqual(revision)
    expect(request.mock.calls.map(([, input]) => input?.offset)).toEqual([0n, 2n])
  })

  it('refuses changed revision metadata even when both pages carry matching bytes', async () => {
    const changed = clone(ArtifactRevisionSchema, revision)
    changed.kind = ArtifactKind.HTML
    changed.mediaType = 'text/html'
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(page(source.slice(0, 2)))
      .mockResolvedValueOnce(page(source.slice(2), changed))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('Artifact range changed during transfer')
  })

  it('refuses a response that switches the authorized source association', async () => {
    const changed = clone(ArtifactRevisionSchema, revision)
    changed.address!.source!.reference = { case: 'messageId', value: 'message-2' }
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(page(source, changed))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('invalid artifact range')
  })

  it('propagates cancellation when the final page resolves just after abort', async () => {
    const pending = deferred<ReturnType<typeof page>>()
    vi.spyOn(workerArtifact, 'getArtifact').mockReturnValueOnce(pending.promise)
    const controller = new AbortController()
    const result = readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, controller.signal)
    const cancelled = new DOMException('Artifact replaced', 'AbortError')
    controller.abort(cancelled)
    pending.resolve(page(source))

    await expect(result).rejects.toBe(cancelled)
  })

  it('rejects a response that makes no progress', async () => {
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(page(new Uint8Array()))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('invalid artifact range')
  })

  it('rejects different bytes with the same declared size and digest', async () => {
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(page(Uint8Array.of(0, 1, 2, 3)))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('did not match its saved digest')
  })
})
