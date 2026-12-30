import type { LucideIcon } from 'lucide-solid'
import type { JSX } from 'solid-js'
import type { MessageUiKey } from './messageUiKeys'
import type { ControlResponseSummary } from './model/controlResponse'
import type { AgentMessageSender, UserMessageAttachment } from './model/row'
import type { ExpandableMarkdownRenderContext, MarkdownRenderContext, MessageUiRenderContext, UserMessageRenderContext } from './renderContext'
import Braces from 'lucide-solid/icons/braces'
import Brain from 'lucide-solid/icons/brain'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import FileIcon from 'lucide-solid/icons/file'
import FileImageIcon from 'lucide-solid/icons/file-image'
import PlaneTakeoff from 'lucide-solid/icons/plane-takeoff'
import Zap from 'lucide-solid/icons/zap'
import { createMemo, createSignal, For, Show, untrack } from 'solid-js'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { showHiddenCharacters } from '~/lib/hiddenCharacters'
import { prettifyJson } from '~/lib/jsonFormat'
import { inlineFlex } from '~/styles/shared.css'
import { agentMessageSenderLabel } from './agentMessageSender'
import { MarkdownPrefetch, MarkdownText } from './MarkdownText'
import { MarkdownTocHost } from './markdownToc/MarkdownTocHost'
import { agentMessageSender, agentMessageSenderText, attachmentItem, attachmentList, automationEvent, controlResponseAttachmentList, controlResponseLabel, controlResponseMessage, thinkingChevron, thinkingChevronExpanded, thinkingContent, thinkingHeader } from './messageStyles.css'
import { MESSAGE_UI_KEY, messageUiDefault } from './messageUiKeys'
import { parseUserBrowserPickSegments } from './model/browserPickBlock'
import { CONTROL_RESPONSE_FEEDBACK_LEAD } from './persistedControlResponse'
import { withBlockKeyScope } from './renderContext'
import { BrowserPickCard } from './results/BrowserPickCard'
import { LIMITED_TEXT_DISPLAY_NOTICE, limitTextForDisplay } from './safeTextDisplay'
import {
  toolInputText,
  toolResultContentPre,
  toolResultPrompt,
  toolUseIcon,
} from './toolStyles.css'
import { ToolUseLayout } from './widgets/ToolUseLayout'

/**
 * Read the parent-driven tool-result-expanded flag from a render context.
 * Centralizes the `?.() ?? false` boilerplate every shared result body needs.
 */
export function getExpandedForKey(context: MessageUiRenderContext | undefined, key: MessageUiKey): boolean {
  const expandAgentThoughts = context?.expandAgentThoughts
  return context?.getMessageUiState?.(key)
    ?? messageUiDefault(key, expandAgentThoughts !== undefined
      ? { expandAgentThoughts }
      : {})
}

export function getToolResultExpanded(context: MessageUiRenderContext | undefined): boolean {
  return getExpandedForKey(context, MESSAGE_UI_KEY.TOOL_RESULT_EXPANDED)
}

export function useSharedExpandedState(
  getContext: () => MessageUiRenderContext | undefined,
  key: MessageUiKey,
  // Defaults to the key's shared MESSAGE_UI_DEFAULTS entry (resolved against the
  // context's expandAgentThoughts pref); a renderer with a per-row default passes
  // its own thunk to override it.
  initial: () => boolean = () => {
    const expandAgentThoughts = getContext()?.expandAgentThoughts
    return messageUiDefault(key, expandAgentThoughts !== undefined
      ? { expandAgentThoughts }
      : {})
  },
): [() => boolean, (value: boolean | ((prev: boolean) => boolean)) => void] {
  const [localExpanded, setLocalExpanded] = createSignal<boolean | undefined>(undefined)
  const expanded = () => getContext()?.getMessageUiState?.(key) ?? localExpanded() ?? initial()
  const setExpanded = (value: boolean | ((prev: boolean) => boolean)) => {
    const ctx = getContext()
    const next = typeof value === 'function'
      ? (value as (prev: boolean) => boolean)(expanded())
      : value
    if (ctx?.setMessageUiState)
      ctx.setMessageUiState(key, next)
    else
      setLocalExpanded(next)
  }
  return [expanded, setExpanded]
}

type ThinkingBubbleProps = {
  icon: LucideIcon
  label: string
  stateKey: MessageUiKey
  context?: ExpandableMarkdownRenderContext
} & (
  | { text: string, renderBody?: never }
  | { text?: never, renderBody: () => JSX.Element }
)

/** Shared assistant thinking/reasoning bubble with chevron-controlled body. */
export function ThinkingBubble(props: ThinkingBubbleProps): JSX.Element {
  const stateKey = untrack(() => props.stateKey)
  // The default-expanded value comes from the stateKey's MESSAGE_UI_DEFAULTS entry
  // (THINKING follows expandAgentThoughts; PLAN_EXECUTION collapses) via
  // useSharedExpandedState, so renderer defaults stay centralized.
  const [expanded, setExpanded] = useSharedExpandedState(() => props.context, stateKey)

  return (
    <>
      <div class={thinkingHeader} onClick={() => setExpanded(v => !v)}>
        <Tooltip text={props.label} ariaLabel>
          <span class={inlineFlex}>
            <Icon icon={props.icon} size="md" class={toolUseIcon} />
          </span>
        </Tooltip>
        <span class={toolInputText}>{props.label}</span>
        <span class={`${inlineFlex} ${thinkingChevron}${expanded()
          ? ` ${thinkingChevronExpanded}`
          : ''}`}
        >
          <Icon icon={ChevronRight} size="sm" class={toolUseIcon} />
        </span>
      </div>
      <Show
        when={expanded()}
        fallback={props.text !== undefined
          ? <MarkdownPrefetch text={props.text} context={props.context} />
          : null}
      >
        <div class={thinkingContent}>
          <Show
            when={props.renderBody}
            fallback={(
              <Show when={props.text !== undefined}>
                <MarkdownTocHost context={props.context}>
                  <MarkdownText text={props.text!} context={props.context} />
                </MarkdownTocHost>
              </Show>
            )}
          >
            {renderBody => renderBody()()}
          </Show>
        </div>
      </Show>
    </>
  )
}

export function ThinkingMessage(props: { text: string, context?: ExpandableMarkdownRenderContext }): JSX.Element {
  // Key from the shared classification mapper (context.expandUiKey), so that the
  // measurement and the display of the row use the same expansion state (see
  // expandedUiKeyFor); the literal is the context-less fallback.
  return (
    <ThinkingBubble
      text={props.text}
      icon={Brain}
      label="Thinking"
      stateKey={props.context?.expandUiKey ?? MESSAGE_UI_KEY.THINKING}
      {...(props.context !== undefined
        ? { context: props.context }
        : {})}
    />
  )
}

export function PlanExecutionMessage(props: { text: string, context?: ExpandableMarkdownRenderContext }): JSX.Element {
  return (
    <ThinkingBubble
      text={props.text}
      icon={PlaneTakeoff}
      label="Execute plan"
      stateKey={props.context?.expandUiKey ?? MESSAGE_UI_KEY.PLAN_EXECUTION}
      {...(props.context !== undefined
        ? { context: props.context }
        : {})}
    />
  )
}

/**
 * The line above a message that another agent sent, where the user's own message
 * states nothing: the sending agent's icon and the title of its tab. It tells the
 * reader that another agent sent this message, not the user.
 */
function AgentMessageSenderLine(props: { sender: AgentMessageSender, context?: UserMessageRenderContext | undefined }): JSX.Element {
  return (
    <div class={agentMessageSender} data-testid="agent-message-sender">
      <AgentProviderIcon provider={props.sender.provider} size={12} />
      <span class={agentMessageSenderText}>{agentMessageSenderLabel(props.sender, props.context?.tabTitle)}</span>
    </div>
  )
}

/** The files that the user attached, one name on each line. `class` places the list in its row. */
function MessageAttachmentList(props: { class: string, attachments: readonly UserMessageAttachment[] }): JSX.Element {
  return (
    <div class={props.class}>
      <For each={props.attachments}>
        {att => (
          <span class={attachmentItem}>
            <Icon
              icon={att.mimeType?.startsWith('image/')
                ? FileImageIcon
                : FileIcon}
              size="xs"
            />
            {att.filename ?? 'Unnamed file'}
          </span>
        )}
      </For>
    </div>
  )
}

/**
 * The line above an input of an Automation: its instruction, or its later events. It tells the reader that
 * the Automation sent this message, not the user.
 */
function AutomationInputLine(): JSX.Element {
  return (
    <div class={agentMessageSender} data-testid="automation-input">
      <Icon icon={Zap} size="xs" />
      <span class={agentMessageSenderText}>From the Automation</span>
    </div>
  )
}

/** What started a run, as the Worker writes it into the first input. No text in it can end the block. */
const EVENT_BLOCK = /^<leapmux-event>\n[\s\S]*?\n<\/leapmux-event>$/m

/** An input of an Automation in parts, or `null` without an event. */
function splitEvent(text: string): { kind: 'text' | 'event', text: string }[] | null {
  const event = EVENT_BLOCK.exec(text)
  if (!event)
    return null
  const [block] = event
  return [
    { kind: 'text' as const, text: text.slice(0, event.index).trim() },
    { kind: 'event' as const, text: block },
    { kind: 'text' as const, text: text.slice(event.index + block.length).trim() },
  ].filter(part => part.text !== '')
}

/**
 * Provider-neutral renderer for user messages persisted as
 * `{"content":"...", "attachments":[...]}` by the LeapMux service layer.
 * Used by Claude, Codex, Pi, and every ACP-based provider
 * (such as Grok and Devin) so no plugin has to reinvent
 * attachment + markdown rendering. Renders nothing when the parsed body has
 * no usable text or attachments. A message that another agent or an Automation
 * sent states this above its body.
 */
export function UserContentMessage(props: {
  text: string
  attachments: UserMessageAttachment[]
  /** The agent that sent the message, or absent for the user's own message. */
  sender?: AgentMessageSender | undefined
  /** An Automation sent the message. */
  fromAutomation?: boolean | undefined
  context?: UserMessageRenderContext
}): JSX.Element {
  const hasText = (): boolean => props.text.trim().length > 0
  const hasAttachments = (): boolean => props.attachments.length > 0
  const hasAny = (): boolean => hasText() || hasAttachments()
  // Only human user messages render structured browser pick cards. A message from
  // another agent or from an Automation always renders as plain markdown, so neither
  // one can forge a pick card.
  const messageSegments = createMemo(() => {
    if (props.fromAutomation)
      return splitEvent(props.text)
    if (props.sender !== undefined || !hasText())
      return null
    const segments = parseUserBrowserPickSegments(props.text)
    return segments.some(seg => seg.kind === 'pick')
      ? segments
      : null
  })

  return (
    <Show when={hasAny()}>
      <Show when={props.sender} keyed>
        {sender => <AgentMessageSenderLine sender={sender} context={props.context} />}
      </Show>
      <Show when={props.fromAutomation}>
        <AutomationInputLine />
      </Show>
      <Show when={hasAttachments()}>
        <MessageAttachmentList class={attachmentList} attachments={props.attachments} />
      </Show>
      <Show when={hasText()}>
        <MarkdownTocHost context={props.context}>
          <Show
            when={messageSegments()}
            fallback={<MarkdownText text={props.text} context={props.context} />}
          >
            {segments => (
              <For each={segments()}>
                {(seg, index) => (
                  seg.kind === 'pick'
                    ? (
                        <BrowserPickCard
                          pick={seg.pick}
                          premeasureMode={props.context?.premeasureMode === true}
                          onFocusBrowserTab={props.context?.onFocusBrowserTab}
                          onSavePickCrop={props.context?.onSavePickCrop}
                        />
                      )
                    : seg.kind === 'event'
                      // A command or a stranger can write its texts, so it is plain text and never Markdown.
                      ? <pre class={automationEvent} data-testid="automation-event">{showHiddenCharacters(seg.text)}</pre>
                      : (
                          <MarkdownText
                            text={seg.text}
                            context={withBlockKeyScope(props.context, `pick-seg-${index()}:`)}
                          />
                        )
                )}
              </For>
            )}
          </Show>
        </MarkdownTocHost>
      </Show>
    </Show>
  )
}

/**
 * Render a persisted control-response row (issue #258).
 *
 * The shared markup for the two display kinds, and nothing else: a feedback block
 * renders the attached files and the user's typed reason as markdown under the "Sent
 * feedback:" lead, and a label renders line-broken plain text (a multi-question answer
 * joins its lines with `\n`).
 *
 * The label/feedback derivation happens in LAYER 1, which reads the prompt and the
 * decision that the Worker recorded with the answer, once for every reader of the row
 * (~/components/chat/rowExtraction.ts). This renderer therefore takes the display and
 * cannot reach a provider payload at all, so the transcript row and the scroll-rail dot
 * draw one display for one answer.
 */
export function renderControlResponseRow(
  display: ControlResponseSummary,
  context: MarkdownRenderContext | undefined,
): JSX.Element {
  if (display.kind === 'feedback') {
    return (
      <div class={controlResponseMessage}>
        <div>
          <div>{CONTROL_RESPONSE_FEEDBACK_LEAD}</div>
          <Show when={display.attachments.length > 0}>
            <MessageAttachmentList class={controlResponseAttachmentList} attachments={display.attachments} />
          </Show>
          <Show when={display.message !== ''}>
            <MarkdownText text={display.message} context={context} />
          </Show>
        </div>
      </div>
    )
  }
  return <div class={`${controlResponseMessage} ${controlResponseLabel}`} data-testid="control-response-text">{display.text}</div>
}

/**
 * The row that produced no display.
 *
 * Three things arrive here: a row no plugin claimed, a row a plugin claimed and then
 * drew nothing for -- a `settings_changed` notification with no changes in it -- and a
 * row whose renderer threw. The first two are one statement to the reader, because
 * LeapMux has nothing to show either way. The third is a defect in LeapMux, and calling
 * that "no display" would send the next reader hunting the provider instead.
 *
 * A live census found the first case: GitHub Copilot's `session.task_complete` reached
 * here, and the reader saw the whole JSON-RPC frame as a paragraph of text.
 *
 * The frame itself stays, because it is the only content this row has and hiding it
 * would lose whatever the provider did send. It starts COLLAPSED: an unrecognized row
 * is nearly always a frame the transcript has no use for, and the reader who wants it
 * is one click away. The toolbar's own Copy JSON action holds the same bytes.
 *
 * A plugin that can name its own unrecognized rows does not need this: `renderMessage`
 * already receives the `unknown` kind, so a provider renders its own card there and
 * never reaches this one. This card therefore reads NOTHING out of the payload, which
 * keeps every provider's wire shape inside that provider's plugin.
 *
 * It lives here rather than in `results/` because it is not a tool result. It is the
 * fallback for any row that the extraction layer cannot turn into the local model.
 */
export function UnrecognizedMessage(props: {
  payload: unknown
  /** True when a renderer threw for this row, rather than no renderer claiming it. */
  renderFailed?: boolean
  context?: MessageUiRenderContext
}): JSX.Element {
  const text = (): string => typeof props.payload === 'string'
    ? props.payload
    : prettifyJson(props.payload)
  const title = (): string => props.renderFailed
    ? 'LeapMux could not render this row'
    : 'LeapMux has no display for this row'
  const [expanded, setExpanded] = useSharedExpandedState(() => props.context, MESSAGE_UI_KEY.UNRECOGNIZED_ROW)
  const display = createMemo(() => limitTextForDisplay(text()))

  // The layout gets NO context on purpose. It would draw a second Copy JSON action from
  // it, and the message host already supplies that one in the bubble's own toolbar --
  // two controls with one test id, and the reader with two buttons that do one thing.
  // The expand control stays, because the layout draws that from `onToggleExpand`.
  return (
    <ToolUseLayout
      icon={Braces}
      toolName="Unrecognized row"
      testId="unrendered-row"
      title={title()}
      expanded={expanded()}
      onToggleExpand={() => setExpanded(v => !v)}
    >
      <div class={toolResultContentPre}>{display().text}</div>
      <Show when={display().limited}>
        <div class={toolResultPrompt}>{LIMITED_TEXT_DISPLAY_NOTICE}</div>
      </Show>
    </ToolUseLayout>
  )
}
