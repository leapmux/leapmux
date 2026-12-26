import type { LucideIcon } from 'lucide-solid'
import ChartColumn from 'lucide-solid/icons/chart-column'
import Code from 'lucide-solid/icons/code'
import File from 'lucide-solid/icons/file'
import FileText from 'lucide-solid/icons/file-text'
import GitBranch from 'lucide-solid/icons/git-branch'
import Image from 'lucide-solid/icons/image'
import Layers from 'lucide-solid/icons/layers'
import Table from 'lucide-solid/icons/table'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'

export function artifactKindLabel(kind: ArtifactKind): string {
  switch (kind) {
    case ArtifactKind.MARKDOWN:
      return 'Markdown'
    case ArtifactKind.HTML:
      return 'HTML'
    case ArtifactKind.SVG:
      return 'SVG'
    case ArtifactKind.PDF:
      return 'PDF'
    case ArtifactKind.IMAGE:
      return 'Image'
    case ArtifactKind.MERMAID:
      return 'Mermaid'
    case ArtifactKind.CAROUSEL:
      return 'Carousel'
    case ArtifactKind.TABLE:
      return 'Table'
    case ArtifactKind.CHART:
      return 'Chart'
    case ArtifactKind.CSV:
      return 'CSV'
    case ArtifactKind.TSV:
      return 'TSV'
    case ArtifactKind.BINARY:
      return 'Binary'
    default:
      return 'Artifact'
  }
}

export const ARTIFACT_FILTER_KINDS: readonly ArtifactKind[] = [
  ArtifactKind.MARKDOWN,
  ArtifactKind.HTML,
  ArtifactKind.SVG,
  ArtifactKind.PDF,
  ArtifactKind.IMAGE,
  ArtifactKind.MERMAID,
  ArtifactKind.CHART,
  ArtifactKind.TABLE,
  ArtifactKind.CSV,
  ArtifactKind.TSV,
  ArtifactKind.CAROUSEL,
  ArtifactKind.BINARY,
]

export function artifactKindIcon(kind: ArtifactKind): LucideIcon {
  switch (kind) {
    case ArtifactKind.HTML:
      return Code
    case ArtifactKind.MARKDOWN:
    case ArtifactKind.PDF:
      return FileText
    case ArtifactKind.IMAGE:
    case ArtifactKind.SVG:
      return Image
    case ArtifactKind.CHART:
      return ChartColumn
    case ArtifactKind.MERMAID:
      return GitBranch
    case ArtifactKind.CAROUSEL:
      return Layers
    case ArtifactKind.TABLE:
    case ArtifactKind.CSV:
    case ArtifactKind.TSV:
      return Table
    default:
      return File
  }
}

/** The kinds whose label counts files, such as "6 Images". The other labels identify a format and take no plural. */
const COUNTABLE_KINDS: ReadonlySet<ArtifactKind> = new Set([
  ArtifactKind.IMAGE,
  ArtifactKind.SVG,
  ArtifactKind.PDF,
  ArtifactKind.CHART,
  ArtifactKind.TABLE,
  ArtifactKind.CAROUSEL,
])

/** The count of one kind, such as "6 Images" or "2 Markdown". */
export function artifactKindCountLabel(kind: ArtifactKind, count: number): string {
  const label = artifactKindLabel(kind)
  return `${count} ${count !== 1 && COUNTABLE_KINDS.has(kind)
    ? `${label}s`
    : label}`
}

/** Tell whether the Worker makes a thumbnail for this kind. */
export function hasArtifactThumbnail(kind: ArtifactKind): boolean {
  return kind === ArtifactKind.IMAGE || kind === ArtifactKind.SVG
}
