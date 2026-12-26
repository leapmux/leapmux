import type { JSXElement } from 'solid-js'
import type { AutoReviewOutcome } from './model/notification'
import type { NotificationBlock } from './notificationEntries'
import type { RowRenderContext } from './renderContext'
import ArrowDownToLine from 'lucide-solid/icons/arrow-down-to-line'
import Ban from 'lucide-solid/icons/ban'
import Bot from 'lucide-solid/icons/bot'
import Clock from 'lucide-solid/icons/clock'
import LoaderCircle from 'lucide-solid/icons/loader-circle'
import Shield from 'lucide-solid/icons/shield'
import ShieldCheck from 'lucide-solid/icons/shield-check'
import ShieldQuestionMark from 'lucide-solid/icons/shield-question-mark'
import ShieldX from 'lucide-solid/icons/shield-x'
import Terminal from 'lucide-solid/icons/terminal'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createEffect, createSignal, onCleanup, Show } from 'solid-js'
import { compactControl } from '~/components/common/CompactControl.css'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { spinner } from '~/styles/animations.css'
import { commandInputNeedsExpansion } from './chatHeightShared'
import { MarkdownText } from './MarkdownText'
import { MarkdownTocHost } from './markdownToc/MarkdownTocHost'
import { getToolResultExpanded } from './messageRenderers'
import { autoReview, autoReviewActions, autoReviewHeader, autoReviewHeaderDenied, commandNotification, commandNotificationHeader, commandNotificationIcon, controlResponseMessage, resultDivider, subagentReport, subagentReportHeader } from './messageStyles.css'
import { commandExit, commandIsError } from './model/commandResult'
import { AUTO_REVIEW_APPROVE_LABEL, AUTO_REVIEW_APPROVE_TOOLTIP, AUTO_REVIEW_APPROVED_LABEL } from './notificationEntries'
import { withBlockKeyScope } from './renderContext'
import { commandOutputIsCollapsible, CommandResultBody } from './results/commandResult'
import { CommandInputSummary } from './results/multiLineCommandBody'
import { ToolMetadata } from './results/ToolMetadata'

// The markup half of the notification pipeline. Every decision about WHAT a row says
// lives in `notificationEntries.ts`; this file decides only how the blocks look.

/**
 * A labelled full-width rule: a leading glyph followed by the label, drawn with the
 * same `resultDivider` style as a turn-end divider. Every `divider` block flows
 * through here, so a boundary looks the same on its own, consolidated, and across
 * providers.
 *
 * A loading divider uses a spinner. A completed divider uses the compaction arrow.
 */
function NotificationDivider(props: { text: string, loading?: boolean }): JSXElement {
  return (
    <div class={resultDivider} data-testid="notification-divider" data-loading={props.loading ? 'true' : undefined}>
      <Icon
        icon={props.loading ? LoaderCircle : ArrowDownToLine}
        size="sm"
        {...(props.loading
          ? { class: spinner }
          : {})}
      />
      {` ${props.text}`}
    </div>
  )
}

const AUTO_REVIEW_ICONS: Record<AutoReviewOutcome, typeof Shield> = {
  'approved': ShieldCheck,
  'denied': ShieldX,
  'timed-out': Clock,
  'aborted': Ban,
  'escalated': ShieldQuestionMark,
  'unknown': Shield,
}

/**
 * One automatic review, and the reader's approval of a denial.
 *
 * A recorded approval shows "Approved" from the row's metadata.
 * It remains visible after reload and needs no live approval capability.
 * Otherwise, the control appears only while the current context accepts approval.
 * The context reads the capability through a getter, so it follows agent startup and shutdown.
 * An accepted click shows approval before the updated row arrives.
 * After refusal, the control enables again and the caller shows an error toast.
 */
function AutoReviewBlock(props: {
  block: Extract<NotificationBlock, { kind: 'auto-review' }>
  context: RowRenderContext | undefined
}): JSXElement {
  const [approval, setApproval] = createSignal<'idle' | 'pending' | 'approved'>('idle')
  const approved = () => props.block.approved || approval() === 'approved'
  const approve = async () => {
    const reviews = props.context?.reviews
    if (reviews === undefined || approved() || approval() !== 'idle')
      return
    setApproval('pending')
    try {
      await reviews.approveDenied(props.block.reviewId)
      setApproval('approved')
    }
    catch {
      setApproval('idle')
    }
  }
  return (
    <div class={autoReview} data-testid="auto-review" data-outcome={props.block.outcome}>
      <div class={props.block.outcome === 'denied'
        ? `${autoReviewHeader} ${autoReviewHeaderDenied}`
        : autoReviewHeader}
      >
        <Icon icon={AUTO_REVIEW_ICONS[props.block.outcome]} size="sm" />
        {props.block.title}
      </div>
      <Show when={props.block.rationale}>
        {rationale => (
          <MarkdownText
            text={rationale()}
            context={props.context}
          />
        )}
      </Show>
      <Show when={approved() || (props.block.approvable && props.context?.reviews !== undefined)}>
        <div class={autoReviewActions}>
          <Show
            when={approved()}
            fallback={(
              <Tooltip text={AUTO_REVIEW_APPROVE_TOOLTIP}>
                <button
                  type="button"
                  class={`${compactControl} outline`}
                  data-testid="auto-review-approve"
                  disabled={approval() === 'pending'}
                  onClick={() => void approve()}
                >
                  {AUTO_REVIEW_APPROVE_LABEL}
                </button>
              </Tooltip>
            )}
          >
            <span data-testid="auto-review-approved">{AUTO_REVIEW_APPROVED_LABEL}</span>
          </Show>
        </div>
      </Show>
    </div>
  )
}

/**
 * One command-output notification block: title, optional command and working directory,
 * and the ANSI/monospaced output drawn by `CommandResultBody`.
 */
function CommandOutputBlock(props: {
  block: Extract<NotificationBlock, { kind: 'command-output' }>
  context: RowRenderContext | undefined
  onCommandOverflowChange?: (overflowing: boolean) => void
}): JSXElement {
  const expanded = () => getToolResultExpanded(props.context)
  const status = () => commandIsError(commandExit(props.block.result))
    ? 'failed'
    : 'completed'
  return (
    <div class={commandNotification} data-testid="command-notification">
      <Show when={props.block.title}>
        {title => (
          <div class={commandNotificationHeader}>
            <span class={commandNotificationIcon}>
              <Icon icon={Terminal} size="sm" />
            </span>
            <span>{title()}</span>
          </div>
        )}
      </Show>
      <Show when={props.block.command}>
        {command => (
          <CommandInputSummary
            command={command()}
            collapsed={!expanded()}
            {...(props.onCommandOverflowChange !== undefined
              ? { onOverflowChange: props.onCommandOverflowChange }
              : {})}
            {...(props.context !== undefined
              ? { context: props.context }
              : {})}
          />
        )}
      </Show>
      <Show when={props.block.cwd}>
        {cwd => (
          <ToolMetadata
            items={[
              {
                label: 'Working directory',
                value: cwd(),
                path: true,
              },
            ]}
            workingDir={props.context?.workingDir}
            homeDir={props.context?.homeDir}
          />
        )}
      </Show>
      <CommandResultBody
        source={props.block.result}
        status={status()}
        {...(props.context !== undefined
          ? { context: props.context }
          : {})}
      />
    </div>
  )
}

function renderNotificationBlockElements(
  blocks: readonly NotificationBlock[],
  context: RowRenderContext | undefined,
  onCommandOverflow?: (index: number, overflowing: boolean) => void,
): JSXElement {
  const elements: JSXElement[] = []
  let pendingText: string[] = []

  const flushPendingText = () => {
    if (pendingText.length === 0)
      return
    elements.push(<div class={controlResponseMessage}>{pendingText.join(', ')}</div>)
    pendingText = []
  }

  for (let i = 0; i < blocks.length; i++) {
    const block = blocks[i]!
    if (block.kind === 'text') {
      pendingText.push(block.text)
      continue
    }
    flushPendingText()
    if (block.kind === 'auto-review') {
      elements.push(<AutoReviewBlock block={block} context={withBlockKeyScope(context, `notif:${i}:`)} />)
      continue
    }
    if (block.kind === 'command-output') {
      const index = i
      elements.push(
        <CommandOutputBlock
          block={block}
          context={withBlockKeyScope(context, `notif:${i}:`)}
          {...(onCommandOverflow !== undefined
            ? {
                onCommandOverflowChange: (overflowing: boolean) => onCommandOverflow(index, overflowing),
              }
            : {})}
        />,
      )
      continue
    }
    if (block.kind === 'subagent-report') {
      const warning = block.status === 'flagged'
      const withheld = block.status === 'withheld'
      const verb = warning
        ? 'reported — security warning'
        : withheld ? 'report withheld' : 'reported'
      elements.push(
        <div class={subagentReport}>
          <div class={subagentReportHeader}>
            <Icon
              icon={warning || withheld
                ? TriangleExclamationPoint
                : Bot}
              size="sm"
            />
            {`${block.label || 'Subagent'} ${verb}`}
          </div>
          <MarkdownTocHost
            disabled={context?.premeasureMode === true}
            initialTopPx={0}
            stickyTopPx={8}
            rightOffset="0px"
            anchorScrollClearancePx={context?.anchorScrollClearancePx}
            onAnchorJump={context?.onAnchorJump}
          >
            <MarkdownText text={block.text} context={withBlockKeyScope(context, `notif:${i}:`)} />
          </MarkdownTocHost>
        </div>,
      )
      continue
    }
    elements.push(
      <NotificationDivider
        text={block.text}
        {...(block.loading !== undefined
          ? { loading: block.loading }
          : {})}
      />,
    )
  }
  flushPendingText()

  if (elements.length === 0)
    return null
  if (elements.length === 1)
    return elements[0]
  return <div>{elements}</div>
}

/**
 * Report expandability for a notification thread containing command-output blocks so
 * the outer row toolbar offers Expand/Collapse when either a command or its output clips.
 */
function ExpandableNotificationBlocks(props: {
  blocks: readonly NotificationBlock[]
  context: RowRenderContext | undefined
}): JSXElement {
  const [overflowingBlocks, setOverflowingBlocks] = createSignal<ReadonlySet<number>>(new Set())
  const setBlockOverflow = (index: number, overflowing: boolean) => {
    setOverflowingBlocks((prev) => {
      if (prev.has(index) === overflowing)
        return prev
      const next = new Set(prev)
      if (overflowing)
        next.add(index)
      else
        next.delete(index)
      return next
    })
  }
  const staticExpandable = () => props.blocks.some(block =>
    block.kind === 'command-output'
    && (commandOutputIsCollapsible(block.result) || (block.command !== undefined && commandInputNeedsExpansion(block.command))),
  )
  createEffect(() => {
    props.context?.onExpandableChange?.(staticExpandable() || overflowingBlocks().size > 0)
  })
  onCleanup(() => props.context?.onExpandableChange?.(false))
  return <>{renderNotificationBlockElements(props.blocks, props.context, setBlockOverflow)}</>
}

/**
 * Draw an ordered list of notification blocks.
 *
 * A run of consecutive `text` blocks joins into ONE comma-separated paragraph, and
 * every other block is its own element. Returns null when nothing renders. `context`
 * supplies the capabilities that an interactive block uses, and the readiness scope
 * and the priority of the row that each Markdown body renders in.
 */
export function renderNotificationBlocks(blocks: readonly NotificationBlock[], context?: RowRenderContext): JSXElement {
  if (blocks.some(block => block.kind === 'command-output'))
    return <ExpandableNotificationBlocks blocks={blocks} context={context} />
  return renderNotificationBlockElements(blocks, context)
}
