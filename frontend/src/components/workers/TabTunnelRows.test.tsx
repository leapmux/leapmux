/// <reference types="vitest/globals" />
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { TabTunnelView } from '~/stores/tabTunnel.store'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { makeTabTunnel } from '~/test-support/tabTunnels'
import { TabTunnelRows } from './TabTunnelRows'

const authState = vi.hoisted(() => ({
  setUserId: undefined as undefined | ((id: string | undefined) => void),
  scope: undefined as undefined | (() => WorkerTrustScope),
}))
vi.mock('~/context/AuthContext', async () => {
  const { createTestWorkerTrustState } = await import('~/test-support/workerTrust')
  const state = createTestWorkerTrustState()
  authState.scope = state.scope
  authState.setUserId = state.setUserId
  return {
    useAuth: () => ({ workerTrustScope: state.scope }),
  }
})

// The menu is a popover, and jsdom has no Popover API.
beforeAll(() => {
  HTMLElement.prototype.showPopover = vi.fn()
  HTMLElement.prototype.hidePopover = vi.fn()
  HTMLElement.prototype.togglePopover = vi.fn()
})

beforeEach(() => {
  authState.setUserId?.('user-1')
})

const first = makeTabTunnel({ sessionId: 's1' })
const second = makeTabTunnel({ sessionId: 's2', targetPort: 8080 })

function renderRows(initial: TabTunnelView[], onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>().mockResolvedValue(undefined)) {
  const [tunnels, setTunnels] = createSignal(initial)
  render(() => (
    <TabTunnelRows
      tunnels={tunnels()}
      label={t => `Label of ${t.sessionId}`}
      onStop={onStop}
    />
  ))
  return { onStop, setTunnels }
}

/** Choose `Stop...` in the menu of the row at `index`. */
function chooseStop(index: number) {
  const row = screen.getAllByTestId('tab-tunnel-row')[index]!
  row.querySelector<HTMLElement>('button')!.click()
  fireEvent.click(screen.getAllByText('Stop...')[index]!)
}

/** Confirm the open Stop dialog. A danger action takes one click to arm it. */
function confirmStop() {
  const confirm = screen.getByTestId('confirm-stop-tab-tunnel')
  fireEvent.click(confirm)
  fireEvent.click(confirm)
}

describe('TabTunnelRows', () => {
  it('renders one row for each session', () => {
    renderRows([first, second])

    const rows = screen.getAllByTestId('tab-tunnel-row')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent('Label of s1 → 127.0.0.1:5432')
    expect(rows[1]).toHaveTextContent('Label of s2 → 127.0.0.1:8080')
  })

  // The CLI prints the same address as `[::1]:8080`. Without the brackets, a
  // reader cannot tell where the address ends and the port starts.
  it('brackets an IPv6 target address', () => {
    renderRows([
      { ...first, targetAddr: '::1', targetPort: 8080 },
    ])

    expect(screen.getByTestId('tab-tunnel-row')).toHaveTextContent('Label of s1 → [::1]:8080')
    chooseStop(0)
    expect(screen.getByRole('dialog')).toHaveTextContent('Stop the tunnel Label of s1 → [::1]:8080?')
  })

  it('renders nothing without a session', () => {
    renderRows([])

    expect(screen.queryByTestId('tab-tunnel-row')).not.toBeInTheDocument()
    expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument()
  })

  it('asks before it stops a tunnel', () => {
    const { onStop } = renderRows([first, second])

    chooseStop(0)

    expect(screen.getByText('Stop tunnel')).toBeInTheDocument()
    expect(screen.getByRole('dialog')).toHaveTextContent('Stop the tunnel Label of s1 → 127.0.0.1:5432?')
    expect(screen.getByRole('dialog')).toHaveTextContent('The command that opened it ends.')
    expect(onStop).not.toHaveBeenCalled()
  })

  it('calls its stop function with the session of the row', async () => {
    const { onStop } = renderRows([first, second])

    chooseStop(1)
    confirmStop()

    await vi.waitFor(() => expect(onStop).toHaveBeenCalledExactlyOnceWith(second))
  })

  // The Worker's next list drops the row. The dialog does not wait for it.
  it('closes the dialog when the stop succeeds', async () => {
    renderRows([first])

    chooseStop(0)
    confirmStop()

    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())
    expect(screen.getAllByTestId('tab-tunnel-row')).toHaveLength(1)
  })

  it('shows a failed stop and keeps the dialog', async () => {
    const onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>().mockRejectedValue(new Error('the worker is offline'))
    renderRows([first], onStop)

    chooseStop(0)
    confirmStop()

    await vi.waitFor(() => {
      expect(screen.getByTestId('tab-tunnel-stop-error')).toHaveTextContent('the worker is offline')
    })
    // Still there, so the reason is readable and the stop can be tried again.
    expect(screen.getByText('Stop tunnel')).toBeInTheDocument()
    expect(onStop).toHaveBeenCalledOnce()
  })

  // The command ended, the tab closed, or another window stopped the session.
  it('closes the dialog when the session leaves the list', async () => {
    const { onStop, setTunnels } = renderRows([first, second])

    chooseStop(0)
    expect(screen.getByText('Stop tunnel')).toBeInTheDocument()
    setTunnels([second])

    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())
    expect(onStop).not.toHaveBeenCalled()
  })

  it('closes the dialog without a call after the account changed', async () => {
    const { onStop } = renderRows([first])

    chooseStop(0)
    expect(screen.getByText('Stop tunnel')).toBeInTheDocument()
    authState.setUserId?.('user-2')

    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())
    expect(onStop).not.toHaveBeenCalled()
  })

  // The answer of a stop that the old account started must not close or
  // change a dialog of the new account.
  it('ignores the result of a stop after the account changed', async () => {
    const pending = deferred<void>()
    const onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>().mockReturnValue(pending.promise)
    renderRows([first], onStop)

    chooseStop(0)
    confirmStop()
    await vi.waitFor(() => expect(onStop).toHaveBeenCalledOnce())
    authState.setUserId?.('user-2')
    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())

    chooseStop(0)
    pending.reject(new Error('late failure'))
    await Promise.resolve()

    expect(screen.getByText('Stop tunnel')).toBeInTheDocument()
    expect(screen.queryByTestId('tab-tunnel-stop-error')).not.toBeInTheDocument()
  })

  it('closes the dialog on cancel without a call', async () => {
    const { onStop } = renderRows([first])

    chooseStop(0)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())
    expect(onStop).not.toHaveBeenCalled()
    expect(screen.getAllByTestId('tab-tunnel-row')).toHaveLength(1)
  })

  it('opens no dialog without an account', () => {
    const { onStop } = renderRows([first])
    authState.setUserId?.(undefined)

    chooseStop(0)

    expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument()
    expect(onStop).not.toHaveBeenCalled()
  })

  // The view of the Stop dialog: the Stop button shows a spinner while the
  // request runs.
  it('shows a spinner in the stop button while the stop runs', async () => {
    const pending = deferred<void>()
    const onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>().mockReturnValue(pending.promise)
    renderRows([first], onStop)
    const spinner = () => within(screen.getByTestId('confirm-stop-tab-tunnel')).queryByTestId('confirm-dialog-spinner')

    chooseStop(0)
    expect(spinner()).not.toBeInTheDocument()
    confirmStop()

    await vi.waitFor(() => expect(spinner()).toBeInTheDocument())
    expect(screen.getByTestId('confirm-stop-tab-tunnel')).toBeDisabled()
    pending.resolve()
    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())
  })

  it('removes the spinner when the stop fails', async () => {
    const onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>().mockRejectedValue(new Error('the worker is offline'))
    renderRows([first], onStop)

    chooseStop(0)
    confirmStop()

    await vi.waitFor(() => expect(screen.getByTestId('tab-tunnel-stop-error')).toBeInTheDocument())
    expect(screen.queryByTestId('confirm-dialog-spinner')).not.toBeInTheDocument()
    expect(screen.getByTestId('confirm-stop-tab-tunnel')).toBeEnabled()
  })

  it('calls its stop function once while a stop runs', async () => {
    const pending = deferred<void>()
    const onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>().mockReturnValue(pending.promise)
    renderRows([first], onStop)

    chooseStop(0)
    confirmStop()
    await vi.waitFor(() => expect(onStop).toHaveBeenCalledOnce())
    // The request still runs. A further confirm must not start a second one.
    confirmStop()
    pending.resolve()

    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())
    expect(onStop).toHaveBeenCalledOnce()
  })

  it('clears a failed stop when the next try succeeds', async () => {
    const onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>()
      .mockRejectedValueOnce(new Error('the worker is offline'))
      .mockResolvedValueOnce(undefined)
    renderRows([first], onStop)

    chooseStop(0)
    confirmStop()
    await vi.waitFor(() => expect(screen.getByTestId('tab-tunnel-stop-error')).toBeInTheDocument())
    confirmStop()

    await vi.waitFor(() => expect(screen.queryByText('Stop tunnel')).not.toBeInTheDocument())
    expect(screen.queryByTestId('tab-tunnel-stop-error')).not.toBeInTheDocument()
    expect(onStop).toHaveBeenCalledTimes(2)
    expect(onStop).toHaveBeenLastCalledWith(first)
  })

  it('shows a fallback text for a failure that is not an error', async () => {
    const onStop = vi.fn<(tunnel: TabTunnelView) => Promise<void>>().mockRejectedValue('offline')
    renderRows([first], onStop)

    chooseStop(0)
    confirmStop()

    await vi.waitFor(() => {
      expect(screen.getByTestId('tab-tunnel-stop-error')).toHaveTextContent('Could not stop the tunnel. Try again.')
    })
    expect(screen.getByText('Stop tunnel')).toBeInTheDocument()
  })
})
