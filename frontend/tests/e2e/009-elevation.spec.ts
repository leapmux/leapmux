/**
 * Session elevation ("sudo mode") through the real UI.
 *
 * The property under test is the ONE the window exists for and a single-use
 * proof did not have: prove a factor once, and every sensitive action for
 * the next two hours succeeds without another prompt. The unit tests pin the
 * predicate and the SQL clamp; only a browser can show that the prompt
 * appears where a user meets it and does not appear again.
 *
 * Every test signs up its OWN account. An elevation lasts two hours and the
 * fixture's admin session outlives the file, so sharing it would make each
 * test pass or fail on whether an earlier one happened to elevate -- and a
 * password change on the shared admin would break every later spec.
 */

import type { Locator } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { dropElevationViaAPI, elevateSessionViaAPI, hubRequest, listMyAPITokensViaAPI, loginViaAPI, signUpViaAPI } from './helpers/api'
import { openPreferencesAs } from './helpers/preferences'
import { answerElevationPrompt, elevationPrompt, openAccountSettings, openAppAs } from './helpers/ui'

const APP_HOME_URL_RE = /\/$/
const PASSWORD = 'password123'

/** A fresh account plus its session cookie, holding no elevation window. */
async function freshAccount(hubUrl: string, prefix: string): Promise<string> {
  const username = `${prefix}-${Date.now()}-${Math.floor(Math.random() * 100000)}`
  const cookie = await signUpViaAPI(hubUrl, username, PASSWORD, 'Elevation User', `${username}@test.local`)
  // A sign-up opens a five-minute window, so the hub would accept every
  // sensitive action below with no prompt at all. The cases here drive the
  // prompt, so they start with none.
  await dropElevationViaAPI(hubUrl, cookie)
  return cookie
}

/** Ask the Account panel `prefs` to change the password to `password`. The caller asserts the outcome. */
async function changePassword(prefs: Locator, password: string): Promise<void> {
  await prefs.getByLabel('New password').fill(password)
  await prefs.getByLabel('Confirm password').fill(password)
  await prefs.getByRole('button', { name: 'Change Password' }).click()
}

test.describe('session elevation', () => {
  test('prompts once, then covers a second sensitive action', async ({ page, leapmuxServer }) => {
    const cookie = await freshAccount(leapmuxServer.hubUrl, 'elev-once')
    await openAppAs(page, cookie)
    await expect(page).toHaveURL(APP_HOME_URL_RE)

    const prefs = await openAccountSettings(page)
    await changePassword(prefs, 'elevated-pass-1')

    // The hub refuses the un-elevated session and the client prompts. The
    // password field belongs to the PROMPT: the change-password form itself
    // no longer carries a current-password field at all.
    await expect(elevationPrompt(page)).toBeVisible()
    await expect(prefs.getByLabel('Current Password')).toHaveCount(0)
    await answerElevationPrompt(page, PASSWORD)

    await expect(prefs.getByText('Password changed.')).toBeVisible()

    // A SECOND sensitive action in the same window: no second prompt.
    await changePassword(prefs, 'elevated-pass-2')
    await expect(prefs.getByText('Password changed.')).toBeVisible()
    await expect(elevationPrompt(page)).toHaveCount(0)
  })

  test('reports the wrong password without granting the window', async ({ page, leapmuxServer }) => {
    const cookie = await freshAccount(leapmuxServer.hubUrl, 'elev-wrong')
    const prefs = await openPreferencesAs(page, cookie, 'account')
    await changePassword(prefs, 'should-not-apply')

    const verify = await answerElevationPrompt(page, 'definitely-not-the-password')

    // The prompt stays open with the refusal, and the queued action did not
    // run: a wrong factor must not admit the change it restricted.
    await expect(verify.getByRole('alert')).toBeVisible()
    await expect(verify).toBeVisible()
    await expect(prefs.getByText('Password changed.')).toHaveCount(0)
  })

  test('lists the connected apps without a prompt', async ({ page, leapmuxServer }) => {
    // Listing and disconnecting deliberately do NOT require elevation:
    // disconnecting only reduces access, and waiting is the attacker's gain.
    // The rule gets STRONGER with third-party apps, not weaker.
    const cookie = await freshAccount(leapmuxServer.hubUrl, 'elev-devices')
    expect(await listMyAPITokensViaAPI(leapmuxServer.hubUrl, cookie)).toEqual([])

    // Connected apps lives in the APPS section, not Account.
    const prefs = await openPreferencesAs(page, cookie, 'apps')
    await expect(prefs.getByTestId('connected-apps')).toBeVisible()
    await expect(prefs.getByText('No connected apps.', { exact: false })).toBeVisible()
    await expect(elevationPrompt(page)).toHaveCount(0)
  })

  // The owner of a lost laptop signs it out from another device. This only
  // reduces access, so it asks for no factor either, and it must end the other
  // session on the hub and not only its row on this page.
  test('signs out another session without a prompt', async ({ page, leapmuxServer }) => {
    const username = `elev-sessions-${Date.now()}`
    const cookie = await signUpViaAPI(leapmuxServer.hubUrl, username, PASSWORD, 'Sessions User', `${username}@test.local`)
    await dropElevationViaAPI(leapmuxServer.hubUrl, cookie)
    const laptop = await loginViaAPI(leapmuxServer.hubUrl, username, PASSWORD)
    const answers = async (session: string) =>
      (await hubRequest(leapmuxServer.hubUrl, 'AuthService/GetCurrentUser', {}, { cookie: session })).status
    expect(await answers(laptop)).toBe(200)

    const prefs = await openPreferencesAs(page, cookie, 'account')
    // The row mounts its editor when it comes into view.
    await prefs.locator('[data-setting-id="account.sessions"]').scrollIntoViewIfNeeded()
    const rows = prefs.getByTestId('account-sessions').locator('[data-testid^="account-session-"]')
    await expect(rows).toHaveCount(2)
    await expect(rows.first()).toContainText('This session')
    await expect(rows.first().getByRole('button')).toHaveCount(0)

    await rows.nth(1).getByRole('button', { name: 'Sign Out' }).click()
    const dialog = page.getByRole('dialog', { name: 'Sign out this session?' })
    await dialog.getByRole('button', { name: 'Sign Out' }).click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()

    await expect(dialog).toHaveCount(0)
    await expect(rows).toHaveCount(1)
    await expect(elevationPrompt(page)).toHaveCount(0)
    expect(await answers(laptop)).toBe(401)
    expect(await answers(cookie)).toBe(200)
  })

  // The window is ONE window across every sensitive action, not one per
  // action type. Two different kinds of change, one immediately after the
  // other, is the case that proves it: a per-action secret would ask twice.
  test('covers a second action of a different kind', async ({ page, leapmuxServer }) => {
    const cookie = await freshAccount(leapmuxServer.hubUrl, 'elev-cross')
    await openAppAs(page, cookie)
    await expect(page).toHaveURL(APP_HOME_URL_RE)

    const prefs = await openAccountSettings(page)
    await prefs.getByLabel('New email').fill('moved@test.local')
    await prefs.getByRole('button', { name: 'Change Email' }).click()

    // Moving the account email requires elevation: it receives the account-recovery
    // link, so a session alone must not move it.
    await answerElevationPrompt(page, PASSWORD)

    // Either branch is a success: the hub applies the change immediately or
    // sends a verification message, depending on the deployment's settings.
    await expect(prefs.getByText(/Email updated\.|Verification email sent\./)).toBeVisible()

    // A DIFFERENT kind of sensitive action, inside the same window.
    await changePassword(prefs, 'elevated-pass-x')
    await expect(prefs.getByText('Password changed.')).toBeVisible()
    await expect(elevationPrompt(page)).toHaveCount(0)
  })

  test('never prompts an already-elevated session', async ({ page, leapmuxServer }) => {
    const cookie = await freshAccount(leapmuxServer.hubUrl, 'elev-pre')
    // Elevate out of band, exactly as a prior action in the same window
    // would have.
    await elevateSessionViaAPI(leapmuxServer.hubUrl, cookie, PASSWORD)

    const prefs = await openPreferencesAs(page, cookie, 'account')
    await changePassword(prefs, 'rotated-pass-1')

    await expect(prefs.getByText('Password changed.')).toBeVisible()
    await expect(elevationPrompt(page)).toHaveCount(0)
  })
})

/**
 * The verified-session state, and the control that ends it.
 *
 * It sits at the TOP of every group whose rows the hub refuses without a
 * proven factor -- above them, because it is the thing that makes those rows
 * succeed without a prompt. It used to sit inside one account editor, half
 * way down the panel and under a Save button that was unrelated to it.
 */
test.describe('the verified-session state', () => {
  test('appears above the account rows once the user proves a factor', async ({ page, leapmuxServer }) => {
    const cookie = await freshAccount(leapmuxServer.hubUrl, 'elev-panel')
    await openAppAs(page, cookie)
    await expect(page).toHaveURL(APP_HOME_URL_RE)

    const prefs = await openAccountSettings(page)
    // Nothing proven yet.
    await expect(prefs.getByTestId('elevation-status')).toHaveCount(0)

    await changePassword(prefs, 'elevated-pass-panel')

    await answerElevationPrompt(page, PASSWORD)
    await expect(prefs.getByText('Password changed.')).toBeVisible()

    const status = prefs.getByTestId('elevation-status')
    await expect(status).toBeVisible()
    await expect(status).toContainText('This session is verified')

    // ABOVE the first account row, not somewhere inside the panel. The test
    // compares by document position, because "is visible" was true of the old
    // placement too.
    const panel = page.locator('#preferences-panel')
    const order = await panel.evaluate((el) => {
      const status = el.querySelector('[data-testid="elevation-status"]')
      const firstRow = el.querySelector('[data-setting-id]')
      if (!status || !firstRow)
        return 'missing'
      // Node.DOCUMENT_POSITION_FOLLOWING === 4.
      return (status.compareDocumentPosition(firstRow) & 4) !== 0
        ? 'before'
        : 'after'
    })
    expect(order).toBe('before')
  })

  test('ends the window on demand', async ({ page, leapmuxServer }) => {
    const cookie = await freshAccount(leapmuxServer.hubUrl, 'elev-drop')
    await elevateSessionViaAPI(leapmuxServer.hubUrl, cookie, PASSWORD)
    const prefs = await openPreferencesAs(page, cookie, 'account')
    await expect(prefs.getByTestId('elevation-status')).toBeVisible()
    await prefs.getByTestId('elevation-drop').click()
    await expect(prefs.getByTestId('elevation-status')).toHaveCount(0)

    // And the next sensitive action asks again, which is the whole point of
    // the control.
    await changePassword(prefs, 'after-drop-pass')
    await expect(elevationPrompt(page)).toBeVisible()
  })
})
