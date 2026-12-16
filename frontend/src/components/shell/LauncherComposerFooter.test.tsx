import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentProvider,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
  PermissionPresetKind,
  PermissionPresetSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { LauncherComposerFooter, resolveFooterOverflowTier } from './LauncherComposerFooter'
import '~/components/chat/providers/claude/plugin'
import '~/components/chat/providers/goose/plugin'

function claudeOptionGroups() {
  return [
    create(AvailableOptionGroupSchema, {
      id: 'model',
      label: 'Model',
      defaultValue: 'opus',
      currentValue: 'opus',
      mutable: true,
      order: 1,
      options: [
        create(AvailableOptionSchema, { id: 'opus', name: 'Opus 4.6' }),
      ],
    }),
    create(AvailableOptionGroupSchema, {
      id: 'effort',
      label: 'Effort',
      defaultValue: '',
      currentValue: '',
      mutable: true,
      order: 2,
      options: [
        create(AvailableOptionSchema, { id: 'low', name: 'Low' }),
        create(AvailableOptionSchema, { id: 'high', name: 'High' }),
      ],
    }),
    create(AvailableOptionGroupSchema, {
      id: 'permissionMode',
      label: 'Permission Mode',
      defaultValue: 'default',
      currentValue: 'default',
      mutable: true,
      order: 3,
      options: [
        create(AvailableOptionSchema, { id: 'default', name: 'Default' }),
        create(AvailableOptionSchema, { id: 'plan', name: 'Plan' }),
        create(AvailableOptionSchema, { id: 'bypassPermissions', name: 'Bypass' }),
      ],
    }),
  ]
}

describe('LauncherComposerFooter', () => {
  beforeEach(() => {
    installControllableResizeObserver()
  })

  async function setWidth(el: HTMLElement, width: number) {
    vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({
      width,
      height: 40,
      top: 0,
      left: 0,
      right: width,
      bottom: 40,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })
    await triggerResizeObserverFor(el)
  }

  it('applies 4px hysteresis across all 4 overflow tiers without boundary flicker', () => {
    expect(resolveFooterOverflowTier(700, 0)).toBe(0)
    expect(resolveFooterOverflowTier(519, 0)).toBe(1)
    // Staying at 521 (+1px above 520, below 524 hysteresis) must remain Tier 1.
    expect(resolveFooterOverflowTier(521, 1)).toBe(1)
    expect(resolveFooterOverflowTier(524, 1)).toBe(0)

    expect(resolveFooterOverflowTier(419, 1)).toBe(2)
    expect(resolveFooterOverflowTier(422, 2)).toBe(2)
    expect(resolveFooterOverflowTier(424, 2)).toBe(1)

    expect(resolveFooterOverflowTier(349, 2)).toBe(3)
    expect(resolveFooterOverflowTier(352, 3)).toBe(3)
    expect(resolveFooterOverflowTier(354, 3)).toBe(2)
  })

  it('progressively collapses controls into [...] on narrow ResizeObserver widths while keeping them reachable', async () => {
    const groups = claudeOptionGroups()
    const presets = [
      create(PermissionPresetSchema, {
        kind: PermissionPresetKind.BYPASS,
        options: { permissionMode: 'bypassPermissions' },
      }),
    ]
    const catalog = create(AvailableAgentProviderSchema, {
      provider: AgentProvider.CLAUDE_CODE,
      optionGroups: groups,
      permissionPresets: presets,
    })
    const [hasContent, setHasContent] = createSignal(false)
    const [keepDraft, setKeepDraft] = createSignal(false)
    const onSubmit = vi.fn()
    const onApplyPreset = vi.fn()

    render(() => (
      <LauncherComposerFooter
        provider={() => AgentProvider.CLAUDE_CODE}
        modelPicker={{
          catalogs: () => [catalog],
          availableProviders: () => [AgentProvider.CLAUDE_CODE],
          onSelect: vi.fn(),
        }}
        optionGroups={() => groups}
        optionValues={() => ({ model: 'opus', permissionMode: 'default' })}
        permissionPresets={() => presets}
        onOptionChange={vi.fn()}
        onApplyPermissionPreset={onApplyPreset}
        showKeepDraft
        keepDraft={keepDraft()}
        onKeepDraftChange={setKeepDraft}
        hasContent={hasContent()}
        submitDisabled={false}
        submitting={false}
        sendHint="⌘↵"
        onSubmit={onSubmit}
      />
    ))

    const footer = screen.getByTestId('launcher-composer-footer')
    await setWidth(footer, 700)
    expect(footer).toHaveAttribute('data-overflow-tier', '0')
    expect(screen.getByTestId('launcher-effort-trigger')).toBeInTheDocument()
    expect(screen.getByTestId('launcher-mode-trigger')).toBeInTheDocument()
    expect(screen.getByTestId('launch-agent')).toHaveTextContent('Open without sending')
    expect(screen.getByTestId('launcher-keep-draft')).toHaveTextContent('Keep draft')
    const keepDraftCheckbox = screen.getByRole('checkbox', { name: 'Keep draft' })
    expect(keepDraftCheckbox).not.toBeChecked()
    fireEvent.click(keepDraftCheckbox)
    expect(keepDraftCheckbox).toBeChecked()
    expect(screen.getByTestId('launcher-keep-draft')).toHaveAttribute('data-checked', 'true')
    fireEvent.click(keepDraftCheckbox)
    expect(keepDraftCheckbox).not.toBeChecked()
    expect(screen.getByTestId('launcher-keep-draft')).toHaveAttribute('data-checked', 'false')
    fireEvent.click(keepDraftCheckbox)
    expect(keepDraftCheckbox).toBeChecked()
    expect(onSubmit).not.toHaveBeenCalled()

    // Morph primary button to Send when content exists.
    setHasContent(true)
    expect(screen.getByTestId('launch-agent')).toHaveTextContent('Send')

    // Tier 1 (480px): Keep draft collapses to checkbox + icon, shortcut hint hides, Mode moves into [...] while Effort stays inline.
    await setWidth(footer, 480)
    expect(footer).toHaveAttribute('data-overflow-tier', '1')
    expect(screen.getByTestId('launcher-keep-draft')).not.toHaveTextContent('Keep draft')
    expect(screen.getByRole('checkbox', { name: 'Keep draft' })).toBeChecked()
    const moreMenuTier1 = screen.getByTestId('launcher-more-options-menu')
    expect(moreMenuTier1.querySelector('[data-testid="launcher-mode-trigger"]')).not.toBeNull()
    expect(moreMenuTier1.querySelector('[data-testid="launcher-effort-trigger"]')).toBeNull()

    // Tier 2 (360px): Effort also moves into [...] menu, both still reachable inside the popover.
    await setWidth(footer, 360)
    expect(footer).toHaveAttribute('data-overflow-tier', '2')
    const moreMenu = screen.getByTestId('launcher-more-options-menu')
    expect(moreMenu.querySelector('[data-testid="launcher-effort-trigger"]')).not.toBeNull()
    expect(moreMenu.querySelector('[data-testid="launcher-mode-trigger"]')).not.toBeNull()

    // Permission preset button inside [...] works.
    fireEvent.click(screen.getByTestId(`launcher-preset-${PermissionPresetKind.BYPASS}`))
    expect(onApplyPreset).toHaveBeenCalledOnce()

    // Tier 3 (320px): Model chip becomes compact.
    await setWidth(footer, 320)
    expect(footer).toHaveAttribute('data-overflow-tier', '3')
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveAttribute('data-compact', 'true')
  })

  it('hides the mode chip inline when at defaultValue for providers without planMode and reveals it when overridden', async () => {
    const groups = [
      create(AvailableOptionGroupSchema, {
        id: 'model',
        label: 'Model',
        defaultValue: 'goose-default',
        currentValue: 'goose-default',
        mutable: true,
        order: 1,
        options: [
          create(AvailableOptionSchema, { id: 'goose-default', name: 'Goose Default' }),
        ],
      }),
      create(AvailableOptionGroupSchema, {
        id: 'permissionMode',
        label: 'Permission Mode',
        defaultValue: 'approve',
        currentValue: 'approve',
        mutable: true,
        order: 2,
        options: [
          create(AvailableOptionSchema, { id: 'approve', name: 'Approve' }),
          create(AvailableOptionSchema, { id: 'auto', name: 'Auto' }),
        ],
      }),
    ]
    const catalog = create(AvailableAgentProviderSchema, {
      provider: AgentProvider.GOOSE,
      optionGroups: groups,
    })
    const [values, setValues] = createSignal<Record<string, string>>({
      model: 'goose-default',
      permissionMode: 'approve',
    })

    render(() => (
      <LauncherComposerFooter
        provider={() => AgentProvider.GOOSE}
        modelPicker={{
          catalogs: () => [catalog],
          availableProviders: () => [AgentProvider.GOOSE],
          onSelect: vi.fn(),
        }}
        optionGroups={() => groups}
        optionValues={values}
        permissionPresets={() => []}
        onOptionChange={vi.fn()}
        onApplyPermissionPreset={vi.fn()}
        hasContent={false}
        submitDisabled={false}
        submitting={false}
        onSubmit={vi.fn()}
      />
    ))

    const footer = screen.getByTestId('launcher-composer-footer')
    await setWidth(footer, 700)
    const moreMenu = screen.getByTestId('launcher-more-options-menu')
    // At defaultValue ('approve'), permissionMode stays inside [...] rather than inline.
    expect(moreMenu.querySelector('[data-testid="launcher-mode-trigger"]')).not.toBeNull()

    // Overriding away from defaultValue surfaces the mode chip inline outside [...].
    setValues({ model: 'goose-default', permissionMode: 'auto' })
    expect(screen.queryByTestId('launcher-more-options-menu')).toBeNull()
    expect(screen.getByTestId('launcher-mode-trigger')).toBeInTheDocument()
  })

  it('marks only the highest-precedence active permission preset when two presets span separate axes', async () => {
    const groups = [
      create(AvailableOptionGroupSchema, {
        id: 'copilot_assisted_approval',
        label: 'Assisted Approval',
        mutable: true,
        currentValue: 'on',
        defaultValue: 'off',
        order: 1,
        options: [
          create(AvailableOptionSchema, { id: 'off', name: 'Off' }),
          create(AvailableOptionSchema, { id: 'on', name: 'On' }),
        ],
      }),
      create(AvailableOptionGroupSchema, {
        id: 'allow_all',
        label: 'Allow All',
        mutable: true,
        currentValue: 'on',
        defaultValue: 'off',
        order: 2,
        options: [
          create(AvailableOptionSchema, { id: 'off', name: 'Off' }),
          create(AvailableOptionSchema, { id: 'on', name: 'On' }),
        ],
      }),
    ]
    const presets = [
      create(PermissionPresetSchema, {
        kind: PermissionPresetKind.SMART,
        options: { copilot_assisted_approval: 'on' },
      }),
      create(PermissionPresetSchema, {
        kind: PermissionPresetKind.BYPASS,
        options: { allow_all: 'on' },
      }),
    ]
    render(() => (
      <LauncherComposerFooter
        provider={() => AgentProvider.GITHUB_COPILOT}
        modelPicker={{
          catalogs: () => [],
          availableProviders: () => [AgentProvider.GITHUB_COPILOT],
          onSelect: vi.fn(),
        }}
        optionGroups={() => groups}
        optionValues={() => ({ copilot_assisted_approval: 'on', allow_all: 'on' })}
        permissionPresets={() => presets}
        onOptionChange={vi.fn()}
        onApplyPermissionPreset={vi.fn()}
        hasContent={false}
        submitDisabled={false}
        submitting={false}
        onSubmit={vi.fn()}
      />
    ))

    expect(screen.getByTestId(`launcher-preset-${PermissionPresetKind.BYPASS}`)).toHaveAttribute('data-selected', 'true')
    expect(screen.getByTestId(`launcher-preset-${PermissionPresetKind.SMART}`)).not.toHaveAttribute('data-selected')
  })

  it('dismisses the more-options menu when selecting Smart permissions or Bypass permissions', () => {
    const groups = claudeOptionGroups()
    const presets = [
      create(PermissionPresetSchema, {
        kind: PermissionPresetKind.SMART,
        options: { permissionMode: 'default' },
      }),
      create(PermissionPresetSchema, {
        kind: PermissionPresetKind.BYPASS,
        options: { permissionMode: 'bypassPermissions' },
      }),
    ]
    const onApplyPreset = vi.fn()
    const onPickerClose = vi.fn()

    render(() => (
      <LauncherComposerFooter
        provider={() => AgentProvider.CLAUDE_CODE}
        modelPicker={{
          catalogs: () => [],
          availableProviders: () => [AgentProvider.CLAUDE_CODE],
          onSelect: vi.fn(),
        }}
        optionGroups={() => groups}
        optionValues={() => ({ model: 'opus', permissionMode: 'plan' })}
        permissionPresets={() => presets}
        onOptionChange={vi.fn()}
        onApplyPermissionPreset={onApplyPreset}
        hasContent={false}
        submitDisabled={false}
        submitting={false}
        onSubmit={vi.fn()}
        onPickerClose={onPickerClose}
      />
    ))

    const trigger = screen.getByTestId('launcher-more-options-trigger')
    const menu = screen.getByTestId('launcher-more-options-menu')

    for (const kind of [PermissionPresetKind.SMART, PermissionPresetKind.BYPASS]) {
      fireEvent.pointerDown(trigger)
      fireEvent.click(trigger)
      expect(menu.matches(':popover-open')).toBe(true)

      fireEvent.click(screen.getByTestId(`launcher-preset-${kind}`))
      expect(menu.matches(':popover-open')).toBe(false)
    }

    expect(onApplyPreset).toHaveBeenCalledTimes(2)
    expect(onPickerClose).toHaveBeenCalledTimes(2)
  })

  it('keeps the more-options menu open when interacting with collapsed settings chips inside it', async () => {
    const groups = claudeOptionGroups()
    const presets = [
      create(PermissionPresetSchema, {
        kind: PermissionPresetKind.BYPASS,
        options: { permissionMode: 'bypassPermissions' },
      }),
    ]
    const onPickerClose = vi.fn()

    render(() => (
      <LauncherComposerFooter
        provider={() => AgentProvider.CLAUDE_CODE}
        modelPicker={{
          catalogs: () => [],
          availableProviders: () => [AgentProvider.CLAUDE_CODE],
          onSelect: vi.fn(),
        }}
        optionGroups={() => groups}
        optionValues={() => ({ model: 'opus', permissionMode: 'default' })}
        permissionPresets={() => presets}
        onOptionChange={vi.fn()}
        onApplyPermissionPreset={vi.fn()}
        hasContent={false}
        submitDisabled={false}
        submitting={false}
        onSubmit={vi.fn()}
        onPickerClose={onPickerClose}
      />
    ))

    // Narrow to Tier 1 so Mode collapses into [...].
    await setWidth(screen.getByTestId('launcher-composer-footer'), 480)

    const trigger = screen.getByTestId('launcher-more-options-trigger')
    const menu = screen.getByTestId('launcher-more-options-menu')
    fireEvent.pointerDown(trigger)
    fireEvent.click(trigger)
    expect(menu.matches(':popover-open')).toBe(true)

    // Clicking the nested Settings chip trigger inside the div popover must not dismiss the outer menu.
    const modeTrigger = screen.getByTestId('launcher-mode-trigger')
    fireEvent.pointerDown(modeTrigger)
    fireEvent.click(modeTrigger)
    expect(menu.matches(':popover-open')).toBe(true)
    expect(onPickerClose).not.toHaveBeenCalled()
  })
})
