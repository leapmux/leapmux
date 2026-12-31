import type { OpenArtifactTabInfo } from './artifactCatalog'
import type { ArtifactGroupTab, ArtifactTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import * as toast from '~/components/common/Toast'
import { menuTrigger, sidebarActions, sidebarActionsTop } from '~/components/tree/sidebarActions.css'
import {
  ArtifactAddressSchema,
  ArtifactGroupSummarySchema,
  ArtifactKind,
  ArtifactListMode,
  ArtifactListScope,
  ArtifactSummarySchema,
  HideArtifactGroupResponseSchema,
  HideArtifactResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import * as clipboard from '~/lib/clipboard'
import { resolveMentionCompletions } from '~/lib/completion/sources/mentionSource'
import * as systemInfo from '~/lib/systemInfo'
import { artifactListPage } from '~/test-support/artifactListPage'
import { deferred, settle } from '~/test-support/async'
import { hoverForTooltip, stubClipped, stubFitting, unhoverTooltip } from '~/test-support/clipStub'
import { artifactEntryKey } from './artifactCatalog'
import * as groupData from './artifactGroupData'
import { invalidateArtifactHistory } from './artifactHistory'
import { parseArtifactGroupLinkHash } from './artifactLinks'
import { ArtifactsSection } from './ArtifactsSection'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('ArtifactsSection', () => {
  it('lists artifacts, filters by kind/scope, opens, copies link, reveals origin, and hides with Undo toast', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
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
    const infoSpy = vi.spyOn(toast, 'showInfoToast').mockImplementation(() => () => {})
    vi.spyOn(systemInfo, 'browserLinkOrigin').mockReturnValue('https://hub.example.test')
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    const onOpenArtifact = vi.fn()
    const onOpenArtifactAsChild = vi.fn()
    const onRevealOrigin = vi.fn()

    render(() => (
      <ArtifactsSection
        workers={[
          {
            workerId: 'worker-1',
            agentIds: ['ag-1'],
            workingDirs: ['/repo'],
          },
        ]}
        workspaceId="ws-1"
        onOpenArtifact={onOpenArtifact}
        onOpenArtifactAsChild={onOpenArtifactAsChild}
        onRevealOrigin={onRevealOrigin}
      />
    ))

    const rowBtn = await screen.findByRole('button', { name: /^Design Spec/u })
    fireEvent.click(rowBtn)
    expect(onOpenArtifact).toHaveBeenCalledOnce()
    expect(onOpenArtifact).toHaveBeenCalledWith('worker-1', expect.anything(), 'Design Spec')

    // Row actions menu: Open, Open as Child Tab…, Back to Message, Copy Version Link, Download, and Hide.
    const actionsBtn = screen.getByRole('button', { name: 'Actions for Design Spec' })
    expect(actionsBtn.className).toContain(menuTrigger)
    expect(actionsBtn.closest(`.${sidebarActions}`)).not.toBeNull()
    const actionsTray = actionsBtn.closest(`.${sidebarActions}`)!
    for (const cls of sidebarActionsTop.split(' '))
      expect(actionsTray.classList.contains(cls)).toBe(true)
    fireEvent.click(actionsBtn)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Open' }))
    expect(onOpenArtifact).toHaveBeenCalledTimes(2)

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Open as Child Tab…' }))
    expect(onOpenArtifactAsChild).toHaveBeenCalledWith('worker-1', expect.anything(), 'Design Spec')

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Back to Message' }))
    expect(onRevealOrigin).toHaveBeenCalledWith('worker-1', 'ag-1', 4n, 'm-1')

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy Version Link' }))
    await waitFor(() => expect(copySpy).toHaveBeenCalledOnce())
    expect(infoSpy).toHaveBeenCalledWith('Version link copied.')

    fireEvent.click(screen.getByRole('button', { name: 'Actions for Design Spec' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Hide' }))
    await waitFor(() => expect(hideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }))
    await waitFor(() => expect(notifSpy).toHaveBeenCalledOnce())

    // Trigger Undo from the toast and verify UnhideArtifact fires.
    notifSpy.mock.calls[0]![0].destination!.run()
    await waitFor(() => expect(unhideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }))

    // Switch scope to All.
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await waitFor(() => {
      const last = listSpy.mock.calls.at(-1)?.[1]
      expect(last?.agentIds).toEqual([])
      expect(last?.workingDirs).toEqual([])
    })
  })

  it.each(['', 'invalid'])('omits the clock and keeps the version when the date is "%s"', async (createdAt) => {
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      artifacts: [{
        latest: {
          revision: {
            ref: { artifactId: 'plan', revisionId: 'r1' },
            title: 'Plan',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
            createdAt,
          },
        },
      }],
    }))
    render(() => <ArtifactsSection workers={[{ workerId: 'local' }]} workspaceId="ws" />)
    const row = await screen.findByRole('button', { name: 'Plan Markdown · v1' })
    expect(row.querySelectorAll('svg')).toHaveLength(1)
  })

  it('shows a group as one row with its own actions', async () => {
    const group = create(ArtifactGroupSummarySchema, {
      groupId: 'g1',
      rootGroupId: 'g1',
      title: 'Checkout',
      itemCount: 6,
      updatedAt: new Date(Date.now() - 2 * 60_000).toISOString(),
      origin: { agentId: 'ag-1', messageId: 'm-1', messageSeq: 4n },
    })
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({ entries: [{ item: { case: 'group', value: group } }] }))
    const hide = vi.spyOn(workerArtifact, 'hideArtifactGroup').mockResolvedValue(create(HideArtifactGroupResponseSchema))
    vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    vi.spyOn(toast, 'showInfoToast').mockImplementation(() => () => {})
    vi.spyOn(systemInfo, 'browserLinkOrigin').mockReturnValue('https://hub.example.test')
    const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    const archive = vi.spyOn(groupData, 'downloadArtifactGroupArchive').mockResolvedValue()
    const onOpenArtifactGroup = vi.fn()
    const onOpenArtifactGroupAsChild = vi.fn()
    const onRevealOrigin = vi.fn()
    const groupTab = {
      id: 'group-tab',
      type: TabType.ARTIFACT_GROUP,
      workspaceId: 'ws-1',
      workerId: 'worker-1',
      artifactGroupAddress: groupData.artifactGroupAddress('g1', { case: 'tabId', value: 'group-tab' }),
    } as ArtifactGroupTab
    const [openArtifacts, setOpenArtifacts] = createSignal<ReadonlyMap<string, OpenArtifactTabInfo>>(new Map())
    render(() => (
      <ArtifactsSection
        workers={[{ workerId: 'worker-1', agentIds: ['ag-1'] }]}
        workspaceId="ws-1"
        openArtifacts={openArtifacts()}
        onOpenArtifact={vi.fn()}
        onOpenArtifactGroup={onOpenArtifactGroup}
        onOpenArtifactGroupAsChild={onOpenArtifactGroupAsChild}
        onRevealOrigin={onRevealOrigin}
      />
    ))
    const row = await screen.findByRole('button', { name: /^Checkout/u })
    expect(within(row).getByText('Group · 6 items')).toBeVisible()
    expect(within(row).getByText('2m').querySelector('svg')).toBeInTheDocument()
    expect(row).not.toHaveTextContent('Open')
    fireEvent.click(row)
    const address = expect.objectContaining({ ref: expect.objectContaining({ groupId: 'g1' }), source: expect.objectContaining({ reference: { case: 'library', value: true } }) })
    expect(onOpenArtifactGroup).toHaveBeenCalledExactlyOnceWith('worker-1', address, 'Checkout')

    const act = (name: string) => {
      fireEvent.click(screen.getByRole('button', { name: 'Actions for Checkout' }))
      fireEvent.click(screen.getByRole('menuitem', { name }))
    }
    act('Open as Child Tab…')
    expect(onOpenArtifactGroupAsChild).toHaveBeenCalledWith('worker-1', address, 'Checkout')
    act('Back to Message')
    expect(onRevealOrigin).toHaveBeenCalledWith('worker-1', 'ag-1', 4n, 'm-1')
    act('Copy Group Link')
    await waitFor(() => expect(copy).toHaveBeenCalledOnce())
    expect(parseArtifactGroupLinkHash(new URL(copy.mock.calls[0]![0]).hash)).toMatchObject({ groupId: 'g1', sourceKind: 'library' })
    act('Download Archive')
    expect(archive).toHaveBeenCalledExactlyOnceWith('worker-1', address)
    act('Hide')
    await waitFor(() => expect(hide).toHaveBeenCalledExactlyOnceWith('worker-1', { groupId: 'g1' }))

    setOpenArtifacts(new Map([[artifactEntryKey('worker-1', 'g1'), { tabs: [groupTab], activeTab: groupTab, tabForRevision: () => undefined }]]))
    expect(within(row).getByText('Open')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Checkout' }))
    expect(screen.getByRole('menuitem', { name: 'Focus Open Tab' })).toBeInTheDocument()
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
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [firstItem],
        nextCursor: 'cursor-2',
      }))
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [secondItem],
        nextCursor: '',
      }))
      .mockResolvedValue(artifactListPage({
        artifacts: [],
        nextCursor: '',
      }))

    render(() => (
      <ArtifactsSection
        workers={[
          {
            workerId: 'worker-1',
            agentIds: ['ag-1'],
          },
        ]}
        workspaceId="ws-1"
        workspaceArchived
      />
    ))

    // Initial error renders status message; Retry button recovers.
    await screen.findByText('Could not load artifacts.')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByRole('button', { name: /^First Diagram/u })

    // Archived workspace omits Hide and Open as Child Tab… from the row actions menu.
    fireEvent.click(screen.getByRole('button', { name: 'Actions for First Diagram' }))
    expect(screen.queryByRole('menuitem', { name: 'Hide' })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: 'Open as Child Tab…' })).toBeNull()
    expect(screen.getByRole('menuitem', { name: 'Preview' })).toBeVisible()
    expect(screen.getByRole('menuitem', { name: 'Download' })).toBeVisible()

    // Cursor Load more appends the next page without dropping page 1.
    fireEvent.click(screen.getByRole('button', { name: 'Load More' }))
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
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      artifacts: [],
      nextCursor: '',
    }))

    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'worker-1', agentIds: [], workingDirs: [] },
        ]}
        workspaceId="ws-empty"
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

  it('shows open/active badges and delegates both open and unopened clicks through onOpenArtifact when archived', async () => {
    const openSummary = create(ArtifactSummarySchema, {
      latest: {
        revision: {
          ref: { artifactId: 'a-open', revisionId: 'r-open' },
          title: 'Open Report',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          createdAt: '2026-01-02T00:00:00Z',
        },
        source: {
          reference: { case: 'library', value: true },
        },
      },
      revisionCount: 1n,
    })
    const closedSummary = create(ArtifactSummarySchema, {
      latest: {
        revision: {
          ref: { artifactId: 'a-closed', revisionId: 'r-closed' },
          title: 'Archived Notes',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          createdAt: '2026-01-01T00:00:00Z',
        },
        source: {
          reference: { case: 'library', value: true },
        },
      },
      revisionCount: 1n,
    })
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      artifacts: [openSummary, closedSummary],
      nextCursor: '',
    }))
    const onOpenArtifact = vi.fn()
    const openTab: ArtifactTab = {
      id: 'tab-open',
      type: TabType.ARTIFACT,
      workspaceId: 'ws-arch',
      workerId: 'worker-1',
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'a-open', revisionId: 'r-open' },
      }),
    }
    const openMap = new Map([
      [
        artifactEntryKey('worker-1', 'a-open'),
        {
          tabs: [openTab],
          activeTab: openTab,
          tabForRevision: (rev: string) => rev === 'r-open'
            ? openTab
            : undefined,
        },
      ],
    ])

    const { unmount } = render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'worker-1', workerName: 'Local' },
        ]}
        workspaceId="ws-arch"
        workspaceArchived
        openArtifacts={openMap}
        onOpenArtifact={onOpenArtifact}
      />
    ))

    const openBtn = await screen.findByRole('button', { name: /^Open Report/u })
    expect(openBtn.closest('[data-artifact-sidebar-row]')?.getAttribute('data-active')).toBe('true')
    expect(screen.getByText('Open')).toBeVisible()
    expect(screen.getByText('Open')).toHaveClass('badge')
    expect(screen.getByText('Open')).toHaveAttribute('data-variant', 'success')

    // Clicking an already-open artifact in an archived workspace delegates to onOpenArtifact.
    fireEvent.click(openBtn)
    expect(onOpenArtifact).toHaveBeenCalledWith('worker-1', expect.anything(), 'Open Report')

    // Clicking an unopened artifact in an archived workspace also delegates to onOpenArtifact
    // so the shell's shared ArchivedPreviewDialog handles modal previewing.
    fireEvent.click(screen.getByRole('button', { name: /^Archived Notes/u }))
    expect(onOpenArtifact).toHaveBeenCalledTimes(2)
    expect(onOpenArtifact).toHaveBeenLastCalledWith('worker-1', expect.anything(), 'Archived Notes')
    unmount()
  })

  it('resets count to zero on unmount, clears missing locate requests after refresh, and counts workerFilter in empty state', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      artifacts: [],
      nextCursor: '',
    }))
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    const onCountChange = vi.fn()
    const { unmount } = render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'w-1', workerName: 'Laptop' },
          { workerId: 'w-2', workerName: 'Server' },
        ]}
        workspaceId="ws-empty-filter"
        onCountChange={onCountChange}
        ref={(h) => {
          handle = h
        }}
      />
    ))

    await screen.findByText('No artifacts yet.')
    // Selecting a worker filter with zero results reports a filtered empty state.
    fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Server' }))
    await screen.findByText('No matching artifacts.')

    // Locating a missing artifact already in All scope with clear filters forces a refresh
    // and clears pendingLocate once the refresh settles without finding the item.
    fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'All Workers' }))
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await waitFor(() => expect(listSpy.mock.calls.length).toBeGreaterThanOrEqual(3))
    const callsBeforeLocate = listSpy.mock.calls.length
    handle!.locateArtifact('w-1', 'never-existed')
    await waitFor(() => expect(listSpy.mock.calls.length).toBeGreaterThan(callsBeforeLocate))

    onCountChange.mockClear()
    unmount()
    expect(onCountChange).toHaveBeenCalledWith(0)
  })

  it('locates an active artifact by clearing filters and switching scope, and reports entry counts', async () => {
    const targetSummary = create(ArtifactSummarySchema, {
      latest: {
        revision: {
          ref: { artifactId: 'a-target', revisionId: 'r-target' },
          title: 'Target Spec',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          createdAt: '2026-01-03T00:00:00Z',
        },
        source: {
          reference: { case: 'library', value: true },
        },
      },
      revisionCount: 1n,
    })
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_wId, req) => {
      if (req.scope === ArtifactListScope.ALL) {
        return artifactListPage({
          artifacts: [targetSummary],
          nextCursor: '',
        })
      }
      return artifactListPage({
        artifacts: [],
        nextCursor: '',
      })
    })

    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    const onCountChange = vi.fn()
    render(() => (
      <ArtifactsSection
        workers={[
          {
            workerId: 'worker-1',
            agentIds: ['ag-1'],
          },
        ]}
        workspaceId="ws-loc"
        onCountChange={onCountChange}
        ref={(h) => {
          handle = h
        }}
      />
    ))

    await screen.findByText('No artifacts yet.')
    expect(handle).toBeDefined()

    handle!.locateArtifact('worker-1', 'a-target')
    const rowBtn = await screen.findByRole('button', { name: /^Target Spec/u })
    expect(rowBtn).toBeVisible()
    await waitFor(() => expect(onCountChange).toHaveBeenCalledWith(1))
  })

  it.each([
    'offline',
    'removed',
    'hidden',
    'workspace',
    'account',
    'filter',
  ])('rejects obsolete exact results after %s', async (change) => {
    if (change === 'account')
      setStorageAccountForTests('sidebar-locate-a')
    const [changed, update] = createSignal(false)
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    const onCountChange = vi.fn()
    const result = artifactListPage({
      artifacts: [
        {
          latest: {
            revision: {
              title: 'Sensitive',
              ref: { artifactId: 'deep', revisionId: '1' },
            },
          },
        },
      ],
    })
    const pending = deferred<typeof result>()
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_, request) => request.artifactIds?.includes('deep')
      ? pending.promise
      : artifactListPage())
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        visible={!changed() || change !== 'hidden'}
        workspaceId={changed() && change === 'workspace'
          ? 'next'
          : 'ws'}
        workers={[
          { workerId: 'B' },
          ...(changed() && change === 'removed'
            ? []
            : [
                { workerId: 'A', offline: changed() && change === 'offline' },
              ]),
        ]}
        ref={value => handle = value}
        onCountChange={onCountChange}
      />
    ))
    await settle()
    handle!.locateArtifact('A', 'deep')
    await settle()
    const exact = list.mock.calls.find(([, req]) => req.artifactIds?.includes('deep'))
    expect(exact).toBeDefined()
    if (change === 'account') {
      setStorageAccountForTests('sidebar-locate-b')
    }
    else if (change === 'filter') {
      fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
      fireEvent.click(screen.getByRole('menuitemradio', { name: 'B' }))
    }
    else {
      update(true)
    }
    pending.resolve(result)
    await settle()
    expect(exact?.[2]?.signal?.aborted).toBe(true)
    expect(screen.queryByText('Sensitive')).toBeNull()
    expect(onCountChange).toHaveBeenLastCalledWith(0)
    expect(scroll).not.toHaveBeenCalled()
  })

  function resultFor(...ids: string[]) {
    return artifactListPage({
      artifacts: ids.map(id => ({
        latest: {
          revision: {
            title: id,
            ref: { artifactId: id, revisionId: '1' },
          },
        },
      })),
    })
  }

  it('shows each Worker icon only while the sidebar has multiple Workers', async () => {
    const local = { workerId: 'local', workerName: 'Laptop' }
    const [workers, setWorkers] = createSignal([local])
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async id => resultFor(`${id}.md`))
    render(() => <ArtifactsSection workers={workers()} workspaceId="ws-icons" />)
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await screen.findByText('local.md')
    expect(screen.queryByTestId('worker-icon')).toBeNull()

    setWorkers([local, { workerId: 'remote', workerName: '' }])
    await screen.findByText('remote.md')
    for (const [file, worker] of [['local.md', 'Laptop'], ['remote.md', 'remote']] as const) {
      const button = screen.getByText(file).closest('button')!
      expect(within(button).getByRole('img', { name: worker })).toBeVisible()
      expect(within(button).queryByText(worker)).toBeNull()
    }

    fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Laptop' }))
    expect(await screen.findByRole('img', { name: 'Laptop' })).toBeVisible()
    expect(screen.queryByText('remote.md')).toBeNull()
    setWorkers([local])
    await screen.findByText('local.md')
    expect(screen.queryByTestId('worker-icon')).toBeNull()
  })

  function resultWithCursor(nextCursor: string, ...ids: string[]) {
    return {
      ...resultFor(...ids),
      nextCursor,
    }
  }

  it.each(['success', 'failure', 'pending'])('orders an older exact refusal against a newer catalog %s', async (outcome) => {
    const exact = deferred<ReturnType<typeof resultFor>>()
    const a = deferred<ReturnType<typeof resultFor>>()
    const b = deferred<ReturnType<typeof resultFor>>()
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    let refresh = false
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (worker, request) => {
      if (request.artifactIds?.includes('deep'))
        return exact.promise
      if (request.cursor === 'old')
        return resultWithCursor('old-tail', 'B-earlier')
      if (request.cursor === 'fresh')
        return resultFor('B-tail')
      if (refresh) {
        return worker === 'A'
          ? a.promise
          : b.promise
      }
      return worker === 'A'
        ? resultFor('A-item')
        : resultWithCursor('old', 'B-item')
    })
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workspaceId="ws"
        workers={[
          { workerId: 'A' },
          { workerId: 'B' },
        ]}
        ref={h => handle = h}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Load More' }))
    await screen.findByText('B-earlier')
    expect(list.mock.calls.at(-1)).toEqual([
      'B',
      expect.objectContaining({ cursor: 'old' }),
      expect.anything(),
    ])

    handle!.locateArtifact('B', 'deep')
    await settle()
    expect(list.mock.calls.filter(([, request]) => request.artifactIds?.includes('deep'))).toHaveLength(1)
    refresh = true
    handle!.refresh()
    await settle()

    if (outcome === 'success')
      b.resolve(resultWithCursor('fresh', 'B-new', 'B-earlier'))
    if (outcome === 'failure')
      b.reject(new Error('network'))
    await settle()
    expect(screen.getByText('B-item')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Load More' })).toBeDisabled()
    exact.reject(new ChannelError('rpc', 'denied', { code: Code.PermissionDenied }))
    await settle()

    expect(screen.getByText('A-item')).toBeVisible()
    if (outcome === 'success') {
      expect(screen.getByText('B-item')).toBeVisible()
      expect(screen.getByText('B-earlier')).toBeVisible()
      expect(screen.getByRole('button', { name: 'Load More' })).toBeDisabled()
      expect(screen.queryByText('B-new')).toBeNull()
      handle!.locateArtifact('B', 'B-item')
      await settle()
      expect(scroll).toHaveBeenCalledOnce()
      expect(scroll.mock.contexts[0]).toHaveAttribute('data-artifact-sidebar-row', 'B-item')
    }
    else {
      expect(screen.queryByText('B-item')).toBeNull()
      expect(screen.queryByText('B-earlier')).toBeNull()
      expect(screen.queryByRole('button', { name: 'Load More' })).toBeNull()
      expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
    }
    if (outcome === 'pending')
      b.reject(new Error('offline'))
    a.resolve(resultFor('A-item'))
    await settle()

    expect(screen.queryByText('B-item')).toBeNull()
    if (outcome === 'success') {
      expect(screen.getByText('B-new')).toBeVisible()
      fireEvent.click(screen.getByRole('button', { name: 'Load More' }))
      await screen.findByText('B-tail')
      expect(list.mock.calls.at(-1)).toEqual([
        'B',
        expect.objectContaining({ cursor: 'fresh' }),
        expect.anything(),
      ])
    }
    else {
      expect(screen.queryByText('B-new')).toBeNull()
      expect(screen.queryByRole('button', { name: 'Load More' })).toBeNull()
    }
  })

  it('discards an older successful catalog reply after a current exact refusal', async () => {
    const preparing = deferred<ReturnType<typeof resultFor>>()
    const sibling = deferred<ReturnType<typeof resultFor>>()
    const olderCatalog = deferred<ReturnType<typeof resultFor>>()
    const refused = deferred<ReturnType<typeof resultFor>>()
    const revalidate = deferred<ReturnType<typeof resultFor>>()
    const freshExact = deferred<ReturnType<typeof resultFor>>()
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    const onCountChange = vi.fn()
    const initialB = resultWithCursor('old', 'B-item')
    let aCatalog = Promise.resolve(resultFor('A-item'))
    let bCatalog = Promise.resolve(initialB)
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (id, request) => {
      if (request.artifactIds?.includes('refused'))
        return refused.promise
      if (request.artifactIds?.includes('deep'))
        return freshExact.promise
      return id === 'A'
        ? aCatalog
        : bCatalog
    })
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workspaceId="ws"
        workers={[
          { workerId: 'A' },
          { workerId: 'B' },
        ]}
        ref={h => handle = h}
        onCountChange={onCountChange}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await screen.findByText('B-item')
    expect(screen.getByRole('button', { name: 'Load More' })).toBeEnabled()

    bCatalog = preparing.promise
    list.mockClear()
    handle!.locateArtifact('B', 'refused')
    await settle()
    expect(list.mock.calls.map(([id, request]) => [id, request.artifactIds])).toEqual([
      ['B', []],
    ])
    aCatalog = sibling.promise
    bCatalog = olderCatalog.promise
    // The queued refresh starts before Locate sends its exact request.
    handle!.refresh()
    preparing.resolve(initialB)
    await settle()
    expect(list.mock.calls.map(([id, request]) => [id, request.artifactIds])).toEqual([
      ['B', []],
      ['A', []],
      ['B', []],
      [
        'B',
        ['refused'],
      ],
    ])

    refused.reject(new ChannelError('rpc', 'denied', { code: Code.PermissionDenied }))
    await settle()
    expect(screen.getByText('A-item')).toBeVisible()
    expect(screen.queryByText('B-item')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Load More' })).toBeNull()
    expect(onCountChange).toHaveBeenLastCalledWith(1)
    expect(scroll).not.toHaveBeenCalled()

    olderCatalog.resolve(resultWithCursor('stale', 'B-stale'))
    await settle()
    expect(screen.getByText('A-item')).toBeVisible()
    expect(screen.queryByText('B-stale')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Load More' })).toBeNull()
    expect(onCountChange).toHaveBeenLastCalledWith(1)

    sibling.resolve(resultFor('A-new'))
    await screen.findByText('A-new')
    expect(screen.queryByText('B-stale')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Load More' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
    expect(onCountChange).toHaveBeenLastCalledWith(1)
    expect(scroll).not.toHaveBeenCalled()

    bCatalog = revalidate.promise
    const exactCalls = () => list.mock.calls.filter(([, request]) => request.artifactIds?.includes('deep'))
    handle!.locateArtifact('B', 'deep')
    await settle()
    expect(exactCalls()).toHaveLength(0)
    revalidate.resolve(resultWithCursor('fresh', 'B-new'))
    await screen.findByText('B-new')
    expect(exactCalls()).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Load More' })).toBeEnabled()
    expect(scroll).not.toHaveBeenCalled()
    freshExact.resolve(resultFor('deep'))
    await screen.findByText('deep')
    expect(onCountChange).toHaveBeenLastCalledWith(3)
    expect(scroll).toHaveBeenCalledOnce()
    expect(scroll.mock.contexts[0]).toHaveAttribute('data-artifact-sidebar-row', 'deep')
  })

  it('shows the offline state when every member is offline without a filter', async () => {
    const list = vi.spyOn(workerArtifact, 'listArtifacts')
    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'A', offline: true },
        ]}
        workspaceId="ws"
      />
    ))
    await settle()
    expect(screen.getByText('No online Worker')).toBeVisible()
    expect(screen.queryByText('No artifacts yet.')).toBeNull()
    expect(list).not.toHaveBeenCalled()
  })

  it('locates an exact row after an inconclusive list failure on an allowed Worker', async () => {
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValueOnce(resultFor('first')).mockRejectedValueOnce(new ChannelError('rpc', 'timeout', { code: Code.DeadlineExceeded })).mockResolvedValueOnce(resultFor('deep'))
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'A' },
        ]}
        workspaceId="ws"
        ref={h => handle = h}
      />
    ))
    await settle()
    handle!.locateArtifact('A', 'deep')
    await settle()
    expect(list.mock.calls.at(-1)?.[1].artifactIds).toEqual(['deep'])
    expect(screen.getByText('deep')).toBeVisible()
    expect(scroll).toHaveBeenCalledOnce()
  })

  it('refreshes a pinned family after it leaves the regular list without scrolling again', async () => {
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    const open = vi.fn()
    let listed = false
    let revision = '1'
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_, request) => {
      if (!listed && !request.artifactIds?.includes('deep'))
        return resultFor('top')
      const response = resultFor('deep')
      const first = response.entries[0]!.item
      if (first.case === 'artifact') {
        first.value.latest!.revision!.ref!.revisionId = revision
        first.value.latest!.revision!.title = `Revision ${revision}`
      }
      return response
    })
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'A' },
        ]}
        workspaceId="ws"
        ref={h => handle = h}
        onOpenArtifact={open}
      />
    ))
    await settle()
    handle!.locateArtifact('A', 'deep')
    await settle()
    expect(screen.getByText('Revision 1')).toBeVisible()
    listed = true
    revision = '2'
    invalidateArtifactHistory('A', 'deep')
    await settle()
    expect(screen.getByText('Revision 2')).toBeVisible()
    listed = false
    revision = '3'
    invalidateArtifactHistory('A', 'deep')
    await settle()
    fireEvent.click(screen.getByText('Revision 3'))
    expect(open.mock.calls[0]?.[1].ref.revisionId).toBe('3')
    expect(scroll).toHaveBeenCalledOnce()
  })

  it('waits for the target refresh when only a sibling refresh was running at Locate', async () => {
    const sibling = deferred<ReturnType<typeof resultFor>>()
    const revalidate = deferred<ReturnType<typeof resultFor>>()
    let phase = 'initial'
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (worker, request) => {
      if (request.artifactIds?.includes('deep'))
        return resultFor('deep')
      if (phase === 'locate') {
        return worker === 'A'
          ? sibling.promise
          : revalidate.promise
      }
      if (worker === 'B')
        throw new ChannelError('rpc', 'denied', { code: Code.PermissionDenied })
      return resultFor('alpha')
    })
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workspaceId="ws"
        workers={[
          { workerId: 'A' },
          { workerId: 'B' },
        ]}
        ref={h => handle = h}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await settle()
    list.mockClear()
    phase = 'locate'
    invalidateArtifactHistory('A')
    await settle()
    handle!.locateArtifact('B', 'deep')
    await settle()
    expect(list.mock.calls.map(([id]) => id)).toEqual(['A'])
    sibling.resolve(resultFor('alpha'))
    await settle()
    expect(list.mock.calls.map(([id]) => id)).toEqual(['A', 'B'])
    expect(list.mock.calls[1]?.[1].artifactIds).toEqual([])
    revalidate.resolve(resultFor())
    await screen.findByText('deep')
    expect(list.mock.calls.map(([id]) => id)).toEqual(['A', 'B', 'B'])
  })

  it('revalidates a denied Worker before a cross-filter Locate and cancels the exact read when the list wins', async () => {
    const refused = deferred<ReturnType<typeof resultFor>>()
    const allowed = deferred<ReturnType<typeof resultFor>>()
    const exact = deferred<ReturnType<typeof resultFor>>()
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    let phase = 'deny'
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (worker, request) => {
      if (worker === 'A')
        return resultFor('alpha')
      if (request.artifactIds?.includes('deep'))
        return exact.promise
      if (phase === 'deny')
        throw new ChannelError('rpc', 'denied', { code: Code.PermissionDenied })
      if (phase === 'retry-denial')
        return refused.promise
      if (phase === 'revalidate')
        return allowed.promise
      return phase === 'found'
        ? resultFor('deep')
        : resultFor()
    })
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workspaceId="ws"
        workers={[
          { workerId: 'A' },
          { workerId: 'B' },
        ]}
        ref={h => handle = h}
      />
    ))
    await settle()
    fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'A' }))
    phase = 'retry-denial'
    list.mockClear()
    handle!.locateArtifact('B', 'deep')
    await settle()
    const queries = () => list.mock.calls.filter(([, request]) => request.artifactIds?.includes('deep'))
    expect(queries()).toHaveLength(0)
    refused.reject(new ChannelError('rpc', 'denied again', { code: Code.PermissionDenied }))
    await settle()
    expect(queries()).toHaveLength(0)
    expect(list.mock.calls.filter(([id]) => id === 'B')).toHaveLength(1)
    expect(scroll).not.toHaveBeenCalled()
    phase = 'revalidate'
    handle!.locateArtifact('B', 'deep')
    await settle()
    expect(queries()).toHaveLength(0)
    allowed.resolve(resultFor('bravo'))
    await settle()
    expect(queries()).toHaveLength(1)
    phase = 'found'
    handle!.refresh()
    await screen.findByText('deep')
    expect(queries()[0]?.[2]?.signal?.aborted).toBe(true)
    expect(scroll).toHaveBeenCalledOnce()
    exact.resolve(resultFor('deep'))
    phase = 'empty'
    handle!.refresh()
    await settle()
    expect(screen.queryByText('deep')).toBeNull()
    expect(scroll).toHaveBeenCalledOnce()
  })

  it('restores two sidebar pages when a selected Worker reconnects alone', async () => {
    const [offline, disconnect] = createSignal(false)
    const [other, include] = createSignal(true)
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (id, request) => {
      if (id === 'B')
        return resultFor()
      if (request.cursor)
        return resultFor('earlier')
      return {
        ...resultFor('latest'),
        nextCursor: 'next',
      }
    })
    const workers = () => [
      {
        workerId: 'A',
        offline: offline(),
      },
      ...(other()
        ? [
            { workerId: 'B' },
          ]
        : []),
    ]
    render(() => <ArtifactsSection workers={workers()} workspaceId="ws" />)
    fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'A' }))
    fireEvent.click(await screen.findByText('Load More'))
    await screen.findByText('earlier')
    list.mockClear()
    disconnect(true)
    include(false)
    await screen.findByText('The selected Worker is offline.')
    expect(screen.getByRole('button', { name: 'Filter by Worker' })).toBeVisible()
    expect(list).not.toHaveBeenCalled()
    disconnect(false)
    await screen.findByText('earlier')
    expect(list.mock.calls.map(([, request]) => request.cursor)).toEqual(['', 'next'])
  })

  it('retains sidebar depth when publication invalidates the catalog during a targeted lookup', async () => {
    const held = deferred<ReturnType<typeof resultFor>>()
    let updated = false
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_, request) => {
      if (request.artifactIds?.includes('deep'))
        return held.promise
      if (request.cursor)
        return resultFor('junior', 'earliest')
      return {
        ...resultFor(updated ? 'newest' : 'latest'),
        nextCursor: updated ? 'fresh-cursor' : 'older',
      }
    })
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    const count = vi.fn()
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'A' },
        ]}
        workspaceId="ws"
        ref={h => handle = h}
        onCountChange={count}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Load More' }))
    await screen.findByText('earliest')
    expect(count).toHaveBeenLastCalledWith(3)
    handle!.locateArtifact('A', 'deep')
    await settle()
    const exact = () => list.mock.calls.filter(([, request]) => request.artifactIds?.includes('deep'))
    expect(exact()).toHaveLength(1)
    updated = true
    invalidateArtifactHistory('A')
    await screen.findByText('newest')
    expect(screen.getByText('earliest')).toBeVisible()
    expect(list.mock.calls.at(-1)?.[1].cursor).toBe('fresh-cursor')
    expect(count).toHaveBeenLastCalledWith(3)
    expect(exact()).toHaveLength(1)
    expect(scroll).not.toHaveBeenCalled()
    held.resolve(resultFor('deep'))
    await screen.findByText('deep')
    expect(count).toHaveBeenLastCalledWith(4)
    expect(scroll).toHaveBeenCalledOnce()
    expect(scroll.mock.contexts[0]).toHaveAttribute('data-artifact-sidebar-row', 'deep')
  })

  it('removes a pinned row and its highlight immediately on denial or disconnect', async () => {
    const [offline, disconnect] = createSignal(false)
    let deny = false
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (id, req) => {
      if (id === 'A' && deny)
        throw new ChannelError('rpc', 'forbidden', { code: Code.PermissionDenied })
      return req.artifactIds?.includes('deep')
        ? resultFor('deep')
        : resultFor(`${id}-top`)
    })
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    const count = vi.fn()
    render(() => (
      <ArtifactsSection
        workers={[
          {
            workerId: 'A',
            offline: offline(),
          },
          { workerId: 'B' },
        ]}
        workspaceId="ws"
        ref={h => handle = h}
        onCountChange={count}
      />
    ))
    await settle()
    handle!.locateArtifact('A', 'deep')
    await screen.findByText('deep')
    await settle()
    expect(count).toHaveBeenLastCalledWith(3)
    disconnect(true)
    await settle()
    expect(screen.queryByText('deep')).toBeNull()
    expect(count).toHaveBeenLastCalledWith(1)
    disconnect(false)
    await settle()
    handle!.locateArtifact('A', 'deep')
    await screen.findByText('deep')
    deny = true
    handle!.refresh()
    await settle()
    expect(screen.queryByText('deep')).toBeNull()
    expect(count).toHaveBeenLastCalledWith(1)
    list.mockClear()
    handle!.locateArtifact('A', 'deep')
    await settle()
    expect(list.mock.calls.some(([, request]) => request.artifactIds?.includes('deep'))).toBe(false)
  })

  it('locates a missing row while search is still debouncing and scrolls exactly once', async () => {
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_, request) =>
      request.artifactIds?.includes('deep')
        ? resultFor('deep')
        : resultFor('first'))
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'A' },
        ]}
        workspaceId="ws"
        ref={h => handle = h}
      />
    ))
    await settle()
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await settle()
    scroll.mockClear()
    fireEvent.input(screen.getByRole('searchbox'), {
      target: { value: 'partial' },
    })
    handle!.locateArtifact('A', 'deep')
    await settle()
    expect(list.mock.calls.filter(([, req]) => req.artifactIds?.includes('deep'))).toHaveLength(1)
    expect(screen.getByText('deep')).toBeVisible()
    expect(scroll).toHaveBeenCalledOnce()
  })

  it('fetches targeted artifactIds and pins row when locateArtifact misses page 1, and pauses fetches when visible is false', async () => {
    const deepSummary = create(ArtifactSummarySchema, {
      latest: {
        revision: {
          ref: { artifactId: 'a-deep', revisionId: 'r-deep' },
          title: 'Deep History Spec',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          createdAt: '2025-01-01T00:00:00Z',
        },
        source: {
          reference: { case: 'library', value: true },
        },
      },
      revisionCount: 1n,
    })
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_wId, req) => {
      if (req.artifactIds?.includes('a-deep')) {
        return artifactListPage({
          artifacts: [deepSummary],
          nextCursor: '',
        })
      }
      return artifactListPage({
        artifacts: [],
        nextCursor: '',
      })
    })

    // Collapsed section (`visible={false}`) performs zero listArtifacts RPCs.
    const collapsed = render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'worker-1' },
        ]}
        workspaceId="ws-collapsed"
        visible={false}
      />
    ))
    await Promise.resolve()
    expect(listSpy).not.toHaveBeenCalled()
    collapsed.unmount()

    // Visible section locates out-of-page artifact via targeted SCOPED artifactIds lookup.
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'worker-1', workerName: 'Local' },
        ]}
        workspaceId="ws-deep"
        visible
        ref={(h) => {
          handle = h
        }}
      />
    ))
    await screen.findByText('No artifacts yet.')
    handle!.locateArtifact('worker-1', 'a-deep')
    const pinnedBtn = await screen.findByRole('button', { name: /^Deep History Spec/u })
    expect(pinnedBtn).toBeVisible()
    expect(screen.queryByText('No artifacts yet.')).toBeNull()
    expect(listSpy).toHaveBeenCalledWith('worker-1', expect.objectContaining({
      scope: ArtifactListScope.SCOPED,
      artifactIds: ['a-deep'],
      includeHidden: true,
      limit: 1,
    }), expect.anything())
  })

  it('shows a tooltip on hover only when a sidebar artifact title is truncated', async () => {
    const title = 'Very long architecture specification title that truncates in the sidebar'
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      artifacts: [
        create(ArtifactSummarySchema, {
          latest: {
            revision: {
              ref: { artifactId: 'a-long', revisionId: 'r1' },
              title,
              kind: ArtifactKind.MARKDOWN,
              ordinal: 1n,
              createdAt: '2026-01-01T00:00:00Z',
            },
            source: {
              reference: { case: 'library', value: true },
            },
          },
          revisionCount: 1n,
        }),
      ],
      nextCursor: '',
    }))

    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'worker-1' },
        ]}
        workspaceId="ws-tooltip"
      />
    ))

    const titleEl = await screen.findByText(title)
    const metaEl = screen.getByText(/Markdown · v1/u)
    vi.useFakeTimers()
    try {
      stubFitting(titleEl)
      expect(hoverForTooltip(titleEl)).toBeNull()

      stubClipped(titleEl)
      expect(hoverForTooltip(titleEl)?.textContent).toBe(title)
      unhoverTooltip(titleEl)

      stubFitting(metaEl)
      expect(hoverForTooltip(metaEl)).toBeNull()

      stubClipped(metaEl)
      expect(hoverForTooltip(metaEl)?.textContent).toBe(metaEl.textContent)
      unhoverTooltip(metaEl)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('opens the row context menu on right-click without opening the artifact tab', async () => {
    const summary = create(ArtifactSummarySchema, {
      latest: {
        revision: {
          ref: { artifactId: 'a-ctx', revisionId: 'r-ctx' },
          title: 'Context Menu Spec',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          createdAt: '2025-01-01T00:00:00Z',
        },
        source: {
          reference: { case: 'library', value: true },
        },
      },
      revisionCount: 1n,
    })
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      artifacts: [summary],
      nextCursor: '',
    }))
    const onOpenArtifact = vi.fn()
    render(() => (
      <ArtifactsSection
        workers={[
          { workerId: 'worker-1' },
        ]}
        workspaceId="ws-ctx"
        onOpenArtifact={onOpenArtifact}
      />
    ))

    const rowBtn = await screen.findByRole('button', { name: /^Context Menu Spec/u })
    const row = rowBtn.closest('[data-artifact-sidebar-row="a-ctx"]')!
    expect(row).toHaveAttribute('data-ctx-menu')
    fireEvent.contextMenu(row)
    expect(await screen.findByRole('menuitem', { name: 'Download' })).toBeVisible()
    expect(onOpenArtifact).not.toHaveBeenCalled()
  })

  it('pins an out-of-page artifact group when locateArtifact is called with kind group', async () => {
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {})
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_, request) => {
      if (request.groupIds?.includes('deep-group')) {
        return artifactListPage({
          entries: [{
            item: {
              case: 'group',
              value: create(ArtifactGroupSummarySchema, {
                groupId: 'deep-group',
                rootGroupId: 'deep-group',
                title: 'Pinned Group',
                itemCount: 2,
                updatedAt: '2026-01-01T00:00:00Z',
              }),
            },
          }],
        })
      }
      return artifactListPage()
    })
    let handle: import('./ArtifactsSection').ArtifactsSectionHandle | undefined
    render(() => (
      <ArtifactsSection
        workspaceId="ws"
        workers={[{ workerId: 'A' }]}
        ref={value => handle = value}
      />
    ))
    await settle()
    handle!.locateArtifact('A', 'deep-group', 'group')
    expect(await screen.findByText('Pinned Group')).toBeInTheDocument()
    expect(list.mock.calls.some(([, req]) => req.mode === ArtifactListMode.GROUPS_ONLY && req.groupIds?.includes('deep-group'))).toBe(true)
    expect(scroll).toHaveBeenCalled()
  })

  it('offers Mention in Chat on artifact rows and emits canonical leapmux:artifact-group mention markdown', async () => {
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      entries: [{
        item: {
          case: 'group',
          value: create(ArtifactGroupSummarySchema, {
            groupId: 'grp_1',
            rootGroupId: 'grp_1',
            title: 'Design Docs',
            itemCount: 3,
            updatedAt: '2026-01-01T00:00:00Z',
          }),
        },
      }],
    }))
    const insert = vi.fn(() => true)
    render(() => (
      <ContextSelectionComposer.Provider value={() => ({
        title: 'Main Agent',
        insert,
        formatSourcePath: p => p,
      })}
      >
        <ArtifactsSection
          workspaceId="ws"
          workers={[{ workerId: 'wk_1' }]}
        />
      </ContextSelectionComposer.Provider>
    ))
    expect(await screen.findByText('Design Docs')).toBeInTheDocument()
    const trigger = screen.getByRole('button', { name: 'Actions for Design Docs' })
    fireEvent.click(trigger)
    const matches = await resolveMentionCompletions({ trigger: 'mention', prefix: '@', query: 'design', scope: 'artifact', from: 0, to: 16 }, {}, { category: 'all' })
    expect(matches.items[0]?.insertMention?.href).toBe('leapmux:artifact-group/grp_1,worker=wk_1')
    const mentionBtn = screen.getByTestId('artifact-mention-button')
    fireEvent.click(mentionBtn)
    expect(insert).toHaveBeenCalledExactlyOnceWith('[Design Docs](leapmux:artifact-group/grp_1,worker=wk_1)', 'inline')
  })
})
