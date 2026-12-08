import type { DesktopAppNotification } from '~/api/platformBridge'
import { isTauriApp, platformBridge } from '~/api/platformBridge'
import { showInfoToast } from '~/components/common/Toast'
import { loadBrowserPrefs } from '~/lib/browserPreferences'

/** Dedupe window for the same notification tag (ms). */
const TAG_DEDUPE_MS = 3_000
/**
 * Hard cap on the dedupe set. The only production tag today is the terminalId
 * (low cardinality), so reaching the cap needs 256+ distinct notifying
 * terminals inside a 3s window. At the cap, drop everything rather than
 * refusing to dedupe — dedupe is best-effort, not a guarantee.
 */
const MAX_RECENT_TAGS = 256

const recentTags = new Map<string, number>()

function pruneExpiredTags(now: number): void {
  for (const [tag, at] of recentTags) {
    if (now - at >= TAG_DEDUPE_MS)
      recentTags.delete(tag)
  }
  if (recentTags.size > MAX_RECENT_TAGS) {
    // Unreachable in normal use (the 3s window expires entries faster than 256
    // distinct tags accumulate), but bounds memory against a pathological burst.
    recentTags.clear()
  }
}

/** Whether OS notifications can be shown (API present; permission may still be needed). */
export function osNotificationsAvailable(): boolean {
  if (isTauriApp())
    return true
  return typeof Notification !== 'undefined'
}

/** Request permission; returns true when granted. */
export async function requestOsNotificationPermission(): Promise<boolean> {
  if (isTauriApp())
    return platformBridge.requestNotificationPermission()
  if (typeof Notification === 'undefined')
    return false
  if (Notification.permission === 'granted')
    return true
  if (Notification.permission === 'denied')
    return false
  const result = await Notification.requestPermission()
  return result === 'granted'
}

function prefEnabled(): boolean {
  return loadBrowserPrefs().desktopNotifications === true
}

/**
 * A desktop notification: its text, and what a click on it opens. A click
 * brings the app's window forward whether or not the notification opens
 * anything.
 */
export interface DesktopNotification extends DesktopAppNotification {
  /**
   * A notification with a tag replaces an earlier one with the same tag where
   * the platform supports tags, as browsers do. The desktop app ignores it.
   */
  tag?: string | undefined
}

/**
 * Show a desktop notification, when the user turned desktop notifications on
 * and the platform shows one. Calls `onUnavailable` instead when it cannot: the
 * preference is off, the permission is missing, the API is absent, or the
 * platform refused. The desktop app shows it through its own notification
 * plugin, and a browser through the Notification API.
 */
export function showDesktopNotification(notification: DesktopNotification, onUnavailable: () => void): void {
  if (!prefEnabled()) {
    onUnavailable()
    return
  }
  if (isTauriApp()) {
    void platformBridge.showNotification({
      title: notification.title,
      body: notification.body,
      open: notification.open,
    }).catch(() => onUnavailable())
    return
  }
  if (!osNotificationsAvailable() || Notification.permission !== 'granted') {
    onUnavailable()
    return
  }
  let shown: Notification
  try {
    shown = new Notification(notification.title, {
      body: notification.body,
      ...(notification.tag !== undefined
        ? { tag: notification.tag }
        : {}),
    })
  }
  catch {
    onUnavailable()
    return
  }
  // A click does not bring the page forward by itself in every browser.
  shown.onclick = () => {
    window.focus()
    shown.close()
    notification.open?.()
  }
}

/**
 * Best-effort desktop/browser notification. Falls back to an in-app toast when
 * unavailable, denied, or the user has not opted in. The tag dedupe applies to
 * BOTH paths so a chatty program (e.g. a build loop emitting OSC 9 every loop)
 * cannot spam toasts when OS notifications are disabled — without it the
 * pre-pref `return` skips the dedupe entirely.
 */
export function notifyOs(opts: DesktopNotification): void {
  const message = opts.body
    ? `${opts.title}: ${opts.body}`
    : opts.title
  const now = Date.now()
  if (opts.tag) {
    pruneExpiredTags(now)
    const last = recentTags.get(opts.tag)
    if (last !== undefined && now - last < TAG_DEDUPE_MS) {
      // Within the dedupe window — OS replace-by-tag already covers this, and
      // a toast would spam; suppress both. After the window, notify again.
      return
    }
    recentTags.set(opts.tag, now)
  }

  showDesktopNotification(opts, () => {
    if (opts.open)
      showInfoToast(message, { label: 'Open', run: opts.open })
    else
      showInfoToast(message)
  })
}

/** Test helper: clear dedupe set. */
export function _resetOsNotificationDedupeForTests(): void {
  recentTags.clear()
}
