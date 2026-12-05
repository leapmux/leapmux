import type { ChartResult, ChartShape } from './chartResult'
import type { ArtifactChartSnapshot } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { create } from '@bufbuild/protobuf'
import { ArtifactChartShape, ArtifactChartSnapshotSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'

import { chartSeriesId } from './chartResult'

const toProtoShape: Readonly<Record<ChartShape, ArtifactChartShape>> = {
  bar: ArtifactChartShape.BAR,
  line: ArtifactChartShape.LINE,
  area: ArtifactChartShape.AREA,
  pie: ArtifactChartShape.PIE,
  doughnut: ArtifactChartShape.DOUGHNUT,
  scatter: ArtifactChartShape.SCATTER,
  bubble: ArtifactChartShape.BUBBLE,
  radar: ArtifactChartShape.RADAR,
  polarArea: ArtifactChartShape.POLAR_AREA,
}

const fromProtoShape = new Map(Object.entries(toProtoShape).map(([shape, kind]) => [kind, shape as ChartShape]))

export function snapshotChart(chart: ChartResult): ArtifactChartSnapshot {
  return create(ArtifactChartSnapshotSchema, {
    shape: toProtoShape[chart.shape],
    title: chart.title ?? '',
    description: chart.description ?? '',
    labels: chart.labels,
    error: chart.error ?? '',
    truncated: chart.truncated ?? false,
    series: chart.series.map((series, index) => {
      const shape = series.shape ?? chart.shape
      const emptyCoordinates = (shape === 'scatter' || shape === 'bubble') && series.values?.length === 0
      const points = series.points ?? (emptyCoordinates
        ? []
        : undefined)
      return {
        id: chartSeriesId(series, index),
        label: series.label ?? '',
        shape: series.shape === undefined
          ? ArtifactChartShape.UNSPECIFIED
          : toProtoShape[series.shape],
        data: points === undefined
          ? {
              case: 'values' as const,
              value: { values: series.values ?? [] },
            }
          : {
              case: 'points' as const,
              value: {
                points: points.map(point => ({
                  x: point.x,
                  y: point.y,
                  ...(shape === 'scatter' || point.r === undefined
                    ? {}
                    : { radius: point.r }),
                })),
              },
            },
      }
    }),
  })
}

export function readArtifactChart(snapshot: ArtifactChartSnapshot): ChartResult {
  const shape = fromProtoShape.get(snapshot.shape)
  if (shape === undefined)
    throw new Error('Unsupported chart shape')
  return {
    shape,
    labels: snapshot.labels,
    ...(snapshot.title
      ? { title: snapshot.title }
      : {}),
    ...(snapshot.description
      ? { description: snapshot.description }
      : {}),
    ...(snapshot.error
      ? { error: snapshot.error }
      : {}),
    ...(snapshot.truncated
      ? { truncated: true }
      : {}),
    series: snapshot.series.map((series) => {
      const seriesShape = fromProtoShape.get(series.shape)
      const metadata = {
        id: series.id,
        ...(seriesShape === undefined
          ? {}
          : { shape: seriesShape }),
        ...(series.label === ''
          ? {}
          : { label: series.label }),
      }
      return series.data.case === 'points'
        ? {
            ...metadata,
            points: series.data.value.points.map(point => ({
              x: point.x,
              y: point.y,
              ...(point.radius === undefined
                ? {}
                : { r: point.radius }),
            })),
          }
        : {
            ...metadata,
            values: series.data.case === 'values'
              ? series.data.value.values
              : [],
          }
    }),
  }
}
