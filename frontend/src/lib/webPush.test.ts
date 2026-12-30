import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { runInNewContext } from 'node:vm'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerNotificationChannel } from '~/api/workerRpc'
import {
  defaultDeviceLabel,
  PUSH_SERVICE_WORKER_PATH,
  sanitizePushTargetUrl,
  subscribeWorkerWebPush,
  unsubscribeWorkerWebPush,
  waitForActiveServiceWorker,
  workerPushScope,
} from './webPush'

vi.mock('~/api/workerRpc', () => ({
  workerNotificationChannel: {
    getWebPushVapidKey: vi.fn(),
    subscribeWebPush: vi.fn(),
    deleteWebPushSubscription: vi.fn(),
  },
}))

const mockedRpc = vi.mocked(workerNotificationChannel)

function makeFakeRegistration(opts?: {
  initialState?: ServiceWorkerState
  existingSub?: PushSubscription | null
  subscribeResult?: PushSubscription
}) {
  const listeners = new Set<() => void>()
  const sw = {
    state: opts?.initialState ?? 'activated',
    addEventListener: (_type: string, fn: () => void) => listeners.add(fn),
    removeEventListener: (_type: string, fn: () => void) => listeners.delete(fn),
  } as unknown as ServiceWorker

  const pushManager = {
    getSubscription: vi.fn(async () => opts?.existingSub ?? null),
    subscribe: vi.fn(async () => opts?.subscribeResult ?? makeFakeSubscription()),
  }

  const registration = {
    active: opts?.initialState && opts.initialState !== 'activated' ? null : sw,
    installing: opts?.initialState && opts.initialState !== 'activated' ? sw : null,
    waiting: null,
    pushManager,
  } as unknown as ServiceWorkerRegistration

  return {
    registration,
    pushManager,
    advanceState(next: ServiceWorkerState) {
      ;(sw as unknown as { state: ServiceWorkerState }).state = next
      for (const fn of [...listeners]) fn()
    },
  }
}

function makeFakeSubscription(opts?: {
  endpoint?: string
  applicationServerKey?: Uint8Array
  p256dh?: Uint8Array
  auth?: Uint8Array
}) {
  const p256dh = opts?.p256dh ?? new Uint8Array(65).fill(4)
  const auth = opts?.auth ?? new Uint8Array(16).fill(7)
  const appKey = opts?.applicationServerKey ?? new Uint8Array(65).fill(2)
  return {
    endpoint: opts?.endpoint ?? 'https://push.example.test/sub-1',
    options: { applicationServerKey: appKey.buffer.slice(0) },
    getKey: vi.fn((name: string) => {
      if (name === 'p256dh')
        return p256dh.buffer.slice(0)
      if (name === 'auth')
        return auth.buffer.slice(0)
      return null
    }),
    unsubscribe: vi.fn(async () => true),
  } as unknown as PushSubscription
}

describe('webPush', () => {
  const originalServiceWorker = navigator.serviceWorker
  const originalNotification = window.Notification
  const originalPushManager = (window as unknown as Record<string, unknown>).PushManager

  beforeEach(() => {
    vi.clearAllMocks()
    Object.defineProperty(window, 'PushManager', { value: function PushManager() {}, configurable: true })
    Object.defineProperty(window, 'Notification', {
      value: { permission: 'granted', requestPermission: vi.fn(async () => 'granted') },
      configurable: true,
    })
  })

  afterEach(() => {
    Object.defineProperty(navigator, 'serviceWorker', { value: originalServiceWorker, configurable: true })
    Object.defineProperty(window, 'Notification', { value: originalNotification, configurable: true })
    Object.defineProperty(window, 'PushManager', { value: originalPushManager, configurable: true })
  })

  it('builds encoded per-Worker Service Worker scopes', () => {
    expect(workerPushScope('mac-studio')).toBe('/push-workers/mac-studio/')
    expect(workerPushScope('w/1 2')).toBe('/push-workers/w%2F1%202/')
  })

  it('accepts only same-origin LeapMux root tab deep links', () => {
    expect(sanitizePushTargetUrl('/?tab=agent-1', 'https://app.example.test')).toBe('https://app.example.test/?tab=agent-1')
    expect(sanitizePushTargetUrl('https://app.example.test/?tab=agent-1', 'https://app.example.test')).toBe('https://app.example.test/?tab=agent-1')
    expect(sanitizePushTargetUrl('/?tab=tab%2Fwith%20space', 'https://app.example.test')).toBe('https://app.example.test/?tab=tab%2Fwith%20space')
    expect(sanitizePushTargetUrl('/', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('/?tab=', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('/?tab=%20', 'https://app.example.test')).toBe('https://app.example.test/')
    // Reject non-tab same-origin routes, extra query params, and hashes.
    expect(sanitizePushTargetUrl('/oauth/authorize?client_id=evil', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('/workspaces/ws-demo?tab=tab-demo-42', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('https://app.example.test/workspace/w1', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('/?registerWorker=evil', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('/?tab=agent-1&registerWorker=evil', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('/?tab=agent-1#section', 'https://app.example.test')).toBe('https://app.example.test/')
    // Reject cross-origin and non-HTTP(S) URLs.
    expect(sanitizePushTargetUrl('https://evil.example.test/?tab=agent-1', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('javascript:alert(1)', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('//evil.example.test/?tab=a', 'https://app.example.test')).toBe('https://app.example.test/')
    expect(sanitizePushTargetUrl('', 'https://app.example.test')).toBe('https://app.example.test/')
  })

  it('restricts /push-sw.js notification click routing to same-origin LeapMux root tab links', async () => {
    const swPath = resolve(import.meta.dirname, '../../public/push-sw.js')
    const swSource = readFileSync(swPath, 'utf8')
    const origin = 'https://app.example.test'
    const listeners: Record<string, Array<(event: unknown) => void>> = {}
    const openedUrls: string[] = []
    const fakeSelf = {
      location: { origin },
      registration: {
        showNotification: async () => {},
      },
      clients: {
        matchAll: async () => [],
        openWindow: async (u: string) => {
          openedUrls.push(u)
          return null
        },
      },
      addEventListener: (type: string, fn: (event: unknown) => void) => {
        listeners[type] = [...(listeners[type] ?? []), fn]
      },
    }
    runInNewContext(swSource, { self: fakeSelf, URL })

    const pending: Promise<unknown>[] = []
    for (const url of [
      '/?tab=tab-demo-42',
      '/oauth/authorize?client_id=evil',
      '/workspaces/ws-demo?tab=tab-demo-42',
      '/?tab=tab-demo-42&registerWorker=evil',
      'https://evil.example.test/?tab=tab-demo-42',
    ]) {
      for (const fn of listeners.notificationclick ?? []) {
        fn({
          notification: { data: { url }, close: () => {} },
          waitUntil: (p: Promise<unknown>) => pending.push(p),
        })
      }
    }
    await Promise.all(pending)

    expect(openedUrls).toEqual([
      `${origin}/?tab=tab-demo-42`,
      `${origin}/`,
      `${origin}/`,
      `${origin}/`,
      `${origin}/`,
    ])
  })

  it('formats concise device labels from user agents', () => {
    expect(defaultDeviceLabel('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0')).toBe('Chrome on macOS')
    expect(defaultDeviceLabel('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0) Safari/605.1')).toBe('Safari on iOS')
    expect(defaultDeviceLabel('Mozilla/5.0 (X11; Linux x86_64) Firefox/131.0')).toBe('Firefox on Linux')
  })

  it('awaits activation on the per-Worker registration without reading navigator.serviceWorker.ready', async () => {
    const fake = makeFakeRegistration({ initialState: 'installing' })
    const promise = waitForActiveServiceWorker(fake.registration)
    fake.advanceState('activated')
    await expect(promise).resolves.toBeDefined()
  })

  it('registers /push-sw.js under the per-Worker scope and sends raw protobuf key bytes', async () => {
    const vapidKey = new Uint8Array(65).fill(9)
    const p256dh = new Uint8Array(65).fill(5)
    const auth = new Uint8Array(16).fill(3)
    const browserSub = makeFakeSubscription({ applicationServerKey: vapidKey, p256dh, auth })
    const fake = makeFakeRegistration({ subscribeResult: browserSub })
    const register = vi.fn(async () => fake.registration)
    Object.defineProperty(navigator, 'serviceWorker', {
      value: { register, getRegistration: vi.fn(async () => fake.registration) },
      configurable: true,
    })

    mockedRpc.getWebPushVapidKey.mockResolvedValue({ publicKey: vapidKey, workerId: 'w-1' } as never)
    mockedRpc.subscribeWebPush.mockResolvedValue({
      subscription: { id: 'sub-1', label: 'Chrome on macOS' },
    } as never)

    const result = await subscribeWorkerWebPush('w-1', 'Chrome on macOS')
    expect(result.id).toBe('sub-1')
    expect(register).toHaveBeenCalledWith(PUSH_SERVICE_WORKER_PATH, { scope: '/push-workers/w-1/' })
    expect(mockedRpc.subscribeWebPush).toHaveBeenCalledWith('w-1', expect.objectContaining({
      endpoint: 'https://push.example.test/sub-1',
      p256dh,
      auth,
      label: 'Chrome on macOS',
    }))
  })

  it('unsubscribes a newly created browser subscription when server persistence fails', async () => {
    const vapidKey = new Uint8Array(65).fill(9)
    const browserSub = makeFakeSubscription({ applicationServerKey: vapidKey })
    const fake = makeFakeRegistration({ subscribeResult: browserSub })
    Object.defineProperty(navigator, 'serviceWorker', {
      value: { register: vi.fn(async () => fake.registration) },
      configurable: true,
    })
    mockedRpc.getWebPushVapidKey.mockResolvedValue({ publicKey: vapidKey, workerId: 'w-1' } as never)
    mockedRpc.subscribeWebPush.mockRejectedValue(new Error('server rejected'))

    await expect(subscribeWorkerWebPush('w-1')).rejects.toThrow('server rejected')
    expect(browserSub.unsubscribe).toHaveBeenCalledTimes(1)
  })

  it('replaces a browser subscription whose VAPID key differs from the Worker key', async () => {
    const oldKey = new Uint8Array(65).fill(1)
    const newKey = new Uint8Array(65).fill(2)
    const oldSub = makeFakeSubscription({ applicationServerKey: oldKey })
    const newSub = makeFakeSubscription({ endpoint: 'https://push.example.test/sub-2', applicationServerKey: newKey })
    const fake = makeFakeRegistration({ existingSub: oldSub, subscribeResult: newSub })
    Object.defineProperty(navigator, 'serviceWorker', {
      value: { register: vi.fn(async () => fake.registration) },
      configurable: true,
    })
    mockedRpc.getWebPushVapidKey.mockResolvedValue({ publicKey: newKey, workerId: 'w-1' } as never)
    mockedRpc.subscribeWebPush.mockResolvedValue({ subscription: { id: 'sub-2', label: 'Work' } } as never)

    await subscribeWorkerWebPush('w-1', 'Work')
    expect(oldSub.unsubscribe).toHaveBeenCalledTimes(1)
    expect(fake.pushManager.subscribe).toHaveBeenCalledTimes(1)
  })

  it('reconciles both server and browser state on unsubscribe', async () => {
    const browserSub = makeFakeSubscription()
    const fake = makeFakeRegistration({ existingSub: browserSub })
    Object.defineProperty(navigator, 'serviceWorker', {
      value: { getRegistration: vi.fn(async () => fake.registration) },
      configurable: true,
    })
    mockedRpc.deleteWebPushSubscription.mockResolvedValue({} as never)

    await unsubscribeWorkerWebPush('w-1', 'sub-1')
    expect(mockedRpc.deleteWebPushSubscription).toHaveBeenCalledWith('w-1', { subscriptionId: 'sub-1' })
    expect(browserSub.unsubscribe).toHaveBeenCalledTimes(1)
  })
})
