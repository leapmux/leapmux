import type { ResetLocalStorageOptions, ResetLocalStorageResult } from '~/lib/resetLocalStorage'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { TroubleshootingDialog } from './TroubleshootingDialog'

const { desktopApp, resetLocalStorage } = vi.hoisted(() => ({
  desktopApp: { value: false },
  resetLocalStorage: vi.fn<(opts: ResetLocalStorageOptions) => Promise<ResetLocalStorageResult>>(),
}))

vi.mock('~/lib/systemInfo', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/systemInfo')>()
  return {
    ...actual,
    isDesktopApp: () => desktopApp.value,
  }
})

vi.mock('~/lib/resetLocalStorage', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/resetLocalStorage')>()
  return {
    ...actual,
    resetLocalStorage,
  }
})

beforeEach(() => {
  desktopApp.value = false
  resetLocalStorage.mockReset().mockResolvedValue({ ok: true, results: [] })
})

afterEach(() => {
  cleanup()
})

describe('TroubleshootingDialog', () => {
  it('renders browser wording by default and preserves trusted Worker keys unless opted in', async () => {
    const onClose = vi.fn()
    render(() => <TroubleshootingDialog onClose={onClose} />)

    expect(screen.getByText('Local browser storage')).toBeInTheDocument()
    expect(screen.getAllByRole('listitem').map(item => item.textContent), 'the Hub has no title, so one that no Worker has is lost').toContain('Titles of new workspaces that no Worker has yet')
    const checkbox = screen.getByTestId<HTMLInputElement>('troubleshooting-include-trust')
    expect(checkbox.checked).toBe(false)

    // Two-click ConfirmButton: first click arms without calling resetLocalStorage.
    const resetBtn = screen.getByTestId('troubleshooting-reset-storage')
    fireEvent.click(resetBtn)
    expect(resetLocalStorage).not.toHaveBeenCalled()

    // Second click confirms and passes includeTrust: false.
    fireEvent.click(resetBtn)
    await waitFor(() => {
      expect(resetLocalStorage).toHaveBeenCalledWith({ includeTrust: false })
    })
  })

  it('renders desktop wording and passes includeTrust: true when checked', async () => {
    desktopApp.value = true
    render(() => <TroubleshootingDialog onClose={() => {}} />)

    expect(screen.getByText('Local app storage')).toBeInTheDocument()
    const checkbox = screen.getByTestId<HTMLInputElement>('troubleshooting-include-trust')
    fireEvent.click(checkbox)
    expect(checkbox.checked).toBe(true)

    const resetBtn = screen.getByTestId('troubleshooting-reset-storage')
    fireEvent.click(resetBtn)
    fireEvent.click(resetBtn)
    await waitFor(() => {
      expect(resetLocalStorage).toHaveBeenCalledWith({ includeTrust: true })
    })
  })

  it('disables controls while resetting and shows an inline alert on failure', async () => {
    const pending = deferred<ResetLocalStorageResult>()
    resetLocalStorage.mockReturnValue(pending.promise)
    render(() => <TroubleshootingDialog onClose={() => {}} />)

    const resetBtn = screen.getByTestId<HTMLButtonElement>('troubleshooting-reset-storage')
    const closeBtn = screen.getByTestId<HTMLButtonElement>('troubleshooting-close')
    const checkbox = screen.getByTestId<HTMLInputElement>('troubleshooting-include-trust')

    fireEvent.click(resetBtn)
    fireEvent.click(resetBtn)

    await waitFor(() => {
      expect(resetBtn.disabled).toBe(true)
      expect(closeBtn.disabled).toBe(true)
      expect(checkbox.disabled).toBe(true)
      expect(screen.getByTestId('troubleshooting-reset-spinner')).toBeInTheDocument()
    })

    pending.resolve({
      ok: false,
      results: [{ name: 'leapmux-kv', outcome: 'blocked' }],
    })

    await waitFor(() => {
      expect(screen.getByTestId('troubleshooting-error')).toHaveTextContent('Close other LeapMux tabs')
      expect(resetBtn.disabled).toBe(false)
      expect(closeBtn.disabled).toBe(false)
    })
  })

  it('invokes onClose when Close is clicked', () => {
    const onClose = vi.fn()
    render(() => <TroubleshootingDialog onClose={onClose} />)
    fireEvent.click(screen.getByTestId('troubleshooting-close'))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('surfaces thrown errors from resetLocalStorage and re-enables controls', async () => {
    resetLocalStorage.mockRejectedValueOnce(new Error('Storage service crashed'))
    render(() => <TroubleshootingDialog onClose={() => {}} />)

    const resetBtn = screen.getByTestId<HTMLButtonElement>('troubleshooting-reset-storage')
    fireEvent.click(resetBtn)
    fireEvent.click(resetBtn)

    await waitFor(() => {
      expect(screen.getByTestId('troubleshooting-error')).toHaveTextContent('Storage service crashed')
      expect(resetBtn.disabled).toBe(false)
    })

    resetLocalStorage.mockRejectedValueOnce('unexpected')
    fireEvent.click(resetBtn)
    fireEvent.click(resetBtn)

    await waitFor(() => {
      expect(screen.getByTestId('troubleshooting-error')).toHaveTextContent('Could not reset local storage.')
    })
  })
})
