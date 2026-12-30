import type { Locator, Page } from '@playwright/test'
import type { CLIConfigDir } from './helpers/cli'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { dragSidebarLeafTo, moveToTile } from './helpers/drag'
import { settleFrames } from './helpers/frames'
import { openLocalDraft } from './helpers/localDraft'
import { withExtraClients } from './helpers/multiClient'
import { tabIdSelector } from './helpers/tabSelectors'
import { branchGroupRow, clickContextMenuItem, directoryGroupRow, expandLauncherOptions, expandWorkspaceRow, loginViaToken, openWorkspace, sidebarLeaves, tabById, treeRow, workspaceChildren } from './helpers/ui'
import { commitFile, createGitRepo, git, initGitRepo } from './helpers/worktree'

interface ListedTab {
  id: string
  type: string
  parent_tab_id: string
}

async function fileTabs(cli: CLIConfigDir, workspaceId: string): Promise<ListedTab[]> {
  const listed = await runCLI(cli, [
    'tab',
    'list',
    '--workspace',
    workspaceId,
  ]) as { tabs: ListedTab[] }
  return listed.tabs.filter(tab => tab.type === 'file')
}

/** Open the File form from a tab's menu and fill in `path`. The form starts on that tab as the parent. */
async function openFileFormFrom(page: Page, sourceId: string, path: string): Promise<Locator> {
  const dialog = page.locator('[data-testid="tab-launcher"]:visible')
  const file = page.getByRole('dialog', { name: 'Open File', exact: true })
  const source = tabById(page, sourceId)
  // Center the source before the context menu anchors to the pointer.
  await source.evaluate(el => el.scrollIntoView({ block: 'nearest', inline: 'center', behavior: 'instant' }))
  await settleFrames(page)
  await source.click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'New Child Tab…' }).click()
  await dialog.getByRole('radio', { name: 'File', exact: true }).click()
  await file.getByRole('textbox', { name: 'File', exact: true }).fill(path)
  return file
}

async function pickParent(page: Page, file: Locator, title: string) {
  await file.getByRole('button', { name: /Parent tab|Choose Parent Tab/ }).click()
  await page.getByRole('combobox', { name: 'Filter tabs' }).fill(title)
  await page.getByRole('menuitemradio', {
    name: new RegExp(title),
  }).click()
}

async function submitFileForm(file: Locator) {
  await file.getByRole('button', { name: 'Open File', exact: true }).click()
  await expect(file).toBeHidden()
}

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
  const childId = child.id
  const originalPhysical = initial.tabs.map(tab => [tab.id, tab.tile_id, tab.id === childId ? '' : tab.position]).sort()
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
  const childRow = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(childId))).first()
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await expect(childRow).toHaveAttribute('data-attention-mode', 'delegated')
  const local = await openLocalDraft(page, 'Keep text next to the child being moved')
  await tabById(page, parentId).click()
  const tasks = page.getByTestId('bg-task-row').filter({ visible: true })
  const childTask = tasks.filter({ hasText: 'Billing review' })
  await expect(childTask.getByTestId('bg-task-role')).toContainText('Child tab')
  await expect(tasks.filter({ hasText: 'Grandchild agent' })).toHaveCount(0)
  await expect(tasks.filter({ hasText: 'Separate fork source' })).toHaveCount(0)
  await childTask.click()
  await expect(tabById(page, childId)).toHaveAttribute('aria-selected', 'true')
  expect((await readTabs()).tabs.map(tab => tab.id).sort()).toEqual(initial.tabs.map(tab => tab.id).sort())
  await expect(local).toHaveCount(1)

  const otherRow = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(otherParent.id))).first()
  const parentRow = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(parentId))).first()
  await dragSidebarLeafTo(childRow, childRow)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await expandWorkspaceRow(page, unrelatedWorkspace)
  const unrelatedRow = sidebarLeaves(page, unrelatedWorkspace).and(page.locator(tabIdSelector(outsider.id))).first()
  await dragSidebarLeafTo(childRow, unrelatedRow)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await dragSidebarLeafTo(parentRow, childRow)
  await expect(parentRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await dragSidebarLeafTo(childRow, otherRow, true)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await expect(workspaceChildren(page, workspaceId).locator('[data-detach-drop="true"]')).toHaveCount(0)
  await expect(otherRow).not.toHaveAttribute('data-parent-drop', /./)
  await dragSidebarLeafTo(childRow, otherRow)
  await expect(childRow).toHaveAttribute('data-parent-tab-id', otherParent.id)
  // A workspace with one place shows it in its own row, so a drop there detaches the tab also.
  const placeHeader = branchGroupRow(page, workspaceId).or(directoryGroupRow(page, workspaceId)).first()
  await dragSidebarLeafTo(childRow, placeHeader)
  await expect(childRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await expect(childRow).toBeFocused()
  await expect(page.getByRole('status').filter({ hasText: 'Billing review moved to the top level' })).toHaveCount(1)
  await runCLI(cli, ['tab', 'set-parent', childId, parentId])
  await expect(childRow).toHaveAttribute('data-parent-tab-id', parentId)
  await runCLI(cli, ['tab', 'set-attention', childId, 'delegated'])
  await expect(childRow).toHaveAttribute('data-attention-mode', 'delegated')

  await childRow.focus()
  await childRow.press('Shift+F10')
  await page.getByRole('menuitem', { name: 'Move to Top Level' }).press('Enter')
  await expect(childRow).not.toHaveAttribute('data-parent-tab-id', /./)
  await expect(childRow).toHaveAttribute('data-attention-mode', 'normal')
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
    const mirroredChild = sidebarLeaves(client, workspaceId).and(client.locator(tabIdSelector(childId))).first()
    await expect(mirroredChild).toHaveAttribute('data-parent-tab-id', parentId)
    const { tabs } = await readTabs()
    expect(tabs.map(tab => [tab.id, tab.tile_id, tab.id === childId ? '' : tab.position]).sort()).toEqual(originalPhysical)
    expect(tabs.findLast(tab => tab.parent_tab_id === parentId)?.id).toBe(childId)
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
  const emptyStrip = page.locator(`[data-tile-id="${cssAttributeValue(destinationTile)}"]`).getByTestId('tab-list')
  await dragSidebarLeafTo(childRow, emptyStrip)
  expect((await readTabs()).tabs.find(tab => tab.id === childId)).toEqual(beforeLayoutDrop)
  await moveToTile(tabById(page, childId), destinationTile)
  await expect.poll(async () => (await readTabs()).tabs.find(tab => tab.id === childId)).toMatchObject({
    tile_id: destinationTile,
    position: beforeLayoutDrop.position,
    parent_tab_id: parentId,
  })

  await tabById(page, otherParent.id).click()
  await clickContextMenuItem(tabById(page, forkSource.id), page.getByRole('menuitem', { name: 'Fork Agent…' }))
  const fork = page.locator('[data-testid="tab-launcher"]:visible')
  await expect(fork.getByText(/^Fork from ·\s*Separate fork source$/)).toBeVisible()
  await fork.getByRole('radio', { name: 'Settings only' }).click()
  await expandLauncherOptions(fork)
  await fork.getByRole('radio', { name: 'Child tab' }).click()
  await expect(fork.getByRole('button', { name: /Parent tab, Other shell/ })).toBeVisible()
  await fork.getByTestId('launch-agent').click()
  await expect(fork).toBeHidden()
  const afterFork = await readTabs()
  const forked = afterFork.tabs.find(tab => !initial.tabs.some(original => original.id === tab.id))
  expect(forked).toMatchObject({ parent_tab_id: otherParent.id, type: 'agent' })

  const readmeForm = await openFileFormFrom(page, otherParent.id, '../README.md')
  await expect(readmeForm.getByRole('button', { name: /Parent tab, Other shell/ })).toBeVisible()
  await submitFileForm(readmeForm)
  await expect(sidebarLeaves(page, workspaceId).filter({ hasText: 'README.md' }).first()).toHaveAttribute('data-parent-tab-id', otherParent.id)

  const openFromFiles = async (filename: string, mode: string) => {
    await tabById(page, parentId).click()
    await clickContextMenuItem(treeRow(page, filename), page.getByRole('menuitem', { name: 'Open as Child Tab…' }))
    const file = page.getByRole('dialog', { name: 'Open File', exact: true })
    await file.getByRole('radio', { name: mode }).click()
    await pickParent(page, file, 'Parent shell')
    await submitFileForm(file)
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
  const cleanForm = await openFileFormFrom(page, otherParent.id, '../unchanged.txt')
  await cleanForm.getByRole('radio', { name: 'Staged diff' }).click()
  await pickParent(page, cleanForm, 'Parent shell')
  await submitFileForm(cleanForm)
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
  const disposableForm = await openFileFormFrom(page, disposableParent.id, 'README.md')
  await runCLI(cli, ['tab', 'close', disposableParent.id])
  await expect(disposableForm.getByText('The selected parent is unavailable. Choose another tab.')).toBeVisible()
  await expect(disposableForm.getByRole('textbox', { name: 'File', exact: true })).toHaveValue('README.md')
  await page.setViewportSize({ width: 390, height: 844 })
  const chooseParent = disposableForm.getByRole('button', { name: 'Choose Parent Tab' })
  await chooseParent.press('Enter')
  const filter = page.getByRole('combobox', { name: 'Filter tabs' })
  await expect(filter).toBeFocused()
  await filter.fill('Parent shell')
  await filter.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(disposableForm.getByRole('button', { name: /Parent tab, Parent shell/ })).toBeFocused()
  await disposableForm.getByRole('button', { name: 'Cancel' }).click()
})

test('opens a top-level File for a path that already has a child tab', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repository = createGitRepo(dataDir, 'child-placement-top-level')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Top-level File')
  const source = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    repository,
    '--title',
    'Source shell',
  ]) as { id: string }
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)

  await submitFileForm(await openFileFormFrom(page, source.id, 'README.md'))
  const [child] = await fileTabs(cli, workspaceId)
  expect(child).toMatchObject({ parent_tab_id: source.id })

  // Top-level is an explicit placement. The same path becomes a second File
  // beside the child instead of selecting the child.
  const file = await openFileFormFrom(page, source.id, 'README.md')
  await file.getByRole('radio', { name: 'Top-level', exact: true }).click()
  await submitFileForm(file)

  const tabs = await fileTabs(cli, workspaceId)
  expect(tabs).toHaveLength(2)
  const topLevel = tabs.find(tab => tab.id !== child!.id)!
  expect(topLevel.parent_tab_id).toBe('')
  await expect(tabById(page, topLevel.id)).toHaveAttribute('aria-selected', 'true')
  const childLeaf = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(child!.id))).first()
  await expect(childLeaf).toHaveAttribute('data-parent-tab-id', source.id)
})

test('opens an absolute file from a terminal that runs inside the .git directory', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repository = createGitRepo(dataDir, 'child-placement-git-directory')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'File from the Git directory')
  const openTerminal = (title: string, directory: string) => runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    directory,
    '--title',
    title,
  ]) as Promise<{ id: string }>
  const parent = await openTerminal('Parent shell', repository)
  // An intact administrative directory is a verified absence of a work tree.
  const administrative = await openTerminal('Administrative shell', join(repository, '.git'))
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)

  // The same placement twice identifies one File. The second submission selects it.
  for (let submission = 1; submission <= 2; submission++) {
    const file = await openFileFormFrom(page, administrative.id, join(repository, 'README.md'))
    await pickParent(page, file, 'Parent shell')
    await submitFileForm(file)
    const tabs = await fileTabs(cli, workspaceId)
    expect(tabs).toHaveLength(1)
    expect(tabs[0]).toMatchObject({ parent_tab_id: parent.id })
    await expect(tabById(page, tabs[0]!.id)).toHaveAttribute('aria-selected', 'true')
  }
})

test('reuses a File opened before Git was initialized when a sibling directory opens it again', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  // Two source directories of one project that is not a repository yet.
  const project = join(dataDir, 'child-placement-late-git')
  mkdirSync(join(project, 'src'), { recursive: true })
  mkdirSync(join(project, 'tests'))
  const notes = join(project, 'notes.txt')
  writeFileSync(notes, 'written before Git\n')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'File before Git')
  const openTerminal = (title: string, directory: string) => runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    directory,
    '--title',
    title,
  ]) as Promise<{ id: string }>
  const parent = await openTerminal('Parent shell', project)
  const first = await openTerminal('First source', join(project, 'src'))
  const second = await openTerminal('Second source', join(project, 'tests'))
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)

  const firstForm = await openFileFormFrom(page, first.id, notes)
  await pickParent(page, firstForm, 'Parent shell')
  await submitFileForm(firstForm)
  const [original] = await fileTabs(cli, workspaceId)
  expect(original).toMatchObject({ parent_tab_id: parent.id })

  // Git now gives both source directories the same checkout root.
  initGitRepo(project)

  const secondForm = await openFileFormFrom(page, second.id, notes)
  await pickParent(page, secondForm, 'Parent shell')
  await submitFileForm(secondForm)
  expect((await fileTabs(cli, workspaceId)).map(tab => tab.id)).toEqual([original!.id])
  await expect(tabById(page, original!.id)).toHaveAttribute('aria-selected', 'true')
})

test('withdraws a hovered parent after a later revision makes it a descendant', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const directory = createGitRepo(dataDir, 'child-placement-revision')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Child placement revision')
  const openTerminal = async (title: string, args: string[] = []) => (await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    directory,
    '--title',
    title,
    ...args,
  ]) as { id: string }).id
  const ancestor = await openTerminal('Target ancestor')
  const target = await openTerminal('Hovered target', ['--parent', ancestor])
  const source = await openTerminal('Held source')
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)
  const row = (tabId: string) => sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(tabId))).first()
  await expect(row(source)).not.toHaveAttribute('data-parent-tab-id', /./)

  // The pointer stays down on a valid parent while the CLI makes that parent a
  // descendant of the dragged tab. The preview must follow the new relation
  // without another pointer move, and the release must reparent nothing.
  await dragSidebarLeafTo(row(source), row(target), false, async () => {
    await expect(row(target)).toHaveAttribute('data-parent-drop')
    await runCLI(cli, ['tab', 'set-parent', ancestor, source])
    await expect(row(ancestor)).toHaveAttribute('data-parent-tab-id', source)
    await expect(row(target)).not.toHaveAttribute('data-parent-drop', /./)
  })

  await expect(row(source)).not.toHaveAttribute('data-parent-tab-id', /./)
  const tabs = (await runCLI(cli, [
    'tab',
    'list',
    '--workspace',
    workspaceId,
  ]) as { tabs: { id: string, parent_tab_id: string }[] }).tabs
  expect(tabs.find(tab => tab.id === source)).toMatchObject({ parent_tab_id: '' })
  expect(tabs.find(tab => tab.id === ancestor)).toMatchObject({ parent_tab_id: source })
})
