import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { storageAccountFor, storageAccountId, TEST_HUB } from '~/lib/browserStorage'
import { clearAccountStateBusForTest, emitAccountStateChanged } from '~/lib/sync/accountStateBus'

import { AccountSessions } from './AccountSessions'

const mockList = vi.fn()
const mockRevoke = vi.fn()
const mockRevokeOthers = vi.fn()

vi.mock('~/api/clients', () => ({
  userClient: {
    listMySessions: (...args: unknown[]) => mockList(...args),
    revokeMySession: (...args: unknown[]) => mockRevoke(...args),
    revokeMyOtherSessions: (...args: unknown[]) => mockRevokeOthers(...args),
  },
}))

const signedIn = new Date('2026-12-01T08:00:00Z')
const lastUsed = new Date('2026-12-20T09:30:00Z')
const ends = new Date('2026-12-27T09:30:00Z')

/** The browser that shows the page. */
const current = {
  id: 'sess-current',
  clientLabel: 'Chrome on macOS',
  userAgent: 'Mozilla/5.0 (Macintosh)',
  ipAddress: '198.51.100.4',
  createdAt: timestampFromDate(signedIn),
  lastActiveAt: timestampFromDate(lastUsed),
  expiresAt: timestampFromDate(ends),
  current: true,
}

/** The laptop that somebody lost. */
const laptop = {
  ...current,
  id: 'sess-laptop',
  clientLabel: 'LeapMux Desktop on alice@laptop',
  ipAddress: '203.0.113.7',
  current: false,
}

const phone = {
  ...current,
  id: 'sess-phone',
  clientLabel: 'Safari on iPhone',
  current: false,
}

/** Press the danger button of a dialog, which takes two clicks. */
async function confirmDialog(name: string, action: string): Promise<void> {
  const dialog = await screen.findByRole('dialog', { name })
  fireEvent.click(within(dialog).getByRole('button', { name: action }))
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Confirm?' }))
}

async function openSignOut(rowId: string): Promise<void> {
  const row = await screen.findByTestId(`account-session-${rowId}`)
  fireEvent.click(within(row).getByRole('button', { name: 'Sign Out' }))
}

describe('AccountSessions', () => {
  beforeEach(() => {
    HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
      this.open = true
    })
    HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
      this.open = false
    })
    vi.clearAllMocks()
    mockList.mockResolvedValue({
      sessions: [laptop, current, phone],
    })
    mockRevoke.mockResolvedValue({})
    mockRevokeOthers.mockResolvedValue({ revokedSessionCount: 2n })
  })

  afterEach(() => {
    clearAccountStateBusForTest()
  })

  it('states the client, the times and the address of a session', async () => {
    render(() => <AccountSessions />)
    const row = await screen.findByTestId('account-session-sess-laptop')
    expect(row).toHaveTextContent('LeapMux Desktop on alice@laptop')
    expect(row).toHaveTextContent(`Last used ${lastUsed.toLocaleString()}`)
    expect(row).toHaveTextContent(`Signed in ${signedIn.toLocaleString()}`)
    expect(row).toHaveTextContent(`Ends ${ends.toLocaleDateString()}`)
    expect(row).toHaveTextContent('203.0.113.7')
  })

  it('leaves out what the hub does not know', async () => {
    mockList.mockResolvedValue({
      sessions: [
        {
          ...laptop,
          ipAddress: '',
          createdAt: undefined,
          expiresAt: undefined,
        },
      ],
    })
    render(() => <AccountSessions />)
    const row = await screen.findByTestId('account-session-sess-laptop')
    expect(within(row).getByText(`Last used ${lastUsed.toLocaleString()}`)).toBeInTheDocument()
  })

  // The current session has no button here: "Log Out" in the menu ends it, and
  // that also clears the cookie.
  it('puts the current session first, marks it, and offers no sign-out for it', async () => {
    render(() => <AccountSessions />)
    const row = await screen.findByTestId('account-session-sess-current')
    expect(within(row).getByText('This session')).toBeInTheDocument()
    expect(within(row).queryByRole('button')).not.toBeInTheDocument()
    expect(screen.getAllByText('This session')).toHaveLength(1)

    const order = Array.from(
      screen.getByTestId('account-sessions').querySelectorAll('[data-testid^="account-session-"]'),
      element => element.getAttribute('data-testid'),
    )
    expect(order).toEqual(['account-session-sess-current', 'account-session-sess-laptop', 'account-session-sess-phone'])
  })

  it('signs out one session and keeps the others', async () => {
    render(() => <AccountSessions />)
    await openSignOut('sess-laptop')
    const dialog = await screen.findByRole('dialog', { name: 'Sign out this session?' })
    expect(dialog).toHaveTextContent('LeapMux Desktop on alice@laptop loses access to your account immediately.')
    expect(dialog).toHaveTextContent('also remove its passkey and change your password')
    expect(mockRevoke).not.toHaveBeenCalled()
    await confirmDialog('Sign out this session?', 'Sign Out')

    await vi.waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.queryByTestId('account-session-sess-laptop')).not.toBeInTheDocument()
    expect(mockRevoke).toHaveBeenCalledExactlyOnceWith({ id: 'sess-laptop' })
    expect(mockRevokeOthers).not.toHaveBeenCalled()
    expect(screen.getByTestId('account-session-sess-phone')).toBeInTheDocument()
    expect(screen.getByText('Signed out LeapMux Desktop on alice@laptop.')).toBeInTheDocument()
  })

  it('keeps a session when its sign-out fails', async () => {
    mockRevoke.mockRejectedValue(new Error('the hub refused'))
    render(() => <AccountSessions />)
    await openSignOut('sess-laptop')
    await confirmDialog('Sign out this session?', 'Sign Out')
    expect(await screen.findByText('the hub refused')).toBeInTheDocument()
    expect(screen.getByTestId('account-session-sess-laptop')).toBeInTheDocument()
  })

  // ONE call. A client loop would miss a session that signed in after the
  // listing, and it would report success after a partial failure.
  it('signs out all others in one call and keeps the current session', async () => {
    render(() => <AccountSessions />)
    fireEvent.click(await screen.findByRole('button', { name: 'Sign Out All Others' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign out all other sessions?' })
    expect(dialog).toHaveTextContent('All 2 other sessions lose access to your account immediately. This session stays signed in.')
    await confirmDialog('Sign out all other sessions?', 'Sign Out All Others')

    await vi.waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.queryByTestId('account-session-sess-laptop')).not.toBeInTheDocument()
    expect(mockRevokeOthers).toHaveBeenCalledExactlyOnceWith({})
    expect(mockRevoke).not.toHaveBeenCalled()
    expect(screen.queryByTestId('account-session-sess-phone')).not.toBeInTheDocument()
    expect(screen.getByTestId('account-session-sess-current')).toBeInTheDocument()
    expect(screen.getByText('Signed out 2 sessions.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign Out All Others' })).not.toBeInTheDocument()
  })

  it('keeps every session when the sign-out of all others fails', async () => {
    mockRevokeOthers.mockRejectedValue(new Error('the hub refused'))
    render(() => <AccountSessions />)
    fireEvent.click(await screen.findByRole('button', { name: 'Sign Out All Others' }))
    await confirmDialog('Sign out all other sessions?', 'Sign Out All Others')
    expect(await screen.findByText('the hub refused')).toBeInTheDocument()
    expect(screen.getByTestId('account-session-sess-laptop')).toBeInTheDocument()
    expect(screen.getByTestId('account-session-sess-phone')).toBeInTheDocument()
  })

  it('offers no sign-out of others when there are none', async () => {
    mockList.mockResolvedValue({
      sessions: [current],
    })
    render(() => <AccountSessions />)
    await screen.findByTestId('account-session-sess-current')
    expect(screen.queryByRole('button', { name: 'Sign Out All Others' })).not.toBeInTheDocument()
  })

  describe('in the local window of a solo hub', () => {
    // LeapMux Desktop reaches a solo hub without a sign-in, so it holds no
    // session. A phone that signed in over the network does.
    it('lists the browsers that signed in, without a current session', async () => {
      mockList.mockResolvedValue({
        sessions: [phone],
      })
      render(() => <AccountSessions />)
      await screen.findByTestId('account-session-sess-phone')
      expect(screen.queryByText('This session')).not.toBeInTheDocument()

      fireEvent.click(screen.getByRole('button', { name: 'Sign Out All Others' }))
      const dialog = await screen.findByRole('dialog', { name: 'Sign out all other sessions?' })
      expect(dialog).toHaveTextContent('The other session loses access to your account immediately.')
      expect(dialog).not.toHaveTextContent('This session stays signed in')
    })

    it('says why the list is empty', async () => {
      mockList.mockResolvedValue({ sessions: [] })
      render(() => <AccountSessions />)
      expect(await screen.findByText(/No browser is signed in\. This window needs no sign-in/)).toBeInTheDocument()
    })
  })

  it('reads every page, so a session past the first can be signed out', async () => {
    mockList
      .mockResolvedValueOnce({
        sessions: [current],
        page: { nextCursor: 'page-2' },
      })
      .mockResolvedValueOnce({
        sessions: [laptop],
        page: { nextCursor: '' },
      })
    render(() => <AccountSessions />)
    expect(await screen.findByTestId('account-session-sess-laptop')).toBeInTheDocument()
    expect(mockList).toHaveBeenNthCalledWith(2, {
      page: { cursor: 'page-2', limit: 500 },
    })
  })

  // "No browser is signed in" is the worst answer to somebody who looks for a
  // stolen session when the truth is that the hub did not reply.
  it('does not claim that nothing is signed in when the load failed', async () => {
    mockList.mockRejectedValue(new Error('the hub is unreachable'))
    render(() => <AccountSessions />)
    expect(await screen.findByText('the hub is unreachable')).toBeInTheDocument()
    expect(screen.queryByText(/No browser is signed in/)).not.toBeInTheDocument()
  })

  it('refetches on a credentials event of this account, and stops after unmount', async () => {
    const accountKey = storageAccountId()!
    const { unmount } = render(() => <AccountSessions />)
    await screen.findByTestId('account-session-sess-laptop')
    mockList.mockClear()

    emitAccountStateChanged({
      accountKey: storageAccountFor(TEST_HUB, 'other-user'),
      domain: AccountStateDomain.CREDENTIALS,
    })
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.PROFILE })
    expect(mockList).not.toHaveBeenCalled()

    mockList.mockResolvedValue({
      sessions: [current],
    })
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.CREDENTIALS })
    await vi.waitFor(() => {
      expect(screen.queryByTestId('account-session-sess-laptop')).not.toBeInTheDocument()
    })
    expect(mockList).toHaveBeenCalledTimes(1)

    unmount()
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.CREDENTIALS })
    expect(mockList).toHaveBeenCalledTimes(1)
  })
})
