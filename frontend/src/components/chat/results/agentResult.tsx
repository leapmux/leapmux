import type { LucideIcon } from 'lucide-solid'
import type { JSX } from 'solid-js'
import type { AgentRun, AgentRunStatus } from '../model/tools/agent'
import type { SubagentNavigation, ToolResultRenderContext } from '../renderContext'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import Bot from 'lucide-solid/icons/bot'
import { Show } from 'solid-js'
import { BACKGROUND_TASK_STATUS_TOKEN } from '~/generated/contracts/worker-vocab'
import { clipFirstLine } from '~/lib/clipFirstLine'
import { getToolResultExpanded } from '../messageRenderers'
import { agentRunStatusLabel } from '../model/tools/agent'
import { toolResultPrompt } from '../toolStyles.css'
import { CollapsibleContent } from './CollapsibleContent'
import { ENDED_OUTCOME_ICON } from './endedOutcomeIcon'
import { SubagentLink } from './SubagentLink'
import { ToolMetadata } from './ToolMetadata'
import { ToolStatusHeader } from './ToolStatusHeader'
import { useCollapsedFlag } from './useCollapsedLines'

/**
 * The description that identifies a run: its own, else the title of its registry row. It is limited so that the
 * outcome stays visible in the status header.
 */
function agentRunDescription(source: AgentRun, row: BackgroundTaskItem | undefined): string {
  return clipFirstLine(source.description || (row?.title ?? ''), 80)
}

/**
 * The state that a registry row gives a run whose provider stated none, in the words of the card. A pending, paused or
 * unknown row states nothing, as the run itself did not. The table is exhaustive, so a new registry status fails to
 * compile until it chooses a card state.
 */
const REGISTRY_RUN_STATE: Record<BackgroundTaskItem['status'], Pick<AgentRun, 'outcome' | 'statusLabel'> | undefined> = {
  [BACKGROUND_TASK_STATUS_TOKEN.Pending]: undefined,
  [BACKGROUND_TASK_STATUS_TOKEN.Running]: { outcome: 'running' },
  [BACKGROUND_TASK_STATUS_TOKEN.Paused]: undefined,
  [BACKGROUND_TASK_STATUS_TOKEN.Succeeded]: { outcome: 'completed' },
  [BACKGROUND_TASK_STATUS_TOKEN.Failed]: { outcome: 'failed' },
  [BACKGROUND_TASK_STATUS_TOKEN.Stopped]: { outcome: 'stopped' },
  [BACKGROUND_TASK_STATUS_TOKEN.Interrupted]: { outcome: 'stopped', statusLabel: 'interrupted' },
  [BACKGROUND_TASK_STATUS_TOKEN.EndedWithUnknownOutcome]: undefined,
}

/**
 * The run as its card states it: the state that the provider stated, else the state of its registry row. The provider
 * keeps precedence, because its own report can say more than the row, such as a workflow agent that failed its
 * workflow.
 */
function cardRun(source: AgentRun, row: BackgroundTaskItem | undefined): AgentRun {
  const state = source.outcome === 'unknown' && !source.statusLabel && row
    ? REGISTRY_RUN_STATE[row.status]
    : undefined
  return state
    ? {
        ...source,
        ...state,
      }
    : source
}

/**
 * `Agent "<description>" <state>`, where the identity opens the agent's tab when the agent has a transcript, as
 * `SendMessageRecipient` opens the tab of a recipient. Without one, the identity stays plain text rather than posing
 * as a control.
 */
function AgentRunTitle(props: { source: AgentRun, row: BackgroundTaskItem | undefined, navigation: SubagentNavigation | undefined }): JSX.Element {
  const description = () => agentRunDescription(props.source, props.row)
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
        <SubagentLink row={props.row} navigation={props.navigation} testId="agent-run-open" fallback={identity()}>
          {identity()}
        </SubagentLink>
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
export function AgentResultBody(props: { source: AgentRun, context?: ToolResultRenderContext, blockKeyPrefix?: string }): JSX.Element {
  const collapsed = useCollapsedFlag({
    text: () => props.source.body,
    expanded: () => getToolResultExpanded(props.context),
  })
  // The registry row of the run, which a run with no registry key has none of.
  const row = () => props.source.registryKey
    ? props.context?.subagents?.row(props.source.registryKey)
    : undefined
  // The card states the registry's state for a run whose provider stated none. The shared header still reads the
  // provider's own state (statesOwnOutcome), so it keeps stating the call's outcome for such a run.
  const run = () => cardRun(props.source, row())
  const icon = () => AGENT_OUTCOME_ICON[run().outcome] ?? Bot
  return (
    <ToolStatusHeader
      icon={icon()}
      title={<AgentRunTitle source={run()} row={row()} navigation={props.context?.subagents} />}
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
          {...(props.blockKeyPrefix !== undefined
            ? { blockKeyPrefix: props.blockKeyPrefix }
            : {})}
        />
      </Show>
    </ToolStatusHeader>
  )
}
