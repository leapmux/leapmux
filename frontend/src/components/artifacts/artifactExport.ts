import type { ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactReportRow, ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'

export function artifactDownloadName(revision: ArtifactRevision): string {
  return versionedFilename(revision.fileName || revision.title, revision.ordinal, defaultArtifactExtension(revision))
}

export function artifactTableDownloadName(table: ArtifactReportTable, ordinal: bigint): string {
  return versionedFilename(`${table.title || table.id}.csv`, ordinal, '.csv')
}

function versionedFilename(name: string, ordinal: bigint, fallbackExtension: string): string {
  const fileName = name.replace(/[\\/:"<>*?|\p{Cc}\p{Cf}]/gu, '_').replace(/^[. ]+|[. ]+$/gu, '')
  const dot = fileName.lastIndexOf('.')
  const base = dot > 0
    ? fileName.slice(0, dot)
    : fileName || 'artifact'
  const suppliedExtension = dot > 0
    ? fileName.slice(dot)
    : ''
  return `${Array.from(base).slice(0, 180).join('')}-v${ordinal}${suppliedExtension || fallbackExtension}`
}

function defaultArtifactExtension(revision: ArtifactRevision): string {
  switch (revision.kind) {
    case ArtifactKind.REPORT:
    case ArtifactKind.CHART:
      return '.json'
    case ArtifactKind.HTML:
      return '.html'
    case ArtifactKind.CSV:
      return '.csv'
    case ArtifactKind.TSV:
      return '.tsv'
    case ArtifactKind.IMAGE:
      return ({
        'image/png': '.png',
        'image/jpeg': '.jpg',
        'image/gif': '.gif',
        'image/webp': '.webp',
      })[revision.mediaType] ?? '.bin'
    case ArtifactKind.MERMAID:
    case ArtifactKind.CAROUSEL:
    case ArtifactKind.TABLE:
      return '.md'
    default:
      return '.bin'
  }
}

function escapeGfmCell(text: string): string {
  return text
    .replace(/\r\n|\r|\n/gu, ' ↵ ')
    .replace(/[\\|`*_{}[\]<>~!&]/gu, token => `\\${token}`)
}

export function copyGfmTable(table: ArtifactReportTable): string {
  const row = (cells: readonly string[]) => `| ${cells.map(escapeGfmCell).join(' | ')} |`
  return [
    row(table.columns.map(column => column.label)),
    row(table.columns.map(() => '---')),
    ...table.rows.map(item => row(table.columns.map((_, index) => String(item.cells[index]?.value.value ?? '')))),
  ].join('\n')
}

function quoteCsvCell(value: string | boolean | number | undefined): string {
  let text = String(value ?? '')
  if (typeof value === 'string') {
    // A CSV reader can skip leading space before checking for a formula.
    // Escape both the formula prefix and separators, quotes, or newlines in the cell.
    if (/^[\t\r\n]/u.test(value) || /^[=+\-@＝＋－＠]/u.test(value.trimStart()))
      text = `'${value}`
  }
  return `"${text.replaceAll('"', '""')}"`
}

export function exportArtifactTableCsv(table: ArtifactReportTable, rows: readonly ArtifactReportRow[] = table.rows): string {
  return [
    table.columns.map(column => quoteCsvCell(column.label)).join(','),
    ...rows.map(row => table.columns.map((_, index) => quoteCsvCell(row.cells[index]?.value.value)).join(',')),
    '',
  ].join('\r\n')
}
