import type { ArtifactAddress, ArtifactOrigin, ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import { equals } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { workerArtifact } from '~/api/workerRpc'
import { MAX_ARTIFACT_MARKUP_BYTES, MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { ArtifactAddressSchema, ArtifactKind, ArtifactRepresentation, ArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'

export interface ArtifactBody {
  revision: ArtifactRevision
  bytes: Uint8Array<ArrayBuffer>
  sourceVerified: boolean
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
  let origin: ArtifactOrigin | undefined
  let bytes: Uint8Array<ArrayBuffer> | undefined
  let max = representation === ArtifactRepresentation.DELIMITED_TABLE
    ? MAX_ARTIFACT_MARKUP_BYTES * 4
    : MAX_ARTIFACT_SOURCE_BYTES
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
    if (representation === ArtifactRepresentation.PREVIEW && current && previewCanDiffer(current.kind)) {
      max = current.kind === ArtifactKind.CSV || current.kind === ArtifactKind.TSV
        ? MAX_ARTIFACT_MARKUP_BYTES * 4
        : MAX_ARTIFACT_MARKUP_BYTES
    }
    if (current?.address === undefined
      || !equals(ArtifactAddressSchema, current.address, address)
      || current.sourceSize < 1n || current.sourceSize > BigInt(MAX_ARTIFACT_SOURCE_BYTES)
      || current.sha256.length !== 32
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
    origin = reply.origin
    bytes.set(reply.chunk, offset)
    offset += reply.chunk.length
  } while (offset < bytes.length)

  if (digest === undefined || revision === undefined || !equalBytes(digest, sha256(bytes)))
    throw new Error('Artifact source did not match its saved digest')
  const sourceVerified = BigInt(bytes.length) === revision.sourceSize && equalBytes(digest, revision.sha256)
  if (!sourceVerified && (representation === ArtifactRepresentation.SOURCE
    || (representation === ArtifactRepresentation.PREVIEW && !previewCanDiffer(revision.kind)))) {
    throw new Error('Artifact source did not match its saved digest')
  }
  return {
    revision: {
      ...revision,
      originAgentId: origin?.agentId ?? '',
      originMessageId: origin?.messageId ?? '',
      originMessageSeq: origin?.messageSeq ?? 0n,
    },
    bytes,
    sourceVerified,
  }
}

function previewCanDiffer(kind: ArtifactKind): boolean {
  switch (kind) {
    case ArtifactKind.CSV:
    case ArtifactKind.TSV:
    case ArtifactKind.MERMAID:
    case ArtifactKind.CAROUSEL:
    case ArtifactKind.TABLE:
      return true
    default:
      return false
  }
}
