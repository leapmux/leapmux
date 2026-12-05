import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { dragSidebarLeafTo } from './helpers/drag'
import { withExtraClients } from './helpers/multiClient'
import { expandWorkspaceRow, loginViaToken, openWorkspace, sidebarLeaves, tabById, treeRow } from './helpers/ui'
import { commitFile, createGitRepo, git } from './helpers/worktree'

test('places a child in a different repository and changes its parent without reopening it', async ({ browser, page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const payments = createGitRepo(dataDir, 'child-placement-payments')
  const paymentsSubdirectory = join(payments, 'src')
  mkdirSync(paymentsSubdirectory)
  commitFile(payments, 'unchanged.txt', 'unchanged file\n', 'Add unchanged file')
  writeFileSync(join(payments, 'README.md'), 'staged file version\n')
  git(payments, ['add', 'README.md'])
  writeFileSync(join(payments, 'README.md'), 'working file version\n')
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
    paymentsSubdirectory,
    '--title',
    'Other shell',
  ]) as { id: string }
  expect(child.parent_tab_id).toBe(parent.id)
  await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    child.id,
    '--worker',
    workerId,
    '--dir',
    billing,
    '--provider',
    'claude',
    '--title',
    'Grandchild agent',
  ])
  const forkSource = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    payments,
    '--provider',
    'claude',
    '--title',
    'Separate fork source',
  ]) as { id: string }
  const unrelatedWorkspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Another workspace')
  const outsider = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    unrelatedWorkspace,
    '--worker',
    workerId,
    '--dir',
    billing,
    '--title',
    'Unrelated shell',
  ]) as { id: string }
  const readTabs = () => runCLI(cli, [
    'tab',
    'list',
    '--workspace',
    workspaceId,
  ]) as Promise<{
    tabs: { id: string, parent_tab_id: string, tile_id: string, position: string, type: string }[]
  }>
  const initial = await readTabs()
  const originalPhysical = initial.tabs.map(tab => [tab.id, tab.tile_id, tab.position]).sort()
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
  const tasks = page.getByTestId('bg-task-row').filter({ visible: true })
  const childTask = tasks.filter({ hasText: 'Billing review' })
  await expect(childTask.getByTestId('bg-task-role')).toContainText('Child tab')
  await expect(tasks.filter({ hasText: 'Grandchild agent' })).toHaveCount(0)
  await expect(tasks.filter({ hasText: 'Separate fork source' })).toHaveCount(0)
  await childTask.click()
  await expect(tabById(page, childId)).toHaveAttribute('aria-selected', 'true')
  expect((await readTabs()).tabs.map(tab => tab.id).sort()).toEqual(initial.tabs.map(tab => tab.id).sort())

  const otherRow = sidebarLeaves(page, workspaceId).and(page.locator(`[data-tab-id="${otherParent.id}"]`)).first()
  const parentRow = sidebarLeaves(page, workspaceId).and(page.locator(`[data-tab-id="${parentId}"]`)).first()
  await dragSidebarLeafTo(childRow, childRow)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await expandWorkspaceRow(page, unrelatedWorkspace)
  const unrelatedRow = sidebarLeaves(page, unrelatedWorkspace).and(page.locator(`[data-tab-id="${outsider.id}"]`)).first()
  await dragSidebarLeafTo(childRow, unrelatedRow)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await dragSidebarLeafTo(parentRow, childRow)
  await expect(parentRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await dragSidebarLeafTo(childRow, otherRow, true)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await expect(page.getByTestId('tab-top-level-drop').filter({ visible: true })).toHaveCount(0)
  await expect(otherRow).not.toHaveAttribute('data-parent-drop', /./)
  await dragSidebarLeafTo(childRow, otherRow)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', otherParent.id)
  await dragSidebarLeafTo(childRow, page.getByTestId('tab-top-level-drop').filter({ visible: true }).first())
  await expect(childRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await expect(childRow).toBeFocused()
  await expect(page.getByRole('status').filter({ hasText: 'Billing review moved to the top level' })).toHaveCount(1)
  await runCLI(cli, ['tab', 'set-parent', childId, parentId])
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)

  await childRow.focus()
  await childRow.press('Shift+F10')
  await page.getByRole('menuitem', { name: 'Move to top level' }).press('Enter')
  await expect(childRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await expect(childRow).toBeFocused()
  await runCLI(cli, ['tab', 'set-parent', childId, parentId])
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await runCLI(cli, [
    'tab',
    'set-parent',
    childId,
    '--top-level',
  ])
  await expect(childRow).not.toHaveAttribute('data-parent-tab-id', /./)
  expect((await readTabs()).tabs.find(tab => tab.id === childId)).toMatchObject({ parent_tab_id: '' })
  await runCLI(cli, ['tab', 'set-parent', childId, parentId])
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await page.reload()
  await openWorkspace(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)

  await withExtraClients(browser, leapmuxServer, 1, async ([client]) => {
    await loginViaToken(client, adminToken)
    await openWorkspace(client, workspaceId)
    await expandWorkspaceRow(client, workspaceId)
    const mirroredChild = sidebarLeaves(client, workspaceId).and(client.locator(`[data-tab-id="${childId}"]`)).first()
    await expect(mirroredChild).toHaveAttribute('data-parent-tab-id', parentId)
    expect((await readTabs()).tabs.map(tab => [tab.id, tab.tile_id, tab.position]).sort()).toEqual(originalPhysical)
  })

  const initialTile = initial.tabs.find(tab => tab.id === childId)!.tile_id
  await runCLI(cli, [
    'tile',
    'split',
    initialTile,
    '--direction',
    'horizontal',
  ])
  const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as { tree: { children: { node_id: string }[] } }
  const beforeLayoutDrop = (await readTabs()).tabs.find(tab => tab.id === childId)!
  const destinationTile = layout.tree.children.find(tile => tile.node_id !== beforeLayoutDrop.tile_id)!.node_id
  const emptyStrip = page.locator(`[data-tile-id="${destinationTile}"]`).getByTestId('tab-list')
  await dragSidebarLeafTo(childRow, emptyStrip)
  await expect.poll(async () => (await readTabs()).tabs.find(tab => tab.id === childId)).toMatchObject({
    tile_id: destinationTile,
    parent_tab_id: parentId,
  })

  await tabById(page, otherParent.id).click()
  await tabById(page, forkSource.id).click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'Fork agent…' }).click()
  const fork = page.getByRole('dialog', { name: 'Fork agent' })
  await expect(fork.getByText(/Separate fork source/)).toBeVisible()
  await fork.getByRole('radio', { name: 'Settings only' }).click()
  await fork.getByRole('radio', { name: 'Child tab' }).click()
  await expect(fork.getByRole('button', { name: /Parent tab, Other shell/ })).toBeVisible()
  await fork.getByRole('button', { name: 'Fork agent', exact: true }).click()
  await expect(fork).toBeHidden()
  const afterFork = await readTabs()
  const forked = afterFork.tabs.find(tab => !initial.tabs.some(original => original.id === tab.id))
  expect(forked).toMatchObject({ parent_tab_id: otherParent.id, type: 'agent' })

  const dialog = page.getByRole('dialog', { name: 'New child tab' })
  const file = page.getByRole('dialog', { name: 'Open file', exact: true })
  const openChildFileForm = async (sourceId: string) => {
    await tabById(page, sourceId).click({ button: 'right' })
    await page.getByRole('menuitem', { name: 'New child tab…' }).click()
    await dialog.getByRole('radio', { name: 'File', exact: true }).click()
    await dialog.getByRole('button', { name: 'Continue' }).click()
  }
  const chooseParentShell = async () => {
    await file.getByRole('button', { name: /Parent tab|Choose parent tab/ }).click()
    await page.getByRole('searchbox', { name: 'Filter tabs' }).fill('Parent shell')
    await page.getByRole('menuitemradio', { name: /Parent shell/ }).click()
  }
  const submitFile = async () => {
    await file.getByRole('button', { name: 'Open file', exact: true }).click()
    await expect(file).toBeHidden()
  }

  await openChildFileForm(otherParent.id)
  await expect(file.getByRole('button', { name: /Parent tab, Other shell/ })).toBeVisible()
  await file.getByRole('textbox', { name: 'File', exact: true }).fill('../README.md')
  await submitFile()
  await expect(sidebarLeaves(page, workspaceId).filter({ hasText: 'README.md' }).first()).toHaveAttribute('data-parent-tab-id', otherParent.id)

  const openFromFiles = async (filename: string, mode: string) => {
    await tabById(page, parentId).click()
    await treeRow(page, filename).click({ button: 'right' })
    await page.getByRole('menuitem', { name: 'Open as child…' }).click()
    await file.getByRole('radio', { name: mode }).click()
    await chooseParentShell()
    await submitFile()
  }
  const diff = page.getByTestId('file-viewer-content').filter({ visible: true }).locator('diffs-container')
  await openFromFiles('README.md', 'Working-tree diff')
  await expect(diff).toContainText('working file version')
  await openFromFiles('README.md', 'Staged diff')
  await expect(diff).toContainText('staged file version')

  const readmeFiles = (await readTabs()).tabs.filter(tab => tab.type === 'file')
  expect(readmeFiles.filter(tab => tab.parent_tab_id === parentId)).toHaveLength(2)
  expect(readmeFiles.filter(tab => tab.parent_tab_id === otherParent.id)).toHaveLength(1)
  await tabById(page, parentId).click()
  await treeRow(page, 'README.md').click()
  await expect.poll(async () => (await readTabs()).tabs.filter(tab => tab.type === 'file').map(tab => tab.id).sort())
    .toEqual(readmeFiles.map(tab => tab.id).sort())

  await openFromFiles('unchanged.txt', 'Staged diff')
  const withClean = (await readTabs()).tabs.filter(tab => tab.type === 'file')
  const clean = withClean.find(tab => !readmeFiles.some(readme => readme.id === tab.id))!
  await expect(page.getByTestId('equal-versions-notice').filter({ visible: true })).toBeVisible()
  await openChildFileForm(otherParent.id)
  await file.getByRole('textbox', { name: 'File', exact: true }).fill('../unchanged.txt')
  await file.getByRole('radio', { name: 'Staged diff' }).click()
  await chooseParentShell()
  await submitFile()
  await expect(tabById(page, clean.id)).toHaveAttribute('aria-selected', 'true')
  expect((await readTabs()).tabs.filter(tab => tab.type === 'file').map(tab => tab.id).sort())
    .toEqual(withClean.map(tab => tab.id).sort())

  const disposableParent = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    payments,
    '--title',
    'Disposable parent',
  ]) as { id: string }
  await openChildFileForm(disposableParent.id)
  await file.getByRole('textbox', { name: 'File', exact: true }).fill('README.md')
  await runCLI(cli, ['tab', 'close', disposableParent.id])
  await expect(file.getByText('The selected parent is unavailable. Choose another tab.')).toBeVisible()
  await expect(file.getByRole('textbox', { name: 'File', exact: true })).toHaveValue('README.md')
  await page.setViewportSize({ width: 390, height: 844 })
  const chooseParent = file.getByRole('button', { name: 'Choose parent tab' })
  await chooseParent.press('Enter')
  const filter = page.getByRole('searchbox', { name: 'Filter tabs' })
  await expect(filter).toBeFocused()
  await filter.fill('Parent shell')
  await filter.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(file.getByRole('button', { name: /Parent tab, Parent shell/ })).toBeFocused()
  await file.getByRole('button', { name: 'Cancel' }).click()
})
