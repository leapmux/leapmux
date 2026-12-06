import type { ArtifactBody } from './artifactData'
import type { ArtifactSort } from './ArtifactTable'
import type { artifactViewState } from './artifactViewState'
import type { ChartResult } from '~/components/chat/model/chartResult'
import type { ArtifactReport, ArtifactReportRow, ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import type { MarkdownRichSlot, MarkdownSegment, MarkdownSlideSegment, RenderedMarkdown } from '~/lib/markdownSegments'
import { fromBinary, fromJsonString } from '@bufbuild/protobuf'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { chartHasData, chartSeriesName, seriesValues } from '~/components/chat/model/chartResult'
import {
  chartPointRows,
  chartValueBlock,
  chartValueColumns,
  CIRCULAR_CHART_SHAPES,
  renderChartSvgMarkup,
} from '~/components/chat/results/chartSvgGeometry'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactChartSnapshotSchema, ArtifactReportSchema, ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { diagramFonts } from '~/lib/diagramFontStore'
import { renderPlainOrSource } from '~/lib/markdownProcessor'
import { RICH_SLOT_ATTRIBUTE } from '~/lib/markdownSegments'
import { renderMarkdownInWorker } from '~/lib/markdownWorkerClient'
import { renderMermaidInWorker } from '~/lib/mermaidWorkerClient'
import { syntaxStylesUsedBy } from '~/lib/syntaxStyleClass'
import { syntaxThemePair } from '~/lib/syntaxThemeState'
import { computeDiagramPaletteVars, DIAGRAM_POLARITY_VARS } from '~/styles/diagramPaletteCore'
import { defaultTheme } from '~/styles/themes/default'
import { artifactSourceText } from './ArtifactDocument'
import { canExportArtifactHtml } from './artifactExport'
import { renderArtifactGraphSvgMarkup } from './artifactGraphSvg'
import { fencedArtifactMarkdown, filterCellKey, filterOptions, fixedReportChart, projectTableChart } from './artifactReportModel'
import { artifactCellValue, compareArtifactCells } from './ArtifactTable'
import { artifactViewKey } from './artifactViewState'
import { parseDelimitedTable } from './parseDelimitedTable'

const EXPORT_CSP = 'default-src \'none\'; style-src \'unsafe-inline\'; img-src data:; font-src \'none\'; script-src \'none\';'

const CHART_SERIES_VARS = [
  'var(--chart-series-1)',
  'var(--chart-series-2)',
  'var(--chart-series-3)',
  'var(--chart-series-4)',
  'var(--chart-series-5)',
  'var(--chart-series-6)',
  'var(--chart-series-7)',
  'var(--chart-series-8)',
] as const

function chartSeriesColor(index: number): string {
  return CHART_SERIES_VARS[index % CHART_SERIES_VARS.length] ?? 'var(--primary)'
}

export function escapeHtml(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll('\'', '&#39;')
}

/** Guard against breaking out of `<style>` via a literal `</style` sequence. */
function safeStyleBody(css: string): string {
  return css.replace(/<\/style/giu, '<\\/style')
}

function buildVariantVars(variantIndex: 0 | 1): string {
  const variant = defaultTheme.variants[variantIndex]!
  const palette = variant.palette
  const diagramVars = computeDiagramPaletteVars({
    palette,
    terminal: variant.terminal,
    dangerTextForegroundMixPercent: DESIGN_TOKENS.derivedColors.dangerTextForegroundMixPercent,
  })
  const entries: [string, string][] = [
    ...Object.entries(palette),
    ['--pele-bg', palette['--card']!],
    ['--pele-fg', palette['--foreground']!],
    ['--pele-surface', palette['--faint']!],
    ['--pele-surface-alt', palette['--muted']!],
    ...Object.entries(DIAGRAM_POLARITY_VARS),
    ...Object.entries(diagramVars),
    // Concrete sRGB chart series colors (derived from the theme's palette & ANSI series).
    ['--chart-series-1', diagramVars['--pele-accent']!],
    ['--chart-series-2', diagramVars['--pele-series-3']!],
    ['--chart-series-3', diagramVars['--pele-series-2']!],
    ['--chart-series-4', diagramVars['--pele-critical']!],
    ['--chart-series-5', diagramVars['--pele-series-5']!],
    ['--chart-series-6', diagramVars['--pele-series-6']!],
    ['--chart-series-7', diagramVars['--pele-series-7']!],
    ['--chart-series-8', diagramVars['--pele-series-8']!],
  ]
  return entries.map(([key, value]) => `  ${key}: ${value};`).join('\n')
}

function buildStylesheet(bodyHtml: string): string {
  const syntaxRules = syntaxStylesUsedBy(bodyHtml) ?? {}
  const tokenClassRules = Object.entries(syntaxRules)
    .map(([className, decl]) => `.${className}{${decl}}`)
    .join('\n')

  return safeStyleBody(`
:root {
  color-scheme: light dark;
${buildVariantVars(0)}
  --font-sans: ${DESIGN_TOKENS.typography.sansStack};
  --font-mono: ${DESIGN_TOKENS.typography.monoFallbackStack};
  --pele-font: var(--font-sans);
  --pele-font-mono: var(--font-mono);
  --pele-radius: ${DESIGN_TOKENS.radii.medium};
}
@media (prefers-color-scheme: dark) {
  :root {
${buildVariantVars(1)}
  }
}
* { box-sizing: border-box; }
body {
  margin: 0;
  padding: 2rem 1.5rem 3rem;
  font-family: var(--font-sans);
  font-size: 15px;
  line-height: 1.6;
  color: var(--foreground);
  background: var(--background);
}
main.export-shell {
  max-width: 58rem;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 1.25rem;
}
header.export-header {
  border-bottom: 1px solid var(--border);
  padding-bottom: 0.75rem;
}
header.export-header h1 {
  margin: 0 0 0.25rem;
  font-size: 1.5rem;
  line-height: 1.25;
  letter-spacing: ${DESIGN_TOKENS.typography.tracking.heading};
}
.export-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem 1rem;
  font-size: 0.85rem;
  color: var(--muted-foreground);
}
.export-summary {
  margin: 0.4rem 0 0;
  color: var(--muted-foreground);
}
.export-section {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: ${DESIGN_TOKENS.radii.medium};
  padding: 1rem 1.25rem;
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}
.export-section h2, .export-section h3 {
  margin: 0;
}
.export-metric {
  margin: 0;
  font-size: 1.05rem;
}
.export-metric strong {
  font-size: 1.25rem;
  color: var(--foreground);
}
.export-metric-detail {
  color: var(--muted-foreground);
  margin-left: 0.5rem;
}
.export-filters {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  font-size: 0.85rem;
}
.export-filter-pill {
  background: var(--faint);
  border: 1px solid var(--border);
  border-radius: ${DESIGN_TOKENS.radii.full};
  padding: 0.15rem 0.65rem;
  color: var(--muted-foreground);
}
.export-table-wrap {
  overflow-x: auto;
}
table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.9rem;
}
th, td {
  text-align: left;
  padding: 0.45rem 0.65rem;
  border-bottom: 1px solid var(--border);
  vertical-align: top;
}
th {
  color: var(--muted-foreground);
  font-weight: 600;
  background: var(--faint);
}
pre {
  margin: 0;
  padding: 0.85rem 1rem;
  border-radius: ${DESIGN_TOKENS.radii.medium};
  background: var(--faint);
  border: 1px solid var(--border);
  overflow-x: auto;
  font-family: var(--font-mono);
  font-size: 0.88rem;
  line-height: 1.5;
}
code {
  font-family: var(--font-mono);
  font-size: 0.9em;
}
:not(pre) > code {
  background: var(--faint);
  padding: 0.1em 0.35em;
  border-radius: ${DESIGN_TOKENS.radii.small};
}
blockquote {
  margin: 0;
  padding: 0.25rem 0 0.25rem 1rem;
  border-left: 3px solid var(--border);
  color: var(--muted-foreground);
}
.export-diagram, .export-figure {
  margin: 0;
  padding: 0.75rem;
  border-radius: ${DESIGN_TOKENS.radii.medium};
  background: var(--card);
  border: 1px solid var(--border);
  overflow-x: auto;
}
.export-diagram svg, .export-chart-svg, .export-graph-svg {
  display: block;
  max-width: 100%;
  height: auto;
  margin: 0 auto;
}
.export-figure img {
  display: block;
  max-width: 100%;
  height: auto;
  margin: 0 auto;
}
.export-figure figcaption {
  margin-top: 0.5rem;
  text-align: center;
  font-size: 0.85rem;
  color: var(--muted-foreground);
}
.export-chart-axis { stroke: var(--border); stroke-width: 1; }
.export-chart-label { fill: var(--muted-foreground); font-size: 9px; }
.export-chart-line { fill: none; stroke-width: 2; stroke-linejoin: round; stroke-linecap: round; }
.export-chart-legend {
  display: flex;
  flex-wrap: wrap;
  gap: 0.35rem 1rem;
  font-size: 0.85rem;
  color: var(--muted-foreground);
}
.export-chart-legend-entry {
  display: inline-flex;
  align-items: center;
  gap: 0.35rem;
}
.export-chart-swatch {
  width: 10px;
  height: 10px;
  border-radius: 2px;
  flex-shrink: 0;
}
.export-slide {
  border: 1px solid var(--border);
  border-radius: ${DESIGN_TOKENS.radii.medium};
  padding: 1rem;
  background: var(--card);
}
.export-slide-label {
  font-size: 0.8rem;
  font-weight: 600;
  color: var(--muted-foreground);
  margin: 0 0 0.5rem;
  text-transform: uppercase;
  letter-spacing: ${DESIGN_TOKENS.typography.tracking.overline};
}
details {
  border: 1px solid var(--border);
  border-radius: ${DESIGN_TOKENS.radii.medium};
  padding: 0.5rem 0.85rem;
  background: var(--faint);
}
details summary {
  cursor: pointer;
  font-weight: 500;
  color: var(--muted-foreground);
}
[class^="hl-"], [class*=" hl-"] {
  color: var(--hls-light);
}
@media (prefers-color-scheme: dark) {
  [class^="hl-"], [class*=" hl-"] {
    color: var(--hls-dark);
  }
}
${tokenClassRules}
@media print {
  :root {
    color-scheme: light;
${buildVariantVars(0)}
  }
  [class^="hl-"], [class*=" hl-"] {
    color: var(--hls-light);
  }
  body { background: #ffffff; color: #000000; padding: 0; }
  .export-section, .export-slide { break-inside: avoid; }
}
`)
}

async function renderMermaidBlock(source: string, signal?: AbortSignal): Promise<string> {
  signal?.throwIfAborted()
  const rendered = await renderMermaidInWorker(source, diagramFonts(), undefined)
  signal?.throwIfAborted()
  if (rendered.ok) {
    // Preserve Pele's semantic `--pele-*` CSS custom properties verbatim so the
    // exported HTML adapts cleanly to both light and dark color schemes.
    return `<div class="export-diagram">${rendered.svg}</div>`
  }
  return `<pre><code>${escapeHtml(source)}</code></pre>`
}

async function renderRichSlot(slot: MarkdownRichSlot, signal?: AbortSignal): Promise<string> {
  switch (slot.kind) {
    case 'mermaid':
      return renderMermaidBlock(slot.source, signal)
    case 'table':
      return `<div class="export-table-wrap">${slot.sourceHtml}</div>`
    case 'carousel': {
      const slideParts: string[] = []
      for (let i = 0; i < slot.slides.length; i++) {
        const slide = slot.slides[i]!
        const inner = await renderSlideSegments(slide.segments, signal)
        slideParts.push(`<section class="export-slide"><p class="export-slide-label">Slide ${i + 1} of ${slot.slides.length}</p>${inner}</section>`)
      }
      return slideParts.join('')
    }
  }
}

async function renderHtmlWithNestedSlots(
  html: string,
  nestedSlots: Readonly<Record<string, MarkdownRichSlot>> | undefined,
  signal?: AbortSignal,
): Promise<string> {
  if (!nestedSlots)
    return html
  let output = html
  for (const [slotId, slot] of Object.entries(nestedSlots)) {
    const rendered = await renderRichSlot(slot, signal)
    const pattern = new RegExp(`<div\\b[^>]*\\b${RICH_SLOT_ATTRIBUTE}="${slotId.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}"[^>]*>\\s*</div>`, 'gu')
    output = output.replace(pattern, () => rendered)
  }
  return output
}

async function renderSlideSegments(segments: readonly MarkdownSlideSegment[], signal?: AbortSignal): Promise<string> {
  const parts: string[] = []
  for (const segment of segments) {
    if (segment.kind === 'html')
      parts.push(await renderHtmlWithNestedSlots(segment.html, segment.nestedSlots, signal))
    else
      parts.push(await renderMermaidBlock(segment.source, signal))
  }
  return parts.join('')
}

async function renderMarkdownDocument(doc: RenderedMarkdown, signal?: AbortSignal): Promise<string> {
  if (doc.kind === 'html')
    return doc.html
  const parts: string[] = []
  for (const segment of doc.segments as readonly MarkdownSegment[]) {
    if (segment.kind === 'html')
      parts.push(await renderHtmlWithNestedSlots(segment.html, segment.nestedSlots, signal))
    else
      parts.push(await renderRichSlot(segment, signal))
  }
  return parts.join('')
}

async function renderMarkdownString(markdown: string, signal?: AbortSignal): Promise<string> {
  signal?.throwIfAborted()
  const workerResult = await renderMarkdownInWorker(markdown, syntaxThemePair(), undefined, false)
  signal?.throwIfAborted()
  const doc = workerResult?.document ?? renderPlainOrSource(markdown).document
  return renderMarkdownDocument(doc, signal)
}

function sortTableRows(rows: readonly ArtifactReportRow[], sort: ArtifactSort | undefined): readonly ArtifactReportRow[] {
  if (!sort)
    return rows
  const direction = sort.direction === 'descending'
    ? -1
    : 1
  return rows.toSorted((a, b) => direction * compareArtifactCells(
    artifactCellValue(a.cells[sort.column]),
    artifactCellValue(b.cells[sort.column]),
  ))
}

function renderReportTableHtml(
  table: ArtifactReportTable,
  rows: readonly ArtifactReportRow[],
  sort: ArtifactSort | undefined,
): string {
  const ordered = sortTableRows(rows, sort)
  const head = table.columns
    .map((col, idx) => `<th scope="col">${escapeHtml(col.label || `Column ${idx + 1}`)}</th>`)
    .join('')
  const body = ordered
    .map((row) => {
      const cells = table.columns
        .map((_, idx) => `<td>${escapeHtml(String(artifactCellValue(row.cells[idx]) ?? ''))}</td>`)
        .join('')
      return `<tr>${cells}</tr>`
    })
    .join('')
  return `<div class="export-table-wrap"><table aria-label="${escapeHtml(table.title || 'Data')}"><thead><tr>${head}</tr></thead><tbody>${body}</tbody></table></div>`
}

function renderChartDataTablesHtml(source: ChartResult): string {
  const parts: string[] = []
  const columns = chartValueColumns(source)
  const categorical = chartValueBlock(source, columns).slice(1)
  if (columns.length > 0) {
    const ths = [
      '<th scope="col">Category</th>',
      ...columns.map(({ series, index }) => `<th scope="col">${escapeHtml(chartSeriesName(series, index))}</th>`),
    ].join('')
    const trs = categorical.map(row =>
      `<tr><th scope="row">${escapeHtml(row[0] ?? '')}</th>${columns.map((_, col) => `<td>${escapeHtml(row[col + 1] ?? '')}</td>`).join('')}</tr>`,
    ).join('')
    parts.push(`<div class="export-table-wrap"><table aria-label="Chart values"><thead><tr>${ths}</tr></thead><tbody>${trs}</tbody></table></div>`)
  }
  const coords = chartPointRows(source)
  if (coords.rows.length > 0) {
    const ths = [
      '<th scope="col">Series</th>',
      ...coords.columns.map(col => `<th scope="col">${escapeHtml(col)}</th>`),
    ].join('')
    const trs = coords.rows.map(row =>
      `<tr><th scope="row">${escapeHtml(row.label)}</th>${row.values.map(val => `<td>${escapeHtml(val)}</td>`).join('')}</tr>`,
    ).join('')
    parts.push(`<div class="export-table-wrap"><table aria-label="Chart points"><thead><tr>${ths}</tr></thead><tbody>${trs}</tbody></table></div>`)
  }
  return parts.join('')
}

function renderChartLegendHtml(source: ChartResult): string {
  if (CIRCULAR_CHART_SHAPES.has(source.shape)) {
    const first = source.series[0]
    const values = first
      ? seriesValues(first)
      : []
    if (values.length === 0 || source.labels.length === 0)
      return ''
    const items = values.flatMap((value, index) => value > 0
      ? [`<span class="export-chart-legend-entry"><span class="export-chart-swatch" style="background-color:${chartSeriesColor(index)}"></span>${escapeHtml(source.labels[index] ?? `#${index + 1}`)}</span>`]
      : [])
    return items.length > 0
      ? `<div class="export-chart-legend">${items.join('')}</div>`
      : ''
  }
  if (source.series.length <= 1 && !source.series.some(s => s.label))
    return ''
  const items = source.series.flatMap((series, index) => series.label
    ? [`<span class="export-chart-legend-entry"><span class="export-chart-swatch" style="background-color:${chartSeriesColor(index)}"></span>${escapeHtml(series.label)}</span>`]
    : [])
  return items.length > 0
    ? `<div class="export-chart-legend">${items.join('')}</div>`
    : ''
}

function renderChartHtml(source: ChartResult, sectionTitle?: string): string {
  const parts: string[] = []
  if (source.title && source.title !== sectionTitle)
    parts.push(`<h4>${escapeHtml(source.title)}</h4>`)
  if (source.description)
    parts.push(`<p class="export-summary">${escapeHtml(source.description)}</p>`)
  if (source.error) {
    parts.push(`<p role="status">${escapeHtml(source.error)}</p>`)
    return parts.join('')
  }
  if (!chartHasData(source)) {
    parts.push('<p>The chart carries no data.</p>')
    return parts.join('')
  }
  const svg = renderChartSvgMarkup(source, chartSeriesColor)
  if (svg) {
    parts.push(`<div class="export-diagram">${svg}</div>`)
    const legend = renderChartLegendHtml(source)
    if (legend)
      parts.push(legend)
    const tables = renderChartDataTablesHtml(source)
    if (tables)
      parts.push(`<details><summary>Chart data</summary>${tables}</details>`)
  }
  else {
    parts.push(renderChartDataTablesHtml(source))
  }
  return parts.join('')
}

function visibleReportRows(
  report: ArtifactReport,
  table: ArtifactReportTable,
  view: ReturnType<typeof artifactViewState> | undefined,
): readonly ArtifactReportRow[] {
  if (!view)
    return table.rows
  const filters = report.filters
    .filter(filter => filter.tableId === table.id)
    .flatMap((filter) => {
      const value = view.state.filters[artifactViewKey(filter.id)]
      if (value === undefined)
        return []
      const index = table.columns.findIndex(col => col.id === filter.columnId)
      return [
        { value, index },
      ]
    })
  return filters.length === 0
    ? table.rows
    : table.rows.filter(row => filters.every(filter => filter.value === filterCellKey(artifactCellValue(row.cells[filter.index]))))
}

async function renderReportHtml(
  report: ArtifactReport,
  view: ReturnType<typeof artifactViewState> | undefined,
  signal?: AbortSignal,
): Promise<string> {
  const tables = new Map(report.tables.map(t => [t.id, t]))
  const parts: string[] = []

  if (report.filters.length > 0 && view) {
    const activeFilters = report.filters.flatMap((filter) => {
      const value = view.state.filters[artifactViewKey(filter.id)]
      if (value === undefined)
        return []
      const table = tables.get(filter.tableId)
      const label = table
        ? (filterOptions(table, filter.columnId).find(opt => opt.id === value)?.label ?? value)
        : value
      return [`<span class="export-filter-pill">${escapeHtml(filter.label)}: ${escapeHtml(label)}</span>`]
    })
    if (activeFilters.length > 0)
      parts.push(`<div class="export-filters">${activeFilters.join('')}</div>`)
  }

  let graphCounter = 0
  for (const block of report.blocks) {
    signal?.throwIfAborted()
    const sectionParts: string[] = []
    if (report.blocks.length > 1 && block.title)
      sectionParts.push(`<h2>${escapeHtml(block.title)}</h2>`)

    switch (block.body.case) {
      case 'markdown':
        sectionParts.push(await renderMarkdownString(block.body.value, signal))
        break
      case 'mermaid':
        sectionParts.push(await renderMermaidBlock(block.body.value, signal))
        break
      case 'metric':
        sectionParts.push(
          `<p class="export-metric"><strong>${escapeHtml(block.body.value.label)} ${escapeHtml(block.body.value.value)}</strong>${
            block.body.value.detail
              ? `<span class="export-metric-detail">${escapeHtml(block.body.value.detail)}</span>`
              : ''
          }</p>`,
        )
        break
      case 'tableId': {
        const table = tables.get(block.body.value)
        if (table) {
          const rows = visibleReportRows(report, table, view)
          const sort = view?.state.sorts[artifactViewKey(table.id)]
          sectionParts.push(renderReportTableHtml(table, rows, sort))
        }
        break
      }
      case 'chart': {
        const sectionTitle = report.blocks.length > 1
          ? block.title
          : report.title
        const fixed = fixedReportChart(block)
        if (fixed) {
          sectionParts.push(renderChartHtml(fixed, sectionTitle))
        }
        else if (block.body.value.source.case === 'table') {
          const table = tables.get(block.body.value.source.value.tableId)
          if (table) {
            const rows = visibleReportRows(report, table, view)
            const projected = projectTableChart(block.body.value.source.value, table, rows, block.title)
            sectionParts.push(renderChartHtml(projected, sectionTitle))
          }
        }
        break
      }
      case 'graph': {
        const graph = block.body.value
        const stepIndex = view?.state.steps[artifactViewKey(block.id)] ?? 0
        const svg = renderArtifactGraphSvgMarkup(graph, {
          title: block.title || report.title,
          markerId: `export-graph-arrow-${++graphCounter}`,
          activeStepIndex: stepIndex,
        })
        sectionParts.push(`<div class="export-diagram">${svg}</div>`)
        const nodeLabels = new Map(graph.nodes.map(n => [n.id, n.label]))
        const nodeList = graph.nodes.map(n => `<li>${escapeHtml(n.label)}</li>`).join('')
        const edgeList = graph.edges.map(e =>
          `<li>${escapeHtml(nodeLabels.get(e.from) ?? e.from)} → ${escapeHtml(nodeLabels.get(e.to) ?? e.to)}${e.label
            ? ` · ${escapeHtml(e.label)}`
            : ''}</li>`,
        ).join('')
        const stepList = graph.steps.length > 0
          ? `<ol aria-label="Timeline steps">${graph.steps.map(s => `<li>${escapeHtml(s.label)}${s.description
            ? `: ${escapeHtml(s.description)}`
            : ''}</li>`).join('')}</ol>`
          : ''
        sectionParts.push(`<details><summary>Diagram description</summary><ul aria-label="Nodes">${nodeList}</ul><ul aria-label="Connections">${edgeList}</ul>${stepList}</details>`)
        break
      }
    }
    parts.push(`<section class="export-section">${sectionParts.join('')}</section>`)
  }

  if (report.sources.length > 0) {
    const items = report.sources
      .map(src => `<li>${escapeHtml(src.label)}${src.detail
        ? ` <span class="export-summary">${escapeHtml(src.detail)}</span>`
        : ''}</li>`)
      .join('')
    parts.push(`<details><summary>Sources</summary><ul>${items}</ul></details>`)
  }

  return parts.join('\n')
}

function decodeDelimitedTable(body: ArtifactBody): ArtifactReportTable {
  if (body.representation === ArtifactRepresentation.DELIMITED_TABLE)
    return fromBinary(ArtifactReportTableSchema, body.bytes)
  const format = body.revision.kind === ArtifactKind.TSV
    ? 'tsv'
    : 'csv'
  const parsed = parseDelimitedTable(format, artifactSourceText(body.bytes))
  if (!parsed)
    throw new Error('The delimited table could not be parsed for HTML export.')
  return parsed
}

export async function buildPortableArtifactHtml(opts: {
  body: ArtifactBody
  view?: ReturnType<typeof artifactViewState> | undefined
  signal?: AbortSignal | undefined
}): Promise<string> {
  const { body, view, signal } = opts
  const { revision } = body
  if (!canExportArtifactHtml(revision.kind))
    throw new Error(`Artifact kind ${revision.kind} does not support portable HTML export.`)

  let contentHtml: string
  switch (revision.kind) {
    case ArtifactKind.REPORT: {
      const report = fromJsonString(ArtifactReportSchema, artifactSourceText(body.bytes))
      contentHtml = await renderReportHtml(report, view, signal)
      break
    }
    case ArtifactKind.MARKDOWN:
    case ArtifactKind.TABLE: {
      const html = await renderMarkdownString(artifactSourceText(body.bytes), signal)
      contentHtml = `<section class="export-section">${html}</section>`
      break
    }
    case ArtifactKind.MERMAID: {
      const raw = artifactSourceText(body.bytes)
      const md = /^\s*(?:`{3,}|~{3,})/.test(raw)
        ? raw
        : fencedArtifactMarkdown('mermaid', raw)
      const html = await renderMarkdownString(md, signal)
      contentHtml = `<section class="export-section">${html}</section>`
      break
    }
    case ArtifactKind.CAROUSEL: {
      const raw = artifactSourceText(body.bytes)
      const md = /^\s*(?:`{3,}|~{3,})/.test(raw)
        ? raw
        : fencedArtifactMarkdown('carousel', raw)
      const html = await renderMarkdownString(md, signal)
      contentHtml = `<section class="export-section">${html}</section>`
      break
    }
    case ArtifactKind.CHART: {
      const chart = readArtifactChart(fromJsonString(ArtifactChartSnapshotSchema, artifactSourceText(body.bytes)))
      contentHtml = `<section class="export-section">${renderChartHtml(chart, revision.title)}</section>`
      break
    }
    case ArtifactKind.CSV:
    case ArtifactKind.TSV: {
      const table = decodeDelimitedTable(body)
      const sort = view?.state.sorts[artifactViewKey(table.id)]
      contentHtml = `<section class="export-section">${renderReportTableHtml(table, table.rows, sort)}</section>`
      break
    }
    case ArtifactKind.IMAGE:
    case ArtifactKind.SVG: {
      // Never inline untrusted SVG markup into the exported document; always
      // wrap both raster and SVG bytes inside a base64 data-URI <img>.
      const mime = revision.kind === ArtifactKind.SVG
        ? 'image/svg+xml'
        : (revision.mediaType || 'application/octet-stream')
      const base64 = uint8ArrayToBase64(body.bytes)
      const caption = revision.summary
        ? `<figcaption>${escapeHtml(revision.summary)}</figcaption>`
        : ''
      contentHtml = `<figure class="export-figure"><img src="data:${escapeHtml(mime)};base64,${base64}" alt="${escapeHtml(revision.title || 'Image')}">${caption}</figure>`
      break
    }
    default:
      throw new Error(`Artifact kind ${revision.kind} does not support portable HTML export.`)
  }

  const title = revision.title || 'Artifact'
  const metaParts = [
    `v${revision.ordinal}`,
    ...(revision.createdAt
      ? [revision.createdAt]
      : []),
  ]
  const headerHtml = `<header class="export-header">`
    + `<h1>${escapeHtml(title)}</h1>`
    + `<div class="export-meta">${metaParts.map(m => `<span>${escapeHtml(m)}</span>`).join(' · ')}</div>${
      revision.summary
        ? `<p class="export-summary">${escapeHtml(revision.summary)}</p>`
        : ''
    }</header>`

  const bodyHtml = `<main class="export-shell">\n${headerHtml}\n${contentHtml}\n</main>`
  const stylesheet = buildStylesheet(bodyHtml)

  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="${EXPORT_CSP}">
<title>${escapeHtml(title)} (v${revision.ordinal})</title>
<style>${stylesheet}</style>
</head>
<body>
${bodyHtml}
</body>
</html>
`
}
