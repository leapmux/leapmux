import type { Component } from 'solid-js'
import type { SettingBinding } from '../types'
import type { NotificationWorkerOption } from './useNotificationWorkers'
import type { MessagingChannel } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { workerNotificationChannel } from '~/api/workerRpc'
import { NoticeBox } from '~/components/common/NoticeBox'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { MessagingChannelKind, MessagingChannelStatus } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { formatErrorMessage } from '~/lib/errors'
import { pluralize } from '~/lib/plural'
import { notificationChannelsStore } from '~/stores/notificationChannels.store'
import { MessagingChannelDialog } from './MessagingChannelDialog'
import * as styles from './NotificationChannelsControl.css'
import { useNotificationWorkers } from './useNotificationWorkers'

export interface MessagingChannelsControlProps {
  binding?: SettingBinding | undefined
  workers?: readonly NotificationWorkerOption[] | undefined
}

function platformLabel(kind: MessagingChannelKind): string {
  switch (kind) {
    case MessagingChannelKind.SLACK:
      return 'Slack'
    case MessagingChannelKind.DISCORD:
      return 'Discord'
    case MessagingChannelKind.TELEGRAM:
      return 'Telegram'
    default:
      return 'Channel'
  }
}

function transportLabel(kind: MessagingChannelKind): string {
  switch (kind) {
    case MessagingChannelKind.SLACK:
      return 'Socket Mode'
    case MessagingChannelKind.DISCORD:
      return 'Bot Gateway'
    case MessagingChannelKind.TELEGRAM:
      return 'Bot API'
    default:
      return ''
  }
}

function workerLabel(workers: readonly NotificationWorkerOption[], workerId: string): string {
  return workers.find(w => w.id === workerId)?.name ?? workerId
}

function channelSubtitle(channel: MessagingChannel, workers: readonly NotificationWorkerOption[]): string {
  const parts: string[] = []
  const transport = transportLabel(channel.kind)
  if (transport)
    parts.push(transport)
  if (channel.preferredWorkerId)
    parts.push(`Preferred: ${workerLabel(workers, channel.preferredWorkerId)} (auto-failover)`)
  else
    parts.push('All Workers')

  const routes: string[] = []
  if (channel.routing?.agentPrompts)
    routes.push('Prompts')
  if (channel.routing?.automationFailures)
    routes.push('Automation failures')
  if (channel.routing?.notifyCommands)
    routes.push('Notify')
  if (channel.routing?.turnErrors)
    routes.push('Turn errors')
  if (routes.length > 0)
    parts.push(routes.join(', '))

  if (channel.kind === MessagingChannelKind.TELEGRAM && channel.targetChannelId) {
    parts.push(`Chat ${channel.targetChannelId}`)
  }
  else if (channel.allowedUserIds.length > 0) {
    parts.push(`${channel.allowedUserIds.length} ${pluralize(channel.allowedUserIds.length, 'allowed user')}`)
  }
  else {
    parts.push('Link-only alerts')
  }
  return parts.join(' · ')
}

function statusBadge(
  channel: MessagingChannel,
  workers: readonly NotificationWorkerOption[],
): { label: string, tone: 'neutral' | 'success' | 'warning' | 'danger' } {
  if (!channel.enabled || channel.status === MessagingChannelStatus.DISABLED)
    return { label: 'Disabled', tone: 'neutral' }
  if (channel.status === MessagingChannelStatus.ERROR)
    return { label: 'Error', tone: 'danger' }
  if (channel.activeListenerWorkerId) {
    return {
      label: `Listening on ${workerLabel(workers, channel.activeListenerWorkerId)}`,
      tone: 'success',
    }
  }
  if (channel.status === MessagingChannelStatus.CONNECTING)
    return { label: 'Connecting…', tone: 'warning' }
  return { label: 'Standby', tone: 'neutral' }
}

export const MessagingChannelsControl: Component<MessagingChannelsControlProps> = (props) => {
  const workers = useNotificationWorkers(() => props.workers)
  const [dialogOpen, setDialogOpen] = createSignal(false)
  const [editing, setEditing] = createSignal<MessagingChannel | undefined>(undefined)
  const [testingId, setTestingId] = createSignal('')
  const [error, setError] = createSignal('')

  const onlineWorker = createMemo(() => workers().find(w => w.online))

  createEffect(() => {
    const worker = onlineWorker()
    if (worker)
      void notificationChannelsStore.refreshChannels(worker.id)
  })

  async function handleTest(channel: MessagingChannel): Promise<void> {
    const worker = onlineWorker()
    if (!worker || testingId())
      return
    setTestingId(channel.id)
    setError('')
    try {
      await workerNotificationChannel.testMessagingChannel(worker.id, { channelId: channel.id })
      showInfoToast(`Sent a test message to ${channel.displayName}.`)
    }
    catch (err) {
      const msg = formatErrorMessage(err, `Could not send a test message to ${channel.displayName}.`)
      setError(msg)
      showWarnToast(msg)
    }
    finally {
      setTestingId('')
    }
  }

  function openAdd(): void {
    setEditing(undefined)
    setDialogOpen(true)
  }

  function openEdit(channel: MessagingChannel): void {
    setEditing(channel)
    setDialogOpen(true)
  }

  const channels = () => notificationChannelsStore.channels()
  const storeError = () => notificationChannelsStore.channelsError()

  return (
    <div class={styles.section} data-testid="messaging-channels-control">
      <div class={styles.toolbar}>
        <button
          type="button"
          class={styles.primaryAction}
          disabled={!onlineWorker()}
          onClick={openAdd}
          data-testid="messaging-channel-add-button"
        >
          Add Channel…
        </button>
      </div>

      <Show when={!onlineWorker()}>
        <NoticeBox>Connect at least one online Worker to add or edit account-wide messaging channels.</NoticeBox>
      </Show>

      <Show when={error() || storeError()}>
        {msg => <NoticeBox warning>{msg()}</NoticeBox>}
      </Show>

      <Show
        when={channels().length > 0}
        fallback={(
          <div class={styles.emptyState}>
            No Slack, Discord, or Telegram channels configured yet.
          </div>
        )}
      >
        <div class={styles.cardList}>
          <For each={channels()}>
            {(channel) => {
              const badge = () => statusBadge(channel, workers())
              const badgeClass = () => {
                switch (badge().tone) {
                  case 'success':
                    return `${styles.badge} ${styles.badgeSuccess}`
                  case 'warning':
                    return `${styles.badge} ${styles.badgeWarning}`
                  case 'danger':
                    return `${styles.badge} ${styles.badgeDanger}`
                  default:
                    return styles.badge
                }
              }
              return (
                <div class={styles.row} data-testid={`messaging-channel-row-${channel.id}`}>
                  <div class={styles.rowInfo}>
                    <div class={styles.rowHeader}>
                      <span class={styles.badge}>{platformLabel(channel.kind)}</span>
                      <span class={styles.rowTitle}>{channel.displayName}</span>
                      <span class={badgeClass()}>{badge().label}</span>
                    </div>
                    <span class={styles.rowMeta}>{channelSubtitle(channel, workers())}</span>
                    <Show when={channel.lastError}>
                      <span class={styles.rowError}>{channel.lastError}</span>
                    </Show>
                  </div>
                  <div class={styles.rowActions}>
                    <button
                      type="button"
                      class="outline small"
                      disabled={!onlineWorker() || testingId() !== ''}
                      onClick={() => void handleTest(channel)}
                    >
                      {testingId() === channel.id ? 'Testing…' : 'Test'}
                    </button>
                    <button
                      type="button"
                      class="outline small"
                      disabled={!onlineWorker()}
                      onClick={() => openEdit(channel)}
                    >
                      Edit…
                    </button>
                  </div>
                </div>
              )
            }}
          </For>
        </div>
      </Show>

      <Show when={dialogOpen() && onlineWorker()}>
        {worker => (
          <MessagingChannelDialog
            workerId={worker().id}
            workers={workers()}
            channel={editing()}
            onSaved={() => notificationChannelsStore.refreshChannels(worker().id)}
            onClose={() => setDialogOpen(false)}
          />
        )}
      </Show>
    </div>
  )
}
