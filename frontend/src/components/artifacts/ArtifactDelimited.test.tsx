import { create, toBinary } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { MarkdownSegmentList } from '~/components/chat/MarkdownSegmentList'
import { ArtifactAddressSchema, ArtifactKind, DiscoveredArtifactRevisionSchema, GetArtifactResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { deferred, flush } from '~/test-support/async'
import { ArtifactDelimited, ArtifactDelimitedTable } from './ArtifactDelimited'

afterEach(() => vi.restoreAllMocks())

describe('ArtifactDelimited', () => {
  it('keeps selected fence text mounted through discovery and the table read', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'selected-csv', revisionId: 'first' },
      source: {
        reference: { case: 'messageId', value: 'reply' },
      },
    })
    const table = create(ArtifactReportTableSchema, {
      id: 'table',
      title: 'Timings',
      columns: [
        { id: 'job', label: 'Job' },
      ],
      rows: [
        {
          id: 'row-1',
          cells: [
            {
              value: { case: 'text', value: 'Package' },
            },
          ],
        },
      ],
    })
    const bytes = toBinary(ArtifactReportTableSchema, table)
    const response = create(GetArtifactResponseSchema, {
      revision: {
        address,
        kind: ArtifactKind.CSV,
        sha256: sha256(new TextEncoder().encode('Job,Seconds')),
        sourceSize: 11n,
      },
      totalSize: BigInt(bytes.length),
      representationSha256: sha256(bytes),
      chunk: bytes,
    })
    const pending = deferred<typeof response>()
    const get = vi.spyOn(workerArtifact, 'getArtifact').mockReturnValue(pending.promise)
    const [observed, setObserved] = createSignal(false)
    const [selecting, setSelecting] = createSignal(true)
    const discovery = create(DiscoveredArtifactRevisionSchema, {
      result: { case: 'revision', value: response.revision! },
    })
    render(() => (
      <MarkdownSegmentList
        blockKeyPrefix="reply"
        segments={[
          {
            kind: 'table',
            sourceHtml: '<pre>Job,Seconds</pre>',
            artifact: {
              kind: 'csv',
              startByte: 0,
              endByte: 11,
              source: 'Job,Seconds',
            },
          },
        ]}
        context={{
          textSelectionActive: selecting,
          artifact: {
            workerId: 'worker',
            workspaceId: 'workspace',
            messageId: 'reply',
            messageSeq: 1n,
            visible: () => true,
            lookup: () => observed()
              ? discovery
              : undefined,
            failed: () => false,
            retry: vi.fn(),
          },
        }}
      />
    ))
    const original = screen.getByText('Job,Seconds')
    const range = document.createRange()
    range.selectNodeContents(original)
    const selection = document.getSelection()!
    selection.addRange(range)
    try {
      setObserved(true)
      await waitFor(() => expect(get).toHaveBeenCalledOnce())
      pending.resolve(response)
      await flush()
      expect(screen.getByText('Job,Seconds')).toBe(original)
      expect(selection.toString()).toBe('Job,Seconds')
    }
    finally {
      selection.removeAllRanges()
      setSelecting(false)
    }
    expect(await screen.findByRole('table', { name: 'Timings' })).toBeVisible()
    const cell = screen.getByRole('cell', { name: 'Package' })
    setSelecting(true)
    setSelecting(false)
    expect(screen.getByRole('cell', { name: 'Package' })).toBe(cell)
  })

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
