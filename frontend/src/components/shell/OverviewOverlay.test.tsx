import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GetWorkerDigestResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { OverviewOverlay } from './OverviewOverlay'

const load = vi.hoisted(() => vi.fn<typeof import('~/api/workerRpc').workerPrivate.getWorkerDigest>())

vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  load.mockResolvedValue(create(GetWorkerDigestResponseSchema, { totalTurnsFinished: 7, totalInputTokens: 1n }))
  return {
    ...actual,
    workerPrivate: {
      ...actual.workerPrivate,
      getWorkerDigest: load,
    },
  }
})

it('opens the Digest and restores focus after Escape', async () => {
  const [open, setOpen] = createSignal(false)
  const noop = () => {}
  const attention = {
    items: [],
    actions: {} as Parameters<typeof OverviewOverlay>[0]['attention']['actions'],
    onSelect: noop,
    onDismiss: noop,
  }
  render(() => (
    <>
      <button type="button" onClick={() => setOpen(true)}>Open Overview</button>
      <OverviewOverlay
        open={open()}
        selection={{ scope: 'current', interval: 'last', openedAt: Date.now(), lastVisit: Date.now() - 86400_000 }}
        workspaceId="workspace"
        workspaceCount={1}
        workers={[{ id: 'worker', name: 'Worker', online: true }]}
        working={[]}
        attention={attention}
        onClose={() => setOpen(false)}
        onScopeChange={noop}
        onIntervalChange={noop}
        onInterrupt={noop}
        onJump={noop}
      />
    </>
  ))
  const opener = screen.getByRole('button', { name: 'Open Overview' })
  opener.focus()
  fireEvent.click(opener)
  expect(await screen.findByText('7')).toBeInTheDocument()
  expect(screen.getByText('Usage (1 token)')).toBeInTheDocument()
  expect(screen.getByTestId('overview-overlay').querySelector('[data-chat-input]')).toBeNull()
  expect(screen.getByRole('button', { name: 'Close Overview' })).toHaveFocus()
  expect(fireEvent.keyDown(document.body, { key: 'Escape' })).toBe(false)
  await waitFor(() => expect(opener).toHaveFocus())
})

it('keeps the cutoff and scope when an open Overview moves between layouts', async () => {
  load.mockClear()
  const openedAt = Date.now()
  let now = openedAt
  const clock = vi.spyOn(Date, 'now').mockImplementation(() => now)
  const [mobile, setMobile] = createSignal(false)
  const [scope, setScope] = createSignal<'current' | 'all'>('current')
  const noop = () => {}
  function Panel() {
    const selection = () => ({ scope: scope(), interval: 'last' as const, openedAt, lastVisit: openedAt - 86400_000 })
    const controls = {
      get selection() { return selection() },
      onScopeChange: setScope,
      onIntervalChange: noop,
    }
    return (
      <OverviewOverlay
        open
        workspaceId="workspace"
        workspaceCount={1}
        workers={[{ id: 'worker', name: 'Worker', online: true }]}
        working={[]}
        attention={{ items: [], actions: {} as Parameters<typeof OverviewOverlay>[0]['attention']['actions'], onSelect: noop, onDismiss: noop }}
        onClose={noop}
        onInterrupt={noop}
        onJump={noop}
        {...controls}
      />
    )
  }
  try {
    render(() => (
      <Show when={mobile()} fallback={<Panel />}>
        <Panel />
      </Show>
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'All Workspaces' }))
    await waitFor(() => expect(load.mock.lastCall?.[1].workspaceId).toBe(''))
    const before = load.mock.lastCall?.[1]
    load.mockClear()
    now += 60_000
    setMobile(true)
    await waitFor(() => expect(load).toHaveBeenCalled())
    expect(load.mock.lastCall?.[1]).toEqual(before)
  }
  finally {
    clock.mockRestore()
  }
})

it('shows waiting and error counts, detailed Digest rows, and an explicit tab action', async () => {
  load.mockResolvedValueOnce(create(GetWorkerDigestResponseSchema, {
    agents: [{
      agentId: 'agent',
      workspaceId: 'workspace',
      title: 'Invoice tests',
      turnsFinished: 5,
      todoCompleted: 3,
      todoTotal: 4,
      gitAdded: 142,
      gitDeleted: 38,
      gitChangedFiles: 6,
      compactionsCount: 1,
      waitingForUser: true,
      waitingSummary: 'Waiting on git push approval',
    }],
  }))
  const noop = () => {}
  const onSelect = vi.fn()
  const tab = { id: 'agent', type: TabType.AGENT, workspaceId: 'workspace' } as const
  const item = {
    kind: 'tab',
    key: 'agent',
    tier: 'action',
    title: 'Invoice tests',
    reasonLabel: 'Needs permission',
    subtitle: '',
    timestamp: 0,
    dismissable: false,
    tab,
    workspaceId: 'workspace',
    workspaceTitle: 'LeapMux',
    pendingCount: 1,
  } as const
  render(() => (
    <OverviewOverlay
      open
      selection={{ scope: 'current', interval: 'hour', openedAt: Date.now(), lastVisit: 0 }}
      workspaceId="workspace"
      workspaceCount={1}
      workers={[{ id: 'worker', name: 'Worker', online: true }]}
      working={[]}
      attention={{ items: [item, { ...item, key: 'error', tier: 'error', title: 'Failed tab' }], actions: {} as Parameters<typeof OverviewOverlay>[0]['attention']['actions'], onSelect, onDismiss: noop }}
      onClose={noop}
      onScopeChange={noop}
      onIntervalChange={noop}
      onInterrupt={noop}
      onJump={noop}
    />
  ))
  expect(screen.getByText(/1 waiting · 1 error/)).toBeInTheDocument()
  const row = within(screen.getAllByTestId('needs-attention-row')[0]!)
  fireEvent.click(row.getByRole('button', { name: 'Jump to Tab' }))
  expect(onSelect).toHaveBeenCalledWith(item)
  const digest = within(screen.getByRole('region', { name: 'Since you were away' }))
  expect(await digest.findByText('Invoice tests')).toBeInTheDocument()
  expect(digest.getByText(/1 compaction.*Waiting on git push approval/)).toBeInTheDocument()
  expect(digest.getByText(/\+142 −38 across 6 files/)).toBeInTheDocument()
})

it('does not refetch digests when workers rebuilds with the same online worker IDs', async () => {
  load.mockClear()
  const [workers, setWorkers] = createSignal([{ id: 'w1', name: 'Worker 1', online: true }])
  const noop = () => {}
  render(() => (
    <OverviewOverlay
      open
      selection={{ scope: 'current', interval: 'hour', openedAt: Date.now(), lastVisit: 0 }}
      workspaceId="workspace"
      workspaceCount={1}
      workers={workers()}
      working={[]}
      attention={{ items: [], actions: {} as Parameters<typeof OverviewOverlay>[0]['attention']['actions'], onSelect: noop, onDismiss: noop }}
      onClose={noop}
      onScopeChange={noop}
      onIntervalChange={noop}
      onInterrupt={noop}
      onJump={noop}
    />
  ))
  await waitFor(() => expect(load).toHaveBeenCalledTimes(1))
  // New array instance with the same online worker IDs must not trigger a refetch.
  setWorkers([{ id: 'w1', name: 'Worker 1 renamed', online: true }, { id: 'w2', name: 'Offline', online: false }])
  await Promise.resolve()
  expect(load).toHaveBeenCalledTimes(1)
  // Bringing a second worker online triggers a refetch.
  setWorkers([{ id: 'w1', name: 'Worker 1 renamed', online: true }, { id: 'w2', name: 'Online', online: true }])
  await waitFor(() => expect(load).toHaveBeenCalledTimes(3))
})
