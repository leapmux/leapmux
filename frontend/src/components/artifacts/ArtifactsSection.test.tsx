import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import {
  ArtifactKind,
  ArtifactListScope,
  ArtifactSummarySchema,
  HideArtifactResponseSchema,
  ListArtifactsResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import * as clipboard from '~/lib/clipboard'
import * as systemInfo from '~/lib/systemInfo'
import { ArtifactsSection } from './ArtifactsSection'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('ArtifactsSection', () => {
  it('lists artifacts, filters by kind/scope, opens, copies link, reveals origin, and hides with Undo toast', async () => {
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
    const infoSpy = vi.spyOn(toast, 'showInfoToast').mockImplementation(() => {})
    vi.spyOn(systemInfo, 'browserLinkOrigin').mockReturnValue('https://hub.example.test')
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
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

    // Row actions menu: Open, Back to message, Copy revision link, and Hide.
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Open' }))
    expect(onOpenArtifact).toHaveBeenCalledTimes(2)

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Back to message' }))
    expect(onRevealOrigin).toHaveBeenCalledWith('worker-1', 'ag-1', 4n, 'm-1')

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy revision link' }))
    await waitFor(() => expect(copySpy).toHaveBeenCalledOnce())
    expect(infoSpy).toHaveBeenCalledWith('Revision link copied.')

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Hide' }))
    await waitFor(() => expect(hideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }, undefined))
    await waitFor(() => expect(notifSpy).toHaveBeenCalledOnce())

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

  it('handles search, kind dropdown menu, cursor Load more, error Retry, empty workspace scope, and archived mode', async () => {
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

    render(() => (
      <ArtifactsSection
        workerId="worker-1"
        workspaceId="ws-1"
        workspaceAgentIds={['ag-1']}
        workspaceArchived
      />
    ))

    // Initial error renders status message; Retry button recovers.
    await screen.findByText('Could not load artifacts.')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByRole('button', { name: /^First Diagram/u })

    // Archived workspace omits Hide from the row actions menu.
    fireEvent.click(screen.getByRole('button', { name: 'Actions for First Diagram' }))
    expect(screen.queryByRole('menuitem', { name: 'Hide' })).toBeNull()

    // Cursor Load more appends the next page without dropping page 1.
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByRole('button', { name: /^Second Diagram/u })
    expect(screen.getByRole('button', { name: /^First Diagram/u })).toBeVisible()
    expect(listSpy).toHaveBeenCalledWith('worker-1', expect.objectContaining({ cursor: 'cursor-2' }), expect.any(Object))

    // Kind dropdown menu (never native <select>) forwards ArtifactKind.SVG.
    fireEvent.click(screen.getByRole('button', { name: 'Filter by kind' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'SVG' }))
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
    fireEvent.click(screen.getByRole('button', { name: 'Filter by kind' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'All kinds' }))
    fireEvent.input(searchBox, {
      target: {
        value: '',
      },
    })
    await screen.findByText('No artifacts yet.')
  })

  it('sends explicit SCOPED list request when Workspace scope has no agents or directories', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [],
      nextCursor: '',
    }))

    render(() => (
      <ArtifactsSection
        workerId="worker-1"
        workspaceId="ws-empty"
        workspaceAgentIds={[]}
        workspaceWorkingDirs={[]}
      />
    ))

    await waitFor(() => expect(listSpy).toHaveBeenCalledOnce())
    expect(listSpy).toHaveBeenCalledWith('worker-1', expect.objectContaining({
      scope: ArtifactListScope.SCOPED,
      agentIds: [],
      workingDirs: [],
    }), expect.anything())
    await screen.findByText('No artifacts yet.')

    // Switching to All scope queries with ArtifactListScope.ALL.
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await waitFor(() => expect(listSpy).toHaveBeenCalledTimes(2))
    expect(listSpy).toHaveBeenLastCalledWith('worker-1', expect.objectContaining({
      scope: ArtifactListScope.ALL,
      agentIds: [],
      workingDirs: [],
    }), expect.anything())
  })
})
