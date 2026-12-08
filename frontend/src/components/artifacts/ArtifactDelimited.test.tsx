import { create, toBinary } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { MarkdownSegmentList } from '~/components/chat/MarkdownSegmentList'
import { ArtifactAddressSchema, ArtifactKind, ArtifactRepresentation, DiscoveredArtifactRevisionSchema, GetArtifactResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactDelimited, ArtifactDelimitedTable } from './ArtifactDelimited'

afterEach(() => vi.restoreAllMocks())

describe('ArtifactDelimited', () => {
  it('renders inline CSV immediately without a Worker RPC and keeps selected cells mounted', () => {
    const get = vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('unexpected Worker read'))
    const [observed, setObserved] = createSignal(false)
    const [selecting, setSelecting] = createSignal(false)
    const discovery = create(DiscoveredArtifactRevisionSchema, {
      blockLocator: 'md:v1:0:0:24',
      result: {
        case: 'view',
        value: {
          revision: {
            ref: { artifactId: 'selected-csv', revisionId: 'first' },
            title: 'CSV table',
            kind: ArtifactKind.CSV,
            ordinal: 1n,
          },
          source: {
            reference: { case: 'messageId', value: 'reply' },
          },
        },
      },
    })
    render(() => (
      <MarkdownSegmentList
        blockKeyPrefix="reply"
        segments={[
          {
            kind: 'table',
            sourceHtml: '<pre>Job,Seconds\nPackage,0042</pre>',
            artifact: {
              kind: 'csv',
              startByte: 0,
              endByte: 24,
              source: 'Job,Seconds\nPackage,0042',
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
            canSave: () => true,
            save: vi.fn(),
            failed: () => false,
            retry: vi.fn(),
          },
        }}
      />
    ))
    const cell = screen.getByRole('cell', { name: '0042' })
    expect(cell).toBeVisible()
    expect(get).not.toHaveBeenCalled()
    setSelecting(true)
    setObserved(true)
    setSelecting(false)
    expect(screen.getByRole('cell', { name: '0042' })).toBe(cell)
  })

  it('keeps the original code and offers retry when the remote projection is unavailable', async () => {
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

  it('holds an async remote table swap while a DOM text selection is active and applies it once released', async () => {
    let resolveRemote!: (response: ReturnType<typeof create<typeof GetArtifactResponseSchema>>) => void
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(() => new Promise((resolve) => {
      resolveRemote = resolve
    }))
    const [held, setHeld] = createSignal(true)
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'held-csv', revisionId: 'rev-held' },
      source: {
        reference: { case: 'messageId', value: 'reply-held' },
      },
    })
    render(() => (
      <ArtifactDelimited
        workerId="worker"
        address={address}
        visible
        displayHeld={held()}
        fallback={<pre data-testid="held-fallback">Job,Seconds</pre>}
      />
    ))

    const fallback = screen.getByTestId('held-fallback')
    const textNode = fallback.firstChild!
    const range = document.createRange()
    range.setStart(textNode, 0)
    range.setEnd(textNode, 3)
    const selection = globalThis.getSelection()!
    selection.removeAllRanges()
    selection.addRange(range)

    const remoteTable = create(ArtifactReportTableSchema, {
      id: 'remote',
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
    const bytes = toBinary(ArtifactReportTableSchema, remoteTable)
    resolveRemote(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: 'held-csv', revisionId: 'rev-held' },
          title: 'CSV table',
          kind: ArtifactKind.CSV,
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: {
          reference: { case: 'messageId', value: 'reply-held' },
        },
      },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.DELIMITED_TABLE,
    }))

    await Promise.resolve()
    await Promise.resolve()
    // Fallback and active DOM Range remain intact while displayHeld is true.
    expect(screen.getByTestId('held-fallback')).toBe(fallback)
    expect(selection.toString()).toBe('Job')
    expect(screen.queryByRole('cell', { name: 'Package' })).toBeNull()

    selection.removeAllRanges()
    setHeld(false)
    await waitFor(() => expect(screen.getByRole('cell', { name: 'Package' })).toBeVisible())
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

  it('caps tall inline tables to 12 rows without a vertical scrollbar and toggles all rows on click', () => {
    const table = create(ArtifactReportTableSchema, {
      id: 'long-data',
      columns: [
        { id: 'name', label: 'Name' },
      ],
      rows: Array.from({ length: 16 }, (_, i) => ({
        id: `row-${i + 1}`,
        cells: [
          {
            value: { case: 'text' as const, value: `Item ${i + 1}` },
          },
        ],
      })),
    })

    render(() => <ArtifactDelimitedTable table={table} workerId="worker" revisionId="long-csv" inline />)
    expect(screen.getAllByRole('row')).toHaveLength(13) // 1 header + 12 body rows
    const expandButton = screen.getByRole('button', { name: 'Show all 16 rows' })
    fireEvent.click(expandButton)
    expect(screen.getAllByRole('row')).toHaveLength(17) // 1 header + 16 body rows

    fireEvent.click(screen.getByRole('button', { name: 'Show fewer rows' }))
    expect(screen.getAllByRole('row')).toHaveLength(13)
  })
})
