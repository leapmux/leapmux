import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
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
import * as mobileLayout from '~/hooks/useIsMobileLayout'
import * as clipboard from '~/lib/clipboard'
import * as systemInfo from '~/lib/systemInfo'
import { hoverForTooltip, stubClipped, stubFitting, unhoverTooltip } from '~/test-support/clipStub'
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
  originAgentId?: string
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
      ...(opts.originAgentId
        ? {
            origin: {
              agentId: opts.originAgentId,
              messageId: `msg-${opts.id}`,
              messageSeq: 7n,
            },
          }
        : {}),
    },
    revisionCount: opts.ordinal ?? 1n,
    hidden: opts.hidden ?? false,
    sourcePath: opts.sourcePath ?? '',
  })
}

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('ArtifactsLibraryTabView', () => {
  for (const mobile of [true, false]) {
    it.each([true, false])(`refreshes Library metadata in the ${mobile ? 'card' : 'table'} with multiple Workers %s`, async (multiple) => {
      expect(vi.isFakeTimers()).toBe(false)
      vi.useFakeTimers()
      vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(() => mobile)
      const host = 'trustin-macbook.local'
      const workers = [
        { workerId: 'w1', workerName: host },
        ...multiple
          ? [
              { workerId: 'w2' },
            ]
          : [],
      ]
      const kind = ArtifactKind.MARKDOWN
      const dated = summary({
        id: 'dated',
        title: 'Plan',
        kind,
        createdAt: new Date(Date.now() - 10000).toISOString(),
        size: 1536n,
      })
      const missing = summary({
        id: 'empty',
        title: 'Notes',
        kind,
        createdAt: '',
        size: 0n,
      })
      const invalid = summary({
        id: 'bad',
        title: 'Archive',
        kind,
        createdAt: 'invalid',
        // Converting to Number would round this up to the half-tenth boundary.
        size: (1n << 62n) + 3n * (1024n ** 4n) / 4n - 1n,
      })
      const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async workerId => create(ListArtifactsResponseSchema, {
        artifacts: workerId === 'w1'
          ? [dated, missing]
          : [invalid],
      }))
      const { unmount, container } = render(() => (
        <ArtifactsLibraryTabView workers={workers} workspaceId="ws" visible onOpenArtifact={vi.fn()} />
      ))
      try {
        await vi.advanceTimersByTimeAsync(0)
        const attr = mobile ? 'data-artifact-mobile-row' : 'data-artifact-row'
        const row = (id: string) => container.querySelector<HTMLElement>(`[${attr}="${id}"]`)!
        const rows = () => Array.from(container.querySelectorAll(`[${attr}]`), el => el.getAttribute(attr))
        const order = rows()
        const plan = row('dated')
        expect(plan).toBeTruthy()
        expect(Boolean(screen.queryByRole('button', { name: 'Filter by worker' }))).toBe(multiple)
        expect(Boolean(screen.queryByRole('columnheader', { name: /Worker/u }))).toBe(!mobile && multiple)
        expect(Boolean(within(plan).queryByText(host))).toBe(multiple)
        if (multiple) {
          const short = within(row('bad')).getByText('w2')
          expect(short).toBeVisible()
          const label = within(plan).getByText(host)
          if (!mobile)
            expect(within(plan).getByRole('cell', { name: host })).toBeVisible()
          stubFitting(short)
          expect(hoverForTooltip(short)).toBeNull()
          unhoverTooltip(short)
          stubClipped(label)
          if (mobile)
            expect(hoverForTooltip(label)).toBeNull()
          else
            expect(hoverForTooltip(label)?.textContent).toBe(host)
          unhoverTooltip(label)
          stubFitting(label)
          expect(hoverForTooltip(label)).toBeNull()
          unhoverTooltip(label)
        }
        const checkbox = within(plan).queryByRole('checkbox')
        if (!mobile)
          fireEvent.click(checkbox!)
        for (const id of multiple
          ? ['empty', 'bad']
          : ['empty']) {
          const fallback = within(row(id)).getByText('—')
          expect(fallback.querySelector('svg')).toBeNull()
        }
        expect(within(row('empty')).getByText('0 B')).toBeVisible()
        if (multiple)
          expect(within(row('bad')).getByText('4194304.7 TiB')).toBeVisible()
        const time = within(plan).getByText('10s')
        expect(time.querySelectorAll('svg')).toHaveLength(1)
        expect(plan.querySelector('[data-widest-age]')).toBeNull()
        expect(within(plan).getByText('1.5 KiB')).toBeVisible()
        await vi.advanceTimersByTimeAsync(15000)
        expect(within(plan).getByText('25s')).toBeVisible()
        expect(list).toHaveBeenCalledTimes(workers.length)
        expect(rows()).toEqual(order)
        if (!mobile)
          expect(checkbox).toBeChecked()
      }
      finally {
        unmount()
      }
    })
  }

  it('loads, filters, sorts all 6 columns, multi-selects, batch-hides/restores with Undo, and handles row actions', async () => {
    const alpha = summary({
      id: 'a1',
      title: 'Alpha Plan',
      kind: ArtifactKind.MARKDOWN,
      ordinal: 2n,
      size: 500n,
      createdAt: '2026-01-02T00:00:00Z',
      sourcePath: '/repo/z-plan.md',
      originAgentId: 'agent-1',
    })
    const betaHidden = summary({
      id: 'a2',
      title: 'Beta Diagram',
      kind: ArtifactKind.SVG,
      ordinal: 5n,
      size: 1024n ** 2n - 1n,
      createdAt: '2026-01-01T00:00:00Z',
      hidden: true,
    })
    const gamma = summary({
      id: 'a3',
      title: 'Gamma Spec',
      kind: ArtifactKind.PDF,
      ordinal: 1n,
      size: 1024n ** 2n,
      createdAt: '2025-12-31T00:00:00Z',
      sourcePath: '/repo/a-spec.pdf',
    })
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [alpha, betaHidden],
        nextCursor: 'next-1',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [gamma],
        nextCursor: '',
      }))
      .mockResolvedValue(create(ListArtifactsResponseSchema, {
        artifacts: [alpha, betaHidden, gamma],
        nextCursor: '',
      }))

    const hideSpy = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema, {}))
    const unhideSpy = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema, {}))
    const notifSpy = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    const infoSpy = vi.spyOn(toast, 'showInfoToast').mockImplementation(() => () => {})
    vi.spyOn(systemInfo, 'browserLinkOrigin').mockReturnValue('https://hub.example.test')
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    const onOpenArtifact = vi.fn()
    const onOpenArtifactAsChild = vi.fn()
    const onRevealOrigin = vi.fn()

    render(() => (
      <ArtifactsLibraryTabView
        workers={[
          {
            workerId: 'worker-1',
            agentIds: ['agent-1'],
            workingDirs: ['/repo'],
          },
        ]}
        workspaceId="ws-1"
        visible
        onOpenArtifact={onOpenArtifact}
        onOpenArtifactAsChild={onOpenArtifactAsChild}
        onRevealOrigin={onRevealOrigin}
      />
    ))

    await screen.findByRole('button', { name: 'Alpha Plan' })
    expect(screen.getByRole('button', { name: 'Beta Diagram' })).toBeVisible()
    expect(screen.getByText('Hidden')).toBeVisible()
    expect(screen.getByText('Hidden')).toHaveClass('badge')
    expect(screen.getByText('Hidden')).toHaveAttribute('data-variant', 'secondary')

    // Pagination via Load more retains page 1.
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByRole('button', { name: 'Gamma Spec' })
    expect(screen.getByRole('button', { name: 'Alpha Plan' })).toBeVisible()
    expect(listSpy).toHaveBeenCalledTimes(2)

    // Sort across all 6 columns (ascending & descending): Title, Kind, Version, Source, Size, Updated.
    fireEvent.click(screen.getByRole('button', { name: 'Title' }))
    let rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Alpha Plan')
    fireEvent.click(screen.getByRole('button', { name: 'Title' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Gamma Spec')

    fireEvent.click(screen.getByRole('button', { name: 'Kind' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Alpha Plan')
    fireEvent.click(screen.getByRole('button', { name: 'Kind' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Beta Diagram')

    fireEvent.click(screen.getByRole('button', { name: 'Version' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Beta Diagram')
    fireEvent.click(screen.getByRole('button', { name: 'Version' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Gamma Spec')

    fireEvent.click(screen.getByRole('button', { name: 'Source' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Gamma Spec')
    fireEvent.click(screen.getByRole('button', { name: 'Source' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Beta Diagram')

    fireEvent.click(screen.getByRole('button', { name: 'Size' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Gamma Spec')
    expect(rows[0]).toHaveTextContent('1.0 MiB')
    expect(rows[1]).toHaveTextContent('1024.0 KiB')
    fireEvent.click(screen.getByRole('button', { name: 'Size' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Alpha Plan')

    fireEvent.click(screen.getByRole('button', { name: 'Updated' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Alpha Plan')
    fireEvent.click(screen.getByRole('button', { name: 'Updated' }))
    rows = screen.getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Gamma Spec')

    // Secondary row actions: Open, Open as child tab…, Back to message, Copy revision link, single-row Hide/Restore.
    fireEvent.click(screen.getByRole('button', { name: 'Alpha Plan' }))
    expect(onOpenArtifact).toHaveBeenCalledWith('worker-1', expect.anything(), 'Alpha Plan')

    fireEvent.click(screen.getAllByRole('button', { name: 'Open as child tab…' })[0]!)
    expect(onOpenArtifactAsChild).toHaveBeenCalledOnce()

    fireEvent.click(screen.getByRole('button', { name: 'Back to message' }))
    expect(onRevealOrigin).toHaveBeenCalledWith('worker-1', 'agent-1', 7n, 'msg-a1')

    fireEvent.click(screen.getAllByRole('button', { name: 'Copy revision link' })[0]!)
    await waitFor(() => expect(copySpy).toHaveBeenCalledOnce())
    expect(infoSpy).toHaveBeenCalledWith('Revision link copied.')

    // Plain click selects 1, Cmd/Ctrl-click adds a second, Clear resets, Shift-click selects range (all 3 rows).
    fireEvent.click(rows[0]!)
    expect(screen.getByText('1 selected')).toBeVisible()
    fireEvent.click(rows[2]!, { metaKey: true })
    expect(screen.getByText('2 selected')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))
    expect(screen.queryByText('2 selected')).toBeNull()

    fireEvent.click(rows[0]!)
    fireEvent.click(rows[2]!, { shiftKey: true })
    expect(screen.getByText('3 selected')).toBeVisible()
    // Batch Restore selected for hidden Beta Diagram (a2) clears selection when done.
    fireEvent.click(screen.getByRole('button', { name: 'Restore selected' }))
    await waitFor(() => expect(unhideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a2' }, undefined))
    await waitFor(() => expect(screen.queryByText('3 selected')).toBeNull())

    // Re-select all 3 rows and batch Hide selected for non-hidden (a1, a3).
    rows = screen.getAllByRole('row').slice(1)
    fireEvent.click(rows[0]!)
    fireEvent.click(rows[2]!, { shiftKey: true })
    expect(screen.getByText('3 selected')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Hide selected' }))
    await waitFor(() => expect(hideSpy).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(notifSpy).toHaveBeenCalledOnce())

    // Trigger Undo from the toast.
    notifSpy.mock.calls[0]![0].destination!.run()
    await waitFor(() => expect(unhideSpy).toHaveBeenCalledTimes(3))

    // Refresh button triggers a fresh fetch.
    const countBeforeRefresh = listSpy.mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: 'Refresh artifacts' }))
    await waitFor(() => expect(listSpy.mock.calls.length).toBeGreaterThan(countBeforeRefresh))

    // Search query and Kind dropdown menu forward exact ListArtifacts parameters.
    fireEvent.input(screen.getByRole('searchbox', { name: 'Search artifacts' }), {
      target: { value: 'Spec' },
    })
    await waitFor(() => {
      const lastCall = listSpy.mock.calls.at(-1)?.[1]
      expect(lastCall?.query).toBe('Spec')
    })
    listSpy.mockResolvedValueOnce(create(ListArtifactsResponseSchema, { artifacts: [], nextCursor: '' }))
    fireEvent.click(screen.getByRole('button', { name: 'Filter by kind' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'PDF' }))
    await waitFor(() => {
      const lastCall = listSpy.mock.calls.at(-1)?.[1]
      expect(lastCall?.kinds).toEqual([ArtifactKind.PDF])
    })
    await screen.findByText('No artifacts match the current filter.')

    // Switch scope to All on worker and toggle Show hidden.
    fireEvent.click(screen.getByRole('radio', { name: 'All on worker' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show hidden' }))
    await waitFor(() => {
      const lastCall = listSpy.mock.calls.at(-1)?.[1]
      expect(lastCall?.includeHidden).toBe(true)
      expect(lastCall?.agentIds).toEqual([])
    })
  })

  it('shows error state, Retry recovery, empty-library state, and hides mutating controls when workspaceArchived', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          summary({ id: 'a-arch', title: 'Archived Doc', kind: ArtifactKind.MARKDOWN }),
        ],
        nextCursor: '',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, { artifacts: [], nextCursor: '' }))

    render(() => (
      <ArtifactsLibraryTabView
        workers={[
          {
            workerId: 'worker-1',
            agentIds: ['ag-1'],
          },
        ]}
        workspaceId="ws-1"
        workspaceArchived
        visible
        onOpenArtifact={vi.fn()}
      />
    ))

    await screen.findByRole('alert')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByRole('button', { name: 'Archived Doc' })
    expect(screen.queryByRole('button', { name: 'Hide Archived Doc' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Refresh artifacts' }))
    await waitFor(() => expect(listSpy).toHaveBeenCalledTimes(3))
    await screen.findByText(/No artifacts saved yet\./u)
  })

  it('renders stacked mobile cards on narrow viewports, delegates archived clicks to onOpenArtifact, and shows offline message when no online worker exists', async () => {
    vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(() => true)
    const laptopItem = summary({ id: 'a-mob', title: 'Mobile Plan', kind: ArtifactKind.MARKDOWN })
    const serverItem = summary({ id: 'a-srv', title: 'Server Trace', kind: ArtifactKind.MARKDOWN })
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async workerId => create(ListArtifactsResponseSchema, {
      artifacts: [
        workerId === 'w-1'
          ? laptopItem
          : serverItem,
      ],
      nextCursor: '',
    }))
    const onOpenArtifact = vi.fn()

    const { unmount } = render(() => (
      <ArtifactsLibraryTabView
        workers={[
          { workerId: 'w-1', workerName: 'Laptop' },
          { workerId: 'w-2', workerName: 'Server' },
        ]}
        workspaceId="ws-mob"
        workspaceArchived
        visible
        onOpenArtifact={onOpenArtifact}
      />
    ))

    await screen.findByTestId('artifacts-library-mobile-list')
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.getByRole('button', { name: 'Filter by worker' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Mobile Plan' }))
    expect(onOpenArtifact).toHaveBeenCalledOnce()
    expect(onOpenArtifact).toHaveBeenCalledWith('w-1', expect.anything(), 'Mobile Plan')
    unmount()

    render(() => (
      <ArtifactsLibraryTabView
        workers={[]}
        workspaceId="ws-offline"
        visible
        onOpenArtifact={vi.fn()}
      />
    ))
    await screen.findByText('No online Worker is connected to this workspace.')
  })

  it('displays Browser host in the Source column for browser-captured artifacts', async () => {
    const item = summary({ id: 'a-browser', title: 'Login Screen', kind: ArtifactKind.IMAGE })
    item.latest!.revision!.provenance = {
      $typeName: 'leapmux.v1.ArtifactProvenance',
      source: {
        case: 'browser',
        value: {
          $typeName: 'leapmux.v1.ArtifactBrowserProvenance',
          tabId: 'b-1',
          pageId: 'p1',
          sanitizedUrl: 'http://localhost:5173/login',
          pageTitle: 'Login',
          captureKind: 1,
          viewportWidth: 1280,
          viewportHeight: 800,
          imageWidth: 1280,
          imageHeight: 800,
          elementLabel: '',
          capturedAtUnixMs: 1n,
        },
      },
    }
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [item],
      nextCursor: '',
    }))

    render(() => (
      <ArtifactsLibraryTabView
        workers={[
          { workerId: 'w-1', workerName: 'Laptop' },
        ]}
        workspaceId="ws-1"
        visible
        onOpenArtifact={vi.fn()}
      />
    ))

    expect(await screen.findByText('Browser · localhost:5173')).toBeVisible()
  })
})
