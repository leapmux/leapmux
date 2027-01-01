import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { TargetAgentOption } from '~/stores/draftComments.store'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createMemo, Show } from 'solid-js'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { SelectMenu } from '~/components/common/SelectMenu'
import { StatusDot } from '~/components/common/StatusDot'
import { Tooltip } from '~/components/common/Tooltip'
import * as styles from './TargetAgentPicker.css'

/** What the picker shows of an agent. */
export type TargetAgentChoice = Pick<TargetAgentOption, 'agentId' | 'title' | 'agentProvider' | 'branchLabel' | 'workingDir' | 'isBusy'>

export interface TargetAgentPickerProps<Agent extends TargetAgentChoice = TargetAgentOption> {
  agents: readonly Agent[]
  /** The ID of the selected agent. */
  value: string | undefined
  onChange: (agentId: string) => void
  /** What the agent is for, in title case. It is the accessible name and the tooltip of the trigger. */
  label: string
  /** The word before the selected agent, such as "To:". */
  prefix: string
  /** Why an agent is a poor choice. The trigger shows a warning for the selected one. */
  warningFor?: ((agent: Agent) => string | undefined) | undefined
  emptyLabel: string
  /** Why the picker is disabled. It is the tooltip of the trigger. */
  disabledReason?: string | undefined
  disabled?: boolean | undefined
  /** The trigger leaves out the branch, for a host without the room. The menu still shows it. */
  hideBranch?: boolean | undefined
  testId?: string | undefined
}

export function TargetAgentPicker<Agent extends TargetAgentChoice>(props: TargetAgentPickerProps<Agent>) {
  const selected = createMemo(() => props.agents.find(agent => agent.agentId === props.value))
  const warning = createMemo(() => {
    const agent = selected()
    return agent && props.warningFor?.(agent)
  })

  const options = createMemo<SelectMenuOption[]>(() =>
    props.agents.map((agent) => {
      const warning = props.warningFor?.(agent)
      return {
        value: agent.agentId,
        label: agent.title,
        leading: () => (
          <span class={styles.optionLeading}>
            <StatusDot
              class={agent.isBusy ? styles.dotBusy : styles.dotReady}
              label={agent.isBusy ? 'Busy' : 'Ready'}
              status={agent.isBusy ? 'busy' : 'ready'}
            />
            <AgentProviderIcon provider={agent.agentProvider} size={14} />
          </span>
        ),
        ...(agent.branchLabel
          ? {
              detail: {
                text: () => agent.branchLabel,
                mono: true,
              },
            }
          : {}),
        ...(warning !== undefined
          ? { tooltip: warning }
          : {}),
        searchText: [agent.title, agent.branchLabel, agent.workingDir].filter(Boolean).join(' '),
      }
    }),
  )

  return (
    <SelectMenu
      variant="chip"
      ariaLabel={props.label}
      emptyLabel={props.emptyLabel}
      options={options()}
      value={selected()?.agentId ?? ''}
      onChange={id => props.onChange(id)}
      disabled={props.disabled || props.agents.length === 0}
      disabledReason={props.disabledReason}
      matchTriggerWidth={false}
      data-testid={props.testId ?? 'target-agent-picker'}
      triggerTestId={`${props.testId ?? 'target-agent-picker'}-trigger`}
      optionTestIdPrefix="target-agent-option"
      triggerContent={selected()
        ? () => (
            <Show when={selected()}>
              {target => (
                <span class={styles.triggerContent}>
                  <span class={styles.triggerPrefix}>{props.prefix}</span>
                  <StatusDot
                    class={target().isBusy ? styles.dotBusy : styles.dotReady}
                    label={target().isBusy ? 'Busy' : 'Ready'}
                    status={target().isBusy ? 'busy' : 'ready'}
                  />
                  <AgentProviderIcon provider={target().agentProvider} size={13} />
                  <span class={styles.triggerTitle}>
                    <ClippedText text={target().title} />
                  </span>
                  <Show when={!props.hideBranch && target().branchLabel}>
                    {branch => <ClippedText text={`· ${branch()}`} class={styles.triggerBranch} />}
                  </Show>
                  <Show when={warning()}>
                    {text => (
                      <Tooltip text={text()}>
                        <span class={styles.warningIcon} data-testid="target-agent-attachment-warning">
                          <Icon icon={TriangleExclamationPoint} size="xs" />
                        </span>
                      </Tooltip>
                    )}
                  </Show>
                </span>
              )}
            </Show>
          )
        : undefined}
    />
  )
}
