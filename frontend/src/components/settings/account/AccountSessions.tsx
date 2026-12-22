import type { Component } from 'solid-js'
import type { MySession } from '~/generated/proto/leapmux/v1/user_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createMemo, createSignal, For, onMount, Show } from 'solid-js'
import { userClient } from '~/api/clients'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { Spinner } from '~/components/common/Spinner'
import { StatusLine } from '~/components/common/StatusLine'
import { useOptionalAuth } from '~/context/AuthContext'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { formatErrorMessage } from '~/lib/errors'
import { fetchAllPages } from '~/lib/fetchAllPages'
import { pluralize } from '~/lib/plural'
import { useAccountStateChanged } from '~/lib/sync/accountStateBus'
import { createAccountAction } from './createAccountAction'
import * as styles from './credentialList.css'

/** The times and the address of a session, as one line under its name. */
function describeSession(session: MySession): string {
  const parts: string[] = []
  if (session.lastActiveAt)
    parts.push(`Last used ${timestampDate(session.lastActiveAt).toLocaleString()}`)
  if (session.createdAt)
    parts.push(`Signed in ${timestampDate(session.createdAt).toLocaleString()}`)
  // The date when the session ends if nobody uses it before. Each use moves it.
  if (session.expiresAt)
    parts.push(`Ends ${timestampDate(session.expiresAt).toLocaleDateString()}`)
  if (session.ipAddress !== '')
    parts.push(session.ipAddress)
  return parts.join(' · ')
}

/**
 * The browsers and the desktop apps that are signed in to this account, and
 * self-service sign-out.
 *
 * The sibling of `AccountConnectedApps`: the two together list everything that
 * can reach the account. An app holds a credential that its owner authorized,
 * and a session is a sign-in, so LeapMux Desktop is listed here.
 *
 * Neither listing nor either ending requires an elevated session, by the rule
 * that `AccountConnectedApps` states: an ending can only REDUCE access, and
 * the owner of a stolen laptop must not search for a second factor first.
 */
export const AccountSessions: Component = () => {
  const auth = useOptionalAuth()
  const [sessions, setSessions] = createSignal<MySession[]>([])
  const [loading, setLoading] = createSignal(true)
  // Distinct from the outcome of an ending, so a listing that failed never
  // reads as an account without sessions. `AccountConnectedApps` states why.
  const [loadError, setLoadError] = createSignal<string | null>(null)
  const [target, setTarget] = createSignal<MySession | null>(null)
  const [endingOthers, setEndingOthers] = createSignal(false)
  const action = createAccountAction()

  /**
   * The current session first, and then the hub's order, which is the last use.
   * A reader who looks for a lost laptop reads the rest, and the session that
   * has no button does not sit between them.
   */
  const ordered = createMemo(() => [
    ...sessions().filter(session => session.current),
    ...sessions().filter(session => !session.current),
  ])
  const others = createMemo(() => sessions().filter(session => !session.current))
  const hasCurrent = () => others().length < sessions().length

  // Every page, not the first: a session that the panel never drew is one that
  // its owner could not end here.
  const refresh = async () => {
    setLoading(true)
    setLoadError(null)
    try {
      setSessions(await fetchAllPages(
        async (page) => {
          const resp = await userClient.listMySessions({ page })
          return { items: resp.sessions, page: resp.page }
        },
        {
          keyOf: session => session.id,
        },
      ))
    }
    catch (e) {
      setLoadError(formatErrorMessage(e, 'Failed to load the sessions'))
    }
    finally {
      setLoading(false)
    }
  }

  onMount(() => {
    void refresh()
  })

  useAccountStateChanged(
    [AccountStateDomain.CREDENTIALS],
    () => auth?.storageAccount?.() ?? storageAccountId(),
    () => { void refresh() },
  )

  const endOne = async (session: MySession) => {
    await action.run({
      fallback: 'Failed to sign out the session',
      work: async () => {
        await userClient.revokeMySession({ id: session.id })
        setSessions(sessions().filter(s => s.id !== session.id))
        return `Signed out ${session.clientLabel}.`
      },
    })
    setTarget(null)
  }

  /**
   * End every session but this one.
   *
   * ONE call, not one per row. A client loop would miss a session that signed
   * in after the listing, and it would report success after a partial failure.
   */
  const endOthers = async () => {
    await action.run({
      fallback: 'Failed to sign out the other sessions',
      work: async () => {
        const resp = await userClient.revokeMyOtherSessions({})
        setSessions(sessions().filter(session => session.current))
        return `Signed out ${pluralize(Number(resp.revokedSessionCount), 'session')}.`
      },
    })
    setEndingOthers(false)
  }

  return (
    <>
      <div class="vstack gap-4" data-testid="account-sessions">
        <Show when={loading()}>
          <div class={styles.credentialListLoading}><Spinner /></div>
        </Show>
        {/*
          Only solo mode reaches this: a browser that shows the page holds a
          session itself, and the local window of a solo hub needs none.
        */}
        <Show when={!loading() && loadError() === null && sessions().length === 0}>
          <p class={styles.credentialListEmpty}>
            No browser is signed in. This window needs no sign-in, because LeapMux runs on this computer.
          </p>
        </Show>
        <For each={ordered()}>
          {session => (
            <div class={styles.credentialRow} data-testid={`account-session-${session.id}`}>
              <div class={styles.credentialInfo}>
                <span class={styles.credentialName}>
                  {session.clientLabel}
                  <Show when={session.current}>
                    {' '}
                    <span class="badge" data-variant="secondary">This session</span>
                  </Show>
                </span>
                <span class={styles.credentialMeta}>{describeSession(session)}</span>
              </div>
              {/*
                The current session has no button: "Log Out" in the menu is the
                one way to end it, and it also clears the cookie.

                An Oat danger OUTLINE, because this control only OPENS the
                confirmation, whose primary carries the danger weight.
              */}
              <Show when={!session.current}>
                <div class={actionsFooter}>
                  <button
                    type="button"
                    class="outline"
                    data-variant="danger"
                    onClick={() => setTarget(session)}
                    disabled={action.running()}
                  >
                    Sign Out
                  </button>
                </div>
              </Show>
            </div>
          )}
        </For>
        <Show when={loadError()}>
          {text => (
            <StatusLine message={{
              type: 'error',
              text: text(),
            }}
            />
          )}
        </Show>
        <StatusLine message={action.message()} />
        <Show when={others().length > 0}>
          <div class={actionsFooter}>
            <button
              type="button"
              class="outline"
              data-variant="danger"
              onClick={() => setEndingOthers(true)}
              disabled={action.running() || loading()}
            >
              Sign Out All Others
            </button>
          </div>
        </Show>
      </div>

      <Show when={target()}>
        {session => (
          <ConfirmDialog
            title="Sign out this session?"
            confirmLabel="Sign Out"
            danger
            busy={action.running()}
            onCancel={() => setTarget(null)}
            onConfirm={() => void endOne(session())}
          >
            <p>
              {session().clientLabel}
              {' '}
              loses access to your account immediately. The agents and terminals on your other machines
              keep running.
            </p>
            <p>
              A person who has a passkey or your password on that device can sign in again. If the
              device was stolen, also remove its passkey and change your password.
            </p>
          </ConfirmDialog>
        )}
      </Show>

      <Show when={endingOthers()}>
        <ConfirmDialog
          title="Sign out all other sessions?"
          confirmLabel="Sign Out All Others"
          danger
          busy={action.running()}
          onCancel={() => setEndingOthers(false)}
          onConfirm={() => void endOthers()}
        >
          <p>
            {/* The COUNT, stated, because this ending takes sessions that the
                reader does not see in front of them. */}
            {others().length === 1
              ? 'The other session loses'
              : `All ${others().length} other sessions lose`}
            {' '}
            access to your account immediately.
            <Show when={hasCurrent()}>
              {' '}
              This session stays signed in.
            </Show>
            {' '}
            Your connected apps keep their access.
          </p>
        </ConfirmDialog>
      </Show>
    </>
  )
}
