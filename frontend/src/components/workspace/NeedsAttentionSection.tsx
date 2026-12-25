import type { LucideIcon } from 'lucide-solid'
import type { Component } from 'solid-js'
import type { AttentionItem, AttentionTier } from './attentionQueue'
import type { PermissionPresetChoice } from '~/components/chat/controls/permissionPresets'
import type { PermissionOption } from '~/components/chat/model/controlPrompt'
import type { PermissionPresetController } from '~/components/chat/providerSettings'
import type { ControlRequest } from '~/stores/control.store'
import CircleCheck from 'lucide-solid/icons/circle-check'
import CircleExclamationPoint from 'lucide-solid/icons/circle-exclamation-point'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import X from 'lucide-solid/icons/x'
import { batch, createEffect, createMemo, createSignal, on, onCleanup, onMount, Show } from 'solid-js'
import { controlResponseErrorMessage, invokeControlAction } from '~/components/chat/controls/controlResponseError'
import { respondThenApplyPermissionPreset } from '~/components/chat/controls/permissionPresets'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { createTouchLongPressClickGuard } from '~/components/common/touchLongPressClickGuard'
import { createSlidePanel } from '~/hooks/createSlidePanel'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { ignoreRepeatsUntilRelease } from '~/lib/heldKey'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { observeScrollbarWidth } from '~/lib/scrollbarWidth'
import { requestInstanceId } from '~/stores/control.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { AttentionActions } from './AttentionActions'
import { createAttentionListMotion } from './attentionListMotion'
import * as css from './needsAttentionSection.css'

export const NEEDS_ATTENTION_SOFT_CAP = 4

/**
 * How long the answers wait after the entries moved. The second click of a double click, or a click
 * that was on its way, would otherwise answer the entry that took the place of the first one.
 */
export const ANSWER_SETTLE_MS = 500

/** What the entries of requests can do without a look at the chat. */
export interface AttentionQueueActions {
  /** The permission presets that an approval of the request can select. */
  permissionPresets: (request: ControlRequest) => PermissionPresetController | undefined
  /** Send one option of a permission prompt. It rejects when the Worker does not take the answer. */
  answer: (request: ControlRequest, option: PermissionOption) => Promise<unknown>
  /** Hide an entry until a time, or until its tab needs attention for something new. */
  snooze: (item: AttentionItem, until: Date) => Promise<unknown>
}

export interface NeedsAttentionSectionProps {
  items: readonly AttentionItem[]
  onSelect: (item: AttentionItem) => void
  onDismiss: (item: AttentionItem) => void
  onFocusAfterEmpty?: () => void
  actions: AttentionQueueActions
}

const icons = { action: MessageCircleQuestionMark, error: CircleExclamationPoint, ready: CircleCheck } satisfies Record<AttentionTier, LucideIcon>

function overflowLabel(items: readonly AttentionItem[]) {
  const labels = [`Show ${items.length} More`]
  const requests = items.filter(item => item.tier === 'action').length
  const errors = items.filter(item => item.tier === 'error').length
  if (requests) {
    labels.push(requests === 1
      ? '1 request'
      : `${requests} requests`)
  }
  if (errors) {
    labels.push(errors === 1
      ? '1 error'
      : `${errors} errors`)
  }
  return labels.join(' · ')
}

function rowAriaLabel(item: AttentionItem): string {
  return `${tabDisplayLabel(item.tab)} — ${item.reasonLabel} (${item.subtitle})`
}

export const NeedsAttentionSection: Component<NeedsAttentionSectionProps> = (props) => {
  const [expanded, setExpanded] = createSignal(false)

  createEffect(() => {
    if (props.items.length <= NEEDS_ATTENTION_SOFT_CAP)
      setExpanded(false)
  })
  let list: HTMLDivElement | undefined
  const layout = createMemo(() => {
    const items = props.items
    const overflow = items.slice(NEEDS_ATTENTION_SOFT_CAP)
    const full = expanded() && overflow.length > 0
    return {
      items,
      visible: full
        ? items
        : items.slice(0, NEEDS_ATTENTION_SOFT_CAP),
      footer: overflow.length
        ? {
            expanded: full,
            label: full
              ? 'Show Less'
              : overflowLabel(overflow),
            clearDone: items.some(item => item.tier === 'ready') && (full || overflow.every(item => item.tier === 'ready')),
          }
        : undefined,
    }
  })
  const motion = createAttentionListMotion(layout, () => list)
  const { keys: visibleKeys, byKey: visibleByKey } = createKeyedRows(motion.rows, item => item.key)

  /** Which request stands where. An agent shows its next request in the same row. */
  const shownRequests = createMemo(() => layout().visible.map(item => item.request
    ? requestInstanceId(item.request)
    : item.key).join('\n'))
  const [settling, setSettling] = createSignal(false)
  createEffect(on(shownRequests, () => {
    setSettling(true)
    const timer = setTimeout(() => setSettling(false), ANSWER_SETTLE_MS)
    onCleanup(() => clearTimeout(timer))
  }))

  /** The entries whose answer or snooze is on its way. */
  const [busy, setBusy] = createSignal<ReadonlySet<string>>(new Set())

  /** Send something for an entry, and keep the keyboard focus in the queue when the entry leaves. */
  async function send(button: HTMLButtonElement, item: AttentionItem, action: () => Promise<void>) {
    const row = button.closest('[data-attention-key]') ?? list?.querySelector(`[data-attention-key="${CSS.escape(item.key)}"]`)
    const focused = button === document.activeElement || row?.contains(document.activeElement) === true
    const index = visibleKeys().indexOf(item.key)
    setBusy(current => new Set([...current, item.key]))
    try {
      await action()
    }
    finally {
      setBusy(current => new Set([...current].filter(key => key !== item.key)))
      if (focused)
        restoreFocus(button, index)
    }
  }

  function answer(button: HTMLButtonElement, item: AttentionItem, request: ControlRequest, option: PermissionOption, preset: PermissionPresetChoice) {
    if (busy().has(item.key))
      return
    const { actions } = props
    const presets = actions.permissionPresets(request)
    const delivery = send(button, item, async () => {
      try {
        await actions.answer(request, option)
      }
      catch (error) {
        throw new Error(controlResponseErrorMessage(error), { cause: error })
      }
    })
    // The entry is free again when the agent has the answer. The preset can take a restart of the
    // agent, and the next prompt must not wait for it.
    invokeControlAction(() => respondThenApplyPermissionPreset(delivery, presets, preset))
  }

  function snooze(button: HTMLButtonElement, item: AttentionItem, until: Date) {
    if (busy().has(item.key))
      return
    const { actions } = props
    void send(button, item, async () => {
      await actions.snooze(item, until)
    }).catch((error: unknown) => showWarnToast('Cannot snooze the entry', error))
  }

  function dismiss(button: HTMLButtonElement, items: readonly AttentionItem[]) {
    const focused = button === document.activeElement
    const index = items.length === 1
      ? visibleKeys().indexOf(items[0]!.key)
      : -1
    batch(() => items.forEach(item => props.onDismiss(item)))
    // The optimistic acknowledgment can remove the button and the entire queue.
    if (focused)
      restoreFocus(button, index)
  }

  /** Focus the entry that takes the place `index`, when the entry of `button` left the queue. */
  function restoreFocus(button: HTMLButtonElement, index: number) {
    const focusAfterEmpty = props.onFocusAfterEmpty
    queueMicrotask(() => {
      const active = document.activeElement
      if (active !== document.body && active !== button && !active?.closest('[data-attention-key][inert]'))
        return
      if (list?.closest('[inert]')) {
        focusAfterEmpty?.()
        return
      }
      if (button.isConnected && !button.closest('[inert]'))
        return
      const rows = list?.querySelectorAll<HTMLButtonElement>(':scope > :not([inert]) [data-attention-open]')
      if (list?.isConnected && rows?.length) {
        // The replacement is moving into the dismissed row's visible slot.
        // Scrolling to its starting position would shift the entire list.
        rows[Math.min(Math.max(index, 0), rows.length - 1)]?.focus({ preventScroll: index >= 0 })
      }
      else {
        focusAfterEmpty?.()
      }
    })
  }

  return (
    <div
      ref={list}
      class={css.list}
      data-testid="needs-attention-list"
      // A held key repeats its click. After the first one, the focus moves to the next entry, whose tab
      // would open, and the composer there would answer the prompt with the next repeat.
      onKeyDown={(event) => {
        if (event.key === 'Enter' && !event.repeat)
          ignoreRepeatsUntilRelease(event)
      }}
    >
      <KeyedFor each={visibleKeys()} lookup={key => visibleByKey().get(key)}>
        {(item, key) => {
          const exiting = () => motion.exiting(key)
          const touchGuard = createTouchLongPressClickGuard()
          const time = createMemo(() => {
            const timestamp = item().timestamp
            const date = new Date(timestamp)
            return timestamp > 0 && Number.isFinite(date.getTime())
              ? formatLocalDateTime(date)
              : undefined
          })
          return (
            <div
              class={css.row}
              data-testid={exiting()
                ? 'needs-attention-exit'
                : 'needs-attention-row'}
              data-attention-key={key}
              inert={exiting()}
              aria-hidden={exiting() || undefined}
              data-tier={item().tier}
              data-tab-id={item().tab.id}
              data-workspace-id={item().workspaceId}
            >
              <Tooltip text={time()
                ? `${rowAriaLabel(item())} · ${time()}`
                : rowAriaLabel(item())}
              >
                <button
                  type="button"
                  class={css.open}
                  data-attention-open=""
                  aria-label={rowAriaLabel(item())}
                  aria-description={time()}
                  onPointerDown={touchGuard.onPointerDown}
                  onPointerUp={touchGuard.onPointerUp}
                  onPointerCancel={touchGuard.onPointerCancel}
                  onContextMenu={touchGuard.onContextMenu}
                  onClick={() => {
                    if (!touchGuard.shouldIgnoreClick())
                      props.onSelect(item())
                  }}
                >
                  <span class={css.symbol} aria-hidden="true"><Icon icon={icons[item().tier]} size="sm" /></span>
                  <span class={css.title}>
                    <span class={css.label}>{tabDisplayLabel(item().tab)}</span>
                    <Show when={item().timestamp > 0}>
                      <RelativeTime timestamp={item().timestamp} class={css.age} />
                    </Show>
                  </span>
                  <span class={css.subtitle} data-testid="needs-attention-subtitle">
                    <span class={css.reason} data-testid="needs-attention-reason">{item().reasonLabel}</span>
                    <span>·</span>
                    <span class={css.label}>{item().subtitle}</span>
                  </span>
                </button>
              </Tooltip>
              <Show when={item().dismissable}>
                <div class={css.dismissAction}>
                  <IconButton
                    icon={X}
                    iconSize="sm"
                    size="md"
                    title="Dismiss"
                    data-testid="needs-attention-dismiss"
                    onClick={e => dismiss(e.currentTarget, [
                      item(),
                    ])}
                  />
                </div>
              </Show>
              <Show when={item().request}>
                {request => (
                  <AttentionActions
                    request={request()}
                    presets={props.actions.permissionPresets(request())}
                    busy={busy().has(key)}
                    settling={settling()}
                    canSnooze={(item().tab.attentionSeq ?? 0n) > 0n}
                    onAnswer={(button, option, preset) => answer(button, item(), request(), option, preset)}
                    onSnooze={(button, until) => snooze(button, item(), until)}
                  />
                )}
              </Show>
            </div>
          )
        }}
      </KeyedFor>

      <Show when={motion.footer()}>
        {footer => (
          <div class={css.footer} data-testid="needs-attention-footer" inert={motion.footerExiting()} aria-hidden={motion.footerExiting() || undefined}>
            <button
              type="button"
              class={css.showMoreButton}
              data-testid={motion.footerExiting()
                ? undefined
                : 'needs-attention-show-more'}
              aria-expanded={footer().expanded}
              onClick={() => setExpanded(prev => !prev)}
            >
              {footer().label}
            </button>
            <Show when={footer().clearDone}>
              <button
                type="button"
                class={css.showMoreButton}
                data-testid={motion.footerExiting()
                  ? undefined
                  : 'needs-attention-clear-done'}
                onClick={e => dismiss(e.currentTarget, props.items.filter(item => item.tier === 'ready'))}
              >
                Clear Done
              </button>
            </Show>
          </div>
        )}
      </Show>
    </div>
  )
}

/** Keep the workspace scrollport below the moving separator throughout the slide. */
export const NeedsAttentionPanel: Component<NeedsAttentionSectionProps> = (props) => {
  const open = () => props.items.length > 0
  const slide = createSlidePanel({ open })
  // The last acknowledgment empties the source immediately. Keep the old
  // rows inert until the exit finishes, then release them and their timers.
  const displayed = createMemo<readonly AttentionItem[]>((previous) => {
    if (open())
      return props.items
    return slide.present()
      ? previous
      : []
  }, [])
  const [height, setHeight] = createSignal(0)
  let viewport!: HTMLDivElement
  let content!: HTMLDivElement
  onMount(() => {
    onCleanup(observeScrollbarWidth(viewport))
    // Measure the natural height, independently of the animated viewport.
    const measure = () => setHeight(content.offsetHeight)
    const observer = createRafResizeObserver(measure)
    observer?.observe(content)
    // Wait for the keyed rows to settle, then start the height transition
    // before paint. The resize observer alone runs one frame too late.
    const count = createMemo(() => props.items.length)
    createEffect(on(count, () => queueMicrotask(measure)))
    onCleanup(() => observer?.disconnect())
  })
  return (
    <div
      class={css.panel}
      data-testid="needs-attention-panel"
      style={{
        height: slide.isOpen()
          ? `min(50%, ${height()}px)`
          : '0px',
      }}
    >
      <div
        ref={(el) => {
          viewport = el
          slide.panelRef(el)
        }}
        class={css.viewport}
        data-open={slide.isOpen()}
        onTransitionEnd={slide.onTransitionEnd}
      >
        <div ref={content}>
          <Show when={slide.present()}>
            <NeedsAttentionSection {...props} items={displayed()} />
          </Show>
        </div>
      </div>
    </div>
  )
}
