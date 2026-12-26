import type { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import {
  MAX_ARTIFACT_GROUP_ITEMS,
  MAX_ARTIFACT_GROUP_PATH_CHARS,
  MAX_ARTIFACT_GROUP_PREVIEW_ITEMS,
  MAX_ARTIFACT_GROUP_SUBGROUPS,
  MAX_ARTIFACT_GROUP_THUMBNAIL_STRIP,
  MAX_ARTIFACT_GROUP_TOTAL_BYTES,
  MAX_ARTIFACT_SUMMARY_CHARS,
  MAX_ARTIFACT_TITLE_CHARS,
} from '~/generated/contracts/artifacts'
import { isObject } from '~/lib/jsonPick'
import { artifactKindFromToken, isArtifactIdentifier, isCappedString } from './artifactPublication'

/** One artifact of the card, with the exact version that the card shows. */
export interface ArtifactGroupPublicationLeaf {
  isGroup: false
  relativePath: string
  title: string
  artifactKind: ArtifactKind
  artifactId: string
  revisionId: string
  ordinal: number
}

/** One subgroup of the card. */
export interface ArtifactGroupPublicationSubgroup {
  isGroup: true
  relativePath: string
  title: string
  groupId: string
  itemCount: number
}

export type ArtifactGroupPublicationItem = ArtifactGroupPublicationLeaf | ArtifactGroupPublicationSubgroup

export interface ArtifactGroupPublicationRow {
  kind: 'artifactGroupPublication'
  groupId: string
  title: string
  summary: string
  itemCount: number
  subgroupCount: number
  totalSize: number
  kindCounts: { kind: ArtifactKind, count: number }[]
  /** The first direct children of the group. */
  previewItems: ArtifactGroupPublicationItem[]
  /** True when the group has more direct children than `previewItems` holds. */
  previewTruncated?: boolean | undefined
  /** The first images and SVGs of the whole tree. */
  mediaPreviews: ArtifactGroupPublicationLeaf[]
}

function isCount(value: unknown, maximum: number): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 && value <= maximum
}

function readItem(value: unknown): ArtifactGroupPublicationItem | undefined {
  if (!isObject(value))
    return undefined
  const { relativePath, title, isGroup } = value
  if (!isCappedString(relativePath, MAX_ARTIFACT_GROUP_PATH_CHARS) || relativePath.split('/').some(segment => segment === '')
    || !isCappedString(title, MAX_ARTIFACT_TITLE_CHARS) || typeof isGroup !== 'boolean') {
    return undefined
  }
  if (isGroup) {
    const { groupId, itemCount = 0 } = value
    return isArtifactIdentifier(groupId) && isCount(itemCount, MAX_ARTIFACT_GROUP_ITEMS)
      ? { isGroup, relativePath, title, groupId, itemCount }
      : undefined
  }
  const { artifactId, revisionId, ordinal } = value
  const artifactKind = artifactKindFromToken(value.kind)
  return artifactKind !== undefined && isArtifactIdentifier(artifactId) && isArtifactIdentifier(revisionId)
    && isCount(ordinal, Number.MAX_SAFE_INTEGER) && ordinal > 0
    ? { isGroup, relativePath, title, artifactKind, artifactId, revisionId, ordinal }
    : undefined
}

function readKindCount(value: unknown): { kind: ArtifactKind, count: number } | undefined {
  if (!isObject(value))
    return undefined
  const kind = artifactKindFromToken(value.kind)
  return kind !== undefined && isCount(value.count, MAX_ARTIFACT_GROUP_ITEMS)
    ? { kind, count: value.count }
    : undefined
}

/** Read every entry of a list. One invalid entry makes the whole list invalid. */
function readList<T>(value: unknown, maximum: number, read: (entry: unknown) => T | undefined): T[] | undefined {
  if (!Array.isArray(value) || value.length > maximum)
    return undefined
  const entries: T[] = []
  for (const entry of value) {
    const parsed = read(entry)
    if (parsed === undefined)
      return undefined
    entries.push(parsed)
  }
  return entries
}

export function readArtifactGroupPublication(value: unknown): ArtifactGroupPublicationRow | undefined {
  if (!isObject(value) || !isObject(value.artifactGroupPublication))
    return undefined
  const { groupId, title, summary, itemCount, subgroupCount, totalSize, previewTruncated, ...lists } = value.artifactGroupPublication
  if (!isArtifactIdentifier(groupId)
    || !isCappedString(title, MAX_ARTIFACT_TITLE_CHARS) || title.trim() === ''
    || !isCappedString(summary, MAX_ARTIFACT_SUMMARY_CHARS)
    || !isCount(itemCount, MAX_ARTIFACT_GROUP_ITEMS)
    || !isCount(subgroupCount, MAX_ARTIFACT_GROUP_SUBGROUPS)
    || !isCount(totalSize, MAX_ARTIFACT_GROUP_TOTAL_BYTES)
    || (previewTruncated !== undefined && typeof previewTruncated !== 'boolean')) {
    return undefined
  }
  const kindCounts = readList(lists.kindCounts, MAX_ARTIFACT_GROUP_ITEMS, readKindCount)
  const previewItems = readList(lists.previewItems, MAX_ARTIFACT_GROUP_PREVIEW_ITEMS, readItem)
  const mediaPreviews = readList(lists.mediaPreviews, MAX_ARTIFACT_GROUP_THUMBNAIL_STRIP, (entry) => {
    const item = readItem(entry)
    return item?.isGroup === false
      ? item
      : undefined
  })
  if (kindCounts === undefined || previewItems === undefined || mediaPreviews === undefined)
    return undefined
  return {
    kind: 'artifactGroupPublication',
    groupId,
    title,
    summary,
    itemCount,
    subgroupCount,
    totalSize,
    kindCounts,
    previewItems,
    ...(previewTruncated
      ? { previewTruncated: true }
      : {}),
    mediaPreviews,
  }
}
