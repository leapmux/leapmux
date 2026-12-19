import { randomUUID } from 'node:crypto'
import { readFileSync, realpathSync, renameSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { WS_USER_EVENTS_ROUTE } from '../../src/generated/contracts/wire'
import { test } from './fixtures'
import { callHub, createWorkspaceViaAPI, deleteWorkspaceViaAPI, listWorkersViaAPI, listWorkspacesViaAPI, openAgentViaAPI } from './helpers/api'
import { withExtraClients } from './helpers/multiClient'
import { withNativeWorker } from './helpers/nativeWorker'
import { retryUntilPass } from './helpers/retryUntilPass'
import { activeWorkspaceId, branchGroupRow, clickBranchMenuItem, expectPrimaryDirectory, fillWorkspaceTitle, loginViaToken, openAppAs, openNewWorkspaceDialog, openWorkspace, PLATFORM_MOD, tabById, visibleLauncher, waitForActiveTabContext, waitForWorkspaceReady, workspaceChildren, workspaceRow, workspaceRowTitle } from './helpers/ui'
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
    await retryUntilPass(async () => expect(await created()).toHaveLength(1))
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
    await withNativeWorker({ ...leapmuxServer, adminToken: cookie }, { dataDirPrefix: 'empty-worker', workerName: 'Workspace test Worker' }, async ({ server, dataDir }) => {
      await expect(visibleLauncher(page).getByTestId('worker-select-menu-trigger')).toContainText('Workspace test Worker')
      await expect(page.getByTestId('tab')).toHaveCount(0)
      const repo = createGitRepo(dataDir, 'private-checkout')
      const file = readFileSync(join(repo, 'README.md'), 'utf8')
      const agent = await openAgentViaAPI(server, workspaceId, repo)
      await expect(tabById(page, agent)).toBeVisible()
      await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
        let holdMembership = false
        const queued: Array<() => void> = []
        await peer.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (client) => {
          const hub = client.connectToServer()
          hub.onMessage((message) => {
            if (holdMembership)
              queued.push(() => client.send(message))
            else
              client.send(message)
          })
        })
        await loginViaToken(peer, cookie)
        await openWorkspace(peer, workspaceId)
        await expect(tabById(peer, agent)).toBeVisible()
        holdMembership = true
        try {
          await clickBranchMenuItem(page, branchGroupRow(page), 'Pin Checkout')
          await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
          await clickBranchMenuItem(peer, branchGroupRow(peer), 'Pin Checkout')
          await expect(branchGroupRow(peer).getByLabel('Pinned')).toBeVisible()
        }
        finally {
          holdMembership = false
          for (const deliver of queued)
            deliver()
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
        renameSync(repo, `${repo}-kept`)
        initGitRepo(repo)
        await page.reload()
        const unavailable = page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })
        await expect(unavailable).toHaveText([/Replaced/, /Replaced/])
        await expect(unavailable.getByRole('button', { name: 'New Tab Here' })).toHaveCount(0)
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
    const dots = row.getByTestId('workspace-row-menu-trigger').locator('svg circle')
    const lastDot = await dots.evaluateAll(circles => Math.max(...circles.map(dot => dot.getBoundingClientRect().right)))
    const expectAligned = async (text: string) => {
      const hint = row.getByText(text, { exact: true })
      await expect(hint).toHaveCSS('opacity', '1')
      const right = await hint.evaluate(el => el.getBoundingClientRect().right)
      expect(Math.abs(right - lastDot), `${text} ends at ${right}, last dot at ${lastDot}`).toBeLessThanOrEqual(1)
    }
    await expectAligned('(1)')
    await tabById(page, agentIds[0]!).getByTestId('tab-close').click()
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expectAligned('No tabs')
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
        await page.getByRole('button', { name: 'Close local draft' }).click()
    }
    await restartWorker(server)
    await expectPrimaryDirectory(launcher, realpathSync(server.agentEnv.HOME!))
  }
  finally {
    await ensureWorkerOnline(server)
    await deleteWorkspaceViaAPI(server.hubUrl, server.adminToken, workspaceId)
  }
})
