import type { LucideIcon } from 'lucide-solid'
import type { JSX } from 'solid-js'
import type { ToolHeaderActionsCallerProps } from '../messageActions'
import type { ToolLayoutContext } from '../renderContext'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import { children, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { inlineFlex } from '~/styles/shared.css'
import { ToolHeaderActions } from '../ToolHeaderActions'
import { toolBodyBorder, toolBodyContent, toolInputText, toolMessage, toolUseHeader, toolUseIcon, toolUseTitle, toolUseTitleExpanded } from '../toolStyles.css'
import { useHeaderTitleOverflow } from './headerTitleOverflow'
import { spanColorKey } from './SpanLines'
import { spanLineColors } from './SpanLines.css'
import { ToolRunningBadge } from './ToolRunningBadge'

function hasContent(values: JSX.Element[]): boolean {
  return values.some(value => typeof value === 'number' || (!!value && typeof value !== 'boolean'))
}

/** Render the common header and body for a tool-use message. */
export function ToolUseLayout(props: {
  testId?: string
  icon?: LucideIcon
  renderIcon?: () => JSX.Element
  toolName: string
  title: string | JSX.Element
  summary?: JSX.Element
  children?: JSX.Element
  alwaysVisible?: boolean
  bordered?: boolean
  hasDiff?: boolean
  diffView?: DiffViewPreference
  onDiffViewChange?: (view: DiffViewPreference) => void
  context?: ToolLayoutContext
  expanded?: boolean
  onToggleExpand?: () => void
  expandLabel?: string
  headerActions?: ToolHeaderActionsCallerProps
  /** False when the message host supplies these same actions in its toolbar. */
  showHeaderActions?: boolean
  /**
   * Reports whether the collapsed title clips anything, so the row can offer Expand,
   * which wraps the title (see useHeaderTitleOverflow).
   */
  onTitleOverflow?: (overflowing: boolean) => void
}): JSX.Element {
  const expanded = () => props.expanded ?? false
  const titleOverflow = useHeaderTitleOverflow({
    expanded,
    onOverflowChange: overflowing => props.onTitleOverflow?.(overflowing),
  })
  const summary = children(() => props.summary)
  const body = children(() => props.children)
  const showBody = () => (props.alwaysVisible || expanded()) && hasContent(body.toArray())
  const actions = () => props.headerActions
  /** The caller props, set only when the row supplies any. One read of `actions`, so the branch keeps the narrowed type. */
  const callerProps = () => {
    const caller = actions()
    return caller === undefined
      ? {}
      : { caller }
  }
  const hasActions = () =>
    props.showHeaderActions !== false && (!!props.onToggleExpand || !!props.context?.onCopyJson || !!props.hasDiff || !!actions()?.onCopyContent || !!actions()?.onCopyMarkdown || !!actions()?.onReply)
  return (
    <div class={toolMessage} data-tool-message data-testid={props.testId}>
      <div class={toolUseHeader}>
        <Tooltip text={props.toolName} ariaLabel>
          <span class={`${inlineFlex} ${toolUseIcon}`}>
            {props.renderIcon
              ? props.renderIcon()
              : props.icon
                ? <Icon icon={props.icon} size="md" />
                : null}
          </span>
        </Tooltip>
        {/* One line while collapsed, whatever the title holds (see toolUseTitle). */}
        <span
          ref={titleOverflow.ref}
          class={expanded()
            ? `${toolUseTitle} ${toolUseTitleExpanded}`
            : toolUseTitle}
        >
          {typeof props.title === 'string'
            ? <span class={toolInputText}>{props.title}</span>
            : props.title}
        </span>
        <ToolRunningBadge
          {...(props.context?.toolProgress?.liveTail === undefined
            ? {}
            : { toolProgress: props.context.toolProgress.liveTail })}
          {...(props.context?.textSelectionActive === undefined
            ? {}
            : { textSelectionActive: props.context.textSelectionActive })}
          {...(props.context?.premeasureMode === undefined
            ? {}
            : { premeasureMode: props.context.premeasureMode })}
        />
        <Show when={hasActions()}>
          <ToolHeaderActions
            {...callerProps()}
            layout={{
              // Optional members ride along only when they hold a value: an
              // explicit `undefined` is not assignable under
              // exactOptionalPropertyTypes, and the actions read absent the same.
              ...(props.context?.createdAt === undefined
                ? {}
                : { createdAt: props.context.createdAt }),
              expanded: expanded(),
              ...(props.onToggleExpand === undefined
                ? {}
                : { onToggleExpand: props.onToggleExpand }),
              ...(props.expandLabel === undefined
                ? {}
                : { expandLabel: props.expandLabel }),
              ...(props.context?.onCopyJson === undefined
                ? {}
                : { onCopyJson: props.context.onCopyJson }),
              jsonCopied: props.context?.jsonCopied?.() ?? false,
              ...(props.hasDiff === undefined
                ? {}
                : { hasDiff: props.hasDiff }),
              ...(props.diffView === undefined
                ? {}
                : { diffView: props.diffView }),
              ...(props.onDiffViewChange === undefined
                ? {}
                : {
                    onToggleDiffView: () => props.onDiffViewChange!(props.diffView === 'unified'
                      ? 'split'
                      : 'unified'),
                  }),
            }}
          />
        </Show>
      </div>
      <Show when={hasContent(summary.toArray()) || showBody()}>
        <div
          class={[
            toolBodyContent,
            props.bordered !== false && toolBodyBorder,
            props.bordered !== false
            && props.context?.spanColor != null
            && props.context.spanColor > 0
            && spanLineColors[spanColorKey(props.context.spanColor)],
          ].filter(Boolean).join(' ')}
          data-span-body-line={props.bordered !== false
            ? ''
            : undefined}
        >
          {summary()}
          <Show when={showBody()}>
            {body()}
          </Show>
        </div>
      </Show>
    </div>
  )
}
