import type { Accessor } from 'solid-js'
import type { SettingsStore } from './settingsStore'
import type { SettingValue } from '~/generated/proto/leapmux/v1/settings_pb'
import { getOwner, onCleanup } from 'solid-js'
import { adminSettingsClient } from '~/api/clients'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { subscribeAccountStateChanged } from '~/lib/sync/accountStateBus'
import { loadSystemInfo } from '~/lib/systemInfo'
import { createSettingsStore } from './settingsStore'

/**
 * Re-read GetSystemInfo after a hub-settings write, and hand the reply back
 * unchanged.
 *
 * Half of what GetSystemInfo answers IS hub settings, and the page fetches it
 * once at bootstrap. So every one of those answers stayed at the value the
 * page loaded with until a reload: public_url decides which origin runs
 * passkey ceremonies and which URL the hub gives a worker to dial, the SMTP
 * key decides whether email affordances appear, and the sign-up and captcha
 * keys decide the sign-in form. An administrator who published the hub's URL
 * watched Add passkey stay disabled with no way to know why, on the very
 * screen that just accepted the change.
 *
 * Nothing here is a public_url special case, and that is the point: one
 * refresh after ANY hub-settings write covers every flag the snapshot
 * carries, including the ones nobody added yet.
 *
 * NOT awaited. The row must not wait on a second round trip to show the value
 * the hub already accepted, and no decision depends on the new snapshot
 * landing before the store merges the reply. A failed refresh keeps the previous
 * snapshot and the next write converges.
 *
 * `loadSystemInfo(true)` rather than `refreshSnapshot()`: this is a KNOWN
 * change, not a suspicion that the snapshot is stale, and it happens at human
 * speed. The
 * dedupe window that `refreshSnapshot` holds exists for failure sites that
 * fire in rapid succession, and it would discard the second of two writes made
 * inside three seconds -- leaving exactly the stale flag this exists to remove.
 */
async function withSystemInfoRefresh(
  call: () => Promise<SettingValue | undefined>,
): Promise<SettingValue | undefined> {
  const value = await call()
  loadSystemInfo(true).catch(() => {})
  return value
}

/**
 * The hub-scope (admin) settings store over `AdminSettingsService`.
 *
 * Restricted by the `enabled` accessor (wired to `useAuth().user()?.isAdmin` by
 * the dialog): `load` is a no-op while disabled and every mutation rejects,
 * so a non-admin session can neither list nor mutate hub settings.
 */
export function createAdminSettingsStore(enabled: Accessor<boolean>): SettingsStore {
  const store = createSettingsStore({
    list: () => adminSettingsClient.listSettings({}),
    // The hub has one write verb and one reset verb, each over a list of
    // keys. This store edits one key at a time, so each call lists one key
    // and reads back its one value.
    update: (key, partialJson) => withSystemInfoRefresh(
      async () => (await adminSettingsClient.updateSettings({
        writes: [
          { key, partialJson },
        ],
      })).values[0],
    ),
    updateSecret: (key, partialJson) => withSystemInfoRefresh(
      async () => (await adminSettingsClient.updateSettings({
        writes: [
          { key, secretPartialJson: partialJson },
        ],
      })).values[0],
    ),
    reset: key => withSystemInfoRefresh(
      async () => (await adminSettingsClient.resetSettings({
        keys: [key],
      })).values[0],
    ),
    enabled,
    guardMessage: 'admin settings require an administrator session',
    loadErrorFallback: 'Failed to load hub settings',
  })

  // Only subscribe while an admin settings surface (such as PreferencesDialog)
  // owns this store, and only refetch once admin settings have been unlocked
  // and loaded so idle sessions or locked dialogs never issue unsolicited RPCs.
  if (getOwner() !== null) {
    onCleanup(subscribeAccountStateChanged([AccountStateDomain.ADMIN_SETTINGS], (event) => {
      const currentAccount = storageAccountId()
      if (!currentAccount || event.accountKey !== currentAccount)
        return
      if (!enabled() || !store.state.loaded)
        return
      void store.load()
      void loadSystemInfo(true).catch(() => {})
    }))
  }

  return store
}
