import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { accountStorageKeyPrefix, KEY_KEY_PINS, KEY_WORKSPACE_MRU, parseStoredKey, PREFIX_EDITOR_DRAFT, storageAccountFor } from '../../src/lib/browserStorage'
import { test } from './fixtures'
import { freshAdminSessionViaAPI, TEST_ADMIN_PASSWORD, TEST_ADMIN_USERNAME } from './helpers/api'
import { storageKeys, waitForWorkerPin } from './helpers/storage'
import { appMenuTrigger, chooseLogOut, composerEditor, focusComposer, loginViaToken, logoutViaUI, openSettingsAt, openWorkspace, submitLoginForm, waitForEditorDraft } from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

/**
 * What a sign-out leaves in the browser.
 *
 * The unit tests cover each store, each race and each failure. Only a real browser joins the parts: the composer saves
 * its draft while the app unmounts, the deletion must come after that save, and the other tabs share one database.
 */

const DRAFT = 'an unsent message that only this browser holds'
const DELETED_MESSAGE = 'LeapMux deleted the data of your account from this browser.'

/** Sign in, open a new workspace with an agent, and leave an unsent message in its composer. */
async function leaveUnsentMessage(page: Page, server: Parameters<typeof createWorkspaceWithAgentsViaAPI>[0] & { adminUserId: string }, title: string) {
  const { workspaceId } = await createWorkspaceWithAgentsViaAPI(server, title)
  // A session of its own, because a sign-out ends the session and the suite shares the other one.
  await loginViaToken(page, await freshAdminSessionViaAPI(server.hubUrl))
  await openWorkspace(page, workspaceId)
  await focusComposer(page)
  await page.keyboard.type(DRAFT)
  await waitForEditorDraft(page, server.adminUserId, DRAFT)
  return workspaceId
}

async function signInAgain(page: Page) {
  await submitLoginForm(page, TEST_ADMIN_USERNAME, TEST_ADMIN_PASSWORD)
  await expect(appMenuTrigger(page)).toBeVisible()
}

/** The logical names that the browser stores for the administrator. */
async function storedNames(page: Page, server: { hubUrl: string, adminUserId: string }): Promise<string[]> {
  const prefix = accountStorageKeyPrefix(storageAccountFor(new URL(server.hubUrl).origin, server.adminUserId))
  return (await storageKeys(page))
    .filter(key => key.startsWith(prefix))
    .map(key => parseStoredKey(key)?.name ?? key)
}

test.describe('Data of the account at Log Out', () => {
  test('deletes an unsent message on request, and keeps the settings and the trusted keys', async ({ page, leapmuxServer }) => {
    const workspaceId = await leaveUnsentMessage(page, leapmuxServer, 'Log out and delete')
    await waitForWorkerPin(page, leapmuxServer, leapmuxServer.workerId)
    await expect.poll(async () => await storedNames(page, leapmuxServer)).toContain(KEY_WORKSPACE_MRU)

    await logoutViaUI(page, { deleteData: true })
    await expect(page.getByText(DELETED_MESSAGE)).toBeVisible()

    const left = await storedNames(page, leapmuxServer)
    expect(left).not.toContain(KEY_WORKSPACE_MRU)
    expect(left.filter(name => name.startsWith(PREFIX_EDITOR_DRAFT))).toEqual([])
    expect(left).toContain(KEY_KEY_PINS)

    await signInAgain(page)
    await openWorkspace(page, workspaceId)
    await focusComposer(page)
    await expect(composerEditor(page)).toHaveText('')
  })

  test('keeps an unsent message when the user only confirms', async ({ page, leapmuxServer }) => {
    const workspaceId = await leaveUnsentMessage(page, leapmuxServer, 'Log out and keep')

    await logoutViaUI(page)

    await signInAgain(page)
    await openWorkspace(page, workspaceId)
    await expect(composerEditor(page)).toContainText(DRAFT)
  })

  test('cancels without an effect', async ({ page, leapmuxServer }) => {
    await leaveUnsentMessage(page, leapmuxServer, 'Cancel log out')

    await chooseLogOut(page)
    const dialog = page.getByRole('dialog', { name: 'Log Out' })
    await dialog.getByTestId('log-out-delete-data').check()
    await dialog.getByRole('button', { name: 'Cancel' }).click()

    await expect(dialog).toBeHidden()
    await expect(composerEditor(page)).toContainText(DRAFT)
  })

  test('ends the account in a second tab, which cannot bring the data back', async ({ page, leapmuxServer }) => {
    const workspaceId = await leaveUnsentMessage(page, leapmuxServer, 'Log out with two tabs')
    const second = await page.context().newPage()
    try {
      await openWorkspace(second, workspaceId)
      await focusComposer(second)
      await second.keyboard.press('End')
      // The second tab holds an edit that it did not save when the first tab signs out.
      await second.keyboard.type(', edited in a second tab')

      await logoutViaUI(page, { deleteData: true })
      await expect(page.getByText(DELETED_MESSAGE)).toBeVisible()

      await expect(second.getByRole('button', { name: 'Sign In' })).toBeVisible()
      await second.close()
      expect((await storedNames(page, leapmuxServer)).filter(name => name.startsWith(PREFIX_EDITOR_DRAFT))).toEqual([])
    }
    finally {
      if (!second.isClosed())
        await second.close()
    }
  })

  test('remembers the choice for this device until the user changes it in Preferences', async ({ page, leapmuxServer }) => {
    await leaveUnsentMessage(page, leapmuxServer, 'Log out without a question')
    await logoutViaUI(page, { deleteData: true, dontAskAgain: true })
    await expect(page.getByText(DELETED_MESSAGE)).toBeVisible()

    // The setting survived the deletion, so the next sign-out asks nothing and deletes again.
    await signInAgain(page)
    await expect(page.getByText(DELETED_MESSAGE)).toHaveCount(0)
    let preferences = await openSettingsAt(page, 'advanced')
    await expect(preferences.getByRole('radio', { name: 'Delete the data' })).toBeChecked()
    await preferences.getByRole('button', { name: 'Close' }).click()
    await expect(preferences).toBeHidden()
    await chooseLogOut(page)
    await expect(page.getByRole('button', { name: 'Sign In' })).toBeVisible()
    await expect(page.getByRole('dialog', { name: 'Log Out' })).toHaveCount(0)
    await expect(page.getByText(DELETED_MESSAGE)).toBeVisible()

    await signInAgain(page)
    preferences = await openSettingsAt(page, 'advanced')
    await preferences.getByRole('radio', { name: 'Ask', exact: true }).click()
    await expect(preferences.getByRole('radio', { name: 'Ask', exact: true })).toBeChecked()
    await preferences.getByRole('button', { name: 'Close' }).click()
    await expect(preferences).toBeHidden()
    await chooseLogOut(page)
    await expect(page.getByRole('dialog', { name: 'Log Out' })).toBeVisible()
  })
})
