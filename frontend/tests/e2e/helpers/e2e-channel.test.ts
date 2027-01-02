import { fromJsonString } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { WS_CHANNEL_MEDIA_ROUTE, WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'
import { ChannelClass, OpenChannelRequestSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { FetchChannelTransport } from './e2e-channel'

afterEach(() => vi.unstubAllGlobals())

describe('FetchChannelTransport', () => {
  it.each([
    { channelClass: ChannelClass.CONTROL, route: WS_CHANNEL_ROUTE },
    { channelClass: ChannelClass.MEDIA, route: WS_CHANNEL_MEDIA_ROUTE },
  ] as const)('opens a channel of the class $channelClass, and dials $route for it', async ({ channelClass, route }) => {
    const bodies: string[] = []
    vi.stubGlobal('fetch', async (_url: string, init: RequestInit) => {
      bodies.push(init.body as string)
      return Response.json({ channelId: 'ch-1', handshakePayload: 'AgM=', userId: 'user-1', maxMessageSize: '1024' })
    })
    const dialed: string[] = []
    vi.stubGlobal('WebSocket', class {
      constructor(url: string) {
        dialed.push(url)
      }
    })
    const transport = new FetchChannelTransport('http://127.0.0.1:43210', 'session=1')

    await expect(transport.openChannel('worker-1', new Uint8Array([1, 255]), channelClass)).resolves.toEqual({
      channelId: 'ch-1',
      handshakePayload: new Uint8Array([2, 3]),
      userId: 'user-1',
      maxMessageSize: 1024,
    })
    transport.createWebSocket(channelClass)

    expect(bodies.map(body => fromJsonString(OpenChannelRequestSchema, body))).toMatchObject([
      { workerId: 'worker-1', handshakePayload: new Uint8Array([1, 255]), channelClass },
    ])
    expect(dialed).toEqual([`ws://127.0.0.1:43210${route}`])
  })
})
