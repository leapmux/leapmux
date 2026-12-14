import type { Component } from 'solid-js'
import type { AttentionItem, AttentionTier } from './attentionQueue'
import Check from 'lucide-solid/icons/check'
import { createMemo, createSignal, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { motion } from '~/styles/tokens'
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

function rowAriaLabel(item: AttentionItem): string {
  return `${tabDisplayLabel(item.tab)} — ${item.reasonLabel} (${item.subtitle})`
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
  const { keys: visibleKeys, byKey: visibleByKey } = createKeyedRows<AttentionItem>(
    visibleItems,
    item => item.key,
  )

  const hiddenCount = () => Math.max(0, props.items.length - visibleItems().length)

  return (
    <div class={css.list} data-testid="needs-attention-list">
      <KeyedFor each={visibleKeys()} lookup={key => visibleByKey().get(key)}>
        {(item) => {
          let touchPress: { id: number, startedAt: number } | undefined
          let swallowNextClick = false
          return (
            <Tooltip text={rowAriaLabel(item())}>
              <div
                role="button"
                tabIndex={0}
                class={css.row}
                aria-label={rowAriaLabel(item())}
                data-testid="needs-attention-row"
                data-tier={item().tier}
                data-tab-id={item().tab.id}
                data-workspace-id={item().workspaceId}
                onPointerDown={(e) => {
                  swallowNextClick = false
                  touchPress = e.pointerType === 'touch' && e.isPrimary && e.button === 0
                    ? {
                        id: e.pointerId,
                        startedAt: Date.now(),
                      }
                    : undefined
                }}
                onPointerUp={(e) => {
                  if (!touchPress || e.pointerId !== touchPress.id)
                    return
                  if (Date.now() - touchPress.startedAt >= motion.longPress)
                    swallowNextClick = true
                  touchPress = undefined
                }}
                onPointerCancel={(e) => {
                  if (!touchPress || e.pointerId !== touchPress.id)
                    return
                  touchPress = undefined
                  swallowNextClick = false
                }}
                onContextMenu={() => {
                  if (touchPress !== undefined)
                    swallowNextClick = true
                }}
                onClick={() => {
                  if (swallowNextClick) {
                    swallowNextClick = false
                    return
                  }
                  props.onSelect(item())
                }}
                onKeyDown={(e) => {
                  if (e.target !== e.currentTarget)
                    return
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    props.onSelect(item())
                  }
                }}
              >
                <span class={`${css.dot} ${tierDotClass(item().tier)}`} aria-hidden="true" />
                <span class={css.title}>{tabDisplayLabel(item().tab)}</span>
                <span class={css.subtitle} data-testid="needs-attention-subtitle">
                  {item().subtitle}
                </span>
                <Show when={item().dismissable}>
                  <div class={css.dismissAction}>
                    <IconButton
                      icon={Check}
                      iconSize="sm"
                      size="sm"
                      title="Dismiss"
                      data-testid="needs-attention-dismiss"
                      onClick={(e) => {
                        e.stopPropagation()
                        props.onDismiss(item())
                      }}
                    />
                  </div>
                </Show>
              </div>
            </Tooltip>
          )
        }}
      </KeyedFor>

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
