import type { SettingValue } from '~/generated/proto/leapmux/v1/settings_pb'
import type { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'

export interface UserSettingsPushEvent {
  readonly accountKey: string
  readonly values: readonly SettingValue[]
  readonly ackedClientSeq: number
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
  for (const listener of userSettingsListeners) {
    listener(event)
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
  for (const listener of accountStateListeners) {
    listener(event)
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
 * Test-only helper to clear listeners if a test leaks a subscription.
 */
export function clearAccountStateBusForTest(): void {
  userSettingsListeners.clear()
  accountStateListeners.clear()
}
