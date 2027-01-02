import type { Component } from 'solid-js'
import type { GoalAction, GoalSurface } from '~/stores/chatGoal'
import { createMemo, For, Show, useContext } from 'solid-js'
import { ContextSelectionActions, ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { useSideChatStarter } from '~/components/sidechat/sideChatStarter'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { goalActionState } from '~/stores/chatGoal'
import { dangerMenuItem } from '~/styles/shared.css'

export interface GoalActionsMenuProps {
  /** Keep the goal, its capabilities, and its handler together to prevent mismatched actions. */
  goal: GoalSurface
}

/** Provider actions that precede the reference group. */
const ACTIONS: { action: GoalAction, label: string }[] = [
  { action: 'pause', label: 'Pause' },
  { action: 'resume', label: 'Resume' },
  { action: 'set', label: 'Replace Goal…' },
]

/**
 * Keep goal actions in a menu that fits the 360px Goals & To-dos popover.
 * Hide unsupported actions. Explain why a supported action is temporarily unavailable.
 * Clear removes the goal without a confirmation. It does not delete provider artifacts.
 */
export const GoalActionsMenu: Component<GoalActionsMenuProps> = (props) => {
  const composer = useContext(ContextSelectionComposer)
  // Filter the stable action objects so For preserves each retained row and its tooltip as state changes.
  const offered = createMemo(() =>
    props.goal.onAction
      ? ACTIONS.filter(({ action }) => goalActionState(props.goal, action).kind !== 'hidden')
      : [],
  )

  const goalTitle = () => `Goal of ${props.goal.agentTitle ?? 'the agent'}`
  const sideChat = useSideChatStarter({
    workerId: () => props.goal.workerId,
    label: goalTitle,
    kind: SideChatSourceKind.GOAL,
    origin: () => ({ agentId: props.goal.agentId }),
  })

  const objective = () => composer ? props.goal.current?.objective : undefined
  const clearVisible = () => !!props.goal.onAction && goalActionState(props.goal, 'clear').kind !== 'hidden'
  const actionItem = (action: GoalAction, label: string, className?: string) => (
    <DisabledReasonMenuItem
      reason={(() => {
        const state = goalActionState(props.goal, action)
        return state.kind === 'disabled'
          ? state.reason
          : undefined
      })()}
      {...(className
        ? { class: className }
        : {})}
      data-testid={`goal-action-${action}`}
      onClick={() => props.goal.onAction?.(action)}
    >
      {label}
    </DisabledReasonMenuItem>
  )

  return (
    <Show when={offered().length > 0 || objective() || clearVisible()}>
      <DropdownMenu
        trigger={moreHorizontalTrigger({
          'title': 'Goal Actions',
          'data-testid': 'goal-actions-trigger',
        })}
        aria-label="Goal Actions"
        data-testid="goal-actions-menu"
      >
        <For each={offered()}>{item => actionItem(item.action, item.label)}</For>
        <Show when={objective()}>
          {text => (
            <>
              <Show when={offered().length > 0}><hr /></Show>
              <ContextSelectionActions
                subject="goal"
                text={text}
                testIdPrefix="goal-reference"
                source={props.goal.agentId
                  ? { agentId: props.goal.agentId }
                  : undefined}
                sideChat={sideChat()}
              />
            </>
          )}
        </Show>
        <Show when={clearVisible()}>
          <Show when={offered().length > 0 || objective()}><hr /></Show>
          {actionItem('clear', 'Clear Goal', dangerMenuItem)}
        </Show>
      </DropdownMenu>
    </Show>
  )
}
