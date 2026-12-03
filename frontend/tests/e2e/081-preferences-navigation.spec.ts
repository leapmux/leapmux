import { expect } from '@playwright/test'
import { test } from './fixtures'
import { elevateSessionViaAPI, freshAdminSessionViaAPI, TEST_ADMIN_PASSWORD } from './helpers/api'
import { openPreferencesAs } from './helpers/preferences'
import { agentTabs, expectDialogStaysOpen, gotoWorkspace, openAppAs, openSettingsAt, PLATFORM_MOD, visibleOnly, workspaceRow } from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

test.describe('Preferences navigation', () => {
  test('opens via the menu and via Cmd/Ctrl+Comma', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    // Via the app menu.
    const dialog = await openSettingsAt(page)
    await expect(page.getByTestId('preferences-nav-appearance')).toBeVisible()
    await dialog.getByLabel('Close').click()
    await expect(dialog).not.toBeVisible()

    // Via the keyboard shortcut (the platform modifier + comma).
    await page.keyboard.press(`${PLATFORM_MOD}+Comma`)
    await expect(page.getByRole('dialog', { name: 'Preferences' })).toBeVisible()
  })

  test('walks categories through the tab list', async ({ page, leapmuxServer }) => {
    // The ADMINISTRATION categories load only in a session that holds a
    // current window, and the shared session's may have lapsed since the
    // suite elevated it.
    await elevateSessionViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, TEST_ADMIN_PASSWORD)
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'appearance')

    await dialog.getByTestId('preferences-nav-notifications').click()
    await expect(dialog.getByText('Turn-end sound', { exact: true })).toBeVisible()

    await dialog.getByTestId('preferences-nav-terminal').click()
    await expect(dialog.getByText('Terminal renderer')).toBeVisible()

    await dialog.getByTestId('preferences-nav-advanced').click()
    await expect(dialog.getByText('Debug logging')).toBeVisible()

    // Arrow keys move through the tab list (roving tabindex contract).
    // Advanced is the LAST user category, so the next tab is the first
    // ADMINISTRATION one for this admin session.
    await page.keyboard.press('ArrowDown')
    await expect(dialog.getByTestId('preferences-nav-admin-general')).toHaveAttribute('aria-selected', 'true')

    // ArrowUp from Appearance lands on APPS, and Apps on Account: the two
    // lead the list in that order, because Account holds the apps you
    // AUTHORIZED and Apps the ones you REGISTERED — the same errand one step
    // further out. Walking both steps is what pins the order rather than only
    // the head of the list.
    await dialog.getByTestId('preferences-nav-appearance').click()
    await page.keyboard.press('ArrowUp')
    await expect(dialog.getByTestId('preferences-nav-apps')).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('ArrowUp')
    await expect(dialog.getByTestId('preferences-nav-account')).toHaveAttribute('aria-selected', 'true')
  })

  // Every entry point asks for the same category, and the open state is the
  // ADDRESS now -- so a repeat request replaces the `?prefs=` value, and the
  // dialog follows it back to the requested section rather than staying on
  // whatever section the user walked to. It used to be a private signal, where
  // a repeat wrote the same value and notified nothing.
  test('returns to the requested section when asked for again while open', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'appearance')

    await dialog.getByTestId('preferences-nav-advanced').click()
    await expect(dialog.getByTestId('preferences-nav-advanced')).toHaveAttribute('aria-selected', 'true')

    // The shortcut asks for the dialog with no section, which selects the
    // first one -- Account.
    await page.keyboard.press(`${PLATFORM_MOD}+Comma`)
    await expect(dialog.getByTestId('preferences-nav-account')).toHaveAttribute('aria-selected', 'true')
    await expect(dialog.getByTestId('preferences-nav-advanced')).toHaveAttribute('aria-selected', 'false')
  })

  // Every entry point asks for the dialog and nothing more, so the section it
  // selects is the dialog's own default: the first one in the list.
  test('opens on Account', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken)

    await expect(dialog.getByTestId('preferences-nav-account')).toHaveAttribute('aria-selected', 'true')
    await expect(dialog.locator('[data-setting-id="account.profile"]')).toBeVisible()
  })

  test('keeps the sidebar and tabs mounted when Account refreshes the session', async ({ page, leapmuxServer }) => {
    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Preferences refresh', { agentCount: 2 })
    const session = await freshAdminSessionViaAPI(leapmuxServer.hubUrl)
    await gotoWorkspace(page, session, workspaceId)
    const tabs = visibleOnly(agentTabs(page))
    await expect(tabs).toHaveCount(2)
    const [originalWorkspaceRow, originalTabs] = await Promise.all([
      workspaceRow(page, workspaceId).elementHandle(),
      tabs.elementHandles(),
    ])

    // Verify the same session outside the page. The Account panel reads the
    // new deadline when it opens and displays the End now button.
    await elevateSessionViaAPI(leapmuxServer.hubUrl, session, TEST_ADMIN_PASSWORD)
    const dialog = await openSettingsAt(page)
    await expect(dialog.getByRole('button', { name: 'End now' })).toBeVisible()

    // The lists can reload before an ordinary visibility assertion runs.
    // Check the original nodes so that their replacements cannot pass.
    expect(await originalWorkspaceRow.evaluate(row => row.isConnected), 'the original sidebar row is still mounted').toBe(true)
    expect(await Promise.all(originalTabs.map(tab => tab.evaluate(element => element.isConnected))), 'both original tabs are still mounted').toEqual([true, true])
  })

  test('searching "volume" shows the two notifications rows with breadcrumbs', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'appearance')

    const search = dialog.getByTestId('preferences-search')
    await search.fill('volume')

    // The navigation hides during a search; the results panel replaces it.
    await expect(dialog.getByTestId('preferences-nav-appearance')).not.toBeVisible()
    await expect(dialog.getByTestId('preferences-search-results')).toBeVisible()

    // Turn-end sound (keyword match) and Turn-end volume (label match), each
    // with the Notifications breadcrumb.
    await expect(dialog.getByText('Notifications \u203A Turn-end sound')).toBeVisible()
    await expect(dialog.getByText('Notifications \u203A Turn-end volume')).toBeVisible()

    // Jumping to a hit clears the search and selects the category.
    await dialog.getByText('Notifications \u203A Turn-end volume').click()
    await expect(dialog.getByTestId('preferences-nav-notifications')).toBeVisible()
    await expect(dialog.getByText('Turn-end volume')).toBeVisible()
  })

  // Escape dismisses ONE layer, innermost first. The search box is the inner
  // one while it holds a query, and `PreferencesSearch` says so in code -- it
  // consumes the key and lets only an EMPTY query through to the dialog. A
  // global Escape binding used to run first and close the dialog either way,
  // so the search box never got the press it claimed.
  test('clears the search on Escape, and closes the dialog only once the query is empty', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'appearance')

    const search = dialog.getByTestId('preferences-search')
    await search.fill('volume')
    await expect(dialog.getByTestId('preferences-search-results')).toBeVisible()

    await search.press('Escape')
    await expect(search).toHaveValue('')
    // `Dialog` defers its unmount while its exit animation runs, so the check
    // reads the closing state itself, not only the visibility.
    await expectDialogStaysOpen(dialog, 'Escape closed the dialog instead of clearing the search')

    // An empty query blocks nothing, so the same key now reaches the dialog.
    await search.press('Escape')
    await expect(dialog).toBeHidden()
  })

  // The Desktop rows are hidden by `isDesktopApp()`, and the section is
  // supposed to disappear WITH them -- `occupiedNavGroups` drops a group whose
  // rows are all hidden. That chain is asserted in unit tests against the same
  // derivation the dialog renders; this pins it against the real dialog, which
  // is the one thing a unit test cannot do.
  //
  // A browser is the only environment this suite can produce: it never
  // launches the Tauri shell, and faking `__TAURI_INTERNALS__` would send the
  // app into its desktop launcher with no Preferences dialog at all. So the
  // POSITIVE case (the section appearing in the desktop app) is verified by
  // hand, and this covers the half that is reachable.
  test('shows no Desktop section, and no desktop rows in search, in a browser', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'appearance')

    await expect(dialog.getByTestId('preferences-nav-desktop')).toHaveCount(0)

    // The search index is built from the same filtered rows, so a row that
    // leaked into search but not the panel would surface here.
    //
    // Read the RESULT BUTTONS, not `data-setting-id`. A non-empty query
    // unmounts the whole `SettingsPanel` -- the only place that attribute is
    // rendered -- so a locator for it answers zero for every query, in every
    // environment, and would stay green with the `hidden` rules deleted. Each
    // result carries `Group › Label` as its accessible name instead.
    await dialog.getByTestId('preferences-search').fill('tray')
    const results = dialog.getByTestId('preferences-search-results')
    await expect(results).toBeVisible()
    await expect(results.getByRole('button', { name: /^Desktop ›/ })).toHaveCount(0)
  })
})
