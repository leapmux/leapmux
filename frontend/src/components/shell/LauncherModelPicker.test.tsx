import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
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
import { getRecentLauncherModels, touchRecentLauncherModel } from '~/lib/mruAgentProviders'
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

  it('displays up to 3 recent models when unfiltered, hides them during a search, and records none itself', () => {
    const catalogs = makeCatalogs()
    const recent = [
      [AgentProvider.CODEX, 'o4-mini'],
      [AgentProvider.CODEX, 'gpt-5.4'],
      [AgentProvider.CLAUDE_CODE, 'opus'],
      [AgentProvider.CLAUDE_CODE, 'haiku'],
    ] as const

    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'haiku'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={vi.fn()}
      />
    ))

    // Initially no Recent section, and a choice alone does not make one. The launcher records it.
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    expect(screen.queryByTestId('launcher-recent-models')).toBeNull()
    fireEvent.click(screen.getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-haiku`))
    expect(getRecentLauncherModels()).toEqual([])

    for (const [provider, model] of recent)
      touchRecentLauncherModel(provider, model)
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    const rows = within(screen.getByTestId('launcher-recent-models')).getAllByRole('menuitemradio')
    expect(rows.map(row => row.textContent)).toEqual(['Claude Code·Haiku 4.5', 'Claude Code·Opus 4.6', 'Codex·GPT-5.4'])
    expect(rows[0]).toHaveAttribute('aria-checked', 'true')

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

  it('keeps the trigger openable so Refresh Agents and Models stays reachable when zero providers are available', () => {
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
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Agents and Models' }))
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
    expect(codexRefresh).toHaveAttribute('aria-label', 'Refresh Codex Models and Options')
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

    // The list appeared or moved below a pointer that rests.
    const other = screen.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-o4-mini`)
    fireEvent.mouseEnter(other)
    expect(gptRow).toHaveAttribute('data-highlighted', 'true')
    fireEvent.mouseMove(other)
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

  it('keeps the present choice when Enter follows no search and no arrow key', () => {
    const onSelect = vi.fn()
    const catalogs = makeCatalogs()
    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'haiku'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={onSelect}
      />
    ))
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.keyDown(screen.getByTestId('launcher-model-picker-search'), { key: 'Enter' })
    expect(onSelect).toHaveBeenCalledExactlyOnceWith(AgentProvider.CLAUDE_CODE, 'haiku')
  })

  it('tells a screen reader which row the arrow keys reached', () => {
    const catalogs = makeCatalogs()
    render(() => (
      <LauncherModelPicker
        provider={() => AgentProvider.CLAUDE_CODE}
        modelId={() => 'opus'}
        catalogs={() => catalogs}
        availableProviders={() => catalogs.map(c => c.provider)}
        onSelect={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    const search = screen.getByRole('combobox', { name: 'Search agent or model' })
    expect(search).toHaveAttribute('aria-controls', screen.getByRole('menu', { name: 'Agent and model' }).id)
    expect(search).not.toHaveAttribute('aria-activedescendant')
    const seen = new Set<string>()
    for (const row of [`agent-provider-option-${AgentProvider.CLAUDE_CODE}`, `launcher-model-option-${AgentProvider.CLAUDE_CODE}-opus`]) {
      fireEvent.keyDown(search, { key: 'ArrowDown' })
      const id = search.getAttribute('aria-activedescendant')!
      expect(document.getElementById(id)).toBe(screen.getByTestId(row))
      seen.add(id)
    }
    expect(seen.size).toBe(2)
    fireEvent.input(search, { target: { value: 'codex' } })
    expect(search).not.toHaveAttribute('aria-activedescendant')
  })

  describe('with optional choices', () => {
    function renderOptional(startProvider: AgentProvider | undefined, startModel: string, machineAnswered = true) {
      const [provider, setProvider] = createSignal(startProvider)
      const [modelId, setModelId] = createSignal(startModel)
      const catalogs = machineAnswered
        ? makeCatalogs()
        : []
      render(() => (
        <LauncherModelPicker
          provider={provider}
          modelId={modelId}
          catalogs={() => catalogs}
          availableProviders={() => (machineAnswered
            ? catalogs.map(c => c.provider)
            : undefined)}
          onRefresh={vi.fn()}
          onSelect={(p, m) => {
            setProvider(p)
            setModelId(m ?? '')
          }}
          onClear={() => {
            setProvider(undefined)
            setModelId('')
          }}
        />
      ))
      return { choice: () => [provider(), modelId()] }
    }
    const trigger = () => screen.getByTestId('launcher-model-picker-trigger')
    const open = () => fireEvent.click(trigger())
    const checked = () => screen.getAllByRole('menuitemradio').filter(row => row.getAttribute('aria-checked') === 'true').map(row => row.textContent)

    it('reads "Not set" in place of the default of the agent, and can clear each choice', () => {
      const { choice } = renderOptional(undefined, '')
      expect(trigger()).toHaveAccessibleName('Agent: Not set')
      open()
      expect(checked()).toEqual(['Agent: Not set'])
      fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`))
      expect(trigger()).toHaveAccessibleName('Claude Code · Model: Not set')
      open()
      expect(checked()).toEqual(['Model: Not set'])
      fireEvent.click(screen.getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-haiku`))
      expect(trigger()).toHaveAccessibleName('Claude Code · Haiku 4.5')
      open()
      expect(checked()).toEqual(['Haiku 4.5'])
      fireEvent.click(screen.getByRole('menuitemradio', { name: 'Model: Not set' }))
      expect(choice()).toEqual([AgentProvider.CLAUDE_CODE, ''])
      open()
      fireEvent.click(screen.getByRole('menuitemradio', { name: 'Agent: Not set' }))
      expect(choice()).toEqual([undefined, ''])
    })

    it('reaches "Not set" with the arrow keys, and hides it during a search', () => {
      const { choice } = renderOptional(AgentProvider.CLAUDE_CODE, 'opus')
      open()
      const search = screen.getByTestId('launcher-model-picker-search')
      const presses = (count: number) => {
        for (let i = 0; i < count; i++)
          fireEvent.keyDown(search, { key: 'ArrowDown' })
        return document.getElementById(search.getAttribute('aria-activedescendant')!)?.textContent
      }
      expect(presses(1)).toBe('Agent: Not set')
      expect(presses(2)).toBe('Model: Not set')
      fireEvent.keyDown(search, { key: 'Enter' })
      expect(choice()).toEqual([AgentProvider.CLAUDE_CODE, ''])
      open()
      fireEvent.input(search, { target: { value: 'o' } })
      expect(screen.queryByText(/Not set$/, { selector: '[role=menuitemradio] *' })).toBeNull()
    })

    it.each([
      ['an agent', AgentProvider.PI, 'big', 'Pi (unavailable) · big', ['big']],
      ['a model', AgentProvider.CLAUDE_CODE, 'opus-9', 'Claude Code · opus-9 (unavailable)', ['opus-9unavailable']],
    ])('keeps %s that the machine does not offer', (_, provider, model, name, marked) => {
      const { choice } = renderOptional(provider, model)
      expect(trigger()).toHaveAccessibleName(name)
      open()
      expect(checked()).toEqual(marked)
      fireEvent.keyDown(screen.getByTestId('launcher-model-picker-search'), { key: 'Enter' })
      expect(choice()).toEqual([provider, model])
    })

    it('shows the choice without a claim while nobody knows what the machine offers', () => {
      renderOptional(AgentProvider.PI, 'big', false)
      expect(trigger()).toHaveAccessibleName('Pi · big')
      open()
      expect(checked()).toEqual(['big'])
    })
  })
})
