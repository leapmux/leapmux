import type { Page, WebSocketRoute } from '@playwright/test'
import type { ServerOutput } from './serverOutput'
import { fromBinary } from '@bufbuild/protobuf'
import { WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'
import { ChannelMessageFlags, ChannelMessageSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { unframeBytes } from '../../../src/lib/channelFraming'

// Leave Hub events connected so the real tab can arrive before its Worker receipt.
export async function holdWorkerReplies(page: Page) {
  let holding = false
  let allowChannelClose = false
  const closed = new Set<string>()
  const ids = new Map<string, WebSocketRoute>()
  const held: Array<{ client: WebSocketRoute, send: () => void }> = []
  const clients = new Set<WebSocketRoute>()
  const key = (channel: string, correlation: bigint | number) => JSON.stringify([
    channel,
    String(correlation),
  ])
  function forget(client: WebSocketRoute) {
    clients.delete(client)
    for (const [id, socket] of ids) {
      if (socket === client)
        ids.delete(id)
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
          if (allowChannelClose && (envelope.flags & ChannelMessageFlags.CLOSE)) {
            closed.add(envelope.channelId)
            client.send(message)
            return
          }
          if (envelope.ciphertext.length)
            ids.set(key(envelope.channelId, envelope.correlationId), client)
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
    allowChannelClose = false
    closed.clear()
    ids.clear()
    held.length = 0
    clients.clear()
  }
  return {
    hold() { holding = true },
    async holdOnSubmit(method: string, naturalClose = false) {
      const binding = `holdFinalReply${crypto.randomUUID().replaceAll('-', '')}`
      await page.exposeFunction(binding, () => {
        allowChannelClose = naturalClose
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
    sawChannelClose: (channel: string) => closed.has(channel),
    hasHeldReply: (channel: string, correlation: bigint | number) => ids.has(key(channel, correlation)),
    count: () => held.length,
    release() {
      for (const item of held) {
        if (clients.has(item.client))
          item.send()
      }
      reset()
    },
    async disconnect(expected?: { channel: string, correlation: bigint }) {
      if (expected && !ids.has(key(expected.channel, expected.correlation)))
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
