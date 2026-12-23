import type { SignInRecovery } from '~/context/AuthContext'
import { Code, ConnectError } from '@connectrpc/connect'
import { createMemoryHistory, MemoryRouter, Route } from '@solidjs/router'
/// <reference types="vitest/globals" />
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { CaptchaProvider } from '~/generated/proto/leapmux/v1/system_pb'
import { PasskeyCeremonyCancelledError } from '~/lib/webauthn'
import { settle } from '~/test-support/async'
import { fireCaptchaUnavailable, resetCaptchaMocks, setMockCaptchaPayload } from '~/test-support/captchaMocks'
import { mockLoadOAuthProviders, mockLoadSystemInfo, resetSystemInfoMock, setSystemInfoMock } from '~/test-support/systemInfoMock'

import { reasonOf } from '~/test-support/tooltipReason'
import { LoginPage } from './LoginPage'
import { SignInRecoveryGate } from './SignInRecoveryGate'

vi.mock('~/api/clients', () => ({
  authClient: {
    login: vi.fn(),
    logout: vi.fn(),
    getCurrentUser: vi.fn(),
  },
}))

// The shared systemInfo mock: every getter reads through a real Solid
// signal, exactly as the production module derives them from its
// snapshot signal, so a runtime toggle re-evaluates the gates that read
// it (a plain vi.fn would freeze the first answer inside a <Show>).
// Tests patch values with setSystemInfoMock and reset in beforeEach.
vi.mock('~/lib/systemInfo', async () => {
  const m = await import('~/test-support/systemInfoMock')
  return m.systemInfoMock
})

vi.mock('~/components/common/CaptchaField', async () => (await import('~/test-support/captchaMocks')).captchaFieldMock)
vi.mock('~/components/common/CaptchaHoneypot', async () => (await import('~/test-support/captchaMocks')).captchaHoneypotMock)

const mockLogin = vi.fn()
const mockLoginWithPasskey = vi.fn()
const mockUser = vi.fn<() => { id: string, username: string } | null>(() => null)
// `loading` is a real signal so a test can hold the page in the pre-bootstrap
// state and then release it, which is the whole shape of the race below.
const [authLoading, setAuthLoading] = createSignal(false)
// The sign-in recovery the gate renders; a test sets it when a login resolves
// as `recovering`.
const [signInRecovery, setSignInRecovery] = createSignal<SignInRecovery | null>(null)
vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    user: () => mockUser(),
    loading: () => authLoading(),
    error: () => null,
    login: mockLogin,
    loginWithPasskey: mockLoginWithPasskey,
    logout: vi.fn(),
    setAuth: vi.fn(),
    signInRecovery: () => signInRecovery(),
    retrySignInRecovery: vi.fn(),
    finishSignInRecovery: () => setSignInRecovery(null),
    verificationResendAvailableAt: () => undefined,
    isAuthenticated: () => false,
  }),
  AuthProvider: (props: { children: unknown }) => <>{props.children}</>,
}))

function renderLoginPage(initialPath = '/login') {
  const history = createMemoryHistory()
  history.set({ value: initialPath, replace: true, scroll: false })
  return render(() => (
    <MemoryRouter history={history} root={props => <SignInRecoveryGate>{props.children}</SignInRecoveryGate>}>
      <Route path="/login" component={LoginPage} />
      <Route path="/" component={() => <div data-testid="app-home" />} />
      <Route path="/verify-email" component={() => <div data-testid="verify-email-page" />} />
    </MemoryRouter>
  ))
}

describe('LoginPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetSystemInfoMock()
    resetCaptchaMocks()
    setAuthLoading(false)
    setSignInRecovery(null)
    mockLogin.mockResolvedValue({ outcome: 'adopted', verificationRequired: false })
    mockLoginWithPasskey.mockResolvedValue({ outcome: 'adopted', verificationRequired: false })
  })

  // A solo hub has exactly ONE account, named "solo". A free username field
  // could only be filled in with a name that cannot sign in, and the person
  // typing it has no way to discover the right one.
  //
  // `readOnly` and not `disabled`: a disabled input is dropped from the form
  // and skipped by the keyboard, and this value is the one the request needs.
  it('fixes the username to the single account on a solo hub', async () => {
    setSystemInfoMock({ soloMode: true })
    renderLoginPage()

    const username = await screen.findByLabelText('Username')
    expect(username).toHaveValue('solo')
    expect(username).toHaveAttribute('readonly')
  })

  it('leaves the username free on a multi-user hub', async () => {
    setSystemInfoMock({ soloMode: false })
    renderLoginPage()

    const username = await screen.findByLabelText('Username')
    expect(username).toHaveValue('')
    expect(username).not.toHaveAttribute('readonly')
  })

  // The BOOTSTRAP RACE, which the two tests above cannot see: they set the
  // mock before rendering, and the real page renders while `loadSystemInfo` is
  // still in flight. `SetupGate` and `SignedOutOnly` both say so, so a
  // bookmarked or reloaded `/login` on a solo hub sampled the fabricated
  // `soloMode = false`.
  //
  // A seeded signal kept that `''` for ever while the `readOnly` attribute
  // flipped when the answer landed -- an empty field nobody could type in, on
  // the one hub whose account name they could not guess.
  it('fills the username in when the hub answers after the page renders', async () => {
    setSystemInfoMock({ soloMode: false })
    renderLoginPage()

    const username = await screen.findByLabelText('Username')
    expect(username).toHaveValue('')

    setSystemInfoMock({ soloMode: true })

    await vi.waitFor(() => expect(screen.getByLabelText('Username')).toHaveValue('solo'))
    expect(screen.getByLabelText('Username')).toHaveAttribute('readonly')

    // And the form can be submitted, which is what the empty field took away:
    // canSubmit refuses on `!username()`.
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'correct-horse-battery-staple' },
    })
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeEnabled()
  })

  // This pins the bootstrap race. The system-info getters are plain module
  // reads whose pre-fetch values are fabrications (signupEnabled = false), so
  // sampling them before bootstrap resolves is sampling a guess. It used to
  // run in onMount, which fires once and never re-checks, so on any load that
  // finished before the RPC the signup link stayed off permanently. The decision must
  // therefore wait for auth.loading() to clear and must still happen
  // afterwards.
  //
  // It models the getter faithfully: the module's fabricated default while
  // bootstrap is in flight, and the truth afterwards. Reading it early
  // therefore yields the WRONG answer, not merely an early one -- which is
  // what made the onMount version fail silently and forever.
  //
  // Two redirects are NOT here any more. `SetupGate` answers the fresh install
  // above the router outlet, and `SignedOutOnly` answers the solo hub for all
  // five credential pages. See SetupGate.test.tsx and SignedOutOnly.test.tsx.

  it('shows the signup link once bootstrap enables it', async () => {
    setSystemInfoMock({ signupEnabled: false })
    setAuthLoading(true)

    renderLoginPage()
    expect(screen.queryByRole('link', { name: 'Sign Up' })).not.toBeInTheDocument()

    setSystemInfoMock({ signupEnabled: true })
    setAuthLoading(false)

    await vi.waitFor(() => {
      expect(screen.getByRole('link', { name: 'Sign Up' })).toBeInTheDocument()
    })
  })

  it('renders email/password form when no oauth providers', async () => {
    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    expect(screen.getByLabelText('Password')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeInTheDocument()
    expect(screen.queryByText(/Sign In with/)).not.toBeInTheDocument()
  })

  // Autofill lands before the bootstrap effect picks a field to focus, so
  // the values must be in place while bootstrap is still held.
  it('focuses the first empty input: the password when only the username is autofilled', async () => {
    setAuthLoading(true)
    renderLoginPage()

    const username = screen.getByLabelText('Username') as HTMLInputElement
    const password = screen.getByLabelText('Password') as HTMLInputElement
    username.value = 'admin' // the browser's username-only autofill

    setAuthLoading(false)
    await vi.waitFor(() => {
      expect(document.activeElement).toBe(password)
    })
  })

  it('focuses the username when both inputs are empty', async () => {
    setAuthLoading(true)
    renderLoginPage()

    const username = screen.getByLabelText('Username') as HTMLInputElement

    setAuthLoading(false)
    await vi.waitFor(() => {
      expect(document.activeElement).toBe(username)
    })
  })

  it('renders oauth buttons when providers are configured', async () => {
    mockLoadOAuthProviders.mockResolvedValue([
      {
        id: 'p1',
        name: 'Google',
        providerType: 'oidc',
        loginUrl: '/auth/idp/p1/login',
      },
      {
        id: 'p2',
        name: 'GitHub',
        providerType: 'github',
        loginUrl: '/auth/idp/p2/login',
      },
    ])

    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByText(/Sign In with Google/)).toBeInTheDocument()
    })
    expect(screen.getByText(/Sign In with GitHub/)).toBeInTheDocument()
    expect(screen.getByText('or')).toBeInTheDocument()
    expect(screen.getByLabelText('Username')).toBeInTheDocument()
  })

  it('oauth button links to correct login url', async () => {
    mockLoadOAuthProviders.mockResolvedValue([
      {
        id: 'p1',
        name: 'TestProvider',
        providerType: 'oidc',
        loginUrl: '/auth/idp/p1/login',
      },
    ])

    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByText(/Sign In with TestProvider/)).toBeInTheDocument()
    })

    const link = screen.getByText(/Sign In with TestProvider/).closest('a')
    expect(link).toHaveAttribute('href', '/auth/idp/p1/login')
  })

  it('shows signup link when signup is enabled', async () => {
    setSystemInfoMock({ signupEnabled: true })

    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByText('Sign Up')).toBeInTheDocument()
    })
  })

  it('renders provider with long name correctly', async () => {
    mockLoadOAuthProviders.mockResolvedValue([
      {
        id: 'p1',
        name: 'Corporate Azure Active Directory',
        providerType: 'oidc',
        loginUrl: '/auth/idp/p1/login',
      },
    ])

    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByText(/Sign In with Corporate Azure Active Directory/)).toBeInTheDocument()
    })
  })

  it('disables Sign in button when username is empty', async () => {
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })

    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeDisabled()
  })

  it('disables Sign in button when password is empty', async () => {
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })

    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeDisabled()
  })

  it('disables Sign in button when both fields are empty', async () => {
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByRole('button', { name: 'Sign In' })).toBeInTheDocument()
    })

    expect(screen.getByRole('button', { name: 'Sign In' })).toBeDisabled()
  })

  it('enables Sign in button when both fields have values', async () => {
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })

    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeEnabled()
  })

  it('requires a solved captcha before Sign in unlocks when the hub enables captcha', async () => {
    setSystemInfoMock({ captchaEnabled: true })
    setMockCaptchaPayload(null)
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })

    // Captcha enabled and unsolved: the button stays disabled with both
    // credentials filled — the disable half of the predicate the old test
    // never drove.
    expect(screen.getByTestId('captcha-field')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeDisabled()

    // The widget reports a solve: the button unlocks and the payload and
    // honeypot ride on the login call.
    setMockCaptchaPayload('ZmFrZS1wYXlsb2Fk')
    await vi.waitFor(() => {
      expect(screen.getByRole('button', { name: 'Sign In' })).toBeEnabled()
    })

    mockLogin.mockImplementation(() => Promise.resolve())
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))
    await vi.waitFor(() => {
      expect(mockLogin).toHaveBeenCalledWith('alice', 'secret', {
        captcha: { payload: 'ZmFrZS1wYXlsb2Fk', honeypot: '' },
      }, { redirect: undefined })
    })
  })

  it('keeps Sign in disabled until bootstrap answers the captcha question', async () => {
    // Fail closed: submitting against an unknown captcha policy would send
    // an empty payload the hub denies, so the button waits for the answer.
    setSystemInfoMock({ loaded: false, captchaEnabled: false })
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    // Both credentials are filled; the only blocker is the unanswered
    // captcha question.
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeDisabled()

    // The mock's loaded flag is a real signal, so the flip alone re-runs
    // the disabled expression.
    setSystemInfoMock({ loaded: true })
    await vi.waitFor(() => {
      expect(screen.getByRole('button', { name: 'Sign In' })).toBeEnabled()
    })
  })

  // A password manager can submit the form itself, past the disabled button.
  // While the system info is pending, the form cannot tell whether the hub
  // requires a captcha, so a sign-in sent then can arrive without a captcha
  // that the hub requires. So the handler refuses exactly when the button
  // does.
  it('refuses a programmatic submit until bootstrap answers the captcha question', async () => {
    setSystemInfoMock({ loaded: false })
    renderLoginPage()
    fireEvent.input(await screen.findByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    const form = screen.getByRole('button', { name: 'Sign In' }).closest('form')!

    form.requestSubmit()
    await settle()
    expect(mockLogin).not.toHaveBeenCalled()

    setSystemInfoMock({ loaded: true })
    await vi.waitFor(() => expect(screen.getByRole('button', { name: 'Sign In' })).toBeEnabled())
    form.requestSubmit()
    await vi.waitFor(() => expect(mockLogin).toHaveBeenCalledOnce())
  })

  // The same programmatic submit during a sign-in in flight would start a
  // second sign-in that supersedes the first.
  it('refuses a programmatic submit while a sign-in is in flight', async () => {
    const pending = new Promise<never>(() => {})
    mockLogin.mockReturnValue(pending)
    renderLoginPage()
    fireEvent.input(await screen.findByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    const form = screen.getByRole('button', { name: 'Sign In' }).closest('form')!

    form.requestSubmit()
    expect(await screen.findByRole('button', { name: 'Signing in…' })).toBeDisabled()
    form.requestSubmit()
    await settle()

    expect(mockLogin).toHaveBeenCalledOnce()
  })

  it('passes the login action to the captcha field under an external provider', async () => {
    // The dispatcher test covers provider switching; this pins the page's
    // half of the contract — with Turnstile selected (site key present),
    // the page tells the field which procedure the token is for. A
    // wrong action would make the hub's siteverify action check deny every
    // login token even though the widget solved fine.
    setSystemInfoMock({ captchaEnabled: true, captchaProvider: CaptchaProvider.TURNSTILE, captchaSiteKey: '1x00000000000000000000AA' })
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByTestId('captcha-field')).toBeInTheDocument()
    })
    expect(screen.getByTestId('captcha-field')).toHaveAttribute('data-action', 'login')
  })

  it('stands down and unlocks when the hub reports no challenge', async () => {
    // The admin disabled captcha after the page loaded: the widget's
    // fetch answers "no challenge" and the form must lift the requirement
    // instead of dead-locking on a solve that cannot arrive.
    setSystemInfoMock({ captchaEnabled: true })
    setMockCaptchaPayload(null)
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByTestId('captcha-field')).toBeInTheDocument()
    })
    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    expect(screen.getByRole('button', { name: 'Sign In' })).toBeDisabled()

    fireCaptchaUnavailable()
    await vi.waitFor(() => {
      expect(screen.getByRole('button', { name: 'Sign In' })).toBeEnabled()
    })
  })

  it('sends whatever the honeypot captured with the login attempt', async () => {
    mockLogin.mockImplementation(() => Promise.resolve())
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    // A value that an autofill heuristic drops into the hidden input must
    // reach the request — the server checks it even with captcha off.
    fireEvent.input(screen.getByTestId('website-field'), {
      target: { value: 'http://spam.example' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))
    await vi.waitFor(() => {
      expect(mockLogin).toHaveBeenCalledWith('alice', 'secret', {
        captcha: { payload: '', honeypot: 'http://spam.example' },
      }, { redirect: undefined })
    })
  })

  it('keeps button disabled after successful login', async () => {
    mockLogin.mockImplementation(() => {
      mockUser.mockReturnValue({ id: 'u1', username: 'alice' })
      return Promise.resolve({ outcome: 'adopted', verificationRequired: false })
    })

    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })

    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })

    const button = screen.getByRole('button', { name: 'Sign In' })
    fireEvent.click(button)

    // Wait for login to complete.
    await vi.waitFor(() => {
      expect(mockLogin).toHaveBeenCalledOnce()
    })

    // Flush microtasks so the async handler finishes.
    await new Promise(r => setTimeout(r, 0))

    // The button should never revert to 'Sign in' after a successful login.
    expect(screen.queryByRole('button', { name: 'Sign In' })).not.toBeInTheDocument()
  })

  // A login that SUCCEEDED but could not report its account recovers. The
  // page routes nothing: SignInRecoveryGate replaces it, so the form does not
  // come back for a second submit, and the recovery panel shows instead.
  it('shows the recovery panel, not the re-enabled form, for a login with no account', async () => {
    mockLogin.mockImplementation(() => {
      setSignInRecovery({
        read: { kind: 'failed', message: 'account read failed' },
        verificationRequired: false,
      })
      return Promise.resolve({ outcome: 'recovering', verificationRequired: false })
    })

    renderLoginPage()

    fireEvent.input(await screen.findByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))

    expect(await screen.findByTestId('signin-recovery')).toHaveTextContent('account read failed')
    expect(screen.queryByRole('button', { name: 'Sign In' })).not.toBeInTheDocument()
    expect(screen.queryByTestId('app-home')).not.toBeInTheDocument()
    expect(mockLogin).toHaveBeenCalledOnce()
  })

  it('redirects to / after successful login when no redirect param', async () => {
    mockLogin.mockImplementation(() => {
      mockUser.mockReturnValue({ id: 'u1', username: 'alice' })
      return Promise.resolve({ outcome: 'adopted', verificationRequired: false })
    })

    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })

    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))

    // Flat user-owned home is `/` (no org slug).
    expect(await screen.findByTestId('app-home')).toBeInTheDocument()
  })

  it('redirects to /verify-email when login reports verification required', async () => {
    mockLogin.mockImplementation(() => {
      mockUser.mockReturnValue({ id: 'u1', username: 'alice' })
      return Promise.resolve({ outcome: 'adopted', verificationRequired: true })
    })

    renderLoginPage()

    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })

    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))

    expect(await screen.findByTestId('verify-email-page')).toBeInTheDocument()
  })

  // The redirect rides the sign-in, because a sign-in that recovers hands the
  // navigation to SignInRecoveryGate, which reads the redirect from there.
  it('forwards the redirect to the sign-in and follows it after an adopted login', async () => {
    renderLoginPage(`/login?redirect=${encodeURIComponent('/?from=cli')}`)

    fireEvent.input(await screen.findByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))

    expect(await screen.findByTestId('app-home')).toBeInTheDocument()
    expect(mockLogin).toHaveBeenCalledExactlyOnceWith('alice', 'secret', expect.any(Object), { redirect: '/?from=cli' })
  })

  // A CLI login bounces here with a consent address that the hub's mux
  // serves. A client-side transition would render the SPA's 404 page, so the
  // page loads it as a full document.
  it('loads a hub-served redirect as a full document after an adopted login', async () => {
    const consent = '/oauth/authorize?client_id=leapmux-cli&state=s1'
    const assign = vi.fn()
    vi.stubGlobal('location', { assign })
    try {
      renderLoginPage(`/login?redirect=${encodeURIComponent(consent)}`)
      fireEvent.input(await screen.findByLabelText('Username'), {
        target: { value: 'alice' },
      })
      fireEvent.input(screen.getByLabelText('Password'), {
        target: { value: 'secret' },
      })
      fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))

      await vi.waitFor(() => expect(assign).toHaveBeenCalledExactlyOnceWith(consent))
      expect(screen.queryByTestId('app-home')).not.toBeInTheDocument()
    }
    finally {
      vi.unstubAllGlobals()
    }
  })

  // Verification comes first: the account verifies its address before it
  // continues to the consent page.
  it('sends an account that must verify to /verify-email over a consent redirect', async () => {
    mockLogin.mockResolvedValue({ outcome: 'adopted', verificationRequired: true })
    renderLoginPage(`/login?redirect=${encodeURIComponent('/oauth/authorize?state=s1')}`)
    fireEvent.input(await screen.findByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))

    expect(await screen.findByTestId('verify-email-page')).toBeInTheDocument()
  })

  // The passkey itself selects the account. A username field would ask for a
  // name that the hub never reads, and an answer about that name would tell a
  // stranger which accounts have a passkey.
  it('signs in with a passkey without a username, and forwards the redirect', async () => {
    renderLoginPage(`/login?redirect=${encodeURIComponent('/?from=cli')}`)

    fireEvent.click(await screen.findByRole('radio', { name: 'Passkey' }))
    expect(screen.queryByLabelText('Username')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
    expect(screen.getByText('Your browser asks you to choose a passkey. You do not need your username.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Sign In with Passkey' }))

    expect(await screen.findByTestId('app-home')).toBeInTheDocument()
    expect(mockLoginWithPasskey).toHaveBeenCalledExactlyOnceWith({
      captcha: { payload: '', honeypot: '' },
    }, { redirect: '/?from=cli' })
    expect(mockLogin).not.toHaveBeenCalled()
  })

  it('keeps the typed username and password while the passkey method is selected', async () => {
    renderLoginPage()
    fireEvent.input(await screen.findByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('radio', { name: 'Passkey' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Password' }))
    expect(screen.getByLabelText('Username')).toHaveValue('alice')
    expect(screen.getByLabelText('Password')).toHaveValue('secret')
  })

  it('requires a solved captcha before Sign In with Passkey unlocks', async () => {
    setSystemInfoMock({ captchaEnabled: true })
    setMockCaptchaPayload(null)
    renderLoginPage()
    fireEvent.click(await screen.findByRole('radio', { name: 'Passkey' }))
    expect(screen.getByRole('button', { name: 'Sign In with Passkey' })).toBeDisabled()

    setMockCaptchaPayload('ZmFrZS1wYXlsb2Fk')
    await vi.waitFor(() => {
      expect(screen.getByRole('button', { name: 'Sign In with Passkey' })).toBeEnabled()
    })
  })

  // A browser gives one answer to a dismissed prompt and to a prompt that had no
  // passkey to offer. So the page must tell the second reader what to do, and it
  // must not call it an error.
  it.each([
    { emailEnabled: true, remedy: 'If you have no other way, click “Can\'t sign in?”.' },
    { emailEnabled: false, remedy: 'If you have no other way, ask an administrator to reset your password.' },
  ])('says what to do when the browser offered no passkey (email: $emailEnabled)', async ({ emailEnabled, remedy }) => {
    setSystemInfoMock({ emailEnabled })
    mockLoginWithPasskey.mockRejectedValueOnce(new PasskeyCeremonyCancelledError(new Error('NotAllowedError')))
    renderLoginPage()
    fireEvent.click(await screen.findByRole('radio', { name: 'Passkey' }))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Sign In with Passkey' }))

    expect(await screen.findByRole('status')).toHaveTextContent(
      `You did not choose a passkey. If your browser did not offer yours, sign in another way, and add a passkey in Preferences → Account. ${remedy}`,
    )

    // The text belongs to the attempt that ended, and to the passkey method.
    fireEvent.click(screen.getByRole('radio', { name: 'Password' }))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('radio', { name: 'Passkey' }))
    mockLoginWithPasskey.mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: 'Sign In with Passkey' }))
    await vi.waitFor(() => expect(screen.queryByRole('status')).not.toBeInTheDocument())
  })

  // The auth context shows the answer of the hub. This text is only for a prompt
  // that ended without a passkey.
  it('does not say that no passkey was chosen when the hub refused one', async () => {
    mockLoginWithPasskey.mockRejectedValueOnce(new ConnectError('the Hub did not accept this passkey', Code.Unauthenticated))
    renderLoginPage()
    fireEvent.click(await screen.findByRole('radio', { name: 'Passkey' }))
    fireEvent.click(screen.getByRole('button', { name: 'Sign In with Passkey' }))
    await vi.waitFor(() => expect(mockLoginWithPasskey).toHaveBeenCalledOnce())
    expect(await screen.findByRole('button', { name: 'Sign In with Passkey' })).toBeEnabled()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  // A newer auth operation replaced this one, so the route belongs to it. The
  // page navigates nowhere, and the form comes back for the user.
  it('navigates nowhere for a superseded login', async () => {
    mockLogin.mockResolvedValue({ outcome: 'superseded', verificationRequired: true })
    renderLoginPage()

    fireEvent.input(await screen.findByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))

    expect(await screen.findByRole('button', { name: 'Sign In' })).toBeEnabled()
    expect(mockLogin).toHaveBeenCalledOnce()
    expect(screen.queryByTestId('app-home')).not.toBeInTheDocument()
    expect(screen.queryByTestId('verify-email-page')).not.toBeInTheDocument()
  })

  it('shows the password and passkey method chooser when a ceremony can run', async () => {
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    expect(screen.getByRole('radiogroup', { name: 'Sign-in method' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Password' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Passkey' })).toBeInTheDocument()
  })

  // The other branch of the same condition, which nothing exercised. An option that
  // can only fail is worse than no option: it costs a click, a browser prompt,
  // and a raw error.
  //
  // The HUB's refusal is a property of the deployment, identical for every
  // visitor, so the option goes.
  it('drops the passkey option when the hub does not serve this origin', async () => {
    setSystemInfoMock({ passkeyBlocker: 'origin-not-allowed' })
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    expect(screen.queryByRole('radio', { name: 'Passkey' })).not.toBeInTheDocument()
    // The password option survives, which is the point: the form still signs
    // somebody in rather than losing its chooser with the option.
    expect(screen.getByRole('radio', { name: 'Password' })).toBeInTheDocument()
    expect(screen.getByLabelText('Password')).toBeInTheDocument()
  })

  // The BROWSER's refusal is a property of where the reader is, and
  // they can move. So the option STAYS and carries the reason: hiding it
  // leaves somebody whose only credential is a passkey at a dead end with
  // nothing to read.
  it.each([
    ['the page is not secure', 'insecure-context' as const, /secure page/i],
    ['the browser has no WebAuthn', 'no-webauthn' as const, /does not support passkeys/i],
  ])('keeps the passkey option and says why when %s', async (_case, blocker, expected) => {
    setSystemInfoMock({ passkeyBlocker: blocker })
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })

    // The lookup itself is half the assertion: the pill keeps its own name.
    const passkey = screen.getByRole('radio', { name: 'Passkey' })
    expect(passkey).toHaveAttribute('aria-disabled', 'true')
    expect(passkey).not.toBeDisabled()
    expect(passkey).not.toHaveAttribute('title')
    expect(reasonOf(passkey)).toMatch(expected)
    expect(screen.getByLabelText('Password')).toBeInTheDocument()
  })

  it('shows the recovery link on both sign-in methods when email is enabled', async () => {
    // Recovery verifies the account's email, not the method the user lost,
    // so the entry point must survive the passkey tab. Hidden only when the
    // hub cannot send mail.
    setSystemInfoMock({ emailEnabled: true })
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByText('Can\'t sign in?')).toBeInTheDocument()
    })
    fireEvent.click(screen.getByRole('radio', { name: 'Passkey' }))
    expect(screen.getByText('Can\'t sign in?')).toBeInTheDocument()
  })

  it('switches captcha action when the passkey method is selected', async () => {
    setSystemInfoMock({ captchaEnabled: true, captchaProvider: CaptchaProvider.TURNSTILE, captchaSiteKey: '1x00000000000000000000AA' })
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByTestId('captcha-field')).toHaveAttribute('data-action', 'login')
    })
    fireEvent.click(screen.getByRole('radio', { name: 'Passkey' }))
    await vi.waitFor(() => {
      expect(screen.getByTestId('captcha-field')).toHaveAttribute('data-action', 'passkey_login')
    })
  })

  it('keeps Sign in disabled while a login is in flight', async () => {
    let resolveLogin!: (value: { outcome: string, verificationRequired: boolean }) => void
    mockLogin.mockReturnValue(new Promise((resolve) => {
      resolveLogin = resolve
    }))
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))
    expect(await screen.findByRole('button', { name: 'Signing in…' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Signing in…' }))
    expect(mockLogin).toHaveBeenCalledOnce()
    mockUser.mockReturnValue({ id: '1', username: 'alice' })
    resolveLogin({ outcome: 'adopted', verificationRequired: false })
    expect(await screen.findByTestId('app-home')).toBeInTheDocument()
  })

  it('re-enables Sign in after a failed attempt and refreshes captcha info on PermissionDenied', async () => {
    mockLogin.mockRejectedValue(new ConnectError('denied', Code.PermissionDenied))
    renderLoginPage()
    await vi.waitFor(() => {
      expect(screen.getByLabelText('Username')).toBeInTheDocument()
    })
    fireEvent.input(screen.getByLabelText('Username'), {
      target: { value: 'alice' },
    })
    fireEvent.input(screen.getByLabelText('Password'), {
      target: { value: 'secret' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign In' }))
    await vi.waitFor(() => {
      expect(mockLogin).toHaveBeenCalledOnce()
    })
    expect(await screen.findByRole('button', { name: 'Sign In' })).toBeEnabled()
    expect(mockLoadSystemInfo).toHaveBeenCalledWith(true)
  })
})
