import type { ArtifactBody } from './artifactData'
import { create, toBinary, toJsonString } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ArtifactKind, ArtifactRepresentation, ArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactChartShape, ArtifactChartSnapshotSchema, ArtifactReportSchema, ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { renderPlainOrSource } from '~/lib/markdownProcessor'
import { RICH_SLOT_ATTRIBUTE } from '~/lib/markdownSegments'
import { MARKDOWN_SOURCE_FALLBACK_CLASS } from '~/lib/markdownSourceFallback'
import * as markdownWorkerClient from '~/lib/markdownWorkerClient'
import * as mermaidWorkerClient from '~/lib/mermaidWorkerClient'
import { _resetSyntaxStyleClassesForTest, recordSyntaxStyle } from '~/lib/syntaxStyleClass'
import { buildPortableArtifactHtml } from './artifactHtmlExport'
import { filterCellKey } from './artifactReportModel'
import { artifactViewKey, createArtifactViewState } from './artifactViewState'

function makeBody(
  kind: ArtifactKind,
  bytes: Uint8Array,
  overrides: { title?: string, summary?: string, mediaType?: string, representation?: ArtifactRepresentation } = {},
): ArtifactBody {
  const ownedBytes = new Uint8Array(bytes)
  return {
    revision: create(ArtifactRevisionSchema, {
      ref: { artifactId: 'a1', revisionId: 'r1' },
      ordinal: 2n,
      kind,
      title: overrides.title ?? 'Export test',
      summary: overrides.summary ?? '',
      mediaType: overrides.mediaType ?? 'text/plain',
      sourceSize: BigInt(ownedBytes.byteLength),
      createdAt: '2026-01-01T00:00:00Z',
    }),
    origin: undefined,
    bytes: ownedBytes,
    representation: overrides.representation ?? ArtifactRepresentation.SOURCE,
  }
}

afterEach(() => {
  vi.restoreAllMocks()
  _resetSyntaxStyleClassesForTest()
})

describe('buildPortableArtifactHtml', () => {
  it('emits zero-script CSP, dual-theme/print CSS, syntax rules, escapes metadata/cells, guards </style, and preserves $ tokens in nested slots', async () => {
    const tokenClass = recordSyntaxStyle('--hls-light:#24292E;--hls-dark:#E1E4E8;content:"</style>"')!
    vi.spyOn(markdownWorkerClient, 'renderMarkdownInWorker').mockResolvedValue({
      document: {
        kind: 'rich',
        segments: [
          {
            kind: 'html',
            html: `<p><span class="${tokenClass}">const</span></p><div ${RICH_SLOT_ATTRIBUTE}="s1"></div>`,
            nestedSlots: {
              s1: {
                kind: 'table',
                sourceHtml: '<table><tbody><tr><td>$1 $&amp; $$ price</td></tr></tbody></table>',
                artifact: {
                  kind: 'table',
                  startByte: 0,
                  endByte: 10,
                  source: '| a |\n| - |\n| 1 |',
                },
              },
            },
          },
        ],
      },
      retryable: false,
      styles: {},
    })
    const md = '# Heading\n\n```ts\nconst x = 1\n```\n'
    const body = makeBody(ArtifactKind.MARKDOWN, new TextEncoder().encode(md), {
      title: '<script>alert(1)</script> & </style>',
      summary: '<b>Unsafe</b> summary',
    })

    const html = await buildPortableArtifactHtml({ body })
    expect(html).toContain(`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src 'none'; script-src 'none';">`)
    expect(html).toContain('@media (prefers-color-scheme: dark)')
    expect(html).toContain('@media print')
    expect(html).toContain('--pele-surface-alt:')
    expect(html).toContain('--pele-font:')
    expect(html).toContain('--pele-font-mono:')
    expect(html).toContain('--pele-radius:')
    expect(html).toContain('color-scheme: light;')
    const printBlock = html.slice(html.indexOf('@media print'))
    expect(printBlock).toContain('color: var(--hls-light);')
    expect(html).not.toContain('<script>alert(1)</script>')
    expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;')
    expect(html).toContain('&lt;b&gt;Unsafe&lt;/b&gt; summary')
    expect(html).toContain(`.${tokenClass}{`)
    expect(html).toContain('<\\/style>')
    // Nested slot literal `$1 $& $$` must not be corrupted by String.prototype.replace.
    expect(html).toContain('$1 $&amp; $$ price')
    expect(html).toContain('--pele-bg:')
    expect(html).toContain('--chart-series-1:')
    // Only the closing </style> of our stylesheet itself may exist.
    expect(html.match(/<\/style>/giu)).toHaveLength(1)
  })

  it('exports the escaped source when no Markdown worker can render, without parsing on the main thread', async () => {
    vi.spyOn(markdownWorkerClient, 'renderMarkdownInWorker').mockResolvedValue(null)
    const md = '# Heading\n\n**bold** <script>alert(1)</script>\n'
    const html = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.MARKDOWN, new TextEncoder().encode(md)),
    })
    expect(html).toContain(`class="${MARKDOWN_SOURCE_FALLBACK_CLASS}"`)
    expect(html).toContain('**bold** &#x3C;script>alert(1)&#x3C;/script>')
    expect(html).toContain('# Heading')
    expect(html).not.toMatch(/<h1[^>]*>Heading<\/h1>/)
    expect(html).not.toContain('<strong>')
    expect(html).not.toContain('<script>alert(1)</script>')
  })

  it('preserves Mermaid semantic CSS custom properties instead of flattening to one theme', async () => {
    const svgWithVars = '<svg viewBox="0 0 120 60" style="--_bg:var(--pele-bg);--_fg:var(--pele-fg)"><rect fill="var(--pele-surface)" stroke="var(--pele-border)"/></svg>'
    vi.spyOn(mermaidWorkerClient, 'renderMermaidInWorker').mockResolvedValue({
      ok: true,
      svg: svgWithVars,
      width: 120,
      height: 60,
      diagramType: 'flowchart',
    })

    const body = makeBody(ArtifactKind.MERMAID, new TextEncoder().encode('graph LR\n  A --> B\n'), { title: 'Flow' })
    const html = await buildPortableArtifactHtml({ body })
    expect(html).toContain('var(--pele-bg)')
    expect(html).toContain('var(--pele-fg)')
    expect(html).toContain('var(--pele-border)')
  })

  it('exports REPORT with active filters, sorts, chart SVG, graph SVG, timeline, and sources', async () => {
    const reportJson = JSON.stringify({
      version: 1,
      title: 'CI Queue',
      summary: 'Wait report',
      tables: [
        {
          id: 'jobs',
          title: 'Jobs',
          columns: [
            { id: 'job', label: 'Job' },
            { id: 'branch', label: 'Branch' },
            { id: 'wait', label: 'Wait' },
          ],
          rows: [
            {
              id: 'r1',
              cells: [
                { text: 'Lint' },
                { text: 'main' },
                { number: 1 },
              ],
            },
            {
              id: 'r2',
              cells: [
                { text: 'Tests <unit> & e2e' },
                { text: 'feature' },
                { number: 5 },
              ],
            },
            {
              id: 'r3',
              cells: [
                { text: 'Build' },
                { text: 'feature' },
                { number: 2 },
              ],
            },
          ],
        },
      ],
      filters: [
        {
          id: 'branch',
          label: 'Branch',
          tableId: 'jobs',
          columnId: 'branch',
        },
      ],
      blocks: [
        {
          id: 'm1',
          title: 'Summary',
          metric: { label: 'Jobs', value: '2', detail: 'total' },
        },
        { id: 't1', title: 'Table', tableId: 'jobs' },
        {
          id: 'c1',
          title: 'Wait chart',
          chart: {
            table: {
              tableId: 'jobs',
              labelColumnId: 'job',
              seriesColumnIds: ['wait'],
              shape: 'ARTIFACT_CHART_SHAPE_BAR',
            },
          },
        },
        {
          id: 'g1',
          title: 'Flow graph',
          graph: {
            nodes: [
              { id: 'q', label: 'Queue' },
              { id: 'r', label: 'Runner' },
            ],
            edges: [
              {
                id: 'e1',
                from: 'q',
                to: 'r',
                label: 'Assign',
              },
            ],
            steps: [
              {
                id: 's1',
                label: 'Start',
                description: 'Begins work',
                nodeIds: ['q'],
                edgeIds: ['e1'],
              },
            ],
          },
        },
      ],
      sources: [
        { label: 'CI log', detail: 'run #42' },
      ],
    })
    const view = createArtifactViewState()
    view.setState('filters', artifactViewKey('branch'), filterCellKey('feature'))
    view.setState('sorts', artifactViewKey('jobs'), { column: 2, direction: 'ascending' })

    const body = makeBody(ArtifactKind.REPORT, new TextEncoder().encode(reportJson), { title: 'CI Queue' })
    const html = await buildPortableArtifactHtml({ body, view })

    expect(html).toContain('Branch: feature')
    expect(html).toContain('<td>Tests &lt;unit&gt; &amp; e2e</td>')
    expect(html).toContain('<td>Build</td>')
    expect(html.indexOf('<td>Build</td>')).toBeLessThan(html.indexOf('<td>Tests &lt;unit&gt; &amp; e2e</td>'))
    expect(html).not.toContain('<td>Lint</td>')
    expect(html).toContain('class="export-chart-svg"')
    expect(html).toContain('class="export-graph-svg"')
    expect(html).toContain('Diagram description')
    expect(html).toContain('Begins work')
    expect(html).toContain('<summary>Sources</summary>')
    expect(html).toContain('run #42')
  })

  it('exports CAROUSEL, TABLE, CHART, CSV, TSV, IMAGE, and SVG (SVG via base64 img, never inline)', async () => {
    vi.spyOn(markdownWorkerClient, 'renderMarkdownInWorker').mockImplementation(async (markdown, _themes, _cacheKey, options) => ({
      document: renderPlainOrSource(markdown, options).document,
      retryable: false,
      styles: {},
    }))
    const carouselHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CAROUSEL, new TextEncoder().encode('Slide one\n<!-- slide -->\nSlide two'), { title: 'Deck' }),
    })
    expect(carouselHtml).toContain('Slide 1 of 2')
    expect(carouselHtml).toContain('Slide 2 of 2')

    const tableHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.TABLE, new TextEncoder().encode('| A | B |\n|---|---|\n| 1 | 2 |\n'), { title: 'Tbl' }),
    })
    expect(tableHtml).toContain('<table>')

    const chartJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Split',
      shape: ArtifactChartShape.PIE,
      labels: ['Alpha', 'Beta'],
      series: [
        {
          label: 'Share',
          data: {
            case: 'values',
            value: {
              values: [30, 70],
            },
          },
        },
      ],
    }))
    const chartHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(chartJson), { title: 'Split' }),
    })
    expect(chartHtml).toContain('class="export-chart-svg"')
    expect(chartHtml).toContain('<summary>Chart data</summary>')

    // CSV from SOURCE representation (invoked from Source tab).
    const csvSourceHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CSV, new TextEncoder().encode('name,score\nAlice,9\nBob,3\n'), { title: 'Scores' }),
    })
    expect(csvSourceHtml).toContain('<td>Alice</td>')
    expect(csvSourceHtml).toContain('<td>9</td>')

    // TSV from DELIMITED_TABLE representation with active sort.
    const protoTable = create(ArtifactReportTableSchema, {
      id: 'data',
      title: 'Data',
      columns: [
        { id: 'c1', label: 'Name' },
        { id: 'c2', label: 'Val' },
      ],
      rows: [
        {
          id: 'row-1',
          cells: [
            {
              value: { case: 'text', value: 'A' },
            },
            {
              value: { case: 'number', value: 1 },
            },
          ],
        },
        {
          id: 'row-2',
          cells: [
            {
              value: { case: 'text', value: 'B' },
            },
            {
              value: { case: 'number', value: 9 },
            },
          ],
        },
      ],
    })
    const tsvView = createArtifactViewState()
    tsvView.setState('sorts', artifactViewKey('data'), { column: 1, direction: 'descending' })
    const tsvHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.TSV, toBinary(ArtifactReportTableSchema, protoTable), {
        title: 'TSV',
        representation: ArtifactRepresentation.DELIMITED_TABLE,
      }),
      view: tsvView,
    })
    expect(tsvHtml.indexOf('<td>B</td>')).toBeLessThan(tsvHtml.indexOf('<td>A</td>'))

    const imgHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.IMAGE, Uint8Array.of(137, 80, 78, 71), { title: 'Shot', mediaType: 'image/png' }),
    })
    expect(imgHtml).toContain('src="data:image/png;base64,')

    const svgBytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><script>evil()</script></svg>')
    const svgHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.SVG, svgBytes, { title: 'Diagram', mediaType: 'image/svg+xml' }),
    })
    expect(svgHtml).toContain('src="data:image/svg+xml;base64,')
    expect(svgHtml).not.toContain('<svg xmlns="http://www.w3.org/2000/svg">')
    expect(svgHtml).not.toContain('evil()')
  })

  it('renders truncation and angular-axis notices with legend for exported charts', async () => {
    const truncatedJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Large Series',
      shape: ArtifactChartShape.BAR,
      labels: ['A'],
      truncated: true,
      series: [
        {
          id: 's1',
          label: 'S1',
          data: {
            case: 'values',
            value: {
              values: [1],
            },
          },
        },
      ],
    }))
    const truncatedHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(truncatedJson), { title: 'Large Series' }),
    })
    expect(truncatedHtml).toContain('This chart carries more than the row draws.')

    const radarJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Profile',
      shape: ArtifactChartShape.RADAR,
      labels: ['Speed', 'Power'],
      series: [
        {
          id: 's1',
          label: 'Model A',
          data: {
            case: 'values',
            value: {
              values: [8, 6],
            },
          },
        },
        {
          id: 's2',
          label: 'Model B',
          data: {
            case: 'values',
            value: {
              values: [7, 9],
            },
          },
        },
      ],
    }))
    const radarHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(radarJson), { title: 'Profile' }),
    })
    expect(radarHtml).toContain('A radar chart draws on angular axes, which this build does not plot. Its values:')
    expect(radarHtml).toContain('class="export-chart-legend"')
    expect(radarHtml).toContain('Model A')
    expect(radarHtml).toContain('<td>8</td>')
  })

  it('rejects unsupported kinds (BINARY, PDF, HTML)', async () => {
    for (const kind of [ArtifactKind.BINARY, ArtifactKind.PDF, ArtifactKind.HTML]) {
      await expect(buildPortableArtifactHtml({
        body: makeBody(kind, Uint8Array.of(1, 2, 3)),
      })).rejects.toThrow(/does not support portable HTML export/u)
    }
  })

  it('embeds validated ArtifactReportImage blocks as base64 data URIs with escaped captions', async () => {
    const pngBytes = new Uint8Array(24)
    pngBytes.set([
      0x89,
      0x50,
      0x4E,
      0x47,
      0x0D,
      0x0A,
      0x1A,
      0x0A,
    ], 0)
    const pngView = new DataView(pngBytes.buffer)
    pngView.setUint32(8, 13)
    pngBytes.set([0x49, 0x48, 0x44, 0x52], 12)
    pngView.setUint32(16, 100)
    pngView.setUint32(20, 60)

    const reportJson = toJsonString(ArtifactReportSchema, create(ArtifactReportSchema, {
      version: 1,
      title: 'Visual QA',
      blocks: [
        {
          id: 'shot',
          title: 'Screenshot',
          body: {
            case: 'image',
            value: {
              data: pngBytes,
              alt: 'Login "screen"',
              caption: 'Captured <script>x</script>',
            },
          },
        },
      ],
    }))
    const html = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.REPORT, new TextEncoder().encode(reportJson), { title: 'Visual QA' }),
    })
    expect(html).toContain('src="data:image/png;base64,')
    expect(html).toContain('alt="Login &quot;screen&quot;"')
    expect(html).toContain('<figcaption>Captured &lt;script&gt;x&lt;/script&gt;</figcaption>')
    expect(html).not.toContain('<script>x</script>')
  })
})
