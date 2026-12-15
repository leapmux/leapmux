import { Code, ConnectError } from '@connectrpc/connect'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { clearAccountStateBusForTest, emitAccountStateChanged } from '~/lib/sync/accountStateBus'

import { deferred } from '~/test-support/async'
import { AccountLinkedProviders } from './AccountLinkedProviders'

const mockUnlink = vi.fn()
const mockUser = vi.fn()
const mockRefreshProfile = vi.fn().mockResolvedValue(undefined)
const mockStorageAccount = vi.fn(() => storageAccountFor(TEST_HUB, 'user-1'))
// The adoption the surface opens before the write leaves. The order records when
// it opened relative to the RPC.
const callOrder: string[] = []
const mockAdopt = vi.fn<(user: unknown) => Promise<void>>(async () => {})
const mockOpenUserAdoption = vi.fn(() => {
  callOrder.push('open')
  return mockAdopt
})

vi.mock('~/api/clients', () => ({
  userClient: {
    unlinkOAuthProvider: (...args: unknown[]) => mockUnlink(...args),
  },
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    user: () => mockUser(),
    storageAccount: () => mockStorageAccount(),
    refreshProfile: mockRefreshProfile,
    openUserAdoption: mockOpenUserAdoption,
  }),
}))

const base = {
  id: 'user-1',
  username: 'alice',
  displayName: 'Alice',
  email: 'alice@example.com',
  emailVerified: true,
  passwordSet: true,
  passkeyCount: 0,
  oauthProviders: [] as { id: string, name: string, enabled: boolean }[],
}

describe('AccountLinkedProviders', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockUser.mockReturnValue(base)
    mockAdopt.mockImplementation(async () => {})
    callOrder.length = 0
    mockUnlink.mockResolvedValue({})
  })

  // The row used to vanish for an account with no link, which left the reader
  // unable to tell "I have none" from "this panel is broken".
  it('says so when the account signs in through no provider', async () => {
    render(() => <AccountLinkedProviders />)
    expect(await screen.findByText(/signs in with no identity provider/)).toBeInTheDocument()
  })

  it('detaches a linked provider', async () => {
    mockUser.mockReturnValue({
      ...base,
      oauthProviders: [
        { id: 'github-1', name: 'GitHub', enabled: true },
      ],
    })
    render(() => <AccountLinkedProviders />)
    expect(await screen.findByText('GitHub')).toBeInTheDocument()

    // A ConfirmButton: the first click arms it, the second detaches.
    fireEvent.click(screen.getByRole('button', { name: 'Unlink' }))
    fireEvent.click(screen.getByRole('button', { name: 'Unlink?' }))
    await vi.waitFor(() => {
      expect(mockUnlink).toHaveBeenCalledWith({ providerId: 'github-1' })
    })
  })

  // Opened before the request leaves, so a reply that lands after an identity
  // change re-reads the new identity instead of adopting this one.
  it('adopts the stored account through an adoption opened first', async () => {
    mockUser.mockReturnValue({
      ...base,
      oauthProviders: [
        { id: 'github-1', name: 'GitHub', enabled: true },
      ],
    })
    const stored = { ...base, oauthProviders: [] }
    mockUnlink.mockImplementation(async () => {
      callOrder.push('unlink')
      return { user: stored }
    })
    render(() => <AccountLinkedProviders />)
    fireEvent.click(await screen.findByRole('button', { name: 'Unlink' }))
    fireEvent.click(screen.getByRole('button', { name: 'Unlink?' }))

    await vi.waitFor(() => expect(mockAdopt).toHaveBeenCalledExactlyOnceWith(stored))
    expect(callOrder).toEqual(['open', 'unlink'])
  })

  // This panel still lists a link whose provider an administrator DISABLED,
  // and it stays detachable.
  //
  // Filtering it out was the regression: the list is the only feed for this
  // row, so the row vanished and the Unlink button with it -- while
  // UnlinkOAuthProvider's own last-login-method guard still counted the link,
  // leaving the owner holding a login method they could neither use nor
  // remove.
  it('lists a disabled provider so the owner can still detach it', async () => {
    mockUser.mockReturnValue({
      ...base,
      oauthProviders: [
        { id: 'github-1', name: 'GitHub', enabled: false },
      ],
    })
    render(() => <AccountLinkedProviders />)
    expect(await screen.findByText('GitHub')).toBeInTheDocument()

    // And it SAYS it is disabled. Listing it without that note makes it
    // indistinguishable from a working link, so the user tries to sign in with
    // it and every OAuth leg answers a bare 403 outside the app.
    expect(screen.getByTestId('linked-disabled-github-1')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Unlink' }))
    fireEvent.click(screen.getByRole('button', { name: 'Unlink?' }))
    await vi.waitFor(() => {
      expect(mockUnlink).toHaveBeenCalledWith({ providerId: 'github-1' })
    })
  })

  it('does not label an enabled provider as disabled', async () => {
    mockUser.mockReturnValue({
      ...base,
      oauthProviders: [
        { id: 'github-1', name: 'GitHub', enabled: true },
      ],
    })
    render(() => <AccountLinkedProviders />)
    expect(await screen.findByText('GitHub')).toBeInTheDocument()
    expect(screen.queryByTestId('linked-disabled-github-1')).not.toBeInTheDocument()
  })

  it('reports a refusal a prompt cannot fix instead of opening one', async () => {
    // FailedPrecondition WITHOUT the elevation marker: the last login method,
    // which no verification can admit. Opening the prompt here would
    // ask the user for a factor and then refuse them anyway.
    mockUser.mockReturnValue({
      ...base,
      oauthProviders: [
        { id: 'github-1', name: 'GitHub', enabled: true },
      ],
    })
    mockUnlink.mockRejectedValue(
      new ConnectError('cannot detach your only login method; set a password first', Code.FailedPrecondition),
    )

    render(() => <AccountLinkedProviders />)
    fireEvent.click(await screen.findByRole('button', { name: 'Unlink' }))
    fireEvent.click(screen.getByRole('button', { name: 'Unlink?' }))

    expect(await screen.findByText(/only login method/)).toBeInTheDocument()
    expect(screen.queryByTestId('elevate-password')).not.toBeInTheDocument()
    expect(mockUnlink).toHaveBeenCalledTimes(1)
  })

  // The control must stay disabled until the cached account is current. An
  // unawaited refresh re-enables it while the stale user still lists the
  // provider that the hub just detached, so a second click sends the same
  // request, the hub answers NotFound, and the panel reports a failure for an
  // operation that SUCCEEDED.
  it('keeps the control disabled until the cached account is current', async () => {
    mockUser.mockReturnValue({
      ...base,
      oauthProviders: [
        { id: 'github-1', name: 'GitHub', enabled: true },
      ],
    })
    const { promise, resolve } = deferred<void>()
    mockAdopt.mockReturnValue(promise)

    render(() => <AccountLinkedProviders />)
    const button = await screen.findByRole('button', { name: 'Unlink' })
    fireEvent.click(button)
    fireEvent.click(screen.getByRole('button', { name: 'Unlink?' }))

    await vi.waitFor(() => {
      expect(mockAdopt).toHaveBeenCalledTimes(1)
    })
    expect(screen.getByRole('button', { name: 'Unlinking...' })).toBeDisabled()

    resolve()
    await vi.waitFor(() => {
      expect(screen.getByRole('button', { name: 'Unlink' })).toBeEnabled()
    })
    expect(mockUnlink).toHaveBeenCalledTimes(1)
  })

  afterEach(() => {
    clearAccountStateBusForTest()
  })

  it('lists every link', async () => {
    mockUser.mockReturnValue({
      ...base,
      oauthProviders: [
        { id: 'github-1', name: 'GitHub', enabled: true },
        { id: 'oidc-1', name: 'Corp SSO', enabled: true },
      ],
    })
    render(() => <AccountLinkedProviders />)
    expect(await screen.findByText('GitHub')).toBeInTheDocument()
    expect(screen.getByText('Corp SSO')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Unlink' })).toHaveLength(2)
  })

  it('refreshes linked providers on AccountStateDomain.CREDENTIALS while mounted and stops after unmount', () => {
    const accountKey = storageAccountFor(TEST_HUB, 'user-1')
    const { unmount } = render(() => <AccountLinkedProviders />)

    emitAccountStateChanged({
      accountKey: storageAccountFor(TEST_HUB, 'other'),
      domain: AccountStateDomain.CREDENTIALS,
    })
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.APPS })
    expect(mockRefreshProfile).not.toHaveBeenCalled()

    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.CREDENTIALS })
    expect(mockRefreshProfile).toHaveBeenCalledTimes(1)

    unmount()
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.CREDENTIALS })
    expect(mockRefreshProfile).toHaveBeenCalledTimes(1)
  })
})
