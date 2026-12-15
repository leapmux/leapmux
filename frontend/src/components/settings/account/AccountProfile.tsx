import type { Component } from 'solid-js'
import { createEffect, createMemo, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { userClient } from '~/api/clients'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { StatusLine } from '~/components/common/StatusLine'
import { UsernameField } from '~/components/common/UsernameField'
import { useAuth } from '~/context/AuthContext'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { subscribeAccountStateChanged } from '~/lib/sync/accountStateBus'
import { sanitizeDisplayName, sanitizeName, sanitizeSlug } from '~/lib/validate'
import { errorText } from '~/styles/shared.css'
import * as styles from './accountFields.css'
import { createAccountAction } from './createAccountAction'

/**
 * The account's own name: the username other people address, and the display
 * name the app shows.
 *
 * ONE row rather than two, because the hub takes both in one UpdateProfile
 * and one Save writes them together. Splitting them would make each row send
 * the other field's stored value back unchanged, which is a second reader of
 * a value the row does not own.
 *
 * It needs no elevated session, and that is deliberate: a name is not a
 * credential and moves no recovery identity. The rows beneath it -- the
 * email, the password, the passkeys, the provider links -- all do, and all
 * declare `needsElevation`.
 */
export const AccountProfile: Component = () => {
  const auth = useAuth()
  const [username, setUsername] = createSignal('')
  const [displayName, setDisplayName] = createSignal('')
  const action = createAccountAction()

  const dirty = createMemo(() => {
    const user = auth.user()
    if (!user)
      return false
    return username() !== user.username || displayName() !== user.displayName
  })

  const displayNameError = createMemo(() => {
    const dn = displayName()
    if (!dn)
      return null // empty is allowed (falls back to username)
    return sanitizeName(dn).error
  })

  let initialized = false
  let syncedUsername = ''
  let syncedDisplayName = ''

  const syncFromUser = () => {
    const user = auth.user()
    if (!user)
      return
    if (!initialized || (untrack(username) === syncedUsername && untrack(displayName) === syncedDisplayName)) {
      initialized = true
      syncedUsername = user.username
      syncedDisplayName = user.displayName
      setUsername(user.username)
      setDisplayName(user.displayName)
    }
  }

  createEffect(() => {
    syncFromUser()
  })

  onCleanup(subscribeAccountStateChanged([AccountStateDomain.PROFILE], (event) => {
    const accountKey = auth.storageAccount?.() ?? storageAccountId()
    if (!accountKey || event.accountKey !== accountKey)
      return
    syncFromUser()
  }))

  const save = async () => {
    const [slug, slugErr] = sanitizeSlug('Username', username())
    if (slugErr) {
      action.reject(slugErr)
      return
    }
    const { value: sanitizedDisplayName, error: dnErr } = sanitizeDisplayName(displayName(), slug)
    if (dnErr) {
      action.reject(dnErr)
      return
    }
    await action.run({
      fallback: 'Failed to update profile',
      work: async () => {
        // Opened BEFORE the request leaves, so a reply that lands after an
        // identity change re-reads the new identity instead of adopting this one.
        const adopt = auth.openUserAdoption()
        const resp = await userClient.updateProfile({ username: slug, displayName: sanitizedDisplayName })
        // The hub sanitizes both fields again, so the form adopts the account
        // it STORED, as the reply reports it, rather than what the user typed.
        await adopt(resp.user)
        const updated = auth.user()
        initialized = true
        syncedUsername = updated?.username ?? ''
        syncedDisplayName = updated?.displayName ?? ''
        setDisplayName(syncedDisplayName)
        setUsername(syncedUsername)
        return 'Profile updated.'
      },
    })
  }

  return (
    <div class="vstack gap-4">
      <UsernameField value={username} onInput={setUsername} labelClass={styles.fieldLabel} />
      <label class={styles.fieldLabel}>
        Display Name
        <input type="text" value={displayName()} onInput={e => setDisplayName(e.currentTarget.value)} />
      </label>
      <Show when={displayNameError()}>
        {err => <div class={errorText}>{err()}</div>}
      </Show>
      <StatusLine message={action.message()} />
      <div class={actionsFooter}>
        <button type="button" onClick={() => void save()} disabled={action.running() || !dirty() || !!displayNameError()}>
          {action.running()
            ? 'Saving...'
            : 'Save Profile'}
        </button>
      </div>
    </div>
  )
}
