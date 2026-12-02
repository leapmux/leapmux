import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { DesktopResetRecovery } from './DesktopResetRecovery'

const mockAuth = vi.hoisted(() => ({
  error: () => null as string | null,
  retry: vi.fn<() => Promise<void>>(),
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    desktopResetError: () => mockAuth.error(),
    retryDesktopReset: () => mockAuth.retry(),
  }),
}))

describe('DesktopResetRecovery', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockAuth.error = () => null
    mockAuth.retry.mockResolvedValue(undefined)
  })

  it('renders nothing when no desktop reset error is active', () => {
    render(() => <DesktopResetRecovery />)
    expect(screen.queryByTestId('desktop-reset-recovery')).not.toBeInTheDocument()
  })

  it('renders the alert banner, disables the button while retrying, and clears when recovery succeeds', async () => {
    const [err, setErr] = createSignal<string | null>('Retry the tunnel action to finish the desktop tunnel reset. Retry desktop cleanup to finish stopping the local Worker.')
    mockAuth.error = err
    const retryDeferred = deferred<void>()
    mockAuth.retry.mockImplementation(() => retryDeferred.promise.then(() => {
      setErr(null)
    }))

    render(() => <DesktopResetRecovery />)
    const banner = screen.getByTestId('desktop-reset-recovery')
    expect(banner).toHaveAttribute('role', 'alert')
    expect(banner).toHaveAttribute('data-variant', 'warning')
    expect(banner).toHaveTextContent('Retry the tunnel action to finish the desktop tunnel reset. Retry desktop cleanup to finish stopping the local Worker.')

    const button = screen.getByRole('button', { name: 'Retry desktop cleanup' })
    fireEvent.click(button)
    expect(button).toBeDisabled()
    expect(button).toHaveTextContent('Retrying...')

    retryDeferred.resolve()
    await vi.waitFor(() => expect(screen.queryByTestId('desktop-reset-recovery')).not.toBeInTheDocument())
    expect(mockAuth.retry).toHaveBeenCalledOnce()
  })

  it('re-enables the retry button when retryDesktopReset rejects', async () => {
    mockAuth.error = () => 'Desktop session cleanup did not finish.'
    mockAuth.retry.mockRejectedValueOnce(new Error('sidecar unavailable'))

    render(() => <DesktopResetRecovery />)
    const button = screen.getByRole('button', { name: 'Retry desktop cleanup' })
    fireEvent.click(button)

    await vi.waitFor(() => expect(button).not.toBeDisabled())
    expect(button).toHaveTextContent('Retry desktop cleanup')
    expect(screen.getByTestId('desktop-reset-recovery')).toBeInTheDocument()
  })
})
