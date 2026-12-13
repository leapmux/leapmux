import type { Accessor, Component } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider, AvailableOption } from '~/generated/proto/leapmux/v1/agent_pb'
import Bot from 'lucide-solid/icons/bot'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { OPTION_ID_MODEL, optionGroup } from '~/components/chat/settingsGroups'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import { sortAgentProvidersByName } from '~/lib/agentProviders'
import {
  getRecentLauncherModels,
  MAX_RECENT_LAUNCHER_MODELS,
  touchRecentLauncherModel,
} from '~/lib/mruAgentProviders'
import * as styles from './LauncherModelPicker.css'

/** Max models shown per expanded provider before offering "Show all (N)". */
export const PROVIDER_MODEL_PREVIEW_LIMIT = 6

/**
 * Return up to `limit` models in catalog order while guaranteeing that both
 * `selectedId` and `defaultId` stay visible when present in the full list.
 */
export function selectPreviewModels(
  models: readonly AvailableOption[],
  selectedId: string,
  defaultId: string,
  limit = PROVIDER_MODEL_PREVIEW_LIMIT,
): AvailableOption[] {
  if (models.length <= limit)
    return [...models]
  const indices = new Set<number>()
  for (let i = 0; i < limit; i++)
    indices.add(i)
  const pin = (id: string) => {
    if (!id)
      return
    const idx = models.findIndex(m => m.id === id)
    if (idx < 0 || indices.has(idx))
      return
    // Evict the furthest non-pinned slot so total count stays capped at `limit`.
    const sorted = [...indices].sort((a, b) => b - a)
    for (const candidate of sorted) {
      const m = models[candidate]
      if (m && m.id !== selectedId && m.id !== defaultId) {
        indices.delete(candidate)
        break
      }
    }
    indices.add(idx)
  }
  pin(defaultId)
  pin(selectedId)
  return [...indices]
    .sort((a, b) => a - b)
    .map(i => models[i]!)
}

export interface LauncherModelPickerProps {
  provider: Accessor<AgentProvider | undefined>
  modelId: Accessor<string>
  catalogs: Accessor<readonly AvailableAgentProvider[]>
  availableProviders: Accessor<readonly AgentProvider[] | undefined>
  loading?: boolean | undefined
  onRefresh?: (() => void) | undefined
  refreshingProvider?: ((provider: AgentProvider) => boolean) | undefined
  onRefreshProviderCatalog?: ((provider: AgentProvider) => void) | undefined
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
  supportsCatalogRefresh: boolean
}

export const LauncherModelPicker: Component<LauncherModelPickerProps> = (props) => {
  const [query, setQuery] = createSignal('')
  const [menuOpen, setMenuOpen] = createSignal(false)
  const [expandedProviders, setExpandedProviders] = createSignal<ReadonlySet<AgentProvider>>(new Set())
  const [showAllModelsFor, setShowAllModelsFor] = createSignal<ReadonlySet<AgentProvider>>(new Set())
  const [recentVersion, setRecentVersion] = createSignal(0)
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
      const supportsCatalogRefresh = record?.supportsCatalogRefresh ?? false
      if (!q || label.toLowerCase().includes(q)) {
        result.set(provider, {
          provider,
          label,
          defaultModelId,
          models: allModels,
          supportsCatalogRefresh,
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
            supportsCatalogRefresh,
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
    if (props.onRefreshProviderCatalog && record?.supportsCatalogRefresh)
      return false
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
    if (modelId) {
      touchRecentLauncherModel(provider, modelId)
      setRecentVersion(v => v + 1)
    }
    props.onSelect(provider, modelId)
    closeMenu()
  }

  const toggleProviderExpanded = (provider: AgentProvider) => {
    setExpandedProviders((prev) => {
      const next = new Set(prev)
      if (next.has(provider))
        next.delete(provider)
      else
        next.add(provider)
      return next
    })
  }

  const toggleShowAllModels = (provider: AgentProvider) => {
    setShowAllModelsFor((prev) => {
      const next = new Set(prev)
      if (next.has(provider))
        next.delete(provider)
      else
        next.add(provider)
      return next
    })
  }

  const recentItems = createMemo(() => {
    void recentVersion()
    if (props.disabled || normalizedQuery() || !menuOpen())
      return []
    const visibleSet = new Set(visibleProviders())
    const catalogs = catalogByProvider()
    const items: { provider: AgentProvider, providerLabel: string, modelId: string, modelLabel: string }[] = []
    for (const entry of getRecentLauncherModels()) {
      if (items.length >= MAX_RECENT_LAUNCHER_MODELS)
        break
      if (!visibleSet.has(entry.provider))
        continue
      const record = catalogs.get(entry.provider)
      const modelGroup = optionGroup(record?.optionGroups, OPTION_ID_MODEL)
      const opt = modelGroup?.options.find(o => o.id === entry.modelId)
      if (!opt)
        continue
      items.push({
        provider: entry.provider,
        providerLabel: agentProviderLabel(entry.provider),
        modelId: entry.modelId,
        modelLabel: opt.name || opt.id,
      })
    }
    return items
  })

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
            const active = activeProvider()
            setExpandedProviders(new Set(active !== undefined
              ? [active]
              : []))
            setShowAllModelsFor(new Set<AgentProvider>())
            setRecentVersion(v => v + 1)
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
              <Show when={recentItems().length > 0}>
                <div class={styles.recentSection} data-testid="launcher-recent-models">
                  <div class={styles.sectionLabel}>Recent</div>
                  <For each={recentItems()}>
                    {(item) => {
                      const isSelected = () =>
                        activeProvider() === item.provider
                        && (props.modelId() || optionGroup(catalogByProvider().get(item.provider)?.optionGroups, OPTION_ID_MODEL)?.defaultValue || '') === item.modelId
                      return (
                        <button
                          type="button"
                          role="menuitemradio"
                          aria-checked={isSelected()}
                          class={styles.recentItem}
                          data-testid={`launcher-recent-model-${item.provider}-${item.modelId}`}
                          data-selected={isSelected()
                            ? 'true'
                            : undefined}
                          onClick={() => choose(item.provider, item.modelId)}
                        >
                          <span class={styles.recentItemLeft}>
                            <AgentProviderIcon provider={item.provider} size={styles.PROVIDER_ICON_PX} />
                            <span class={styles.recentItemText}>
                              <span class={styles.recentProvider}>{item.providerLabel}</span>
                              <span class={styles.triggerSep}>·</span>
                              <span class={styles.recentModel}>{item.modelLabel}</span>
                            </span>
                          </span>
                          <Show when={isSelected()}>
                            <Icon icon={Check} size="xs" class={styles.checkIcon} />
                          </Show>
                        </button>
                      )
                    }}
                  </For>
                </div>
              </Show>
              <For each={visibleProviders()}>
                {(provider) => {
                  const section = () => matchedModelsByProvider().get(provider)
                  return (
                    <Show when={section()}>
                      {(sec) => {
                        const searching = () => normalizedQuery().length > 0
                        const isExpanded = () =>
                          searching()
                          || visibleProviders().length === 1
                          || expandedProviders().has(provider)
                        const showingAll = () => searching() || showAllModelsFor().has(provider)
                        const activeModelForProvider = () => (activeProvider() === provider
                          ? (props.modelId() || sec().defaultModelId)
                          : '')
                        const displayedModels = createMemo(() => {
                          if (!isExpanded())
                            return []
                          if (showingAll())
                            return sec().models
                          return selectPreviewModels(
                            sec().models,
                            activeModelForProvider(),
                            sec().defaultModelId,
                            PROVIDER_MODEL_PREVIEW_LIMIT,
                          )
                        })
                        const hasOverflow = () =>
                          isExpanded()
                          && !searching()
                          && sec().models.length > PROVIDER_MODEL_PREVIEW_LIMIT
                        const isRefreshing = () => props.refreshingProvider?.(provider) ?? false
                        const showExpandBtn = () => !searching() && sec().models.length > 0 && visibleProviders().length > 1
                        const showRefreshBtn = () => Boolean(props.onRefreshProviderCatalog) && sec().supportsCatalogRefresh
                        const showHeaderActions = () => showExpandBtn() || showRefreshBtn()

                        return (
                          <div class={styles.providerGroup}>
                            <div
                              class={styles.providerHeaderRow}
                              data-expanded={isExpanded()
                                ? 'true'
                                : undefined}
                            >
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
                                  <AgentProviderIcon provider={provider} size={styles.PROVIDER_ICON_PX} />
                                  <span>{sec().label}</span>
                                </span>
                                <Show when={activeProvider() === provider && sec().models.length === 0}>
                                  <Icon icon={Check} size="xs" class={styles.checkIcon} />
                                </Show>
                              </button>
                              <Show when={showHeaderActions()}>
                                <div class={styles.providerHeaderActions}>
                                  <Show when={showExpandBtn()}>
                                    <button
                                      type="button"
                                      class={styles.providerExpandBtn}
                                      data-testid={`launcher-provider-toggle-${provider}`}
                                      aria-expanded={isExpanded()
                                        ? 'true'
                                        : 'false'}
                                      aria-label={isExpanded()
                                        ? `Collapse ${sec().label} models`
                                        : `Expand ${sec().label} models`}
                                      onClick={(e) => {
                                        e.stopPropagation()
                                        toggleProviderExpanded(provider)
                                      }}
                                    >
                                      <span>{sec().models.length}</span>
                                      <Icon
                                        icon={isExpanded()
                                          ? ChevronDown
                                          : ChevronRight}
                                        size="xs"
                                      />
                                    </button>
                                  </Show>
                                  <Show when={showRefreshBtn()}>
                                    <RefreshButton
                                      size="sm"
                                      iconSize="xs"
                                      class={styles.providerRefreshBtn}
                                      loading={isRefreshing()}
                                      data-testid={`launcher-provider-refresh-${provider}`}
                                      title={isRefreshing()
                                        ? `Refreshing ${sec().label} models…`
                                        : `Refresh ${sec().label} models and options`}
                                      onClick={(e) => {
                                        e.stopPropagation()
                                        if (!expandedProviders().has(provider)) {
                                          setExpandedProviders((prev) => {
                                            const next = new Set(prev)
                                            next.add(provider)
                                            return next
                                          })
                                        }
                                        props.onRefreshProviderCatalog?.(provider)
                                      }}
                                    />
                                  </Show>
                                </div>
                              </Show>
                            </div>
                            <For each={displayedModels()}>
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
                            <Show when={hasOverflow()}>
                              <button
                                type="button"
                                class={styles.showMoreBtn}
                                data-testid={`launcher-provider-show-all-${provider}`}
                                onClick={(e) => {
                                  e.stopPropagation()
                                  toggleShowAllModels(provider)
                                }}
                              >
                                {showingAll()
                                  ? 'Show fewer'
                                  : `Show all (${sec().models.length})`}
                              </button>
                            </Show>
                          </div>
                        )
                      }}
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
