import type { Accessor, Component, Setter } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider, AvailableOption } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import Bot from 'lucide-solid/icons/bot'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { batch, createMemo, createSignal, createUniqueId, For, onCleanup, Show } from 'solid-js'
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
import { AvailableOptionSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { sortAgentProvidersByName } from '~/lib/agentProviders'
import {
  getRecentLauncherModels,
  MAX_RECENT_LAUNCHER_MODELS,
} from '~/lib/mruAgentProviders'
import { usageStore } from '~/stores/usage.store'
import { NOT_SET, offeredModel, UNAVAILABLE } from './agentChoices'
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

const NO_AGENT_LABEL = `Agent: ${NOT_SET}`
const NO_MODEL_LABEL = `Model: ${NOT_SET}`

function withTag(text: string, tag: string | undefined): string {
  return tag
    ? `${text} (${tag})`
    : text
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
  /**
   * Remove the agent. Its presence makes both choices optional: the menu offers "Not set" for the agent and for the
   * model, and a missing choice reads "Not set" in place of the default of the agent. An agent or a model that the
   * machine does not offer stays the choice, with the tag "unavailable".
   */
  onClear?: (() => void) | undefined
  /** When true (e.g., Fork copying history), provider is fixed while model selection remains available if offered. */
  disabled?: boolean | undefined
  compact?: boolean | undefined
  /** The trigger shows the model beside the icon of its agent, without the name of the agent. */
  modelOnly?: boolean | undefined
  /** Optional Worker ID to scope provider headroom badges to the selected Worker. */
  workerId?: Accessor<string | undefined> | undefined
  onClose?: (() => void) | undefined
}

interface ProviderSection {
  provider: AgentProvider
  label: string
  defaultModelId: string
  models: AvailableOption[]
  /** Set for an agent that is the present choice and that the machine does not offer. */
  tag: string | undefined
  /** The model that is the present choice and that the machine does not offer. The list of the models holds it also. */
  unavailableModelId: string | undefined
}

const ProviderModelSection: Component<{
  section: Accessor<ProviderSection>
  activeProvider: Accessor<AgentProvider | undefined>
  /** The model that the active provider starts with, and an empty text when the choice of the model is not set. */
  effectiveModelId: Accessor<string>
  optional: Accessor<boolean>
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
  const isActive = () => props.activeProvider() === provider()
  const effectiveModelId = createMemo(() => (isActive()
    ? props.effectiveModelId()
    : ''))
  const showNoModelRow = () => props.optional() && isExpanded() && !props.searching()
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
  const showRefreshBtn = () => Boolean(props.onRefreshProviderCatalog)
  const showHeaderActions = () => showExpandBtn() || showRefreshBtn()
  // The row "Model: Not set" has the mark when it stands below the header.
  const isProviderHeaderSelected = () => isActive() && props.section().models.length === 0 && !showNoModelRow()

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
          tag={props.section().tag}
          leading={<AgentProviderIcon provider={provider()} size={styles.PROVIDER_ICON_PX} />}
          detail={headroom()
            ? () => <UsageLauncherBadge provider={provider()} workerId={props.workerId?.()} headroom={headroom()} />
            : undefined}
          checked={isProviderHeaderSelected()}
          class={styles.providerHeader}
          highlight={props.query()}
          data-testid={`agent-provider-option-${provider()}`}
          // Not `mouseenter`, which comes also when the list appears or changes below a pointer that rests.
          onMouseMove={props.onHoverRow}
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
      <Show when={showNoModelRow()}>
        <DropdownMenuCheckableItem
          kind="radio"
          label={NO_MODEL_LABEL}
          checked={isActive() && effectiveModelId() === ''}
          class={styles.modelItem}
          data-testid={`launcher-no-model-${provider()}`}
          onMouseMove={props.onHoverRow}
          onSelect={() => props.onChoose(provider(), undefined)}
        />
      </Show>
      <For each={displayedModels()}>
        {(opt) => {
          const isSelected = () => effectiveModelId() === opt.id
          return (
            <DropdownMenuCheckableItem
              kind="radio"
              label={opt.name || opt.id}
              tag={opt.id === props.section().unavailableModelId
                ? UNAVAILABLE
                : opt.id === props.section().defaultModelId
                  ? 'default'
                  : undefined}
              highlight={props.query()}
              checked={isSelected()}
              class={styles.modelItem}
              data-testid={`launcher-model-option-${provider()}-${opt.id}`}
              onMouseMove={props.onHoverRow}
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
  const normalizedQuery = createMemo(() => query().trim().toLowerCase())
  const [menuOpen, setMenuOpen] = createSignal(false)
  const [expandedProviders, setExpandedProviders] = createSignal<ReadonlySet<AgentProvider>>(new Set())
  const [showAllModelsFor, setShowAllModelsFor] = createSignal<ReadonlySet<AgentProvider>>(new Set())
  const [recentVersion, setRecentVersion] = createSignal(0)
  const listId = createUniqueId()
  /** The ID of the highlighted row. The focus stays in the search field, so a screen reader needs it to read the row. */
  const [highlightedId, setHighlightedId] = createSignal<string>()
  let menuRef: HTMLElement | undefined
  let listRef: HTMLDivElement | undefined
  let searchInputRef: HTMLInputElement | undefined
  let highlightedEl: HTMLElement | undefined
  let focusRafId: number | undefined

  onCleanup(() => {
    if (focusRafId !== undefined)
      cancelAnimationFrame(focusRafId)
  })

  const setHighlightEl = (el: HTMLElement | undefined) => {
    if (highlightedEl === el)
      return
    highlightedEl?.removeAttribute('data-highlighted')
    highlightedEl = el
    if (el) {
      el.id ||= `${listId}-${el.dataset.testid}`
      el.setAttribute('data-highlighted', 'true')
      el.scrollIntoView?.({ block: 'nearest' })
    }
    setHighlightedId(el?.id)
  }
  const clearHighlight = () => setHighlightEl(undefined)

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
        // Without a search and without a highlighted row, Enter keeps the present choice.
        : ((normalizedQuery() === '' && rows.find(el => el.getAttribute('aria-checked') === 'true'))
          || (rows.find(el => el.getAttribute('data-testid')?.startsWith('launcher-model-option-')) ?? rows[0]))
      target?.click()
    }
  }

  const catalogByProvider = createMemo(() => {
    const map = new Map<AgentProvider, AvailableAgentProvider>()
    for (const record of props.catalogs())
      map.set(record.provider, record)
    return map
  })

  const optional = () => props.onClear !== undefined
  const activeProvider = () => props.provider()
  const activeModelGroup = createMemo(() => {
    const provider = activeProvider()
    return provider === undefined
      ? undefined
      : optionGroup(catalogByProvider().get(provider)?.optionGroups, OPTION_ID_MODEL)
  })
  const effectiveModelId = createMemo(() => {
    const group = activeModelGroup()
    const wanted = props.modelId() || (optional()
      ? ''
      : group?.currentValue || group?.defaultValue || '')
    return offeredModel(group?.options ?? [], wanted)?.id ?? wanted
  })
  /** Set only when the machine listed what it offers. Before that, nobody knows. */
  const unavailableAgent = createMemo(() => {
    const provider = activeProvider()
    const listed = props.availableProviders()
    return optional() && provider !== undefined && listed !== undefined && !listed.includes(provider)
  })
  const unavailableModelId = createMemo(() => {
    const models = activeModelGroup()?.options ?? []
    return optional() && models.length > 0 && effectiveModelId() !== '' && !models.some(({ id }) => id === effectiveModelId())
      ? effectiveModelId()
      : undefined
  })

  const visibleProviders = createMemo(() => {
    const fixed = props.provider()
    if (props.disabled) {
      return fixed !== undefined
        ? [fixed]
        : []
    }
    const listed = props.availableProviders()
    const offered = listed && listed.length > 0
      ? listed
      : props.catalogs().map(c => c.provider)
    return sortAgentProvidersByName(optional() && fixed !== undefined
      ? [...new Set([...offered, fixed])]
      : offered)
  })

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
      const offeredModels = modelGroup?.options ?? []
      const isActive = provider === activeProvider()
      // A choice that the machine does not offer stays in the list, also while the machine lists no models.
      const isExtra = isActive && optional() && effectiveModelId() !== '' && !offeredModels.some(({ id }) => id === effectiveModelId())
      const allModels = isExtra
        ? [...offeredModels, create(AvailableOptionSchema, { id: effectiveModelId() })]
        : offeredModels
      const models = !q || label.toLowerCase().includes(q)
        ? allModels
        : allModels.filter(m =>
            m.name.toLowerCase().includes(q) || m.id.toLowerCase().includes(q),
          )
      if (!q || label.toLowerCase().includes(q) || models.length > 0) {
        result.set(provider, {
          provider,
          label,
          defaultModelId: modelGroup?.defaultValue ?? '',
          models,
          tag: isActive && unavailableAgent()
            ? UNAVAILABLE
            : undefined,
          unavailableModelId: isActive
            ? unavailableModelId()
            : undefined,
        })
      }
    }
    return result
  })

  const activeProviderLabel = () => withTag(agentProviderLabel(activeProvider()!), unavailableAgent()
    ? UNAVAILABLE
    : undefined)
  const activeModelLabel = createMemo(() => {
    const models = activeModelGroup()?.options ?? []
    const id = effectiveModelId()
    if (optional() && id === '')
      return NO_MODEL_LABEL
    if (!optional() && models.length === 0)
      return ''
    return withTag(models.find(o => o.id === id)?.name || id, unavailableModelId() && UNAVAILABLE)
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
    if (props.onRefreshProviderCatalog && record)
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
    props.onSelect(provider, modelId)
    closeMenu()
  }
  const noAgentLabel = (fallback: string) => (optional()
    ? NO_AGENT_LABEL
    : fallback)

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
    if (activeProvider() === undefined)
      return noAgentLabel(emptyTriggerLabel())
    const model = activeModelLabel()
    return model
      ? `${activeProviderLabel()} · ${model}`
      : activeProviderLabel()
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
        <Show when={!props.modelOnly || !activeModelLabel()}>
          <span class={styles.triggerProvider}>{activeProviderLabel()}</span>
        </Show>
        <Show when={activeModelLabel() && !props.compact}>
          <Show when={!props.modelOnly}>
            <span class={styles.triggerSep}>·</span>
          </Show>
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
              {renderTriggerLabel(() => noAgentLabel(visibleProviders().length === 0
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
            'role': 'combobox',
            'aria-controls': listId,
            'aria-activedescendant': highlightedId,
            'aria-autocomplete': 'list',
            'aria-expanded': menuOpen(),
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
          id={listId}
          class={styles.list}
          role="menu"
          aria-label="Agent and model"
          listRef={(el) => { listRef = el }}
        >
          <Show when={menuOpen()}>
            <Show when={optional() && !normalizedQuery()}>
              <DropdownMenuCheckableItem
                kind="radio"
                label={NO_AGENT_LABEL}
                checked={activeProvider() === undefined}
                class={styles.providerHeader}
                data-testid="launcher-no-agent"
                onMouseMove={clearHighlight}
                onSelect={() => {
                  props.onClear?.()
                  closeMenu()
                }}
              />
            </Show>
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
                      const isSelected = () => activeProvider() === item.provider && effectiveModelId() === item.modelId
                      return (
                        <button
                          type="button"
                          role="menuitemradio"
                          aria-checked={isSelected()}
                          data-selected={isSelected()
                            ? 'true'
                            : undefined}
                          data-testid={`launcher-recent-model-${item.provider}-${item.modelId}`}
                          onMouseMove={clearHighlight}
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
                          effectiveModelId={effectiveModelId}
                          optional={optional}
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
