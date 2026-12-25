import { createMemoryHistory, MemoryRouter, Route } from '@solidjs/router'
import { render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AuthGuard } from '~/components/common/AuthGuard'
import { SoloAccess } from '~/generated/proto/leapmux/v1/system_pb'
import { pageTitle, resetPageTitleForTests } from '~/lib/pageTitle'
import { settle } from '~/test-support/async'

// Mock the auth context module
const mockUser = vi.fn()
const mockLoading = vi.fn()
const mockIsAuthenticated = vi.fn()
const mockBootstrapError = vi.fn<() => string | null>(() => null)
const mockRetryBootstrap = vi.fn(async () => {})

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    user: mockUser,
    loading: mockLoading,
    isAuthenticated: mockIsAuthenticated,
    error: () => null,
    bootstrapError: mockBootstrapError,
    retryBootstrap: mockRetryBootstrap,
    login: async () => {},
    logout: async () => {},
    setAuth: () => {},
  }),
}))

const mockIsSoloMode = vi.fn<() => boolean>(() => false)
const mockSoloAccess = vi.fn<() => SoloAccess>(() => SoloAccess.UNSPECIFIED)
// Signals rather than plain mocks, so a test can move the snapshot and watch
// the guard follow, as it follows the production module's snapshot signal.
const [systemInfoLoaded, setSystemInfoLoaded] = createSignal(true)
const [loadFailure, setLoadFailure] = createSignal<string | null>(null)

vi.mock('~/lib/systemInfo', () => ({
  isSoloMode: () => mockIsSoloMode(),
  isAutoAuthenticated: () => mockSoloAccess() === SoloAccess.CREDENTIAL_FREE,
  isPasswordSetupGate: () => mockSoloAccess() === SoloAccess.PASSWORD_SETUP,
  isSystemInfoLoaded: () => systemInfoLoaded(),
  systemInfoLoadFailure: () => loadFailure(),
  isCaptchaEnabled: () => false,
}))

// Remote-Hub mode: the ceremonies HubPage requires to run in the system browser.
const ceremoniesInBrowser = vi.hoisted(() => vi.fn<() => boolean>(() => false))
vi.mock('~/lib/hubSite', () => ({
  ceremoniesRunInBrowser: () => ceremoniesInBrowser(),
  openHubPage: vi.fn(),
  hubPageUrl: vi.fn(),
  hubOrigin: vi.fn(),
}))

/**
 * Renders AuthGuard inside a REAL router so the redirects it performs are
 * observable, and records every navigation it causes.
 *
 * `/login` is an unguarded stub, mirroring the real route tree where only the
 * `(app)` layout sits behind the guard — so a redirect chain that bounces
 * through `/login` appears as an extra `navigations` entry rather than staying
 * invisible behind a single final URL.
 */
function renderGuard(options: { path?: string } = {}) {
  const history = createMemoryHistory()
  const path = options.path ?? '/'
  if (path !== '/')
    history.set({ value: path, replace: true, scroll: false })

  // Listen only after the initial entry is in place, so `navigations` holds
  // exactly the redirects the guard itself performed.
  const navigations: string[] = []
  history.listen(value => navigations.push(value))

  const Guarded = () => (
    <AuthGuard>
      <div>Protected Content</div>
    </AuthGuard>
  )

  const result = render(() => (
    <MemoryRouter history={history}>
      <Route path="/" component={Guarded} />
      <Route path="/login" component={() => <div data-testid="login-stub" />} />
    </MemoryRouter>
  ))

  return { ...result, navigations }
}

describe('AuthGuard', () => {
  beforeEach(() => {
    mockIsSoloMode.mockReturnValue(false)
    mockSoloAccess.mockReturnValue(SoloAccess.UNSPECIFIED)
    mockBootstrapError.mockReturnValue(null)
    mockRetryBootstrap.mockClear()
    ceremoniesInBrowser.mockReturnValue(false)
    setSystemInfoLoaded(true)
    setLoadFailure(null)
    resetPageTitleForTests()
  })

  it('renders children for an authenticated user', () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: false })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)

    const { navigations } = renderGuard()

    expect(screen.getByText('Protected Content')).toBeInTheDocument()
    expect(navigations).toEqual([])
  })

  it('replaces the app with the password-setup gate for a restricted TCP visitor', () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(false)
    mockSoloAccess.mockReturnValue(SoloAccess.PASSWORD_SETUP)

    const { navigations } = renderGuard()

    expect(screen.getByTestId('password-setup-gate')).toBeInTheDocument()
    expect(screen.queryByText('Protected Content')).not.toBeInTheDocument()
    expect(pageTitle()).toBe('Set Password – LeapMux Web')
    expect(document.title).toBe('Set Password – LeapMux Web')
    // A blocking screen, not a redirect: there is nowhere to send them.
    expect(navigations).toEqual([])
  })

  // A remote-Hub-mode visitor on a hub whose account holds no password sets
  // that password in the BROWSER: a session created inside the app would not
  // be one the handoff issued. The continue view renders, and the password
  // form never mounts.
  it('renders the continue-in-browser view for a remote hub without a password', async () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(false)
    mockSoloAccess.mockReturnValue(SoloAccess.PASSWORD_SETUP)
    ceremoniesInBrowser.mockReturnValue(true)

    renderGuard()

    expect(await screen.findByText('Continue in Your Browser')).toBeInTheDocument()
    expect(screen.queryByTestId('password-setup-gate')).not.toBeInTheDocument()
    expect(pageTitle()).toBe('Set Password – LeapMux Web')
    expect(document.title).toBe('Set Password – LeapMux Web')
  })

  it('leaves a signed-in TCP visitor alone after setup', () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: true })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    mockSoloAccess.mockReturnValue(SoloAccess.SIGN_IN_REQUIRED)

    renderGuard()

    expect(screen.getByText('Protected Content')).toBeInTheDocument()
    expect(screen.queryByTestId('password-setup-gate')).not.toBeInTheDocument()
  })

  // The other negative case, and the one that runs most often: the desktop app
  // reaches its hub over a local socket, so every launch is credential-free
  // with nothing exposed. A gate keyed on that flag alone would block the
  // desktop app on every start.
  it('leaves a credential-free visitor alone when nothing is exposed', () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: true })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    mockSoloAccess.mockReturnValue(SoloAccess.CREDENTIAL_FREE)

    renderGuard()

    expect(screen.getByText('Protected Content')).toBeInTheDocument()
    expect(screen.queryByTestId('password-setup-gate')).not.toBeInTheDocument()
  })

  it('shows the boot splash while auth loads', () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(true)
    mockIsAuthenticated.mockReturnValue(false)

    const { navigations } = renderGuard()

    expect(screen.getByTestId('boot-splash')).toBeInTheDocument()
    expect(screen.getByText('Loading LeapMux…')).toBeInTheDocument()
    expect(screen.queryByText('Protected Content')).not.toBeInTheDocument()
    // Nothing is decided until auth resolves.
    expect(navigations).toEqual([])
  })

  it('redirects an unauthenticated visitor to /login with the return path', async () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(false)

    const { navigations } = renderGuard()

    expect(await screen.findByTestId('login-stub')).toBeInTheDocument()
    expect(navigations).toEqual(['/login?redirect=%2F'])
  })

  // `/` is the whole guarded app, so what a redirect has to carry back is the
  // QUERY, not a deeper path: `?newWorkspace=true&workerId=…` is a real deep
  // link (AppShell shows the launcher for a new workspace), and losing it on the
  // login bounce drops the user on a plain home page instead.
  it('preserves the guarded path and query in the login redirect', async () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(false)

    const { navigations } = renderGuard({ path: '/?newWorkspace=true' })

    expect(await screen.findByTestId('login-stub')).toBeInTheDocument()
    expect(navigations).toEqual(['/login?redirect=%2F%3FnewWorkspace%3Dtrue'])
  })

  // The first-run rule is NOT here any more. `SetupGate` owns it above the
  // router outlet, so this guard never sees a hub without an account, and
  // `SetupGate.test.tsx` covers the redirect for every address rather than
  // only the two guarded ones.

  // Solo mode has no login form, so a redirect is the wrong answer here — but
  // so was the loading fallback this used to land on. `restoreSession` records
  // NO bootstrapError for an Unauthenticated reply (it is the ordinary "no
  // session yet" answer everywhere else), so solo + unauthenticated fell
  // through every branch and spun forever with nothing to click. On a
  // CREDENTIAL-FREE connection the hub authenticates the caller outright, so
  // that reply is a transport or config failure and has to be reported like
  // any other.
  it('reports rather than spins when a credential-free connection answers with no session', async () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(false)
    mockSoloAccess.mockReturnValue(SoloAccess.CREDENTIAL_FREE)

    const { navigations } = renderGuard()

    expect(await screen.findByTestId('auth-bootstrap-error')).toBeInTheDocument()
    expect(screen.queryByTestId('boot-splash')).not.toBeInTheDocument()
    expect(screen.queryByText('Protected Content')).not.toBeInTheDocument()
    // Still no redirect: there is no login form to send them to.
    expect(navigations).toEqual([])
  })

  it('offers the same retry for a credential-free connection with no session', async () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(false)
    mockSoloAccess.mockReturnValue(SoloAccess.CREDENTIAL_FREE)

    renderGuard()

    ;(await screen.findByRole('button', { name: /retry/i })).click()
    expect(mockRetryBootstrap).toHaveBeenCalledTimes(1)
  })

  // A failed bootstrap (hub unreachable / erroring) is NOT a missing session.
  // An empty catch used to discard it, so it was indistinguishable from "not
  // logged in": in solo mode -- where there is no login to fall back to -- the
  // guard showed its loading fallback forever, and if loadSystemInfo also
  // failed, isSoloMode() defaults to false and the guard sent the visitor to a
  // login form that no credentials could satisfy. Both were unrecoverable and
  // silent. The guard must report it and offer a way to recover instead.
  it('reports a failed bootstrap instead of redirecting or spinning', async () => {
    mockLoading.mockReturnValue(false)
    mockUser.mockReturnValue(null)
    mockIsAuthenticated.mockReturnValue(false)
    mockBootstrapError.mockReturnValue('connection refused')

    const { navigations } = renderGuard()

    const panel = await screen.findByTestId('auth-bootstrap-error')
    expect(panel).toBeInTheDocument()
    expect(panel).toHaveTextContent('connection refused')
    expect(screen.queryByTestId('boot-splash')).not.toBeInTheDocument()
    expect(navigations).toEqual([])
  })

  it('offers a retry that re-runs the bootstrap', async () => {
    mockLoading.mockReturnValue(false)
    mockUser.mockReturnValue(null)
    mockIsAuthenticated.mockReturnValue(false)
    mockBootstrapError.mockReturnValue('connection refused')

    renderGuard()

    ;(await screen.findByRole('button', { name: /retry/i })).click()
    expect(mockRetryBootstrap).toHaveBeenCalledTimes(1)
  })

  // Solo mode is the case with no fallback at all: without the panel above,
  // this state is a permanent spinner with nothing to click.
  it('reports a failed bootstrap in solo mode too', async () => {
    mockIsSoloMode.mockReturnValue(true)
    mockLoading.mockReturnValue(false)
    mockUser.mockReturnValue(null)
    mockIsAuthenticated.mockReturnValue(false)
    mockBootstrapError.mockReturnValue('hub unreachable')

    const { navigations } = renderGuard()

    expect(await screen.findByTestId('auth-bootstrap-error')).toBeInTheDocument()
    expect(navigations).toEqual([])
  })

  // The bootstrap records a failed system-info load only while it is the
  // current auth operation, and a sign-in clears `bootstrapError`. So a sign-in
  // that supersedes the bootstrap, or that follows a failed load, ends
  // `loading()` on a snapshot that never loaded. Every decision below the
  // bootstrap-error branch would then read fabricated defaults: on a solo hub
  // the app would offer a "Log out" that strands the user at /login.
  it('reports a failed system-info load that no bootstrap error recorded', async () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: false })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    setSystemInfoLoaded(false)
    setLoadFailure('network down')

    const { navigations } = renderGuard()

    const panel = await screen.findByTestId('auth-bootstrap-error')
    expect(panel).toHaveTextContent('Could not reach the Hub.')
    expect(panel).toHaveTextContent('network down')
    expect(screen.queryByText('Protected Content')).not.toBeInTheDocument()
    expect(navigations).toEqual([])
  })

  // The retry re-runs the bootstrap, whose first step loads the system info
  // again while the snapshot is absent.
  it('offers a retry that re-runs the bootstrap after a failed system-info load', async () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: false })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    setSystemInfoLoaded(false)
    setLoadFailure('network down')

    renderGuard()

    ;(await screen.findByRole('button', { name: /retry/i })).click()
    expect(mockRetryBootstrap).toHaveBeenCalledTimes(1)
  })

  // An empty message is still a failure. Reading it for truthiness would turn
  // it into a wait with nothing to click.
  it('reports a failed system-info load whose message is empty', async () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: false })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    setSystemInfoLoaded(false)
    setLoadFailure('')

    renderGuard()

    expect(await screen.findByTestId('auth-bootstrap-error')).toHaveTextContent('Could not reach the Hub.')
    expect(screen.queryByText('Protected Content')).not.toBeInTheDocument()
  })

  it('waits while the system-info load is still in flight', async () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: false })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    setSystemInfoLoaded(false)

    const { navigations } = renderGuard()
    await settle()

    expect(screen.getByTestId('boot-splash')).toBeInTheDocument()
    expect(screen.queryByText('Protected Content')).not.toBeInTheDocument()
    expect(screen.queryByTestId('auth-bootstrap-error')).not.toBeInTheDocument()
    expect(navigations).toEqual([])
  })

  // The redirect reads the snapshot too, so an unauthenticated visitor waits
  // as well: on a solo hub reached over local IPC, a redirect to /login would
  // send them to a form no credentials can satisfy.
  it('does not redirect an unauthenticated visitor before the system info loads', async () => {
    mockUser.mockReturnValue(null)
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(false)
    setSystemInfoLoaded(false)

    const { navigations } = renderGuard()
    // The redirect lands after the render returns, so wait for the queued
    // work before asserting that none happened.
    await settle()

    expect(screen.getByTestId('boot-splash')).toBeInTheDocument()
    expect(navigations).toEqual([])
  })

  it('renders the children once the in-flight system-info load succeeds', async () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: false })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    setSystemInfoLoaded(false)

    renderGuard()
    expect(screen.queryByText('Protected Content')).not.toBeInTheDocument()

    setSystemInfoLoaded(true)

    expect(await screen.findByText('Protected Content')).toBeInTheDocument()
  })

  // A forced refresh can fail after a load succeeded. The snapshot it keeps is
  // a real answer from the hub, so the guard keeps deciding from it.
  it('ignores a failed refresh while an earlier snapshot is loaded', () => {
    mockUser.mockReturnValue({ id: '1', isAdmin: false })
    mockLoading.mockReturnValue(false)
    mockIsAuthenticated.mockReturnValue(true)
    setLoadFailure('network down')

    renderGuard()

    expect(screen.getByText('Protected Content')).toBeInTheDocument()
    expect(screen.queryByTestId('auth-bootstrap-error')).not.toBeInTheDocument()
  })
})
