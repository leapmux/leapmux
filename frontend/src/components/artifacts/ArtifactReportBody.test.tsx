import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it } from 'vitest'
import { ArtifactChartShape, ArtifactReportSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactReportBody } from './ArtifactReportBody'
import { artifactViewState } from './artifactViewState'

afterEach(cleanup)

describe('ArtifactReportBody', () => {
  it('keeps a linked chart and its source table on the same keyboard selection', () => {
    const report = create(ArtifactReportSchema, {
      version: 1,
      title: 'CI queue',
      tables: [
        {
          id: 'timings',
          title: 'Queue timings',
          columns: [
            { id: 'step', label: 'Step' },
            { id: 'seconds', label: 'Seconds' },
          ],
          rows: [
            {
              id: 'r1',
              cells: [
                {
                  value: { case: 'text', value: 'Queued' },
                },
                {
                  value: { case: 'number', value: 12 },
                },
              ],
            },
            {
              id: 'r2',
              cells: [
                {
                  value: { case: 'text', value: 'Running' },
                },
                {
                  value: { case: 'number', value: 5 },
                },
              ],
            },
          ],
        },
      ],
      blocks: [
        {
          id: 'bar',
          title: 'Wait time',
          body: {
            case: 'chart',
            value: {
              source: {
                case: 'table',
                value: {
                  tableId: 'timings',
                  labelColumnId: 'step',
                  seriesColumnIds: ['seconds'],
                  shape: ArtifactChartShape.BAR,
                },
              },
            },
          },
        },
      ],
    })
    const view = artifactViewState('chart-test', 'keyboard-link')
    render(() => <ArtifactReportBody report={report} revisionOrdinal={2n} visible view={view} />)
    fireEvent.click(screen.getByText('Chart data'))
    const chart = screen.getByRole('group', { name: /Wait time\. Use the arrow keys/u })
    expect(chart).toHaveAttribute('tabindex', '0')
    fireEvent.keyDown(chart, { key: 'End' })
    expect(chart).toHaveAccessibleName('Wait time. Selected Running.')
    expect(screen.getByRole('button', { name: 'Running' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('button', { name: 'Queued' }))
    expect(chart).toHaveAccessibleName('Wait time. Selected Queued.')
    expect(screen.getByRole('button', { name: 'Running' })).toHaveAttribute('aria-pressed', 'false')
  })
})
