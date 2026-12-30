import type { MessagingChannel, WebPushSubscription } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { createStore, reconcile } from 'solid-js/store'
import { workerNotificationChannel } from '~/api/workerRpc'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { formatErrorMessage } from '~/lib/errors'
import { registerTestResetHook } from '~/lib/testResetHooks'

interface WorkerWebPushState {
  subscriptions: WebPushSubscription[]
  loaded: boolean
  loading: boolean
  error?: string | undefined
}

interface NotificationChannelsState {
  byWorker: Record<string, WorkerWebPushState>
  channels: MessagingChannel[]
  channelsLoaded: boolean
  channelsLoading: boolean
  channelsError?: string | undefined
  channelsWorkerId?: string | undefined
}

function initialState(): NotificationChannelsState {
  return {
    byWorker: {},
    channels: [],
    channelsLoaded: false,
    channelsLoading: false,
    channelsError: undefined,
    channelsWorkerId: undefined,
  }
}

const [state, setState] = createStore<NotificationChannelsState>(initialState())
const pushRequests = new Map<string, AbortController>()
let channelRequest: AbortController | null = null

function reset(): void {
  for (const controller of pushRequests.values()) controller.abort()
  pushRequests.clear()
  channelRequest?.abort()
  channelRequest = null
  setState(reconcile(initialState()))
}

onStorageAccountChange(reset)
registerTestResetHook(reset)

export const notificationChannelsStore = {
  webPushSubscriptions: (workerId: string): WebPushSubscription[] => state.byWorker[workerId]?.subscriptions ?? [],
  webPushLoading: (workerId: string): boolean => state.byWorker[workerId]?.loading ?? false,
  webPushLoaded: (workerId: string): boolean => state.byWorker[workerId]?.loaded ?? false,
  webPushError: (workerId: string): string | undefined => state.byWorker[workerId]?.error,

  channels: (): MessagingChannel[] => state.channels,
  channelsLoading: (): boolean => state.channelsLoading,
  channelsLoaded: (): boolean => state.channelsLoaded,
  channelsError: (): string | undefined => state.channelsError,
  channelsWorkerId: (): string | undefined => state.channelsWorkerId,

  async refreshWebPush(workerId: string): Promise<void> {
    if (!workerId)
      return
    pushRequests.get(workerId)?.abort()
    const controller = new AbortController()
    pushRequests.set(workerId, controller)
    setState('byWorker', workerId, prev => ({
      subscriptions: prev?.subscriptions ?? [],
      loaded: prev?.loaded ?? false,
      loading: true,
      error: undefined,
    }))
    try {
      const resp = await workerNotificationChannel.listWebPushSubscriptions(workerId, {}, { signal: controller.signal })
      if (pushRequests.get(workerId) === controller) {
        setState('byWorker', workerId, reconcile({
          subscriptions: resp.subscriptions,
          loaded: true,
          loading: false,
          error: undefined,
        }))
      }
    }
    catch (err) {
      if (pushRequests.get(workerId) === controller) {
        setState('byWorker', workerId, prev => ({
          subscriptions: prev?.subscriptions ?? [],
          loaded: prev?.loaded ?? false,
          loading: false,
          error: formatErrorMessage(err, 'Could not load Web Push subscriptions.'),
        }))
      }
    }
    finally {
      if (pushRequests.get(workerId) === controller)
        pushRequests.delete(workerId)
    }
  },

  async refreshChannels(workerId: string): Promise<void> {
    if (!workerId)
      return
    channelRequest?.abort()
    const controller = new AbortController()
    channelRequest = controller
    setState({
      channelsLoading: true,
      channelsError: undefined,
      channelsWorkerId: workerId,
    })
    try {
      const resp = await workerNotificationChannel.listMessagingChannels(workerId, {}, { signal: controller.signal })
      if (channelRequest === controller) {
        setState({
          channels: resp.channels,
          channelsLoaded: true,
          channelsLoading: false,
          channelsError: undefined,
          channelsWorkerId: workerId,
        })
      }
    }
    catch (err) {
      if (channelRequest === controller) {
        setState({
          channelsLoading: false,
          channelsError: formatErrorMessage(err, 'Could not load messaging channels.'),
        })
      }
    }
    finally {
      if (channelRequest === controller)
        channelRequest = null
    }
  },

  async refreshWorker(workerId: string): Promise<void> {
    if (!workerId)
      return
    const tasks: Promise<void>[] = []
    if (state.byWorker[workerId]?.loaded)
      tasks.push(this.refreshWebPush(workerId))
    if (state.channelsLoaded)
      tasks.push(this.refreshChannels(workerId))
    if (tasks.length > 0)
      await Promise.allSettled(tasks)
  },

  reset,
}
