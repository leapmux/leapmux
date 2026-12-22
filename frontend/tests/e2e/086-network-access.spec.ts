import type { SoloServerFixtures } from './helpers/solo'
import { connect } from 'node:net'
import { expect } from '@playwright/test'
import { test as base } from './fixtures'
import { elevateSessionViaAPI, TEST_ADMIN_PASSWORD } from './helpers/api'
import { findFreePort } from './helpers/server'
import { completeSoloPasswordSetup, signInToSoloViaUI, SOLO_PASSWORD, soloServerFixtures } from './helpers/solo'
import { logoutViaUI, openAppAs, openSettingsAt, readSessionCookie } from './helpers/ui'

const test = base.extend<SoloServerFixtures>(soloServerFixtures)

/**
 * Whether an address ACCEPTS a TCP connection.
 *
 * A raw connect, never an HTTP client. Closing a listener stops it accepting
 * and leaves every connection it already accepted open -- which is right, and
 * which makes a POOLED connection answer long after the address stopped
 * serving. Playwright's request contexts share a pool, so an HTTP probe could
 * never observe a removal; accepting is also the exact property the listener
 * controls.
 */
async function accepts(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const socket = connect({ host: '127.0.0.1', port })
    const done = (answer: boolean) => {
      socket.destroy()
      resolve(answer)
    }
    socket.setTimeout(2000)
    socket.once('connect', () => done(true))
    socket.once('error', () => done(false))
    socket.once('timeout', () => done(false))
  })
}

/**
 * The Network Access panel, on a real `leapmux solo` hub.
 *
 * A solo instance of its own, not the shared `leapmux dev` fixture. The
 * additional listen-address row exists only in solo mode. The trusted-proxy
 * row also appears in hub and dev modes.
 */
test.describe('Network Access', () => {
  test('publishes an address, then asks every address for the password', async ({ page, soloServer: solo }) => {
    await page.goto(`${solo.hubUrl}/`)
    await completeSoloPasswordSetup(page)
    // The Administration section loads only in a session that holds a current
    // window (E9).
    await elevateSessionViaAPI(solo.hubUrl, await readSessionCookie(page, 'the network access panel'), SOLO_PASSWORD)

    const dialog = await openSettingsAt(page, 'admin-network')
    const row = dialog.locator('[data-setting-id="extra_listen_addresses"]')
    await expect(row).toBeVisible()

    // -listen is reported read-only: it is a command-line option, never a
    // setting, and the panel adds addresses BESIDE it.
    await expect(row.getByText(solo.listen)).toBeVisible()
    await expect(row.getByText('from -listen')).toBeVisible()

    // A SECOND port, beside the one the hub already serves on. The row
    // defaults to every interface, which is what makes the hub reachable from
    // another machine -- and therefore what demands the password.
    const port = await findFreePort()
    await row.getByRole('button', { name: '+ Add Address' }).click()
    await row.getByLabel('Port').fill(String(port))

    await expect(row.getByRole('button', { name: 'Apply' })).toBeEnabled()

    await row.getByRole('button', { name: 'Apply' }).click()
    await expect(row.getByText('Network access updated.')).toBeVisible()

    // The hub answers on the new address straight away -- no restart.
    expect(await accepts(port)).toBe(true)

    // The panel offers no password field: `completeSoloPasswordSetup` stored one, and
    // the session it returned is what carried this Apply. A panel that still
    // asked for a first password would mean the setup reply never reached it.
    await expect(row.getByText(/Change it in Account → Password/)).toBeVisible()

    // Account → Password is where it changes from here. It is the one Account
    // row solo keeps; its neighbours stay hidden, because solo refuses the
    // RPCs behind them. Setting the FIRST password there is 194's case.
    const account = await openSettingsAt(page, 'account')
    await expect(account.locator('[data-setting-id="account.password"]')).toBeVisible()
    await expect(account.locator('[data-setting-id="account.profile"]')).toHaveCount(0)
    await expect(account.locator('[data-setting-id="account.passkeys"]')).toHaveCount(0)

    // And the rule is armed: a browser with NO session lands on the sign-in
    // form even at the -listen address, which is loopback. Loopback buys no
    // exemption once the account holds a password. The helper also requires
    // the fixed username: a solo hub has exactly one account.
    await signInToSoloViaUI(page)

    // The session can be ended. This browser holds a real TCP session, and the
    // user must be able to sign out again.
    //
    // The dialog is closed first because it is addressable -- its open state
    // lives in `?prefs=` -- so the reload above brought it back over the app
    // menu that carries the item.
    await dialog.getByRole('button', { name: 'Close' }).click()
    await expect(dialog).toBeHidden()
    await logoutViaUI(page)
  })

  test('removes an address and stops answering there', async ({ page, soloServer: solo }) => {
    await page.goto(`${solo.hubUrl}/`)
    await completeSoloPasswordSetup(page)
    // The Administration section loads only in a session that holds a current
    // window (E9).
    await elevateSessionViaAPI(solo.hubUrl, await readSessionCookie(page, 'the network access panel'), SOLO_PASSWORD)
    const dialog = await openSettingsAt(page, 'admin-network')
    const row = dialog.locator('[data-setting-id="extra_listen_addresses"]')

    const port = await findFreePort()
    await row.getByRole('button', { name: '+ Add Address' }).click()
    await row.getByLabel('Port').fill(String(port))
    await row.getByRole('button', { name: 'Apply' }).click()
    await expect(row.getByText('Network access updated.')).toBeVisible()
    expect(await accepts(port)).toBe(true)

    // Remove it and apply again. The OUTCOME is the assertion -- the status
    // line already reads "updated" from the first apply, so re-reading it
    // would pass whether or not this second one ran.
    await row.getByRole('button', { name: /^Remove / }).click()
    await expect(row.getByTestId('network-address-row')).toHaveCount(0)
    await row.getByRole('button', { name: 'Apply' }).click()
    // The panel reports its own outcome on the STATUS LINE -- `apply` calls
    // `props.binding.set` directly, so the row's `setting-error-*` slot can
    // never fill for it -- and a refused write leaves the failure text there
    // instead of the success. Asserting the success is what waits for the
    // second write to land at all.
    await expect(row.getByText('Network access updated.')).toBeVisible()
    await expect(row.getByText(/Failed to apply/)).toBeHidden()
    await expect(async () => {
      expect(await accepts(port)).toBe(false)
    }).toPass()

    // And the -listen address is never dropped, whatever the list says: Apply
    // merges it back in every time.
    expect(await accepts(Number(solo.listen.split(':').pop()))).toBe(true)
  })

  test('stores trusted proxy providers symbolically', async ({ page, soloServer: solo }) => {
    await page.goto(`${solo.hubUrl}/`)
    await completeSoloPasswordSetup(page)
    // The Administration section loads only in a session that holds a current
    // window (E9).
    await elevateSessionViaAPI(solo.hubUrl, await readSessionCookie(page, 'the network access panel'), SOLO_PASSWORD)
    const dialog = await openSettingsAt(page, 'admin-network')
    const row = dialog.locator('[data-setting-id="trusted_proxy_ranges"]')

    await expect(row).toBeVisible()
    await expect(row.getByRole('alert')).toContainText('shared provider infrastructure')
    await row.getByRole('button', { name: /^Add/ }).click()
    // A checkable item, not a plain one: the menu reports which providers the
    // list already holds, and refuses a second copy of one.
    await page.getByRole('menuitemcheckbox', { name: /AWS CloudFront/ }).click()
    await expect(row.getByLabel('Trusted proxy selector')).toHaveValue('cloudfront')
    // The change can end a session, and the row says so before the click.
    const signOutWarning = row.getByTestId('trusted-proxy-sign-out-warning')
    await expect(signOutWarning).toContainText('must sign in again, if that proxy reports HTTPS')
    await row.getByRole('button', { name: 'Apply' }).click()
    await expect(row.getByText('Trusted reverse proxies updated.')).toBeVisible()
    await expect(signOutWarning).toBeHidden()

    await dialog.getByRole('button', { name: 'Close' }).click()
    await expect(dialog).toBeHidden()
    const reopened = await openSettingsAt(page, 'admin-network')
    await expect(reopened.locator('[data-setting-id="trusted_proxy_ranges"]')
      .getByLabel('Trusted proxy selector')).toHaveValue('cloudfront')
  })

  // Two -listen requests: the primary `127.0.0.1:0` and the empty-port spelling
  // `127.0.0.1:`, which net.Listen reads as port zero. The two resolve to
  // distinct ports, so the state file carries two TCP addresses and the panel
  // previews the merge for the secondary address.
  test.describe('with a secondary -listen bind', () => {
    test.use({ soloExtraListen: '127.0.0.1:' })

    test('merges the secondary listener into a wildcard and keeps the local URL visible', async ({ page, soloServer: solo }) => {
      expect(solo.tcp.length, 'the startup state file carries two TCP addresses').toBe(2)
      const secondaryTcp = solo.tcp[1]!
      const secondaryPort = secondaryTcp.slice(secondaryTcp.lastIndexOf(':') + 1)
      expect(secondaryPort, 'the secondary bind resolved to a port').toMatch(/^\d+$/)
      const wildcardTcp = `*:${secondaryPort}`
      const localUrl = solo.local[0]
      expect(localUrl, 'the startup state file carries a local IPC endpoint').toBeTruthy()

      await page.goto(`${solo.hubUrl}/`)
      await completeSoloPasswordSetup(page)
      const dialog = await openSettingsAt(page, 'admin-network')
      const row = dialog.locator('[data-setting-id="extra_listen_addresses"]')
      await expect(row).toBeVisible()

      // Both base addresses are listed read-only.
      await expect(row.getByText(solo.tcp[0]!, { exact: true })).toBeVisible()
      await expect(row.getByText(secondaryTcp, { exact: true })).toBeVisible()

      await row.getByRole('button', { name: '+ Add Address' }).click()
      await row.getByLabel('Port').fill(secondaryPort)
      await expect(row.getByText(`${secondaryTcp} merges into ${wildcardTcp}.`)).toBeVisible()

      await expect(row.getByText('Local access')).toBeVisible()
      await expect(row.getByText(localUrl!, { exact: true })).toBeVisible()

      await row.getByRole('button', { name: 'Apply' }).click()
      await expect(row.getByText('Network access updated.')).toBeVisible()

      const wildcardListener = row.getByRole('listitem').filter({
        has: page.getByText(wildcardTcp, { exact: true }),
      })
      await expect(wildcardListener.getByText('from -listen, merged', { exact: true })).toBeVisible()
      await expect(row.getByText(secondaryTcp, { exact: true })).toHaveCount(0)
      expect(await accepts(Number(secondaryPort))).toBe(true)
      await expect(row.getByText(localUrl!, { exact: true })).toBeVisible()
    })
  })
})

/**
 * The same section on a hub that is NOT solo, which is the half the solo
 * instance above cannot show.
 *
 * The listen-address row is solo-only, so here the category holds the
 * trusted-proxy row alone — and the navigation section has to survive on that
 * one row. `occupiedNavGroups` decides it, and a unit test states the rule
 * against rows a test wrote; this states it against the rows the hub sends.
 */
test.describe('Network access outside solo mode', () => {
  test('keeps the section for the trusted-proxy row when the listen row is hidden', async ({ page, leapmuxServer }) => {
    // Elevate before the app reads the shared session's deadline. The
    // suite's elevation may already have expired.
    await elevateSessionViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, TEST_ADMIN_PASSWORD)
    await openAppAs(page, leapmuxServer.adminToken)

    const dialog = await openSettingsAt(page, 'admin-network')
    await expect(dialog.getByTestId('preferences-nav-admin-network')).toBeVisible()

    const proxies = dialog.locator('[data-setting-id="trusted_proxy_ranges"]')
    await expect(proxies).toBeVisible()
    await expect(dialog.locator('[data-setting-id="extra_listen_addresses"]')).toHaveCount(0)

    // The row works here, not merely renders: dev mode reaches the same
    // setting through the same binding.
    await proxies.getByRole('button', { name: /^Add/ }).click()
    await page.getByRole('menuitemcheckbox', { name: /Cloudflare/ }).click()
    await proxies.getByRole('button', { name: 'Apply' }).click()
    await expect(proxies.getByText('Trusted reverse proxies updated.')).toBeVisible()
    await expect(proxies.getByLabel('Trusted proxy selector')).toHaveValue('cloudflare')
  })
})
