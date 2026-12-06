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
import { ArtifactsSection } from './ArtifactsSection'

afterEach(() => {
  clearArtifactCatalogCache()
  vi.restoreAllMocks()
})

describe('ArtifactsSection', () => {
  it('lists artifacts, filters by kind/scope, opens on click, and hides with Undo toast', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [
        create(ArtifactSummarySchema, {
          latest: {
            revision: {
              ref: { artifactId: 'a1', revisionId: 'r1' },
              title: 'Design Spec',
              kind: ArtifactKind.MARKDOWN,
              ordinal: 2n,
              createdAt: '2026-01-01T00:00:00Z',
            },
            source: {
              reference: { case: 'library', value: true },
            },
            origin: { agentId: 'ag-1', messageId: 'm-1', messageSeq: 4n },
          },
          revisionCount: 2n,
        }),
      ],
      nextCursor: '',
    }))
    const hideSpy = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema, {}))
    const unhideSpy = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema, {}))
    const notifSpy = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    const onOpenArtifact = vi.fn()
    const onRevealOrigin = vi.fn()

    render(() => (
      <ArtifactsSection
        workerId="worker-1"
        workspaceId="ws-1"
        workspaceAgentIds={['ag-1']}
        workspaceWorkingDirs={['/repo']}
        onOpenArtifact={onOpenArtifact}
        onRevealOrigin={onRevealOrigin}
      />
    ))

    const rowBtn = await screen.findByRole('button', { name: /^Design Spec/u })
    fireEvent.click(rowBtn)
    expect(onOpenArtifact).toHaveBeenCalledOnce()

    // Row actions menu: Back to message + Hide.
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Back to message' }))
    expect(onRevealOrigin).toHaveBeenCalledWith('worker-1', 'ag-1', 4n, 'm-1')

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Hide' }))
    await waitFor(() => expect(hideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }, undefined))
    expect(notifSpy).toHaveBeenCalledOnce()

    // Trigger Undo from the toast and verify UnhideArtifact fires.
    notifSpy.mock.calls[0]![0].destination!.open()
    await waitFor(() => expect(unhideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }, undefined))

    // Switch scope to All.
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await waitFor(() => {
      const last = listSpy.mock.calls.at(-1)?.[1]
      expect(last?.agentIds).toEqual([])
      expect(last?.workingDirs).toEqual([])
    })
  })

  it('handles search, kind filter, cursor Load more, error recovery via ref handle, and archived read-only mode', async () => {
    const firstItem = create(ArtifactSummarySchema, {
      latest: {
        revision: {
          ref: { artifactId: 'a1', revisionId: 'r1' },
          title: 'First Diagram',
          kind: ArtifactKind.SVG,
          ordinal: 1n,
          createdAt: '2026-01-01T00:00:00Z',
        },
        source: {
          reference: { case: 'library', value: true },
        },
      },
      revisionCount: 1n,
    })
    const secondItem = create(ArtifactSummarySchema, {
      latest: {
        revision: {
          ref: { artifactId: 'a2', revisionId: 'r2' },
          title: 'Second Diagram',
          kind: ArtifactKind.SVG,
          ordinal: 1n,
          createdAt: '2026-01-01T00:00:00Z',
        },
        source: {
          reference: { case: 'library', value: true },
        },
      },
      revisionCount: 1n,
    })

    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [firstItem],
        nextCursor: 'cursor-2',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [secondItem],
        nextCursor: '',
      }))
      .mockResolvedValue(create(ListArtifactsResponseSchema, {
        artifacts: [],
        nextCursor: '',
      }))

    let handle: { refresh: () => void } | undefined
    render(() => (
      <ArtifactsSection
        workerId="worker-1"
        workspaceId="ws-1"
        workspaceArchived
        ref={(h) => { handle = h }}
      />
    ))

    // Initial error renders status message; imperative refresh recovers.
    await screen.findByText('Could not load artifacts.')
    handle!.refresh()
    await screen.findByRole('button', { name: /^First Diagram/u })

    // Archived workspace omits Hide from the row actions menu.
    fireEvent.click(screen.getByRole('button', { name: 'Actions for First Diagram' }))
    expect(screen.queryByRole('menuitem', { name: 'Hide' })).toBeNull()

    // Cursor Load more appends the next page.
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByRole('button', { name: /^Second Diagram/u })
    expect(listSpy).toHaveBeenCalledWith('worker-1', expect.objectContaining({ cursor: 'cursor-2' }), expect.any(Object))

    // Kind dropdown forwards the selected ArtifactKind and search forwards query.
    const kindSelect = screen.getByRole('combobox', { name: 'Filter by kind' })
    fireEvent.change(kindSelect, {
      target: {
        value: String(ArtifactKind.SVG),
      },
    })
    await waitFor(() => {
      const last = listSpy.mock.calls.at(-1)?.[1]
      expect(last?.kinds).toEqual([ArtifactKind.SVG])
    })

    const searchBox = screen.getByRole('searchbox', { name: 'Search artifacts' })
    fireEvent.input(searchBox, {
      target: {
        value: 'missing-query',
      },
    })
    await waitFor(() => {
      const last = listSpy.mock.calls.at(-1)?.[1]
      expect(last?.query).toBe('missing-query')
    })
    await screen.findByText('No matching artifacts.')

    // Clearing filters with an empty list shows the default empty state.
    fireEvent.change(kindSelect, {
      target: {
        value: String(ArtifactKind.UNSPECIFIED),
      },
    })
    fireEvent.input(searchBox, {
      target: {
        value: '',
      },
    })
    await screen.findByText('No artifacts yet.')
  })
})
