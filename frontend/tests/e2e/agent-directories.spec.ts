import { mkdirSync, readFileSync, realpathSync, rmSync, unlinkSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, AgentStatus, WorkerAgentService } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerGitService } from '../../src/generated/proto/leapmux/v1/git_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { getTestChannel, listWorkspacesViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { currentNativeAgent, nativeAgentById, selectedAgentTabId } from './helpers/nativeScenario'
import { withNativeWorker } from './helpers/nativeWorker'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { tabIdSelector } from './helpers/tabSelectors'
import { branchGroupRow, chooseGitMode, clickBranchMenuItem, expectPrimaryDirectory, expectSidebarBadgeAtRight, openAgentLauncher, openFileInDiffMode, pickMenuOption, selectScratchFolder, setWorkingDir, sidebarLeafIds, tabById, visibleLauncher, waitForActiveTabContext, waitForWorkspaceReady, workspaceChildren } from './helpers/ui'
import { waitForWorkerAgentsClosed } from './helpers/workerTabs'
import { addWorktree, createGitRepo, git, managedWorktreePath } from './helpers/worktree'
import { restartWorker, processTest as test } from './process-control-fixtures'

test('keeps Scratch folders across process restart and reopens the exact saved directory', async ({ page, separateHubWorker: server, authenticatedWorkspace }) => {
  const context = { page, leapmuxServer: server }
  const openScratch = async () => {
    await waitForActiveTabContext(page)
    const form = await openAgentLauncher(page)
    await selectScratchFolder(form)
    await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
    await form.getByTestId('launch-agent').click()
    await expect(form).toHaveCount(0)
    return currentNativeAgent(context)
  }
  const first = await openScratch()
  expect(first.scratchId).toMatch(/^[a-z0-9]{48}$/i)
  const metadata = join(first.workingDir, '.leapmux')
  const readTokens = () => [
    readFileSync(join(metadata, 'scratch-token'), 'utf8'),
    readFileSync(join(dirname(first.workingDir), 'scratch-base-id'), 'utf8'),
  ]
  const tokens = readTokens()
  for (const token of tokens)
    expect(token).toMatch(/^[a-z0-9]{48}$/i)
  expect(new Set([...tokens, first.scratchId]).size).toBe(3)
  const temporary = join(metadata, 'tmp')
  mkdirSync(temporary, { recursive: true })
  writeFileSync(join(temporary, 'brief.md'), 'temporary')
  rmSync(temporary, { recursive: true })
  expect(readTokens()).toEqual(tokens)
  const marker = join(first.workingDir, 'saved.txt')
  writeFileSync(marker, 'retained')
  const second = await openScratch()
  expect(second.scratchId).not.toBe('')
  expect(second.workingDir).not.toBe(first.workingDir)
  const inventory = async () => {
    const channel = await getTestChannel(server.hubUrl, server.adminToken)
    const result = await channel.callWorker(server.workerId, WorkerPrivateService.method.listScratchFolders, {})
    return result.folders.map(folder => folder.scratchId)
  }
  await retryUntilPass(async () => expect(await inventory()).toEqual(expect.arrayContaining([first.scratchId, second.scratchId])))
  const otherFile = join(second.workingDir, 'saved.txt')
  writeFileSync(otherFile, 'second')
  unlinkSync(join(second.workingDir, '.leapmux', 'scratch-token'))
  await retryUntilPass(async () => expect(await inventory()).toEqual([first.scratchId]))
  expect(readFileSync(otherFile, 'utf8')).toBe('second')
  await restartWorker(server)
  expect((await listWorkspacesViaAPI(server.hubUrl, server.adminToken)).map(w => w.id)).toContain(authenticatedWorkspace.workspaceId)
  await page.reload()
  await waitForWorkspaceReady(page)
  await retryUntilPass(async () => expect((await nativeAgentById(context, first.id))?.scratchId).toBe(first.scratchId))
  expect(readTokens()).toEqual(tokens)
  await retryUntilPass(async () => expect(await inventory()).toEqual([first.scratchId]))
  await tabById(page, first.id).getByTestId('tab-close').click()
  await waitForWorkerAgentsClosed(context, [first.id])
  expect(readFileSync(marker, 'utf8')).toBe('retained')
  const kept = page.getByRole('status').filter({ hasText: first.workingDir })
  await kept.getByRole('button', { name: 'View Folders' }).click()
  const launcher = visibleLauncher(page)
  await expect(launcher.getByRole('button', { name: `Copy Path for ${first.workingDir}` })).toBeVisible()
  await setWorkingDir(page, server.dataDir)
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  const addFolder = launcher.getByRole('button', { name: 'Add Folder' })
  if (!await addFolder.isVisible())
    await launcher.getByTestId('primary-directory').click()
  await addFolder.click()
  const extra = launcher.getByPlaceholder('Enter path…')
  await extra.fill(join(server.dataDir, '..'))
  await extra.press('Enter')
  await launcher.getByRole('button', { name: 'Use Folder' }).click()
  const retained = launcher.getByRole('button', { name: first.workingDir, exact: true })
  await retained.click()
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
  await expect(launcher.getByRole('button', { name: 'Make Primary' })).toHaveCount(0)
  const undoToast = page.getByRole('status').filter({ hasText: 'Switched to previous Scratch folder' })
  await expect(undoToast).toBeVisible()
  await undoToast.getByRole('button', { name: 'Undo', exact: true }).click()
  await expect(launcher.getByRole('button', { name: 'Make Primary' })).toBeVisible()
  await retained.click()
  await expect(launcher.getByRole('button', { name: 'Make Primary' })).toHaveCount(0)
  await expect(launcher.getByRole('button', { name: 'Add Folder' })).toHaveCount(0)
  await launcher.getByTestId('launch-agent').click()
  await expect(launcher).toHaveCount(0)
  const reopened = await currentNativeAgent(context)
  expect(reopened.scratchId).toBe(first.scratchId)
  expect(reopened.workingDir).toBe(first.workingDir)
  expect(readTokens()).toEqual(tokens)
  expect(readFileSync(otherFile, 'utf8')).toBe('second')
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
  const addFolder = launch.getByRole('button', { name: 'Add Folder' })
  if (!await addFolder.isVisible())
    await launch.getByTestId('primary-directory').click()
  await addFolder.click()
  const path = launch.getByPlaceholder('Enter path…')
  await path.fill(b)
  await path.press('Enter')
  await launch.getByRole('button', { name: 'Use Folder' }).click()
  const promote = launch.getByRole('button', { name: 'Make Primary' })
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
  const leaf = workspaceChildren(page, authenticatedWorkspace.workspaceId).locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(agentId)}:visible`)
  const extraCount = leaf.getByText('+1', { exact: true })
  await expectSidebarBadgeAtRight(leaf, extraCount)
  const cli = await mintCLITokenForAdmin(server)
  await runCLI(cli, ['tab', 'status', 'set', agentId, 'Reviewing'])
  const status = leaf.getByTestId('tab-status')
  await expectSidebarBadgeAtRight(leaf, status)
  await expectSidebarBadgeAtRight(leaf, extraCount, status)
  await test.info().attach('folder-count-and-status', { body: await leaf.screenshot(), contentType: 'image/png' })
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
  await page.getByRole('button', { name: 'Close Local Draft' }).click()
  await expect(next).toHaveCount(0)
  const review = await c.callWorker(server.workerId, WorkerGitService.method.inspectWorktreeRemoval, { path: b, includeLiveTabs: true })
  expect(review.liveTabs).toEqual([])
  expect(review.blockedReason).toContain('additional directory')
  for (const force of [true, false])
    await expect(c.callWorker(server.workerId, WorkerGitService.method.removeGitWorktree, { path: b, force })).rejects.toThrow(/additional directory/)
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
    await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
    await expect(form.getByTestId('worker-select-menu-trigger')).toContainText(workerName)
    await expectPrimaryDirectory(form, realpathSync(other.server.agentEnv.HOME!))
    await setWorkingDir(page, repo)
    await chooseGitMode(page, 'Create New Worktree')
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
  await clickBranchMenuItem(page, row, 'Pin Checkout')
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
  const secondDraft = page.getByTestId('draft-tab').filter({ visible: true }).and(page.locator(`[data-draft-id]:not([data-draft-id="${cssAttributeValue(firstId!)}"])`))
  await expect(secondDraft.getByRole('tab')).toHaveAttribute('aria-selected', 'true')
  const other = createGitRepo(server.dataDir, 'second-draft-folder')
  await setWorkingDir(page, other)

  await firstDraft.and(page.locator(`[data-draft-id="${cssAttributeValue(firstId!)}"]`)).getByRole('tab').click()
  await clickBranchMenuItem(page, row, 'Inspect Changes')
  await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', repo)
  await secondDraft.getByRole('tab').click()
  await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', other)
})
