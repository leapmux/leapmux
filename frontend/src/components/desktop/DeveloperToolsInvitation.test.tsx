import type { LocalWorkerState } from '~/api/platformBridge'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { DeveloperToolsInvitation } from './DeveloperToolsInvitation'

const { claim, open, status } = vi.hoisted(() => ({
  claim: vi.fn(),
  open: vi.fn(),
  status: vi.fn(() => null as { state: LocalWorkerState } | null),
}))
vi.mock('~/api/platformBridge', () => ({
  platformBridge: { claimSetupSuggestion: claim, localWorkerStatus: status },
}))
vi.mock('~/lib/developerToolsReceipts', () => ({
  setupSession: () => ({
    check: () => undefined,
  }),
}))
vi.mock('~/components/shell/UserMenuState', () => ({ openPreferences: open }))
afterEach(() => {
  cleanup()
  claim.mockReset()
  open.mockReset()
  status.mockReset().mockReturnValue(null)
  vi.restoreAllMocks()
})

describe('DeveloperToolsInvitation', () => {
  it.each(['session change', 'unmount'])('keeps an interrupted invitation quiet (%s)', async (reason) => {
    const warning = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const request = deferred<{ claimed: boolean, temporarilyUnavailable: boolean }>()
    claim.mockReturnValue(request.promise)
    const view = render(() => <DeveloperToolsInvitation ready />)
    await waitFor(() => expect(claim).toHaveBeenCalledTimes(1))
    if (reason === 'unmount')
      view.unmount()
    const failure = reason === 'session change'
      ? new DOMException('Session changed', 'AbortError')
      : new Error('The sidecar disconnected')
    request.reject(failure)
    await expect(request.promise).rejects.toBe(failure)
    expect(warning).not.toHaveBeenCalled()
    expect(screen.queryByRole('complementary')).toBeNull()
  })

  it('waits for visible shell chrome and keeps a claim across workspace switches', async () => {
    const [chromeVisible, setChromeVisible] = createSignal(false)
    const [workspaceReady, setWorkspaceReady] = createSignal(true)
    const request = deferred<{ claimed: boolean, temporarilyUnavailable: boolean }>()
    claim.mockReturnValue(request.promise)
    render(() => <DeveloperToolsInvitation ready={chromeVisible() && workspaceReady()} />)
    expect(claim).not.toHaveBeenCalled()
    setChromeVisible(true)
    await waitFor(() => expect(claim).toHaveBeenCalledTimes(1))
    setWorkspaceReady(false)
    request.resolve({ claimed: true, temporarilyUnavailable: false })
    await request.promise
    expect(screen.queryByRole('complementary')).toBeNull()
    setWorkspaceReady(true)
    expect(await screen.findByRole('complementary')).toBeVisible()
    expect(claim).toHaveBeenCalledTimes(1)
  })

  it('retries only a confirmed startup refusal when the Worker reports readiness', async () => {
    const [state, setState] = createSignal<{ state: LocalWorkerState }>({ state: 'starting' })
    // eslint-disable-next-line solid/reactivity -- The invitation calls this accessor inside its effect.
    status.mockImplementation(state)
    claim.mockResolvedValueOnce({ claimed: false, temporarilyUnavailable: true })
      .mockResolvedValueOnce({ claimed: true, temporarilyUnavailable: false })
    render(() => <DeveloperToolsInvitation ready />)
    await waitFor(() => expect(claim).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('complementary')).toBeNull()
    setState({ state: 'connected' })
    expect(await screen.findByRole('complementary')).toBeVisible()
    expect(claim).toHaveBeenCalledTimes(2)
    setState({ state: 'starting' })
    setState({ state: 'connected' })
    expect(claim).toHaveBeenCalledTimes(2)
  })

  it('shows the invitation only to the window that won the native claim and keeps the launcher available', async () => {
    claim.mockResolvedValueOnce({ claimed: true, temporarilyUnavailable: false }).mockResolvedValueOnce({ claimed: false, temporarilyUnavailable: false })
    render(() => (
      <>
        <button type="button">Open a new agent</button>
        <DeveloperToolsInvitation ready />
        <DeveloperToolsInvitation ready />
      </>
    ))
    const button = await screen.findByRole('button', { name: 'Set up…' })
    expect(screen.getByRole('button', { name: 'Open a new agent' })).toBeEnabled()
    fireEvent.click(button)
    expect(open).toHaveBeenCalledWith('developer-tools')
    expect(screen.queryByRole('button', { name: 'Set up…' })).toBeNull()
  })

  it('dismisses the invitation banner without opening preferences', async () => {
    claim.mockResolvedValueOnce({ claimed: true, temporarilyUnavailable: false })
    render(() => <DeveloperToolsInvitation ready />)
    const dismiss = await screen.findByRole('button', { name: 'Dismiss' })
    fireEvent.click(dismiss)
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(open).not.toHaveBeenCalled()
  })
})
