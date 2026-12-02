import type { Location } from '@solidjs/router'
import type { Component } from 'solid-js'
import { useLocation, useNavigate } from '@solidjs/router'
import ArrowLeftRight from 'lucide-solid/icons/arrow-left-right'
import ExternalLink from 'lucide-solid/icons/external-link'
import Globe from 'lucide-solid/icons/globe'
import { Show } from 'solid-js'
import { DesktopResetRecovery } from '~/components/common/DesktopResetRecovery'
import { Icon } from '~/components/common/Icon'
import { useAuth } from '~/context/AuthContext'
import { hubOrigin } from '~/lib/hubSite'
import { requestDesktopSwitchMode } from '~/lib/localStopConfirm'
import { followDestination, normalizeRoutePath, postSignInDestination } from '~/lib/postAuthNavigate'
import { stringParam } from '~/lib/searchParam'
import { BrowserCeremonyWaiting } from './BrowserCeremonyWaiting'
import * as styles from './BrowserSignIn.css'
import * as ceremonyPage from './ceremonyPage.css'
import { useBrowserCeremony } from './useBrowserCeremony'

/** Recovery owns navigation after the sign-in view is gone. */
function resolveRecoveryRedirect(location: Location): string | null | undefined {
  if (normalizeRoutePath(location.pathname).toLowerCase() === '/login')
    return stringParam(location.query.redirect)
  return null
}

/**
 * Desktop sign-in view for remote-Hub mode. Runs a browser ceremony with
 * PKCE through the sidecar's loopback redirect. The Hub's own pages handle
 * the password, passkey or OAuth sign-in; the sidecar receives the session
 * cookie and this view adopts the user.
 */
export const BrowserSignIn: Component<{
  /** The pathname owner survives the guard hiding this view after adoption. */
  isCurrentArrival: () => boolean
}> = (props) => {
  const navigate = useNavigate()
  const location = useLocation()
  const auth = useAuth()

  const ceremony = useBrowserCeremony('sign-in', async () => {
    // Recovery resolves the redirect after the account read completes, even
    // when the gate has already hidden this view.
    const result = await auth.adoptBrowserSignIn({ redirect: resolveRecoveryRedirect })
    if (result.outcome === 'adopted' && props.isCurrentArrival()) {
      const redirect = stringParam(location.query.redirect)
      followDestination(navigate, postSignInDestination(result.verificationRequired, redirect))
    }
    // Every other outcome: sign-in recovery or a newer operation owns the state.
  })
  const waitingFlow = () => {
    const state = ceremony.state()
    return state.phase === 'waiting'
      ? state.flow
      : null
  }
  const failure = () => {
    const state = ceremony.state()
    return state.phase === 'idle'
      ? state.failure
      : ''
  }

  return (
    <div class={ceremonyPage.container}>
      <div class={ceremonyPage.card}>
        <div class={ceremonyPage.header}>
          <h1 class={ceremonyPage.title}>Sign in to LeapMux</h1>
          <p class={ceremonyPage.hubPill}>
            <Icon icon={Globe} size="xs" class={ceremonyPage.hubIcon} />
            <span>{`Hub: ${hubOrigin()}`}</span>
          </p>
        </div>
        <DesktopResetRecovery />
        <Show when={ceremony.state().phase === 'idle'}>
          <p class={ceremonyPage.description}>
            LeapMux signs you in through your browser.
          </p>
          <button type="button" class={styles.primaryButton} onClick={() => void ceremony.start()}>
            <Icon icon={ExternalLink} size="sm" />
            <span>Sign in with your browser</span>
          </button>
        </Show>
        <Show when={ceremony.state().phase !== 'idle'}>
          <BrowserCeremonyWaiting
            flow={waitingFlow()}
            descriptionClass={ceremonyPage.description}
            onCancel={ceremony.cancel}
          />
        </Show>
        <Show when={failure()}>
          <p class={ceremonyPage.error}>{failure()}</p>
        </Show>
        <div class={ceremonyPage.footer}>
          <button
            type="button"
            class={styles.switchMode}
            onClick={() => void requestDesktopSwitchMode()}
          >
            <Icon icon={ArrowLeftRight} size="xs" />
            <span>Switch mode...</span>
          </button>
        </div>
      </div>
    </div>
  )
}
