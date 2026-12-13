import type { Accessor, Component } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider, AvailableOption } from '~/generated/proto/leapmux/v1/agent_pb'
import Bot from 'lucide-solid/icons/bot'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { OPTION_ID_MODEL, optionGroup } from '~/components/chat/settingsGroups'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import { sortAgentProvidersByName } from '~/lib/agentProviders'
import * as styles from './LauncherModelPicker.css'

export interface LauncherModelPickerProps {
  provider: Accessor<AgentProvider | undefined>
  modelId: Accessor<string>
  catalogs: Accessor<readonly AvailableAgentProvider[]>
  availableProviders: Accessor<readonly AgentProvider[] | undefined>
  loading?: boolean | undefined
  onRefresh?: (() => void) | undefined
  onSelect: (provider: AgentProvider, modelId: string | undefined) => void
  /** When true (e.g., Fork copying history), provider is fixed while model selection remains available if offered. */
  disabled?: boolean | undefined
  compact?: boolean | undefined
  onClose?: (() => void) | undefined
}

interface ProviderSection {
  provider: AgentProvider
  label: string
  defaultModelId: string
  models: AvailableOption[]
}

export const LauncherModelPicker: Component<LauncherModelPickerProps> = (props) => {
  const [query, setQuery] = createSignal('')
  const [menuOpen, setMenuOpen] = createSignal(false)
  let menuRef: HTMLElement | undefined
  let searchInputRef: HTMLInputElement | undefined

  const catalogByProvider = createMemo(() => {
    const map = new Map<AgentProvider, AvailableAgentProvider>()
    for (const record of props.catalogs())
      map.set(record.provider, record)
    return map
  })

  const visibleProviders = createMemo(() => {
    const fixed = props.provider()
    if (props.disabled) {
      return fixed !== undefined
        ? [fixed]
        : []
    }
    const listed = props.availableProviders()
    if (listed && listed.length > 0)
      return sortAgentProvidersByName(listed)
    const fromCatalogs = props.catalogs().map(c => c.provider)
    return sortAgentProvidersByName(fromCatalogs)
  })

  const normalizedQuery = createMemo(() => query().trim().toLowerCase())

  const matchedModelsByProvider = createMemo(() => {
    const q = normalizedQuery()
    const map = catalogByProvider()
    const result = new Map<AgentProvider, ProviderSection>()
    for (const provider of visibleProviders()) {
      const label = agentProviderLabel(provider)
      const record = map.get(provider)
      const modelGroup = optionGroup(record?.optionGroups, OPTION_ID_MODEL)
      const allModels = modelGroup?.options ?? []
      const defaultModelId = modelGroup?.defaultValue ?? ''
      if (!q || label.toLowerCase().includes(q)) {
        result.set(provider, {
          provider,
          label,
          defaultModelId,
          models: allModels,
        })
      }
      else {
        const matched = allModels.filter(m =>
          m.name.toLowerCase().includes(q) || m.id.toLowerCase().includes(q),
        )
        if (matched.length > 0) {
          result.set(provider, {
            provider,
            label,
            defaultModelId,
            models: matched,
          })
        }
      }
    }
    return result
  })

  const activeProvider = () => props.provider()
  const activeModelLabel = createMemo(() => {
    const p = activeProvider()
    if (p === undefined)
      return ''
    const record = catalogByProvider().get(p)
    const modelGroup = optionGroup(record?.optionGroups, OPTION_ID_MODEL)
    if (!modelGroup || modelGroup.options.length === 0)
      return ''
    const currentId = props.modelId() || modelGroup.currentValue || modelGroup.defaultValue
    if (!currentId)
      return ''
    const found = modelGroup.options.find(o => o.id === currentId)
    return found?.name || currentId
  })

  const isReadOnlyChip = createMemo(() => {
    if (visibleProviders().length === 0)
      return Boolean(props.disabled) || !props.onRefresh
    if (!props.disabled)
      return false
    const p = activeProvider()
    if (p === undefined)
      return true
    const record = catalogByProvider().get(p)
    const modelGroup = optionGroup(record?.optionGroups, OPTION_ID_MODEL)
    return !modelGroup || modelGroup.options.length === 0
  })

  const emptyTriggerLabel = () => {
    if (props.loading)
      return 'Checking agents…'
    return props.availableProviders() === undefined
      ? 'Agents unavailable'
      : 'No agents available'
  }

  const closeMenu = () => {
    try {
      menuRef?.hidePopover()
    }
    catch {
      // Already closed or not mounted in popover top layer.
    }
  }

  const choose = (provider: AgentProvider, modelId: string | undefined) => {
    props.onSelect(provider, modelId)
    closeMenu()
  }

  const tooltipText = () => {
    const p = activeProvider()
    if (p === undefined)
      return emptyTriggerLabel()
    const model = activeModelLabel()
    return model
      ? `${agentProviderLabel(p)} · ${model}`
      : agentProviderLabel(p)
  }

  const renderTriggerLabel = (fallbackText: () => string) => (
    <span class={styles.triggerLabel}>
      <Show
        when={activeProvider() !== undefined}
        fallback={(
          <>
            <Icon icon={Bot} size="xs" />
            <span class={styles.triggerProvider}>{fallbackText()}</span>
          </>
        )}
      >
        <AgentProviderIcon provider={activeProvider()!} size={14} />
        <span class={styles.triggerProvider}>{agentProviderLabel(activeProvider()!)}</span>
        <Show when={activeModelLabel() && !props.compact}>
          <span class={styles.triggerSep}>·</span>
          <span class={styles.triggerModel}>{activeModelLabel()}</span>
        </Show>
      </Show>
    </span>
  )

  return (
    <Show
      when={!isReadOnlyChip()}
      fallback={(
        <Tooltip text={tooltipText()}>
          <button
            type="button"
            class={styles.trigger}
            data-testid="launcher-model-picker-trigger"
            data-compact={props.compact ? 'true' : undefined}
            disabled
          >
            {renderTriggerLabel(emptyTriggerLabel)}
          </button>
        </Tooltip>
      )}
    >
      <DropdownMenu
        as="div"
        class={styles.menu}
        data-testid="launcher-model-picker-menu"
        popoverRef={(el) => { menuRef = el }}
        onToggle={(open) => {
          setMenuOpen(open)
          if (open) {
            setQuery('')
            queueMicrotask(() => searchInputRef?.focus())
          }
          else {
            setQuery('')
            props.onClose?.()
          }
        }}
        trigger={triggerProps => (
          <Tooltip text={tooltipText()}>
            <button
              type="button"
              class={styles.trigger}
              data-testid="launcher-model-picker-trigger"
              data-compact={props.compact ? 'true' : undefined}
              aria-label={tooltipText()}
              aria-expanded={triggerProps['aria-expanded']}
              ref={triggerProps.ref}
              onPointerDown={triggerProps.onPointerDown}
              onClick={triggerProps.onClick}
            >
              {renderTriggerLabel(() => (visibleProviders().length === 0
                ? emptyTriggerLabel()
                : 'Select agent'))}
              <Icon icon={ChevronDown} size="xs" class={styles.triggerChevron} />
            </button>
          </Tooltip>
        )}
      >
        <div class={styles.menuHeader}>
          <input
            ref={(el) => { searchInputRef = el }}
            type="text"
            class={styles.searchInput}
            placeholder="Search agent or model…"
            aria-label="Search agent or model"
            data-testid="launcher-model-picker-search"
            value={query()}
            onInput={e => setQuery(e.currentTarget.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.stopPropagation()
                closeMenu()
              }
            }}
          />
          <Show when={props.onRefresh}>
            <RefreshButton
              onClick={() => props.onRefresh?.()}
              disabled={props.loading ?? false}
              title="Refresh available providers"
            />
          </Show>
        </div>
        <div class={styles.list} role="menu" aria-label="Agent and model">
          <Show when={menuOpen()}>
            <Show
              when={matchedModelsByProvider().size > 0}
              fallback={(
                <div class={styles.empty}>
                  {visibleProviders().length === 0
                    ? emptyTriggerLabel()
                    : 'No matching agents or models'}
                </div>
              )}
            >
              <For each={visibleProviders()}>
                {(provider) => {
                  const section = () => matchedModelsByProvider().get(provider)
                  return (
                    <Show when={section()}>
                      {sec => (
                        <div class={styles.providerGroup}>
                          <button
                            type="button"
                            role="menuitemradio"
                            aria-checked={activeProvider() === provider && sec().models.length === 0}
                            class={styles.providerHeader}
                            data-testid={`agent-provider-option-${provider}`}
                            data-selected={activeProvider() === provider && sec().models.length === 0
                              ? 'true'
                              : undefined}
                            onClick={() => choose(provider, undefined)}
                          >
                            <span class={styles.providerHeaderLeft}>
                              <AgentProviderIcon provider={provider} size={15} />
                              <span>{sec().label}</span>
                            </span>
                            <Show when={activeProvider() === provider && sec().models.length === 0}>
                              <Icon icon={Check} size="xs" class={styles.checkIcon} />
                            </Show>
                          </button>
                          <For each={sec().models}>
                            {(opt) => {
                              const isSelected = () =>
                                activeProvider() === provider
                                && (props.modelId() || sec().defaultModelId) === opt.id
                              return (
                                <button
                                  type="button"
                                  role="menuitemradio"
                                  aria-checked={isSelected()}
                                  class={styles.modelItem}
                                  data-testid={`launcher-model-option-${provider}-${opt.id}`}
                                  data-selected={isSelected()
                                    ? 'true'
                                    : undefined}
                                  onClick={() => choose(provider, opt.id)}
                                >
                                  <span class={styles.modelItemName}>
                                    {opt.name || opt.id}
                                    <Show when={opt.id === sec().defaultModelId}>
                                      <span class={styles.modelDefaultTag}>default</span>
                                    </Show>
                                  </span>
                                  <Show when={isSelected()}>
                                    <Icon icon={Check} size="xs" class={styles.checkIcon} />
                                  </Show>
                                </button>
                              )
                            }}
                          </For>
                        </div>
                      )}
                    </Show>
                  )
                }}
              </For>
            </Show>
          </Show>
        </div>
      </DropdownMenu>
    </Show>
  )
}
