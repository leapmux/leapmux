import type { AgentSettingsSnapshot } from './agentSettings'
import { describe, expect, it, vi } from 'vitest'
import { rememberNonPlanMode } from '~/components/chat/planModeToggle'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { claudeSettings, settingGroup } from '~/test-support/agentSettings'
import { getSettingCommandNames, searchAgentSettings, settingCommandLabel } from './agentSettings'
import '~/components/chat/providers'

function labels(settings: AgentSettingsSnapshot, query: string, search?: Parameters<typeof searchAgentSettings>[2]) {
  return searchAgentSettings(() => settings, query, search).map(entry => entry.label)
}

function applied(settings: AgentSettingsSnapshot, query: string, command?: string) {
  const applySetting = vi.fn()
  const entry = searchAgentSettings(() => ({ ...settings, applySetting }), query, { command })[0]
  entry?.apply?.()
  return { entry, applySetting }
}

const options = (...ids: string[]) => ids.map(id => ({ id, name: id }))

describe('getSettingCommandNames', () => {
  it('lists the commands of the mutable settings of a target', () => {
    expect(getSettingCommandNames(undefined)).toEqual([])
    expect(getSettingCommandNames(claudeSettings())).toEqual(['model', 'effort', 'plan', 'permissions'])
    expect(getSettingCommandNames(claudeSettings({ optionGroups: [], permissionPresets: undefined }))).toEqual([])
  })

  it.each([
    [AgentProvider.DEVIN, 'thought_level'],
    [AgentProvider.GROK_BUILD, 'reasoning_effort'],
  ])('maps the effort setting of provider %s from %s', (provider, id) => {
    const group = settingGroup({ id, label: 'Thinking', options: options('low', 'high'), observedValue: 'low' })
    const settings = claudeSettings({ provider, optionGroups: [group], permissionPresets: undefined })
    expect(getSettingCommandNames(settings)).toEqual(['effort'])
    expect(searchAgentSettings(() => settings, '')[0]?.currentLabel).toBe('low (configured)')
  })

  it.each([
    [AgentProvider.CODEX, 'collaboration_mode'],
    [AgentProvider.GITHUB_COPILOT, 'session_mode'],
    [AgentProvider.OPENCODE, 'primaryAgent'],
  ])('gives provider %s a mode command for %s', (provider, id) => {
    const settings = claudeSettings({ provider, optionGroups: [settingGroup({ id, label: 'Mode', options: options('first') })], permissionPresets: undefined })
    expect(getSettingCommandNames(settings)).toEqual(['mode'])
  })

  it('gives every other setting a unique kebab-case command in the order of the catalog', () => {
    const settings = claudeSettings({
      permissionPresets: undefined,
      optionGroups: [
        settingGroup({ id: 'service-tier', label: 'Tier 2', order: 9, options: options('b') }),
        settingGroup({ id: 'service_tier', label: 'Tier', order: 8, options: options('a') }),
        settingGroup({ id: 'emoji', label: 'Emoji style', order: 10, options: options('c') }),
        settingGroup({ id: 'empty', order: 1 }),
        settingGroup({ id: 'locked', order: 2, mutable: false, options: options('d') }),
      ],
    })
    expect(getSettingCommandNames(settings)).toEqual(['service-tier', 'service-tier-2', 'emoji-2'])
    expect(settingCommandLabel(settings, 'service-tier')).toBe('Tier')
    expect(settingCommandLabel(settings, 'absent')).toBeUndefined()
  })
})

describe('searchAgentSettings', () => {
  it('lists only the commands for an empty query', () => {
    expect(labels(claudeSettings(), '')).toEqual(['Switch Model…', 'Switch Effort…', 'Enter Plan Mode', 'Switch Permissions…'])
    expect(searchAgentSettings(() => claudeSettings(), '')[0]).toMatchObject({ detail: 'Switch model · Current: Claude Sonnet 5.6', apply: undefined })
    expect(searchAgentSettings(() => undefined, 'opus')).toEqual([])
  })

  it.each([
    ['xhigh', 'Effort: Extra High', { sets: { effort: 'xhigh' } }],
    ['opus', 'Model: Claude Opus 5.6', { sets: { model: 'opus' } }],
    ['model opus', 'Model: Claude Opus 5.6', { sets: { model: 'opus' } }],
    ['bypass', 'Permissions: Bypass permissions', { sets: { permissionMode: 'bypassPermissions' }, permissionPreset: 'bypass' }],
    ['smart', 'Permissions: Smart permissions', { sets: { permissionMode: 'auto' }, permissionPreset: 'smart' }],
    ['plan', 'Enter Plan Mode', { sets: { permissionMode: 'plan' } }],
  ])('applies the direct match for %s', (query, label, change) => {
    const { entry, applySetting } = applied(claudeSettings(), query)
    expect(entry?.label).toBe(label)
    expect(applySetting).toHaveBeenCalledExactlyOnceWith(change)
  })

  it('shows the option ID that matched and the settings that an option also changes', () => {
    expect(searchAgentSettings(() => claudeSettings(), 'xhigh')[0]).toMatchObject({ matchedId: 'xhigh', detail: 'xhigh', match: 'exact' })
    expect(searchAgentSettings(() => claudeSettings(), 'opus')[0]?.detail).toBe('Best for difficult work · Also sets Effort to High.')
  })

  it('never matches scattered letters, and reads descriptions only on request', () => {
    expect(labels(claudeSettings(), 'cldop')).toEqual([])
    expect(labels(claudeSettings(), 'difficult')).toEqual([])
    expect(labels(claudeSettings(), 'difficult', { descriptions: true })).toEqual(['Model: Claude Opus 5.6'])
    expect(labels(claudeSettings(), 'difficult', { command: 'model' })).toEqual(['Claude Opus 5.6'])
  })

  it('shows the command alone for its own name', () => {
    expect(labels(claudeSettings(), 'model')).toEqual(['Switch Model…'])
  })

  it('limits only the single options', () => {
    const models = Array.from({ length: 40 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}` }))
    const settings = claudeSettings({ optionGroups: [settingGroup({ id: 'model', label: 'Model', options: models })], permissionPresets: undefined })
    expect(labels(settings, 'm', { maxOptions: 12 })).toHaveLength(13)
    expect(labels(settings, '', { command: 'model', maxOptions: undefined })).toHaveLength(40)
  })

  it('lists each permission once and prefers the preset', () => {
    expect(labels(claudeSettings(), '', { command: 'permissions' })).toEqual(['Smart permissions', 'Bypass permissions', 'Default', 'Accept Edits', 'Plan'])
    expect(labels(claudeSettings(), 'skip all', { command: 'permissions' })).toEqual(['Bypass permissions'])
  })

  it('keeps an option that a preset with several settings contains', () => {
    const settings = claudeSettings({
      provider: AgentProvider.CODEX,
      optionGroups: [
        settingGroup({ id: 'approval_policy', label: 'Approval Policy', options: options('never', 'on-request') }),
        settingGroup({ id: 'permission_profile', label: 'Permission Profile', options: options('full', 'workspace') }),
      ],
      permissionPresets: { bypass: { sets: { approval_policy: 'never', permission_profile: 'full' } } },
    })
    expect(getSettingCommandNames(settings)).toEqual(['permissions', 'approval-policy', 'permission-profile'])
    expect(labels(settings, 'never').toSorted()).toEqual(['Approval Policy: never', 'Permissions: Bypass permissions'])
  })

  it('ranks the present value below an equal match and applies nothing for it', () => {
    const { entry, applySetting } = applied(claudeSettings(), 'sonnet')
    expect(entry?.isCurrent).toBe(true)
    expect(applySetting).not.toHaveBeenCalled()
    expect(labels(claudeSettings(), 'claude')).toEqual(['Model: Claude Opus 5.6', 'Model: Claude Sonnet 5.6'])
  })

  it('remembers the mode that Plan Mode replaces, on each path', () => {
    let mode = 'acceptEdits'
    const settings = (): AgentSettingsSnapshot => claudeSettings({
      targetId: 'agent:plan-round-trip',
      optionValues: { permissionMode: mode },
      applySetting: ({ sets }) => { mode = sets.permissionMode! },
    })
    searchAgentSettings(settings, 'plan', { command: 'permissions' })[0]!.apply!()
    expect(mode).toBe('plan')
    const exit = searchAgentSettings(settings, 'plan')[0]!
    expect(exit).toMatchObject({ label: 'Exit Plan Mode', detail: 'Exit Plan Mode (restore Accept Edits)' })
    exit.apply!()
    expect(mode).toBe('acceptEdits')
    // The row still says Exit, but the agent left Plan Mode already.
    exit.apply!()
    expect(mode).toBe('acceptEdits')
    expect(labels(settings(), '', { command: 'plan' })).toEqual(['Enter Plan Mode', 'Exit Plan Mode'])
  })

  it('restores the default when the catalog no longer has the remembered mode', () => {
    rememberNonPlanMode('agent:stale-mode', 'removed')
    const { applySetting } = applied(claudeSettings({ targetId: 'agent:stale-mode', optionValues: { permissionMode: 'plan' } }), 'plan')
    expect(applySetting).toHaveBeenCalledExactlyOnceWith({ sets: { permissionMode: 'default' } })
  })

  it('states why a setting is unavailable and applies nothing', () => {
    const busy = applied(claudeSettings({ disabledReason: 'Applying a settings change…' }), 'opus')
    expect(busy.entry?.disabledReason).toBe('Applying a settings change…')
    expect(busy.applySetting).not.toHaveBeenCalled()
    const locked = (readOnlyReason: string) => claudeSettings({ optionGroups: [settingGroup({ id: 'model', label: 'Model', mutable: false, readOnlyReason, options: options('one') })] })
    expect(applied(locked('Fixed at launch.'), 'one').entry?.disabledReason).toBe('Fixed at launch.')
    expect(applied(locked(''), 'one').entry?.disabledReason).toBe('This setting is controlled by the agent')
  })

  it.each<[string, Partial<AgentSettingsSnapshot> | undefined, string]>([
    ['an option left the catalog', { optionGroups: [settingGroup({ id: 'model', options: options('sonnet') })] }, 'opus'],
    ['the setting became read-only', { optionGroups: [settingGroup({ id: 'model', mutable: false, options: options('opus') })] }, 'opus'],
    ['another agent took the place', { targetId: 'agent:other' }, 'opus'],
    ['the preset changed', { permissionPresets: { bypass: { sets: { permissionMode: 'default' } } } }, 'bypass'],
    ['the target closed', undefined, 'opus'],
  ])('refuses a stale row when %s', (_case, change, query) => {
    const applySetting = vi.fn()
    const onFeedback = vi.fn()
    let live: AgentSettingsSnapshot | undefined = claudeSettings({ applySetting, onFeedback })
    const entry = searchAgentSettings(() => live, query)[0]!
    live = change && { ...live, ...change }
    entry.apply!()
    expect(applySetting).not.toHaveBeenCalled()
    expect(onFeedback).toHaveBeenCalledExactlyOnceWith('This setting is no longer available.')
  })

  it('reports a change that fails', async () => {
    const onFeedback = vi.fn()
    searchAgentSettings(() => claudeSettings({ onFeedback, applySetting: () => Promise.reject(new Error('offline')) }), 'opus')[0]!.apply!()
    await vi.waitFor(() => expect(onFeedback).toHaveBeenCalledExactlyOnceWith('Could not apply this setting.'))
  })
})
