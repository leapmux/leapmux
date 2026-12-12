import { randomUUID } from 'node:crypto'
import { readFileSync, renameSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { WS_USER_EVENTS_ROUTE } from '../../src/generated/contracts/wire'
import { test } from './fixtures'
import { callHub, deleteWorkspaceViaAPI, listWorkersViaAPI, listWorkspacesViaAPI, openAgentViaAPI } from './helpers/api'
import { withExtraClients } from './helpers/multiClient'
import { withNativeWorker } from './helpers/nativeWorker'
import { activeWorkspaceId, branchGroupRow, clickBranchMenuItem, fillWorkspaceTitle, loginViaToken, openAppAs, openNewWorkspaceDialog, openWorkspace, tabById, visibleLauncher, waitForWorkspaceReady } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { createGitRepo, git, initGitRepo } from './helpers/worktree'
import { ensureWorkerOnline, processTest, restartWorker, stopWorker, waitForWorkerOffline } from './process-control-fixtures'

test('retries the confirmed workspace request while its first layout is delayed', async ({ page, leapmuxServer }) => {
  const { hubUrl, newuserToken: cookie } = leapmuxServer
  let holding = false
  const held: Array<() => void> = []
  const requests: Uint8Array[] = []
  await page.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (client) => {
    const hub = client.connectToServer()
    hub.onMessage((message) => {
      if (holding)
        held.push(() => client.send(message))
      else
        client.send(message)
    })
  })
  await page.route('**/leapmux.v1.WorkspaceService/CreateWorkspace', async (route) => {
    requests.push(route.request().postDataBuffer()!)
    await route.continue()
  })
  await openAppAs(page, cookie)
  await openNewWorkspaceDialog(page)
  const title = `Waiting ${randomUUID()}`
  await fillWorkspaceTitle(page, title)
  holding = true
  const dialog = page.getByRole('dialog', { name: 'New workspace' })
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
    await expect.poll(created).toHaveLength(1)
    await expect(visibleLauncher(page)).toHaveCount(0)
    const retry = page.getByRole('button', { name: 'Retry load' })
    await expect(retry).toBeVisible()
    await retry.click()
    await expect.poll(() => requests.length).toBe(2)
    expect(requests[1]).toEqual(requests[0])
    await expect(retry).toBeEnabled()
    expect(await created()).toHaveLength(1)
    holding = false
    for (const deliver of held.splice(0))
      deliver()
    await expect(visibleLauncher(page)).toBeVisible()
    await expect(retry).toHaveCount(0)
    await expect(page.getByTestId('tab')).toHaveCount(0)
  }
  finally {
    holding = false
    for (const deliver of held)
      deliver()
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
  const form = page.getByRole('dialog').locator('form')
  await form.evaluate((node: HTMLFormElement) => {
    node.requestSubmit()
    node.requestSubmit()
  })
  await expect(visibleLauncher(page)).toBeVisible()
  const workspaceId = await activeWorkspaceId(page)
  try {
    expect((await listWorkspacesViaAPI(hubUrl, cookie)).filter(item => item.id === workspaceId)).toHaveLength(1)
    await page.reload()
    await waitForWorkspaceReady(page)
    expect(await activeWorkspaceId(page)).toBe(workspaceId)
    await expect(page.getByTestId('worker-setup-panel')).toBeVisible()
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await withNativeWorker({ ...leapmuxServer, adminToken: cookie }, { dataDirPrefix: 'empty-worker', workerName: 'Workspace test Worker' }, async ({ server, dataDir }) => {
      await expect(visibleLauncher(page).getByTestId('worker-select-menu-trigger')).toContainText('Workspace test Worker')
      await expect(page.getByTestId('tab')).toHaveCount(0)
      const repo = createGitRepo(dataDir, 'private-checkout')
      const file = readFileSync(join(repo, 'README.md'), 'utf8')
      const agent = await openAgentViaAPI(server, workspaceId, repo)
      await expect(tabById(page, agent)).toBeVisible()
      await clickBranchMenuItem(page, branchGroupRow(page), 'Pin checkout')
      await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
      await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
        await loginViaToken(peer, cookie)
        await openWorkspace(peer, workspaceId)
        await expect(branchGroupRow(peer).getByLabel('Pinned')).toBeVisible()
        const state = await callHub(hubUrl, 'UserCRDT/GetMaterialized', {
          workspaceIds: [workspaceId],
        }, { cookie, operation: 'read the workspace membership' })
        expect(JSON.stringify(state)).not.toContain(repo)
        await tabById(page, agent).getByTestId('tab-close').click()
        await expect(tabById(peer, agent)).toHaveCount(0)
        await expect(branchGroupRow(peer).getByLabel('Pinned')).toBeVisible()
        git(repo, ['switch', '-c', 'changed-externally'])
        await peer.reload()
        await expect(branchGroupRow(peer)).toContainText('changed-externally')
        await clickBranchMenuItem(peer, branchGroupRow(peer), 'Inspect changes')
        await expect(peer.locator('[data-working-dir]').first()).toHaveAttribute('data-working-dir', repo)
        renameSync(repo, `${repo}-kept`)
        initGitRepo(repo)
        await page.reload()
        const unavailable = page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })
        await expect(unavailable).toContainText('Replaced')
        await expect(unavailable.getByRole('button', { name: 'New tab here' })).toHaveCount(0)
        await unavailable.hover()
        await unavailable.getByTestId('unavailable-pin-menu').click()
        await page.getByRole('menuitem', { name: 'Unpin', exact: true }).click()
        await expect(branchGroupRow(peer)).toHaveCount(0)
        expect(readFileSync(join(`${repo}-kept`, 'README.md'), 'utf8')).toBe(file)
      })
    })
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, cookie, workspaceId)
  }
})

processTest('retains a last-known checkout while offline and resolves its new branch after reconnect', async ({ page, separateHubWorker: server }) => {
  await ensureWorkerOnline(server)
  const repo = createGitRepo(server.dataDir, 'offline-pin')
  const { workspaceId, agentIds } = await showWorkspaceWithAgents(page, server, 'Offline location', { workingDir: repo })
  try {
    await clickBranchMenuItem(page, branchGroupRow(page), 'Pin checkout')
    await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
    await tabById(page, agentIds[0]!).getByTestId('tab-close').click()
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expect(branchGroupRow(page)).toContainText('main')
    await stopWorker(server)
    await waitForWorkerOffline(server)
    const offline = page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })
    await expect(offline).toContainText('Worker offline')
    await expect(offline).toContainText('offline-pin')
    await expect(offline.getByRole('button', { name: 'New tab here' })).toHaveCount(0)
    git(repo, ['switch', '-c', 'reconnected'])
    await restartWorker(server)
    await expect(branchGroupRow(page)).toContainText('reconnected')
    await stopWorker(server)
    await waitForWorkerOffline(server)
    await page.reload()
    await expect(offline).toContainText('Pinned location · Worker offline')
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
