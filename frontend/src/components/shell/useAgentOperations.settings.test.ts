import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workspaceBootstrapTimeoutMs } from '~/api/transport'
import { showWarnToast } from '~/components/common/Toast'
import { AgentOptionSettlementState, AvailableOptionGroupSchema, AvailableOptionSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { emitAddTab } from '~/stores/tabOps'
import { installTestBridge } from '~/test-support/crdtBridge'
import { createTestTabStores } from '~/test-support/tabStores'

// Drives the optimistic-vs-settled reconciliation: the mock stands in for the
// worker, mutating the tab's catalog mid-RPC (what the status push does) before
// resolving the response.
const updateAgentSettings = vi.fn()

function confirmedResponse(values: Record<string, string | undefined>) {
  return {
    optionSettlements: Object.fromEntries(Object.entries(values).map(([axis, value]) => [
      axis,
      {
        state: AgentOptionSettlementState.CONFIRMED,
        ...(value === undefined
          ? {}
          : { value }),
      },
    ])),
  }
}

function unresolvedResponse(...axes: string[]) {
  return {
    optionSettlements: Object.fromEntries(axes.map(axis => [
      axis,
      {
        state: AgentOptionSettlementState.UNRESOLVED,
      },
    ])),
  }
}

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    updateAgentSettings: (workerId: string, req: unknown, opts?: unknown) => updateAgentSettings(workerId, req, opts),
  },
}))

// The rollback path surfaces a toast; stub it so the failure-case test doesn't
// reach the real DOM-bound toast renderer.
vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
}))

const { useAgentOperations } = await import('./useAgentOperations')

function opt(id: string, name: string) {
  return create(AvailableOptionSchema, { id, name })
}

function modelGroup(currentValue: string) {
  return create(AvailableOptionGroupSchema, {
    id: 'model',
    label: 'Model',
    order: 10,
    mutable: true,
    currentValue,
    defaultValue: 'default',
    options: [
      opt('default', 'Default (recommended)'),
      opt('fable[1m]', 'Fable 5'),
      opt('opus[1m]', 'Opus (1M context)'),
      opt('sonnet', 'Sonnet'),
    ],
  })
}

function effortGroup(ids: string[], currentValue: string, defaultValue: string) {
  return create(AvailableOptionGroupSchema, {
    id: 'effort',
    label: 'Effort',
    order: 20,
    mutable: true,
    currentValue,
    defaultValue,
    options: ids.map(id => opt(id, id)),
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

// The tab's starting catalog before any switch (running on Opus[1m] at xhigh). The
// reconcile now reads the settled values from the RPC reply, not this catalog, so the
// tests drive resolved settings through updateAgentSettings' settlements.
function opusCatalog(): AvailableOptionGroup[] {
  return [
    modelGroup('opus[1m]'),
    effortGroup([
      'auto',
      'high',
      'xhigh',
      'ultracode',
      'max',
    ], 'xhigh', 'high'),
    permissionGroup,
  ]
}

type Stores = ReturnType<typeof createTestTabStores>

/**
 * Seed one agent tab and return the store bundle.
 *
 * Only its metadata matters here (`optionValues` / `optionGroups`), but the
 * hook reads a joined `Tab`, so the placement op has to be emitted too — an
 * agent absent from the projection is invisible to `view.getAgentTab` no matter
 * what metadata it has.
 */
function seedAgent(meta: Record<string, unknown>): Stores {
  const harness = installTestBridge({ workspaceId: 'ws-1' })
  const stores = createTestTabStores('ws-1')
  emitAddTab({
    type: TabType.AGENT,
    id: 'a1',
    tileId: harness.rootTileId,
    position: 'a',
    workerId: 'w1',
  })
  stores.metadata.patch('a1', meta)
  return stores
}

function stubProps(stores: Stores) {
  return {
    view: stores.view,
    metadata: stores.metadata,
    selection: stores.selection,
    getActiveWorkspaceId: () => 'ws-1',
    settingsLoading: {
      start: () => {},
      stop: () => {},
    },
    getCurrentTabContext: () => ({ workerId: '', workingDir: '' }),
    agentSessionStore: {},
    agentInputQueueStore: {
      clearAgent: () => {},
    },
    chatStore: {},
    controlStore: {},
    layoutStore: {},
    isActiveWorkspaceMutatable: () => true,
    activeWorkspace: () => null,
    isWorkerAvailableForLaunch: () => true,
    openAgentDraft: vi.fn(),
    setNewAgentLoadingProvider: () => {},
    repoGitStore: createRepoGitStore(),
    releaseAgentComposerActionState: () => {},
  } as unknown as Parameters<typeof useAgentOperations>[0]
}

async function runChange(
  stores: Stores,
  change: { groupKey: string, value: string },
) {
  await createRoot(async (dispose) => {
    const ops = useAgentOperations(stubProps(stores))
    await ops.handleAgentSettingChange('a1', {
      sets: { [change.groupKey]: change.value },
    })
    dispose()
  })
}

describe('useAgentOperations settings reconciliation', () => {
  beforeEach(() => {
    updateAgentSettings.mockReset()
    vi.mocked(showWarnToast).mockClear()
  })

  it('snaps the optimistic account-default sentinel to the settled concrete model', async () => {
    const roots = ['/checkout/z', '/checkout/a']
    const stores = seedAgent({
      workingDir: '/checkout/primary',
      additionalDirs: roots,
      scratchId: '',
      optionValues: { model: 'opus[1m]', effort: 'xhigh', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    const tileId = stores.view.getAgentTab('a1')!.tileId!
    emitAddTab({
      type: TabType.AGENT,
      id: 'a2',
      tileId,
      position: 'b',
      workerId: 'w1',
    })
    stores.metadata.patch('a2', {
      additionalDirs: ['/other/root'],
      optionValues: { model: 'haiku' },
    })
    stores.selection.setActiveById(TabType.AGENT, 'a2')

    // The worker relaunches without --model, the CLI resolves "default" to a concrete
    // Sonnet, and the RPC reply carries the settled options (model + the effort the
    // relaunch reset to). The reconcile reads those directly -- no dependence on the
    // status broadcast arriving first.
    updateAgentSettings.mockResolvedValue(confirmedResponse({ model: 'sonnet', effort: 'high' }))

    await runChange(stores, { groupKey: 'model', value: 'default' })

    expect(updateAgentSettings).toHaveBeenCalledWith(
      'w1',
      {
        agentId: 'a1',
        settings: {
          options: { model: 'default' },
        },
      },
      {
        timeoutMs: workspaceBootstrapTimeoutMs(),
      },
    )
    const tab = stores.view.getAgentTab('a1')
    expect(tab).toMatchObject({
      workingDir: '/checkout/primary',
      additionalDirs: roots,
      scratchId: '',
    })
    expect(stores.view.getAgentTab('a2')).toMatchObject({
      additionalDirs: ['/other/root'],
      optionValues: { model: 'haiku' },
    })
    expect(updateAgentSettings).toHaveBeenCalledOnce()
    // Without the post-RPC reconciliation, the optimistic model would be frozen on
    // "default" (rendered as "Default (recommended)" with no effort group). It must
    // settle on the resolved concrete model instead.
    expect(tab?.optionValues?.model).toBe('sonnet')
    // The effort axis comes back with it (the sentinel carries none), resolved
    // to Sonnet's confirmed level rather than the carried-over xhigh.
    expect(tab?.optionValues?.effort).toBe('high')
  })

  it('leaves a live-apply effort change on its optimistic value (no stale revert)', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', effort: 'high', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    updateAgentSettings.mockResolvedValue(unresolvedResponse('effort'))

    await runChange(stores, { groupKey: 'effort', value: 'max' })

    // An unresolved response preserves the optimistic value.
    expect(stores.view.getAgentTab('a1')?.optionValues?.effort).toBe('max')
  })

  it('reconciles a confirmed non-model option without a later status event', async () => {
    const reasoningGroup = create(AvailableOptionGroupSchema, {
      id: 'reasoning_effort',
      label: 'Reasoning effort',
      order: 20,
      mutable: true,
      currentValue: 'low',
      options: [
        opt('low', 'Low'),
        opt('high', 'High'),
        opt('xhigh', 'Extra high'),
      ],
    })
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', reasoning_effort: 'low' },
      optionGroups: [
        modelGroup('opus[1m]'),
        reasoningGroup,
      ],
    })

    updateAgentSettings.mockResolvedValue(confirmedResponse({ reasoning_effort: 'high' }))

    await runChange(stores, { groupKey: 'reasoning_effort', value: 'xhigh' })

    expect(stores.view.getAgentTab('a1')?.optionValues?.reasoning_effort).toBe('high')
  })

  it('deletes an option when the provider confirms its removal', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', reasoning_effort: 'xhigh' },
      optionGroups: opusCatalog(),
    })
    updateAgentSettings.mockResolvedValue(confirmedResponse({ reasoning_effort: undefined }))

    await runChange(stores, { groupKey: 'reasoning_effort', value: 'high' })

    expect(stores.view.getAgentTab('a1')?.optionValues).not.toHaveProperty('reasoning_effort')
  })

  it('snaps the model but leaves effort untouched when switching to an effort-less model', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', effort: 'xhigh', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    // Switching to Haiku relaunches onto a model with no effort tiers, so the reply's
    // confirmed options carry the concrete model but NO effort key. The reconcile must
    // still snap the optimistic model to Haiku, but with no confirmed effort to read it
    // must leave the prior effort on its value rather than wiping it.
    updateAgentSettings.mockResolvedValue(confirmedResponse({ model: 'haiku' }))

    await runChange(stores, { groupKey: 'model', value: 'haiku' })

    const tab = stores.view.getAgentTab('a1')
    // model and effort live in ONE map: the model snaps to haiku while the prior
    // effort rides along untouched (no effort row to reconcile from). A naive
    // whole-map replacement would have dropped effort -- this guards the spread.
    expect(tab?.optionValues?.model).toBe('haiku')
    expect(tab?.optionValues?.effort).toBe('xhigh')
  })

  // The user changes the model alone, so the request carries the model alone. The browser clamps an
  // effort that the new model lacks for display, and it must never send that clamped value: the
  // worker decides what happens to every other axis and reports each change in its settlements.
  describe('a model switch', () => {
    // Opus and Sonnet offer the same four tiers. Haiku offers no effort axis. Each model option
    // carries its own effort group, as the live catalog does.
    function switchableCatalog(current: string, effort: string): AvailableOptionGroup[] {
      const tiers = () => effortGroup(['auto', 'high', 'xhigh', 'max'], '', 'high')
      const model = create(AvailableOptionGroupSchema, {
        id: 'model',
        label: 'Model',
        order: 10,
        mutable: true,
        currentValue: current,
        options: [
          create(AvailableOptionSchema, {
            id: 'opus[1m]',
            name: 'Opus (1M context)',
            subGroups: [
              tiers(),
            ],
          }),
          create(AvailableOptionSchema, {
            id: 'sonnet',
            name: 'Sonnet',
            subGroups: [
              tiers(),
            ],
          }),
          create(AvailableOptionSchema, { id: 'haiku', name: 'Haiku' }),
        ],
      })
      return current === 'haiku'
        ? [model, permissionGroup]
        : [
            model,
            effortGroup(['auto', 'high', 'xhigh', 'max'], effort, 'high'),
            permissionGroup,
          ]
    }

    it('sends the model alone and keeps an effort that the new model offers', async () => {
      const stores = seedAgent({
        optionValues: { model: 'opus[1m]', effort: 'xhigh', permissionMode: 'default' },
        optionGroups: switchableCatalog('opus[1m]', 'xhigh'),
      })
      // The worker keeps xhigh, so the model is the only axis that it settles.
      updateAgentSettings.mockResolvedValue(confirmedResponse({ model: 'sonnet' }))

      await runChange(stores, { groupKey: 'model', value: 'sonnet' })

      expect(updateAgentSettings).toHaveBeenCalledWith(
        'w1',
        {
          agentId: 'a1',
          settings: {
            options: { model: 'sonnet' },
          },
        },
        {
          timeoutMs: workspaceBootstrapTimeoutMs(),
        },
      )
      const tab = stores.view.getAgentTab('a1')
      expect(tab?.optionValues?.model).toBe('sonnet')
      expect(tab?.optionValues?.effort).toBe('xhigh')
    })

    it('sends the model alone and applies the removal of an effort that the new model lacks', async () => {
      const stores = seedAgent({
        optionValues: { model: 'opus[1m]', effort: 'xhigh', permissionMode: 'default' },
        optionGroups: switchableCatalog('opus[1m]', 'xhigh'),
      })
      // The worker drops the effort of a model with no effort axis and reports the removal.
      updateAgentSettings.mockResolvedValue(confirmedResponse({ model: 'haiku', effort: undefined }))

      await runChange(stores, { groupKey: 'model', value: 'haiku' })

      expect(updateAgentSettings).toHaveBeenCalledWith(
        'w1',
        {
          agentId: 'a1',
          settings: {
            options: { model: 'haiku' },
          },
        },
        {
          timeoutMs: workspaceBootstrapTimeoutMs(),
        },
      )
      const tab = stores.view.getAgentTab('a1')
      expect(tab?.optionValues?.model).toBe('haiku')
      expect(tab?.optionValues).not.toHaveProperty('effort')
    })
  })

  it('rolls back a failed change by deleting the key when it had no prior value', async () => {
    const stores = seedAgent({
      // permissionMode is absent from optionValues -- the catalog's currentValue
      // is authoritative for it.
      optionValues: { model: 'opus[1m]' },
      optionGroups: opusCatalog(),
    })

    updateAgentSettings.mockRejectedValue(new Error('rpc failed'))

    await runChange(stores, { groupKey: 'permissionMode', value: 'plan' })

    const tab = stores.view.getAgentTab('a1')
    // The optimistic 'plan' is rolled back by DELETING the key (not writing ''),
    // so agentTabOptionGroups falls through to the catalog's confirmed value
    // instead of blanking the group with a spurious empty override.
    expect(tab?.optionValues && 'permissionMode' in tab.optionValues).toBe(false)
  })

  it('a failed change does not clobber a newer same-key change made while it was in flight', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', effort: 'high', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    // Change A (effort -> 'max') hangs on its RPC; change B (effort -> 'low') resolves
    // immediately while A is still in flight.
    let rejectA: (e: Error) => void = () => {}
    const aPending = new Promise((_resolve, reject) => {
      rejectA = reject
    })
    updateAgentSettings
      .mockReturnValueOnce(aPending)
      .mockResolvedValueOnce(confirmedResponse({}))

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      // A: optimistic write effort='max', RPC hangs (not awaited).
      const aDone = ops.handleAgentSettingChange('a1', {
        sets: { effort: 'max' },
      })
      expect(stores.view.getAgentTab('a1')?.optionValues?.effort).toBe('max')
      // B: optimistic write effort='low', RPC resolves -> B is the newest selection.
      await ops.handleAgentSettingChange('a1', {
        sets: { effort: 'low' },
      })
      expect(stores.view.getAgentTab('a1')?.optionValues?.effort).toBe('low')
      // A now fails. Its rollback must NOT restore A's prior 'high' over B's 'low':
      // A's optimistic value is no longer current, so the rollback is skipped.
      rejectA(new Error('rpc failed'))
      await aDone
      expect(stores.view.getAgentTab('a1')?.optionValues?.effort).toBe('low')
      dispose()
    })
  })

  it('a settled model change does not clobber a concurrent effort edit made while it was in flight', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', effort: 'high', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    // Change A switches to the account-default sentinel; its RPC hangs. While it is in
    // flight the user changes effort (change B), which resolves immediately. When A finally
    // settles, its model reconcile must snap the model to the resolved concrete value WITHOUT
    // snapping effort back to the reply's (pre-B) 'high' over B's newer 'low' -- the per-axis
    // guard skips the effort snap because effort no longer holds the value A left it at.
    let resolveA: (v: ReturnType<typeof confirmedResponse>) => void = () => {}
    const aPending = new Promise<ReturnType<typeof confirmedResponse>>((resolve) => {
      resolveA = resolve
    })
    updateAgentSettings
      .mockReturnValueOnce(aPending) // A: model change, hangs
      .mockResolvedValueOnce(confirmedResponse({ effort: 'low' })) // B: effort change

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      // A: optimistic model='default' (expectedEffort captured as the pre-change 'high').
      const aDone = ops.handleAgentSettingChange('a1', {
        sets: { model: 'default' },
      })
      expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('default')
      // B: optimistic effort='low', RPC resolves -> B is the newest effort selection.
      await ops.handleAgentSettingChange('a1', {
        sets: { effort: 'low' },
      })
      expect(stores.view.getAgentTab('a1')?.optionValues?.effort).toBe('low')
      // A settles: the relaunch resolved 'default' -> 'sonnet' and reset effort to 'high'.
      resolveA(confirmedResponse({ model: 'sonnet', effort: 'high' }))
      await aDone
      const tab = stores.view.getAgentTab('a1')
      // Model snaps to the settled concrete model (A's own axis, still 'default' in the store).
      expect(tab?.optionValues?.model).toBe('sonnet')
      // Effort is NOT snapped back to A's reply 'high': B's newer 'low' wins.
      expect(tab?.optionValues?.effort).toBe('low')
      dispose()
    })
  })

  it('an old model settlement cannot replace a newer request with the same optimistic value', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', effort: 'high', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    let resolveOld: (response: ReturnType<typeof confirmedResponse>) => void = () => {}
    let resolveNewest: (response: ReturnType<typeof confirmedResponse>) => void = () => {}
    const oldPending = new Promise<ReturnType<typeof confirmedResponse>>((resolve) => {
      resolveOld = resolve
    })
    const newestPending = new Promise<ReturnType<typeof confirmedResponse>>((resolve) => {
      resolveNewest = resolve
    })
    updateAgentSettings
      .mockReturnValueOnce(oldPending)
      .mockResolvedValueOnce(confirmedResponse({ model: 'opus[1m]' }))
      .mockReturnValueOnce(newestPending)

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      const oldChange = ops.handleAgentSettingChange('a1', {
        sets: { model: 'default' },
      })
      await ops.handleAgentSettingChange('a1', {
        sets: { model: 'opus[1m]' },
      })
      const newestChange = ops.handleAgentSettingChange('a1', {
        sets: { model: 'default' },
      })

      resolveOld(confirmedResponse({ model: 'sonnet' }))
      await oldChange
      expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('default')

      resolveNewest(confirmedResponse({ model: 'fable[1m]' }))
      await newestChange
      expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('fable[1m]')
      dispose()
    })
  })

  it('a reconcile fault after a successful model RPC does not revert the change or toast failure', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', effort: 'xhigh', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    // The account-default switch settles to a concrete model, so the post-RPC reconcile
    // runs and writes the settled values.
    updateAgentSettings.mockResolvedValue(confirmedResponse({ model: 'sonnet', effort: 'high' }))

    // Make ONLY the reconcile's store write fault: the first patch is the optimistic
    // write (pass through), the second is the reconcile snap (throw). This simulates a
    // success-path fault that must NOT be caught as an RPC failure.
    const original = stores.metadata.patch.bind(stores.metadata)
    vi.spyOn(stores.metadata, 'patch')
      .mockImplementationOnce((...a: Parameters<typeof original>) => original(...a))
      .mockImplementationOnce(() => { throw new Error('reconcile store fault') })

    const stop = vi.fn()
    const props = {
      ...stubProps(stores),
      settingsLoading: {
        start: () => {},
        stop,
      },
    } as Parameters<typeof useAgentOperations>[0]

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(props)
      // The reconcile fault surfaces (a genuine programming error), but it happens AFTER
      // the success path -- not inside the RPC-failure rollback guard.
      const pending = ops.handleAgentSettingChange('a1', {
        sets: { model: 'default' },
      })
      await expect(pending).rejects.toThrow('reconcile store fault')
      dispose()
    })

    // The optimistic 'default' is preserved -- NOT rolled back to 'opus[1m]', which is what
    // would happen if the reconcile fault were mistaken for an RPC failure (the bug).
    expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('default')
    // The spinner was cleared before the reconcile ran, so the agent isn't stranded pending. The
    // stop is scoped to this change's axes ([S6] per-axis suppression) so only `model` is released.
    expect(stop).toHaveBeenCalledWith('a1', ['model'])
    // No failure toast: the RPC succeeded.
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('keeps a concrete (live-applied) model switch when the catalog has not caught up', async () => {
    // A Cursor-shaped catalog: a model group with concrete (bracketed) options and NO
    // effort axis. Cursor applies a model switch LIVE -- no relaunch -- so the settled
    // catalog may still hold the pre-switch model when this RPC resolves.
    const cursorModel = (currentValue: string) => create(AvailableOptionGroupSchema, {
      id: 'model',
      label: 'Model',
      order: 10,
      mutable: true,
      currentValue,
      options: [
        opt('auto', 'Auto'),
        opt('claude-fable-5[effort=high]', 'claude-fable-5'),
        opt('gpt-5.5[reasoning=medium]', 'gpt-5.5'),
      ],
    })
    const stores = seedAgent({
      optionValues: { model: 'auto', permissionMode: 'agent' },
      optionGroups: [
        cursorModel('auto'),
        permissionGroup,
      ],
    })

    // Cursor applies the switch LIVE and the reply confirms the same concrete model.
    // The reconcile only snaps the account-default sentinel, so a concrete switch keeps
    // its optimistic value untouched regardless of what the reply echoes.
    updateAgentSettings.mockResolvedValue(confirmedResponse({ model: 'claude-fable-5[effort=high]', permissionMode: 'agent' }))

    await runChange(stores, { groupKey: 'model', value: 'claude-fable-5[effort=high]' })

    // The optimistic concrete model is preserved (the reconcile must not snap a
    // concrete model -- only the account-default sentinel).
    expect(stores.view.getAgentTab('a1')?.optionValues?.model).toBe('claude-fable-5[effort=high]')
  })

  it('applies a multi-axis change optimistically and sends all axes in one RPC', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', effort: 'high', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    updateAgentSettings.mockResolvedValue(confirmedResponse({}))

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      // An action button (e.g. Codex "Bypass permissions") carries several axes.
      await ops.handleAgentSettingChange('a1', {
        sets: { permission_profile: ':danger-full-access', permissionMode: 'never' },
      })
      dispose()
    })

    // All axes are written optimistically in one update.
    const tab = stores.view.getAgentTab('a1')
    expect(tab?.optionValues?.permission_profile).toBe(':danger-full-access')
    expect(tab?.optionValues?.permissionMode).toBe('never')
    // One RPC carries all axes, so the worker applies them
    // atomically and can't leave the agent half-bypassed.
    expect(updateAgentSettings).toHaveBeenCalledTimes(1)
    expect(updateAgentSettings).toHaveBeenCalledWith(
      'w1',
      {
        agentId: 'a1',
        settings: {
          options: { permission_profile: ':danger-full-access', permissionMode: 'never' },
        },
      },
      {
        timeoutMs: workspaceBootstrapTimeoutMs(),
      },
    )
  })

  it('rolls back every axis of a failed multi-axis change (restoring priors, deleting keys that had none)', async () => {
    const stores = seedAgent({
      // permissionMode has a prior optimistic value. permission_profile has none.
      optionValues: { model: 'opus[1m]', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    updateAgentSettings.mockRejectedValue(new Error('rpc failed'))

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      await ops.handleAgentSettingChange('a1', {
        sets: { permission_profile: ':danger-full-access', permissionMode: 'never' },
      })
      dispose()
    })

    const tab = stores.view.getAgentTab('a1')
    // permissionMode had a prior 'default' -> restored exactly.
    expect(tab?.optionValues?.permissionMode).toBe('default')
    // permission_profile had no prior -> the key is DELETED (not blanked to ''), so the group
    // falls back to the catalog's confirmed currentValue rather than a spurious empty override.
    expect(tab?.optionValues && 'permission_profile' in tab.optionValues).toBe(false)
    // One failure toast for the whole change, naming both axes.
    expect(showWarnToast).toHaveBeenCalledTimes(1)
  })

  it('rolls back only the still-current axes of a failed multi-axis change (per-axis guard)', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]', permissionMode: 'default' },
      optionGroups: opusCatalog(),
    })

    // Change A (two axes) hangs; change B (only permissionMode) resolves while A is in flight.
    let rejectA: (e: Error) => void = () => {}
    const aPending = new Promise((_resolve, reject) => {
      rejectA = reject
    })
    updateAgentSettings
      .mockReturnValueOnce(aPending)
      .mockResolvedValueOnce(confirmedResponse({}))

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      // A: permission_profile=':danger-full-access' + permissionMode='never', RPC hangs (not awaited).
      const aDone = ops.handleAgentSettingChange('a1', {
        sets: { permission_profile: ':danger-full-access', permissionMode: 'never' },
      })
      expect(stores.view.getAgentTab('a1')?.optionValues?.permission_profile).toBe(':danger-full-access')
      expect(stores.view.getAgentTab('a1')?.optionValues?.permissionMode).toBe('never')
      // B: overwrites ONLY permissionMode and resolves -> B is the newest selection for that axis.
      await ops.handleAgentSettingChange('a1', {
        sets: { permissionMode: 'plan' },
      })
      expect(stores.view.getAgentTab('a1')?.optionValues?.permissionMode).toBe('plan')
      // A now fails. Its rollback must SKIP permissionMode (B's 'plan' is newer, no longer A's
      // 'never') yet still roll back permission_profile (still A's value, no prior -> deleted).
      rejectA(new Error('rpc failed'))
      await aDone
      const tab = stores.view.getAgentTab('a1')
      expect(tab?.optionValues?.permissionMode).toBe('plan') // B preserved, not clobbered
      expect(tab?.optionValues && 'permission_profile' in tab.optionValues).toBe(false) // A rolled back
      dispose()
    })
  })

  it('treats an empty sets change as a no-op (no RPC, no tab write)', async () => {
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]' },
      optionGroups: opusCatalog(),
    })

    const updateSpy = vi.spyOn(stores.metadata, 'patch')

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      await ops.handleAgentSettingChange('a1', { sets: {} })
      dispose()
    })

    // The early return fires before any optimistic write or RPC.
    expect(updateAgentSettings).not.toHaveBeenCalled()
    expect(updateSpy).not.toHaveBeenCalled()
  })

  it('refuses a change for an agent that has reported no option catalog yet', async () => {
    // An agent mid-startup whose catalog has not arrived: optionGroups is empty. A
    // programmatic caller (the control-request bypass switch, controlled by a
    // static provider constant rather than the live catalog) can still dispatch here.
    const stores = seedAgent({
      optionValues: { model: 'opus[1m]' },
      optionGroups: [],
    })

    const updateSpy = vi.spyOn(stores.metadata, 'patch')

    await createRoot(async (dispose) => {
      const ops = useAgentOperations(stubProps(stores))
      await ops.handleAgentSettingChange('a1', {
        sets: { permissionMode: 'plan' },
      })
      dispose()
    })

    // No optimistic write nothing can reconcile, and no RPC against an axis the empty
    // catalog can't back -- the change is refused outright.
    expect(updateAgentSettings).not.toHaveBeenCalled()
    expect(updateSpy).not.toHaveBeenCalled()
    expect(stores.view.getAgentTab('a1')?.optionValues).toEqual({ model: 'opus[1m]' })
  })
})
