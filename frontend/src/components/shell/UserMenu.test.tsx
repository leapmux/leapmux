import { render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { UserMenuDialogs } from './UserMenu'

const auth = vi.hoisted(() => ({
  isAuthenticated: () => true,
  workerTrustScope: () => ({ userId: 'account-a' }),
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => auth,
}))
vi.mock('~/components/settings/PreferencesDialog', () => ({
  PreferencesDialog: (props: { category: string }) => (
    <input aria-label={props.category} value="13" />
  ),
}))
vi.mock('./UserMenuState', () => ({
  showPreferencesDialog: () => 'terminal',
  openPreferences: vi.fn(),
  closePreferences: vi.fn(),
}))

describe('UserMenuDialogs', () => {
  it('discards the open draft when a different session is adopted', () => {
    const [scope, setScope] = createSignal({ userId: 'account-a' })
    auth.workerTrustScope = scope
    render(() => <UserMenuDialogs />)
    const previous = screen.getByRole<HTMLInputElement>('textbox', { name: 'terminal' })
    previous.value = '16.75'

    setScope({ userId: 'account-b' })

    const input = screen.getByRole('textbox', { name: 'terminal' })
    expect(previous.isConnected).toBe(false)
    expect(input).toHaveValue('13')
  })
})
