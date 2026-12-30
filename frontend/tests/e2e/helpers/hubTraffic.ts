import type { Page } from '@playwright/test'

export interface HubTraffic {
  /** Whether any request, response, or frame so far has this text. */
  contains: (text: string) => Promise<boolean>
}

/**
 * Record every byte that the page exchanges with the Hub: each request, each response, and each WebSocket frame.
 * Call it before the page opens the app.
 */
export function recordHubTraffic(page: Page): HubTraffic {
  const pieces: Array<Promise<Buffer>> = []
  const add = (data: string | Buffer | null | undefined) => {
    if (data)
      pieces.push(Promise.resolve(Buffer.from(data)))
  }
  page.on('request', request => add(request.postDataBuffer()))
  page.on('response', (response) => {
    if (response.url().includes('/leapmux.v1.'))
      pieces.push(response.body().catch(() => Buffer.alloc(0)))
  })
  page.on('websocket', (socket) => {
    socket.on('framesent', frame => add(frame.payload))
    socket.on('framereceived', frame => add(frame.payload))
  })
  return {
    contains: async (text: string) => (await Promise.all(pieces)).some(piece => piece.includes(text)),
  }
}
