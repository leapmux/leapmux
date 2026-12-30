import type { Component } from 'solid-js'
import type { SettingBinding } from '../types'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { WebPushSubscription } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerNotificationChannel } from '~/api/workerRpc'
import { NoticeBox } from '~/components/common/NoticeBox'
import { SelectMenu } from '~/components/common/SelectMenu'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { formatCompactAge } from '~/lib/dateFormat'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import {
  getNotificationPermissionState,
  isWebPushSupported,
  subscribeWorkerWebPush,
  unsubscribeWorkerWebPush,
} from '~/lib/webPush'
import { notificationChannelsStore } from '~/stores/notificationChannels.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import * as styles from './NotificationChannelsControl.css'

export interface NotificationWorkerOption {
  id: string
  name: string
  online: boolean
}

export interface WebPushControlProps {
  binding?: SettingBinding | undefined
  workers?: readonly NotificationWorkerOption[] | undefined
}

export function useNotificationWorkers(
  explicit: () => readonly NotificationWorkerOption[] | undefined,
): () => NotificationWorkerOption[] {
  const registry = useWorkerRegistry()
  const [fetched, setFetched] = createSignal<NotificationWorkerOption[]>([])

  createEffect(() => {
    if (explicit() !== undefined || registry !== undefined)
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    void listAllWorkers(controller.signal).then((list) => {
      if (controller.signal.aborted)
        return
      setFetched(list.map(w => ({
        id: w.id,
        name: workerInfoStore.getName(w.id) || w.id,
        online: w.online,
      })))
    }).catch(() => {})
  })

  return createMemo<NotificationWorkerOption[]>(() => {
    const provided = explicit()
    if (provided !== undefined)
      return [...provided]
    if (registry !== undefined) {
      return registry.workers().map(w => ({
        id: w.id,
        name: workerInfoStore.getName(w.id) || w.id,
        online: w.online,
      }))
    }
    return fetched()
  })
}

function formatLastAlert(sub: WebPushSubscription): string {
  if (sub.lastSentAt) {
    const date = timestampDate(sub.lastSentAt)
    return `Last alert ${formatCompactAge(date)} ago`
  }
  return 'No alerts sent yet'
}

export const WebPushControl: Component<WebPushControlProps> = (props) => {
  const workers = useNotificationWorkers(() => props.workers)
  const [selectedWorkerId, setSelectedWorkerId] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [busySubId, setBusySubId] = createSignal('')
  const [error, setError] = createSignal('')
  const [permissionState, setPermissionState] = createSignal(getNotificationPermissionState())

  createEffect(() => {
    const list = workers()
    if (list.length === 0)
      return
    const current = selectedWorkerId()
    if (current && list.some(w => w.id === current))
      return
    const firstOnline = list.find(w => w.online)
    setSelectedWorkerId(firstOnline?.id ?? list[0]!.id)
  })

  const selectedWorker = createMemo(() => workers().find(w => w.id === selectedWorkerId()))

  createEffect(() => {
    const worker = selectedWorker()
    if (worker?.online)
      void notificationChannelsStore.refreshWebPush(worker.id)
  })

  const workerOptions = createMemo<SelectMenuOption[]>(() =>
    workers().map(w => ({
      value: w.id,
      label: w.online ? w.name : `${w.name} (offline)`,
    })),
  )

  const subscriptions = createMemo(() => {
    const workerId = selectedWorkerId()
    return workerId ? notificationChannelsStore.webPushSubscriptions(workerId) : []
  })

  const supported = () => isWebPushSupported()
  const canSubscribe = () => {
    const worker = selectedWorker()
    return Boolean(worker?.online) && supported() && permissionState() !== 'denied' && !busy()
  }

  async function handleEnable(): Promise<void> {
    const worker = selectedWorker()
    if (!worker || !worker.online || busy())
      return
    setBusy(true)
    setError('')
    try {
      await subscribeWorkerWebPush(worker.id)
      setPermissionState(getNotificationPermissionState())
      await notificationChannelsStore.refreshWebPush(worker.id)
      showInfoToast(`Enabled Web Push notifications for ${worker.name}.`)
    }
    catch (err) {
      setPermissionState(getNotificationPermissionState())
      setError(formatErrorMessage(err, 'Could not enable Web Push notifications.'))
    }
    finally {
      setBusy(false)
    }
  }

  async function handleSendTest(sub: WebPushSubscription): Promise<void> {
    const worker = selectedWorker()
    if (!worker || !worker.online || busySubId())
      return
    setBusySubId(sub.id)
    setError('')
    try {
      await workerNotificationChannel.testWebPushSubscription(worker.id, { subscriptionId: sub.id })
      await notificationChannelsStore.refreshWebPush(worker.id)
      showInfoToast(`Sent a test Web Push alert to ${sub.label || 'this device'}.`)
    }
    catch (err) {
      const msg = formatErrorMessage(err, 'Could not send test Web Push notification.')
      setError(msg)
      showWarnToast(msg)
      await notificationChannelsStore.refreshWebPush(worker.id)
    }
    finally {
      setBusySubId('')
    }
  }

  async function handleUnsubscribe(sub: WebPushSubscription): Promise<void> {
    const worker = selectedWorker()
    if (!worker || !worker.online || busySubId())
      return
    setBusySubId(sub.id)
    setError('')
    try {
      await unsubscribeWorkerWebPush(worker.id, sub.id)
      await notificationChannelsStore.refreshWebPush(worker.id)
      showInfoToast(`Unsubscribed ${sub.label || 'this device'} from ${worker.name}.`)
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Could not remove Web Push subscription.'))
    }
    finally {
      setBusySubId('')
    }
  }

  const workerError = () => {
    const workerId = selectedWorkerId()
    return workerId ? notificationChannelsStore.webPushError(workerId) : undefined
  }

  return (
    <div class={styles.section} data-testid="web-push-control">
      <div class={styles.toolbar}>
        <div class={styles.workerField}>
          <span class={styles.workerLabel}>Worker</span>
          <div class={styles.workerPicker}>
            <SelectMenu
              value={selectedWorkerId()}
              options={workerOptions()}
              onChange={setSelectedWorkerId}
              emptyLabel="No Workers available"
              placeholder="Select a Worker"
              ariaLabel="Web Push Worker"
              disabled={workers().length === 0 || busy()}
              variant="field"
            />
          </div>
        </div>
        <button
          type="button"
          class={styles.primaryAction}
          disabled={!canSubscribe()}
          onClick={() => void handleEnable()}
          data-testid="web-push-enable-button"
        >
          {busy() ? 'Enabling…' : 'Enable on This Device'}
        </button>
      </div>

      <Show when={!supported()}>
        <NoticeBox>Web Push notifications are not supported in this browser.</NoticeBox>
      </Show>

      <Show when={supported() && permissionState() === 'denied'}>
        <NoticeBox warning>Notification permission is blocked in your browser settings. Allow notifications for this site to enable Web Push.</NoticeBox>
      </Show>

      <Show when={selectedWorker() && !selectedWorker()!.online}>
        <NoticeBox>
          {selectedWorker()!.name}
          {' '}
          is currently offline. Bring the Worker online to manage its Web Push subscriptions.
        </NoticeBox>
      </Show>

      <Show when={error() || workerError()}>
        {msg => <NoticeBox warning>{msg()}</NoticeBox>}
      </Show>

      <Show
        when={subscriptions().length > 0}
        fallback={(
          <div class={styles.emptyState}>
            {selectedWorker()?.online
              ? 'No browsers are subscribed for Web Push alerts on this Worker yet.'
              : 'Select an online Worker to view subscribed devices.'}
          </div>
        )}
      >
        <div class={styles.cardList}>
          <For each={subscriptions()}>
            {sub => (
              <div class={styles.row} data-testid={`web-push-row-${sub.id}`}>
                <div class={styles.rowInfo}>
                  <div class={styles.rowHeader}>
                    <span class={styles.rowTitle}>
                      {selectedWorker()?.name}
                      {' · '}
                      {sub.label || 'Browser device'}
                    </span>
                    <span
                      class={selectedWorker()?.online
                        ? `${styles.badge} ${styles.badgeSuccess}`
                        : styles.badge}
                    >
                      {selectedWorker()?.online ? 'Subscribed' : 'Worker offline'}
                    </span>
                  </div>
                  <span class={styles.rowMeta}>{formatLastAlert(sub)}</span>
                  <Show when={sub.lastError}>
                    <span class={styles.rowError}>{sub.lastError}</span>
                  </Show>
                </div>
                <div class={styles.rowActions}>
                  <button
                    type="button"
                    class="outline small"
                    disabled={!selectedWorker()?.online || busySubId() !== ''}
                    onClick={() => void handleSendTest(sub)}
                  >
                    {busySubId() === sub.id ? 'Sending…' : 'Send Test'}
                  </button>
                  <button
                    type="button"
                    class="outline small"
                    disabled={!selectedWorker()?.online || busySubId() !== ''}
                    onClick={() => void handleUnsubscribe(sub)}
                  >
                    Unsubscribe
                  </button>
                </div>
              </div>
            )}
          </For>
        </div>
      </Show>
    </div>
  )
}
