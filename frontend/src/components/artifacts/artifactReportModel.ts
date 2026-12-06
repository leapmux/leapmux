import type { ArtifactCellValue } from './ArtifactTable'
import type { ChartResult, ChartShape } from '~/components/chat/model/chartResult'
import type { ArtifactReport, ArtifactReportBlock, ArtifactReportFilter, ArtifactReportRow, ArtifactReportTable, ArtifactTableChart } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { chartHasData } from '~/components/chat/model/chartResult'
import { ArtifactChartShape } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { artifactCellValue } from './ArtifactTable'
import { artifactViewKey } from './artifactViewState'

export function filterCellKey(value: ArtifactCellValue): string {
  return JSON.stringify([
    value === undefined
      ? 'blank'
      : typeof value,
    value,
  ])
}

export const ALL_FILTER_VALUES_LABEL = 'All'
const blankLabel = '(Blank)'
const emptyTextLabel = '(Empty text)'
const quotedTextPrefix = 'Text "'

export function filterOptions(table: ArtifactReportTable, columnId: string): { id: string, label: string }[] {
  const index = table.columns.findIndex(column => column.id === columnId)
  const values = new Map<string, ArtifactCellValue>()
  for (const row of table.rows) {
    const value = artifactCellValue(row.cells[index])
    values.set(filterCellKey(value), value)
  }

  const usedLabels = new Set([ALL_FILTER_VALUES_LABEL, blankLabel, emptyTextLabel])
  const collidingLabels = new Set<string>()
  const normalizeLabel = (text: string) => text.trim().replace(/\s+/gu, ' ')
  for (const value of values.values()) {
    if (value === undefined || value === '')
      continue
    const label = normalizeLabel(String(value))
    if (usedLabels.has(label))
      collidingLabels.add(label)
    usedLabels.add(label)
  }

  return Array.from(values, ([id, value]) => {
    if (value === undefined)
      return { id, label: blankLabel }
    if (value === '')
      return { id, label: emptyTextLabel }
    if (typeof value !== 'string') {
      return {
        id,
        label: String(value),
      }
    }
    const normalized = normalizeLabel(value)
    if (normalized !== '' && !collidingLabels.has(normalized) && !normalized.startsWith(quotedTextPrefix))
      return { id, label: value }
    // Preserve spaces that the browser would collapse in the visible label and its accessible name.
    const quoted = JSON.stringify(value).replace(/\s+/gu, spaces => spaces === ' '
      ? spaces
      : Array.from(spaces, space => `\\u${space.charCodeAt(0).toString(16).padStart(4, '0')}`).join(''))
    return { id, label: `Text ${quoted}` }
  })
}

export function filterReportTableRows(
  filters: readonly ArtifactReportFilter[],
  table: ArtifactReportTable,
  activeFilters: Readonly<Record<string, string | undefined>> | undefined,
): readonly ArtifactReportRow[] {
  if (!activeFilters)
    return table.rows
  const matched = filters
    .filter(filter => filter.tableId === table.id)
    .flatMap((filter) => {
      const value = activeFilters[artifactViewKey(filter.id)]
      if (value === undefined)
        return []
      const index = table.columns.findIndex(column => column.id === filter.columnId)
      return [
        { value, index },
      ]
    })
  return matched.length === 0
    ? table.rows
    : table.rows.filter(row => matched.every(filter => filter.value === filterCellKey(artifactCellValue(row.cells[filter.index]))))
}

export function fixedReportChart(block: ArtifactReportBlock): ChartResult | undefined {
  if (block.body.case !== 'chart' || block.body.value.source.case !== 'snapshot')
    return undefined
  return readArtifactChart(block.body.value.source.value)
}

export function reportDataChart(block: ArtifactReportBlock): ChartResult | undefined {
  const chart = fixedReportChart(block)
  return chart !== undefined && chartHasData(chart)
    ? chart
    : undefined
}

export function artifactReportHasData(report: ArtifactReport): boolean {
  return report.tables.length > 0 || report.blocks.some(reportDataChart)
}

export function projectTableChart(
  spec: ArtifactTableChart,
  table: ArtifactReportTable,
  rows: readonly ArtifactReportRow[],
  title: string,
): ChartResult {
  const labelIndex = table.columns.findIndex(column => column.id === spec.labelColumnId)
  const shape: ChartShape = spec.shape === ArtifactChartShape.AREA
    ? 'area'
    : spec.shape === ArtifactChartShape.LINE
      ? 'line'
      : 'bar'
  return {
    title,
    shape,
    labels: rows.map(row => String(artifactCellValue(row.cells[labelIndex]) ?? '')),
    series: spec.seriesColumnIds.map((id) => {
      const index = table.columns.findIndex(column => column.id === id)
      return {
        id,
        label: table.columns[index]?.label ?? id,
        values: rows.map(row => Number(artifactCellValue(row.cells[index]) ?? 0)),
      }
    }),
  }
}

// Pick a fence longer than any sequence in the source so the document remains
// one diagram or carousel even when its text includes an example fence.
export function fencedArtifactMarkdown(language: 'mermaid' | 'carousel', source: string): string {
  let length = 3
  for (const marker of source.matchAll(/`+/g))
    length = Math.max(length, marker[0].length + 1)
  const fence = '`'.repeat(length)
  return [fence + language, source, fence].join('\n')
}
