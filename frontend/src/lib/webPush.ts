import type { WebPushSubscription } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { workerNotificationChannel } from '~/api/workerRpc'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

export const PUSH_SERVICE_WORKER_PATH = '/push-sw.js'

const localSubscriptionsByWorker = new Map<string, { subscriptionId: string, endpoint: string }>()

function clearLocalSubscriptions(): void {
  localSubscriptionsByWorker.clear()
}

onStorageAccountChange(clearLocalSubscriptions)
registerTestResetHook(clearLocalSubscriptions)

/** Returns the per-Worker Service Worker scope for Web Push registrations. */
export function workerPushScope(workerId: string): string {
  return `/push-workers/${encodeURIComponent(workerId)}/`
}

/** Reports whether subscriptionId is known to belong to this browser for workerId. */
export function isLocalBrowserWebPushSubscription(workerId: string, subscriptionId: string): boolean {
  return localSubscriptionsByWorker.get(workerId)?.subscriptionId === subscriptionId
}

export function isWebPushSupported(): boolean {
  return typeof window !== 'undefined'
    && typeof navigator !== 'undefined'
    && 'serviceWorker' in navigator
    && 'PushManager' in window
    && 'Notification' in window
}

export function getNotificationPermissionState(): NotificationPermission | 'unsupported' {
  if (!isWebPushSupported())
    return 'unsupported'
  return Notification.permission
}

/** Produces a concise browser + OS label for a Web Push subscription row. */
export function defaultDeviceLabel(userAgent = typeof navigator !== 'undefined' ? navigator.userAgent : ''): string {
  let browser = 'Browser'
  if (/Edg\//.test(userAgent))
    browser = 'Edge'
  else if (/Firefox\//.test(userAgent))
    browser = 'Firefox'
  else if (/Chrome\//.test(userAgent) && !/Chromium\//.test(userAgent))
    browser = 'Chrome'
  else if (/Safari\//.test(userAgent))
    browser = 'Safari'

  let os = ''
  if (/iPhone|iPad/.test(userAgent))
    os = 'iOS'
  else if (/Android/.test(userAgent))
    os = 'Android'
  else if (/Mac OS X|Macintosh/.test(userAgent))
    os = 'macOS'
  else if (/Windows/.test(userAgent))
    os = 'Windows'
  else if (/Linux/.test(userAgent))
    os = 'Linux'

  return os ? `${browser} on ${os}` : browser
}

/**
 * Waits for the exact per-Worker registration to have an active Service Worker.
 * Global `navigator.serviceWorker.ready` cannot be used because the app page `/`
 * sits outside `/push-workers/<workerId>/`.
 */
export async function waitForActiveServiceWorker(registration: ServiceWorkerRegistration): Promise<ServiceWorker> {
  if (registration.active)
    return registration.active
  const candidate = registration.installing ?? registration.waiting
  if (!candidate)
    throw new Error('The Web Push service worker failed to activate.')
  if (candidate.state === 'activated')
    return candidate
  if (candidate.state === 'redundant')
    throw new Error('The Web Push service worker became redundant before activation.')
  return new Promise<ServiceWorker>((resolve, reject) => {
    const onStateChange = () => {
      if (candidate.state === 'activated') {
        candidate.removeEventListener('statechange', onStateChange)
        resolve(candidate)
      }
      else if (candidate.state === 'redundant') {
        candidate.removeEventListener('statechange', onStateChange)
        reject(new Error('The Web Push service worker became redundant before activation.'))
      }
    }
    candidate.addEventListener('statechange', onStateChange)
  })
}

function bytesEqual(a: Uint8Array, b: Uint8Array): boolean {
  if (a.byteLength !== b.byteLength)
    return false
  for (let i = 0; i < a.byteLength; i++) {
    if (a[i] !== b[i])
      return false
  }
  return true
}

function toArrayBuffer(bytes: Uint8Array): ArrayBuffer {
  const copy = new Uint8Array(bytes.byteLength)
  copy.set(bytes)
  return copy.buffer
}

/** Looks up this browser's existing PushSubscription for a specific Worker scope. */
export async function getWorkerBrowserPushSubscription(workerId: string): Promise<PushSubscription | null> {
  if (!isWebPushSupported() || !workerId)
    return null
  const scope = workerPushScope(workerId)
  const registration = await navigator.serviceWorker.getRegistration(scope)
  if (!registration)
    return null
  return registration.pushManager.getSubscription()
}

/**
 * Registers the per-Worker Service Worker, subscribes through PushManager using
 * the Worker's VAPID public key, and persists the subscription on that Worker.
 * Reconciles existing browser subscriptions if keys changed or server writes fail.
 */
export async function subscribeWorkerWebPush(
  workerId: string,
  label = defaultDeviceLabel(),
): Promise<WebPushSubscription> {
  if (!isWebPushSupported())
    throw new Error('This browser does not support Web Push notifications.')

  let permission = Notification.permission
  if (permission === 'default')
    permission = await Notification.requestPermission()
  if (permission !== 'granted')
    throw new Error('Notification permission was denied in this browser.')

  const vapidResp = await workerNotificationChannel.getWebPushVapidKey(workerId, {})
  const publicKey = vapidResp.publicKey
  if (publicKey.byteLength !== 65)
    throw new Error('The Worker returned an invalid Web Push signing key.')

  const scope = workerPushScope(workerId)
  const registration = await navigator.serviceWorker.register(PUSH_SERVICE_WORKER_PATH, { scope })
  await waitForActiveServiceWorker(registration)

  let subscription = await registration.pushManager.getSubscription()
  let createdFresh = false
  if (subscription) {
    const existingKey = subscription.options.applicationServerKey
    if (existingKey && !bytesEqual(new Uint8Array(existingKey), publicKey)) {
      await subscription.unsubscribe()
      subscription = null
    }
  }
  if (!subscription) {
    subscription = await registration.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: toArrayBuffer(publicKey),
    })
    createdFresh = true
  }

  const p256dhBuf = subscription.getKey('p256dh')
  const authBuf = subscription.getKey('auth')
  if (!p256dhBuf || !authBuf) {
    if (createdFresh)
      await subscription.unsubscribe().catch(() => {})
    throw new Error('The browser returned incomplete Web Push encryption keys.')
  }

  try {
    const resp = await workerNotificationChannel.subscribeWebPush(workerId, {
      endpoint: subscription.endpoint,
      p256dh: new Uint8Array(p256dhBuf),
      auth: new Uint8Array(authBuf),
      label,
      userAgent: navigator.userAgent,
    })
    if (!resp.subscription)
      throw new Error('The Worker returned no Web Push subscription.')
    localSubscriptionsByWorker.set(workerId, {
      subscriptionId: resp.subscription.id,
      endpoint: subscription.endpoint,
    })
    return resp.subscription
  }
  catch (err) {
    if (createdFresh)
      await subscription.unsubscribe().catch(() => {})
    throw err
  }
}

/**
 * Removes a Web Push subscription from the Worker and reconciles the local
 * browser PushSubscription only after server deletion succeeds and only when
 * this browser owns the removed subscription (or when explicitly requested).
 */
export async function unsubscribeWorkerWebPush(
  workerId: string,
  subscriptionId: string,
  options?: { unsubscribeLocalBrowser?: boolean },
): Promise<void> {
  await workerNotificationChannel.deleteWebPushSubscription(workerId, { subscriptionId })
  const local = localSubscriptionsByWorker.get(workerId)
  const shouldUnsubscribeLocal = options?.unsubscribeLocalBrowser ?? (local?.subscriptionId === subscriptionId)
  if (!shouldUnsubscribeLocal)
    return
  if (local?.subscriptionId === subscriptionId)
    localSubscriptionsByWorker.delete(workerId)
  try {
    const sub = await getWorkerBrowserPushSubscription(workerId)
    if (sub && (!local || sub.endpoint === local.endpoint || options?.unsubscribeLocalBrowser === true))
      await sub.unsubscribe()
  }
  catch {
    // Browser cleanup is best-effort once the server subscription is removed.
  }
}
