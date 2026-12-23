import type { NotificationToastContent } from '~/components/common/Toast'
import { workerPrivate } from '~/api/workerRpc'
import { dismissNotificationToast, showNotificationToast } from '~/components/common/Toast'
import { createLogger } from '~/lib/logger'
import { showDesktopNotification } from '~/lib/osNotification'

const log = createLogger('userNotification')

/** A notification that a process asked for through `leapmux control notify`. */
export interface UserNotificationContent extends NotificationToastContent {
  workerId: string
  id: string
}

/**
 * Show a notification that a process asked for: a toast in this window always,
 * and a desktop notification as well while the page is hidden, when the user
 * turned desktop notifications on (see `showDesktopNotification`).
 *
 * Every open window of the account shows the toast, because each one holds
 * its own stream. The desktop notification uses the Worker's ID so each
 * window uses the same tag for the same post.
 *
 * Dismissing the toast calls `workerPrivate.clearNotification` on the owning
 * Worker so every connected device dismisses the same notification. A click on
 * the desktop notification opens its destination, as the toast's button does,
 * and dismisses the toast: the user acted on the notification.
 */
export function showUserNotification(notification: UserNotificationContent): void {
  const { workerId, onDismiss: callerOnDismiss, ...toastContent } = notification
  showNotificationToast({
    ...toastContent,
    onDismiss: () => {
      callerOnDismiss?.()
      if (!workerId || !notification.id)
        return
      void workerPrivate.clearNotification(workerId, { id: notification.id }).catch((err: unknown) => {
        log.warn('Failed to clear user notification on worker', {
          workerId,
          id: notification.id,
          err,
        })
      })
    },
  })
  if (document.visibilityState !== 'hidden')
    return
  const lines = [notification.body]
  if (notification.sourceTabTitle)
    lines.push(`From ${notification.sourceTabTitle}`)
  const body = lines.filter(line => line !== '').join('\n')
  // The toast above already told the user, so a missing desktop notification
  // needs no fallback.
  const tag = `leapmux-notify:${notification.id}`
  const destination = notification.destination
  showDesktopNotification({
    title: notification.title,
    body,
    tag,
    open: destination
      ? () => {
          dismissNotificationToast(notification.id)
          destination.run()
        }
      : undefined,
  }, () => {})
}
