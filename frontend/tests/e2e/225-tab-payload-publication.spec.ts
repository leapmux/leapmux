import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { deleteWorkspaceViaAPI } from './helpers/api'
import { withCleanup } from './helpers/cleanup'
import { openLocalDraft } from './helpers/localDraft'
import { tabById, treeRow, waitForWorkspaceReady } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { createGitRepo } from './helpers/worktree'
import { ensureWorkerOnline, restartWorker, stopWorker, processTest as test, waitForWorkerOffline } from './process-control-fixtures'

test('keeps an unpersisted file tab unpublished across Worker restart', async ({ page, separateHubWorker }) => {
  await ensureWorkerOnline(separateHubWorker)
  const repoDir = createGitRepo(separateHubWorker.dataDir, 'payload-publication')
  let workspaceId: string | undefined
  let hold = false
  let held = 0
  await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (browser) => {
    const server = browser.connectToServer()
    browser.onMessage((message) => {
      if (hold)
        held += 1
      else
        server.send(message)
    })
  })
  await withCleanup(async () => {
    const created = await showWorkspaceWithAgents(page, separateHubWorker, 'Payload publication', { workingDir: repoDir })
    workspaceId = created.workspaceId
    const agent = tabById(page, created.agentIds[0]!)
    const draft = await openLocalDraft(page, 'Local text during file publication')
    await agent.click()
    await expect(treeRow(page, 'README.md')).toBeVisible()
    hold = true
    await treeRow(page, 'README.md').click()
    await expect.poll(() => held).toBeGreaterThan(0)
    const files = page.locator('[data-testid="tab"][data-tab-type="file"]:visible')
    await expect(files).toHaveCount(0)
    await expect(draft).toHaveCount(1)
    await stopWorker(separateHubWorker)
    await waitForWorkerOffline(separateHubWorker)
    await restartWorker(separateHubWorker)
    await expect(files).toHaveCount(0)
    // The old channel lost the held request. Reload opens a new channel and
    // retries the real registration without replaying its obsolete ciphertext.
    hold = false
    await page.reload()
    await waitForWorkspaceReady(page)
    const secondDraft = await openLocalDraft(page, 'Local text after Worker restart')
    await agent.click()
    const tileId = await agent.locator('xpath=ancestor::*[@data-tile-id][1]').getAttribute('data-tile-id')
    await treeRow(page, 'README.md').click()
    await expect(files).toHaveCount(1)
    await expect(files.locator('xpath=ancestor::*[@data-tile-id][1]')).toHaveAttribute('data-tile-id', tileId!)
    await expect(secondDraft).toHaveCount(1)
    await expect(agent).toHaveCount(1)
    const publishedId = await files.getAttribute('data-tab-id')
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(files).toHaveAttribute('data-tab-id', publishedId!)
  }, async () => {
    hold = false
    await ensureWorkerOnline(separateHubWorker)
    if (workspaceId)
      await deleteWorkspaceViaAPI(separateHubWorker.hubUrl, separateHubWorker.adminToken, workspaceId)
  })
})
