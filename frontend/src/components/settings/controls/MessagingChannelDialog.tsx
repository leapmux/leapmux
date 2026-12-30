import type { Component } from 'solid-js'
import type { NotificationWorkerOption } from './useNotificationWorkers'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { MessagingChannel } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { createEffect, createMemo, createSignal, Show } from 'solid-js'
import { workerNotificationChannel } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { NoticeBox } from '~/components/common/NoticeBox'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { MessagingChannelKind } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { formatErrorMessage } from '~/lib/errors'
import * as styles from './NotificationChannelsControl.css'

const AUTOMATIC_WORKER = '__auto__'

const PLATFORM_OPTIONS = [
  { key: MessagingChannelKind.SLACK, label: 'Slack' },
  { key: MessagingChannelKind.DISCORD, label: 'Discord' },
  { key: MessagingChannelKind.TELEGRAM, label: 'Telegram' },
] as const

export interface MessagingChannelDialogProps {
  workerId: string
  workers: readonly NotificationWorkerOption[]
  channel?: MessagingChannel | undefined
  onSaved: () => Promise<void> | void
  onClose: () => void
}

function parseUserIds(raw: string): string[] {
  return raw
    .split(',')
    .map(v => v.trim())
    .filter(Boolean)
}

export const MessagingChannelDialog: Component<MessagingChannelDialogProps> = (props) => {
  const isEditing = () => props.channel !== undefined

  const [kind, setKind] = createSignal<MessagingChannelKind>(MessagingChannelKind.SLACK)
  const [displayName, setDisplayName] = createSignal('')
  const [enabled, setEnabled] = createSignal(true)
  const [preferredWorker, setPreferredWorker] = createSignal(AUTOMATIC_WORKER)
  const [botToken, setBotToken] = createSignal('')
  const [appToken, setAppToken] = createSignal('')
  const [targetChannelId, setTargetChannelId] = createSignal('')
  const [allowedUsers, setAllowedUsers] = createSignal('')
  const [agentPrompts, setAgentPrompts] = createSignal(true)
  const [automationFailures, setAutomationFailures] = createSignal(true)
  const [notifyCommands, setNotifyCommands] = createSignal(true)
  const [turnErrors, setTurnErrors] = createSignal(true)
  const [busy, setBusy] = createSignal(false)
  const [error, setError] = createSignal('')

  createEffect(() => {
    const ch = props.channel
    setKind(ch?.kind ?? MessagingChannelKind.SLACK)
    setDisplayName(ch?.displayName ?? '')
    setEnabled(ch?.enabled ?? true)
    setPreferredWorker(ch?.preferredWorkerId || AUTOMATIC_WORKER)
    setBotToken('')
    setAppToken('')
    setTargetChannelId(ch?.targetChannelId ?? '')
    setAllowedUsers((ch?.allowedUserIds ?? []).join(', '))
    setAgentPrompts(ch?.routing?.agentPrompts ?? true)
    setAutomationFailures(ch?.routing?.automationFailures ?? true)
    setNotifyCommands(ch?.routing?.notifyCommands ?? true)
    setTurnErrors(ch?.routing?.turnErrors ?? true)
    setError('')
  })

  const workerOptions = createMemo<SelectMenuOption[]>(() => [
    { value: AUTOMATIC_WORKER, label: 'Automatic (any online Worker)' },
    ...props.workers.map(w => ({
      value: w.id,
      label: w.online ? w.name : `${w.name} (offline)`,
    })),
  ])

  const botTokenLabel = () => {
    switch (kind()) {
      case MessagingChannelKind.SLACK:
        return 'Bot token (xoxb-…)'
      case MessagingChannelKind.DISCORD:
        return 'Bot token'
      case MessagingChannelKind.TELEGRAM:
        return 'Bot token'
      default:
        return 'Bot token'
    }
  }

  const targetLabel = () =>
    kind() === MessagingChannelKind.TELEGRAM ? 'Target chat ID' : 'Target channel ID'

  const targetPlaceholder = () => {
    switch (kind()) {
      case MessagingChannelKind.SLACK:
        return 'C08AGENTALRT'
      case MessagingChannelKind.DISCORD:
        return '123456789012345678'
      case MessagingChannelKind.TELEGRAM:
        return '84729103'
      default:
        return ''
    }
  }

  const displayNamePlaceholder = () => {
    switch (kind()) {
      case MessagingChannelKind.SLACK:
        return '#agent-alerts'
      case MessagingChannelKind.DISCORD:
        return '#dev-agents'
      case MessagingChannelKind.TELEGRAM:
        return '@example_alerts_bot'
      default:
        return 'Alerts'
    }
  }

  async function handleSubmit(event: Event): Promise<void> {
    event.preventDefault()
    if (busy())
      return
    setError('')

    const name = displayName().trim() || targetChannelId().trim()
    const target = targetChannelId().trim()
    if (!name) {
      setError('Display name is required.')
      return
    }
    if (!target) {
      setError(`${targetLabel()} is required.`)
      return
    }
    if (!isEditing() && !botToken().trim()) {
      setError('Bot token is required.')
      return
    }
    if (!isEditing() && kind() === MessagingChannelKind.SLACK && !appToken().trim()) {
      setError('Slack channels require an app-level token (xapp-…).')
      return
    }

    setBusy(true)
    try {
      const settings = {
        displayName: name,
        enabled: enabled(),
        targetChannelId: target,
        allowedUserIds: parseUserIds(allowedUsers()),
        preferredWorkerId: preferredWorker() === AUTOMATIC_WORKER ? '' : preferredWorker(),
        botToken: botToken().trim(),
        appToken: kind() === MessagingChannelKind.SLACK ? appToken().trim() : '',
        routing: {
          agentPrompts: agentPrompts(),
          automationFailures: automationFailures(),
          notifyCommands: notifyCommands(),
          turnErrors: turnErrors(),
          includeCommandPreview: props.channel?.routing?.includeCommandPreview ?? false,
        },
      }
      if (props.channel) {
        await workerNotificationChannel.updateMessagingChannel(props.workerId, {
          channelId: props.channel.id,
          expectedChangeId: props.channel.configChangeId,
          settings,
        })
      }
      else {
        await workerNotificationChannel.createMessagingChannel(props.workerId, {
          kind: kind(),
          settings,
        })
      }
      await props.onSaved()
      props.onClose()
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Could not save the messaging channel.'))
    }
    finally {
      setBusy(false)
    }
  }

  async function handleDelete(): Promise<void> {
    if (!props.channel || busy())
      return
    setBusy(true)
    setError('')
    try {
      await workerNotificationChannel.deleteMessagingChannel(props.workerId, {
        channelId: props.channel.id,
        expectedChangeId: props.channel.configChangeId,
      })
      await props.onSaved()
      props.onClose()
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Could not delete the messaging channel.'))
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title={isEditing() ? 'Edit Messaging Channel' : 'Add Messaging Channel'}
      class={styles.dialog}
      busy={busy()}
      onClose={props.onClose}
      data-testid="messaging-channel-dialog"
    >
      <form onSubmit={e => void handleSubmit(e)}>
        <section class={styles.dialogFields}>
          <p class={styles.dialogSubtitle}>
            Tokens sync end-to-end encrypted across your Workers via AccountStore (the Hub never reads them) and are never shown again after saving.
          </p>

          <Show when={error()}>
            {msg => <NoticeBox warning>{msg()}</NoticeBox>}
          </Show>

          <div class={styles.formGrid}>
            <div class={styles.field}>
              <span class={styles.fieldLabel}>Platform</span>
              <PillGroup
                label="Platform"
                options={PLATFORM_OPTIONS}
                selectedKey={kind()}
                onSelect={(next: MessagingChannelKind) => setKind(next)}
                disabled={isEditing() || busy()}
              />
            </div>

            <div class={styles.field}>
              <span class={styles.fieldLabel}>Preferred listener Worker</span>
              <SelectMenu
                value={preferredWorker()}
                options={workerOptions()}
                onChange={setPreferredWorker}
                emptyLabel="No Workers available"
                ariaLabel="Preferred listener Worker"
                disabled={busy()}
                variant="field"
              />
            </div>

            <label class={`${styles.field} ${styles.fieldFull}`}>
              <span class={styles.fieldLabel}>Display name</span>
              <input
                type="text"
                class={styles.fieldInput}
                value={displayName()}
                placeholder={displayNamePlaceholder()}
                disabled={busy()}
                onInput={e => setDisplayName(e.currentTarget.value)}
              />
            </label>

            <label class={kind() === MessagingChannelKind.SLACK ? styles.field : `${styles.field} ${styles.fieldFull}`}>
              <span class={styles.fieldLabel}>{botTokenLabel()}</span>
              <input
                type="password"
                class={styles.fieldInput}
                autocomplete="off"
                value={botToken()}
                placeholder={isEditing() ? 'Leave blank to keep existing token' : 'Paste bot token'}
                disabled={busy()}
                onInput={e => setBotToken(e.currentTarget.value)}
              />
            </label>

            <Show when={kind() === MessagingChannelKind.SLACK}>
              <label class={styles.field}>
                <span class={styles.fieldLabel}>App-level token (xapp-…)</span>
                <input
                  type="password"
                  class={styles.fieldInput}
                  autocomplete="off"
                  value={appToken()}
                  placeholder={isEditing() ? 'Leave blank to keep existing token' : 'Paste xapp- token'}
                  disabled={busy()}
                  onInput={e => setAppToken(e.currentTarget.value)}
                />
              </label>
            </Show>

            <label class={styles.field}>
              <span class={styles.fieldLabel}>{targetLabel()}</span>
              <input
                type="text"
                class={styles.fieldInput}
                value={targetChannelId()}
                placeholder={targetPlaceholder()}
                disabled={busy()}
                onInput={e => setTargetChannelId(e.currentTarget.value)}
              />
            </label>

            <label class={styles.field}>
              <span class={styles.fieldLabel}>Allowed user IDs (comma-separated)</span>
              <input
                type="text"
                class={styles.fieldInput}
                value={allowedUsers()}
                placeholder={kind() === MessagingChannelKind.TELEGRAM ? '42, 84' : 'U01TRUSTIN'}
                disabled={busy()}
                onInput={e => setAllowedUsers(e.currentTarget.value)}
              />
            </label>
          </div>

          <div class={styles.checksGroup}>
            <span class={styles.fieldLabel}>Send alerts for</span>
            <div class={styles.checksRow}>
              <label class={styles.checkLabel}>
                <input type="checkbox" checked={agentPrompts()} disabled={busy()} onChange={e => setAgentPrompts(e.currentTarget.checked)} />
                <span>Agent prompts &amp; questions</span>
              </label>
              <label class={styles.checkLabel}>
                <input type="checkbox" checked={automationFailures()} disabled={busy()} onChange={e => setAutomationFailures(e.currentTarget.checked)} />
                <span>Automation failures</span>
              </label>
              <label class={styles.checkLabel}>
                <input type="checkbox" checked={notifyCommands()} disabled={busy()} onChange={e => setNotifyCommands(e.currentTarget.checked)} />
                <span>
                  <code>leapmux notify</code>
                </span>
              </label>
              <label class={styles.checkLabel}>
                <input type="checkbox" checked={turnErrors()} disabled={busy()} onChange={e => setTurnErrors(e.currentTarget.checked)} />
                <span>Turn errors</span>
              </label>
            </div>
            <Show when={isEditing()}>
              <label class={styles.checkLabel}>
                <input type="checkbox" checked={enabled()} disabled={busy()} onChange={e => setEnabled(e.currentTarget.checked)} />
                <span>Channel enabled</span>
              </label>
            </Show>
          </div>

          <NoticeBox>
            Only one online Worker holds the inbound listener at a time and automatically fails over if that machine goes offline. Secret prompts always send link-only alerts with no action buttons.
          </NoticeBox>
        </section>

        <footer class={`${actionsFooter} ${styles.dialogFooter}`}>
          <Show when={isEditing()}>
            <ConfirmButton
              class="outline"
              data-variant="danger"
              confirmLabel="Confirm Delete"
              disabled={busy()}
              onClick={() => void handleDelete()}
            >
              Delete Channel
            </ConfirmButton>
          </Show>
          <div class={styles.dialogFooterRight}>
            <button type="button" class="outline" disabled={busy()} onClick={() => props.onClose()}>
              Cancel
            </button>
            <button type="submit" disabled={busy()} data-testid="messaging-channel-save-button">
              {busy() ? 'Saving…' : 'Save Channel'}
            </button>
          </div>
        </footer>
      </form>
    </Dialog>
  )
}
