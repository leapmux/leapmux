import type { Page, WebSocketRoute } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'

// Leave Hub events connected so the real tab can arrive before its Worker receipt.
export async function holdWorkerReplies(page: Page) {
  let holding = false
  const held: Array<() => void> = []
  const clients = new Set<WebSocketRoute>()
  await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (client) => {
    const server = client.connectToServer()
    server.onMessage((message) => {
      if (holding) {
        clients.add(client)
        held.push(() => client.send(message))
      }
      else {
        client.send(message)
      }
    })
  })
  return {
    hold() { holding = true },
    count: () => held.length,
    release() {
      holding = false
      for (const send of held.splice(0))
        send()
    },
    async disconnect() {
      holding = false
      held.length = 0
      await Promise.all(Array.from(clients, client => client.close({ code: 1011, reason: 'Lost Worker reply' })))
    },
  }
}
