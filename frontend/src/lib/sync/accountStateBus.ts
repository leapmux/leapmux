import type { SettingValue } from '~/generated/proto/leapmux/v1/settings_pb'
import type { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { onCleanup } from 'solid-js'
import { createLogger } from '~/lib/logger'

const log = createLogger('accountStateBus')

export interface UserSettingsPushEvent {
  readonly accountKey: string
  readonly values: readonly SettingValue[]
  readonly ackedClientSeq: number
  readonly rev?: bigint
}

export interface AccountStateChangedEvent {
  readonly accountKey: string
  readonly domain: AccountStateDomain
}

type UserSettingsListener = (event: UserSettingsPushEvent) => void
type AccountStateListener = (event: AccountStateChangedEvent) => void

const userSettingsListeners = new Set<UserSettingsListener>()
const accountStateListeners = new Set<AccountStateListener>()

/**
 * Publishes an authoritative Hub UserSettingsDelta into mounted PreferencesContext
 * subscribers without introducing circular imports between AppShell and context/.
 */
export function emitUserSettingsPush(event: UserSettingsPushEvent): void {
  for (const listener of [...userSettingsListeners]) {
    try {
      listener(event)
    }
    catch (err) {
      log.warn('user settings push listener threw', { err })
    }
  }
}

export function subscribeUserSettingsPush(listener: UserSettingsListener): () => void {
  userSettingsListeners.add(listener)
  return () => {
    userSettingsListeners.delete(listener)
  }
}

/**
 * Publishes a scoped AccountStateChanged notification (PROFILE, CREDENTIALS,
 * APPS, ADMIN_SETTINGS) to mounted AuthContext / settings panels / admin store.
 */
export function emitAccountStateChanged(event: AccountStateChangedEvent): void {
  for (const listener of [...accountStateListeners]) {
    try {
      listener(event)
    }
    catch (err) {
      log.warn('account state listener threw', { domain: event.domain, err })
    }
  }
}

export function subscribeAccountStateChanged(
  domains: readonly AccountStateDomain[],
  listener: AccountStateListener,
): () => void {
  const domainSet = new Set(domains)
  const wrapped: AccountStateListener = (event) => {
    if (domainSet.has(event.domain)) {
      listener(event)
    }
  }
  accountStateListeners.add(wrapped)
  return () => {
    accountStateListeners.delete(wrapped)
  }
}

/**
 * Subscribe to `AccountStateChanged` for the current Solid owner, invoking
 * `listener` only when `event.accountKey` matches the active account returned
 * by `getAccountKey`.
 */
export function useAccountStateChanged(
  domains: readonly AccountStateDomain[],
  getAccountKey: () => string | null | undefined,
  listener: AccountStateListener,
): void {
  onCleanup(subscribeAccountStateChanged(domains, (event) => {
    const accountKey = getAccountKey()
    if (!accountKey || event.accountKey !== accountKey)
      return
    listener(event)
  }))
}

/**
 * Test-only helper to clear listeners if a test leaks a subscription.
 */
export function clearAccountStateBusForTest(): void {
  userSettingsListeners.clear()
  accountStateListeners.clear()
}
