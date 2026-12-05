import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { armTurnEndSound, expectDoorbellCount, sendToolUsingTurn, waitForIdleSoundReceipt } from './helpers/turnEndSound'
import { loginViaToken, openWorkspace, tabById } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { addWorktree, branchExists, createGitRepo, waitForPathDeleted, waitForPathExists } from './helpers/worktree'

test('keeps child completions quiet and removes only the selected worktree on cascade close', async ({ page, leapmuxServer, modelScript }) => {
  const { dataDir, hubUrl, adminToken, adminUserId, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const parentRepo = createGitRepo(dataDir, 'cascade-parent-repo')
  const childRepo = createGitRepo(dataDir, 'cascade-child-repo')
  const parentDir = addWorktree(parentRepo, dataDir, 'parent-checkout', 'parent-branch')
  const childDir = addWorktree(childRepo, dataDir, 'child-checkout', 'child-branch')
  const debugDir = addWorktree(parentRepo, dataDir, 'debug-checkout', 'debug-branch')
  const uncommittedFile = join(debugDir, 'local-notes.txt')
  writeFileSync(uncommittedFile, 'Keep these local notes.\n')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Cascade close')
  const parent = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    parentDir,
    '--provider',
    'claude',
    '--title',
    'Parent agent',
  ]) as { id: string }
  const child = await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    parent.id,
    '--worker',
    workerId,
    '--dir',
    childDir,
    '--provider',
    'claude',
    '--title',
    'Child agent',
  ]) as { id: string }
  const debug = await runCLI(cli, [
    'terminal',
    'open',
    '--parent',
    child.id,
    '--worker',
    workerId,
    '--dir',
    debugDir,
    '--title',
    'Debug shell',
  ]) as { id: string }
  const unrelated = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    childRepo,
    '--title',
    'Unrelated shell',
  ]) as { id: string }
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await armTurnEndSound(page, adminUserId, 'ding-dong')
  await tabById(page, child.id).click()
  const gate = 'finish-child'
  const boundary = await sendToolUsingTurn(page, modelScript, { answerGate: gate })
  await tabById(page, parent.id).click()
  await modelScript.releaseGate(gate)
  await waitForIdleSoundReceipt(page, boundary)
  await expectDoorbellCount(page, 0)
  await expect(tabById(page, child.id).getByTestId('tab-notification')).toHaveCount(0)

  const rootBoundary = await sendToolUsingTurn(page, modelScript)
  await waitForIdleSoundReceipt(page, rootBoundary)
  await expectDoorbellCount(page, 1)

  await page.keyboard.press(process.platform === 'darwin'
    ? 'Meta+w'
    : 'Control+w')
  const dialog = page.getByRole('dialog', { name: 'Close tabs' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByText('Child agent', { exact: true })).toBeVisible()
  await expect(dialog.getByText('Debug shell', { exact: true })).toBeVisible()
  await expect(dialog.getByRole('group', { name: 'debug-branch' }).getByRole('radio', { name: 'Delete worktree' })).toBeDisabled()
  const checkout = dialog.getByRole('group', { name: 'child-branch' })
  await checkout.getByRole('radio', { name: 'Delete worktree' }).click()
  await dialog.getByRole('button', { name: 'Close 3 tabs and delete 1 worktree' }).click()
  await dialog.getByRole('button', { name: 'Confirm close 3 tabs and delete 1 worktree' }).click()
  await expect(tabById(page, parent.id)).toHaveCount(0)
  await expect(tabById(page, child.id)).toHaveCount(0)
  await expect(tabById(page, debug.id)).toHaveCount(0)
  await expect(tabById(page, unrelated.id)).toBeVisible()
  await waitForPathDeleted(childDir)
  await waitForPathExists(parentDir)
  await waitForPathExists(uncommittedFile)
  expect(branchExists(childRepo, 'child-branch')).toBe(true)
})
