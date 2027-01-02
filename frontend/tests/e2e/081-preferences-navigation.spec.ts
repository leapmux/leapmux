import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { WS_USER_EVENTS_ROUTE } from '../../src/generated/contracts/wire'
import { test } from './fixtures'
import { createWorkspaceViaAPI, elevateSessionViaAPI, freshAdminSessionViaAPI, TEST_ADMIN_PASSWORD } from './helpers/api'
import { openPreferencesAs } from './helpers/preferences'
import { expandSidebarSection, expectDialogStaysOpen, gotoWorkspace, openAccountSettings, openAppAs, openSettingsAt, PLATFORM_MOD, preferencesView, sidebarSectionHeader, tabById, visibleLauncher, visibleOnly, workspaceRow } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

type PreferencesTestWindow = typeof window & {
  preferencesUserEventsSockets: WebSocket[]
}

/**
 * Record each user-events socket that the page opens. With `holdMessages`, the sockets open and stay
 * open, and the app receives none of their messages.
 */
function recordUserEventsSockets(page: Page, { holdMessages = false } = {}) {
  return page.addInitScript(({ route, holdMessages }) => {
    const sockets: WebSocket[] = []
    const testWindow = window as PreferencesTestWindow
    testWindow.preferencesUserEventsSockets = sockets
    window.WebSocket = class extends WebSocket {
      constructor(url: string | URL, protocols?: string | string[]) {
        super(url, protocols)
        if (new URL(this.url).pathname !== route)
          return
        sockets.push(this)
        // This listener is the first one of the socket, so it runs before each listener of the app.
        if (holdMessages)
          this.addEventListener('message', event => event.stopImmediatePropagation())
      }
    }
  }, { route: WS_USER_EVENTS_ROUTE, holdMessages })
}

async function captureUserEventsConnection(page: Page) {
  const originalSockets = await page.evaluateHandle(() => [...(window as PreferencesTestWindow).preferencesUserEventsSockets])
  expect(await originalSockets.evaluate(sockets => sockets.at(-1)?.readyState === WebSocket.OPEN)).toBe(true)

  return async () => {
    // Native readyState changes when close() is called, before a close
    // event can reach Playwright or a replacement can finish opening.
    expect(await originalSockets.evaluate(sockets => ({
      originalSocketOpen: sockets.at(-1)?.readyState === WebSocket.OPEN,
      newSocketCount: (window as PreferencesTestWindow).preferencesUserEventsSockets.length - sockets.length,
    })), 'the original user-events connection survives the refresh').toEqual({ originalSocketOpen: true, newSocketCount: 0 })
  }
}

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
    await expect(preferencesView(page)).toBeVisible()
  })

  test('keeps Preferences local and the workspace usable beside it', async ({ page, authenticatedEmptyWorkspace }) => {
    const row = workspaceRow(page, authenticatedEmptyWorkspace.workspaceId)
    const prefs = await openSettingsAt(page, 'appearance')
    await expect(page.getByTestId('preferences-tab')).toBeVisible()
    await expect(page.getByTestId('preferences-dialog')).toHaveCount(0)
    const launcher = visibleLauncher(page)
    await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
    await expect(launcher.getByRole('radio', { name: 'Terminal', exact: true })).toBeChecked()
    await expect(prefs).toBeVisible()
    await prefs.getByRole('button', { name: 'Maximize Preferences' }).click()
    await prefs.getByRole('button', { name: 'Show Beside Workspace' }).click()
    await prefs.getByLabel('Close', { exact: true }).click()
    await expect(prefs).toBeHidden()
    await expect(row).toBeVisible()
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

  // A repeated request replaces `?prefs=` even when the user selected another
  // section in the meantime. A private signal missed requests for the same value.
  test('returns to the requested section when asked for again while open', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'appearance')

    await dialog.getByTestId('preferences-nav-advanced').click()
    await expect(dialog.getByTestId('preferences-nav-advanced')).toHaveAttribute('aria-selected', 'true')

    // The shortcut opens Preferences on its first section, Account.
    await page.keyboard.press(`${PLATFORM_MOD}+Comma`)
    await expect(dialog.getByTestId('preferences-nav-account')).toHaveAttribute('aria-selected', 'true')
    await expect(dialog.getByTestId('preferences-nav-advanced')).toHaveAttribute('aria-selected', 'false')
  })

  // Without a specific category, Preferences selects the first section.
  test('opens on Account', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken)

    await expect(dialog.getByTestId('preferences-nav-account')).toHaveAttribute('aria-selected', 'true')
    await expect(dialog.locator('[data-setting-id="account.profile"]')).toBeVisible()
  })

  test('keeps the workspace mounted and connected when Account refreshes the session', async ({ page, leapmuxServer }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Preferences refresh', { agentCount: 2 })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, agentIds.length)
    const session = await freshAdminSessionViaAPI(hubUrl)
    const recorder = await recordUserEventsSockets(page)

    try {
      await gotoWorkspace(page, session, workspaceId)
      const expectOriginalConnection = await captureUserEventsConnection(page)
      const [originalWorkspaceRow, originalTabs] = await Promise.all([
        workspaceRow(page, workspaceId).elementHandle(),
        Promise.all(agentIds.map(async agentId => ({
          agentId,
          element: await visibleOnly(tabById(page, agentId)).elementHandle(),
        }))),
      ])

      // Verify the same session outside the page. The Account panel reads the
      // new deadline when it opens and displays the End now button.
      await elevateSessionViaAPI(hubUrl, session, TEST_ADMIN_PASSWORD)
      const dialog = await openAccountSettings(page)
      await expect(dialog.getByRole('button', { name: 'End Now' })).toBeVisible()

      await expectOriginalConnection()

      // A visibility check could pass after a reload inserts replacements.
      expect(await originalWorkspaceRow.evaluate(row => row.isConnected), 'the original sidebar row is still mounted').toBe(true)
      for (const { agentId, element } of originalTabs) {
        expect(await element.evaluate(tab => tab.isConnected), `the original tab ${agentId} is still mounted`).toBe(true)
      }
    }
    finally {
      await recorder.dispose()
    }
  })

  test('recovers failed sidebar lists when Account refreshes the session', async ({ page, leapmuxServer }) => {
    const { hubUrl, adminToken } = leapmuxServer
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Preferences list recovery')
    const session = await freshAdminSessionViaAPI(hubUrl)
    const listMethods = ['WorkspaceService/ListWorkspaces', 'SectionService/ListSections', 'WorkerManagementService/ListWorkers']
    // The first message of the socket carries the lists. Hold it, so that the app must read them itself.
    const recorder = await recordUserEventsSockets(page, { holdMessages: true })

    try {
      for (const method of listMethods) {
        await page.route(`**/leapmux.v1.${method}`, async (route) => {
          await route.fulfill({
            status: 503,
            contentType: 'application/json',
            body: JSON.stringify({ code: 'unavailable', message: `${method} injected failure` }),
          })
        })
      }

      // The warning for each list means that its loader recorded the error.
      await Promise.all([
        ...listMethods.map(method => page.waitForEvent('console', message => message.text().includes(`${method} injected failure`))),
        openAppAs(page, session),
      ])
      const expectOriginalConnection = await captureUserEventsConnection(page)
      await expect(workspaceRow(page, workspaceId)).toHaveCount(0)
      await Promise.all(listMethods.map(method => page.unroute(`**/leapmux.v1.${method}`)))

      await elevateSessionViaAPI(hubUrl, session, TEST_ADMIN_PASSWORD)
      const dialog = await openAccountSettings(page)
      await expect(dialog.getByRole('button', { name: 'End Now' })).toBeVisible()
      // The sidebar expands again when Preferences releases the space beside it.
      await dialog.getByLabel('Close').click()
      await expect(dialog).toBeHidden()
      await expect(workspaceRow(page, workspaceId)).toBeVisible()

      const workers = sidebarSectionHeader(page, 'workers')
      await expandSidebarSection(workers)
      await expect(workers.getByTestId('worker-name').filter({ hasText: /^Local$/ })).toBeVisible()
      await expectOriginalConnection()
    }
    finally {
      await recorder.dispose()
    }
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
  // consumes the key and lets only an empty query reach Preferences. A
  // global Escape binding used to run first and close the dialog either way,
  // so the search box never got the press it claimed.
  test('clears the search on Escape, and closes Preferences only once the query is empty', async ({ page, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'appearance')

    const search = dialog.getByTestId('preferences-search')
    await search.fill('volume')
    await expect(dialog.getByTestId('preferences-search-results')).toBeVisible()

    await search.press('Escape')
    await expect(search).toHaveValue('')
    // The fallback dialog can still be visible during its exit animation.
    await expectDialogStaysOpen(dialog, 'Escape closed Preferences instead of clearing the search')

    // An empty query blocks nothing, so the same key now reaches Preferences.
    await search.press('Escape')
    await expect(dialog).toBeHidden()
  })

  // The Desktop rows are hidden by `isDesktopApp()`, and the section is
  // supposed to disappear WITH them -- `occupiedNavGroups` drops a group whose
  // rows are all hidden. That chain is asserted in unit tests against the same
  // derivation that Preferences uses. This test checks the rendered result.
  //
  // A browser is the only environment this suite can produce: it never
  // launches the Tauri shell, and faking `__TAURI_INTERNALS__` would send the
  // app into its desktop launcher without Preferences. So the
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
