import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ArtifactKind, ArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { renderPlainOrSource } from '~/lib/markdownProcessor'
import { collectRenderedMarkdownHtml } from '~/lib/markdownSegments'
import { artifactDownloadName, copyGfmTable, exportArtifactTableCsv } from './artifactExport'

describe('copyGfmTable', () => {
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
