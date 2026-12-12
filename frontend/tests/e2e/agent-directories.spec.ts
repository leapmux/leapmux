import { readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, AgentStatus, WorkerAgentService } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerGitService } from '../../src/generated/proto/leapmux/v1/git_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { getTestChannel, listWorkspacesViaAPI } from './helpers/api'
import { currentNativeAgent, nativeAgentById, selectedAgentTabId } from './helpers/nativeScenario'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { openAgentLauncher, pickMenuOption, setWorkingDir, tabById, visibleLauncher, waitForActiveTabContext, waitForWorkspaceReady } from './helpers/ui'
import { waitForWorkerAgentsClosed } from './helpers/workerTabs'
import { addWorktree, createGitRepo } from './helpers/worktree'
import { restartWorker, processTest as test } from './process-control-fixtures'

test('keeps Scratch folders across process restart and reopens the exact saved directory', async ({ page, separateHubWorker: server, authenticatedWorkspace }) => {
  const context = { page, leapmuxServer: server }
  const openScratch = async () => {
    await waitForActiveTabContext(page)
    const form = await openAgentLauncher(page)
    await form.getByRole('button', { name: 'Scratch', exact: true }).click()
    const confirm = page.getByRole('dialog', { name: 'Confirm draft change' })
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
  await expect.poll(async () => (await nativeAgentById(context, first.id))?.scratchId).toBe(first.scratchId)
  await tabById(page, first.id).getByTestId('tab-close').click()
  await waitForWorkerAgentsClosed(context, [first.id])
  expect(readFileSync(marker, 'utf8')).toBe('retained')
  const kept = page.getByRole('status').filter({ hasText: first.workingDir })
  await kept.getByRole('button', { name: 'View folders' }).click()
  const launcher = visibleLauncher(page)
  await expect(launcher.getByRole('button', { name: `Copy path for ${first.workingDir}` })).toBeVisible()
  await setWorkingDir(page, server.dataDir)
  await launcher.getByTestId('agent-provider-selector-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  await launcher.getByRole('button', { name: 'Add folder' }).click()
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
  const c = await getTestChannel(server.hubUrl, server.adminToken)
  const launch = await openAgentLauncher(page)
  await launch.getByTestId('agent-provider-selector-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  await setWorkingDir(page, a)
  await launch.getByRole('button', { name: 'Add folder' }).click()
  const path = launch.getByPlaceholder('Enter path...')
  await path.fill(b)
  await path.press('Enter')
  await launch.getByRole('button', { name: 'Use folder' }).click()
  const promote = launch.getByRole('button', { name: 'Make primary' })
  await promote.click()
  await expect(launch.getByTestId('primary-directory')).toHaveText(b)
  await promote.click()
  await expect(launch.getByTestId('primary-directory')).toHaveText(a)
  await launch.getByTestId('launch-agent').click()
  await expect(visibleLauncher(page)).toHaveCount(0)
  const agentId = await selectedAgentTabId(page)
  const context = { page, leapmuxServer: server }
  await expect.poll(async () => (await nativeAgentById(context, agentId))?.status).toBe(AgentStatus.ACTIVE)
  const agent = await currentNativeAgent(context)
  expect(agent.workingDir).toBe(realpathSync(a))
  expect(agent.additionalDirs).toEqual([
    realpathSync(b),
  ])
  await pickMenuOption(page.locator('[data-working-dir]:visible').first(), 'files-root', realpathSync(b))
  await expect(page.locator('[data-working-dir]').first()).toHaveAttribute('data-working-dir', realpathSync(b))
  expect((await currentNativeAgent(context)).workingDir).toBe(agent.workingDir)
  await tabById(page, authenticatedWorkspace.agentId).click()
  await expect(page.getByTestId('files-root-trigger')).toHaveCount(0)
  await tabById(page, agentId).click()
  await expect(page.locator('[data-working-dir]').first()).toHaveAttribute('data-working-dir', realpathSync(b))
  expect((await currentNativeAgent(context)).workingDir).toBe(agent.workingDir)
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
