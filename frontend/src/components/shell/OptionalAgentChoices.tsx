import type { Component } from 'solid-js'
import type { AgentChoices } from './agentChoices'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import { createMemo } from 'solid-js'
import { AxisChipTrigger } from '~/components/chat/composer/AxisChipTrigger'
import { SelectMenu } from '~/components/common/SelectMenu'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { effortOptions, NOT_SET, permissionOptions, withAgentAndModel } from './agentChoices'
import { LauncherModelPicker } from './LauncherModelPicker'
import * as styles from './OptionalAgentChoices.css'

const NO_AGENT = 'Choose an agent first.'

interface ChoiceChipProps {
  label: string
  options: SelectMenuOption[]
  value: string
  onChange: (value: string) => void
  /** Why the user cannot make this choice now. */
  off?: string | undefined
  testId: string
}

/** The chip of one setting of the launcher, for a setting that can have no value. */
const ChoiceChip: Component<ChoiceChipProps> = (props) => {
  const text = () => {
    const selected = props.options.find(({ value }) => value === props.value)
    return selected?.tag
      ? `${selected.label} (${selected.tag})`
      : selected?.label ?? props.value
  }
  const labeled = () => `${props.label}: ${text()}`
  return (
    <SelectMenu
      options={props.options}
      value={props.value}
      ariaLabel={props.label}
      emptyLabel={NOT_SET}
      matchTriggerWidth={false}
      disabled={props.off !== undefined}
      data-testid={props.testId}
      optionTestIdPrefix={props.testId}
      onChange={props.onChange}
      trigger={triggerProps => (
        <AxisChipTrigger
          triggerProps={triggerProps}
          // "Not set" alone does not say what is not set.
          text={props.value === ''
            ? labeled()
            : text()}
          tooltip={props.off ?? labeled()}
          ariaLabel={props.off
            ? `${labeled()}. ${props.off}`
            : labeled()}
          mutable
          disabled={props.off !== undefined}
          size="bar"
          testId={`${props.testId}-trigger`}
        />
      )}
    />
  )
}

export interface OptionalAgentChoicesProps {
  legend: string
  choices: AgentChoices
  onChange: (choices: AgentChoices) => void
  /** The machine whose agents and models the menus offer. */
  workerId: () => string
  disabled?: boolean | undefined
}

/**
 * The controls of the launcher for the agent, the model, the effort, and the permissions, for a form that can leave
 * each one open. The launcher hides a mode with the default value. Here each choice always shows, because "Not set"
 * differs from the default. A choice changes nothing that the launcher remembers.
 */
export const OptionalAgentChoices: Component<OptionalAgentChoicesProps> = (props) => {
  const machine = useAvailableProviders(() => props.workerId())
  const catalogOf = (provider: AgentProvider) => machine.records()?.find(record => record.provider === provider)
  const catalog = createMemo(() => catalogOf(props.choices.provider))
  const noAgent = () => props.choices.provider === AgentProvider.UNSPECIFIED
  const select = (provider: AgentProvider, model: string) =>
    props.onChange(withAgentAndModel(props.choices, catalogOf(provider), provider, model))

  return (
    <fieldset class={styles.group} disabled={props.disabled}>
      <legend class={styles.legend}>{props.legend}</legend>
      <div class={styles.row}>
        <LauncherModelPicker
          provider={() => (noAgent()
            ? undefined
            : props.choices.provider)}
          modelId={() => props.choices.model}
          catalogs={() => machine.records() ?? []}
          availableProviders={machine.providers}
          loading={machine.loading()}
          onRefresh={() => void machine.refreshWithCatalogs()}
          refreshingProvider={machine.refreshingProvider}
          onRefreshProviderCatalog={provider => void machine.refreshProviderCatalog(provider)}
          workerId={() => props.workerId() || undefined}
          onSelect={(provider, model) => select(provider, model ?? '')}
          onClear={() => select(AgentProvider.UNSPECIFIED, '')}
        />
        <ChoiceChip
          label="Effort"
          options={effortOptions(catalog(), props.choices)}
          value={props.choices.effort}
          off={noAgent()
            ? NO_AGENT
            : undefined}
          testId="agent-choice-effort"
          onChange={effort => props.onChange({ ...props.choices, effort })}
        />
        <ChoiceChip
          label="Permissions"
          options={permissionOptions(catalog(), props.choices)}
          value={props.choices.permissions}
          testId="agent-choice-permissions"
          onChange={permissions => props.onChange({ ...props.choices, permissions })}
        />
      </div>
    </fieldset>
  )
}
