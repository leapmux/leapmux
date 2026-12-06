import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ArtifactKind, ArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactReportCellSchema, ArtifactReportColumnSchema, ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { renderPlainOrSource } from '~/lib/markdownProcessor'
import { collectRenderedMarkdownHtml } from '~/lib/markdownSegments'
import {
  artifactDownloadName,
  artifactHtmlExportName,
  artifactTableDownloadName,
  canExportArtifactHtml,
  copyGfmTable,
  exportArtifactTableCsv,
} from './artifactExport'

describe('copyGfmTable', () => {
  it('keeps addresses as literal cell text without creating GFM links', () => {
    const cells = ['https://example.com/path', 'www.example.com \\| label', ' status@example.com ']
    const table = create(ArtifactReportTableSchema, {
      columns: cells.map(label => create(ArtifactReportColumnSchema, { label })),
      rows: [
        {
          cells: cells.map(value => create(ArtifactReportCellSchema, {
            value: { case: 'text', value },
          })),
        },
      ],
    })
    const html = collectRenderedMarkdownHtml(renderPlainOrSource(copyGfmTable(table)).document).join('')
    const host = document.createElement('div')
    host.innerHTML = html
    expect(Array.from(host.querySelectorAll('td'), cell => cell.textContent)).toEqual(cells)
    expect(host.querySelector('a')).toBeNull()
  })

  it('keeps literal text in the correct cells when the Markdown is read back', () => {
    const table = create(ArtifactReportTableSchema, {
      columns: [
        { label: 'A | B' },
        { label: '' },
      ],
      rows: [
        {
          cells: [
            {
              value: { case: 'text', value: '0003 \\ | **literal**\nsecond line' },
            },
            {
              value: { case: 'text', value: '=1+2 <script>' },
            },
          ],
        },
      ],
    })
    const markdown = copyGfmTable(table)
    const html = collectRenderedMarkdownHtml(renderPlainOrSource(markdown).document).join('')
    const host = document.createElement('div')
    host.innerHTML = html
    expect(Array.from(host.querySelectorAll('th')).map(cell => cell.textContent)).toEqual(['A | B', ''])
    expect(Array.from(host.querySelectorAll('td')).map(cell => cell.textContent)).toEqual([
      '0003 \\ | **literal** ↵ second line',
      '=1+2 <script>',
    ])
    expect(host.querySelector('script')).toBeNull()
  })
  it('round-trips significant spaces and tabs at either edge of a cell', () => {
    const text = [
      '  timing ',
      '\tmeasurement\t',
      '   ',
      '\u00A0notes ',
      '\u000B',
      ' \u000Btiming\t',
      '\tmeasurement\u000B ',
      '',
    ]
    const table = create(ArtifactReportTableSchema, {
      columns: text.map(label => create(ArtifactReportColumnSchema, { label })),
      rows: [
        {
          cells: text.map(value => create(ArtifactReportCellSchema, {
            value: { case: 'text', value },
          })),
        },
      ],
    })
    const host = document.createElement('div')
    host.innerHTML = collectRenderedMarkdownHtml(renderPlainOrSource(copyGfmTable(table)).document).join('')
    expect(Array.from(host.querySelectorAll('th'), cell => cell.textContent)).toEqual(text)
    expect(Array.from(host.querySelectorAll('td'), cell => cell.textContent)).toEqual(text)
  })
})

describe('artifactDownloadName', () => {
  it('adds the revision before the extension and replaces path separators', () => {
    const revision = create(ArtifactRevisionSchema, {
      kind: ArtifactKind.TSV,
      fileName: '../timings.tsv',
      ordinal: 12n,
    })
    expect(artifactDownloadName(revision)).toBe('_timings-v12.tsv')
  })
  it.each([
    [ArtifactKind.CSV, 'quarterly.results-v2.csv'],
    [ArtifactKind.TSV, 'quarterly.results-v2.tsv'],
  ])('uses the delimited format suffix for a dotted title', (kind, filename) => {
    const revision = create(ArtifactRevisionSchema, { kind, title: 'quarterly.results', ordinal: 2n })
    expect(artifactDownloadName(revision)).toBe(filename)
  })

  it('replaces an explicit filename extension that differs from its delimited format', () => {
    const revision = create(ArtifactRevisionSchema, { kind: ArtifactKind.TSV, fileName: 'measurements.csv', ordinal: 3n })
    expect(artifactDownloadName(revision)).toBe('measurements-v3.tsv')
  })

  it('preserves a usable explicit extension for an opaque binary', () => {
    const revision = create(ArtifactRevisionSchema, { kind: ArtifactKind.BINARY, fileName: 'recording.flac', ordinal: 4n })
    expect(artifactDownloadName(revision)).toBe('recording-v4.flac')
  })

  it('uses .md for a markdown document revision with or without a filename', () => {
    const fromFile = create(ArtifactRevisionSchema, { kind: ArtifactKind.MARKDOWN, fileName: 'docs/plan.md', ordinal: 2n })
    expect(artifactDownloadName(fromFile)).toBe('docs_plan-v2.md')

    const fromTitle = create(ArtifactRevisionSchema, { kind: ArtifactKind.MARKDOWN, title: 'Implementation plan', ordinal: 1n })
    expect(artifactDownloadName(fromTitle)).toBe('Implementation plan-v1.md')
  })

  it('uses .svg and .pdf fallback extensions for SVG and PDF revisions', () => {
    const svg = create(ArtifactRevisionSchema, { kind: ArtifactKind.SVG, title: 'Architecture', ordinal: 2n })
    expect(artifactDownloadName(svg)).toBe('Architecture-v2.svg')

    const pdf = create(ArtifactRevisionSchema, { kind: ArtifactKind.PDF, title: 'Spec', ordinal: 1n })
    expect(artifactDownloadName(pdf)).toBe('Spec-v1.pdf')
  })

  it('derives versioned .html filenames and checks exportable kinds', () => {
    const rev = create(ArtifactRevisionSchema, {
      kind: ArtifactKind.MARKDOWN,
      fileName: 'docs/plan.md',
      title: 'Plan',
      ordinal: 3n,
    })
    expect(artifactHtmlExportName(rev)).toBe('docs_plan-v3.html')

    const fromTitle = create(ArtifactRevisionSchema, { kind: ArtifactKind.REPORT, title: 'CI Queue', ordinal: 2n })
    expect(artifactHtmlExportName(fromTitle)).toBe('CI Queue-v2.html')

    for (const kind of [
      ArtifactKind.REPORT,
      ArtifactKind.MARKDOWN,
      ArtifactKind.MERMAID,
      ArtifactKind.CAROUSEL,
      ArtifactKind.TABLE,
      ArtifactKind.CHART,
      ArtifactKind.CSV,
      ArtifactKind.TSV,
      ArtifactKind.IMAGE,
      ArtifactKind.SVG,
    ]) {
      expect(canExportArtifactHtml(kind)).toBe(true)
    }
    for (const kind of [
      ArtifactKind.BINARY,
      ArtifactKind.PDF,
      ArtifactKind.HTML,
      ArtifactKind.UNSPECIFIED,
      undefined,
    ]) {
      expect(canExportArtifactHtml(kind)).toBe(false)
    }
  })

  it('fits multibyte names and the native temporary suffix in one path component', () => {
    const label = '😀測定'.repeat(42)
    const ordinal = 18446744073709551615n
    const revision = create(ArtifactRevisionSchema, { kind: ArtifactKind.CSV, title: label, ordinal })
    const table = create(ArtifactReportTableSchema, { title: label })
    for (const name of [
      artifactDownloadName(revision),
      artifactTableDownloadName(table, ordinal),
    ]) {
      expect(name).toMatch(/-v18446744073709551615\.csv$/u)
      expect(name).not.toContain('\uFFFD')
      expect(new TextEncoder().encode(`${name}.leapmux.tmp`).length).toBeLessThanOrEqual(255)
      expect(label.startsWith(name.split('-v')[0]!)).toBe(true)
    }
  })
})

describe('exportArtifactTableCsv', () => {
  it('preserves numeric values and escapes formula-like text and CSV separators', () => {
    const table = create(ArtifactReportTableSchema, {
      columns: [
        { label: '＝column' },
        { label: 'Value' },
        { label: 'Note' },
      ],
      rows: [
        {
          cells: [
            {
              value: { case: 'text', value: '  =1 + 2' },
            },
            {
              value: { case: 'number', value: -12 },
            },
            {
              value: { case: 'text', value: 'line, with "quotes"\nand another line' },
            },
          ],
        },
      ],
    })
    expect(exportArtifactTableCsv(table)).toBe(`"'＝column","Value","Note"\r\n"'  =1 + 2","-12","line, with ""quotes""\nand another line"\r\n`)
  })
})
