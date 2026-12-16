import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { withCleanup } from './helpers/cleanup'
import { databaseStores } from './helpers/storage'
import { gotoWorkspace, openWorkspace, tiles, waitForLayoutSave } from './helpers/ui'

/**
 * Same-profile sibling tabs bootstrap cleanly from unified Hub layout sync.
 *
 * ONE browser context, TWO pages: both tabs share IndexedDB and cookies
 * (including account-scoped local draft persistence in `KEY_DRAFT_TABS`), while
 * a separate browser context receives only the Hub-committed layout without
 * local drafts. Neither tab creates the retired `leapmux-crdt-state` checkpoint
 * database or sends an HLC resume cursor on `/ws/userevents`.
 */

/** Collect every `/ws/userevents` URL this page opens, from now on. */
function userEventsUrls(page: Page): string[] {
  const urls: string[] = []
  page.on('websocket', (ws) => {
    if (ws.url().includes('/ws/userevents'))
      urls.push(ws.url())
  })
  return urls
}

test.describe('same-profile sibling tab layout bootstrap', () => {
  test('a second tab in the same profile bootstraps Hub layout cleanly while drafts stay local to the profile', async ({ browser, leapmuxServer, emptyWorkspace }) => {
    const { hubUrl, adminToken } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId

    // One context for sibling tabs A & B (shared IndexedDB + cookies), plus a
    // second context simulating another device that must never see local drafts.
    const context = await browser.newContext({ baseURL: hubUrl })
    const remoteContext = await browser.newContext({ baseURL: hubUrl })
    await withCleanup(async () => {
      const pageA = await context.newPage()
      await gotoWorkspace(pageA, adminToken, wsId)
      await expect(tiles(pageA)).toHaveCount(1)
      const prompt = pageA.locator('[data-testid="launcher-editor"] .ProseMirror')
      await prompt.fill('local sibling text')
      await expect(pageA.getByTestId('draft-tab')).toHaveCount(1)
      const saved = waitForLayoutSave(pageA)
      await pageA.locator('[data-testid="split-horizontal"]').first().click()
      await expect(tiles(pageA)).toHaveCount(2)
      await saved

      // Remote device context: bootstraps the committed 2-tile layout from the
      // Hub without receiving pageA's local draft.
      const remotePage = await remoteContext.newPage()
      await gotoWorkspace(remotePage, adminToken, wsId)
      await expect(tiles(remotePage)).toHaveCount(2)
      await expect(remotePage.getByTestId('draft-tab')).toHaveCount(0)
      await expect(remotePage.getByText('local sibling text')).toHaveCount(0)

      // Tab B: same context (shared cookies and account-scoped IndexedDB).
      const pageB = await context.newPage()
      const urlsB = userEventsUrls(pageB)
      await openWorkspace(pageB, wsId)
      await expect(tiles(pageB)).toHaveCount(2)
      await expect(pageB.getByTestId('draft-tab')).toHaveCount(1)
      await expect(pageB.locator('[data-testid="launcher-editor"] .ProseMirror').filter({ visible: true }).first()).toHaveText('local sibling text')

      await expect.poll(() => urlsB.at(0) ?? '').toContain('/ws/userevents')
      expect(urlsB.at(0)).not.toContain('resume_after_hlc=')
      expect(await databaseStores(pageB, 'leapmux-crdt-state')).toBeNull()
      await expect(prompt.filter({ visible: true }).first()).toHaveText('local sibling text')

      // Tab A, Tab B, and remotePage stay converged across subsequent layout edits.
      await remotePage.locator('[data-testid="split-vertical"]').nth(1).click()
      await expect(tiles(remotePage)).toHaveCount(3)
      await expect(tiles(pageB)).toHaveCount(3)
      await expect(tiles(pageA)).toHaveCount(3)
    }, async () => {
      await remoteContext.close()
      await context.close()
    })
  })

  test('a tab opened after its sibling closed bootstraps the committed layout from the Hub', async ({ browser, leapmuxServer, emptyWorkspace }) => {
    const { hubUrl, adminToken } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId

    const context = await browser.newContext({ baseURL: hubUrl })
    await withCleanup(async () => {
      const pageA = await context.newPage()
      await gotoWorkspace(pageA, adminToken, wsId)
      await expect(tiles(pageA)).toHaveCount(1)
      const prompt = pageA.locator('[data-testid="launcher-editor"] .ProseMirror')
      await prompt.fill('local sibling text')
      await expect(pageA.getByTestId('draft-tab')).toHaveCount(1)
      const saved = waitForLayoutSave(pageA)
      await pageA.locator('[data-testid="split-horizontal"]').first().click()
      await expect(tiles(pageA)).toHaveCount(2)
      await saved
      await pageA.close()

      const pageC = await context.newPage()
      const urlsC = userEventsUrls(pageC)
      await openWorkspace(pageC, wsId)
      await expect(tiles(pageC)).toHaveCount(2)
      await expect(pageC.getByTestId('draft-tab')).toHaveCount(1)
      await expect(pageC.locator('[data-testid="launcher-editor"] .ProseMirror').filter({ visible: true }).first()).toHaveText('local sibling text')

      await expect.poll(() => urlsC.at(0) ?? '').toContain('/ws/userevents')
      expect(urlsC.at(0)).not.toContain('resume_after_hlc=')
      expect(await databaseStores(pageC, 'leapmux-crdt-state')).toBeNull()
    }, () => context.close())
  })
})
