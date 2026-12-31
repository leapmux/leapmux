'use strict'

const DEFAULT_TITLE = 'LeapMux'

function resolveSameOriginUrl(raw) {
  const origin = self.location.origin
  const fallback = `${origin}/`
  if (typeof raw !== 'string')
    return fallback
  const trimmed = raw.trim()
  if (!trimmed)
    return fallback
  try {
    const parsed = new URL(trimmed, origin)
    if (
      parsed.origin !== origin
      || (parsed.protocol !== 'https:' && parsed.protocol !== 'http:')
      || parsed.username !== ''
      || parsed.password !== ''
      || parsed.pathname !== '/'
      || parsed.hash !== ''
    ) {
      return fallback
    }
    const keys = [...parsed.searchParams.keys()]
    if (keys.length === 0)
      return fallback
    if (keys.length !== 1 || keys[0] !== 'tab')
      return fallback
    const tab = (parsed.searchParams.get('tab') ?? '').trim()
    if (!tab)
      return fallback
    return `${origin}/?tab=${encodeURIComponent(tab)}`
  }
  catch {
    return fallback
  }
}

self.addEventListener('install', (event) => {
  event.waitUntil(self.skipWaiting())
})

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim())
})

self.addEventListener('push', (event) => {
  let payload = {}
  if (event.data) {
    try {
      payload = event.data.json()
    }
    catch {
      payload = { body: event.data.text() }
    }
  }
  const title = typeof payload.title === 'string' && payload.title.trim()
    ? payload.title.trim()
    : DEFAULT_TITLE
  const body = typeof payload.body === 'string' ? payload.body : ''
  const tag = typeof payload.tag === 'string' && payload.tag ? payload.tag : undefined
  const url = resolveSameOriginUrl(payload.url)
  const workerId = typeof payload.workerId === 'string' ? payload.workerId : ''

  event.waitUntil(
    self.registration.showNotification(title, {
      body,
      tag,
      data: { url, workerId },
    }),
  )
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const targetUrl = resolveSameOriginUrl(event.notification.data?.url)

  event.waitUntil((async () => {
    const windowClients = await self.clients.matchAll({
      type: 'window',
      includeUncontrolled: true,
    })
    for (const client of windowClients) {
      if (client.url.startsWith(self.location.origin)) {
        if ('navigate' in client && typeof client.navigate === 'function' && client.url !== targetUrl) {
          try {
            await client.navigate(targetUrl)
          }
          catch {
            // Focus the existing window even if navigation is refused.
          }
        }
        if ('focus' in client && typeof client.focus === 'function')
          return client.focus()
      }
    }
    if (self.clients.openWindow)
      return self.clients.openWindow(targetUrl)
    return undefined
  })())
})
