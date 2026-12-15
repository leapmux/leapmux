import type { Component } from 'solid-js'
import { For, onCleanup, Show } from 'solid-js'
import { userClient } from '~/api/clients'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { StatusLine } from '~/components/common/StatusLine'
import { useAuth } from '~/context/AuthContext'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { elevationPrompting } from '~/lib/elevationPrompt'
import { subscribeAccountStateChanged } from '~/lib/sync/accountStateBus'
import * as styles from './accountFields.css'
import { createAccountAction } from './createAccountAction'
import * as listStyles from './credentialList.css'

/**
 * The identity providers this account signs in through, and the control that
 * detaches one.
 *
 * The row RENDERS EVEN WHEN EMPTY, unlike the section it replaced, which
 * appeared only for an account that already had a link. A settings row that
 * appears and disappears leaves the reader unable to tell "I have no links"
 * from "this hub has no providers"; the empty state says which.
 */
export const AccountLinkedProviders: Component = () => {
  const auth = useAuth()
  // KEYED by the provider id: one row's request must disable that row's own
  // control, and not every row's.
  const action = createAccountAction<string>()

  const providers = () => auth.user()?.oauthProviders ?? []

  onCleanup(subscribeAccountStateChanged([AccountStateDomain.CREDENTIALS], (event) => {
    const accountKey = auth.storageAccount?.() ?? storageAccountId()
    if (!accountKey || event.accountKey !== accountKey)
      return
    void (auth.refreshProfile ?? auth.refreshUser)?.()
  }))

  const detach = async (providerId: string) => {
    await action.run({
      token: providerId,
      fallback: 'Failed to unlink provider',
      work: async () => {
        // Opened BEFORE the request leaves, so a reply that lands after an
        // identity change re-reads the new identity instead of adopting this one.
        const adopt = auth.openUserAdoption()
        const resp = await userClient.unlinkOAuthProvider({ providerId })
        // AWAITED, and inside the work: `busy` clears when this resolves, so
        // an unawaited adoption would re-enable the control while the stale
        // user still lists the provider that the hub just detached. A second click
        // sends the same request, the hub answers NotFound, and this panel
        // reports a failure for an operation that SUCCEEDED.
        await adopt(resp.user)
        // The row disappears, which is the whole report.
        return null
      },
    })
  }

  return (
    <div class="vstack gap-2">
      <Show when={providers().length === 0}>
        <p class={listStyles.credentialListEmpty}>This account signs in with no identity provider.</p>
      </Show>
      <For each={providers()}>
        {provider => (
          <div class={listStyles.credentialRow}>
            <span class={styles.linkedAccountName}>{provider.name}</span>
            {/*
              This panel lists a DISABLED provider, and must say so. The hub
              reports the link either way so the owner can detach it — filtering
              it out left them holding a login method they could neither use nor
              remove — but nothing behind it works: every OAuth leg answers 403
              "provider disabled". Without this the row is indistinguishable
              from a working one, and the user reasonably tries to sign in with
              it.
            */}
            <Show when={!provider.enabled}>
              <span class={styles.linkedAccountDisabled} data-testid={`linked-disabled-${provider.id}`}>
                Turned off by an administrator — you cannot sign in with it
              </span>
            </Show>
            {/*
              A danger-styled ConfirmButton: unlinking ends a login method in
              one request, with no dialog of its own, so the two-click arming
              IS the confirmation -- the same guard every row-level destructive
              control in Preferences carries.
            */}
            <div class={actionsFooter}>
              <ConfirmButton
                class="outline"
                data-variant="danger"
                confirmLabel="Unlink?"
                onClick={() => void detach(provider.id)}
                disabled={action.busy() === provider.id || elevationPrompting()}
              >
                {action.busy() === provider.id
                  ? 'Unlinking...'
                  : 'Unlink'}
              </ConfirmButton>
            </div>
          </div>
        )}
      </For>
      <StatusLine message={action.message()} />
    </div>
  )
}
