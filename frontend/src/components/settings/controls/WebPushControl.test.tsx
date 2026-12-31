import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerNotificationChannel } from '~/api/workerRpc'
import { WebPushSubscriptionSchema } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import * as webPushLib from '~/lib/webPush'
import { notificationChannelsStore } from '~/stores/notificationChannels.store'
import { WebPushControl } from './WebPushControl'

vi.mock('~/api/workerRpc', () => ({
  workerNotificationChannel: {
    listWebPushSubscriptions: vi.fn(),
    testWebPushSubscription: vi.fn(),
    deleteWebPushSubscription: vi.fn(),
    getWebPushVapidKey: vi.fn(),
    subscribeWebPush: vi.fn(),
  },
}))

const mockedRpc = vi.mocked(workerNotificationChannel)

describe('WebPushControl', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    notificationChannelsStore.reset()
    vi.spyOn(webPushLib, 'isWebPushSupported').mockReturnValue(true)
    vi.spyOn(webPushLib, 'getNotificationPermissionState').mockReturnValue('granted')
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('lists per-Worker subscriptions and supports test and unsubscribe actions', async () => {
    const sub = create(WebPushSubscriptionSchema, {
      id: 'sub-1',
      label: 'Chrome on macOS',
    })
    mockedRpc.listWebPushSubscriptions.mockResolvedValue({ subscriptions: [sub] } as never)
    mockedRpc.testWebPushSubscription.mockResolvedValue({} as never)
    const unsubSpy = vi.spyOn(webPushLib, 'unsubscribeWorkerWebPush').mockResolvedValue(undefined)

    render(() => (
      <WebPushControl
        workers={[
          { id: 'w-1', name: 'mac-studio', online: true },
          { id: 'w-2', name: 'build-linux', online: false },
        ]}
      />
    ))

    await waitFor(() => {
      expect(screen.getByText('mac-studio · Chrome on macOS')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Send Test' }))
    await waitFor(() => {
      expect(mockedRpc.testWebPushSubscription).toHaveBeenCalledWith('w-1', { subscriptionId: 'sub-1' })
      expect((screen.getByRole('button', { name: 'Unsubscribe' }) as HTMLButtonElement).disabled).toBe(false)
    })

    fireEvent.click(screen.getByRole('button', { name: 'Unsubscribe' }))
    await waitFor(() => {
      expect(unsubSpy).toHaveBeenCalledWith('w-1', 'sub-1')
    })
  })

  it('disables Enable on This Device when the selected Worker is offline', () => {
    render(() => (
      <WebPushControl
        workers={[{ id: 'w-offline', name: 'build-linux', online: false }]}
      />
    ))

    const enableBtn = screen.getByTestId('web-push-enable-button') as HTMLButtonElement
    expect(enableBtn.disabled).toBe(true)
    expect(screen.getByText(/currently offline/i)).toBeTruthy()
  })

  it('shows a notice and disables subscription when browser lacks Web Push support', () => {
    vi.spyOn(webPushLib, 'isWebPushSupported').mockReturnValue(false)
    mockedRpc.listWebPushSubscriptions.mockResolvedValue({ subscriptions: [] } as never)

    render(() => (
      <WebPushControl
        workers={[{ id: 'w-1', name: 'mac-studio', online: true }]}
      />
    ))

    const enableBtn = screen.getByTestId('web-push-enable-button') as HTMLButtonElement
    expect(enableBtn.disabled).toBe(true)
    expect(screen.getByText(/not supported in this browser/i)).toBeTruthy()
  })

  it('disables subscription and shows a notice when browser notification permission is denied', () => {
    vi.spyOn(webPushLib, 'getNotificationPermissionState').mockReturnValue('denied')
    mockedRpc.listWebPushSubscriptions.mockResolvedValue({ subscriptions: [] } as never)

    render(() => (
      <WebPushControl
        workers={[{ id: 'w-1', name: 'mac-studio', online: true }]}
      />
    ))

    const enableBtn = screen.getByTestId('web-push-enable-button') as HTMLButtonElement
    expect(enableBtn.disabled).toBe(true)
    expect(screen.getByText(/Notification permission is blocked/i)).toBeTruthy()
  })

  it('surfaces subscribe errors inline and re-enables the button', async () => {
    mockedRpc.listWebPushSubscriptions.mockResolvedValue({ subscriptions: [] } as never)
    vi.spyOn(webPushLib, 'subscribeWorkerWebPush').mockRejectedValueOnce(new Error('VAPID handshake rejected'))

    render(() => (
      <WebPushControl
        workers={[{ id: 'w-1', name: 'mac-studio', online: true }]}
      />
    ))

    const enableBtn = screen.getByTestId('web-push-enable-button') as HTMLButtonElement
    fireEvent.click(enableBtn)

    await waitFor(() => {
      expect(screen.getByText('VAPID handshake rejected')).toBeTruthy()
      expect(enableBtn.disabled).toBe(false)
    })
  })
})
