import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { boxCenter, dragSidebarLeafTo } from './helpers/drag'
import { expandWorkspaceRow, loginViaToken, openWorkspace, sidebarLeaves, tabById } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

test('places a child in a different repository and changes its parent without reopening it', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const payments = createGitRepo(dataDir, 'child-placement-payments')
  const billing = createGitRepo(dataDir, 'child-placement-billing')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Child placement')
  const parent = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    payments,
    '--title',
    'Parent shell',
  ]) as { id: string }
  const child = await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    parent.id,
    '--worker',
    workerId,
    '--dir',
    billing,
    '--provider',
    'claude',
    '--title',
    'Billing review',
  ]) as { id: string, parent_tab_id: string }
  const otherParent = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    payments,
    '--title',
    'Other shell',
  ]) as { id: string }
  expect(child.parent_tab_id).toBe(parent.id)
  const childId = child.id
  const parentId = parent.id
  const attemptedID = child.id
  const workerID = workerId
  await expect(runCLI(cli, [
    'agent',
    'launch-status',
    attemptedID,
    '--worker',
    workerID,
  ]))
    .resolves
    .toMatchObject({ attempt_id: childId, status: 'ready' })

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)
  const childRow = sidebarLeaves(page, workspaceId).and(page.locator(`[data-tab-id="${childId}"]`)).first()
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await tabById(page, parentId).click()
  await expect(page.getByTestId('bg-task-role').filter({ hasText: 'Child tab' }).first()).toBeVisible()

  const otherRow = sidebarLeaves(page, workspaceId).and(page.locator(`[data-tab-id="${otherParent.id}"]`)).first()
  const parentRow = sidebarLeaves(page, workspaceId).and(page.locator(`[data-tab-id="${parentId}"]`)).first()
  await dragSidebarLeafTo(parentRow, await boxCenter(childRow))
  await expect(parentRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await dragSidebarLeafTo(childRow, await boxCenter(otherRow), true)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await dragSidebarLeafTo(childRow, await boxCenter(otherRow))
  await expect(childRow).toHaveAttribute('data-parent-tab-id', otherParent.id)
  await dragSidebarLeafTo(childRow, page.getByTestId('tab-top-level-drop').filter({ visible: true }).first())
  await expect(childRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await expect(childRow).toHaveAttribute('data-active', 'true')
  await runCLI(cli, ['tab', 'set-parent', childId, parentId])
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)

  await runCLI(cli, [
    'tab',
    'set-parent',
    childId,
    '--top-level',
  ])
  await expect(childRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await runCLI(cli, ['tab', 'set-parent', childId, parentId])
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await page.reload()
  await openWorkspace(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)

  await tabById(page, otherParent.id).click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'New child tab…' }).click()
  const dialog = page.getByRole('dialog', { name: 'New child tab' })
  await dialog.getByRole('radio', { name: 'File', exact: true }).click()
  await dialog.getByRole('textbox', { name: 'File path' }).fill('README.md')
  await dialog.getByRole('button', { name: 'Continue' }).click()
  await expect(sidebarLeaves(page, workspaceId).filter({ hasText: 'README.md' }).first()).toHaveAttribute('data-parent-tab-id', otherParent.id)
})
