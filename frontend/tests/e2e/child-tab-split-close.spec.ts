import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { openLocalDraft } from './helpers/localDraft'
import { loginViaToken, openWorkspace, tabById, tiles } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

test('closes a split tile and its child in the sibling tile while migrating an independent tab', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const directory = createGitRepo(dataDir, 'child-split-close-repo')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Child split close')
  interface Node { node_id: string }
  const layout = async () => await runCLI(cli, ['layout', 'get', workspaceId]) as {
    root_node_id: string
    tree: Node & { children: Node[] }
  }
  const listTabs = async () => (await runCLI(cli, [
    'tab',
    'list',
    '--workspace',
    workspaceId,
  ]) as {
    tabs: { id: string, tile_id: string, parent_tab_id: string }[]
  }).tabs
  const openTerminal = async (tile: string, title: string, parent?: string) => await runCLI(cli, [
    'terminal',
    'open',
    '--tile',
    tile,
    '--worker',
    workerId,
    '--dir',
    directory,
    '--title',
    title,
    ...(parent
      ? ['--parent', parent]
      : []),
  ]) as { id: string }
  const { root_node_id: rootTile } = await layout()
  const parent = await openTerminal(rootTile, 'Split parent')
  await runCLI(cli, [
    'tile',
    'split',
    rootTile,
    '--direction',
    'horizontal',
  ])
  const parentTile = (await listTabs()).find(tab => tab.id === parent.id)!.tile_id
  const { tree } = await layout()
  const siblingTile = tree.children.find(tile => tile.node_id !== parentTile)!.node_id
  const child = await openTerminal(siblingTile, 'Split child', parent.id)
  const survivor = await openTerminal(siblingTile, 'Independent shell')
  expect(await listTabs()).toEqual(expect.arrayContaining([
    expect.objectContaining({ id: parent.id, tile_id: parentTile, parent_tab_id: '' }),
    expect.objectContaining({ id: child.id, tile_id: siblingTile, parent_tab_id: parent.id }),
    expect.objectContaining({ id: survivor.id, tile_id: siblingTile, parent_tab_id: '' }),
  ]))

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expect(tiles(page)).toHaveCount(2)
  await expect(tabById(page, parent.id)).toHaveAccessibleName('Split parent')
  await expect(tabById(page, child.id)).toHaveAccessibleName('Split child')
  await expect(tabById(page, survivor.id)).toHaveAccessibleName('Independent shell')
  const sibling = page.locator(`[data-tile-id="${cssAttributeValue(siblingTile)}"]`)
  const local = await openLocalDraft(page, 'Keep text on the sibling during cascade close', sibling)
  await page.locator(`[data-tile-id="${cssAttributeValue(parentTile)}"]`).getByTestId('close-tile').click()
  const review = page.getByRole('dialog', { name: 'Close tabs' })
  await expect(review.getByText('Split child', { exact: true })).toBeVisible()
  await review.getByRole('button', { name: 'Close 2 tabs', exact: true }).click()

  await expect(tabById(page, parent.id)).toHaveCount(0)
  await expect(tabById(page, child.id)).toHaveCount(0)
  await expect(tiles(page)).toHaveCount(1)
  await expect(tabById(page, survivor.id)).toBeVisible()
  await expect(local).toHaveCount(1)
  expect(await listTabs()).toEqual([
    expect.objectContaining({ id: survivor.id, tile_id: rootTile, parent_tab_id: '' }),
  ])
})
