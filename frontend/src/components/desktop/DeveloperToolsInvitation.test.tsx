import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { DeveloperToolsInvitation } from './DeveloperToolsInvitation'

const { claim, open } = vi.hoisted(() => ({
  claim: vi.fn(),
  open: vi.fn(),
}))
vi.mock('~/api/platformBridge', () => ({
  platformBridge: { claimSetupSuggestion: claim },
}))
vi.mock('~/lib/developerToolsReceipts', () => ({
  setupSession: () => ({
    check: () => undefined,
  }),
}))
vi.mock('~/components/shell/UserMenuState', () => ({ openPreferences: open }))
afterEach(cleanup)

describe('DeveloperToolsInvitation', () => {
  it('shows the invitation only to the window that won the native claim and keeps the launcher available', async () => {
    claim.mockResolvedValueOnce(true).mockResolvedValueOnce(false)
    render(() => (
      <>
        <button type="button">Open a new agent</button>
        <DeveloperToolsInvitation />
        <DeveloperToolsInvitation />
      </>
    ))
    const button = await screen.findByRole('button', { name: 'Review' })
    expect(screen.getByRole('button', { name: 'Open a new agent' })).toBeEnabled()
    fireEvent.click(button)
    expect(open).toHaveBeenCalledWith('developer-tools')
    expect(screen.queryByRole('button', { name: 'Review' })).toBeNull()
  })
})
