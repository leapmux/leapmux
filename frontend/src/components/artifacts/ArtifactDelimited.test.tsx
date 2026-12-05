import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactDelimited, ArtifactDelimitedTable } from './ArtifactDelimited'

afterEach(() => vi.restoreAllMocks())

describe('ArtifactDelimited', () => {
  it('keeps the original code and offers retry when the verified projection is unavailable', async () => {
    vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValueOnce(new Error('Projection unavailable'))
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'original', revisionId: 'revision' },
      source: {
        reference: { case: 'messageId', value: 'reply' },
      },
    })
    render(() => (
      <ArtifactDelimited
        workerId="worker"
        address={address}
        visible
        fallback={<pre>Job,Seconds</pre>}
      />
    ))
    expect(await screen.findByRole('status')).toHaveTextContent('The table preview is unavailable.')
    expect(screen.getByText('Job,Seconds')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
  })
})

describe('ArtifactDelimitedTable', () => {
  it('keeps a sort for one revision across inline and expanded remounts', () => {
    const table = create(ArtifactReportTableSchema, {
      id: 'data',
      columns: [
        { id: 'source', label: 'Source' },
      ],
      rows: [
        {
          id: 'row-1',
          cells: [
            {
              value: { case: 'text', value: 'second' },
            },
          ],
        },
        {
          id: 'row-2',
          cells: [
            {
              value: { case: 'text', value: 'first' },
            },
          ],
        },
      ],
    })
    const inline = render(() => <ArtifactDelimitedTable table={table} workerId="worker" revisionId="csv" />)
    fireEvent.click(screen.getByRole('button', { name: 'Source' }))
    expect(screen.getAllByRole('cell').map(cell => cell.textContent)).toEqual(['first', 'second'])
    inline.unmount()

    const reader = render(() => <ArtifactDelimitedTable table={table} workerId="worker" revisionId="csv" />)
    expect(screen.getByRole('columnheader', { name: 'Source' })).toHaveAttribute('aria-sort', 'ascending')
    expect(screen.getAllByRole('cell').map(cell => cell.textContent)).toEqual(['first', 'second'])
    reader.unmount()

    render(() => <ArtifactDelimitedTable table={table} workerId="worker" revisionId="other-csv" />)
    expect(screen.getAllByRole('cell').map(cell => cell.textContent)).toEqual(['second', 'first'])
  })
})
