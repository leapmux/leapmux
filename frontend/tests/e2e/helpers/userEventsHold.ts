import type { Page } from '@playwright/test'
import { WS_USER_EVENTS_ROUTE } from '../../../src/generated/contracts/wire'

export interface UserEventsHold {
  /** Keep each later message of the Hub away from the page. The socket stays open. */
  hold: () => void
  /** Deliver the kept messages in their order, and each later one at once. */
  release: () => void
}

/**
 * Control when the page receives the messages of its user-events socket, which carry the workspaces, the sections,
 * the layout, and the Workers. Call it before the page opens the socket.
 */
export async function createUserEventsHold(page: Page): Promise<UserEventsHold> {
  let kept: Array<() => void> | undefined
  await page.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (client) => {
    client.connectToServer().onMessage((message) => {
      if (kept)
        kept.push(() => client.send(message))
      else
        client.send(message)
    })
  })
  return {
    hold: () => {
      kept ??= []
    },
    release: () => {
      const messages = kept ?? []
      kept = undefined
      for (const deliver of messages)
        deliver()
    },
  }
}
