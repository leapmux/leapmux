import { cleanup, fireEvent, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AutomationAnswer, AutomationWebhookMode } from '~/generated/proto/leapmux/v1/automation_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { addEvent, automationSpec, checkEvent, form, idle, outcome, press, renderAutomationForm, saveButton, timeEvent, type } from '~/test-support/automationForm'
import { menuOptionLabels, menuTriggerText, pickMenuValue } from '~/test-support/menu'
import { reasonOf } from '~/test-support/tooltipReason'
import '~/components/chat/providers'

vi.mock('~/api/workerRpc', async () => (await import('~/test-support/automationWorker')).automationWorkerRpc)
const { AutomationDialog } = await import('./AutomationDialog')
const open = (events: NonNullable<Parameters<typeof automationSpec>[0]>['events']) => renderAutomationForm(AutomationDialog, { spec: automationSpec({ events: events! }) })

const cards = () => within(form()).queryAllByRole('group').filter(group => group.dataset.testid?.startsWith('automation-event-'))
const sentence = 'Each event starts its own run.'

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('AutomationEvents', () => {
  it('offers time, check, and webhook events with their descriptions', async () => {
    await open([])
    fireEvent.click(screen.getByTestId('automation-add-event'))
    const items = within(screen.getByTestId('automation-add-event-menu')).getAllByRole('menuitem', { hidden: true })
    expect(items.map(item => item.textContent)).toEqual(['TimeA day, a time, or cron', 'CheckA command of yours', 'WebhookAn external event'])
  })

  it('says that each event starts its own run, with more than one event only', async () => {
    await open([checkEvent()])
    expect(screen.queryByText(sentence)).toBeNull()
    await addEvent('Time')
    expect(screen.getByText(sentence)).toBeVisible()
    fireEvent.click(within(cards()[0]!).getByRole('button', { name: 'Remove Event' }))
    await idle()
    expect(screen.queryByText(sentence)).toBeNull()
    expect(cards()).toHaveLength(1)
  })

  it('opens the only event, and closes several ones', async () => {
    await open([checkEvent(), timeEvent({ timeZone: 'UTC' })])
    expect(screen.queryByLabelText('Title')).toBeNull()
    expect(cards().map(card => card.textContent)).toEqual(['The disk is fullCheck · every 5 minutes', 'Weekdays at 09:00Time · UTC'])
    await press('Edit Event', cards()[1])
    expect(within(cards()[1]!).getByLabelText('Title')).toHaveAttribute('placeholder', 'Weekdays at 09:00')
    await press('Edit Event', cards()[0])
    expect(within(cards()[0]!).getByLabelText('Title')).toHaveValue('The disk is full')
    expect(within(cards()[1]!).queryByLabelText('Title'), 'one event shows its fields').toBeNull()
  })

  it('shows the three sentences below a check', async () => {
    await open([checkEvent()])
    for (const text of [
      'LeapMux runs this command every 5 minutes. A run starts only when the check finds a problem.',
      'Exit code 0 means no problem. Codes 1 to 125 start a run. Codes 126 and above mean the check failed.',
      'Agent runs receive the output. Terminal runs do not. Do not use a command that prints text from strangers, such as titles of public issues.',
      'While the problem stays, the next run starts 30 minutes after the last one. After 3 runs, LeapMux stops and tells you.',
    ])
      expect(screen.getByText(text)).toBeVisible()
    pickMenuValue('automation-check-interval', '60')
    expect(screen.getByText(/^LeapMux runs this command every minute\./)).toBeVisible()
  })

  it('offers a stored interval that the menu does not have', async () => {
    await open([checkEvent({ intervalSeconds: 90 })])
    expect(menuTriggerText('automation-check-interval')).toBe('1 minute 30 seconds')
    expect(menuOptionLabels('automation-check-interval').slice(0, 3)).toEqual(['1 minute', '1 minute 30 seconds', '2 minutes'])
  })

  it('tests the check that stands there, with the folder of the launch', async () => {
    const { onTest } = await open([checkEvent({ command: 'old' })])
    onTest.mockResolvedValue(outcome({ answer: AutomationAnswer.RUN, exitCode: 1, durationMs: 400, output: 'curl: (22) 503' }))
    await type(screen.getByLabelText('Command'), 'new')
    await press('Test Check')
    expect(onTest.mock.calls[0]![0]).toMatchObject({ workerId: 'w-1', request: { command: { case: 'check', value: { command: 'new', shell: '', intervalSeconds: 300 } }, launch: { workingDir: '/src/payments-api' } } })
    expect(screen.getByTestId('automation-test-output')).toHaveTextContent('curl: (22) 503')
  })

  it('refuses a script above 16 KB, and two checks with one title', async () => {
    await open([checkEvent(), checkEvent({}, 'Other', 'e-2')])
    await press('Edit Event', cards()[1])
    await type(screen.getByLabelText('Title'), 'The disk is full')
    expect(within(cards()[1]!).getByRole('alert')).toHaveTextContent('Two checks have the title “The disk is full”. Give each one its own title.')
    expect(reasonOf(saveButton())).toMatch(/^Two checks have the title/)
    await type(screen.getByLabelText('Title'), 'Third')
    await type(screen.getByLabelText('Command'), 'c'.repeat(16_385))
    expect(within(cards()[1]!).getByRole('alert')).toHaveTextContent('The command has 16385 bytes. Use at most 16384.')
    expect(saveButton()).toBeDisabled()
  })

  it('offers no more than 20 events', async () => {
    await open(Array.from({ length: 20 }, (_, i) => checkEvent({}, `Check ${i}`, `e-${i}`)))
    expect(screen.getByTestId('automation-add-event')).toBeDisabled()
    expect(reasonOf(screen.getByTestId('automation-add-event'))).toBe('An Automation has at most 20 events.')
    fireEvent.click(within(cards()[0]!).getByRole('button', { name: 'Remove Event' }))
    await idle()
    expect(screen.getByTestId('automation-add-event')).toBeEnabled()
  })

  it('starts a new time on weekdays at 09:00, in the zone of this device', async () => {
    const { onSave } = await open([checkEvent()])
    await addEvent('Time')
    await press('Save')
    expect(onSave.mock.calls[0]![0].spec.events[1]).toMatchObject({ eventId: '', title: '', kind: { case: 'time', value: { expression: 'weekdays 09:00', timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone, randomDelaySeconds: 0, runAfterAbsence: true } } })
  })

  it('shows Worker validation faults inline on webhook event fields', async () => {
    const webhookEvent = {
      eventId: 'e-webhook',
      title: 'Release hook',
      kind: {
        case: 'webhook' as const,
        value: {
          mode: AutomationWebhookMode.MAILBOX,
          signatureHeader: 'X-Bad Header',
          maxRunsPerHour: 12,
          dedupWindowSeconds: 900,
        },
      },
    }
    const { onSave, onClose } = await open([webhookEvent])
    onSave.mockResolvedValueOnce({
      kind: 'refused',
      faults: [
        { field: 'events[0].webhook.mode', text: 'Use doorbell or mailbox.' },
        { field: 'events[0].webhook.signature_header', text: 'Enter a valid HTTP header name with at most 128 characters.' },
        { field: 'events[0].webhook.max_runs_per_hour', text: 'Use at most 60 runs per hour.' },
        { field: 'events[0].webhook.dedup_window_seconds', text: 'Dedup window is out of range.' },
      ],
    })
    await type(screen.getByLabelText('Signature header'), 'X-Still Bad')
    await press('Save')
    expect(onClose).not.toHaveBeenCalled()

    const card = screen.getByTestId('automation-event-webhook')
    const sigInput = within(card).getByLabelText('Signature header')
    expect(sigInput).toHaveAttribute('aria-invalid', 'true')
    expect(document.getElementById(sigInput.getAttribute('aria-describedby')!)).toHaveTextContent(
      'Enter a valid HTTP header name with at most 128 characters.',
    )

    const maxRunsInput = within(card).getByLabelText('Max runs per hour')
    expect(maxRunsInput).toHaveAttribute('aria-invalid', 'true')
    expect(document.getElementById(maxRunsInput.getAttribute('aria-describedby')!)).toHaveTextContent(
      'Use at most 60 runs per hour.',
    )

    expect(within(card).getByText('Use doorbell or mailbox.')).toHaveAttribute('role', 'alert')
    expect(within(card).getByText('Dedup window is out of range.')).toHaveAttribute('role', 'alert')

    // Editing Signature header clears its own fault while leaving the other webhook faults visible.
    await type(sigInput, 'X-Hub-Signature-256')
    expect(within(card).queryByText('Enter a valid HTTP header name with at most 128 characters.')).toBeNull()
    expect(within(card).getByText('Use at most 60 runs per hour.')).toBeVisible()
  })
})
