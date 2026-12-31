import type { Component } from 'solid-js'
import type { WebhookDraft } from './automationForm'
import { createSignal, createUniqueId, Show } from 'solid-js'
import { workerAutomation } from '~/api/workerRpc'
import { LabeledField } from '~/components/common/LabeledField'
import { NoticeBox } from '~/components/common/NoticeBox'
import { PillGroup } from '~/components/common/PillGroup'
import { AUTOMATION_DOORBELL_PATH, AUTOMATION_MAILBOX_PATH } from '~/generated/contracts/wire'
import { AutomationWebhookMode } from '~/generated/proto/leapmux/v1/automation_pb'
import { useCopyButton } from '~/hooks/useCopyButton'
import { hubPageUrl } from '~/lib/hubSite'
import { automationsStore } from '~/stores/automations.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'

export interface WebhookEventFieldsProps {
  value: WebhookDraft
  eventId: string
  automationId: string
  workerId: string
  /** The fault of a value, by its key in the file. */
  faultAt: (key: string) => string | undefined
  onChange: (patch: Partial<Omit<WebhookDraft, 'kind'>>) => void
}

export const WebhookEventFields: Component<WebhookEventFieldsProps> = (props) => {
  const ids = { signatureHeader: createUniqueId(), maxRuns: createUniqueId() }
  const [generated, setGenerated] = createSignal('')
  const [configured, setConfigured] = createSignal<boolean>()
  const [working, setWorking] = createSignal(false)
  const [error, setError] = createSignal('')
  const mailbox = () => props.value.mode === AutomationWebhookMode.MAILBOX
  const modeFault = () => props.faultAt('webhook.mode')
  const signatureHeaderFault = () => props.faultAt('webhook.signature_header')
  const maxRunsFault = () => props.faultAt('webhook.max_runs_per_hour')
  const dedupFault = () => props.faultAt('webhook.dedup_window_seconds')
  const current = () => automationsStore.find(props.automationId)
  const state = () => current()?.automation.events.find(({ eventId }) => eventId === props.eventId)?.kind
  const saved = () => {
    const event = state()
    return props.automationId !== '' && event?.case === 'webhook' && event.value.webhook?.mode === props.value.mode
      ? event.value
      : undefined
  }
  const hasSecret = () => configured() ?? saved()?.hasSecret ?? false
  const canSetSecret = () => current()?.online === true && !!props.value.signatureHeader.trim()
    && saved()?.webhook?.signatureHeader === props.value.signatureHeader.trim()
  const endpoint = () => saved() && hubPageUrl((mailbox() ? AUTOMATION_MAILBOX_PATH : AUTOMATION_DOORBELL_PATH)
    .replace('{worker_id}', encodeURIComponent(props.workerId))
    .replace('{automation_id}', encodeURIComponent(props.automationId))
    .replace('{event_id}', encodeURIComponent(props.eventId)))
  const copyEndpoint = useCopyButton(endpoint)
  const copySecret = useCopyButton(generated)

  async function changeSecret(clear: boolean): Promise<void> {
    if (!canSetSecret() || working())
      return
    setWorking(true)
    setGenerated('')
    setError('')
    try {
      const response = await workerAutomation.setAutomationWebhookSecret(props.workerId, {
        automationId: props.automationId,
        eventId: props.eventId,
        operation: clear ? { case: 'clear', value: true } : { case: 'generate', value: true },
      }, { retryUnavailable: false })
      setConfigured(response.hasSecret)
      setGenerated(response.generatedSecret)
    }
    catch (err) {
      setError(err instanceof Error ? err.message : 'Could not update the signing secret')
    }
    finally {
      setWorking(false)
    }
  }

  return (
    <div class={styles.group}>
      <PillGroup
        label="Delivery mode"
        options={[
          { key: AutomationWebhookMode.DOORBELL, label: 'Doorbell' },
          { key: AutomationWebhookMode.MAILBOX, label: 'Sealed Mailbox' },
        ]}
        selectedKey={props.value.mode}
        onSelect={mode => props.onChange({ mode })}
        small
      />
      <Show when={modeFault()}>
        {text => <div role="alert" tabIndex={-1} data-fault class={errorText}>{text()}</div>}
      </Show>
      <p class={styles.note}>
        {mailbox()
          ? 'The Hub queues sealed events for up to 24 hours while the Worker is offline.'
          : 'Send an empty request while the Worker is online.'}
      </p>
      <Show when={endpoint()} fallback={<p class={styles.note}>Save this webhook event to get its URL.</p>}>
        {value => (
          <LabeledField label="Webhook endpoint URL">
            <div class={styles.webhookEndpointRow}>
              <textarea aria-label="Webhook endpoint URL" class={styles.webhookEndpoint} readonly value={value()} rows={2} />
              <button type="button" class="outline small" onClick={() => void copyEndpoint.copy()}>{copyEndpoint.copied() ? 'Copied' : 'Copy'}</button>
            </div>
          </LabeledField>
        )}
      </Show>
      <p class={styles.note}>{`Requires a bearer with the ${mailbox() ? 'automation:deposit' : 'automation:fire'} permission.`}</p>
      <div class={styles.row}>
        <Show when={mailbox()}>
          <LabeledField
            class={styles.webhookField}
            label="Signature header"
            error={signatureHeaderFault() ?? null}
            errorId={ids.signatureHeader}
          >
            <input
              aria-label="Signature header"
              value={props.value.signatureHeader}
              placeholder="X-Hub-Signature-256"
              aria-invalid={signatureHeaderFault() !== undefined}
              aria-describedby={signatureHeaderFault() === undefined ? undefined : ids.signatureHeader}
              onInput={e => props.onChange({ signatureHeader: e.currentTarget.value })}
            />
          </LabeledField>
        </Show>
        <LabeledField
          class={styles.webhookField}
          label="Max runs per hour"
          error={maxRunsFault() ?? null}
          errorId={ids.maxRuns}
        >
          <input
            aria-label="Max runs per hour"
            type="number"
            min={0}
            max={4294967295}
            value={props.value.maxRunsPerHour || ''}
            placeholder="12"
            aria-invalid={maxRunsFault() !== undefined}
            aria-describedby={maxRunsFault() === undefined ? undefined : ids.maxRuns}
            onInput={e => props.onChange({ maxRunsPerHour: Math.min(4294967295, Math.max(0, Math.floor(e.currentTarget.valueAsNumber || 0))) })}
          />
        </LabeledField>
      </div>
      <Show when={!mailbox() && signatureHeaderFault()}>
        {text => <div role="alert" tabIndex={-1} data-fault class={errorText}>{text()}</div>}
      </Show>
      <Show when={dedupFault()}>
        {text => <div role="alert" tabIndex={-1} data-fault class={errorText}>{text()}</div>}
      </Show>
      <Show when={mailbox() && props.value.signatureHeader.trim()}>
        <div class={styles.webhookRow}>
          <span class={styles.webhookSecretStatus}>{hasSecret() ? 'Signing secret configured' : 'Signing secret required'}</span>
          <div class={styles.webhookSecretActions}>
            <button type="button" class="outline small" disabled={!canSetSecret() || working()} onClick={() => void changeSecret(false)}>{hasSecret() ? 'Rotate Secret' : 'Generate Secret'}</button>
            <Show when={hasSecret()}>
              <button type="button" class="outline small" disabled={!canSetSecret() || working()} onClick={() => void changeSecret(true)}>Clear</button>
            </Show>
          </div>
        </div>
        <Show when={!canSetSecret()}>
          <p class={styles.note}>
            {current()?.online === false
              ? 'Bring this Worker online to manage its signing secret.'
              : 'Save this signature header before generating or changing its signing secret.'}
          </p>
        </Show>
        <Show when={generated()}>
          {value => (
            <NoticeBox actions={<button type="button" class="outline small" onClick={() => void copySecret.copy()}>{copySecret.copied() ? 'Copied' : 'Copy'}</button>}>
              <input readOnly aria-label="Generated signing secret" value={value()} />
              Copy this secret now. The Worker shows it once.
            </NoticeBox>
          )}
        </Show>
      </Show>
      <Show when={error()}>{message => <NoticeBox warning>{message()}</NoticeBox>}</Show>
    </div>
  )
}
