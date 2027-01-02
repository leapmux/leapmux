import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactCatalogEntrySchema, ArtifactGroupNode } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactGroupTab, ArtifactTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import {
  ArtifactAddressSchema,
  ArtifactComputerCaptureKind,
  ArtifactGroupAddressSchema,
  ArtifactGroupNodeSchema,
  ArtifactGroupSummarySchema,
  ArtifactKind,
  ArtifactProvenanceSchema,
  ArtifactSummarySchema,
  GetArtifactGroupArchiveResponseSchema,
  GetArtifactGroupTreeResponseSchema,
  HideArtifactGroupResponseSchema,
  HideArtifactResponseSchema,
  UnhideArtifactGroupResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import * as mobileLayout from '~/hooks/useIsMobileLayout'
import * as clipboard from '~/lib/clipboard'
import * as fileDownload from '~/lib/fileDownload'
import * as systemInfo from '~/lib/systemInfo'
import { tabKey } from '~/stores/tab.helpers'
import { artifactListPage } from '~/test-support/artifactListPage'
import { deferred, settle } from '~/test-support/async'
import { hoverForTooltip, unhoverTooltip } from '~/test-support/clipStub'
import { createManualFrames } from '~/test-support/manualFrames'
import { artifactEntryKey, createOpenArtifactTabsIndex } from './artifactCatalog'
import { invalidateArtifactHistory } from './artifactHistory'
import { libraryRowActive, libraryRowSelected } from './artifactsLibrary.css'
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
  vi.restoreAllMocks()
  vi.useRealTimers()
})

describe('ArtifactsLibraryTabView', () => {
  const workers = [
    { workerId: 'A' },
    { workerId: 'B' },
  ]
  const item = (id: string, hidden = false) => summary({
    id,
    title: id,
    kind: ArtifactKind.MARKDOWN,
    hidden,
  })

  it.each([true, false])('retains a clipped row across unequal heights with mobile=%s', async (mobile) => {
    vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(() => mobile)
    const ids = ['d', 'c', 'b', 'a']
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async () => artifactListPage({
      artifacts: ids.map(id => item(id)),
    }))
    const view = render(() => <ArtifactsLibraryTabView visible workers={[workers[0]!]} workspaceId="ws" onOpenArtifact={vi.fn()} />)
    await settle()
    const selector = mobile ? '[data-artifact-mobile-row]' : '[data-artifact-row]'
    const body = view.container.querySelector(mobile ? '[data-testid="artifacts-library-mobile-list"]' : 'table')!.parentElement!
    Object.defineProperty(body, 'clientHeight', { value: 120 })
    body.scrollTop = 39
    body.scrollLeft = 14
    const frames: FrameRequestCallback[] = []
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(fn => frames.push(fn))
    function layout() {
      let top = 0
      for (const row of body.querySelectorAll<HTMLElement>(selector)) {
        const start = top
        const height = row.textContent?.startsWith('d')
          ? 32
          : 48
        row.getBoundingClientRect = () => new DOMRect(0, start - body.scrollTop, 100, height)
        top += height
      }
    }
    layout()
    ids.unshift('e')
    invalidateArtifactHistory('A')
    await settle()
    layout()
    for (const frame of frames.splice(0))
      frame(0)
    expect(list).toHaveBeenCalledTimes(2)
    expect(body.scrollTop).toBe(87)
    expect(body.scrollLeft).toBe(14)
    ids.unshift('f')
    invalidateArtifactHistory('A')
    await settle()
    layout()
    fireEvent.wheel(body)
    body.scrollTop = 20
    for (const frame of frames.splice(0))
      frame(1)
    expect(body.scrollTop).toBe(20)
  })

  it('keeps the clipped row while the only Worker is offline and reconnecting', async () => {
    const [offline, disconnect] = createSignal(false)
    const rows = (ids: string[]) => artifactListPage({
      artifacts: ids.map(id => item(id)),
    })
    const pending = deferred<ReturnType<typeof rows>>()
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValueOnce(rows(['c', 'b', 'a'])).mockReturnValueOnce(pending.promise)
    const view = render(() => (
      <ArtifactsLibraryTabView
        visible
        workers={[
          {
            workerId: 'A',
            offline: offline(),
          },
        ]}
        workspaceId="ws"
        onOpenArtifact={vi.fn()}
      />
    ))
    await settle()
    const body = view.container.querySelector('table')!.parentElement!
    Object.defineProperty(body, 'clientHeight', { value: 50 })
    const frames: FrameRequestCallback[] = []
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(fn => frames.push(fn))
    function paint() {
      const list = body.querySelectorAll<HTMLElement>('[data-artifact-row]')
      if (!list.length)
        body.scrollTop = 0
      list.forEach((row, index) => {
        row.getBoundingClientRect = () => new DOMRect(0, index * 40 - body.scrollTop, 100, 40)
      })
      for (const frame of frames.splice(0))
        frame(0)
    }
    paint()
    body.scrollTop = 48
    disconnect(true)
    paint()
    disconnect(false)
    paint()
    pending.resolve(rows(['d', 'c', 'b', 'a']))
    await settle()
    paint()
    expect(body.scrollTop).toBe(88)
  })

  it('identifies only retained selections on mobile and removes their indicators on Clear', async () => {
    const [mobile, narrow] = createSignal(false)
    // oxlint-disable-next-line solid/reactivity -- the component tracks the accessor returned by the mock
    vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(mobile)
    const selected = item('shared')
    const second = item('second')
    const other = item('shared')
    other.latest!.revision!.title = 'Other Worker'
    const activeTab: ArtifactTab = {
      id: 'open',
      type: TabType.ARTIFACT,
      workspaceId: 'ws',
      workerId: 'A',
      artifactAddress: create(ArtifactAddressSchema, { ref: selected.latest!.revision!.ref }),
    }
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async worker => artifactListPage({
      artifacts: worker === 'A'
        ? [selected, second]
        : [other],
    }))
    const view = render(() => {
      const openArtifacts = createOpenArtifactTabsIndex(() => [activeTab], () => tabKey(activeTab))
      return <ArtifactsLibraryTabView visible workers={workers} workspaceId="ws" openArtifacts={openArtifacts()} onOpenArtifact={vi.fn()} />
    })
    const desktopTitle = await screen.findByRole('button', { name: 'shared' })
    expect(desktopTitle).toHaveAccessibleDescription('Open')
    fireEvent.click(screen.getByLabelText('Select shared'))
    fireEvent.click(screen.getByLabelText('Select second'))
    narrow(true)

    const cards = screen.getByTestId('artifacts-library-mobile-list')
    const title = (name: string) => within(cards).getByRole('button', { name })
    const selectedCard = title('shared').closest<HTMLElement>('[data-artifact-mobile-row]')!
    expect(screen.getByText('2 selected')).toBeVisible()
    expect(within(cards).queryByRole('checkbox')).toBeNull()
    expect(within(cards).getAllByText('Selected')).toHaveLength(2)
    expect(selectedCard).toHaveClass(libraryRowSelected)
    expect(selectedCard).not.toHaveClass(libraryRowActive)
    expect(within(selectedCard).getByText('Open')).toBeVisible()
    expect(title('shared')).toHaveAccessibleDescription('Selected')
    expect(title('second')).toHaveAccessibleDescription('Selected')
    expect(title('shared').getAttribute('aria-describedby')).not.toBe(title('second').getAttribute('aria-describedby'))
    expect(title('Other Worker')).not.toHaveAccessibleDescription('Selected')
    expect(title('Other Worker').closest('[data-artifact-mobile-row]')).not.toHaveClass(libraryRowSelected)

    const action = within(selectedCard).getByRole('button', { name: 'Download shared' })
    action.focus()
    invalidateArtifactHistory('A')
    await settle()
    expect(action).toHaveFocus()
    expect(within(cards).getAllByText('Selected')).toHaveLength(2)
    fireEvent.click(screen.getByRole('button', { name: 'Clear Selection' }))
    expect(view.container.querySelectorAll('[data-artifact-mobile-row]')).toHaveLength(3)
    expect(within(cards).queryByText('Selected')).toBeNull()
    expect(selectedCard).not.toHaveClass(libraryRowSelected)
    expect(selectedCard).toHaveClass(libraryRowActive)
    expect(title('shared')).not.toHaveAttribute('aria-describedby')
    expect(screen.queryByText('2 selected')).toBeNull()
  })

  it('restores the same row action after the layout and available actions change', async () => {
    const [mobile, narrow] = createSignal(false)
    // oxlint-disable-next-line solid/reactivity -- the component tracks the accessor returned by the mock
    vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(mobile)
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
      artifacts: [
        item('family'),
      ],
    }))
    const view = render(() => (
      <ArtifactsLibraryTabView visible workers={[workers[0]!]} workspaceId="ws" onOpenArtifact={vi.fn()} />
    ))
    const download = await screen.findByRole('button', { name: 'Download family' })
    const body = view.container.querySelector('table')!.parentElement!
    Object.defineProperty(body, 'clientHeight', { value: 120 })
    const frame = deferred<FrameRequestCallback>()
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((fn) => {
      frame.resolve(fn)
      return 1
    })
    download.focus()
    expect(download).toHaveFocus()
    narrow(true)
    expect(screen.queryByRole('checkbox', { name: 'Select family' })).toBeNull()
    const restore = await frame.promise
    restore(0)
    expect(screen.getByRole('button', { name: 'Download family' })).toHaveFocus()
  })

  it.each([
    'restore',
    'other focus',
    'blur',
    'hidden',
    'missing',
  ])('handles a remounted library with %s while its rows load', async (action) => {
    const frames = createManualFrames()
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(frames.requestFrame)
    vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(frames.cancelFrame)
    const reply = deferred<ReturnType<typeof artifactListPage>>()
    vi.spyOn(workerArtifact, 'listArtifacts').mockReturnValue(reply.promise)
    const [visible, show] = createSignal(true)
    const view = render(() => (
      <ArtifactsLibraryTabView
        workers={[workers[0]!]}
        workspaceId="ws"
        visible={visible()}
        takeFocus={() => ({
          key: artifactEntryKey('A', 'family'),
          action: 'download',
        })}
        onOpenArtifact={vi.fn()}
      />
    ))
    const body = view.container.querySelector('[data-testid="artifacts-library-tab"]')!.lastElementChild!
    Object.defineProperty(body, 'clientHeight', { value: 120 })
    const search = screen.getByRole('searchbox')
    if (action === 'other focus')
      search.focus()
    if (action === 'blur') {
      search.focus()
      search.blur()
    }
    if (action === 'hidden') {
      show(false)
      show(true)
    }
    reply.resolve(artifactListPage({
      artifacts: [
        item(action === 'missing'
          ? 'different'
          : 'family'),
      ],
    }))
    await settle()
    frames.runFrames()
    if (action === 'restore')
      expect(screen.getByRole('button', { name: 'Download family' })).toHaveFocus()
    else if (action === 'other focus')
      expect(search).toHaveFocus()
    else
      expect(document.body).toHaveFocus()
  })

  it('keeps the current selection when a refresh finishes after a checkbox change', async () => {
    const result = artifactListPage({
      artifacts: [
        item('first'),
        item('second'),
      ],
    })
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(result)
    const held = deferred<typeof result>()
    render(() => <ArtifactsLibraryTabView visible workers={[workers[0]!]} workspaceId="ws" onOpenArtifact={vi.fn()} />)
    const first = await screen.findByLabelText('Select first')
    fireEvent.click(first)
    list.mockReturnValueOnce(held.promise)
    invalidateArtifactHistory('A')
    fireEvent.click(screen.getByLabelText('Select second'))
    fireEvent.click(first)
    held.resolve(result)
    await settle()
    expect(screen.getByLabelText('Select second')).toBeChecked()
    expect(first).not.toBeChecked()
    expect(screen.getByText('1 selected')).toBeVisible()
  })

  it.each(['tab', 'document'])('pauses hidden %s reads and preserves the selection on return', async (surface) => {
    const [visible, show] = createSignal(true)
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
    const setVisible = (value: boolean) => {
      if (surface === 'tab') {
        show(value)
      }
      else {
        visibility.mockReturnValue(value ? 'visible' : 'hidden')
        document.dispatchEvent(new Event('visibilitychange'))
      }
    }
    const page = (...ids: string[]) => artifactListPage({
      artifacts: ids.map(id => item(id)),
    })
    const held = deferred<ReturnType<typeof page>>()
    const list = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(page('family'))
      .mockReturnValueOnce(held.promise)
      .mockResolvedValueOnce(page('new', 'family'))
    render(() => (
      <ArtifactsLibraryTabView visible={visible()} workers={[workers[0]!]} workspaceId="ws" onOpenArtifact={vi.fn()} />
    ))
    const checkbox = await screen.findByLabelText('Select family')
    fireEvent.click(checkbox)
    invalidateArtifactHistory('A')
    await settle()
    expect(list).toHaveBeenCalledTimes(2)

    setVisible(false)
    try {
      expect(list.mock.calls[1]?.[2]?.signal?.aborted).toBe(true)
      held.resolve(page('obsolete'))
      invalidateArtifactHistory('A')
      await settle()
      expect(list).toHaveBeenCalledTimes(2)
      expect(checkbox).toBeChecked()
      expect(screen.queryByLabelText('Select obsolete')).toBeNull()
    }
    finally {
      setVisible(true)
    }
    await screen.findByLabelText('Select new')
    expect(list).toHaveBeenCalledTimes(3)
    expect(screen.getByLabelText('Select family')).toBe(checkbox)
    expect(checkbox).toBeChecked()
    expect(screen.getByText('1 selected')).toBeVisible()
  })

  it('clears a removed range endpoint and uses current summaries to choose the mutation', async () => {
    let artifacts = [
      item('d'),
      item('c'),
      item('b'),
      item('a'),
    ]
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async () => artifactListPage({ artifacts }))
    const unhide = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema))
    const hide = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema))
    const view = render(() => (
      <ArtifactsLibraryTabView visible workers={[workers[0]!]} workspaceId="ws" onOpenArtifact={vi.fn()} />
    ))
    const row = (id: string) => view.container.querySelector(`[data-artifact-row="${id}"]`)!
    fireEvent.click(await screen.findByLabelText('Select a'))
    fireEvent.click(screen.getByLabelText('Select d'))
    expect(screen.getByText('2 selected')).toBeVisible()
    artifacts = [
      item('c', true),
      item('b'),
      item('a'),
    ]
    invalidateArtifactHistory('A')
    await settle()
    expect(screen.queryByLabelText('Select d')).toBeNull()
    expect(screen.getByLabelText('Select a')).toBeChecked()
    fireEvent.click(row('c'), { shiftKey: true })
    expect(screen.getByLabelText('Select a')).not.toBeChecked()
    expect(screen.getByLabelText('Select c')).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Restore Selected' }))
    await settle()
    expect(unhide).toHaveBeenCalledExactlyOnceWith('A', { artifactId: 'c' })
    expect(hide).not.toHaveBeenCalled()
    expect(screen.queryByText('1 selected')).toBeNull()
  })

  it('keeps a selected offline Worker filter available for clearing', async () => {
    const [offline, disconnect] = createSignal(false)
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async id => artifactListPage({
      artifacts: [
        item(id),
      ],
    }))
    render(() => (
      <ArtifactsLibraryTabView
        visible
        workers={offline()
          ? [
              { workerId: 'A', offline: true },
            ]
          : workers}
        workspaceId="ws"
        onOpenArtifact={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'A' }))
    await screen.findByLabelText('Select A')
    disconnect(true)
    await screen.findByText('The selected Worker is offline.')
    expect(screen.queryByLabelText('Select A')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Filter by Worker' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'All Workers' }))
    await screen.findByText('No online Worker is connected to this workspace.')
  })

  it.each([true, false])('waits for all Workers before ending a partial batch with hidden=%s', async (hidden) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const notification = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    let finished = false
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async id => artifactListPage({
      artifacts: finished && id === 'B'
        ? []
        : [
            item(id, hidden),
          ],
    }))
    const hold = deferred<void>()
    const mutate = async (id: string) => {
      if (id === 'A')
        throw new Error('denied')
      await hold.promise
      finished = true
    }
    const hide = vi.spyOn(workerArtifact, 'hideArtifact').mockImplementation(async (id) => {
      await mutate(id)
      return create(HideArtifactResponseSchema)
    })
    const unhide = vi.spyOn(workerArtifact, 'unhideArtifact').mockImplementation(async (id) => {
      if (hidden)
        await mutate(id)
      else
        finished = false
      return create(UnhideArtifactResponseSchema)
    })
    render(() => <ArtifactsLibraryTabView visible workers={workers} workspaceId="ws" onOpenArtifact={vi.fn()} />)
    fireEvent.click(await screen.findByLabelText('Select A'))
    fireEvent.click(screen.getByLabelText('Select B'))
    list.mockClear()
    const button = screen.getByText(hidden ? 'Restore Selected' : 'Hide Selected')
    const dispatch = hidden ? unhide : hide
    fireEvent.click(button)
    await settle()
    expect(button).toBeDisabled()
    expect(warn).not.toHaveBeenCalled()
    expect(dispatch.mock.calls.map(([id, req]) => [id, req.artifactId]).sort()).toEqual([
      ['A', 'A'],
      ['B', 'B'],
    ])
    fireEvent.click(button)
    expect(dispatch).toHaveBeenCalledTimes(2)
    hold.resolve()
    await settle()
    expect(warn).toHaveBeenCalledOnce()
    expect(screen.getByLabelText('Select A')).toBeChecked()
    expect(screen.queryByLabelText('Select B')).toBeNull()
    expect(list.mock.calls.map(([id]) => id)).toEqual(['B'])
    if (hidden) {
      expect(notification).not.toHaveBeenCalled()
    }
    else {
      expect(notification).toHaveBeenCalledOnce()
      const undo = notification.mock.calls[0]?.[0].destination
      expect(undo?.label).toBe('Undo')
      undo!.run()
      await screen.findByLabelText('Select B')
      expect(unhide).toHaveBeenCalledExactlyOnceWith('B', { artifactId: 'B' })
      expect(list.mock.calls.map(([id]) => id)).toEqual(['B', 'B'])
      expect(screen.getByLabelText('Select A')).toBeChecked()
      expect(screen.getByLabelText('Select B')).not.toBeChecked()
    }
  })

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
      const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async workerId => artifactListPage({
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
        expect(Boolean(screen.queryByRole('button', { name: 'Filter by Worker' }))).toBe(multiple)
        expect(screen.queryByRole('columnheader', { name: 'Worker' })).toBeNull()
        expect(Boolean(within(plan).queryByText(host))).toBe(multiple && mobile)
        expect(within(plan).queryAllByTestId('worker-icon')).toHaveLength(multiple ? 1 : 0)
        if (multiple) {
          for (const [entry, name] of [[plan, host], [row('bad'), 'w2']] as const) {
            const icon = within(entry).getByRole('img', { name })
            expect(icon).toBeVisible()
            expect(icon.tabIndex).toBe(mobile ? -1 : 0)
            expect(hoverForTooltip(icon)?.textContent).toBe(name)
            unhoverTooltip(icon)
            if (mobile)
              expect(within(entry).getByText(name)).toBeVisible()
          }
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
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [alpha, betaHidden],
        nextCursor: 'next-1',
      }))
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [gamma],
        nextCursor: '',
      }))
      .mockResolvedValue(artifactListPage({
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
    expect(screen.getByRole('button', { name: 'Beta Diagram' })).toHaveAccessibleDescription('Hidden')
    expect(screen.getByText('Hidden')).toBeVisible()
    expect(screen.getByText('Hidden')).toHaveClass('badge')
    expect(screen.getByText('Hidden')).toHaveAttribute('data-variant', 'secondary')

    // Pagination via Load more retains page 1.
    fireEvent.click(screen.getByRole('button', { name: 'Load More' }))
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

    // Secondary row actions: Open, Open as Child Tab…, Back to Message, Copy Version Link, single-row Hide/Restore.
    fireEvent.click(screen.getByRole('button', { name: 'Alpha Plan' }))
    expect(onOpenArtifact).toHaveBeenCalledWith('worker-1', expect.anything(), 'Alpha Plan')

    fireEvent.click(screen.getAllByRole('button', { name: 'Open as Child Tab…' })[0]!)
    expect(onOpenArtifactAsChild).toHaveBeenCalledOnce()

    fireEvent.click(screen.getByRole('button', { name: 'Back to Message' }))
    expect(onRevealOrigin).toHaveBeenCalledWith('worker-1', 'agent-1', 7n, 'msg-a1')

    fireEvent.click(screen.getAllByRole('button', { name: 'Copy Version Link' })[0]!)
    await waitFor(() => expect(copySpy).toHaveBeenCalledOnce())
    expect(infoSpy).toHaveBeenCalledWith('Version link copied.')

    // Plain click selects 1, Cmd/Ctrl-click adds a second, Clear resets, Shift-click selects range (all 3 rows).
    fireEvent.click(rows[0]!)
    expect(screen.getByText('1 selected')).toBeVisible()
    fireEvent.click(rows[2]!, { metaKey: true })
    expect(screen.getByText('2 selected')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Clear Selection' }))
    expect(screen.queryByText('2 selected')).toBeNull()

    fireEvent.click(rows[0]!)
    fireEvent.click(rows[2]!, { shiftKey: true })
    expect(screen.getByText('3 selected')).toBeVisible()
    // Batch Restore selected for hidden Beta Diagram (a2) clears selection when done.
    fireEvent.click(screen.getByRole('button', { name: 'Restore Selected' }))
    await waitFor(() => expect(unhideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a2' }))
    await waitFor(() => expect(screen.queryByText('3 selected')).toBeNull())

    // Re-select all 3 rows and batch Hide selected for non-hidden (a1, a3).
    rows = screen.getAllByRole('row').slice(1)
    fireEvent.click(rows[0]!)
    fireEvent.click(rows[2]!, { shiftKey: true })
    expect(screen.getByText('3 selected')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Hide Selected' }))
    await waitFor(() => expect(hideSpy).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(notifSpy).toHaveBeenCalledOnce())

    // Trigger Undo from the toast.
    notifSpy.mock.calls[0]![0].destination!.run()
    await waitFor(() => expect(unhideSpy).toHaveBeenCalledTimes(3))

    // Refresh button triggers a fresh fetch.
    const countBeforeRefresh = listSpy.mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Artifacts' }))
    await waitFor(() => expect(listSpy.mock.calls.length).toBeGreaterThan(countBeforeRefresh))

    // Search query and Kind dropdown menu forward exact ListArtifacts parameters.
    fireEvent.input(screen.getByRole('searchbox', { name: 'Search artifacts' }), {
      target: { value: 'Spec' },
    })
    await waitFor(() => {
      const lastCall = listSpy.mock.calls.at(-1)?.[1]
      expect(lastCall?.query).toBe('Spec')
    })
    listSpy.mockResolvedValueOnce(artifactListPage({ artifacts: [], nextCursor: '' }))
    fireEvent.click(screen.getByRole('button', { name: 'Filter by kind' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'PDF' }))
    await waitFor(() => {
      const lastCall = listSpy.mock.calls.at(-1)?.[1]
      expect(lastCall?.kinds).toEqual([ArtifactKind.PDF])
    })
    await screen.findByText('No artifacts match the current filter.')

    // Switch scope to All on Worker and toggle Show hidden.
    fireEvent.click(screen.getByRole('radio', { name: 'All on Worker' }))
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
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [
          summary({ id: 'a-arch', title: 'Archived Doc', kind: ArtifactKind.MARKDOWN }),
        ],
        nextCursor: '',
      }))
      .mockResolvedValueOnce(artifactListPage({ artifacts: [], nextCursor: '' }))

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

    fireEvent.click(screen.getByRole('button', { name: 'Refresh Artifacts' }))
    await waitFor(() => expect(listSpy).toHaveBeenCalledTimes(3))
    await screen.findByText(/No artifacts saved yet\./u)
  })

  it('renders stacked mobile cards on narrow viewports, delegates archived clicks to onOpenArtifact, and shows offline message when no online worker exists', async () => {
    vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(() => true)
    const laptopItem = summary({ id: 'a-mob', title: 'Mobile Plan', kind: ArtifactKind.MARKDOWN })
    const serverItem = summary({ id: 'a-srv', title: 'Server Trace', kind: ArtifactKind.MARKDOWN })
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async workerId => artifactListPage({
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
    expect(screen.getByRole('button', { name: 'Filter by Worker' })).toBeVisible()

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

  it.each([
    [{ appName: 'Xcode', displayId: 'display-1' }, 'Computer · Xcode'],
    [{ appName: '', displayId: 'display-1' }, 'Computer · display-1'],
    [{ appName: '', displayId: '' }, 'Computer'],
  ])('states the origin %j of a desktop capture as "%s"', async (origin, label) => {
    const item = summary({ id: 'a-computer', title: 'Build Window', kind: ArtifactKind.IMAGE })
    item.latest!.revision!.provenance = create(ArtifactProvenanceSchema, {
      source: { case: 'computer', value: { tabId: 'c-1', captureKind: ArtifactComputerCaptureKind.SCREENSHOT, ...origin } },
    })
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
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
    expect(await screen.findByText(label)).toBeVisible()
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
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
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

describe('ArtifactsLibraryTabView groups', () => {
  const groupSummary = (id: string, relativePath: string, itemCount: number, extra: { hidden?: boolean, title?: string } = {}) => create(ArtifactGroupSummarySchema, {
    groupId: id,
    rootGroupId: 'g1',
    title: extra.title ?? `Title ${id}`,
    relativePath,
    itemCount,
    totalSize: 2048n,
    updatedAt: '2026-01-02T00:00:00Z',
    hidden: extra.hidden ?? false,
  })
  const folder = (id: string, relativePath: string, itemCount: number, children: MessageInitShape<typeof ArtifactGroupNodeSchema>[] = []) => create(ArtifactGroupNodeSchema, {
    relativePath,
    entry: { case: 'group', value: groupSummary(id, relativePath, itemCount) },
    children,
  })
  const leaf = (id: string, relativePath: string, ordinal = 2n) => create(ArtifactGroupNodeSchema, {
    relativePath,
    entry: { case: 'artifact', value: summary({ id, title: `Title ${id}`, kind: ArtifactKind.MARKDOWN, ordinal }) },
  })
  const root = groupSummary('g1', '', 3, { title: 'Checkout' })
  const trees: Record<string, ArtifactGroupNode[]> = {
    g1: [leaf('summary', 'summary.md'), folder('desktop', 'desktop', 2)],
    desktop: [leaf('step-1', 'desktop/step-1.md')],
  }

  function setup(options: {
    mobile?: boolean
    entries?: MessageInitShape<typeof ArtifactCatalogEntrySchema>[]
    workspaceArchived?: boolean
    openTabs?: ArtifactGroupTab[]
  } = {}) {
    vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(() => options.mobile ?? false)
    const entries = { current: options.entries ?? [
      { item: { case: 'group' as const, value: root } },
      { item: { case: 'artifact' as const, value: summary({ id: 'plan', title: 'Plan', kind: ArtifactKind.MARKDOWN, ordinal: 3n }) } },
    ] }
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async () => artifactListPage({ entries: entries.current }))
    const tree = vi.spyOn(workerArtifact, 'getArtifactGroupTree').mockImplementation(async (_, request) => {
      const groupId = request.address!.ref!.groupId!
      return create(GetArtifactGroupTreeResponseSchema, { group: { groupId }, nodes: trees[groupId]! })
    })
    const handlers = { onOpenArtifact: vi.fn(), onOpenArtifactGroup: vi.fn(), onOpenArtifactGroupAsChild: vi.fn() }
    const view = render(() => {
      const openArtifacts = createOpenArtifactTabsIndex(() => options.openTabs ?? [], () => null)
      return (
        <ArtifactsLibraryTabView
          visible
          workers={[{ workerId: 'A' }]}
          workspaceId="ws"
          workspaceArchived={options.workspaceArchived}
          openArtifacts={openArtifacts()}
          {...handlers}
        />
      )
    })
    return { ...handlers, view, list, tree, entries }
  }
  const row = (id: string) => document.querySelector<HTMLElement>(`[data-artifact-row="${id}"]`)!
  const rowIds = () => [...document.querySelectorAll<HTMLElement>('[data-artifact-row]')].map(element => element.dataset.artifactRow)
  const expand = (id: string) => fireEvent.click(within(row(id)).getByRole('button', { name: 'Expand Group' }))

  it('opens a group in place, one level at a time', async () => {
    const { tree, onOpenArtifact, onOpenArtifactGroup } = setup()
    await waitFor(() => expect(rowIds()).toEqual(['g1', 'plan']))
    expect(row('g1')).toHaveTextContent('Group (3)')
    expect(row('g1')).toHaveTextContent('—')
    expect(row('g1')).toHaveAttribute('aria-expanded', 'false')
    expect(row('g1')).toHaveAttribute('aria-level', '1')
    expect(row('plan')).not.toHaveAttribute('aria-expanded')

    expand('g1')
    expect(screen.getByText('Loading…')).toBeInTheDocument()
    await waitFor(() => expect(rowIds()).toEqual(['g1', 'summary', 'desktop', 'plan']))
    expect(tree.mock.calls[0]![1]).toMatchObject({ maxDepth: 1, includeHidden: false, address: { source: { reference: { case: 'library', value: true } } } })
    expect(row('g1')).toHaveAttribute('aria-expanded', 'true')
    expect(row('summary')).toHaveAttribute('aria-level', '2')
    expect(row('summary')).toHaveTextContent('summary.md')
    expect(within(row('summary')).queryByRole('checkbox')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('Checkout: 2 entries loaded.')

    expand('desktop')
    await waitFor(() => expect(rowIds()).toEqual(['g1', 'summary', 'desktop', 'step-1', 'plan']))
    expect(row('step-1')).toHaveAttribute('aria-level', '3')
    expect(onOpenArtifactGroup).not.toHaveBeenCalled()

    fireEvent.click(within(row('step-1')).getByRole('button', { name: 'step-1.md' }))
    expect(onOpenArtifact).toHaveBeenCalledExactlyOnceWith('A', expect.objectContaining({ ref: expect.objectContaining({ artifactId: 'step-1' }) }), 'step-1.md')
    fireEvent.click(within(row('desktop')).getByRole('button', { name: 'desktop' }))
    expect(onOpenArtifactGroup).toHaveBeenCalledExactlyOnceWith('A', expect.objectContaining({ ref: expect.objectContaining({ groupId: 'desktop' }) }), 'desktop')

    fireEvent.click(within(row('g1')).getByRole('button', { name: 'Collapse Group' }))
    expect(rowIds()).toEqual(['g1', 'plan'])
  })

  it('moves the focus with the arrow keys, and selects only with Space', async () => {
    const { onOpenArtifactGroup } = setup()
    await waitFor(() => expect(rowIds()).toHaveLength(2))
    const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key })
    expect(row('g1')).toHaveAttribute('tabindex', '0')
    expect(row('plan')).toHaveAttribute('tabindex', '-1')
    row('g1').focus()
    press('ArrowRight')
    await waitFor(() => expect(rowIds()).toHaveLength(4))
    press('ArrowRight')
    expect(row('summary')).toHaveFocus()
    press('ArrowDown')
    expect(row('desktop')).toHaveFocus()
    expect(row('desktop')).toHaveAttribute('tabindex', '0')
    expect(row('g1')).toHaveAttribute('tabindex', '-1')
    press(' ')
    expect(screen.queryByRole('region', { name: 'Selection actions' })).not.toBeInTheDocument()
    press('ArrowLeft')
    expect(row('g1')).toHaveFocus()
    press('End')
    expect(row('plan')).toHaveFocus()
    press('ArrowDown')
    expect(row('plan')).toHaveFocus()
    press('Home')
    press(' ')
    expect(screen.getByText('1 selected')).toBeInTheDocument()
    press('Enter')
    expect(onOpenArtifactGroup).toHaveBeenCalledOnce()
    press('ArrowLeft')
    expect(rowIds()).toEqual(['g1', 'plan'])

    // A key on a control inside the row belongs to that control.
    const checkbox = within(row('g1')).getByRole('checkbox')
    checkbox.focus()
    fireEvent.keyDown(checkbox, { key: 'ArrowDown' })
    expect(checkbox).toHaveFocus()
  })

  it('shows the matches of a search at once, and closes them without a request', async () => {
    const { tree } = setup({
      entries: [
        {
          item: { case: 'group', value: root },
          matchingNodes: [folder('desktop', 'desktop', 2, [leaf('step-1', 'desktop/step-1.md')])],
          matchingNodesTruncated: true,
        },
      ],
    })
    await waitFor(() => expect(rowIds()).toEqual(['g1', 'desktop', 'step-1']))
    expect(screen.getByText(/This group has more entries/u)).toBeInTheDocument()
    fireEvent.click(within(row('desktop')).getByRole('button', { name: 'Collapse Group' }))
    expect(rowIds()).toEqual(['g1', 'desktop'])
    expect(tree).not.toHaveBeenCalled()
  })

  it('keeps an open group open when the library refreshes, and loads its entries again', async () => {
    const { tree, entries } = setup()
    await waitFor(() => expect(rowIds()).toHaveLength(2))
    expand('g1')
    await waitFor(() => expect(rowIds()).toHaveLength(4))
    const kept = row('desktop')
    entries.current = [{ item: { case: 'group', value: create(ArtifactGroupSummarySchema, { ...root, itemCount: 4 }) } }]
    tree.mockImplementation(async () => create(GetArtifactGroupTreeResponseSchema, {
      group: { groupId: 'g1' },
      nodes: [leaf('summary', 'summary.md', 3n), folder('desktop', 'desktop', 2), leaf('new', 'new.md', 1n)],
    }))
    invalidateArtifactHistory('A', { groupId: 'g1' })
    await waitFor(() => expect(rowIds()).toEqual(['g1', 'summary', 'desktop', 'new']))
    expect(row('g1')).toHaveTextContent('Group (4)')
    expect(row('summary')).toHaveTextContent('v3')
    // An entry that did not change keeps its element, and with it the focus.
    expect(row('desktop')).toBe(kept)
  })

  it('reloads expanded groups on manual refresh, prunes removed groups, and invalidates collapsed caches', async () => {
    const { list, tree, entries } = setup()
    await waitFor(() => expect(rowIds()).toHaveLength(2))
    expand('g1')
    await waitFor(() => expect(rowIds()).toHaveLength(4))
    expect(tree).toHaveBeenCalledTimes(1)

    // Manual Refresh reloads expanded groups via onWorkerRefresh.
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Artifacts' }))
    await waitFor(() => expect(tree).toHaveBeenCalledTimes(2))

    // Collapse g1, then trigger a library refresh: its cached tree must clear so re-expanding fetches fresh data.
    fireEvent.click(within(row('g1')).getByRole('button', { name: 'Collapse Group' }))
    expect(rowIds()).toEqual(['g1', 'plan'])
    tree.mockImplementation(async () => create(GetArtifactGroupTreeResponseSchema, {
      group: { groupId: 'g1' },
      nodes: [leaf('fresh', 'fresh.md', 4n)],
    }))
    const listCallsBefore = list.mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Artifacts' }))
    await waitFor(() => expect(list.mock.calls.length).toBeGreaterThan(listCallsBefore))
    await settle()
    expect(tree).toHaveBeenCalledTimes(2)
    expand('g1')
    await waitFor(() => expect(rowIds()).toEqual(['g1', 'fresh', 'plan']))
    expect(tree).toHaveBeenCalledTimes(3)

    // Remove g1 from the library listing: later history invalidations must not poll g1 again.
    entries.current = [{ item: { case: 'artifact', value: summary({ id: 'plan', title: 'Plan', kind: ArtifactKind.MARKDOWN, ordinal: 3n }) } }]
    invalidateArtifactHistory('A')
    await waitFor(() => expect(rowIds()).toEqual(['plan']))
    await settle()
    const callsAfterRemoval = tree.mock.calls.length
    invalidateArtifactHistory('A', { groupId: 'g1' })
    await settle()
    expect(tree).toHaveBeenCalledTimes(callsAfterRemoval)
  })

  it('offers a retry for a group that does not load, and labels an empty one', async () => {
    const { tree } = setup()
    tree.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(create(GetArtifactGroupTreeResponseSchema, { group: { groupId: 'g1' } }))
    await waitFor(() => expect(rowIds()).toHaveLength(2))
    expand('g1')
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('This group is empty.')).toBeInTheDocument()
  })

  it('hides and restores artifacts and groups together', async () => {
    const hideArtifact = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema))
    const hideGroup = vi.spyOn(workerArtifact, 'hideArtifactGroup').mockResolvedValue(create(HideArtifactGroupResponseSchema))
    const unhideArtifact = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema))
    const unhideGroup = vi.spyOn(workerArtifact, 'unhideArtifactGroup').mockResolvedValue(create(UnhideArtifactGroupResponseSchema))
    const showToast = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    const { entries } = setup()
    await waitFor(() => expect(rowIds()).toHaveLength(2))
    for (const id of ['g1', 'plan'])
      fireEvent.click(within(row(id)).getByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Hide Selected' }))
    await waitFor(() => expect(hideGroup).toHaveBeenCalledExactlyOnceWith('A', { groupId: 'g1' }))
    expect(hideArtifact).toHaveBeenCalledExactlyOnceWith('A', { artifactId: 'plan' })

    // Undo from the hide toast restores both the group and the artifact.
    await waitFor(() => expect(showToast).toHaveBeenCalledOnce())
    showToast.mock.calls[0]![0].destination!.run()
    await waitFor(() => expect(unhideGroup).toHaveBeenCalledExactlyOnceWith('A', { groupId: 'g1' }))
    expect(unhideArtifact).toHaveBeenCalledExactlyOnceWith('A', { artifactId: 'plan' })

    // Batch Restore Selected on hidden entries also restores both groups and artifacts.
    unhideGroup.mockClear()
    unhideArtifact.mockClear()
    entries.current = [
      { item: { case: 'group', value: groupSummary('g1', '', 3, { title: 'Checkout', hidden: true }) } },
      { item: { case: 'artifact', value: summary({ id: 'plan', title: 'Plan', kind: ArtifactKind.MARKDOWN, ordinal: 3n, hidden: true }) } },
    ]
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show hidden' }))
    await waitFor(() => expect(row('g1')).toHaveTextContent('Hidden'))
    for (const id of ['g1', 'plan'])
      fireEvent.click(within(row(id)).getByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Restore Selected' }))
    await waitFor(() => expect(unhideGroup).toHaveBeenCalledExactlyOnceWith('A', { groupId: 'g1' }))
    expect(unhideArtifact).toHaveBeenCalledExactlyOnceWith('A', { artifactId: 'plan' })
  })

  it('shows a group as a card with its entries on a narrow screen', async () => {
    const { onOpenArtifact, onOpenArtifactGroup } = setup({ mobile: true })
    const card = await waitFor(() => {
      const element = document.querySelector<HTMLElement>('[data-artifact-mobile-row="g1"]')
      expect(element).not.toBeNull()
      return element!
    })
    expect(card).toHaveTextContent('Group (3)')
    // A touch screen cannot hover over an icon, so the two main actions of a group show their names.
    expect(within(card).getByRole('button', { name: 'Download Archive' })).toHaveTextContent('Download Archive')
    fireEvent.click(within(card).getByRole('button', { name: 'Open in Tab' }))
    expect(onOpenArtifactGroup).toHaveBeenCalledOnce()
    onOpenArtifactGroup.mockClear()
    // An artifact keeps its row of icons.
    const plan = document.querySelector<HTMLElement>('[data-artifact-mobile-row="plan"]')!
    expect(within(plan).queryByRole('button', { name: 'Open in Tab' })).not.toBeInTheDocument()
    fireEvent.click(within(card).getByRole('button', { name: 'Expand' }))
    const contents = await within(card).findByRole('list', { name: 'Contents of Checkout' })
    await waitFor(() => expect(within(contents).getAllByRole('listitem')).toHaveLength(2))
    fireEvent.click(within(contents).getByRole('button', { name: 'desktop (2)' }))
    expect(await within(contents).findByRole('button', { name: 'step-1.md' })).toBeInTheDocument()
    expect(onOpenArtifactGroup).not.toHaveBeenCalled()
    fireEvent.click(within(contents).getByRole('button', { name: 'Open desktop' }))
    expect(onOpenArtifactGroup).toHaveBeenCalledOnce()
    fireEvent.click(within(contents).getByRole('button', { name: 'summary.md' }))
    expect(onOpenArtifact).toHaveBeenCalledOnce()
    fireEvent.click(within(card).getByRole('button', { name: 'Collapse' }))
    expect(within(card).queryByRole('list')).not.toBeInTheDocument()
  })

  it.each([
    { name: 'Preview', options: { workspaceArchived: true } },
    {
      name: 'Focus Open Tab',
      options: {
        openTabs: [{
          type: TabType.ARTIFACT_GROUP,
          id: 'viewer',
          tileId: 'tile',
          workerId: 'A',
          artifactGroupAddress: create(ArtifactGroupAddressSchema, { ref: { groupId: 'g1' } }),
        } as ArtifactGroupTab],
      },
    },
  ])('states the action "$name" on the card of a group', async ({ name, options }) => {
    const { onOpenArtifactGroup } = setup({ mobile: true, ...options })
    fireEvent.click(await screen.findByRole('button', { name }))
    expect(onOpenArtifactGroup).toHaveBeenCalledOnce()
    expect(screen.queryByRole('button', { name: 'Open in Tab' })).not.toBeInTheDocument()
  })

  it.each([true, false])('downloads the archive of a group with mobile=%s', async (mobile) => {
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
    const archive = vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockResolvedValue(create(GetArtifactGroupArchiveResponseSchema, {
      fileName: 'Checkout.zip',
      totalSize: 2n,
      archiveEtag: 'etag',
      chunk: new Uint8Array([1, 2]),
    }))
    setup({ mobile })
    fireEvent.click(await screen.findByRole('button', { name: mobile ? 'Download Archive' : 'Download Archive of Checkout' }))
    await waitFor(() => expect(save).toHaveBeenCalledExactlyOnceWith(new Uint8Array([1, 2]), 'Checkout.zip', 'application/zip', 'dialog'))
    expect(archive.mock.calls[0]![1].address).toMatchObject({ ref: { groupId: 'g1' }, source: { reference: { case: 'library', value: true } } })
  })
})
