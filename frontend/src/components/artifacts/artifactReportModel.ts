import type { ArtifactCellValue } from './ArtifactTable'
import type { ChartResult, ChartShape } from '~/components/chat/model/chartResult'
import type { ArtifactReportRow, ArtifactReportTable, ArtifactTableChart } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactChartShape } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { artifactCellValue } from './ArtifactTable'

export function filterCellKey(value: ArtifactCellValue): string {
  return JSON.stringify([
    value === undefined
      ? 'blank'
      : typeof value,
    value,
  ])
}

export function filterOptions(table: ArtifactReportTable, columnId: string): { id: string, label: string }[] {
  const index = table.columns.findIndex(column => column.id === columnId)
  const values = new Map<string, string>()
  for (const row of table.rows) {
    const value = artifactCellValue(row.cells[index])
    values.set(filterCellKey(value), value === undefined
      ? '(Blank)'
      : String(value) || '(Empty text)')
  }
  return Array.from(values, ([id, label]) => ({ id, label }))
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
