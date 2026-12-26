/**
 * Whether a machine of the user can still answer for the account store, and why nobody does.
 *
 * The app starts before its first Worker connects. So the absence of an answer means "not yet" for
 * some time, and only then "nobody".
 */

import type { Accessor } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { AccountStoreStore } from '~/stores/accountStore.store'
import { createComputed, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { sameKeys } from '~/lib/sameKeys'

/** How long an answer counts as on its way. The Worker stream uses the same limit for its first answer. */
export const ACCOUNT_STORE_WAIT_MS = 15_000

/** Why no machine answers: each one is off, or one is online and does not answer. */
export type NoAnswer = 'offline' | 'silent'

export interface AccountStoreWaitDeps {
  accounts: Pick<AccountStoreStore, 'levels' | 'source'>
  workers: Accessor<readonly Worker[]>
  workersLoaded: Accessor<boolean>
  /** Whether a ready machine still owes the content. Without it, a ready machine is an answer. */
  contentAwaited?: Accessor<boolean>
  /** Another value starts the wait again, such as after a change of the account. */
  session?: Accessor<unknown>
}

export function createAccountStoreWait(deps: AccountStoreWaitDeps) {
  const unanswered = createMemo<ReadonlySet<string>>(() => {
    const levels = deps.accounts.levels()
    return new Set(deps.workers()
      .filter(({ id, online }) => online && (levels.get(id)?.status ?? AccountStoreStatus.CONNECTING) === AccountStoreStatus.CONNECTING)
      .map(({ id }) => id))
  }, new Set(), { equals: sameKeys })
  const awaited = createMemo(() => !deps.workersLoaded() || unanswered().size > 0 || (deps.contentAwaited?.() ?? false))
  const [gaveUp, setGaveUp] = createSignal(false)
  let timer: ReturnType<typeof setTimeout> | undefined
  let waitedFor = { session: untrack(() => deps.session?.()), ids: untrack(unanswered) }
  createComputed(() => {
    const waiting = awaited()
    const now = { session: deps.session?.(), ids: unanswered() }
    const more = now.session !== waitedFor.session || [...now.ids].some(id => !waitedFor.ids.has(id))
    waitedFor = now
    if (waiting && !more && (timer !== undefined || untrack(gaveUp)))
      return
    clearTimeout(timer)
    timer = undefined
    setGaveUp(false)
    if (waiting) {
      timer = setTimeout(() => {
        timer = undefined
        setGaveUp(true)
      }, ACCOUNT_STORE_WAIT_MS)
    }
  })
  onCleanup(() => clearTimeout(timer))

  /** Whether a machine can still answer. Reactive. */
  const connecting = createMemo(() => awaited() && !gaveUp())
  /** Why nobody answers. It is undefined while a machine answers, or while one can still connect. Reactive. */
  const missing = createMemo((): NoAnswer | undefined => {
    if (deps.accounts.source() || connecting())
      return undefined
    return deps.workers().some(worker => worker.online)
      ? 'silent'
      : 'offline'
  })
  return { connecting, missing }
}
