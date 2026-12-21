import type { ArtifactBody } from './artifactData'
import type { ArtifactSort } from './ArtifactTable'
import type { artifactViewState } from './artifactViewState'
import type { ChartResult } from '~/components/chat/model/chartResult'
import type { ArtifactTableData } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { MarkdownRichSlot, MarkdownSegment, MarkdownSlideSegment, RenderedMarkdown } from '~/lib/markdownSegments'
import { fromBinary, fromJsonString } from '@bufbuild/protobuf'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { chartHasData, chartSeriesName, seriesValues } from '~/components/chat/model/chartResult'
import {
  chartAngularAxesNotice,
  chartPointRows,
  chartTruncationNotice,
  chartValueBlock,
  chartValueColumns,
  CIRCULAR_CHART_SHAPES,
  renderChartSvgMarkup,
} from '~/components/chat/results/chartSvgGeometry'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { ArtifactChartSnapshotSchema, ArtifactKind, ArtifactRepresentation, ArtifactTableDataSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { diagramFonts } from '~/lib/diagramFontStore'
import { escapeHtml } from '~/lib/escapeHtml'
import { plainRenderedMarkdown, RICH_SLOT_ATTRIBUTE } from '~/lib/markdownSegments'
import { markdownSourceFallbackHtml } from '~/lib/markdownSourceFallback'
import { renderMarkdownInWorker } from '~/lib/markdownWorkerClient'
import { renderMermaidInWorker } from '~/lib/mermaidWorkerClient'
import { syntaxStylesUsedBy } from '~/lib/syntaxStyleClass'
import { syntaxThemePair } from '~/lib/syntaxThemeState'
import { computeDiagramPaletteVars, DIAGRAM_POLARITY_VARS } from '~/styles/diagramPaletteCore'
import { defaultTheme } from '~/styles/themes/default'
import { artifactSourceText, fencedArtifactMarkdown } from './ArtifactDocument'
import { canExportArtifactHtml } from './artifactExport'
import { sortTableRows } from './ArtifactTable'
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
.export-notice {
  margin: 0;
  font-size: 0.85rem;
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
details {
  margin: 0.75rem 0;
  border: 1px solid var(--border);
  border-radius: ${DESIGN_TOKENS.radii.medium};
  background: var(--card);
  overflow: hidden;
}
details > summary {
  padding: 0.5rem 0.75rem;
  font-weight: 500;
  cursor: pointer;
}
details[open] > summary {
  border-bottom: 1px solid var(--border);
}
details > :not(summary) {
  margin-inline: 0.75rem;
}
details > :not(summary):last-child {
  margin-bottom: 0.75rem;
}
[align="left"] { text-align: left; }
[align="center"] { text-align: center; }
[align="right"] { text-align: right; }
hr {
  border: none;
  border-top: 1px solid var(--border);
  margin: 1rem 0;
}
kbd {
  display: inline-block;
  padding: 0 0.3em;
  font-family: var(--font-mono);
  font-size: 0.85em;
  line-height: 1.4;
  color: var(--foreground);
  background: var(--muted);
  border: 1px solid var(--border);
  border-radius: ${DESIGN_TOKENS.radii.small};
}
mark {
  background: color-mix(in srgb, var(--warning) 30%, transparent);
  padding: 0.05em 0.25em;
  border-radius: ${DESIGN_TOKENS.radii.small};
}
sub, sup {
  font-size: 0.75em;
  line-height: 0;
  position: relative;
  vertical-align: baseline;
}
sup { top: -0.5em; }
sub { bottom: -0.25em; }
dl { margin: 0.75rem 0; }
dt { font-weight: 600; margin-top: 0.5rem; }
dt:first-child { margin-top: 0; }
dd { margin-inline-start: 1.25rem; margin-top: 0.25rem; }
figure { margin: 0.75rem 0; }
figcaption, table caption {
  font-size: 0.85rem;
  color: var(--muted-foreground);
}
table caption {
  caption-side: top;
  padding-bottom: 0.4rem;
  text-align: left;
}
.export-diagram, .export-figure {
  margin: 0;
  padding: 0.75rem;
  border-radius: ${DESIGN_TOKENS.radii.medium};
  background: var(--card);
  border: 1px solid var(--border);
  overflow-x: auto;
}
.export-diagram svg, .export-chart-svg {
  display: block;
  max-width: 100%;
  height: auto;
  margin: 0 auto;
}
.export-figure img, .export-section img {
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
  letter-spacing: ${DESIGN_TOKENS.typography.tracking.sectionHeader};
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

const NESTED_SLOT_PATTERN = new RegExp(`<div\\b[^>]*\\b${RICH_SLOT_ATTRIBUTE}="([^"]+)"[^>]*>\\s*</div>`, 'gu')

async function renderRichSlot(slot: MarkdownRichSlot, signal?: AbortSignal): Promise<string> {
  switch (slot.kind) {
    case 'mermaid':
      return renderMermaidBlock(slot.source, signal)
    case 'table':
      return `<div class="export-table-wrap">${slot.sourceHtml}</div>`
    case 'carousel': {
      const slideParts = await Promise.all(slot.slides.map(async (slide, i) => {
        const inner = await renderMarkdownSegments(slide.segments, signal)
        return `<section class="export-slide"><p class="export-slide-label">Slide ${i + 1} of ${slot.slides.length}</p>${inner}</section>`
      }))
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
  const entries = Object.entries(nestedSlots)
  if (entries.length === 0)
    return html
  const renderedSlots = new Map<string, string>()
  await Promise.all(entries.map(async ([slotId, slot]) => {
    renderedSlots.set(slotId, await renderRichSlot(slot, signal))
  }))
  return html.replace(NESTED_SLOT_PATTERN, (full, slotId: string) => renderedSlots.get(slotId) ?? full)
}

async function renderMarkdownSegments(
  segments: readonly (MarkdownSegment | MarkdownSlideSegment)[],
  signal?: AbortSignal,
): Promise<string> {
  const parts = await Promise.all(segments.map(segment =>
    segment.kind === 'html'
      ? renderHtmlWithNestedSlots(segment.html, segment.nestedSlots, signal)
      : renderRichSlot(segment, signal),
  ))
  return parts.join('')
}

async function renderMarkdownDocument(doc: RenderedMarkdown, signal?: AbortSignal): Promise<string> {
  if (doc.kind === 'html')
    return doc.html
  return renderMarkdownSegments(doc.segments, signal)
}

async function renderMarkdownString(markdown: string, signal?: AbortSignal): Promise<string> {
  signal?.throwIfAborted()
  const workerResult = await renderMarkdownInWorker(markdown, syntaxThemePair(), undefined, { artifactBlocks: false })
  signal?.throwIfAborted()
  // A null result means no worker could render. Export the escaped source
  // rather than parse on the main thread, as renderMarkdown does.
  const doc = workerResult?.document ?? plainRenderedMarkdown(markdownSourceFallbackHtml(markdown))
  return renderMarkdownDocument(doc, signal)
}

function renderTableHtml(
  table: ArtifactTableData,
  sort: ArtifactSort | undefined,
): string {
  const ordered = sortTableRows(table.rows, sort)
  const head = table.columns
    .map((col, idx) => `<th scope="col">${escapeHtml(col || `Column ${idx + 1}`)}</th>`)
    .join('')
  const body = ordered
    .map((row) => {
      const cells = table.columns
        .map((_, idx) => `<td>${escapeHtml(row.cells[idx] ?? '')}</td>`)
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
  if (source.truncated)
    parts.push(`<p class="export-notice">${escapeHtml(chartTruncationNotice())}</p>`)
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
    parts.push(`<p class="export-notice">${escapeHtml(chartAngularAxesNotice(source.shape))}</p>`)
    parts.push(renderChartDataTablesHtml(source))
    const legend = renderChartLegendHtml(source)
    if (legend)
      parts.push(legend)
  }
  return parts.join('')
}

function decodeDelimitedTable(body: ArtifactBody): ArtifactTableData {
  if (body.representation === ArtifactRepresentation.DELIMITED_TABLE)
    return fromBinary(ArtifactTableDataSchema, body.bytes)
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
    case ArtifactKind.MARKDOWN:
    case ArtifactKind.TABLE: {
      const html = await renderMarkdownString(artifactSourceText(body.bytes), signal)
      contentHtml = `<section class="export-section">${html}</section>`
      break
    }
    case ArtifactKind.MERMAID:
    case ArtifactKind.CAROUSEL: {
      const raw = artifactSourceText(body.bytes)
      const language = revision.kind === ArtifactKind.MERMAID
        ? 'mermaid'
        : 'carousel'
      const html = await renderMarkdownString(fencedArtifactMarkdown(language, raw), signal)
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
      contentHtml = `<section class="export-section">${renderTableHtml(table, view?.state.tableSort)}</section>`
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
