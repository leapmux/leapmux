import type { SoloServerFixtures } from './helpers/solo'
import { expect } from '@playwright/test'
import { test as base } from './fixtures'
import { fillSoloPasswordSetup, signInToSoloViaUI, soloServerFixtures } from './helpers/solo'
import { openSettingsAt } from './helpers/ui'

const test = base.extend<SoloServerFixtures>(soloServerFixtures)

/**
 * Preferences → Account → Password, on a real `leapmux solo` hub.
 *
 * A solo instance of its own, not the shared `leapmux dev` fixture: this is
 * the account state only solo produces -- one account, reachable with no
 * credentials, holding no password at all. Dev mode has a real password from
 * the first request.
 *
 * Solo keeps this row and Sessions, because it does not refuse the RPCs behind
 * them. Their four neighbours stay hidden: solo
 * offers no sign-up, no passkey, no recovery and no provider link.
 */
test.describe('Account password in solo mode', () => {
  test('sets the first password, then signs in with it', async ({ page, soloServer: solo }) => {
    await page.goto(`${solo.hubUrl}/`)

    // The GATE, not Preferences. A solo hub reached over TCP holds the whole
    // app behind this setup page until the account has a password, so there is
    // no app menu to open yet -- the test used to look for one and time out.
    // This page IS the first-password flow for a TCP caller.
    await expect(page.getByRole('heading', { name: 'Set a Password to Continue' })).toBeVisible()
    // It states what the first password arms, because it reaches every address
    // rather than this account alone.
    await expect(page.getByText(/Every TCP address asks for the password after setup/)).toBeVisible()

    const gateSubmit = page.getByRole('button', { name: 'Set Password' })
    await expect(gateSubmit).toBeDisabled()
    await fillSoloPasswordSetup(page)
    await expect(gateSubmit).toBeEnabled()
    await gateSubmit.click()

    // The app loads once the password exists, and Account then offers the OTHER
    // operation. Its four neighbours stay hidden: solo offers no sign-up, no
    // passkey, no recovery and no provider link.
    const dialog = await openSettingsAt(page, 'account')
    const row = dialog.locator('[data-setting-id="account.password"]')
    await expect(row).toBeVisible()
    await expect(dialog.locator('[data-setting-id="account.profile"]')).toHaveCount(0)
    await expect(dialog.locator('[data-setting-id="account.passkeys"]')).toHaveCount(0)
    await expect(dialog.locator('[data-setting-id="account.linkedProviders"]')).toHaveCount(0)

    await expect(row.getByRole('button', { name: 'Change Password' })).toBeVisible()
    // The warning goes with the gate: replacing a password arms nothing further.
    await expect(row.getByText(/asks every network address for a sign-in as “solo”/)).toBeHidden()

    // This browser came over TCP, so it holds a session now, and Sessions lists
    // it. The row mounts its editor when it comes into view.
    const sessions = dialog.locator('[data-setting-id="account.sessions"]')
    await sessions.scrollIntoViewIfNeeded()
    await expect(sessions.getByText('This session')).toBeVisible()

    // The snapshot is re-read too: Network access asks for a first password
    // beside the addresses it guards, and it must stop asking now. Applying an
    // address there would otherwise replace the password just stored.
    const network = await openSettingsAt(page, 'admin-network')
    const addresses = network.locator('[data-setting-id="extra_listen_addresses"]')
    await expect(addresses.getByText(/Change it in Account → Password/)).toBeVisible()
    await expect(addresses.getByLabel('New password')).toHaveCount(0)

    // And the password SIGNS IN. Storing it is what started demanding one. The
    // helper drops the session that the reply handed this browser first.
    await signInToSoloViaUI(page)
  })
})
