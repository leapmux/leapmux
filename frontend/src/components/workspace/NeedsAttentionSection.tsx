import type { LucideIcon } from 'lucide-solid'
import type { Component } from 'solid-js'
import type { AttentionItem, AttentionQueueActions, AttentionTier } from './attentionQueue'
import type { AttentionRow } from './attentionRow'
import CircleCheck from 'lucide-solid/icons/circle-check'
import CircleExclamationPoint from 'lucide-solid/icons/circle-exclamation-point'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import X from 'lucide-solid/icons/x'
import Zap from 'lucide-solid/icons/zap'
import { batch, createEffect, createMemo, createSignal, on, onCleanup, onMount, Show } from 'solid-js'
import { Dynamic } from 'solid-js/web'
import { dismissEntry } from '~/components/automation/automationActions'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { shouldShowWorkerIcon } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { createTouchLongPressClickGuard } from '~/components/common/touchLongPressClickGuard'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { dismissMemoryNotice } from '~/components/memory/memoryNotices'
import { createSlidePanel } from '~/hooks/createSlidePanel'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { ignoreRepeatsUntilRelease } from '~/lib/heldKey'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { pluralize } from '~/lib/plural'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { observeScrollbarWidth } from '~/lib/scrollbarWidth'
import { createSettling } from '~/lib/settling'
import { requestInstanceId } from '~/stores/control.store'
import { memory } from '~/stores/memory.store'
import { AttentionActions } from './AttentionActions'
import { createAttentionListMotion } from './attentionListMotion'
import { AutomationAttentionActions } from './AutomationAttentionActions'
import { MemoryNoticeAttentionActions } from './MemoryNoticeAttentionActions'
import { MemoryQuestionActions } from './MemoryQuestionActions'
import * as css from './needsAttentionSection.css'

export const NEEDS_ATTENTION_SOFT_CAP = 4

export interface NeedsAttentionSectionProps {
  items: readonly AttentionItem[]
  onSelect: (item: AttentionItem) => void
  onDismiss: (item: AttentionItem) => void
  onFocusAfterEmpty?: () => void
  actions: AttentionQueueActions
  showJumpToTab?: boolean
}

const icons = { action: MessageCircleQuestionMark, question: MessageCircleQuestionMark, warning: TriangleExclamationPoint, news: Zap, error: CircleExclamationPoint, ready: CircleCheck } satisfies Record<AttentionTier, LucideIcon>

function overflowLabel(items: readonly AttentionItem[]) {
  const count = (tier: AttentionTier, name: string) => {
    const size = items.filter(item => item.tier === tier).length
    return size > 0
      ? [pluralize(size, name)]
      : []
  }
  return [`Show ${items.length} More`, ...count('action', 'request'), ...count('question', 'question'), ...count('warning', 'warning'), ...count('error', 'error')].join(' · ')
}

function rowAriaLabel(item: AttentionItem): string {
  if (item.kind === 'memory') {
    const entryTitle = item.question.entryTitle.trim()
    if (entryTitle)
      return `${item.title}: ${entryTitle} — ${item.reasonLabel} (${item.subtitle})`
  }
  return item.subtitle
    ? `${item.title} — ${item.reasonLabel} (${item.subtitle})`
    : `${item.title} — ${item.reasonLabel}`
}

/** What an entry asks now. The entry of an agent, and a question that the agent repeats, can ask something else later. */
function subjectOf(item: AttentionItem): string {
  if (item.kind === 'memory')
    return `${item.key}:${item.question.view.changeId}`
  if (item.kind === 'memory-notice')
    return `${item.key}:${item.notice.view.changeId}:${item.notice.earlierVersions}`
  if (item.kind === 'automation')
    return `${item.key}:${item.entry}:${item.known.automation.revision}`
  return item.request
    ? requestInstanceId(item.request)
    : item.key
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

  /** Which subject stands where. An agent shows its next request in the same row. */
  const shownSubjects = createMemo(() => layout().visible.map(subjectOf).join('\n'))
  /** How often an entry changed its text or a button in its place. */
  const [changes, setChanges] = createSignal(0)
  // A click can otherwise answer, snooze, or dismiss the entry that took the place of the first one.
  const settling = createSettling(() => [shownSubjects(), changes()])

  /** The pressed button of each entry whose answer or snooze is on its way. */
  const [pressed, setPressed] = createSignal<ReadonlyMap<string, string>>(new Map())

  function rowOf(key: string): AttentionRow {
    return {
      pressed: () => pressed().get(key),
      settling,
      run: (button, id, action) => settling() || pressed().has(key)
        ? undefined
        : send(button, key, id, action),
      review: (button, open) => {
        if (settling() || pressed().has(key))
          return
        const index = visibleKeys().indexOf(key)
        void open().then(() => restoreFocus(button, index))
      },
      settle: () => setChanges(count => count + 1),
    }
  }

  /** Send something for an entry, and keep the keyboard focus in the queue when the entry leaves. */
  async function send<T>(button: HTMLButtonElement, key: string, id: string, action: () => Promise<T>): Promise<T> {
    const row = button.closest('[data-attention-key]') ?? list?.querySelector(`[data-attention-key="${CSS.escape(key)}"]`)
    const focused = button === document.activeElement || row?.contains(document.activeElement) === true
    const index = visibleKeys().indexOf(key)
    setPressed(current => new Map(current).set(key, id))
    try {
      return await action()
    }
    finally {
      setPressed(current => new Map([...current].filter(([other]) => other !== key)))
      if (focused)
        restoreFocus(button, index)
    }
  }

  function dismiss(button: HTMLButtonElement, items: readonly AttentionItem[]) {
    if (settling())
      return
    const [item] = items
    if (item?.kind === 'automation') {
      // Its machine ends the entry, and it refuses when the Automation changed meanwhile. The entry of a run stands for the
      // older runs also.
      void rowOf(item.key).run(button, 'dismiss', () => dismissEntry(item.known, item.entry.replace(/^run\//, 'runs/')))
      return
    }
    if (item?.kind === 'memory-notice') {
      void rowOf(item.key).run(button, 'dismiss', async () => {
        const store = memory()
        if (store)
          await dismissMemoryNotice(store, item.notice.view)
      })
      return
    }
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
          const row = rowOf(key)
          const tabItem = createMemo(() => {
            const shown = item()
            return shown.kind === 'tab'
              ? shown
              : undefined
          })
          const showJump = () => props.showJumpToTab && !!tabItem()
          const jumpToTab = (standalone: boolean) => (
            <Show when={showJump()}>
              <button
                type="button"
                class={`outline ${css.action} ${standalone ? css.jumpToTab : ''}`}
                data-attention-open=""
                aria-description={rowAriaLabel(item())}
                onClick={() => props.onSelect(item())}
              >
                Jump to Tab
              </button>
            </Show>
          )
          const memoryItem = createMemo(() => {
            const shown = item()
            return shown.kind === 'memory'
              ? shown
              : undefined
          })
          const memoryNoticeItem = createMemo(() => {
            const shown = item()
            return shown.kind === 'memory-notice'
              ? shown
              : undefined
          })
          const automationItem = createMemo(() => {
            const shown = item()
            return shown.kind === 'automation'
              ? shown
              : undefined
          })
          const workerId = () => tabItem()?.tab.workerId ?? automationItem()?.known.workerId
          const [place, setPlace] = createSignal<HTMLElement>()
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
              data-tab-id={tabItem()?.tab.id}
              data-workspace-id={tabItem()?.workspaceId}
            >
              <Tooltip text={time()
                ? `${rowAriaLabel(item())} · ${time()}`
                : rowAriaLabel(item())}
              >
                <Dynamic
                  component={showJump() ? 'div' : 'button'}
                  type={showJump() ? undefined : 'button'}
                  class={showJump() ? css.rowDetails : css.open}
                  data-attention-open={showJump() ? undefined : ''}
                  aria-label={showJump() ? undefined : rowAriaLabel(item())}
                  aria-description={showJump() ? undefined : time()}
                  onPointerDown={touchGuard.onPointerDown}
                  onPointerUp={touchGuard.onPointerUp}
                  onPointerCancel={touchGuard.onPointerCancel}
                  onContextMenu={touchGuard.onContextMenu}
                  onClick={() => {
                    if (!showJump() && !touchGuard.shouldIgnoreClick())
                      props.onSelect(item())
                  }}
                >
                  <span class={css.symbol} aria-hidden="true"><Icon icon={icons[item().tier]} size="sm" /></span>
                  <span class={css.title}>
                    <Show when={shouldShowWorkerIcon(workerId())}>
                      <WorkerIcon workerId={workerId()!} size="xs" />
                    </Show>
                    <span class={css.label}>{item().title}</span>
                    <Show when={item().timestamp > 0}>
                      <RelativeTime timestamp={item().timestamp} class={css.age} />
                    </Show>
                  </span>
                  <span class={css.subtitle} data-testid="needs-attention-subtitle">
                    <Show
                      when={memoryItem()}
                      fallback={(
                        <>
                          <span ref={setPlace} class={`${css.reason} ${css.holds}`} data-testid="needs-attention-reason">{item().reasonLabel}</span>
                          <Show when={item().subtitle}>
                            <span class={css.yields}>
                              <span>·</span>
                              <span class={css.label}>{item().subtitle}</span>
                            </span>
                          </Show>
                        </>
                      )}
                    >
                      {/* The level says for whom the answer holds, so the name of the agent gets shorter first. */}
                      <span class={css.yields}>
                        <span class={css.reason} data-testid="needs-attention-reason">{item().reasonLabel}</span>
                        <span>·</span>
                      </span>
                      <span ref={setPlace} class={`${css.label} ${css.holds}`} data-testid="needs-attention-place">{item().subtitle}</span>
                    </Show>
                  </span>
                </Dynamic>
              </Tooltip>
              <Show when={item().dismissable}>
                <div class={css.dismissAction}>
                  <IconButton
                    icon={X}
                    iconSize="sm"
                    size="md"
                    title="Dismiss"
                    data-testid="needs-attention-dismiss"
                    aria-disabled={settling() || undefined}
                    onClick={e => dismiss(e.currentTarget, [
                      item(),
                    ])}
                  />
                </div>
              </Show>
              <Show when={tabItem()}>
                {shown => (
                  <Show when={shown().request} fallback={jumpToTab(true)}>
                    {request => <AttentionActions item={shown()} request={request()} row={row} actions={props.actions} place={place()} jumpToTab={jumpToTab(false)} />}
                  </Show>
                )}
              </Show>
              <Show when={memoryItem()}>
                {shown => <MemoryQuestionActions item={shown()} row={row} actions={props.actions} />}
              </Show>
              <Show when={memoryNoticeItem()}>
                {shown => <MemoryNoticeAttentionActions item={shown()} row={row} actions={props.actions} />}
              </Show>
              <Show when={automationItem()}>
                {shown => <AutomationAttentionActions item={shown()} row={row} actions={props.actions} />}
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
                aria-disabled={settling() || undefined}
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
