import type { Component, JSX } from 'solid-js'
import type { AvailableAgentProvider, RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import { For, Show } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { sourcePart } from '~/components/common/sourceLine.css'
import { agentLimitAndOptionsSummary, choicesOf, effortOptions, labelOf, modelLabel, permissionOptions } from '~/components/shell/agentChoices'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import * as styles from './memory.css'

export interface RoleAgentsSummaryListProps {
  agents: readonly RoleAgent[]
  catalogOf: (provider: AgentProvider) => AvailableAgentProvider | undefined
  /** Optional unavailability badge per agent row. */
  unavailableReason?: ((agent: RoleAgent, index: number) => string | undefined) | undefined
  listTestId?: string | undefined
  itemTestIdPrefix?: string | undefined
  emptyFallback?: JSX.Element
}

/** Render a numbered (or single) agent list for a role, showing its options and machine/system limits. */
export const RoleAgentsSummaryList: Component<RoleAgentsSummaryListProps> = (props) => {
  const numbered = () => props.agents.length >= 2

  const partsOf = (agent: RoleAgent): string[] => {
    const choices = choicesOf(agent)
    const catalog = props.catalogOf(choices.provider)
    const parts: string[] = []
    if (choices.provider !== AgentProvider.UNSPECIFIED)
      parts.push(agentProviderLabel(choices.provider))
    if (choices.model)
      parts.push(modelLabel(catalog, choices.model))
    if (choices.effort)
      parts.push(labelOf(effortOptions(catalog, choices), choices.effort))
    if (choices.permissions)
      parts.push(labelOf(permissionOptions(catalog, choices), choices.permissions))
    return parts
  }

  return (
    <Show
      when={props.agents.length > 0}
      fallback={props.emptyFallback ?? <span class={styles.muted}>The last choices of the launcher.</span>}
    >
      <ol class={styles.roleAgentList} data-testid={props.listTestId}>
        <For each={props.agents}>
          {(agent, index) => {
            const summary = () => agentLimitAndOptionsSummary(agent, props.catalogOf(agent.provider))
            const parts = () => partsOf(agent)
            const reason = () => props.unavailableReason?.(agent, index())
            return (
              <li
                class={styles.roleAgentItem}
                data-testid={props.itemTestIdPrefix ? `${props.itemTestIdPrefix}-${index()}` : undefined}
              >
                <div class={styles.roleAgentLine}>
                  <Show when={numbered()}>
                    <span class={styles.roleAgentIndex}>{index() + 1}</span>
                  </Show>
                  <div class={sourcePart}>
                    <Show when={agent.provider !== AgentProvider.UNSPECIFIED}>
                      <AgentProviderIcon provider={agent.provider} size={12} />
                    </Show>
                    <span>
                      <Show when={parts().length > 0} fallback="The last choices of the launcher">
                        {parts().join(' · ')}
                      </Show>
                    </span>
                  </div>
                  <Show when={reason()}>
                    {text => <span class={styles.roleAgentReason}>{text()}</span>}
                  </Show>
                </div>
                <Show when={summary()}>
                  {text => (
                    <p class={numbered() ? styles.roleAgentSubIndented : styles.roleAgentSub}>{text()}</p>
                  )}
                </Show>
              </li>
            )
          }}
        </For>
      </ol>
    </Show>
  )
}
