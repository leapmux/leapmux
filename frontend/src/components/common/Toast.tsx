import { createSignal } from 'solid-js'
import { render } from 'solid-js/web'
import { isDisconnectError } from '~/api/workerErrors'
import { Tooltip } from '~/components/common/Tooltip'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { clippedText } from '~/styles/shared.css'
import { placeToasts } from './toastLayer'

const log = createLogger('toast')

type ToastType = 'danger' | 'success'

/**
 * The caught value behind a toast. A string is refused, because `formatErrorMessage` shows
 * only the message of an `Error`, and the user would never read the string. Put a reason that
 * is a string into the message of the toast.
 */
type ToastError<E> = E extends string ? never : E

/** Show a warning toast and log the error at warn level. */
export function showWarnToast<E = undefined>(message: string, err?: ToastError<E>, options?: { signal?: AbortSignal }) {
  log.warn(message, err)
  return renderToast(formatErrorMessage(err, message), 'danger', undefined, undefined, undefined, options?.signal)
}

/**
 * Show a warning toast whose copy the CALLER owns, and log `err` as the cause.
 *
 * `showWarnToast` renders `err.message` and keeps its own `message` only as a
 * fallback for a thrown non-Error. That is right when the error carries a
 * sentence the user can act on, and wrong for a transport failure, whose message
 * names our own plumbing: "channel not open", "channel disconnected", "cannot
 * send channel message: WebSocket not open". The user read the jargon and the
 * app's real sentence never reached the screen.
 *
 * Use this where the caller knows what to say and the error is a diagnostic.
 */
export function showWarnToastWithLoggedCause(message: string, err: unknown) {
  log.warn(message, err)
  renderToast(message, 'danger')
}

/**
 * Show a warning toast, unless a dropped connection is what failed the
 * operation.
 *
 * For a BACKGROUND operation the app retries on its own. See `isDisconnectError`
 * for which failures qualify and why a user-requested operation must not use
 * this.
 *
 * It lives here, beside its siblings, rather than in a module of its own: a
 * reader choosing a toast helper then sees every option in one place, and the
 * import it costs is one predicate with no cycle back to the components layer.
 */
export function showWarnToastUnlessDisconnected<E>(message: string, err: ToastError<E>) {
  if (isDisconnectError(err)) {
    log.debug('suppressed a background failure that the dropped connection explains', { message, err })
    return
  }
  showWarnToast(message, err)
}

/**
 * Show a warning toast that stays until the user dismisses it.
 *
 * For states that do NOT recover on their own — a user-events stream closed
 * with a terminal code, say, where nothing schedules a retry. The default
 * three-second toast is sized for "something went wrong, we are handling it";
 * a user who looks away for four seconds would otherwise find a frozen UI with
 * the only explanation already gone.
 */
export function showStickyWarnToast<E = undefined>(message: string, err?: ToastError<E>) {
  log.warn(message, err)
  renderToast(formatErrorMessage(err, message), 'danger', 0)
}

/** Show an error toast and log the error at error level. */
export function showErrorToast<E = undefined>(message: string, err?: ToastError<E>) {
  log.error(message, err)
  renderToast(formatErrorMessage(err, message), 'danger')
}

/**
 * A button of a toast, below its text: the label, and what a click runs. The
 * click also dismisses the toast. The close button stays the way out that runs
 * nothing.
 */
export interface ToastAction {
  label: string
  run: () => void
}

/**
 * How long a toast with an action stays. The reader must read the text and then
 * reach the button, which the three-second toast does not leave time for.
 */
export const ACTION_TOAST_MS = 10_000

export interface ShowInfoToastOptions {
  durationMs?: number | undefined
  signal?: AbortSignal | undefined
  onDismiss?: (() => void) | undefined
}

/** Show an informational (success) toast, with a button when `action` is given. Returns a dismiss handle. */
export function showInfoToast(message: string, action?: ToastAction, options?: ShowInfoToastOptions): () => void {
  const durationMs = options?.durationMs ?? (action ? ACTION_TOAST_MS : 3000)
  return renderToast(message, 'success', durationMs, action, options?.onDismiss, options?.signal)
}

/** What a notification toast shows. */
export interface NotificationToastContent {
  id?: string
  title: string
  /** More text below the title. Empty shows none. */
  body: string
  /** The title of the tab that sent the notification, when it is known. */
  sourceTabTitle: string | undefined
  /** What the notification is about. The toast shows it as its action, which opens it. */
  destination?: ToastAction | undefined
  /** Invoked when the user clicks the close button (`[data-close]`). */
  onDismiss?: (() => void) | undefined
}

/**
 * How long a notification toast stays. A process asked to tell the user
 * something, often while the user looks at another window, so it outlasts the
 * three-second toast that reports the app's own progress. It is not sticky: a
 * script that notifies in a loop must not bury the screen in toasts that each
 * need a click.
 */
export const NOTIFICATION_TOAST_MS = 10_000

/**
 * Show a notification that a process asked for (`leapmux control notify`):
 * the title, the body below it, and the tab that sent it.
 */
export function showNotificationToast(content: NotificationToastContent) {
  renderToast(content, 'success', NOTIFICATION_TOAST_MS, content.destination, content.onDismiss)
}

/** Show a warning with an action that stays available until dismissed. */
export function showWarningNotificationToast(content: NotificationToastContent, err?: unknown) {
  log.warn(content.title, err)
  renderToast(content, 'danger', 0, content.destination, content.onDismiss)
}

export function dismissNotificationToast(id: string) {
  if (!id)
    return
  for (const toast of document.querySelectorAll<HTMLElement>('output[data-notification-id]')) {
    if (toast.dataset.notificationId === id)
      dismissToast(toast)
  }
}

/**
 * Live sticky toasts, keyed by the text they render.
 *
 * A sticky toast has no dismiss timer, so the only thing that ends one is the
 * user's click — which is why "announce this once" cannot live in a CALLER. A
 * caller-side latch never learns about the dismissal, so it turns one click into
 * a permanent mute and the next genuinely-new refusal is announced nowhere at
 * all. Here the entry dies with the toast, so the suppression lasts exactly as
 * long as the message is still on screen.
 *
 * Keyed on the rendered text, because that is what the user would be shown
 * twice: two causes that render the same sentence have nothing to add by
 * stacking, and two that render differently are not deduped.
 */
const liveSticky = new Map<string, HTMLElement>()

interface ToastActionLifecycle {
  onExit: () => void
  dispose: () => void
}

const toastActionLifecycles = new WeakMap<HTMLElement, ToastActionLifecycle>()

/**
 * Fill a toast's message element. A string is one line of text. A
 * notification is three parts, each its own element, and each set through
 * `textContent`: the text comes from a process, so none of it may become
 * markup.
 */
function fillToastMessage(el: HTMLElement, content: string | NotificationToastContent) {
  if (typeof content === 'string') {
    // A path or a commit ID is one word that can be wider than the toast.
    el.style.overflowWrap = 'anywhere'
    el.textContent = content
    return
  }
  const title = document.createElement('div')
  title.className = 'toast-title'
  title.style.fontWeight = '600'
  title.style.overflowWrap = 'anywhere'
  title.textContent = content.title
  el.appendChild(title)
  if (content.body) {
    const body = document.createElement('div')
    body.className = 'toast-body'
    // The body is a few lines, such as the end of a build log, so its line
    // breaks stay. A long one scrolls inside the toast instead of filling the
    // screen.
    body.style.whiteSpace = 'pre-wrap'
    body.style.overflowWrap = 'anywhere'
    body.style.maxHeight = '12em'
    body.style.overflowY = 'auto'
    body.textContent = content.body
    el.appendChild(body)
  }
  if (content.sourceTabTitle) {
    const source = document.createElement('div')
    source.className = 'toast-source'
    source.style.color = 'var(--muted-foreground)'
    source.style.fontSize = 'var(--text-8)'
    source.style.overflowWrap = 'anywhere'
    source.textContent = `From ${content.sourceTabTitle}`
    el.appendChild(source)
  }
}

/**
 * Mount the button of an action onto the live toast node as a right-aligned
 * footer row spanning the full width of the toast.
 *
 * Mounted after `host.toast.el` because Oat mounts `el.cloneNode(true)`, which
 * drops listeners and Solid reactive ownership. Uses `clippedText` directly
 * (exception 4 in `~/styles/shared.css.ts`) inside a `<Tooltip showWhen="clipped">`
 * wrapping the `<button>` so hover on any part of the button and keyboard focus
 * on the button open the full-label tooltip when the inner label clips.
 */
function mountToastAction(mounted: HTMLElement, action: ToastAction) {
  const actions = document.createElement('div')
  actions.className = 'toast-actions'
  actions.style.gridColumn = '1 / -1'
  actions.style.minWidth = '0'
  actions.style.maxWidth = '100%'
  actions.style.display = 'flex'
  actions.style.flexWrap = 'wrap'
  actions.style.justifyContent = 'flex-end'
  actions.style.gap = 'var(--space-2)'
  mounted.appendChild(actions)

  const [exiting, setExiting] = createSignal(false)

  const onClick = () => {
    // A toast that is leaving runs nothing: its button stays on screen while
    // it fades out, and one toast means one run.
    if (mounted.hasAttribute('data-exiting'))
      return
    // Dismissed first, so an action that throws still takes its toast away.
    // The click stays a user gesture for the action either way, which a
    // clipboard write needs.
    dismissToast(mounted)
    action.run()
  }

  const disposeRoot = render(() => (
    <Tooltip
      text={exiting()
        ? undefined
        : action.label}
      showWhen="clipped"
    >
      <button
        type="button"
        class="outline small"
        data-toast-action=""
        style={{ 'max-width': '100%', 'min-width': '0' }}
        on:click={onClick}
      >
        <span class={`toast-action-label ${clippedText}`}>{action.label}</span>
      </button>
    </Tooltip>
  ), actions)

  let disposed = false
  let observer: MutationObserver | undefined
  const dispose = () => {
    if (disposed)
      return
    disposed = true
    observer?.disconnect()
    toastActionLifecycles.delete(mounted)
    disposeRoot()
  }

  // Oat's auto-dismiss timer removes the toast without calling `dismissToast`,
  // and tests can clear the container directly. Watch both `data-exiting` and
  // parent disconnection so the tooltip suppresses on fade-out and the Solid
  // root never leaks after the toast leaves the DOM.
  observer = new MutationObserver(() => {
    if (!mounted.isConnected) {
      dispose()
      return
    }
    if (mounted.hasAttribute('data-exiting'))
      setExiting(true)
  })
  observer.observe(mounted, {
    attributes: true,
    attributeFilter: ['data-exiting'],
  })
  if (mounted.parentElement) {
    observer.observe(mounted.parentElement, { childList: true })
  }

  toastActionLifecycles.set(mounted, {
    onExit: () => setExiting(true),
    dispose,
  })
}

// A duration of 0 keeps the toast until the user dismisses it. Plain messages
// with no duration are deduplicated by their text. Returns a dismiss handle.
function renderToast(
  content: string | NotificationToastContent,
  type: ToastType,
  durationMs = 3000,
  action?: ToastAction,
  onDismiss?: () => void,
  signal?: AbortSignal,
): () => void {
  const noop = () => {}
  if (signal?.aborted)
    return noop
  const message = typeof content === 'string'
    ? content
    : content.title
  // `window.ot` is DECLARED non-optional (see ~/lib/oat.ts) because the design
  // system installs it during startup. It is genuinely absent before that runs,
  // and under test, so the annotation widens what the declaration promises.
  // Reaching a missing host must not throw: every caller here is already
  // reporting a failure, and a toast that raises a second one on top of it
  // would take down the handler that was explaining the first.
  const host: Window['ot'] | undefined = window.ot
  if (!host) {
    log.warn('no toast host is installed, so this message reached no screen', { message })
    return noop
  }

  const sticky = durationMs === 0 && typeof content === 'string'
  if (sticky) {
    // isConnected rather than mere presence: the map is a cache over the DOM,
    // never a second source of truth, so a toast removed by any other path
    // simply stops suppressing instead of muting the message for good.
    const live = liveSticky.get(message)
    if (live?.isConnected)
      return noop
    liveSticky.delete(message)
  }
  const variant = type === 'success'
    ? 'success'
    : 'danger'

  const toast = document.createElement('output')
  if (typeof content !== 'string' && content.id)
    toast.dataset.notificationId = content.id
  toast.setAttribute('data-variant', variant)
  toast.style.display = 'grid'
  toast.style.gridTemplateColumns = 'minmax(0, 1fr) auto'
  toast.style.alignItems = 'start'
  toast.style.columnGap = 'var(--space-3)'
  toast.style.rowGap = 'var(--space-2)'

  const msgEl = document.createElement('div')
  msgEl.className = 'toast-message'
  msgEl.style.minWidth = '0'
  fillToastMessage(msgEl, content)
  toast.appendChild(msgEl)

  const closeBtn = document.createElement('button')
  closeBtn.setAttribute('data-close', '')
  closeBtn.textContent = '\u00D7'
  toast.appendChild(closeBtn)

  // Oat's toastEl() mounts `el.cloneNode(true)`, never the node it was handed,
  // and cloneNode copies attributes but not property-assigned handlers. So a
  // handler wired here, before the call, is dropped from the copy the user
  // actually sees. Auto-dismissal hid that for as long as every toast expired
  // on its own; a sticky toast makes the button the only way out. _show()
  // returns the mounted clone, so bind to that.
  const mounted = host.toast.el(toast, {
    placement: 'bottom-right',
    duration: durationMs,
  })
  if (!mounted) {
    return noop
  }
  placeToasts()

  if (sticky) {
    liveSticky.set(message, mounted)
  }
  if (action) {
    mountToastAction(mounted, action)
  }

  mounted.querySelector('[data-close]')?.addEventListener('click', () => {
    // Ignore clicks on a toast that is already fading out (e.g. an evicted Undo
    // toast) so its dismissal callback cannot clear a newer slot.
    if (mounted.hasAttribute('data-exiting'))
      return
    // Released on the CLICK, not when the exit transition finishes: the user has
    // said they are done with this message, so a refusal arriving mid-fade is a
    // new one and must be shown.
    if (liveSticky.get(message) === mounted) {
      liveSticky.delete(message)
    }
    dismissToast(mounted)
    onDismiss?.()
  })

  const dismiss = () => {
    if (liveSticky.get(message) === mounted)
      liveSticky.delete(message)
    dismissToast(mounted)
  }
  if (signal) {
    signal.addEventListener('abort', dismiss, { once: true })
    const observer = new MutationObserver(() => {
      if (!mounted.isConnected || mounted.hasAttribute('data-exiting')) {
        signal.removeEventListener('abort', dismiss)
        observer.disconnect()
      }
    })
    observer.observe(mounted, {
      attributes: true,
      attributeFilter: ['data-exiting'],
    })
    if (mounted.parentElement)
      observer.observe(mounted.parentElement, { childList: true })
  }
  return dismiss
}

/**
 * Take a toast out the way oat's own dismiss timer would.
 *
 * oat's `_remove` is module-private, so this repeats it: mark the toast
 * exiting, let the transition play, then drop it and hide the shared container
 * once it holds nothing. A bare `remove()` also cleared the screen -- an empty
 * container is invisible either way, being zero-sized, transparent and
 * backdrop-less -- but it skipped the fade every other toast gets and left
 * a `popover="manual"` element in the top layer with zero children until some
 * later toast's timer happened to tidy up. A sticky toast has no timer of its
 * own, so the one toast a user MUST dismiss by hand was the only one that left
 * on a different path from all the others.
 */
function dismissToast(el: HTMLElement) {
  if (el.hasAttribute('data-exiting')) {
    return
  }
  el.setAttribute('data-exiting', '')
  toastActionLifecycles.get(el)?.onExit()

  const container = el.parentElement
  const cleanup = () => {
    el.remove()
    toastActionLifecycles.get(el)?.dispose()
    if (container && container.children.length === 0) {
      container.hidePopover()
    }
  }
  el.addEventListener('transitionend', cleanup, { once: true })

  // transitionend is a hint, not a promise -- a client with animations disabled
  // never fires it -- so the declared duration is also a deadline. Read from
  // the same custom property oat reads, in whichever unit it was written.
  const declared = getComputedStyle(el).getPropertyValue('--transition').trim()
  const value = Number.parseFloat(declared)
  setTimeout(cleanup, Number.isNaN(value)
    ? 0
    : declared.endsWith('ms')
      ? value
      : value * 1000)
}
