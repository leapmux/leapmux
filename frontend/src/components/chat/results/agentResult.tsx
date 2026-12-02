import type { LucideIcon } from 'lucide-solid'
import type { JSX } from 'solid-js'
import type { AgentRun, AgentRunStatus } from '../model/tools/agent'
import type { ToolResultRenderContext } from '../renderContext'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import Bot from 'lucide-solid/icons/bot'
import { Show } from 'solid-js'
import { clipFirstLine } from '~/lib/clipFirstLine'
import { opensSubagentTranscript } from '~/stores/chatBackgroundTasks'
import { getToolResultExpanded } from '../messageRenderers'
import { agentRunStatusLabel } from '../model/tools/agent'
import { toolRecipientLink, toolResultPrompt } from '../toolStyles.css'
import { CollapsibleContent } from './CollapsibleContent'
import { ENDED_OUTCOME_ICON } from './endedOutcomeIcon'
import { ToolMetadata } from './ToolMetadata'
import { ToolStatusHeader } from './ToolStatusHeader'
import { useCollapsedFlag } from './useCollapsedLines'

/**
 * The description that names a run: its own, else the title of its registry row. It is limited so that the outcome
 * stays visible in the status header.
 */
function agentRunDescription(source: AgentRun, context?: ToolResultRenderContext): string {
  return clipFirstLine(source.description || (source.registryKey
    ? context?.subagents?.row(source.registryKey)?.title ?? ''
    : ''), 80)
}

/**
 * The registry row whose transcript the card opens, or undefined when the card can open none: the run states no
 * registry key, the registry holds no such row, the row owns no transcript (a shell row, or a subagent whose provider
 * never linked one), or the host supplies no opener.
 */
function openableAgentRun(source: AgentRun, context?: ToolResultRenderContext): BackgroundTaskItem | undefined {
  const navigation = context?.subagents
  if (!source.registryKey || !navigation?.open)
    return undefined
  const item = navigation.row(source.registryKey)
  return item && opensSubagentTranscript(item)
    ? item
    : undefined
}

/**
 * `Agent "<description>" <state>`, where the identity opens the agent's tab when the agent has a transcript, as
 * `SendMessageRecipient` opens the tab of a recipient. Without one, the identity stays plain text rather than posing
 * as a control.
 */
function AgentRunTitle(props: { source: AgentRun, context?: ToolResultRenderContext }): JSX.Element {
  const description = () => agentRunDescription(props.source, props.context)
  const identity = () => description() || props.source.agentId
  const quote = () => description()
    ? '"'
    : ''
  const status = () => agentRunStatusLabel(props.source)
  return (
    <>
      Agent
      <Show when={identity()}>
        {` ${quote()}`}
        <Show when={openableAgentRun(props.source, props.context)} fallback={identity()}>
          {item => (
            <button
              type="button"
              class={toolRecipientLink}
              data-testid="agent-run-open"
              onClick={() => props.context?.subagents?.open?.(item())}
            >
              {identity()}
            </button>
          )}
        </Show>
        {quote()}
      </Show>
      <Show when={status()}>{` ${status()}`}</Show>
    </>
  )
}

/**
 * Icons for outcomes that ended the agent run.
 * An absent icon means the run did not reach an ended outcome.
 * The card then describes its current state.
 * agentRunStatesOutcome reads this same table to keep the shared header consistent.
 */
const AGENT_OUTCOME_ICON: Partial<Record<AgentRunStatus, LucideIcon>> = ENDED_OUTCOME_ICON

/**
 * Report whether this agent card states an ended outcome.
 * The shared row header remains when the child is still running or its status is unavailable.
 * A failed call must still show its own failure when the child state supplies no ended outcome.
 */
export function agentRunStatesOutcome(run: AgentRun): boolean {
  return AGENT_OUTCOME_ICON[run.outcome] !== undefined
}

/** Render an agent's status, identifying fields, and formatted report or launch prompt. */
export function AgentResultBody(props: { source: AgentRun, context?: ToolResultRenderContext }): JSX.Element {
  const collapsed = useCollapsedFlag({
    text: () => props.source.body,
    expanded: () => getToolResultExpanded(props.context),
  })
  const icon = () => AGENT_OUTCOME_ICON[props.source.outcome] ?? Bot
  return (
    <ToolStatusHeader
      icon={icon()}
      title={(
        <AgentRunTitle
          source={props.source}
          {...(props.context !== undefined
            ? { context: props.context }
            : {})}
        />
      )}
    >
      <ToolMetadata items={props.source.metadata} />
      <Show when={props.source.body}>
        <Show when={props.source.bodyLabel}><div class={toolResultPrompt}>{props.source.bodyLabel}</div></Show>
        <CollapsibleContent
          outputPreview
          kind="markdown-tool-result"
          text={props.source.body}
          isCollapsed={collapsed()}
          {...(props.context !== undefined
            ? { context: props.context }
            : {})}
        />
      </Show>
    </ToolStatusHeader>
  )
}
