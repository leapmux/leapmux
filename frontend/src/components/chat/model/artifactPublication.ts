import { MAX_ARTIFACT_SOURCE_BYTES, MAX_ARTIFACT_SUMMARY_CHARS, MAX_ARTIFACT_TITLE_CHARS } from '~/generated/contracts/artifacts'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { isObject } from '~/lib/jsonPick'

const kinds = new Map<string, ArtifactKind>()
for (const [name, kind] of Object.entries(ArtifactKind)) {
  if (typeof kind === 'number' && kind !== ArtifactKind.UNSPECIFIED)
    kinds.set(name.toLowerCase(), kind)
}

export interface ArtifactPublicationRow {
  kind: 'artifactPublication'
  artifactId: string
  revisionId: string
  ordinal: number
  artifactKind: ArtifactKind
  title: string
  summary: string
  inline: boolean
  mediaType: string
  fileName: string
  sourceSize: number
}

export function readArtifactPublication(value: unknown): ArtifactPublicationRow | undefined {
  if (!isObject(value) || !isObject(value.artifactPublication))
    return undefined
  const { artifactId, revisionId, ordinal, kind, title, summary, inline, mediaType, fileName, sourceSize } = value.artifactPublication
  const artifactKind = typeof kind === 'string'
    ? kinds.get(kind)
    : undefined
  if (artifactKind === undefined)
    return undefined
  if (typeof artifactId !== 'string' || !/^[\w-]{1,80}$/.test(artifactId)
    || typeof revisionId !== 'string' || !/^[\w-]{1,80}$/.test(revisionId)
    || typeof ordinal !== 'number' || ordinal < 1 || !Number.isSafeInteger(ordinal)
    || typeof title !== 'string' || title.trim() === '' || Array.from(title).length > MAX_ARTIFACT_TITLE_CHARS
    || typeof summary !== 'string' || Array.from(summary).length > MAX_ARTIFACT_SUMMARY_CHARS
    || typeof inline !== 'boolean' || (inline && (artifactKind === ArtifactKind.BINARY || artifactKind === ArtifactKind.HTML || artifactKind === ArtifactKind.PDF))
    || typeof mediaType !== 'string' || mediaType.length < 1 || mediaType.length > 127
    || typeof fileName !== 'string' || Array.from(fileName).length > 255
    || typeof sourceSize !== 'number' || sourceSize < 1 || sourceSize > MAX_ARTIFACT_SOURCE_BYTES || !Number.isSafeInteger(sourceSize)) {
    return undefined
  }

  return {
    kind: 'artifactPublication',
    artifactId,
    revisionId,
    ordinal,
    artifactKind,
    title,
    summary,
    inline,
    mediaType,
    fileName,
    sourceSize,
  }
}
