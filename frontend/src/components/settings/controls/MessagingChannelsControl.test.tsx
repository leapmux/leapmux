import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerNotificationChannel } from '~/api/workerRpc'
import {
  MessagingChannelKind,
  MessagingChannelRoutingSchema,
  MessagingChannelSchema,
  MessagingChannelStatus,
} from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { notificationChannelsStore } from '~/stores/notificationChannels.store'
import { MessagingChannelsControl } from './MessagingChannelsControl'

vi.mock('~/api/workerRpc', () => ({
  workerNotificationChannel: {
    listMessagingChannels: vi.fn(),
    createMessagingChannel: vi.fn(),
    updateMessagingChannel: vi.fn(),
    deleteMessagingChannel: vi.fn(),
    testMessagingChannel: vi.fn(),
  },
}))

const mockedRpc = vi.mocked(workerNotificationChannel)

describe('MessagingChannelsControl', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    notificationChannelsStore.reset()
  })

  it('renders synced channels with active listener badges and sends test messages', async () => {
    const slackChannel = create(MessagingChannelSchema, {
      id: 'ch-1',
      kind: MessagingChannelKind.SLACK,
      displayName: '#agent-alerts',
      enabled: true,
      targetChannelId: 'C08AGENTALRT',
      allowedUserIds: ['U01TRUSTIN'],
      hasBotToken: true,
      hasAppToken: true,
      activeListenerWorkerId: 'w-1',
      status: MessagingChannelStatus.CONNECTED,
      configChangeId: 'chg-1',
      routing: create(MessagingChannelRoutingSchema, {
        agentPrompts: true,
        automationFailures: true,
        notifyCommands: true,
        turnErrors: true,
      }),
    })
    mockedRpc.listMessagingChannels.mockResolvedValue({ channels: [slackChannel] } as never)
    mockedRpc.testMessagingChannel.mockResolvedValue({} as never)

    render(() => (
      <MessagingChannelsControl
        workers={[
          { id: 'w-1', name: 'mac-studio', online: true },
          { id: 'w-2', name: 'build-linux', online: false },
        ]}
      />
    ))

    await waitFor(() => {
      expect(screen.getByText('#agent-alerts')).toBeTruthy()
      expect(screen.getByText('Listening on mac-studio')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Test' }))
    await waitFor(() => {
      expect(mockedRpc.testMessagingChannel).toHaveBeenCalledWith('w-1', { channelId: 'ch-1' })
    })
  })

  it('keeps stored tokens blank on edit so users can update routing without re-entering secrets', async () => {
    const tgChannel = create(MessagingChannelSchema, {
      id: 'ch-tg',
      kind: MessagingChannelKind.TELEGRAM,
      displayName: '@example_alerts_bot',
      enabled: true,
      targetChannelId: '84729103',
      allowedUserIds: ['42'],
      hasBotToken: true,
      activeListenerWorkerId: 'w-1',
      status: MessagingChannelStatus.CONNECTED,
      configChangeId: 'chg-tg-1',
      routing: create(MessagingChannelRoutingSchema, {
        agentPrompts: true,
        automationFailures: true,
        notifyCommands: false,
        turnErrors: true,
      }),
    })
    mockedRpc.listMessagingChannels.mockResolvedValue({ channels: [tgChannel] } as never)
    mockedRpc.updateMessagingChannel.mockResolvedValue({ channel: tgChannel } as never)

    render(() => (
      <MessagingChannelsControl
        workers={[{ id: 'w-1', name: 'mac-studio', online: true }]}
      />
    ))

    await waitFor(() => {
      expect(screen.getByText('@example_alerts_bot')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Edit…' }))
    await waitFor(() => {
      expect(screen.getByTestId('messaging-channel-dialog')).toBeTruthy()
    })

    const tokenInput = screen.getByPlaceholderText('Leave blank to keep existing token') as HTMLInputElement
    expect(tokenInput.value).toBe('')

    fireEvent.click(screen.getByTestId('messaging-channel-save-button'))
    await waitFor(() => {
      expect(mockedRpc.updateMessagingChannel).toHaveBeenCalledWith('w-1', expect.objectContaining({
        channelId: 'ch-tg',
        expectedChangeId: 'chg-tg-1',
        settings: expect.objectContaining({
          botToken: '',
          targetChannelId: '84729103',
        }),
      }))
    })
  })

  it('validates required create fields and submits a new Slack channel', async () => {
    const created = create(MessagingChannelSchema, {
      id: 'ch-new',
      kind: MessagingChannelKind.SLACK,
      displayName: '#ops',
      enabled: true,
      targetChannelId: 'C09OPS',
      allowedUserIds: ['U01A', 'U02B'],
      hasBotToken: true,
      hasAppToken: true,
      status: MessagingChannelStatus.STANDBY,
      configChangeId: 'chg-new',
    })
    mockedRpc.listMessagingChannels
      .mockResolvedValueOnce({ channels: [] } as never)
      .mockResolvedValueOnce({ channels: [created] } as never)
    mockedRpc.createMessagingChannel.mockResolvedValue({ channel: created } as never)

    render(() => (
      <MessagingChannelsControl
        workers={[{ id: 'w-1', name: 'mac-studio', online: true }]}
      />
    ))

    await waitFor(() => {
      expect(screen.getByText(/No Slack, Discord, or Telegram channels/i)).toBeTruthy()
    })

    fireEvent.click(screen.getByTestId('messaging-channel-add-button'))
    await waitFor(() => {
      expect(screen.getByTestId('messaging-channel-dialog')).toBeTruthy()
    })

    // Empty display name fails validation without calling RPC.
    fireEvent.click(screen.getByTestId('messaging-channel-save-button'))
    await waitFor(() => {
      expect(screen.getByText('Display name is required.')).toBeTruthy()
    })
    expect(mockedRpc.createMessagingChannel).not.toHaveBeenCalled()

    // Fill display name only -> missing target channel ID is rejected.
    fireEvent.input(screen.getByPlaceholderText('#agent-alerts'), { target: { value: '#ops' } })
    fireEvent.click(screen.getByTestId('messaging-channel-save-button'))
    await waitFor(() => {
      expect(screen.getByText('Target channel ID is required.')).toBeTruthy()
    })
    expect(mockedRpc.createMessagingChannel).not.toHaveBeenCalled()

    // Fill target channel ID and bot token, omit Slack app token -> rejected.
    fireEvent.input(screen.getByPlaceholderText('C08AGENTALRT'), { target: { value: 'C09OPS' } })
    fireEvent.input(screen.getByPlaceholderText('Paste bot token'), { target: { value: 'xoxb-test' } })
    fireEvent.click(screen.getByTestId('messaging-channel-save-button'))
    await waitFor(() => {
      expect(screen.getByText('Slack channels require an app-level token (xapp-…).')).toBeTruthy()
    })
    expect(mockedRpc.createMessagingChannel).not.toHaveBeenCalled()

    // Fill app token and allowed users -> creates channel.
    fireEvent.input(screen.getByPlaceholderText('Paste xapp- token'), { target: { value: 'xapp-test' } })
    fireEvent.input(screen.getByPlaceholderText('U01TRUSTIN'), { target: { value: 'U01A, U02B' } })
    fireEvent.click(screen.getByTestId('messaging-channel-save-button'))

    await waitFor(() => {
      expect(mockedRpc.createMessagingChannel).toHaveBeenCalledWith('w-1', expect.objectContaining({
        kind: MessagingChannelKind.SLACK,
        settings: expect.objectContaining({
          displayName: '#ops',
          botToken: 'xoxb-test',
          appToken: 'xapp-test',
          targetChannelId: 'C09OPS',
          allowedUserIds: ['U01A', 'U02B'],
        }),
      }))
    })
  })

  it('deletes an existing channel through the two-step confirm button', async () => {
    const channel = create(MessagingChannelSchema, {
      id: 'ch-del',
      kind: MessagingChannelKind.DISCORD,
      displayName: '#deploys',
      enabled: true,
      targetChannelId: '123456',
      hasBotToken: true,
      status: MessagingChannelStatus.ERROR,
      lastError: 'Gateway authentication failed',
      configChangeId: 'chg-del-1',
    })
    mockedRpc.listMessagingChannels
      .mockResolvedValueOnce({ channels: [channel] } as never)
      .mockResolvedValueOnce({ channels: [] } as never)
    mockedRpc.deleteMessagingChannel.mockResolvedValue({} as never)

    render(() => (
      <MessagingChannelsControl
        workers={[{ id: 'w-1', name: 'mac-studio', online: true }]}
      />
    ))

    await waitFor(() => {
      expect(screen.getByText('Error')).toBeTruthy()
      expect(screen.getByText('Gateway authentication failed')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Edit…' }))
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Delete Channel' })).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Delete Channel' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Delete' }))

    await waitFor(() => {
      expect(mockedRpc.deleteMessagingChannel).toHaveBeenCalledWith('w-1', {
        channelId: 'ch-del',
        expectedChangeId: 'chg-del-1',
      })
    })
  })

  it('disables adding channels when all Workers are offline', () => {
    render(() => (
      <MessagingChannelsControl
        workers={[{ id: 'w-off', name: 'build-linux', online: false }]}
      />
    ))

    const addBtn = screen.getByTestId('messaging-channel-add-button') as HTMLButtonElement
    expect(addBtn.disabled).toBe(true)
    expect(screen.getByText(/Connect at least one online Worker/i)).toBeTruthy()
  })
})
