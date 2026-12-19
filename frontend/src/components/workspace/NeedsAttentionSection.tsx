import type { LucideIcon } from 'lucide-solid'
import type { Component } from 'solid-js'
import type { AttentionItem, AttentionTier } from './attentionQueue'
import CircleCheck from 'lucide-solid/icons/circle-check'
import CircleExclamationPoint from 'lucide-solid/icons/circle-exclamation-point'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import X from 'lucide-solid/icons/x'
import { batch, createEffect, createMemo, createSignal, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { createTouchLongPressClickGuard } from '~/components/common/touchLongPressClickGuard'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import * as css from './needsAttentionSection.css'

export const NEEDS_ATTENTION_SOFT_CAP = 2

export interface NeedsAttentionSectionProps {
  items: readonly AttentionItem[]
  onSelect: (item: AttentionItem) => void
  onDismiss: (item: AttentionItem) => void
  onFocusAfterEmpty?: () => void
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

  const remaining = createMemo(() => props.items.slice(NEEDS_ATTENTION_SOFT_CAP))
  createEffect(() => {
    if (!remaining().length)
      setExpanded(false)
  })
  const visibleItems = createMemo(() => {
    if (expanded() || props.items.length <= NEEDS_ATTENTION_SOFT_CAP)
      return props.items
    return props.items.slice(0, NEEDS_ATTENTION_SOFT_CAP)
  })
  const { keys: visibleKeys, byKey: visibleByKey } = createKeyedRows<AttentionItem>(
    visibleItems,
    item => item.key,
  )

  let list: HTMLDivElement | undefined
  function dismiss(button: HTMLButtonElement, items: readonly AttentionItem[]) {
    const focused = button === document.activeElement
    const index = items.length === 1
      ? visibleKeys().indexOf(items[0]!.key)
      : 0
    batch(() => items.forEach(item => props.onDismiss(item)))
    if (!focused)
      return
    // The optimistic acknowledgment can remove the button and the entire queue.
    const focusAfterEmpty = props.onFocusAfterEmpty
    queueMicrotask(() => {
      if (button.isConnected || document.activeElement !== document.body)
        return
      const rows = list?.querySelectorAll<HTMLButtonElement>('[data-attention-open]')
      if (list?.isConnected && rows?.length)
        rows[Math.min(Math.max(index, 0), rows.length - 1)]?.focus()
      else
        focusAfterEmpty?.()
    })
  }

  return (
    <div ref={list} class={css.list} data-testid="needs-attention-list">
      <KeyedFor each={visibleKeys()} lookup={key => visibleByKey().get(key)}>
        {(item) => {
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
              data-testid="needs-attention-row"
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
            </div>
          )
        }}
      </KeyedFor>

      <Show when={remaining().length}>
        <div class={css.footer}>
          <button type="button" class={css.showMoreButton} data-testid="needs-attention-show-more" aria-expanded={expanded()} onClick={() => setExpanded(prev => !prev)}>
            {expanded()
              ? 'Show Less'
              : overflowLabel(remaining())}
          </button>
          <Show when={props.items.some(item => item.tier === 'ready') && (expanded() || remaining().every(item => item.tier === 'ready'))}>
            <button
              type="button"
              class={css.showMoreButton}
              data-testid="needs-attention-clear-done"
              onClick={e => dismiss(e.currentTarget, props.items.filter(item => item.tier === 'ready'))}
            >
              Clear Done
            </button>
          </Show>
        </div>
      </Show>
    </div>
  )
}
