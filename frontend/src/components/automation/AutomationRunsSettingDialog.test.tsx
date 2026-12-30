import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { automationSettingsVersion } from './automationShell'

const rpc = vi.hoisted(() => ({
  getAutomationSettings: vi.fn(),
  setAutomationSettings: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerAutomation: rpc }))
const { AutomationRunsSettingDialog } = await import('./AutomationRunsSettingDialog')

beforeEach(() => {
  rpc.getAutomationSettings.mockResolvedValue({ settings: { keepRuns: 10 } })
  rpc.setAutomationSettings.mockResolvedValue({ settings: { keepRuns: 10 }, deletedRuns: 0 })
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.clearAllMocks()
})

describe('AutomationRunsSettingDialog', () => {
  it('loads the current keepRuns count, previews deletions on lowering via dryRun, and saves', async () => {
    vi.useFakeTimers()
    rpc.setAutomationSettings
      .mockResolvedValueOnce({ settings: { keepRuns: 3 }, deletedRuns: 7 })
      .mockResolvedValueOnce({ settings: { keepRuns: 3 }, deletedRuns: 7 })
    const onClose = vi.fn()
    const beforeVersion = automationSettingsVersion('w-1')

    render(() => <AutomationRunsSettingDialog workerId="w-1" onClose={onClose} />)
    await vi.waitFor(() => expect(screen.getByRole('spinbutton', { name: 'Finished runs to keep' })).toHaveValue(10))

    fireEvent.input(screen.getByRole('spinbutton', { name: 'Finished runs to keep' }), { target: { value: '3' } })
    await vi.advanceTimersByTimeAsync(300)

    await vi.waitFor(() => expect(screen.getByTestId('automation-keep-runs-delete-warning')).toHaveTextContent('This deletes 7 old runs'))
    expect(rpc.setAutomationSettings).toHaveBeenCalledWith('w-1', { settings: { keepRuns: 3 }, dryRun: true }, expect.any(Object))

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(rpc.setAutomationSettings).toHaveBeenLastCalledWith('w-1', { settings: { keepRuns: 3 }, dryRun: false })
    expect(automationSettingsVersion('w-1')).toBe(beforeVersion + 1)
  })

  it('loads keepRuns=0 as Keep all and validates out-of-range numbers', async () => {
    rpc.getAutomationSettings.mockResolvedValue({ settings: { keepRuns: 0 } })
    render(() => <AutomationRunsSettingDialog workerId="w-1" onClose={vi.fn()} />)

    const keepAll = await screen.findByRole('radio', { name: 'Keep all' })
    expect(keepAll).toBeChecked()
    expect(screen.queryByRole('spinbutton')).toBeNull()

    fireEvent.click(screen.getByRole('radio', { name: 'Keep a number' }))
    const input = screen.getByRole('spinbutton', { name: 'Finished runs to keep' })
    fireEvent.input(input, { target: { value: '0' } })
    expect(screen.getByRole('alert')).toHaveTextContent('Enter a whole number from 1 to')
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  })
})
