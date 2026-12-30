import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { expect, it, vi } from 'vitest'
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
  fireEvent.keyDown(screen.getByRole('button', { name: 'Close Overview' }), { key: 'Escape' })
  expect(opener).toHaveFocus()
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
