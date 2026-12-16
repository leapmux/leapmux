import type { Accessor } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import Bot from 'lucide-solid/icons/bot'
import { createMemo, Show } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { RefreshButton } from '~/components/common/RefreshButton'
import { SelectMenu } from '~/components/common/SelectMenu'
import { sortAgentProvidersByName } from '~/lib/agentProviders'
import { clippedText } from '~/styles/shared.css'
import * as styles from './AgentProviderSelector.css'

interface AgentProviderSelectorProps {
  value: Accessor<AgentProvider | undefined>
  onChange: (provider: AgentProvider) => void
  availableProviders?: readonly AgentProvider[] | undefined
  loading?: boolean
  onRefresh?: () => void
}

export function AgentProviderSelector(props: AgentProviderSelectorProps) {
  const providers = createMemo(() => sortAgentProvidersByName(props.availableProviders ?? []))
  const currentProvider = createMemo(() => {
    const current = props.value()
    return current !== undefined && providers().includes(current)
      ? current
      : undefined
  })
  const emptyLabel = () => {
    if (props.loading)
      return 'Checking available agents…'
    return props.availableProviders === undefined
      ? 'Agent availability unknown'
      : 'No agents available'
  }
  const options = createMemo((): SelectMenuOption[] =>
    providers().map(provider => ({
      value: String(provider),
      label: agentProviderLabel(provider),
      leading: () => <AgentProviderIcon provider={provider} size={16} />,
    })),
  )

  return (
    <LabeledField
      label="Agent Provider"
      actions={props.onRefresh && (
        <RefreshButton onClick={() => props.onRefresh?.()} loading={props.loading ?? false} title="Refresh available providers" />
      )}
    >
      <Show
        when={providers().length}
        fallback={(
          <button
            type="button"
            class={`${styles.trigger} ${styles.triggerDisabled}`}
            aria-label="Agent Provider"
            disabled
            data-testid="agent-provider-selector-trigger"
          >
            <span class={styles.triggerValue}>
              <Icon icon={Bot} size="sm" />
              <span class={clippedText}>{emptyLabel()}</span>
            </span>
          </button>
        )}
      >
        <SelectMenu
          variant="field"
          ariaLabel="Agent Provider"
          value={currentProvider() !== undefined
            ? String(currentProvider())
            : ''}
          options={options()}
          emptyLabel={emptyLabel()}
          placeholder="Select an agent provider"
          triggerClass={styles.trigger}
          data-testid="agent-provider-selector-menu"
          triggerTestId="agent-provider-selector-trigger"
          optionTestIdPrefix="agent-provider-option"
          onChange={val => props.onChange(Number(val) as AgentProvider)}
        />
      </Show>
    </LabeledField>
  )
}
