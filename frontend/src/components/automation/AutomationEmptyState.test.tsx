import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { deferred } from '~/test-support/async'
import { automationSpec } from '~/test-support/automationForm'
import { at, automation, checkState, forgetAutomations, known, sendAutomations, timeState } from '~/test-support/automations'
import { withPreferences } from '~/test-support/preferencesProvider'
import { AutomationEmptyState } from './AutomationEmptyState'
import { automationDialogTarget, closeAutomationDialog, refOf } from './automationShell'

const rpc = vi.hoisted(() => ({ runAutomation: vi.fn(), getAutomation: vi.fn(), listAutomationRuns: vi.fn() }))
const warn = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({ workerAutomation: rpc }))
vi.mock('~/components/common/Toast', () => ({ showWarnToastWithLoggedCause: warn }))

const ref = refOf(known())
const run = () => screen.getByRole('button', { name: 'Run Now' })

afterEach(() => {
  cleanup()
  closeAutomationDialog()
  forgetAutomations()
  vi.useRealTimers()
  vi.clearAllMocks()
})

describe('empty Automation workspace', () => {
  it('shows the schedule as it arrives, then updates the next check without promising a run', () => {
    vi.useFakeTimers({ now: new Date(2026, 11, 14, 8, 59, 45) })
    render(withPreferences(() => <AutomationEmptyState automation={ref} isOnline />))
    expect(screen.getByRole('heading')).toHaveTextContent(ref.name)
    expect(screen.getAllByText('Loading…').length).toBeGreaterThan(0)
    sendAutomations(known({ events: [
      timeState({ nextDueAt: at(new Date(2026, 11, 14, 10).toISOString()) }),
      checkState({ nextDueAt: at(new Date(2026, 11, 14, 9).toISOString()) }),
    ] }))
    expect(screen.getByText('Weekdays at 09:00 · Asia/Seoul')).toBeInTheDocument()
    expect(screen.getByText('The disk is full · Every 5 minutes')).toBeInTheDocument()
    expect(screen.getByText('Next check').nextElementSibling).toHaveTextContent('09:00')
    expect(screen.queryByText('Next run')).toBeNull()
    vi.advanceTimersByTime(30_000)
    expect(screen.getByText('Next check').nextElementSibling).toHaveTextContent('09:05')
    sendAutomations(known({ events: [] }))
    expect(screen.getByText('Manual only')).toBeInTheDocument()
    expect(screen.getByText('Not scheduled')).toBeInTheDocument()
    expect(run()).toBeEnabled()
  })

  it('keeps the cached schedule offline, disables writes and still opens the runs dialog', () => {
    const [online, setOnline] = createSignal(false)
    render(withPreferences(() => <AutomationEmptyState automation={ref} isOnline={online()} />))
    expect(screen.getByText('Status').nextElementSibling).toHaveTextContent('w-1 is offline.')
    expect(screen.queryByText('Loading…')).toBeNull()
    sendAutomations(known({ events: [timeState({ nextDueAt: at('2030-01-15T04:00:00Z') })] }))
    expect(screen.getByText(/Weekdays at/)).toBeVisible()
    expect(screen.queryByText('Next run')).toBeNull()
    expect(run()).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Edit…' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Show Runs…' }))
    expect(automationDialogTarget()).toEqual({ kind: 'runs', automation: ref })
    setOnline(true)
    expect(screen.getByText('Next run')).toBeVisible()
    expect(run()).toBeEnabled()
  })

  it('prevents a duplicate start and re-enables Run Now after the Worker refuses it', async () => {
    sendAutomations(known())
    const answer = deferred<void>()
    rpc.runAutomation.mockReturnValueOnce(answer.promise)
    render(withPreferences(() => <AutomationEmptyState automation={ref} isOnline />))
    fireEvent.click(run())
    expect(run()).toBeDisabled()
    fireEvent.click(run())
    expect(rpc.runAutomation).toHaveBeenCalledExactlyOnceWith(ref.workerId, { automationId: ref.automationId, requestId: expect.any(String), text: '' })
    answer.reject(new Error('Could not start the run'))
    await vi.waitFor(() => expect(run()).toBeEnabled())
    expect(warn).toHaveBeenCalledOnce()
  })

  it('disables a second manual run only while the first is working', async () => {
    rpc.getAutomation.mockResolvedValue({ automation: automation(), spec: automationSpec() })
    rpc.listAutomationRuns.mockResolvedValue({ runs: [{ status: AutomationRunStatus.WORKING, eventId: '' }] })
    sendAutomations(known({ workingRuns: 1 }))
    render(withPreferences(() => <AutomationEmptyState automation={ref} isOnline />))
    await vi.waitFor(() => expect(run()).toBeDisabled())
    sendAutomations(known({ workingRuns: 0 }))
    expect(run()).toBeEnabled()
  })
})
