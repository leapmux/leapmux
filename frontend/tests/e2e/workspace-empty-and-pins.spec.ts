import type { Locator } from '@playwright/test'
import { readFileSync, renameSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { callHub, createWorkspaceViaAPI, deleteWorkspaceViaAPI, elevateSessionViaAPI, listWorkersViaAPI, loginViaAPI, openAgentViaAPI, TEST_NEWUSER_PASSWORD, trackCreatedWorkspaces } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { boxCenter } from './helpers/drag'
import { withExtraClients } from './helpers/multiClient'
import { withNativeWorker } from './helpers/nativeWorker'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { PHONE_METRICS } from './helpers/touch'
import { activeWorkspaceId, archiveWorkspaceViaUI, branchGroupRow, clickBranchMenuItem, clickWorkspaceMenuItem, createEmptyWorkspace, directoryGroupRow, expandSidebarSection, expandWorkspaceRow, expectPlacePinned, expectPrimaryDirectory, expectSidebarBadgeAtRight, expectSidebarBadgeOverlay, gotoWorkspace, loginViaToken, openAppAs, openWorkspace, PLATFORM_MOD, selectWorkspace, setWorkingDir, sidebarLeafIds, sidebarLeaves, sidebarSectionHeader, stableBox, tabById, visibleLauncher, waitForActiveTabContext, waitForWorker, waitForWorkspaceReady, workspaceChildren, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { createUserEventsHold } from './helpers/userEventsHold'
import { closeNativeAgentAndWait } from './helpers/workerTabs'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { createGitRepo, git, initGitRepo } from './helpers/worktree'
import { ensureWorkerOnline, processTest, restartWorker, stopWorker, waitForWorkerOffline } from './process-control-fixtures'

test('retries the confirmed workspace request while its first layout is delayed', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken: cookie, dataDir } = leapmuxServer
  const workspaces = await trackCreatedWorkspaces(hubUrl, cookie)
  const requests: Array<Record<string, unknown>> = []
  const userEvents = await createUserEventsHold(page)
  await page.route('**/leapmux.v1.WorkspaceService/CreateWorkspace', async (route) => {
    // The counter numbers each request of the client, so it differs between two equal ones.
    const { clientSeq, ...request } = route.request().postDataJSON() as Record<string, unknown>
    expect(clientSeq).toBeTruthy()
    requests.push(request)
    await route.continue()
  })
  await openAppAs(page, cookie)
  await waitForWorker(page)
  const launcher = visibleLauncher(page)
  await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
  await setWorkingDir(page, dataDir)
  await expect(launcher.getByTestId('launch-terminal')).toBeEnabled()
  userEvents.hold()
  try {
    await launcher.getByTestId('launch-terminal').click()
    await retryUntilPass(async () => expect(await workspaces.created()).toHaveLength(1))
    await expect(launcher).toHaveCount(0)
    const retry = page.getByRole('button', { name: 'Retry Load' })
    await expect(retry).toBeVisible()
    await retry.click()
    await expect.poll(() => requests.length).toBe(2)
    expect(requests[1]).toEqual(requests[0])
    await expect(retry).toBeEnabled()
    expect(await workspaces.created()).toHaveLength(1)
    // The terminal waits for the first tile of its workspace.
    await expect(page.getByTestId('tab')).toHaveCount(0)
    userEvents.release()
    await expect(retry).toHaveCount(0)
    await expect(page.getByTestId('tab')).toHaveCount(1)
    expect(await workspaces.created()).toEqual([await activeWorkspaceId(page)])
  }
  finally {
    userEvents.release()
    await workspaces.deleteAll()
  }
})

test('shows a workspace of a user without a Worker and shares the pin without publishing a path', async ({ page, browser, leapmuxServer }) => {
  const { hubUrl } = leapmuxServer
  // The registration of a Worker needs a recent sign-in, and the shared session can be older.
  const cookie = await loginViaAPI(hubUrl, 'newuser', 'password123')
  expect(await listWorkersViaAPI(hubUrl, cookie)).toEqual([])
  await openAppAs(page, cookie)
  const workspaceId = await createEmptyWorkspace(page)
  try {
    await page.reload()
    await waitForWorkspaceReady(page)
    expect(await activeWorkspaceId(page)).toBe(workspaceId)
    await expect(page.getByTestId('worker-setup-panel')).toBeVisible()
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await elevateSessionViaAPI(hubUrl, cookie, TEST_NEWUSER_PASSWORD)
    await withNativeWorker({ ...leapmuxServer, adminToken: cookie }, { dataDirPrefix: 'empty-worker', workerName: 'Workspace test Worker' }, async ({ server, dataDir }) => {
      await expect(visibleLauncher(page).getByTestId('worker-select-menu-trigger')).toContainText('Workspace test Worker')
      await expect(page.getByTestId('tab')).toHaveCount(0)
      const repo = createGitRepo(dataDir, 'private-checkout')
      const file = readFileSync(join(repo, 'README.md'), 'utf8')
      const agent = await openAgentViaAPI(server, workspaceId, repo)
      await expect(tabById(page, agent)).toBeVisible()
      await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
        const membership = await createUserEventsHold(peer)
        await loginViaToken(peer, cookie)
        await openWorkspace(peer, workspaceId)
        await expect(tabById(peer, agent)).toBeVisible()
        membership.hold()
        try {
          await clickBranchMenuItem(branchGroupRow(page), 'Pin Checkout')
          await expectPlacePinned(branchGroupRow(page))
          await clickBranchMenuItem(branchGroupRow(peer), 'Pin Checkout')
          // The peer lacks the first pin's layout revision until the stream resumes.
        }
        finally {
          membership.release()
        }
        await expectPlacePinned(branchGroupRow(peer))
        const state = await callHub<{ snapshot?: { workspaces?: Array<{ workspaceId?: string, pins?: Array<{ workerId?: string }> }> } }>(
          hubUrl,
          'LayoutService/GetLayoutSnapshot',
          {
            workspaceIds: [workspaceId],
          },
          { cookie, operation: 'read the workspace membership' },
        )
        const pins = state.snapshot?.workspaces?.find(ws => ws.workspaceId === workspaceId)?.pins ?? []
        expect(pins).toHaveLength(2)
        expect(pins.map(pin => pin.workerId)).toEqual([server.workerId, server.workerId])
        expect(JSON.stringify(state)).not.toContain(repo)
        await tabById(page, agent).getByTestId('tab-close').click()
        await expect(tabById(peer, agent)).toHaveCount(0)
        // Only the pin keeps the checkout in the row now.
        await expect(branchGroupRow(peer)).toBeVisible()
        git(repo, ['switch', '-c', 'changed-externally'])
        writeFileSync(join(repo, 'README.md'), `${file}Peer edits\n`)
        await peer.reload()
        const pinnedRow = branchGroupRow(peer, workspaceId)
        await expect(pinnedRow).toContainText('changed-externally')
        const otherId = await createWorkspaceViaAPI(hubUrl, cookie, 'Another workspace')
        try {
          await workspaceRowTitle(peer, otherId).click()
          expect(await activeWorkspaceId(peer)).toBe(otherId)
          await clickBranchMenuItem(pinnedRow, 'Inspect Changes')
          await expect.poll(() => activeWorkspaceId(peer)).toBe(workspaceId)
          await expect(peer.locator('[data-working-dir]').first()).toHaveAttribute('data-working-dir', repo)
          await expect(pinnedRow.getByTestId('git-diff-stats')).toHaveText('+1')
        }
        finally {
          await deleteWorkspaceViaAPI(hubUrl, cookie, otherId)
        }
        const pageErrors: string[] = []
        page.on('pageerror', error => pageErrors.push(error.message))
        renameSync(repo, `${repo}-kept`)
        await page.reload()
        const unavailable = page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })
        await expect(unavailable).toHaveText([/Missing/, /Missing/])
        initGitRepo(repo)
        await unavailable.first().click({ button: 'right' })
        await page.getByRole('menuitem', { name: 'Retry', exact: true }).click()
        await expect(branchGroupRow(page)).toBeVisible()
        await page.reload()
        await expect(branchGroupRow(page)).toBeVisible()
        await expect(unavailable).toHaveCount(0)
        await test.info().attach('restored-pin', { body: await branchGroupRow(page).screenshot(), contentType: 'image/png' })

        renameSync(join(repo, '.git'), join(repo, '.git-kept'))
        await page.reload()
        await expect(unavailable).toHaveText([/Replaced/, /Replaced/])
        await expect(unavailable.getByRole('button', { name: 'New Tab Here' })).toHaveCount(0)
        await expect(unavailable.first()).toContainText('private-checkout')
        const status = unavailable.first().locator('.badge[data-variant="warning"]')
        await expect(status).toHaveText('Replaced')
        expect(await status.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
        await expectSidebarBadgeOverlay(unavailable.first(), status, unavailable.first().getByTestId('unavailable-pin-menu'))
        await status.hover()
        await expect(page.getByRole('tooltip')).toContainText(repo)
        await expect(page.getByRole('tooltip')).toContainText('The folder is no longer a Git checkout.')
        await test.info().attach('unavailable-checkout', { body: await unavailable.first().screenshot(), contentType: 'image/png' })
        await test.info().attach('pin-reason', { body: await page.screenshot(), contentType: 'image/png' })
        await unavailable.first().click({ button: 'right' })
        await page.getByRole('menuitem', { name: 'Retry', exact: true }).click()
        const toast = page.locator('.toast-message:visible').filter({ hasText: 'Restore the original folder or unpin' })
        await expect(toast).toContainText('The folder is no longer a Git checkout.')
        await expect(toast.locator('..')).toHaveCSS('opacity', '1')
        await test.info().attach('pin-retry', { body: await toast.screenshot(), contentType: 'image/png' })
        expect(pageErrors).toEqual([])
        await expect(unavailable).toHaveCount(2)
        for (const remaining of [1, 0]) {
          const row = unavailable.first()
          await row.hover()
          await row.getByTestId('unavailable-pin-menu').click()
          await page.getByRole('menuitem', { name: 'Unpin', exact: true }).click()
          await expect(unavailable).toHaveCount(remaining)
        }
        await expect(branchGroupRow(peer)).toHaveCount(0)
        expect(readFileSync(join(`${repo}-kept`, 'README.md'), 'utf8')).toBe(`${file}Peer edits\n`)
      })
    })
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, cookie, workspaceId)
  }
})

processTest.describe('pinned folders on a phone', () => {
  processTest.use({ ...PHONE_METRICS, colorScheme: 'dark' })

  processTest('keeps the pin beside the folder when the Worker goes offline', async ({ page, authenticatedWorkspace, separateHubWorker: server }, testInfo) => {
    // A second folder keeps each pinned folder on its own row under the workspace.
    const otherAgentId = await openAgentViaAPI(server, authenticatedWorkspace.workspaceId, createTestDirectory('offline-phone-other-'))
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
    const folders = workspaceChildren(page, authenticatedWorkspace.workspaceId).locator('[data-testid="tab-tree-directory-group"]:visible')
    await expect(folders).toHaveCount(2)
    for (const index of [0, 1]) {
      await folders.nth(index).click({ button: 'right' })
      await page.getByRole('menuitem', { name: 'Pin Folder', exact: true }).click()
    }
    const folder = directoryGroupRow(workspaceChildren(page, authenticatedWorkspace.workspaceId))
    const pin = folder.getByLabel('Pinned').locator('svg')
    const plus = folder.getByRole('button', { name: 'New Tab Here' })
    const badge = folder.getByText('Offline', { exact: true })
    await expect(pin).toBeVisible()
    await closeNativeAgentAndWait({ leapmuxServer: server }, authenticatedWorkspace.agentId)
    await closeNativeAgentAndWait({ leapmuxServer: server }, otherAgentId)
    const workspace = workspaceRow(page, authenticatedWorkspace.workspaceId)
    await expectSidebarBadgeAtRight(workspace, workspace.getByText('No tabs', { exact: true }), workspace.getByTestId('workspace-drag-handle'))
    const onlinePin = await stableBox(pin)
    const onlinePlus = await stableBox(plus)
    await expect(badge).toHaveCount(0)
    await testInfo.attach('online-folder', { body: await folder.screenshot(), contentType: 'image/png' })
    try {
      await stopWorker(server)
      await waitForWorkerOffline(server)
      await expect(plus).toHaveCount(0)
      expect((await stableBox(pin)).x).toBeCloseTo(onlinePin.x)
      await expect(badge).toBeVisible()
      const offlineBadge = await stableBox(badge)
      expect(offlineBadge.x + offlineBadge.width).toBeCloseTo(onlinePlus.x + onlinePlus.width)
      const labels = await folders.evaluateAll(rows => rows.map(row => row.getAttribute('data-place')))
      await folders.nth(1).press('Alt+ArrowUp')
      await expect.poll(() => folders.evaluateAll(rows => rows.map(row => row.getAttribute('data-place')))).toEqual(labels.toReversed())
      await expect(page.getByRole('status').filter({ hasText: 'Location moved.' })).toBeVisible()
      await testInfo.attach('offline-folder', { body: await folder.screenshot(), contentType: 'image/png' })
    }
    finally {
      await ensureWorkerOnline(server)
    }
    await expect(plus).toBeVisible()
    await expect(badge).toHaveCount(0)
  })
})

processTest('retains a last-known checkout while offline and resolves its new branch after reconnect', async ({ page, separateHubWorker: server }, testInfo) => {
  await ensureWorkerOnline(server)
  const repo = createGitRepo(server.dataDir, 'offline-pin')
  const { workspaceId, agentIds } = await showWorkspaceWithAgents(page, server, 'Offline location', { workingDir: repo })
  try {
    await clickBranchMenuItem(branchGroupRow(page), 'Pin Checkout')
    await expectPlacePinned(branchGroupRow(page))
    const row = workspaceRow(page, workspaceId)
    const menu = row.getByTestId('workspace-row-menu-trigger')
    const count = row.locator('.badge[data-variant="secondary"][data-tab-count="1"]')
    // The menu button replaces the count while the pointer is on the row.
    await page.mouse.move(0, 0)
    await expect(count).toHaveCSS('opacity', '1')
    expect((await boxCenter(count)).x).toBeCloseTo((await boxCenter(menu)).x)
    await tabById(page, agentIds[0]!).getByTestId('tab-close').click()
    await expect(page.getByTestId('tab')).toHaveCount(0)
    const hint = row.getByText('No tabs', { exact: true })
    await expect(hint).toHaveCSS('opacity', '1')
    await expect(hint).toHaveAttribute('data-variant', 'secondary')
    await expectSidebarBadgeAtRight(row, hint)
    await testInfo.attach('workspace-no-tabs', { body: await row.screenshot(), contentType: 'image/png' })
    const checkout = branchGroupRow(page)
    await expect(checkout).toContainText('main')
    const cli = await mintCLITokenForAdmin(server)
    await runCLI(cli, ['terminal', 'open', '--worker', server.workerId, '--workspace', workspaceId, '--dir', createTestDirectory('offline-pin-peer-'), '--title', 'Folder peer'])
    const folder = directoryGroupRow(workspaceChildren(page, workspaceId))
    await expect(folder.getByTestId('sidebar-location-drag-handle')).toBeAttached()
    const placeOrder = () => checkout.or(folder).evaluateAll(rows => rows.map(row => row.getAttribute('data-place')))
    const before = await placeOrder()
    expect(before).toHaveLength(2)
    await stopWorker(server)
    await waitForWorkerOffline(server)
    await expect(checkout).toContainText('main')
    const badge = checkout.getByText('Offline', { exact: true })
    await expect(badge).toBeVisible()
    await page.mouse.move(0, 0)
    await testInfo.attach('offline-checkout', { body: await checkout.screenshot(), contentType: 'image/png' })
    await expectSidebarBadgeOverlay(checkout, badge, checkout.locator('[data-dropdown-trigger]'))
    await testInfo.attach('offline-checkout-hover', { body: await checkout.screenshot(), contentType: 'image/png' })
    await expect(page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })).toHaveCount(0)
    await expect(checkout.getByRole('button', { name: 'New Tab Here' })).toHaveCount(0)
    await checkout.press('Alt+ArrowDown')
    await expect(page.getByRole('status').filter({ hasText: 'Location moved.' })).toBeVisible()
    await expect.poll(placeOrder).toEqual(before.toReversed())
    git(repo, ['switch', '-c', 'reconnected'])
    await restartWorker(server)
    await expect(checkout).toContainText('reconnected')
    await expect(badge).toHaveCount(0)
    await expect.poll(placeOrder).toEqual(before.toReversed())
    await stopWorker(server)
    await waitForWorkerOffline(server)
    await page.reload()
    const offline = page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })
    await expect(offline).toContainText('Pinned location')
    await expect(offline.getByText('Offline', { exact: true })).toBeVisible()
    await expect(offline).not.toContainText('Loading')
    await expect(offline.getByTestId('sidebar-location-drag-handle')).toHaveCount(0)
    await offline.hover()
    await offline.getByTestId('unavailable-pin-menu').click()
    await page.getByRole('menuitem', { name: 'Unpin', exact: true }).click()
    await expect(offline).toHaveCount(0)
    await restartWorker(server)
    await expect(branchGroupRow(page)).toHaveCount(0)
    expect(readFileSync(join(repo, 'README.md'), 'utf8')).toBeTruthy()
  }
  finally {
    await ensureWorkerOnline(server)
    await deleteWorkspaceViaAPI(server.hubUrl, server.adminToken, workspaceId)
  }
})

processTest('opens Agent and Terminal configuration from an offline tab without dispatching a launch', async ({ page, separateHubWorker: server }) => {
  const repo = createGitRepo(server.dataDir, 'offline-quick-launch')
  await ensureWorkerOnline(server)
  const { workspaceId, agentIds: [agentId] } = await showWorkspaceWithAgents(page, server, 'Offline quick launch', { workingDir: repo })
  try {
    await waitForActiveTabContext(page)
    await stopWorker(server)
    await waitForWorkerOffline(server)
    await expect(page.getByTestId('worker-row').filter({ visible: true }).getByLabel('Disconnected')).toBeVisible()
    const launcher = visibleLauncher(page)
    for (const [key, mode] of [
      ['n', 'Agent'],
      ['t', 'Terminal'],
    ] as const) {
      await page.keyboard.press(`${PLATFORM_MOD}+${key}`)
      await expect(launcher.getByRole('radio', { name: mode, exact: true })).toBeChecked()
      await expect(launcher.getByTestId('worker-setup-panel')).toContainText('None of your registered Workers are online.')
      await expect(tabById(page, agentId!)).toBeVisible()
      await expect(page.getByTestId('tab')).toHaveCount(1)
      if (mode === 'Agent')
        await page.getByRole('button', { name: 'Close Local Draft' }).click()
    }
    await restartWorker(server)
    // The Worker of the active tab is online again, so the launcher starts in the folder of that tab.
    await expectPrimaryDirectory(launcher, repo)
  }
  finally {
    await ensureWorkerOnline(server)
    await deleteWorkspaceViaAPI(server.hubUrl, server.adminToken, workspaceId)
  }
})

processTest('orders known archived locations and rows offline and preserves both on restore', async ({ browser, page, separateHubWorker: server }) => {
  await ensureWorkerOnline(server)
  const { hubUrl, adminToken, workerId } = server
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Offline order')
  try {
    const firstFolder = createTestDirectory('sidebar-a-')
    const secondFolder = createTestDirectory('sidebar-b-')
    const cli = await mintCLITokenForAdmin(server)
    const open = async (dir: string, title: string) => (await runCLI(cli, [
      'terminal',
      'open',
      '--worker',
      workerId,
      '--workspace',
      workspaceId,
      '--dir',
      dir,
      '--title',
      title,
    ]) as { id: string }).id
    const first = await open(firstFolder, 'First')
    const second = await open(firstFolder, 'Second')
    const third = await open(secondFolder, 'Third')
    await gotoWorkspace(page, adminToken, workspaceId)
    const headers = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group')
    const order = () => sidebarLeafIds(page, workspaceId)
    await expect.poll(order).toEqual([first, second, third])
    await expect(headers.first().getByTestId('sidebar-location-drag-handle')).toHaveCount(1)
    await archiveWorkspaceViaUI(page, workspaceId)
    await expandWorkspaceRow(page, workspaceId)
    await expect(headers).toHaveCount(2)
    await stopWorker(server)
    await waitForWorkerOffline(server)
    const changed = async (row: Locator, expected: string[]) => {
      const [save] = await Promise.all([
        page.waitForResponse(resp => resp.url().endsWith('.LayoutService/ExecuteLayoutCommands')),
        row.press('Alt+ArrowUp'),
        expect.poll(order).toEqual(expected),
      ])
      expect(save.ok()).toBe(true)
    }
    await withExtraClients(browser, server, 1, async ([cold]) => {
      await loginViaToken(cold, adminToken)
      await cold.goto('/')
      await expandSidebarSection(sidebarSectionHeader(cold, 'workspaces_archived'))
      await selectWorkspace(cold, workspaceId)
      await expandWorkspaceRow(cold, workspaceId)
      const coldTree = workspaceChildren(cold, workspaceId)
      await expect(coldTree.getByTestId('tab-tree-pending-group')).toBeVisible()
      await expect(coldTree.getByTestId('sidebar-location-drag-handle')).toHaveCount(0)
      await expect(coldTree.getByTestId('sidebar-tab-drag-handle')).toHaveCount(0)
      const coldLeaves = sidebarLeaves(cold, workspaceId)
      await expect(coldLeaves).toHaveCount(3)
      const coldOrder = await sidebarLeafIds(cold, workspaceId)
      const coldWrites: string[] = []
      cold.on('request', (request) => {
        if (request.url().endsWith('.LayoutService/ExecuteLayoutCommands'))
          coldWrites.push(request.url())
      })
      await coldLeaves.nth(1).press('Alt+ArrowUp')
      expect(await sidebarLeafIds(cold, workspaceId)).toEqual(coldOrder)
      expect(coldWrites).toEqual([])

      await changed(sidebarLeaves(page, workspaceId).nth(1), [second, first, third])
      await expect(headers.nth(1).getByTestId('sidebar-location-drag-handle')).toHaveCount(1)
      await changed(headers.nth(1).getByRole('button', { name: 'Toggle Group' }), [third, second, first])
      await expect(coldTree.getByTestId('tab-tree-pending-group')).toBeVisible()
      expect(coldWrites).toEqual([])
      await ensureWorkerOnline(server)
      await expect.poll(() => sidebarLeafIds(cold, workspaceId)).toEqual([third, second, first])
      await clickWorkspaceMenuItem(page, workspaceId, 'Unarchive')
      await expandWorkspaceRow(page, workspaceId)
      await expect.poll(order).toEqual([third, second, first])
    })
  }
  finally {
    await ensureWorkerOnline(server)
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
  }
})
