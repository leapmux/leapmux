import type { Page, WebSocketRoute } from '@playwright/test'
import type { ServerOutput } from './serverOutput'
import { fromBinary } from '@bufbuild/protobuf'
import { WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'
import { ChannelMessageSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { unframeBytes } from '../../../src/lib/channelFraming'

// Leave Hub events connected so the real tab can arrive before its Worker receipt.
export async function holdWorkerReplies(page: Page) {
  let holding = false
  // The frames of a channel hide which request they answer, also from this test. So a held
  // reply is known by its channel only.
  const channels = new Map<string, WebSocketRoute>()
  const held: Array<{ client: WebSocketRoute, send: () => void }> = []
  const clients = new Set<WebSocketRoute>()
  function forget(client: WebSocketRoute) {
    clients.delete(client)
    for (const [channel, socket] of channels) {
      if (socket === client)
        channels.delete(channel)
    }
  }
  await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (client) => {
    const server = client.connectToServer()
    client.onClose(() => {
      forget(client)
      return server.close()
    })
    server.onClose(() => {
      forget(client)
      return client.close()
    })
    server.onMessage((message) => {
      if (!holding) {
        client.send(message)
        return
      }
      if (typeof message !== 'string') {
        const frame = unframeBytes(message)
        if (frame.ok) {
          const envelope = fromBinary(ChannelMessageSchema, frame.payload)
          if (envelope.ciphertext.length)
            channels.set(envelope.channelId, client)
        }
      }
      clients.add(client)
      held.push({
        client,
        send: () => client.send(message),
      })
    })
  })
  function reset() {
    holding = false
    channels.clear()
    held.length = 0
    clients.clear()
  }
  return {
    hold() { holding = true },
    async holdOnSubmit(method: string) {
      const binding = `holdFinalReply${crypto.randomUUID().replaceAll('-', '')}`
      await page.exposeFunction(binding, () => {
        holding = true
      })
      await page.evaluate(({ binding, method }) => {
        function intercept(event: Event) {
          if (!(event as CustomEvent).detail.method.endsWith(`/${method}`))
            return
          window.removeEventListener('leapmux:rpc-send', intercept)
          const start = Reflect.get(window, binding)
          void start()
        }
        window.addEventListener('leapmux:rpc-send', intercept)
      }, { binding, method })
    },
    hasHeldReply: (channel: string) => channels.has(channel),
    count: () => held.length,
    release() {
      for (const item of held) {
        if (clients.has(item.client))
          item.send()
      }
      reset()
    },
    async disconnect(expected?: { channel: string }) {
      if (expected && !channels.has(expected.channel))
        throw new Error('The reply socket closed before the test could disconnect it.')
      const sockets = Array.from(clients)
      reset()
      await Promise.all(sockets.map(client => client.close({ code: 1011, reason: 'Lost Worker reply' })))
    },
  }
}

// Keep integer correlation IDs exact even when a log line exceeds JS number precision.
export function requests(output: ServerOutput, from: number, method: string) {
  return output.since(from).split('\n').flatMap((line) => {
    if (!line.includes('received inner RPC request') || !line.includes(`/${method}`))
      return []
    const channel = /channel_id"?[:=]\s*"?([\w-]+)/.exec(line)?.[1]
    const correlation = /correlation_id"?[:=]\s*"?(\d+)/.exec(line)?.[1]
    return channel && correlation
      ? [
          {
            channel,
            correlation: BigInt(correlation),
          },
        ]
      : []
  })
}
