import type { Accessor, Component, Setter } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider, AvailableOption } from '~/generated/proto/leapmux/v1/agent_pb'
import Bot from 'lucide-solid/icons/bot'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { batch, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { OPTION_ID_MODEL, optionGroup } from '~/components/chat/settingsGroups'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import {
  DropdownMenu,
  DropdownMenuCheckableItem,
  DropdownMenuEmpty,
  DropdownMenuHeader,
  DropdownMenuList,
  DropdownMenuSectionHeader,
} from '~/components/common/DropdownMenu'
import * as sharedMenuCss from '~/components/common/DropdownMenu.css'
import { Icon } from '~/components/common/Icon'
import { RefreshButton } from '~/components/common/RefreshButton'
import { MAX_DRAWN_OPTIONS } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { resolveProviderHeadroom, UsageLauncherBadge } from '~/components/usage/UsageLauncherBadge'
import { sortAgentProvidersByName } from '~/lib/agentProviders'
import {
  getRecentLauncherModels,
  MAX_RECENT_LAUNCHER_MODELS,
  touchRecentLauncherModel,
} from '~/lib/mruAgentProviders'
import { usageStore } from '~/stores/usage.store'
import * as styles from './LauncherModelPicker.css'

/** Max models shown per expanded provider before offering "Show All (N)". */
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
  if (limit <= 0)
    return []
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
    let evicted = false
    const sorted = [...indices].sort((a, b) => b - a)
    for (const candidate of sorted) {
      const m = models[candidate]
      if (m && m.id !== selectedId && m.id !== defaultId) {
        indices.delete(candidate)
        evicted = true
        break
      }
    }
    if (evicted || indices.size < limit)
      indices.add(idx)
  }
  pin(selectedId)
  pin(defaultId)
  return [...indices]
    .sort((a, b) => a - b)
    .map(i => models[i]!)
}

function toggleSetMember<T>(setter: Setter<ReadonlySet<T>>, value: T): void {
  setter((prev) => {
    const next = new Set(prev)
    if (next.has(value))
      next.delete(value)
    else
      next.add(value)
    return next
  })
}

function resolveEffectiveModelId(
  selectedModelId: string,
  currentValue: string | undefined,
  defaultValue: string | undefined,
): string {
  return selectedModelId || currentValue || defaultValue || ''
}

export interface LauncherModelPickerProps {
  provider: Accessor<AgentProvider | undefined>
  modelId: Accessor<string>
  catalogs: Accessor<readonly AvailableAgentProvider[]>
  availableProviders: Accessor<readonly AgentProvider[] | undefined>
  loading?: boolean | undefined
  /** Refresh the provider list and the catalog of each provider that the menu shows. */
  onRefresh?: (() => void) | undefined
  refreshingProvider?: ((provider: AgentProvider) => boolean) | undefined
  onRefreshProviderCatalog?: ((provider: AgentProvider) => void) | undefined
  onSelect: (provider: AgentProvider, modelId: string | undefined) => void
  /** When true (e.g., Fork copying history), provider is fixed while model selection remains available if offered. */
  disabled?: boolean | undefined
  compact?: boolean | undefined
  /** Optional Worker ID to scope provider headroom badges to the selected Worker. */
  workerId?: Accessor<string | undefined> | undefined
  onClose?: (() => void) | undefined
}

interface ProviderSection {
  provider: AgentProvider
  label: string
  currentModelId: string
  defaultModelId: string
  models: AvailableOption[]
  supportsCatalogRefresh: boolean
}

const ProviderModelSection: Component<{
  section: Accessor<ProviderSection>
  activeProvider: Accessor<AgentProvider | undefined>
  selectedModelId: Accessor<string>
  query: Accessor<string>
  searching: Accessor<boolean>
  singleProvider: Accessor<boolean>
  expandedProviders: Accessor<ReadonlySet<AgentProvider>>
  showAllModelsFor: Accessor<ReadonlySet<AgentProvider>>
  refreshingProvider?: ((provider: AgentProvider) => boolean) | undefined
  onRefreshProviderCatalog?: ((provider: AgentProvider) => void) | undefined
  onToggleExpand: (provider: AgentProvider) => void
  onEnsureExpanded: (provider: AgentProvider) => void
  onToggleShowAll: (provider: AgentProvider) => void
  onHoverRow: () => void
  onChoose: (provider: AgentProvider, modelId: string | undefined) => void
  workerId?: Accessor<string | undefined> | undefined
}> = (props) => {
  const provider = () => props.section().provider
  const headroom = createMemo(() =>
    resolveProviderHeadroom(
      usageStore,
      provider(),
      {
        workerId: props.workerId?.(),
      },
    ),
  )
  const isExpanded = createMemo(() =>
    props.searching()
    || props.singleProvider()
    || props.expandedProviders().has(provider()),
  )
  const showingAll = createMemo(() =>
    props.searching() || props.showAllModelsFor().has(provider()),
  )
  const effectiveModelId = createMemo(() => {
    const sec = props.section()
    return props.activeProvider() === sec.provider
      ? resolveEffectiveModelId(props.selectedModelId(), sec.currentModelId, sec.defaultModelId)
      : ''
  })
  const displayedModels = createMemo(() => {
    if (!isExpanded())
      return []
    const sec = props.section()
    if (showingAll()) {
      return sec.models.length > MAX_DRAWN_OPTIONS
        ? sec.models.slice(0, MAX_DRAWN_OPTIONS)
        : sec.models
    }
    return selectPreviewModels(
      sec.models,
      effectiveModelId(),
      sec.defaultModelId,
      PROVIDER_MODEL_PREVIEW_LIMIT,
    )
  })
  const hasOverflow = () =>
    isExpanded()
    && !props.searching()
    && props.section().models.length > PROVIDER_MODEL_PREVIEW_LIMIT
  const isRefreshing = () => props.refreshingProvider?.(provider()) ?? false
  const showExpandBtn = () => !props.searching() && props.section().models.length > 0 && !props.singleProvider()
  const showRefreshBtn = () => Boolean(props.onRefreshProviderCatalog) && props.section().supportsCatalogRefresh
  const showHeaderActions = () => showExpandBtn() || showRefreshBtn()
  const isProviderHeaderSelected = () => props.activeProvider() === provider() && props.section().models.length === 0

  return (
    <div class={styles.providerGroup}>
      <div
        class={styles.providerHeaderRow}
        data-expanded={isExpanded()
          ? 'true'
          : undefined}
      >
        <DropdownMenuCheckableItem
          kind="radio"
          label={props.section().label}
          leading={<AgentProviderIcon provider={provider()} size={styles.PROVIDER_ICON_PX} />}
          detail={headroom()
            ? () => <UsageLauncherBadge provider={provider()} workerId={props.workerId?.()} headroom={headroom()} />
            : undefined}
          checked={isProviderHeaderSelected()}
          class={styles.providerHeader}
          highlight={props.query()}
          data-testid={`agent-provider-option-${provider()}`}
          onMouseEnter={props.onHoverRow}
          onSelect={() => props.onChoose(provider(), undefined)}
        />
        <Show when={showHeaderActions()}>
          <div class={styles.providerHeaderActions}>
            <Show when={showExpandBtn()}>
              <button
                type="button"
                class={styles.providerExpandBtn}
                data-testid={`launcher-provider-toggle-${provider()}`}
                aria-expanded={isExpanded()
                  ? 'true'
                  : 'false'}
                aria-label={isExpanded()
                  ? `Collapse ${props.section().label} Models`
                  : `Expand ${props.section().label} Models`}
                onClick={(e) => {
                  e.stopPropagation()
                  props.onToggleExpand(provider())
                }}
              >
                <span>{props.section().models.length}</span>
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
                data-testid={`launcher-provider-refresh-${provider()}`}
                title={isRefreshing()
                  ? `Refreshing ${props.section().label} models…`
                  : `Refresh ${props.section().label} Models and Options`}
                onClick={(e) => {
                  e.stopPropagation()
                  props.onEnsureExpanded(provider())
                  props.onRefreshProviderCatalog?.(provider())
                }}
              />
            </Show>
          </div>
        </Show>
      </div>
      <For each={displayedModels()}>
        {(opt) => {
          const isSelected = () => effectiveModelId() === opt.id
          return (
            <DropdownMenuCheckableItem
              kind="radio"
              label={opt.name || opt.id}
              tag={opt.id === props.section().defaultModelId
                ? 'default'
                : undefined}
              highlight={props.query()}
              checked={isSelected()}
              class={styles.modelItem}
              data-testid={`launcher-model-option-${provider()}-${opt.id}`}
              onMouseEnter={props.onHoverRow}
              onSelect={() => props.onChoose(provider(), opt.id)}
            />
          )
        }}
      </For>
      <Show when={hasOverflow()}>
        <button
          type="button"
          class={styles.showMoreBtn}
          data-testid={`launcher-provider-show-all-${provider()}`}
          onClick={(e) => {
            e.stopPropagation()
            props.onToggleShowAll(provider())
          }}
        >
          {showingAll()
            ? 'Show Fewer'
            : `Show All (${props.section().models.length})`}
        </button>
      </Show>
    </div>
  )
}

export const LauncherModelPicker: Component<LauncherModelPickerProps> = (props) => {
  const [query, setQuery] = createSignal('')
  const [menuOpen, setMenuOpen] = createSignal(false)
  const [expandedProviders, setExpandedProviders] = createSignal<ReadonlySet<AgentProvider>>(new Set())
  const [showAllModelsFor, setShowAllModelsFor] = createSignal<ReadonlySet<AgentProvider>>(new Set())
  const [recentVersion, setRecentVersion] = createSignal(0)
  let menuRef: HTMLElement | undefined
  let listRef: HTMLDivElement | undefined
  let searchInputRef: HTMLInputElement | undefined
  let highlightedEl: HTMLElement | undefined
  let focusRafId: number | undefined

  onCleanup(() => {
    if (focusRafId !== undefined)
      cancelAnimationFrame(focusRafId)
  })

  const clearHighlight = () => {
    highlightedEl?.removeAttribute('data-highlighted')
    highlightedEl = undefined
  }

  const setHighlightEl = (el: HTMLElement | undefined) => {
    if (highlightedEl === el)
      return
    highlightedEl?.removeAttribute('data-highlighted')
    highlightedEl = el
    if (el) {
      el.setAttribute('data-highlighted', 'true')
      el.scrollIntoView?.({ block: 'nearest' })
    }
  }

  const radioRows = (): HTMLElement[] =>
    listRef
      ? [
          ...listRef.querySelectorAll<HTMLElement>('[role="menuitemradio"]:not(:disabled)'),
        ]
      : []

  const closeMenu = () => {
    try {
      menuRef?.hidePopover()
    }
    catch {
      // Already closed or not mounted in popover top layer.
    }
  }

  const handleSearchKeyDown = (e: KeyboardEvent) => {
    if (menuRef && !menuRef.matches(':popover-open'))
      return
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      closeMenu()
      return
    }
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      e.stopPropagation()
      const rows = radioRows()
      if (rows.length === 0)
        return
      const currentIdx = highlightedEl
        ? rows.indexOf(highlightedEl)
        : -1
      const nextIdx = e.key === 'ArrowDown'
        ? (currentIdx < 0
            ? 0
            : Math.min(currentIdx + 1, rows.length - 1))
        : (currentIdx < 0
            ? rows.length - 1
            : Math.max(currentIdx - 1, 0))
      setHighlightEl(rows[nextIdx])
      return
    }
    if (e.key === 'Enter') {
      e.preventDefault()
      e.stopPropagation()
      const rows = radioRows()
      if (rows.length === 0)
        return
      const target = (highlightedEl && rows.includes(highlightedEl))
        ? highlightedEl
        : (rows.find(el => el.getAttribute('data-testid')?.startsWith('launcher-model-option-')) ?? rows[0])
      target?.click()
    }
  }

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
    const result = new Map<AgentProvider, ProviderSection>()
    if (!menuOpen())
      return result
    const q = normalizedQuery()
    const map = catalogByProvider()
    for (const provider of visibleProviders()) {
      const label = agentProviderLabel(provider)
      const record = map.get(provider)
      const modelGroup = optionGroup(record?.optionGroups, OPTION_ID_MODEL)
      const allModels = modelGroup?.options ?? []
      const models = !q || label.toLowerCase().includes(q)
        ? allModels
        : allModels.filter(m =>
            m.name.toLowerCase().includes(q) || m.id.toLowerCase().includes(q),
          )
      if (!q || label.toLowerCase().includes(q) || models.length > 0) {
        result.set(provider, {
          provider,
          label,
          currentModelId: modelGroup?.currentValue ?? '',
          defaultModelId: modelGroup?.defaultValue ?? '',
          models,
          supportsCatalogRefresh: record?.supportsCatalogRefresh ?? false,
        })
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
    const currentId = resolveEffectiveModelId(props.modelId(), modelGroup.currentValue, modelGroup.defaultValue)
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

  const choose = (provider: AgentProvider, modelId: string | undefined) => {
    if (modelId)
      touchRecentLauncherModel(provider, modelId)
    props.onSelect(provider, modelId)
    closeMenu()
  }

  const toggleProviderExpanded = (provider: AgentProvider) => {
    clearHighlight()
    toggleSetMember(setExpandedProviders, provider)
  }
  const toggleShowAllModels = (provider: AgentProvider) => {
    clearHighlight()
    toggleSetMember(setShowAllModelsFor, provider)
  }
  const ensureProviderExpanded = (provider: AgentProvider) => {
    if (expandedProviders().has(provider))
      return
    setExpandedProviders((prev) => {
      const next = new Set(prev)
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
        structured
        class={styles.menu}
        data-testid="launcher-model-picker-menu"
        popoverRef={(el) => { menuRef = el }}
        onToggle={(open) => {
          clearHighlight()
          batch(() => {
            if (open) {
              setQuery('')
              const active = activeProvider()
              setExpandedProviders(new Set(active !== undefined
                ? [active]
                : []))
              setShowAllModelsFor(new Set<AgentProvider>())
              setRecentVersion(v => v + 1)
              setMenuOpen(true)
            }
            else {
              setMenuOpen(false)
              setQuery('')
            }
          })
          if (focusRafId !== undefined) {
            cancelAnimationFrame(focusRafId)
            focusRafId = undefined
          }
          if (open) {
            focusRafId = requestAnimationFrame(() => {
              focusRafId = undefined
              if (menuOpen() && menuRef?.matches(':popover-open'))
                searchInputRef?.focus()
            })
          }
          else {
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
                : 'Select Agent'))}
              <Icon icon={ChevronDown} size="xs" class={styles.triggerChevron} />
            </button>
          </Tooltip>
        )}
      >
        <DropdownMenuHeader
          search={{
            'value': query,
            'placeholder': 'Search agent or model…',
            'ariaLabel': 'Search agent or model',
            'data-testid': 'launcher-model-picker-search',
            'inputRef': (el) => { searchInputRef = el },
            'onInput': (val) => {
              clearHighlight()
              setQuery(val)
            },
            'onKeyDown': handleSearchKeyDown,
          }}
          actions={props.onRefresh && (
            <RefreshButton
              onClick={() => props.onRefresh?.()}
              loading={props.loading ?? false}
              title="Refresh Agents and Models"
            />
          )}
        />
        <DropdownMenuList
          class={styles.list}
          role="menu"
          aria-label="Agent and model"
          listRef={(el) => { listRef = el }}
        >
          <Show when={menuOpen()}>
            <Show
              when={matchedModelsByProvider().size > 0}
              fallback={(
                <DropdownMenuEmpty>
                  {visibleProviders().length === 0
                    ? emptyTriggerLabel()
                    : 'No matching agents or models'}
                </DropdownMenuEmpty>
              )}
            >
              <Show when={recentItems().length > 0}>
                <div class={styles.recentSection} data-testid="launcher-recent-models">
                  <DropdownMenuSectionHeader>Recent</DropdownMenuSectionHeader>
                  <For each={recentItems()}>
                    {(item) => {
                      const isSelected = () => {
                        if (activeProvider() !== item.provider)
                          return false
                        const mg = optionGroup(catalogByProvider().get(item.provider)?.optionGroups, OPTION_ID_MODEL)
                        return resolveEffectiveModelId(props.modelId(), mg?.currentValue, mg?.defaultValue) === item.modelId
                      }
                      return (
                        <button
                          type="button"
                          role="menuitemradio"
                          aria-checked={isSelected()}
                          data-selected={isSelected()
                            ? 'true'
                            : undefined}
                          data-testid={`launcher-recent-model-${item.provider}-${item.modelId}`}
                          onMouseEnter={clearHighlight}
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
                            <Icon icon={Check} size="xs" class={sharedMenuCss.checkIcon} aria-hidden="true" />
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
                      {sec => (
                        <ProviderModelSection
                          section={sec}
                          activeProvider={activeProvider}
                          selectedModelId={props.modelId}
                          query={query}
                          searching={() => normalizedQuery().length > 0}
                          singleProvider={() => visibleProviders().length === 1}
                          expandedProviders={expandedProviders}
                          showAllModelsFor={showAllModelsFor}
                          refreshingProvider={props.refreshingProvider}
                          onRefreshProviderCatalog={props.onRefreshProviderCatalog}
                          onToggleExpand={toggleProviderExpanded}
                          onEnsureExpanded={ensureProviderExpanded}
                          onToggleShowAll={toggleShowAllModels}
                          onHoverRow={clearHighlight}
                          onChoose={choose}
                          workerId={props.workerId}
                        />
                      )}
                    </Show>
                  )
                }}
              </For>
            </Show>
          </Show>
        </DropdownMenuList>
      </DropdownMenu>
    </Show>
  )
}
