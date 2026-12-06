import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import {
  ArtifactKind,
  ArtifactSummarySchema,
  HideArtifactResponseSchema,
  ListArtifactsResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { clearArtifactCatalogCache } from './artifactCatalog'
import { ArtifactsLibraryTabView } from './ArtifactsLibraryTabView'

function summary(opts: {
  id: string
  title: string
  kind: ArtifactKind
  ordinal?: bigint
  size?: bigint
  createdAt?: string
  hidden?: boolean
  sourcePath?: string
}) {
  return create(ArtifactSummarySchema, {
    latest: {
      revision: {
        ref: { artifactId: opts.id, revisionId: `${opts.id}-r1` },
        title: opts.title,
        kind: opts.kind,
        ordinal: opts.ordinal ?? 1n,
        sourceSize: opts.size ?? 100n,
        createdAt: opts.createdAt ?? '2026-01-01T00:00:00Z',
      },
      source: {
        reference: { case: 'library', value: true },
      },
    },
    revisionCount: opts.ordinal ?? 1n,
    hidden: opts.hidden ?? false,
    sourcePath: opts.sourcePath ?? '',
  })
}

afterEach(() => {
  clearArtifactCatalogCache()
  vi.restoreAllMocks()
})

describe('ArtifactsLibraryTabView', () => {
  it('loads, filters, sorts, multi-selects, batch-hides with Undo, and paginates', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          summary({
            id: 'a1',
            title: 'Alpha Plan',
            kind: ArtifactKind.MARKDOWN,
            size: 500n,
            createdAt: '2026-01-02T00:00:00Z',
          }),
          summary({
            id: 'a2',
            title: 'Beta Diagram',
            kind: ArtifactKind.SVG,
            size: 1200n,
            createdAt: '2026-01-01T00:00:00Z',
          }),
        ],
        nextCursor: 'next-1',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          summary({
            id: 'a3',
            title: 'Gamma Spec',
            kind: ArtifactKind.PDF,
            size: 3000n,
            createdAt: '2025-12-31T00:00:00Z',
          }),
        ],
        nextCursor: '',
      }))
      .mockResolvedValue(create(ListArtifactsResponseSchema, { artifacts: [], nextCursor: '' }))

    const hideSpy = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema, {}))
    const unhideSpy = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema, {}))
    const notifSpy = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    const onOpenArtifact = vi.fn()

    render(() => (
      <ArtifactsLibraryTabView
        workerId="worker-1"
        workspaceId="ws-1"
        workspaceAgentIds={['agent-1']}
        workspaceWorkingDirs={['/repo']}
        visible
        onOpenArtifact={onOpenArtifact}
      />
    ))

    await screen.findByRole('button', { name: 'Alpha Plan' })
    expect(screen.getByRole('button', { name: 'Beta Diagram' })).toBeVisible()

    // Pagination via Load more.
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByRole('button', { name: 'Gamma Spec' })
    expect(listSpy).toHaveBeenCalledTimes(2)

    // Sort by Title ascending -> descending.
    fireEvent.click(screen.getByRole('button', { name: 'Title' }))
    let rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Alpha Plan')
    fireEvent.click(screen.getByRole('button', { name: 'Title' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Gamma Spec')

    // Open an artifact directly.
    fireEvent.click(screen.getByRole('button', { name: 'Alpha Plan' }))
    expect(onOpenArtifact).toHaveBeenCalledOnce()

    // Multi-select via Shift-click across rows and batch soft-hide.
    fireEvent.click(rows[0]!)
    fireEvent.click(rows[1]!, { shiftKey: true })
    expect(screen.getByText('2 selected')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Hide selected' }))

    await waitFor(() => expect(hideSpy).toHaveBeenCalledTimes(2))
    expect(notifSpy).toHaveBeenCalledOnce()

    // Trigger Undo from the toast.
    notifSpy.mock.calls[0]![0].destination!.open()
    await waitFor(() => expect(unhideSpy).toHaveBeenCalledTimes(2))

    // Switch scope to All on worker and toggle Show hidden.
    fireEvent.click(screen.getByRole('radio', { name: 'All on worker' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show hidden' }))
    await waitFor(() => {
      const lastCall = listSpy.mock.calls.at(-1)?.[1]
      expect(lastCall?.includeHidden).toBe(true)
      expect(lastCall?.agentIds).toEqual([])
    })
  })

  it('shows error state and Retry when ListArtifacts fails', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, { artifacts: [], nextCursor: '' }))

    render(() => (
      <ArtifactsLibraryTabView
        workerId="worker-1"
        workspaceId="ws-1"
        visible
        onOpenArtifact={vi.fn()}
      />
    ))

    await screen.findByRole('alert')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(listSpy).toHaveBeenCalledTimes(2))
  })
})
