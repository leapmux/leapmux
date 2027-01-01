import type { GoalSurface } from '~/stores/chatGoal'
import type { AgentTab } from '~/stores/tab.types'
import { pluginFor } from '~/components/chat/providers/registry'
import { optionalProp } from '~/lib/optionalProp'
import { hasGoalSurface } from '~/stores/chatGoal'
import { tabDisplayLabel } from '~/stores/tab.helpers'

/** The goal surface of a root agent, or undefined when the agent has no goal and cannot set one. */
export function goalSurfaceOf(
  rootId: string,
  root: AgentTab | undefined,
  state: {
    current: GoalSurface['current'] | undefined
    progress: GoalSurface['progress']
    actions: GoalSurface['actions']
    /** Absent for a host where the goal is read-only. */
    onAction: GoalSurface['onAction'] | undefined
  },
): GoalSurface | undefined {
  const surface: GoalSurface = {
    agentId: rootId,
    agentTitle: root && tabDisplayLabel(root),
    workerId: root?.workerId,
    ...(pluginFor(root?.agentProvider)?.session?.goalStatusUnconfirmed ? { statusUnconfirmed: true as const } : {}),
    ...optionalProp('current', state.current),
    progress: state.progress,
    actions: state.actions,
    ...optionalProp('onAction', state.onAction),
  }
  return hasGoalSurface(surface) ? surface : undefined
}
