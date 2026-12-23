import { Buffer } from 'node:buffer'
import { expect } from '@playwright/test'
import { ELEVATION_REQUIRED_HEADER } from '~/generated/contracts/headers'
import { test } from './fixtures'
import { deletePasskeyResponse, deletePasskeyViaAPI, dropElevationViaAPI, elevateSessionViaAPI, freshAdminSessionViaAPI, getCurrentUser, listPasskeysViaAPI, loginViaAPI, signUpViaAPI, TEST_ADMIN_PASSWORD } from './helpers/api'
import {
  answerElevationPrompt,
  elevationPrompt,
  loginViaUI,
  loginWithPasskeyViaUI,
  logoutViaUI,
  openAccountSettings,
  openAppAs,
  readSessionCookie,
  signUpWithPasskeyViaUI,
  submitPasskeyLoginForm,
} from './helpers/ui'
import {
  addPasskeyViaAPIInBrowser,
  deactivatePasskeyAuthViaAPIInBrowser,
  elevateWithPasskeyViaAPIInBrowser,
  enableVirtualAuthenticator,
  loginWithPasskeyViaAPIInBrowser,
  makePasskeysNonDiscoverable,
  replaceStoredPasskeys,
  signUpWithPasskeyViaAPIInBrowser,
  storedPasskeys,
} from './helpers/webauthn'

const APP_HOME_URL_RE = /\/$/

test.describe('Passkey authentication', () => {
  test('signs up with a passkey via the signup form and logs in again', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)

    const username = `passkey-${Date.now()}`
    const email = `${username}@test.local`
    await signUpWithPasskeyViaUI(page, username, email, 'Passkey User')
    await expect(page).toHaveURL(APP_HOME_URL_RE)

    await logoutViaUI(page)
    await loginWithPasskeyViaUI(page)
    await expect(page).toHaveURL(APP_HOME_URL_RE)
  })

  test('signs up with a passkey through the API and logs in with passkey', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)

    const username = `passkey-api-${Date.now()}`
    const email = `${username}@test.local`
    const cookie = await signUpWithPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, username, email, 'Passkey API')
    await openAppAs(page, cookie)
    await expect(page).toHaveURL(APP_HOME_URL_RE)

    await logoutViaUI(page)
    const loginCookie = await loginWithPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl)
    await openAppAs(page, loginCookie)
    await expect(page).toHaveURL(APP_HOME_URL_RE)
  })

  test('registers a discoverable passkey whose user handle is the account ID', async ({ page, leapmuxServer }) => {
    const authenticator = await enableVirtualAuthenticator(page)
    const username = `handle-${Date.now()}`
    const cookie = await signUpWithPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, username, `${username}@test.local`)

    const passkeys = await storedPasskeys(authenticator)
    expect(passkeys).toHaveLength(1)
    expect(passkeys[0]!.isResidentCredential).toBe(true)
    const userHandle = Buffer.from(passkeys[0]!.userHandle ?? '', 'base64').toString()
    expect(userHandle).toBe((await getCurrentUser(leapmuxServer.hubUrl, cookie)).id)
    expect(userHandle).not.toContain(username)
  })

  // The page asks for no username, so the passkey alone must select the account.
  test('signs in to the account of the passkey that the browser finds', async ({ page, leapmuxServer }) => {
    const authenticator = await enableVirtualAuthenticator(page)
    const accounts: Array<{ username: string, passkeys: Awaited<ReturnType<typeof storedPasskeys>> }> = []
    for (const name of ['first', 'second']) {
      await replaceStoredPasskeys(authenticator, [])
      const username = `${name}-${Date.now()}`
      await signUpWithPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, username, `${username}@test.local`)
      accounts.push({ username, passkeys: await storedPasskeys(authenticator) })
      await page.context().clearCookies()
    }

    for (const { username, passkeys } of accounts) {
      await replaceStoredPasskeys(authenticator, passkeys)
      await loginWithPasskeyViaUI(page)
      const cookie = await readSessionCookie(page, 'the passkey sign-in')
      expect((await getCurrentUser(leapmuxServer.hubUrl, cookie)).username).toBe(username)
      await logoutViaUI(page)
    }
  })

  test('says what to do when the browser has no passkey for the Hub', async ({ page }) => {
    await enableVirtualAuthenticator(page)
    await page.goto('/login')
    await submitPasskeyLoginForm(page)
    await expect(page.getByText(
      'You did not choose a passkey. If your browser did not offer yours, sign in another way, and add a passkey in Preferences → Account. If you have no other way, ask an administrator to reset your password.',
    )).toBeVisible()
    await expect(page.getByRole('button', { name: 'Sign In with Passkey' })).toBeVisible()
    await expect(page).toHaveURL(/\/login$/)
  })

  // The browser cannot offer such a passkey at the sign-in. Its owner must still be able to confirm with it, find out
  // what is wrong, and replace it.
  test('replaces a passkey that is not discoverable', async ({ page, leapmuxServer }) => {
    const authenticator = await enableVirtualAuthenticator(page)
    const username = `not-discoverable-${Date.now()}`
    const password = 'password123'
    const cookie = await signUpViaAPI(leapmuxServer.hubUrl, username, password, '', `${username}@test.local`)
    await openAppAs(page, cookie)
    await addPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, cookie, password)
    await makePasskeysNonDiscoverable(authenticator)

    // The step-up knows the account, so the hub gives the ID of the passkey to the browser.
    await dropElevationViaAPI(leapmuxServer.hubUrl, cookie)
    await elevateWithPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, cookie)

    await logoutViaUI(page)
    await submitPasskeyLoginForm(page)
    await expect(page.getByText('You did not choose a passkey.')).toBeVisible()

    await loginViaUI(page, username, password)
    const prefs = await openAccountSettings(page)
    const addPasskey = async () => {
      await prefs.getByRole('button', { name: 'Add Passkey' }).click()
      const dialog = page.getByRole('dialog', { name: 'Add Passkey' })
      await dialog.getByRole('button', { name: 'Continue' }).click()
      return dialog
    }
    const refused = await addPasskey()
    await expect(refused.getByText('This device or security key already has a passkey for your account. To create it again, remove that passkey first.')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(refused).toHaveCount(0)

    await prefs.getByRole('button', { name: 'Remove', exact: true }).click()
    const removal = page.getByRole('dialog', { name: 'Remove Passkey' })
    await removal.getByRole('button', { name: 'Remove Passkey' }).click()
    await removal.getByRole('button', { name: 'Confirm?' }).click()
    await expect(prefs.getByText('Passkey removed.')).toBeVisible()
    await addPasskey()
    await expect(prefs.getByText('Passkey added.')).toBeVisible()

    await page.context().clearCookies()
    await loginWithPasskeyViaUI(page)
    expect((await getCurrentUser(leapmuxServer.hubUrl, await readSessionCookie(page, 'the passkey sign-in'))).username).toBe(username)
  })

  test('adds a passkey to a password account and signs in with it', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)

    const username = `pw-passkey-${Date.now()}`
    const password = 'password123'
    const cookie = await signUpViaAPI(
      leapmuxServer.hubUrl,
      username,
      password,
      'Password User',
      `${username}@test.local`,
    )

    await openAppAs(page, cookie)
    await expect(page).toHaveURL(APP_HOME_URL_RE)

    await addPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, cookie, password)
    expect((await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)).length).toBeGreaterThan(0)

    await logoutViaUI(page)
    await loginWithPasskeyViaUI(page)
    await expect(page).toHaveURL(APP_HOME_URL_RE)
  })

  test('password login still works when both methods are registered', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)

    const username = `dual-${Date.now()}`
    const password = 'password123'
    const cookie = await signUpViaAPI(
      leapmuxServer.hubUrl,
      username,
      password,
      'Dual Login',
      `${username}@test.local`,
    )

    await openAppAs(page, cookie)
    await addPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, cookie, password)

    await logoutViaUI(page)
    await loginViaUI(page, username, password)
    await expect(page).toHaveURL(APP_HOME_URL_RE)
  })

  test('removes a passkey from a password account once the session is elevated', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)

    const username = `rm-passkey-${Date.now()}`
    const password = 'password123'
    const cookie = await signUpViaAPI(
      leapmuxServer.hubUrl,
      username,
      password,
      'Remove Passkey',
      `${username}@test.local`,
    )
    await openAppAs(page, cookie)
    await addPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, cookie, password)

    const before = await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)
    expect(before.length).toBeGreaterThan(0)

    // The add above already elevated this session, and the window covers
    // this second action -- one proven factor, several sensitive actions.
    await deletePasskeyViaAPI(leapmuxServer.hubUrl, cookie, before[0]!.id)
    expect(await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)).toHaveLength(0)
  })

  test('refuses passkey management on a session that did not prove a factor', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)

    const username = `unelevated-${Date.now()}`
    const password = 'password123'
    const cookie = await signUpViaAPI(
      leapmuxServer.hubUrl,
      username,
      password,
      'Unelevated',
      `${username}@test.local`,
    )
    await openAppAs(page, cookie)
    await addPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, cookie, password)
    const before = await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)
    expect(before.length).toBeGreaterThan(0)

    // A SECOND session for the same account: freshly signed in, then the
    // sign-in window dropped, so it holds no elevation at all. It must not be
    // able to delete the passkey.
    const freshCookie = await loginViaAPI(leapmuxServer.hubUrl, username, password)
    await dropElevationViaAPI(leapmuxServer.hubUrl, freshCookie)
    const refusal = await deletePasskeyResponse(leapmuxServer.hubUrl, freshCookie, before[0]!.id)
    expect(refusal.ok).toBe(false)
    // The MARKER, not the status. Both refusals the hub can give here are
    // FailedPrecondition -- this retryable one, and the permanent "this
    // credential can never elevate" answer a bearer gets -- so a status
    // assertion passes against either, including the wrong one.
    expect(refusal.headers.get(ELEVATION_REQUIRED_HEADER)).toBe('1')
    expect(await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)).toHaveLength(before.length)

    // With the session elevated, the same call succeeds.
    await elevateSessionViaAPI(leapmuxServer.hubUrl, freshCookie, password)
    await deletePasskeyViaAPI(leapmuxServer.hubUrl, freshCookie, before[0]!.id)
    expect(await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)).toHaveLength(before.length - 1)
  })

  test('deactivates passkey-only auth with a passkey step-up and a new password', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)

    const username = `deact-passkey-${Date.now()}`
    const email = `${username}@test.local`
    const newPassword = 'password123'
    const cookie = await signUpWithPasskeyViaAPIInBrowser(page, leapmuxServer.hubUrl, username, email, 'Deact User')
    expect((await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)).length).toBeGreaterThan(0)

    await deactivatePasskeyAuthViaAPIInBrowser(page, leapmuxServer.hubUrl, cookie, newPassword)
    expect(await listPasskeysViaAPI(leapmuxServer.hubUrl, cookie)).toHaveLength(0)

    await logoutViaUI(page)
    await loginViaUI(page, username, newPassword)
    await expect(page).toHaveURL(APP_HOME_URL_RE)
  })

  test('asks for a factor once, then covers the next action in the window', async ({ page, leapmuxServer }) => {
    await enableVirtualAuthenticator(page)
    // A FRESH admin session, never the worker-scoped `adminToken`: see
    // `freshAdminSessionViaAPI`. The shared cookie is elevated, so the prompt
    // under test would never show on it.
    const cookie = await freshAdminSessionViaAPI(leapmuxServer.hubUrl)
    await openAppAs(page, cookie)
    await expect(page).toHaveURL(APP_HOME_URL_RE)

    const prefs = await openAccountSettings(page)

    // The dialog opens on the click, and the prompt arrives when the hub
    // REFUSES the action behind it -- attempt, then prove, then retry.
    //
    // The panel used to pre-empt: it read the elevation itself and opened the
    // prompt before its own dialog, so no modal ever sat under another. That
    // was a per-surface opt-in around the transport's own mechanism, and the
    // next dialog to raise a restricted call had to copy its reasoning. The
    // prompt host owns the stacking now, so the pre-emption is gone and the
    // ordering guarantee moved into the layer that can hold it for every
    // surface.
    await prefs.getByRole('button', { name: 'Add Passkey' }).click()
    const addDialog = page.getByRole('dialog', { name: 'Add Passkey' })
    await expect(addDialog).toBeVisible()
    // The add dialog carries NO secret: the step-up belongs to the session.
    await expect(addDialog.getByLabel('Current password')).toHaveCount(0)
    await addDialog.getByRole('button', { name: 'Continue' }).click()

    // ONE prompt, on top, and the dialog beneath is inert for as long as it is
    // up -- which is what lets the two credential prompts arrive in the order a
    // person expects without either surface opting in.
    await expect(elevationPrompt(page)).toBeVisible()
    await expect(elevationPrompt(page)).toHaveCount(1)
    await expect(addDialog).toHaveAttribute('inert', '')
    await answerElevationPrompt(page, TEST_ADMIN_PASSWORD)

    // The refused action is retried for the caller, so the registration runs
    // with no second prompt and no second click.
    await expect(prefs.getByText('Passkey added.')).toBeVisible()
    await expect(elevationPrompt(page)).toHaveCount(0)

    // A SECOND sensitive action in the same window: no second prompt.
    await prefs.getByRole('button', { name: 'Rename' }).first().click()
    // `exact`, because the profile section's "Save Profile" also matches a
    // substring name and is disabled while the profile is unchanged.
    await prefs.getByRole('button', { name: 'Save', exact: true }).first().click()
    await expect(prefs.getByText('Passkey renamed.')).toBeVisible()
    await expect(elevationPrompt(page)).toHaveCount(0)
  })
})
