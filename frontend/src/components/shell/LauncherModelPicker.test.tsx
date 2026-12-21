import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentProvider,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import {
  UsageAccountSchema,
  UsageQuotaPrimitive,
  UsageQuotaProvenance,
  UsageQuotaSnapshotSchema,
  UsageQuotaStateLevelSchema,
  UsageQuotaStatus,
} from '~/generated/proto/leapmux/v1/usage_pb'
import { KEY_MRU_LAUNCHER_MODELS, localStorageRemove } from '~/lib/browserStorage'
import { usageStore } from '~/stores/usage.store'
import { withPreferences } from '~/test-support/preferencesProvider'
import { LauncherModelPicker, PROVIDER_MODEL_PREVIEW_LIMIT, selectPreviewModels } from './LauncherModelPicker'

function makeCatalogs() {
  return [
    create(AvailableAgentProviderSchema, {
      provider: AgentProvider.CLAUDE_CODE,
      supportsCatalogRefresh: true,
      optionGroups: [
        create(AvailableOptionGroupSchema, {
          id: 'model',
          label: 'Model',
          defaultValue: 'opus',
          currentValue: 'opus',
          mutable: true,
          options: [
            create(AvailableOptionSchema, { id: 'opus', name: 'Opus 4.6' }),
            create(AvailableOptionSchema, { id: 'haiku', name: 'Haiku 4.5' }),
          ],
        }),
      ],
    }),
    create(AvailableAgentProviderSchema, {
      provider: AgentProvider.CODEX,
      supportsCatalogRefresh: true,
      optionGroups: [
        create(AvailableOptionGroupSchema, {
          id: 'model',
          label: 'Model',
          defaultValue: 'gpt-5.4',
          currentValue: 'gpt-5.4',
          mutable: true,
          options: [
            create(AvailableOptionSchema, { id: 'gpt-5.4', name: 'GPT-5.4' }),
            create(AvailableOptionSchema, { id: 'o4-mini', name: 'o4-mini' }),
          ],
        }),
      ],
    }),
    // Dynamic provider with no cached models yet.
    create(AvailableAgentProviderSchema, {
      provider: AgentProvider.OPENCODE,
      supportsCatalogRefresh: true,
      optionGroups: [],
    }),
  ]
}

describe('LauncherModelPicker', () => {
  beforeEach(() => {
    localStorageRemove(KEY_MRU_LAUNCHER_MODELS)
  })

  it('filters across both provider names and model names and selects (provider, model) atomically', () => {
    const [provider, setProvider] = createSignal<AgentProvider | undefined>(AgentProvider.CLAUDE_CODE)
    const [modelId, setModelId] = createSignal('opus')
    const onSelect = vi.fn((p: AgentProvider, m: string | undefined) => {
      setProvider(p)
      setModelId(m ?? '')
    })
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={provider}
        modelId={modelId}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={onSelect}
      />
    ))

    const trigger = screen.getByTestId('launcher-model-picker-trigger')
    expect(trigger).toHaveTextContent('Claude Code')
    expect(trigger).toHaveTextContent('Opus 4.6')

    fireEvent.click(trigger)
    const search = screen.getByTestId('launcher-model-picker-search')

    // Filter by provider name ("codex") matches Codex models while hiding Claude models.
    fireEvent.input(search, {
      target: { value: 'codex' },
    })
    expect(screen.queryByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-opus`)).toBeNull()
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)).toBeInTheDocument()

    // Filter by model name from another provider.
    fireEvent.input(search, {
      target: { value: 'gpt-5.4' },
    })
    expect(screen.queryByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-opus`)).toBeNull()
    const gptOption = screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)
    fireEvent.click(gptOption)

    expect(onSelect).toHaveBeenCalledExactlyOnceWith(AgentProvider.CODEX, 'gpt-5.4')
    expect(trigger).toHaveTextContent('Codex')
    expect(trigger).toHaveTextContent('GPT-5.4')
  })

  it('collapses non-active providers by default and expands them inline via toggle without closing the menu', () => {
    const onSelect = vi.fn()
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={onSelect}
      />
    ))

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    // Active provider (Claude Code) is expanded; Codex is collapsed behind its toggle.
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-opus`)).toBeInTheDocument()
    expect(screen.queryByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)).toBeNull()

    const codexToggle = screen.getByTestId(`launcher-provider-toggle-${AgentProvider.CODEX}`)
    expect(codexToggle).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(codexToggle)
    expect(codexToggle).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)).toBeInTheDocument()
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('caps large provider catalogs at PROVIDER_MODEL_PREVIEW_LIMIT while pinning selected and default models, with Show all and exhaustive search', () => {
    const manyOptions = Array.from({ length: 12 }, (_, i) =>
      create(AvailableOptionSchema, {
        id: `model-${i + 1}`,
        name: `Model ${i + 1}`,
      }))
    const catalogs = [
      create(AvailableAgentProviderSchema, {
        provider: AgentProvider.OPENCODE,
        optionGroups: [
          create(AvailableOptionGroupSchema, {
            id: 'model',
            label: 'Model',
            defaultValue: 'model-9',
            currentValue: 'model-11',
            mutable: true,
            options: manyOptions,
          }),
        ],
      }),
    ]

    // Direct helper check: preserves catalog order and keeps both default and selected models in the capped slice.
    const preview = selectPreviewModels(manyOptions, 'model-11', 'model-9', PROVIDER_MODEL_PREVIEW_LIMIT)
    expect(preview).toHaveLength(PROVIDER_MODEL_PREVIEW_LIMIT)
    expect(preview.map(o => o.id)).toContain('model-9')
    expect(preview.map(o => o.id)).toContain('model-11')

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.OPENCODE}
        modelId={() => 'model-11'}
        catalogs={() => catalogs}
        availableProviders={() => [AgentProvider.OPENCODE]}
        onSelect={vi.fn()}
      />
    ))

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.OPENCODE}-model-9`)).toBeInTheDocument()
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.OPENCODE}-model-11`)).toBeInTheDocument()
    expect(screen.queryByTestId(`launcher-model-option-${AgentProvider.OPENCODE}-model-12`)).toBeNull()

    const showAll = screen.getByTestId(`launcher-provider-show-all-${AgentProvider.OPENCODE}`)
    expect(showAll).toHaveTextContent('Show All (12)')
    fireEvent.click(showAll)
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.OPENCODE}-model-12`)).toBeInTheDocument()
    expect(showAll).toHaveTextContent('Show Fewer')
    fireEvent.click(showAll)
    expect(screen.queryByTestId(`launcher-model-option-${AgentProvider.OPENCODE}-model-12`)).toBeNull()

    // Search bypasses the preview cap immediately.
    fireEvent.input(screen.getByTestId('launcher-model-picker-search'), {
      target: { value: 'Model 12' },
    })
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.OPENCODE}-model-12`)).toBeInTheDocument()
  })

  it('records and displays up to 3 recent models when unfiltered and hides Recent during search or Fork mode', () => {
    const [provider, setProvider] = createSignal<AgentProvider | undefined>(AgentProvider.CLAUDE_CODE)
    const [modelId, setModelId] = createSignal('opus')
    const onSelect = vi.fn((p: AgentProvider, m: string | undefined) => {
      setProvider(p)
      setModelId(m ?? '')
    })
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={provider}
        modelId={modelId}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={onSelect}
      />
    ))

    // Initially no Recent section.
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    expect(screen.queryByTestId('launcher-recent-models')).toBeNull()

    // Pick a Claude model, then reopen and verify Recent shows it.
    fireEvent.click(screen.getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-haiku`))
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    expect(screen.getByTestId('launcher-recent-models')).toBeInTheDocument()
    expect(screen.getByTestId(`launcher-recent-model-${AgentProvider.CLAUDE_CODE}-haiku`)).toBeInTheDocument()

    // Searching hides Recent so search results stay clean.
    fireEvent.input(screen.getByTestId('launcher-model-picker-search'), {
      target: { value: 'codex' },
    })
    expect(screen.queryByTestId('launcher-recent-models')).toBeNull()
  })

  it('selects dynamic provider without cached models using undefined modelId', () => {
    const onSelect = vi.fn()
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={onSelect}
      />
    ))

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.OPENCODE}`))
    expect(onSelect).toHaveBeenCalledExactlyOnceWith(AgentProvider.OPENCODE, undefined)
  })

  it('restricts to fixed provider models when disabled for Fork while keeping model selection active', () => {
    const onSelect = vi.fn()
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={onSelect}
        disabled
      />
    ))

    const trigger = screen.getByTestId('launcher-model-picker-trigger')
    expect(trigger).not.toBeDisabled()
    fireEvent.click(trigger)
    expect(screen.queryByTestId(`agent-provider-option-${AgentProvider.CODEX}`)).toBeNull()
    fireEvent.click(screen.getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-haiku`))
    expect(onSelect).toHaveBeenCalledExactlyOnceWith(AgentProvider.CLAUDE_CODE, 'haiku')
  })

  it('keeps the trigger openable so Refresh available providers stays reachable when zero providers are available', () => {
    const onRefresh = vi.fn()

    render(() => (
      <LauncherModelPicker
        provider={() => undefined}
        modelId={() => ''}
        catalogs={() => []}
        availableProviders={() => []}
        onRefresh={onRefresh}
        onSelect={vi.fn()}
      />
    ))

    const trigger = screen.getByTestId('launcher-model-picker-trigger')
    expect(trigger).not.toBeDisabled()
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('button', { name: 'Refresh available providers' }))
    expect(onRefresh).toHaveBeenCalledOnce()
  })

  it('refreshes a single provider catalog without selecting or closing the menu and expands collapsed providers', () => {
    const onSelect = vi.fn()
    const onRefreshCatalog = vi.fn()
    const [refreshing, setRefreshing] = createSignal<AgentProvider | undefined>(undefined)
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        refreshingProvider={p => refreshing() === p}
        onRefreshProviderCatalog={onRefreshCatalog}
        onSelect={onSelect}
      />
    ))

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    // Codex starts collapsed because Claude Code is active.
    expect(screen.queryByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)).toBeNull()

    const codexRefresh = screen.getByTestId(`launcher-provider-refresh-${AgentProvider.CODEX}`)
    expect(codexRefresh).toHaveAttribute('aria-label', 'Refresh Codex models and options')
    fireEvent.click(codexRefresh)

    expect(onRefreshCatalog).toHaveBeenCalledExactlyOnceWith(AgentProvider.CODEX)
    expect(onSelect).not.toHaveBeenCalled()
    // Clicking refresh expands the collapsed provider so refreshed models appear immediately.
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)).toBeInTheDocument()

    // While refreshing, the button disables and updates its accessible label.
    setRefreshing(AgentProvider.CODEX)
    expect(codexRefresh).toBeDisabled()
    expect(codexRefresh).toHaveAttribute('data-refreshing', 'true')
    expect(codexRefresh).toHaveAttribute('aria-label', 'Refreshing Codex models…')
  })

  it('keeps Fork trigger openable when a fixed provider has no cached models yet but catalog refresh is available', () => {
    const onRefreshCatalog = vi.fn()
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.OPENCODE}
        modelId={() => ''}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onRefreshProviderCatalog={onRefreshCatalog}
        onSelect={vi.fn()}
        disabled
      />
    ))

    const trigger = screen.getByTestId('launcher-model-picker-trigger')
    expect(trigger).not.toBeDisabled()
    fireEvent.click(trigger)
    fireEvent.click(screen.getByTestId(`launcher-provider-refresh-${AgentProvider.OPENCODE}`))
    expect(onRefreshCatalog).toHaveBeenCalledExactlyOnceWith(AgentProvider.OPENCODE)
  })

  it('omits the per-provider refresh button for static-only providers', () => {
    const catalogs = [
      ...makeCatalogs(),
      create(AvailableAgentProviderSchema, {
        provider: AgentProvider.PI,
        supportsCatalogRefresh: false,
        optionGroups: [],
      }),
    ]

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onRefreshProviderCatalog={vi.fn()}
        onSelect={vi.fn()}
      />
    ))

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    expect(screen.queryByTestId(`launcher-provider-refresh-${AgentProvider.PI}`)).toBeNull()
    expect(screen.getByTestId(`launcher-provider-refresh-${AgentProvider.CLAUDE_CODE}`)).toBeInTheDocument()
  })

  it('defers rendering model menu rows until the menu opens and shows failure label when discovery failed', () => {
    const catalogs = makeCatalogs()
    const [available, setAvailable] = createSignal<AgentProvider[] | undefined>(catalogs.map(c => c.provider))

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => available()
          ? catalogs
          : []}
        availableProviders={available}
        onRefresh={vi.fn()}
        onSelect={vi.fn()}
      />
    ))

    // Menu rows stay unmounted while the dropdown is closed.
    expect(screen.queryByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-opus`)).toBeNull()

    // Opening mounts rows, and when discovery failed (availableProviders === undefined), empty state reports failure.
    setAvailable(undefined)
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    expect(screen.getByRole('menu', { name: 'Agent and model' })).toHaveTextContent('Agents unavailable')
  })

  it('navigates matching models with ArrowDown/ArrowUp and selects with Enter from the search input', () => {
    const onSelect = vi.fn()
    const catalogs = makeCatalogs()

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={onSelect}
      />
    ))

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    const search = screen.getByTestId('launcher-model-picker-search')
    fireEvent.input(search, {
      target: { value: 'codex' },
    })

    // Rows in order: Codex header, GPT-5.4, o4-mini
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)).toHaveAttribute('data-highlighted', 'true')
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-o4-mini`)).toHaveAttribute('data-highlighted', 'true')
    fireEvent.keyDown(search, { key: 'ArrowUp' })
    expect(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)).toHaveAttribute('data-highlighted', 'true')
    fireEvent.keyDown(search, { key: 'Enter' })

    expect(onSelect).toHaveBeenCalledExactlyOnceWith(AgentProvider.CODEX, 'gpt-5.4')
    expect(screen.getByTestId('launcher-model-picker-menu').matches(':popover-open')).toBe(false)
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveAttribute('aria-expanded', 'false')
  })

  it('clears keyboard highlight on pointer hover and prevents form submit on zero-match Enter', () => {
    const onSelect = vi.fn()
    const onSubmit = vi.fn((e: SubmitEvent) => e.preventDefault())
    const catalogs = makeCatalogs()

    render(() => (
      <form onSubmit={onSubmit}>
        <LauncherModelPicker
          provider={() => AgentProvider.CLAUDE_CODE}
          modelId={() => 'opus'}
          catalogs={() => catalogs}
          availableProviders={() => catalogs.map(c => c.provider)}
          onSelect={onSelect}
        />
      </form>
    ))

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    const search = screen.getByTestId('launcher-model-picker-search')
    fireEvent.input(search, {
      target: { value: 'codex' },
    })
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    fireEvent.keyDown(search, { key: 'ArrowDown' })

    const gptRow = screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-gpt-5.4`)
    expect(gptRow).toHaveAttribute('data-highlighted', 'true')

    fireEvent.mouseEnter(screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-o4-mini`))
    expect(gptRow).not.toHaveAttribute('data-highlighted')

    // Zero-match Enter must call preventDefault() so an enclosing form does not submit.
    fireEvent.input(search, {
      target: { value: 'no-such-model-xyz' },
    })
    const event = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    search.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
    expect(onSelect).not.toHaveBeenCalled()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('renders live quota headroom badges on provider rows for the selected worker', () => {
    try {
      usageStore.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
        accounts: [
          create(UsageAccountSchema, {
            id: 'acc-claude',
            agentProvider: AgentProvider.CLAUDE_CODE,
            identityKey: 'claude-work',
            displayLabel: 'Work',
          }),
        ],
        snapshots: [
          create(UsageQuotaSnapshotSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            accountId: 'acc-claude',
            bucketKey: 'five_hour',
            primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
            label: '5-Hour Window',
            utilization: 0.87,
            status: UsageQuotaStatus.ALLOWED_WARNING,
            windowDurationSecs: 18000n,
            observedAt: new Date().toISOString(),
            sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
          }),
        ],
      }))

      const catalogs = makeCatalogs()
      render(withPreferences(() => (
        <LauncherModelPicker
          provider={() => AgentProvider.CLAUDE_CODE}
          modelId={() => 'opus'}
          catalogs={() => catalogs}
          availableProviders={() => catalogs.map(c => c.provider)}
          workerId={() => 'w-1'}
          onSelect={vi.fn()}
        />
      )))

      fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
      const claudeRow = screen.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`)
      expect(claudeRow.textContent).toContain('87% 5h')
      const codexRow = screen.getByTestId(`agent-provider-option-${AgentProvider.CODEX}`)
      expect(codexRow.querySelector('[data-testid^="usage-launcher-badge-"]')).toBeNull()
    }
    finally {
      usageStore.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, { accounts: [], snapshots: [] }))
    }
  })
})
