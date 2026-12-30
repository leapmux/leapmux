import type { Component } from 'solid-js'
import type { AgentChoices } from './agentChoices'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { createMemo } from 'solid-js'
import { AxisChipTrigger } from '~/components/chat/composer/AxisChipTrigger'
import { SelectMenu } from '~/components/common/SelectMenu'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { effortOptions, NOT_SET, permissionOptions, withAgentAndModel } from './agentChoices'
import { LauncherModelPicker } from './LauncherModelPicker'
import * as styles from './OptionalAgentChoices.css'

export const NO_AGENT = 'Choose an agent first.'

export interface ChoiceChipProps {
  label: string
  options: SelectMenuOption[]
  value: string
  onChange: (value: string) => void
  /** Why the user cannot make this choice now. */
  off?: string | undefined
  disabled?: boolean | undefined
  testId: string
}

/** The chip of one setting of the launcher, for a setting that can have no value. */
export const ChoiceChip: Component<ChoiceChipProps> = (props) => {
  const text = () => {
    const selected = props.options.find(({ value }) => value === props.value)
    return selected?.tag
      ? `${selected.label} (${selected.tag})`
      : selected?.label ?? props.value
  }
  const labeled = () => `${props.label}: ${text()}`
  const isDisabled = () => Boolean(props.disabled) || props.off !== undefined
  return (
    <SelectMenu
      options={props.options}
      value={props.value}
      ariaLabel={props.label}
      emptyLabel={NOT_SET}
      matchTriggerWidth={false}
      disabled={isDisabled()}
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
          disabled={isDisabled()}
          size="bar"
          testId={`${props.testId}-trigger`}
        />
      )}
    />
  )
}

export interface OptionalAgentChoicesProps {
  choices: AgentChoices
  onChange: (choices: AgentChoices) => void
  /** The machine whose agents and models the menus offer. */
  workerId: () => string
  /** Shared provider catalog handle owned by the dialog so rows do not duplicate RPCs. */
  machine: ReturnType<typeof useAvailableProviders>
  disabled?: boolean | undefined
  testIdPrefix?: string | undefined
}

/**
 * The controls of the launcher for the agent, the model, the effort, and the permissions, for a row in the Role dialog
 * where each choice can stay open ("Not set"). A choice changes nothing that the launcher remembers.
 */
export const OptionalAgentChoices: Component<OptionalAgentChoicesProps> = (props) => {
  const catalogOf = (provider: AgentProvider) => props.machine.records()?.find(record => record.provider === provider)
  const catalog = createMemo(() => catalogOf(props.choices.provider))
  const noAgent = () => props.choices.provider === AgentProvider.UNSPECIFIED
  const select = (provider: AgentProvider, model: string) =>
    props.onChange(withAgentAndModel(props.choices, catalogOf(provider), provider, model))
  const prefix = () => props.testIdPrefix ?? 'agent-choice'

  return (
    <div class={styles.chips}>
      <LauncherModelPicker
        provider={() => (noAgent()
          ? undefined
          : props.choices.provider)}
        modelId={() => props.choices.model}
        catalogs={() => props.machine.records() ?? []}
        availableProviders={props.machine.providers}
        loading={props.machine.loading()}
        onRefresh={() => void props.machine.refreshWithCatalogs()}
        refreshingProvider={props.machine.refreshingProvider}
        onRefreshProviderCatalog={provider => void props.machine.refreshProviderCatalog(provider)}
        workerId={() => props.workerId() || undefined}
        disabled={props.disabled}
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
        disabled={props.disabled}
        testId={`${prefix()}-effort`}
        onChange={effort => props.onChange({ ...props.choices, effort })}
      />
      <ChoiceChip
        label="Permissions"
        options={permissionOptions(catalog(), props.choices)}
        value={props.choices.permissions}
        disabled={props.disabled}
        testId={`${prefix()}-permissions`}
        onChange={permissions => props.onChange({ ...props.choices, permissions })}
      />
    </div>
  )
}
