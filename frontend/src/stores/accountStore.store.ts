/**
 * Where the account store of each online Worker stands.
 *
 * Every Worker of the user keeps the titles of the workspaces and the shared memory. This store
 * holds only the levels that the Workers push, and it decides which Worker the app asks. The
 * content has stores of its own.
 */

import type { AccountStoreLevel } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { LaunchDefault, LaunchDefaults } from '~/generated/proto/leapmux/v1/agent_pb'
import { create, equals } from '@bufbuild/protobuf'
import { createEffect, createMemo, createRoot, createSignal, onCleanup } from 'solid-js'
import { AccountStoreLevelSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import {
  AgentProvider,
  DefaultPermission,
  LaunchDefaultSchema,
  LaunchDefaultsSchema,
  PermissionPresetKind,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'

export interface NormalizedLaunchDefault {
  readonly provider: AgentProvider
  readonly model: string
  readonly effort: string
  readonly permission: DefaultPermission
}

export interface NormalizedLaunchDefaults {
  readonly newTabs: NormalizedLaunchDefault
  readonly openedByAgents: NormalizedLaunchDefault
  readonly newAutomations: NormalizedLaunchDefault
}

export function normalizeDefaultPermission(value: DefaultPermission | undefined): DefaultPermission {
  if (value === undefined || value === DefaultPermission.UNSPECIFIED)
    return DefaultPermission.SMART
  return value
}

export function normalizeLaunchDefault(value: LaunchDefault | undefined): NormalizedLaunchDefault {
  const provider = value?.provider ?? AgentProvider.UNSPECIFIED
  const model = provider === AgentProvider.UNSPECIFIED ? '' : (value?.model ?? '').trim()
  const effort = provider === AgentProvider.UNSPECIFIED ? '' : (value?.effort ?? '').trim()
  return {
    provider,
    model,
    effort,
    permission: normalizeDefaultPermission(value?.permission),
  }
}

export function normalizeLaunchDefaults(value: LaunchDefaults | undefined): NormalizedLaunchDefaults {
  return {
    newTabs: normalizeLaunchDefault(value?.newTabs),
    openedByAgents: normalizeLaunchDefault(value?.openedByAgents),
    newAutomations: normalizeLaunchDefault(value?.newAutomations),
  }
}

function sameNormalizedLaunchDefault(a: NormalizedLaunchDefault, b: NormalizedLaunchDefault): boolean {
  return a.provider === b.provider
    && a.model === b.model
    && a.effort === b.effort
    && a.permission === b.permission
}

function sameNormalizedLaunchDefaults(a: NormalizedLaunchDefaults, b: NormalizedLaunchDefaults): boolean {
  return sameNormalizedLaunchDefault(a.newTabs, b.newTabs)
    && sameNormalizedLaunchDefault(a.openedByAgents, b.openedByAgents)
    && sameNormalizedLaunchDefault(a.newAutomations, b.newAutomations)
}

export function defaultPermissionToPreset(value: DefaultPermission | undefined): PermissionPresetKind | undefined {
  switch (normalizeDefaultPermission(value)) {
    case DefaultPermission.SMART:
      return PermissionPresetKind.SMART
    case DefaultPermission.BYPASS:
      return PermissionPresetKind.BYPASS
    default:
      return undefined
  }
}

/** The Worker that the app reads from and writes to. */
export interface AccountStoreSource {
  readonly workerId: string
  readonly level: AccountStoreLevel
}

/** No online Worker can answer a call of the account store. */
export class NoAccountStoreError extends Error {
  constructor(message = 'None of your machines is online.') {
    super(message)
    this.name = 'NoAccountStoreError'
  }
}

function waitsForACopy(level: AccountStoreLevel): boolean {
  return level.status === AccountStoreStatus.WAITS_FOR_FIRST_COPY || level.status === AccountStoreStatus.WAITS_FOR_COPY
}

/** The level with the highest position, and with an equal position the smaller Worker ID. */
function highest(levels: ReadonlyMap<string, AccountStoreLevel>, usable: (level: AccountStoreLevel) => boolean): AccountStoreSource | undefined {
  let best: AccountStoreSource | undefined
  for (const [workerId, level] of levels) {
    if (!usable(level))
      continue
    if (!best || level.position > best.level.position || (level.position === best.level.position && workerId < best.workerId))
      best = { workerId, level }
  }
  return best
}

export function createAccountStoreStore() {
  const [levels, setLevels] = createSignal<ReadonlyMap<string, AccountStoreLevel>>(new Map())
  const [lastKnownLaunchDefaults, setLastKnownLaunchDefaults] = createSignal<NormalizedLaunchDefaults | undefined>(undefined)
  // Guards against a queued pre-commit AccountStoreLevel stream frame overwriting
  // confirmed defaults that applyLaunchDefaults already applied at the previous position.
  const appliedLaunchDefaults = new Map<string, { atPosition: bigint, previousChangeId: string, appliedChangeId: string }>()
  const clear = (): void => {
    appliedLaunchDefaults.clear()
    setLevels(prev => prev.size === 0 ? prev : new Map())
    setLastKnownLaunchDefaults(undefined)
  }
  // The levels of one account never show to the next one.
  onCleanup(onStorageAccountChange(clear))

  /**
   * The Worker to ask. Without a ready one, a waiting one still takes a new entry and the first
   * title of a workspace, so they have a place.
   */
  const source = createMemo(() =>
    highest(levels(), level => level.status === AccountStoreStatus.READY) ?? highest(levels(), waitsForACopy))

  createEffect(() => {
    const current = source()
    if (!current || current.level.status === AccountStoreStatus.WAITS_FOR_FIRST_COPY)
      return
    setLastKnownLaunchDefaults(normalizeLaunchDefaults(current.level.launchDefaults))
  })

  const launchDefaults = createMemo((): NormalizedLaunchDefaults => {
    const current = source()
    if (current && current.level.status !== AccountStoreStatus.WAITS_FOR_FIRST_COPY)
      return normalizeLaunchDefaults(current.level.launchDefaults)
    return lastKnownLaunchDefaults() ?? normalizeLaunchDefaults(undefined)
  }, undefined, { equals: sameNormalizedLaunchDefaults })
  const launchDefaultsChangeId = createMemo((): string => {
    const current = source()
    if (current && current.level.status !== AccountStoreStatus.WAITS_FOR_FIRST_COPY)
      return current.level.launchDefaultsChangeId
    return ''
  })
  const launchDefaultForNewTab = createMemo(() => launchDefaults().newTabs, undefined, { equals: sameNormalizedLaunchDefault })
  const launchDefaultForNewAutomation = createMemo(() => launchDefaults().newAutomations, undefined, { equals: sameNormalizedLaunchDefault })

  const applyLaunchDefaults = (workerId: string, defaults: LaunchDefaults, changeId?: string): void => {
    const normalized = normalizeLaunchDefaults(defaults)
    setLastKnownLaunchDefaults(normalized)
    setLevels((prev) => {
      const known = prev.get(workerId)
      if (!known)
        return prev
      const next = create(AccountStoreLevelSchema, {
        ...known,
        launchDefaults: create(LaunchDefaultsSchema, {
          newTabs: create(LaunchDefaultSchema, normalized.newTabs),
          openedByAgents: create(LaunchDefaultSchema, normalized.openedByAgents),
          newAutomations: create(LaunchDefaultSchema, normalized.newAutomations),
        }),
        ...(changeId !== undefined ? { launchDefaultsChangeId: changeId } : {}),
      })
      if (equals(AccountStoreLevelSchema, known, next))
        return prev
      if (changeId !== undefined && changeId !== known.launchDefaultsChangeId) {
        const existing = appliedLaunchDefaults.get(workerId)
        appliedLaunchDefaults.set(workerId, {
          atPosition: known.position,
          previousChangeId: existing && existing.atPosition === known.position
            ? existing.previousChangeId
            : known.launchDefaultsChangeId,
          appliedChangeId: changeId,
        })
      }
      return new Map(prev).set(workerId, next)
    })
  }

  return {
    /** The last level of each online Worker. Reactive. */
    levels,
    source,
    launchDefaults,
    launchDefaultsChangeId,
    launchDefaultForNewTab,
    launchDefaultForNewAutomation,
    applyLaunchDefaults,
    applyLevel: (workerId: string, level: AccountStoreLevel): void => {
      setLevels((prev) => {
        const known = prev.get(workerId)
        let incoming = level
        const guard = appliedLaunchDefaults.get(workerId)
        if (guard) {
          if (
            known
            && incoming.status === AccountStoreStatus.READY
            && incoming.position <= guard.atPosition
            && incoming.launchDefaultsChangeId === guard.previousChangeId
          ) {
            incoming = create(AccountStoreLevelSchema, {
              ...incoming,
              launchDefaults: known.launchDefaults,
              launchDefaultsChangeId: known.launchDefaultsChangeId,
            })
          }
          else {
            appliedLaunchDefaults.delete(workerId)
          }
        }
        if (known && equals(AccountStoreLevelSchema, known, incoming))
          return prev
        return new Map(prev).set(workerId, incoming)
      })
    },
    /** The Worker went offline, so nobody can ask it. */
    forgetWorker: (workerId: string): void => {
      appliedLaunchDefaults.delete(workerId)
      setLevels((prev) => {
        if (!prev.has(workerId))
          return prev
        const next = new Map(prev)
        next.delete(workerId)
        return next
      })
    },
    clear,
    /** Run a call at the source. It fails with NoAccountStoreError without one. */
    call: async <T>(fn: (workerId: string) => Promise<T>): Promise<T> => {
      const at = source()
      if (!at)
        throw new NoAccountStoreError()
      return fn(at.workerId)
    },
    /** Run a call at one Worker, for an object that only this machine can change. */
    callAt: async <T>(workerId: string, fn: (workerId: string) => Promise<T>): Promise<T> => {
      if (!levels().has(workerId))
        throw new NoAccountStoreError('This machine is offline.')
      return fn(workerId)
    },
  }
}

export type AccountStoreStore = ReturnType<typeof createAccountStoreStore>

/** The one store of the app. */
export const accountStore: AccountStoreStore = createRoot(createAccountStoreStore)
