import type { AuthState, WorkerTrustScope } from './AuthContext'
/// <reference types="vitest/globals" />
import type { EmailVerificationStatus, SessionReport, User } from '~/generated/proto/leapmux/v1/auth_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import { create, toBinary } from '@bufbuild/protobuf'
import { timestampDate, timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { createMemoryHistory, MemoryRouter, Route } from '@solidjs/router'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { clearMocks, mockIPC } from '@tauri-apps/api/mocks'
import { IDBFactory } from 'fake-indexeddb'
import { createComputed, createEffect, createRoot, createSignal, Show, untrack } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { isRetiredDesktopSessionBinding, resetDesktopSessionBindingsForTests } from '~/api/desktopSessionBinding'
import { elevationDeadlineInterceptor, sessionErrorInterceptor } from '~/api/transport'
import { useLayoutRuntime } from '~/components/shell/useLayoutRuntime'
import { UserMenuItems } from '~/components/shell/UserMenuItems'
import { useUserEvents } from '~/components/shell/useUserEvents'
import { WS_PARAM_LAYOUT_SYNC } from '~/generated/contracts/wire'
import { AccountStateDomain, LayoutSyncSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { BOOT_SPLASH_PHASE_ATTRIBUTE } from '~/lib/bootSplashTheme'
import { loadBrowserPrefs } from '~/lib/browserPreferences'
import { accountStorageKey, flushStorageWrites, hasStorageAccount, hydrateStorageAccount, KEY_BROWSER_PREFS, localStorageSet, onStorageAccountChange, resetBrowserStorageForTests, resetStorageAccountForTests, setStorageAccount, setStorageAccountForTests, storageAccountFor, storageAccountId, storedKeyFor } from '~/lib/browserStorage'
import { createActiveClientStore } from '~/lib/presence/activeClient'
import { clearAccountStateBusForTest, emitAccountStateChanged } from '~/lib/sync/accountStateBus'
import { PasskeyCeremonyCancelledError } from '~/lib/webauthn'
import { currentWorkerTrustScope, setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { deferred, settle, untilTrue } from '~/test-support/async'
import { TEST_USER_ID } from '~/test-support/testAccount'

import { AuthProvider, useAuth } from './AuthContext'

const mockGetCurrentUser = vi.fn()
const mockLogin = vi.fn()
const mockBeginPasskeyLogin = vi.fn()
const mockFinishPasskeyLogin = vi.fn()
const mockPasskeyPrompt = vi.fn()
vi.mock('@simplewebauthn/browser', () => ({
  startAuthentication: (...args: unknown[]) => mockPasskeyPrompt(...args),
  startRegistration: vi.fn(),
}))
const mockPasswordSetupGate = vi.fn<() => boolean>(() => false)
const nativeAuth = vi.hoisted(() => ({
  active: false,
  adopt: vi.fn(),
  end: vi.fn(),
  warning: vi.fn(),
}))
const toasts = vi.hoisted(() => ({
  info: vi.fn(),
  stickyWarn: vi.fn(),
}))
vi.mock('~/components/common/Toast', async original => ({
  ...await original<typeof import('~/components/common/Toast')>(),
  showInfoToast: toasts.info,
  showStickyWarnToast: toasts.stickyWarn,
  showWarnToast: nativeAuth.warning,
}))
vi.mock('~/lib/localStopConfirm', () => ({
  requestDesktopSwitchMode: vi.fn(),
}))
vi.mock('~/hooks/useLogOut', () => ({
  useLogOut: () => {
    const auth = useAuth()
    return {
      run: async () => await auth.logout() === 'signed-out',
      asks: () => false,
    }
  },
}))
const mockLogout = vi.fn<(...args: unknown[]) => Promise<unknown>>().mockResolvedValue({})
vi.mock('~/api/clients', () => ({
  authClient: {
    getCurrentUser: (...args: unknown[]) => mockGetCurrentUser(...args),
    login: (...args: unknown[]) => mockLogin(...args),
    beginPasskeyLogin: (...args: unknown[]) => mockBeginPasskeyLogin(...args),
    finishPasskeyLogin: (...args: unknown[]) => mockFinishPasskeyLogin(...args),
    logout: (...args: unknown[]) => mockLogout(...args),
  },
  systemClient: {
    getSystemInfo: vi.fn().mockResolvedValue({ signupEnabled: false }),
  },
  layoutClient: {},
  layoutUnloadClient: {},
  userClient: {},
}))

// The step-up ceremonies the context now owns. The mirror has NO public
// setter, so this is the seam a surface reaches instead.
const mockElevateWithPassword = vi.fn<(p: string) => Promise<unknown>>()
const mockElevateWithPasskey = vi.fn<() => Promise<unknown>>()
const mockDropElevation = vi.fn<() => Promise<void>>()
vi.mock('~/lib/elevation', async () => {
  const actual = await vi.importActual<typeof import('~/lib/elevation')>('~/lib/elevation')
  return {
    ...actual,
    elevateWithPassword: (...a: [string]) => mockElevateWithPassword(...a),
    elevateWithPasskey: () => mockElevateWithPasskey(),
    dropElevation: () => mockDropElevation(),
  }
})

// The hub's API timeouts, which a session loads once it has an account. The
// rest of the transport stays real, so the slide-report interceptor below still
// reaches the adoption opener that the context registers.
const mockLoadTimeouts = vi.fn<() => Promise<void>>(() => Promise.resolve())
vi.mock('~/api/transport', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/transport')>()
  return {
    ...actual,
    loadTimeouts: () => mockLoadTimeouts(),
  }
})

const mockCloseAll = vi.fn()
vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    closeAll: () => mockCloseAll(),
  },
}))

const mockSetWorkerTrustScope = vi.fn<(read: () => WorkerTrustScope) => () => void>(() => () => {})
const mockResetTunnels = vi.fn<(outgoing: WorkerTrustScope) => Promise<void>>().mockResolvedValue(undefined)
const mockResetLocalWorker = vi.fn<(outgoing: WorkerTrustScope) => Promise<void>>().mockResolvedValue(undefined)
const mockRetryDesktopReset = vi.fn<() => Promise<void>>().mockResolvedValue(undefined)
const mockDesktopResetStatus = vi.hoisted(() => ({
  failure: null as unknown,
  listener: undefined as undefined | ((failure: unknown) => void),
}))
// The connected Hub's identity, which `hubOrigin` derives the storage account
// from. Null is the browser (and solo) case; a remote-Hub-mode test replaces it.
const mockDesktopHub = vi.hoisted(() => vi.fn<() => { kind: 'solo' } | { kind: 'remote', url: string } | null>(() => null))
vi.mock('~/api/platformBridge', () => ({
  // `~/api/transport` imports `desktopFetch` and `isTauriApp` from the same
  // module at load time, so the factory must provide them alongside the bridge
  // under test.
  desktopFetch: vi.fn(),
  desktopHub: () => mockDesktopHub(),
  getCapabilities: () => ({
    mode: 'web',
    tunnels: false,
    localWorker: false,
    appControl: false,
    windowControl: false,
    systemPermissions: false,
    localSolo: false,
  }),
  DESKTOP_SESSION_HEADER: 'x-leapmux-desktop-session-binding',
  isTauriApp: () => nativeAuth.active,
  platformBridge: {
    adoptSetupSession: nativeAuth.adopt,
    endDesktopSession: nativeAuth.end,
    setWorkerTrustScope: (read: () => WorkerTrustScope) => mockSetWorkerTrustScope(read),
    onDesktopResetStatusChange: (listener: (failure: unknown) => void) => {
      mockDesktopResetStatus.listener = listener
      listener(mockDesktopResetStatus.failure)
      return () => {
        if (mockDesktopResetStatus.listener === listener)
          mockDesktopResetStatus.listener = undefined
      }
    },
    resetTunnels: async (outgoing: WorkerTrustScope) => {
      try {
        await mockResetTunnels(outgoing)
        mockDesktopResetStatus.failure = null
        mockDesktopResetStatus.listener?.(null)
      }
      catch (err) {
        mockDesktopResetStatus.failure = err
        mockDesktopResetStatus.listener?.(err)
        throw err
      }
    },
    resetLocalWorker: async (outgoing: WorkerTrustScope) => {
      try {
        await mockResetLocalWorker(outgoing)
      }
      catch (err) {
        mockDesktopResetStatus.failure = err
        mockDesktopResetStatus.listener?.(err)
        throw err
      }
    },
    retryDesktopReset: async () => {
      try {
        await mockRetryDesktopReset()
        mockDesktopResetStatus.failure = null
        mockDesktopResetStatus.listener?.(null)
      }
      catch (err) {
        mockDesktopResetStatus.failure = err
        mockDesktopResetStatus.listener?.(err)
        throw err
      }
    },
  },
}))

const mockLoadSystemInfo = vi.fn<() => Promise<void>>(() => Promise.resolve())
const mockSetArtifactOwner = vi.fn<(account: StorageAccount | null) => Promise<boolean>>().mockResolvedValue(true)
vi.mock('~/lib/renderArtifactStore', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/renderArtifactStore')>(),
  setArtifactOwner: (account: StorageAccount | null) => mockSetArtifactOwner(account),
}))
vi.mock('~/lib/systemInfo', () => ({
  isDesktopApp: () => nativeAuth.active,
  isSoloMode: () => false,
  // A multi-user hub: every caller signs in, and none of the solo facts hold.
  isAutoAuthenticated: () => false,
  isPasswordSetupGate: () => mockPasswordSetupGate(),
  soloPasswordSet: () => false,
  loadSystemInfo: () => mockLoadSystemInfo(),
  isSystemInfoLoaded: () => true,
  isCaptchaEnabled: () => false,
  getAltchaAlgorithm: () => '',
  getCaptchaProvider: () => 1, // CaptchaProvider.ALTCHA
  getCaptchaSiteKey: () => '',
}))

/**
 * While set, holds each `prepareStorageAccount` open after its real work, so a
 * test can land a write inside the window in which `setUser` loads an
 * account's rows. Unset, the hydration passes straight through.
 */
let checkpointRead: (() => Promise<unknown>) | undefined
let beforeHydration: Promise<void> | undefined
let hydrationHold: { entered: () => void, release: Promise<void> } | null = null
const mockDeleteAccountData = vi.fn<(account: StorageAccount) => Promise<boolean>>()
/** Reports a deletion as `browserStorage` does when another tab made it. */
let reportDeletionElsewhere: (account: StorageAccount) => void = () => {}
vi.mock('~/lib/browserStorage', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/browserStorage')>()
  return {
    ...actual,
    readPreparedLayoutCheckpoint: (account: StorageAccount) => checkpointRead
      ? checkpointRead()
      : actual.readPreparedLayoutCheckpoint(account),
    deleteAccountData: (account: StorageAccount) => mockDeleteAccountData(account),
    onAccountDataDeletedElsewhere: (listener: (account: StorageAccount) => void) => {
      reportDeletionElsewhere = listener
      return () => {
        reportDeletionElsewhere = () => {}
      }
    },
    prepareStorageAccount: async (userId: StorageAccount) => {
      if (beforeHydration)
        await beforeHydration
      const prepared = await actual.prepareStorageAccount(userId)
      const hold = hydrationHold
      if (hold) {
        hold.entered()
        await hold.release
      }
      return prepared
    },
  }
})

/**
 * Holds the next account hydration open, and returns the moment it is held and
 * the function that lets it finish. Only the first hydration is held.
 */
function holdNextHydration() {
  const entered = deferred<void>()
  const release = deferred<void>()
  hydrationHold = {
    entered: () => {
      hydrationHold = null
      entered.resolve()
    },
    release: release.promise,
  }
  return {
    entered: entered.promise,
    release: () => release.resolve(),
  }
}

/** A response that reports a slid elevation deadline, as the hub sends one. */
function reportingSlide(until: Date) {
  const header = new Headers()
  header.set('leapmux-elevation-expires-at', until.toISOString())
  return { header } as never
}

/** A sign-in's SessionReport, for the adoption paths that take one. */
function reportFor(user: Record<string, unknown> | undefined, extra: Record<string, unknown> = {}): SessionReport {
  return {
    ...(user
      ? { user }
      : {}),
    ...extra,
  } as unknown as SessionReport
}

/** The message of the failed recovery read, or null when the read did not fail. */
function recoveryFailure(auth: () => AuthState): string | null {
  const read = auth().signInRecovery()?.read
  return read?.kind === 'failed'
    ? read.message
    : null
}

function TestConsumer() {
  const auth = useAuth()
  return (
    <div>
      <span data-testid="authenticated">
        {auth.isAuthenticated()
          ? 'yes'
          : 'no'}
      </span>
      <span data-testid="username">{auth.user()?.username ?? 'none'}</span>
      <span data-testid="bootstrap-error">{auth.bootstrapError() ?? 'none'}</span>
    </div>
  )
}

function renderWithAuth() {
  return render(() => (
    <AuthProvider>
      <TestConsumer />
    </AuthProvider>
  ))
}

// Capture the live auth context so tests can drive login()/logout() directly.
function renderWithAuthCapture(): { auth: () => AuthState } {
  let captured: AuthState | undefined
  function Capture() {
    captured = useAuth()
    return null
  }
  render(() => (
    <AuthProvider>
      <Capture />
      <TestConsumer />
    </AuthProvider>
  ))
  return {
    auth: () => captured!,
  }
}

describe('AuthContext', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockResetTunnels.mockReset().mockResolvedValue(undefined)
    mockResetLocalWorker.mockReset().mockResolvedValue(undefined)
    mockRetryDesktopReset.mockReset().mockResolvedValue(undefined)
    mockDesktopResetStatus.failure = null
    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockPasswordSetupGate.mockReturnValue(false)
  })

  // Bootstrap writes the boot splash's phase onto <html>; later tests in this
  // file would otherwise read a phase a previous test left behind.
  afterEach(() => {
    document.documentElement.removeAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)
  })

  it('restores session from cookie on mount when getCurrentUser succeeds', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'testuser', isAdmin: false },
      },
    })

    renderWithAuth()

    await vi.waitFor(() => {
      expect(screen.getByTestId('authenticated')).toHaveTextContent('yes')
    })
    expect(screen.getByTestId('username')).toHaveTextContent('testuser')
  })

  // The boot splash's checklist advances on these phases; both RPCs are held
  // open with deferreds so each phase is observed, not raced past.
  it('advances the boot splash phase through bootstrap and lands on workspaces when authenticated', async () => {
    const systemInfo = deferred<void>()
    const session = deferred<{ sessionReport: { user: { id: string, username: string, isAdmin: boolean } } }>()
    mockLoadSystemInfo.mockReturnValue(systemInfo.promise)
    mockGetCurrentUser.mockReturnValue(session.promise)

    renderWithAuth()

    await vi.waitFor(() => {
      expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('system-info')
    })

    systemInfo.resolve()
    await vi.waitFor(() => {
      expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('session')
    })

    session.resolve({
      sessionReport: {
        user: { id: 'u1', username: 'testuser', isAdmin: false },
      },
    })
    await vi.waitFor(() => {
      expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('workspaces')
    })
  })

  it('lands on ready when bootstrap finishes signed out', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: { user: undefined },
    })
    renderWithAuth()
    await vi.waitFor(() => {
      expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('ready')
    })
  })

  it('lands on ready without revealing the shell during TCP password setup', async () => {
    mockPasswordSetupGate.mockReturnValue(true)
    mockGetCurrentUser.mockRejectedValue(new ConnectError('unauthenticated', Code.Unauthenticated))
    renderWithAuth()

    await vi.waitFor(() => {
      expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('ready')
    })
    expect(screen.getByTestId('authenticated')).toHaveTextContent('no')
  })

  // A failed system-info load aborts bootstrap; the checklist stays on the
  // step that failed instead of claiming the session restore ran.
  it('leaves the boot splash phase on the step that failed', async () => {
    mockLoadSystemInfo.mockRejectedValue(new ConnectError('hub unreachable', Code.Unavailable))

    renderWithAuth()

    await vi.waitFor(() => {
      expect(screen.getByTestId('bootstrap-error')).not.toHaveTextContent('none')
    })
    expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('system-info')
  })

  // The two ways bootstrap can fail must stay distinguishable. An expired or
  // absent cookie is the ordinary answer and stays silent; anything else means
  // the hub is unreachable, which no login fixes.
  //
  // This case previously rejected with a bare `new Error('unauthenticated')`,
  // which is NOT a ConnectError -- so it exercised the transport-failure path
  // while claiming to cover the expired-cookie one. Both leave `authenticated`
  // at 'no', so the assertion could not tell them apart.
  it('stays silently unauthenticated when the session cookie is expired or absent', async () => {
    mockGetCurrentUser.mockRejectedValue(
      new ConnectError('unauthenticated', Code.Unauthenticated),
    )

    renderWithAuth()

    await vi.waitFor(() => {
      expect(screen.getByTestId('authenticated')).toHaveTextContent('no')
    })
    expect(screen.getByTestId('username')).toHaveTextContent('none')
    expect(screen.getByTestId('bootstrap-error')).toHaveTextContent('none')
    // The session ended while no page was open, so this answer is the only sign
    // that the render cache must lose the text of its account.
    await vi.waitFor(() => expect(mockSetArtifactOwner.mock.calls).toEqual([
      [null],
    ]))
  })

  it('records a bootstrap error when the hub is unreachable', async () => {
    // Not an Unauthenticated code: the session may well be valid and the client
    // simply could not ask. Silently treating this as "logged out" is what left solo
    // mode on a loading spinner forever, with nothing to click.
    mockGetCurrentUser.mockRejectedValue(
      new ConnectError('connection refused', Code.Unavailable),
    )

    renderWithAuth()

    await vi.waitFor(() => {
      expect(screen.getByTestId('bootstrap-error')).not.toHaveTextContent('none')
    })
    expect(screen.getByTestId('bootstrap-error')).toHaveTextContent('connection refused')
    expect(screen.getByTestId('authenticated')).toHaveTextContent('no')
    // No answer about the identity, so the text stays for the retry.
    expect(mockSetArtifactOwner).not.toHaveBeenCalled()
  })

  // System info is a hard prerequisite, not an optional best-effort step: its
  // module getters are fabricated defaults until it succeeds. Discarding the
  // failure leaves `isSoloMode()` at `false` while the session restore SUCCEEDS
  // on a solo hub reached over local IPC (which needs no credential), so the app
  // renders as multi-user and offers a "Log out" that strands the user at a
  // login form no credentials can satisfy. Bootstrap must stop and report
  // instead.
  it('records a bootstrap error when the system info load fails', async () => {
    mockLoadSystemInfo.mockRejectedValue(new Error('not connected'))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'solo', isAdmin: false },
      },
    })

    renderWithAuth()

    await vi.waitFor(() => {
      expect(screen.getByTestId('bootstrap-error')).toHaveTextContent('not connected')
    })
    expect(screen.getByTestId('authenticated')).toHaveTextContent('no')
    expect(mockGetCurrentUser).not.toHaveBeenCalled()
  })

  it('recovers from a system-info failure when retryBootstrap runs', async () => {
    mockLoadSystemInfo.mockRejectedValue(new Error('not connected'))
    const { auth } = renderWithAuthCapture()

    await vi.waitFor(() => {
      expect(screen.getByTestId('bootstrap-error')).toHaveTextContent('not connected')
    })

    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'recovered', isAdmin: false },
      },
    })
    await auth().retryBootstrap()

    await vi.waitFor(() => {
      expect(screen.getByTestId('authenticated')).toHaveTextContent('yes')
    })
    expect(screen.getByTestId('username')).toHaveTextContent('recovered')
    expect(screen.getByTestId('bootstrap-error')).toHaveTextContent('none')
  })

  it('re-attempts and clears the error on recovery when retryBootstrap runs', async () => {
    mockGetCurrentUser.mockRejectedValue(
      new ConnectError('connection refused', Code.Unavailable),
    )
    const { auth } = renderWithAuthCapture()

    await vi.waitFor(() => {
      expect(screen.getByTestId('bootstrap-error')).toHaveTextContent('connection refused')
    })

    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'recovered', isAdmin: false },
      },
    })
    await auth().retryBootstrap()

    await vi.waitFor(() => {
      expect(screen.getByTestId('authenticated')).toHaveTextContent('yes')
    })
    expect(screen.getByTestId('username')).toHaveTextContent('recovered')
    expect(screen.getByTestId('bootstrap-error')).toHaveTextContent('none')
  })

  it('works after oauth callback redirect (page loads with cookie)', async () => {
    // Simulate: user just returned from OAuth callback with a valid session cookie.
    // AuthContext.onMount calls getCurrentUser, which succeeds because the cookie is set.
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: {
          id: 'u2',
          username: 'oauth-user',
          isAdmin: false,
          oauthProviders: ['Google'],
        },
      },
    })

    renderWithAuth()

    await vi.waitFor(() => {
      expect(screen.getByTestId('authenticated')).toHaveTextContent('yes')
    })
    expect(screen.getByTestId('username')).toHaveTextContent('oauth-user')
  })

  it('drops pooled channels and resets sidecar tunnels when logging in over a different user', async () => {
    // A still-authenticated user (a bookmarked /login, a stale tab) submits
    // another account's credentials. That is an identity transition just like
    // logout, so the previous user's pooled E2EE channels must be released
    // eagerly rather than left to the lazy per-request identity check -- and the
    // desktop sidecar's tunnels (which carry no identity of their own) must be
    // reset so they cannot keep relaying under the old user.
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
    mockCloseAll.mockClear()
    mockResetTunnels.mockClear()
    mockResetTunnels.mockResolvedValue(undefined)

    mockLogin.mockResolvedValue({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })
    await auth().login('bob', 'pw')

    expect(mockCloseAll).toHaveBeenCalledOnce()
    expect(mockResetTunnels).toHaveBeenCalledOnce()
    expect(screen.getByTestId('username')).toHaveTextContent('bob')
  })

  it('retires pooled channels and native tunnels on a new sign-in as the same user', async () => {
    const account = { id: 'u1', username: 'alice', isAdmin: false }
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: { user: account },
    })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    const outgoing = auth().workerTrustScope()
    mockCloseAll.mockClear()
    mockResetTunnels.mockClear()

    mockLogin.mockResolvedValue({
      sessionReport: { user: account },
    })
    await auth().login('alice', 'pw')

    expect(mockCloseAll).toHaveBeenCalledOnce()
    expect(mockResetTunnels).toHaveBeenCalledExactlyOnceWith(outgoing)
    expect(outgoing.signal.aborted).toBe(true)
    expect(auth().workerTrustScope().generation).toBeGreaterThan(outgoing.generation)
  })

  it('drops pooled channels and resets sidecar tunnels on logout', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
    mockCloseAll.mockClear()
    mockResetTunnels.mockClear()
    mockResetTunnels.mockResolvedValue(undefined)

    await auth().logout()

    expect(mockCloseAll).toHaveBeenCalledOnce()
    expect(mockResetTunnels).toHaveBeenCalledOnce()
    expect(screen.getByTestId('authenticated')).toHaveTextContent('no')
    // Finished shell checklist must not linger into the next bootstrap splash.
    expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('initializing')
  })

  it('enters the shell checklist on login before AppShell mounts', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: { user: undefined },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => {
      expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('ready')
    })

    mockLogin.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    await auth().login('alice', 'pw')

    expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('workspaces')
  })

  it('drops pooled channels when any setUser path swaps to a different identity', async () => {
    // The release is driven off the `user` signal, so the signal covers EVERY
    // identity transition by construction -- not just login/logout. setAuth is normally null->A
    // account creation, but a future impersonation seed or server-side session swap
    // that changes the id must release too; the old imperative wiring only released
    // at login/logout/auth-error and would have leaked the previous user's channels.
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
    mockCloseAll.mockClear()
    mockResetTunnels.mockClear()
    mockResetTunnels.mockResolvedValue(undefined)

    void auth().setAuth(reportFor({ id: 'u2', username: 'bob', isAdmin: false }))

    await vi.waitFor(() => expect(mockCloseAll).toHaveBeenCalledOnce())
    expect(mockResetTunnels).toHaveBeenCalledOnce()
    expect(screen.getByTestId('username')).toHaveTextContent('bob')
    // The render cache holds the text of one account, and it moves to the new one.
    expect(mockSetArtifactOwner).toHaveBeenLastCalledWith(storageAccountFor(window.location.origin, 'u2'))
  })

  // The elevation belongs to the identity that proved a factor, so an
  // identity SWAP must drop it -- the same rule logout already follows.
  // When it survives, /elevate reads a live deadline that belongs to nobody in
  // this document, redirects without prompting, and the hub's consent gate
  // then answers with a page that has no way forward while the CLI waits.
  it('drops the elevation when a setUser path swaps to a different identity', async () => {
    const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
        elevationExpiresAt: deadline,
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
    expect(auth().elevationExpiresAt()).toBe(deadline)

    void auth().setAuth(reportFor({ id: 'u2', username: 'bob', isAdmin: false }))

    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('bob'))
    expect(auth().elevationExpiresAt()).toBeUndefined()
  })

  // The one reply that GRANTS an elevation in the same transaction that creates
  // the session: SetInitialSoloPassword. Its report carries the deadline, which
  // keeps the client state derived from the answer that created it, rather than
  // from a following refresh whose failure is swallowed -- which would prompt
  // the operator for the password they chose a moment earlier.
  it('keeps an elevation the same reply granted', async () => {
    const inherited = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
    const granted = timestampFromDate(new Date(Date.now() + 30 * 60 * 1000))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
        elevationExpiresAt: inherited,
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

    void auth().setAuth(reportFor({ id: 'solo', username: 'solo', isAdmin: true }, { elevationExpiresAt: granted }))

    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('solo'))
    expect(auth().elevationExpiresAt()).toBe(granted)
  })

  // One adoption site, so a refresh cannot leave one signal stale while
  // another moves. The verification cooldown was the one that drifted:
  // refreshUser dropped it, and /verify-email then counted from zero against
  // a hub that just minted a code and would refuse the next resend.
  it('adopts every signal on a refresh, not only the user', async () => {
    const resend = timestampFromDate(new Date(Date.now() + 60 * 1000))
    const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
        elevationExpiresAt: deadline,
        emailVerification: { nextResendAvailableAt: resend },
      },
    })
    await auth().refreshUser()

    expect(auth().elevationExpiresAt()).toBe(deadline)
    expect(auth().verificationResendAvailableAt()).toBe(resend)
  })

  /**
   * A read of the account is not instant, and three surfaces start one without
   * awaiting it. So a response can land AFTER a newer answer already wrote the
   * same signals, and adopting it puts the older account state back.
   */
  describe('a stale GetCurrentUser response', () => {
    it('does not revert a freshly proven elevation', async () => {
      const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      // A refresh leaves, carrying no deadline, and does not land yet.
      const inFlight = deferred<{ sessionReport: { user: { id: string, username: string, isAdmin: boolean } } }>()
      mockGetCurrentUser.mockReturnValue(inFlight.promise)
      const refreshing = auth().refreshUser()

      // The user elevates while it is still out.
      mockElevateWithPassword.mockResolvedValue(deadline)
      await auth().elevateWithPassword('secret')
      expect(auth().elevationExpiresAt()).toBe(deadline)

      inFlight.resolve({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      await refreshing

      // `readCurrentUser` discards the older answer. Adopting it would make Preferences
      // report an elevated session as unelevated, and the next sensitive
      // action would prompt for a window the user already holds.
      expect(auth().elevationExpiresAt()).toBe(deadline)
    })

    it('does not revert a newer response that already landed', async () => {
      const resend = timestampFromDate(new Date(Date.now() + 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      const first = deferred<unknown>()
      mockGetCurrentUser.mockReturnValueOnce(first.promise)
      const firstRefresh = auth().refreshUser()

      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'renamed', isAdmin: false },
          emailVerification: { nextResendAvailableAt: resend },
        },
      })
      await auth().refreshUser()
      expect(auth().user()?.username).toBe('renamed')

      first.resolve({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      await firstRefresh

      expect(auth().user()?.username).toBe('renamed')
      expect(auth().verificationResendAvailableAt()).toBe(resend)
    })

    /**
     * The other write of the user, and the only one that touches that signal
     * alone. `/verify-email` adopts the account its own response carried while
     * the page's refresh is still out, so the read answers the account as it
     * stood BEFORE the verification. Adopting it puts `emailVerified: false`
     * back, and Preferences then renders "unverified / Verify" for an address
     * the hub verified a moment ago.
     */
    it('does not revert a same-identity user that landed first', async () => {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: {
            id: 'u1',
            username: 'alice',
            emailVerified: false,
            isAdmin: false,
          },
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      const inFlight = deferred<unknown>()
      mockGetCurrentUser.mockReturnValue(inFlight.promise)
      const refreshing = auth().refreshUser()

      await auth().openUserAdoption()(
        { id: 'u1', username: 'alice', emailVerified: true } as unknown as User,
      )
      expect(auth().user()?.emailVerified).toBe(true)

      inFlight.resolve({
        sessionReport: {
          user: {
            id: 'u1',
            username: 'alice',
            emailVerified: false,
            isAdmin: false,
          },
        },
      })
      await refreshing

      expect(auth().user()?.emailVerified).toBe(true)
    })

    /**
     * The resend cooldown moves without any read of the account: a
     * same-identity reply, such as the `/verify-email` one, carries the
     * deadline the hub minted. A read that left before that mint answers the
     * previous cooldown -- often none at all -- and adopting it re-enables
     * Resend at once. The button then sends a second request that the hub
     * refuses with ResourceExhausted.
     */
    it('does not revert a cooldown a same-identity reply recorded while it was out', async () => {
      const resend = timestampFromDate(new Date(Date.now() + 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      const inFlight = deferred<unknown>()
      mockGetCurrentUser.mockReturnValue(inFlight.promise)
      const refreshing = auth().refreshUser()

      await auth().openUserAdoption()(
        { id: 'u1', username: 'alice', isAdmin: false } as unknown as User,
        { nextResendAvailableAt: resend } as unknown as EmailVerificationStatus,
      )
      expect(auth().verificationResendAvailableAt()).toBe(resend)

      inFlight.resolve({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      await refreshing

      expect(auth().verificationResendAvailableAt()).toBe(resend)
    })
  })

  /**
   * The ceremonies the context owns, because the hub owns the window and this
   * signal only reflects it. Three surfaces used to write the mirror through a
   * public setter, which is what made the revert above possible.
   */
  describe('the step-up ceremonies', () => {
    it('adopts the window a password proved', async () => {
      const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      mockElevateWithPassword.mockResolvedValue(deadline)
      await auth().elevateWithPassword('secret')

      expect(mockElevateWithPassword).toHaveBeenCalledWith('secret')
      expect(auth().elevationExpiresAt()).toBe(deadline)
    })

    it('adopts the window a passkey proved', async () => {
      const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      mockElevateWithPasskey.mockResolvedValue(deadline)
      await auth().elevateWithPasskey()

      expect(auth().elevationExpiresAt()).toBe(deadline)
    })

    // The hub grants a window on EVERY success, so a response with no
    // timestamp is one this client cannot read rather than an ended window.
    // Clearing on it turned a successful elevation into a session that
    // reported itself unelevated.
    it('keeps the window when a success carries no timestamp', async () => {
      const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
          elevationExpiresAt: deadline,
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
      expect(auth().elevationExpiresAt()).toBe(deadline)

      mockElevateWithPassword.mockResolvedValue(undefined)
      await auth().elevateWithPassword('secret')

      expect(auth().elevationExpiresAt()).toBe(deadline)
    })

    // The hub's own message reaches the form: "current password is incorrect"
    // and the rate-limit refusal are both sentences the user can act on.
    it('rethrows the hub refusal, and adopts nothing', async () => {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      mockElevateWithPassword.mockRejectedValue(new Error('current password is incorrect'))
      await expect(auth().elevateWithPassword('wrong')).rejects.toThrow('current password is incorrect')
      expect(auth().elevationExpiresAt()).toBeUndefined()
    })

    // The drop is the one change that must never render as still live, so the
    // context clears the mirror locally rather than reads it again.
    it('clears the window once the hub accepts a drop', async () => {
      const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
          elevationExpiresAt: deadline,
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      mockDropElevation.mockResolvedValue(undefined)
      await auth().dropElevation()
      expect(auth().elevationExpiresAt()).toBeUndefined()
    })

    it('keeps the window when the drop fails', async () => {
      const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
          elevationExpiresAt: deadline,
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      mockDropElevation.mockRejectedValue(new Error('the hub is unreachable'))
      await expect(auth().dropElevation()).rejects.toThrow('the hub is unreachable')
      expect(auth().elevationExpiresAt()).toBe(deadline)
    })
  })

  /**
   * The deadline the hub reports on a SLIDE.
   *
   * The hub extends the window on every sensitive action and emits no event
   * for it, because a client still holding the shorter deadline fails closed.
   * It reports the new deadline on the response to the request that slid it
   * instead. These drive the real interceptor, so the two halves of that
   * adoption are tested joined rather than each against a stub.
   */
  describe('a deadline the hub reports on a slide', () => {
    const later = new Date(Date.now() + 115 * 60 * 1000)

    /** A response carrying the hub's report. */
    function reporting(until: Date) {
      const header = new Headers()
      header.set('leapmux-elevation-expires-at', until.toISOString())
      return { header } as never
    }

    /** One sliding request, from the moment it leaves to the moment it lands. */
    function slidingRequest(land: () => Promise<never>) {
      return elevationDeadlineInterceptor(land)({ stream: false } as never)
    }

    async function signedIn() {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const captured = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
      return captured
    }

    it('adopts it into the mirror', async () => {
      const { auth } = await signedIn()

      await slidingRequest(async () => reporting(later))

      expect(timestampDate(auth().elevationExpiresAt()!).toISOString()).toBe(later.toISOString())
    })

    it('leaves the mirror alone when the response reports nothing', async () => {
      const { auth } = await signedIn()

      await slidingRequest(async () => ({
        header: new Headers(),
      }) as never)

      expect(auth().elevationExpiresAt()).toBeUndefined()
    })

    /**
     * A report is NEWER than any account read that left before it, so that read
     * must not put its own older answer back. `readCurrentUser` discards a
     * response whose generation moved, and adopting through the context's own
     * setter is what moves it.
     */
    it('is not reverted by a GetCurrentUser that left earlier', async () => {
      const { auth } = await signedIn()

      const reading = deferred<{ sessionReport: { user: { id: string, username: string, isAdmin: boolean } } }>()
      mockGetCurrentUser.mockReturnValue(reading.promise)
      const refreshing = auth().refreshUser()

      await slidingRequest(async () => reporting(later))
      expect(auth().elevationExpiresAt()).toBeDefined()

      // The read answers with no window, because it left before the slide.
      reading.resolve({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      await refreshing

      expect(timestampDate(auth().elevationExpiresAt()!).toISOString()).toBe(later.toISOString())
    })

    /**
     * An End now must WIN over a report that was already in flight.
     *
     * Without this the row says "verified until 15:55" again for the rest of
     * the window, on the one control the documentation points at for a shared
     * machine, and nothing corrects it until that stale deadline passes.
     */
    it('loses to an End now that commits while it is in flight', async () => {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
          elevationExpiresAt: timestampFromDate(new Date(Date.now() + 60 * 60 * 1000)),
        },
      })
      const { auth } = renderWithAuthCapture()
      await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

      const landing = deferred<never>()
      const inFlight = slidingRequest(() => landing.promise)

      mockDropElevation.mockResolvedValue(undefined)
      await auth().dropElevation()
      expect(auth().elevationExpiresAt()).toBeUndefined()

      landing.resolve(reporting(later))
      await inFlight

      expect(auth().elevationExpiresAt()).toBeUndefined()
    })

    // A second sliding request must still be adopted. The staleness rule keys
    // on the window ENDING, not on every write: keying it on the general
    // generation counter would discard this one and leave the early value.
    it('is not discarded by another slide that landed first', async () => {
      const { auth } = await signedIn()
      const earlier = new Date(Date.now() + 100 * 60 * 1000)

      const landing = deferred<never>()
      const inFlight = slidingRequest(() => landing.promise)

      await slidingRequest(async () => reporting(earlier))

      landing.resolve(reporting(later))
      await inFlight

      expect(timestampDate(auth().elevationExpiresAt()!).toISOString()).toBe(later.toISOString())
    })
  })

  // The hub changed a field of the SAME account and touched no elevation
  // column, so the window survives. /verify-email is the caller.
  it('keeps the elevation when it adopts a same-identity user', async () => {
    const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
        elevationExpiresAt: deadline,
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

    await auth().openUserAdoption()({ id: 'u1', username: 'alice', emailVerified: true } as unknown as User)

    expect(auth().user()?.emailVerified).toBe(true)
    expect(auth().elevationExpiresAt()).toBe(deadline)
  })

  it('does not drop pooled channels on the initial session restore', async () => {
    // null -> first-user is not an identity SWAP: there is nothing pooled to release,
    // and a spurious resetTunnels must not fire on a fresh page load.
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    renderWithAuth()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))

    expect(mockCloseAll).not.toHaveBeenCalled()
    expect(mockResetTunnels).not.toHaveBeenCalled()
  })

  it('installs the reset for the outgoing scope before publishing another identity', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    const outgoing = auth().workerTrustScope()
    const reset = deferred<void>()
    mockResetTunnels.mockImplementationOnce((scope) => {
      expect(scope).toBe(outgoing)
      expect(auth().workerTrustScope()).toBe(outgoing)
      expect(auth().user()?.id).toBe('u1')
      return reset.promise
    })

    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })
    await auth().refreshUser()
    expect(mockResetTunnels).toHaveBeenCalledExactlyOnceWith(outgoing)
    expect(auth().workerTrustScope().userId).toBe('u2')
    expect(outgoing.signal.aborted).toBe(true)
    reset.resolve()
  })

  it('keeps a held tunnel create valid through same-user refresh and elevation changes', async () => {
    const { platformBridge } = await vi.importActual<typeof import('~/api/platformBridge')>('~/api/platformBridge')
    mockSetWorkerTrustScope.mockImplementationOnce(platformBridge.setWorkerTrustScope)
    const config = {
      workerId: 'worker',
      type: 'port_forward' as const,
      targetAddr: '127.0.0.1',
      targetPort: 3000,
      bindAddr: '127.0.0.1',
      bindPort: 3010,
    }
    const info = { id: 'tunnel', ...config }
    const listing = deferred<{ tunnels: [], channelEpoch: string }>()
    const lookupStarted = deferred<void>()
    const calls: string[] = []
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    try {
      mockIPC((cmd) => {
        calls.push(cmd)
        if (cmd === 'list_tunnels') {
          lookupStarted.resolve()
          return listing.promise
        }
        if (cmd === 'create_tunnel')
          return { kind: 'created', info }
        throw new Error(`unmocked: ${cmd}`)
      })
      const user = { id: 'u1', username: 'alice', isAdmin: false }
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: { user },
      })
      const { auth } = renderWithAuthCapture()
      await untilTrue(() => !auth().loading())
      const scope = auth().workerTrustScope()
      const create = platformBridge.createTunnel(config, scope, async () => 'verified')
      await lookupStarted.promise

      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { ...user, emailVerified: true },
          elevationExpiresAt: timestampFromDate(new Date(Date.now() + 60_000)),
        },
      })
      await auth().refreshUser()
      expect(auth().user()?.emailVerified).toBe(true)
      expect(auth().elevationExpiresAt()).toBeDefined()
      expect(auth().workerTrustScope()).toBe(scope)
      expect(mockResetTunnels).not.toHaveBeenCalled()
      expect(calls).toEqual(['list_tunnels'])

      listing.resolve({ tunnels: [], channelEpoch: 'current-epoch' })
      await expect(create).resolves.toEqual({ kind: 'created', info })
      expect(calls).toEqual(['list_tunnels', 'create_tunnel'])
    }
    finally {
      clearMocks()
      delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    }
  })

  it('logout survives a sidecar tunnel-reset failure', async () => {
    // resetTunnels is best-effort: a rejected sidecar RPC (e.g. the sidecar
    // restarts) must be logged, not break the logout flow or surface as an
    // unhandled rejection.
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
    mockResetTunnels.mockReset().mockRejectedValueOnce(new Error('sidecar gone')).mockResolvedValue(undefined)

    await auth().logout()
    await settle()

    expect(screen.getByTestId('authenticated')).toHaveTextContent('no')
    expect(auth().desktopResetError()).toContain('sidecar gone')
    await auth().retryDesktopReset()
    expect(mockRetryDesktopReset).toHaveBeenCalledOnce()
    expect(auth().desktopResetError()).toBeNull()
  })

  it('surfaces a sidecar local-worker reset failure on logout and clears it on retryDesktopReset', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('alice'))
    mockResetLocalWorker.mockReset().mockRejectedValueOnce(new Error('local worker sidecar gone')).mockResolvedValue(undefined)

    await auth().logout()
    await settle()

    expect(screen.getByTestId('authenticated')).toHaveTextContent('no')
    expect(auth().desktopResetError()).toContain('local worker sidecar gone')
    await auth().retryDesktopReset()
    expect(mockRetryDesktopReset).toHaveBeenCalledOnce()
    expect(auth().desktopResetError()).toBeNull()
  })

  describe('workerTrustScope', () => {
    /** Hold the session restore open so the pre-adoption scope can be captured. */
    function renderHoldingRestore(): {
      auth: () => AuthState
      releaseRestore: (user: { id: string, username: string, isAdmin: boolean } | null) => void
    } {
      const session = deferred<{ sessionReport: { user: { id: string, username: string, isAdmin: boolean } | undefined } }>()
      mockGetCurrentUser.mockReturnValue(session.promise)
      const { auth } = renderWithAuthCapture()
      return {
        auth,
        releaseRestore: (user) => {
          session.resolve({
            sessionReport: { user: user ?? undefined },
          })
        },
      }
    }

    it('exposes a signed-out scope before any identity is adopted', async () => {
      const { auth, releaseRestore } = renderHoldingRestore()
      const initial = auth().workerTrustScope()
      expect(initial.userId).toBeNull()
      expect(initial.signal.aborted).toBe(false)

      releaseRestore(null)
      await untilTrue(() => !auth().loading())
      // Nothing adopted: the same signed-out lifetime stands.
      expect(auth().workerTrustScope()).toBe(initial)
    })

    it('retires the previous scope when a restore adopts the user', async () => {
      const { auth, releaseRestore } = renderHoldingRestore()
      const initial = auth().workerTrustScope()

      releaseRestore({ id: 'u1', username: 'alice', isAdmin: false })
      await untilTrue(() => auth().user() !== null)

      const adopted = auth().workerTrustScope()
      expect(adopted.userId).toBe('u1')
      expect(adopted.generation).toBeGreaterThan(initial.generation)
      expect(initial.signal.aborted).toBe(true)
      expect(adopted.signal.aborted).toBe(false)
    })

    it('does not advance on a same-user refresh', async () => {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await untilTrue(() => auth().user() !== null)
      const adopted = auth().workerTrustScope()

      await auth().refreshUser()

      expect(auth().user()?.id).toBe('u1')
      // A refresh re-reads the same identity: same lifetime, same scope.
      expect(auth().workerTrustScope()).toBe(adopted)
      expect(adopted.signal.aborted).toBe(false)
    })

    it('publishes the Hub user ID only on identity changes', async () => {
      mockGetCurrentUser.mockReset().mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      const observed: Array<string | undefined> = []
      const dispose = createRoot((dispose) => {
        createEffect(() => {
          observed.push(auth().hubUserId())
        })
        return dispose
      })
      try {
        expect(observed).toEqual([undefined])
        await untilTrue(() => !auth().loading())
        expect(observed).toEqual([undefined, 'u1'])

        mockGetCurrentUser.mockResolvedValue({
          sessionReport: {
            user: { id: 'u1', username: 'alice-updated', isAdmin: false },
          },
        })
        await auth().refreshUser()
        expect(auth().user()?.username).toBe('alice-updated')
        expect(observed).toEqual([undefined, 'u1'])

        mockGetCurrentUser.mockResolvedValue({
          sessionReport: {
            user: { id: 'u2', username: 'bob', isAdmin: false },
          },
        })
        await auth().refreshUser()
        await auth().logout()
        expect(observed).toEqual([undefined, 'u1', 'u2', undefined])
      }
      finally {
        dispose()
      }
    })

    it('advances on sign-out and on sign-in as the same user', async () => {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await untilTrue(() => auth().user() !== null)
      const before = auth().workerTrustScope()

      await auth().logout()
      const signedOut = auth().workerTrustScope()
      expect(signedOut.userId).toBeNull()
      expect(signedOut.generation).toBeGreaterThan(before.generation)
      expect(before.signal.aborted).toBe(true)

      // Sign-in as the SAME user starts a new lifetime: a decision captured
      // before the logout must not survive into it.
      mockLogin.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      await auth().login('alice', 'pw')
      const after = auth().workerTrustScope()
      expect(after.userId).toBe('u1')
      expect(after.generation).toBeGreaterThan(signedOut.generation)
      expect(signedOut.signal.aborted).toBe(true)
    })

    it('advances on a sign-in over a live session as the same user', async () => {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await untilTrue(() => auth().user() !== null)
      const before = auth().workerTrustScope()

      // A bookmarked /login over a still-authenticated session: the id is
      // unchanged, but the identity lifetime is new.
      mockLogin.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      await auth().login('alice', 'pw')

      const after = auth().workerTrustScope()
      expect(after.userId).toBe('u1')
      expect(after.generation).toBeGreaterThan(before.generation)
      expect(before.signal.aborted).toBe(true)
    })

    it('does not advance on an elevation change', async () => {
      mockGetCurrentUser.mockResolvedValue({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      const { auth } = renderWithAuthCapture()
      await untilTrue(() => auth().user() !== null)
      const adopted = auth().workerTrustScope()

      mockElevateWithPassword.mockResolvedValue(timestampFromDate(new Date(1_700_000_000_000)))
      await auth().elevateWithPassword('pw')
      expect(auth().elevationExpiresAt()).toBeDefined()
      expect(auth().workerTrustScope()).toBe(adopted)
    })
  })
})

// The storage namespace moves with the identity, and this provider is the one
// writer of both. What matters is the ORDER: `AuthGuard`'s `Show` is a render
// effect and runs ahead of a user effect in the same flush, so an effect-based
// move would let `AppShell` mount and read the PREVIOUS account's keys.
/** Sign in as `alice` from a signed-out bootstrap; returns the live context. */
async function bootSignedOut(): Promise<() => AuthState> {
  mockGetCurrentUser.mockRejectedValue(new ConnectError('no session', Code.Unauthenticated))
  const { auth } = renderWithAuthCapture()
  await untilTrue(() => !auth().loading())
  mockGetCurrentUser.mockReset()
  return auth
}

describe('AuthContext passkey sign-in', () => {
  const challenge = {
    sessionId: 'ceremony-1',
    optionsJson: JSON.stringify({
      publicKey: { challenge: 'abc' },
    }),
  }
  const captcha = {
    captcha: { payload: 'solved', honeypot: '' },
  }

  beforeEach(() => {
    vi.clearAllMocks()
    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockPasswordSetupGate.mockReturnValue(false)
    mockBeginPasskeyLogin.mockResolvedValue({ challenge })
  })

  // The hub answers the start of a sign-in for everybody alike, so the request
  // must hold nothing about the account.
  it('adopts the account of the passkey, and sends no username', async () => {
    const auth = await bootSignedOut()
    mockPasskeyPrompt.mockResolvedValue({ id: 'cred-1' })
    mockFinishPasskeyLogin.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    await expect(auth().loginWithPasskey(captcha)).resolves.toEqual({ outcome: 'adopted', verificationRequired: false })

    expect(mockBeginPasskeyLogin).toHaveBeenCalledExactlyOnceWith(captcha)
    expect(mockPasskeyPrompt).toHaveBeenCalledExactlyOnceWith({
      optionsJSON: { challenge: 'abc' },
    })
    expect(mockFinishPasskeyLogin).toHaveBeenCalledExactlyOnceWith({
      credential: {
        sessionId: 'ceremony-1',
        credentialJson: JSON.stringify({ id: 'cred-1' }),
      },
    }, expect.any(Object))
    expect(auth().user()?.username).toBe('alice')
  })

  it('reports a dismissed prompt to the caller, shows no error, and ends no ceremony', async () => {
    const auth = await bootSignedOut()
    mockPasskeyPrompt.mockRejectedValue(Object.assign(new Error('not allowed'), {
      cause: { name: 'NotAllowedError' },
    }))

    await expect(auth().loginWithPasskey(captcha)).rejects.toBeInstanceOf(PasskeyCeremonyCancelledError)

    expect(auth().error()).toBe('')
    expect(auth().loading()).toBe(false)
    expect(mockFinishPasskeyLogin).not.toHaveBeenCalled()
  })

  it('shows the answer of the hub to a refused passkey', async () => {
    const auth = await bootSignedOut()
    const answer = 'the Hub did not accept this passkey; try again, or sign in another way'
    mockPasskeyPrompt.mockResolvedValue({ id: 'cred-1' })
    mockFinishPasskeyLogin.mockRejectedValue(new ConnectError(answer, Code.Unauthenticated))

    await expect(auth().loginWithPasskey(captcha)).rejects.toThrow(answer)

    expect(auth().error()).toBe(`[unauthenticated] ${answer}`)
    expect(auth().isAuthenticated()).toBe(false)
  })
})

describe('AuthContext sign-in recovery', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockPasswordSetupGate.mockReturnValue(false)
  })

  afterEach(() => {
    document.documentElement.removeAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)
  })

  // The sign-in SUCCEEDED; only its account projection could not be read. The
  // context reads the account, adopts it, and marks recovery completed for the
  // gate, which navigates and then finishes it.
  it('adopts the account a recovery read returns', async () => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValue({
      sessionReport: {
        emailVerification: { verificationRequired: false },
      },
    })
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    const result = await auth().login('alice', 'pw')

    expect(result.outcome).toBe('recovering')
    await untilTrue(() => auth().signInRecovery()?.read.kind === 'completed')
    expect(auth().user()?.username).toBe('alice')
    expect(auth().loading()).toBe(false)
    // The recovered account enters the shell exactly as an adopted sign-in
    // does, and its session loads the hub's timeouts.
    expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('workspaces')
    expect(mockLoadTimeouts).toHaveBeenCalledOnce()

    auth().finishSignInRecovery()
    expect(auth().signInRecovery()).toBeNull()
  })

  it('records a failed recovery read, and Retry re-reads only the account', async () => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser.mockRejectedValueOnce(new ConnectError('down', Code.Unavailable))

    await auth().login('alice', 'pw')
    await untilTrue(() => auth().signInRecovery()?.read.kind === 'failed')
    expect(auth().user()).toBeNull()
    expect(recoveryFailure(auth)).toContain('down')

    const retryRead = deferred<unknown>()
    mockGetCurrentUser.mockReturnValueOnce(retryRead.promise)
    const retrying = auth().retrySignInRecovery()
    // Retry replaces the failure at once, so the gate shows the pending
    // screen while the new read runs.
    expect(auth().signInRecovery()?.read).toEqual({ kind: 'reading' })
    retryRead.resolve({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    await retrying

    expect(auth().user()?.username).toBe('alice')
    expect(auth().signInRecovery()?.read.kind).toBe('completed')
    expect(mockLogin).toHaveBeenCalledOnce()
  })

  // The identity transition happens at once, before the account read: the
  // previous identity, its elevation and its pooled channels all go.
  it('drops the previous identity at once when the sign-in reports no account', async () => {
    const deadline = timestampFromDate(new Date(Date.now() + 60 * 60 * 1000))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u0', username: 'previous', isAdmin: true },
        elevationExpiresAt: deadline,
      },
    })
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(screen.getByTestId('username')).toHaveTextContent('previous'))
    expect(auth().elevationExpiresAt()).toBe(deadline)
    mockCloseAll.mockClear()

    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser.mockRejectedValue(new ConnectError('down', Code.Unavailable))
    await auth().login('alice', 'pw')

    expect(auth().elevationExpiresAt()).toBeUndefined()
    expect(auth().user()).toBeNull()
    await vi.waitFor(() => expect(mockCloseAll).toHaveBeenCalled())
    await untilTrue(() => auth().signInRecovery()?.read.kind === 'failed')
    expect(auth().user()).toBeNull()
  })

  it('seeds the resend cooldown from a report with no account', async () => {
    const auth = await bootSignedOut()
    const resend = timestampFromDate(new Date(Date.now() + 60 * 1000))
    mockLogin.mockResolvedValue({
      sessionReport: {
        emailVerification: { verificationRequired: true, nextResendAvailableAt: resend },
      },
    })
    mockGetCurrentUser.mockReturnValue(new Promise(() => {}))

    // The result states the outcome and the verification requirement, and
    // nothing else: the context owns the cooldown it just seeded.
    expect(await auth().login('alice', 'pw')).toEqual({ outcome: 'recovering', verificationRequired: true })

    expect(auth().verificationResendAvailableAt()).toBe(resend)
    expect(auth().signInRecovery()).toEqual({
      read: { kind: 'reading' },
      verificationRequired: true,
    })
  })

  // Recovery owns the navigation after the read, so it keeps the address the
  // sign-in asked to continue to, such as a consent page.
  it('keeps the redirect the sign-in asked to continue to', async () => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser.mockReturnValue(new Promise(() => {}))

    await auth().login('alice', 'pw', undefined, { redirect: '/oauth/authorize?state=s' })

    expect(auth().signInRecovery()?.redirect).toBe('/oauth/authorize?state=s')
  })

  it('keeps the original verification requirement during password sign-in recovery', async () => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValue({
      sessionReport: {
        emailVerification: { verificationRequired: true },
      },
    })
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
        emailVerification: { verificationRequired: false },
      },
    })

    await auth().login('alice', 'pw', undefined, { redirect: '/oauth/authorize?state=s' })

    await untilTrue(() => auth().signInRecovery()?.read.kind === 'completed')
    expect(auth().signInRecovery()).toEqual({
      read: { kind: 'completed' },
      redirect: '/oauth/authorize?state=s',
      verificationRequired: true,
    })
  })

  it('states no redirect when the sign-in asked for none', async () => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser.mockReturnValue(new Promise(() => {}))

    await auth().login('alice', 'pw')

    const recovery = auth().signInRecovery()
    expect(recovery).not.toBeNull()
    expect(Object.keys(recovery ?? {})).not.toContain('redirect')
  })

  // setAuth is the other way into recovery: a sign-up or an OAuth completion
  // whose report carries no account.
  it('recovers from a setAuth report with no account', async () => {
    const auth = await bootSignedOut()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    const outcome = await auth().setAuth(undefined, { redirect: '/settings' })

    expect(outcome).toBe('recovering')
    expect(auth().signInRecovery()?.redirect).toBe('/settings')
    await untilTrue(() => auth().signInRecovery()?.read.kind === 'completed')
    expect(auth().user()?.username).toBe('alice')
  })

  it('reads nothing when Retry runs with no recovery in progress', async () => {
    const auth = await bootSignedOut()

    await auth().retrySignInRecovery()

    expect(mockGetCurrentUser).not.toHaveBeenCalled()
    expect(auth().signInRecovery()).toBeNull()
  })

  // `setUser` refuses to publish an account when any local write lands while
  // the account's rows load. Here a slide report from a request that left
  // before the sign-in lands in that window. No newer operation owns the state,
  // so the sign-in, which succeeded, recovers the account instead of reporting
  // itself superseded with nobody left to finish it.
  it('recovers a sign-in whose account a local write displaced mid-hydration', async () => {
    const auth = await bootSignedOut()
    const alice = { id: 'u1', username: 'alice', isAdmin: false }
    mockLogin.mockResolvedValue({
      sessionReport: { user: alice },
    })
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: { user: alice },
    })
    const landing = deferred<never>()
    const sliding = elevationDeadlineInterceptor(() => landing.promise)({ stream: false } as never)
    const hydration = holdNextHydration()

    const login = auth().login('alice', 'pw')
    await hydration.entered
    landing.resolve(reportingSlide(new Date(Date.now() + 60 * 60 * 1000)))
    await sliding
    hydration.release()

    expect((await login).outcome).toBe('recovering')
    await untilTrue(() => auth().signInRecovery()?.read.kind === 'completed')
    expect(auth().user()?.username).toBe('alice')
  })

  // The same refusal can meet the recovery read itself. Its operation is still
  // current, so the gate must offer Retry rather than wait for a read that
  // already ended.
  it('offers Retry when a local write displaced the recovered account', async () => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const hydration = holdNextHydration()

    expect((await auth().login('alice', 'pw')).outcome).toBe('recovering')
    await hydration.entered
    // Opened after the sign-in dropped the previous window, so the adoption
    // stands and moves the read's generation.
    await elevationDeadlineInterceptor(async () => reportingSlide(new Date(Date.now() + 60 * 60 * 1000)))({ stream: false } as never)
    hydration.release()

    await untilTrue(() => auth().signInRecovery()?.read.kind === 'failed')
    expect(recoveryFailure(auth)).toContain('changed while it was loading')
    expect(auth().user()).toBeNull()

    await auth().retrySignInRecovery()
    expect(auth().user()?.username).toBe('alice')
    expect(auth().signInRecovery()?.read.kind).toBe('completed')
  })

  // The recovery read's adoption can also lose to a NEWER sign-in, which moves
  // the generation while the recovered account's rows load. That newer sign-in
  // owns the state, and here it is recovering too, so an error the older read
  // wrote would land on the newer recovery and show Retry over a read that is
  // still running.
  it('writes nothing when a newer sign-in displaced the recovered account', async () => {
    const auth = await bootSignedOut()
    const bobRead = deferred<unknown>()
    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser
      .mockResolvedValueOnce({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
      .mockReturnValueOnce(bobRead.promise)
    const hydration = holdNextHydration()
    expect((await auth().login('alice', 'pw')).outcome).toBe('recovering')
    await hydration.entered

    expect((await auth().login('bob', 'pw')).outcome).toBe('recovering')
    hydration.release()
    await settle()

    expect(auth().user()).toBeNull()
    expect(auth().signInRecovery()?.read).toEqual({ kind: 'reading' })

    bobRead.resolve({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })
    await untilTrue(() => auth().signInRecovery()?.read.kind === 'completed')
    expect(auth().user()?.username).toBe('bob')
  })

  // A sign-out ends the session that the recovery reads. A late answer of that
  // read must neither adopt the account nor start the recovery again.
  it.each(['succeeds', 'fails'] as const)('stays signed out when the recovery read %s after a sign-out', async (answer) => {
    const auth = await bootSignedOut()
    const read = deferred<unknown>()
    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser.mockReturnValueOnce(read.promise)
    await auth().login('alice', 'pw')
    expect(auth().signInRecovery()).not.toBeNull()

    await auth().logout()
    expect(auth().signInRecovery()).toBeNull()

    if (answer === 'succeeds') {
      read.resolve({
        sessionReport: {
          user: { id: 'u1', username: 'alice', isAdmin: false },
        },
      })
    }
    else {
      read.reject(new ConnectError('down', Code.Unavailable))
    }
    await settle()

    expect(auth().user()).toBeNull()
    expect(auth().signInRecovery()).toBeNull()
  })

  // The recovery read keys its staleness on the operation, not on the count
  // that every local write moves. A slide report that lands during the read
  // must not discard the read and leave the gate waiting with no read in
  // flight.
  it('adopts the account although an unrelated write landed during the read', async () => {
    const auth = await bootSignedOut()
    const read = deferred<unknown>()
    mockLogin.mockResolvedValue({ sessionReport: {} })
    mockGetCurrentUser.mockReturnValueOnce(read.promise)
    await auth().login('alice', 'pw')

    await elevationDeadlineInterceptor(async () => reportingSlide(new Date(Date.now() + 60 * 60 * 1000)))({ stream: false } as never)
    expect(auth().elevationExpiresAt()).toBeDefined()
    read.resolve({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    await untilTrue(() => auth().signInRecovery()?.read.kind === 'completed')
    expect(auth().user()?.username).toBe('alice')
  })
})

describe('AuthContext operation ownership', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockPasswordSetupGate.mockReturnValue(false)
  })

  afterEach(() => {
    document.documentElement.removeAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)
  })

  it.each(['completes', 'fails'])('keeps the next account when an older logout %s', async (outcome) => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'alice', username: 'alice' },
      },
    })
    await auth().login('alice', 'pw')
    const delayed = deferred<unknown>()
    mockLogout.mockReturnValueOnce(delayed.promise)
    const outgoing = auth().workerTrustScope()
    const logout = auth().logout()
    expect(outgoing.signal.aborted).toBe(true)
    mockLogin.mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'bob', username: 'bob' },
      },
    })
    await auth().login('bob', 'pw')
    const scope = auth().workerTrustScope()
    if (outcome === 'completes')
      delayed.resolve({})
    else
      delayed.reject(new Error('Hub is offline'))
    await logout
    expect(auth().user()?.id).toBe('bob')
    expect(auth().workerTrustScope()).toBe(scope)
    expect(scope.signal.aborted).toBe(false)
  })

  it('clears the outgoing identity when a newer sign-in fails during logout', async () => {
    const auth = await bootSignedOut()
    mockLogin.mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'alice', username: 'alice' },
      },
    })
    await auth().login('alice', 'pw')
    const pending = deferred<unknown>()
    mockLogout.mockReturnValueOnce(pending.promise)
    const ending = auth().logout()
    mockLogin.mockRejectedValueOnce(new ConnectError('offline', Code.Unavailable))
    await expect(auth().login('bob', 'pw')).rejects.toThrow('offline')
    pending.resolve({})
    await ending
    expect(auth().user()).toBeNull()
    expect(auth().isAuthenticated()).toBe(false)
    expect(auth().workerTrustScope().userId).toBeNull()
  })

  it('does not publish an older recovery while a newer sign-in is pending', async () => {
    const auth = await bootSignedOut()
    const initialStorage = storageAccountId()
    mockLogin.mockResolvedValueOnce({ sessionReport: {} })
    mockGetCurrentUser.mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'alice', username: 'alice' },
      },
    })
    const hydration = holdNextHydration()
    expect((await auth().login('alice', 'pw')).outcome).toBe('recovering')
    await hydration.entered
    const pending = deferred<{ sessionReport: { user: { id: string, username: string } } }>()
    mockLogin.mockReturnValueOnce(pending.promise)
    const signIn = auth().login('bob', 'pw')
    hydration.release()
    await settle()
    expect(auth().user()).toBeNull()
    expect(storageAccountId()).toBe(initialStorage)
    pending.resolve({
      sessionReport: {
        user: { id: 'bob', username: 'bob' },
      },
    })
    expect((await signIn).outcome).toBe('adopted')
    expect(auth().user()?.id).toBe('bob')
  })

  it('ignores a native binding header supplied by a browser Hub', async () => {
    const auth = await bootSignedOut()
    const response = async (_request: unknown, options: { onHeader: (headers: Headers) => void }) => {
      options.onHeader(new Headers({ 'x-leapmux-desktop-session-binding': 'browser-header' }))
      return {
        sessionReport: {
          user: { id: 'same-account', username: 'alice' },
        },
      }
    }
    mockLogin.mockImplementationOnce(response).mockImplementationOnce(response)
    expect((await auth().login('alice', 'pw')).outcome).toBe('adopted')
    await auth().logout()
    expect((await auth().login('alice', 'pw')).outcome).toBe('adopted')
  })

  describe('native session logout', () => {
    beforeEach(() => {
      resetDesktopSessionBindingsForTests()
      nativeAuth.active = true
    })
    afterEach(() => {
      nativeAuth.active = false
    })

    function nativeLogin(binding: string) {
      mockLogin.mockImplementationOnce(async (_, options) => {
        options.onHeader(new Headers({ 'x-leapmux-desktop-session-binding': binding }))
        return {
          sessionReport: {
            user: { id: 'same-account', username: 'alice' },
          },
        }
      })
    }

    it('ignores an outgoing HTTP error after refresh adopts a new native binding', async () => {
      const auth = await bootSignedOut()
      nativeLogin('first-session')
      await auth().login('alice', 'pw')
      const outgoing = auth().workerTrustScope()
      const transport = deferred<never>()
      const held = sessionErrorInterceptor(() => transport.promise)({ stream: false } as never)
      mockGetCurrentUser.mockImplementationOnce(async (_, options) => {
        options.onHeader(new Headers({ 'x-leapmux-desktop-session-binding': 'second-session' }))
        return {
          sessionReport: {
            user: { id: 'same-account', username: 'alice' },
          },
        }
      })
      await auth().refreshUser()
      const successor = auth().workerTrustScope()
      expect(successor).not.toBe(outgoing)
      const unauthorized = new ConnectError('the outgoing session ended', Code.Unauthenticated)
      const rejected = expect(held).rejects.toBe(unauthorized)
      transport.reject(unauthorized)
      await rejected
      expect(auth().user()?.id).toBe('same-account')
      expect(auth().workerTrustScope()).toBe(successor)
      expect(successor.signal.aborted).toBe(false)
      await expect(sessionErrorInterceptor(async () => {
        throw unauthorized
      })({ stream: false } as never)).rejects.toBe(unauthorized)
      expect(auth().user()).toBeNull()
    })

    it('keeps the successor route when the native menu logout settles late', async () => {
      let auth!: AuthState
      function CaptureMenu() {
        auth = useAuth()
        return <UserMenuItems />
      }
      const history = createMemoryHistory()
      history.set({ value: '/workspace/initial?panel=review', replace: true })
      mockGetCurrentUser.mockRejectedValue(new ConnectError('no session', Code.Unauthenticated))
      render(() => (
        <MemoryRouter
          history={history}
          root={props => (
            <AuthProvider>{props.children}</AuthProvider>
          )}
        >
          <Route path="/*path" component={CaptureMenu} />
        </MemoryRouter>
      ))
      await vi.waitFor(() => expect(auth.loading()).toBe(false))
      nativeLogin('first-session')
      await auth.login('alice', 'pw')
      const delayed = deferred<{ hubLogoutConfirmed: boolean }>()
      nativeAuth.end.mockReturnValueOnce(delayed.promise)
      fireEvent.click(screen.getByRole('menuitem', { name: 'Log Out' }))
      await vi.waitFor(() => expect(nativeAuth.end).toHaveBeenCalledExactlyOnceWith('first-session'))
      nativeLogin('second-session')
      await auth.login('alice', 'pw')
      history.set({ value: '/workspace/successor?panel=files', replace: true })
      delayed.resolve({ hubLogoutConfirmed: true })
      await settle()
      expect(history.get()).toBe('/workspace/successor?panel=files')
      expect(auth.user()?.id).toBe('same-account')
      nativeAuth.end.mockResolvedValueOnce({ hubLogoutConfirmed: true })
      fireEvent.click(screen.getByRole('menuitem', { name: 'Log Out' }))
      await vi.waitFor(() => expect(history.get()).toBe('/login'))
      expect(auth.user()).toBeNull()
    })

    it('recovers the original acknowledgment without issuing a generic Hub logout', async () => {
      const auth = await bootSignedOut()
      nativeLogin('first-session')
      await auth().login('alice', 'pw')
      nativeAuth.end.mockRejectedValueOnce(new Error('lost bridge reply')).mockResolvedValueOnce({ hubLogoutConfirmed: false })
      await auth().logout()
      expect(nativeAuth.end.mock.calls).toEqual([
        ['first-session'],
        ['first-session'],
      ])
      expect(nativeAuth.warning).toHaveBeenCalledWith(expect.stringContaining('Hub could not confirm'))
      expect(mockLogout).not.toHaveBeenCalled()
      expect(auth().user()).toBeNull()
    })

    it('retires remote setup admission before requesting native logout', async () => {
      mockSetWorkerTrustScope.mockImplementationOnce(setWorkerTrustScopeReader)
      const auth = await bootSignedOut()
      nativeLogin('outgoing-session')
      await auth().login('alice', 'pw')
      const scope = auth().workerTrustScope()
      const outgoing = currentWorkerTrustScope()
      expect(outgoing).not.toBeNull()
      const pending = deferred<{ hubLogoutConfirmed: boolean }>()
      let retiredAtNativeLogout = false
      nativeAuth.end.mockImplementationOnce(() => {
        retiredAtNativeLogout = outgoing!.signal.aborted
        return pending.promise
      })
      const logout = auth().logout()
      expect(retiredAtNativeLogout).toBe(true)
      expect(currentWorkerTrustScope()?.signal.aborted).toBe(true)
      expect(isRetiredDesktopSessionBinding('outgoing-session')).toBe(true)
      mockGetCurrentUser.mockImplementationOnce(async (_, options) => {
        options.onHeader(new Headers({ 'x-leapmux-desktop-session-binding': 'outgoing-session' }))
        return {
          sessionReport: {
            user: { id: 'same-account', username: 'alice' },
          },
        }
      })
      await auth().refreshUser()
      expect(auth().workerTrustScope()).toBe(scope)
      expect(isRetiredDesktopSessionBinding('outgoing-session')).toBe(true)
      pending.resolve({ hubLogoutConfirmed: true })
      await logout
      expect(auth().user()).toBeNull()
      expect(mockResetTunnels).toHaveBeenCalledWith(scope)
      expect(mockResetLocalWorker).toHaveBeenCalledWith(scope)
    })

    it('keeps a retired binding closed when a late browser handoff reads the same session', async () => {
      mockSetWorkerTrustScope.mockImplementationOnce(setWorkerTrustScopeReader)
      const auth = await bootSignedOut()
      nativeLogin('outgoing-session')
      await auth().login('alice', 'pw')
      const pending = deferred<{ hubLogoutConfirmed: boolean }>()
      nativeAuth.end.mockReturnValueOnce(pending.promise)
      const logout = auth().logout()
      mockGetCurrentUser.mockImplementationOnce(async (_, options) => {
        options.onHeader(new Headers({ 'x-leapmux-desktop-session-binding': 'outgoing-session' }))
        return {
          sessionReport: {
            user: { id: 'same-account', username: 'alice' },
          },
        }
      })
      expect((await auth().adoptBrowserSignIn()).outcome).toBe('superseded')
      expect(isRetiredDesktopSessionBinding('outgoing-session')).toBe(true)
      expect(auth().user()?.id).toBe('same-account')
      pending.resolve({ hubLogoutConfirmed: false })
      await logout
      expect(auth().user()).toBeNull()
      expect(nativeAuth.warning).toHaveBeenCalledWith(expect.stringContaining('Hub could not confirm'))
    })

    it.each(['lost', 'delivered'])('preserves a same-user sign-in when the old native acknowledgment is %s', async (status) => {
      mockSetWorkerTrustScope.mockImplementationOnce(setWorkerTrustScopeReader)
      const auth = await bootSignedOut()
      nativeLogin('first-session')
      await auth().login('alice', 'pw')
      const outgoing = currentWorkerTrustScope()
      expect(outgoing).not.toBeNull()
      const delayed = deferred<{ hubLogoutConfirmed: boolean }>()
      nativeAuth.end.mockReturnValueOnce(delayed.promise)
      const logout = auth().logout()
      if (status === 'lost') {
        mockGetCurrentUser.mockImplementationOnce(async (_, options) => {
          options.onHeader(new Headers({ 'x-leapmux-desktop-session-binding': 'second-session' }))
          return {
            sessionReport: {
              user: { id: 'same-account', username: 'alice' },
            },
          }
        })
        expect((await auth().adoptBrowserSignIn()).outcome).toBe('adopted')
      }
      else {
        nativeLogin('second-session')
        await auth().login('alice', 'pw')
      }
      const nextScope = auth().workerTrustScope()
      const successor = currentWorkerTrustScope()
      if (status === 'lost')
        delayed.reject(new Error('lost acknowledgment'))
      else
        delayed.resolve({ hubLogoutConfirmed: true })
      await logout
      expect(nativeAuth.end.mock.calls).toEqual([
        ['first-session'],
      ])
      expect(outgoing!.signal.aborted).toBe(true)
      expect(successor?.signal.aborted).toBe(false)
      expect(nativeAuth.adopt).toHaveBeenLastCalledWith('second-session')
      expect(auth().workerTrustScope()).toBe(nextScope)
      expect(auth().user()?.id).toBe('same-account')
    })

    it('rechecks the authenticated session after a sidecar restart', async () => {
      const auth = await bootSignedOut()
      nativeLogin('first-session')
      await auth().login('alice', 'pw')
      nativeAuth.end.mockRejectedValueOnce(new Error('connection lost')).mockRejectedValueOnce(new Error('binding expired'))
      mockGetCurrentUser.mockImplementationOnce(async (_, options) => {
        options.onHeader(new Headers({ 'x-leapmux-desktop-session-binding': 'restarted-session' }))
        return {
          sessionReport: {
            user: { id: 'same-account', username: 'alice' },
          },
        }
      })
      await auth().logout()
      expect(nativeAuth.warning).toHaveBeenCalledWith(expect.stringContaining('could not be confirmed'))
      expect(nativeAuth.adopt).toHaveBeenLastCalledWith('restarted-session')
      expect(auth().user()?.id).toBe('same-account')
    })
  })

  // Sign-in A recovers, and its read fails only after a newer sign-in B
  // adopted its own account. A no longer owns the state, so it writes nothing.
  it('ignores an older sign-in\'s recovery failure after a newer sign-in adopted', async () => {
    const auth = await bootSignedOut()
    const aRead = deferred<never>()
    mockLogin.mockResolvedValueOnce({ sessionReport: {} })
    mockGetCurrentUser.mockReturnValueOnce(aRead.promise)
    await auth().login('alice', 'pw')

    mockLogin.mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })
    const b = await auth().login('bob', 'pw')
    expect(b.outcome).toBe('adopted')

    aRead.reject(new ConnectError('down', Code.Unavailable))
    await Promise.resolve()
    await Promise.resolve()

    expect(auth().user()?.username).toBe('bob')
    expect(auth().signInRecovery()).toBeNull()
    expect(auth().bootstrapError()).toBeNull()
    expect(auth().loading()).toBe(false)
  })

  // A's sign-in RPC answers while B's is still pending. A is superseded, so its
  // `finally` must not end the `loading` B still holds.
  it('keeps loading until the newest sign-in finishes', async () => {
    const auth = await bootSignedOut()
    const aLogin = deferred<unknown>()
    const bLogin = deferred<unknown>()
    mockLogin.mockReturnValueOnce(aLogin.promise).mockReturnValueOnce(bLogin.promise)

    const a = auth().login('alice', 'pw')
    const b = auth().login('bob', 'pw')
    aLogin.resolve({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    expect((await a).outcome).toBe('superseded')
    expect(auth().loading()).toBe(true)
    expect(auth().user()).toBeNull()

    bLogin.resolve({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })
    expect((await b).outcome).toBe('adopted')
    expect(auth().loading()).toBe(false)
    expect(auth().user()?.username).toBe('bob')
  })

  // The bootstrap restore's read fails only after a sign-in superseded it. The
  // failure describes a session nobody uses, so no bootstrap error appears.
  it('ignores a restore failure after a sign-in superseded it', async () => {
    const restore = deferred<never>()
    mockGetCurrentUser.mockReturnValueOnce(restore.promise)
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(mockGetCurrentUser).toHaveBeenCalledOnce())

    mockLogin.mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })
    await auth().login('bob', 'pw')
    restore.reject(new ConnectError('boom', Code.Internal))
    await Promise.resolve()
    await Promise.resolve()

    expect(auth().bootstrapError()).toBeNull()
    expect(auth().user()?.username).toBe('bob')
  })

  // A sign-in supersedes the bootstrap restore, but the restore's read still
  // adopts the account, because a read decides staleness by the account
  // state and not by the operation. That account needs the hub's timeouts,
  // and a sign-in that then fails loads none of its own.
  it('loads the timeouts for an account the restore adopted after a sign-in superseded it', async () => {
    const restore = deferred<unknown>()
    mockGetCurrentUser.mockReturnValueOnce(restore.promise)
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(mockGetCurrentUser).toHaveBeenCalledOnce())

    const signIn = deferred<never>()
    mockLogin.mockReturnValueOnce(signIn.promise)
    const login = auth().login('alice', 'pw')
    restore.resolve({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    await untilTrue(() => auth().user() !== null)
    await settle()

    signIn.reject(new ConnectError('invalid credentials', Code.Unauthenticated))
    await expect(login).rejects.toThrow('invalid credentials')
    await settle()

    expect(auth().user()?.username).toBe('alice')
    expect(mockLoadTimeouts).toHaveBeenCalledOnce()
    expect(auth().loading()).toBe(false)
  })

  // A's sign-in RPC fails only after B adopted its account. The failure
  // belongs to an attempt nobody waits on, so the banner stays empty. A's
  // caller still sees the rejection.
  it('keeps the error banner empty when an older sign-in fails after a newer one adopted', async () => {
    const auth = await bootSignedOut()
    const aLogin = deferred<unknown>()
    mockLogin.mockReturnValueOnce(aLogin.promise).mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })

    const a = auth().login('alice', 'wrong')
    expect((await auth().login('bob', 'pw')).outcome).toBe('adopted')

    aLogin.reject(new Error('invalid credentials'))
    await expect(a).rejects.toThrow('invalid credentials')

    expect(auth().error()).toBeNull()
    expect(auth().loading()).toBe(false)
    expect(auth().user()?.username).toBe('bob')
  })

  // A sign-in during the system info load owns the state. The bootstrap then
  // stops: it neither restores a session over the sign-in nor reports a
  // failure for a load nobody waits on.
  it.each(['succeeds', 'fails'] as const)('leaves a sign-in alone when the superseded system info load %s', async (answer) => {
    const systemInfo = deferred<void>()
    mockLoadSystemInfo.mockReturnValueOnce(systemInfo.promise)
    const { auth } = renderWithAuthCapture()
    await vi.waitFor(() => expect(mockLoadSystemInfo).toHaveBeenCalledOnce())
    mockLogin.mockResolvedValueOnce({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })
    await auth().login('bob', 'pw')

    if (answer === 'succeeds')
      systemInfo.resolve()
    else
      systemInfo.reject(new Error('not connected'))
    await settle()

    expect(mockGetCurrentUser).not.toHaveBeenCalled()
    expect(auth().bootstrapError()).toBeNull()
    expect(auth().user()?.username).toBe('bob')
    expect(auth().loading()).toBe(false)
    expect(document.documentElement.getAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)).toBe('workspaces')
  })
})

describe('AuthContext openUserAdoption', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockPasswordSetupGate.mockReturnValue(false)
  })

  afterEach(() => {
    document.documentElement.removeAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)
  })

  async function bootAs(fields: Record<string, unknown>): Promise<() => AuthState> {
    mockGetCurrentUser.mockResolvedValue({ sessionReport: fields })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    mockGetCurrentUser.mockClear()
    return auth
  }

  // A provider-only account's profile reply is the complete projection, and
  // adopting it keeps the provider list and the step-up option.
  it('adopts a same-identity reply with its providers and step-up rule', async () => {
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
    })
    const adopt = auth().openUserAdoption()

    await adopt({
      id: 'u1',
      username: 'alice',
      displayName: 'Renamed',
      oauthProviders: [
        { id: 'gh', name: 'GitHub', enabled: true },
      ],
      mayElevateThroughAProvider: true,
    } as unknown as User)

    expect(auth().user()?.displayName).toBe('Renamed')
    expect(auth().user()?.oauthProviders).toHaveLength(1)
    expect(auth().user()?.mayElevateThroughAProvider).toBe(true)
    expect(mockGetCurrentUser).not.toHaveBeenCalled()
  })

  // The user ended the elevation while the profile write was out. The reply
  // carries no elevation, and adopting it must not put the window back.
  it('leaves an elevation the user ended in the meantime ended', async () => {
    const deadline = timestampFromDate(new Date(Date.now() + 60 * 60 * 1000))
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
      elevationExpiresAt: deadline,
    })
    const adopt = auth().openUserAdoption()
    mockDropElevation.mockResolvedValue(undefined)
    await auth().dropElevation()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    await adopt({ id: 'u1', username: 'alice' } as unknown as User)

    expect(auth().elevationExpiresAt()).toBeUndefined()
  })

  // A newer elevation landed while the write was out. The adoption adopts the
  // reply, which carries no elevation, so the newer deadline stands.
  it('keeps a newer elevation that landed in the meantime', async () => {
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
    })
    const adopt = auth().openUserAdoption()
    const newer = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
    mockElevateWithPassword.mockResolvedValue(newer)
    await auth().elevateWithPassword('pw')

    await adopt({ id: 'u1', username: 'alice', displayName: 'Renamed' } as unknown as User)

    expect(auth().elevationExpiresAt()).toBe(newer)
    expect(auth().user()?.displayName).toBe('Renamed')
    expect(mockGetCurrentUser).not.toHaveBeenCalled()
  })

  // The identity signed out while the write was out. The reply belongs to an
  // account this document no longer holds, so the adoption reads instead,
  // and the signed-out read leaves the document signed out.
  it('re-reads instead of adopting after a sign-out', async () => {
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
    })
    const adopt = auth().openUserAdoption()
    await auth().logout()
    mockGetCurrentUser.mockRejectedValue(new ConnectError('no session', Code.Unauthenticated))

    await adopt({ id: 'u1', username: 'alice', displayName: 'Reply' } as unknown as User)

    expect(auth().user()).toBeNull()
    expect(mockGetCurrentUser).toHaveBeenCalledOnce()
  })

  // The reply is the hub's account AFTER the mutation. A local write that
  // leaves the identity alone must not discard it: the read that would replace
  // it can fail, and the page then shows the account as it stood before the
  // mutation -- `/verify-email` lands home with the address still unverified.
  it.each([
    {
      write: 'an elevation',
      land: async (auth: () => AuthState) => {
        mockElevateWithPassword.mockResolvedValue(timestampFromDate(new Date(Date.now() + 60 * 60 * 1000)))
        await auth().elevateWithPassword('pw')
      },
    },
    {
      write: 'a refresh with a cooldown',
      land: async (auth: () => AuthState) => {
        mockGetCurrentUser.mockResolvedValueOnce({
          sessionReport: {
            user: {
              id: 'u1',
              username: 'alice',
              emailVerified: false,
              isAdmin: false,
            },
            emailVerification: {
              nextResendAvailableAt: timestampFromDate(new Date(Date.now() + 60 * 1000)),
            },
          },
        })
        await auth().refreshUser()
      },
    },
  ])('adopts a same-identity reply although $write landed while the mutation was out', async ({ land }) => {
    const auth = await bootAs({
      user: {
        id: 'u1',
        username: 'alice',
        emailVerified: false,
        isAdmin: false,
      },
    })
    const adopt = auth().openUserAdoption()
    await land(auth)
    const readsBeforeReply = mockGetCurrentUser.mock.calls.length
    mockGetCurrentUser.mockRejectedValue(new ConnectError('down', Code.Unavailable))

    await adopt({ id: 'u1', username: 'alice', emailVerified: true } as unknown as User)

    expect(auth().user()?.emailVerified).toBe(true)
    expect(mockGetCurrentUser).toHaveBeenCalledTimes(readsBeforeReply)
  })

  // `setUser` refuses a reply when a local write lands while the account's
  // rows load. The reply is then stale, so none of it may land -- its cooldown
  // included -- and the adoption reads the account instead.
  it('re-reads instead of adopting a reply that a local write displaced mid-hydration', async () => {
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
    })
    const adopt = auth().openUserAdoption()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: {
          id: 'u1',
          username: 'alice',
          displayName: 'Read',
          isAdmin: false,
        },
      },
    })
    const hydration = holdNextHydration()

    const adopting = adopt(
      { id: 'u1', username: 'alice', displayName: 'Reply' } as unknown as User,
      {
        nextResendAvailableAt: timestampFromDate(new Date(Date.now() + 60 * 1000)),
      } as unknown as EmailVerificationStatus,
    )
    await hydration.entered
    await elevationDeadlineInterceptor(async () => reportingSlide(new Date(Date.now() + 60 * 60 * 1000)))({ stream: false } as never)
    hydration.release()
    await adopting

    expect(mockGetCurrentUser).toHaveBeenCalledOnce()
    expect(auth().user()?.displayName).toBe('Read')
    expect(auth().verificationResendAvailableAt()).toBeUndefined()
  })

  // The identity changed while the write was out. The reply belongs to the old
  // account, so the adoption re-reads the NEW identity instead.
  it('re-reads instead of adopting after an identity change', async () => {
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
    })
    const adopt = auth().openUserAdoption()
    await auth().setAuth(reportFor({ id: 'u2', username: 'bob', isAdmin: false }))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u2', username: 'bob', isAdmin: false },
      },
    })

    await adopt({ id: 'u1', username: 'alice' } as unknown as User)

    expect(auth().user()?.username).toBe('bob')
    expect(mockGetCurrentUser).toHaveBeenCalledOnce()
  })

  it('re-reads when the reply carries no user', async () => {
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
    })
    const adopt = auth().openUserAdoption()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: {
          id: 'u1',
          username: 'alice',
          displayName: 'Read',
          isAdmin: false,
        },
      },
    })

    await adopt(undefined)

    expect(mockGetCurrentUser).toHaveBeenCalledOnce()
    expect(auth().user()?.displayName).toBe('Read')
  })

  // The /verify-email reply carries the verification status beside the user,
  // and the adoption seeds the resend cooldown from it.
  it('adopts the cooldown a same-identity reply carries', async () => {
    const auth = await bootAs({
      user: { id: 'u1', username: 'alice', isAdmin: false },
    })
    const adopt = auth().openUserAdoption()
    const resend = timestampFromDate(new Date(Date.now() + 60 * 1000))

    await adopt(
      { id: 'u1', username: 'alice', emailVerified: true } as unknown as User,
      { nextResendAvailableAt: resend } as unknown as EmailVerificationStatus,
    )

    expect(auth().user()?.emailVerified).toBe(true)
    expect(auth().verificationResendAvailableAt()).toBe(resend)
    expect(mockGetCurrentUser).not.toHaveBeenCalled()
  })

  // Nobody was signed in when the mutation left, so no identity can match the
  // reply. The adoption reads the account instead, and the reply's cooldown
  // goes with the rest of the reply.
  it('re-reads when it opened with nobody signed in', async () => {
    const auth = await bootAs({ user: undefined })
    const adopt = auth().openUserAdoption()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: {
          id: 'u1',
          username: 'alice',
          displayName: 'Read',
          isAdmin: false,
        },
      },
    })

    await adopt(
      { id: 'u1', username: 'alice', displayName: 'Reply' } as unknown as User,
      {
        nextResendAvailableAt: timestampFromDate(new Date(Date.now() + 60 * 1000)),
      } as unknown as EmailVerificationStatus,
    )

    expect(mockGetCurrentUser).toHaveBeenCalledOnce()
    expect(auth().user()?.displayName).toBe('Read')
    expect(auth().verificationResendAvailableAt()).toBeUndefined()
  })
})

describe('AuthContext storage namespace', () => {
  beforeEach(() => {
    resetStorageAccountForTests()
    mockSetArtifactOwner.mockClear()
  })

  afterEach(() => {
    // The connection is dropped BEFORE the factory is unstubbed, so a cached
    // handle into a discarded universe never outlives the test that made it.
    resetBrowserStorageForTests()
    vi.unstubAllGlobals()
    resetStorageAccountForTests()
    setStorageAccountForTests(TEST_USER_ID)
  })

  /**
   * Put `prefs` on disk under `userId`, then forget everything in memory.
   *
   * What is left is the state a fresh page load starts from: rows in the
   * database, an empty mirror, and no account. Only `hydrateStorageAccount` can
   * bridge the two, which is the point of the tests that use this.
   */
  async function seedStoredPrefs(userId: string, prefs: Record<string, unknown>): Promise<void> {
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    // These cases run in bundled mode, so the account AuthContext composes is
    // keyed to `window.location.origin` -- not the `TEST_HUB`
    // `setStorageAccountForTests` composes under. The seed moves through the
    // production seam to write under the account the bootstrap will hydrate.
    const account = storageAccountFor(window.location.origin, userId)
    await hydrateStorageAccount(account)
    setStorageAccount(account)
    localStorageSet(KEY_BROWSER_PREFS, prefs)
    await flushStorageWrites()
    resetBrowserStorageForTests()
    resetStorageAccountForTests()
  }

  it.each(['ready', 'late', 'expired during preparation', 'expired at dial', 'deleted before read', 'deleted', 'superseded'])('uses only a ready checkpoint for the first layout dial (%s)', async (scenario) => {
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    const savedId = 'T'.repeat(48)
    const value = toBinary(LayoutSyncSchema, create(LayoutSyncSchema, {
      userId: 'alice',
      snapshotId: savedId,
      body: { case: 'records', value: {} },
    }))
    const now = Date.now()
    const expiresAt = now + 60_000
    const clock = vi.spyOn(Date, 'now').mockReturnValue(now)
    const pending = deferred<void>()
    const ready = vi.fn()
    checkpointRead = async () => {
      if (scenario === 'late' || scenario === 'superseded')
        await pending.promise
      ready()
      return { value, expiresAt, generation: 0 }
    }
    const urls: string[] = []
    vi.stubGlobal('WebSocket', class extends EventTarget {
      constructor(url: string) {
        super()
        urls.push(url)
      }

      close() {}
    })
    const outgoing = storageAccountFor(window.location.origin, 'outgoing')
    await hydrateStorageAccount(outgoing)
    setStorageAccount(outgoing)
    const before = deferred<void>()
    if (scenario === 'deleted before read')
      beforeHydration = before.promise
    const hold = holdNextHydration()
    mockGetCurrentUser.mockResolvedValue({ sessionReport: { user: { id: 'alice', username: 'alice' } } })
    const { auth } = renderWithAuthCapture()
    if (scenario === 'deleted before read') {
      await vi.waitFor(() => expect(ready).toHaveBeenCalled())
      const storage = await vi.importActual<typeof import('~/lib/browserStorage')>('~/lib/browserStorage')
      expect(storage.storageAccountId()).toBe(outgoing)
      await storage.deleteAccountData(storageAccountFor(window.location.origin, 'alice'))
      beforeHydration = undefined
      before.resolve()
    }
    await hold.entered
    if (scenario === 'expired during preparation')
      clock.mockReturnValue(expiresAt)
    if (scenario === 'deleted') {
      const storage = await vi.importActual<typeof import('~/lib/browserStorage')>('~/lib/browserStorage')
      await storage.deleteAccountData(storageAccountFor(window.location.origin, 'alice'))
    }
    hold.release()
    await untilTrue(() => !auth().loading())
    if (scenario === 'expired at dial')
      clock.mockReturnValue(expiresAt)
    if (scenario === 'superseded') {
      mockLogin.mockResolvedValue({ sessionReport: { user: { id: 'bob', username: 'bob' } } })
      await auth().login('bob', 'pw')
    }
    const dispose = createRoot((dispose) => {
      const runtime = useLayoutRuntime({
        storageAccount: auth().storageAccount,
        onAccountEnd: () => () => {},
        getWorkspaceId: () => '',
      })
      useUserEvents({
        userId: () => auth().hubUserId() ?? '',
        activeClient: createActiveClientStore(),
        layoutStream: runtime.layoutStream,
      })
      return dispose
    })
    try {
      pending.resolve()
      await settle()
      expect(urls).toHaveLength(1)
      expect(new URL(urls[0]!).searchParams.get(WS_PARAM_LAYOUT_SYNC)).toBe(scenario === 'ready' ? savedId : 'full')
      expect(ready).toHaveBeenCalled()
    }
    finally {
      dispose()
      checkpointRead = undefined
      clock.mockRestore()
    }
  })

  it('points storage at the account before anything can render for it', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
      },
    })

    // Read the namespace from a component that REQUIRES the identity -- the shape
    // `AuthGuard` has. `Show` is a render effect, so this body runs ahead of
    // every user effect in the flush that publishes the identity: it is the
    // earliest moment any consumer exists, and the one an effect-based
    // `setStorageAccount` would lose to.
    let seenWhileRendering: string | null | undefined
    let captured!: AuthState
    function Guarded() {
      seenWhileRendering = storedKeyFor(KEY_BROWSER_PREFS)
      return null
    }
    function Gate() {
      const auth = useAuth()
      captured = auth
      return <Show when={auth.isAuthenticated()}><Guarded /></Show>
    }
    render(() => <AuthProvider><Gate /></AuthProvider>)

    // `loading` goes false after the flush that publishes the identity, and
    // that flush renders `Guarded`.
    await untilTrue(() => !captured.loading())
    expect(seenWhileRendering).toBe(accountStorageKey(storageAccountFor(window.location.origin, 'alice'), 'browser-prefs'))
  })

  // The namespace alone is not the point of moving it early: the VALUES have to
  // be there too. `setStorageAccount` refuses an account the mirror was not
  // hydrated for, so a stored preference is readable at the same first render
  // the key for it is.
  it('serves a stored preference from the first render that can ask for one', async () => {
    await seedStoredPrefs('alice', { diffView: 'split' })
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
      },
    })

    let seenWhileRendering: unknown
    let captured!: AuthState
    function Guarded() {
      seenWhileRendering = loadBrowserPrefs().diffView
      return null
    }
    function Gate() {
      const auth = useAuth()
      captured = auth
      return <Show when={auth.isAuthenticated()}><Guarded /></Show>
    }
    render(() => <AuthProvider><Gate /></AuthProvider>)

    // The hydration reads fake-indexeddb, which completes its requests on
    // macrotasks. So wait for the end of the bootstrap, not for a poll window.
    await untilTrue(() => !captured.loading())
    expect(seenWhileRendering).toBe('split')
  })

  // THE MOST IMPORTANT ONE. Hydration sits on the sign-in path, so a browser
  // whose storage cannot be opened at all -- a corrupt profile, a private
  // window that refuses IndexedDB, a quota wall -- must lose its stored
  // preferences and NOTHING ELSE. Reporting it as a failed bootstrap would lock
  // such a user out of an app whose session is a cookie.
  it('signs the user in when the storage database cannot be opened', async () => {
    vi.stubGlobal('indexedDB', {
      open: () => {
        throw new Error('the profile is corrupt')
      },
    })
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
      },
    })

    const { auth } = renderWithAuthCapture()

    await untilTrue(() => !auth().loading())
    expect(auth().isAuthenticated()).toBe(true)
    expect(auth().bootstrapError()).toBeNull()
    // Signed in, on defaults: the mirror is empty, which reads as "nothing
    // stored" everywhere.
    expect(storedKeyFor(KEY_BROWSER_PREFS)).toBe(accountStorageKey(storageAccountFor(window.location.origin, 'alice'), 'browser-prefs'))
    expect(loadBrowserPrefs()).toEqual({})
  })

  // Two identities landing in one turn. The first one's rows are still loading
  // when the second starts, and publishing it afterwards would point the
  // namespace at an account the mirror no longer holds -- which
  // `setStorageAccount` refuses, loudly, in the middle of a sign-in.
  it('does not publish an identity a newer one superseded mid-hydration', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    expect(screen.getByTestId('username')).toHaveTextContent('alice')

    const published: Array<string | undefined> = []
    const stop = createRoot((dispose) => {
      createEffect(() => published.push(auth().user()?.id))
      return dispose
    })

    // Both calls run their synchronous half before either hydration resolves,
    // so the second one owns the identity from that moment on.
    const first = auth().setAuth(reportFor({ id: 'bob', username: 'bob' }))
    const second = auth().setAuth(reportFor({ id: 'carol', username: 'carol' }))
    expect(await first).toBe('superseded')
    expect(await second).toBe('adopted')
    await vi.waitFor(() => expect(auth().user()?.id).toBe('carol'))

    // The refused adoption belongs to an operation the newer one replaced, so
    // it must not fall through into recovering an account of its own.
    expect(auth().signInRecovery()).toBeNull()
    expect(published).not.toContain('bob')
    expect(storedKeyFor(KEY_BROWSER_PREFS)).toBe(accountStorageKey(storageAccountFor(window.location.origin, 'carol'), 'browser-prefs'))
    stop()
  })

  // The identity is not the only thing a stale adopt would publish. `setUser`
  // returns early when a newer one superseded it mid-hydration, but its CALLERS
  // continue -- and `adoptCurrentUser` then mirrors the dead response's elevation
  // window onto whatever session is live now. That window is what `/elevate`
  // reads to decide whether to prompt, so a signed-out visitor is redirected
  // away and the hub's consent gate answers with a page that has no way forward.
  // The guard in `readCurrentUser` runs BEFORE the await and cannot see this.
  it('does not apply a superseded response\'s elevation window', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    expect(screen.getByTestId('username')).toHaveTextContent('alice')
    expect(auth().elevationExpiresAt()).toBeUndefined()

    // A refresh carrying an elevation, superseded mid-flight by a sign-out.
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
        elevationExpiresAt: { seconds: 4_102_444_800n, nanos: 0 },
      },
    })
    // `logout` runs `clearAuthUser` in its `finally`, which is the ordinary
    // production path into the null branch of `setUser`.
    const stale = auth().refreshUser()
    await auth().logout()
    await stale

    expect(auth().isAuthenticated()).toBe(false)
    expect(auth().elevationExpiresAt()).toBeUndefined()
  })

  // Signing out tears down the authenticated tree, and the writes that teardown
  // makes -- a draft flush, a layout snapshot -- belong to the account that
  // LEAVES. Clearing the namespace would make every one of them throw.
  it('keeps the namespace after a sign-out', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    expect(screen.getByTestId('username')).toHaveTextContent('alice')
    const endedAccounts: StorageAccount[] = []
    const stop = auth().onAccountEnd(account => endedAccounts.push(account))

    expect(mockSetArtifactOwner).toHaveBeenLastCalledWith(storageAccountFor(window.location.origin, 'alice'))
    await auth().logout()

    expect(endedAccounts).toEqual([
      storageAccountFor(window.location.origin, 'alice'),
    ])
    // The render cache holds the text of the account's chats and files, and nobody
    // may keep it.
    expect(mockSetArtifactOwner).toHaveBeenLastCalledWith(null)
    expect(hasStorageAccount()).toBe(true)
    expect(storedKeyFor(KEY_BROWSER_PREFS)).toBe(accountStorageKey(storageAccountFor(window.location.origin, 'alice'), 'browser-prefs'))
    stop()
  })

  // A User the app cannot key storage by is not an identity. Letting
  // `setStorageAccount`'s refusal escape would land in `restoreSession`'s
  // network catch and report a client-side data fault as "Could not reach the
  // hub.", with a Retry that hits the identical throw every time.
  it('treats a user with no id as signed out, not as a failed bootstrap', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: '', username: 'nobody', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()

    await untilTrue(() => !auth().loading())
    expect(auth().isAuthenticated()).toBe(false)
    expect(auth().bootstrapError()).toBeNull()
    expect(error).toHaveBeenCalled()
    expect(mockSetArtifactOwner).toHaveBeenLastCalledWith(null)
    error.mockRestore()
  })

  it('batches setStorageAccount and setIdentity atomically during an in-place account switch', async () => {
    const accountA = storageAccountFor(window.location.origin, 'alice')
    const accountB = storageAccountFor(window.location.origin, 'bob')
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'alice', username: 'alice', isAdmin: false },
      },
    })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    expect(auth().storageAccount()).toBe(accountA)

    const observations: Array<readonly [StorageAccount | null, StorageAccount | null, string | null]> = []
    let setWorkspaceSignal!: (id: string | null) => void
    let stopAccountListener: (() => void) | undefined

    const dispose = createRoot((d) => {
      const [accountChangeTick, setAccountChangeTick] = createSignal(0)
      const [workspaceSignal, setWs] = createSignal<string | null>('wsA1')
      setWorkspaceSignal = setWs

      stopAccountListener = onStorageAccountChange(() => {
        setAccountChangeTick(n => n + 1)
      })

      createComputed(() => {
        auth().storageAccount()
        untrack(() => setWs(null))
      })

      createEffect(() => {
        accountChangeTick()
        const authAccount = auth().storageAccount()
        auth().hubUserId()
        observations.push([
          storageAccountId(),
          authAccount,
          workspaceSignal(),
        ])
      })

      return d
    })

    try {
      // Simulate user selecting wsA1 under Account A after initial mount.
      setWorkspaceSignal('wsA1')
      await settle()
      observations.length = 0

      await auth().setAuth(reportFor({ id: 'bob', username: 'bob', isAdmin: false }))
      await settle()

      // No effect flush may ever observe Account B in browserStorage while
      // AuthContext still reports Account A (or Account A's active workspace).
      expect(observations.length).toBeGreaterThanOrEqual(1)
      for (const [storageAcc, authAcc] of observations)
        expect(storageAcc).toBe(authAcc)
      expect(observations[0]).toEqual([accountB, accountB, null])
    }
    finally {
      stopAccountListener?.()
      dispose()
    }
  })
})

describe('AuthContext deletion of the account data', () => {
  const alice = storageAccountFor(window.location.origin, 'alice')
  const deletedToast = 'LeapMux deleted the data of your account from this browser.'
  const notDeletedToast = 'LeapMux could not delete the data of your account from this browser. To try again, sign in and log out once more.'

  function sessionOf(id: string) {
    return {
      sessionReport: {
        user: { id, username: id, isAdmin: false },
      },
    }
  }

  async function bootAs(id: string) {
    mockGetCurrentUser.mockResolvedValue(sessionOf(id))
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => auth().user() !== null)
    return auth
  }

  beforeEach(() => {
    mockDeleteAccountData.mockReset().mockResolvedValue(true)
    mockSetArtifactOwner.mockReset().mockResolvedValue(true)
    mockLogout.mockReset().mockResolvedValue({})
    toasts.info.mockClear()
    toasts.stickyWarn.mockClear()
  })

  afterEach(() => {
    mockLogout.mockReset().mockResolvedValue({})
  })

  it('deletes nothing in a sign-out that does not ask for it', async () => {
    const auth = await bootAs('alice')
    await expect(auth().logout()).resolves.toBe('signed-out')
    await settle()
    expect(mockDeleteAccountData).not.toHaveBeenCalled()
    expect(toasts.info).not.toHaveBeenCalled()
  })

  it('deletes nothing when the session expires', async () => {
    const auth = await bootAs('alice')
    await expect(sessionErrorInterceptor(async () => {
      throw new ConnectError('the session expired', Code.Unauthenticated)
    })({ stream: false } as never)).rejects.toThrow('the session expired')
    await settle()
    expect(auth().user()).toBeNull()
    expect(mockDeleteAccountData).not.toHaveBeenCalled()
  })

  it('deletes the data after the account ended, and says so', async () => {
    const auth = await bootAs('alice')
    const order: string[] = []
    auth().onAccountEnd(() => order.push('the end of the account saves the drafts'))
    mockDeleteAccountData.mockImplementation(async (account) => {
      order.push(`delete ${account}`)
      expect(auth().user()).toBeNull()
      return true
    })

    await expect(auth().logout({ deleteData: true })).resolves.toBe('signed-out')
    await settle()

    expect(order).toEqual(['the end of the account saves the drafts', `delete ${alice}`])
    expect(toasts.info).toHaveBeenCalledExactlyOnceWith(deletedToast)
    expect(toasts.stickyWarn).not.toHaveBeenCalled()
  })

  it.each([
    [
      'the storage',
      () => mockDeleteAccountData.mockResolvedValue(false),
    ],
    [
      'the render cache',
      () => mockSetArtifactOwner.mockResolvedValue(false),
    ],
  ])('signs out and tells the user when %s keeps the data', async (_, fail) => {
    const auth = await bootAs('alice')
    fail()
    await expect(auth().logout({ deleteData: true })).resolves.toBe('signed-out')
    await settle()
    expect(auth().user()).toBeNull()
    expect(toasts.stickyWarn).toHaveBeenCalledExactlyOnceWith(notDeletedToast)
    expect(toasts.info).not.toHaveBeenCalled()
  })

  it('does not hold the sign-out for a deletion that hangs', async () => {
    const auth = await bootAs('alice')
    mockDeleteAccountData.mockReturnValue(new Promise(() => {}))
    await expect(auth().logout({ deleteData: true })).resolves.toBe('signed-out')
    expect(auth().user()).toBeNull()
  })

  it('deletes the data when the Hub is not reachable', async () => {
    const auth = await bootAs('alice')
    mockLogout.mockRejectedValueOnce(new ConnectError('offline', Code.Unavailable))
    await auth().logout({ deleteData: true })
    expect(mockDeleteAccountData).toHaveBeenCalledExactlyOnceWith(alice)
  })

  // The Hub ends the session before it answers, so any other request of the page can
  // meet the ended session first.
  it('deletes the data when another request ends the account during the sign-out', async () => {
    const auth = await bootAs('alice')
    const reply = deferred<unknown>()
    mockLogout.mockReturnValueOnce(reply.promise)
    const result = auth().logout({ deleteData: true })
    await expect(sessionErrorInterceptor(async () => {
      throw new ConnectError('the session ended', Code.Unauthenticated)
    })({ stream: false } as never)).rejects.toThrow('the session ended')
    expect(auth().user()).toBeNull()

    reply.resolve({})
    await expect(result).resolves.toBe('unchanged')
    expect(mockDeleteAccountData).toHaveBeenCalledExactlyOnceWith(alice)
  })

  it('keeps the data of the same account that signed in again during the sign-out', async () => {
    const auth = await bootAs('alice')
    const reply = deferred<unknown>()
    mockLogout.mockReturnValueOnce(reply.promise)
    const result = auth().logout({ deleteData: true })
    mockLogin.mockResolvedValueOnce(sessionOf('alice'))
    await auth().login('alice', 'pw')

    reply.resolve({})
    await expect(result).resolves.toBe('unchanged')
    expect(auth().user()?.id).toBe('alice')
    expect(mockDeleteAccountData).not.toHaveBeenCalled()
  })

  it('leaves the render cache to an account that signed in during the sign-out', async () => {
    const auth = await bootAs('alice')
    const reply = deferred<unknown>()
    mockLogout.mockReturnValueOnce(reply.promise)
    const result = auth().logout({ deleteData: true })
    mockLogin.mockResolvedValueOnce(sessionOf('bob'))
    await auth().login('bob', 'pw')

    reply.resolve({})
    await result
    expect(mockDeleteAccountData).toHaveBeenCalledExactlyOnceWith(alice)
    expect(mockSetArtifactOwner).toHaveBeenLastCalledWith(storageAccountFor(window.location.origin, 'bob'))
    expect(auth().user()?.id).toBe('bob')
  })

  it('ends the account when another tab deleted its data, and no other account', async () => {
    const auth = await bootAs('alice')
    reportDeletionElsewhere(storageAccountFor(window.location.origin, 'bob'))
    expect(auth().user()?.id).toBe('alice')

    reportDeletionElsewhere(alice)
    expect(auth().user()).toBeNull()
    // The other tab deletes the rows and reports the result.
    expect(mockDeleteAccountData).not.toHaveBeenCalled()
    expect(toasts.info).not.toHaveBeenCalled()
  })
})

describe('adoptBrowserSignIn', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockPasswordSetupGate.mockReturnValue(false)
    mockDesktopHub.mockReturnValue(null)
  })

  afterEach(() => {
    document.documentElement.removeAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)
  })

  it('adopts the user the account read returns', async () => {
    const auth = await bootSignedOut()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    const result = await auth().adoptBrowserSignIn()

    expect(result).toEqual({ outcome: 'adopted', verificationRequired: false })
    expect(auth().user()?.username).toBe('alice')
    expect(auth().loading()).toBe(false)
  })

  // The handoff SUCCEEDED; only the account read failed. Recovery owns the
  // state from there, and the call resolves instead of rejecting.
  it('resolves recovering and starts sign-in recovery when the account read fails', async () => {
    const auth = await bootSignedOut()
    mockGetCurrentUser.mockRejectedValue(new ConnectError('down', Code.Unavailable))

    const result = await auth().adoptBrowserSignIn()

    expect(result.outcome).toBe('recovering')
    expect(auth().signInRecovery()).not.toBeNull()
    expect(auth().loading()).toBe(false)
    expect(auth().user()).toBeNull()
  })

  it('resolves superseded and adopts nothing when a newer sign-in lands during the read', async () => {
    const auth = await bootSignedOut()
    const read = deferred<unknown>()
    mockGetCurrentUser.mockReturnValue(read.promise)
    mockLogin.mockReturnValue(deferred<unknown>().promise)

    const adopt = auth().adoptBrowserSignIn()
    // A second sign-in during the read supersedes the first.
    void auth().login('bob', 'pw')
    read.resolve({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    expect((await adopt).outcome).toBe('superseded')
    expect(auth().user()).toBeNull()
  })

  // A storage account is a Hub and a user, so the namespace follows the
  // connected Hub's origin and not the bundled page's.
  it('keys the storage account to the Hub origin in remote mode', async () => {
    mockDesktopHub.mockReturnValue({ kind: 'remote', url: 'https://hub.example.com' })
    const auth = await bootSignedOut()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })

    await auth().adoptBrowserSignIn()

    expect(storageAccountId()).toBe(storageAccountFor('https://hub.example.com', 'u1'))
  })

  it('publishes the hydrated remote account when the Hub cache changes during hydration', async () => {
    const remoteAccount = storageAccountFor('https://hub.example.com', 'u1')
    mockDesktopHub.mockReturnValue({ kind: 'remote', url: 'https://hub.example.com' })
    const auth = await bootSignedOut()
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: { id: 'u1', username: 'alice', isAdmin: false },
      },
    })
    const hydration = holdNextHydration()

    const adoption = auth().adoptBrowserSignIn()
    await hydration.entered
    mockDesktopHub.mockReturnValue(null)
    hydration.release()

    await adoption
    expect(auth().storageAccount()).toBe(remoteAccount)
    expect(storageAccountId()).toBe(remoteAccount)
  })
})

describe('AuthContext — AccountStateDomain.PROFILE sync', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    clearAccountStateBusForTest()
    mockLoadSystemInfo.mockResolvedValue(undefined)
    mockPasswordSetupGate.mockReturnValue(false)
    mockDesktopHub.mockReturnValue(null)
  })

  afterEach(() => {
    clearAccountStateBusForTest()
    document.documentElement.removeAttribute(BOOT_SPLASH_PHASE_ATTRIBUTE)
  })

  it('refreshes user profile fields on AccountStateDomain.PROFILE while preserving session-local elevationExpiresAt', async () => {
    const deadline = timestampFromDate(new Date(Date.now() + 2 * 60 * 60 * 1000))
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: {
          id: 'u1',
          username: 'alice',
          displayName: 'Alice Old',
          email: 'old@example.com',
          isAdmin: false,
        },
        elevationExpiresAt: deadline,
      },
    })

    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    expect(auth().user()?.displayName).toBe('Alice Old')
    expect(auth().elevationExpiresAt()).toBe(deadline)

    const accountKey = auth().storageAccount()!
    mockGetCurrentUser.mockClear()
    // Simulate a GetCurrentUser reply carrying updated profile fields and NO elevationExpiresAt
    // (or a different elevationExpiresAt) — session-local elevationExpiresAt must NOT be overwritten.
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: {
          id: 'u1',
          username: 'alice',
          displayName: 'Alice Updated',
          email: 'new@example.com',
          isAdmin: true,
        },
        elevationExpiresAt: undefined,
      },
    })

    emitAccountStateChanged({
      accountKey,
      domain: AccountStateDomain.PROFILE,
    })

    await vi.waitFor(() => {
      expect(auth().user()?.displayName).toBe('Alice Updated')
    })
    expect(auth().user()?.email).toBe('new@example.com')
    expect(auth().user()?.isAdmin).toBe(true)
    expect(auth().elevationExpiresAt()).toBe(deadline)
    expect(mockGetCurrentUser).toHaveBeenCalledOnce()
  })

  it('ignores PROFILE notifications for another accountKey and non-PROFILE domains', async () => {
    mockGetCurrentUser.mockResolvedValue({
      sessionReport: {
        user: {
          id: 'u1',
          username: 'alice',
          displayName: 'Alice',
          isAdmin: false,
        },
      },
    })
    const { auth } = renderWithAuthCapture()
    await untilTrue(() => !auth().loading())
    const accountKey = auth().storageAccount()!
    mockGetCurrentUser.mockClear()

    emitAccountStateChanged({
      accountKey: storageAccountFor(window.location.origin, 'u2'),
      domain: AccountStateDomain.PROFILE,
    })
    emitAccountStateChanged({
      accountKey,
      domain: AccountStateDomain.CREDENTIALS,
    })
    emitAccountStateChanged({
      accountKey,
      domain: AccountStateDomain.APPS,
    })
    emitAccountStateChanged({
      accountKey,
      domain: AccountStateDomain.ADMIN_SETTINGS,
    })

    await settle()
    expect(mockGetCurrentUser).not.toHaveBeenCalled()
  })
})
