import type { ActionPerformed } from '@tauri-apps/plugin-notification'
import { createLogger } from '~/lib/logger'

const log = createLogger('desktop-notification-clicks')

/**
 * The action with which the notification plugin reports a click on a
 * notification itself, as opposed to a click on one of its action buttons.
 */
const CLICK_ACTION = 'tap'

/**
 * How many notifications of this page the router remembers. A click on an
 * older one opens nothing; the shell still brings the window forward. A
 * notification can wait in the system's notification list for days, so the
 * router keeps more than the screen shows, and a limit, because nothing tells
 * the page that the user cleared one.
 */
export const REMEMBERED_NOTIFICATION_CLICKS = 200

export interface NotificationClickRouterDeps {
  /**
   * Register the plugin's `onAction` listener. The plugin delivers each
   * action on a notification of the app to the listener of every window.
   */
  listen: (handler: (event: ActionPerformed) => void) => Promise<unknown>
  /** A new 32-bit notification id; the router draws again when one is taken. */
  nextId: () => number
}

/**
 * Route a click on a desktop notification of the Tauri app to what it opens.
 *
 * The plugin reports a click to the listener of every window, with the id
 * that the notification was shown under. Each page remembers what its own
 * notifications open, by that id, and ignores the rest. The shell brings the
 * main window forward on any click (`notification_click.rs`), so the router
 * only opens the tab.
 */
export function createNotificationClickRouter(deps: NotificationClickRouterDeps) {
  // In the order of registration, so the first key is the oldest.
  const opens = new Map<number, () => void>()
  let listening: Promise<unknown> | undefined

  const onAction = (event: ActionPerformed) => {
    const id = event.notification?.id
    if (event.actionId !== CLICK_ACTION || id === undefined)
      return
    const open = opens.get(id)
    if (!open)
      return
    opens.delete(id)
    open()
  }

  return {
    /**
     * Remember `open` for a new notification, and resolve with the id to show
     * the notification under. Resolves with undefined when the router cannot
     * listen: the notification then shows without an id, and a click on it
     * opens nothing. The next notification tries to listen again.
     */
    async register(open: () => void): Promise<number | undefined> {
      listening ??= deps.listen(onAction)
      try {
        await listening
      }
      catch (err) {
        listening = undefined
        log.warn('cannot listen for clicks on desktop notifications', err)
        return undefined
      }
      let id = deps.nextId()
      while (opens.has(id))
        id = deps.nextId()
      opens.set(id, open)
      if (opens.size > REMEMBERED_NOTIFICATION_CLICKS) {
        const oldest = opens.keys().next()
        if (!oldest.done)
          opens.delete(oldest.value)
      }
      return id
    },
  }
}

export type NotificationClickRouter = ReturnType<typeof createNotificationClickRouter>
