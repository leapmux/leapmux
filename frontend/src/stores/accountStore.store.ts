/**
 * Where the account store of each online Worker stands.
 *
 * Every Worker of the user keeps the titles of the workspaces and the shared memory. This store
 * holds only the levels that the Workers push, and it decides which Worker the app asks. The
 * content has stores of its own.
 */

import type { AccountStoreLevel } from '~/generated/proto/leapmux/v1/account_store_pb'
import { equals } from '@bufbuild/protobuf'
import { createMemo, createRoot, createSignal, onCleanup } from 'solid-js'
import { AccountStoreLevelSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'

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
  const clear = (): void => {
    setLevels(prev => prev.size === 0 ? prev : new Map())
  }
  // The levels of one account never show to the next one.
  onCleanup(onStorageAccountChange(clear))

  /**
   * The Worker to ask. Without a ready one, a waiting one still takes a new entry and the first
   * title of a workspace, so they have a place.
   */
  const source = createMemo(() =>
    highest(levels(), level => level.status === AccountStoreStatus.READY) ?? highest(levels(), waitsForACopy))

  return {
    /** The last level of each online Worker. Reactive. */
    levels,
    source,
    applyLevel: (workerId: string, level: AccountStoreLevel): void => {
      setLevels((prev) => {
        const known = prev.get(workerId)
        if (known && equals(AccountStoreLevelSchema, known, level))
          return prev
        return new Map(prev).set(workerId, level)
      })
    },
    /** The Worker went offline, so nobody can ask it. */
    forgetWorker: (workerId: string): void => {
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
