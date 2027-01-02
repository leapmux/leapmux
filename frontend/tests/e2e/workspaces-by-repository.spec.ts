/** The groups of the sidebar by repository: which group a workspace gets, and what survives a reload. */

import type { Locator, Page } from '@playwright/test'
import { mkdirSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { compactTreeIndentPx, treeIndentPx } from '../../src/styles/tokens'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { withExtraClients } from './helpers/multiClient'
import { startMultiWorkerHarness } from './helpers/multiWorker'
import { setPreferenceScope } from './helpers/preferences'
import { stopProcess } from './helpers/process'
import { createTestDirectory } from './helpers/runDirectory'
import { tabIdSelector } from './helpers/tabSelectors'
import { boxOf, clickRowMenuItem, clickWorkspaceMenuItem, openAppAs, openSettingsAt, openWorkspace, platformModifier, sidebarSectionHeader, treeRow, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { createGitRepo, git } from './helpers/worktree'

function repoWithRemote(name: string): string {
  const repo = createGitRepo(createTestDirectory('by-repository-'), name)
  git(repo, ['remote', 'add', 'origin', `git@github.com:acme/${name}.git`])
  return realpathSync(repo)
}

function section(page: Page): Locator {
  return sidebarSectionHeader(page, 'workspaces_in_progress')
}

function groups(page: Page): Locator {
  return section(page).getByTestId('workspace-repository-group').filter({ visible: true })
}

/** The rows of the list from the top to the bottom: the name of a group, or the ID of a workspace. */
async function listed(page: Page): Promise<string[]> {
  return section(page).locator('[data-testid="workspace-repository-group"], [data-testid^="workspace-item-"]').filter({ visible: true }).evaluateAll(rows => rows.map(row => row.getAttribute('data-group') ?? row.getAttribute('data-testid')!.replace('workspace-item-', '')))
}

async function chooseSortBy(page: Page, testId: string): Promise<void> {
  const header = section(page)
  const sortBy = page.getByTestId('sidebar-sort-workspace').filter({ visible: true })
  await clickRowMenuItem(null, header.getByTestId('sidebar-section-menu-workspaces_in_progress'), sortBy)
  await page.getByTestId(testId).click()
  await page.keyboard.press('Escape')
  await page.keyboard.press('Escape')
}

test('groups the workspaces, collapses and filters the groups, and moves a workspace with a second repository', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const [payments, telemetry] = [repoWithRemote('payments-api'), repoWithRemote('telemetry-store')]
  const openShell = (workspaceId: string, dir: string) => runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', dir, '--no-focus'])
  const retry = await createWorkspaceViaAPI(hubUrl, adminToken, 'Retry backoff')
  const pkce = await createWorkspaceViaAPI(hubUrl, adminToken, 'PKCE for the app')
  const metrics = await createWorkspaceViaAPI(hubUrl, adminToken, 'Slow metrics')
  const loose = await createWorkspaceViaAPI(hubUrl, adminToken, 'A quick look')
  await openShell(retry, payments)
  await openShell(pkce, payments)
  await openShell(metrics, telemetry)
  await openShell(loose, createTestDirectory('no-repository-'))
  await openAppAs(page, adminToken)
  await expect(workspaceRowTitle(page, loose)).toHaveText('A quick look')
  await expect(groups(page)).toHaveCount(0)

  await chooseSortBy(page, 'workspace-group-by-repository')
  await expect(groups(page)).toHaveText([/^payments-api/, /^telemetry-store/, /^No repository/])
  const group = (name: string) => groups(page).filter({ hasText: name })
  await expect(group('payments-api').getByTestId('workspace-repository-group-count')).toHaveText('2')
  const rows = await listed(page)
  const headers = rows.filter(row => ![retry, pkce, metrics, loose].includes(row))
  expect(new Set(rows.slice(1, 3))).toEqual(new Set([retry, pkce]))
  expect(rows.slice(3)).toEqual([headers[1], metrics, headers[2], loose])

  // A workspace moves only inside its group.
  const [upper, lower] = rows.slice(1, 3) as [string, string]
  const drag = async (from: string, to: string) => {
    const [start, end] = [await boxOf(workspaceRow(page, from)), await boxOf(workspaceRow(page, to))]
    await page.mouse.move(start.x + 60, start.y + start.height / 2)
    await page.mouse.down()
    await page.mouse.move(start.x + 60, start.y + start.height / 2 + 12, { steps: 4 })
    await page.mouse.move(end.x + 60, end.y + end.height - 3, { steps: 10 })
    await page.mouse.up()
  }
  /** The order of every workspace. Only the list without the groups shows a move past the rows of another group. */
  const wholeOrder = async () => {
    await chooseSortBy(page, 'workspace-group-by-repository')
    await expect(groups(page)).toHaveCount(0)
    const order = await listed(page)
    await chooseSortBy(page, 'workspace-group-by-repository')
    await expect(groups(page)).toHaveCount(3)
    return order
  }
  await drag(upper, lower)
  await expect.poll(async () => (await listed(page)).slice(1, 3)).toEqual([lower, upper])
  const order = await wholeOrder()
  // Without the rule, this drop would put the workspace behind the other one of its group.
  await drag(lower, metrics)
  expect((await listed(page)).slice(1, 3)).toEqual([lower, upper])
  expect(await wholeOrder()).toEqual(order)

  // A closed group stays closed after a reload. The filter opens it while it has a text.
  await group('payments-api').getByRole('button').first().click()
  await expect(workspaceRow(page, retry)).toBeHidden()
  await page.reload()
  await expect(groups(page)).toHaveCount(3)
  await expect(workspaceRow(page, metrics)).toBeVisible()
  await expect(workspaceRow(page, retry)).toBeHidden()
  await clickRowMenuItem(null, section(page).getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByTestId('sidebar-filter-workspaces').filter({ visible: true }))
  const filter = page.locator('[data-testid^="workspace-filter-"]:visible').first()
  await filter.fill('payments')
  await expect(groups(page)).toHaveText([/^payments-api/])
  await expect(workspaceRow(page, retry)).toBeVisible()
  await expect(workspaceRow(page, pkce)).toBeVisible()
  await filter.fill('')
  await expect(groups(page)).toHaveCount(3)
  await group('payments-api').getByRole('button').first().click()

  await openShell(pkce, telemetry)
  await page.mouse.move(900, 500)
  await expect(groups(page)).toHaveText([/^payments-api/, /^telemetry-store/, /^Several repositories/, /^No repository/])
  await expect(group('payments-api').getByTestId('workspace-repository-group-count')).toHaveText('1')
})

test('opens a closed group for each jump to a tab and for a selected workspace, also on a phone', async ({ page, browser, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const openShell = async (workspaceId: string, name: string, title: string) => {
    const { id } = await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', repoWithRemote(name), '--no-focus', '--title', title]) as { id: string }
    return id
  }
  const retry = await createWorkspaceViaAPI(hubUrl, adminToken, 'Retry backoff')
  const metrics = await createWorkspaceViaAPI(hubUrl, adminToken, 'Slow metrics')
  const backoff = await openShell(retry, 'payments-api', 'Backoff shell')
  await openShell(metrics, 'telemetry-store', 'Metrics shell')

  /** `showList` opens the drawer of a phone again, which each jump closes. */
  const expectJumps = async (on: Page, showList?: () => Promise<void>) => {
    const header = groups(on).filter({ hasText: 'payments-api' }).getByRole('button').first()
    const close = async () => {
      await header.click()
      await expect(header).toHaveAttribute('aria-expanded', 'false')
    }
    const openFromPalette = async (name: RegExp) => {
      await on.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)
      const palette = on.getByTestId('command-palette')
      await palette.getByRole('menuitemradio', { name }).click()
      await expect(palette).toHaveCount(0)
      await showList?.()
    }
    const expectShown = async () => {
      await expect(header).toHaveAttribute('aria-expanded', 'true')
      await expect(workspaceRow(on, retry)).toHaveAttribute('data-active', 'true')
    }
    await showList?.()
    await chooseSortBy(on, 'workspace-group-by-repository')
    await close()
    await openFromPalette(/^Tab · Backoff shell/)
    await expectShown()
    // The jump leads to the workspace that is current already.
    await close()
    await openFromPalette(/^Tab · Backoff shell/)
    await expectShown()
    await close()
    await openFromPalette(/^Workspace · Slow metrics/)
    await expect(workspaceRow(on, metrics)).toHaveAttribute('data-active', 'true')
    await expect(header, 'the group of another workspace stays closed').toHaveAttribute('aria-expanded', 'false')
    await openFromPalette(/^Workspace · Retry backoff/)
    await expectShown()
    await close()
    await runCLI(cli, ['tab', 'reveal', backoff])
    await expectShown()
  }

  await openAppAs(page, adminToken)
  await openWorkspace(page, metrics)
  await expectJumps(page)
  const phone = await browser.newContext({ baseURL: hubUrl, viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })
  try {
    const small = await phone.newPage()
    await openAppAs(small, adminToken)
    await openWorkspace(small, metrics)
    await expectJumps(small, () => small.getByRole('button', { name: 'Toggle Workspaces' }).click())
  }
  finally {
    await phone.close()
  }
})

/** Where each icon and each text starts, all from one frame, because the sidebar of a phone slides in. */
async function starts(page: Page, elements: readonly Locator[]): Promise<number[]> {
  const handles = await Promise.all(elements.map(element => element.elementHandle()))
  return page.evaluate(all => all.map((element) => {
    if (element instanceof SVGElement)
      return element.getBoundingClientRect().x
    const range = document.createRange()
    range.selectNodeContents(element!)
    return range.getBoundingClientRect().x
  }), handles)
}

test('indents each level below the top row by the same step, and every tree follows Compact Indentation', async ({ page, browser, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const payments = repoWithRemote('payments-api')
  const telemetry = repoWithRemote('telemetry-store')
  mkdirSync(join(payments, 'outer/inner'), { recursive: true })
  // The tree joins a folder with its only entry, so each folder has two.
  for (const file of ['outer/side.txt', 'outer/inner/deep.txt', 'outer/inner/other.txt'])
    writeFileSync(join(payments, file), 'text\n')
  const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Retry backoff')
  // Two checkouts give each one a row of its own.
  const both = await createWorkspaceViaAPI(hubUrl, adminToken, 'Rename the header')
  const pinned = await createWorkspaceViaAPI(hubUrl, adminToken, 'Triage')
  const openShell = async (to: string, title: string, { parent, dir = payments }: { parent?: string, dir?: string } = {}) => {
    const { id } = await runCLI(cli, ['terminal', 'open', '--workspace', to, '--worker', workerId, '--dir', dir, '--no-focus', '--title', title, ...parent ? ['--parent', parent] : ['--top-level']]) as { id: string }
    return id
  }
  const tab = await openShell(workspace, 'Tab')
  const child = await openShell(workspace, 'Child', { parent: tab })
  const grandchild = await openShell(workspace, 'Grandchild', { parent: child })
  const sibling = await openShell(workspace, 'Sibling')
  const client = await openShell(both, 'Client')
  const clientChild = await openShell(both, 'Client child', { parent: client })
  await openShell(both, 'Server', { dir: telemetry })
  const pinnedTab = await openShell(pinned, 'Pinned tab')

  const leaf = (on: Page, id: string) => on.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(id)}:visible`)
  const checkout = (on: Page) => on.getByTestId(`workspace-children-${both}`).getByTestId('tab-tree-branch-group').filter({ visible: true, hasText: 'payments-api' })
  const header = (on: Page) => groups(on).filter({ hasText: 'payments-api' })
  const file = (on: Page, name: string) => treeRow(on, name, { exact: true })
  const icon = (row: Locator, index: number) => row.locator('svg').nth(index)
  interface Row { level: number, arrow?: Locator, content: Locator }
  /** The arrow of a row is its first icon. The content is the title, or the icon behind the arrow. */
  // If another Worker is registered, the icon of the only place starts the content column.
  const workspaceContent = (on: Page, id: string) => workspaceRow(on, id).getByTestId('worker-icon').or(workspaceRowTitle(on, id)).first()
  const workspaceAt = (on: Page, id: string): Row => ({ level: 0, arrow: on.getByTestId(`workspace-chevron-${id}`).filter({ visible: true }).locator('svg'), content: workspaceContent(on, id) })
  const withArrow = (row: Locator, level: number): Row => ({ level, arrow: icon(row, 0), content: icon(row, 1) })
  const withoutArrow = (row: Locator, level: number): Row => ({ level, content: icon(row, 0) })
  const workspaces = (on: Page, grouped: boolean): Row[] => {
    const first = grouped ? 1 : 0
    return [
      ...grouped ? [{ level: 0, arrow: icon(header(on), 0), content: header(on).getByText('payments-api', { exact: true }) }] : [],
      workspaceAt(on, workspace),
      withArrow(leaf(on, tab), first),
      withArrow(leaf(on, child), first + 1),
      withoutArrow(leaf(on, grandchild), first + 2),
      withoutArrow(leaf(on, sibling), first),
      workspaceAt(on, both),
      withArrow(checkout(on), first),
      withArrow(leaf(on, client), first + 1),
      withoutArrow(leaf(on, clientChild), first + 2),
      // A pinned workspace is in no group.
      workspaceAt(on, pinned),
      withoutArrow(leaf(on, pinnedTab), 0),
    ]
  }
  const files = (on: Page): Row[] => [
    withArrow(file(on, 'outer'), 0),
    withArrow(file(on, 'inner'), 1),
    withoutArrow(file(on, 'side.txt'), 1),
    withoutArrow(file(on, 'deep.txt'), 2),
  ]
  /** Compare each arrow and each content with the row of the level 0. */
  const expectLevels = async (on: Page, rows: readonly Row[], step: number) => {
    const arrows = rows.filter((row): row is Row & { arrow: Locator } => row.arrow !== undefined)
    for (const { content } of rows)
      await expect(content).toBeVisible()
    const at = await starts(on, [...arrows.map(({ arrow }) => arrow), ...rows.map(({ content }) => content)])
    const from = (all: readonly number[], of: readonly Row[]) => all.map((start, index) => ({ level: of[index]!.level, steps: Math.round((start - all[of.findIndex(({ level }) => level === 0)]!) / step * 10) / 10 }))
    const exact = (of: readonly Row[]) => of.map(({ level }) => ({ level, steps: level }))
    expect(from(at.slice(0, arrows.length), arrows), 'arrows').toEqual(exact(arrows))
    expect(from(at.slice(arrows.length), rows), 'contents').toEqual(exact(rows))
  }
  /** The highlight, the drop line, and the focus ring of a row cover its whole width, whatever its level is. */
  const expectWholeRows = async (on: Page) => {
    const boxes = await Promise.all([workspaceRow(on, workspace), ...[tab, child, grandchild].map(id => leaf(on, id))].map(row => boxOf(row)))
    expect(new Set(boxes.map(({ x, width }) => `${x} ${width}`)).size).toBe(1)
  }
  const expectForm = async (on: Page, form: 'normal' | 'compact', { grouped = true, withFiles = true } = {}) => {
    const step = form === 'normal' ? treeIndentPx : compactTreeIndentPx
    await expect(groups(on)).toHaveCount(grouped ? 2 : 0)
    await expect(async () => {
      await expectLevels(on, workspaces(on, grouped), step)
      if (withFiles)
        await expectLevels(on, files(on), step)
    }).toPass()
    await expectWholeRows(on)
  }
  const open = async (on: Page) => {
    await openAppAs(on, adminToken)
    for (const id of [pinned, both, workspace])
      await openWorkspace(on, id)
  }
  const toggle = async (on: Page) => {
    const item = on.getByTestId('sidebar-compact-indentation').filter({ visible: true })
    await clickRowMenuItem(null, section(on).getByTestId('sidebar-section-menu-workspaces_in_progress'), item)
    await on.keyboard.press('Escape')
  }
  const account = async () => {
    const { settings } = await runCLI(cli, ['settings', 'list']) as { settings: { key: string, customized: boolean, effective_json: unknown }[] }
    const { customized, effective_json: value } = settings.find(({ key }) => key === 'compact_indentation')!
    return { customized, value }
  }

  await open(page)
  await clickWorkspaceMenuItem(page, pinned, 'Pin Workspace')
  for (const name of ['outer', 'inner'])
    await file(page, name).click()
  await expect(file(page, 'deep.txt')).toBeVisible()
  await expectForm(page, 'normal', { grouped: false })
  // A Worker has its icon in the column of the titles.
  const titleAt = async () => (await starts(page, [workspaceContent(page, workspace), page.getByTestId('worker-row-icon-button').filter({ visible: true }).first().locator('svg')]))
  const [title, worker] = await titleAt()
  expect(worker, 'the rows of the other sections have the same line').toBe(title)
  await chooseSortBy(page, 'workspace-group-by-repository')
  await expectForm(page, 'normal')
  expect(await titleAt(), 'the groups move no workspace').toEqual([title, worker])

  // The menu changes the setting of the account, for every tree at once.
  await toggle(page)
  await expectForm(page, 'compact')
  expect(await titleAt()).toEqual([title, worker])
  await expect.poll(account).toEqual({ customized: true, value: true })
  await page.reload()
  await expectForm(page, 'compact')
  // The arrows of the children still work where the levels are close to each other.
  await leaf(page, tab).getByRole('button', { name: 'Child Tabs of Tab' }).click()
  await expect(leaf(page, child)).toHaveCount(0)
  await leaf(page, tab).getByRole('button', { name: 'Child Tabs of Tab' }).click()
  await chooseSortBy(page, 'workspace-group-by-repository')
  await expectForm(page, 'compact', { grouped: false })
  await chooseSortBy(page, 'workspace-group-by-repository')

  // A phone has a touch screen, whose buttons are larger. They move neither an arrow nor a title.
  const phone = await browser.newContext({ baseURL: hubUrl, viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })
  try {
    const small = await phone.newPage()
    await open(small)
    await small.getByRole('button', { name: 'Toggle Workspaces' }).click()
    await expectForm(small, 'compact', { grouped: false, withFiles: false })
    await chooseSortBy(small, 'workspace-group-by-repository')
    await expectForm(small, 'compact', { withFiles: false })
  }
  finally {
    await phone.close()
  }

  // An override of this device: a second window follows at once, the menu changes the override, and the account stays.
  const second = await page.context().newPage()
  await open(second)
  const dialog = await openSettingsAt(page, 'appearance')
  const row = dialog.locator('[data-setting-id="appearance.compactIndentation"]')
  await expect(row.getByRole('switch')).toBeChecked()
  await setPreferenceScope(page, 'appearance.compactIndentation', 'device')
  await row.getByRole('switch').click()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expectForm(page, 'normal')
  await expectForm(second, 'normal', { withFiles: false })
  await toggle(second)
  await expectForm(page, 'compact')
  await toggle(second)
  await expectForm(page, 'normal')
  expect(await account()).toEqual({ customized: true, value: true })
  await second.close()

  // Without the override, the account counts again, and the command line changes it.
  await openSettingsAt(page, 'appearance')
  await dialog.getByTestId('setting-override-reset-appearance.compactIndentation').click()
  await page.keyboard.press('Escape')
  await expectForm(page, 'compact')
  await runCLI(cli, ['settings', 'set', 'compact_indentation', 'false'])
  await page.reload()
  await expectForm(page, 'normal')
})

test('shows the Worker of the only place before the title, and moves no arrow and no tab', async ({ browser }) => {
  const harness = await startMultiWorkerHarness(2)
  try {
    const { hubUrl, adminToken, workers: [here, there] } = harness
    const cli = await mintCLITokenForAdmin(harness)
    const payments = repoWithRemote('payments-api')
    const openShell = async (workspace: string, worker: string, title: string, dir: string, parent?: string) => {
      const { id } = await runCLI(cli, ['terminal', 'open', '--workspace', workspace, '--worker', worker, '--dir', dir, '--no-focus', '--title', title, ...parent ? ['--parent', parent] : ['--top-level']]) as { id: string }
      return id
    }
    // Its one row stands for the workspace and for its place. The other workspace has two places, each with a row.
    const single = await createWorkspaceViaAPI(hubUrl, adminToken, 'Retry backoff')
    const several = await createWorkspaceViaAPI(hubUrl, adminToken, 'Rename the header')
    const tab = await openShell(single, there!.id, 'Tab', payments)
    await openShell(single, there!.id, 'Child', payments, tab)
    await openShell(several, here!.id, 'Client', payments)
    await openShell(several, there!.id, 'Server', repoWithRemote('telemetry-store'))

    const expectRows = async (on: Page, step: number, tabLevel: number) => {
      const row = workspaceRow(on, single)
      const leaf = on.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(tab)}:visible`)
      const arrow = (id: string) => on.getByTestId(`workspace-chevron-${id}`).filter({ visible: true }).locator('svg')
      await expect(row.getByTestId('worker-icon')).toHaveCount(1)
      await expect(workspaceRow(on, several).getByTestId('worker-icon'), 'each of its places shows its own Worker').toHaveCount(0)
      await expect(leaf.getByTestId('worker-icon'), 'the row above it shows the Worker').toHaveCount(0)
      await expect(async () => {
        const [arrowOfSingle, worker, title] = await starts(on, [arrow(single), row.getByTestId('worker-icon'), workspaceRowTitle(on, single)]) as [number, number, number]
        const [arrowOfSeveral, titleOfSeveral] = await starts(on, [arrow(several), workspaceRowTitle(on, several)]) as [number, number]
        const [arrowOfTab, iconOfTab] = await starts(on, [0, 1].map(index => leaf.locator('svg').nth(index))) as [number, number]
        expect(arrowOfSingle, 'the arrows of the workspaces').toBe(arrowOfSeveral)
        expect(Math.abs(worker - titleOfSeveral), 'the icon stands where another title starts').toBeLessThanOrEqual(3)
        expect(title - titleOfSeveral, 'the title makes room for the icon').toBeGreaterThan(10)
        expect(Math.round((arrowOfTab - arrowOfSingle) * 10) / 10, 'the arrow of the tab').toBe(tabLevel * step)
        expect(Math.round((iconOfTab - titleOfSeveral) * 10) / 10, 'the icon of the tab').toBe(tabLevel * step)
      }).toPass({ timeout: 15_000 })
    }
    const expectEachForm = async (on: Page) => {
      await expectRows(on, treeIndentPx, 0)
      await chooseSortBy(on, 'workspace-group-by-repository')
      await expectRows(on, treeIndentPx, 1)
      await clickRowMenuItem(null, section(on).getByTestId('sidebar-section-menu-workspaces_in_progress'), on.getByTestId('sidebar-compact-indentation').filter({ visible: true }))
      await on.keyboard.press('Escape')
      await expectRows(on, compactTreeIndentPx, 1)
      await chooseSortBy(on, 'workspace-group-by-repository')
      await expectRows(on, compactTreeIndentPx, 0)
      await clickRowMenuItem(null, section(on).getByTestId('sidebar-section-menu-workspaces_in_progress'), on.getByTestId('sidebar-compact-indentation').filter({ visible: true }))
      await on.keyboard.press('Escape')
    }
    for (const phone of [false, true]) {
      const context = await browser.newContext({ baseURL: hubUrl, ...phone && { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } })
      try {
        const on = await context.newPage()
        await openAppAs(on, adminToken)
        for (const id of [several, single])
          await openWorkspace(on, id)
        if (phone)
          await on.getByRole('button', { name: 'Toggle Workspaces' }).click()
        await expectEachForm(on)
      }
      finally {
        await context.close()
      }
    }
  }
  finally {
    await harness.stop()
  }
})

test('keeps the groups while the machine is offline', async ({ browser }) => {
  const harness = await startMultiWorkerHarness(1)
  const [machine] = harness.workers
  try {
    const { hubUrl, adminToken } = harness
    const cli = await mintCLITokenForAdmin(harness)
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Retry backoff')
    await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', machine!.id, '--dir', repoWithRemote('payments-api'), '--no-focus'])
    await withExtraClients(browser, harness, 1, async ([known]) => {
      await openAppAs(known, adminToken)
      await chooseSortBy(known, 'workspace-group-by-repository')
      await expect(groups(known)).toHaveText([/^payments-api/])
      await stopProcess(machine!.proc)
      await known.reload()
      await expect(workspaceRowTitle(known, workspaceId)).toHaveText('Retry backoff')
      await expect(groups(known)).toHaveText([/^payments-api/])
    })
    await withExtraClients(browser, harness, 1, async ([fresh]) => {
      await openAppAs(fresh, adminToken)
      await chooseSortBy(fresh, 'workspace-group-by-repository')
      await expect(groups(fresh)).toHaveText([/^Repository not known/])
    })
  }
  finally {
    await harness.stop()
  }
})
