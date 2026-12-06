import type { ArtifactAddress, ArtifactOrigin, ArtifactRevision, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create, equals } from '@bufbuild/protobuf'
import { workerArtifact } from '~/api/workerRpc'
import { MAX_ARTIFACT_MARKUP_BYTES, MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { ArtifactAddressSchema, ArtifactKind, ArtifactRefSchema, ArtifactRepresentation, ArtifactRevisionSchema, ArtifactSourceSchema } from '~/generated/proto/leapmux/v1/artifact_pb'

export interface ArtifactBody {
  revision: ArtifactRevision
  origin: ArtifactOrigin | undefined
  bytes: Uint8Array<ArrayBuffer>
  representation: ArtifactRepresentation
}

export function artifactViewAddress(view: ArtifactRevisionView | undefined): ArtifactAddress | undefined {
  const ref = view?.revision?.ref
  const source = view?.source
  const sourceRef = source?.reference
  const hasSource = sourceRef?.case === 'library'
    ? sourceRef.value === true
    : Boolean(sourceRef?.value)
  return ref && source && hasSource
    ? create(ArtifactAddressSchema, { ref, source })
    : undefined
}

function representationLimit(
  requested: ArtifactRepresentation,
  returned: ArtifactRepresentation,
  kind: ArtifactKind,
): number {
  const delimited = kind === ArtifactKind.CSV || kind === ArtifactKind.TSV
  switch (returned) {
    case ArtifactRepresentation.SOURCE:
      return requested === ArtifactRepresentation.SOURCE || (requested === ArtifactRepresentation.PREVIEW && !delimited)
        ? MAX_ARTIFACT_SOURCE_BYTES
        : 0
    case ArtifactRepresentation.PREVIEW: {
      const markdown = kind === ArtifactKind.MERMAID || kind === ArtifactKind.CAROUSEL || kind === ArtifactKind.TABLE
      return requested === ArtifactRepresentation.PREVIEW && markdown
        ? MAX_ARTIFACT_MARKUP_BYTES
        : 0
    }
    case ArtifactRepresentation.DELIMITED_TABLE:
      return delimited && (requested === ArtifactRepresentation.DELIMITED_TABLE || requested === ArtifactRepresentation.PREVIEW)
        ? MAX_ARTIFACT_MARKUP_BYTES * 4
        : 0
    default:
      return 0
  }
}

/** Fetch one immutable representation and check that its metadata stays stable. */
export async function readArtifactBody(
  workerId: string,
  address: ArtifactAddress,
  representation: ArtifactRepresentation,
  signal: AbortSignal,
): Promise<ArtifactBody> {
  const { ref, source } = address
  let offset = 0
  let body: ArtifactBody | undefined
  do {
    signal.throwIfAborted()
    const reply = await workerArtifact.getArtifact(workerId, {
      address,
      representation,
      offset: BigInt(offset),
      limit: MAX_ARTIFACT_SOURCE_BYTES,
    }, { signal })
    signal.throwIfAborted()
    const view = reply.view
    const current = view?.revision
    if (ref === undefined || source === undefined || current?.ref === undefined || view?.source === undefined
      || !equals(ArtifactRefSchema, current.ref, ref)
      || !equals(ArtifactSourceSchema, view.source, source)
      || current.sourceSize < 1n || current.sourceSize > BigInt(MAX_ARTIFACT_SOURCE_BYTES)
      || reply.totalSize < 1n || reply.totalSize > BigInt(representationLimit(representation, reply.representation, current.kind))
      || (reply.representation === ArtifactRepresentation.SOURCE && reply.totalSize !== current.sourceSize)
      || reply.chunk.length === 0 || reply.chunk.length > Number(reply.totalSize) - offset) {
      throw new Error('Worker returned an invalid artifact range')
    }
    if (body === undefined) {
      body = {
        revision: current,
        origin: view.origin,
        bytes: new Uint8Array(Number(reply.totalSize)),
        representation: reply.representation,
      }
    }
    else if (Number(reply.totalSize) !== body.bytes.length || reply.representation !== body.representation
      || !equals(ArtifactRevisionSchema, body.revision, current)) {
      throw new Error('Artifact range changed during transfer')
    }
    body.origin = view.origin
    body.bytes.set(reply.chunk, offset)
    offset += reply.chunk.length
  } while (offset < body.bytes.length)
  return body
}
