import type { Locator, Page } from '@playwright/test'
import { existsSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI, trackCreatedWorkspaces } from './helpers/api'
import { recordHubTraffic } from './helpers/hubTraffic'
import { withExtraClients } from './helpers/multiClient'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { typeInTerminal } from './helpers/terminal'
import { activeWorkspaceId, archiveWorkspaceViaUI, branchGroupRow, clickBranchMenuItem, clickWorkspaceMenuItem, directoryGroupRow, expandSidebarSection, expandWorkspaceRow, launcherPrompt, loginViaToken, openAppAs, openStartLauncher, openTerminalViaUI, openWorkspace, openWorkspaceRowMenu, pinnedWorkspaceRow, sidebarLeaves, sidebarSectionHeader, tabById, visibleLauncher, visibleOnly, waitForWorker, workspaceMenuItem, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { listAgentsViaAPI, listTabsForWorkspace, listTerminalsViaAPI } from './helpers/workerTabs'
import { createGitRepo } from './helpers/worktree'

/** Start an agent in a scratch folder from the launcher that is on screen, and return its workspace. */
async function launchScratchAgent(page: Page, launcher: Locator, prompt: string): Promise<string> {
  await waitForWorker(page)
  const scratch = launcher.getByTestId('launcher-scratch')
  if (await scratch.getAttribute('aria-pressed') !== 'true')
    await scratch.click()
  await launcherPrompt(launcher).fill(prompt)
  await launcher.getByTestId('launch-agent').click()
  await expect(visibleLauncher(page)).toHaveCount(0)
  await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(1)
  return activeWorkspaceId(page)
}

test('starts work without a naming dialog, and keeps each title away from the Hub', async ({ page, browser, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken: cookie } = leapmuxServer
  await modelScript.queue({ text: 'First answer.' }, { text: 'Second answer.' })
  const workspaces = await trackCreatedWorkspaces(hubUrl, cookie)
  const traffic = recordHubTraffic(page)
  try {
    await openAppAs(page, cookie)
    await expect(page.getByTestId('no-workspace-empty-state')).toBeVisible()
    const first = await launchScratchAgent(page, visibleLauncher(page), modelScript.prompt('Fix the flaky login test. Then explain the cause.'))
    await expect(workspaceRowTitle(page, first)).toHaveText('Fix the flaky login test')

    // The same start while a workspace is open.
    const launcher = await openStartLauncher(page)
    const second = await launchScratchAgent(page, launcher, modelScript.prompt('Summarize the release notes'))
    expect(second).not.toBe(first)
    await expect(workspaceRowTitle(page, second)).toHaveText('Summarize the release notes')
    await expect(workspaceRowTitle(page, first)).toHaveText('Fix the flaky login test')
    expect((await workspaces.created()).toSorted()).toEqual([first, second].toSorted())
    await modelScript.waitForSteps()

    // The recorder sees the traffic of the Hub, so an absent title is a finding and not a blind spot.
    expect(await traffic.contains(first)).toBe(true)
    expect(await traffic.contains('Fix the flaky login test')).toBe(false)
    expect(await traffic.contains('Summarize the release notes')).toBe(false)

    // Another device reads both titles from the Worker.
    await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
      await loginViaToken(peer, cookie)
      await openWorkspace(peer, first)
      await expect(workspaceRowTitle(peer, first)).toHaveText('Fix the flaky login test')
      await expect(workspaceRowTitle(peer, second)).toHaveText('Summarize the release notes')
    })
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('keeps a scratch agent and a scratch terminal in one row, and deletes their folder with the workspace', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken: cookie } = leapmuxServer
  await modelScript.queue({ text: 'Ready.' })
  const workspaces = await trackCreatedWorkspaces(hubUrl, cookie)
  try {
    await openAppAs(page, cookie)
    await page.locator('[data-testid="workspace-new-scratch"]:visible').first().click()
    const launcher = visibleLauncher(page)
    await expect(launcher.getByTestId('launcher-scratch')).toHaveAttribute('aria-pressed', 'true')
    const workspaceId = await launchScratchAgent(page, launcher, modelScript.prompt('Try an idea'))
    await modelScript.waitForSteps()
    const row = workspaceRow(page, workspaceId)
    await expect(row.getByTestId('workspace-place')).toHaveText('· Scratch')

    // The terminal opens in the folder of the agent, so the place stays one place.
    await openTerminalViaUI(page)
    await expect(sidebarLeaves(page, workspaceId)).toHaveCount(2)
    await expect(row.getByTestId('workspace-place')).toHaveText('· Scratch')

    const folder = await retryUntilPass(async () => {
      const [agent] = await listAgentsViaAPI(hubUrl, cookie, leapmuxServer.workerId, workspaceId)
      expect(agent?.workingDir).toBeTruthy()
      return agent!.workingDir
    })
    expect(existsSync(folder)).toBe(true)

    // A repository in the folder makes a checkout of the place, still in the same row.
    await typeInTerminal(page, 'git init --initial-branch=trunk')
    await expect.poll(() => existsSync(join(folder, '.git', 'HEAD'))).toBe(true)
    // The Worker reads a folder again after a turn of its agent, and when the user refreshes the files.
    await page.locator('[data-testid="files-refresh"]:visible').click()
    await expect(branchGroupRow(page, workspaceId)).toContainText('trunk')
    await expect(sidebarLeaves(page, workspaceId)).toHaveCount(2)

    await clickWorkspaceMenuItem(page, workspaceId, 'Delete')
    const dialog = page.getByRole('dialog', { name: 'Delete Workspace' })
    await dialog.getByTestId('delete-scratch-folder').getByRole('checkbox').check()
    await dialog.getByRole('button', { name: 'Delete', exact: true }).click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()
    await expect(row).toHaveCount(0)
    await expect.poll(() => existsSync(folder)).toBe(false)
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('starts a scratch terminal in a workspace of its own', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken: cookie } = leapmuxServer
  const workspaces = await trackCreatedWorkspaces(hubUrl, cookie)
  try {
    await openAppAs(page, cookie)
    await waitForWorker(page)
    await page.getByTestId('sidebar-section-menu-workspaces_in_progress').click()
    await page.getByTestId('sidebar-new-scratch-terminal').click()
    const launcher = visibleLauncher(page)
    await expect(launcher.getByTestId('launcher-scratch')).toHaveAttribute('aria-pressed', 'true')
    await launcher.getByTestId('terminal-initial-command').fill('touch scratch-made')
    await launcher.getByTestId('launch-terminal').click()
    await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(1)
    const workspaceId = await activeWorkspaceId(page)
    await expect(workspaceRowTitle(page, workspaceId)).toHaveText('touch scratch-made')
    await expect(workspaceRow(page, workspaceId).getByTestId('workspace-place')).toHaveText('· Scratch')

    const folder = await retryUntilPass(async () => {
      const [terminal] = await listTerminalsViaAPI(hubUrl, cookie, leapmuxServer.workerId, workspaceId)
      expect(terminal?.workingDir).toBeTruthy()
      return terminal!.workingDir
    })
    await expect.poll(() => existsSync(join(folder, 'scratch-made'))).toBe(true)
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('separates pinned workspaces from the rest and keeps creation in the header', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  try {
    const titles = ['Release notes', 'Review payment retries', 'Search settings', 'Fix login redirect']
    const ids = []
    for (const title of titles)
      ids.push(await createWorkspaceViaAPI(hubUrl, adminToken, title))
    await loginViaToken(page, adminToken)
    await openWorkspace(page, ids[0]!)
    const section = sidebarSectionHeader(page, 'workspaces_in_progress')
    const header = section.getByTestId('section-header-workspaces_in_progress-summary')
    const list = section.getByTestId('workspace-list')
    const divider = list.getByRole('separator')
    const capture = async (name: string) => {
      await page.mouse.move(0, 0)
      const top = (await header.boundingBox())!
      const rows = (await list.boundingBox())!
      await test.info().attach(name, {
        body: await page.screenshot({ clip: { ...top, height: rows.y + rows.height - top.y + 6 }, animations: 'disabled' }),
        contentType: 'image/png',
      })
    }
    for (const [i, id] of ids.entries())
      await expect(workspaceRowTitle(page, id)).toHaveText(titles[i]!)
    await expect(header.getByTestId('workspace-new-workspace')).toBeVisible()
    await expect(header.getByTestId('workspace-new-scratch')).toBeVisible()
    await expect(section.getByText('In Progress', { exact: true })).toHaveCount(0)
    await expect(divider).toHaveCount(0)
    await capture('without-pins')
    for (const id of ids.slice(0, 2)) {
      await clickWorkspaceMenuItem(page, id, 'Pin Workspace')
      await expect(pinnedWorkspaceRow(page, id)).toBeVisible()
    }
    await expect(divider).toHaveCount(1)
    await expect(divider).toHaveCSS('height', '1px')
    const line = (await divider.boundingBox())!
    for (const [index, id] of ids.entries()) {
      const box = (await workspaceRow(page, id).boundingBox())!
      if (index < 2)
        expect(box.y + box.height).toBeLessThanOrEqual(line.y)
      else
        expect(box.y).toBeGreaterThan(line.y)
    }
    await capture('with-pins')
    for (const id of ids.slice(0, 2))
      await clickWorkspaceMenuItem(page, id, 'Unpin Workspace')
    await expect(divider).toHaveCount(0)
    await expect(list.getByRole('group', { name: 'Pinned' })).toHaveCount(0)
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('shows both levels for a second folder, pins a workspace, and moves a checkout to a new workspace', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken: cookie, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const workspaces = await trackCreatedWorkspaces(hubUrl, cookie)
  const repo = createGitRepo(dataDir, 'move-me')
  const notes = createTestDirectory('phase0-notes-')
  const inRepo = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await expect(branchGroupRow(page, workspaceId)).toContainText('main')
  const row = workspaceRow(page, workspaceId)
  await expect(row.getByTestId('workspace-place')).toBeVisible()
  const inNotes = await openAgentViaAPI(leapmuxServer, workspaceId, notes)
  try {
    await expect(tabById(page, inNotes)).toBeVisible()
    await expect(row.getByTestId('workspace-place')).toHaveCount(0)
    await expect(branchGroupRow(page, workspaceId)).toContainText('move-me')
    await expect(directoryGroupRow(page, workspaceId)).toBeVisible()

    await expect(page.locator('[data-testid="workspace-group-pinned"]:visible')).toHaveCount(0)
    await clickWorkspaceMenuItem(page, workspaceId, 'Pin Workspace')
    await expect(page.locator('[data-testid="workspace-group-pinned"]:visible')).toBeVisible()
    await expect(pinnedWorkspaceRow(page, workspaceId)).toBeVisible()
    await page.reload()
    await expect(pinnedWorkspaceRow(page, workspaceId)).toBeVisible()
    await clickWorkspaceMenuItem(page, workspaceId, 'Unpin Workspace')
    await expect(page.locator('[data-testid="workspace-group-pinned"]:visible')).toHaveCount(0)

    await expandWorkspaceRow(page, workspaceId)
    await clickBranchMenuItem(branchGroupRow(page, workspaceId), 'Move Checkout to New Workspace')
    await expect.poll(async () => (await workspaces.created()).length).toBe(1)
    const [moved] = await workspaces.created()
    await expect(workspaceRow(page, moved!)).toHaveAttribute('data-active', 'true')
    // The checkout is on the default branch, so the repository gives the title, and the row shows the branch beside it.
    await expect(workspaceRowTitle(page, moved!)).toHaveText('move-me')
    await expect(workspaceRow(page, moved!).getByTestId('workspace-place')).toHaveText('· main')
    await expect(tabById(page, inRepo)).toBeVisible()
    await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(1)
    // The workspace that keeps one folder shows it in its own row again.
    await expect(row.getByTestId('workspace-place')).toBeVisible()
    const tabsOf = async (id: string) => (await listTabsForWorkspace(hubUrl, cookie, id)).map(tab => tab.tab?.tabId)
    expect(await tabsOf(moved!)).toEqual([inRepo])
    expect(await tabsOf(workspaceId)).toEqual([inNotes])
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('works without a machine, and gives a title to no workspace', async ({ page, leapmuxServer }) => {
  // This user has no Worker, so nobody can keep a title.
  const { hubUrl, newuserToken: cookie } = leapmuxServer
  const workspaceId = await createWorkspaceViaAPI(hubUrl, cookie, 'Quarterly plan')
  try {
    await openAppAs(page, cookie)
    await expect(workspaceRowTitle(page, workspaceId)).toHaveText('No tabs')
    await expect(page.getByTestId('titles-offline-notice').filter({ visible: true })).toBeVisible()
    await openWorkspaceRowMenu(page, workspaceId, 'Rename')
    await expect(workspaceMenuItem(page, workspaceId, 'Rename')).toBeDisabled()
    await page.keyboard.press('Escape')
    // The Hub has the layout, so every other action works.
    await clickWorkspaceMenuItem(page, workspaceId, 'Pin Workspace')
    await expect(pinnedWorkspaceRow(page, workspaceId)).toBeVisible()
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, cookie, workspaceId)
  }
})

test('keeps an archived workspace open with its tabs while another workspace changes', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken: cookie } = leapmuxServer
  const { workspaceId, agentId } = authenticatedWorkspace
  const other = await createWorkspaceViaAPI(hubUrl, cookie, 'Busy workspace')
  try {
    await expect(workspaceRow(page, other)).toBeVisible()
    await archiveWorkspaceViaUI(page, workspaceId)
    const archived = sidebarSectionHeader(page, 'workspaces_archived')
    const row = archived.getByTestId(`workspace-item-${workspaceId}`)
    await expect(row).toHaveAttribute('data-active', 'true')
    await expect(tabById(page, agentId)).toBeVisible()

    await openAgentViaAPI(leapmuxServer, other)
    await expect(workspaceRow(page, other).locator('[data-tab-count="1"]')).toBeVisible()
    await expect(row).toHaveAttribute('data-active', 'true')
    await expect(tabById(page, agentId)).toBeVisible()

    // The archive loads on demand, also in a page that never saw the workspace active.
    await page.reload()
    await workspaceRowTitle(page, other).click()
    await expandSidebarSection(archived)
    await expect(row.getByTestId('workspace-title')).toContainText('e2e-')
    await row.getByTestId('workspace-title').click()
    await expect(row).toHaveAttribute('data-active', 'true')
    await expect(tabById(page, agentId)).toBeVisible()
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, cookie, other)
  }
})
