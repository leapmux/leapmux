import type { Component } from 'solid-js'
import type { ToolProgressEntry, ToolProgressRetry } from '~/stores/chatToolProgress'
import { createEffect, createMemo, onCleanup, Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { createSharedTicker } from '~/lib/createSharedTicker'
import { formatDuration, formatSecondsParts } from '../rendererUtils'
import * as styles from './ToolRunningBadge.css'

/** Cadence of the shared running-tool elapsed timer, in milliseconds. */
export const TOOL_ELAPSED_TICK_MS = 5_000

/**
 * Minimum elapsed seconds before the badge renders an elapsed duration.
 * Matching the 5-second cadence keeps short tool calls quiet and avoids DOM
 * churn on fast file reads or searches.
 */
export const TOOL_ELAPSED_MIN_SECONDS = 5

const elapsedTick = createSharedTicker(TOOL_ELAPSED_TICK_MS)

/**
 * The agent's error-category token as words. The token is snake_case on the wire
 * (`server_error`, `connection_error`), and this sentence reaches a user, so the
 * underscores go.
 *
 * The mapping stays generic on purpose. Each provider owns its own set of
 * category tokens, so a table of one provider's tokens does not belong in this
 * shared widget.
 */
function retryReasonText(errorCategory: string): string {
  return errorCategory.replaceAll('_', ' ').trim() || 'an API error'
}

/**
 * The reason a subagent retries, for the badge's tooltip. Exported so the
 * composition rules are testable directly: the tooltip's text only reaches the
 * DOM on hover, so an assertion through a render would test the Tooltip rather
 * than this.
 *
 * The status and the delay appear only when the agent reported them --
 * `error_status` is null for a failure that carried no HTTP status, and a zero
 * delay means the agent gave none.
 */
export function retryDetailText(retry: ToolProgressRetry): string {
  const parts = [`Retrying after ${retryReasonText(retry.errorCategory)}`]
  if (retry.errorStatus !== null)
    parts.push(`HTTP ${retry.errorStatus}`)
  if (retry.retryDelayMs > 0)
    parts.push(`next attempt in ${formatDuration(retry.retryDelayMs)}`)
  return `${parts.join(' · ')}.`
}

/** The badge text for one live state, with the reason its tooltip states. */
interface BadgeText {
  label: string
  detail: string
}

/**
 * What the badge displays, as plain values COPIED out of the progress entry.
 * The two strings of one state travel together in one object, so neither can go
 * absent while the other is set. The permission check wins over the retry and
 * the elapsed time, because it says what holds the call right now.
 */
interface BadgeView {
  elapsedText?: string
  retry?: BadgeText
  permissionCheck?: BadgeText
}

function sameBadgeText(a: BadgeText | undefined, b: BadgeText | undefined): boolean {
  return a === b || (a !== undefined && b !== undefined && a.label === b.label && a.detail === b.detail)
}

function sameBadgeView(a: BadgeView | undefined, b: BadgeView | undefined): boolean {
  return a === b || (
    a !== undefined
    && b !== undefined
    && a.elapsedText === b.elapsedText
    && sameBadgeText(a.retry, b.retry)
    && sameBadgeText(a.permissionCheck, b.permissionCheck)
  )
}

/**
 * Render one progress entry into the strings the badge shows, or undefined when
 * it shows nothing.
 *
 * The COPY is what makes the selection freeze below work at all. The store hands
 * back a live proxy, and a merge into an entry does not change that proxy's
 * identity -- so a hold on the entry itself keeps a reference that reports the
 * newest value, and the freeze does nothing. The reads here are also what
 * subscribe the memo to those fields.
 */
function badgeView(entry: ToolProgressEntry | undefined, nowMs: number): BadgeView | undefined {
  if (!entry)
    return undefined
  const view: BadgeView = {}
  const startedAtMs = entry.startedAtMs
  if (startedAtMs !== undefined) {
    // Round to whole seconds so minor setInterval jitter (e.g. 4998ms on a 5s
    // tick) crosses the 5-second threshold on the first beat instead of waiting
    // an extra 5 seconds.
    const seconds = Math.round(Math.max(0, nowMs - startedAtMs) / 1000)
    if (seconds >= TOOL_ELAPSED_MIN_SECONDS)
      view.elapsedText = formatSecondsParts(seconds)
  }
  const retry = entry.retry
  if (retry) {
    view.retry = {
      label: `Retrying ${retry.attempt}/${retry.maxRetries}`,
      detail: retryDetailText(retry),
    }
  }
  if (entry.permissionCheck === true) {
    view.permissionCheck = {
      label: 'Checking permission…',
      detail: 'An automatic reviewer checks this call before it runs.',
    }
  }
  return view.elapsedText === undefined && view.retry === undefined && view.permissionCheck === undefined
    ? undefined
    : view
}

export interface ToolRunningBadgeProps {
  /**
   * This row's live tool progress, as a THUNK. The badge calls it; nothing above
   * it does. That is the whole point of the component: the value changes while
   * the card is on screen, and a reader higher in the tree re-renders the card,
   * which drops any text selection the user holds across it.
   */
  toolProgress?: () => ToolProgressEntry | undefined
  /**
   * True while a document selection is live inside the chat content. The badge
   * then freezes on its last value, because a replacement of this text node
   * collapses a selection that spans it.
   */
  textSelectionActive?: () => boolean
  /**
   * True inside a hidden premeasure pass. The badge still renders its current
   * static value so wrapping-title height measurement matches the real row, but
   * skips subscribing to the shared 5-second ticker.
   */
  premeasureMode?: boolean
}

/**
 * The "still running" badge on a tool card's header: total wall-clock elapsed
 * time since the tool span opened (anchored from the Worker's `elapsed_ms` and
 * advanced on one shared 5-second ticker), the retry state of a Task subagent
 * that backs off, or the notice that an automatic reviewer holds the call
 * before it runs.
 *
 * The ticker runs only while at least one non-premeasure running tool is
 * mounted; while the user holds a text selection, the badge freezes its
 * displayed view.
 */
export const ToolRunningBadge: Component<ToolRunningBadgeProps> = (props) => {
  const isTiming = createMemo(() => !props.premeasureMode && props.toolProgress?.()?.startedAtMs !== undefined)
  createEffect(() => {
    if (isTiming())
      onCleanup(elapsedTick.acquire())
  })

  // Read the live value FIRST, so this memo subscribes to every field badgeView
  // touches: it then re-runs when one of them changes, on each 5-second tick
  // while timing a live tool, and again when the selection ends -- at which
  // point it returns the snapshot it held back.
  // Returning `prev` while a selection is live is what makes the badge safe to
  // update under the user's cursor, and `prev` is a detached snapshot rather
  // than the store's own entry, so it cannot change while the memo holds it.
  //
  // The freeze needs a `prev` to hold. On the FIRST run there is none, and a
  // chat-wide selection is often already live when the virtualizer mounts a row
  // -- the user selects text, then scrolls. Without the `prev !== undefined`
  // guard the badge returns undefined and renders nothing for the whole life of
  // that selection, instead of freezing on a value. The seeded first paint is
  // safe for the reason the freeze exists: it INSERTS a node rather than
  // replacing one, so it disturbs no selection.
  const shown = createMemo<BadgeView | undefined>((prev) => {
    const entry = props.toolProgress?.()
    if (!props.premeasureMode && entry?.startedAtMs !== undefined)
      elapsedTick.tick()
    const live = badgeView(entry, Date.now())
    return props.textSelectionActive?.() && prev !== undefined
      ? prev
      : live
  }, undefined, { equals: sameBadgeView })

  // ONE span, and one Tooltip that is always mounted. The retry state changes
  // the span's variant and its text, never its identity -- a second <Show> branch
  // would build a fresh span and a fresh text node when a retry starts or
  // resolves, which is exactly the node replacement that collapses a selection
  // across the badge. An empty `text` disables the Tooltip (see TooltipProps),
  // and ClippedText, RelativeTime and IconButton all mount one unconditionally
  // for the same reason.
  return (
    <Show when={shown()}>
      {view => (
        <Tooltip text={view().permissionCheck?.detail ?? view().retry?.detail ?? ''}>
          <span
            class={`badge compact ${styles.root}`}
            data-variant={view().retry && !view().permissionCheck
              ? 'warning'
              : 'secondary'}
            data-testid="tool-running-badge"
          >
            {view().permissionCheck?.label ?? view().retry?.label ?? view().elapsedText}
          </span>
        </Tooltip>
      )}
    </Show>
  )
}
