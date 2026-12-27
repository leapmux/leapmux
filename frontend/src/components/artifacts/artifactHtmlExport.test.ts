import type { ArtifactBody } from './artifactData'
import { create, toBinary, toJsonString } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  ArtifactChartShape,
  ArtifactChartSnapshotSchema,
  ArtifactKind,
  ArtifactRepresentation,
  ArtifactRevisionSchema,
  ArtifactTableDataSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { renderPlainOrSource } from '~/lib/markdownProcessor'
import { RICH_SLOT_ATTRIBUTE } from '~/lib/markdownSegments'
import { MARKDOWN_SOURCE_FALLBACK_CLASS } from '~/lib/markdownSourceFallback'
import * as markdownWorkerClient from '~/lib/markdownWorkerClient'
import * as mermaidWorkerClient from '~/lib/mermaidWorkerClient'
import { _resetSyntaxStyleClassesForTest, recordSyntaxStyle } from '~/lib/syntaxStyleClass'
import { buildPortableArtifactHtml } from './artifactHtmlExport'
import { createArtifactViewState } from './artifactViewState'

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
    expect(html).toContain('[align="center"] { text-align: center; }')
    expect(html).toContain('kbd {')
    expect(html).toContain('sub, sup {')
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
    expect(chartHtml).toContain('class="ts-chart export-chart-svg"')
    expect(chartHtml).toContain('<summary>Chart data</summary>')
    expect(chartHtml).toContain('details > summary')

    // CSV from SOURCE representation (invoked from Source tab).
    const csvSourceHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CSV, new TextEncoder().encode('name,score\nAlice,9\nBob,3\n'), { title: 'Scores' }),
    })
    expect(csvSourceHtml).toContain('<td>Alice</td>')
    expect(csvSourceHtml).toContain('<td>9</td>')

    // TSV from DELIMITED_TABLE representation with active sort.
    const protoTable = create(ArtifactTableDataSchema, {
      title: 'Data',
      columns: ['Name', 'Val'],
      rows: [
        {
          id: 'row-1',
          cells: ['A', '1'],
        },
        {
          id: 'row-2',
          cells: ['B', '9'],
        },
      ],
    })
    const tsvView = createArtifactViewState()
    tsvView.setState('tableSort', { column: 1, direction: 'descending' })
    const tsvHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.TSV, toBinary(ArtifactTableDataSchema, protoTable), {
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
    expect(imgHtml).toContain('.export-figure img, .export-section img')

    const svgBytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><script>evil()</script></svg>')
    const svgHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.SVG, svgBytes, { title: 'Diagram', mediaType: 'image/svg+xml' }),
    })
    expect(svgHtml).toContain('src="data:image/svg+xml;base64,')
    expect(svgHtml).not.toContain('<svg xmlns="http://www.w3.org/2000/svg">')
    expect(svgHtml).not.toContain('evil()')
  })

  it('exports truncation notices, native radar and polarArea SVGs, fallback slice legends, empty or failed chart handling, and abort cancellation', async () => {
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
    expect(radarHtml).toContain('<svg class="ts-chart export-chart-svg"')
    expect(radarHtml).toContain('var(--chart-series-1)')
    expect(radarHtml).not.toContain('<script')
    expect(radarHtml).not.toContain('angular axes')
    expect(radarHtml).toContain('class="export-chart-legend"')
    expect(radarHtml).toContain('Model A')
    expect(radarHtml).toContain('<summary>Chart data</summary>')
    expect(radarHtml).toContain('<td>8</td>')

    const polarJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Regions',
      shape: ArtifactChartShape.POLAR_AREA,
      labels: ['North', 'South'],
      series: [
        {
          id: 's1',
          label: 'Share',
          data: {
            case: 'values',
            value: { values: [12, 24] },
          },
        },
      ],
    }))
    const polarHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(polarJson), { title: 'Regions' }),
    })
    expect(polarHtml).toContain('.export-diagram svg.export-chart-svg {')
    expect(polarHtml).toContain('<svg class="ts-chart export-chart-svg"')
    expect(polarHtml).toContain('tabindex="-1"')
    expect(polarHtml).toContain('var(--chart-series-1)')
    expect(polarHtml).not.toContain('<script')
    expect(polarHtml).toContain('class="export-chart-legend"')
    expect(polarHtml).toContain('North')
    expect(polarHtml).toContain('<summary>Chart data</summary>')

    // Empty labels still emit fallback #1 / #2 legend entries for slice charts
    const unlabeledPieJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Unlabeled',
      shape: ArtifactChartShape.PIE,
      labels: [],
      series: [
        {
          id: 's1',
          data: {
            case: 'values',
            value: { values: [4, 6] },
          },
        },
      ],
    }))
    const unlabeledPieHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(unlabeledPieJson), { title: 'Unlabeled' }),
    })
    const legendMatch = unlabeledPieHtml.match(/<div class="export-chart-legend">[\s\S]*?<\/div>/)
    expect(legendMatch).not.toBeNull()
    expect(legendMatch![0]).toContain('#1')
    expect(legendMatch![0]).toContain('#2')

    // Non-finite slice values (Infinity) draw no wedge and emit no legend swatch
    const infiniteSliceJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Infinite Slice',
      shape: ArtifactChartShape.PIE,
      labels: ['Finite', 'Infinite'],
      series: [
        {
          id: 's1',
          data: {
            case: 'values',
            value: { values: [10, Number.POSITIVE_INFINITY] },
          },
        },
      ],
    }))
    const infiniteSliceHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(infiniteSliceJson), { title: 'Infinite Slice' }),
    })
    const infiniteLegend = infiniteSliceHtml.match(/<div class="export-chart-legend">[\s\S]*?<\/div>/)
    expect(infiniteLegend).not.toBeNull()
    expect(infiniteLegend![0]).toContain('Finite')
    expect(infiniteLegend![0]).not.toContain('Infinite')

    // Point-only radar falls back to data tables without emitting a blank polar SVG
    const pointOnlyRadarJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Point Radar',
      shape: ArtifactChartShape.RADAR,
      labels: ['A', 'B'],
      series: [
        {
          id: 's1',
          label: 'Coords',
          data: {
            case: 'points',
            value: { points: [{ x: 1, y: 2 }] },
          },
        },
      ],
    }))
    const pointOnlyRadarHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(pointOnlyRadarJson), { title: 'Point Radar' }),
    })
    expect(pointOnlyRadarHtml).not.toContain('<svg')
    expect(pointOnlyRadarHtml).toContain('aria-label="Chart points"')

    // Multi-series polarArea discloses that only the first series is plotted
    const multiPolarJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Multi Polar',
      shape: ArtifactChartShape.POLAR_AREA,
      labels: ['North', 'South'],
      series: [
        { id: 's1', label: 'First', data: { case: 'values', value: { values: [10, 20] } } },
        { id: 's2', label: 'Second', data: { case: 'values', value: { values: [30, 40] } } },
      ],
    }))
    const multiPolarHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(multiPolarJson), { title: 'Multi Polar' }),
    })
    expect(multiPolarHtml).toContain('plots the first series')

    // Multi-series bar chart with no series labels omits the empty legend wrapper
    const unlabeledBarJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Unlabeled Bars',
      shape: ArtifactChartShape.BAR,
      labels: ['A', 'B'],
      series: [
        { id: 's1', data: { case: 'values', value: { values: [1, 2] } } },
        { id: 's2', data: { case: 'values', value: { values: [3, 4] } } },
      ],
    }))
    const unlabeledBarHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(unlabeledBarJson), { title: 'Unlabeled Bars' }),
    })
    expect(unlabeledBarHtml).not.toContain('class="export-chart-legend"')

    // Empty and failed charts skip SVG serialization cleanly
    const emptyChartJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Empty',
      shape: ArtifactChartShape.BAR,
      labels: [],
      series: [],
    }))
    const emptyChartHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(emptyChartJson), { title: 'Empty' }),
    })
    expect(emptyChartHtml).toContain('The chart carries no data.')
    expect(emptyChartHtml).not.toContain('<svg')

    const failedChartJson = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      title: 'Broken',
      shape: ArtifactChartShape.BAR,
      error: 'Invalid spec',
      labels: [],
      series: [],
    }))
    const failedChartHtml = await buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(failedChartJson), { title: 'Broken' }),
    })
    expect(failedChartHtml).toContain('Invalid spec')
    expect(failedChartHtml).not.toContain('<svg')

    // Already-aborted signal rejects with AbortError before exporting chart SVG
    const controller = new AbortController()
    controller.abort()
    await expect(buildPortableArtifactHtml({
      body: makeBody(ArtifactKind.CHART, new TextEncoder().encode(radarJson), { title: 'Profile' }),
      signal: controller.signal,
    })).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('rejects unsupported kinds (BINARY, PDF, HTML)', async () => {
    for (const kind of [ArtifactKind.BINARY, ArtifactKind.PDF, ArtifactKind.HTML]) {
      await expect(buildPortableArtifactHtml({
        body: makeBody(kind, Uint8Array.of(1, 2, 3)),
      })).rejects.toThrow(/does not support portable HTML export/u)
    }
  })
})
