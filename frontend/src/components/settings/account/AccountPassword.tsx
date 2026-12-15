import type { Component } from 'solid-js'
import { createSignal, onCleanup, Show } from 'solid-js'
import { userClient } from '~/api/clients'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { passwordCanSubmit, PasswordFields } from '~/components/common/PasswordFields'
import { StatusLine } from '~/components/common/StatusLine'
import { useAuth } from '~/context/AuthContext'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { elevationPrompting } from '~/lib/elevationPrompt'
import { subscribeAccountStateChanged } from '~/lib/sync/accountStateBus'
import { isSoloMode, loadSystemInfo } from '~/lib/systemInfo'
import * as styles from './accountFields.css'
import { createAccountAction } from './createAccountAction'

/**
 * Set or change the account password.
 *
 * There is no "current password" field: the step-up is the SESSION's
 * elevation, proved once for every sensitive action, not a secret re-typed
 * per action. See the elevationInterceptor in `~/api/transport`.
 *
 * It is the one Account row a SOLO hub keeps, and it is where that hub's first
 * password is set. ChangePassword is the one account verb solo does not
 * refuse, so the WRITE needs no branch for it. Two things around the write do:
 * the warning below states what a first password arms on such a hub, and the
 * re-read afterwards moves the snapshot the Network access panel decides on.
 */
export const AccountPassword: Component = () => {
  const auth = useAuth()
  const [newPassword, setNewPassword] = createSignal('')
  const [confirmPassword, setConfirmPassword] = createSignal('')
  const action = createAccountAction()

  const pwProps = { password: newPassword, confirmPassword }

  /**
   * Whether a password already signs this account in.
   *
   * The ACCOUNT answers it, on every hub. The hub reports the stored hash here
   * rather than the users.password_set column, so a solo account that has
   * never held one reads false -- see User.password_set in auth.proto.
   */
  const passwordSet = () => auth.user()?.passwordSet === true

  onCleanup(subscribeAccountStateChanged([AccountStateDomain.CREDENTIALS], (event) => {
    const accountKey = auth.storageAccount?.() ?? storageAccountId()
    if (!accountKey || event.accountKey !== accountKey)
      return
    void (auth.refreshProfile ?? auth.refreshUser)?.()
    if (isSoloMode())
      void loadSystemInfo(true).catch(() => {})
  }))

  const change = async () => {
    // Silently, and not through `reject`: the button is already disabled for
    // this state, and PasswordFields states the rule under the field itself.
    if (!passwordCanSubmit(pwProps))
      return
    await action.run({
      fallback: 'Failed to change password',
      work: async () => {
        // Read BEFORE the request: the adoption below moves this flag, and the
        // message states what the user just did.
        const wasSet = passwordSet()
        // Opened BEFORE the request leaves, so a reply that lands after an
        // identity change re-reads the new identity instead of adopting this one.
        const adopt = auth.openUserAdoption()
        const resp = await userClient.changePassword({
          newPassword: newPassword(),
        })
        setNewPassword('')
        setConfirmPassword('')
        // BOTH updates, and neither may fail the action: the hub stored the
        // password already, so reporting "Failed to change password" here
        // would tell the user to retry a write that landed. The adoption
        // swallows the failure of its own re-read; the snapshot load rejects
        // by design, and allSettled is what holds that promise to the same
        // rule.
        //
        // The SNAPSHOT is the solo hub's copy of this same fact, and
        // Administration → Network access reads it to decide whether it must
        // ask for a first password beside the addresses it guards. Without
        // this read that panel keeps offering the field, and an Apply there
        // replaces the password this row just stored. A multi-user hub reports
        // `soloPasswordSet` false whatever the account holds, so the read
        // would move nothing.
        await Promise.allSettled([
          adopt(resp.user),
          ...(isSoloMode()
            ? [
                loadSystemInfo(true),
              ]
            : []),
        ])
        return wasSet ? 'Password changed.' : 'Password set.'
      },
    })
  }

  return (
    <div class="vstack gap-4">
      {/*
        The FIRST password on a solo hub arms a rule that reaches every
        address, so this row states it exactly as the two other surfaces that
        offer that password do -- the setup gate and the Network access panel.
        Without it this is the one place a solo owner can arm it silently.

        It goes once the account holds a password: replacing one changes
        nothing about who is asked for it.
      */}
      <Show when={isSoloMode() && !passwordSet()}>
        <Alert variant="warning">
          TCP callers can only set the first “solo” password while none exists.
          Setting one makes every TCP address require a sign-in as “solo”. The
          desktop app’s local socket stays credential-free.
        </Alert>
      </Show>
      <PasswordFields
        password={newPassword}
        setPassword={setNewPassword}
        confirmPassword={confirmPassword}
        setConfirmPassword={setConfirmPassword}
        labelClass={styles.fieldLabel}
      />
      <StatusLine message={action.message()} />
      <div class={actionsFooter}>
        <button
          type="button"
          onClick={() => void change()}
          disabled={action.running() || elevationPrompting() || !passwordCanSubmit(pwProps)}
        >
          {action.running()
            ? (passwordSet()
                ? 'Changing...'
                : 'Setting...')
            : (passwordSet()
                ? 'Change Password'
                : 'Set Password')}
        </button>
      </div>
    </div>
  )
}
