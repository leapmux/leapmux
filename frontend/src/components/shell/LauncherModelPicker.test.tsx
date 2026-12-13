import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import {
  AgentProvider,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { LauncherModelPicker } from './LauncherModelPicker'

function makeCatalogs() {
  return [
    create(AvailableAgentProviderSchema, {
      provider: AgentProvider.CLAUDE_CODE,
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
      optionGroups: [],
    }),
  ]
}

describe('LauncherModelPicker', () => {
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
})
