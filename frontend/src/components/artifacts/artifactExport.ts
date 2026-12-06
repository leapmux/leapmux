import type { ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactReportRow, ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'

// Leave room in a 255-byte path component for the desktop save's temporary suffix.
const maxDownloadNameBytes = 240
const filenameEncoder = new TextEncoder()

export function artifactDownloadName(revision: ArtifactRevision): string {
  const fallbackExtension = defaultArtifactExtension(revision)
  const fileName = sanitizeFilename(revision.fileName)
  if (!fileName)
    return versionedFilename(sanitizeFilename(revision.title), revision.ordinal, fallbackExtension)

  const dot = fileName.lastIndexOf('.')
  if (dot < 0)
    return versionedFilename(fileName, revision.ordinal, fallbackExtension)

  const base = fileName.slice(0, dot)
  const extension = revision.kind === ArtifactKind.CSV || revision.kind === ArtifactKind.TSV
    ? fallbackExtension
    : fileName.slice(dot)
  return versionedFilename(base, revision.ordinal, extension, fallbackExtension)
}

export function artifactTableDownloadName(table: ArtifactReportTable, ordinal: bigint): string {
  return versionedFilename(sanitizeFilename(table.title || table.id), ordinal, '.csv')
}

export function artifactHtmlExportName(revision: ArtifactRevision): string {
  const fileName = sanitizeFilename(revision.fileName)
  const dot = fileName.lastIndexOf('.')
  const stem = fileName
    ? (dot > 0
        ? fileName.slice(0, dot)
        : fileName)
    : sanitizeFilename(revision.title)
  return versionedFilename(stem, revision.ordinal, '.html')
}

export function canExportArtifactHtml(kind: ArtifactKind | undefined): boolean {
  switch (kind) {
    case ArtifactKind.REPORT:
    case ArtifactKind.MARKDOWN:
    case ArtifactKind.MERMAID:
    case ArtifactKind.CAROUSEL:
    case ArtifactKind.TABLE:
    case ArtifactKind.CHART:
    case ArtifactKind.CSV:
    case ArtifactKind.TSV:
    case ArtifactKind.IMAGE:
    case ArtifactKind.SVG:
      return true
    default:
      return false
  }
}

function sanitizeFilename(name: string): string {
  return name.replace(/[\\/:"<>*?|\p{Cc}\p{Cf}]/gu, '_').replace(/^[. ]+|[. ]+$/gu, '')
}

function versionedFilename(base: string, ordinal: bigint, extension: string, fallbackExtension = extension): string {
  const version = `-v${ordinal}`
  const extensionBytes = filenameEncoder.encode(extension).length
  // Reserve enough space for the first character of any UTF-8 basename.
  const suffix = version + (version.length + extensionBytes + 4 <= maxDownloadNameBytes
    ? extension
    : fallbackExtension)
  const windowsDeviceName = /^(?:con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³]) *(?:\.|$)/iu
  const stem = windowsDeviceName.test(base)
    ? `_${base}`
    : base || 'artifact'
  const space = maxDownloadNameBytes - filenameEncoder.encode(suffix).length
  const { read } = filenameEncoder.encodeInto(stem, new Uint8Array(space))
  return stem.slice(0, read) + suffix
}

function defaultArtifactExtension(revision: ArtifactRevision): string {
  switch (revision.kind) {
    case ArtifactKind.REPORT:
    case ArtifactKind.CHART:
      return '.json'
    case ArtifactKind.HTML:
      return '.html'
    case ArtifactKind.SVG:
      return '.svg'
    case ArtifactKind.PDF:
      return '.pdf'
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
    case ArtifactKind.MARKDOWN:
      return '.md'
    default:
      return '.bin'
  }
}

function escapeGfmCell(text: string): string {
  return text
    .replace(/\r\n|\r|\n/gu, ' ↵ ')
    .replace(/[\\|`*_{}[\]<>~!&]/gu, token => `\\${token}`)
    // GFM can turn decoded text into links even after a character escape.
    .replace(/(?:https?:\/\/|www\.|@)+/giu, token => `\`${token}\``)
    // GFM trims raw edge whitespace before it decodes character references.
    // A literal vertical tab survives parsing, but its character reference becomes U+FFFD.
    .replace(/^\s+|\s+$/gu, edge => Array.from(edge, character => character === '\v'
      ? character
      : `&#${character.codePointAt(0)};`).join(''))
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
