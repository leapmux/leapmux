import type { AccountStoreLevel } from '~/generated/proto/leapmux/v1/account_store_pb'
import { create } from '@bufbuild/protobuf'
import { createEffect, createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AccountStoreLevelSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { AgentProvider, DefaultPermission, LaunchDefaultSchema, LaunchDefaultsSchema, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import {
  createAccountStoreStore,
  defaultPermissionToPreset,
  NoAccountStoreError,
  normalizeLaunchDefault,
} from './accountStore.store'

const { CONNECTING, READY, WAITS_FOR_FIRST_COPY, WAITS_FOR_COPY } = AccountStoreStatus

function level(status: AccountStoreStatus, position = 0): AccountStoreLevel {
  return create(AccountStoreLevelSchema, { status, position: BigInt(position) })
}

function storeWith(levels: Record<string, AccountStoreLevel>) {
  return createRoot((dispose) => {
    const store = createAccountStoreStore()
    for (const [workerId, value] of Object.entries(levels))
      store.applyLevel(workerId, value)
    return { store, dispose }
  })
}

describe('the source of the account store', () => {
  it.each<[string, Record<string, AccountStoreLevel>, string | undefined]>([
    ['nobody is online', {}, undefined],
    ['a machine did not reach the Hub yet', { a: level(CONNECTING, 9) }, undefined],
    ['one ready machine', { a: level(READY) }, 'a'],
    ['the highest position of the ready ones', { a: level(READY, 1), b: level(READY, 3), c: level(READY, 2) }, 'b'],
    ['an equal position: the smaller ID', { b: level(READY, 3), a: level(READY, 3) }, 'a'],
    ['a ready one before a waiting one with a higher position', { a: level(WAITS_FOR_COPY, 9), b: level(READY, 1) }, 'b'],
    ['only waiting ones: the highest position', { a: level(WAITS_FOR_FIRST_COPY), b: level(WAITS_FOR_COPY, 4), c: level(CONNECTING, 9) }, 'b'],
  ])('%s', (_, levels, want) => {
    const { store, dispose } = storeWith(levels)
    expect(store.source()?.workerId).toBe(want)
    dispose()
  })

  it('moves when a machine goes offline and comes back', () => {
    const { store, dispose } = storeWith({ a: level(READY, 2), b: level(READY, 1) })
    store.forgetWorker('a')
    expect(store.source()?.workerId).toBe('b')
    store.forgetWorker('b')
    expect(store.source()).toBeUndefined()
    store.applyLevel('a', level(READY, 5))
    expect(store.source()).toMatchObject({ workerId: 'a', level: { position: 5n } })
    dispose()
  })
})

describe('the levels', () => {
  it('tells no reader about a repeated level or an unknown machine', () => {
    createRoot((dispose) => {
      const store = createAccountStoreStore()
      const seen = vi.fn()
      createEffect(() => seen(store.levels().size))
      store.applyLevel('a', level(READY, 1))
      const levels = store.levels()
      store.applyLevel('a', level(READY, 1))
      store.forgetWorker('unknown')
      expect(store.levels()).toBe(levels)
      store.applyLevel('a', level(READY, 2))
      expect(store.levels()).not.toBe(levels)
      dispose()
    })
  })

  it('leaves with the account', () => {
    const { store, dispose } = storeWith({ a: level(READY) })
    setStorageAccountForTests('another-user')
    expect(store.levels().size).toBe(0)
    dispose()
  })
})

describe('a call', () => {
  it('runs at the source, and returns its answer', async () => {
    const { store, dispose } = storeWith({ a: level(READY, 1), b: level(READY, 2) })
    await expect(store.call(async workerId => `from ${workerId}`)).resolves.toBe('from b')
    await expect(store.call(vi.fn().mockRejectedValue(new Error('refused')))).rejects.toThrow('refused')
    dispose()
  })

  it('fails without a machine, and calls nobody', async () => {
    const { store, dispose } = storeWith({ a: level(CONNECTING) })
    const fn = vi.fn()
    await expect(store.call(fn)).rejects.toThrow(NoAccountStoreError)
    await expect(store.callAt('b', fn)).rejects.toThrow('This machine is offline.')
    expect(fn).not.toHaveBeenCalled()
    dispose()
  })

  it('runs at one machine, whatever the source is', async () => {
    const { store, dispose } = storeWith({ a: level(READY, 5), b: level(WAITS_FOR_COPY, 1) })
    await expect(store.callAt('b', async workerId => workerId)).resolves.toBe('b')
    dispose()
  })
})

describe('launch defaults', () => {
  it('normalizes missing fields to Smart and trims model and effort', () => {
    expect(normalizeLaunchDefault(undefined)).toEqual({
      provider: AgentProvider.UNSPECIFIED,
      model: '',
      effort: '',
      permission: DefaultPermission.SMART,
    })
    expect(normalizeLaunchDefault(create(LaunchDefaultSchema, {
      provider: AgentProvider.CODEX,
      model: '  gpt-5.5 ',
      effort: ' high ',
      permission: DefaultPermission.UNSPECIFIED,
    }))).toEqual({
      provider: AgentProvider.CODEX,
      model: 'gpt-5.5',
      effort: 'high',
      permission: DefaultPermission.SMART,
    })
    expect(normalizeLaunchDefault(create(LaunchDefaultSchema, {
      provider: AgentProvider.UNSPECIFIED,
      model: 'orphan',
      effort: 'high',
      permission: DefaultPermission.BYPASS,
    }))).toEqual({
      provider: AgentProvider.UNSPECIFIED,
      model: '',
      effort: '',
      permission: DefaultPermission.BYPASS,
    })
  })

  it('maps DefaultPermission to PermissionPresetKind', () => {
    expect(defaultPermissionToPreset(undefined)).toBe(PermissionPresetKind.SMART)
    expect(defaultPermissionToPreset(DefaultPermission.UNSPECIFIED)).toBe(PermissionPresetKind.SMART)
    expect(defaultPermissionToPreset(DefaultPermission.SMART)).toBe(PermissionPresetKind.SMART)
    expect(defaultPermissionToPreset(DefaultPermission.BYPASS)).toBe(PermissionPresetKind.BYPASS)
    expect(defaultPermissionToPreset(DefaultPermission.AGENT_DEFAULT)).toBeUndefined()
  })

  it('exposes per-context getters, launchDefaultsChangeId, synchronous applyLaunchDefaults, and retains lastKnownLaunchDefaults across reconnects', () => {
    const initial = create(AccountStoreLevelSchema, {
      status: READY,
      position: 2n,
      launchDefaultsChangeId: 'chg-1',
      launchDefaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, {
          provider: AgentProvider.CODEX,
          model: 'gpt-5.5',
          effort: 'high',
          permission: DefaultPermission.SMART,
        }),
        openedByAgents: create(LaunchDefaultSchema, {
          permission: DefaultPermission.AGENT_DEFAULT,
        }),
        newAutomations: create(LaunchDefaultSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          model: 'sonnet',
          permission: DefaultPermission.BYPASS,
        }),
      }),
    })
    const { store, dispose } = storeWith({ a: initial })
    expect(store.launchDefaultsChangeId()).toBe('chg-1')
    expect(store.launchDefaultForNewTab()).toEqual({
      provider: AgentProvider.CODEX,
      model: 'gpt-5.5',
      effort: 'high',
      permission: DefaultPermission.SMART,
    })
    expect(store.launchDefaultForNewAutomation()).toEqual({
      provider: AgentProvider.CLAUDE_CODE,
      model: 'sonnet',
      effort: '',
      permission: DefaultPermission.BYPASS,
    })

    // applyLaunchDefaults updates both defaults and changeId synchronously.
    store.applyLaunchDefaults('a', create(LaunchDefaultsSchema, {
      newTabs: create(LaunchDefaultSchema, {
        provider: AgentProvider.CLAUDE_CODE,
        model: 'opus',
        effort: 'max',
        permission: DefaultPermission.SMART,
      }),
      openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.AGENT_DEFAULT }),
      newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.BYPASS }),
    }), 'chg-2')
    expect(store.launchDefaultsChangeId()).toBe('chg-2')
    expect(store.launchDefaultForNewTab().model).toBe('opus')

    // Brief disconnect retains lastKnownLaunchDefaults.
    store.forgetWorker('a')
    expect(store.launchDefaultForNewTab().model).toBe('opus')
    expect(store.launchDefaultsChangeId()).toBe('')
    dispose()
  })

  it('ignores a stale pre-commit level frame after applyLaunchDefaults and keeps launchDefaults referentially stable when values are unchanged', () => {
    const initial = create(AccountStoreLevelSchema, {
      status: READY,
      position: 2n,
      launchDefaultsChangeId: 'chg-1',
      launchDefaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      }),
    })
    const { store, dispose } = storeWith({ a: initial })

    const updatedDefaults = create(LaunchDefaultsSchema, {
      newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.BYPASS }),
      openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
    })
    store.applyLaunchDefaults('a', updatedDefaults, 'chg-2')
    const afterApply = store.launchDefaults()
    expect(afterApply.newTabs.permission).toBe(DefaultPermission.BYPASS)
    expect(store.launchDefaultsChangeId()).toBe('chg-2')

    // A stale stream frame from position 2 carrying the superseded chg-1 must not snap defaults back.
    store.applyLevel('a', initial)
    expect(store.launchDefaults().newTabs.permission).toBe(DefaultPermission.BYPASS)
    expect(store.launchDefaultsChangeId()).toBe('chg-2')

    // The matching post-commit stream frame at position 3 keeps launchDefaults referentially stable.
    store.applyLevel('a', create(AccountStoreLevelSchema, {
      status: READY,
      position: 3n,
      launchDefaultsChangeId: 'chg-2',
      launchDefaults: updatedDefaults,
    }))
    expect(store.launchDefaults()).toBe(afterApply)
    expect(store.launchDefaultsChangeId()).toBe('chg-2')

    // A genuinely newer change at position 4 updates normally.
    store.applyLevel('a', create(AccountStoreLevelSchema, {
      status: READY,
      position: 4n,
      launchDefaultsChangeId: 'chg-3',
      launchDefaults: create(LaunchDefaultsSchema, {
        newTabs: create(LaunchDefaultSchema, { permission: DefaultPermission.AGENT_DEFAULT }),
        openedByAgents: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
        newAutomations: create(LaunchDefaultSchema, { permission: DefaultPermission.SMART }),
      }),
    }))
    expect(store.launchDefaults().newTabs.permission).toBe(DefaultPermission.AGENT_DEFAULT)
    expect(store.launchDefaultsChangeId()).toBe('chg-3')
    dispose()
  })
})
