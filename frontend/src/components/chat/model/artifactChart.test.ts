import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ArtifactChartShape, ArtifactChartSnapshotSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { readArtifactChart, snapshotChart } from './artifactChart'
import { chartResultFromSpec } from './chartResult'

describe('snapshotChart', () => {
  it('preserves immutable IDs across reordering of duplicate labels', () => {
    const chart = create(ArtifactChartSnapshotSchema, {
      shape: ArtifactChartShape.BAR,
      series: [
        {
          id: 'runner-x',
          label: 'Runner',
          data: {
            case: 'values',
            value: {
              values: [1],
            },
          },
        },
        {
          id: 'runner-y',
          label: 'Runner',
          data: {
            case: 'values',
            value: {
              values: [2],
            },
          },
        },
      ],
    })
    const read = readArtifactChart(chart)
    expect(read.series.map(series => series.id)).toEqual(['runner-x', 'runner-y'])
    read.series.reverse()
    expect(snapshotChart(read).series).toEqual([...chart.series].reverse())
  })

  it('gives tool datasets immutable IDs even when their legend labels repeat', () => {
    const chart = chartResultFromSpec(JSON.stringify({
      type: 'bar',
      data: {
        datasets: [
          {
            label: 'Runner',
            data: [1],
          },
          {
            label: 'Runner',
            data: [2],
          },
        ],
      },
    }))
    chart.series.reverse()
    expect(snapshotChart(chart).series.map(series => series.id)).toEqual(['series-2', 'series-1'])
  })

  it('round-trips mixed series overrides and zero data with their identities', () => {
    const chart = chartResultFromSpec(JSON.stringify({
      type: 'bar',
      data: {
        labels: ['Build', 'Deploy'],
        datasets: [
          {
            label: 'Wait',
            data: [0, 7],
          },
          {
            label: 'Wait',
            type: 'line',
            fill: true,
            data: [5, 0],
          },
        ],
      },
    }), { title: 'CI timing', description: 'Seconds per job' })
    const snapshot = snapshotChart(chart)
    expect(readArtifactChart(snapshot)).toEqual(chart)
    expect(snapshot.series.map(series => series.shape)).toEqual([ArtifactChartShape.UNSPECIFIED, ArtifactChartShape.AREA])
  })

  it('distinguishes an omitted bubble radius from zero through extraction and snapshot', () => {
    const chart = chartResultFromSpec(JSON.stringify({
      type: 'bubble',
      data: {
        datasets: [
          {
            data: [
              { x: 1, y: 2 },
              { x: 3, y: 4, r: 0 },
            ],
          },
        ],
      },
    }))
    const result = readArtifactChart(snapshotChart(chart))
    expect(result.series[0]?.points).toEqual([
      { x: 1, y: 2 },
      { x: 3, y: 4, r: 0 },
    ])
  })

  it.each(['scatter', 'bubble'])('saves an empty %s dataset as coordinates', (shape) => {
    const chart = chartResultFromSpec(JSON.stringify({
      type: shape,
      data: {
        datasets: [
          { data: [] },
        ],
      },
    }))
    expect(snapshotChart(chart).series[0]?.data).toMatchObject({
      case: 'points',
      value: { points: [] },
    })
  })

  it('omits unused radius from a scatter series inside a mixed chart', () => {
    const chart = chartResultFromSpec(JSON.stringify({
      type: 'bubble',
      data: {
        datasets: [
          {
            data: [
              { x: 3, y: 4, r: 0 },
            ],
          },
          {
            type: 'scatter',
            data: [
              { x: 1, y: 2, r: 10 },
            ],
          },
        ],
      },
    }))
    const saved = readArtifactChart(snapshotChart(chart))
    expect(saved.series[0]?.points).toEqual([
      { x: 3, y: 4, r: 0 },
    ])
    expect(saved.series[1]?.points).toEqual([
      { x: 1, y: 2 },
    ])
  })

  it.each([
    {},
    { error: 'Unavailable' },
    { truncated: true },
  ])(
    'round-trips an empty chart with metadata %j',
    metadata => expect(readArtifactChart(snapshotChart({
      shape: 'line',
      labels: [],
      series: [],
      ...metadata,
    })))
      .toEqual({
        shape: 'line',
        labels: [],
        series: [],
        ...metadata,
      }),
  )
})
