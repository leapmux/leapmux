import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { AutomationWebhookMode } from '~/generated/proto/leapmux/v1/automation_pb'
import { WebhookEventFields } from './WebhookEventFields'

describe('WebhookEventFields', () => {
  it('offers mailbox mode and asks for a save before showing an endpoint', () => {
    const change = vi.fn()
    render(() => (
      <WebhookEventFields
        value={{ kind: 'webhook', mode: AutomationWebhookMode.DOORBELL, signatureHeader: '', maxRunsPerHour: 0, dedupWindowSeconds: 0 }}
        automationId=""
        workerId="worker-1"
        eventId="draft-event"
        faultAt={() => undefined}
        onChange={change}
      />
    ))
    expect(screen.getByText('Save this webhook event to get its URL.')).toBeVisible()
    expect(screen.queryByRole('textbox', { name: 'Webhook endpoint URL' })).toBeNull()
    fireEvent.click(screen.getByRole('radio', { name: 'Sealed Mailbox' }))
    expect(change).toHaveBeenCalledWith({ mode: AutomationWebhookMode.MAILBOX })
  })

  it('renders inline validation faults with aria-invalid and aria-describedby', () => {
    const faults: Record<string, string> = {
      'webhook.mode': 'Use doorbell or mailbox.',
      'webhook.signature_header': 'Enter a valid HTTP header name with at most 128 characters.',
      'webhook.max_runs_per_hour': 'Use at most 60 runs per hour.',
      'webhook.dedup_window_seconds': 'Dedup window must be positive.',
    }
    render(() => (
      <WebhookEventFields
        value={{ kind: 'webhook', mode: AutomationWebhookMode.MAILBOX, signatureHeader: 'Bad Header', maxRunsPerHour: 120, dedupWindowSeconds: 0 }}
        automationId=""
        workerId="worker-1"
        eventId="draft-event"
        faultAt={key => faults[key]}
        onChange={vi.fn()}
      />
    ))

    const sigInput = screen.getByLabelText('Signature header')
    expect(sigInput).toHaveAttribute('aria-invalid', 'true')
    const sigAlert = document.getElementById(sigInput.getAttribute('aria-describedby')!)
    expect(sigAlert).toHaveAttribute('role', 'alert')
    expect(sigAlert).toHaveTextContent(faults['webhook.signature_header']!)

    const maxRunsInput = screen.getByLabelText('Max runs per hour')
    expect(maxRunsInput).toHaveAttribute('aria-invalid', 'true')
    const maxRunsAlert = document.getElementById(maxRunsInput.getAttribute('aria-describedby')!)
    expect(maxRunsAlert).toHaveAttribute('role', 'alert')
    expect(maxRunsAlert).toHaveTextContent(faults['webhook.max_runs_per_hour']!)

    expect(screen.getByText(faults['webhook.mode']!)).toHaveAttribute('role', 'alert')
    expect(screen.getByText(faults['webhook.dedup_window_seconds']!)).toHaveAttribute('role', 'alert')
  })

  it('shows a signature_header fault even when switched to doorbell mode', () => {
    render(() => (
      <WebhookEventFields
        value={{ kind: 'webhook', mode: AutomationWebhookMode.DOORBELL, signatureHeader: 'X-Hub-Signature-256', maxRunsPerHour: 0, dedupWindowSeconds: 0 }}
        automationId=""
        workerId="worker-1"
        eventId="draft-event"
        faultAt={key => key === 'webhook.signature_header' ? 'Only a sealed mailbox can verify a signature.' : undefined}
        onChange={vi.fn()}
      />
    ))

    expect(screen.queryByLabelText('Signature header')).toBeNull()
    expect(screen.getByRole('alert')).toHaveTextContent('Only a sealed mailbox can verify a signature.')
  })
})
