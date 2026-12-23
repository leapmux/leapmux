import type { Component } from 'solid-js'

import type { OAuthProviderInfo } from '~/generated/proto/leapmux/v1/auth_pb'
import { A, useNavigate, useSearchParams } from '@solidjs/router'
import { createEffect, createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { AuthMethodPillGroup } from '~/components/common/AuthMethodPillGroup'
import { CaptchaSection } from '~/components/common/CaptchaSection'
import { DesktopResetRecovery } from '~/components/common/DesktopResetRecovery'
import { OAuthProviderList } from '~/components/common/OAuthProviderList'
import { Spinner } from '~/components/common/Spinner'
import { useAuth } from '~/context/AuthContext'
import { USERNAME_SOLO } from '~/generated/contracts/validate'
import { createAuthMethodSelection } from '~/lib/authMethodSelection'
import { createCaptchaForm } from '~/lib/captchaForm'
import { followDestination, postSignInDestination } from '~/lib/postAuthNavigate'
import { stringParam } from '~/lib/searchParam'
import { isEmailEnabled, isSignupEnabled, isSoloMode, loadOAuthProviders } from '~/lib/systemInfo'
import { isPasskeyCeremonyCancelled } from '~/lib/webauthn'
import { errorText, pageCard } from '~/styles/shared.css'
import * as styles from './LoginPage.css'

export const LoginPage: Component = () => {
  const auth = useAuth()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const [typedUsername, setTypedUsername] = createSignal('')
  /*
   * DERIVED, never a seeded signal. `isSoloMode()` is a plain module read whose
   * pre-bootstrap value is a fabrication, and both gates above render this page
   * WHILE that load is in flight -- `SetupGate` says so ("On the four
   * credential pages the unknown answer costs nothing, so they render") and so
   * does `SignedOutOnly`. A signal seeded from it therefore held `''` on every
   * bookmarked or reloaded `/login`, while the reactive `readOnly` below flipped
   * true when the snapshot landed: an empty field nobody could type in, and a
   * Sign In button `canSubmit` never enabled. Reading it here instead re-runs
   * when the answer arrives.
   */
  const username = () => (isSoloMode()
    ? USERNAME_SOLO
    : typedUsername())
  const [password, setPassword] = createSignal('')
  const methodSelection = createAuthMethodSelection('login')
  const effectiveMethod = methodSelection.effectiveMethod
  const [submitting, setSubmitting] = createSignal(false)
  // The last passkey prompt ended without a passkey: the user dismissed it, or the
  // browser had none to offer. A browser does not say which, so the text below fits both.
  const [passkeyPromptDismissed, setPasskeyPromptDismissed] = createSignal(false)
  const [oauthProviders, setOAuthProviders] = createSignal<OAuthProviderInfo[]>([])
  const captcha = createCaptchaForm()
  let usernameRef!: HTMLInputElement
  let passwordRef!: HTMLInputElement

  // Two guards above this page answer hubs with no login to offer. A local IPC
  // solo connection needs no credential, so `SignedOutOnly` sends it to the
  // app. A hub whose first-run setup is not complete has no account, so
  // `SetupGate` sends them to `/setup`. Both guards cover every credential
  // address rather than this one alone.
  //
  // What stays here is the page's own setup, and it still requires
  // `auth.loading()`. Before the first system-info load the getters answer
  // fabricated defaults -- `isSignupEnabled()` reads `false` -- so an
  // `onMount` that sampled them on a load which won the race pinned the signup
  // link off and never looked again.
  //
  // createEffect, not onMount: it re-runs when `auth.loading()` flips, which is
  // the earliest moment the getters are answers rather than guesses.
  //
  // The effect body stays SYNCHRONOUS. Solid tracks reads only up to the first
  // await, so an `async` effect silently stops tracking anything after it --
  // here that would have made `auth.loading()` the only reliable dependency by
  // accident rather than by design. The one async step (fetching OAuth
  // providers) is a fire-and-forget continuation at the end, which needs no
  // tracking: it reads nothing reactive and only writes.
  //
  // The captcha gate does NOT depend on `auth.loading()`: that signal flips on
  // every attempt, which would tear the widget down mid-session. It tracks the
  // system-info signal instead (see createCaptchaForm).
  let bootstrapped = false
  createEffect(() => {
    if (auth.loading() || bootstrapped) {
      return
    }
    bootstrapped = true

    // The solo rule is NOT here. `SignedOutOnly` carries it for all five
    // credential pages, so this page no longer keeps a copy that reached one.
    //
    // Focus the first empty input field (username if both empty).
    if (!usernameRef.value) {
      usernameRef.focus()
    }
    else if (!passwordRef.value) {
      passwordRef.focus()
    }

    void loadOAuthProviders().then(setOAuthProviders)
  })

  const canSubmit = () => {
    if (captcha.blocksSubmit())
      return false
    // The passkey selects the account, so this method asks for nothing.
    return effectiveMethod() === 'passkey' || (!!username() && !!password())
  }

  /** Whether a submit must not start a sign-in now. The button and the handler both read it. */
  const submitBlocked = () => submitting() || !canSubmit()

  const handleSubmit = async (e: Event) => {
    e.preventDefault()
    // The same rule as the button. A password manager can submit the form
    // itself, past a disabled button. While the system info is pending, the
    // form cannot tell whether the hub requires a captcha, so a sign-in sent
    // then can arrive without a captcha that the hub requires.
    if (submitBlocked())
      return
    setSubmitting(true)
    setPasskeyPromptDismissed(false)
    try {
      // The redirect rides the sign-in, because a sign-in that could not
      // report its account recovers, and recovery owns the navigation then.
      const redirect = stringParam(searchParams.redirect)
      const opts = { redirect }
      const result = effectiveMethod() === 'passkey'
        ? await auth.loginWithPasskey(captcha.fields(), opts)
        : await auth.login(username(), password(), captcha.fields(), opts)
      // Only an adopted account is this page's to route. A recovering one
      // belongs to SignInRecoveryGate, which has replaced this page, and a
      // superseded one to the newer operation. The sign-in already seeded the
      // resend cooldown from its report.
      //
      // A CLI login bounces here with `?redirect=/oauth/authorize...`, and
      // that address belongs to the hub's mux, so `followDestination` loads
      // it as a full document. A client-side transition would render the
      // SPA's 404 page while the CLI waits for a consent screen nobody ever
      // sees.
      if (result.outcome === 'adopted')
        followDestination(navigate, postSignInDestination(result.verificationRequired, redirect))
    }
    catch (err) {
      // The auth context captures the error. A rejected captcha (expired
      // solve, replay) must not linger: force a fresh challenge. Pass
      // the error so PermissionDenied refreshes captcha system-info.
      captcha.reset(err)
      setPasskeyPromptDismissed(isPasskeyCeremonyCancelled(err))
    }
    finally {
      setSubmitting(false)
    }
  }

  const oauthLoginUrl = (provider: OAuthProviderInfo) => {
    const redirect = stringParam(searchParams.redirect) ?? ''
    const url = provider.loginUrl
    if (redirect) {
      return `${url}?redirect=${encodeURIComponent(redirect)}`
    }
    return url
  }

  const captchaAction = methodSelection.captchaAction

  return (
    <div class={styles.container}>
      <div class={pageCard}>
        <h1>LeapMux</h1>
        <DesktopResetRecovery class={styles.resetRecovery} />
        <Show when={oauthProviders().length > 0}>
          <OAuthProviderList
            providers={oauthProviders()}
            verb="Sign In with"
            dividerText="or"
            buildUrl={oauthLoginUrl}
          />
        </Show>
        <form class="vstack gap-4" onSubmit={handleSubmit}>
          <AuthMethodPillGroup
            label="Sign-in method"
            selection={methodSelection}
          />
          <Show
            when={effectiveMethod() === 'password'}
            fallback={(
              <p class={styles.passkeyHint}>
                Your browser asks you to choose a passkey. You do not need your username.
              </p>
            )}
          >
            <label>
              Username
              {/*
                * READ-ONLY on a solo hub. It has exactly one account, named
                * "solo", so a free field could only be filled in with a name
                * that cannot sign in -- and the person typing it has no way to
                * discover the right one.
                *
                * `readOnly` rather than `disabled`: a disabled input is dropped
                * from the form and skipped by the keyboard, and this value is
                * the one the request needs.
                */}
              <input
                ref={usernameRef}
                type="text"
                value={username()}
                readOnly={isSoloMode()}
                onInput={e => setTypedUsername(e.currentTarget.value)}
                autocomplete="username"
              />
            </label>
            <label>
              Password
              <input
                ref={passwordRef}
                type="password"
                value={password()}
                onInput={e => setPassword(e.currentTarget.value)}
                autocomplete="current-password"
              />
            </label>
          </Show>
          <CaptchaSection action={captchaAction()} captcha={captcha} />
          <Show when={auth.error()}>
            <div class={errorText}>{auth.error()}</div>
          </Show>
          <Show when={effectiveMethod() === 'passkey' && passkeyPromptDismissed()}>
            <p class={styles.passkeyHint} role="status">
              You did not choose a passkey. If your browser did not offer yours, sign in
              another way, and add a passkey in Preferences → Account.
              {' '}
              {isEmailEnabled()
                ? 'If you have no other way, click “Can\'t sign in?”.'
                : 'If you have no other way, ask an administrator to reset your password.'}
            </p>
          </Show>
          <div class={actionsFooter}>
            <button
              type="submit"
              disabled={submitBlocked()}
            >
              <Show when={submitting()}><Spinner /></Show>
              {submitting()
                ? 'Signing in…'
                : effectiveMethod() === 'passkey'
                  ? 'Sign In with Passkey'
                  : 'Sign In'}
            </button>
          </div>
          {/* Shown for BOTH sign-in methods: recovery verifies the account's
              email, so it applies to a lost passkey or provider as much as a
              lost password. Hidden only when the hub cannot send mail. */}
          <Show when={isEmailEnabled()}>
            <div>
              <A href="/recover-account">Can't sign in?</A>
            </div>
          </Show>
        </form>
        <Show when={isSignupEnabled()}>
          <div class={styles.authFooter}>
            <A href="/signup">Sign Up</A>
          </div>
        </Show>
      </div>
    </div>
  )
}
