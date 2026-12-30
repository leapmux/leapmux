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
        onChange={change}
      />
    ))
    expect(screen.getByText('Save this webhook event to get its URL.')).toBeVisible()
    expect(screen.queryByRole('textbox', { name: 'Webhook endpoint URL' })).toBeNull()
    fireEvent.click(screen.getByRole('radio', { name: 'Sealed Mailbox' }))
    expect(change).toHaveBeenCalledWith({ mode: AutomationWebhookMode.MAILBOX })
  })
})
