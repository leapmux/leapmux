import { readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, AgentStatus, WorkerAgentService } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerGitService } from '../../src/generated/proto/leapmux/v1/git_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { getTestChannel, listWorkspacesViaAPI, openAgentViaAPI } from './helpers/api'
import { currentNativeAgent, nativeAgentById, selectedAgentTabId } from './helpers/nativeScenario'
import { withNativeWorker } from './helpers/nativeWorker'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { branchGroupRow, chooseGitMode, clickBranchMenuItem, expectPrimaryDirectory, openAgentLauncher, openFileInDiffMode, pickMenuOption, setWorkingDir, sidebarLeafIds, tabById, visibleLauncher, waitForActiveTabContext, waitForWorkspaceReady } from './helpers/ui'
import { waitForWorkerAgentsClosed } from './helpers/workerTabs'
import { addWorktree, createGitRepo, git, managedWorktreePath } from './helpers/worktree'
import { restartWorker, processTest as test } from './process-control-fixtures'

test('keeps Scratch folders across process restart and reopens the exact saved directory', async ({ page, separateHubWorker: server, authenticatedWorkspace }) => {
  const context = { page, leapmuxServer: server }
  const openScratch = async () => {
    await waitForActiveTabContext(page)
    const form = await openAgentLauncher(page)
    const scratchBtn = form.getByRole('button', { name: 'Use Scratch folder', exact: true })
    if (!await scratchBtn.isVisible())
      await form.getByTestId('choose-primary').click()
    await scratchBtn.click()
    const confirm = page.getByRole('dialog', { name: 'Confirm draft change' })
    if (await confirm.isVisible())
      await confirm.getByRole('button', { name: 'Continue' }).click()
    await form.getByTestId('launch-agent').click()
    await expect(form).toHaveCount(0)
    return currentNativeAgent(context)
  }
  const first = await openScratch()
  expect(first.scratchId).toMatch(/^[a-z0-9]{48}$/i)
  const marker = join(first.workingDir, 'saved.txt')
  writeFileSync(marker, 'retained')
  const second = await openScratch()
  expect(second.scratchId).not.toBe('')
  expect(second.workingDir).not.toBe(first.workingDir)
  await restartWorker(server)
  expect((await listWorkspacesViaAPI(server.hubUrl, server.adminToken)).map(w => w.id)).toContain(authenticatedWorkspace.workspaceId)
  await page.reload()
  await waitForWorkspaceReady(page)
  await retryUntilPass(async () => expect((await nativeAgentById(context, first.id))?.scratchId).toBe(first.scratchId))
  await tabById(page, first.id).getByTestId('tab-close').click()
  await waitForWorkerAgentsClosed(context, [first.id])
  expect(readFileSync(marker, 'utf8')).toBe('retained')
  const kept = page.getByRole('status').filter({ hasText: first.workingDir })
  await kept.getByRole('button', { name: 'View folders' }).click()
  const launcher = visibleLauncher(page)
  await expect(launcher.getByRole('button', { name: `Copy path for ${first.workingDir}` })).toBeVisible()
  await setWorkingDir(page, server.dataDir)
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  const addFolder = launcher.getByRole('button', { name: 'Add folder' })
  if (!await addFolder.isVisible())
    await launcher.getByTestId('primary-directory').click()
  await addFolder.click()
  const extra = launcher.getByPlaceholder('Enter path...')
  await extra.fill(join(server.dataDir, '..'))
  await extra.press('Enter')
  await launcher.getByRole('button', { name: 'Use folder' }).click()
  const retained = launcher.getByRole('button', { name: first.workingDir, exact: true })
  await retained.click()
  const confirm = page.getByRole('dialog', { name: 'Confirm draft change' })
  await expect(confirm).toBeVisible()
  await confirm.getByRole('button', { name: 'Cancel' }).click()
  await expect(launcher.getByRole('button', { name: 'Make primary' })).toBeVisible()
  await retained.click()
  await confirm.getByRole('button', { name: 'Continue' }).click()
  await expect(launcher.getByRole('button', { name: 'Make primary' })).toHaveCount(0)
  await expect(launcher.getByRole('button', { name: 'Add folder' })).toHaveCount(0)
  await launcher.getByTestId('launch-agent').click()
  await expect(launcher).toHaveCount(0)
  const reopened = await currentNativeAgent(context)
  expect(reopened.scratchId).toBe(first.scratchId)
  expect(reopened.workingDir).toBe(first.workingDir)
  expect(reopened.id).not.toBe(first.id)
  expect(readFileSync(marker, 'utf8')).toBe('retained')
})

test('changing the inspected folder leaves the primary checkout intact and prevents secondary removal', async ({ page, separateHubWorker: server, authenticatedWorkspace }) => {
  const a = deliberateWorkingDir(createGitRepo(server.dataDir, 'agent-primary'), 'The agent must own one checkout and inspect a second linked checkout.')
  const b = addWorktree(a, server.dataDir, 'agent-extra', 'agent-extra')
  writeFileSync(join(a, 'README.md'), 'Primary checkout changed.\n')
  writeFileSync(join(b, 'README.md'), 'Extra checkout changed.\n')
  const c = await getTestChannel(server.hubUrl, server.adminToken)
  const launch = await openAgentLauncher(page)
  await launch.getByTestId('launcher-model-picker-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  await setWorkingDir(page, a)
  const addFolder = launch.getByRole('button', { name: 'Add folder' })
  if (!await addFolder.isVisible())
    await launch.getByTestId('primary-directory').click()
  await addFolder.click()
  const path = launch.getByPlaceholder('Enter path...')
  await path.fill(b)
  await path.press('Enter')
  await launch.getByRole('button', { name: 'Use folder' }).click()
  const promote = launch.getByRole('button', { name: 'Make primary' })
  await promote.click()
  await expectPrimaryDirectory(launch, b)
  await promote.click()
  await expectPrimaryDirectory(launch, a)
  await launch.getByTestId('launch-agent').click()
  await expect(visibleLauncher(page)).toHaveCount(0)
  const agentId = await selectedAgentTabId(page)
  const context = { page, leapmuxServer: server }
  await retryUntilPass(async () => expect((await nativeAgentById(context, agentId))?.status).toBe(AgentStatus.ACTIVE))
  const agent = await currentNativeAgent(context)
  expect(agent.workingDir).toBe(realpathSync(a))
  expect(agent.additionalDirs).toEqual([
    realpathSync(b),
  ])
  await expect.poll(async () => (await sidebarLeafIds(page, authenticatedWorkspace.workspaceId)).filter(id => id === agentId))
    .toEqual([agentId])
  const files = page.locator('[data-working-dir]:visible').first()
  const diff = page.locator('[data-file-diff]:visible')
  const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"]:visible')
  for (const [directory, expected, unexpected] of [
    [a, 'Primary checkout changed.', 'Extra checkout changed.'],
    [b, 'Extra checkout changed.', 'Primary checkout changed.'],
  ] as const) {
    await pickMenuOption(files, 'files-root', realpathSync(directory))
    await expect(files).toHaveAttribute('data-working-dir', realpathSync(directory))
    await openFileInDiffMode(page, 'changed', 'README.md')
    await expect(diff).toContainText(expected)
    await expect(diff).not.toContainText(unexpected)
    await fileTab.getByTestId('tab-close').click()
    await expect(fileTab).toHaveCount(0)
    await tabById(page, agentId).click()
  }
  expect((await currentNativeAgent(context)).workingDir).toBe(agent.workingDir)
  await tabById(page, authenticatedWorkspace.agentId).click()
  await expect(page.getByTestId('files-root-trigger')).toHaveCount(0)
  await tabById(page, agentId).click()
  await expect(page.locator('[data-working-dir]').first()).toHaveAttribute('data-working-dir', realpathSync(b))
  expect((await currentNativeAgent(context)).workingDir).toBe(agent.workingDir)
  const next = await openAgentLauncher(page)
  await expectPrimaryDirectory(next, agent.workingDir)
  await page.getByRole('button', { name: 'Close local draft' }).click()
  await expect(next).toHaveCount(0)
  const review = await c.callWorker(server.workerId, WorkerGitService.method.inspectWorktreeRemoval, { path: b, includeLiveTabs: true })
  expect(review.liveTabs).toEqual([])
  expect(review.blockedReason).toContain('additional directory')
  for (const force of [true, false])
    await expect(c.callWorker(server.workerId, WorkerGitService.method.removeGitWorktree, { path: b, force })).rejects.toThrow()
  for (const roots of [
    [b, b],
    [a],
  ]) {
    await expect(c.callWorker(server.workerId, WorkerAgentService.method.openAgent, {
      creation: {
        tabId: crypto.randomUUID(),
        placement: {
          workspaceId: authenticatedWorkspace.workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      workingDir: a,
      additionalDirs: roots,
    })).rejects.toThrow(/more than once/)
  }
  expect(realpathSync(b)).toBe(agent.additionalDirs[0])
})

test('opens a one-folder worktree on the explicitly selected Worker', async ({ page, separateHubWorker: server, authenticatedWorkspace }) => {
  await waitForActiveTabContext(page)
  const workerName = 'Checkout Worker'
  await withNativeWorker(server, { dataDirPrefix: 'directory-override', workerName }, async (other) => {
    const repo = createGitRepo(other.dataDir, 'worker-override-repo')
    const form = await openAgentLauncher(page)
    await expect(form.getByTestId('worker-select-menu-trigger')).not.toContainText(workerName)
    await pickMenuOption(form, 'worker-select-menu', other.workerId)
    const confirm = page.getByRole('dialog', { name: 'Confirm draft change' })
    if (await confirm.isVisible())
      await confirm.getByRole('button', { name: 'Continue' }).click()
    await expect(form.getByTestId('worker-select-menu-trigger')).toContainText(workerName)
    await expect(form.getByTestId('primary-directory')).toHaveCount(0)
    await setWorkingDir(page, repo)
    await chooseGitMode(page, 'Create new worktree')
    const branch = 'override-worktree'
    await form.getByPlaceholder('feature-branch').fill(branch)
    await form.getByTestId('launch-agent').click()
    await expect(form).toHaveCount(0)
    const agentId = await selectedAgentTabId(page)
    const agent = await currentNativeAgent({ page, leapmuxServer: other.server })
    expect(agent.id).toBe(agentId)
    expect(agent.workerId).toBe(other.workerId)
    expect(agent.additionalDirs).toEqual([])
    expect(agent.workingDir).toBe(managedWorktreePath(repo, branch))
    expect(git(repo, ['branch', '--show-current']).trim()).toBe('main')
    expect(git(agent.workingDir, ['branch', '--show-current']).trim()).toBe(branch)
    await expect.poll(async () => (await sidebarLeafIds(page, authenticatedWorkspace.workspaceId)).filter(id => id === agentId))
      .toEqual([agentId])
  })
})

test('inspects a confirmed draft folder and shows its changed files before launch', async ({ page, separateHubWorker: server, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const folder = createGitRepo(server.dataDir, 'draft-git-inspection')
  writeFileSync(join(folder, 'README.md'), 'The draft folder changed.\n')
  await openAgentLauncher(page)
  await setWorkingDir(page, folder)
  const files = page.locator('[data-working-dir]:visible').first()
  await expect(files).toHaveAttribute('data-working-dir', folder)
  await page.locator('[data-testid="files-refresh"]:visible').click()
  await openFileInDiffMode(page, 'changed', 'README.md')
  await expect(page.locator('[data-file-diff]:visible')).toContainText('The draft folder changed.')
})

test('switching drafts clears inspection of another checkout', async ({ page, separateHubWorker: server, authenticatedWorkspace }) => {
  const repo = createGitRepo(server.dataDir, 'draft-inspection-pin')
  await openAgentViaAPI(server, authenticatedWorkspace.workspaceId, repo)
  await page.reload()
  await waitForWorkspaceReady(page)
  const row = branchGroupRow(page)
  await clickBranchMenuItem(page, row, 'Pin checkout')
  await expect(row.getByLabel('Pinned')).toBeVisible()
  await page.keyboard.press('Escape')

  await page.getByTestId('new-tab-button').filter({ visible: true }).first().click()
  await expect(visibleLauncher(page)).toBeVisible()
  const firstDraft = page.getByTestId('draft-tab').filter({ visible: true })
  await expect(firstDraft).toHaveCount(1)
  const firstId = await firstDraft.getAttribute('data-draft-id')
  expect(firstId).toBeTruthy()
  await setWorkingDir(page, repo)
  await page.getByTestId('new-tab-button').filter({ visible: true }).first().click()
  await expect(visibleLauncher(page)).toBeVisible()
  const secondDraft = page.getByTestId('draft-tab').filter({ visible: true }).and(page.locator(`[data-draft-id]:not([data-draft-id="${firstId}"])`))
  await expect(secondDraft.getByRole('tab')).toHaveAttribute('aria-selected', 'true')
  const other = createGitRepo(server.dataDir, 'second-draft-folder')
  await setWorkingDir(page, other)

  await firstDraft.and(page.locator(`[data-draft-id="${firstId}"]`)).getByRole('tab').click()
  await clickBranchMenuItem(page, row, 'Inspect changes')
  await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', repo)
  await secondDraft.getByRole('tab').click()
  await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', other)
})
