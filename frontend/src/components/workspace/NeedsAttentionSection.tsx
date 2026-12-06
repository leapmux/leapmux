import type { Component } from 'solid-js'
import type { AttentionItem, AttentionTier } from './attentionQueue'
import Check from 'lucide-solid/icons/check'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import * as css from './needsAttentionSection.css'

export const NEEDS_ATTENTION_SOFT_CAP = 6

export interface NeedsAttentionSectionProps {
  items: readonly AttentionItem[]
  onSelect: (item: AttentionItem) => void
  onDismiss: (item: AttentionItem) => void
}

function tierDotClass(tier: AttentionTier): string {
  switch (tier) {
    case 'action':
      return css.dotAction
    case 'error':
      return css.dotError
    case 'ready':
      return css.dotReady
  }
}

function tierReasonClass(tier: AttentionTier): string {
  switch (tier) {
    case 'action':
      return `${css.reason} ${css.reasonAction}`
    case 'error':
      return `${css.reason} ${css.reasonError}`
    case 'ready':
      return css.reason
  }
}

/**
 * Body of the built-in `Needs attention` sidebar section (`SECTION_TYPE_NEEDS_ATTENTION`).
 *
 * The section header, collapse toggle, count badge, and `Clear done` action are
 * rendered by `CollapsibleSidebar` via `buildSectionDef`. This component owns
 * only the prioritized row list and soft overflow cap (`Show N more`).
 */
export const NeedsAttentionSection: Component<NeedsAttentionSectionProps> = (props) => {
  const [expanded, setExpanded] = createSignal(false)

  const visibleItems = createMemo(() => {
    if (expanded() || props.items.length <= NEEDS_ATTENTION_SOFT_CAP)
      return props.items
    return props.items.slice(0, NEEDS_ATTENTION_SOFT_CAP)
  })

  const hiddenCount = () => Math.max(0, props.items.length - visibleItems().length)

  return (
    <div class={css.list} data-testid="needs-attention-list">
      <For each={visibleItems()}>
        {item => (
          <div
            role="button"
            tabIndex={0}
            class={css.row}
            data-testid="needs-attention-row"
            data-tier={item.tier}
            data-tab-id={item.tab.id}
            data-workspace-id={item.workspaceId}
            onClick={() => props.onSelect(item)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                props.onSelect(item)
              }
            }}
          >
            <span class={`${css.dot} ${tierDotClass(item.tier)}`} aria-hidden="true" />
            <div class={css.body}>
              <div class={css.titleRow}>
                <span class={css.title}>{tabDisplayLabel(item.tab)}</span>
                <span class={tierReasonClass(item.tier)} data-testid="needs-attention-reason">
                  {item.reasonLabel}
                </span>
              </div>
              <span class={css.subtitle} data-testid="needs-attention-subtitle">
                {item.subtitle}
              </span>
            </div>
            <Show when={item.dismissable}>
              <div class={css.dismissAction}>
                <IconButton
                  icon={Check}
                  iconSize="sm"
                  size="sm"
                  title="Dismiss"
                  data-testid="needs-attention-dismiss"
                  onClick={(e) => {
                    e.stopPropagation()
                    props.onDismiss(item)
                  }}
                />
              </div>
            </Show>
          </div>
        )}
      </For>

      <Show when={props.items.length > NEEDS_ATTENTION_SOFT_CAP}>
        <button
          type="button"
          class={css.showMoreButton}
          data-testid="needs-attention-show-more"
          onClick={() => setExpanded(prev => !prev)}
        >
          {expanded()
            ? 'Show less'
            : `Show ${hiddenCount()} more`}
        </button>
      </Show>
    </div>
  )
}
