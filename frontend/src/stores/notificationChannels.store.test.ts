import type { MessagingChannel, WebPushSubscription } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerNotificationChannel } from '~/api/workerRpc'
import {
  MessagingChannelKind,
  MessagingChannelSchema,
  WebPushSubscriptionSchema,
} from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { notificationChannelsStore } from './notificationChannels.store'

vi.mock('~/api/workerRpc', () => ({
  workerNotificationChannel: {
    listWebPushSubscriptions: vi.fn(),
    listMessagingChannels: vi.fn(),
  },
}))

const mockedRpc = vi.mocked(workerNotificationChannel)

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('notificationChannelsStore', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    notificationChannelsStore.reset()
  })

  it('ignores empty worker IDs without issuing RPCs', async () => {
    await notificationChannelsStore.refreshWebPush('')
    await notificationChannelsStore.refreshChannels('')
    await notificationChannelsStore.refreshWorker('')

    expect(mockedRpc.listWebPushSubscriptions).not.toHaveBeenCalled()
    expect(mockedRpc.listMessagingChannels).not.toHaveBeenCalled()
  })

  it('isolates Web Push subscriptions per Worker and suppresses superseded in-flight responses', async () => {
    const first = deferred<{ subscriptions: WebPushSubscription[] }>()
    const second = deferred<{ subscriptions: WebPushSubscription[] }>()
    const signals: AbortSignal[] = []

    mockedRpc.listWebPushSubscriptions
      .mockImplementationOnce((_workerId, _req, opts) => {
        if (opts?.signal)
          signals.push(opts.signal)
        return first.promise as never
      })
      .mockImplementationOnce((_workerId, _req, opts) => {
        if (opts?.signal)
          signals.push(opts.signal)
        return second.promise as never
      })

    const subOld = create(WebPushSubscriptionSchema, { id: 'sub-old', label: 'Stale' })
    const subNew = create(WebPushSubscriptionSchema, { id: 'sub-new', label: 'Fresh' })

    const p1 = notificationChannelsStore.refreshWebPush('w-1')
    expect(notificationChannelsStore.webPushLoading('w-1')).toBe(true)

    const p2 = notificationChannelsStore.refreshWebPush('w-1')
    expect(signals[0]?.aborted).toBe(true)
    expect(signals[1]?.aborted).toBe(false)

    second.resolve({ subscriptions: [subNew] })
    await p2
    expect(notificationChannelsStore.webPushLoaded('w-1')).toBe(true)
    expect(notificationChannelsStore.webPushLoading('w-1')).toBe(false)
    expect(notificationChannelsStore.webPushSubscriptions('w-1').map(s => s.id)).toEqual(['sub-new'])
    expect(notificationChannelsStore.webPushSubscriptions('w-2')).toEqual([])

    // A late resolution from the aborted first request must not overwrite the newer state.
    first.resolve({ subscriptions: [subOld] })
    await p1
    expect(notificationChannelsStore.webPushSubscriptions('w-1').map(s => s.id)).toEqual(['sub-new'])
  })

  it('records formatted errors and clears loading when RPCs fail', async () => {
    mockedRpc.listWebPushSubscriptions.mockRejectedValueOnce(new Error('worker offline'))
    mockedRpc.listMessagingChannels.mockRejectedValueOnce(new Error('sync unavailable'))

    await notificationChannelsStore.refreshWebPush('w-1')
    await notificationChannelsStore.refreshChannels('w-1')

    expect(notificationChannelsStore.webPushLoading('w-1')).toBe(false)
    expect(notificationChannelsStore.webPushError('w-1')).toContain('worker offline')
    expect(notificationChannelsStore.channelsLoading()).toBe(false)
    expect(notificationChannelsStore.channelsError()).toContain('sync unavailable')
  })

  it('refreshes only previously loaded slices on refreshWorker and aborts in-flight work on reset', async () => {
    const channel = create(MessagingChannelSchema, {
      id: 'ch-1',
      kind: MessagingChannelKind.TELEGRAM,
      displayName: '@alerts_bot',
    })
    mockedRpc.listMessagingChannels.mockResolvedValueOnce({ channels: [channel] } as never)

    await notificationChannelsStore.refreshChannels('w-1')
    expect(notificationChannelsStore.channelsLoaded()).toBe(true)
    expect(notificationChannelsStore.webPushLoaded('w-1')).toBe(false)

    const inFlight = deferred<{ channels: MessagingChannel[] }>()
    let activeSignal: AbortSignal | undefined
    mockedRpc.listMessagingChannels.mockImplementationOnce((_workerId, _req, opts) => {
      activeSignal = opts?.signal
      return inFlight.promise as never
    })

    const refreshPromise = notificationChannelsStore.refreshWorker('w-1')
    expect(mockedRpc.listWebPushSubscriptions).not.toHaveBeenCalled()
    expect(mockedRpc.listMessagingChannels).toHaveBeenCalledTimes(2)

    notificationChannelsStore.reset()
    expect(activeSignal?.aborted).toBe(true)
    expect(notificationChannelsStore.channels()).toEqual([])
    expect(notificationChannelsStore.channelsLoaded()).toBe(false)

    inFlight.reject(new Error('aborted'))
    await refreshPromise
    expect(notificationChannelsStore.channelsError()).toBeUndefined()
  })
})
