import { randomUUID } from 'node:crypto'
import { readFileSync, renameSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { callHub, createWorkspaceViaAPI, deleteWorkspaceViaAPI, elevateSessionViaAPI, listWorkersViaAPI, listWorkspacesViaAPI, openAgentViaAPI, TEST_NEWUSER_PASSWORD } from './helpers/api'
import { boxCenter } from './helpers/drag'
import { withExtraClients } from './helpers/multiClient'
import { withNativeWorker } from './helpers/nativeWorker'
import { retryUntilPass } from './helpers/retryUntilPass'
import { activeWorkspaceId, branchGroupRow, clickBranchMenuItem, expectPrimaryDirectory, fillWorkspaceTitle, loginViaToken, openAppAs, openNewWorkspaceDialog, openWorkspace, PLATFORM_MOD, tabById, visibleLauncher, waitForActiveTabContext, waitForWorkspaceReady, workspaceChildren, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { createUserEventsHold } from './helpers/userEventsHold'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { createGitRepo, git, initGitRepo } from './helpers/worktree'
import { ensureWorkerOnline, processTest, restartWorker, stopWorker, waitForWorkerOffline } from './process-control-fixtures'

test('retries the confirmed workspace request while its first layout is delayed', async ({ page, leapmuxServer }) => {
  const { hubUrl, newuserToken: cookie } = leapmuxServer
  const requests: Uint8Array[] = []
  const userEvents = await createUserEventsHold(page)
  await page.route('**/leapmux.v1.WorkspaceService/CreateWorkspace', async (route) => {
    requests.push(route.request().postDataBuffer()!)
    await route.continue()
  })
  await openAppAs(page, cookie)
  await openNewWorkspaceDialog(page)
  const title = `Waiting ${randomUUID()}`
  await fillWorkspaceTitle(page, title)
  userEvents.hold()
  const dialog = page.getByRole('dialog', { name: 'New Workspace' })
  await dialog.getByRole('button', { name: 'Create', exact: true }).click()
  await expect(dialog).toBeHidden()
  const created = async () => {
    const result = await callHub<{ workspaces?: Array<{ id: string, title: string }> }>(hubUrl, 'WorkspaceService/ListWorkspaces', {}, {
      cookie,
      operation: 'check the workspace creation receipt',
    })
    return result.workspaces?.filter(row => row.title === title) ?? []
  }
  try {
    await retryUntilPass(async () => expect(await created()).toHaveLength(1))
    await expect(visibleLauncher(page)).toHaveCount(0)
    const retry = page.getByRole('button', { name: 'Retry Load' })
    await expect(retry).toBeVisible()
    await retry.click()
    await expect.poll(() => requests.length).toBe(2)
    expect(requests[1]).toEqual(requests[0])
    await expect(retry).toBeEnabled()
    expect(await created()).toHaveLength(1)
    userEvents.release()
    await expect(visibleLauncher(page)).toBeVisible()
    await expect(retry).toHaveCount(0)
    await expect(page.getByTestId('tab')).toHaveCount(0)
  }
  finally {
    userEvents.release()
    for (const row of await created())
      await deleteWorkspaceViaAPI(hubUrl, cookie, row.id)
  }
})

test('creates a workspace with no Workers and shares the pin without publishing a path', async ({ page, browser, leapmuxServer }) => {
  const { hubUrl, newuserToken: cookie } = leapmuxServer
  expect(await listWorkersViaAPI(hubUrl, cookie)).toEqual([])
  await openAppAs(page, cookie)
  await openNewWorkspaceDialog(page)
  const title = `Empty ${randomUUID()}`
  await fillWorkspaceTitle(page, title)
  const matching = async () => (await listWorkspacesViaAPI(hubUrl, cookie)).filter(row => row.title === title)
  try {
    const form = page.getByRole('dialog').locator('form')
    await form.evaluate((node: HTMLFormElement) => {
      node.requestSubmit()
      node.requestSubmit()
    })
    await expect(visibleLauncher(page)).toBeVisible()
    const workspaceId = await activeWorkspaceId(page)
    expect((await matching()).map(row => row.id)).toEqual([workspaceId])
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
          await clickBranchMenuItem(page, branchGroupRow(page), 'Pin Checkout')
          await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
          await clickBranchMenuItem(peer, branchGroupRow(peer), 'Pin Checkout')
          await expect(branchGroupRow(peer).getByLabel('Pinned')).toBeVisible()
        }
        finally {
          membership.release()
        }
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
        await expect(branchGroupRow(peer).getByLabel('Pinned')).toBeVisible()
        git(repo, ['switch', '-c', 'changed-externally'])
        writeFileSync(join(repo, 'README.md'), `${file}Peer edits\n`)
        await peer.reload()
        const pinnedRow = branchGroupRow(workspaceChildren(peer, workspaceId))
        await expect(pinnedRow).toContainText('changed-externally')
        const otherId = await createWorkspaceViaAPI(hubUrl, cookie, 'Another workspace')
        try {
          await workspaceRowTitle(peer, otherId).click()
          expect(await activeWorkspaceId(peer)).toBe(otherId)
          await clickBranchMenuItem(peer, pinnedRow, 'Inspect Changes')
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
        await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
        await page.reload()
        await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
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
        await status.hover()
        await expect(page.getByRole('tooltip')).toContainText(repo)
        await expect(page.getByRole('tooltip')).toContainText('The folder is no longer a Git checkout.')
        const statusRight = await status.evaluate(el => el.getBoundingClientRect().right)
        const menuLeft = await unavailable.first().getByTestId('unavailable-pin-menu').evaluate(el => el.getBoundingClientRect().left)
        expect(statusRight).toBeLessThanOrEqual(menuLeft)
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
    for (const row of await matching())
      await deleteWorkspaceViaAPI(hubUrl, cookie, row.id)
  }
})

processTest('retains a last-known checkout while offline and resolves its new branch after reconnect', async ({ page, separateHubWorker: server }, testInfo) => {
  await ensureWorkerOnline(server)
  const repo = createGitRepo(server.dataDir, 'offline-pin')
  const { workspaceId, agentIds } = await showWorkspaceWithAgents(page, server, 'Offline location', { workingDir: repo })
  try {
    await clickBranchMenuItem(page, branchGroupRow(page), 'Pin Checkout')
    await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
    const row = workspaceRow(page, workspaceId)
    const menu = row.getByTestId('workspace-row-menu-trigger')
    const count = row.locator('.badge[data-variant="secondary"][data-tab-count="1"]')
    await expect(count).toHaveCSS('opacity', '1')
    expect((await boxCenter(count)).x).toBeCloseTo((await boxCenter(menu)).x)
    await tabById(page, agentIds[0]!).getByTestId('tab-close').click()
    await expect(page.getByTestId('tab')).toHaveCount(0)
    const hint = row.getByText('No tabs', { exact: true })
    await expect(hint).toHaveCSS('opacity', '1')
    const dots = menu.locator('svg circle')
    const lastDot = await dots.evaluateAll(circles => Math.max(...circles.map(dot => dot.getBoundingClientRect().right)))
    const right = await hint.evaluate(el => el.getBoundingClientRect().right)
    expect(Math.abs(right - lastDot)).toBeLessThanOrEqual(1)
    await testInfo.attach('workspace-no-tabs', { body: await row.screenshot(), contentType: 'image/png' })
    await expect(branchGroupRow(page)).toContainText('main')
    await stopWorker(server)
    await waitForWorkerOffline(server)
    await expect(branchGroupRow(page)).toContainText('offline-pin')
    await expect(branchGroupRow(page)).toContainText('main')
    await expect(branchGroupRow(page)).not.toContainText('Worker offline')
    await expect(page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })).toHaveCount(0)
    await expect(branchGroupRow(page).getByRole('button', { name: 'New Tab Here' })).toHaveCount(0)
    git(repo, ['switch', '-c', 'reconnected'])
    await restartWorker(server)
    await expect(branchGroupRow(page)).toContainText('reconnected')
    await stopWorker(server)
    await waitForWorkerOffline(server)
    await page.reload()
    const offline = page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })
    await expect(offline).toContainText('Pinned location')
    await expect(offline).not.toContainText('Worker offline')
    await expect(offline).not.toContainText('Loading')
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
