import type { Accessor } from 'solid-js'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import Bot from 'lucide-solid/icons/bot'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createMemo, For, Show } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { RefreshButton } from '~/components/common/RefreshButton'
import { sortAgentProvidersByName } from '~/lib/agentProviders'
import { clippedText, fieldTriggerChevron } from '~/styles/shared.css'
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

  return (
    <LabeledField
      label="Agent Provider"
      actions={props.onRefresh && (
        <RefreshButton onClick={() => props.onRefresh?.()} disabled={props.loading ?? false} title="Refresh available providers" />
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
        <DropdownMenu
          as="div"
          class={styles.menu}
          data-testid="agent-provider-selector-menu"
          trigger={triggerProps => (
            <button
              type="button"
              aria-label="Agent Provider"
              aria-expanded={triggerProps['aria-expanded']}
              ref={triggerProps.ref}
              onPointerDown={triggerProps.onPointerDown}
              onClick={triggerProps.onClick}
              class={styles.trigger}
              data-testid="agent-provider-selector-trigger"
            >
              <span class={styles.triggerValue}>
                <Show when={currentProvider()} fallback={<ClippedText text="Select an agent provider" />}>
                  {selection => (
                    <>
                      <AgentProviderIcon provider={selection()} size={16} />
                      <ClippedText text={agentProviderLabel(selection())} />
                    </>
                  )}
                </Show>
              </span>
              <Icon icon={ChevronDown} size="xs" class={fieldTriggerChevron} />
            </button>
          )}
        >
          <div role="menu" aria-label="Agent Provider">
            <For each={providers()}>
              {provider => (
                <DropdownMenuCheckableItem
                  kind="radio"
                  label={agentProviderLabel(provider)}
                  leading={<AgentProviderIcon provider={provider} size={16} />}
                  checked={provider === currentProvider()}
                  data-testid={`agent-provider-option-${provider}`}
                  onSelect={() => props.onChange(provider)}
                />
              )}
            </For>
          </div>
        </DropdownMenu>
      </Show>
    </LabeledField>
  )
}
