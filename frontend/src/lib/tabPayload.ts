// The client half of `leapmux.v1.TabPayload` describes what a FILE, IMAGE, or
// ARTIFACT tab displays. The Worker sends it over the private E2EE channel.
//
// The proto's oneof is awkward to read at a call site (`payload.kind.case`,
// `payload.kind.value`), and every consumer wants the same flat, discriminated
// shape. This module is the one place that translation lives, in both
// directions, so a new tab kind is one file to edit rather than a search.

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { TabPayload, TabPayloadSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'

/** A decoded payload, discriminated by tab kind. */
export type TabPayloadView
  = | { kind: 'file', workingDir: string, filePath: string }
    | {
      kind: 'image'
      workingDir: ''
      /** The agent whose transcript holds the message. */
      agentId: string
      /** Per-agent message seq, the same addressing the scroll rail uses. */
      seq: bigint
      /** Which image of that message, in `imagesForRow` order. */
      imageIndex: number
      /** Display name for the tab strip. */
      title: string
    }
    | { kind: 'artifact', workingDir: '', address: ArtifactAddress }
    | { kind: 'artifactLibrary', workingDir: string }

const tabPayloadTypes = {
  file: TabType.FILE,
  image: TabType.IMAGE,
  artifact: TabType.ARTIFACT,
  artifactLibrary: TabType.ARTIFACTS,
} satisfies Record<TabPayloadView['kind'], TabType>

export function tabPayloadTypeForView(payload: TabPayloadView): TabType {
  return tabPayloadTypes[payload.kind]
}

/**
 * Decode a wire payload. Returns null for an absent payload and for one whose
 * oneof case this client does not know — a tab kind added by a newer peer, which
 * must render as "not supported" rather than as a broken FILE tab.
 */
export function tabPayloadView(payload: TabPayload | undefined): TabPayloadView | null {
  const kind = payload?.kind
  if (!kind)
    return null
  const workingDir = payload?.workingDir ?? ''
  if (kind.case === 'file')
    return { kind: 'file', workingDir, filePath: kind.value.filePath }
  if (kind.case === 'image') {
    return {
      kind: 'image',
      workingDir: '',
      agentId: kind.value.agentId,
      seq: kind.value.seq,
      imageIndex: kind.value.imageIndex,
      title: kind.value.title,
    }
  }
  if (kind.case === 'artifact') {
    const ref = kind.value.ref
    const sourceRef = kind.value.source?.reference
    const hasSource = sourceRef?.case === 'library'
      ? sourceRef.value === true
      : Boolean(sourceRef?.value)
    if (ref?.artifactId && ref.revisionId && hasSource)
      return { kind: 'artifact', workingDir: '', address: kind.value }
  }
  if (kind.case === 'artifactLibrary')
    return { kind: 'artifactLibrary', workingDir }
  return null
}

export function artifactTabPayload(address: ArtifactAddress): MessageInitShape<typeof TabPayloadSchema> {
  return {
    kind: { case: 'artifact', value: address },
  }
}

export function artifactLibraryTabPayload(workingDir: string): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir,
    kind: { case: 'artifactLibrary', value: {} },
  }
}

/** Build the FILE case for `registerTabPayload`. */
export function fileTabPayload(filePath: string, workingDir: string): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir,
    kind: {
      case: 'file',
      value: { filePath },
    },
  }
}

/** Build the IMAGE case for `registerTabPayload`. */
export function imageTabPayload(image: {
  agentId: string
  seq: bigint
  imageIndex: number
  title: string
}): MessageInitShape<typeof TabPayloadSchema> {
  return {
    kind: {
      case: 'image',
      value: {
        agentId: image.agentId,
        seq: image.seq,
        imageIndex: image.imageIndex,
        title: image.title,
      },
    },
  }
}
