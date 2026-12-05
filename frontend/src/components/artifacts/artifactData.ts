import type { ArtifactAddress, ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import { equals } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { workerArtifact } from '~/api/workerRpc'
import { MAX_ARTIFACT_MARKUP_BYTES, MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { ArtifactAddressSchema, ArtifactRepresentation, ArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'

export interface ArtifactBody {
  revision: ArtifactRevision
  bytes: Uint8Array<ArrayBuffer>
}

function equalBytes(a: Uint8Array, b: Uint8Array): boolean {
  return a.length === b.length && a.every((value, index) => b[index] === value)
}

/** Fetch one immutable representation and verify every page against its first reply. */
export async function readArtifactBody(
  workerId: string,
  address: ArtifactAddress,
  representation: ArtifactRepresentation,
  signal: AbortSignal,
): Promise<ArtifactBody> {
  let offset = 0
  let digest: Uint8Array | undefined
  let revision: ArtifactRevision | undefined
  let bytes: Uint8Array<ArrayBuffer> | undefined
  const max = representation === ArtifactRepresentation.SOURCE
    ? MAX_ARTIFACT_SOURCE_BYTES
    : MAX_ARTIFACT_MARKUP_BYTES * 4
  do {
    signal.throwIfAborted()
    const reply = await workerArtifact.getArtifact(workerId, {
      address,
      representation,
      offset: BigInt(offset),
      limit: max,
    }, { signal })
    signal.throwIfAborted()
    const current = reply.revision
    if (current?.address === undefined
      || !equals(ArtifactAddressSchema, current.address, address)
      || reply.totalSize < 1n || reply.totalSize > BigInt(max)
      || reply.representationSha256.length !== 32
      || reply.chunk.length === 0 || reply.chunk.length > Number(reply.totalSize) - offset) {
      throw new Error('Worker returned an invalid artifact range')
    }
    if (bytes === undefined) {
      bytes = new Uint8Array(Number(reply.totalSize))
      revision = current
      digest = reply.representationSha256
    }
    else if (Number(reply.totalSize) !== bytes.length || digest === undefined || revision === undefined
      || !equalBytes(digest, reply.representationSha256)
      || !equals(ArtifactRevisionSchema, revision, current)) {
      throw new Error('Artifact range changed during transfer')
    }
    bytes.set(reply.chunk, offset)
    offset += reply.chunk.length
  } while (offset < bytes.length)

  if (digest === undefined || revision === undefined || !equalBytes(digest, sha256(bytes))
    || (representation === ArtifactRepresentation.SOURCE
      && (BigInt(bytes.length) !== revision.sourceSize || !equalBytes(digest, revision.sha256)))) {
    throw new Error('Artifact source did not match its saved digest')
  }
  return { revision, bytes }
}
