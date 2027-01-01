import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentTab, Tab, TerminalTab } from './tab.types'
import type { AgentInfo, AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GitRepoStatus } from '~/generated/proto/leapmux/v1/common_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { __resetProviderRegistryForTest, registerProvider } from '~/components/chat/providers/registry'
import { resolvedCurrent } from '~/components/chat/settingsGroups'
import { AgentActivityState, AgentInfoSchema, AgentProvider, AgentStartupPromptSchema, AgentStatus, AvailableOptionGroupSchema, AvailableOptionSchema, PermissionPresetKind, PermissionPresetSchema, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { GitRepoStatusSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalInfoSchema, TerminalProgress_State, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { clearSettingsLabelCache, getCachedSettingsGroupLabel } from '~/lib/settingsLabelCache'
import { repoKey } from './repoGit'
// Static, not `await import(...)` inside a test body. The dynamic form put the
// module transform inside the test and charged it against `testTimeout`, which
// failed a 5s test on a cold Vite cache. `./tab.helpers` already pulls
// `./repoGit` into the static graph, so nothing here forces the dynamic form.
import { createRepoGitStore } from './repoGit.store'
import { agentTabSupportsInterrupt, agentTabTitle, agentTabToInfo, canCloseTab, canRenameTab, deriveOptionGroupTabFields, descendantAgentTabs, isSteerableAgentTab, isSubagentTab, isTabReadyForGitStatus, isTabWorking, keepLiveTerminalStatus, LIVE_CATALOG_FIELDS, LIVE_STATUS_FIELDS, openedTerminalMetadata, planOptimisticRepoGit, protoToAgentTabFields, resolveOptimisticGitInfo, rootAgentIdFor, setOptionValue, tabDetails, tabDisplayLabel, tabProgressView, tabTypeDisplayLabel, TERMINAL_LIVE_STATUS_FIELDS, terminalDisplayStatus, terminalMetadata, withoutClientHeldTerminalFields, withoutLiveCatalogFields, withoutLiveStatusFields } from './tab.helpers'
import { TERMINAL_DISCONNECTED } from './tab.types'
import { createTabMetadataStore } from './tabMetadata.store'

// `tabDisplayLabel` is the shared "what should we render in the tab strip
// AND in the workspace tree?" helper. Three call sites depend on its
// fallback order (title → FILE basename → type-default), so each branch
// gets its own test to guard against silent drift.
function file(overrides: Partial<Extract<Tab, { type: TabType.FILE }>> = {}): Tab {
  return {
    type: TabType.FILE,
    id: 'f1',
    workspaceId: 'ws-1',
    ...overrides,
  }
}

function agent(overrides: Partial<Extract<Tab, { type: TabType.AGENT }>> = {}): Tab {
  return {
    type: TabType.AGENT,
    id: 'a1',
    workspaceId: 'ws-1',
    ...overrides,
  }
}

function terminal(overrides: Partial<Extract<Tab, { type: TabType.TERMINAL }>> = {}): Tab {
  return {
    type: TabType.TERMINAL,
    id: 't1',
    workspaceId: 'ws-1',
    ...overrides,
  }
}

function browser(overrides: Partial<Extract<Tab, { type: TabType.BROWSER }>> = {}): Tab {
  return {
    type: TabType.BROWSER,
    id: 'b1',
    workspaceId: 'ws-1',
    url: '',
    ownerTabId: '',
    boundAgentId: '',
    networkWorkerId: '',
    ...overrides,
  }
}

describe('tabTypeDisplayLabel', () => {
  it('keeps the type independent of the title and leaves unknown types unclassified', () => {
    expect([TabType.AGENT, TabType.TERMINAL, TabType.FILE, TabType.IMAGE, TabType.BROWSER, TabType.ARTIFACT, TabType.ARTIFACT_GROUP, TabType.ARTIFACTS, TabType.USAGE, TabType.SIDE_CHATS, TabType.UNSPECIFIED].map(tabTypeDisplayLabel))
      .toEqual(['Agent', 'Terminal', 'File', 'Image', 'Browser', 'Artifact', 'Artifact Group', 'Artifacts Library', 'Usage', 'Side Chats', undefined])
  })
})

describe('agentTabTitle', () => {
  it.each([
    ['its title without the spaces around it', ' Planner ', 'Planner'],
    ['its provider for a blank title', '  ', 'Codex'],
    ['its provider without a title', undefined, 'Codex'],
  ])('gives an agent %s', (_name, title, expected) => {
    expect(agentTabTitle({ title, agentProvider: AgentProvider.CODEX })).toBe(expected)
  })
})

describe('tabDisplayLabel', () => {
  it('prefers an explicit title over every fallback', () => {
    expect(tabDisplayLabel(file({ title: 'Renamed', filePath: '/repo/notes.txt' }))).toBe('Renamed')
    expect(tabDisplayLabel(agent({ title: 'My Agent' }))).toBe('My Agent')
    expect(tabDisplayLabel(terminal({ title: 'zsh' }))).toBe('zsh')
  })

  it('uses cachedTitle as a pre-hydration fallback without overriding live titles, ptyTitle, filePath, or browserUrl', () => {
    expect(tabDisplayLabel(agent({ cachedTitle: 'Cached Agent' }))).toBe('Cached Agent')
    expect(tabDisplayLabel(agent({ title: 'Live Agent', cachedTitle: 'Cached Agent' }))).toBe('Live Agent')
    expect(tabDisplayLabel(terminal({ cachedTitle: 'Cached Term' }))).toBe('Cached Term')
    expect(tabDisplayLabel(terminal({ ptyTitle: 'vim', cachedTitle: 'Cached Term' }))).toBe('vim')
    expect(tabDisplayLabel(file({ cachedTitle: 'README.md' }))).toBe('README.md')
    expect(tabDisplayLabel(file({ filePath: '/repo/live.ts', cachedTitle: 'README.md' }))).toBe('live.ts')
    expect(tabDisplayLabel(browser({ cachedTitle: 'Cached Docs' }))).toBe('Cached Docs')
    expect(tabDisplayLabel(browser({ url: 'https://example.com/docs', cachedTitle: 'Cached Docs' }))).toBe('example.com')
    expect(tabDisplayLabel(browser({ title: 'Live Docs', url: 'https://example.com/docs', cachedTitle: 'Cached Docs' }))).toBe('Live Docs')
  })

  it('falls back to ptyTitle when the terminal has no title', () => {
    expect(tabDisplayLabel(terminal({ title: '', ptyTitle: 'shell' }))).toBe('shell')
  })

  it('prefers an explicit title over ptyTitle (user rename sticks across OSC)', () => {
    expect(tabDisplayLabel(terminal({ title: 'My Shell', ptyTitle: 'live' }))).toBe('My Shell')
  })

  it('treats an empty-string title as no title (falls through to fallbacks)', () => {
    // Solid stores can briefly hold the empty string as a transitional
    // value; the helper must NOT show a blank label.
    expect(tabDisplayLabel(file({ title: '', filePath: '/repo/notes.txt' }))).toBe('notes.txt')
    expect(tabDisplayLabel(agent({ title: '' }))).toBe('Agent')
    expect(tabDisplayLabel(terminal({ title: '' }))).toBe('Terminal')
  })

  describe('file fallback', () => {
    it('uses basename(filePath) when no title is set', () => {
      expect(tabDisplayLabel(file({ filePath: '/repo/src/foo.ts' }))).toBe('foo.ts')
    })

    it('handles Windows-style paths', () => {
      expect(tabDisplayLabel(file({ filePath: 'C:\\users\\alice\\report.md' }))).toBe('report.md')
    })

    it('returns "File" when filePath is missing entirely', () => {
      // Pre-hydration projection — tab arrives without filePath. The
      // workspace tree must show *something*, not blank.
      expect(tabDisplayLabel(file({ filePath: undefined }))).toBe('File')
    })

    it('returns "File" when filePath is an empty string', () => {
      expect(tabDisplayLabel(file({ filePath: '' }))).toBe('File')
    })

    it('returns "File" when filePath is just a root separator (empty basename)', () => {
      // `basename('/')` returns '' (no segments after the root). The
      // helper's || 'File' fallback must catch that so we don't render
      // a blank label.
      expect(tabDisplayLabel(file({ filePath: '/' }))).toBe('File')
    })

    it('handles a bare filename with no separators', () => {
      expect(tabDisplayLabel(file({ filePath: 'standalone.md' }))).toBe('standalone.md')
    })
  })

  describe('browser fallback', () => {
    it('uses the host of the URL, with its port', () => {
      expect(tabDisplayLabel(browser({ url: 'http://localhost:5173/settings' }))).toBe('localhost:5173')
      expect(tabDisplayLabel(browser({ url: 'https://example.com/a?b=c' }))).toBe('example.com')
    })

    it('returns "Browser" for about:blank, which has no host', () => {
      expect(tabDisplayLabel(browser({ url: 'about:blank' }))).toBe('Browser')
    })

    it('returns "Browser" for an empty URL', () => {
      expect(tabDisplayLabel(browser({ url: '' }))).toBe('Browser')
    })

    it('returns "Browser" before the payload arrives', () => {
      expect(tabDisplayLabel(browser())).toBe('Browser')
    })

    it('returns "Browser" for a URL that does not parse', () => {
      expect(tabDisplayLabel(browser({ url: 'not a url' }))).toBe('Browser')
    })

    it('uses the title from the private payload before the live stream starts', () => {
      expect(tabDisplayLabel(browser({ url: 'http://localhost:5173/settings', title: 'Settings' }))).toBe('Settings')
    })

    it('hides synthetic offline document hosts and falls back to Browser', () => {
      expect(tabDisplayLabel(browser({ url: 'http://doc-abc.doc.leapmux.invalid/index.html' }))).toBe('Browser')
      expect(tabDisplayLabel(browser({ url: 'https://doc-xyz.doc.leapmux.internal/diagram.svg' }))).toBe('Browser')
      expect(tabDisplayLabel(browser({ url: 'http://doc.leapmux.invalid/index.html' }))).toBe('Browser')
      expect(tabDisplayLabel(browser({ url: 'https://doc.leapmux.internal./index.html' }))).toBe('Browser')
    })
  })

  describe('agent / terminal fallback', () => {
    it('returns "Agent" for an unnamed agent tab', () => {
      expect(tabDisplayLabel(agent())).toBe('Agent')
    })

    it('returns "Terminal" for an unnamed terminal tab', () => {
      expect(tabDisplayLabel(terminal())).toBe('Terminal')
    })

    it('returns "Artifacts Library" for an unnamed artifacts library tab', () => {
      expect(tabDisplayLabel({
        type: TabType.ARTIFACTS,
        id: 'lib-1',
        workspaceId: 'ws-1',
      })).toBe('Artifacts Library')
      expect(tabDisplayLabel({
        type: TabType.ARTIFACTS,
        id: 'lib-2',
        workspaceId: 'ws-1',
        title: 'Saved Artifacts',
      })).toBe('Saved Artifacts')
    })
  })
})

describe('agent directory metadata', () => {
  it('round-trips ordered directories and explicit empty fields', () => {
    for (const roots of [
      {
        additionalDirs: ['/d e ', '/자료'],
        scratchId: '',
      },
      { additionalDirs: [], scratchId: 'scratch' },
      { additionalDirs: [], scratchId: '' },
    ]) {
      const info = create(AgentInfoSchema, { id: 'a', workingDir: '/app', ...roots })
      const fields = protoToAgentTabFields(createRepoGitStore(), 'w', info)
      expect(fields).toMatchObject(roots)
      expect(agentTabToInfo({
        id: 'a',
        workspaceId: 'ws',
        type: TabType.AGENT,
        ...fields,
      })).toMatchObject(roots)
    }
  })
})

describe('protoToAgentTabFields git status', () => {
  const agent = (gs: GitRepoStatus | undefined) =>
    create(AgentInfoSchema, {
      id: 'a1',
      workingDir: '/repo',
      agentProvider: AgentProvider.CLAUDE_CODE,
      gitStatus: gs,
    })
  const status = () => create(GitRepoStatusSchema, { branch: 'main', toplevel: '/repo' })

  it('writes repo identity onto the tab when git status carries a toplevel', () => {
    const fields = protoToAgentTabFields(createRepoGitStore(), 'wkr-1', agent(status()))
    expect(fields.gitToplevel).toBe('/repo')
  })

  it('reports no git identity for an agent with no status', () => {
    expect(protoToAgentTabFields(createRepoGitStore(), 'wkr-1', agent(undefined)).gitToplevel).toBeUndefined()
  })

  it('leaves the rest of the payload alone', () => {
    const fields = protoToAgentTabFields(createRepoGitStore(), 'wkr-1', agent(status()))
    expect(fields.workerId).toBe('wkr-1')
    expect(fields.workingDir).toBe('/repo')
  })
})

describe('agent restart capability', () => {
  it.each([false, true])('round trips supportsAgentRestart=%s', (supportsAgentRestart) => {
    const info = create(AgentInfoSchema, { supportsAgentRestart })
    const fields = protoToAgentTabFields(createRepoGitStore(), 'w', info)
    expect(fields.supportsAgentRestart).toBe(supportsAgentRestart)
    expect(agentTabToInfo({ id: 'a', type: TabType.AGENT, ...fields } as Tab)?.supportsAgentRestart).toBe(supportsAgentRestart)
  })
})

// The worker states what a child tab may do. The tab keeps both answers, so the
// composer and the Interrupt control read the worker's decision.
describe('protoToAgentTabFields child capabilities', () => {
  it('carries accepts_messages and accepts_interrupt onto the tab', () => {
    const child = create(AgentInfoSchema, {
      id: 'c1',
      parentAgentId: 'root-1',
      agentProvider: AgentProvider.GROK_BUILD,
      acceptsMessages: false,
      acceptsInterrupt: true,
    })
    const fields = protoToAgentTabFields(createRepoGitStore(), 'wkr-1', child)
    expect(fields.acceptsMessages).toBe(false)
    expect(fields.acceptsInterrupt).toBe(true)
    expect(agentTabSupportsInterrupt({ type: TabType.AGENT, parentAgentId: 'root-1', ...fields })).toBe(true)
  })
})

// The Worker publishes the presets of the agent's provider with the agent. The tab
// keeps them, and the editor panel reads them back through agentTabToInfo.
describe('protoToAgentTabFields permission presets', () => {
  const presets = [
    create(PermissionPresetSchema, {
      kind: PermissionPresetKind.BYPASS,
      options: { permissionMode: 'bypassPermissions' },
    }),
  ]

  it('carries the published presets onto the tab and back into the agent', () => {
    const info = create(AgentInfoSchema, { id: 'a1', agentProvider: AgentProvider.CLAUDE_CODE, permissionPresets: presets })
    const fields = protoToAgentTabFields(createRepoGitStore(), 'wkr-1', info)
    expect(fields.permissionPresets).toEqual(presets)
    expect(agentTabToInfo({ id: 'a1', type: TabType.AGENT, ...fields } as Tab)?.permissionPresets).toEqual(presets)
  })

  it('gives an agent no preset when the tab holds none', () => {
    expect(agentTabToInfo({ id: 'a1', type: TabType.AGENT } as Tab)?.permissionPresets).toEqual([])
  })
})

describe('agentTabToInfo model-dependent option groups', () => {
  function opt(id: string, name: string, subGroups: AvailableOptionGroup[] = []) {
    return create(AvailableOptionSchema, { id, name, subGroups })
  }
  function effortGroup(ids: string[], defaultValue: string) {
    return create(AvailableOptionGroupSchema, {
      id: 'effort',
      label: 'Effort',
      order: 20,
      mutable: true,
      defaultValue,
      options: ids.map(id => create(AvailableOptionSchema, { id, name: id })),
    })
  }
  function thinkingGroup(onLabel: string) {
    return create(AvailableOptionGroupSchema, {
      id: 'alwaysThinkingEnabled',
      label: 'Extended Thinking',
      order: 30,
      mutable: true,
      defaultValue: 'on',
      options: [
        opt('on', onLabel),
        opt('off', 'Off'),
      ],
    })
  }
  // Sonnet: high/max, adaptive thinking. Haiku: no effort, plain "On". Opus:
  // xhigh/ultracode, adaptive thinking.
  const sonnetSub = [
    effortGroup(['auto', 'high', 'max'], 'high'),
    thinkingGroup('Adaptive'),
  ]
  const haikuSub = [
    thinkingGroup('On'),
  ]
  const opusSub = [
    effortGroup([
      'auto',
      'high',
      'xhigh',
      'ultracode',
      'max',
    ], 'high'),
    thinkingGroup('Adaptive'),
  ]

  function modelGroup(currentValue: string) {
    return create(AvailableOptionGroupSchema, {
      id: 'model',
      label: 'Model',
      order: 10,
      mutable: true,
      currentValue,
      defaultValue: 'sonnet',
      options: [
        opt('sonnet', 'Sonnet', sonnetSub),
        opt('haiku', 'Haiku', haikuSub),
        opt('opus[1m]', 'Opus', opusSub),
      ],
    })
  }
  const permissionGroup = create(AvailableOptionGroupSchema, {
    id: 'permissionMode',
    label: 'Permission Mode',
    order: 90,
    mutable: true,
    currentValue: 'default',
    options: [
      opt('default', 'Default'),
    ],
  })

  // A confirmed catalog for a running agent on `model`: the top-level effort and
  // thinking groups reflect that model (matching what the worker broadcasts).
  function catalogFor(model: string): AvailableOptionGroup[] {
    const sub = model === 'haiku'
      ? haikuSub
      : model === 'opus[1m]'
        ? opusSub
        : sonnetSub
    return [
      modelGroup(model),
      ...sub,
      permissionGroup,
    ]
  }

  function infoGroups(overrides: Partial<Extract<Tab, { type: TabType.AGENT }>>): AvailableOptionGroup[] {
    const tab = agent({ agentProvider: 0, ...overrides }) as Tab
    return agentTabToInfo(tab)!.optionGroups
  }

  it('leaves the catalog untouched when no model switch is pending', () => {
    const base = catalogFor('sonnet')
    const groups = infoGroups({
      optionValues: { model: 'sonnet' },
      optionGroups: base,
    })
    // Same array reference: identity stability keeps <For> from churning.
    expect(groups).toBe(base)
  })

  it('returns a stable array reference across reads during an in-flight model switch', () => {
    // The projection rebuilds the model-dependent groups while a switch is in flight; the cache
    // (keyed on the optionGroups + optionValues references, both stable until the worker confirms)
    // must hand back the SAME array on repeated reads so downstream <For>/memos don't churn.
    const base = catalogFor('sonnet')
    const tab = agent({
      agentProvider: 0,
      optionValues: { model: 'opus[1m]' },
      optionGroups: base,
    }) as Tab
    const first = agentTabToInfo(tab)!.optionGroups
    const second = agentTabToInfo(tab)!.optionGroups
    expect(first).not.toBe(base) // it actually rebuilt (the switch is in flight)
    expect(second).toBe(first) // ...but the repeat read is served from the cache, not rebuilt
  })

  it('drops the effort group and relabels thinking when switching to Haiku', () => {
    const groups = infoGroups({
      optionValues: { model: 'haiku' },
      optionGroups: catalogFor('sonnet'),
    })
    expect(groups.find(g => g.id === 'effort')).toBeUndefined()
    const thinking = groups.find(g => g.id === 'alwaysThinkingEnabled')
    expect(thinking?.options.find(o => o.id === 'on')?.name).toBe('On')
    // Order is preserved (model, thinking, permission).
    expect(groups.map(g => g.id)).toEqual(['model', 'alwaysThinkingEnabled', 'permissionMode'])
  })

  it('surfaces opus-only effort tiers and adaptive thinking when switching to Opus', () => {
    const groups = infoGroups({
      optionValues: { model: 'opus[1m]' },
      optionGroups: catalogFor('sonnet'),
    })
    const effort = groups.find(g => g.id === 'effort')
    expect(effort?.options.map(o => o.id)).toContain('xhigh')
    expect(effort?.options.map(o => o.id)).toContain('ultracode')
    expect(groups.find(g => g.id === 'alwaysThinkingEnabled')?.options.find(o => o.id === 'on')?.name).toBe('Adaptive')
  })

  it('rebuilds effort with the new model default so a stale tier falls back', () => {
    // On Opus with xhigh selected, switching to Sonnet (no xhigh) must present
    // Sonnet's effort options with default "high"; the panel's validity guard
    // then renders "high" since the carried-over xhigh is no longer offered.
    const groups = infoGroups({
      optionValues: { model: 'sonnet', effort: 'xhigh' },
      optionGroups: catalogFor('opus[1m]'),
    })
    const effort = groups.find(g => g.id === 'effort')
    expect(effort?.options.map(o => o.id)).not.toContain('xhigh')
    expect(effort?.defaultValue).toBe('high')
  })

  // The worker keeps the stored effort on a model switch when the new model offers it, and resets
  // it to auto otherwise. These two cases pin what the effort control shows in the meantime.
  it('keeps the carried-over effort selected when the new model offers it', () => {
    const sonnetWithXhigh = [
      effortGroup(['auto', 'high', 'xhigh', 'max'], 'high'),
      thinkingGroup('Adaptive'),
    ]
    const catalog = [
      create(AvailableOptionGroupSchema, {
        id: 'model',
        label: 'Model',
        order: 10,
        mutable: true,
        currentValue: 'opus[1m]',
        options: [
          opt('sonnet', 'Sonnet', sonnetWithXhigh),
          opt('opus[1m]', 'Opus', opusSub),
        ],
      }),
      ...opusSub,
      permissionGroup,
    ]
    const groups = infoGroups({
      optionValues: { model: 'sonnet', effort: 'xhigh' },
      optionGroups: catalog,
    })

    expect(resolvedCurrent(groups, { model: 'sonnet', effort: 'xhigh' }, 'effort')).toBe('xhigh')
  })

  it('shows no tier when the new model lacks the carried-over effort', () => {
    // The worker clears the tier here, so the agent's own configuration decides, and
    // the menu shows no level until the agent reports one.
    const groups = infoGroups({
      optionValues: { model: 'sonnet', effort: 'xhigh' },
      optionGroups: catalogFor('opus[1m]'),
    })

    expect(resolvedCurrent(groups, { model: 'sonnet', effort: 'xhigh' }, 'effort')).toBe('')
  })

  it('keeps existing dependent groups when the optimistic model is not a listed option', () => {
    // A hidden/unknown model id lingering in optionValues must NOT strip effort
    // and thinking to nothing -- the catalog's dependent groups survive until a
    // real push arrives.
    const groups = infoGroups({
      optionValues: { model: 'ghost-model' },
      optionGroups: catalogFor('sonnet'),
    })
    expect(groups.find(g => g.id === 'effort')).toBeDefined()
    expect(groups.find(g => g.id === 'alwaysThinkingEnabled')).toBeDefined()
  })
})

describe('agentTabToInfo subagent linkage', () => {
  it('passes parentAgentId, acceptsMessages and acceptsInterrupt through to AgentInfo', () => {
    const tab = agent({ parentAgentId: 'root-1', acceptsMessages: true, acceptsInterrupt: true }) as Tab
    const info = agentTabToInfo(tab)
    expect(info).toBeDefined()
    expect(info!.parentAgentId).toBe('root-1')
    expect(info!.acceptsMessages).toBe(true)
    expect(info!.acceptsInterrupt).toBe(true)
  })

  it('defaults parentAgentId to empty, and acceptsMessages and acceptsInterrupt to false', () => {
    const tab = agent() as Tab
    const info = agentTabToInfo(tab)
    expect(info).toBeDefined()
    expect(info!.parentAgentId).toBe('')
    expect(info!.acceptsMessages).toBe(false)
    expect(info!.acceptsInterrupt).toBe(false)
  })
})

// One enum replaces the two steering flags. The tab keeps the worker's answer,
// and the AgentInfo a tab rebuilds states NONE where the tab knows none.
describe('queue-head dispatch on the agent tab', () => {
  it('carries the worker\'s dispatch onto the tab', () => {
    for (const queuedInputDispatch of [
      QueuedInputDispatch.NONE,
      QueuedInputDispatch.STEER,
      QueuedInputDispatch.PREEMPT,
    ]) {
      const fields = protoToAgentTabFields(createRepoGitStore(), 'wkr-1', create(AgentInfoSchema, {
        id: 'a1',
        agentProvider: AgentProvider.CLAUDE_CODE,
        queuedInputDispatch,
      }))
      expect(fields.queuedInputDispatch, QueuedInputDispatch[queuedInputDispatch]).toBe(queuedInputDispatch)
    }
  })

  it('passes the dispatch through to the AgentInfo it rebuilds', () => {
    expect(agentTabToInfo(agent({ queuedInputDispatch: QueuedInputDispatch.PREEMPT }))?.queuedInputDispatch).toBe(QueuedInputDispatch.PREEMPT)
  })

  it('states NONE when the tab knows no dispatch', () => {
    expect(agentTabToInfo(agent())?.queuedInputDispatch).toBe(QueuedInputDispatch.NONE)
  })
})

describe('deriveOptionGroupTabFields', () => {
  function group(id: string, currentValue: string): AvailableOptionGroup {
    return create(AvailableOptionGroupSchema, {
      id,
      options: [
        create(AvailableOptionSchema, { id: currentValue, name: currentValue }),
      ],
      currentValue,
    })
  }

  it('maps every group currentValue into optionValues by id, with no axis special-cased', () => {
    const groups = [
      group('model', 'sonnet'),
      group('effort', 'high'),
      group('permissionMode', 'plan'),
      group('permission_profile', ':workspace'), // a non-well-known provider extra
    ]
    const fields = deriveOptionGroupTabFields(groups)
    // The well-known axes AND the provider extra all land in the one generic map,
    // keyed by group id -- proving the derive does no per-axis branching.
    expect(fields.optionValues).toEqual({
      model: 'sonnet',
      effort: 'high',
      permissionMode: 'plan',
      permission_profile: ':workspace',
    })
    expect(fields.optionGroups).toBe(groups)
  })

  it('omits empty current values and returns {} for an empty catalog', () => {
    expect(deriveOptionGroupTabFields([])).toEqual({})
    const fields = deriveOptionGroupTabFields([
      group('model', 'sonnet'),
      group('effort', ''),
    ])
    expect(fields.optionValues).toEqual({ model: 'sonnet' })
  })

  it('is pure: does not prime the settings-label cache', () => {
    clearSettingsLabelCache()
    const labelled = create(AvailableOptionGroupSchema, {
      id: 'model',
      label: 'Model',
      options: [
        create(AvailableOptionSchema, { id: 'sonnet', name: 'Sonnet' }),
      ],
      currentValue: 'sonnet',
    })
    deriveOptionGroupTabFields([labelled])
    // Priming the label cache is the caller's job (protoToAgentTabFields / the
    // statusChange handler), so the converter writes nothing -- it stays referentially
    // transparent and testable without cache cleanup.
    expect(getCachedSettingsGroupLabel(AgentProvider.CLAUDE_CODE, 'model')).toBeUndefined()
  })
})

describe('setOptionValue', () => {
  it('sets a non-empty value and preserves other axes', () => {
    expect(setOptionValue({ model: 'sonnet' }, 'effort', 'high')).toEqual({ model: 'sonnet', effort: 'high' })
  })

  it('deletes the key for an empty value rather than storing an empty-string override', () => {
    expect(setOptionValue({ model: 'sonnet', effort: 'high' }, 'effort', '')).toEqual({ model: 'sonnet' })
  })

  it('returns a fresh map (does not mutate the input) and tolerates undefined', () => {
    const input = { model: 'sonnet' }
    const out = setOptionValue(input, 'effort', 'high')
    expect(out).not.toBe(input)
    expect(input).toEqual({ model: 'sonnet' })
    expect(setOptionValue(undefined, 'model', 'sonnet')).toEqual({ model: 'sonnet' })
  })
})

// Ported from the deleted `tab.store.test.ts`. `isTabReadyForGitStatus` never
// belonged to the store -- it is a pure predicate over a tab plus its agent
// record -- and it is still live in AppShell, gating the git-status refresh.
// It lost every one of its tests when the store was deleted.
describe('isTabReadyForGitStatus', () => {
  // Minimal agent fixture; only the three fields the helper reads matter.
  function agent(p: Partial<Pick<AgentInfo, 'status' | 'startupMessage' | 'gitStatus'>>): AgentInfo {
    return {
      status: AgentStatus.STARTING,
      startupMessage: '',
      gitStatus: undefined,
      ...p,
    } as AgentInfo
  }

  const agentTab: Tab = { type: TabType.AGENT, id: 'a1', workspaceId: 'ws-1' }

  it('treats file tabs as always ready', () => {
    const fileTab: Tab = { type: TabType.FILE, id: 'f1', workspaceId: 'ws-1' }
    expect(isTabReadyForGitStatus(fileTab, null)).toBe(true)
  })

  it('treats a non-STARTING terminal tab as ready', () => {
    const ready: Tab = {
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws-1',
      status: TerminalStatus.READY,
    }
    const exited: Tab = {
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws-1',
      status: TerminalStatus.EXITED,
    }
    const failed: Tab = {
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws-1',
      status: TerminalStatus.STARTUP_FAILED,
    }
    const undef: Tab = { type: TabType.TERMINAL, id: 't1', workspaceId: 'ws-1' }
    expect(isTabReadyForGitStatus(ready, null)).toBe(true)
    expect(isTabReadyForGitStatus(exited, null)).toBe(true)
    expect(isTabReadyForGitStatus(failed, null)).toBe(true)
    expect(isTabReadyForGitStatus(undef, null)).toBe(true)
  })

  it('defers a fresh STARTING terminal tab with no startupMessage', () => {
    // OpenTerminal's response leaves the tab in STARTING with no
    // phase-0 broadcast yet — same race window as agents.
    const tab: Tab = {
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws-1',
      status: TerminalStatus.STARTING,
    }
    expect(isTabReadyForGitStatus(tab, null)).toBe(false)
  })

  it('defers a STARTING terminal tab even with a phase-0 startupMessage', () => {
    // The "Creating worktree …" label is broadcast BEFORE executeGitMode
    // runs (terminal.go runTerminalPhase0), so a non-empty startupMessage
    // is not proof that the worktree is on disk. Defer until the tab
    // leaves STARTING entirely.
    const tab: Tab = {
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws-1',
      status: TerminalStatus.STARTING,
      startupMessage: 'Creating worktree "feature"…',
    }
    expect(isTabReadyForGitStatus(tab, null)).toBe(false)
  })

  it('treats null/undefined tab as ready', () => {
    expect(isTabReadyForGitStatus(null, null)).toBe(true)
    expect(isTabReadyForGitStatus(undefined, null)).toBe(true)
  })

  it('treats an agent tab with no matching agent as ready', () => {
    expect(isTabReadyForGitStatus(agentTab, null)).toBe(true)
    expect(isTabReadyForGitStatus(agentTab, undefined)).toBe(true)
  })

  it('defers in the initial STARTING state — no startupMessage and no gitStatus', () => {
    // The window between OpenAgent's response and any broadcast.
    expect(
      isTabReadyForGitStatus(
        agentTab,
        agent({ status: AgentStatus.STARTING, startupMessage: '', gitStatus: undefined }),
      ),
    ).toBe(false)
  })

  it('defers a STARTING agent with a phase-0 startupMessage', () => {
    // Phase 0 broadcasts "Creating worktree …" BEFORE executeGitMode
    // runs, so a non-empty startupMessage means nothing about disk state.
    expect(
      isTabReadyForGitStatus(
        agentTab,
        agent({ status: AgentStatus.STARTING, startupMessage: 'Creating worktree "feature"…' }),
      ),
    ).toBe(false)
  })

  it('defers a STARTING agent in the phase-1 window', () => {
    expect(
      isTabReadyForGitStatus(
        agentTab,
        agent({ status: AgentStatus.STARTING, startupMessage: 'Checking Git status…' }),
      ),
    ).toBe(false)
  })

  it('defers a STARTING agent in the phase-2 window even with gitStatus set', () => {
    // gitStatus arrives at the start of phase 2, before the worktree is
    // reliably observable to a separate process — see the helper docstring.
    expect(
      isTabReadyForGitStatus(
        agentTab,
        agent({
          status: AgentStatus.STARTING,
          startupMessage: 'Starting Claude Code…',
          gitStatus: { branch: 'main' } as AgentInfo['gitStatus'],
        }),
      ),
    ).toBe(false)
  })

  it('is ready in any non-STARTING state regardless of message/gitStatus', () => {
    for (const status of [AgentStatus.ACTIVE, AgentStatus.INACTIVE, AgentStatus.STARTUP_FAILED]) {
      expect(
        isTabReadyForGitStatus(
          agentTab,
          agent({ status, startupMessage: '', gitStatus: undefined }),
        ),
      ).toBe(true)
    }
  })
})

/**
 * Every producer of the git/startup fields must write REAL negatives.
 * `tabMetadata.patch` skips `undefined`, and these producers run a SECOND time
 * over a populated row -- `useTabHydrators` asks again about every terminal of a
 * worker that came back -- so a collapsed negative can never be delivered.
 */
describe('terminalDisplayStatus', () => {
  const terminal = (status: TerminalStatus | undefined, over: Partial<TerminalTab> = {}): Tab => ({
    type: TabType.TERMINAL,
    id: 't1',
    workspaceId: 'ws-1',
    status,
    workerId: 'w1',
    ...over,
  })
  const online = () => true
  const offline = () => false

  it('shows a READY terminal of an offline worker as DISCONNECTED', () => {
    expect(terminalDisplayStatus(terminal(TerminalStatus.READY), offline)).toBe(TERMINAL_DISCONNECTED)
  })

  it('shows a READY terminal of an online worker as READY', () => {
    expect(terminalDisplayStatus(terminal(TerminalStatus.READY), online)).toBe(TerminalStatus.READY)
  })

  it('asks about the worker of the tab', () => {
    const isOnline = (workerId: string) => workerId !== 'w-gone'

    expect(terminalDisplayStatus(terminal(TerminalStatus.READY, { workerId: 'w-gone' }), isOnline)).toBe(TERMINAL_DISCONNECTED)
    expect(terminalDisplayStatus(terminal(TerminalStatus.READY, { workerId: 'w-here' }), isOnline)).toBe(TerminalStatus.READY)
  })

  it.each([
    ['STARTING', TerminalStatus.STARTING],
    ['STARTUP_FAILED', TerminalStatus.STARTUP_FAILED],
    ['EXITED', TerminalStatus.EXITED],
    ['an unhydrated status', undefined],
  ])('keeps %s while the worker is offline', (_label, status) => {
    expect(terminalDisplayStatus(terminal(status), offline)).toBe(status)
  })

  it('derives the same answer for a terminal with no tile, which is the quake panel\'s shape', () => {
    expect(terminalDisplayStatus(terminal(TerminalStatus.READY, { tileId: undefined }), offline)).toBe(TERMINAL_DISCONNECTED)
  })

  it('asks about the empty id for a terminal with no worker', () => {
    const asked: string[] = []
    terminalDisplayStatus(terminal(TerminalStatus.READY, { workerId: undefined }), (workerId) => {
      asked.push(workerId)
      return true
    })

    expect(asked).toEqual([''])
  })

  it('answers undefined for every other tab kind', () => {
    const agent: Tab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      workerId: 'w1',
    }

    expect(terminalDisplayStatus(agent, offline)).toBeUndefined()
  })
})

describe('isTabWorking', () => {
  const online = () => true
  const offline = () => false
  const agent = (over: Partial<AgentTab> = {}): AgentTab => ({
    type: TabType.AGENT,
    id: 'a1',
    workspaceId: 'ws-1',
    workerId: 'w1',
    agentStatus: AgentStatus.ACTIVE,
    ...over,
  })
  const terminal = (over: Partial<TerminalTab> = {}): TerminalTab => ({
    type: TabType.TERMINAL,
    id: 't1',
    workspaceId: 'ws-1',
    workerId: 'w1',
    status: TerminalStatus.READY,
    ...over,
  })

  it('returns true for an active WORKING agent and false for IDLE, WAITING_FOR_USER, or unknown activity', () => {
    expect(isTabWorking(agent({ agentActivityState: AgentActivityState.WORKING }), online)).toBe(true)
    expect(isTabWorking(agent({ agentStatus: undefined, agentActivityState: AgentActivityState.WORKING, workerId: undefined }), online)).toBe(true)
    expect(isTabWorking(agent({ agentActivityState: AgentActivityState.IDLE }), online)).toBe(false)
    expect(isTabWorking(agent({ agentActivityState: AgentActivityState.WAITING_FOR_USER }), online)).toBe(false)
    expect(isTabWorking(agent({ agentActivityState: undefined }), online)).toBe(false)
  })

  it('returns true for a STARTING agent unless a startup prompt blocks it', () => {
    expect(isTabWorking(agent({ agentStatus: AgentStatus.STARTING }), online)).toBe(true)
    const prompt = create(AgentStartupPromptSchema, {
      promptId: 'p1',
      title: 'Trust folder?',
    })
    expect(isTabWorking(agent({ agentStatus: AgentStatus.STARTING, startupPrompt: prompt }), online)).toBe(false)
  })

  it('returns false for INACTIVE, STARTUP_FAILED, or offline agents even with WORKING activity', () => {
    expect(isTabWorking(agent({ agentStatus: AgentStatus.INACTIVE, agentActivityState: AgentActivityState.WORKING }), online)).toBe(false)
    expect(isTabWorking(agent({ agentStatus: AgentStatus.STARTUP_FAILED, agentActivityState: AgentActivityState.WORKING }), online)).toBe(false)
    expect(isTabWorking(agent({ agentActivityState: AgentActivityState.WORKING }), offline)).toBe(false)
    expect(isTabWorking(agent({ agentStatus: AgentStatus.STARTING }), offline)).toBe(false)
  })

  it('returns true for STARTING terminals and READY terminals with active OSC 9;4 progress', () => {
    expect(isTabWorking(terminal({ status: TerminalStatus.STARTING }), online)).toBe(true)
    expect(isTabWorking(terminal({ progressState: TerminalProgress_State.NORMAL, progressPercent: 40 }), online)).toBe(true)
    expect(isTabWorking(terminal({ progressState: TerminalProgress_State.INDETERMINATE }), online)).toBe(true)
  })

  it('returns false for idle, paused, errored, exited, failed, or offline terminals', () => {
    expect(isTabWorking(terminal({ progressState: undefined }), online)).toBe(false)
    expect(isTabWorking(terminal({ progressState: TerminalProgress_State.UNSPECIFIED }), online)).toBe(false)
    expect(isTabWorking(terminal({ progressState: TerminalProgress_State.PAUSED }), online)).toBe(false)
    expect(isTabWorking(terminal({ progressState: TerminalProgress_State.ERROR }), online)).toBe(false)
    expect(isTabWorking(terminal({ status: TerminalStatus.EXITED, progressState: TerminalProgress_State.NORMAL }), online)).toBe(false)
    expect(isTabWorking(terminal({ status: TerminalStatus.STARTUP_FAILED, progressState: TerminalProgress_State.NORMAL }), online)).toBe(false)
    expect(isTabWorking(terminal({ status: TerminalStatus.STARTING }), offline)).toBe(false)
    expect(isTabWorking(terminal({ progressState: TerminalProgress_State.NORMAL }), offline)).toBe(false)
  })

  it('returns false for payload-backed tab types', () => {
    expect(isTabWorking(file(), online)).toBe(false)
    expect(isTabWorking({ type: TabType.BROWSER, id: 'b1', workspaceId: 'ws-1' }, online)).toBe(false)
    expect(isTabWorking({ type: TabType.IMAGE, id: 'i1', workspaceId: 'ws-1' }, online)).toBe(false)
    expect(isTabWorking({ type: TabType.ARTIFACT, id: 'ar1', workspaceId: 'ws-1' }, online)).toBe(false)
    expect(isTabWorking({ type: TabType.ARTIFACTS, id: 'ars1', workspaceId: 'ws-1' }, online)).toBe(false)
  })
})

describe('terminalMetadata convergence', () => {
  it('clears startup fields on a re-hydration', () => {
    const metadata = createTabMetadataStore()
    metadata.patch('t1', { startupMessage: 'Creating worktree...' })

    metadata.patch('t1', terminalMetadata('w1', create(TerminalInfoSchema, {
      terminalId: 't1',
      status: TerminalStatus.READY,
      gitStatus: { toplevel: '/repo' },
    })))

    expect(metadata.get('t1')?.gitToplevel).toBe('/repo')
    expect(metadata.get('t1')?.startupMessage, 'the phase label must not outlive the phase').toBe('')
  })

  it('does not clear a known toplevel when the git probe returned nothing', () => {
    const metadata = createTabMetadataStore()
    metadata.patch('t1', { gitToplevel: '/repo' })

    metadata.patch('t1', terminalMetadata('w1', create(TerminalInfoSchema, {
      terminalId: 't1',
      status: TerminalStatus.READY,
    })))

    expect(metadata.get('t1')?.gitToplevel, 'a failed probe must not erase repo identity').toBe('/repo')
  })
})

// The worker reports EXITED itself, so the reply's status is the tab's status.
describe('terminalMetadata', () => {
  it('passes the worker-reported status through', () => {
    for (const status of [
      TerminalStatus.STARTING,
      TerminalStatus.READY,
      TerminalStatus.STARTUP_FAILED,
      TerminalStatus.EXITED,
    ]) {
      const fields = terminalMetadata('w1', create(TerminalInfoSchema, { terminalId: 't1', status }))
      expect(fields.terminalStatus, TerminalStatus[status]).toBe(status)
    }
  })

  // An exited shell has no future data source, so its tab must not stay under
  // the startup overlay even when its screen is empty.
  it('marks an exited terminal ready to show, and leaves a running one with no screen alone', () => {
    const exited = terminalMetadata('w1', create(TerminalInfoSchema, { terminalId: 't1', status: TerminalStatus.EXITED }))
    expect(exited.contentReady).toBe(true)

    const running = terminalMetadata('w1', create(TerminalInfoSchema, { terminalId: 't1', status: TerminalStatus.READY }))
    expect('contentReady' in running).toBe(false)
  })

  it('copies a non-empty shell and omits an empty shell', () => {
    const withShell = terminalMetadata('w1', create(TerminalInfoSchema, { terminalId: 't1', shell: '/bin/bash' }))
    expect(withShell.shell).toBe('/bin/bash')

    const withoutShell = terminalMetadata('w1', create(TerminalInfoSchema, { terminalId: 't1', shell: '' }))
    expect('shell' in withoutShell).toBe(false)
  })
})

describe('resolveOptimisticGitInfo', () => {
  it('omits keys it has no value for, so it cannot subtract from the payload', () => {
    const active = agent({ gitToplevel: '/r', workingDir: '/r' })
    const seed = resolveOptimisticGitInfo(active, { workingDir: '/r' })

    expect('gitToplevel' in seed).toBe(true)
    expect({ gitToplevel: '/other', ...seed }.gitToplevel, 'the authoritative value survives').toBe('/r')
  })

  it('still seeds the toplevel when the dirs match', () => {
    const seed = resolveOptimisticGitInfo(
      agent({ gitToplevel: '/r', workingDir: '/r' }),
      { workingDir: '/r' },
    )
    expect(seed.gitToplevel).toBe('/r')
  })
})

describe('planOptimisticRepoGit', () => {
  const activeOn = (workerId: string) => agent({ workerId, gitToplevel: '/r', workingDir: '/r' })
  const seedSource = (store: ReturnType<typeof createRepoGitStore>, extra: Record<string, unknown> = {}) =>
    store.upsert(repoKey('w1', '/r'), {
      workerId: 'w1',
      toplevel: '/r',
      branch: 'main',
      originUrl: 'git@example.com:o/r.git',
      repositoryKey: 'example.com/o/r',
      gitStatusSeen: true,
      ...extra,
    })

  it('copies branch and origin onto a different worker key when dirs match', () => {
    const store = createRepoGitStore()
    seedSource(store)

    planOptimisticRepoGit(store, activeOn('w1'), { workerId: 'w2', workingDir: '/r' }).commit()

    expect(store.get(repoKey('w2', '/r'))?.branch).toBe('main')
    expect(store.get(repoKey('w2', '/r'))?.originUrl).toBe('git@example.com:o/r.git')
    expect(store.get(repoKey('w2', '/r'))?.repositoryKey).toBe('example.com/o/r')
  })

  it('does nothing when the new tab shares the active store key', () => {
    const store = createRepoGitStore()
    seedSource(store)

    planOptimisticRepoGit(store, activeOn('w1'), { workerId: 'w1', workingDir: '/r' }).commit()

    expect(store.get(repoKey('w1', '/r'))?.branch).toBe('main')
  })

  /**
   * The plan resolves the row fields; only `commit` writes. An open whose tab
   * placement is refused never commits, so it leaves no entry that no tab reads
   * and nothing reclaims.
   */
  it('writes nothing until the caller commits', () => {
    const store = createRepoGitStore()
    seedSource(store)

    const plan = planOptimisticRepoGit(store, activeOn('w1'), { workerId: 'w2', workingDir: '/r' })

    expect(plan.fields.gitToplevel, 'the row half is ready immediately').toBe('/r')
    expect(store.get(repoKey('w2', '/r')), 'the store half waits for the tab').toBeUndefined()
  })

  /**
   * A confirmed answer and an unprobed key both leave `branch` and `originUrl`
   * empty, so emptiness alone cannot tell them apart. `gitStatusSeen` can, and
   * without it a guess from another machine overwrites what this worker said.
   */
  it('refuses to overwrite a worker-confirmed branchless repo', () => {
    const store = createRepoGitStore()
    seedSource(store)
    // A detached HEAD on w2 whose short-SHA probe also failed: real repo, no
    // branch name, and the worker said so.
    store.upsert(repoKey('w2', '/r'), {
      workerId: 'w2',
      toplevel: '/r',
      branch: '',
      originUrl: '',
      gitStatusSeen: true,
    })

    planOptimisticRepoGit(store, activeOn('w1'), { workerId: 'w2', workingDir: '/r' }).commit()

    expect(store.get(repoKey('w2', '/r'))?.branch, 'the worker answered; a guess must not outrank it').toBe('')
  })

  it('still fills a key nothing has probed yet', () => {
    const store = createRepoGitStore()
    seedSource(store)
    // An optimistic stamp with no status behind it: not a worker answer.
    store.upsert(repoKey('w2', '/r'), {
      workerId: 'w2',
      toplevel: '/r',
      branch: '',
      originUrl: '',
    })

    planOptimisticRepoGit(store, activeOn('w1'), { workerId: 'w2', workingDir: '/r' }).commit()

    expect(store.get(repoKey('w2', '/r'))?.branch).toBe('main')
  })
})

/**
 * The seed for a terminal this client just opened. Both open paths (the tab-bar
 * button and the two dialogs) go through here so they cannot disagree about the
 * same moment in a terminal's life — they did, and the dialog path was wrong.
 */
describe('openedTerminalMetadata', () => {
  // A READY seed is not merely optimistic, it is STICKY: applyTerminalStatusChange's
  // STARTING arm refuses to move a tab that already reads READY, so every phase
  // label is dropped AND the later READY arm no-ops too. With `hydrated` set,
  // nothing re-asks. STARTING is self-correcting on all of those paths.
  it('seeds STARTING so a later phase broadcast is not blocked', () => {
    expect(openedTerminalMetadata({ title: 'Terminal Ada', workingDir: '/w' }).terminalStatus)
      .toBe(TerminalStatus.STARTING)
  })

  it('marks the tab hydrated, because the OpenTerminal response IS the answer', () => {
    expect(openedTerminalMetadata({ title: 't', workingDir: '/w' }).hydrated).toBe(true)
  })

  // `effectiveGitDir` is `shellStartDir || workingDir`, so writing the key
  // unconditionally would change what the optimistic git seed resolves against
  // for the caller that does not track one.
  it('omits shellStartDir when the caller has none, and defaults it to workingDir when it does', () => {
    expect('shellStartDir' in openedTerminalMetadata({ title: 't', workingDir: '/w' })).toBe(false)
    expect(openedTerminalMetadata({ title: 't', workingDir: '/w', shellStartDir: '' }).shellStartDir).toBe('/w')
    expect(openedTerminalMetadata({ title: 't', workingDir: '/w', shellStartDir: '/s' }).shellStartDir).toBe('/s')
  })
})

describe('tabDetails', () => {
  it('shows a distinct live terminal title alongside the display title', () => {
    expect(tabDetails(terminal({ title: 'My Shell', ptyTitle: 'vim src/app.ts' }), 0)).toMatchObject({
      title: 'My Shell',
      terminalTitle: 'vim src/app.ts',
    })
  })

  it('omits repeated or absent live titles and empty metadata', () => {
    for (const tab of [
      terminal({ title: 'Shell', ptyTitle: '' }),
      terminal({ title: 'Shell', ptyTitle: 'Shell' }),
      terminal({ ptyTitle: 'Shell' }),
      agent({ title: 'Shell' }),
      file({ title: 'Shell', filePath: '/repo/notes.txt' }),
    ]) {
      expect(tabDetails(tab, 0)).toEqual({
        title: 'Shell',
        terminalTitle: undefined,
        metadata: '',
        badge: undefined,
        description: undefined,
      })
    }
  })

  it('combines pins, child counts and status without reporting a missing percentage as zero', () => {
    const tab = agent({ pinned: true, tabStatus: { text: 'Working', tone: 'neutral', progressPercent: undefined } })
    expect(tabDetails(tab, 1)).toMatchObject({
      metadata: 'Pinned · 1 child tab',
      description: 'Pinned, 1 child tab, Working',
    })
    expect(tabDetails(agent(), 2000).metadata).toBe('2000 child tabs')
    expect(tabDetails(agent({ pinned: true }), 0).metadata).toBe('Pinned')
  })
})

describe('tabProgressView', () => {
  it('derives clamped determinate progress and semantic tones from terminal OSC 9;4', () => {
    expect(tabProgressView(terminal({ progressPercent: 150, progressState: TerminalProgress_State.NORMAL }))).toEqual({
      percent: 100,
      indeterminate: false,
      tone: 'neutral',
      label: 'Terminal progress',
      valueText: '100%',
    })
    expect(tabProgressView(terminal({ progressPercent: -5, progressState: TerminalProgress_State.PAUSED }))).toEqual({
      percent: 0,
      indeterminate: false,
      tone: 'warning',
      label: 'Terminal progress',
      valueText: '0%',
    })
    expect(tabProgressView(terminal({ progressPercent: 30, progressState: TerminalProgress_State.ERROR }))).toEqual({
      percent: 30,
      indeterminate: false,
      tone: 'error',
      label: 'Terminal progress',
      valueText: '30%',
    })
  })

  it('states indeterminate OSC 9;4 progress with no percent', () => {
    expect(tabProgressView(terminal({
      progressPercent: 40,
      progressState: TerminalProgress_State.INDETERMINATE,
    }))).toEqual({
      percent: undefined,
      indeterminate: true,
      tone: 'neutral',
      label: 'Terminal progress',
      valueText: 'In progress',
    })
  })

  it('prefers explicit tabStatus progress over terminal OSC 9;4 and falls back when tabStatus has none', () => {
    expect(tabProgressView(terminal({
      progressPercent: 80,
      progressState: TerminalProgress_State.NORMAL,
      tabStatus: { text: 'Migrating rows', progressPercent: 40, tone: 'warning' },
    }))).toEqual({
      percent: 40,
      indeterminate: false,
      tone: 'warning',
      label: 'Migrating rows',
      valueText: '40%',
    })

    // Clamps out-of-range tabStatus percentages and preserves explicit 0%.
    expect(tabProgressView(terminal({
      tabStatus: { text: 'Starting', progressPercent: 0, tone: 'neutral' },
    }))).toEqual({
      percent: 0,
      indeterminate: false,
      tone: 'neutral',
      label: 'Starting',
      valueText: '0%',
    })
    expect(tabProgressView(terminal({
      tabStatus: { text: 'Over', progressPercent: 150, tone: 'success' },
    }))?.percent).toBe(100)
    expect(tabProgressView(terminal({
      tabStatus: { text: 'Under', progressPercent: -10, tone: 'error' },
    }))?.percent).toBe(0)

    expect(tabProgressView(terminal({
      progressPercent: undefined,
      progressState: TerminalProgress_State.NORMAL,
      tabStatus: { text: 'Waiting', progressPercent: undefined, tone: 'neutral' },
    }))).toEqual({
      percent: 0,
      indeterminate: false,
      tone: 'neutral',
      label: 'Terminal progress',
      valueText: '0%',
    })
  })

  it('returns undefined when neither tabStatus nor terminal OSC 9;4 reports progress', () => {
    expect(tabProgressView(terminal({ progressState: TerminalProgress_State.UNSPECIFIED }))).toBeUndefined()
    expect(tabProgressView(terminal({ progressState: undefined }))).toBeUndefined()
    expect(tabProgressView(file())).toBeUndefined()
  })
})

/**
 * `rootAgentIdFor` walks an agent's parentAgentId chain up to the root, with a
 * visited-set cycle guard. It keys the per-root background-task registry, and a
 * cycle (or an unbounded walk) would hang the registry lookup at startup.
 */
describe('rootAgentIdFor', () => {
  it('walks a parentAgentId chain up to the root id', () => {
    // grand <- parent <- child; each lookup returns the next tab up.
    const tabs = new Map<string, AgentTab>([
      [
        'child',
        {
          type: TabType.AGENT,
          id: 'child',
          workspaceId: 'ws-1',
          parentAgentId: 'parent',
        },
      ],
      [
        'parent',
        {
          type: TabType.AGENT,
          id: 'parent',
          workspaceId: 'ws-1',
          parentAgentId: 'grand',
        },
      ],
      [
        'grand',
        { type: TabType.AGENT, id: 'grand', workspaceId: 'ws-1' },
      ], // root
    ])
    const get = (id: string) => tabs.get(id)

    expect(rootAgentIdFor(get, 'child')).toBe('grand')
    // Mid-chain start still reaches the same root.
    expect(rootAgentIdFor(get, 'parent')).toBe('grand')
  })

  it('returns the dangling parent id when the chain ends at an unknown parent', () => {
    // child points at a parent the hydration has not delivered yet. The impl
    // returns the LAST id it walked (the unresolvable parent), NOT the input
    // id -- the docstring's "falls back to agentId" wording describes the cycle
    // arm, not this one. The divergence is observationally harmless: the result
    // keys the background-task registry, and neither the dangling parent id nor
    // the input child id is a real root, so both miss the registry the same way.
    const tabs = new Map<string, AgentTab>([
      [
        'child',
        {
          type: TabType.AGENT,
          id: 'child',
          workspaceId: 'ws-1',
          parentAgentId: 'missing',
        },
      ],
    ])
    expect(rootAgentIdFor((id: string) => tabs.get(id), 'child')).toBe('missing')
  })

  it('returns the input id when the tab has no parentAgentId (itself a root)', () => {
    const tabs = new Map<string, AgentTab>([
      [
        'root',
        { type: TabType.AGENT, id: 'root', workspaceId: 'ws-1' },
      ],
    ])
    expect(rootAgentIdFor((id: string) => tabs.get(id), 'root')).toBe('root')
  })

  it('returns the input id when getAgentTab returns undefined for the starting id', () => {
    // A tab id the projection has no record of at all -- the cycle guard's
    // other early-out (no tab -> no parent -> return current).
    expect(rootAgentIdFor(() => undefined, 'ghost')).toBe('ghost')
  })

  it('terminates on a cycle and returns the input id (does not infinite-loop)', () => {
    // A -> B -> A: a corrupted/circular chain. The visited-set guard must
    // break the loop and fall back to the input rather than spin forever.
    const tabs = new Map<string, AgentTab>([
      [
        'A',
        {
          type: TabType.AGENT,
          id: 'A',
          workspaceId: 'ws-1',
          parentAgentId: 'B',
        },
      ],
      [
        'B',
        {
          type: TabType.AGENT,
          id: 'B',
          workspaceId: 'ws-1',
          parentAgentId: 'A',
        },
      ],
    ])
    expect(rootAgentIdFor((id: string) => tabs.get(id), 'A')).toBe('A')
  })

  it('breaks a longer cycle that returns to the start after several hops', () => {
    // A -> B -> C -> A: the guard catches the revisit on the fourth lookup.
    const tabs = new Map<string, AgentTab>([
      [
        'A',
        {
          type: TabType.AGENT,
          id: 'A',
          workspaceId: 'ws-1',
          parentAgentId: 'B',
        },
      ],
      [
        'B',
        {
          type: TabType.AGENT,
          id: 'B',
          workspaceId: 'ws-1',
          parentAgentId: 'C',
        },
      ],
      [
        'C',
        {
          type: TabType.AGENT,
          id: 'C',
          workspaceId: 'ws-1',
          parentAgentId: 'A',
        },
      ],
    ])
    expect(rootAgentIdFor((id: string) => tabs.get(id), 'A')).toBe('A')
  })

  it('prefers the wire-provided rootAgentId over walking the chain', () => {
    // The backend resolves the root server-side and sends it on AgentInfo; the
    // frontend trusts it rather than re-deriving from a partially-hydrated chain.
    // A grandchild whose intermediate parent is unhydrated still resolves to the
    // real root via its own rootAgentId.
    const tabs = new Map<string, AgentTab>([
      [
        'gc',
        {
          type: TabType.AGENT,
          id: 'gc',
          workspaceId: 'ws-1',
          parentAgentId: 'c',
          rootAgentId: 'root-1',
        },
      ],
    ])
    expect(rootAgentIdFor((id: string) => tabs.get(id), 'gc')).toBe('root-1')
  })
})

/**
 * `descendantAgentTabs` is what makes a subagent tab close with the tab that
 * spawned it. A child owns no process, so a subtree left behind is a set of
 * transcripts nothing can add to, hanging off a parent row that is gone.
 */
describe('descendantAgentTabs', () => {
  const agent = (id: string, parentAgentId?: string): Tab =>
    ({
      type: TabType.AGENT,
      id,
      workspaceId: 'ws-1',
      parentAgentId,
    } as Tab)
  const ids = (tabs: readonly Tab[], id: string) => descendantAgentTabs(tabs, id).map(t => t.id)

  it('returns nothing for an agent with no children', () => {
    expect(ids([
      agent('root'),
      agent('other'),
    ], 'root')).toEqual([])
  })

  it('returns nothing for an empty tab list', () => {
    expect(descendantAgentTabs([], 'root')).toEqual([])
  })

  it('returns every child of the agent', () => {
    const tabs = [
      agent('root'),
      agent('c1', 'root'),
      agent('c2', 'root'),
    ]
    expect(new Set(ids(tabs, 'root'))).toEqual(new Set(['c1', 'c2']))
  })

  // Deepest first, so each tab closes before the one that placed it.
  it('returns a grandchild before its own parent', () => {
    const tabs = [
      agent('root'),
      agent('c1', 'root'),
      agent('gc', 'c1'),
    ]
    expect(ids(tabs, 'root')).toEqual(['gc', 'c1'])
  })

  it('never includes the agent itself', () => {
    const tabs = [
      agent('root'),
      agent('c1', 'root'),
    ]
    expect(ids(tabs, 'root')).not.toContain('root')
  })

  it('returns only what is below the given agent, not a sibling branch', () => {
    const tabs = [
      agent('root'),
      agent('a'),
      agent('c1', 'root'),
      agent('c2', 'a'),
    ]
    expect(ids(tabs, 'root')).toEqual(['c1'])
  })

  // A child whose parent is not in the list is not this agent's descendant. It
  // stays open, matching what the sidebar draws for it -- a top-level row.
  it('ignores a child whose parent is absent from the list', () => {
    expect(ids([
      agent('root'),
      agent('orphan', 'gone'),
    ], 'root')).toEqual([])
  })

  // A TERMINAL and an AGENT tab can share an id, and only an AGENT is ever a
  // parent, so a non-agent tab must never be swept in as one.
  it('never returns a non-agent tab', () => {
    const tabs = [
      agent('root'),
      agent('c1', 'root'),
      { type: TabType.TERMINAL, id: 'c1', workspaceId: 'ws-1' } as Tab,
    ]
    const result = descendantAgentTabs(tabs, 'root')
    expect(result).toHaveLength(1)
    expect(result[0]?.type).toBe(TabType.AGENT)
  })

  // The worker cannot produce a cycle (parent_agent_id is a DAG rooted at a main
  // agent), but a walk that recursed forever would hang the close, so the guard
  // has to hold regardless.
  it('terminates on a cycle rather than recursing forever', () => {
    // root -> a -> b, and b claims a as its child again. The revisit of `a` is
    // what the visited set has to catch; without it the walk never returns.
    const tabs = [
      agent('root'),
      agent('a', 'root'),
      agent('b', 'a'),
    ]
    const cyclic = [
      ...tabs,
      {
        type: TabType.AGENT,
        id: 'a',
        workspaceId: 'ws-1',
        parentAgentId: 'b',
      } as Tab,
    ]
    expect(ids(cyclic, 'root')).toEqual(['b', 'a'])
  })

  it('terminates when a tab claims itself as its own parent', () => {
    // Asked about `self`, the walk finds `self` among its own children. The
    // visited set is seeded with the starting id, so it stops there.
    expect(ids([
      agent('self', 'self'),
    ], 'self')).toEqual([])
  })

  it('returns nothing for an id no tab carries', () => {
    expect(ids([
      agent('root'),
      agent('c1', 'root'),
    ], 'ghost')).toEqual([])
  })
})

describe('isSubagentTab', () => {
  it('treats a canonical native transcript as read-only before hydration', () => {
    const native = { type: TabType.AGENT, nativeRootAgentId: 'root' }
    const child = { type: TabType.AGENT, parentTabId: 'root' }
    expect(isSubagentTab(native)).toBe(true)
    expect(isSteerableAgentTab(native)).toBe(false)
    expect(agentTabSupportsInterrupt(native)).toBe(false)
    expect(isSubagentTab(child)).toBe(false)
    expect(isSteerableAgentTab(child)).toBe(true)
  })

  it('returns true only for an agent tab that carries a parent link', () => {
    expect(isSubagentTab({ type: TabType.AGENT, parentAgentId: 'root' })).toBe(true)
    expect(isSubagentTab({ type: TabType.AGENT })).toBe(false)
  })

  it('returns false for an absent tab and for a non-AGENT tab', () => {
    // Callers hand the result of a lookup straight in, and a TERMINAL tab can
    // share an id with an agent -- so both answers have to be false here rather
    // than at every call site.
    expect(isSubagentTab(undefined)).toBe(false)
    expect(isSubagentTab({ type: TabType.TERMINAL })).toBe(false)
    expect(isSubagentTab({ type: TabType.FILE, parentAgentId: 'root' })).toBe(false)
  })

  it('treats an empty parent link as no link', () => {
    // AgentInfo.parent_agent_id is an empty string for a root, and the metadata
    // hydration maps it to undefined -- but a caller that passes the wire shape
    // must not read that empty string as a parent.
    expect(isSubagentTab({ type: TabType.AGENT, parentAgentId: '' })).toBe(false)
  })
})

/**
 * `isSteerableAgentTab` controls whether an agent tab's composer is enabled.
 * Roots always steer; children steer only when their provider can drive a
 * subagent conversation. Used to exclude non-steerable children from MRU-agent
 * resolution (mentions/quotes never target a read-only transcript).
 */
describe('isSteerableAgentTab', () => {
  it('returns false for a non-AGENT tab', () => {
    // The type guard short-circuits before any other field is consulted.
    expect(isSteerableAgentTab({ type: TabType.FILE, agentProvider: AgentProvider.CODEX })).toBe(false)
    expect(isSteerableAgentTab({ type: TabType.TERMINAL })).toBe(false)
  })

  it('returns true for a root agent tab (no parentAgentId)', () => {
    expect(isSteerableAgentTab({ type: TabType.AGENT })).toBe(true)
    expect(isSteerableAgentTab({ type: TabType.AGENT, acceptsMessages: false })).toBe(true)
  })

  it('returns true for a child with acceptsMessages === true (backend-authoritative)', () => {
    expect(
      isSteerableAgentTab({ type: TabType.AGENT, parentAgentId: 'root', acceptsMessages: true }),
    ).toBe(true)
  })

  it('returns false for a child with acceptsMessages === false (read-only transcript)', () => {
    expect(
      isSteerableAgentTab({ type: TabType.AGENT, parentAgentId: 'root', acceptsMessages: false }),
    ).toBe(false)
  })

  it('falls back to the provider for an unhydrated child: a provider with supportsSubagentSend is optimistically steerable', () => {
    // acceptsMessages is unset (optimistic state before hydration). The fallback
    // routes through the provider plugin's supportsSubagentSend so the single
    // source of truth is the plugin, not a hardcoded provider check.
    __resetProviderRegistryForTest()
    registerProvider(AgentProvider.CODEX, {
      transcript: {
        classify: () => ({} as never),
        spanRole: () => 'other',
        extractRow: () => null,
        extractDivider: () => null,
      },
      configuration: { supportsSubagentSend: true },
    })
    expect(
      isSteerableAgentTab({ type: TabType.AGENT, parentAgentId: 'root', agentProvider: AgentProvider.CODEX }),
    ).toBe(true)
  })

  it('returns false for an unhydrated child of a provider without supportsSubagentSend', () => {
    // Claude/ACP children do not steer; before hydration they are treated as
    // read-only rather than optimistically enabling a composer that may not work.
    __resetProviderRegistryForTest()
    registerProvider(AgentProvider.CLAUDE_CODE, {
      transcript: {
        classify: () => ({} as never),
        spanRole: () => 'other',
        extractRow: () => null,
        extractDivider: () => null,
      },
    })
    expect(
      isSteerableAgentTab({ type: TabType.AGENT, parentAgentId: 'root', agentProvider: AgentProvider.CLAUDE_CODE }),
    ).toBe(false)
    expect(
      isSteerableAgentTab({ type: TabType.AGENT, parentAgentId: 'root' }),
    ).toBe(false)
  })

  it('lets acceptsMessages win over the provider fallback when both are present', () => {
    // A CODEX child that the backend says is NOT steerable must read false --
    // the authoritative flag overrides the optimistic provider default.
    expect(
      isSteerableAgentTab({
        type: TabType.AGENT,
        parentAgentId: 'root',
        acceptsMessages: false,
        agentProvider: AgentProvider.CODEX,
      }),
    ).toBe(false)
  })
})

describe('agentTabSupportsInterrupt', () => {
  it('keeps roots interruptible and rejects a non-agent tab', () => {
    expect(agentTabSupportsInterrupt({ type: TabType.AGENT })).toBe(true)
    expect(agentTabSupportsInterrupt({ type: TabType.FILE })).toBe(false)
    expect(agentTabSupportsInterrupt(undefined)).toBe(false)
  })

  // The worker decides from the provider's own capability, independently of
  // direct input: a Codex child takes no message, and it can still be stopped.
  it('follows the worker\'s answer for a child tab', () => {
    expect(agentTabSupportsInterrupt({ type: TabType.AGENT, parentAgentId: 'root', acceptsInterrupt: true })).toBe(true)
    expect(agentTabSupportsInterrupt({ type: TabType.AGENT, parentAgentId: 'root', acceptsInterrupt: false })).toBe(false)
  })

  // A child tab hydrates after it opens. Until the worker answers, it offers no
  // Interrupt control rather than a control that the worker may refuse.
  it('offers no interrupt for a child tab that the worker has not described', () => {
    expect(agentTabSupportsInterrupt({ type: TabType.AGENT, parentAgentId: 'root' })).toBe(false)
  })

  it('keeps a root interruptible whatever the field states', () => {
    expect(agentTabSupportsInterrupt({ type: TabType.AGENT, acceptsInterrupt: false })).toBe(true)
  })
})

// The two predicates every surface that renders a tab row asks before it draws
// a control. They live here rather than in the tab strip and the sidebar tree
// because those two render the SAME tabs, and a copy each is how they came to
// disagree -- the strip refused what the tree still offered.
describe('canCloseTab and canRenameTab', () => {
  const agent = { type: TabType.AGENT, id: 'a-1' } as Tab
  const terminal = { type: TabType.TERMINAL, id: 't-1' } as Tab
  const file = { type: TabType.FILE, id: 'f-1' } as Tab
  const image = { type: TabType.IMAGE, id: 'i-1' } as Tab
  const browserTab = { type: TabType.BROWSER, id: 'b-1' } as Tab

  it('closes every kind while the workspace is not archived', () => {
    for (const tab of [agent, terminal, file, image, browserTab])
      expect(canCloseTab(false, tab)).toBe(true)
  })

  it('renames a process-backed tab while the workspace is not archived', () => {
    expect(canRenameTab(false, agent)).toBe(true)
    expect(canRenameTab(false, terminal)).toBe(true)
  })

  it('refuses to close every tab type in an archived workspace', () => {
    for (const tab of [agent, terminal, file, image, browserTab])
      expect(canCloseTab(true, tab)).toBe(false)
  })

  // A payload-backed tab takes its title from what it SHOWS, so a user-typed
  // name has nothing to hold -- archived or not.
  it('never renames a payload-backed tab', () => {
    expect(canRenameTab(false, file)).toBe(false)
    expect(canRenameTab(false, image)).toBe(false)
    expect(canRenameTab(true, file)).toBe(false)
  })

  // A Browser tab is named by its page, so a typed name would hide the page
  // that the user looks at.
  it('never renames a browser tab', () => {
    expect(canRenameTab(false, browserTab)).toBe(false)
    expect(canRenameTab(undefined, browserTab)).toBe(false)
  })

  it('refuses every rename in an archived workspace', () => {
    expect(canRenameTab(true, agent)).toBe(false)
    expect(canRenameTab(true, terminal)).toBe(false)
  })

  // `undefined` is what a surface that never learned the flag passes. It must
  // read as "not archived" rather than blocking every control.
  it('treats an absent archived flag as not archived', () => {
    expect(canCloseTab(undefined, agent)).toBe(true)
    expect(canRenameTab(undefined, agent)).toBe(true)
  })

  it('refuses to close a pinned tab', () => {
    expect(canCloseTab(false, { pinned: true })).toBe(false)
    expect(canCloseTab(false, { pinned: false })).toBe(true)
    expect(canCloseTab(true, { pinned: false })).toBe(false)
  })
})

describe('withoutLiveStatusFields', () => {
  const full: Partial<AgentTab> = {
    workerId: 'w1',
    workingDir: '/repo',
    title: 'Agent Liz',
    agentStatus: AgentStatus.STARTING,
    agentSessionId: 's1',
    resumeHandle: '/sessions/s1.jsonl',
    queuedInputDispatch: QueuedInputDispatch.STEER,
    startupError: 'e',
    startupMessage: 'Starting Claude Code…',
    startupPrompt: create(AgentStartupPromptSchema, { promptId: 'p1', title: 'Keychain' }),
    optionValues: { model: 'opus' },
  }

  it('removes every lifecycle field that a live status event owns', () => {
    const kept = withoutLiveStatusFields(full)
    for (const key of LIVE_STATUS_FIELDS)
      expect(key in kept, `${key} stays out`).toBe(false)
  })

  it('keeps the identity and the settings of the tab', () => {
    expect(withoutLiveStatusFields(full)).toEqual({
      workerId: 'w1',
      workingDir: '/repo',
      title: 'Agent Liz',
      optionValues: { model: 'opus' },
    })
  })

  it('does not change its argument', () => {
    const before = { ...full }
    withoutLiveStatusFields(full)
    expect(full).toEqual(before)
  })

  it('accepts fields that carry none of them', () => {
    expect(withoutLiveStatusFields({})).toEqual({})
  })

  it('removes the lifecycle fields that protoToAgentTabFields writes from a reply', () => {
    const fields = protoToAgentTabFields(createRepoGitStore(), 'w1', create(AgentInfoSchema, {
      id: 'a1',
      status: AgentStatus.STARTING,
      agentSessionId: 's1',
      resumeHandle: '/sessions/s1.jsonl',
      startupMessage: 'Starting Claude Code…',
      queuedInputDispatch: QueuedInputDispatch.STEER,
      title: 'Agent Liz',
    }))
    expect(Object.keys(fields)).toEqual(expect.arrayContaining([
      ...LIVE_STATUS_FIELDS.filter(k => k !== 'startupError'),
    ]))

    const kept = withoutLiveStatusFields(fields)
    for (const key of LIVE_STATUS_FIELDS)
      expect(key in kept, `${key} stays out`).toBe(false)
    expect(kept.title).toBe('Agent Liz')
  })

  it('copies startupPrompt when present, clears to null when absent, and forwards it via agentTabToInfo', () => {
    const prompt = create(AgentStartupPromptSchema, {
      promptId: 'p-1',
      title: 'macOS Keychain access required',
      steps: ['Click Proceed.'],
    })
    const withPrompt = protoToAgentTabFields(createRepoGitStore(), 'w1', create(AgentInfoSchema, {
      id: 'a1',
      status: AgentStatus.STARTING,
      startupPrompt: prompt,
    }))
    expect(withPrompt.startupPrompt).toEqual(prompt)

    const withoutPrompt = protoToAgentTabFields(createRepoGitStore(), 'w1', create(AgentInfoSchema, {
      id: 'a1',
      status: AgentStatus.STARTING,
    }))
    expect(withoutPrompt.startupPrompt).toBeNull()
    expect(LIVE_STATUS_FIELDS).toContain('startupPrompt')

    const info = agentTabToInfo({
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      agentProvider: AgentProvider.ZCODE,
      agentStatus: AgentStatus.STARTING,
      startupPrompt: prompt,
    })
    expect(info?.startupPrompt).toEqual(prompt)
    expect(agentTabToInfo({
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      agentProvider: AgentProvider.ZCODE,
      agentStatus: AgentStatus.STARTING,
      startupPrompt: null,
    })?.startupPrompt).toBeUndefined()
  })
})

describe('withoutLiveCatalogFields', () => {
  const full: Partial<AgentTab> = {
    workerId: 'w1',
    workingDir: '/repo',
    title: 'Agent Liz',
    agentStatus: AgentStatus.ACTIVE,
    agentSessionId: 's1',
    optionGroups: [
      create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'opus' }),
    ],
    optionValues: { model: 'opus' },
  }

  it('removes the catalog and the current values that a live event owns', () => {
    const kept = withoutLiveCatalogFields(full)
    for (const key of LIVE_CATALOG_FIELDS)
      expect(key in kept, `${key} stays out`).toBe(false)
  })

  it('keeps the identity and the lifecycle of the tab', () => {
    expect(withoutLiveCatalogFields(full)).toEqual({
      workerId: 'w1',
      workingDir: '/repo',
      title: 'Agent Liz',
      agentStatus: AgentStatus.ACTIVE,
      agentSessionId: 's1',
    })
  })

  it('does not change its argument', () => {
    const before = { ...full }
    withoutLiveCatalogFields(full)
    expect(full).toEqual(before)
  })

  it('accepts fields that carry none of them', () => {
    expect(withoutLiveCatalogFields({})).toEqual({})
  })

  it('removes the catalog fields that protoToAgentTabFields writes from a reply', () => {
    const fields = protoToAgentTabFields(createRepoGitStore(), 'w1', create(AgentInfoSchema, {
      id: 'a1',
      title: 'Agent Liz',
      optionGroups: [
        create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'opus' }),
      ],
    }))
    expect(Object.keys(fields)).toEqual(expect.arrayContaining([...LIVE_CATALOG_FIELDS]))

    const kept = withoutLiveCatalogFields(fields)
    for (const key of LIVE_CATALOG_FIELDS)
      expect(key in kept, `${key} stays out`).toBe(false)
    expect(kept.title).toBe('Agent Liz')
  })

  // `deriveOptionGroupTabFields` is the one producer of the catalog fields. A field
  // that it writes and the list misses would let an older reply overwrite it.
  it('lists exactly the fields that deriveOptionGroupTabFields writes', () => {
    const written = new Set<string>()
    for (const groups of [
      [
        create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'opus' }),
      ],
      [
        create(AvailableOptionGroupSchema, { id: 'model' }),
      ],
    ]) {
      for (const key of Object.keys(deriveOptionGroupTabFields(groups)))
        written.add(key)
    }
    expect([...written].sort()).toEqual([...LIVE_CATALOG_FIELDS].sort())
  })
})

describe('withoutClientHeldTerminalFields', () => {
  const reply = () => terminalMetadata('w1', create(TerminalInfoSchema, {
    terminalId: 't1',
    status: TerminalStatus.READY,
    title: 'zsh',
    cols: 80,
    rows: 24,
    screen: new Uint8Array([104, 105]),
    screenEndOffset: 2n,
  }))

  it('keeps the whole reply for a row that holds nothing', () => {
    expect(withoutClientHeldTerminalFields(reply(), undefined)).toEqual(reply())
    expect(withoutClientHeldTerminalFields(reply(), {})).toEqual(reply())
  })

  it('drops the screen with the cursor, because the two describe the same bytes', () => {
    const kept = withoutClientHeldTerminalFields(reply(), { lastOffset: 700 })

    expect('lastOffset' in kept).toBe(false)
    expect('screen' in kept).toBe(false)
    expect(kept).toMatchObject({ cols: 80, rows: 24 })
  })

  it('counts a cursor of zero as held', () => {
    const kept = withoutClientHeldTerminalFields(reply(), { lastOffset: 0 })

    expect('lastOffset' in kept).toBe(false)
    expect('screen' in kept).toBe(false)
  })

  it('drops only the part of the size that the row holds', () => {
    const kept = withoutClientHeldTerminalFields(reply(), { cols: 132 })

    expect('cols' in kept).toBe(false)
    expect(kept.rows).toBe(24)
    expect(kept.lastOffset).toBe(2)
  })

  it('keeps what the worker owns', () => {
    const kept = withoutClientHeldTerminalFields(reply(), { lastOffset: 700, cols: 132, rows: 40 })

    expect(kept).toEqual({
      workerId: 'w1',
      terminalStatus: TerminalStatus.READY,
      scratchId: '',
      startupError: '',
      startupMessage: '',
      title: 'zsh',
      contentReady: true,
    })
  })

  it('does not change its argument', () => {
    const fields = reply()
    const before = { ...fields }
    withoutClientHeldTerminalFields(fields, { lastOffset: 700, cols: 132, rows: 40 })
    expect(fields).toEqual(before)
  })
})

describe('keepLiveTerminalStatus', () => {
  const reply = (over: MessageInitShape<typeof TerminalInfoSchema> = {}) =>
    terminalMetadata('w1', create(TerminalInfoSchema, {
      terminalId: 't1',
      status: TerminalStatus.STARTING,
      startupMessage: 'Starting zsh…',
      title: 'zsh',
      workingDir: '/repo',
      shellStartDir: '/repo',
      cols: 132,
      rows: 40,
      screen: new Uint8Array([104, 105]),
      screenEndOffset: 2n,
      gitStatus: create(GitRepoStatusSchema, { toplevel: '/repo', branch: 'main' }),
      ...over,
    }))

  it('removes every lifecycle field that a live status event owns', () => {
    const kept = keepLiveTerminalStatus(reply())
    for (const key of TERMINAL_LIVE_STATUS_FIELDS)
      expect(key in kept, `${key} stays out`).toBe(false)
  })

  it('keeps what a live status event does not own', () => {
    const kept = keepLiveTerminalStatus(reply())
    expect(kept).toEqual({
      workerId: 'w1',
      title: 'zsh',
      scratchId: '',
      workingDir: '/repo',
      shellStartDir: '/repo',
      cols: 132,
      rows: 40,
      screen: new Uint8Array([104, 105]),
      lastOffset: 2,
      contentReady: true,
      gitToplevel: '/repo',
    })
  })

  it('removes the lifecycle fields of a STARTUP_FAILED reply too', () => {
    const kept = keepLiveTerminalStatus(reply({ status: TerminalStatus.STARTUP_FAILED, startupError: 'no such shell', startupMessage: '' }))
    for (const key of TERMINAL_LIVE_STATUS_FIELDS)
      expect(key in kept, `${key} stays out`).toBe(false)
  })

  // An EXITED reply has no special standing: the live event is newer here too.
  it('removes the lifecycle fields of an EXITED reply too', () => {
    const fields = reply({ status: TerminalStatus.EXITED, startupMessage: '' })
    expect(fields.terminalStatus).toBe(TerminalStatus.EXITED)

    const kept = keepLiveTerminalStatus(fields)
    for (const key of TERMINAL_LIVE_STATUS_FIELDS)
      expect(key in kept, `${key} stays out`).toBe(false)
  })

  it('does not change its argument', () => {
    const fields = reply()
    const before = { ...fields }
    keepLiveTerminalStatus(fields)
    expect(fields).toEqual(before)
  })
})
